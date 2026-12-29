package scalarsdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dufeut/scalars-db/internal/access"
	"github.com/dufeut/scalars-db/internal/attack"
	"github.com/dufeut/scalars-db/internal/drift"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/history"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/physical"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// drift compares the database with the models at the version it is at. The
// history and the tables are read in one transaction, so a run finishing
// meanwhile does not show up as differences; it is always rolled back, as it
// makes temporary tables to compare with.
func (r *runner) drift(ctx context.Context) (*Result, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, fmt.Errorf("scalarsdb: %w", err)
	}
	defer rollbackTx(tx)
	r.db = tx
	st, err := r.peek(ctx)
	if err != nil {
		return nil, err
	}
	res := &Result{Action: Drift, Current: current(st)}
	if len(st.Applied) == 0 {
		return res, nil
	}
	snapshot, err := r.appliedSnapshot(st)
	if err != nil {
		return nil, err
	}
	want, err := physical.Build(snapshot, r.cat)
	if err != nil {
		return nil, err
	}
	diffs, err := r.differences(ctx, tx, want)
	if err != nil {
		if e := (*errs.Error)(nil); errors.As(err, &e) {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("scalarsdb: compare with the database: %w", ctx.Err())
		}
		why := ""
		var pg *pgconn.PgError
		if errors.As(err, &pg) {
			switch pg.Code {
			case "42704", "3F000":
				return nil, &errs.Error{Code: errs.ScalarsMissing, Err: err, Message: fmt.Sprintf("a type the models use is not in the database: %v", err)}
			case "42501", "25006":
				why = "; drift makes temporary tables to compare with, so it needs the TEMPORARY privilege on the database (with access rules, or with rules on a status, also CREATE), and a primary server"
			}
		}
		return nil, &errs.Error{Code: failCode(err), Err: err, Message: fmt.Sprintf("compare with the database: %v%s", err, why)}
	}
	for _, d := range diffs {
		res.Differences = append(res.Differences, Difference(d))
	}
	return res, nil
}

// differences also looks at what access rules rest on, when there are any:
// the tables and functions they ask, the signed-in role, and anything beside
// the models that it reaches.
func (r *runner) differences(ctx context.Context, tx pgx.Tx, want *physical.Schema) ([]drift.Difference, error) {
	if !slices.ContainsFunc(want.Tables, func(t *physical.Table) bool { return t.Access != "" }) {
		return drift.Compare(ctx, tx, want, "")
	}
	s, err := access.Load(ctx, tx)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, errs.New(errs.APINotPrepared, "the project has access rules, and scalars_api.settings, which says for whom, is gone")
	}
	out, err := drift.Compare(ctx, tx, want, s.UserRole)
	if err != nil {
		return nil, err
	}
	more, err := drift.Platform(ctx, tx, *s)
	if err != nil {
		return nil, err
	}
	out = append(out, more...)
	if err := access.Ready(ctx, tx, *s); err != nil {
		var e *errs.Error
		if !errors.As(err, &e) {
			return nil, err
		}
		out = append(out, drift.Difference{State: drift.Changed, Kind: drift.Role, Name: s.UserRole, Have: e.Message})
	}
	open, err := attack.Inventory(ctx, tx, want, s.UserRole)
	if err != nil {
		return nil, err
	}
	for _, o := range open { // the other kinds are compared above
		if o.Kind == drift.Relation || o.Kind == drift.Function || o.Kind == drift.Role && o.Name != s.UserRole {
			out = append(out, drift.Difference{State: drift.Extra, Kind: o.Kind, Name: o.Name, Have: o.What})
		}
	}
	return out, nil
}

// appliedSnapshot is the models file at the version the database is at.
func (r *runner) appliedSnapshot(st *history.State) (*jsonx.Object, error) {
	last := st.Applied[len(st.Applied)-1]
	cur, start := last.Version, r.b.Start()
	if last.Partial {
		return nil, coded(errs.PartialRevision, cur, "revision %d is partially applied, so the database is between two versions; apply the bundle again to finish it first", cur)
	}
	checksum, snapshot := start.Checksum, r.b.Base
	switch {
	case cur < start.Version:
		return nil, coded(errs.BehindBundle, cur, "the database is at version %d and this bundle starts at version %d", cur, start.Version)
	case cur > r.b.To.Version:
		return nil, coded(errs.AheadOfBundle, cur, "the database is at version %d, past the bundle's last version %d", cur, r.b.To.Version)
	case cur > start.Version:
		rev := r.revision(cur)
		checksum, snapshot = rev.Checksum, rev.Snapshot
	}
	if last.Checksum != checksum {
		return nil, coded(errs.ChecksumMismatch, cur, "version %d in the database has checksum %s, the bundle has %s", cur, last.Checksum, checksum)
	}
	return snapshot, nil
}

// rollbackTx rolls back on a fresh context, so it works after cancellation.
func rollbackTx(tx pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = tx.Rollback(ctx)
}

// impact is what a plan says of one unit besides its SQL.
type impact struct {
	drops    []Drop
	rewrites []Rewrite
}

// impacts says, for each of units (in the order they would run), what it
// drops with its data and which tables it rewrites, and how many rows those
// tables have now.
func (r *runner) impacts(ctx context.Context, units []*unit) ([]impact, error) {
	out := make([]impact, len(units))
	counted := map[string]Drop{}
	// rows counts the table named table before unit i.
	rows := func(i int, table string) (int64, bool, error) {
		name := nameNow(units[:i], table)
		if r.pool == nil || name == "" || units[i].partial || units[0].partial {
			return UnknownRows, false, nil
		}
		c, ok := counted[name]
		if !ok {
			c = r.countRows(ctx, name)
			if ctx.Err() != nil {
				return 0, false, fmt.Errorf("scalarsdb: count the rows of %s: %w", name, ctx.Err())
			}
			counted[name] = c
		}
		return c.Rows, c.Estimated, nil
	}
	for i, u := range units {
		for _, l := range u.plan.Losses {
			n, est, err := rows(i, l.Table)
			if err != nil {
				return nil, err
			}
			out[i].drops = append(out[i].drops, Drop{Table: l.Table, Column: l.Column, Rows: n, Estimated: est})
		}
		for _, seg := range u.plan.Segments[u.done:] {
			for _, st := range seg.Statements {
				w := st.Rewrites
				if w == nil || nameNow(units[:i], w.Table) == "" { // a table made by an earlier unit has no rows yet
					continue
				}
				n, est, err := rows(i, w.Table)
				if err != nil {
					return nil, err
				}
				out[i].rewrites = append(out[i].rewrites, Rewrite{Table: w.Table, Column: w.Column, Rows: n, Estimated: est})
			}
		}
	}
	return out, nil
}

// nameNow is the name in the database, before any of units ran, of the table
// named name after them; "" for one they create.
func nameNow(units []*unit, name string) string {
	for i := len(units) - 1; i >= 0 && name != ""; i-- {
		if before := units[i].plan.Before; before != nil {
			name = before[name]
		}
	}
	return name
}

// exactRows is up to how many rows countRows counts them.
const exactRows = 10000

// countRows counts the rows of a table, or takes Postgres's estimate for a
// large one. It is only information, so a table that is locked or cannot be
// read has UnknownRows.
func (r *runner) countRows(ctx context.Context, name string) Drop {
	unknown := Drop{Rows: UnknownRows}
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return unknown
	}
	defer rollbackTx(tx)
	if _, err := tx.Exec(ctx, `SET LOCAL search_path = public; SET LOCAL lock_timeout = '1s'`); err != nil {
		return unknown
	}
	var n int64
	if err := tx.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM (SELECT FROM %s LIMIT %d) r`, name, exactRows+1)).Scan(&n); err != nil {
		return unknown
	}
	if n <= exactRows {
		return Drop{Rows: n}
	}
	// The planner's estimate also follows the table's size, so it holds for a
	// table never analyzed.
	var text string
	var plan []struct {
		Plan struct {
			Rows float64 `json:"Plan Rows"`
		}
	}
	if err := tx.QueryRow(ctx, `EXPLAIN (FORMAT JSON) SELECT FROM `+name).Scan(&text); err != nil {
		return unknown
	}
	if err := json.Unmarshal([]byte(text), &plan); err != nil || len(plan) == 0 {
		return unknown
	}
	return Drop{Rows: max(int64(plan[0].Plan.Rows), n), Estimated: true}
}

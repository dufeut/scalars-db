package scalarsdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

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
	diffs, err := drift.Compare(ctx, tx, want)
	if err != nil {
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
				why = "; drift makes temporary tables to compare with, so it needs the TEMPORARY privilege on the database, and a primary server"
			}
		}
		return nil, &errs.Error{Code: failCode(err), Err: err, Message: fmt.Sprintf("compare with the database: %v%s", err, why)}
	}
	for _, d := range diffs {
		res.Differences = append(res.Differences, Difference(d))
	}
	return res, nil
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

// drops says, for each of units (in the order they would run), what it drops
// with its data and how many rows the tables have now.
func (r *runner) drops(ctx context.Context, units []*unit) ([][]Drop, error) {
	out := make([][]Drop, len(units))
	counted := map[string]Drop{}
	for i, u := range units {
		for _, l := range u.plan.Losses {
			d := Drop{Table: l.Table, Column: l.Column, Rows: UnknownRows}
			if name := nameNow(units[:i], l.Table); r.pool != nil && name != "" && !u.partial && !units[0].partial {
				c, ok := counted[name]
				if !ok {
					c = r.countRows(ctx, name)
					if ctx.Err() != nil {
						return nil, fmt.Errorf("scalarsdb: count the rows of %s: %w", name, ctx.Err())
					}
					counted[name] = c
				}
				d.Rows, d.Estimated = c.Rows, c.Estimated
			}
			out[i] = append(out[i], d)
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

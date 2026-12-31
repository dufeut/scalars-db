package scalarsdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/dufeut/scalars-db/internal/access"
	"github.com/dufeut/scalars-db/internal/bundle"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/history"
	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
	"github.com/dufeut/scalars-db/internal/sqlplan"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Run does job against the database behind pool and returns what it did.
//
// pool may be nil for Check, and for Plan (the plan is then from the bundle's
// start, as for an empty database or one at the bundle's from). Apply and
// Rollback take a database-wide lock (one project per database) and do all
// their work on the one pool connection that holds it, so losing that
// connection stops the run. It must be a session of its own: a pooler in
// transaction mode does not keep the lock.
//
// Every refusal is checked before anything changes. A failure part-way
// through Apply or Rollback returns the result so far with the error; Apply
// can then be run again and resumes. Cancelling ctx stops the run between
// statements and between backfill batches; the error then wraps ctx.Err().
// Failures with a stable code are *Error values.
func Run(ctx context.Context, job Job, pool *pgxpool.Pool) (*Result, error) {
	switch job.Action {
	case Apply, Rollback, Status, PlanRollback, Drift, Attack:
		if pool == nil {
			return nil, fmt.Errorf("scalarsdb: %s needs a database", job.Action)
		}
	case Plan, Check:
	default:
		return nil, fmt.Errorf("scalarsdb: unknown action %q", job.Action)
	}
	if (job.Action == Rollback || job.Action == PlanRollback) && job.To == nil {
		return nil, fmt.Errorf("scalarsdb: %s needs a target version (To)", job.Action)
	}

	cat := catalog.Default()
	b, err := bundle.Parse(job.Bundle)
	if err != nil {
		return nil, err
	}
	if err := b.Check(cat); err != nil {
		return nil, err
	}

	r := &runner{job: job, pool: pool, db: pool, b: b, cat: cat, log: job.Logger}
	if r.log == nil {
		r.log = slog.New(slog.DiscardHandler)
	}
	switch job.Action {
	case Apply:
		return r.apply(ctx)
	case Rollback:
		return r.rollback(ctx)
	case Status:
		return r.status(ctx)
	case Plan:
		return r.plan(ctx)
	case PlanRollback:
		return r.planRollback(ctx)
	case Drift:
		return r.drift(ctx)
	case Attack:
		return r.attack(ctx)
	}
	return r.check()
}

// check has nothing more to refuse; it warns about the last version.
func (r *runner) check() (*Result, error) {
	last := r.b.StartFile()
	if n := len(r.b.Revisions); n > 0 {
		last = r.b.Revisions[n-1].Snapshot
	}
	schema, err := physical.Build(last, r.cat)
	if err != nil {
		return nil, err
	}
	return &Result{Action: Check, Warnings: schema.Warnings()}, nil
}

type runner struct {
	job  Job
	pool *pgxpool.Pool // nil for an offline Plan or Check
	db   database      // the pool; in Apply and Rollback the connection that holds the lock, in Drift its transaction
	b    *bundle.Bundle
	cat  *catalog.Catalog
	log  *slog.Logger

	access        *access.Settings // nil when no version up to the target has access rules
	accessChanges bool             // access is not what the database has
}

// database is what a run needs of a *pgxpool.Pool or *pgxpool.Conn.
type database interface {
	querier
	Begin(ctx context.Context) (pgx.Tx, error)
}

// unit is one revision to run, or the base of a checkpoint bundle.
type unit struct {
	version                  int
	revision, name, checksum string
	baseline                 bool
	rev                      *bundle.Revision // nil for the baseline
	done                     int              // segments already done (a partial row)
	partial                  bool
	ran                      string        // fingerprint of the segments done, "" from v0.1.0
	spent                    time.Duration // time earlier runs spent on a partial row
	plan                     *sqlplan.RevisionPlan
}

func (r *runner) emit(ev Event) {
	if r.job.OnEvent != nil {
		r.job.OnEvent(ev)
	}
}

func (r *runner) lockTimeout() time.Duration {
	if r.job.LockTimeout > 0 {
		return r.job.LockTimeout
	}
	return DefaultLockTimeout
}

func (r *runner) tableLockTimeout() time.Duration {
	if r.job.TableLockTimeout > 0 {
		return r.job.TableLockTimeout
	}
	return DefaultTableLockTimeout
}

// lockAndLoad takes the database lock, moves the run onto the connection
// that holds it, configures that connection for the run, loads the state without writing
// (missing history tables are an empty state; prepare creates them) and
// refuses another project's database.
func (r *runner) lockAndLoad(ctx context.Context) (func(), *history.State, error) {
	conn, unlock, err := history.Lock(ctx, r.pool, r.lockTimeout())
	if err != nil {
		return nil, nil, err
	}
	restore, err := history.Configure(ctx, conn, r.tableLockTimeout())
	if err != nil {
		unlock()
		return nil, nil, fmt.Errorf("scalarsdb: %w", err)
	}
	r.db = conn
	release := func() { restore(); unlock() }
	st, err := r.peek(ctx)
	if err != nil {
		release()
		return nil, nil, err
	}
	if err := r.checkScalarsVersion(st); err != nil {
		release()
		return nil, nil, err
	}
	return release, st, nil
}

// checkScalarsVersion refuses a database whose recorded scalars version is
// newer than this build's (or unreadable): an older scalars.sql would replace
// newer functions with weaker checks. It applies with SkipScalars too.
func (r *runner) checkScalarsVersion(st *history.State) error {
	if st.ScalarsVersion == "" {
		return nil
	}
	have, err := bundle.ParseSemver(r.cat.Version)
	if err != nil {
		return fmt.Errorf("scalarsdb: catalogue version: %w", err)
	}
	rec, err := bundle.ParseSemver(st.ScalarsVersion)
	if err != nil {
		return errs.New(errs.ScalarsTooOld, "the database records scalars version %q, which this build (scalars %s) cannot compare; refusing to replace it", st.ScalarsVersion, r.cat.Version)
	}
	if bundle.Newer(rec, have) {
		return errs.New(errs.ScalarsTooOld, "the database has scalars %s installed, newer than this build's %s; use a newer scalars-db", st.ScalarsVersion, r.cat.Version)
	}
	return nil
}

// peek loads the state without writing anything: an empty state when the
// history tables do not exist yet. It refuses another project's database.
func (r *runner) peek(ctx context.Context) (*history.State, error) {
	ok, err := history.Exists(ctx, r.db)
	if err != nil {
		return nil, fmt.Errorf("scalarsdb: %w", err)
	}
	if !ok {
		return &history.State{}, nil
	}
	st, err := history.Load(ctx, r.db)
	if err != nil {
		return nil, fmt.Errorf("scalarsdb: %w", err)
	}
	return st, r.checkProject(st)
}

func (r *runner) checkProject(st *history.State) error {
	if st.ProjectID != "" && st.ProjectID != r.b.Project.ID {
		return errs.New(errs.ProjectMismatch, "the database belongs to project %q (%s); the bundle is for project %q (%s)",
			st.ProjectID, st.ProjectName, r.b.Project.ID, r.b.Project.Name)
	}
	return nil
}

// current is the latest version the database is fully at.
func current(st *history.State) int {
	n := len(st.Applied)
	if n == 0 {
		return 0
	}
	if !st.Applied[n-1].Partial {
		return st.Applied[n-1].Version
	}
	if n > 1 {
		return st.Applied[n-2].Version
	}
	return 0
}

func (r *runner) revision(version int) *bundle.Revision {
	for _, rev := range r.b.Revisions {
		if rev.Version == version {
			return rev
		}
	}
	return nil
}

func coded(code errs.Code, version int, format string, args ...any) *errs.Error {
	e := errs.New(code, format, args...)
	e.Version = version
	return e
}

// planUnits plans every unit in direction down, before anything runs.
func (r *runner) planUnits(ctx context.Context, units []*unit, down bool) error {
	for _, u := range units {
		p, err := sqlplan.PlanRevision(ctx, r.b, u.version, down, r.cat, r.role())
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("planning revision %d: %w", u.version, ctx.Err())
			}
			return err
		}
		if u.done > len(p.Segments) {
			return coded(errs.PartialRevision, u.version, "the history says revision %d has %d segments done, but its plan has %d", u.version, u.done, len(p.Segments))
		}
		// v0.1.0 recorded no fingerprint; it splits a revision as today.
		if u.partial && u.ran != "" && u.ran != p.Fingerprint(u.done) {
			return coded(errs.PartialRevision, u.version, "revision %d was started by another version of scalars-db, which splits its work differently; finish it with that version", u.version)
		}
		u.plan = p
	}
	return nil
}

// needsConfirm reports whether running u in direction down needs
// ConfirmDestroy: its risk mark in that direction, or the planner's own
// Destructive flag (marks are not hashed). Refusals and reports share it.
func needsConfirm(u *unit, down bool) bool {
	return (u.rev != nil && u.rev.Destructive(down)) || u.plan.Destructive
}

// minServer is the oldest server_version_num scalars-db supports.
const minServer = 160000

// loadAccess finds out whether a version of the bundle up to last has access
// rules, and joins what the database remembers about them with what the job
// says. It writes nothing.
func (r *runner) loadAccess(ctx context.Context, last int) error {
	wants := models.HasAccess(r.b.Base)
	for _, rev := range r.b.Revisions {
		wants = wants || rev.Version <= last && models.HasAccess(rev.Snapshot)
	}
	if !wants {
		return nil
	}
	have, err := access.Load(ctx, r.db)
	if err != nil {
		return fmt.Errorf("scalarsdb: %w", err)
	}
	r.access = &access.Settings{UserRole: r.job.UserRole, Issuer: r.job.Issuer, Audience: r.job.Audience}
	if have == nil {
		r.accessChanges = true
		return nil
	}
	if have.Version > access.Version {
		return errs.New(errs.APINotPrepared, "the database has version %d of the access rules' functions, newer than this build's %d; use a newer scalars-db", have.Version, access.Version)
	}
	if r.job.UserRole != "" && r.job.UserRole != have.UserRole {
		return errs.New(errs.APINotPrepared, "the signed-in role of this database is %q; it can't be changed to %q", have.UserRole, r.job.UserRole)
	}
	r.access.UserRole = have.UserRole
	if r.job.Issuer == "" {
		r.access.Issuer = have.Issuer
	}
	if r.job.Audience == "" {
		r.access.Audience = have.Audience
	}
	r.accessChanges = have.Version < access.Version || r.access.Issuer != have.Issuer || r.access.Audience != have.Audience
	return nil
}

// role is the signed-in role the rules are for. A plan may be made before
// anybody chose one.
func (r *runner) role() string {
	if r.access != nil && r.access.UserRole != "" {
		return r.access.UserRole
	}
	return "app_user"
}

// tellAPI makes a running PostgREST look at the tables again. It is only a
// favour: the work is done, and without it somebody restarts PostgREST.
func (r *runner) tellAPI(ctx context.Context) {
	if r.access == nil {
		return
	}
	if _, err := r.db.Exec(ctx, `NOTIFY pgrst, 'reload schema'`); err != nil {
		r.log.Warn("could not tell PostgREST to look again", "err", err)
	}
}

// accessReady refuses a database in which access rules would not hold.
func (r *runner) accessReady(ctx context.Context) error {
	if r.access == nil {
		return nil
	}
	err := access.Ready(ctx, r.db, *r.access)
	var coded *errs.Error
	if err != nil && !errors.As(err, &coded) {
		return fmt.Errorf("scalarsdb: %w", err)
	}
	return err
}

// checkServer refuses a server older than Postgres 16, plans that need a
// newer Postgres than the server, and a database that can't hold scalars.sql.
func (r *runner) checkServer(ctx context.Context, units []*unit) error {
	need, at := 0, 0
	for _, u := range units {
		if u.plan.NeedsServer > need {
			need, at = u.plan.NeedsServer, u.version
		}
	}
	var s string
	if err := r.db.QueryRow(ctx, `SHOW server_version_num`).Scan(&s); err != nil {
		return fmt.Errorf("scalarsdb: read the server version: %w", err)
	}
	have, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return fmt.Errorf("scalarsdb: server_version_num %q: %w", s, err)
	}
	if err := serverRefusal(have, need, at); err != nil {
		return err
	}
	var encoding string
	if err := r.db.QueryRow(ctx, `SHOW server_encoding`).Scan(&encoding); err != nil {
		return fmt.Errorf("scalarsdb: read the database's encoding: %w", err)
	}
	if encoding != "UTF8" {
		return errs.New(errs.UnsupportedServer, "scalars-db needs a database in UTF-8; this one is in %s. Make one with: CREATE DATABASE name TEMPLATE template0 ENCODING 'UTF8'", encoding)
	}
	if min := access.MinServer(have); r.access != nil && have < min {
		return errs.New(errs.ServerTooOld, "this Postgres (server_version_num %d) has known holes in its row rules; a project with access rules needs %d or newer", have, min)
	}
	return nil
}

// serverRefusal is the refusal for a server at server_version_num have when
// revision at needs need (0 for nothing beyond the minimum), or nil.
func serverRefusal(have, need, at int) error {
	if have < minServer {
		return errs.New(errs.UnsupportedServer, "scalars-db needs Postgres 16 or newer (server_version_num %d); this server has %d", minServer, have)
	}
	if have < need {
		return coded(errs.UnsupportedServer, at, "revision %d needs Postgres with server_version_num %d or newer (uuidv7()); this server has %d", at, need, have)
	}
	return nil
}

// prepare creates or updates the history tables, records the project and installs the
// scalars schema when needed, in one transaction, after every refusal and
// before any revision runs. With SkipScalars it only checks that the scalars
// schema exists.
func (r *runner) prepare(ctx context.Context, st *history.State) error {
	if r.job.SkipScalars {
		var ok bool
		if err := r.db.QueryRow(ctx, `SELECT pg_catalog.to_regnamespace('scalars') IS NOT NULL`).Scan(&ok); err != nil {
			return fmt.Errorf("scalarsdb: look for the scalars schema: %w", err)
		}
		if !ok {
			return errs.New(errs.ScalarsMissing, "the scalars schema is not installed and the run was told to skip installing it; install scalars %s first", r.cat.Version)
		}
	}
	project := st.ProjectID != r.b.Project.ID || st.ProjectName != r.b.Project.Name
	scalars := !r.job.SkipScalars && st.ScalarsVersion != r.cat.Version
	if !project && !scalars && !st.Outdated && !r.accessChanges {
		return nil
	}
	err := r.inTx(ctx, func(tx pgx.Tx) error {
		if err := history.Ensure(ctx, tx); err != nil {
			return err
		}
		if project {
			if err := history.SetProject(ctx, tx, r.b.Project.ID, r.b.Project.Name); err != nil {
				return err
			}
		}
		if scalars {
			if _, err := tx.Exec(ctx, catalog.SQL()); err != nil {
				return fmt.Errorf("install scalars %s: %w", r.cat.Version, err)
			}
			if err := history.SetScalarsVersion(ctx, tx, r.cat.Version); err != nil {
				return err
			}
		}
		if r.accessChanges {
			if err := access.Install(ctx, tx, *r.access); err != nil {
				return err
			}
		}
		if r.access != nil && (scalars || r.accessChanges) {
			return access.GrantScalars(ctx, tx, r.access.UserRole)
		}
		return nil
	})
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("scalarsdb: prepare the database: %w", ctx.Err())
		}
		// Each step names itself: the history tables, the project, or the
		// scalars install.
		return &errs.Error{Code: failCode(err), Message: fmt.Sprintf("preparing the database, before any revision: %v", err), Err: err}
	}
	if scalars {
		r.log.Info("scalars installed", "version", r.cat.Version)
		r.emit(Event{Kind: ScalarsInstalled})
	}
	return nil
}

// inTx runs f in a transaction and commits it; it rolls back on error.
func (r *runner) inTx(ctx context.Context, f func(pgx.Tx) error) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		// Roll back on a fresh context so it works after cancellation.
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(rctx)
	}()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type querier interface {
	history.Querier
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// statement runs st once, or, when it is batched, until it changes no rows,
// emitting BackfillProgress after each batch that changed rows.
func (r *runner) statement(ctx context.Context, e querier, u *unit, st sqlplan.Statement) error {
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("revision %d: %w", u.version, err)
		}
		r.log.Debug("sql", "version", u.version, "sql", st.SQL)
		if !st.Batched {
			if _, err := e.Exec(ctx, st.SQL, bindArgs(st.Args)...); err != nil {
				return stmtErr(ctx, u.version, st, err)
			}
			if st.MustBeEmpty == "" {
				return nil
			}
			if rows, err := hasRows(ctx, e, u, st.MustBeEmpty); err != nil || !rows {
				return err
			}
			return coded(errs.AccessNeedsEmptyTable, u.version, "revision %d changes who may reach %s, and rows were written to it while it ran; empty the table and run again to go on", u.version, st.MustBeEmpty)
		}
		n, undone, err := batch(ctx, e, st)
		if err != nil {
			return stmtErr(ctx, u.version, st, err)
		}
		if n == 0 {
			return nil
		}
		if undone > 0 {
			// The next batch would pick the same rows, for ever.
			return coded(errs.SQLFailed, u.version, "revision %d: the backfill does not stay: %d of %d rows lack the value right after it was written, so a trigger on the table must remove it; change or disable the trigger, then run again to resume; statement: %s", u.version, undone, n, st.SQL)
		}
		total += n
		r.emit(Event{Kind: BackfillProgress, Version: u.version, Revision: u.revision, Rows: total})
	}
}

// probe refuses a revision with a backfill value or a default its column would refuse,
// before the revision changes anything: its batches run after earlier
// statements are committed, and failing there leaves it partial for good.
func (r *runner) probe(ctx context.Context, u *unit) error {
	for _, p := range u.plan.Probes {
		refuse := func(why string) error {
			if p.Default {
				return coded(errs.UnsupportedSetting, u.version, "revision %d: the default of %s cannot be used: %s; nothing of the revision was applied", u.version, p.Column, why)
			}
			return coded(errs.UnsupportedBackfill, u.version, "revision %d: the backfill of %s cannot be used: %s; nothing of the revision was applied", u.version, p.Column, why)
		}
		arg := bindArgs([]any{p.Arg})
		if p.Default {
			arg = bindArgs(nil)
		}
		if p.Cast != "" {
			if _, err := r.db.Exec(ctx, p.Cast, arg...); err != nil {
				var pg *pgconn.PgError
				// Classes 22 (bad data) and 23 (a domain's check).
				if errors.As(err, &pg) && (strings.HasPrefix(pg.Code, "22") || strings.HasPrefix(pg.Code, "23")) {
					return refuse(pg.Message)
				}
				return stmtErr(ctx, u.version, sqlplan.Statement{SQL: p.Cast}, err)
			}
		}
		if p.Default && p.Valid != "" {
			var ok bool
			if err := r.db.QueryRow(ctx, p.Valid, arg...).Scan(&ok); err != nil {
				return stmtErr(ctx, u.version, sqlplan.Statement{SQL: p.Valid}, err)
			}
			if !ok {
				return refuse("it breaks the column's check")
			}
		}
		if p.Rows == "" {
			continue
		}
		var n int
		if err := r.db.QueryRow(ctx, p.Rows).Scan(&n); err != nil {
			return stmtErr(ctx, u.version, sqlplan.Statement{SQL: p.Rows}, err)
		}
		if n == 0 {
			continue
		}
		if p.Valid != "" {
			var ok bool
			if err := r.db.QueryRow(ctx, p.Valid, arg...).Scan(&ok); err != nil {
				return stmtErr(ctx, u.version, sqlplan.Statement{SQL: p.Valid}, err)
			}
			if !ok {
				return refuse("it breaks the column's check, or links to a row that does not exist")
			}
		}
		if p.OneRow && n > 1 {
			return refuse("the column is unique and more than one row needs a value")
		}
	}
	return nil
}

// mustBeEmpty refuses a revision, in either direction, that changes the access
// of a table with rows, before it changes anything.
func (r *runner) mustBeEmpty(ctx context.Context, u *unit) error {
	for _, table := range u.plan.MustBeEmpty {
		rows, err := hasRows(ctx, r.db, u, table)
		if err != nil {
			return err
		}
		if rows {
			return coded(errs.AccessNeedsEmptyTable, u.version, "revision %d changes who may reach %s, which has rows; that is only possible while a table is empty, since nobody knows which workspace its rows belong to; nothing of the revision was applied", u.version, table)
		}
	}
	return nil
}

func hasRows(ctx context.Context, q querier, u *unit, table string) (rows bool, err error) {
	sql := "SELECT EXISTS (SELECT FROM " + table + ")"
	if err := q.QueryRow(ctx, sql).Scan(&rows); err != nil {
		return false, stmtErr(ctx, u.version, sqlplan.Statement{SQL: sql}, err)
	}
	return rows, nil
}

// outside refuses a revision, in either direction, that limits a field to
// values that some rows don't have, before it changes anything. The message
// never holds the values of the rows, but for those that go from an enum.
func (r *runner) outside(ctx context.Context, u *unit) error {
	for _, o := range u.plan.Outside {
		var n int64
		if err := r.db.QueryRow(ctx, o.SQL, bindArgs(o.Args)...).Scan(&n); err != nil {
			return stmtErr(ctx, u.version, sqlplan.Statement{SQL: o.SQL}, err)
		}
		if n == 0 {
			continue
		}
		rows, them := fmt.Sprintf("%d rows have", n), "those rows"
		if n == 1 {
			rows, them = "1 row has", "that row"
		}
		if len(o.Filled) > 0 {
			many := fmt.Sprintf("%d rows", n)
			if n == 1 {
				many = "1 row"
			}
			return coded(errs.EnumValueRemoved, u.version, "revision %d would leave %s with a value that %s in %s no longer has: its own backfill gives %s; change the backfill; nothing of the revision was applied", u.version, many, o.Field, o.Model, quoted(o.Filled))
		}
		if len(o.Gone) > 0 {
			it := "it"
			if len(o.Gone) > 1 {
				it = "one of them"
			}
			return coded(errs.EnumValueRemoved, u.version, "revision %d takes %s out of %s in %s, but %s %s; change %s first; nothing of the revision was applied", u.version, quoted(o.Gone), o.Field, o.Model, rows, it, them)
		}
		if o.Depends {
			rows, need, dont := fmt.Sprintf("%d rows", n), "need", "don't"
			if n == 1 {
				rows, need, dont = "1 row", "needs", "doesn't"
			}
			if o.New && r.job.Action == Rollback {
				return coded(errs.OutsideLimits, u.version, "revision %d brings %s back to %s, empty, but %s %s it; change the fields in %s that it depends on first; nothing of the revision was applied", u.version, o.Field, o.Model, rows, need, them)
			}
			if o.New {
				return coded(errs.OutsideLimits, u.version, "revision %d adds %s to %s, which %s %s already; add it without required_when in a version before, and fill it in; nothing of the revision was applied", u.version, o.Field, o.Model, rows, need)
			}
			return coded(errs.OutsideLimits, u.version, "revision %d makes %s in %s depend on other fields, but %s %s fit; change %s first; nothing of the revision was applied", u.version, o.Field, o.Model, rows, dont, them)
		}
		return coded(errs.OutsideLimits, u.version, "revision %d limits %s in %s, but %s a value outside that; change %s first; nothing of the revision was applied", u.version, o.Field, o.Model, rows, them)
	}
	return nil
}

// quoted are words of the models, not of the rows, for a message.
func quoted(words []string) string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = strconv.Quote(w)
	}
	return strings.Join(out, ", ")
}

// duplicates refuses a revision, in either direction, that makes fields unique
// which more than one row shares, before it changes anything. The message never
// holds the values.
func (r *runner) duplicates(ctx context.Context, u *unit) error {
	for _, d := range u.plan.Duplicates {
		var n int64
		if err := r.db.QueryRow(ctx, d.SQL, bindArgs(d.Args)...).Scan(&n); err != nil {
			return stmtErr(ctx, u.version, sqlplan.Statement{SQL: d.SQL}, err)
		}
		if n == 0 {
			continue
		}
		many := fmt.Sprintf("%d values are", n)
		if n == 1 {
			many = "1 value is"
		}
		return coded(errs.DuplicateValues, u.version, "revision %d makes %s unique in %s, but %s in more than one row; change those rows first; nothing of the revision was applied", u.version, strings.Join(d.Fields, " with "), d.Model, many)
	}
	return nil
}

// batch runs one batch and counts the rows it changed, and those of them that
// still lack the value.
func batch(ctx context.Context, e querier, st sqlplan.Statement) (n, undone int64, err error) {
	rows, err := e.Query(ctx, st.SQL, bindArgs(st.Args)...)
	if err != nil {
		return 0, 0, err
	}
	var missing bool
	_, err = pgx.ForEachRow(rows, []any{&missing}, func() error {
		n++
		if missing {
			undone++
		}
		return nil
	})
	return n, undone, err
}

// bindArgs maps plan arguments to what pgx binds: the SQL casts each one
// ($1::<type>), so a JSON number and JSON text go as their text. First goes that
// pgx must not remember the statement: it would keep the type of a value, which a
// revision may drop and make again, under the same name, before the next use.
func bindArgs(args []any) []any {
	out := make([]any, len(args)+1)
	out[0] = pgx.QueryExecModeDescribeExec
	for i, a := range args {
		i++
		switch x := a.(type) {
		case json.Number:
			out[i] = x.String()
		case sqlplan.JSONArg:
			out[i] = string(x)
		default:
			out[i] = a
		}
	}
	return out
}

// stmtErr turns a failed statement into backfill_required (a NOT NULL column
// added to a table with rows) or sql_failed.
func stmtErr(ctx context.Context, version int, st sqlplan.Statement, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("revision %d: %w", version, ctx.Err())
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23502" && strings.Contains(st.SQL, " ADD COLUMN ") && strings.Contains(st.SQL, " NOT NULL") {
		return &errs.Error{Code: errs.BackfillRequired, Version: version, Err: err,
			Message: fmt.Sprintf("revision %d adds a required column to a table that has rows, and the step gives no backfill value (%s): %s", version, pg.Message, st.SQL)}
	}
	if errors.As(err, &pg) && pg.Code == "23505" && strings.Contains(st.SQL, " ADD CONSTRAINT ") {
		// Written after the check for duplicates. Postgres's message has only
		// the constraint's name; the value is in its detail, which is left out.
		return &errs.Error{Code: errs.DuplicateValues, Version: version, Err: err,
			Message: fmt.Sprintf("revision %d: two rows got the same value while it ran; change one and run again: %s", version, st.SQL)}
	}
	if errors.As(err, &pg) && pg.Code == "23514" && st.Depends {
		return &errs.Error{Code: errs.OutsideLimits, Version: version, Err: err,
			Message: fmt.Sprintf("revision %d: a row got values while it ran that don't fit together; change it and run again: %s", version, st.SQL)}
	}
	if errors.As(err, &pg) && pg.Code == "23514" && strings.Contains(st.SQL, " ADD CONSTRAINT ") {
		return &errs.Error{Code: errs.OutsideLimits, Version: version, Err: err,
			Message: fmt.Sprintf("revision %d: a row got a value outside a new limit while it ran; change it and run again: %s", version, st.SQL)}
	}
	if errors.As(err, &pg) && pg.Code == "22P02" && st.TakesOut {
		return &errs.Error{Code: errs.EnumValueRemoved, Version: version, Err: err,
			Message: fmt.Sprintf("revision %d: a row has a value that the revision takes out of an enum; change it and run again: %s", version, st.SQL)}
	}
	if failCode(err) == errs.TableLocked {
		return &errs.Error{Code: errs.TableLocked, Version: version, Err: err,
			Message: fmt.Sprintf("revision %d gave up waiting for a table or row lock held by other work on the database; run it again: %s", version, st.SQL)}
	}
	return &errs.Error{Code: errs.SQLFailed, Version: version, Err: err,
		Message: fmt.Sprintf("revision %d: %v; statement: %s", version, err, st.SQL)}
}

// failCode is table_locked when err is Postgres's lock_timeout
// (lock_not_available) or a deadlock, both cured by running again, else
// sql_failed.
func failCode(err error) errs.Code {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && (pg.Code == "55P03" || pg.Code == "40P01") {
		return errs.TableLocked
	}
	return errs.SQLFailed
}

// recordErr wraps a failure outside a plan statement (begin, history, commit).
func recordErr(ctx context.Context, version int, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("revision %d: %w", version, ctx.Err())
	}
	var e *errs.Error
	if errors.As(err, &e) {
		return err
	}
	return &errs.Error{Code: failCode(err), Version: version, Err: err,
		Message: fmt.Sprintf("revision %d: %v", version, err)}
}

func unitName(u *unit) string {
	if u.baseline {
		return "baseline"
	}
	return u.name
}

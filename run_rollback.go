package scalarsdb

import (
	"context"
	"time"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/history"
	"github.com/dufeut/scalars-db/internal/sqlplan"
	"github.com/jackc/pgx/v5"
)

// rollback runs the down steps of each applied revision in (To, current],
// newest first, each in one transaction that ends by deleting its history
// row.
func (r *runner) rollback(ctx context.Context) (*Result, error) {
	release, st, err := r.lockAndLoad(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := r.loadAccess(ctx, current(st)); err != nil {
		return nil, err
	}

	units, err := r.rollbackUnits(ctx, st)
	if err != nil {
		return nil, err
	}
	res := &Result{Action: Rollback, Current: current(st)}
	if len(units) == 0 {
		return res, nil
	}
	if !r.job.ConfirmDestroy {
		for _, u := range units {
			if needsConfirm(u, true) {
				return nil, coded(errs.DestructiveNotConfirmed, u.version, "rolling back revision %d is destructive (it drops a table, column or type, changes a column's type, or has steps marked destructive); confirm to roll it back", u.version)
			}
		}
	}
	if err := r.checkServer(ctx, units); err != nil {
		return nil, err
	}
	if err := r.accessReady(ctx); err != nil {
		return nil, err
	}
	if err := r.prepare(ctx, st); err != nil {
		return nil, err
	}

	to := *r.job.To
	inRange := len(units)
	for i, u := range units {
		rr, err := r.rollbackUnit(ctx, u)
		if err != nil {
			r.log.Error("rollback failed", "version", u.version, "err", err)
			r.emit(Event{Kind: Failed, Version: u.version, Revision: u.revision, Err: err})
			return res, err
		}
		res.Revisions = append(res.Revisions, rr)
		res.Current = to
		if i+1 < len(units) {
			res.Current = units[i+1].version
		} else if j := len(st.Applied) - inRange - 1; j >= 0 {
			res.Current = st.Applied[j].Version
		}
	}
	r.tellAPI(ctx)
	return res, nil
}

// planRollback returns the down SQL Rollback to To would run, newest first,
// without taking the lock or writing anything.
func (r *runner) planRollback(ctx context.Context) (*Result, error) {
	st, err := r.peek(ctx)
	if err != nil {
		return nil, err
	}
	if err := r.loadAccess(ctx, current(st)); err != nil {
		return nil, err
	}
	units, err := r.rollbackUnits(ctx, st)
	if err != nil {
		return nil, err
	}
	impacts, err := r.impacts(ctx, units)
	if err != nil {
		return nil, err
	}
	res := &Result{Action: PlanRollback, Current: current(st)}
	for i, u := range units {
		res.Revisions = append(res.Revisions, RevisionResult{Version: u.version, Revision: u.revision, Name: u.name,
			State: StateApplied, SQL: sqlplan.Text(u.plan.Segments), Destructive: needsConfirm(u, true), Drops: impacts[i].drops, Rewrites: impacts[i].rewrites})
	}
	return res, nil
}

// rollbackUnits returns the applied revisions in (To, current], newest
// first, planned down, or the refusal Rollback gives; none when nothing is
// above To.
func (r *runner) rollbackUnits(ctx context.Context, st *history.State) ([]*unit, error) {
	to, start := *r.job.To, r.b.Start()
	if to < start.Version {
		return nil, coded(errs.RollbackBeyondBundle, to, "this bundle starts at version %d; it cannot roll back to %d", start.Version, to)
	}
	var inRange []history.Applied
	for _, a := range st.Applied {
		if a.Baseline && to < a.Version {
			return nil, coded(errs.RollbackBeyondBundle, a.Version, "version %d was built from a checkpoint's base; the database cannot be rolled back below it", a.Version)
		}
		if a.Version > to {
			inRange = append(inRange, a)
		}
	}
	if len(inRange) == 0 {
		return nil, nil
	}
	if cur := inRange[len(inRange)-1].Version; cur > r.b.To.Version {
		return nil, coded(errs.AheadOfBundle, cur, "the database is at version %d, past the bundle's last version %d", cur, r.b.To.Version)
	}

	units := make([]*unit, 0, len(inRange))
	for i := len(inRange) - 1; i >= 0; i-- { // newest first
		a := inRange[i]
		if a.Partial {
			return nil, coded(errs.PartialRevision, a.Version, "revision %d is partially applied; apply the bundle again to finish it before rolling back", a.Version)
		}
		rev := r.revision(a.Version)
		if rev == nil {
			return nil, coded(errs.RollbackBeyondBundle, a.Version, "the bundle has no revision %d", a.Version)
		}
		if a.Checksum != rev.Checksum {
			return nil, coded(errs.ChecksumMismatch, a.Version, "version %d in the database has checksum %s, the bundle has %s", a.Version, a.Checksum, rev.Checksum)
		}
		units = append(units, &unit{version: rev.Version, revision: rev.Revision, name: rev.Name, checksum: rev.Checksum, rev: rev})
	}
	if err := r.planUnits(ctx, units, true); err != nil {
		return nil, err
	}
	return units, nil
}

// rollbackUnit runs u's down plan and deletes its history row, all in one
// transaction (batched statements repeat inside it).
func (r *runner) rollbackUnit(ctx context.Context, u *unit) (RevisionResult, error) {
	r.log.Info("rolling back revision", "version", u.version, "revision", u.revision)
	r.emit(Event{Kind: RevisionStarted, Version: u.version, Revision: u.revision})
	t0 := time.Now()
	if err := r.mustBeEmpty(ctx, u); err != nil {
		return RevisionResult{}, err
	}
	if err := r.outside(ctx, u); err != nil {
		return RevisionResult{}, err
	}
	if err := r.duplicates(ctx, u); err != nil {
		return RevisionResult{}, err
	}
	var stmtFail error
	// One transaction is safe: a down-direction ADD VALUE only arises when the up step removed an enum value, which is refused.
	err := r.inTx(ctx, func(tx pgx.Tx) error {
		for _, seg := range u.plan.Segments {
			for _, st := range seg.Statements {
				if err := r.statement(ctx, tx, u, st); err != nil {
					stmtFail = err
					return err
				}
			}
		}
		return history.Delete(ctx, tx, u.version)
	})
	if stmtFail != nil {
		return RevisionResult{}, stmtFail
	}
	if err != nil {
		return RevisionResult{}, recordErr(ctx, u.version, err)
	}
	d := time.Since(t0)
	r.log.Info("revision rolled back", "version", u.version, "duration", d)
	r.emit(Event{Kind: RevisionDone, Version: u.version, Revision: u.revision})
	return RevisionResult{Version: u.version, Revision: u.revision, Name: u.name, State: StateRolledBack,
		SQL: sqlplan.Text(u.plan.Segments), Destructive: needsConfirm(u, true), Duration: d}, nil
}

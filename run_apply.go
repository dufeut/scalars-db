package scalarsdb

import (
	"context"
	"fmt"
	"time"

	"github.com/dufeut/scalars-db/internal/access"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/history"
	"github.com/dufeut/scalars-db/internal/sqlplan"
	"github.com/jackc/pgx/v5"
)

// target is the version Apply goes up to.
func (r *runner) target() int {
	if r.job.To != nil {
		return *r.job.To
	}
	return r.b.To.Version
}

// pending compares the state with the bundle and returns the units Apply
// runs, oldest first, a partial one resuming where it stopped.
func (r *runner) pending(st *history.State) ([]*unit, error) {
	b := r.b
	start := b.Start()
	target := r.target()
	if target > b.To.Version {
		return nil, fmt.Errorf("scalarsdb: target version %d is past the bundle's last version %d", target, b.To.Version)
	}

	var units []*unit
	after := start.Version // revisions after this version are pending
	rows := st.Applied
	if len(rows) == 0 {
		if b.From != nil {
			return nil, coded(errs.BehindBundle, 0, "the database is empty and this bundle starts after version %d; export a bundle from empty or from a checkpoint", b.From.Version)
		}
		if target < start.Version {
			return nil, coded(errs.AheadOfTarget, start.Version, "this bundle starts at checkpoint %d; it cannot stop at %d", start.Version, target)
		}
		if b.Baseline != nil {
			units = append(units, &unit{version: b.Baseline.Version, checksum: b.Baseline.Checksum, baseline: true})
		}
	} else {
		last := rows[len(rows)-1]
		cur := last.Version
		switch {
		case cur < start.Version:
			return nil, coded(errs.BehindBundle, cur, "the database is at version %d and this bundle starts after version %d; export a bundle from version %d", cur, start.Version, cur)
		case cur == start.Version && last.Checksum != start.Checksum:
			return nil, coded(errs.ChecksumMismatch, cur, "version %d in the database has checksum %s, the bundle's start has %s", cur, last.Checksum, start.Checksum)
		case cur > start.Version && cur <= b.To.Version && last.Checksum != r.revision(cur).Checksum:
			return nil, coded(errs.ChecksumMismatch, cur, "version %d in the database has checksum %s, the bundle has %s", cur, last.Checksum, r.revision(cur).Checksum)
		case cur > b.To.Version:
			return nil, coded(errs.AheadOfBundle, cur, "the database is at version %d, past the bundle's last version %d", cur, b.To.Version)
		}
		if target < cur {
			return nil, coded(errs.AheadOfTarget, cur, "the database is at version %d, past the target %d; use rollback to go back", cur, target)
		}
		after = cur
		if last.Partial {
			switch {
			case cur > start.Version:
				after = cur - 1
			case b.Baseline != nil && last.Baseline:
				units = append(units, &unit{version: cur, checksum: b.Baseline.Checksum, baseline: true, done: last.SegmentsDone, partial: true, ran: last.Plan, spent: last.Duration})
			default:
				return nil, coded(errs.PartialRevision, cur, "revision %d is partially applied and this bundle does not contain it; finish it with a bundle that does", cur)
			}
		}
		for _, a := range rows {
			if a.Partial && a.Version != cur {
				return nil, coded(errs.PartialRevision, a.Version, "revision %d is partially applied but is not the latest", a.Version)
			}
		}
	}
	for _, rev := range b.Revisions {
		if rev.Version <= after || rev.Version > target {
			continue
		}
		u := &unit{version: rev.Version, revision: rev.Revision, name: rev.Name, checksum: rev.Checksum, rev: rev}
		if n := len(rows); n > 0 && rows[n-1].Partial && rows[n-1].Version == rev.Version {
			u.done, u.partial, u.ran, u.spent = rows[n-1].SegmentsDone, true, rows[n-1].Plan, rows[n-1].Duration
		}
		units = append(units, u)
	}
	return units, nil
}

func (r *runner) apply(ctx context.Context) (*Result, error) {
	release, st, err := r.lockAndLoad(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	units, err := r.pending(st)
	if err != nil {
		return nil, err
	}
	if err := r.loadAccess(ctx, r.target()); err != nil {
		return nil, err
	}
	if err := r.planUnits(ctx, units, false); err != nil {
		return nil, err
	}
	if !r.job.ConfirmDestroy {
		for _, u := range units {
			if needsConfirm(u, false) {
				return nil, coded(errs.DestructiveNotConfirmed, u.version, "revision %d is destructive (it drops a table, column or type, changes a column's type, or has steps marked destructive); confirm to apply it", u.version)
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

	res := &Result{Action: Apply, Current: current(st)}
	for _, u := range units {
		rr, err := r.applyUnit(ctx, u)
		if err != nil {
			r.log.Error("revision failed", "version", u.version, "err", err)
			r.emit(Event{Kind: Failed, Version: u.version, Revision: u.revision, Err: err})
			return res, err
		}
		res.Revisions = append(res.Revisions, rr)
		res.Current = u.version
	}
	if len(units) > 0 {
		r.tellAPI(ctx)
	}
	return res, nil
}

// applyUnit runs the segments of u not yet done. A plain segment runs in one
// transaction with its history row; a batched one runs outside any
// transaction, then its progress is recorded. The row stays partial until
// the last segment.
func (r *runner) applyUnit(ctx context.Context, u *unit) (RevisionResult, error) {
	r.log.Info("applying revision", "version", u.version, "revision", u.revision, "resume_at_segment", u.done)
	r.emit(Event{Kind: RevisionStarted, Version: u.version, Revision: u.revision})
	t0 := time.Now()
	segs := u.plan.Segments
	a := history.Applied{Version: u.version, Revision: u.revision, Name: u.name, Checksum: u.checksum, Baseline: u.baseline}
	record := func(tx pgx.Tx, done int) error {
		a.SegmentsDone, a.Partial, a.Plan = done, done < len(segs), u.plan.Fingerprint(done)
		return history.Upsert(ctx, tx, a, u.spent+time.Since(t0))
	}

	if !u.partial {
		if err := r.mustBeEmpty(ctx, u); err != nil {
			return RevisionResult{}, err
		}
		if err := r.probe(ctx, u); err != nil {
			return RevisionResult{}, err
		}
		if err := r.outside(ctx, u); err != nil {
			return RevisionResult{}, err
		}
		if err := r.duplicates(ctx, u); err != nil {
			return RevisionResult{}, err
		}
	}
	if u.done == len(segs) { // nothing to run: only the record
		if err := r.inTx(ctx, func(tx pgx.Tx) error { return record(tx, len(segs)) }); err != nil {
			return RevisionResult{}, recordErr(ctx, u.version, err)
		}
	}
	for i := u.done; i < len(segs); i++ {
		seg := segs[i]
		if seg.Batched {
			for _, st := range seg.Statements {
				if err := r.statement(ctx, r.db, u, st); err != nil {
					return RevisionResult{}, err
				}
			}
			if err := r.inTx(ctx, func(tx pgx.Tx) error { return record(tx, i+1) }); err != nil {
				return RevisionResult{}, recordErr(ctx, u.version, err)
			}
			continue
		}
		var stmtFail error
		err := r.inTx(ctx, func(tx pgx.Tx) error {
			for _, st := range seg.Statements {
				if err := r.statement(ctx, tx, u, st); err != nil {
					stmtFail = err
					return err
				}
			}
			return record(tx, i+1)
		})
		if stmtFail != nil {
			return RevisionResult{}, stmtFail
		}
		if err != nil {
			return RevisionResult{}, recordErr(ctx, u.version, err)
		}
	}
	d := time.Since(t0)
	r.log.Info("revision applied", "version", u.version, "duration", d)
	r.emit(Event{Kind: RevisionDone, Version: u.version, Revision: u.revision})
	return RevisionResult{Version: u.version, Revision: u.revision, Name: unitName(u), State: StateApplied,
		SQL: sqlplan.Text(segs[u.done:]), Destructive: needsConfirm(u, false), Duration: d}, nil
}

// plan returns the SQL Apply would run. Without a database it plans from
// the bundle's start: from empty, or from the bundle's from.
func (r *runner) plan(ctx context.Context) (*Result, error) {
	st := &history.State{}
	if r.pool != nil {
		var err error
		if st, err = r.peek(ctx); err != nil {
			return nil, err
		}
	} else if f := r.b.From; f != nil {
		st.Applied = []history.Applied{{Version: f.Version, Checksum: f.Checksum}}
	}
	units, err := r.pending(st)
	if err != nil {
		return nil, err
	}
	if r.pool != nil {
		if err := r.loadAccess(ctx, r.target()); err != nil {
			return nil, err
		}
	} else if r.job.UserRole != "" {
		r.access = &access.Settings{UserRole: r.job.UserRole}
	}
	if err := r.planUnits(ctx, units, false); err != nil {
		return nil, err
	}
	impacts, err := r.impacts(ctx, units)
	if err != nil {
		return nil, err
	}
	res := &Result{Action: Plan, Current: current(st)}
	for i, u := range units {
		state := StatePending
		if u.partial {
			state = StatePartial
		}
		res.Revisions = append(res.Revisions, RevisionResult{Version: u.version, Revision: u.revision, Name: unitName(u),
			State: state, SQL: sqlplan.Text(u.plan.Segments[u.done:]), Destructive: needsConfirm(u, false), Drops: impacts[i].drops, Rewrites: impacts[i].rewrites})
	}
	return res, nil
}

package scalarsdb

import (
	"context"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/history"
)

// status reports every revision of the bundle (the baseline first) as
// applied, partial or pending. It writes nothing and takes no lock. A
// checksum mismatch returns the error with the results before it.
func (r *runner) status(ctx context.Context) (*Result, error) {
	st, err := r.peek(ctx)
	if err != nil {
		return nil, err
	}
	rows := map[int]history.Applied{}
	for _, a := range st.Applied {
		rows[a.Version] = a
	}
	res := &Result{Action: Status, Current: current(st)}
	entry := func(version int, revision, name, checksum string) error {
		a, ok := rows[version]
		state := StatePending
		if ok {
			if a.Checksum != checksum {
				return coded(errs.ChecksumMismatch, version, "version %d in the database has checksum %s, the bundle has %s", version, a.Checksum, checksum)
			}
			state = StateApplied
			if a.Partial {
				state = StatePartial
			}
		}
		res.Revisions = append(res.Revisions, RevisionResult{Version: version, Revision: revision, Name: name, State: state})
		return nil
	}

	if f := r.b.From; f != nil {
		if a, ok := rows[f.Version]; ok && a.Checksum != f.Checksum {
			return res, coded(errs.ChecksumMismatch, f.Version, "version %d in the database has checksum %s, the bundle's from has %s", f.Version, a.Checksum, f.Checksum)
		}
	}
	if bl := r.b.Baseline; bl != nil {
		if err := entry(bl.Version, "", "baseline", bl.Checksum); err != nil {
			return res, err
		}
	}
	for _, rev := range r.b.Revisions {
		if err := entry(rev.Version, rev.Revision, rev.Name, rev.Checksum); err != nil {
			return res, err
		}
	}
	return res, nil
}

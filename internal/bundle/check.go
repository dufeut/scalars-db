package bundle

import (
	"strconv"
	"strings"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
)

// Check refuses any bundle scalars-db cannot apply safely. It verifies the
// checksum chain, refuses revisions marked hasProblems or whose risk lists do
// not have one entry per step, replays every revision's up steps against its
// snapshot and its down steps back to the previous one, checks the $db settings of the
// base and of every snapshot, and refuses revisions written by a newer
// scalars than cat. Last, it refuses any models file (base or snapshot)
// physical.Build cannot describe.
//
// base is in no checksum, but the replay ties it to the chain: up and every
// snapshot are hashed, and each step refuses a state it does not expect, so a
// base that passes differs from the true one at most in spelling (key order,
// "t" for {"type":"t"}, an empty $db), never in meaning.
func (b *Bundle) Check(cat *catalog.Catalog) error {
	if err := b.VerifyChecksums(); err != nil {
		return err
	}
	for _, r := range b.Revisions {
		if r.HasProblems {
			e := errs.New(errs.HasProblems, "revision %d is marked hasProblems", r.Version)
			e.Version = r.Version
			return e
		}
		if len(r.RiskUp) != len(r.Up) || len(r.RiskDown) != len(r.Down) {
			e := errs.New(errs.InvalidBundle, "revision %d: risk.up has %d lists for %d up steps and risk.down %d for %d down steps; want one per step",
				r.Version, len(r.RiskUp), len(r.Up), len(r.RiskDown), len(r.Down))
			e.Version = r.Version
			return e
		}
	}
	if b.Base == nil {
		return invalid("the bundle has no base")
	}
	// The base is checked before the replay so an unsupported $db there is
	// reported as such rather than as a snapshot mismatch.
	if err := checkFile(b.Base, cat); err != nil {
		return err
	}
	cur := b.Base
	for _, r := range b.Revisions {
		next, err := models.ApplySteps(cur, r.Up)
		if err != nil {
			if e, ok := err.(*errs.Error); ok {
				e.Version = r.Version
			}
			return err
		}
		if r.Snapshot == nil || !jsonx.Equal(next, r.Snapshot) {
			e := errs.New(errs.SnapshotMismatch, "revision %d: replaying up on the previous state does not give its snapshot", r.Version)
			e.Version = r.Version
			return e
		}
		back, err := models.ApplySteps(r.Snapshot, r.Down)
		if err != nil {
			if e, ok := err.(*errs.Error); ok {
				e.Version = r.Version
			}
			return err
		}
		if !jsonx.Equal(back, cur) {
			e := errs.New(errs.SnapshotMismatch, "revision %d: replaying down on its snapshot does not give the previous state", r.Version)
			e.Version = r.Version
			return e
		}
		cur = r.Snapshot
	}
	for _, r := range b.Revisions {
		if err := checkFile(r.Snapshot, cat); err != nil {
			if e, ok := err.(*errs.Error); ok {
				e.Version = r.Version
			}
			return err
		}
	}
	have, err := ParseSemver(cat.Version)
	if err != nil {
		return invalid("catalogue version: %v", err)
	}
	for _, r := range b.Revisions {
		need, err := ParseSemver(r.ScalarsVersion)
		if err != nil {
			return invalid("revision %d: scalarsVersion: %v", r.Version, err)
		}
		if Newer(need, have) {
			e := errs.New(errs.ScalarsTooOld, "revision %d needs scalars %s, this build has %s", r.Version, r.ScalarsVersion, cat.Version)
			e.Version = r.Version
			return e
		}
	}
	files := []*jsonx.Object{b.Base}
	versions := []int{b.Start().Version}
	for _, r := range b.Revisions {
		files = append(files, r.Snapshot)
		versions = append(versions, r.Version)
	}
	for i, f := range files {
		if _, err := physical.Build(f, cat); err != nil {
			if e, ok := err.(*errs.Error); ok {
				e.Version = versions[i]
			}
			return err
		}
	}
	return nil
}

// ParseSemver parses MAJOR.MINOR.PATCH (no leading zeros, no suffix).
func ParseSemver(s string) ([3]int, error) {
	var v [3]int
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, errs.New(errs.InvalidBundle, "%q is not MAJOR.MINOR.PATCH", s)
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || p != strconv.Itoa(n) {
			return v, errs.New(errs.InvalidBundle, "%q is not MAJOR.MINOR.PATCH", s)
		}
		v[i] = n
	}
	return v, nil
}

// Newer reports whether version a is newer than version b.
func Newer(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func checkFile(f *jsonx.Object, cat *catalog.Catalog) error {
	if err := models.CheckKinds(f, cat); err != nil {
		return err
	}
	if err := models.CheckScalars(f); err != nil {
		return err
	}
	return models.CheckDB(f, cat)
}

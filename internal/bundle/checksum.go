package bundle

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

// VerifyChecksums recomputes the chain from Start and compares every revision.
func (b *Bundle) VerifyChecksums() error {
	prev := b.Start().Checksum
	for _, r := range b.Revisions {
		got, err := r.compute(prev)
		if err != nil {
			return err
		}
		if got != r.Checksum {
			e := errs.New(errs.ChecksumMismatch, "revision %d: checksum is %s, expected %s", r.Version, r.Checksum, got)
			e.Version = r.Version
			return e
		}
		prev = got
	}
	return nil
}

func (r *Revision) compute(prev string) (string, error) {
	c := jsonx.NewObject()
	for _, k := range []string{"version", "message", "createdAt", "scalarsVersion", "up", "snapshot"} {
		v, _ := r.raw.Get(k)
		c.Set(k, v)
	}
	canon, err := jsonx.Canonical(c)
	if err != nil {
		return "", errs.New(errs.InvalidBundle, "revision %d: %v", r.Version, err)
	}
	sum := sha256.Sum256(append(canon, prev...))
	return hex.EncodeToString(sum[:]), nil
}

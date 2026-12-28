package bundletest

import (
	"errors"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/contract"
	"github.com/dufeut/scalars-db/internal/bundle"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
)

func TestRechain(t *testing.T) {
	raw, err := contract.Examples.ReadFile("examples/shop-v2-v4.migrations.json")
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(raw), `"message": "Restore v2"`, `"message": "Restore v2!"`, 1)
	b, err := bundle.Parse([]byte(edited))
	if err != nil {
		t.Fatal(err)
	}
	if b.VerifyChecksums() == nil {
		t.Fatal("edit should break the chain")
	}
	out, err := Rechain([]byte(edited))
	if err != nil {
		t.Fatal(err)
	}
	b, err = bundle.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.VerifyChecksums(); err != nil {
		t.Fatal(err)
	}
}

func TestTamperedTo(t *testing.T) {
	raw, _ := contract.Examples.ReadFile("examples/shop-v2-v4.migrations.json")
	s := string(raw)
	i := strings.Index(s, `"to"`)
	j := i + strings.Index(s[i:], `"checksum": "`) + len(`"checksum": "`)
	b, err := bundle.Parse([]byte(s[:j] + "0" + s[j+1:]))
	if err != nil {
		t.Fatal(err)
	}
	var e *errs.Error
	if err := b.VerifyChecksums(); !errors.As(err, &e) || e.Code != errs.ChecksumMismatch || e.Version != 4 {
		t.Fatalf("got %v", err)
	}
}

func TestDesk(t *testing.T) {
	b, err := bundle.Parse(Desk())
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Check(catalog.Default()); err != nil {
		t.Fatal(err)
	}
}

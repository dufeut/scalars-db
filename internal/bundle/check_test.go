package bundle_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/contract"
	"github.com/dufeut/scalars-db/internal/bundle"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

var samples = []string{
	"shop-v0-v4.migrations.json",
	"shop-v2-v4.migrations.json",
	"shop-checkpoint-v2-v4.migrations.json",
}

func sample(t *testing.T, name string) string {
	t.Helper()
	b, err := contract.Examples.ReadFile("examples/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func checkEdited(t *testing.T, raw string, rechain bool) error {
	t.Helper()
	b := []byte(raw)
	if rechain {
		var err error
		if b, err = bundletest.Rechain(b); err != nil {
			t.Fatal(err)
		}
	}
	bn, err := bundle.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return bn.Check(catalog.Default())
}

func wantCode(t *testing.T, err error, code errs.Code) *errs.Error {
	t.Helper()
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
	return e
}

func replaceLast(s, old, new string) string {
	i := strings.LastIndex(s, old)
	return s[:i] + new + s[i+len(old):]
}

func TestCheckSamples(t *testing.T) {
	for _, n := range samples {
		if err := checkEdited(t, sample(t, n), false); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
}

func TestCheckHasProblems(t *testing.T) {
	raw := replaceLast(sample(t, samples[1]), `"hasProblems": false`, `"hasProblems": true`)
	e := wantCode(t, checkEdited(t, raw, true), errs.HasProblems)
	if e.Version != 4 {
		t.Errorf("version = %d", e.Version)
	}
}

func TestCheckSnapshotMismatch(t *testing.T) {
	raw := replaceLast(sample(t, samples[1]), `"scale": 2`, `"scale": 3`)
	e := wantCode(t, checkEdited(t, raw, true), errs.SnapshotMismatch)
	if e.Version != 4 {
		t.Errorf("version = %d", e.Version)
	}
}

func TestCheckScalarsTooOld(t *testing.T) {
	raw := strings.Replace(sample(t, samples[1]), `"scalarsVersion": "0.10.0"`, `"scalarsVersion": "0.11.0"`, 1)
	wantCode(t, checkEdited(t, raw, true), errs.ScalarsTooOld)
	raw = strings.Replace(sample(t, samples[1]), `"scalarsVersion": "0.10.0"`, `"scalarsVersion": "0.9.9"`, 1)
	if err := checkEdited(t, raw, true); err != nil {
		t.Errorf("older scalars must pass: %v", err)
	}
	raw = strings.Replace(sample(t, samples[1]), `"scalarsVersion": "0.10.0"`, `"scalarsVersion": "latest"`, 1)
	wantCode(t, checkEdited(t, raw, true), errs.InvalidBundle)
}

func TestCheckUnsupportedDB(t *testing.T) {
	raw := strings.Replace(sample(t, samples[1]), `"tables": "schema"`, `"tables": "x"`, 1)
	wantCode(t, checkEdited(t, raw, false), errs.UnsupportedSetting)
}

func TestCheckTamperedChecksum(t *testing.T) {
	raw := strings.Replace(sample(t, samples[1]), `"message": "Restore v2"`, `"message": "Restore v2!"`, 1)
	wantCode(t, checkEdited(t, raw, false), errs.ChecksumMismatch)
}

func TestCheckPhysicalBuild(t *testing.T) {
	// A list stored as a native array cannot keep a per-item length check.
	field := `"email": "email", "codes": {"type": "array", "items": {"type": "string", "length": 3}, "$db": {"store": "array"}}`
	raw := strings.ReplaceAll(sample(t, samples[1]), `"email": "email"`, field)
	e := wantCode(t, checkEdited(t, raw, true), errs.UnsupportedSetting)
	if e.Version != 2 || !strings.Contains(e.Message, "auth:account.codes") {
		t.Errorf("version = %d, message = %q", e.Version, e.Message)
	}
}

// editRevision decodes raw, lets f change its last revision, and rechains.
func editRevision(t *testing.T, raw string, f func(rev *jsonx.Object)) string {
	t.Helper()
	v, err := jsonx.Decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	revs, _ := v.(*jsonx.Object).Get("revisions")
	list := revs.([]any)
	f(list[len(list)-1].(*jsonx.Object))
	out, err := jsonx.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestCheckRiskLengths(t *testing.T) {
	for _, dir := range []string{"up", "down"} {
		raw := editRevision(t, sample(t, samples[1]), func(rev *jsonx.Object) {
			rv, _ := rev.Get("risk")
			rv.(*jsonx.Object).Set(dir, []any{})
		})
		e := wantCode(t, checkEdited(t, raw, true), errs.InvalidBundle)
		if e.Version != 4 || !strings.Contains(e.Message, "risk."+dir) {
			t.Errorf("%s: version = %d, message = %q", dir, e.Version, e.Message)
		}
	}
}

func TestCheckDownMismatch(t *testing.T) {
	// Drop the down step that restores address.city's length: replaying down
	// no longer gives the previous snapshot.
	raw := editRevision(t, sample(t, samples[1]), func(rev *jsonx.Object) {
		dv, _ := rev.Get("down")
		d := dv.([]any)
		rev.Set("down", append(d[:2:2], d[3:]...))
		rv, _ := rev.Get("risk")
		r, _ := rv.(*jsonx.Object).Get("down")
		rd := r.([]any)
		rv.(*jsonx.Object).Set("down", append(rd[:2:2], rd[3:]...))
	})
	e := wantCode(t, checkEdited(t, raw, true), errs.SnapshotMismatch)
	if e.Version != 4 || !strings.Contains(e.Message, "down") {
		t.Errorf("version = %d, message = %q", e.Version, e.Message)
	}
}

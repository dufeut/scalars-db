package bundle

import (
	"errors"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/contract"
	"github.com/dufeut/scalars-db/internal/errs"
)

var samples = []string{
	"shop-v0-v4.migrations.json",
	"shop-v2-v4.migrations.json",
	"shop-checkpoint-v2-v4.migrations.json",
}

func sample(t *testing.T, name string) []byte {
	t.Helper()
	b, err := contract.Examples.ReadFile("examples/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func wantCode(t *testing.T, err error, code errs.Code) *errs.Error {
	t.Helper()
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
	return e
}

func TestParseExamples(t *testing.T) {
	for _, n := range samples {
		if _, err := Parse(sample(t, n)); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
	b, _ := Parse(sample(t, "shop-v2-v4.migrations.json"))
	if b.From == nil || b.From.Version != 2 || len(b.Revisions) != 2 {
		t.Errorf("v2-v4: from=%v revisions=%d", b.From, len(b.Revisions))
	}
	if b.Start().Version != 2 || b.StartFile() != b.Base {
		t.Errorf("start = %v", b.Start())
	}
	c, _ := Parse(sample(t, "shop-checkpoint-v2-v4.migrations.json"))
	if c.Baseline == nil || c.From != nil || c.Start().Version != 2 {
		t.Errorf("checkpoint: baseline=%v from=%v", c.Baseline, c.From)
	}
	g, _ := Parse(sample(t, "shop-v0-v4.migrations.json"))
	if s := g.Start(); s.Version != 0 || s.Checksum != "genesis" {
		t.Errorf("genesis start = %v", s)
	}
	r := b.Revisions[0]
	if r.Version != 3 || len(r.Up) != 4 || len(r.Down) != 4 || r.Snapshot == nil {
		t.Errorf("revision 3 = %+v", r)
	}
	if !r.Destructive(false) || !r.Destructive(true) {
		t.Error("revision 3 is destructive both ways")
	}
}

func TestChecksumsMatchExamples(t *testing.T) {
	for _, n := range samples {
		b, err := Parse(sample(t, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := b.VerifyChecksums(); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
}

func TestTamperedRevision(t *testing.T) {
	raw := string(sample(t, "shop-v0-v4.migrations.json"))
	i := strings.Index(raw, `"version": 3`)
	if i < 0 {
		t.Fatal("no version 3")
	}
	j := i + strings.Index(raw[i:], `"message": "`) + len(`"message": "`)
	b, err := Parse([]byte(raw[:j] + "X" + raw[j:]))
	if err != nil {
		t.Fatal(err)
	}
	e := wantCode(t, b.VerifyChecksums(), errs.ChecksumMismatch)
	if e.Version != 3 {
		t.Errorf("version = %d", e.Version)
	}
}

func TestUnknownKeysIgnored(t *testing.T) {
	raw := string(sample(t, "shop-v2-v4.migrations.json"))
	raw = strings.Replace(raw, `"format"`, `"x": 1, "format"`, 1)
	raw = strings.Replace(raw, `"revision": "003"`, `"x": 1, "revision": "003"`, 1)
	b, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.VerifyChecksums(); err != nil {
		t.Error(err)
	}
}

func TestNotABundle(t *testing.T) {
	for _, in := range []string{`{}`, `[`, `{"a":1} x`} {
		_, err := Parse([]byte(in))
		wantCode(t, err, errs.InvalidBundle)
	}
}

func replaceOnce(t *testing.T, s, old, new string) string {
	t.Helper()
	if !strings.Contains(s, old) {
		t.Fatalf("sample has no %q", old)
	}
	return strings.Replace(s, old, new, 1)
}

func TestParseRefuses(t *testing.T) {
	v24 := string(sample(t, "shop-v2-v4.migrations.json"))
	cp := string(sample(t, "shop-checkpoint-v2-v4.migrations.json"))
	cases := map[string]struct{ raw, part string }{
		"baseline and from": {replaceOnce(t, cp, `"from": null`, `"from": {"version": 2, "checksum": "x"}`), ""},
		"last is not to":    {replaceOnce(t, v24, `"version": 4,`, `"version": 5,`), "to.version is 5"},
		"no revisions":      {replaceOnce(t, v24, `"revisions": [`, `"revisions": [], "x": [`), ""},
		"fractional to":     {replaceOnce(t, v24, `"version": 4,`, `"version": 4.5,`), ""},
	}
	for name, c := range cases {
		_, err := Parse([]byte(c.raw))
		e := wantCode(t, err, errs.InvalidBundle)
		if !strings.Contains(e.Message, c.part) {
			t.Errorf("%s: message %q lacks %q", name, e.Message, c.part)
		}
	}
}

// JSON Schema's integer includes 4.0; it is read as 4, not as 0.
func TestParseIntegerForms(t *testing.T) {
	raw := replaceOnce(t, string(sample(t, "shop-v2-v4.migrations.json")), `"version": 4,`, `"version": 4.0,`)
	b, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if b.To.Version != 4 {
		t.Fatalf("to.version = %d", b.To.Version)
	}
}

func TestDestructive(t *testing.T) {
	r := &Revision{RiskUp: [][]string{{}, {"lossy"}}, RiskDown: [][]string{{"destructive"}}}
	if r.Destructive(false) {
		t.Error("up has no destructive mark")
	}
	if !r.Destructive(true) {
		t.Error("down has a destructive mark")
	}
}

func TestBrokenSequence(t *testing.T) {
	raw := strings.Replace(string(sample(t, "shop-v2-v4.migrations.json")), `"version": 3,`, `"version": 5,`, 1)
	_, err := Parse([]byte(raw))
	wantCode(t, err, errs.InvalidBundle)
}

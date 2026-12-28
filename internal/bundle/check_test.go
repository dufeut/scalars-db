package bundle_test

import (
	"encoding/json"
	"errors"
	"strconv"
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

// replaceLast replaces the last occurrence of old, failing the test when
// there is none (so an edited sample cannot make a test pass vacuously).
func replaceLast(t *testing.T, s, old, new string) string {
	t.Helper()
	i := strings.LastIndex(s, old)
	if i < 0 {
		t.Fatalf("sample has no %q", old)
	}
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
	// Each revision is checked, not only the last: flip the first (v3) and
	// the last (v4).
	raw := sample(t, samples[1])
	if !strings.Contains(raw, `"hasProblems": false`) {
		t.Fatal("sample has no hasProblems")
	}
	first := strings.Replace(raw, `"hasProblems": false`, `"hasProblems": true`, 1)
	if e := wantCode(t, checkEdited(t, first, true), errs.HasProblems); e.Version != 3 {
		t.Errorf("first: version = %d", e.Version)
	}
	last := replaceLast(t, raw, `"hasProblems": false`, `"hasProblems": true`)
	if e := wantCode(t, checkEdited(t, last, true), errs.HasProblems); e.Version != 4 {
		t.Errorf("last: version = %d", e.Version)
	}
}

func TestCheckSnapshotMismatch(t *testing.T) {
	raw := replaceLast(t, sample(t, samples[1]), `"scale": 2`, `"scale": 3`)
	e := wantCode(t, checkEdited(t, raw, true), errs.SnapshotMismatch)
	if e.Version != 4 {
		t.Errorf("version = %d", e.Version)
	}
}

func TestCheckScalarsTooOld(t *testing.T) {
	raw := strings.Replace(sample(t, samples[1]), `"scalarsVersion": "0.12.0"`, `"scalarsVersion": "99.0.0"`, 1)
	wantCode(t, checkEdited(t, raw, true), errs.ScalarsTooOld)
	raw = strings.Replace(sample(t, samples[1]), `"scalarsVersion": "0.12.0"`, `"scalarsVersion": "0.9.9"`, 1)
	if err := checkEdited(t, raw, true); err != nil {
		t.Errorf("older scalars must pass: %v", err)
	}
	raw = strings.Replace(sample(t, samples[1]), `"scalarsVersion": "0.12.0"`, `"scalarsVersion": "latest"`, 1)
	wantCode(t, checkEdited(t, raw, true), errs.InvalidBundle)
}

func TestCheckUnsupportedDB(t *testing.T) {
	raw := strings.Replace(sample(t, samples[1]), `"tables": "schema"`, `"tables": "x"`, 1)
	wantCode(t, checkEdited(t, raw, false), errs.UnsupportedSetting)
}

// An unsupported $db reached only in a later snapshot is refused and tied to
// that revision.
func TestCheckUnsupportedDBInSnapshot(t *testing.T) {
	raw := editRevision(t, sample(t, samples[1]), func(rev *jsonx.Object) {
		add := func(key string, step any) {
			v, _ := rev.Get(key)
			rev.Set(key, append(v.([]any), step))
			rv, _ := rev.Get("risk")
			r, _ := rv.(*jsonx.Object).Get(key)
			rv.(*jsonx.Object).Set(key, append(r.([]any), []any{}))
		}
		up, down := jsonx.NewObject(), jsonx.NewObject()
		for _, kv := range [][2]string{{"kind", "set_db"}, {"key", "tables"}, {"from", "schema"}, {"to", "x"}} {
			up.Set(kv[0], kv[1])
		}
		for _, kv := range [][2]string{{"kind", "set_db"}, {"key", "tables"}, {"from", "x"}, {"to", "schema"}} {
			down.Set(kv[0], kv[1])
		}
		target := jsonx.NewObject()
		target.Set("level", "project")
		up.Set("target", target)
		down.Set("target", target.Clone())
		add("up", up)
		// down undoes up in reverse order, so the inverse goes first.
		dv, _ := rev.Get("down")
		rev.Set("down", append([]any{down}, dv.([]any)...))
		rv, _ := rev.Get("risk")
		rd, _ := rv.(*jsonx.Object).Get("down")
		rv.(*jsonx.Object).Set("down", append([]any{[]any{}}, rd.([]any)...))
		sv, _ := rev.Get("snapshot")
		db, _ := sv.(*jsonx.Object).Get("$db")
		db.(*jsonx.Object).Set("tables", "x")
	})
	e := wantCode(t, checkEdited(t, raw, true), errs.UnsupportedSetting)
	if e.Version != 4 {
		t.Errorf("version = %d, message = %q", e.Version, e.Message)
	}
}

// base is unhashed; a base that differs in meaning fails the replay.
func TestCheckTamperedBase(t *testing.T) {
	for _, n := range samples {
		// Each edit reports false when the sample's base has nothing to edit.
		cases := map[string]func(base *jsonx.Object) bool{
			"extra domain": func(base *jsonx.Object) bool { base.Set("extra", jsonx.NewObject()); return true },
			"changed field": func(base *jsonx.Object) bool {
				d, ok := base.Get("auth")
				if !ok {
					return false
				}
				m, _ := d.(*jsonx.Object).Get("account")
				m.(*jsonx.Object).Set("email", "string")
				return true
			},
			"dropped $db": func(base *jsonx.Object) bool {
				_, ok := base.Get("$db")
				base.Delete("$db")
				return ok
			},
		}
		for name, f := range cases {
			v, err := jsonx.Decode([]byte(sample(t, n)))
			if err != nil {
				t.Fatal(err)
			}
			bv, _ := v.(*jsonx.Object).Get("base")
			if !f(bv.(*jsonx.Object)) {
				continue
			}
			out, err := jsonx.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			err = checkEdited(t, string(out), false)
			var e *errs.Error
			if !errors.As(err, &e) || (e.Code != errs.SnapshotMismatch && e.Code != errs.InvalidBundle) {
				t.Errorf("%s, %s: want the replay to refuse, got %v", n, name, err)
			}
		}
	}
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

// A models file only the last snapshot has, which physical.Build refuses
// (table auth.account_pkey against the primary key auth.account_pkey), is
// tied to that revision.
func TestCheckPhysicalBuildLaterSnapshot(t *testing.T) {
	raw := editRevision(t, sample(t, samples[1]), func(rev *jsonx.Object) {
		sv, _ := rev.Get("snapshot")
		auth, _ := sv.(*jsonx.Object).Get("auth")
		index := auth.(*jsonx.Object).Len()
		auth.(*jsonx.Object).Set("account_pkey", jsonx.NewObject())
		step := func(kind string) *jsonx.Object {
			s := jsonx.NewObject()
			s.Set("kind", kind)
			s.Set("domain", "auth")
			s.Set("name", "account_pkey")
			s.Set("definition", jsonx.NewObject())
			s.Set("index", json.Number(strconv.Itoa(index)))
			return s
		}
		up, _ := rev.Get("up")
		rev.Set("up", append(up.([]any), step("add_model")))
		down, _ := rev.Get("down")
		rev.Set("down", append([]any{step("remove_model")}, down.([]any)...))
		rv, _ := rev.Get("risk")
		risk := rv.(*jsonx.Object)
		ru, _ := risk.Get("up")
		risk.Set("up", append(ru.([]any), []any{}))
		rd, _ := risk.Get("down")
		risk.Set("down", append([]any{[]any{}}, rd.([]any)...))
	})
	e := wantCode(t, checkEdited(t, raw, true), errs.InvalidBundle)
	if e.Version != 4 || !strings.Contains(e.Message, "account_pkey") {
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

// $value was the old $kind. Skipping it would turn an address into a table.
func TestCheckRefusesUnknownModelKeys(t *testing.T) {
	for _, name := range []string{"shop-v0-v4.migrations.json", "shop-checkpoint-v2-v4.migrations.json"} { // in a snapshot, in the base
		raw := strings.ReplaceAll(sample(t, name), `"$kind": "embedded"`, `"$value": true`)
		raw = strings.ReplaceAll(raw, `"to": "embedded"`, `"to": "table"`)
		if e := wantCode(t, checkEdited(t, raw, true), errs.InvalidBundle); !strings.Contains(e.Message, "$value") {
			t.Errorf("%s: %v", name, e)
		}
	}
}

// "$kind": "table" says the same as no $kind, so both replay to the same models.
func TestCheckWrittenTableKind(t *testing.T) {
	const noRisk = `"risk":{"up":[[]],"down":[[]]},"hasProblems":false,"createdAt":"2026-01-01T00:00:00.000Z","scalarsVersion":"0.12.0","checksum":""`
	bundle := func(written string) string {
		return `{"format":"scalars-migrations/1","project":{"id":"p","name":"P"},"from":null,"to":{"version":3,"checksum":""},"base":{},"revisions":[
			{"revision":"001","version":1,"name":"a","message":"a",` + noRisk + `,
			 "up":[{"kind":"add_domain","name":"d","contents":{"m":{"$kind":"table","x":"string"}}}],
			 "down":[{"kind":"remove_domain","name":"d","contents":{"m":{"x":"string"}}}],
			 "snapshot":{"d":{"m":{` + written + `"x":"string"}}}},
			{"revision":"002","version":2,"name":"b","message":"b",` + noRisk + `,
			 "up":[{"kind":"set_model_kind","domain":"d","model":"m","from":"table","to":"virtual"}],
			 "down":[{"kind":"set_model_kind","domain":"d","model":"m","from":"virtual","to":"table"}],
			 "snapshot":{"d":{"m":{"$kind":"virtual","x":"string"}}}},
			{"revision":"003","version":3,"name":"c","message":"c",` + noRisk + `,
			 "up":[{"kind":"add_model","domain":"d","name":"n","definition":{"$kind":"table"},"index":1}],
			 "down":[{"kind":"remove_model","domain":"d","name":"n","definition":{"$kind":"table"},"index":1}],
			 "snapshot":{"d":{"m":{"$kind":"virtual","x":"string"},"n":{}}}}]}`
	}
	for _, written := range []string{"", `"$kind":"table",`} {
		if err := checkEdited(t, bundle(written), true); err != nil {
			t.Errorf("snapshot with %q: %v", written, err)
		}
	}
}

// unique is set, follows a rename and is cleared, up and down.
func TestCheckUnique(t *testing.T) {
	const rest = `"risk":{"up":[[]],"down":[[]]},"hasProblems":false,"createdAt":"2026-01-01T00:00:00.000Z","scalarsVersion":"0.12.0","checksum":""`
	const set = `{"kind":"set_db","target":{"level":"model","domain":"d","model":"m"},"key":"unique",`
	raw := `{"format":"scalars-migrations/1","project":{"id":"p","name":"P"},"from":null,"to":{"version":4,"checksum":""},"base":{},"revisions":[
		{"revision":"001","version":1,"name":"a","message":"a",` + rest + `,
		 "up":[{"kind":"add_domain","name":"d","contents":{"m":{"x":"string","y":"string"}}}],
		 "down":[{"kind":"remove_domain","name":"d","contents":{"m":{"x":"string","y":"string"}}}],
		 "snapshot":{"d":{"m":{"x":"string","y":"string"}}}},
		{"revision":"002","version":2,"name":"b","message":"b",` + rest + `,
		 "up":[` + set + `"to":["x",["y","x"]]}],"down":[` + set + `"from":["x",["y","x"]]}],
		 "snapshot":{"d":{"m":{"$db":{"unique":["x",["y","x"]]},"x":"string","y":"string"}}}},
		{"revision":"003","version":3,"name":"c","message":"c",` + rest + `,
		 "up":[{"kind":"rename_field","domain":"d","model":"m","from":"x","to":"z","rewrites":[]}],
		 "down":[{"kind":"rename_field","domain":"d","model":"m","from":"z","to":"x","rewrites":[],"reversed":true}],
		 "snapshot":{"d":{"m":{"$db":{"unique":["z",["y","z"]]},"z":"string","y":"string"}}}},
		{"revision":"004","version":4,"name":"d","message":"d",` + rest + `,
		 "up":[` + set + `"from":["z",["y","z"]]}],"down":[` + set + `"to":["z",["y","z"]]}],
		 "snapshot":{"d":{"m":{"z":"string","y":"string"}}}}]}`
	if err := checkEdited(t, raw, true); err != nil {
		t.Fatal(err)
	}
	bad := replaceLast(t, raw, `["z",["y","z"]]},"z"`, `["x",["y","x"]]},"z"`)
	if e := wantCode(t, checkEdited(t, bad, true), errs.SnapshotMismatch); e.Version != 3 {
		t.Errorf("version = %d", e.Version)
	}
	// A list that does not fit is refused, although a step may leave one.
	list := strings.ReplaceAll(raw, `"y":"string"`, `"y":"any"`)
	if e := wantCode(t, checkEdited(t, list, true), errs.UnsupportedSetting); e.Version != 2 {
		t.Errorf("version = %d: %v", e.Version, e)
	}
}

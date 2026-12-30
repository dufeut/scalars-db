package models

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/contract"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

func obj(t *testing.T, s string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Decode([]byte(s))
	if err != nil {
		t.Fatalf("decode: %v\n%s", err, s)
	}
	o, ok := v.(*jsonx.Object)
	if !ok {
		t.Fatalf("not an object: %s", s)
	}
	return o
}

func step(t *testing.T, s string) Step {
	t.Helper()
	st, err := ParseStep(obj(t, s))
	if err != nil {
		t.Fatalf("ParseStep: %v\n%s", err, s)
	}
	return st
}

func steps(t *testing.T, v any) []Step {
	t.Helper()
	list, ok := v.([]any)
	if !ok {
		t.Fatalf("steps are not a list: %T", v)
	}
	var out []Step
	for _, e := range list {
		o, ok := e.(*jsonx.Object)
		if !ok {
			t.Fatalf("step is not an object: %T", e)
		}
		st, err := ParseStep(o)
		if err != nil {
			t.Fatalf("ParseStep: %v", err)
		}
		out = append(out, st)
	}
	return out
}

type sample struct {
	name string
	base *jsonx.Object
	revs []*jsonx.Object
}

func samples(t *testing.T) []sample {
	t.Helper()
	entries, err := contract.Examples.ReadDir("examples")
	if err != nil || len(entries) == 0 {
		t.Fatalf("examples: %v (%d)", err, len(entries))
	}
	var out []sample
	for _, e := range entries {
		b, err := contract.Examples.ReadFile("examples/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		root := obj(t, string(b))
		base, _ := root.Get("base")
		rv, _ := root.Get("revisions")
		s := sample{name: e.Name(), base: base.(*jsonx.Object)}
		for _, r := range rv.([]any) {
			s.revs = append(s.revs, r.(*jsonx.Object))
		}
		out = append(out, s)
	}
	return out
}

func field(o *jsonx.Object, k string) any {
	v, _ := o.Get(k)
	return v
}

func TestReplayExamples(t *testing.T) {
	for _, s := range samples(t) {
		before, _ := jsonx.Canonical(s.base)
		cur := s.base
		for _, rev := range s.revs {
			next, err := ApplySteps(cur, steps(t, field(rev, "up")))
			if err != nil {
				t.Fatalf("%s rev %v: %v", s.name, field(rev, "version"), err)
			}
			got, err := jsonx.Marshal(next)
			if err != nil {
				t.Fatal(err)
			}
			want, err := jsonx.Marshal(field(rev, "snapshot"))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(want) {
				t.Fatalf("%s rev %v: replay differs from snapshot\ngot  %s\nwant %s", s.name, field(rev, "version"), got, want)
			}
			cur = next
		}
		after, _ := jsonx.Canonical(s.base)
		if string(before) != string(after) {
			t.Fatalf("%s: ApplySteps mutated its input", s.name)
		}
	}
}

func TestDownUndoesUp(t *testing.T) {
	for _, s := range samples(t) {
		var prev any = s.base
		for _, rev := range s.revs {
			snap := field(rev, "snapshot").(*jsonx.Object)
			got, err := ApplySteps(snap, steps(t, field(rev, "down")))
			if err != nil {
				t.Fatalf("%s rev %v down: %v", s.name, field(rev, "version"), err)
			}
			if !jsonx.Equal(got, prev) {
				t.Fatalf("%s rev %v: down does not restore the previous snapshot", s.name, field(rev, "version"))
			}
			prev = snap
		}
	}
}

const renameFile = `{
  "auth": {"user": {"email": "email"}},
  "shop": {"order": {"buyer": {"type": "link", "to": "auth:user"}}}
}`

const renameStep = `{"kind":"rename_model","domain":"auth","from":"user","to":"account","rewrites":[
  {"at":{"domain":"shop","model":"order","field":"buyer","path":["to"]},"from":"auth:user","to":"auth:account"}]%s}`

func TestRenameRewritesReferences(t *testing.T) {
	f := obj(t, renameFile)
	fwd := step(t, strings.Replace(renameStep, "%s", "", 1))
	got, err := ApplyStep(f, fwd)
	if err != nil {
		t.Fatal(err)
	}
	want := obj(t, `{"auth":{"account":{"email":"email"}},"shop":{"order":{"buyer":{"type":"link","to":"auth:account"}}}}`)
	if !jsonx.Equal(got, want) {
		t.Fatalf("forward rename wrong: %s", mustMarshal(got))
	}
	if !jsonx.Equal(f, obj(t, renameFile)) {
		t.Fatal("input mutated")
	}
	// The inverse step: reversed, names swapped, same rewrites.
	back := step(t, `{"kind":"rename_model","domain":"auth","from":"account","to":"user","reversed":true,"rewrites":[
	  {"at":{"domain":"shop","model":"order","field":"buyer","path":["to"]},"from":"auth:user","to":"auth:account"}]}`)
	undone, err := ApplyStep(got, back)
	if err != nil {
		t.Fatal(err)
	}
	if !jsonx.Equal(undone, f) {
		t.Fatalf("reversed rename wrong: %s", mustMarshal(undone))
	}
}

func mustMarshal(v any) string {
	b, _ := jsonx.Marshal(v)
	return string(b)
}

func wantInvalid(t *testing.T, err error, part string) {
	t.Helper()
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != errs.InvalidBundle {
		t.Fatalf("want invalid_bundle, got %v", err)
	}
	if !strings.Contains(e.Message, part) {
		t.Fatalf("message %q lacks %q", e.Message, part)
	}
}

func TestApplyRefusesMismatch(t *testing.T) {
	f := obj(t, `{"a":{"m":{"x":"string","y":"int"}}}`)
	cases := []struct{ name, step, part string }{
		{"remove_field differs", `{"kind":"remove_field","domain":"a","model":"m","name":"x","definition":"int","index":0}`, "differs"},
		{"remove_field missing", `{"kind":"remove_field","domain":"a","model":"m","name":"z","definition":"int","index":0}`, "No field"},
		{"remove_model differs", `{"kind":"remove_model","domain":"a","name":"m","definition":{"x":"string"},"index":0}`, "differs"},
		{"remove_domain differs", `{"kind":"remove_domain","name":"a","contents":{}}`, "differs"},
		{"no domain", `{"kind":"add_model","domain":"zz","name":"n","definition":{},"index":0}`, "No domain"},
		{"model exists", `{"kind":"add_model","domain":"a","name":"m","definition":{},"index":0}`, "exists"},
		{"domain exists", `{"kind":"add_domain","name":"a","contents":{}}`, "exists"},
		{"meta domain", `{"kind":"add_domain","name":"$db","contents":{}}`, "reserved"},
		{"field exists", `{"kind":"add_field","domain":"a","model":"m","name":"x","definition":"int","index":0}`, "exists"},
		{"field index high", `{"kind":"add_field","domain":"a","model":"m","name":"n","definition":"int","index":3}`, "outside"},
		{"change_field from differs", `{"kind":"change_field","domain":"a","model":"m","name":"x","from":"int","to":"text"}`, "not what"},
		{"rename_field conflict", `{"kind":"rename_field","domain":"a","model":"m","from":"x","to":"y","rewrites":[]}`, "already exists"},
		{"rename_field missing", `{"kind":"rename_field","domain":"a","model":"m","from":"q","to":"r","rewrites":[]}`, "no key"},
		{"rename_field meta", `{"kind":"rename_field","domain":"a","model":"m","from":"x","to":"$x","rewrites":[]}`, "$-keys"},
		{"rename_model meta", `{"kind":"rename_model","domain":"a","from":"m","to":"$m","rewrites":[]}`, "reserved"},
		{"rename_domain missing", `{"kind":"rename_domain","from":"q","to":"r","rewrites":[]}`, "No domain"},
		{"rewrite site missing", `{"kind":"rename_field","domain":"a","model":"m","from":"x","to":"w","rewrites":[{"at":{"domain":"a","model":"m","field":"nope","path":[]},"from":"a","to":"b"}]}`, "missing site"},
		{"rewrite site differs", `{"kind":"rename_field","domain":"a","model":"m","from":"x","to":"w","rewrites":[{"at":{"domain":"a","model":"m","field":"y","path":[]},"from":"a","to":"b"}]}`, "does not hold"},
		{"set_model_kind wrong", `{"kind":"set_model_kind","domain":"a","model":"m","from":"embedded","to":"table"}`, "not an embedded"},
		{"reorder wrong from", `{"kind":"reorder_fields","domain":"a","model":"m","from":["y","x"],"to":["x","y"]}`, "order"},
		{"reorder not permutation", `{"kind":"reorder_fields","domain":"a","model":"m","from":["x","y"],"to":["x","x"]}`, "Bad field order"},
		{"reorder short", `{"kind":"reorder_fields","domain":"a","model":"m","from":["x","y"],"to":["y"]}`, "permutation"},
		{"set_db unknown project key", `{"kind":"set_db","target":{"level":"project"},"key":"nope","to":"x"}`, "Unknown setting"},
		{"set_db project not expected", `{"kind":"set_db","target":{"level":"project"},"key":"tables","from":"schema","to":"prefix"}`, "not what"},
		{"set_db unknown field key", `{"kind":"set_db","target":{"level":"field","domain":"a","model":"m","field":"x"},"key":"nope","to":"x"}`, "Unknown setting"},
		{"set_db no field", `{"kind":"set_db","target":{"level":"field","domain":"a","model":"m","field":"q"},"key":"store","to":"x"}`, "No field"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ApplyStep(f, step(t, c.step))
			if err == nil {
				t.Fatalf("applied: %s", mustMarshal(got))
			}
			wantInvalid(t, err, c.part)
		})
	}
	if !jsonx.Equal(f, obj(t, `{"a":{"m":{"x":"string","y":"int"}}}`)) {
		t.Fatal("failed steps mutated the file")
	}
}

func TestApplyBranches(t *testing.T) {
	f := obj(t, `{"a":{"m":{"x":"string","y":"int"}},"$db":{"tables":"schema"}}`)
	cases := []struct{ name, step, want string }{
		{"add_domain", `{"kind":"add_domain","name":"b","contents":{"n":{"k":"int"}}}`,
			`{"a":{"m":{"x":"string","y":"int"}},"$db":{"tables":"schema"},"b":{"n":{"k":"int"}}}`},
		{"remove_domain", `{"kind":"remove_domain","name":"a","contents":{"m":{"x":"string","y":"int"}}}`,
			`{"$db":{"tables":"schema"}}`},
		{"rename_domain", `{"kind":"rename_domain","from":"a","to":"z","rewrites":[]}`,
			`{"z":{"m":{"x":"string","y":"int"}},"$db":{"tables":"schema"}}`},
		{"add_model at 0", `{"kind":"add_model","domain":"a","name":"n","definition":{"q":"int"},"index":0}`,
			`{"a":{"n":{"q":"int"},"m":{"x":"string","y":"int"}},"$db":{"tables":"schema"}}`},
		{"remove_model", `{"kind":"remove_model","domain":"a","name":"m","definition":{"x":"string","y":"int"},"index":0}`,
			`{"a":{},"$db":{"tables":"schema"}}`},
		{"set_model_kind to embedded", `{"kind":"set_model_kind","domain":"a","model":"m","from":"table","to":"embedded"}`,
			`{"a":{"m":{"$kind":"embedded","x":"string","y":"int"}},"$db":{"tables":"schema"}}`},
		{"add_field mid", `{"kind":"add_field","domain":"a","model":"m","name":"n","definition":"bool","index":1,"backfill":false}`,
			`{"a":{"m":{"x":"string","n":"bool","y":"int"}},"$db":{"tables":"schema"}}`},
		{"remove_field", `{"kind":"remove_field","domain":"a","model":"m","name":"x","definition":"string","index":0}`,
			`{"a":{"m":{"y":"int"}},"$db":{"tables":"schema"}}`},
		{"rename_field", `{"kind":"rename_field","domain":"a","model":"m","from":"x","to":"w","rewrites":[]}`,
			`{"a":{"m":{"w":"string","y":"int"}},"$db":{"tables":"schema"}}`},
		{"change_field", `{"kind":"change_field","domain":"a","model":"m","name":"y","from":"int","to":{"type":"decimal","precision":10}}`,
			`{"a":{"m":{"x":"string","y":{"type":"decimal","precision":10}}},"$db":{"tables":"schema"}}`},
		{"project set_db change", `{"kind":"set_db","target":{"level":"project"},"key":"tables","from":"schema","to":"prefix"}`,
			`{"a":{"m":{"x":"string","y":"int"}},"$db":{"tables":"prefix"}}`},
		{"project set_db clears", `{"kind":"set_db","target":{"level":"project"},"key":"tables","from":"schema"}`,
			`{"a":{"m":{"x":"string","y":"int"}}}`},
		{"project set_db adds", `{"kind":"set_db","target":{"level":"project"},"key":"id_default","to":"uuidv7"}`,
			`{"a":{"m":{"x":"string","y":"int"}},"$db":{"tables":"schema","id_default":"uuidv7"}}`},
		{"field set_db makes object", `{"kind":"set_db","target":{"level":"field","domain":"a","model":"m","field":"x"},"key":"store","to":"array"}`,
			`{"a":{"m":{"x":{"type":"string","$db":{"store":"array"}},"y":"int"}},"$db":{"tables":"schema"}}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ApplyStep(f, step(t, c.step))
			if err != nil {
				t.Fatal(err)
			}
			if !jsonx.Equal(got, obj(t, c.want)) {
				t.Fatalf("got %s", mustMarshal(got))
			}
			// Key order matters for field and model order.
			if mustMarshal(got) != mustMarshal(obj(t, c.want)) {
				t.Fatalf("order differs: got %s want %s", mustMarshal(got), c.want)
			}
		})
	}

	// Field-level set_db collapses to the type string when $db empties.
	g := obj(t, `{"a":{"m":{"x":{"type":"string","$db":{"store":"array"}}}}}`)
	got, err := ApplyStep(g, step(t, `{"kind":"set_db","target":{"level":"field","domain":"a","model":"m","field":"x"},"key":"store","from":"array"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !jsonx.Equal(got, obj(t, `{"a":{"m":{"x":"string"}}}`)) {
		t.Fatalf("no collapse: %s", mustMarshal(got))
	}

	// reorder keeps $kind first.
	h := obj(t, `{"a":{"m":{"$kind":"embedded","x":"string","y":"int"}}}`)
	got, err = ApplyStep(h, step(t, `{"kind":"reorder_fields","domain":"a","model":"m","from":["x","y"],"to":["y","x"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if mustMarshal(got) != `{"a":{"m":{"$kind":"embedded","y":"int","x":"string"}}}` {
		t.Fatalf("reorder: %s", mustMarshal(got))
	}
}

func TestParseStepRefusesBadShapes(t *testing.T) {
	for _, s := range []string{
		`{}`,
		`{"kind":"nope"}`,
		`{"kind":"add_field","domain":"a","model":"m","name":"n","definition":"int"}`,
		`{"kind":"add_field","domain":"a","model":"m","name":"n","definition":"int","index":1.5}`,
		`{"kind":"rename_model","domain":"a","from":"m","to":"n"}`,
		`{"kind":"set_db","target":{"level":"field"},"key":"store"}`,
		`{"kind":"add_field","domain":"a","model":"m","name":"n","definition":"int","index":1,"reversed":true}`,
		`{"kind":"change_field","domain":"a","model":"m","name":"n","from":"int","to":"text","reversed":true}`,
		`{"kind":"rename_field","domain":"a","model":"m","from":"x","to":"y","rewrites":[{"at":{"domain":"a","model":"m","field":"f","path":[0.5]},"from":"a","to":"b"}]}`,
	} {
		if _, err := ParseStep(obj(t, s)); err == nil {
			t.Fatalf("parsed %s", s)
		}
	}
}

func TestResolveCopy(t *testing.T) {
	f := obj(t, `{
	  "billing": {"invoice": {"status": {"type":"enum","values":["a","b"]}}},
	  "shop": {"order": {"state": "billing:invoice.status", "mine": "invoice.status"}}
	}`)
	cat := catalog.Default()
	r := Resolve(f, "shop", "billing:invoice.status", cat)
	if r.Kind != Plain || r.Type == nil || r.Type.Name != "enum" || r.Source != "billing:invoice.status" {
		t.Fatalf("got %+v", r)
	}
	src, _ := f.Get("billing")
	def, _ := src.(*jsonx.Object).Get("invoice")
	status, _ := def.(*jsonx.Object).Get("status")
	if !jsonx.Equal(r.Def, status) {
		t.Fatalf("Def should be the source definition, got %v", r.Def)
	}
	// A copy written without a domain stays in the field's own domain.
	if r2 := Resolve(f, "billing", "invoice.status", cat); r2.Kind != Plain || r2.Source != "billing:invoice.status" {
		t.Fatalf("same-domain copy: %+v", r2)
	}
	// Copy chains and cycles.
	g := obj(t, `{"d":{"m":{"a":"d:m.b","b":"d:m.a","c":"d:m.a","e":"int"},"n":{"x":"d:m.e"}}}`)
	if r := Resolve(g, "d", "d:m.a", cat); r.Kind != Unknown {
		t.Fatalf("cycle should be unknown: %+v", r)
	}
	if r := Resolve(g, "d", "d:n.x", cat); r.Kind != Plain || r.Type.Name != "int32" {
		t.Fatalf("chain: %+v", r)
	}
	if r := Resolve(g, "d", "d:m.nope", cat); r.Kind != Unknown {
		t.Fatalf("missing source: %+v", r)
	}
}

func TestResolveKinds(t *testing.T) {
	f := obj(t, `{"d":{"addr":{"$kind":"embedded","street":"string"},"ent":{"id2":"int"}}}`)
	cat := catalog.Default()
	def := func(s string) any {
		v, err := jsonx.Decode([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if r := Resolve(f, "d", def(`"addr"`), cat); r.Kind != Embedded || r.Domain != "d" || r.Model != "addr" {
		t.Fatalf("value: %+v", r)
	}
	if r := Resolve(f, "x", def(`"d:addr"`), cat); r.Kind != Embedded || r.Domain != "d" {
		t.Fatalf("value cross-domain: %+v", r)
	}
	if r := Resolve(f, "d", def(`"ent"`), cat); r.Kind != Unknown {
		t.Fatalf("table as type: %+v", r)
	}
	if r := Resolve(f, "d", def(`"string"`), cat); r.Kind != Plain || r.Type.Name != "string" {
		t.Fatalf("plain: %+v", r)
	}
	if r := Resolve(f, "d", def(`"???"`), cat); r.Kind != Unknown {
		t.Fatalf("junk: %+v", r)
	}
	l := Resolve(f, "d", def(`{"type":"list","items":"string"}`), cat)
	if l.Kind != List || l.Items == nil || l.Items.Kind != Plain {
		t.Fatalf("list: %+v", l)
	}
	l = Resolve(f, "d", def(`{"type":"list","items":{"type":"addr"}}`), cat)
	if l.Kind != List || l.Items.Kind != Embedded {
		t.Fatalf("list of value: %+v", l)
	}
}

func TestResolveLink(t *testing.T) {
	f := obj(t, `{"auth":{"user":{"email":"email"}}}`)
	cat := catalog.Default()
	d, _ := jsonx.Decode([]byte(`{"type":"link","to":"auth:user","many":true}`))
	r := Resolve(f, "shop", d, cat)
	if r.Kind != Link || !r.Many || r.One || r.Domain != "auth" || r.Model != "user" {
		t.Fatalf("got %+v", r)
	}
	d, _ = jsonx.Decode([]byte(`{"type":"link","to":"user","one":true}`))
	r = Resolve(f, "auth", d, cat)
	if r.Kind != Link || r.Many || !r.One || r.Domain != "auth" || r.Model != "user" {
		t.Fatalf("same-domain: %+v", r)
	}
}

func TestIsNullable(t *testing.T) {
	f := obj(t, `{"d":{"m":{"a":{"type":"string","nullable":true},"b":"d:m.a","c":{"type":"d:m.a","nullable":false},"e":"string"}}}`)
	cat := catalog.Default()
	get := func(k string) any {
		d, _ := f.Get("d")
		m, _ := d.(*jsonx.Object).Get("m")
		v, _ := m.(*jsonx.Object).Get(k)
		return v
	}
	for k, want := range map[string]bool{"a": true, "b": true, "c": false, "e": false} {
		if got := IsNullable(f, "d", get(k), cat); got != want {
			t.Errorf("%s: got %v", k, got)
		}
	}
}

// Indexes are read as Number.isInteger reads them: 1.0 and 1e0 are 1.
func TestParseStepIntegerForms(t *testing.T) {
	for _, n := range []string{"1", "1.0", "1e0", "10e-1"} {
		s := step(t, `{"kind":"add_field","domain":"a","model":"m","name":"n","definition":"int","index":`+n+`}`)
		if s.Index != 1 {
			t.Errorf("index %s read as %d", n, s.Index)
		}
		r := step(t, `{"kind":"rename_field","domain":"a","model":"m","from":"x","to":"y","rewrites":[{"at":{"domain":"a","model":"m","field":"f","path":["k",`+n+`]},"from":"a","to":"b"}]}`)
		if got := r.Rewrites[0].Path; len(got) != 2 || got[1] != 1 {
			t.Errorf("path index %s read as %v", n, got)
		}
	}
}

func TestCheckDB(t *testing.T) {
	cat := catalog.Default()
	ok := obj(t, `{
	  "$db": {"tables":"schema"},
	  "d": {
	    "addr": {"$kind": "embedded", "s": "string"},
	    "u": {"id2": "int"},
	    "m": {
	      "a": {"type":"addr","$db":{"store":"columns"}},
	      "l": {"type":"list","items":"string","$db":{"store":"array"}},
	      "k": {"type":"link","to":"u","$db":{"on_delete":"cascade"}},
	      "n": {"type":"link","to":"u","nullable":true,"$db":{"on_delete":"set_null"}}
	    }
	  }
	}`)
	if err := CheckDB(ok, cat); err != nil {
		t.Fatal(err)
	}
	// A "$db" key inside data (not a definition) is not a setting.
	data := obj(t, `{"d":{"m":{"a":{"type":"string","note":{"$db":"x"},"items_like":[{"$db":1}]}}}}`)
	if err := CheckDB(data, cat); err != nil {
		t.Fatalf("data refused: %v", err)
	}
	bad := map[string]string{
		"store on plain":       `{"d":{"m":{"a":{"type":"string","$db":{"store":"columns"}}}}}`,
		"store bad value":      `{"d":{"addr":{"$kind":"embedded"},"m":{"a":{"type":"addr","$db":{"store":"array"}}}}}`,
		"set_null on required": `{"d":{"u":{"i":"int"},"m":{"k":{"type":"link","to":"u","$db":{"on_delete":"set_null"}}}}}`,
		"set_null on many":     `{"d":{"u":{"i":"int"},"m":{"k":{"type":"link","to":"u","many":true,"$db":{"on_delete":"set_null"}}}}}`,
		"no_action on many":    `{"d":{"u":{"i":"int"},"m":{"k":{"type":"link","to":"u","many":true,"$db":{"on_delete":"no_action"}}}}}`,
		"another word on many": `{"d":{"u":{"i":"int"},"m":{"k":{"type":"link","to":"u","many":true,"$db":{"on_delete":"keep"}}}}}`,
		"unknown field key":    `{"d":{"m":{"a":{"type":"string","$db":{"nope":"x"}}}}}`,
		"project bad value":    `{"$db":{"tables":"nope"},"d":{}}`,
		"project bad key":      `{"$db":{"nope":"x"},"d":{}}`,
		"model level":          `{"d":{"m":{"$db":{"store":"jsonb"}}}}`,
		"domain level":         `{"d":{"$db":{"tables":"bogus"},"m":{"a":"int"}}}`,
		"nested in items":      `{"d":{"m":{"l":{"type":"list","items":{"type":"string","$db":{"anything":"x"}}}}}}`,
		"nested deeper":        `{"d":{"m":{"l":{"type":"list","items":{"type":"list","items":{"type":"string","$db":{}}}}}}}`,
		"non-string value":     `{"$db":{"tables":1},"d":{}}`,
		"virtual model":        `{"d":{"m":{"$kind":"virtual","$db":{"unique":["a"]},"a":"int"}}}`,
		"virtual field":        `{"d":{"u":{"i":"int"},"m":{"$kind":"virtual","k":{"type":"link","to":"u","$db":{"on_delete":"cascade"}}}}}`,
	}
	for name, s := range bad {
		err := CheckDB(obj(t, s), cat)
		var e *errs.Error
		if !errors.As(err, &e) || e.Code != errs.UnsupportedSetting {
			t.Errorf("%s: want unsupported_setting, got %v", name, err)
		}
	}
	// The place is named.
	err := CheckDB(obj(t, bad["store on plain"]), cat)
	if !strings.Contains(err.Error(), "d:m.a") || !strings.Contains(err.Error(), "store") {
		t.Fatalf("message should name the place: %v", err)
	}
}

func TestModelHelpers(t *testing.T) {
	m := obj(t, `{"$kind":"embedded","$db":{},"a":"int","b":"int"}`)
	if IsTable(m) {
		t.Fatal("an embedded model is not a table")
	}
	if !IsTable(obj(t, `{"a":"int"}`)) || !IsTable(obj(t, `{"$kind":"table","a":"int"}`)) {
		t.Fatal("table expected")
	}
	if got := strings.Join(Fields(m), ","); got != "a,b" {
		t.Fatalf("Fields = %s", got)
	}
}

func TestCopyChains(t *testing.T) {
	chain := func(n int) *jsonx.Object {
		var b strings.Builder
		b.WriteString(`{"app": {"e": {`)
		for i := range n {
			fmt.Fprintf(&b, `"f%d": "e.f%d", `, i, i+1)
		}
		fmt.Fprintf(&b, `"f%d": {"type": "string", "nullable": true}}}}`, n)
		return obj(t, b.String())
	}
	cat := catalog.Default()
	for n, want := range map[int]Kind{2: Plain, maxCopies - 1: Plain, maxCopies + 1: Unknown} {
		f := chain(n)
		if got := Resolve(f, "app", "e.f0", cat).Kind; got != want {
			t.Errorf("%d copies: kind %v, want %v", n, got, want)
		}
		if got := IsNullable(f, "app", "e.f0", cat); got != (want == Plain) {
			t.Errorf("%d copies: nullable %v", n, got)
		}
	}
	loop := obj(t, `{"app": {"e": {"a": "e.b", "b": "e.a"}}}`)
	if got := Resolve(loop, "app", "e.a", cat).Kind; got != Unknown {
		t.Errorf("loop: kind %v", got)
	}
}

func TestKindOf(t *testing.T) {
	for s, want := range map[string]string{
		`{"a":"int"}`:          KindTable,
		`{"$kind":"table"}`:    KindTable,
		`{"$kind":"embedded"}`: KindEmbedded,
		`{"$kind":"virtual"}`:  KindVirtual,
	} {
		if got, err := KindOf(obj(t, s)); err != nil || got != want {
			t.Errorf("%s: %q, %v", s, got, err)
		}
	}
	for _, s := range []string{`{"$kind":"value"}`, `{"$kind":true}`, `{"$kind":null}`} {
		_, err := KindOf(obj(t, s))
		wantInvalid(t, err, "$kind")
		if IsTable(obj(t, s)) {
			t.Errorf("%s counts as a table", s)
		}
	}
}

func TestSetModelKind(t *testing.T) {
	model := map[string]string{
		KindTable:    `{"a":{"m":{"x":"string"}}}`,
		KindEmbedded: `{"a":{"m":{"$kind":"embedded","x":"string"}}}`,
		KindVirtual:  `{"a":{"m":{"$kind":"virtual","x":"string"}}}`,
	}
	set := func(from, to string) Step {
		return step(t, fmt.Sprintf(`{"kind":"set_model_kind","domain":"a","model":"m","from":%q,"to":%q}`, from, to))
	}
	for from, start := range model {
		for to, want := range model {
			if from == to {
				continue
			}
			got, err := ApplyStep(obj(t, start), set(from, to))
			if err != nil {
				t.Fatalf("%s to %s: %v", from, to, err)
			}
			if mustMarshal(got) != want {
				t.Errorf("%s to %s: got %s", from, to, mustMarshal(got))
			}
			if _, err := ApplyStep(obj(t, start), set(to, from)); err == nil {
				t.Errorf("a wrong from (%s, is %s) was applied", to, from)
			}
		}
	}
	// "table" may be written out.
	got, err := ApplyStep(obj(t, `{"a":{"m":{"$kind":"table","x":"string"}}}`), set(KindTable, KindVirtual))
	if err != nil || mustMarshal(got) != model[KindVirtual] {
		t.Errorf("from a written table: %v, %v", got, err)
	}
	if _, err := ParseStep(obj(t, `{"kind":"set_model_kind","domain":"a","model":"m","from":"entity","to":"value"}`)); err == nil {
		t.Error("the old kinds were parsed")
	}
}

func TestCheckKinds(t *testing.T) {
	cat := catalog.Default()
	const v, e, u = `"v":{"$kind":"virtual","s":"string"}`, `"e":{"$kind":"embedded","s":"string"}`, `"u":{"s":"string"}`
	for name, s := range map[string]string{
		"written table":                `{"d":{"m":{"$kind":"table","s":"string"}}}`,
		"$db on a model":               `{"d":{"m":{"$db":{},"s":"string"}}}`,
		"virtual holds all":            `{"d":{` + v + `,` + e + `,` + u + `,"m":{"$kind":"virtual","a":"v","b":"e","c":"u.s","d":"v.s","l":{"type":"list","items":"v"},"k":{"type":"link","to":"u","many":true}}}}`,
		"link to a table":              `{"d":{` + u + `,"m":{"k":{"type":"link","to":"u"}}}}`,
		"a copy cycle ends":            `{"d":{"m":{"a":"m.b","b":"m.a"}}}`,
		"unknown types are not judged": `{"d":{"m":{"a":"nope","b":"x:y.z","k":{"type":"link","to":"gone"}}}}`,
	} {
		if err := CheckKinds(obj(t, s), cat); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, c := range map[string]struct{ file, place string }{
		"$value":                     {`{"d":{"m":{"$value":true,"s":"string"}}}`, "d:m"},
		"misspelled":                 {`{"d":{"m":{"$knd":"virtual","s":"string"}}}`, "d:m"},
		"unknown kind":               {`{"d":{"m":{"$kind":"value","s":"string"}}}`, "d:m"},
		"virtual in a table":         {`{"d":{` + v + `,"m":{"f":"v"}}}`, "d:m.f"},
		"virtual in an embedded":     {`{"d":{` + v + `,"m":{"$kind":"embedded","f":"v"}}}`, "d:m.f"},
		"from another domain":        {`{"d":{` + v + `},"o":{"m":{"f":"d:v"}}}`, "o:m.f"},
		"in a list":                  {`{"d":{` + v + `,"m":{"f":{"type":"list","items":"v"}}}}`, "d:m.f"},
		"in a list of lists":         {`{"d":{` + v + `,"m":{"f":{"type":"list","items":{"type":"list","items":{"type":"v"}}}}}}`, "d:m.f"},
		"a copy from a virtual":      {`{"d":{` + v + `,"m":{"f":"v.s"}}}`, "d:m.f"},
		"a copy of a copy":           {`{"d":{` + v + `,"w":{"$kind":"virtual","c":"v.s"},"m":{"f":"w.c"}}}`, "d:m.f"},
		"a link to an embedded":      {`{"d":{` + e + `,"m":{"f":{"type":"link","to":"e"}}}}`, "d:m.f"},
		"a link to a virtual":        {`{"d":{` + v + `,"m":{"f":{"type":"link","to":"v","many":true}}}}`, "d:m.f"},
		"a type word beside items":   {`{"d":{` + v + `,"m":{"f":{"type":"v","items":"string"}}}}`, "d:m.f"},
		"a copy inside a list":       {`{"d":{` + v + `,"m":{"f":{"type":"list","items":"v.s"}}}}`, "d:m.f"},
		"a virtual's link to itself": {`{"d":{"m":{"$kind":"virtual","f":{"type":"link","to":"m"}}}}`, "d:m.f"},
	} {
		t.Run(name, func(t *testing.T) { wantInvalid(t, CheckKinds(obj(t, c.file), cat), c.place) })
	}
}

package openapi

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/bundle"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/shapes"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

var update = flag.Bool("update", false, "rewrite the golden files")

var forms = []shapes.Form{shapes.ForModels, shapes.ForTables}

func write(t *testing.T, f *jsonx.Object, form shapes.Form) string {
	t.Helper()
	cat := catalog.Default()
	all, err := shapes.Build(f, form, cat)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Write("test", 1, all, cat)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func text(t *testing.T, models string, form shapes.Form) string {
	t.Helper()
	v, err := jsonx.Decode([]byte(models))
	if err != nil {
		t.Fatal(err)
	}
	return write(t, v.(*jsonx.Object), form)
}

func app(t *testing.T, name string) *jsonx.Object {
	t.Helper()
	raw, _ := bundletest.App(name)
	b, err := bundle.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Check(catalog.Default()); err != nil {
		t.Fatal(err)
	}
	return b.Revisions[len(b.Revisions)-1].Snapshot
}

// compiler has doc as "doc.json".
func compiler(t *testing.T, doc string) *jsonschema.Compiler {
	t.Helper()
	v, err := jsonschema.UnmarshalJSON(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	if err := c.AddResource("doc.json", v); err != nil {
		t.Fatal(err)
	}
	return c
}

func components(t *testing.T, doc string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Decode([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := v.(*jsonx.Object).Get("components")
	s, _ := c.(*jsonx.Object).Get("schemas")
	return s.(*jsonx.Object)
}

// valid checks doc against the schema of OpenAPI 3.1, and every component as a
// JSON Schema of its own.
func valid(t *testing.T, doc string) {
	t.Helper()
	raw, err := os.ReadFile("testdata/openapi-3.1.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	spec, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	c := compiler(t, doc)
	if err := c.AddResource("spec.json", spec); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile("spec.json")
	if err != nil {
		t.Fatal(err)
	}
	v, _ := jsonschema.UnmarshalJSON(strings.NewReader(doc))
	if err := s.Validate(v); err != nil {
		t.Errorf("not OpenAPI 3.1: %v", err)
	}
	all := v.(map[string]any)["components"].(map[string]any)["schemas"].(map[string]any)
	for name := range all {
		if _, err := c.Compile("doc.json#/components/schemas/" + name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestGolden(t *testing.T) {
	for _, name := range []string{"expenses", "inspections", "tickets"} {
		for _, form := range forms {
			t.Run(name+" "+string(form), func(t *testing.T) {
				got := write(t, app(t, name), form)
				path := filepath.Join("testdata", "golden", name+"."+string(form)+".json")
				if *update {
					if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				want, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("%v (run with -update to create it)", err)
				}
				if string(want) != got {
					t.Errorf("%s differs:\n%s", path, got)
				}
				valid(t, got)
				if again := write(t, app(t, name), form); again != got {
					t.Error("a second time it differs")
				}
			})
		}
	}
}

// refs are the names of the components that v refers to, through others too.
func refs(v any, all *jsonx.Object, seen map[string]bool) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			refs(e, all, seen)
		}
	case *jsonx.Object:
		for _, k := range x.Keys() {
			e, _ := x.Get(k)
			if s, ok := e.(string); ok && k == "$ref" {
				name := strings.TrimPrefix(s, "#/components/schemas/")
				if !seen[name] {
					seen[name] = true
					next, _ := all.Get(name)
					refs(next, all, seen)
				}
				continue
			}
			refs(e, all, seen)
		}
	}
}

func TestEveryShapeIsReferred(t *testing.T) {
	doc := write(t, app(t, "expenses"), shapes.ForModels)
	v, _ := jsonx.Decode([]byte(doc))
	paths, _ := v.(*jsonx.Object).Get("paths")
	all, seen := components(t, doc), map[string]bool{}
	refs(paths, all, seen)
	for _, name := range all.Keys() {
		if !seen[name] {
			t.Errorf("nothing refers to %s", name)
		}
	}
	if len(seen) != all.Len() {
		t.Errorf("%d names are referred to, %d are there", len(seen), all.Len())
	}
}

// try says whether value fits the component name of doc.
func try(t *testing.T, doc, name, value string, fits bool) {
	t.Helper()
	s, err := compiler(t, doc).Compile("doc.json#/components/schemas/" + name)
	if err != nil {
		t.Fatal(err)
	}
	v, err := jsonschema.UnmarshalJSON(strings.NewReader(value))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(v); (err == nil) != fits {
		t.Errorf("%s, %s: want fits %v, got %v", name, value, fits, err)
	}
}

func TestValues(t *testing.T) {
	doc, tables := write(t, app(t, "expenses"), shapes.ForModels), write(t, app(t, "expenses"), shapes.ForTables)
	const create, change = "ExpensesExpenseCreate", "ExpensesExpenseUpdate"
	try(t, doc, create, `{"title":"Taxi","spent_on":"2026-12-31","amount_cents":"1200"}`, true)
	try(t, doc, create, `{"title":"Taxi","spent_on":"2026-12-31","amount_cents":"1200","comment":null}`, true)
	try(t, doc, create, `{"title":"Taxi","spent_on":"2026-12-31"}`, false)
	try(t, doc, create, `{"title":"Taxi","spent_on":"2026-12-31","amount_cents":"1200","status":"approved"}`, false)
	try(t, doc, create, `{"title":"","spent_on":"2026-12-31","amount_cents":"1200"}`, false)
	try(t, doc, create, `{"title":"Taxi","spent_on":"2026-12-31","amount_cents":1200}`, false)
	try(t, tables, create, `{"title":"Taxi","spent_on":"2026-12-31","amount_cents":1200}`, true)
	try(t, tables, create, `{"title":"Taxi","spent_on":"2026-12-31","amount_cents":0}`, false)
	try(t, doc, change, `{"status":"submitted"}`, true)
	try(t, doc, change, `{"status":"lost"}`, false)
	try(t, doc, change, `{}`, true)
	try(t, doc, change, `{"id":"018f4b2c-9c1e-7a3b-8f2d-1a2b3c4d5e6f"}`, false)

	const row = `{"id":"018f4b2c-9c1e-7a3b-8f2d-1a2b3c4d5e6f","title":"Taxi","spent_on":"2026-12-31","category":"travel","amount_cents":"1200","currency":"USD",
	 "status":"draft","created_at":"2026-12-31T09:00:00Z","workspace_id":"018f4b2c-9c1e-7a3b-8f2d-1a2b3c4d5e6f","created_by":null`
	try(t, doc, "ExpensesExpense", row+`,"comment":null}`, true)
	try(t, doc, "ExpensesExpense", row+`}`, false)                         // a row has every field
	try(t, doc, "ExpensesExpense", row+`,"comment":null,"later":1}`, true) // and may get more
}

func TestBigNumbers(t *testing.T) {
	const m = `{"a":{"m":{"n":{"type":"int64","lte":"9223372036854775807","$db":{"default":"9007199254740993"}},
	 "d":{"type":"decimal","gt":"0.10","precision":10,"scale":2,"$db":{"default":1.5}}}}}`
	for form, parts := range map[shapes.Form][]string{
		shapes.ForModels: {`"default": "9007199254740993"`, `"lte": "9223372036854775807"`, `"default": "1.5"`, `"gt": "0.10"`, `"precision": 10`},
		shapes.ForTables: {`"default": 9007199254740993`, `"maximum": 9223372036854775807`, `"default": 1.5`, `"exclusiveMinimum": 0.10`, `"scale": 2`},
	} {
		got := text(t, m, form)
		valid(t, got)
		for _, p := range parts {
			if !strings.Contains(got, p) {
				t.Errorf("%s: no %s in\n%s", form, p, got)
			}
		}
	}
}

func TestKinds(t *testing.T) {
	const m = `{"s":{"tag":{"name":"string"},"line":{"$kind":"embedded","qty":{"type":"int32","gte":1},"size":{"type":"enum","values":["s","m"],"nullable":true}},
	 "o":{"tags":{"type":"link","to":"tag","many":true,"nullable":true},"tag":{"type":"link","to":"tag","one":true,"nullable":true},
	  "lines":{"type":"array","items":"line","min":1},"words":{"type":"array","items":{"type":"string","nullable":true,"max":5}},
	  "sizes":{"type":"array","items":{"type":"enum","values":["s","m"]}},"mail":{"type":"email","nullable":true},"free":"any","box":{"type":"object","max":2},
	  "name":{"type":"string","blank":false},"file":"binary"}}}`
	doc, tables := text(t, m, shapes.ForModels), text(t, m, shapes.ForTables)
	valid(t, doc)
	valid(t, tables)
	const id = `"018f4b2c-9c1e-7a3b-8f2d-1a2b3c4d5e6f"`
	const good = `"lines":[{"qty":1,"size":null}],"words":["a",null],"sizes":["s"],"free":[1],"box":{},"name":"x","file":"aGk="`
	try(t, doc, "SOCreate", `{`+good+`}`, true)
	try(t, doc, "SOCreate", `{`+good+`,"tags":[`+id+`],"tag":`+id+`,"mail":"a@b.co"}`, true)
	try(t, doc, "SOCreate", `{`+good+`,"tags":null,"tag":null,"mail":null}`, true)
	for _, bad := range []string{`"tags":[` + id + `,` + id + `]`, `"tag":"x"`, `"mail":"x"`, `"lines":[]`, `"lines":[{"qty":0}]`, `"words":["toolong"]`, `"sizes":["l"]`, `"box":{"a":1,"b":2,"c":3}`} {
		try(t, doc, "SOUpdate", `{`+bad+`}`, false)
	}
	try(t, tables, "SOUpdate", `{"file":"\\x6869","tag_id":`+id+`}`, true)
	for _, p := range []string{`"to": "s:tag"`, `"many": true`, `"one": true`, `"blank": false`} {
		if !strings.Contains(doc, p) {
			t.Errorf("no %s", p)
		}
	}
}

func TestNothing(t *testing.T) { valid(t, text(t, `{}`, shapes.ForModels)) }

func TestNameOfAType(t *testing.T) {
	v, _ := jsonx.Decode([]byte(`{"scalar":{"country":{"code":"country"}}}`))
	cat := catalog.Default()
	all, err := shapes.Build(v.(*jsonx.Object), shapes.ForModels, cat)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Write("x", 1, all, cat); err == nil || !strings.Contains(err.Error(), "scalar:country") {
		t.Errorf("a model with the name of a type: %v", err)
	}
}

func TestDefaultWithAnExponent(t *testing.T) {
	const m = `{"a":{"m":{"n":{"type":"int64","$db":{"default":"1e3"}},"s":{"type":"string","$db":{"default":"1e3"}}}}}`
	doc := text(t, m, shapes.ForModels)
	if strings.Count(doc, `"default": "1e3"`) != 2 || !strings.Contains(doc, `"x-scalars": {
              "default": "1e3"`) && !strings.Contains(doc, `"x-scalars": {
            "default": "1e3"`) {
		t.Errorf("the one of the int64 belongs in x-scalars:\n%s", doc)
	}
}

// Two fields can have the same values and other moves.
func TestMovesOfACopy(t *testing.T) {
	const m = `{"$db":{"access":"workspace"},"a":{
	 "o":{"status":{"type":"enum","values":["x","y"],"$db":{"default":"x","set":"later","moves":{"x":["y"]}}}},
	 "p":{"st":{"type":"o.status","$db":{"default":"y","set":"later","moves":{"y":["x"]}}}},
	 "log":{"was":"o.status"}}}`
	all := components(t, text(t, m, shapes.ForModels))
	at := func(name string) string {
		v, _ := all.Get(name)
		raw, err := jsonx.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for name, part := range map[string]string{"AOUpdate": "From x: y. From y: nothing.", "APUpdate": "From x: nothing. From y: x."} {
		if !strings.Contains(at(name), part) {
			t.Errorf("%s doesn't say %q: %s", name, part, at(name))
		}
	}
	for _, name := range []string{"AOStatus", "ALogUpdate", "AOCreate"} {
		if strings.Contains(at(name), "From ") {
			t.Errorf("%s says moves: %s", name, at(name))
		}
	}
}

// Who reads a row must not break when an embedded model in it gets a field.
func TestEmbeddedMayGetMore(t *testing.T) {
	doc := text(t, `{"a":{"e":{"$kind":"embedded","x":"string"},"m":{"e":"e"}}}`, shapes.ForModels)
	const id = `"018f4b2c-9c1e-7a3b-8f2d-1a2b3c4d5e6f"`
	try(t, doc, "AM", `{"id":`+id+`,"e":{"x":"a","later":1}}`, true)
	try(t, doc, "AM", `{"id":`+id+`,"e":{}}`, false)
	try(t, doc, "AMCreate", `{"e":{"x":"a"},"later":1}`, false)
}

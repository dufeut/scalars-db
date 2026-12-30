package contract_test

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/contract"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func schemaOf(t *testing.T, at string) *jsonschema.Schema {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(contract.Schema))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("schema.json", doc); err != nil {
		t.Fatal(err)
	}
	sch, err := c.Compile("schema.json" + at)
	if err != nil {
		t.Fatal(err)
	}
	return sch
}

func TestDefaultMatchesSchema(t *testing.T) {
	fits := func(at, text string) bool {
		v, err := jsonschema.UnmarshalJSON(strings.NewReader(text))
		if err != nil {
			t.Fatal(err)
		}
		return schemaOf(t, at).Validate(v) == nil
	}
	for v, want := range map[string]bool{`"open"`: true, `false`: true, `3`: true, `null`: false, `{}`: false} {
		if got := fits("#/$defs/fieldDef", `{"type":"string","$db":{"default":`+v+`}}`); got != want {
			t.Errorf("a field with %s: %t", v, got)
		}
		if got := fits("#/$defs/step", `{"kind":"set_db","target":{"level":"field","domain":"d","model":"m","field":"a"},"key":"default","to":`+v+`}`); got != want {
			t.Errorf("a step to %s: %t", v, got)
		}
	}
	if fits("#/$defs/fieldDef", `{"type":"string","$db":{"set":3}}`) {
		t.Error("a number for another setting fits")
	}
}

func TestExamplesMatchSchema(t *testing.T) {
	sch := schemaOf(t, "")
	entries, err := fs.ReadDir(contract.Examples, "examples")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".migrations.json") {
			continue
		}
		n++
		raw, err := fs.ReadFile(contract.Examples, "examples/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		if err := sch.Validate(inst); err != nil {
			t.Errorf("%s: %v", e.Name(), err)
		}
	}
	if n != 6 {
		t.Errorf("expected 6 examples, found %d", n)
	}
}

func TestDBSettingsShape(t *testing.T) {
	var s struct {
		Project struct {
			Tables []string `json:"tables"`
		} `json:"project"`
		Field struct {
			OnDelete map[string][]string `json:"on_delete"`
		} `json:"field"`
	}
	if err := json.Unmarshal(contract.DBSettings, &s); err != nil {
		t.Fatal(err)
	}
	if len(s.Project.Tables) == 0 || s.Project.Tables[0] != "prefix" {
		t.Errorf("project.tables = %v", s.Project.Tables)
	}
	if got := s.Field.OnDelete["many_link"]; !slices.Equal(got, []string{"cascade", "restrict"}) {
		t.Errorf("many_link = %v", got)
	}
	if got := len(s.Field.OnDelete["nullable_link"]); got != 4 {
		t.Errorf("nullable_link has %d entries", got)
	}
}

func TestStatusMatchesSchema(t *testing.T) {
	fits := func(at, text string) bool {
		v, err := jsonschema.UnmarshalJSON(strings.NewReader(text))
		if err != nil {
			t.Fatal(err)
		}
		return schemaOf(t, at).Validate(v) == nil
	}
	objects := []string{"add", "change", "delete", "then", "moves", "needs", "since"}
	const conditions, needs = `{"status":["draft"],"expense.paid":[false]}`, `{"done":{"parts:item.state":["ok"]}}`
	for _, c := range []struct {
		level, key, value string
		want              bool
	}{
		{"model", "add", conditions, true},
		{"model", "add", `{"expense.created_by":"others"}`, true},
		{"model", "add", `{"expense.created_by":"mine"}`, false},
		{"model", "change", conditions, true},
		{"model", "change", `{"expense.created_by":"others"}`, false},
		{"model", "change", `{"created_by":"own"}`, true},
		{"model", "change", `{"status":["draft"],"created_by":"own"}`, true},
		{"model", "change", `{"created_by":["own"]}`, false},
		{"model", "change", `{"status":"own"}`, false},
		{"model", "delete", `{"created_by":"own"}`, true},
		{"model", "add", `{"created_by":"own"}`, false},
		{"field", "since", `{"created_by":"own"}`, false},
		{"model", "change", `{"status":[]}`, false},
		{"model", "change", `{}`, false},
		{"model", "delete", conditions, true},
		{"model", "delete", `"never"`, true},
		{"model", "delete", `"sometimes"`, false},
		{"model", "then", `{"expense.status":"decision"}`, true},
		{"model", "then", `{"expense.status":["approved"]}`, false},
		{"model", "unique", `{"a":["b"]}`, false},
		{"model", "access", `{"a":["b"]}`, false},
		{"field", "moves", `{}`, true},
		{"field", "moves", `{"draft":["submitted"]}`, true},
		{"field", "moves", `{"draft":"submitted"}`, false},
		{"field", "needs", needs, true},
		{"field", "needs", `{"done":["ok"]}`, false},
		{"field", "matches", `"expense.amount_cents"`, true},
		{"field", "matches", `{"a":["b"]}`, false},
		{"field", "since", conditions, true},
		{"field", "since", `"status"`, false},
		{"field", "last_change", `["title","body"]`, true},
		{"field", "last_change", `"any"`, true},
		{"field", "last_change", `"all"`, false},
		{"field", "last_change", `[]`, false},
		{"field", "last_change", `[["a","b"]]`, false},
		{"field", "set", `{"a":["b"]}`, false},
	} {
		model := `{"$db":{"` + c.key + `":` + c.value + `}}`
		if c.level == "field" {
			model = `{"f":{"type":"enum","$db":{"` + c.key + `":` + c.value + `}}}`
		}
		if got := fits("#/$defs/modelDef", model); got != c.want {
			t.Errorf("%s: %t", model, got)
		}
		target := `{"level":"` + c.level + `","domain":"d","model":"m"`
		if c.level == "field" {
			target += `,"field":"f"`
		}
		for _, side := range []string{"from", "to"} {
			step := `{"kind":"set_db","target":` + target + `},"key":"` + c.key + `","` + side + `":` + c.value + `}`
			// What is inside an object is checked in the snapshot.
			inside := strings.HasPrefix(c.value, "{") && slices.Contains(objects, c.key)
			if got := fits("#/$defs/step", step); got != (c.want || inside) {
				t.Errorf("%s: %t", step, got)
			}
		}
	}
}

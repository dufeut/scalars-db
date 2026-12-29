package contract_test

import (
	"bytes"
	"encoding/json"
	"io/fs"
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
	if n != 4 {
		t.Errorf("expected 4 examples, found %d", n)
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
	if got := len(s.Field.OnDelete["nullable_link"]); got != 4 {
		t.Errorf("nullable_link has %d entries", got)
	}
}

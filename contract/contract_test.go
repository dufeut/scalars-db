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

func TestExamplesMatchSchema(t *testing.T) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(contract.Schema))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("schema.json", doc); err != nil {
		t.Fatal(err)
	}
	sch, err := c.Compile("schema.json")
	if err != nil {
		t.Fatal(err)
	}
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
	if n != 3 {
		t.Errorf("expected 3 examples, found %d", n)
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

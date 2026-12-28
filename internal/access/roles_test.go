package access

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/contract"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func rolesFile(roles string) []byte {
	return []byte(`{"format":"scalars-roles/1","roles":` + roles + `}`)
}

func rolesSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(contract.RolesSchema))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("roles.json", doc); err != nil {
		t.Fatal(err)
	}
	return c.MustCompile("roles.json")
}

func fits(t *testing.T, s *jsonschema.Schema, raw []byte) bool {
	t.Helper()
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	return err == nil && s.Validate(v) == nil
}

func TestParseRoles(t *testing.T) {
	schema := rolesSchema(t)
	raw := rolesFile(`{"b":{"*":"read","sales:*":"write","sales:invoice":"full","hr:*":"none"},
		"a_1":{"$members":["read","add"],"$workspace":["change","read"]},"empty":{}}`)
	if !fits(t, schema, raw) {
		t.Error("the schema refuses it")
	}
	r, err := ParseRoles(raw)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a_1", "b", "empty"}; !reflect.DeepEqual(r.Names(), want) {
		t.Errorf("names %v", r.Names())
	}
	want := []Right{
		{"a_1", "$members", []string{"read", "add"}}, {"a_1", "$workspace", []string{"read", "change"}},
		{"b", "*", []string{"read"}}, {"b", "hr:*", []string{}}, {"b", "sales:*", []string{"read", "add", "change"}},
		{"b", "sales:invoice", []string{"read", "add", "change", "delete"}},
	}
	if !reflect.DeepEqual(r.Rights(), want) {
		t.Errorf("rights %+v", r.Rights())
	}

	for name, c := range map[string]struct {
		raw, say string
		onlyHere bool // JSON Schema can't tell
	}{
		"not JSON":            {`{`, "JSON", false},
		"another format":      {`{"format":"scalars-roles/2","roles":{}}`, "scalars-roles/1", false},
		"no roles":            {`{"format":"scalars-roles/1"}`, "roles", false},
		"another key":         {`{"format":"scalars-roles/1","roles":{},"role":{}}`, `"role"`, false},
		"the role owner":      {string(rolesFile(`{"owner":{"*":"full"}}`)), "owner", false},
		"an unknown word":     {string(rolesFile(`{"a":{"*":"all"}}`)), "all", false},
		"own":                 {string(rolesFile(`{"a":{"*":"write own"}}`)), "not built yet", false},
		"own alone":           {string(rolesFile(`{"a":{"*":"own"}}`)), "not built yet", false},
		"an unknown action":   {string(rolesFile(`{"a":{"*":["read","write"]}}`)), "write", false},
		"change without read": {string(rolesFile(`{"a":{"*":["change"]}}`)), "read", false},
		"delete without read": {string(rolesFile(`{"a":{"*":["add","delete"]}}`)), "read", false},
		"an empty list":       {string(rolesFile(`{"a":{"*":[]}}`)), "none", false},
		"an action twice":     {string(rolesFile(`{"a":{"*":["read","read"]}}`)), "twice", false},
		"a number":            {string(rolesFile(`{"a":{"*":1}}`)), "a:", false},
		"a role twice":        {string(rolesFile(`{"a":{},"a":{}}`)), "", true},
		"a capital":           {string(rolesFile(`{"Sales":{}}`)), "Sales", false},
		"a long name":         {string(rolesFile(`{"` + strings.Repeat("a", 64) + `":{}}`)), "63", false},
		"a pattern":           {string(rolesFile(`{"a":{"sales":"read"}}`)), "sales", false},
		"another pattern":     {string(rolesFile(`{"a":{"*:invoice":"read"}}`)), "*:invoice", false},
		"an unknown $":        {string(rolesFile(`{"a":{"$orgs":"read"}}`)), "$orgs", false},
		"rights not a map":    {string(rolesFile(`{"a":"full"}`)), "a", false},
	} {
		_, err := ParseRoles([]byte(c.raw))
		var e *errs.Error
		if !errors.As(err, &e) || e.Code != errs.InvalidRoles || !strings.Contains(e.Message, c.say) {
			t.Errorf("%s: %v, want invalid_roles with %q", name, err, c.say)
		}
		if !c.onlyHere && fits(t, schema, []byte(c.raw)) {
			t.Errorf("%s: the schema lets it through", name)
		}
	}
}

func TestExampleRoles(t *testing.T) {
	raw, err := contract.Examples.ReadFile("examples/desk.roles.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseRoles(raw); err != nil {
		t.Error(err)
	}
	if !fits(t, rolesSchema(t), raw) {
		t.Error("the schema refuses the example")
	}
}

package access

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/contract"
	"github.com/dufeut/scalars-db/internal/bundletest"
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
		"a_1":{"$members":{"add":"all","read":"all"},"$workspace":{"change":"all","read":"all"}},"empty":{},
		"c":{"a:own":{"read":"own"},"a:add":{"add":"all"},"a:mix":{"delete":"own","change":"all","add":"all","read":"all"},"a:both":{"read":"own","delete":"own"}}}`)
	if !fits(t, schema, raw) {
		t.Error("the schema refuses it")
	}
	r, err := ParseRoles(raw)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a_1", "b", "c", "empty"}; !reflect.DeepEqual(r.Names(), want) {
		t.Errorf("names %v", r.Names())
	}
	none := []string{}
	want := []Right{
		{"a_1", "$members", []string{"read", "add"}, none, false}, {"a_1", "$workspace", []string{"read", "change"}, none, false},
		{"b", "*", []string{"read"}, none, false}, {"b", "hr:*", none, none, false}, {"b", "sales:*", []string{"read", "add", "change"}, none, false},
		{"b", "sales:invoice", []string{"read", "add", "change", "delete"}, none, false},
		{"c", "a:add", []string{"add"}, none, false}, {"c", "a:both", []string{"read", "delete"}, []string{"read", "delete"}, false},
		{"c", "a:mix", []string{"read", "add", "change", "delete"}, []string{"delete"}, false}, {"c", "a:own", []string{"read"}, []string{"read"}, false},
	}
	if !reflect.DeepEqual(r.Rights(), want) {
		t.Errorf("rights %+v", r.Rights())
	}

	for name, c := range map[string]struct {
		raw, say string
		onlyHere bool // JSON Schema can't tell
	}{
		"not JSON":             {`{`, "JSON", false},
		"another format":       {`{"format":"scalars-roles/2","roles":{}}`, "scalars-roles/1", false},
		"no roles":             {`{"format":"scalars-roles/1"}`, "roles", false},
		"another key":          {`{"format":"scalars-roles/1","roles":{},"role":{}}`, `"role"`, false},
		"the role owner":       {string(rolesFile(`{"owner":{"*":"full"}}`)), "owner", false},
		"an unknown word":      {string(rolesFile(`{"a":{"*":"all"}}`)), "all", false},
		"own":                  {string(rolesFile(`{"a":{"*":"write own"}}`)), "write own", false},
		"own alone":            {string(rolesFile(`{"a":{"*":"own"}}`)), "own", false},
		"an unknown action":    {string(rolesFile(`{"a":{"*":{"read":"all","write":"all"}}}`)), "write", false},
		"change without read":  {string(rolesFile(`{"a":{"*":{"change":"own"}}}`)), "further than read", false},
		"delete without read":  {string(rolesFile(`{"a":{"*":{"add":"all","delete":"all"}}}`)), "further than read", false},
		"change beyond read":   {string(rolesFile(`{"a":{"*":{"read":"own","change":"all"}}}`)), "further than read", false},
		"delete beyond read":   {string(rolesFile(`{"a":{"*":{"read":"own","delete":"all"}}}`)), "further than read", false},
		"adding one's own":     {string(rolesFile(`{"a":{"*":{"add":"own"}}}`)), `add is only "all"`, false},
		"changing linked":      {string(rolesFile(`{"a":{"*":{"read":"linked","change":"linked"}}}`)), "only for read", false},
		"deleting linked":      {string(rolesFile(`{"a":{"*":{"read":"all","delete":"linked"}}}`)), "only for read", false},
		"adding linked":        {string(rolesFile(`{"a":{"*":{"add":"linked"}}}`)), "only for read", false},
		"change beyond linked": {string(rolesFile(`{"a":{"*":{"read":"linked","change":"all"}}}`)), "further than read", false},
		"linked members":       {string(rolesFile(`{"a":{"$members":{"read":"linked"}}}`)), `only "all"`, false},
		"linked alone":         {string(rolesFile(`{"a":{"*":"linked"}}`)), "linked", false},
		"a capital in linked":  {string(rolesFile(`{"a":{"*":{"read":"Linked"}}}`)), "Linked", false},
		"others":               {string(rolesFile(`{"a":{"*":{"read":"others"}}}`)), "others", false},
		"a list":               {string(rolesFile(`{"a":{"*":["read"]}}`)), "a list is now an object", false},
		"an empty object":      {string(rolesFile(`{"a":{"*":{}}}`)), `write "none"`, false},
		"own members":          {string(rolesFile(`{"a":{"$members":{"read":"own"}}}`)), `only "all"`, false},
		"own workspace":        {string(rolesFile(`{"a":{"$workspace":{"read":"all","change":"own"}}}`)), `only "all"`, false},
		"a number":             {string(rolesFile(`{"a":{"*":1}}`)), "a:", false},
		"a role twice":         {string(rolesFile(`{"a":{},"a":{}}`)), "", true},
		"a capital":            {string(rolesFile(`{"Sales":{}}`)), "Sales", false},
		"a long name":          {string(rolesFile(`{"` + strings.Repeat("a", 64) + `":{}}`)), "63", false},
		"a pattern":            {string(rolesFile(`{"a":{"sales":"read"}}`)), "sales", false},
		"another pattern":      {string(rolesFile(`{"a":{"*:invoice":"read"}}`)), "*:invoice", false},
		"an unknown $":         {string(rolesFile(`{"a":{"$orgs":"read"}}`)), "$orgs", false},
		"rights not a map":     {string(rolesFile(`{"a":"full"}`)), "a", false},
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

func TestOwnOnly(t *testing.T) {
	r, err := ParseRoles(rolesFile(`{"a":{"*":{"read":"own","delete":"own"}},"b":{"*":"read"},"c":{"*":"full","desk:ticket":{"read":"all","delete":"own"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		roles     []string
		model     string
		may, only string
	}{
		{[]string{"a"}, "x:y", "read delete", "read delete"},
		{[]string{"a", "b"}, "x:y", "read delete", "delete"},
		{[]string{"a", "owner"}, "x:y", "read add change delete", ""},
		{[]string{"c"}, "desk:ticket", "read delete", "delete"},
		{[]string{"c"}, "desk:tag", "read add change delete", ""},
		{nil, "x:y", "", ""},
	} {
		if got := strings.Join(r.Of(c.roles, c.model), " "); got != c.may {
			t.Errorf("%v may %q with %s, want %q", c.roles, got, c.model, c.may)
		}
		if got := strings.Join(r.OwnOnly(c.roles, c.model), " "); got != c.only {
			t.Errorf("%v: only one's own %q of %s, want %q", c.roles, got, c.model, c.only)
		}
	}
}

func TestLinked(t *testing.T) {
	raw := rolesFile(`{"l":{"*":{"read":"linked"}},"o":{"*":{"read":"own"}},"a":{"*":"read"},"n":{},
		"near":{"*":{"read":"linked"},"d:*":{"read":"linked","add":"all","change":"own","delete":"own"},"d:m":{"read":"own"}}}`)
	if !fits(t, rolesSchema(t), raw) {
		t.Error("the schema refuses it")
	}
	r, err := ParseRoles(raw)
	if err != nil {
		t.Fatal(err)
	}
	if i := r.Rights()[3]; !i.Linked || !reflect.DeepEqual(i.Own, []string{"read", "change", "delete"}) {
		t.Errorf("rights %+v", r.Rights())
	}
	for _, c := range []struct {
		roles string
		model string
		want  bool
	}{
		{"l", "d:m", true}, {"l o", "d:m", true}, {"o l", "d:m", true}, {"l a", "d:m", false}, {"l owner", "d:m", false}, {"o", "d:m", false},
		{"a", "d:m", false}, {"n", "d:m", false}, {"", "d:m", false}, {"near", "d:m", false}, {"near", "d:x", true}, {"near", "e:x", true},
	} {
		if got := r.Linked(strings.Fields(c.roles), c.model); got != c.want {
			t.Errorf("%q reads %s by what links to it: %v", c.roles, c.model, got)
		}
	}
}

func TestExampleRoles(t *testing.T) {
	if _, err := ParseRoles(contract.RolesExample); err != nil {
		t.Error(err)
	}
	if !fits(t, rolesSchema(t), contract.RolesExample) {
		t.Error("the schema refuses the example")
	}
	for _, app := range []string{"tickets", "expenses", "inspections"} {
		_, roles := bundletest.App(app)
		if _, err := ParseRoles(roles); err != nil || !fits(t, rolesSchema(t), roles) {
			t.Errorf("%s: %v, or the schema refuses it", app, err)
		}
	}
}

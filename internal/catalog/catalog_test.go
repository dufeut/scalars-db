package catalog

import (
	"reflect"
	"testing"

	"github.com/dufeut/scalars-db/internal/jsonx"
)

func settings(t *testing.T, js string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Decode([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	return v.(*jsonx.Object)
}

func TestColumn(t *testing.T) {
	cases := []struct {
		name, typ, settings, col string
		domains                  bool
		wantType                 string
		wantChecks               []string
	}{
		{"decimal typmods", "decimal", `{"precision":12,"scale":2}`, `"total"`, true,
			"numeric(12, 2)", []string{`"total" NOT IN ('NaN', 'Infinity', '-Infinity')`}},
		{"string length", "string", `{"length":200}`, `"name"`, true,
			"scalars.string", []string{`char_length("name") <= 200`}},
		{"phone domain", "phone", `{}`, `"phone"`, true, "scalars.phone", nil},
		{"phone no domains", "phone", `{}`, `"phone"`, false, "text", []string{`scalars.is_phone("phone")`}},
		{"decimal scale only", "decimal", `{"scale":2}`, `"total"`, true, "scalars.decimal", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ty, ok := Default().Lookup(c.typ)
			if !ok {
				t.Fatalf("no type %s", c.typ)
			}
			gotType, gotChecks, err := Default().Column(ty, settings(t, c.settings), c.col, c.domains)
			if err != nil {
				t.Fatal(err)
			}
			if gotType != c.wantType || !reflect.DeepEqual(gotChecks, c.wantChecks) {
				t.Fatalf("got %q %q, want %q %q", gotType, gotChecks, c.wantType, c.wantChecks)
			}
		})
	}
}

func TestColumnEnumErrors(t *testing.T) {
	ty, _ := Default().Lookup("enum")
	if _, _, err := Default().Column(ty, settings(t, `{}`), `"c"`, true); err == nil {
		t.Fatal("want error for enum")
	}
}

func TestColumnBadSettingValue(t *testing.T) {
	ty, _ := Default().Lookup("string")
	if _, _, err := Default().Column(ty, settings(t, `{"length":[1]}`), `"c"`, true); err == nil {
		t.Fatal("want error for unformattable value")
	}
}

func TestLookupAliasAndVersion(t *testing.T) {
	ty, ok := Default().Lookup("varchar")
	if !ok || ty.Name != "string" {
		t.Fatalf("varchar -> %v %v", ty, ok)
	}
	if _, ok := Default().Lookup("nope"); ok {
		t.Fatal("unexpected type")
	}
	if Default().Version != "0.10.0" {
		t.Fatal(Default().Version)
	}
	if SQL() == "" {
		t.Fatal("empty SQL")
	}
}

func TestColumnRejectsNonIntegers(t *testing.T) {
	cases := []struct{ typ, settings string }{
		{"decimal", `{"precision":"2); DROP TABLE x; --"}`},
		{"string", `{"length":"1 OR 1=1"}`},
		{"string", `{"length":true}`},
		{"string", `{"length":-5}`},
		{"string", `{"length":1.5}`},
		{"decimal", `{"precision":1e2}`},
	}
	for _, c := range cases {
		ty, _ := Default().Lookup(c.typ)
		if _, _, err := Default().Column(ty, settings(t, c.settings), `"c"`, true); err == nil {
			t.Errorf("%s %s: want error", c.typ, c.settings)
		}
	}
}

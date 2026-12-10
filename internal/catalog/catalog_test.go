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
		{"decimal typmods no domains", "decimal", `{"precision":12,"scale":2}`, `"total"`, false,
			"numeric(12, 2)", []string{`"total" NOT IN ('NaN', 'Infinity', '-Infinity')`}},
		{"string length no domains", "string", `{"length":200}`, `"name"`, false,
			"varchar", []string{`char_length("name") <= 200`}},
		{"fractional seconds", "date_time", `{"fractional_seconds":3}`, `"at"`, true,
			"timestamptz(3)", []string{`isfinite("at")`}},
		{"fractional seconds no domain check", "time", `{"fractional_seconds":0}`, `"at"`, true,
			"timetz(0)", nil},
		{"column named like a placeholder", "string", `{"length":5}`, `"{length}"`, true,
			"scalars.string", []string{`char_length("{length}") <= 5`}},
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

func lookup(t *testing.T, name string) *Type {
	t.Helper()
	ty, ok := Default().Lookup(name)
	if !ok {
		t.Fatalf("no type %s", name)
	}
	return ty
}

// A type with typmods and several setting checks: checks come in sorted key
// order whatever the settings order, after the domain check.
func TestColumnChecksSortedWithTypmods(t *testing.T) {
	ty := &Type{Name: "made_up", PG: Postgres{
		Domain: "scalars.made_up", Type: "numeric", DomainCheck: "VALUE > 0",
		Typmods: []string{"precision"},
		Checks:  map[string]string{"min": "VALUE >= {min}", "max": "VALUE <= {max}"},
	}}
	want := []string{`"n" > 0`, `"n" <= 9`, `"n" >= 1`}
	for _, js := range []string{`{"precision":5,"min":1,"max":9}`, `{"max":9,"min":1,"precision":5}`} {
		gotType, gotChecks, err := Default().Column(ty, settings(t, js), `"n"`, true)
		if err != nil {
			t.Fatal(err)
		}
		if gotType != "numeric(5)" || !reflect.DeepEqual(gotChecks, want) {
			t.Fatalf("%s: got %q %q", js, gotType, gotChecks)
		}
	}
}

func TestColumnEnumErrors(t *testing.T) {
	ty := lookup(t, "enum")
	if _, _, err := Default().Column(ty, settings(t, `{}`), `"c"`, true); err == nil {
		t.Fatal("want error for enum")
	}
}

func TestColumnBadSettingValue(t *testing.T) {
	ty := lookup(t, "string")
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
		ty := lookup(t, c.typ)
		if _, _, err := Default().Column(ty, settings(t, c.settings), `"c"`, true); err == nil {
			t.Errorf("%s %s: want error", c.typ, c.settings)
		}
	}
}

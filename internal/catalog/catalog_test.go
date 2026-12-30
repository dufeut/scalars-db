package catalog

import (
	"encoding/json"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func settings(t *testing.T, js string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(js))
	dec.UseNumber()
	out := map[string]any{}
	if err := dec.Decode(&out); err != nil {
		t.Fatal(err)
	}
	for k, v := range out { // as scalars gives them
		if n, ok := v.(json.Number); ok {
			if i, err := strconv.Atoi(n.String()); err == nil {
				out[k] = i
			} else {
				out[k], _ = n.Float64()
			}
		}
	}
	return out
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
		{"string length", "string", `{"max_length":200}`, `"name"`, true,
			"scalars.string", []string{`char_length("name") <= 200`}},
		{"phone domain", "phone", `{}`, `"phone"`, true, "scalars.phone", nil},
		{"phone no domains", "phone", `{}`, `"phone"`, false, "text", []string{`scalars.is_phone("phone")`}},
		{"decimal scale only", "decimal", `{"scale":2}`, `"total"`, true, "scalars.decimal", nil},
		{"decimal typmods no domains", "decimal", `{"precision":12,"scale":2}`, `"total"`, false,
			"numeric(12, 2)", []string{`"total" NOT IN ('NaN', 'Infinity', '-Infinity')`}},
		{"string length no domains", "string", `{"max_length":200}`, `"name"`, false,
			"varchar", []string{`char_length("name") <= 200`}},
		{"fractional seconds", "date_time", `{"fractional_seconds":3}`, `"at"`, true,
			"timestamptz(3)", []string{`isfinite("at")`}},
		{"fractional seconds no domain check", "time", `{"fractional_seconds":0}`, `"at"`, true,
			"timetz(0)", nil},
		{"column named like a placeholder", "string", `{"max_length":5}`, `"{max_length}"`, true,
			"scalars.string", []string{`char_length("{max_length}") <= 5`}},
		{"column named VALUE", "int32", `{"gt":5}`, `"VALUE"`, true, "scalars.int32", []string{`"VALUE" > '5'::integer`}},
		{"column named {gt}", "decimal", `{"gt":"0"}`, `"{gt}"`, true, "scalars.decimal", []string{`"{gt}" > '0'::numeric`}},
		{"both sides", "int32", `{"gte":-5,"lt":100}`, `"n"`, true, "scalars.int32", []string{`"n" >= '-5'::integer`, `"n" < '100'::integer`}},
		{"float", "float64", `{"lte":1e21}`, `"n"`, true, "scalars.float64", []string{`"n" <= '1e+21'::double precision`}},
		{"text number, no domains", "int64", `{"lte":"9007199254740993"}`, `"n"`, false, "bigint", []string{`"n" <= '9007199254740993'::bigint`}},
		{"text", "text", `{"min_length":1}`, `"n"`, true, "scalars.text", []string{`char_length("n") >= 1`}},
		{"blank", "string", `{"blank":false}`, `"n"`, true, "scalars.string", []string{`scalars.blank_text("n") = false`}},
		{"blank beside the others", "text", `{"max_length":9,"blank":false}`, `"{blank}"`, false, "text", []string{`scalars.blank_text("{blank}") = false`, `char_length("{blank}") <= 9`}},
		{"keys", "object", `{"min_keys":1,"max_keys":3}`, `"n"`, true, "scalars.object", []string{`scalars.count_keys("n") <= 3`, `scalars.count_keys("n") >= 1`}},
		{"negative scale", "decimal", `{"precision":5,"scale":-2}`, `"n"`, true, "numeric(5, -2)", []string{`"n" NOT IN ('NaN', 'Infinity', '-Infinity')`}},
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
	if _, _, err := Default().Column(ty, settings(t, `{"max_length":[1]}`), `"c"`, true); err == nil {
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
	if Default().Version != "0.14.0" {
		t.Fatal(Default().Version)
	}
	// The three files of scalars are of one release.
	if code, err := os.ReadFile("../scalars/scalars.go"); err != nil || !strings.Contains(string(code[:400]), "catalogue version "+Default().Version+".") {
		t.Fatalf("scalars.go is of another version: %v", err)
	}
	if SQL() == "" {
		t.Fatal("empty SQL")
	}
}

func TestColumnRejectsNonIntegers(t *testing.T) {
	cases := []struct{ typ, settings string }{
		{"decimal", `{"precision":"2); DROP TABLE x; --"}`},
		{"string", `{"max_length":"1 OR 1=1"}`},
		{"string", `{"max_length":true}`},
		{"string", `{"max_length":false}`},
		{"string", `{"blank":true}`},
		{"string", `{"blank":0}`},
		{"string", `{"blank":"false"}`},
		{"string", `{"blank":null}`},
		{"string", `{"max_length":1.5}`},
		{"decimal", `{"precision":1.5}`},
		{"decimal", `{"gt":"0'); DROP TABLE x; --"}`},
		{"decimal", `{"gt":"NaN"}`},
		{"decimal", `{"gt":""}`},
		{"int32", `{"gt":true}`},
	}
	for _, c := range cases {
		ty := lookup(t, c.typ)
		if _, _, err := Default().Column(ty, settings(t, c.settings), `"c"`, true); err == nil {
			t.Errorf("%s %s: want error", c.typ, c.settings)
		}
	}
}

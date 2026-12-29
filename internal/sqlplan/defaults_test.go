package sqlplan_test

import (
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/sqlplan"
)

// Defaults are written once, at the end, and only where one changed.
func TestDefaultSQL(t *testing.T) {
	const f = `"domain":"d","model":"m",`
	set := func(name, more string) string {
		return `{"kind":"set_db","target":{"level":"field","domain":"d","model":"m","field":"` + name + `"},"key":"default",` + more + `}`
	}
	for name, c := range map[string]struct {
		start string
		steps []string
		want  []string
	}{
		"a new table": {`{}`, []string{`{"kind":"add_domain","name":"d","contents":{"m":{"a":{"type":"string","$db":{"default":"it's"}},"t":{"type":"date_time","$db":{"default":"now"}},"b":{"type":"date","$db":{"default":"now"}}}}}`},
			[]string{`"a" SET DEFAULT 'it''s'`, `"t" SET DEFAULT pg_catalog.now()`, `"b" SET DEFAULT (pg_catalog.now() AT TIME ZONE 'UTC')::date`}},
		"a new field":     {`{"d":{"m":{"a":"string"}}}`, []string{`{"kind":"add_field",` + f + `"name":"b","index":1,"definition":{"type":"int32","$db":{"default":3}}}`}, []string{`"b" SET DEFAULT '3'`}},
		"changed twice":   {`{"d":{"m":{"a":{"type":"boolean","$db":{"default":true}}}}}`, []string{set("a", `"from":true`), set("a", `"to":false`)}, []string{`"a" SET DEFAULT 'false'`}},
		"changed back":    {`{"d":{"m":{"a":{"type":"boolean","$db":{"default":true}}}}}`, []string{set("a", `"from":true`), set("a", `"to":true`)}, nil},
		"gone":            {`{"d":{"m":{"a":{"type":"boolean","$db":{"default":true}}}}}`, []string{set("a", `"from":true`)}, []string{`"a" DROP DEFAULT`}},
		"another changes": {`{"d":{"m":{"a":{"type":"string","$db":{"default":"x"}}}}}`, []string{`{"kind":"add_field",` + f + `"name":"b","index":1,"definition":"string"}`}, nil},
	} {
		segs := plan(t, c.start, "["+strings.Join(c.steps, ",")+"]")
		var got []string
		for _, line := range strings.Split(sqlplan.Text(segs), "\n") {
			if _, what, ok := strings.Cut(line, "ALTER COLUMN "); ok && strings.Contains(line, " DEFAULT") {
				got = append(got, strings.TrimSuffix(what, ";"))
			}
		}
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s:\n got %q\nwant %q", name, got, c.want)
		}
	}
}

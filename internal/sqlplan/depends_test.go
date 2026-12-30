package sqlplan_test

import (
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/sqlplan"
)

// Only a revision that touches such a check writes a line about it, and one that
// does takes it away before all else and brings it back after all else.
func TestDependsPlans(t *testing.T) {
	const f = `{"type":"text","nullable":true,"$db":{"required_when":{"s":["b"]}}}`
	const start = `{"d":{"m":{"s":{"type":"enum","values":["a","b"]},"f":` + f + `,"g":{"type":"text","nullable":true}},"o":{"x":"string"}}}`
	const at = `"domain":"d","model":"m"`
	const setting = `{"kind":"set_db","target":{"level":"field",` + at + `,"field":"f"},"key":"required_when","from":{"s":["b"]},"to":{"s":["a"]}}`
	rename := func(from, to string) string {
		return `{"kind":"rename_field",` + at + `,"from":"` + from + `","to":"` + to + `","rewrites":[]}`
	}
	fill := `{"kind":"add_field",` + at + `,"name":"n","definition":"string","index":0,"backfill":"x"}`
	for _, c := range []struct {
		name, steps string
		written     bool
	}{
		{"another field", rename("g", "h"), false},
		{"a new field", fill, false},
		{"another model", `{"kind":"rename_model","domain":"d","from":"o","to":"p","rewrites":[]}`, false},
		{"the setting", setting, true},
		{"the setting, before a backfill", setting + "," + fill, true},
		{"its field", rename("f", "h"), true},
		{"what it depends on", rename("s", "t"), true},
		{"there and back", rename("f", "h") + "," + rename("h", "f"), false},
		{"a value more", `{"kind":"change_field",` + at + `,"name":"s","from":{"type":"enum","values":["a","b"]},"to":{"type":"enum","values":["a","b","c"]}}`, false},
		{"a value less", `{"kind":"change_field",` + at + `,"name":"s","from":{"type":"enum","values":["a","b"]},"to":{"type":"enum","values":["b"]}}`, true},
		{"the model", `{"kind":"rename_model","domain":"d","from":"m","to":"p","rewrites":[]}`, true},
	} {
		sql := sqlplan.Text(plan(t, start, "["+c.steps+"]"))
		if !c.written {
			if strings.Contains(sql, "_depends") {
				t.Errorf("%s:\n%s", c.name, sql)
			}
			continue
		}
		if strings.Count(sql, "_depends") != 2 {
			t.Errorf("%s:\n%s", c.name, sql)
			continue
		}
		lines := strings.Split(strings.TrimSpace(sql), "\n")
		first, last := "", ""
		for _, l := range lines {
			if strings.HasPrefix(l, "ALTER") || strings.HasPrefix(l, "UPDATE") {
				if first == "" {
					first = l
				}
				last = l
			}
		}
		if !strings.Contains(first, "DROP CONSTRAINT") || !strings.Contains(first, "_depends") || !strings.Contains(last, "ADD CONSTRAINT") || !strings.Contains(last, "_depends") {
			t.Errorf("%s: not first and last:\n%s", c.name, sql)
		}
	}
}

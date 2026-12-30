package sqlplan_test

import (
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/sqlplan"
)

// Which links lead to a model, and what is made for them.
func TestLinkedSQL(t *testing.T) {
	s := schemaOf(t, `{"$db":{"access":"workspace"},
		"d":{"file":{"about":{"type":"link","to":"note"},"copy":{"type":"link","to":"file","nullable":true}},
			"note":{"cover":{"type":"link","to":"file"},"files":{"type":"link","to":"file","many":true}},
			"alone":{"land":{"type":"link","to":"land"},"who":{"type":"string","$db":{"person":"member"}}},
			"land":{"$db":{"access":"shared"},"n":"string"},
			"vault":{"$db":{"access":"private"},"file":{"type":"link","to":"file"},"alone":{"type":"link","to":"alone"}}}}`)
	for key, want := range map[string][]string{
		"d:file":  {`x."copy_id"::pg_catalog.uuid FROM "public"."d_file"`, `x."cover_id"::pg_catalog.uuid FROM "public"."d_note"`, `x."file_id"::pg_catalog.uuid FROM "public"."d_note_files"`},
		"d:note":  {`x."about_id"::pg_catalog.uuid FROM "public"."d_file"`},
		"d:alone": nil, "d:land": nil, "d:vault": nil, "d:note.files": nil,
	} {
		tb := s.Table(key)
		got := strings.Join(sqlplan.LinkedSQL(s, tb, "scalars_rules", "app_user"), ";\n")
		// Each once for who reads all of the model, and once for their own.
		if n := strings.Count(got, "RETURN QUERY"); n != 2*len(want) {
			t.Errorf("%s: %d queries, want %d\n%s", key, n, 2*len(want), got)
		}
		for _, w := range want {
			if strings.Count(got, w) != 2 {
				t.Errorf("%s: no %s in\n%s", key, w, got)
			}
		}
		f := sqlplan.LinkedFunction(s, tb, "scalars_rules")
		if (f == "") != (want == nil) || (got == "") != (want == nil) {
			t.Errorf("%s: function %q", key, f)
		}
		rule := strings.Join(sqlplan.Rules(tb, s.Table(tb.Model), "app_user", f), "\n")
		if n := strings.Count(rule, ` OR "id" IN (SELECT `+f+`())`); f != "" && n != 1 || f == "" && strings.Contains(rule, " IN (SELECT") {
			t.Errorf("%s: %s", key, rule)
		}
	}
	for key, links := range map[string]int{"d:file": 2, "d:note": 1, "d:note.files": 1, "d:alone": 0, "d:land": 0, "d:vault": 0} {
		got := strings.Join(sqlplan.StatusSQL(s, s.Table(key), "scalars_rules"), ";\n")
		if n := strings.Count(got, "RAISE"); n != links || strings.Contains(got, "scalars_4_links") != (links > 0) {
			t.Errorf("%s: %d links looked at, want %d\n%s", key, n, links, got)
		}
	}
	if got := statusText(schemaOf(t, `{"d":{"a":{"b":{"type":"link","to":"b"}},"b":{}}}`)); got != "" {
		t.Errorf("without access rules: %s", got)
	}
}

// The rule of a table changes with the first link that leads to it, and with the
// last that goes, and not between.
func TestLinkedRuleFollowsTheLinks(t *testing.T) {
	const link = `{"kind":"%s_field","domain":"d","model":"a","name":"%n","definition":{"type":"link","to":"b","nullable":true},"index":1}`
	do := func(kind, name string) string {
		return "[" + strings.NewReplacer("%s", kind, "%n", name).Replace(link) + "]"
	}
	raw := renamingMore([2]string{do("add", "x"), do("remove", "x")}, [2]string{do("add", "y"), do("remove", "y")})
	const read = `CREATE POLICY scalars_read ON "d_b"`
	const function = `FUNCTION "scalars_rules"."d:b linked"()`
	first, second := textOf(t, raw, 2, false), textOf(t, raw, 3, false)
	inOrder(t, first, "CREATE OR REPLACE "+function, "GRANT EXECUTE ON "+function, read)
	if strings.Contains(second, read) || !strings.Contains(second, "CREATE OR REPLACE "+function) {
		t.Errorf("a second link:\n%s", second)
	}
	second, first = textOf(t, raw, 3, true), textOf(t, raw, 2, true)
	if strings.Contains(second, read) {
		t.Errorf("one link less:\n%s", second)
	}
	inOrder(t, first, `DROP POLICY IF EXISTS scalars_read ON "d_b"`, read, "DROP "+function, `DROP SCHEMA "scalars_rules"`)
}

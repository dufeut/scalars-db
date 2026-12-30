package sqlplan_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/physical"
	"github.com/dufeut/scalars-db/internal/sqlplan"
)

// The two samples of the design, with links in join tables besides.
const (
	expenses = `{"tag":{"name":"string"},
	"expense":{
		"$db":{"change":{"status":["draft"]},"delete":{"status":["draft","rejected"]}},
		"title":"string",
		"amount_cents":"int32",
		"status":{"type":"enum","values":["draft","submitted","approved","rejected"],
			"$db":{"default":"draft","set":"later","moves":{"draft":["submitted"],"submitted":["draft"],"rejected":["draft"]}}},
		"closed_at":{"type":"date_time","nullable":true,"$db":{"set":"never","since":{"status":["approved","rejected"]}}},
		"tags":{"type":"link","to":"tag","many":true}
	},
	"decision":{
		"$db":{"add":{"expense.status":["submitted"],"expense.created_by":"others"},"then":{"expense.status":"decision"},"delete":"never"},
		"expense":{"type":"link","to":"expense","$db":{"set":"once","on_delete":"cascade"}},
		"decision":{"type":"enum","values":["approved","rejected"],"$db":{"set":"once"}},
		"amount_cents":{"type":"int32","$db":{"set":"once","matches":"expense.amount_cents"}}
	}}`
	inspections = `{"template":{"title":"string","archived":{"type":"boolean","$db":{"default":false}}},"photo":{"name":"string"},
	"inspection":{
		"$db":{"add":{"template.archived":[false]},"change":{"status":["draft"]},"delete":{"status":["draft"]}},
		"template":{"type":"link","to":"template","nullable":true,"$db":{"set":"once"}},
		"status":{"type":"enum","values":["draft","finished"],"$db":{"default":"draft","set":"later","moves":{"draft":["finished"]},
			"needs":{"finished":{"answer.result":["ok","problem","not_applicable"]}}}}
	},
	"answer":{
		"$db":{"add":{"inspection.status":["draft"]},"change":{"inspection.status":["draft"]},"delete":{"inspection.status":["draft"]}},
		"inspection":{"type":"link","to":"inspection","$db":{"set":"once","on_delete":"cascade"}},
		"result":{"type":"enum","values":["ok","problem","not_applicable"],"nullable":true},
		"photos":{"type":"link","to":"photo","many":true}
	}}`
	pages = `{"address":{"$kind":"embedded","city":"string","street":"string"},
	"page":{
		"title":"string","body":"text","lasts":"duration","place":{"type":"address","$db":{"store":"columns"}},
		"on":"boolean","position":"int32",
		"updated_at":{"type":"date_time","$db":{"set":"never","last_change":["title","body","lasts","place"]}},
		"updated_by":{"type":"string","nullable":true,"$db":{"set":"never","last_change":["title","body","lasts","place"]}},
		"any_at":{"type":"date_time","$db":{"set":"never","last_change":"any"}},
		"on_at":{"type":"date_time","nullable":true,"$db":{"set":"never","since":{"on":[true]}}}
	}}`
)

func schemaOf(t *testing.T, file string) *physical.Schema {
	t.Helper()
	v, err := jsonx.Decode([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	s, err := physical.Build(v.(*jsonx.Object), catalog.Default())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func statusText(s *physical.Schema) string {
	var out []string
	for _, t := range s.Tables {
		out = append(out, sqlplan.StatusSQL(s, t, "scalars_rules")...)
	}
	return strings.Join(out, ";\n")
}

func TestStatusSQL(t *testing.T) {
	for name, models := range map[string]string{"expenses": expenses, "inspections": inspections, "pages": pages} {
		s := schemaOf(t, `{"$db":{"access":"workspace"},"`+name+`":`+models+`}`)
		golden(t, "status", name+".sql", statusText(s))
		for _, tb := range s.Tables {
			// But for the functions of linked rows, which are the real ones.
			if got := strings.Join(sqlplan.StatusSQL(s, tb, "elsewhere"), "\n"); strings.Contains(strings.ReplaceAll(got, `FROM "scalars_rules"."`, ""), "scalars_rules") {
				t.Errorf("%s names the schema by itself:\n%s", tb.Key, got)
			}
		}
	}
	if got := statusText(schemaOf(t, `{"$db":{"access":"workspace"},"d":{"a":{"state":{"type":"enum","values":["x"]}}}}`)); got != "" {
		t.Errorf("without a rule: %s", got)
	}
	for _, v := range []int{1, 2, 3, 4} {
		if got := textOf(t, bundletest.Desk(), v, false); strings.Contains(got, "scalars_1_rules") {
			t.Errorf("version %d has rules on a status", v)
		}
	}
}

func TestStatusTexts(t *testing.T) {
	s := schemaOf(t, `{"$db":{"access":"workspace"},"d":{"m":{"$db":{"change":{"s":["it's","a\\b","$rules$","100%"]}},"s":{"type":"enum","values":["it's","a\\b","$rules$","100%"]}}}}`)
	got := statusText(s)
	for _, want := range []string{`'it''s', E'a\\b', '$rules$', '100%'`, "AS $rules1$", "$rules1$;"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
}

// Rows are locked by table and then by id, whatever the order of the links.
func TestStatusLocksInOrder(t *testing.T) {
	const state = `{"on":"boolean"}`
	s := schemaOf(t, `{"$db":{"access":"workspace"},"d":{"b":`+state+`,"a":`+state+`,"m":{"$db":{"change":{"x.on":[true],"y.on":[true],"z.on":[true]}},
		"x":{"type":"link","to":"b"},"y":{"type":"link","to":"a"},"z":{"type":"link","to":"b"}}}}`)
	got := statusText(s)
	inOrder(t, got, `FROM "public"."d_a" r`, `FROM "public"."d_b" r`, `ANY (ARRAY[OLD."x_id", NEW."x_id", OLD."z_id", NEW."z_id"]) ORDER BY r."id" FOR SHARE`,
		`IF k.id IN (OLD."x_id", NEW."x_id") AND `, `IF k.id IN (OLD."z_id", NEW."z_id") AND `)
	if n := strings.Count(got, "FOR SHARE"); n != 2 {
		t.Errorf("%d lookups for two tables", n)
	}
}

// A table gets its trigger also for one of these settings alone.
func TestStatusAlone(t *testing.T) {
	const p = `"p":{"s":{"type":"enum","values":["on","off"]%s},"n":"int32"}`
	for name, c := range map[string]struct {
		needs, model string
		want         []string
		table, no    string
	}{
		"others":  {``, `{"$db":{"add":{"up.created_by":"others"}},"up":{"type":"link","to":"p","$db":{"set":"once"}}}`, []string{`"d:m added"`, "not_your_own", "FOR SHARE"}, "d:m", `"d:m rules"`},
		"matches": {``, `{"up":{"type":"link","to":"p","$db":{"set":"once"}},"n":{"type":"int32","$db":{"set":"once","matches":"up.n"}}}`, []string{`"d:m added"`, "changed_meanwhile", "FOR SHARE"}, "d:m", `"d:m rules"`},
		"needs":   {`,"$db":{"needs":{"off":{"m.ok":[true]}}}`, `{"$db":{"add":{"up.s":["on"]},"change":{"up.s":["on"]}},"up":{"type":"link","to":"p"},"ok":"boolean"}`, []string{`"d:p rules"`, "not_ready"}, "d:p", `"d:p added"`},
	} {
		s := schemaOf(t, `{"$db":{"access":"workspace"},"d":{`+fmt.Sprintf(p, c.needs)+`,"m":`+c.model+`}}`)
		got := strings.Join(sqlplan.StatusSQL(s, s.Table(c.table), "scalars_rules"), ";\n")
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: no %q in\n%s", name, want, got)
			}
		}
		if strings.Contains(got, c.no) {
			t.Errorf("%s: %q in\n%s", name, c.no, got)
		}
	}
}

func TestNeverDeletedIsNoRight(t *testing.T) {
	s := schemaOf(t, `{"$db":{"access":"workspace"},"expenses":`+expenses+`}`)
	for key, can := range map[string]bool{"expenses:expense": true, "expenses:decision": false, "expenses:expense.tags": true} {
		tb := s.Table(key)
		all := sqlplan.Rules(tb, s.Table(tb.Model), "u", "")
		if got := strings.Contains(all[len(all)-1], "DELETE"); got != can {
			t.Errorf("%s: %s", key, all[len(all)-1])
		}
	}
	set := func(from, to string) string {
		return `[{"kind":"set_db","target":{"level":"model","domain":"d","model":"a"},"key":"delete",` + from + to + `}]`
	}
	raw := renaming(set("", `"to":"never"`), set("", `"from":"never"`))
	up, down := textOf(t, raw, 2, false), textOf(t, raw, 2, true)
	if !strings.Contains(up, `GRANT SELECT, INSERT ("id", "n"), UPDATE ("n") ON "d_a"`) || !strings.Contains(down, `GRANT SELECT, DELETE, INSERT ("id", "n"), UPDATE ("n") ON "d_a"`) || strings.Contains(up, "scalars_rules") {
		t.Errorf("up\n%s\ndown\n%s", up, down)
	}
}

const statusModels = `{"p":{"$db":{"change":{"s":["on"]}},"s":{"type":"enum","values":["on","off"]},"n":"string"},
	"c":{"$db":{"add":{"up.s":["on"]}},"up":{"type":"link","to":"p"}},"other":{"n":"string"},
	"q":{"s":{"type":"enum","values":["on","off"],"$db":{"needs":{"off":{"below.ok":[true]}}}}},
	"below":{"$db":{"add":{"up.s":["on"]},"change":{"up.s":["on"]}},"up":{"type":"link","to":"q"},"ok":"boolean"}}`

func statusPlan(t *testing.T, up string) string {
	t.Helper()
	return textOf(t, bundletest.Make("p",
		[2]string{`[` + accessOn + `,{"kind":"add_domain","name":"d","contents":` + statusModels + `}]`, `[]`},
		[2]string{up, `[]`}), 2, false)
}

// A version writes the functions that it changes, and no others.
func TestStatusIsWrittenOnce(t *testing.T) {
	for name, c := range map[string]struct {
		step           string
		touches, leave []string
	}{
		"nothing":              {`{"kind":"add_field","domain":"d","model":"other","name":"x","definition":"string","index":1}`, nil, []string{"scalars_rules"}},
		"a field of the child": {`{"kind":"add_field","domain":"d","model":"c","name":"x","definition":"string","index":1}`, nil, []string{"scalars_rules"}},
		"a field of the parent": {`{"kind":"add_field","domain":"d","model":"p","name":"x","definition":"string","index":2}`,
			[]string{`"d:p rules"`}, []string{`"d:c rules"`, `SCHEMA "scalars_rules"`}},
		"the status": {`{"kind":"rename_field","domain":"d","model":"p","from":"s","to":"z","rewrites":[]}`,
			[]string{`"d:p rules"`, `"d:c rules"`, `"d:c added"`}, []string{`SCHEMA "scalars_rules"`}},
		"what the rows below need": {`{"kind":"rename_field","domain":"d","model":"below","from":"ok","to":"fine","rewrites":[]}`,
			[]string{`"d:q rules"`, `"d:below rules"`}, []string{`"d:p rules"`, `"d:c rules"`}},
		"a model": {`{"kind":"remove_model","domain":"d","name":"c","definition":{"$db":{"add":{"up.s":["on"]}},"up":{"type":"link","to":"p"}},"index":1}`,
			[]string{`DROP FUNCTION "scalars_rules"."d:c rules"()`, `DROP FUNCTION "scalars_rules"."d:c added"()`}, []string{"CREATE FUNCTION", `"d:p rules"`, `SCHEMA "scalars_rules"`}},
		"the last rule goes": {`{"kind":"remove_domain","name":"d","contents":` + statusModels + `}`,
			[]string{`DROP FUNCTION "scalars_rules"."d:p rules"()`, `DROP SCHEMA "scalars_rules"`}, []string{"CREATE FUNCTION"}},
	} {
		got := statusPlan(t, `[`+c.step+`]`)
		for _, want := range c.touches {
			if !strings.Contains(got, want) {
				t.Errorf("%s: no %q in\n%s", name, want, got)
			}
		}
		for _, no := range c.leave {
			if strings.Contains(got, no) {
				t.Errorf("%s: %q in\n%s", name, no, got)
			}
		}
		if n := strings.Count(got, `CREATE FUNCTION "scalars_rules"."d:p rules"`); n > 1 {
			t.Errorf("%s: written %d times", name, n)
		}
	}
	// The same text each time, whatever the order of a map.
	first := statusText(schemaOf(t, `{"$db":{"access":"workspace"},"d":`+expenses+`}`))
	if slices.ContainsFunc(make([]int, 50), func(int) bool {
		return statusText(schemaOf(t, `{"$db":{"access":"workspace"},"d":`+expenses+`}`)) != first
	}) {
		t.Error("the text isn't the same each time")
	}
}

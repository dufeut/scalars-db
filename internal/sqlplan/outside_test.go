package sqlplan_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/sqlplan"
)

func changeField(name, from, to, more string) string {
	return `{"kind":"change_field","domain":"d","model":"m","name":"` + name + `","from":` + from + `,"to":` + to + more + `}`
}

func TestLimitPlans(t *testing.T) {
	const a, a5, a9 = `"string"`, `{"type":"string","max":5}`, `{"type":"string","max":9}`
	start := func(def string) string { return `{"d":{"m":{"a":` + def + `}}}` }
	const add5 = `ALTER TABLE "d_m" ADD CONSTRAINT "d_m_a_check" CHECK (char_length("a") <= 5);`
	const drop = `ALTER TABLE "d_m" DROP CONSTRAINT "d_m_a_check";`
	for name, c := range map[string]struct {
		start, steps, sql string
		asks              int
	}{
		"on":                       {start(a), changeField("a", a, a5, ""), add5, 1},
		"changed":                  {start(a9), changeField("a", a9, a5, ""), drop + "\n" + add5, 1},
		"off":                      {start(a5), changeField("a", a5, a, ""), drop, 0},
		"written another way":      {start(`{"type":"int32","lt":100}`), changeField("a", `{"type":"int32","lt":100}`, `{"type":"int32","lt":1e2}`, ""), "", 0},
		"twice in a revision":      {start(a), changeField("a", a, a9, "") + "," + changeField("a", a9, a5, ""), add5, 1},
		"stricter for a while":     {start(a9), changeField("a", a9, a5, "") + "," + changeField("a", a5, a9, ""), drop + "\n" + `ALTER TABLE "d_m" ADD CONSTRAINT "d_m_a_check" CHECK (char_length("a") <= 9);`, 1},
		"on and off":               {start(a), changeField("a", a, a5, "") + "," + changeField("a", a5, a, ""), ";", 0},
		"on and gone":              {`{"d":{"m":{"a":"string","b":"string"}}}`, changeField("a", a, a5, "") + `,{"kind":"remove_field","domain":"d","model":"m","name":"a","definition":` + a5 + `,"index":0}`, `ALTER TABLE "d_m" DROP COLUMN "a";`, 0},
		"on a new and empty field": {start(a), `{"kind":"add_field","domain":"d","model":"m","name":"b","definition":{"type":"string","nullable":true,"max":5},"index":1}`, "", 0},
		"on a new table":           {`{"d":{}}`, `{"kind":"add_model","domain":"d","name":"m","definition":{"a":` + a5 + `},"index":0}`, "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			p := revision(t, c.start, "["+c.steps+"]")
			sql := sqlplan.Text(p.Segments)
			if c.sql != "" && sql != c.sql && !(c.sql == ";" && len(p.Segments) == 0) {
				t.Errorf("got:\n%s", sql)
			}
			if name == "written another way" && len(p.Segments) != 0 {
				t.Errorf("SQL for the same limit:\n%s", sql)
			}
			if len(p.Outside) != c.asks || p.Destructive != (name == "on and gone") {
				t.Errorf("%d counts, destructive %v: %+v", len(p.Outside), p.Destructive, p.Outside)
			}
		})
	}
	p := revision(t, start(a5), `[{"kind":"rename_field","domain":"d","model":"m","from":"a","to":"z","rewrites":[]}]`)
	if sql := sqlplan.Text(p.Segments); len(p.Outside) != 0 || strings.Contains(sql, "DROP") || !strings.Contains(sql, "RENAME CONSTRAINT") {
		t.Errorf("a rename: %+v\n%s", p.Outside, sql)
	}
}

// The count is of the values the step leaves, from the table as it is before.
func TestOutsideAsks(t *testing.T) {
	const start = `{"d":{"m":{"a":"string","b":{"type":"int32","nullable":true},"c":"m.a"}}}`
	for name, c := range map[string]struct {
		steps string
		want  []sqlplan.Outside
	}{
		"renamed first": {`{"kind":"rename_field","domain":"d","model":"m","from":"a","to":"z","rewrites":[{"at":{"domain":"d","model":"m","field":"c","path":[]},"from":"m.a","to":"m.z"}]},{"kind":"rename_field","domain":"d","model":"m","from":"c","to":"a","rewrites":[]},` +
			`{"kind":"rename_domain","from":"d","to":"e","rewrites":[]},{"kind":"change_field","domain":"e","model":"m","name":"z","from":"string","to":{"type":"string","max":5}}`,
			[]sqlplan.Outside{
				{Model: "e:m", Field: "z", SQL: `SELECT count(*) FROM (SELECT "a" AS "z" FROM "d_m") v WHERE (char_length("z") <= 5) IS FALSE`},
				{Model: "e:m", Field: "a", SQL: `SELECT count(*) FROM (SELECT "c" AS "a" FROM "d_m") v WHERE (char_length("a") <= 5) IS FALSE`}, // a copy
			}},
		"another type and filled": {changeField("b", `{"type":"int32","nullable":true}`, `{"type":"decimal","precision":5,"scale":2,"gt":"1"}`, `,"backfill":"3"`),
			[]sqlplan.Outside{{Model: "d:m", Field: "b", Args: []any{"3"},
				SQL: `SELECT count(*) FROM (SELECT COALESCE(("b")::numeric(5, 2), $1::numeric(5, 2)) AS "b" FROM "d_m") v WHERE (("b" NOT IN ('NaN', 'Infinity', '-Infinity')) AND ("b" > '1'::numeric)) IS FALSE`}}},
	} {
		t.Run(name, func(t *testing.T) {
			if p := revision(t, start, "["+c.steps+"]"); !reflect.DeepEqual(p.Outside, c.want) {
				t.Errorf("got  %+v\nwant %+v", p.Outside, c.want)
			}
		})
	}
	// Renamed between two limits: only the last one is written, under the last name.
	r := revision(t, `{"d":{"m":{"a":"string"}}}`, "["+changeField("a", `"string"`, `{"type":"string","max":2}`, "")+
		`,{"kind":"rename_field","domain":"d","model":"m","from":"a","to":"z","rewrites":[]},`+changeField("z", `{"type":"string","max":2}`, `{"type":"string","max":7}`, "")+`,{"kind":"rename_model","domain":"d","from":"m","to":"n","rewrites":[]}]`)
	if sql := sqlplan.Text(r.Segments); len(r.Outside) != 1 || strings.Contains(sql, "<= 2") || strings.Contains(sql, `"d_m_a_check"`) || strings.Contains(sql, "DROP") {
		t.Errorf("renamed in between: %+v\n%s", r.Outside, sql)
	} else {
		inOrder(t, sql, `RENAME COLUMN "a" TO "z"`, `ADD CONSTRAINT "d_m_z_check" CHECK (char_length("z") <= 7)`, `RENAME CONSTRAINT "d_m_z_check" TO "d_n_z_check"`)
	}
	// Copies follow the field they copy, each with a limit of its own or not.
	p := revision(t, `{"d":{"m":{"a":{"type":"string","max":9},"b":"m.a","c":{"type":"m.b","max":3},"e":{"type":"m.c","min":2}}}}`,
		"["+changeField("a", `{"type":"string","max":9}`, `{"type":"string","min":1,"max":5}`, "")+"]")
	var got []string
	for _, o := range p.Outside {
		got = append(got, o.Field+" "+o.SQL[strings.Index(o.SQL, "WHERE "):])
	}
	if want := []string{
		`a WHERE ((char_length("a") <= 5) AND (char_length("a") >= 1)) IS FALSE`,
		`b WHERE ((char_length("b") <= 5) AND (char_length("b") >= 1)) IS FALSE`,
		`c WHERE ((char_length("c") <= 3) AND (char_length("c") >= 1)) IS FALSE`,
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("copies: %q", got)
	}
}

// Between two steps a limit may not fit its field; then there is none.
func TestLimitsBetweenSteps(t *testing.T) {
	p := revision(t, `{"d":{"m":{"a":"decimal","b":{"type":"m.a","gt":"1.5"}}}}`,
		"["+changeField("a", `"decimal"`, `"text"`, "")+","+changeField("b", `{"type":"m.a","gt":"1.5"}`, `{"type":"m.a","max":7}`, "")+"]")
	inOrder(t, sqlplan.Text(p.Segments), `DROP CONSTRAINT "d_m_b_check"`, `ADD CONSTRAINT "d_m_b_check" CHECK (char_length("b") <= 7)`)
}

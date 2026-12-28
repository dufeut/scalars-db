package sqlplan_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/sqlplan"
)

func setUnique(change string) string {
	return `{"kind":"set_db","target":{"level":"model","domain":"d","model":"m"},"key":"unique",` + change + `}`
}

func revision(t *testing.T, start, steps string) *sqlplan.RevisionPlan {
	t.Helper()
	p, err := sqlplan.PlanRevision(t.Context(), revisionBundle(t, start, steps), 1, false, catalog.Default())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUniquePlans(t *testing.T) {
	const m = `"a":"string","b":"int32"`
	on := func(list string) string { return `{"d":{"m":{"$db":{"unique":` + list + `},` + m + `}}}` }
	const off = `{"d":{"m":{` + m + `}}}`
	for name, c := range map[string]struct {
		start, steps, sql string
		asks              int
	}{
		"on": {off, setUnique(`"to":["a",["b","a"]]`),
			`ALTER TABLE "d_m" ADD CONSTRAINT "d_m_a_key" UNIQUE ("a");
ALTER TABLE "d_m" ADD CONSTRAINT "d_m_b_a_key" UNIQUE ("b", "a");`, 2},
		"off": {on(`["a"]`), setUnique(`"from":["a"]`), `ALTER TABLE "d_m" DROP CONSTRAINT "d_m_a_key";`, 0},
		"changed": {on(`["a"]`), setUnique(`"from":["a"],"to":["b"]`),
			`ALTER TABLE "d_m" DROP CONSTRAINT "d_m_a_key";
ALTER TABLE "d_m" ADD CONSTRAINT "d_m_b_key" UNIQUE ("b");`, 1},
		"entries in another order": {on(`["a","b"]`), setUnique(`"from":["a","b"],"to":["b","a"]`), ";", 0},
		"field renamed": {on(`["a",["b","a"]]`), `{"kind":"rename_field","domain":"d","model":"m","from":"a","to":"z","rewrites":[]}`,
			"", 0},
		"model renamed":  {on(`["a"]`), `{"kind":"rename_model","domain":"d","from":"m","to":"n","rewrites":[]}`, "", 0},
		"domain renamed": {on(`["a"]`), `{"kind":"rename_domain","from":"d","to":"e","rewrites":[]}`, "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			p := revision(t, c.start, "["+c.steps+"]")
			sql := sqlplan.Text(p.Segments)
			if c.sql == "" {
				inOrder(t, sql, "RENAME CONSTRAINT")
				if strings.Contains(sql, "DROP") || strings.Contains(sql, " ADD ") {
					t.Errorf("a rename builds it again:\n%s", sql)
				}
			} else if sql != c.sql && !(c.sql == ";" && len(p.Segments) == 0) {
				t.Errorf("got:\n%s", sql)
			}
			if len(p.Duplicates) != c.asks || p.Destructive {
				t.Errorf("%d checks, destructive %v: %+v", len(p.Duplicates), p.Destructive, p.Duplicates)
			}
		})
	}
	// A new table is empty, and has them from the start.
	p := revision(t, `{"d":{}}`, `[{"kind":"add_model","domain":"d","name":"m","definition":{"$db":{"unique":["a"]},`+m+`},"index":0}]`)
	inOrder(t, sqlplan.Text(p.Segments), "CREATE TABLE", `CONSTRAINT "d_m_a_key" UNIQUE ("a")`)
	if len(p.Duplicates) != 0 {
		t.Errorf("checks on a new table: %+v", p.Duplicates)
	}
}

// The check asks for the values the revision will leave, from the table as it is before.
func TestDuplicatesAsk(t *testing.T) {
	const start = `{"d":{"m":{"a":"string","b":{"type":"int32","nullable":true},"at":"date_time"}}}`
	const at = `"domain":"d","model":"m"`
	null := `{"type":"int32","nullable":true}`
	ask := func(vals, given string) string {
		n := strings.Count(vals, " AS ")
		var names, all []string
		for i := range n {
			names = append(names, fmt.Sprintf("c%d", i+1))
			all = append(all, names[i]+" IS NOT NULL")
		}
		return `SELECT count(*) FROM (SELECT FROM (SELECT ` + vals + ` FROM ` + given + `) v WHERE ` + strings.Join(all, " AND ") + ` GROUP BY ` + strings.Join(names, ", ") + ` HAVING count(*) > 1) d`
	}
	for name, c := range map[string]struct {
		steps string
		want  []sqlplan.Duplicates
	}{
		"renamed first": {`{"kind":"rename_field",` + at + `,"from":"a","to":"z","rewrites":[]},{"kind":"rename_domain","from":"d","to":"e","rewrites":[]},
			{"kind":"set_db","target":{"level":"model","domain":"e","model":"m"},"key":"unique","to":["z"]}`,
			[]sqlplan.Duplicates{{Model: "e:m", Fields: []string{"z"}, SQL: ask(`"a" AS c1`, `"d_m"`)}}},
		"a new empty field": {`{"kind":"add_field",` + at + `,"name":"n","definition":` + null + `,"index":0},` + setUnique(`"to":["n",["a","n"]]`), nil},
		"a new filled field": {`{"kind":"add_field",` + at + `,"name":"n","definition":"int32","index":0,"backfill":7},` + setUnique(`"to":[["a","n"]]`),
			[]sqlplan.Duplicates{{Model: "d:m", Fields: []string{"a", "n"}, SQL: ask(`"a" AS c1, $1::scalars.int32 AS c2`, `"d_m"`), Args: []any{"7"}}}},
		"empty rows filled": {setUnique(`"to":["b"]`) + `,{"kind":"change_field",` + at + `,"name":"b","from":` + null + `,"to":"int32","backfill":7}`,
			[]sqlplan.Duplicates{{Model: "d:m", Fields: []string{"b"}, SQL: ask(`"b" AS c1`, `"d_m"`)},
				{Model: "d:m", Fields: []string{"b"}, SQL: ask(`COALESCE("b", $1::scalars.int32) AS c1`, `"d_m"`), Args: []any{"7"}}}},
		"a type that changes": {`{"kind":"change_field",` + at + `,"name":"at","from":"date_time","to":"date"},` + setUnique(`"to":["at"]`),
			[]sqlplan.Duplicates{{Model: "d:m", Fields: []string{"at"}, SQL: ask(`("at")::scalars.date AS c1`, `"d_m"`)}}},
		"to a new enum": {`{"kind":"change_field",` + at + `,"name":"a","from":"string","to":{"type":"enum","values":["x"]}},` + setUnique(`"to":["a"]`),
			[]sqlplan.Duplicates{{Model: "d:m", Fields: []string{"a"}, SQL: ask(`("a")::text AS c1`, `"d_m"`)}}},
	} {
		t.Run(name, func(t *testing.T) {
			got := revision(t, start, "["+c.steps+"]").Duplicates
			for i := range got {
				for j, a := range got[i].Args {
					got[i].Args[j] = fmt.Sprint(a)
				}
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
	// A list that no longer fits stops the plan at that step.
	planErr(t, start, `[`+setUnique(`"to":["a"]`)+`,{"kind":"change_field",`+at+`,"name":"a","from":"string","to":"any"}]`, errs.UnsupportedSetting)
}

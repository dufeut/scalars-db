package sqlplan_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/sqlplan"
)

func enumOf(values string) string { return `{"type":"enum","values":[` + values + `]}` }

const inWorkspace = `"$db":{"access":"workspace"},`

// With access rules an enum is text with a check, which the shorter one replaces.
func TestTextEnumLosesValues(t *testing.T) {
	const abc, a = `"a","b","c"`, `"a"`
	to := func(from, to string) string { return changeField("s", enumOf(from), enumOf(to), "") }
	start := `{` + inWorkspace + `"d":{"m":{"s":` + enumOf(abc) + `}}}`

	p := revision(t, start, "["+to(abc, a)+"]")
	if sql := sqlplan.Text(p.Segments); sql != `ALTER TABLE "d_m" DROP CONSTRAINT "d_m_s_check";`+"\n"+`ALTER TABLE "d_m" ADD CONSTRAINT "d_m_s_check" CHECK ("s" = ANY (ARRAY['a']));` {
		t.Errorf("got:\n%s", sql)
	}
	if len(p.Outside) != 1 || !reflect.DeepEqual(p.Outside[0].Gone, []string{"b", "c"}) || p.Destructive {
		t.Errorf("destructive %v, %+v", p.Destructive, p.Outside)
	}
	p = revision(t, start, "["+to(abc, `"a","c","d"`)+"]")
	if len(p.Outside) != 1 || !reflect.DeepEqual(p.Outside[0].Gone, []string{"b"}) {
		t.Errorf("one goes and one comes: %+v", p.Outside)
	}
	p = revision(t, start, "["+to(abc, a)+","+to(a, abc)+"]")
	if len(p.Outside) != 1 || len(p.Outside[0].Gone) != 0 || !strings.Contains(p.Outside[0].SQL, "'b'") {
		t.Errorf("out and back: %+v", p.Outside)
	}
	// Values the field has only in between are no values that go.
	p = revision(t, start, "["+to(abc, `"a","b","c","d"`)+","+to(`"a","b","c","d"`, `"b","c"`)+"]")
	if len(p.Outside) != 1 || !reflect.DeepEqual(p.Outside[0].Gone, []string{"a"}) {
		t.Errorf("in between: %+v", p.Outside)
	}
	// A limit on what was no enum is still a limit.
	p = revision(t, `{`+inWorkspace+`"d":{"m":{"s":"string"}}}`, "["+changeField("s", `"string"`, enumOf(a), "")+"]")
	if len(p.Outside) != 1 || p.Outside[0].Gone != nil {
		t.Errorf("a text: %+v", p.Outside)
	}
}

func rebuilt(typ, values string, columns ...string) string {
	name := typ[strings.LastIndex(typ, ".")+1:]
	old := strings.TrimSuffix(typ, name) + `"scalars_old_enum"`
	return "ALTER TYPE " + typ + ` RENAME TO "scalars_old_enum"` + ";\nCREATE TYPE " + typ + " AS ENUM (" + values + ");\n" + strings.Join(columns, ";\n") + ";\nDROP TYPE " + old + ";"
}

func downOf(t *testing.T, start, steps string) *sqlplan.RevisionPlan {
	t.Helper()
	// A plan down takes the steps as they are written, from the snapshot.
	b := revisionBundle(t, start, steps)
	b.Revisions[0].Snapshot, b.Revisions[0].Down = b.Base, b.Revisions[0].Up
	p, err := sqlplan.PlanRevision(t.Context(), b, 1, true, catalog.Default(), "app_user")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEnumTypeLosesValues(t *testing.T) {
	const ab, a, abc, d = `"a","b"`, `"a"`, `"a","b","c"`, `,"$db":{"default":"a"}`
	enum := func(values, more string) string { return `{"type":"enum","values":[` + values + `]` + more + `}` }
	to := func(from, to string) string { return changeField("s", enum(from, ""), enum(to, ""), "") }
	start := func(values string) string { return `{"d":{"m":{"s":` + enum(values, "") + `}}}` }
	convert := func(table, column, typ string) string {
		return `ALTER TABLE ` + table + ` ALTER COLUMN ` + column + ` TYPE ` + typ + ` USING ` + column + `::text::` + typ
	}
	const counted = `SELECT count(*) FROM (SELECT "s" AS c FROM "d_m") v WHERE (c::text = ANY (ARRAY['a']::text[])) IS FALSE`
	for name, c := range map[string]struct {
		start, steps string
		down         bool
		sql          string
		counts       []sqlplan.Outside
		rewrites     int
	}{
		"one goes": {start(ab), to(ab, a), false, rebuilt(`"d_m_s"`, `'a'`, convert(`"d_m"`, `"s"`, `"d_m_s"`)),
			[]sqlplan.Outside{{Model: "d:m", Field: "s", Gone: []string{"b"}, SQL: counted}}, 1},
		"one goes on the way down": {start(ab), to(ab, a), true, rebuilt(`"d_m_s"`, `'a'`, convert(`"d_m"`, `"s"`, `"d_m_s"`)),
			[]sqlplan.Outside{{Model: "d:m", Field: "s", Gone: []string{"b"}, SQL: counted}}, 1},
		"one comes": {start(a), to(a, ab), false, `ALTER TYPE "d_m_s" ADD VALUE IF NOT EXISTS 'b';`, nil, 0},
		// Postgres would not let the rest of the transaction use an added one.
		"one comes on the way down": {start(a), to(a, ab), true, rebuilt(`"d_m_s"`, `'a', 'b'`, convert(`"d_m"`, `"s"`, `"d_m_s"`)), nil, 1},
		"out and back":              {start(ab), to(ab, a) + "," + to(a, ab), false, "", nil, 0},
		"out and back, down":        {start(ab), to(ab, a) + "," + to(a, ab), true, "", nil, 0},
		"in and out, down": {start(a), to(a, ab) + "," + to(ab, a), true, rebuilt(`"d_m_s"`, `'a', 'b'`, convert(`"d_m"`, `"s"`, `"d_m_s"`)) + "\n" +
			rebuilt(`"d_m_s"`, `'a'`, convert(`"d_m"`, `"s"`, `"d_m_s"`)), nil, 2},
		"another one": {start(ab), to(ab, `"a","c"`), false, `ALTER TYPE "d_m_s" ADD VALUE IF NOT EXISTS 'c';` + "\n\n" + rebuilt(`"d_m_s"`, `'a', 'c'`, convert(`"d_m"`, `"s"`, `"d_m_s"`)),
			[]sqlplan.Outside{{Model: "d:m", Field: "s", Gone: []string{"b"}, SQL: strings.Replace(counted, `'a'`, `'a', 'c'`, 1)}}, 1},
		"with a default": {`{"d":{"m":{"s":` + enum(ab, d) + `}}}`, changeField("s", enum(ab, d), enum(a, d), ""), false,
			rebuilt(`"d_m_s"`, `'a'`, `ALTER TABLE "d_m" ALTER COLUMN "s" DROP DEFAULT`, convert(`"d_m"`, `"s"`, `"d_m_s"`), `ALTER TABLE "d_m" ALTER COLUMN "s" SET DEFAULT 'a'`),
			[]sqlplan.Outside{{Model: "d:m", Field: "s", Gone: []string{"b"}, SQL: counted}}, 1},
		"shared by two tables": {`{"d":{"m":{"s":` + enum(ab, "") + `},"n":{"t":"m.s"}}}`, to(ab, a), false,
			rebuilt(`"d_m_s"`, `'a'`, convert(`"d_m"`, `"s"`, `"d_m_s"`), convert(`"d_n"`, `"t"`, `"d_m_s"`)),
			[]sqlplan.Outside{{Model: "d:m", Field: "s", Gone: []string{"b"}, SQL: counted},
				{Model: "d:n", Field: "t", Gone: []string{"b"}, SQL: strings.NewReplacer(`"s"`, `"t"`, "d_m", "d_n").Replace(counted)}}, 2},
		"dropped after": {start(ab), to(ab, a) + `,{"kind":"remove_field","domain":"d","model":"m","name":"s","definition":` + enum(a, "") + `,"index":0}`, false,
			`ALTER TABLE "d_m" DROP COLUMN "s";` + "\n" + `DROP TYPE "d_m_s";`, nil, 0},
	} {
		t.Run(name, func(t *testing.T) {
			var p *sqlplan.RevisionPlan
			if c.down {
				p = downOf(t, c.start, "["+c.steps+"]")
			} else {
				p = revision(t, c.start, "["+c.steps+"]")
			}
			sql := sqlplan.Text(p.Segments)
			if sql != c.sql {
				t.Errorf("got:\n%s\nwant:\n%s", sql, c.sql)
			}
			if !reflect.DeepEqual(p.Outside, c.counts) || p.Destructive != (name == "dropped after") {
				t.Errorf("destructive %v, counts\n%+v\nwant\n%+v", p.Destructive, p.Outside, c.counts)
			}
			n := 0
			for _, s := range p.Segments {
				for _, st := range s.Statements {
					if st.Rewrites != nil {
						n++
					}
				}
			}
			if n != c.rewrites {
				t.Errorf("%d rewrites, want %d", n, c.rewrites)
			}
		})
	}
	// Renamed beside it: counted by the old names, made again by the new ones.
	p := revision(t, start(ab), `[`+to(ab, a)+`,{"kind":"rename_field","domain":"d","model":"m","from":"s","to":"z","rewrites":[]},{"kind":"rename_model","domain":"d","from":"m","to":"n","rewrites":[]},{"kind":"rename_domain","from":"d","to":"e","rewrites":[]}]`)
	if sql := sqlplan.Text(p.Segments); !strings.HasSuffix(sql, rebuilt(`"e_n_z"`, `'a'`, convert(`"e_n"`, `"z"`, `"e_n_z"`))) {
		t.Errorf("renamed:\n%s", sql)
	}
	if want := []sqlplan.Outside{{Model: "e:n", Field: "z", Gone: []string{"b"}, SQL: counted}}; !reflect.DeepEqual(p.Outside, want) {
		t.Errorf("renamed: %+v", p.Outside)
	}
	// A copy that gets a shorter list of its own gets a type of its own.
	p = revision(t, `{"d":{"m":{"s":`+enum(abc, "")+`,"t":"m.s"}}}`, "["+changeField("t", `"m.s"`, `{"type":"m.s","values":["a"]}`, "")+"]")
	if len(p.Outside) != 1 || p.Outside[0].Field != "t" || !reflect.DeepEqual(p.Outside[0].Gone, []string{"b", "c"}) || strings.Contains(sqlplan.Text(p.Segments), "scalars_old_enum") {
		t.Errorf("a copy: %+v\n%s", p.Outside, sqlplan.Text(p.Segments))
	}
}

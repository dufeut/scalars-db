//go:build integration

package scalarsdb_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/dufeut/scalars-db/internal/scalars"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func changePerson(name, from, to, backfill string) string {
	s := `{"kind":"change_field",` + onPerson + `,"name":"` + name + `","from":` + from + `,"to":` + to
	if backfill != "" {
		s += `,"backfill":` + backfill
	}
	return s + "}"
}

// limited is a bundle whose second version changes field x of app:person.
func limited(t *testing.T, from, to string) []byte {
	t.Helper()
	return filledFrom(t, `{"x":`+from+`}`, "["+changePerson("x", from, to, "")+"]", "["+changePerson("x", to, from, "")+"]", `{"x":`+to+`}`)
}

func addX(t *testing.T, pool *pgxpool.Pool, values ...any) {
	t.Helper()
	for i, v := range values {
		exec(t, pool, `INSERT INTO "app_person" ("id","x") VALUES ($1,$2)`, fmt.Sprintf("01890a5d-ac96-774b-bcce-%012d", i+1), v)
	}
}

func rollbackTo1(raw []byte) scalarsdb.Job {
	return scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(1), ConfirmDestroy: true}
}

func TestLimitsRefuseRowsOutside(t *testing.T) {
	for name, c := range map[string]struct {
		from, to string
		values   []any // the first two are outside
		fix      string
	}{
		"a lower max":       {`{"type":"string","max":9,"nullable":true}`, `{"type":"string","max":5,"nullable":true}`, []any{"zebra77", "zebra7", "zebra", nil}, `left(x, 5)`},
		"at least":          {`{"type":"int32","nullable":true}`, `{"type":"int32","gte":7777,"nullable":true}`, []any{-7776, 7776, 7777, nil}, `7777`},
		"a decimal":         {`{"type":"decimal","precision":10,"scale":2}`, `{"type":"decimal","precision":10,"scale":2,"lte":"0.99"}`, []any{"777.77", "1.00", "0.99", "-5"}, `0`},
		"items in jsonb":    {`{"type":"array","items":"string"}`, `{"type":"array","items":"string","min":2}`, []any{`["zebra"]`, `[]`, `["a","b"]`}, `'["a","b"]'`},
		"what isn't a list": {`{"type":"array","items":"string"}`, `{"type":"array","items":"string","max":2}`, []any{`"zebra"`, `{"a":"zebra"}`, `[]`}, `'[]'`},
		"items in an array": {`{"type":"array","items":"string","$db":{"store":"array"}}`, `{"type":"array","items":"string","min":2,"$db":{"store":"array"}}`, []any{`{zebra}`, `{}`, `{a,b}`}, `'{a,b}'`},
		"keys":              {`"object"`, `{"type":"object","max":1}`, []any{`{"a":"zebra","b":1}`, `{"a":1,"b":1,"c":1}`, `{"a":1}`, `{}`}, `'{}'`},
		"not blank":         {`{"type":"string","nullable":true}`, `{"type":"string","blank":false,"nullable":true}`, []any{" \u0085\u3000\t", "", " zebra ", "\u200b", nil}, `'a'`},
		"a text, not blank": {`"text"`, `{"type":"text","blank":false,"max":9}`, []any{"  ", "zebra zebra", "zebra"}, `'a'`},
		"with another type": {`{"type":"string"}`, `{"type":"int32","lt":100}`, []any{"777", "100", "99"}, `'5'`},
	} {
		t.Run(name, func(t *testing.T) {
			raw := limited(t, c.from, c.to)
			eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
				mustRun(t, pool, apply(raw, intp(1)))
				addX(t, pool, c.values...)
				job := apply(raw, nil)
				job.ConfirmDestroy = true
				wantRefused(t, pool, job, scalarsdb.OutsideLimits, "revision 2 limits x in app:person, but 2 rows have a value outside that; change those rows first", "zebra", "777.77")
				exec(t, pool, `UPDATE "app_person" SET x = `+c.fix+` WHERE id::text ~ '1$'`)
				wantRefused(t, pool, job, scalarsdb.OutsideLimits, "but 1 row has a value outside that; change that row first")
				exec(t, pool, `UPDATE "app_person" SET x = `+c.fix+` WHERE id::text ~ '2$'`)
				mustRun(t, pool, job)
				noDrift(t, pool, raw)
				exec(t, pool, `ALTER TABLE "app_person" DROP CONSTRAINT "app_person_x_check"`)
				if d := drift(t, pool, raw); len(d) == 0 {
					t.Error("drift does not see the dropped limit")
				}
			})
		})
	}
}

// Renamed, another type, filled and limited, all in one version.
func TestLimitsAfterOtherChanges(t *testing.T) {
	const was, now = `{"type":"string","nullable":true}`, `{"type":"int32","gt":5}`
	raw := filledFrom(t, `{"x":`+was+`,"y":"string"}`,
		`[{"kind":"rename_field",`+onPerson+`,"from":"x","to":"n","rewrites":[]},{"kind":"rename_field",`+onPerson+`,"from":"y","to":"x","rewrites":[]},`+changePerson("n", was, now, "6")+`]`,
		`[`+changePerson("n", now, was, "")+`,{"kind":"rename_field",`+onPerson+`,"from":"x","to":"y","rewrites":[],"reversed":true},{"kind":"rename_field",`+onPerson+`,"from":"n","to":"x","rewrites":[],"reversed":true}]`,
		`{"n":`+now+`,"x":"string"}`)
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, intp(1)))
		exec(t, pool, `INSERT INTO "app_person" ("id","x","y") VALUES ('01890a5d-ac96-774b-bcce-000000000001',NULL,'a'),('01890a5d-ac96-774b-bcce-000000000002','5','b'),('01890a5d-ac96-774b-bcce-000000000003','7','c')`)
		job := apply(raw, nil)
		job.ConfirmDestroy = true
		wantRefused(t, pool, job, scalarsdb.OutsideLimits, "limits n in app:person, but 1 row has")
		exec(t, pool, `UPDATE "app_person" SET x = '8' WHERE x = '5'`)
		mustRun(t, pool, job)
		noDrift(t, pool, raw)
		if n := count(t, pool, `SELECT sum(n)::int FROM "app_person"`); n != 21 {
			t.Errorf("the values add up to %d", n)
		}
	})
}

// A copy of a copy: the limit of the first reaches each that has none itself.
func TestLimitsOfCopies(t *testing.T) {
	const was, now = `"string"`, `{"type":"string","max":4}`
	more := `,"b":"person.x","c":{"type":"person.b","max":2}`
	raw := filledFrom(t, `{"x":`+was+more+`}`, "["+changePerson("x", was, now, "")+"]", "["+changePerson("x", now, was, "")+"]", `{"x":`+now+more+`}`)
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, intp(1)))
		noDrift(t, pool, raw)
		exec(t, pool, `INSERT INTO "app_person" ("id","x","b","c") VALUES ('01890a5d-ac96-774b-bcce-000000000001','four','zebra','ab')`)
		if _, err := pool.Exec(context.Background(), `UPDATE "app_person" SET c = 'abc'`); err == nil {
			t.Error("a copy's own limit is not there")
		}
		wantRefused(t, pool, apply(raw, nil), scalarsdb.OutsideLimits, "limits b in app:person", "zebra")
		exec(t, pool, `UPDATE "app_person" SET b = 'b'`)
		mustRun(t, pool, apply(raw, nil))
		noDrift(t, pool, raw)
	})
}

// The version tightens x and keeps b as it was: rows that fit b are no reason to stop.
func TestLimitsJudgedAtTheEnd(t *testing.T) {
	const was, now, copied, own = `{"type":"string","max":9}`, `{"type":"string","max":5}`, `"person.x"`, `{"type":"person.x","max":9}`
	raw := filledFrom(t, `{"x":`+was+`,"b":`+copied+`}`, "["+changePerson("x", was, now, "")+","+changePerson("b", copied, own, "")+"]",
		"["+changePerson("b", own, copied, "")+","+changePerson("x", now, was, "")+"]", `{"x":`+now+`,"b":`+own+`}`)
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, intp(1)))
		exec(t, pool, `INSERT INTO "app_person" ("id","x","b") VALUES ('01890a5d-ac96-774b-bcce-000000000001','yak','zebra77')`)
		mustRun(t, pool, apply(raw, nil))
		noDrift(t, pool, raw)
		mustRun(t, pool, rollbackTo1(raw))
		noDrift(t, pool, raw)
	})
}

// What was in jsonb, unchecked, is counted before it moves into columns.
func TestLimitsOfMovedValues(t *testing.T) {
	v := func(store string) string { return `{"type":"extra","nullable":true` + store + `}` }
	const domain = `"$kind":"embedded","n":{"type":"int32","gt":5},"s":{"type":"string","nullable":true}`
	model := func(store, more string) string { return `{"v":` + v(store) + more + `}` }
	set := func(key string) string {
		return `{"kind":"set_db","target":{"level":"field",` + onPerson + `,"field":"v"},"key":"store","` + key + `":"columns"}`
	}
	contents := func(person string) string { return `{"extra":{` + domain + `},"person":` + person + `}` }
	nick := addField("nick", `"string"`, 1, `"x"`)
	raw := genesis(t, "moved",
		map[string]any{
			"up":       js(t, `[{"kind":"add_domain","name":"app","contents":`+contents(model("", ""))+`}]`),
			"down":     js(t, `[{"kind":"remove_domain","name":"app","contents":`+contents(model("", ""))+`}]`),
			"risk":     js(t, `{"up":[[]],"down":[["destructive"]]}`),
			"snapshot": js(t, `{"app":`+contents(model("", ""))+`}`),
		},
		map[string]any{
			"up":       js(t, "["+nick+","+set("to")+"]"),
			"down":     js(t, "["+set("from")+","+removeField("nick", `"string"`, 1)+"]"),
			"risk":     js(t, `{"up":[[],[]],"down":[[],["destructive"]]}`),
			"snapshot": js(t, `{"app":`+contents(model(`,"$db":{"store":"columns"}`, `,"nick":"string"`))+`}`),
		})
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, intp(1)))
		exec(t, pool, `INSERT INTO "app_person" ("id","v") VALUES ('01890a5d-ac96-774b-bcce-000000000001','{"n":3,"s":"zebra"}'),('01890a5d-ac96-774b-bcce-000000000002','{"n":6}'),('01890a5d-ac96-774b-bcce-000000000003',NULL)`)
		wantRefused(t, pool, apply(raw, nil), scalarsdb.OutsideLimits, "limits v.n in app:person, but 1 row has", "zebra")
		exec(t, pool, `UPDATE "app_person" SET v = '{"n":7}' WHERE v @> '{"n":3}'`)
		mustRun(t, pool, apply(raw, nil))
		noDrift(t, pool, raw)
	})
}

// The same, when the version first renames and fills inside the jsonb, and
// loosens the limit at the end.
func TestLimitsOfChangedMovedValues(t *testing.T) {
	const v = `"$kind":"embedded",`
	contents := func(fields, store string) string {
		return `{"extra":{` + v + fields + `},"person":{"v":{"type":"extra","nullable":true` + store + `}}}`
	}
	const n5, n4, k5, k3 = `{"type":"int32","gt":5}`, `{"type":"int32","gt":4}`, `{"type":"int32","gt":5}`, `{"type":"int32","gt":3}`
	const onExtra = `"domain":"app","model":"extra"`
	from, to := contents(`"n":`+n5, ""), contents(`"m":`+n4+`,"k":`+k3, `,"$db":{"store":"columns"}`)
	raw := genesis(t, "moved",
		map[string]any{
			"up":       js(t, `[{"kind":"add_domain","name":"app","contents":`+from+`}]`),
			"down":     js(t, `[{"kind":"remove_domain","name":"app","contents":`+from+`}]`),
			"risk":     js(t, `{"up":[[]],"down":[["destructive"]]}`),
			"snapshot": js(t, `{"app":`+from+`}`),
		},
		map[string]any{
			"up": js(t, `[{"kind":"rename_field",`+onExtra+`,"from":"n","to":"m","rewrites":[]},
				{"kind":"add_field",`+onExtra+`,"name":"k","definition":`+k5+`,"index":1,"backfill":6},
				{"kind":"set_db","target":{"level":"field",`+onPerson+`,"field":"v"},"key":"store","to":"columns"},
				{"kind":"change_field",`+onExtra+`,"name":"m","from":`+n5+`,"to":`+n4+`},
				{"kind":"change_field",`+onExtra+`,"name":"k","from":`+k5+`,"to":`+k3+`}]`),
			"down": js(t, `[{"kind":"change_field",`+onExtra+`,"name":"k","from":`+k3+`,"to":`+k5+`},
				{"kind":"change_field",`+onExtra+`,"name":"m","from":`+n4+`,"to":`+n5+`},
				{"kind":"set_db","target":{"level":"field",`+onPerson+`,"field":"v"},"key":"store","from":"columns"},
				{"kind":"remove_field",`+onExtra+`,"name":"k","definition":`+k5+`,"index":1},
				{"kind":"rename_field",`+onExtra+`,"from":"m","to":"n","rewrites":[]}]`),
			"risk":     js(t, `{"up":[[],[],[],[],[]],"down":[[],[],[],["destructive"],[]]}`),
			"snapshot": js(t, `{"app":`+to+`}`),
		})
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, intp(1)))
		exec(t, pool, `INSERT INTO "app_person" ("id","v") VALUES ('01890a5d-ac96-774b-bcce-000000000001','{"n":3}'),('01890a5d-ac96-774b-bcce-000000000002','{"n":9}'),('01890a5d-ac96-774b-bcce-000000000003',NULL)`)
		wantRefused(t, pool, apply(raw, nil), scalarsdb.OutsideLimits, "limits v.m in app:person, but 1 row has")
		exec(t, pool, `UPDATE "app_person" SET v = '{"n":5}' WHERE v @> '{"n":3}'`)
		mustRun(t, pool, apply(raw, nil))
		noDrift(t, pool, raw)
		var got string
		if err := pool.QueryRow(context.Background(), `SELECT string_agg(concat(v_m,' ',v_k), ',' ORDER BY id) FROM app_person`).Scan(&got); err != nil || got != "5 6,9 6, " {
			t.Errorf("got %q, %v", got, err)
		}
	})
}

func TestLimitsRefuseFirstValues(t *testing.T) {
	for name, c := range map[string][2]string{
		"a backfill": {`{"type":"int32","gt":5}`, `5`},
		"a default":  {`{"type":"int32","gt":5,"$db":{"default":5}}`, ``},

		"a blank backfill": {`{"type":"string","blank":false}`, `" "`},
		"a blank default":  {`{"type":"string","nullable":true,"blank":false,"$db":{"default":""}}`, ``},
	} {
		raw := filled(t, "["+addField("n", c[0], 2, c[1])+"]", "["+removeField("n", c[0], 2)+"]", `{`+personFields+`,"n":`+c[0]+`}`)
		eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
			mustRun(t, pool, apply(raw, intp(1)))
			addPeople(t, pool, [2]any{"a", nil})
			if _, err := run(t, pool, apply(raw, nil)); err == nil || !strings.Contains(err.Error(), "check") || len(rows(t, pool)) != 1 {
				t.Errorf("%s outside its limit: %v", name, err)
			}
		})
	}
}

func TestBlankRollbackRefusesRowsOutside(t *testing.T) {
	raw := limited(t, `{"type":"string","blank":false}`, `"string"`)
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, nil))
		addX(t, pool, "\t")
		wantRefused(t, pool, rollbackTo1(raw), scalarsdb.OutsideLimits, "1 row has")
		exec(t, pool, `UPDATE "app_person" SET x = 'yak'`)
		mustRun(t, pool, rollbackTo1(raw))
		noDrift(t, pool, raw)
	})
}

func TestLimitsRollbackRefusesRowsOutside(t *testing.T) {
	raw := limited(t, `{"type":"string","max":5}`, `"string"`)
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, nil))
		addX(t, pool, "zebra77")
		wantRefused(t, pool, rollbackTo1(raw), scalarsdb.OutsideLimits, "1 row has", "zebra")
		exec(t, pool, `UPDATE "app_person" SET x = 'yak'`)
		mustRun(t, pool, rollbackTo1(raw))
		noDrift(t, pool, raw)
	})
}

// A database from before blank: its new function is there before the rows are
// counted, and the signed-in role may run it.
func TestBlankAfterAnUpgrade(t *testing.T) {
	const was, now = `"string"`, `{"type":"string","blank":false}`
	step := func(from, to string) string {
		return `[{"kind":"change_field","domain":"d","model":"note","name":"title","from":` + from + `,"to":` + to + `}]`
	}
	raw := ownBundle([2]string{step(was, now), step(now, was)})
	onBoth(t, func(t *testing.T, env string) {
		pool, ws := ownDB(t, env, raw, "agent")
		exec(t, pool, `DROP FUNCTION scalars.blank_text(text)`)
		exec(t, pool, `ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC`)
		exec(t, pool, `UPDATE scalars_db.project SET scalars_version = '0.13.0'`)
		add := func(title string) string {
			_, err := at.By("agent", ws).Exec(pool, `INSERT INTO d_note (title) VALUES ($1)`, title)
			return at.Code(err)
		}
		if code := add(" "); code != "" {
			t.Fatal(code)
		}
		if _, err := run(t, pool, ownJob(raw, nil)); codeOf(err) != scalarsdb.OutsideLimits || !strings.Contains(err.Error(), "limits title in d:note, but 1 row has") {
			t.Fatal(err)
		}
		exec(t, pool, `UPDATE d_note SET title = 'a'`)
		mustRun(t, pool, ownJob(raw, nil))
		if code := add("b"); code != "" {
			t.Errorf("a title: %s", code)
		}
		if code := add("\u3000"); code != "23514" {
			t.Errorf("a blank title: %q", code)
		}
		noDrift(t, pool, raw)
	})
}

// A row the app writes after the count.
func TestLimitsRowWhileRunning(t *testing.T) {
	const was, now = `"string"`, `{"type":"string","max":5}`
	raw := filledFrom(t, `{"x":`+was+`}`, "["+addField("nick", `"string"`, 1, `"x"`)+","+changePerson("x", was, now, "")+"]",
		"["+changePerson("x", now, was, "")+","+removeField("nick", `"string"`, 1)+"]", `{"x":`+now+`,"nick":"string"}`)
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, intp(1)))
		addX(t, pool, "yak")
		job := apply(raw, nil)
		var log bytes.Buffer
		job.Logger = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
		wrote := false
		job.OnEvent = func(e scalarsdb.Event) {
			if e.Kind == scalarsdb.BackfillProgress && !wrote {
				wrote = true
				exec(t, pool, `INSERT INTO "app_person" ("id","x","nick") VALUES ('01890a5d-ac96-774b-bcce-000000000009','zebra77','y')`)
			}
		}
		_, err := run(t, pool, job)
		if codeOf(err) != scalarsdb.OutsideLimits || strings.Contains(err.Error()+log.String(), "zebra") {
			t.Fatalf("got %v\n%s", err, log.String())
		}
		exec(t, pool, `UPDATE "app_person" SET x = 'yak'`)
		mustRun(t, pool, apply(raw, nil))
		noDrift(t, pool, raw)
	})
}

// Postgres takes and refuses what scalars does, at each limit and beside it.
func TestLimitsAgreeWithScalars(t *testing.T) {
	blanks := []string{`""`, `"a"`, `" a "`, `"  "`, `"\t\n\u000b\f\r "`, `"\u0085\u00a0\u1680\u2000\u200a\u2028\u2029\u202f\u205f\u3000"`, `"\u200b"`, `"\ufeff\ufeff"`, `"\u0001 "`, `"\u180e"`}
	fields := []struct {
		def    string
		values []string // JSON
	}{
		{`{"type":"string","min":2,"max":3}`, []string{`"a"`, `"ab"`, `"abc"`, `"abcd"`, `"😀😀"`, `"😀😀😀😀"`, `"e\u0301"`, `""`}},
		{`{"type":"text","min":1}`, []string{`""`, `" "`}},
		{`{"type":"string","blank":false}`, blanks},
		{`{"type":"text","blank":false,"min":2}`, blanks},
		{`{"type":"int32","gt":-2,"lt":2}`, []string{`-2`, `-1`, `1`, `2`}},
		{`{"type":"uint8","gte":1,"lte":9}`, []string{`0`, `1`, `9`, `10`}},
		{`{"type":"int64","gte":"9007199254740993","lt":"9223372036854775807"}`, []string{`"9007199254740992"`, `"9007199254740993"`, `"9223372036854775806"`, `"9223372036854775807"`}},
		{`{"type":"uint64","lte":"18446744073709551614"}`, []string{`"18446744073709551614"`, `"18446744073709551615"`}},
		{`{"type":"decimal","precision":6,"scale":2,"gt":"0","lt":"9.99"}`, []string{`"0"`, `"0.001"`, `"0.004"`, `"0.005"`, `"9.98"`, `"9.984"`, `"9.985"`, `"9.99"`, `"-0.00"`}},
		{`{"type":"decimal","gte":"0.10","lte":"99999999999999999999.5"}`, []string{`"0.1"`, `"0.0999"`, `"99999999999999999999.5"`, `"99999999999999999999.51"`}},
		{`{"type":"float32","gt":0.1,"lte":0.3}`, []string{`0.1`, `0.10000001`, `0.2`, `0.3`, `0.30000004`}},
		{`{"type":"float64","gte":0.1,"lt":1e21}`, []string{`0.1`, `0.09999999999999999`, `1e21`, `9e20`}},
		{`{"type":"array","items":"any","min":1,"max":2}`, []string{`[]`, `[[]]`, `[1,2]`, `[1,2,3]`, `[0]`}},
		{`{"type":"object","min":1,"max":2}`, []string{`{}`, `{"a":1}`, `{"a":1,"b":null}`, `{"a":1,"b":{},"c":1}`}},
	}
	var defs []string
	for i, f := range fields {
		defs = append(defs, fmt.Sprintf(`"f%d":%s,"nullable":true}`, i, strings.TrimSuffix(f.def, "}")))
	}
	model := `{` + strings.Join(defs, ",") + `}`
	raw := filledFrom(t, model, "["+addField("last", `{"type":"string","nullable":true}`, len(fields), "")+"]",
		"["+removeField("last", `{"type":"string","nullable":true}`, len(fields))+"]", strings.TrimSuffix(model, "}")+`,"last":{"type":"string","nullable":true}}`)
	var data any
	if err := json.Unmarshal([]byte(`{"app":{"person":`+model+`}}`), &data); err != nil {
		t.Fatal(err)
	}
	set, err := scalars.Models(data)
	if err != nil {
		t.Fatal(err)
	}
	person, _ := set.Get("app:person")
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, nil))
		n := 0
		for i, f := range fields {
			for _, v := range f.values {
				n++
				var value any
				if err := json.Unmarshal([]byte(v), &value); err != nil {
					t.Fatal(err)
				}
				name := fmt.Sprintf("f%d", i)
				text := v
				if s, ok := value.(string); ok {
					text = s
				}
				_, err := pool.Exec(context.Background(), `INSERT INTO "app_person" ("id","`+name+`") VALUES ($1,$2)`, fmt.Sprintf("01890a5d-ac96-774b-bcce-%012d", n), text)
				var pg *pgconn.PgError
				if err != nil && (!errors.As(err, &pg) || pg.Code != "23514") {
					t.Errorf("%s, %s: %v", f.def, v, err)
				}
				if want := person.IsValid(map[string]any{name: value}); want != (err == nil) {
					t.Errorf("%s, %s: scalars says %v, Postgres %v", f.def, v, want, err)
				}
			}
		}
	})
}

// The one place where scalars is stricter: Postgres rounds first.
func TestLimitsRoundedByPostgres(t *testing.T) {
	raw := limited(t, `{"type":"decimal","precision":6,"scale":2}`, `{"type":"decimal","precision":6,"scale":2,"lte":"0.99"}`)
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, nil))
		addX(t, pool, "0.994")
		if count(t, pool, `SELECT count(*) FROM "app_person" WHERE x = 0.99`) != 1 {
			t.Error("not kept as 0.99")
		}
		if _, err := pool.Exec(context.Background(), `UPDATE "app_person" SET x = 0.995`); err == nil {
			t.Error("0.995 is kept as 1.00, over the limit")
		}
	})
}

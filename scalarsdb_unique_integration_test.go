//go:build integration

package scalarsdb_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

const onPerson = `"domain":"app","model":"person"`

// uniqueStep is a set_db of unique on app:person; empty means not set.
func uniqueStep(from, to string) string {
	s := `{"kind":"set_db","target":{"level":"model",` + onPerson + `},"key":"unique"`
	if from != "" {
		s += `,"from":` + from
	}
	if to != "" {
		s += `,"to":` + to
	}
	return s + "}"
}

func addField(name, def string, at int, backfill string) string {
	s := fmt.Sprintf(`{"kind":"add_field",%s,"name":%q,"definition":%s,"index":%d`, onPerson, name, def, at)
	if backfill != "" {
		s += `,"backfill":` + backfill
	}
	return s + "}"
}

func removeField(name, def string, at int) string {
	return fmt.Sprintf(`{"kind":"remove_field",%s,"name":%q,"definition":%s,"index":%d}`, onPerson, name, def, at)
}

const personFields = `"name":"string","alias":{"type":"string","nullable":true}`

func addPeople(t *testing.T, pool *pgxpool.Pool, people ...[2]any) {
	t.Helper()
	for i, p := range people {
		id := fmt.Sprintf("01890a5d-ac96-774b-bcce-%012d", i+100)
		exec(t, pool, `INSERT INTO "app_person" ("id","name","alias") VALUES ($1,$2,$3)`, id, p[0], p[1])
	}
}

func wantDuplicates(t *testing.T, pool *pgxpool.Pool, job scalarsdb.Job, message string, secrets ...string) {
	t.Helper()
	wantRefused(t, pool, job, scalarsdb.DuplicateValues, message, secrets...)
}

// wantRefused checks that a job is refused with nothing changed, and that no
// value is in the error, the events or the log.
func wantRefused(t *testing.T, pool *pgxpool.Pool, job scalarsdb.Job, code scalarsdb.Code, message string, secrets ...string) {
	t.Helper()
	wantRefusedIn(t, "app_person", pool, job, code, message, secrets...)
}

func wantRefusedIn(t *testing.T, table string, pool *pgxpool.Pool, job scalarsdb.Job, code scalarsdb.Code, message string, secrets ...string) {
	t.Helper()
	all := `SELECT coalesce(md5(string_agg(p::text, '|' ORDER BY id)), '') || count(*) FROM "` + table + `" p`
	read := func() (s string) {
		if err := pool.QueryRow(context.Background(), all).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	schema, data, history := shape(t, pool), read(), fmt.Sprint(versions(rows(t, pool)))
	var log bytes.Buffer
	job.Logger = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	job.OnEvent = func(e scalarsdb.Event) { fmt.Fprintf(&log, "%+v\n", e) }
	_, err := run(t, pool, job)
	if codeOf(err) != code || !strings.Contains(err.Error(), message) {
		t.Fatalf("want %s with %q, got %v", code, message, err)
	}
	if shape(t, pool) != schema || read() != data || fmt.Sprint(versions(rows(t, pool))) != history {
		t.Errorf("something changed:\n%s\n%s", schema, shape(t, pool))
	}
	for _, s := range secrets {
		if strings.Contains(err.Error()+log.String(), s) {
			t.Errorf("%q is in the error or the log: %v\n%s", s, err, log.String())
		}
	}
}

func TestUniqueRefusesDuplicates(t *testing.T) {
	single := filled(t, "["+uniqueStep("", `["name"]`)+"]", "["+uniqueStep(`["name"]`, "")+"]", `{"$db":{"unique":["name"]},`+personFields+`}`)
	pair := filled(t, "["+uniqueStep("", `[["name","alias"]]`)+"]", "["+uniqueStep(`[["name","alias"]]`, "")+"]", `{"$db":{"unique":[["name","alias"]]},`+personFields+`}`)
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(single, intp(1)))
		addPeople(t, pool, [2]any{"zebra", "x"}, [2]any{"zebra", "x"}, [2]any{"zebra", "y"}, [2]any{"Zebra", nil}, [2]any{"yak", nil}, [2]any{"yak", nil})
		wantDuplicates(t, pool, apply(single, nil), "makes name unique in app:person, but 2 values are in more than one row", "zebra", "yak")
		wantDuplicates(t, pool, apply(pair, nil), "makes name with alias unique in app:person, but 1 value is", "zebra", "yak")
		exec(t, pool, `DELETE FROM "app_person" WHERE id = (SELECT id FROM "app_person" WHERE name = 'zebra' AND alias = 'x' LIMIT 1)`)
		mustRun(t, pool, apply(pair, nil)) // two yaks without an alias do not clash
		noDrift(t, pool, pair)
		if _, err := pool.Exec(context.Background(), `INSERT INTO "app_person" ("id","name","alias") VALUES ('01890a5d-ac96-774b-bcce-000000000001','zebra','y')`); err == nil || !strings.Contains(err.Error(), "23505") {
			t.Errorf("Postgres takes a duplicate: %v", err)
		}
		exec(t, pool, `ALTER TABLE "app_person" DROP CONSTRAINT "app_person__name__alias_key"`)
		if d := drift(t, pool, pair); len(d) == 0 {
			t.Error("drift does not see the dropped constraint")
		}
	})
}

// A backfill gives every row one value. It is committed before the constraint
// could fail, so this must be found first.
func TestUniqueBackfillFillsOneRow(t *testing.T) {
	bundle := func(def, value string, uniqueFirst bool) []byte {
		up := []string{addField("code", def, 2, value), uniqueStep("", `["code"]`)}
		down := []string{uniqueStep(`["code"]`, ""), removeField("code", def, 2)}
		model := `{"$db":{"unique":["code"]},` + personFields + `,"code":` + def + `}`
		if uniqueFirst { // on alias, which is then filled
			null := `{"type":"string","nullable":true}`
			change := `{"kind":"change_field",` + onPerson + `,"name":"alias","from":%s,"to":%s%s}`
			up = []string{uniqueStep("", `["alias"]`), fmt.Sprintf(change, null, `"string"`, `,"backfill":"x"`)}
			down = []string{fmt.Sprintf(change, `"string"`, null, ""), uniqueStep(`["alias"]`, "")}
			model = `{"$db":{"unique":["alias"]},"name":"string","alias":"string"}`
		}
		return filled(t, "["+strings.Join(up, ",")+"]", "["+strings.Join(down, ",")+"]", model)
	}
	for name, raw := range map[string][]byte{
		"text":         bundle(`"string"`, `"x"`, false),
		"enum":         bundle(`{"type":"enum","values":["x","y"]}`, `"x"`, false),
		"unique first": bundle("", "", true),
	} {
		t.Run(name, func(t *testing.T) {
			for n := range 3 {
				pool := testdb.New(t, url16)
				mustRun(t, pool, apply(raw, intp(1)))
				addPeople(t, pool, [][2]any{{"a", nil}, {"a", nil}}[:n]...)
				if n < 2 {
					mustRun(t, pool, apply(raw, nil))
					noDrift(t, pool, raw)
					continue
				}
				before := shape(t, pool)
				_, err := run(t, pool, apply(raw, nil))
				if c := codeOf(err); c != scalarsdb.DuplicateValues && c != scalarsdb.UnsupportedBackfill {
					t.Errorf("%d rows: got %v", n, err)
				}
				if shape(t, pool) != before || len(rows(t, pool)) != 1 {
					t.Errorf("%d rows: something changed", n)
				}
			}
		})
	}
}

// The pair is unique already; filling one of its fields makes two rows equal.
func TestUniqueBackfillMakesDuplicates(t *testing.T) {
	const null = `{"type":"string","nullable":true}`
	const with = `{"$db":{"unique":[["name","alias"]]},` + personFields + `}`
	change := `{"kind":"change_field",` + onPerson + `,"name":"alias","from":%s,"to":%s%s}`
	raw := genesis(t, "pairs",
		map[string]any{
			"up":       js(t, `[{"kind":"add_domain","name":"app","contents":{"person":`+with+`}}]`),
			"down":     js(t, `[{"kind":"remove_domain","name":"app","contents":{"person":`+with+`}}]`),
			"risk":     js(t, `{"up":[[]],"down":[["destructive"]]}`),
			"snapshot": js(t, `{"app":{"person":`+with+`}}`),
		},
		map[string]any{
			"up":       js(t, "["+fmt.Sprintf(change, null, `"string"`, `,"backfill":"x"`)+"]"),
			"down":     js(t, "["+fmt.Sprintf(change, `"string"`, null, "")+"]"),
			"risk":     js(t, `{"up":[[]],"down":[[]]}`),
			"snapshot": js(t, `{"app":{"person":{"$db":{"unique":[["name","alias"]]},"name":"string","alias":"string"}}}`),
		})
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, intp(1)))
		addPeople(t, pool, [2]any{"zebra", "x"}, [2]any{"zebra", nil}, [2]any{"yak", nil})
		wantDuplicates(t, pool, apply(raw, nil), "1 value is", "zebra")
		exec(t, pool, `UPDATE "app_person" SET alias = 'z' WHERE alias = 'x'`)
		mustRun(t, pool, apply(raw, nil))
		noDrift(t, pool, raw)
	})
}

// Values that become equal when the type changes.
func TestUniqueTypeChange(t *testing.T) {
	const from, to = `{"type":"decimal","precision":6,"scale":2}`, `"int32"`
	change := `{"kind":"change_field",` + onPerson + `,"name":"n","from":%s,"to":%s}`
	raw := filledFrom(t, `{"$db":{"unique":["n"]},`+personFields+`,"n":`+from+`}`,
		"["+fmt.Sprintf(change, from, to)+"]", "["+fmt.Sprintf(change, to, from)+"]",
		`{"$db":{"unique":["n"]},`+personFields+`,"n":`+to+`}`)
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, intp(1)))
		for i, n := range []string{"1.10", "1.20", "7.00"} {
			exec(t, pool, `INSERT INTO "app_person" ("id","name","n") VALUES ($1,'a',$2::text::numeric)`, fmt.Sprintf("01890a5d-ac96-774b-bcce-%012d", i), n)
		}
		if _, err := pool.Exec(context.Background(), `INSERT INTO "app_person" ("id","name","n") VALUES ('01890a5d-ac96-774b-bcce-000000000009','a',7)`); err == nil {
			t.Error("7 and 7.00 are not the same")
		}
		wantDuplicates(t, pool, apply(raw, nil), "1 value is")
		exec(t, pool, `DELETE FROM "app_person" WHERE n = 1.2`)
		mustRun(t, pool, apply(raw, nil))
	})
}

func TestUniqueRollbackRefusesDuplicates(t *testing.T) {
	const with = `{"$db":{"unique":["name"]},` + personFields + `}`
	raw := filledFrom(t, with, "["+uniqueStep(`["name"]`, "")+"]", "["+uniqueStep("", `["name"]`)+"]", `{`+personFields+`}`)
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, nil))
		addPeople(t, pool, [2]any{"zebra", nil}, [2]any{"zebra", nil})
		back := scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(1), ConfirmDestroy: true}
		wantDuplicates(t, pool, back, "1 value is", "zebra")
		exec(t, pool, `UPDATE "app_person" SET name = id::text`)
		mustRun(t, pool, back)
		noDrift(t, pool, raw)
	})
}

// A field gets a type that can't be unique, and only then leaves the list. The
// version applies and rolls back, and duplicates stop the way back.
func TestUniqueStopsFitting(t *testing.T) {
	const list = `{"type":"array","items":"string"}`
	change := func(from, to string) string {
		return `{"kind":"change_field",` + onPerson + `,"name":"name","from":` + from + `,"to":` + to + `}`
	}
	raw := filledFrom(t, `{"$db":{"unique":["name"]},`+personFields+`}`,
		"["+change(`"string"`, list)+","+uniqueStep(`["name"]`, "")+"]",
		"["+uniqueStep("", `["name"]`)+","+change(list, `"string"`)+"]",
		`{"name":`+list+`,"alias":{"type":"string","nullable":true}}`)
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		back := scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(1), ConfirmDestroy: true}
		up := apply(raw, nil)
		up.ConfirmDestroy = true
		mustRun(t, pool, up)
		noDrift(t, pool, raw)
		mustRun(t, pool, back)
		noDrift(t, pool, raw)
		mustRun(t, pool, up)
		addPeople(t, pool, [2]any{`["zebra"]`, nil}, [2]any{`["zebra"]`, nil})
		wantDuplicates(t, pool, back, "makes name unique in app:person", "zebra")
	})
}

// A renamed unique field keeps its index, and rolls back to its old name.
func TestUniqueRename(t *testing.T) {
	const with = `{"$db":{"unique":["name",["alias","name"]]},` + personFields + `}`
	raw := filledFrom(t, with,
		`[{"kind":"rename_field",`+onPerson+`,"from":"name","to":"title","rewrites":[]}]`,
		`[{"kind":"rename_field",`+onPerson+`,"from":"title","to":"name","rewrites":[],"reversed":true}]`,
		`{"$db":{"unique":["title",["alias","title"]]},"title":"string","alias":{"type":"string","nullable":true}}`)
	const oid = `SELECT 'app_person__%s_key'::regclass::oid::int`
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, intp(1)))
		before := count(t, pool, fmt.Sprintf(oid, "name"))
		mustRun(t, pool, apply(raw, nil))
		if after := count(t, pool, fmt.Sprintf(oid, "title")); after != before {
			t.Error("the index was built again")
		}
		noDrift(t, pool, raw)
		mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(1), ConfirmDestroy: true})
		noDrift(t, pool, raw)
	})
}

// A duplicate the app writes after the check: the constraint finds it, and the
// run can be finished once the row is changed.
func TestUniqueDuplicateWhileRunning(t *testing.T) {
	raw := filled(t, "["+addField("nick", `"string"`, 2, `"x"`)+","+uniqueStep("", `["name"]`)+"]",
		"["+uniqueStep(`["name"]`, "")+","+removeField("nick", `"string"`, 2)+"]",
		`{"$db":{"unique":["name"]},`+personFields+`,"nick":"string"}`)
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, intp(1)))
		addPeople(t, pool, [2]any{"zebra", nil})
		job := apply(raw, nil)
		var log bytes.Buffer
		job.Logger = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
		wrote := false
		job.OnEvent = func(e scalarsdb.Event) {
			if e.Kind == scalarsdb.BackfillProgress && !wrote {
				wrote = true
				exec(t, pool, `INSERT INTO "app_person" ("id","name","nick") VALUES ('01890a5d-ac96-774b-bcce-000000000001','zebra','y')`)
			}
		}
		_, err := run(t, pool, job)
		if codeOf(err) != scalarsdb.DuplicateValues || strings.Contains(err.Error()+log.String(), "zebra") {
			t.Fatalf("got %v\n%s", err, log.String())
		}
		exec(t, pool, `UPDATE "app_person" SET name = 'yak' WHERE nick = 'y'`)
		mustRun(t, pool, apply(raw, nil))
		noDrift(t, pool, raw)
	})
}

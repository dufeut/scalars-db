//go:build integration

package scalarsdb_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

// filled is a bundle whose v1 creates app_team and app_person (name, and a
// nullable alias) and whose v2 runs the steps in up. person is the person
// model after v2.
func filled(t *testing.T, up, down, person string) []byte {
	t.Helper()
	return filledFrom(t, `{"name":"string","alias":{"type":"string","nullable":true}}`, up, down, person)
}

// filledFrom is filled with v1 as the person model of the first version.
func filledFrom(t *testing.T, v1, up, down, person string) []byte {
	t.Helper()
	marks := func(steps string) []any {
		out := []any{}
		for range js(t, steps).([]any) {
			out = append(out, []any{})
		}
		return out
	}
	return genesis(t, "filled",
		map[string]any{
			"up":       js(t, `[{"kind":"add_domain","name":"app","contents":{"team":{"title":"string"},"person":`+v1+`}}]`),
			"down":     js(t, `[{"kind":"remove_domain","name":"app","contents":{"team":{"title":"string"},"person":`+v1+`}}]`),
			"risk":     js(t, `{"up":[[]],"down":[["destructive"]]}`),
			"snapshot": js(t, `{"app":{"team":{"title":"string"},"person":`+v1+`}}`),
		},
		map[string]any{
			"up": js(t, up), "down": js(t, down),
			"risk":     map[string]any{"up": marks(up), "down": marks(down)},
			"snapshot": js(t, `{"app":{"team":{"title":"string"},"person":`+person+`}}`),
		})
}

// addTwo adds a good required field, then the required field bad with the
// given definition and backfill: the second batch runs after the first is
// committed, so only a check up front can keep v2 from stopping half-way.
func addTwo(t *testing.T, def, backfill string) []byte {
	t.Helper()
	const at = `"domain":"app","model":"person"`
	return filled(t,
		`[{"kind":"add_field",`+at+`,"name":"nick","definition":"string","index":2,"backfill":"anon"},
		  {"kind":"add_field",`+at+`,"name":"bad","definition":`+def+`,"index":3,"backfill":`+backfill+`}]`,
		`[{"kind":"remove_field",`+at+`,"name":"bad","definition":`+def+`,"index":3},
		  {"kind":"remove_field",`+at+`,"name":"nick","definition":"string","index":2}]`,
		`{"name":"string","alias":{"type":"string","nullable":true},"nick":"string","bad":`+def+`}`)
}

const teamID = "01890a5d-ac96-774b-bcce-b302099a8057"

// A backfill value the column cannot take is refused before the revision
// changes anything, so a corrected bundle can be applied.
func TestBadBackfillLeavesNothing(t *testing.T) {
	quoted := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	for _, c := range []struct{ name, def, bad, good string }{
		{"domain", `"email"`, `"nope"`, `"a@b.com"`},
		{"number", `"int32"`, `"x"`, `7`},
		{"setting", `{"type":"string","length":3}`, `"toolong"`, `"ok"`},
		{"enum", `{"type":"enum","values":["a","b"]}`, `"c"`, `"b"`},
		{"link", `{"type":"link","to":"team"}`, quoted(strings.Replace(teamID, "8057", "8058", 1)), quoted(teamID)},
	} {
		t.Run(c.name, func(t *testing.T) {
			pool := testdb.New(t, url16)
			bad, good := addTwo(t, c.def, c.bad), addTwo(t, c.def, c.good)
			mustRun(t, pool, apply(bad, intp(1)))
			insertPeople(t, pool, 3)
			exec(t, pool, `INSERT INTO "app_team" ("id", "title") VALUES ($1, 'T')`, teamID)
			before := shape(t, pool)

			_, err := run(t, pool, apply(bad, nil))
			if codeOf(err) != scalarsdb.UnsupportedBackfill {
				t.Fatalf("want unsupported_backfill, got %v", err)
			}
			if got := versions(rows(t, pool)); len(got) != 1 || shape(t, pool) != before {
				t.Fatalf("want v1 untouched, got %v\n%s", got, shape(t, pool))
			}
			if res := mustRun(t, pool, apply(good, nil)); res.Current != 2 {
				t.Fatalf("corrected bundle: want at 2, got %+v", res)
			}
		})
	}
}

// One value cannot fill a one-to-one link of several rows.
func TestBackfillOneLink(t *testing.T) {
	raw := addTwo(t, `{"type":"link","to":"team","one":true}`, `"`+teamID+`"`)
	for n, want := range map[int]scalarsdb.Code{1: "", 2: scalarsdb.UnsupportedBackfill} {
		pool := testdb.New(t, url16)
		mustRun(t, pool, apply(raw, intp(1)))
		insertPeople(t, pool, n)
		exec(t, pool, `INSERT INTO "app_team" ("id", "title") VALUES ($1, 'T')`, teamID)
		if _, err := run(t, pool, apply(raw, nil)); codeOf(err) != want || (want == "" && err != nil) {
			t.Errorf("%d rows: want %q, got %v", n, want, err)
		}
	}
}

// A bad value nothing would be filled with does no harm: a chain that has it
// must still build a new database, and one with no NULLs left.
func TestBadBackfillUnused(t *testing.T) {
	pool := testdb.New(t, url16)
	if res := mustRun(t, pool, apply(addTwo(t, `{"type":"string","length":3}`, `"toolong"`), nil)); res.Current != 2 {
		t.Fatalf("empty table: want at 2, got %+v", res)
	}

	const at = `"domain":"app","model":"person"`
	const old, nw = `{"type":"string","nullable":true}`, `{"type":"string","length":3}`
	raw := filled(t,
		`[{"kind":"rename_field",`+at+`,"from":"alias","to":"aka","rewrites":[]},
		  {"kind":"change_field",`+at+`,"name":"aka","from":`+old+`,"to":`+nw+`,"backfill":"toolong"}]`,
		`[{"kind":"change_field",`+at+`,"name":"aka","from":`+nw+`,"to":`+old+`},
		  {"kind":"rename_field",`+at+`,"from":"aka","to":"alias","rewrites":[]}]`,
		`{"name":"string","aka":`+nw+`}`)
	pool = testdb.New(t, url16)
	mustRun(t, pool, apply(raw, intp(1)))
	insertPeople(t, pool, 3)
	if _, err := run(t, pool, apply(raw, nil)); codeOf(err) != scalarsdb.UnsupportedBackfill {
		t.Fatalf("NULLs to fill: want unsupported_backfill, got %v", err)
	}
	exec(t, pool, `UPDATE "app_person" SET "alias" = 'x'`)
	if res := mustRun(t, pool, apply(raw, nil)); res.Current != 2 {
		t.Fatalf("no NULLs: want at 2, got %+v", res)
	}
}

// Time limits of the role or URL are for the app's queries: a run must not be
// cut short by them, and must hand the connection back with them.
func TestTimeLimitsIgnored(t *testing.T) {
	for _, c := range []struct{ url, setting string }{{url16, "statement_timeout"}, {url18, "transaction_timeout"}} {
		t.Run(c.setting, func(t *testing.T) {
			pool := testdb.New(t, c.url)
			raw := people(t, "anon")
			mustRun(t, pool, apply(raw, intp(1)))
			insertPeople(t, pool, 3)
			exec(t, pool, `CREATE FUNCTION slow() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN PERFORM pg_sleep(0.3); RETURN NEW; END'`)
			exec(t, pool, `CREATE TRIGGER slow BEFORE UPDATE ON "app_person" FOR EACH ROW EXECUTE FUNCTION slow()`)
			cfg := pool.Config()
			cfg.MaxConns = 1
			cfg.ConnConfig.RuntimeParams[c.setting] = "200ms"
			limited, err := pgxpool.NewWithConfig(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer limited.Close()
			mustRun(t, limited, apply(raw, nil))
			var after string
			if err := limited.QueryRow(context.Background(), `SELECT current_setting($1)`, c.setting).Scan(&after); err != nil || after != "200ms" {
				t.Errorf("want %s back at 200ms, got %q %v", c.setting, after, err)
			}
		})
	}
}

// stopHalfWay applies v2 of raw and cancels in its backfill.
func stopHalfWay(t *testing.T, pool *pgxpool.Pool, raw []byte) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	job := apply(raw, nil)
	job.OnEvent = func(ev scalarsdb.Event) {
		if ev.Kind == scalarsdb.BackfillProgress {
			cancel()
		}
	}
	if _, err := scalarsdb.Run(ctx, job, pool); err == nil {
		t.Fatal("want the run cancelled")
	}
}

// A partial revision resumes only when the segments already done are the ones
// this build plans; another version may split the work differently.
func TestResumeNeedsSamePlan(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := people(t, "anon")
	mustRun(t, pool, apply(raw, intp(1)))
	insertPeople(t, pool, 6000)
	stopHalfWay(t, pool, raw)

	exec(t, pool, `UPDATE scalars_db.revisions SET plan = 'x' || plan WHERE version = 2`)
	for _, a := range []scalarsdb.Action{scalarsdb.Plan, scalarsdb.Apply} {
		if _, err := run(t, pool, scalarsdb.Job{Action: a, Bundle: raw}); codeOf(err) != scalarsdb.PartialRevision {
			t.Fatalf("%s: want partial_revision, got %v", a, err)
		}
	}
	exec(t, pool, `UPDATE scalars_db.revisions SET plan = substr(plan, 2) WHERE version = 2`)
	if res := mustRun(t, pool, apply(raw, nil)); res.Current != 2 {
		t.Fatalf("want at 2, got %+v", res)
	}
}

// v0.1.0's history has no plan column: reading it works, a run adds it (also
// with SkipScalars), and a partial revision it left resumes.
func TestHistoryFromV010(t *testing.T) {
	for _, skip := range []bool{false, true} {
		t.Run(fmt.Sprintf("skip=%v", skip), func(t *testing.T) {
			pool := testdb.New(t, url16)
			raw := people(t, "anon")
			mustRun(t, pool, apply(raw, intp(1)))
			insertPeople(t, pool, 6000)
			stopHalfWay(t, pool, raw)
			exec(t, pool, `ALTER TABLE scalars_db.revisions DROP COLUMN plan`)

			mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Plan, Bundle: raw})
			if n := count(t, pool, `SELECT count(*) FROM information_schema.columns WHERE table_schema = 'scalars_db' AND column_name = 'plan'`); n != 0 {
				t.Error("plan must not write")
			}
			job := apply(raw, nil)
			job.SkipScalars = skip
			if res := mustRun(t, pool, job); res.Current != 2 {
				t.Fatalf("want at 2, got %+v", res)
			}
		})
	}
}

//go:build integration

package scalarsdb_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

func drift(t *testing.T, pool *pgxpool.Pool, raw []byte) []string {
	t.Helper()
	res := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Drift, Bundle: raw})
	out := []string{}
	for _, d := range res.Differences {
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %s %s %s", d.State, d.Kind, d.Table, d.Name)))
	}
	return out
}

func noDrift(t *testing.T, pool *pgxpool.Pool, raw []byte) {
	t.Helper()
	res := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Drift, Bundle: raw})
	for _, d := range res.Differences {
		t.Errorf("drift in a database nobody touched, at version %d: %+v\nbundle:\n%s", res.Current, d, raw)
	}
}

// everything has a column of most kinds, in tables of schema or prefix mode.
func everything(t *testing.T, tables, idDefault string) []byte {
	return genesis(t, "p-drift", map[string]any{
		"up": []any{map[string]any{"kind": "add_domain", "name": "app", "contents": contentsOf(t)},
			map[string]any{"kind": "set_db", "target": map[string]any{"level": "project"}, "key": "tables", "to": tables},
			map[string]any{"kind": "set_db", "target": map[string]any{"level": "project"}, "key": "id_default", "to": idDefault}},
		"down": []any{map[string]any{"kind": "set_db", "target": map[string]any{"level": "project"}, "key": "id_default", "from": idDefault},
			map[string]any{"kind": "set_db", "target": map[string]any{"level": "project"}, "key": "tables", "from": tables},
			map[string]any{"kind": "remove_domain", "name": "app", "contents": contentsOf(t)}},
		"risk":     map[string]any{"up": []any{[]any{}, []any{}, []any{}}, "down": []any{[]any{}, []any{}, []any{"destructive"}}},
		"snapshot": map[string]any{"app": contentsOf(t), "$db": map[string]any{"tables": tables, "id_default": idDefault}},
	})
}

func contentsOf(t *testing.T) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(`{
		"place": {"$kind": "embedded", "street": "string", "zip": {"type": "string", "nullable": true}},
		"team": {"name": "string", "lead": {"type": "link", "to": "person", "one": true, "nullable": true}},
		"person": {
			"email": "email", "age": {"type": "int", "min": 0, "max": 150}, "nick": {"type": "string", "max_length": 20, "nullable": true},
			"role": {"type": "enum", "values": ["admin", "it's", "user"]},
			"home": "place", "work": {"type": "place", "$db": {"store": "columns"}},
			"tags": {"type": "array", "items": "string"},
			"codes": {"type": "array", "items": "string", "$db": {"store": "array"}},
			"team": {"type": "link", "to": "team", "$db": {"on_delete": "cascade"}},
			"boss": {"type": "link", "to": "person", "nullable": true, "$db": {"on_delete": "set_null"}},
			"teams": {"type": "link", "to": "team", "many": true}}}`), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestDriftNoneWhenUntouched(t *testing.T) {
	for _, c := range []struct{ url, tables, id string }{
		{url16, "prefix", "app"}, {url16, "schema", "app"}, {url18, "schema", "uuidv7"}, {url18, "prefix", "uuidv7"},
	} {
		t.Run(c.url+c.tables, func(t *testing.T) {
			t.Parallel()
			pool := testdb.New(t, c.url)
			raw := everything(t, c.tables, c.id)
			if got := drift(t, pool, raw); len(got) != 0 {
				t.Errorf("an empty database has nothing to compare, got %q", got)
			}
			mustRun(t, pool, apply(raw, nil))
			noDrift(t, pool, raw)
			// Things beside the models are not drift.
			exec(t, pool, `CREATE TABLE public.side (id int); CREATE TYPE public.mood AS ENUM ('ok')`)
			noDrift(t, pool, raw)
			if n := count(t, pool, `SELECT count(*) FROM pg_class WHERE relnamespace = pg_my_temp_schema()`); n != 0 {
				t.Errorf("%d temporary relations left", n)
			}
		})
	}
	t.Run("checkpoint", func(t *testing.T) {
		pool := testdb.New(t, url16)
		raw := sample(t, "shop-checkpoint-v2-v4")
		mustRun(t, pool, apply(raw, intp(2)))
		noDrift(t, pool, raw)
	})
}

func TestDriftFindsHandChanges(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		sql  string
		want []string
	}{
		"dropped column":         {`ALTER TABLE app.person DROP COLUMN nick`, []string{`missing column "app"."person" nick`}},
		"added column":           {`ALTER TABLE app.person ADD COLUMN extra int`, []string{`extra column "app"."person" extra`}},
		"renamed column":         {`ALTER TABLE app.person RENAME COLUMN email TO mail`, []string{`missing column "app"."person" email`, `extra column "app"."person" mail`}},
		"changed type":           {`ALTER TABLE app.person ALTER COLUMN email TYPE text`, []string{`changed column "app"."person" email`}},
		"dropped not null":       {`ALTER TABLE app.person ALTER COLUMN email DROP NOT NULL`, []string{`changed column "app"."person" email`}},
		"added default":          {`ALTER TABLE app.person ALTER COLUMN email SET DEFAULT 'a@b.co'`, []string{`changed column "app"."person" email`}},
		"added index":            {`CREATE INDEX hand ON app.person (email)`, []string{`extra index "app"."person" hand`}},
		"dropped index":          {`DROP INDEX app.person_boss_id_idx`, []string{`missing index "app"."person" person_boss_id_idx`}},
		"index of the same name": {`DROP INDEX app.person_boss_id_idx; CREATE INDEX person_boss_id_idx ON app.person (team_id)`, []string{`changed index "app"."person" person_boss_id_idx`}},
		"dropped check":          {`ALTER TABLE app.person DROP CONSTRAINT person_home_check`, []string{`missing constraint "app"."person" person_home_check`}},
		"changed foreign key":    {`ALTER TABLE app.person DROP CONSTRAINT person_team_id_fkey, ADD CONSTRAINT person_team_id_fkey FOREIGN KEY (team_id) REFERENCES app.team (id)`, []string{`changed constraint "app"."person" person_team_id_fkey`}},
		"dropped unique":         {`ALTER TABLE app.team DROP CONSTRAINT team_lead_id_key`, []string{`missing constraint "app"."team" team_lead_id_key`}},
		"added enum value":       {`ALTER TYPE app.person_role ADD VALUE 'guest'`, []string{`changed enum  "app"."person_role"`}},
		"dropped enum":           {`DROP TYPE app.person_role CASCADE`, []string{`missing enum  "app"."person_role"`}},
		"dropped table":          {`DROP TABLE app.person_teams`, []string{`missing table "app"."person_teams" "app"."person_teams"`}},
		"moved table":            {`ALTER TABLE app.person_teams SET SCHEMA public`, []string{`missing table "app"."person_teams" "app"."person_teams"`}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.New(t, url16)
			raw := everything(t, "schema", "app")
			mustRun(t, pool, apply(raw, nil))
			exec(t, pool, c.sql)
			if got := drift(t, pool, raw); !slices.Equal(got, c.want) {
				t.Errorf("want %q, got %q", c.want, got)
			}
		})
	}
}

func TestDriftRefusesPartial(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := sample(t, "shop-v0-v4")
	mustRun(t, pool, apply(raw, intp(2)))
	exec(t, pool, `UPDATE scalars_db.revisions SET partial = true WHERE version = 2`)
	if _, err := run(t, pool, scalarsdb.Job{Action: scalarsdb.Drift, Bundle: raw}); codeOf(err) != scalarsdb.PartialRevision {
		t.Errorf("want partial_revision, got %v", err)
	}
}

// Plans say what goes with its data and how many rows there are now, also
// for a table that a pending revision renames first.
func TestPlanCountsDrops(t *testing.T) {
	step := func(kind, name string) map[string]any {
		return map[string]any{"kind": kind, "domain": "app", "name": name, "definition": map[string]any{"x": "string", "y": "string"}, "index": 0}
	}
	rename := func(from, to string) map[string]any {
		return map[string]any{"kind": "rename_model", "domain": "app", "from": from, "to": to, "rewrites": []any{}}
	}
	field := map[string]any{"kind": "remove_field", "domain": "app", "model": "b", "name": "y", "definition": "string", "index": 1}
	add := map[string]any{"kind": "add_field", "domain": "app", "model": "b", "name": "y", "definition": "string", "index": 1}
	back := rename("b", "a")
	back["reversed"] = true
	full, short := map[string]any{"x": "string", "y": "string"}, map[string]any{"x": "string"}
	raw := genesis(t, "p-drops",
		map[string]any{
			"up":       []any{map[string]any{"kind": "add_domain", "name": "app", "contents": map[string]any{}}, step("add_model", "a")},
			"down":     []any{step("remove_model", "a"), map[string]any{"kind": "remove_domain", "name": "app", "contents": map[string]any{}}},
			"risk":     map[string]any{"up": []any{[]any{}, []any{}}, "down": []any{[]any{"destructive"}, []any{}}},
			"snapshot": map[string]any{"app": map[string]any{"a": full}}},
		map[string]any{
			"up": []any{rename("a", "b")}, "down": []any{back},
			"risk":     map[string]any{"up": []any{[]any{}}, "down": []any{[]any{}}},
			"snapshot": map[string]any{"app": map[string]any{"b": full}}},
		map[string]any{
			"up": []any{field}, "down": []any{add},
			"risk":     map[string]any{"up": []any{[]any{"destructive"}}, "down": []any{[]any{}}},
			"snapshot": map[string]any{"app": map[string]any{"b": short}}},
	)
	pool := testdb.New(t, url16)
	plan := func(j scalarsdb.Job, pool *pgxpool.Pool) [][]scalarsdb.Drop {
		j.Bundle = raw
		var out [][]scalarsdb.Drop
		for _, r := range mustRun(t, pool, j).Revisions {
			out = append(out, r.Drops)
		}
		return out
	}
	is := func(what string, got, want [][]scalarsdb.Drop) {
		t.Helper()
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: want %v, got %v", what, want, got)
		}
	}
	col := func(rows int64, est bool) []scalarsdb.Drop {
		return []scalarsdb.Drop{{Table: `"app_b"`, Column: `"y"`, Rows: rows, Estimated: est}}
	}
	up := scalarsdb.Job{Action: scalarsdb.Plan}
	is("offline", plan(up, nil), [][]scalarsdb.Drop{nil, nil, col(-1, false)})
	is("nothing applied", plan(up, pool), [][]scalarsdb.Drop{nil, nil, col(-1, false)})
	mustRun(t, pool, apply(raw, intp(1)))
	fill := `INSERT INTO app_a (id, x, y) SELECT ('0190a0f0-0000-7000-8000-' || lpad(to_hex(i), 12, '0'))::uuid, 'x', 'y' FROM generate_series(%d, %d) i`
	exec(t, pool, fmt.Sprintf(fill, 1, 7))
	is("before the rename", plan(up, pool), [][]scalarsdb.Drop{nil, col(7, false)})
	mustRun(t, pool, apply(raw, intp(2)))
	is("after the rename", plan(up, pool), [][]scalarsdb.Drop{col(7, false)})
	is("rollback", plan(scalarsdb.Job{Action: scalarsdb.PlanRollback, To: intp(0)}, pool),
		[][]scalarsdb.Drop{nil, {{Table: `"app_a"`, Rows: 7}}})

	exec(t, pool, strings.Replace(fmt.Sprintf(fill, 8, 30000), "app_a", "app_b", 1))
	exec(t, pool, `ANALYZE app_b`)
	got := plan(up, pool)
	if len(got) != 1 || len(got[0]) != 1 || !got[0][0].Estimated || got[0][0].Rows < 25000 || got[0][0].Rows > 35000 {
		t.Errorf("want an estimate near 30000, got %v", got)
	}
}

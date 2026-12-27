//go:build integration

package scalarsdb_test

import (
	"encoding/json"
	"fmt"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/testdb"
)

// Plans name the tables that a revision rewrites, by the name they have before
// it, with how many rows there are now; not one that a revision makes itself.
func TestPlanSaysRewrites(t *testing.T) {
	field := func(kind, model, name, def string) map[string]any {
		return map[string]any{"kind": kind, "domain": "app", "model": model, "name": name, "definition": def, "index": 1}
	}
	model := func(kind string) map[string]any {
		return map[string]any{"kind": kind, "domain": "app", "name": "a", "definition": map[string]any{"x": "string"}, "index": 0}
	}
	rename := func(from, to string) map[string]any {
		return map[string]any{"kind": "rename_model", "domain": "app", "from": from, "to": to, "rewrites": []any{}}
	}
	change := func(name, from, to string) map[string]any {
		of := func(typ string) any { return map[string]any{"type": typ, "nullable": true} }
		return map[string]any{"kind": "change_field", "domain": "app", "model": "b", "name": name, "from": of(from), "to": of(to)}
	}
	null := func(s map[string]any) map[string]any {
		s["definition"] = map[string]any{"type": s["definition"], "nullable": true}
		return s
	}
	back := rename("b", "a")
	back["reversed"] = true
	marks := func(n int, risk ...any) []any {
		out := []any{}
		for range n {
			out = append(out, append([]any{}, risk...))
		}
		return out
	}
	mail := map[string]any{"type": "email", "nullable": true}
	raw := genesis(t, "p-rewrites",
		map[string]any{
			"up":       []any{map[string]any{"kind": "add_domain", "name": "app", "contents": map[string]any{}}, model("add_model")},
			"down":     []any{model("remove_model"), map[string]any{"kind": "remove_domain", "name": "app", "contents": map[string]any{}}},
			"risk":     map[string]any{"up": marks(2), "down": marks(2, "destructive")},
			"snapshot": map[string]any{"app": map[string]any{"a": map[string]any{"x": "string"}}}},
		map[string]any{
			"up":   []any{rename("a", "b"), null(field("add_field", "b", "mail", "email")), null(field("add_field", "b", "note", "text"))},
			"down": []any{null(field("remove_field", "b", "note", "text")), null(field("remove_field", "b", "mail", "email")), back},
			"risk": map[string]any{"up": marks(3), "down": marks(3, "destructive")},
			"snapshot": map[string]any{"app": map[string]any{"b": map[string]any{
				"x": "string", "note": map[string]any{"type": "text", "nullable": true}, "mail": mail}}}},
		map[string]any{ // email to text keeps the values as they are; text to slug checks them
			"up":   []any{change("mail", "email", "text"), change("note", "text", "slug")},
			"down": []any{change("note", "slug", "text"), change("mail", "text", "email")},
			"risk": map[string]any{"up": marks(2, "destructive"), "down": marks(2, "destructive")},
			"snapshot": map[string]any{"app": map[string]any{"b": map[string]any{
				"x": "string", "note": map[string]any{"type": "slug", "nullable": true}, "mail": map[string]any{"type": "text", "nullable": true}}}}},
	)
	pool := testdb.New(t, url16)
	plan := func(j scalarsdb.Job, online bool) []string {
		t.Helper()
		j.Bundle = raw
		p := pool
		if !online {
			p = nil
		}
		var out []string
		for _, r := range mustRun(t, p, j).Revisions {
			b, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			var j struct{ Rewrites []scalarsdb.Rewrite }
			if err := json.Unmarshal(b, &j); err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(j.Rewrites) != fmt.Sprint(r.Rewrites) {
				t.Errorf("JSON has %v, the result %v", j.Rewrites, r.Rewrites)
			}
			out = append(out, fmt.Sprint(r.Rewrites))
		}
		return out
	}
	is := func(what string, got []string, want ...string) {
		t.Helper()
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: want %v, got %v", what, want, got)
		}
	}
	up := scalarsdb.Job{Action: scalarsdb.Plan}
	is("nothing there yet", plan(up, false), "[]", "[]", "[]")
	is("nothing applied", plan(up, true), "[]", "[]", "[]")
	mustRun(t, pool, apply(raw, intp(1)))
	exec(t, pool, `INSERT INTO app_a (id, x) SELECT ('0190a0f0-0000-7000-8000-' || lpad(to_hex(i), 12, '0'))::uuid, 'x' FROM generate_series(1, 7) i`)
	is("a table there is", plan(up, true), `[{"app_a" "mail" 7 false}]`, `[{"app_b" "note" 7 false}]`)

	// What the plan says is what Postgres does.
	var before, after uint32
	node := func(table string, to *uint32) {
		if err := pool.QueryRow(t.Context(), `SELECT pg_relation_filenode($1)`, table).Scan(to); err != nil {
			t.Fatal(err)
		}
	}
	node("app_a", &before)
	mustRun(t, pool, apply(raw, nil))
	node("app_b", &after)
	if before == after {
		t.Error("the table was not rewritten")
	}
	is("rollback", plan(scalarsdb.Job{Action: scalarsdb.PlanRollback, To: intp(0)}, true), `[{"app_b" "mail" 7 false}]`, "[]", "[]")
}

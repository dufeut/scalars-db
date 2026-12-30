//go:build integration

package scalarsdb_test

import (
	"context"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// refused runs job, which must stop with enum_value_removed and this message, and
// leave the database as it was. rows is SQL that reads all of its rows.
func refused(t *testing.T, pool *pgxpool.Pool, job scalarsdb.Job, rows, message string) {
	t.Helper()
	schema, data := shape(t, pool), one(t, pool, rows)
	_, err := run(t, pool, job)
	if codeOf(err) != scalarsdb.EnumValueRemoved || !strings.Contains(err.Error(), message) {
		t.Fatalf("want enum_value_removed with %q, got %v", message, err)
	}
	if shape(t, pool) != schema || one(t, pool, rows) != data {
		t.Error("something changed")
	}
}

// A status is added, and with it a move and a decision that gives it; then it goes
// again, by a rollback and by a version.
func TestStatusValueGoes(t *testing.T) {
	const oldS, newS = `["draft","submitted","approved","rejected"]`, `["draft","submitted","approved","rejected","returned"]`
	const oldD, newD = `["approved","rejected"]`, `["approved","rejected","returned"]`
	const oldM, newM = `{"draft":["submitted"],"submitted":["draft"],"rejected":["draft"]}`, `{"draft":["submitted"],"submitted":["draft"],"rejected":["draft"],"returned":["draft"]}`
	moves := func(from, to string) string {
		return `{"kind":"set_db","target":{"level":"field","domain":"d","model":"expense","field":"status"},"key":"moves","from":` + from + `,"to":` + to + `}`
	}
	values := func(model, field, from, to, db string) string {
		return `{"kind":"change_field","domain":"d","model":"` + model + `","name":"` + field + `","from":{"type":"enum","values":` + from + `,"$db":` + db + `},"to":{"type":"enum","values":` + to + `,"$db":` + db + `}}`
	}
	db := func(m string) string { return `{"default":"draft","set":"later","moves":` + m + `}` }
	add := steps(values("expense", "status", oldS, newS, db(oldM)), moves(oldM, newM), values("decision", "decision", oldD, newD, `{"set":"once"}`))
	drop := steps(values("decision", "decision", newD, oldD, `{"set":"once"}`), moves(newM, oldM), values("expense", "status", newS, oldS, db(oldM)))
	const models = `{"expense":{"title":"string","status":{"type":"enum","values":` + oldS + `,"$db":{"default":"draft","set":"later","moves":` + oldM + `}}},
		"decision":{"$db":{"add":{"expense.status":["submitted"]},"then":{"expense.status":"decision"}},
			"expense":{"type":"link","to":"expense","$db":{"set":"once","on_delete":"cascade"}},"decision":{"type":"enum","values":` + oldD + `,"$db":{"set":"once"}}}}`
	raw := inWorkspaces(models, [2]string{add, drop}, [2]string{drop, add})
	const rows = `SELECT (SELECT string_agg(e::text, '|' ORDER BY id) FROM d_expense e) || (SELECT coalesce(string_agg(e::text, '|' ORDER BY id), '') FROM d_decision e)`
	for name, job := range map[string]scalarsdb.Job{"a rollback": func() scalarsdb.Job { j := ownJob(raw, intp(1)); j.Action = scalarsdb.Rollback; return j }(), "a version": ownJob(raw, nil)} {
		t.Run(name, func(t *testing.T) {
			version := map[string]string{"a rollback": "2", "a version": "3"}[name]
			onBoth(t, func(t *testing.T, env string) {
				s := newStatusDB(t, env, raw, intp(2))
				s.owner(`INSERT INTO d_expense (workspace_id, id, title, status, created_by) VALUES ($ws, #10, 'one', 'submitted', 'own'), ($ws, #11, 'two', 'returned', 'own'), ($ws, #12, 'three', 'returned', 'own')`)
				s.owner(`INSERT INTO d_decision (workspace_id, id, expense_id, decision, created_by) VALUES ($ws, #20, #10, 'returned', 'boss')`)
				refused(t, s.pool, job, rows, "revision "+version+` takes "returned" out of decision in d:decision, but 1 row has it; change that row first; nothing of the revision was applied`)
				s.owner(`UPDATE d_decision SET decision = 'rejected'`)
				refused(t, s.pool, job, rows, "revision "+version+` takes "returned" out of status in d:expense, but 2 rows have it; change those rows first; nothing of the revision was applied`)
				s.owner(`UPDATE d_expense SET status = 'rejected'`)
				before := one(t, s.pool, rows)
				mustRun(t, s.pool, job)
				if got := one(t, s.pool, rows); got != before {
					t.Errorf("rows changed:\n%s\n%s", before, got)
				}
				noDrift(t, s.pool, raw)
				s.try("own", 1, `UPDATE d_expense SET status = 'draft' WHERE id = #10`)
				if _, err := s.pool.Exec(context.Background(), `UPDATE d_expense SET status = 'returned'`); err == nil {
					t.Error("the value is still taken")
				}
				if name == "a rollback" {
					mustRun(t, s.pool, ownJob(raw, intp(2))) // and back again
					noDrift(t, s.pool, raw)
					return
				}
				fresh, _ := at.New(t, env)
				mustRun(t, fresh, job)
				if res := attackStatus(t, fresh, raw, fewRoles, ""); len(res.Findings) > 0 || len(res.Warnings) > 0 {
					t.Errorf("%+v %v", res.Findings, res.Warnings)
				}
			})
		})
	}
}

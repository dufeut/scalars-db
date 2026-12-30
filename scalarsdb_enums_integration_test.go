//go:build integration

package scalarsdb_test

import (
	"context"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/jackc/pgx/v5"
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

func enumField(values, more string) string {
	return `{"type":"enum","values":[` + values + `]` + more + `}`
}

// Without access rules an enum is a type: two tables share it, and one has it
// twice, with a unique, an empty value and a time that follows it.
func TestEnumTypeValueGoes(t *testing.T) {
	const two, three, def = `"a","b"`, `"a","b","c"`, `,"$db":{"default":"a"}`
	models := func(values string) string {
		return `{"m":{"$db":{"unique":[["s","t"]]},"s":` + enumField(values, def) + `,"t":{"type":"m.s","nullable":true},"n":{"type":"int32","$db":{"default":0}},
			"at":{"type":"date_time","nullable":true,"$db":{"since":{"s":["b"]}}}},"o":{"$db":{"unique":["s"]},"s":"m.s"}}`
	}
	grow, shrink := change("s", enumField(two, def), enumField(three, def), ""), change("s", enumField(three, def), enumField(two, def), "")
	const rows = `SELECT coalesce((SELECT string_agg(m::text, '|' ORDER BY s::text) FROM d_m m), '') || coalesce((SELECT string_agg(o::text, '|' ORDER BY s::text) FROM d_o o), '')`
	type way struct {
		raw       []byte
		with, out scalarsdb.Job // to the version with "c", and to the one without
	}
	there, gone := upDown(models(two), steps(grow), steps(shrink)), upDown(models(three), steps(shrink), steps(grow))
	for name, c := range map[string]way{
		"a rollback":                  {there, apply(there, nil), rollback(there, 1)},
		"a version, and its rollback": {gone, rollback(gone, 1), apply(gone, nil)},
	} {
		t.Run(name, func(t *testing.T) {
			eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
				mustRun(t, pool, apply(c.raw, intp(1)))
				if name == "a rollback" {
					mustRun(t, pool, c.with)
				}
				app, err := pool.Acquire(t.Context()) // it remembers the types that it saw
				if err != nil {
					t.Fatal(err)
				}
				defer app.Release()
				write := func(sql string) {
					t.Helper()
					if _, err := app.Exec(t.Context(), sql, pgx.QueryExecModeSimpleProtocol); err != nil {
						t.Errorf("%s: %v", sql, err)
					}
				}
				write(`INSERT INTO d_m (id, s, t) VALUES (` + v7 + `, 'a', NULL), (` + v7 + `, 'c', 'c')`)
				write(`INSERT INTO d_o (id, s) VALUES (` + v7 + `, 'c'), (` + v7 + `, 'b')`)
				write(`UPDATE d_m SET s = 'b' WHERE s = 'a'`)
				write(`UPDATE d_m SET s = 'a' WHERE s = 'b'`)
				for range 2 {
					refused(t, pool, c.out, rows, `revision 2 takes "c" out of s in d:m, but 1 row has it; change that row first`)
					write(`UPDATE d_m SET s = 'b' WHERE s = 'c'`)
					refused(t, pool, c.out, rows, `takes "c" out of t in d:m, but 1 row has it`)
					write(`UPDATE d_m SET t = 'b' WHERE t = 'c'`)
					refused(t, pool, c.out, rows, `takes "c" out of s in d:o, but 1 row has it`)
					write(`UPDATE d_o SET s = 'a' WHERE s = 'c'`)
					before := one(t, pool, rows)
					mustRun(t, pool, c.out)
					noDrift(t, pool, c.raw)
					if got := one(t, pool, rows); got != before {
						t.Errorf("rows changed:\n%s\n%s", before, got)
					}
					if got := one(t, pool, `SELECT string_agg(enumlabel, ',' ORDER BY enumsortorder) || (SELECT count(*) FROM pg_type WHERE typname = 'scalars_old_enum') FROM pg_enum`); got != "a,b0" {
						t.Errorf("the type has %s", got)
					}
					write(`DELETE FROM d_m WHERE s = 'a'`)
					write(`INSERT INTO d_m (id) VALUES (` + v7 + `)`) // the default
					write(`UPDATE d_m SET n = n + 1`)
					if n := count(t, pool, `SELECT count(*) FROM d_m WHERE (s = 'b') = (at IS NOT NULL)`); n != count(t, pool, `SELECT count(*) FROM d_m`) {
						t.Error("the time doesn't follow the value")
					}
					if _, err := pool.Exec(t.Context(), `INSERT INTO d_o (id, s) VALUES (`+v7+`, 'a')`); err == nil {
						t.Error("not unique any more")
					}
					mustRun(t, pool, c.with)
					noDrift(t, pool, c.raw)
					write(`DELETE FROM d_m; DELETE FROM d_o`)
					write(`INSERT INTO d_m (id, s, t) VALUES (` + v7 + `, 'a', NULL), (` + v7 + `, 'c', 'c')`)
					write(`INSERT INTO d_o (id, s) VALUES (` + v7 + `, 'c'), (` + v7 + `, 'b')`)
				}
			})
		})
	}
}

// Out in one step and back in a later one, with a backfill between them: it never
// went. And a value that goes from a field, model and domain that are renamed.
func TestEnumTypeStepsTogether(t *testing.T) {
	const ab, a = `"a","b"`, `"a"`
	out, in := change("s", enumField(ab, ""), enumField(a, ""), ""), change("s", enumField(a, ""), enumField(ab, ""), "")
	nick := func(kind, more string) string { return field(kind, "nick", `"string"`, more) }
	raw := upDown(`{"m":{"s":`+enumField(ab, "")+`}}`, steps(out, nick("add", `,"backfill":"x"`), in), steps(out, nick("remove", ""), in))
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, intp(1)))
		exec(t, pool, `INSERT INTO d_m (id, s) VALUES (`+v7+`, 'b')`)
		mustRun(t, pool, apply(raw, nil))
		noDrift(t, pool, raw)
		mustRun(t, pool, rollback(raw, 1))
		noDrift(t, pool, raw)
		if n := count(t, pool, `SELECT count(*) FROM d_m WHERE s = 'b'`); n != 1 {
			t.Error("the row lost its value")
		}
	})
	ren := func(kind, on, from, to, more string) string {
		return `{"kind":"rename_` + kind + `",` + on + `"from":"` + from + `","to":"` + to + `","rewrites":[]` + more + `}`
	}
	const back = `,"reversed":true`
	inE := func(s string) string {
		return strings.NewReplacer(`"domain":"d"`, `"domain":"e"`, `"model":"m"`, `"model":"n"`, `"name":"s"`, `"name":"z"`).Replace(s)
	}
	renamed := upDown(`{"m":{"s":`+enumField(ab, `,"$db":{"default":"a"}`)+`}}`,
		steps(ren("field", `"domain":"d","model":"m",`, "s", "z", ""), ren("model", `"domain":"d",`, "m", "n", ""), ren("domain", "", "d", "e", ""), inE(change("s", enumField(ab, `,"$db":{"default":"a"}`), enumField(a, `,"$db":{"default":"a"}`), ""))),
		steps(inE(change("s", enumField(a, `,"$db":{"default":"a"}`), enumField(ab, `,"$db":{"default":"a"}`), "")), ren("domain", "", "e", "d", back), ren("model", `"domain":"d",`, "n", "m", back), ren("field", `"domain":"d","model":"m",`, "z", "s", back)))
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(renamed, intp(1)))
		exec(t, pool, `INSERT INTO d_m (id, s) VALUES (`+v7+`, 'b')`)
		refused(t, pool, apply(renamed, nil), `SELECT string_agg(m::text, '|') FROM d_m m`, `takes "b" out of z in e:n, but 1 row has it`)
		exec(t, pool, `UPDATE d_m SET s = 'a'`)
		mustRun(t, pool, apply(renamed, nil))
		noDrift(t, pool, renamed)
		gives(t, pool, "e_n", "z", "a")
		mustRun(t, pool, rollback(renamed, 1))
		noDrift(t, pool, renamed)
		exec(t, pool, `UPDATE d_m SET s = 'b'`)
	})
}

// A rollback uses the value in the transaction that brings it back.
func TestEnumDefaultComesBack(t *testing.T) {
	const ab, a = `"a","b"`, `"a"`
	def := func(v string) string { return `,"$db":{"default":"` + v + `"}` }
	raw := upDown(`{"m":{"s":`+enumField(ab, def("b"))+`}}`,
		steps(setDef("s", `"b"`, `"a"`), change("s", enumField(ab, def("a")), enumField(a, def("a")), "")),
		steps(change("s", enumField(a, def("a")), enumField(ab, def("a")), ""), setDef("s", `"a"`, `"b"`)))
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		for range 2 {
			mustRun(t, pool, apply(raw, nil))
			gives(t, pool, "d_m", "s", "a")
			noDrift(t, pool, raw)
			mustRun(t, pool, rollback(raw, 1))
			gives(t, pool, "d_m", "s", "b")
			noDrift(t, pool, raw)
			exec(t, pool, `DELETE FROM d_m WHERE s = 'b'`)
		}
	})
}

// The app gives a row the value after the count: the run stops, and goes on once
// the row is changed.
func TestEnumValueWhileRunning(t *testing.T) {
	const ab, a = `"a","b"`, `"a"`
	raw := upDown(`{"m":{"s":`+enumField(ab, "")+`}}`, steps(field("add", "nick", `"string"`, `,"backfill":"x"`), change("s", enumField(ab, ""), enumField(a, ""), "")),
		steps(change("s", enumField(a, ""), enumField(ab, ""), ""), field("remove", "nick", `"string"`, "")))
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, intp(1)))
		exec(t, pool, `INSERT INTO d_m (id, s) VALUES (`+v7+`, 'a')`)
		job, wrote := apply(raw, nil), false
		job.OnEvent = func(e scalarsdb.Event) {
			if e.Kind == scalarsdb.BackfillProgress && !wrote {
				wrote = true
				exec(t, pool, `INSERT INTO d_m (id, s, nick) VALUES (`+v7+`, 'b', 'y')`)
			}
		}
		if _, err := run(t, pool, job); codeOf(err) != scalarsdb.EnumValueRemoved || !strings.Contains(err.Error(), "while it ran") {
			t.Fatalf("got %v", err)
		}
		exec(t, pool, `UPDATE d_m SET s = 'a'`)
		mustRun(t, pool, apply(raw, nil))
		noDrift(t, pool, raw)
	})
}

// What the author made on the column stops the rebuild, and nothing of it stays.
func TestEnumTypeInUse(t *testing.T) {
	const ab, a = `"a","b"`, `"a"`
	raw := upDown(`{"m":{"s":`+enumField(ab, "")+`}}`, steps(change("s", enumField(ab, ""), enumField(a, ""), "")), steps(change("s", enumField(a, ""), enumField(ab, ""), "")))
	for name, c := range map[string][2]string{
		"a view":            {`CREATE VIEW own AS SELECT s FROM d_m`, `DROP VIEW own`},
		"a trigger":         {`CREATE FUNCTION own() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END'; CREATE TRIGGER own BEFORE UPDATE OF s ON d_m FOR EACH ROW EXECUTE FUNCTION own()`, `DROP TRIGGER own ON d_m`},
		"a table of theirs": {`CREATE TABLE own (s d_m_s)`, `DROP TABLE own`},
	} {
		t.Run(name, func(t *testing.T) {
			eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
				mustRun(t, pool, apply(raw, intp(1)))
				exec(t, pool, c[0])
				before := shape(t, pool)
				if _, err := run(t, pool, apply(raw, nil)); codeOf(err) != scalarsdb.SQLFailed {
					t.Fatalf("got %v", err)
				}
				if shape(t, pool) != before {
					t.Error("something stayed")
				}
				exec(t, pool, c[1])
				mustRun(t, pool, apply(raw, nil))
			})
		})
	}
}

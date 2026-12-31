//go:build integration

package scalarsdb_test

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/dufeut/scalars-db/internal/testdb"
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
		if _, err := run(t, pool, job); codeOf(err) != scalarsdb.EnumValueRemoved || !strings.Contains(err.Error(), "a row has a value") {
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

// Found by the review. A rollback over two versions, whose first backfill makes the
// connection remember the function of a since, with the type that then goes.
func TestEnumTypeAndSinceInOneRollback(t *testing.T) {
	const abz, az, null = `"a","b","z"`, `"a","z"`, `{"type":"string","nullable":true}`
	out := change("s", enumField(abz, ""), enumField(az, ""), "")
	in := change("s", enumField(az, ""), enumField(abz, ""), "")
	loose := func(f string) string { return change(f, `"string"`, null, "") }
	tight := func(f string) string { return change(f, null, `"string"`, `,"backfill":"x"`) }
	models := `{"m":{"s":` + enumField(abz, "") + `,"at":{"type":"date_time","nullable":true,"$db":{"since":{"s":["z"]}}},"p":"string","q":"string"}}`
	raw := bundletest.Make("def", [2]string{steps(addD(models)), steps(dropD(models))}, [2]string{steps(loose("p"), out), steps(in, tight("p"))}, [2]string{steps(loose("q")), steps(tight("q"))})
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, nil))
		exec(t, pool, `INSERT INTO d_m (id, s) VALUES (`+v7+`, 'z')`)
		mustRun(t, pool, rollback(raw, 1))
		noDrift(t, pool, raw)
		if n := count(t, pool, `SELECT count(*) FROM d_m WHERE p = 'x' AND q = 'x' AND at IS NOT NULL`); n != 1 {
			t.Error("the row isn't as it should be")
		}
	})
}

// Found by the review. A backfill gives a value that a later step takes out: that is
// refused before anything runs, also where the revision adds the field.
func TestEnumBackfillThatGoes(t *testing.T) {
	const ab, a = `"a","b"`, `"a"`
	const nullable = `,"nullable":true`
	other := `{"m":{"o":"string"}}`
	fill := field("add", "s", enumField(ab, ""), `,"backfill":"b"`)
	for name, c := range map[string]struct{ models, up, down string }{
		"a new field": {other, steps(fill, change("s", enumField(ab, ""), enumField(a, ""), "")), steps(field("remove", "s", enumField(a, ""), ""))},
		"one that had no value": {`{"m":{"o":"string","s":` + enumField(a, nullable) + `}}`,
			steps(change("s", enumField(a, nullable), enumField(ab, ""), `,"backfill":"b"`), change("s", enumField(ab, ""), enumField(a, ""), "")),
			steps(change("s", enumField(a, ""), enumField(a, nullable), ""))},
	} {
		for form, raw := range map[string][]byte{"a type": upDown(c.models, c.up, c.down), "text": inWorkspaces(c.models, [2]string{c.up, c.down})} {
			t.Run(name+", "+form, func(t *testing.T) {
				onBoth(t, func(t *testing.T, env string) {
					s, job := statusDB{}, ownJob(raw, nil)
					if form == "text" {
						s = newStatusDB(t, env, raw, intp(1))
						s.owner(`INSERT INTO d_m (workspace_id, id, o, created_by) VALUES ($ws, #10, 'x', 'own')`)
					} else {
						s.pool, job = testdb.New(t, env), apply(raw, nil)
						mustRun(t, s.pool, apply(raw, intp(1)))
						exec(t, s.pool, `INSERT INTO d_m (id, o) VALUES (`+v7+`, 'x')`)
					}
					refused(t, s.pool, job, `SELECT string_agg(m::text, '|') FROM d_m m`, `revision 2 would leave 1 row with a value that s in d:m no longer has: its own backfill gives "b"; change the backfill`)
					exec(t, s.pool, `DELETE FROM d_m`)
					mustRun(t, s.pool, job)
					noDrift(t, s.pool, raw)
				})
			})
		}
	}
}

// Found by the review. A type that a revision makes has all the values it gets there:
// Postgres 16 lets nothing use one added later in the same transaction, and a row may
// have it already.
func TestEnumTypeMadeAndGrown(t *testing.T) {
	const ab, a = `"a","b"`, `"a"`
	def := func(v string) string { return `,"$db":{"default":"` + v + `"}` }
	raw := upDown(`{"m":{"s":`+enumField(ab, def("b"))+`}}`,
		steps(setDef("s", `"b"`, `"a"`), change("s", enumField(ab, def("a")), enumField(a, def("a")), ""), change("s", enumField(a, def("a")), `{"type":"string"`+def("a")+`}`, "")),
		steps(change("s", `{"type":"string"`+def("a")+`}`, enumField(a, def("a")), ""), change("s", enumField(a, def("a")), enumField(ab, def("a")), ""), setDef("s", `"a"`, `"b"`)))
	own := func(v string) string { return `{"type":"m.s","values":[` + v + `]}` }
	copied := upDown(`{"m":{"s":`+enumField(`"a","b","c"`, "")+`,"t":"m.s"}}`,
		steps(field("add", "nick", `"string"`, `,"backfill":"x"`), change("t", `"m.s"`, own(a), ""), change("t", own(a), own(ab), "")),
		steps(change("t", own(ab), `"m.s"`, ""), field("remove", "nick", `"string"`, "")))
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(raw, nil))
		gives(t, pool, "d_m", "s", "a")
		mustRun(t, pool, rollback(raw, 1))
		gives(t, pool, "d_m", "s", "b")
		noDrift(t, pool, raw)
	})
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		mustRun(t, pool, apply(copied, intp(1)))
		exec(t, pool, `INSERT INTO d_m (id, s, t) VALUES (`+v7+`, 'c', 'b')`)
		mustRun(t, pool, apply(copied, nil))
		noDrift(t, pool, copied)
		mustRun(t, pool, rollback(copied, 1))
		noDrift(t, pool, copied)
	})
}

// Random ways of a field, and a copy of it, through enums and texts, up and down: a
// revision is refused only when a row has a value that isn't there at its end, then
// changes nothing, and else keeps every value.
func TestEnumWays(t *testing.T) {
	const words = "abcd"
	for seed := range int64(24) {
		r := rand.New(rand.NewSource(seed))
		list := func() string { // one to four of the words, in any order
			var out []string
			for _, i := range r.Perm(len(words))[:1+r.Intn(len(words))] {
				out = append(out, `"`+words[i:i+1]+`"`)
			}
			return strings.Join(out, ",")
		}
		first := list()
		defs := []string{enumField(first, "")}
		var up, down []string
		for n := 1 + r.Intn(4); len(up) < n; {
			next := enumField(list(), "")
			if len(up) == n-1 && r.Intn(4) == 0 { // last: see "Known" in the handoff
				next = `"string"`
			}
			if last := defs[len(defs)-1]; next != last {
				up, down = append(up, change("s", last, next, "")), append([]string{change("s", next, last, "")}, down...)
				defs = append(defs, next)
			}
		}
		raw := upDown(`{"m":{"s":`+defs[0]+`,"n":"int32"},"o":{"t":"m.s","n":"int32"}}`, steps(up...), steps(down...))
		has := strings.Split(strings.ReplaceAll(first, `"`, ""), ",")
		s, c, end := has[r.Intn(len(has))], has[r.Intn(len(has))], defs[len(defs)-1]
		fits := func(v string) bool { return end == `"string"` || strings.Contains(end, `"`+v+`"`) }
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
				const rows = `SELECT (SELECT s::text || n FROM d_m) || (SELECT t::text || n FROM d_o)`
				mustRun(t, pool, apply(raw, intp(1)))
				exec(t, pool, `INSERT INTO d_m (id, s, n) VALUES (`+v7+`, '`+s+`', 1)`)
				exec(t, pool, `INSERT INTO d_o (id, t, n) VALUES (`+v7+`, '`+c+`', 2)`)
				want := s + "1" + c + "2"
				if !fits(s) || !fits(c) {
					refused(t, pool, apply(raw, nil), rows, "but 1 row has ")
					if ok := strings.IndexFunc(first, func(r rune) bool { return strings.ContainsRune(words, r) && fits(string(r)) }); ok >= 0 {
						v := first[ok : ok+1]
						exec(t, pool, `UPDATE d_m SET s = '`+v+`'`)
						exec(t, pool, `UPDATE d_o SET t = '`+v+`'`)
						want = v + "1" + v + "2"
					} else {
						return
					}
				}
				for range 2 {
					mustRun(t, pool, apply(raw, nil))
					noDrift(t, pool, raw)
					if got := one(t, pool, rows); got != want {
						t.Fatalf("up: %s, want %s", got, want)
					}
					mustRun(t, pool, rollback(raw, 1))
					noDrift(t, pool, raw)
					if got := one(t, pool, rows); got != want {
						t.Fatalf("down: %s, want %s", got, want)
					}
				}
			})
		})
	}
}

// A connection that a program keeps open remembers its statements, and with them
// the type of a value. A type that was made again since isn't the one they know.
func TestEnumTypeOnAKeptConnection(t *testing.T) {
	two := func(add, remove string) []byte { return upDown(`{"m":{"o":"string"}}`, steps(add), steps(remove)) }
	again := func(add, remove string) []byte {
		in, out := steps(add), steps(remove)
		return bundletest.Make("def", [2]string{steps(addD(`{"m":{"o":"string"}}`)), steps(dropD(`{"m":{"o":"string"}}`))}, [2]string{in, out}, [2]string{out, in}, [2]string{in, out})
	}
	s, def := enumField(`"a","b"`, ""), enumField(`"a","b"`, `,"$db":{"default":"a"}`)
	for name, c := range map[string]struct {
		raw  []byte
		runs int
	}{
		"filled in, in runs":    {two(field("add", "s", s, `,"backfill":"a"`), field("remove", "s", s, "")), 3},
		"filled in, in one run": {again(field("add", "s", s, `,"backfill":"a"`), field("remove", "s", s, `,"backfill":"a"`)), 1},
		"with a default":        {two(field("add", "s", def, `,"backfill":"a"`), field("remove", "s", def, "")), 3},
		"a default, in one run": {again(field("add", "s", def, `,"backfill":"a"`), field("remove", "s", def, `,"backfill":"a"`)), 1},
	} {
		t.Run(name, func(t *testing.T) {
			eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
				cfg := pool.Config()
				cfg.MaxConns = 1
				kept, err := pgxpool.NewWithConfig(context.Background(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer kept.Close()
				mustRun(t, pool, apply(c.raw, intp(1)))
				exec(t, pool, `INSERT INTO d_m (id, o) VALUES (`+v7+`, 'x')`)
				for i := range c.runs {
					if i > 0 {
						mustRun(t, kept, rollback(c.raw, 1))
					}
					mustRun(t, kept, confirmed(c.raw, nil))
				}
				if n := count(t, pool, `SELECT count(*) FROM d_m WHERE s = 'a'`); n != 1 {
					t.Errorf("%d rows were filled in", n)
				}
				noDrift(t, pool, c.raw)
			})
		})
	}
}

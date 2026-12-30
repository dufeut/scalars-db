//go:build integration

package scalarsdb_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A problem needs a comment, a lost deal its reason and no other has one, and
// months of notice go with an end date.
const dependsModels = `{"answer":{"result":{"type":"enum","values":["ok","problem","na"],"nullable":true},
		"comment":{"type":"text","nullable":true,"blank":false,"$db":{"required_when":{"result":["problem"]}}}},
	"deal":{"status":{"type":"enum","values":["open","won","lost"]},
		"lost_reason":{"type":"text","nullable":true,"$db":{"required_when":{"status":["lost"]},"only_when":{"status":["lost"]}}}},
	"contract":{"ends_on":{"type":"date","nullable":true,"$db":{"required_when":{"renews_months":"given"}}},
		"renews_months":{"type":"int32","nullable":true,"$db":{"only_when":{"ends_on":"given"}}},
		"signed":{"type":"boolean","nullable":true},"signed_by":{"type":"string","nullable":true,"$db":{"required_when":{"signed":[true]}}}}}`

// onDepends runs f on version 1 with and without access. do runs SQL as a
// member, or as the app's own login without access; "WS" is their workspace.
func onDepends(t *testing.T, models string, more [][2]string, f func(t *testing.T, pool *pgxpool.Pool, raw []byte, do func(sql string) error)) {
	for name, access := range map[string]bool{"with access": true, "without access": false} {
		t.Run(name, func(t *testing.T) {
			onBoth(t, func(t *testing.T, env string) {
				all := []aStep{projectStep("id_default", "app")}
				if access {
					all = []aStep{projectStep("access", "workspace"), projectStep("id_default", "app")}
				}
				raw := bundletest.Make("depends", append([][2]string{revision(append(all, aStep{addD(models), dropD(models)})...)}, more...)...)
				pool, _ := at.New(t, env)
				mustRun(t, pool, ownJob(raw, intp(1)))
				if !access {
					f(t, pool, raw, func(sql string) error { _, err := pool.Exec(t.Context(), sql); return err })
					return
				}
				if _, err := scalarsdb.ApplyRoles(t.Context(), rolesOf(`{"team":{"*":"full"}}`), false, pool); err != nil {
					t.Fatal(err)
				}
				ws, err := at.By("boss", "").One(pool, `SELECT workspace_id FROM scalars_access.create_org('A')`)
				if err != nil {
					t.Fatal(err)
				}
				f(t, pool, raw, func(sql string) error { _, err := at.By("boss", ws).Exec(pool, sql); return err })
			})
		})
	}
}

// refusedBy is the constraint that stopped err, or how it failed otherwise.
func refusedBy(err error) string {
	var pg *pgconn.PgError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &pg) && pg.Code == "23514":
		return pg.ConstraintName
	}
	return err.Error()
}

func TestDepends(t *testing.T) {
	onDepends(t, dependsModels, nil, func(t *testing.T, pool *pgxpool.Pool, raw []byte, do func(string) error) {
		noDrift(t, pool, raw)
		const (
			comment, reason, ends, months, by = "d_answer_comment_depends", "d_deal_lost_reason_depends", "d_contract_ends_on_depends", "d_contract_renews_months_depends", "d_contract_signed_by_depends"
			id                                = `'01890a5d-ac96-774b-bcce-00000000000%d'`
		)
		for _, c := range []struct{ sql, want string }{
			{`INSERT INTO d_answer (id, result) VALUES (` + id + `, 'problem')`, comment},
			{`INSERT INTO d_answer (id, result, comment) VALUES (` + id + `, 'problem', '  ')`, "d_answer_comment_check"},
			{`INSERT INTO d_answer (id) VALUES (` + id + `)`, ""},
			{`UPDATE d_answer SET result = 'problem' WHERE id = ` + id, comment},
			{`UPDATE d_answer SET result = 'problem', comment = 'broken' WHERE id = ` + id, ""},
			{`UPDATE d_answer SET comment = NULL WHERE id = ` + id, comment},
			{`UPDATE d_answer SET result = 'ok' WHERE id = ` + id, ""},
			{`UPDATE d_answer SET comment = NULL WHERE id = ` + id, ""},
			// An upsert must fit as a new row first, as with a required field.
			{`INSERT INTO d_answer (id, result, comment) VALUES (` + id + `, 'problem', 'x') ON CONFLICT ON CONSTRAINT d_answer_pkey DO UPDATE SET result = excluded.result, comment = excluded.comment`, ""},
			{`INSERT INTO d_answer (id, result) VALUES (` + id + `, 'problem') ON CONFLICT ON CONSTRAINT d_answer_pkey DO UPDATE SET result = excluded.result`, comment},
			{`INSERT INTO d_answer (id, result) VALUES (` + id + `, 'ok') ON CONFLICT ON CONSTRAINT d_answer_pkey DO UPDATE SET result = excluded.result`, ""},

			{`INSERT INTO d_deal (id, status, lost_reason) VALUES (` + id + `, 'open', 'price')`, reason},
			{`INSERT INTO d_deal (id, status) VALUES (` + id + `, 'open')`, ""},
			{`UPDATE d_deal SET status = 'lost' WHERE id = ` + id, reason},
			{`UPDATE d_deal SET lost_reason = 'price' WHERE id = ` + id, reason},
			{`UPDATE d_deal SET status = 'lost', lost_reason = 'price' WHERE id = ` + id, ""},
			{`UPDATE d_deal SET status = 'open' WHERE id = ` + id, reason},
			{`UPDATE d_deal SET status = 'open', lost_reason = NULL WHERE id = ` + id, ""},

			{`INSERT INTO d_contract (id, renews_months) VALUES (` + id + `, 3)`, "either"},
			{`INSERT INTO d_contract (id, ends_on, renews_months) VALUES (` + id + `, '2030-01-01', 3)`, ""},
			{`UPDATE d_contract SET ends_on = NULL WHERE id = ` + id, "either"},
			{`UPDATE d_contract SET renews_months = NULL WHERE id = ` + id, ""},
			{`UPDATE d_contract SET renews_months = 3, ends_on = '2031-01-01' WHERE id = ` + id, ""},
			{`UPDATE d_contract SET signed = false WHERE id = ` + id, ""},
			{`UPDATE d_contract SET signed = true WHERE id = ` + id, by},
			{`UPDATE d_contract SET signed = true, signed_by = 'x' WHERE id = ` + id, ""},
		} {
			sql := strings.ReplaceAll(c.sql, "%d", "1")
			got := refusedBy(do(sql))
			if c.want == "either" && (got == ends || got == months) {
				continue
			}
			if got != c.want {
				t.Errorf("%s: got %q, want %q", sql, got, c.want)
			}
		}
		// The owner's login is bound too.
		if _, err := pool.Exec(t.Context(), `UPDATE d_deal SET status = 'lost'`); refusedBy(err) != reason {
			t.Errorf("the owner: %v", err)
		}
		exec(t, pool, `ALTER TABLE d_answer DROP CONSTRAINT `+comment)
		exec(t, pool, `ALTER TABLE d_deal DROP CONSTRAINT `+reason+`, ADD CONSTRAINT `+reason+` CHECK (status <> 'lost' OR lost_reason IS NOT NULL)`)
		got := drift(t, pool, raw)
		if len(got) != 2 || !strings.Contains(got[0]+got[1], comment) || !strings.Contains(got[0]+got[1], reason) {
			t.Errorf("drift: %q", got)
		}
	})
}

const (
	aDate   = `{"type":"date","nullable":true}`
	aNumber = `{"type":"int32","nullable":true}`
	aText   = `{"type":"text","nullable":true}`
	aNote   = `{"type":"text","nullable":true,"$db":{"required_when":{"s":["bad"]},"only_when":{"s":["bad","new"],"on":"given"}}}`
	aState  = `{"type":"enum","values":["ok","bad"]}`
	aMore   = `{"type":"enum","values":["ok","bad","new"]}`
	theBad  = `{"s":["bad"]}`
)

func puts(kind, model, name, def, backfill string) aStep {
	step := func(kind, more string) string {
		return `{"kind":"` + kind + `_field","domain":"d","model":"` + model + `","name":"` + name + `","definition":` + def + `,"index":0` + more + `}`
	}
	if backfill != "" {
		backfill = `,"backfill":` + backfill
	}
	if kind == "remove" {
		return aStep{step("remove", ""), step("add", backfill)}
	}
	return aStep{step("add", backfill), step("remove", "")}
}

func names(m, from, to string) aStep {
	return renames("field", `"domain":"d","model":"`+m+`",`, from, to)
}

func TestDependsRevisions(t *testing.T) {
	const plain = `{"m":{"s":` + aState + `,"on":` + aDate + `,"f":` + aText + `}}`
	req := func(from, to string) aStep { return sets("m", "f", "required_when", from, to) }
	only := func(from, to string) aStep { return sets("m", "f", "only_when", from, to) }
	more := [][2]string{
		revision(req("", theBad)),
		revision(only("", `{"s":["bad"],"on":"given"}`), fills("d", "m", "one")),
		revision(only(`{"s":["bad"],"on":"given"}`, theBad)),
		revision(names("m", "f", "why")),
		revision(names("m", "s", "state")),
		revision(names("m", "why", "tmp"), names("m", "on", "why"), names("m", "tmp", "on")), // two swap names
		revision(renames("model", `"domain":"d",`, "m", "n"), fills("d", "n", "two")),
		// a value and a rule that uses it, in one version
		revision(changes("n", "state", aState, aMore), sets("n", "on", "required_when", `{"state":["bad"]}`, `{"state":["bad","new"]}`), sets("n", "on", "only_when", `{"state":["bad"]}`, `{"state":["bad","new"]}`)),
		// the field and the one it depends on, each filled in
		revision(puts("add", "n", "level", `{"type":"int32"}`, `4`), puts("add", "n", "kind", `{"type":"enum","values":["a","b"]}`, `"b"`),
			puts("add", "n", "note", `"text"`, `"filled"`), changes("n", "note", `"text"`, aText), sets("n", "note", "required_when", "", `{"kind":["b"]}`)),
		revision(sets("n", "note", "required_when", `{"kind":["b"]}`, ""), puts("remove", "n", "kind", `{"type":"enum","values":["a","b"]}`, `"b"`)),
		revision(sets("n", "on", "only_when", `{"state":["bad","new"]}`, ""), sets("n", "on", "required_when", `{"state":["bad","new"]}`, "")),
	}
	onDepends(t, plain, more, func(t *testing.T, pool *pgxpool.Pool, raw []byte, do func(string) error) {
		for i, v := range []string{`'ok', NULL, NULL`, `'bad', 'why', '2030-01-01'`} {
			if err := do(fmt.Sprintf(`INSERT INTO d_m (id, s, f, "on") VALUES ('01890a5d-ac96-774b-bcce-00000000000%d', %s)`, i, v)); err != nil {
				t.Fatal(err)
			}
		}
		checks := func() int {
			return count(t, pool, `SELECT count(*) FROM pg_constraint WHERE conname LIKE '%\_depends'`)
		}
		want := []int{0, 1, 1, 1, 1, 1, 1, 1, 1, 2, 1, 0}
		for v := 2; v <= len(more)+1; v++ {
			mustRun(t, pool, ownJob(raw, intp(v)))
			noDrift(t, pool, raw)
			if n := checks(); n != want[v-1] {
				t.Errorf("version %d: %d checks", v, n)
			}
		}
		for v := len(more); v >= 1; v-- {
			job := ownJob(raw, intp(v))
			job.Action = scalarsdb.Rollback
			if v == 9 { // kind comes back as "b", and the note is there
				exec(t, pool, `UPDATE d_n SET note = 'again'`)
			}
			pool.Reset() // kind's type is another one: a connection that knew the first can't fill it
			mustRun(t, pool, job)
			noDrift(t, pool, raw)
			if n := checks(); n != want[v-1] {
				t.Errorf("back at version %d: %d checks", v, n)
			}
		}
		if n := count(t, pool, `SELECT count(*) FROM d_m WHERE (s, f) IN (('ok', NULL), ('bad', 'why')) OR s = 'ok' AND f IS NULL`); n != 2 {
			t.Errorf("%d rows are as before", n)
		}
	})
}

// Rows that don't fit stop a revision before it begins, both ways.
func TestDependsRowsThatDontFit(t *testing.T) {
	const m = `{"m":{"s":` + aState + `,"on":` + aDate + `,"f":` + aText + `}}`
	more := [][2]string{
		revision(names("m", "s", "state"), sets("m", "f", "required_when", "", `{"state":["bad"]}`), fills("d", "m", "one")),
		revision(sets("m", "f", "required_when", `{"state":["bad"]}`, `{"state":["ok"]}`)),
	}
	onDepends(t, m, more, func(t *testing.T, pool *pgxpool.Pool, raw []byte, do func(string) error) {
		for i := range 3 {
			if err := do(fmt.Sprintf(`INSERT INTO d_m (id, s) VALUES ('01890a5d-ac96-774b-bcce-00000000000%d', '%s')`, i, []string{"bad", "bad", "ok"}[i])); err != nil {
				t.Fatal(err)
			}
		}
		wantRefusedIn(t, "d_m", pool, ownJob(raw, intp(2)), scalarsdb.OutsideLimits, "revision 2 makes f in d:m depend on other fields, but 2 rows don't fit; change those rows first; nothing of the revision was applied")
		exec(t, pool, `UPDATE d_m SET f = 'zebra' WHERE id::text LIKE '%0'`)
		wantRefusedIn(t, "d_m", pool, ownJob(raw, intp(2)), scalarsdb.OutsideLimits, "but 1 row doesn't fit; change that row first", "zebra")
		exec(t, pool, `UPDATE d_m SET f = 'zebra'`)
		mustRun(t, pool, ownJob(raw, nil))
		exec(t, pool, `UPDATE d_m SET f = NULL WHERE state = 'bad'`)
		back := ownJob(raw, intp(2))
		back.Action = scalarsdb.Rollback
		wantRefusedIn(t, "d_m", pool, back, scalarsdb.OutsideLimits, "revision 3 makes f in d:m depend on other fields, but 2 rows don't fit")
		noDrift(t, pool, raw)
	})
}

// A new field is empty in every row that is there, so those can't be changed first.
func TestDependsNewField(t *testing.T) {
	const m = `{"m":{"s":` + aState + `}}`
	onDepends(t, m, [][2]string{revision(puts("add", "m", "f", `{"type":"text","nullable":true,"$db":{"required_when":`+theBad+`}}`, ""))}, func(t *testing.T, pool *pgxpool.Pool, raw []byte, do func(string) error) {
		if err := do(`INSERT INTO d_m (id, s) VALUES ('01890a5d-ac96-774b-bcce-000000000001', 'bad')`); err != nil {
			t.Fatal(err)
		}
		wantRefusedIn(t, "d_m", pool, ownJob(raw, nil), scalarsdb.OutsideLimits, "revision 2 adds f to d:m, which 1 row needs already; add it without required_when in a version before, and fill it in; nothing of the revision was applied")
	})
}

// Access comes and goes, and the rule stays.
func TestDependsAccessChanges(t *testing.T) {
	raw := bundletest.Make("depends", revision(aStep{addD(dependsModels), dropD(dependsModels)}, projectStep("id_default", "app")), revision(projectStep("access", "workspace")))
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		for _, v := range []int{1, 2, 1} {
			job := ownJob(raw, intp(v))
			if v == 1 && len(rowsOrNone(t, pool)) > 1 {
				job.Action = scalarsdb.Rollback
			}
			mustRun(t, pool, job)
			noDrift(t, pool, raw)
			if n := count(t, pool, `SELECT count(*) FROM pg_constraint WHERE conname LIKE '%\_depends'`); n != 5 {
				t.Errorf("version %d: %d checks", v, n)
			}
		}
	})
}

func rowsOrNone(t *testing.T, pool *pgxpool.Pool) []int {
	if position(t, pool) == "" {
		return nil
	}
	return versions(rows(t, pool))
}

func TestStoppedDepends(t *testing.T) {
	const m = `{"m":{"s":` + aState + `,"on":` + aDate + `,"f":{"type":"text","nullable":true,"$db":{"required_when":` + theBad + `}}}}`
	raw := bundletest.Make("depends", revision(aStep{addD(m), dropD(m)}, projectStep("id_default", "app")),
		revision(fills("d", "m", "one"), sets("m", "f", "required_when", theBad, `{"s":["bad","ok"]}`), names("m", "f", "why"), fills("d", "m", "two"), sets("m", "on", "only_when", "", `{"s":["ok"]}`)))
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		mustRun(t, pool, ownJob(raw, intp(1)))
		exec(t, pool, `INSERT INTO d_m (id, s, f) VALUES ('01890a5d-ac96-774b-bcce-000000000001', 'ok', 'x'), ('01890a5d-ac96-774b-bcce-000000000002', 'bad', 'y')`)
		trace := &stopper{}
		cfg := pool.Config().Copy()
		cfg.ConnConfig.Tracer, cfg.MaxConns = trace, 1
		traced, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer traced.Close()
		state, moved, stops, stopped := position(t, pool), 0, 0, false
		for n := 1; ; n++ {
			ctx, cancel := context.WithCancel(t.Context())
			trace.left, trace.stop = n, cancel
			_, err := scalarsdb.Run(ctx, ownJob(raw, nil), traced)
			trace.stop = nil
			cancel()
			if err == nil {
				break
			}
			var e *scalarsdb.Error
			if errors.As(err, &e) && e.Code == scalarsdb.OutsideLimits {
				if !strings.Contains(e.Error(), "a row got values while it ran that don't fit together; change it and run again") {
					t.Errorf("the message: %v", e)
				}
				stopped = true
				exec(t, pool, `UPDATE d_m SET "on" = NULL`)
			} else if !errors.Is(err, context.Canceled) {
				t.Fatalf("stopped after %d statements: %v", n, err)
			}
			if stops++; stops > 2000 {
				t.Fatal("it never ends")
			}
			if now := position(t, pool); now != state {
				state, n = now, 0
				if moved++; moved == 1 { // the app writes what the new rule forbids
					exec(t, pool, `UPDATE d_m SET "on" = '2030-01-01' WHERE s = 'bad'`)
				}
			}
		}
		if moved < 2 || !stopped {
			t.Errorf("left partial %d times, stopped by the row: %v", moved, stopped)
		}
		noDrift(t, pool, raw)
		if n := count(t, pool, `SELECT count(*) FROM d_m WHERE why IS NOT NULL AND one = 'old' AND two = 'old'`); n != 2 {
			t.Errorf("%d rows are whole", n)
		}
	})
}

// The rules beside those of a status, of who added a row and of what links lead to.
const dependsStatus = `{"answer":{"$db":{"change":{"result":["ok","problem"]}},"result":{"type":"enum","values":["ok","problem","na"],"nullable":false},
		"comment":{"type":"text","nullable":true,"blank":false,"$db":{"required_when":{"result":["problem"]}}},"photo":{"type":"link","to":"file","nullable":true,"$db":{"only_when":{"comment":"given"}}}},
	"file":{"name":"string"},
	"claim":{"$db":{"change":{"status":["draft"],"created_by":"own"}},"status":{"type":"enum","values":["draft","sent","yes","no"],"$db":{"default":"draft","set":"later","moves":{"draft":["sent"],"sent":["draft"]}}},
		"sent_to":{"type":"string","nullable":true,"$db":{"required_when":{"status":["sent","yes","no"]}}},"amount":{"type":"int32","nullable":true},
		"currency":{"type":"string","nullable":true,"$db":{"required_when":{"amount":"given"},"only_when":{"amount":"given"}}}},
	"verdict":{"$db":{"add":{"claim.status":["sent"],"claim.created_by":"others"},"then":{"claim.status":"says"}},"claim":{"type":"link","to":"claim","$db":{"set":"once"}},
		"says":{"type":"enum","values":["yes","no"],"$db":{"set":"once"}},"reason":{"type":"text","nullable":true,"$db":{"required_when":{"says":["no"]},"only_when":{"says":["no"]},"set":"once"}}}}`

func TestAttackDepends(t *testing.T) {
	const roles = `"linked":{"*":"full","d:file":{"read":"linked","add":"all"}},` + statusRoles
	raw, plain := inWorkspaces(dependsStatus), inWorkspaces(regexp.MustCompile(`"(required|only)_when":\{[^}]*\},?`).ReplaceAllString(dependsStatus, ""))
	if strings.Contains(string(plain), "_when") {
		t.Fatal("the models without the rules still have some")
	}
	onBoth(t, func(t *testing.T, env string) {
		var tried [2]int
		for i, raw := range [][]byte{raw, plain} {
			pool, _ := at.New(t, env)
			mustRun(t, pool, ownJob(raw, nil))
			before := contents(t, pool)
			res := attackStatus(t, pool, raw, roles, "verdict")
			if len(res.Findings) > 0 || len(res.Warnings) > 0 {
				t.Errorf("found\n%s\nnot tried %q", show(res.Findings), res.Warnings)
			}
			if after := contents(t, pool); after != before {
				t.Errorf("the attack left something:\n%s\n%s", before, after)
			}
			noDrift(t, pool, raw) // and the checks are there again
			tried[i] = res.Tried
		}
		if tried[0] != tried[1] {
			t.Errorf("%d tries with the rules, %d without", tried[0], tried[1])
		}
	})
}

func TestDependsBreaksAreNoticed(t *testing.T) {
	const claim, verdict = `"public"."d_claim"`, `"public"."d_verdict"`
	for _, b := range []struct{ name, sql, table, action, what string }{
		{"no rules on a status", `DROP TRIGGER scalars_1_rules ON d_claim`, claim, "change", ""},
		{"no then", `DROP TRIGGER scalars_3_added ON d_verdict`, verdict, "add", ""},
		{"no policy", `ALTER TABLE d_claim DISABLE ROW LEVEL SECURITY`, claim, "read", ""},
		{"a dropped check", `ALTER TABLE d_answer DROP CONSTRAINT d_answer_comment_depends`, "", "", "d_answer_comment_depends"},
	} {
		t.Run(b.name, func(t *testing.T) {
			onBoth(t, func(t *testing.T, env string) {
				pool, _ := at.New(t, env)
				raw := inWorkspaces(dependsStatus)
				mustRun(t, pool, ownJob(raw, nil))
				exec(t, pool, b.sql)
				res := attackStatus(t, pool, raw, statusRoles, "verdict")
				if !slices.ContainsFunc(res.Findings, func(f scalarsdb.Finding) bool {
					return (b.table == "" || f.Table == b.table && f.Action == b.action) && strings.Contains(fmt.Sprint(f), b.what)
				}) {
					t.Errorf("not noticed; found\n%s", show(res.Findings))
				}
			})
		})
	}
}

// An enum type gets or loses a value while the rule stays as it is: the type is
// made again, and no check may hold on to the old one.
func TestDependsKeepsUpWithEnums(t *testing.T) {
	const (
		s     = `"s":` + aState
		wide  = `"s":` + aMore
		note  = `,"f":{"type":"text","nullable":true,"$db":{"required_when":` + theBad + `}}`
		given = `,"f":{"type":"text","nullable":true,"$db":{"only_when":{"s":"given"}}}`
	)
	empty := func(def string) string { return strings.Replace(def, `"enum"`, `"enum","nullable":true`, 1) }
	for _, c := range []struct {
		name, models, values string
		up                   aStep
	}{
		{"a value comes", `{"m":{` + s + note + `}}`, `'bad', 'x'`, changes("m", "s", aState, aMore)},
		{"a value goes", `{"m":{` + wide + note + `}}`, `'bad', 'x'`, changes("m", "s", aMore, aState)},
		{"of the field itself", `{"m":{"s":` + aDate + `,"f":` + strings.Replace(empty(aState), `}`, `,"$db":{"required_when":{"s":"given"}}}`, 1) + `}}`, `'2030-01-01', 'bad'`,
			changes("m", "f", strings.Replace(empty(aState), `}`, `,"$db":{"required_when":{"s":"given"}}}`, 1), strings.Replace(empty(aMore), `}`, `,"$db":{"required_when":{"s":"given"}}}`, 1))},
		{"with given", `{"m":{` + empty(s) + given + `}}`, `'bad', 'x'`, changes("m", "s", empty(aState), empty(aMore))},
	} {
		for name, more := range map[string][]aStep{"alone": {c.up}, "with a backfill": {fills("d", "m", "one"), c.up}} {
			t.Run(c.name+", "+name, func(t *testing.T) {
				onDepends(t, c.models, [][2]string{revision(more...)}, func(t *testing.T, pool *pgxpool.Pool, raw []byte, do func(string) error) {
					if err := do(`INSERT INTO d_m (id, s, f) VALUES ('01890a5d-ac96-774b-bcce-000000000001', ` + c.values + `)`); err != nil {
						t.Fatal(err)
					}
					back := ownJob(raw, intp(1))
					back.Action = scalarsdb.Rollback
					for _, job := range []scalarsdb.Job{ownJob(raw, nil), back, ownJob(raw, nil)} {
						mustRun(t, pool, job)
						noDrift(t, pool, raw)
						if n := count(t, pool, `SELECT count(*) FROM pg_constraint WHERE conname = 'd_m_f_depends'`); n != 1 {
							t.Errorf("%d checks", n)
						}
					}
				})
			})
		}
	}
}

// There is no version before to add the field in, when it comes back by a rollback.
func TestDependsFieldComesBack(t *testing.T) {
	const f = `{"type":"text","nullable":true,"$db":{"required_when":` + theBad + `}}`
	onDepends(t, `{"m":{"s":`+aState+`,"f":`+f+`}}`, [][2]string{revision(puts("remove", "m", "f", f, ""))}, func(t *testing.T, pool *pgxpool.Pool, raw []byte, do func(string) error) {
		mustRun(t, pool, ownJob(raw, nil))
		if err := do(`INSERT INTO d_m (id, s) VALUES ('01890a5d-ac96-774b-bcce-000000000001', 'bad')`); err != nil {
			t.Fatal(err)
		}
		back := ownJob(raw, intp(1))
		back.Action = scalarsdb.Rollback
		wantRefusedIn(t, "d_m", pool, back, scalarsdb.OutsideLimits, "revision 2 brings f back to d:m, empty, but 1 row needs it; change the fields in that row that it depends on first; nothing of the revision was applied")
		exec(t, pool, `UPDATE d_m SET s = 'ok'`)
		mustRun(t, pool, back)
		noDrift(t, pool, raw)
	})
}

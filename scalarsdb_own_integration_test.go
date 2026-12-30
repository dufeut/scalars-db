//go:build integration

package scalarsdb_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	ownProject = `{"kind":"set_db","target":{"level":"project"},"key":"access","%[1]s":"workspace"},{"kind":"set_db","target":{"level":"project"},"key":"id_default","%[1]s":"uuidv7"}`
	ownDomain  = `{"kind":"%s_domain","name":"d","contents":{"note":{"title":"string",
		"code":{"type":"string","nullable":true,"$db":{"set":"once"}},
		"state":{"type":"string","nullable":true,"$db":{"set":"later"}},
		"done":{"type":"string","nullable":true,"$db":{"set":"never"}},
		"boss":{"type":"string","nullable":true,"$db":{"person":"member","set":"once"}},
		"tags":{"type":"link","to":"tag","many":true}},"tag":{"name":"string"}}}`
	ownRoles = `{"all":{"*":"full","$members":"full"},
		"agent":{"d:note":{"read":"all","add":"all","change":"own","delete":"own"},"d:tag":"read"},
		"asker":{"d:note":{"read":"own","add":"all"}},
		"fixer":{"d:note":{"read":"own","change":"own"}},
		"reader":{"*":"read"},
		"lead":{"d:*":{"read":"all","add":"all","change":"own","delete":"own"},"$members":"full"}}`
)

func ownBundle(more ...[2]string) []byte {
	first := [2]string{
		"[" + fmt.Sprintf(ownProject, "to") + "," + fmt.Sprintf(ownDomain, "add") + "]",
		"[" + fmt.Sprintf(ownDomain, "remove") + "," + fmt.Sprintf(ownProject, "from") + "]"}
	return bundletest.Make("own", append([][2]string{first}, more...)...)
}

func ownJob(raw []byte, to *int) scalarsdb.Job {
	j := apply(raw, to)
	j.UserRole, j.Issuer, j.Audience, j.ConfirmDestroy = at.User, at.Iss, at.Aud, true
	return j
}

// ownDB is version 1 with a workspace, and in it people named like their
// roles; "a+b" has both.
func ownDB(t *testing.T, env string, raw []byte, people ...string) (*pgxpool.Pool, string) {
	t.Helper()
	pool, _ := at.New(t, env)
	mustRun(t, pool, ownJob(raw, intp(1)))
	if _, err := scalarsdb.ApplyRoles(t.Context(), rolesOf(ownRoles), false, pool); err != nil {
		t.Fatal(err)
	}
	ws, err := at.By("boss", "").One(pool, `SELECT workspace_id FROM scalars_access.create_org('A')`)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range people {
		exec(t, pool, `INSERT INTO scalars_access.org_members SELECT id, $1, 'member' FROM scalars_access.orgs`, p)
		exec(t, pool, `INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES ($1, $2, $3)`, ws, p, strings.Split(p, "+"))
	}
	return pool, ws
}

const refusedRight = "42501"

var errUndo = errors.New("undo")

func one(t *testing.T, pool *pgxpool.Pool, sql string) (s string) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), sql).Scan(&s); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return s
}

func TestOwnRows(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, ws := ownDB(t, env, ownBundle(), "all", "agent", "asker", "asker+agent", "fixer", "fixer+reader", "reader")
		as := func(who string) at.Request { return at.By(who, ws) }
		n := func(who, sql, code string, want int64) {
			t.Helper()
			r := as(who)
			err := r.Do(t.Context(), pool, func(tx pgx.Tx) error {
				tag, err := tx.Exec(t.Context(), sql)
				if err == nil && tag.RowsAffected() != want {
					t.Errorf("%s: %s: %d rows, want %d", who, sql, tag.RowsAffected(), want)
				}
				if err == nil {
					return errUndo
				}
				return err
			})
			if err == errUndo {
				err = nil
			}
			if got := at.Code(err); got != code {
				t.Errorf("%s: %s: %q, want %q (%v)", who, sql, got, code, err)
			}
		}
		for _, who := range []string{"agent", "asker", "asker+agent", "fixer", "all"} {
			add := as(who)
			if who == "fixer" { // may not add
				exec(t, pool, `INSERT INTO d_note (workspace_id, id, title, created_by) VALUES ($1, scalars_api.new_id(), 'fixer', 'fixer')`, ws)
				continue
			}
			if got, err := add.One(pool, `INSERT INTO d_note (title) VALUES ($1) RETURNING created_by`, who); err != nil || got != who {
				t.Errorf("%s adds and reads back: %q, %v", who, got, err)
			}
		}
		exec(t, pool, `INSERT INTO d_note (workspace_id, id, title) VALUES ($1, scalars_api.new_id(), 'program')`, ws)
		if got := count(t, pool, `SELECT count(*) FROM d_note WHERE created_by IS NULL`); got != 1 {
			t.Errorf("rows of a program: %d", got)
		}

		const total = 6
		for who, w := range map[string][3]int64{ // sees, changes, deletes; -1 for not at all
			"boss": {total, total, total}, "all": {total, total, total}, "reader": {total, -1, -1},
			"agent": {total, 1, 1}, "asker": {1, -1, -1}, "asker+agent": {total, 1, 1},
			"fixer": {1, 1, -1}, "fixer+reader": {total, 0, -1},
		} {
			for i, sql := range []string{`SELECT FROM d_note`, `UPDATE d_note SET title = 'x'`, `DELETE FROM d_note`} {
				if w[i] < 0 {
					n(who, sql, "PT403 not_allowed", 0)
				} else {
					n(who, sql, "", w[i])
				}
			}
		}
		n("agent", `INSERT INTO d_note (title, created_by) VALUES ('x', 'all')`, refusedRight, 0)
		n("boss", `UPDATE d_note SET created_by = 'boss'`, refusedRight, 0)

		t.Run("set", func(t *testing.T) {
			for _, who := range []string{"boss", "all"} {
				n(who, `INSERT INTO d_note (title, code) VALUES ('x', 'c')`, "", 1)
				n(who, `UPDATE d_note SET code = 'c'`, refusedRight, 0)
				n(who, `INSERT INTO d_note (title, state) VALUES ('x', 's')`, refusedRight, 0)
				n(who, `UPDATE d_note SET state = 's'`, "", total)
				n(who, `INSERT INTO d_note (title, done) VALUES ('x', 'd')`, refusedRight, 0)
				n(who, `UPDATE d_note SET done = 'd'`, refusedRight, 0)
			}
			// A person who goes empties a field that people can't change.
			exec(t, pool, `UPDATE d_note SET boss = 'reader' WHERE title = 'all'`)
			exec(t, pool, `DELETE FROM scalars_access.members WHERE user_id = 'reader'`)
			if got := count(t, pool, `SELECT count(*) FROM d_note WHERE boss IS NULL`); got != total {
				t.Errorf("%d without a boss", got)
			}
		})

		t.Run("links follow the record", func(t *testing.T) {
			if _, err := as("all").Exec(pool, `INSERT INTO d_tag (name) VALUES ('a'), ('b')`); err != nil {
				t.Fatal(err)
			}
			exec(t, pool, `INSERT INTO d_note_tags (workspace_id, note_id, tag_id) SELECT n.workspace_id, n.id, t.id FROM d_note n, d_tag t WHERE t.name = 'a'`)
			link := func(whose string) string {
				return `INSERT INTO d_note_tags (note_id, tag_id) SELECT '` + one(t, pool, `SELECT id::text FROM d_note WHERE title = '`+whose+`'`) + `'::uuid, '` + one(t, pool, `SELECT id::text FROM d_tag WHERE name = 'b'`) + `'::uuid`
			}
			n("agent", `SELECT FROM d_note_tags`, "", total)
			n("asker", `SELECT FROM d_note_tags`, "", 1)
			n("agent", `DELETE FROM d_note_tags`, "", 1)
			n("agent", link("agent"), "", 1)
			n("agent", link("all"), refusedRight, 0)
			n("all", link("agent"), "", 1)
			n("asker", link("asker"), "PT403 not_allowed", 0)
			n("fixer", link("fixer"), "", 1)
			n("fixer", link("agent"), refusedRight, 0)
			n("fixer", link("program"), refusedRight, 0)
		})
	})
}

// ownModel is expenses that anybody with the role may change, and in version 2
// only who added them, and a tag that one has stays; a decision changes the status of somebody else's.
func ownModel() []byte {
	const status = `{"status":["draft"]}`
	const start = `{"tag":{"name":"string"},"expense":{"$db":{"change":` + status + `},"title":"string",
		"status":{"type":"enum","values":["draft","submitted","approved"],"$db":{"default":"draft","set":"later","moves":{"draft":["submitted"],"submitted":["draft"]}}},
		"tags":{"type":"link","to":"tag","many":true}},
		"decision":{"$db":{"add":{"expense.status":["submitted"]},"then":{"expense.status":"to"}},"expense":{"type":"link","to":"expense","$db":{"set":"once"}},
		"to":{"type":"enum","values":["approved"],"$db":{"set":"once"}}}}`
	const change = `{"kind":"set_db","target":{"level":"model","domain":"d","model":"expense"},"key":"change","from":%s,"to":%s}`
	const keep = `{"kind":"set_db","target":{"level":"field","domain":"d","model":"expense","field":"tags"},"key":"on_delete","%s":"restrict"}`
	const remove = `{"kind":"set_db","target":{"level":"model","domain":"d","model":"expense"},"key":"delete","%s":{"created_by":"own"}}`
	const own = `{"created_by":"own","status":["draft"]}`
	return bundletest.Make("own", [2]string{
		"[" + fmt.Sprintf(ownProject, "to") + `,{"kind":"add_domain","name":"d","contents":` + start + `}]`,
		`[{"kind":"remove_domain","name":"d","contents":` + start + `},` + fmt.Sprintf(ownProject, "from") + "]"},
		[2]string{"[" + fmt.Sprintf(change, status, own) + "," + fmt.Sprintf(remove, "to") + "," + fmt.Sprintf(keep, "to") + "]", "[" + fmt.Sprintf(keep, "from") + "," + fmt.Sprintf(remove, "from") + "," + fmt.Sprintf(change, own, status) + "]"})
}

func TestOwnOnModel(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, ownModel(), intp(1))
		// "all" added row 1, the owner row 2, a program row 3.
		s.owner(`INSERT INTO d_tag (workspace_id, id, name) VALUES ($ws, #11, 'a'), ($ws, #12, 'b')`)
		s.owner(`INSERT INTO d_expense (workspace_id, id, title, created_by) VALUES ($ws, #11, 'x', 'all'), ($ws, #12, 'y', 'boss'), ($ws, #13, 'z', NULL)`)
		s.owner(`INSERT INTO d_expense_tags (workspace_id, expense_id, tag_id) VALUES ($ws, #11, #11), ($ws, #12, #11), ($ws, #13, #11)`)
		link := func(n string) string {
			return `INSERT INTO d_expense_tags (expense_id, tag_id) VALUES (#1` + n + `, #12)`
		}
		look := func(when string, others int) {
			t.Helper()
			noDrift(t, s.pool, ownModel())
			for who, mine := range map[string]string{"all": "1", "boss": "2"} {
				for _, n := range []string{"1", "2", "3"} {
					want, linked := any(1), any(1)
					if n != mine && others == 0 {
						want, linked = 0, refusedRight
					}
					at := ` WHERE id = #1` + n + ``
					s.try(who, want, `UPDATE d_expense SET title = 'new'`+at)
					s.try(who, want, `UPDATE d_expense SET status = 'submitted'`+at)
					s.try(who, want, `DELETE FROM d_expense`+at)
					s.try(who, want, `DELETE FROM d_expense_tags WHERE expense_id = #1`+n+``)
					s.try(who, linked, link(n))
					s.try(who, 1, `SELECT FROM d_expense`+at)
				}
				all := 3
				if others == 0 {
					all = 1
				}
				s.try(who, all, `UPDATE d_expense SET title = 'new'`)
			}
			s.try("reader", "PT403 not_allowed", `UPDATE d_expense SET title = 'new'`)
			if t.Failed() {
				t.Fatal(when)
			}
		}
		look("before", 1)
		mustRun(t, s.pool, ownJob(ownModel(), nil))
		look("after", 0)

		// Withdrawing changes the status only, and is the author's as well.
		s.owner(`UPDATE d_expense SET status = 'submitted' WHERE id = #11`)
		s.try("boss", 0, `UPDATE d_expense SET status = 'draft' WHERE id = #11`)
		s.try("all", 1, `UPDATE d_expense SET status = 'draft' WHERE id = #11`)
		// A decision isn't bound by it.
		s.try("boss", 1, `INSERT INTO d_decision (expense_id, "to") VALUES (#11, 'approved')`, `SELECT FROM d_expense WHERE id = #11 AND status = 'approved'`)
		s.owner(`UPDATE d_expense SET status = 'draft' WHERE id = #11`)

		back := ownJob(ownModel(), intp(1))
		back.Action = scalarsdb.Rollback
		mustRun(t, s.pool, back)
		look("back", 1)
	})
}

// Each break gives back what version 2 took away. The attack must notice by
// trying, as the owner too, and not only by comparing the rules.
func TestAttackKnowsOwnOnModel(t *testing.T) {
	const roles = `{"all":{"*":"full"},"own":{"*":{"read":"all","add":"all","change":"own","delete":"own"}},"reader":{"*":"read"}}`
	const who = `(SELECT scalars_api.sub())`
	const record = `EXISTS (SELECT FROM d_expense p WHERE p.workspace_id = d_expense_tags.workspace_id AND p.id = d_expense_tags.expense_id AND p.created_by = ` + who + `)`
	alter := func(rule, table, clause, action, mine string) string {
		return fmt.Sprintf(`ALTER POLICY %s ON %s %s (workspace_id = (SELECT scalars_api.can('d:expense', '%s')) AND ((SELECT scalars_api.all_rows('d:expense', '%[4]s')) OR %[5]s))`, rule, table, clause, action, mine)
	}
	const row, links = "d_expense", "d_expense_tags"
	for _, b := range []struct{ name, sql, table, action, what, drift string }{
		{name: "as it should be"},
		{"change", alter("scalars_change", row, "USING", "change", "created_by = "+who), row, "change", "somebody else's", "scalars_change"},
		{"delete", alter("scalars_delete", row, "USING", "delete", "created_by = "+who), row, "delete", "somebody else's", "scalars_delete"},
		{"add a link", alter("scalars_add", links, "WITH CHECK", "change", record), links, "add", "somebody else's", "scalars_add"},
		{"remove a link", alter("scalars_delete", links, "USING", "change", record), links, "delete", "somebody else's", "scalars_delete"},
		{"closed", `ALTER POLICY scalars_change ON d_expense USING (false)`, row, "change", "is allowed, but", "scalars_change"},
		{"a linked row goes", `ALTER TABLE d_expense_tags DROP CONSTRAINT d_expense_tags_tag_id_fkey, ADD CONSTRAINT d_expense_tags_tag_id_fkey FOREIGN KEY (workspace_id, tag_id) REFERENCES d_tag (workspace_id, id) ON DELETE CASCADE`,
			links, "constraint", "CASCADE", "d_expense_tags_tag_id_fkey"},
	} {
		t.Run(b.name, func(t *testing.T) {
			onBoth(t, func(t *testing.T, env string) {
				pool, _ := at.New(t, env)
				mustRun(t, pool, ownJob(ownModel(), nil))
				exec(t, pool, `CREATE VIEW report WITH (security_invoker) AS SELECT workspace_id, created_by, count(*) FROM d_expense GROUP BY 1, 2; GRANT SELECT ON report TO `+at.User)
				if b.sql != "" {
					exec(t, pool, b.sql)
				}
				res, err := run(t, pool, scalarsdb.Job{Action: scalarsdb.Attack, Bundle: ownModel(), Roles: rolesOf(roles)})
				if err != nil {
					t.Fatal(err)
				}
				if b.sql == "" {
					noDrift(t, pool, ownModel())
					if len(res.Findings)+len(res.Warnings) > 0 {
						t.Errorf("%s\n%v", show(res.Findings), res.Warnings)
					}
					return
				}
				table := `"public"."` + b.table + `"`
				if b.action == "constraint" {
					table = `"` + b.table + `"` // as drift names it
				}
				if !found(res.Findings, table, b.action, b.what) {
					t.Errorf("attack: not noticed; found\n%s", show(res.Findings))
				}
				if b.action != "constraint" && !slices.ContainsFunc(res.Findings, func(f scalarsdb.Finding) bool { return f.Role == "owner" && f.Table == table && f.Action == b.action }) {
					t.Errorf("attack: the owner didn't notice; found\n%s", show(res.Findings))
				}
				if got := strings.Join(drift(t, pool, ownModel()), "\n"); !strings.Contains(got, b.drift) {
					t.Errorf("drift: %s", got)
				}
			})
		})
	}
}

func TestOwnAndGivingRoles(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, ws := ownDB(t, env, ownBundle(), "all", "lead", "agent", "asker")
		exec(t, pool, `INSERT INTO scalars_access.org_members SELECT id, 'new', 'member' FROM scalars_access.orgs`)
		give := func(role, code string) {
			t.Helper()
			_, err := at.By("lead", ws).Exec(pool, `INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES ($1, 'new', $2)`, ws, []string{role})
			if at.Code(err) != code {
				t.Errorf("give %s: %v, want %q", role, err, code)
			}
			exec(t, pool, `DELETE FROM scalars_access.members WHERE user_id = 'new'`)
		}
		give("agent", "")
		give("asker", "")
		give("lead", "")
		give("all", "PT403 not_allowed")
		if _, err := at.By("lead", ws).Exec(pool, `DELETE FROM scalars_access.members WHERE user_id = 'all'`); at.Code(err) != "PT403 not_allowed" {
			t.Errorf("touching somebody with more: %v", err)
		}
		if _, err := at.By("lead", ws).Exec(pool, `DELETE FROM scalars_access.members WHERE user_id = 'agent'`); err != nil {
			t.Errorf("touching somebody with less: %v", err)
		}
	})
}

// The rights follow what set says, and the rows stay.
func TestSetChanges(t *testing.T) {
	set := func(field, from, to string) string {
		s := `{"kind":"set_db","target":{"level":"field","domain":"d","model":"note","field":"` + field + `"},"key":"set"`
		if from != "" {
			s += `,"from":"` + from + `"`
		}
		if to != "" {
			s += `,"to":"` + to + `"`
		}
		return s + "}"
	}
	raw := ownBundle([2]string{"[" + set("title", "", "once") + "," + set("code", "once", "") + "," + set("state", "later", "never") + "]",
		"[" + set("state", "never", "later") + "," + set("code", "", "once") + "," + set("title", "once", "") + "]"})
	onBoth(t, func(t *testing.T, env string) {
		pool, ws := ownDB(t, env, raw)
		if _, err := at.By("boss", ws).Exec(pool, `INSERT INTO d_note (title) VALUES ('x')`); err != nil {
			t.Fatal(err)
		}
		look := func(when, title, code, state string) {
			t.Helper()
			for f, want := range map[string]string{"title": title, "code": code, "state": state} {
				if _, err := at.By("boss", ws).Exec(pool, `UPDATE d_note SET `+f+` = 'y'`); at.Code(err) != want {
					t.Errorf("%s: %s: %v, want %q", when, f, err, want)
				}
			}
			if count(t, pool, `SELECT count(*) FROM d_note`) != 1 {
				t.Errorf("%s: the row went", when)
			}
			noDrift(t, pool, raw)
		}
		look("before", "", refusedRight, "")
		mustRun(t, pool, ownJob(raw, nil))
		look("after", refusedRight, "", refusedRight)
		back := ownJob(raw, intp(1))
		back.Action = scalarsdb.Rollback
		mustRun(t, pool, back)
		look("back", "", refusedRight, "")
	})
}

func attackOwn(t *testing.T, pool *pgxpool.Pool) *scalarsdb.Result {
	t.Helper()
	res, err := run(t, pool, scalarsdb.Job{Action: scalarsdb.Attack, Bundle: ownBundle(), Roles: rolesOf(ownRoles)})
	if err != nil {
		t.Fatalf("attack: %v", err)
	}
	return res
}

func TestAttackKnowsSet(t *testing.T) {
	note := `"public"."d_note"`
	for _, b := range []struct{ name, sql, action, what string }{
		{"as it should be", "", "", ""},
		{"once, changed", `GRANT UPDATE (code) ON d_note TO ` + at.User, "change", "code"},
		{"later, added", `GRANT INSERT (state) ON d_note TO ` + at.User, "add", "state"},
		{"never, added", `GRANT INSERT (done) ON d_note TO ` + at.User, "add", "done"},
		{"never, changed", `GRANT UPDATE (done) ON d_note TO ` + at.User, "change", "done"},
		{"later, not changed", `REVOKE UPDATE (state) ON d_note FROM ` + at.User, "change", "is allowed, but fails"},
		{"once, not added", `REVOKE INSERT (code) ON d_note FROM ` + at.User, "add", "is allowed, but fails"},
	} {
		t.Run(b.name, func(t *testing.T) {
			onBoth(t, func(t *testing.T, env string) {
				pool, _ := at.New(t, env)
				mustRun(t, pool, ownJob(ownBundle(), nil))
				if b.sql == "" {
					noDrift(t, pool, ownBundle())
					if res := attackOwn(t, pool); len(res.Findings) > 0 {
						t.Error(show(res.Findings))
					}
					return
				}
				exec(t, pool, b.sql)
				if res := attackOwn(t, pool); !found(res.Findings, note, b.action, b.what) {
					t.Errorf("attack: not noticed; found\n%s", show(res.Findings))
				}
				if got := drift(t, pool, ownBundle()); len(got) == 0 {
					t.Error("drift: not noticed")
				}
			})
		})
	}
}

// What drift says when the rules of one's own rows go, or what they stand on.
func TestDriftKnowsOwnRows(t *testing.T) {
	for sql, want := range map[string]string{
		`ALTER POLICY scalars_delete ON d_note USING (workspace_id = (SELECT scalars_api.can('d:note', 'delete')))`:  "scalars_delete",
		`ALTER POLICY scalars_read ON d_note_tags USING (workspace_id = (SELECT scalars_api.can('d:note', 'read')))`: "scalars_read",
		`ALTER TABLE d_note ALTER COLUMN created_by DROP DEFAULT`:                                                    "created_by",
		`ALTER TABLE d_note DROP COLUMN created_by CASCADE`:                                                          "created_by",
		`DROP TABLE d_note CASCADE`:                         "d_note",
		`GRANT UPDATE (created_by) ON d_note TO ` + at.User: "created_by",
	} {
		t.Run(want, func(t *testing.T) {
			onBoth(t, func(t *testing.T, env string) {
				pool, _ := at.New(t, env)
				mustRun(t, pool, ownJob(ownBundle(), nil))
				exec(t, pool, sql)
				if got := strings.Join(drift(t, pool, ownBundle()), "\n"); !strings.Contains(got, want) {
					t.Errorf("%s: drift says\n%s", sql, got)
				}
			})
		})
	}
}

// Rights stay with a column, not with its name: a field that takes the name of
// another in one version must not take over its rights.
func TestSetWhenANameIsTaken(t *testing.T) {
	const f = `"domain":"d","model":"m",`
	const start = `{"m":{"a":{"type":"string","nullable":true,"$db":{"set":"once"}},"b":{"type":"string","nullable":true}}}`
	const plain = `{"type":"string","nullable":true}`
	const once = `{"type":"string","nullable":true,"$db":{"set":"once"}}`
	first := [2]string{"[" + fmt.Sprintf(ownProject, "to") + `,{"kind":"add_domain","name":"d","contents":` + start + `}]`,
		`[{"kind":"remove_domain","name":"d","contents":` + start + `},` + fmt.Sprintf(ownProject, "from") + "]"}
	setA := `{"kind":"set_db","target":{"level":"field","domain":"d","model":"m","field":"a"},"key":"set",`
	for name, second := range map[string][2]string{
		"by another field": {
			`[{"kind":"remove_field",` + f + `"name":"a","definition":` + once + `,"index":0},{"kind":"rename_field",` + f + `"from":"b","to":"a","rewrites":[]},` + setA + `"to":"once"},{"kind":"add_field",` + f + `"name":"b","definition":` + plain + `,"index":1}]`,
			`[{"kind":"remove_field",` + f + `"name":"b","definition":` + plain + `,"index":1},` + setA + `"from":"once"},{"kind":"rename_field",` + f + `"from":"a","to":"b","rewrites":[],"reversed":true},{"kind":"add_field",` + f + `"name":"a","definition":` + once + `,"index":0}]`},
		"by itself, made again": {
			`[{"kind":"remove_field",` + f + `"name":"b","definition":` + plain + `,"index":1},{"kind":"add_field",` + f + `"name":"b","definition":{"type":"text","nullable":true},"index":1}]`,
			`[{"kind":"remove_field",` + f + `"name":"b","definition":{"type":"text","nullable":true},"index":1},{"kind":"add_field",` + f + `"name":"b","definition":` + plain + `,"index":1}]`},
	} {
		t.Run(name, func(t *testing.T) {
			raw := bundletest.Make("own", first, second)
			onBoth(t, func(t *testing.T, env string) {
				pool, _ := at.New(t, env)
				mustRun(t, pool, ownJob(raw, intp(1)))
				ws, err := at.By("boss", "").One(pool, `SELECT workspace_id FROM scalars_access.create_org('A')`)
				if err != nil {
					t.Fatal(err)
				}
				look := func(when string) {
					t.Helper()
					boss := at.By("boss", ws)
					if _, err := boss.Exec(pool, `INSERT INTO d_m (a, b) VALUES ('x', 'x')`); err != nil {
						t.Errorf("%s: add: %v", when, err)
					}
					if _, err := boss.Exec(pool, `UPDATE d_m SET a = 'y'`); at.Code(err) != refusedRight {
						t.Errorf("%s: change what is given once: %v", when, err)
					}
					if _, err := boss.Exec(pool, `UPDATE d_m SET b = 'y'`); err != nil {
						t.Errorf("%s: change the other: %v", when, err)
					}
					noDrift(t, pool, raw)
				}
				look("before")
				mustRun(t, pool, ownJob(raw, nil))
				look("after")
				back := ownJob(raw, intp(1))
				back.Action = scalarsdb.Rollback
				mustRun(t, pool, back)
				look("back")
			})
		})
	}
}

// Rules of a join table name the record's table, which must not hold up what
// happens to it.
func TestRecordOfAJoinTableGoes(t *testing.T) {
	const tag = `{"name":"string"}`
	const tags = `"domain":"d","model":"note","name":"tags","definition":{"type":"link","to":"tag","many":true},"index":5`
	const shared = `"target":{"level":"model","domain":"d","model":"note"},"key":"access"`
	note := ownDomain[strings.Index(ownDomain, `"note":`)+7 : strings.LastIndex(ownDomain, `,"tag":`)]
	for name, v := range map[string][2]string{
		"the many link":     {`[{"kind":"remove_field",` + tags + `}]`, `[{"kind":"add_field",` + tags + `}]`},
		"the model":         {`[{"kind":"remove_model","domain":"d","name":"note","definition":` + note + `,"index":0}]`, `[{"kind":"add_model","domain":"d","name":"note","definition":` + note + `,"index":0}]`},
		"the model's name":  {`[{"kind":"rename_model","domain":"d","from":"note","to":"memo","rewrites":[]}]`, `[{"kind":"rename_model","domain":"d","from":"memo","to":"note","rewrites":[],"reversed":true}]`},
		"access altogether": {`[{"kind":"remove_model","domain":"d","name":"note","definition":` + note + `,"index":0},{"kind":"add_model","domain":"d","name":"note","definition":{"title":"string","tags":{"type":"link","to":"tag","many":true}},"index":0},{"kind":"set_db",` + `"target":{"level":"model","domain":"d","model":"tag"},"key":"access","to":"shared"},{"kind":"set_db",` + shared + `,"to":"shared"}]`, ``},
	} {
		if v[1] == "" {
			v[1] = `[{"kind":"set_db",` + shared + `,"from":"shared"},{"kind":"set_db","target":{"level":"model","domain":"d","model":"tag"},"key":"access","from":"shared"},{"kind":"remove_model","domain":"d","name":"note","definition":{"title":"string","tags":{"type":"link","to":"tag","many":true}},"index":0},{"kind":"add_model","domain":"d","name":"note","definition":` + note + `,"index":0}]`
		}
		t.Run(name, func(t *testing.T) {
			raw := ownBundle(v)
			onBoth(t, func(t *testing.T, env string) {
				pool, _ := ownDB(t, env, raw)
				before := shape(t, pool)
				mustRun(t, pool, ownJob(raw, nil))
				noDrift(t, pool, raw)
				back := ownJob(raw, intp(1))
				back.Action = scalarsdb.Rollback
				mustRun(t, pool, back)
				noDrift(t, pool, raw)
				if after := shape(t, pool); after != before {
					t.Errorf("not the same after going back:\n%s\n%s", before, after)
				}
			})
		})
	}
}

func TestAnEarlierBuildsDatabase(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		mustRun(t, pool, deskJob(intp(1)))
		exec(t, pool, `ALTER TABLE scalars_api.rights DROP COLUMN own CASCADE, DROP COLUMN linked; UPDATE scalars_api.settings SET version = 2`)
		before := shape(t, pool)
		refused := func(what string, err error) {
			t.Helper()
			if codeOf(err) != scalarsdb.APINotPrepared || !strings.Contains(err.Error(), "earlier build") {
				t.Errorf("%s: %v", what, err)
			}
		}
		_, err := run(t, pool, deskJob(nil))
		refused("apply", err)
		_, err = scalarsdb.ApplyRoles(context.Background(), rolesOf(`{}`), false, pool)
		refused("roles", err)
		if shape(t, pool) != before {
			t.Error("something changed")
		}
	})
}

//go:build integration

package scalarsdb_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/access"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/dufeut/scalars-db/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func onBoth(t *testing.T, f func(t *testing.T, env string)) {
	t.Parallel()
	for name, env := range map[string]string{"pg16": url16, "pg18": url18} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f(t, env)
		})
	}
}

// deskJob applies Desk with everything that access rules need.
func deskJob(to *int) scalarsdb.Job {
	j := apply(bundletest.Desk(), to)
	j.UserRole, j.Issuer, j.Audience = at.User, at.Iss, at.Aud
	return j
}

func TestAccessRefusals(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, admin := at.New(t, env)
		refuse := func(what string, job scalarsdb.Job, code scalarsdb.Code, say string) {
			t.Helper()
			_, err := run(t, pool, job)
			if codeOf(err) != code || !strings.Contains(err.Error(), say) {
				t.Errorf("%s: got %v, want %s with %q", what, err, code, say)
			}
			if n := count(t, pool, `SELECT count(*) FROM pg_namespace WHERE nspname IN ('scalars', 'scalars_db', 'scalars_api', 'scalars_access')`); n != 0 {
				t.Errorf("%s: something was made", what)
			}
		}
		j := deskJob(nil)
		j.UserRole = ""
		refuse("no role given", j, scalarsdb.APIRoleMissing, "--user-role")
		j.UserRole = "scalars_test_nobody"
		refuse("no such role", j, scalarsdb.APIRoleMissing, "scalars_test_nobody")
		j = deskJob(nil)
		j.Issuer = ""
		refuse("no issuer", j, scalarsdb.APIIdentityMissing, "--issuer")
		j = deskJob(nil)
		j.Audience = ""
		refuse("no audience", j, scalarsdb.APIIdentityMissing, "--audience")
		if env == url16 {
			j = deskJob(nil)
			j.UserRole = at.Owner
			refuse("the owner as signed-in role", j, scalarsdb.APINotPrepared, "the role that applies")
			j.UserRole = "postgres"
			refuse("a superuser as signed-in role", j, scalarsdb.APINotPrepared, "superuser")
			j.UserRole = "pg_read_all_data"
			refuse("a role that reads all", j, scalarsdb.APINotPrepared, "pg_read_all_data")
		}
		// What one database can undo of the SQL of api-roles.
		for _, c := range []struct{ do, undo, say string }{
			{`GRANT CREATE ON SCHEMA public TO ` + at.User, `REVOKE CREATE ON SCHEMA public FROM ` + at.User, "objects in the schema public"},
			{`GRANT TEMPORARY ON DATABASE "$" TO PUBLIC`, `REVOKE TEMPORARY ON DATABASE "$" FROM PUBLIC`, "temporary"},
			{`GRANT CREATE ON DATABASE "$" TO ` + at.User, `REVOKE CREATE ON DATABASE "$" FROM ` + at.User, "make schemas"},
			{`ALTER DEFAULT PRIVILEGES FOR ROLE ` + at.Owner + ` GRANT EXECUTE ON FUNCTIONS TO PUBLIC`,
				`ALTER DEFAULT PRIVILEGES FOR ROLE ` + at.Owner + ` REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC`, "functions"},
			{`CREATE TABLE public.theirs (); ALTER TABLE public.theirs OWNER TO ` + at.User, `DROP TABLE public.theirs`, "owns 1"},
		} {
			db := pool.Config().ConnConfig.Database
			on := func(sql string) string { return strings.ReplaceAll(sql, "$", db) }
			exec(t, admin, on(c.do))
			refuse(c.do, deskJob(nil), scalarsdb.APINotPrepared, c.say)
			exec(t, admin, on(c.undo))
		}
		// All is well now, and without access nothing of it is asked for.
		mustRun(t, pool, deskJob(nil))
	})
}

func TestAccessNotPrepared(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		at.New(t, env) // the roles
		pool := testdb.New(t, env)
		_, err := run(t, pool, deskJob(nil))
		if codeOf(err) != scalarsdb.APINotPrepared {
			t.Errorf("api-roles was not run here: %v", err)
		}
	})
}

func TestAccessSettingsChange(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		mustRun(t, pool, deskJob(intp(1)))
		mustRun(t, pool, apply(bundletest.Desk(), intp(2))) // they are remembered
		load := func() access.Settings {
			s, err := access.Load(context.Background(), pool)
			if err != nil || s == nil {
				t.Fatalf("settings: %v, %v", s, err)
			}
			return *s
		}
		j := apply(bundletest.Desk(), intp(2)) // nothing to apply
		j.Issuer = "https://next.test"
		mustRun(t, pool, j)
		if s := load(); s.Issuer != "https://next.test" || s.Audience != at.Aud || s.UserRole != at.User {
			t.Errorf("settings %+v", s)
		}
		j.Issuer, j.UserRole = "", "postgres"
		if _, err := run(t, pool, j); codeOf(err) != scalarsdb.APINotPrepared || !strings.Contains(err.Error(), at.User) {
			t.Errorf("another role: %v", err)
		}
		exec(t, pool, `UPDATE scalars_api.settings SET version = 99`)
		if _, err := run(t, pool, deskJob(nil)); codeOf(err) != scalarsdb.APINotPrepared || !strings.Contains(err.Error(), "newer") {
			t.Errorf("a newer version: %v", err)
		}
	})
}

// A project without access rules needs none of it, also when a later version
// of its bundle turns them on.
func TestNoAccessNeedsNothing(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool := testdb.New(t, env)
		raw := bundletest.Make("p",
			[2]string{`[{"kind":"add_domain","name":"d","contents":{"a":{"n":"string"}}}]`, `[{"kind":"remove_domain","name":"d","contents":{"a":{"n":"string"}}}]`},
			[2]string{`[{"kind":"set_db","target":{"level":"project"},"key":"access","to":"workspace"}]`, `[{"kind":"set_db","target":{"level":"project"},"key":"access","from":"workspace"}]`})
		mustRun(t, pool, apply(raw, intp(1)))
		if tableExists(t, pool, "scalars_access.orgs") {
			t.Error("the platform's tables were made")
		}
		if _, err := run(t, pool, apply(raw, nil)); codeOf(err) != scalarsdb.APIRoleMissing {
			t.Errorf("version 2: %v", err)
		}
	})
}

// Turning access on or off needs empty tables, and says so before anything.
func TestAccessNeedsEmptyTables(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		raw := bundletest.Make("p",
			[2]string{`[{"kind":"add_domain","name":"d","contents":{"a":{"n":"string","e":{"type":"enum","values":["x"]}},"b":{"a":{"type":"link","to":"a"}}}}]`,
				`[{"kind":"remove_domain","name":"d","contents":{"a":{"n":"string","e":{"type":"enum","values":["x"]}},"b":{"a":{"type":"link","to":"a"}}}}]`},
			[2]string{`[{"kind":"set_db","target":{"level":"project"},"key":"access","to":"workspace"}]`, `[{"kind":"set_db","target":{"level":"project"},"key":"access","from":"workspace"}]`})
		job := apply(raw, nil)
		job.UserRole, job.Issuer, job.Audience = at.User, at.Iss, at.Aud
		mustRun(t, pool, apply(raw, intp(1)))
		exec(t, pool, `INSERT INTO d_a (id, n, e) VALUES ('01890a5d-ac96-774b-bcce-000000000001', 'x', 'x')`)
		before := shape(t, pool)
		if _, err := run(t, pool, job); codeOf(err) != scalarsdb.AccessNeedsEmptyTable {
			t.Fatalf("with rows: %v", err)
		}
		if shape(t, pool) != before {
			t.Error("something changed")
		}
		exec(t, pool, `DELETE FROM d_a`)
		mustRun(t, pool, job)
		back := scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(1), ConfirmDestroy: true}
		var ws string
		if err := at.By("ann", "").Do(context.Background(), pool, func(tx pgx.Tx) error {
			return tx.QueryRow(context.Background(), `SELECT workspace_id FROM scalars_access.create_org('A')`).Scan(&ws)
		}); err != nil {
			t.Fatal(err)
		}
		exec(t, pool, `INSERT INTO d_a (workspace_id, id, n, e) VALUES ($1, '01890a5d-ac96-774b-bcce-000000000001', 'x', 'x')`, ws)
		if _, err := run(t, pool, back); codeOf(err) != scalarsdb.AccessNeedsEmptyTable {
			t.Fatalf("back with rows: %v", err)
		}
		exec(t, pool, `DELETE FROM d_a`)
		mustRun(t, pool, back)
		if shape(t, pool) != before {
			t.Errorf("down and up are not the same:\n%s\n%s", before, shape(t, pool))
		}
	})
}

func apiRoles(t *testing.T, user, issuer string) string {
	t.Helper()
	sql, err := scalarsdb.APIRolesSQL(user, at.Owner, issuer)
	if err != nil {
		t.Fatal(err)
	}
	return sql
}

// A provider's tokens name no role, so the API engine takes their issuer as
// one: it must do what the signed-in role may, and no more.
func TestAPIRolesForAnIssuer(t *testing.T) {
	ctx := context.Background()
	const user = "scalars_test_issued"
	const issuer = `https://"it's".test`
	onBoth(t, func(t *testing.T, env string) {
		_, server := at.New(t, env) // outlives the database below
		t.Cleanup(func() {
			for _, r := range []string{issuer, user, user + "_anon"} {
				_, _ = server.Exec(ctx, `DROP ROLE IF EXISTS `+pgx.Identifier{r}.Sanitize())
			}
		})
		t.Run("", func(t *testing.T) {
			pool, admin := at.New(t, env)
			limit := func(role string) (s string) {
				t.Helper()
				if err := admin.QueryRow(ctx, `SELECT coalesce(array_to_string(rolconfig, ','), '') FROM pg_roles WHERE rolname = $1 AND NOT rolcanlogin`, role).Scan(&s); err != nil {
					t.Fatal(role, err)
				}
				return s
			}
			exec(t, admin, apiRoles(t, user, issuer))
			for _, r := range []string{user, issuer} {
				if got := limit(r); got != "statement_timeout=10s" {
					t.Errorf("%s: %q", r, got)
				}
			}
			exec(t, admin, `ALTER ROLE `+user+` SET statement_timeout = '3s'`)
			exec(t, admin, apiRoles(t, user, issuer))
			if got := limit(user); got != "statement_timeout=3s" {
				t.Errorf("the owner's own limit is gone: %q", got)
			}

			job := deskJob(intp(1))
			job.UserRole = user
			mustRun(t, pool, job)
			if res := attackDesk(t, pool, 1); len(res.Findings) > 0 {
				t.Error(show(res.Findings))
			}
			// Now everything as the issuer's role; what compares the rules with
			// those for that name says "anybody", and is not about it.
			exec(t, admin, `GRANT `+pgx.Identifier{issuer}.Sanitize()+` TO `+at.Owner+` WITH INHERIT FALSE`)
			exec(t, pool, `UPDATE scalars_api.settings SET user_role = $1`, issuer)
			for _, f := range attackDesk(t, pool, 1).Findings {
				if f.Role != "anybody" {
					t.Errorf("%+v", f)
				}
			}
		})
	})
}

// note is a model whose access changes in version 2, after a backfill of
// another one; a program goes on writing meanwhile.
func noteBundle() []byte {
	const prio = `"domain":"crm","model":"customer","name":"prio","definition":"int32","index":1`
	const note = `"target":{"level":"model","domain":"crm","model":"note"},"key":"access"`
	return bundletest.Make("p",
		[2]string{`[{"kind":"set_db","target":{"level":"project"},"key":"access","to":"workspace"},{"kind":"add_domain","name":"crm","contents":{"customer":{"n":"string"},"note":{"text":"string"}}}]`,
			`[{"kind":"remove_domain","name":"crm","contents":{"customer":{"n":"string"},"note":{"text":"string"}}},{"kind":"set_db","target":{"level":"project"},"key":"access","from":"workspace"}]`},
		[2]string{`[{"kind":"add_field",` + prio + `,"backfill":3},{"kind":"set_db",` + note + `,"to":"shared"}]`,
			`[{"kind":"set_db",` + note + `,"from":"shared"},{"kind":"remove_field",` + prio + `}]`})
}

func TestAccessChangeWhileTheAppWrites(t *testing.T) {
	const late = `INSERT INTO crm_note (workspace_id, id, text) SELECT id, '01890a5d-ac96-774b-bcce-000000000001', 'secret' FROM scalars_access.workspaces`
	ctx := context.Background()
	start := func(t *testing.T, env string) (*pgxpool.Pool, scalarsdb.Job) {
		pool, _ := at.New(t, env)
		job := apply(noteBundle(), nil)
		job.UserRole, job.Issuer, job.Audience, job.ConfirmDestroy = at.User, at.Iss, at.Aud, true
		first := job
		first.To = intp(1)
		mustRun(t, pool, first)
		if _, err := at.By("ann", "").Exec(pool, `SELECT scalars_access.create_org('A')`); err != nil {
			t.Fatal(err)
		}
		exec(t, pool, `INSERT INTO crm_customer (workspace_id, id, n) SELECT id, id, 'x' FROM scalars_access.workspaces`)
		return pool, job
	}
	refused := func(t *testing.T, pool *pgxpool.Pool, job scalarsdb.Job) {
		t.Helper()
		if _, err := run(t, pool, job); codeOf(err) != scalarsdb.AccessNeedsEmptyTable {
			t.Errorf("want access_needs_empty_table, got %v", err)
		}
		if got, err := at.By("bob", "").One(pool, `SELECT text FROM crm_note`); got != "" {
			t.Errorf("another org reads %q, %v", got, err)
		}
		exec(t, pool, `DELETE FROM crm_note`)
		job.OnEvent = nil
		mustRun(t, pool, job)
	}
	onBoth(t, func(t *testing.T, env string) {
		t.Run("in the backfill", func(t *testing.T) {
			pool, job := start(t, env)
			job.OnEvent = func(e scalarsdb.Event) {
				if e.Kind == scalarsdb.BackfillProgress {
					exec(t, pool, late)
				}
			}
			refused(t, pool, job)
		})
		t.Run("while it is partial", func(t *testing.T) {
			pool, job := start(t, env)
			stopped, cancel := context.WithCancel(ctx)
			defer cancel()
			half := job
			half.OnEvent = func(e scalarsdb.Event) {
				if e.Kind == scalarsdb.BackfillProgress {
					cancel()
				}
			}
			if _, err := scalarsdb.Run(stopped, half, pool); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			exec(t, pool, late)
			refused(t, pool, job)
		})
		t.Run("rolling back, after the first look", func(t *testing.T) {
			pool, job := start(t, env)
			mustRun(t, pool, job)
			cfg := pool.Config().Copy()
			cfg.ConnConfig.Tracer = &afterLook{func() {
				exec(t, pool, `INSERT INTO crm_note (id, text) VALUES ('01890a5d-ac96-774b-bcce-000000000001', 'x')`)
			}}
			traced, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer traced.Close()
			back := scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: job.Bundle, To: intp(1), ConfirmDestroy: true}
			if _, err := run(t, traced, back); codeOf(err) != scalarsdb.AccessNeedsEmptyTable {
				t.Errorf("want access_needs_empty_table, got %v", err)
			}
		})
	})
}

// afterLook does something once a run has looked for rows for the first time.
type afterLook struct{ do func() }

func (a *afterLook) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, a, strings.Contains(q.SQL, `SELECT EXISTS (SELECT FROM "crm_note")`))
}

func (a *afterLook) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if ctx.Value(a) == true && a.do != nil {
		do := a.do
		a.do = nil
		do()
	}
}

// What a role had, or was kept from, in a domain that goes: a later one of
// the same name starts closed for it.
func TestOldNamesStartClosed(t *testing.T) {
	const on = `{"kind":"set_db","target":{"level":"project"},"key":"access","%s":"workspace"}`
	const domain = `{"kind":"%s_domain","name":"%s","contents":%s}`
	const wage = `{"wage":{"n":"string"}}`
	ctx := context.Background()
	onBoth(t, func(t *testing.T, env string) {
		start := func(t *testing.T, raw []byte, roles, to string) (*pgxpool.Pool, scalarsdb.Job, at.Request) {
			pool, _ := at.New(t, env)
			job := apply(raw, nil)
			job.UserRole, job.Issuer, job.Audience, job.ConfirmDestroy = at.User, at.Iss, at.Aud, true
			first := job
			first.To = intp(int(to[0] - '0'))
			mustRun(t, pool, first)
			if _, err := scalarsdb.ApplyRoles(ctx, rolesOf(roles), false, pool); err != nil {
				t.Fatal(err)
			}
			if _, err := at.By("ann", "").Exec(pool, `SELECT scalars_access.create_org('A')`); err != nil {
				t.Fatal(err)
			}
			var ws string
			if err := pool.QueryRow(ctx, `UPDATE scalars_access.members SET roles = '{r}' RETURNING workspace_id`).Scan(&ws); err != nil {
				t.Fatal(err)
			}
			return pool, job, at.By("ann", ws)
		}
		closed := func(t *testing.T, pool *pgxpool.Pool, ann at.Request) {
			t.Helper()
			if _, err := ann.Exec(pool, `SELECT FROM hr_wage`); at.Code(err) != "PT403 not_allowed" {
				t.Errorf("want not_allowed, got %v", err)
			}
		}
		v1 := [2]string{"[" + fmt.Sprintf(on, "to") + "," + fmt.Sprintf(domain, "add", "a", `{"m":{"n":"string"}}`) + "," + fmt.Sprintf(domain, "add", "hr", `{"pay":{"n":"string"}}`) + "]",
			"[" + fmt.Sprintf(domain, "remove", "hr", `{"pay":{"n":"string"}}`) + "," + fmt.Sprintf(domain, "remove", "a", `{"m":{"n":"string"}}`) + "," + fmt.Sprintf(on, "from") + "]"}
		model := func(kind, name string) string {
			return `[{"kind":"` + kind + `_model","domain":"hr","name":"` + name + `","definition":{"n":"string"},"index":0}]`
		}
		t.Run("removed when it was empty, and made again", func(t *testing.T) {
			raw := bundletest.Make("p", v1,
				[2]string{model("remove", "pay"), model("add", "pay")},
				[2]string{"[" + fmt.Sprintf(domain, "remove", "hr", `{}`) + "]", "[" + fmt.Sprintf(domain, "add", "hr", `{}`) + "]"},
				[2]string{"[" + fmt.Sprintf(domain, "add", "hr", wage) + "]", "[" + fmt.Sprintf(domain, "remove", "hr", wage) + "]"})
			pool, job, ann := start(t, raw, `{"r":{"hr:*":"full"}}`, "1")
			mustRun(t, pool, job)
			closed(t, pool, ann)
		})
		t.Run("renamed when it was empty", func(t *testing.T) {
			raw := bundletest.Make("p", v1,
				[2]string{model("remove", "pay"), model("add", "pay")},
				[2]string{`[{"kind":"rename_domain","from":"hr","to":"old","rewrites":[]}]`, `[{"kind":"rename_domain","from":"old","to":"hr","rewrites":[],"reversed":true}]`},
				[2]string{"[" + fmt.Sprintf(domain, "add", "hr", wage) + "]", "[" + fmt.Sprintf(domain, "remove", "hr", wage) + "]"})
			pool, job, ann := start(t, raw, `{"r":{"hr:*":"full"}}`, "1")
			mustRun(t, pool, job)
			closed(t, pool, ann)
		})
		t.Run("rolled back and applied again", func(t *testing.T) {
			raw := bundletest.Make("p",
				[2]string{"[" + fmt.Sprintf(on, "to") + "," + fmt.Sprintf(domain, "add", "a", `{"m":{"n":"string"}}`) + "]", "[" + fmt.Sprintf(domain, "remove", "a", `{"m":{"n":"string"}}`) + "," + fmt.Sprintf(on, "from") + "]"},
				[2]string{"[" + fmt.Sprintf(domain, "add", "hr", wage) + "]", "[" + fmt.Sprintf(domain, "remove", "hr", wage) + "]"})
			for _, roles := range []string{`{"r":{"*":"full","hr:*":"none"}}`, `{"r":{"*":"full","hr:wage":{"add":"all"}}}`} {
				pool, job, ann := start(t, raw, roles, "2")
				closed(t, pool, ann)
				mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(1), ConfirmDestroy: true})
				mustRun(t, pool, job)
				closed(t, pool, ann)
			}
		})
		t.Run("a name with an old line is taken by a rename", func(t *testing.T) {
			raw := bundletest.Make("p", v1,
				[2]string{model("remove", "pay"), model("add", "pay")},
				[2]string{model("add", "x"), model("remove", "x")},
				[2]string{`[{"kind":"rename_model","domain":"hr","from":"x","to":"pay","rewrites":[]}]`, `[{"kind":"rename_model","domain":"hr","from":"pay","to":"x","rewrites":[],"reversed":true}]`})
			pool, job, _ := start(t, raw, `{"r":{"hr:pay":"full"}}`, "1")
			job.To = intp(3)
			mustRun(t, pool, job)
			exec(t, pool, `INSERT INTO scalars_api.rights VALUES ('r', 'hr:x', '{read}')`)
			job.To = nil
			mustRun(t, pool, job)
			if got := rightsIn(t, pool); got != "r|r hr:pay {read}" {
				t.Error(got)
			}
		})
	})
}

// What is the same in every app is brought up to date also when the bundle
// has nothing new.
func TestApplyBringsAccessUpToDate(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		job := deskJob(intp(1))
		mustRun(t, pool, job)
		exec(t, pool, `CREATE OR REPLACE FUNCTION scalars_api.signed_in() RETURNS text LANGUAGE sql AS 'SELECT ''old''::text'; UPDATE scalars_api.settings SET version = 1`)
		mustRun(t, pool, job)
		noDrift(t, pool, bundletest.Desk())
	})
}

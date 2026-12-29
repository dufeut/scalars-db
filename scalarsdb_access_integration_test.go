//go:build integration

package scalarsdb_test

import (
	"context"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/access"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/dufeut/scalars-db/internal/testdb"
	"github.com/jackc/pgx/v5"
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

func TestAPIRolesSQLRunsTwice(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		_, admin := at.New(t, env)
		exec(t, admin, scalarsdb.APIRolesSQL(at.User, at.Owner))
	})
}

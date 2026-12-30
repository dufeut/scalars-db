//go:build integration

package scalarsdb_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/access"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/dufeut/scalars-db/internal/history"
	"github.com/dufeut/scalars-db/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

func rolesOf(roles string) []byte {
	return []byte(`{"format":"scalars-roles/1","roles":` + roles + `}`)
}

func rightsIn(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(context.Background(), `SELECT coalesce((SELECT string_agg(role, ' ' ORDER BY role) FROM scalars_api.roles), '') || '|' ||
		coalesce((SELECT string_agg(role || ' ' || model || ' ' || actions::text || CASE WHEN linked THEN ' linked' ELSE '' END || CASE WHEN own <> '{}' THEN ' own ' || own::text ELSE '' END, '; ' ORDER BY role, model COLLATE "C") FROM scalars_api.rights), '')`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestApplyRoles(t *testing.T) {
	ctx := context.Background()
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		if _, err := scalarsdb.ApplyRoles(ctx, rolesOf(`{}`), false, pool); codeOf(err) != scalarsdb.APINotPrepared {
			t.Errorf("without access rules: %v", err)
		}
		mustRun(t, pool, deskJob(intp(1)))
		do := func(roles string, check bool) *scalarsdb.RolesResult {
			t.Helper()
			res, err := scalarsdb.ApplyRoles(ctx, rolesOf(roles), check, pool)
			if err != nil {
				t.Fatalf("%s: %v", roles, err)
			}
			return res
		}
		const first = `{"sales":{"crm:*":"write"},"agent":{"desk:ticket":"full","$members":"read"},"none":{}}`
		res := do(first, true)
		if rightsIn(t, pool) != "|" {
			t.Errorf("--check wrote %s", rightsIn(t, pool))
		}
		if len(res.Changes) != 6 || !slices.Equal(res.Unreached, []string{"desk:tag"}) {
			t.Errorf("changes %q, unreached %q", res.Changes, res.Unreached)
		}
		do(first, false)
		const want = "agent none sales|agent $members {read}; agent desk:ticket {read,add,change,delete}; sales crm:* {read,add,change}"
		if got := rightsIn(t, pool); got != want {
			t.Errorf("rights %s", got)
		}
		if res := do(first, false); len(res.Changes) != 0 {
			t.Errorf("a second time: %q", res.Changes)
		}
		res = do(`{"sales":{"crm:*":"read"},"agent":{"desk:ticket":"full"},"none":{},"new":{"*":"read"}}`, false)
		if text := strings.Join(res.Changes, "\n"); len(res.Changes) != 4 || !strings.Contains(text, "crm:*") || !strings.Contains(text, "$members") || len(res.Unreached) != 0 {
			t.Errorf("changes %q, unreached %q", res.Changes, res.Unreached)
		}

		res = do(`{"sales":{"crm:*":{"read":"all","add":"all","change":"own"}},"agent":{"desk:ticket":"full"},"none":{},"new":{"*":"read"}}`, false)
		if !slices.Equal(res.Changes, []string{"sales: change crm:* from read to read, add, change (own)"}) || !strings.Contains(rightsIn(t, pool), "sales crm:* {read,add,change} own {change}") {
			t.Errorf("changes %q, rights %s", res.Changes, rightsIn(t, pool))
		}
		if res = do(`{"sales":{"crm:*":"write"},"agent":{"desk:ticket":"full"},"none":{},"new":{"*":"read"}}`, true); len(res.Changes) != 1 {
			t.Errorf("only whose rows changed: %q", res.Changes)
		}

		rest := `,"agent":{"desk:ticket":"full"},"none":{},"new":{"*":"read"}}`
		do(`{"sales":{"crm:*":{"read":"own"}}`+rest, false)
		if res = do(`{"sales":{"crm:*":{"read":"linked"}}`+rest, false); !slices.Equal(res.Changes, []string{"sales: change crm:* from read (own) to read (linked)"}) || !strings.Contains(rightsIn(t, pool), "sales crm:* {read} linked own {read}") {
			t.Errorf("changes %q, rights %s", res.Changes, rightsIn(t, pool))
		}

		before := rightsIn(t, pool)
		refuse := func(what, roles string, code scalarsdb.Code, say string) {
			t.Helper()
			for _, check := range []bool{true, false} {
				if _, err := scalarsdb.ApplyRoles(ctx, rolesOf(roles), check, pool); codeOf(err) != code || !strings.Contains(err.Error(), say) {
					t.Errorf("%s: %v, want %s with %q", what, err, code, say)
				}
			}
			if rightsIn(t, pool) != before {
				t.Errorf("%s: something was written", what)
			}
		}
		refuse("a model there isn't", `{"sales":{"crm:custommer":"read"}}`, scalarsdb.InvalidRoles, "crm:custommer")
		refuse("a domain there isn't", `{"sales":{"shop:*":"read"}}`, scalarsdb.InvalidRoles, "shop:*")
		refuse("a private model", `{"sales":{"ops:vault":"read"}}`, scalarsdb.InvalidRoles, "private")
		refuse("a shared model", `{"sales":{"ref:nation":"read"}}`, scalarsdb.InvalidRoles, "shared")
		refuse("a bad file", `{"owner":{}}`, scalarsdb.InvalidRoles, "owner")

		var ws string
		if err := pool.QueryRow(ctx, `WITH o AS (INSERT INTO scalars_access.orgs (name) VALUES ('A') RETURNING id),
			w AS (INSERT INTO scalars_access.workspaces (org_id, name) SELECT id, 'A' FROM o RETURNING id) SELECT id FROM w`).Scan(&ws); err != nil {
			t.Fatal(err)
		}
		exec(t, pool, `INSERT INTO scalars_access.org_members SELECT id, p, 'owner' FROM scalars_access.orgs, unnest('{ann,bob}'::text[]) p`)
		exec(t, pool, `INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES ($1, 'ann', '{sales}'), ($1, 'bob', '{new,sales}')`, ws)
		refuse("a role people have", `{"new":{}}`, scalarsdb.RoleInUse, `"sales" (2 people)`)
		_, err := scalarsdb.ApplyRoles(ctx, rolesOf(`{"new":{}}`), false, pool)
		for _, who := range []string{"ann", "bob"} {
			if strings.Contains(fmt.Sprint(err), who) {
				t.Errorf("the message names somebody: %v", err)
			}
		}
		if got := do(`{"new":{},"sales":{}}`, false); len(got.Changes) == 0 || rightsIn(t, pool) != "new sales|" {
			t.Errorf("roles without rights: %s", rightsIn(t, pool))
		}
	})
}

// roles waits for a running apply, as they write the same tables.
func TestRolesTakesTheLock(t *testing.T) {
	ctx := context.Background()
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		mustRun(t, pool, deskJob(intp(1)))
		_, release, err := history.Lock(ctx, pool, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		short, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
		defer cancel()
		if _, err := scalarsdb.ApplyRoles(short, rolesOf(`{}`), false, pool); err == nil {
			t.Error("it ran beside another run")
		}
		if _, err := scalarsdb.ApplyRoles(ctx, rolesOf(`{}`), true, pool); err != nil {
			t.Errorf("--check needs no lock: %v", err)
		}
		release()
		if _, err := scalarsdb.ApplyRoles(ctx, rolesOf(`{}`), false, pool); err != nil {
			t.Error(err)
		}
	})
}

func TestRolesWithoutHistory(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		if _, err := scalarsdb.ApplyRoles(context.Background(), rolesOf(`{}`), true, testdb.New(t, env)); codeOf(err) != scalarsdb.APINotPrepared {
			t.Errorf("an empty database: %v", err)
		}
	})
}

// The database and Roles agree on who reads by what links to a row, and nobody
// gives more than they have: own, then linked, then all.
func TestLinkedRights(t *testing.T) {
	ctx := context.Background()
	const file = `{"l":{"*":{"read":"linked"},"$members":"full"},"o":{"*":{"read":"own"},"$members":"full"},"a":{"*":"read","$members":"full"},"near":{"*":{"read":"linked"},"desk:ticket":{"read":"own"}},"n":{}}`
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		mustRun(t, pool, deskJob(intp(1)))
		if _, err := scalarsdb.ApplyRoles(ctx, rolesOf(file), false, pool); err != nil {
			t.Fatal(err)
		}
		roles, err := access.ParseRoles(rolesOf(file))
		if err != nil {
			t.Fatal(err)
		}
		var ws string
		if err := pool.QueryRow(ctx, `WITH o AS (INSERT INTO scalars_access.orgs (name) VALUES ('A') RETURNING id) INSERT INTO scalars_access.workspaces (org_id, name) SELECT id, 'A' FROM o RETURNING id`).Scan(&ws); err != nil {
			t.Fatal(err)
		}
		exec(t, pool, `INSERT INTO scalars_access.org_members SELECT id, 'ann', 'member' FROM scalars_access.orgs`)
		exec(t, pool, `INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES ($1, 'ann', '{}')`, ws)
		as := func(owner bool, has []string, sql string, args ...any) (yes bool) {
			t.Helper()
			exec(t, pool, `UPDATE scalars_access.members SET roles = $1`, has)
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			if err := at.By("ann", ws).Set(ctx, tx); err != nil {
				t.Fatal(err)
			}
			if owner {
				if _, err := tx.Exec(ctx, `RESET ROLE`); err != nil {
					t.Fatal(err)
				}
			}
			if err := tx.QueryRow(ctx, sql, args...).Scan(&yes); err != nil {
				t.Fatal(err)
			}
			return yes
		}
		for _, has := range [][]string{{"l"}, {"l", "o"}, {"l", "a"}, {"l", "owner"}, {"o"}, {"a"}, {"n"}, {"near"}} {
			for _, model := range []string{"desk:ticket", "desk:tag"} {
				if got, want := as(false, has, `SELECT scalars_api.reads_linked($1)`, model), roles.Linked(has, model); got != want {
					t.Errorf("%v, %s: %v, want %v", has, model, got, want)
				}
			}
		}
		for i, has := range []string{"o", "l", "a"} {
			for j, gives := range []string{"o", "l", "a"} {
				if got := as(true, []string{has}, `SELECT scalars_api.may_give($1, $2)`, ws, []string{gives}); got != (j <= i) {
					t.Errorf("%s gives %s: %v", has, gives, got)
				}
			}
		}

		exec(t, pool, `ALTER TABLE scalars_api.rights DROP COLUMN linked`)
		if _, err := scalarsdb.ApplyRoles(ctx, rolesOf(file), true, pool); codeOf(err) != scalarsdb.APINotPrepared {
			t.Errorf("a database of an earlier build: %v", err)
		}
	})
}

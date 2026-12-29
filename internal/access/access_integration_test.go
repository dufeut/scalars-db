//go:build integration

package access_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dufeut/scalars-db/internal/access"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	noSignIn    = "PT401 sign_in"
	noWorkspace = "PT400 choose_workspace"
	notInIt     = "PT403 not_allowed_in_workspace"
	notAllowed  = "PT403 not_allowed"
	needsOwner  = "PT409 org_needs_owner"
	byRules     = "42501" // Postgres: a row rule, or no right
)

var ctx = context.Background()

func servers(t *testing.T, f func(t *testing.T, pool *pgxpool.Pool)) {
	for name, env := range map[string]string{"pg16": "SCALARS_DB_TEST_URL", "pg18": "SCALARS_DB_TEST_URL_18"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pool, _ := at.New(t, env)
			install(t, pool)
			f(t, pool)
		})
	}
}

func install(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := access.Install(ctx, tx, at.Settings); err != nil {
			return err
		}
		// Roles as the command roles writes them.
		_, err := tx.Exec(ctx, `INSERT INTO scalars_api.models VALUES ('sales:customer', 'workspace'), ('sales:invoice', 'workspace'), ('hr:wage', 'workspace');
			INSERT INTO scalars_api.roles VALUES ('all'), ('sales'), ('reader'), ('hr'), ('mixed'), ('empty');
			INSERT INTO scalars_api.rights VALUES
				('all', '*', '{read,add,change,delete}'),
				('sales', 'sales:*', '{read,add,change}'), ('sales', 'sales:invoice', '{read}'),
				('reader', '*', '{read}'),
				('hr', 'hr:*', '{read,add,change,delete}'), ('hr', '$members', '{read,add,change,delete}'),
				('mixed', '*', '{read,add,change,delete}'), ('mixed', 'hr:*', '{}'), ('mixed', '$workspace', '{read,change}')`)
		return err
	})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
}

func own(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(ctx, sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func text(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(ctx, sql, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return s
}

// org makes one as the person and returns it and its first workspace.
func org(t *testing.T, pool *pgxpool.Pool, who, name string) (string, string) {
	t.Helper()
	v, err := at.By(who, "").One(pool, `SELECT org_id || ' ' || workspace_id FROM scalars_access.create_org($1)`, name)
	if err != nil {
		t.Fatalf("create_org: %v", err)
	}
	o, w, _ := strings.Cut(v, " ")
	return o, w
}

func want(t *testing.T, what string, err error, code string) {
	t.Helper()
	if got := at.Code(err); got != code {
		t.Errorf("%s: got %q, want %q (%v)", what, got, code, err)
	}
}

func TestSub(t *testing.T) {
	servers(t, func(t *testing.T, pool *pgxpool.Pool) {
		c := func(iss, aud, sub string) string {
			return `{"iss":` + iss + `,"aud":` + aud + `,"sub":` + sub + ends(time.Hour)
		}
		iss, aud := `"`+at.Iss+`"`, `"`+at.Aud+`"`
		good := `{"iss":` + iss + `,"aud":` + aud + `,"sub":"ann"`
		for name, claims := range map[string]string{
			"text": c(iss, aud, `"ann"`),
			"list": c(iss, `["other",`+aud+`]`, `"ann"`),
			"ended just now, by a clock that is behind": good + ends(-30*time.Second),
			"more claims": `{"role":"postgres",` + c(iss, aud, `"ann"`)[1:],
		} {
			got, err := at.Request{Claims: claims}.One(pool, `SELECT scalars_api.sub()`)
			if err != nil || got != "ann" {
				t.Errorf("%s: %q, %v", name, got, err)
			}
		}
		for name, claims := range map[string]string{
			"none": "", "not JSON": "{", "a list": "[]", "null": "null",
			"no sub":          `{"iss":` + iss + `,"aud":` + aud + ends(time.Hour),
			"empty sub":       c(iss, aud, `""`),
			"a number as sub": c(iss, aud, `7`),
			"long sub":        c(iss, aud, `"`+strings.Repeat("a", 256)+`"`),
			"no issuer":       `{"aud":` + aud + `,"sub":"ann"` + ends(time.Hour),
			"other issuer":    c(`"https://evil.test"`, aud, `"ann"`),
			"issuer as list":  c(`[`+iss+`]`, aud, `"ann"`),
			"no audience":     `{"iss":` + iss + `,"sub":"ann"` + ends(time.Hour),
			"other audience":  c(iss, `"other"`, `"ann"`),
			"other audiences": c(iss, `["other"]`, `"ann"`),
			"no end":          good + `}`,
			"end as text":     good + `,"exp":"9999999999"}`,
			"end as null":     good + `,"exp":null}`,
			"ended":           good + ends(-61*time.Second),
			"empty audiences": c(iss, `[]`, `"ann"`),
			"audience as key": c(iss, `{`+aud+`:1}`, `"ann"`),
		} {
			_, err := at.Request{Claims: claims}.One(pool, `SELECT scalars_api.sub()`)
			want(t, name, err, noSignIn)
		}
	})
}

func TestWorkspaceAndCan(t *testing.T) {
	servers(t, func(t *testing.T, pool *pgxpool.Pool) {
		o, w := org(t, pool, "ann", "A")
		_, other := org(t, pool, "eve", "E")
		own(t, pool, `INSERT INTO scalars_access.org_members SELECT $1, p, 'member' FROM unnest('{sam,ray,hal,max,two,nil}'::text[]) p`, o)
		own(t, pool, `INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES
			($1,'sam','{sales}'), ($1,'ray','{reader}'), ($1,'hal','{hr}'), ($1,'max','{mixed}'), ($1,'two','{sales,hr}'), ($1,'nil','{}')`, w)

		ws := func(r at.Request) error {
			got, err := r.One(pool, `SELECT scalars_api.workspace()`)
			if err == nil && got != w {
				t.Errorf("workspace %s, want %s", got, w)
			}
			return err
		}
		want(t, "a member", ws(at.By("sam", w)), "")
		want(t, "in capitals", ws(at.By("sam", strings.ToUpper(w))), "")
		want(t, "no header", ws(at.By("sam", "")), noWorkspace)
		want(t, "headers without it", ws(at.Request{Claims: at.Claims("sam"), Headers: `{"accept":"*"}`}), noWorkspace)
		want(t, "not an id", ws(at.By("sam", "1; DROP")), noWorkspace)
		want(t, "an id and more", ws(at.By("sam", w+", "+other)), noWorkspace)
		want(t, "another's", ws(at.By("sam", other)), notInIt)
		want(t, "none such", ws(at.By("sam", "00000000-0000-7000-8000-000000000000")), notInIt)
		want(t, "nobody", ws(at.Request{Headers: `{"x-workspace-id":"` + w + `"}`}), noSignIn)

		for _, c := range []struct{ who, model, may string }{
			{"ann", "sales:invoice", "read add change delete"}, {"ann", "$members", "read add change delete"},
			{"sam", "sales:customer", "read add change"}, {"sam", "sales:invoice", "read"}, {"sam", "hr:wage", ""}, {"sam", "$members", ""},
			{"ray", "hr:wage", "read"}, {"ray", "$members", ""}, {"ray", "$workspace", ""},
			{"hal", "hr:wage", "read add change delete"}, {"hal", "sales:customer", ""}, {"hal", "$members", "read add change delete"},
			{"max", "sales:customer", "read add change delete"}, {"max", "hr:wage", ""}, {"max", "$workspace", "read change"},
			{"two", "sales:customer", "read add change"}, {"two", "hr:wage", "read add change delete"},
			{"nil", "sales:customer", ""}, {"sam", "sales:unknown", "read add change"}, {"hal", "gone:model", ""},
		} {
			for _, action := range []string{"read", "add", "change", "delete"} {
				_, err := at.By(c.who, w).One(pool, `SELECT scalars_api.can($1, $2)`, c.model, action)
				code := notAllowed
				if strings.Contains(c.may, action) {
					code = ""
				}
				want(t, c.who+" "+action+" "+c.model, err, code)
			}
		}
	})
}

func TestCreateOrg(t *testing.T) {
	servers(t, func(t *testing.T, pool *pgxpool.Pool) {
		o, w := org(t, pool, "ann", "Ann's")
		if got := text(t, pool, `SELECT string_agg(o.name || '|' || w.name || '|' || om.role || '|' || m.roles::text || '|' || m.user_id, ',')
			FROM scalars_access.orgs o JOIN scalars_access.workspaces w ON w.org_id = o.id JOIN scalars_access.org_members om ON om.org_id = o.id
			JOIN scalars_access.members m ON m.workspace_id = w.id WHERE o.id = $1 AND w.id = $2`, o, w); got != "Ann's|Ann's|owner|{owner}|ann" {
			t.Errorf("made %s", got)
		}
		v7 := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
		if !v7.MatchString(o) || !v7.MatchString(w) {
			t.Errorf("ids %s, %s", o, w)
		}
		var ms int64
		fmt.Sscanf(strings.ReplaceAll(o, "-", "")[:12], "%x", &ms)
		if d := time.Since(time.UnixMilli(ms)); d < -time.Minute || d > time.Minute {
			t.Errorf("the id's time is %v away", d)
		}
		for name, long := range map[string]string{"empty": "", "spaces": "  ", "long": strings.Repeat("x", 201)} {
			_, err := at.By("ann", "").Exec(pool, `SELECT scalars_access.create_org($1)`, long)
			want(t, name, err, "23514")
		}
		_, err := at.Request{}.Exec(pool, `SELECT scalars_access.create_org('x')`)
		want(t, "nobody", err, noSignIn)

		two, err := at.By("ann", "").One(pool, `SELECT scalars_access.create_workspace($1, 'Second')`, o)
		want(t, "a second workspace", err, "")
		_, err = at.By("ann", two).One(pool, `SELECT scalars_api.can('$workspace', 'change')`)
		want(t, "who makes it owns it", err, "")
		_, err = at.By("eve", "").Exec(pool, `SELECT scalars_access.create_workspace($1, 'x')`, o)
		want(t, "in another's org", err, notAllowed)
		_, err = at.By("eve", "").Exec(pool, `SELECT scalars_access.create_workspace($1, 'x')`, w)
		want(t, "in no org", err, notAllowed)
	})
}

// Every cell of the table in the design: who sees, adds, changes and removes.
func TestPlatformTables(t *testing.T) {
	servers(t, func(t *testing.T, pool *pgxpool.Pool) {
		o, w := org(t, pool, "owner", "A")
		eo, ew := org(t, pool, "eve", "E")
		w2, err := at.By("owner", "").One(pool, `SELECT scalars_access.create_workspace($1, 'Second')`, o)
		want(t, "second workspace", err, "")
		// lead owns workspace w without managing the org; hal has $members in w.
		own(t, pool, `INSERT INTO scalars_access.org_members VALUES ($1,'admin','admin'), ($1,'lead','member'), ($1,'hal','member'),
			($1,'ray','member'), ($1,'max','member'), ($1,'out','member'), ($1,'new','member')`, o)
		own(t, pool, `INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES ($1,'lead','{owner}'), ($1,'hal','{hr}'), ($1,'ray','{reader}'), ($1,'max','{mixed}')`, w)

		// Reading, without choosing a workspace.
		for who, sees := range map[string]string{ // orgs, org members, workspaces, members
			"owner": "1 8 2 6", "admin": "1 8 2 6", "lead": "1 8 1 5", "ray": "1 8 1 5", "out": "1 8 0 0", "eve": "1 1 1 1", "stranger": "0 0 0 0",
		} {
			got, err := at.By(who, "").One(pool, `SELECT (SELECT count(*) FROM scalars_access.orgs) || ' ' || (SELECT count(*) FROM scalars_access.org_members)
				|| ' ' || (SELECT count(*) FROM scalars_access.workspaces) || ' ' || (SELECT count(*) FROM scalars_access.members)`)
			if err != nil || got != sees {
				t.Errorf("%s sees %q, want %q (%v)", who, got, sees, err)
			}
		}
		_, err = at.Request{}.Exec(pool, `SELECT * FROM scalars_access.orgs`)
		want(t, "nobody reads", err, noSignIn)

		// Each try is undone, so that they don't depend on each other. rows is
		// how many it must touch when it is let through.
		try := func(name, who, sql string, code string, rows int64, args ...any) {
			t.Helper()
			for _, returning := range []string{"", " RETURNING *"} {
				tx, err := pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if err := at.By(who, "").Set(ctx, tx); err != nil {
					t.Fatal(err)
				}
				tag, err := tx.Exec(ctx, sql+returning, args...)
				if got := at.Code(err); got != code {
					t.Errorf("%s, as %s%s: got %q, want %q (%v)", name, who, returning, got, code, err)
				} else if err == nil && tag.RowsAffected() != rows {
					t.Errorf("%s, as %s%s: %d rows, want %d", name, who, returning, tag.RowsAffected(), rows)
				}
				_ = tx.Rollback(ctx)
			}
		}
		const (
			addOrg = `INSERT INTO scalars_access.org_members (org_id, user_id, role) VALUES ($1, $2, $3)`
			setOrg = `UPDATE scalars_access.org_members SET role = $3 WHERE org_id = $1 AND user_id = $2`
			delOrg = `DELETE FROM scalars_access.org_members WHERE org_id = $1 AND user_id = $2`
			add    = `INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES ($1, $2, $3)`
			set    = `UPDATE scalars_access.members SET roles = $3 WHERE workspace_id = $1 AND user_id = $2`
			del    = `DELETE FROM scalars_access.members WHERE workspace_id = $1 AND user_id = $2`
		)
		// Names of orgs and workspaces.
		for who, n := range map[string]int64{"owner": 1, "admin": 1, "lead": 0, "ray": 0, "eve": 0} {
			try("name of the org", who, `UPDATE scalars_access.orgs SET name = 'N' WHERE id = $1`, "", n, o)
		}
		for who, n := range map[string]int64{"owner": 1, "admin": 1, "lead": 1, "max": 1, "hal": 0, "ray": 0, "eve": 0} {
			try("name of the workspace", who, `UPDATE scalars_access.workspaces SET name = 'N' WHERE id = $1`, "", n, w)
		}
		try("name of one they aren't in", "lead", `UPDATE scalars_access.workspaces SET name = 'N' WHERE id = $1`, "", 0, w2)
		for _, table := range []string{"orgs", "workspaces"} {
			try("delete from "+table, "owner", `DELETE FROM scalars_access.`+table, byRules, 0)
			try("empty "+table, "owner", `UPDATE scalars_access.`+table+` SET id = id`, byRules, 0)
		}
		try("add an org", "owner", `INSERT INTO scalars_access.orgs (name) VALUES ('x')`, byRules, 0)
		try("move a workspace", "owner", `UPDATE scalars_access.workspaces SET org_id = $1`, byRules, 0, eo)
		try("add a workspace", "owner", `INSERT INTO scalars_access.workspaces (org_id, name) VALUES ($1, 'x')`, byRules, 0, o)

		// People of the org.
		for _, c := range []struct {
			name, who, sql, user, role, code string
			rows                             int64
		}{
			{"add a member", "owner", addOrg, "zoe", "member", "", 1},
			{"add a member", "admin", addOrg, "zoe", "member", "", 1},
			{"add an admin", "admin", addOrg, "zoe", "admin", "", 1},
			{"add an owner", "owner", addOrg, "zoe", "owner", "", 1},
			{"add an owner", "admin", addOrg, "zoe", "owner", notAllowed, 0},
			{"add a member", "lead", addOrg, "zoe", "member", notAllowed, 0},
			{"add a member", "eve", addOrg, "zoe", "member", notAllowed, 0},
			{"add oneself", "eve", addOrg, "eve", "owner", notAllowed, 0},
			{"add an unknown role", "owner", addOrg, "zoe", "boss", "23514", 0},
			{"make an owner", "owner", setOrg, "ray", "owner", "", 1},
			{"make an owner", "admin", setOrg, "ray", "owner", notAllowed, 0},
			{"make oneself owner", "admin", setOrg, "admin", "owner", notAllowed, 0},
			{"make an admin", "admin", setOrg, "ray", "admin", "", 1},
			{"make oneself admin", "ray", setOrg, "ray", "admin", "", 0},
			{"lower the owner", "admin", setOrg, "owner", "member", notAllowed, 0},
			{"the last owner steps down", "owner", setOrg, "owner", "admin", needsOwner, 0},
			{"remove", "admin", delOrg, "ray", "", "", 1},
			{"remove", "lead", delOrg, "ray", "", "", 0},
			{"remove", "eve", delOrg, "ray", "", "", 0},
			{"remove the owner", "admin", delOrg, "owner", "", notAllowed, 0},
			{"leave", "ray", delOrg, "ray", "", "", 1},
			{"leave", "admin", delOrg, "admin", "", "", 1},
			{"the last owner leaves", "owner", delOrg, "owner", "", needsOwner, 0},
		} {
			args := []any{o, c.user}
			if c.role != "" {
				args = append(args, c.role)
			}
			try("org: "+c.name, c.who, c.sql, c.code, c.rows, args...)
		}
		try("org: move a person", "owner", `UPDATE scalars_access.org_members SET org_id = $1`, byRules, 0, eo)
		try("org: rename a person", "owner", `UPDATE scalars_access.org_members SET user_id = 'x' WHERE org_id = $1`, byRules, 0, o)

		// People of the workspace.
		for _, c := range []struct {
			name, who, sql, ws, user, roles, code string
			rows                                  int64
		}{
			{"add", "owner", add, w, "new", "{all}", "", 1},
			{"add an owner", "owner", add, w, "new", "{owner}", "", 1},
			{"add oneself elsewhere", "admin", add, w2, "admin", "{owner}", "", 1},
			{"add", "lead", add, w, "new", "{all,sales}", "", 1},
			{"add an owner", "lead", add, w, "new", "{owner}", "", 1},
			{"add with one's own rights", "hal", add, w, "new", "{hr}", "", 1},
			{"add without rights", "hal", add, w, "new", "{}", "", 1},
			{"add with more", "hal", add, w, "new", "{sales}", notAllowed, 0},
			{"add with some more", "hal", add, w, "new", "{hr,reader}", notAllowed, 0},
			{"add an owner", "hal", add, w, "new", "{owner}", notAllowed, 0},
			{"add", "ray", add, w, "new", "{reader}", notAllowed, 0},
			{"add to one they aren't in", "lead", add, w2, "new", "{reader}", notAllowed, 0},
			{"add to another org's", "owner", add, ew, "new", "{reader}", notAllowed, 0},
			{"add to one there isn't", "owner", add, o, "new", "{reader}", notAllowed, 0},
			{"join another org's", "ray", add, ew, "ray", "{reader}", notAllowed, 0},
			{"add who isn't in the org", "owner", add, w, "eve", "{reader}", "23503", 0},
			{"an unknown role", "owner", add, w, "new", "{nope}", "PT400 unknown_role", 0},
			{"a role twice", "owner", add, w, "new", "{all,all}", "PT400 unknown_role", 0},
			{"no role but null", "owner", add, w, "new", "{NULL}", "PT400 unknown_role", 0},
			{"change", "owner", set, w, "ray", "{all}", "", 1},
			{"change", "lead", set, w, "ray", "{all}", "", 1},
			{"give more", "hal", set, w, "ray", "{hr}", notAllowed, 0}, // ray has rights that hal hasn't
			{"lower an owner", "hal", set, w, "lead", "{hr}", notAllowed, 0},
			{"raise oneself", "hal", set, w, "hal", "{all}", notAllowed, 0},
			{"change oneself, but less", "hal", set, w, "hal", "{}", notAllowed, 0},
			{"change oneself, an owner", "lead", set, w, "lead", "{all}", notAllowed, 0},
			{"change", "ray", set, w, "max", "{reader}", "", 0},
			{"change", "eve", set, w, "ray", "{reader}", "", 0},
			{"remove", "admin", del, w, "lead", "", "", 1},
			{"remove", "lead", del, w, "hal", "", "", 1},
			{"remove who has more", "hal", del, w, "ray", "", notAllowed, 0},
			{"remove an owner", "hal", del, w, "lead", "", notAllowed, 0},
			{"remove", "ray", del, w, "max", "", "", 0},
			{"remove", "eve", del, w, "ray", "", "", 0},
			{"leave", "ray", del, w, "ray", "", "", 1},
			{"leave", "lead", del, w, "lead", "", "", 1},
		} {
			args := []any{c.ws, c.user}
			if c.roles != "" {
				args = append(args, c.roles)
			}
			try("workspace: "+c.name, c.who, c.sql, c.code, c.rows, args...)
		}
		try("workspace: write the org", "owner", `INSERT INTO scalars_access.members (workspace_id, user_id, org_id) VALUES ($1,'new',$2)`, byRules, 0, w, eo)
		try("workspace: move a person", "owner", `UPDATE scalars_access.members SET workspace_id = $1 WHERE user_id = 'ray'`, byRules, 0, w2)

		// Leaving the org is leaving its workspaces, but no other org's.
		own(t, pool, `INSERT INTO scalars_access.org_members VALUES ($1,'ray','member')`, eo)
		own(t, pool, `INSERT INTO scalars_access.members (workspace_id, user_id) VALUES ($1,'ray')`, ew)
		if n, err := at.By("ray", "").Exec(pool, delOrg, o, "ray"); n != 1 || err != nil {
			t.Fatalf("leave: %d, %v", n, err)
		}
		if got := text(t, pool, `SELECT string_agg(workspace_id::text, ',') FROM scalars_access.members WHERE user_id = 'ray'`); got != ew {
			t.Errorf("ray is still in %s", got)
		}
	})
}

// Who isn't bound by the rules isn't by the guards either: the owner's login.
func TestOwnersLogin(t *testing.T) {
	servers(t, func(t *testing.T, pool *pgxpool.Pool) {
		o, w := org(t, pool, "ann", "A")
		own(t, pool, `INSERT INTO scalars_access.org_members VALUES ($1,'bob','owner')`, o)
		own(t, pool, `UPDATE scalars_access.members SET roles = '{owner,all}' WHERE workspace_id = $1`, w)
		_, err := pool.Exec(ctx, `UPDATE scalars_access.org_members SET role = 'member' WHERE org_id = $1`, o)
		want(t, "no owner left", err, needsOwner)
		_, err = pool.Exec(ctx, `UPDATE scalars_access.members SET roles = '{nope}' WHERE workspace_id = $1`, w)
		want(t, "unknown role", err, "PT400 unknown_role")
		own(t, pool, `DELETE FROM scalars_access.orgs WHERE id = $1`, o)
		if n := text(t, pool, `SELECT (SELECT count(*) FROM scalars_access.members) + (SELECT count(*) FROM scalars_access.org_members) || ' ' || (SELECT count(*) FROM scalars_api.member_log WHERE action = 'removed')`); n != "0 3" {
			t.Errorf("after deleting the org: people and removals %s", n)
		}
	})
}

func TestTwoOwnersLeaveAtOnce(t *testing.T) {
	servers(t, func(t *testing.T, pool *pgxpool.Pool) {
		for round := range 10 {
			o, _ := org(t, pool, "ann", "A")
			own(t, pool, `INSERT INTO scalars_access.org_members VALUES ($1,'bob','owner')`, o)
			sql := `DELETE FROM scalars_access.org_members WHERE org_id = $1 AND user_id = $2`
			if round%2 == 1 {
				sql = `UPDATE scalars_access.org_members SET role = 'member' WHERE org_id = $1 AND user_id = $2`
			}
			var wg sync.WaitGroup
			codes := make([]string, 2)
			for i, who := range []string{"ann", "bob"} {
				wg.Go(func() {
					_, err := at.By(who, "").Exec(pool, sql, o, who)
					codes[i] = at.Code(err)
				})
			}
			wg.Wait()
			if n := text(t, pool, `SELECT count(*)::text FROM scalars_access.org_members WHERE org_id = $1 AND role = 'owner'`, o); n != "1" {
				t.Fatalf("round %d: %s owners left, answers %q", round, n, codes)
			}
		}
	})
}

func TestMemberLog(t *testing.T) {
	servers(t, func(t *testing.T, pool *pgxpool.Pool) {
		o, w := org(t, pool, "ann", "A")
		ann := at.By("ann", "")
		for _, c := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO scalars_access.org_members (org_id, user_id, role) VALUES ($1,'bob','member')`, []any{o}},
			{`INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES ($1,'bob','{sales}')`, []any{w}},
			{`UPDATE scalars_access.members SET roles = '{sales,hr}' WHERE workspace_id = $1 AND user_id = 'bob'`, []any{w}},
			{`UPDATE scalars_access.members SET roles = '{sales,hr}' WHERE workspace_id = $1 AND user_id = 'bob'`, []any{w}}, // changes nothing
			{`DELETE FROM scalars_access.org_members WHERE org_id = $1 AND user_id = 'bob'`, []any{o}},
		} {
			if _, err := ann.Exec(pool, c.sql, c.args...); err != nil {
				t.Fatalf("%s: %v", c.sql, err)
			}
		}
		own(t, pool, `INSERT INTO scalars_access.org_members VALUES ($1,'cid','admin')`, o)
		got := text(t, pool, `SELECT string_agg(concat_ws(' ', coalesce(by_user, '-'), CASE WHEN workspace_id IS NULL THEN 'org' WHEN workspace_id = $2 THEN 'workspace' END,
			user_id, action, coalesce(before::text, '-'), coalesce(after::text, '-')), E'\n' ORDER BY id) FROM scalars_api.member_log WHERE org_id = $1`, o, w)
		wanted := strings.Join([]string{
			"ann org ann added - {owner}", "ann workspace ann added - {owner}",
			"ann org bob added - {member}", "ann workspace bob added - {sales}", "ann workspace bob changed {sales} {sales,hr}",
			"ann org bob removed {member} -", "ann workspace bob removed {sales,hr} -",
			"- org cid added - {admin}",
		}, "\n")
		sorted := func(s string) string { return strings.Join(sortedLines(s), "\n") }
		if sorted(got) != sorted(wanted) {
			t.Errorf("log:\n%s\nwant:\n%s", got, wanted)
		}
		if n := text(t, pool, `SELECT count(*)::text FROM scalars_api.member_log WHERE by_login IS NULL OR by_login = ''`); n != "0" {
			t.Errorf("%s lines without a login", n)
		}
		for _, table := range []string{"member_log", "rights", "roles", "settings", "models"} {
			for _, sql := range []string{"SELECT FROM scalars_api." + table, "DELETE FROM scalars_api." + table, "INSERT INTO scalars_api." + table + " DEFAULT VALUES"} {
				_, err := ann.Exec(pool, sql)
				want(t, sql, err, byRules)
			}
		}
		for _, f := range []string{"may_give('" + w + "', '{all}')", "allows('{all}', 'x:y', 'read', true)", "actions_of('all', 'x:y', true)"} {
			_, err := ann.Exec(pool, "SELECT scalars_api."+f)
			want(t, f, err, byRules)
		}
	})
}

// Installing again changes nothing, but for the issuer and the audience.
func TestInstallAgain(t *testing.T) {
	servers(t, func(t *testing.T, pool *pgxpool.Pool) {
		o, _ := org(t, pool, "ann", "A")
		if s, err := access.Load(ctx, pool); err != nil || s == nil || s.UserRole != at.User || s.Issuer != at.Iss || s.Audience != at.Aud || s.Source != "local" || s.Version != access.Version {
			t.Fatalf("settings %+v, %v", s, err)
		}
		next := at.Settings
		next.Issuer = "https://next.test"
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return access.Install(ctx, tx, next) }); err != nil {
			t.Fatal(err)
		}
		_, err := at.By("ann", "").One(pool, `SELECT scalars_api.sub()`)
		want(t, "the old issuer", err, noSignIn)
		got, err := at.Request{Claims: `{"iss":"https://next.test","aud":"` + at.Aud + `","sub":"ann"` + ends(time.Hour)}.One(pool, `SELECT id FROM scalars_access.orgs`)
		if err != nil || got != o {
			t.Errorf("the next issuer: %q, %v", got, err)
		}
	})
}

func sortedLines(s string) []string {
	l := strings.Split(s, "\n")
	slices.Sort(l)
	return l
}

// ends is the rest of claims that end so much from now.
func ends(in time.Duration) string { return fmt.Sprintf(`,"exp":%d}`, time.Now().Add(in).Unix()) }

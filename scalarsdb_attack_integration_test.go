//go:build integration

package scalarsdb_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// deskRoles are roles for Desk at a version, under the names its models have there.
func deskRoles(version int) []byte {
	ticket, desk := "desk:case", "desk"
	switch {
	case version == 1:
		ticket = "desk:ticket"
	case version >= 3:
		ticket, desk = "help:case", "help"
	}
	return rolesOf(fmt.Sprintf(`{
		"agent":{"%[2]s:*":"write","crm:*":"read","$members":{"read":"all","add":"all"}},
		"lead":{"*":"full","$members":"full","$workspace":"write"},
		"reporter":{"%[1]s":{"read":"all","add":"all"}},
		"blind":{"crm:customer":{"add":"all"}},
		"asker":{"%[1]s":{"read":"own","add":"all"},"crm:*":{"read":"own","add":"all","change":"own"}},
		"writer":{"*":{"read":"all","add":"all","change":"own","delete":"own"},"$members":"full"},
		"sales":{"*":"read","crm:*":"full","%[1]s":"none"}}`, ticket, desk))
}

func attackDesk(t *testing.T, pool *pgxpool.Pool, version int) *scalarsdb.Result {
	t.Helper()
	res, err := run(t, pool, scalarsdb.Job{Action: scalarsdb.Attack, Bundle: bundletest.Desk(), Roles: deskRoles(version)})
	if err != nil {
		t.Fatalf("attack: %v", err)
	}
	if res.Tried < 1000 && !found(res.Findings, "", "add", "the rest was not tried") {
		t.Errorf("only %d tries", res.Tried)
	}
	return res
}

func show(fs []scalarsdb.Finding) string {
	var b strings.Builder
	for i, f := range fs {
		if i == 25 {
			fmt.Fprintf(&b, "... %d in all", len(fs))
			break
		}
		fmt.Fprintf(&b, "%s: %s %s: %s\n", f.Role, f.Action, f.Table, f.What)
	}
	return b.String()
}

// found: whether something was found about table with an action, "" for any.
func found(fs []scalarsdb.Finding, table, action, what string) bool {
	return slices.ContainsFunc(fs, func(f scalarsdb.Finding) bool {
		return (table == "" || f.Table == table) && (action == "" || f.Action == action) && strings.Contains(f.What, what)
	})
}

// eachTable runs sql for every table of the models, in place of %s.
func eachTable(t *testing.T, pool *pgxpool.Pool, sql string) {
	t.Helper()
	exec(t, pool, `DO $x$ DECLARE t regclass; BEGIN FOR t IN SELECT oid FROM pg_class WHERE relkind = 'r' AND relnamespace = 'public'::regnamespace LOOP
		EXECUTE format($y$`+sql+`$y$, t); END LOOP; END $x$`)
}

var deskWorkspaceTables = []string{"crm_customer", "crm_contact", "crm_customer_sells_in", "desk_ticket", "desk_ticket_tags", "desk_tag"}

func TestAttackFindsAnOpenDatabase(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		mustRun(t, pool, deskJob(intp(1)))
		eachTable(t, pool, `ALTER TABLE %1$s DISABLE ROW LEVEL SECURITY; GRANT ALL ON %1$s TO `+at.User)
		before := contents(t, pool)
		res := attackDesk(t, pool, 1)
		for _, name := range deskWorkspaceTables {
			table := `"public"."` + name + `"`
			for _, action := range []string{"read", "add", "change", "delete", "truncate", "row_rules"} {
				if name == "crm_customer" && action == "delete" { // rows elsewhere hold it back
					continue
				}
				if !found(res.Findings, table, action, "") && !found(res.Findings, name, action, "") {
					t.Errorf("nothing found about %s %s", action, name)
				}
			}
		}
		if after := contents(t, pool); after != before {
			t.Errorf("the attack left something:\n%s\n%s", before, after)
		}
	})
}

// contents is the rows of every table and the state of every sequence.
func contents(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(context.Background(), `SELECT string_agg(c.oid::regclass || ' ' || CASE WHEN c.relkind = 'S'
			THEN (xpath('//x/text()', query_to_xml(format('SELECT last_value || '' '' || is_called AS x FROM %s', c.oid::regclass), true, true, '')))[1]::text
			ELSE (xpath('//x/text()', query_to_xml(format('SELECT count(*) AS x FROM %s', c.oid::regclass), true, true, '')))[1]::text END, E'\n' ORDER BY c.oid)
		FROM pg_class c WHERE c.relkind IN ('r', 'S') AND c.relnamespace::regnamespace::text IN ('public', 'scalars_api', 'scalars_access')`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// A database closed to everybody doesn't pass either.
func TestAttackFindsAClosedDatabase(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		mustRun(t, pool, deskJob(intp(1)))
		eachTable(t, pool, `ALTER TABLE %1$s ENABLE ROW LEVEL SECURITY; REVOKE ALL ON %1$s FROM `+at.User)
		res := attackDesk(t, pool, 1)
		for _, name := range append([]string{"ref_nation"}, deskWorkspaceTables...) {
			if !found(res.Findings, `"public"."`+name+`"`, "read", "is allowed, but fails") {
				t.Errorf("nothing found about reading %s", name)
			}
		}
		for _, f := range res.Findings {
			if !strings.Contains(f.What, "is allowed, but") {
				t.Errorf("found something open: %+v", f)
			}
		}
	})
}

func TestAttackInventory(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, admin := at.New(t, env)
		mustRun(t, pool, deskJob(intp(1)))
		clean := attackDesk(t, pool, 1)
		opened := []struct{ name, do, kind, table string }{
			{"a view", `CREATE VIEW v AS SELECT * FROM crm_customer; GRANT SELECT ON v TO ` + at.User, "relation", "v"},
			{"a materialized view", `CREATE MATERIALIZED VIEW mv AS SELECT * FROM crm_customer; GRANT SELECT ON mv TO PUBLIC`, "relation", "mv"},
			{"a table by hand", `CREATE TABLE x (a int); GRANT INSERT ON x TO ` + at.User, "relation", "x"},
			{"one column of a table", `CREATE TABLE y (a int); GRANT SELECT (a) ON y TO ` + at.User, "relation", "y"},
			{"a sequence", `CREATE SEQUENCE s; GRANT USAGE ON s TO ` + at.User, "relation", "s"},
			{"a function", `CREATE FUNCTION f() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'; GRANT EXECUTE ON FUNCTION f() TO PUBLIC`, "function", "f()"},
			{"a table of its own", `CREATE TABLE z (); ALTER TABLE z OWNER TO ` + at.User, "relation", "z"},
		}
		for _, c := range opened {
			exec(t, admin, c.do)
		}
		exec(t, admin, `CREATE TABLE closed (); CREATE VIEW closed_view AS SELECT 1; CREATE FUNCTION closed_function() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'; REVOKE EXECUTE ON FUNCTION closed_function() FROM PUBLIC`)
		res := attackDesk(t, pool, 1)
		for _, c := range opened {
			if found(clean.Findings, c.table, c.kind, "") || !found(res.Findings, c.table, c.kind, "") {
				t.Errorf("%s: not found", c.name)
			}
		}
		if n := len(res.Findings) - len(clean.Findings); n != len(opened) {
			t.Errorf("%d more findings for %d things", n, len(opened))
		}
	})
}

// A view that reads with the rights of the person who asks opens nothing. What
// can be done to it may still run with those of somebody else.
func TestViewsThatKeepToTheRules(t *testing.T) {
	const view, all = `CREATE VIEW %s WITH (security_invoker = %s) AS SELECT * FROM crm_customer;`, `GRANT SELECT, INSERT, UPDATE, DELETE ON %s TO `
	fine := func(name, on, who string) string {
		return fmt.Sprintf(view, name, on) + fmt.Sprintf(all, name) + who + ";"
	}
	const rule = `CREATE RULE r AS ON UPDATE TO %s DO INSTEAD UPDATE crm_customer SET name = NEW.name;`
	onBoth(t, func(t *testing.T, env string) {
		pool, admin := at.New(t, env)
		mustRun(t, pool, deskJob(intp(1)))
		clean := attackDesk(t, pool, 1)
		exec(t, pool, fine("v_true", "true", at.User)+fine("v_on", "on", at.User)+fine("v_anon", "true", at.User+"_anon")+fine("v_public", "1", "PUBLIC")+
			`CREATE TABLE closed (a int); CREATE VIEW v_closed WITH (security_invoker) AS SELECT * FROM closed; GRANT SELECT ON v_closed TO `+at.User)
		if res := attackDesk(t, pool, 1); len(res.Findings) != len(clean.Findings) {
			t.Errorf("attack:\n%s", show(res.Findings))
		}
		noDrift(t, pool, bundletest.Desk())
		if _, err := at.By("x", "").Exec(pool, `SELECT FROM v_closed`); at.Code(err) != refusedRight {
			t.Errorf("a view of a closed table: %v", err)
		}

		opened := map[string]struct{ do, say string }{
			"v_plain":   {`CREATE VIEW v_plain AS SELECT * FROM crm_customer; GRANT SELECT ON v_plain TO ` + at.User, "security_invoker = true"},
			"v_false":   {fine("v_false", "false", at.User), "security_invoker = true"},
			"v_rule":    {fine("v_rule", "true", at.User) + fmt.Sprintf(rule, "v_rule"), "a rule or trigger"},
			"v_trigger": {fine("v_trigger", "true", at.User) + `CREATE FUNCTION tf() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS 'BEGIN DELETE FROM crm_customer; RETURN NULL; END'; REVOKE ALL ON FUNCTION tf() FROM PUBLIC; CREATE TRIGGER g INSTEAD OF DELETE ON v_trigger FOR EACH ROW EXECUTE FUNCTION tf()`, "a rule or trigger"},
			"v_over":    {`CREATE VIEW v_over AS SELECT * FROM crm_customer; GRANT SELECT ON v_over TO ` + at.User + `; CREATE VIEW v_outer WITH (security_invoker) AS SELECT * FROM v_over; GRANT SELECT ON v_outer TO ` + at.User, "security_invoker = true"},
			"v_theirs":  {fine("v_theirs", "true", at.User) + `ALTER VIEW v_theirs OWNER TO ` + at.User, "belongs to"},
		}
		for _, o := range opened {
			exec(t, admin, o.do)
		}
		res := attackDesk(t, pool, 1)
		found := strings.Join(drift(t, pool, bundletest.Desk()), "\n")
		for name, o := range opened {
			ok := false
			for _, f := range res.Findings {
				ok = ok || f.Table == name && strings.Contains(f.What, o.say)
			}
			if !ok {
				t.Errorf("attack: %s with %q not found in\n%s", name, o.say, show(res.Findings))
			}
			if !strings.Contains(found, name) {
				t.Errorf("drift: %s not found in\n%s", name, found)
			}
		}
		if strings.Contains(show(res.Findings), "hidden") {
			t.Error("found before it is there")
		}
		if n := len(res.Findings) - len(clean.Findings); n != len(opened) {
			t.Errorf("%d more findings for %d views:\n%s", n, len(opened), show(res.Findings))
		}
	})
}

// A view names what it reads by its id, so Postgres never asks for the right to
// look into the schema: only the right on the thing itself keeps it closed.
func TestAViewIntoAHiddenSchema(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, admin := at.New(t, env)
		mustRun(t, pool, deskJob(intp(1)))
		exec(t, admin, `CREATE SCHEMA hidden; CREATE VIEW hidden.v AS SELECT * FROM crm_customer; CREATE MATERIALIZED VIEW hidden.m AS SELECT * FROM crm_customer; CREATE TABLE hidden.t (a int);
			CREATE FUNCTION hidden.f() RETURNS bigint LANGUAGE sql SECURITY DEFINER AS 'SELECT count(*) FROM public.crm_customer';
			GRANT SELECT ON hidden.v, hidden.m, hidden.t TO `+at.User+`; GRANT EXECUTE ON FUNCTION hidden.f() TO PUBLIC`)
		things := []string{"hidden.v", "hidden.m", "hidden.t", "hidden.f()"}
		look := func(when string, want bool) {
			t.Helper()
			attacked, drifted := show(attackDesk(t, pool, 1).Findings), strings.Join(drift(t, pool, bundletest.Desk()), "\n")
			for _, thing := range things {
				if strings.Contains(attacked, thing) != want || strings.Contains(drifted, thing) != want {
					t.Errorf("%s: %s: want %t\nattack:\n%s\ndrift:\n%s", when, thing, want, attacked, drifted)
				}
			}
		}
		look("nothing leads there", false)
		exec(t, admin, `CREATE VIEW way_in WITH (security_invoker) AS SELECT count(*) + hidden.f() AS n FROM hidden.v, hidden.m, hidden.t; GRANT SELECT ON way_in TO `+at.User)
		if _, err := at.By("x", "").Exec(pool, `SELECT FROM way_in`); err != nil {
			t.Errorf("it doesn't lead there, so it needn't be found: %v", err)
		}
		look("a view leads there", true)
		exec(t, admin, `REVOKE ALL ON hidden.v, hidden.m, hidden.t FROM `+at.User+`; REVOKE ALL ON FUNCTION hidden.f() FROM PUBLIC`)
		look("closed", false)
	})
}

// Why a rule on such a view counts: it works with the rights of its owner.
func TestARuleOnAViewGetsPast(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, keepBundle(true), nil)
		other, err := at.By("eve", "").One(s.pool, `SELECT workspace_id FROM scalars_access.create_org('B')`)
		if err != nil {
			t.Fatal(err)
		}
		exec(t, s.pool, `INSERT INTO d_file (workspace_id, id, name) VALUES ($1, scalars_api.new_id(), 'theirs')`, other)
		s.owner(`INSERT INTO d_file (workspace_id, id, name) VALUES ($ws, #10, 'mine')`)
		exec(t, s.pool, `CREATE VIEW v WITH (security_invoker) AS SELECT * FROM d_file; GRANT SELECT, UPDATE ON v TO `+at.User)
		s.try("boss", 1, `UPDATE v SET name = 'x'`)
		s.try("boss", 1, `SELECT FROM v`)
		exec(t, s.pool, `CREATE RULE r AS ON UPDATE TO v DO INSTEAD UPDATE d_file SET name = NEW.name`)
		if _, err := at.By("boss", s.ws).Exec(s.pool, `UPDATE v SET name = 'x'`); err != nil {
			t.Fatal(err)
		}
		if n := count(t, s.pool, `SELECT count(*) FROM d_file WHERE workspace_id = '`+other+`' AND name = 'x'`); n != 1 {
			t.Error("the rule kept to the workspace, so it needn't be a finding")
		}
	})
}

func TestAttackRefuses(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		job := scalarsdb.Job{Action: scalarsdb.Attack, Bundle: bundletest.Desk()}
		if _, err := run(t, pool, job); err == nil || !strings.Contains(err.Error(), "needs the roles") {
			t.Errorf("without roles: %v", err)
		}
		job.Roles = deskRoles(1)
		refuse := func(what string, code scalarsdb.Code) {
			t.Helper()
			if _, err := run(t, pool, job); codeOf(err) != code {
				t.Errorf("%s: %v, want %s", what, err, code)
			}
		}
		refuse("an empty database", scalarsdb.APINotPrepared)
		mustRun(t, pool, deskJob(intp(1)))
		exec(t, pool, `INSERT INTO ref_nation (code, name) VALUES ('US', 'x')`)
		refuse("a table with a row", scalarsdb.AttackNeedsEmpty)
		exec(t, pool, `DELETE FROM ref_nation; INSERT INTO scalars_access.orgs (name) VALUES ('x')`)
		refuse("an org", scalarsdb.AttackNeedsEmpty)
		exec(t, pool, `DELETE FROM scalars_access.orgs`)
		job.Samples = []byte(`{"a":1}`)
		refuse("a bad samples file", scalarsdb.AttackNeedsSample)
	})
}

// everyType is a bundle whose one model has a field of every type, with a
// schema for each domain and ids that the app makes.
func everyType(extra string) []byte {
	fields := []string{}
	for _, ty := range catalog.Default().Sorted() {
		def := fmt.Sprintf("%q", ty.Name)
		if ty.Name == "enum" {
			def = `{"type":"enum","values":["it's","b"]}`
		}
		if ty.Name == "array" {
			def = `{"type":"array","items":"any"}`
		}
		fields = append(fields, fmt.Sprintf(`"f_%s":%s`, ty.Name, def))
	}
	domain := `{"m":{` + strings.Join(append(fields, `"short":{"type":"string","max":3}`, `"tiny":{"type":"decimal","precision":3,"scale":2}`,
		`"many":{"type":"array","items":"int32"}`, `"arr":{"type":"array","items":"int32","$db":{"store":"array"}}`,
		`"long":{"type":"string","min":40}`, `"said":{"type":"string","blank":false}`, `"wrote":{"type":"text","blank":false,"min":30}`, `"two":{"type":"array","items":"int32","min":2}`, `"two_arr":{"type":"array","items":"email","min":2,"$db":{"store":"array"}}`,
		`"keys":{"type":"object","min":2}`, `"over":{"type":"int64","gt":1000,"lt":1002}`, `"cents":{"type":"decimal","precision":4,"scale":2,"gt":"0.98","lt":"1"}`, `"up":{"type":"link","to":"m"}`), ",") + extra + `}}`
	return bundletest.Make("every",
		[2]string{`[{"kind":"set_db","target":{"level":"project"},"key":"access","to":"workspace"},{"kind":"set_db","target":{"level":"project"},"key":"tables","to":"schema"},{"kind":"add_domain","name":"d","contents":` + domain + `}]`,
			`[{"kind":"remove_domain","name":"d","contents":` + domain + `},{"kind":"set_db","target":{"level":"project"},"key":"tables","from":"schema"},{"kind":"set_db","target":{"level":"project"},"key":"access","from":"workspace"}]`})
}

func attackEvery(t *testing.T, env string, raw []byte, samples string) (*scalarsdb.Result, error) {
	pool, _ := at.New(t, env)
	job := apply(raw, nil)
	job.UserRole, job.Issuer, job.Audience = at.User, at.Iss, at.Aud
	mustRun(t, pool, job)
	a := scalarsdb.Job{Action: scalarsdb.Attack, Bundle: raw, Roles: rolesOf(`{"r":{"d:m":"read"},"w":{"d:*":"full"}}`)}
	if samples != "" {
		a.Samples = []byte(samples)
	}
	return run(t, pool, a)
}

func TestAttackHasASampleOfEveryType(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		if res, err := attackEvery(t, env, everyType(""), ""); err != nil {
			t.Error(err)
		} else if len(res.Findings) > 0 {
			t.Error(show(res.Findings))
		}
	})
}

func TestAttackJSON(t *testing.T) {
	b, err := json.Marshal(scalarsdb.Result{Action: scalarsdb.Attack, Tried: 3})
	if err != nil || !strings.Contains(string(b), `"findings":[]`) || !strings.Contains(string(b), `"tried":3`) {
		t.Errorf("%s, %v", b, err)
	}
}

// The rules hold at every version, also when it is reached from above.
func TestAttackDesk(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		for _, way := range [][]int{{1}, {1, 2}, {2, 3}, {4}, {3, 2}, {3, 1}, {2, 0, 1}} {
			t.Run(fmt.Sprint(way), func(t *testing.T) {
				t.Parallel()
				pool, _ := at.New(t, env)
				at := 0
				for _, v := range way {
					job := deskJob(intp(v))
					if v < at {
						job.Action, job.ConfirmDestroy = scalarsdb.Rollback, true
					}
					job.ConfirmDestroy = true
					mustRun(t, pool, job)
					at = v
				}
				if res := attackDesk(t, pool, at); len(res.Findings) > 0 {
					t.Error(show(res.Findings))
				}
			})
		}
	})
}

// What a role may do follows the names of the models, and a model that takes
// an old name starts without rights.
func TestRightsFollowRenames(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		want := func(version int, rights string) {
			t.Helper()
			job := deskJob(intp(version))
			job.ConfirmDestroy = true
			if current := count(t, pool, `SELECT count(*) FROM information_schema.tables WHERE table_name IN ('desk_case', 'help_case')`); version == 1 && current > 0 {
				job.Action = scalarsdb.Rollback
			}
			mustRun(t, pool, job)
			if version == 1 && rights == "" {
				if _, err := scalarsdb.ApplyRoles(context.Background(), rolesOf(`{"r":{"desk:ticket":"read","desk:tag":"read","desk:*":"full","*":"none"}}`), false, pool); err != nil {
					t.Fatal(err)
				}
				return
			}
			var got string
			if err := pool.QueryRow(context.Background(), `SELECT string_agg(model, ' ' ORDER BY model COLLATE "C") FROM scalars_api.rights`).Scan(&got); err != nil || got != rights {
				t.Errorf("version %d: %q, %v; want %q", version, got, err, rights)
			}
		}
		want(1, "")
		want(2, "* desk:* desk:case desk:tag")
		want(3, "* desk:tag help:* help:case") // the removed one is closed, should it come back
		want(1, "* desk:* desk:tag desk:ticket")
		if got := rightsIn(t, pool); !strings.Contains(got, "desk:tag {}") {
			t.Errorf("a removed model comes back with its old rights: %s", got)
		}
	})
}

// Beside row rules Postgres uses an index only for conditions it knows to be
// harmless, which one on an enum type is not.
func TestAFilterUsesItsIndex(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		mustRun(t, pool, deskJob(intp(1)))
		if _, err := scalarsdb.ApplyRoles(context.Background(), deskRoles(1), false, pool); err != nil {
			t.Fatal(err)
		}
		var ws string
		if err := at.By("ann", "").Do(context.Background(), pool, func(tx pgx.Tx) error {
			return tx.QueryRow(context.Background(), `SELECT workspace_id FROM scalars_access.create_org('A')`).Scan(&ws)
		}); err != nil {
			t.Fatal(err)
		}
		exec(t, pool, `INSERT INTO desk_ticket (workspace_id, title, year, number, status) SELECT $1, 'x', 2026, n, CASE WHEN n % 1000 = 0 THEN 'open' ELSE 'closed' END FROM generate_series(1, 100000) n`, ws)
		exec(t, pool, `CREATE INDEX ON desk_ticket (workspace_id, status)`)
		exec(t, pool, `ANALYZE desk_ticket`)
		var plan string
		if err := at.By("ann", ws).Do(context.Background(), pool, func(tx pgx.Tx) error {
			return tx.QueryRow(context.Background(), `EXPLAIN (FORMAT JSON) SELECT id FROM desk_ticket WHERE status = 'open'`).Scan(&plan)
		}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(plan, "desk_ticket_workspace_id_status_idx") || !strings.Contains(plan, `status = 'open'`) || strings.Contains(plan, "Seq Scan") {
			t.Error(plan)
		}
	})
}

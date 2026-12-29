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
		"agent":{"%[2]s:*":"write","crm:*":"read","$members":["read","add"]},
		"lead":{"*":"full","$members":"full","$workspace":"write"},
		"reporter":{"%[1]s":["read","add"]},
		"blind":{"crm:customer":["add"]},
		"sales":{"*":"read","crm:*":"full","%[1]s":"none"}}`, ticket, desk))
}

func attackDesk(t *testing.T, pool *pgxpool.Pool, version int) *scalarsdb.Result {
	t.Helper()
	res, err := run(t, pool, scalarsdb.Job{Action: scalarsdb.Attack, Bundle: bundletest.Desk(), Roles: deskRoles(version)})
	if err != nil {
		t.Fatalf("attack: %v", err)
	}
	if res.Tried < 1000 {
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

// modelsOfDesk is what version 1 has, for tests on a database without rules.
const modelsOfDesk = `DELETE FROM scalars_api.models; INSERT INTO scalars_api.models VALUES ('crm:customer','workspace'),('crm:contact','workspace'),
	('desk:ticket','workspace'),('desk:tag','workspace'),('ref:country','shared'),('ops:secret','private')`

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
		exec(t, pool, modelsOfDesk)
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
		exec(t, pool, modelsOfDesk)
		eachTable(t, pool, `ALTER TABLE %1$s ENABLE ROW LEVEL SECURITY; REVOKE ALL ON %1$s FROM `+at.User)
		res := attackDesk(t, pool, 1)
		for _, name := range append([]string{"ref_country"}, deskWorkspaceTables...) {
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
		exec(t, pool, modelsOfDesk)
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
		exec(t, pool, modelsOfDesk)
		exec(t, pool, `INSERT INTO ref_country (code, name) VALUES ('US', 'x')`)
		refuse("a table with a row", scalarsdb.AttackNeedsEmpty)
		exec(t, pool, `DELETE FROM ref_country; INSERT INTO scalars_access.orgs (name) VALUES ('x')`)
		refuse("an org", scalarsdb.AttackNeedsEmpty)
		exec(t, pool, `DELETE FROM scalars_access.orgs`)
		job.Samples = []byte(`{"a":1}`)
		refuse("a bad samples file", scalarsdb.AttackNeedsSample)
	})
}

// everyType is a bundle whose one model has a field of every type.
func everyType(extra string) []byte {
	fields := []string{}
	for _, ty := range catalog.Default().Sorted() {
		def := fmt.Sprintf("%q", ty.Name)
		if ty.Name == "enum" {
			def = `{"type":"enum","values":["it's","b"]}`
		}
		fields = append(fields, fmt.Sprintf(`"f_%s":%s`, ty.Name, def))
	}
	domain := `{"m":{` + strings.Join(append(fields, `"short":{"type":"string","length":3}`, `"tiny":{"type":"decimal","precision":3,"scale":2}`,
		`"many":{"type":"list","items":"int32"}`, `"arr":{"type":"list","items":"int32","$db":{"store":"array"}}`, `"up":{"type":"link","to":"m"}`), ",") + extra + `}}`
	return bundletest.Make("every",
		[2]string{`[{"kind":"set_db","target":{"level":"project"},"key":"access","to":"workspace"},{"kind":"add_domain","name":"d","contents":` + domain + `}]`,
			`[{"kind":"remove_domain","name":"d","contents":` + domain + `},{"kind":"set_db","target":{"level":"project"},"key":"access","from":"workspace"}]`})
}

func attackEvery(t *testing.T, env string, raw []byte, samples string) (*scalarsdb.Result, error) {
	pool, _ := at.New(t, env)
	job := apply(raw, nil)
	job.UserRole, job.Issuer, job.Audience = at.User, at.Iss, at.Aud
	mustRun(t, pool, job)
	exec(t, pool, `INSERT INTO scalars_api.models VALUES ('d:m','workspace') ON CONFLICT DO NOTHING`)
	a := scalarsdb.Job{Action: scalarsdb.Attack, Bundle: raw, Roles: rolesOf(`{"r":{"d:m":"read"}}`)}
	if samples != "" {
		a.Samples = []byte(samples)
	}
	return run(t, pool, a)
}

func TestAttackHasASampleOfEveryType(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		if _, err := attackEvery(t, env, everyType(""), ""); err != nil {
			t.Error(err)
		}
	})
}

func TestAttackJSON(t *testing.T) {
	b, err := json.Marshal(scalarsdb.Result{Action: scalarsdb.Attack, Tried: 3})
	if err != nil || !strings.Contains(string(b), `"findings":[]`) || !strings.Contains(string(b), `"tried":3`) {
		t.Errorf("%s, %v", b, err)
	}
}

func TestAttackDesk(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		mustRun(t, pool, deskJob(intp(1)))
		exec(t, pool, modelsOfDesk)
		res := attackDesk(t, pool, 1)
		for _, f := range res.Findings {
			if strings.Contains(f.Table, "scalars_a") {
				t.Errorf("%+v", f)
			}
		}
		t.Skip("task 6")
		if len(res.Findings) > 0 {
			t.Error(show(res.Findings))
		}
	})
}

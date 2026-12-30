package sqlplan_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/physical"
	"github.com/dufeut/scalars-db/internal/sqlplan"
)

func textOf(t *testing.T, raw []byte, version int, down bool) string {
	t.Helper()
	return sqlplan.Text(planOf(t, raw, version, down).Segments)
}

func TestRules(t *testing.T) {
	v, err := jsonx.Decode([]byte(`{"$db":{"access":"workspace"},
		"ref":{"country":{"$db":{"access":"shared"},"code":"country","near":{"type":"link","to":"country","many":true}}},
		"ops":{"secret":{"$db":{"access":"private"},"text":"string"}},
		"crm":{"customer":{"name":"string","in":{"type":"link","to":"ref:country","many":true}},"empty":{}}}`))
	if err != nil {
		t.Fatal(err)
	}
	s, err := physical.Build(v.(*jsonx.Object), catalog.Default())
	if err != nil {
		t.Fatal(err)
	}
	const wall = `CREATE POLICY scalars_wall ON %s AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()))`
	for key, want := range map[string][]string{
		"crm:customer": {
			`REVOKE ALL ON "crm_customer" FROM PUBLIC, "app""user"`,
			strings.ReplaceAll(wall, "%s", `"crm_customer"`),
			`CREATE POLICY scalars_read ON "crm_customer" FOR SELECT TO "app""user" USING ("workspace_id" = (SELECT scalars_api.can('crm:customer', 'read')) AND ((SELECT scalars_api.all_rows('crm:customer', 'read')) OR "created_by" = (SELECT scalars_api.sub())))`,
			`CREATE POLICY scalars_add ON "crm_customer" FOR INSERT TO "app""user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('crm:customer', 'add')))`,
			`CREATE POLICY scalars_change ON "crm_customer" FOR UPDATE TO "app""user" USING ("workspace_id" = (SELECT scalars_api.can('crm:customer', 'change')) AND ((SELECT scalars_api.all_rows('crm:customer', 'change')) OR "created_by" = (SELECT scalars_api.sub())))`,
			`CREATE POLICY scalars_delete ON "crm_customer" FOR DELETE TO "app""user" USING ("workspace_id" = (SELECT scalars_api.can('crm:customer', 'delete')) AND ((SELECT scalars_api.all_rows('crm:customer', 'delete')) OR "created_by" = (SELECT scalars_api.sub())))`,
			`GRANT SELECT, DELETE, INSERT ("id", "name"), UPDATE ("name") ON "crm_customer" TO "app""user"`,
		},
		"crm:customer.in": {
			`REVOKE ALL ON "crm_customer_in" FROM PUBLIC, "app""user"`,
			strings.ReplaceAll(wall, "%s", `"crm_customer_in"`),
			`CREATE POLICY scalars_read ON "crm_customer_in" FOR SELECT TO "app""user" USING ("workspace_id" = (SELECT scalars_api.can('crm:customer', 'read')) AND ((SELECT scalars_api.all_rows('crm:customer', 'read')) OR EXISTS (SELECT FROM "crm_customer" p WHERE p."workspace_id" = "crm_customer_in"."workspace_id" AND p."id" = "crm_customer_in"."customer_id" AND p."created_by" = (SELECT scalars_api.sub()))))`,
			`CREATE POLICY scalars_add ON "crm_customer_in" FOR INSERT TO "app""user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('crm:customer', 'change')) AND ((SELECT scalars_api.all_rows('crm:customer', 'change')) OR EXISTS (SELECT FROM "crm_customer" p WHERE p."workspace_id" = "crm_customer_in"."workspace_id" AND p."id" = "crm_customer_in"."customer_id" AND p."created_by" = (SELECT scalars_api.sub()))))`,
			`CREATE POLICY scalars_delete ON "crm_customer_in" FOR DELETE TO "app""user" USING ("workspace_id" = (SELECT scalars_api.can('crm:customer', 'change')) AND ((SELECT scalars_api.all_rows('crm:customer', 'change')) OR EXISTS (SELECT FROM "crm_customer" p WHERE p."workspace_id" = "crm_customer_in"."workspace_id" AND p."id" = "crm_customer_in"."customer_id" AND p."created_by" = (SELECT scalars_api.sub()))))`,
			`GRANT SELECT, DELETE, INSERT ("customer_id", "country_id") ON "crm_customer_in" TO "app""user"`,
		},
		"ref:country": {
			`REVOKE ALL ON "ref_country" FROM PUBLIC, "app""user"`,
			`CREATE POLICY scalars_read ON "ref_country" FOR SELECT TO "app""user" USING ((SELECT scalars_api.sub()) IS NOT NULL)`,
			`GRANT SELECT ON "ref_country" TO "app""user"`,
		},
		"ref:country.near": {
			`REVOKE ALL ON "ref_country_near" FROM PUBLIC, "app""user"`,
			`CREATE POLICY scalars_read ON "ref_country_near" FOR SELECT TO "app""user" USING ((SELECT scalars_api.sub()) IS NOT NULL)`,
			`GRANT SELECT ON "ref_country_near" TO "app""user"`,
		},
		"ops:secret": {`REVOKE ALL ON "ops_secret" FROM PUBLIC, "app""user"`},
	} {
		if got := strings.Join(sqlplan.Rules(s.Table(key), s.Table(s.Table(key).Model), `app"user`, ""), "\n"); got != strings.Join(want, "\n") {
			t.Errorf("%s:\n%s\nwant\n%s", key, got, strings.Join(want, "\n"))
		}
	}
	if got := strings.Join(sqlplan.Rules(s.Table("crm:empty"), nil, "u", ""), "\n"); strings.Contains(got, "UPDATE (") || !strings.Contains(got, `INSERT ("id")`) {
		t.Errorf("a model without fields: %s", got)
	}
}

func TestRulesWithSet(t *testing.T) {
	grant := func(fields string) string {
		t.Helper()
		v, err := jsonx.Decode([]byte(`{"$db":{"access":"workspace"},"d":{"m":{` + fields + `}}}`))
		if err != nil {
			t.Fatal(err)
		}
		s, err := physical.Build(v.(*jsonx.Object), catalog.Default())
		if err != nil {
			t.Fatal(err)
		}
		all := sqlplan.Rules(s.Table("d:m"), nil, "u", "")
		return all[len(all)-1]
	}
	const once, later, never = `"once":{"type":"string","$db":{"set":"once"}}`, `"later":{"type":"string","nullable":true,"$db":{"set":"later"}}`, `"never":{"type":"string","nullable":true,"$db":{"set":"never"}}`
	if got, want := grant(`"any":"string",`+once+","+later+","+never), `GRANT SELECT, DELETE, INSERT ("id", "any", "once"), UPDATE ("any", "later") ON "d_m" TO "u"`; got != want {
		t.Errorf("%s, want %s", got, want)
	}
	if got, want := grant(once+","+never), `GRANT SELECT, DELETE, INSERT ("id", "once") ON "d_m" TO "u"`; got != want {
		t.Errorf("%s, want %s", got, want)
	}
}

// created_by: own in change and delete is for every role, so nobody asks whether
// the role reaches all rows.
func TestRulesOfOwnRows(t *testing.T) {
	const set = `{"kind":"set_db","target":{"level":"model","domain":"d","model":"a"},"key":"%s",%s}`
	const tags = `{"kind":"%s_field","domain":"d","model":"a","name":"to","definition":{"type":"link","to":"b","many":true},"index":1}`
	own := func(side string) string { return `"` + side + `":{"created_by":"own"}` }
	raw := renaming(`[`+fmt.Sprintf(tags, "add")+`,`+fmt.Sprintf(set, "change", own("to"))+`,`+fmt.Sprintf(set, "delete", own("to"))+`]`,
		`[`+fmt.Sprintf(set, "delete", own("from"))+`,`+fmt.Sprintf(set, "change", own("from"))+`,`+fmt.Sprintf(tags, "remove")+`]`)
	const mine = `"created_by" = (SELECT scalars_api.sub())`
	const record = `EXISTS (SELECT FROM "d_a" p WHERE p."workspace_id" = "d_a_to"."workspace_id" AND p."id" = "d_a_to"."a_id" AND p.` + mine + `)`
	up := textOf(t, raw, 2, false)
	for _, want := range []string{
		`FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('d:a', 'read')) AND ((SELECT scalars_api.all_rows('d:a', 'read')) OR ` + mine + `))`,
		`CREATE POLICY scalars_change ON "d_a" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('d:a', 'change')) AND ` + mine + `)`,
		`CREATE POLICY scalars_delete ON "d_a" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('d:a', 'delete')) AND ` + mine + `)`,
		`CREATE POLICY scalars_add ON "d_a_to" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('d:a', 'change')) AND ` + record + `)`,
		`CREATE POLICY scalars_delete ON "d_a_to" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('d:a', 'change')) AND ` + record + `)`,
	} {
		if !strings.Contains(up, want) {
			t.Errorf("no %s in\n%s", want, up)
		}
	}
	if strings.Contains(up, "scalars_1_rules") {
		t.Errorf("a rule on a status, and nobody asked for one:\n%s", up)
	}
	down := textOf(t, raw, 2, true)
	if !strings.Contains(down, `DROP POLICY IF EXISTS scalars_change ON "d_a"`) || !strings.Contains(down, `all_rows('d:a', 'change')`) {
		t.Errorf("going back:\n%s", down)
	}
}

const accessOn = `{"kind":"set_db","target":{"level":"project"},"key":"access","to":"workspace"}`
const accessOff = `{"kind":"set_db","target":{"level":"project"},"key":"access","from":"workspace"}`

// Two models and two domains, then steps, forth and back.
func renaming(up, down string) []byte { return renamingMore([2]string{up, down}) }

func renamingMore(more ...[2]string) []byte {
	const c = `{"a":{"n":"string"},"b":{"n":"string"}}`
	return bundletest.Make("p", append([][2]string{
		{`[` + accessOn + `,{"kind":"add_domain","name":"d","contents":` + c + `},{"kind":"add_domain","name":"e","contents":` + c + `}]`,
			`[{"kind":"remove_domain","name":"e","contents":` + c + `},{"kind":"remove_domain","name":"d","contents":` + c + `},` + accessOff + `]`}}, more...)...)
}

func TestRulesFollowARename(t *testing.T) {
	has := func(text string, parts ...string) {
		t.Helper()
		for _, p := range parts {
			if !strings.Contains(text, p) {
				t.Errorf("no %q in\n%s", p, text)
			}
		}
	}
	hasNot := func(text string, parts ...string) {
		t.Helper()
		for _, p := range parts {
			if strings.Contains(text, p) {
				t.Errorf("%q in\n%s", p, text)
			}
		}
	}
	first := textOf(t, renaming(`[]`, `[]`), 1, false)
	has(first, "CREATE TABLE \"d_a\"", `ALTER TABLE "d_a" ENABLE ROW LEVEL SECURITY`, `INSERT INTO scalars_api.models (model, access) VALUES ('d:a', 'workspace')`)
	if on, rule := strings.Index(first, `ALTER TABLE "d_a" ENABLE`), strings.Index(first, `CREATE TABLE "d_b"`); on > rule {
		t.Error("row rules are not switched on right after the table is made")
	}

	model := textOf(t, renaming(`[{"kind":"rename_model","domain":"d","from":"a","to":"z","rewrites":[]}]`, `[{"kind":"rename_model","domain":"d","from":"z","to":"a","rewrites":[],"reversed":true}]`), 2, false)
	has(model, `UPDATE scalars_api.rights`, `('d:a', 'd:z')`, `can('d:z', 'read')`, `DROP POLICY IF EXISTS scalars_wall ON "d_z"`, `('d:z', 'workspace')`)
	has(model, `DELETE FROM scalars_api.rights WHERE model IN ('d:z');`) // an emptied line of an earlier d:z
	hasNot(model, `'d:*'`, `"d_b"`, "actions = '{}'")

	domain := textOf(t, renaming(`[{"kind":"rename_domain","from":"d","to":"z","rewrites":[]}]`, `[{"kind":"rename_domain","from":"z","to":"d","rewrites":[],"reversed":true}]`), 2, false)
	has(domain, `('d:*', 'z:*')`, `('d:a', 'z:a')`, `('d:b', 'z:b')`)
	hasNot(domain, `"e_a"`)

	// A name that somebody else takes at once doesn't bring its old rights.
	taken := textOf(t, renaming(`[{"kind":"rename_model","domain":"d","from":"a","to":"z","rewrites":[]},{"kind":"add_model","domain":"d","name":"a","definition":{"n":"string"},"index":2}]`,
		`[{"kind":"remove_model","domain":"d","name":"a","definition":{"n":"string"},"index":2},{"kind":"rename_model","domain":"d","from":"z","to":"a","rewrites":[],"reversed":true}]`), 2, false)
	has(taken, `('d:a', 'd:z')`)
	again := textOf(t, renaming(`[{"kind":"remove_model","domain":"d","name":"a","definition":{"n":"string"},"index":0},{"kind":"add_model","domain":"d","name":"a","definition":{"n":"string"},"index":0}]`, `[]`), 2, false)
	has(again, `UPDATE scalars_api.rights SET actions = '{}', own = '{}', linked = false WHERE model IN ('d:a')`)

	// Two that swap their names.
	swap := textOf(t, renaming(`[{"kind":"rename_model","domain":"d","from":"a","to":"t","rewrites":[]},{"kind":"rename_model","domain":"d","from":"b","to":"a","rewrites":[]},{"kind":"rename_model","domain":"d","from":"t","to":"b","rewrites":[]}]`, `[]`), 2, false)
	has(swap, `('d:a', 'd:b')`, `('d:b', 'd:a')`)

	field := textOf(t, renaming(`[{"kind":"rename_field","domain":"d","model":"a","from":"n","to":"m","rewrites":[]}]`, `[]`), 2, false)
	has(field, `GRANT SELECT, DELETE, INSERT ("id", "m"), UPDATE ("m") ON "d_a"`)
	hasNot(field, "DROP TABLE", "scalars_api.models", "scalars_api.rights", `"d_b"`)

	other := textOf(t, renaming(`[{"kind":"add_domain","name":"f","contents":{"v":{"$kind":"virtual","n":"string"}}}]`, `[]`), 2, false)
	if strings.TrimSpace(other) != "" {
		t.Errorf("a version that touches no table: %s", other)
	}

	off := textOf(t, renaming(`[`+accessOff+`]`, `[`+accessOn+`]`), 2, false)
	has(off, `DROP POLICY IF EXISTS scalars_wall ON "d_a"`, `ALTER TABLE "d_a" DISABLE ROW LEVEL SECURITY`, "DELETE FROM scalars_api.models", "DELETE FROM scalars_api.rights")
	hasNot(off, "CREATE POLICY", "GRANT")
	if strings.Index(off, "DROP POLICY") > strings.Index(off, `DROP COLUMN "workspace_id"`) {
		t.Error("the column goes before the rules that name it")
	}
}

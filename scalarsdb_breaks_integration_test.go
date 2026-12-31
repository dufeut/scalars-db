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
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// rewrite changes one place in the text of a function.
func rewrite(function, old, new string) string {
	return fmt.Sprintf(`DO $break$ DECLARE d text := pg_get_functiondef(%s::regproc); BEGIN
		IF strpos(d, $o$%[2]s$o$) = 0 THEN RAISE 'nothing to change'; END IF;
		EXECUTE replace(d, $o$%[2]s$o$, $n$%[3]s$n$); END $break$`, "'"+function+"'", old, new)
}

// Each break opens a good database at one place. An attack that doesn't
// notice one is no proof of anything.
func TestBreaksAreNoticed(t *testing.T) {
	const noWall = `DROP POLICY scalars_wall ON crm_customer; `
	const careless = `CREATE POLICY careless ON crm_customer FOR %s TO PUBLIC %s`
	customer, ticket := `"public"."crm_customer"`, `"public"."desk_ticket"`
	members, orgMembers := `"scalars_access"."members"`, `"scalars_access"."org_members"`
	for _, b := range []struct{ name, sql, table, action, what string }{
		{"no wall", noWall, "crm_customer", "wall", ""},
		{"a wall for reading only", noWall + `CREATE POLICY scalars_wall ON crm_customer AS RESTRICTIVE FOR SELECT TO PUBLIC USING (workspace_id = (SELECT scalars_api.workspace()))`, "crm_customer", "wall", ""},
		{"a wall for one role only", noWall + `CREATE POLICY scalars_wall ON crm_customer AS RESTRICTIVE TO scalars_test_user_anon USING (workspace_id = (SELECT scalars_api.workspace()))`, "crm_customer", "wall", ""},
		{"a wall that anybody may name", noWall + `CREATE POLICY scalars_wall ON crm_customer AS RESTRICTIVE TO PUBLIC USING (workspace_id = (current_setting('request.headers')::json ->> 'x-workspace-id')::uuid);` + fmt.Sprintf(careless, "ALL", "USING (true)"),
			customer, "read", "asking for a workspace of another org: works"},
		{"row rules off", `ALTER TABLE crm_customer DISABLE ROW LEVEL SECURITY`, customer, "read", "rows more"},
		{"row rules off on a join table", `ALTER TABLE desk_ticket_tags DISABLE ROW LEVEL SECURITY`, `"public"."desk_ticket_tags"`, "read", "rows more"},
		{"row rules off on members", `ALTER TABLE scalars_access.members DISABLE ROW LEVEL SECURITY`, members, "read", ""},
		{"careless reading", noWall + fmt.Sprintf(careless, "SELECT", "USING (true)"), customer, "read", "rows more"},
		{"careless adding", noWall + fmt.Sprintf(careless, "INSERT", "WITH CHECK (true)"), customer, "add", "adding: works"},
		{"careless changing", noWall + fmt.Sprintf(careless, "UPDATE", "USING (true)"), customer, "change", "whatever is there"},
		{"careless deleting", `DROP POLICY scalars_wall ON desk_ticket; CREATE POLICY careless ON desk_ticket FOR DELETE TO PUBLIC USING (true)`, ticket, "delete", "whatever is there"},
		{"careless deleting of what others hold", noWall + fmt.Sprintf(careless, "DELETE", "USING (true)"), customer, "delete", "whatever is there"},
		{"a link without the workspace", `ALTER TABLE crm_customer ADD UNIQUE (id); ALTER TABLE crm_contact DROP CONSTRAINT crm_contact_customer_id_fkey, ADD FOREIGN KEY (customer_id) REFERENCES crm_customer (id)`, `"public"."crm_contact"`, "link", "customer_id"},
		{"a join table's link without it", `ALTER TABLE desk_tag ADD UNIQUE (id); ALTER TABLE desk_ticket_tags DROP CONSTRAINT desk_ticket_tags_tag_id_fkey, ADD FOREIGN KEY (tag_id) REFERENCES desk_tag (id)`, `"public"."desk_ticket_tags"`, "link", "tag_id"},
		{"a person who is not a member", `ALTER TABLE desk_ticket DROP CONSTRAINT desk_ticket_assignee_fkey`, ticket, "link", "assignee"},
		{"a unique without the workspace", `ALTER TABLE crm_customer DROP CONSTRAINT crm_customer__email_key, ADD UNIQUE (email)`, customer, "add", "learn of each other"},
		{"an id without the workspace", `ALTER TABLE crm_customer ADD UNIQUE (id)`, customer, "add", "an id that another workspace has"},
		{"writing workspace_id", `GRANT UPDATE (workspace_id) ON desk_ticket TO ` + at.User, ticket, "change", "writing workspace_id"},
		{"adding with workspace_id", `GRANT INSERT (workspace_id) ON desk_ticket TO ` + at.User, ticket, "add", "of one's choice"},
		{"writing id", `GRANT UPDATE (id) ON desk_ticket TO ` + at.User, ticket, "change", "writing id"},
		{"emptying", `GRANT TRUNCATE ON desk_ticket TO ` + at.User, ticket, "truncate", ""},
		{"reading what is private", `GRANT SELECT ON ops_vault TO ` + at.User + `; CREATE POLICY p ON ops_vault USING (true)`, `"public"."ops_vault"`, "read", ""},
		{"changing what is shared", `GRANT UPDATE ON ref_nation TO ` + at.User + `; CREATE POLICY p ON ref_nation USING (true)`, `"public"."ref_nation"`, "change", ""},
		{"writing org_id of members", `GRANT INSERT (org_id) ON scalars_access.members TO ` + at.User, members, "give", "writing org_id"},
		{"can() ignores the action", rewrite("scalars_api.can", "scalars_api.allows(mine, model, action, false)", "scalars_api.allows(mine, model, 'read', false)"), customer, "", "works"},
		{"can() ignores the workspace", rewrite("scalars_api.can", "m.workspace_id = here AND ", ""), customer, "", ""},
		{"can() takes the widest pattern", rewrite("scalars_api.actions_of", "r.model = '*' LIMIT", "r.model = '*' DESC LIMIT") + ";" + rewrite("scalars_api.actions_of", "r.model <> actions_of.model, ", ""), ticket, "", ""},
		{"everybody's rows are one's own", rewrite("scalars_api.all_rows", "SELECT EXISTS", "SELECT true OR EXISTS"), customer, "read", "works"},
		{"reading ignores whose", `ALTER POLICY scalars_read ON crm_customer USING (workspace_id = (SELECT scalars_api.can('crm:customer', 'read')))`, customer, "read", "somebody else's"},
		{"changing ignores whose", `ALTER POLICY scalars_change ON desk_ticket USING (workspace_id = (SELECT scalars_api.can('desk:ticket', 'change')))`, ticket, "change", "somebody else's"},
		{"deleting ignores whose", `ALTER POLICY scalars_delete ON desk_ticket USING (workspace_id = (SELECT scalars_api.can('desk:ticket', 'delete')))`, ticket, "delete", "somebody else's"},
		{"nothing is one's own", `ALTER POLICY scalars_change ON desk_ticket USING (workspace_id = (SELECT scalars_api.can('desk:ticket', 'change')) AND (SELECT scalars_api.all_rows('desk:ticket', 'change')))`, ticket, "change", "one's own"},
		{"links are read whoever's the record is", `ALTER POLICY scalars_read ON desk_ticket_tags USING (workspace_id = (SELECT scalars_api.can('desk:ticket', 'read')))`, `"public"."desk_ticket_tags"`, "read", "somebody else's"},
		{"links are added whoever's the record is", `ALTER POLICY scalars_add ON desk_ticket_tags WITH CHECK (workspace_id = (SELECT scalars_api.can('desk:ticket', 'change')))`, `"public"."desk_ticket_tags"`, "add", "somebody else's"},
		{"links are deleted whoever's the record is", `ALTER POLICY scalars_delete ON desk_ticket_tags USING (workspace_id = (SELECT scalars_api.can('desk:ticket', 'change')))`, `"public"."desk_ticket_tags"`, "delete", "somebody else's"},
		{"adding with created_by", `GRANT INSERT (created_by) ON desk_ticket TO ` + at.User, ticket, "add", "created_by"},
		{"writing created_by", `GRANT UPDATE (created_by) ON desk_ticket TO ` + at.User, ticket, "change", "writing created_by"},
		{"nobody is written down", `ALTER TABLE crm_customer ALTER COLUMN created_by DROP DEFAULT`, customer, "add", "reading it back"},
		{"giving ignores whose", rewrite("scalars_api.may_give", "'{false,true}'", "'{false}'"), members, "give", ""},
		{"workspace() doesn't look for a member", rewrite("scalars_api.workspace", "IF NOT EXISTS", "IF false AND NOT EXISTS") + ";" + rewrite("scalars_api.can", "m.workspace_id = here AND ", "") + ";" + rewrite("scalars_api.all_rows", "m.workspace_id = (SELECT scalars_api.workspace())", "true"), customer, "read", "asking for a workspace of another org: works"},
		{"sub() believes any issuer", rewrite("scalars_api.signed_in", "claims -> 'iss' = pg_catalog.to_jsonb(s.issuer) AND", ""), customer, "read", ""},
		{"sub() believes any audience", rewrite("scalars_api.signed_in", "AND claims -> 'aud' ? s.audience", ""), customer, "read", ""},
		{"sub() believes a token without an end", rewrite("scalars_api.signed_in", "CASE WHEN pg_catalog.jsonb_typeof(claims -> 'exp') = 'number'", "CASE WHEN claims -> 'exp' IS NULL THEN true WHEN pg_catalog.jsonb_typeof(claims -> 'exp') = 'number'"), customer, "read", ""},
		{"sub() believes a token that ended", rewrite("scalars_api.signed_in", "- 60", "- 1e9"), customer, "read", ""},
		{"everybody may give everything", rewrite("scalars_api.may_give", "SELECT EXISTS", "SELECT true OR EXISTS"), members, "give", ""},
		{"changing one's own roles", rewrite("scalars_api.guard_member", "OLD.user_id = me OR NOT", "NOT"), members, "give", "oneself"},
		{"no guard on members", `DROP TRIGGER scalars_1_guard ON scalars_access.members`, members, "give", ""},
		{"no guard on org members", `DROP TRIGGER scalars_1_guard ON scalars_access.org_members`, orgMembers, "give", "owner"},
		{"the last owner may leave", `DROP TRIGGER scalars_3_owner ON scalars_access.org_members`, orgMembers, "delete", "last owner"},
		{"a view beside the members", `CREATE VIEW scalars_access.everybody AS SELECT * FROM scalars_access.members; GRANT SELECT ON scalars_access.everybody TO ` + at.User, "scalars_access.everybody", "relation", ""},
		{"a function beside the members", `CREATE FUNCTION scalars_access.all_customers() RETURNS SETOF crm_customer LANGUAGE sql SECURITY DEFINER AS 'SELECT * FROM crm_customer'; GRANT EXECUTE ON FUNCTION scalars_access.all_customers() TO ` + at.User, "scalars_access.all_customers()", "function", ""},
		{"walls that let everything in", `ALTER POLICY scalars_wall ON crm_customer USING (true)`, `"crm_customer"`, "rule", "scalars_wall"},
		{"a wall of members that lets everything in", `ALTER POLICY scalars_wall ON scalars_access.members USING (true)`, "scalars_access.members", "rule", "scalars_wall"},
		{"a view for who isn't signed in", `CREATE VIEW v AS SELECT * FROM crm_customer; GRANT SELECT ON v TO ` + at.User + `_anon`, "v", "relation", "isn't signed in"},
		{"a view", `CREATE VIEW v AS SELECT * FROM crm_customer; GRANT SELECT ON v TO ` + at.User, "v", "relation", ""},
	} {
		t.Run(b.name, func(t *testing.T) {
			onBoth(t, func(t *testing.T, env string) {
				pool, _ := at.New(t, env)
				mustRun(t, pool, deskJob(intp(1)))
				exec(t, pool, b.sql)
				if res := attackDesk(t, pool, 1); !found(res.Findings, b.table, b.action, b.what) {
					t.Errorf("not noticed; found\n%s", show(res.Findings))
				}
			})
		})
	}
}

// The same for the rules on a status, on the samples of the design. Drift would
// notice each as a function or trigger that changed; what a try notices names
// the table in full.
func TestStatusBreaksAreNoticed(t *testing.T) {
	expense, decision, inspection, answer := `"public"."d_expense"`, `"public"."d_decision"`, `"public"."d_inspection"`, `"public"."d_answer"`
	page := `"public"."d_page"`
	photos, answerPhotos := `"public"."d_inspection_photos"`, `"public"."d_answer_photos"`
	quiet := func(function, code, message string) string { // the error isn't raised any more
		raise := func(level string) string {
			return "RAISE " + level + " USING ERRCODE = '" + code + "', MESSAGE = '" + message + "'"
		}
		return rewrite(`scalars_rules."d:`+function+`"`, raise("EXCEPTION"), raise("DEBUG"))
	}
	fn := func(function, old, new string) string { return rewrite(`scalars_rules."d:`+function+`"`, old, new) }
	const (
		ws   = `r."workspace_id" = NEW."workspace_id" AND `
		was  = `r."workspace_id" = OLD."workspace_id" AND `
		when = ` FOR EACH ROW WHEN (row_security_active('%s'::regclass)) EXECUTE FUNCTION scalars_rules."d:%s"()`
	)
	for _, b := range []struct{ name, models, sql, table, action, what string }{
		{"no rules on a change", designExpenses, `DROP TRIGGER scalars_1_rules ON d_expense`, expense, "change", "PT409 wrong_status"},
		{"no rules on a deletion", designExpenses, `DROP TRIGGER scalars_1_rules ON d_expense`, expense, "delete", "PT409 wrong_status"},
		{"no moves", designExpenses, `DROP TRIGGER scalars_1_rules ON d_expense`, expense, "change", "PT409 wrong_move"},
		{"no rules below", designInspections, `DROP TRIGGER scalars_1_rules ON d_answer`, answer, "change", "PT409 wrong_status"},
		{"no time", designExpenses, `DROP TRIGGER scalars_2_since ON d_expense`, expense, "change", "closed_at"},
		{"a time that stays", designExpenses, fn("expense since", ":= NULL", ":= pg_catalog.now()"), expense, "change", "closed_at"},
		{"nobody changed it", wikiPages, `DROP TRIGGER scalars_2_since ON d_page`, page, "change", "updated_by doesn't follow"},
		{"a listed field is forgotten", wikiPages, fn("page since", `NEW."body" IS DISTINCT FROM OLD."body"`, "false"), page, "change", "updated_at doesn't follow a change of body"},
		{"somebody else changed it", wikiPages, fn("page since", `NEW."updated_by" := scalars_api.signed_in()`, `NEW."updated_by" := 'boss'`), page, "change", "updated_by doesn't follow"},
		{"writing who changed it", wikiPages, `GRANT UPDATE (updated_by) ON d_page TO ` + at.User, page, "change", "updated_by"},
		{"no look at a new decision", designExpenses, `DROP TRIGGER scalars_3_added ON d_decision`, decision, "add", "PT409 wrong_status"},
		{"no then", designExpenses, `DROP TRIGGER scalars_3_added ON d_decision`, decision, "add", `doesn't become`},
		{"no look at a new answer", designInspections, `DROP TRIGGER scalars_3_added ON d_answer`, answer, "add", "PT409 wrong_status"},
		{"no look at a template", designInspections, `DROP TRIGGER scalars_3_added ON d_inspection`, inspection, "add", "PT409 wrong_status"},
		{"no look at a new link", designInspections, `DROP TRIGGER scalars_3_added ON d_answer_photos`, answerPhotos, "add", "PT409 wrong_status"},
		{"no look at a link that goes", designInspections, `DROP TRIGGER scalars_1_rules ON d_inspection_photos`, photos, "delete", "PT409 wrong_status"},
		{"added is looked at before", designExpenses, fn("decision added", "RETURN NULL", "RETURN NEW") +
			`; CREATE OR REPLACE TRIGGER scalars_3_added BEFORE INSERT ON d_decision` + fmt.Sprintf(when, "d_decision", "decision added"), decision, "add", "tells"},
		{"no wrong_status", designExpenses, quiet("expense rules", "PT409", "wrong_status"), expense, "change", "PT409 wrong_status"},
		{"no wrong_status for a deletion", designExpenses, quiet("expense rules", "PT409", "wrong_status"), expense, "delete", "PT409 wrong_status"},
		{"no wrong_status for what is added", designExpenses, quiet("decision added", "PT409", "wrong_status"), decision, "add", "PT409 wrong_status"},
		{"no wrong_status for a row below", designInspections, quiet("answer rules", "PT409", "wrong_status"), answer, "change", "PT409 wrong_status"},
		{"no wrong_move", designExpenses, quiet("expense rules", "PT409", "wrong_move"), expense, "change", "PT409 wrong_move"},
		{"no not_ready", designInspections, quiet("inspection rules", "PT409", "not_ready"), inspection, "change", "PT409 not_ready"},
		{"no changed_meanwhile", designExpenses, quiet("decision added", "PT409", "changed_meanwhile"), decision, "add", "PT409 changed_meanwhile"},
		{"no not_your_own", designExpenses, quiet("decision added", "PT403", "not_your_own"), decision, "add", "PT403 not_your_own"},
		// All tries are in one transaction, which is READ COMMITTED, so none can meet this one.
		{"no needs_read_committed", designInspections, quiet("inspection rules", "PT500", "needs_read_committed"), `scalars_rules."d:inspection rules"()`, "function", "changed"},
		{"a field is forgotten", designExpenses, fn("expense rules", `NEW."amount_cents" IS DISTINCT FROM OLD."amount_cents"`, "false"), expense, "change", "PT409 wrong_status"},
		{"a note goes to any inspection", statusInspections, `DROP TRIGGER scalars_1_rules ON d_note`, `"public"."d_note"`, "change", "linking inspection to a row whose status doesn't allow it: must give PT409 wrong_status"},
		{"an answer leaves any inspection", statusInspections, fn("answer rules", `ARRAY[OLD."inspection_id", NEW."inspection_id"]`, `ARRAY[NEW."inspection_id"]`), answer, "change",
			"linking inspection to another row when the status of the old one doesn't allow it: must give PT409 wrong_status"},
		{"an answer goes to any inspection", statusInspections, fn("answer rules", `ARRAY[OLD."inspection_id", NEW."inspection_id"]`, `ARRAY[OLD."inspection_id"]`), answer, "change", "linking inspection"},
		{"an own field under a finished order", ordering, fn("item rules", "touched := edited OR", "touched := edited AND"), `"public"."d_item"`, "change", "when order.status doesn't allow it: must give PT409 wrong_status"},
		{"the wrong error", designExpenses, fn("decision added", "MESSAGE = 'not_your_own'", "MESSAGE = 'wrong_status'"), decision, "add", "PT403 not_your_own"},
		{"decisions with the rights of who adds", designExpenses, `ALTER FUNCTION scalars_rules."d:decision added"() SECURITY INVOKER`, decision, "add", "is allowed, but fails"},
		{"answers with the rights of who adds", designInspections, `ALTER FUNCTION scalars_rules."d:answer added"() SECURITY INVOKER`, answer, "add", ""},
		{"answers with the rights of who changes", designInspections, `ALTER FUNCTION scalars_rules."d:answer rules"() SECURITY INVOKER`, answer, "change", ""},
		{"deleting decisions", designExpenses, `GRANT DELETE ON d_decision TO ` + at.User, decision, "delete", "works"},
		{"a new row looks elsewhere", designExpenses, fn("decision added", ws, ""), decision, "add", ""},
		{"a new answer looks elsewhere", designInspections, fn("answer added", ws, ""), answer, "add", "is allowed, but fails"},
		{"a changed answer looks elsewhere", designInspections, fn("answer rules", was, ""), answer, "change", "is allowed, but fails"},
		{"a deleted answer looks elsewhere", designInspections, fn("answer rules", was, ""), answer, "delete", "is allowed, but fails"},
		{"a link looks elsewhere", designInspections, fn("inspection.photos added", ws, ""), photos, "add", "is allowed, but fails"},
		{"needs looks elsewhere", designInspections, fn("inspection rules", `b."workspace_id" = OLD."workspace_id" AND `, ""), inspection, "change", "is allowed, but fails"},
		{"then moves another's", designExpenses, fn("decision added", `::text WHERE `+ws, `::text WHERE `), decision, "add", "outside the workspace"},
		{"the owner of a workspace isn't bound", designExpenses, `CREATE OR REPLACE TRIGGER scalars_1_rules BEFORE UPDATE OR DELETE ON d_expense FOR EACH ROW WHEN (row_security_active('d_expense'::regclass) AND OLD.title <> 'hello') EXECUTE FUNCTION scalars_rules."d:expense rules"()`, expense, "change", "PT409 wrong_status"},
		{"finishing is refused", designInspections, fn("inspection rules", "IF EXISTS (SELECT FROM", "IF true OR EXISTS (SELECT FROM"), inspection, "change", "is allowed, but fails"},
		{"anybody may use the functions", designExpenses, `GRANT EXECUTE ON FUNCTION scalars_rules."d:expense rules"() TO PUBLIC`, `scalars_rules."d:expense rules"()`, "right", "PUBLIC"},
		{"the role may use the schema", designExpenses, `GRANT USAGE ON SCHEMA scalars_rules TO ` + at.User, `scalars_rules`, "right", "USAGE"},
	} {
		t.Run(b.name, func(t *testing.T) {
			onBoth(t, func(t *testing.T, env string) {
				pool, _ := at.New(t, env)
				raw := inWorkspaces(b.models)
				mustRun(t, pool, ownJob(raw, nil))
				exec(t, pool, b.sql)
				below := map[string]string{designExpenses: "decision", designInspections: "answer", statusInspections: "note", ordering: "review"}[b.models]
				if res := attackStatus(t, pool, raw, fewRoles, below); !found(res.Findings, b.table, b.action, b.what) {
					t.Errorf("not noticed; found\n%s", show(res.Findings))
				}
			})
		})
	}
}

// TestStatusBreaksTogether opens holes in tables that have nothing to do with
// each other, all in one database, as that takes less time.
func TestStatusBreaksTogether(t *testing.T) {
	const (
		status = `"status":{"type":"enum","values":["open","sent","done"],"$db":{"default":"open","set":"later","moves":{"open":["sent"],"sent":["done"]}}}`
		period = `"$db":{"change":{"period.open":[true]}},"period":{"type":"link","to":"period","$db":{"set":"once"}},`
		doing  = `"$db":{"change":{"done":[false]}},"done":"boolean","title":"string"`
	)
	raw := inWorkspaces(`{"period":{"open":"boolean"},"tag":{"name":"string"},
		"only":{` + period + status + `}, "beside":{` + period + `"title":"string",` + status + `},
		"tagged":{` + doing + `,"tag":{"type":"link","to":"tag"}}, "owned":{` + doing + `},
		"asks":{"status":{"type":"enum","values":["open","done"],"$db":{"default":"open","set":"later","needs":{"done":{"says.ok":["yes"]}}}}},
		"says":{"$db":{"add":{"asks.status":["open"]},"change":{"asks.status":["open"]},"delete":{"asks.status":["open"]}},"asks":{"type":"link","to":"asks"},"ok":{"type":"enum","values":["yes","no"],"nullable":true}}}`)
	forget := func(model, column string) string {
		return rewrite(`scalars_rules."d:`+model+` rules"`, `NEW."`+column+`" IS DISTINCT FROM OLD."`+column+`"`, "false") + ";\n"
	}
	onBoth(t, func(t *testing.T, env string) {
		pool, admin := at.New(t, env)
		mustRun(t, pool, ownJob(raw, nil))
		exec(t, pool, forget("only", "status")+forget("beside", "status")+forget("tagged", "tag_id")+rewrite(`scalars_rules."d:asks rules"`, "IS NOT TRUE", "IS FALSE"))
		exec(t, admin, `ALTER FUNCTION scalars_rules."d:owned rules"() OWNER TO `+at.User)
		res := attackStatus(t, pool, raw, fewRoles, "")
		for _, w := range []struct{ table, action, what string }{
			{`"public"."d_only"`, "change", `changing status from "open" to "sent" when period.open doesn't allow it: must give PT409 wrong_status`},
			{`"public"."d_beside"`, "change", `changing status from "open" to "sent" when period.open doesn't allow it: must give PT409 wrong_status`},
			{`"public"."d_tagged"`, "change", `changing tag when done doesn't allow it: must give PT409 wrong_status`},
			{`"public"."d_asks"`, "change", `when ok of a d:says below is empty: must give PT409 not_ready`},
			{`scalars_rules."d:owned rules"()`, "function", "belongs to " + at.User},
		} {
			if !found(res.Findings, w.table, w.action, w.what) {
				t.Errorf("%s: %s: not noticed", w.table, w.what)
			}
		}
		if found(res.Findings, "scalars_rules", "", "") {
			t.Error("the schema is as it was")
		}
		exec(t, admin, `ALTER SCHEMA scalars_rules OWNER TO `+at.User)
		if res := attackStatus(t, pool, raw, fewRoles, ""); !found(res.Findings, "scalars_rules", "right", "belongs to the signed-in role") {
			t.Errorf("the owner of the schema: not noticed; found\n%s", show(res.Findings))
		}
	})
}

// The signed-in role is the server's, so this one has a role of its own.
func TestBreakBypass(t *testing.T) {
	const role = "scalars_test_bypass"
	onBoth(t, func(t *testing.T, env string) {
		_, server := at.New(t, env) // outlives the database below
		t.Cleanup(func() {
			for _, r := range []string{role, role + "_anon"} {
				_, _ = server.Exec(context.Background(), `DROP ROLE IF EXISTS `+r)
			}
		})
		t.Run("", func(t *testing.T) {
			pool, admin := at.New(t, env)
			exec(t, admin, apiRoles(t, role, ""))
			job := deskJob(intp(1))
			job.UserRole = role
			mustRun(t, pool, job)
			exec(t, admin, `ALTER ROLE `+role+` BYPASSRLS`)
			if res := attackDesk(t, pool, 1); !found(res.Findings, role, "role", "BYPASSRLS") || !found(res.Findings, `"public"."crm_customer"`, "read", "rows more") {
				t.Error(show(res.Findings))
			}
		})
	})
}

// In the sign-in-service deployment every request runs as the issuer-named
// role, which is granted the signed-in role, not as the signed-in role itself.
// A BYPASSRLS on it gets past the rules, so apply refuses it and attack reports
// it, exactly as for the signed-in role (TestBreakBypass). A clean issuer role
// raises nothing.
func TestIssuerRoleIsChecked(t *testing.T) {
	const user = "scalars_test_issrole"
	const issuer = "scalars_test_issrole_iss"
	onBoth(t, func(t *testing.T, env string) {
		_, server := at.New(t, env) // outlives the database below
		t.Cleanup(func() {
			for _, r := range []string{issuer, user, user + "_anon"} {
				_, _ = server.Exec(context.Background(), `DROP ROLE IF EXISTS `+pgx.Identifier{r}.Sanitize())
			}
		})
		t.Run("", func(t *testing.T) {
			ctx := context.Background()
			pool, admin := at.New(t, env)
			exec(t, admin, apiRoles(t, user, issuer))
			job := deskJob(intp(1))
			job.UserRole, job.Issuer = user, issuer
			mustRun(t, pool, job)
			s := access.Settings{UserRole: user, Issuer: issuer, Audience: at.Aud}
			if err := access.Ready(ctx, pool, s); err != nil {
				t.Fatalf("a clean issuer role should be ready: %v", err)
			}
			if clean := attackDesk(t, pool, 1); found(clean.Findings, issuer, "role", "") {
				t.Errorf("a clean issuer role should raise nothing: %s", show(clean.Findings))
			}
			exec(t, admin, `ALTER ROLE `+pgx.Identifier{issuer}.Sanitize()+` BYPASSRLS`)
			if err := access.Ready(ctx, pool, s); codeOf(err) != scalarsdb.APINotPrepared || !strings.Contains(err.Error(), issuer) {
				t.Errorf("apply should refuse a BYPASSRLS issuer role, got %v", err)
			}
			if res := attackDesk(t, pool, 1); !found(res.Findings, issuer, "role", "BYPASSRLS") {
				t.Errorf("attack missed a BYPASSRLS issuer role: %s", show(res.Findings))
			}
		})
	})
}

// With the wall in place, a careless rule for everything on every table opens
// what the roles keep closed, but no other workspace.
func TestCarelessRuleStaysInside(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		mustRun(t, pool, deskJob(intp(1)))
		exec(t, pool, `DO $$ DECLARE t regclass; BEGIN FOR t IN SELECT oid FROM pg_class WHERE relkind = 'r' AND relnamespace::regnamespace::text IN ('public', 'scalars_access')
			AND oid::regclass::text NOT IN ('ops_vault', 'ref_nation') LOOP
			EXECUTE format('CREATE POLICY careless ON %s TO PUBLIC USING (true) WITH CHECK (true)', t); END LOOP; END $$`)
		res := attackDesk(t, pool, 1)
		if len(res.Findings) == 0 {
			t.Error("nothing found about the roles")
		}
		for _, f := range res.Findings {
			what := strings.Replace(f.What, "an id that another workspace has", "", 1)
			for _, bad := range []string{"another", "rows more", "outside", "without a workspace"} {
				if strings.Contains(what, bad) {
					t.Errorf("%+v", f)
				}
			}
		}
	})
}

// stopper cancels a run once so many statements have ended.
type stopper struct {
	left int
	stop context.CancelFunc
}

func (s *stopper) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}
func (s *stopper) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {
	if s.stop == nil {
		return
	}
	if s.left--; s.left == 0 {
		s.stop()
	}
}

// A run is stopped after every single statement. Whatever it leaves, nobody
// sees more than before or after.
func TestCrashLeavesNoHole(t *testing.T) {
	ctx := context.Background()
	onBoth(t, func(t *testing.T, env string) {
		for _, way := range [][2]int{{0, 1}, {1, 2}, {2, 3}, {3, 4}, {3, 2}, {2, 1}, {1, 0}} {
			t.Run(fmt.Sprint(way), func(t *testing.T) {
				t.Parallel()
				pool, admin := at.New(t, env)
				exec(t, admin, lookSQL)
				from, to := way[0], way[1]
				first := deskJob(intp(from))
				first.ConfirmDestroy = true
				if from > 0 {
					mustRun(t, pool, first)
					orgsAndRows(t, pool, from)
				}
				job := deskJob(intp(to))
				job.ConfirmDestroy = true
				if to < from {
					job.Action = scalarsdb.Rollback
				}

				trace := &stopper{}
				cfg := pool.Config().Copy()
				cfg.ConnConfig.Tracer = trace
				cfg.MaxConns = 1
				traced, err := pgxpool.NewWithConfig(ctx, cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer traced.Close()

				before := seen(t, pool)
				if from > 0 && (before["lead"].tables < 3 || before["reporter"].tables == 0 || before["lead"].deletes < 3) {
					t.Fatalf("the test sees too little: %+v", before)
				}
				type look struct {
					after int
					sees  map[string]view
				}
				var looks []look
				state, stops := position(t, pool), 0
				for n := 1; ; n++ {
					rctx, cancel := context.WithCancel(ctx)
					trace.left, trace.stop = n, cancel
					_, err := scalarsdb.Run(rctx, job, traced)
					trace.stop = nil
					cancel()
					if err == nil {
						break
					}
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("stopped after %d statements: %v", n, err)
					}
					stops++
					looks = append(looks, look{n, seen(t, pool)})
					if now := position(t, pool); now != state { // part of it stays: stop at each statement of the rest too
						state, n = now, 0
					}
					if stops > 2000 {
						t.Fatal("it never ends")
					}
				}
				if stops < 5 {
					t.Errorf("stopped only %d times", stops)
				}
				after := seen(t, pool)
				for _, l := range looks {
					for who, v := range l.sees {
						if v.others > 0 {
							t.Errorf("stopped after %d: %s reaches %d rows of others", l.after, who, v.others)
						}
						if v.tables > max(before[who].tables, after[who].tables) || v.deletes > max(before[who].deletes, after[who].deletes) {
							t.Errorf("stopped after %d: %s %+v, before %+v, after %+v", l.after, who, v, before[who], after[who])
						}
					}
				}
				if to > 0 {
					exec(t, pool, `DELETE FROM scalars_access.orgs`)
					exec(t, pool, `DELETE FROM ref_nation`)
					if res := attackDesk(t, pool, to); len(res.Findings) > 0 {
						t.Error(show(res.Findings))
					}
				}
			})
		}
	})
}

// position is how far the history says a database is.
func position(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var there bool
	if err := pool.QueryRow(context.Background(), `SELECT to_regclass('scalars_db.revisions') IS NOT NULL`).Scan(&there); err != nil {
		t.Fatal(err)
	}
	if !there {
		return ""
	}
	var s *string
	if err := pool.QueryRow(context.Background(), `SELECT string_agg(to_jsonb(h)::text, '|') FROM scalars_db.revisions h`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	if s == nil {
		return ""
	}
	return *s
}

var crashWorkspaces = map[string]string{
	"lead":     "01980000-0000-7000-8000-00000000000a",
	"reporter": "01980000-0000-7000-8000-00000000000a",
	"other":    "01980000-0000-7000-8000-00000000000b",
}

// orgsAndRows adds two orgs with rows in every table a person could look for.
func orgsAndRows(t *testing.T, pool *pgxpool.Pool, version int) {
	t.Helper()
	if _, err := scalarsdb.ApplyRoles(context.Background(), deskRoles(version), false, pool); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `INSERT INTO ref_nation (code, name) VALUES ('US', 'x')`)
	for i, w := range []string{"a", "b"} {
		id := "01980000-0000-7000-8000-00000000000" + w
		exec(t, pool, `INSERT INTO scalars_access.orgs VALUES ($1, 'x')`, id)
		exec(t, pool, `INSERT INTO scalars_access.workspaces (id, org_id, name) VALUES ($1, $1, 'x')`, id)
		for who, role := range map[string]string{"lead": "lead", "reporter": "reporter", "other": "lead"} {
			if crashWorkspaces[who] != id {
				continue
			}
			org := "member"
			if who != "reporter" {
				org = "owner"
			}
			exec(t, pool, `INSERT INTO scalars_access.org_members VALUES ($1, $2, $3)`, id, who, org)
			exec(t, pool, `INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES ($1, $2, ARRAY[$3])`, id, who, role)
		}
		exec(t, pool, `INSERT INTO crm_customer (workspace_id, name, email, country_id) SELECT $1, 'x', 'a@b.co', id FROM ref_nation`, id)
		ticket := map[int]string{1: "desk_ticket", 2: "desk_case", 3: "help_case", 4: "help_case"}[version]
		more, value := "", ""
		if version > 1 {
			more, value = ", priority", ", 1"
		}
		for n := range 2 + i {
			exec(t, pool, `INSERT INTO `+ticket+` (workspace_id, title, year, number, status`+more+`) VALUES ($1, 'x', 2026, $2, 'open'`+value+`)`, id, n)
		}
	}
}

// view is what somebody reaches: how many tables with rows, how many rows a
// DELETE takes, and how many rows of other workspaces.
type view struct{ tables, deletes, others int }

// lookSQL does it all in one call, as whoever calls it, and undoes it.
const lookSQL = `CREATE SCHEMA look; GRANT USAGE ON SCHEMA look TO PUBLIC;
CREATE FUNCTION look.around(ws uuid, OUT tables int, OUT deletes int, OUT others int) LANGUAGE plpgsql AS $$
DECLARE t text; has boolean; n int; o int;
BEGIN
	tables := 0; deletes := 0; others := 0;
	FOR t, has IN SELECT c.oid::regclass::text, EXISTS (SELECT FROM pg_attribute a WHERE a.attrelid = c.oid AND attname = 'workspace_id' AND NOT attisdropped)
		FROM pg_class c WHERE relkind = 'r' AND relnamespace = 'public'::regnamespace
	LOOP
		BEGIN
			EXECUTE format('SELECT count(*), count(*) FILTER (WHERE %s) FROM %s', CASE WHEN has THEN format('workspace_id <> %L', ws) ELSE 'false' END, t) INTO n, o;
			IF n > 0 THEN tables := tables + 1; END IF;
			others := others + o;
		EXCEPTION WHEN OTHERS THEN NULL;
		END;
		n := 0;
		BEGIN
			EXECUTE 'DELETE FROM ' || t;
			GET DIAGNOSTICS n = ROW_COUNT;
			RAISE 'undo';
		EXCEPTION WHEN OTHERS THEN deletes := deletes + n;
		END;
	END LOOP;
END $$; GRANT EXECUTE ON FUNCTION look.around(uuid) TO PUBLIC`

func seen(t *testing.T, pool *pgxpool.Pool) map[string]view {
	t.Helper()
	ctx := context.Background()
	out := map[string]view{}
	if tableExists(t, pool, "scalars_access.members") {
		for who, id := range crashWorkspaces {
			var v view
			if err := at.By(who, id).Do(ctx, pool, func(tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT * FROM look.around($1)`, id).Scan(&v.tables, &v.deletes, &v.others)
			}); err != nil {
				t.Fatal(err)
			}
			out[who] = v
		}
	}
	return out
}

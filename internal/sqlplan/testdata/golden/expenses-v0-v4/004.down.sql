DROP TABLE "expenses_claim_receipts";
CREATE OR REPLACE FUNCTION "scalars_rules"."expenses:file linked"() RETURNS SETOF uuid LANGUAGE plpgsql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
#variable_conflict use_variable
DECLARE
  here uuid;
  me text;
  mine text[];
BEGIN
  IF NOT scalars_api.reads_linked('expenses:file') THEN
    RETURN;
  END IF;
  here := scalars_api.workspace();
  me := scalars_api.sub();
  SELECT m.roles INTO mine FROM scalars_access.members m WHERE m.workspace_id = here AND m.user_id = me;
END
$rules$;
DROP FUNCTION "scalars_rules"."expenses:claim.receipts rules"();
DROP FUNCTION "scalars_rules"."expenses:claim.receipts links"();
DROP FUNCTION "scalars_rules"."expenses:claim.receipts added"();
ALTER TABLE "expenses_file" DROP COLUMN "name";
DROP TABLE "expenses_file";
DROP FUNCTION "scalars_rules"."expenses:file linked"();
DROP POLICY IF EXISTS scalars_wall ON "expenses_claim";
DROP POLICY IF EXISTS scalars_read ON "expenses_claim";
DROP POLICY IF EXISTS scalars_add ON "expenses_claim";
DROP POLICY IF EXISTS scalars_change ON "expenses_claim";
DROP POLICY IF EXISTS scalars_delete ON "expenses_claim";
REVOKE ALL ON "expenses_claim" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "expenses_claim" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "expenses_claim" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:claim', 'read')) AND ((SELECT scalars_api.all_rows('expenses:claim', 'read')) OR "created_by" = (SELECT scalars_api.sub()) OR "id" IN (SELECT "scalars_rules"."expenses:claim linked"())));
CREATE POLICY scalars_add ON "expenses_claim" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('expenses:claim', 'add')));
CREATE POLICY scalars_change ON "expenses_claim" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:claim', 'change')) AND ((SELECT scalars_api.all_rows('expenses:claim', 'change')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "expenses_claim" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:claim', 'delete')) AND ((SELECT scalars_api.all_rows('expenses:claim', 'delete')) OR "created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, DELETE, INSERT ("id", "title", "spent_on", "category", "amount_cents", "currency", "comment"), UPDATE ("title", "spent_on", "category", "amount_cents", "currency", "comment", "state") ON "expenses_claim" TO "app_user";
DELETE FROM scalars_api.models;
INSERT INTO scalars_api.models (model, access) VALUES ('expenses:claim', 'workspace'), ('expenses:decision', 'workspace'), ('expenses:payment', 'workspace');
UPDATE scalars_api.rights SET actions = '{}', own = '{}', linked = false WHERE model IN ('expenses:file');

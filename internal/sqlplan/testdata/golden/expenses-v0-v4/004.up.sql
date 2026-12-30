CREATE TABLE "expenses_claim_receipts" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "claim_id" scalars.uuid_v7 NOT NULL,
  "file_id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "expenses_claim_receipts_pkey" PRIMARY KEY ("workspace_id", "claim_id", "file_id")
);
ALTER TABLE "expenses_claim_receipts" ENABLE ROW LEVEL SECURITY;
CREATE TABLE "expenses_file" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "created_by" text DEFAULT scalars_api.signed_in(),
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "name" scalars.string NOT NULL,
  CONSTRAINT "expenses_file_pkey" PRIMARY KEY ("workspace_id", "id")
);
ALTER TABLE "expenses_file" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "expenses_claim_receipts" ADD CONSTRAINT "expenses_claim_receipts_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "expenses_claim_receipts" ADD CONSTRAINT "expenses_claim_receipts_claim_id_fkey" FOREIGN KEY ("workspace_id", "claim_id") REFERENCES "expenses_claim" ("workspace_id", "id") ON DELETE CASCADE;
ALTER TABLE "expenses_claim_receipts" ADD CONSTRAINT "expenses_claim_receipts_file_id_fkey" FOREIGN KEY ("workspace_id", "file_id") REFERENCES "expenses_file" ("workspace_id", "id") ON DELETE NO ACTION;
ALTER TABLE "expenses_file" ADD CONSTRAINT "expenses_file_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
CREATE INDEX "expenses_claim_receipts_file_id_idx" ON "expenses_claim_receipts" ("workspace_id", "file_id");
CREATE FUNCTION "scalars_rules"."expenses:claim.receipts rules"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  k record;
  seen uuid[];
  edited boolean;
BEGIN
  IF TG_OP = 'DELETE' THEN
    FOR k IN SELECT r."id" AS id, r."state"::text AS s1 FROM "public"."expenses_claim" r WHERE r."workspace_id" = OLD."workspace_id" AND r."id" = OLD."claim_id" FOR SHARE LOOP
      IF (k.s1 = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
        RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('expenses:claim: "state" is "', k.s1, '", and "change" of expenses:claim allows only ', '"draft"');
      END IF;
    END LOOP;
    RETURN OLD;
  END IF;
  edited := NEW."workspace_id" IS DISTINCT FROM OLD."workspace_id"
    OR NEW."claim_id" IS DISTINCT FROM OLD."claim_id"
    OR NEW."file_id" IS DISTINCT FROM OLD."file_id";
  IF edited THEN
    seen := '{}';
    FOR k IN SELECT r."id" AS id, r."state"::text AS s1 FROM "public"."expenses_claim" r WHERE r."workspace_id" = OLD."workspace_id" AND r."id" = ANY (ARRAY[OLD."claim_id", NEW."claim_id"]) ORDER BY r."id" FOR SHARE LOOP
      seen := seen || k.id::uuid;
      IF (k.s1 = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
        RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('expenses:claim: "state" is "', k.s1, '", and "change" of expenses:claim allows only ', '"draft"');
      END IF;
    END LOOP;
    IF NEW."claim_id" IS NOT NULL AND NEW."claim_id" IS DISTINCT FROM OLD."claim_id" AND NEW."claim_id" <> ALL (seen) THEN
      RAISE EXCEPTION USING ERRCODE = '23503', MESSAGE = 'insert or update on table "expenses_claim_receipts" violates foreign key constraint "expenses_claim_receipts_claim_id_fkey"';
    END IF;
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:claim.receipts rules"() FROM PUBLIC;
CREATE TRIGGER scalars_1_rules BEFORE UPDATE OR DELETE ON "public"."expenses_claim_receipts" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_claim_receipts"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:claim.receipts rules"();
CREATE FUNCTION "scalars_rules"."expenses:claim.receipts added"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  k record;
BEGIN
  FOR k IN SELECT r."id" AS id, r."state"::text AS s1 FROM "public"."expenses_claim" r WHERE r."workspace_id" = NEW."workspace_id" AND r."id" = NEW."claim_id" FOR SHARE LOOP
    IF (k.s1 = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
      RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('expenses:claim: "state" is "', k.s1, '", and "change" of expenses:claim allows only ', '"draft"');
    END IF;
  END LOOP;
  RETURN NULL;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:claim.receipts added"() FROM PUBLIC;
CREATE TRIGGER scalars_3_added AFTER INSERT ON "public"."expenses_claim_receipts" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_claim_receipts"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:claim.receipts added"();
DROP POLICY IF EXISTS scalars_wall ON "expenses_claim";
DROP POLICY IF EXISTS scalars_read ON "expenses_claim";
DROP POLICY IF EXISTS scalars_add ON "expenses_claim";
DROP POLICY IF EXISTS scalars_change ON "expenses_claim";
DROP POLICY IF EXISTS scalars_delete ON "expenses_claim";
REVOKE ALL ON "expenses_claim" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "expenses_claim" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "expenses_claim" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:claim', 'read')) AND ((SELECT scalars_api.all_rows('expenses:claim', 'read')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_add ON "expenses_claim" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('expenses:claim', 'add')));
CREATE POLICY scalars_change ON "expenses_claim" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:claim', 'change')) AND "created_by" = (SELECT scalars_api.sub()));
CREATE POLICY scalars_delete ON "expenses_claim" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:claim', 'delete')) AND "created_by" = (SELECT scalars_api.sub()));
GRANT SELECT, DELETE, INSERT ("id", "title", "spent_on", "category", "amount_cents", "currency", "comment"), UPDATE ("title", "spent_on", "category", "amount_cents", "currency", "comment", "state") ON "expenses_claim" TO "app_user";
REVOKE ALL ON "expenses_claim_receipts" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "expenses_claim_receipts" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "expenses_claim_receipts" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:claim', 'read')) AND ((SELECT scalars_api.all_rows('expenses:claim', 'read')) OR EXISTS (SELECT FROM "expenses_claim" p WHERE p."workspace_id" = "expenses_claim_receipts"."workspace_id" AND p."id" = "expenses_claim_receipts"."claim_id" AND p."created_by" = (SELECT scalars_api.sub()))));
CREATE POLICY scalars_add ON "expenses_claim_receipts" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('expenses:claim', 'change')) AND EXISTS (SELECT FROM "expenses_claim" p WHERE p."workspace_id" = "expenses_claim_receipts"."workspace_id" AND p."id" = "expenses_claim_receipts"."claim_id" AND p."created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "expenses_claim_receipts" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:claim', 'change')) AND EXISTS (SELECT FROM "expenses_claim" p WHERE p."workspace_id" = "expenses_claim_receipts"."workspace_id" AND p."id" = "expenses_claim_receipts"."claim_id" AND p."created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, DELETE, INSERT ("claim_id", "file_id") ON "expenses_claim_receipts" TO "app_user";
REVOKE ALL ON "expenses_file" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "expenses_file" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "expenses_file" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:file', 'read')) AND ((SELECT scalars_api.all_rows('expenses:file', 'read')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_add ON "expenses_file" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('expenses:file', 'add')));
CREATE POLICY scalars_change ON "expenses_file" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:file', 'change')) AND ((SELECT scalars_api.all_rows('expenses:file', 'change')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "expenses_file" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:file', 'delete')) AND ((SELECT scalars_api.all_rows('expenses:file', 'delete')) OR "created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, DELETE, INSERT ("id", "name"), UPDATE ("name") ON "expenses_file" TO "app_user";
DELETE FROM scalars_api.models;
INSERT INTO scalars_api.models (model, access) VALUES ('expenses:claim', 'workspace'), ('expenses:decision', 'workspace'), ('expenses:payment', 'workspace'), ('expenses:file', 'workspace');

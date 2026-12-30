ALTER TABLE "desk_case" DROP COLUMN "priority";
DROP TRIGGER scalars_0_links ON "public"."desk_case";
DROP FUNCTION "scalars_rules"."desk:case links"();
CREATE FUNCTION "scalars_rules"."desk:case links"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
BEGIN
  IF NEW."customer_id" IS NOT NULL AND (TG_OP = 'INSERT' OR NEW."customer_id" IS DISTINCT FROM OLD."customer_id") AND scalars_api.reads_linked('crm:customer')
    AND NOT EXISTS (SELECT FROM "public"."crm_customer" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."customer_id" AND p."created_by" = scalars_api.sub())
    AND NOT EXISTS (SELECT FROM "scalars_rules"."crm:customer linked"() x WHERE x = NEW."customer_id")
  THEN
    RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = 'new row violates row-level security policy for table "desk_case"';
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."desk:case links"() FROM PUBLIC;
CREATE TRIGGER scalars_0_links BEFORE INSERT OR UPDATE ON "public"."desk_case" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."desk_case"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."desk:case links"();
ALTER TABLE "desk_case" RENAME TO "desk_ticket";
ALTER TABLE "desk_case_tags" RENAME TO "desk_ticket_tags";
ALTER TABLE "desk_ticket_tags" RENAME COLUMN "case_id" TO "ticket_id";
ALTER TABLE "desk_ticket" RENAME CONSTRAINT "desk_case_pkey" TO "desk_ticket_pkey";
ALTER TABLE "desk_ticket" RENAME CONSTRAINT "desk_case_status_check" TO "desk_ticket_status_check";
ALTER TABLE "desk_ticket" RENAME CONSTRAINT "desk_case_workspace_id_fkey" TO "desk_ticket_workspace_id_fkey";
ALTER TABLE "desk_ticket" RENAME CONSTRAINT "desk_case_customer_id_fkey" TO "desk_ticket_customer_id_fkey";
ALTER TABLE "desk_ticket" RENAME CONSTRAINT "desk_case_assignee_fkey" TO "desk_ticket_assignee_fkey";
ALTER TABLE "desk_ticket" RENAME CONSTRAINT "desk_case__year__number_key" TO "desk_ticket__year__number_key";
ALTER INDEX "desk_case_customer_id_idx" RENAME TO "desk_ticket_customer_id_idx";
ALTER INDEX "desk_case_assignee_idx" RENAME TO "desk_ticket_assignee_idx";
ALTER TABLE "desk_ticket_tags" RENAME CONSTRAINT "desk_case_tags_pkey" TO "desk_ticket_tags_pkey";
ALTER TABLE "desk_ticket_tags" RENAME CONSTRAINT "desk_case_tags_workspace_id_fkey" TO "desk_ticket_tags_workspace_id_fkey";
ALTER TABLE "desk_ticket_tags" RENAME CONSTRAINT "desk_case_tags_case_id_fkey" TO "desk_ticket_tags_ticket_id_fkey";
ALTER TABLE "desk_ticket_tags" RENAME CONSTRAINT "desk_case_tags_tag_id_fkey" TO "desk_ticket_tags_tag_id_fkey";
ALTER INDEX "desk_case_tags_tag_id_idx" RENAME TO "desk_ticket_tags_tag_id_idx";
CREATE OR REPLACE FUNCTION "scalars_rules"."crm:customer linked"() RETURNS SETOF uuid LANGUAGE plpgsql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
#variable_conflict use_variable
DECLARE
  here uuid;
  me text;
  mine text[];
BEGIN
  IF NOT scalars_api.reads_linked('crm:customer') THEN
    RETURN;
  END IF;
  here := scalars_api.workspace();
  me := scalars_api.sub();
  SELECT m.roles INTO mine FROM scalars_access.members m WHERE m.workspace_id = here AND m.user_id = me;
  IF scalars_api.allows(mine, 'crm:contact', 'read', true) THEN
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."crm_contact" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'crm:contact', 'read', false) THEN
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."crm_contact" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL AND x."created_by" = me;
  END IF;
  IF scalars_api.allows(mine, 'desk:case', 'read', true) THEN
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."desk_ticket" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'desk:case', 'read', false) THEN
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."desk_ticket" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL AND x."created_by" = me;
  END IF;
END
$rules$;
CREATE OR REPLACE FUNCTION "scalars_rules"."desk:tag linked"() RETURNS SETOF uuid LANGUAGE plpgsql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
#variable_conflict use_variable
DECLARE
  here uuid;
  me text;
  mine text[];
BEGIN
  IF NOT scalars_api.reads_linked('desk:tag') THEN
    RETURN;
  END IF;
  here := scalars_api.workspace();
  me := scalars_api.sub();
  SELECT m.roles INTO mine FROM scalars_access.members m WHERE m.workspace_id = here AND m.user_id = me;
  IF scalars_api.allows(mine, 'desk:case', 'read', true) THEN
    RETURN QUERY SELECT x."tag_id"::pg_catalog.uuid FROM "public"."desk_ticket_tags" x WHERE x."workspace_id" = here AND x."tag_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'desk:case', 'read', false) THEN
    RETURN QUERY SELECT x."tag_id"::pg_catalog.uuid FROM "public"."desk_ticket_tags" x WHERE x."workspace_id" = here AND x."tag_id" IS NOT NULL AND EXISTS (SELECT FROM "public"."desk_ticket" p WHERE p."workspace_id" = here AND p."id" = x."ticket_id" AND p."created_by" = me);
  END IF;
END
$rules$;
DROP TRIGGER scalars_0_links ON "public"."desk_ticket";
DROP FUNCTION "scalars_rules"."desk:case links"();
DROP TRIGGER scalars_0_links ON "public"."desk_ticket_tags";
DROP FUNCTION "scalars_rules"."desk:case.tags links"();
CREATE FUNCTION "scalars_rules"."desk:ticket links"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
BEGIN
  IF NEW."customer_id" IS NOT NULL AND (TG_OP = 'INSERT' OR NEW."customer_id" IS DISTINCT FROM OLD."customer_id") AND scalars_api.reads_linked('crm:customer')
    AND NOT EXISTS (SELECT FROM "public"."crm_customer" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."customer_id" AND p."created_by" = scalars_api.sub())
    AND NOT EXISTS (SELECT FROM "scalars_rules"."crm:customer linked"() x WHERE x = NEW."customer_id")
  THEN
    RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = 'new row violates row-level security policy for table "desk_ticket"';
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."desk:ticket links"() FROM PUBLIC;
CREATE TRIGGER scalars_0_links BEFORE INSERT OR UPDATE ON "public"."desk_ticket" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."desk_ticket"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."desk:ticket links"();
CREATE FUNCTION "scalars_rules"."desk:ticket.tags links"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
BEGIN
  IF NEW."tag_id" IS NOT NULL AND (TG_OP = 'INSERT' OR NEW."tag_id" IS DISTINCT FROM OLD."tag_id") AND scalars_api.reads_linked('desk:tag')
    AND NOT EXISTS (SELECT FROM "public"."desk_tag" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."tag_id" AND p."created_by" = scalars_api.sub())
    AND NOT EXISTS (SELECT FROM "scalars_rules"."desk:tag linked"() x WHERE x = NEW."tag_id")
  THEN
    RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = 'new row violates row-level security policy for table "desk_ticket_tags"';
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."desk:ticket.tags links"() FROM PUBLIC;
CREATE TRIGGER scalars_0_links BEFORE INSERT OR UPDATE ON "public"."desk_ticket_tags" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."desk_ticket_tags"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."desk:ticket.tags links"();
CREATE OR REPLACE FUNCTION "scalars_rules"."crm:customer linked"() RETURNS SETOF uuid LANGUAGE plpgsql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
#variable_conflict use_variable
DECLARE
  here uuid;
  me text;
  mine text[];
BEGIN
  IF NOT scalars_api.reads_linked('crm:customer') THEN
    RETURN;
  END IF;
  here := scalars_api.workspace();
  me := scalars_api.sub();
  SELECT m.roles INTO mine FROM scalars_access.members m WHERE m.workspace_id = here AND m.user_id = me;
  IF scalars_api.allows(mine, 'crm:contact', 'read', true) THEN
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."crm_contact" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'crm:contact', 'read', false) THEN
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."crm_contact" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL AND x."created_by" = me;
  END IF;
  IF scalars_api.allows(mine, 'desk:ticket', 'read', true) THEN
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."desk_ticket" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'desk:ticket', 'read', false) THEN
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."desk_ticket" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL AND x."created_by" = me;
  END IF;
END
$rules$;
CREATE OR REPLACE FUNCTION "scalars_rules"."desk:tag linked"() RETURNS SETOF uuid LANGUAGE plpgsql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
#variable_conflict use_variable
DECLARE
  here uuid;
  me text;
  mine text[];
BEGIN
  IF NOT scalars_api.reads_linked('desk:tag') THEN
    RETURN;
  END IF;
  here := scalars_api.workspace();
  me := scalars_api.sub();
  SELECT m.roles INTO mine FROM scalars_access.members m WHERE m.workspace_id = here AND m.user_id = me;
  IF scalars_api.allows(mine, 'desk:ticket', 'read', true) THEN
    RETURN QUERY SELECT x."tag_id"::pg_catalog.uuid FROM "public"."desk_ticket_tags" x WHERE x."workspace_id" = here AND x."tag_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'desk:ticket', 'read', false) THEN
    RETURN QUERY SELECT x."tag_id"::pg_catalog.uuid FROM "public"."desk_ticket_tags" x WHERE x."workspace_id" = here AND x."tag_id" IS NOT NULL AND EXISTS (SELECT FROM "public"."desk_ticket" p WHERE p."workspace_id" = here AND p."id" = x."ticket_id" AND p."created_by" = me);
  END IF;
END
$rules$;
DROP POLICY IF EXISTS scalars_wall ON "desk_ticket";
DROP POLICY IF EXISTS scalars_read ON "desk_ticket";
DROP POLICY IF EXISTS scalars_add ON "desk_ticket";
DROP POLICY IF EXISTS scalars_change ON "desk_ticket";
DROP POLICY IF EXISTS scalars_delete ON "desk_ticket";
REVOKE ALL ON "desk_ticket" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "desk_ticket" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "desk_ticket" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:ticket', 'read')) AND ((SELECT scalars_api.all_rows('desk:ticket', 'read')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_add ON "desk_ticket" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('desk:ticket', 'add')));
CREATE POLICY scalars_change ON "desk_ticket" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:ticket', 'change')) AND ((SELECT scalars_api.all_rows('desk:ticket', 'change')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "desk_ticket" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:ticket', 'delete')) AND ((SELECT scalars_api.all_rows('desk:ticket', 'delete')) OR "created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, DELETE, INSERT ("id", "title", "year", "number", "status", "customer_id", "assignee"), UPDATE ("title", "year", "number", "status", "customer_id", "assignee") ON "desk_ticket" TO "app_user";
DROP POLICY IF EXISTS scalars_wall ON "desk_ticket_tags";
DROP POLICY IF EXISTS scalars_read ON "desk_ticket_tags";
DROP POLICY IF EXISTS scalars_add ON "desk_ticket_tags";
DROP POLICY IF EXISTS scalars_change ON "desk_ticket_tags";
DROP POLICY IF EXISTS scalars_delete ON "desk_ticket_tags";
REVOKE ALL ON "desk_ticket_tags" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "desk_ticket_tags" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "desk_ticket_tags" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:ticket', 'read')) AND ((SELECT scalars_api.all_rows('desk:ticket', 'read')) OR EXISTS (SELECT FROM "desk_ticket" p WHERE p."workspace_id" = "desk_ticket_tags"."workspace_id" AND p."id" = "desk_ticket_tags"."ticket_id" AND p."created_by" = (SELECT scalars_api.sub()))));
CREATE POLICY scalars_add ON "desk_ticket_tags" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('desk:ticket', 'change')) AND ((SELECT scalars_api.all_rows('desk:ticket', 'change')) OR EXISTS (SELECT FROM "desk_ticket" p WHERE p."workspace_id" = "desk_ticket_tags"."workspace_id" AND p."id" = "desk_ticket_tags"."ticket_id" AND p."created_by" = (SELECT scalars_api.sub()))));
CREATE POLICY scalars_delete ON "desk_ticket_tags" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:ticket', 'change')) AND ((SELECT scalars_api.all_rows('desk:ticket', 'change')) OR EXISTS (SELECT FROM "desk_ticket" p WHERE p."workspace_id" = "desk_ticket_tags"."workspace_id" AND p."id" = "desk_ticket_tags"."ticket_id" AND p."created_by" = (SELECT scalars_api.sub()))));
GRANT SELECT, DELETE, INSERT ("ticket_id", "tag_id") ON "desk_ticket_tags" TO "app_user";
DELETE FROM scalars_api.models;
INSERT INTO scalars_api.models (model, access) VALUES ('ref:nation', 'shared'), ('ops:vault', 'private'), ('crm:customer', 'workspace'), ('crm:contact', 'workspace'), ('desk:ticket', 'workspace'), ('desk:tag', 'workspace');
DELETE FROM scalars_api.rights WHERE model IN ('desk:ticket');
UPDATE scalars_api.rights r SET model = '>' || m.new FROM (VALUES ('desk:case', 'desk:ticket')) m(old, new) WHERE r.model = m.old;
UPDATE scalars_api.rights SET model = pg_catalog.substr(model, 2) WHERE pg_catalog.starts_with(model, '>');

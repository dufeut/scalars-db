CREATE TABLE "desk_note" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "created_by" text DEFAULT scalars_api.signed_in(),
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "text" scalars.string NOT NULL,
  "case_id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "desk_note_pkey" PRIMARY KEY ("workspace_id", "id")
);
ALTER TABLE "desk_note" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "desk_note" ADD CONSTRAINT "desk_note_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "desk_note" ADD CONSTRAINT "desk_note_case_id_fkey" FOREIGN KEY ("workspace_id", "case_id") REFERENCES "desk_case" ("workspace_id", "id") ON DELETE CASCADE;
CREATE INDEX "desk_note_case_id_idx" ON "desk_note" ("workspace_id", "case_id");
ALTER TABLE "desk_case" RENAME TO "help_case";
ALTER TABLE "desk_case_tags" RENAME TO "help_case_tags";
ALTER TABLE "desk_tag" RENAME TO "help_tag";
ALTER TABLE "desk_note" RENAME TO "help_note";
ALTER TABLE "help_case" RENAME CONSTRAINT "desk_case_pkey" TO "help_case_pkey";
ALTER TABLE "help_case" RENAME CONSTRAINT "desk_case_status_check" TO "help_case_status_check";
ALTER TABLE "help_case" RENAME CONSTRAINT "desk_case_workspace_id_fkey" TO "help_case_workspace_id_fkey";
ALTER TABLE "help_case" RENAME CONSTRAINT "desk_case_customer_id_fkey" TO "help_case_customer_id_fkey";
ALTER TABLE "help_case" RENAME CONSTRAINT "desk_case_assignee_fkey" TO "help_case_assignee_fkey";
ALTER TABLE "help_case" RENAME CONSTRAINT "desk_case__year__number_key" TO "help_case__year__number_key";
ALTER INDEX "desk_case_customer_id_idx" RENAME TO "help_case_customer_id_idx";
ALTER INDEX "desk_case_assignee_idx" RENAME TO "help_case_assignee_idx";
ALTER TABLE "help_case_tags" RENAME CONSTRAINT "desk_case_tags_pkey" TO "help_case_tags_pkey";
ALTER TABLE "help_case_tags" RENAME CONSTRAINT "desk_case_tags_workspace_id_fkey" TO "help_case_tags_workspace_id_fkey";
ALTER TABLE "help_case_tags" RENAME CONSTRAINT "desk_case_tags_case_id_fkey" TO "help_case_tags_case_id_fkey";
ALTER TABLE "help_case_tags" RENAME CONSTRAINT "desk_case_tags_tag_id_fkey" TO "help_case_tags_tag_id_fkey";
ALTER INDEX "desk_case_tags_tag_id_idx" RENAME TO "help_case_tags_tag_id_idx";
ALTER TABLE "help_tag" RENAME CONSTRAINT "desk_tag_pkey" TO "help_tag_pkey";
ALTER TABLE "help_tag" RENAME CONSTRAINT "desk_tag_workspace_id_fkey" TO "help_tag_workspace_id_fkey";
ALTER TABLE "help_note" RENAME CONSTRAINT "desk_note_pkey" TO "help_note_pkey";
ALTER TABLE "help_note" RENAME CONSTRAINT "desk_note_workspace_id_fkey" TO "help_note_workspace_id_fkey";
ALTER TABLE "help_note" RENAME CONSTRAINT "desk_note_case_id_fkey" TO "help_note_case_id_fkey";
ALTER INDEX "desk_note_case_id_idx" RENAME TO "help_note_case_id_idx";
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
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."help_case" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'desk:case', 'read', false) THEN
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."help_case" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL AND x."created_by" = me;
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
    RETURN QUERY SELECT x."tag_id"::pg_catalog.uuid FROM "public"."help_case_tags" x WHERE x."workspace_id" = here AND x."tag_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'desk:case', 'read', false) THEN
    RETURN QUERY SELECT x."tag_id"::pg_catalog.uuid FROM "public"."help_case_tags" x WHERE x."workspace_id" = here AND x."tag_id" IS NOT NULL AND EXISTS (SELECT FROM "public"."help_case" p WHERE p."workspace_id" = here AND p."id" = x."case_id" AND p."created_by" = me);
  END IF;
END
$rules$;
DROP TRIGGER scalars_0_links ON "public"."help_case";
DROP FUNCTION "scalars_rules"."desk:case links"();
DROP TRIGGER scalars_0_links ON "public"."help_case_tags";
DROP FUNCTION "scalars_rules"."desk:case.tags links"();
CREATE FUNCTION "scalars_rules"."help:case links"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
BEGIN
  IF NEW."customer_id" IS NOT NULL AND (TG_OP = 'INSERT' OR NEW."customer_id" IS DISTINCT FROM OLD."customer_id") AND scalars_api.reads_linked('crm:customer')
    AND NOT EXISTS (SELECT FROM "public"."crm_customer" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."customer_id" AND p."created_by" = scalars_api.sub())
    AND NOT EXISTS (SELECT FROM "scalars_rules"."crm:customer linked"() x WHERE x = NEW."customer_id")
  THEN
    RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = 'new row violates row-level security policy for table "help_case"';
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."help:case links"() FROM PUBLIC;
CREATE TRIGGER scalars_0_links BEFORE INSERT OR UPDATE ON "public"."help_case" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."help_case"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."help:case links"();
CREATE FUNCTION "scalars_rules"."help:case.tags links"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
BEGIN
  IF NEW."tag_id" IS NOT NULL AND (TG_OP = 'INSERT' OR NEW."tag_id" IS DISTINCT FROM OLD."tag_id") AND scalars_api.reads_linked('desk:tag')
    AND NOT EXISTS (SELECT FROM "public"."help_tag" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."tag_id" AND p."created_by" = scalars_api.sub())
    AND NOT EXISTS (SELECT FROM "scalars_rules"."desk:tag linked"() x WHERE x = NEW."tag_id")
  THEN
    RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = 'new row violates row-level security policy for table "help_case_tags"';
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."help:case.tags links"() FROM PUBLIC;
CREATE TRIGGER scalars_0_links BEFORE INSERT OR UPDATE ON "public"."help_case_tags" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."help_case_tags"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."help:case.tags links"();
DROP TABLE "help_case_tags";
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
END
$rules$;
DROP FUNCTION "scalars_rules"."help:case.tags links"();
DROP TABLE "help_tag";
DROP FUNCTION "scalars_rules"."desk:tag linked"();
CREATE FUNCTION "scalars_rules"."help:note links"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
BEGIN
  IF NEW."case_id" IS NOT NULL AND (TG_OP = 'INSERT' OR NEW."case_id" IS DISTINCT FROM OLD."case_id") AND scalars_api.reads_linked('help:case')
    AND NOT EXISTS (SELECT FROM "public"."help_case" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."case_id" AND p."created_by" = scalars_api.sub())
    AND NOT EXISTS (SELECT FROM "scalars_rules"."help:case linked"() x WHERE x = NEW."case_id")
  THEN
    RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = 'new row violates row-level security policy for table "help_note"';
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."help:note links"() FROM PUBLIC;
CREATE TRIGGER scalars_0_links BEFORE INSERT OR UPDATE ON "public"."help_note" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."help_note"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."help:note links"();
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
  IF scalars_api.allows(mine, 'help:case', 'read', true) THEN
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."help_case" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'help:case', 'read', false) THEN
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."help_case" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL AND x."created_by" = me;
  END IF;
END
$rules$;
CREATE OR REPLACE FUNCTION "scalars_rules"."help:case linked"() RETURNS SETOF uuid LANGUAGE plpgsql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
#variable_conflict use_variable
DECLARE
  here uuid;
  me text;
  mine text[];
BEGIN
  IF NOT scalars_api.reads_linked('help:case') THEN
    RETURN;
  END IF;
  here := scalars_api.workspace();
  me := scalars_api.sub();
  SELECT m.roles INTO mine FROM scalars_access.members m WHERE m.workspace_id = here AND m.user_id = me;
  IF scalars_api.allows(mine, 'help:note', 'read', true) THEN
    RETURN QUERY SELECT x."case_id"::pg_catalog.uuid FROM "public"."help_note" x WHERE x."workspace_id" = here AND x."case_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'help:note', 'read', false) THEN
    RETURN QUERY SELECT x."case_id"::pg_catalog.uuid FROM "public"."help_note" x WHERE x."workspace_id" = here AND x."case_id" IS NOT NULL AND x."created_by" = me;
  END IF;
END
$rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."help:case linked"() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION "scalars_rules"."help:case linked"() TO "app_user";
DROP POLICY IF EXISTS scalars_wall ON "help_case";
DROP POLICY IF EXISTS scalars_read ON "help_case";
DROP POLICY IF EXISTS scalars_add ON "help_case";
DROP POLICY IF EXISTS scalars_change ON "help_case";
DROP POLICY IF EXISTS scalars_delete ON "help_case";
REVOKE ALL ON "help_case" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "help_case" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "help_case" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('help:case', 'read')) AND ((SELECT scalars_api.all_rows('help:case', 'read')) OR "created_by" = (SELECT scalars_api.sub()) OR "id" IN (SELECT "scalars_rules"."help:case linked"())));
CREATE POLICY scalars_add ON "help_case" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('help:case', 'add')));
CREATE POLICY scalars_change ON "help_case" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('help:case', 'change')) AND ((SELECT scalars_api.all_rows('help:case', 'change')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "help_case" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('help:case', 'delete')) AND ((SELECT scalars_api.all_rows('help:case', 'delete')) OR "created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, DELETE, INSERT ("id", "title", "year", "number", "status", "customer_id", "assignee", "priority"), UPDATE ("title", "year", "number", "status", "customer_id", "assignee", "priority") ON "help_case" TO "app_user";
REVOKE ALL ON "help_note" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "help_note" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "help_note" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('help:note', 'read')) AND ((SELECT scalars_api.all_rows('help:note', 'read')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_add ON "help_note" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('help:note', 'add')));
CREATE POLICY scalars_change ON "help_note" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('help:note', 'change')) AND ((SELECT scalars_api.all_rows('help:note', 'change')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "help_note" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('help:note', 'delete')) AND ((SELECT scalars_api.all_rows('help:note', 'delete')) OR "created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, DELETE, INSERT ("id", "text", "case_id"), UPDATE ("text", "case_id") ON "help_note" TO "app_user";
DELETE FROM scalars_api.models;
INSERT INTO scalars_api.models (model, access) VALUES ('ref:nation', 'shared'), ('ops:vault', 'private'), ('crm:customer', 'workspace'), ('crm:contact', 'workspace'), ('help:case', 'workspace'), ('help:note', 'workspace');
UPDATE scalars_api.rights SET actions = '{}', own = '{}', linked = false WHERE model IN ('desk:tag');
DELETE FROM scalars_api.rights WHERE model IN ('help:*', 'help:case');
UPDATE scalars_api.rights r SET model = '>' || m.new FROM (VALUES ('desk:*', 'help:*'), ('desk:case', 'help:case')) m(old, new) WHERE r.model = m.old;
UPDATE scalars_api.rights SET model = pg_catalog.substr(model, 2) WHERE pg_catalog.starts_with(model, '>');

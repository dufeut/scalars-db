CREATE TABLE "help_case_tags" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "case_id" scalars.uuid_v7 NOT NULL,
  "tag_id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "help_case_tags_pkey" PRIMARY KEY ("workspace_id", "case_id", "tag_id")
);
ALTER TABLE "help_case_tags" ENABLE ROW LEVEL SECURITY;
CREATE TABLE "help_tag" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "created_by" text DEFAULT scalars_api.signed_in(),
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "name" scalars.string NOT NULL,
  CONSTRAINT "help_tag_pkey" PRIMARY KEY ("workspace_id", "id")
);
ALTER TABLE "help_tag" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "help_case_tags" ADD CONSTRAINT "help_case_tags_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "help_case_tags" ADD CONSTRAINT "help_case_tags_case_id_fkey" FOREIGN KEY ("workspace_id", "case_id") REFERENCES "help_case" ("workspace_id", "id") ON DELETE CASCADE;
ALTER TABLE "help_case_tags" ADD CONSTRAINT "help_case_tags_tag_id_fkey" FOREIGN KEY ("workspace_id", "tag_id") REFERENCES "help_tag" ("workspace_id", "id") ON DELETE CASCADE;
ALTER TABLE "help_tag" ADD CONSTRAINT "help_tag_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
CREATE INDEX "help_case_tags_tag_id_idx" ON "help_case_tags" ("workspace_id", "tag_id");
ALTER TABLE "help_case" RENAME TO "desk_case";
ALTER TABLE "help_case_tags" RENAME TO "desk_case_tags";
ALTER TABLE "help_tag" RENAME TO "desk_tag";
ALTER TABLE "help_note" RENAME TO "desk_note";
ALTER TABLE "desk_case" RENAME CONSTRAINT "help_case_pkey" TO "desk_case_pkey";
ALTER TABLE "desk_case" RENAME CONSTRAINT "help_case_status_check" TO "desk_case_status_check";
ALTER TABLE "desk_case" RENAME CONSTRAINT "help_case_workspace_id_fkey" TO "desk_case_workspace_id_fkey";
ALTER TABLE "desk_case" RENAME CONSTRAINT "help_case_customer_id_fkey" TO "desk_case_customer_id_fkey";
ALTER TABLE "desk_case" RENAME CONSTRAINT "help_case_assignee_fkey" TO "desk_case_assignee_fkey";
ALTER TABLE "desk_case" RENAME CONSTRAINT "help_case__year__number_key" TO "desk_case__year__number_key";
ALTER INDEX "help_case_customer_id_idx" RENAME TO "desk_case_customer_id_idx";
ALTER INDEX "help_case_assignee_idx" RENAME TO "desk_case_assignee_idx";
ALTER TABLE "desk_case_tags" RENAME CONSTRAINT "help_case_tags_pkey" TO "desk_case_tags_pkey";
ALTER TABLE "desk_case_tags" RENAME CONSTRAINT "help_case_tags_workspace_id_fkey" TO "desk_case_tags_workspace_id_fkey";
ALTER TABLE "desk_case_tags" RENAME CONSTRAINT "help_case_tags_case_id_fkey" TO "desk_case_tags_case_id_fkey";
ALTER TABLE "desk_case_tags" RENAME CONSTRAINT "help_case_tags_tag_id_fkey" TO "desk_case_tags_tag_id_fkey";
ALTER INDEX "help_case_tags_tag_id_idx" RENAME TO "desk_case_tags_tag_id_idx";
ALTER TABLE "desk_tag" RENAME CONSTRAINT "help_tag_pkey" TO "desk_tag_pkey";
ALTER TABLE "desk_tag" RENAME CONSTRAINT "help_tag_workspace_id_fkey" TO "desk_tag_workspace_id_fkey";
ALTER TABLE "desk_note" RENAME CONSTRAINT "help_note_pkey" TO "desk_note_pkey";
ALTER TABLE "desk_note" RENAME CONSTRAINT "help_note_workspace_id_fkey" TO "desk_note_workspace_id_fkey";
ALTER TABLE "desk_note" RENAME CONSTRAINT "help_note_case_id_fkey" TO "desk_note_case_id_fkey";
ALTER INDEX "help_note_case_id_idx" RENAME TO "desk_note_case_id_idx";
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
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."desk_case" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'help:case', 'read', false) THEN
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."desk_case" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL AND x."created_by" = me;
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
    RETURN QUERY SELECT x."case_id"::pg_catalog.uuid FROM "public"."desk_note" x WHERE x."workspace_id" = here AND x."case_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'help:note', 'read', false) THEN
    RETURN QUERY SELECT x."case_id"::pg_catalog.uuid FROM "public"."desk_note" x WHERE x."workspace_id" = here AND x."case_id" IS NOT NULL AND x."created_by" = me;
  END IF;
END
$rules$;
DROP TRIGGER scalars_4_links ON "public"."desk_case";
DROP FUNCTION "scalars_rules"."help:case links"();
DROP TRIGGER scalars_4_links ON "public"."desk_note";
DROP FUNCTION "scalars_rules"."help:note links"();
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
CREATE TRIGGER scalars_4_links BEFORE INSERT OR UPDATE ON "public"."desk_case" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."desk_case"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."desk:case links"();
CREATE FUNCTION "scalars_rules"."desk:note links"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
BEGIN
  IF NEW."case_id" IS NOT NULL AND (TG_OP = 'INSERT' OR NEW."case_id" IS DISTINCT FROM OLD."case_id") AND scalars_api.reads_linked('help:case')
    AND NOT EXISTS (SELECT FROM "public"."desk_case" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."case_id" AND p."created_by" = scalars_api.sub())
    AND NOT EXISTS (SELECT FROM "scalars_rules"."help:case linked"() x WHERE x = NEW."case_id")
  THEN
    RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = 'new row violates row-level security policy for table "desk_note"';
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."desk:note links"() FROM PUBLIC;
CREATE TRIGGER scalars_4_links BEFORE INSERT OR UPDATE ON "public"."desk_note" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."desk_note"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."desk:note links"();
DROP TABLE "desk_note";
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
END
$rules$;
DROP FUNCTION "scalars_rules"."desk:note links"();
CREATE FUNCTION "scalars_rules"."desk:case.tags links"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
BEGIN
  IF NEW."tag_id" IS NOT NULL AND (TG_OP = 'INSERT' OR NEW."tag_id" IS DISTINCT FROM OLD."tag_id") AND scalars_api.reads_linked('desk:tag')
    AND NOT EXISTS (SELECT FROM "public"."desk_tag" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."tag_id" AND p."created_by" = scalars_api.sub())
    AND NOT EXISTS (SELECT FROM "scalars_rules"."desk:tag linked"() x WHERE x = NEW."tag_id")
  THEN
    RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = 'new row violates row-level security policy for table "desk_case_tags"';
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."desk:case.tags links"() FROM PUBLIC;
CREATE TRIGGER scalars_4_links BEFORE INSERT OR UPDATE ON "public"."desk_case_tags" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."desk_case_tags"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."desk:case.tags links"();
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
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."desk_case" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'desk:case', 'read', false) THEN
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."desk_case" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL AND x."created_by" = me;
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
    RETURN QUERY SELECT x."tag_id"::pg_catalog.uuid FROM "public"."desk_case_tags" x WHERE x."workspace_id" = here AND x."tag_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'desk:case', 'read', false) THEN
    RETURN QUERY SELECT x."tag_id"::pg_catalog.uuid FROM "public"."desk_case_tags" x WHERE x."workspace_id" = here AND x."tag_id" IS NOT NULL AND EXISTS (SELECT FROM "public"."desk_case" p WHERE p."workspace_id" = here AND p."id" = x."case_id" AND p."created_by" = me);
  END IF;
END
$rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."desk:tag linked"() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION "scalars_rules"."desk:tag linked"() TO "app_user";
DROP POLICY IF EXISTS scalars_wall ON "desk_case";
DROP POLICY IF EXISTS scalars_read ON "desk_case";
DROP POLICY IF EXISTS scalars_add ON "desk_case";
DROP POLICY IF EXISTS scalars_change ON "desk_case";
DROP POLICY IF EXISTS scalars_delete ON "desk_case";
REVOKE ALL ON "desk_case" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "desk_case" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "desk_case" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:case', 'read')) AND ((SELECT scalars_api.all_rows('desk:case', 'read')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_add ON "desk_case" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('desk:case', 'add')));
CREATE POLICY scalars_change ON "desk_case" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:case', 'change')) AND ((SELECT scalars_api.all_rows('desk:case', 'change')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "desk_case" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:case', 'delete')) AND ((SELECT scalars_api.all_rows('desk:case', 'delete')) OR "created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, DELETE, INSERT ("id", "title", "year", "number", "status", "customer_id", "assignee", "priority"), UPDATE ("title", "year", "number", "status", "customer_id", "assignee", "priority") ON "desk_case" TO "app_user";
REVOKE ALL ON "desk_case_tags" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "desk_case_tags" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "desk_case_tags" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:case', 'read')) AND ((SELECT scalars_api.all_rows('desk:case', 'read')) OR EXISTS (SELECT FROM "desk_case" p WHERE p."workspace_id" = "desk_case_tags"."workspace_id" AND p."id" = "desk_case_tags"."case_id" AND p."created_by" = (SELECT scalars_api.sub()))));
CREATE POLICY scalars_add ON "desk_case_tags" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('desk:case', 'change')) AND ((SELECT scalars_api.all_rows('desk:case', 'change')) OR EXISTS (SELECT FROM "desk_case" p WHERE p."workspace_id" = "desk_case_tags"."workspace_id" AND p."id" = "desk_case_tags"."case_id" AND p."created_by" = (SELECT scalars_api.sub()))));
CREATE POLICY scalars_delete ON "desk_case_tags" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:case', 'change')) AND ((SELECT scalars_api.all_rows('desk:case', 'change')) OR EXISTS (SELECT FROM "desk_case" p WHERE p."workspace_id" = "desk_case_tags"."workspace_id" AND p."id" = "desk_case_tags"."case_id" AND p."created_by" = (SELECT scalars_api.sub()))));
GRANT SELECT, DELETE, INSERT ("case_id", "tag_id") ON "desk_case_tags" TO "app_user";
REVOKE ALL ON "desk_tag" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "desk_tag" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "desk_tag" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:tag', 'read')) AND ((SELECT scalars_api.all_rows('desk:tag', 'read')) OR "created_by" = (SELECT scalars_api.sub()) OR "id" IN (SELECT "scalars_rules"."desk:tag linked"())));
CREATE POLICY scalars_add ON "desk_tag" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('desk:tag', 'add')));
CREATE POLICY scalars_change ON "desk_tag" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:tag', 'change')) AND ((SELECT scalars_api.all_rows('desk:tag', 'change')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "desk_tag" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:tag', 'delete')) AND ((SELECT scalars_api.all_rows('desk:tag', 'delete')) OR "created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, DELETE, INSERT ("id", "name"), UPDATE ("name") ON "desk_tag" TO "app_user";
DELETE FROM scalars_api.models;
INSERT INTO scalars_api.models (model, access) VALUES ('ref:nation', 'shared'), ('ops:vault', 'private'), ('crm:customer', 'workspace'), ('crm:contact', 'workspace'), ('desk:case', 'workspace'), ('desk:tag', 'workspace');
UPDATE scalars_api.rights SET actions = '{}', own = '{}', linked = false WHERE model IN ('help:note');
DELETE FROM scalars_api.rights WHERE model IN ('desk:*', 'desk:case');
UPDATE scalars_api.rights r SET model = '>' || m.new FROM (VALUES ('help:*', 'desk:*'), ('help:case', 'desk:case')) m(old, new) WHERE r.model = m.old;
UPDATE scalars_api.rights SET model = pg_catalog.substr(model, 2) WHERE pg_catalog.starts_with(model, '>');
DROP FUNCTION "scalars_rules"."help:case linked"();

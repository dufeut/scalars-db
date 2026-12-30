CREATE TABLE "ref_nation" (
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "code" scalars.country NOT NULL,
  "name" scalars.string NOT NULL,
  CONSTRAINT "ref_nation_pkey" PRIMARY KEY ("id"),
  CONSTRAINT "ref_nation__code_key" UNIQUE ("code")
);
ALTER TABLE "ref_nation" ENABLE ROW LEVEL SECURITY;
CREATE TABLE "ops_vault" (
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "text" scalars.string NOT NULL,
  "about_id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "ops_vault_pkey" PRIMARY KEY ("id")
);
ALTER TABLE "ops_vault" ENABLE ROW LEVEL SECURITY;
CREATE TABLE "crm_customer" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "created_by" text DEFAULT scalars_api.signed_in(),
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "name" scalars.string NOT NULL,
  "email" scalars.email NOT NULL,
  "credit" numeric(12, 2) CONSTRAINT "crm_customer_credit_check" CHECK (("credit" NOT IN ('NaN', 'Infinity', '-Infinity')) AND ("credit" >= '0'::numeric)),
  "country_id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "crm_customer_pkey" PRIMARY KEY ("workspace_id", "id"),
  CONSTRAINT "crm_customer__email_key" UNIQUE ("workspace_id", "email")
);
ALTER TABLE "crm_customer" ENABLE ROW LEVEL SECURITY;
CREATE TABLE "crm_customer_sells_in" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "customer_id" scalars.uuid_v7 NOT NULL,
  "nation_id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "crm_customer_sells_in_pkey" PRIMARY KEY ("workspace_id", "customer_id", "nation_id")
);
ALTER TABLE "crm_customer_sells_in" ENABLE ROW LEVEL SECURITY;
CREATE TABLE "crm_contact" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "created_by" text DEFAULT scalars_api.signed_in(),
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "name" scalars.string NOT NULL,
  "customer_id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "crm_contact_pkey" PRIMARY KEY ("workspace_id", "id")
);
ALTER TABLE "crm_contact" ENABLE ROW LEVEL SECURITY;
CREATE TABLE "desk_ticket" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "created_by" text DEFAULT scalars_api.signed_in(),
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "title" scalars.string NOT NULL,
  "year" scalars.int32 NOT NULL,
  "number" scalars.int32 NOT NULL,
  "status" text NOT NULL CONSTRAINT "desk_ticket_status_check" CHECK ("status" = ANY (ARRAY['open', 'closed'])),
  "customer_id" scalars.uuid_v7,
  "assignee" scalars.string,
  CONSTRAINT "desk_ticket_pkey" PRIMARY KEY ("workspace_id", "id"),
  CONSTRAINT "desk_ticket__year__number_key" UNIQUE ("workspace_id", "year", "number")
);
ALTER TABLE "desk_ticket" ENABLE ROW LEVEL SECURITY;
CREATE TABLE "desk_ticket_tags" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "ticket_id" scalars.uuid_v7 NOT NULL,
  "tag_id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "desk_ticket_tags_pkey" PRIMARY KEY ("workspace_id", "ticket_id", "tag_id")
);
ALTER TABLE "desk_ticket_tags" ENABLE ROW LEVEL SECURITY;
CREATE TABLE "desk_tag" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "created_by" text DEFAULT scalars_api.signed_in(),
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "name" scalars.string NOT NULL,
  CONSTRAINT "desk_tag_pkey" PRIMARY KEY ("workspace_id", "id")
);
ALTER TABLE "desk_tag" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "ops_vault" ADD CONSTRAINT "ops_vault_about_id_fkey" FOREIGN KEY ("about_id") REFERENCES "ref_nation" ("id") ON DELETE NO ACTION;
ALTER TABLE "crm_customer" ADD CONSTRAINT "crm_customer_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "crm_customer" ADD CONSTRAINT "crm_customer_country_id_fkey" FOREIGN KEY ("country_id") REFERENCES "ref_nation" ("id") ON DELETE NO ACTION;
ALTER TABLE "crm_customer_sells_in" ADD CONSTRAINT "crm_customer_sells_in_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "crm_customer_sells_in" ADD CONSTRAINT "crm_customer_sells_in_customer_id_fkey" FOREIGN KEY ("workspace_id", "customer_id") REFERENCES "crm_customer" ("workspace_id", "id") ON DELETE CASCADE;
ALTER TABLE "crm_customer_sells_in" ADD CONSTRAINT "crm_customer_sells_in_nation_id_fkey" FOREIGN KEY ("nation_id") REFERENCES "ref_nation" ("id") ON DELETE CASCADE;
ALTER TABLE "crm_contact" ADD CONSTRAINT "crm_contact_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "crm_contact" ADD CONSTRAINT "crm_contact_customer_id_fkey" FOREIGN KEY ("workspace_id", "customer_id") REFERENCES "crm_customer" ("workspace_id", "id") ON DELETE CASCADE;
ALTER TABLE "desk_ticket" ADD CONSTRAINT "desk_ticket_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "desk_ticket" ADD CONSTRAINT "desk_ticket_customer_id_fkey" FOREIGN KEY ("workspace_id", "customer_id") REFERENCES "crm_customer" ("workspace_id", "id") ON DELETE SET NULL ("customer_id");
ALTER TABLE "desk_ticket" ADD CONSTRAINT "desk_ticket_assignee_fkey" FOREIGN KEY ("workspace_id", "assignee") REFERENCES "scalars_access"."members" ("workspace_id", "user_id") ON DELETE SET NULL ("assignee");
ALTER TABLE "desk_ticket_tags" ADD CONSTRAINT "desk_ticket_tags_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "desk_ticket_tags" ADD CONSTRAINT "desk_ticket_tags_ticket_id_fkey" FOREIGN KEY ("workspace_id", "ticket_id") REFERENCES "desk_ticket" ("workspace_id", "id") ON DELETE CASCADE;
ALTER TABLE "desk_ticket_tags" ADD CONSTRAINT "desk_ticket_tags_tag_id_fkey" FOREIGN KEY ("workspace_id", "tag_id") REFERENCES "desk_tag" ("workspace_id", "id") ON DELETE CASCADE;
ALTER TABLE "desk_tag" ADD CONSTRAINT "desk_tag_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
CREATE INDEX "ops_vault_about_id_idx" ON "ops_vault" ("about_id");
CREATE INDEX "crm_customer_country_id_idx" ON "crm_customer" ("country_id");
CREATE INDEX "crm_customer_sells_in_nation_id_idx" ON "crm_customer_sells_in" ("nation_id");
CREATE INDEX "crm_contact_customer_id_idx" ON "crm_contact" ("workspace_id", "customer_id");
CREATE INDEX "desk_ticket_customer_id_idx" ON "desk_ticket" ("workspace_id", "customer_id");
CREATE INDEX "desk_ticket_assignee_idx" ON "desk_ticket" ("workspace_id", "assignee");
CREATE INDEX "desk_ticket_tags_tag_id_idx" ON "desk_ticket_tags" ("workspace_id", "tag_id");
CREATE SCHEMA IF NOT EXISTS "scalars_rules";
REVOKE ALL ON SCHEMA "scalars_rules" FROM PUBLIC;
CREATE FUNCTION "scalars_rules"."crm:contact links"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
BEGIN
  IF NEW."customer_id" IS NOT NULL AND (TG_OP = 'INSERT' OR NEW."customer_id" IS DISTINCT FROM OLD."customer_id") AND scalars_api.reads_linked('crm:customer')
    AND NOT EXISTS (SELECT FROM "public"."crm_customer" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."customer_id" AND p."created_by" = scalars_api.sub())
    AND NOT EXISTS (SELECT FROM "scalars_rules"."crm:customer linked"() x WHERE x = NEW."customer_id")
  THEN
    RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = 'new row violates row-level security policy for table "crm_contact"';
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."crm:contact links"() FROM PUBLIC;
CREATE TRIGGER scalars_0_links BEFORE INSERT OR UPDATE ON "public"."crm_contact" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."crm_contact"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."crm:contact links"();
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
REVOKE ALL ON FUNCTION "scalars_rules"."crm:customer linked"() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION "scalars_rules"."crm:customer linked"() TO "app_user";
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
REVOKE ALL ON FUNCTION "scalars_rules"."desk:tag linked"() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION "scalars_rules"."desk:tag linked"() TO "app_user";
REVOKE ALL ON "ref_nation" FROM PUBLIC, "app_user";
CREATE POLICY scalars_read ON "ref_nation" FOR SELECT TO "app_user" USING ((SELECT scalars_api.sub()) IS NOT NULL);
GRANT SELECT ON "ref_nation" TO "app_user";
REVOKE ALL ON "ops_vault" FROM PUBLIC, "app_user";
REVOKE ALL ON "crm_customer" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "crm_customer" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "crm_customer" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('crm:customer', 'read')) AND ((SELECT scalars_api.all_rows('crm:customer', 'read')) OR "created_by" = (SELECT scalars_api.sub()) OR "id" IN (SELECT "scalars_rules"."crm:customer linked"())));
CREATE POLICY scalars_add ON "crm_customer" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('crm:customer', 'add')));
CREATE POLICY scalars_change ON "crm_customer" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('crm:customer', 'change')) AND ((SELECT scalars_api.all_rows('crm:customer', 'change')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "crm_customer" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('crm:customer', 'delete')) AND ((SELECT scalars_api.all_rows('crm:customer', 'delete')) OR "created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, DELETE, INSERT ("id", "name", "email", "credit", "country_id"), UPDATE ("name", "email", "credit", "country_id") ON "crm_customer" TO "app_user";
REVOKE ALL ON "crm_customer_sells_in" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "crm_customer_sells_in" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "crm_customer_sells_in" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('crm:customer', 'read')) AND ((SELECT scalars_api.all_rows('crm:customer', 'read')) OR EXISTS (SELECT FROM "crm_customer" p WHERE p."workspace_id" = "crm_customer_sells_in"."workspace_id" AND p."id" = "crm_customer_sells_in"."customer_id" AND p."created_by" = (SELECT scalars_api.sub()))));
CREATE POLICY scalars_add ON "crm_customer_sells_in" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('crm:customer', 'change')) AND ((SELECT scalars_api.all_rows('crm:customer', 'change')) OR EXISTS (SELECT FROM "crm_customer" p WHERE p."workspace_id" = "crm_customer_sells_in"."workspace_id" AND p."id" = "crm_customer_sells_in"."customer_id" AND p."created_by" = (SELECT scalars_api.sub()))));
CREATE POLICY scalars_delete ON "crm_customer_sells_in" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('crm:customer', 'change')) AND ((SELECT scalars_api.all_rows('crm:customer', 'change')) OR EXISTS (SELECT FROM "crm_customer" p WHERE p."workspace_id" = "crm_customer_sells_in"."workspace_id" AND p."id" = "crm_customer_sells_in"."customer_id" AND p."created_by" = (SELECT scalars_api.sub()))));
GRANT SELECT, DELETE, INSERT ("customer_id", "nation_id") ON "crm_customer_sells_in" TO "app_user";
REVOKE ALL ON "crm_contact" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "crm_contact" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "crm_contact" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('crm:contact', 'read')) AND ((SELECT scalars_api.all_rows('crm:contact', 'read')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_add ON "crm_contact" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('crm:contact', 'add')));
CREATE POLICY scalars_change ON "crm_contact" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('crm:contact', 'change')) AND ((SELECT scalars_api.all_rows('crm:contact', 'change')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "crm_contact" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('crm:contact', 'delete')) AND ((SELECT scalars_api.all_rows('crm:contact', 'delete')) OR "created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, DELETE, INSERT ("id", "name", "customer_id"), UPDATE ("name", "customer_id") ON "crm_contact" TO "app_user";
REVOKE ALL ON "desk_ticket" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "desk_ticket" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "desk_ticket" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:ticket', 'read')) AND ((SELECT scalars_api.all_rows('desk:ticket', 'read')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_add ON "desk_ticket" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('desk:ticket', 'add')));
CREATE POLICY scalars_change ON "desk_ticket" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:ticket', 'change')) AND ((SELECT scalars_api.all_rows('desk:ticket', 'change')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "desk_ticket" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:ticket', 'delete')) AND ((SELECT scalars_api.all_rows('desk:ticket', 'delete')) OR "created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, DELETE, INSERT ("id", "title", "year", "number", "status", "customer_id", "assignee"), UPDATE ("title", "year", "number", "status", "customer_id", "assignee") ON "desk_ticket" TO "app_user";
REVOKE ALL ON "desk_ticket_tags" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "desk_ticket_tags" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "desk_ticket_tags" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:ticket', 'read')) AND ((SELECT scalars_api.all_rows('desk:ticket', 'read')) OR EXISTS (SELECT FROM "desk_ticket" p WHERE p."workspace_id" = "desk_ticket_tags"."workspace_id" AND p."id" = "desk_ticket_tags"."ticket_id" AND p."created_by" = (SELECT scalars_api.sub()))));
CREATE POLICY scalars_add ON "desk_ticket_tags" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('desk:ticket', 'change')) AND ((SELECT scalars_api.all_rows('desk:ticket', 'change')) OR EXISTS (SELECT FROM "desk_ticket" p WHERE p."workspace_id" = "desk_ticket_tags"."workspace_id" AND p."id" = "desk_ticket_tags"."ticket_id" AND p."created_by" = (SELECT scalars_api.sub()))));
CREATE POLICY scalars_delete ON "desk_ticket_tags" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:ticket', 'change')) AND ((SELECT scalars_api.all_rows('desk:ticket', 'change')) OR EXISTS (SELECT FROM "desk_ticket" p WHERE p."workspace_id" = "desk_ticket_tags"."workspace_id" AND p."id" = "desk_ticket_tags"."ticket_id" AND p."created_by" = (SELECT scalars_api.sub()))));
GRANT SELECT, DELETE, INSERT ("ticket_id", "tag_id") ON "desk_ticket_tags" TO "app_user";
REVOKE ALL ON "desk_tag" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "desk_tag" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "desk_tag" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:tag', 'read')) AND ((SELECT scalars_api.all_rows('desk:tag', 'read')) OR "created_by" = (SELECT scalars_api.sub()) OR "id" IN (SELECT "scalars_rules"."desk:tag linked"())));
CREATE POLICY scalars_add ON "desk_tag" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('desk:tag', 'add')));
CREATE POLICY scalars_change ON "desk_tag" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:tag', 'change')) AND ((SELECT scalars_api.all_rows('desk:tag', 'change')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "desk_tag" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:tag', 'delete')) AND ((SELECT scalars_api.all_rows('desk:tag', 'delete')) OR "created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, DELETE, INSERT ("id", "name"), UPDATE ("name") ON "desk_tag" TO "app_user";
DELETE FROM scalars_api.models;
INSERT INTO scalars_api.models (model, access) VALUES ('ref:nation', 'shared'), ('ops:vault', 'private'), ('crm:customer', 'workspace'), ('crm:contact', 'workspace'), ('desk:ticket', 'workspace'), ('desk:tag', 'workspace');

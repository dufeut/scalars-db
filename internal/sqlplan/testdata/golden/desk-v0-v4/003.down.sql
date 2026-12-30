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
DROP TABLE "desk_note";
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
CREATE POLICY scalars_read ON "desk_tag" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:tag', 'read')) AND ((SELECT scalars_api.all_rows('desk:tag', 'read')) OR "created_by" = (SELECT scalars_api.sub())));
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

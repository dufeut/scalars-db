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
DROP TABLE "help_case_tags";
DROP TABLE "help_tag";
DROP POLICY IF EXISTS scalars_wall ON "help_case";
DROP POLICY IF EXISTS scalars_read ON "help_case";
DROP POLICY IF EXISTS scalars_add ON "help_case";
DROP POLICY IF EXISTS scalars_change ON "help_case";
DROP POLICY IF EXISTS scalars_delete ON "help_case";
REVOKE ALL ON "help_case" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "help_case" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "help_case" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('help:case', 'read')) AND ((SELECT scalars_api.all_rows('help:case', 'read')) OR "created_by" = (SELECT scalars_api.sub())));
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

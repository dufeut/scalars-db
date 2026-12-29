ALTER TABLE "desk_ticket" RENAME TO "desk_case";
ALTER TABLE "desk_ticket_tags" RENAME TO "desk_case_tags";
ALTER TABLE "desk_case_tags" RENAME COLUMN "ticket_id" TO "case_id";
ALTER TABLE "desk_case" RENAME CONSTRAINT "desk_ticket_pkey" TO "desk_case_pkey";
ALTER TABLE "desk_case" RENAME CONSTRAINT "desk_ticket_status_check" TO "desk_case_status_check";
ALTER TABLE "desk_case" RENAME CONSTRAINT "desk_ticket_workspace_id_fkey" TO "desk_case_workspace_id_fkey";
ALTER TABLE "desk_case" RENAME CONSTRAINT "desk_ticket_customer_id_fkey" TO "desk_case_customer_id_fkey";
ALTER TABLE "desk_case" RENAME CONSTRAINT "desk_ticket_assignee_fkey" TO "desk_case_assignee_fkey";
ALTER TABLE "desk_case" RENAME CONSTRAINT "desk_ticket__year__number_key" TO "desk_case__year__number_key";
ALTER INDEX "desk_ticket_customer_id_idx" RENAME TO "desk_case_customer_id_idx";
ALTER INDEX "desk_ticket_assignee_idx" RENAME TO "desk_case_assignee_idx";
ALTER TABLE "desk_case_tags" RENAME CONSTRAINT "desk_ticket_tags_pkey" TO "desk_case_tags_pkey";
ALTER TABLE "desk_case_tags" RENAME CONSTRAINT "desk_ticket_tags_workspace_id_fkey" TO "desk_case_tags_workspace_id_fkey";
ALTER TABLE "desk_case_tags" RENAME CONSTRAINT "desk_ticket_tags_ticket_id_fkey" TO "desk_case_tags_case_id_fkey";
ALTER TABLE "desk_case_tags" RENAME CONSTRAINT "desk_ticket_tags_tag_id_fkey" TO "desk_case_tags_tag_id_fkey";
ALTER INDEX "desk_ticket_tags_tag_id_idx" RENAME TO "desk_case_tags_tag_id_idx";
ALTER TABLE "desk_case" ADD COLUMN "priority" scalars.int32;

-- batched, repeats until no rows change
-- $1 = 3
UPDATE "desk_case" SET "priority" = $1::scalars.int32 WHERE ctid IN (SELECT ctid FROM "desk_case" WHERE "priority" IS NULL LIMIT 5000) RETURNING "priority" IS NULL;

LOCK TABLE "desk_case" IN ACCESS EXCLUSIVE MODE;
-- $1 = 3
UPDATE "desk_case" SET "priority" = $1::scalars.int32 WHERE "priority" IS NULL;
ALTER TABLE "desk_case" ALTER COLUMN "priority" SET NOT NULL;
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
DROP POLICY IF EXISTS scalars_wall ON "desk_case_tags";
DROP POLICY IF EXISTS scalars_read ON "desk_case_tags";
DROP POLICY IF EXISTS scalars_add ON "desk_case_tags";
DROP POLICY IF EXISTS scalars_change ON "desk_case_tags";
DROP POLICY IF EXISTS scalars_delete ON "desk_case_tags";
REVOKE ALL ON "desk_case_tags" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "desk_case_tags" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "desk_case_tags" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:case', 'read')) AND ((SELECT scalars_api.all_rows('desk:case', 'read')) OR EXISTS (SELECT FROM "desk_case" p WHERE p."workspace_id" = "desk_case_tags"."workspace_id" AND p."id" = "desk_case_tags"."case_id" AND p."created_by" = (SELECT scalars_api.sub()))));
CREATE POLICY scalars_add ON "desk_case_tags" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('desk:case', 'change')) AND ((SELECT scalars_api.all_rows('desk:case', 'change')) OR EXISTS (SELECT FROM "desk_case" p WHERE p."workspace_id" = "desk_case_tags"."workspace_id" AND p."id" = "desk_case_tags"."case_id" AND p."created_by" = (SELECT scalars_api.sub()))));
CREATE POLICY scalars_delete ON "desk_case_tags" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('desk:case', 'change')) AND ((SELECT scalars_api.all_rows('desk:case', 'change')) OR EXISTS (SELECT FROM "desk_case" p WHERE p."workspace_id" = "desk_case_tags"."workspace_id" AND p."id" = "desk_case_tags"."case_id" AND p."created_by" = (SELECT scalars_api.sub()))));
GRANT SELECT, DELETE, INSERT ("case_id", "tag_id") ON "desk_case_tags" TO "app_user";
DELETE FROM scalars_api.models;
INSERT INTO scalars_api.models (model, access) VALUES ('ref:country', 'shared'), ('ops:secret', 'private'), ('crm:customer', 'workspace'), ('crm:contact', 'workspace'), ('desk:case', 'workspace'), ('desk:tag', 'workspace');
DELETE FROM scalars_api.rights WHERE model IN ('desk:case');
UPDATE scalars_api.rights r SET model = '>' || m.new FROM (VALUES ('desk:ticket', 'desk:case')) m(old, new) WHERE r.model = m.old;
UPDATE scalars_api.rights SET model = pg_catalog.substr(model, 2) WHERE pg_catalog.starts_with(model, '>');

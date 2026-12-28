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

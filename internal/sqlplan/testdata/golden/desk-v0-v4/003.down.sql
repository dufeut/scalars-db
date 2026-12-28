CREATE TABLE "help_case_tags" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "case_id" scalars.uuid_v7 NOT NULL,
  "tag_id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "help_case_tags_pkey" PRIMARY KEY ("workspace_id", "case_id", "tag_id")
);
CREATE TABLE "help_tag" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "name" scalars.string NOT NULL,
  CONSTRAINT "help_tag_pkey" PRIMARY KEY ("workspace_id", "id")
);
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

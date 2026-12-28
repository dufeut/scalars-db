CREATE TABLE "ref_country" (
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "code" scalars.country NOT NULL,
  "name" scalars.string NOT NULL,
  CONSTRAINT "ref_country_pkey" PRIMARY KEY ("id"),
  CONSTRAINT "ref_country__code_key" UNIQUE ("code")
);
CREATE TABLE "ops_secret" (
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "text" scalars.string NOT NULL,
  "about_id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "ops_secret_pkey" PRIMARY KEY ("id")
);
CREATE TABLE "crm_customer" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "name" scalars.string NOT NULL,
  "email" scalars.email NOT NULL,
  "credit" numeric(12, 2) CONSTRAINT "crm_customer_credit_check" CHECK ("credit" NOT IN ('NaN', 'Infinity', '-Infinity')),
  "country_id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "crm_customer_pkey" PRIMARY KEY ("workspace_id", "id"),
  CONSTRAINT "crm_customer__email_key" UNIQUE ("workspace_id", "email")
);
CREATE TABLE "crm_customer_sells_in" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "customer_id" scalars.uuid_v7 NOT NULL,
  "country_id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "crm_customer_sells_in_pkey" PRIMARY KEY ("workspace_id", "customer_id", "country_id")
);
CREATE TABLE "crm_contact" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "name" scalars.string NOT NULL,
  "customer_id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "crm_contact_pkey" PRIMARY KEY ("workspace_id", "id")
);
CREATE TABLE "desk_ticket" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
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
CREATE TABLE "desk_ticket_tags" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "ticket_id" scalars.uuid_v7 NOT NULL,
  "tag_id" scalars.uuid_v7 NOT NULL,
  CONSTRAINT "desk_ticket_tags_pkey" PRIMARY KEY ("workspace_id", "ticket_id", "tag_id")
);
CREATE TABLE "desk_tag" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "name" scalars.string NOT NULL,
  CONSTRAINT "desk_tag_pkey" PRIMARY KEY ("workspace_id", "id")
);
ALTER TABLE "ops_secret" ADD CONSTRAINT "ops_secret_about_id_fkey" FOREIGN KEY ("about_id") REFERENCES "ref_country" ("id") ON DELETE NO ACTION;
ALTER TABLE "crm_customer" ADD CONSTRAINT "crm_customer_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "crm_customer" ADD CONSTRAINT "crm_customer_country_id_fkey" FOREIGN KEY ("country_id") REFERENCES "ref_country" ("id") ON DELETE NO ACTION;
ALTER TABLE "crm_customer_sells_in" ADD CONSTRAINT "crm_customer_sells_in_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "crm_customer_sells_in" ADD CONSTRAINT "crm_customer_sells_in_customer_id_fkey" FOREIGN KEY ("workspace_id", "customer_id") REFERENCES "crm_customer" ("workspace_id", "id") ON DELETE CASCADE;
ALTER TABLE "crm_customer_sells_in" ADD CONSTRAINT "crm_customer_sells_in_country_id_fkey" FOREIGN KEY ("country_id") REFERENCES "ref_country" ("id") ON DELETE CASCADE;
ALTER TABLE "crm_contact" ADD CONSTRAINT "crm_contact_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "crm_contact" ADD CONSTRAINT "crm_contact_customer_id_fkey" FOREIGN KEY ("workspace_id", "customer_id") REFERENCES "crm_customer" ("workspace_id", "id") ON DELETE CASCADE;
ALTER TABLE "desk_ticket" ADD CONSTRAINT "desk_ticket_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "desk_ticket" ADD CONSTRAINT "desk_ticket_customer_id_fkey" FOREIGN KEY ("workspace_id", "customer_id") REFERENCES "crm_customer" ("workspace_id", "id") ON DELETE SET NULL ("customer_id");
ALTER TABLE "desk_ticket" ADD CONSTRAINT "desk_ticket_assignee_fkey" FOREIGN KEY ("workspace_id", "assignee") REFERENCES "scalars_access"."members" ("workspace_id", "user_id") ON DELETE SET NULL ("assignee");
ALTER TABLE "desk_ticket_tags" ADD CONSTRAINT "desk_ticket_tags_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "desk_ticket_tags" ADD CONSTRAINT "desk_ticket_tags_ticket_id_fkey" FOREIGN KEY ("workspace_id", "ticket_id") REFERENCES "desk_ticket" ("workspace_id", "id") ON DELETE CASCADE;
ALTER TABLE "desk_ticket_tags" ADD CONSTRAINT "desk_ticket_tags_tag_id_fkey" FOREIGN KEY ("workspace_id", "tag_id") REFERENCES "desk_tag" ("workspace_id", "id") ON DELETE CASCADE;
ALTER TABLE "desk_tag" ADD CONSTRAINT "desk_tag_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
CREATE INDEX "ops_secret_about_id_idx" ON "ops_secret" ("about_id");
CREATE INDEX "crm_customer_country_id_idx" ON "crm_customer" ("country_id");
CREATE INDEX "crm_customer_sells_in_country_id_idx" ON "crm_customer_sells_in" ("country_id");
CREATE INDEX "crm_contact_customer_id_idx" ON "crm_contact" ("workspace_id", "customer_id");
CREATE INDEX "desk_ticket_customer_id_idx" ON "desk_ticket" ("workspace_id", "customer_id");
CREATE INDEX "desk_ticket_assignee_idx" ON "desk_ticket" ("workspace_id", "assignee");
CREATE INDEX "desk_ticket_tags_tag_id_idx" ON "desk_ticket_tags" ("workspace_id", "tag_id");

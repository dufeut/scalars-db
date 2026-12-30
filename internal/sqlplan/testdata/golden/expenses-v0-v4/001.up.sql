CREATE TABLE "expenses_expense" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "created_by" text DEFAULT scalars_api.signed_in(),
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "title" scalars.string NOT NULL CONSTRAINT "expenses_expense_title_check" CHECK ((char_length("title") <= 200) AND (char_length("title") >= 1)),
  "spent_on" scalars.date NOT NULL,
  "category" text NOT NULL CONSTRAINT "expenses_expense_category_check" CHECK ("category" = ANY (ARRAY['travel', 'food', 'equipment', 'other'])),
  "amount_cents" scalars.int64 NOT NULL CONSTRAINT "expenses_expense_amount_cents_check" CHECK ("amount_cents" > '0'::bigint),
  "currency" scalars.currency NOT NULL,
  "comment" scalars.text,
  "status" text NOT NULL CONSTRAINT "expenses_expense_status_check" CHECK ("status" = ANY (ARRAY['draft', 'submitted', 'approved', 'rejected'])),
  "created_at" scalars.date_time NOT NULL,
  CONSTRAINT "expenses_expense_pkey" PRIMARY KEY ("workspace_id", "id")
);
ALTER TABLE "expenses_expense" ENABLE ROW LEVEL SECURITY;
CREATE TABLE "expenses_decision" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "created_by" text DEFAULT scalars_api.signed_in(),
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "expense_id" scalars.uuid_v7 NOT NULL,
  "decision" text NOT NULL CONSTRAINT "expenses_decision_decision_check" CHECK ("decision" = ANY (ARRAY['approved', 'rejected'])),
  "amount_cents" scalars.int64 NOT NULL,
  "comment" scalars.text,
  "created_at" scalars.date_time NOT NULL,
  CONSTRAINT "expenses_decision_pkey" PRIMARY KEY ("workspace_id", "id")
);
ALTER TABLE "expenses_decision" ENABLE ROW LEVEL SECURITY;
CREATE TABLE "expenses_payment" (
  "workspace_id" uuid DEFAULT scalars_api.workspace() NOT NULL,
  "created_by" text DEFAULT scalars_api.signed_in(),
  "id" scalars.uuid_v7 DEFAULT scalars_api.new_id() NOT NULL,
  "expense_id" scalars.uuid_v7 NOT NULL,
  "paid_on" scalars.date NOT NULL,
  "created_at" scalars.date_time NOT NULL,
  CONSTRAINT "expenses_payment_pkey" PRIMARY KEY ("workspace_id", "id"),
  CONSTRAINT "expenses_payment_expense_id_key" UNIQUE ("workspace_id", "expense_id")
);
ALTER TABLE "expenses_payment" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "expenses_expense" ADD CONSTRAINT "expenses_expense_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "expenses_decision" ADD CONSTRAINT "expenses_decision_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "expenses_decision" ADD CONSTRAINT "expenses_decision_expense_id_fkey" FOREIGN KEY ("workspace_id", "expense_id") REFERENCES "expenses_expense" ("workspace_id", "id") ON DELETE CASCADE;
ALTER TABLE "expenses_payment" ADD CONSTRAINT "expenses_payment_workspace_id_fkey" FOREIGN KEY ("workspace_id") REFERENCES "scalars_access"."workspaces" ("id") ON DELETE CASCADE;
ALTER TABLE "expenses_payment" ADD CONSTRAINT "expenses_payment_expense_id_fkey" FOREIGN KEY ("workspace_id", "expense_id") REFERENCES "expenses_expense" ("workspace_id", "id") ON DELETE NO ACTION;
CREATE INDEX "expenses_decision_expense_id_idx" ON "expenses_decision" ("workspace_id", "expense_id");
CREATE INDEX "expenses_payment_expense_id_idx" ON "expenses_payment" ("workspace_id", "expense_id");
ALTER TABLE "expenses_expense" ALTER COLUMN "category" SET DEFAULT 'other';
ALTER TABLE "expenses_expense" ALTER COLUMN "currency" SET DEFAULT 'USD';
ALTER TABLE "expenses_expense" ALTER COLUMN "status" SET DEFAULT 'draft';
ALTER TABLE "expenses_expense" ALTER COLUMN "created_at" SET DEFAULT pg_catalog.now();
ALTER TABLE "expenses_decision" ALTER COLUMN "created_at" SET DEFAULT pg_catalog.now();
ALTER TABLE "expenses_payment" ALTER COLUMN "created_at" SET DEFAULT pg_catalog.now();
CREATE SCHEMA IF NOT EXISTS "scalars_rules";
REVOKE ALL ON SCHEMA "scalars_rules" FROM PUBLIC;
CREATE FUNCTION "scalars_rules"."expenses:expense rules"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  k record;
  seen uuid[];
  edited boolean;
  moves text[];
BEGIN
  IF TG_OP = 'DELETE' THEN
    IF (OLD."status"::text = ANY (ARRAY['draft', 'rejected']::text[])) IS NOT TRUE THEN
      RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('expenses:expense: "status" is "', OLD."status"::text, '", and "delete" of expenses:expense allows only ', '"draft", "rejected"');
    END IF;
    RETURN OLD;
  END IF;
  edited := NEW."workspace_id" IS DISTINCT FROM OLD."workspace_id"
    OR NEW."created_by" IS DISTINCT FROM OLD."created_by"
    OR NEW."id" IS DISTINCT FROM OLD."id"
    OR NEW."title" IS DISTINCT FROM OLD."title"
    OR NEW."spent_on" IS DISTINCT FROM OLD."spent_on"
    OR NEW."category" IS DISTINCT FROM OLD."category"
    OR NEW."amount_cents" IS DISTINCT FROM OLD."amount_cents"
    OR NEW."currency" IS DISTINCT FROM OLD."currency"
    OR NEW."comment" IS DISTINCT FROM OLD."comment"
    OR NEW."created_at" IS DISTINCT FROM OLD."created_at";
  IF edited AND (OLD."status"::text = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
    RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('expenses:expense: "status" is "', OLD."status"::text, '", and "change" of expenses:expense allows only ', '"draft"');
  END IF;
  IF NEW."status"::text IS DISTINCT FROM OLD."status"::text THEN
    moves := CASE OLD."status"::text WHEN 'draft' THEN ARRAY['submitted']::text[] WHEN 'rejected' THEN ARRAY['draft', 'submitted']::text[] WHEN 'submitted' THEN ARRAY['draft']::text[] ELSE '{}' END;
    IF (NEW."status"::text = ANY (moves)) IS NOT TRUE THEN
      RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_move', DETAIL = pg_catalog.concat('expenses:expense: "status" is "', OLD."status"::text, '", and "moves" of expenses:expense allows only ', CASE WHEN moves = '{}' THEN 'nothing' ELSE '"' || pg_catalog.array_to_string(moves, '", "') || '"' END);
    END IF;
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:expense rules"() FROM PUBLIC;
CREATE TRIGGER scalars_1_rules BEFORE UPDATE OR DELETE ON "public"."expenses_expense" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_expense"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:expense rules"();
CREATE FUNCTION "scalars_rules"."expenses:decision links"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
BEGIN
  IF NEW."expense_id" IS NOT NULL AND (TG_OP = 'INSERT' OR NEW."expense_id" IS DISTINCT FROM OLD."expense_id") AND scalars_api.reads_linked('expenses:expense')
    AND NOT EXISTS (SELECT FROM "public"."expenses_expense" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."expense_id" AND p."created_by" = scalars_api.sub())
    AND NOT EXISTS (SELECT FROM "scalars_rules"."expenses:expense linked"() x WHERE x = NEW."expense_id")
  THEN
    RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = 'new row violates row-level security policy for table "expenses_decision"';
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:decision links"() FROM PUBLIC;
CREATE TRIGGER scalars_0_links BEFORE INSERT OR UPDATE ON "public"."expenses_decision" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_decision"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:decision links"();
CREATE FUNCTION "scalars_rules"."expenses:decision rules"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  k record;
  seen uuid[];
BEGIN
  IF TG_OP = 'DELETE' THEN
    RETURN OLD;
  END IF;
  IF NEW."expense_id" IS DISTINCT FROM OLD."expense_id" THEN
    seen := '{}';
    FOR k IN SELECT r."id" AS id, r."status"::text AS s1 FROM "public"."expenses_expense" r WHERE r."workspace_id" = OLD."workspace_id" AND r."id" = NEW."expense_id" FOR SHARE LOOP
      seen := seen || k.id::uuid;
      IF (k.s1 = ANY (ARRAY['submitted']::text[])) IS NOT TRUE THEN
        RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('expenses:expense: "status" is "', k.s1, '", and "add" of expenses:decision allows only ', '"submitted"');
      END IF;
    END LOOP;
    IF NEW."expense_id" IS NOT NULL AND NEW."expense_id" IS DISTINCT FROM OLD."expense_id" AND NEW."expense_id" <> ALL (seen) THEN
      RAISE EXCEPTION USING ERRCODE = '23503', MESSAGE = 'insert or update on table "expenses_decision" violates foreign key constraint "expenses_decision_expense_id_fkey"';
    END IF;
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:decision rules"() FROM PUBLIC;
CREATE TRIGGER scalars_1_rules BEFORE UPDATE OR DELETE ON "public"."expenses_decision" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_decision"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:decision rules"();
CREATE FUNCTION "scalars_rules"."expenses:decision added"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  k record;
  own text;
  wrong text;
  changed text;
BEGIN
  FOR k IN SELECT r."id" AS id, r."status"::text AS s1, r."created_by" = NEW."created_by" AS own, pg_catalog.to_jsonb(r."amount_cents") IS NOT DISTINCT FROM pg_catalog.to_jsonb(NEW."amount_cents") AS m1 FROM "public"."expenses_expense" r WHERE r."workspace_id" = NEW."workspace_id" AND r."id" = NEW."expense_id" FOR NO KEY UPDATE LOOP
    IF wrong IS NULL AND (k.s1 = ANY (ARRAY['submitted']::text[])) IS NOT TRUE THEN
      wrong := pg_catalog.concat('expenses:expense: "status" is "', k.s1, '", and "add" of expenses:decision allows only ', '"submitted"');
    END IF;
    IF k.own THEN
      own := 'expenses:expense: "created_by" is yourself, and "add" of expenses:decision allows only "others"';
    END IF;
    IF NOT k.m1 THEN
      changed := 'expenses:decision: "amount_cents" is not what "amount_cents" of expenses:expense is now';
    END IF;
  END LOOP;
  IF own IS NOT NULL THEN
    RAISE EXCEPTION USING ERRCODE = 'PT403', MESSAGE = 'not_your_own', DETAIL = own;
  END IF;
  IF wrong IS NOT NULL THEN
    RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = wrong;
  END IF;
  IF changed IS NOT NULL THEN
    RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'changed_meanwhile', DETAIL = changed;
  END IF;
  UPDATE "public"."expenses_expense" r SET "status" = NEW."decision"::text WHERE r."workspace_id" = NEW."workspace_id" AND r."id" = NEW."expense_id";
  RETURN NULL;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:decision added"() FROM PUBLIC;
CREATE TRIGGER scalars_3_added AFTER INSERT ON "public"."expenses_decision" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_decision"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:decision added"();
CREATE FUNCTION "scalars_rules"."expenses:payment links"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
BEGIN
  IF NEW."expense_id" IS NOT NULL AND (TG_OP = 'INSERT' OR NEW."expense_id" IS DISTINCT FROM OLD."expense_id") AND scalars_api.reads_linked('expenses:expense')
    AND NOT EXISTS (SELECT FROM "public"."expenses_expense" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."expense_id" AND p."created_by" = scalars_api.sub())
    AND NOT EXISTS (SELECT FROM "scalars_rules"."expenses:expense linked"() x WHERE x = NEW."expense_id")
  THEN
    RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = 'new row violates row-level security policy for table "expenses_payment"';
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:payment links"() FROM PUBLIC;
CREATE TRIGGER scalars_0_links BEFORE INSERT OR UPDATE ON "public"."expenses_payment" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_payment"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:payment links"();
CREATE FUNCTION "scalars_rules"."expenses:payment rules"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  k record;
  seen uuid[];
BEGIN
  IF TG_OP = 'DELETE' THEN
    RETURN OLD;
  END IF;
  IF NEW."expense_id" IS DISTINCT FROM OLD."expense_id" THEN
    seen := '{}';
    FOR k IN SELECT r."id" AS id, r."status"::text AS s1 FROM "public"."expenses_expense" r WHERE r."workspace_id" = OLD."workspace_id" AND r."id" = NEW."expense_id" FOR SHARE LOOP
      seen := seen || k.id::uuid;
      IF (k.s1 = ANY (ARRAY['approved']::text[])) IS NOT TRUE THEN
        RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('expenses:expense: "status" is "', k.s1, '", and "add" of expenses:payment allows only ', '"approved"');
      END IF;
    END LOOP;
    IF NEW."expense_id" IS NOT NULL AND NEW."expense_id" IS DISTINCT FROM OLD."expense_id" AND NEW."expense_id" <> ALL (seen) THEN
      RAISE EXCEPTION USING ERRCODE = '23503', MESSAGE = 'insert or update on table "expenses_payment" violates foreign key constraint "expenses_payment_expense_id_fkey"';
    END IF;
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:payment rules"() FROM PUBLIC;
CREATE TRIGGER scalars_1_rules BEFORE UPDATE OR DELETE ON "public"."expenses_payment" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_payment"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:payment rules"();
CREATE FUNCTION "scalars_rules"."expenses:payment added"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  k record;
BEGIN
  FOR k IN SELECT r."id" AS id, r."status"::text AS s1 FROM "public"."expenses_expense" r WHERE r."workspace_id" = NEW."workspace_id" AND r."id" = NEW."expense_id" FOR SHARE LOOP
    IF (k.s1 = ANY (ARRAY['approved']::text[])) IS NOT TRUE THEN
      RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('expenses:expense: "status" is "', k.s1, '", and "add" of expenses:payment allows only ', '"approved"');
    END IF;
  END LOOP;
  RETURN NULL;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:payment added"() FROM PUBLIC;
CREATE TRIGGER scalars_3_added AFTER INSERT ON "public"."expenses_payment" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_payment"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:payment added"();
CREATE OR REPLACE FUNCTION "scalars_rules"."expenses:expense linked"() RETURNS SETOF uuid LANGUAGE plpgsql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
#variable_conflict use_variable
DECLARE
  here uuid;
  me text;
  mine text[];
BEGIN
  IF NOT scalars_api.reads_linked('expenses:expense') THEN
    RETURN;
  END IF;
  here := scalars_api.workspace();
  me := scalars_api.sub();
  SELECT m.roles INTO mine FROM scalars_access.members m WHERE m.workspace_id = here AND m.user_id = me;
  IF scalars_api.allows(mine, 'expenses:decision', 'read', true) THEN
    RETURN QUERY SELECT x."expense_id"::pg_catalog.uuid FROM "public"."expenses_decision" x WHERE x."workspace_id" = here AND x."expense_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'expenses:decision', 'read', false) THEN
    RETURN QUERY SELECT x."expense_id"::pg_catalog.uuid FROM "public"."expenses_decision" x WHERE x."workspace_id" = here AND x."expense_id" IS NOT NULL AND x."created_by" = me;
  END IF;
  IF scalars_api.allows(mine, 'expenses:payment', 'read', true) THEN
    RETURN QUERY SELECT x."expense_id"::pg_catalog.uuid FROM "public"."expenses_payment" x WHERE x."workspace_id" = here AND x."expense_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'expenses:payment', 'read', false) THEN
    RETURN QUERY SELECT x."expense_id"::pg_catalog.uuid FROM "public"."expenses_payment" x WHERE x."workspace_id" = here AND x."expense_id" IS NOT NULL AND x."created_by" = me;
  END IF;
END
$rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:expense linked"() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION "scalars_rules"."expenses:expense linked"() TO "app_user";
REVOKE ALL ON "expenses_expense" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "expenses_expense" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "expenses_expense" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:expense', 'read')) AND ((SELECT scalars_api.all_rows('expenses:expense', 'read')) OR "created_by" = (SELECT scalars_api.sub()) OR "id" IN (SELECT "scalars_rules"."expenses:expense linked"())));
CREATE POLICY scalars_add ON "expenses_expense" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('expenses:expense', 'add')));
CREATE POLICY scalars_change ON "expenses_expense" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:expense', 'change')) AND ((SELECT scalars_api.all_rows('expenses:expense', 'change')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "expenses_expense" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:expense', 'delete')) AND ((SELECT scalars_api.all_rows('expenses:expense', 'delete')) OR "created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, DELETE, INSERT ("id", "title", "spent_on", "category", "amount_cents", "currency", "comment"), UPDATE ("title", "spent_on", "category", "amount_cents", "currency", "comment", "status") ON "expenses_expense" TO "app_user";
REVOKE ALL ON "expenses_decision" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "expenses_decision" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "expenses_decision" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:decision', 'read')) AND ((SELECT scalars_api.all_rows('expenses:decision', 'read')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_add ON "expenses_decision" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('expenses:decision', 'add')));
CREATE POLICY scalars_change ON "expenses_decision" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:decision', 'change')) AND ((SELECT scalars_api.all_rows('expenses:decision', 'change')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "expenses_decision" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:decision', 'delete')) AND ((SELECT scalars_api.all_rows('expenses:decision', 'delete')) OR "created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, INSERT ("id", "expense_id", "decision", "amount_cents", "comment") ON "expenses_decision" TO "app_user";
REVOKE ALL ON "expenses_payment" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "expenses_payment" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "expenses_payment" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:payment', 'read')) AND ((SELECT scalars_api.all_rows('expenses:payment', 'read')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_add ON "expenses_payment" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('expenses:payment', 'add')));
CREATE POLICY scalars_change ON "expenses_payment" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:payment', 'change')) AND ((SELECT scalars_api.all_rows('expenses:payment', 'change')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "expenses_payment" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:payment', 'delete')) AND ((SELECT scalars_api.all_rows('expenses:payment', 'delete')) OR "created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, DELETE, INSERT ("id", "expense_id", "paid_on") ON "expenses_payment" TO "app_user";
DELETE FROM scalars_api.models;
INSERT INTO scalars_api.models (model, access) VALUES ('expenses:expense', 'workspace'), ('expenses:decision', 'workspace'), ('expenses:payment', 'workspace');

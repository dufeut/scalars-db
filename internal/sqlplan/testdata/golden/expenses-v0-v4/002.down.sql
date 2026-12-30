ALTER TABLE "expenses_expense" RENAME COLUMN "state" TO "status";
ALTER TABLE "expenses_expense" RENAME CONSTRAINT "expenses_expense_state_check" TO "expenses_expense_status_check";
DROP TRIGGER scalars_1_rules ON "public"."expenses_expense";
DROP FUNCTION "scalars_rules"."expenses:expense rules"();
DROP TRIGGER scalars_0_links ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision links"();
DROP TRIGGER scalars_1_rules ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision rules"();
DROP TRIGGER scalars_3_added ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision added"();
DROP TRIGGER scalars_0_links ON "public"."expenses_payment";
DROP FUNCTION "scalars_rules"."expenses:payment links"();
DROP TRIGGER scalars_1_rules ON "public"."expenses_payment";
DROP FUNCTION "scalars_rules"."expenses:payment rules"();
DROP TRIGGER scalars_3_added ON "public"."expenses_payment";
DROP FUNCTION "scalars_rules"."expenses:payment added"();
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
DROP POLICY IF EXISTS scalars_wall ON "expenses_expense";
DROP POLICY IF EXISTS scalars_read ON "expenses_expense";
DROP POLICY IF EXISTS scalars_add ON "expenses_expense";
DROP POLICY IF EXISTS scalars_change ON "expenses_expense";
DROP POLICY IF EXISTS scalars_delete ON "expenses_expense";
REVOKE ALL ON "expenses_expense" FROM PUBLIC, "app_user";
CREATE POLICY scalars_wall ON "expenses_expense" AS RESTRICTIVE TO PUBLIC USING ("workspace_id" = (SELECT scalars_api.workspace()));
CREATE POLICY scalars_read ON "expenses_expense" FOR SELECT TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:expense', 'read')) AND ((SELECT scalars_api.all_rows('expenses:expense', 'read')) OR "created_by" = (SELECT scalars_api.sub()) OR "id" IN (SELECT "scalars_rules"."expenses:expense linked"())));
CREATE POLICY scalars_add ON "expenses_expense" FOR INSERT TO "app_user" WITH CHECK ("workspace_id" = (SELECT scalars_api.can('expenses:expense', 'add')));
CREATE POLICY scalars_change ON "expenses_expense" FOR UPDATE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:expense', 'change')) AND ((SELECT scalars_api.all_rows('expenses:expense', 'change')) OR "created_by" = (SELECT scalars_api.sub())));
CREATE POLICY scalars_delete ON "expenses_expense" FOR DELETE TO "app_user" USING ("workspace_id" = (SELECT scalars_api.can('expenses:expense', 'delete')) AND ((SELECT scalars_api.all_rows('expenses:expense', 'delete')) OR "created_by" = (SELECT scalars_api.sub())));
GRANT SELECT, DELETE, INSERT ("id", "title", "spent_on", "category", "amount_cents", "currency", "comment"), UPDATE ("title", "spent_on", "category", "amount_cents", "currency", "comment", "status") ON "expenses_expense" TO "app_user";

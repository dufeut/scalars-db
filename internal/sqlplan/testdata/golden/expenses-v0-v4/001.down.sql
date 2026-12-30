ALTER TABLE "expenses_payment" DROP COLUMN "created_at";
DROP TRIGGER scalars_0_links ON "public"."expenses_payment";
DROP FUNCTION "scalars_rules"."expenses:payment links"();
DROP TRIGGER scalars_1_rules ON "public"."expenses_payment";
DROP FUNCTION "scalars_rules"."expenses:payment rules"();
DROP TRIGGER scalars_3_added ON "public"."expenses_payment";
DROP FUNCTION "scalars_rules"."expenses:payment added"();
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
ALTER TABLE "expenses_payment" DROP COLUMN "paid_on";
DROP TRIGGER scalars_0_links ON "public"."expenses_payment";
DROP FUNCTION "scalars_rules"."expenses:payment links"();
DROP TRIGGER scalars_1_rules ON "public"."expenses_payment";
DROP FUNCTION "scalars_rules"."expenses:payment rules"();
DROP TRIGGER scalars_3_added ON "public"."expenses_payment";
DROP FUNCTION "scalars_rules"."expenses:payment added"();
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
ALTER TABLE "expenses_payment" DROP CONSTRAINT "expenses_payment_expense_id_fkey";
ALTER TABLE "expenses_payment" DROP CONSTRAINT "expenses_payment_expense_id_key";
DROP INDEX "expenses_payment_expense_id_idx";
ALTER TABLE "expenses_payment" DROP COLUMN "expense_id";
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
END
$rules$;
DROP TRIGGER scalars_0_links ON "public"."expenses_payment";
DROP FUNCTION "scalars_rules"."expenses:payment links"();
DROP TRIGGER scalars_1_rules ON "public"."expenses_payment";
DROP FUNCTION "scalars_rules"."expenses:payment rules"();
DROP TRIGGER scalars_3_added ON "public"."expenses_payment";
DROP FUNCTION "scalars_rules"."expenses:payment added"();
DROP TABLE "expenses_payment";
ALTER TABLE "expenses_decision" DROP COLUMN "created_at";
DROP TRIGGER scalars_0_links ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision links"();
DROP TRIGGER scalars_1_rules ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision rules"();
DROP TRIGGER scalars_3_added ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision added"();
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
ALTER TABLE "expenses_decision" DROP COLUMN "comment";
DROP TRIGGER scalars_0_links ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision links"();
DROP TRIGGER scalars_1_rules ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision rules"();
DROP TRIGGER scalars_3_added ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision added"();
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
ALTER TABLE "expenses_decision" DROP COLUMN "amount_cents";
DROP TRIGGER scalars_0_links ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision links"();
DROP TRIGGER scalars_1_rules ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision rules"();
DROP TRIGGER scalars_3_added ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision added"();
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
BEGIN
  FOR k IN SELECT r."id" AS id, r."status"::text AS s1, r."created_by" = NEW."created_by" AS own FROM "public"."expenses_expense" r WHERE r."workspace_id" = NEW."workspace_id" AND r."id" = NEW."expense_id" FOR NO KEY UPDATE LOOP
    IF wrong IS NULL AND (k.s1 = ANY (ARRAY['submitted']::text[])) IS NOT TRUE THEN
      wrong := pg_catalog.concat('expenses:expense: "status" is "', k.s1, '", and "add" of expenses:decision allows only ', '"submitted"');
    END IF;
    IF k.own THEN
      own := 'expenses:expense: "created_by" is yourself, and "add" of expenses:decision allows only "others"';
    END IF;
  END LOOP;
  IF own IS NOT NULL THEN
    RAISE EXCEPTION USING ERRCODE = 'PT403', MESSAGE = 'not_your_own', DETAIL = own;
  END IF;
  IF wrong IS NOT NULL THEN
    RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = wrong;
  END IF;
  UPDATE "public"."expenses_expense" r SET "status" = NEW."decision"::text WHERE r."workspace_id" = NEW."workspace_id" AND r."id" = NEW."expense_id";
  RETURN NULL;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:decision added"() FROM PUBLIC;
CREATE TRIGGER scalars_3_added AFTER INSERT ON "public"."expenses_decision" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_decision"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:decision added"();
ALTER TABLE "expenses_decision" DROP COLUMN "decision";
DROP TRIGGER scalars_0_links ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision links"();
DROP TRIGGER scalars_1_rules ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision rules"();
DROP TRIGGER scalars_3_added ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision added"();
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
BEGIN
  FOR k IN SELECT r."id" AS id, r."status"::text AS s1, r."created_by" = NEW."created_by" AS own FROM "public"."expenses_expense" r WHERE r."workspace_id" = NEW."workspace_id" AND r."id" = NEW."expense_id" FOR SHARE LOOP
    IF wrong IS NULL AND (k.s1 = ANY (ARRAY['submitted']::text[])) IS NOT TRUE THEN
      wrong := pg_catalog.concat('expenses:expense: "status" is "', k.s1, '", and "add" of expenses:decision allows only ', '"submitted"');
    END IF;
    IF k.own THEN
      own := 'expenses:expense: "created_by" is yourself, and "add" of expenses:decision allows only "others"';
    END IF;
  END LOOP;
  IF own IS NOT NULL THEN
    RAISE EXCEPTION USING ERRCODE = 'PT403', MESSAGE = 'not_your_own', DETAIL = own;
  END IF;
  IF wrong IS NOT NULL THEN
    RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = wrong;
  END IF;
  RETURN NULL;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:decision added"() FROM PUBLIC;
CREATE TRIGGER scalars_3_added AFTER INSERT ON "public"."expenses_decision" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_decision"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:decision added"();
ALTER TABLE "expenses_decision" DROP CONSTRAINT "expenses_decision_expense_id_fkey";
DROP INDEX "expenses_decision_expense_id_idx";
ALTER TABLE "expenses_decision" DROP COLUMN "expense_id";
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
END
$rules$;
DROP TRIGGER scalars_0_links ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision links"();
DROP TRIGGER scalars_1_rules ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision rules"();
DROP TRIGGER scalars_3_added ON "public"."expenses_decision";
DROP FUNCTION "scalars_rules"."expenses:decision added"();
DROP TABLE "expenses_decision";
ALTER TABLE "expenses_expense" DROP COLUMN "created_at";
DROP TRIGGER scalars_1_rules ON "public"."expenses_expense";
DROP FUNCTION "scalars_rules"."expenses:expense rules"();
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
    OR NEW."comment" IS DISTINCT FROM OLD."comment";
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
ALTER TABLE "expenses_expense" DROP COLUMN "status";
DROP TRIGGER scalars_1_rules ON "public"."expenses_expense";
DROP FUNCTION "scalars_rules"."expenses:expense rules"();
ALTER TABLE "expenses_expense" DROP COLUMN "comment";
ALTER TABLE "expenses_expense" DROP COLUMN "currency";
ALTER TABLE "expenses_expense" DROP COLUMN "amount_cents";
ALTER TABLE "expenses_expense" DROP COLUMN "category";
ALTER TABLE "expenses_expense" DROP COLUMN "spent_on";
ALTER TABLE "expenses_expense" DROP COLUMN "title";
DROP TABLE "expenses_expense";
DROP FUNCTION "scalars_rules"."expenses:expense linked"();
DELETE FROM scalars_api.models;
DELETE FROM scalars_api.rights;
DROP SCHEMA "scalars_rules";

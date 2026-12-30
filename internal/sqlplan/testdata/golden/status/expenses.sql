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
    OR NEW."amount_cents" IS DISTINCT FROM OLD."amount_cents"
    OR NEW."closed_at" IS DISTINCT FROM OLD."closed_at";
  IF edited AND (OLD."status"::text = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
    RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('expenses:expense: "status" is "', OLD."status"::text, '", and "change" of expenses:expense allows only ', '"draft"');
  END IF;
  IF NEW."status"::text IS DISTINCT FROM OLD."status"::text THEN
    moves := CASE OLD."status"::text WHEN 'draft' THEN ARRAY['submitted']::text[] WHEN 'rejected' THEN ARRAY['draft']::text[] WHEN 'submitted' THEN ARRAY['draft']::text[] ELSE '{}' END;
    IF (NEW."status"::text = ANY (moves)) IS NOT TRUE THEN
      RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_move', DETAIL = pg_catalog.concat('expenses:expense: "status" is "', OLD."status"::text, '", and "moves" of expenses:expense allows only ', CASE WHEN moves = '{}' THEN 'nothing' ELSE '"' || pg_catalog.array_to_string(moves, '", "') || '"' END);
    END IF;
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:expense rules"() FROM PUBLIC;
CREATE TRIGGER scalars_1_rules BEFORE UPDATE OR DELETE ON "public"."expenses_expense" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_expense"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:expense rules"();
CREATE FUNCTION "scalars_rules"."expenses:expense since"() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  holds boolean;
  held boolean;
  given boolean;
BEGIN
  holds := (NEW."status"::text = ANY (ARRAY['approved', 'rejected']::text[])) IS TRUE;
  held := false;
  given := NEW."closed_at" IS NOT NULL;
  IF TG_OP = 'UPDATE' THEN
    held := (OLD."status"::text = ANY (ARRAY['approved', 'rejected']::text[])) IS TRUE;
    given := given AND NEW."closed_at" IS DISTINCT FROM OLD."closed_at";
  END IF;
  IF holds AND NOT held AND NOT given THEN
    NEW."closed_at" := pg_catalog.now();
  ELSIF held AND NOT holds THEN
    NEW."closed_at" := NULL;
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:expense since"() FROM PUBLIC;
CREATE TRIGGER scalars_2_since BEFORE INSERT OR UPDATE ON "public"."expenses_expense" FOR EACH ROW EXECUTE FUNCTION "scalars_rules"."expenses:expense since"();
CREATE FUNCTION "scalars_rules"."expenses:expense.tags rules"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  k record;
  seen uuid[];
  edited boolean;
BEGIN
  IF TG_OP = 'DELETE' THEN
    FOR k IN SELECT r."id" AS id, r."status"::text AS s1 FROM "public"."expenses_expense" r WHERE r."workspace_id" = OLD."workspace_id" AND r."id" = OLD."expense_id" FOR SHARE LOOP
      IF (k.s1 = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
        RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('expenses:expense: "status" is "', k.s1, '", and "change" of expenses:expense allows only ', '"draft"');
      END IF;
    END LOOP;
    RETURN OLD;
  END IF;
  edited := NEW."workspace_id" IS DISTINCT FROM OLD."workspace_id"
    OR NEW."expense_id" IS DISTINCT FROM OLD."expense_id"
    OR NEW."tag_id" IS DISTINCT FROM OLD."tag_id";
  IF edited THEN
    seen := '{}';
    FOR k IN SELECT r."id" AS id, r."status"::text AS s1 FROM "public"."expenses_expense" r WHERE r."workspace_id" = OLD."workspace_id" AND r."id" = ANY (ARRAY[OLD."expense_id", NEW."expense_id"]) ORDER BY r."id" FOR SHARE LOOP
      seen := seen || k.id::uuid;
      IF (k.s1 = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
        RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('expenses:expense: "status" is "', k.s1, '", and "change" of expenses:expense allows only ', '"draft"');
      END IF;
    END LOOP;
    IF NEW."expense_id" IS NOT NULL AND NEW."expense_id" IS DISTINCT FROM OLD."expense_id" AND NEW."expense_id" <> ALL (seen) THEN
      RAISE EXCEPTION USING ERRCODE = '23503', MESSAGE = 'insert or update on table "expenses_expense_tags" violates foreign key constraint "expenses_expense_tags_expense_id_fkey"';
    END IF;
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:expense.tags rules"() FROM PUBLIC;
CREATE TRIGGER scalars_1_rules BEFORE UPDATE OR DELETE ON "public"."expenses_expense_tags" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_expense_tags"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:expense.tags rules"();
CREATE FUNCTION "scalars_rules"."expenses:expense.tags links"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
BEGIN
  IF NEW."tag_id" IS NOT NULL AND (TG_OP = 'INSERT' OR NEW."tag_id" IS DISTINCT FROM OLD."tag_id") AND scalars_api.reads_linked('expenses:tag')
    AND NOT EXISTS (SELECT FROM "public"."expenses_tag" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."tag_id" AND p."created_by" = scalars_api.sub())
    AND NOT EXISTS (SELECT FROM "scalars_rules"."expenses:tag linked"() x WHERE x = NEW."tag_id")
  THEN
    RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = 'new row violates row-level security policy for table "expenses_expense_tags"';
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:expense.tags links"() FROM PUBLIC;
CREATE TRIGGER scalars_4_links BEFORE INSERT OR UPDATE ON "public"."expenses_expense_tags" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_expense_tags"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:expense.tags links"();
CREATE FUNCTION "scalars_rules"."expenses:expense.tags added"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  k record;
BEGIN
  FOR k IN SELECT r."id" AS id, r."status"::text AS s1 FROM "public"."expenses_expense" r WHERE r."workspace_id" = NEW."workspace_id" AND r."id" = NEW."expense_id" FOR SHARE LOOP
    IF (k.s1 = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
      RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('expenses:expense: "status" is "', k.s1, '", and "change" of expenses:expense allows only ', '"draft"');
    END IF;
  END LOOP;
  RETURN NULL;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."expenses:expense.tags added"() FROM PUBLIC;
CREATE TRIGGER scalars_3_added AFTER INSERT ON "public"."expenses_expense_tags" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_expense_tags"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:expense.tags added"();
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
CREATE TRIGGER scalars_4_links BEFORE INSERT OR UPDATE ON "public"."expenses_decision" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_decision"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:decision links"();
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
CREATE TRIGGER scalars_3_added AFTER INSERT ON "public"."expenses_decision" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."expenses_decision"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."expenses:decision added"()

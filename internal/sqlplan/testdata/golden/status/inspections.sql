CREATE FUNCTION "scalars_rules"."inspections:inspection rules"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  k record;
  seen uuid[];
  edited boolean;
  moves text[];
BEGIN
  IF TG_OP = 'DELETE' THEN
    IF (OLD."status"::text = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
      RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('inspections:inspection: "status" is "', OLD."status"::text, '", and "delete" of inspections:inspection allows only ', '"draft"');
    END IF;
    RETURN OLD;
  END IF;
  edited := NEW."workspace_id" IS DISTINCT FROM OLD."workspace_id"
    OR NEW."created_by" IS DISTINCT FROM OLD."created_by"
    OR NEW."id" IS DISTINCT FROM OLD."id"
    OR NEW."template_id" IS DISTINCT FROM OLD."template_id";
  IF edited AND (OLD."status"::text = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
    RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('inspections:inspection: "status" is "', OLD."status"::text, '", and "change" of inspections:inspection allows only ', '"draft"');
  END IF;
  IF NEW."status"::text IS DISTINCT FROM OLD."status"::text THEN
    moves := CASE OLD."status"::text WHEN 'draft' THEN ARRAY['finished']::text[] ELSE '{}' END;
    IF (NEW."status"::text = ANY (moves)) IS NOT TRUE THEN
      RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_move', DETAIL = pg_catalog.concat('inspections:inspection: "status" is "', OLD."status"::text, '", and "moves" of inspections:inspection allows only ', CASE WHEN moves = '{}' THEN 'nothing' ELSE '"' || pg_catalog.array_to_string(moves, '", "') || '"' END);
    END IF;
  END IF;
  IF NEW."status"::text = 'finished' AND NEW."status"::text IS DISTINCT FROM OLD."status"::text THEN
    IF pg_catalog.current_setting('transaction_isolation') <> 'read committed' THEN
      RAISE EXCEPTION USING ERRCODE = 'PT500', MESSAGE = 'needs_read_committed', DETAIL = 'inspections:inspection: "status" can become "finished" only in a transaction that is READ COMMITTED';
    END IF;
    IF EXISTS (SELECT FROM "public"."inspections_answer" b WHERE b."workspace_id" = OLD."workspace_id" AND b."inspection_id" = OLD."id" AND (b."result"::text = ANY (ARRAY['ok', 'problem', 'not_applicable']::text[])) IS NOT TRUE) THEN
      RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'not_ready', DETAIL = pg_catalog.concat('inspections:inspection: "status" is "', OLD."status"::text, '", and "finished" needs "result" of every inspections:answer below to be one of "ok", "problem", "not_applicable"');
    END IF;
  END IF;
  IF NEW."template_id" IS DISTINCT FROM OLD."template_id" THEN
    seen := '{}';
    FOR k IN SELECT r."id" AS id, r."archived"::text AS s1 FROM "public"."inspections_template" r WHERE r."workspace_id" = OLD."workspace_id" AND r."id" = NEW."template_id" FOR SHARE LOOP
      seen := seen || k.id::uuid;
      IF (k.s1 = ANY (ARRAY['false']::text[])) IS NOT TRUE THEN
        RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('inspections:template: "archived" is "', k.s1, '", and "add" of inspections:inspection allows only ', '"false"');
      END IF;
    END LOOP;
    IF NEW."template_id" IS NOT NULL AND NEW."template_id" IS DISTINCT FROM OLD."template_id" AND NEW."template_id" <> ALL (seen) THEN
      RAISE EXCEPTION USING ERRCODE = '23503', MESSAGE = 'insert or update on table "inspections_inspection" violates foreign key constraint "inspections_inspection_template_id_fkey"';
    END IF;
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."inspections:inspection rules"() FROM PUBLIC;
CREATE TRIGGER scalars_1_rules BEFORE UPDATE OR DELETE ON "public"."inspections_inspection" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."inspections_inspection"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."inspections:inspection rules"();
CREATE FUNCTION "scalars_rules"."inspections:inspection links"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
BEGIN
  IF NEW."template_id" IS NOT NULL AND (TG_OP = 'INSERT' OR NEW."template_id" IS DISTINCT FROM OLD."template_id") AND scalars_api.reads_linked('inspections:template')
    AND NOT EXISTS (SELECT FROM "public"."inspections_template" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."template_id" AND p."created_by" = scalars_api.sub())
    AND NOT EXISTS (SELECT FROM "scalars_rules"."inspections:template linked"() x WHERE x = NEW."template_id")
  THEN
    RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = 'new row violates row-level security policy for table "inspections_inspection"';
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."inspections:inspection links"() FROM PUBLIC;
CREATE TRIGGER scalars_4_links BEFORE INSERT OR UPDATE ON "public"."inspections_inspection" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."inspections_inspection"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."inspections:inspection links"();
CREATE FUNCTION "scalars_rules"."inspections:inspection added"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  k record;
BEGIN
  FOR k IN SELECT r."id" AS id, r."archived"::text AS s1 FROM "public"."inspections_template" r WHERE r."workspace_id" = NEW."workspace_id" AND r."id" = NEW."template_id" FOR SHARE LOOP
    IF (k.s1 = ANY (ARRAY['false']::text[])) IS NOT TRUE THEN
      RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('inspections:template: "archived" is "', k.s1, '", and "add" of inspections:inspection allows only ', '"false"');
    END IF;
  END LOOP;
  RETURN NULL;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."inspections:inspection added"() FROM PUBLIC;
CREATE TRIGGER scalars_3_added AFTER INSERT ON "public"."inspections_inspection" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."inspections_inspection"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."inspections:inspection added"();
CREATE FUNCTION "scalars_rules"."inspections:answer rules"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  k record;
  seen uuid[];
  edited boolean;
BEGIN
  IF TG_OP = 'DELETE' THEN
    FOR k IN SELECT r."id" AS id, r."status"::text AS s1 FROM "public"."inspections_inspection" r WHERE r."workspace_id" = OLD."workspace_id" AND r."id" = OLD."inspection_id" FOR SHARE LOOP
      IF (k.s1 = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
        RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('inspections:inspection: "status" is "', k.s1, '", and "delete" of inspections:answer allows only ', '"draft"');
      END IF;
    END LOOP;
    RETURN OLD;
  END IF;
  edited := NEW."workspace_id" IS DISTINCT FROM OLD."workspace_id"
    OR NEW."created_by" IS DISTINCT FROM OLD."created_by"
    OR NEW."id" IS DISTINCT FROM OLD."id"
    OR NEW."inspection_id" IS DISTINCT FROM OLD."inspection_id"
    OR NEW."result" IS DISTINCT FROM OLD."result";
  IF edited OR NEW."inspection_id" IS DISTINCT FROM OLD."inspection_id" THEN
    seen := '{}';
    FOR k IN SELECT r."id" AS id, r."status"::text AS s1 FROM "public"."inspections_inspection" r WHERE r."workspace_id" = OLD."workspace_id" AND r."id" = ANY (ARRAY[OLD."inspection_id", NEW."inspection_id"]) ORDER BY r."id" FOR SHARE LOOP
      seen := seen || k.id::uuid;
      IF edited AND (k.s1 = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
        RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('inspections:inspection: "status" is "', k.s1, '", and "change" of inspections:answer allows only ', '"draft"');
      END IF;
      IF NEW."inspection_id" IS DISTINCT FROM OLD."inspection_id" AND k.id IN (NEW."inspection_id") AND (k.s1 = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
        RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('inspections:inspection: "status" is "', k.s1, '", and "add" of inspections:answer allows only ', '"draft"');
      END IF;
    END LOOP;
    IF NEW."inspection_id" IS NOT NULL AND NEW."inspection_id" IS DISTINCT FROM OLD."inspection_id" AND NEW."inspection_id" <> ALL (seen) THEN
      RAISE EXCEPTION USING ERRCODE = '23503', MESSAGE = 'insert or update on table "inspections_answer" violates foreign key constraint "inspections_answer_inspection_id_fkey"';
    END IF;
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."inspections:answer rules"() FROM PUBLIC;
CREATE TRIGGER scalars_1_rules BEFORE UPDATE OR DELETE ON "public"."inspections_answer" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."inspections_answer"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."inspections:answer rules"();
CREATE FUNCTION "scalars_rules"."inspections:answer links"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
BEGIN
  IF NEW."inspection_id" IS NOT NULL AND (TG_OP = 'INSERT' OR NEW."inspection_id" IS DISTINCT FROM OLD."inspection_id") AND scalars_api.reads_linked('inspections:inspection')
    AND NOT EXISTS (SELECT FROM "public"."inspections_inspection" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."inspection_id" AND p."created_by" = scalars_api.sub())
    AND NOT EXISTS (SELECT FROM "scalars_rules"."inspections:inspection linked"() x WHERE x = NEW."inspection_id")
  THEN
    RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = 'new row violates row-level security policy for table "inspections_answer"';
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."inspections:answer links"() FROM PUBLIC;
CREATE TRIGGER scalars_4_links BEFORE INSERT OR UPDATE ON "public"."inspections_answer" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."inspections_answer"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."inspections:answer links"();
CREATE FUNCTION "scalars_rules"."inspections:answer added"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  k record;
BEGIN
  FOR k IN SELECT r."id" AS id, r."status"::text AS s1 FROM "public"."inspections_inspection" r WHERE r."workspace_id" = NEW."workspace_id" AND r."id" = NEW."inspection_id" FOR SHARE LOOP
    IF (k.s1 = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
      RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('inspections:inspection: "status" is "', k.s1, '", and "add" of inspections:answer allows only ', '"draft"');
    END IF;
  END LOOP;
  RETURN NULL;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."inspections:answer added"() FROM PUBLIC;
CREATE TRIGGER scalars_3_added AFTER INSERT ON "public"."inspections_answer" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."inspections_answer"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."inspections:answer added"();
CREATE FUNCTION "scalars_rules"."inspections:answer.photos rules"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  k record;
  seen uuid[];
  edited boolean;
BEGIN
  IF TG_OP = 'DELETE' THEN
    FOR k IN SELECT r."id" AS id FROM "public"."inspections_answer" r WHERE r."workspace_id" = OLD."workspace_id" AND r."id" = OLD."answer_id" FOR SHARE LOOP
      NULL;
    END LOOP;
    FOR k IN SELECT r."id" AS id, r."status"::text AS s1 FROM "public"."inspections_inspection" r WHERE r."workspace_id" = OLD."workspace_id" AND r."id" = (SELECT p."inspection_id" FROM "public"."inspections_answer" p WHERE p."workspace_id" = OLD."workspace_id" AND p."id" = OLD."answer_id") FOR SHARE LOOP
      IF (k.s1 = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
        RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('inspections:inspection: "status" is "', k.s1, '", and "change" of inspections:answer allows only ', '"draft"');
      END IF;
    END LOOP;
    RETURN OLD;
  END IF;
  edited := NEW."workspace_id" IS DISTINCT FROM OLD."workspace_id"
    OR NEW."answer_id" IS DISTINCT FROM OLD."answer_id"
    OR NEW."photo_id" IS DISTINCT FROM OLD."photo_id";
  IF edited THEN
    seen := '{}';
    FOR k IN SELECT r."id" AS id FROM "public"."inspections_answer" r WHERE r."workspace_id" = OLD."workspace_id" AND r."id" = ANY (ARRAY[OLD."answer_id", NEW."answer_id"]) ORDER BY r."id" FOR SHARE LOOP
      seen := seen || k.id::uuid;
    END LOOP;
    IF NEW."answer_id" IS NOT NULL AND NEW."answer_id" IS DISTINCT FROM OLD."answer_id" AND NEW."answer_id" <> ALL (seen) THEN
      RAISE EXCEPTION USING ERRCODE = '23503', MESSAGE = 'insert or update on table "inspections_answer_photos" violates foreign key constraint "inspections_answer_photos_answer_id_fkey"';
    END IF;
  END IF;
  IF edited THEN
    FOR k IN SELECT r."id" AS id, r."status"::text AS s1 FROM "public"."inspections_inspection" r WHERE r."workspace_id" = OLD."workspace_id" AND r."id" = ANY (ARRAY[(SELECT p."inspection_id" FROM "public"."inspections_answer" p WHERE p."workspace_id" = OLD."workspace_id" AND p."id" = OLD."answer_id"), (SELECT p."inspection_id" FROM "public"."inspections_answer" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."answer_id")]) ORDER BY r."id" FOR SHARE LOOP
      IF (k.s1 = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
        RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('inspections:inspection: "status" is "', k.s1, '", and "change" of inspections:answer allows only ', '"draft"');
      END IF;
    END LOOP;
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."inspections:answer.photos rules"() FROM PUBLIC;
CREATE TRIGGER scalars_1_rules BEFORE UPDATE OR DELETE ON "public"."inspections_answer_photos" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."inspections_answer_photos"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."inspections:answer.photos rules"();
CREATE FUNCTION "scalars_rules"."inspections:answer.photos links"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
BEGIN
  IF NEW."photo_id" IS NOT NULL AND (TG_OP = 'INSERT' OR NEW."photo_id" IS DISTINCT FROM OLD."photo_id") AND scalars_api.reads_linked('inspections:photo')
    AND NOT EXISTS (SELECT FROM "public"."inspections_photo" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."photo_id" AND p."created_by" = scalars_api.sub())
    AND NOT EXISTS (SELECT FROM "scalars_rules"."inspections:photo linked"() x WHERE x = NEW."photo_id")
  THEN
    RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = 'new row violates row-level security policy for table "inspections_answer_photos"';
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."inspections:answer.photos links"() FROM PUBLIC;
CREATE TRIGGER scalars_4_links BEFORE INSERT OR UPDATE ON "public"."inspections_answer_photos" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."inspections_answer_photos"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."inspections:answer.photos links"();
CREATE FUNCTION "scalars_rules"."inspections:answer.photos added"() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  k record;
BEGIN
  FOR k IN SELECT r."id" AS id FROM "public"."inspections_answer" r WHERE r."workspace_id" = NEW."workspace_id" AND r."id" = NEW."answer_id" FOR SHARE LOOP
    NULL;
  END LOOP;
  FOR k IN SELECT r."id" AS id, r."status"::text AS s1 FROM "public"."inspections_inspection" r WHERE r."workspace_id" = NEW."workspace_id" AND r."id" = (SELECT p."inspection_id" FROM "public"."inspections_answer" p WHERE p."workspace_id" = NEW."workspace_id" AND p."id" = NEW."answer_id") FOR SHARE LOOP
    IF (k.s1 = ANY (ARRAY['draft']::text[])) IS NOT TRUE THEN
      RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'wrong_status', DETAIL = pg_catalog.concat('inspections:inspection: "status" is "', k.s1, '", and "change" of inspections:answer allows only ', '"draft"');
    END IF;
  END LOOP;
  RETURN NULL;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."inspections:answer.photos added"() FROM PUBLIC;
CREATE TRIGGER scalars_3_added AFTER INSERT ON "public"."inspections_answer_photos" FOR EACH ROW WHEN (pg_catalog.row_security_active('"public"."inspections_answer_photos"'::pg_catalog.regclass)) EXECUTE FUNCTION "scalars_rules"."inspections:answer.photos added"()

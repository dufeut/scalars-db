CREATE FUNCTION "scalars_rules"."pages:page since"() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $rules$
DECLARE
  holds boolean;
  held boolean;
  given boolean;
BEGIN
  holds := (NEW."on"::text = ANY (ARRAY['true']::text[])) IS TRUE;
  held := false;
  given := NEW."on_at" IS NOT NULL;
  IF TG_OP = 'UPDATE' THEN
    held := (OLD."on"::text = ANY (ARRAY['true']::text[])) IS TRUE;
    given := given AND NEW."on_at" IS DISTINCT FROM OLD."on_at";
  END IF;
  IF holds AND NOT held AND NOT given THEN
    NEW."on_at" := pg_catalog.now();
  ELSIF held AND NOT holds THEN
    NEW."on_at" := NULL;
  END IF;
  IF TG_OP = 'UPDATE' AND pg_catalog.current_setting('scalars_db.run', true) IS DISTINCT FROM 'on'
      OR TG_OP = 'UPDATE' AND pg_catalog.row_security_active(TG_RELID) THEN
    IF NEW."title" IS DISTINCT FROM OLD."title"
      OR NEW."body" IS DISTINCT FROM OLD."body"
      OR NEW."lasts"::text IS DISTINCT FROM OLD."lasts"::text
      OR NEW."place_city" IS DISTINCT FROM OLD."place_city"
      OR NEW."place_street" IS DISTINCT FROM OLD."place_street" THEN
      IF NEW."updated_at" IS NOT DISTINCT FROM OLD."updated_at" THEN
        NEW."updated_at" := pg_catalog.now();
      END IF;
      IF NEW."updated_by" IS NOT DISTINCT FROM OLD."updated_by" THEN
        NEW."updated_by" := scalars_api.signed_in();
      END IF;
    END IF;
    IF NEW."title" IS DISTINCT FROM OLD."title"
      OR NEW."body" IS DISTINCT FROM OLD."body"
      OR NEW."lasts"::text IS DISTINCT FROM OLD."lasts"::text
      OR NEW."place_city" IS DISTINCT FROM OLD."place_city"
      OR NEW."place_street" IS DISTINCT FROM OLD."place_street"
      OR NEW."on" IS DISTINCT FROM OLD."on"
      OR NEW."position" IS DISTINCT FROM OLD."position" THEN
      IF NEW."any_at" IS NOT DISTINCT FROM OLD."any_at" THEN
        NEW."any_at" := pg_catalog.now();
      END IF;
    END IF;
  END IF;
  RETURN NEW;
END $rules$;
REVOKE ALL ON FUNCTION "scalars_rules"."pages:page since"() FROM PUBLIC;
CREATE TRIGGER scalars_2_since BEFORE INSERT OR UPDATE ON "public"."pages_page" FOR EACH ROW EXECUTE FUNCTION "scalars_rules"."pages:page since"()

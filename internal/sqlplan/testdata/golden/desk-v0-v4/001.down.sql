DROP TABLE "desk_ticket_tags";
DROP TABLE "desk_tag";
DROP TABLE "desk_ticket";
CREATE OR REPLACE FUNCTION "scalars_rules"."crm:customer linked"() RETURNS SETOF uuid LANGUAGE plpgsql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $rules$
#variable_conflict use_variable
DECLARE
  here uuid;
  me text;
  mine text[];
BEGIN
  IF NOT scalars_api.reads_linked('crm:customer') THEN
    RETURN;
  END IF;
  here := scalars_api.workspace();
  me := scalars_api.sub();
  SELECT m.roles INTO mine FROM scalars_access.members m WHERE m.workspace_id = here AND m.user_id = me;
  IF scalars_api.allows(mine, 'crm:contact', 'read', true) THEN
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."crm_contact" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL;
  ELSIF scalars_api.allows(mine, 'crm:contact', 'read', false) THEN
    RETURN QUERY SELECT x."customer_id"::pg_catalog.uuid FROM "public"."crm_contact" x WHERE x."workspace_id" = here AND x."customer_id" IS NOT NULL AND x."created_by" = me;
  END IF;
END
$rules$;
DROP FUNCTION "scalars_rules"."desk:tag linked"();
DROP FUNCTION "scalars_rules"."desk:ticket links"();
DROP FUNCTION "scalars_rules"."desk:ticket.tags links"();
DROP TABLE "crm_contact";
DROP TABLE "crm_customer_sells_in";
DROP TABLE "crm_customer";
DROP FUNCTION "scalars_rules"."crm:customer linked"();
DROP FUNCTION "scalars_rules"."crm:contact links"();
DROP TABLE "ops_vault";
DROP TABLE "ref_nation";
DELETE FROM scalars_api.models;
DELETE FROM scalars_api.rights;
DROP SCHEMA "scalars_rules";

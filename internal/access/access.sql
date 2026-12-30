-- What is the same in every app with access rules: orgs, workspaces, members,
-- and the functions the rules of the models ask. scalars-db installs it, with
-- the signed-in role in place of {{user}}. It can run again on itself.
--
-- Every function names what it uses in full. Those with the owner's rights
-- (SECURITY DEFINER) fix their search_path, with pg_temp last: left out, a
-- temporary type of the caller's would come before Postgres's own.

CREATE SCHEMA IF NOT EXISTS scalars_api;    -- not in the API
CREATE SCHEMA IF NOT EXISTS scalars_access; -- in the API
REVOKE ALL ON SCHEMA scalars_api, scalars_access FROM PUBLIC;

-- Tables that only scalars-db writes ---------------------------------------

CREATE TABLE IF NOT EXISTS scalars_api.settings (
  one boolean PRIMARY KEY DEFAULT true CHECK (one),
  user_role text NOT NULL,
  issuer text NOT NULL CHECK (issuer <> ''),
  audience text NOT NULL CHECK (audience <> ''),
  source text NOT NULL DEFAULT 'local' CHECK (source = 'local'),
  version integer NOT NULL);

-- The models of the applied version, "domain:model".
CREATE TABLE IF NOT EXISTS scalars_api.models (
  model text PRIMARY KEY,
  access text NOT NULL CHECK (access IN ('workspace', 'shared', 'private')));

-- The author's roles. "owner" is not here: it may do everything.
CREATE TABLE IF NOT EXISTS scalars_api.roles (
  role text PRIMARY KEY CHECK (role <> 'owner'));

-- What a role may do. model is "domain:model", "domain:*", "*", "$members" or
-- "$workspace"; the closest line counts, and it alone. own are the actions that
-- are only for rows the person added; with linked, read is also for rows that
-- others link to which the person may read.
CREATE TABLE IF NOT EXISTS scalars_api.rights (
  role text NOT NULL REFERENCES scalars_api.roles ON DELETE CASCADE ON UPDATE CASCADE,
  model text NOT NULL,
  actions text[] NOT NULL CHECK (actions <@ '{read,add,change,delete}'::text[]),
  own text[] NOT NULL DEFAULT '{}' CHECK (own <@ actions AND own <@ '{read,change,delete}'::text[]),
  linked boolean NOT NULL DEFAULT false CHECK (NOT linked OR 'read' = ANY (own)),
  PRIMARY KEY (role, model));

-- Every change of a member. No links, so it stays when an org goes.
CREATE TABLE IF NOT EXISTS scalars_api.member_log (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  at timestamptz NOT NULL DEFAULT pg_catalog.clock_timestamp(),
  by_user text,           -- NULL when it was not done through the API
  by_login text NOT NULL, -- the login of the connection
  org_id uuid NOT NULL,
  workspace_id uuid,      -- NULL for a member of the org
  user_id text NOT NULL,
  action text NOT NULL CHECK (action IN ('added', 'changed', 'removed')),
  before text[],
  after text[]);
CREATE INDEX IF NOT EXISTS member_log_org_id_idx ON scalars_api.member_log (org_id, at);

-- Ids ----------------------------------------------------------------------

-- A UUIDv7, which Postgres has itself from 18 on: 48 bits of milliseconds,
-- then a random UUID with its version changed from 4 to 7.
CREATE OR REPLACE FUNCTION scalars_api.new_id() RETURNS uuid
LANGUAGE sql VOLATILE PARALLEL SAFE SET search_path = pg_catalog, pg_temp AS $$
  SELECT pg_catalog.encode(pg_catalog.set_bit(pg_catalog.set_bit(
    pg_catalog.overlay(pg_catalog.uuid_send(pg_catalog.gen_random_uuid()),
      pg_catalog.substring(pg_catalog.int8send((pg_catalog.date_part('epoch', pg_catalog.clock_timestamp()) * 1000)::bigint), 3), 1, 6),
    52, 1), 53, 1), 'hex')::uuid
$$;

-- Orgs, workspaces and members ----------------------------------------------

CREATE TABLE IF NOT EXISTS scalars_access.orgs (
  id uuid PRIMARY KEY DEFAULT scalars_api.new_id(),
  name text NOT NULL CHECK (pg_catalog.length(name) <= 200 AND name ~ '\S'));

CREATE TABLE IF NOT EXISTS scalars_access.org_members (
  org_id uuid NOT NULL REFERENCES scalars_access.orgs ON DELETE CASCADE,
  user_id text NOT NULL CHECK (pg_catalog.length(user_id) BETWEEN 1 AND 255),
  role text NOT NULL CHECK (role IN ('owner', 'admin', 'member')),
  PRIMARY KEY (org_id, user_id));
CREATE INDEX IF NOT EXISTS org_members_user_id_idx ON scalars_access.org_members (user_id);

CREATE TABLE IF NOT EXISTS scalars_access.workspaces (
  id uuid PRIMARY KEY DEFAULT scalars_api.new_id(),
  org_id uuid NOT NULL REFERENCES scalars_access.orgs ON DELETE CASCADE,
  name text NOT NULL CHECK (pg_catalog.length(name) <= 200 AND name ~ '\S'),
  UNIQUE (id, org_id));
CREATE INDEX IF NOT EXISTS workspaces_org_id_idx ON scalars_access.workspaces (org_id);

-- The two links make a member of a workspace a member of its org.
CREATE TABLE IF NOT EXISTS scalars_access.members (
  workspace_id uuid NOT NULL,
  user_id text NOT NULL,
  org_id uuid NOT NULL,
  roles text[] NOT NULL DEFAULT '{}',
  PRIMARY KEY (workspace_id, user_id),
  FOREIGN KEY (workspace_id, org_id) REFERENCES scalars_access.workspaces (id, org_id) ON DELETE CASCADE,
  FOREIGN KEY (org_id, user_id) REFERENCES scalars_access.org_members (org_id, user_id) ON DELETE CASCADE);
CREATE INDEX IF NOT EXISTS members_org_id_user_id_idx ON scalars_access.members (org_id, user_id);
CREATE INDEX IF NOT EXISTS members_user_id_idx ON scalars_access.members (user_id);

-- Who is asking --------------------------------------------------------------

-- The user of this request, or NULL. The API engine has checked the token's
-- signature; issuer, audience and end are looked at here, as PostgREST checks no
-- issuer and accepts a token without an audience or an end. A minute more is for
-- clocks that differ.
CREATE OR REPLACE FUNCTION scalars_api.signed_in() RETURNS text
LANGUAGE plpgsql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  raw text := pg_catalog.current_setting('request.jwt.claims', true);
  claims jsonb;
BEGIN
  IF raw IS NULL OR NOT raw IS JSON OBJECT THEN
    RETURN NULL;
  END IF;
  claims := raw::jsonb;
  IF pg_catalog.jsonb_typeof(claims -> 'sub') = 'string'
    AND pg_catalog.length(claims ->> 'sub') BETWEEN 1 AND 255
    AND pg_catalog.jsonb_typeof(claims -> 'aud') IN ('string', 'array')
    AND (CASE WHEN pg_catalog.jsonb_typeof(claims -> 'exp') = 'number'
      THEN (claims ->> 'exp')::numeric > pg_catalog.date_part('epoch', pg_catalog.now())::numeric - 60 ELSE false END)
    AND EXISTS (SELECT FROM scalars_api.settings s
      WHERE claims -> 'iss' = pg_catalog.to_jsonb(s.issuer) AND claims -> 'aud' ? s.audience)
  THEN
    RETURN claims ->> 'sub';
  END IF;
  RETURN NULL;
END $$;

CREATE OR REPLACE FUNCTION scalars_api.sub() RETURNS text
LANGUAGE plpgsql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  me text := scalars_api.signed_in();
BEGIN
  IF me IS NULL THEN
    RAISE EXCEPTION USING ERRCODE = 'PT401', MESSAGE = 'sign_in';
  END IF;
  RETURN me;
END $$;

-- The workspace in the header, once the user is known to be in it: the header
-- alone is a wish.
CREATE OR REPLACE FUNCTION scalars_api.workspace() RETURNS uuid
LANGUAGE plpgsql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  me text := scalars_api.sub();
  raw text := pg_catalog.current_setting('request.headers', true);
  wish text;
BEGIN
  IF raw IS JSON OBJECT THEN
    wish := raw::jsonb ->> 'x-workspace-id';
  END IF;
  IF wish IS NULL OR wish !~* '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$' THEN
    RAISE EXCEPTION USING ERRCODE = 'PT400', MESSAGE = 'choose_workspace';
  END IF;
  IF NOT EXISTS (SELECT FROM scalars_access.members m WHERE m.workspace_id = wish::uuid AND m.user_id = me) THEN
    RAISE EXCEPTION USING ERRCODE = 'PT403', MESSAGE = 'not_allowed_in_workspace';
  END IF;
  RETURN wish::uuid;
END $$;

-- What they may do -----------------------------------------------------------

-- What a role may do with a model, or with everybody's rows of it: the closest
-- line, NULL without one. linked is among them for who reads by that, or everything.
CREATE OR REPLACE FUNCTION scalars_api.actions_of(role text, model text, all_rows boolean) RETURNS text[]
LANGUAGE sql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT CASE WHEN all_rows THEN ARRAY(SELECT a FROM pg_catalog.unnest(r.actions) a WHERE a <> ALL (r.own)) ELSE r.actions END
    || CASE WHEN r.linked OR 'read' = ANY (r.actions) AND 'read' <> ALL (r.own) THEN '{linked}'::text[] ELSE '{}'::text[] END
  FROM scalars_api.rights r
  WHERE r.role = actions_of.role AND (r.model = actions_of.model
    OR pg_catalog.left(actions_of.model, 1) <> '$' AND r.model IN (pg_catalog.split_part(actions_of.model, ':', 1) || ':*', '*'))
  ORDER BY r.model <> actions_of.model, r.model = '*' LIMIT 1
$$;

CREATE OR REPLACE FUNCTION scalars_api.allows(roles text[], model text, action text, all_rows boolean) RETURNS boolean
LANGUAGE sql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT 'owner' = ANY (roles) OR EXISTS (SELECT FROM pg_catalog.unnest(roles) r WHERE action = ANY (scalars_api.actions_of(r, model, all_rows)))
$$;

-- The workspace of the request, if the user may do this there. Rules compare
-- a row's workspace with it.
CREATE OR REPLACE FUNCTION scalars_api.can(model text, action text) RETURNS uuid
LANGUAGE plpgsql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  here uuid := scalars_api.workspace();
  mine text[];
BEGIN
  SELECT m.roles INTO mine FROM scalars_access.members m WHERE m.workspace_id = here AND m.user_id = scalars_api.sub();
  IF scalars_api.allows(mine, model, action, false) IS NOT TRUE THEN
    RAISE EXCEPTION USING ERRCODE = 'PT403', MESSAGE = 'not_allowed';
  END IF;
  RETURN here;
END $$;

-- Whether can() is for every row of the workspace, and not only for those the
-- user added.
CREATE OR REPLACE FUNCTION scalars_api.all_rows(model text, action text) RETURNS boolean
LANGUAGE sql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT EXISTS (SELECT FROM scalars_access.members m WHERE m.workspace_id = (SELECT scalars_api.workspace())
    AND m.user_id = (SELECT scalars_api.sub()) AND scalars_api.allows(m.roles, all_rows.model, all_rows.action, true))
$$;

-- Whether the user reads, beside their own rows, those that others link to, and
-- not every row.
CREATE OR REPLACE FUNCTION scalars_api.reads_linked(model text) RETURNS boolean
LANGUAGE sql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT EXISTS (SELECT FROM scalars_access.members m WHERE m.workspace_id = (SELECT scalars_api.workspace()) AND m.user_id = (SELECT scalars_api.sub())
    AND scalars_api.allows(m.roles, reads_linked.model, 'linked', false) AND NOT scalars_api.allows(m.roles, reads_linked.model, 'read', true))
$$;

-- For the four tables, which are asked before a workspace is chosen: they look
-- at the row, never at the header.

CREATE OR REPLACE FUNCTION scalars_api.my_orgs() RETURNS uuid[]
LANGUAGE sql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT COALESCE(pg_catalog.array_agg(m.org_id), '{}') FROM scalars_access.org_members m WHERE m.user_id = (SELECT scalars_api.sub())
$$;

CREATE OR REPLACE FUNCTION scalars_api.my_managed_orgs() RETURNS uuid[]
LANGUAGE sql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT COALESCE(pg_catalog.array_agg(m.org_id), '{}') FROM scalars_access.org_members m
  WHERE m.user_id = (SELECT scalars_api.sub()) AND m.role IN ('owner', 'admin')
$$;

CREATE OR REPLACE FUNCTION scalars_api.my_workspaces() RETURNS uuid[]
LANGUAGE sql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT COALESCE(pg_catalog.array_agg(m.workspace_id), '{}') FROM scalars_access.members m WHERE m.user_id = (SELECT scalars_api.sub())
$$;

-- Those of them where the user may do this.
CREATE OR REPLACE FUNCTION scalars_api.my_workspaces(model text, action text) RETURNS uuid[]
LANGUAGE sql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT COALESCE(pg_catalog.array_agg(m.workspace_id), '{}') FROM scalars_access.members m
  WHERE m.user_id = (SELECT scalars_api.sub()) AND scalars_api.allows(m.roles, my_workspaces.model, my_workspaces.action, false)
$$;

-- Whether the user may give these roles in this workspace, or touch the row of
-- somebody who has them: only roles whose every right they have, for as many
-- rows. Compared at
-- every model and at every line there is, so a role that reaches models to come
-- is more than one that reaches all there are now.
CREATE OR REPLACE FUNCTION scalars_api.may_give(workspace uuid, given text[]) RETURNS boolean
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT EXISTS (SELECT FROM scalars_access.members m
    WHERE m.workspace_id = may_give.workspace AND m.user_id = scalars_api.sub()
      AND ('owner' = ANY (m.roles) OR NOT 'owner' = ANY (given) AND NOT EXISTS (
        SELECT FROM (SELECT o.model FROM scalars_api.models o UNION SELECT r.model FROM scalars_api.rights r) p,
          pg_catalog.unnest('{read,linked,add,change,delete}'::text[]) a,
          pg_catalog.unnest('{false,true}'::boolean[]) w
        WHERE scalars_api.allows(given, p.model, a, w) AND NOT scalars_api.allows(m.roles, p.model, a, w))))
$$;

-- Guards ---------------------------------------------------------------------

-- Row rules can't compare a row with what it was, so triggers do. They only
-- act for somebody whom row rules bind: not for the owner's login, nor when a
-- link or a function of ours works with the owner's rights.

CREATE OR REPLACE FUNCTION scalars_api.guard_org_member() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  me text := scalars_api.sub();
  mine text;
BEGIN
  IF TG_OP = 'DELETE' AND OLD.user_id = me THEN
    RETURN OLD; -- anybody may leave
  END IF;
  SELECT m.role INTO mine FROM scalars_access.org_members m
  WHERE m.user_id = me AND m.org_id = CASE WHEN TG_OP = 'INSERT' THEN NEW.org_id ELSE OLD.org_id END;
  IF mine = 'owner'
    OR mine = 'admin' AND (TG_OP = 'INSERT' OR OLD.role <> 'owner') AND (TG_OP = 'DELETE' OR NEW.role <> 'owner')
  THEN
    RETURN CASE WHEN TG_OP = 'DELETE' THEN OLD ELSE NEW END;
  END IF;
  RAISE EXCEPTION USING ERRCODE = 'PT403', MESSAGE = 'not_allowed';
END $$;

CREATE OR REPLACE FUNCTION scalars_api.guard_member() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  me text := scalars_api.sub();
  here uuid := CASE WHEN TG_OP = 'INSERT' THEN NEW.workspace_id ELSE OLD.workspace_id END;
BEGIN
  IF TG_OP = 'DELETE' AND OLD.user_id = me THEN
    RETURN OLD;
  END IF;
  IF NOT EXISTS (SELECT FROM scalars_access.workspaces w WHERE w.id = here AND w.org_id = ANY (scalars_api.my_managed_orgs())) THEN
    IF here <> ALL (scalars_api.my_workspaces('$members', CASE TG_OP WHEN 'INSERT' THEN 'add' WHEN 'UPDATE' THEN 'change' ELSE 'delete' END))
      OR TG_OP <> 'INSERT' AND (OLD.user_id = me OR NOT scalars_api.may_give(here, OLD.roles))
      OR TG_OP <> 'DELETE' AND NOT scalars_api.may_give(here, NEW.roles)
    THEN
      RAISE EXCEPTION USING ERRCODE = 'PT403', MESSAGE = 'not_allowed';
    END IF;
  END IF;
  RETURN CASE WHEN TG_OP = 'DELETE' THEN OLD ELSE NEW END;
END $$;

-- For everybody, the owner's login too: the org is that of the workspace, and
-- roles are ones there are, each once.
CREATE OR REPLACE FUNCTION scalars_api.fill_member() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  SELECT w.org_id INTO NEW.org_id FROM scalars_access.workspaces w WHERE w.id = NEW.workspace_id;
  IF EXISTS (SELECT FROM pg_catalog.unnest(NEW.roles) r GROUP BY r
    HAVING count(*) > 1 OR r IS NULL OR r <> 'owner' AND NOT EXISTS (SELECT FROM scalars_api.roles k WHERE k.role = r))
  THEN
    RAISE EXCEPTION USING ERRCODE = 'PT400', MESSAGE = 'unknown_role';
  END IF;
  RETURN NEW;
END $$;

-- An org always has an owner. Writing to the org first makes two who leave at
-- once wait for each other; only locking it would not be enough for one that
-- runs with an older snapshot.
CREATE OR REPLACE FUNCTION scalars_api.keep_org_owner() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  UPDATE scalars_access.orgs SET name = name WHERE id = OLD.org_id;
  IF FOUND AND NOT EXISTS (SELECT FROM scalars_access.org_members m WHERE m.org_id = OLD.org_id AND m.role = 'owner') THEN
    RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'org_needs_owner';
  END IF;
  RETURN NULL; -- not found: the org itself is being deleted
END $$;

CREATE OR REPLACE FUNCTION scalars_api.log_member() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  o jsonb := CASE WHEN TG_OP <> 'INSERT' THEN pg_catalog.to_jsonb(OLD) END;
  n jsonb := CASE WHEN TG_OP <> 'DELETE' THEN pg_catalog.to_jsonb(NEW) END;
  had text[];
  has text[];
  same boolean;
BEGIN
  IF TG_TABLE_NAME = 'org_members' THEN -- one role, in a column of its own
    had := CASE WHEN TG_OP <> 'INSERT' THEN ARRAY[o ->> 'role'] END;
    has := CASE WHEN TG_OP <> 'DELETE' THEN ARRAY[n ->> 'role'] END;
  ELSE
    had := CASE WHEN TG_OP <> 'INSERT' THEN ARRAY(SELECT pg_catalog.jsonb_array_elements_text(o -> 'roles')) END;
    has := CASE WHEN TG_OP <> 'DELETE' THEN ARRAY(SELECT pg_catalog.jsonb_array_elements_text(n -> 'roles')) END;
  END IF;
  same := TG_OP = 'UPDATE' AND o ->> 'user_id' = n ->> 'user_id' AND o ->> 'org_id' = n ->> 'org_id'
    AND (o ->> 'workspace_id') IS NOT DISTINCT FROM (n ->> 'workspace_id');
  IF same AND had = has THEN
    RETURN NULL;
  END IF;
  IF o IS NOT NULL THEN
    INSERT INTO scalars_api.member_log (by_user, by_login, org_id, workspace_id, user_id, action, before, after)
    VALUES (scalars_api.signed_in(), SESSION_USER, (o ->> 'org_id')::uuid, (o ->> 'workspace_id')::uuid, o ->> 'user_id',
      CASE WHEN same THEN 'changed' ELSE 'removed' END, had, CASE WHEN same THEN has END);
  END IF;
  IF n IS NOT NULL AND NOT same THEN
    INSERT INTO scalars_api.member_log (by_user, by_login, org_id, workspace_id, user_id, action, after)
    VALUES (scalars_api.signed_in(), SESSION_USER, (n ->> 'org_id')::uuid, (n ->> 'workspace_id')::uuid, n ->> 'user_id', 'added', has);
  END IF;
  RETURN NULL;
END $$;

-- Triggers of one table run in the order of their names: guard before fill.
CREATE OR REPLACE TRIGGER scalars_1_guard BEFORE INSERT OR UPDATE OR DELETE ON scalars_access.org_members FOR EACH ROW
  WHEN (pg_catalog.row_security_active('scalars_access.org_members'::regclass)) EXECUTE FUNCTION scalars_api.guard_org_member();
CREATE OR REPLACE TRIGGER scalars_1_guard BEFORE INSERT OR UPDATE OR DELETE ON scalars_access.members FOR EACH ROW
  WHEN (pg_catalog.row_security_active('scalars_access.members'::regclass)) EXECUTE FUNCTION scalars_api.guard_member();
CREATE OR REPLACE TRIGGER scalars_2_fill BEFORE INSERT OR UPDATE ON scalars_access.members FOR EACH ROW EXECUTE FUNCTION scalars_api.fill_member();
CREATE OR REPLACE TRIGGER scalars_3_owner AFTER UPDATE OR DELETE ON scalars_access.org_members FOR EACH ROW
  WHEN (OLD.role = 'owner') EXECUTE FUNCTION scalars_api.keep_org_owner();
CREATE OR REPLACE TRIGGER scalars_4_log AFTER INSERT OR UPDATE OR DELETE ON scalars_access.org_members FOR EACH ROW EXECUTE FUNCTION scalars_api.log_member();
CREATE OR REPLACE TRIGGER scalars_4_log AFTER INSERT OR UPDATE OR DELETE ON scalars_access.members FOR EACH ROW EXECUTE FUNCTION scalars_api.log_member();

-- Functions in the API -------------------------------------------------------

-- An org, its first workspace, and the caller as the owner of both.
CREATE OR REPLACE FUNCTION scalars_access.create_org(name text) RETURNS TABLE (org_id uuid, workspace_id uuid)
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
#variable_conflict use_column
DECLARE
  me text := scalars_api.sub();
BEGIN
  INSERT INTO scalars_access.orgs (name) VALUES (create_org.name) RETURNING id INTO create_org.org_id;
  INSERT INTO scalars_access.org_members (org_id, user_id, role) VALUES (create_org.org_id, me, 'owner');
  INSERT INTO scalars_access.workspaces (org_id, name) VALUES (create_org.org_id, create_org.name) RETURNING id INTO create_org.workspace_id;
  INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES (create_org.workspace_id, me, '{owner}');
  RETURN NEXT;
END $$;

CREATE OR REPLACE FUNCTION scalars_access.create_workspace(org uuid, name text) RETURNS uuid
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
#variable_conflict use_column
DECLARE
  me text := scalars_api.sub();
  made uuid;
BEGIN
  IF (create_workspace.org = ANY (scalars_api.my_managed_orgs())) IS NOT TRUE THEN
    RAISE EXCEPTION USING ERRCODE = 'PT403', MESSAGE = 'not_allowed';
  END IF;
  INSERT INTO scalars_access.workspaces (org_id, name) VALUES (create_workspace.org, create_workspace.name) RETURNING id INTO made;
  INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES (made, me, '{owner}');
  RETURN made;
END $$;

-- Row rules ------------------------------------------------------------------

-- As for the models: one restrictive wall that no other rule can open, and one
-- rule for each action. Nobody reaches the tables of scalars_api.

ALTER TABLE scalars_api.settings ENABLE ROW LEVEL SECURITY;
ALTER TABLE scalars_api.models ENABLE ROW LEVEL SECURITY;
ALTER TABLE scalars_api.roles ENABLE ROW LEVEL SECURITY;
ALTER TABLE scalars_api.rights ENABLE ROW LEVEL SECURITY;
ALTER TABLE scalars_api.member_log ENABLE ROW LEVEL SECURITY;
ALTER TABLE scalars_access.orgs ENABLE ROW LEVEL SECURITY;
ALTER TABLE scalars_access.org_members ENABLE ROW LEVEL SECURITY;
ALTER TABLE scalars_access.workspaces ENABLE ROW LEVEL SECURITY;
ALTER TABLE scalars_access.members ENABLE ROW LEVEL SECURITY;

DO $$ -- in one transaction with what follows
DECLARE
  p record;
BEGIN
  FOR p IN SELECT policyname, tablename FROM pg_catalog.pg_policies WHERE schemaname = 'scalars_access' AND pg_catalog.starts_with(policyname, 'scalars_') LOOP
    EXECUTE pg_catalog.format('DROP POLICY %I ON scalars_access.%I', p.policyname, p.tablename);
  END LOOP;
END $$;

CREATE POLICY scalars_wall ON scalars_access.orgs AS RESTRICTIVE FOR ALL TO PUBLIC
  USING (id = ANY ((SELECT scalars_api.my_orgs())::uuid[])) WITH CHECK (id = ANY ((SELECT scalars_api.my_orgs())::uuid[]));
CREATE POLICY scalars_read ON scalars_access.orgs FOR SELECT TO {{user}}
  USING (id = ANY ((SELECT scalars_api.my_orgs())::uuid[]));
CREATE POLICY scalars_change ON scalars_access.orgs FOR UPDATE TO {{user}}
  USING (id = ANY ((SELECT scalars_api.my_managed_orgs())::uuid[]));

CREATE POLICY scalars_wall ON scalars_access.org_members AS RESTRICTIVE FOR ALL TO PUBLIC
  USING (org_id = ANY ((SELECT scalars_api.my_orgs())::uuid[])) WITH CHECK (org_id = ANY ((SELECT scalars_api.my_orgs())::uuid[]));
CREATE POLICY scalars_read ON scalars_access.org_members FOR SELECT TO {{user}}
  USING (org_id = ANY ((SELECT scalars_api.my_orgs())::uuid[]));
CREATE POLICY scalars_add ON scalars_access.org_members FOR INSERT TO {{user}}
  WITH CHECK (org_id = ANY ((SELECT scalars_api.my_managed_orgs())::uuid[]));
CREATE POLICY scalars_change ON scalars_access.org_members FOR UPDATE TO {{user}}
  USING (org_id = ANY ((SELECT scalars_api.my_managed_orgs())::uuid[]));
CREATE POLICY scalars_delete ON scalars_access.org_members FOR DELETE TO {{user}}
  USING (org_id = ANY ((SELECT scalars_api.my_managed_orgs())::uuid[]) OR user_id = (SELECT scalars_api.sub()));

CREATE POLICY scalars_wall ON scalars_access.workspaces AS RESTRICTIVE FOR ALL TO PUBLIC
  USING (id = ANY ((SELECT scalars_api.my_workspaces())::uuid[]) OR org_id = ANY ((SELECT scalars_api.my_managed_orgs())::uuid[]))
  WITH CHECK (id = ANY ((SELECT scalars_api.my_workspaces())::uuid[]) OR org_id = ANY ((SELECT scalars_api.my_managed_orgs())::uuid[]));
CREATE POLICY scalars_read ON scalars_access.workspaces FOR SELECT TO {{user}}
  USING (id = ANY ((SELECT scalars_api.my_workspaces())::uuid[]) OR org_id = ANY ((SELECT scalars_api.my_managed_orgs())::uuid[]));
CREATE POLICY scalars_change ON scalars_access.workspaces FOR UPDATE TO {{user}}
  USING (id = ANY ((SELECT scalars_api.my_workspaces('$workspace', 'change'))::uuid[]) OR org_id = ANY ((SELECT scalars_api.my_managed_orgs())::uuid[]));

CREATE POLICY scalars_wall ON scalars_access.members AS RESTRICTIVE FOR ALL TO PUBLIC
  USING (workspace_id = ANY ((SELECT scalars_api.my_workspaces())::uuid[]) OR org_id = ANY ((SELECT scalars_api.my_managed_orgs())::uuid[]))
  WITH CHECK (workspace_id = ANY ((SELECT scalars_api.my_workspaces())::uuid[]) OR org_id = ANY ((SELECT scalars_api.my_managed_orgs())::uuid[]));
CREATE POLICY scalars_read ON scalars_access.members FOR SELECT TO {{user}}
  USING (workspace_id = ANY ((SELECT scalars_api.my_workspaces())::uuid[]) OR org_id = ANY ((SELECT scalars_api.my_managed_orgs())::uuid[]));
CREATE POLICY scalars_add ON scalars_access.members FOR INSERT TO {{user}}
  WITH CHECK (workspace_id = ANY ((SELECT scalars_api.my_workspaces('$members', 'add'))::uuid[]) OR org_id = ANY ((SELECT scalars_api.my_managed_orgs())::uuid[]));
CREATE POLICY scalars_change ON scalars_access.members FOR UPDATE TO {{user}}
  USING (workspace_id = ANY ((SELECT scalars_api.my_workspaces('$members', 'change'))::uuid[]) OR org_id = ANY ((SELECT scalars_api.my_managed_orgs())::uuid[]));
CREATE POLICY scalars_delete ON scalars_access.members FOR DELETE TO {{user}}
  USING (workspace_id = ANY ((SELECT scalars_api.my_workspaces('$members', 'delete'))::uuid[]) OR org_id = ANY ((SELECT scalars_api.my_managed_orgs())::uuid[])
    OR user_id = (SELECT scalars_api.sub()));

-- Rights ---------------------------------------------------------------------

REVOKE ALL ON ALL TABLES IN SCHEMA scalars_api, scalars_access FROM PUBLIC, {{user}};
REVOKE ALL ON ALL FUNCTIONS IN SCHEMA scalars_api, scalars_access FROM PUBLIC, {{user}};
GRANT USAGE ON SCHEMA scalars_api, scalars_access TO {{user}};
GRANT EXECUTE ON FUNCTION scalars_api.new_id(), scalars_api.signed_in(), scalars_api.sub(), scalars_api.workspace(),
  scalars_api.can(text, text), scalars_api.all_rows(text, text), scalars_api.reads_linked(text),
  scalars_api.my_orgs(), scalars_api.my_managed_orgs(), scalars_api.my_workspaces(), scalars_api.my_workspaces(text, text),
  scalars_access.create_org(text), scalars_access.create_workspace(uuid, text) TO {{user}};
GRANT SELECT ON scalars_access.orgs, scalars_access.org_members, scalars_access.workspaces, scalars_access.members TO {{user}};
GRANT UPDATE (name) ON scalars_access.orgs, scalars_access.workspaces TO {{user}};
GRANT INSERT (org_id, user_id, role), UPDATE (role), DELETE ON scalars_access.org_members TO {{user}};
GRANT INSERT (workspace_id, user_id, roles), UPDATE (roles), DELETE ON scalars_access.members TO {{user}};

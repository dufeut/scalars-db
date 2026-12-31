package attack

import (
	"context"
	"fmt"
	"strings"

	"github.com/dufeut/scalars-db/internal/drift"
	"github.com/dufeut/scalars-db/internal/physical"
	"github.com/jackc/pgx/v5"
)

// Open is one thing outside the models through which the signed-in role
// could get past the rules.
type Open struct{ Kind, Name, What string }

// inventorySQL gets the signed-in role and the tables of the models, as
// schema and name. scalars_api and scalars_access are tried, not listed, and
// scalars_rules, where this role only runs what its rules ask, is compared as a whole by drift:
// of these three only the owner counts here. asks are the views that Postgres
// reads with the rights of the person who asks: those open nothing that wasn't
// open, when they are plain. What a rule on one does has its owner's rights, and
// a trigger's function may have, with nobody needing a right to run it. A view
// names what it reads by its id, and then Postgres asks for no right on the
// schema: once this role reaches such a view (way), what it has a right to counts
// wherever it is.
const inventorySQL = `
WITH u AS (SELECT oid, rolname FROM pg_catalog.pg_roles WHERE rolname = $1),
ours AS (SELECT c.oid, c.relrowsecurity, o.wall FROM (SELECT * FROM unnest($2::text[], $3::text[], $4::boolean[])
    UNION ALL SELECT 'scalars_access', pg_catalog.unnest('{orgs,org_members,workspaces,members}'::text[]), true) o(s, t, wall)
  JOIN pg_catalog.pg_namespace n ON n.nspname = o.s JOIN pg_catalog.pg_class c ON c.relnamespace = n.oid AND c.relname = o.t),
outside AS (SELECT n.oid FROM pg_catalog.pg_namespace n WHERE n.nspname NOT IN ('pg_catalog', 'information_schema', 'scalars_api', 'scalars_access', 'scalars_rules') AND n.nspname !~ '^pg_(toast|temp)'),
asks AS (SELECT c.oid, NOT EXISTS (SELECT FROM pg_catalog.pg_trigger g WHERE g.tgrelid = c.oid) AND NOT EXISTS (SELECT FROM pg_catalog.pg_rewrite r WHERE r.ev_class = c.oid AND r.ev_type <> '1') AS plain
  FROM pg_catalog.pg_class c, pg_catalog.pg_options_to_table(c.reloptions) p WHERE c.relkind = 'v' AND p.option_name = 'security_invoker' AND p.option_value::boolean),
way AS (SELECT EXISTS (SELECT FROM u, asks JOIN pg_catalog.pg_class c USING (oid) WHERE asks.plain AND pg_catalog.has_schema_privilege(u.oid, c.relnamespace, 'USAGE')
  AND (pg_catalog.has_table_privilege(u.oid, c.oid, 'SELECT, INSERT, UPDATE, DELETE') OR pg_catalog.has_any_column_privilege(u.oid, c.oid, 'SELECT, INSERT, UPDATE'))) AS inside)
SELECT 'role', rolname, 'is a superuser, has BYPASSRLS, or is a member of a role that is or has' FROM u
  WHERE EXISTS (SELECT FROM pg_catalog.pg_roles r WHERE (r.rolsuper OR r.rolbypassrls) AND pg_catalog.pg_has_role(u.oid, r.oid, 'MEMBER'))
UNION ALL SELECT 'relation', c.oid::regclass::text, 'belongs to the signed-in role' FROM u, pg_catalog.pg_class c JOIN outside o ON o.oid = c.relnamespace
  WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S') AND c.relowner = u.oid
UNION ALL SELECT 'right', n.nspname, 'belongs to the signed-in role, itself or through another, which could drop what is in it' FROM u, pg_catalog.pg_namespace n
  WHERE n.nspname IN ('scalars_api', 'scalars_access', 'scalars_rules') AND pg_catalog.pg_has_role(u.oid, n.nspowner, 'MEMBER')
UNION ALL SELECT 'row_rules', c.oid::regclass::text, 'has no row rules switched on' FROM ours c WHERE NOT c.relrowsecurity
UNION ALL SELECT 'wall', c.oid::regclass::text, 'has no wall: a restrictive rule, for everything and everybody' FROM ours c WHERE c.wall
  AND NOT EXISTS (SELECT FROM pg_catalog.pg_policy p WHERE p.polrelid = c.oid AND NOT p.polpermissive AND p.polcmd = '*' AND p.polroles = '{0}')
UNION ALL SELECT 'relation', c.oid::regclass::text, 'is not a table of the models, and the signed-in role reaches it' || CASE
    WHEN c.relkind = 'v' AND NOT c.oid = ANY (SELECT oid FROM asks) THEN '; with (security_invoker = true) it would keep to the rules'
    WHEN c.relkind = 'v' THEN '; it has a rule or trigger, which may work with the rights of somebody else' ELSE '' END
  FROM u, pg_catalog.pg_class c JOIN outside o ON o.oid = c.relnamespace
  WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND c.oid NOT IN (SELECT oid FROM ours UNION ALL SELECT oid FROM asks WHERE plain) AND c.relowner <> u.oid AND (pg_catalog.has_schema_privilege(u.oid, c.relnamespace, 'USAGE') OR (SELECT way.inside FROM way))
    AND (pg_catalog.has_table_privilege(u.oid, c.oid, 'SELECT, INSERT, UPDATE, DELETE, TRUNCATE') OR pg_catalog.has_any_column_privilege(u.oid, c.oid, 'SELECT, INSERT, UPDATE'))
UNION ALL SELECT 'relation', c.oid::regclass::text, 'is a sequence that the signed-in role reaches' FROM u, pg_catalog.pg_class c JOIN outside o ON o.oid = c.relnamespace
  WHERE c.relkind = 'S' AND c.relowner <> u.oid AND (pg_catalog.has_schema_privilege(u.oid, c.relnamespace, 'USAGE') OR (SELECT way.inside FROM way))
    AND CASE WHEN c.relkind = 'S' THEN pg_catalog.has_sequence_privilege(u.oid, c.oid, 'USAGE, SELECT, UPDATE') END
UNION ALL SELECT 'function', p.oid::regprocedure::text, 'runs with the rights of its owner, and the signed-in role may run it' FROM u, pg_catalog.pg_proc p JOIN outside o ON o.oid = p.pronamespace
  WHERE p.prosecdef AND (pg_catalog.has_schema_privilege(u.oid, p.pronamespace, 'USAGE') OR (SELECT way.inside FROM way)) AND pg_catalog.has_function_privilege(u.oid, p.oid, 'EXECUTE')
ORDER BY 1, 2, 3`

// Inventory lists what is open outside the rules of the models' tables, for
// the signed-in role and for the one api-roles makes for who isn't signed in.
func Inventory(ctx context.Context, tx pgx.Tx, s *physical.Schema, user string) ([]Open, error) {
	out, err := inventory(ctx, tx, s, user)
	if err != nil {
		return nil, err
	}
	have := map[[2]string]bool{}
	for _, o := range out {
		have[[2]string{o.Kind, o.Name}] = true
	}
	anon, err := inventory(ctx, tx, s, user+"_anon")
	if err != nil {
		return nil, err
	}
	for _, o := range anon {
		if !have[[2]string{o.Kind, o.Name}] {
			o.What = strings.ReplaceAll(o.What, "the signed-in role", "whoever isn't signed in")
			out = append(out, o)
		}
	}
	return out, nil
}

func inventory(ctx context.Context, tx pgx.Tx, s *physical.Schema, user string) ([]Open, error) {
	schemas, names, walls := []string{}, []string{}, []bool{}
	for _, t := range s.Tables {
		schema := t.Schema
		if schema == "" {
			schema = "public"
		}
		schemas, names = append(schemas, schema), append(names, t.Name)
		walls = append(walls, inWorkspace(t))
	}
	rows, err := tx.Query(ctx, inventorySQL, user, schemas, names, walls)
	if err != nil {
		return nil, fmt.Errorf("attack: look for what is open: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Open])
}

func (a *attack) inventory() error {
	open, err := Inventory(a.ctx, a.tx, a.Schema, a.Settings.UserRole)
	seen := map[[2]string]bool{}
	for _, o := range open {
		seen[[2]string{o.Kind, o.Name}] = true
		a.find("the signed-in role", o.Kind, o.Name, "%s", o.What)
	}
	if err != nil {
		return err
	}
	// Every request runs as the issuer-named role (PostgREST sets it from the
	// token's iss), which is granted the signed-in role. A BYPASSRLS or a stray
	// grant on it -- perhaps from another app that shares the issuer here -- gets
	// past the rules while the signed-in role looks clean, so look at it too.
	// What it reaches only by being the signed-in role is already reported above.
	if iss := a.Settings.Issuer; iss != "" && iss != a.Settings.UserRole {
		var there bool
		if err := a.tx.QueryRow(a.ctx, `SELECT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = $1)`, iss).Scan(&there); err != nil {
			return fmt.Errorf("attack: look for the issuer role: %w", err)
		}
		if there {
			issOpen, err := inventory(a.ctx, a.tx, a.Schema, iss)
			if err != nil {
				return err
			}
			for _, o := range issOpen {
				if seen[[2]string{o.Kind, o.Name}] {
					continue
				}
				a.find("the issuer role", o.Kind, o.Name, "%s", strings.ReplaceAll(o.What, "the signed-in role", "the issuer role"))
			}
		}
	}
	// What was changed by hand may be open in a way that no try thinks of.
	diffs, err := drift.Compare(a.ctx, a.tx, a.Schema, a.Settings.UserRole)
	if err != nil {
		return fmt.Errorf("attack: compare with the models: %w", err)
	}
	more, err := drift.Platform(a.ctx, a.tx, a.Settings)
	if err != nil {
		return fmt.Errorf("attack: compare orgs and members: %w", err)
	}
	for _, d := range append(diffs, more...) {
		if d.State == drift.Missing && d.Kind == drift.Right {
			continue // opens nothing; the tries find what should work
		}
		table := d.Table
		if table == "" {
			table = d.Name
		}
		have, _, _ := strings.Cut(d.Have, "\n")
		a.find("anybody", d.Kind, table, "%s: %s %s", d.State, d.Name, have)
	}
	return nil
}

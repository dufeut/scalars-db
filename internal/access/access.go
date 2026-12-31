// Package access is the part of access rules that is the same in every app:
// orgs, workspaces, members, and the functions the rules of the models ask.
package access

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/jackc/pgx/v5"
)

//go:embed access.sql
var accessSQL string

// Version is that of access.sql. A change of the file needs a higher one, or
// databases that have it already never get the change.
const Version = 4

// Settings is what a database knows about who may come in: the signed-in role,
// whose tokens it trusts and for which app they must be.
type Settings struct {
	UserRole, Issuer, Audience string
	Source                     string // who manages orgs and members; only "local"
	Version                    int    // of access.sql, as installed
}

// Querier is a pool, a connection or a transaction.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Load reads the settings, nil when nothing is installed.
func Load(ctx context.Context, q Querier) (*Settings, error) {
	var there bool
	if err := q.QueryRow(ctx, `SELECT pg_catalog.to_regclass('scalars_api.settings') IS NOT NULL`).Scan(&there); err != nil || !there {
		return nil, wrap("look for the access settings", err)
	}
	// Before version 3 no table said who added a row, and before 4 the rules of
	// tables didn't know of links; neither can be brought to it after the fact.
	var current bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_catalog.pg_attribute WHERE attrelid = pg_catalog.to_regclass('scalars_api.rights') AND attname = 'linked' AND NOT attisdropped)`).Scan(&current); err != nil {
		return nil, wrap("look for the access settings", err)
	}
	if !current {
		return nil, errs.New(errs.APINotPrepared, "the database was made by an earlier build, whose rules lack what this one relies on; it can't be brought up to date, so make a new one")
	}
	s := &Settings{}
	err := q.QueryRow(ctx, `SELECT user_role, issuer, audience, source, version FROM scalars_api.settings`).Scan(&s.UserRole, &s.Issuer, &s.Audience, &s.Source, &s.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, wrap("read the access settings", err)
	}
	return s, nil
}

// SQL is access.sql for the signed-in role user.
func SQL(user string) string {
	return strings.ReplaceAll(accessSQL, "{{user}}", pgx.Identifier{user}.Sanitize())
}

// Install brings the database to this version of access.sql and records s.
// Of what is there already, only the issuer and the audience can change.
func Install(ctx context.Context, tx pgx.Tx, s Settings) error {
	have, err := Load(ctx, tx)
	if err != nil {
		return err
	}
	if have == nil || have.Version < Version {
		if _, err := tx.Exec(ctx, SQL(s.UserRole)); err != nil {
			return wrap("install orgs and members", err)
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO scalars_api.settings (user_role, issuer, audience, version) VALUES ($1, $2, $3, $4)
		ON CONFLICT (one) DO UPDATE SET issuer = EXCLUDED.issuer, audience = EXCLUDED.audience, version = EXCLUDED.version`,
		s.UserRole, s.Issuer, s.Audience, Version)
	return wrap("record the access settings", err)
}

// GrantScalars lets the signed-in role use the types in the schema scalars:
// their checks are functions, which it runs when it writes a row.
func GrantScalars(ctx context.Context, tx pgx.Tx, user string) error {
	u := pgx.Identifier{user}.Sanitize()
	_, err := tx.Exec(ctx, `GRANT USAGE ON SCHEMA scalars TO `+u+`; GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA scalars TO `+u)
	return wrap("let the signed-in role use scalars", err)
}

// minServers is the first server_version_num of each major version whose row
// rules have no known hole. It grows with each one found.
var minServers = map[int]int{16: 160016, 17: 170012, 18: 180007}

// MinServer is the lowest server_version_num of the major version of have that
// access rules can be trusted on; 0 for a major version not known here.
func MinServer(have int) int { return minServers[have/10000] }

// notReady lists what is wrong with the signed-in role $1, and with this
// database, before access rules can hold. The current role is the owner.
const notReady = `
WITH u AS (SELECT oid FROM pg_catalog.pg_roles WHERE rolname = $1)
SELECT pg_catalog.concat_ws('; ',
  (SELECT 'it is a superuser, or a member of one' FROM u WHERE EXISTS (SELECT FROM pg_catalog.pg_roles r WHERE r.rolsuper AND pg_catalog.pg_has_role(u.oid, r.oid, 'MEMBER'))),
  (SELECT 'it has BYPASSRLS, or is a member of a role that has' FROM u WHERE EXISTS (SELECT FROM pg_catalog.pg_roles r WHERE r.rolbypassrls AND NOT r.rolsuper AND pg_catalog.pg_has_role(u.oid, r.oid, 'MEMBER'))),
  (SELECT 'it is a member of ' || pg_catalog.string_agg(r.rolname, ', ') FROM u, pg_catalog.pg_roles r WHERE pg_catalog.starts_with(r.rolname, 'pg_') AND pg_catalog.pg_has_role(u.oid, r.oid, 'MEMBER')
    AND NOT EXISTS (SELECT FROM pg_catalog.pg_roles s WHERE s.rolsuper AND pg_catalog.pg_has_role(u.oid, s.oid, 'MEMBER')) HAVING count(*) > 0),
  (SELECT 'it owns ' || pg_catalog.count(*) || ' tables or views, itself or through a role' FROM u, pg_catalog.pg_class c WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND pg_catalog.pg_has_role(u.oid, c.relowner, 'MEMBER')
    AND NOT EXISTS (SELECT FROM pg_catalog.pg_roles s WHERE s.rolsuper AND pg_catalog.pg_has_role(u.oid, s.oid, 'MEMBER')) HAVING count(*) > 0),
  (SELECT 'it is a member of the role that applies' FROM u WHERE pg_catalog.pg_has_role(u.oid, pg_catalog.to_regrole(pg_catalog.quote_ident(CURRENT_USER)), 'MEMBER')
    AND NOT EXISTS (SELECT FROM pg_catalog.pg_roles s WHERE s.rolsuper AND pg_catalog.pg_has_role(u.oid, s.oid, 'MEMBER'))),
  (SELECT 'it can make temporary tables' FROM u WHERE pg_catalog.has_database_privilege(u.oid, pg_catalog.current_database(), 'TEMPORARY')),
  (SELECT 'it can make objects in the schema ' || pg_catalog.string_agg(n.nspname, ', ') FROM u, pg_catalog.pg_namespace n WHERE NOT pg_catalog.starts_with(n.nspname, 'pg_') AND pg_catalog.has_schema_privilege(u.oid, n.oid, 'CREATE') HAVING count(*) > 0),
  (SELECT 'it can make schemas' FROM u WHERE pg_catalog.has_database_privilege(u.oid, pg_catalog.current_database(), 'CREATE')),
  (SELECT 'everybody may run the functions that ' || CURRENT_USER || ' makes' WHERE NOT EXISTS (
    SELECT FROM pg_catalog.pg_default_acl d WHERE d.defaclrole = pg_catalog.to_regrole(pg_catalog.quote_ident(CURRENT_USER)) AND d.defaclnamespace = 0 AND d.defaclobjtype = 'f'
      AND NOT EXISTS (SELECT FROM pg_catalog.aclexplode(d.defaclacl) a WHERE a.grantee = 0))))`

// Ready refuses, before anything changes, a database where the rules could be
// walked around: no signed-in role or identity, a role that rules don't bind,
// or the SQL of the command api-roles was not run.
func Ready(ctx context.Context, q Querier, s Settings) error {
	if s.UserRole == "" {
		return errs.New(errs.APIRoleMissing, "the project has access rules, so scalars-db needs the name of the signed-in role; pass it the first time (--user-role), after running the SQL that api-roles prints")
	}
	var there bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = $1)`, s.UserRole).Scan(&there); err != nil {
		return wrap("look for the signed-in role", err)
	}
	if !there {
		return errs.New(errs.APIRoleMissing, "the server has no role %q; run the SQL that api-roles prints, once", s.UserRole)
	}
	if s.Issuer == "" || s.Audience == "" {
		return errs.New(errs.APIIdentityMissing, "the project has access rules, so scalars-db needs to know whose tokens to trust and what this app is called in them; pass both the first time (--issuer, --audience)")
	}
	if why, err := roleHazards(ctx, q, s.UserRole); err != nil {
		return err
	} else if why != "" {
		return errs.New(errs.APINotPrepared, "access rules would not hold for the role %q: %s; the SQL that api-roles prints puts right what it can", s.UserRole, why)
	}
	// In the sign-in-service deployment PostgREST sets the request's role from
	// the token's issuer (jwt-role-claim-key = iss), and api-roles grants the
	// signed-in role to that issuer role. So the issuer role is the role every
	// request runs as; a BYPASSRLS or a stray grant on it -- perhaps left by
	// another app that shares the issuer on this server -- would get past every
	// rule unseen. Check it whenever a role of that name exists; a gateway that
	// mints its own "role" claim has none.
	if s.Issuer != s.UserRole {
		there, err := roleExists(ctx, q, s.Issuer)
		if err != nil {
			return err
		}
		if there {
			if why, err := roleHazards(ctx, q, s.Issuer); err != nil {
				return err
			} else if why != "" {
				return errs.New(errs.APINotPrepared, "access rules would not hold for the issuer role %q, which every request runs as: %s; the SQL that api-roles prints puts right what it can", s.Issuer, why)
			}
		}
	}
	return nil
}

// roleExists reports whether a role of this name is on the server.
func roleExists(ctx context.Context, q Querier, role string) (bool, error) {
	var there bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = $1)`, role).Scan(&there)
	return there, wrap("look for a role", err)
}

// roleHazards lists, as one line, how role could walk around the row rules, or
// "" when it is safe. notReady names each hazard with its place.
func roleHazards(ctx context.Context, q Querier, role string) (string, error) {
	var why string
	if err := q.QueryRow(ctx, notReady, role).Scan(&why); err != nil {
		return "", wrap("look at the role", err)
	}
	return why, nil
}

// RolesSQL is what somebody with the server's own login runs once in each
// database: roles belong to the server, so scalars-db never makes them. With an
// issuer it also makes a role of that name, which may do what user may.
func RolesSQL(user, owner, issuer string) (string, error) {
	for _, name := range []string{user + "_login", owner, issuer} {
		if len(name) > 63 { // Postgres would cut it, and take another's
			return "", errs.New(errs.APIRoleMissing, "the role %q would be longer than the 63 bytes that Postgres allows; choose a shorter one, or for an issuer a gateway whose tokens say \"role\": %q", name, user)
		}
	}
	id := func(s string) string { return pgx.Identifier{s}.Sanitize() }
	lit := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	anon, login := user+"_anon", user+"_login"
	made := func(role string) string {
		return fmt.Sprintf("  IF NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = %s) THEN\n    CREATE ROLE %s NOLOGIN;\n  END IF;\n", lit(role), id(role))
	}
	// Of the role that the token names, so of each.
	limited := func(role string) string {
		return fmt.Sprintf(`  IF NOT EXISTS (SELECT FROM pg_catalog.pg_db_role_setting s, pg_catalog.unnest(s.setconfig) c
    WHERE s.setrole = %s::regrole AND pg_catalog.starts_with(c, 'statement_timeout=')) THEN
    ALTER ROLE %s SET statement_timeout = '10s';
  END IF;
`, lit(id(role)), id(role))
	}
	members, create, limit := id(user)+", "+id(anon), made(user)+made(anon), limited(user)
	issued := ""
	if issuer != "" {
		members += ", " + id(issuer)
		create += made(issuer)
		limit += limited(issuer)
		issued = fmt.Sprintf("-- Tokens of this issuer name no role; the API engine takes their issuer as one.\nGRANT %s TO %s;\n", id(user), id(issuer))
	}
	return `-- Run this once in the app's database, with a login that may make roles.
-- It can run again.

-- The signed-in role, and one without any rights for who isn't signed in.
DO $do$ BEGIN
` + create + `END $do$;
` + issued + `
-- No request may take longer. Another limit that you set stays.
DO $do$ BEGIN
` + limit + fmt.Sprintf(`END $do$;

-- Nobody but the owner gets temporary tables, or functions that aren't theirs.
DO $do$ BEGIN
  EXECUTE pg_catalog.format('REVOKE TEMPORARY, CREATE ON DATABASE %%I FROM PUBLIC', pg_catalog.current_database());
  EXECUTE pg_catalog.format('GRANT TEMPORARY, CREATE ON DATABASE %%I TO %%I', pg_catalog.current_database(), %[3]s);
END $do$;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
-- The owner may act as the signed-in role, for the command attack.
GRANT %[1]s TO %[2]s WITH INHERIT FALSE;
GRANT USAGE, CREATE ON SCHEMA public TO %[2]s;
GRANT USAGE ON SCHEMA public TO %[1]s;
ALTER DEFAULT PRIVILEGES FOR ROLE %[2]s REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC;

-- The login of the API engine. Whoever has its password can claim to be
-- anybody, so it is as secret as the owner's. Choose one, then run:
--   CREATE ROLE %[4]s LOGIN NOINHERIT PASSWORD '...';
--   GRANT %[5]s TO %[4]s;
-- Are there other apps on this server? Then let only this app's logins into its
-- database: the role of an issuer is the same for all apps that use it.
--   REVOKE CONNECT ON DATABASE %[6]s FROM PUBLIC;
--   GRANT CONNECT ON DATABASE %[6]s TO %[2]s, %[4]s;
`, id(user), id(owner), lit(owner), id(login), members, "<this database>"), nil
}

func wrap(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("access: %s: %w", what, err)
}

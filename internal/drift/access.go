package drift

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/access"
	"github.com/jackc/pgx/v5"
)

// rulesSQL describes the row rules and the rights of the table $1.$2, those
// of its owner left out. A NULL $1 is the session's temporary schema.
const rulesSQL = `
WITH t AS (
  SELECT c.* FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S') AND c.relname = $2
    AND CASE WHEN $1::text IS NULL THEN n.oid = pg_catalog.pg_my_temp_schema() ELSE n.nspname = $1 END)
SELECT kind, name, def FROM (
  SELECT 1 AS o, 'row_rules' AS kind, '' AS name, CASE WHEN relrowsecurity THEN 'on' ELSE 'off' END || CASE WHEN relforcerowsecurity THEN ', for the owner too' ELSE '' END AS def FROM t
  UNION ALL
  SELECT 2, 'rule', p.polname::text, CASE WHEN p.polpermissive THEN 'PERMISSIVE' ELSE 'RESTRICTIVE' END
    || ' FOR ' || CASE p.polcmd WHEN 'r' THEN 'SELECT' WHEN 'a' THEN 'INSERT' WHEN 'w' THEN 'UPDATE' WHEN 'd' THEN 'DELETE' ELSE 'ALL' END
    || ' TO ' || (SELECT pg_catalog.string_agg(CASE WHEN r = 0 THEN 'PUBLIC' ELSE pg_catalog.pg_get_userbyid(r) END, ', ' ORDER BY r) FROM pg_catalog.unnest(p.polroles) r)
    || COALESCE(' USING (' || pg_catalog.pg_get_expr(p.polqual, p.polrelid) || ')', '')
    || COALESCE(' WITH CHECK (' || pg_catalog.pg_get_expr(p.polwithcheck, p.polrelid) || ')', '')
  FROM t JOIN pg_catalog.pg_policy p ON p.polrelid = t.oid
  UNION ALL
  SELECT 3, 'right', ` + grantee + `, ` + privileges + `
  FROM t, pg_catalog.aclexplode(t.relacl) x WHERE x.grantee <> t.relowner GROUP BY x.grantee
  UNION ALL
  SELECT 4, 'right', ` + grantee + ` || ' (' || a.attname || ')', ` + privileges + `
  FROM t JOIN pg_catalog.pg_attribute a ON a.attrelid = t.oid AND NOT a.attisdropped, pg_catalog.aclexplode(a.attacl) x
  WHERE x.grantee <> t.relowner GROUP BY x.grantee, a.attname
) s ORDER BY o, name COLLATE "C"`

const (
	grantee    = `CASE WHEN x.grantee = 0 THEN 'PUBLIC' ELSE pg_catalog.pg_get_userbyid(x.grantee) END`
	enabled    = `CASE g.tgenabled WHEN 'O' THEN '' WHEN 'D' THEN ' (disabled)' ELSE ' (only for replication, or always)' END`
	privileges = `pg_catalog.string_agg(x.privilege_type || CASE WHEN x.is_grantable THEN ' WITH GRANT OPTION' ELSE '' END, ', ' ORDER BY x.privilege_type, x.is_grantable)`
)

// platformSQL describes the schemas $1 but for what is in their tables:
// which relations there are, functions, triggers, and the rights on functions
// and the schemas themselves. Each part is text: a name would cut the others
// after 63 bytes. The owner of a function is who it runs as, so one
// other than the schema's counts; which login that is differs between databases.
const platformSQL = `
WITH n AS (SELECT * FROM pg_catalog.pg_namespace WHERE nspname = ANY ($1::text[])),
f AS (SELECT p.*, p.oid::regprocedure::text AS sign FROM pg_catalog.pg_proc p JOIN n ON n.oid = p.pronamespace)
SELECT kind, tab, name, def FROM (
  SELECT 1 AS o, 'relation' AS kind, '' AS tab, c.oid::regclass::text AS name,
    CASE c.relkind WHEN 'r' THEN 'table' WHEN 'S' THEN 'sequence' WHEN 'v' THEN 'view' WHEN 'm' THEN 'materialized view' WHEN 'f' THEN 'foreign table' ELSE 'partitioned table' END AS def
  FROM pg_catalog.pg_class c JOIN n ON n.oid = c.relnamespace WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S')
  UNION ALL SELECT 2, 'right', n.nspname::text, ` + grantee + `, ` + privileges + `
  FROM n, pg_catalog.aclexplode(n.nspacl) x WHERE x.grantee <> n.nspowner GROUP BY n.nspname, x.grantee
  UNION ALL SELECT 3, 'function', '', sign, CASE WHEN f.proowner <> n.nspowner THEN 'belongs to ' || pg_catalog.pg_get_userbyid(f.proowner) || E'\n' ELSE '' END
    || CASE WHEN prokind IN ('f', 'p') THEN pg_catalog.pg_get_functiondef(f.oid) ELSE 'an aggregate or window function' END FROM f JOIN n ON n.oid = f.pronamespace
  UNION ALL SELECT 4, 'right', f.sign, ` + grantee + `, ` + privileges + `
  FROM f, pg_catalog.aclexplode(COALESCE(f.proacl, pg_catalog.acldefault('f', f.proowner))) x WHERE x.grantee <> f.proowner GROUP BY f.sign, x.grantee
  UNION ALL SELECT 5, 'trigger', c.oid::regclass::text, g.tgname::text, pg_catalog.pg_get_triggerdef(g.oid) || ` + enabled + `
  FROM pg_catalog.pg_trigger g JOIN pg_catalog.pg_class c ON c.oid = g.tgrelid JOIN n ON n.oid = c.relnamespace WHERE NOT g.tgisinternal
) s ORDER BY o, tab COLLATE "C", name COLLATE "C"`

// rules describes the row rules and rights of a table as itemsSQL does the
// rest; schema nil is the temporary one.
func rules(ctx context.Context, tx pgx.Tx, schema any, table, name string) ([]item, error) {
	out, err := query(ctx, tx, rulesSQL, schema, table)
	for i := range out {
		if out[i].kind == RowRules {
			out[i].name = name
		}
	}
	return out, err
}

// freshly are the names of the platform's schemas in the copy to compare with.
var (
	platform = []string{"scalars_api", "scalars_access"}
	freshly  = []string{"scalars_drift_api", "scalars_drift_access"}
	rename   = strings.NewReplacer(platform[0], freshly[0], platform[1], freshly[1])
	unrename = strings.NewReplacer(freshly[0], platform[0], freshly[1], platform[1])
)

// Platform compares orgs, members and the functions of the rules with the
// ones this version of scalars-db installs: it installs them once more under
// other names and Postgres describes both. The caller must roll tx back.
func Platform(ctx context.Context, tx pgx.Tx, s access.Settings) ([]Difference, error) {
	if s.Version != access.Version { // the next apply brings it up
		return []Difference{{State: Changed, Kind: Function, Name: platform[0],
			Want: fmt.Sprintf("version %d", access.Version), Have: fmt.Sprintf("version %d", s.Version)}}, nil
	}
	have, err := describe(ctx, tx, platform)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "SAVEPOINT scalars_db_drift;\n"+rename.Replace(access.SQL(s.UserRole))); err != nil {
		return nil, err
	}
	want, err := describe(ctx, tx, freshly)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT scalars_db_drift; RELEASE SAVEPOINT scalars_db_drift"); err != nil {
		return nil, err
	}
	for i := range want {
		w := &want[i]
		w.table, w.name, w.def = unrename.Replace(w.table), unrename.Replace(w.name), unrename.Replace(w.def)
	}

	return inShort(differences(want, have)), nil
}

// inShort leaves out the details of what is missing or extra as a whole.
func inShort(out []Difference) []Difference {
	whole := map[string]bool{}
	for _, d := range out {
		if d.State != Changed && (d.Kind == Relation || d.Kind == Function) {
			whole[d.Name] = true
		}
	}
	return slices.DeleteFunc(out, func(d Difference) bool { return whole[d.Table] })
}

func describe(ctx context.Context, tx pgx.Tx, schemas []string) ([]item, error) {
	rows, err := tx.Query(ctx, platformSQL, schemas)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (item, error) {
		var i item
		err := r.Scan(&i.kind, &i.table, &i.name, &i.def)
		return i, err
	})
	if err != nil {
		return nil, err
	}
	for _, r := range out {
		if r.kind != Relation {
			continue
		}
		schema, table, _ := strings.Cut(r.name, ".")
		all, err := items(ctx, tx, schema, table)
		if err != nil {
			return nil, err
		}
		fks, err := foreignKeys(ctx, tx, schema, table)
		if err != nil {
			return nil, err
		}
		rs, err := rules(ctx, tx, schema, table, r.name)
		if err != nil {
			return nil, err
		}
		for _, i := range slices.Concat(all, fks, rs) {
			i.table = r.name
			out = append(out, i)
		}
	}
	return out, nil
}

// Package drift compares the tables of a database with the ones a models file
// needs, to find what was changed by hand.
package drift

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
	"github.com/dufeut/scalars-db/internal/sqlplan"
	"github.com/jackc/pgx/v5"
)

// Kinds and states of a Difference.
const (
	Table, Column, Constraint, Index, Enum = "table", "column", "constraint", "index", "enum"

	// Of a project with access rules.
	Rule, Right, RowRules, Function, Trigger, Relation, Role = "rule", "right", "row_rules", "function", "trigger", "relation", "role"

	Missing, Extra, Changed = "missing", "extra", "changed"
)

// Difference is one thing the database has otherwise than the models. Table
// is quoted and qualified as in the SQL, and empty for an enum. Want is what
// the models need and Have what the database has, as Postgres describes them;
// Want is empty for an extra, Have for a missing one.
type Difference struct {
	State, Kind, Table, Name, Want, Have string
}

// item is a column, constraint, index, rule or right of a table; def is its
// definition without its name.
type item struct{ kind, table, name, def string }

// itemsSQL describes everything of the table $1.$2 but its foreign keys, in a
// fixed order; of its triggers only those of the rules on a status. A NULL $1 is
// the session's temporary schema.
const itemsSQL = `
WITH t AS (
  SELECT c.oid, CASE WHEN n.oid = pg_catalog.pg_my_temp_schema() THEN 'pg_temp' ELSE n.nspname END AS nspname, c.relname FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  WHERE c.relkind IN ('r', 'p') AND c.relname = $2
    AND CASE WHEN $1::text IS NULL THEN n.oid = pg_catalog.pg_my_temp_schema() ELSE n.nspname = $1 END)
SELECT kind, name, def FROM (
  SELECT 1 AS o, a.attnum::int AS i, 'column' AS kind, a.attname::text AS name,
    pg_catalog.format_type(a.atttypid, a.atttypmod)
    || CASE WHEN a.attcollation <> ty.typcollation THEN ' COLLATE ' || a.attcollation::regcollation::text ELSE '' END
    || CASE WHEN a.attgenerated <> '' THEN ' GENERATED AS (' || pg_catalog.pg_get_expr(d.adbin, d.adrelid) || ')'
            WHEN d.adbin IS NOT NULL THEN ' DEFAULT ' || pg_catalog.pg_get_expr(d.adbin, d.adrelid) ELSE '' END
    || CASE WHEN a.attidentity <> '' THEN ' GENERATED AS IDENTITY' ELSE '' END
    || CASE WHEN a.attnotnull THEN ' NOT NULL' ELSE '' END AS def
  FROM t JOIN pg_catalog.pg_attribute a ON a.attrelid = t.oid AND a.attnum > 0 AND NOT a.attisdropped
  JOIN pg_catalog.pg_type ty ON ty.oid = a.atttypid
  LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
  UNION ALL
  SELECT 2, 0, 'constraint', o.conname::text, pg_catalog.pg_get_constraintdef(o.oid)
  FROM t JOIN pg_catalog.pg_constraint o ON o.conrelid = t.oid AND o.contype IN ('p', 'u', 'c', 'x')
  UNION ALL
  SELECT 3, 0, 'index', x.relname::text,
    CASE WHEN i.indisunique THEN 'UNIQUE ' ELSE '' END
    || pg_catalog.split_part(pg_catalog.pg_get_indexdef(i.indexrelid), pg_catalog.format('%I.%I USING ', t.nspname, t.relname), 2)
    || CASE WHEN i.indisvalid THEN '' ELSE ' (invalid)' END
  FROM t JOIN pg_catalog.pg_index i ON i.indrelid = t.oid JOIN pg_catalog.pg_class x ON x.oid = i.indexrelid
  WHERE NOT EXISTS (SELECT FROM pg_catalog.pg_constraint o WHERE o.conindid = i.indexrelid AND o.conrelid = t.oid)
  UNION ALL
  SELECT 4, 0, 'trigger', g.tgname::text,
    pg_catalog.replace(pg_catalog.pg_get_triggerdef(g.oid), pg_catalog.format(' ON %I.%I ', t.nspname, t.relname), ' ') || ` + enabled + `
  FROM t JOIN pg_catalog.pg_trigger g ON g.tgrelid = t.oid JOIN pg_catalog.pg_proc p ON p.oid = g.tgfoid JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
  WHERE NOT g.tgisinternal AND n.nspname IN ('` + sqlplan.StatusSchema + `', '` + freshRules + `')
) s ORDER BY o, i, name COLLATE "C"`

// fksSQL describes the foreign keys of the table $1.$2. A temporary table
// cannot reference an ordinary one, so foreignKey writes the wanted ones.
const fksSQL = `
SELECT o.conname::text,
  'FOREIGN KEY (' || (SELECT pg_catalog.string_agg(pg_catalog.format('"%s"', pg_catalog.replace(a.attname, '"', '""')), ', ' ORDER BY k.i)
    FROM pg_catalog.unnest(o.conkey) WITH ORDINALITY k(n, i) JOIN pg_catalog.pg_attribute a ON a.attrelid = o.conrelid AND a.attnum = k.n)
  || ') REFERENCES ' || pg_catalog.format('"%s"."%s"', pg_catalog.replace(rn.nspname, '"', '""'), pg_catalog.replace(r.relname, '"', '""'))
  || ' (' || (SELECT pg_catalog.string_agg(pg_catalog.format('"%s"', pg_catalog.replace(a.attname, '"', '""')), ', ' ORDER BY k.i)
    FROM pg_catalog.unnest(o.confkey) WITH ORDINALITY k(n, i) JOIN pg_catalog.pg_attribute a ON a.attrelid = o.confrelid AND a.attnum = k.n)
  || ') ON DELETE ' || CASE o.confdeltype WHEN 'a' THEN 'NO ACTION' WHEN 'r' THEN 'RESTRICT' WHEN 'c' THEN 'CASCADE' WHEN 'n' THEN 'SET NULL' ELSE 'SET DEFAULT' END
  || COALESCE((SELECT ' (' || pg_catalog.string_agg(pg_catalog.format('"%s"', pg_catalog.replace(a.attname, '"', '""')), ', ' ORDER BY k.i) || ')'
    FROM pg_catalog.unnest(o.confdelsetcols) WITH ORDINALITY k(n, i) JOIN pg_catalog.pg_attribute a ON a.attrelid = o.conrelid AND a.attnum = k.n), '')
  || CASE o.confupdtype WHEN 'a' THEN '' WHEN 'r' THEN ' ON UPDATE RESTRICT' WHEN 'c' THEN ' ON UPDATE CASCADE' WHEN 'n' THEN ' ON UPDATE SET NULL' ELSE ' ON UPDATE SET DEFAULT' END
  || CASE WHEN o.condeferrable THEN ' DEFERRABLE' ELSE '' END
  || CASE WHEN o.convalidated THEN '' ELSE ' NOT VALID' END
FROM pg_catalog.pg_constraint o
JOIN pg_catalog.pg_class c ON c.oid = o.conrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_class r ON r.oid = o.confrelid JOIN pg_catalog.pg_namespace rn ON rn.oid = r.relnamespace
WHERE o.contype = 'f' AND n.nspname = $1 AND c.relname = $2
ORDER BY o.conname COLLATE "C"`

const enumSQL = `
SELECT e.enumlabel::text FROM pg_catalog.pg_enum e
JOIN pg_catalog.pg_type t ON t.oid = e.enumtypid JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace
WHERE n.nspname = $1 AND t.typname = $2 ORDER BY e.enumsortorder`

// Compare returns how the database behind tx differs from want, in want's
// order. Postgres rewrites types, defaults and checks in its own words, so
// each table is made as a temporary one and Postgres describes both. The
// caller must roll tx back.
//
// Only the models' own tables and enums are looked at, not other ones beside
// them, and of these not column order or the author's triggers. Row rules and
// rights are looked at when the project has access rules, for the signed-in role
// user. Everything in the schema of the rules on a status is looked at.
func Compare(ctx context.Context, tx pgx.Tx, want *physical.Schema, user string) ([]Difference, error) {
	// pg_temp last, or a temporary table's row type would hide an enum type
	// of the same name.
	if _, err := tx.Exec(ctx, `SET LOCAL search_path = public, pg_temp`); err != nil {
		return nil, err
	}
	var out []Difference
	noEnum := map[string]bool{}
	for _, e := range want.Enums {
		have, err := strs(ctx, tx, enumSQL, schemaName(e.Schema), e.Name)
		if err != nil {
			return nil, err
		}
		d := Difference{Kind: Enum, Name: physical.QName(e.Schema, e.Name), Want: values(e.Values), Have: values(have)}
		switch {
		case len(have) == 0:
			d.State, d.Have = Missing, ""
			noEnum[e.Key] = true
			out = append(out, d)
		case !sameSet(e.Values, have): // a value added later is last, wherever the models have it
			d.State = Changed
			out = append(out, d)
		}
	}
	status, err := compareStatus(ctx, tx, want, user)
	if err != nil {
		return nil, fmt.Errorf("the rules on a status: %w", err)
	}
	for _, t := range want.Tables {
		ds, err := compareTable(ctx, tx, want, t, noEnum, user)
		if err != nil {
			return nil, fmt.Errorf("table %s: %w", physical.QName(t.Schema, t.Name), err)
		}
		out = append(out, ds...)
	}
	// The functions that compareStatus made for the triggers go again.
	if _, err := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT scalars_db_status; RELEASE SAVEPOINT scalars_db_status"); err != nil {
		return nil, err
	}
	return append(out, status...), nil
}

// recordOf is the table whose rows those of the join table t belong to, or nil
// when the database lacks it or a column that the rules of t name: that is
// reported of the table itself, and the rules of t can't be right either.
func recordOf(ctx context.Context, tx pgx.Tx, s *physical.Schema, t *physical.Table) (*physical.Table, error) {
	record := s.Table(t.Model)
	if t.Key == t.Model || record == nil || t.Access != models.AccessWorkspace {
		return nil, nil
	}
	names := []string{record.Column("id").Name, record.Column(physical.WorkspaceKey).Name, record.Column(physical.AuthorKey).Name}
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_attribute WHERE attrelid = pg_catalog.to_regclass($1) AND attname = ANY ($2) AND NOT attisdropped`,
		physical.QName(record.Schema, record.Name), names).Scan(&n)
	if err != nil || n < len(names) {
		return nil, err
	}
	return record, nil
}

func compareTable(ctx context.Context, tx pgx.Tx, s *physical.Schema, t *physical.Table, noEnum map[string]bool, user string) ([]Difference, error) {
	name := physical.QName(t.Schema, t.Name)
	have, err := items(ctx, tx, schemaName(t.Schema), t.Name)
	if err != nil {
		return nil, err
	}
	if len(have) == 0 {
		return []Difference{{State: Missing, Kind: Table, Table: name, Name: name}}, nil
	}
	fks, err := foreignKeys(ctx, tx, schemaName(t.Schema), t.Name)
	if err != nil {
		return nil, err
	}
	have = append(have, fks...)
	if t.Access != "" {
		rs, err := rules(ctx, tx, schemaName(t.Schema), t.Name, name)
		if err != nil {
			return nil, err
		}
		have = append(have, rs...)
	}

	// A column of a missing enum type cannot be made; the enum is reported.
	c := *t
	c.Columns = nil
	for _, col := range t.Columns {
		if !noEnum[col.Enum] {
			c.Columns = append(c.Columns, col)
			continue
		}
		have = slices.DeleteFunc(have, func(i item) bool {
			return i.kind == Column && i.name == col.Name || i.kind == Right && strings.HasSuffix(i.name, " ("+col.Name+")")
		})
	}
	record, err := recordOf(ctx, tx, s, t)
	if err != nil {
		return nil, err
	}
	sql := sqlplan.TempTable(&c)
	if t.Access != "" {
		temp := c
		temp.Schema = "pg_temp"
		sql += ";\nALTER TABLE " + physical.QName(temp.Schema, temp.Name) + " ENABLE ROW LEVEL SECURITY;\n" + strings.Join(sqlplan.Rules(&temp, record, user, sqlplan.LinkedFunction(s, t, freshRules)), ";\n")
	}
	_, triggers := sqlplan.TempStatus(s, t, freshRules)
	for _, g := range triggers {
		sql += ";\n" + g
	}
	if _, err := tx.Exec(ctx, "SAVEPOINT scalars_db_drift;\n"+sql); err != nil {
		return nil, err
	}
	want, err := items(ctx, tx, nil, t.Name)
	if err != nil {
		return nil, err
	}
	if t.Access != "" {
		rs, err := rules(ctx, tx, nil, t.Name, name)
		if err != nil {
			return nil, err
		}
		want = append(want, rs...)
	}
	for i := range want {
		switch want[i].kind {
		case Trigger:
			want[i].def = realRules(want[i].def)
		case Rule: // which has no text of the author's
			want[i].def = strings.ReplaceAll(want[i].def, freshRules+".", sqlplan.StatusSchema+".")
		}
	}
	// Also gives back the temporary table's locks.
	if _, err := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT scalars_db_drift; RELEASE SAVEPOINT scalars_db_drift"); err != nil {
		return nil, err
	}
	for _, fk := range t.ForeignKeys {
		want = append(want, foreignKey(s, t, fk))
	}

	for i := range want {
		want[i].table = name
	}
	for i := range have {
		have[i].table = name
	}
	return differences(want, have), nil
}

// differences is how have differs from want, in want's order.
func differences(want, have []item) []Difference {
	var out []Difference
	for _, w := range want {
		i := slices.IndexFunc(have, func(h item) bool { return h.kind == w.kind && h.table == w.table && h.name == w.name })
		switch {
		case i < 0:
			out = append(out, Difference{State: Missing, Kind: w.kind, Table: w.table, Name: w.name, Want: w.def})
		case have[i].def != w.def:
			out = append(out, Difference{State: Changed, Kind: w.kind, Table: w.table, Name: w.name, Want: w.def, Have: have[i].def})
		}
		if i >= 0 {
			have = slices.Delete(have, i, i+1)
		}
	}
	for _, h := range have {
		out = append(out, Difference{State: Extra, Kind: h.kind, Table: h.table, Name: h.name, Have: h.def})
	}
	return out
}

func foreignKey(s *physical.Schema, t *physical.Table, fk *physical.ForeignKey) item {
	ref, refCols := s.Target(fk)
	if r := s.Table(fk.RefTable); r != nil {
		ref = physical.QName(schemaName(r.Schema), r.Name)
	}
	cols := make([]string, len(fk.Columns))
	for i, k := range fk.Columns {
		cols[i] = physical.Quote(t.Column(k).Name)
	}
	return item{kind: Constraint, name: fk.Name, def: fmt.Sprintf(`FOREIGN KEY (%s) REFERENCES %s (%s) ON DELETE %s`,
		strings.Join(cols, ", "), ref, strings.Join(refCols, ", "), fk.OnDeleteSQL(t))}
}

// schemaName is where a table or type of schema s is: "public" for none.
func schemaName(s string) string {
	if s == "" {
		return "public"
	}
	return s
}

func items(ctx context.Context, tx pgx.Tx, schema any, table string) ([]item, error) {
	return query(ctx, tx, itemsSQL, schema, table)
}

func query(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]item, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (item, error) {
		var i item
		err := r.Scan(&i.kind, &i.name, &i.def)
		return i, err
	})
}

func foreignKeys(ctx context.Context, tx pgx.Tx, schema, table string) ([]item, error) {
	rows, err := tx.Query(ctx, fksSQL, schema, table)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (item, error) {
		i := item{kind: Constraint}
		err := r.Scan(&i.name, &i.def)
		return i, err
	})
}

func strs(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]string, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func values(vs []string) string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
	}
	return strings.Join(out, ", ")
}

func sameSet(a, b []string) bool {
	a, b = slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b))
	return slices.Equal(a, b)
}

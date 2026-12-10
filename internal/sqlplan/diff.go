package sqlplan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/physical"
)

// differ emits the SQL from schema b (already remapped to the after keys) to
// schema a. Statements go to pre; backfills add batches and post.
type differ struct {
	p                *planner
	b, a             *physical.Schema
	h                *hint
	enumAdds         []Statement // ALTER TYPE ... ADD VALUE, in a segment of their own
	pre, batch, post []Statement
	droppedFK        map[string]bool // table key + "\x00" + column key
	fills            []fill
}

// fill is a column added or changed nullable, to be backfilled then set NOT
// NULL.
type fill struct {
	t       *physical.Table
	c       *physical.Column
	value   any
	notNull bool // set NOT NULL once filled
}

// diff is the SQL from before to after, in the order of the design: schemas,
// enum types, dropped foreign keys, renames, new tables, new columns (with
// data moves), changed columns, dropped columns, dropped tables, dropped enum
// types, then new foreign keys and indexes. A backfill splits the result into
// three segments: everything with the column nullable, the batches, then SET
// NOT NULL.
func (p *planner) diff(before, after *physical.Schema, h *hint) ([]Segment, error) {
	d := &differ{p: p, b: h.remap(before), a: after, h: h, droppedFK: map[string]bool{}}
	d.schemas()
	if err := d.enums(); err != nil {
		return nil, err
	}
	d.dropConstraints()
	d.renames()
	d.renameJSONKeys()
	d.createTables()
	if err := d.addColumns(); err != nil {
		return nil, err
	}
	d.changeColumns()
	d.dropColumns()
	d.dropTables()
	d.dropEnums()
	d.addConstraints()
	if err := d.backfills(); err != nil {
		return nil, err
	}
	// A new enum value cannot be used in the transaction that adds it, so
	// the ADD VALUEs commit first, in a segment nothing is merged into.
	segs := appendSegments(nil, Segment{Statements: d.enumAdds, sealed: true})
	if len(d.batch) == 0 {
		return appendSegments(segs, Segment{Statements: d.pre}, Segment{Statements: d.post}), nil
	}
	return appendSegments(segs, Segment{Statements: d.pre}, Segment{Statements: d.batch, Batched: true}, Segment{Statements: d.post}), nil
}

func (d *differ) add(format string, args ...any) {
	d.pre = append(d.pre, Statement{SQL: fmt.Sprintf(format, args...)})
}

// tq is the quoted, qualified name of a table.
func tq(t *physical.Table) string { return physical.QName(t.Schema, t.Name) }

// lit is s as a SQL string literal.
func lit(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// colNames is the quoted, comma-separated names of the columns keys of t.
func colNames(t *physical.Table, keys []string) string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = physical.Quote(t.Column(k).Name)
	}
	return strings.Join(out, ", ")
}

func fkKey(t, c string) string { return t + "\x00" + c }

func findFK(t *physical.Table, col string) *physical.ForeignKey {
	for _, fk := range t.ForeignKeys {
		if fk.Column == col {
			return fk
		}
	}
	return nil
}

func findUnique(t *physical.Table, cols []string) *physical.Unique {
	for _, u := range t.Uniques {
		if slices.Equal(u.Columns, cols) {
			return u
		}
	}
	return nil
}

func findIndex(t *physical.Table, cols []string) *physical.Index {
	for _, x := range t.Indexes {
		if slices.Equal(x.Columns, cols) {
			return x
		}
	}
	return nil
}

// schemaOf is the schema to move an object to: "public" for none.
func schemaOf(s string) string {
	if s == "" {
		return "public"
	}
	return s
}

func (d *differ) schemas() {
	for _, s := range d.a.Schemas {
		if !slices.Contains(d.b.Schemas, s) {
			d.add("CREATE SCHEMA IF NOT EXISTS %s", physical.Quote(s))
		}
	}
}

func enumValues(vs []string) string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = lit(v)
	}
	return strings.Join(out, ", ")
}

func (d *differ) enums() error {
	for _, ae := range d.a.Enums {
		if d.b.Enum(ae.Key) == nil {
			d.add("CREATE TYPE %s AS ENUM (%s)", physical.QName(ae.Schema, ae.Name), enumValues(ae.Values))
		}
	}
	for _, ae := range d.a.Enums {
		be := d.b.Enum(ae.Key)
		if be == nil {
			continue
		}
		for _, v := range be.Values {
			if !slices.Contains(ae.Values, v) {
				return errs.New(errs.EnumValueRemoved, "enum %s: removing the value %q is not supported; migrate the rows by hand", physical.QName(ae.Schema, ae.Name), v)
			}
		}
		for _, v := range ae.Values {
			if !slices.Contains(be.Values, v) {
				d.enumAdds = append(d.enumAdds, Statement{SQL: fmt.Sprintf("ALTER TYPE %s ADD VALUE IF NOT EXISTS %s", physical.QName(be.Schema, be.Name), lit(v))})
			}
		}
	}
	return nil
}

// dropConstraints drops, with the names from before any rename, the foreign
// keys that change or whose column goes, and the uniques and indexes that go,
// of tables that stay.
func (d *differ) dropConstraints() {
	for _, bt := range d.b.Tables {
		at := d.a.Table(bt.Key)
		if at == nil {
			continue
		}
		for _, fk := range bt.ForeignKeys {
			afk := findFK(at, fk.Column)
			if afk == nil || afk.RefTable != fk.RefTable || afk.OnDelete != fk.OnDelete {
				d.add("ALTER TABLE %s DROP CONSTRAINT %s", tq(bt), physical.Quote(fk.Name))
				d.droppedFK[fkKey(bt.Key, fk.Column)] = true
			}
		}
		for _, u := range bt.Uniques {
			if findUnique(at, u.Columns) == nil {
				d.add("ALTER TABLE %s DROP CONSTRAINT %s", tq(bt), physical.Quote(u.Name))
			}
		}
		for _, x := range bt.Indexes {
			if findIndex(at, x.Columns) == nil {
				d.add("DROP INDEX %s", physical.QName(bt.Schema, x.Name))
			}
		}
	}
}

// columnDef is a column as in CREATE TABLE and ADD COLUMN.
func (d *differ) columnDef(t *physical.Table, c *physical.Column, notNull bool) string {
	s := physical.Quote(c.Name) + " " + c.Type
	if c.Default != "" {
		s += " DEFAULT " + d.defaultSQL(c.Default)
	}
	if notNull {
		s += " NOT NULL"
	}
	if c.Check != "" {
		s += " CONSTRAINT " + physical.Quote(physical.CheckName(t.Name, c.Name)) + " CHECK (" + c.Check + ")"
	}
	return s
}

func (d *differ) defaultSQL(def string) string {
	if def == "uuidv7()" {
		d.p.uuidv7 = true
	}
	return def
}

func (d *differ) createTables() {
	for _, at := range d.a.Tables {
		if d.b.Table(at.Key) != nil {
			continue
		}
		var lines []string
		for _, c := range at.Columns {
			lines = append(lines, d.columnDef(at, c, c.NotNull))
		}
		lines = append(lines, fmt.Sprintf("CONSTRAINT %s PRIMARY KEY (%s)", physical.Quote(physical.PrimaryKeyName(at.Name)), colNames(at, at.PrimaryKey)))
		for _, u := range at.Uniques {
			lines = append(lines, fmt.Sprintf("CONSTRAINT %s UNIQUE (%s)", physical.Quote(u.Name), colNames(at, u.Columns)))
		}
		d.add("CREATE TABLE %s (\n  %s\n)", tq(at), strings.Join(lines, ",\n  "))
	}
}

// normCheck is a check with its own column name blanked, so that a rename
// alone is not a change.
func normCheck(c *physical.Column) string {
	return strings.ReplaceAll(c.Check, physical.Quote(c.Name), "\x00")
}

func (d *differ) changeColumns() {
	for _, at := range d.a.Tables {
		bt := d.b.Table(at.Key)
		if bt == nil {
			continue
		}
		for _, ac := range at.Columns {
			if bc := bt.Column(ac.Key); bc != nil {
				d.changeColumn(bt, at, bc, ac)
			}
		}
	}
}

func (d *differ) changeColumn(bt, at *physical.Table, bc, ac *physical.Column) {
	t, c := tq(at), physical.Quote(ac.Name)
	checkChanged := normCheck(bc) != normCheck(ac)
	if checkChanged && bc.Check != "" {
		name := physical.CheckName(bt.Name, bc.Name)
		if ac.Check != "" { // renamed with the table and column
			name = physical.CheckName(at.Name, ac.Name)
		}
		d.add("ALTER TABLE %s DROP CONSTRAINT %s", t, physical.Quote(name))
	}
	sameType := bc.Type == ac.Type || (bc.Enum != "" && bc.Enum == ac.Enum)
	if !sameType {
		d.p.destructive = true
		d.add("ALTER TABLE %s ALTER COLUMN %s TYPE %s USING %s", t, c, ac.Type, using(bc, ac))
	}
	if bc.NotNull != ac.NotNull {
		switch {
		case !ac.NotNull:
			d.add("ALTER TABLE %s ALTER COLUMN %s DROP NOT NULL", t, c)
		case d.deferNotNull(at, ac):
		default:
			d.add("ALTER TABLE %s ALTER COLUMN %s SET NOT NULL", t, c)
		}
	}
	if bc.Default != ac.Default {
		if ac.Default == "" {
			d.add("ALTER TABLE %s ALTER COLUMN %s DROP DEFAULT", t, c)
		} else {
			d.add("ALTER TABLE %s ALTER COLUMN %s SET DEFAULT %s", t, c, d.defaultSQL(ac.Default))
		}
	}
	if checkChanged && ac.Check != "" {
		d.add("ALTER TABLE %s ADD CONSTRAINT %s CHECK (%s)", t, physical.Quote(physical.CheckName(at.Name, ac.Name)), ac.Check)
	}
}

// using is the USING expression that converts a column to its new type.
func using(bc, ac *physical.Column) string {
	c := physical.Quote(ac.Name)
	switch {
	case bc.Type == "jsonb" && strings.HasSuffix(ac.Type, "[]"):
		return "ARRAY(SELECT jsonb_array_elements_text(" + c + "))::" + ac.Type
	case strings.HasSuffix(bc.Type, "[]") && ac.Type == "jsonb":
		return "to_jsonb(" + c + ")"
	case bc.Enum != "" || ac.Enum != "":
		return c + "::text::" + ac.Type
	}
	return c + "::" + ac.Type
}

// deferNotNull records a backfill for column c of t when the step has a
// value for it, and reports whether SET NOT NULL waits for it.
func (d *differ) deferNotNull(t *physical.Table, c *physical.Column) bool {
	v, ok := d.h.fill(t.Key, c.Key)
	if !ok {
		return false
	}
	d.fills = append(d.fills, fill{t: t, c: c, value: v, notNull: true})
	return true
}

// fillNullable records a backfill, with no SET NOT NULL after it, for a new
// nullable column the step's backfill gives a value for: a nullable leaf of
// a value object stored as columns.
func (d *differ) fillNullable(t *physical.Table, c *physical.Column) {
	if v, ok := d.h.fill(t.Key, c.Key); ok {
		d.fills = append(d.fills, fill{t: t, c: c, value: v})
	}
}

func (d *differ) dropColumns() {
	for _, bt := range d.b.Tables {
		at := d.a.Table(bt.Key)
		if at == nil {
			continue
		}
		for _, bc := range bt.Columns {
			if at.Column(bc.Key) == nil {
				if !d.moved(bt, at, bc) {
					d.p.destructive = true
				}
				d.add("ALTER TABLE %s DROP COLUMN %s", tq(at), physical.Quote(bc.Name))
			}
		}
	}
}

// dropTables drops the tables that go, a table referencing another one that
// goes first; tables that reference each other go in one statement.
func (d *differ) dropTables() {
	var gone []*physical.Table
	for _, bt := range d.b.Tables {
		if d.a.Table(bt.Key) == nil {
			gone = append(gone, bt)
		}
	}
	referenced := func(t *physical.Table) bool {
		for _, o := range gone {
			if o == t {
				continue
			}
			for _, fk := range o.ForeignKeys {
				if fk.RefTable == t.Key {
					return true
				}
			}
		}
		return false
	}
	if len(gone) > 0 {
		d.p.destructive = true
	}
	for len(gone) > 0 {
		pick := -1
		for i := len(gone) - 1; i >= 0; i-- {
			if !referenced(gone[i]) {
				pick = i
				break
			}
		}
		if pick < 0 {
			names := make([]string, len(gone))
			for i, t := range gone {
				names[i] = tq(t)
			}
			d.add("DROP TABLE %s", strings.Join(names, ", "))
			return
		}
		d.add("DROP TABLE %s", tq(gone[pick]))
		gone = slices.Delete(gone, pick, pick+1)
	}
}

func (d *differ) dropEnums() {
	for _, be := range d.b.Enums {
		if d.a.Enum(be.Key) == nil {
			d.p.destructive = true
			d.add("DROP TYPE %s", physical.QName(be.Schema, be.Name))
		}
	}
}

func (d *differ) addConstraints() {
	for _, at := range d.a.Tables {
		bt := d.b.Table(at.Key)
		for _, fk := range at.ForeignKeys {
			if bt != nil && findFK(bt, fk.Column) != nil && !d.droppedFK[fkKey(at.Key, fk.Column)] {
				continue
			}
			ref := d.a.Table(fk.RefTable)
			d.add("ALTER TABLE %s ADD CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s (%s) ON DELETE %s",
				tq(at), physical.Quote(fk.Name), colNames(at, []string{fk.Column}), tq(ref), physical.Quote("id"), fk.OnDelete)
		}
	}
	for _, at := range d.a.Tables {
		bt := d.b.Table(at.Key)
		if bt == nil {
			continue // created with the table
		}
		for _, u := range at.Uniques {
			if findUnique(bt, u.Columns) == nil {
				d.add("ALTER TABLE %s ADD CONSTRAINT %s UNIQUE (%s)", tq(at), physical.Quote(u.Name), colNames(at, u.Columns))
			}
		}
	}
	for _, at := range d.a.Tables {
		bt := d.b.Table(at.Key)
		for _, x := range at.Indexes {
			if bt != nil && findIndex(bt, x.Columns) != nil {
				continue
			}
			d.add("CREATE INDEX %s ON %s (%s)", physical.Quote(x.Name), tq(at), colNames(at, x.Columns))
		}
	}
}

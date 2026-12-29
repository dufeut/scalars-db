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
	from             origins     // before the step; its keys are the same unless the step renames, and then it drops nothing
	enumAdds         []Statement // ALTER TYPE ... ADD VALUE, in a segment of their own
	pre, batch, post []Statement
	droppedFK        map[string]bool // table key + "\x00" + fkID
	fills            []fill
	was              map[string]*writtenStatus // before the step, by the keys of after
	touched          map[string]bool           // table key + "\x00" + column key: columns whose values the step changes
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
// types, then new foreign keys and indexes, and the rules on a status that name
// what the step changed. A backfill splits the result into three segments:
// everything with the column nullable, the batches, then SET NOT NULL.
func (p *planner) diff(before, after *physical.Schema, h *hint) ([]Segment, error) {
	if p.origins == nil {
		p.origins, p.holding, p.first, p.dropped = originsOf(before), holdingOf(before), before, map[*physical.Column]bool{}
		p.written = writtenIn(before)
	}
	p.holding = p.holding.follow(h) // the keys of after, as in d.b
	d := &differ{p: p, b: h.remap(before), a: after, h: h, from: p.origins, droppedFK: map[string]bool{}, touched: map[string]bool{}, was: map[string]*writtenStatus{}}
	p.origins = p.origins.follow(h, after)
	p.last = after
	p.firsts, p.checks = d.follow(p.firsts), d.follow(p.checks)
	for key, w := range p.written {
		d.was[h.table(key)] = w
	}
	d.accessChanges()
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
	p.holding.keep(after)
	if err := d.backfills(); err != nil {
		return nil, err
	}
	d.outside()
	d.duplicates()
	d.firsts()
	d.keepStatus()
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

// rewrites records, when yes, that the last statement rewrites table t for
// column c.
func (d *differ) rewrites(yes bool, t *physical.Table, c *physical.Column) {
	if o := d.from[t.Key]; yes && o != nil {
		d.pre[len(d.pre)-1].Rewrites = &Rewrite{Table: o.name, Column: physical.Quote(c.Name)}
	}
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

// fkID says which foreign key of its table fk is, whatever its name and what
// it does on a delete.
func fkID(fk *physical.ForeignKey) string {
	return strings.Join(fk.Columns, "\x00") + "\x00\x00" + fk.RefTable + "\x00" + strings.Join(fk.RefColumns, "\x00")
}

// findFK is the foreign key of t that is the same as fk.
func findFK(t *physical.Table, fk *physical.ForeignKey) *physical.ForeignKey {
	for _, o := range t.ForeignKeys {
		if fkID(o) == fkID(fk) {
			return o
		}
	}
	return nil
}

// refOf is the foreign key of the column key of t: the workspace may be
// beside it.
func refOf(t *physical.Table, key string) *physical.ForeignKey {
	for _, fk := range t.ForeignKeys {
		if fk.Columns[len(fk.Columns)-1] == key {
			return fk
		}
	}
	return nil
}

// linkOf is refOf for a link to a model, not one to a person.
func linkOf(t *physical.Table, key string) *physical.ForeignKey {
	if fk := refOf(t, key); fk != nil && fk.RefTable != physical.MembersTable {
		return fk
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

// accessChanges records the tables whose access changes. They must be empty:
// nobody knows which workspace old rows would belong to, or who they were
// meant for. So nothing of them is lost. The rules they had go first, as they
// name a column that may go; the new ones come at the end of the revision.
func (d *differ) accessChanges() {
	for _, at := range d.a.Tables {
		bt := d.b.Table(at.Key)
		if bt == nil || bt.Access == at.Access {
			continue
		}
		delete(d.p.holding, at.Key)
		if o := d.p.origins[at.Key]; o != nil && !slices.Contains(d.p.empty, o.name) {
			d.p.empty = append(d.p.empty, o.name)
		}
		if d.p.origins[at.Key] != nil {
			// The app may have written since the run looked, in a backfill or
			// before a revision left partial was resumed.
			d.add("LOCK TABLE %s IN ACCESS EXCLUSIVE MODE", tq(bt))
			d.pre[len(d.pre)-1].MustBeEmpty = tq(bt)
		}
		if bt.Access != "" {
			for _, sql := range dropRules(bt) {
				d.add("%s", sql)
			}
			d.add("REVOKE ALL ON %s FROM PUBLIC, %s", tq(bt), physical.Quote(d.p.role))
		}
		switch {
		case bt.Access == "":
			d.add("ALTER TABLE %s ENABLE ROW LEVEL SECURITY", tq(bt))
		case at.Access == "":
			d.add("ALTER TABLE %s DISABLE ROW LEVEL SECURITY", tq(bt))
		}
	}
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
	removed := func(name string, before, after []string) error {
		for _, v := range before {
			if !slices.Contains(after, v) {
				return errs.New(errs.EnumValueRemoved, "enum %s: removing the value %q is not supported; migrate the rows by hand", name, v)
			}
		}
		return nil
	}
	for _, at := range d.a.Tables {
		bt := d.b.Table(at.Key)
		if bt == nil {
			continue
		}
		for _, ac := range at.Columns {
			if bc := bt.Column(ac.Key); bc != nil && bc.Values != nil && ac.Values != nil {
				if err := removed(tq(at)+"."+physical.Quote(ac.Name), bc.Values, ac.Values); err != nil {
					return err
				}
			}
		}
	}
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
		if err := removed(physical.QName(ae.Schema, ae.Name), be.Values, ae.Values); err != nil {
			return err
		}
		for _, v := range ae.Values {
			if !slices.Contains(be.Values, v) {
				d.enumAdds = append(d.enumAdds, Statement{SQL: fmt.Sprintf("ALTER TYPE %s ADD VALUE IF NOT EXISTS %s", physical.QName(be.Schema, be.Name), lit(v))})
			}
		}
	}
	return nil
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
		d.add("CREATE TABLE %s (\n  %s\n)", tq(at), d.tableBody(at))
		if at.Access != "" { // closed from the start, open only once it has its rules
			d.add("ALTER TABLE %s ENABLE ROW LEVEL SECURITY", tq(at))
		}
	}
}

// tableBody is the columns, primary key and uniques of a CREATE TABLE.
func (d *differ) tableBody(t *physical.Table) string {
	var lines []string
	for _, c := range t.Columns {
		lines = append(lines, d.columnDef(t, c, c.NotNull))
	}
	lines = append(lines, fmt.Sprintf("CONSTRAINT %s PRIMARY KEY (%s)", physical.Quote(physical.PrimaryKeyName(t.Name)), colNames(t, t.PrimaryKey)))
	for _, u := range t.Uniques {
		lines = append(lines, fmt.Sprintf("CONSTRAINT %s UNIQUE (%s)", physical.Quote(u.Name), colNames(t, u.Columns)))
	}
	return strings.Join(lines, ",\n  ")
}

// TempTable is the SQL that makes t, but for its foreign keys, as a temporary
// table of the same name: what Postgres then says of it is what a migrated
// table must look like.
func TempTable(t *physical.Table) string {
	d := &differ{p: &planner{}}
	own := *t
	own.Columns = nil
	for _, c := range t.Columns {
		c := *c
		c.Default += c.First // a column has one or the other
		own.Columns = append(own.Columns, &c)
	}
	t = &own
	name := "pg_temp." + physical.Quote(t.Name)
	s := fmt.Sprintf("CREATE TEMPORARY TABLE %s (\n  %s\n)", name, d.tableBody(t))
	for _, x := range t.Indexes {
		s += fmt.Sprintf(";\nCREATE INDEX %s ON %s (%s)", physical.Quote(x.Name), name, colNames(t, x.Columns))
	}
	return s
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
	if f := d.p.checks[colKey{at.Key, ac.Key}]; checkChanged && f != nil {
		f.over = true // an earlier step's, which is not written then
		delete(d.p.checks, colKey{at.Key, ac.Key})
	} else if checkChanged && bc.Check != "" {
		name := physical.CheckName(bt.Name, bc.Name)
		if ac.Check != "" { // renamed with the table and column
			name = physical.CheckName(at.Name, ac.Name)
		}
		d.add("ALTER TABLE %s DROP CONSTRAINT %s", t, physical.Quote(name))
	}
	sameType := bc.Type == ac.Type || (bc.Enum != "" && bc.Enum == ac.Enum)
	if !sameType {
		if d.p.holding.column(at.Key, ac.Key) {
			d.p.destructive = true
		}
		d.dropDefault(at, ac)
		d.add("ALTER TABLE %s ALTER COLUMN %s TYPE %s USING %s", t, c, ac.Type, using(bc, ac))
		d.convert(at, bc, ac)
		d.rewrites(d.p.cat.ChangeRewrites(bc.Type, ac.Type), at, ac)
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
		d.addCheck(at, ac)
	}
}

// using is the USING expression that converts a column to its new type.
func using(bc, ac *physical.Column) string {
	return convertSQL(physical.Quote(ac.Name), bc, ac)
}

func convertSQL(c string, bc, ac *physical.Column) string {
	switch {
	case bc.Type == "jsonb" && strings.HasSuffix(ac.Type, "[]"):
		return "ARRAY(SELECT pg_catalog.jsonb_array_elements_text(" + c + "))::" + ac.Type
	case strings.HasSuffix(bc.Type, "[]") && ac.Type == "jsonb":
		return "pg_catalog.to_jsonb(" + c + ")"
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

func (d *differ) addConstraints() {
	for _, at := range d.a.Tables {
		if bt := d.b.Table(at.Key); bt != nil && !slices.Equal(bt.PrimaryKey, at.PrimaryKey) {
			d.add("ALTER TABLE %s ADD CONSTRAINT %s PRIMARY KEY (%s)", tq(at), physical.Quote(physical.PrimaryKeyName(at.Name)), colNames(at, at.PrimaryKey))
		}
	}
	for _, at := range d.a.Tables {
		bt := d.b.Table(at.Key)
		for _, fk := range at.ForeignKeys {
			if bt != nil && findFK(bt, fk) != nil && !d.droppedFK[fkKey(at.Key, fkID(fk))] {
				continue
			}
			ref, cols := d.a.Target(fk)
			d.add("ALTER TABLE %s ADD CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s (%s) ON DELETE %s",
				tq(at), physical.Quote(fk.Name), colNames(at, fk.Columns), ref, strings.Join(cols, ", "), fk.OnDeleteSQL(at))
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

package sqlplan

import (
	"slices"

	"github.com/dufeut/scalars-db/internal/physical"
)

// renames renames tables (schema, then name), columns, constraints and
// indexes, then enum types, of objects whose key is on both sides.
func (d *differ) renames() {
	for _, at := range d.a.Tables {
		bt := d.b.Table(at.Key)
		if bt == nil {
			continue
		}
		cur := tq(bt)
		if bt.Schema != at.Schema {
			d.add("ALTER TABLE %s SET SCHEMA %s", cur, physical.Quote(schemaOf(at.Schema)))
			cur = physical.QName(schemaOf(at.Schema), bt.Name)
		}
		if bt.Name != at.Name {
			d.add("ALTER TABLE %s RENAME TO %s", cur, physical.Quote(at.Name))
		}
	}
	for _, at := range d.a.Tables {
		bt := d.b.Table(at.Key)
		if bt == nil {
			continue
		}
		for _, ac := range at.Columns {
			if bc := bt.Column(ac.Key); bc != nil && bc.Name != ac.Name {
				d.add("ALTER TABLE %s RENAME COLUMN %s TO %s", tq(at), physical.Quote(bc.Name), physical.Quote(ac.Name))
			}
		}
	}
	for _, at := range d.a.Tables {
		if bt := d.b.Table(at.Key); bt != nil {
			d.renameConstraints(bt, at)
		}
	}
	for _, ae := range d.a.Enums {
		be := d.b.Enum(ae.Key)
		if be == nil {
			continue
		}
		cur := physical.QName(be.Schema, be.Name)
		if be.Schema != ae.Schema {
			d.add("ALTER TYPE %s SET SCHEMA %s", cur, physical.Quote(schemaOf(ae.Schema)))
			cur = physical.QName(schemaOf(ae.Schema), be.Name)
		}
		if be.Name != ae.Name {
			d.add("ALTER TYPE %s RENAME TO %s", cur, physical.Quote(ae.Name))
		}
	}
}

// renameConstraints renames the primary key, checks, foreign keys and
// uniques, then the indexes, of a table that stays, whose names follow the
// table and column names.
func (d *differ) renameConstraints(bt, at *physical.Table) {
	rename := func(from, to string) {
		if from != to {
			d.add("ALTER TABLE %s RENAME CONSTRAINT %s TO %s", tq(at), physical.Quote(from), physical.Quote(to))
		}
	}
	rename(physical.PrimaryKeyName(bt.Name), physical.PrimaryKeyName(at.Name))
	for _, ac := range at.Columns {
		if bc := bt.Column(ac.Key); bc != nil && bc.Check != "" && ac.Check != "" {
			rename(physical.CheckName(bt.Name, bc.Name), physical.CheckName(at.Name, ac.Name))
		}
	}
	for _, afk := range at.ForeignKeys {
		if bfk := findFK(bt, afk.Column); bfk != nil && !d.droppedFK[fkKey(bt.Key, afk.Column)] {
			rename(bfk.Name, afk.Name)
		}
	}
	for _, au := range at.Uniques {
		if bu := findUnique(bt, au.Columns); bu != nil {
			rename(bu.Name, au.Name)
		}
	}
	for _, ax := range at.Indexes {
		if bx := findIndex(bt, ax.Columns); bx != nil && bx.Name != ax.Name {
			d.add("ALTER INDEX %s RENAME TO %s", physical.QName(at.Schema, bx.Name), physical.Quote(ax.Name))
		}
	}
}

// renameJSONKeys moves a renamed field's key in the rows of every jsonb
// column that embeds its value model, so the data keeps matching the model.
func (d *differ) renameJSONKeys() {
	for _, k := range d.h.keys {
		at := d.a.Table(k.table)
		if at == nil || at.Column(d.h.column(k.table, k.column)) == nil {
			continue
		}
		t, c := tq(at), physical.Quote(at.Column(d.h.column(k.table, k.column)).Name)
		if len(k.path) == 0 {
			d.add("UPDATE %s SET %s = (%s - %s) || jsonb_build_object(%s, %s -> %s) WHERE %s ? %s",
				t, c, c, lit(k.old), lit(k.new), c, lit(k.old), c, lit(k.old))
			continue
		}
		from := pathLit(append(slices.Clone(k.path), k.old))
		to := pathLit(append(slices.Clone(k.path), k.new))
		d.add("UPDATE %s SET %s = jsonb_set(%s #- %s, %s, %s #> %s) WHERE %s #> %s IS NOT NULL",
			t, c, c, from, to, c, from, c, from)
	}
}

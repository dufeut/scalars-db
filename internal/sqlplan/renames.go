package sqlplan

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/dufeut/scalars-db/internal/physical"
)

// rename is one object rename within a namespace; emit writes the statement.
type rename struct {
	from, to string
	emit     func(from, to string)
}

// ordered emits renames that share a namespace so that none targets a name
// another pending rename still holds (a_c to a_b_c while a_b_c becomes
// a_b_b_c): such a rename waits for the other. Renames that wait on each other
// in a cycle break it through a temporary name. Without such clashes the
// order is unchanged.
func ordered(rs []rename) {
	held := map[string]int{}
	var pending []rename
	for _, r := range rs {
		if r.from != r.to {
			pending = append(pending, r)
			held[r.from]++
		}
	}
	for n := 1; len(pending) > 0; {
		var next []rename
		for _, r := range pending {
			if held[r.to] > 0 {
				next = append(next, r)
				continue
			}
			r.emit(r.from, r.to)
			held[r.from]--
		}
		if len(next) == len(pending) {
			tmp := physical.Ident("scalars_tmp" + strconv.Itoa(n) + "_" + next[0].to)
			n++
			next[0].emit(next[0].from, tmp)
			held[next[0].from]--
			next[0].from = tmp
		}
		pending = next
	}
}

// renames renames tables (schema, then name), columns, constraints and
// indexes, then enum types, of objects whose key is on both sides.
func (d *differ) renames() {
	tables := map[string][]rename{} // by schema
	for _, at := range d.a.Tables {
		bt := d.b.Table(at.Key)
		if bt == nil {
			continue
		}
		qual := bt.Schema
		if bt.Schema != at.Schema {
			d.add("ALTER TABLE %s SET SCHEMA %s", tq(bt), physical.Quote(schemaOf(at.Schema)))
			qual = schemaOf(at.Schema)
		}
		schema := schemaOf(at.Schema)
		tables[schema] = append(tables[schema], rename{bt.Name, at.Name, func(from, to string) {
			d.add("ALTER TABLE %s RENAME TO %s", physical.QName(qual, from), physical.Quote(to))
		}})
	}
	d.inSchemaOrder(tables)
	for _, at := range d.a.Tables {
		bt := d.b.Table(at.Key)
		if bt == nil {
			continue
		}
		var cols []rename
		for _, ac := range at.Columns {
			if bc := bt.Column(ac.Key); bc != nil {
				cols = append(cols, rename{bc.Name, ac.Name, func(from, to string) {
					d.add("ALTER TABLE %s RENAME COLUMN %s TO %s", tq(at), physical.Quote(from), physical.Quote(to))
				}})
			}
		}
		ordered(cols)
	}
	constraints := map[string][]rename{} // by schema: index names are schema-wide
	for _, at := range d.a.Tables {
		if bt := d.b.Table(at.Key); bt != nil {
			schema := schemaOf(at.Schema)
			constraints[schema] = append(constraints[schema], d.constraintRenames(bt, at)...)
		}
	}
	d.inSchemaOrder(constraints)
	enums := map[string][]rename{}
	for _, ae := range d.a.Enums {
		be := d.b.Enum(ae.Key)
		if be == nil {
			continue
		}
		qual := be.Schema
		if be.Schema != ae.Schema {
			d.add("ALTER TYPE %s SET SCHEMA %s", physical.QName(be.Schema, be.Name), physical.Quote(schemaOf(ae.Schema)))
			qual = schemaOf(ae.Schema)
		}
		schema := schemaOf(ae.Schema)
		enums[schema] = append(enums[schema], rename{be.Name, ae.Name, func(from, to string) {
			d.add("ALTER TYPE %s RENAME TO %s", physical.QName(qual, from), physical.Quote(to))
		}})
	}
	d.inSchemaOrder(enums)
}

// inSchemaOrder runs ordered on each schema's renames, schemas in the order
// they first appear in the after schema's tables and enums.
func (d *differ) inSchemaOrder(by map[string][]rename) {
	done := map[string]bool{}
	run := func(schema string) {
		if !done[schema] {
			done[schema] = true
			ordered(by[schema])
		}
	}
	for _, t := range d.a.Tables {
		run(schemaOf(t.Schema))
	}
	for _, e := range d.a.Enums {
		run(schemaOf(e.Schema))
	}
}

// constraintRenames renames the primary key, checks, foreign keys and
// uniques, then the indexes, of a table that stays, whose names follow the
// table and column names.
func (d *differ) constraintRenames(bt, at *physical.Table) []rename {
	var out []rename
	add := func(from, to string) {
		out = append(out, rename{from, to, func(from, to string) {
			d.add("ALTER TABLE %s RENAME CONSTRAINT %s TO %s", tq(at), physical.Quote(from), physical.Quote(to))
		}})
	}
	if slices.Equal(bt.PrimaryKey, at.PrimaryKey) {
		add(physical.PrimaryKeyName(bt.Name), physical.PrimaryKeyName(at.Name))
	}
	for _, ac := range at.Columns {
		if bc := bt.Column(ac.Key); bc != nil && bc.Check != "" && ac.Check != "" {
			f := d.p.checks[colKey{at.Key, ac.Key}]
			out = append(out, rename{physical.CheckName(bt.Name, bc.Name), physical.CheckName(at.Name, ac.Name), func(from, to string) {
				d.add("ALTER TABLE %s RENAME CONSTRAINT %s TO %s", tq(at), physical.Quote(from), physical.Quote(to))
				d.pre[len(d.pre)-1].first = f // not there, when it is over
			}})
		}
	}
	for _, afk := range at.ForeignKeys {
		if bfk := findFK(bt, afk); bfk != nil && !d.droppedFK[fkKey(bt.Key, fkID(afk))] {
			add(bfk.Name, afk.Name)
		}
	}
	for _, au := range at.Uniques {
		if bu := findUnique(bt, au.Columns); bu != nil {
			add(bu.Name, au.Name)
		}
	}
	for _, ax := range at.Indexes {
		if bx := findIndex(bt, ax.Columns); bx != nil {
			out = append(out, rename{bx.Name, ax.Name, func(from, to string) {
				d.add("ALTER INDEX %s RENAME TO %s", physical.QName(at.Schema, from), physical.Quote(to))
			}})
		}
	}
	return out
}

// renameJSONKeys moves a renamed field's key in the rows of every jsonb
// column that embeds its embedded model, so the data keeps matching the model.
func (d *differ) renameJSONKeys() {
	for _, k := range d.h.keys {
		at := d.a.Table(k.table)
		if at == nil || at.Column(d.h.column(k.table, k.column)) == nil {
			continue
		}
		key := d.h.column(k.table, k.column)
		change := func(c string) (to, where string) {
			if len(k.path) == 0 {
				return fmt.Sprintf("(%s - %s) || pg_catalog.jsonb_build_object(%s, %s -> %s)", c, lit(k.old), lit(k.new), c, lit(k.old)), c + " ? " + lit(k.old)
			}
			from := pathLit(append(slices.Clone(k.path), k.old))
			return fmt.Sprintf("pg_catalog.jsonb_set(%s #- %s, %s, %s #> %s)", c, from, pathLit(append(slices.Clone(k.path), k.new)), c, from), c + " #> " + from + " IS NOT NULL"
		}
		c := physical.Quote(at.Column(key).Name)
		to, where := change(c)
		d.add("UPDATE %s SET %s = %s WHERE %s", tq(at), c, to, where)
		d.changedInside(at, key, change)
	}
}

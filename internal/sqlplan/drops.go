package sqlplan

import (
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/physical"
)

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
			afk := findFK(at, fk)
			if afk == nil || afk.OnDelete != fk.OnDelete || !slices.Equal(afk.SetNull, fk.SetNull) {
				d.add("ALTER TABLE %s DROP CONSTRAINT %s", tq(bt), physical.Quote(fk.Name))
				d.droppedFK[fkKey(bt.Key, fkID(fk))] = true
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
	// After every foreign key that references one.
	for _, bt := range d.b.Tables {
		if at := d.a.Table(bt.Key); at != nil && !slices.Equal(at.PrimaryKey, bt.PrimaryKey) {
			d.add("ALTER TABLE %s DROP CONSTRAINT %s", tq(bt), physical.Quote(physical.PrimaryKeyName(bt.Name)))
		}
	}
}

// lose records that column c of t, or all of t when c is nil, goes with its
// data. What the revision itself added is not recorded: it holds nothing yet.
func (d *differ) lose(t *physical.Table, c *physical.Column) {
	o := d.from[t.Key]
	if o == nil {
		return
	}
	l := Loss{Table: o.name}
	if c != nil {
		if l.Column = o.cols[c.Key]; l.Column == "" {
			return
		}
	}
	d.p.losses = append(d.p.losses, l)
}

func (d *differ) dropColumns() {
	for _, bt := range d.b.Tables {
		at := d.a.Table(bt.Key)
		if at == nil {
			continue
		}
		for _, bc := range bt.Columns {
			if at.Column(bc.Key) == nil {
				if bc.Key != physical.WorkspaceKey && !d.moved(bt, at, bc) {
					if d.p.holding.column(bt.Key, bc.Key) {
						d.p.destructive = true
					}
					d.lose(bt, bc)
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
	for _, t := range gone {
		if d.p.holding.table(t.Key) {
			d.p.destructive = true
		}
		d.lose(t, nil)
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
			if d.p.holding.enum(be.Key) {
				d.p.destructive = true
			}
			d.add("DROP TYPE %s", physical.QName(be.Schema, be.Name))
		}
	}
}

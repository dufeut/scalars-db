package sqlplan

import (
	"fmt"

	"github.com/dufeut/scalars-db/internal/physical"
)

// firstOf is a column's own default as it was before the revision, with the
// column itself; nil for a column the revision made. It asks for the column,
// not for the name: another may have it by now.
func (p *planner) firstOf(t *physical.Table, c *physical.Column) *physical.Column {
	o := p.origins[t.Key]
	if o == nil {
		return nil
	}
	for _, oc := range o.table.Columns {
		if o.cols[c.Key] == physical.Quote(oc.Name) {
			return oc
		}
	}
	return nil
}

// dropDefault takes c's default off before its type changes: Postgres refuses
// to convert most, and defaults writes it again.
func (d *differ) dropDefault(t *physical.Table, c *physical.Column) {
	if oc := d.p.firstOf(t, c); oc != nil && oc.First != "" && !d.p.dropped[oc] {
		d.add("ALTER TABLE %s ALTER COLUMN %s DROP DEFAULT", tq(t), physical.Quote(c.Name))
		d.p.dropped[oc] = true
	}
}

// defaults writes, at the end of a revision, the first values that changed:
// between two steps a field's type and its default may not fit, and no row is
// to get the default of a column that is only being added.
func (p *planner) defaults() []Statement {
	if p.last == nil {
		return nil
	}
	var out []Statement
	for _, t := range p.last.Tables {
		for _, c := range t.Columns {
			was := ""
			oc := p.firstOf(t, c)
			if oc != nil && !p.dropped[oc] {
				was = oc.First
			}
			sql := fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s ", tq(t), physical.Quote(c.Name))
			switch {
			case c.First == was:
			case c.First != "":
				out = append(out, Statement{SQL: sql + "SET DEFAULT " + c.First})
			default:
				out = append(out, Statement{SQL: sql + "DROP DEFAULT"})
			}
			// An enum's type may not exist yet; the models are checked for its values.
			if c.First != "" && c.Enum == "" && (c.First != was || normCheck(c) != normCheck(oc)) {
				p.probes = append(p.probes, defaultProbe(t, c))
			}
		}
	}
	return out
}

// end is what a revision ends with.
func (p *planner) end() Segment {
	return Segment{Statements: append(p.defaults(), p.rules()...)}
}

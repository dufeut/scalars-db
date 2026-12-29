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

// colKey is a column by the keys of its table and its own.
type colKey struct{ table, column string }

// first is the place of a default, or of a check, in the plan: that of the
// step that changed it, or the type of its column. Only the last one of a
// column is written, as a revision is judged at its end: between two steps a
// default may not fit, nor the rows a check. It is written there, not at the
// end of the revision, since the app goes on adding rows while the backfills
// of later steps run. over: a later step changed it.
type first struct{ over bool }

// follow moves the places that earlier steps noted to the keys that their
// columns have after this one.
func (d *differ) follow(was map[colKey]*first) map[colKey]*first {
	out := map[colKey]*first{}
	for k, f := range was {
		at := colKey{table: d.h.table(k.table)}
		at.column = d.h.column(at.table, k.column)
		if t := d.a.Table(at.table); t != nil && t.Column(at.column) != nil {
			out[at] = f
		} else {
			f.over = true
		}
	}
	return out
}

// addCheck writes the check of column c, unless a later step changes it.
func (d *differ) addCheck(t *physical.Table, c *physical.Column) {
	f := &first{}
	d.p.checks[colKey{t.Key, c.Key}] = f
	d.pre = append(d.pre, Statement{first: f, SQL: fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s CHECK (%s)", tq(t), physical.Quote(physical.CheckName(t.Name, c.Name)), c.Check)})
}

// firsts notes where the defaults of a step go.
func (d *differ) firsts() {
	for _, t := range d.a.Tables {
		bt := d.b.Table(t.Key)
		for _, c := range t.Columns {
			var bc *physical.Column
			if bt != nil {
				bc = bt.Column(c.Key)
			}
			if bc == nil && c.First == "" || bc != nil && bc.First == c.First && (c.First == "" || bc.Type == c.Type) {
				continue
			}
			k := colKey{t.Key, c.Key}
			if f := d.p.firsts[k]; f != nil {
				f.over = true
			}
			f := &first{}
			sql := fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s ", tq(t), physical.Quote(c.Name))
			if c.First == "" {
				sql += "DROP DEFAULT"
			} else {
				sql += "SET DEFAULT " + c.First
			}
			d.p.firsts[k] = f
			d.pre = append(d.pre, Statement{SQL: sql, first: f})
		}
	}
}

// defaults keeps, of the places that firsts noted, those where a default is to
// be written, and of those of the checks the last ones. It asks for each default that the revision brings or whose column it
// changes to be probed.
func (p *planner) defaults(segs []Segment) []Segment {
	if p.last == nil {
		return segs
	}
	for _, t := range p.last.Tables {
		for _, c := range t.Columns {
			was := ""
			oc := p.firstOf(t, c)
			if oc != nil && !p.dropped[oc] {
				was = oc.First
			}
			if f := p.firsts[colKey{t.Key, c.Key}]; f != nil && c.First == was {
				f.over = true // as it was before the revision
			}
			// An enum's type may not exist yet; the models are checked for its values. Nor
			// may the platform's function, which any text column takes.
			if c.First != "" && c.First != physical.SignedIn && c.Enum == "" && (c.First != was || normCheck(c) != normCheck(oc)) {
				p.probes = append(p.probes, defaultProbe(t, c))
			}
		}
	}
	var out []Segment
	for _, seg := range segs {
		kept := seg
		kept.Statements = nil
		for _, s := range seg.Statements {
			if s.first != nil {
				if s.first.over {
					continue
				}
				s.first = nil
			}
			kept.Statements = append(kept.Statements, s)
		}
		out = appendSegments(out, kept)
	}
	return out
}

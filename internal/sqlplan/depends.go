package sqlplan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/physical"
)

// The checks of fields that depend on others are judged at the end of a
// revision, like a table's other rules: in between, one field may have its new
// value and the other not yet. So those that the revision touches go first and
// come last, and nothing guards them meanwhile. The others stay.

// staysAs is the check of old, a table from before the revision, that d of t
// still is; nil when it must be written.
func (p *planner) staysAs(t *physical.Table, d *physical.Depend) *physical.Depend {
	o := p.origins[t.Key]
	if o == nil || tq(t) != o.name {
		return nil
	}
	i := slices.IndexFunc(o.table.Depends, func(was *physical.Depend) bool { return was.Name == d.Name && was.Check == d.Check })
	if i < 0 {
		return nil
	}
	for _, key := range d.Columns() {
		c := t.Column(key)
		was := p.firstOf(t, c)
		if was == nil || was.Name != c.Name || was.Type != c.Type || p.remade[c] || p.remade[was] || o.vals[key].sql != physical.Quote(c.Name) {
			return nil
		}
	}
	return o.table.Depends[i]
}

// dependsBefore drops those that go or are written again.
func (p *planner) dependsBefore() (out []Statement) {
	if p.first == nil {
		return nil
	}
	stay := map[*physical.Depend]bool{}
	for _, t := range p.last.Tables {
		for _, d := range t.Depends {
			if was := p.staysAs(t, d); was != nil {
				stay[was] = true
			}
		}
	}
	for _, t := range p.first.Tables {
		for _, d := range t.Depends {
			if !stay[d] {
				out = append(out, Statement{SQL: fmt.Sprintf("ALTER TABLE %s DROP CONSTRAINT %s", tq(t), physical.Quote(d.Name))})
			}
		}
	}
	return out
}

// dependsAfter writes those that aren't there, and has the rows counted that
// one of them would refuse.
func (p *planner) dependsAfter() (out []Statement) {
	if p.last == nil {
		return nil
	}
	for _, t := range p.last.Tables {
		for _, d := range t.Depends {
			if p.staysAs(t, d) != nil {
				continue
			}
			out = append(out, Statement{Depends: true, SQL: fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s CHECK (%s)", tq(t), physical.Quote(d.Name), d.Check)})
			if o := p.origins[t.Key]; o != nil {
				p.outside = append(p.outside, misfits(t, d, o))
			}
		}
	}
	return out
}

// misfits counts the rows that d would refuse, by the values that the
// revision itself leaves. As text, an enum that hasn't a value yet can be asked for it.
func misfits(t *physical.Table, d *physical.Depend, o *origin) Outside {
	out := Outside{Model: t.Key, Field: d.Field, Depends: true}
	from, name := "", map[string]string{}
	for i, key := range d.Columns() {
		v, ok := o.vals[key]
		if !ok || v.never {
			out.New = out.New || i == 0 && o.cols[key] == ""
			v = value{sql: "NULL"}
		}
		sql := v.sql
		for _, a := range v.args {
			out.Args = append(out.Args, a)
			sql = strings.Replace(sql, argMark, fmt.Sprintf("$%d", len(out.Args)), 1)
		}
		name[key] = fmt.Sprintf("v.c%d", i+1)
		if from != "" {
			from += ", "
		}
		from += fmt.Sprintf("(%s)::text AS c%d", sql, i+1)
	}
	out.SQL = fmt.Sprintf("SELECT count(*) FROM (SELECT %s FROM %s) v WHERE NOT (%s)", from, o.name, d.Fits(func(key string) string { return name[key] }))
	return out
}

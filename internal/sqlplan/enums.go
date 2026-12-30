package sqlplan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/physical"
)

// enumType is an enum type while the steps are planned. It only gets values
// until the end of the revision, as a revision is judged there: only then does
// shrink take out those that the models don't have.
type enumType struct {
	was    *physical.Enum // before the revision, nil for one that it makes
	values []string       // by now
}

// typeMark stands for the values of the n-th type that the revision makes: they
// are known at its end (made).
func typeMark(n int) string { return fmt.Sprintf("\x01%d\x01", n) }

// made gives each type that the revision makes all the values it gets in it. One
// added later couldn't be used in the same transaction on Postgres 16, and the
// step that makes the type may convert rows that have it already.
func (p *planner) made(segs []Segment) []Segment {
	for n, e := range p.newEnums {
		for _, seg := range segs {
			for i := range seg.Statements {
				seg.Statements[i].SQL = strings.Replace(seg.Statements[i].SQL, typeMark(n), enumValues(e.values), 1)
			}
		}
	}
	return segs
}

// oldEnum is the name of a type while the one that replaces it is made.
const oldEnum = "scalars_old_enum"

func enumValues(vs []string) string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = lit(v)
	}
	return strings.Join(out, ", ")
}

func enumsOf(s *physical.Schema) map[string]*enumType {
	out := map[string]*enumType{}
	for _, e := range s.Enums {
		out[e.Key] = &enumType{e, slices.Clone(e.Values)}
	}
	return out
}

// enums makes the new types, and adds the new values to those there are. On
// the way down a type from before gets them at the very start (grow).
func (d *differ) enums() {
	now := map[string]*enumType{}
	for key, e := range d.p.enums {
		if key = d.h.enumKey(key); d.a.Enum(key) != nil {
			now[key] = e
		}
	}
	d.p.enums = now
	for _, ae := range d.a.Enums {
		if d.b.Enum(ae.Key) == nil {
			d.add("CREATE TYPE %s AS ENUM (%s)", physical.QName(ae.Schema, ae.Name), typeMark(len(d.p.newEnums)))
			now[ae.Key] = &enumType{nil, slices.Clone(ae.Values)}
			d.p.newEnums = append(d.p.newEnums, now[ae.Key])
		}
	}
	for _, ae := range d.a.Enums {
		be, e := d.b.Enum(ae.Key), now[ae.Key]
		if be == nil {
			continue
		}
		for _, v := range ae.Values {
			if slices.Contains(e.values, v) {
				continue
			}
			e.values = append(e.values, v)
			if e.was == nil {
				continue // it is made with it
			}
			if d.p.down {
				d.p.grown[e.was.Key] = e.values
				continue
			}
			d.enumAdds = append(d.enumAdds, Statement{SQL: fmt.Sprintf("ALTER TYPE %s ADD VALUE IF NOT EXISTS %s", physical.QName(be.Schema, be.Name), lit(v))})
		}
	}
}

// grow starts a plan down: it makes the types that get values again, with the
// old and the new ones. A rollback is one transaction, and Postgres doesn't let
// it use a value that it added to a type, not even as a default. It does for a
// type that it made with them. The rules on a status are written again at once:
// a backfill may run them, and a connection that ran them before looks for the
// old type.
func (p *planner) grow() []Statement {
	var out []Statement
	if p.first == nil {
		return nil
	}
	for _, e := range p.first.Enums {
		if values := p.grown[e.Key]; values != nil {
			out = append(out, p.rebuild(p.first, e, values, tq)...)
		}
	}
	for _, t := range p.first.Tables {
		if !slices.ContainsFunc(t.Columns, func(c *physical.Column) bool { return p.remade[c] }) {
			continue
		}
		triggers := statusTriggers(p.first, t, StatusSchema)
		again := dropStatus(t, triggers)
		for _, g := range triggers {
			again = append(again, g.create...)
		}
		for _, sql := range again {
			out = append(out, Statement{SQL: sql})
		}
	}
	return out
}

// shrink ends a revision: it makes the types that have values the models don't
// again without them. Postgres can't take one out. A row that has such a value
// stops it; those there are before the revision are counted first.
func (p *planner) shrink() []Statement {
	if p.last == nil {
		return nil
	}
	name := func(t *physical.Table) string {
		if o := p.origins[t.Key]; o != nil {
			return o.name
		}
		return ""
	}
	var out []Statement
	for _, e := range p.last.Enums {
		if slices.ContainsFunc(p.enums[e.Key].values, func(v string) bool { return !slices.Contains(e.Values, v) }) {
			out = append(out, p.rebuild(p.last, e, e.Values, name)...)
		}
	}
	return out
}

// rebuild makes the type e of s again with these values, and converts its
// columns. was is the name of a table before the revision, "" for a new one.
func (p *planner) rebuild(s *physical.Schema, e *physical.Enum, values []string, was func(*physical.Table) string) []Statement {
	typ := physical.QName(e.Schema, e.Name)
	out := []Statement{
		{SQL: fmt.Sprintf("ALTER TYPE %s RENAME TO %s", typ, physical.Quote(oldEnum))},
		{SQL: fmt.Sprintf("CREATE TYPE %s AS ENUM (%s)", typ, enumValues(values))},
	}
	for _, t := range s.Tables {
		for _, c := range t.Columns {
			if c.Enum != e.Key {
				continue
			}
			col := physical.Quote(c.Name)
			alter := fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s ", tq(t), col)
			if c.First != "" { // Postgres doesn't convert it
				out = append(out, Statement{SQL: alter + "DROP DEFAULT"})
			}
			convert := Statement{SQL: alter + fmt.Sprintf("TYPE %s USING %s::text::%s", typ, col, typ), TakesOut: true}
			if name := was(t); name != "" {
				convert.Rewrites = &Rewrite{Table: name, Column: col}
			}
			out = append(out, convert)
			if c.First != "" {
				out = append(out, Statement{SQL: alter + "SET DEFAULT " + c.First})
			}
			p.remade[c] = true
		}
	}
	return append(out, Statement{SQL: "DROP TYPE " + physical.QName(e.Schema, oldEnum)})
}

// enumRows adds the counts of the rows that have a value which an enum type
// loses. Those of an enum kept as text are counted with its check.
func (p *planner) enumRows() {
	if p.last == nil {
		return
	}
	for _, t := range p.last.Tables {
		o := p.origins[t.Key]
		for _, c := range t.Columns {
			if c.Enum == "" || o == nil {
				continue
			}
			v := o.vals[c.Key]
			gone, filled := p.gone(t, c), p.filledOut(c, v)
			if len(gone)+len(filled) == 0 || v.never || v.sql == "" {
				continue
			}
			p.outside = append(p.outside, Outside{Model: t.Key, Field: c.Key, Args: v.args, Gone: gone, Filled: filled,
				SQL: fmt.Sprintf("SELECT count(*) FROM (SELECT %s AS c FROM %s) v WHERE (c::text = ANY (ARRAY[%s]::text[])) IS FALSE",
					numbered(v), o.name, enumValues(p.last.Enum(c.Enum).Values))})
		}
	}
}

// gone are the values that column c of t, an enum now and before the revision,
// had then and hasn't now.
func (p *planner) gone(t *physical.Table, c *physical.Column) (out []string) {
	oc := p.firstOf(t, c)
	if oc == nil {
		return nil
	}
	now := valuesOf(p.last, c)
	if now == nil {
		return nil
	}
	for _, v := range valuesOf(p.first, oc) {
		if !slices.Contains(now, v) {
			out = append(out, v)
		}
	}
	return out
}

// filledOut are the values that the revision's own backfills give the enum column
// c, whose rows then hold v, and that it hasn't at the end.
func (p *planner) filledOut(c *physical.Column, v value) (out []string) {
	now := valuesOf(p.last, c)
	if now == nil {
		return nil
	}
	for _, a := range v.args {
		if s, ok := a.(string); ok && !slices.Contains(now, s) && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// valuesOf are the values of an enum column of s, however it is kept.
func valuesOf(s *physical.Schema, c *physical.Column) []string {
	if e := s.Enum(c.Enum); e != nil {
		return e.Values
	}
	return c.Values
}

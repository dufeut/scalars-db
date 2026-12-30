package sqlplan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
)

// writtenStatus is what the database has of a table's rules on a status at some
// point of a revision.
type writtenStatus struct {
	rules    *models.StatusRules // those from before the revision, by the keys of now
	triggers []statusTrigger
	types    string // of the columns
}

func (w *writtenStatus) same(triggers []statusTrigger, types string) bool {
	return w.types == types && slices.EqualFunc(w.triggers, triggers, func(a, b statusTrigger) bool { return slices.Equal(a.create, b.create) })
}

// columnTypes tells a change of type: a function remembers the types that a
// connection saw, and fails for others until it is written again.
func columnTypes(t *physical.Table) string {
	var out []string
	for _, c := range t.Columns {
		out = append(out, c.Key+" "+c.Type)
	}
	return strings.Join(out, "\n")
}

// writtenIn is what a database at version s has.
func writtenIn(s *physical.Schema) map[string]*writtenStatus {
	out := map[string]*writtenStatus{}
	for _, t := range s.Tables {
		if triggers := statusTriggers(s, t, StatusSchema); len(triggers) > 0 {
			out[t.Key] = &writtenStatus{t.Status, triggers, columnTypes(t)}
		}
	}
	return out
}

// dropStatus drops the triggers of t, nil for a table that is gone, and their
// functions, which would stay.
func dropStatus(t *physical.Table, triggers []statusTrigger) []string {
	var out []string
	for _, g := range triggers {
		if t != nil {
			out = append(out, fmt.Sprintf("DROP TRIGGER %s ON %s", g.name, fullName(t)))
		}
		out = append(out, fmt.Sprintf("DROP FUNCTION %s()", g.function))
	}
	return out
}

// status ends a revision: it writes the rules on a status of each table where
// they aren't what the database has by now. All that go are dropped first, as
// two tables may have swapped their names.
func (p *planner) status() (out []Statement, dropSchema []string) {
	var drop, create []string
	had, has := len(writtenIn(p.first)) > 0, false
	for _, t := range p.last.Tables {
		triggers := statusTriggers(p.last, t, StatusSchema)
		has = has || len(triggers) > 0
		w := p.written[t.Key]
		if w != nil && w.same(triggers, w.types) && !p.typesRemade(t) {
			continue
		}
		if w != nil {
			drop = append(drop, dropStatus(t, w.triggers)...)
		}
		for _, g := range triggers {
			create = append(create, g.create...)
		}
	}
	schema := physical.Quote(StatusSchema)
	switch {
	case has && !had:
		create = append([]string{"CREATE SCHEMA IF NOT EXISTS " + schema, "REVOKE ALL ON SCHEMA " + schema + " FROM PUBLIC"}, create...)
	case had && !has:
		dropSchema = []string{"DROP SCHEMA " + schema} // last, as it isn't empty yet
	}
	for _, sql := range append(drop, create...) {
		out = append(out, Statement{SQL: sql})
	}
	return out, dropSchema
}

// typesRemade tells a type of a column that has its old name but is another
// one: see columnTypes.
func (p *planner) typesRemade(t *physical.Table) bool {
	return slices.ContainsFunc(t.Columns, func(c *physical.Column) bool { return p.remade[c] || p.remade[p.firstOf(t, c)] })
}

// keepStatus writes the rules that the tables had before the revision again
// where the step changes what their functions name: Postgres doesn't rename in
// them, so they would fail in the next backfill. It is those from before that
// go on until the end, and not those of the models after the step, which
// between two steps may not fit and so be fewer. What can't be said any more, as
// its column is gone, is left out.
func (d *differ) keepStatus() {
	var drop, create []string
	now := map[string]*writtenStatus{}
	for _, bt := range d.b.Tables {
		w := d.was[bt.Key]
		if w == nil {
			continue
		}
		at := d.a.Table(bt.Key)
		if at == nil {
			drop = append(drop, dropStatus(nil, w.triggers)...)
			continue
		}
		// Without what the revision added: nobody may write that yet.
		old := *at
		old.Columns = nil
		for _, c := range at.Columns {
			if d.p.had(at, c.Key) {
				old.Columns = append(old.Columns, c)
			}
		}
		old.Status = d.followStatus(bt, &old, w.rules)
		next := &writtenStatus{old.Status, triggersAt(d.a, &old, StatusSchema, d.p.hadLinked, d.p.firstKey), columnTypes(&old)}
		now[at.Key] = next
		if w.same(next.triggers, next.types) {
			continue
		}
		drop = append(drop, dropStatus(at, w.triggers)...)
		for _, g := range next.triggers {
			create = append(create, g.create...)
		}
	}
	d.p.written = now
	for _, sql := range append(drop, create...) {
		d.add("%s", sql)
	}
}

// had reports whether column key of t is one from before the revision.
func (p *planner) had(t *physical.Table, key string) bool {
	o := p.origins[t.Key]
	return o != nil && o.cols[key] != ""
}

// isTime: a since of a field that is something else by now can't be filled in.
func (p *planner) isTime(c *physical.Column) bool {
	t, ok := p.cat.Lookup("date_time")
	return ok && (c.Type == t.PG.Type || c.Type == t.PG.Domain)
}

// followStatus is the rules of a table by the names after the step, without
// those that can't be said with the columns from before that are left. bt is
// the table before the step, with the keys of after.
func (d *differ) followStatus(bt, at *physical.Table, was *models.StatusRules) *models.StatusRules {
	if was == nil { // it only has links
		return nil
	}
	out := &models.StatusRules{Never: was.Never}
	column := func(t *physical.Table, key string) (string, bool) {
		key = d.h.column(t.Key, key)
		return key, d.p.had(t, key)
	}
	for _, s := range was.Since {
		field, ok := column(at, s.Field)
		status, there := column(at, s.Status)
		if ok && there && d.p.isTime(at.Column(field)) {
			out.Since = append(out.Since, models.Since{Field: field, Status: status, Values: s.Values})
		}
	}
	for _, l := range was.Last {
		field, ok := column(at, l.Field)
		c := at.Column(field)
		if !ok || l.Who && (at.Access != models.AccessWorkspace || c.Type != "text") || !l.Who && !d.p.isTime(c) {
			continue
		}
		next := models.LastChange{Field: field, Who: l.Who}
		for _, k := range l.Fields {
			if k, ok := column(at, k); ok {
				next.Fields = append(next.Fields, k)
			}
		}
		out.Last = append(out.Last, next)
	}
	if at.Access != models.AccessWorkspace || at.Column(physical.WorkspaceKey) == nil {
		return out // nobody is bound by the others
	}
	follow := func(list []models.Condition) (kept []models.Condition) {
		for _, c := range list {
			from := bt // the table that has the link
			prefix, link := "", c.Link
			if bt.Key != bt.Model {
				from = d.b.Table(bt.Model)
				prefix, link, _ = strings.Cut(link, ".")
			}
			if link != "" {
				var ok bool
				if link, ok = column(from, link); !ok {
					continue
				}
			}
			c.Link = strings.Trim(prefix+"."+link, ".")
			of := statusOwner(d.a, at, c.Link)
			if of == nil {
				continue
			}
			if c.Others { // not a field of that name
				if d.p.had(of, physical.AuthorKey) {
					kept = append(kept, c)
				}
				continue
			}
			var ok bool
			if c.Field, ok = column(of, c.Field); ok {
				kept = append(kept, c)
			}
		}
		return kept
	}
	out.Add, out.Change, out.Delete = follow(was.Add), follow(was.Change), follow(was.Delete)
	for field, moves := range was.Moves {
		if key, ok := column(at, field); ok {
			if out.Moves == nil {
				out.Moves = map[string]map[string][]string{}
			}
			out.Moves[key] = moves
		}
	}
	// through is a link, the table that it leads to and a field there; nil when
	// one of them is gone.
	through := func(link, field string) (string, *physical.Table, string) {
		link, ok := column(at, link)
		of := statusOwner(d.a, at, link)
		if !ok || of == nil {
			return "", nil, ""
		}
		if field, ok = column(of, field); !ok {
			return "", nil, ""
		}
		return link, of, field
	}
	if was.Then != nil {
		link, of, status := through(was.Then.Link, was.Then.Status)
		if from, ok := column(at, was.Then.From); ok && of != nil && of.Access == models.AccessWorkspace {
			out.Then = &models.Then{Link: link, Status: status, From: from}
		}
	}
	for _, m := range was.Matches {
		link, of, there := through(m.Link, m.Of)
		if field, ok := column(at, m.Field); ok && of != nil {
			out.Matches = append(out.Matches, models.Match{Field: field, Link: link, Of: there})
		}
	}
	for _, n := range was.Needs {
		n.Below = d.h.table(n.Below)
		below := d.a.Table(n.Below)
		status, ok := column(at, n.Status)
		if !ok || below == nil {
			continue
		}
		link, ok := column(below, n.Link)
		field, there := column(below, n.Field)
		if fk := linkOf(below, link); ok && there && fk != nil && fk.RefTable == at.Key {
			n.Status, n.Link, n.Field = status, link, field
			out.Needs = append(out.Needs, n)
		}
	}
	return out
}

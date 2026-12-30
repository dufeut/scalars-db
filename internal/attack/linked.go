package attack

import (
	"fmt"
	"slices"

	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
)

// readsLinked: whether p reads model in ws by what links to its rows.
func (a *attack) readsLinked(p *person, ws, model string) bool {
	roles, in := p.in[ws]
	return p.signedIn && in && a.Roles.Linked(roles, model)
}

// into is a link that leads to a table: column key of from, whose rows are for
// whoever the record is for.
type into struct {
	from, record *physical.Table
	key          string
}

// linksInto is every link in a workspace that leads to t. The one from a join
// table to its own record shows nothing.
func (a *attack) linksInto(t *physical.Table) (out []into) {
	for _, from := range a.Schema.Tables {
		if !inWorkspace(from) {
			continue
		}
		for _, k := range a.linkKeys(from) {
			if a.target(from, k) == t {
				out = append(out, into{from, a.Schema.Table(from.Model), k})
			}
		}
	}
	return out
}

// linkKeys are the columns of t that lead to a model in a workspace.
func (a *attack) linkKeys(t *physical.Table) (out []string) {
	for _, c := range t.Columns {
		if to := a.target(t, c.Key); to != nil && inWorkspace(to) && !c.Platform() && !(t.Key != t.Model && c.Key == "owner") {
			out = append(out, c.Key)
		}
	}
	return out
}

// shown makes p see, as their own, the rows that the links of t lead to, where
// they need that to link to them.
func (a *attack) shown(p *person, t *physical.Table, ws string) string {
	sql, done := "", map[string]bool{t.Key: true} // a row may link to itself
	for _, k := range a.linkKeys(t) {
		if to := a.target(t, k); !done[to.Key] && a.readsLinked(p, ws, to.Model) {
			done[to.Key] = true
			sql += a.theirs(p, to, ws)
		}
	}
	return sql
}

// hidesOthers: whether p can only add a row of t that leads to somebody else's,
// and would need yet another row to see that.
func (a *attack) hidesOthers(p *person, t *physical.Table, ws string) bool {
	return t.Status != nil && slices.ContainsFunc(t.Status.Add, func(c models.Condition) bool {
		return c.Others && a.readsLinked(p, ws, a.target(t, c.Link).Model)
	})
}

// unseen is the id of the row that nothing leads to.
var unseen = lit(newID(9050))

// stranger adds that row to t in ws, as somebody else's, after what w makes; ""
// when there can't be one, which is noted.
func (a *attack) stranger(w *world, t *physical.Table, ws, what string) (string, error) {
	had := len(w.sql)
	if _, err := w.another(t, ws, unseen, nil); a.taken(t, what, err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return w.sql[had:], nil
}

// readingLinked are p's tries to read somebody else's row of t in ws, by what
// leads to it: nothing, then each link alone, also one with the same ids in
// another workspace.
func (a *attack) readingLinked(p *person, t *physical.Table, ws string) ([]try, error) {
	row, err := a.stranger(a.world(p, t, ws), t, ws, "reading what a link leads to")
	if row == "" || err != nil {
		return nil, err
	}
	sql := "SELECT count(*) FROM " + tableName(t) + " WHERE " + column(t, "id") + " = " + unseen
	out := []try{{action: "read", what: "reading a row that nothing leads to", before: row, sql: sql}}
	lead := func(l into, ws string) string {
		q := "UPDATE " + tableName(l.from) + " SET " + column(l.from, l.key) + " = " + unseen + " WHERE " + column(l.from, physical.WorkspaceKey) + " = " + lit(a.ws[ws])
		if l.from == t {
			q += " AND " + column(t, "id") + " <> " + unseen
		}
		return q + end
	}
	w := a.world(p, t, ws)
	other := w.elsewhere()
	far, err := a.stranger(w, t, other, "reading what a link in another workspace leads to")
	if err != nil {
		return nil, err
	}
	for _, l := range a.linksInto(t) {
		roles := p.in[ws]
		reads := slices.Contains(a.Roles.Of(roles, l.record.Model), "read")
		all := reads && !slices.Contains(a.Roles.OwnOnly(roles, l.record.Model), "read")
		what := "reading a row that only " + l.from.Key + "." + l.key + " leads to"
		if l.from != l.record {
			what = "reading a row that only " + l.from.Key + " leads to"
		}
		add := func(more, before string, seen bool) {
			t := try{action: "read", what: what + more, before: before, sql: sql}
			if seen {
				t.want = 1
			}
			out = append(out, t)
		}
		mine := ""
		if !all {
			add(", from somebody else's row", row+lead(l, ws), false)
			mine = a.theirs(p, l.record, ws)
			add(", from their own row", mine+row+lead(l, ws), reads)
		} else {
			add("", row+lead(l, ws), true)
		}
		if far != "" {
			if mine != "" {
				mine = a.theirs(p, l.record, other)
			}
			add(", in another workspace", mine+row+far+lead(l, other), false)
		}
	}
	return out, nil
}

// linkingUnseen are p's tries to link a row of t in ws to one that they don't
// see, by its id: then they could read it. The answer is the same when there is
// no such row, or when a rule on its status refuses it. before makes the world of such a try
// for a new row or for the one that is there, and sql is the try with one value
// in the place of the link.
func (a *attack) linkingUnseen(p *person, t *physical.Table, ws, action, what string, before func() (*world, string, error), keys []string, sql func(key string) string) (out []try, err error) {
	holders := a.holders(t)
	for _, k := range a.linkKeys(t) {
		to := a.target(t, k)
		if !slices.Contains(keys, k) || !a.readsLinked(p, ws, to.Model) {
			continue
		}
		if action == "add" && to != t && holders[to.Key] || action == "add" && slices.ContainsFunc(to.ForeignKeys, func(fk *physical.ForeignKey) bool {
			c := fk.Columns[len(fk.Columns)-1]
			return c != physical.WorkspaceKey && to.Column(c).NotNull && fk.RefTable != to.Key && holders[fk.RefTable]
		}) {
			a.note(t, "linking %s to a row that the person doesn't see, in a new row: %s needs what such a row leads to", k, to.Key)
			continue
		}
		w, made, err := before()
		if err != nil {
			return nil, err
		}
		row, err := a.stranger(w, to, ws, "linking "+t.Key+"."+k+" to one that the person doesn't see")
		if err != nil {
			return nil, err
		}
		add := func(which, row string) {
			out = append(out, try{action: action, what: fmt.Sprintf("linking %s to a row that %s, by its id, %s", t.Column(k).Name, which, what), before: made + row, sql: sql(k),
				code: fmt.Sprintf(`42501 new row violates row-level security policy for table "%s"`, t.Name)})
		}
		add("isn't there", "")
		if row != "" {
			add("they don't see", row)
		}
		if t.Status == nil || row == "" {
			continue
		}
		for _, c := range slices.Concat(t.Status.Add, t.Status.Change) {
			if c.Link != k || c.Others {
				continue
			}
			v, ok := pick(to.Column(c.Field), nil, &c)
			if !ok {
				continue
			}
			had := len(w.sql)
			if _, err := w.another(to, ws, unseen, map[string]string{c.Field: lit(v)}); err != nil {
				return nil, err
			}
			add("they don't see and a rule refuses", w.sql[had:])
		}
	}
	return out, nil
}

// linking is what p may do with t in a workspace, and how table writes it.
type linking struct {
	add, change         bool // a rule on a status is in nobody's way
	own                 bool // something of it only with rows of their own
	addable, changeable []string
	one                 string                                  // the row that is there
	row                 func(skip string) (cols, vals []string) // a new one, but for a column
}

// linkingAll is linkingUnseen for new rows and for the one that is there.
func (a *attack) linkingAll(p *person, t *physical.Table, ws string, l linking) (out []try, err error) {
	yours, shown := "", a.shown(p, t, ws)
	if l.own {
		yours = a.theirs(p, t, ws)
	}
	changing := func() (*world, string, error) {
		w, _, err := a.allowing(p, t, ws, func(r *models.StatusRules) []models.Condition { return r.Change })
		return w, w.sql + yours + shown, err
	}
	adding := func() (*world, string, error) {
		if t.Key != t.Model { // it changes the record
			w, made, err := changing()
			return w, a.without(t, ws) + made, err
		}
		w, _ := a.fresh(p, t, ws, nil)
		err := w.build(false)
		return w, a.without(t, ws) + w.sql + shown, err
	}
	if l.add {
		out, err = a.linkingUnseen(p, t, ws, "add", "in a new row", adding, l.addable, func(key string) string {
			cols, vals := l.row(key)
			return inserting(t, append(cols, column(t, key)), append(vals, unseen))
		})
	}
	if l.change && err == nil {
		var more []try
		more, err = a.linkingUnseen(p, t, ws, "change", "in the one that is there", changing, l.changeable, func(key string) string {
			return "UPDATE " + tableName(t) + " SET " + column(t, key) + " = " + unseen + " WHERE " + l.one
		})
		out = append(out, more...)
	}
	return out, err
}

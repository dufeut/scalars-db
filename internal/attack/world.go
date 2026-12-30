package attack

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
)

// world is what a try finds: the row of a workspace, or the one about to be
// added, and the rows that it links to, each in a status of one's choice. The
// owner makes it, whom no rule binds.
type world struct {
	a   *attack
	p   *person // who tries
	t   *physical.Table
	ws  string
	row map[string]string // by column key, as SQL: what isn't as in attack.own
	sql string            // makes the rows that links lead to, and with place the row

	links  []string                       // those whose row must be of some kind
	states map[string]map[string]string   // by link: columns of that row, as SQL
	twins  map[string]map[string]string   // the same for a row with its id in another workspace
	used   map[string]bool                // tables whose own row a link leads to
	there  map[string][]map[string]string // rows by table and workspace, as sql leaves them; the first is attack.own
	next   map[string]string              // what the try sets in the row, or may
	gone   bool                           // the row that was there is deleted first, for the one that is added
	ids    int
	added  map[string]bool // tables that sql adds a row to in ws
	crowd  bool            // there are more rows of t in ws
	wide   bool            // sql changes something outside ws
}

func (a *attack) world(p *person, t *physical.Table, ws string) *world {
	return &world{a: a, p: p, t: t, ws: ws, row: map[string]string{}, states: map[string]map[string]string{}, twins: map[string]map[string]string{},
		used: map[string]bool{}, there: map[string][]map[string]string{}, added: map[string]bool{}}
}

// statuses are the values of an enum or a boolean; with access rules an enum is a text.
func statuses(c *physical.Column) []string {
	if len(c.Values) > 0 {
		return c.Values
	}
	return []string{"true", "false"}
}

// pick is a value for which every one of conditions on a field holds, but not
// broken, which may be one of them.
func pick(c *physical.Column, conditions []models.Condition, broken *models.Condition) (string, bool) {
	for _, v := range statuses(c) {
		if broken != nil && slices.Contains(broken.Values, v) {
			continue
		}
		if !slices.ContainsFunc(conditions, func(x models.Condition) bool { return !same(x, broken) && !slices.Contains(x.Values, v) }) {
			return v, true
		}
	}
	return "", false
}

func same(c models.Condition, with *models.Condition) bool {
	return with != nil && c.Link == with.Link && c.Field == with.Field && c.Others == with.Others && slices.Equal(c.Values, with.Values)
}

// on is the conditions of a list on one field.
func on(list []models.Condition, link, field string) (out []models.Condition) {
	for _, c := range list {
		if c.Link == link && c.Field == field && !c.Others {
			out = append(out, c)
		}
	}
	return out
}

// set says what a column of the row that link leads to must be; "" is the row itself.
func (w *world) set(link, key, sql string) {
	if link == "" {
		w.row[key] = sql
		return
	}
	w.to(link)
	w.states[link][key] = sql
}

// to gives link a row of its own.
func (w *world) to(link string) {
	if w.states[link] == nil {
		w.links = append(w.links, link)
		w.states[link], w.twins[link] = map[string]string{}, map[string]string{}
	}
}

func (w *world) of(link string) *physical.Table {
	if link == "" {
		return w.t
	}
	return w.a.target(w.t, link)
}

// hold makes every condition of list hold but broken, nil for none. It is false
// when no value does that.
func (w *world) hold(list []models.Condition, broken *models.Condition) bool {
	for _, c := range list {
		of := w.of(c.Link)
		if c.Others {
			if same(c, broken) {
				w.set(c.Link, physical.AuthorKey, lit(w.p.id))
			}
			w.to(c.Link)
			w.twins[c.Link][physical.AuthorKey] = lit(w.p.id)
			continue
		}
		not := broken
		if not != nil && (not.Link != c.Link || not.Field != c.Field || not.Others) {
			not = nil
		}
		all := on(list, c.Link, c.Field)
		v, ok := pick(of.Column(c.Field), all, not)
		if !ok {
			return false
		}
		w.set(c.Link, c.Field, lit(v))
		if c.Link != "" {
			if v, ok := pick(of.Column(c.Field), nil, &c); ok {
				w.twins[c.Link][c.Field] = lit(v)
			}
		}
	}
	return true
}

// alone is list for a world without more rows of the table: a link to it is
// left empty, or leads to the row itself.
func (w *world) alone(list []models.Condition) (out []models.Condition) {
	for _, c := range list {
		if c.Link != "" && w.of(c.Link) == w.t {
			if !w.t.Column(c.Link).NotNull {
				w.row[c.Link] = "NULL"
				continue
			}
			c.Link = ""
		}
		out = append(out, c)
	}
	return out
}

func (w *world) add(sql string) { w.sql += sql + end }

// build makes the rows that links lead to. With twins, another workspace has
// rows with the same ids, for which nothing holds: whoever looks for an id alone
// finds them.
func (w *world) build(twins bool) error {
	for _, link := range w.links {
		of, state := w.of(link), w.states[link]
		var id string
		if of != w.t && !w.used[of.Key] {
			w.used[of.Key] = true
			id = lit(w.a.ids[of.Key+w.ws])
			if len(state) > 0 {
				w.update(of, w.ws, id, state)
			}
		} else {
			var err error
			if id, err = w.another(of, w.ws, "", state); err != nil {
				if id = w.like(of, state); id == "" {
					return err
				}
			}
		}
		w.row[link] = id
		if twins && inWorkspace(of) && len(w.twins[link]) > 0 && w.find(of, w.elsewhere(), id) == nil {
			if _, err := w.another(of, w.elsewhere(), id, w.twins[link]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *world) elsewhere() string {
	if w.ws == b1 {
		return a1
	}
	return b1
}

// emptied is sql with gone, which deletes rows that hold those of t. It comes
// last: a trigger of the author's binds the owner too, and may let a row reach a
// status only while it has rows below. Rows that sql adds must stay, though.
func (w *world) emptied(gone string) string {
	for key := range w.a.holders(w.t) {
		if w.added[key] {
			return gone + w.sql
		}
	}
	return w.sql + gone
}

// place makes the row that is there as it should be.
func (w *world) place() {
	if len(w.row) > 0 {
		w.update(w.t, w.ws, lit(w.a.ids[w.t.Key+w.ws]), w.row)
	}
}

func (w *world) update(t *physical.Table, ws, id string, state map[string]string) {
	var set []string
	for _, c := range t.Columns {
		if v, ok := state[c.Key]; ok {
			set = append(set, physical.Quote(c.Name)+" = "+v)
		}
	}
	where := column(t, "id") + " = " + id
	if inWorkspace(t) {
		where += " AND " + column(t, physical.WorkspaceKey) + " = " + lit(w.a.ws[ws])
	}
	w.wide = w.wide || ws != w.ws || !inWorkspace(t)
	if row := w.find(t, ws, id); row != nil {
		maps.Copy(row, state)
	}
	w.add("UPDATE " + tableName(t) + " SET " + strings.Join(set, ", ") + " WHERE " + where)
}

func (w *world) key(t *physical.Table, ws string) string {
	if !inWorkspace(t) {
		return t.Key
	}
	return t.Key + ws
}

// rows are those of t in ws, each by column key.
func (w *world) rows(t *physical.Table, ws string) []map[string]string {
	key := w.key(t, ws)
	if w.there[key] == nil {
		row := map[string]string{}
		for _, c := range t.Columns {
			row[c.Key] = w.a.own(t, c.Key, ws)
		}
		w.there[key] = []map[string]string{row}
	}
	return w.there[key]
}

func (w *world) find(t *physical.Table, ws, id string) map[string]string {
	for _, row := range w.rows(t, ws) {
		if row["id"] == id {
			return row
		}
	}
	return nil
}

// like is the id of a row of t that a link leads to and that is as state wants
// it, "" for none: two links may lead to the same row.
func (w *world) like(t *physical.Table, state map[string]string) string {
	for _, row := range w.rows(t, w.ws) {
		fits := slices.Contains(slices.Collect(maps.Values(w.row)), row["id"])
		for k, v := range state {
			fits = fits && row[k] == v
		}
		if fits {
			return row["id"]
		}
	}
	return ""
}

func (w *world) newID() string {
	w.ids++
	return lit(newID(9100 + w.ids))
}

// taken is why a try isn't made: the rows for it would have the same in what is
// unique. Others may do, as attack doesn't look for every way.
type taken struct {
	t *physical.Table
	u *physical.Unique
}

func (e *taken) Error() string {
	var names []string
	for _, k := range e.u.Columns {
		if k != physical.WorkspaceKey {
			names = append(names, e.t.Column(k).Key)
		}
	}
	return "attack found no rows for it: two of " + e.t.Key + " would have the same " + strings.Join(names, ", ")
}

// taken: whether err is that; then it is noted that what isn't tried.
func (a *attack) taken(t *physical.Table, what string, err error) bool {
	var e *taken
	if !errors.As(err, &e) {
		return false
	}
	a.note(t, "%s: %s", what, e)
	return true
}

// another makes one more row of t in ws, with these columns, and is its id: the
// given one, or a new one for "". What is unique differs from the other rows.
func (w *world) another(t *physical.Table, ws, id string, state map[string]string) (string, error) {
	a := w.a
	if id == "" {
		id = w.newID()
	}
	row := map[string]string{}
	for _, c := range t.Columns {
		v, given := state[c.Key]
		ref := a.target(t, c.Key)
		switch {
		case given:
		case c.Key == "id" || ref == t && c.NotNull:
			v = id
		case !c.NotNull && a.isLink(t, c.Key):
			v = "NULL"
		default:
			v = a.own(t, c.Key, ws)
		}
		row[c.Key] = v
	}
	varied := map[string]bool{"id": true, physical.WorkspaceKey: true}
	for k := range state {
		varied[k] = true
	}
	for i := range t.Uniques {
		if err := w.vary(t, t.Uniques[:i+1], ws, row, varied); err != nil {
			return "", err
		}
	}
	w.there[w.key(t, ws)] = append(w.rows(t, ws), row)
	var cols, vals []string
	for _, c := range t.Columns {
		cols, vals = append(cols, physical.Quote(c.Name)), append(vals, row[c.Key])
	}
	w.add("INSERT INTO " + tableName(t) + " (" + strings.Join(cols, ", ") + ") VALUES (" + strings.Join(vals, ", ") + ")")
	w.crowd = w.crowd || t == w.t && ws == w.ws
	w.added[t.Key] = w.added[t.Key] || ws == w.ws
	w.wide = w.wide || ws != w.ws || !inWorkspace(t)
	return id, nil
}

// alike: whether two rows can't both be there. Empty ones are never the same.
func alike(u *physical.Unique, a, b map[string]string) bool {
	return !slices.ContainsFunc(u.Columns, func(k string) bool { return a[k] != b[k] || a[k] == "NULL" })
}

// clash is a row of t in ws that has the same as row in every column of one of
// uniques, nil for none. The row that is tried counts as it is, as place makes
// it and as the try leaves it.
func (w *world) clash(t *physical.Table, uniques []*physical.Unique, ws string, row map[string]string) map[string]string {
	for i, r := range w.rows(t, ws) {
		as := []map[string]string{r}
		if i == 0 && w.key(t, ws) == w.key(w.t, w.ws) {
			placed := maps.Clone(r)
			maps.Copy(placed, w.row)
			then := maps.Clone(placed)
			maps.Copy(then, w.next)
			as = append(as, placed, then)
			if w.gone {
				as = as[1:]
			}
		}
		for _, r := range as {
			for _, u := range uniques {
				if alike(u, row, r) {
					return w.rows(t, ws)[i]
				}
			}
		}
	}
	return nil
}

// vary makes the last of uniques differ from the rows that are there, in a
// column that isn't varied yet, and leaves the ones before it so.
func (w *world) vary(t *physical.Table, uniques []*physical.Unique, ws string, row map[string]string, varied map[string]bool) error {
	if w.clash(t, uniques, ws, row) == nil {
		return nil
	}
	u := uniques[len(uniques)-1]
	free := slices.DeleteFunc(slices.Clone(u.Columns), func(k string) bool { return varied[k] })
	set := func(k, v string) bool {
		old := row[k]
		row[k] = v
		if w.clash(t, uniques, ws, row) != nil {
			row[k] = old
			return false
		}
		varied[k] = true
		return true
	}
	for _, k := range free {
		for _, v := range slices.Backward(w.a.more[t.Key][k]) { // a try takes the first
			if set(k, v) {
				return nil
			}
		}
	}
	for _, k := range free {
		if !t.Column(k).NotNull && set(k, "NULL") {
			return nil
		}
	}
	for _, k := range free {
		if ref := w.a.target(t, k); ref != nil {
			id, err := w.another(ref, ws, "", nil)
			if err != nil {
				return err
			}
			if set(k, id) {
				return nil
			}
		} else if w.a.isLink(t, k) && set(k, w.member(ws)) {
			return nil
		}
	}
	if w.yields(t, ws, row) {
		return nil
	}
	for _, k := range free {
		if c := t.Column(k); len(c.Values) == 0 && c.Type != "boolean" {
			return errs.New(errs.AttackNeedsSample, "%s: more rows with their own %s are needed to try its rules on a status; give more values in the samples file: {%q: [...]}",
				t.Key, strings.Join(names(t, u.Columns), ", "), t.Model+"."+k)
		}
	}
	return &taken{t, u}
}

// yields gives the row that another workspace has from the start other values
// than row, which has to be there: no try is about it.
func (w *world) yields(t *physical.Table, ws string, row map[string]string) bool {
	old := w.rows(t, ws)[0]
	if ws == w.ws || !inWorkspace(t) || w.clash(t, t.Uniques, ws, row)["id"] != old["id"] {
		return false
	}
	for _, u := range t.Uniques {
		for _, k := range u.Columns {
			for _, v := range w.a.more[t.Key][k] {
				was := old[k]
				old[k] = v
				free := w.clash(t, t.Uniques, ws, row) == nil
				for _, r := range w.rows(t, ws)[1:] {
					free = free && !slices.ContainsFunc(t.Uniques, func(u *physical.Unique) bool { return alike(u, old, r) })
				}
				old[k] = was
				if free {
					w.update(t, ws, old["id"], map[string]string{k: v})
					return true
				}
			}
		}
	}
	return false
}

func names(t *physical.Table, keys []string) (out []string) {
	for _, k := range keys {
		out = append(out, t.Column(k).Name)
	}
	return out
}

// member makes one more member of ws.
func (w *world) member(ws string) string {
	w.ids++
	w.wide = true
	id, org := lit(fmt.Sprintf("attack-more-%d", w.ids)), w.a.orgs["a"]
	if ws == b1 {
		org = w.a.orgs["b"]
	}
	w.add("INSERT INTO scalars_access.org_members (org_id, user_id, role) VALUES (" + lit(org) + ", " + id + ", 'member')")
	w.add("INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES (" + lit(w.a.ws[ws]) + ", " + id + ", '{}')")
	return id
}

// unlike is a value for column key of the linked table of, other than now, "" for none.
func (w *world) unlike(of *physical.Table, key, now string) (string, error) {
	c := of.Column(key)
	for _, v := range w.a.more[of.Key][key] {
		if v != now {
			return v, nil
		}
	}
	if !c.NotNull && now != "NULL" {
		return "NULL", nil
	}
	if ref := w.a.target(of, key); ref != nil {
		return w.another(ref, w.ws, "", nil)
	}
	if w.a.isLink(of, key) {
		return w.member(w.ws), nil
	}
	return "", nil
}

// isLink: whether column key of t is a link, also to a person.
func (a *attack) isLink(t *physical.Table, key string) bool {
	return key != physical.WorkspaceKey && slices.ContainsFunc(t.ForeignKeys, func(fk *physical.ForeignKey) bool { return fk.Columns[len(fk.Columns)-1] == key })
}

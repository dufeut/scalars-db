package attack

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
)

// The errors of the rules on a status.
const (
	wrongStatus      = "PT409 wrong_status"
	wrongMove        = "PT409 wrong_move"
	notReady         = "PT409 not_ready"
	changedMeanwhile = "PT409 changed_meanwhile"
	notYourOwn       = "PT403 not_your_own"
	// No try can meet it: all of them are in one transaction, and that is READ
	// COMMITTED. That the functions have it is for drift to say.
	needsReadCommitted = "PT500 needs_read_committed"
	// Not one of the database's: attack can't tell what must come, so it leaves
	// the try out.
	unknown = "unknown"
)

// tells: whether an error says something of a status, which is for nobody
// without the right to do it.
func (o outcome) tells() bool {
	return slices.Contains([]string{wrongStatus, wrongMove, notReady, changedMeanwhile, notYourOwn, needsReadCommitted}, o.name())
}

func (o outcome) name() string { return o.code + " " + o.msg }

// rights is what somebody may do with a table in a workspace, but for a rule on
// a status.
type rights struct {
	add, change, delete bool
	own                 []string // what of it only with rows of one's own
}

// writable are the author's columns of t that a new row may give, for
// models.SetOnce, or that may be changed, for models.SetLater.
func writable(t *physical.Table, when string) (keys []string) {
	for _, c := range t.Columns {
		if !c.Platform() && (c.Set == "" || c.Set == when) {
			keys = append(keys, c.Key)
		}
	}
	return keys
}

func inserting(t *physical.Table, cols, vals []string) string {
	if len(cols) == 0 {
		return "INSERT INTO " + tableName(t) + " DEFAULT VALUES"
	}
	return "INSERT INTO " + tableName(t) + " (" + strings.Join(cols, ", ") + ") VALUES (" + strings.Join(vals, ", ") + ")"
}

// value is what the row has in a column.
func (w *world) value(key string) string {
	if v, ok := w.row[key]; ok {
		return v
	}
	return w.a.own(w.t, key, w.ws)
}

// fresh is a world for a row that is about to be added to t: every rule allows
// it, but broken.
func (a *attack) fresh(p *person, t *physical.Table, ws string, broken *models.Condition) (*world, bool) {
	w := a.world(p, t, ws)
	w.gone = true
	if t.Status == nil {
		return w, true
	}
	if !w.hold(t.Status.Add, broken) {
		return w, false
	}
	for _, m := range t.Status.Matches {
		w.set(m.Link, m.Of, w.value(m.Field))
	}
	if t.Status.Then != nil {
		w.to(t.Status.Then.Link)
	}
	return w, true
}

// allowing is a world in which all that list gives of the rules of t holds,
// without more rows of t itself. Of a join table it is change of its record that counts.
// stops is wrongStatus when no status does that, as a row may link to itself, and
// unknown when attack found no rows for it; the world is then as it was.
func (a *attack) allowing(p *person, t *physical.Table, ws string, list func(*models.StatusRules) []models.Condition) (w *world, stops string, err error) {
	var conditions []models.Condition
	join := t.Key != t.Model
	if join {
		t, conditions = a.ofRecord(t)
	} else if t.Status != nil {
		conditions = list(t.Status)
	}
	w = a.world(p, t, ws)
	if t.Access != models.AccessWorkspace || len(conditions) == 0 {
		return w, "", nil
	}
	if !join { // more rows of the record are in nobody's way
		conditions = w.alone(conditions)
	}
	if !w.hold(conditions, nil) {
		return a.world(p, t, ws), wrongStatus, nil
	}
	if err := w.build(false); a.taken(t, "changing or deleting", err) {
		return a.world(p, t, ws), unknown, nil
	} else if err != nil {
		return w, "", err
	}
	w.place()
	return w, "", nil
}

// ofRecord is what must hold for a change of the record of the join table t.
func (a *attack) ofRecord(t *physical.Table) (*physical.Table, []models.Condition) {
	record := a.Schema.Table(t.Model)
	if record.Status == nil {
		return record, nil
	}
	return record, record.Status.Change
}

// statusTries are p's tries with t in ws that a status decides on, or that of a
// linked row: from one that allows it, and from one that doesn't, which must
// give the error of that rule, but only to who could do it otherwise.
func (a *attack) statusTries(p *person, t *physical.Table, ws string, may rights) ([]try, error) {
	s := &trier{a: a, p: p, t: t, ws: a.home(ws), may: may}
	join := t.Key != t.Model
	if join {
		if _, change := a.ofRecord(t); len(change) == 0 {
			return nil, nil
		}
	} else if t.Status == nil {
		return nil, nil
	}
	if !join {
		s.adding()
	}
	for _, s.mine = range []bool{false, true} {
		if s.mine && len(may.own) == 0 {
			break
		}
		if join {
			s.linking()
			continue
		}
		s.changing()
		s.moving()
		if !t.Status.Never {
			s.deleting()
		}
	}
	return s.out, s.err
}

// trier makes the tries of one person with one table.
type trier struct {
	a    *attack
	p    *person
	t    *physical.Table
	ws   string // never none
	may  rights
	mine bool   // the row there is p's own
	rule string // the one that the next tries are about, see ruled
	out  []try
	err  error
}

// can says whether p may do action with the row, but for its status.
func (s *trier) can(allowed bool, action string) bool {
	return allowed && (s.mine || !slices.Contains(s.may.own, action))
}

// do is one try. code is the error that it must give, "" for none. What must
// work is tried only for who may, as the other tries are there for the rest.
func (s *trier) do(t try, w *world, allowed bool, code string) {
	switch {
	case s.err != nil || !allowed && code == "":
		return
	case allowed && code == "":
		t.want = 1
	case allowed:
		t.code = code
		s.a.met[s.t.Key+s.rule] = true
	}
	if len(s.may.own) > 0 && t.action != "add" {
		t.what += map[bool]string{false: " (somebody else's)", true: " (one's own)"}[s.mine]
	}
	t.wide = w.wide
	s.out = append(s.out, t)
}

// built makes the rows of w, and says whether to go on with what.
func (s *trier) built(what string, w *world, twins bool) bool {
	return s.err == nil && s.made(what, w.build(twins))
}

// made: whether there was no err. Rows that can't be there leave out only what.
func (s *trier) made(what string, err error) bool {
	if err != nil && !s.a.taken(s.t, what, err) {
		s.err = err
	}
	return err == nil
}

// ruled names a rule of a table: a condition of a key, or what it says of a field.
func ruled(key string, c models.Condition) string { return " what " + key + " says of " + describe(c) }

func needed(n models.Need) string {
	return fmt.Sprintf(" what %s %q needs of %s.%s", n.Status, n.To, n.Below, n.Field)
}

func matched(m models.Match) string { return " whether " + m.Field + " matches " + m.Link + "." + m.Of }

// untried notes the rules of t that no try could break. A condition that every
// value satisfies says nothing, so it isn't one.
func (a *attack) untried(t *physical.Table) {
	if t.Status == nil || t.Key != t.Model {
		return
	}
	look := func(rule, why string) {
		if !a.met[t.Key+rule] {
			a.note(t, "%s: %s", rule[1:], why)
		}
	}
	conditions := func(key, why string, list []models.Condition) {
		for _, c := range list {
			of := t
			if c.Link != "" {
				of = a.target(t, c.Link)
			}
			if !c.Others {
				if _, ok := pick(of.Column(c.Field), nil, &c); !ok {
					continue
				}
			}
			look(ruled(key, c), why)
		}
	}
	const why = "attack found no rows that break it alone"
	conditions("add", why, t.Status.Add)
	conditions("delete", why, t.Status.Delete)
	if later := writable(t, models.SetLater); len(later) > 0 {
		only := why
		if !slices.ContainsFunc(later, func(k string) bool { return on(t.Status.Change, "", k) == nil }) || len(a.edits[t.Key]) == 0 {
			only = "nothing else can be changed"
		}
		conditions("change", only, t.Status.Change)
	}
	for _, m := range t.Status.Matches {
		look(matched(m), "there is no other value")
	}
	for i, n := range t.Status.Needs {
		if !slices.Contains(writable(t, models.SetLater), n.Status) {
			continue
		}
		s := &trier{a: a, t: t}
		if len(s.below(n.Status, n.To, n.Below, &t.Status.Needs[i])) > 0 {
			look(needed(n), why)
		}
	}
}

// describe names the condition that doesn't hold.
func describe(c models.Condition) string {
	return strings.TrimPrefix(c.Link+"."+c.Field, ".")
}

const twinned = ", with rows of the same ids in another workspace that it doesn't allow"

// Adding ---------------------------------------------------------------------

func (s *trier) adding() {
	a, t, rules := s.a, s.t, s.t.Status
	if len(rules.Add)+len(rules.Matches) == 0 && rules.Then == nil || a.hidesOthers(s.p, t, s.ws) {
		return
	}
	empty := a.without(t, s.ws)
	check, missing := "", ""
	add := func(what string, w *world, twins bool, code string) {
		if !s.built("adding"+what, w, twins) {
			return
		}
		id := lit(newID(9006))
		cols, vals := []string{column(t, "id")}, []string{id}
		for _, k := range writable(t, models.SetOnce) {
			v, given := w.row[k]
			if !given {
				if v = w.value(k); a.target(t, k) == t {
					v = id // the row that was there is gone
				} else if a.lost(t, k) {
					v = "NULL"
				}
			}
			cols, vals = append(cols, column(t, k)), append(vals, v)
		}
		s.do(try{action: "add", what: "adding" + what, before: w.emptied(empty), sql: inserting(t, cols, vals), check: check, missing: missing}, w, s.may.add, code)
	}
	for i, c := range rules.Add {
		w, ok := a.fresh(s.p, t, s.ws, &rules.Add[i])
		if !ok {
			continue // every value is allowed
		}
		code := wrongStatus
		if c.Others {
			code = notYourOwn
		}
		s.rule = ruled("add", c)
		add(" when "+describe(c)+" doesn't allow it", w, false, code)
		if c.Others {
			w, _ := a.fresh(s.p, t, s.ws, nil)
			w.set(c.Link, physical.AuthorKey, "NULL")
			add(" to a row that nobody added", w, false, "")
		}
	}
	if w, ok := a.fresh(s.p, t, s.ws, nil); !ok || !s.built("adding", w, false) {
		return // nothing can be added
	}
	for _, m := range rules.Matches {
		w, _ := a.fresh(s.p, t, s.ws, nil)
		what := " when " + m.Link + "." + m.Of + " has changed"
		v, err := w.unlike(w.of(m.Link), m.Of, w.value(m.Field))
		if s.made("adding"+what, err) && v != "" {
			s.rule = matched(m)
			w.set(m.Link, m.Of, v)
			add(what, w, false, changedMeanwhile)
		}
	}
	for _, c := range t.Columns {
		if a.isLink(t, c.Key) && !c.NotNull && slices.ContainsFunc(rules.Add, func(x models.Condition) bool { return x.Link == c.Key }) {
			// What the other links lead to still counts.
			w, _ := a.fresh(s.p, t, s.ws, nil)
			w.sever(c.Key)
			add(" without "+c.Key, w, false, "")
		}
	}
	w, _ := a.fresh(s.p, t, s.ws, nil)
	for _, m := range rules.Matches {
		of := w.of(m.Link)
		if a.isLink(of, m.Of) {
			continue // the ids alone tell workspaces apart there
		}
		if v, err := w.unlike(of, m.Of, w.value(m.Field)); err == nil && v != "" {
			w.twins[m.Link][m.Of] = v
		}
	}
	add(twinned, w, true, "")
	if rules.Then == nil {
		return
	}
	for _, v := range statuses(t.Column(rules.Then.From)) {
		w, _ := a.fresh(s.p, t, s.ws, nil)
		w.row[rules.Then.From] = lit(v)
		for _, m := range rules.Matches {
			w.set(m.Link, m.Of, w.value(m.Field))
		}
		what := fmt.Sprintf(" with %s %q", rules.Then.From, v)
		if !s.built("adding"+what, w, false) {
			continue
		}
		of := w.of(rules.Then.Link)
		check = fmt.Sprintf("SELECT count(*) FROM %s WHERE %s = %s AND %s = %s AND %s = %s", tableName(of), column(of, physical.WorkspaceKey), lit(a.ws[s.ws]),
			column(of, "id"), w.row[rules.Then.Link], column(of, rules.Then.Status), lit(v))
		missing = fmt.Sprintf("%s.%s doesn't become %q", rules.Then.Link, rules.Then.Status, v)
		add(what, w.done(), false, "")
	}
}

// done is w without the links that are made already.
func (w *world) done() *world {
	w.links = nil
	return w
}

// sever leaves link empty.
func (w *world) sever(link string) {
	w.links = slices.DeleteFunc(w.links, func(l string) bool { return l == link })
	delete(w.states, link)
	w.row[link] = "NULL"
}

// Changing -------------------------------------------------------------------

// change is one try to set something in the row that is there.
func (s *trier) change(what string, w *world, twins bool, set, code string) {
	if !s.built(what, w, twins) {
		return
	}
	w.place()
	s.do(try{action: "change", what: what, before: w.sql + s.yours(), sql: "UPDATE " + tableName(s.t) + " SET " + set + s.where(w)}, w, s.can(s.may.change, "change"), code)
}

func (s *trier) yours() string {
	if s.mine {
		return s.a.theirs(s.p, s.t, s.ws)
	}
	return ""
}

// where is the row, when there are others. Whoever may change it may see it.
func (s *trier) where(w *world) string {
	if !w.crowd {
		return ""
	}
	return " WHERE " + column(s.t, "id") + " = " + lit(s.a.ids[s.t.Key+s.ws])
}

func (s *trier) changing() {
	a, t, rules := s.a, s.t, s.t.Status
	in := func(broken *models.Condition) (*world, bool) {
		w := a.world(s.p, t, s.ws)
		return w, w.hold(rules.Change, broken)
	}
	changeable := writable(t, models.SetLater)
	// to is w, and what e gives the row: a required link needs one more row.
	to := func(e edit, what string, w *world) (set string, ok bool) {
		v := e.value
		if v == "" {
			if !s.built(what, w, false) {
				return "", false
			}
			if of := a.target(t, e.key); of == nil {
				v = w.member(s.ws)
			} else {
				state, _ := allowed(t, e.key, of) // or it would be no edit
				var err error
				if v, err = w.another(of, s.ws, "", state); !s.made(what, err) {
					return "", false
				}
			}
			w.done()
		}
		w.next = map[string]string{e.key: v}
		return column(t, e.key) + " = " + v, true
	}
	if edits := a.edits[t.Key]; len(edits) > 0 {
		e := edits[0]
		what := "changing " + e.key
		each := func(what string, twins bool, code string, broken *models.Condition) {
			w, ok := in(broken)
			if !ok {
				return
			}
			if set, ok := to(e, what, w); ok {
				s.change(what, w, twins, set, code)
			}
		}
		again := func(what, code string, broken *models.Condition) {
			w, ok := in(broken)
			if !ok {
				return
			}
			if set, ok := to(e, what, w); ok && s.built(what, w, false) {
				w.place()
				s.upsert(what, w, set, code)
			}
		}
		each(what, false, "", nil)
		if e.value != "" {
			each(what+twinned, true, "", nil)
		}
		again("adding a row that is there", "", nil)
		locked := false
		for i, c := range rules.Change {
			broken := &rules.Change[i]
			w, ok := in(broken)
			if !ok {
				continue
			}
			s.rule = ruled("change", c)
			not := " when " + describe(c) + " doesn't allow it"
			each(what+not, false, wrongStatus, broken)
			if as := "sending " + e.key + " as it is" + not; s.built(as, w, false) {
				w.place()
				s.do(try{action: "change", what: as, before: w.sql + s.yours(),
					sql: "UPDATE " + tableName(t) + " SET " + column(t, e.key) + " = " + w.value(e.key) + s.where(w)}, w, s.can(s.may.change, "change"), "")
			}
			again("adding a row that is there"+not, wrongStatus, broken)
			if locked {
				continue
			}
			locked = true
			for _, e := range edits[1:] { // no other column is forgotten
				w, _ := in(broken)
				if set, ok := to(e, "changing "+e.key+not, w); ok {
					s.change("changing "+e.key+not, w, false, set, wrongStatus)
				}
			}
		}
	}
	// The fields that change names are free of the row's own conditions, and of
	// no others.
	for _, c := range rules.Change {
		if c.Link != "" || !slices.Contains(changeable, c.Field) || s.moves(c.Field) {
			continue // tried below, from every status
		}
		w := a.world(s.p, t, s.ws)
		from, locked := pick(t.Column(c.Field), nil, &c)
		if locked && w.hold(rules.Change, nil) {
			w.row[c.Field] = lit(from)
			if to, ok := s.goes(w, c.Field, from); ok {
				s.change(fmt.Sprintf("changing %s from %q to %q", c.Field, from, to), w, false, column(t, c.Field)+" = "+lit(to), "")
			}
		}
	}
	for i, c := range rules.Change {
		if c.Link == "" {
			continue
		}
		s.rule = ruled("change", c)
		for _, own := range rules.Change {
			if own.Link != "" || !slices.Contains(changeable, own.Field) || s.moves(own.Field) {
				continue
			}
			for _, from := range statuses(t.Column(own.Field)) {
				w, ok := in(&rules.Change[i])
				if !ok {
					break
				}
				w.row[own.Field] = lit(from)
				if to, ok := s.goes(w, own.Field, from); ok {
					s.change(fmt.Sprintf("changing %s when %s doesn't allow it", own.Field, describe(c)), w, false, column(t, own.Field)+" = "+lit(to), wrongStatus)
					break
				}
			}
		}
	}
	for _, link := range changeable {
		s.relinking(link)
	}
}

// allowed is what a row of of must be like for link to lead to it before and
// after a change; false when nothing is.
func allowed(t *physical.Table, link string, of *physical.Table) (map[string]string, bool) {
	list, state := slices.Concat(t.Status.Change, t.Status.Add), map[string]string{}
	for _, c := range list {
		if c.Link == link && !c.Others {
			v, ok := pick(of.Column(c.Field), on(list, link, c.Field), nil)
			if !ok {
				return nil, false
			}
			state[c.Field] = lit(v)
		}
	}
	return state, true
}

// goes is a status that field, which has no moves, may become from another one.
func (s *trier) goes(w *world, field, from string) (string, bool) {
	for _, to := range statuses(s.t.Column(field)) {
		if to != from {
			w.next = map[string]string{field: lit(to)}
			return to, true
		}
	}
	return "", false
}

// moves: whether moving tries field.
func (s *trier) moves(field string) bool {
	rules := s.t.Status
	return rules.Moves[field] != nil || slices.ContainsFunc(rules.Needs, func(n models.Need) bool { return n.Status == field })
}

func (s *trier) leads(field, from, to string) bool {
	moves := s.t.Status.Moves[field]
	return moves == nil || slices.Contains(moves[from], to)
}

// relinking gives a link another row: both must allow it, the old one by change
// and the new one by add too.
func (s *trier) relinking(link string) {
	a, t, rules := s.a, s.t, s.t.Status
	var was, all []models.Condition
	for _, c := range slices.Concat(rules.Change, rules.Add) {
		if c.Link == link && !c.Others {
			all = append(all, c)
		}
	}
	for _, c := range rules.Change {
		if c.Link == link {
			was = append(was, c)
		}
	}
	try := func(what string, old, new *models.Condition, code string) {
		w := a.world(s.p, t, s.ws)
		if !w.hold(rules.Change, old) {
			return
		}
		w.to(link) // of add alone nothing counts for the old one
		of, state := w.of(link), map[string]string{}
		for _, c := range all {
			not := new
			if not != nil && not.Field != c.Field {
				not = nil
			}
			v, ok := pick(of.Column(c.Field), on(all, link, c.Field), not)
			if !ok {
				return
			}
			state[c.Field] = lit(v)
		}
		if !s.built(what, w, false) {
			return
		}
		id, err := w.another(of, s.ws, "", state)
		if !s.made(what, err) {
			return
		}
		s.change(what, w.done(), false, column(t, link)+" = "+id, code)
	}
	if len(all) == 0 {
		return
	}
	try("linking "+link+" to another row", nil, nil, "")
	for i, c := range was {
		s.rule = ruled("change", c)
		try("linking "+link+" to another row when the "+c.Field+" of the old one doesn't allow it", &was[i], nil, wrongStatus)
	}
	s.rule = "" // these may be what add says of the new one
	for i, c := range all {
		try("linking "+link+" to a row whose "+c.Field+" doesn't allow it", nil, &all[i], wrongStatus)
	}
}

// upsert adds the row that is there once more, and changes it instead.
func (s *trier) upsert(what string, w *world, set, code string) {
	t := s.t
	cols, vals := []string{column(t, "id")}, []string{lit(s.a.ids[t.Key+s.ws])}
	for _, k := range writable(t, models.SetOnce) {
		cols, vals = append(cols, column(t, k)), append(vals, w.value(k))
	}
	var key []string
	for _, k := range t.PrimaryKey {
		key = append(key, column(t, k))
	}
	s.do(try{action: "change", what: what, before: w.sql + s.yours(), sql: inserting(t, cols, vals) + " ON CONFLICT (" + strings.Join(key, ", ") + ") DO UPDATE SET " + set},
		w, s.may.add && s.can(s.may.change, "change"), code)
}

// Moving ---------------------------------------------------------------------

// moving takes each status that has moves, or needs something, to every other.
func (s *trier) moving() {
	t, rules := s.t, s.t.Status
	fields := slices.Collect(maps.Keys(rules.Moves))
	for _, n := range rules.Needs {
		fields = append(fields, n.Status)
	}
	slices.Sort(fields)
	for _, field := range slices.Compact(fields) {
		if !slices.Contains(writable(t, models.SetLater), field) {
			continue
		}
		c := t.Column(field)
		// Naming a field in change frees it of the row's own conditions there.
		free := on(rules.Change, "", field) != nil
		list := slices.DeleteFunc(slices.Clone(rules.Change), func(c models.Condition) bool { return free && c.Link == "" })
		// world is one that allows a move but for the condition locked, and is
		// ready for it, or has below what that says.
		world := func(what, from, to string, locked *models.Condition, below map[string]map[string]string) (*world, bool) {
			w := s.a.world(s.p, t, s.ws)
			if !w.hold(list, locked) {
				return w, false
			}
			w.row[field], w.next = lit(from), map[string]string{field: lit(to)}
			return w, s.ready(what, w, field, to, below)
		}
		moved := false
		tried := map[string]bool{} // what a status needs doesn't depend on where one comes from
		for _, from := range statuses(c) {
			for _, to := range statuses(c) {
				if from == to {
					continue
				}
				what, set := fmt.Sprintf("changing %s from %q to %q", field, from, to), column(t, field)+" = "+lit(to)
				s.rule = " moves of " + field
				w, ok := world(what, from, to, nil, nil)
				if !ok {
					continue
				}
				if !s.leads(field, from, to) {
					s.change(what, w, false, set, wrongMove)
					continue
				}
				s.change(what, w, false, set, "")
				if !moved { // a rule of change binds this column too
					for i, c := range list {
						s.rule = ruled("change", c)
						what := what + " when " + describe(c) + " doesn't allow it"
						if w, ok := world(what, from, to, &list[i], nil); ok {
							s.change(what, w, false, set, wrongStatus)
						}
					}
					moved = true
				}
				if tried[to] {
					continue
				}
				tried[to] = true
				for i, n := range rules.Needs {
					if n.Status != field || n.To != to {
						continue
					}
					s.rule = needed(n)
					for _, state := range s.below(field, to, n.Below, &rules.Needs[i]) {
						what := what + " when " + n.Field + " of a " + n.Below + " below " + map[bool]string{true: "is empty", false: "isn't ready"}[state[n.Field] == "NULL"]
						if w, ok := world(what, from, to, nil, map[string]map[string]string{n.Below: state}); ok {
							s.change(what, w, false, set, notReady)
						}
					}
					if i > 0 && rules.Needs[i-1].Status == field && rules.Needs[i-1].To == to {
						continue
					}
					w, ok := world(what+twinned, from, to, nil, nil)
					if ok && s.twin(what+twinned, w, field, to) {
						s.change(what+twinned, w, false, set, "")
					}
				}
			}
		}
	}
}

// below is the columns that make a row below enough for a status, or with
// broken each way in which that one isn't: with another value, and empty. None
// when it always is.
func (s *trier) below(field, to, key string, broken *models.Need) (states []map[string]string) {
	enough := map[string]string{}
	for _, n := range s.t.Status.Needs {
		if n.Status == field && n.To == to && n.Below == key {
			enough[n.Field] = lit(n.Values[0])
		}
	}
	if broken == nil {
		return []map[string]string{enough}
	}
	with := func(v string) {
		state := maps.Clone(enough)
		state[broken.Field] = v
		states = append(states, state)
	}
	c := s.a.Schema.Table(key).Column(broken.Field)
	if v, ok := pick(c, nil, &models.Condition{Values: broken.Values}); ok {
		with(lit(v))
	}
	if !c.NotNull {
		with("NULL")
	}
	return states
}

// ready gives the row one below in each model of which field needs something to
// become to, and there all that it needs, or what states says of that model.
func (s *trier) ready(what string, w *world, field, to string, states map[string]map[string]string) bool {
	seen := map[string]bool{}
	for _, n := range s.t.Status.Needs {
		if n.Status != field || n.To != to || seen[n.Below] {
			continue
		}
		seen[n.Below] = true
		state := maps.Clone(states[n.Below])
		if state == nil {
			state = s.below(field, to, n.Below, nil)[0]
		}
		of := s.a.Schema.Table(n.Below)
		state[n.Link] = lit(s.a.ids[s.t.Key+s.ws])
		if of != s.t {
			w.update(of, w.ws, lit(s.a.ids[of.Key+s.ws]), state)
			continue
		}
		if _, err := w.another(of, s.ws, "", state); !s.made(what, err) {
			return false
		}
	}
	return true
}

// twin makes a row with the same id in another workspace, and one below it that
// isn't ready. False when each always is.
func (s *trier) twin(what string, w *world, field, to string) bool {
	made := false
	for i, n := range s.t.Status.Needs {
		if n.Status != field || n.To != to || s.err != nil {
			continue
		}
		states := s.below(field, to, n.Below, &s.t.Status.Needs[i])
		if len(states) == 0 {
			continue
		}
		id, other := lit(s.a.ids[s.t.Key+s.ws]), w.elsewhere()
		if w.find(s.t, other, id) == nil {
			if _, err := w.another(s.t, other, id, nil); !s.made(what, err) {
				return false
			}
		}
		state := states[0]
		state[n.Link] = id
		_, err := w.another(s.a.Schema.Table(n.Below), other, "", state)
		// One that isn't ready is enough.
		if err == nil || !made && s.made(what, err) {
			made = true
		} else if !errors.As(err, new(*taken)) {
			s.err = err
		}
	}
	return made
}

// Deleting, and links --------------------------------------------------------

func (s *trier) deleting() {
	rules := s.t.Status
	held := s.a.dependents(s.t, s.ws)
	try := func(what string, broken *models.Condition, twins bool, code string) {
		w := s.a.world(s.p, s.t, s.ws)
		if !w.hold(rules.Delete, broken) || !s.built("deleting"+what, w, twins) {
			return
		}
		w.place()
		s.do(try{action: "delete", what: "deleting" + what, before: w.emptied(held) + s.yours(), sql: "DELETE FROM " + tableName(s.t) + s.where(w)}, w, s.can(s.may.delete, "delete"), code)
	}
	if len(rules.Delete) > 0 {
		try(twinned, nil, true, "")
	}
	for i, c := range rules.Delete {
		s.rule = ruled("delete", c)
		try(" when "+describe(c)+" doesn't allow it", &rules.Delete[i], false, wrongStatus)
	}
}

// linking adds and deletes a link of a join table, which changes its record.
func (s *trier) linking() {
	a, t := s.a, s.t
	record, change := a.ofRecord(t)
	var cols, vals []string
	for _, k := range writable(t, models.SetOnce) {
		cols, vals = append(cols, column(t, k)), append(vals, a.own(t, k, s.ws))
	}
	both := func(what string, broken *models.Condition, twins bool, code string) {
		w := a.world(s.p, record, s.ws)
		if !w.hold(change, broken) || !s.built("adding"+what, w, twins) {
			return
		}
		w.place()
		if twins {
			state := map[string]string{}
			for _, c := range change {
				if c.Link != "" {
					continue
				}
				if v, ok := pick(record.Column(c.Field), nil, &c); ok {
					state[c.Field] = lit(v)
				}
			}
			if _, err := w.another(record, w.elsewhere(), lit(a.ids[record.Key+s.ws]), state); !s.made("adding"+what, err) {
				return
			}
		}
		may := s.can(s.may.change, "change")
		s.do(try{action: "add", what: "adding" + what, before: a.without(t, s.ws) + w.sql + s.yours(), sql: inserting(t, cols, vals)}, w, may, code)
		s.do(try{action: "delete", what: "deleting" + what, before: w.sql + s.yours(), sql: "DELETE FROM " + tableName(t)}, w, may, code)
	}
	both(twinned, nil, true, "")
	for i, c := range change {
		both(" when "+describe(c)+" of its record doesn't allow it", &change[i], false, wrongStatus)
	}
}

// Times ----------------------------------------------------------------------

// times looks whether each time of t follows its status. It does for everybody,
// so the owner tries it.
func (a *attack) times(t *physical.Table) error {
	if t.Status == nil || len(t.Status.Since) == 0 {
		return nil
	}
	fields := map[string][]models.Condition{}
	for _, s := range t.Status.Since {
		fields[s.Field] = append(fields[s.Field], models.Condition{Field: s.Status, Values: s.Values})
	}
	row := " WHERE " + column(t, "id") + " = " + lit(a.ids[t.Key+a1])
	if inWorkspace(t) {
		row += " AND " + column(t, physical.WorkspaceKey) + " = " + lit(a.ws[a1])
	}
	for _, field := range slices.Sorted(maps.Keys(fields)) {
		all, at := fields[field], column(t, field)
		in := func(broken *models.Condition) (string, bool) {
			w := a.world(nil, t, a1)
			ok := w.hold(all, broken)
			var set []string
			for _, k := range slices.Sorted(maps.Keys(w.row)) {
				set = append(set, column(t, k)+" = "+w.row[k])
			}
			return strings.Join(set, ", "), ok
		}
		enters, _ := in(nil)
		for i, c := range all {
			outside, ok := in(&all[i])
			if !ok {
				continue
			}
			var filled, emptied bool
			if _, err := a.tx.Exec(a.ctx, "ROLLBACK TO SAVEPOINT attack; UPDATE "+tableName(t)+" SET "+outside+", "+at+" = NULL"+row); err != nil {
				return fmt.Errorf("attack: %w", err)
			}
			if err := a.tx.QueryRow(a.ctx, "UPDATE "+tableName(t)+" SET "+enters+row+" RETURNING "+at+" IS NOT NULL").Scan(&filled); err != nil {
				return fmt.Errorf("attack: %w", err)
			}
			if err := a.tx.QueryRow(a.ctx, "UPDATE "+tableName(t)+" SET "+outside+", "+at+" = COALESCE("+at+", pg_catalog.now())"+row+" RETURNING "+at+" IS NULL").Scan(&emptied); err != nil {
				return fmt.Errorf("attack: %w", err)
			}
			a.report.Tried += 2
			if !filled {
				a.find("the owner's login", "change", tableName(t), "%s stays empty when %s becomes what it follows", field, c.Field)
			}
			if !emptied {
				a.find("the owner's login", "change", tableName(t), "%s stays when %s is no longer what it follows", field, c.Field)
			}
		}
	}
	return nil
}

// changes changes, as the owner, each column that a last_change is about, and
// looks whether what it fills in follows.
func (a *attack) changes(t *physical.Table) error {
	if t.Status == nil || len(t.Status.Last) == 0 {
		return nil
	}
	row := " WHERE " + column(t, "id") + " = " + lit(a.ids[t.Key+a1])
	if inWorkspace(t) {
		row += " AND " + column(t, physical.WorkspaceKey) + " = " + lit(a.ws[a1])
	}
	other := map[string]string{}
	for _, l := range t.Status.Last {
		at, old, now := column(t, l.Field), "'2000-01-01Z'", "pg_catalog.now()"
		if l.Who {
			old, now = "'somebody'", "NULL"
		}
		for _, k := range l.Fields {
			if _, ok := other[k]; !ok {
				v, err := a.unlike(t, k)
				if err != nil {
					return err
				}
				other[k] = v
			}
			if other[k] == "" {
				a.note(t, "whether %s follows a change of %s: give another value for it in the samples file: {%q: [...]}", l.Field, k, t.Model+"."+k)
				continue
			}
			if _, err := a.tx.Exec(a.ctx, "ROLLBACK TO SAVEPOINT attack; UPDATE "+tableName(t)+" SET "+at+" = "+old+row); err != nil {
				return fmt.Errorf("attack: %w", err)
			}
			var follows bool
			err := a.tx.QueryRow(a.ctx, "UPDATE "+tableName(t)+" SET "+column(t, k)+" = "+other[k]+row+" RETURNING "+at+" IS NOT DISTINCT FROM "+now).Scan(&follows)
			if err != nil {
				return fmt.Errorf("attack: %w", err)
			}
			a.report.Tried++
			if !follows {
				a.find("the owner's login", "change", tableName(t), "%s doesn't follow a change of %s", l.Field, k)
			}
		}
	}
	_, err := a.tx.Exec(a.ctx, "ROLLBACK TO SAVEPOINT attack")
	return err
}

// unlike is another value than the one that the row of a1 has in a column, as
// SQL; "" for none.
func (a *attack) unlike(t *physical.Table, key string) (string, error) {
	c, own := t.Column(key), a.own(t, key, a1)
	if !a.isLink(t, key) {
		list := append(slices.Clone(a.Samples[t.Model+"."+key]), candidates(a.Cat, c)...)
		if len(c.Values) == 0 {
			list = append(list, variants(list)...)
		}
		if fits, err := a.fitting(1, []string{own}, list, c); err != nil || len(fits) > 0 {
			return strings.Join(fits, ""), err
		}
	}
	if !c.NotNull && own != "NULL" {
		return "NULL", nil
	}
	return "", nil
}

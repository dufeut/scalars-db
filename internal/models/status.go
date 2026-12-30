package models

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

const (
	addKey     = "add"
	changeKey  = "change"
	deleteKey  = "delete"
	thenKey    = "then"
	movesKey   = "moves"
	needsKey   = "needs"
	matchesKey = "matches"
	sinceKey   = "since"
	lastKey    = "last_change"

	lastAny = "any"

	deleteNever = "never"
	others      = "others"
	own         = "own"
	createdBy   = "created_by"
)

var statusFieldKeys = []string{movesKey, needsKey, matchesKey, sinceKey, lastKey}

// Condition is one field that must have one of Values.
type Condition struct {
	Link, Field string   // Link is "" for a field of the row itself
	Values      []string // as text, also "true" and "false"
	Others      bool     // created_by of the linked row isn't one's own; it has no Values
}

// StatusRules is what the status of a row, or of one it links to, allows in a
// model. Lists are in the order of the models file.
type StatusRules struct {
	Add, Change, Delete []Condition // all of a list must hold
	Never               bool        // nobody deletes
	ChangeOwn           bool        // only who added the row changes it, its status and its links too
	DeleteOwn           bool        // only who added the row deletes it
	Then                *Then
	Moves               map[string]map[string][]string // status field: from: to
	Needs               []Need
	Matches             []Match
	Since               []Since
	Last                []LastChange
}

// LastChange says that Field is when, or if Who by whom, one of Fields was last
// changed; nil is any field of the row that the database doesn't fill in.
type LastChange struct {
	Field  string
	Who    bool
	Fields []string
}

// Then gives the status of a linked row the value of a field of a new row.
type Then struct{ Link, Status, From string }

// Need is what every row below must have before the field Status can become To.
type Need struct {
	Status, To  string
	Below, Link string // the key of the model below, and its link to this one
	Field       string // of the model below; it may be nullable
	Values      []string
}

// Match says that a new row's Field must be what Of is in the linked row.
type Match struct{ Field, Link, Of string }

// Since says that Field is the time since when Status is one of Values.
// Several with the same Field must all hold.
type Since struct {
	Field, Status string
	Values        []string
}

// StatusOf is the rules on a status of model d:m; it is never nil. Like
// SetOf's, a setting that doesn't fit, as there may be between two steps,
// counts as none; CheckStatus refuses it.
func StatusOf(f *jsonx.Object, d, m string, cat *catalog.Catalog) (*StatusRules, error) {
	rules, _, err := readStatus(f, d, m, cat)
	return rules, err
}

// CheckStatus refuses the first rule on a status that model d:m cannot have.
func CheckStatus(f *jsonx.Object, d, m string, cat *catalog.Catalog) error {
	_, refused, err := readStatus(f, d, m, cat)
	if err != nil {
		return err
	}
	return refused
}

// readStatus returns the settings that fit, and why the first other one does
// not.
func readStatus(f *jsonx.Object, d, m string, cat *catalog.Catalog) (rules *StatusRules, refused, err error) {
	rules = &StatusRules{}
	model, err := modelOf(f, d, m)
	if err != nil {
		return rules, nil, err
	}
	db, err := modelDB(model)
	if err != nil {
		return rules, nil, errs.New(errs.UnsupportedSetting, "%s:%s: %s", d, m, messageOf(err))
	}
	// fits notes why a setting doesn't fit, if it doesn't.
	fits := func(place, key, why string) bool {
		if why != "" && refused == nil {
			refused = errs.New(errs.UnsupportedSetting, "%s: $db %q: %s", place, key, why)
		}
		return why == ""
	}
	r := &statusReader{f: f, d: d, m: m, model: model, cat: cat}
	place := d + ":" + m
	if db != nil {
		if v, ok := db.Get(deleteKey); ok && v == any(deleteNever) {
			rules.Never = fits(place, deleteKey, r.whyNone())
		}
		for _, c := range []struct {
			key string
			to  *[]Condition
			own *bool
		}{{addKey, &rules.Add, nil}, {changeKey, &rules.Change, &rules.ChangeOwn}, {deleteKey, &rules.Delete, &rules.DeleteOwn}} {
			if c.key == deleteKey && rules.Never {
				continue
			}
			if list, why := r.modelConditions(c.key); fits(place, c.key, why) {
				*c.to = list
				if o, _ := mustGet(db, c.key).(*jsonx.Object); o != nil && c.own != nil {
					*c.own = mustGet(o, createdBy) == any(own)
				}
			}
		}
		if v, ok := db.Get(thenKey); ok {
			if then, why := r.then(v); fits(place, thenKey, why) {
				rules.Then = then
			}
		}
	}
	for _, name := range Fields(model) {
		def, _ := model.Get(name)
		fdb, err := fieldDB(def)
		if err != nil || fdb == nil {
			continue // CheckDB refuses it
		}
		at := place + "." + name
		if v, ok := fdb.Get(movesKey); ok {
			if moves, why := r.moves(name, v); fits(at, movesKey, why) {
				if rules.Moves == nil {
					rules.Moves = map[string]map[string][]string{}
				}
				rules.Moves[name] = moves
			}
		}
		if v, ok := fdb.Get(needsKey); ok {
			if needs, why := r.needs(name, v); fits(at, needsKey, why) {
				rules.Needs = append(rules.Needs, needs...)
			}
		}
		if v, ok := fdb.Get(matchesKey); ok {
			if match, why := r.matches(name, def, v); fits(at, matchesKey, why) {
				rules.Matches = append(rules.Matches, match)
			}
		}
		if v, ok := fdb.Get(sinceKey); ok {
			if since, why := r.since(name, def, v); fits(at, sinceKey, why) {
				rules.Since = append(rules.Since, since...)
			}
		}
		if v, ok := fdb.Get(lastKey); ok {
			if last, why := r.lastChange(name, def, v); fits(at, lastKey, why) {
				rules.Last = append(rules.Last, last)
			}
		}
	}
	return rules, refused, nil
}

// statusReader reads the settings of one model. Its methods return why a
// setting doesn't fit, or "".
type statusReader struct {
	f     *jsonx.Object
	d, m  string
	model *jsonx.Object
	cat   *catalog.Catalog
}

// whyNone is why the model has no rules on a status, but for since and
// last_change. They bind
// who comes through the API and may change rows, so nobody in other models.
func (r *statusReader) whyNone() string {
	switch {
	case !IsTable(r.model):
		return "the model has no table"
	case AccessOf(r.f, r.d, r.m) != AccessWorkspace:
		return fmt.Sprintf("only for a model with access %q", AccessWorkspace)
	}
	return ""
}

func (r *statusReader) whyNotSet(name, when, why string) string {
	if SetOf(r.f, r.d, r.m, name, r.cat) == when {
		return ""
	}
	return fmt.Sprintf("%q needs %q: %q, %s", name, setKey, when, why)
}

// link is the row that a field links to.
func (r *statusReader) link(name string) (Resolved, string) {
	def, ok := r.model.Get(name)
	if !ok || isMeta(name) {
		return Resolved{}, fmt.Sprintf("there is no field %q", name)
	}
	to := Resolve(r.f, r.d, def, r.cat)
	if target := getModel(r.f, to.Domain, to.Model); to.Kind != Link || to.Many || target == nil || !IsTable(target) {
		return Resolved{}, fmt.Sprintf("%q is not a link to one row", name)
	}
	return to, ""
}

// linked reads "<link>.<field>".
func (r *statusReader) linked(v any) (link, field string, to Resolved, why string) {
	s, _ := v.(string)
	link, field, ok := strings.Cut(s, ".")
	if !ok {
		return "", "", to, `it must name a field of a linked row, as "<link>.<field>"`
	}
	if strings.Contains(field, ".") {
		return "", "", to, fmt.Sprintf("%q: a field can be only one link away", s)
	}
	to, why = r.link(link)
	return link, field, to, why
}

// states is the values of an enum or a boolean, as JSON has them.
func (r *statusReader) states(d, m, name string, empty bool) ([]any, string) {
	def, ok := getModel(r.f, d, m).Get(name)
	if !ok || isMeta(name) {
		return nil, fmt.Sprintf("there is no field %q in \"%s:%s\"", name, d, m)
	}
	var out []any
	to := Resolve(r.f, d, def, r.cat)
	switch {
	case to.Kind == Plain && to.Type.PG.Type == "boolean":
		out = []any{true, false}
	case to.Kind == Plain && to.Type.PG.Type == "enum":
		if o, isObj := to.Def.(*jsonx.Object); isObj {
			out, _ = mustGet(o, "values").([]any)
		}
	default:
		return nil, fmt.Sprintf("%q is not an enum or a boolean", name)
	}
	if !empty && IsNullable(r.f, d, def, r.cat) {
		return nil, fmt.Sprintf("%q must be required, or it could have no value", name)
	}
	return out, ""
}

// statuses is the values of a required enum.
func (r *statusReader) statuses(d, m, name string) ([]string, string) {
	states, why := r.states(d, m, name, false)
	if why != "" {
		return nil, why
	}
	if slices.Contains(states, any(true)) {
		return nil, fmt.Sprintf("%q is not an enum", name)
	}
	out := make([]string, len(states))
	for i, s := range states {
		out[i], _ = s.(string)
	}
	return out, ""
}

func notAValue(v any, name string) string {
	return fmt.Sprintf("%s is not a value of %q", mustMarshalValue(v), name)
}

// values reads a list of some of the states of a field, as text.
func values(v any, states []any, name string) ([]string, string) {
	list, _ := v.([]any)
	if len(list) == 0 {
		return nil, fmt.Sprintf("%q needs a list with at least one value", name)
	}
	out := make([]string, len(list))
	for i, e := range list {
		// Only a text or a boolean can be compared with ==.
		switch e.(type) {
		case string, bool:
		default:
			return nil, notAValue(e, name)
		}
		if !slices.Contains(states, e) {
			return nil, notAValue(e, name)
		}
		out[i] = fmt.Sprint(e)
	}
	return out, ""
}

// named reads an object that names at least one field.
func named(v any) (*jsonx.Object, string) {
	o, ok := v.(*jsonx.Object)
	if !ok || o.Len() == 0 {
		return nil, "it must name at least one field, each with its values"
	}
	return o, ""
}

// modelConditions reads add, change or delete, nil when the model has none.
func (r *statusReader) modelConditions(key string) ([]Condition, string) {
	db, err := modelDB(r.model)
	if err != nil || db == nil || !has(db, key) {
		return nil, ""
	}
	if why := r.whyNone(); why != "" {
		return nil, why
	}
	list, why := r.conditions(key, mustGet(db, key))
	if why != "" && key == deleteKey {
		if _, isObj := mustGet(db, key).(*jsonx.Object); !isObj {
			why += fmt.Sprintf(", or %q", deleteNever)
		}
	}
	return list, why
}

func (r *statusReader) conditions(key string, v any) ([]Condition, string) {
	o, why := named(v)
	if why != "" {
		return nil, why
	}
	var out []Condition
	for _, name := range o.Keys() {
		v := mustGet(o, name)
		if isOwn(key, name, v) {
			continue // ChangeOwn and DeleteOwn
		}
		c, why := r.condition(key, name, v)
		if why != "" {
			return nil, why
		}
		out = append(out, c)
	}
	return out, ""
}

// isOwn: whether name is the column that says who added the row, and not a
// field, which only a link may be called.
func isOwn(key, name string, v any) bool {
	return (key == changeKey || key == deleteKey) && name == createdBy && v == any(own)
}

func (r *statusReader) condition(key, name string, v any) (Condition, string) {
	c, d, m := Condition{Field: name}, r.d, r.m
	linked := strings.Contains(name, ".")
	switch {
	case v == any(own):
		return c, fmt.Sprintf("%q is only for %q in %q and %q", own, createdBy, changeKey, deleteKey)
	case name == createdBy && (key == changeKey || key == deleteKey) && v != any(others):
		return c, fmt.Sprintf("%q takes only %q", createdBy, own)
	}
	if linked {
		if key == sinceKey {
			return c, fmt.Sprintf("%q: it takes only the row's own fields", name)
		}
		link, field, to, why := r.linked(name)
		if why != "" {
			return c, why
		}
		c.Link, c.Field, d, m = link, field, to.Domain, to.Model
	}
	if v == any(others) {
		switch {
		case key != addKey || !linked || c.Field != createdBy:
			return c, fmt.Sprintf(`%q is only for "<link>.%s" in %q`, others, createdBy, addKey)
		case AccessOf(r.f, d, m) != AccessWorkspace:
			return c, fmt.Sprintf("nobody is known to have added a row of \"%s:%s\", which has no access %q", d, m, AccessWorkspace)
		}
		c.Others = true
		return c, r.whyNotSet(c.Link, SetOnce, "or it could be changed afterwards")
	}
	if key == addKey && !linked {
		return c, fmt.Sprintf("%q is a field of the row itself; it takes only those of a linked one", name)
	}
	states, why := r.states(d, m, c.Field, false)
	if why == "" {
		c.Values, why = values(v, states, c.Field)
	}
	return c, why
}

func (r *statusReader) then(v any) (*Then, string) {
	if why := r.whyNone(); why != "" {
		return nil, why
	}
	const form = "it must name one field of a linked row, and the field of this model whose value that becomes"
	o, _ := v.(*jsonx.Object)
	if o == nil || o.Len() != 1 {
		return nil, form
	}
	name := o.Keys()[0]
	from, ok := mustGet(o, name).(string)
	if !ok || !strings.Contains(name, ".") {
		return nil, form
	}
	link, status, to, why := r.linked(name)
	if why != "" {
		return nil, why
	}
	if def, _ := r.model.Get(link); IsNullable(r.f, r.d, def, r.cat) {
		return nil, fmt.Sprintf("%q must be required, or there could be no row to change", link)
	}
	if AccessOf(r.f, to.Domain, to.Model) != AccessWorkspace {
		return nil, fmt.Sprintf("nobody changes a row of \"%s:%s\", which has no access %q", to.Domain, to.Model, AccessWorkspace)
	}
	statuses, why := r.statuses(to.Domain, to.Model, status)
	if why != "" {
		return nil, why
	}
	results, why := r.statuses(r.d, r.m, from)
	if why != "" {
		return nil, why
	}
	def, _ := getModel(r.f, to.Domain, to.Model).Get(status)
	db, _ := fieldDB(def)
	for _, s := range results {
		if !slices.Contains(statuses, s) {
			return nil, notAValue(s, status)
		}
		if db != nil {
			if needs, _ := mustGet(db, needsKey).(*jsonx.Object); needs != nil && has(needs, s) {
				return nil, fmt.Sprintf("%q is a status with %q, which only a change by hand looks at", s, needsKey)
			}
		}
	}
	for _, name := range []string{link, from} {
		if why := r.whyNotSet(name, SetOnce, "or it could be changed afterwards"); why != "" {
			return nil, why
		}
	}
	add, _ := r.modelConditions(addKey)
	c := conditionOn(add, link, status)
	if c == nil {
		return nil, fmt.Sprintf("it needs %q on %q, which says from which statuses", addKey, name)
	}
	if why := r.undoes(to.Domain+":"+to.Model, status, c.Values, results); why != "" {
		return nil, why
	}
	return &Then{Link: link, Status: status, From: from}, ""
}

// undoes is why a then may not take field of model key from one of these values
// to one of those: a needs that the first is enough for looks at it, and nobody
// looks again when the second isn't.
func (r *statusReader) undoes(key, field string, from, to []string) (why string) {
	_ = eachModel(r.f, func(d, m string, model *jsonx.Object) error {
		above := &statusReader{f: r.f, d: d, m: m, model: model, cat: r.cat}
		for _, name := range Fields(model) {
			def, _ := model.Get(name)
			db, err := fieldDB(def)
			if err != nil || db == nil || !has(db, needsKey) {
				continue
			}
			needs, _ := above.needs(name, mustGet(db, needsKey)) // one that doesn't fit is refused by itself
			for _, n := range needs {
				if why != "" || n.Below != key || n.Field != field {
					continue
				}
				enough := slices.IndexFunc(from, func(s string) bool { return slices.Contains(n.Values, s) })
				not := slices.IndexFunc(to, func(s string) bool { return !slices.Contains(n.Values, s) })
				if enough >= 0 && not >= 0 {
					why = fmt.Sprintf("it could take %q from %q to %q, which %q of \"%s:%s.%s\" doesn't allow for %q", field, from[enough], to[not], needsKey, d, m, name, n.To)
				}
			}
		}
		return nil
	})
	return why
}

// conditionOn is the condition on a status of a linked row, or nil.
func conditionOn(list []Condition, link, status string) *Condition {
	for i, c := range list {
		if c.Link == link && c.Field == status && !c.Others {
			return &list[i]
		}
	}
	return nil
}

func (r *statusReader) moves(name string, v any) (map[string][]string, string) {
	if why := r.whyNone(); why != "" {
		return nil, why
	}
	statuses, why := r.statuses(r.d, r.m, name)
	if why != "" {
		return nil, why
	}
	const form = "it must hold, for each status, a list of those it may become"
	o, ok := v.(*jsonx.Object)
	if !ok {
		return nil, form
	}
	out := map[string][]string{}
	for _, from := range o.Keys() {
		if !slices.Contains(statuses, from) {
			return nil, notAValue(from, name)
		}
		list, ok := mustGet(o, from).([]any)
		if !ok {
			return nil, form
		}
		to := make([]string, len(list))
		for i, e := range list {
			to[i], ok = e.(string)
			if !ok || !slices.Contains(statuses, to[i]) {
				return nil, notAValue(e, name)
			}
			if to[i] == from {
				return nil, fmt.Sprintf("%q leads to itself", from)
			}
		}
		out[from] = to
	}
	return out, r.whyNotSet(name, SetLater, "or a new row could start anywhere")
}

func (r *statusReader) needs(name string, v any) ([]Need, string) {
	if why := r.whyNone(); why != "" {
		return nil, why
	}
	statuses, why := r.statuses(r.d, r.m, name)
	if why != "" {
		return nil, why
	}
	o, ok := v.(*jsonx.Object)
	if !ok || o.Len() == 0 {
		return nil, "it must hold what at least one status needs"
	}
	var out []Need
	for _, to := range o.Keys() {
		if !slices.Contains(statuses, to) {
			return nil, notAValue(to, name)
		}
		below, why := named(mustGet(o, to))
		if why != "" {
			return nil, why
		}
		for _, text := range below.Keys() {
			n, why := r.need(name, to, text, mustGet(below, text))
			if why != "" {
				return nil, why
			}
			out = append(out, n)
		}
	}
	return out, ""
}

// belowRef reads "model.field" or "domain:model.field" as written in domain d.
func belowRef(text, d string) (n ref, ok bool) {
	model, field, ok := strings.Cut(text, ".")
	if domain, name, full := strings.Cut(model, ":"); full {
		d, model = domain, name
	}
	return ref{d, model, field}, ok
}

func (r *statusReader) need(status, to, text string, v any) (Need, string) {
	at, ok := belowRef(text, r.d)
	if !ok {
		return Need{}, fmt.Sprintf(`%q must be a field of a model that links here, as "<model>.<field>"`, text)
	}
	n := Need{Status: status, To: to, Below: at.domain + ":" + at.model, Field: at.field}
	model := getModel(r.f, at.domain, at.model)
	if model == nil {
		return n, fmt.Sprintf("there is no model %q", n.Below)
	}
	states, why := r.states(at.domain, at.model, at.field, true) // one that is empty isn't ready
	if why == "" {
		n.Values, why = values(v, states, at.field)
	}
	if why != "" {
		return n, why
	}
	links := 0
	below := &statusReader{f: r.f, d: at.domain, m: at.model, model: model, cat: r.cat}
	for _, name := range Fields(model) {
		if l, why := below.link(name); why == "" && l.Domain == r.d && l.Model == r.m {
			n.Link = name
			links++
		}
	}
	if links != 1 {
		return n, fmt.Sprintf("%q must have one link here, and has %d", n.Below, links)
	}
	// Otherwise a row that isn't ready could come a moment later.
	for _, key := range []string{addKey, changeKey} {
		list, why := below.modelConditions(key)
		if why != "" {
			return n, fmt.Sprintf("%q of %q does not fit: %s", key, n.Below, why)
		}
		c := conditionOn(list, n.Link, status)
		if c == nil {
			return n, fmt.Sprintf("%q must have %q on \"%s.%s\", without %q", n.Below, key, n.Link, status, to)
		}
		if slices.Contains(c.Values, to) {
			return n, fmt.Sprintf("%q of %q allows %q, so a row that isn't ready could come later", key, n.Below, to)
		}
	}
	return n, ""
}

func (r *statusReader) matches(name string, def, v any) (Match, string) {
	if why := r.whyNone(); why != "" {
		return Match{}, why
	}
	link, of, to, why := r.linked(v)
	if why != "" {
		return Match{}, why
	}
	src, ok := getModel(r.f, to.Domain, to.Model).Get(of)
	if !ok || isMeta(of) {
		return Match{}, fmt.Sprintf("there is no field %q in \"%s:%s\"", of, to.Domain, to.Model)
	}
	own, other := r.columnType(r.d, def), r.columnType(to.Domain, src)
	switch {
	case own == "" || other == "":
		return Match{}, "both fields must be stored in one column and not as JSON"
	case own != other:
		return Match{}, fmt.Sprintf("%q is not of the same type", v)
	}
	for _, n := range []string{link, name} {
		if why := r.whyNotSet(n, SetOnce, "or it could be changed afterwards"); why != "" {
			return Match{}, why
		}
	}
	return Match{Field: name, Link: link, Of: of}, ""
}

// columnType is what a field written in domain d holds, or "" when that isn't
// one column, or JSON.
func (r *statusReader) columnType(d string, def any) string {
	to := Resolve(r.f, d, def, r.cat)
	switch {
	case to.Kind == Link && !to.Many:
		return "link to " + to.Domain + ":" + to.Model
	case to.Kind == Plain && to.Type.PG.Type != "jsonb":
		return to.Type.Name
	case to.Kind == List && to.Items != nil && to.Items.Kind == Plain:
		if db, _ := fieldDB(def); db != nil && mustGet(db, "store") == any("array") {
			return "list of " + to.Items.Type.Name
		}
	}
	return ""
}

func (r *statusReader) since(name string, def, v any) ([]Since, string) {
	if !IsTable(r.model) {
		return nil, "the model has no table"
	}
	if to := Resolve(r.f, r.d, def, r.cat); to.Kind != Plain || to.Type.Name != "date_time" {
		return nil, "only a date_time can have it"
	}
	if !IsNullable(r.f, r.d, def, r.cat) {
		return nil, "the field must be nullable, as it is empty at other times"
	}
	if db, _ := fieldDB(def); db != nil && has(db, defaultKey) {
		return nil, fmt.Sprintf("it can't have a %q, which would give a new row a time in any status", defaultKey)
	}
	if AccessOf(r.f, r.d, r.m) == AccessWorkspace {
		if why := r.whyNotSet(name, SetNever, "as the database fills it in"); why != "" {
			return nil, why
		}
	}
	list, why := r.conditions(sinceKey, v)
	if why != "" {
		return nil, why
	}
	out := make([]Since, len(list))
	for i, c := range list {
		out[i] = Since{Field: name, Status: c.Field, Values: c.Values}
	}
	return out, ""
}

func (r *statusReader) lastChange(name string, def, v any) (LastChange, string) {
	c := LastChange{Field: name}
	if !IsTable(r.model) {
		return c, "the model has no table"
	}
	to, inWorkspace := Resolve(r.f, r.d, def, r.cat), AccessOf(r.f, r.d, r.m) == AccessWorkspace
	switch {
	case isText(to):
		c.Who = true
		if !inWorkspace {
			return c, fmt.Sprintf("nobody is known in a model without access %q, so it can only be a date_time", AccessWorkspace)
		}
		if !IsNullable(r.f, r.d, def, r.cat) {
			return c, "the field must be nullable, as a program that changes a row is nobody"
		}
	case !isMoment(to):
		return c, "only a date_time or a string can have it"
	}
	db, _ := fieldDB(def)
	for _, key := range []string{defaultKey, sinceKey, personKey} {
		if db != nil && has(db, key) {
			return c, fmt.Sprintf("it can't have a %q beside it", key)
		}
	}
	if inWorkspace {
		if why := r.whyNotSet(name, SetNever, "as the database fills it in"); why != "" {
			return c, why
		}
	}
	if v == any(lastAny) {
		return c, ""
	}
	fields, ok := readNames(v)
	if !ok {
		return c, fmt.Sprintf("it must be a list of fields, or %q", lastAny)
	}
	for i, n := range fields {
		of, there := r.model.Get(n)
		if !there || isMeta(n) {
			return c, fmt.Sprintf("there is no field %q", n)
		}
		if slices.Contains(fields[:i], n) {
			return c, fmt.Sprintf("%q is twice in it", n)
		}
		if to := Resolve(r.f, r.d, of, r.cat); to.Kind == Link && to.Many {
			return c, fmt.Sprintf("%q is a link to many, which isn't in the row", n)
		}
		if db, _ := fieldDB(of); db != nil && (has(db, lastKey) || has(db, sinceKey)) {
			return c, fmt.Sprintf("%q is filled in by the database", n)
		}
	}
	c.Fields = fields
	return c, ""
}

func isMoment(r Resolved) bool { return r.Kind == Plain && r.Type.Name == "date_time" }

// readNames reads a list of at least one name.
func readNames(v any) ([]string, bool) {
	list, _ := v.([]any)
	out := make([]string, len(list))
	for i, e := range list {
		s, ok := e.(string)
		if !ok {
			return nil, false
		}
		out[i] = s
	}
	return out, len(out) > 0
}

// statusPlace is where a setting on a status is; field is "" for a model's.
type statusPlace struct{ domain, model, field, key string }

func (p statusPlace) String() string {
	if p.field == "" {
		return p.domain + ":" + p.model
	}
	return p.domain + ":" + p.model + "." + p.field
}

// eachStatusName gives see every field that a setting on a status, or on what
// a field depends on, in f names,
// and writes the name that it returns in its place. What a setting calls a
// field that isn't there, as there may be between two steps, is left alone.
func eachStatusName(f *jsonx.Object, see func(statusPlace, ref) ref) error {
	return eachModel(f, func(d, m string, model *jsonx.Object) error {
		// A link leads somewhere whatever the types are, so no catalogue is needed.
		none := &catalog.Catalog{}
		path := func(p statusPlace, text string, v any) string {
			if isOwn(p.key, text, v) {
				return text
			}
			link, field, linked := strings.Cut(text, ".")
			out := see(p, ref{d, m, link}).field
			if !linked {
				return out
			}
			def, _ := model.Get(link)
			aColumn := p.key == addKey && field == createdBy && v == any(others) // not a field of that name
			if to := Resolve(f, d, def, none); to.Kind == Link && !aColumn {
				field = see(p, ref{to.Domain, to.Model, field}).field
			}
			return out + "." + field
		}
		below := func(p statusPlace, text string, _ any) string {
			at, ok := belowRef(text, d)
			if !ok {
				return text
			}
			at = see(p, at)
			out := at.model + "." + at.field
			if model, _, _ := strings.Cut(text, "."); strings.Contains(model, ":") {
				out = at.domain + ":" + out
			}
			return out
		}
		keys := func(p statusPlace, v any, name func(statusPlace, string, any) string) error {
			o, ok := v.(*jsonx.Object)
			if !ok {
				return nil
			}
			for _, k := range o.Keys() {
				to := name(p, k, mustGet(o, k))
				if to != k && has(o, to) {
					return bad("%s: $db %q names %q already", p, p.key, to)
				}
				o.Rename(k, to)
			}
			return nil
		}
		if db, err := modelDB(model); err == nil && db != nil {
			for _, key := range []string{addKey, changeKey, deleteKey, thenKey} {
				p := statusPlace{d, m, "", key}
				v, _ := db.Get(key)
				if err := keys(p, v, path); err != nil {
					return err
				}
				if o, ok := v.(*jsonx.Object); ok && key == thenKey {
					for _, k := range o.Keys() {
						if from, isStr := mustGet(o, k).(string); isStr {
							o.Set(k, see(p, ref{d, m, from}).field)
						}
					}
				}
			}
		}
		for _, name := range Fields(model) {
			def, _ := model.Get(name)
			db, err := fieldDB(def)
			if err != nil || db == nil {
				continue
			}
			for _, key := range append([]string{sinceKey}, dependsKeys...) {
				if err := keys(statusPlace{d, m, name, key}, mustGet(db, key), path); err != nil {
					return err
				}
			}
			if names, ok := readNames(mustGet(db, lastKey)); ok {
				to := make([]any, len(names)) // a new list, as a step may hold this one
				for i, n := range names {
					to[i] = see(statusPlace{d, m, name, lastKey}, ref{d, m, n}).field
				}
				db.Set(lastKey, to)
			}
			if s, ok := mustGet(db, matchesKey).(string); ok {
				db.Set(matchesKey, path(statusPlace{d, m, name, matchesKey}, s, nil))
			}
			if needs, ok := mustGet(db, needsKey).(*jsonx.Object); ok {
				for _, to := range needs.Keys() {
					if err := keys(statusPlace{d, m, name, needsKey}, mustGet(needs, to), below); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

// renameInStatus makes the settings on a status of the whole file follow a
// rename. It must run before the rename itself, forward or reversed: only then
// do all links and names still fit together.
func renameInStatus(f *jsonx.Object, s Step) error {
	from, _ := s.From.(string)
	to, _ := s.To.(string)
	return eachStatusName(f, func(_ statusPlace, n ref) ref {
		switch {
		case s.Kind == "rename_field" && n == ref{s.Domain, s.Model, from}:
			n.field = to
		case s.Kind == "rename_model" && n.domain == s.Domain && n.model == from:
			n.model = to
		case s.Kind == "rename_domain" && n.domain == from:
			n.domain = to
		}
		return n
	})
}

// usedInStatus says which setting on a status names a field, or "". The
// field's own settings go with it, so they don't count.
func usedInStatus(f *jsonx.Object, d, m, field string) (place string, err error) {
	err = eachStatusName(f, func(p statusPlace, n ref) ref {
		if place == "" && n == (ref{d, m, field}) && (p.domain != d || p.model != m || p.field != field) {
			place = fmt.Sprintf("%q uses it in %q", p, p.key)
		}
		return n
	})
	return place, err
}

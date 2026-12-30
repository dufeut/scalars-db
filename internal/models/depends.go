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
	requiredKey = "required_when"
	onlyKey     = "only_when"

	given = "given"
)

var dependsKeys = []string{requiredKey, onlyKey}

// Dependency says that Field can't be empty while all of Required hold, and
// must be while not all of Only do. nil is no such rule.
type Dependency struct {
	Field          string
	Required, Only []Given
}

// Given is a field of the row that has one of Values, as text; nil is any
// value at all.
type Given struct {
	Field  string
	Values []string
}

// DependenciesOf is the fields of model d:m that depend on others, in the
// order of the models file. Like StatusOf's, a setting that doesn't fit, as
// there may be between two steps, counts as none; CheckDepends refuses it.
func DependenciesOf(f *jsonx.Object, d, m string, cat *catalog.Catalog) []Dependency {
	out, _ := readDepends(f, d, m, cat)
	return out
}

// CheckDepends refuses the first such setting that model d:m cannot have.
func CheckDepends(f *jsonx.Object, d, m string, cat *catalog.Catalog) error {
	_, refused := readDepends(f, d, m, cat)
	return refused
}

func readDepends(f *jsonx.Object, d, m string, cat *catalog.Catalog) (out []Dependency, refused error) {
	model := getModel(f, d, m)
	if model == nil {
		return nil, nil
	}
	r := &statusReader{f: f, d: d, m: m, model: model, cat: cat}
	for _, name := range Fields(model) {
		def, _ := model.Get(name)
		db, err := fieldDB(def)
		if err != nil || db == nil {
			continue // CheckDB refuses it
		}
		dep := Dependency{Field: name}
		for _, key := range dependsKeys {
			v, ok := db.Get(key)
			if !ok {
				continue
			}
			list, why := r.depends(key, name, def, v)
			if why == "" {
				why = r.decided(key, list)
			}
			if why != "" {
				if refused == nil {
					refused = errs.New(errs.UnsupportedSetting, "%s:%s.%s: $db %q: %s", d, m, name, key, why)
				}
				continue
			}
			if key == requiredKey {
				dep.Required = list
			} else {
				dep.Only = list
			}
		}
		if why := r.contradiction(dep); why != "" {
			if refused == nil {
				refused = errs.New(errs.UnsupportedSetting, "%s:%s.%s: $db %q: %s", d, m, name, requiredKey, why)
			}
			dep.Only = nil // one of them can hold
		}
		if dep.Required != nil || dep.Only != nil {
			out = append(out, dep)
		}
	}
	return out, refused
}

// depends reads one setting, and returns why it doesn't fit, or "".
func (r *statusReader) depends(key, name string, def, v any) ([]Given, string) {
	if why := r.whyNotOne(def); why != "" {
		return nil, why
	}
	if !IsNullable(r.f, r.d, def, r.cat) {
		return nil, "the field must be nullable, as it may be empty"
	}
	db, _ := fieldDB(def)
	for _, k := range []string{sinceKey, lastKey} {
		if has(db, k) {
			return nil, fmt.Sprintf("the database fills the field in, by %q", k)
		}
	}
	if key == onlyKey && has(db, defaultKey) {
		return nil, fmt.Sprintf("it can't have a %q, which would fill it in when it must be empty", defaultKey)
	}
	if key == requiredKey {
		if SetOf(r.f, r.d, r.m, name, r.cat) == SetNever {
			return nil, fmt.Sprintf("it has %q: %q, so nobody could fill it in", setKey, SetNever)
		}
		if why := r.emptied(name, def); why != "" {
			return nil, why
		}
	}
	o, isObj := v.(*jsonx.Object)
	if !isObj || o.Len() == 0 {
		return nil, fmt.Sprintf("it must name at least one field, each with a list of its values, or with %q", given)
	}
	var out []Given
	for _, on := range o.Keys() {
		g, why := r.given(key, name, on, mustGet(o, on))
		if why != "" {
			return nil, why
		}
		out = append(out, g)
	}
	return out, ""
}

func (r *statusReader) given(key, name, on string, v any) (Given, string) {
	g := Given{Field: on}
	def, ok := r.model.Get(on)
	switch {
	case strings.Contains(on, "."):
		return g, fmt.Sprintf("%q: it takes only the row's own fields", on)
	case !ok || isMeta(on):
		return g, fmt.Sprintf("there is no field %q", on)
	case on == name:
		return g, "a field can't depend on itself"
	}
	if v != any(given) {
		if _, isList := v.([]any); !isList {
			return g, fmt.Sprintf("%q needs a list of its values, or %q", on, given)
		}
		states, why := r.states(r.d, r.m, on, true)
		if why == "" {
			g.Values, why = values(v, states, on)
		}
		return g, why
	}
	if why := r.whyNotOne(def); why != "" {
		return g, fmt.Sprintf("%q: %s", on, why)
	}
	if !IsNullable(r.f, r.d, def, r.cat) {
		return g, fmt.Sprintf("%q is required, so it is always given", on)
	}
	if key == onlyKey { // the row would then have to go too, or stay as it is
		if why := r.emptied(on, def); why != "" {
			return g, fmt.Sprintf("%q: %s", on, why)
		}
	}
	return g, ""
}

// whyNotOne is why a field isn't one column of the row, or "".
func (r *statusReader) whyNotOne(def any) string {
	if !IsTable(r.model) {
		return "the model has no table"
	}
	switch to := Resolve(r.f, r.d, def, r.cat); {
	case to.Kind == Link && to.Many:
		return "a link to many isn't in the row"
	case to.Kind == Embedded || to.Kind == Virtual:
		return "a field that holds an embedded model can't be in it"
	case to.Kind == Unknown:
		return "the field has no known type"
	}
	return ""
}

// emptied is why the database may empty a field by itself, or "". Where that
// breaks a rule, nobody could leave or delete what the field names.
func (r *statusReader) emptied(name string, def any) string {
	if onDelete, ok := Person(r.f, r.d, r.m, name, r.cat); ok {
		if onDelete != "cascade" {
			return "it is emptied when that person leaves the workspace, so nobody could leave"
		}
		return ""
	}
	if db, _ := fieldDB(def); db != nil && mustGet(db, onDeleteKey) == any("set_null") {
		return `it is emptied when the row that it links to is deleted ("set_null"), so that couldn't be deleted`
	}
	return ""
}

// contradiction is why a field would have to be filled in and empty at once.
func (r *statusReader) contradiction(dep Dependency) string {
	for _, must := range dep.Required {
		for _, may := range dep.Only {
			if must.Field != may.Field || may.Values == nil {
				continue
			}
			have := must.Values
			if have == nil {
				states, _ := r.states(r.d, r.m, must.Field, true)
				for _, s := range states {
					have = append(have, fmt.Sprint(s))
				}
			}
			for _, v := range have {
				if !slices.Contains(may.Values, v) {
					return fmt.Sprintf("while %q is %q it must be given, and %q forbids it", must.Field, v, onlyKey)
				}
			}
		}
	}
	return ""
}

// decided is why a decision (then) on this model would break the rule, or "":
// it sets the status alone, so what fits before must fit after.
func (r *statusReader) decided(key string, list []Given) (why string) {
	_ = eachModel(r.f, func(d, m string, _ *jsonx.Object) error {
		if why != "" {
			return nil
		}
		rules, err := StatusOf(r.f, d, m, r.cat)
		if err != nil || rules.Then == nil {
			return nil
		}
		by := &statusReader{f: r.f, d: d, m: m, model: getModel(r.f, d, m), cat: r.cat}
		to, _ := by.link(rules.Then.Link)
		if to.Domain != r.d || to.Model != r.m {
			return nil
		}
		from := conditionOn(rules.Add, rules.Then.Link, rules.Then.Status)
		after, no := by.statuses(d, m, rules.Then.From)
		if from == nil || no != "" {
			return nil
		}
		for _, g := range list {
			if g.Field != rules.Then.Status || g.Values == nil {
				continue
			}
			holds := func(status string) bool { return slices.Contains(g.Values, status) }
			for _, a := range from.Values {
				for _, b := range after {
					if holds(b) == (key == requiredKey) && holds(a) != holds(b) {
						why = fmt.Sprintf("a new %q takes %q from %q to %q, and can't change this field with it; keep it on %q instead", d+":"+m, g.Field, a, b, d+":"+m)
						return nil
					}
				}
			}
		}
		return nil
	})
	return why
}

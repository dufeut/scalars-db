// Package shapes works out what the data of a models file looks like from
// outside: a row as it is read, what adds one and what changes one. It is plain
// Go values, so that whatever writes them needs to know nothing of $db.
package shapes

import (
	"strings"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
)

// Form is whose view of the data the shapes are.
type Form string

const (
	ForModels Form = "models" // as scalars validates it
	ForTables Form = "tables" // as the columns are, which is what PostgREST and Hasura send
)

// Role is what a shape is for.
type Role string

const (
	Row      Role = "row"
	Create   Role = "create"
	Update   Role = "update"
	Values   Role = "values" // the values of an enum
	Embedded Role = "embedded"
	Virtual  Role = "virtual"
)

// Shape is one type of the data. Values are for the role Values only, and Field
// is then the enum's.
type Shape struct {
	Name, Domain, Model, Field string

	Role   Role
	Fields []Field
	Values []string
}

// Place is where the models file has it: "domain:model", or with a field.
func (s *Shape) Place() string {
	p := s.Domain + ":" + s.Model
	if s.Field != "" {
		p += "." + s.Field
	}
	return p
}

// Field is one field of a shape. Default is a string, json.Number or bool, nil
// for none; Now says that it is the time of the request.
// Moves, in what changes a row, are the values that each may become, nil for any.
type Field struct {
	Name                         string
	Type                         Type
	Required, Nullable, ReadOnly bool
	Default                      any
	Now                          bool
	Moves                        map[string][]string

	enum string // "domain:model.field" of the enum whose values it has, or ""
}

// Kind is what a Type is.
type Kind int

const (
	Scalar Kind = iota
	Ref         // another shape
	List
	Link // the id of a row, or several
)

// Type is what a field holds. Settings are those of models.SettingsOf. Number
// says that a big or exact number, a text in scalars, arrives as a JSON number.
type Type struct {
	Kind      Kind
	Scalar    string // its name in the catalogue
	Ref       string // the name of the shape
	Items     *Type
	To        string // "domain:model"
	Many, One bool
	Settings  map[string]any
	Number    bool
	Raw       bool // a text as Postgres writes it, not as scalars does
	Nullable  bool // of a list's entries only: a field says it itself
}

// Pascal joins snake_case names: "shop" and "line_item" are "ShopLineItem".
func Pascal(parts ...string) string {
	var b strings.Builder
	for _, p := range parts {
		for _, word := range strings.Split(p, "_") {
			if word != "" {
				b.WriteString(strings.ToUpper(word[:1]) + word[1:])
			}
		}
	}
	return b.String()
}

// Build is every shape of the models file f, which must have passed the checks
// of a whole version. They are in the order of the file, each enum after the
// first that uses it. A private model has none, and an embedded one only if
// another shape holds it.
func Build(f *jsonx.Object, form Form, cat *catalog.Catalog) ([]*Shape, error) {
	schema, err := physical.Build(f, cat)
	if err != nil {
		return nil, err
	}
	b := &builder{f: f, form: form, cat: cat, schema: schema, enums: map[string]*Shape{}, held: map[string]bool{}}
	of := map[string][]*Shape{}
	var embedded, all []string
	for _, d := range f.Keys() {
		dom, ok := object(f, d)
		if !ok || strings.HasPrefix(d, "$") {
			continue
		}
		for _, m := range models.Fields(dom) {
			model, ok := object(dom, m)
			if !ok {
				continue
			}
			key := d + ":" + m
			all = append(all, key)
			kind, err := models.KindOf(model)
			if err != nil {
				return nil, err
			}
			switch kind {
			case models.KindTable:
				if of[key], err = b.table(d, m, model); err != nil {
					return nil, err
				}
			case models.KindVirtual:
				of[key] = []*Shape{b.whole(d, m, model, Virtual)}
			default:
				embedded = append(embedded, key)
			}
		}
	}
	// One that is held can hold others.
	for more := true; more; {
		more = false
		for _, key := range embedded {
			if b.held[key] && of[key] == nil {
				d, m, _ := strings.Cut(key, ":")
				dom, _ := object(f, d)
				model, _ := object(dom, m)
				of[key], more = []*Shape{b.whole(d, m, model, Embedded)}, true
			}
		}
	}

	var out []*Shape
	taken := map[string]*Shape{}
	add := func(s *Shape) error {
		if t := taken[s.Name]; t != nil {
			return errs.New(errs.SameName, "%s and %s both give the name %s: rename one", t.Place(), s.Place(), s.Name)
		}
		taken[s.Name] = s
		out = append(out, s)
		return nil
	}
	for _, key := range all {
		var enums []*Shape
		for _, s := range of[key] {
			if err := add(s); err != nil {
				return nil, err
			}
			for _, field := range s.Fields {
				if e := field.enum; e != "" && b.enums[e] != nil {
					enums = append(enums, b.enums[e])
					delete(b.enums, e)
				}
			}
		}
		for _, e := range enums {
			if err := add(e); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func object(o *jsonx.Object, k string) (*jsonx.Object, bool) {
	v, _ := o.Get(k)
	r, ok := v.(*jsonx.Object)
	return r, ok
}

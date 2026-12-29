package models

import (
	"regexp"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

// Kind is what a field really is.
type Kind int

const (
	Unknown Kind = iota
	Link
	Embedded
	Virtual
	List
	Plain
)

// Resolved is what a field really is, after following copies.
type Resolved struct {
	Kind   Kind
	Many   bool // Link: to many
	One    bool // Link: marked one
	Domain string
	Model  string // Embedded, Virtual: the model; Link: the target
	Items  *Resolved
	Type   *catalog.Type
	Def    any    // the definition, after following copies, with the settings that these have of their own
	Source string // "domain:model.field" of the last copy followed, else ""; also "" for an enum with values of its own
}

var refPattern = regexp.MustCompile(`^(?:([a-z][a-z0-9_]*):)?([a-z][a-z0-9_]*)(?:\.([a-z][a-z0-9_]*))?$`)

type ref struct{ domain, model, field string }

// parseRef reads "domain:model.field"; domain and field are optional.
func parseRef(s string) (ref, bool) {
	m := refPattern.FindStringSubmatch(s)
	if m == nil {
		return ref{}, false
	}
	return ref{m[1], m[2], m[3]}, true
}

func (r ref) in(domain string) string {
	if r.domain != "" {
		return r.domain
	}
	return domain
}

// fieldType is the type word of a definition ("" when it has none).
func fieldType(def any) string {
	switch d := def.(type) {
	case string:
		return d
	case *jsonx.Object:
		t, _ := d.Get(typeKey)
		s, _ := t.(string)
		return s
	}
	return ""
}

func flag(def any, key string) bool {
	if o, ok := def.(*jsonx.Object); ok {
		v, _ := o.Get(key)
		return v == true
	}
	return false
}

func getModel(f *jsonx.Object, domain, model string) *jsonx.Object {
	m, err := modelOf(f, domain, model)
	if err != nil {
		return nil
	}
	return m
}

// maxCopies is how many copies are followed: each field walks its whole chain,
// so long chains cost their length squared. A longer one is Unknown.
const maxCopies = 100

// Resolve says what a field really is, following copies ("domain:model.field"),
// at most maxCopies of them.
func Resolve(f *jsonx.Object, domain string, def any, cat *catalog.Catalog) Resolved {
	return resolve(f, domain, def, cat, map[string]bool{}, "")
}

func resolve(f *jsonx.Object, domain string, def any, cat *catalog.Catalog, seen map[string]bool, source string) Resolved {
	typ := fieldType(def)
	base := Resolved{Def: def, Source: source}
	if typ == "link" {
		base.Kind = Link
		base.Many, base.One = flag(def, "many"), flag(def, "one")
		if o, ok := def.(*jsonx.Object); ok {
			to, _ := o.Get("to")
			if s, isStr := to.(string); isStr {
				if r, ok := parseRef(s); ok && r.field == "" {
					base.Domain, base.Model = r.in(domain), r.model
				}
			}
		}
		return base
	}
	if o, ok := def.(*jsonx.Object); ok {
		if items, has := o.Get("items"); has {
			it := resolve(f, domain, items, cat, seen, "")
			base.Kind, base.Items = List, &it
			return base
		}
	}
	if t, ok := cat.Lookup(typ); ok {
		base.Kind, base.Type = Plain, t
		return base
	}
	r, ok := parseRef(typ)
	if !ok {
		return Resolved{}
	}
	d := r.in(domain)
	model := getModel(f, d, r.model)
	if model == nil {
		return Resolved{}
	}
	if r.field == "" {
		switch kind, _ := KindOf(model); kind {
		case KindEmbedded:
			base.Kind = Embedded
		case KindVirtual:
			base.Kind = Virtual
		default:
			return Resolved{}
		}
		base.Domain, base.Model = d, r.model
		return base
	}
	key := d + ":" + r.model + "." + r.field
	src, found := model.Get(r.field)
	if seen[key] || len(seen) == maxCopies || !found || isMeta(r.field) {
		return Resolved{}
	}
	seen[key] = true
	return withOwn(resolve(f, d, src, cat, seen, key), def)
}

// IsNullable reports the field's own `nullable` when set, otherwise that of
// the field it copies.
func IsNullable(f *jsonx.Object, domain string, def any, cat *catalog.Catalog) bool {
	return nullable(f, domain, def, cat, map[string]bool{})
}

func nullable(f *jsonx.Object, domain string, def any, cat *catalog.Catalog, seen map[string]bool) bool {
	if o, ok := def.(*jsonx.Object); ok {
		if v, has := o.Get("nullable"); has {
			if b, isBool := v.(bool); isBool {
				return b
			}
		}
	}
	typ := fieldType(def)
	if _, ok := cat.Lookup(typ); ok || typ == "link" {
		return false
	}
	r, ok := parseRef(typ)
	if !ok || r.field == "" {
		return false
	}
	d := r.in(domain)
	key := d + ":" + r.model + "." + r.field
	model := getModel(f, d, r.model)
	if model == nil || seen[key] || len(seen) == maxCopies || isMeta(r.field) {
		return false
	}
	src, found := model.Get(r.field)
	if !found {
		return false
	}
	seen[key] = true
	return nullable(f, d, src, cat, seen)
}

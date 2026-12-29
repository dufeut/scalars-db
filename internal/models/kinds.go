package models

import (
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

// The kinds of models, as $kind and set_model_kind write them.
const (
	KindTable    = "table"    // has a table; the kind of a model without $kind
	KindEmbedded = "embedded" // stored inside the models that use it
	KindVirtual  = "virtual"  // only checked, never stored
)

func isKind(s string) bool { return s == KindTable || s == KindEmbedded || s == KindVirtual }

func aKind(kind string) string {
	if kind == KindEmbedded {
		return "an " + kind
	}
	return "a " + kind
}

// KindOf is the kind of a model, or an error for a $kind there is not.
func KindOf(model *jsonx.Object) (string, error) {
	v, ok := model.Get(kindKey)
	if !ok {
		return KindTable, nil
	}
	if s, isStr := v.(string); isStr && isKind(s) {
		return s, nil
	}
	return "", bad("$kind must be table, embedded or virtual, not %s", mustMarshalValue(v))
}

// IsTable reports whether a model has a table.
func IsTable(model *jsonx.Object) bool {
	kind, _ := KindOf(model)
	return kind == KindTable
}

// CheckKinds refuses a $ key on a model that nothing here knows, a virtual
// model held by one that is stored, and a link to a model without a table.
// Types and models that do not exist are left to the physical schema.
func CheckKinds(f *jsonx.Object, cat *catalog.Catalog) error {
	for _, d := range f.Keys() {
		v, _ := f.Get(d)
		dom, ok := v.(*jsonx.Object)
		if isMeta(d) || !ok {
			continue
		}
		for _, m := range dom.Keys() {
			v, _ := dom.Get(m)
			model, ok := v.(*jsonx.Object)
			if isMeta(m) || !ok {
				continue
			}
			for _, k := range model.Keys() {
				if isMeta(k) && k != kindKey && k != dbKey {
					return bad("%s:%s: unknown key %q", d, m, k)
				}
			}
			kind, err := KindOf(model)
			if err != nil {
				return bad("%s:%s: %s", d, m, messageOf(err))
			}
			for _, name := range Fields(model) {
				def, _ := model.Get(name)
				if msg := misused(f, d, def, cat, kind != KindVirtual, map[string]bool{}); msg != "" {
					return bad("%s:%s.%s: %s", d, m, name, msg)
				}
			}
		}
	}
	return nil
}

// misused says what is wrong with the kind of the models a field uses, in
// lists and through at most maxCopies copies ("" when nothing is).
func misused(f *jsonx.Object, domain string, def any, cat *catalog.Catalog, stored bool, seen map[string]bool) string {
	if o, ok := def.(*jsonx.Object); ok {
		if items, has := o.Get("items"); has {
			if msg := misused(f, domain, items, cat, stored, seen); msg != "" {
				return msg
			}
		}
	}
	typ := fieldType(def)
	if typ == "link" {
		var s string
		if o, ok := def.(*jsonx.Object); ok { // a bare "link" has no target
			to, _ := o.Get("to")
			s, _ = to.(string)
		}
		r, ok := parseRef(s)
		if !ok || r.field != "" {
			return ""
		}
		target := getModel(f, r.in(domain), r.model)
		if target == nil {
			return ""
		}
		if kind, err := KindOf(target); err == nil && kind != KindTable {
			return "links to " + r.in(domain) + ":" + r.model + ", which has no table"
		}
		return ""
	}
	if _, ok := cat.Lookup(typ); ok || !stored {
		return ""
	}
	r, ok := parseRef(typ)
	if !ok {
		return ""
	}
	d := r.in(domain)
	model := getModel(f, d, r.model)
	if model == nil {
		return ""
	}
	key := d + ":" + r.model
	if r.field != "" {
		key += "." + r.field
	}
	if kind, _ := KindOf(model); kind == KindVirtual {
		return "a stored model cannot hold " + key + ", which is virtual"
	}
	if r.field == "" || seen[key] || len(seen) == maxCopies {
		return ""
	}
	seen[key] = true
	src, _ := model.Get(r.field)
	return misused(f, d, src, cat, stored, seen)
}

// withoutTableKind is a model without a $kind that says table, which means the
// same: replayed models are compared with snapshots, and only one form can match.
func withoutTableKind(model *jsonx.Object) *jsonx.Object {
	if v, _ := model.Get(kindKey); v != KindTable {
		return model
	}
	out := model.Clone()
	out.Delete(kindKey)
	return out
}

func domainWithoutTableKind(dom *jsonx.Object) *jsonx.Object {
	out := dom
	for _, m := range dom.Keys() {
		v, _ := dom.Get(m)
		model, ok := v.(*jsonx.Object)
		if !ok {
			continue
		}
		if n := withoutTableKind(model); n != model {
			if out == dom {
				out = dom.Clone()
			}
			out.Set(m, n)
		}
	}
	return out
}

// WithoutTableKind is f with every $kind that says table left out. f itself
// does not change.
func WithoutTableKind(f *jsonx.Object) *jsonx.Object {
	out := f
	for _, d := range f.Keys() {
		v, _ := f.Get(d)
		dom, ok := v.(*jsonx.Object)
		if isMeta(d) || !ok {
			continue
		}
		if n := domainWithoutTableKind(dom); n != dom {
			if out == f {
				out = f.Clone()
			}
			out.Set(d, n)
		}
	}
	return out
}

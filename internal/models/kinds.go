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
				if msg := misused(f, d, def, cat, kind != KindVirtual); msg != "" {
					return bad("%s:%s.%s: %s", d, m, name, msg)
				}
			}
		}
	}
	return nil
}

// misused says what is wrong with the kind of the model a field uses, looking
// through lists and copies ("" when nothing is).
func misused(f *jsonx.Object, domain string, def any, cat *catalog.Catalog, stored bool) string {
	r := Resolve(f, domain, def, cat)
	for r.Kind == List && r.Items != nil {
		r = *r.Items
	}
	if r.Kind == Link {
		if target := getModel(f, r.Domain, r.Model); target != nil && !IsTable(target) {
			return "links to " + r.Domain + ":" + r.Model + ", which has no table"
		}
	}
	if !stored {
		return ""
	}
	if r.Kind == Virtual {
		return "a stored model cannot hold the virtual model " + r.Domain + ":" + r.Model
	}
	return copiesVirtual(f, domain, def, cat)
}

// copiesVirtual follows the copies of a definition, at most maxCopies.
func copiesVirtual(f *jsonx.Object, domain string, def any, cat *catalog.Catalog) string {
	seen := map[string]bool{}
	for {
		if o, ok := def.(*jsonx.Object); ok {
			if items, has := o.Get("items"); has {
				def = items
				continue
			}
		}
		typ := fieldType(def)
		if _, ok := cat.Lookup(typ); ok || typ == "link" {
			return ""
		}
		r, ok := parseRef(typ)
		if !ok || r.field == "" {
			return ""
		}
		domain = r.in(domain)
		key := domain + ":" + r.model + "." + r.field
		model := getModel(f, domain, r.model)
		if model == nil || seen[key] || len(seen) == maxCopies {
			return ""
		}
		if kind, _ := KindOf(model); kind == KindVirtual {
			return "a stored model cannot copy " + key + " from a virtual model"
		}
		seen[key] = true
		def, _ = model.Get(r.field)
	}
}

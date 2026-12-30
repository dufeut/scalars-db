package models

import (
	"encoding/json"
	"slices"
	"sync"

	"github.com/dufeut/scalars-db/contract"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

type dbCatalogue struct {
	Project map[string][]string      `json:"project"`
	Model   map[string]any           `json:"model"` // key: its values, or a word for what it is
	Field   map[string]fieldValuesOf `json:"field"`
}

// fieldValuesOf is the values of a field's key, by what the field is. It is
// empty for a key that is only described by a word, as a model's may be.
type fieldValuesOf map[string][]string

func (v *fieldValuesOf) UnmarshalJSON(b []byte) error {
	var word string
	if json.Unmarshal(b, &word) == nil {
		return nil
	}
	return json.Unmarshal(b, (*map[string][]string)(v))
}

var (
	dbOnce sync.Once
	dbCat  dbCatalogue
)

// settings returns the embedded $db catalogue, parsed once.
func settings() *dbCatalogue {
	dbOnce.Do(func() {
		if err := json.Unmarshal(contract.DBSettings, &dbCat); err != nil {
			panic("models: broken embedded db-settings.json: " + err.Error())
		}
	})
	return &dbCat
}

// modelAccess lists what a model's access may be.
func (c *dbCatalogue) modelAccess() []string {
	list, _ := c.Model[accessKey].([]any)
	out := make([]string, 0, len(list))
	for _, v := range list {
		s, _ := v.(string)
		out = append(out, s)
	}
	return out
}

// fieldDB returns a field's $db object, or nil when it has none.
func fieldDB(def any) (*jsonx.Object, error) {
	o, ok := def.(*jsonx.Object)
	if !ok {
		return nil, nil
	}
	v, ok := o.Get(dbKey)
	if !ok {
		return nil, nil
	}
	db, isObj := v.(*jsonx.Object)
	if !isObj {
		return nil, bad("$db must be an object")
	}
	return db, nil
}

// withDBKey sets key to value (deleting it when !set) in stored, which the
// caller owns; a rename may change the value later, so it is a copy. It
// reports whether anything is left.
func withDBKey(stored *jsonx.Object, key string, value any, set bool) bool {
	if set {
		stored.Set(key, jsonxClone(value))
	} else {
		stored.Delete(key)
	}
	return stored.Len() > 0
}

func storedMatches(stored *jsonx.Object, key string, want any, wantSet bool) bool {
	got, ok := stored.Get(key)
	if !wantSet {
		return !ok
	}
	return ok && jsonx.Equal(got, want)
}

// applySetDB is structure-only: it never asks the catalogue for allowed
// values, so a stale setting still replays.
func applySetDB(f *jsonx.Object, s Step) error {
	if s.Target.Project {
		if _, ok := settings().Project[s.Key]; !ok {
			return bad("Unknown setting %q", s.Key)
		}
		stored := jsonx.NewObject()
		if v, ok := f.Get(dbKey); ok {
			o, isObj := v.(*jsonx.Object)
			if !isObj {
				return bad("$db must be an object")
			}
			stored = o
		}
		if !storedMatches(stored, s.Key, s.From, s.FromSet) {
			return bad("Setting %q is not what the step expects", s.Key)
		}
		if withDBKey(stored, s.Key, s.To, s.ToSet) {
			f.Set(dbKey, stored)
		} else {
			f.Delete(dbKey)
		}
		return nil
	}
	if s.Target.Field == "" {
		return applySetModelDB(f, s)
	}
	t := s.Target
	def, err := modelOf(f, t.Domain, t.Model)
	if err != nil {
		return err
	}
	cur, ok := def.Get(t.Field)
	if isMeta(t.Field) || !ok {
		return bad("No field \"%s.%s\"", t.Model, t.Field)
	}
	if _, known := settings().Field[s.Key]; !known {
		return bad("Unknown setting %q", s.Key)
	}
	stored, err := fieldDB(cur)
	if err != nil {
		return err
	}
	if stored == nil {
		stored = jsonx.NewObject()
	}
	if !storedMatches(stored, s.Key, s.From, s.FromSet) {
		return bad("Setting %q of \"%s.%s\" is not what the step expects", s.Key, t.Model, t.Field)
	}
	left := withDBKey(stored, s.Key, s.To, s.ToSet)
	var out *jsonx.Object
	switch c := cur.(type) {
	case string:
		out = jsonx.NewObject()
		out.Set(typeKey, c)
	case *jsonx.Object:
		out = c
		out.Delete(dbKey)
	default:
		return bad("Field \"%s.%s\" is not a field definition", t.Model, t.Field)
	}
	if left {
		out.Set(dbKey, stored)
	}
	// A definition that is only its type collapses to the string.
	if out.Len() == 1 {
		if str, isStr := mustGet(out, typeKey).(string); isStr {
			def.Set(t.Field, str)
			return nil
		}
	}
	def.Set(t.Field, out)
	return nil
}

func mustGet(o *jsonx.Object, k string) any {
	v, _ := o.Get(k)
	return v
}

// fieldValues lists the values a $db key may take on a field, or nil when the
// key does not apply to it.
func fieldValues(f *jsonx.Object, domain string, def any, key string, cat *catalog.Catalog) []string {
	r := Resolve(f, domain, def, cat)
	rules := settings().Field[key]
	switch key {
	case "store":
		if r.Kind == Embedded {
			return rules["value"]
		}
		if r.Kind == List && r.Items != nil && r.Items.Kind == Plain {
			return rules["list_of_plain"]
		}
	case "on_delete":
		if r.Kind == Link && r.Many {
			return rules["many_link"]
		}
		if r.Kind == Link {
			if IsNullable(f, domain, def, cat) {
				return rules["nullable_link"]
			}
			return rules["link"]
		}
		if db, _ := fieldDB(def); db != nil && has(db, personKey) && isText(r) {
			if IsNullable(f, domain, def, cat) {
				return rules["nullable_person"]
			}
			return rules["person"]
		}
	case "person":
		if isText(r) {
			return rules["string"]
		}
	case setKey:
		if r.Kind != Link || !r.Many {
			return rules["stored"]
		}
	}
	return nil
}

func unsupported(place, key string, value any) error {
	return errs.New(errs.UnsupportedSetting, "$db %q = %v is not supported at %s", key, value, place)
}

func checkSettings(db *jsonx.Object, place string, allowed func(key string) []string) error {
	for _, key := range db.Keys() {
		v, _ := db.Get(key)
		s, isStr := v.(string)
		if !isStr || !slices.Contains(allowed(key), s) {
			return unsupported(place, key, mustMarshalValue(v))
		}
	}
	return nil
}

func mustMarshalValue(v any) string {
	b, err := jsonx.Marshal(v)
	if err != nil {
		return "?"
	}
	return string(b)
}

// CheckDB refuses any $db key or value the catalogue does not allow for its
// place: the project, a model or a field. A virtual model is
// never stored, so its fields take none.
func CheckDB(f *jsonx.Object, cat *catalog.Catalog) error {
	for _, d := range f.Keys() {
		v, _ := f.Get(d)
		o, isObj := v.(*jsonx.Object)
		if d == dbKey {
			if !isObj {
				return unsupported("the project", dbKey, mustMarshalValue(v))
			}
			if err := checkSettings(o, "the project", func(k string) []string { return settings().Project[k] }); err != nil {
				return err
			}
			continue
		}
		if isMeta(d) || !isObj {
			continue
		}
		for _, m := range o.Keys() {
			mv, _ := o.Get(m)
			if m == dbKey {
				return unsupported(d, dbKey, mustMarshalValue(mv))
			}
			model, isModel := mv.(*jsonx.Object)
			if !isModel {
				continue
			}
			if v, ok := model.Get(dbKey); ok {
				db, isDB := v.(*jsonx.Object)
				if !isDB {
					return unsupported(d+":"+m, dbKey, mustMarshalValue(v))
				}
				for _, key := range db.Keys() {
					if _, known := settings().Model[key]; !known {
						return unsupported(d+":"+m, key, mustMarshalValue(mustGet(db, key)))
					}
				}
			}
			if err := CheckUnique(f, d, m, cat); err != nil {
				return err
			}
			kind, _ := KindOf(model)
			virtual := kind == KindVirtual
			for _, name := range Fields(model) {
				def, _ := model.Get(name)
				db, err := fieldDB(def)
				if err != nil {
					return errs.New(errs.UnsupportedSetting, "%s:%s.%s: %v", d, m, name, err)
				}
				if err := nestedDB(def, d+":"+m+"."+name); err != nil {
					return err
				}
				if db == nil {
					continue
				}
				place := d + ":" + m + "." + name
				if has(db, defaultKey) {
					if err := checkDefault(f, d, m, name, cat); err != nil {
						return err
					}
				}
				db = db.Clone()
				for _, key := range slices.Concat([]string{defaultKey}, statusFieldKeys, dependsKeys) { // checked on their own
					db.Delete(key)
				}
				if err := checkSettings(db, place, func(k string) []string {
					if virtual {
						return nil
					}
					return fieldValues(f, d, def, k, cat)
				}); err != nil {
					return err
				}
			}
		}
	}
	if err := CheckAccess(f, cat); err != nil {
		return err
	}
	return eachModel(f, func(d, m string, _ *jsonx.Object) error {
		if err := CheckStatus(f, d, m, cat); err != nil {
			return err
		}
		return CheckDepends(f, d, m, cat)
	})
}

// eachModel calls do for the models of f, in order, until one gives an error.
func eachModel(f *jsonx.Object, do func(d, m string, model *jsonx.Object) error) error {
	for _, d := range f.Keys() {
		dom, err := domainOf(f, d)
		if err != nil {
			continue
		}
		for _, m := range dom.Keys() {
			if model := getModel(f, d, m); model != nil && !isMeta(m) {
				if err := do(d, m, model); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// nestedDB refuses a $db on a nested definition (items, at any depth):
// settings belong to the field. Other keys hold data, not definitions, so a
// "$db" inside them is left alone.
func nestedDB(def any, place string) error {
	for {
		o, ok := def.(*jsonx.Object)
		if !ok {
			return nil
		}
		items, ok := o.Get("items")
		if !ok {
			return nil
		}
		place += ".items"
		if io, isObj := items.(*jsonx.Object); isObj {
			if v, has := io.Get(dbKey); has {
				return unsupported(place, dbKey, mustMarshalValue(v))
			}
		}
		def = items
	}
}

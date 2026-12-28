package models

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

const uniqueKey = "unique"

// maxTogether is Postgres's limit on the columns of an index.
const maxTogether = 32

// readUnique reads a unique list: each entry is a field, or a list of two or
// more that are unique together.
func readUnique(v any) ([][]string, bool) {
	list, ok := v.([]any)
	if !ok || len(list) == 0 {
		return nil, false
	}
	out := make([][]string, 0, len(list))
	for _, e := range list {
		names := []any{e}
		if together, isList := e.([]any); isList {
			if len(together) < 2 {
				return nil, false
			}
			names = together
		}
		entry := make([]string, len(names))
		for i, n := range names {
			if entry[i], ok = n.(string); !ok || entry[i] == "" {
				return nil, false
			}
		}
		out = append(out, entry)
	}
	return out, true
}

// modelDB returns a model's $db, or nil when it has none.
func modelDB(model *jsonx.Object) (*jsonx.Object, error) {
	v, ok := model.Get(dbKey)
	if !ok {
		return nil, nil
	}
	db, isObj := v.(*jsonx.Object)
	if !isObj {
		return nil, errs.New(errs.UnsupportedSetting, "$db must be an object")
	}
	return db, nil
}

// Uniques lists what is unique in a model: each entry is one field, or several
// that are unique together, in the order of the index.
func Uniques(model *jsonx.Object) ([][]string, error) {
	db, err := modelDB(model)
	if err != nil || db == nil {
		return nil, err
	}
	v, ok := db.Get(uniqueKey)
	if !ok {
		return nil, nil
	}
	list, ok := readUnique(v)
	if !ok {
		return nil, errs.New(errs.UnsupportedSetting, "$db %q must be a list of fields, or of lists of two or more", uniqueKey)
	}
	return list, nil
}

// CheckUnique refuses a unique list that model d:m cannot have.
func CheckUnique(f *jsonx.Object, d, m string, cat *catalog.Catalog) error {
	_, why, err := splitUniques(f, d, m, cat)
	if err == nil && why != "" {
		err = errs.New(errs.UnsupportedSetting, "%s:%s: $db %q: %s", d, m, uniqueKey, why)
	}
	return err
}

// FittingUniques lists what is unique in model d:m without what it cannot
// have. Between two steps of a revision an entry may not fit: its field has a
// new type, and a later step takes it out. A whole version is checked by
// CheckUnique.
func FittingUniques(f *jsonx.Object, d, m string, cat *catalog.Catalog) ([][]string, error) {
	fit, _, err := splitUniques(f, d, m, cat)
	return fit, err
}

// splitUniques returns the entries that fit, and why the first other one
// does not.
func splitUniques(f *jsonx.Object, d, m string, cat *catalog.Catalog) (fit [][]string, why string, err error) {
	model, err := modelOf(f, d, m)
	if err != nil {
		return nil, "", err
	}
	entries, err := Uniques(model)
	if err != nil {
		return nil, "", errs.New(errs.UnsupportedSetting, "%s:%s: %s", d, m, messageOf(err))
	}
	if entries == nil {
		return nil, "", nil
	}
	if !IsTable(model) {
		return nil, "the model has no table", nil
	}
	most := maxTogether
	if AccessOf(f, d, m) == AccessWorkspace {
		most-- // the workspace is in the index too
	}
	seen := map[string]bool{}
	for _, e := range entries {
		sorted := slices.Sorted(slices.Values(e))
		key := strings.Join(sorted, "\x00")
		refused := ""
		switch {
		case len(e) > most:
			refused = fmt.Sprintf("%d fields together; Postgres allows %d", len(e), most)
		case len(slices.Compact(sorted)) != len(e):
			refused = "a field is twice in " + strings.Join(e, ", ")
		case seen[key]:
			refused = strings.Join(e, ", ") + " is listed twice"
		}
		for _, name := range e {
			if refused == "" {
				refused = whyNotUnique(f, d, model, name, cat)
			}
		}
		if refused == "" {
			seen[key] = true
			fit = append(fit, e)
		} else if why == "" {
			why = refused
		}
	}
	return fit, why, nil
}

// whyNotUnique is why a field cannot be in an entry, or "".
func whyNotUnique(f *jsonx.Object, d string, model *jsonx.Object, name string, cat *catalog.Catalog) string {
	def, ok := model.Get(name)
	if !ok || isMeta(name) {
		return fmt.Sprintf("there is no field %q", name)
	}
	r := Resolve(f, d, def, cat)
	switch {
	case r.Kind == Link && r.One:
		return fmt.Sprintf("%q links to one, so it is unique already", name)
	case r.Kind == Link && !r.Many, r.Kind == Plain && r.Type.PG.Type != "jsonb":
		return ""
	}
	return fmt.Sprintf("%q is not a single value that can be compared", name)
}

// inUnique reports whether field is in a unique entry of the model.
func inUnique(model *jsonx.Object, field string) (bool, error) {
	entries, err := Uniques(model)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(entries, func(e []string) bool { return slices.Contains(e, field) }), nil
}

// renameInUnique renames a field in the model's list, which it replaces: a
// step may hold the old one.
func renameInUnique(model *jsonx.Object, from, to string) error {
	if found, err := inUnique(model, from); err != nil || !found {
		return err
	}
	db, err := modelDB(model)
	if err != nil {
		return err
	}
	v, _ := db.Get(uniqueKey)
	db.Set(uniqueKey, renamedIn(v, from, to))
	return nil
}

func renamedIn(v any, from, to string) any {
	if list, ok := v.([]any); ok {
		out := make([]any, len(list))
		for i, e := range list {
			out[i] = renamedIn(e, from, to)
		}
		return out
	}
	if v == any(from) {
		return to
	}
	return v
}

// applySetModelDB sets or clears a setting of a model. $db goes right after
// $kind, before the fields.
func applySetModelDB(f *jsonx.Object, s Step) error {
	t := s.Target
	model, err := modelOf(f, t.Domain, t.Model)
	if err != nil {
		return err
	}
	if _, known := settings().Model[s.Key]; !known {
		return bad("Unknown setting %q", s.Key)
	}
	db, err := modelDB(model)
	if err != nil {
		return err
	}
	if db == nil {
		db = jsonx.NewObject()
	}
	if !storedMatches(db, s.Key, s.From, s.FromSet) {
		return bad("Setting %q of \"%s:%s\" is not what the step expects", s.Key, t.Domain, t.Model)
	}
	left := withDBKey(db, s.Key, s.To, s.ToSet)
	model.Delete(dbKey)
	if left {
		at := 0
		if has(model, kindKey) {
			at = 1
		}
		model.Insert(dbKey, db, at)
	}
	return nil
}

package models

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

const (
	dbKey   = "$db"
	kindKey = "$kind"
	typeKey = "type"
)

func isMeta(k string) bool { return strings.HasPrefix(k, "$") }

func domainOf(f *jsonx.Object, d string) (*jsonx.Object, error) {
	if !isMeta(d) {
		if v, ok := f.Get(d); ok {
			if o, isObj := v.(*jsonx.Object); isObj {
				return o, nil
			}
		}
	}
	return nil, bad("No domain %q", d)
}

func modelOf(f *jsonx.Object, d, m string) (*jsonx.Object, error) {
	models, err := domainOf(f, d)
	if err != nil {
		return nil, err
	}
	if v, ok := models.Get(m); ok {
		if o, isObj := v.(*jsonx.Object); isObj {
			return o, nil
		}
	}
	return nil, bad("No model \"%s:%s\"", d, m)
}

func has(o *jsonx.Object, k string) bool {
	_, ok := o.Get(k)
	return ok
}

// Fields lists the field names of a model, in order, skipping $ keys.
func Fields(model *jsonx.Object) []string {
	var out []string
	for _, k := range model.Keys() {
		if !isMeta(k) {
			out = append(out, k)
		}
	}
	return out
}

// keyIndex is the position among all keys of field number i (the end if none).
func keyIndex(def *jsonx.Object, i int) int {
	fields := Fields(def)
	keys := def.Keys()
	if i >= 0 && i < len(fields) {
		if at := slices.Index(keys, fields[i]); at >= 0 {
			return at
		}
	}
	return len(keys)
}

func namesOf(v any) []string {
	list, _ := v.([]any)
	out := make([]string, len(list))
	for i, e := range list {
		out[i], _ = e.(string)
	}
	return out
}

// ApplyStep returns f with the step applied. It never changes f.
func ApplyStep(f *jsonx.Object, s Step) (*jsonx.Object, error) {
	out, _, err := ApplyRun(f, []Step{s})
	return out, err
}

// ApplyRun returns f with the steps applied in order, or the index of the
// step that fails and its error. It never changes f.
func ApplyRun(f *jsonx.Object, steps []Step) (*jsonx.Object, int, error) {
	out := f.Clone()
	for i, s := range steps {
		if err := applyInPlace(out, s); err != nil {
			return nil, i, err
		}
	}
	return out, 0, nil
}

// ApplySteps is ApplyRun with an error that names the failing step.
func ApplySteps(f *jsonx.Object, steps []Step) (*jsonx.Object, error) {
	out, i, err := ApplyRun(f, steps)
	if err != nil {
		e := &errs.Error{Code: errs.InvalidBundle, Message: fmt.Sprintf("step %d (%s): %s", i+1, steps[i].Kind, messageOf(err)), Err: err}
		if ee, ok := err.(*errs.Error); ok {
			e.Code = ee.Code
		}
		return nil, e
	}
	return out, nil
}

func messageOf(err error) string {
	if e, ok := err.(*errs.Error); ok {
		return e.Message
	}
	return err.Error()
}

func applyInPlace(f *jsonx.Object, s Step) error {
	switch s.Kind {
	case "add_domain":
		if isMeta(s.Name) || has(f, s.Name) {
			return bad("Domain %q exists or is reserved", s.Name)
		}
		f.Set(s.Name, s.Contents.Clone())
	case "remove_domain":
		d, err := domainOf(f, s.Name)
		if err != nil {
			return err
		}
		if !jsonx.Equal(d, s.Contents) {
			return bad("Domain %q differs from the step", s.Name)
		}
		f.Delete(s.Name)
	case "rename_domain":
		if _, err := domainOf(f, s.From.(string)); err != nil {
			return err
		}
		from, to := s.From.(string), s.To.(string)
		if isMeta(to) {
			return bad("%q is reserved, not a domain name", to)
		}
		return renameAndRewrite(f, s, "rename domain "+from, func() error { return renameKey(f, from, to) })
	case "add_model":
		models, err := domainOf(f, s.Domain)
		if err != nil {
			return err
		}
		if isMeta(s.Name) || has(models, s.Name) {
			return bad("Model \"%s:%s\" exists", s.Domain, s.Name)
		}
		models.Insert(s.Name, s.Definition.(*jsonx.Object).Clone(), s.Index)
	case "remove_model":
		def, err := modelOf(f, s.Domain, s.Name)
		if err != nil {
			return err
		}
		if !jsonx.Equal(def, s.Definition) {
			return bad("Model \"%s:%s\" differs from the step", s.Domain, s.Name)
		}
		models, _ := domainOf(f, s.Domain)
		models.Delete(s.Name)
	case "rename_model":
		if _, err := domainOf(f, s.Domain); err != nil {
			return err
		}
		from, to := s.From.(string), s.To.(string)
		if isMeta(to) {
			return bad("%q is reserved, not a model name", to)
		}
		return renameAndRewrite(f, s, "rename model "+from, func() error {
			models, err := domainOf(f, s.Domain)
			if err != nil {
				return err
			}
			return renameKey(models, from, to)
		})
	case "set_model_kind":
		def, err := modelOf(f, s.Domain, s.Model)
		if err != nil {
			return err
		}
		kind, err := KindOf(def)
		if err != nil {
			return err
		}
		if kind != s.From {
			return bad("Model \"%s:%s\" is not %s model", s.Domain, s.Model, aKind(s.From.(string)))
		}
		// Canonical form: $kind is the first key, and left out for a table.
		def.Delete(kindKey)
		if s.To != KindTable {
			def.Insert(kindKey, s.To, 0)
		}
	case "add_field":
		def, err := modelOf(f, s.Domain, s.Model)
		if err != nil {
			return err
		}
		if has(def, s.Name) || isMeta(s.Name) {
			return bad("Field \"%s.%s\" exists", s.Model, s.Name)
		}
		count := len(Fields(def))
		if s.Index < 0 || s.Index > count {
			return bad("Field index %d is outside 0..%d in %q", s.Index, count, s.Model)
		}
		def.Insert(s.Name, jsonxClone(s.Definition), keyIndex(def, s.Index))
	case "remove_field":
		def, err := modelOf(f, s.Domain, s.Model)
		if err != nil {
			return err
		}
		cur, ok := def.Get(s.Name)
		if isMeta(s.Name) || !ok {
			return bad("No field \"%s.%s\"", s.Model, s.Name)
		}
		if !jsonx.Equal(cur, s.Definition) {
			return bad("Field \"%s.%s\" differs from the step", s.Model, s.Name)
		}
		if used, err := inUnique(def, s.Name); err != nil {
			return err
		} else if used {
			return bad("\"%s:%s.%s\" is unique; change that first", s.Domain, s.Model, s.Name)
		}
		if place, err := usedInStatus(f, s.Domain, s.Model, s.Name); err != nil {
			return err
		} else if place != "" {
			return bad("\"%s:%s.%s\": %s; change that first", s.Domain, s.Model, s.Name, place)
		}
		def.Delete(s.Name)
	case "rename_field":
		if _, err := modelOf(f, s.Domain, s.Model); err != nil {
			return err
		}
		from, to := s.From.(string), s.To.(string)
		if isMeta(from) || isMeta(to) {
			return bad("%q and %q must be field names, not $-keys", from, to)
		}
		return renameAndRewrite(f, s, "rename field "+from, func() error {
			def, err := modelOf(f, s.Domain, s.Model)
			if err != nil {
				return err
			}
			if err := renameKey(def, from, to); err != nil {
				return err
			}
			return renameInUnique(def, from, to)
		})
	case "change_field":
		def, err := modelOf(f, s.Domain, s.Model)
		if err != nil {
			return err
		}
		cur, ok := def.Get(s.Name)
		if isMeta(s.Name) || !ok {
			return bad("No field \"%s.%s\"", s.Model, s.Name)
		}
		if !jsonx.Equal(cur, s.From) {
			return bad("Field \"%s.%s\" is not what the step expects", s.Model, s.Name)
		}
		def.Set(s.Name, jsonxClone(s.To))
	case "reorder_fields":
		return reorder(f, s)
	case "set_db":
		return applySetDB(f, s)
	default:
		return bad("Unknown step kind %q", s.Kind)
	}
	return nil
}

func jsonxClone(v any) any {
	if o, ok := v.(*jsonx.Object); ok {
		return o.Clone()
	}
	return v
}

// reorder keeps the $ keys first, then the fields in the order of s.To.
func reorder(f *jsonx.Object, s Step) error {
	def, err := modelOf(f, s.Domain, s.Model)
	if err != nil {
		return err
	}
	if !slices.Equal(Fields(def), namesOf(s.From)) {
		return bad("Fields of \"%s:%s\" are not in the order the step expects", s.Domain, s.Model)
	}
	next := jsonx.NewObject()
	for _, k := range def.Keys() {
		if isMeta(k) {
			v, _ := def.Get(k)
			next.Set(k, v)
		}
	}
	for _, k := range namesOf(s.To) {
		if !has(def, k) || isMeta(k) || has(next, k) {
			return bad("Bad field order: %q", k)
		}
		v, _ := def.Get(k)
		next.Set(k, v)
	}
	if next.Len() != def.Len() {
		return bad("Bad field order: not a permutation")
	}
	models, _ := domainOf(f, s.Domain)
	models.Set(s.Model, next)
	return nil
}

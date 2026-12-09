package models

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

const (
	dbKey    = "$db"
	valueKey = "$value"
	typeKey  = "type"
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

// same is jsonx.Equal for any value. jsonx.Equal refuses a bare scalar (the
// canonicalizer wants an object or array at the top), so both sides are wrapped.
func same(a, b any) bool { return jsonx.Equal([]any{a}, []any{b}) }

func has(o *jsonx.Object, k string) bool {
	_, ok := o.Get(k)
	return ok
}

// renameKey is the Studio's renameKey: it refuses a missing key and an
// existing target (a rename onto itself is a no-op).
func renameKey(o *jsonx.Object, from, to string) error {
	if !has(o, from) {
		return fmt.Errorf("renameKey: no key %q", from)
	}
	if from == to {
		return nil
	}
	if has(o, to) {
		return fmt.Errorf("renameKey: key %q already exists", to)
	}
	o.Rename(from, to)
	return nil
}

func getIn(node any, path []any) (any, bool) {
	cur := node
	for _, k := range path {
		switch c := cur.(type) {
		case *jsonx.Object:
			key, ok := k.(string)
			if !ok {
				return nil, false
			}
			v, found := c.Get(key)
			if !found {
				return nil, false
			}
			cur = v
		case []any:
			i, ok := k.(int)
			if !ok || i < 0 || i >= len(c) {
				return nil, false
			}
			cur = c[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

// setIn sets the value at path inside node, which the caller owns, and
// returns the new node (value itself when path is empty).
func setIn(node any, path []any, value string) any {
	if len(path) == 0 {
		return value
	}
	switch c := node.(type) {
	case *jsonx.Object:
		key := path[0].(string)
		v, _ := c.Get(key)
		c.Set(key, setIn(v, path[1:], value))
	case []any:
		i := path[0].(int)
		c[i] = setIn(c[i], path[1:], value)
	}
	return node
}

func siteName(rw Rewrite) string {
	parts := make([]string, len(rw.Path))
	for i, p := range rw.Path {
		parts[i] = fmt.Sprint(p)
	}
	return fmt.Sprintf("%s:%s.%s[%s]", rw.Domain, rw.Model, rw.Field, strings.Join(parts, "."))
}

// applyRewrites changes the references in place (f is the caller's copy).
// "forward" turns From into To; otherwise To back into From.
func applyRewrites(f *jsonx.Object, rewrites []Rewrite, forward bool) error {
	for _, rw := range rewrites {
		def, err := modelOf(f, rw.Domain, rw.Model)
		if err != nil || !has(def, rw.Field) {
			return fmt.Errorf("applyRewrites: missing site %s", siteName(rw))
		}
		expected, value := rw.To, rw.From
		if forward {
			expected, value = rw.From, rw.To
		}
		fd, _ := def.Get(rw.Field)
		if got, ok := getIn(fd, rw.Path); !ok || got != any(expected) {
			return fmt.Errorf("applyRewrites: site %s does not hold %q", siteName(rw), expected)
		}
		def.Set(rw.Field, setIn(fd, rw.Path, value))
	}
	return nil
}

// renameAndRewrite: forward renames then rewrites; reversed undoes the
// rewrites (the file still has the forward names) then renames.
func renameAndRewrite(f *jsonx.Object, s Step, what string, rename func() error) error {
	run := func() error {
		if s.Reversed {
			if err := applyRewrites(f, s.Rewrites, false); err != nil {
				return err
			}
			return rename()
		}
		if err := rename(); err != nil {
			return err
		}
		return applyRewrites(f, s.Rewrites, true)
	}
	if err := run(); err != nil {
		return bad("%s: %v", what, err)
	}
	return nil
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

// IsEntity reports whether a model is an entity (not a $value model).
func IsEntity(model *jsonx.Object) bool {
	v, _ := model.Get(valueKey)
	return v != true
}

func kindOf(model *jsonx.Object) string {
	if IsEntity(model) {
		return "entity"
	}
	return "value"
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
	out := f.Clone()
	if err := applyInPlace(out, s); err != nil {
		return nil, err
	}
	return out, nil
}

// ApplySteps applies the steps in order. The error names the failing step.
func ApplySteps(f *jsonx.Object, steps []Step) (*jsonx.Object, error) {
	cur := f
	for i, s := range steps {
		next, err := ApplyStep(cur, s)
		if err != nil {
			e := &errs.Error{Code: errs.InvalidBundle, Message: fmt.Sprintf("step %d (%s): %s", i+1, s.Kind, messageOf(err)), Err: err}
			if ee, ok := err.(*errs.Error); ok {
				e.Code = ee.Code
			}
			return nil, e
		}
		cur = next
	}
	return cur.Clone(), nil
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
		if !same(d, s.Contents) {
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
		if !same(def, s.Definition) {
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
		if kindOf(def) != s.From {
			return bad("Model \"%s:%s\" is not a %s model", s.Domain, s.Model, s.From)
		}
		// Canonical form: $value is the first key and only ever true.
		if s.To == "value" {
			def.Insert(valueKey, true, 0)
		} else {
			def.Delete(valueKey)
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
		if !same(cur, s.Definition) {
			return bad("Field \"%s.%s\" differs from the step", s.Model, s.Name)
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
			return renameKey(def, from, to)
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
		if !same(cur, s.From) {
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

// Package models replays the Studio's model-level steps on a models file and
// resolves what each field really is. It follows the Studio's TypeScript
// (steps.ts, resolve.ts, db.ts) step for step, including where it refuses.
package models

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

// Step is one change to a models file, as stored in a bundle. Which fields are
// set depends on Kind; From and To hold a name, a field definition, a model
// kind or a []any of field names.
type Step struct {
	Kind, Domain, Model, Name, Key string
	From, To, Definition, Backfill any
	HasBackfill, Reversed          bool
	Contents                       *jsonx.Object
	Index                          int
	Rewrites                       []Rewrite
	Target                         DBTarget
	FromSet, ToSet                 bool // set_db: From/To are present
}

// Rewrite is a reference changed by a rename. The location uses the names as
// they are after the forward rename.
type Rewrite struct {
	Domain, Model, Field string
	Path                 []any // string keys and int indexes
	From, To             string
}

// DBTarget is where a set_db step applies: the project, a model (Field is
// empty) or a field.
type DBTarget struct {
	Project              bool
	Domain, Model, Field string
}

func bad(format string, args ...any) error {
	return errs.New(errs.InvalidBundle, format, args...)
}

type reader struct {
	o    *jsonx.Object
	kind string
	err  error
}

func (r *reader) fail(k, want string) {
	if r.err == nil {
		r.err = bad("step %s: %q must be %s", r.kind, k, want)
	}
}

func (r *reader) str(k string) string {
	v, ok := r.o.Get(k)
	s, isStr := v.(string)
	if !ok || !isStr || s == "" {
		r.fail(k, "a non-empty string")
		return ""
	}
	return s
}

func (r *reader) object(k string) *jsonx.Object {
	v, _ := r.o.Get(k)
	o, ok := v.(*jsonx.Object)
	if !ok {
		r.fail(k, "an object")
	}
	return o
}

// asInt reads a JSON number that is an integer, as Number.isInteger does:
// 1, 1.0 and 1e0 are all 1.
func asInt(v any) (int, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(n.String(), 64)
	if err != nil || f != math.Trunc(f) || f < math.MinInt32 || f > math.MaxInt32 {
		return 0, false
	}
	return int(f), true
}

func (r *reader) integer(k string) int {
	v, _ := r.o.Get(k)
	if i, ok := asInt(v); ok {
		return i
	}
	r.fail(k, "an integer")
	return 0
}

func (r *reader) any(k string) any {
	v, ok := r.o.Get(k)
	if !ok {
		r.fail(k, "present")
	}
	return v
}

func validFieldDef(v any) bool {
	switch d := v.(type) {
	case string:
		return true
	case *jsonx.Object:
		t, _ := d.Get("type")
		_, ok := t.(string)
		return ok
	}
	return false
}

func (r *reader) fieldDef(k string) any {
	v := r.any(k)
	if r.err == nil && !validFieldDef(v) {
		r.fail(k, "a field definition")
	}
	return v
}

func (r *reader) names(k string) []any {
	v, _ := r.o.Get(k)
	list, ok := v.([]any)
	if ok {
		for _, e := range list {
			if s, isStr := e.(string); !isStr || s == "" {
				ok = false
			}
		}
	}
	if !ok {
		r.fail(k, "a list of names")
	}
	return list
}

func (r *reader) modelKind(k string) string {
	s := r.str(k)
	if r.err == nil && !isKind(s) {
		r.fail(k, "table, embedded or virtual")
	}
	return s
}

func (r *reader) rewrites() []Rewrite {
	v, _ := r.o.Get("rewrites")
	list, ok := v.([]any)
	if !ok {
		r.fail("rewrites", "a list")
		return nil
	}
	var out []Rewrite
	for _, e := range list {
		ro, isObj := e.(*jsonx.Object)
		if !isObj {
			r.fail("rewrites", "a list of objects")
			return nil
		}
		sub := &reader{o: ro, kind: r.kind + " rewrite"}
		at := sub.object("at")
		var rw Rewrite
		rw.From, rw.To = sub.str("from"), sub.str("to")
		if at != nil {
			ar := &reader{o: at, kind: r.kind + " rewrite at"}
			rw.Domain, rw.Model, rw.Field = ar.str("domain"), ar.str("model"), ar.str("field")
			pv, _ := at.Get("path")
			path, isList := pv.([]any)
			if !isList {
				ar.fail("path", "a list")
			}
			for _, p := range path {
				switch x := p.(type) {
				case string:
					rw.Path = append(rw.Path, x)
				case json.Number:
					i, ok := asInt(x)
					if !ok {
						ar.fail("path", "keys and integer indexes")
					}
					rw.Path = append(rw.Path, i)
				default:
					ar.fail("path", "keys and integer indexes")
				}
			}
			if ar.err != nil {
				sub.err = ar.err
			}
		}
		if sub.err != nil {
			r.err = sub.err
			return nil
		}
		out = append(out, rw)
	}
	return out
}

func (r *reader) target() DBTarget {
	t := r.object("target")
	if t == nil {
		return DBTarget{}
	}
	tr := &reader{o: t, kind: r.kind + " target"}
	switch lv, _ := t.Get("level"); lv {
	case "project":
		return DBTarget{Project: true}
	case "model":
		out := DBTarget{Domain: tr.str("domain"), Model: tr.str("model")}
		if tr.err != nil {
			r.err = tr.err
		}
		return out
	case "field":
		out := DBTarget{Domain: tr.str("domain"), Model: tr.str("model"), Field: tr.str("field")}
		if tr.err != nil {
			r.err = tr.err
		}
		return out
	}
	r.fail("target.level", "project, model or field")
	return DBTarget{}
}

// objectSetting is what a setting that is written as an object must be, or ""
// for another one.
func objectSetting(t DBTarget, key string) string {
	switch {
	case t.Project:
	case t.Field == "" && key == deleteKey:
		return "an object, or \"never\""
	case t.Field == "" && (key == addKey || key == changeKey || key == thenKey),
		t.Field != "" && (key == movesKey || key == needsKey || key == sinceKey || slices.Contains(dependsKeys, key)):
		return "an object"
	}
	return ""
}

// ParseStep reads a step object of a bundle. It checks the shape the Studio
// relies on; keys it does not know are ignored.
func ParseStep(o *jsonx.Object) (Step, error) {
	kv, _ := o.Get("kind")
	kind, _ := kv.(string)
	r := &reader{o: o, kind: kind}
	s := Step{Kind: kind}
	switch kind {
	case "add_domain", "remove_domain":
		s.Name, s.Contents = r.str("name"), r.object("contents")
	case "rename_domain":
		s.From, s.To, s.Rewrites = r.str("from"), r.str("to"), r.rewrites()
	case "add_model", "remove_model":
		s.Domain, s.Name, s.Definition, s.Index = r.str("domain"), r.str("name"), r.object("definition"), r.integer("index")
	case "rename_model":
		s.Domain, s.From, s.To, s.Rewrites = r.str("domain"), r.str("from"), r.str("to"), r.rewrites()
	case "set_model_kind":
		s.Domain, s.Model, s.From, s.To = r.str("domain"), r.str("model"), r.modelKind("from"), r.modelKind("to")
	case "add_field", "remove_field":
		s.Domain, s.Model, s.Name, s.Definition, s.Index = r.str("domain"), r.str("model"), r.str("name"), r.fieldDef("definition"), r.integer("index")
		if bf, ok := o.Get("backfill"); ok && kind == "add_field" {
			s.Backfill, s.HasBackfill = bf, true
		}
	case "rename_field":
		s.Domain, s.Model, s.From, s.To, s.Rewrites = r.str("domain"), r.str("model"), r.str("from"), r.str("to"), r.rewrites()
	case "change_field":
		s.Domain, s.Model, s.Name, s.From, s.To = r.str("domain"), r.str("model"), r.str("name"), r.fieldDef("from"), r.fieldDef("to")
		if bf, ok := o.Get("backfill"); ok {
			s.Backfill, s.HasBackfill = bf, true
		}
	case "reorder_fields":
		s.Domain, s.Model, s.From, s.To = r.str("domain"), r.str("model"), r.names("from"), r.names("to")
	case "set_db":
		s.Target, s.Key = r.target(), r.str("key")
		for _, side := range []struct {
			k   string
			dst *any
			set *bool
		}{{"from", &s.From, &s.FromSet}, {"to", &s.To, &s.ToSet}} {
			if v, ok := o.Get(side.k); ok {
				if want := objectSetting(s.Target, s.Key); want != "" {
					if _, isObj := v.(*jsonx.Object); !isObj && !(s.Key == deleteKey && v == any(deleteNever)) {
						r.fail(side.k, want)
						break
					}
					*side.dst, *side.set = v, true
					continue
				}
				if s.Target.Model != "" && s.Target.Field == "" && s.Key != accessKey {
					if _, isList := readUnique(v); !isList {
						r.fail(side.k, "a list of fields, or of lists of two or more")
						break
					}
					*side.dst, *side.set = v, true
					continue
				}
				if s.Target.Field != "" && s.Key == defaultKey {
					switch v.(type) {
					case string, json.Number, bool:
					default:
						r.fail(side.k, "a string, a number, true or false")
					}
					*side.dst, *side.set = v, true
					continue
				}
				if s.Target.Field != "" && s.Key == lastKey {
					if _, isList := readNames(v); !isList && v != any(lastAny) {
						r.fail(side.k, "a list of fields, or \"any\"")
						break
					}
					*side.dst, *side.set = v, true
					continue
				}
				str, isStr := v.(string)
				if !isStr {
					r.fail(side.k, "a string")
					break
				}
				*side.dst, *side.set = str, true
			}
		}
	default:
		return Step{}, bad("unknown step kind %q", kind)
	}
	if r.err != nil {
		return Step{}, r.err
	}
	switch kind {
	case "add_domain", "remove_domain":
		s.Contents = domainWithoutTableKind(s.Contents)
	case "add_model", "remove_model":
		s.Definition = withoutTableKind(s.Definition.(*jsonx.Object))
	}
	if rv, ok := o.Get("reversed"); ok {
		switch kind {
		case "rename_domain", "rename_model", "rename_field":
		default:
			return Step{}, bad("step %s: only a rename can be reversed", kind)
		}
		if b, isBool := rv.(bool); !isBool || !b {
			return Step{}, bad("step %s: reversed must be true when present", kind)
		}
		s.Reversed = true
	}
	return s, nil
}

package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/scalars"
)

const maxProblems = 10

// CheckScalars refuses models that scalars itself refuses: a setting that the
// field's type doesn't take, limits that nothing fits, and the like. It is
// asked about whole versions only; between two steps the models may not fit.
func CheckScalars(f *jsonx.Object) error {
	_, err := load(f)
	var ps *scalars.ModelsError
	if !errors.As(err, &ps) {
		return err
	}
	said := make([]string, 0, maxProblems+1)
	for i, p := range ps.Problems {
		if i == maxProblems {
			said = append(said, fmt.Sprintf("and %d more", len(ps.Problems)-i))
			break
		}
		said = append(said, placeOf(p.Pointer)+p.Message)
	}
	return errs.New(errs.InvalidBundle, "%s", strings.Join(said, "; "))
}

// placeOf turns "/a/m/x/gt" into "a:m.x: gt: ".
func placeOf(pointer string) string {
	parts := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	place := parts[0]
	if len(parts) > 1 {
		place += ":" + parts[1]
	}
	if len(parts) > 2 {
		place += "." + parts[2]
	}
	if len(parts) > 3 {
		place += ": " + strings.Join(parts[3:], ".")
	}
	if place == "" {
		return ""
	}
	return place + ": "
}

// load gives the models to scalars, which reads JSON as encoding/json does.
func load(f *jsonx.Object) (*scalars.ModelSet, error) {
	raw, err := jsonx.Marshal(f)
	if err != nil {
		return nil, bad("%v", err)
	}
	var data any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, bad("%v", err)
	}
	return scalars.Models(data)
}

// SettingsOf is what a resolved plain field or list is set to, as scalars
// reads it: by exact name (max_length) and with clean values. Limits that
// don't fit their field, as there may be between two steps, count as none, and
// so does a precision; CheckScalars refuses them.
func SettingsOf(r Resolved) map[string]any {
	def, ok := r.Def.(*jsonx.Object)
	if !ok || r.Kind != Plain && r.Kind != List {
		return nil
	}
	all, sizes := jsonx.NewObject(), jsonx.NewObject()
	for _, k := range def.Keys() {
		v, _ := def.Get(k)
		switch k {
		case "nullable", dbKey:
			continue
		case "items":
			v = "any" // these have settings of their own
		}
		all.Set(k, v)
		switch k {
		case "type", "items", "values", "precision", "scale", "fractional_seconds":
			sizes.Set(k, v)
		}
	}
	for _, o := range []*jsonx.Object{all, sizes} {
		if o.Len() == 1 {
			return nil // only its type
		}
		model, domain, file := jsonx.NewObject(), jsonx.NewObject(), jsonx.NewObject()
		model.Set(kindKey, KindVirtual)
		model.Set("f", o)
		domain.Set("m", model)
		file.Set("a", domain)
		if set, err := load(file); err == nil {
			m, _ := set.Get("a:m")
			return m.Fields()["f"].Settings
		}
	}
	return nil
}

var limitTwin = map[string]string{"gt": "gte", "gte": "gt", "lt": "lte", "lte": "lt"}

// withOwn puts the settings that a copy has of its own over those of what it
// copies. The copy is the field source, written in domain. Values make it an
// enum of its own, no longer that of the field it copies.
func withOwn(r Resolved, def any, domain, source string) Resolved {
	own, ok := def.(*jsonx.Object)
	if !ok {
		return r
	}
	var out *jsonx.Object
	for _, k := range own.Keys() {
		if k == "type" || k == "nullable" || k == dbKey {
			continue
		}
		if out == nil {
			if src, isObj := r.Def.(*jsonx.Object); isObj {
				out = src.Clone()
			} else {
				out = jsonx.NewObject()
				out.Set("type", r.Def)
			}
		}
		if twin := limitTwin[k]; twin != "" && !has(own, twin) && has(out, twin) {
			out.Delete(twin)
		}
		v, _ := own.Get(k)
		out.Set(k, v)
		if k == "values" {
			r.Source = source
		}
	}
	if out != nil {
		r.Def = out
		if r.Kind == Link {
			r.Many, r.One = flag(out, "many"), flag(out, "one")
			if d, m, ok := target(own, domain); ok {
				r.Domain, r.Model = d, m
			}
		}
	}
	return r
}

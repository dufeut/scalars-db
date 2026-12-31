package openapi

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/shapes"
)

type writer struct {
	cat  *catalog.Catalog
	used map[string]*catalog.Type // those written once, as components
}

// extension is what OpenAPI has no word for.
const extension = "x-scalars"

// scalar is the component of a type with a pattern or a list of values.
func scalar(t *catalog.Type) *jsonx.Object {
	out := t.Schema.Clone()
	out.Set("title", t.Label)
	out.Set("description", t.Hint)
	out.Set(extension, object("type", t.Name))
	return out
}

func (w *writer) field(f shapes.Field, values map[string][]string) *jsonx.Object {
	out, more := w.typ(f.Type, f.Nullable)
	if f.Moves != nil {
		out.Set("description", moves(f.Moves, values[f.Type.Ref]))
	}
	if f.ReadOnly {
		out.Set("readOnly", true)
	}
	switch {
	case f.Now:
		more.Set("default", "now")
	case f.Default != nil:
		if v, ok := w.first(f); ok {
			out.Set("default", v)
		} else {
			more.Set("default", v)
		}
	}
	return with(out, more)
}

// moves says what each of values may become. They are the field's, not the
// enum's: a copy of an enum can have others.
func moves(to map[string][]string, values []string) string {
	said := make([]string, len(values))
	for i, v := range values {
		next := "nothing"
		if len(to[v]) > 0 {
			next = strings.Join(to[v], ", ")
		}
		said[i] = "From " + v + ": " + next + "."
	}
	return strings.Join(said, " ")
}

func with(out, more *jsonx.Object) *jsonx.Object {
	if more.Len() > 0 {
		out.Set(extension, more)
	}
	return out
}

// first is a default as the field's own values are written. ok is false when it
// isn't one of those: a number with an exponent, for a type that is text.
func (w *writer) first(f shapes.Field) (v any, ok bool) {
	var text string
	switch x := f.Default.(type) {
	case json.Number:
		text = string(x)
	case string:
		text = x
	default:
		return x, true
	}
	if w.isNumber(f.Type) {
		return number(text), true
	}
	return text, !w.isText(f.Type) || !strings.ContainsAny(text, "eE")
}

// isNumber reports whether a value of t is a JSON number.
func (w *writer) isNumber(t shapes.Type) bool {
	if t.Kind != shapes.Scalar {
		return false
	}
	typ, _ := w.cat.Lookup(t.Scalar)
	kind, _ := typ.Schema.Get("type")
	return t.Number || kind == any("integer") || kind == any("number")
}

// isText reports whether t is a number that is written as a text.
func (w *writer) isText(t shapes.Type) bool {
	if t.Kind != shapes.Scalar || w.isNumber(t) {
		return false
	}
	typ, _ := w.cat.Lookup(t.Scalar)
	return typ.PG.Type == "bigint" || typ.PG.Type == "numeric"
}

// typ is the schema of a type, and what goes in its extension.
func (w *writer) typ(t shapes.Type, nullable bool) (out, more *jsonx.Object) {
	more = object()
	switch t.Kind {
	case shapes.Ref:
		return orNull(ref(t.Ref), nullable), more
	case shapes.Link:
		id := w.once("uuid_v7")
		more.Set("type", "link")
		more.Set("to", t.To)
		if t.One {
			more.Set("one", true)
		}
		if t.Many {
			more.Set("many", true)
			id = object("type", "array", "items", id, "uniqueItems", true)
		}
		return orNull(id, nullable), more
	case shapes.List:
		items, inside := w.typ(*t.Items, t.Items.Nullable)
		out = object("type", "array", "items", with(items, inside))
		w.settings(out, more, t)
		return orNull(out, nullable), more
	}
	typ, _ := w.cat.Lookup(t.Scalar)
	kind, _ := typ.Schema.Get("type")
	_, pattern := typ.Schema.Get("pattern")
	_, values := typ.Schema.Get("enum")
	switch {
	case t.Raw:
		out = object("type", "string", "description", "As Postgres writes it")
	case t.Number && strings.HasSuffix(typ.Name, "int64"):
		out = object("type", "integer", "format", typ.Name)
	case t.Number:
		out = object("type", "number")
	case pattern || values:
		out = w.once(typ.Name)
		w.settings(out, more, t)
		return orNull(out, nullable), more
	default:
		out = typ.Schema.Clone()
	}
	if any(typ.Name) != kind && typ.Name != "any" && typ.Name != "enum" {
		more.Set("type", typ.Name)
	}
	w.settings(out, more, t)
	return orNull(out, nullable), more
}

// once refers to the component of a type, which is then written.
func (w *writer) once(name string) *jsonx.Object {
	typ, _ := w.cat.Lookup(name)
	w.used[typ.Name] = typ
	return ref(component(typ.Name))
}

// orNull lets s be null too.
func orNull(s *jsonx.Object, nullable bool) *jsonx.Object {
	if !nullable {
		return s
	}
	if r, ok := s.Get("$ref"); ok {
		out := object("anyOf", []any{object("$ref", r), object("type", "null")})
		for _, k := range s.Keys() {
			if v, _ := s.Get(k); k != "$ref" {
				out.Set(k, v)
			}
		}
		return out
	}
	if kind, ok := s.Get("type"); ok {
		s.Set("type", []any{kind, "null"})
	}
	if values, ok := s.Get("enum"); ok {
		s.Set("enum", append(values.([]any)[:len(values.([]any)):len(values.([]any))], nil))
	}
	return s
}

// words are the settings that OpenAPI has a word for, in the order they are
// written. A limit has one only on a number.
var words = []struct {
	setting, word string
	limit         bool
}{
	{"min_length", "minLength", false}, {"max_length", "maxLength", false},
	{"min_items", "minItems", false}, {"max_items", "maxItems", false},
	{"min_keys", "minProperties", false}, {"max_keys", "maxProperties", false},
	{"gt", "exclusiveMinimum", true}, {"gte", "minimum", true},
	{"lt", "exclusiveMaximum", true}, {"lte", "maximum", true},
}

// settings writes those of t where they belong.
func (w *writer) settings(out, more *jsonx.Object, t shapes.Type) {
	for _, x := range words {
		v, ok := t.Settings[x.setting]
		switch {
		case !ok:
		case x.limit && !w.isNumber(t):
			more.Set(x.setting, plain(v))
		case x.limit:
			if s, isText := v.(string); isText {
				v = number(s)
			}
			out.Set(x.word, plain(v))
		default:
			out.Set(x.word, plain(v))
		}
	}
	for _, k := range []string{"blank", "precision", "scale", "fractional_seconds"} {
		if v, ok := t.Settings[k]; ok {
			more.Set(k, plain(v))
		}
	}
	if values, ok := t.Settings["values"].([]string); ok {
		list := make([]any, len(values))
		for i, v := range values {
			list[i] = v
		}
		out.Set("enum", list)
	}
}

// plain is a setting as jsonx writes it.
func plain(v any) any {
	switch x := v.(type) {
	case int64:
		return json.Number(strconv.FormatInt(x, 10))
	case float64:
		raw, err := json.Marshal(x)
		if err != nil {
			return nil // scalars takes no such number
		}
		return json.Number(raw)
	}
	return v
}

// number is the text of a number as JSON has it, without the zeros that lead.
func number(s string) json.Number {
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	for len(s) > 1 && s[0] == '0' && s[1] >= '0' && s[1] <= '9' {
		s = s[1:]
	}
	return json.Number(sign + s)
}

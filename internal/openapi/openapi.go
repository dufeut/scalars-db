// Package openapi writes shapes as an OpenAPI 3.1 document, for the generators
// that read one. It knows nothing of $db.
package openapi

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/shapes"
)

// format is the version of what x-scalars means. A new key keeps it; another
// meaning of one there is raises it.
const format = "1"

const refTo = "#/components/schemas/"

// Write is the document of all, the shapes of the models called title at a
// version. The same input gives the same bytes.
func Write(title string, version int, all []*shapes.Shape, cat *catalog.Catalog) ([]byte, error) {
	w := &writer{cat: cat, used: map[string]*catalog.Type{}}
	schemas := jsonx.NewObject()
	places := map[string]string{}
	for _, s := range all {
		schemas.Set(s.Name, w.shape(s))
		places[s.Name] = s.Place()
	}
	var names []string
	for name := range w.used {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		as := component(name)
		if place, ok := places[as]; ok {
			return nil, errs.New(errs.SameName, "%s and the type %s both give the name %s: rename the model", place, name, as)
		}
		schemas.Set(as, scalar(w.used[name]))
	}
	doc := object(
		"openapi", "3.1.0",
		"info", object("title", title, "version", strconv.Itoa(version), "x-scalars", object("format", json.Number(format))),
		"paths", object("/schemas", object("get", operation(all))),
		"components", object("schemas", schemas),
	)
	raw, err := jsonx.Marshal(doc)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// object is one with these keys and values, in turns.
func object(pairs ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i < len(pairs); i += 2 {
		o.Set(pairs[i].(string), pairs[i+1])
	}
	return o
}

// component is the name of a type that is written once. Many languages have a
// Date or an Int64 of their own.
func component(typ string) string { return shapes.Pascal("scalar", typ) }

func ref(name string) *jsonx.Object { return object("$ref", refTo+name) }

// operation is the only one: it refers to every shape, as some generators drop
// what nothing refers to.
func operation(all []*shapes.Shape) *jsonx.Object {
	top := object("type", "object", "properties", object())
	in := func(o *jsonx.Object, key string) *jsonx.Object {
		v, _ := o.Get("properties")
		p := v.(*jsonx.Object)
		if _, ok := p.Get(key); !ok {
			p.Set(key, object("type", "object", "properties", object()))
		}
		v, _ = p.Get(key)
		return v.(*jsonx.Object)
	}
	put := func(o *jsonx.Object, key, name string) {
		v, _ := o.Get("properties")
		v.(*jsonx.Object).Set(key, ref(name))
	}
	for _, s := range all {
		model := in(in(top, s.Domain), s.Model)
		if s.Role == shapes.Values {
			put(in(model, string(s.Role)), s.Field, s.Name)
			continue
		}
		put(model, string(s.Role), s.Name)
	}
	return object(
		"operationId", "getSchemas",
		"summary", "Every shape of the models",
		"description", "Not an address of the API. It lists the models, so that tools find them all.",
		"responses", object("200", object(
			"description", "The shapes, by domain and model",
			"content", object("application/json", object("schema", top)))),
	)
}

func (w *writer) shape(s *shapes.Shape) *jsonx.Object {
	if s.Role == shapes.Values {
		values := make([]any, len(s.Values))
		for i, v := range s.Values {
			values[i] = v
		}
		out := object("type", "string", "enum", values)
		if s.Moves != nil {
			var said []string
			for _, v := range s.Values {
				to := strings.Join(s.Moves[v], ", ")
				if to == "" {
					to = "nothing"
				}
				said = append(said, "From "+v+": "+to+".")
			}
			out.Set("description", strings.Join(said, " "))
		}
		return out
	}
	properties, required := object(), []any{}
	for _, f := range s.Fields {
		properties.Set(f.Name, w.field(f))
		if f.Required {
			required = append(required, f.Name)
		}
	}
	out := object("type", "object", "properties", properties)
	if len(required) > 0 {
		out.Set("required", required)
	}
	if s.Role != shapes.Row { // a row may get more fields later
		out.Set("additionalProperties", false)
	}
	return out
}

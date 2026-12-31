package shapes

import (
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
)

type builder struct {
	f      *jsonx.Object
	form   Form
	cat    *catalog.Catalog
	schema *physical.Schema
	enums  map[string]*Shape // by "domain:model.field"
	held   map[string]bool   // embedded models that a shape holds
}

// table is the row of model d:m, and what adds and changes one.
func (b *builder) table(d, m string, model *jsonx.Object) ([]*Shape, error) {
	access := models.AccessOf(b.f, d, m)
	if access == models.AccessPrivate {
		return nil, nil
	}
	status, err := models.StatusOf(b.f, d, m, b.cat)
	if err != nil {
		return nil, err
	}
	name := Pascal(d, m)
	shape := func(role Role, suffix string) *Shape {
		return &Shape{Name: name + suffix, Domain: d, Model: m, Role: role}
	}
	row, create, update := shape(Row, ""), shape(Create, "Create"), shape(Update, "Update")

	id := Field{Name: "id", Type: Type{Scalar: "uuid_v7"}}
	// The API of a table has nobody else to make one.
	id.Required = b.form == ForTables && b.schema.Table(d+":"+m).Column("id").Default == ""
	create.Fields = append(create.Fields, id)
	id.Required, id.ReadOnly = true, true
	row.Fields = append(row.Fields, id)

	for _, field := range models.Fields(model) {
		set := models.SetOf(b.f, d, m, field, b.cat)
		if slices.ContainsFunc(status.Since, func(s models.Since) bool { return s.Field == field }) ||
			slices.ContainsFunc(status.Last, func(l models.LastChange) bool { return l.Field == field }) {
			set = models.SetNever // the database writes over whatever is given
		}
		first, hasFirst := models.DefaultOf(b.f, d, m, field, b.cat)
		for _, fd := range b.fields(d, m, model, field) {
			read := fd
			read.Required, read.ReadOnly = true, set == models.SetNever
			row.Fields = append(row.Fields, read)
			if set == "" || set == models.SetOnce {
				given := fd
				given.Required = !fd.Nullable && !hasFirst
				if hasFirst {
					if typ, _ := b.cat.Lookup(fd.Type.Scalar); models.IsNow(typ, first) {
						given.Now = true
					} else {
						given.Default = first
					}
				}
				create.Fields = append(create.Fields, given)
			}
			if set == "" || set == models.SetLater {
				change := fd
				change.Moves = status.Moves[field]
				update.Fields = append(update.Fields, change)
			}
		}
	}
	if access == models.AccessWorkspace {
		row.Fields = append(row.Fields,
			Field{Name: "workspace_id", Type: Type{Scalar: "uuid"}, Required: true, ReadOnly: true},
			Field{Name: "created_by", Type: Type{Scalar: "string"}, Required: true, ReadOnly: true, Nullable: true})
	}
	out := []*Shape{row}
	if access == models.AccessShared {
		return out, nil // nobody writes it through the API
	}
	out = append(out, create)
	if len(update.Fields) > 0 {
		out = append(out, update)
	}
	return out, nil
}

// whole is the one shape of an embedded or a virtual model: it is given and
// read as a whole.
func (b *builder) whole(d, m string, model *jsonx.Object, role Role) *Shape {
	s := &Shape{Name: Pascal(d, m), Domain: d, Model: m, Role: role}
	for _, field := range models.Fields(model) {
		def, _ := model.Get(field)
		f := b.field(d, m, field, def)
		f.Required = !f.Nullable
		s.Fields = append(s.Fields, f)
	}
	return s
}

// fields are what a field of a table is in its rows: itself or, by the columns,
// one or several of those, and none for a link to many, which is a table.
func (b *builder) fields(d, m string, model *jsonx.Object, field string) []Field {
	if b.form == ForTables {
		return b.columns(b.schema.Table(d+":"+m), d, m, model, field, "")
	}
	def, _ := model.Get(field)
	return []Field{b.field(d, m, field, def)}
}

// columns are the columns of t for a field of model d:m, which is an embedded
// model when pre, the key of what holds it, isn't "".
func (b *builder) columns(t *physical.Table, d, m string, model *jsonx.Object, field, pre string) []Field {
	def, _ := model.Get(field)
	r := models.Resolve(b.f, d, def, b.cat)
	c := t.Column(pre + field)
	if c == nil {
		if r.Kind != models.Embedded {
			return nil
		}
		dom, _ := object(b.f, r.Domain)
		inner, _ := object(dom, r.Model)
		var out []Field
		for _, name := range models.Fields(inner) {
			out = append(out, b.columns(t, r.Domain, r.Model, inner, name, pre+field+".")...)
		}
		return out
	}
	out := b.field(d, m, field, def)
	out.Name, out.Nullable = c.Name, !c.NotNull
	b.asColumn(&out.Type)
	if items := out.Type.Items; items != nil && c.Type != "jsonb" {
		b.asColumn(items)
	}
	return []Field{out}
}

// big are the types that are text in scalars, to stay exact, and numbers in a
// column, which engines send as such.
var big = map[string]bool{"int64": true, "uint64": true, "decimal": true, "decimal128": true}

// raw are the Postgres types whose text is not what scalars writes: \x6869,
// 3 days 04:30:00, 14:30:00+00.
var raw = map[string]bool{"bytea": true, "interval": true, "timetz": true}

// asColumn says how a value of t leaves a column of its own. Inside jsonb it
// stays as it was given.
func (b *builder) asColumn(t *Type) {
	if typ, ok := b.cat.Lookup(t.Scalar); ok && t.Kind == Scalar {
		t.Number, t.Raw = big[typ.Name], raw[typ.PG.Type]
	}
}

// field is a field of model d:m as scalars sees it.
func (b *builder) field(d, m, name string, def any) Field {
	r := models.Resolve(b.f, d, def, b.cat)
	out := Field{Name: name, Nullable: models.IsNullable(b.f, d, def, b.cat)}
	if r.Kind == models.Plain && r.Type.Name == "enum" {
		out.enum = b.enum(d+":"+m+"."+name, r)
		out.Type = Type{Kind: Ref, Ref: b.enums[out.enum].Name}
		return out
	}
	out.Type = b.typeOf(r)
	return out
}

// enum makes the shape of an enum's values, once, and returns its key. A copy
// without values of its own has those of the field it copies.
func (b *builder) enum(key string, r models.Resolved) string {
	if r.Source != "" {
		key = r.Source
	}
	if b.enums[key] != nil {
		return key
	}
	place, field, _ := strings.Cut(key, ".")
	d, m, _ := strings.Cut(place, ":")
	s := &Shape{Name: Pascal(d, m, field), Domain: d, Model: m, Field: field, Role: Values, Values: valuesOf(r)}
	b.enums[key] = s
	return key
}

func valuesOf(r models.Resolved) []string {
	var out []string
	if def, ok := r.Def.(*jsonx.Object); ok {
		v, _ := def.Get("values")
		list, _ := v.([]any)
		for _, e := range list {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func (b *builder) typeOf(r models.Resolved) Type {
	switch r.Kind {
	case models.Link:
		return Type{Kind: Link, To: r.Domain + ":" + r.Model, Many: r.Many, One: r.One}
	case models.Embedded, models.Virtual:
		b.held[r.Domain+":"+r.Model] = true
		return Type{Kind: Ref, Ref: Pascal(r.Domain, r.Model)}
	case models.List:
		items := b.typeOf(*r.Items)
		items.Nullable = r.Items.Null
		return Type{Kind: List, Items: &items, Settings: models.SettingsOf(r)}
	}
	return Type{Kind: Scalar, Scalar: r.Type.Name, Settings: models.SettingsOf(r)}
}

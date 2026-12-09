package physical

import (
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/models"
)

const dbKey = "$db"

var onDeleteSQL = map[string]string{
	"no_action": "NO ACTION",
	"restrict":  "RESTRICT",
	"cascade":   "CASCADE",
	"set_null":  "SET NULL",
}

type builder struct {
	f          *jsonx.Object
	cat        *catalog.Catalog
	schemaMode bool
	uuidv7     bool
	domains    bool
	idType     *catalog.Type
	out        *Schema
}

// Build describes the Postgres objects the models file f needs, by the
// conventions of the design spec. The same file always gives the same
// Schema: domains and models in file order, a model's join tables right after
// its table, columns id first then fields in order.
func Build(f *jsonx.Object, cat *catalog.Catalog) (*Schema, error) {
	b := &builder{f: f, cat: cat, out: &Schema{}}
	if err := b.project(); err != nil {
		return nil, err
	}
	id, ok := cat.Lookup("uuid_v7")
	if !ok {
		return nil, errs.New(errs.InvalidBundle, "the catalogue has no uuid_v7")
	}
	b.idType = id
	for _, d := range f.Keys() {
		dom, ok := object(f, d)
		if strings.HasPrefix(d, "$") || !ok {
			continue
		}
		if b.schemaMode && reservedSchema(Ident(d)) {
			return nil, errs.New(errs.InvalidBundle, "domain %q: schema %q is reserved", d, Ident(d))
		}
		hasTables := false
		for _, m := range dom.Keys() {
			model, ok := object(dom, m)
			if strings.HasPrefix(m, "$") || !ok {
				continue
			}
			if !models.IsEntity(model) {
				if err := b.checkValue(d, m, model); err != nil {
					return nil, err
				}
				continue
			}
			if err := b.entity(d, m, model); err != nil {
				return nil, err
			}
			hasTables = true
		}
		if hasTables && b.schemaMode {
			b.out.Schemas = append(b.out.Schemas, Ident(d))
		}
	}
	if err := checkNames(b.out); err != nil {
		return nil, err
	}
	return b.out, nil
}

func object(o *jsonx.Object, k string) (*jsonx.Object, bool) {
	v, _ := o.Get(k)
	r, ok := v.(*jsonx.Object)
	return r, ok
}

// project reads the project $db, with its defaults.
func (b *builder) project() error {
	db, _ := object(b.f, dbKey)
	read := func(key, def string, allowed ...string) (string, error) {
		if db == nil {
			return def, nil
		}
		v, ok := db.Get(key)
		if !ok {
			return def, nil
		}
		s, isStr := v.(string)
		if !isStr || !slices.Contains(allowed, s) {
			return "", errs.New(errs.UnsupportedSetting, "$db %q = %v is not supported at the project", key, v)
		}
		return s, nil
	}
	tables, err := read("tables", "prefix", "prefix", "schema")
	if err != nil {
		return err
	}
	idDefault, err := read("id_default", "app", "app", "uuidv7")
	if err != nil {
		return err
	}
	domains, err := read("domains", "true", "true", "false")
	if err != nil {
		return err
	}
	b.schemaMode, b.uuidv7, b.domains = tables == "schema", idDefault == "uuidv7", domains == "true"
	return nil
}

// fieldSetting is a field's own $db value for key, or def when unset.
func fieldSetting(def any, key, fallback string) any {
	o, ok := def.(*jsonx.Object)
	if !ok {
		return fallback
	}
	db, ok := object(o, dbKey)
	if !ok {
		return fallback
	}
	v, ok := db.Get(key)
	if !ok {
		return fallback
	}
	return v
}

func unsupportedSetting(place, key string, v any) error {
	return errs.New(errs.UnsupportedSetting, "%s: $db %q = %v is not supported", place, key, v)
}

func invalid(place, format string, args ...any) error {
	e := errs.New(errs.InvalidBundle, format, args...)
	e.Message = place + ": " + e.Message
	return e
}

// tableName is the schema and name of the table of domain:model.
func (b *builder) tableName(d, m string) (string, string) {
	if b.schemaMode {
		return Ident(d), Ident(m)
	}
	return "", Ident(d + "_" + m)
}

// enumName is the schema and name of the enum of a column of domain:model.
func (b *builder) enumName(d, m, column string) (string, string) {
	schema, table := b.tableName(d, m)
	return schema, Ident(table + "_" + column)
}

// idColumn is a uuid_v7 column: the id, a link or a join-table column.
func (b *builder) idColumn(key, name string, notNull bool) (*Column, error) {
	typ, checks, err := b.cat.Column(b.idType, nil, Quote(name), b.domains)
	if err != nil {
		return nil, errs.New(errs.InvalidBundle, "%v", err)
	}
	return &Column{Key: key, Name: name, Type: typ, Check: and(checks), NotNull: notNull}, nil
}

func and(checks []string) string {
	if len(checks) <= 1 {
		return strings.Join(checks, "")
	}
	return "(" + strings.Join(checks, ") AND (") + ")"
}

// checkValue refuses a many link inside a value model, which has no table to
// hang a join table on.
func (b *builder) checkValue(d, m string, model *jsonx.Object) error {
	for _, name := range models.Fields(model) {
		def, _ := model.Get(name)
		r := models.Resolve(b.f, d, def, b.cat)
		if r.Kind == models.Link && r.Many {
			return errs.New(errs.UnsupportedChange, "%s:%s.%s: a many link inside a value model is not supported", d, m, name)
		}
	}
	return nil
}

// entity adds the table of domain:model, then its join tables.
func (b *builder) entity(d, m string, model *jsonx.Object) error {
	schema, name := b.tableName(d, m)
	t := &Table{Key: d + ":" + m, Schema: schema, Name: name, PrimaryKey: []string{"id"}}
	id, err := b.idColumn("id", "id", true)
	if err != nil {
		return err
	}
	if b.uuidv7 {
		id.Default = "uuidv7()"
	}
	t.Columns = append(t.Columns, id)
	tb := &tableBuilder{builder: b, t: t, domain: d, model: m}
	if err := tb.fields(d, m, model, "", "", false, nil); err != nil {
		return err
	}
	b.out.Tables = append(b.out.Tables, t)
	b.out.Tables = append(b.out.Tables, tb.joins...)
	return nil
}

// tableBuilder fills one entity table.
type tableBuilder struct {
	*builder
	t             *Table
	domain, model string
	joins         []*Table
}

// fields adds the columns of the fields of model (domain d), under the key
// and name prefixes of an enclosing value field, if any. nullable forces every
// column nullable; values is the chain of value models being flattened.
func (tb *tableBuilder) fields(d, m string, model *jsonx.Object, keyPre, namePre string, nullable bool, values []string) error {
	for _, field := range models.Fields(model) {
		def, _ := model.Get(field)
		place := d + ":" + m + "." + field
		key, name := keyPre+field, Ident(namePre+field)
		r := models.Resolve(tb.f, d, def, tb.cat)
		null := nullable || models.IsNullable(tb.f, d, def, tb.cat)
		var err error
		switch r.Kind {
		case models.Link:
			err = tb.link(place, field, def, r, key, namePre+field, null, keyPre != "")
		case models.Value:
			err = tb.value(place, def, r, key, name, namePre+field, null, values)
		case models.List:
			err = tb.list(place, def, r, key, name, null)
		case models.Plain:
			err = tb.plain(place, r, key, name, null)
		default:
			err = invalid(place, "cannot resolve its type")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (tb *tableBuilder) add(c *Column) { tb.t.Columns = append(tb.t.Columns, c) }

// target checks a link's target is an entity and returns its table key.
func (tb *tableBuilder) target(place string, r models.Resolved) (string, error) {
	dom, ok := object(tb.f, r.Domain)
	if r.Model == "" || !ok {
		return "", invalid(place, "links to a model that does not exist")
	}
	model, ok := object(dom, r.Model)
	if !ok {
		return "", invalid(place, "links to a model that does not exist")
	}
	if !models.IsEntity(model) {
		return "", invalid(place, "links to a value model")
	}
	return r.Domain + ":" + r.Model, nil
}

func (tb *tableBuilder) link(place, field string, def any, r models.Resolved, key, rawName string, null, inValue bool) error {
	ref, err := tb.target(place, r)
	if err != nil {
		return err
	}
	if r.Many {
		if inValue {
			return errs.New(errs.UnsupportedChange, "%s: a many link inside a value model is not supported", place)
		}
		return tb.join(field, ref, r.Model)
	}
	od := fieldSetting(def, "on_delete", "no_action")
	s, _ := od.(string)
	onDelete, ok := onDeleteSQL[s]
	if !ok {
		return unsupportedSetting(place, "on_delete", od)
	}
	c, err := tb.idColumn(key, Ident(rawName+"_id"), !null)
	if err != nil {
		return err
	}
	tb.add(c)
	t := tb.t
	t.ForeignKeys = append(t.ForeignKeys, &ForeignKey{Name: constraintName(t.Name, c.Name, "fkey"), Column: key, RefTable: ref, OnDelete: onDelete})
	t.Indexes = append(t.Indexes, &Index{Name: constraintName(t.Name, c.Name, "idx"), Columns: []string{key}})
	if r.One {
		t.Uniques = append(t.Uniques, &Unique{Name: constraintName(t.Name, c.Name, "key"), Columns: []string{key}})
	}
	return nil
}

// join adds the join table of a many link. The target column is
// <target model>_id, or <field>_id when that would clash with the owner's.
func (tb *tableBuilder) join(field, ref, targetModel string) error {
	var schema, name string
	if tb.schemaMode {
		schema, name = Ident(tb.domain), Ident(tb.model+"_"+field)
	} else {
		name = Ident(tb.domain + "_" + tb.model + "_" + field)
	}
	j := &Table{Key: tb.t.Key + "." + field, Schema: schema, Name: name, PrimaryKey: []string{"owner", "target"}}
	targetCol := targetModel + "_id"
	if targetModel == tb.model {
		targetCol = field + "_id"
	}
	owner, err := tb.idColumn("owner", Ident(tb.model+"_id"), true)
	if err != nil {
		return err
	}
	target, err := tb.idColumn("target", Ident(targetCol), true)
	if err != nil {
		return err
	}
	j.Columns = []*Column{owner, target}
	j.ForeignKeys = []*ForeignKey{
		{Name: constraintName(name, owner.Name, "fkey"), Column: "owner", RefTable: tb.t.Key, OnDelete: "CASCADE"},
		{Name: constraintName(name, target.Name, "fkey"), Column: "target", RefTable: ref, OnDelete: "CASCADE"},
	}
	j.Indexes = []*Index{{Name: constraintName(name, target.Name, "idx"), Columns: []string{"target"}}}
	tb.joins = append(tb.joins, j)
	return nil
}

func (tb *tableBuilder) value(place string, def any, r models.Resolved, key, name, rawName string, null bool, values []string) error {
	store := fieldSetting(def, "store", "jsonb")
	switch store {
	case "jsonb":
		tb.add(&Column{Key: key, Name: name, Type: "jsonb", Check: "jsonb_typeof(" + Quote(name) + ") = 'object'", NotNull: !null})
		return nil
	case "columns":
		vkey := r.Domain + ":" + r.Model
		if slices.Contains(values, vkey) {
			return invalid(place, "value model %s contains itself as columns", vkey)
		}
		dom, _ := object(tb.f, r.Domain)
		model, _ := object(dom, r.Model)
		return tb.fields(r.Domain, r.Model, model, key+".", rawName+"_", null, append(slices.Clone(values), vkey))
	}
	return unsupportedSetting(place, "store", store)
}

func (tb *tableBuilder) list(place string, def any, r models.Resolved, key, name string, null bool) error {
	if r.Items == nil || r.Items.Kind == models.Unknown {
		return invalid(place, "cannot resolve its item type")
	}
	store := fieldSetting(def, "store", "jsonb")
	switch store {
	case "jsonb":
		tb.add(&Column{Key: key, Name: name, Type: "jsonb", NotNull: !null})
		return nil
	case "array":
		it := r.Items
		if it.Kind != models.Plain || it.Type.Name == "enum" {
			return unsupportedSetting(place, "store", store)
		}
		settings, _ := it.Def.(*jsonx.Object)
		if settings != nil {
			for _, k := range settings.Keys() {
				_, isCheck := it.Type.PG.Checks[k]
				if isCheck || slices.Contains(it.Type.PG.Typmods, k) {
					return unsupportedSetting(place, "store", store)
				}
			}
		}
		typ, checks, err := tb.cat.Column(it.Type, settings, Quote(name), tb.domains)
		if err != nil {
			return invalid(place, "%v", err)
		}
		if len(checks) > 0 {
			return unsupportedSetting(place, "store", store)
		}
		tb.add(&Column{Key: key, Name: name, Type: typ + "[]", NotNull: !null})
		return nil
	}
	return unsupportedSetting(place, "store", store)
}

func (tb *tableBuilder) plain(place string, r models.Resolved, key, name string, null bool) error {
	if r.Type.Name == "enum" {
		return tb.enum(place, r, key, name, null)
	}
	settings, _ := r.Def.(*jsonx.Object)
	typ, checks, err := tb.cat.Column(r.Type, settings, Quote(name), tb.domains)
	if err != nil {
		return invalid(place, "%v", err)
	}
	tb.add(&Column{Key: key, Name: name, Type: typ, Check: and(checks), NotNull: !null})
	return nil
}

// enum adds an enum column. A copy of an entity's enum field reuses that
// field's type; anything else gets its own <table>_<column> type.
func (tb *tableBuilder) enum(place string, r models.Resolved, key, name string, null bool) error {
	if sd, sm, sf, ok := tb.entityField(r.Source); ok {
		schema, ename := tb.enumName(sd, sm, Ident(sf))
		tb.add(&Column{Key: key, Name: name, Type: QName(schema, ename), NotNull: !null, Enum: sd + ":" + sm + "#" + sf})
		return nil
	}
	o, _ := r.Def.(*jsonx.Object)
	var raw any
	if o != nil {
		raw, _ = o.Get("values")
	}
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return invalid(place, "an enum needs a list of values")
	}
	values := make([]string, 0, len(list))
	for _, v := range list {
		s, isStr := v.(string)
		if !isStr {
			return invalid(place, "enum values must be strings")
		}
		values = append(values, s)
	}
	schema, ename := tb.enumName(tb.domain, tb.model, name)
	ekey := tb.t.Key + "#" + key
	tb.out.Enums = append(tb.out.Enums, &Enum{Key: ekey, Schema: schema, Name: ename, Values: values})
	tb.add(&Column{Key: key, Name: name, Type: QName(schema, ename), NotNull: !null, Enum: ekey})
	return nil
}

// entityField splits a copy source "domain:model.field" whose model is an
// entity (so the field is a column with its own enum).
func (tb *tableBuilder) entityField(source string) (string, string, string, bool) {
	d, rest, ok := strings.Cut(source, ":")
	if !ok {
		return "", "", "", false
	}
	m, f, ok := strings.Cut(rest, ".")
	if !ok {
		return "", "", "", false
	}
	dom, ok := object(tb.f, d)
	if !ok {
		return "", "", "", false
	}
	model, ok := object(dom, m)
	if !ok || !models.IsEntity(model) {
		return "", "", "", false
	}
	return d, m, f, true
}

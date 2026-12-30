package physical

import (
	"fmt"
	"reflect"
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
	access     bool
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
		hasTables := false
		for _, m := range dom.Keys() {
			model, ok := object(dom, m)
			if strings.HasPrefix(m, "$") || !ok {
				continue
			}
			kind, err := models.KindOf(model)
			if err != nil {
				return nil, errs.New(errs.InvalidBundle, "%s:%s: %v", d, m, err)
			}
			if kind == models.KindVirtual {
				continue // only checked, never stored
			}
			if kind == models.KindEmbedded {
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
		// Only a domain with tables gets a schema, so only then can its name
		// clash with a reserved one.
		if hasTables && b.schemaMode {
			if reservedSchema(Ident(d)) {
				return nil, errs.New(errs.InvalidBundle, "domain %q: schema %q is reserved", d, Ident(d))
			}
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
	b.access = models.HasAccess(b.f)
	return nil
}

// fieldSetting is a field's own $db value for key, or fallback when unset.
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

// checkValue refuses a many link inside an embedded model, which has no table to
// hang a join table on.
func (b *builder) checkValue(d, m string, model *jsonx.Object) error {
	for _, name := range models.Fields(model) {
		def, _ := model.Get(name)
		r := models.Resolve(b.f, d, def, b.cat)
		if r.Kind == models.Link && r.Many {
			return errs.New(errs.UnsupportedChange, "%s:%s.%s: a many link inside an embedded model is not supported", d, m, name)
		}
	}
	return nil
}

// entity adds the table of domain:model, then its join tables.
func (b *builder) entity(d, m string, model *jsonx.Object) error {
	schema, name := b.tableName(d, m)
	key := d + ":" + m
	t := &Table{Key: key, Schema: schema, Name: name, PrimaryKey: []string{"id"}, Access: models.AccessOf(b.f, d, m), Model: key}
	t.addWorkspace()
	if t.Access == models.AccessWorkspace {
		t.Columns = append(t.Columns, &Column{Key: AuthorKey, Name: "created_by", Type: "text", Default: SignedIn})
	}
	id, err := b.idColumn("id", "id", true)
	if err != nil {
		return err
	}
	if b.uuidv7 {
		id.Default = "uuidv7()"
		if b.access { // the same, on every server that has access rules
			id.Default = "scalars_api.new_id()"
		}
	}
	t.Columns = append(t.Columns, id)
	tb := &tableBuilder{builder: b, t: t, domain: d, model: m}
	if err := tb.fields(d, m, model, "", "", false, nil); err != nil {
		return err
	}
	if err := tb.uniques(); err != nil {
		return err
	}
	if err := tb.status(); err != nil {
		return err
	}
	tb.depends()
	b.out.Tables = append(b.out.Tables, t)
	b.out.Tables = append(b.out.Tables, tb.joins...)
	return nil
}

// depends adds the checks of the fields that depend on others, as far as they fit.
func (tb *tableBuilder) depends() {
	for _, dep := range models.DependenciesOf(tb.f, tb.domain, tb.model, tb.cat) {
		d := &Depend{Name: DependsName(tb.t.Name, tb.t.Column(dep.Field).Name), Dependency: dep}
		d.Check = d.Fits(func(key string) string { return Quote(tb.t.Column(key).Name) })
		tb.t.Depends = append(tb.t.Depends, d)
	}
}

// uniques adds what the model's $db says is unique, in its order, as far as it
// fits: models.CheckUnique refuses the rest for a whole version.
func (tb *tableBuilder) uniques() error {
	entries, err := models.FittingUniques(tb.f, tb.domain, tb.model, tb.cat)
	if err != nil {
		return err
	}
	for _, fields := range entries {
		names := make([]string, len(fields))
		for i, f := range fields {
			names[i] = tb.t.Column(f).Name // it fits, so each is one column
		}
		tb.t.Uniques = append(tb.t.Uniques, &Unique{Name: UniqueName(tb.t.Name, names), Columns: tb.t.inWorkspace(fields...)})
	}
	return nil
}

// status adds what a status allows, as far as it fits, to the table and its join
// tables: the links of a record are changed with it.
func (tb *tableBuilder) status() error {
	s, err := models.StatusOf(tb.f, tb.domain, tb.model, tb.cat)
	if err != nil {
		return err
	}
	// The row rules see to these, and nothing of what a status allows does.
	if s.ChangeOwn {
		tb.t.Own = append(tb.t.Own, "change")
		for _, j := range tb.joins {
			j.Own = []string{"change"}
		}
	}
	if s.DeleteOwn {
		tb.t.Own = append(tb.t.Own, "delete")
	}
	s.ChangeOwn, s.DeleteOwn = false, false
	if !reflect.DeepEqual(*s, models.StatusRules{}) {
		tb.lastChanges(s)
		tb.t.Status = s
	}
	if len(s.Change) == 0 {
		return nil
	}
	change := make([]models.Condition, len(s.Change))
	for i, c := range s.Change {
		c.Link = strings.TrimSuffix("owner."+c.Link, ".")
		change[i] = c
	}
	for _, j := range tb.joins {
		j.Status = &models.StatusRules{Change: change}
	}
	return nil
}

// lastChanges gives a new row what the fields with last_change hold, and names
// the columns that count for a change: those of an embedded model are several.
func (tb *tableBuilder) lastChanges(s *models.StatusRules) {
	filled := map[string]bool{}
	for _, l := range s.Last {
		filled[l.Field] = true
	}
	for _, c := range s.Since {
		filled[c.Field] = true
	}
	for i, l := range s.Last {
		var keys []string
		for _, c := range tb.t.Columns {
			field, _, _ := strings.Cut(c.Key, ".")
			if l.Fields == nil && !c.Platform() && !filled[c.Key] || slices.Contains(l.Fields, field) {
				keys = append(keys, c.Key)
			}
		}
		s.Last[i].Fields = keys
		first := "pg_catalog.now()"
		if l.Who {
			first = SignedIn
		}
		tb.t.Column(l.Field).First = first
	}
}

// addWorkspace gives a table with access "workspace" the column of its rows'
// workspace, which goes with them, and makes it part of the primary key.
func (t *Table) addWorkspace() {
	if t.Access != models.AccessWorkspace {
		return
	}
	const name = "workspace_id"
	t.Columns = append(t.Columns, &Column{Key: WorkspaceKey, Name: name, Type: "uuid", Default: "scalars_api.workspace()", NotNull: true})
	t.PrimaryKey = t.inWorkspace(t.PrimaryKey...)
	t.ForeignKeys = append(t.ForeignKeys, &ForeignKey{Name: constraintName(t.Name, name, "fkey"),
		Columns: []string{WorkspaceKey}, RefTable: WorkspacesTable, RefColumns: []string{"id"}, OnDelete: "CASCADE"})
}

// inWorkspace is the columns keys, after that of the workspace if t has it.
func (t *Table) inWorkspace(keys ...string) []string {
	if t.Access != models.AccessWorkspace {
		return keys
	}
	return append([]string{WorkspaceKey}, keys...)
}

// tableBuilder fills one entity table.
type tableBuilder struct {
	*builder
	t             *Table
	domain, model string
	joins         []*Table
	expanded      int // value fields stored as columns, nested ones included
}

// fields adds the columns of the fields of model (domain d), under the key
// and name prefixes of an enclosing value field, if any. nullable forces every
// column nullable; values is the chain of embedded models being flattened.
func (tb *tableBuilder) fields(d, m string, model *jsonx.Object, keyPre, namePre string, nullable bool, values []string) error {
	for _, field := range models.Fields(model) {
		def, _ := model.Get(field)
		place := d + ":" + m + "." + field
		key, name := keyPre+field, Ident(namePre+field)
		r := models.Resolve(tb.f, d, def, tb.cat)
		null := nullable || models.IsNullable(tb.f, d, def, tb.cat)
		var err error
		had := len(tb.t.Columns)
		switch r.Kind {
		case models.Link:
			err = tb.link(place, field, def, r, key, namePre+field, null, keyPre != "")
		case models.Embedded:
			err = tb.value(place, def, r, key, name, namePre+field, null, values)
		case models.List:
			err = tb.list(place, def, r, key, name, null)
		case models.Plain:
			err = tb.plain(place, r, key, name, null)
			if od, ok := models.Person(tb.f, d, m, field, tb.cat); ok && err == nil && keyPre == "" {
				tb.person(key, name, onDeleteSQL[od])
			}
		case models.Virtual:
			err = invalid(place, "a virtual model cannot be stored")
		default:
			err = invalid(place, "cannot resolve its type")
		}
		if err != nil {
			return err
		}
		if keyPre == "" {
			for _, c := range tb.t.Columns[had:] {
				c.Set = models.SetOf(tb.f, d, m, field, tb.cat)
				if v, ok := models.DefaultOf(tb.f, d, m, field, tb.cat); ok {
					c.First = firstSQL(r.Type, v)
				}
			}
		}
		if err := tb.checkSize(); err != nil {
			return err
		}
	}
	return nil
}

// firstSQL is a default as SQL: a quoted text, whatever its type, which
// Postgres reads as the column's.
func firstSQL(t *catalog.Type, v any) string {
	switch {
	case models.IsNow(t, v) && t.Name == "date":
		return "(pg_catalog.now() AT TIME ZONE 'UTC')::date"
	case models.IsNow(t, v):
		return "pg_catalog.now()"
	}
	return literal(fmt.Sprint(v))
}

// literal is a text as SQL.
func literal(v string) string {
	s := "'" + strings.ReplaceAll(v, "'", "''") + "'"
	if strings.Contains(s, `\`) { // read the same whatever standard_conforming_strings is
		s = "E" + strings.ReplaceAll(s, `\`, `\\`)
	}
	return s
}

// maxColumns is Postgres's limit on the columns of a table.
const maxColumns = 1600

func (tb *tableBuilder) add(c *Column) { tb.t.Columns = append(tb.t.Columns, c) }

// checkSize refuses a table past maxColumns while it is being built: value
// models stored as columns multiply at each level of nesting. Values are
// counted too, as they can multiply without giving a column.
func (tb *tableBuilder) checkSize() error {
	if len(tb.t.Columns) > maxColumns || tb.expanded > maxColumns {
		return errs.New(errs.UnsupportedChange, "%s: its value fields stored as columns give more than %d columns, Postgres's limit", tb.t.Key, maxColumns)
	}
	return nil
}

// target checks a link's target is an entity and returns its table key.

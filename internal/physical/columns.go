package physical

import (
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/models"
)

func (tb *tableBuilder) target(place string, r models.Resolved) (string, error) {
	dom, ok := object(tb.f, r.Domain)
	if r.Model == "" || !ok {
		return "", invalid(place, "links to a model that does not exist")
	}
	model, ok := object(dom, r.Model)
	if !ok {
		return "", invalid(place, "links to a model that does not exist")
	}
	if !models.IsTable(model) {
		return "", invalid(place, "links to a model without a table")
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
			return errs.New(errs.UnsupportedChange, "%s: a many link inside an embedded model is not supported", place)
		}
		// Not RESTRICT: Postgres 18 has an error of its own for it (23001), which
		// PostgREST answers with 400, and it says the same at the end of a statement.
		od := fieldSetting(def, "on_delete", "cascade")
		s, _ := od.(string)
		onDelete, ok := map[string]string{"cascade": "CASCADE", "restrict": "NO ACTION"}[s]
		if !ok {
			return unsupportedSetting(place, "on_delete", od)
		}
		return tb.join(field, ref, r, onDelete)
	}
	od := fieldSetting(def, "on_delete", "no_action")
	s, _ := od.(string)
	onDelete, ok := onDeleteSQL[s]
	if !ok || (onDelete == "SET NULL" && !null) {
		// SET NULL on a NOT NULL column fails at delete time; CheckDB refuses
		// it too, but Build does not rely on that.
		return unsupportedSetting(place, "on_delete", od)
	}
	c, err := tb.idColumn(key, Ident(rawName+"_id"), !null)
	if err != nil {
		return err
	}
	tb.add(c)
	t := tb.t
	tb.references(t, key, c.Name, ref, r, onDelete)
	if r.One {
		t.Uniques = append(t.Uniques, &Unique{Name: constraintName(t.Name, c.Name, "key"), Columns: t.inWorkspace(key)})
	}
	return nil
}

// references adds the foreign key from column key of t to the table ref of the
// model r links to, and its index. Both rows of a link inside a workspace are
// in the same one: Postgres applies no row rules when it checks a link. A link
// that access rules refuse, as there may be between two steps, has no foreign
// key: there may be no key to reference.
func (tb *tableBuilder) references(t *Table, key, column, ref string, r models.Resolved, onDelete string) {
	to := models.AccessOf(tb.f, r.Domain, r.Model)
	fk := &ForeignKey{Name: constraintName(t.Name, column, "fkey"), Columns: []string{key}, RefTable: ref, RefColumns: []string{"id"}, OnDelete: onDelete}
	if to == models.AccessWorkspace {
		fk.Columns, fk.RefColumns = t.inWorkspace(key), t.inWorkspace("id")
		if onDelete == "SET NULL" && len(fk.Columns) > 1 {
			fk.SetNull = []string{key}
		}
	}
	if t.Access == "" || models.MayLink(t.Access, to) {
		t.ForeignKeys = append(t.ForeignKeys, fk)
	}
	t.Indexes = append(t.Indexes, &Index{Name: constraintName(t.Name, column, "idx"), Columns: fk.Columns})
}

// person makes the column key a member of the row's workspace.
func (tb *tableBuilder) person(key, column, onDelete string) {
	t := tb.t
	fk := &ForeignKey{Name: constraintName(t.Name, column, "fkey"), Columns: t.inWorkspace(key), RefTable: MembersTable, RefColumns: []string{WorkspaceKey, "user_id"}, OnDelete: onDelete}
	if onDelete == "SET NULL" {
		fk.SetNull = []string{key}
	}
	t.ForeignKeys = append(t.ForeignKeys, fk)
	t.Indexes = append(t.Indexes, &Index{Name: constraintName(t.Name, column, "idx"), Columns: fk.Columns})
}

// join adds the join table of a many link. The target column is
// <target model>_id, or <field>_id when that would clash with the owner's.
// onDelete is what a link does when the row that it leads to goes; when its
// owner goes, it always goes too. On a self link whose field is named after the model (user.user) the two
// still clash; checkNames refuses the duplicate column.
func (tb *tableBuilder) join(field, ref string, r models.Resolved, onDelete string) error {
	targetModel := r.Model
	var schema, name string
	if tb.schemaMode {
		schema, name = Ident(tb.domain), Ident(tb.model+"_"+field)
	} else {
		name = Ident(tb.domain + "_" + tb.model + "_" + field)
	}
	j := &Table{Key: tb.t.Key + "." + field, Schema: schema, Name: name, PrimaryKey: []string{"owner", "target"}, Access: tb.t.Access, Model: tb.t.Key}
	j.addWorkspace()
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
	j.Columns = append(j.Columns, owner, target)
	j.ForeignKeys = append(j.ForeignKeys, &ForeignKey{Name: constraintName(name, owner.Name, "fkey"),
		Columns: j.inWorkspace("owner"), RefTable: tb.t.Key, RefColumns: j.inWorkspace("id"), OnDelete: "CASCADE"})
	tb.references(j, "target", target.Name, ref, r, onDelete)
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
		tb.expanded++
		if err := tb.checkSize(); err != nil {
			return err
		}
		if slices.Contains(values, vkey) {
			return invalid(place, "embedded model %s contains itself as columns", vkey)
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
	if r.Items.Kind == models.Virtual {
		return invalid(place, "a virtual model cannot be stored")
	}
	var checks []string
	if array, ok := tb.cat.Lookup("array"); ok {
		var err error
		if checks, err = array.Checks(models.SettingsOf(r), Quote(name)); err != nil {
			return invalid(place, "%v", err)
		}
	}
	store := fieldSetting(def, "store", "jsonb")
	switch store {
	case "jsonb":
		c := &Column{Key: key, Name: name, Type: "jsonb", NotNull: !null}
		if len(checks) > 0 { // what isn't a list has no length, and Postgres would fail to ask; NULL breaks no check
			c.Check = "CASE WHEN jsonb_typeof(" + Quote(name) + ") <> 'array' THEN false ELSE " + and(checks) + " END"
		}
		tb.add(c)
		return nil
	case "array":
		it := r.Items
		if it.Kind != models.Plain || it.Type.Name == "enum" {
			return unsupportedSetting(place, "store", store)
		}
		settings := models.SettingsOf(*it)
		for k := range settings {
			if _, isCheck := it.Type.PG.Checks[k]; isCheck || slices.Contains(it.Type.PG.Typmods, k) {
				return unsupportedSetting(place, "store", store)
			}
		}
		typ, each, err := tb.cat.Column(it.Type, settings, Quote(name), tb.domains)
		if err != nil {
			return invalid(place, "%v", err)
		}
		if len(each) > 0 {
			return unsupportedSetting(place, "store", store)
		}
		// scalars' checks count what is in jsonb; the column's own name is quoted.
		for i, c := range checks {
			checks[i] = "cardinality" + strings.TrimPrefix(c, "jsonb_array_length")
		}
		tb.add(&Column{Key: key, Name: name, Type: typ + "[]", Check: and(checks), NotNull: !null})
		return nil
	}
	return unsupportedSetting(place, "store", store)
}

func (tb *tableBuilder) plain(place string, r models.Resolved, key, name string, null bool) error {
	if r.Type.Name == "enum" {
		return tb.enum(place, r, key, name, null)
	}
	typ, checks, err := tb.cat.Column(r.Type, models.SettingsOf(r), Quote(name), tb.domains)
	if err != nil {
		return invalid(place, "%v", err)
	}
	tb.add(&Column{Key: key, Name: name, Type: typ, Check: and(checks), NotNull: !null})
	return nil
}

// enum adds an enum column. A copy of an entity's enum field reuses that
// field's type; anything else gets its own <table>_<column> type. With access
// rules it is text with a check: beside row rules, Postgres uses no index for
// a filter on an enum type.
func (tb *tableBuilder) enum(place string, r models.Resolved, key, name string, null bool) error {
	if sd, sm, sf, ok := tb.entityField(r.Source); ok && !tb.access {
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
	seen := map[string]bool{}
	for _, v := range list {
		s, isStr := v.(string)
		if !isStr {
			return invalid(place, "enum values must be strings")
		}
		// Postgres refuses these when the type is created; refuse them here,
		// before anything runs.
		switch {
		case len(s) > maxIdent:
			return invalid(place, "enum value %q is %d bytes; Postgres allows %d", s, len(s), maxIdent)
		case seen[s]:
			return invalid(place, "enum value %q is listed twice", s)
		}
		seen[s] = true
		values = append(values, s)
	}
	if tb.access {
		quoted := make([]string, len(values))
		for i, v := range values {
			quoted[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
		}
		tb.add(&Column{Key: key, Name: name, Type: "text", NotNull: !null, Values: values,
			Check: Quote(name) + " = ANY (ARRAY[" + strings.Join(quoted, ", ") + "])"})
		return nil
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
	if !ok || !models.IsTable(model) {
		return "", "", "", false
	}
	return d, m, f, true
}

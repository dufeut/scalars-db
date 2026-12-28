package sqlplan

import (
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
)

// hint is what a step tells the diff: how keys of the before schema map to
// the after schema, and which values to backfill.
type hint struct {
	table  func(key string) string        // old table key → new
	column func(table, key string) string // column key in the (new) table → new
	cols   []colTarget                    // backfill of columns
	jsons  []jsonTarget                   // backfill inside jsonb columns
	keys   []jsonRename                   // rename_field: keys to move inside jsonb columns
}

// colTarget fills the columns of a field: key itself, or the leaves under
// key + "." (the value is then taken at the matching path).
type colTarget struct {
	table, key string
	value      any
}

// jsonRename moves the key old to new at path (the value's place) inside the
// jsonb column of table, in every row.
type jsonRename struct {
	table, column string
	path          []string
	old, new      string
}

// jsonTarget fills path inside the jsonb column of table.
type jsonTarget struct {
	table, column string
	path          []string
	value         any
	change        bool // change_field: a JSON null at path is filled too
}

func identity() *hint {
	return &hint{
		table:  func(k string) string { return k },
		column: func(_, k string) string { return k },
	}
}

// hintFor reads a step: renames map keys, add_field and change_field carry
// their backfill. before and after are the models files around the step.
func hintFor(s models.Step, before, after *jsonx.Object, cat *catalog.Catalog) (*hint, error) {
	h := identity()
	switch s.Kind {
	case "rename_domain":
		from, to := s.From.(string)+":", s.To.(string)+":"
		h.table = func(k string) string {
			if strings.HasPrefix(k, from) {
				return to + k[len(from):]
			}
			return k
		}
	case "rename_model":
		from, to := s.Domain+":"+s.From.(string), s.Domain+":"+s.To.(string)
		h.table = func(k string) string {
			if k == from || strings.HasPrefix(k, from+".") {
				return to + k[len(from):]
			}
			return k
		}
	case "rename_field":
		old, nw := s.From.(string), s.To.(string)
		owner := s.Domain + ":" + s.Model
		h.table = func(k string) string {
			if k == owner+"."+old {
				return owner + "." + nw
			}
			return k
		}
		prefixes := map[string][]string{}
		places, err := embeddings(before, s.Domain, s.Model, cat)
		if err != nil {
			return nil, err
		}
		for _, e := range places {
			switch e.mode {
			case embedColumns:
				prefixes[e.table] = append(prefixes[e.table], e.prefix)
			case embedJSON:
				h.keys = append(h.keys, jsonRename{table: e.table, column: e.column, path: e.path, old: old, new: nw})
			}
			// Inside a list (embedList) the value has no fixed path: existing
			// rows keep the old key, the same limit as for backfills.
		}
		h.column = func(t, k string) string {
			for _, p := range prefixes[t] {
				if f := p + old; k == f || strings.HasPrefix(k, f+".") {
					return p + nw + k[len(f):]
				}
			}
			return k
		}
	case "add_field", "change_field":
		if s.HasBackfill {
			if err := h.backfill(s, after, cat); err != nil {
				return nil, err
			}
		}
	}
	return h, nil
}

// backfill records where the step's backfill goes: every place the model's
// field lands, as long as the field is required after the step.
func (h *hint) backfill(s models.Step, after *jsonx.Object, cat *catalog.Catalog) error {
	model := modelOf(after, s.Domain, s.Model)
	if model == nil {
		return nil
	}
	def, _ := model.Get(s.Name)
	place := s.Domain + ":" + s.Model + "." + s.Name
	if r := models.Resolve(after, s.Domain, def, cat); r.Kind == models.Link && r.Many {
		return errs.New(errs.UnsupportedBackfill, "%s: a many link has no column to backfill (its rows live in a join table)", place)
	}
	if models.IsNullable(after, s.Domain, def, cat) {
		return nil
	}
	if s.Backfill == nil {
		return errs.New(errs.UnsupportedBackfill, "%s: a required field cannot be backfilled with null", place)
	}
	places, err := embeddings(after, s.Domain, s.Model, cat)
	if err != nil {
		return err
	}
	for _, e := range places {
		switch e.mode {
		case embedColumns:
			h.cols = append(h.cols, colTarget{table: e.table, key: e.prefix + s.Name, value: s.Backfill})
		case embedJSON:
			path := append(slices.Clone(e.path), s.Name)
			h.jsons = append(h.jsons, jsonTarget{table: e.table, column: e.column, path: path, value: s.Backfill, change: s.Kind == "change_field"})
		case embedList:
			return errs.New(errs.UnsupportedBackfill, "%s: the model is embedded in a list (in %s); scalars-db cannot backfill inside lists", place, e.table)
		}
	}
	return nil
}

// fill is the backfill value of column key of table, if it is a target.
func (h *hint) fill(table, key string) (any, bool) {
	for _, c := range h.cols {
		if c.table != table {
			continue
		}
		if key == c.key {
			return c.value, true
		}
		if rest, ok := strings.CutPrefix(key, c.key+"."); ok {
			v := c.value
			for _, p := range strings.Split(rest, ".") {
				o, isObj := v.(*jsonx.Object)
				if !isObj {
					return nil, false
				}
				if v, isObj = o.Get(p); !isObj {
					return nil, false
				}
			}
			return v, v != nil
		}
	}
	return nil, false
}

// remap returns a copy of s with its keys in the after schema's terms.
func (h *hint) remap(s *physical.Schema) *physical.Schema {
	out := &physical.Schema{Schemas: s.Schemas}
	for _, e := range s.Enums {
		c := *e
		c.Key = h.enumKey(e.Key)
		out.Enums = append(out.Enums, &c)
	}
	for _, t := range s.Tables {
		nk := h.table(t.Key)
		col := func(k string) string { return h.column(nk, k) }
		cols := func(ks []string) []string {
			r := make([]string, len(ks))
			for i, k := range ks {
				r[i] = col(k)
			}
			return r
		}
		nt := &physical.Table{Key: nk, Schema: t.Schema, Name: t.Name, Access: t.Access, Model: h.table(t.Model), PrimaryKey: cols(t.PrimaryKey)}
		for _, c := range t.Columns {
			cc := *c
			cc.Key = col(c.Key)
			if c.Enum != "" {
				cc.Enum = h.enumKey(c.Enum)
			}
			nt.Columns = append(nt.Columns, &cc)
		}
		for _, fk := range t.ForeignKeys {
			c := *fk
			c.Columns, c.RefTable = cols(fk.Columns), h.table(fk.RefTable)
			if fk.SetNull != nil {
				c.SetNull = cols(fk.SetNull)
			}
			nt.ForeignKeys = append(nt.ForeignKeys, &c)
		}
		for _, u := range t.Uniques {
			nt.Uniques = append(nt.Uniques, &physical.Unique{Name: u.Name, Columns: cols(u.Columns)})
		}
		for _, x := range t.Indexes {
			nt.Indexes = append(nt.Indexes, &physical.Index{Name: x.Name, Columns: cols(x.Columns)})
		}
		out.Tables = append(out.Tables, nt)
	}
	return out
}

func (h *hint) enumKey(k string) string {
	t, c, ok := strings.Cut(k, "#")
	if !ok {
		return k
	}
	nt := h.table(t)
	return nt + "#" + h.column(nt, c)
}

type embedMode int

const (
	embedColumns embedMode = iota // fields are columns under prefix
	embedJSON                     // fields are keys at path inside column
	embedList                     // inside a list: no fixed place
)

// embedding is one place where the fields of a model land in a table.
type embedding struct {
	mode   embedMode
	table  string
	prefix string   // embedColumns: column key prefix ("" or "ship_to.")
	column string   // embedJSON: the jsonb column key
	path   []string // embedJSON: the path of the value inside it
}

func modelOf(f *jsonx.Object, d, m string) *jsonx.Object {
	dv, _ := f.Get(d)
	dom, ok := dv.(*jsonx.Object)
	if !ok || strings.HasPrefix(d, "$") {
		return nil
	}
	mv, _ := dom.Get(m)
	model, _ := mv.(*jsonx.Object)
	return model
}

// embeddings lists where the fields of model d:m land in the tables of f: the
// model's own table when it is an entity, and every embedding of it as a
// value, followed through nested values, in file order. It refuses more than
// maxPlaces: embedded models that nest several times each multiply.
func embeddings(f *jsonx.Object, d, m string, cat *catalog.Catalog) ([]embedding, error) {
	w := &walker{f: f, cat: cat, target: d + ":" + m}
	for _, dk := range f.Keys() {
		if strings.HasPrefix(dk, "$") {
			continue
		}
		dv, _ := f.Get(dk)
		dom, ok := dv.(*jsonx.Object)
		if !ok {
			continue
		}
		for _, mk := range dom.Keys() {
			model := modelOf(f, dk, mk)
			if strings.HasPrefix(mk, "$") || model == nil || !models.IsTable(model) {
				continue
			}
			key := dk + ":" + mk
			if key == w.target {
				w.out = append(w.out, embedding{mode: embedColumns, table: key})
			}
			w.walk(dk, model, embedding{mode: embedColumns, table: key}, []string{key})
		}
	}
	if w.places > maxPlaces {
		return nil, errs.New(errs.UnsupportedChange, "%s:%s: embedded models are nested in more than %d places", d, m, maxPlaces)
	}
	return w.out, nil
}

// maxPlaces bounds the walk through nested values.
const maxPlaces = 100_000

type walker struct {
	f      *jsonx.Object
	cat    *catalog.Catalog
	target string
	places int
	out    []embedding
}

func (w *walker) walk(d string, model *jsonx.Object, at embedding, chain []string) {
	for _, field := range models.Fields(model) {
		def, _ := model.Get(field)
		r := models.Resolve(w.f, d, def, w.cat)
		next := at
		var vd, vm string
		switch {
		case r.Kind == models.Embedded:
			vd, vm = r.Domain, r.Model
			switch at.mode {
			case embedColumns:
				if store(def) == "columns" {
					next.prefix = at.prefix + field + "."
				} else {
					next = embedding{mode: embedJSON, table: at.table, column: at.prefix + field}
				}
			case embedJSON:
				next.path = append(slices.Clone(at.path), field)
			}
		case r.Kind == models.List && r.Items != nil && r.Items.Kind == models.Embedded:
			vd, vm = r.Items.Domain, r.Items.Model
			next = embedding{mode: embedList, table: at.table}
		default:
			continue
		}
		key := vd + ":" + vm
		vmodel := modelOf(w.f, vd, vm)
		if vmodel == nil || slices.Contains(chain, key) {
			continue
		}
		if w.places++; w.places > maxPlaces {
			return
		}
		if key == w.target {
			w.out = append(w.out, next)
		}
		w.walk(vd, vmodel, next, append(slices.Clone(chain), key))
	}
}

// store is a field's own $db store setting, "jsonb" when unset.
func store(def any) string {
	o, ok := def.(*jsonx.Object)
	if !ok {
		return "jsonb"
	}
	dv, _ := o.Get("$db")
	db, ok := dv.(*jsonx.Object)
	if !ok {
		return "jsonb"
	}
	v, _ := db.Get("store")
	if s, ok := v.(string); ok {
		return s
	}
	return "jsonb"
}

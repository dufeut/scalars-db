package models

import (
	"slices"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

const (
	accessKey   = "access"
	personKey   = "person"
	onDeleteKey = "on_delete"
	setKey      = "set"
)

// Who reaches the rows of a model, as its $db says.
const (
	AccessWorkspace = "workspace" // members of the row's workspace; the default
	AccessShared    = "shared"    // everybody signed in reads, nobody changes
	AccessPrivate   = "private"   // nobody, through the API
)

// When a field is given through the API, as its $db "set" says. Without it, at
// any time.
const (
	SetOnce  = "once"  // with a new row, then never again
	SetLater = "later" // not with a new row, only by a change
	SetNever = "never" // only by the database, or a program of the owner's
)

// HasAccess reports whether the project has access rules.
func HasAccess(f *jsonx.Object) bool {
	v, _ := f.Get(dbKey)
	db, ok := v.(*jsonx.Object)
	return ok && mustGet(db, accessKey) == any(AccessWorkspace)
}

// AccessOf is who reaches the rows of model d:m, or "" in a project without
// access rules.
func AccessOf(f *jsonx.Object, d, m string) string {
	if !HasAccess(f) {
		return ""
	}
	if model := getModel(f, d, m); model != nil {
		if db, err := modelDB(model); err == nil && db != nil {
			if s, ok := mustGet(db, accessKey).(string); ok {
				return s
			}
		}
	}
	return AccessWorkspace
}

// Person says whether field name of model d:m is a member of the row's
// workspace, and what happens to the row when that member goes: "set_null" or
// "cascade". Between two steps the setting may not fit its field; it is then
// no person yet, and a whole version is checked by CheckAccess.
func Person(f *jsonx.Object, d, m, name string, cat *catalog.Catalog) (onDelete string, ok bool) {
	model := getModel(f, d, m)
	if model == nil {
		return "", false
	}
	def, _ := model.Get(name)
	db, err := fieldDB(def)
	if err != nil || db == nil || !has(db, personKey) {
		return "", false
	}
	return personOf(f, d, m, def, db, cat)
}

func personOf(f *jsonx.Object, d, m string, def any, db *jsonx.Object, cat *catalog.Catalog) (string, bool) {
	if !IsTable(getModel(f, d, m)) || AccessOf(f, d, m) != AccessWorkspace || !isText(Resolve(f, d, def, cat)) {
		return "", false
	}
	if mustGet(db, onDeleteKey) == any("cascade") {
		return "cascade", true
	}
	return "set_null", IsNullable(f, d, def, cat)
}

// SetOf is when field name of model d:m is given: SetOnce, SetLater, SetNever,
// or "" for at any time. Like a person's, a setting that doesn't fit its field,
// as there may be between two steps, counts as none; CheckAccess refuses it.
func SetOf(f *jsonx.Object, d, m, name string, cat *catalog.Catalog) string {
	model := getModel(f, d, m)
	if model == nil || !IsTable(model) || AccessOf(f, d, m) != AccessWorkspace {
		return ""
	}
	def, _ := model.Get(name)
	db, err := fieldDB(def)
	if err != nil || db == nil {
		return ""
	}
	s, _ := mustGet(db, setKey).(string)
	if !slices.Contains(fieldValues(f, d, def, setKey, cat), s) || s != SetOnce && !startsWithout(f, d, m, name, cat) {
		return ""
	}
	return s
}

// startsWithout reports whether a row can be added that doesn't give the field.
func startsWithout(f *jsonx.Object, d, m, name string, cat *catalog.Catalog) bool {
	def, _ := getModel(f, d, m).Get(name)
	if db, _ := fieldDB(def); db != nil && has(db, lastKey) && isMoment(Resolve(f, d, def, cat)) {
		return true // a new row is a change too
	}
	_, ok := DefaultOf(f, d, m, name, cat)
	return ok || IsNullable(f, d, def, cat)
}

func isText(r Resolved) bool { return r.Kind == Plain && r.Type.Name == "string" }

// CheckAccess refuses what access rules cannot protect in a whole version:
// settings where they mean nothing, a column the workspace needs, links that
// would leak or could not be checked, and people who could not be removed.
func CheckAccess(f *jsonx.Object, cat *catalog.Catalog) error {
	for _, d := range f.Keys() {
		dv, _ := f.Get(d)
		dom, ok := dv.(*jsonx.Object)
		if isMeta(d) || !ok {
			continue
		}
		for _, m := range dom.Keys() {
			model := getModel(f, d, m)
			if isMeta(m) || model == nil {
				continue
			}
			if err := checkModelAccess(f, d, m, model, cat); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkModelAccess(f *jsonx.Object, d, m string, model *jsonx.Object, cat *catalog.Catalog) error {
	place := d + ":" + m
	refuse := func(place, format string, args ...any) error {
		e := errs.New(errs.UnsupportedSetting, format, args...)
		e.Message = place + ": " + e.Message
		return e
	}
	db, err := modelDB(model)
	if err != nil {
		return refuse(place, "%s", messageOf(err))
	}
	if db != nil && has(db, accessKey) {
		v := mustGet(db, accessKey)
		if v == any("org") {
			return refuse(place, "$db %q: \"org\" is reserved for rows of a whole org, and not built yet", accessKey)
		}
		if s, isStr := v.(string); !isStr || !slices.Contains(settings().modelAccess(), s) {
			return unsupported(place, accessKey, mustMarshalValue(v))
		}
		if !IsTable(model) {
			return refuse(place, "$db %q: the model has no table", accessKey)
		}
		if !HasAccess(f) {
			return refuse(place, "$db %q needs $db %q at the project", accessKey, accessKey)
		}
	}
	access := AccessOf(f, d, m)
	for _, name := range Fields(model) {
		def, _ := model.Get(name)
		at := place + "." + name
		if fdb, err := fieldDB(def); err == nil && fdb != nil && has(fdb, personKey) {
			if _, ok := personOf(f, d, m, def, fdb, cat); !ok {
				if isText(Resolve(f, d, def, cat)) && IsTable(model) && access == AccessWorkspace {
					return refuse(at, "$db %q: a required field needs %q: \"cascade\", or nobody it names could be removed", personKey, onDeleteKey)
				}
				return refuse(at, "$db %q is only for a string of a model with access %q", personKey, AccessWorkspace)
			}
		}
		if fdb, err := fieldDB(def); err == nil && fdb != nil && has(fdb, setKey) {
			if !IsTable(model) || access != AccessWorkspace {
				return refuse(at, "$db %q is only for a field of a model with access %q", setKey, AccessWorkspace)
			}
			if s := mustGet(fdb, setKey); s != any(SetOnce) && !startsWithout(f, d, m, name, cat) {
				return refuse(at, "$db %q = %q: a field that a new row can't have must be nullable or have a %q", setKey, s, defaultKey)
			}
		}
		if access == "" || !IsTable(model) {
			continue
		}
		r := Resolve(f, d, def, cat)
		if access == AccessWorkspace && (name == "workspace_id" || name == "workspace" && r.Kind == Link && !r.Many) {
			return refuse(at, "the column workspace_id is the row's workspace; use another name")
		}
		if access == AccessWorkspace && name == "created_by" && r.Kind != Link {
			return refuse(at, "the column created_by is who added the row; use another name")
		}
		if to := leakingLink(f, d, def, access, cat, map[string]bool{}); to != "" {
			return refuse(at, "a model with access %q cannot link to %s, which has access %q", access, to, accessOfKey(f, to))
		}
		if access == AccessWorkspace && r.Kind == Link && keeps(f, d, m, def, r, cat) && goesWithPerson(f, r.Domain, r.Model, cat, map[string]bool{}) {
			return refuse(at, "$db %q: a row of \"%s:%s\" goes when the person that it names leaves the workspace, so nothing may keep it, or nobody could remove that person", onDeleteKey, r.Domain, r.Model)
		}
	}
	return nil
}

// keeps: whether a link of model d:m can hold back the deletion of the row it
// leads to, with nobody but who added the record able to end that. Without
// created_by: own a manager may clear a link to one row, as ever.
func keeps(f *jsonx.Object, d, m string, def any, r Resolved, cat *catalog.Catalog) bool {
	var onDelete any
	if db, _ := fieldDB(def); db != nil {
		onDelete = mustGet(db, onDeleteKey)
	}
	if r.Many {
		return onDelete == any("restrict")
	}
	if onDelete == any("cascade") || onDelete == any("set_null") {
		return false
	}
	rules, err := StatusOf(f, d, m, cat)
	return err == nil && (rules.ChangeOwn || rules.DeleteOwn)
}

// goesWithPerson: whether a row of model d:m is deleted when a person leaves
// the workspace, itself or with a row that it links to. seen holds the models
// already looked into.
func goesWithPerson(f *jsonx.Object, d, m string, cat *catalog.Catalog, seen map[string]bool) bool {
	model := getModel(f, d, m)
	if model == nil || seen[d+":"+m] {
		return false
	}
	seen[d+":"+m] = true
	for _, name := range Fields(model) {
		if onDelete, ok := Person(f, d, m, name, cat); ok && onDelete == "cascade" {
			return true
		}
		def, _ := model.Get(name)
		db, err := fieldDB(def)
		if err != nil || db == nil || mustGet(db, onDeleteKey) != any("cascade") {
			continue
		}
		if r := Resolve(f, d, def, cat); r.Kind == Link && !r.Many && goesWithPerson(f, r.Domain, r.Model, cat, seen) {
			return true
		}
	}
	return false
}

func accessOfKey(f *jsonx.Object, key string) string {
	r, _ := parseRef(key)
	return AccessOf(f, r.domain, r.model)
}

// mayLink says which access a model's links may lead to.
var mayLink = map[string][]string{
	AccessWorkspace: {AccessWorkspace, AccessShared},
	AccessShared:    {AccessShared},
	AccessPrivate:   {AccessPrivate, AccessShared},
}

// MayLink reports whether a model with access from can link to one with to.
func MayLink(from, to string) bool { return slices.Contains(mayLink[from], to) }

// leakingLink is the model a field links to although a model with access may
// not, also in lists and in the embedded models it holds, or "". seen holds
// the embedded models already looked into.
func leakingLink(f *jsonx.Object, d string, def any, access string, cat *catalog.Catalog, seen map[string]bool) string {
	return leaking(f, Resolve(f, d, def, cat), access, cat, seen)
}

func leaking(f *jsonx.Object, r Resolved, access string, cat *catalog.Catalog, seen map[string]bool) string {
	switch r.Kind {
	case Link:
		target := getModel(f, r.Domain, r.Model)
		if target != nil && IsTable(target) && !MayLink(access, AccessOf(f, r.Domain, r.Model)) {
			return r.Domain + ":" + r.Model
		}
	case List:
		if r.Items != nil {
			return leaking(f, *r.Items, access, cat, seen)
		}
	case Embedded:
		key := r.Domain + ":" + r.Model
		model := getModel(f, r.Domain, r.Model)
		if seen[key] || model == nil {
			return ""
		}
		seen[key] = true
		for _, name := range Fields(model) {
			def, _ := model.Get(name)
			if to := leakingLink(f, r.Domain, def, access, cat, seen); to != "" {
				return to
			}
		}
	}
	return ""
}

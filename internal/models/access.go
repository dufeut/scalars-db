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
)

// Who reaches the rows of a model, as its $db says.
const (
	AccessWorkspace = "workspace" // members of the row's workspace; the default
	AccessShared    = "shared"    // everybody signed in reads, nobody changes
	AccessPrivate   = "private"   // nobody, through the API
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
		if access == "" || !IsTable(model) {
			continue
		}
		r := Resolve(f, d, def, cat)
		if access == AccessWorkspace && (name == "workspace_id" || name == "workspace" && r.Kind == Link && !r.Many) {
			return refuse(at, "the column workspace_id is the row's workspace; use another name")
		}
		if to := leakingLink(f, d, def, access, cat, map[string]bool{}); to != "" {
			return refuse(at, "a model with access %q cannot link to %s, which has access %q", access, to, accessOfKey(f, to))
		}
	}
	return nil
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

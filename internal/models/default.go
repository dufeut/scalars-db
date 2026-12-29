package models

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

const defaultKey = "default"

// DefaultNow is the one special default: of a date_time the time of the
// request, of a date its day in UTC. On any other type it is a text.
const DefaultNow = "now"

// DefaultOf is the first value of field name of model d:m: a string, a
// json.Number or a bool. Like SetOf's, one that doesn't fit its field, as
// there may be between two steps, counts as none; CheckDB refuses it.
func DefaultOf(f *jsonx.Object, d, m, name string, cat *catalog.Catalog) (v any, ok bool) {
	model := getModel(f, d, m)
	if model == nil {
		return nil, false
	}
	def, _ := model.Get(name)
	db, err := fieldDB(def)
	if err != nil || db == nil || !has(db, defaultKey) || whyNoDefault(f, d, m, name, cat) != "" {
		return nil, false
	}
	return mustGet(db, defaultKey), true
}

// IsNow reports whether a default is the time of the request.
func IsNow(t *catalog.Type, v any) bool {
	return t != nil && v == any(DefaultNow) && slices.Contains(settings().Field[defaultKey][t.Name], DefaultNow)
}

const day, hour, zone = `[0-9]{4}-[0-9]{2}-[0-9]{2}`, `[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?`, `([Zz]|[+-][0-9]{2}:[0-9]{2})`

// timeForms is how a time is written. Postgres takes more, to our harm: words
// such as "now" and "today", of which a default would keep the time of its
// deployment, and a moment without its zone, which it reads in the server's.
var timeForms = map[string]struct {
	fits *regexp.Regexp
	like string
}{
	"date":        {regexp.MustCompile("^" + day + "$"), `"2026-12-31", or "now"`},
	"timestamptz": {regexp.MustCompile("^" + day + "[Tt]" + hour + zone + "$"), `"2026-12-31T09:00:00Z", or "now"`},
	"timestamp":   {regexp.MustCompile("^" + day + "[Tt]" + hour + "$"), `"2026-12-31T09:00:00", without a zone`},
	"timetz":      {regexp.MustCompile("^" + hour + zone + "$"), `"09:00:00Z"`},
	"time":        {regexp.MustCompile("^" + hour + "$"), `"09:00:00", without a zone`},
}

var jsonNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

func checkDefault(f *jsonx.Object, d, m, name string, cat *catalog.Catalog) error {
	if why := whyNoDefault(f, d, m, name, cat); why != "" {
		return errs.New(errs.UnsupportedSetting, "%s:%s.%s: $db %q: %s", d, m, name, defaultKey, why)
	}
	return nil
}

// whyNoDefault is why a field can't have the default it has, or "". What only
// the type's own check knows, Postgres is asked before a revision.
func whyNoDefault(f *jsonx.Object, d, m, name string, cat *catalog.Catalog) string {
	model := getModel(f, d, m)
	if !IsTable(model) {
		return "the model has no table"
	}
	def, _ := model.Get(name)
	db, _ := fieldDB(def)
	v := mustGet(db, defaultKey)
	r := Resolve(f, d, def, cat)
	switch r.Kind {
	case Link:
		return "a link has none"
	case List:
		return "a list has none"
	case Embedded, Virtual:
		return "a field that holds an embedded model has none"
	case Unknown:
		return "the field has no known type"
	}
	if has(db, personKey) {
		return "a person has none"
	}
	if entries, _ := Uniques(model); !IsNow(r.Type, v) && slices.ContainsFunc(entries, func(e []string) bool { return len(e) == 1 && e[0] == name }) {
		return "the field is unique, so only one row could have it"
	}
	s, isStr := v.(string)
	switch r.Type.PG.Type {
	case "jsonb", "bytea":
		return fmt.Sprintf("a field of type %q has none", r.Type.Name)
	case "enum":
		o, _ := r.Def.(*jsonx.Object)
		if o == nil {
			return "the enum has no values"
		}
		if values, _ := mustGet(o, "values").([]any); !isStr || !slices.Contains(values, any(s)) {
			return fmt.Sprintf("%s is not one of the enum's values", mustMarshalValue(v))
		}
	case "boolean":
		if _, isBool := v.(bool); !isBool {
			return "it must be true or false"
		}
	case "smallint", "integer", "bigint", "numeric", "real", "double precision":
		_, isNumber := v.(json.Number)
		if !isNumber && !(isStr && jsonNumber.MatchString(s)) {
			return "it must be a number, or a text that is one"
		}
	case "date", "timestamp", "timestamptz", "time", "timetz":
		if form := timeForms[r.Type.PG.Type]; !IsNow(r.Type, v) && !(isStr && form.fits.MatchString(s)) {
			return "it must be a text such as " + form.like
		}
	default:
		if !isStr {
			return "it must be a text"
		}
	}
	return ""
}

package models

import (
	"errors"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
)

// accessFile is a models file with access on, a model of each kind of access
// and the given extra models in domain d.
func accessFile(extra string) string {
	return `{"$db":{"access":"workspace"},"d":{
		"w":{"name":"string","who":{"type":"string","nullable":true}},
		"s":{"$db":{"access":"shared"},"name":"string"},
		"p":{"$db":{"access":"private"},"name":"string"}` + extra + `}}`
}

func TestCheckAccess(t *testing.T) {
	link := func(access, to, more string) string {
		db := ""
		if access != "" {
			db = `"$db":{"access":"` + access + `"},`
		}
		return `,"x":{` + db + `"l":{"type":"link","to":"` + to + `"` + more + `}}`
	}
	person := func(modelDB, def string) string { return `,"x":{` + modelDB + `"a":` + def + `}` }
	const member = `"$db":{"person":"member"}`

	for name, f := range map[string]string{
		"every kind":                     accessFile(""),
		"workspace to workspace":         accessFile(link("", "w", "")),
		"workspace to shared":            accessFile(link("", "s", "")),
		"many to workspace":              accessFile(link("", "w", `,"many":true`)),
		"shared to shared":               accessFile(link("shared", "s", "")),
		"private to private":             accessFile(link("private", "p", "")),
		"private to shared":              accessFile(link("private", "s", "")),
		"a person":                       accessFile(person("", `{"type":"string","nullable":true,`+member+`}`)),
		"a person who takes it along":    accessFile(person("", `{"type":"string","$db":{"person":"member","on_delete":"cascade"}}`)),
		"a person who leaves it":         accessFile(person("", `{"type":"string","nullable":true,"$db":{"person":"member","on_delete":"set_null"}}`)),
		"a unique person":                accessFile(person(`"$db":{"unique":["a"]},`, `{"type":"string","nullable":true,`+member+`}`)),
		"a copy of a string is a person": accessFile(person("", `{"type":"w.who",`+member+`}`)),
		"no access, any name":            `{"d":{"x":{"workspace_id":"string"}}}`,
		"access none":                    `{"$db":{"access":"none"},"d":{"x":{"a":"string"}}}`,
		"given once":                     accessFile(person("", `{"type":"string","$db":{"set":"once"}}`)),
		"given later":                    accessFile(person("", `{"type":"string","nullable":true,"$db":{"set":"later"}}`)),
		"never given":                    accessFile(person("", `{"type":"string","nullable":true,"$db":{"set":"never"}}`)),
		"a link given once":              accessFile(`,"x":{"l":{"type":"link","to":"w","$db":{"set":"once","on_delete":"cascade"}}}`),
		"embedded columns given once":    accessFile(`,"e":{"$kind":"embedded","a":"string"},"x":{"a":{"type":"e","$db":{"store":"columns","set":"once"}}}`),
		"a person given later":           accessFile(person("", `{"type":"string","nullable":true,"$db":{"person":"member","set":"later"}}`)),
		"no access, created_by":          `{"d":{"x":{"created_by":"string"}}}`,
		"created_by beside it":           accessFile(`,"x":{"$db":{"access":"shared"},"created_by":"string"}`),
		"a link created_by":              accessFile(`,"x":{"created_by":{"type":"link","to":"w"}}`),
		"workspace_id beside it":         accessFile(`,"x":{"$db":{"access":"shared"},"workspace_id":"string"}`),
	} {
		if err := CheckDB(obj(t, f), catalog.Default()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	for name, c := range map[string]struct{ f, say string }{
		"access unknown":               {`{"$db":{"access":"company"},"d":{}}`, "company"},
		"model access unknown":         {accessFile(`,"x":{"$db":{"access":"public"},"a":"string"}`), "public"},
		"model access not text":        {accessFile(`,"x":{"$db":{"access":["shared"]},"a":"string"}`), "shared"},
		"without the project's":        {`{"d":{"x":{"$db":{"access":"shared"},"a":"string"}}}`, "d:x"},
		"with the project's at none":   {`{"$db":{"access":"none"},"d":{"x":{"$db":{"access":"shared"},"a":"string"}}}`, "d:x"},
		"on an embedded model":         {accessFile(`,"x":{"$kind":"embedded","$db":{"access":"shared"},"a":"string"}`), "no table"},
		"on a virtual model":           {accessFile(`,"x":{"$kind":"virtual","$db":{"access":"shared"},"a":"string"}`), "no table"},
		"access org":                   {accessFile(`,"x":{"$db":{"access":"org"},"a":"string"}`), "reserved"},
		"a field created_by":           {accessFile(`,"x":{"created_by":"string"}`), "created_by"},
		"set to another word":          {accessFile(person("", `{"type":"string","$db":{"set":"always"}}`)), "always"},
		"set without access":           {`{"d":{"x":{"a":{"type":"string","$db":{"set":"once"}}}}}`, "set"},
		"set in shared":                {accessFile(person(`"$db":{"access":"shared"},`, `{"type":"string","$db":{"set":"once"}}`)), "set"},
		"set in private":               {accessFile(person(`"$db":{"access":"private"},`, `{"type":"string","$db":{"set":"once"}}`)), "set"},
		"set in embedded":              {accessFile(person(`"$kind":"embedded",`, `{"type":"string","$db":{"set":"once"}}`)), "set"},
		"set in virtual":               {accessFile(person(`"$kind":"virtual",`, `{"type":"string","$db":{"set":"once"}}`)), "set"},
		"set on a many link":           {accessFile(`,"x":{"l":{"type":"link","to":"w","many":true,"$db":{"set":"once"}}}`), "set"},
		"later, but required":          {accessFile(person("", `{"type":"string","$db":{"set":"later"}}`)), "nullable"},
		"never, but required":          {accessFile(person("", `{"type":"string","$db":{"set":"never"}}`)), "nullable"},
		"a field workspace_id":         {accessFile(`,"x":{"workspace_id":"string"}`), "workspace_id"},
		"a link workspace":             {accessFile(link("", "w", "")[:0] + `,"x":{"workspace":{"type":"link","to":"w"}}`), "workspace_id"},
		"shared to workspace":          {accessFile(link("shared", "w", "")), "d:w"},
		"shared to private":            {accessFile(link("shared", "p", "")), "d:p"},
		"workspace to private":         {accessFile(link("", "p", "")), "d:p"},
		"private to workspace":         {accessFile(link("private", "w", "")), "d:w"},
		"many, shared to workspace":    {accessFile(link("shared", "w", `,"many":true`)), "d:w"},
		"many, private to workspace":   {accessFile(link("private", "w", `,"many":true`)), "d:w"},
		"through a copy":               {accessFile(link("private", "p", "") + `,"y":{"c":"x.l"}`), "d:p"},
		"in an embedded model":         {accessFile(link("", "p", "")[:0] + `,"e":{"$kind":"embedded","l":{"type":"link","to":"p"}},"x":{"a":{"type":"e","$db":{"store":"columns"}}}`), "d:p"},
		"in a list of embedded ones":   {accessFile(`,"e":{"$kind":"embedded","l":{"type":"link","to":"p"}},"x":{"a":{"type":"array","items":"e"}}`), "d:p"},
		"person of another word":       {accessFile(person("", `{"type":"string","nullable":true,"$db":{"person":"user"}}`)), "user"},
		"person, a number":             {accessFile(person("", `{"type":"int32","nullable":true,`+member+`}`)), "person"},
		"person, a list":               {accessFile(person("", `{"type":"array","items":"string","nullable":true,`+member+`}`)), "person"},
		"person in shared":             {accessFile(person(`"$db":{"access":"shared"},`, `{"type":"string","nullable":true,`+member+`}`)), "person"},
		"person in private":            {accessFile(person(`"$db":{"access":"private"},`, `{"type":"string","nullable":true,`+member+`}`)), "person"},
		"person in embedded":           {accessFile(person(`"$kind":"embedded",`, `{"type":"string","nullable":true,`+member+`}`)), "person"},
		"person in virtual":            {accessFile(person(`"$kind":"virtual",`, `{"type":"string","nullable":true,`+member+`}`)), "person"},
		"person without access":        {`{"d":{"x":{"a":{"type":"string","nullable":true,` + member + `}}}}`, "person"},
		"person required, stays":       {accessFile(person("", `{"type":"string",`+member+`}`)), "person"},
		"person required, set_null":    {accessFile(person("", `{"type":"string","$db":{"person":"member","on_delete":"set_null"}}`)), "on_delete"},
		"person keeps them":            {accessFile(person("", `{"type":"string","nullable":true,"$db":{"person":"member","on_delete":"restrict"}}`)), "on_delete"},
		"person keeps them, no_action": {accessFile(person("", `{"type":"string","nullable":true,"$db":{"person":"member","on_delete":"no_action"}}`)), "on_delete"},
		"on_delete, not a person":      {accessFile(person("", `{"type":"string","nullable":true,"$db":{"on_delete":"cascade"}}`)), "on_delete"},
	} {
		err := CheckDB(obj(t, c.f), catalog.Default())
		var e *errs.Error
		if !errors.As(err, &e) || e.Code != errs.UnsupportedSetting || !strings.Contains(e.Message, c.say) {
			t.Errorf("%s: got %v, want unsupported_setting with %q", name, err, c.say)
		}
	}
}

func TestAccessOf(t *testing.T) {
	f := obj(t, accessFile(""))
	for m, want := range map[string]string{"w": AccessWorkspace, "s": AccessShared, "p": AccessPrivate} {
		if got := AccessOf(f, "d", m); got != want {
			t.Errorf("%s = %q, want %q", m, got, want)
		}
	}
	for _, s := range []string{`{"d":{"w":{"a":"string"}}}`, `{"$db":{"access":"none"},"d":{"w":{"a":"string"}}}`} {
		if got := AccessOf(obj(t, s), "d", "w"); got != "" {
			t.Errorf("%s: %q, want none", s, got)
		}
	}
}

// Every level is set, changed and cleared, and each undone by its inverse.
func TestSetDBAccess(t *testing.T) {
	for _, c := range []struct{ from, to, target, change, back string }{
		{`{"d":{"m":{"a":"string"}}}`, `{"d":{"m":{"a":"string"}},"$db":{"access":"workspace"}}`,
			`"target":{"level":"project"},"key":"access"`, `"to":"workspace"`, `"from":"workspace"`},
		{`{"d":{"m":{"a":"string"}}}`, `{"d":{"m":{"$db":{"access":"shared"},"a":"string"}}}`,
			`"target":{"level":"model","domain":"d","model":"m"},"key":"access"`, `"to":"shared"`, `"from":"shared"`},
		{`{"d":{"m":{"$db":{"access":"shared"},"a":"string"}}}`, `{"d":{"m":{"$db":{"access":"private"},"a":"string"}}}`,
			`"target":{"level":"model","domain":"d","model":"m"},"key":"access"`, `"from":"shared","to":"private"`, `"from":"private","to":"shared"`},
		{`{"d":{"m":{"a":"string"}}}`, `{"d":{"m":{"a":{"type":"string","$db":{"set":"once"}}}}}`,
			`"target":{"level":"field","domain":"d","model":"m","field":"a"},"key":"set"`, `"to":"once"`, `"from":"once"`},
		{`{"d":{"m":{"a":"string"}}}`, `{"d":{"m":{"a":{"type":"string","$db":{"person":"member"}}}}}`,
			`"target":{"level":"field","domain":"d","model":"m","field":"a"},"key":"person"`, `"to":"member"`, `"from":"member"`},
	} {
		f := obj(t, c.from)
		next, err := ApplyStep(f, step(t, `{"kind":"set_db",`+c.target+`,`+c.change+`}`))
		if err != nil {
			t.Errorf("%s: %v", c.change, err)
			continue
		}
		if got := text(t, next); got != c.to {
			t.Errorf("%s:\n got %s\nwant %s", c.change, got, c.to)
		}
		undone, err := ApplyStep(next, step(t, `{"kind":"set_db",`+c.target+`,`+c.back+`}`))
		if err != nil {
			t.Errorf("%s: %v", c.back, err)
			continue
		}
		if got := text(t, undone); got != c.from {
			t.Errorf("%s:\n got %s\nwant %s", c.back, got, c.from)
		}
	}
}

// A row that goes with the person it names can't be one that something keeps:
// that person could never be removed, by anybody.
func TestNobodyIsKept(t *testing.T) {
	const own = `"$db":{"change":{"created_by":"own"},"delete":{"created_by":"own"}},`
	const goes, stays = `"by":{"type":"string","$db":{"person":"member","on_delete":"cascade"}}`, `"by":{"type":"string","nullable":true,"$db":{"person":"member"}}`
	file := func(person, more, record string) string {
		return `{"$db":{"access":"workspace"},"d":{"file":{` + person + `},` + more + `"x":{` + record + `}}}`
	}
	link := func(to, more string) string { return `"r":{"type":"link","to":"` + to + `"` + more + `}` }
	const keep = `,"many":true,"$db":{"on_delete":"restrict"}`
	const scan = `"scan":{"of":{"type":"link","to":"file","$db":{"on_delete":"cascade"}},"next":{"type":"link","to":"scan","nullable":true,"$db":{"on_delete":"cascade"}}},`
	for name, c := range map[string]struct {
		file string
		ok   bool
	}{
		"many, kept":                 {file(goes, "", link("file", keep)), false},
		"many, kept, far":            {file(goes, scan, link("scan", keep)), false},
		"own, one":                   {file(goes, "", own+link("file", "")), false},
		"own, one, kept":             {file(goes, "", own+link("file", `,"$db":{"on_delete":"restrict"}`)), false},
		"own, one, far":              {file(goes, scan, own+link("scan", "")), false},
		"own, one that goes too":     {file(goes, "", own+link("file", `,"$db":{"on_delete":"cascade"}`)), true},
		"own, one that is emptied":   {file(goes, "", own+link("file", `,"nullable":true,"$db":{"on_delete":"set_null"}`)), true},
		"own, many that go":          {file(goes, "", own+link("file", `,"many":true`)), true},
		"one, and anybody may clear": {file(goes, "", link("file", "")), true},
		"the name is emptied":        {file(stays, "", own+link("file", keep)), true},
		"far, but the row stays":     {file(stays, scan, own+link("scan", keep)), true},
	} {
		err := CheckDB(obj(t, c.file), catalog.Default())
		if c.ok != (err == nil) || err != nil && !strings.Contains(err.Error(), `d:x.r: $db "on_delete": `) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

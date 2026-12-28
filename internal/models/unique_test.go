package models

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

const onInvoice = `"target":{"level":"model","domain":"sales","model":"invoice"},"key":"unique"`

func TestParseSetDB(t *testing.T) {
	for _, s := range []string{
		`{"kind":"set_db",` + onInvoice + `,"to":["code"]}`,
		`{"kind":"set_db",` + onInvoice + `,"from":["code"],"to":["code",["year","number"]]}`,
		`{"kind":"set_db",` + onInvoice + `,"from":["code"]}`,
	} {
		if st := step(t, s); st.Target.Project || st.Target.Field != "" || st.Target.Model != "invoice" {
			t.Errorf("target = %+v", st.Target)
		}
	}
	for name, s := range map[string]string{
		"text at a model":       `{"kind":"set_db",` + onInvoice + `,"to":"code"}`,
		"a number in the list":  `{"kind":"set_db",` + onInvoice + `,"to":["code",1]}`,
		"an empty name":         `{"kind":"set_db",` + onInvoice + `,"to":[""]}`,
		"a list of one":         `{"kind":"set_db",` + onInvoice + `,"to":[["code"]]}`,
		"an empty list":         `{"kind":"set_db",` + onInvoice + `,"to":[]}`,
		"a list at the project": `{"kind":"set_db","target":{"level":"project"},"key":"tables","to":["schema"]}`,
		"a list at a field":     `{"kind":"set_db","target":{"level":"field","domain":"d","model":"m","field":"f"},"key":"store","to":["array"]}`,
		"no model":              `{"kind":"set_db","target":{"level":"model","domain":"sales"},"key":"unique","to":["code"]}`,
	} {
		_, err := ParseStep(obj(t, s))
		var e *errs.Error
		if !errors.As(err, &e) || e.Code != errs.InvalidBundle {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// text is the file as written, so also the order of its keys.
func text(t *testing.T, o *jsonx.Object) string {
	t.Helper()
	b, err := jsonx.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSetDBModel(t *testing.T) {
	const bare = `{"sales":{"invoice":{"$kind":"embedded","code":"string"}}}`
	const one = `{"sales":{"invoice":{"$kind":"embedded","$db":{"unique":["code"]},"code":"string"}}}`
	const two = `{"sales":{"invoice":{"$kind":"embedded","$db":{"unique":["code",["a","b"]]},"code":"string"}}}`
	for _, c := range []struct{ from, to, change, back string }{
		{bare, one, `"to":["code"]`, `"from":["code"]`},
		{one, two, `"from":["code"],"to":["code",["a","b"]]`, `"from":["code",["a","b"]],"to":["code"]`},
		{two, bare, `"from":["code",["a","b"]]`, `"to":["code",["a","b"]]`},
	} {
		for _, s := range []struct{ from, to, change string }{{c.from, c.to, c.change}, {c.to, c.from, c.back}} {
			start := obj(t, s.from)
			got, err := ApplyStep(start, step(t, `{"kind":"set_db",`+onInvoice+`,`+s.change+`}`))
			if err != nil {
				t.Fatalf("%s: %v", s.change, err)
			}
			if text(t, got) != s.to {
				t.Errorf("%s: got %s, want %s", s.change, text(t, got), s.to)
			}
			if text(t, start) != s.from {
				t.Errorf("%s changed the file it started from", s.change)
			}
		}
	}
	for part, s := range map[string]string{
		"not what the step expects": `{"kind":"set_db",` + onInvoice + `,"from":["other"],"to":["code"]}`,
		"Unknown setting":           `{"kind":"set_db","target":{"level":"model","domain":"sales","model":"invoice"},"key":"access","to":["code"]}`,
		"No model":                  `{"kind":"set_db","target":{"level":"model","domain":"sales","model":"nope"},"key":"unique","to":["code"]}`,
	} {
		_, err := ApplyStep(obj(t, one), step(t, s))
		wantInvalid(t, err, part)
	}
}

func TestRenameFieldInUnique(t *testing.T) {
	const before = `{"sales":{"invoice":{"$db":{"unique":["code",["year","code"]]},"code":"string","year":"int32"}}}`
	const after = `{"sales":{"invoice":{"$db":{"unique":["number",["year","number"]]},"number":"string","year":"int32"}}}`
	set := step(t, `{"kind":"set_db",`+onInvoice+`,"to":["code",["year","code"]]}`)
	start, err := ApplyStep(obj(t, `{"sales":{"invoice":{"code":"string","year":"int32"}}}`), set)
	if err != nil {
		t.Fatal(err)
	}
	const rename = `{"kind":"rename_field","domain":"sales","model":"invoice","rewrites":[],"from":%q,"to":%q%s}`
	got, err := ApplyStep(start, step(t, fmt.Sprintf(rename, "code", "number", "")))
	if err != nil {
		t.Fatal(err)
	}
	if text(t, got) != after {
		t.Errorf("got %s", text(t, got))
	}
	back, err := ApplyStep(got, step(t, fmt.Sprintf(rename, "number", "code", `,"reversed":true`)))
	if err != nil {
		t.Fatal(err)
	}
	if text(t, back) != before || text(t, start) != before || text(t, got) != after {
		t.Errorf("back = %s, start = %s, got = %s", text(t, back), text(t, start), text(t, got))
	}
	if s := mustMarshal(set.To); s != `["code",["year","code"]]` {
		t.Errorf("the step changed: %s", s)
	}
	// In one run, where no copy is made between the steps.
	if _, _, err := ApplyRun(obj(t, `{"sales":{"invoice":{"code":"string","year":"int32"}}}`), []Step{set, step(t, fmt.Sprintf(rename, "code", "number", ""))}); err != nil {
		t.Fatal(err)
	}
	if s := mustMarshal(set.To); s != `["code",["year","code"]]` {
		t.Errorf("a run changed the step: %s", s)
	}
}

func TestRemoveFieldInUnique(t *testing.T) {
	f := obj(t, `{"sales":{"invoice":{"$db":{"unique":["code",["year","number"]]},"code":"string","year":"int32","number":"int32","note":"string"}}}`)
	const remove = `{"kind":"remove_field","domain":"sales","model":"invoice","name":%q,"definition":%q,"index":0}`
	for name, typ := range map[string]string{"code": "string", "number": "int32"} {
		_, err := ApplyStep(f, step(t, fmt.Sprintf(remove, name, typ)))
		wantInvalid(t, err, `"sales:invoice.`+name+`" is unique; change that first`)
	}
	if _, err := ApplyStep(f, step(t, fmt.Sprintf(remove, "note", "string"))); err != nil {
		t.Error(err)
	}
}

func TestCheckUnique(t *testing.T) {
	const fields = `
		"code":"string","year":"int32","number":"int32","state":{"type":"enum","values":["a","b"]},
		"mail":{"type":"email","nullable":true},"buyer":{"type":"link","to":"user"},"copy":"user.name","copied_link":"user.boss",
		"tags":{"type":"array","items":"string"},"native":{"type":"array","items":"string","$db":{"store":"array"}},"home":"address","raw":"any","shape":"object","plain_list":"array",
		"friends":{"type":"link","to":"user","many":true},"twin":{"type":"link","to":"user","one":true},
		"copy_twin":"user.twin","copy_raw":"user.raw"`
	const rest = `"user":{"name":"string","raw":"any","boss":{"type":"link","to":"user"},"twin":{"type":"link","to":"user","one":true}},"address":{"$kind":"embedded","street":"string"}`
	check := func(model string) error {
		return CheckDB(obj(t, `{"sales":{"invoice":{`+model+`},`+rest+`}}`), catalog.Default())
	}
	unique := func(list string) string { return `"$db":{"unique":` + list + `},` + fields }
	for _, list := range []string{
		`["code"]`, `["state"]`, `["mail"]`, `["buyer"]`, `["copy"]`, `["copied_link"]`,
		`["code",["year","number"],["number","code"],["buyer","state"]]`,
	} {
		if err := check(unique(list)); err != nil {
			t.Errorf("%s: %v", list, err)
		}
	}
	many := make([]string, 33)
	for i := range many {
		many[i] = fmt.Sprintf(`"f%d"`, i)
	}
	for name, model := range map[string]string{
		"no such field":        unique(`["nope"]`),
		"id":                   unique(`["id"]`),
		"a $ key":              unique(`["$db"]`),
		"twice in an entry":    unique(`[["code","code"]]`),
		"the same entry":       unique(`["code","code"]`),
		"in another order":     unique(`[["year","number"],["number","year"]]`),
		"a list of one":        unique(`[["code"]]`),
		"an empty entry":       unique(`[[]]`),
		"an empty list":        unique(`[]`),
		"text":                 unique(`"code"`),
		"a number":             unique(`[1]`),
		"33 fields":            unique(`[[` + strings.Join(many, ",") + `]]`),
		"a list":               unique(`["tags"]`),
		"a native list":        unique(`["native"]`),
		"an embedded value":    unique(`["home"]`),
		"any":                  unique(`["raw"]`),
		"object":               unique(`["shape"]`),
		"array":                unique(`["plain_list"]`),
		"a many link":          unique(`["friends"]`),
		"a one link":           unique(`["twin"]`),
		"a one link, with":     unique(`[["twin","code"]]`),
		"a copy of a one":      unique(`["copy_twin"]`),
		"a copy of jsonb":      unique(`["copy_raw"]`),
		"an embedded model":    `"$kind":"embedded","$db":{"unique":["code"]},"code":"string"`,
		"a virtual model":      `"$kind":"virtual","$db":{"unique":["code"]},"code":"string"`,
		"another setting":      `"$db":{"access":"shared"},"code":"string"`,
		"$db is not an object": `"$db":["code"],"code":"string"`,
	} {
		err := check(model)
		var e *errs.Error
		if !errors.As(err, &e) || e.Code != errs.UnsupportedSetting || !strings.Contains(e.Message, "sales:invoice") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

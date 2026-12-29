package models_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/contract"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/models"
)

func objectOf(t *testing.T, raw string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return v.(*jsonx.Object)
}

func TestCheckScalars(t *testing.T) {
	for name, c := range map[string][2]string{
		"a misspelled setting":        {`"x":{"type":"string","nulable":true}`, "a:m.x: nulable: "},
		"length":                      {`"x":{"type":"string","length":4}`, "a:m.x: length: "},
		"a size on a number":          {`"x":{"type":"int32","max":4}`, "a:m.x: max: "},
		"two lower limits":            {`"x":{"type":"int32","gt":1,"gte":1}`, "a:m.x: gt"},
		"nothing between":             {`"x":{"type":"int32","gt":5,"lt":6}`, "a:m.x: lt: "},
		"finer than its scale":        {`"x":{"type":"decimal","precision":5,"scale":2,"gt":"0.001"}`, "a:m.x: gt: "},
		"not of the type":             {`"x":{"type":"int32","gt":1.5}`, "a:m.x: gt: "},
		"a copy that leaves nothing":  {`"y":{"type":"int32","gte":5},"x":{"type":"m.y","lt":5}`, "a:m.x: lt: "},
		"a setting on a model inside": {`"x":{"type":"v","max":5}`, "a:m.x: max: "},
		"a setting on a link":         {`"x":{"type":"link","to":"m","max":5}`, "a:m.x: max: "},
	} {
		err := models.CheckScalars(objectOf(t, `{"a":{"v":{"$kind":"embedded"},"m":{`+c[0]+`}}}`))
		var e *errs.Error
		if !errors.As(err, &e) || e.Code != errs.InvalidBundle || !strings.Contains(e.Error(), c[1]) {
			t.Errorf("%s: %v; want invalid_bundle with %q", name, err, c[1])
		}
	}
	if err := models.CheckScalars(objectOf(t, `{"$db":{"x":1},"a":{"m":{"$db":{"y":[]},"x":{"type":"string","min":1,"$db":{"z":{}}}}}}`)); err != nil {
		t.Errorf("any $db: %v", err)
	}
	many := make([]string, 13)
	for i := range many {
		many[i] = fmt.Sprintf(`"f%02d":"nope"`, i)
	}
	if err := models.CheckScalars(objectOf(t, `{"a":{"m":{`+strings.Join(many, ",")+`}}}`)); err == nil || !strings.HasSuffix(err.Error(), "; and 3 more") || strings.Contains(err.Error(), "f10") {
		t.Errorf("thirteen problems: %v", err)
	}
}

func TestCheckScalarsTakesTheSamples(t *testing.T) {
	names, _ := fs.Glob(contract.Examples, "examples/*.json")
	n := 0
	for _, name := range names {
		raw, _ := fs.ReadFile(contract.Examples, name)
		var b struct {
			Revisions []struct{ Snapshot json.RawMessage }
		}
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatal(err)
		}
		for i, r := range b.Revisions {
			n++
			if err := models.CheckScalars(objectOf(t, string(r.Snapshot))); err != nil {
				t.Errorf("%s, %d: %v", name, i, err)
			}
		}
	}
	apps, _ := filepath.Glob("../bundletest/apps/*.models.json")
	for _, name := range apps {
		n++
		raw, _ := os.ReadFile(name)
		if err := models.CheckScalars(objectOf(t, string(raw))); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n < 10 {
		t.Errorf("only %d files", n)
	}
}

func TestSettingsOf(t *testing.T) {
	f := objectOf(t, `{"a":{"m":{
		"text":{"type":"string","min":2,"max":10}, "short":{"type":"m.text","max":5}, "shorter":{"type":"m.short","nullable":true,"max":4}, "same":"m.shorter",
		"price":{"type":"decimal","precision":12,"scale":2,"gte":"0.10"}, "small":{"type":"m.price","precision":6,"gt":0},
		"whole":{"type":"int32","lt":1e2}, "minus":{"type":"decimal","lt":-5},
		"list":{"type":"array","items":{"type":"string","max":3},"min":1}, "bare":{"type":"array","items":{"type":"string","max":3}}, "longer":{"type":"m.list","max":9},
		"keys":{"type":"object","max":7},
		"plain":"string", "unfit":{"type":"m.text","gt":3}, "half":{"type":"decimal","precision":5,"gt":"x"}, "worse":{"type":"decimal","precision":"big"}
	}}}`)
	for name, want := range map[string]string{
		"text": `{"max_length":10,"min_length":2}`, "short": `{"max_length":5,"min_length":2}`, "shorter": `{"max_length":4,"min_length":2}`, "same": `{"max_length":4,"min_length":2}`,
		"small": `{"gt":"0","precision":6,"scale":2}`, "whole": `{"lt":100}`, "minus": `{"lt":"-5"}`,
		"list": `{"min_items":1}`, "bare": `{}`, "longer": `{"max_items":9,"min_items":1}`, "keys": `{"max_keys":7}`,
		"plain": `{}`, "unfit": `{}`, "half": `{"precision":5}`, "worse": `{}`,
	} {
		dom, _ := f.Get("a")
		m, _ := dom.(*jsonx.Object).Get("m")
		def, _ := m.(*jsonx.Object).Get(name)
		got := models.SettingsOf(models.Resolve(f, "a", def, catalog.Default()))
		if got == nil {
			got = map[string]any{}
		}
		text, _ := json.Marshal(got)
		if string(text) != want {
			t.Errorf("%s: %s, want %s", name, text, want)
		}
	}
	if text, _ := jsonx.Marshal(f); !strings.Contains(string(text), `"short":{"type":"m.text","max":5}`) {
		t.Error("the models changed")
	}
}

// A copy of an enum with values of its own is an enum of its own.
func TestResolveOwnValues(t *testing.T) {
	f := objectOf(t, `{"a":{"m":{"e":{"type":"enum","values":["a","b"]},"c":{"type":"m.e","values":["b","c"]},"d":"m.e"}}}`)
	def := func(name string) any {
		dom, _ := f.Get("a")
		m, _ := dom.(*jsonx.Object).Get("m")
		v, _ := m.(*jsonx.Object).Get(name)
		return v
	}
	r := models.Resolve(f, "a", def("c"), catalog.Default())
	if text, _ := jsonx.Marshal(r.Def); r.Source != "" || string(text) != `{"type":"enum","values":["b","c"]}` {
		t.Errorf("own values: source %q, %s", r.Source, text)
	}
	if r := models.Resolve(f, "a", def("d"), catalog.Default()); r.Source != "a:m.e" {
		t.Errorf("a plain copy: source %q", r.Source)
	}
}

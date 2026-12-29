package models

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
)

func refusedSetting(t *testing.T, name string, err error, say string) {
	t.Helper()
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != errs.UnsupportedSetting || !strings.Contains(e.Message, say) {
		t.Errorf("%s: got %v, want unsupported_setting with %q", name, err, say)
	}
}

func TestDefaultFits(t *testing.T) {
	field := func(def, value string) string {
		return `{"d":{"m":{"a":{` + def + `,"$db":{"default":` + value + `}},"b":"string"},"o":{"n":"string"}}}`
	}
	const status = `"type":"enum","values":["open","done"]`
	for _, c := range []struct{ def, value, say string }{
		{status, `"open"`, ""}, {status, `"gone"`, "gone"}, {status, `1`, "values"},
		{`"type":"boolean"`, `false`, ""}, {`"type":"boolean"`, `"false"`, "true or false"},
		{`"type":"int32"`, `3`, ""}, {`"type":"int32"`, `"3"`, ""}, {`"type":"int32"`, `"x"`, "number"}, {`"type":"int32"`, `""`, "number"},
		{`"type":"int32"`, `"[1]"`, "number"}, {`"type":"int32"`, `true`, "number"},
		{`"type":"int64"`, `"9007199254740993"`, ""}, {`"type":"decimal"`, `"0.50"`, ""}, {`"type":"float64"`, `1.5`, ""},
		{`"type":"string"`, `""`, ""}, {`"type":"string"`, `3`, "text"},
		{`"type":"date_time"`, `"now"`, ""}, {`"type":"date"`, `"now"`, ""}, {`"type":"string"`, `"now"`, ""},
		// Postgres would take these words, and keep the time of the deployment.
		{`"type":"date_time_local"`, `"now"`, "2026-"}, {`"type":"date"`, `"today"`, "2026-"}, {`"type":"time_local"`, `"now"`, "09:00"}, {`"type":"date_time"`, `" now"`, "2026-"},
		{`"type":"date_time_local"`, `"2026-01-02T03:04:05"`, ""}, {`"type":"date"`, `"2026-01-02"`, ""}, {`"type":"time_local"`, `"09:00:00"`, ""}, {`"type":"date_time"`, `"2026-01-02T03:04:05.5+02:00"`, ""},
		// Without its zone a moment depends on the server's; a local one has none.
		{`"type":"date_time"`, `"2026-01-02T03:04:05Z"`, ""}, {`"type":"date_time"`, `"2026-01-02T03:04:05"`, "00Z"}, {`"type":"date_time"`, `"2026-01-02"`, "00Z"},
		{`"type":"time"`, `"09:00:00Z"`, ""}, {`"type":"time"`, `"09:00:00"`, "00Z"},
		{`"type":"date_time_local"`, `"2026-01-02T03:04:05Z"`, "without"}, {`"type":"date_time_local"`, `"2026-01-02T03:04:05+05:00"`, "without"},
		{`"type":"time_local"`, `"09:00:00Z"`, "without"}, {`"type":"date"`, `"2026-01-02T03:04:05Z"`, "2026-"},
		{`"type":"string"`, `null`, "text"}, {`"type":"string"`, `["a"]`, "text"}, {`"type":"string"`, `{"a":1}`, "text"},
		{`"type":"m.b"`, `"x"`, ""}, // a copy
		{`"type":"any"`, `"x"`, "any"}, {`"type":"object"`, `"x"`, "object"}, {`"type":"binary"`, `"aa"`, "binary"},
		{`"items":"string","type":"array"`, `"x"`, "list"}, {`"type":"link","to":"o"`, `"x"`, "link"},
	} {
		f := obj(t, field(c.def, c.value))
		err := CheckDB(f, catalog.Default())
		v, ok := DefaultOf(f, "d", "m", "a", catalog.Default())
		if c.say == "" {
			if err != nil || !ok {
				t.Errorf("%s = %s: %v, fits %t", c.def, c.value, err, ok)
			} else if b, _ := json.Marshal(v); string(b) != c.value {
				t.Errorf("%s = %s: read as %s", c.def, c.value, b)
			}
			continue
		}
		refusedSetting(t, c.def+" = "+c.value, err, c.say)
		if ok {
			t.Errorf("%s = %s: refused, but read as %v", c.def, c.value, v)
		}
	}
	if _, ok := DefaultOf(obj(t, `{"d":{"m":{"a":"string"}}}`), "d", "m", "a", catalog.Default()); ok {
		t.Error("a default out of nowhere")
	}
}

func TestDefaultPlaces(t *testing.T) {
	const a = `"a":{"type":"string","$db":{"default":"x"}}`
	for name, f := range map[string]string{
		"with access":     accessFile(`,"x":{` + a + `}`),
		"shared":          accessFile(`,"x":{"$db":{"access":"shared"},` + a + `}`),
		"unique together": `{"d":{"m":{"$db":{"unique":[["a","b"]]},` + a + `,"b":"string"}}}`,
		"unique now":      `{"d":{"m":{"$db":{"unique":["a"]},"a":{"type":"date_time","$db":{"default":"now"}}}}}`,
	} {
		if err := CheckDB(obj(t, f), catalog.Default()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, c := range map[string][2]string{
		"unique alone":      {`{"d":{"m":{"$db":{"unique":["a"]},` + a + `}}}`, "d:m.a: "},
		"a text now":        {`{"d":{"m":{"$db":{"unique":["a"]},"a":{"type":"string","$db":{"default":"now"}}}}}`, "unique"},
		"embedded":          {`{"d":{"e":{"$kind":"embedded",` + a + `}}}`, "table"},
		"virtual":           {`{"d":{"v":{"$kind":"virtual",` + a + `}}}`, "table"},
		"an embedded value": {`{"d":{"e":{"$kind":"embedded","n":"string"},"m":{"a":{"type":"e","$db":{"default":"x"}}}}}`, "embedded"},
		"a person":          {accessFile(`,"x":{"a":{"type":"string","nullable":true,"$db":{"person":"member","default":"x"}}}`), "person"},
		"the project":       {`{"$db":{"default":"x"},"d":{"m":{"a":"string"}}}`, "default"},
		"a model":           {`{"d":{"m":{"$db":{"default":"x"},"a":"string"}}}`, "default"},
	} {
		refusedSetting(t, name, CheckDB(obj(t, c[0]), catalog.Default()), c[1])
	}
}

func TestSetWithDefault(t *testing.T) {
	for _, set := range []string{SetOnce, SetLater, SetNever} {
		f := obj(t, accessFile(`,"x":{"a":{"type":"string","$db":{"set":"`+set+`","default":"x"}}}`))
		if err := CheckDB(f, catalog.Default()); err != nil {
			t.Errorf("%s: %v", set, err)
		}
		if got := SetOf(f, "d", "x", "a", catalog.Default()); got != set {
			t.Errorf("%s is %q", set, got)
		}
	}
	refusedSetting(t, "without", CheckDB(obj(t, accessFile(`,"x":{"a":{"type":"string","$db":{"set":"later"}}}`)), catalog.Default()), `"default"`)
}

func TestSetDBDefault(t *testing.T) {
	const target = `{"kind":"set_db","target":{"level":"field","domain":"d","model":"m","field":"a"},"key":"default",`
	for _, v := range []string{`false`, `3`, `"x"`} {
		const from = `{"d":{"m":{"a":"string"}}}`
		next, err := ApplyStep(obj(t, from), step(t, target+`"to":`+v+`}`))
		if err != nil {
			t.Fatalf("%s: %v", v, err)
		}
		if got, want := text(t, next), `{"d":{"m":{"a":{"type":"string","$db":{"default":`+v+`}}}}}`; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
		back, err := ApplyStep(next, step(t, target+`"from":`+v+`}`))
		if err != nil || text(t, back) != from {
			t.Errorf("back from %s: %v", v, err)
		}
	}
	for _, bad := range []string{
		target + `"to":null}`, target + `"to":["a"]}`,
		strings.Replace(target, `"default"`, `"set"`, 1) + `"to":3}`,
	} {
		if _, err := ParseStep(obj(t, bad)); err == nil {
			t.Errorf("taken: %s", bad)
		}
	}
}

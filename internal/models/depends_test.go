package models

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/catalog"
)

const dependsFile = `{"d":{"m":{"s":{"type":"enum","values":["ok","problem"],"nullable":true},"on":{"type":"date","nullable":true},` +
	`"f":{"type":"text","nullable":true,"$db":{"required_when":{"s":["problem"]},"only_when":{"s":["ok","problem"],"on":"given"}}}}}}`

func TestDependencies(t *testing.T) {
	want := []Dependency{{Field: "f", Required: []Given{{"s", []string{"problem"}}}, Only: []Given{{"s", []string{"ok", "problem"}}, {"on", nil}}}}
	if got := DependenciesOf(obj(t, dependsFile), "d", "m", catalog.Default()); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
	// Between two steps a setting may not fit: it counts as none, and the other stays.
	half := strings.Replace(dependsFile, `{"s":["problem"]}`, `{"s":["gone"]}`, 1)
	if got := DependenciesOf(obj(t, half), "d", "m", catalog.Default()); len(got) != 1 || got[0].Required != nil || len(got[0].Only) != 2 {
		t.Errorf("one that doesn't fit: %+v", got)
	}
}

func TestDependenciesFollow(t *testing.T) {
	rename := `{"kind":"rename_field","domain":"d","model":"m","from":"s","to":"state","rewrites":[]}`
	there, err := ApplyStep(obj(t, dependsFile), step(t, rename))
	if err != nil {
		t.Fatal(err)
	}
	if got := text(t, there); got != strings.ReplaceAll(dependsFile, `"s":`, `"state":`) {
		t.Errorf("renamed: %s", got)
	}
	back, err := ApplyStep(there, step(t, `{"kind":"rename_field","domain":"d","model":"m","from":"state","to":"s","reversed":true,"rewrites":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := text(t, back); got != dependsFile {
		t.Errorf("and back: %s", got)
	}
	for name, def := range map[string]string{"s": `{"type":"enum","values":["ok","problem"],"nullable":true}`, "on": `{"type":"date","nullable":true}`} {
		_, err := ApplyStep(obj(t, dependsFile), step(t, `{"kind":"remove_field","domain":"d","model":"m","name":"`+name+`","definition":`+def+`,"index":0}`))
		if err == nil || !strings.Contains(err.Error(), `"d:m.f" uses it in "`) || !strings.Contains(err.Error(), "change that first") {
			t.Errorf("removing %s: %v", name, err)
		}
	}
	gone := strings.Replace(dependsFile, `"values":["ok","problem"]`, `"values":["ok"]`, 1)
	if err := CheckDB(obj(t, gone), catalog.Default()); err == nil || !strings.Contains(err.Error(), `d:m.f: $db "required_when": "problem" is not a value of "s"`) {
		t.Errorf("a value that goes: %v", err)
	}
}

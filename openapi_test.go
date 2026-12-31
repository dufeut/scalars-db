package scalarsdb_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/bundletest"
)

type document struct {
	Info struct {
		Title, Version string
	}
	Components struct {
		Schemas map[string]any
	}
}

func openAPI(t *testing.T, raw []byte, o scalarsdb.OpenAPIOptions) document {
	t.Helper()
	out, err := scalarsdb.OpenAPI(raw, o)
	if err != nil {
		t.Fatal(err)
	}
	var d document
	if err := json.Unmarshal(out, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func readSample(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("contract", "examples", name+".migrations.json"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestOpenAPIVersions(t *testing.T) {
	raw := readSample(t, "shop-v0-v4") // version 2 renames user to account
	at := func(v int) scalarsdb.OpenAPIOptions { return scalarsdb.OpenAPIOptions{To: &v} }
	last := openAPI(t, raw, scalarsdb.OpenAPIOptions{})
	if last.Info.Version != "4" || last.Info.Title == "" || len(last.Components.Schemas) == 0 {
		t.Errorf("without a version: %+v", last.Info)
	}
	one, two := openAPI(t, raw, at(1)), openAPI(t, raw, at(2))
	has := func(d document, part string) bool {
		for name := range d.Components.Schemas {
			if strings.HasSuffix(name, part) {
				return true
			}
		}
		return false
	}
	if one.Info.Version != "1" || !has(one, "User") || has(one, "Account") || has(two, "User") || !has(two, "Account") {
		t.Errorf("versions 1 and 2: %v, %v", one, two)
	}
	if none := openAPI(t, raw, at(0)); none.Info.Version != "0" || none.Components.Schemas == nil || len(none.Components.Schemas) != 0 {
		t.Errorf("before the first: %+v", none)
	}
	for _, v := range []int{-1, 5} {
		if _, err := scalarsdb.OpenAPI(raw, at(v)); err == nil || !strings.Contains(err.Error(), "0 to 4") {
			t.Errorf("version %d: %v", v, err)
		}
	}
	// One that starts later has the models it starts from, but none before.
	later := readSample(t, "shop-v2-v4")
	if d := openAPI(t, later, at(2)); !has(d, "Account") {
		t.Errorf("the start of a bundle from version 2: %v", d)
	}
	if _, err := scalarsdb.OpenAPI(later, at(1)); err == nil || !strings.Contains(err.Error(), "2 to 4") {
		t.Errorf("before its start: %v", err)
	}
}

func TestOpenAPIEverySample(t *testing.T) {
	files, _ := filepath.Glob("contract/examples/*.migrations.json")
	if len(files) == 0 {
		t.Fatal("no samples")
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, form := range []scalarsdb.OpenAPIFor{scalarsdb.ForModels, scalarsdb.ForTables} {
			if d := openAPI(t, raw, scalarsdb.OpenAPIOptions{For: form}); len(d.Components.Schemas) == 0 {
				t.Errorf("%s for %s has no shapes", f, form)
			}
		}
	}
	openAPI(t, bundletest.Desk(), scalarsdb.OpenAPIOptions{For: scalarsdb.ForTables})
}

func TestOpenAPIRefusals(t *testing.T) {
	if _, err := scalarsdb.OpenAPI(readSample(t, "shop-v0-v4"), scalarsdb.OpenAPIOptions{For: "hasura"}); err == nil || !strings.Contains(err.Error(), "hasura") {
		t.Errorf("an unknown form: %v", err)
	}
	var e *scalarsdb.Error
	if _, err := scalarsdb.OpenAPI([]byte(`{}`), scalarsdb.OpenAPIOptions{}); !errors.As(err, &e) || e.Code != scalarsdb.InvalidBundle {
		t.Errorf("no bundle: %v", err)
	}
}

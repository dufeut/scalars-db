package shapes

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/models"
)

func file(t *testing.T, text string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Decode([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	f := v.(*jsonx.Object)
	if err := models.CheckScalars(f); err != nil {
		t.Fatal(err)
	}
	if err := models.CheckDB(f, catalog.Default()); err != nil {
		t.Fatal(err)
	}
	return f
}

func list(t *testing.T, text string, form Form) []*Shape {
	t.Helper()
	all, err := Build(file(t, text), form, catalog.Default())
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func build(t *testing.T, text string, form Form) map[string]*Shape {
	t.Helper()
	out := map[string]*Shape{}
	for _, s := range list(t, text, form) {
		out[s.Name] = s
	}
	return out
}

// names are the fields of s, with "?" after one that isn't required.
func names(s *Shape) string {
	if s == nil {
		return "no shape"
	}
	return those(s, func(Field) bool { return true }, true)
}

func those(s *Shape, which func(Field) bool, mark bool) string {
	var out []string
	for _, f := range s.Fields {
		if !which(f) {
			continue
		}
		n := f.Name
		if mark && !f.Required {
			n += "?"
		}
		out = append(out, n)
	}
	return strings.Join(out, " ")
}

func field(t *testing.T, s *Shape, name string) Field {
	t.Helper()
	if s == nil {
		t.Fatalf("no shape for the field %s", name)
	}
	for _, f := range s.Fields {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("%s has no field %s", s.Name, name)
	return Field{}
}

func want(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n got  %s\n want %s", what, got, want)
	}
}

func shapeNames(all []*Shape) string {
	var out []string
	for _, s := range all {
		out = append(out, s.Name)
	}
	return strings.Join(out, " ")
}

const shop = `{"$db":{"access":"workspace","id_default":"uuidv7"},"shop":{
 "order":{"title":"string","note":{"type":"text","nullable":true},
  "status":{"type":"enum","values":["open","paid"],"$db":{"default":"open","set":"later","moves":{"open":["paid"]}}},
  "code":{"type":"string","$db":{"set":"once"}},
  "created_at":{"type":"date_time","$db":{"default":"now","set":"never"}}}}}`

func TestShapesOfATable(t *testing.T) {
	want(t, "order", shapeNames(list(t, shop, ForModels)), "ShopOrder ShopOrderCreate ShopOrderUpdate ShopOrderStatus")
	s := build(t, shop, ForModels)
	want(t, "row", names(s["ShopOrder"]), "id title note status code created_at workspace_id created_by")
	want(t, "create", names(s["ShopOrderCreate"]), "id? title note? code")
	want(t, "update", names(s["ShopOrderUpdate"]), "title? note? status?")
	want(t, "read only", those(s["ShopOrder"], func(f Field) bool { return f.ReadOnly }, false), "id created_at workspace_id created_by")
	want(t, "read only", those(s["ShopOrderCreate"], func(f Field) bool { return f.ReadOnly }, false), "")
	want(t, "nullable", those(s["ShopOrder"], func(f Field) bool { return f.Nullable }, false), "note created_by")
	st := s["ShopOrderStatus"]
	if !reflect.DeepEqual(st.Values, []string{"open", "paid"}) || st.Field != "status" || st.Role != Values {
		t.Errorf("status: %+v", st)
	}
	if got := field(t, s["ShopOrderUpdate"], "status").Moves; !reflect.DeepEqual(got, map[string][]string{"open": {"paid"}}) {
		t.Errorf("moves of status: %v", got)
	}
	if got := field(t, s["ShopOrder"], "status").Type; got.Kind != Ref || got.Ref != "ShopOrderStatus" {
		t.Errorf("type of status: %+v", got)
	}
}

func TestSharedIsReadOnly(t *testing.T) {
	want(t, "shapes", shapeNames(list(t, `{"$db":{"access":"workspace"},"ref":{"nation":{"$db":{"access":"shared"},"name":"string"}}}`, ForModels)), "RefNation")
}

const hidden = `{"$db":{"access":"workspace"},"a":{
 "seal":{"$kind":"embedded","text":"string"},
 "vault":{"$db":{"access":"private"},"kind":{"type":"enum","values":["x","y"]},"seal":"seal"}}`

func TestPrivateIsNotThere(t *testing.T) {
	want(t, "shapes", shapeNames(list(t, hidden+`}`, ForModels)), "")
}

func TestCopiedFromAfar(t *testing.T) {
	want(t, "shapes", shapeNames(list(t, hidden+`,"b":{"note":{"kind":"a:vault.kind"}}}`, ForModels)), "BNote BNoteCreate BNoteUpdate AVaultKind")
}

func TestNoEmptyUpdate(t *testing.T) {
	want(t, "shapes", shapeNames(list(t, `{"$db":{"access":"workspace"},"a":{"m":{"x":{"type":"string","$db":{"set":"once"}}}}}`, ForModels)), "AM AMCreate")
}

func TestWithoutAccess(t *testing.T) {
	s := build(t, `{"a":{"m":{"x":"string","done":"boolean","at":{"type":"date_time","nullable":true,"$db":{"since":{"done":[true]}}}}}}`, ForModels)
	want(t, "row", names(s["AM"]), "id x done at")
	want(t, "create", names(s["AMCreate"]), "id? x done")
	want(t, "update", names(s["AMUpdate"]), "x? done?")
	want(t, "read only", those(s["AM"], func(f Field) bool { return f.ReadOnly }, false), "id at")
}

func TestCopiedEnum(t *testing.T) {
	s := build(t, `{"shop":{"order":{"status":{"type":"enum","values":["open","paid"]}},
	 "log":{"was":"order.status","now":{"type":"order.status","values":["open"]}}}}`, ForModels)
	if got := field(t, s["ShopLog"], "was").Type.Ref; got != "ShopOrderStatus" {
		t.Errorf("a copy refers to %q", got)
	}
	if got := field(t, s["ShopLog"], "now").Type.Ref; got != "ShopLogNow" || !reflect.DeepEqual(s[got].Values, []string{"open"}) {
		t.Errorf("a copy with values of its own refers to %q", got)
	}
}

func TestEmbeddedAndVirtual(t *testing.T) {
	const text = `{"shop":{"address":{"$kind":"embedded","street":"string","unit":{"type":"string","nullable":true}},
	 "line":{"$kind":"embedded","qty":"int32"},"unused":{"$kind":"embedded","x":"string"},
	 "order":{"ship_to":"address","lines":{"type":"array","items":"line"},"sizes":{"type":"array","items":{"type":"enum","values":["s","m"]}}},
	 "search":{"$kind":"virtual","text":"string","near":{"type":"address","nullable":true}}}}`
	want(t, "shapes", shapeNames(list(t, text, ForModels)), "ShopAddress ShopLine ShopOrder ShopOrderCreate ShopOrderUpdate ShopSearch")
	s := build(t, text, ForModels)
	want(t, "address", names(s["ShopAddress"]), "street unit?")
	want(t, "search", names(s["ShopSearch"]), "text near?")
	if got := field(t, s["ShopOrder"], "ship_to").Type; got.Kind != Ref || got.Ref != "ShopAddress" {
		t.Errorf("ship_to: %+v", got)
	}
	if got := field(t, s["ShopOrder"], "lines").Type; got.Kind != List || got.Items.Ref != "ShopLine" {
		t.Errorf("lines: %+v", got)
	}
	if got := field(t, s["ShopOrder"], "sizes").Type; got.Items.Kind != Scalar || got.Items.Scalar != "enum" || got.Items.Settings["values"] == nil {
		t.Errorf("sizes: %+v", got.Items)
	}
}

func TestEmbeddedInACircle(t *testing.T) {
	v, err := jsonx.Decode([]byte(`{"s":{"a":{"$kind":"embedded","bs":{"type":"array","items":"b"}},"b":{"$kind":"embedded","as":{"type":"array","items":"a","nullable":true}},"m":{"a":"a"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if models.CheckScalars(v.(*jsonx.Object)) == nil {
		t.Error("scalars takes a circle of embedded models now: Build must end on one")
	}
}

func TestDefaults(t *testing.T) {
	s := build(t, `{"a":{"m":{"x":{"type":"string","$db":{"default":"hi"}},"at":{"type":"date_time","$db":{"default":"now"}}}}}`, ForModels)
	want(t, "create", names(s["AMCreate"]), "id? x? at?")
	if f := field(t, s["AMCreate"], "x"); f.Default != any("hi") || f.Now {
		t.Errorf("x: %+v", f)
	}
	if f := field(t, s["AMCreate"], "at"); f.Default != nil || !f.Now {
		t.Errorf("at: %+v", f)
	}
	if f := field(t, s["AMUpdate"], "x"); f.Default != nil {
		t.Errorf("a change has no default: %+v", f)
	}
}

func TestSameName(t *testing.T) {
	for _, c := range []struct{ text, one, other string }{
		{`{"$db":{"tables":"schema"},"a_b":{"c":{"x":"string"}},"a":{"b_c":{"x":"string"}}}`, "a_b:c", "a:b_c"},
		{`{"a":{"order":{"x":"string"},"order_create":{"x":"string"}}}`, "a:order", "a:order_create"},
	} {
		_, err := Build(file(t, c.text), ForModels, catalog.Default())
		var e *errs.Error
		if !errors.As(err, &e) || e.Code != errs.SameName || !strings.Contains(e.Message, c.one) || !strings.Contains(e.Message, c.other) {
			t.Errorf("%s: %v", c.text, err)
		}
	}
}

func TestEntriesThatCanBeNull(t *testing.T) {
	s := build(t, `{"a":{"m":{"x":{"type":"array","items":{"type":"string","nullable":true}},"y":{"type":"array","items":"string"}}},
	 "b":{"n":{"copy":"a:m.x"}}}`, ForModels)
	for _, c := range []struct {
		shape, field string
		null         bool
	}{{"AM", "x", true}, {"AM", "y", false}, {"BN", "copy", true}} {
		if got := field(t, s[c.shape], c.field).Type.Items.Nullable; got != c.null {
			t.Errorf("entries of %s.%s: nullable %v", c.shape, c.field, got)
		}
	}
}

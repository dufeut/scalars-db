package jsonx

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func mustDecode(t *testing.T, s string) any {
	t.Helper()
	v, err := Decode([]byte(s))
	if err != nil {
		t.Fatalf("decode %s: %v", s, err)
	}
	return v
}

func TestDecodeKeepsOrder(t *testing.T) {
	in := `{"b":1,"a":2}`
	v := mustDecode(t, in)
	o := v.(*Object)
	if got := o.Keys(); !reflect.DeepEqual(got, []string{"b", "a"}) {
		t.Fatalf("keys = %v", got)
	}
	out, err := Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != in {
		t.Fatalf("marshal = %s", out)
	}
}

func TestDecodeRejectsBadInput(t *testing.T) {
	for _, s := range []string{`{"a":1,"a":2}`, `{"a":1} {}`, `[1,2] x`, `{"a":`, ``} {
		if _, err := Decode([]byte(s)); err == nil {
			t.Errorf("expected error for %q", s)
		}
	}
}

func TestDecodeNested(t *testing.T) {
	v := mustDecode(t, `{"x":[{"b":1,"a":null},true,"s",1.50]}`)
	out, _ := Marshal(v)
	if string(out) != `{"x":[{"b":1,"a":null},true,"s",1.50]}` {
		t.Fatalf("got %s", out)
	}
}

func TestCanonicalRFC8785(t *testing.T) {
	v := mustDecode(t, `{"b":[1e1,"€"],"a":{"z":true,"y":null}}`)
	out, err := Canonical(v)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"a":{"y":null,"z":true},"b":[10,"€"]}`
	if string(out) != want {
		t.Fatalf("got %s want %s", out, want)
	}
}

func TestEqualIgnoresKeyOrder(t *testing.T) {
	a := mustDecode(t, `{"a":1,"b":[1,2]}`)
	b := mustDecode(t, `{"b":[1,2],"a":1.0}`)
	c := mustDecode(t, `{"b":[2,1],"a":1}`)
	if !Equal(a, b) {
		t.Error("a and b should be equal")
	}
	if Equal(a, c) {
		t.Error("a and c should differ")
	}
}

func TestRenameKeepsPosition(t *testing.T) {
	o := mustDecode(t, `{"a":1,"b":2,"c":3}`).(*Object)
	o.Rename("b", "z")
	if got := o.Keys(); !reflect.DeepEqual(got, []string{"a", "z", "c"}) {
		t.Fatalf("keys = %v", got)
	}
	if _, ok := o.Get("b"); ok {
		t.Error("b should be gone")
	}
	if v, _ := o.Get("z"); v.(interface{ String() string }).String() != "2" {
		t.Errorf("z = %v", v)
	}
}

func TestInsertAt(t *testing.T) {
	o := mustDecode(t, `{"a":1,"c":3}`).(*Object)
	o.Insert("b", "x", 1)
	o.Insert("first", nil, 0)
	o.Insert("last", true, 99)
	if got := o.Keys(); !reflect.DeepEqual(got, []string{"first", "a", "b", "c", "last"}) {
		t.Fatalf("keys = %v", got)
	}
}

func TestSetDeleteLenClone(t *testing.T) {
	o := NewObject()
	o.Set("a", "1")
	o.Set("b", []any{NewObject()})
	o.Set("a", "2")
	if o.Len() != 2 || o.Keys()[0] != "a" {
		t.Fatalf("keys = %v", o.Keys())
	}
	c := o.Clone()
	c.Set("c", nil)
	c.Delete("a")
	if o.Len() != 2 || c.Len() != 2 {
		t.Fatalf("len o=%d c=%d", o.Len(), c.Len())
	}
	inner, _ := c.Get("b")
	inner.([]any)[0].(*Object).Set("k", "v")
	orig, _ := o.Get("b")
	if orig.([]any)[0].(*Object).Len() != 0 {
		t.Error("clone is not deep")
	}
}

func TestCanonicalScalars(t *testing.T) {
	for _, c := range []struct {
		in   any
		want string
	}{
		{"string", `"string"`},
		{json.Number("1e1"), `10`},
		{nil, `null`},
		{true, `true`},
	} {
		got, err := Canonical(c.in)
		if err != nil || string(got) != c.want {
			t.Errorf("Canonical(%v) = %s, %v; want %s", c.in, got, err, c.want)
		}
	}
	if !Equal("a", "a") || Equal("a", "b") {
		t.Error("Equal on scalars is wrong")
	}
}

func TestDecodeBounds(t *testing.T) {
	for _, s := range []string{`[1e1000000]`, `[1e-1000000]`, `[1E+401]`, `[1e99999999999999999999]`, "[" + strings.Repeat("9", 101) + "]",
		`[9007199254740993]`, `[0.12345678901234567890]`, `[1e400]`, `[1e-400]`,
		`["a\u0000b"]`, `{"a\u0000b":1}`, `{"a":["\u0000"]}`} {
		if _, err := Decode([]byte(s)); err == nil {
			t.Errorf("want an error for %.40s", s)
		}
	}
	for _, s := range []string{`[9007199254740992,-9007199254740991,0.1,1.50,12345678901234.56,1.7976931348623157e308,5e-324,1E+2,0e0,-0,100000000000000000000]`, `["\\u0000"]`} {
		mustDecode(t, s)
	}
}

package physical_test

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/contract"
	"github.com/dufeut/scalars-db/internal/bundle"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/physical"
)

func file(t *testing.T, s string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Decode([]byte(s))
	if err != nil {
		t.Fatalf("decode: %v\n%s", err, s)
	}
	return v.(*jsonx.Object)
}

func build(t *testing.T, s string) *physical.Schema {
	t.Helper()
	sc, err := physical.Build(file(t, s), catalog.Default())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return sc
}

func buildErr(t *testing.T, s string, code errs.Code, part string) {
	t.Helper()
	_, err := physical.Build(file(t, s), catalog.Default())
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
	if !strings.Contains(e.Message, part) {
		t.Errorf("message %q does not name %q", e.Message, part)
	}
}

func table(t *testing.T, sc *physical.Schema, key string) *physical.Table {
	t.Helper()
	tb := sc.Table(key)
	if tb == nil {
		t.Fatalf("no table %q", key)
	}
	return tb
}

func column(t *testing.T, tb *physical.Table, key string) *physical.Column {
	t.Helper()
	c := tb.Column(key)
	if c == nil {
		t.Fatalf("table %s: no column %q", tb.Key, key)
	}
	return c
}

func names(cols []*physical.Column) []string {
	var out []string
	for _, c := range cols {
		out = append(out, c.Name)
	}
	return out
}

func tableKeys(sc *physical.Schema) []string {
	var out []string
	for _, tb := range sc.Tables {
		out = append(out, tb.Key)
	}
	return out
}

func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", what, got, want)
	}
}

func TestBuildShopV4(t *testing.T) {
	raw, err := contract.Examples.ReadFile("examples/shop-v0-v4.migrations.json")
	if err != nil {
		t.Fatal(err)
	}
	b, err := bundle.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	snap := b.Revisions[3].Snapshot
	sc, err := physical.Build(snap, catalog.Default())
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "schemas", sc.Schemas, []string{"auth", "shop"})
	eq(t, "tables", tableKeys(sc), []string{"auth:account", "shop:order"})

	acc := table(t, sc, "auth:account")
	eq(t, "account", [2]string{acc.Schema, acc.Name}, [2]string{"auth", "account"})
	eq(t, "account email", column(t, acc, "email").Type, "scalars.email")

	o := table(t, sc, "shop:order")
	eq(t, "order", [2]string{o.Schema, o.Name}, [2]string{"shop", "order"})
	eq(t, "columns", names(o.Columns), []string{"id", "buyer_id", "ship_to_street", "ship_to_city", "status", "total"})
	eq(t, "pk", o.PrimaryKey, []string{"id"})

	id := column(t, o, "id")
	eq(t, "id", *id, physical.Column{Key: "id", Name: "id", Type: "scalars.uuid_v7", NotNull: true})

	buyer := column(t, o, "buyer")
	eq(t, "buyer", *buyer, physical.Column{Key: "buyer", Name: "buyer_id", Type: "scalars.uuid_v7", NotNull: true})
	eq(t, "fks", o.ForeignKeys, []*physical.ForeignKey{{Name: "order_buyer_id_fkey", Columns: []string{"buyer"}, RefTable: "auth:account", RefColumns: []string{"id"}, OnDelete: "CASCADE"}})
	eq(t, "indexes", o.Indexes, []*physical.Index{{Name: "order_buyer_id_idx", Columns: []string{"buyer"}}})
	eq(t, "uniques", len(o.Uniques), 0)

	city := column(t, o, "ship_to.city")
	eq(t, "city", *city, physical.Column{Key: "ship_to.city", Name: "ship_to_city", Type: "scalars.string", NotNull: true})

	st := column(t, o, "status")
	eq(t, "status", *st, physical.Column{Key: "status", Name: "status", Type: `"shop"."order_status"`, NotNull: true, Enum: "shop:order#status"})
	eq(t, "enums", sc.Enums, []*physical.Enum{{Key: "shop:order#status", Schema: "shop", Name: "order_status", Values: []string{"new", "paid"}}})
	if sc.Enum("shop:order#status") == nil {
		t.Error("Enum lookup failed")
	}

	total := column(t, o, "total")
	eq(t, "total type", total.Type, "numeric(12, 2)")
	eq(t, "total check", total.Check, `"total" NOT IN ('NaN', 'Infinity', '-Infinity')`)

	eq(t, "pkey name", physical.PrimaryKeyName(o.Name), "order_pkey")
	eq(t, "check name", physical.CheckName(o.Name, total.Name), "order_total_check")
}

func TestBuildSamplesDeterministic(t *testing.T) {
	entries, err := contract.Examples.ReadDir("examples")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		raw, _ := contract.Examples.ReadFile("examples/" + e.Name())
		b, err := bundle.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		files := []*jsonx.Object{b.Base}
		for _, r := range b.Revisions {
			files = append(files, r.Snapshot)
		}
		for i, f := range files {
			one, err := physical.Build(f, catalog.Default())
			if err != nil {
				t.Fatalf("%s #%d: %v", e.Name(), i, err)
			}
			two, _ := physical.Build(f, catalog.Default())
			if !reflect.DeepEqual(one, two) {
				t.Errorf("%s #%d: two builds differ", e.Name(), i)
			}
		}
	}
}

func TestPrefixMode(t *testing.T) {
	sc := build(t, `{"shop": {"order": {"note": "text"}}}`)
	eq(t, "schemas", len(sc.Schemas), 0)
	o := table(t, sc, "shop:order")
	eq(t, "order", [2]string{o.Schema, o.Name}, [2]string{"", "shop_order"})
	eq(t, "pkey", physical.PrimaryKeyName(o.Name), "shop_order_pkey")
}

func TestManyLinkJoinTable(t *testing.T) {
	sc := build(t, `{"shop": {
		"order": {"tags": {"type": "link", "to": "tag", "many": true}, "note": "text"},
		"tag": {"name": "string"}
	}}`)
	eq(t, "tables", tableKeys(sc), []string{"shop:order", "shop:order.tags", "shop:tag"})
	eq(t, "order columns", names(table(t, sc, "shop:order").Columns), []string{"id", "note"})

	j := table(t, sc, "shop:order.tags")
	eq(t, "join", [2]string{j.Schema, j.Name}, [2]string{"", "shop_order_tags"})
	eq(t, "join columns", names(j.Columns), []string{"order_id", "tag_id"})
	eq(t, "owner", *column(t, j, "owner"), physical.Column{Key: "owner", Name: "order_id", Type: "scalars.uuid_v7", NotNull: true})
	eq(t, "target", *column(t, j, "target"), physical.Column{Key: "target", Name: "tag_id", Type: "scalars.uuid_v7", NotNull: true})
	eq(t, "pk", j.PrimaryKey, []string{"owner", "target"})
	eq(t, "fks", j.ForeignKeys, []*physical.ForeignKey{
		{Name: "shop_order_tags_order_id_fkey", Columns: []string{"owner"}, RefTable: "shop:order", RefColumns: []string{"id"}, OnDelete: "CASCADE"},
		{Name: "shop_order_tags_tag_id_fkey", Columns: []string{"target"}, RefTable: "shop:tag", RefColumns: []string{"id"}, OnDelete: "CASCADE"},
	})
	eq(t, "indexes", j.Indexes, []*physical.Index{{Name: "shop_order_tags_tag_id_idx", Columns: []string{"target"}}})

	sc = build(t, `{"$db": {"tables": "schema"}, "shop": {
		"order": {"tags": {"type": "link", "to": "tag", "many": true}},
		"tag": {"name": "string"}
	}}`)
	j = table(t, sc, "shop:order.tags")
	eq(t, "join (schema mode)", [2]string{j.Schema, j.Name}, [2]string{"shop", "order_tags"})
}

func TestSelfLink(t *testing.T) {
	sc := build(t, `{"auth": {"user": {
		"friends": {"type": "link", "to": "user", "many": true},
		"manager": {"type": "link", "to": "auth:user", "nullable": true, "$db": {"on_delete": "set_null"}},
		"twin": {"type": "link", "to": "user", "one": true, "$db": {"on_delete": "restrict"}}
	}}}`)
	j := table(t, sc, "auth:user.friends")
	eq(t, "join columns", names(j.Columns), []string{"user_id", "friends_id"})
	eq(t, "target ref", j.ForeignKeys[1].RefTable, "auth:user")

	u := table(t, sc, "auth:user")
	eq(t, "columns", names(u.Columns), []string{"id", "manager_id", "twin_id"})
	eq(t, "manager nullable", column(t, u, "manager").NotNull, false)
	eq(t, "fks", u.ForeignKeys, []*physical.ForeignKey{
		{Name: "auth_user_manager_id_fkey", Columns: []string{"manager"}, RefTable: "auth:user", RefColumns: []string{"id"}, OnDelete: "SET NULL"},
		{Name: "auth_user_twin_id_fkey", Columns: []string{"twin"}, RefTable: "auth:user", RefColumns: []string{"id"}, OnDelete: "RESTRICT"},
	})
	eq(t, "uniques", u.Uniques, []*physical.Unique{{Name: "auth_user_twin_id_key", Columns: []string{"twin"}}})
	eq(t, "indexes", u.Indexes, []*physical.Index{
		{Name: "auth_user_manager_id_idx", Columns: []string{"manager"}},
		{Name: "auth_user_twin_id_idx", Columns: []string{"twin"}},
	})

	sc = build(t, `{"auth": {"user": {"boss": {"type": "link", "to": "user"}}}}`)
	eq(t, "default on_delete", sc.Tables[0].ForeignKeys[0].OnDelete, "NO ACTION")
}

func TestCopiedEnumReusesType(t *testing.T) {
	sc := build(t, `{"shop": {
		"invoice": {"status": "shop:order.status", "again": "invoice.status"},
		"order": {"status": {"type": "enum", "values": ["new", "paid"]}}
	}}`)
	eq(t, "enums", sc.Enums, []*physical.Enum{{Key: "shop:order#status", Name: "shop_order_status", Values: []string{"new", "paid"}}})
	inv := table(t, sc, "shop:invoice")
	for _, k := range []string{"status", "again"} {
		c := column(t, inv, k)
		eq(t, k+" enum", c.Enum, "shop:order#status")
		eq(t, k+" type", c.Type, `"shop_order_status"`)
	}

	// A copy of an enum inside an embedded model has no table enum to reuse.
	sc = build(t, `{"shop": {
		"kind": {"$kind": "embedded", "k": {"type": "enum", "values": ["a"]}},
		"order": {"k": "kind.k"}
	}}`)
	eq(t, "own enum", sc.Enums, []*physical.Enum{{Key: "shop:order#k", Name: "shop_order_k", Values: []string{"a"}}})
}

func TestIdentLongName(t *testing.T) {
	long := strings.Repeat("a", 70)
	got := physical.Ident(long)
	if len(got) != 63 {
		t.Fatalf("len = %d", len(got))
	}
	if got[:54] != long[:54] || got[54] != '_' || strings.Trim(got[55:], "0123456789abcdef") != "" {
		t.Errorf("Ident = %q", got)
	}
	eq(t, "stable", physical.Ident(long), got)
	eq(t, "short", physical.Ident("order"), "order")
	eq(t, "63 bytes", physical.Ident(strings.Repeat("b", 63)), strings.Repeat("b", 63))
	if physical.Ident(strings.Repeat("a", 71)) == got {
		t.Error("different names must not collide")
	}

	// The cut never splits a UTF-8 character.
	multi := strings.Repeat("a", 53) + strings.Repeat("é", 10)
	cut := physical.Ident(multi)
	if !strings.HasPrefix(cut, strings.Repeat("a", 53)+"_") || len(cut) != 62 {
		t.Errorf("utf-8 cut = %q (%d)", cut, len(cut))
	}

	sc := build(t, `{"shop": {"`+strings.Repeat("m", 70)+`": {"x": "text"}}}`)
	if n := len(sc.Tables[0].Name); n != 63 {
		t.Errorf("table name length %d", n)
	}
}

func TestReservedWordsQuoted(t *testing.T) {
	eq(t, "qname", physical.QName("", "order"), `"order"`)
	eq(t, "qname schema", physical.QName("shop", "order"), `"shop"."order"`)
	eq(t, "quote", physical.Quote(`a"b`), `"a""b"`)
}

func TestUUIDv7Default(t *testing.T) {
	sc := build(t, `{"$db": {"id_default": "uuidv7"}, "shop": {"order": {}}}`)
	eq(t, "default", column(t, sc.Tables[0], "id").Default, "uuidv7()")
	sc = build(t, `{"$db": {"id_default": "app"}, "shop": {"order": {}}}`)
	eq(t, "app", column(t, sc.Tables[0], "id").Default, "")
}

func TestDomainsFalse(t *testing.T) {
	sc := build(t, `{"$db": {"domains": "false"}, "auth": {"user": {
		"email": "email",
		"boss": {"type": "link", "to": "user"},
		"name": {"type": "string", "max": 10}
	}}}`)
	u := sc.Tables[0]
	email := column(t, u, "email")
	eq(t, "email", [2]string{email.Type, email.Check}, [2]string{"text", `scalars.is_email("email")`})
	id := column(t, u, "id")
	eq(t, "id", [2]string{id.Type, id.Check}, [2]string{"uuid", `substr("id"::text, 15, 1) = '7' AND substr("id"::text, 20, 1) IN ('8', '9', 'a', 'b')`})
	eq(t, "boss type", column(t, u, "boss").Type, "uuid")
	eq(t, "name check", column(t, u, "name").Check, `char_length("name") <= 10`)
}

func TestSeveralChecksAreANDed(t *testing.T) {
	cat := &catalog.Catalog{Version: "test", Types: map[string]*catalog.Type{}}
	for k, v := range catalog.Default().Types {
		cat.Types[k] = v
	}
	two := *cat.Types["string"]
	two.PG.DomainCheck = "VALUE <> ''"
	cat.Types["string"] = &two
	sc, err := physical.Build(file(t, `{"$db": {"domains": "false"}, "a": {"m": {"s": {"type": "string", "max": 5}}}}`), cat)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "check", column(t, sc.Tables[0], "s").Check, `("s" <> '') AND (char_length("s") <= 5)`)
}

func TestEmbeddedValue(t *testing.T) {
	sc := build(t, `{"shop": {
		"address": {"$kind": "embedded", "city": "string", "geo": "point", "owner": {"type": "link", "to": "order", "one": true}},
		"point": {"$kind": "embedded", "lat": "decimal"},
		"order": {
			"home": "address",
			"work": {"type": "address", "nullable": true, "$db": {"store": "columns"}},
			"best": {"type": "address", "$db": {"store": "jsonb"}}
		}
	}}`)
	o := table(t, sc, "shop:order")
	eq(t, "columns", names(o.Columns), []string{"id", "home", "work_city", "work_geo", "work_owner_id", "best"})
	eq(t, "home", *column(t, o, "home"), physical.Column{Key: "home", Name: "home", Type: "jsonb", Check: `jsonb_typeof("home") = 'object'`, NotNull: true})
	eq(t, "work_geo", *column(t, o, "work.geo"), physical.Column{Key: "work.geo", Name: "work_geo", Type: "jsonb", Check: `jsonb_typeof("work_geo") = 'object'`})
	eq(t, "work_city nullable", column(t, o, "work.city").NotNull, false)
	eq(t, "fks", o.ForeignKeys, []*physical.ForeignKey{{Name: "shop_order_work_owner_id_fkey", Columns: []string{"work.owner"}, RefTable: "shop:order", RefColumns: []string{"id"}, OnDelete: "NO ACTION"}})
	eq(t, "uniques", o.Uniques, []*physical.Unique{{Name: "shop_order_work_owner_id_key", Columns: []string{"work.owner"}}})

	// Nested values flatten when they too say columns.
	sc = build(t, `{"shop": {
		"address": {"$kind": "embedded", "geo": {"type": "point", "$db": {"store": "columns"}}},
		"point": {"$kind": "embedded", "lat": "decimal", "kind": {"type": "enum", "values": ["x"]}},
		"order": {"ship": {"type": "address", "$db": {"store": "columns"}}}
	}}`)
	o = sc.Tables[0]
	eq(t, "nested", names(o.Columns), []string{"id", "ship_geo_lat", "ship_geo_kind"})
	eq(t, "nested enum", sc.Enums[0].Key, "shop:order#ship.geo.kind")
	eq(t, "nested enum name", sc.Enums[0].Name, "shop_order_ship_geo_kind")
}

func TestLists(t *testing.T) {
	sc := build(t, `{"a": {"m": {
		"tags": {"type": "array", "items": "string"},
		"codes": {"type": "array", "items": "string", "$db": {"store": "array"}},
		"points": {"type": "array", "items": "p"}
	}, "p": {"$kind": "embedded", "x": "decimal"}}}`)
	m := table(t, sc, "a:m")
	eq(t, "tags", column(t, m, "tags").Type, "jsonb")
	eq(t, "codes", column(t, m, "codes").Type, "scalars.string[]")
	eq(t, "points", column(t, m, "points").Type, "jsonb")

	buildErr(t, `{"a": {"m": {"codes": {"type": "array", "items": {"type": "string", "max": 3}, "$db": {"store": "array"}}}}}`,
		errs.UnsupportedSetting, "a:m.codes")
	buildErr(t, `{"$db": {"domains": "false"}, "a": {"m": {"e": {"type": "array", "items": "email", "$db": {"store": "array"}}}}}`,
		errs.UnsupportedSetting, "a:m.e")
	buildErr(t, `{"a": {"m": {"e": {"type": "array", "items": {"type": "enum", "values": ["x"]}, "$db": {"store": "array"}}}}}`,
		errs.UnsupportedSetting, "a:m.e")
}

func TestLimits(t *testing.T) {
	sc := build(t, `{"a": {
		"v": {"$kind": "embedded", "n": {"type": "int64", "gte": "1"}},
		"m": {
			"price": {"type": "decimal", "precision": 12, "scale": 2, "gt": 0}, "text": {"type": "string", "min": 2, "max": 10},
			"tags": {"type": "array", "items": "string", "max": 10}, "codes": {"type": "array", "items": "string", "min": 1, "max": 9, "$db": {"store": "array"}},
			"extra": {"type": "object", "max": 3}, "v": {"type": "v", "$db": {"store": "columns"}}, "nested": "v",
			"cheap": {"type": "m.price", "precision": 6, "lte": "9.99"}, "short": {"type": "m.text", "max": 5}
		}
	}}`)
	m := table(t, sc, "a:m")
	for key, want := range map[string][2]string{
		"price":  {"numeric(12, 2)", `("price" NOT IN ('NaN', 'Infinity', '-Infinity')) AND ("price" > '0'::numeric)`},
		"text":   {"scalars.string", `(char_length("text") <= 10) AND (char_length("text") >= 2)`},
		"tags":   {"jsonb", `CASE WHEN jsonb_typeof("tags") <> 'array' THEN false ELSE jsonb_array_length("tags") <= 10 END`},
		"codes":  {"scalars.string[]", `(cardinality("codes") <= 9) AND (cardinality("codes") >= 1)`},
		"extra":  {"scalars.object", `scalars.count_keys("extra") <= 3`},
		"v.n":    {"scalars.int64", `"v_n" >= '1'::bigint`},
		"nested": {"jsonb", `jsonb_typeof("nested") = 'object'`},
		"cheap":  {"numeric(6, 2)", `("cheap" NOT IN ('NaN', 'Infinity', '-Infinity')) AND ("cheap" > '0'::numeric) AND ("cheap" <= '9.99'::numeric)`},
		"short":  {"scalars.string", `(char_length("short") <= 5) AND (char_length("short") >= 2)`},
	} {
		if c := column(t, m, key); c.Type != want[0] || c.Check != want[1] {
			t.Errorf("%s: %s, %s; want %s", key, c.Type, c.Check, want)
		}
	}
}

func TestRefusals(t *testing.T) {
	buildErr(t, `{"a": {"m": {"x": "nope"}}}`, errs.InvalidBundle, "a:m.x")
	buildErr(t, `{"a": {"m": {"x": {"type": "array", "items": "nope"}}}}`, errs.InvalidBundle, "a:m.x")
	buildErr(t, `{"a": {"m": {"x": {"type": "link", "to": "ghost"}}}}`, errs.InvalidBundle, "a:m.x")
	buildErr(t, `{"a": {"v": {"$kind": "embedded"}, "m": {"x": {"type": "link", "to": "v"}}}}`, errs.InvalidBundle, "a:m.x")
	buildErr(t, `{"a": {"m": {"x": {"type": "enum"}}}}`, errs.InvalidBundle, "a:m.x")
	buildErr(t, `{"a": {"v": {"$kind": "embedded", "ms": {"type": "link", "to": "m", "many": true}}, "m": {}}}`, errs.UnsupportedChange, "a:v.ms")
	buildErr(t, `{"a": {"v": {"$kind": "embedded", "self": {"type": "v", "$db": {"store": "columns"}}}, "m": {"x": {"type": "v", "$db": {"store": "columns"}}}}}`,
		errs.InvalidBundle, "a:v.self")
	buildErr(t, `{"$db": {"tables": "nested"}, "a": {}}`, errs.UnsupportedSetting, "tables")
	buildErr(t, `{"a": {"m": {"x": {"type": "p", "$db": {"store": "rows"}}}, "p": {"$kind": "embedded"}}}`, errs.UnsupportedSetting, "a:m.x")
	buildErr(t, `{"a": {"m": {"x": {"type": "link", "to": "m", "$db": {"on_delete": "explode"}}}}}`, errs.UnsupportedSetting, "a:m.x")
}

func TestNameCollisions(t *testing.T) {
	buildErr(t, `{"shop": {"order": {"buyer": {"type": "link", "to": "order"}, "buyer_id": "text"}}}`,
		errs.InvalidBundle, "column buyer of shop:order and column buyer_id")
	buildErr(t, `{"shop": {"address": {"$kind": "embedded", "city": "string"}, "order": {"ship_to": {"type": "address", "$db": {"store": "columns"}}, "ship_to_city": "text"}}}`,
		errs.InvalidBundle, "ship_to.city")
	buildErr(t, `{"shop": {"order": {"status": {"type": "enum", "values": ["a"]}}, "order_status": {}}}`,
		errs.InvalidBundle, "shop:order#status")
	buildErr(t, `{"shop": {"order": {"tags": {"type": "link", "to": "order", "many": true}}, "order_tags": {}}}`,
		errs.InvalidBundle, "shop:order.tags")
	buildErr(t, `{"a_b": {"c": {}}, "a": {"b_c": {}}}`, errs.InvalidBundle, "a:b_c")
	buildErr(t, `{"shop": {"order": {}, "order_pkey": {}}}`, errs.InvalidBundle, "shop_order_pkey")
	// Schema mode keeps domains apart.
	build(t, `{"$db": {"tables": "schema"}, "a_b": {"c": {}}, "a": {"b_c": {}}}`)
}

func TestReservedSchemas(t *testing.T) {
	for _, d := range []string{"scalars", "scalars_db", "public", "information_schema", "pg_x"} {
		buildErr(t, `{"$db": {"tables": "schema"}, "`+d+`": {"m": {}}}`, errs.InvalidBundle, d)
	}
	build(t, `{"scalars": {"m": {}}}`)
}

// Enum labels Postgres would refuse are refused before any SQL runs.
func TestEnumLabels(t *testing.T) {
	long := strings.Repeat("x", 64)
	buildErr(t, `{"a": {"m": {"s": {"type": "enum", "values": ["`+long+`"]}}}}`, errs.InvalidBundle, "64 bytes")
	buildErr(t, `{"a": {"m": {"s": {"type": "enum", "values": ["x", "y", "x"]}}}}`, errs.InvalidBundle, "listed twice")
	// 63 bytes of multi-byte UTF-8 is still within the limit.
	ok := strings.Repeat("é", 31) + "x"
	if _, err := physical.Build(file(t, `{"a": {"m": {"s": {"type": "enum", "values": ["`+ok+`"]}}}}`), catalog.Default()); err != nil {
		t.Fatal(err)
	}
}

// A copy that goes through an embedded model to an entity's enum field reuses the
// entity's type, both as a field copy and as a value stored as columns.
func TestCopiedEnumThroughValueModel(t *testing.T) {
	sc := build(t, `{"shop": {
		"order": {"status": {"type": "enum", "values": ["new", "paid"]}},
		"kind": {"$kind": "embedded", "s": "order.status"},
		"invoice": {"s": "kind.s", "k": {"type": "kind", "$db": {"store": "columns"}}}
	}}`)
	eq(t, "enums", sc.Enums, []*physical.Enum{{Key: "shop:order#status", Name: "shop_order_status", Values: []string{"new", "paid"}}})
	inv := table(t, sc, "shop:invoice")
	for _, k := range []string{"s", "k.s"} {
		c := column(t, inv, k)
		eq(t, k+" enum", c.Enum, "shop:order#status")
		eq(t, k+" type", c.Type, `"shop_order_status"`)
	}
}

// Build refuses set_null on a required link itself, not only through CheckDB.
func TestSetNullNeedsNullable(t *testing.T) {
	buildErr(t, `{"a": {"u": {}, "m": {"k": {"type": "link", "to": "u", "$db": {"on_delete": "set_null"}}}}}`,
		errs.UnsupportedSetting, "on_delete")
	build(t, `{"a": {"u": {}, "m": {"k": {"type": "link", "to": "u", "nullable": true, "$db": {"on_delete": "set_null"}}}}}`)
}

// A domain of only embedded models creates no schema, so its name may be reserved.
func TestReservedNameValueOnlyDomain(t *testing.T) {
	sc := build(t, `{"$db": {"tables": "schema"}, "public": {"v": {"$kind": "embedded", "x": "string"}}, "a": {"m": {"v": {"type": "public:v"}}}}`)
	eq(t, "schemas", sc.Schemas, []string{"a"})
}

// A self many-link named after its model would give the join table two
// user_id columns; it is refused.
func TestSelfLinkNamedAfterModel(t *testing.T) {
	buildErr(t, `{"auth": {"user": {"user": {"type": "link", "to": "user", "many": true}}}}`, errs.InvalidBundle, "user_id")
	build(t, `{"auth": {"user": {"friends": {"type": "link", "to": "user", "many": true}}}}`)
}

// Two values per level, stored as columns: 2^depth of them. With fields the
// columns multiply, with an empty leaf only the work does.
func TestValueExpansionLimited(t *testing.T) {
	nested := func(depth int, leaf string) string {
		col := func(i int) string { return fmt.Sprintf(`{"type": "m%d", "$db": {"store": "columns"}}`, i) }
		var b strings.Builder
		b.WriteString(`{"app": {`)
		for i := range depth {
			fmt.Fprintf(&b, `"m%d": {"$kind": "embedded", "a": %s, "b": %s}, `, i, col(i+1), col(i+1))
		}
		fmt.Fprintf(&b, `"m%d": {"$kind": "embedded"%s}, "e": {"v": %s}}}`, depth, leaf, col(0))
		return b.String()
	}
	if n := len(table(t, build(t, nested(9, `, "x": "string"`)), "app:e").Columns); n != 513 {
		t.Errorf("9 levels: %d columns", n)
	}
	buildErr(t, nested(40, `, "x": "string"`), errs.UnsupportedChange, "1600")
	buildErr(t, nested(40, ""), errs.UnsupportedChange, "1600")
}

func TestVirtualModelsBuildNothing(t *testing.T) {
	sc := build(t, `{"$db": {"tables": "schema"}, "public": {"v": {"$kind": "virtual", "x": "string", "w": "w", "k": {"type": "link", "to": "a:m", "many": true}}, "w": {"$kind": "virtual"}}, "a": {"m": {"x": "string"}}}`)
	if len(sc.Tables) != 1 || len(sc.Schemas) != 1 || sc.Schemas[0] != "a" {
		t.Fatalf("tables %d, schemas %v", len(sc.Tables), sc.Schemas)
	}
	buildErr(t, `{"a": {"v": {"$kind": "virtual", "x": "string"}, "m": {"f": "v"}}}`, errs.InvalidBundle, "a:m.f")
	buildErr(t, `{"a": {"v": {"$kind": "virtual", "x": "string"}, "m": {"f": {"type": "list", "items": "v"}}}}`, errs.InvalidBundle, "a:m.f")
	buildErr(t, `{"a": {"v": {"$kind": "virtual"}, "m": {"f": {"type": "link", "to": "v"}}}}`, errs.InvalidBundle, "a:m.f")
}

func TestUniques(t *testing.T) {
	const model = `"code":"string","year":"int32","state":{"type":"enum","values":["a"]},"buyer":{"type":"link","to":"user"},"boss":{"type":"link","to":"user","one":true}`
	sc := build(t, `{"sales":{"user":{"name":"string"},"invoice":{"$db":{"unique":["code",["year","buyer"],"state"]},`+model+`}}}`)
	var got []string
	for _, u := range table(t, sc, "sales:invoice").Uniques {
		got = append(got, u.Name+" "+strings.Join(u.Columns, ","))
	}
	eq(t, "uniques", got, []string{
		"sales_invoice_boss_id_key boss",
		"sales_invoice__code_key code",
		"sales_invoice__year__buyer_id_key year,buyer",
		"sales_invoice__state_key state",
	})

	long := strings.Repeat("a", 40)
	sc = build(t, `{"sales":{"invoice":{"$db":{"unique":[["`+long+`","`+long+`b"]]},"`+long+`":"string","`+long+`b":"string"}}}`)
	if n := table(t, sc, "sales:invoice").Uniques[0].Name; len(n) != 63 || n != physical.Ident("sales_invoice__"+long+"__"+long+"b_key") {
		t.Errorf("name = %q", n)
	}
	buildErr(t, `{"d":{"m":{"$db":{"unique":[["a__b","c"],["a","b__c"]]},"a__b":"string","c":"string","a":"string","b__c":"string"}}}`, errs.InvalidBundle, "both need the name")
	// What does not fit is left out: a later step of the version may remove it.
	sc = build(t, `{"d":{"m":{"$db":{"unique":["nope","a",["a","l"]]},"a":"string","l":"any"}}}`)
	eq(t, "what fits", table(t, sc, "d:m").Uniques, []*physical.Unique{{Name: "d_m__a_key", Columns: []string{"a"}}})
}

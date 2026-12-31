package shapes

import (
	"slices"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/bundle"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
)

func TestTablesNames(t *testing.T) {
	const text = `{"$db":{"access":"workspace"},"shop":{
	 "address":{"$kind":"embedded","street":"string","city":"string","kind":{"type":"enum","values":["home","work"]}},
	 "customer":{"name":"string"},"tag":{"name":"string"},
	 "order":{"customer":{"type":"link","to":"customer"},
	  "ship_to":{"type":"address","nullable":true,"$db":{"store":"columns","set":"once"}},"bill_to":"address",
	  "tags":{"type":"link","to":"tag","many":true}}}}`
	s := build(t, text, ForTables)
	want(t, "row", names(s["ShopOrder"]), "id customer_id ship_to_street ship_to_city ship_to_kind bill_to workspace_id created_by")
	want(t, "nullable", those(s["ShopOrder"], func(f Field) bool { return f.Nullable }, false), "ship_to_street ship_to_city ship_to_kind created_by")
	want(t, "create", names(s["ShopOrderCreate"]), "id customer_id ship_to_street? ship_to_city? ship_to_kind? bill_to")
	want(t, "update", names(s["ShopOrderUpdate"]), "customer_id? bill_to?")
	if got := field(t, s["ShopOrder"], "bill_to").Type; got.Kind != Ref || got.Ref != "ShopAddress" {
		t.Errorf("bill_to: %+v", got)
	}
	if got := field(t, s["ShopOrder"], "ship_to_kind").Type; got.Ref != "ShopAddressKind" || s[got.Ref] == nil {
		t.Errorf("ship_to_kind: %+v", got)
	}
	if got := field(t, s["ShopOrder"], "customer_id").Type; got.Kind != Link || got.To != "shop:customer" {
		t.Errorf("customer_id: %+v", got)
	}
	s = build(t, text, ForModels)
	want(t, "row of the models", names(s["ShopOrder"]), "id customer ship_to bill_to tags workspace_id created_by")
}

func TestTablesNumbers(t *testing.T) {
	const text = `{"a":{"v":{"$kind":"embedded","n":"int64"},
	 "m":{"n":"int64","d":"decimal","small":"int32","v":"v","flat":{"type":"v","$db":{"store":"columns"}},
	  "loose":{"type":"array","items":"int64"},"firm":{"type":"array","items":"int64","$db":{"store":"array"}}}}}`
	s := build(t, text, ForTables)
	number := func(f Field) bool { return f.Type.Number || f.Type.Items != nil && f.Type.Items.Number }
	want(t, "numbers", those(s["AM"], number, false), "n d flat_n firm")
	want(t, "numbers inside", those(s["AV"], number, false), "")
	want(t, "numbers of the models", those(build(t, text, ForModels)["AM"], number, false), "")
}

// The rights that internal/sqlplan gives go by the same rule.
func TestTablesAreTheColumns(t *testing.T) {
	cat := catalog.Default()
	for _, app := range []string{"expenses", "inspections", "tickets"} {
		raw, _ := bundletest.App(app)
		b, err := bundle.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.Check(cat); err != nil { // fills in the snapshots
			t.Fatal(err)
		}
		f := b.Revisions[len(b.Revisions)-1].Snapshot
		all, err := Build(f, ForTables, cat)
		if err != nil {
			t.Fatal(err)
		}
		schema, err := physical.Build(f, cat)
		if err != nil {
			t.Fatal(err)
		}
		seen := 0
		for _, tb := range schema.Tables {
			columns := map[Role][]string{Create: {"id"}}
			for _, c := range tb.Columns {
				columns[Row] = append(columns[Row], c.Name)
				if !c.Platform() && (c.Set == "" || c.Set == models.SetOnce) {
					columns[Create] = append(columns[Create], c.Name)
				}
				if !c.Platform() && (c.Set == "" || c.Set == models.SetLater) {
					columns[Update] = append(columns[Update], c.Name)
				}
			}
			for role, names := range columns {
				var got []string
				for _, s := range all {
					if s.Domain+":"+s.Model == tb.Key && s.Role == role {
						for _, fd := range s.Fields {
							got = append(got, fd.Name)
						}
					}
				}
				slices.Sort(got)
				slices.Sort(names)
				want(t, tb.Key+" "+string(role), strings.Join(got, " "), strings.Join(names, " "))
				seen++
			}
		}
		if seen == 0 {
			t.Errorf("%s has no tables", app)
		}
	}
}

func TestTablesTexts(t *testing.T) {
	const text = `{"a":{"v":{"$kind":"embedded","n":"duration"},"m":{"b":"binary","h":"sha256","d":"duration","at":"time","on":"date","v":"v"}}}`
	raw := func(f Field) bool { return f.Type.Raw }
	want(t, "raw", those(build(t, text, ForTables)["AM"], raw, false), "b h d at")
	want(t, "raw inside", those(build(t, text, ForTables)["AV"], raw, false), "")
	want(t, "raw of the models", those(build(t, text, ForModels)["AM"], raw, false), "")
}

// Without id_default the column has no default, so a request must give the id.
func TestTablesID(t *testing.T) {
	const m = `"a":{"m":{"x":"string"}}}`
	want(t, "no default", names(build(t, `{`+m, ForTables)["AMCreate"]), "id x")
	want(t, "uuidv7", names(build(t, `{"$db":{"id_default":"uuidv7"},`+m, ForTables)["AMCreate"]), "id? x")
	want(t, "an API of one's own can make it", names(build(t, `{`+m, ForModels)["AMCreate"]), "id? x")
}

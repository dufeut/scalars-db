package sqlplan_test

import (
	"context"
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
	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/sqlplan"
)

func obj(t *testing.T, s string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Decode([]byte(s))
	if err != nil {
		t.Fatalf("decode: %v\n%s", err, s)
	}
	return v.(*jsonx.Object)
}

func parseSteps(t *testing.T, s string) []models.Step {
	t.Helper()
	v, err := jsonx.Decode([]byte(s))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	var out []models.Step
	for _, e := range v.([]any) {
		st, err := models.ParseStep(e.(*jsonx.Object))
		if err != nil {
			t.Fatalf("ParseStep: %v", err)
		}
		out = append(out, st)
	}
	return out
}

func plan(t *testing.T, start, steps string) []sqlplan.Segment {
	t.Helper()
	segs, err := sqlplan.PlanSteps(obj(t, start), parseSteps(t, steps), catalog.Default())
	if err != nil {
		t.Fatalf("PlanSteps: %v", err)
	}
	return segs
}

func planErr(t *testing.T, start, steps string, code errs.Code) {
	t.Helper()
	_, err := sqlplan.PlanSteps(obj(t, start), parseSteps(t, steps), catalog.Default())
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

func sample(t *testing.T, name string) *bundle.Bundle {
	t.Helper()
	raw, err := contract.Examples.ReadFile("examples/" + name + ".migrations.json")
	if err != nil {
		t.Fatal(err)
	}
	b, err := bundle.Parse(raw)
	if err != nil {
		t.Fatalf("Parse %s: %v", name, err)
	}
	return b
}

// inOrder fails unless every part appears in sql, each after the previous.
func inOrder(t *testing.T, sql string, parts ...string) {
	t.Helper()
	at := 0
	for _, p := range parts {
		i := strings.Index(sql[at:], p)
		if i < 0 {
			t.Fatalf("missing (or out of order) %q in:\n%s", p, sql)
		}
		at += i + len(p)
	}
}

const v2 = `{"auth": {"account": {"email": "email"}}, "shop": {"address": {"$kind": "embedded", "street": "string", "city": "string"}, "order": {"buyer": {"type": "link", "to": "auth:account", "$db": {"on_delete": "cascade"}}, "ship_to": {"type": "address", "$db": {"store": "columns"}}, "status": {"type": "enum", "values": ["new", "paid"]}, "total": {"type": "decimal", "precision": 12, "scale": 2}}}, "$db": {"tables": "schema"}}`

func TestRenameModelIsRename(t *testing.T) {
	p, err := sqlplan.PlanRevision(t.Context(), sample(t, "shop-v0-v4"), 2, false, catalog.Default(), "app_user")
	if err != nil {
		t.Fatal(err)
	}
	sql := sqlplan.Text(p.Segments)
	inOrder(t, sql, `ALTER TABLE "auth"."user" RENAME TO "account"`)
	inOrder(t, sql, `RENAME COLUMN "customer_id" TO "buyer_id"`)
	if strings.Contains(sql, "DROP TABLE") || strings.Contains(sql, "DROP COLUMN") {
		t.Errorf("a rename must not drop:\n%s", sql)
	}
}

func TestRenameFieldInEmbeddedColumns(t *testing.T) {
	sql := sqlplan.Text(plan(t, v2, `[{"kind": "rename_field", "domain": "shop", "model": "address", "from": "city", "to": "town", "rewrites": []}]`))
	inOrder(t, sql, `ALTER TABLE "shop"."order" RENAME COLUMN "ship_to_city" TO "ship_to_town"`)
	if strings.Contains(sql, "DROP") || strings.Contains(sql, "ADD COLUMN") {
		t.Errorf("a rename must not drop or add:\n%s", sql)
	}
}

func TestEnumValueRemoved(t *testing.T) {
	planErr(t, v2, `[{"kind": "change_field", "domain": "shop", "model": "order", "name": "status", "from": {"type": "enum", "values": ["new", "paid"]}, "to": {"type": "enum", "values": ["new"]}}]`, errs.EnumValueRemoved)
}

func TestEnumValueAdded(t *testing.T) {
	sql := sqlplan.Text(plan(t, v2, `[{"kind": "change_field", "domain": "shop", "model": "order", "name": "status", "from": {"type": "enum", "values": ["new", "paid"]}, "to": {"type": "enum", "values": ["new", "paid", "o'k"]}}]`))
	if sql != `ALTER TYPE "shop"."order_status" ADD VALUE IF NOT EXISTS 'o''k';` {
		t.Errorf("got:\n%s", sql)
	}
}

func TestBackfillSegments(t *testing.T) {
	segs := plan(t, `{"auth": {"user": {"email": "email"}}}`,
		`[{"kind": "add_field", "domain": "auth", "model": "user", "name": "nick", "definition": "string", "index": 1, "backfill": "x"}]`)
	if len(segs) != 3 {
		t.Fatalf("want 3 segments, got %d:\n%s", len(segs), sqlplan.Text(segs))
	}
	if segs[0].Batched || !segs[1].Batched || segs[2].Batched {
		t.Fatalf("only the middle segment is batched: %+v", segs)
	}
	if got := segs[0].Statements[0].SQL; got != `ALTER TABLE "auth_user" ADD COLUMN "nick" scalars.string` {
		t.Errorf("segment 1: %s", got)
	}
	b := segs[1].Statements[0]
	if !b.Batched || !reflect.DeepEqual(b.Args, []any{"x"}) {
		t.Errorf("batch: %+v", b)
	}
	if b.SQL != `UPDATE "auth_user" SET "nick" = $1::scalars.string WHERE ctid IN (SELECT ctid FROM "auth_user" WHERE "nick" IS NULL LIMIT 5000) RETURNING "nick" IS NULL` {
		t.Errorf("batch SQL: %s", b.SQL)
	}
	var post []string
	for _, st := range segs[2].Statements {
		post = append(post, st.SQL)
	}
	want := []string{
		`LOCK TABLE "auth_user" IN ACCESS EXCLUSIVE MODE`,
		`UPDATE "auth_user" SET "nick" = $1::scalars.string WHERE "nick" IS NULL`,
		`ALTER TABLE "auth_user" ALTER COLUMN "nick" SET NOT NULL`,
	}
	if !reflect.DeepEqual(post, want) || !reflect.DeepEqual(segs[2].Statements[1].Args, []any{"x"}) {
		t.Errorf("segment 3: %q %v", post, segs[2].Statements[1].Args)
	}
}

func TestBackfillLinkAndChangeField(t *testing.T) {
	start := `{"auth": {"user": {"email": "email", "nick": {"type": "string", "nullable": true}}, "team": {}}}`
	segs := plan(t, start, `[
		{"kind": "add_field", "domain": "auth", "model": "user", "name": "team", "definition": {"type": "link", "to": "team"}, "index": 2, "backfill": "0190a0f0-0000-7000-8000-000000000000"},
		{"kind": "change_field", "domain": "auth", "model": "user", "name": "nick", "from": {"type": "string", "nullable": true}, "to": "string", "backfill": "anon"}]`)
	sql := sqlplan.Text(segs)
	inOrder(t, sql,
		`ALTER TABLE "auth_user" ADD COLUMN "team_id" scalars.uuid_v7;`,
		`ADD CONSTRAINT "auth_user_team_id_fkey" FOREIGN KEY ("team_id") REFERENCES "auth_team" ("id") ON DELETE NO ACTION`,
		`-- $1 = "0190a0f0-0000-7000-8000-000000000000"`,
		`UPDATE "auth_user" SET "team_id" = $1::scalars.uuid_v7 WHERE ctid IN (SELECT ctid FROM "auth_user" WHERE "team_id" IS NULL LIMIT 5000)`,
		`ALTER TABLE "auth_user" ALTER COLUMN "team_id" SET NOT NULL`,
		`-- $1 = "anon"`,
		`UPDATE "auth_user" SET "nick" = $1::scalars.string WHERE ctid IN`,
		`ALTER TABLE "auth_user" ALTER COLUMN "nick" SET NOT NULL`)
	if len(segs) != 5 {
		t.Errorf("want 5 segments, got %d", len(segs))
	}
}

func TestRequiredWithoutBackfill(t *testing.T) {
	segs := plan(t, `{"auth": {"user": {"email": "email"}}}`,
		`[{"kind": "add_field", "domain": "auth", "model": "user", "name": "nick", "definition": "string", "index": 1}]`)
	if len(segs) != 1 || sqlplan.Text(segs) != `ALTER TABLE "auth_user" ADD COLUMN "nick" scalars.string NOT NULL;` {
		t.Errorf("got:\n%s", sqlplan.Text(segs))
	}
}

func TestJsonbBackfill(t *testing.T) {
	start := `{"shop": {"address": {"$kind": "embedded", "street": "string"}, "order": {"ship_to": "address", "bill_to": {"type": "address", "nullable": true}}}}`
	segs := plan(t, start, `[{"kind": "add_field", "domain": "shop", "model": "address", "name": "zip", "definition": "string", "index": 1, "backfill": "00000"}]`)
	if len(segs) != 1 || !segs[0].Batched || len(segs[0].Statements) != 2 {
		t.Fatalf("want one batched segment of two updates, got:\n%s", sqlplan.Text(segs))
	}
	st := segs[0].Statements[0]
	want := `UPDATE "shop_order" SET "ship_to" = pg_catalog.jsonb_set("ship_to", '{zip}'::text[], $1::jsonb) WHERE ctid IN (SELECT ctid FROM "shop_order" WHERE "ship_to" IS NOT NULL AND NOT ("ship_to" #> '{zip}'::text[]) IS NOT NULL LIMIT 5000) RETURNING NOT ("ship_to" #> '{zip}'::text[]) IS NOT NULL`
	if st.SQL != want || !reflect.DeepEqual(st.Args, []any{sqlplan.JSONArg(`"00000"`)}) {
		t.Errorf("got %s %v\nwant %s", st.SQL, st.Args, want)
	}
	// Text shows JSON text as it is, not encoded a second time.
	if text := sqlplan.Text(segs); !strings.Contains(text, "-- $1 = \"00000\"\n") {
		t.Errorf("args shown wrong:\n%s", text)
	}
	if !strings.Contains(segs[0].Statements[1].SQL, `SET "bill_to" = pg_catalog.jsonb_set("bill_to", '{zip}'::text[]`) {
		t.Errorf("second embedding: %s", segs[0].Statements[1].SQL)
	}
}

func TestBackfillThroughListRefused(t *testing.T) {
	start := `{"shop": {"address": {"$kind": "embedded", "street": "string"}, "order": {"stops": {"type": "list", "items": "address"}}}}`
	planErr(t, start, `[{"kind": "add_field", "domain": "shop", "model": "address", "name": "zip", "definition": "string", "index": 1, "backfill": "0"}]`, errs.UnsupportedBackfill)
}

func TestStoreJsonbToColumns(t *testing.T) {
	start := `{"shop": {"address": {"$kind": "embedded", "street": "string", "city": {"type": "string", "nullable": true}}, "order": {"ship_to": "address"}}}`
	to := `[{"kind": "set_db", "target": {"level": "field", "domain": "shop", "model": "order", "field": "ship_to"}, "key": "store", "to": "columns"}]`
	sql := sqlplan.Text(plan(t, start, to))
	inOrder(t, sql,
		`ALTER TABLE "shop_order" ADD COLUMN "ship_to_street" scalars.string;`,
		`ALTER TABLE "shop_order" ADD COLUMN "ship_to_city" scalars.string;`,
		`UPDATE "shop_order" SET "ship_to_street" = ("ship_to" #>> '{street}'::text[])::scalars.string, "ship_to_city" = ("ship_to" #>> '{city}'::text[])::scalars.string;`,
		`ALTER TABLE "shop_order" ALTER COLUMN "ship_to_street" SET NOT NULL;`,
		`ALTER TABLE "shop_order" DROP COLUMN "ship_to";`)

	back := `[{"kind": "set_db", "target": {"level": "field", "domain": "shop", "model": "order", "field": "ship_to"}, "key": "store", "from": "columns"}]`
	startCols := strings.Replace(start, `"ship_to": "address"`, `"ship_to": {"type": "address", "$db": {"store": "columns"}}`, 1)
	sql = sqlplan.Text(plan(t, startCols, back))
	inOrder(t, sql,
		`ALTER TABLE "shop_order" ADD COLUMN "ship_to" jsonb CONSTRAINT "shop_order_ship_to_check" CHECK (jsonb_typeof("ship_to") = 'object');`,
		`UPDATE "shop_order" SET "ship_to" = pg_catalog.jsonb_strip_nulls(pg_catalog.jsonb_build_object('street', "ship_to_street", 'city', "ship_to_city"));`,
		`ALTER TABLE "shop_order" ALTER COLUMN "ship_to" SET NOT NULL;`,
		`ALTER TABLE "shop_order" DROP COLUMN "ship_to_street";`,
		`ALTER TABLE "shop_order" DROP COLUMN "ship_to_city";`)
}

func TestListJsonbToArray(t *testing.T) {
	start := `{"shop": {"order": {"tags": {"type": "list", "items": "string"}}}}`
	sql := sqlplan.Text(plan(t, start, `[{"kind": "set_db", "target": {"level": "field", "domain": "shop", "model": "order", "field": "tags"}, "key": "store", "to": "array"}]`))
	want := `ALTER TABLE "shop_order" ALTER COLUMN "tags" TYPE scalars.string[] USING ARRAY(SELECT pg_catalog.jsonb_array_elements_text("tags"))::scalars.string[];`
	if sql != want {
		t.Errorf("got  %s\nwant %s", sql, want)
	}
	startArr := `{"shop": {"order": {"tags": {"type": "list", "items": "string", "$db": {"store": "array"}}}}}`
	sql = sqlplan.Text(plan(t, startArr, `[{"kind": "set_db", "target": {"level": "field", "domain": "shop", "model": "order", "field": "tags"}, "key": "store", "from": "array"}]`))
	if want := `ALTER TABLE "shop_order" ALTER COLUMN "tags" TYPE jsonb USING pg_catalog.to_jsonb("tags");`; sql != want {
		t.Errorf("got  %s\nwant %s", sql, want)
	}
}

const links = `{"shop": {"tag": {}, "order": {"tag": {"type": "link", "to": "tag"}}}}`

func TestManyToJoinTable(t *testing.T) {
	sql := sqlplan.Text(plan(t, links, `[{"kind": "change_field", "domain": "shop", "model": "order", "name": "tag", "from": {"type": "link", "to": "tag"}, "to": {"type": "link", "to": "tag", "many": true}}]`))
	inOrder(t, sql,
		`ALTER TABLE "shop_order" DROP CONSTRAINT "shop_order_tag_id_fkey";`,
		`DROP INDEX "shop_order_tag_id_idx";`,
		`CREATE TABLE "shop_order_tag" (`,
		`INSERT INTO "shop_order_tag" ("order_id", "tag_id") SELECT "id", "tag_id" FROM "shop_order" WHERE "tag_id" IS NOT NULL;`,
		`ALTER TABLE "shop_order" DROP COLUMN "tag_id";`,
		`ALTER TABLE "shop_order_tag" ADD CONSTRAINT "shop_order_tag_order_id_fkey" FOREIGN KEY ("order_id") REFERENCES "shop_order" ("id") ON DELETE CASCADE;`,
		`CREATE INDEX "shop_order_tag_tag_id_idx" ON "shop_order_tag" ("tag_id");`)
}

func TestManyToOneRefused(t *testing.T) {
	start := `{"shop": {"tag": {}, "order": {"tag": {"type": "link", "to": "tag", "many": true}}}}`
	planErr(t, start, `[{"kind": "change_field", "domain": "shop", "model": "order", "name": "tag", "from": {"type": "link", "to": "tag", "many": true}, "to": {"type": "link", "to": "tag"}}]`, errs.UnsupportedChange)
}

func TestReorderNoSQL(t *testing.T) {
	segs := plan(t, v2, `[{"kind": "reorder_fields", "domain": "shop", "model": "order", "from": ["buyer", "ship_to", "status", "total"], "to": ["total", "buyer", "ship_to", "status"]}]`)
	if len(segs) != 0 {
		t.Errorf("want no SQL, got:\n%s", sqlplan.Text(segs))
	}
}

func TestUUIDv7NeedsServer(t *testing.T) {
	segs := plan(t, `{"auth": {"user": {}}}`, `[{"kind": "set_db", "target": {"level": "project"}, "key": "id_default", "to": "uuidv7"}]`)
	if got := sqlplan.Text(segs); got != `ALTER TABLE "auth_user" ALTER COLUMN "id" SET DEFAULT uuidv7();` {
		t.Errorf("got %s", got)
	}
	b := sample(t, "shop-v0-v4")
	for v := 1; v <= 4; v++ {
		p, err := sqlplan.PlanRevision(t.Context(), b, v, false, catalog.Default(), "app_user")
		if err != nil {
			t.Fatal(err)
		}
		if p.NeedsServer != 0 {
			t.Errorf("revision %d needs %d", v, p.NeedsServer)
		}
	}
	// A revision that turns on uuidv7 needs Postgres 18.
	rb := revisionBundle(t, `{"auth": {"user": {}}}`, `[{"kind": "set_db", "target": {"level": "project"}, "key": "id_default", "to": "uuidv7"}]`)
	p, err := sqlplan.PlanRevision(t.Context(), rb, 1, false, catalog.Default(), "app_user")
	if err != nil {
		t.Fatal(err)
	}
	if p.NeedsServer != 180000 {
		t.Errorf("NeedsServer = %d, want 180000", p.NeedsServer)
	}
}

func TestDeterministic(t *testing.T) {
	b := sample(t, "shop-v0-v4")
	for v := 1; v <= 4; v++ {
		p1, _ := sqlplan.PlanRevision(t.Context(), b, v, false, catalog.Default(), "app_user")
		p2, _ := sqlplan.PlanRevision(t.Context(), b, v, false, catalog.Default(), "app_user")
		if sqlplan.Text(p1.Segments) != sqlplan.Text(p2.Segments) {
			t.Errorf("revision %d differs between runs", v)
		}
	}
}

func TestBaselinePlan(t *testing.T) {
	b := sample(t, "shop-checkpoint-v2-v4")
	p, err := sqlplan.PlanRevision(t.Context(), b, 2, false, catalog.Default(), "app_user")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Baseline || p.Version != 2 || p.Checksum != b.Baseline.Checksum {
		t.Errorf("baseline plan: %+v", p)
	}
	if _, err := sqlplan.PlanRevision(t.Context(), b, 2, true, catalog.Default(), "app_user"); err == nil {
		t.Error("rolling back the baseline must be refused")
	}
}

func TestRenameDomainKeepsTablesAndEnums(t *testing.T) {
	start := `{"shop": {"tag": {}, "order": {"tag": {"type": "link", "to": "tag", "many": true}, "status": {"type": "enum", "values": ["a"]}}}}`
	sql := sqlplan.Text(plan(t, start, `[{"kind": "rename_domain", "from": "shop", "to": "store", "rewrites": []}]`))
	inOrder(t, sql,
		`ALTER TABLE "shop_tag" RENAME TO "store_tag"`,
		`ALTER TABLE "shop_order" RENAME TO "store_order"`,
		`ALTER TABLE "shop_order_tag" RENAME TO "store_order_tag"`,
		`ALTER TYPE "shop_order_status" RENAME TO "store_order_status"`)
	if strings.Contains(sql, "DROP") || strings.Contains(sql, "CREATE") {
		t.Errorf("a rename must not drop or create:\n%s", sql)
	}
}

func TestRenameFieldInEmbeddedJsonb(t *testing.T) {
	start := `{"shop": {"geo": {"$kind": "embedded", "lat": "string"}, "address": {"$kind": "embedded", "city": "string", "geo": "geo"}, "order": {"ship_to": "address", "stops": {"type": "list", "items": "address"}}}}`
	sql := sqlplan.Text(plan(t, start, `[{"kind": "rename_field", "domain": "shop", "model": "address", "from": "city", "to": "town", "rewrites": []}]`))
	want := `UPDATE "shop_order" SET "ship_to" = ("ship_to" - 'city') || pg_catalog.jsonb_build_object('town', "ship_to" -> 'city') WHERE "ship_to" ? 'city';`
	if sql != want {
		t.Errorf("top level:\ngot  %s\nwant %s", sql, want)
	}
	sql = sqlplan.Text(plan(t, start, `[{"kind": "rename_field", "domain": "shop", "model": "geo", "from": "lat", "to": "latitude", "rewrites": []}]`))
	want = `UPDATE "shop_order" SET "ship_to" = pg_catalog.jsonb_set("ship_to" #- '{geo,lat}'::text[], '{geo,latitude}'::text[], "ship_to" #> '{geo,lat}'::text[]) WHERE "ship_to" #> '{geo,lat}'::text[] IS NOT NULL;`
	if sql != want {
		t.Errorf("nested:\ngot  %s\nwant %s", sql, want)
	}
}

func TestEnumValueAddedOwnSegment(t *testing.T) {
	segs := plan(t, `{"shop": {"order": {"status": {"type": "enum", "values": ["new"]}}}}`, `[
		{"kind": "change_field", "domain": "shop", "model": "order", "name": "status", "from": {"type": "enum", "values": ["new"]}, "to": {"type": "enum", "values": ["new", "paid"]}},
		{"kind": "add_field", "domain": "shop", "model": "order", "name": "note", "definition": "string", "index": 1}]`)
	if len(segs) != 2 || len(segs[0].Statements) != 1 || segs[0].Statements[0].SQL != `ALTER TYPE "shop_order_status" ADD VALUE IF NOT EXISTS 'paid'` {
		t.Fatalf("want ADD VALUE alone in the first segment, got:\n%s", sqlplan.Text(segs))
	}
	if !strings.HasPrefix(segs[1].Statements[0].SQL, `ALTER TABLE "shop_order" ADD COLUMN "note"`) {
		t.Errorf("second segment: %s", segs[1].Statements[0].SQL)
	}
}

// The planner's own destructive flag agrees with Studio's risk marks on
// every sample revision, both ways; a store move (jsonb to columns) drops a
// column but loses nothing.
func TestDestructiveMatchesMarks(t *testing.T) {
	for _, name := range []string{"shop-v0-v4", "shop-v2-v4", "shop-checkpoint-v2-v4"} {
		b := sample(t, name)
		for _, r := range b.Revisions {
			for _, down := range []bool{false, true} {
				p, err := sqlplan.PlanRevision(t.Context(), b, r.Version, down, catalog.Default(), "app_user")
				if err != nil {
					t.Fatal(err)
				}
				if p.Destructive != r.Destructive(down) {
					t.Errorf("%s revision %d down=%v: plan says %v, marks say %v", name, r.Version, down, p.Destructive, r.Destructive(down))
				}
			}
		}
	}
}

func TestDestructivePlans(t *testing.T) {
	b := sample(t, "shop-v0-v4")
	p, err := sqlplan.PlanRevision(t.Context(), b, 1, false, catalog.Default(), "app_user")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sqlplan.Text(p.Segments), `DROP COLUMN "ship_to"`) || p.Destructive {
		t.Errorf("a store move is not destructive: %v\n%s", p.Destructive, sqlplan.Text(p.Segments))
	}
}

// Only what has data from before the revision can be lost. A column a move
// filled from an old one has it too, although the revision added it.
func TestDestructiveNeedsOldData(t *testing.T) {
	field := func(kind, model, name, def string) string {
		return fmt.Sprintf(`{"kind": %q, "domain": "a", "model": %q, "name": %q, "definition": %s, "index": 0}`, kind, model, name, def)
	}
	change := func(model, name, from, to string) string {
		return fmt.Sprintf(`{"kind": "change_field", "domain": "a", "model": %q, "name": %q, "from": %s, "to": %s}`, model, name, from, to)
	}
	model := func(kind, name string) string {
		return fmt.Sprintf(`{"kind": %q, "domain": "a", "name": %q, "definition": {"x": "text"}, "index": 0}`, kind, name)
	}
	rename := func(kind, rest string) string {
		return fmt.Sprintf(`{"kind": %q, "domain": "a", %s, "rewrites": []}`, kind, rest)
	}
	jsonb, columns := `{"type": "v", "nullable": true}`, `{"type": "v", "nullable": true, "$db": {"store": "columns"}}`
	link, many := `{"type": "link", "to": "o", "nullable": true}`, `{"type": "link", "to": "o", "many": true}`
	enum := `{"type": "enum", "values": ["p", "q"], "nullable": true}`
	null := func(typ string) string { return fmt.Sprintf(`{"type": %q, "nullable": true}`, typ) }
	for name, c := range map[string]struct {
		steps []string
		want  bool
	}{
		"change a new column":               {[]string{field("add_field", "m", "n", null("text")), change("m", "n", null("text"), null("slug"))}, false},
		"drop a new column":                 {[]string{field("add_field", "m", "n", null("text")), field("remove_field", "m", "n", null("text"))}, false},
		"change a column of a new model":    {[]string{model("add_model", "k"), change("k", "x", `"text"`, `"slug"`)}, false},
		"drop a new model":                  {[]string{model("add_model", "k"), model("remove_model", "k")}, false},
		"change a renamed new column":       {[]string{field("add_field", "m", "n", null("text")), rename("rename_field", `"model": "m", "from": "n", "to": "r"`), change("m", "r", null("text"), null("slug"))}, false},
		"drop a new enum":                   {[]string{field("add_field", "m", "n", enum), field("remove_field", "m", "n", enum)}, false},
		"change an old column":              {[]string{change("m", "x", `"text"`, `"slug"`)}, true},
		"change a renamed old column":       {[]string{rename("rename_field", `"model": "m", "from": "x", "to": "r"`), change("m", "r", `"text"`, `"slug"`)}, true},
		"change a column of a renamed one":  {[]string{rename("rename_model", `"from": "m", "to": "k"`), change("k", "x", `"text"`, `"slug"`)}, true},
		"drop an old column":                {[]string{field("remove_field", "m", "x", `"text"`)}, true},
		"drop an old enum":                  {[]string{field("remove_field", "m", "e", enum)}, true},
		"drop an old model":                 {[]string{model("remove_model", "m2")}, true},
		"drop an old column, add it, drop":  {[]string{field("remove_field", "m", "x", `"text"`), field("add_field", "m", "x", null("text")), field("remove_field", "m", "x", null("text"))}, true},
		"move":                              {[]string{change("m", "j", jsonb, columns)}, false},
		"move, then drop":                   {[]string{change("m", "j", jsonb, columns), field("remove_field", "m", "j", columns)}, true},
		"move back and drop":                {[]string{change("m", "j", jsonb, columns), change("m", "j", columns, jsonb), field("remove_field", "m", "j", jsonb)}, true},
		"link to join table":                {[]string{change("m", "l", link, many)}, false},
		"link to join table, then drop":     {[]string{change("m", "l", link, many), field("remove_field", "m", "l", many)}, true},
		"link to join, rename, then drop":   {[]string{change("m", "l", link, many), rename("rename_model", `"from": "m", "to": "k"`), field("remove_field", "k", "l", many)}, true},
		"move a new column, then drop":      {[]string{field("add_field", "m", "n", jsonb), change("m", "n", jsonb, columns), field("remove_field", "m", "n", columns)}, true},
		"new link to join table, then drop": {[]string{field("add_field", "m", "n", link), change("m", "n", link, many), field("remove_field", "m", "n", many)}, true},
	} {
		t.Run(name, func(t *testing.T) {
			b := revisionBundle(t, `{"a": {"v": {"$kind": "embedded", "s": "text"}, "o": {}, "m2": {"x": "text"},
				"m": {"x": "text", "e": `+enum+`, "j": `+jsonb+`, "l": `+link+`}}}`, "["+strings.Join(c.steps, ",")+"]")
			p, err := sqlplan.PlanRevision(t.Context(), b, 1, false, catalog.Default(), "app_user")
			if err != nil {
				t.Fatal(err)
			}
			if p.Destructive != c.want {
				t.Errorf("destructive %t, want %t\n%s", p.Destructive, c.want, sqlplan.Text(p.Segments))
			}
		})
	}
}

func TestBackfillManyLinkRefused(t *testing.T) {
	planErr(t, `{"shop": {"tag": {}, "order": {}}}`,
		`[{"kind": "add_field", "domain": "shop", "model": "order", "name": "tags", "definition": {"type": "link", "to": "tag", "many": true}, "index": 0, "backfill": ["0190a0f0-0000-7000-8000-000000000000"]}]`, errs.UnsupportedBackfill)
}

func TestBackfillValueColumnsFillsNullableLeaves(t *testing.T) {
	start := `{"shop": {"address": {"$kind": "embedded", "street": "string", "city": {"type": "string", "nullable": true}}, "order": {"total": "int"}}}`
	sql := sqlplan.Text(plan(t, start, `[{"kind": "add_field", "domain": "shop", "model": "order", "name": "ship_to", "definition": {"type": "address", "$db": {"store": "columns"}}, "index": 1, "backfill": {"street": "Main", "city": "Lyon"}}]`))
	inOrder(t, sql,
		`ADD COLUMN "ship_to_street" scalars.string;`,
		`ADD COLUMN "ship_to_city" scalars.string;`,
		`-- $1 = "Main"`, `UPDATE "shop_order" SET "ship_to_street" = $1::scalars.string WHERE ctid IN`,
		`-- $1 = "Lyon"`, `UPDATE "shop_order" SET "ship_to_city" = $1::scalars.string WHERE ctid IN`,
		`ALTER TABLE "shop_order" ALTER COLUMN "ship_to_street" SET NOT NULL`)
	if strings.Contains(sql, `"ship_to_city" SET NOT NULL`) {
		t.Errorf("a nullable leaf stays nullable:\n%s", sql)
	}
}

// A rename whose new name another column still holds waits for that one:
// a_c becomes a_b_c only after a_b_c has become a_b_b_c. Same for the checks.
func TestChainedRenamesInOneStep(t *testing.T) {
	start := `{"a": {
		"v": {"$kind": "embedded", "c": {"type": "string", "length": 5}},
		"m": {"a": {"type": "v", "$db": {"store": "columns"}}, "a_b": {"type": "v", "$db": {"store": "columns"}}}
	}}`
	sql := sqlplan.Text(plan(t, start, `[{"kind": "rename_field", "domain": "a", "model": "v", "from": "c", "to": "b_c", "rewrites": []}]`))
	inOrder(t, sql,
		`RENAME COLUMN "a_b_c" TO "a_b_b_c"`,
		`RENAME COLUMN "a_c" TO "a_b_c"`,
		`RENAME CONSTRAINT "a_m_a_b_c_check" TO "a_m_a_b_b_c_check"`,
		`RENAME CONSTRAINT "a_m_a_c_check" TO "a_m_a_b_c_check"`)
}

// revisionBundle is a one-revision bundle from start with the given up steps.
func revisionBundle(t *testing.T, start, steps string) *bundle.Bundle {
	t.Helper()
	return &bundle.Bundle{Base: obj(t, start), Revisions: []*bundle.Revision{{Version: 1, Up: parseSteps(t, steps)}}}
}

// Embedded models that nest several times each multiply; stored as jsonb nothing
// else limits them.
func TestNestedPlacesLimited(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"shop": {"leaf": {"$kind": "embedded", "x": "string"}, "m0": {"$kind": "embedded", "a": "leaf", "b": "leaf"}`)
	for i := 1; i < 30; i++ {
		fmt.Fprintf(&b, `, "m%d": {"$kind": "embedded", "a": "m%d", "b": "m%d"}`, i, i-1, i-1)
	}
	b.WriteString(`, "order": {"v": "m29"}}}`)
	planErr(t, b.String(), `[{"kind": "rename_field", "domain": "shop", "model": "leaf", "from": "x", "to": "y", "rewrites": []}]`, errs.UnsupportedChange)
}

func TestPlainAddsPlannedTogether(t *testing.T) {
	sql := sqlplan.Text(plan(t, `{}`, `[
		{"kind": "add_domain", "name": "app", "contents": {}},
		{"kind": "add_model", "domain": "app", "name": "a", "definition": {}, "index": 0},
		{"kind": "add_field", "domain": "app", "model": "a", "name": "x", "definition": "string", "index": 0},
		{"kind": "add_field", "domain": "app", "model": "a", "name": "y", "definition": "int", "index": 1}]`))
	if strings.Contains(sql, "ALTER TABLE") || strings.Count(sql, "CREATE TABLE") != 1 {
		t.Errorf("want one CREATE TABLE with its columns, got:\n%s", sql)
	}
}

// An error in a run of adds still names its own step, not the run's first or last.
func TestPlainAddsErrorNamesItsStep(t *testing.T) {
	for _, bad := range []string{
		`{"kind": "add_field", "domain": "app", "model": "none", "name": "x", "definition": "string", "index": 0}`,
		`{"kind": "add_field", "domain": "app", "model": "a", "name": "x", "definition": "no_such_type", "index": 0}`,
	} {
		_, err := sqlplan.PlanSteps(obj(t, `{}`), parseSteps(t, `[
			{"kind": "add_domain", "name": "app", "contents": {}},
			{"kind": "add_model", "domain": "app", "name": "a", "definition": {}, "index": 0},
			`+bad+`,
			{"kind": "add_model", "domain": "app", "name": "b", "definition": {}, "index": 1}]`), catalog.Default())
		if err == nil || !strings.Contains(err.Error(), "step 3 (add_field)") {
			t.Errorf("want step 3 (add_field), got %v", err)
		}
	}
}

func TestPlanStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := sqlplan.PlanRevision(ctx, sample(t, "shop-v0-v4"), 1, false, catalog.Default(), "app_user"); !errors.Is(err, context.Canceled) {
		t.Errorf("want context.Canceled, got %v", err)
	}
}

func TestVirtualModelsPlanNothing(t *testing.T) {
	kind := func(from, to string) string {
		return fmt.Sprintf(`{"kind": "set_model_kind", "domain": "a", "model": "m", "from": %q, "to": %q}`, from, to)
	}
	const body = `"s": "string"}, "t": {"x": "string"}}}`
	for name, c := range map[string]struct {
		start, steps       string
		empty, destructive bool
	}{
		"add, change, remove": {`{"a": {"t": {"x": "string"}}}`, `
			{"kind": "add_model", "domain": "a", "name": "v", "definition": {"$kind": "virtual"}, "index": 1},
			{"kind": "add_field", "domain": "a", "model": "v", "name": "x", "definition": "string", "index": 0},
			{"kind": "change_field", "domain": "a", "model": "v", "name": "x", "from": "string", "to": "int"},
			{"kind": "rename_model", "domain": "a", "from": "v", "to": "w", "rewrites": []},
			{"kind": "remove_model", "domain": "a", "name": "w", "definition": {"$kind": "virtual", "x": "int"}, "index": 1}`, true, false},
		"embedded to virtual": {`{"a": {"m": {"$kind": "embedded", ` + body, kind("embedded", "virtual"), true, false},
		"virtual to embedded": {`{"a": {"m": {"$kind": "virtual", ` + body, kind("virtual", "embedded"), true, false},
		"table to virtual":    {`{"a": {"m": {` + body, kind("table", "virtual"), false, true},
		"table to embedded":   {`{"a": {"m": {` + body, kind("table", "embedded"), false, true},
		"virtual to table":    {`{"a": {"m": {"$kind": "virtual", ` + body, kind("virtual", "table"), false, false},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := sqlplan.PlanRevision(t.Context(), revisionBundle(t, c.start, "["+c.steps+"]"), 1, false, catalog.Default(), "app_user")
			if err != nil {
				t.Fatal(err)
			}
			if sql := sqlplan.Text(p.Segments); (sql == "") != c.empty || p.Destructive != c.destructive {
				t.Errorf("destructive %t, SQL:\n%s", p.Destructive, sql)
			}
		})
	}
}

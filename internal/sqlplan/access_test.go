package sqlplan_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/bundle"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/sqlplan"
)

func planOf(t *testing.T, raw []byte, version int, down bool) *sqlplan.RevisionPlan {
	t.Helper()
	b, err := bundle.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	p, err := sqlplan.PlanRevision(t.Context(), b, version, down, catalog.Default(), "app_user")
	if err != nil {
		t.Fatalf("version %d (down %v): %v", version, down, err)
	}
	return p
}

func TestGoldenDesk(t *testing.T) {
	for v := 1; v <= 4; v++ {
		golden(t, "desk-v0-v4", "00"+string(rune('0'+v))+".up.sql", sqlplan.Text(planOf(t, bundletest.Desk(), v, false).Segments))
		if v < 4 {
			golden(t, "desk-v0-v4", "00"+string(rune('0'+v))+".down.sql", sqlplan.Text(planOf(t, bundletest.Desk(), v, true).Segments))
		}
	}
	b, err := bundle.Parse(bundletest.Desk())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlplan.PlanRevision(t.Context(), b, 4, true, catalog.Default(), "app_user"); err == nil || !strings.Contains(err.Error(), string(errs.EnumValueRemoved)) {
		t.Errorf("removing an enum value: %v", err)
	}
}

const smallShop = `[{"kind":"add_domain","name":"d","contents":{
	"a":{"$db":{"unique":["code"]},"code":"string","state":{"type":"enum","values":["on","off"]}},
	"b":{"$db":{"unique":["code"]},"code":"string"},
	"c":{"a":{"type":"link","to":"a","$db":{"on_delete":"cascade"}},"bs":{"type":"link","to":"b","many":true}}}}]`

const dropShop = `[{"kind":"remove_domain","name":"d","contents":{
	"a":{"$db":{"unique":["code"]},"code":"string","state":{"type":"enum","values":["on","off"]}},
	"b":{"$db":{"unique":["code"]},"code":"string"},
	"c":{"a":{"type":"link","to":"a","$db":{"on_delete":"cascade"}},"bs":{"type":"link","to":"b","many":true}}}}]`

func setAccess(target, from, to string) string {
	s := `{"kind":"set_db","target":{` + target + `},"key":"access"`
	if from != "" {
		s += `,"from":"` + from + `"`
	}
	if to != "" {
		s += `,"to":"` + to + `"`
	}
	return s + "}"
}

const project = `"level":"project"`

func TestAccessOnAndOff(t *testing.T) {
	raw := bundletest.Make("p", [2]string{smallShop, dropShop},
		[2]string{"[" + setAccess(project, "", "workspace") + "]", "[" + setAccess(project, "workspace", "") + "]"})
	up := planOf(t, raw, 2, false)
	sql := sqlplan.Text(up.Segments)
	inOrder(t, sql, `ALTER TABLE "d_c" DROP CONSTRAINT "d_c_a_id_fkey"`, `ALTER TABLE "d_a" DROP CONSTRAINT "d_a_pkey"`,
		`ALTER TABLE "d_a" ADD COLUMN "workspace_id" uuid NOT NULL`, `ALTER TABLE "d_a" ALTER COLUMN "workspace_id" SET DEFAULT scalars_api.workspace()`,
		`ALTER COLUMN "state" TYPE text`, `DROP TYPE "d_a_state"`,
		`ALTER TABLE "d_a" ADD CONSTRAINT "d_a_pkey" PRIMARY KEY ("workspace_id", "id")`,
		`ADD CONSTRAINT "d_c_a_id_fkey" FOREIGN KEY ("workspace_id", "a_id") REFERENCES "d_a" ("workspace_id", "id") ON DELETE CASCADE`,
		`ADD CONSTRAINT "d_a__code_key" UNIQUE ("workspace_id", "code")`)
	all := []string{`"d_a"`, `"d_b"`, `"d_c"`, `"d_c_bs"`}
	if !slices.Equal(up.MustBeEmpty, all) {
		t.Errorf("must be empty: %v", up.MustBeEmpty)
	}
	if up.Destructive || len(up.Losses) != 0 || len(up.Duplicates) != 0 {
		t.Errorf("destructive %v, losses %v, duplicates %v: the tables are empty", up.Destructive, up.Losses, up.Duplicates)
	}
	down := planOf(t, raw, 2, true)
	inOrder(t, sqlplan.Text(down.Segments), `CREATE TYPE "d_a_state"`, `DROP CONSTRAINT "d_a_pkey"`, `TYPE "d_a_state"`, `DROP COLUMN "workspace_id"`,
		`ADD CONSTRAINT "d_a_pkey" PRIMARY KEY ("id")`)
	if !slices.Equal(down.MustBeEmpty, all) || down.Destructive || len(down.Losses) != 0 {
		t.Errorf("down: must be empty %v, destructive %v, losses %v", down.MustBeEmpty, down.Destructive, down.Losses)
	}
}

// Every change between two kinds of access asks for an empty table, and only
// that one. A table that the revision makes is empty.
func TestAccessOfAModelChanges(t *testing.T) {
	const b = `"level":"model","domain":"d","model":"b"`
	kinds := []string{"", "shared", "private"}
	noLinks := strings.Replace(smallShop, `,"bs":{"type":"link","to":"b","many":true}`, "", 1)
	for _, from := range kinds {
		for _, to := range kinds {
			if from == to {
				continue
			}
			set := func(from, to string) string {
				if from == to {
					return ""
				}
				return setAccess(b, from, to)
			}
			first := "[" + setAccess(project, "", "workspace") + "," + strings.TrimSuffix(noLinks[1:len(noLinks)-1]+","+set("", from), ",") + "]"
			raw := bundletest.Make("p", [2]string{first, "[]"}, [2]string{"[" + set(from, to) + "]", "[]"})
			if p := planOf(t, raw, 2, false); !slices.Equal(p.MustBeEmpty, []string{`"d_b"`}) {
				t.Errorf("%q to %q: must be empty %v", from, to, p.MustBeEmpty)
			}
			if p := planOf(t, raw, 1, false); len(p.MustBeEmpty) != 0 {
				t.Errorf("a new table must be empty: %v", p.MustBeEmpty)
			}
		}
	}
}

// The name asked for is the one from before the revision.
func TestMustBeEmptyAfterRename(t *testing.T) {
	raw := bundletest.Make("p", [2]string{smallShop, "[]"},
		[2]string{`[{"kind":"rename_domain","from":"d","to":"e","rewrites":[]},` + setAccess(project, "", "workspace") + `]`, "[]"})
	if p := planOf(t, raw, 2, false); !slices.Contains(p.MustBeEmpty, `"d_a"`) || slices.Contains(p.MustBeEmpty, `"e_a"`) {
		t.Errorf("must be empty: %v", p.MustBeEmpty)
	}
}

// A link that becomes many, and a backfilled link, stay in the row's workspace.
func TestAccessMovesAndBackfills(t *testing.T) {
	start := `{"$db":{"access":"workspace"},"d":{"a":{"n":"string"},"c":{"a":{"type":"link","to":"a"}}}}`
	sql := sqlplan.Text(plan(t, start, `[{"kind":"change_field","domain":"d","model":"c","name":"a","from":{"type":"link","to":"a"},"to":{"type":"link","to":"a","many":true}}]`))
	inOrder(t, sql, `INSERT INTO "d_c_a" ("workspace_id", "c_id", "a_id") SELECT "workspace_id", "id", "a_id" FROM "d_c"`)

	raw := bundletest.Make("p",
		[2]string{`[` + setAccess(project, "", "workspace") + `,{"kind":"add_domain","name":"d","contents":{"a":{"n":"string"},"c":{"n":"string"}}}]`, "[]"},
		[2]string{`[{"kind":"add_field","domain":"d","model":"c","name":"a","definition":{"type":"link","to":"a"},"index":1,"backfill":"01890a5d-ac96-774b-bcce-000000000001"}]`, "[]"},
		[2]string{`[{"kind":"add_field","domain":"d","model":"c","name":"u","definition":{"type":"string"},"index":2,"backfill":"x"},
			{"kind":"set_db","target":{"level":"model","domain":"d","model":"c"},"key":"unique","to":["u"]}]`, "[]"})
	p := planOf(t, raw, 2, false)
	if len(p.Probes) != 1 || !strings.Contains(p.Probes[0].Valid, `r."workspace_id" = o."workspace_id"`) {
		t.Errorf("probe: %+v", p.Probes)
	}
	d := planOf(t, raw, 3, false).Duplicates
	if len(d) != 1 || !slices.Equal(d[0].Fields, []string{"u"}) || !strings.Contains(d[0].SQL, `"workspace_id"`) {
		t.Errorf("duplicates: %+v", d)
	}
}

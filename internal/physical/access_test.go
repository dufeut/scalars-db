package physical_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/physical"
)

const ws = physical.WorkspaceKey

func accessFile(extra string) string {
	return `{"$db":{"access":"workspace"},"d":{
		"w":{"$db":{"unique":["name",["name","n"]]},"name":"string","n":"int32"},
		"s":{"$db":{"access":"shared"},"name":"string","state":{"type":"enum","values":["on","off"]}},
		"p":{"$db":{"access":"private"},"name":"string"}` + extra + `}}`
}

func fk(t *testing.T, sc *physical.Schema, tb *physical.Table, name string) string {
	t.Helper()
	for _, k := range tb.ForeignKeys {
		if k.Name == name {
			ref, cols := sc.Target(k)
			return strings.Join(k.Columns, ",") + " -> " + ref + " (" + strings.Join(cols, ", ") + ") " + k.OnDeleteSQL(tb)
		}
	}
	t.Fatalf("%s has no foreign key %s", tb.Key, name)
	return ""
}

func TestAccessTable(t *testing.T) {
	sc := build(t, accessFile(""))
	w := table(t, sc, "d:w")
	eq(t, "workspace column", w.Columns[0], &physical.Column{Key: ws, Name: "workspace_id", Type: "uuid", Default: "scalars_api.workspace()", NotNull: true})
	eq(t, "primary key", w.PrimaryKey, []string{ws, "id"})
	eq(t, "workspace link", fk(t, sc, w, "d_w_workspace_id_fkey"), `$workspace -> "scalars_access"."workspaces" ("id") CASCADE`)
	eq(t, "uniques", w.Uniques, []*physical.Unique{
		{Name: "d_w__name_key", Columns: []string{ws, "name"}},
		{Name: "d_w__name__n_key", Columns: []string{ws, "name", "n"}},
	})
	for key, access := range map[string]string{"d:w": "workspace", "d:s": "shared", "d:p": "private"} {
		tb := table(t, sc, key)
		eq(t, key+" access", tb.Access, access)
		eq(t, key+" model", tb.Model, key)
		if key != "d:w" {
			eq(t, key+" primary key", tb.PrimaryKey, []string{"id"})
		}
	}
	plain := build(t, strings.Replace(accessFile(""), `"$db":{"access":"workspace"},`, "", 1))
	eq(t, "no access", table(t, plain, "d:w").Access, "")
	eq(t, "no access, uniques", plain.Table("d:w").Uniques[1].Name, w.Uniques[1].Name)
}

func TestAccessLinks(t *testing.T) {
	sc := build(t, accessFile(`,"x":{
		"a":{"type":"link","to":"w"},
		"b":{"type":"link","to":"w","nullable":true,"$db":{"on_delete":"set_null"}},
		"c":{"type":"link","to":"s"},
		"o":{"type":"link","to":"w","one":true},
		"m":{"type":"link","to":"w","many":true},
		"ms":{"type":"link","to":"s","many":true},
		"who":{"type":"string","nullable":true,"$db":{"person":"member"}},
		"boss":{"type":"string","$db":{"person":"member","on_delete":"cascade"}}},
	"y":{"$db":{"access":"private"},"ms":{"type":"link","to":"s","many":true}}`))
	x := table(t, sc, "d:x")
	eq(t, "link", fk(t, sc, x, "d_x_a_id_fkey"), `$workspace,a -> "d_w" ("workspace_id", "id") NO ACTION`)
	eq(t, "set null", fk(t, sc, x, "d_x_b_id_fkey"), `$workspace,b -> "d_w" ("workspace_id", "id") SET NULL ("b_id")`)
	eq(t, "shared", fk(t, sc, x, "d_x_c_id_fkey"), `c -> "d_s" ("id") NO ACTION`)
	eq(t, "person", fk(t, sc, x, "d_x_who_fkey"), `$workspace,who -> "scalars_access"."members" ("workspace_id", "user_id") SET NULL ("who")`)
	eq(t, "person, cascade", fk(t, sc, x, "d_x_boss_fkey"), `$workspace,boss -> "scalars_access"."members" ("workspace_id", "user_id") CASCADE`)
	eq(t, "one", x.Uniques, []*physical.Unique{{Name: "d_x_o_id_key", Columns: []string{ws, "o"}}})
	var idx []string
	for _, i := range x.Indexes {
		idx = append(idx, strings.Join(i.Columns, ","))
	}
	eq(t, "indexes", idx, []string{"$workspace,a", "$workspace,b", "c", "$workspace,o", "$workspace,who", "$workspace,boss"})

	m := table(t, sc, "d:x.m")
	eq(t, "join model", m.Model, "d:x")
	eq(t, "join access", m.Access, "workspace")
	eq(t, "join key", m.PrimaryKey, []string{ws, "owner", "target"})
	eq(t, "join columns", []string{m.Columns[0].Name, m.Columns[1].Name, m.Columns[2].Name}, []string{"workspace_id", "x_id", "w_id"})
	eq(t, "join owner", fk(t, sc, m, "d_x_m_x_id_fkey"), `$workspace,owner -> "d_x" ("workspace_id", "id") CASCADE`)
	eq(t, "join target", fk(t, sc, m, "d_x_m_w_id_fkey"), `$workspace,target -> "d_w" ("workspace_id", "id") CASCADE`)
	eq(t, "join index", m.Indexes[0].Columns, []string{ws, "target"})

	ms := table(t, sc, "d:x.ms")
	eq(t, "join to shared", fk(t, sc, ms, "d_x_ms_s_id_fkey"), `target -> "d_s" ("id") CASCADE`)
	eq(t, "join to shared index", ms.Indexes[0].Columns, []string{"target"})
	y := table(t, sc, "d:y.ms")
	eq(t, "private join", y.Access, "private")
	eq(t, "private join key", y.PrimaryKey, []string{"owner", "target"})
}

// Between two steps a link may lead where it can't; it has no foreign key then.
func TestAccessLinkBetweenSteps(t *testing.T) {
	sc := build(t, accessFile(`,"x":{"$db":{"access":"shared"},"a":{"type":"link","to":"w"}}`))
	if x := table(t, sc, "d:x"); len(x.ForeignKeys) != 0 || len(x.Indexes) != 1 {
		t.Errorf("foreign keys %d, indexes %d", len(x.ForeignKeys), len(x.Indexes))
	}
}

func TestAccessEnums(t *testing.T) {
	sc := build(t, accessFile(`,"x":{"state":{"type":"enum","values":["a","it's"]},"copy":"s.state"}`))
	eq(t, "enum types", len(sc.Enums), 0)
	x := table(t, sc, "d:x")
	eq(t, "enum", x.Column("state"), &physical.Column{Key: "state", Name: "state", Type: "text", NotNull: true,
		Check: `"state" = ANY (ARRAY['a', 'it''s'])`, Values: []string{"a", "it's"}})
	eq(t, "copied enum", x.Column("copy").Check, `"copy" = ANY (ARRAY['on', 'off'])`)
}

func TestAccessIDDefault(t *testing.T) {
	sc := build(t, strings.Replace(accessFile(""), `"access":"workspace"`, `"access":"workspace","id_default":"uuidv7"`, 1))
	for _, tb := range sc.Tables {
		eq(t, tb.Key, tb.Column("id").Default, "scalars_api.new_id()")
	}
	if !slices.ContainsFunc(sc.Tables, func(t *physical.Table) bool { return t.Access == "private" }) {
		t.Error("no private table")
	}
}

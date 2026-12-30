package physical_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/physical"
)

func TestDepends(t *testing.T) {
	const others = `"s":{"type":"enum","values":["ok","it's \\ bad"],"nullable":true},"on":{"type":"boolean","nullable":true},"l":{"type":"link","to":"m","nullable":true},`
	field := func(name, db string) string {
		return `{"d":{"m":{` + others + `"` + name + `":{"type":"text","nullable":true,"$db":{` + db + `}}}}}`
	}
	for _, c := range []struct{ name, file, want string }{
		{"required", field("f", `"required_when":{"s":["ok"]}`), `(("s" IN ('ok')) IS NOT TRUE OR "f" IS NOT NULL)`},
		{"only", field("f", `"only_when":{"l":"given"}`), `("f" IS NULL OR ("l_id" IS NOT NULL) IS TRUE)`},
		{"both, a boolean and a quote", field("f", `"required_when":{"s":["it's \\ bad"],"on":[true]},"only_when":{"on":[true,false]}`),
			`(("s" IN (E'it''s \\ bad') AND "on" IN ('true')) IS NOT TRUE OR "f" IS NOT NULL) AND ("f" IS NULL OR ("on" IN ('true', 'false')) IS TRUE)`},
	} {
		deps := table(t, build(t, c.file), "d:m").Depends
		if len(deps) != 1 {
			t.Fatalf("%s: %d checks", c.name, len(deps))
		}
		eq(t, c.name, deps[0].Check, c.want)
		eq(t, c.name, deps[0].Name, "d_m_f_depends")
	}
	long := table(t, build(t, field(strings.Repeat("long", 15), `"only_when":{"l":"given"}`)), "d:m").Depends[0].Name
	if len(long) > 63 || long != physical.DependsName("d_m", strings.Repeat("long", 15)) {
		t.Errorf("a long name: %q", long)
	}
}

func TestDependsWarnings(t *testing.T) {
	deal := func(change, set string) string {
		return `{"$db":{"access":"workspace"},"d":{"deal":{"$db":{"change":{"s":[` + change + `]}},
			"s":{"type":"enum","values":["open","lost"],"$db":{"default":"open","set":"later","moves":{"open":["lost"],"lost":["open"]}}},
			"reason":{"type":"text","nullable":true,"$db":{` + set + `"required_when":{"s":["lost"]},"only_when":{"s":["lost"]}}}}}}`
	}
	needs := `d:deal.reason: "s" from "open" to "lost" needs it, but `
	empty := `d:deal.reason: "s" from "lost" to "open" needs it empty, but `
	for _, c := range []struct {
		name, file string
		want       []string
	}{
		{"both are open", deal(`"open","lost"`, ""), nil},
		{"lost is locked", deal(`"open"`, ""), []string{empty + `"change" locks the row while it is "lost"`}},
		{"open is locked", deal(`"lost"`, ""), []string{needs + `"change" locks the row while it is "open", so it must be there before`}},
		{"given once", deal(`"open","lost"`, `"set":"once",`), []string{needs + `it is given only with a new row, so it must be there before`, empty + `it is given only with a new row`}},
	} {
		if got := build(t, c.file).Warnings(); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n%q\nwant\n%q", c.name, got, c.want)
		}
	}
}

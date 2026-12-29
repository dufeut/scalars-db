package attack

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/physical"
)

func linked(key, to string, required bool) *physical.Table {
	return &physical.Table{Key: key, Columns: []*physical.Column{{Key: "id"}, {Key: "up", NotNull: required}},
		ForeignKeys: []*physical.ForeignKey{{Columns: []string{"up"}, RefTable: to}}}
}

func TestOrder(t *testing.T) {
	keys := func(ts []*physical.Table) (out []string) {
		for _, t := range ts {
			out = append(out, t.Key)
		}
		return out
	}
	alone := &physical.Table{Key: "c"}
	got, err := order(&physical.Schema{Tables: []*physical.Table{linked("a", "b", true), linked("b", "c", true), alone}})
	if err != nil || !slices.Equal(keys(got), []string{"c", "b", "a"}) {
		t.Errorf("a chain: %v, %v", keys(got), err)
	}
	got, err = order(&physical.Schema{Tables: []*physical.Table{linked("a", "b", true), linked("b", "a", false), linked("s", "s", true)}})
	if err != nil || !slices.Equal(keys(got), []string{"s", "b", "a"}) {
		t.Errorf("a circle with a link that may be empty: %v, %v", keys(got), err)
	}
	_, err = order(&physical.Schema{Tables: []*physical.Table{linked("a", "b", true), linked("b", "a", true)}})
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != errs.AttackNeedsSample || !strings.Contains(e.Message, "a.up") {
		t.Errorf("a circle of required links: %v", err)
	}
}

func TestCandidates(t *testing.T) {
	cat := catalog.Default()
	has := func(c *physical.Column, first, also string) {
		t.Helper()
		got := candidates(cat, c)
		if len(got) == 0 || got[0] != first || !slices.Contains(got, also) {
			t.Errorf("%s: %q", c.Type, got)
		}
	}
	has(&physical.Column{Type: "scalars.country"}, "US", "DE")
	has(&physical.Column{Type: "text", Values: []string{"open"}}, "open", "US")
	has(&physical.Column{Type: "scalars.string", Check: `char_length("x") <= 3`}, "hello", "aaa")
	has(&physical.Column{Type: "scalars.binary"}, "SGVsbG8gd29ybGQ=", `\x48656c6c6f20776f726c64`)
	has(&physical.Column{Type: "scalars.int32[]"}, "{}", "{}")
	has(&physical.Column{Type: "numeric(3, 2)"}, "1234.56", "-0.01")
	fits := func(c *physical.Column, want string) {
		t.Helper()
		if got := candidates(cat, c); !slices.Contains(got, want) {
			t.Errorf("%s with %s: no %q in %q", c.Type, c.Check, want, got)
		}
	}
	fits(&physical.Column{Type: "scalars.int32", Check: `("n" > '1000'::integer) AND ("n" < '1002'::integer)`}, "1001")
	fits(&physical.Column{Type: "numeric(5, 2)", Check: `("n" > '-1'::numeric) AND ("n" < '-0.98'::numeric)`}, "-0.99")
	fits(&physical.Column{Type: "scalars.int64", Check: `"n" > '9007199254740992'::bigint`}, "9007199254740993")
	fits(&physical.Column{Type: "scalars.float64", Check: `"n" >= '1e+21'::double precision`}, "1e+21")
	fits(&physical.Column{Type: "jsonb", Check: `CASE WHEN jsonb_typeof("t") <> 'array' THEN false ELSE jsonb_array_length("t") >= 2 END`}, "[1,1]")
	fits(&physical.Column{Type: "scalars.object", Check: `scalars.count_keys("t") >= 2`}, `{"k1":1,"k2":1}`)
	fits(&physical.Column{Type: "scalars.int32[]", Check: `cardinality("t") >= 2`}, `{"42","42"}`)
}

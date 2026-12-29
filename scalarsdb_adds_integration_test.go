//go:build integration

package scalarsdb_test

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/sqlplan"
	"github.com/dufeut/scalars-db/internal/testdb"
)

// addSteps is a random run of plain adds to the domain "app", which starts
// with the entity m0 and the embedded model v0. Each is valid after the last.
func addSteps(r *rand.Rand, n int) string {
	entities, values := []string{"m0"}, []string{"v0"}
	count := map[string]int{"m0": 1, "v0": 1}
	pick := func(l []string) string { return l[r.Intn(len(l))] }
	field := func(entity bool) string {
		defs := []string{`"string"`, `"int32"`, `{"type":"email","nullable":true}`, `{"type":"enum","values":["a","b"]}`,
			`{"type":"string","max":9}`, `{"type":"array","items":"string","max":9}`}
		if entity {
			defs = append(defs,
				fmt.Sprintf(`{"type":"link","to":%q}`, pick(entities)),
				fmt.Sprintf(`{"type":"link","to":%q,"many":true}`, pick(entities)),
				fmt.Sprintf(`{"type":%q}`, pick(values)),
				fmt.Sprintf(`{"type":%q,"$db":{"store":"columns"}}`, pick(values)))
		}
		return pick(defs)
	}
	var out []string
	for i := 1; i <= n; i++ {
		switch k := r.Intn(8); k {
		case 0, 1:
			name, def, list := fmt.Sprintf("m%d", i), `{"f0":`+field(true)+`}`, &entities
			if k == 1 {
				name, def, list = fmt.Sprintf("v%d", i), `{"$kind":"embedded","f0":`+field(false)+`}`, &values
			}
			out = append(out, fmt.Sprintf(`{"kind":"add_model","domain":"app","name":%q,"definition":%s,"index":0}`, name, def))
			*list = append(*list, name)
			count[name] = 1
		default:
			entity := r.Intn(4) > 0
			m := pick(values)
			if entity {
				m = pick(entities)
			}
			out = append(out, fmt.Sprintf(`{"kind":"add_field","domain":"app","model":%q,"name":"f%d","definition":%s,"index":%d}`, m, i, field(entity), r.Intn(count[m]+1)))
			count[m]++
		}
	}
	return "[" + strings.Join(out, ",") + "]"
}

// Plain adds are planned together: the database must end as it does when each
// is planned alone, names included.
func TestAddsTogetherMatchOneByOne(t *testing.T) {
	const start = `{"app":{"v0":{"$kind":"embedded","s":"string"},"m0":{"a":{"type":"v0","$db":{"store":"columns"}}}}}`
	run := func(t *testing.T, stmts []sqlplan.Segment, base []sqlplan.Segment) string {
		p := testdb.New(t, url16)
		exec(t, p, catalog.SQL())
		for _, seg := range append(append([]sqlplan.Segment{}, base...), stmts...) {
			for _, st := range seg.Statements {
				if _, err := p.Exec(context.Background(), st.SQL); err != nil {
					t.Fatalf("%v\n%s", err, st.SQL)
				}
			}
		}
		return shape(t, p)
	}
	for seed := range int64(16) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			cat := catalog.Default()
			text := addSteps(rand.New(rand.NewSource(seed)), 14)
			v, err := jsonx.Decode([]byte(text))
			if err != nil {
				t.Fatal(err)
			}
			var steps []models.Step
			for _, e := range v.([]any) {
				s, err := models.ParseStep(e.(*jsonx.Object))
				if err != nil {
					t.Fatal(err)
				}
				steps = append(steps, s)
			}
			sv, err := jsonx.Decode([]byte(start))
			if err != nil {
				t.Fatal(err)
			}
			state := sv.(*jsonx.Object)
			base, err := sqlplan.PlanBase(state, cat)
			if err != nil {
				t.Fatal(err)
			}
			together, err := sqlplan.PlanSteps(state, steps, cat)
			if err != nil {
				t.Fatalf("%v\n%s", err, text)
			}
			if len(together) != 1 {
				t.Errorf("want one segment, got %d", len(together))
			}
			var alone []sqlplan.Segment
			for _, s := range steps {
				segs, err := sqlplan.PlanSteps(state, []models.Step{s}, cat)
				if err != nil {
					t.Fatalf("%v\n%s", err, text)
				}
				alone = append(alone, segs...)
				if state, err = models.ApplyStep(state, s); err != nil {
					t.Fatal(err)
				}
			}
			if a, b := run(t, together, base), run(t, alone, base); a != b {
				t.Errorf("steps %s\n-- together\n%s\n-- one by one\n%s", text, a, b)
			}
		})
	}
}

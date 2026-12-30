package sqlplan_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/sqlplan"
)

func enumOf(values string) string { return `{"type":"enum","values":[` + values + `]}` }

const inWorkspace = `"$db":{"access":"workspace"},`

// With access rules an enum is text with a check, which the shorter one replaces.
func TestTextEnumLosesValues(t *testing.T) {
	const abc, a = `"a","b","c"`, `"a"`
	to := func(from, to string) string { return changeField("s", enumOf(from), enumOf(to), "") }
	start := `{` + inWorkspace + `"d":{"m":{"s":` + enumOf(abc) + `}}}`

	p := revision(t, start, "["+to(abc, a)+"]")
	if sql := sqlplan.Text(p.Segments); sql != `ALTER TABLE "d_m" DROP CONSTRAINT "d_m_s_check";`+"\n"+`ALTER TABLE "d_m" ADD CONSTRAINT "d_m_s_check" CHECK ("s" = ANY (ARRAY['a']));` {
		t.Errorf("got:\n%s", sql)
	}
	if len(p.Outside) != 1 || !reflect.DeepEqual(p.Outside[0].Gone, []string{"b", "c"}) || p.Destructive {
		t.Errorf("destructive %v, %+v", p.Destructive, p.Outside)
	}
	p = revision(t, start, "["+to(abc, `"a","c","d"`)+"]")
	if len(p.Outside) != 1 || !reflect.DeepEqual(p.Outside[0].Gone, []string{"b"}) {
		t.Errorf("one goes and one comes: %+v", p.Outside)
	}
	p = revision(t, start, "["+to(abc, a)+","+to(a, abc)+"]")
	if len(p.Outside) != 1 || len(p.Outside[0].Gone) != 0 || !strings.Contains(p.Outside[0].SQL, "'b'") {
		t.Errorf("out and back: %+v", p.Outside)
	}
	// Values the field has only in between are no values that go.
	p = revision(t, start, "["+to(abc, `"a","b","c","d"`)+","+to(`"a","b","c","d"`, `"b","c"`)+"]")
	if len(p.Outside) != 1 || !reflect.DeepEqual(p.Outside[0].Gone, []string{"a"}) {
		t.Errorf("in between: %+v", p.Outside)
	}
	// A limit on what was no enum is still a limit.
	p = revision(t, `{`+inWorkspace+`"d":{"m":{"s":"string"}}}`, "["+changeField("s", `"string"`, enumOf(a), "")+"]")
	if len(p.Outside) != 1 || p.Outside[0].Gone != nil {
		t.Errorf("a text: %+v", p.Outside)
	}
}

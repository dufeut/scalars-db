package physical_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestWarnings(t *testing.T) {
	const fields = `{"order":"int32","limit":"int32","not":"int32","name":"string"}`
	const order = "app:word.order: PostgREST takes order=... as its own, so filter by it with and=(order.eq.x)"
	const limit = "app:word.limit: PostgREST takes limit=... as its own, so filter by it with and=(limit.eq.x); a change or delete with limit=... alone reaches every row of the workspace"
	const schemas = "each domain has a schema of its own: PostgREST reads one for each request, and follows no links from one to another"
	for _, c := range []struct {
		name, file string
		want       []string
	}{
		{"no access rules", `{"app":{"word":` + fields + `}}`, nil},
		{"members", `{"$db":{"access":"workspace"},"app":{"word":` + fields + `}}`, []string{order, limit}},
		{"private", `{"$db":{"access":"workspace"},"app":{"word":{"$db":{"access":"private"},` + fields[1:] + `}}`, nil},
		{"shared, which nobody changes", `{"$db":{"access":"workspace"},"app":{"word":{"$db":{"access":"shared"},"limit":"int32"}}}`, []string{limit[:len(limit)-len("; a change or delete with limit=... alone reaches every row of the workspace")]}},
		{"schemas", `{"$db":{"access":"workspace","tables":"schema"},"app":{"word":{"name":"string"}}}`, []string{schemas}},
		{"one word more", `{"$db":{"access":"workspace"},"app":{"word":{"limits":"int32","orders":"int32"}}}`, nil},
	} {
		if got := build(t, c.file).Warnings(); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n%q\nwant\n%q", c.name, got, c.want)
		}
	}
}

func TestStatusWarnings(t *testing.T) {
	const (
		expense = `"expense":{"status":{"type":"enum","values":["draft","submitted","approved","rejected","it's \\ old"],
			"$db":{"set":"later"%s,"moves":{"draft":["submitted"],"submitted":["draft"],"rejected":["draft"]}}}}`
		decision = `"decision":{"$db":{"add":{"expense.status":["submitted"]},"then":{"expense.status":"decision"}},
			"expense":{"type":"link","to":"expense","$db":{"set":"once"}},"decision":{"type":"enum","values":["approved","rejected"],"$db":{"set":"once"}}}`
		inspection = `"inspection":{"$db":{"change":{"status":["draft"]}},"status":{"type":"enum","values":["draft","finished"],
			"$db":{"default":"draft","set":"later","moves":{"draft":["finished"]},"needs":{"finished":{"answer.result":["ok"]}}}}},
			"answer":{"$db":{"add":{"inspection.status":["draft"]},"change":{"inspection.status":["draft"]}},"inspection":{"type":"link","to":"inspection"},
			"result":{"type":"enum","values":["ok","problem"],"nullable":true}}`
	)
	leads := func(status string) string { return fmt.Sprintf("expenses:expense.status: nothing leads to %q", status) }
	old := `it's \ old`
	with := func(first string, more ...string) string {
		return `{"$db":{"access":"workspace"},"expenses":{` + strings.Join(append([]string{fmt.Sprintf(expense, first)}, more...), ",") + `}}`
	}
	for _, c := range []struct {
		name, file string
		want       []string
	}{
		{"the design's inspections", `{"$db":{"access":"workspace"},"d":{` + inspection + `}}`, nil},
		{"a value that nothing gives", with(`,"default":"draft"`, decision), []string{leads(old)}},
		{"a default does", with(`,"default":"it's \\ old"`, decision), nil},
		{"no then", with(`,"default":"draft"`), []string{leads("approved"), leads("rejected"), leads(old)}},
		{"no moves", `{"$db":{"access":"workspace"},"d":{"m":{"s":{"type":"enum","values":["a","b"],"$db":{"default":"a","set":"later"}}}}}`, nil},
	} {
		if got := build(t, c.file).Warnings(); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n%q\nwant\n%q", c.name, got, c.want)
		}
	}
}

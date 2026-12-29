package physical_test

import (
	"slices"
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

package physical

import (
	"fmt"

	"github.com/dufeut/scalars-db/internal/models"
)

// Words that PostgREST takes for itself in an address. With the first ones a
// filter is refused, with the others it is left out without a word. Tried with
// 18.0 by TestHTTPNamesOfItsOwn.
var (
	refusedAsFilter = map[string]bool{"order": true, "select": true, "and": true, "or": true}
	ignoredAsFilter = map[string]bool{"limit": true, "offset": true, "columns": true, "on_conflict": true}
)

// Warnings are about what an API over these tables can't do as one may expect,
// and about a status that no row gets through it.
// Without access rules there are none, as nothing says that there is an API.
func (s *Schema) Warnings() []string {
	var out []string
	shown := false
	for _, t := range s.Tables {
		if t.Access != models.AccessWorkspace && t.Access != models.AccessShared {
			continue
		}
		shown = true
		for _, c := range t.Columns {
			n := c.Name
			if !refusedAsFilter[n] && !ignoredAsFilter[n] {
				continue
			}
			w := fmt.Sprintf("%s.%s: PostgREST takes %s=... as its own, so filter by it with and=(%s.eq.x)", t.Key, c.Key, n, n)
			if ignoredAsFilter[n] && t.Access == models.AccessWorkspace {
				w += fmt.Sprintf("; a change or delete with %s=... alone reaches every row of the workspace", n)
			}
			out = append(out, w)
		}
		out = append(out, s.unreached(t)...)
	}
	if len(s.Schemas) > 0 && shown {
		out = append(out, "each domain has a schema of its own: PostgREST reads one for each request, and follows no links from one to another")
	}
	return out
}

// unreached warns of each status of t that has moves, and that no default, move
// or then leads to.
func (s *Schema) unreached(t *Table) []string {
	if t.Status == nil {
		return nil
	}
	var out []string
	for _, c := range t.Columns {
		moves := t.Status.Moves[c.Key]
		if moves == nil {
			continue
		}
		led := map[string]bool{}
		for _, to := range moves {
			for _, v := range to {
				led[v] = true
			}
		}
		for _, o := range s.Tables {
			if o.Status == nil || o.Status.Then == nil || o.Status.Then.Status != c.Key {
				continue
			}
			for _, fk := range o.ForeignKeys {
				if fk.Columns[len(fk.Columns)-1] == o.Status.Then.Link && fk.RefTable == t.Key {
					for _, v := range o.Column(o.Status.Then.From).Values {
						led[v] = true
					}
				}
			}
		}
		for _, v := range c.Values {
			if !led[v] && c.First != firstSQL(nil, v) {
				out = append(out, fmt.Sprintf("%s.%s: nothing leads to %q", t.Key, c.Key, v))
			}
		}
	}
	return out
}

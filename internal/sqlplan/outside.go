package sqlplan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/physical"
)

// Outside counts the rows whose value would break a check that a revision
// brings, such as a limit. Like Duplicates it is asked before the revision
// changes anything.
type Outside struct {
	Model string // "domain:model"
	Field string // "shipping.city" inside an embedded model kept as columns
	// SQL gives one number. It only reads, and names tables and columns as
	// they are before the revision.
	SQL  string
	Args []any
	// Gone are the values that the revision takes out of an enum, in their old
	// order: then what is counted is the rows that have one. nil for a limit.
	Gone []string

	check *first // the check, when the revision writes it: rows are not judged by one that is over
}

// outside adds the counts for the checks of a step that are new or changed, or
// whose column gets another type. The value of a new column is probed, unless
// it comes from other columns.
func (d *differ) outside() {
	for _, at := range d.a.Tables {
		bt, o := d.b.Table(at.Key), d.p.origins[at.Key]
		if bt == nil || o == nil {
			continue
		}
		for _, ac := range at.Columns {
			bc := bt.Column(ac.Key)
			f := d.p.checks[colKey{at.Key, ac.Key}]
			if ac.Check == "" || bc == nil && f == nil || bc != nil && normCheck(bc) == normCheck(ac) && bc.Type == ac.Type {
				continue
			}
			v, _ := d.valueOf(at, ac.Key)
			if v.never {
				continue // an empty value breaks no check
			}
			sql := v.sql
			for i := range v.args {
				sql = strings.Replace(sql, argMark, fmt.Sprintf("$%d", i+1), 1)
			}
			d.p.outside = append(d.p.outside, Outside{Model: at.Key, Field: ac.Key, Args: v.args, Gone: d.p.gone(at, ac), check: f,
				SQL: fmt.Sprintf("SELECT count(*) FROM (SELECT %s AS %s FROM %s) v WHERE (%s) IS FALSE", sql, physical.Quote(ac.Name), o.name, ac.Check)})
		}
	}
}

// gone are the values that column c of t, an enum now and before the revision,
// had then and hasn't now.
func (p *planner) gone(t *physical.Table, c *physical.Column) (out []string) {
	oc := p.firstOf(t, c)
	if oc == nil || c.Values == nil {
		return nil
	}
	for _, v := range oc.Values {
		if !slices.Contains(c.Values, v) {
			out = append(out, v)
		}
	}
	return out
}

package sqlplan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/physical"
)

// Duplicates counts the values, or combinations of values, that more than one
// row would have in fields that a revision leaves unique. It is asked before
// the revision changes anything: a backfill is committed in batches, so
// finding out at the constraint would leave the revision partial.
type Duplicates struct {
	Model  string   // "domain:model"
	Fields []string // the unique entry, in its order
	// SQL gives one number. It only reads, and names tables and columns as
	// they are before the revision.
	SQL  string
	Args []any
}

// argMark stands for the next argument in value.sql.
const argMark = "\x00"

// value is what a column holds at some point of a revision, as SQL on its
// table as it was before. never: nothing, in every row.
type value struct {
	sql   string
	args  []any
	never bool
}

func (d *differ) valueOf(t *physical.Table, key string) (value, bool) {
	o := d.p.origins[t.Key]
	if o == nil {
		return value{}, false
	}
	if v, ok := o.vals[key]; ok {
		return v, true
	}
	return value{never: true}, true // added by the revision, and not filled
}

func (d *differ) setValue(t *physical.Table, key string, v value) {
	if o := d.p.origins[t.Key]; o != nil {
		o.vals[key] = v
		d.touched[fkKey(t.Key, key)] = true
	}
}

// convert follows a change of type.
func (d *differ) convert(t *physical.Table, bc, ac *physical.Column) {
	v, ok := d.valueOf(t, ac.Key)
	if !ok || v.never {
		return
	}
	if ac.Enum != "" { // its type may not exist yet; as text the same values are equal
		text := *ac
		text.Enum, text.Type = "", "text"
		ac = &text
	}
	v.sql = convertSQL("("+v.sql+")", bc, ac)
	d.setValue(t, ac.Key, v)
}

// changedInside follows a change of what a jsonb column holds: change gives,
// for a column, its new value and the rows that get it. args are those of the
// new value.
func (d *differ) changedInside(t *physical.Table, key string, change func(c string) (to, where string), args ...any) {
	v, ok := d.valueOf(t, key)
	if !ok || v.never {
		return
	}
	to, where := change("j")
	d.setValue(t, key, value{
		sql:  "(SELECT CASE WHEN " + where + " THEN " + to + " ELSE j END FROM (SELECT " + v.sql + " AS j) j)",
		args: append(append([]any{}, args...), v.args...),
	})
}

// movedInto follows a value that moves from one column to others, or back.
func (d *differ) movedInto(bt, at *physical.Table, ac *physical.Column) {
	var args []any
	never := true
	as := *ac
	if ac.Enum != "" { // see convert
		as.Enum, as.Type = "", "text"
	}
	expr := moveInto(bt, at, &as, func(c *physical.Column) string {
		o := d.from[at.Key]
		if o == nil {
			return "NULL"
		}
		v, ok := o.vals[c.Key]
		if !ok || v.never {
			return "NULL::" + c.Type
		}
		never = false
		args = append(args, v.args...)
		return "(" + v.sql + ")"
	})
	if !never {
		d.setValue(at, ac.Key, value{sql: expr, args: args})
	}
}

// filled follows a backfill, whose value is written expr with arg as $1.
func (d *differ) filled(f fill, expr string, arg any) {
	v, ok := d.valueOf(f.t, f.c.Key)
	if !ok {
		return
	}
	expr = strings.Replace(expr, "$1", argMark, 1)
	if f.c.Enum != "" {
		expr = argMark + "::text"
		if !v.never {
			v.sql = "(" + v.sql + ")::text"
		}
	}
	if v.never {
		v = value{sql: expr, args: []any{arg}}
	} else {
		v = value{sql: "COALESCE(" + v.sql + ", " + expr + ")", args: append(append([]any{}, v.args...), arg)}
	}
	d.setValue(f.t, f.c.Key, v)
}

// duplicates adds the checks for the uniques of tables from before the
// revision that are new, or that have a column whose values the step changes.
func (d *differ) duplicates() {
	for _, at := range d.a.Tables {
		bt, o := d.b.Table(at.Key), d.p.origins[at.Key]
		if bt == nil || o == nil {
			continue
		}
		for _, u := range at.Uniques {
			ask := findUnique(bt, u.Columns) == nil
			for _, k := range u.Columns {
				ask = ask || d.touched[fkKey(at.Key, k)]
			}
			if ask {
				d.askDuplicates(at, o, u)
			}
		}
	}
}

func (d *differ) askDuplicates(t *physical.Table, o *origin, u *physical.Unique) {
	var vals, names, given []string
	var args []any
	for i, k := range u.Columns {
		v, _ := d.valueOf(t, k)
		if v.never {
			return // rows with an empty value never clash
		}
		sql := v.sql
		for _, a := range v.args {
			args = append(args, a)
			sql = strings.Replace(sql, argMark, fmt.Sprintf("$%d", len(args)), 1)
		}
		c := fmt.Sprintf("c%d", i+1)
		vals, names, given = append(vals, sql+" AS "+c), append(names, c), append(given, c+" IS NOT NULL")
	}
	d.p.duplicates = append(d.p.duplicates, Duplicates{Model: t.Key, Fields: slices.DeleteFunc(slices.Clone(u.Columns), func(k string) bool { return k == physical.WorkspaceKey }), Args: args,
		SQL: fmt.Sprintf("SELECT count(*) FROM (SELECT FROM (SELECT %s FROM %s) v WHERE %s GROUP BY %s HAVING count(*) > 1) d",
			strings.Join(vals, ", "), o.name, strings.Join(given, " AND "), strings.Join(names, ", "))})
}

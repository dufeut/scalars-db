package sqlplan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/physical"
)

// Probe checks one backfill value before its revision changes anything. The
// batches run after the statements before them are committed, so a value the
// column refuses would leave the revision partial with no way on or back.
//
// Its queries only read, and name tables and columns as they are before the
// revision. All but Rows bind Arg as $1.
type Probe struct {
	Column string // for messages
	Arg    any

	// Cast converts the value to the column's type, and fails when it cannot. ""
	// for an enum.
	Cast string
	// Rows counts the rows the value would fill, up to 2. Valid is whether
	// the column's check and foreign key accept it, "" for an enum; that, and OneRow (a
	// unique column: one value fits one row), matter only when Rows is not 0.
	// Rows is "" for a table the revision itself creates.
	Rows, Valid string
	OneRow      bool
	// Default: it is about a default, which Cast holds and Valid checks, both
	// without Arg and whatever rows there are.
	Default bool
}

// defaultProbe asks whether column c of t takes its own default. Neither is
// there yet, so it asks its type and check.
func defaultProbe(t *physical.Table, c *physical.Column) Probe {
	p := Probe{Column: tq(t) + "." + physical.Quote(c.Name), Default: true, Cast: "SELECT " + c.First + "::" + c.Type}
	if c.Check != "" {
		p.Valid = "SELECT (" + c.Check + ") IS NOT FALSE FROM (SELECT " + c.First + "::" + c.Type + " AS " + physical.Quote(c.Name) + ") v"
	}
	return p
}

// origins maps the current table keys to the tables as they were before the
// revision, while its steps are planned.
type origins map[string]*origin

type origin struct {
	table *physical.Table   // as it was
	name  string            // quoted and qualified
	cols  map[string]string // column key → quoted name
	vals  map[string]value  // column key → what it holds by now, in terms of cols
}

func originsOf(s *physical.Schema) origins {
	out := origins{}
	for _, t := range s.Tables {
		o := &origin{table: t, name: tq(t), cols: map[string]string{}, vals: map[string]value{}}
		for _, c := range t.Columns {
			o.cols[c.Key] = physical.Quote(c.Name)
			o.vals[c.Key] = value{sql: physical.Quote(c.Name)}
		}
		out[t.Key] = o
	}
	return out
}

// follow moves the keys through a step's renames and forgets what the step
// drops: a later table or column with the same key is another one.
func (os origins) follow(h *hint, after *physical.Schema) origins {
	out := origins{}
	for k, o := range os {
		nk := h.table(k)
		t := after.Table(nk)
		if t == nil {
			continue
		}
		n := &origin{table: o.table, name: o.name, cols: map[string]string{}, vals: map[string]value{}}
		for ck, name := range o.cols {
			if nc := h.column(nk, ck); t.Column(nc) != nil {
				n.cols[nc] = name
			}
		}
		for ck, v := range o.vals {
			if nc := h.column(nk, ck); t.Column(nc) != nil {
				n.vals[nc] = v
			}
		}
		out[nk] = n
	}
	return out
}

// alone is the columns of a unique on key alone.
func alone(t *physical.Table, key string) []string {
	if t.Column(physical.WorkspaceKey) != nil {
		return []string{physical.WorkspaceKey, key}
	}
	return []string{key}
}

// probe is the check of fill f, whose value is written expr with arg as $1.
// It refuses here a value an enum does not have: the enum type may not exist
// before the revision, so no query can ask.
func (d *differ) probe(f fill, expr string, arg any) error {
	place := tq(f.t) + "." + physical.Quote(f.c.Name)
	p := Probe{Column: place, Arg: arg}
	col := physical.Quote(f.c.Name)
	accepts := []string{}
	p.OneRow = findUnique(f.t, alone(f.t, f.c.Key)) != nil
	if f.c.Enum != "" {
		s, isStr := f.value.(string)
		if e := d.a.Enum(f.c.Enum); e != nil && (!isStr || !slices.Contains(e.Values, s)) {
			return errs.New(errs.UnsupportedBackfill, "column %s: the backfill %v is not one of the enum's values", place, f.value)
		}
		if !p.OneRow {
			return nil // an enum column has no check or foreign key
		}
	} else {
		p.Cast = "SELECT " + expr
	}
	if f.c.Check != "" {
		accepts = append(accepts, "("+f.c.Check+") IS NOT FALSE")
	}
	o, where := d.p.origins[f.t.Key], ""
	workspace := ""
	if o != nil {
		if old, ok := o.cols[f.c.Key]; ok {
			where = " WHERE " + old + " IS NULL"
		}
		workspace = o.cols[physical.WorkspaceKey]
	}
	if fk := refOf(f.t, f.c.Key); fk != nil && o != nil {
		ref, id, inWorkspace := "", `"id"`, ""
		if fk.RefTable == physical.MembersTable {
			ref, id, inWorkspace = `"scalars_access"."members"`, `"user_id"`, `"workspace_id"`
		} else if t := d.p.origins[fk.RefTable]; t != nil {
			ref, inWorkspace = t.name, t.cols[physical.WorkspaceKey]
		}
		switch {
		case ref == "":
			accepts = append(accepts, "false") // a new table has no rows to link to
		case len(fk.Columns) == 1:
			accepts = append(accepts, fmt.Sprintf(`EXISTS (SELECT FROM %s r WHERE r.%s = v.%s)`, ref, id, col))
		case workspace != "" && inWorkspace != "": // else the tables must be empty
			accepts = append(accepts, fmt.Sprintf(`NOT EXISTS (SELECT FROM (SELECT * FROM %s%s) o WHERE NOT EXISTS (SELECT FROM %s r WHERE r.%s = v.%s AND r.%s = o.%s))`,
				o.name, where, ref, id, col, inWorkspace, workspace))
		}
	}
	if o != nil && (len(accepts) > 0 || p.OneRow) {
		p.Rows = fmt.Sprintf("SELECT count(*) FROM (SELECT FROM %s%s LIMIT 2) r", o.name, where)
		if p.OneRow && workspace != "" { // one row in each workspace
			p.Rows = fmt.Sprintf("SELECT COALESCE(max(n), 0) FROM (SELECT count(*) AS n FROM %s%s GROUP BY %s) r", o.name, where, workspace)
		}
		if f.c.Enum != "" {
			d.p.probes = append(d.p.probes, p) // its type may not exist yet, so no Valid
			return nil
		}
		accepts = append(accepts, "true")
		p.Valid = fmt.Sprintf("SELECT %s FROM (SELECT %s AS %s) v", strings.Join(accepts, " AND "), expr, col)
	}
	d.p.probes = append(d.p.probes, p)
	return nil
}

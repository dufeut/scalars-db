package sqlplan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
)

// Who reads a model by "linked" sees its rows through the links that lead to
// them. A function for each table gives the ids: a subquery in the rule itself
// would be under the rules of the tables that it asks, and Postgres refuses
// rules that lead back to each other. It works for one step only, so there are
// no circles.

const linksTrigger = "scalars_0_links"

// inLink is a link that leads to a table: column of from, whose rows are read by
// who reads those of record. That is from itself, but for a join table.
type inLink struct {
	from, record *physical.Table
	column       string
}

// isLinked: whether a row of t can be seen through a link.
func isLinked(t *physical.Table) bool {
	return t != nil && t.Access == models.AccessWorkspace && t.Key == t.Model && t.Column(physical.WorkspaceKey) != nil
}

// linkColumns are the columns of t whose rows of others its own pass on, or for a
// join table those that the record links to.
func linkColumns(s *physical.Schema, t *physical.Table) []string {
	if t.Access != models.AccessWorkspace || t.Column(physical.WorkspaceKey) == nil {
		return nil
	}
	var out []string
	for _, c := range t.Columns {
		if fk := linkOf(t, c.Key); fk != nil && !c.Platform() && !(t.Key != t.Model && c.Key == "owner") && isLinked(s.Table(fk.RefTable)) {
			out = append(out, c.Key)
		}
	}
	return out
}

// linksTo is every link of s that leads to t.
func linksTo(s *physical.Schema, t *physical.Table) []inLink {
	if !isLinked(t) {
		return nil
	}
	var out []inLink
	for _, from := range s.Tables {
		record := s.Table(from.Model)
		if record == nil {
			continue
		}
		for _, k := range linkColumns(s, from) {
			if linkOf(from, k).RefTable == t.Key {
				out = append(out, inLink{from, record, k})
			}
		}
	}
	return out
}

// LinkedFunction is the function, in schema, that gives the ids of the rows of t
// that somebody sees through a link; "" where no link leads to t.
func LinkedFunction(s *physical.Schema, t *physical.Table, schema string) string {
	if t == nil || len(linksTo(s, t)) == 0 {
		return ""
	}
	return linkedName(schema, t.Key)
}

func linkedName(schema, key string) string {
	return physical.QName(schema, physical.Ident(key+" linked"))
}

// LinkedSQL makes that function of t, or makes it anew, for the signed-in role;
// nothing where no link leads to t.
func LinkedSQL(s *physical.Schema, t *physical.Table, schema, role string) []string {
	if links := linksTo(s, t); len(links) > 0 {
		return linkedSQL(t.Key, links, schema, role, sameKey)
	}
	return nil
}

func sameKey(t *physical.Table) string { return t.Key }

func anyTable(*physical.Table) bool { return true }

// linkedSQL is LinkedSQL for the model that rights call model. keyOf is what
// they call the others.
func linkedSQL(model string, links []inLink, schema, role string, keyOf func(*physical.Table) string) []string {
	var b strings.Builder
	line := func(depth int, format string, args ...any) {
		b.WriteString(strings.Repeat("  ", depth) + fmt.Sprintf(format, args...) + "\n")
	}
	b.WriteString("#variable_conflict use_variable\n")
	line(0, "DECLARE")
	line(1, "here uuid;")
	line(1, "me text;")
	line(1, "mine text[];")
	line(0, "BEGIN")
	line(1, "IF NOT scalars_api.reads_linked(%s) THEN", text(model))
	line(2, "RETURN;")
	line(1, "END IF;")
	line(1, "here := scalars_api.workspace();")
	line(1, "me := scalars_api.sub();")
	line(1, "SELECT m.roles INTO mine FROM scalars_access.members m WHERE m.workspace_id = here AND m.user_id = me;")
	var records []*physical.Table // each asked for once
	for _, l := range links {
		if !slices.Contains(records, l.record) {
			records = append(records, l.record)
		}
	}
	for _, r := range records {
		col := func(as string, t *physical.Table, key string) string {
			return as + "." + physical.Quote(t.Column(key).Name)
		}
		all, own := []string{}, []string{}
		for _, l := range links {
			if l.record != r {
				continue
			}
			id := col("x", l.from, l.column)
			q := fmt.Sprintf("RETURN QUERY SELECT %s::pg_catalog.uuid FROM %s x WHERE %s = here AND %s IS NOT NULL", id, fullName(l.from), col("x", l.from, physical.WorkspaceKey), id)
			all = append(all, q+";")
			if l.from == r {
				q += fmt.Sprintf(" AND %s = me", col("x", r, physical.AuthorKey))
			} else {
				q += fmt.Sprintf(" AND EXISTS (SELECT FROM %s p WHERE %s = here AND %s = %s AND %s = me)", fullName(r),
					col("p", r, physical.WorkspaceKey), col("p", r, "id"), col("x", l.from, "owner"), col("p", r, physical.AuthorKey))
			}
			own = append(own, q+";")
		}
		line(1, "IF scalars_api.allows(mine, %s, 'read', true) THEN", text(keyOf(r)))
		for _, q := range all {
			line(2, "%s", q)
		}
		line(1, "ELSIF scalars_api.allows(mine, %s, 'read', false) THEN", text(keyOf(r)))
		for _, q := range own {
			line(2, "%s", q)
		}
		line(1, "END IF;")
	}
	line(0, "END")
	body, f, user := b.String(), linkedName(schema, model), physical.Quote(role)
	quote := dollars(body)
	return []string{
		fmt.Sprintf("CREATE OR REPLACE FUNCTION %s() RETURNS SETOF uuid LANGUAGE plpgsql STABLE PARALLEL SAFE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS %s\n%s%s", f, quote, body, quote),
		fmt.Sprintf("REVOKE ALL ON FUNCTION %s() FROM PUBLIC", f),
		fmt.Sprintf("GRANT EXECUTE ON FUNCTION %s() TO %s", f, user),
	}
}

// links is the body of the function that looks at the links of a new or changed
// row, "" for none: whoever sees the rows of a model through links may only link
// to what they see, or an id would be enough to read a row. there is the tables
// whose rows can be seen that way by now, and keyOf what rights call them. It is
// no row rule, as one that names a field keeps it from being dropped.
func (w *statusWriter) links(there func(*physical.Table) bool, keyOf func(*physical.Table) string) string {
	for _, k := range linkColumns(w.s, w.t) {
		to := w.s.Table(linkOf(w.t, k).RefTable)
		if !there(to) {
			continue
		}
		is, cond := column("NEW", w.t, k), ""
		if to.Key == w.t.Key { // a row may link to itself
			cond = fmt.Sprintf(" AND %s IS DISTINCT FROM %s", is, column("NEW", w.t, "id"))
		}
		col := func(key string) string { return "p." + physical.Quote(to.Column(key).Name) }
		w.line(1, "IF %s IS NOT NULL AND (TG_OP = 'INSERT' OR %[1]s IS DISTINCT FROM %s)%s AND scalars_api.reads_linked(%s)", is, column("OLD", w.t, k), cond, text(keyOf(to)))
		w.line(2, "AND NOT EXISTS (SELECT FROM %s p WHERE %s = %s AND %s = %s AND %s = scalars_api.sub())", fullName(to),
			col(physical.WorkspaceKey), column("NEW", w.t, physical.WorkspaceKey), col("id"), is, col(physical.AuthorKey))
		w.line(2, "AND NOT EXISTS (SELECT FROM %s() x WHERE x = %s)", linkedName(StatusSchema, keyOf(to)), is)
		w.line(1, "THEN")
		w.line(2, "RAISE EXCEPTION USING ERRCODE = '42501', MESSAGE = %s;", text(fmt.Sprintf(`new row violates row-level security policy for table "%s"`, w.t.Name)))
		w.line(1, "END IF;")
	}
	if len(w.lines) == 0 {
		return ""
	}
	w.line(1, "RETURN NEW;")
	return w.body()
}

// The plan --------------------------------------------------------------------

// linkedIn is the functions that a database at version s has, by the key of
// their table.
func (p *planner) linkedIn(s *physical.Schema) map[string][]string {
	out := map[string][]string{}
	for _, t := range s.Tables {
		if sql := LinkedSQL(s, t, StatusSchema, p.role); len(sql) > 0 {
			out[t.Key] = sql
		}
	}
	return out
}

// firstKey is what rights call the model of table t until the revision ends, ""
// for one that the revision makes.
func (p *planner) firstKey(t *physical.Table) string {
	if o := p.origins[t.Key]; o != nil {
		return o.table.Key
	}
	return ""
}

// hadLinked: whether the database has the function of t by now.
func (p *planner) hadLinked(t *physical.Table) bool {
	return p.linked[p.firstKey(t)] != nil
}

// keepLinked is keepStatus for the functions of linked rows. They keep their
// names until the revision ends, as the rules name them, and follow the tables
// and columns from before that are left.
func (d *differ) keepLinked() {
	left := map[string]bool{}
	for _, t := range d.a.Tables {
		key := d.p.firstKey(t)
		had := d.p.linked[key]
		if had == nil {
			continue
		}
		left[key] = true
		links := slices.DeleteFunc(linksTo(d.a, t), func(l inLink) bool {
			return !d.p.had(l.from, l.column) || d.p.firstKey(l.record) == ""
		})
		sql := linkedSQL(key, links, StatusSchema, d.p.role, d.p.firstKey)
		if slices.Equal(sql, had) {
			continue
		}
		d.p.linked[key] = sql
		d.add("%s", sql[0]) // in its place, with the rights that it has
	}
	for _, t := range d.p.first.Tables {
		if d.p.linked[t.Key] != nil && !left[t.Key] {
			d.add("DROP FUNCTION %s()", linkedName(StatusSchema, t.Key)) // the table went, and its rules with it
			delete(d.p.linked, t.Key)
		}
	}
}

// linkedFunctions ends a revision: create comes before the rules of the tables,
// and drop after them.
func (p *planner) linkedFunctions() (create, drop []string) {
	now := p.linkedIn(p.last)
	for _, t := range p.last.Tables {
		sql, had := now[t.Key], p.linked[t.Key]
		if len(sql) > 0 && !slices.Equal(sql, had) {
			if had != nil {
				sql = sql[:1]
			}
			create = append(create, sql...)
		}
	}
	for _, t := range p.first.Tables {
		if p.linked[t.Key] != nil && now[t.Key] == nil {
			drop = append(drop, fmt.Sprintf("DROP FUNCTION %s()", linkedName(StatusSchema, t.Key)))
		}
	}
	return create, drop
}

package sqlplan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
)

// RuleNames are the names of the row rules a table may have.
var RuleNames = []string{"scalars_wall", "scalars_read", "scalars_add", "scalars_change", "scalars_delete"}

// Rules is the SQL that gives a table, which has none and has row rules
// switched on, its rules and the signed-in role its rights. Nobody else has
// any afterwards. record is the table whose rows t's belong to, when t is a
// join table: links are for whoever the record is for. Without it nobody has
// links of their own. linked is LinkedFunction of t, "" for none.
//
// The wall is restrictive: other rules can't open it. What is in brackets
// runs once for a statement, not for each row. No rule names an author's
// field, so none keeps a field from being changed or dropped.
func Rules(t, record *physical.Table, role, linked string) []string {
	name, user := tq(t), physical.Quote(role)
	out := []string{fmt.Sprintf("REVOKE ALL ON %s FROM PUBLIC, %s", name, user)}
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	switch t.Access {
	case models.AccessShared:
		add("CREATE POLICY scalars_read ON %s FOR SELECT TO %s USING ((SELECT scalars_api.sub()) IS NOT NULL)", name, user)
		add("GRANT SELECT ON %s TO %s", name, user)
	case models.AccessWorkspace:
		ws := physical.Quote(t.Column(physical.WorkspaceKey).Name)
		add("CREATE POLICY scalars_wall ON %s AS RESTRICTIVE TO PUBLIC USING (%s = (SELECT scalars_api.workspace()))", name, ws)
		join, mine := t.Key != t.Model, "false"
		switch {
		case !join:
			mine = physical.Quote(t.Column(physical.AuthorKey).Name) + " = (SELECT scalars_api.sub())"
		case record != nil:
			col := func(key string) string { return "p." + physical.Quote(record.Column(key).Name) }
			mine = fmt.Sprintf("EXISTS (SELECT FROM %s p WHERE %s = %s.%s AND %s = %[3]s.%[6]s AND %[7]s = (SELECT scalars_api.sub()))", tq(record),
				col(physical.WorkspaceKey), physical.Quote(t.Name), ws, col("id"), physical.Quote(t.Column("owner").Name), col(physical.AuthorKey))
		}
		rule := func(rule, command, clause, action string) {
			whose := ""
			switch {
			case slices.Contains(t.Own, action): // the models say so, for every role
				whose = " AND " + mine
			case action != "add": // whoever adds a row makes it their own
				through := ""
				if action == "read" && linked != "" {
					through = fmt.Sprintf(" OR %s IN (SELECT %s())", physical.Quote(t.Column("id").Name), linked)
				}
				whose = fmt.Sprintf(" AND ((SELECT scalars_api.all_rows(%s, '%s')) OR %s%s)", lit(t.Model), action, mine, through)
			}
			add("CREATE POLICY %s ON %s FOR %s TO %s %s (%s = (SELECT scalars_api.can(%s, '%s'))%s)", rule, name, command, user, clause, ws, lit(t.Model), action, whose)
		}
		added, changed := []string{}, []string{} // the author's columns; the two links of a join table
		if !join {
			added = append(added, "id")
		}
		for _, c := range t.Columns {
			if c.Platform() {
				continue
			}
			if c.Set == "" || c.Set == models.SetOnce {
				added = append(added, c.Key)
			}
			if c.Set == "" || c.Set == models.SetLater {
				changed = append(changed, c.Key)
			}
		}
		rule("scalars_read", "SELECT", "USING", "read")
		if join { // whoever may change a record may change its links
			rule("scalars_add", "INSERT", "WITH CHECK", "change")
			rule("scalars_delete", "DELETE", "USING", "change")
			add("GRANT SELECT, DELETE, INSERT (%s) ON %s TO %s", colNames(t, added), name, user)
			break
		}
		rule("scalars_add", "INSERT", "WITH CHECK", "add")
		rule("scalars_change", "UPDATE", "USING", "change")
		rule("scalars_delete", "DELETE", "USING", "delete")
		update, remove := "", "DELETE, "
		if neverDeleted(t) {
			remove = ""
		}
		if len(changed) > 0 {
			update = ", UPDATE (" + colNames(t, changed) + ")"
		}
		add("GRANT SELECT, %sINSERT (%s)%s ON %s TO %s", remove, colNames(t, added), update, name, user)
	}
	return out
}

func dropRules(t *physical.Table) []string {
	var out []string
	for _, r := range RuleNames {
		out = append(out, fmt.Sprintf("DROP POLICY IF EXISTS %s ON %s", r, tq(t)))
	}
	return out
}

// rules ends a revision: the rules on a status, the rules and rights of every
// table that is new or whose access, model or columns changed, the list of
// models, and what the roles may do, which follows the models' names. Until
// then a new table is closed and an old one keeps its rules, so no moment is
// more open than before or after the revision.
func (p *planner) rules() []Statement {
	if p.last == nil {
		return nil
	}
	out, dropSchema := p.status()
	create, drop := p.linkedFunctions()
	for _, sql := range create {
		out = append(out, Statement{SQL: sql})
	}
	out = append(out, p.accessRules()...)
	for _, sql := range append(drop, dropSchema...) {
		out = append(out, Statement{SQL: sql})
	}
	return out
}

func (p *planner) accessRules() []Statement {
	var out []Statement
	add := func(format string, args ...any) {
		out = append(out, Statement{SQL: fmt.Sprintf(format, args...)})
	}
	user := physical.Quote(p.role)
	had := slices.ContainsFunc(p.first.Tables, func(t *physical.Table) bool { return t.Access != "" })
	open := false
	for _, t := range p.last.Tables {
		if t.Access == "" {
			continue
		}
		open = true
		if o := p.origins[t.Key]; o != nil {
			if sameRules(o.table, t) && o.sameColumns() && (LinkedFunction(p.first, o.table, StatusSchema) == "") == (LinkedFunction(p.last, t, StatusSchema) == "") {
				continue
			}
			for _, sql := range dropRules(t) {
				add("%s", sql)
			}
		}
		for _, sql := range Rules(t, p.last.Table(t.Model), p.role, LinkedFunction(p.last, t, StatusSchema)) {
			add("%s", sql)
		}
	}
	for _, s := range p.last.Schemas {
		switch old := slices.Contains(p.first.Schemas, s); {
		case open && (!old || !had):
			add("GRANT USAGE ON SCHEMA %s TO %s", physical.Quote(s), user)
		case !open && had && old:
			add("REVOKE USAGE ON SCHEMA %s FROM %s", physical.Quote(s), user)
		}
	}
	if !had && !open {
		return out
	}

	before, after := modelAccess(p.first), modelAccess(p.last)
	if !slices.Equal(before, after) {
		add("DELETE FROM scalars_api.models")
		if len(after) > 0 {
			add("INSERT INTO scalars_api.models (model, access) VALUES %s", strings.Join(after, ", "))
		}
	}
	if !had {
		return out
	}
	if !open {
		add("DELETE FROM scalars_api.rights")
		return out
	}
	now := map[string]string{} // what a right was about: what it is about now
	for key, o := range p.origins {
		if o.table.Key == o.table.Model {
			now[o.table.Key] = key
		}
	}
	for d, was := range p.domains {
		now[was+":*"] = d + ":*"
	}
	var gone, moved, taken []string // taken: new names whose emptied lines make way
	see := func(was string) {
		switch is := now[was]; is {
		case "":
			gone = append(gone, lit(was))
		case was:
		default:
			moved = append(moved, "("+lit(was)+", "+lit(is)+")")
			if now[is] == "" {
				taken = append(taken, lit(is))
			}
		}
	}
	for _, d := range p.hadDomains {
		see(d + ":*")
	}
	for _, t := range p.first.Tables {
		if t.Key == t.Model {
			see(t.Key)
		}
	}
	if len(gone) > 0 {
		// Emptied, not deleted: without its line a role would have what a wider
		// line gives, should a model of this name come (back).
		add("UPDATE scalars_api.rights SET actions = '{}', own = '{}', linked = false WHERE model IN (%s)", strings.Join(gone, ", "))
	}
	if len(taken) > 0 {
		add("DELETE FROM scalars_api.rights WHERE model IN (%s)", strings.Join(taken, ", "))
	}
	if len(moved) > 0 {
		// Through a name no model can have: two models may swap theirs.
		values := strings.Join(moved, ", ")
		add("UPDATE scalars_api.rights r SET model = '>' || m.new FROM (VALUES %s) m(old, new) WHERE r.model = m.old", values)
		add("UPDATE scalars_api.rights SET model = pg_catalog.substr(model, 2) WHERE pg_catalog.starts_with(model, '>')")
	}
	return out
}

func neverDeleted(t *physical.Table) bool { return t.Status != nil && t.Status.Never }

// sameRules: whether a table that was a has the rules and rights of b.
func sameRules(a, b *physical.Table) bool {
	return a.Access == b.Access && a.Model == b.Model && neverDeleted(a) == neverDeleted(b) && slices.Equal(a.Own, b.Own) && slices.EqualFunc(a.Columns, b.Columns, func(x, y *physical.Column) bool {
		return x.Key == y.Key && x.Name == y.Name && x.Set == y.Set
	})
}

// sameColumns: whether each column is still the one that had its name. Rights
// stay with a column, so one that takes over a name brings others.
func (o *origin) sameColumns() bool {
	return !slices.ContainsFunc(o.table.Columns, func(c *physical.Column) bool { return o.cols[c.Key] != physical.Quote(c.Name) })
}

// modelAccess is the rows of scalars_api.models, as SQL.
func modelAccess(s *physical.Schema) []string {
	var out []string
	for _, t := range s.Tables {
		if t.Key == t.Model && t.Access != "" {
			out = append(out, "("+lit(t.Key)+", "+lit(t.Access)+")")
		}
	}
	return out
}

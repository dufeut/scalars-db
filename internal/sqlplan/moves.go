package sqlplan

import (
	"regexp"
	"strings"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/physical"
)

// addColumns adds the new columns of tables that stay, and moves data into
// them in the same segment: a value going from jsonb to columns or back, and
// a link becoming a join table. A column the data or a backfill fills is
// added nullable and set NOT NULL after it is filled.
func (d *differ) addColumns() error {
	for _, at := range d.a.Tables {
		bt := d.b.Table(at.Key)
		if bt == nil {
			continue
		}
		var sets, notNull []string
		var checks []*physical.Column
		for _, ac := range at.Columns {
			if bt.Column(ac.Key) != nil {
				continue
			}
			if join := at.Key + "." + ac.Key; d.b.Table(join) != nil && d.a.Table(join) == nil {
				return errs.New(errs.UnsupportedChange, "%s.%s: a many link cannot become a single link; scalars-db cannot pick one row of the join table", at.Key, ac.Key)
			}
			nn := ac.NotNull
			def := *ac
			if expr := moveInto(bt, at, ac, func(c *physical.Column) string { return physical.Quote(c.Name) }); expr != "" {
				sets = append(sets, physical.Quote(ac.Name)+" = "+expr)
				if d.p.holding.table(at.Key) {
					d.p.holding[at.Key][ac.Key] = true
				}
				d.movedInto(bt, at, ac)
				if ac.Check != "" { // once it has its value
					def.Check = ""
					checks = append(checks, ac)
				}
				if nn {
					nn = false
					notNull = append(notNull, ac.Name)
				}
			} else if nn && d.deferNotNull(at, ac) {
				nn = false
			} else if !nn {
				d.fillNullable(at, ac)
			}
			if ac.Key == physical.WorkspaceKey || ac.Key == physical.AuthorKey {
				// Postgres asks a new column's default at once, even without
				// rows, and there is no user here.
				bare := *ac
				bare.Default = ""
				d.add("ALTER TABLE %s ADD COLUMN %s", tq(at), d.columnDef(at, &bare, nn))
				d.add("ALTER TABLE %s ALTER COLUMN %s SET DEFAULT %s", tq(at), physical.Quote(ac.Name), ac.Default)
				continue
			}
			d.add("ALTER TABLE %s ADD COLUMN %s", tq(at), d.columnDef(at, &def, nn))
			d.rewrites(d.p.cat.AddRewrites(ac.Type), at, ac)
		}
		if len(sets) > 0 {
			d.add("UPDATE %s SET %s", tq(at), strings.Join(sets, ", "))
		}
		for _, c := range checks {
			d.addCheck(at, c)
		}
		for _, n := range notNull {
			d.add("ALTER TABLE %s ALTER COLUMN %s SET NOT NULL", tq(at), physical.Quote(n))
		}
	}
	d.linksToJoinTables()
	return nil
}

// moveInto is the expression that fills new column ac from columns of bt
// that go: a leaf from the jsonb it was stored in, or a jsonb from the leaf
// columns it was flattened into, each written as read says. "" when ac is
// simply new.
func moveInto(bt, at *physical.Table, ac *physical.Column, read func(*physical.Column) string) string {
	for i := len(ac.Key) - 1; i > 0; i-- {
		if ac.Key[i] != '.' {
			continue
		}
		src := bt.Column(ac.Key[:i])
		if src != nil && src.Type == "jsonb" && at.Column(src.Key) == nil {
			return fromJSON(read(src), strings.Split(ac.Key[i+1:], "."), ac.Type)
		}
	}
	if ac.Type != "jsonb" {
		return ""
	}
	var leaves []*physical.Column
	for _, bc := range bt.Columns {
		if strings.HasPrefix(bc.Key, ac.Key+".") && at.Column(bc.Key) == nil {
			leaves = append(leaves, bc)
		}
	}
	if len(leaves) == 0 {
		return ""
	}
	expr := "pg_catalog.jsonb_strip_nulls(" + buildObject(leaves, len(ac.Key)+1, read) + ")"
	if !ac.NotNull {
		expr = "NULLIF(" + expr + ", '{}'::jsonb)"
	}
	return expr
}

// moved reports whether the data of column bc, which goes, was moved into
// new columns of at first (by moveInto or linksToJoinTables): dropping it
// then loses nothing.
func (d *differ) moved(bt, at *physical.Table, bc *physical.Column) bool {
	if bc.Type == "jsonb" {
		for _, ac := range at.Columns {
			if strings.HasPrefix(ac.Key, bc.Key+".") && bt.Column(ac.Key) == nil {
				return true
			}
		}
	}
	for i := len(bc.Key) - 1; i > 0; i-- {
		if bc.Key[i] != '.' {
			continue
		}
		if ac := at.Column(bc.Key[:i]); ac != nil && ac.Type == "jsonb" && bt.Column(ac.Key) == nil {
			return true
		}
	}
	join := at.Key + "." + bc.Key
	return linkOf(bt, bc.Key) != nil && d.a.Table(join) != nil && d.b.Table(join) == nil
}

// fromJSON reads path of a jsonb column as a column of type typ.
func fromJSON(col string, path []string, typ string) string {
	p := pathLit(path)
	switch {
	case typ == "jsonb":
		return "(" + col + " #> " + p + ")"
	case strings.HasSuffix(typ, "[]"):
		return "ARRAY(SELECT pg_catalog.jsonb_array_elements_text(" + col + " #> " + p + "))::" + typ
	}
	return "(" + col + " #>> " + p + ")::" + typ
}

// buildObject is a jsonb_build_object of the leaves, nested by the parts of
// their keys after the first cut bytes, in column order.
func buildObject(leaves []*physical.Column, cut int, read func(*physical.Column) string) string {
	var args []string
	for i := 0; i < len(leaves); {
		rest := leaves[i].Key[cut:]
		head, _, nested := strings.Cut(rest, ".")
		if !nested {
			args = append(args, lit(head), read(leaves[i]))
			i++
			continue
		}
		j := i
		for j < len(leaves) && strings.HasPrefix(leaves[j].Key[cut:], head+".") {
			j++
		}
		args = append(args, lit(head), buildObject(leaves[i:j], cut+len(head)+1, read))
		i = j
	}
	return "pg_catalog.jsonb_build_object(" + strings.Join(args, ", ") + ")"
}

// linksToJoinTables copies a link column into the join table that replaces
// it when the link becomes many. The column itself is dropped later.
func (d *differ) linksToJoinTables() {
	for _, jt := range d.a.Tables {
		dot := strings.LastIndex(jt.Key, ".")
		if dot < 0 || d.b.Table(jt.Key) != nil {
			continue
		}
		owner, field := jt.Key[:dot], jt.Key[dot+1:]
		bt, at := d.b.Table(owner), d.a.Table(owner)
		if bt == nil || at == nil || linkOf(bt, field) == nil || at.Column(field) != nil {
			continue
		}
		src := physical.Quote(bt.Column(field).Name)
		// Both tables have the same primary key, but for the target.
		d.add("INSERT INTO %s (%s) SELECT %s, %s FROM %s WHERE %s IS NOT NULL",
			tq(jt), colNames(jt, jt.PrimaryKey), colNames(at, at.PrimaryKey), src, tq(at), src)
		if d.p.holding.table(owner) {
			d.p.holding.fill(jt)
		}
	}
}

var plainKey = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// pathLit is a jsonb path as a SQL text[]. The cast matters, as does the
// pg_catalog before the functions: with an untyped literal, or an argument
// that is not of the exact type, Postgres prefers a better fitting function or
// operator someone put in public, and runs it with this role's rights.
func pathLit(path []string) string {
	parts := make([]string, len(path))
	for i, p := range path {
		if plainKey.MatchString(p) {
			parts[i] = p
		} else {
			parts[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(p) + `"`
		}
	}
	return lit("{"+strings.Join(parts, ",")+"}") + "::text[]"
}

package sqlplan

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
)

// statusSchema holds the functions of the rules on a status. Nobody else may use it.
const statusSchema = "scalars_rules"

// The triggers of one table run in the order of their names. since comes after
// rules, or the time that it empties would count as an edit of a locked row.
const (
	rulesTrigger = "scalars_1_rules"
	sinceTrigger = "scalars_2_since"
	addedTrigger = "scalars_3_added"
)

// statusTrigger is one trigger of a table, and the function that it runs.
type statusTrigger struct {
	name, function string // the function's name is quoted and qualified
	create         []string
}

// StatusSQL is the functions, in schema, and the triggers that keep table t of s
// to what a status allows; none for a table without such rules.
func StatusSQL(s *physical.Schema, t *physical.Table, schema string) []string {
	var out []string
	for _, g := range statusTriggers(s, t, schema) {
		out = append(out, g.create...)
	}
	return out
}

func statusTriggers(s *physical.Schema, t *physical.Table, schema string) []statusTrigger {
	if t.Status == nil {
		return nil
	}
	w := &statusWriter{s: s, t: t}
	var out []statusTrigger
	add := func(name, events, when, rights, body string) {
		if body == "" {
			return
		}
		_, what, _ := strings.Cut(strings.TrimPrefix(name, "scalars_"), "_")
		// By its key a table has one name, however its own is cut.
		f := physical.QName(schema, physical.Ident(t.Key+" "+what))
		quote := "$rules$"
		for n := 1; strings.Contains(body, quote); n++ {
			quote = "$rules" + strconv.Itoa(n) + "$"
		}
		out = append(out, statusTrigger{name, f, []string{
			fmt.Sprintf("CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql%s SET search_path = pg_catalog, pg_temp AS %s\n%s%s", f, rights, quote, body, quote),
			fmt.Sprintf("REVOKE ALL ON FUNCTION %s() FROM PUBLIC", f),
			fmt.Sprintf("CREATE TRIGGER %s %s ON %s FOR EACH ROW%s EXECUTE FUNCTION %s()", name, events, fullName(t), when, f),
		}})
	}
	// Whoever row rules bind is bound here too, and nobody else: not the owner's
	// login, nor what Postgres itself does for a link.
	bound := fmt.Sprintf(" WHEN (pg_catalog.row_security_active(%s::pg_catalog.regclass))", text(fullName(t)))
	add(rulesTrigger, "BEFORE UPDATE OR DELETE", bound, " SECURITY DEFINER", w.rules())
	add(sinceTrigger, "BEFORE INSERT OR UPDATE", "", "", w.since())
	// Not before: Postgres looks at the right to add only then, so a status would
	// be told to somebody without it.
	add(addedTrigger, "AFTER INSERT", bound, " SECURITY DEFINER", w.added())
	return out
}

// fullName is the quoted name of a table for a place without a search_path.
func fullName(t *physical.Table) string { return physical.QName(schemaOf(t.Schema), t.Name) }

// text is s as SQL, read the same whatever standard_conforming_strings is.
func text(s string) string {
	if strings.Contains(s, `\`) {
		return "E" + strings.ReplaceAll(lit(s), `\`, `\\`)
	}
	return lit(s)
}

func texts(vs []string) string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = text(v)
	}
	return "ARRAY[" + strings.Join(out, ", ") + "]::text[]"
}

// statusOwner is the table that link of t leads to, t itself for "": see
// physical.Table.Status. nil when it leads nowhere, as there may be between two
// steps.
func statusOwner(s *physical.Schema, t *physical.Table, link string) *physical.Table {
	if link == "" {
		return t
	}
	if t.Key != t.Model {
		_, link, _ = strings.Cut(link, ".") // after "owner"
		return statusOwner(s, s.Table(t.Model), link)
	}
	if fk := linkOf(t, link); fk != nil {
		return s.Table(fk.RefTable)
	}
	return nil
}

// statusWriter writes the bodies of the functions of table t.
type statusWriter struct {
	s     *physical.Schema
	t     *physical.Table
	lines []string
}

func (w *statusWriter) line(depth int, format string, args ...any) {
	w.lines = append(w.lines, strings.Repeat("  ", depth)+fmt.Sprintf(format, args...))
}

// body ends a function; declare are its variables.
func (w *statusWriter) body(declare ...string) string {
	out := ""
	if len(declare) > 0 {
		out = "DECLARE\n  " + strings.Join(declare, ";\n  ") + ";\n"
	}
	out += "BEGIN\n" + strings.Join(w.lines, "\n") + "\nEND "
	w.lines = nil
	return out
}

func (w *statusWriter) join() bool { return w.t.Key != w.t.Model }

func column(row string, t *physical.Table, key string) string {
	return row + "." + physical.Quote(t.Column(key).Name)
}

// refuse is an error whose detail says which status allows key; now is the SQL
// of the status that there is, and allowed that of a text.
func (w *statusWriter) refuse(depth int, code string, of *physical.Table, field, now, key, allowed string) {
	w.line(depth, "RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = '%s', DETAIL = pg_catalog.concat(%s, %s, %s, %s);", code,
		text(fmt.Sprintf(`%s: "%s" is "`, of.Key, field)), now, text(fmt.Sprintf(`", and "%s" of %s allows only `, key, w.t.Model)), allowed)
}

func allowedText(vs []string) string { return text(`"` + strings.Join(vs, `", "`) + `"`) }

// own checks the conditions on fields of the row itself, as it was.
func (w *statusWriter) own(depth int, guard, key string, list []models.Condition) {
	for _, c := range list {
		if c.Link != "" {
			continue
		}
		now := column("OLD", w.t, c.Field) + "::text"
		w.line(depth, "IF %s(%s = ANY (%s)) IS NOT TRUE THEN", guard, now, texts(c.Values))
		w.refuse(depth+1, "wrong_status", w.t, c.Field, now, key, allowedText(c.Values))
		w.line(depth, "END IF;")
	}
}

// ruleUse is a list of conditions where it counts: for the rows that refs give
// the ids of, and only while guard holds, "" for always.
type ruleUse struct {
	key   string
	list  []models.Condition
	guard func(link string) string
	rows  []string // OLD, NEW
}

// lookup is every row of one table that a function looks at.
type lookup struct {
	depth  int // 1 for a row that is found through another one
	of     *physical.Table
	refs   []string // SQL of their ids
	guards []string
	fields []string // the columns that it reads, by key
	checks []lookupCheck
	links  []string // those that a change may have given another row, which must be there
}

type lookupCheck struct {
	key, guard string
	refs       []string
	c          models.Condition
}

// ref is the SQL of the id of the row that link of row leads to.
func (w *statusWriter) ref(link, row string) string {
	if !w.join() {
		return column(row, w.t, link)
	}
	owner := column(row, w.t, "owner")
	_, link, far := strings.Cut(link, ".")
	if !far {
		return owner
	}
	record := w.s.Table(w.t.Model)
	return fmt.Sprintf("(SELECT %s FROM %s p WHERE %s = %s AND %s = %s)", column("p", record, link), fullName(record),
		column("p", record, physical.WorkspaceKey), column(row, w.t, physical.WorkspaceKey), column("p", record, "id"), owner)
}

// linked checks the conditions on linked rows, and locks these: always in the
// order of table and id, or two requests with two links could wait for each
// other. A link that is empty has nothing to check.
//
// A link that leads to nothing, or to another workspace, is for the foreign key.
// After INSERT its trigger, "RI_...", has run by then: it sorts before ours, and
// both wait for the end of the statement. But a change is looked at before the
// row is written, and the foreign key still at the end, so a row that the same
// statement adds later would satisfy it unseen. So there a new link that finds no
// row is refused as the foreign key would, whatever the reason. That also refuses
// a request that lists a child before its new parent; the other way round works.
func (w *statusWriter) linked(depth int, row string, uses ...ruleUse) {
	var all []*lookup
	find := func(depth int, of *physical.Table) *lookup {
		for _, l := range all {
			if l.depth == depth && l.of == of {
				return l
			}
		}
		l := &lookup{depth: depth, of: of}
		all = append(all, l)
		return l
	}
	addNew := func(to *[]string, vs ...string) {
		for _, v := range vs {
			if !slices.Contains(*to, v) {
				*to = append(*to, v)
			}
		}
	}
	for _, u := range uses {
		for _, c := range u.list {
			of := statusOwner(w.s, w.t, c.Link)
			if c.Link == "" || c.Others || of == nil {
				continue
			}
			changed := row == "OLD" && slices.Contains(u.rows, "NEW")
			guard, far, refs := u.guard(c.Link), 0, []string(nil)
			for _, r := range u.rows {
				refs = append(refs, w.ref(c.Link, r))
			}
			if w.join() && c.Link != "owner" {
				// The record is locked first, so its link stays what it is.
				far = 1
				record := find(0, w.s.Table(w.t.Model))
				for _, r := range u.rows {
					addNew(&record.refs, w.ref("owner", r))
				}
				addNew(&record.guards, guard)
				if changed {
					addNew(&record.links, "owner")
				}
			}
			l := find(far, of)
			if changed && far == 0 {
				addNew(&l.links, c.Link)
			}
			addNew(&l.refs, refs...)
			addNew(&l.guards, guard)
			addNew(&l.fields, c.Field)
			l.checks = append(l.checks, lookupCheck{u.key, guard, refs, c})
		}
	}
	slices.SortStableFunc(all, func(a, b *lookup) int {
		return cmp.Or(cmp.Compare(a.depth, b.depth), strings.Compare(a.of.Key, b.of.Key))
	})
	for _, l := range all {
		w.lookup(depth, row, l)
	}
}

func (w *statusWriter) lookup(depth int, row string, l *lookup) {
	guarded := !slices.Contains(l.guards, "")
	if guarded {
		w.line(depth, "IF %s THEN", strings.Join(l.guards, " OR "))
		depth++
	}
	read := []string{column("r", l.of, "id") + " AS id"}
	for i, f := range l.fields {
		read = append(read, fmt.Sprintf("%s::text AS s%d", column("r", l.of, f), i+1))
	}
	where, order := column("r", l.of, "id")+" = "+l.refs[0], ""
	if len(l.refs) > 1 {
		where = column("r", l.of, "id") + " = ANY (ARRAY[" + strings.Join(l.refs, ", ") + "])"
		order = " ORDER BY " + column("r", l.of, "id")
	}
	if l.of.Column(physical.WorkspaceKey) != nil { // else its rows are everybody's
		where = column("r", l.of, physical.WorkspaceKey) + " = " + column(row, w.t, physical.WorkspaceKey) + " AND " + where
	}
	if len(l.links) > 0 {
		w.line(depth, "seen := '{}';")
	}
	w.line(depth, "FOR k IN SELECT %s FROM %s r WHERE %s%s FOR SHARE LOOP", strings.Join(read, ", "), fullName(l.of), where, order)
	if len(l.links) > 0 {
		w.line(depth+1, "seen := seen || k.id::uuid;")
	}
	for _, c := range l.checks {
		cond := ""
		if c.guard != "" && len(l.guards) > 1 {
			cond = c.guard + " AND "
		}
		if len(c.refs) < len(l.refs) {
			cond += "k.id IN (" + strings.Join(c.refs, ", ") + ") AND "
		}
		now := fmt.Sprintf("k.s%d", slices.Index(l.fields, c.c.Field)+1)
		w.line(depth+1, "IF %s(%s = ANY (%s)) IS NOT TRUE THEN", cond, now, texts(c.c.Values))
		w.refuse(depth+2, "wrong_status", l.of, c.c.Field, now, c.key, allowedText(c.c.Values))
		w.line(depth+1, "END IF;")
	}
	if len(l.checks)+len(l.links) == 0 {
		w.line(depth+1, "NULL;") // only locked
	}
	w.line(depth, "END LOOP;")
	for _, link := range l.links {
		is := w.ref(link, "NEW")
		// An empty link is asked for by name: NULL <> ALL of nothing is true.
		w.line(depth, "IF %s IS NOT NULL AND %[1]s IS DISTINCT FROM %s AND %[1]s <> ALL (seen) THEN", is, w.ref(link, "OLD"))
		w.line(depth+1, "RAISE EXCEPTION USING ERRCODE = '23503', MESSAGE = %s;",
			text(fmt.Sprintf(`insert or update on table "%s" violates foreign key constraint "%s"`, w.t.Name, linkOf(w.t, link).Name)))
		w.line(depth, "END IF;")
	}
	if guarded {
		w.line(depth-1, "END IF;")
	}
}

func always(string) string { return "" }

// rules is the body of the function that looks at a row before it is changed or
// deleted, "" for none.
func (w *statusWriter) rules() string {
	r := w.t.Status
	add, del := ruleUse{key: "add", list: r.Add}, ruleUse{key: "delete", list: r.Delete, guard: always, rows: []string{"OLD"}}
	if w.join() { // whatever is done to a link changes its record
		del.key, del.list = "change", r.Change
	}
	if len(r.Add)+len(r.Change)+len(r.Moves)+len(del.list) == 0 {
		return ""
	}
	w.line(1, "IF TG_OP = 'DELETE' THEN")
	w.own(2, "", del.key, del.list)
	w.linked(2, "OLD", del)
	w.line(2, "RETURN OLD;")
	w.line(1, "END IF;")

	declare := []string{"k record", "seen uuid[]"}
	if len(r.Change) > 0 {
		declare = append(declare, "edited boolean")
		w.line(1, "edited := %s;", w.edited())
		w.own(1, "edited AND ", "change", r.Change)
	}
	if len(r.Moves) > 0 {
		declare = append(declare, "moves text[]")
		w.moves()
	}
	add.rows = []string{"NEW"}
	add.guard = func(link string) string {
		return fmt.Sprintf("%s IS DISTINCT FROM %s", w.ref(link, "NEW"), w.ref(link, "OLD"))
	}
	edited := func(string) string { return "edited" }
	w.linked(1, "OLD", ruleUse{"change", r.Change, edited, []string{"OLD", "NEW"}}, add)
	w.line(1, "RETURN NEW;")
	return w.body(declare...)
}

// edited is whether anything changes but the row's own fields that change names.
func (w *statusWriter) edited() string {
	var out []string
	for _, c := range w.t.Columns {
		if slices.ContainsFunc(w.t.Status.Change, func(x models.Condition) bool { return x.Link == "" && x.Field == c.Key }) {
			continue
		}
		as := ""
		if strings.HasPrefix(c.Type, "interval") || strings.HasPrefix(c.Type, "scalars.duration") {
			as = "::text" // to Postgres 24 hours are equal to a day
			if strings.HasSuffix(c.Type, "[]") {
				as = "::text[]"
			}
		}
		out = append(out, fmt.Sprintf("%s%s IS DISTINCT FROM %s%[2]s", column("NEW", w.t, c.Key), as, column("OLD", w.t, c.Key)))
	}
	return strings.Join(out, "\n    OR ")
}

func (w *statusWriter) moves() {
	for _, field := range slices.Sorted(maps.Keys(w.t.Status.Moves)) {
		from := w.t.Status.Moves[field]
		was, is := column("OLD", w.t, field)+"::text", column("NEW", w.t, field)+"::text"
		allowed := ""
		for _, f := range slices.Sorted(maps.Keys(from)) {
			if len(from[f]) > 0 {
				allowed += fmt.Sprintf(" WHEN %s THEN %s", text(f), texts(from[f]))
			}
		}
		if allowed == "" {
			allowed = "'{}'"
		} else {
			allowed = "CASE " + was + allowed + " ELSE '{}' END"
		}
		w.line(1, "IF %s IS DISTINCT FROM %s THEN", is, was)
		w.line(2, "moves := %s;", allowed)
		w.line(2, "IF (%s = ANY (moves)) IS NOT TRUE THEN", is)
		w.refuse(3, "wrong_move", w.t, field, was, "moves", `CASE WHEN moves = '{}' THEN 'nothing' ELSE '"' || pg_catalog.array_to_string(moves, '", "') || '"' END`)
		w.line(2, "END IF;")
		w.line(1, "END IF;")
	}
}

// added is the body of the function that looks at a new row, "" for none.
func (w *statusWriter) added() string {
	use := ruleUse{"add", w.t.Status.Add, always, []string{"NEW"}}
	if w.join() {
		use.key, use.list = "change", w.t.Status.Change
	}
	if w.linked(1, "NEW", use); len(w.lines) == 0 {
		return ""
	}
	w.line(1, "RETURN NULL;")
	return w.body("k record")
}

// since is the body of the function that fills in and empties times, "" for
// none. Only entering and leaving do something. It runs for everybody, so a
// program may give a time of its own when the status enters.
func (w *statusWriter) since() string {
	var fields []string
	for _, c := range w.t.Status.Since {
		if !slices.Contains(fields, c.Field) {
			fields = append(fields, c.Field)
		}
	}
	if len(fields) == 0 {
		return ""
	}
	for _, field := range fields {
		holds := func(row string) string {
			var all []string
			for _, c := range w.t.Status.Since {
				if c.Field == field {
					all = append(all, fmt.Sprintf("%s::text = ANY (%s)", column(row, w.t, c.Status), texts(c.Values)))
				}
			}
			return "(" + strings.Join(all, " AND ") + ") IS TRUE"
		}
		is, was := column("NEW", w.t, field), column("OLD", w.t, field)
		w.line(1, "holds := %s;", holds("NEW"))
		w.line(1, "held := false;")
		w.line(1, "given := %s IS NOT NULL;", is)
		w.line(1, "IF TG_OP = 'UPDATE' THEN")
		w.line(2, "held := %s;", holds("OLD"))
		w.line(2, "given := given AND %s IS DISTINCT FROM %s;", is, was)
		w.line(1, "END IF;")
		w.line(1, "IF holds AND NOT held AND NOT given THEN")
		w.line(2, "%s := pg_catalog.now();", is)
		w.line(1, "ELSIF held AND NOT holds THEN")
		w.line(2, "%s := NULL;", is)
		w.line(1, "END IF;")
	}
	w.line(1, "RETURN NEW;")
	return w.body("holds boolean", "held boolean", "given boolean")
}

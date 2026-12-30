package attack

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dufeut/scalars-db/internal/access"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
	"github.com/jackc/pgx/v5/pgconn"
)

// newID is the n-th id of the attack, a UUIDv7.
func newID(n int) string { return fmt.Sprintf("01980000-0000-7000-8000-%012d", n) }

// fill adds the orgs, people and rows. It stops when what is unique in one
// workspace is already taken by another, which is a finding.
func (a *attack) fill() (stopped bool, err error) {
	exec := func(sql string, args ...any) {
		if err == nil {
			_, err = a.tx.Exec(a.ctx, sql, args...)
		}
	}
	// Numbers taken from a sequence don't come back with a rollback, but a
	// sequence that starts anew does.
	exec(`DO $$ BEGIN EXECUTE pg_catalog.format('ALTER TABLE scalars_api.member_log ALTER COLUMN id RESTART WITH %s',
		(SELECT COALESCE(max(id), 0) + 1 FROM scalars_api.member_log)); END $$`)
	a.orgs = map[string]string{"a": newID(1), "b": newID(2)}
	a.ws = map[string]string{a1: newID(11), a2: newID(12), b1: newID(13)}
	exec(`INSERT INTO scalars_access.orgs (id, name) VALUES ($1, 'a'), ($2, 'b')`, a.orgs["a"], a.orgs["b"])
	exec(`INSERT INTO scalars_access.workspaces (id, org_id, name) VALUES ($1, $2, 'a1'), ($3, $2, 'a2'), ($4, $5, 'b1')`, a.ws[a1], a.orgs["a"], a.ws[a2], a.ws[b1], a.orgs["b"])
	member := func(org, user, role string, in map[string][]string) {
		exec(`INSERT INTO scalars_access.org_members (org_id, user_id, role) VALUES ($1, $2, $3)`, a.orgs[org], user, role)
		for ws, roles := range in {
			exec(`INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES ($1, $2, $3)`, a.ws[ws], user, roles)
		}
	}
	a.addPeople()
	for _, p := range a.people {
		if p.org != "" && p.signedIn {
			member("a", p.id, p.org, p.in)
		}
	}
	a.staff = map[string]string{a1: "attack-a1", a2: "attack-a2", b1: "attack-b1"}
	member("a", a.staff[a1], "member", map[string][]string{a1: {}})
	member("a", a.staff[a2], "member", map[string][]string{a2: {}})
	member("b", a.staff[b1], "owner", map[string][]string{b1: {"owner"}})
	member("a", "attack-new", "member", nil)
	if err != nil {
		return false, fmt.Errorf("attack: add people: %w", err)
	}

	if a.order, err = order(a.Schema); err != nil {
		return false, err
	}
	a.ids, a.values = map[string]string{}, map[string]map[string]string{}
	for i, t := range a.Schema.Tables {
		for j, ws := range []string{a1, a2, b1} {
			if !inWorkspace(t) {
				j = 0
			}
			a.ids[t.Key+ws] = newID(100 + 10*i + j)
		}
		if err := a.sample(t); err != nil {
			return false, err
		}
	}
	if err := a.statusSamples(); err != nil {
		return false, err
	}
	placed := map[string]bool{}
	for _, t := range a.order {
		placed[t.Key] = true
		var cols []string
		for _, c := range t.Columns {
			cols = append(cols, physical.Quote(c.Name))
		}
		spaces := []string{a1, a2, b1}
		if !inWorkspace(t) {
			spaces = spaces[:1]
		}
		for _, ws := range spaces {
			if ws == a1 {
				if err := a.firsts(t); err != nil {
					return false, err
				}
			}
			var vals []string
			for _, c := range t.Columns {
				v := a.own(t, c.Key, ws)
				if ref := a.target(t, c.Key); ref != nil && !placed[ref.Key] {
					v = "NULL" // part of a circle
				}
				vals = append(vals, v)
			}
			_, err := a.tx.Exec(a.ctx, "INSERT INTO "+tableName(t)+" ("+strings.Join(cols, ", ")+") VALUES ("+strings.Join(vals, ", ")+")")
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Code == "23505" && ws != a1 {
				a.find("the owner's login", "add", tableName(t), "a value that another workspace has can't be used again (%s), so workspaces learn of each other; the rest was not tried", pg.ConstraintName)
				return true, nil
			}
			if err != nil {
				return false, fmt.Errorf("attack: add a row to %s: %w", tableName(t), err)
			}
		}
	}
	a.base, err = a.checksums()
	return false, err
}

// firsts looks, as the owner, whether a new row gets the first values that the
// models give: a field left empty tells nobody that its default is gone.
func (a *attack) firsts(t *physical.Table) error {
	var cols, vals []string
	for _, c := range t.Columns {
		if v := a.own(t, c.Key, a1); c.First == "" && (c.NotNull || c.Key == physical.WorkspaceKey) {
			cols, vals = append(cols, physical.Quote(c.Name)), append(vals, v)
		}
	}
	insert := "INSERT INTO " + tableName(t) + " DEFAULT VALUES"
	if len(cols) > 0 {
		insert = "INSERT INTO " + tableName(t) + " (" + strings.Join(cols, ", ") + ") VALUES (" + strings.Join(vals, ", ") + ")"
	}
	for _, c := range t.Columns {
		if c.First == "" || c.First == physical.SignedIn { // the owner's login is nobody
			continue
		}
		sp, err := a.tx.Begin(a.ctx)
		if err != nil {
			return err
		}
		var given bool
		err = sp.QueryRow(a.ctx, insert+" RETURNING "+physical.Quote(c.Name)+" IS NOT NULL").Scan(&given)
		if undo := sp.Rollback(a.ctx); undo != nil {
			return undo
		}
		var pg *pgconn.PgError
		switch {
		case errors.As(err, &pg) && pg.Code == "23502" && pg.ColumnName != c.Name:
			continue // another's, which is asked about too
		case err != nil && !errors.As(err, &pg):
			return err
		case err != nil:
			a.find("the owner's login", "add", tableName(t), "a new row without %s fails: %s (%s)", c.Name, pg.Message, pg.Code)
		case !given:
			a.find("the owner's login", "add", tableName(t), "a new row without %s leaves it empty; its default is gone", c.Name)
		}
	}
	return nil
}

// order is the tables in an order in which rows can be added: what a link
// needs comes first, unless the link may be empty.
func order(s *physical.Schema) ([]*physical.Table, error) {
	var out []*physical.Table
	left := slices.Clone(s.Tables)
	waits := func(t *physical.Table, evenNullable bool) string {
		for _, fk := range t.ForeignKeys {
			k := fk.Columns[len(fk.Columns)-1]
			if fk.RefTable != t.Key && slices.ContainsFunc(left, func(o *physical.Table) bool { return o.Key == fk.RefTable }) && (evenNullable || t.Column(k).NotNull) {
				return k
			}
		}
		return ""
	}
	for len(left) > 0 {
		i := slices.IndexFunc(left, func(t *physical.Table) bool { return waits(t, true) == "" })
		if i < 0 {
			i = slices.IndexFunc(left, func(t *physical.Table) bool { return waits(t, false) == "" })
		}
		if i < 0 {
			return nil, errs.New(errs.AttackNeedsSample, "%s.%s is a required link in a circle of required links, so no row can be added alone", left[0].Key, waits(left[0], false))
		}
		out, left = append(out, left[i]), slices.Delete(left, i, i+1)
	}
	return out, nil
}

// target is the table of a model that column key of t links to, or nil.
func (a *attack) target(t *physical.Table, key string) *physical.Table {
	for _, fk := range t.ForeignKeys {
		if fk.Columns[len(fk.Columns)-1] == key {
			return a.Schema.Table(fk.RefTable)
		}
	}
	return nil
}

// own is the value, as SQL, of a column in the row of ws.
func (a *attack) own(t *physical.Table, key, ws string) string {
	switch {
	case key == physical.WorkspaceKey:
		return lit(a.ws[ws])
	case key == "id":
		return lit(a.ids[t.Key+ws])
	case key == physical.AuthorKey:
		return lit(a.staff[ws])
	}
	for _, fk := range t.ForeignKeys {
		if fk.Columns[len(fk.Columns)-1] != key {
			continue
		}
		if fk.RefTable == physical.MembersTable {
			return lit(a.staff[ws])
		}
		return lit(a.ids[fk.RefTable+ws])
	}
	return a.values[t.Key][key]
}

// value is own for a try, which may be without a workspace.
func (a *attack) value(t *physical.Table, key, ws string) string { return a.own(t, key, a.home(ws)) }

// theirs makes the row of ws of t p's own. Of a join table it is the record
// that has somebody who added it.
func (a *attack) theirs(p *person, t *physical.Table, ws string) string {
	record := a.Schema.Table(t.Model)
	return "UPDATE " + tableName(record) + " SET " + column(record, physical.AuthorKey) + " = " + lit(p.id) + " WHERE " + column(record, physical.WorkspaceKey) + " = " + lit(a.ws[ws]) + end
}

// without deletes, as the owner, the row of ws of t and what holds it.
func (a *attack) without(t *physical.Table, ws string) string {
	if ws == none || !inWorkspace(t) {
		return ""
	}
	return a.dependents(t, ws) + "DELETE FROM " + tableName(t) + " WHERE " + column(t, physical.WorkspaceKey) + " = " + lit(a.ws[ws]) + end
}

// dependents empties, in ws, every table with a row that needs one of t. A link
// that may be empty needs nothing: it is emptied, and its row stays.
func (a *attack) dependents(t *physical.Table, ws string) string {
	if ws == none || !inWorkspace(t) {
		return ""
	}
	needs := a.holders(t)
	var b, loose strings.Builder
	for i := len(a.order) - 1; i >= 0; i-- {
		o := a.order[i]
		if !inWorkspace(o) {
			continue
		}
		where := " WHERE " + column(o, physical.WorkspaceKey) + " = " + lit(a.ws[ws]) + end
		for _, fk := range o.ForeignKeys {
			if k := fk.Columns[len(fk.Columns)-1]; needs[fk.RefTable] && !o.Column(k).NotNull && !(o == t && fk.RefTable == t.Key) {
				loose.WriteString("UPDATE " + tableName(o) + " SET " + column(o, k) + " = NULL" + where)
			}
		}
		if needs[o.Key] && o != t {
			b.WriteString("DELETE FROM " + tableName(o) + where)
		}
	}
	return loose.String() + b.String()
}

// holders are the keys of t and of every table with a row that needs one of these.
func (a *attack) holders(t *physical.Table) map[string]bool {
	needs := map[string]bool{t.Key: true}
	for range a.order { // until nothing is added
		for _, o := range a.order {
			for _, fk := range o.ForeignKeys {
				if needs[fk.RefTable] && o.Column(fk.Columns[len(fk.Columns)-1]).NotNull {
					needs[o.Key] = true
				}
			}
		}
	}
	return needs
}

// lost: whether column key of a new row of t would lead to a row that without
// deletes, as that one needs a row of t itself.
func (a *attack) lost(t *physical.Table, key string) bool {
	to := a.target(t, key)
	return to != nil && to != t && a.holders(t)[to.Key]
}

// sample finds a value for each column of t that has none of its own.
func (a *attack) sample(t *physical.Table) error {
	a.values[t.Key] = map[string]string{}
	for _, c := range t.Columns {
		if c.Key == "id" || a.own(t, c.Key, a1) != "" {
			continue
		}
		fits, err := a.fitting(1, nil, append(slices.Clone(a.Samples[t.Model+"."+c.Key]), candidates(a.Cat, c)...), c)
		if err != nil {
			return err
		}
		v := ""
		if len(fits) > 0 {
			v = fits[0]
		}
		if v == "" {
			if c.NotNull {
				return errs.New(errs.AttackNeedsSample, "no example of its type fits %s.%s (%s); give one in the samples file: {%q: [...]}", t.Model, c.Key, c.Type, t.Model+"."+c.Key)
			}
			v = "NULL"
		}
		a.values[t.Key][c.Key] = v
	}
	return nil
}

// fitting are the first n of values, as SQL, that Postgres takes for each of
// cols, unlike each other and those of not.
func (a *attack) fitting(n int, not, values []string, cols ...*physical.Column) (out []string, err error) {
	for _, v := range values {
		if len(out) == n {
			break
		}
		all := true
		for _, c := range cols {
			check, name := c.Check, physical.Quote(c.Name)
			if check == "" {
				check = "true"
			}
			for _, o := range slices.Concat(not, out) {
				check += ") IS NOT FALSE AND (pg_catalog.to_jsonb(" + name + ") IS DISTINCT FROM pg_catalog.to_jsonb(" + o + "::" + c.Type + ")"
			}
			var ok bool
			sp, err := a.tx.Begin(a.ctx)
			if err != nil {
				return nil, err
			}
			err = sp.QueryRow(a.ctx, "SELECT "+name+" IS NOT NULL AND ("+check+") IS NOT FALSE FROM (SELECT "+lit(v)+"::"+c.Type+" AS "+name+") r").Scan(&ok)
			if undo := sp.Rollback(a.ctx); undo != nil {
				return nil, undo
			}
			if all = all && err == nil && ok; !all {
				break
			}
		}
		if all {
			out = append(out, lit(v))
		}
	}
	return out, nil
}

// edit is a column of a table that may be changed, and another value for it: ""
// for a link that needs another row.
type edit struct{ key, value string }

// statusSamples finds what the tries of the rules on a status need besides: a
// value that a field and the one it matches can both have, other values for what
// is unique or compared, and what to change a row with.
func (a *attack) statusSamples() error {
	a.more, a.edits = map[string]map[string][]string{}, map[string][]edit{}
	if !slices.ContainsFunc(a.Schema.Tables, func(t *physical.Table) bool { return t.Status != nil }) && !slices.ContainsFunc(a.Roles.Rights(), func(r access.Right) bool { return r.Linked }) {
		return nil
	}
	given := func(t *physical.Table, key string) []string { return a.Samples[t.Model+"."+key] }
	for _, t := range a.Schema.Tables {
		a.more[t.Key] = map[string][]string{}
	}
	for _, t := range a.Schema.Tables {
		if t.Status == nil {
			continue
		}
		for _, m := range t.Status.Matches {
			c, of := t.Column(m.Field), a.target(t, m.Link)
			if a.isLink(t, m.Field) {
				continue // both lead to the row of the workspace
			}
			fits, err := a.fitting(1, nil, slices.Concat(given(t, m.Field), given(of, m.Of), candidates(a.Cat, c), candidates(a.Cat, of.Column(m.Of))), c, of.Column(m.Of))
			if err != nil {
				return err
			}
			switch {
			case len(fits) > 0:
				a.values[t.Key][m.Field] = fits[0]
			case !c.NotNull && !of.Column(m.Of).NotNull:
				a.values[t.Key][m.Field] = "NULL"
			default:
				return errs.New(errs.AttackNeedsSample, "no example of its type fits both %s.%s and %s.%s; give one in the samples file: {%q: [...]}", t.Model, m.Field, of.Model, m.Of, t.Model+"."+m.Field)
			}
		}
	}
	// others are values unlike the one that the rows have.
	others := func(t *physical.Table, key string, n int) error {
		if a.isLink(t, key) || key == "id" || key == physical.WorkspaceKey || len(a.more[t.Key][key]) >= n {
			return nil
		}
		var not []string
		if v := a.values[t.Key][key]; v != "NULL" {
			not = []string{v}
		}
		c := t.Column(key)
		list := append(slices.Clone(given(t, key)), candidates(a.Cat, c)...)
		if len(c.Values) == 0 {
			list = append(list, variants(list)...)
		}
		fits, err := a.fitting(n, not, list, c)
		if err != nil {
			return err
		}
		a.more[t.Key][key] = fits
		return nil
	}
	for _, t := range a.Schema.Tables {
		for _, u := range t.Uniques {
			for _, k := range u.Columns {
				if err := others(t, k, 6); err != nil {
					return err
				}
			}
		}
		if t.Status == nil {
			continue
		}
		for _, m := range t.Status.Matches {
			if err := others(a.target(t, m.Link), m.Of, 2); err != nil {
				return err
			}
		}
		if len(t.Status.Change) == 0 || t.Key != t.Model {
			continue
		}
		var links []edit // last, as their rows have rules of their own
		for _, k := range writable(t, models.SetLater) {
			// A status that has moves or needs is tried by them.
			if t.Status.Moves[k] != nil || on(t.Status.Change, "", k) != nil || slices.ContainsFunc(t.Status.Needs, func(n models.Need) bool { return n.Status == k }) {
				continue
			}
			if err := others(t, k, 1); err != nil {
				return err
			}
			if more := a.more[t.Key][k]; len(more) > 0 {
				a.edits[t.Key] = append(a.edits[t.Key], edit{k, more[0]})
			} else if !t.Column(k).NotNull && a.isLink(t, k) {
				links = append(links, edit{k, "NULL"})
			} else if !t.Column(k).NotNull && a.own(t, k, a1) != "NULL" {
				a.edits[t.Key] = append(a.edits[t.Key], edit{k, "NULL"})
			} else if a.isLink(t, k) {
				of := a.target(t, k)
				if _, ok := allowed(t, k, of); ok {
					links = append(links, edit{key: k})
				} else {
					a.note(t, "whether change binds %s: add and change allow no row of %s in common", k, of.Key)
				}
			} else if len(t.Column(k).Values) > 0 {
				a.note(t, "whether change binds %s: there is no other value for it", k)
			} else {
				a.note(t, "whether change binds %s: give another value for it in the samples file: {%q: [...]}", k, t.Model+"."+k)
			}
		}
		a.edits[t.Key] = append(a.edits[t.Key], links...)
	}
	return nil
}

// variants are values much like those of list: one with a number behind it, or in
// place of its last digit, is often still one of its type.
func variants(list []string) (out []string) {
	for _, v := range list {
		last := strings.LastIndexAny(v, "0123456789")
		for _, n := range "123456789" {
			if last >= 0 {
				out = append(out, v[:last]+string(n)+v[last+1:])
			}
			out = append(out, v+string(n), string(n)+v)
		}
	}
	return out
}

// candidates are values that may fit c, as text: the examples of its own type,
// then those of every type that Postgres stores the same way.
func candidates(cat *catalog.Catalog, c *physical.Column) []string {
	if of, ok := strings.CutSuffix(c.Type, "[]"); ok {
		out := []string{"{}"}
		each := candidates(cat, &physical.Column{Type: of})
		for _, n := range sizes(c.Check) {
			for _, e := range each {
				q := `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(e) + `"`
				out = append(out, "{"+strings.Repeat(q+",", n-1)+q+"}")
			}
		}
		return out
	}
	out := slices.Clone(c.Values)
	add := func(t *catalog.Type) {
		for _, e := range t.Examples {
			out = append(out, e)
			if t.PG.Type == "bytea" {
				if _, err := hex.DecodeString(e); err == nil {
					out = append(out, `\x`+e)
				}
				if b, err := base64.StdEncoding.DecodeString(e); err == nil {
					out = append(out, `\x`+hex.EncodeToString(b))
				}
			}
		}
	}
	if name, ok := strings.CutPrefix(c.Type, "scalars."); ok {
		if t, ok := cat.Lookup(name); ok {
			add(t)
		}
	}
	base, _, _ := strings.Cut(c.Type, "(")
	for _, t := range cat.Sorted() {
		if t.PG.Type == base {
			add(t)
		}
	}
	for _, n := range sizes(c.Check) { // a text, list or object of that size
		keys := make([]string, n)
		for i := range keys {
			keys[i] = fmt.Sprintf(`"k%d":1`, i+1)
		}
		out = append(out, strings.Repeat("a", n), "["+strings.Repeat("1,", n-1)+"1]", "{"+strings.Join(keys, ",")+"}")
	}
	for _, m := range limit.FindAllStringSubmatch(c.Check, -1) { // a number at a limit, or beside it
		out = append(out, m[1])
		if at, ok := new(big.Rat).SetString(m[1]); ok && len(m[1]) < 50 && !strings.ContainsAny(m[1], "eE") {
			for _, by := range []int64{1, 10, 100, 1000} {
				step := big.NewRat(1, by)
				out = append(out, decimal(new(big.Rat).Add(at, step)), decimal(new(big.Rat).Sub(at, step)))
			}
		}
	}
	return out
}

var (
	size  = regexp.MustCompile(`[<>]= ([0-9]+)`)
	limit = regexp.MustCompile(`[<>]=? '([^']+)'::`)
)

// sizes are the numbers of characters, items or keys that a check names.
func sizes(check string) (out []int) {
	for _, m := range size.FindAllStringSubmatch(check, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n < 1000 {
			out = append(out, n)
		}
	}
	return out
}

func decimal(r *big.Rat) string {
	if r.IsInt() {
		return r.Num().String()
	}
	return strings.TrimRight(r.FloatString(30), "0")
}

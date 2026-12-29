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

	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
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
		if c.First == "" {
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
	return "UPDATE " + tableName(record) + " SET " + column(record, physical.AuthorKey) + " = " + lit(p.id) + " WHERE " + column(record, physical.WorkspaceKey) + " = " + lit(a.ws[ws]) + "; "
}

// without deletes, as the owner, the row of ws of t and what holds it.
func (a *attack) without(t *physical.Table, ws string) string {
	if ws == none || !inWorkspace(t) {
		return ""
	}
	return a.dependents(t, ws) + "DELETE FROM " + tableName(t) + " WHERE " + column(t, physical.WorkspaceKey) + " = " + lit(a.ws[ws]) + "; "
}

// dependents empties, in ws, every table with a row that needs one of t.
func (a *attack) dependents(t *physical.Table, ws string) string {
	if ws == none || !inWorkspace(t) {
		return ""
	}
	needs := map[string]bool{t.Key: true}
	for range a.order { // until nothing is added
		for _, o := range a.order {
			for _, fk := range o.ForeignKeys {
				if needs[fk.RefTable] {
					needs[o.Key] = true
				}
			}
		}
	}
	var b, loose strings.Builder
	for i := len(a.order) - 1; i >= 0; i-- {
		o := a.order[i]
		if !needs[o.Key] || !inWorkspace(o) {
			continue
		}
		where := " WHERE " + column(o, physical.WorkspaceKey) + " = " + lit(a.ws[ws]) + "; "
		for _, fk := range o.ForeignKeys { // links that may be empty hold nothing, also in a circle
			if k := fk.Columns[len(fk.Columns)-1]; needs[fk.RefTable] && !o.Column(k).NotNull && o.Key != t.Key {
				loose.WriteString("UPDATE " + tableName(o) + " SET " + column(o, k) + " = NULL" + where)
			}
		}
		if o.Key != t.Key {
			b.WriteString("DELETE FROM " + tableName(o) + where)
		}
	}
	return loose.String() + b.String()
}

// sample finds a value for each column of t that has none of its own.
func (a *attack) sample(t *physical.Table) error {
	a.values[t.Key] = map[string]string{}
	for _, c := range t.Columns {
		if c.Key == "id" || a.own(t, c.Key, a1) != "" {
			continue
		}
		v, err := a.fitting(c, a.Samples[t.Model+"."+c.Key])
		if err != nil {
			return err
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

// fitting is the first candidate that Postgres takes for c, "" for none.
func (a *attack) fitting(c *physical.Column, given []string) (string, error) {
	check := c.Check
	if check == "" {
		check = "true"
	}
	for _, v := range append(slices.Clone(given), candidates(a.Cat, c)...) {
		var ok bool
		sp, err := a.tx.Begin(a.ctx)
		if err != nil {
			return "", err
		}
		err = sp.QueryRow(a.ctx, "SELECT "+physical.Quote(c.Name)+" IS NOT NULL AND ("+check+") IS NOT FALSE FROM (SELECT "+lit(v)+"::"+c.Type+" AS "+physical.Quote(c.Name)+") r").Scan(&ok)
		if undo := sp.Rollback(a.ctx); undo != nil {
			return "", undo
		}
		if err == nil && ok {
			return lit(v), nil
		}
	}
	return "", nil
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

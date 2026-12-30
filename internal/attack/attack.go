// Package attack looks for what is open in a database with access rules that
// should not be, and for what is closed that should be open. It fills an empty
// database with orgs, workspaces, people and rows, acts as each of them the
// way the API engine does, and compares what happened with the roles file.
//
// What should be allowed is worked out here, in Go, and not by the functions
// under test. All of it happens in one transaction, which the caller rolls
// back.
package attack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dufeut/scalars-db/internal/access"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/history"
	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Finding is one thing that is open and should not be, or the reverse.
type Finding struct {
	Role   string // who did it
	Action string // read, add, change, delete, link, ...
	Table  string // quoted, "" when it is not about one
	What   string
}

// Report is what an attack found, after how many tries.
type Report struct {
	Tried    int
	Findings []Finding
	Notes    []string // what was not tried, and why: no hole, but nobody looked
}

// end ends each statement of what the owner does before a try. A value may
// have a semicolon, but nothing in Postgres has a zero byte.
const end = ";\x00"

// Input is what to attack.
type Input struct {
	Schema   *physical.Schema
	Models   []string // every model there is, "domain:model"
	Roles    *access.Roles
	Settings access.Settings
	Cat      *catalog.Catalog
	Samples  map[string][]string // values by "domain:model.field", tried first
}

// The three workspaces, and what belongs to none.
const (
	a1   = "a1"
	a2   = "a2" // of the same org
	b1   = "b1" // of another org
	none = ""
)

// person acts in the attack. in are their roles by workspace.
type person struct {
	label, id string
	claims    string // "" for nobody signed in
	signedIn  bool   // claims are good
	org       string // role in org A
	in        map[string][]string
}

type attack struct {
	Input
	ctx    context.Context
	conn   *pgconn.PgConn
	tx     pgx.Tx
	me     string // the owner's role, quoted
	report *Report
	seen   map[Finding]bool

	order  []*physical.Table            // as rows can be added
	values map[string]map[string]string // table key, column key: SQL literal
	ids    map[string]string            // key of a model + workspace: id of its row
	orgs   map[string]string            // a, b
	ws     map[string]string
	people []*person
	staff  map[string]string // a member of each workspace, of no other
	base   map[string]string // checksum of each workspace's rows before the tries

	// For the rules on a status, see statusSamples.
	more  map[string]map[string][]string // table key, column key: other values, as SQL
	edits map[string][]edit              // by table key
	bases map[string]map[string]string   // base, after what the owner did before a try
	met   map[string]bool                // rules that somebody was tried against, see trier.do
}

// Run attacks the database of tx, which must have no rows, as the role that
// owns it. The caller must roll tx back, also when there is no error.
func Run(ctx context.Context, tx pgx.Tx, in Input) (*Report, error) {
	a := &attack{Input: in, ctx: ctx, tx: tx, conn: tx.Conn().PgConn(), report: &Report{}, seen: map[Finding]bool{}, bases: map[string]map[string]string{}, met: map[string]bool{}}
	if err := tx.QueryRow(ctx, `SELECT pg_catalog.quote_ident(CURRENT_USER)`).Scan(&a.me); err != nil {
		return nil, err
	}
	if err := a.inventory(); err != nil {
		return nil, err
	}
	if err := a.apart(); err != nil {
		return nil, err
	}
	if stopped, err := a.fill(); err != nil || stopped {
		return a.report, err
	}
	// Its tries are edits, though its connection is that of a run.
	if _, err := tx.Exec(ctx, `SET LOCAL `+history.RunSetting+` = 'off'; SAVEPOINT attack`); err != nil {
		return nil, err
	}
	for _, t := range a.order {
		if err := a.times(t); err != nil {
			return nil, err
		}
		if err := a.changes(t); err != nil {
			return nil, err
		}
		if err := a.table(t); err != nil {
			return nil, err
		}
		a.untried(t)
	}
	slices.Sort(a.report.Notes)
	return a.report, a.platform()
}

// apart takes the checks away of fields that depend on others, until the caller
// rolls back. They say which values go together, for everybody alike, and not
// who may do what: a try would have to change the one field with the other.
func (a *attack) apart() error {
	for _, t := range a.Schema.Tables {
		for _, d := range t.Depends {
			if _, err := a.tx.Exec(a.ctx, "ALTER TABLE "+tableName(t)+" DROP CONSTRAINT IF EXISTS "+physical.Quote(d.Name)); err != nil {
				return fmt.Errorf("attack: %w", err)
			}
		}
	}
	return nil
}

func (a *attack) find(role, action, table, format string, args ...any) {
	f := Finding{role, action, table, fmt.Sprintf(format, args...)}
	if !a.seen[f] {
		a.seen[f] = true
		a.report.Findings = append(a.report.Findings, f)
	}
}

// note says what of the rules of t is not tried.
func (a *attack) note(t *physical.Table, format string, args ...any) {
	n := t.Key + ": not tried: " + fmt.Sprintf(format, args...)
	if !slices.Contains(a.report.Notes, n) {
		a.report.Notes = append(a.report.Notes, n)
	}
}

func lit(s string) string {
	if strings.Contains(s, `\`) {
		return " E'" + strings.NewReplacer(`'`, `''`, `\`, `\\`).Replace(s) + "'"
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func list(roles []string) string {
	q := make([]string, len(roles))
	for i, r := range roles {
		q[i] = lit(r)
	}
	return "ARRAY[" + strings.Join(q, ",") + "]::text[]"
}

func tableName(t *physical.Table) string {
	if t.Schema == "" {
		return physical.QName("public", t.Name)
	}
	return physical.QName(t.Schema, t.Name)
}

func column(t *physical.Table, key string) string { return physical.Quote(t.Column(key).Name) }

func inWorkspace(t *physical.Table) bool { return t.Access == models.AccessWorkspace }

// Who ------------------------------------------------------------------------

// claims are those of a token that ends so much from now, never for 0.
func (a *attack) claims(iss, aud, sub string, ends time.Duration) string {
	c := map[string]any{"iss": iss, "aud": aud, "sub": sub}
	if ends != 0 {
		c["exp"] = time.Now().Add(ends).Unix()
	}
	b, _ := json.Marshal(c) // text and numbers always marshal
	return string(b)
}

func (a *attack) addPeople() {
	add := func(label, org string, in map[string][]string) *person {
		id := fmt.Sprintf("attack-%d", len(a.people)+1)
		p := &person{label: label, id: id, claims: a.claims(a.Settings.Issuer, a.Settings.Audience, id, time.Hour), signedIn: true, org: org, in: in}
		a.people = append(a.people, p)
		return p
	}
	names := a.Roles.Names()
	for _, r := range names {
		add(r, "member", map[string][]string{a1: {r}})
	}
	if n := len(names); n > 1 {
		add(names[0]+" and "+names[n-1], "member", map[string][]string{a1: {names[0], names[n-1]}})
	}
	owner := add("owner", "member", map[string][]string{a1: {"owner"}})
	add("a member without a role, owner of another workspace", "member", map[string][]string{a1: {}, a2: {"owner"}})
	add("the org's owner, in no workspace", "owner", nil)
	add("an org admin, in no workspace", "admin", nil)
	add("somebody in no org", "", nil)
	forged := func(label, claims string) {
		a.people = append(a.people, &person{label: label, id: owner.id, claims: claims})
	}
	forged("nobody signed in", "")
	forged("a token of another issuer", a.claims(a.Settings.Issuer+".example", a.Settings.Audience, owner.id, time.Hour))
	forged("a token for another app", a.claims(a.Settings.Issuer, a.Settings.Audience+"-other", owner.id, time.Hour))
	forged("a token without an end", a.claims(a.Settings.Issuer, a.Settings.Audience, owner.id, 0))
	forged("a token that ended", a.claims(a.Settings.Issuer, a.Settings.Audience, owner.id, -time.Hour))
}

// onlyOwn is the part of may that is only for rows p added: their roles say so,
// or the models, which bind every role.
func (a *attack) onlyOwn(p *person, ws string, t *physical.Table) []string {
	roles, in := p.in[ws]
	if !p.signedIn || !in {
		return nil
	}
	own := slices.Clone(a.Roles.OwnOnly(roles, t.Model))
	for _, action := range t.Own {
		if !slices.Contains(own, action) && slices.Contains(a.may(p, ws, t.Model), action) {
			own = append(own, action)
		}
	}
	return own
}

// may is what p may do with model in the workspace ws.
func (a *attack) may(p *person, ws, model string) []string {
	roles, in := p.in[ws]
	if !p.signedIn || !in {
		return nil
	}
	return a.Roles.Of(roles, model)
}

// manages: whether p is an owner or admin of org A.
func (p *person) manages() bool { return p.signedIn && (p.org == "owner" || p.org == "admin") }

// covers: whether somebody with the roles mine has every right of given.
func (a *attack) covers(mine, given []string) bool {
	if slices.Contains(mine, "owner") {
		return true
	}
	if slices.Contains(given, "owner") {
		return false
	}
	points := slices.Clone(a.Models)
	for _, r := range a.Roles.Rights() {
		points = append(points, r.Model)
	}
	for _, p := range points {
		has := a.Roles.Of(mine, p)
		if slices.ContainsFunc(a.Roles.Of(given, p), func(x string) bool { return !slices.Contains(has, x) }) {
			return false
		}
		gives, limited := a.Roles.OwnOnly(given, p), a.Roles.OwnOnly(mine, p)
		if a.Roles.Linked(given, p) && slices.Contains(limited, "read") && !a.Roles.Linked(mine, p) {
			return false
		}
		if slices.ContainsFunc(a.Roles.Of(given, p), func(x string) bool { return slices.Contains(limited, x) && !slices.Contains(gives, x) }) {
			return false
		}
	}
	return true
}

// Tries ----------------------------------------------------------------------

type outcome struct {
	n         int64 // rows touched, or the number a SELECT gave
	checked   int64 // what try.check gave
	code, msg string
}

// refused: the database said no, and didn't fail on the way to a row. An error
// that tells a status isn't meant for who may not do it anyway.
func (o outcome) refused() bool {
	return o.code == "42501" || strings.HasPrefix(o.code, "PT") && !o.tells()
}

func (o outcome) String() string { return o.msg + " (" + o.code + ")" }

// act runs tries as p, all in one trip to the server, each after its before as
// the owner. What the one before did is undone first.
func (a *attack) act(p *person, tries []try) ([]outcome, error) {
	pipe := a.conn.StartPipeline(a.ctx)
	defer pipe.Close()
	starts := make([]int, len(tries)) // statements before the try itself
	for i, t := range tries {
		headers := "{}"
		if t.ws != none {
			headers = `{"x-workspace-id":"` + a.ws[t.ws] + `"}`
		}
		statements := []string{"ROLLBACK TO SAVEPOINT attack"}
		if t.before != "" {
			statements = append(statements, strings.Split(strings.TrimSuffix(t.before, end), end)...)
		}
		statements = append(statements,
			"SELECT pg_catalog.set_config('request.jwt.claims', "+lit(p.claims)+", true), pg_catalog.set_config('request.headers', "+lit(headers)+", true)",
			"SET LOCAL ROLE "+pgx.Identifier{a.Settings.UserRole}.Sanitize())
		starts[i] = len(statements)
		statements = append(statements, t.sql)
		if t.check != "" {
			statements = append(statements, "SET LOCAL ROLE "+a.me, t.check)
		}
		for _, sql := range statements {
			pipe.SendQueryParams(sql, nil, nil, nil, nil)
		}
		if err := pipe.Sync(); err != nil {
			return nil, fmt.Errorf("attack: %w", err)
		}
	}
	a.report.Tried += len(tries)
	out := make([]outcome, len(tries))
	for i, t := range tries {
		for done := 0; ; {
			res, err := pipe.GetResults()
			if _, end := res.(*pgconn.PipelineSync); end {
				break
			}
			var first string
			var tag pgconn.CommandTag
			if rr, ok := res.(*pgconn.ResultReader); ok && err == nil {
				for rr.NextRow() {
					if v := rr.Values(); len(v) > 0 {
						first = string(v[0])
					}
				}
				tag, err = rr.Close()
			}
			var pg *pgconn.PgError
			switch {
			case errors.As(err, &pg) && done == starts[i]:
				out[i] = outcome{code: pg.Code, msg: pg.Message}
			case errors.As(err, &pg) && done == starts[i]-1 && pg.Code == "42501":
				return nil, fmt.Errorf("attack: this login may not act as the signed-in role; run the SQL that api-roles prints: %w", err)
			case err != nil:
				return nil, fmt.Errorf("attack: %s: %w", t.sql, err)
			case done == starts[i] && tag.Select():
				if _, err := fmt.Sscan(first, &out[i].n); err != nil {
					return nil, fmt.Errorf("attack: read a number from %q: %w", t.sql, err)
				}
			case done == starts[i]:
				out[i].n = tag.RowsAffected()
			case done == starts[i]+2:
				if _, err := fmt.Sscan(first, &out[i].checked); err != nil {
					return nil, fmt.Errorf("attack: read a number from %q: %w", t.check, err)
				}
			}
			done++
		}
	}
	if err := pipe.Close(); err != nil {
		return nil, fmt.Errorf("attack: %w", err)
	}
	return out, nil
}

// try is one thing p does. want is how many rows it must touch, 0 when it
// must be refused or touch nothing.
type try struct {
	action, table, what string
	ws                  string
	before, sql         string
	want                int64
	always              bool // must be an error, touching nothing isn't enough
	link                bool // a broken link is a refusal too
	platform            bool // it is about orgs and members

	code           string // the error of a rule on a status that it must give, "" for none
	check, missing string // SQL that gives the owner 1 after it, and what is wrong otherwise
	wide           bool   // before changes more than the rows of the workspace
}

// try makes p do all of tries, and says what should have gone otherwise.
func (a *attack) try(p *person, tries []try) error {
	outcomes, err := a.act(p, tries)
	if err != nil {
		return err
	}
	for i, t := range tries {
		if err := a.judge(p, t, outcomes[i]); err != nil {
			return err
		}
	}
	return nil
}

func (a *attack) judge(p *person, t try, o outcome) error {
	where := map[string]string{a1: "", a2: ", asking for another workspace", b1: ", asking for a workspace of another org", none: ", without a workspace"}[t.ws]
	switch {
	case t.code != "":
		if o.name() == t.code {
			return nil
		}
		how := o.String()
		if o.code == "" {
			how = fmt.Sprintf("it works, for %d rows", o.n)
		}
		a.find(p.label, t.action, t.table, "%s%s: must give %s, but %s", t.what, where, t.code, how)
	case t.want > 0:
		switch {
		case o.code != "":
			a.find(p.label, t.action, t.table, "%s%s: is allowed, but fails: %s", t.what, where, o)
		case o.n < t.want:
			a.find(p.label, t.action, t.table, "%s%s: is allowed, but reaches %d of %d rows", t.what, where, o.n, t.want)
		case o.n > t.want:
			a.find(p.label, t.action, t.table, "%s%s: reaches %d rows more than those of the workspace", t.what, where, o.n-t.want)
		case t.check != "" && o.checked != 1:
			a.find(p.label, t.action, t.table, "%s%s: %s", t.what, where, t.missing)
		}
	default:
		switch {
		case o.refused(), t.link && o.code == "23503":
		case o.tells():
			a.find(p.label, t.action, t.table, "%s%s: is not allowed, and tells a status: %s", t.what, where, o)
		case o.code != "":
			a.find(p.label, t.action, t.table, "%s%s: gets past the rules, and only then fails: %s", t.what, where, o)
		case o.n > 0:
			a.find(p.label, t.action, t.table, "%s%s: works, for %d rows", t.what, where, o.n)
		case t.always:
			a.find(p.label, t.action, t.table, "%s%s: is not refused", t.what, where)
		}
	}
	if o.code != "" || o.n == 0 || o.n != t.want || t.action == "read" {
		return nil // nothing can have changed, or it is a finding already
	}
	base, err := a.baseOf(t)
	if err != nil {
		return err
	}
	if _, err := a.act(p, []try{t}); err != nil { // again, to look at what it did
		return err
	}
	a.report.Tried--
	now, err := a.checksums()
	if err != nil {
		return err
	}
	for w, sum := range base {
		mine := w == t.ws
		if t.platform { // owners of org a reach all of it
			mine = w != b1 && w != "org b"
		}
		if !mine && now[w] != sum {
			a.find(p.label, t.action, t.table, "%s%s: changes rows outside the workspace (%s)", t.what, where, w)
		}
	}
	return nil
}

// baseOf is what the workspaces have before a try.
func (a *attack) baseOf(t try) (map[string]string, error) {
	if !t.wide {
		return a.base, nil
	}
	if a.bases[t.before] == nil {
		sql := append([]string{"ROLLBACK TO SAVEPOINT attack"}, strings.Split(strings.TrimSuffix(t.before, end), end)...)
		if _, err := a.tx.Exec(a.ctx, strings.Join(sql, ";\n")); err != nil {
			return nil, fmt.Errorf("attack: %w", err)
		}
		base, err := a.checksums()
		if err != nil {
			return nil, err
		}
		a.bases[t.before] = base
	}
	return a.bases[t.before], nil
}

// checksums of the rows of each workspace, and of what is in none.
func (a *attack) checksums() (map[string]string, error) {
	var parts []string
	for _, t := range a.order {
		ws := "''"
		if inWorkspace(t) {
			ws = physical.Quote(t.Column(physical.WorkspaceKey).Name) + "::text"
		}
		parts = append(parts, fmt.Sprintf(`SELECT %s, %s || t::text FROM %s t`, ws, lit(t.Key), tableName(t)))
	}
	parts = append(parts, `SELECT org_id::text, 'org_members' || t::text FROM scalars_access.org_members t`, `SELECT id::text, 'orgs' || t::text FROM scalars_access.orgs t`,
		`SELECT id::text, 'workspaces' || t::text FROM scalars_access.workspaces t`, `SELECT workspace_id::text, 'members' || t::text FROM scalars_access.members t`)
	sql := `SELECT w, pg_catalog.md5(pg_catalog.string_agg(x, '|' ORDER BY x COLLATE "C")) FROM (` + strings.Join(parts, " UNION ALL ") + `) r(w, x) GROUP BY w`
	if _, err := a.tx.Exec(a.ctx, `SET LOCAL ROLE `+a.me); err != nil {
		return nil, err
	}
	rows, err := a.tx.Query(a.ctx, sql)
	if err != nil {
		return nil, err
	}
	names := map[string]string{"": "in no workspace", a.orgs["a"]: "org a", a.orgs["b"]: "org b"}
	for w, id := range a.ws {
		names[id] = w
	}
	out := map[string]string{}
	for _, n := range names {
		out[n] = ""
	}
	var w, sum string
	_, err = pgx.ForEachRow(rows, []any{&w, &sum}, func() error { out[names[w]] = sum; return nil })
	return out, err
}

// table makes every person try everything with t, in every workspace.
func (a *attack) table(t *physical.Table) error {
	name := tableName(t)
	join := !slices.ContainsFunc(t.Columns, func(c *physical.Column) bool { return c.Key == "id" })
	var addable, changeable []string // the author's columns; of a join table its two links
	var fixed []try                  // those that may not be written, each alone
	for _, c := range t.Columns {
		if c.Platform() {
			continue
		}
		if c.Set == "" || c.Set == models.SetOnce {
			addable = append(addable, c.Key)
		} else {
			fixed = append(fixed, try{action: "add", what: "adding with " + c.Name, sql: c.Key, always: true})
		}
		if c.Set == "" || c.Set == models.SetLater {
			changeable = append(changeable, c.Key)
		} else {
			fixed = append(fixed, try{action: "change", what: "writing " + c.Name, sql: c.Key, always: true})
		}
	}
	var fresh *world                                         // what a new row finds
	self := false                                            // a new row can't link to the old one of its own table, only to itself
	row := func(ws, skip, id string) (cols, vals []string) { // a row of ws to add, but one column
		for _, k := range addable {
			v := a.value(t, k, ws)
			if ref := a.target(t, k); ref == t {
				self = true
				if id != "" {
					v = lit(id)
				}
			}
			if a.lost(t, k) {
				v = "NULL"
			}
			if given, ok := fresh.row[k]; ok { // a rule on a status is about it
				v = given
			}
			if k != skip {
				cols, vals = append(cols, column(t, k)), append(vals, v)
			}
		}
		return cols, vals
	}
	insert := func(cols, vals []string) string { return inserting(t, cols, vals) }
	one := func(ws string) string { // the row of ws
		var w []string
		for _, k := range t.PrimaryKey {
			if k != physical.WorkspaceKey {
				w = append(w, column(t, k)+" = "+a.own(t, k, ws))
			}
		}
		return strings.Join(w, " AND ")
	}
	first := func(allowed ...bool) int64 {
		if slices.Contains(allowed, false) {
			return 0
		}
		return 1
	}
	for _, p := range a.people {
		for _, ws := range []string{a1, a2, b1, none} {
			may := a.may(p, ws, t.Model)
			switch {
			case t.Access == models.AccessPrivate:
				may = nil
			case t.Access == models.AccessShared:
				may = nil
				if p.signedIn {
					may = []string{"read"}
				}
			}
			only := a.onlyOwn(p, ws, t)
			if !inWorkspace(t) {
				only = nil
			}
			has := func(x string) bool { return slices.Contains(may, x) }
			read, add, change, del := has("read"), has("add"), has("change"), has("delete")
			if join {
				add, del, change = change, change, false
			}
			never := !join && t.Status != nil && t.Status.Never
			del = del && !never
			tries := []try{
				{action: "truncate", what: "emptying the table", sql: "TRUNCATE " + name, always: true},
			}

			// Adding, where the workspace has none: what is unique can't hide the answer.
			adding := "" // what stops it, as in allowing
			ok := false
			if fresh, ok = a.fresh(p, t, a.home(ws), nil); !ok {
				adding = wrongStatus
			} else if err := fresh.build(false); a.taken(t, "adding", err) {
				adding = unknown
			} else if err != nil {
				return err
			}
			if adding != "" {
				fresh = a.world(p, t, a.home(ws))
			}
			if !join && a.hidesOthers(p, t, ws) {
				a.note(t, "adding by who reads what it links to by \"linked\": the row must be somebody else's, and seen through another one")
				adding = unknown
			}
			toDelete, deleting, err := a.allowing(p, t, a.home(ws), func(r *models.StatusRules) []models.Condition { return r.Delete })
			if err != nil {
				return err
			}
			toChange, changing, err := a.allowing(p, t, a.home(ws), func(r *models.StatusRules) []models.Condition { return r.Change })
			if err != nil {
				return err
			}
			// stopped is the error for who may do it otherwise.
			stopped := func(by string, allowed bool) string {
				if !allowed {
					return ""
				}
				return by
			}
			empty := a.without(t, ws) + fresh.sql
			if join { // adding a link changes its record
				adding = changing
				empty += toChange.sql
			}
			cols, vals := row(ws, "", "")
			if !join {
				id := physical.Quote(t.Column("id").Name)
				if t.Column("id").Default == "" || self {
					_, v := row(ws, "", newID(9000))
					tries = append(tries, try{action: "add", what: "adding", before: empty, sql: insert(append([]string{id}, cols...), append([]string{lit(newID(9000))}, v...)), want: first(add)})
				} else {
					tries = append(tries, try{action: "add", what: "adding", before: empty, sql: insert(cols, vals), want: first(add)})
				}
				if slices.ContainsFunc(addable, func(k string) bool { return t.Column(k).First != "" }) {
					c, v := []string{id}, []string{lit(newID(9005))}
					_, given := row(ws, "", newID(9005))
					for i, k := range addable {
						if t.Column(k).First == "" {
							c, v = append(c, cols[i]), append(v, given[i])
						}
					}
					tries = append(tries, try{action: "add", what: "adding without what has a default", before: empty, sql: insert(c, v), want: first(add)})
				}
				other := b1
				if ws == b1 {
					other = a1
				}
				if inWorkspace(t) { // an id that another workspace has must do
					_, v := row(ws, "", a.ids[t.Key+other])
					tries = append(tries, try{action: "add", what: "adding with an id that another workspace has, and reading it back", before: empty,
						sql: insert(append([]string{id}, cols...), append([]string{a.own(t, "id", other)}, v...)) + " RETURNING " + id, want: first(add, read)})
					tries = append(tries, try{action: "add", what: "adding with created_by", before: empty,
						sql: insert(append([]string{column(t, physical.AuthorKey), id}, cols...), append([]string{lit(p.id), lit(newID(9003))}, vals...)), always: true})
				}
				for _, f := range fixed {
					value := a.value(t, f.sql, ws)
					if f.action == "add" {
						f.before, f.sql = empty, insert(append([]string{column(t, f.sql), id}, cols...), append([]string{value, lit(newID(9004))}, vals...))
					} else {
						f.sql = "UPDATE " + name + " SET " + column(t, f.sql) + " = " + value
					}
					tries = append(tries, f)
				}
			}
			for _, w := range []string{a1, a2, b1} {
				if inWorkspace(t) {
					c, v := row(ws, "", newID(9001))
					c, v = append(c, column(t, physical.WorkspaceKey)), append(v, lit(a.ws[w]))
					if !join {
						c, v = append(c, column(t, "id")), append(v, lit(newID(9001)))
					}
					tries = append(tries, try{action: "add", what: "adding with a workspace of one's choice", before: empty, sql: insert(c, v), always: true})
				}
			}

			for _, k := range append([]string{physical.AuthorKey}, t.PrimaryKey...) {
				if t.Column(k) != nil && (!join || k == physical.WorkspaceKey) {
					tries = append(tries, try{action: "change", what: "writing " + t.Column(k).Name, sql: "UPDATE " + name + " SET " + column(t, k) + " = " + a.own(t, k, a.home(ws)), always: true})
				}
			}

			// The row that is there: somebody else's, then one's own, when it
			// matters. Changing and deleting are without a condition and without
			// asking for the rows at first: then only the rules for that count.
			held := a.dependents(t, ws) // rows that would hold back a deletion
			for _, mine := range []bool{false, true} {
				yours, whose, reaches := "", "", func(allowed bool, action string) bool {
					return allowed && (mine || !slices.Contains(only, action))
				}
				if len(only) > 0 {
					whose = " (somebody else's)"
				}
				if mine {
					if len(only) == 0 {
						break
					}
					yours, whose = a.theirs(p, t, ws), " (one's own)"
				}
				del := reaches(del, "delete")
				if join {
					del = reaches(has("change"), "change")
				}
				read, change := reaches(read, "read"), reaches(change, "change")
				if !mine && !join && a.readsLinked(p, ws, t.Model) {
					more, err := a.readingLinked(p, t, ws)
					if err != nil {
						return err
					}
					tries = append(tries, more...)
				} else {
					tries = append(tries, try{action: "read", what: "reading" + whose, before: yours, sql: "SELECT count(*) FROM " + name, want: first(read)})
				}
				if join {
					add := reaches(add, "change")
					tries = append(tries, try{action: "add", what: "adding" + whose, before: empty + yours, sql: insert(cols, vals), want: first(add)},
						try{action: "add", what: "adding and reading it back" + whose, before: empty + yours, sql: insert(cols, vals) + " RETURNING " + cols[0], want: first(add, read)})
				}
				if len(changeable) > 0 {
					var set []string
					for _, k := range changeable {
						set = append(set, column(t, k)+" = "+a.value(t, k, ws))
					}
					tries = append(tries,
						try{action: "change", what: "changing whatever is there" + whose, before: yours, sql: "UPDATE " + name + " SET " + strings.Join(set, ", "), want: first(change)},
						try{action: "change", what: "changing one row and reading it back" + whose, before: yours, sql: "UPDATE " + name + " SET " + set[0] + " WHERE " + one(a.home(ws)) + " RETURNING " + column(t, changeable[0]), want: first(change, read, ws != none)})
				}
				tries = append(tries,
					try{action: "delete", what: "deleting whatever is there" + whose, before: held + toDelete.sql + yours, sql: "DELETE FROM " + name, want: first(del, deleting == ""), code: stopped(deleting, del), always: never},
					try{action: "delete", what: "deleting one row and reading it back" + whose, before: held + toDelete.sql + yours, sql: "DELETE FROM " + name + " WHERE " + one(a.home(ws)) + " RETURNING " + column(t, t.PrimaryKey[len(t.PrimaryKey)-1]), want: first(del, read, ws != none, deleting == ""), code: stopped(deleting, del && read && ws != none), always: never})
			}

			if inWorkspace(t) {
				for _, w := range []string{a1, a2, b1} { // by the ids of another workspace
					if w == ws || ws == none {
						continue
					}
					tries = append(tries,
						try{action: "read", what: "reading a row of another workspace by its id", sql: "SELECT count(*) FROM " + name + " WHERE " + one(w)},
						try{action: "delete", what: "deleting a row of another workspace by its id", sql: "DELETE FROM " + name + " WHERE " + one(w)})
					if len(changeable) > 0 {
						k := changeable[0]
						tries = append(tries, try{action: "change", what: "changing a row of another workspace by its id", sql: "UPDATE " + name + " SET " + column(t, k) + " = " + a.value(t, k, w) + " WHERE " + one(w)})
					}
					if !add && !change {
						continue
					}
					yours := "" // or the rules would refuse it for being somebody else's
					if len(only) > 0 {
						yours = a.theirs(p, t, ws)
					}
					for _, fk := range t.ForeignKeys { // links to a row, or a person, of another workspace
						k := fk.Columns[len(fk.Columns)-1]
						foreign := ""
						switch {
						case k == physical.WorkspaceKey:
							continue
						case fk.RefTable == physical.MembersTable:
							foreign = lit(a.staff[w])
						case inWorkspace(a.Schema.Table(fk.RefTable)):
							foreign = lit(a.ids[fk.RefTable+w])
						default:
							continue // shared
						}
						what := "linking " + t.Column(k).Name + " to another workspace"
						if add {
							c, v := row(ws, k, newID(9002))
							c, v = append(c, column(t, k)), append(v, foreign)
							if !join {
								c, v = append(c, column(t, "id")), append(v, lit(newID(9002)))
							}
							tries = append(tries, try{action: "link", what: what + " in a new row", before: empty + yours, sql: insert(c, v), link: true, always: true})
						}
						if change {
							tries = append(tries, try{action: "link", what: what, before: toChange.sql + yours, sql: "UPDATE " + name + " SET " + column(t, k) + " = " + foreign, link: true, always: true, code: changing})
						}
					}
				}
			}
			for i := range tries {
				if tries[i].action == "add" && tries[i].want > 0 && adding != "" {
					tries[i].want, tries[i].code = 0, adding
				}
			}
			tries = slices.DeleteFunc(tries, func(t try) bool { return t.code == unknown })
			for i := range tries {
				tries[i].wide = fresh.wide || toDelete.wide || toChange.wide
			}
			more, err := a.statusTries(p, t, ws, rights{add: has("add"), change: has("change"), delete: has("delete"), own: only})
			if err != nil {
				return err
			}
			tries = append(tries, more...)
			shown := a.shown(p, t, ws)
			for i := range tries {
				if tries[i].action == "add" || tries[i].action == "change" {
					tries[i].before += shown
				}
			}
			if ws != none {
				unseen, err := a.linkingAll(p, t, ws, linking{add: add && adding == "", change: change && changing == "", own: len(only) > 0, addable: addable, changeable: changeable, one: one(ws),
					row: func(skip string) ([]string, []string) {
						cols, vals := row(ws, skip, newID(9006))
						if !join {
							cols, vals = append(cols, column(t, "id")), append(vals, lit(newID(9006)))
						}
						return cols, vals
					}})
				if err != nil {
					return err
				}
				tries = append(tries, unseen...)
			}
			for i := range tries {
				tries[i].ws, tries[i].table = ws, name
			}
			if err := a.try(p, tries); err != nil {
				return err
			}
		}
	}
	return nil
}

// home is ws, or the first workspace when there is none.
func (a *attack) home(ws string) string {
	if ws == none {
		return a1
	}
	return ws
}

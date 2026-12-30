//go:build integration

package scalarsdb_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/dufeut/scalars-db/internal/catalog"
	driftpkg "github.com/dufeut/scalars-db/internal/drift"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/physical"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Files that are seen through what they are attached to: by a link to one, to
// many, from another domain, from their own model, and one that leads back.
const (
	linkedDesk = `{"ticket":{"title":"string","cover":{"type":"link","to":"file","nullable":true,"$db":{"on_delete":"set_null"}},"files":{"type":"link","to":"file","many":true}},
		"file":{"name":"string","about":{"type":"link","to":"ticket","nullable":true,"$db":{"on_delete":"set_null"}},"copy_of":{"type":"link","to":"file","nullable":true,"$db":{"on_delete":"set_null"}}}}`
	linkedShop  = `{"item":{"name":"string","photo":{"type":"link","to":"desk:file","nullable":true,"$db":{"on_delete":"set_null"}}}}`
	linkedRoles = `{"team":{"*":"full"},
		"viewer":{"*":"read","desk:file":{"read":"linked"}},
		"asker":{"desk:ticket":{"read":"own","add":"all","change":"own"},"desk:file":{"read":"linked","add":"all","change":"own","delete":"own"}},
		"seller":{"shop:item":"write","desk:file":{"read":"linked"}},
		"nothing":{"desk:file":{"read":"linked","add":"all"}},
		"circle":{"desk:*":{"read":"linked","add":"all"}},
		"private":{"desk:ticket":{"read":"own","add":"all","change":"own"},"desk:file":{"read":"own","add":"all"}},
		"blind":{"desk:ticket":{"read":"own","add":"all","change":"own"}}}`
)

func linkedBundle(more ...[2]string) []byte {
	domain := func(name, contents string) aStep {
		step := func(kind string) string {
			return `{"kind":"` + kind + `_domain","name":"` + name + `","contents":` + contents + `}`
		}
		return aStep{step("add"), step("remove")}
	}
	first := revision(append(slices.Clone(accessSteps), domain("desk", linkedDesk), domain("shop", linkedShop))...)
	return bundletest.Make("linked", append([][2]string{first}, more...)...)
}

type linkedDB struct {
	*testing.T
	pool *pgxpool.Pool
	ws   string
}

// newLinked is version 1 with people named like their roles, and files named
// for what leads to them.
func newLinked(t *testing.T, env string, raw []byte) *linkedDB {
	t.Helper()
	pool, _ := at.New(t, env)
	mustRun(t, pool, ownJob(raw, intp(1)))
	if _, err := scalarsdb.ApplyRoles(t.Context(), rolesOf(linkedRoles), false, pool); err != nil {
		t.Fatal(err)
	}
	ws, err := at.By("boss", "").One(pool, `SELECT workspace_id FROM scalars_access.create_org('A')`)
	if err != nil {
		t.Fatal(err)
	}
	d := &linkedDB{t, pool, ws}
	for _, p := range []string{"team", "viewer", "asker", "seller", "nothing", "circle", "private", "blind", "viewer+team"} {
		exec(t, pool, `INSERT INTO scalars_access.org_members SELECT id, $1, 'member' FROM scalars_access.orgs`, p)
		exec(t, pool, `INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES ($1, $2, $3)`, ws, p, strings.Split(p, "+"))
	}
	file := func(name, by string) {
		d.own(`INSERT INTO desk_file (workspace_id, name, created_by) VALUES ($1, $2, $3)`, ws, name, by)
	}
	for _, n := range []string{"loose", "cover", "many", "asked", "photo", "original", "original of viewer"} {
		file(n, "team")
	}
	file("viewer's", "viewer")
	d.own(`UPDATE desk_file SET copy_of_id = (SELECT id FROM desk_file WHERE name = 'original') WHERE name = 'cover'`)
	d.own(`UPDATE desk_file SET copy_of_id = (SELECT id FROM desk_file WHERE name = 'original of viewer') WHERE name = 'viewer''s'`)
	ticket := func(title, by string) {
		d.own(`INSERT INTO desk_ticket (workspace_id, title, created_by) VALUES ($1, $2, $3)`, ws, title, by)
	}
	ticket("team's", "team")
	ticket("asker's", "asker")
	d.own(`UPDATE desk_ticket SET cover_id = (SELECT id FROM desk_file WHERE name = 'cover') WHERE title = 'team''s'`)
	d.attach("team's", "many")
	d.attach("asker's", "asked")
	d.own(`INSERT INTO shop_item (workspace_id, name, photo_id, created_by) SELECT $1, 'lamp', id, 'team' FROM desk_file WHERE name = 'photo'`, ws)
	return d
}

func (d *linkedDB) own(sql string, args ...any) { d.Helper(); exec(d.T, d.pool, sql, args...) }

func (d *linkedDB) attach(ticket, file string) {
	d.Helper()
	d.own(`INSERT INTO desk_ticket_files (workspace_id, ticket_id, file_id) SELECT t.workspace_id, t.id, f.id FROM desk_ticket t, desk_file f WHERE t.title = $1 AND f.name = $2`, ticket, file)
}

func (d *linkedDB) id(table, column, name string) string {
	d.Helper()
	return one(d.T, d.pool, fmt.Sprintf(`SELECT id::text FROM %s WHERE %s = '%s'`, table, column, strings.ReplaceAll(name, "'", "''")))
}

func (d *linkedDB) file(name string) string   { d.Helper(); return d.id("desk_file", "name", name) }
func (d *linkedDB) ticket(name string) string { d.Helper(); return d.id("desk_ticket", "title", name) }

// sees checks which files who reads.
func (d *linkedDB) sees(who string, want ...string) {
	d.Helper()
	d.seesIn("desk_file", "name", who, want...)
}

func (d *linkedDB) seesIn(table, column, who string, want ...string) {
	d.Helper()
	got, err := at.By(who, d.ws).One(d.pool, fmt.Sprintf(`SELECT coalesce(string_agg(%[2]s, ', ' ORDER BY %[2]s COLLATE "C"), '') FROM %[1]s`, table, column))
	slices.Sort(want)
	if err != nil || got != strings.Join(want, ", ") {
		d.Errorf("%s sees %q, want %q (%v)", who, got, strings.Join(want, ", "), err)
	}
}

// does runs sql as who and undoes it unless keep.
func (d *linkedDB) does(who, sql, code string) string {
	d.Helper()
	msg := ""
	err := at.By(who, d.ws).Do(d.Context(), d.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(d.Context(), sql)
		if err == nil && tag.RowsAffected() == 0 {
			d.Errorf("%s: %s: no row", who, sql)
		}
		if err == nil {
			return errUndo
		}
		msg = err.Error()
		return err
	})
	if err == errUndo {
		err = nil
	}
	if got := at.Code(err); got != code {
		d.Errorf("%s: %s: %q, want %q (%v)", who, sql, got, code, err)
	}
	return msg
}

func (d *linkedDB) keeps(who, sql string) {
	d.Helper()
	if n, err := at.By(who, d.ws).Exec(d.pool, sql); err != nil || n == 0 {
		d.Errorf("%s: %s: %d rows, %v", who, sql, n, err)
	}
}

func TestLinkedReading(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		d := newLinked(t, env, linkedBundle())
		everything := []string{"loose", "cover", "many", "asked", "photo", "original", "original of viewer", "viewer's"}
		d.sees("boss", everything...)
		d.sees("team", everything...)
		d.sees("viewer+team", everything...)
		// Not the original of a cover: that is two links away.
		d.sees("viewer", "cover", "many", "asked", "photo", "viewer's", "original of viewer")
		d.sees("asker", "asked")
		d.sees("seller", "photo")
		d.sees("nothing")
		d.sees("private")
		d.sees("circle")

		// Both read by linked, and leading to each other: what one added counts.
		d.keeps("circle", `INSERT INTO desk_file (name) VALUES ('round')`)
		d.own(`UPDATE desk_file SET about_id = $1 WHERE name = 'round'`, d.ticket("team's"))
		d.sees("circle", "round")
		d.seesIn("desk_ticket", "title", "circle", "team's")
		d.own(`DELETE FROM desk_file WHERE name = 'round'`)

		// Gone with the last thing that leads to it.
		d.own(`UPDATE desk_ticket SET cover_id = NULL`)
		d.own(`DELETE FROM desk_ticket_files WHERE file_id = $1`, d.file("many"))
		d.sees("viewer", "asked", "photo", "viewer's", "original of viewer")
		d.own(`DELETE FROM desk_ticket WHERE title = 'asker''s'`)
		d.sees("viewer", "photo", "viewer's", "original of viewer")
		d.sees("asker")

		// The same ids mean nothing in another workspace.
		other, err := at.By("other", "").One(d.pool, `SELECT workspace_id FROM scalars_access.create_org('B')`)
		if err != nil {
			t.Fatal(err)
		}
		d.own(`INSERT INTO scalars_access.org_members SELECT org_id, 'viewer', 'member' FROM scalars_access.workspaces WHERE id = $1`, other)
		d.own(`INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES ($1, 'viewer', '{viewer}')`, other)
		if got, err := at.By("viewer", other).One(d.pool, `SELECT count(*)::text FROM desk_file`); err != nil || got != "0" {
			t.Errorf("in another workspace: %s, %v", got, err)
		}
		if _, err := at.By("other", d.ws).One(d.pool, `SELECT count(*)::text FROM desk_file`); at.Code(err) == "" {
			t.Error("somebody of another org reads")
		}
		if got, err := (at.Request{}).One(d.pool, `SELECT count(*)::text FROM desk_file`); at.Code(err) == "" {
			t.Errorf("nobody signed in reads %s", got)
		}
		if _, err := at.By("viewer", d.ws).One(d.pool, `SELECT count(*)::text FROM scalars_rules."desk:file linked"()`); at.Code(err) != refusedRight {
			t.Errorf("the function by itself: %v", err)
		}

		// Asked once, and not at all by who reads everything.
		plan := func(who string) string {
			t.Helper()
			var lines []string
			err := at.By(who, d.ws).Do(t.Context(), d.pool, func(tx pgx.Tx) error {
				rows, err := tx.Query(t.Context(), `EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) SELECT * FROM desk_file`)
				if err != nil {
					return err
				}
				lines, err = pgx.CollectRows(rows, pgx.RowTo[string])
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			at := slices.IndexFunc(lines, func(l string) bool {
				return strings.Contains(l, "ProjectSet") || strings.Contains(l, `desk:file linked`) && !strings.Contains(l, "Filter")
			})
			if at < 0 {
				t.Fatalf("the function isn't in\n%s", strings.Join(lines, "\n"))
			}
			return lines[at]
		}
		if got := plan("team"); !strings.Contains(got, "never executed") {
			t.Errorf("team: %s", got)
		}
		if got := plan("viewer"); !strings.Contains(got, "loops=1)") {
			t.Errorf("viewer: %s", got)
		}
	})
}

const linkRefused = `ERROR: new row violates row-level security policy for table "%s" (SQLSTATE 42501)`

// Who sees a file by what it is attached to could attach one to something of
// theirs, by its id, and read it then.
func TestLinkedHole(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		d := newLinked(t, env, linkedBundle())
		loose, cover, mine, asked := d.file("loose"), d.file("cover"), d.ticket("asker's"), d.file("asked")
		link := func(file string) string {
			return fmt.Sprintf(`INSERT INTO desk_ticket_files (ticket_id, file_id) VALUES ('%s', '%s')`, mine, file)
		}
		add := func(file string) string {
			return fmt.Sprintf(`INSERT INTO desk_ticket (title, cover_id) VALUES ('x', '%s')`, file)
		}
		change := func(file string) string {
			return fmt.Sprintf(`UPDATE desk_ticket SET cover_id = '%s' WHERE id = '%s'`, file, mine)
		}
		copies := func(file string) string {
			return fmt.Sprintf(`INSERT INTO desk_file (name, copy_of_id) VALUES ('x', '%s')`, file)
		}

		other, err := at.By("other", "").One(d.pool, `SELECT workspace_id FROM scalars_access.create_org('B')`)
		if err != nil {
			t.Fatal(err)
		}
		d.own(`INSERT INTO desk_file (workspace_id, name) VALUES ($1, 'elsewhere')`, other)
		for what, file := range map[string]string{"unseen": loose, "attached by others": cover, "nowhere": "019b0000-0000-7000-8000-000000000001", "elsewhere": d.file("elsewhere")} {
			for table, sql := range map[string]string{"desk_ticket_files": link(file), "desk_ticket": add(file), "desk_file": copies(file)} {
				if got := d.does("asker", sql, refusedRight); got != fmt.Sprintf(linkRefused, table) {
					t.Errorf("%s: %s", what, got)
				}
			}
			d.does("asker", change(file), refusedRight)
		}
		d.does("seller", fmt.Sprintf(`INSERT INTO shop_item (name, photo_id) VALUES ('x', '%s')`, loose), refusedRight)
		d.does("seller", fmt.Sprintf(`UPDATE shop_item SET photo_id = '%s'`, loose), refusedRight)
		d.does("asker", fmt.Sprintf(`INSERT INTO desk_ticket (title, cover_id) VALUES ('a', NULL), ('b', '%s'), ('c', '%s')`, asked, loose), refusedRight)
		d.does("asker", fmt.Sprintf(`WITH t AS (INSERT INTO desk_ticket (title, cover_id) VALUES ('a', '%s') RETURNING id) SELECT id FROM t`, loose), refusedRight)
		d.sees("asker", "asked")

		// What they see can go anywhere of theirs.
		d.does("asker", add(asked), "")
		d.does("asker", change(asked), "")
		d.does("asker", copies(asked), "")
		d.does("asker", fmt.Sprintf(`INSERT INTO desk_ticket (title, cover_id) VALUES ('a', NULL), ('b', '%s')`, asked), "")
		d.keeps("asker", `INSERT INTO desk_file (name) VALUES ('upload')`)
		upload := d.file("upload")
		d.does("asker", add(upload), "")
		d.keeps("asker", link(upload))
		d.keeps("asker", change(upload))
		d.sees("asker", "asked", "upload")
		self := "019b0000-0000-7000-8000-000000000002"
		d.does("asker", fmt.Sprintf(`INSERT INTO desk_file (id, name, copy_of_id) VALUES ('%s', 'x', '%[1]s')`, self), "")

		// A link that somebody else set stays when all fields are sent back.
		d.own(`UPDATE desk_ticket SET cover_id = $1 WHERE id = $2`, loose, mine)
		d.does("asker", fmt.Sprintf(`UPDATE desk_ticket SET title = 'x', cover_id = '%s' WHERE id = '%s'`, loose, mine), "")
		d.does("asker", fmt.Sprintf(`UPDATE desk_ticket SET cover_id = NULL WHERE id = '%s'`, mine), "")
		d.own(`UPDATE desk_ticket SET cover_id = NULL WHERE id = $1`, mine)
		// Also one that the link doesn't show: a copy of what isn't theirs.
		d.own(`UPDATE desk_file SET copy_of_id = $1 WHERE id = $2`, loose, upload)
		d.does("asker", fmt.Sprintf(`UPDATE desk_file SET name = 'x', copy_of_id = '%s' WHERE id = '%s'`, loose, upload), "")
		d.own(`UPDATE desk_file SET copy_of_id = NULL WHERE id = $1`, upload)

		// The others link as before.
		for _, who := range []string{"team", "private", "blind", "viewer+team", "boss"} {
			d.does(who, add(loose), "")
		}
		d.does("team", link(loose), "")
		d.does("team", change(loose), "")
		d.own(change(loose))
	})
}

// linkedPlaces are the tables and columns of version 1, by what a rename keeps.
type linkedPlaces map[string]string

func (d *linkedDB) places() linkedPlaces {
	d.Helper()
	out := linkedPlaces{}
	for _, table := range []string{"desk_file", "desk_ticket", "desk_ticket_files", "shop_item"} {
		out[table] = one(d.T, d.pool, `SELECT '`+table+`'::regclass::oid::text`)
		rows, err := d.pool.Query(d.Context(), `SELECT attname::text, attnum::text FROM pg_attribute WHERE attrelid = $1::regclass AND attnum > 0`, table)
		if err != nil {
			d.Fatal(err)
		}
		var name, n string
		if _, err := pgx.ForEachRow(rows, []any{&name, &n}, func() error { out[table+"."+name] = n; return nil }); err != nil {
			d.Fatal(err)
		}
	}
	return out
}

// now is sql with the names that {table} and {table.column} have by now.
func (d *linkedDB) now(places linkedPlaces, sql string) string {
	d.Helper()
	for {
		a := strings.Index(sql, "{")
		if a < 0 {
			return sql
		}
		b := a + strings.Index(sql[a:], "}")
		place := sql[a+1 : b]
		table, _, isColumn := strings.Cut(place, ".")
		name := one(d.T, d.pool, `SELECT `+places[table]+`::regclass::text`)
		if isColumn {
			name = one(d.T, d.pool, `SELECT quote_ident(attname) FROM pg_attribute WHERE attrelid = `+places[table]+` AND attnum = `+places[place])
		}
		sql = sql[:a] + name + sql[b+1:]
	}
}

// works: people see and link what they did, and no more, whatever the names.
func (d *linkedDB) works(names linkedPlaces, when string) {
	d.Helper()
	if d.Failed() {
		return
	}
	list := d.now(names, `SELECT coalesce(string_agg({desk_file.name}, ', ' ORDER BY {desk_file.name} COLLATE "C"), '') FROM {desk_file}`)
	for who, want := range map[string]string{"viewer": "asked, cover, many, original of viewer, photo, viewer's", "asker": "asked", "seller": "photo", "nothing": "",
		"team": "asked, cover, loose, many, original, original of viewer, photo, viewer's"} {
		if got, err := at.By(who, d.ws).One(d.pool, list); err != nil || got != want {
			d.Errorf("%s: %s sees %q, want %q (%v)", when, who, got, want, err)
		}
	}
	id := func(file string) string {
		return one(d.T, d.pool, d.now(names, `SELECT id::text FROM {desk_file} WHERE {desk_file.name} = '`+file+`'`))
	}
	for file, code := range map[string]string{"loose": refusedRight, "asked": ""} {
		for _, sql := range []string{
			`UPDATE {desk_ticket} SET {desk_ticket.cover_id} = '%s'`,
			`INSERT INTO {desk_ticket} ({desk_ticket.title}, {desk_ticket.cover_id}) VALUES ('x', '%s')`,
			`INSERT INTO {desk_file} ({desk_file.name}, {desk_file.copy_of_id}) VALUES ('x', '%s')`,
			`WITH t AS (DELETE FROM {desk_ticket_files}) INSERT INTO {desk_ticket_files} ({desk_ticket_files.ticket_id}, {desk_ticket_files.file_id}) SELECT id, '%s' FROM {desk_ticket}`,
		} {
			if code == "" && !strings.HasPrefix(sql, "UPDATE") {
				continue // halfway a new row may lack a field that nobody can write yet
			}
			d.does("asker", fmt.Sprintf(d.now(names, sql), id(file)), code)
		}
	}
	if d.Failed() {
		d.Fatalf("%s", when)
	}
}

// follows adds places that a rename rewrites to it: domain:model.field, as they
// are named afterwards.
func (s aStep) follows(from, to string, places ...string) aStep {
	var all []string
	for _, p := range places {
		domain, rest, _ := strings.Cut(p, ":")
		model, field, _ := strings.Cut(rest, ".")
		f, t := from, to
		if domain == "shop" || domain == "store" {
			f, t = "desk:"+from, "desk:"+to
		}
		if strings.Contains(from, ":") {
			f, t = from, to
		}
		all = append(all, fmt.Sprintf(`{"at":{"domain":"%s","model":"%s","field":"%s","path":["to"]},"from":"%s","to":"%s"}`, domain, model, field, f, t))
	}
	for i := range s {
		s[i] = strings.Replace(s[i], `"rewrites":[]`, `"rewrites":[`+strings.Join(all, ",")+`]`, 1)
	}
	return s
}

func linkedField(kind, domain, model string) func(from, to string) aStep {
	return func(from, to string) aStep {
		return renames(kind, `"domain":"`+domain+`","model":"`+model+`",`, from, to)
	}
}

func linkedModel(from, to string, places ...string) aStep {
	return renames("model", `"domain":"desk",`, from, to).follows(from, to, places...)
}

func aLink(domain, model, name, to string) aStep {
	step := func(kind string) string {
		return fmt.Sprintf(`{"kind":"%s_field","domain":"%s","model":"%s","name":"%s","definition":{"type":"link","to":"%s","nullable":true},"index":1}`, kind, domain, model, name, to)
	}
	return aStep{step("add"), step("remove")}
}

// Every change of the models that the functions, the rules and the triggers name
// something of, there and back, twice.
func TestLinkedRevisions(t *testing.T) {
	for name, second := range map[string][]aStep{
		"a link more":         {aLink("shop", "item", "back", "desk:file")},
		"a target more":       {aLink("desk", "ticket", "item", "shop:item")},
		"the file":            {linkedModel("file", "doc", "desk:ticket.cover", "desk:ticket.files", "desk:doc.copy_of", "shop:item.photo")},
		"the ticket":          {linkedModel("ticket", "case", "desk:file.about")},
		"the cover":           {linkedField("field", "desk", "ticket")("cover", "front")},
		"the many":            {linkedField("field", "desk", "ticket")("files", "papers")},
		"the name of a field": {linkedField("field", "desk", "file")("name", "label")},
		"the shop":            {renames("domain", "", "shop", "store")},
		"the desk":            {renames("domain", "", "desk", "help").follows("desk:file", "help:file", "shop:item.photo")},
		"schemas":             {projectStep("tables", "schema")},
		"two models swap": {
			linkedModel("file", "x", "desk:ticket.cover", "desk:ticket.files", "desk:x.copy_of", "shop:item.photo"),
			linkedModel("ticket", "file", "desk:x.about"),
			linkedModel("x", "ticket", "desk:file.cover", "desk:file.files", "desk:ticket.copy_of", "shop:item.photo"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			raw := linkedBundle(revision(second...))
			onBoth(t, func(t *testing.T, env string) {
				d := newLinked(t, env, raw)
				places := d.places()
				d.works(places, "at first")
				noDrift(t, d.pool, raw)
				for range 2 {
					mustRun(t, d.pool, ownJob(raw, nil))
					d.works(places, "up")
					noDrift(t, d.pool, raw)
					mustRun(t, d.pool, rollback(raw, 1))
					d.works(places, "down")
					noDrift(t, d.pool, raw)
				}
			})
		})
	}
}

// What leads to a file goes, and comes back.
func TestLinkedGoes(t *testing.T) {
	photo := `"domain":"shop","model":"item","name":"photo","definition":{"type":"link","to":"desk:file","nullable":true,"$db":{"on_delete":"set_null"}},"index":1}`
	for name, second := range map[string]aStep{
		"a field": {`{"kind":"remove_field",` + photo, `{"kind":"add_field",` + photo},
		"a model": {`{"kind":"remove_domain","name":"shop","contents":` + linkedShop + `}`, `{"kind":"add_domain","name":"shop","contents":` + linkedShop + `}`},
	} {
		t.Run(name, func(t *testing.T) {
			raw := linkedBundle(revision(second))
			onBoth(t, func(t *testing.T, env string) {
				d := newLinked(t, env, raw)
				d.own(`DELETE FROM shop_item`)
				for range 2 {
					mustRun(t, d.pool, ownJob(raw, nil))
					d.sees("viewer", "cover", "many", "asked", "viewer's", "original of viewer")
					noDrift(t, d.pool, raw)
					mustRun(t, d.pool, rollback(raw, 1))
					d.sees("viewer", "cover", "many", "asked", "viewer's", "original of viewer")
					d.own(`INSERT INTO shop_item (workspace_id, name, photo_id) SELECT $1, 'lamp', id FROM desk_file WHERE name = 'photo'`, d.ws)
					d.sees("viewer", "cover", "many", "asked", "photo", "viewer's", "original of viewer")
					d.own(`DELETE FROM shop_item`)
					noDrift(t, d.pool, raw)
				}
			})
		})
	}
}

// Stopped after every statement: at every moment that people work in, they see
// and link what they did before.
func TestStoppedLinked(t *testing.T) {
	steps := []aStep{
		fills("desk", "file", "one"),
		linkedModel("file", "doc", "desk:ticket.cover", "desk:ticket.files", "desk:doc.copy_of", "shop:item.photo"), fills("desk", "doc", "two"),
		linkedField("field", "desk", "ticket")("cover", "front"), fills("desk", "ticket", "one"),
		linkedField("field", "desk", "ticket")("files", "papers"), aLink("desk", "ticket", "item", "shop:item"), aLink("shop", "item", "back", "desk:doc"), fills("shop", "item", "one"),
		linkedModel("ticket", "file", "desk:doc.about"), fills("desk", "doc", "three"),
		renames("domain", "", "desk", "help").follows("desk:doc", "help:doc", "shop:item.photo", "shop:item.back"), fills("help", "file", "two"),
	}
	raw := linkedBundle(revision(steps...))
	onBoth(t, func(t *testing.T, env string) {
		d := newLinked(t, env, raw)
		places := d.places()
		trace := &stopper{}
		cfg := d.pool.Config().Copy()
		cfg.ConnConfig.Tracer, cfg.MaxConns = trace, 1
		traced, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer traced.Close()
		state, stops, moved := position(t, d.pool), 0, 0
		for n := 1; ; n++ {
			ctx, cancel := context.WithCancel(t.Context())
			trace.left, trace.stop = n, cancel
			_, err := scalarsdb.Run(ctx, ownJob(raw, nil), traced)
			trace.stop = nil
			cancel()
			if err == nil {
				break
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("stopped after %d statements: %v", n, err)
			}
			if stops++; stops > 2000 {
				t.Fatal("it never ends")
			}
			if now := position(t, d.pool); now != state {
				state, n = now, 0
				moved++
				d.works(places, fmt.Sprintf("part %d", moved))
			}
		}
		if moved < 4 {
			t.Errorf("left partial only %d times", moved)
		}
		d.works(places, "the end")
		noDrift(t, d.pool, raw)
	})
}

// What somebody changed by hand, each with what drift calls it.
func TestLinkedDrift(t *testing.T) {
	raw := linkedBundle()
	const function, links = `scalars_rules."desk:file linked"`, `scalars_rules."desk:ticket links"`
	onBoth(t, func(t *testing.T, env string) {
		d := newLinked(t, env, raw)
		for name, c := range map[string]struct{ sql, kind, state string }{
			"a function changed":    {rewrite(function, "IF NOT scalars_api.reads_linked('desk:file')", "IF false"), "function", "changed"},
			"for everybody":         {`GRANT EXECUTE ON FUNCTION ` + function + `() TO PUBLIC`, "right", "extra"},
			"for nobody":            {`REVOKE EXECUTE ON FUNCTION ` + function + `() FROM ` + at.User, "right", "missing"},
			"the check changed":     {rewrite(links, "TG_OP = 'INSERT' OR", ""), "function", "changed"},
			"the check gone":        {`DROP TRIGGER scalars_0_links ON desk_ticket`, "trigger", "missing"},
			"the check off":         {`ALTER TABLE desk_ticket DISABLE TRIGGER scalars_0_links`, "trigger", "changed"},
			"the rule without it":   {`ALTER POLICY scalars_read ON desk_file USING (workspace_id = (SELECT scalars_api.can('desk:file', 'read')) AND ((SELECT scalars_api.all_rows('desk:file', 'read')) OR created_by = (SELECT scalars_api.sub())))`, "rule", "changed"},
			"the function and rule": {`DROP FUNCTION ` + function + `() CASCADE`, "function", "missing"},
			"one function too many": {`CREATE FUNCTION scalars_rules.more() RETURNS int LANGUAGE sql AS 'SELECT 1'`, "function", "extra"},
		} {
			tx, err := d.pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(t.Context(), c.sql); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			got, err := driftpkg.Compare(t.Context(), tx, builtLinked(t), at.User)
			if err != nil || !slices.ContainsFunc(got, func(d driftpkg.Difference) bool { return d.Kind == c.kind && string(d.State) == c.state }) {
				t.Errorf("%s: %+v, %v", name, got, err)
			}
			tx.Rollback(t.Context())
		}
		noDrift(t, d.pool, raw)
	})
}

func builtLinked(t *testing.T) *physical.Schema {
	t.Helper()
	v, err := jsonx.Decode([]byte(`{"$db":{"access":"workspace","id_default":"uuidv7"},"desk":` + linkedDesk + `,"shop":` + linkedShop + `}`))
	if err != nil {
		t.Fatal(err)
	}
	s, err := physical.Build(v.(*jsonx.Object), catalog.Default())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func attackLinked(t *testing.T, pool *pgxpool.Pool, raw []byte, roles string) *scalarsdb.Result {
	t.Helper()
	res, err := run(t, pool, scalarsdb.Job{Action: scalarsdb.Attack, Bundle: raw, Roles: rolesOf(roles)})
	if err != nil {
		t.Fatalf("attack: %v", err)
	}
	return res
}

func TestAttackLinked(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		mustRun(t, pool, ownJob(linkedBundle(), nil))
		if res := attackLinked(t, pool, linkedBundle(), linkedRoles); len(res.Findings) > 0 || len(res.Warnings) > 0 {
			t.Errorf("found\n%s\nnot tried %q", show(res.Findings), res.Warnings)
		}
	})
}

// Each break opens or closes one thing about linked rows. A try must notice it,
// and not only the comparison with the models, which names no table in full.
func TestLinkedBreaksAreNoticed(t *testing.T) {
	const function, checks, joined, items = `scalars_rules."desk:file linked"`, `scalars_rules."desk:ticket links"`, `scalars_rules."desk:ticket.files links"`, `scalars_rules."shop:item links"`
	const file, ticket, files, item = `"public"."desk_file"`, `"public"."desk_ticket"`, `"public"."desk_ticket_files"`, `"public"."shop_item"`
	const all = `scalars_api.allows(mine, 'desk:ticket', 'read', true)`
	for _, b := range []struct{ name, sql, table, action, what string }{
		{"every row", rewrite(function, "me := scalars_api.sub();", "RETURN QUERY SELECT id::uuid FROM public.desk_file; me := scalars_api.sub();"), file, "read", "nothing leads to"},
		{"links of another workspace", rewrite(function, `x."workspace_id" = here AND x."photo_id"`, `x."photo_id"`), file, "read", "another workspace"},
		{"whoever's the record is", rewrite(function, `AND x."created_by" = me`, ""), file, "read", "somebody else's row"},
		{"whoever's the record of a join is", rewrite(function, `AND p."created_by" = me`, ""), file, "read", "desk:ticket.files leads to, from somebody else's row"},
		{"whether they may read it", rewrite(function, all, "true"), file, "read", "leads to"},
		{"nothing at all", rewrite(function, "IF NOT scalars_api.reads_linked('desk:file')", "IF true"), file, "read", "is allowed, but reaches 0"},
		{"a link left out", rewrite(function, `SELECT x."photo_id"::pg_catalog.uuid`, `SELECT NULL::pg_catalog.uuid`), file, "read", "shop:item.photo"},
		{"the rule without the function", `ALTER POLICY scalars_read ON desk_file USING (workspace_id = (SELECT scalars_api.can('desk:file', 'read')) AND ((SELECT scalars_api.all_rows('desk:file', 'read')) OR created_by = (SELECT scalars_api.sub())))`, file, "read", "is allowed, but reaches 0"},
		{"no check", `DROP TRIGGER scalars_0_links ON desk_ticket`, ticket, "change", "linking cover_id"},
		{"no check of a new row", rewrite(checks, "TG_OP = 'INSERT' OR", "TG_OP <> 'INSERT' AND"), ticket, "add", "linking cover_id"},
		{"no check of a change", rewrite(checks, `IS NOT NULL AND (`, `IS NOT NULL AND TG_OP = 'INSERT' AND (`), ticket, "change", "linking cover_id"},
		{"no check of many links", `DROP TRIGGER scalars_0_links ON desk_ticket_files`, files, "add", "linking file_id"},
		{"no check in another domain", rewrite(items, `NEW."photo_id" IS NOT NULL`, "false"), item, "add", "linking photo_id"},
		{"a check that refuses everything", rewrite(joined, `NEW."file_id" IS NOT NULL`, "true OR false"), files, "add", ""},
		{"nobody reads by links", rewrite("scalars_api.reads_linked", "SELECT EXISTS", "SELECT false AND EXISTS"), file, "read", "is allowed, but reaches 0"},
		{"everybody reads by links", rewrite("scalars_api.reads_linked", "SELECT EXISTS", "SELECT true OR EXISTS"), file, "read", "somebody else's"},
		{"giving ignores links", rewrite("scalars_api.may_give", "read,linked,add", "read,add"), `"scalars_access"."members"`, "give", ""},
	} {
		t.Run(b.name, func(t *testing.T) {
			onBoth(t, func(t *testing.T, env string) {
				pool, _ := at.New(t, env)
				mustRun(t, pool, ownJob(linkedBundle(), nil))
				exec(t, pool, b.sql)
				roles := `{"viewer":{"*":"read","desk:file":{"read":"linked"}},"seller":{"shop:item":"write","desk:file":{"read":"linked"}},
					"asker":{"desk:ticket":{"read":"own","add":"all","change":"own"},"desk:file":{"read":"linked","add":"all"}},"private":{"desk:ticket":"read","desk:file":{"read":"own"}}}`
				if b.action == "give" { // two who may give, one more than the other
					roles = `{"own":{"desk:file":{"read":"own"},"$members":"full"},"linked":{"desk:file":{"read":"linked"},"$members":"full"}}`
				}
				if res := attackLinked(t, pool, linkedBundle(), roles); !found(res.Findings, b.table, b.action, b.what) {
					t.Errorf("not noticed; found\n%s", show(res.Findings))
				}
			})
		})
	}
}

// A rule on the status of the linked row doesn't tell of a row that isn't seen:
// neither that it is there, nor its status. attack notices when it does.
func TestLinkedTellsNothing(t *testing.T) {
	const roles = `{"asker":{"d:note":{"read":"own","add":"all","change":"own"},"d:file":{"read":"linked","add":"all"}}}`
	for name, rule := range map[string]string{"add": `{"add":{"file.state":["open"]}}`, "change": `{"change":{"file.state":["open"]}}`} {
		raw := inWorkspaces(`{"file":{"name":"string","state":{"type":"enum","values":["open","shut"]}},"note":{"$db":` + rule + `,"text":"string","file":{"type":"link","to":"file"}}}`)
		t.Run(name, func(t *testing.T) {
			onBoth(t, func(t *testing.T, env string) {
				pool, _ := at.New(t, env)
				mustRun(t, pool, ownJob(raw, nil))
				if _, err := scalarsdb.ApplyRoles(t.Context(), rolesOf(roles), false, pool); err != nil {
					t.Fatal(err)
				}
				ws, err := at.By("boss", "").One(pool, `SELECT workspace_id FROM scalars_access.create_org('A')`)
				if err != nil {
					t.Fatal(err)
				}
				d := &linkedDB{t, pool, ws}
				d.own(`INSERT INTO scalars_access.org_members SELECT id, 'asker', 'member' FROM scalars_access.orgs`)
				d.own(`INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES ($1, 'asker', '{asker}')`, ws)
				d.own(`INSERT INTO d_file (workspace_id, name, state, created_by) VALUES ($1, 'mine', 'open', 'asker'), ($1, 'open', 'open', 'boss'), ($1, 'shut', 'shut', 'boss')`, ws)
				d.keeps("asker", `INSERT INTO d_note (text, file_id) VALUES ('x', '`+d.id("d_file", "name", "mine")+`')`)
				said := map[string]bool{}
				for _, id := range []string{d.id("d_file", "name", "open"), d.id("d_file", "name", "shut"), "0198ffff-0000-7000-8000-000000000001"} {
					said[d.does("asker", `INSERT INTO d_note (text, file_id) VALUES ('y', '`+id+`')`, "42501")] = true
					said[d.does("asker", `UPDATE d_note SET file_id = '`+id+`'`, "42501")] = true
				}
				if len(said) != 1 {
					t.Errorf("different answers: %v", said)
				}
			})
		})
		t.Run("attack "+name, func(t *testing.T) {
			onBoth(t, func(t *testing.T, env string) {
				pool, _ := at.New(t, env)
				mustRun(t, pool, ownJob(raw, nil))
				if res := attackLinked(t, pool, raw, roles); len(res.Findings) > 0 || len(res.Warnings) > 0 {
					t.Errorf("found\n%s\nnot tried %q", show(res.Findings), res.Warnings)
				}
				exec(t, pool, `DO $$ DECLARE n text; BEGIN SELECT tgname INTO n FROM pg_trigger WHERE tgrelid = 'd_note'::regclass AND tgname LIKE 'scalars%links';
					EXECUTE format('ALTER TRIGGER %I ON d_note RENAME TO scalars_8_links', n); END $$`)
				res := attackLinked(t, pool, raw, roles)
				for _, what := range []string{"linking file_id to a row that isn't there", "linking file_id to a row that they don't see and a rule refuses"} {
					if !found(res.Findings, `"public"."d_note"`, "change", what) {
						t.Errorf("late check, not noticed: %s\n%s", what, show(res.Findings))
					}
				}
			})
		})
	}
}

// Two models that link to each other: what one row needs isn't emptied for it.
func TestAttackCircle(t *testing.T) {
	const roles = `{"team":{"*":"full"},"asker":{"d:*":{"read":"own","add":"all","change":"own","delete":"own"}}}`
	for name, last := range map[string]string{
		"both may be empty": `{"type":"link","to":"a","nullable":true}`, "one is needed": `{"type":"link","to":"a"}`,
	} {
		t.Run(name, func(t *testing.T) {
			raw := inWorkspaces(`{"a":{"n":"string","last":{"type":"link","to":"b","nullable":true}},"b":{"n":"string","of":` + last + `}}`)
			onBoth(t, func(t *testing.T, env string) {
				pool, _ := at.New(t, env)
				mustRun(t, pool, ownJob(raw, nil))
				if res := attackLinked(t, pool, raw, roles); len(res.Findings) > 0 {
					t.Errorf("found\n%s", show(res.Findings))
				}
			})
		})
	}
}

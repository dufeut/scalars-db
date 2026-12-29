//go:build integration

package scalarsdb_test

import (
	"context"
	"testing"
	"time"

	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/dufeut/scalars-db/internal/testdb"
	"github.com/jackc/pgx/v5"
)

// The pages of the wiki in backend-template, whose trigger this replaces, with a
// status that a decision moves and a few fields to try things on.
const wikiPages = `{"address":{"$kind":"embedded","street":"string","city":"string"},
	"page":{
		"title":"string",
		"body":{"type":"text","$db":{"default":""}},
		"position":{"type":"int32","$db":{"default":0}},
		"lasts":{"type":"duration","nullable":true},
		"place":{"type":"address","nullable":true,"$db":{"store":"columns"}},
		"status":{"type":"enum","values":["draft","done"],"$db":{"default":"draft"}},
		"seen":{"type":"link","to":"page","many":true},
		"updated_at":{"type":"date_time","$db":{"set":"never","last_change":["title","body","lasts","place"]}},
		"updated_by":{"type":"string","nullable":true,"$db":{"set":"never","last_change":["title","body","lasts","place"]}},
		"any_at":{"type":"date_time","nullable":true,"$db":{"set":"never","last_change":"any"}},
		"any_by":{"type":"string","nullable":true,"$db":{"set":"never","last_change":"any"}},
		"done_at":{"type":"date_time","nullable":true,"$db":{"set":"never","since":{"status":["done"]}}}
	},
	"approval":{
		"$db":{"add":{"page.status":["draft"]},"then":{"page.status":"says"}},
		"page":{"type":"link","to":"page","$db":{"set":"once","on_delete":"cascade"}},
		"says":{"type":"enum","values":["done"],"$db":{"set":"once"}}
	}}`

const (
	oldPage  = `INSERT INTO d_page (workspace_id, id, title, updated_at, updated_by, any_at, any_by) VALUES ($ws, #10, 'x', '2020-01-01Z', 'before', '2020-01-01Z', 'before')`
	howItIs  = `SELECT concat_ws(' ', CASE updated_at WHEN '2020-01-01Z' THEN 'old' WHEN now() THEN 'now' ELSE 'other' END, coalesce(updated_by, '-'), CASE any_at WHEN '2020-01-01Z' THEN 'old' WHEN now() THEN 'now' ELSE 'other' END, coalesce(any_by, '-')) FROM d_page WHERE id = #10`
	asBefore = "old before old before"
)

func TestLastChange(t *testing.T) {
	raw := inWorkspaces(wikiPages)
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, raw, nil)
		s.owner(oldPage)
		is := func(who, sql, want string) {
			t.Helper()
			do := func(tx pgx.Tx) error {
				if _, err := tx.Exec(t.Context(), ids(sql)); err != nil {
					return err
				}
				var got string
				if err := tx.QueryRow(t.Context(), ids(howItIs)).Scan(&got); err != nil {
					return err
				}
				if got != want {
					t.Errorf("%s: %s: %s, want %s", who, sql, got, want)
				}
				return errUndo
			}
			var err error
			if who == "" {
				err = pgx.BeginFunc(t.Context(), s.pool, do)
			} else {
				err = at.By(who, s.ws).Do(t.Context(), s.pool, do)
			}
			if err != errUndo {
				t.Errorf("%s: %s: %v", who, sql, err)
			}
		}
		for _, c := range []struct{ set, want string }{
			{`title = 'y'`, "now all now all"},
			{`title = 'x', body = 'y'`, "now all now all"},
			{`title = title, body = ''`, asBefore},
			{`position = 1`, "old before now all"},
			{`position = 1, title = 'x'`, "old before now all"},
			{`status = 'done'`, "old before now all"},
			{`lasts = '1 day'`, "now all now all"},
			{`place_city = 'Rome'`, "now all now all"},
		} {
			is("all", `UPDATE d_page SET `+c.set+` WHERE id = #10`, c.want)
		}
		is("all", `INSERT INTO d_page_seen (page_id, seen_id) VALUES (#10, #10)`, asBefore)
		is("all", `INSERT INTO d_approval (page_id, says) VALUES (#10, 'done')`, "old before now all")
		is("all", `INSERT INTO d_page (id, title) VALUES (#10, 'y') ON CONFLICT (workspace_id, id) DO UPDATE SET title = EXCLUDED.title`, "now all now all")
		is("all", `INSERT INTO d_page (id, title) VALUES (#10, 'x') ON CONFLICT (workspace_id, id) DO UPDATE SET title = EXCLUDED.title`, asBefore)
		is("", `UPDATE d_page SET title = 'y' WHERE id = #10`, "now - now -")
		is("", `UPDATE d_page SET title = 'y', updated_at = '2020-02-02Z', updated_by = 'import' WHERE id = #10`, "other import now -")
		is("", `UPDATE d_page SET lasts = '1 day' WHERE id = #10; UPDATE d_page SET updated_at = '2020-01-01Z', lasts = '24 hours' WHERE id = #10`, "old - now -")
		for _, f := range []string{`updated_at = now()`, `updated_by = 'boss'`, `any_at = NULL`} {
			s.try("boss", refusedRight, `UPDATE d_page SET `+f+` WHERE id = #10`)
		}

		// Only a run may say that it is one.
		is("all", `SET LOCAL scalars_db.run = 'on'; UPDATE d_page SET title = 'y' WHERE id = #10`, "now all now all")

		// A new row has both at once, and what a program gives stays.
		got, err := at.By("all", s.ws).One(s.pool, `INSERT INTO d_page (title) VALUES ('new') RETURNING concat(updated_at = now(), updated_by, any_at = now(), any_by, done_at IS NULL)`)
		if err != nil || got != "talltallt" {
			t.Errorf("a new row: %s, %v", got, err)
		}
		// Who leaves is still who did it.
		s.owner(`UPDATE d_page SET updated_by = 'all' WHERE id = #10; DELETE FROM scalars_access.members WHERE user_id = 'all'`)
		if got := one(t, s.pool, ids(`SELECT updated_by FROM d_page WHERE id = #10`)); got != "all" {
			t.Errorf("after they left: %s", got)
		}
		noDrift(t, s.pool, raw)
		wantClosed(t, s.pool)
	})
}

// Whoever names the time that they read saves only if nobody else did since.
func TestLastChangeKeepsOthers(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, inWorkspaces(wikiPages), nil)
		s.owner(oldPage)
		save := ids(`UPDATE d_page SET body = $1 WHERE id = #10 AND updated_at = '2020-01-01Z'`)
		second := make(chan int64, 1)
		err := at.By("all", s.ws).Do(t.Context(), s.pool, func(tx pgx.Tx) error {
			if tag, err := tx.Exec(t.Context(), save, "first"); err != nil || tag.RowsAffected() != 1 {
				t.Errorf("the first: %v, %v", tag, err)
			}
			go func() {
				n := int64(-1)
				err := at.By("boss", s.ws).Do(context.Background(), s.pool, func(tx pgx.Tx) error {
					tag, err := tx.Exec(context.Background(), save, "second")
					if err == nil {
						n = tag.RowsAffected()
					}
					return err
				})
				if err != nil {
					t.Errorf("the second: %v", err)
				}
				second <- n
			}()
			// Until the second waits for the first, which only the server's own login sees.
			for until := time.Now().Add(5 * time.Second); count(t, s.admin, `SELECT count(*) FROM pg_stat_activity WHERE datname = '`+s.pool.Config().ConnConfig.Database+`' AND wait_event_type = 'Lock'`) == 0; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(until) {
					t.Error("the second doesn't wait for the first")
					return nil
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if n := <-second; n != 0 {
			t.Errorf("the second changed %d rows", n)
		}
		if got := one(t, s.pool, ids(`SELECT body FROM d_page WHERE id = #10`)); got != "first" {
			t.Errorf("the page says %s", got)
		}
	})
}

// A migration edits no row: neither its backfills nor its renames count, also
// for a setting that comes or goes, and in a run of several versions.
func TestLastChangeInMigrations(t *testing.T) {
	const on = `"domain":"d","model":"page",`
	more := func(name, def, fill string) aStep {
		return aStep{`{"kind":"add_field",` + on + `"name":"` + name + `","definition":` + def + `,"index":0,"backfill":` + fill + `}`,
			`{"kind":"remove_field",` + on + `"name":"` + name + `","definition":` + def + `,"index":0}`}
	}
	fills := aStep{
		`{"kind":"change_field",` + on + `"name":"lasts","from":{"type":"duration","nullable":true},"to":"duration","backfill":"P1D"}`,
		`{"kind":"change_field",` + on + `"name":"lasts","from":"duration","to":{"type":"duration","nullable":true}}`}
	raw := inWorkspaces(wikiPages,
		revision(renames("field", on, "body", "content"), more("lang", `"string"`, `"en"`)),
		revision(fills),
		revision(sets("page", "updated_at", "last_change", `["title","content","lasts","place"]`, `"any"`)),
		revision(sets("page", "updated_at", "default", "", `"now"`), sets("page", "updated_at", "last_change", `"any"`, "")))
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, raw, intp(1))
		s.owner(oldPage)
		is := func(when, want string) {
			t.Helper()
			if got := one(t, s.pool, ids(howItIs)); got != want {
				t.Errorf("%s: %s, want %s", when, got, want)
			}
			noDrift(t, s.pool, raw)
		}
		mustRun(t, s.pool, ownJob(raw, intp(3)))
		is("filled", asBefore)
		s.try("all", 1, `UPDATE d_page SET content = 'y' WHERE id = #10 AND updated_at < now()`, `UPDATE d_page SET lang = 'fr' WHERE id = #10 AND updated_at = now()`)
		mustRun(t, s.pool, ownJob(raw, intp(4)))
		s.try("all", 1, `UPDATE d_page SET position = 2 WHERE id = #10`, `UPDATE d_page SET lang = 'fr' WHERE id = #10 AND updated_at = now()`)
		mustRun(t, s.pool, ownJob(raw, nil))
		s.try("all", 1, `UPDATE d_page SET title = 'y' WHERE id = #10`, `UPDATE d_page SET lang = 'fr' WHERE id = #10 AND updated_at = '2020-01-01Z'`)
		s.try("all", 1, `INSERT INTO d_page (title, lang, lasts) VALUES ('y', 'en', '1 day')`)
		is("gone", asBefore)
		mustRun(t, s.pool, rollback(raw, 1))
		is("back", asBefore)
		mustRun(t, s.pool, rollback(raw, 0))
	})
}

// Without access rules there is a time, and nobody.
func TestLastChangeWithoutAccess(t *testing.T) {
	raw := upDown(`{"m":{"a":"string","b":"string","at":{"type":"date_time","$db":{"last_change":["a"]}}}}`, steps(), steps())
	onBoth(t, func(t *testing.T, env string) {
		pool := testdb.New(t, env)
		mustRun(t, pool, apply(raw, nil))
		exec(t, pool, `INSERT INTO d_m (id, a, b, at) VALUES (`+v7+`, 'x', 'x', '2020-01-01Z')`)
		for _, c := range []struct{ set, want string }{{`b = 'y', a = 'x'`, "false"}, {`a = 'y'`, "true"}} {
			if got := one(t, pool, `UPDATE d_m SET `+c.set+` RETURNING (at = now())::text`); got != c.want {
				t.Errorf("%s: %s", c.set, got)
			}
		}
		noDrift(t, pool, raw)
	})
}

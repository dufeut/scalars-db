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
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/physical"
	"github.com/dufeut/scalars-db/internal/sqlplan"
	"github.com/dufeut/scalars-db/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The two samples of the design, with some links and fields more.
const (
	statusExpenses = `{"tag":{"name":"string"},
	"expense":{
		"$db":{"change":{"status":["draft"]},"delete":{"status":["draft","rejected"]}},
		"title":"string",
		"amount_cents":{"type":"int32","$db":{"default":0}},
		"time":{"type":"duration","nullable":true},
		"status":{"type":"enum","values":["draft","submitted","approved","rejected"],
			"$db":{"default":"draft","set":"later","moves":{"draft":["submitted"],"submitted":["draft"],"rejected":["draft"]}}},
		"closed_at":{"type":"date_time","nullable":true,"$db":{"set":"never","since":{"status":["approved","rejected"]}}},
		"tags":{"type":"link","to":"tag","many":true}
	},
	"decision":{
		"$db":{"add":{"expense.status":["submitted"]},"delete":"never"},
		"expense":{"type":"link","to":"expense","$db":{"set":"once","on_delete":"cascade"}},
		"decision":{"type":"enum","values":["approved","rejected"],"$db":{"set":"once"}}
	}}`
	statusInspections = `{"template":{"title":"string","archived":{"type":"boolean","$db":{"default":false}}},"photo":{"name":"string"},
	"inspection":{
		"$db":{"add":{"template.archived":[false]},"change":{"status":["draft"]},"delete":{"status":["draft"]}},
		"title":"string",
		"template":{"type":"link","to":"template","nullable":true,"$db":{"set":"once"}},
		"status":{"type":"enum","values":["draft","finished"],"$db":{"default":"draft","set":"later","moves":{"draft":["finished"]}}}
	},
	"answer":{
		"$db":{"add":{"inspection.status":["draft"]},"change":{"inspection.status":["draft"]},"delete":{"inspection.status":["draft"]}},
		"inspection":{"type":"link","to":"inspection","nullable":true,"$db":{"on_delete":"cascade"}},
		"result":{"type":"enum","values":["ok","problem","not_applicable"],"nullable":true},
		"photos":{"type":"link","to":"photo","many":true}
	},
	"period":{"$db":{"access":"shared"},"open":"boolean"},
	"note":{
		"$db":{"add":{"inspection.status":["draft"],"period.open":[true]}},
		"period":{"type":"link","to":"period","nullable":true},
		"inspection":{"type":"link","to":"inspection","nullable":true},
		"text":"string"
	}}`
	wrongStatus = "PT409 wrong_status"
	wrongMove   = "PT409 wrong_move"
)

// statusDB is a database with people in the workspace ws, named like their
// roles, and "boss", who owns it.
type statusDB struct {
	t    *testing.T
	pool *pgxpool.Pool
	ws   string
}

func newStatusDB(t *testing.T, env string, raw []byte, to *int) statusDB {
	t.Helper()
	pool, _ := at.New(t, env)
	mustRun(t, pool, ownJob(raw, to))
	if _, err := scalarsdb.ApplyRoles(t.Context(), rolesOf(`{"all":{"*":"full"},"own":{"*":{"read":"all","add":"all","change":"own","delete":"own"}},"reader":{"*":"read"}}`), false, pool); err != nil {
		t.Fatal(err)
	}
	ws, err := at.By("boss", "").One(pool, `SELECT workspace_id FROM scalars_access.create_org('A')`)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"all", "own", "reader"} {
		exec(t, pool, `INSERT INTO scalars_access.org_members SELECT id, $1, 'member' FROM scalars_access.orgs`, p)
		exec(t, pool, `INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES ($1, $2, ARRAY[$2])`, ws, p)
	}
	return statusDB{t, pool, ws}
}

func (s statusDB) owner(sql string) {
	s.t.Helper()
	exec(s.t, s.pool, strings.ReplaceAll(ids(sql), "$ws", "'"+s.ws+"'"))
}

// try runs the statements as one request, takes them back, and wants of the
// last one so many rows, or this error; the others must work.
func (s statusDB) try(who string, want any, sqls ...string) {
	s.t.Helper()
	last := int64(-1)
	err := at.By(who, s.ws).Do(context.Background(), s.pool, func(tx pgx.Tx) error {
		for i, sql := range sqls {
			tag, err := tx.Exec(context.Background(), ids(sql))
			if err != nil {
				if i < len(sqls)-1 {
					s.t.Errorf("%s: %s: %v", who, sql, err)
				}
				return err
			}
			last = tag.RowsAffected()
		}
		return errUndo
	})
	var got any = last
	if !errors.Is(err, errUndo) {
		got = at.Code(err)
	}
	if n, ok := want.(int); ok {
		want = int64(n)
	}
	if got != want {
		s.t.Errorf("%s: %s: %v, want %v (%v)", who, strings.Join(sqls, "; "), got, want, err)
	}
}

const someExpenses = `INSERT INTO d_expense (workspace_id, id, title, status, created_by) VALUES ($ws, #10, 'draft', 'draft', 'own'),
	($ws, #11, 'sent', 'submitted', 'own'), ($ws, #12, 'yes', 'approved', 'boss'), ($ws, #13, 'no', 'rejected', 'own'), ($ws, #20, 'theirs', 'submitted', 'boss')`

func TestStatusOwnRow(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		raw := inWorkspaces(statusExpenses)
		s := newStatusDB(t, env, raw, nil)
		s.owner(someExpenses)
		s.owner(`UPDATE d_expense SET time = '1 day'`)
		for _, who := range []string{"boss", "all", "own"} {
			s.try(who, 1, `UPDATE d_expense SET title = 'x' WHERE id = #10`)
			s.try(who, wrongStatus, `UPDATE d_expense SET title = 'x' WHERE id = #11`)
			s.try(who, wrongStatus, `UPDATE d_expense SET time = '24 hours' WHERE id = #11`)
			s.try(who, 1, `UPDATE d_expense SET status = 'draft' WHERE id = #11`)
			s.try(who, 1, `UPDATE d_expense SET status = 'draft' WHERE id = #11`, `UPDATE d_expense SET title = 'x' WHERE id = #11`)
			s.try(who, wrongStatus, `UPDATE d_expense SET status = 'draft', title = 'x' WHERE id = #11`)
			s.try(who, 1, `UPDATE d_expense SET status = 'submitted', title = 'sent', time = time WHERE id = #11`)
			s.try(who, wrongMove, `UPDATE d_expense SET status = 'approved' WHERE id = #10`)
			s.try(who, wrongMove, `UPDATE d_expense SET status = 'approved' WHERE id = #11`)
			s.try(who, 1, `DELETE FROM d_expense WHERE id = #13`)
			s.try(who, wrongStatus, `DELETE FROM d_expense WHERE id IN (#10, #11)`)
			s.try(who, refusedRight, `DELETE FROM d_decision`)
		}
		s.try("boss", wrongMove, `UPDATE d_expense SET status = 'draft' WHERE id = #12`) // final
		s.try("boss", wrongStatus, `UPDATE d_expense SET title = 'x' WHERE id IN (#10, #12)`)
		// A row of somebody else that is locked tells nothing.
		s.try("own", 0, `UPDATE d_expense SET title = 'x' WHERE id = #20`)
		s.try("own", 0, `UPDATE d_expense SET status = 'approved' WHERE id = #20`)
		s.try("own", 0, `DELETE FROM d_expense WHERE id = #20`)
		s.try("own", 1, `UPDATE d_expense SET title = 'x' WHERE id IN (#10, #20)`)

		_, err := at.By("boss", s.ws).Exec(s.pool, ids(`UPDATE d_expense SET title = 'secret' WHERE id = #11`))
		if d := detail(err); !strings.Contains(d, `d:expense: "status" is "submitted"`) || !strings.Contains(d, `"draft"`) || strings.Contains(d, "secret") {
			t.Errorf("the detail: %s", d)
		}
		_, err = at.By("boss", s.ws).Exec(s.pool, ids(`UPDATE d_expense SET status = 'rejected' WHERE id = #11`))
		if d := detail(err); !strings.Contains(d, `d:expense: "status" is "submitted"`) || !strings.Contains(d, `"draft"`) {
			t.Errorf("the detail: %s", d)
		}

		// The owner's login is free, whatever the caller's path.
		s.owner(`UPDATE d_expense SET title = 'x' WHERE id = #11`)
		s.owner(`UPDATE d_expense SET status = 'approved' WHERE id = #11`)
		s.owner(`DELETE FROM d_expense WHERE id = #12`)
		noDrift(t, s.pool, raw)
		wantClosed(t, s.pool)
		// And nothing of it is left behind.
		mustRun(t, s.pool, rollback(raw, 0))
		if n := count(t, s.pool, `SELECT count(*) FROM pg_namespace WHERE nspname = 'scalars_rules'`); n != 0 {
			t.Error("the schema of the rules stays")
		}
	})
}

func detail(err error) string {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Detail
	}
	return ""
}

// wantClosed: nobody else may use the schema of the rules or a function in it.
func wantClosed(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if n := count(t, pool, `SELECT count(*) FROM pg_proc WHERE pronamespace = 'scalars_rules'::regnamespace`); n == 0 {
		t.Error("no functions")
	}
	if n := count(t, pool, `SELECT count(*) FROM pg_namespace n, aclexplode(coalesce(nspacl, acldefault('n', nspowner))) x WHERE nspname = 'scalars_rules' AND x.grantee <> nspowner`); n != 0 {
		t.Errorf("%d rights on the schema", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM pg_proc p, aclexplode(coalesce(proacl, acldefault('f', proowner))) x WHERE pronamespace = 'scalars_rules'::regnamespace AND x.grantee <> proowner`); n != 0 {
		t.Errorf("%d rights on functions", n)
	}
}

const someInspections = `INSERT INTO d_template (workspace_id, id, title, archived) VALUES ($ws, #40, 'now', false), ($ws, #41, 'old', true);
	INSERT INTO d_period (id, open) VALUES (#12, true), (#13, false);
	INSERT INTO d_photo (workspace_id, id, name) VALUES ($ws, #30, 'p'), ($ws, #31, 'q');
	INSERT INTO d_inspection (workspace_id, id, title, status) VALUES ($ws, #10, 'a', 'draft'), ($ws, #11, 'b', 'finished'), ($ws, #12, 'c', 'draft');
	INSERT INTO d_answer (workspace_id, id, inspection_id, result) VALUES ($ws, #20, #10, 'ok'), ($ws, #21, #11, 'ok'), ($ws, #22, NULL, 'ok');
	INSERT INTO d_note (workspace_id, id, inspection_id, text) VALUES ($ws, #20, #10, 'n'), ($ws, #21, #11, 'n');
	INSERT INTO d_answer_photos (workspace_id, answer_id, photo_id) VALUES ($ws, #20, #30), ($ws, #21, #30)`

func TestStatusLinkedRow(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, inWorkspaces(statusInspections), nil)
		s.owner(someInspections)
		for _, who := range []string{"boss", "all"} {
			s.try(who, 1, `INSERT INTO d_answer (inspection_id) VALUES (#10)`)
			s.try(who, 1, `INSERT INTO d_answer (result) VALUES ('ok')`)
			s.try(who, wrongStatus, `INSERT INTO d_answer (inspection_id) VALUES (#11)`)
			s.try(who, wrongStatus, `INSERT INTO d_answer (inspection_id) VALUES (#10), (#11)`)
			s.try(who, 1, `UPDATE d_answer SET result = 'problem' WHERE id = #20`)
			s.try(who, wrongStatus, `UPDATE d_answer SET result = 'problem' WHERE id = #21`)
			s.try(who, 1, `UPDATE d_answer SET result = 'ok' WHERE id = #21`)
			s.try(who, 1, `DELETE FROM d_answer WHERE id = #20`)
			s.try(who, wrongStatus, `DELETE FROM d_answer WHERE id = #21`)
			s.try(who, 1, `DELETE FROM d_answer WHERE id = #22`)
			// Another link: both ends.
			s.try(who, 1, `UPDATE d_answer SET inspection_id = #12 WHERE id = #20`)
			s.try(who, wrongStatus, `UPDATE d_answer SET inspection_id = #11 WHERE id = #20`)
			s.try(who, wrongStatus, `UPDATE d_answer SET inspection_id = #10 WHERE id = #21`)
			s.try(who, wrongStatus, `UPDATE d_answer SET inspection_id = NULL WHERE id = #21`)
			s.try(who, 1, `UPDATE d_answer SET inspection_id = NULL WHERE id = #20`)
			s.try(who, 1, `UPDATE d_answer SET inspection_id = #10 WHERE id = #22`)
			s.try(who, wrongStatus, `UPDATE d_answer SET inspection_id = #11 WHERE id = #22`)
			// With add alone only a new end counts.
			s.try(who, 1, `UPDATE d_note SET text = 'x' WHERE id = #21`)
			s.try(who, 1, `UPDATE d_note SET inspection_id = #12 WHERE id = #21`)
			s.try(who, wrongStatus, `UPDATE d_note SET inspection_id = #11 WHERE id = #20`)
			s.try(who, 1, `INSERT INTO d_inspection (title, template_id) VALUES ('x', #40)`)
			s.try(who, 1, `INSERT INTO d_inspection (title) VALUES ('x')`)
			s.try(who, wrongStatus, `INSERT INTO d_inspection (title, template_id) VALUES ('x', #41)`)
			// A row that is everybody's has no workspace.
			s.try(who, 1, `INSERT INTO d_note (text, period_id) VALUES ('x', #12)`)
			s.try(who, wrongStatus, `INSERT INTO d_note (text, period_id) VALUES ('x', #13)`)
			s.try(who, wrongStatus, `INSERT INTO d_note (text, inspection_id, period_id) VALUES ('x', #10, #13)`)
			// Links in a join table belong to their record.
			s.try(who, 1, `INSERT INTO d_answer_photos (answer_id, photo_id) VALUES (#20, #31)`)
			s.try(who, wrongStatus, `INSERT INTO d_answer_photos (answer_id, photo_id) VALUES (#21, #31)`)
			s.try(who, 1, `INSERT INTO d_answer_photos (answer_id, photo_id) VALUES (#22, #31)`)
			s.try(who, 1, `DELETE FROM d_answer_photos WHERE answer_id = #20`)
			s.try(who, wrongStatus, `DELETE FROM d_answer_photos WHERE answer_id = #21`)
			s.try(who, 1, `DELETE FROM d_photo WHERE id = #30`) // Postgres takes the links along
		}
		_, err := at.By("boss", s.ws).Exec(s.pool, ids(`INSERT INTO d_answer (inspection_id) VALUES (#11)`))
		if d := detail(err); !strings.Contains(d, `d:inspection: "status" is "finished"`) || !strings.Contains(d, `"draft"`) || !strings.Contains(d, "d:answer") {
			t.Errorf("the detail: %s", d)
		}

		// Nothing there, or something of another workspace: the same, whatever
		// its status is.
		other, err := at.By("else", "").One(s.pool, `SELECT workspace_id FROM scalars_access.create_org('B')`)
		if err != nil {
			t.Fatal(err)
		}
		exec(t, s.pool, ids(`INSERT INTO d_inspection (workspace_id, id, title, status) VALUES ($1, #30, 'x', 'draft'), ($1, #31, 'x', 'finished')`), other)
		for _, id := range []string{"#30", "#31", "#40"} {
			s.try("boss", "23503", `INSERT INTO d_answer (inspection_id) VALUES (`+id+`)`)
			s.try("boss", "23503", `UPDATE d_answer SET inspection_id = `+id+` WHERE id = #20`)
		}

		// A record takes along what nobody could delete by itself.
		s.owner(`UPDATE d_inspection SET status = 'finished' WHERE id = #10`)
		s.try("boss", wrongStatus, `DELETE FROM d_answer WHERE id = #20`)
		s.owner(`UPDATE d_inspection SET status = 'draft' WHERE id = #10`)
		s.try("boss", 1, `DELETE FROM d_note WHERE id = #20`, `DELETE FROM d_inspection WHERE id = #10`)
		s.try("boss", int64(0), `DELETE FROM d_note WHERE id = #20`, `DELETE FROM d_inspection WHERE id = #10`, `SELECT FROM d_answer WHERE id = #20`)

		e := newStatusDB(t, env, inWorkspaces(statusExpenses), nil)
		e.owner(someExpenses)
		e.owner(`INSERT INTO d_tag (workspace_id, id, name) VALUES ($ws, #30, 't'), ($ws, #31, 'u')`)
		e.owner(`INSERT INTO d_expense_tags (workspace_id, expense_id, tag_id) VALUES ($ws, #10, #30), ($ws, #11, #30), ($ws, #13, #30)`)
		e.owner(`INSERT INTO d_decision (workspace_id, id, expense_id, decision) VALUES ($ws, #21, #13, 'rejected')`)
		e.try("boss", 1, `INSERT INTO d_expense_tags (expense_id, tag_id) VALUES (#10, #31)`)
		e.try("boss", wrongStatus, `INSERT INTO d_expense_tags (expense_id, tag_id) VALUES (#11, #31)`)
		e.try("boss", 1, `DELETE FROM d_expense_tags WHERE expense_id = #10`)
		e.try("boss", wrongStatus, `DELETE FROM d_expense_tags WHERE expense_id = #11`)
		e.try("boss", "23503", `INSERT INTO d_expense_tags (expense_id, tag_id) VALUES (#40, #31)`)
		e.try("boss", 1, `DELETE FROM d_expense WHERE id = #13`) // with its decision, and its tags
		e.try("boss", 1, `INSERT INTO d_decision (expense_id, decision) VALUES (#11, 'approved')`)
		for _, id := range []string{"#10", "#12", "#13"} {
			e.try("boss", wrongStatus, `INSERT INTO d_decision (expense_id, decision) VALUES (`+id+`, 'approved')`)
		}
	})
}

func TestStatusTellsNobody(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, inWorkspaces(statusInspections), nil)
		s.owner(someInspections)
		for _, id := range []string{"#10", "#11"} {
			s.try("reader", "PT403 not_allowed", `INSERT INTO d_answer (inspection_id) VALUES (`+id+`)`)
			s.try("own", refusedRight, `INSERT INTO d_answer_photos (answer_id, photo_id) VALUES (#21, #31)`) // the answer is a program's
			// Somebody of no workspace at all, and into one that isn't theirs.
			if _, err := at.By("nobody", s.ws).Exec(s.pool, ids(`INSERT INTO d_answer (inspection_id) VALUES (`+id+`)`)); at.Code(err) != "PT403 not_allowed_in_workspace" {
				t.Errorf("nobody: %v", err)
			}
		}
	})
}

func TestSince(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, inWorkspaces(statusExpenses), nil)
		s.owner(someExpenses)
		closed := func(id, want string) {
			t.Helper()
			got := one(t, s.pool, ids(`SELECT CASE WHEN closed_at IS NULL THEN 'empty' WHEN closed_at = '2020-01-01Z' THEN 'given' WHEN closed_at > now() - interval '1 minute' THEN 'now' ELSE 'other' END FROM d_expense WHERE id = `+id))
			if got != want {
				t.Errorf("%s: %s, want %s", id, got, want)
			}
		}
		closed("#10", "empty")
		closed("#12", "now") // came in with that status
		s.owner(`UPDATE d_expense SET closed_at = '2020-01-01Z' WHERE id = #12`)
		s.owner(`UPDATE d_expense SET status = 'rejected' WHERE id = #12`)
		closed("#12", "given") // stays in the list
		s.owner(`UPDATE d_expense SET status = 'draft' WHERE id = #12`)
		closed("#12", "empty")
		s.owner(`UPDATE d_expense SET status = 'approved' WHERE id = #12`)
		closed("#12", "now")
		s.owner(`UPDATE d_expense SET status = 'approved', closed_at = '2020-01-01Z' WHERE id = #11`)
		closed("#11", "given")
		s.owner(`INSERT INTO d_expense (workspace_id, id, title, status, closed_at) VALUES ($ws, #30, 'x', 'approved', '2020-01-01Z')`)
		closed("#30", "given")

		// Back to draft by hand, though the time that it empties is locked.
		if n, err := at.By("own", s.ws).Exec(s.pool, ids(`UPDATE d_expense SET status = 'draft' WHERE id = #13`)); n != 1 || err != nil {
			t.Errorf("back to draft: %d, %v", n, err)
		}
		closed("#13", "empty")
	})
	t.Run("rows from before", func(t *testing.T) {
		on := `{"status":["approved"],"paid":[true]}`
		set := func(k string) string {
			return `{"kind":"set_db","target":{"level":"field","domain":"d","model":"m","field":"at"},"key":"since",` + `"` + k + `":` + on + `}`
		}
		raw := upDown(`{"m":{"status":{"type":"enum","values":["draft","approved"]},"paid":"boolean","at":{"type":"date_time","nullable":true}}}`, steps(set("to")), steps(set("from")))
		onBoth(t, func(t *testing.T, env string) { // without access rules, so with an enum type
			pool := testdb.New(t, env)
			mustRun(t, pool, apply(raw, intp(1)))
			exec(t, pool, `INSERT INTO d_m (id, status, paid) VALUES (`+v7+`, 'approved', true)`)
			mustRun(t, pool, apply(raw, nil))
			at := func(set, want string) {
				t.Helper()
				if got := one(t, pool, `UPDATE d_m SET `+set+` RETURNING CASE WHEN at IS NULL THEN 'empty' WHEN at = now() THEN 'now' ELSE 'other' END`); got != want {
					t.Errorf("%s: %s, want %s", set, got, want)
				}
			}
			at(`paid = paid, status = status`, "empty") // from before the setting
			at(`paid = false`, "empty")
			at(`paid = true`, "now")
			at(`status = 'draft'`, "empty")
			at(`paid = false, at = '2020-01-01Z'`, "other") // nothing enters or leaves
			at(`paid = true, status = 'approved'`, "now")   // the old time isn't a given one
			wantClosed(t, pool)
			noDrift(t, pool, raw)
			mustRun(t, pool, rollback(raw, 1))
			at(`status = 'draft'`, "other")
			if n := count(t, pool, `SELECT count(*) FROM pg_namespace WHERE nspname = 'scalars_rules'`); n != 0 {
				t.Error("the schema of the rules stays")
			}
		})
	})
}

// Access rules go and come back: the other rules go with them, since stays.
func TestStatusWithoutAccess(t *testing.T) {
	const models = `{"m":{"$db":{"change":{"s":["on"]}},"title":"string","s":{"type":"enum","values":["on","off"]},"at":{"type":"date_time","nullable":true,"$db":{"set":"never","since":{"s":["off"]}}}}}`
	off := aStep{accessSteps[0][1], accessSteps[0][0]}
	raw := inWorkspaces(models, revision(sets("m", "", "change", `{"s":["on"]}`, ""), sets("m", "at", "set", `"never"`, ""), aStep{accessSteps[1][1], accessSteps[1][0]}, off))
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, raw, intp(1))
		for range 2 {
			s.owner(`INSERT INTO d_m (workspace_id, id, title, s) VALUES ($ws, #10, 'x', 'on'), ($ws, #11, 'x', 'off')`)
			s.try("boss", 1, `UPDATE d_m SET title = 'y' WHERE id = #10`)
			s.try("boss", wrongStatus, `UPDATE d_m SET title = 'y' WHERE id = #11`)
			s.owner(`DELETE FROM d_m`)
			mustRun(t, s.pool, ownJob(raw, nil))
			s.owner(`INSERT INTO d_m (id, title, s) VALUES (#10, 'x', 'on'), (#11, 'x', 'off')`)
			if got := one(t, s.pool, `SELECT string_agg(s::text || (at IS NULL), ' ' ORDER BY id) FROM d_m`); got != "ontrue offfalse" {
				t.Errorf("without access: %s", got)
			}
			noDrift(t, s.pool, raw)
			s.owner(`DELETE FROM d_m`)
			mustRun(t, s.pool, rollback(raw, 1))
			noDrift(t, s.pool, raw)
		}
	})
}

func TestStatusUpsert(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, inWorkspaces(statusInspections), nil)
		s.owner(someInspections)
		answer := func(id, inspection, result string) string {
			return `INSERT INTO d_answer (id, inspection_id, result) VALUES (` + id + `, ` + inspection + `, '` + result + `') ON CONFLICT (workspace_id, id) DO UPDATE SET inspection_id = EXCLUDED.inspection_id, result = EXCLUDED.result`
		}
		s.try("boss", 1, answer("#20", "#10", "problem"))
		s.try("boss", 1, answer("#23", "#10", "ok"))
		s.try("boss", wrongStatus, answer("#23", "#11", "ok"))
		s.try("boss", wrongStatus, answer("#21", "#11", "problem"))
		s.try("boss", 1, answer("#21", "#11", "ok")) // as it is
		s.try("boss", wrongStatus, answer("#20", "#11", "ok"))
		s.try("boss", wrongStatus, answer("#21", "#10", "ok"))
		title := `INSERT INTO d_inspection (id, title) VALUES (%s, 'x') ON CONFLICT (workspace_id, id) DO UPDATE SET title = EXCLUDED.title`
		s.try("boss", 1, fmt.Sprintf(title, "#10"))
		s.try("boss", wrongStatus, fmt.Sprintf(title, "#11"))
		s.try("reader", "PT403 not_allowed", answer("#21", "#11", "problem"))
	})
	// The parent comes with the same request. A foreign key only looks at the
	// end of it, so the rules mustn't wait for that.
	for _, key := range []string{"add", "change"} {
		t.Run(key+" with a new parent", func(t *testing.T) {
			raw := inWorkspaces(`{"m":{"$db":{"` + key + `":{"up.done":[false]}},"title":"string","done":"boolean","up":{"type":"link","to":"m","nullable":true}}}`)
			onBoth(t, func(t *testing.T, env string) {
				s := newStatusDB(t, env, raw, nil)
				s.owner(`INSERT INTO d_m (workspace_id, id, title, done) VALUES ($ws, #10, 'x', false)`)
				other, err := at.By("else", "").One(s.pool, `SELECT workspace_id FROM scalars_access.create_org('B')`)
				if err != nil {
					t.Fatal(err)
				}
				exec(t, s.pool, ids(`INSERT INTO d_m (workspace_id, id, title, done) VALUES ($1, #20, 'x', false)`), other)
				both := func(rows ...string) string {
					return `INSERT INTO d_m (id, title, done, up_id) VALUES ` + strings.Join(rows, ", ") + `
						ON CONFLICT (workspace_id, id) DO UPDATE SET title = EXCLUDED.title, done = EXCLUDED.done, up_id = EXCLUDED.up_id`
				}
				const child, open, done = `(#10, 'x', false, #11)`, `(#11, 'p', false, NULL)`, `(#11, 'p', true, NULL)`
				s.try("boss", "23503", both(child, done))
				s.try("boss", "23503", both(child, open)) // also refused: nobody knows yet what comes
				s.try("boss", wrongStatus, both(done, child))
				s.try("boss", 2, both(open, child))
				s.owner(`INSERT INTO d_m (workspace_id, id, title, done, up_id) VALUES ($ws, #12, 'p', false, NULL), ($ws, #13, 'c', false, #12)`)
				s.try("boss", 1, `UPDATE d_m SET up_id = NULL WHERE id = #13 AND up_id = #12`)
				s.try("boss", 1, both(`(#13, 'y', false, NULL)`))
				var said []string
				for _, id := range []string{"#20", "#21"} { // of another workspace, and of none
					_, err := at.By("boss", s.ws).Exec(s.pool, ids(`UPDATE d_m SET up_id = `+id+` WHERE id = #10`))
					var pg *pgconn.PgError
					if !errors.As(err, &pg) || pg.Code != "23503" {
						t.Fatalf("%s: %v", id, err)
					}
					said = append(said, pg.Message+pg.Detail+pg.Hint+pg.ConstraintName+pg.TableName)
				}
				if said[0] != said[1] {
					t.Errorf("a row of another workspace tells itself apart: %q", said)
				}
			})
		})
	}
}

func TestStatusOddNames(t *testing.T) {
	model := func(field, on, off, title string) string {
		return fmt.Sprintf(`{"$db":{"change":{%[1]q:[%[2]q]},"delete":{%[1]q:[%[2]q]}},%[4]q:"string",%[1]q:{"type":"enum","values":[%[2]q,%[3]q],"$db":{"default":%[2]q,"set":"later","moves":{%[2]q:[%[3]q]}}},"at":{"type":"date_time","nullable":true,"$db":{"set":"never","since":{%[1]q:[%[3]q]}}}}`, field, on, off, title)
	}
	child := func(link, to, field, on string) string {
		return fmt.Sprintf(`{"$db":{"add":{%q:[%q]}},%q:{"type":"link","to":%q}}`, link+"."+field, on, link, to)
	}
	q := func(name string) string { return pgx.Identifier{name}.Sanitize() }
	lit := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }
	// holds tries the rules of a table with a title, and of one below it.
	holds := func(s statusDB, table, field, on, off, title, below, link string) {
		s.t.Helper()
		s.owner(`INSERT INTO ` + table + ` (workspace_id, id, ` + q(title) + `, ` + q(field) + `) VALUES ($ws, #10, 'x', ` + lit(on) + `), ($ws, #11, 'x', ` + lit(off) + `)`)
		s.try("boss", 1, `UPDATE `+table+` SET `+q(title)+` = 'y' WHERE id = #10`)
		s.try("boss", wrongStatus, `UPDATE `+table+` SET `+q(title)+` = 'y' WHERE id = #11`)
		s.try("boss", wrongStatus, `DELETE FROM `+table+` WHERE id = #11`)
		s.try("boss", 1, `UPDATE `+table+` SET `+q(field)+` = `+lit(off)+` WHERE id = #10`)
		s.try("boss", wrongMove, `UPDATE `+table+` SET `+q(field)+` = `+lit(on)+` WHERE id = #11`)
		if got := count(s.t, s.pool, `SELECT count(*) FROM `+table+` WHERE at IS NOT NULL`); got != 1 {
			s.t.Errorf("%s: %d with a time", table, got)
		}
		s.try("boss", 1, `INSERT INTO `+below+` (`+q(link)+`) VALUES (#10)`)
		add := `INSERT INTO ` + below + ` (` + q(link) + `) VALUES (#11)`
		s.try("boss", wrongStatus, add)
		_, err := at.By("boss", s.ws).Exec(s.pool, ids(add))
		if d := detail(err); !strings.Contains(d, field) || !strings.Contains(d, on) || !strings.Contains(d, off) {
			s.t.Errorf("the detail: %s", d)
		}
	}
	const on, off = `it's 100% "on"`, `$rules$ \ off`
	long := strings.Repeat("m", 62)
	onBoth(t, func(t *testing.T, env string) {
		raw := inWorkspaces(`{` + fmt.Sprintf(`"%sa":%s,"%[1]sb":%[3]s,"up":%s,"below":%s,"under":%s,"after":%s`, long,
			model("new", on, off, "old"), model("k", "on", "off", "moves"), model("edited", "on", "off", "holds"),
			child("order", long+"a", "new", on), child("r", long+"b", "k", "on"), child(long, "up", "edited", "on")) + `}`)
		s := newStatusDB(t, env, raw, nil)
		// Both long names are cut, each its own way.
		table := func(column string) string {
			return one(t, s.pool, `SELECT attrelid::regclass::text FROM pg_attribute WHERE attrelid::regclass::text LIKE 'd_mm%' AND attname = '`+column+`'`)
		}
		holds(s, table("new"), "new", on, off, "old", "d_below", "order_id")
		holds(s, table("k"), "k", "on", "off", "moves", "d_under", "r_id")
		holds(s, "d_up", "edited", "on", "off", "holds", "d_after", one(t, s.pool, `SELECT attname::text FROM pg_attribute WHERE attrelid = 'd_after'::regclass AND attname LIKE 'mm%'`))
		noDrift(t, s.pool, raw)
		mustRun(t, s.pool, rollback(raw, 0))
	})
	// scalars allows no such names today, but the SQL must not depend on it.
	t.Run("quotes and capitals", func(t *testing.T) {
		const status, title = `St%a"t'us`, `Ti"tle`
		models := `{"A \"b\" c":` + model(status, on, off, title) + `,"Below":{"$db":{"add":{` + fmt.Sprintf("%q:[%q]", "of."+status, on) + `}},"of":{"type":"link","to":"up"}}}`
		onBoth(t, func(t *testing.T, env string) {
			s := newStatusDB(t, env, inWorkspaces(`{"tag":{"name":"string"}}`), nil)
			file := func(models string) *physical.Schema {
				v, err := jsonx.Decode([]byte(`{"$db":{"access":"workspace","id_default":"uuidv7"},"D":` + models + `}`))
				if err != nil {
					t.Fatal(err)
				}
				out, err := physical.Build(v.(*jsonx.Object), catalog.Default())
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			// A link can only name an ordinary model, so the table gets its name here.
			sc := file(strings.Replace(models, `A \"b\" c`, "up", 1))
			sc.Table("D:up").Name = `A "b" c`
			sc.Table("D:up").Key, sc.Table("D:up").Model = `D:A "b" c`, `D:A "b" c`
			sc = &physical.Schema{Tables: sc.Tables}
			for _, fk := range sc.Table("D:Below").ForeignKeys {
				if fk.RefTable == "D:up" {
					fk.RefTable = `D:A "b" c`
				}
			}
			exec(t, s.pool, `CREATE SCHEMA scalars_rules`)
			for _, tb := range sc.Tables {
				exec(t, s.pool, strings.Replace(sqlplan.TempTable(&physical.Table{Name: tb.Name, Key: tb.Key, Columns: tb.Columns, PrimaryKey: tb.PrimaryKey}), "TEMPORARY TABLE pg_temp.", "TABLE ", 1))
				exec(t, s.pool, `ALTER TABLE `+q(tb.Name)+` ENABLE ROW LEVEL SECURITY`)
			}
			for _, tb := range sc.Tables {
				for _, sql := range append(sqlplan.Rules(tb, nil, at.User), sqlplan.StatusSQL(sc, tb, "scalars_rules")...) {
					exec(t, s.pool, sql)
				}
			}
			holds(s, `"A ""b"" c"`, status, on, off, title, `"D_Below"`, "of_id")
		})
	})
	t.Run("two change names", func(t *testing.T) {
		two := `{"a":` + model("s", "x", "y", "t") + `,"b":` + model("s", "y", "x", "t") + `}`
		move := func(from, to string) aStep { return renames("model", `"domain":"d",`, from, to) }
		raw := inWorkspaces(two, revision(move("a", "c"), move("b", "a"), move("c", "b")))
		onBoth(t, func(t *testing.T, env string) {
			s := newStatusDB(t, env, raw, intp(1))
			s.owner(`INSERT INTO d_a (workspace_id, id, t, s) VALUES ($ws, #10, 'x', 'x'), ($ws, #11, 'x', 'y')`)
			s.owner(`INSERT INTO d_b (workspace_id, id, t, s) VALUES ($ws, #20, 'x', 'x'), ($ws, #21, 'x', 'y')`)
			check := func(a, b string) {
				t.Helper()
				s.try("boss", 1, `UPDATE `+a+` SET t = 'z' WHERE id = #10`)
				s.try("boss", wrongStatus, `UPDATE `+a+` SET t = 'z' WHERE id = #11`)
				s.try("boss", wrongStatus, `UPDATE `+b+` SET t = 'z' WHERE id = #20`)
				s.try("boss", 1, `UPDATE `+b+` SET t = 'z' WHERE id = #21`)
			}
			check("d_a", "d_b")
			for range 2 {
				mustRun(t, s.pool, ownJob(raw, nil))
				check("d_b", "d_a")
				mustRun(t, s.pool, rollback(raw, 1))
				check("d_a", "d_b")
			}
		})
	})
}

// A parent with every rule on its own status, and a child with every one on it.
const statusFamily = `{"p":{"$db":{"change":{"status":["open"],"paid":[false]},"delete":{"status":["open"]}},"title":"string",
		"paid":{"type":"boolean","$db":{"default":false}},
		"status":{"type":"enum","values":["open","closed"],"$db":{"default":"open","set":"later","moves":{"open":["closed"]}}},
		"at":{"type":"date_time","nullable":true,"$db":{"set":"never","since":{"status":["closed"]}}},
		"tags":{"type":"link","to":"tag","many":true}},
	"c":{"$db":{"add":{"up.status":["open"]},"change":{"up.status":["open"]},"delete":{"up.status":["open"]}},"title":"string",
		"up":{"type":"link","to":"p"},"tags":{"type":"link","to":"tag","many":true}},
	"tag":{"name":"string"}}`

const statusFamilyRows = `INSERT INTO d_tag (workspace_id, id, name) VALUES ($ws, #30, 't');
	INSERT INTO d_p (workspace_id, id, title, status) VALUES ($ws, #10, 'x', 'open'), ($ws, #11, 'x', 'closed');
	INSERT INTO d_c (workspace_id, id, title, up_id) VALUES ($ws, #20, 'x', #10), ($ws, #21, 'x', #11)`

// familyOf is the numbers of the tables of statusFamily, which stay whatever
// their names become.
func familyOf(t *testing.T, pool *pgxpool.Pool) (oids [4]string) {
	t.Helper()
	for i, n := range []string{"d_p", "d_c", "d_p_tags", "d_c_tags"} {
		oids[i] = one(t, pool, `SELECT '`+n+`'::regclass::oid::text`)
	}
	return oids
}

// keeps tries every rule of the family, by the names that there are now.
func (s statusDB) keeps(oids [4]string, when string) {
	t := s.t
	t.Helper()
	table := func(i int) string { return one(t, s.pool, `SELECT `+oids[i]+`::regclass::text`) }
	// The columns by what they were made for; dropped ones keep their number.
	col := func(i, n int) string {
		return one(t, s.pool, fmt.Sprintf(`SELECT quote_ident(attname) FROM pg_attribute WHERE attrelid = %s AND attnum = %d`, oids[i], n))
	}
	p, c, pt, ct := table(0), table(1), table(2), table(3)
	failed := t.Failed()
	s.try("boss", 1, `UPDATE `+p+` SET title = 'y' WHERE id = #10`)
	s.try("boss", wrongStatus, `UPDATE `+p+` SET title = 'y' WHERE id = #11`)
	s.try("boss", wrongStatus, `DELETE FROM `+p+` WHERE id = #11`)
	s.try("boss", wrongMove, `UPDATE `+p+` SET `+col(0, 6)+` = 'open' WHERE id = #11`)
	s.try("boss", 1, `UPDATE `+p+` SET `+col(0, 6)+` = 'closed' WHERE id = #10`)
	s.try("boss", 1, `UPDATE `+c+` SET title = 'y' WHERE id = #20`)
	s.try("boss", wrongStatus, `UPDATE `+c+` SET title = 'y' WHERE id = #21`)
	s.try("boss", wrongStatus, `UPDATE `+c+` SET `+col(1, 5)+` = #11 WHERE id = #20`)
	s.try("boss", wrongStatus, `DELETE FROM `+c+` WHERE id = #21`)
	s.try("boss", 1, `DELETE FROM `+c+` WHERE id = #20`)
	for i, j := range []string{pt, ct} {
		open, locked := []string{"#10", "#20"}[i], []string{"#11", "#21"}[i]
		cols := col(i+2, 2) + `, ` + col(i+2, 3)
		s.try("boss", 1, `INSERT INTO `+j+` (`+cols+`) VALUES (`+open+`, #30)`)
		s.try("boss", wrongStatus, `INSERT INTO `+j+` (`+cols+`) VALUES (`+locked+`, #30)`)
	}
	if n := count(t, s.pool, `SELECT count(*) FROM `+p+` WHERE (`+col(0, 7)+` IS NULL) <> (`+col(0, 6)+` = 'open')`); n != 0 {
		t.Errorf("%d times don't follow the status", n)
	}
	if !failed && t.Failed() {
		t.Logf("that was %s", when)
	}
}

// aStep is a step and the one that takes it back.
type aStep [2]string

func renames(kind, at, from, to string) aStep {
	step := func(from, to, more string) string {
		return `{"kind":"rename_` + kind + `",` + at + `"from":"` + from + `","to":"` + to + `","rewrites":[]` + more + `}`
	}
	return aStep{step(from, to, ""), step(to, from, `,"reversed":true`)}
}

// linkedTo says that the link field of d:m follows a rename of its model.
func (s aStep) linkedTo(m, field, from, to string) aStep {
	for i := range s {
		s[i] = strings.Replace(s[i], `"rewrites":[]`, `"rewrites":[{"at":{"domain":"d","model":"`+m+`","field":"`+field+`","path":["to"]},"from":"`+from+`","to":"`+to+`"}]`, 1)
	}
	return s
}

// fills adds a required field to d:m, so the rows that are there are changed in
// batches of their own.
func fills(domain, m, name string) aStep {
	step := func(kind, more string) string {
		return `{"kind":"` + kind + `_field","domain":"` + domain + `","model":"` + m + `","name":"` + name + `","definition":"string","index":0` + more + `}`
	}
	return aStep{step("add", `,"backfill":"old"`), step("remove", "")}
}

// sets changes a setting of d:m, or of a field of it; "" for none.
func sets(m, field, key, from, to string) aStep {
	target := `"level":"model","domain":"d","model":"` + m + `"`
	if field != "" {
		target = `"level":"field","domain":"d","model":"` + m + `","field":"` + field + `"`
	}
	step := func(from, to string) string {
		s := `{"kind":"set_db","target":{` + target + `},"key":"` + key + `"`
		if from != "" {
			s += `,"from":` + from
		}
		if to != "" {
			s += `,"to":` + to
		}
		return s + "}"
	}
	return aStep{step(from, to), step(to, from)}
}

func changes(m, field, from, to string) aStep {
	step := func(from, to string) string {
		return `{"kind":"change_field","domain":"d","model":"` + m + `","name":"` + field + `","from":` + from + `,"to":` + to + `}`
	}
	return aStep{step(from, to), step(to, from)}
}

var (
	projectStep = func(key, value string) aStep {
		set := `{"kind":"set_db","target":{"level":"project"},"key":"` + key + `",`
		return aStep{set + `"to":"` + value + `"}`, set + `"from":"` + value + `"}`}
	}
	accessSteps = []aStep{projectStep("access", "workspace"), projectStep("id_default", "uuidv7")}
)

func revision(all ...aStep) [2]string {
	var up, down []string
	for _, s := range all {
		up, down = append(up, s[0]), append([]string{s[1]}, down...)
	}
	return [2]string{steps(up...), steps(down...)}
}

// inWorkspaces is a bundle whose first version has the domain d with these
// models, and access rules.
func inWorkspaces(models string, more ...[2]string) []byte {
	first := revision(append(slices.Clone(accessSteps), aStep{addD(models), dropD(models)})...)
	return bundletest.Make("status", append([][2]string{first}, more...)...)
}

func TestStatusMoves(t *testing.T) {
	on := func(m string) string { return `"domain":"d","model":"` + m + `",` }
	for name, c := range map[string]struct {
		step         aStep
		domain, p, c string // the names afterwards
	}{
		"the status": {renames("field", on("p"), "status", "state"), "d", "p", "c"},
		"the time":   {renames("field", on("p"), "at", "since"), "d", "p", "c"},
		"the link":   {renames("field", on("c"), "up", "over"), "d", "p", "c"},
		"many links": {renames("field", on("c"), "tags", "labels"), "d", "p", "c"},
		"the parent": {renames("model", `"domain":"d",`, "p", "q").linkedTo("c", "up", "p", "q"), "d", "q", "c"},
		"the child":  {renames("model", `"domain":"d",`, "c", "q"), "d", "p", "q"},
		"the domain": {renames("domain", ``, "d", "e"), "e", "p", "c"},
		"schemas":    {projectStep("tables", "schema"), "d", "p", "c"},
	} {
		t.Run(name, func(t *testing.T) {
			raw := inWorkspaces(statusFamily, revision(c.step, fills(c.domain, c.p, "more"), fills(c.domain, c.c, "more")))
			onBoth(t, func(t *testing.T, env string) {
				s := newStatusDB(t, env, raw, intp(1))
				s.owner(statusFamilyRows)
				oids := familyOf(t, s.pool)
				s.keeps(oids, "at first")
				for range 2 {
					mustRun(t, s.pool, ownJob(raw, nil))
					s.keeps(oids, "up")
					noDrift(t, s.pool, raw)
					mustRun(t, s.pool, rollback(raw, 1))
					s.keeps(oids, "down")
					noDrift(t, s.pool, raw)
				}
			})
		})
	}
}

// Stopped after every statement, a version ends with its rules, and at no
// moment is an old row freer than before and after.
func TestStoppedStatus(t *testing.T) {
	field := func(m, from, to string) aStep { return renames("field", `"domain":"d","model":"`+m+`",`, from, to) }
	model := func(from, to string) aStep { return renames("model", `"domain":"d",`, from, to) }
	const paid = `"domain":"d","model":"p","name":"paid","definition":{"type":"boolean","$db":{"default":false}},"index":1}`
	const both, open = `{"status":["open"],"paid":[false]}`, `{"status":["open"]}`
	const rest = `,"$db":{"default":"open","set":"later","moves":{"open":["closed"]}}}`
	for name, second := range map[string][]aStep{
		"names": {
			sets("p", "", "change", both, open), {`{"kind":"remove_field",` + paid, `{"kind":"add_field",` + paid}, fills("d", "p", "one"),
			field("p", "status", "state"), fills("d", "c", "one"),
			model("p", "q").linkedTo("c", "up", "p", "q"), fills("d", "q", "two"),
			field("c", "up", "over"), fills("d", "c", "two"),
			model("c", "p"), fills("d", "p", "three"),
		},
		// Between these steps the settings don't fit, or aren't there.
		"settings": {
			sets("p", "status", "default", `"open"`, ""), fills("d", "p", "one"), sets("p", "status", "default", "", `"open"`),
			sets("p", "", "change", both, ""), sets("c", "", "add", `{"up.status":["open"]}`, ""), fills("d", "c", "one"),
			field("p", "status", "state"), fills("d", "p", "two"),
			sets("p", "", "change", "", `{"state":["open"],"paid":[false]}`), sets("c", "", "add", "", `{"up.state":["open"]}`),
		},
		"schemas": {
			fills("d", "p", "one"), projectStep("tables", "schema"), fills("d", "c", "one"),
			changes("p", "status", `{"type":"enum","values":["open","closed"]`+rest, `{"type":"enum","values":["open","closed","lost"]`+rest),
			fills("d", "c", "two"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			raw := inWorkspaces(statusFamily, revision(second...))
			onBoth(t, func(t *testing.T, env string) {
				s := newStatusDB(t, env, raw, intp(1))
				s.owner(statusFamilyRows)
				oids := familyOf(t, s.pool)
				trace := &stopper{}
				cfg := s.pool.Config().Copy()
				cfg.ConnConfig.Tracer, cfg.MaxConns = trace, 1
				traced, err := pgxpool.NewWithConfig(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer traced.Close()
				state, stops, moved := position(t, s.pool), 0, 0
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
					if now := position(t, s.pool); now != state {
						state, n = now, 0
						moved++
						if tableExists(t, s.pool, "d.p") { // closed until the end; look behind that
							exec(t, s.pool, `GRANT USAGE ON SCHEMA d TO `+at.User)
						}
						s.keeps(oids, fmt.Sprintf("part %d", moved))
						// The app goes on, so there is something to fill.
						s.owner(`UPDATE ` + one(t, s.pool, `SELECT `+oids[0]+`::regclass::text`) + ` SET title = 'x'`)
					}
				}
				if moved < 4 {
					t.Errorf("left partial only %d times", moved)
				}
				s.keeps(oids, "the end")
				noDrift(t, s.pool, raw)
				whole := newStatusDB(t, env, raw, nil)
				if got, want := rulesIn(t, s.pool), rulesIn(t, whole.pool); !slices.Equal(got, want) {
					t.Errorf("other rules than without a stop\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
				}
			})
		})
	}
}

// rulesIn is every trigger and function of the rules, as Postgres has them.
func rulesIn(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	r, err := pool.Query(context.Background(), `SELECT pg_get_triggerdef(oid) FROM pg_trigger WHERE NOT tgisinternal AND tgname LIKE 'scalars%' AND tgrelid::regclass::text NOT LIKE 'scalars_access.%'
		UNION ALL SELECT pg_get_functiondef(oid) FROM pg_proc WHERE pronamespace = 'scalars_rules'::regnamespace ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(r, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// An app's connection stays open while the type of a column changes. A function
// remembers the types that it saw, so it has to be written again.
func TestStatusKeepsUpWithTypes(t *testing.T) {
	const text, num = `"string"`, `"int32"`
	typed := func(def string) string {
		return `{"m":{"$db":{"change":{"s":["on"]}},"s":{"type":"enum","values":["on","off"]},"n":` + def + `}}`
	}
	raw := inWorkspaces(typed(num), revision(changes("m", "n", num, text)))
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, raw, intp(1))
		s.owner(`INSERT INTO d_m (workspace_id, id, s, n) VALUES ($ws, #10, 'on', '1'), ($ws, #11, 'off', '1')`)
		cfg := s.pool.Config().Copy()
		cfg.MaxConns = 1
		app, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer app.Close()
		a := statusDB{t, app, s.ws}
		check := func() {
			t.Helper()
			a.try("boss", 1, `UPDATE d_m SET n = '2' WHERE id = #10`)
			a.try("boss", wrongStatus, `UPDATE d_m SET n = '2' WHERE id = #11`)
			a.try("boss", 1, `UPDATE d_m SET n = '1' WHERE id = #11`)
		}
		check()
		mustRun(t, s.pool, ownJob(raw, nil))
		check()
		mustRun(t, s.pool, rollback(raw, 1))
		check()
	})
}

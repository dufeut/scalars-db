//go:build integration

package scalarsdb_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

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
	notReady    = "PT409 not_ready"
	changedNow  = "PT409 changed_meanwhile"
	notYourOwn  = "PT403 not_your_own"
	wrongLevel  = "PT500 needs_read_committed"
)

// statusDB is a database with people in the workspace ws, named like their
// roles, and "boss", who owns it.
type statusDB struct {
	t           *testing.T
	pool, admin *pgxpool.Pool
	ws          string
}

func newStatusDB(t *testing.T, env string, raw []byte, to *int) statusDB {
	t.Helper()
	pool, admin := at.New(t, env)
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
	return statusDB{t, pool, admin, ws}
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
	// A read rule calls what gives the linked rows; without the schema nobody else can.
	if n := count(t, pool, `SELECT count(*) FROM pg_proc p, aclexplode(coalesce(proacl, acldefault('f', proowner))) x WHERE pronamespace = 'scalars_rules'::regnamespace AND x.grantee <> proowner AND NOT (x.grantee = '`+at.User+`'::regrole AND proname LIKE '% linked')`); n != 0 {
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

// The samples of the design again, with an amount that may be empty in a decision,
// and an answer that needs two things and may move to another inspection.
const (
	approvals = `{"expense":{
		"$db":{"change":{"status":["draft"]},"delete":{"status":["draft","rejected"]}},
		"title":"string","amount_cents":"int32",
		"status":{"type":"enum","values":["draft","submitted","approved","rejected"],
			"$db":{"default":"draft","set":"later","moves":{"draft":["submitted"],"submitted":["draft"],"rejected":["draft"]}}},
		"closed_at":{"type":"date_time","nullable":true,"$db":{"set":"never","since":{"status":["approved","rejected"]}}}
	},
	"decision":{
		"$db":{"add":{"expense.status":["submitted"],"expense.created_by":"others"},"then":{"expense.status":"decision"},"delete":"never"},
		"expense":{"type":"link","to":"expense","$db":{"set":"once","on_delete":"cascade"}},
		"decision":{"type":"enum","values":["approved","rejected"],"$db":{"set":"once"}},
		"amount_cents":{"type":"int32","nullable":true,"$db":{"set":"once","matches":"expense.amount_cents"}}
	}}`
	finishing = `{"photo":{"name":"string"},"inspection":{
		"$db":{"change":{"status":["draft"]},"delete":{"status":["draft"]}},
		"title":"string","tags":{"type":"link","to":"photo","many":true},
		"status":{"type":"enum","values":["draft","finished"],
			"$db":{"default":"draft","set":"later","moves":{"draft":["finished"]},"needs":{"finished":{"answer.result":["ok","problem"],"answer.seen":[true]}}}}
	},
	"answer":{
		"$db":{"add":{"inspection.status":["draft"]},"change":{"inspection.status":["draft"]},"delete":{"inspection.status":["draft"]}},
		"inspection":{"type":"link","to":"inspection","$db":{"on_delete":"cascade"}},
		"result":{"type":"enum","values":["ok","problem","open"],"nullable":true},
		"seen":{"type":"boolean","nullable":true,"$db":{"default":true}},
		"photos":{"type":"link","to":"photo","many":true}
	}}`
	toDecide = `INSERT INTO d_expense (workspace_id, id, title, amount_cents, status, created_by) VALUES ($ws, #10, 'draft', 700, 'draft', 'own'),
		($ws, #11, 'sent', 700, 'submitted', 'own'), ($ws, #12, 'boss', 700, 'submitted', 'boss'), ($ws, #13, 'a program', 700, 'submitted', NULL), ($ws, #20, 'more', 700, 'submitted', 'own')`
	toFinish = `INSERT INTO d_photo (workspace_id, id, name) VALUES ($ws, #30, 'p');
		INSERT INTO d_inspection (workspace_id, id, title) VALUES ($ws, #10, 'answered'), ($ws, #11, 'empty'), ($ws, #12, 'nothing'), ($ws, #13, 'unseen');
		INSERT INTO d_answer (workspace_id, id, inspection_id, result, seen) VALUES ($ws, #20, #10, 'ok', true), ($ws, #21, #10, 'problem', true),
			($ws, #22, #11, 'ok', true), ($ws, #23, #11, NULL, true), ($ws, #30, #13, 'ok', NULL)`
)

// An order that needs its items done, each approved by a review. An item names its
// own fields in change too, which are then free of these conditions alone.
const (
	ordering = `{"order":{"status":{"type":"enum","values":["open","done"],
			"$db":{"default":"open","set":"later","needs":{"done":{"item.done":[true],"item.state":["approved"]}}}}},
	"item":{"$db":{"add":{"order.status":["open"]},"change":{"order.status":["open"],"done":[false],"state":["submitted"]}},
		"title":{"type":"string","nullable":true},"done":"boolean","state":{"type":"enum","values":["submitted","approved","rejected"]},
		"order":{"type":"link","to":"order"},"labels":{"type":"link","to":"label","many":true}},
	"label":{"name":"string"},
	"review":{"$db":{"add":{"item.state":["submitted"]},"then":{"item.state":"says"}},
		"item":{"type":"link","to":"item","$db":{"set":"once"}},"says":{"type":"enum","values":["approved","rejected"],"$db":{"set":"once"}}}}`
	toOrder = `INSERT INTO d_order (workspace_id, id) VALUES ($ws, #10), ($ws, #11);
		INSERT INTO d_item (workspace_id, id, done, state, order_id) VALUES ($ws, #20, true, 'approved', #10), ($ws, #21, false, 'submitted', #11)`
)

func TestStatusOwnFieldBelow(t *testing.T) {
	const done = `UPDATE d_order SET status = 'done' WHERE id = `
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, inWorkspaces(ordering), nil)
		s.owner(toOrder)
		// Under an open order the named fields move, and hold the others back.
		s.try("boss", 1, `UPDATE d_item SET done = false WHERE id = #20`)
		s.try("boss", 1, `UPDATE d_item SET state = 'rejected' WHERE id = #20`)
		s.try("boss", wrongStatus, `UPDATE d_item SET title = 'x' WHERE id = #20`)
		s.try("boss", 1, `UPDATE d_item SET title = 'x' WHERE id = #21`)
		// Under one that is done nothing does.
		s.try("boss", wrongStatus, done+`#10`, `UPDATE d_item SET done = false WHERE id = #20`)
		s.try("boss", wrongStatus, done+`#10`, `UPDATE d_item SET state = 'rejected' WHERE id = #20`)
		s.try("boss", 1, done+`#10`, `UPDATE d_item SET done = true, state = 'approved' WHERE id = #20`) // as it is
		// A review makes an item ready, and can't undo it.
		s.try("boss", notReady, `UPDATE d_item SET done = true WHERE id = #21`, done+`#11`)
		review := func(says string) string { return `INSERT INTO d_review (item_id, says) VALUES (#21, '` + says + `')` }
		s.try("boss", 1, `UPDATE d_item SET done = true WHERE id = #21`, review("approved"), done+`#11`)
		s.try("boss", notReady, `UPDATE d_item SET done = true WHERE id = #21`, review("rejected"), done+`#11`)
		s.try("boss", wrongStatus, `UPDATE d_item SET done = true WHERE id = #21`, review("approved"), done+`#11`, review("rejected"))
	})
}

// decides adds a decision.
func decides(expense, decision, amount string) string {
	return `INSERT INTO d_decision (expense_id, decision, amount_cents) VALUES (` + expense + `, '` + decision + `', ` + amount + `)`
}

func TestDecision(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		raw := inWorkspaces(approvals)
		s := newStatusDB(t, env, raw, nil)
		s.owner(toDecide)
		if _, err := scalarsdb.ApplyRoles(t.Context(), rolesOf(`{"all":{"*":"full"},"own":{"*":{"read":"all","add":"all","change":"own","delete":"own"}},
			"reader":{"*":"read"},"approver":{"*":"read","d:decision":{"read":"all","add":"all"}}}`), false, s.pool); err != nil {
			t.Fatal(err)
		}
		exec(t, s.pool, `INSERT INTO scalars_access.org_members SELECT id, 'approver', 'member' FROM scalars_access.orgs`)
		exec(t, s.pool, `INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES ($1, 'approver', '{approver}')`, s.ws)
		is := func(id, status, closed string) string {
			return `SELECT FROM d_expense WHERE id = ` + id + ` AND status = '` + status + `' AND closed_at ` + closed
		}
		for _, who := range []string{"approver", "all"} {
			s.try(who, 1, decides("#11", "approved", "700"))
			s.try(who, 1, decides("#11", "approved", "700"), is("#11", "approved", "= now()"))
			s.try(who, 1, decides("#11", "rejected", "700"), is("#11", "rejected", "= now()"))
			s.try(who, wrongStatus, decides("#11", "rejected", "700"), decides("#11", "approved", "700"))
			s.try(who, wrongStatus, decides("#11", "rejected", "700")+`, (#11, 'approved', 700)`)
			s.try(who, 2, decides("#11", "rejected", "700")+`, (#20, 'approved', 700)`)
			s.try(who, 1, decides("#13", "approved", "700")) // nobody's
			s.try(who, wrongStatus, decides("#10", "approved", "700"))
			for _, amount := range []string{"699", "NULL"} {
				s.try(who, changedNow, decides("#11", "approved", amount))
			}
			s.try(who, "23503", decides("#40", "approved", "700"))
		}
		s.try("approver", "PT403 not_allowed", `UPDATE d_expense SET status = 'draft' WHERE id = #11`)
		s.try("own", wrongMove, `UPDATE d_expense SET status = 'approved' WHERE id = #11`)
		s.try("reader", "PT403 not_allowed", decides("#11", "approved", "700"))
		s.try("own", notYourOwn, decides("#11", "approved", "700"))
		s.try("boss", notYourOwn, decides("#12", "approved", "700"))
		s.try("all", 1, decides("#12", "approved", "700"))
		// One's own comes first, then the status, then the amount.
		s.try("own", notYourOwn, decides("#10", "approved", "1"))
		s.try("boss", wrongStatus, decides("#10", "approved", "1"))

		says := func(who, sql string, want, not string) {
			t.Helper()
			_, err := at.By(who, s.ws).Exec(s.pool, ids(sql))
			if d := detail(err); !strings.Contains(d, want) || strings.Contains(d, not) {
				t.Errorf("the detail: %q (%v)", d, err)
			}
		}
		says("all", decides("#11", "approved", "699"), `"amount_cents"`, "700")
		says("own", decides("#11", "approved", "700"), `d:expense: "created_by"`, "submitted")
		says("all", decides("#10", "approved", "700"), `d:expense: "status" is "draft"`, "700")

		s.owner(`UPDATE d_expense SET status = 'submitted' WHERE id = #10`)
		s.owner(`INSERT INTO d_decision (workspace_id, id, expense_id, decision) VALUES ($ws, #30, #10, 'approved')`) // the owner's login isn't bound
		if got := one(t, s.pool, ids(`SELECT status FROM d_expense WHERE id = #10`)); got != "submitted" {
			t.Errorf("a program's decision made it %s", got)
		}
		wantClosed(t, s.pool)
		noDrift(t, s.pool, raw)
	})
	// A then is bound by its own add alone, not by change of the row that it moves.
	t.Run("in a closed period", func(t *testing.T) {
		raw := inWorkspaces(`{"period":{"open":"boolean"},
			"expense":{"$db":{"change":{"period.open":[true]}},"period":{"type":"link","to":"period"},
				"status":{"type":"enum","values":["submitted","approved"],"$db":{"default":"submitted","set":"later","moves":{"submitted":["approved"]}}}},
			"decision":{"$db":{"add":{"expense.status":["submitted"]},"then":{"expense.status":"decision"}},
				"expense":{"type":"link","to":"expense","$db":{"set":"once"}},"decision":{"type":"enum","values":["approved"],"$db":{"set":"once"}}}}`)
		onBoth(t, func(t *testing.T, env string) {
			s := newStatusDB(t, env, raw, nil)
			s.owner(`INSERT INTO d_period (workspace_id, id, open) VALUES ($ws, #30, true), ($ws, #31, false)`)
			s.owner(`INSERT INTO d_expense (workspace_id, id, period_id) VALUES ($ws, #10, #30), ($ws, #11, #31)`)
			s.try("boss", 1, `UPDATE d_expense SET status = 'approved' WHERE id = #10`)
			s.try("boss", wrongStatus, `UPDATE d_expense SET status = 'approved' WHERE id = #11`)
			s.try("boss", 1, `INSERT INTO d_decision (expense_id, decision) VALUES (#11, 'approved')`, `SELECT FROM d_expense WHERE id = #11 AND status = 'approved'`)
		})
	})
}

// What gets past the rules, as docs/access.md says: a function with the owner's
// rights, and what Postgres itself does when a row that others link to goes.
func TestStatusPassedBy(t *testing.T) {
	raw := inWorkspaces(`{"period":{"open":"boolean"},
		"expense":{"$db":{"change":{"period.open":[true]}},"title":"string",
			"period":{"type":"link","to":"period","nullable":true,"$db":{"on_delete":"set_null"}},
			"payer":{"type":"string","nullable":true,"$db":{"person":"member","on_delete":"set_null"}},
			"status":{"type":"enum","values":["submitted","approved"],"$db":{"default":"submitted","set":"later"}}},
		"decision":{"$db":{"add":{"expense.status":["submitted"]},"then":{"expense.status":"decision"},"delete":"never"},
			"expense":{"type":"link","to":"expense","$db":{"set":"once","on_delete":"cascade"}},"decision":{"type":"enum","values":["approved"],"$db":{"set":"once"}}},
		"share":{"$db":{"delete":{"expense.status":["submitted"]}},"expense":{"type":"link","to":"expense"},
			"who":{"type":"string","$db":{"person":"member","on_delete":"cascade"}}}}`)
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, raw, nil)
		s.owner(`INSERT INTO d_period (workspace_id, id, open) VALUES ($ws, #30, false);
			INSERT INTO d_expense (workspace_id, id, title, period_id, payer, status) VALUES ($ws, #10, 'x', #30, 'reader', 'submitted'), ($ws, #11, 'x', #30, NULL, 'approved');
			INSERT INTO d_decision (workspace_id, id, expense_id, decision) VALUES ($ws, #20, #11, 'approved');
			INSERT INTO d_share (workspace_id, id, expense_id, who) VALUES ($ws, #40, #11, 'reader')`)
		exec(t, s.pool, `CREATE FUNCTION approve(e uuid) RETURNS void LANGUAGE sql SECURITY DEFINER AS $$ INSERT INTO public.d_decision (expense_id, decision) VALUES (e, 'approved') $$`)
		exec(t, s.pool, `GRANT EXECUTE ON FUNCTION approve TO `+at.User)
		s.try("boss", 1, `INSERT INTO d_decision (expense_id, decision) VALUES (#10, 'approved')`, `SELECT FROM d_expense WHERE id = #10 AND status = 'approved'`)
		s.try("boss", 1, `SELECT approve(#10)`, `SELECT FROM d_expense e JOIN d_decision ON expense_id = e.id WHERE e.id = #10 AND status = 'submitted'`)

		const rename, noPeriod = `UPDATE d_expense SET title = 'y' WHERE id = #10`, `DELETE FROM d_period WHERE id = #30`
		s.try("boss", wrongStatus, rename)
		s.try("boss", 1, noPeriod, rename)

		const leaves = `DELETE FROM scalars_access.members WHERE user_id = 'reader'`
		s.try("boss", wrongStatus, `UPDATE d_expense SET payer = NULL WHERE id = #10`)
		s.try("boss", 1, leaves, `SELECT FROM d_expense WHERE id = #10 AND payer IS NULL`)
		s.try("boss", wrongStatus, `DELETE FROM d_share`)
		s.try("boss", 0, leaves, `SELECT FROM d_share`)
		s.try("boss", refusedRight, `DELETE FROM d_decision`)
		s.try("boss", 0, leaves, `DELETE FROM d_expense WHERE id = #11`, `SELECT FROM d_decision`)
	})
}

// Errors come in their order also when each is about another row.
func TestDecisionOnTwo(t *testing.T) {
	const thing = `{"$db":{"access":"workspace"},"open":"boolean","n":{"type":"int32","$db":{"default":1}}}`
	raw := inWorkspaces(`{"a":` + thing + `,"b":` + thing + `,"m":{"$db":{"add":{"x.open":[true],"z.open":[true],"y.created_by":"others"}},
		"x":{"type":"link","to":"a","$db":{"set":"once"}},"y":{"type":"link","to":"b","$db":{"set":"once"}},"z":{"type":"link","to":"b","nullable":true,"$db":{"set":"once"}},
		"n":{"type":"int32","$db":{"set":"once","matches":"x.n"}}}}`)
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, raw, nil)
		for _, m := range []string{"a", "b"} {
			s.owner(`INSERT INTO d_` + m + ` (workspace_id, id, open, created_by) VALUES ($ws, #10, true, 'own'), ($ws, #11, false, 'own'), ($ws, #12, true, 'all')`)
		}
		add := func(x, y, z, n string) string {
			return `INSERT INTO d_m (x_id, y_id, z_id, n) VALUES (` + strings.Join([]string{x, y, z, n}, ", ") + `)`
		}
		s.try("all", 1, add("#10", "#10", "#12", "1")) // z may be one's own, and y closed
		s.try("all", 1, add("#10", "#11", "NULL", "1"))
		s.try("all", notYourOwn, add("#11", "#12", "#11", "2"))
		s.try("all", wrongStatus, add("#11", "#10", "NULL", "2"))
		s.try("all", wrongStatus, add("#10", "#10", "#11", "2"))
		s.try("all", changedNow, add("#10", "#10", "#12", "2"))
	})
}

// matches compares whatever can be stored in one column, and empty is a value.
func TestMatches(t *testing.T) {
	type field struct{ def, same, other string }
	fields := map[string]field{
		"decimal":  {`{"type":"decimal"%s}`, `1.50`, `1.51`},
		"digits":   {`{"type":"decimal","precision":9,"scale":2%s}`, `1.5`, `1.51`},
		"text":     {`{"type":"string"%s}`, `'a'`, `'A'`},
		"time":     {`{"type":"duration"%s}`, `'1 day'`, `'24 hours'`},
		"moment":   {`{"type":"date_time"%s}`, `'2020-01-01T01:00+01'`, `'2020-01-01T01:00Z'`},
		"bytes":    {`{"type":"binary"%s}`, `'\x01'`, `'\x02'`},
		"float":    {`{"type":"float64"%s}`, `0.1`, `0.10000000000000002`},
		"link":     {`{"type":"link","to":"tag"%s}`, `#30`, `#31`},
		"kind":     {`{"type":"enum","values":["x","y"]%s}`, `'x'`, `'y'`},
		"yes":      {`{"type":"boolean"%s}`, `true`, `false`},
		"list":     {`{"type":"array","items":"int32"%s}`, `'{1,2}'`, `'{2,1}'`},
		"times":    {`{"type":"array","items":"duration"%s}`, `'{1 day}'`, `'{24 hours}'`},
		"netmask":  {`{"type":"cidr"%s}`, `'10.0.0.0/8'`, `'10.0.0.0/9'`},
		"any_date": {`{"type":"date"%s}`, `'2020-01-01'`, `'2020-01-02'`},
	}
	with := func(def string, settings ...string) string {
		more := `,"nullable":true`
		if strings.Contains(def, "array") {
			settings = append(settings, `"store":"array"`)
		}
		if len(settings) > 0 {
			more += `,"$db":{` + strings.Join(settings, ",") + `}`
		}
		return fmt.Sprintf(def, more)
	}
	var of, own []string
	for name, f := range fields {
		of = append(of, `"`+name+`":`+with(f.def))
		own = append(own, `"my_`+name+`":`+with(f.def, `"set":"once"`, `"matches":"up.`+name+`"`))
	}
	models := `{"tag":{"name":"string"},"p":{` + strings.Join(of, ",") + `},"m":{"up":{"type":"link","to":"p","nullable":true,"$db":{"set":"once"}},` + strings.Join(own, ",") + `}}`
	raw := inWorkspaces(models)
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, raw, nil)
		s.owner(`INSERT INTO d_tag (workspace_id, id, name) VALUES ($ws, #30, 't'), ($ws, #31, 'u')`)
		s.owner(`INSERT INTO d_p (workspace_id, id) VALUES ($ws, #10), ($ws, #11)`)
		column := func(name string) string {
			if name == "link" {
				return "link_id"
			}
			return name
		}
		all, values := `INSERT INTO d_m (up_id`, `) VALUES (#11`
		for name, f := range fields {
			c := column(name)
			s.owner(`UPDATE d_p SET ` + c + ` = ` + f.same + ` WHERE id = #11`)
			all, values = all+`, my_`+c, values+`, `+f.same
			s.try("boss", changedNow, `INSERT INTO d_m (up_id, my_`+c+`) VALUES (#10, `+f.same+`)`) // empty there
			s.try("boss", 1, `INSERT INTO d_m (my_`+c+`) VALUES (`+f.same+`)`)                      // no link, nothing to match
		}
		s.try("boss", 1, `INSERT INTO d_m (up_id) VALUES (#10)`)
		s.try("boss", 1, all+values+`)`)
		s.try("boss", changedNow, `INSERT INTO d_m (up_id) VALUES (#11)`)
		for _, f := range fields {
			s.try("boss", changedNow, strings.Replace(all+values+`)`, `, `+f.same, `, `+f.other, 1))
		}
	})
}

func TestFinishing(t *testing.T) {
	const finish = `UPDATE d_inspection SET status = 'finished' WHERE id = `
	onBoth(t, func(t *testing.T, env string) {
		raw := inWorkspaces(finishing)
		s := newStatusDB(t, env, raw, nil)
		s.owner(toFinish)
		for _, who := range []string{"boss", "all"} {
			s.try(who, 1, finish+`#10`)
			s.try(who, 1, finish+`#12`)
			s.try(who, notReady, finish+`#11`)
			s.try(who, notReady, finish+`#13`) // the other field
			s.try(who, notReady, `UPDATE d_inspection SET status = 'finished' WHERE id IN (#10, #11)`)
			s.try(who, 1, `UPDATE d_answer SET result = 'ok' WHERE id = #23`, finish+`#11`)
			s.try(who, notReady, `UPDATE d_answer SET result = 'open' WHERE id = #23`, finish+`#11`)
			s.try(who, 1, `DELETE FROM d_answer WHERE id = #23`, finish+`#11`)
			s.try(who, notReady, `INSERT INTO d_answer (inspection_id) VALUES (#10)`, finish+`#10`)
			s.try(who, wrongStatus, finish+`#10`, `INSERT INTO d_answer (inspection_id) VALUES (#10)`)
			s.try(who, wrongStatus, finish+`#10`, `UPDATE d_answer SET result = NULL WHERE id = #20`)
			s.try(who, wrongStatus, finish+`#10`, `UPDATE d_answer SET inspection_id = #10 WHERE id = #23`)
			s.try(who, 1, `UPDATE d_inspection SET title = 'x' WHERE id = #11`)
		}
		_, err := at.By("boss", s.ws).Exec(s.pool, ids(finish+`#11`))
		if d := detail(err); !strings.Contains(d, `d:inspection: "status" is "draft"`) || !strings.Contains(d, `"result" of every d:answer`) || !strings.Contains(d, `"ok", "problem"`) {
			t.Errorf("the detail: %s", d)
		}
		for _, level := range []string{"REPEATABLE READ", "SERIALIZABLE"} {
			at := func(want string, sql string) {
				t.Helper()
				tx, err := s.pool.BeginTx(t.Context(), pgx.TxOptions{IsoLevel: pgx.TxIsoLevel(strings.ToLower(level))})
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = tx.Rollback(context.Background()) }()
				if err := at.By("boss", s.ws).Set(t.Context(), tx); err != nil {
					t.Fatal(err)
				}
				if _, err := tx.Exec(t.Context(), ids(sql)); at.Code(err) != want {
					t.Errorf("%s: %s: %v, want %q", level, sql, err, want)
				}
			}
			at(wrongLevel, finish+`#10`)
			at("", `UPDATE d_inspection SET title = 'x' WHERE id = #10`)
			at("", `UPDATE d_inspection SET status = 'draft' WHERE id = #10`)
			at("", `UPDATE d_answer SET result = NULL WHERE id = #20`)
			at("", `INSERT INTO d_answer (inspection_id) VALUES (#10)`)
		}
		s.owner(finish + `#11`) // the owner's login isn't bound
		noDrift(t, s.pool, raw)
	})
}

// A model that links to itself, with rows that come and change in one request.
func TestStatusOfItself(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, inWorkspaces(`{"m":{"$db":{"add":{"up.status":["open"]},"change":{"up.status":["open"]}},"ok":{"type":"boolean","nullable":true},
			"status":{"type":"enum","values":["open","done"],"$db":{"default":"open","set":"later","needs":{"done":{"m.ok":[true]}}}},
			"up":{"type":"link","to":"m","nullable":true}},
			"n":{"$db":{"add":{"up.status":["open"]},"then":{"up.status":"says"}},"says":{"type":"enum","values":["open","done"],"$db":{"set":"once"}},
			"status":{"type":"enum","values":["open","done"],"$db":{"default":"open","set":"later"}},"at":{"type":"date_time","nullable":true,"$db":{"set":"never","since":{"status":["done"]}}},
			"up":{"type":"link","to":"n","$db":{"set":"once"}}}}`), nil)
		s.owner(`INSERT INTO d_m (workspace_id, id, ok) VALUES ($ws, #10, true), ($ws, #13, true)`)
		s.owner(`INSERT INTO d_m (workspace_id, id, ok, up_id) VALUES ($ws, #11, true, #10), ($ws, #12, NULL, #13)`)
		both := func(rows ...string) string {
			return `INSERT INTO d_m (id, ok, up_id) VALUES ` + strings.Join(rows, ", ") + ` ON CONFLICT (workspace_id, id) DO UPDATE SET ok = EXCLUDED.ok, up_id = EXCLUDED.up_id`
		}
		const done = `UPDATE d_m SET status = 'done' WHERE id = `
		s.try("boss", 1, done+`#10`)
		s.try("boss", notReady, done+`#13`)
		s.try("boss", notReady, both(`(#11, NULL, #10)`), done+`#10`)
		s.try("boss", notReady, both(`(#20, NULL, #10)`), done+`#10`)
		s.try("boss", wrongStatus, done+`#10`, both(`(#20, true, #10)`))
		s.try("boss", wrongStatus, done+`#10`, both(`(#11, NULL, #10)`))
		s.try("boss", 1, both(`(#12, true, #13)`), done+`#13`)
		// Emptied and finished in one statement, in whatever order Postgres takes them.
		if _, err := at.By("boss", s.ws).Exec(s.pool, ids(`UPDATE d_m SET ok = NULL, status = 'done' WHERE id IN (#10, #11)`)); at.Code(err) != notReady && at.Code(err) != wrongStatus {
			t.Errorf("emptied and finished: %v", err)
		}
		// A row that is its own parent.
		s.try("boss", 1, `UPDATE d_m SET up_id = id WHERE id = #11`, done+`#11`)
		s.try("boss", notReady, `UPDATE d_m SET up_id = id WHERE id = #11`, `UPDATE d_m SET status = 'done', ok = NULL WHERE id = #11`)
		s.try("boss", notReady, `UPDATE d_m SET status = 'done', ok = NULL, up_id = id WHERE id = #11`)
		s.try("boss", 1, `UPDATE d_m SET ok = NULL WHERE id = #11`, `UPDATE d_m SET up_id = id WHERE id = #11`, `UPDATE d_m SET status = 'done', ok = true WHERE id = #11`)

		s.owner(`INSERT INTO d_n (workspace_id, id, says, up_id) VALUES ($ws, #10, 'open', #10)`)
		add := func(rows ...string) string {
			return `INSERT INTO d_n (id, says, up_id) VALUES ` + strings.Join(rows, ", ")
		}
		is := func(done string) string {
			return `SELECT FROM d_n WHERE (status = 'done') = (at IS NOT NULL) AND ('0' || right(id::text, 2)) || status IN (` + done + `)`
		}
		s.try("boss", 1, add(`(#11, 'done', #10)`), is(`'010done'`))
		s.try("boss", 2, add(`(#12, 'done', #11)`, `(#11, 'done', #10)`), is(`'010done', '011done'`))
		s.try("boss", 2, add(`(#11, 'done', #10)`, `(#12, 'done', #11)`), is(`'010done', '011done'`))
		s.try("boss", wrongStatus, add(`(#11, 'done', #10)`, `(#12, 'open', #10)`))
	})
}

// session is a request that stays open on a connection of its own.
type session struct {
	s    statusDB
	conn *pgxpool.Conn
	tx   pgx.Tx
	done chan error
}

func (s statusDB) session(who string) *session {
	s.t.Helper()
	conn, err := s.pool.Acquire(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	tx, err := conn.Begin(s.t.Context())
	if err == nil && who != "" {
		err = at.By(who, s.ws).Set(s.t.Context(), tx)
	}
	if err != nil {
		s.t.Fatal(err)
	}
	return &session{s, conn, tx, make(chan error, 1)}
}

func (c *session) run(sql string) error {
	_, err := c.tx.Exec(context.Background(), ids(sql))
	return err
}

// waits runs sql and returns when it is seen waiting for a lock of one of by. Only the
// server's own login sees what others wait for.
func (c *session) waits(sql string, by ...*session) {
	c.s.t.Helper()
	var pids []int32
	for _, b := range by {
		pids = append(pids, int32(b.conn.Conn().PgConn().PID()))
	}
	go func() { c.done <- c.run(sql) }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for waiting := false; !waiting; {
		select {
		case err := <-c.done:
			c.done <- err
			c.s.t.Errorf("%s: didn't wait (%v)", sql, err)
			return
		default:
		}
		if err := c.s.admin.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity WHERE pid = $1 AND wait_event_type = 'Lock' AND pg_blocking_pids(pid) && $2)`,
			c.conn.Conn().PgConn().PID(), pids).Scan(&waiting); err != nil {
			c.s.t.Fatalf("%s: never waited: %v", sql, err)
		}
	}
}

// end commits what worked, and frees the connection.
func (c *session) end(err error) string {
	if err == nil {
		err = c.tx.Commit(context.Background())
	} else {
		_ = c.tx.Rollback(context.Background())
	}
	c.conn.Release()
	return at.Code(err)
}

// Two people at once. The second waits for the first, and then sees what it did:
// one of them gets an error, and never both or none.
func TestStatusRaces(t *testing.T) {
	const finish, status = `UPDATE d_inspection SET status = 'finished' WHERE id = #10`, `SELECT status FROM d_inspection WHERE id = #10`
	const open = `SELECT status || (SELECT count(*) FROM d_decision) FROM d_expense WHERE id = #11`
	const empty = `SELECT status || (SELECT count(*) FROM d_answer WHERE inspection_id = #10 AND result IS NULL) FROM d_inspection WHERE id = #10`
	const photos = `SELECT status || (SELECT count(*) FROM d_answer_photos) FROM d_inspection WHERE id = #10`
	const tags = `SELECT status || (SELECT count(*) FROM d_inspection_tags) FROM d_inspection WHERE id = #10`
	const title = `SELECT status || title FROM d_inspection WHERE id = #10`
	const answers = `SELECT status || (SELECT count(*) FROM d_answer WHERE inspection_id = #10) FROM d_inspection WHERE id = #10`
	const items = `SELECT status || (SELECT count(*) FROM d_item WHERE order_id = #10 AND NOT done) FROM d_order WHERE id = #10`
	const (
		ordered  = `UPDATE d_order SET status = 'done' WHERE id = #10`
		undone   = `UPDATE d_item SET done = false WHERE id = #20`
		addEmpty = `INSERT INTO d_answer (inspection_id) VALUES (#10)`
		emptied  = `UPDATE d_answer SET result = NULL WHERE id = #21`
		moved    = `UPDATE d_answer SET inspection_id = #10 WHERE id = #23`
		remove   = `DELETE FROM d_answer WHERE id = #21`
		addPhoto = `INSERT INTO d_answer_photos (answer_id, photo_id) VALUES (#20, #30)`
		addTag   = `INSERT INTO d_inspection_tags (inspection_id, photo_id) VALUES (#10, #30)`
		rename   = `UPDATE d_inspection SET title = 'new' WHERE id = #10`
		again    = `UPDATE d_expense SET status = 'draft' WHERE id = #11; UPDATE d_expense SET amount_cents = 900 WHERE id = #11; UPDATE d_expense SET status = 'submitted' WHERE id = #11`
		amount   = `UPDATE d_expense SET amount_cents = 900 WHERE id = #11`
	)
	for name, c := range map[string]struct {
		models, rows   string
		one, two       string // who
		first, second  string
		want, end, see string // of the second, and what see gives afterwards
	}{
		"two approvers":               {approvals, toDecide, "boss", "all", decides("#11", "approved", "700"), decides("#11", "rejected", "700"), wrongStatus, "approved1", open},
		"the amount, then a decision": {approvals, toDecide, "own", "all", again, decides("#11", "approved", "700"), changedNow, "submitted0", open},
		"a program's amount":          {approvals, toDecide, "", "all", amount, decides("#11", "approved", "700"), changedNow, "submitted0", open},
		"a decision, then the amount": {approvals, toDecide, "all", "own", decides("#11", "approved", "700"), amount, wrongStatus, "approved1", open},
		"a decision, then taken back": {approvals, toDecide, "all", "own", decides("#11", "approved", "700"), `UPDATE d_expense SET status = 'draft' WHERE id = #11`, wrongMove, "approved1", open},
		"taken back, then a decision": {approvals, toDecide, "own", "all", `UPDATE d_expense SET status = 'draft' WHERE id = #11`, decides("#11", "approved", "700"), wrongStatus, "draft0", open},
		"added, then finished":        {finishing, toFinish, "all", "boss", addEmpty, finish, notReady, "draft1", empty},
		"finished, then added":        {finishing, toFinish, "all", "boss", finish, addEmpty, wrongStatus, "finished0", empty},
		"emptied, then finished":      {finishing, toFinish, "all", "boss", emptied, finish, notReady, "draft1", empty},
		"finished, then emptied":      {finishing, toFinish, "all", "boss", finish, emptied, wrongStatus, "finished0", empty},
		"moved here, then finished":   {finishing, toFinish, "all", "boss", moved, finish, notReady, "draft1", empty},
		"finished, then moved here":   {finishing, toFinish, "all", "boss", finish, moved, wrongStatus, "finished0", empty},
		"finished, then changed":      {finishing, toFinish, "all", "boss", finish, rename, wrongStatus, "finishedanswered", title},
		"changed, then finished":      {finishing, toFinish, "all", "boss", rename, finish, "", "finishednew", title},
		"finished, then deleted":      {finishing, toFinish, "all", "boss", finish, remove, wrongStatus, "finished2", answers},
		"deleted, then finished":      {finishing, toFinish, "all", "boss", remove, finish, "", "finished1", answers},
		"finished, then a photo":      {finishing, toFinish, "all", "boss", finish, addPhoto, wrongStatus, "finished0", photos},
		"a photo, then finished":      {finishing, toFinish, "all", "boss", addPhoto, finish, "", "finished1", photos},
		"finished, then a tag":        {finishing, toFinish, "all", "boss", finish, addTag, wrongStatus, "finished0", tags},
		"finished, then finished":     {finishing, toFinish, "all", "boss", finish, finish, "", "finished", status},
		"done, then an own field":     {ordering, toOrder, "all", "boss", ordered, undone, wrongStatus, "done0", items},
		"an own field, then done":     {ordering, toOrder, "all", "boss", undone, ordered, notReady, "open1", items},
	} {
		t.Run(name, func(t *testing.T) {
			onBoth(t, func(t *testing.T, env string) {
				s := newStatusDB(t, env, inWorkspaces(c.models), nil)
				s.owner(c.rows)
				one, two := s.session(c.one), s.session(c.two)
				for _, sql := range strings.Split(c.first, "; ") {
					if err := one.run(sql); err != nil {
						t.Fatalf("%s: %v", sql, err)
					}
				}
				two.waits(c.second, one)
				if got := one.end(nil); got != "" {
					t.Errorf("the first: %s", got)
				}
				if got := two.end(<-two.done); got != c.want {
					t.Errorf("the second: %q, want %q", got, c.want)
				}
				if got := oneOf(t, s, c.see); got != c.end {
					t.Errorf("afterwards: %s, want %s", got, c.end)
				}
			})
		})
	}
}

// Both approvers have the lock of the foreign key before either looks at the
// expense, so neither may need one that the other's stands in the way of.
func TestTwoDecideAtOnce(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, inWorkspaces(approvals), nil)
		s.owner(toDecide)
		holder, one, two := s.session(""), s.session("boss"), s.session("all")
		if err := holder.run(`SELECT FROM d_expense WHERE id = #11 FOR NO KEY UPDATE`); err != nil {
			t.Fatal(err)
		}
		one.waits(decides("#11", "approved", "700"), holder)
		two.waits(decides("#11", "approved", "700"), holder, one)
		if got := holder.end(nil); got != "" {
			t.Fatal(got)
		}
		first, second := endBoth(one, two)
		if first != "" || second != wrongStatus {
			t.Errorf("the first: %q, the second: %q", first, second)
		}
		if got := oneOf(t, s, `SELECT status || (SELECT count(*) FROM d_decision) FROM d_expense WHERE id = #11`); got != "approved1" {
			t.Errorf("afterwards: %s", got)
		}
	})
}

// Two people at once make a trigger of the author's change the same linked row.
// The rules hold it by then, each with a lock that the other's change waits for,
// so the trigger must have locked it before them, as the page shows.
func TestStatusPageLocksFirst(t *testing.T) {
	raw, _, triggers := statusPage(t)
	answer := func(id string) string { return `UPDATE app_answer SET result = 'ok' WHERE id = ` + id }
	reply := func(string) string { return `INSERT INTO app_answer (inspection_id, question) VALUES (#10, 'y')` }
	for name, c := range map[string]struct {
		does   func(id string) string
		before string // the trigger that locks is dropped
		want   string // of the two, in order of the text
	}{
		"two changes":                  {answer, "", `["" ""]`},
		"two new rows":                 {reply, "", `["" ""]`},
		"two changes without the lock": {answer, `DROP TRIGGER a_lock_inspection ON app_answer`, `["" "40P01"]`},
		"two new rows without it":      {reply, `DROP TRIGGER a_lock_inspection ON app_answer`, `["" "40P01"]`},
	} {
		t.Run(name, func(t *testing.T) {
			onBoth(t, func(t *testing.T, env string) {
				s := newStatusDB(t, env, raw, nil)
				exec(t, s.pool, triggers[1])
				if c.before != "" {
					exec(t, s.pool, c.before)
				}
				s.owner(`INSERT INTO app_inspection (workspace_id, id, title) VALUES ($ws, #10, 'x');
					INSERT INTO app_answer (workspace_id, id, inspection_id, question) VALUES ($ws, #20, #10, 'x'), ($ws, #21, #10, 'x');
					UPDATE app_inspection SET answered_at = NULL`)
				holder, one, two := s.session(""), s.session("boss"), s.session("all")
				// It lets the rules look, and no one change: so both have looked
				// before either goes on.
				if err := holder.run(`SELECT FROM app_inspection WHERE id = #10 FOR SHARE`); err != nil {
					t.Fatal(err)
				}
				one.waits(c.does("#20"), holder)
				two.waits(c.does("#21"), holder, one)
				if got := holder.end(nil); got != "" {
					t.Fatal(got)
				}
				first, second := endBoth(one, two)
				got := []string{first, second}
				slices.Sort(got)
				if fmt.Sprintf("%q", got) != c.want {
					t.Errorf("%q, want %s", got, c.want)
				}
				if n := count(t, s.pool, `SELECT count(*) FROM app_inspection WHERE answered_at IS NOT NULL`); n != 1 {
					t.Error("the inspection wasn't touched")
				}
			})
		})
	}
}

// endBoth ends two requests that run, in the order in which they come back.
func endBoth(one, two *session) (first, second string) {
	select {
	case err := <-one.done:
		first = one.end(err)
		second = two.end(<-two.done)
	case err := <-two.done:
		first = two.end(err)
		second = one.end(<-one.done)
	}
	return first, second
}

func oneOf(t *testing.T, s statusDB, sql string) string {
	t.Helper()
	return one(t, s.pool, ids(sql))
}

// Finishing asks for the rows below by their link, which has an index.
func TestStatusSpeed(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		raw := inWorkspaces(finishing)
		s := newStatusDB(t, env, raw, nil)
		s.owner(`INSERT INTO d_inspection (workspace_id, id, title) SELECT $ws, scalars_api.new_id(), 'x' FROM generate_series(1, 5)`)
		s.owner(`INSERT INTO d_answer (workspace_id, inspection_id, result) SELECT $ws, i.id, 'ok' FROM d_inspection i, generate_series(1, 50000)`)
		exec(t, s.pool, `ANALYZE d_answer`)
		id := one(t, s.pool, `SELECT id::text FROM d_inspection LIMIT 1`)

		// The lookup as the function has it, for one row.
		body := one(t, s.pool, `SELECT prosrc FROM pg_proc WHERE proname = 'd:inspection rules'`)
		_, rest, _ := strings.Cut(body, "IF EXISTS (")
		query, _, ok := strings.Cut(rest, ") THEN\n")
		if !ok || !strings.Contains(query, `"d_answer"`) {
			t.Fatalf("no lookup in\n%s", body)
		}
		query = strings.NewReplacer(`OLD."workspace_id"`, "'"+s.ws+"'", `OLD."id"`, "'"+id+"'").Replace(query)
		rows, err := s.pool.Query(t.Context(), `EXPLAIN SELECT EXISTS (`+query+`)`)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(plan, "\n"); !strings.Contains(got, "inspection_id") || !strings.Contains(got, "Index") || strings.Contains(got, "Seq Scan") {
			t.Errorf("without the index of the link:\n%s", got)
		}
		s.try("boss", 1, `UPDATE d_inspection SET status = 'finished' WHERE id = '`+id+`'`)
	})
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
	t.Run("approving and finishing", func(t *testing.T) {
		const lost = `'"%s\ $rules1$`
		name := strings.Repeat("n", 63)
		raw := inWorkspaces(fmt.Sprintf(`{"up":{%[1]q:{"type":"enum","values":[%[2]q,%[3]q,%[4]q],"$db":{"default":%[2]q,"set":"later","needs":{%[3]q:{"below.%[1]s":[%[2]q]}}}},"order":"int32"},
			"below":{"$db":{"add":{"%[5]s.%[1]s":[%[2]q]},"change":{"%[5]s.%[1]s":[%[2]q]}},%[1]q:{"type":"enum","values":[%[2]q,%[3]q],"nullable":true},%[5]q:{"type":"link","to":"up"}},
			"v":{"$db":{"add":{"%[5]s.%[1]s":[%[2]q],"%[5]s.created_by":"others"},"then":{"%[5]s.%[1]s":%[1]q}},%[1]q:{"type":"enum","values":[%[4]q],"$db":{"set":"once"}},
				%[5]q:{"type":"link","to":"up","$db":{"set":"once"}},"select":{"type":"int32","$db":{"set":"once","matches":"%[5]s.order"}}}}`, name, on, off, lost, long))
		onBoth(t, func(t *testing.T, env string) {
			s := newStatusDB(t, env, raw, nil)
			col := func(table string, n int) string { // after the workspace, the author and the id
				return one(t, s.pool, fmt.Sprintf(`SELECT quote_ident(attname) FROM pg_attribute WHERE attrelid = '%s'::regclass AND attnum = %d`, table, n+3))
			}
			state := col("d_up", 1)
			s.owner(`INSERT INTO d_up (workspace_id, id, "order", created_by) VALUES ($ws, #10, 1, 'all'), ($ws, #11, 1, 'all')`)
			s.owner(`INSERT INTO d_below (workspace_id, ` + col("d_below", 1) + `, ` + col("d_below", 2) + `) VALUES ($ws, ` + lit(on) + `, #10), ($ws, ` + lit(off) + `, #11)`)
			s.try("boss", 1, `UPDATE d_up SET `+state+` = `+lit(off)+` WHERE id = #10`)
			s.try("boss", notReady, `UPDATE d_up SET `+state+` = `+lit(off)+` WHERE id = #11`)
			says := func(n string) string {
				return `INSERT INTO d_v (` + col("d_v", 1) + `, ` + col("d_v", 2) + `, "select") VALUES (` + lit(lost) + `, #11, ` + n + `)`
			}
			s.try("boss", 1, says("1"), `SELECT FROM d_up WHERE id = #11 AND `+state+` = `+lit(lost))
			s.try("boss", changedNow, says("2"))
			s.try("all", notYourOwn, says("1"))
			noDrift(t, s.pool, raw)
		})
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
				for _, sql := range slices.Concat(sqlplan.LinkedSQL(sc, tb, "scalars_rules", at.User),
					sqlplan.Rules(tb, nil, at.User, sqlplan.LinkedFunction(sc, tb, "scalars_rules")), sqlplan.StatusSQL(sc, tb, "scalars_rules")) {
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

// A parent with every rule on its own status, a child with every one on it, and
// a verdict that moves it.
const statusFamily = `{"p":{"$db":{"change":{"status":["open"],"paid":[false]},"delete":{"status":["open"]}},"title":"string",
		"paid":{"type":"boolean","$db":{"default":false}},
		"status":{"type":"enum","values":["open","closed","lost"],"$db":{"default":"open","set":"later","moves":{"open":["closed"]},"needs":{"closed":{"c.ok":["yes"]}}}},
		"at":{"type":"date_time","nullable":true,"$db":{"set":"never","since":{"status":["closed","lost"]}}},
		"amount":{"type":"int32","$db":{"default":5}},
		"tags":{"type":"link","to":"tag","many":true}},
	"c":{"$db":{"add":{"up.status":["open"]},"change":{"up.status":["open"]},"delete":{"up.status":["open"]}},"title":"string",
		"up":{"type":"link","to":"p"},"ok":{"type":"enum","values":["yes","no"],"nullable":true},"tags":{"type":"link","to":"tag","many":true}},
	"v":{"$db":{"add":{"up.status":["open"],"up.created_by":"others"},"then":{"up.status":"says"}},"up":{"type":"link","to":"p","$db":{"set":"once"}},
		"says":{"type":"enum","values":["lost"],"$db":{"set":"once"}},"amount":{"type":"int32","$db":{"set":"once","matches":"up.amount"}}},
	"tag":{"name":"string"}}`

const statusFamilyRows = `INSERT INTO d_tag (workspace_id, id, name) VALUES ($ws, #30, 't');
	INSERT INTO d_p (workspace_id, id, title, status, created_by) VALUES ($ws, #10, 'x', 'open', 'all'), ($ws, #11, 'x', 'closed', 'all'), ($ws, #12, 'x', 'open', NULL);
	INSERT INTO d_c (workspace_id, id, title, up_id, ok) VALUES ($ws, #20, 'x', #10, 'yes'), ($ws, #21, 'x', #11, 'yes'), ($ws, #22, 'x', #12, NULL)`

// familyOf is the numbers of the tables of statusFamily, which stay whatever
// their names become.
func familyOf(t *testing.T, pool *pgxpool.Pool) (oids [5]string) {
	t.Helper()
	for i, n := range []string{"d_p", "d_c", "d_p_tags", "d_c_tags", "d_v"} {
		oids[i] = one(t, pool, `SELECT '`+n+`'::regclass::oid::text`)
	}
	return oids
}

// keeps tries every rule of the family, by the names that there are now.
func (s statusDB) keeps(oids [5]string, when string) {
	t := s.t
	t.Helper()
	table := func(i int) string { return one(t, s.pool, `SELECT `+oids[i]+`::regclass::text`) }
	// The columns by what they were made for; dropped ones keep their number.
	col := func(i, n int) string {
		return one(t, s.pool, fmt.Sprintf(`SELECT quote_ident(attname) FROM pg_attribute WHERE attrelid = %s AND attnum = %d`, oids[i], n))
	}
	p, c, pt, ct, v := table(0), table(1), table(2), table(3), table(4)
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
	s.try("boss", notReady, `UPDATE `+p+` SET `+col(0, 6)+` = 'closed' WHERE id = #12`)
	says := func(id, amount string) string {
		return `INSERT INTO ` + v + ` (` + col(4, 4) + `, ` + col(4, 5) + `, ` + col(4, 6) + `) VALUES (` + id + `, 'lost', ` + amount + `)`
	}
	s.try("boss", 1, says("#10", "5"), `SELECT FROM `+p+` WHERE id = #10 AND `+col(0, 6)+` = 'lost' AND `+col(0, 7)+` IS NOT NULL`)
	s.try("all", notYourOwn, says("#10", "5"))
	s.try("all", 1, says("#12", "5"))
	s.try("boss", wrongStatus, says("#11", "5"))
	s.try("boss", changedNow, says("#10", "6"))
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

// linkedTo says that the link field of d:m follows a rename of its model, as one
// more of those that do.
func (s aStep) linkedTo(m, field, from, to string) aStep {
	for i := range s {
		s[i] = strings.Replace(s[i], `"rewrites":[`, `"rewrites":[{"at":{"domain":"d","model":"`+m+`","field":"`+field+`","path":["to"]},"from":"`+from+`","to":"`+to+`"},`, 1)
		s[i] = strings.Replace(s[i], `},]`, `}]`, 1)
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
		"the status":          {renames("field", on("p"), "status", "state"), "d", "p", "c"},
		"the time":            {renames("field", on("p"), "at", "since"), "d", "p", "c"},
		"the link":            {renames("field", on("c"), "up", "over"), "d", "p", "c"},
		"many links":          {renames("field", on("c"), "tags", "labels"), "d", "p", "c"},
		"the parent":          {renames("model", `"domain":"d",`, "p", "q").linkedTo("c", "up", "p", "q").linkedTo("v", "up", "p", "q"), "d", "q", "c"},
		"the child":           {renames("model", `"domain":"d",`, "c", "q"), "d", "p", "q"},
		"the result":          {renames("field", on("c"), "ok", "fine"), "d", "p", "c"},
		"the verdict":         {renames("field", on("v"), "says", "verdict"), "d", "p", "c"},
		"its link":            {renames("field", on("v"), "up", "over"), "d", "p", "c"},
		"its amount":          {renames("field", on("v"), "amount", "sum"), "d", "p", "c"},
		"the parent's amount": {renames("field", on("p"), "amount", "sum"), "d", "p", "c"},
		"its model":           {renames("model", `"domain":"d",`, "v", "q"), "d", "p", "c"},
		"the domain":          {renames("domain", ``, "d", "e"), "e", "p", "c"},
		"schemas":             {projectStep("tables", "schema"), "d", "p", "c"},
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
	const rest = `,"$db":{"default":"open","set":"later","moves":{"open":["closed"]},"needs":{"closed":{"c.ok":["yes"]}}}}`
	const ok, adds, number = `{"closed":{"c.ok":["yes"]}}`, `{"up.status":["open"],"up.created_by":"others"}`, `"$db":{"default":5}}`
	for name, second := range map[string][]aStep{
		"names": {
			sets("p", "", "change", both, open), {`{"kind":"remove_field",` + paid, `{"kind":"add_field",` + paid}, fills("d", "p", "one"),
			field("p", "status", "state"), fills("d", "c", "one"),
			model("p", "q").linkedTo("c", "up", "p", "q").linkedTo("v", "up", "p", "q"), fills("d", "q", "two"),
			field("c", "up", "over"), field("c", "ok", "fine"), fills("d", "c", "two"),
			field("v", "up", "over"), field("v", "says", "verdict"), fills("d", "q", "three"), field("q", "amount", "sum"), fills("d", "c", "four"),
			model("c", "p"), field("v", "amount", "sum"), fills("d", "p", "three"),
		},
		// Between these steps the settings don't fit, or aren't there.
		"settings": {
			sets("p", "status", "default", `"open"`, ""), fills("d", "p", "one"), sets("p", "status", "default", "", `"open"`),
			sets("p", "", "change", both, ""), sets("c", "", "add", `{"up.status":["open"]}`, ""), fills("d", "c", "one"),
			sets("p", "status", "needs", ok, ""), sets("v", "", "then", `{"up.status":"says"}`, ""), sets("v", "", "add", adds, ""), sets("v", "amount", "matches", `"up.amount"`, ""),
			field("p", "status", "state"), fills("d", "p", "two"),
			sets("v", "amount", "matches", "", `"up.amount"`), sets("v", "", "add", "", `{"up.state":["open"],"up.created_by":"others"}`), sets("v", "", "then", "", `{"up.state":"says"}`),
			sets("p", "", "change", "", `{"state":["open"],"paid":[false]}`), sets("c", "", "add", "", `{"up.state":["open"]}`),
			sets("p", "state", "needs", "", ok),
		},
		"schemas": {
			fills("d", "p", "one"), projectStep("tables", "schema"), fills("d", "c", "one"),
			changes("p", "status", `{"type":"enum","values":["open","closed","lost"]`+rest, `{"type":"enum","values":["open","closed","lost","found"]`+rest),
			fills("d", "c", "two"),
			// For a moment the two amounts are of two types.
			changes("p", "amount", `{"type":"int32",`+number, `{"type":"int64",`+number), fills("d", "p", "two"),
			changes("v", "amount", `{"type":"int32","$db":{"set":"once","matches":"up.amount"}}`, `{"type":"int64","$db":{"set":"once","matches":"up.amount"}}`), fills("d", "c", "three"),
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
		a := statusDB{t, app, s.admin, s.ws}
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

// drift compares the rules on a status with the models, and leaves the author's
// own triggers alone.
func TestStatusDrift(t *testing.T) {
	const fn = `scalars_rules."d:p rules"()`
	changes := []struct {
		do   string
		want []string
	}{
		{`DROP TRIGGER scalars_1_rules ON d_p`, []string{`missing trigger "d_p" scalars_1_rules`}},
		{`DROP TRIGGER scalars_2_since ON d_p`, []string{`missing trigger "d_p" scalars_2_since`}},
		{`DROP TRIGGER scalars_3_added ON d_v`, []string{`missing trigger "d_v" scalars_3_added`}},
		{`ALTER TABLE d_p DISABLE TRIGGER scalars_1_rules`, []string{`changed trigger "d_p" scalars_1_rules`}},
		{`ALTER TABLE d_p ENABLE REPLICA TRIGGER scalars_1_rules`, []string{`changed trigger "d_p" scalars_1_rules`}},
		{`CREATE OR REPLACE TRIGGER scalars_1_rules BEFORE UPDATE OR DELETE ON d_p FOR EACH ROW EXECUTE FUNCTION ` + fn, []string{`changed trigger "d_p" scalars_1_rules`}},
		{`CREATE OR REPLACE TRIGGER scalars_1_rules BEFORE UPDATE OR DELETE ON d_p FOR EACH ROW WHEN (row_security_active('d_c'::regclass)) EXECUTE FUNCTION ` + fn, []string{`changed trigger "d_p" scalars_1_rules`}},
		{`CREATE OR REPLACE TRIGGER scalars_1_rules BEFORE DELETE ON d_p FOR EACH ROW WHEN (row_security_active('d_p'::regclass)) EXECUTE FUNCTION ` + fn, []string{`changed trigger "d_p" scalars_1_rules`}},
		{`CREATE OR REPLACE TRIGGER scalars_3_added BEFORE INSERT ON d_v FOR EACH ROW WHEN (row_security_active('d_v'::regclass)) EXECUTE FUNCTION scalars_rules."d:v added"()`, []string{`changed trigger "d_v" scalars_3_added`}},
		{`CREATE TRIGGER more BEFORE UPDATE ON d_tag FOR EACH ROW EXECUTE FUNCTION ` + fn, []string{`extra trigger "d_tag" more`}},
		{`ALTER FUNCTION ` + fn + ` SECURITY INVOKER`, []string{`changed function  ` + fn}},
		{`ALTER FUNCTION ` + fn + ` RESET search_path`, []string{`changed function  ` + fn}},
		{rewrite(`scalars_rules."d:p rules"`, "wrong_move", "wrong_status"), []string{`changed function  ` + fn}},
		{`DROP FUNCTION ` + fn + ` CASCADE`, []string{`missing trigger "d_p" scalars_1_rules`, `missing function  ` + fn}},
		{`CREATE FUNCTION scalars_rules.more() RETURNS int LANGUAGE sql AS 'SELECT 1'`, []string{`extra function  scalars_rules.more()`}},
		{`CREATE FUNCTION scalars_rules.more() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'; GRANT USAGE ON SCHEMA scalars_rules TO ` + at.User,
			[]string{`extra right scalars_rules ` + at.User, `extra function  scalars_rules.more()`}},
		{`CREATE TABLE scalars_rules.more ()`, []string{`extra relation  scalars_rules.more`}},
		{`ALTER FUNCTION ` + fn + ` OWNER TO ` + at.User + `; ALTER FUNCTION scalars_api.sub() OWNER TO CURRENT_USER`,
			[]string{`changed function  ` + fn, `changed function  scalars_api.sub()`}},
		{`GRANT EXECUTE ON FUNCTION ` + fn + ` TO PUBLIC`, []string{`extra right ` + fn + ` PUBLIC`}},
		{`CREATE FUNCTION mine() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END'; CREATE TRIGGER scalars_9_mine BEFORE UPDATE ON d_p FOR EACH ROW EXECUTE FUNCTION mine()`, []string{}},
	}
	onBoth(t, func(t *testing.T, env string) {
		t.Run("untouched", func(t *testing.T) {
			t.Parallel()
			raw := inWorkspaces(statusFamily, revision(renames("field", `"domain":"d","model":"p",`, "status", "phase"), sets("c", "", "delete", `{"up.phase":["open"]}`, "")))
			pool, admin := at.New(t, env)
			mustRun(t, pool, ownJob(raw, intp(1)))
			noDrift(t, pool, raw)
			// Another login isn't the owner, and doesn't take itself for one.
			if got := drift(t, admin, raw); slices.ContainsFunc(got, func(d string) bool { return !strings.HasPrefix(d, "changed role ") }) {
				t.Errorf("for another login: %q", got)
			}
			for range 2 {
				mustRun(t, pool, ownJob(raw, nil))
				noDrift(t, pool, raw)
				mustRun(t, pool, rollback(raw, 1))
				noDrift(t, pool, raw)
			}
		})
		t.Run("changed", func(t *testing.T) {
			t.Parallel()
			raw := inWorkspaces(statusFamily)
			for _, c := range changes {
				t.Run("", func(t *testing.T) {
					t.Parallel()
					pool, admin := at.New(t, env)
					mustRun(t, pool, ownJob(raw, nil))
					if strings.Contains(c.do, " OWNER TO ") {
						exec(t, admin, c.do)
					} else {
						exec(t, pool, c.do)
					}
					if got := drift(t, pool, raw); !slices.Equal(got, c.want) {
						t.Errorf("%s:\nwant %q\ngot  %q", c.do, c.want, got)
					}
				})
			}
		})
		// It takes no lock that holds others up, so it doesn't touch the tables.
		t.Run("in use", func(t *testing.T) {
			t.Parallel()
			raw := inWorkspaces(statusFamily)
			pool, _ := at.New(t, env)
			mustRun(t, pool, ownJob(raw, nil))
			tx, err := pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.Background()) }()
			if _, err := tx.Exec(t.Context(), `LOCK TABLE d_p, d_c, d_v, d_p_tags IN ROW EXCLUSIVE MODE`); err != nil {
				t.Fatal(err)
			}
			exec(t, pool, `ALTER DATABASE "`+pool.Config().ConnConfig.Database+`" SET lock_timeout = '2s'`)
			pool.Reset()
			noDrift(t, pool, raw)
		})
		t.Run("without access rules", func(t *testing.T) {
			t.Parallel()
			raw := upDown(`{"m":{"on":"boolean","at":{"type":"date_time","nullable":true,"$db":{"since":{"on":[true]}}}}}`, steps(), steps())
			pool := testdb.New(t, env)
			mustRun(t, pool, apply(raw, intp(1)))
			noDrift(t, pool, raw)
			exec(t, pool, `DROP TRIGGER scalars_2_since ON d_m; ALTER FUNCTION scalars_rules."d:m since"() SECURITY DEFINER`)
			want := []string{`missing trigger "d_m" scalars_2_since`, `changed function  scalars_rules."d:m since"()`}
			if got := drift(t, pool, raw); !slices.Equal(got, want) {
				t.Errorf("want %q\ngot  %q", want, got)
			}
		})
		t.Run("a schema that no model asks for", func(t *testing.T) {
			t.Parallel()
			raw := inWorkspaces(`{"tag":{"name":"string"}}`)
			pool, _ := at.New(t, env)
			mustRun(t, pool, ownJob(raw, nil))
			exec(t, pool, `CREATE SCHEMA scalars_rules; CREATE FUNCTION scalars_rules.f() RETURNS int LANGUAGE sql AS 'SELECT 1'`)
			if got, want := drift(t, pool, raw), []string{`extra function  scalars_rules.f()`}; !slices.Equal(got, want) {
				t.Errorf("want %q\ngot  %q", want, got)
			}
		})
	})
}

// The samples of the design as they are there, and their models linked to
// themselves and to two parents.
const (
	designExpense = `"expense":{
		"$db":{"change":{"status":["draft"]},"delete":{"status":["draft","rejected"]}},
		"title":"string","amount_cents":"int32",%s
		"status":{"type":"enum","values":["draft","submitted","approved","rejected"],
			"$db":{"default":"draft","set":"later","moves":{"draft":["submitted"],"submitted":["draft"],"rejected":["draft"]}}},
		"closed_at":{"type":"date_time","nullable":true,"$db":{"set":"never","since":{"status":["approved","rejected"]}}}
	}`
	designDecision = `"decision":{
		"$db":{"add":{"expense.status":["submitted"],"expense.created_by":"others"%s},"then":{"expense.status":"decision"},"delete":"never"},%s
		"expense":{"type":"link","to":"expense","$db":{"set":"once","on_delete":"cascade"}},
		"decision":{"type":"enum","values":["approved","rejected"],"$db":{"set":"once"}},
		"amount_cents":{"type":"int32","$db":{"set":"once","matches":"expense.amount_cents"}}
	}`
	designInspection = `"template":{"title":"string","archived":{"type":"boolean","$db":{"default":false}}},"photo":{"name":"string"},
	"inspection":{
		"$db":{"add":{"template.archived":[false]%s},"change":{"status":["draft"]},"delete":{"status":["draft"]}},%s
		"template":{"type":"link","to":"template","nullable":true,"$db":{"set":"once"}},"title":"string","photos":{"type":"link","to":"photo","many":true},
		"status":{"type":"enum","values":["draft","finished"],"$db":{"default":"draft","set":"later","moves":{"draft":["finished"]},
			"needs":{"finished":{"answer.result":["ok","problem","not_applicable"]}}}}
	}`
	designAnswer = `"answer":{
		"$db":{"add":{"inspection.status":["draft"]%[1]s},"change":{"inspection.status":["draft"]%[1]s},"delete":{"inspection.status":["draft"]%[1]s}},%[2]s
		"inspection":{"type":"link","to":"inspection","$db":{"set":"once","on_delete":"cascade"}},
		"result":{"type":"enum","values":["ok","problem","not_applicable"],"nullable":true},
		"photos":{"type":"link","to":"photo","many":true}
	}`
)

var (
	designExpenses    = `{` + fmt.Sprintf(designExpense, "") + `,` + fmt.Sprintf(designDecision, "", "") + `}`
	designInspections = `{` + fmt.Sprintf(designInspection, "", "") + `,` + fmt.Sprintf(designAnswer, "", "") + `}`
)

// statusRoles are roles that may do some of it: "below" may add to rows that it
// can't read or change, and "adder" can't see what it adds.
const statusRoles = `"all":{"*":"full"},"reader":{"*":"read"},"adder":{"*":{"add":"all"}},
	"own":{"*":{"read":"all","add":"all","change":"own","delete":"own"}},"asker":{"*":{"read":"own","add":"all","change":"own"}}`

// fewRoles are enough to notice a break, in less time.
const fewRoles = `"all":{"*":"full"},"reader":{"*":"read"}`

func attackStatus(t *testing.T, pool *pgxpool.Pool, raw []byte, some, below string) *scalarsdb.Result {
	t.Helper()
	roles := `{` + some
	if below != "" {
		roles += `,"below":{"d:` + below + `":"full"}`
	}
	res, err := run(t, pool, scalarsdb.Job{Action: scalarsdb.Attack, Bundle: raw, Roles: rolesOf(roles + `}`)})
	if err != nil {
		t.Fatalf("attack: %v", err)
	}
	return res
}

// The attack finds nothing in what a last_change does, and tries every field.
func TestAttackKnowsLastChange(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		raw := inWorkspaces(wikiPages)
		mustRun(t, pool, ownJob(raw, nil))
		res := attackStatus(t, pool, raw, fewRoles, "")
		if len(res.Findings) > 0 {
			t.Errorf("found\n%s", show(res.Findings))
		}
		for _, w := range res.Warnings {
			if strings.Contains(w, "follows a change") {
				t.Error(w)
			}
		}
	})
}

func TestAttackKnowsStatus(t *testing.T) {
	const self = `"up":{"type":"link","to":"%s","nullable":true},`
	itself := func(m string) string { return fmt.Sprintf(self, m) }
	for _, c := range []struct {
		name, models, below string
		notes               []string // what attack must say that it leaves out
	}{
		{"expenses", designExpenses, "decision", nil},
		{"inspections", designInspections, "answer", nil},
		{"expenses with tags", statusExpenses, "decision", nil},
		{"inspections with notes", statusInspections, "note", nil},
		{"an answer that needs two things", finishing, "answer", nil},
		{"items to order", ordering, "review", nil},
		{"a family", statusFamily, "v", nil},
		{"each links to itself", `{` + fmt.Sprintf(designExpense, itself("expense")) + `,` + fmt.Sprintf(designDecision, "", itself("decision")) + `,` +
			fmt.Sprintf(designInspection, "", itself("inspection")) + `,` + fmt.Sprintf(designAnswer, "", itself("answer")) + `}`, "answer", nil},
		{"each is ruled by itself", `{` + fmt.Sprintf(designExpense, "") + `,` + fmt.Sprintf(designDecision, `,"up.decision":["approved"]`, `"up":{"type":"link","to":"decision","nullable":true,"$db":{"set":"once"}},`) + `,` +
			fmt.Sprintf(designInspection, `,"up.status":["finished"]`, itself("inspection")) + `,` + fmt.Sprintf(designAnswer, `,"up.seen":[true]`, itself("answer")+`"seen":"boolean",`) + `}`, "answer", nil},
		{"each has two parents", `{"period":{"$db":{"access":"shared"},"open":"boolean"},` +
			fmt.Sprintf(designExpense, "") + `,` + fmt.Sprintf(designDecision, `,"period.open":[true],"second.status":["draft"]`, `"period":{"type":"link","to":"period"},"second":{"type":"link","to":"expense"},`) + `,` +
			fmt.Sprintf(designInspection, `,"period.open":[true]`, `"period":{"type":"link","to":"period","nullable":true},`) + `,` +
			fmt.Sprintf(designAnswer, `,"period.open":[true],"other.status":["approved","rejected"]`, `"period":{"type":"link","to":"period"},"other":{"type":"link","to":"expense"},`) + `}`, "answer", nil},
		{"a required link to itself", `{"m":{"$db":{"add":{"up.status":["open"]},"change":{"up.status":["open"]},"delete":{"status":["open"],"up.status":["open"]}},"ok":{"type":"boolean","nullable":true},
			"status":{"type":"enum","values":["open","done"],"$db":{"default":"open","set":"later","needs":{"done":{"m.ok":[true]}}}},"up":{"type":"link","to":"m"}},
			"n":{"$db":{"add":{"up.status":["open"],"up.created_by":"others"},"then":{"up.status":"says"}},"says":{"type":"enum","values":["open","done"],"$db":{"set":"once"}},
			"status":{"type":"enum","values":["open","done"],"$db":{"default":"open","set":"later"}},"at":{"type":"date_time","nullable":true,"$db":{"set":"never","since":{"status":["done"]}}},
			"up":{"type":"link","to":"n","$db":{"set":"once"}}}}`, "n", nil},
		{"what is unique", `{"p":{"$db":{"change":{"open":[true]},"unique":["code",["name","open"]]},"code":"string","name":"string","open":"boolean"},
			"c":{"$db":{"add":{"a.open":[true],"b.open":[false]},"change":{"a.open":[true],"b.open":[false]},"delete":{"a.open":[true]},"unique":["code","a","b"]},"code":"int32",
				"a":{"type":"link","to":"p"},"b":{"type":"link","to":"p"}}}`, "c", nil},
		// Every column of what is unique is given by the try.
		{"what is unique together", `{"e":{"$db":{"unique":[["code","status"]]},"code":"string",
				"status":{"type":"enum","values":["draft","submitted","approved","rejected"],"$db":{"default":"draft"}}},
			"v":{"$db":{"add":{"e.status":["submitted"]},"then":{"e.status":"says"}},"e":{"type":"link","to":"e","$db":{"set":"once"}},
				"says":{"type":"enum","values":["approved","rejected"],"$db":{"set":"once"}},"code":{"type":"string","$db":{"set":"once","matches":"e.code"}}},
			"h":{"status":{"type":"enum","values":["open","done"],"$db":{"default":"open","set":"later","needs":{"done":{"i.r":["yes"],"i.seen":[true]}}}}},
			"i":{"$db":{"add":{"h.status":["open"]},"change":{"h.status":["open"]},"delete":{"h.status":["open"]},"unique":[["h","r"]]},"h":{"type":"link","to":"h"},"r":{"type":"enum","values":["yes","no"],"nullable":true},"seen":"boolean"},
			"p":{"$db":{"unique":["on"]},"on":"boolean"},
			"c":{"$db":{"add":{"p.on":[true]},"change":{"p.on":[true]},"delete":{"p.on":[true]}},"p":{"type":"link","to":"p","$db":{"set":"once"}},"title":"string"},
			"d":{"$db":{"add":{"p.on":[false]},"change":{"p.on":[false]}},"p":{"type":"link","to":"p","$db":{"set":"once"}},"title":"string"},
			"b":{"$db":{"add":{"x.on":[true],"y.on":[true]},"change":{"x.on":[true],"y.on":[true]}},"title":"string",
				"x":{"type":"link","to":"p","$db":{"set":"once"}},"y":{"type":"link","to":"p","$db":{"set":"once"}}}}`, "v", nil},
		{"what can't be", `{"p":{"$db":{"unique":["on"]},"on":"boolean","kind":{"type":"enum","values":["a","b"]}},
			"c":{"$db":{"add":{"p.on":[true]},"change":{"p.on":[true]}},"p":{"type":"link","to":"p"},"title":"string"},
			"b":{"$db":{"add":{"x.on":[true],"y.on":[true],"x.kind":["b"],"y.kind":["a"]},"change":{"x.on":[true],"y.on":[true],"x.kind":["b"],"y.kind":["a"]}},
				"title":"string","qs":{"type":"link","to":"q","many":true},
				"x":{"type":"link","to":"p","$db":{"set":"once"}},"y":{"type":"link","to":"p","$db":{"set":"once"}}},
			"o":{"$db":{"change":{"open":[true]}},"open":"boolean","only":{"type":"enum","values":["one"]}},
			"m":{"$db":{"unique":["current"],"add":{"prev.current":[true]}},"current":"boolean","prev":{"type":"link","to":"m","nullable":true},"title":"string"},
			"q":{"open":"boolean"},
			"w":{"$db":{"add":{"q.open":[true]},"change":{"q.open":[false]}},"q":{"type":"link","to":"q"}}}`, "c", []string{
			`d:b.qs: not tried: adding, with rows of the same ids in another workspace that it doesn't allow: attack found no rows for it: two of d:p would have the same on`,
			`d:b: not tried: adding a row that is there: attack found no rows for it: two of d:p would have the same on`,
			`d:b: not tried: adding: attack found no rows for it: two of d:p would have the same on`,
			`d:b: not tried: changing or deleting: attack found no rows for it: two of d:p would have the same on`,
			`d:b: not tried: changing title, with rows of the same ids in another workspace that it doesn't allow: attack found no rows for it: two of d:p would have the same on`,
			`d:b: not tried: changing title: attack found no rows for it: two of d:p would have the same on`,
			`d:c: not tried: linking p to another row: attack found no rows for it: two of d:p would have the same on`,
			`d:m: not tried: adding: attack found no rows for it: two of d:m would have the same current`,
			`d:m: not tried: linking prev to a row whose current doesn't allow it: attack found no rows for it: two of d:m would have the same current`,
			`d:m: not tried: linking prev to another row: attack found no rows for it: two of d:m would have the same current`,
			`d:o: not tried: what change says of open: nothing else can be changed`,
			`d:o: not tried: whether change binds only: there is no other value for it`,
			`d:w: not tried: what change says of q.open: nothing else can be changed`,
			`d:w: not tried: whether change binds q: add and change allow no row of d:q in common`,
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			raw := inWorkspaces(c.models)
			onBoth(t, func(t *testing.T, env string) {
				pool, _ := at.New(t, env)
				mustRun(t, pool, ownJob(raw, nil))
				before := contents(t, pool)
				res := attackStatus(t, pool, raw, statusRoles, c.below)
				if len(res.Findings) > 0 {
					t.Error(show(res.Findings))
				}
				if !slices.Equal(res.Warnings, c.notes) {
					t.Errorf("says %q, not %q", res.Warnings, c.notes)
				}
				if after := contents(t, pool); after != before {
					t.Errorf("the attack left something:\n%s\n%s", before, after)
				}
				t.Logf("%d tries", res.Tried)
			})
		})
	}
}

// A move with needs works only at READ COMMITTED, whatever the database's default.
func TestAttackAtItsOwnLevel(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		raw := inWorkspaces(designInspections)
		mustRun(t, pool, ownJob(raw, nil))
		exec(t, pool, `ALTER DATABASE "`+pool.Config().ConnConfig.Database+`" SET default_transaction_isolation = 'serializable'`)
		pool.Reset()
		if res := attackStatus(t, pool, raw, fewRoles, "answer"); len(res.Findings) > 0 {
			t.Error(show(res.Findings))
		}
	})
}

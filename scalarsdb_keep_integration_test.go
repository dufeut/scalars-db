//go:build integration

package scalarsdb_test

import (
	"fmt"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/dufeut/scalars-db/internal/bundletest"
)

// keepBundle is expenses with files; version 2 keeps a file that one has.
func keepBundle(access bool) []byte {
	const start = `{"file":{"name":"string"},"expense":{"title":"string","receipts":{"type":"link","to":"file","many":true},"next":{"type":"link","to":"expense","many":true}}}`
	set := func(side string) string {
		const s = `{"kind":"set_db","target":{"level":"field","domain":"d","model":"expense","field":"%s"},"key":"on_delete","%s":"restrict"}`
		return "[" + fmt.Sprintf(s, "receipts", side) + "," + fmt.Sprintf(s, "next", side) + "]"
	}
	up, down := `{"kind":"add_domain","name":"d","contents":`+start+`}`, `{"kind":"remove_domain","name":"d","contents":`+start+`}`
	if access {
		up, down = fmt.Sprintf(ownProject, "to")+","+up, down+","+fmt.Sprintf(ownProject, "from")
	}
	return bundletest.Make("keep", [2]string{"[" + up + "]", "[" + down + "]"}, [2]string{set("to"), set("from")})
}

const linkedStill = "23503" // of RESTRICT it would be 23001 on 18, which PostgREST answers with 400

func TestKeepLinked(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		raw := keepBundle(true)
		s := newStatusDB(t, env, raw, intp(1))
		s.owner(`INSERT INTO d_file (workspace_id, id, name) VALUES ($ws, #10, 'a'), ($ws, #11, 'free')`)
		s.owner(`INSERT INTO d_expense (workspace_id, id, title) VALUES ($ws, #20, 'x'), ($ws, #21, 'y')`)
		s.owner(`INSERT INTO d_expense_receipts (workspace_id, expense_id, file_id) VALUES ($ws, #20, #10)`)
		s.owner(`INSERT INTO d_expense_next (workspace_id, expense_id, next_id) VALUES ($ws, #20, #20), ($ws, #20, #21)`)
		look := func(attached any) {
			t.Helper()
			noDrift(t, s.pool, raw)
			for _, who := range []string{"boss", "all"} {
				s.try(who, attached, `DELETE FROM d_file WHERE id = #10`)
				s.try(who, attached, `DELETE FROM d_file`)
				s.try(who, attached, `DELETE FROM d_expense WHERE id = #21`)
				s.try(who, 1, `DELETE FROM d_file WHERE id = #11`)
				s.try(who, 1, `DELETE FROM d_expense WHERE id = #20`) // it links to itself
				s.try(who, 2, `DELETE FROM d_expense`)
				s.try(who, 1, `DELETE FROM d_expense WHERE id = #20`, `DELETE FROM d_file WHERE id = #10`)
				s.try(who, 1, `DELETE FROM d_expense_receipts`, `DELETE FROM d_file WHERE id = #10`)
			}
			if n := count(t, s.pool, `SELECT count(*) FROM d_expense_receipts r JOIN d_file f ON f.id = r.file_id JOIN d_expense e ON e.id = r.expense_id`); n != 1 {
				t.Errorf("%d links", n)
			}
		}
		for _, who := range []string{"boss", "all"} { // cascade: the link goes, the record stays
			s.try(who, 2, `DELETE FROM d_file`)
			s.try(who, 1, `DELETE FROM d_expense WHERE id = #21`)
		}
		noDrift(t, s.pool, raw)
		mustRun(t, s.pool, ownJob(raw, nil))
		look(linkedStill)

		// Two with a file each, and the whole workspace goes with it all.
		other, err := at.By("boss", "").One(s.pool, `SELECT workspace_id FROM scalars_access.create_org('B')`)
		if err != nil {
			t.Fatal(err)
		}
		exec(t, s.pool, `DELETE FROM scalars_access.workspaces WHERE id = $1`, s.ws)
		if n := count(t, s.pool, `SELECT (SELECT count(*) FROM d_file) + (SELECT count(*) FROM d_expense) + (SELECT count(*) FROM d_expense_receipts)`); n != 0 {
			t.Errorf("%d rows stay behind", n)
		}

		back := ownJob(raw, intp(1))
		back.Action = scalarsdb.Rollback
		mustRun(t, s.pool, back)
		noDrift(t, s.pool, raw)
		s.ws = other
		s.owner(`INSERT INTO d_file (workspace_id, id, name) VALUES ($ws, #10, 'a')`)
		s.owner(`INSERT INTO d_expense (workspace_id, id, title) VALUES ($ws, #20, 'x')`)
		s.owner(`INSERT INTO d_expense_receipts (workspace_id, expense_id, file_id) VALUES ($ws, #20, #10)`)
		s.try("boss", 1, `DELETE FROM d_file`)
	})
}

// Deleting a row that both ends hang on by cascade is refused when the kept one
// is deleted first, which the order of the models decides: Postgres looks for
// links before those of the record are gone. A link to one row hasn't that step
// between. Nothing is lost, and docs/access.md says so.
func TestKeepUnderOneParent(t *testing.T) {
	const parent = `"up":{"type":"link","to":"folder","$db":{"on_delete":"cascade"}}`
	const file = `"file":{` + parent + `}`
	for name, link := range map[string]string{"many": `"r":{"type":"link","to":"file","many":true,"$db":{"on_delete":"restrict"}}`, "one": `"r":{"type":"link","to":"file"}`} {
		expense := `"expense":{` + parent + `,` + link + `}`
		for order, c := range map[string]struct{ models, want string }{
			"the record first": {expense + `,` + file, ""},
			"the file first":   {file + `,` + expense, linkedStill},
		} {
			if name == "one" {
				c.want = ""
			}
			t.Run(name+", "+order, func(t *testing.T) {
				onBoth(t, func(t *testing.T, env string) {
					contents := `{"folder":{"name":"string"},` + c.models + `}`
					raw := bundletest.Make("one", [2]string{`[{"kind":"add_domain","name":"d","contents":` + contents + `}]`, `[{"kind":"remove_domain","name":"d","contents":` + contents + `}]`})
					pool, _ := at.New(t, env)
					mustRun(t, pool, apply(raw, nil))
					exec(t, pool, ids(`INSERT INTO d_folder (id, name) VALUES (#10, 'a')`))
					exec(t, pool, ids(`INSERT INTO d_file (id, up_id) VALUES (#11, #10)`))
					if name == "many" {
						exec(t, pool, ids(`INSERT INTO d_expense (id, up_id) VALUES (#12, #10)`))
						exec(t, pool, ids(`INSERT INTO d_expense_r (expense_id, file_id) VALUES (#12, #11)`))
					} else {
						exec(t, pool, ids(`INSERT INTO d_expense (id, up_id, r_id) VALUES (#12, #10, #11)`))
					}
					if _, err := pool.Exec(t.Context(), `DELETE FROM d_folder`); at.Code(err) != c.want {
						t.Errorf("%v, want %q", err, c.want)
					}
					exec(t, pool, `DELETE FROM d_expense`)
					exec(t, pool, `DELETE FROM d_folder`)
				})
			})
		}
	}
}

func TestKeepLinkedWithoutAccess(t *testing.T) {
	onBoth(t, func(t *testing.T, env string) {
		raw := keepBundle(false)
		pool, _ := at.New(t, env)
		mustRun(t, pool, apply(raw, nil))
		noDrift(t, pool, raw)
		exec(t, pool, ids(`INSERT INTO d_file (id, name) VALUES (#10, 'a')`))
		exec(t, pool, ids(`INSERT INTO d_expense (id, title) VALUES (#20, 'x')`))
		exec(t, pool, ids(`INSERT INTO d_expense_receipts (expense_id, file_id) VALUES (#20, #10)`))
		if _, err := pool.Exec(t.Context(), `DELETE FROM d_file`); err == nil || !strings.Contains(err.Error(), linkedStill) {
			t.Errorf("deleting what is linked: %v", err)
		}
		exec(t, pool, `DELETE FROM d_expense`)
		exec(t, pool, `DELETE FROM d_file`)
	})
}

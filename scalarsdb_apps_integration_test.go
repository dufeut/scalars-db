//go:build integration

package scalarsdb_test

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/jackc/pgx/v5"
)

// Why a rule of an app can't be written, or comes out differently. Every one is
// in the design of the access rules, "How we know that it is enough", or in that
// of the rules on a status, "Held against the 13 apps".
const (
	byLink      = "depends on the linked row"
	ownerFree   = "the owner isn't bound by own"
	twoRequests = "an edit and a status that allows it take two requests"
	atLeastOne  = "needs at least one row below"
	twoFields   = "compares two fields of a row"
)

// appCase is one rule of an app as its permission files in backend-template
// and its triggers have it: how many rows somebody reaches with a statement, 0
// for refused or none. There a request over many rows skips those that are
// locked, and here it is refused, so these are cases of one row. Where a rule
// can't be written, but is why and now is what happens instead.
type appCase struct {
	from, who, sql string
	want           int64
	but            string
	now            int64
}

func testApp(t *testing.T, name, rows string, cases []appCase) {
	raw, roles := bundletest.App(name)
	onBoth(t, func(t *testing.T, env string) {
		pool, _ := at.New(t, env)
		mustRun(t, pool, ownJob(raw, nil))
		res, err := run(t, pool, scalarsdb.Job{Action: scalarsdb.Attack, Bundle: raw, Roles: roles})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Findings) > 0 {
			t.Errorf("attack: %s", show(res.Findings))
		}
		if len(res.Warnings) > 0 {
			t.Errorf("attack: %q", res.Warnings)
		}
		if _, err := scalarsdb.ApplyRoles(t.Context(), roles, false, pool); err != nil {
			t.Fatal(err)
		}
		ws, err := at.By("owner", "").One(pool, `SELECT workspace_id FROM scalars_access.create_org('A')`)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range [][2]string{{"admin", "admin"}, {"member", "member"}, {"mate", "member"}, {"viewer", "viewer"}} {
			exec(t, pool, `INSERT INTO scalars_access.org_members SELECT id, $1, 'member' FROM scalars_access.orgs`, p[0])
			exec(t, pool, `INSERT INTO scalars_access.members (workspace_id, user_id, roles) VALUES ($1, $2, ARRAY[$3])`, ws, p[0], p[1])
		}
		for _, sql := range strings.Split(strings.TrimSpace(rows), ";\n") {
			exec(t, pool, strings.ReplaceAll(sql, "$ws", "'"+ws+"'"))
		}
		for _, c := range cases {
			want := c.want
			if c.but != "" {
				if want = c.now; c.now == c.want {
					t.Errorf("%s: %s: %s: can be written, so not %q", c.from, c.who, c.sql, c.but)
				}
			}
			var n int64
			err := at.By(c.who, ws).Do(t.Context(), pool, func(tx pgx.Tx) error {
				tag, err := tx.Exec(t.Context(), c.sql)
				if err != nil {
					return err
				}
				n = tag.RowsAffected()
				return errUndo
			})
			code := at.Code(err)
			switch {
			case errors.Is(err, errUndo), code == "42501", code == "PT403 not_allowed":
			case want == 0 && (code == "23505" || code == notYourOwn || strings.HasPrefix(code, "PT409 ")):
			default:
				t.Errorf("%s: %s: %s: %v", c.from, c.who, c.sql, err)
				continue
			}
			if n != want {
				t.Errorf("%s: %s: %s: %d rows, want %d (%v)", c.from, c.who, c.sql, n, want, err)
			}
		}
	})
}

// An id of a row by a number, for the rows of the tests.
func rowID(n string) string { return "01980000-0000-7000-8000-0000000000" + n }

func ids(s string) string {
	for _, n := range []string{"10", "11", "12", "13", "20", "21", "22", "23", "30", "31", "40", "41"} {
		s = strings.ReplaceAll(s, "#"+n, "'"+rowID(n)+"'")
	}
	return s
}

func withIDs(cases []appCase) []appCase {
	for i := range cases {
		cases[i].sql = ids(cases[i].sql)
	}
	return cases
}

func TestAppTickets(t *testing.T) {
	const f, r = "tickets.yaml", "replies.yaml"
	testApp(t, "tickets", ids(`
INSERT INTO tickets_ticket (workspace_id, id, title, priority, created_by) VALUES ($ws, #10, 'x', 'low', 'member'), ($ws, #11, 'x', 'low', 'mate'), ($ws, #12, 'x', 'low', 'admin'), ($ws, #13, 'x', 'low', 'viewer');
UPDATE tickets_ticket SET status = 'solved', solved_at = '2026-01-01' WHERE id = #11;
INSERT INTO tickets_reply (workspace_id, id, ticket_id, body, internal, created_by) VALUES ($ws, #20, #13, 'x', false, 'member'), ($ws, #21, #13, 'x', true, 'admin'), ($ws, #22, #10, 'x', false, 'mate')`), withIDs([]appCase{
		{f, "viewer", `SELECT FROM tickets_ticket`, 1, "", 0},
		{f, "member", `SELECT FROM tickets_ticket`, 4, "", 0},
		{f, "viewer", `INSERT INTO tickets_ticket (title, priority) VALUES ('y', 'low') RETURNING id`, 1, "", 0},
		{f, "viewer", `UPDATE tickets_ticket SET title = 'y'`, 0, "", 0},
		{f, "viewer", `DELETE FROM tickets_ticket`, 0, "", 0},
		{f, "member", `UPDATE tickets_ticket SET title = 'y', status = 'waiting', assignee = 'mate'`, 4, "", 0},
		{f, "member", `DELETE FROM tickets_ticket`, 1, "", 0},
		{f, "admin", `DELETE FROM tickets_ticket`, 4, "", 0},
		{f, "owner", `DELETE FROM tickets_ticket`, 4, "", 0},
		{f, "member", `INSERT INTO tickets_ticket (title, priority, status) VALUES ('y', 'low', 'solved')`, 0, "", 0},
		{f, "member", `INSERT INTO tickets_ticket (title, priority, assignee) VALUES ('y', 'low', 'mate')`, 0, "", 0},
		{f, "member", `INSERT INTO tickets_ticket (title, priority, created_by) VALUES ('y', 'low', 'mate')`, 0, "", 0},
		{f, "owner", `UPDATE tickets_ticket SET solved_at = now()`, 0, "", 0},
		{f, "member", `WITH n AS (UPDATE tickets_ticket SET status = 'solved' WHERE id <> #11 RETURNING solved_at) SELECT FROM n WHERE solved_at = now()`, 3, "", 0},
		{f, "member", `WITH n AS (UPDATE tickets_ticket SET status = 'solved', title = 'y' WHERE id = #11 RETURNING solved_at) SELECT FROM n WHERE solved_at = '2026-01-01'`, 1, "", 0},
		{f, "member", `WITH n AS (UPDATE tickets_ticket SET status = 'open' RETURNING solved_at) SELECT FROM n WHERE solved_at IS NULL`, 4, "", 0},
		{f, "member", `WITH n AS (INSERT INTO tickets_ticket (title, priority) VALUES ('y', 'low') RETURNING status) SELECT FROM n WHERE status = 'open'`, 1, "", 0},
		{f, "viewer", `INSERT INTO tickets_ticket (title) VALUES ('y')`, 1, "", 0},
		{f, "member", `INSERT INTO tickets_ticket (title, created_at) VALUES ('y', now())`, 0, "", 0},
		{f, "owner", `UPDATE tickets_ticket SET created_at = now()`, 0, "", 0},
		{r, "member", `WITH n AS (INSERT INTO tickets_reply (ticket_id, body) VALUES (#13, 'y') RETURNING internal) SELECT FROM n WHERE NOT internal`, 1, "", 0},

		{r, "member", `SELECT FROM tickets_reply`, 3, "", 0},
		{r, "viewer", `SELECT FROM tickets_reply`, 1, byLink, 0},
		{r, "member", `INSERT INTO tickets_reply (ticket_id, body, internal) VALUES (#13, 'y', true)`, 1, "", 0},
		{r, "viewer", `INSERT INTO tickets_reply (ticket_id, body, internal) VALUES (#13, 'y', false)`, 1, byLink, 0},
		{r, "viewer", `INSERT INTO tickets_reply (ticket_id, body, internal) VALUES (#10, 'y', false)`, 0, "", 0},
		{r, "viewer", `INSERT INTO tickets_reply (ticket_id, body, internal) VALUES (#13, 'y', true)`, 0, "", 0},
		{r, "member", `UPDATE tickets_reply SET body = 'y'`, 1, "", 0},
		{r, "admin", `UPDATE tickets_reply SET body = 'y'`, 1, "", 0},
		{r, "owner", `UPDATE tickets_reply SET body = 'y'`, 0, ownerFree, 3},
		{r, "owner", `DELETE FROM tickets_reply`, 3, "", 0},
		{r, "owner", `UPDATE tickets_reply SET internal = false`, 0, "", 0},
		{r, "owner", `UPDATE tickets_reply SET ticket_id = #10`, 0, "", 0},
		{r, "member", `DELETE FROM tickets_reply`, 1, "", 0},
		{r, "admin", `DELETE FROM tickets_reply`, 3, "", 0},
	}))
}

func TestAppExpenses(t *testing.T) {
	const f, d, p = "expenses.yaml", "decisions.yaml", "payments.yaml"
	const add = `INSERT INTO expenses_expense (title, spent_on, category, amount_cents, currency) VALUES ('y', '2026-01-01', 'food', 5, 'USD')`
	decide := func(id, decision, amount string) string {
		return `INSERT INTO expenses_decision (expense_id, decision, amount_cents) VALUES (` + id + `, '` + decision + `', ` + amount + `)`
	}
	pay := func(id string) string {
		return `INSERT INTO expenses_payment (expense_id, paid_on) VALUES (` + id + `, '2026-01-02')`
	}
	// The member's: a draft, one that is paid, one submitted, one approved and one
	// rejected. The admin's: a draft and one submitted.
	testApp(t, "expenses", ids(`
INSERT INTO expenses_expense (workspace_id, id, title, spent_on, category, amount_cents, currency, status, created_by) VALUES ($ws, #10, 'x', '2026-01-01', 'food', 5, 'USD', 'draft', 'member'), ($ws, #11, 'x', '2026-01-01', 'food', 5, 'USD', 'approved', 'member'), ($ws, #12, 'x', '2026-01-01', 'food', 5, 'USD', 'draft', 'admin'), ($ws, #13, 'x', '2026-01-01', 'food', 5, 'USD', 'submitted', 'member'), ($ws, #21, 'x', '2026-01-01', 'food', 5, 'USD', 'submitted', 'admin'), ($ws, #22, 'x', '2026-01-01', 'food', 5, 'USD', 'approved', 'member'), ($ws, #23, 'x', '2026-01-01', 'food', 5, 'USD', 'rejected', 'member');
INSERT INTO expenses_decision (workspace_id, id, expense_id, decision, amount_cents, created_by) VALUES ($ws, #20, #11, 'approved', 5, 'admin');
INSERT INTO expenses_payment (workspace_id, id, expense_id, paid_on, created_by) VALUES ($ws, #30, #11, '2026-01-02', 'owner')`), withIDs([]appCase{
		{f, "viewer", `SELECT FROM expenses_expense`, 7, "", 0},
		{f, "viewer", add, 0, "", 0},
		{f, "member", add, 1, "", 0},
		{f, "member", `INSERT INTO expenses_expense (title, spent_on, category, amount_cents, currency, status) VALUES ('y', '2026-01-01', 'food', 5, 'USD', 'approved')`, 0, "", 0},
		{f, "member", `WITH n AS (INSERT INTO expenses_expense (title, spent_on, amount_cents) VALUES ('y', '2026-01-01', 5) RETURNING *) SELECT FROM n WHERE (status, currency, category) = ('draft', 'USD', 'other')`, 1, "", 0},
		{f, "member", `INSERT INTO expenses_expense (title, spent_on, amount_cents, created_at) VALUES ('y', '2026-01-01', 5, now())`, 0, "", 0},
		{f, "owner", `UPDATE expenses_expense SET created_at = now()`, 0, "", 0},
		{f, "mate", `UPDATE expenses_expense SET title = 'y'`, 0, "", 0},
		{f, "admin", `UPDATE expenses_expense SET title = 'y' WHERE id = #10`, 0, "", 0},
		{f, "admin", `UPDATE expenses_expense SET title = 'y' WHERE id = #12`, 1, "", 0},
		{f, "admin", `UPDATE expenses_expense SET title = 'y' WHERE id = #21`, 0, "", 0},
		{f, "member", `UPDATE expenses_expense SET title = 'y' WHERE id = #10`, 1, "", 0},
		{f, "member", `UPDATE expenses_expense SET title = 'y' WHERE id = #11`, 0, "", 0},
		{f, "member", `UPDATE expenses_expense SET title = 'y' WHERE id = #13`, 0, "", 0},
		{f, "member", `UPDATE expenses_expense SET title = 'y' WHERE id = #22`, 0, "", 0},
		{f, "member", `UPDATE expenses_expense SET title = 'y' WHERE id = #23`, 0, "", 0},
		{f, "member", `UPDATE expenses_expense SET title = 'y', status = 'submitted' WHERE id = #10`, 1, "", 0},
		{f, "member", `UPDATE expenses_expense SET title = 'y', status = 'draft' WHERE id = #13`, 0, "", 0},
		{f, "member", `UPDATE expenses_expense SET title = 'y', status = 'draft' WHERE id = #23`, 1, twoRequests, 0},
		{f, "member", `UPDATE expenses_expense SET status = 'approved' WHERE id = #10`, 0, "", 0},
		{f, "member", `UPDATE expenses_expense SET status = 'approved' WHERE id = #13`, 0, "", 0},
		{f, "owner", `UPDATE expenses_expense SET status = 'approved' WHERE id = #13`, 0, "", 0},
		{f, "member", `UPDATE expenses_expense SET status = 'submitted' WHERE id = #10`, 1, "", 0},
		{f, "member", `UPDATE expenses_expense SET status = 'draft' WHERE id = #13`, 1, "", 0},
		{f, "member", `UPDATE expenses_expense SET status = 'draft' WHERE id = #23`, 1, "", 0},
		{f, "member", `UPDATE expenses_expense SET status = 'submitted' WHERE id = #23`, 1, "", 0},
		{f, "member", `UPDATE expenses_expense SET status = 'draft' WHERE id = #22`, 0, "", 0},
		{f, "member", `UPDATE expenses_expense SET status = 'rejected' WHERE id = #22`, 0, "", 0},
		{f, "owner", `UPDATE expenses_expense SET title = 'y' WHERE id = #10`, 0, ownerFree, 1},
		{f, "owner", `UPDATE expenses_expense SET title = 'y' WHERE id = #12`, 0, ownerFree, 1},
		{f, "owner", `UPDATE expenses_expense SET title = 'y' WHERE id = #13`, 0, "", 0},
		{f, "mate", `DELETE FROM expenses_expense`, 0, "", 0},
		{f, "admin", `DELETE FROM expenses_expense WHERE id = #12`, 1, "", 0},
		{f, "admin", `DELETE FROM expenses_expense WHERE id = #21`, 0, "", 0},
		{f, "member", `DELETE FROM expenses_expense WHERE id = #10`, 1, "", 0},
		{f, "member", `DELETE FROM expenses_expense WHERE id = #13`, 0, "", 0},
		{f, "member", `DELETE FROM expenses_expense WHERE id = #22`, 0, "", 0},
		{f, "member", `DELETE FROM expenses_expense WHERE id = #23`, 1, "", 0},
		{f, "owner", `DELETE FROM expenses_expense WHERE id = #10`, 0, ownerFree, 1},

		{d, "viewer", `SELECT FROM expenses_decision`, 1, "", 0},
		{d, "admin", decide("#13", "approved", "5"), 1, "", 0},
		{d, "admin", decide("#13", "rejected", "5"), 1, "", 0},
		{d, "admin", decide("#13", "approved", "6"), 0, "", 0},
		{d, "owner", decide("#13", "approved", "5"), 1, "", 0},
		{d, "owner", decide("#21", "approved", "5"), 1, "", 0},
		{d, "admin", decide("#21", "approved", "5"), 0, "", 0},
		{d, "admin", decide("#10", "approved", "5"), 0, "", 0},
		{d, "admin", decide("#22", "rejected", "5"), 0, "", 0},
		{d, "admin", decide("#23", "approved", "5"), 0, "", 0},
		{d, "member", decide("#21", "approved", "5"), 0, "", 0},
		{d, "viewer", decide("#21", "approved", "5"), 0, "", 0},
		{d, "owner", `UPDATE expenses_decision SET decision = 'rejected'`, 0, "", 0},
		{d, "owner", `UPDATE expenses_decision SET comment = 'y'`, 0, "", 0},
		{d, "admin", `DELETE FROM expenses_decision`, 0, "", 0},
		{d, "owner", `DELETE FROM expenses_decision`, 0, "", 0},

		{p, "viewer", `SELECT FROM expenses_payment`, 1, "", 0},
		{p, "admin", pay("#22"), 1, "", 0},
		{p, "admin", pay("#11"), 0, "", 0},
		{p, "admin", pay("#10"), 0, "", 0},
		{p, "owner", pay("#13"), 0, "", 0},
		{p, "admin", pay("#23"), 0, "", 0},
		{p, "member", pay("#22"), 0, "", 0},
		{p, "owner", `UPDATE expenses_payment SET paid_on = '2026-01-03'`, 0, "", 0},
		{p, "member", `DELETE FROM expenses_payment`, 0, "", 0},
		{p, "admin", `DELETE FROM expenses_payment`, 1, "", 0},
	}))
}

func TestAppInspections(t *testing.T) {
	const f, a, m, i = "inspections.yaml", "answers.yaml", "templates.yaml", "template_items.yaml"
	testApp(t, "inspections", ids(`
INSERT INTO inspections_template (workspace_id, id, name, archived, created_by) VALUES ($ws, #10, 'x', false, 'member'), ($ws, #11, 'x', false, 'admin'), ($ws, #12, 'x', true, 'admin');
INSERT INTO inspections_template_item (workspace_id, id, template_id, question, position, created_by) VALUES ($ws, #20, #10, 'x', 1, 'member'), ($ws, #21, #10, 'x', 2, 'admin');
INSERT INTO inspections_inspection (workspace_id, id, template_id, title, inspected_on, status, created_by) VALUES ($ws, #30, #12, 'x', '2026-01-01', 'draft', 'member'), ($ws, #31, NULL, 'x', '2026-01-01', 'finished', 'member'), ($ws, #13, NULL, 'x', '2026-01-01', 'draft', 'admin'), ($ws, #21, NULL, 'x', '2026-01-01', 'draft', 'admin');
INSERT INTO inspections_answer (workspace_id, id, inspection_id, question, position, created_by) VALUES ($ws, #40, #30, 'x', 1, 'member'), ($ws, #41, #31, 'x', 1, 'member'), ($ws, #22, #30, 'x', 2, 'admin');
INSERT INTO inspections_answer (workspace_id, id, inspection_id, question, position, result, created_by) VALUES ($ws, #23, #21, 'x', 1, 'ok', 'member')`), withIDs([]appCase{
		{f, "viewer", `SELECT FROM inspections_inspection`, 4, "", 0},
		{f, "viewer", `INSERT INTO inspections_inspection (title, inspected_on) VALUES ('y', '2026-01-01')`, 0, "", 0},
		{f, "member", `INSERT INTO inspections_inspection (title, inspected_on) VALUES ('y', '2026-01-01')`, 1, "", 0},
		{f, "member", `INSERT INTO inspections_inspection (title, inspected_on, status) VALUES ('y', '2026-01-01', 'finished')`, 0, "", 0},
		{f, "member", `WITH n AS (INSERT INTO inspections_inspection (title) VALUES ('y') RETURNING *) SELECT FROM n WHERE status = 'draft' AND inspected_on = (now() AT TIME ZONE 'UTC')::date`, 1, "", 0},
		{f, "member", `INSERT INTO inspections_inspection (title, created_at) VALUES ('y', now())`, 0, "", 0},
		{f, "owner", `UPDATE inspections_inspection SET created_at = now()`, 0, "", 0},
		{f, "member", `INSERT INTO inspections_inspection (title, template_id) VALUES ('y', #10)`, 1, "", 0},
		{f, "member", `INSERT INTO inspections_inspection (title, template_id) VALUES ('y', #12)`, 0, "", 0},
		{f, "owner", `INSERT INTO inspections_inspection (title, template_id) VALUES ('y', #12)`, 0, "", 0},
		{f, "mate", `UPDATE inspections_inspection SET title = 'y' WHERE id = #30`, 1, "", 0},
		{f, "mate", `UPDATE inspections_inspection SET title = 'y' WHERE id = #13`, 1, "", 0},
		{f, "mate", `UPDATE inspections_inspection SET title = 'y' WHERE id = #31`, 0, "", 0},
		{f, "mate", `WITH n AS (UPDATE inspections_inspection SET title = 'y', status = 'finished' WHERE id = #21 RETURNING finished_at) SELECT FROM n WHERE finished_at = now()`, 1, "", 0},
		{f, "mate", `UPDATE inspections_inspection SET status = 'finished' WHERE id = #30`, 0, "", 0},
		{f, "mate", `UPDATE inspections_inspection SET status = 'finished' WHERE id = #13`, 0, atLeastOne, 1},
		{f, "owner", `UPDATE inspections_inspection SET status = 'draft' WHERE id = #31`, 0, "", 0},
		{f, "viewer", `UPDATE inspections_inspection SET title = 'y'`, 0, "", 0},
		{f, "owner", `UPDATE inspections_inspection SET template_id = #11`, 0, "", 0},
		{f, "owner", `UPDATE inspections_inspection SET finished_at = now()`, 0, "", 0},
		{f, "mate", `DELETE FROM inspections_inspection`, 0, "", 0},
		{f, "member", `DELETE FROM inspections_inspection WHERE id = #30`, 1, "", 0},
		{f, "member", `DELETE FROM inspections_inspection WHERE id = #31`, 0, "", 0},
		{f, "admin", `DELETE FROM inspections_inspection WHERE id = #30`, 1, "", 0},
		{f, "admin", `DELETE FROM inspections_inspection WHERE id = #13`, 1, "", 0},
		{f, "admin", `DELETE FROM inspections_inspection WHERE id = #31`, 0, "", 0},

		{a, "viewer", `SELECT FROM inspections_answer`, 4, "", 0},
		{a, "member", `INSERT INTO inspections_answer (inspection_id, question, position) VALUES (#30, 'y', 3)`, 1, "", 0},
		{a, "viewer", `INSERT INTO inspections_answer (inspection_id, question, position) VALUES (#30, 'y', 3)`, 0, "", 0},
		{a, "member", `INSERT INTO inspections_answer (inspection_id, question, position) VALUES (#31, 'y', 3)`, 0, "", 0},
		{a, "mate", `UPDATE inspections_answer SET result = 'ok' WHERE id = #40`, 1, "", 0},
		{a, "mate", `UPDATE inspections_answer SET result = 'ok' WHERE id = #22`, 1, "", 0},
		{a, "mate", `UPDATE inspections_answer SET result = 'ok' WHERE id = #41`, 0, "", 0},
		{a, "mate", `UPDATE inspections_answer SET result = 'problem' WHERE id = #40`, 0, twoFields, 1},
		{a, "owner", `UPDATE inspections_answer SET inspection_id = #13`, 0, "", 0},
		{a, "member", `DELETE FROM inspections_answer WHERE id = #40`, 1, "", 0},
		{a, "member", `DELETE FROM inspections_answer WHERE id = #22`, 0, "", 0},
		{a, "member", `DELETE FROM inspections_answer WHERE id = #41`, 0, "", 0},
		{a, "admin", `DELETE FROM inspections_answer WHERE id = #40`, 1, "", 0},
		{a, "admin", `DELETE FROM inspections_answer WHERE id = #22`, 1, "", 0},
		{a, "admin", `DELETE FROM inspections_answer WHERE id = #41`, 0, "", 0},

		{m, "viewer", `SELECT FROM inspections_template`, 3, "", 0},
		{m, "viewer", `INSERT INTO inspections_template (name, archived) VALUES ('y', false)`, 0, "", 0},
		{m, "member", `INSERT INTO inspections_template (name, archived) VALUES ('y', false)`, 1, "", 0},
		{m, "mate", `UPDATE inspections_template SET archived = true`, 3, "", 0},
		{m, "member", `DELETE FROM inspections_template WHERE id <> #12`, 1, "", 0},
		{m, "admin", `DELETE FROM inspections_template WHERE id <> #12`, 2, "", 0},

		{i, "member", `INSERT INTO inspections_template_item (template_id, question, position) VALUES (#10, 'y', 3)`, 1, "", 0},
		{i, "owner", `UPDATE inspections_template_item SET template_id = #11`, 0, "", 0},
		{i, "mate", `UPDATE inspections_template_item SET question = 'y'`, 2, "", 0},
		{i, "member", `DELETE FROM inspections_template_item`, 1, "", 0},
		{i, "admin", `DELETE FROM inspections_template_item`, 2, "", 0},
	}))
}

// statusPage is what docs/access.md shows for rules on a status, as it stands
// there: its first two samples as a bundle, the one with periods as another, and
// its two examples of triggers.
func statusPage(t *testing.T) (raw, periods []byte, triggers []string) {
	t.Helper()
	page, err := os.ReadFile("docs/access.md")
	if err != nil {
		t.Fatal(err)
	}
	_, part, _ := strings.Cut(strings.ReplaceAll(string(page), "\r\n", "\n"), "\n## Rules on a status\n")
	part, _, _ = strings.Cut(part, "\n## ")
	blocks := func(kind string) (all []string) {
		for _, b := range strings.Split(part, "```"+kind+"\n")[1:] {
			b, _, _ = strings.Cut(b, "```")
			all = append(all, b)
		}
		return all
	}
	samples, triggers := blocks("json"), blocks("sql")
	if len(samples) != 3 || len(triggers) != 2 {
		t.Fatalf("%d samples and %d examples of triggers in the page", len(samples), len(triggers))
	}
	const access = `{"kind":"set_db","target":{"level":"project"},"key":"access","%s":"workspace"},{"kind":"set_db","target":{"level":"project"},"key":"id_default","%[1]s":"uuidv7"}`
	const domain = `{"kind":"%s_domain","name":"app","contents":{%s}}`
	bundle := func(models ...string) []byte {
		all := strings.Join(models, ",")
		return bundletest.Make("p", [2]string{"[" + fmt.Sprintf(access, "to") + "," + fmt.Sprintf(domain, "add", all) + "]", "[" + fmt.Sprintf(domain, "remove", all) + "," + fmt.Sprintf(access, "from") + "]"})
	}
	// The third sample has an expense of its own, for the decision of the first.
	_, decision, ok := strings.Cut(samples[0], "\n\"decision\":")
	if !ok {
		t.Fatal("no decision in the first sample")
	}
	return bundle(samples[0], samples[1]), bundle(samples[2], `"decision":`+decision), triggers
}

// A period closes only when nothing in it is pending, and then stays as it is.
func TestStatusPagePeriod(t *testing.T) {
	_, raw, _ := statusPage(t)
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, raw, nil)
		s.owner(`INSERT INTO app_period (workspace_id, id, month) VALUES ($ws, #10, 'done'), ($ws, #11, 'sent'), ($ws, #12, 'draft'), ($ws, #13, 'empty');
			INSERT INTO app_expense (workspace_id, id, period_id, amount_cents, status, created_by) VALUES
				($ws, #20, #10, 5, 'approved', 'own'), ($ws, #21, #10, 5, 'rejected', 'own'),
				($ws, #22, #11, 5, 'submitted', 'own'), ($ws, #23, #12, 5, 'draft', 'own')`)
		closing := `UPDATE app_period SET status = 'closed' WHERE id = `
		approve := `INSERT INTO app_decision (expense_id, decision, amount_cents) VALUES (#22, 'approved', 5)`
		s.try("all", 1, closing+"#10")
		s.try("all", 1, closing+"#13")
		s.try("all", notReady, closing+"#11")
		s.try("all", notReady, closing+"#12")
		s.try("all", 1, approve, closing+"#11")
		s.try("all", 1, `DELETE FROM app_expense WHERE id = #23`, closing+"#12")
		// Closed: nothing new, nothing sent again, nothing gone, and no way back.
		s.try("all", wrongStatus, closing+"#10", `INSERT INTO app_expense (period_id, amount_cents) VALUES (#10, 1)`)
		s.try("all", wrongStatus, closing+"#10", `UPDATE app_expense SET status = 'draft' WHERE id = #21`)
		s.try("all", wrongStatus, closing+"#10", `DELETE FROM app_expense WHERE id = #21`)
		s.try("all", wrongMove, closing+"#10", `UPDATE app_period SET status = 'open' WHERE id = #10`)
		noDrift(t, s.pool, raw)
	})
}

// The page tells authors to write these triggers, and they bind the owner's login
// too, with which attack makes its rows. It must still try all that it tries without them.
func TestAttackWithTriggersOfThePage(t *testing.T) {
	raw, _, triggers := statusPage(t)
	onBoth(t, func(t *testing.T, env string) {
		plain, _ := at.New(t, env)
		mustRun(t, plain, ownJob(raw, nil))
		want := attackStatus(t, plain, raw, statusRoles, "")
		pool, _ := at.New(t, env)
		mustRun(t, pool, ownJob(raw, nil))
		for _, sql := range triggers {
			exec(t, pool, sql)
		}
		got := attackStatus(t, pool, raw, statusRoles, "")
		if len(got.Findings) > 0 {
			t.Errorf("found\n%s", show(got.Findings))
		}
		if got.Tried != want.Tried || !slices.Equal(got.Warnings, want.Warnings) {
			t.Errorf("%d tries and warnings %q, without the triggers %d and %q", got.Tried, got.Warnings, want.Tried, want.Warnings)
		}
	})
}

func TestStatusPage(t *testing.T) {
	raw, _, triggers := statusPage(t)
	onBoth(t, func(t *testing.T, env string) {
		s := newStatusDB(t, env, raw, nil)
		for _, sql := range triggers {
			exec(t, s.pool, sql)
		}
		s.owner(`INSERT INTO app_inspection (workspace_id, id, title) VALUES ($ws, #10, 'answered'), ($ws, #11, 'without answers'), ($ws, #12, 'not yet');
			INSERT INTO app_answer (workspace_id, inspection_id, question, result) VALUES ($ws, #10, 'x', 'ok'), ($ws, #12, 'x', NULL)`)
		finish := `UPDATE app_inspection SET status = 'finished' WHERE id = `
		s.try("all", 1, finish+"#10")
		s.try("all", notReady, finish+"#11")
		s.try("all", notReady, finish+"#12")
		s.try("all", 1, finish+"#10", `UPDATE app_inspection SET status = 'finished' WHERE id = #10`)
		noDrift(t, s.pool, raw)
	})
}

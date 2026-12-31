//go:build http

package scalarsdb_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	scalarsdb "github.com/dufeut/scalars-db"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/dufeut/scalars-db/internal/apitest"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/dufeut/scalars-db/internal/front"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func httpJob(version int) scalarsdb.Job {
	return scalarsdb.Job{Action: scalarsdb.Apply, Bundle: bundletest.Desk(), To: &version, UserRole: at.User, Issuer: at.Iss, Audience: at.Aud, ConfirmDestroy: true}
}

// api is Desk behind PostgREST and Caddy, with an org of ann and one of bob,
// whose workspaces each have a customer, made through the API alone.
type api struct {
	*apitest.Bench
	mine, other string // workspaces
	ann, bob    string // tokens
}

func onAPI(t *testing.T, env map[string]string, f func(t *testing.T, a *api)) {
	for name, server := range map[string]string{"pg16": "SCALARS_DB_TEST_URL", "pg18": "SCALARS_DB_TEST_URL_18"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := &api{Bench: apitest.New(t, server, env, func(pool *pgxpool.Pool) {
				ctx := context.Background()
				if _, err := scalarsdb.Run(ctx, httpJob(1), pool); err != nil {
					t.Fatal(err)
				}
				roles := `{"format":"scalars-roles/1","roles":{"agent":{"desk:*":"full","crm:*":"read"},"reader":{"crm:*":"read"},"asker":{"desk:ticket":{"read":"own","add":"all","change":"own"}}}}`
				if _, err := scalarsdb.ApplyRoles(ctx, []byte(roles), false, pool); err != nil {
					t.Fatal(err)
				}
				if _, err := pool.Exec(ctx, `INSERT INTO ref_nation (code, name) VALUES ('US', 'x')`); err != nil {
					t.Fatal(err)
				}
			})}
			a.ann, a.bob = a.Token(nil), a.Token(map[string]any{"sub": "bob"})
			a.mine, a.other = a.org(t, a.ann), a.org(t, a.bob)
			f(t, a)
		})
	}
}

const accessSchema = "scalars_access"

func (a *api) org(t *testing.T, token string) string {
	t.Helper()
	var made []struct {
		Workspace string `json:"workspace_id"`
	}
	r := a.Do("POST", a.Front+"/rpc/create_org", token, `{"name":"Acme"}`, "Content-Profile", accessSchema)
	if err := json.Unmarshal([]byte(r.Body), &made); err != nil || r.Status != 200 || len(made) != 1 {
		t.Fatal("create_org: ", r)
	}
	ws := made[0].Workspace
	country := a.Get(a.Front+"/ref_nation?select=id", token, "X-Workspace-Id", ws)
	id := strings.TrimSuffix(strings.TrimPrefix(country.Body, `[{"id":"`), `"}]`)
	if r := a.Do("POST", a.Front+"/crm_customer", token, `{"name":"of `+ws+`","email":"a@b.co","credit":12345678.90,"country_id":"`+id+`"}`, "X-Workspace-Id", ws); r.Status != 201 {
		t.Fatal("add a customer: ", r)
	}
	return ws
}

func wantAnswer(t *testing.T, what string, got apitest.Answer, status int, part string) {
	t.Helper()
	if got.Status != status || !strings.Contains(got.Body, part) {
		t.Errorf("%s: want %d %q, got %v", what, status, part, got)
	}
}

func TestHTTPWork(t *testing.T) {
	onAPI(t, nil, func(t *testing.T, a *api) {
		here := []string{"X-Workspace-Id", a.mine}
		do := func(what, method, path, token, body string, status int, part string, headers ...string) apitest.Answer {
			t.Helper()
			r := a.Do(method, a.Front+path, token, body, append(headers, here...)...)
			wantAnswer(t, what, r, status, part)
			return r
		}
		do("add", "POST", "/desk_ticket", a.ann, `{"title":"one","year":2026,"number":1,"status":"open"}`, 201, `"title":"one"`, "Prefer", "return=representation")
		do("change", "PATCH", "/desk_ticket?number=eq.1", a.ann, `{"title":"two"}`, 200, `"title":"two"`, "Prefer", "return=representation")
		do("filter", "GET", "/desk_ticket?status=eq.open&select=title", a.ann, "", 200, `[{"title":"two"}]`)
		do("delete", "DELETE", "/desk_ticket?number=eq.1", a.ann, "", 204, "")
		do("a record with what it links to", "GET", "/crm_customer?select=name,country:ref_nation!country_id(code)", a.ann, "", 200, `"country":{"code": "US"}`)
		do("a number as text", "GET", "/crm_customer?select=credit::text", a.ann, "", 200, `"credit":"12345678.90"`)

		const limit = `"crm_customer_credit_check"`
		do("under a limit", "PATCH", "/crm_customer?name=neq.x", a.ann, `{"credit":-0.01}`, 400, "23514")
		do("which limit", "PATCH", "/crm_customer?name=neq.x", a.ann, `{"credit":-0.01}`, 400, strings.ReplaceAll(limit, `"`, `\"`))
		do("at the limit", "PATCH", "/crm_customer?name=neq.x", a.ann, `{"credit":0}`, 204, "")
		do("back", "PATCH", "/crm_customer?name=neq.x", a.ann, `{"credit":12345678.90}`, 204, "")

		id := strings.Split(a.Get(a.Front+"/crm_customer?select=id", a.ann, here...).Body, `"`)[3]
		do("a link back", "POST", "/crm_contact", a.ann, `{"name":"x","customer_id":"`+id+`"}`, 201, "")
		do("many of one", "GET", "/crm_customer?select=contacts:crm_contact(name)", a.ann, "", 200, `"contacts":[{"name": "x"}]`)
		do("add or change", "POST", "/crm_contact", a.ann, `{"id":"`+a.mine+`","name":"x","customer_id":"`+id+`"}`, 403, "42501", "Prefer", "resolution=merge-duplicates")
		do("a workspace of one's choice", "POST", "/crm_contact", a.ann, `{"workspace_id":"`+a.other+`","name":"x","customer_id":"`+id+`"}`, 403, "42501")
		do("a private model", "GET", "/ops_vault", a.ann, "", 403, "42501")

		// People, by the header that names the other schema.
		org := strings.Split(a.Get(a.Front+"/orgs?select=id", a.ann, "Accept-Profile", accessSchema).Body, `"`)[3]
		sam := a.Token(map[string]any{"sub": "sam"})
		add := func(table, body string) {
			t.Helper()
			wantAnswer(t, table, a.Do("POST", a.Front+"/"+table, a.ann, body, "Content-Profile", accessSchema), 201, "")
		}
		do("before being a member", "GET", "/crm_customer", sam, "", 403, "not_allowed_in_workspace")
		add("org_members", `{"org_id":"`+org+`","user_id":"sam","role":"member"}`)
		add("members", `{"workspace_id":"`+a.mine+`","user_id":"sam","roles":["reader"]}`)
		do("a member reads", "GET", "/crm_customer", sam, "", 200, "of "+a.mine)
		do("without the right", "DELETE", "/crm_customer?id=eq."+id, sam, "", 403, `"not_allowed"`)
		wantAnswer(t, "an unknown role", a.Do("PATCH", a.Front+"/members?user_id=eq.sam", a.ann, `{"roles":["nobody"]}`, "Content-Profile", accessSchema), 400, "unknown_role")
		wantAnswer(t, "the last owner", a.Do("DELETE", a.Front+"/org_members?user_id=eq.ann", a.ann, "", "Content-Profile", accessSchema), 409, "org_needs_owner")
		wantAnswer(t, "another role", a.Do("PATCH", a.Front+"/members?user_id=eq.sam", a.ann, `{"roles":["asker"]}`, "Content-Profile", accessSchema), 204, "")
		do("ann's", "POST", "/desk_ticket", a.ann, `{"title":"ann's","year":2026,"number":2,"status":"open"}`, 201, "")
		do("one's own, read back", "POST", "/desk_ticket", sam, `{"title":"sam's","year":2026,"number":3,"status":"open"}`, 201, `"created_by":"sam"`, "Prefer", "return=representation")
		do("only one's own", "GET", "/desk_ticket?select=title", sam, "", 200, `[{"title":"sam's"}]`)
		do("change whatever is there", "PATCH", "/desk_ticket?number=gt.0&select=title", sam, `{"title":"x"}`, 200, `[{"title":"x"}]`, "Prefer", "return=representation")
		do("ann's stays", "GET", "/desk_ticket?number=eq.2&select=title", a.ann, "", 200, `[{"title":"ann's"}]`)
		do("somebody else's name", "POST", "/desk_ticket", sam, `{"title":"x","year":2026,"number":4,"status":"open","created_by":"ann"}`, 403, "42501")
		wantAnswer(t, "remove sam", a.Do("DELETE", a.Front+"/members?user_id=eq.sam", a.ann, "", "Content-Profile", accessSchema), 204, "")
		do("at once", "GET", "/crm_customer", sam, "", 403, "not_allowed_in_workspace")
	})
}

func TestHTTPRefusals(t *testing.T) {
	onAPI(t, nil, func(t *testing.T, a *api) {
		const path = "/crm_customer"
		here := []string{"X-Workspace-Id", a.mine}
		get := func(token string, headers ...string) apitest.Answer { return a.Get(a.Front+path, token, headers...) }
		wantAnswer(t, "good", get(a.ann, here...), 200, "of "+a.mine)

		now := time.Now()
		a.AddKey("unknown")
		parts := strings.Split(a.ann, ".")
		for name, token := range map[string]string{
			"no token": "", "ended": a.Token(map[string]any{"exp": now.Add(-2 * time.Minute).Unix()}),
			"no end": a.Token(map[string]any{"exp": nil}), "no audience": a.Token(map[string]any{"aud": nil}),
			"another audience": a.Token(map[string]any{"aud": "other"}), "no user": a.Token(map[string]any{"sub": nil}),
			"an unknown key": a.TokenBy("unknown", nil), "no signature": parts[0] + "." + parts[1] + ".",
			"another user's payload": parts[0] + "." + strings.Split(a.bob, ".")[1] + "." + parts[2],
		} {
			wantAnswer(t, name, get(token, here...), 401, "")
		}
		// The role is named like the issuer, and there is none of that name.
		if r := get(a.Token(map[string]any{"iss": "https://evil.test"}), here...); r.Status != 401 && r.Status != 403 {
			t.Error("another issuer: ", r)
		}

		wantAnswer(t, "no workspace", get(a.ann), 400, "choose_workspace")
		wantAnswer(t, "not an id", get(a.ann, "X-Workspace-Id", "x"), 400, "choose_workspace")
		foreign := get(a.ann, "X-Workspace-Id", a.other)
		wantAnswer(t, "another's", foreign, 403, "not_allowed_in_workspace")
		if none := get(a.ann, "X-Workspace-Id", "0190a0f0-0000-7000-8000-000000000000"); none.String() != foreign.String() {
			t.Errorf("a workspace that isn't there: %v, another's: %v", none, foreign)
		}
		for name, two := range map[string][2]string{"mine twice": {a.mine, a.mine}, "mine first": {a.mine, a.other}, "the other first": {a.other, a.mine}} {
			wantAnswer(t, name, get(a.ann, "X-Workspace-Id", two[0], "X-Workspace-Id", two[1]), 400, "choose_workspace")
		}

		for _, p := range []string{"count=planned", "count=estimated"} {
			wantAnswer(t, p, get(a.ann, append(here, "Prefer", p)...), 400, "PGRST130")
		}
		if r := get(a.ann, append(here, "Prefer", "count=exact")...); r.Header.Get("Content-Range") != "0-0/1" {
			t.Errorf("exact count: %v, %s", r, r.Header.Get("Content-Range"))
		}
		wantAnswer(t, "plan", get(a.ann, append(here, "Accept", "application/vnd.pgrst.plan+json")...), 406, "")
		if r := a.Do("POST", a.Front+path, a.ann, `{"name":"`+strings.Repeat("x", 1<<20)+`"}`, here...); r.Status != 413 {
			t.Error("a body over 1 MB: ", r.Status)
		}
	})
}

// Two workspaces in turn over one connection to the database.
func TestHTTPOneConnection(t *testing.T) {
	onAPI(t, map[string]string{"PGRST_DB_POOL": "1"}, func(t *testing.T, a *api) {
		for i := range 100 {
			for ws, token := range map[string]string{a.mine: a.ann, a.other: a.bob} {
				var rows []struct {
					Workspace string `json:"workspace_id"`
				}
				r := a.Get(a.Front+"/crm_customer", token, "X-Workspace-Id", ws)
				if err := json.Unmarshal([]byte(r.Body), &rows); err != nil || len(rows) != 1 || rows[0].Workspace != ws {
					t.Fatalf("round %d, %s: %v", i, ws, r)
				}
			}
			wantAnswer(t, "nobody in between", a.Get(a.Front+"/crm_customer", "", "X-Workspace-Id", a.mine), 401, "")
		}
	})
}

func TestHTTPNewModel(t *testing.T) {
	onAPI(t, nil, func(t *testing.T, a *api) {
		// Desk's version 2 changes a table with rows; only names matter here.
		if r := a.Get(a.Front+"/desk_case", a.ann, "X-Workspace-Id", a.mine); r.Status != 404 {
			t.Fatal("before: ", r)
		}
		if _, err := scalarsdb.Run(context.Background(), httpJob(2), a.Pool); err != nil {
			t.Fatal(err)
		}
		a.Wait("the renamed model", func() bool { return a.Get(a.Front+"/desk_case", a.ann, "X-Workspace-Id", a.mine).Status == 200 })
	})
}

func TestHTTPKeys(t *testing.T) {
	onAPI(t, nil, func(t *testing.T, a *api) {
		answer, status := "", 200
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/moved" {
				http.Redirect(w, r, "/keys", http.StatusFound)
				return
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, answer)
		}))
		l, err := net.Listen("tcp", ":0") // a container must reach it
		if err != nil {
			t.Fatal(err)
		}
		srv.Listener = l
		srv.Start()
		defer srv.Close()
		address := fmt.Sprintf("http://localhost:%d/keys", l.Addr().(*net.TCPAddr).Port)
		const plain = "ALLOW_HTTP=1"

		a.AddKey("b")
		get := func(kid string) int {
			return a.Get(a.Front+"/crm_customer", a.TokenBy(kid, nil), "X-Workspace-Id", a.mine).Status
		}
		if s := get("b"); s != 401 {
			t.Fatal("a key that isn't there yet: ", s)
		}
		before := a.KeyFile()
		answer = a.KeySet("a", "b")
		if err := a.KeysScript(address); err == nil || a.KeyFile() != before {
			t.Error("keys came over plain http: ", err)
		}
		for name, bad := range map[string]string{"an error page": "<html>", "no keys": `{"keys":[]}`, "something else": `{"a":1}`, "a list": `[1]`, "nothing": "",
			"a shared secret": `{"keys":[{"kty":"oct","kid":"x","k":"AAAA"}]}`, "a key without a kid": `{"keys":[{"kty":"EC"}]}`,
			"keys that are no list": `{"keys":` + strings.TrimSuffix(strings.TrimPrefix(a.KeySet("b"), `{"keys":[`), `]}`) + `}`} {
			answer = bad
			if err := a.KeysScript(address, plain); err == nil || a.KeyFile() != before {
				t.Errorf("%s was taken: %v", name, err)
			}
		}
		// Whoever answers at the other address could give keys of their own.
		answer = a.KeySet("a", "b")
		if err := a.KeysScript(strings.Replace(address, "/keys", "/moved", 1), plain); err == nil || a.KeyFile() != before {
			t.Error("a redirect was followed: ", err)
		}
		answer, status = a.KeySet("a", "b"), 500
		if err := a.KeysScript(address, plain); err == nil || a.KeyFile() != before {
			t.Error("an answer 500 was taken: ", err)
		}
		status = 200
		if err := a.KeysScript(address, plain); err != nil {
			t.Fatal(err)
		}
		a.Wait("the new key", func() bool { return get("b") == 200 })
		if s := get("a"); s != 200 {
			t.Error("the old key: ", s)
		}
		answer = a.KeySet("b")
		if err := a.KeysScript(address, plain); err != nil {
			t.Fatal(err)
		}
		a.Wait("the old key's end", func() bool { return get("a") == 401 })
	})
}

// front finds nothing wrong with the files of the page, and without Caddy just
// what the page says that Caddy is for.
func TestHTTPFront(t *testing.T) {
	onAPI(t, nil, func(t *testing.T, a *api) {
		a.AddKey("unknown")
		in := front.Input{Token: a.ann, Workspace: a.mine, Other: a.other, Tokens: map[string]string{
			"expired": a.Token(map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}), "no_expiry": a.Token(map[string]any{"exp": nil}),
			"no_audience": a.Token(map[string]any{"aud": nil}), "other_audience": a.Token(map[string]any{"aud": "other"}),
			"other_issuer": a.Token(map[string]any{"iss": "https://evil.test"}), "unknown_key": a.TokenBy("unknown", nil),
		}}
		for address, want := range map[string][]string{
			a.Front:  nil,
			a.Direct: {"the workspace twice", "the workspace and then another", "another workspace and then this one"},
		} {
			in.Address = address + "/crm_customer"
			r, err := front.Run(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			var failed []string
			for _, x := range r.Tries {
				if x.State != front.Passed {
					failed = append(failed, x.Name)
					t.Logf("%+v", x)
				}
			}
			if !slices.Equal(failed, want) {
				t.Errorf("%s: %q, want %q", address, failed, want)
			}
		}
	})
}

// What check warns of is so, and what it says to write instead works.
func TestHTTPNamesOfItsOwn(t *testing.T) {
	const set = `{"kind":"set_db","target":{"level":"project"},"key":`
	server := "SCALARS_DB_TEST_URL_18"
	start := func(t *testing.T, bundle []byte, schemas string) (*apitest.Bench, []string, []string) {
		var warnings []string
		b := apitest.New(t, server, map[string]string{"PGRST_DB_SCHEMAS": schemas}, func(pool *pgxpool.Pool) {
			job := httpJob(1)
			job.Bundle = bundle
			if _, err := scalarsdb.Run(context.Background(), job, pool); err != nil {
				t.Fatal(err)
			}
			res, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.Check, Bundle: bundle}, nil)
			if err != nil {
				t.Fatal(err)
			}
			warnings = res.Warnings
		})
		made := b.Do("POST", b.Front+"/rpc/create_org", b.Token(nil), `{"name":"Acme"}`, "Content-Profile", accessSchema)
		ws := strings.Split(made.Body, `"workspace_id":"`)
		if len(ws) != 2 {
			t.Fatal(made)
		}
		return b, warnings, []string{"X-Workspace-Id", ws[1][:36]}
	}

	t.Run("names", func(t *testing.T) {
		t.Parallel()
		ignored := []string{"limit", "offset", "columns", "on_conflict"}
		refused := []string{"order", "select", "and", "or"}
		fine := []string{"not", "like", "is", "in", "any", "all", "name"}
		fields, row := []string{}, []string{}
		for _, n := range slices.Concat(ignored, refused, fine) {
			fields, row = append(fields, `"`+n+`":"int32"`), append(row, `"`+n+`":%[1]d`)
		}
		contents := `"name":"app","contents":{"word":{` + strings.Join(fields, ",") + `}}}`
		b, warnings, here := start(t, bundletest.Make("p", [2]string{
			`[` + set + `"access","to":"workspace"},{"kind":"add_domain",` + contents + `]`,
			`[{"kind":"remove_domain",` + contents + `,` + set + `"access","from":"workspace"}]`}), "public, scalars_access")
		if len(warnings) != 8 {
			t.Errorf("%q", warnings)
		}
		words := b.Front + "/app_word"
		for i := range 3 {
			wantAnswer(t, "add", b.Do("POST", words, b.Token(nil), fmt.Sprintf(`{"id":"01980000-0000-7000-8000-00000000000%[1]d",`+strings.Join(row, ",")+`}`, i+1), here...), 201, "")
		}
		count := func(query string) (int, int) {
			var rows []any
			r := b.Get(words+"?"+query, b.Token(nil), here...)
			_ = json.Unmarshal([]byte(r.Body), &rows)
			return r.Status, len(rows)
		}
		for _, n := range ignored {
			if s, rows := count(n + "=eq.2"); s == 200 && rows == 1 {
				t.Errorf("%s filters after all", n)
			}
		}
		for _, n := range refused {
			if s, _ := count(n + "=eq.2"); s != 400 {
				t.Errorf("%s: %d", n, s)
			}
		}
		for _, n := range fine {
			if s, rows := count(n + "=eq.2"); s != 200 || rows != 1 {
				t.Errorf("%s: %d, %d rows", n, s, rows)
			}
		}
		for _, n := range slices.Concat(ignored, refused, fine) {
			if s, rows := count("and=(" + n + ".eq.2)"); s != 200 || rows != 1 {
				t.Errorf("and=(%s.eq.2): %d, %d rows", n, s, rows)
			}
		}
		wantAnswer(t, "delete one", b.Do("DELETE", words+"?and=(limit.eq.2)", b.Token(nil), "", here...), 204, "")
		if _, rows := count(""); rows != 2 {
			t.Errorf("%d rows stay, want 2", rows)
		}
		r := b.Do("DELETE", words+"?columns=eq.1", b.Token(nil), "", here...)
		if _, rows := count(""); rows != 0 {
			t.Errorf("DELETE by columns alone: %v, %d rows stay; the warning says none", r, rows)
		}
	})

	t.Run("schemas", func(t *testing.T) {
		t.Parallel()
		contents := func(k, d, m string) string {
			return `{"kind":"` + k + `_domain","name":"` + d + `","contents":` + m + `}`
		}
		const a, z = `{"place":{"name":"string"}}`, `{"visit":{"place":{"type":"link","to":"a:place"}}}`
		b, warnings, here := start(t, bundletest.Make("p", [2]string{
			`[` + set + `"access","to":"workspace"},` + set + `"tables","to":"schema"},` + contents("add", "a", a) + `,` + contents("add", "z", z) + `]`,
			`[` + contents("remove", "z", z) + `,` + contents("remove", "a", a) + `,` + set + `"tables","from":"schema"},` + set + `"access","from":"workspace"}]`}), "a, z, scalars_access")
		if len(warnings) != 1 {
			t.Errorf("%q", warnings)
		}
		in := append(here, "Accept-Profile", "z")
		wantAnswer(t, "one schema", b.Get(b.Front+"/visit?select=place_id", b.Token(nil), in...), 200, "[]")
		wantAnswer(t, "a link to another", b.Get(b.Front+"/visit?select=*,place(*)", b.Token(nil), in...), 400, "PGRST200")
	})
}

// With one key that it can't read, PostgREST takes the whole file as a shared
// secret, and an issuer's keys are public. So such keys must not get there.
func TestHTTPOddKeys(t *testing.T) {
	onAPI(t, nil, func(t *testing.T, a *api) {
		answer := ""
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, answer) }))
		l, err := net.Listen("tcp", ":0")
		if err != nil {
			t.Fatal(err)
		}
		srv.Listener = l
		srv.Start()
		defer srv.Close()
		address := fmt.Sprintf("http://localhost:%d/keys", l.Addr().(*net.TCPAddr).Port)
		a.AddKey("b")
		get := func(token string) int {
			return a.Get(a.Front+"/crm_customer", token, "X-Workspace-Id", a.mine).Status
		}
		good := a.KeySet("b")
		x43, n := strings.Repeat("A", 43), strings.Repeat("A", 342)
		for name, odd := range map[string]string{
			"another curve":         `{"kty":"EC","kid":"o","crv":"secp256k1","x":"` + x43 + `","y":"` + x43 + `"}`,
			"a point off the curve": `{"kty":"EC","kid":"o","crv":"P-256","x":"` + x43 + `","y":"` + x43 + `"}`,
			"X25519":                `{"kty":"OKP","kid":"o","crv":"X25519","x":"` + x43 + `"}`,
			"an unknown use":        `{"kty":"RSA","kid":"o","use":"","e":"AQAB","n":"` + n + `"}`,
			"RSA without n":         `{"kty":"RSA","kid":"o","e":"AQAB"}`,
			"ordinary base64":       `{"kty":"RSA","kid":"o","e":"AQAB","n":"+/` + n[2:] + `=="}`,
			"a number as kid":       `{"kty":"RSA","kid":7,"e":"AQAB","n":"` + n + `"}`,
			"no object":             `"x"`,
		} {
			answer = good[:len(good)-2] + "," + odd + "]}"
			a.Keys("a")
			if err := a.KeysScript(address, "ALLOW_HTTP=1"); err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			// The point is what the issuer publishes; the file itself nobody sees.
			time.Sleep(500 * time.Millisecond)
			if s := get(a.ByText(answer)); s != 401 {
				t.Errorf("%s: signed in with the public text: %d", name, s)
			}
			if name != "a point off the curve" { // keys.sh can't tell, so nobody gets in
				a.Wait(name+", and the good key", func() bool { return get(a.TokenBy("b", nil)) == 200 })
			} else if before := a.KeyFile(); a.KeysScript(address, "ALLOW_HTTP=1") != nil || a.KeyFile() == before {
				t.Error("the file can be guessed: ", before)
			}
		}
	})
}

// onApp is a real app behind PostgREST and Caddy, with ann as the owner of a
// workspace; prepare may add to its database before PostgREST starts.
func onApp(t *testing.T, raw, roles []byte, prepare func(t *testing.T, pool *pgxpool.Pool), f func(t *testing.T, a *app)) {
	for name, server := range map[string]string{"pg16": "SCALARS_DB_TEST_URL", "pg18": "SCALARS_DB_TEST_URL_18"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := &app{t: t, Bench: apitest.New(t, server, nil, func(pool *pgxpool.Pool) {
				job := httpJob(1)
				job.Bundle, job.To = raw, nil
				if _, err := scalarsdb.Run(context.Background(), job, pool); err != nil {
					t.Fatal(err)
				}
				if _, err := scalarsdb.ApplyRoles(context.Background(), roles, false, pool); err != nil {
					t.Fatal(err)
				}
				if prepare != nil {
					prepare(t, pool)
				}
			})}
			a.ann = a.Token(nil)
			var made []struct {
				Org       string `json:"org_id"`
				Workspace string `json:"workspace_id"`
			}
			r := a.Do("POST", a.Front+"/rpc/create_org", a.ann, `{"name":"Acme"}`, "Content-Profile", accessSchema)
			if err := json.Unmarshal([]byte(r.Body), &made); err != nil || len(made) != 1 {
				t.Fatal("create_org: ", r)
			}
			a.org, a.ws = made[0].Org, made[0].Workspace
			f(t, a)
		})
	}
}

type app struct {
	*apitest.Bench
	t            *testing.T
	org, ws, ann string // ann is a token
}

// want sends a request in the workspace, whose answer must have this status and
// hold each part.
func (a *app) want(what, token, method, path, body string, status int, parts []string, headers ...string) apitest.Answer {
	a.t.Helper()
	r := a.Do(method, a.Front+path, token, body, append(headers, "X-Workspace-Id", a.ws)...)
	if len(parts) == 0 {
		parts = []string{""}
	}
	for _, part := range parts {
		wantAnswer(a.t, what, r, status, part)
	}
	return r
}

// add makes a row and returns its id.
func (a *app) add(token, table, body string) string {
	a.t.Helper()
	r := a.want("add to "+table, token, "POST", "/"+table+"?select=id", body, 201, nil, "Prefer", "return=representation")
	parts := strings.Split(r.Body, `"`)
	if len(parts) != 5 {
		a.t.Fatal(r)
	}
	return parts[3]
}

// join takes a person into the workspace with a role, and returns a token.
func (a *app) join(who, role string) string {
	a.t.Helper()
	for _, p := range [][2]string{{"org_members", `{"org_id":"` + a.org + `","user_id":"` + who + `","role":"member"}`}, {"members", `{"workspace_id":"` + a.ws + `","user_id":"` + who + `","roles":["` + role + `"]}`}} {
		wantAnswer(a.t, p[0], a.Do("POST", a.Front+"/"+p[0], a.ann, p[1], "Content-Profile", accessSchema), 201, "")
	}
	return a.Token(map[string]any{"sub": who})
}

// refused is an error of a rule on a status, as people get it, with all of its
// details.
func refused(message, details string) []string {
	return []string{`"message":"` + message + `"`, `"details":"` + strings.ReplaceAll(details, `"`, `\"`) + `"`}
}

func TestHTTPStatus(t *testing.T) {
	t.Run("expenses", func(t *testing.T) {
		raw, roles := bundletest.App("expenses")
		onApp(t, raw, roles, nil, func(t *testing.T, a *app) {
			sam := a.join("sam", "member")
			const spent = `{"title":"%s","spent_on":"2026-01-01","amount_cents":700}`
			sent, draft := a.add(sam, "expenses_expense", fmt.Sprintf(spent, "sent")), a.add(sam, "expenses_expense", fmt.Sprintf(spent, "draft"))
			anns := a.add(a.ann, "expenses_expense", fmt.Sprintf(spent, "ann's"))
			at := func(id string) string { return "/expenses_expense?id=eq." + id }
			decide := func(id string, amount int) string {
				return fmt.Sprintf(`{"expense_id":"%s","decision":"approved","amount_cents":%d}`, id, amount)
			}
			const submit = `{"status":"submitted"}`

			a.want("submit", sam, "PATCH", at(sent), submit, 204, nil)
			a.want("a change of what is submitted", sam, "PATCH", at(sent), `{"title":"x"}`, 409, refused("wrong_status", `expenses:expense: "status" is "submitted", and "change" of expenses:expense allows only "draft"`))
			a.want("approving by hand", sam, "PATCH", at(sent), `{"status":"approved"}`, 409, refused("wrong_move", `expenses:expense: "status" is "submitted", and "moves" of expenses:expense allows only "draft"`))
			none := a.want("a decision without the right", sam, "POST", "/expenses_decision", decide(sent, 700), 403, []string{`"message":"not_allowed"`})
			if strings.Contains(none.Body, "submitted") {
				t.Error("tells the status: ", none)
			}
			a.want("a decision on a draft", a.ann, "POST", "/expenses_decision", decide(draft, 700), 409, refused("wrong_status", `expenses:expense: "status" is "draft", and "add" of expenses:decision allows only "submitted"`))
			a.want("another amount", a.ann, "POST", "/expenses_decision", decide(sent, 600), 409, refused("changed_meanwhile", `expenses:decision: "amount_cents" is not what "amount_cents" of expenses:expense is now`))
			a.want("submit ann's", a.ann, "PATCH", at(anns), submit, 204, nil)
			a.want("one's own", a.ann, "POST", "/expenses_decision", decide(anns, 700), 403, refused("not_your_own", `expenses:expense: "created_by" is yourself, and "add" of expenses:decision allows only "others"`))
			a.want("a payment before the decision", a.ann, "POST", "/expenses_payment", `{"expense_id":"`+sent+`","paid_on":"2026-01-02"}`, 409, refused("wrong_status", `expenses:expense: "status" is "submitted", and "add" of expenses:payment allows only "approved"`))

			a.want("the decision", a.ann, "POST", "/expenses_decision", decide(sent, 700), 201, nil)
			a.want("the expense follows", sam, "GET", at(sent)+"&select=status", "", 200, []string{`[{"status":"approved"}]`})
			a.want("a second decision", a.ann, "POST", "/expenses_decision", decide(sent, 700), 409, refused("wrong_status", `expenses:expense: "status" is "approved", and "add" of expenses:decision allows only "submitted"`))
			a.want("deleting a decision", a.ann, "DELETE", "/expenses_decision?expense_id=eq."+sent, "", 403, []string{"42501"})
			a.want("the payment", a.ann, "POST", "/expenses_payment", `{"expense_id":"`+sent+`","paid_on":"2026-01-02"}`, 201, nil)

			// Two of sam's, one of them locked.
			a.want("many", sam, "PATCH", "/expenses_expense?title=neq.x", `{"comment":"x"}`, 409, refused("wrong_status", `expenses:expense: "status" is "approved", and "change" of expenses:expense allows only "draft"`))
			a.want("none changed", sam, "GET", "/expenses_expense?comment=not.is.null", "", 200, []string{"[]"})
			a.want("the draft alone", sam, "PATCH", at(draft), `{"comment":"x"}`, 204, nil)

			rows, err := a.Pool.Query(t.Context(), `SELECT DISTINCT proname::text FROM pg_proc WHERE pronamespace = 'scalars_rules'::regnamespace`)
			if err != nil {
				t.Fatal(err)
			}
			names, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil || len(names) == 0 {
				t.Fatalf("functions of the rules: %q, %v", names, err)
			}
			for _, n := range names {
				a.want("the function "+n, a.ann, "POST", "/rpc/"+n, "{}", 404, nil)
				a.want("by its schema", a.ann, "POST", "/rpc/"+n, "{}", 406, nil, "Content-Profile", "scalars_rules")
			}
		})
	})

	t.Run("inspections", func(t *testing.T) {
		plain, _ := bundletest.App("inspections")
		roles := []byte(`{"format":"scalars-roles/1","roles":{"own":{"*":{"read":"all","add":"all","change":"own"}}}}`)
		// A unique title besides, as an upsert needs something to find a row by
		// that the API may write.
		var b struct {
			Revisions []struct{ Up, Down json.RawMessage }
		}
		if err := json.Unmarshal(plain, &b); err != nil {
			t.Fatal(err)
		}
		const unique = `[{"kind":"set_db","target":{"level":"model","domain":"inspections","model":"inspection"},"key":"unique","%s":["title"]}]`
		raw := bundletest.Make("inspections", [2]string{string(b.Revisions[0].Up), string(b.Revisions[0].Down)}, [2]string{fmt.Sprintf(unique, "to"), fmt.Sprintf(unique, "from")})
		prepare := func(t *testing.T, pool *pgxpool.Pool) {
			// PostgREST asks for READ COMMITTED itself, whatever the database's
			// default is; only a function can say otherwise.
			for _, sql := range []string{
				`CREATE FUNCTION public.finish_strictly(inspection uuid) RETURNS void LANGUAGE sql SET default_transaction_isolation = 'serializable'
					AS $$ UPDATE public.inspections_inspection SET status = 'finished' WHERE id = inspection $$`,
				`GRANT EXECUTE ON FUNCTION public.finish_strictly TO ` + at.User,
				`DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation = ''serializable''', current_database()); END $$`,
			} {
				if _, err := pool.Exec(context.Background(), sql); err != nil {
					t.Fatal(err)
				}
			}
		}
		onApp(t, raw, roles, prepare, func(t *testing.T, a *app) {
			const finish = `{"status":"finished"}`
			old := a.add(a.ann, "inspections_template", `{"name":"old","archived":true}`)
			a.want("an archived template", a.ann, "POST", "/inspections_inspection", `{"title":"x","template_id":"`+old+`"}`, 409, refused("wrong_status", `inspections:template: "archived" is "true", and "add" of inspections:inspection allows only "false"`))
			id := a.add(a.ann, "inspections_inspection", `{"title":"one"}`)
			this, answer := "/inspections_inspection?id=eq."+id, `{"inspection_id":"`+id+`","question":"ok?"}`
			a.add(a.ann, "inspections_answer", answer)
			a.want("too early", a.ann, "PATCH", this, finish, 409, refused("not_ready", `inspections:inspection: "status" is "draft", and "finished" needs "result" of every inspections:answer below to be one of "ok", "problem", "not_applicable"`))
			a.want("the answer", a.ann, "PATCH", "/inspections_answer?inspection_id=eq."+id, `{"result":"ok"}`, 204, nil)
			a.want("at another level", a.ann, "POST", "/rpc/finish_strictly", `{"inspection":"`+id+`"}`, 500, refused("needs_read_committed", `inspections:inspection: "status" can become "finished" only in a transaction that is READ COMMITTED`))
			a.want("finish", a.ann, "PATCH", this, finish, 204, nil)
			a.want("since when", a.ann, "GET", this+"&finished_at=not.is.null&select=status", "", 200, []string{`[{"status":"finished"}]`})
			locked := func(key, of string) []string {
				return refused("wrong_status", `inspections:inspection: "status" is "finished", and "`+key+`" of inspections:`+of+` allows only "draft"`)
			}
			a.want("a change", a.ann, "PATCH", this, `{"place":"x"}`, 409, locked("change", "inspection"))
			a.want("one more answer", a.ann, "POST", "/inspections_answer", answer, 409, locked("add", "answer"))
			a.want("another answer", a.ann, "PATCH", "/inspections_answer?inspection_id=eq."+id, `{"result":"problem"}`, 409, locked("change", "answer"))

			a.add(a.ann, "inspections_inspection", `{"title":"two"}`)
			upsert := func(what, token, title, more string, status int, parts ...string) {
				t.Helper()
				a.want(what, token, "POST", "/inspections_inspection?on_conflict=workspace_id,title", `{"title":"`+title+`","place":"there"`+more+`}`, status, parts, "Prefer", "resolution=merge-duplicates")
			}
			upsert("an upsert into a draft", a.ann, "two", "", 200)
			upsert("an upsert into a finished one", a.ann, "one", "", 409, locked("change", "inspection")...)
			// Every field of the body is written in both cases, so each needs both rights.
			const once = `,"template_id":null`
			upsert("a field that is given once", a.ann, "two", once, 403, "42501")
			upsert("the same with a new row", a.ann, "three", once, 403, "42501")
			// Ann's rows aren't sam's to change: PATCH passes them by, an upsert fails,
			// and doesn't say that one of them is locked.
			sam := a.join("sam", "own")
			a.want("a PATCH of somebody else's", sam, "PATCH", "/inspections_inspection?title=in.(one,two)", `{"place":"sam's"}`, 204, nil)
			for _, title := range []string{"one", "two"} {
				upsert("an upsert into somebody else's "+title, sam, title, "", 403, "42501", "row-level security")
			}
			upsert("sam's own, new", sam, "sam's", "", 201)
			upsert("sam's own, there", sam, "sam's", "", 200)
			a.want("which changed", a.ann, "GET", "/inspections_inspection?place=eq.there&title=neq.sam's&select=title", "", 200, []string{`[{"title":"two"}]`})
		})
	})
}

// The first values of a real app, seen through its API.
func TestHTTPDefaults(t *testing.T) {
	raw, roles := bundletest.App("tickets")
	onApp(t, raw, roles, nil, func(t *testing.T, a *app) {
		columns := ""
		post := func(what, body string, status int, part string, headers ...string) {
			t.Helper()
			a.want(what, a.ann, "POST", "/tickets_ticket?select=title,priority,status"+columns, body, status, []string{part}, headers...)
		}
		const give, fill = "return=representation", "return=representation, missing=default"
		post("left out", `{"title":"a"}`, 201, `[{"title":"a","priority":"normal","status":"open"}]`, "Prefer", give)
		post("given", `{"title":"a","priority":"low"}`, 201, `"priority":"low"`, "Prefer", give)
		post("given too early", `{"title":"a","status":"solved"}`, 403, "42501", "Prefer", give)
		post("never given", `{"title":"a","created_at":"2020-01-01T00:00:00Z"}`, 403, "42501", "Prefer", give)
		const two = `[{"title":"a","priority":"low"},{"title":"b"}]`
		post("two at once, without naming the columns", two, 400, "All object keys must match", "Prefer", fill)
		columns = "&columns=title,priority"
		post("two at once", two, 201, `{"title":"b","priority":"normal","status":"open"}`, "Prefer", fill)
		post("two at once, without asking for defaults", two, 400, "23502", "Prefer", give)
	})
}

// What people get for a file that is still attached, and for a row of somebody
// else that only its author may change: the owner of the workspace too.
func TestHTTPKeptAndOwn(t *testing.T) {
	const domain = `"name":"d","contents":{"file":{"name":"string"},"expense":{"$db":{"change":{"created_by":"own"},"delete":{"created_by":"own"}},"title":"string",
		"receipts":{"type":"link","to":"file","many":true,"$db":{"on_delete":"restrict"}}}}`
	const project = `{"kind":"set_db","target":{"level":"project"},"key":"access","%[1]s":"workspace"},{"kind":"set_db","target":{"level":"project"},"key":"id_default","%[1]s":"uuidv7"}`
	raw := bundletest.Make("kept", [2]string{"[" + fmt.Sprintf(project, "to") + `,{"kind":"add_domain",` + domain + `}]`, `[{"kind":"remove_domain",` + domain + `},` + fmt.Sprintf(project, "from") + "]"})
	onApp(t, raw, []byte(`{"format":"scalars-roles/1","roles":{"admin":{"*":"full"}}}`), nil, func(t *testing.T, a *app) {
		give := []string{"Prefer", "return=representation"}
		sam := a.join("sam", "admin")
		file, expense := a.add(sam, "d_file", `{"name":"a"}`), a.add(sam, "d_expense", `{"title":"sam's"}`)
		a.want("attach", sam, "POST", "/d_expense_receipts", `{"expense_id":"`+expense+`","file_id":"`+file+`"}`, 201, nil)
		a.want("delete an attached file", sam, "DELETE", "/d_file?id=eq."+file, "", 409, []string{"23503"})

		one := "/d_expense?id=eq." + expense
		a.want("the owner reads it", a.ann, "GET", one, "", 200, []string{"sam's"})
		a.want("the owner changes it", a.ann, "PATCH", one, `{"title":"x"}`, 200, []string{"[]"}, give...)
		a.want("the owner takes the file off", a.ann, "DELETE", "/d_expense_receipts?expense_id=eq."+expense, "", 200, []string{"[]"}, give...)
		a.want("the owner deletes it", a.ann, "DELETE", one, "", 200, []string{"[]"}, give...)
		a.want("the author changes it", sam, "PATCH", one, `{"title":"new"}`, 200, []string{`"title":"new"`}, give...)

		a.want("take it off", sam, "DELETE", "/d_expense_receipts?expense_id=eq."+expense, "", 200, []string{file}, give...)
		a.want("delete the file", sam, "DELETE", "/d_file?id=eq."+file, "", 200, []string{file}, give...)
		a.want("the author deletes it", sam, "DELETE", one, "", 200, []string{expense}, give...)
	})
}

// Files that are seen through what they are attached to, and only what one sees
// can be attached.
func TestHTTPLinked(t *testing.T) {
	const domain = `"name":"d","contents":{"file":{"name":"string"},"ticket":{"title":"string","files":{"type":"link","to":"file","many":true},"cover":{"type":"link","to":"file","nullable":true}}}`
	const project = `{"kind":"set_db","target":{"level":"project"},"key":"access","%[1]s":"workspace"},{"kind":"set_db","target":{"level":"project"},"key":"id_default","%[1]s":"uuidv7"}`
	raw := bundletest.Make("linked", [2]string{"[" + fmt.Sprintf(project, "to") + `,{"kind":"add_domain",` + domain + `}]`, `[{"kind":"remove_domain",` + domain + `},` + fmt.Sprintf(project, "from") + "]"})
	roles := `{"format":"scalars-roles/1","roles":{"admin":{"*":"full"},"viewer":{"*":"read","d:file":{"read":"linked"}},
		"asker":{"d:ticket":{"read":"own","add":"all","change":"own"},"d:file":{"read":"linked","add":"all"}}}}`
	onApp(t, raw, []byte(roles), nil, func(t *testing.T, a *app) {
		give := []string{"Prefer", "return=representation"}
		sam, vic, ask := a.join("sam", "admin"), a.join("vic", "viewer"), a.join("ask", "asker")
		loose, file, other := a.add(sam, "d_file", `{"name":"loose"}`), a.add(sam, "d_file", `{"name":"attached"}`), a.add(sam, "d_ticket", `{"title":"sam's"}`)
		a.want("nothing is attached", vic, "GET", "/d_file", "", 200, []string{"[]"})
		attach := func(what, who, ticket, file string, status int, parts ...string) {
			t.Helper()
			a.want(what, who, "POST", "/d_ticket_files", `{"ticket_id":"`+ticket+`","file_id":"`+file+`"}`, status, parts)
		}
		attach("sam attaches one", sam, other, file, 201)
		a.want("a viewer sees it", vic, "GET", "/d_file?select=name", "", 200, []string{`[{"name":"attached"}]`})
		a.want("and with its ticket", vic, "GET", "/d_ticket?select=title,d_ticket_files(file:d_file(name))", "", 200, []string{`"file": {"name": "attached"}`})
		a.want("not the other, by its id", vic, "GET", "/d_file?id=eq."+loose, "", 200, []string{"[]"})
		a.want("who asked sees nothing of it", ask, "GET", "/d_file", "", 200, []string{"[]"})

		mine := a.add(ask, "d_ticket", `{"title":"ask's"}`)
		const say = `new row violates row-level security policy`
		attach("a file they don't see", ask, mine, loose, 403, "42501", say)
		attach("one that is somebody else's", ask, mine, file, 403, "42501", say)
		attach("one that isn't there", ask, mine, mine, 403, "42501", say)
		a.want("as a cover", ask, "PATCH", "/d_ticket?id=eq."+mine, `{"cover_id":"`+loose+`"}`, 403, []string{"42501", say})
		a.want("still nothing", ask, "GET", "/d_file", "", 200, []string{"[]"})
		upload := a.add(ask, "d_file", `{"name":"upload"}`)
		attach("their own", ask, mine, upload, 201)
		attach("sam answers with one", sam, mine, loose, 201)
		a.want("which they see", ask, "GET", "/d_file?select=name&order=name", "", 200, []string{`[{"name":"loose"},`, `{"name":"upload"}]`})
		a.want("sam takes it off", sam, "DELETE", "/d_ticket_files?file_id=eq."+loose, "", 200, []string{loose}, give...)
		a.want("and it is gone", ask, "GET", "/d_file?select=name", "", 200, []string{`[{"name":"upload"}]`})
	})
}

// Saving over somebody else, as docs/access.md says to prevent it: the time goes
// back as the text that was read.
func TestHTTPLastChange(t *testing.T) {
	const add = `[{"kind":"set_db","target":{"level":"project"},"key":"access","to":"workspace"},{"kind":"set_db","target":{"level":"project"},"key":"id_default","to":"uuidv7"},{"kind":"add_domain","name":"wiki","contents":%s}]`
	const drop = `[{"kind":"remove_domain","name":"wiki","contents":%s},{"kind":"set_db","target":{"level":"project"},"key":"id_default","from":"uuidv7"},{"kind":"set_db","target":{"level":"project"},"key":"access","from":"workspace"}]`
	const page = `{"page":{"title":"string",
		"updated_at":{"type":"date_time","$db":{"set":"never","last_change":["title"]}},
		"updated_by":{"type":"string","nullable":true,"$db":{"set":"never","last_change":["title"]}}}}`
	raw := bundletest.Make("wiki", [2]string{fmt.Sprintf(add, page), fmt.Sprintf(drop, page)})
	roles := []byte(`{"format":"scalars-roles/1","roles":{"writer":{"*":"full"}}}`)
	onApp(t, raw, roles, nil, func(t *testing.T, a *app) {
		sam := a.join("sam", "writer")
		id := a.add(a.ann, "wiki_page", `{"title":"first"}`)
		read := func(token string) (at, by string) {
			got := a.want("reading", token, "GET", "/wiki_page?select=updated_at,updated_by&id=eq."+id, "", 200, nil)
			var rows []map[string]string
			if err := json.Unmarshal([]byte(got.Body), &rows); err != nil || len(rows) != 1 {
				t.Fatalf("%s: %v", got.Body, err)
			}
			return rows[0]["updated_at"], rows[0]["updated_by"]
		}
		was, by := read(sam)
		if !strings.Contains(was, "+") {
			t.Fatalf("a time without a +, which this is about: %s", was)
		}
		save := func(at string) string {
			return "/wiki_page?id=eq." + id + "&updated_at=eq." + strings.ReplaceAll(at, "+", "%2B")
		}
		back := []string{"Prefer", "return=representation"}
		a.want("the first to save", sam, "PATCH", save(was), `{"title":"sam's"}`, 200, []string{`"title":"sam's"`}, back...)
		if got := a.want("the second", a.ann, "PATCH", save(was), `{"title":"ann's"}`, 200, nil, back...); strings.TrimSpace(got.Body) != "[]" {
			t.Errorf("the second saved: %s", got.Body)
		}
		now, who := read(a.ann)
		if now == was || who == by || who == "" {
			t.Errorf("after sam: %s by %s, before %s by %s", now, who, was, by)
		}
		a.want("after reading again", a.ann, "PATCH", save(now), `{"title":"ann's"}`, 200, []string{`"title":"ann's"`}, back...)
		a.want("writing the person", sam, "PATCH", "/wiki_page?id=eq."+id, `{"updated_by":"ann"}`, 403, []string{"42501"})
	})
}

// Fields that depend on another: PostgREST judges a request as one change.
func TestHTTPDepends(t *testing.T) {
	const domain = `"name":"d","contents":{"deal":{"$db":{"unique":["title"]},"title":"string","status":{"type":"enum","values":["open","won","lost"],"$db":{"default":"open"}},
		"lost_reason":{"type":"text","nullable":true,"blank":false,"$db":{"required_when":{"status":["lost"]},"only_when":{"status":["lost"]}}}}}`
	const project = `{"kind":"set_db","target":{"level":"project"},"key":"access","%[1]s":"workspace"},{"kind":"set_db","target":{"level":"project"},"key":"id_default","%[1]s":"uuidv7"}`
	raw := bundletest.Make("deals", [2]string{"[" + fmt.Sprintf(project, "to") + `,{"kind":"add_domain",` + domain + `}]`, `[{"kind":"remove_domain",` + domain + `},` + fmt.Sprintf(project, "from") + "]"})
	onApp(t, raw, []byte(`{"format":"scalars-roles/1","roles":{"seller":{"*":"full"}}}`), nil, func(t *testing.T, a *app) {
		give := []string{"Prefer", "return=representation"}
		no := []string{"23514", "d_deal_lost_reason_depends"}
		sam := a.join("sam", "seller")
		one := "/d_deal?id=eq." + a.add(sam, "d_deal", `{"title":"one"}`)
		a.want("lost without a reason", sam, "PATCH", one, `{"status":"lost"}`, 400, no)
		a.want("a reason while it is open", sam, "PATCH", one, `{"lost_reason":"price"}`, 400, no)
		a.want("a reason of spaces", sam, "PATCH", one, `{"status":"lost","lost_reason":"  "}`, 400, []string{"23514", "d_deal_lost_reason_check"})
		a.want("both", sam, "PATCH", one, `{"status":"lost","lost_reason":"price"}`, 200, []string{`"lost_reason":"price"`}, give...)
		a.want("open again with its reason", sam, "PATCH", one, `{"status":"open"}`, 400, no)
		a.want("without it", sam, "PATCH", one, `{"status":"open","lost_reason":null}`, 200, []string{`"lost_reason":null`}, give...)
		a.want("a new one, lost", sam, "POST", "/d_deal", `{"title":"two","status":"lost"}`, 400, no)
		merge := []string{"Prefer", "resolution=merge-duplicates,return=representation"}
		a.want("an upsert with both", sam, "POST", "/d_deal?on_conflict=workspace_id,title", `{"title":"one","status":"lost","lost_reason":"price"}`, 200, []string{`"status":"lost"`}, merge...)
		a.want("one without the reason that is there", sam, "POST", "/d_deal?on_conflict=workspace_id,title", `{"title":"one","status":"lost"}`, 400, no, merge...)
	})
}

// What the OpenAPI file for tables says is what goes in and comes out.
func TestHTTPOpenAPI(t *testing.T) {
	raw, roles := bundletest.App("expenses")
	doc, err := scalarsdb.OpenAPI(raw, scalarsdb.OpenAPIOptions{For: scalarsdb.ForTables})
	if err != nil {
		t.Fatal(err)
	}
	fits := func(t *testing.T, name, value string) error {
		t.Helper()
		d, err := jsonschema.UnmarshalJSON(strings.NewReader(string(doc)))
		if err != nil {
			t.Fatal(err)
		}
		c := jsonschema.NewCompiler()
		if err := c.AddResource("doc.json", d); err != nil {
			t.Fatal(err)
		}
		s, err := c.Compile("doc.json#/components/schemas/" + name)
		if err != nil {
			t.Fatal(err)
		}
		v, err := jsonschema.UnmarshalJSON(strings.NewReader(value))
		if err != nil {
			t.Fatal(err)
		}
		if list, ok := v.([]any); ok && len(list) == 1 {
			v = list[0]
		}
		return s.Validate(v)
	}
	onApp(t, raw, roles, nil, func(t *testing.T, a *app) {
		sam := a.join("sam", "member")
		send := func(what, token, method, path, shape, body string, status int, row string) string {
			t.Helper()
			if err := fits(t, shape, body); (err == nil) != (status < 300) {
				t.Errorf("%s: the answer is %d, but the file says %v", what, status, err)
			}
			got := a.want(what, token, method, path, body, status, nil, "Prefer", "return=representation")
			if status >= 300 {
				return ""
			}
			if err := fits(t, row, got.Body); err != nil {
				t.Errorf("%s: %s isn't a %s: %v", what, got, row, err)
			}
			var made []struct{ ID string }
			if err := json.Unmarshal([]byte(got.Body), &made); err != nil || len(made) != 1 {
				t.Fatal(what, got)
			}
			return made[0].ID
		}
		const table, create = "/expenses_expense", "ExpensesExpenseCreate"
		id := send("an expense", sam, "POST", table, create, `{"title":"Taxi","spent_on":"2026-01-01","amount_cents":700}`, 201, "ExpensesExpense")
		send("with a status", sam, "POST", table, create, `{"title":"Taxi","spent_on":"2026-01-01","amount_cents":700,"status":"approved"}`, 403, "")
		send("without an amount", sam, "POST", table, create, `{"title":"Taxi","spent_on":"2026-01-01"}`, 400, "")
		send("submit", sam, "PATCH", table+"?id=eq."+id, "ExpensesExpenseUpdate", `{"status":"submitted"}`, 200, "ExpensesExpense")
		send("a decision", a.ann, "POST", "/expenses_decision", "ExpensesDecisionCreate", `{"expense_id":"`+id+`","decision":"approved","amount_cents":700}`, 201, "ExpensesDecision")
	})
}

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
	"github.com/jackc/pgx/v5/pgxpool"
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

// The first values of a real app, seen through its API.
func TestHTTPDefaults(t *testing.T) {
	raw, roles := bundletest.App("tickets")
	for name, server := range map[string]string{"pg16": "SCALARS_DB_TEST_URL", "pg18": "SCALARS_DB_TEST_URL_18"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := apitest.New(t, server, nil, func(pool *pgxpool.Pool) {
				job := httpJob(1)
				job.Bundle = raw
				if _, err := scalarsdb.Run(context.Background(), job, pool); err != nil {
					t.Fatal(err)
				}
				if _, err := scalarsdb.ApplyRoles(context.Background(), roles, false, pool); err != nil {
					t.Fatal(err)
				}
			})
			ann := a.Token(nil)
			var made []struct {
				Workspace string `json:"workspace_id"`
			}
			r := a.Do("POST", a.Front+"/rpc/create_org", ann, `{"name":"Acme"}`, "Content-Profile", accessSchema)
			if err := json.Unmarshal([]byte(r.Body), &made); err != nil || len(made) != 1 {
				t.Fatal("create_org: ", r)
			}
			columns := ""
			post := func(what, body string, status int, part string, headers ...string) {
				t.Helper()
				wantAnswer(t, what, a.Do("POST", a.Front+"/tickets_ticket?select=title,priority,status"+columns, ann, body, append(headers, "X-Workspace-Id", made[0].Workspace)...), status, part)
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
}

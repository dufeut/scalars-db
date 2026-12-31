package main

import (
	"bytes"
	"encoding/json"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
)

const sample = "../../contract/examples/shop-v2-v4.migrations.json"

func exec(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = run(args, &out, &errb, func(string) string { return "" })
	return code, out.String(), errb.String()
}

func TestCheckCommand(t *testing.T) {
	code, out, errs := exec(t, "check", sample)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if strings.TrimSpace(out) != "ok" {
		t.Fatalf("stdout %q", out)
	}
}

func TestErrorFormat(t *testing.T) {
	raw, err := os.ReadFile(sample)
	if err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(string(raw), `"message": "`, `"message": "tampered `, 1)
	if bad == string(raw) {
		t.Fatal("sample has no message to tamper with")
	}
	path := filepath.Join(t.TempDir(), "bad.migrations.json")
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errs := exec(t, "check", path)
	if code != 1 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if !strings.HasPrefix(errs, "error[checksum_mismatch]:") {
		t.Fatalf("stderr %q", errs)
	}
	if !strings.Contains(errs, "--> revision ") {
		t.Fatalf("no revision line: %q", errs)
	}
}

func TestPlanJSON(t *testing.T) {
	code, out, errs := exec(t, "plan", "--json", "../../contract/examples/shop-v0-v4.migrations.json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	var res struct {
		Revisions []map[string]any `json:"revisions"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if len(res.Revisions) != 4 {
		t.Fatalf("%d revisions", len(res.Revisions))
	}
	for _, r := range res.Revisions {
		if _, ok := r["duration_ms"].(float64); !ok {
			t.Fatalf("duration_ms is not a number: %v", r)
		}
		for _, k := range []string{"version", "revision", "name", "state", "sql"} {
			if _, ok := r[k]; !ok {
				t.Fatalf("missing %q: %v", k, r)
			}
		}
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"nope"},
		{"check"},
		{"status", sample},                     // no database
		{"apply", sample},                      // no database
		{"rollback", sample},                   // no database, no --to
		{"rollback", "--db", "x", sample},      // no --to
		{"plan-rollback", "--to", "0", sample}, // no database
		{"plan-rollback", "--db", "x", sample}, // no --to
		{"check", "--bogus", sample},
	} {
		if code, _, errs := exec(t, args...); code != 2 && !(len(args) == 0 && code == 0) {
			t.Errorf("%v: exit %d (%s)", args, code, errs)
		}
	}
}

func TestMissingFile(t *testing.T) {
	code, _, errs := exec(t, "check", "no-such-file.json")
	if code != 1 || !strings.HasPrefix(errs, "error: ") {
		t.Fatalf("exit %d: %q", code, errs)
	}
}

func TestHelpHidesDSN(t *testing.T) {
	env := func(k string) string {
		if k == "SCALARS_DB_URL" {
			return "postgres://u:SECRET@h/db"
		}
		return ""
	}
	for _, args := range [][]string{{"apply", "--help"}, {"--help"}} {
		var out, errb bytes.Buffer
		run(args, &out, &errb, env)
		if strings.Contains(out.String()+errb.String(), "SECRET") {
			t.Errorf("%v echoes the DSN", args)
		}
	}
}

func TestPlanMarksDestructive(t *testing.T) {
	code, out, errs := exec(t, "plan", "../../contract/examples/shop-v0-v4.migrations.json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if !strings.Contains(out, "-- revision 3 drop_status_add_note (destructive)\n") {
		t.Errorf("revision 3 not marked:\n%s", out)
	}
	if !strings.Contains(out, "-- revision 1 create_shop\n") {
		t.Errorf("revision 1 marked or missing:\n%s", out)
	}
}

func TestRewriteText(t *testing.T) {
	for want, x := range map[string]scalarsdb.Rewrite{
		`rewrites table "a" for column "b"; its reads and writes wait meanwhile`:                      {Table: `"a"`, Column: `"b"`, Rows: scalarsdb.UnknownRows},
		`rewrites table "a" (10000 rows) for column "b c"; its reads and writes wait meanwhile`:       {Table: `"a"`, Column: "\"b\nc\"", Rows: 10000},
		`rewrites table "a" (about 1000000 rows) for column "b"; its reads and writes wait meanwhile`: {Table: `"a"`, Column: `"b"`, Rows: 1000000, Estimated: true},
	} {
		if got := rewriteText(x); got != want {
			t.Errorf("want %s, got %s", want, got)
		}
	}
}

// Only a table that is large, or may be, is worth a warning.
func TestPlanWarnsOfRewrites(t *testing.T) {
	for rows, warns := range map[int64]bool{scalarsdb.UnknownRows: true, 0: false, 9999: false, 10000: true} {
		var out bytes.Buffer
		printResult(&out, &scalarsdb.Result{Action: scalarsdb.Plan, Revisions: []scalarsdb.RevisionResult{
			{Version: 1, SQL: "SELECT 1;", Rewrites: []scalarsdb.Rewrite{{Table: `"a"`, Column: `"b"`, Rows: rows}}}}})
		if got := strings.Contains(out.String(), "\n-- rewrites table"); got != warns {
			t.Errorf("%d rows: warns %t, want %t", rows, got, warns)
		}
	}
}

func TestAPIRoles(t *testing.T) {
	none := func(string) string { return "" }
	var out, errOut strings.Builder
	if code := run([]string{"api-roles", "--user-role", `app"user`, "--owner", "app_owner"}, &out, &errOut, none); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	for _, part := range []string{`CREATE ROLE "app""user" NOLOGIN`, `FOR ROLE "app_owner" REVOKE EXECUTE`} {
		if !strings.Contains(out.String(), part) {
			t.Errorf("no %q in:\n%s", part, out.String())
		}
	}
	if code := run([]string{"api-roles", "--user-role", "x"}, &out, &errOut, none); code != 2 {
		t.Errorf("without an owner: exit %d", code)
	}
	out.Reset()
	if code := run([]string{"api-roles", "--user-role", "x", "--owner", "o", "--issuer", "https://id.test"}, &out, &errOut, none); code != 0 || !strings.Contains(out.String(), `CREATE ROLE "https://id.test" NOLOGIN`) || !strings.Contains(out.String(), `GRANT "x", "x_anon", "https://id.test" TO "x_login"`) || !strings.Contains(out.String(), `REVOKE CONNECT ON DATABASE`) {
		t.Errorf("with an issuer: exit %d\n%s", code, out.String())
	}
	// Postgres would cut a longer name, and another issuer's could then be the same.
	for _, long := range [][]string{{"--user-role", "x", "--issuer", "https://" + strings.Repeat("a", 56)}, {"--user-role", strings.Repeat("a", 58)}} {
		out.Reset()
		errOut.Reset()
		if code := run(append([]string{"api-roles", "--owner", "o"}, long...), &out, &errOut, none); code == 0 || out.Len() > 0 || !strings.Contains(errOut.String(), "63") {
			t.Errorf("%v: exit %d, %q, %q", long, code, out.String(), errOut.String())
		}
	}
}

func TestAttackNeedsRoles(t *testing.T) {
	var out, errOut strings.Builder
	if code := run([]string{"attack", "x.json", "--db", "postgres://x"}, &out, &errOut, func(string) string { return "" }); code != 2 || !strings.Contains(errOut.String(), "--roles") {
		t.Errorf("exit %d: %s", code, errOut.String())
	}
}

func TestFront(t *testing.T) {
	const ws = "01980000-0000-7000-8000-00000000000a"
	const token = "e30.eyJzdWIiOiJhbm4iLCJhdWQiOiJhcHAifQ.c2ln" // {"sub":"ann","aud":"app"}
	open := false                                               // lets everybody in
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ids := r.Header.Values("X-Workspace-Id")
		switch {
		case !open && r.Header.Get("Authorization") != "Bearer "+token:
			w.WriteHeader(401)
		case len(ids) != 1 || len(ids[0]) != len(ws):
			w.WriteHeader(400)
		case ids[0] != ws:
			w.WriteHeader(403)
		default:
			_, _ = io.WriteString(w, `[{"id":1}]`)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	file := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	none := func(string) string { return "" }
	var out, errOut strings.Builder
	call := func(env func(string) string, args ...string) int {
		out.Reset()
		errOut.Reset()
		return run(append([]string{"front"}, args...), &out, &errOut, env)
	}
	tokenFile := file("token", token+"\n")

	if code := call(none, srv.URL, "--token-file", tokenFile, "--workspace", ws); code != 0 || !strings.Contains(out.String(), "7 not tried") {
		t.Errorf("exit %d\n%s%s", code, out.String(), errOut.String())
	}
	env := func(k string) string { return map[string]string{"SCALARS_FRONT_TOKEN": token}[k] }
	tokens := file("tokens.json", `{"format":"scalars-front/1","tokens":{"expired":"e30.eyJzdWIiOiJhbm4iLCJhdWQiOiJhcHAiLCJleHAiOjV9.c2ln"}}`) // the same with "exp":5
	if code := call(env, srv.URL, "--workspace", ws, "--tokens", tokens, "--json"); code != 0 || !json.Valid([]byte(out.String())) || !strings.Contains(out.String(), `"state": "not_tried"`) {
		t.Errorf("exit %d\n%s%s", code, out.String(), errOut.String())
	}
	open = true
	if code := call(env, srv.URL, "--workspace", ws); code != 1 || !strings.Contains(out.String(), "FAILED") || !strings.Contains(out.String(), "no token") || strings.Contains(out.String()+errOut.String(), token) {
		t.Errorf("exit %d\n%s%s", code, out.String(), errOut.String())
	}
	if code := call(env, srv.URL+"/x", "--workspace", "01980000-0000-7000-8000-00000000000b"); code != 1 || !strings.Contains(errOut.String(), "front_needs_an_answer") {
		t.Errorf("exit %d: %s", code, errOut.String())
	}
	for _, args := range [][]string{{}, {srv.URL}, {"api.example.com", "--workspace", ws}, {srv.URL, "--workspace", ws, "--tokens", file("bad", `{}`)}} {
		if code := call(env, args...); code != 2 {
			t.Errorf("%q: exit %d: %s", args, code, errOut.String())
		}
	}
	if code := call(none, srv.URL, "--workspace", ws); code != 2 || !strings.Contains(errOut.String(), "SCALARS_FRONT_TOKEN") {
		t.Errorf("no token: exit %d: %s", code, errOut.String())
	}
}

func TestCheckWarns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.json")
	const add = `{"kind":"add_domain","name":"app","contents":{"word":{"limit":"int32"}}}`
	const set = `{"kind":"set_db","target":{"level":"project"},"key":"access"`
	raw := bundletest.Make("p", [2]string{`[` + set + `,"to":"workspace"},` + add + `]`, `[{"kind":"remove_domain"` + add[len(`{"kind":"add_domain"`):] + `,` + set + `,"from":"workspace"}]`})
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errs := exec(t, "check", path)
	if code != 0 || out != "ok\n" || !strings.HasPrefix(errs, "warning: app:word.limit: ") {
		t.Errorf("exit %d, %q, %q", code, out, errs)
	}
	code, out, _ = exec(t, "check", "--json", path)
	if code != 0 || !strings.Contains(out, `"warnings": [`) {
		t.Errorf("exit %d, %s", code, out)
	}
}

func TestOpenAPICommand(t *testing.T) {
	code, out, errs := exec(t, "openapi", sample)
	if code != 0 || !strings.HasPrefix(out, "{\n  \"openapi\": \"3.1.0\"") || errs != "" {
		t.Fatalf("exit %d, stderr %q, stdout %.80q", code, errs, out)
	}
	path := filepath.Join(t.TempDir(), "openapi.json")
	if code, printed, errs := exec(t, "openapi", sample, "--out", path); code != 0 || printed != "" {
		t.Fatalf("exit %d: %s%s", code, printed, errs)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != out {
		t.Errorf("--out writes something else: %v", err)
	}
	_, tables, _ := exec(t, "openapi", sample, "--for", "tables")
	if tables == out || tables == "" {
		t.Error("--for tables changes nothing")
	}
	if _, early, errs := exec(t, "openapi", sample, "--to", "2"); !strings.Contains(early, `"version": "2"`) {
		t.Errorf("--to 2: %s", errs)
	}
	for _, c := range []struct {
		code int
		args []string
	}{
		{2, []string{"openapi", sample, "--for", "hasura"}},
		{2, []string{"openapi"}},
		{1, []string{"openapi", "no-such-file.json"}},
		{1, []string{"openapi", sample, "--to", "9"}},
	} {
		if code, printed, errs := exec(t, c.args...); code != c.code || printed != "" || errs == "" {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", c.args, code, printed, errs)
		}
	}
}

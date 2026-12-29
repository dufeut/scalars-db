package main

import (
	"bytes"
	"encoding/json"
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
	if code := run([]string{"api-roles", "--user-role", "x", "--owner", "o", "--issuer", "https://id.test"}, &out, &errOut, none); code != 0 || !strings.Contains(out.String(), `CREATE ROLE "https://id.test" NOLOGIN`) || !strings.Contains(out.String(), `GRANT "x", "x_anon", "https://id.test" TO "x_login"`) {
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

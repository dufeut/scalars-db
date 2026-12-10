//go:build integration

package main

import (
	"net/url"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

// dbURL is the URL of pool's own database: ConnString is the URL the pool
// was parsed from, which names the server's admin database.
func dbURL(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	u, err := url.Parse(pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + pool.Config().ConnConfig.Database
	return u.String()
}

func TestApplyThroughCLI(t *testing.T) {
	pool := testdb.New(t, "SCALARS_DB_TEST_URL")
	url := dbURL(t, pool)
	bundle := "../../contract/examples/shop-v0-v4.migrations.json"

	code, out, errs := exec(t, "apply", "--db", url, "--confirm-destroy", bundle)
	if code != 0 {
		t.Fatalf("apply exit %d: %s", code, errs)
	}
	if !strings.Contains(errs, "revision 1 started") || !strings.Contains(out, "current: 4") {
		t.Fatalf("stdout %q stderr %q", out, errs)
	}
	code, out, errs = exec(t, "status", "--db", url, bundle)
	if code != 0 || !strings.Contains(out, "applied") {
		t.Fatalf("status exit %d: %q %q", code, out, errs)
	}
	code, _, errs = exec(t, "rollback", "--db", url, "--to", "0", "--confirm-destroy", bundle)
	if code != 0 {
		t.Fatalf("rollback exit %d: %s", code, errs)
	}
}

func TestPlanRollbackThroughCLI(t *testing.T) {
	pool := testdb.New(t, "SCALARS_DB_TEST_URL")
	url := dbURL(t, pool)
	bundle := "../../contract/examples/shop-v0-v4.migrations.json"

	if code, _, errs := exec(t, "apply", "--db", url, "--confirm-destroy", bundle); code != 0 {
		t.Fatalf("apply exit %d: %s", code, errs)
	}
	code, out, errs := exec(t, "plan-rollback", "--db", url, "--to", "2", bundle)
	if code != 0 {
		t.Fatalf("plan-rollback exit %d: %s", code, errs)
	}
	i4 := strings.Index(out, "-- revision 4 restore_v2 (destructive)\n")
	i3 := strings.Index(out, "-- revision 3 ")
	if i4 < 0 || i3 < i4 {
		t.Fatalf("want revision 4 (destructive) before revision 3:\n%s", out)
	}
}

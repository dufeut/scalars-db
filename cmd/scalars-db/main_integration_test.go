//go:build integration

package main

import (
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/internal/testdb"
)

func TestApplyThroughCLI(t *testing.T) {
	pool := testdb.New(t, "SCALARS_DB_TEST_URL")
	url := pool.Config().ConnString()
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
	url := pool.Config().ConnString()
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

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

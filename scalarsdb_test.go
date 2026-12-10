package scalarsdb_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/contract"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

func sample(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := contract.Examples.ReadFile("examples/" + name + ".migrations.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func codeOf(err error) scalarsdb.Code {
	var e *scalarsdb.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func goldenFile(t *testing.T, dir, file string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("internal", "sqlplan", "testdata", "golden", dir, file))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPlanWithoutDB(t *testing.T) {
	res, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.Plan, Bundle: sample(t, "shop-v0-v4")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Action != scalarsdb.Plan || len(res.Revisions) != 4 {
		t.Fatalf("want 4 planned revisions, got %+v", res)
	}
	for i, r := range res.Revisions {
		if r.Version != i+1 || r.State != "pending" {
			t.Errorf("result %d: version %d state %q", i, r.Version, r.State)
		}
		if want := goldenFile(t, "shop-v0-v4", r.Revision+".up.sql"); r.SQL+"\n" != want {
			t.Errorf("revision %s: SQL differs from the golden file:\n--- want\n%s\n--- got\n%s", r.Revision, want, r.SQL)
		}
	}
}

func TestPlanCheckpointWithoutDBStartsWithBase(t *testing.T) {
	res, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.Plan, Bundle: sample(t, "shop-checkpoint-v2-v4")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Revisions) != 3 || res.Revisions[0].Version != 2 || res.Revisions[0].SQL+"\n" != goldenFile(t, "shop-checkpoint-v2-v4", "base.sql") {
		t.Fatalf("want base at v2 then v3, v4; got %+v", res.Revisions)
	}
}

func TestPlanWithoutDBHonoursTo(t *testing.T) {
	to := 2
	res, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.Plan, Bundle: sample(t, "shop-v0-v4"), To: &to}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Revisions) != 2 || res.Current != 0 {
		t.Fatalf("want 2 revisions, got %+v", res)
	}
}

func TestCheckAcceptsSamples(t *testing.T) {
	for _, n := range []string{"shop-v0-v4", "shop-v2-v4", "shop-checkpoint-v2-v4"} {
		if _, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.Check, Bundle: sample(t, n)}, nil); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
}

func TestCheckRefusesTampered(t *testing.T) {
	v, err := jsonx.Decode(sample(t, "shop-v0-v4"))
	if err != nil {
		t.Fatal(err)
	}
	revs, _ := v.(*jsonx.Object).Get("revisions")
	revs.([]any)[1].(*jsonx.Object).Set("message", "Tampered")
	raw, err := jsonx.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	_, err = scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.Check, Bundle: raw}, nil)
	if codeOf(err) != scalarsdb.ChecksumMismatch {
		t.Fatalf("want checksum_mismatch, got %v", err)
	}
}

func TestRunRefusesWithoutPool(t *testing.T) {
	for _, a := range []scalarsdb.Action{scalarsdb.Apply, scalarsdb.Rollback, scalarsdb.Status} {
		to := 0
		if _, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: a, Bundle: sample(t, "shop-v0-v4"), To: &to}, nil); err == nil {
			t.Errorf("%s without a pool: want an error", a)
		}
	}
	if _, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: "nope", Bundle: sample(t, "shop-v0-v4")}, nil); err == nil {
		t.Error("unknown action: want an error")
	}
}

func TestPlanReportsDestructive(t *testing.T) {
	res, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.Plan, Bundle: sample(t, "shop-v0-v4")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []bool{false, false, true, true} // v3 drops status, v4 restores v2
	if len(res.Revisions) != len(want) {
		t.Fatalf("%d revisions", len(res.Revisions))
	}
	for i, r := range res.Revisions {
		if r.Destructive != want[i] {
			t.Errorf("v%d: destructive %v, want %v", r.Version, r.Destructive, want[i])
		}
	}
}

func TestPlanRollbackNeedsDBAndTo(t *testing.T) {
	to := 0
	_, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.PlanRollback, Bundle: sample(t, "shop-v0-v4"), To: &to}, nil)
	if err == nil || !strings.Contains(err.Error(), "needs a database") {
		t.Fatalf("want needs a database, got %v", err)
	}
}

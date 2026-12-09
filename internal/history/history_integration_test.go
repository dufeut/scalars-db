//go:build integration

package history

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/testdb"
	"github.com/jackc/pgx/v5"
)

func TestEnsureIdempotent(t *testing.T) {
	pool := testdb.New(t, "SCALARS_DB_TEST_URL")
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := Ensure(ctx, pool); err != nil {
			t.Fatal(err)
		}
	}
}

func inTx(t *testing.T, ctx context.Context, pool interface {
	Begin(context.Context) (pgx.Tx, error)
}, f func(tx pgx.Tx)) {
	t.Helper()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f(tx)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestUpsertLoadDelete(t *testing.T) {
	pool := testdb.New(t, "SCALARS_DB_TEST_URL")
	ctx := context.Background()
	if err := Ensure(ctx, pool); err != nil {
		t.Fatal(err)
	}
	st, err := Load(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if st.ProjectID != "" || len(st.Applied) != 0 {
		t.Fatalf("expected empty state, got %+v", st)
	}
	inTx(t, ctx, pool, func(tx pgx.Tx) {
		must(t, SetProject(ctx, tx, "p1", "Shop"))
		must(t, SetProject(ctx, tx, "p1", "Shop2"))
		must(t, SetScalarsVersion(ctx, tx, "0.10.0"))
		must(t, Upsert(ctx, tx, Applied{Version: 2, SegmentsDone: 1, Revision: "r2", Name: "two", Checksum: "c2", Partial: true}, time.Second))
		must(t, Upsert(ctx, tx, Applied{Version: 1, SegmentsDone: 3, Revision: "r1", Name: "one", Checksum: "c1", Baseline: true}, time.Second))
		must(t, Upsert(ctx, tx, Applied{Version: 2, SegmentsDone: 2, Revision: "r2", Name: "two", Checksum: "c2"}, time.Second))
	})
	st, err = Load(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if st.ProjectID != "p1" || st.ProjectName != "Shop2" || st.ScalarsVersion != "0.10.0" {
		t.Fatalf("bad project: %+v", st)
	}
	if len(st.Applied) != 2 || st.Applied[0].Version != 1 || st.Applied[1].Version != 2 {
		t.Fatalf("bad order: %+v", st.Applied)
	}
	if !st.Applied[0].Baseline || st.Applied[1].Partial || st.Applied[1].SegmentsDone != 2 || st.Applied[1].AppliedAt.IsZero() {
		t.Fatalf("bad rows: %+v", st.Applied)
	}
	inTx(t, ctx, pool, func(tx pgx.Tx) { must(t, Delete(ctx, tx, 2)) })
	st, err = Load(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Applied) != 1 || st.Applied[0].Version != 1 {
		t.Fatalf("after delete: %+v", st.Applied)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestLockExclusive(t *testing.T) {
	pool := testdb.New(t, "SCALARS_DB_TEST_URL")
	ctx := context.Background()
	release, err := Lock(ctx, pool, "p1", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Lock(ctx, pool, "p1", 300*time.Millisecond)
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != errs.LockTimeout {
		t.Fatalf("want lock_timeout, got %v", err)
	}
	release()
	release()
	r2, err := Lock(ctx, pool, "p1", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	r2()
}

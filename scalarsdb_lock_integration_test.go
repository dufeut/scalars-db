//go:build integration

package scalarsdb_test

import (
	"context"
	"errors"
	"testing"
	"time"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/testdb"
)

// Losing the connection that holds the lock must stop the run: from then on
// another run can take the lock.
func TestLostLockStopsRun(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := people(t, "anon")
	mustRun(t, pool, apply(raw, intp(1)))
	insertPeople(t, pool, 12000)

	killed := 0
	job := apply(raw, nil)
	job.OnEvent = func(ev scalarsdb.Event) {
		if ev.Kind == scalarsdb.BackfillProgress && killed == 0 {
			killed = count(t, pool, `SELECT count(pg_terminate_backend(pid, 5000)) FROM pg_locks
				WHERE locktype = 'advisory' AND granted
				AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`)
		}
	}
	res, err := scalarsdb.Run(context.Background(), job, pool)
	if killed != 1 {
		t.Fatalf("want 1 lock holder terminated, got %d", killed)
	}
	if err == nil {
		t.Fatalf("the run went on without the lock: %+v", res)
	}
	if n := count(t, pool, `SELECT count(*) FROM "app_person" WHERE "nick" IS NULL`); n != 7000 {
		t.Errorf("want the run to stop after its first batch (7000 left), got %d left", n)
	}

	if res := mustRun(t, pool, apply(raw, nil)); res.Current != 2 {
		t.Fatalf("want the next run to finish v2, got %+v", res)
	}
	if n := count(t, pool, `SELECT count(*) FROM "app_person" WHERE "nick" = 'anon'`); n != 12000 {
		t.Errorf("want every row filled, got %d", n)
	}
}

// A schema change must not wait long for a table other work is using: the
// app's queries would queue behind it.
func TestTableLocked(t *testing.T) {
	pool := testdb.New(t, url16)
	ctx := context.Background()
	raw := people(t, "anon")
	mustRun(t, pool, apply(raw, intp(1)))
	insertPeople(t, pool, 10)

	// blocked runs job while an open transaction reads app_person.
	blocked := func(job scalarsdb.Job) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SELECT count(*) FROM "app_person"`); err != nil {
			t.Fatal(err)
		}
		// Without a limit the run would wait forever: fail instead.
		rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		job.TableLockTimeout = 200 * time.Millisecond
		_, err = scalarsdb.Run(rctx, job, pool)
		var e *scalarsdb.Error
		if !errors.As(err, &e) || e.Code != scalarsdb.TableLocked || e.Version != 2 {
			t.Fatalf("%s: want table_locked at revision 2, got %v", job.Action, err)
		}
	}

	blocked(apply(raw, nil))
	if got := versions(rows(t, pool)); len(got) != 1 {
		t.Fatalf("want only v1 recorded, got %v", got)
	}
	mustRun(t, pool, apply(raw, nil))

	back := scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(1), ConfirmDestroy: true}
	blocked(back)
	if got := versions(rows(t, pool)); len(got) != 2 {
		t.Fatalf("want v2 still recorded, got %v", got)
	}
	if res := mustRun(t, pool, back); res.Current != 1 {
		t.Fatalf("want v1, got %+v", res)
	}
}

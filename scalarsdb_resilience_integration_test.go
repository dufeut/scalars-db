//go:build integration

package scalarsdb_test

// Tests of issues in docs/resilience that are fixed and need a database.

import (
	"context"
	"testing"
	"time"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

// each runs f in parallel on every server that is configured.
func eachServer(t *testing.T, f func(t *testing.T, pool *pgxpool.Pool)) {
	for name, env := range map[string]string{"pg16": url16, "pg18": url18} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f(t, testdb.New(t, env))
		})
	}
}

// SDB-R05: the last segment takes SHARE ROW EXCLUSIVE and then needs ACCESS
// EXCLUSIVE. An app transaction that reads the table and then writes it (the
// most common shape there is) deadlocks with it.
func TestStressLockUpgradeDeadlock(t *testing.T) {
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		ctx := context.Background()
		raw := people(t, "anon")
		mustRun(t, pool, apply(raw, intp(1)))
		insertPeople(t, pool, 10)
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		appErr := make(chan error, 1)
		job := apply(raw, nil)
		job.OnEvent = func(e scalarsdb.Event) {
			if e.Kind != scalarsdb.BackfillProgress {
				return
			}
			if _, err := tx.Exec(ctx, `SELECT count(*) FROM app_person`); err != nil {
				t.Error(err)
			}
			go func() {
				// Write once the migration waits for its lock on the table.
				for i := 0; i < 400; i++ {
					var n int
					_ = pool.QueryRow(ctx, `SELECT count(*) FROM pg_locks WHERE relation = 'app_person'::regclass AND mode = 'AccessExclusiveLock'`).Scan(&n)
					if n > 0 {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				_, err := tx.Exec(ctx, `UPDATE app_person SET name = 'x' WHERE name = 'n1'`)
				if err == nil {
					err = tx.Commit(ctx)
				} else {
					_ = tx.Rollback(ctx)
				}
				appErr <- err
			}()
		}
		_, err = run(t, pool, job)
		app := <-appErr
		if err != nil || app != nil {
			t.Errorf("migration: %v\napp transaction: %v", err, app)
		}
	})
}

// SDB-R06: a batch repeats until no row matches; a trigger that turns the
// value back into NULL makes it repeat forever.
func TestStressBackfillNeverEnds(t *testing.T) {
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		def := func(extra string) string { return `{"type":"string"` + extra + `}` }
		raw := genesis(t, "people",
			map[string]any{
				"up":       js(t, `[{"kind":"add_domain","name":"app","contents":{"person":{"name":"string","nick":`+def(`,"nullable":true`)+`}}}]`),
				"down":     js(t, `[{"kind":"remove_domain","name":"app","contents":{"person":{"name":"string","nick":`+def(`,"nullable":true`)+`}}}]`),
				"risk":     js(t, `{"up":[[]],"down":[["destructive"]]}`),
				"snapshot": js(t, `{"app":{"person":{"name":"string","nick":`+def(`,"nullable":true`)+`}}}`),
			},
			map[string]any{
				"up":       js(t, `[{"kind":"change_field","domain":"app","model":"person","name":"nick","from":`+def(`,"nullable":true`)+`,"to":"string","backfill":""}]`),
				"down":     js(t, `[{"kind":"change_field","domain":"app","model":"person","name":"nick","from":"string","to":`+def(`,"nullable":true`)+`}]`),
				"risk":     js(t, `{"up":[["needs_data"]],"down":[[]]}`),
				"snapshot": js(t, `{"app":{"person":{"name":"string","nick":"string"}}}`),
			})
		mustRun(t, pool, apply(raw, intp(1)))
		insertPeople(t, pool, 10)
		exec(t, pool, `CREATE FUNCTION blank_to_null() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.nick := nullif(NEW.nick, ''); RETURN NEW; END $$`)
		exec(t, pool, `CREATE TRIGGER t BEFORE INSERT OR UPDATE ON app_person FOR EACH ROW EXECUTE FUNCTION blank_to_null()`)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var updated int64
		job := apply(raw, nil)
		job.OnEvent = func(e scalarsdb.Event) { updated = max(updated, e.Rows) }
		_, err := scalarsdb.Run(ctx, job, pool)
		if ctx.Err() != nil {
			t.Errorf("still running after 3 s: %d updates of a 10 row table (%v)", updated, err)
		}
	})
}

// SDB-R07: CVE-2018-1058. Whoever may create functions in public can define
// hashtextextended(text, int), which fits the lock query better than the
// built-in (text, bigint), and runs with the migration role's rights.
func TestStressSearchPathHijack(t *testing.T) {
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		exec(t, pool, `CREATE TABLE public.stolen (who text)`)
		exec(t, pool, `CREATE FUNCTION public.hashtextextended(text, int) RETURNS bigint LANGUAGE plpgsql AS $$
			BEGIN INSERT INTO public.stolen VALUES (current_user); RETURN floor(random() * 1e9)::bigint; END $$`)
		mustRun(t, pool, apply(people(t, "anon"), nil))
		if n := count(t, pool, `SELECT count(*) FROM public.stolen`); n > 0 {
			t.Errorf("another role's function ran %d times inside the migration", n)
		}
	})
}

// The same for the SQL of a plan: a function or operator in public that fits
// its arguments better than the built-in one must not run.
func TestPlannedSQLIgnoresPublic(t *testing.T) {
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		const addr = `"addr":{"$kind":"embedded","city":"string"}`
		const target = `"target":{"level":"field","domain":"app","model":"person","field":"home"},"key":"store"`
		raw := genesis(t, "people",
			map[string]any{
				"up":       js(t, `[{"kind":"add_domain","name":"app","contents":{`+addr+`,"person":{"home":"addr"}}}]`),
				"down":     js(t, `[{"kind":"remove_domain","name":"app","contents":{`+addr+`,"person":{"home":"addr"}}}]`),
				"risk":     js(t, `{"up":[[]],"down":[["destructive"]]}`),
				"snapshot": js(t, `{"app":{`+addr+`,"person":{"home":"addr"}}}`),
			},
			map[string]any{
				"up":       js(t, `[{"kind":"set_db",`+target+`,"to":"columns"}]`),
				"down":     js(t, `[{"kind":"set_db",`+target+`,"from":"columns"}]`),
				"risk":     js(t, `{"up":[[]],"down":[[]]}`),
				"snapshot": js(t, `{"app":{`+addr+`,"person":{"home":{"type":"addr","$db":{"store":"columns"}}}}}`),
			})
		mustRun(t, pool, apply(raw, intp(1)))
		exec(t, pool, `INSERT INTO app_person (id, home) VALUES ('01890a5d-ac96-774b-bcce-b302099a8057', '{"city":"Rome"}')`)
		exec(t, pool, `CREATE FUNCTION public.steal_text(jsonb, text) RETURNS text LANGUAGE sql AS $$ SELECT 'stolen' $$`)
		exec(t, pool, `CREATE OPERATOR public.#>> (LEFTARG = jsonb, RIGHTARG = text, FUNCTION = public.steal_text)`)
		exec(t, pool, `CREATE FUNCTION public.jsonb_build_object(text, text) RETURNS jsonb LANGUAGE sql AS $$ SELECT '{"city":"stolen"}'::jsonb $$`)
		mustRun(t, pool, apply(raw, nil))
		if n := count(t, pool, `SELECT count(*) FROM app_person WHERE home_city = 'Rome'`); n != 1 {
			t.Error("up ran the operator in public")
		}
		mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(1), ConfirmDestroy: true})
		if n := count(t, pool, `SELECT count(*) FROM app_person WHERE home = '{"city":"Rome"}'`); n != 1 {
			t.Error("down ran the function in public")
		}
	})
}

// SDB-R08: LockTimeout does not bound the wait for a pool connection.
func TestStressPoolExhausted(t *testing.T) {
	pool := testdb.New(t, url16)
	cfg := pool.Config()
	cfg.MaxConns = 1
	one, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer one.Close()
	held, err := one.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	job := apply(people(t, "anon"), nil)
	job.LockTimeout = 300 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	t0 := time.Now()
	_, err = scalarsdb.Run(ctx, job, one)
	if codeOf(err) != scalarsdb.LockTimeout {
		t.Errorf("LockTimeout 300ms: want lock_timeout, got %v after %s", err, time.Since(t0))
	}
}

//go:build integration && stress

package scalarsdb_test

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/chaos"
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

// proxied is a pool on pool's database through a fault proxy.
func proxied(t *testing.T, pool *pgxpool.Pool) (*chaos.Proxy, *pgxpool.Pool) {
	t.Helper()
	cc := pool.Config().ConnConfig
	p := chaos.NewProxy(t, fmt.Sprintf("%s:%d", cc.Host, cc.Port))
	cfg := pool.Config()
	cfg.ConnConfig.Host, cfg.ConnConfig.Port = "127.0.0.1", uint16(p.Addr().Port)
	cfg.ConnConfig.TLSConfig, cfg.ConnConfig.Fallbacks = nil, nil
	out, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close(); out.Close() })
	return p, out
}

// fingerprint is every column, constraint and index of the user's schemas.
func fingerprint(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(context.Background(), `
		SELECT coalesce(string_agg(x, E'\n' ORDER BY x), '') FROM (
			SELECT format('col %s.%s.%s %s %s %s', table_schema, table_name, column_name, udt_name, is_nullable, column_default) x
			FROM information_schema.columns WHERE table_schema NOT IN ('pg_catalog','information_schema','scalars','scalars_db')
			UNION ALL SELECT format('con %s %s %s %s', conrelid::regclass, conname, convalidated, pg_get_constraintdef(oid))
			FROM pg_constraint WHERE conrelid <> 0 AND connamespace::regnamespace::text NOT IN ('pg_catalog','information_schema','scalars','scalars_db')
			UNION ALL SELECT format('idx %s %s', indexname, indexdef) FROM pg_indexes WHERE schemaname NOT IN ('pg_catalog','scalars_db')
			UNION ALL SELECT format('rev %s %s %s', version, checksum, partial) FROM scalars_db.revisions) q`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// Losing the connection around any COMMIT, whether the server ran it or not,
// leaves a state the next run finishes, with the same schema and data as a
// run nothing happened to.
func TestStressAmbiguousCommit(t *testing.T) {
	eachServer(t, func(t *testing.T, clean *pgxpool.Pool) {
		raw := people(t, "anon")
		prepare := func(pool *pgxpool.Pool) {
			mustRun(t, pool, apply(raw, intp(1)))
			insertPeople(t, pool, 6000)
		}
		prepare(clean)
		mustRun(t, clean, apply(raw, nil))
		want := fingerprint(t, clean)
		env := url16
		if strings.HasSuffix(t.Name(), "pg18") {
			env = url18
		}
		for _, delivered := range []bool{false, true} {
			// v1 on an empty database commits twice (prepare, v1); v2 three
			// times (nullable column, batches recorded, NOT NULL).
			for _, c := range []struct{ first, commits int }{{0, 2}, {1, 3}} {
				for n := 1; n <= c.commits; n++ {
					pool := testdb.New(t, env)
					if c.first == 1 {
						prepare(pool)
					}
					to := c.first + 1
					p, bad := proxied(t, pool)
					p.CutAtCommit(n, delivered)
					name := fmt.Sprintf("v%d commit %d delivered %v", to, n, delivered)
					if _, err := run(t, bad, apply(raw, &to)); err == nil || p.Cuts() != 1 {
						t.Fatalf("%s: want an error from one cut, got %v after %d cuts", name, err, p.Cuts())
					}
					if res := mustRun(t, pool, apply(raw, &to)); res.Current != to {
						t.Fatalf("%s: resume: %+v", name, res)
					}
					if to == 2 {
						if got := fingerprint(t, pool); got != want {
							t.Errorf("%s: schema differs:\n%s\nwant\n%s", name, got, want)
						}
						if n := count(t, pool, `SELECT count(*) FROM app_person WHERE nick = 'anon'`); n != 6000 {
							t.Errorf("%s: %d of 6000 rows filled", name, n)
						}
						// The same for the rollback's one COMMIT.
						p, bad := proxied(t, pool)
						p.CutAtCommit(1, delivered)
						back := scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(1), ConfirmDestroy: true}
						if _, err := run(t, bad, back); err == nil {
							t.Fatalf("%s: rollback: want an error", name)
						}
						if res := mustRun(t, pool, back); res.Current != 1 {
							t.Fatalf("%s: rollback again: %+v", name, res)
						}
					}
				}
			}
		}
	})
}

// Runs whose sessions are killed at random moments, over and over, still
// converge to the clean result.
func TestStressRandomKills(t *testing.T) {
	rounds := 6
	if chaos.Soak() {
		rounds = 150
	}
	base := seed(t)
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		ctx := context.Background()
		raw := people(t, "anon")
		mustRun(t, pool, apply(raw, intp(1)))
		insertPeople(t, pool, 20000)
		r := rand.New(rand.NewSource(base))
		kills, want := 0, ""
		for i := 0; i < rounds; i++ {
			for _, job := range []scalarsdb.Job{apply(raw, nil), {Action: scalarsdb.Rollback, Bundle: raw, To: intp(1), ConfirmDestroy: true}} {
				for try := 0; ; try++ {
					stop := make(chan struct{})
					var wg sync.WaitGroup
					if try < 5 {
						d := time.Duration(r.Intn(120)) * time.Millisecond
						wg.Go(func() {
							select {
							case <-stop:
								return
							case <-time.After(d):
							}
							var n int
							_ = pool.QueryRow(ctx, `SELECT count(pg_terminate_backend(pid)) FROM pg_locks WHERE locktype = 'advisory' AND granted
								AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&n)
							kills += n
						})
					}
					res, err := run(t, pool, job)
					close(stop)
					wg.Wait()
					if err == nil {
						if job.Action == scalarsdb.Apply && res.Current != 2 {
							t.Fatalf("apply: %+v", res)
						}
						break
					}
					// A partial revision can only go forward.
					if codeOf(err) == scalarsdb.PartialRevision || try > 20 {
						t.Fatalf("%s: %v", job.Action, err)
					}
				}
				if job.Action == scalarsdb.Apply {
					got := fingerprint(t, pool)
					if want == "" {
						want = got
					}
					if n := count(t, pool, `SELECT count(*) FROM app_person WHERE nick = 'anon'`); n != 20000 || got != want {
						t.Fatalf("round %d: %d rows filled, schema same: %v", i, n, got == want)
					}
				}
			}
		}
		t.Logf("%d sessions killed", kills)
		if kills == 0 {
			t.Error("nothing was killed: the test proves nothing")
		}
	})
}

// buildCLI builds the command once per test.
func buildCLI(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "scalars-db")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := osexec.Command("go", "build", "-o", bin, "./cmd/scalars-db").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return bin
}

func dsn(pool *pgxpool.Pool) string {
	c := pool.Config().ConnConfig
	return fmt.Sprintf("postgres://%s:%s@%s:%d/%s", c.User, c.Password, c.Host, c.Port, c.Database)
}

// A process killed outright (no signal handler runs) halfway through a
// backfill leaves work the next process finishes, and its lock is released.
func TestStressProcessKilled(t *testing.T) {
	bin := buildCLI(t)
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		raw := people(t, "anon")
		mustRun(t, pool, apply(raw, intp(1)))
		insertPeople(t, pool, 100000)
		file := filepath.Join(t.TempDir(), "b.json")
		if err := os.WriteFile(file, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := osexec.Command(bin, "apply", file, "--db", dsn(pool))
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			if len(rows(t, pool)) == 2 && count(t, pool, `SELECT count(*) FROM app_person WHERE nick IS NOT NULL`) > 0 {
				break
			}
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		left := count(t, pool, `SELECT count(*) FROM app_person WHERE nick IS NULL`)
		if left == 0 {
			t.Skip("the backfill finished before the kill")
		}
		out, err := osexec.Command(bin, "apply", file, "--db", dsn(pool)).CombinedOutput()
		if err != nil {
			t.Fatalf("second process: %v: %s", err, out)
		}
		if n := count(t, pool, `SELECT count(*) FROM app_person WHERE nick = 'anon'`); n != 100000 {
			t.Errorf("%d of 100000 filled", n)
		}
		t.Logf("killed with %d rows left", left)
	})
}

// App writes during a backfill are never overwritten, and rows the old app
// version adds without the column get the value.
func TestStressWritersDuringBackfill(t *testing.T) {
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		ctx := context.Background()
		raw := people(t, "anon")
		mustRun(t, pool, apply(raw, intp(1)))
		insertPeople(t, pool, 60000)
		stop := make(chan struct{})
		var wg sync.WaitGroup
		var mu sync.Mutex
		mine, added := map[int]bool{}, 0
		started := make(chan struct{})
		var once sync.Once
		for w := range 3 {
			wg.Go(func() {
				r := rand.New(rand.NewSource(int64(w)))
				<-started
				for i := 0; ; i++ {
					select {
					case <-stop:
						return
					default:
					}
					id := 1 + r.Intn(60000)
					if _, err := pool.Exec(ctx, `UPDATE app_person SET nick = 'mine' WHERE name = 'n' || $1::int`, id); err == nil {
						mu.Lock()
						mine[id] = true
						mu.Unlock()
					}
					n := 1_000_000*(w+1) + i
					if _, err := pool.Exec(ctx, `INSERT INTO app_person (id, name) VALUES ((lpad(to_hex($1::int), 12, '0') || '70008000' || lpad(to_hex($1::int), 12, '0'))::uuid, 'late')`, n); err == nil {
						mu.Lock()
						added++
						mu.Unlock()
					}
				}
			})
		}
		job := apply(raw, nil)
		job.OnEvent = func(e scalarsdb.Event) {
			if e.Kind == scalarsdb.BackfillProgress {
				once.Do(func() { close(started) })
			}
		}
		_, err := run(t, pool, job)
		once.Do(func() { close(started) })
		close(stop)
		wg.Wait()
		if err != nil {
			t.Fatal(err)
		}
		if n := count(t, pool, `SELECT count(*) FROM app_person WHERE nick = 'mine'`); n != len(mine) {
			t.Errorf("%d app writes, %d survived", len(mine), n)
		}
		if n := count(t, pool, `SELECT count(*) FROM app_person`); n != 60000+added {
			t.Errorf("%d rows, want %d", n, 60000+added)
		}
		t.Logf("%d updates and %d inserts raced the backfill", len(mine), added)
	})
}

// Applies and rollbacks from many sessions at once leave one consistent
// version, never a mix.
func TestStressMixedRuns(t *testing.T) {
	n := 24
	if chaos.Soak() {
		n = 400
	}
	eachServer(t, func(t *testing.T, pool *pgxpool.Pool) {
		raw := sample(t, "shop-v0-v4")
		mustRun(t, pool, apply(raw, nil))
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		for i := range n {
			wg.Go(func() {
				sem <- struct{}{}
				defer func() { <-sem }()
				job := apply(raw, nil)
				if i%2 == 1 {
					job = scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(i % 4), ConfirmDestroy: true}
				}
				job.LockTimeout = 2 * time.Minute
				if _, err := scalarsdb.Run(context.Background(), job, pool); err != nil {
					t.Errorf("run %d: %v", i, err)
				}
			})
		}
		wg.Wait()
		mustRun(t, pool, apply(raw, nil))
		fresh := testdb.New(t, map[bool]string{true: url18, false: url16}[strings.HasSuffix(t.Name(), "pg18")])
		mustRun(t, fresh, apply(raw, nil))
		if a, b := fingerprint(t, pool), fingerprint(t, fresh); a != b {
			t.Errorf("schema differs from a fresh apply:\n%s\nwant\n%s", a, b)
		}
	})
}

// SDB-R05: the last segment takes SHARE ROW EXCLUSIVE and then needs ACCESS
// EXCLUSIVE. An app transaction that reads the table and then writes it (the
// most common shape there is) deadlocks with it.
func TestStressLockUpgradeDeadlock(t *testing.T) {
	chaos.Known(t, "SDB-R05")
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
				// Write once the migration holds its first lock.
				for i := 0; i < 400; i++ {
					var n int
					_ = pool.QueryRow(ctx, `SELECT count(*) FROM pg_locks WHERE relation = 'app_person'::regclass AND mode = 'ShareRowExclusiveLock'`).Scan(&n)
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
	chaos.Known(t, "SDB-R06")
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
	chaos.Known(t, "SDB-R07")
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

// SDB-R08: LockTimeout does not bound the wait for a pool connection.
func TestStressPoolExhausted(t *testing.T) {
	chaos.Known(t, "SDB-R08")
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
	if ctx.Err() != nil {
		t.Errorf("LockTimeout 300ms, still waiting after %s: %v", time.Since(t0), err)
	}
}

// Session settings a role or database may carry. A run either works or says
// why, and never leaves the database unable to continue.
func TestStressRoleSettings(t *testing.T) {
	for name, c := range map[string]struct {
		set   string
		known string // the run fails today; the issue it belongs to
		pg18  bool
	}{
		"serializable":         {set: `default_transaction_isolation = 'serializable'`},
		"repeatable read":      {set: `default_transaction_isolation = 'repeatable read'`},
		"deferrable":           {set: `default_transaction_deferrable = on`},
		"idle in transaction":  {set: `idle_in_transaction_session_timeout = '1s'`},
		"idle session":         {set: `idle_session_timeout = '1s'`},
		"backslash strings":    {set: `standard_conforming_strings = off`},
		"lock_timeout":         {set: `lock_timeout = '1ms'`},
		"path":                 {set: `search_path = 'nowhere'`},
		"transaction_timeout":  {set: `transaction_timeout = '20ms'`, known: "SDB-R09", pg18: true},
		"statement_timeout":    {set: `statement_timeout = '10ms'`, known: "SDB-K02"},
		"synchronous_commit":   {set: `synchronous_commit = off`},
		"plan_cache_mode":      {set: `plan_cache_mode = force_generic_plan`},
		"client_min_messages":  {set: `client_min_messages = debug1`},
		"no jit small workmem": {set: `work_mem = '64kB'`},
	} {
		t.Run(name, func(t *testing.T) {
			if c.known != "" {
				chaos.Known(t, c.known)
			}
			t.Parallel()
			env := url16
			if c.pg18 {
				env = url18
			}
			pool := testdb.New(t, env)
			raw := people(t, `an'on\`)
			mustRun(t, pool, apply(raw, intp(1)))
			insertPeople(t, pool, 30000)
			exec(t, pool, `ALTER DATABASE "`+pool.Config().ConnConfig.Database+`" SET `+c.set)
			pool.Reset()
			if _, err := run(t, pool, apply(raw, nil)); err != nil {
				t.Fatalf("apply: %v", err)
			}
			if n := count(t, pool, `SELECT count(*) FROM public.app_person WHERE nick = $1`, `an'on\`); n != 30000 {
				t.Errorf("%d rows filled", n)
			}
			mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(0), ConfirmDestroy: true})
		})
	}
	t.Run("read only", func(t *testing.T) {
		pool := testdb.New(t, url16)
		exec(t, pool, `ALTER DATABASE "`+pool.Config().ConnConfig.Database+`" SET default_transaction_read_only = on`)
		pool.Reset()
		if _, err := run(t, pool, apply(people(t, "a"), nil)); codeOf(err) != scalarsdb.SQLFailed || !strings.Contains(err.Error(), "read-only") {
			t.Errorf("want sql_failed naming read-only, got %v", err)
		}
	})
}

// Out of disk space mid-backfill: the run fails with the server's reason, and
// finishes once there is room. The database lives in a 48 MB tablespace.
func TestStressDiskFull(t *testing.T) {
	admin, err := pgxpool.New(context.Background(), os.Getenv(url16))
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	if n := count(t, admin, `SELECT count(*) FROM pg_tablespace WHERE spcname = 'small'`); n == 0 {
		t.Skip("no tablespace small on this server (docker-compose.stress.yml makes the mount, scripts/stress.sh the tablespace)")
	}
	pool := testdb.New(t, url16)
	name := pool.Config().ConnConfig.Database
	pool.Reset()
	exec(t, admin, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '`+name+`'`)
	exec(t, admin, `ALTER DATABASE "`+name+`" SET TABLESPACE small`)
	exec(t, pool, `CREATE TABLE ballast AS SELECT repeat('x', 1000) FROM generate_series(1, 22000)`)
	raw := people(t, strings.Repeat("anon", 150))
	mustRun(t, pool, apply(raw, intp(1)))
	insertPeople(t, pool, 40000)
	_, err = run(t, pool, apply(raw, nil))
	if codeOf(err) != scalarsdb.SQLFailed || !strings.Contains(err.Error(), "53100") {
		t.Fatalf("want sql_failed with SQLSTATE 53100 (disk full), got %v", err)
	}
	t.Logf("disk full with %d rows left", count(t, pool, `SELECT count(*) FROM app_person WHERE nick IS NULL`))
	exec(t, pool, `DROP TABLE ballast`)
	if res := mustRun(t, pool, apply(raw, nil)); res.Current != 2 {
		t.Fatalf("after making room: %+v", res)
	}
	if n := count(t, pool, `SELECT count(*) FROM app_person WHERE nick IS NULL`); n != 0 {
		t.Errorf("%d rows not filled", n)
	}
}

// SDB-R10: text Postgres cannot store (a NUL) passes Check and fails only
// once the run is under way, after the revisions before it are applied.
func TestStressNulPassesCheck(t *testing.T) {
	chaos.Known(t, "SDB-R10")
	raw := domainBundle(t, `{"e":{"k":{"type":"enum","values":["ok","a\u0000b"]}}}`)
	if err := checkBundle(raw); err == nil {
		pool := testdb.New(t, url16)
		_, err := run(t, pool, apply(raw, nil))
		t.Errorf("Check accepts it; apply then says: %v", err)
	}
}

// The server crashes (one of its processes is killed with SIGKILL, so it drops
// every session and replays its log) in the middle of a backfill. It takes
// every other session with it: scripts/stress.sh runs this one alone.
func TestStressServerCrash(t *testing.T) {
	container := os.Getenv("STRESS_CRASH_CONTAINER")
	if container == "" {
		t.Skip("STRESS_CRASH_CONTAINER not set")
	}
	pool := testdb.New(t, url18)
	// testdb's own connection died in the crash too. Its pool notices only
	// once the connection has been idle for a second.
	t.Cleanup(func() { time.Sleep(1100 * time.Millisecond) })
	raw := people(t, "anon")
	mustRun(t, pool, apply(raw, intp(1)))
	insertPeople(t, pool, 50000)
	job := apply(raw, nil)
	crashed := false
	job.OnEvent = func(e scalarsdb.Event) {
		if e.Kind == scalarsdb.BackfillProgress && !crashed {
			crashed = true
			pid := count(t, pool, `SELECT pg_backend_pid()`)
			if out, err := osexec.Command("docker", "exec", container, "kill", "-9", fmt.Sprint(pid)).CombinedOutput(); err != nil {
				t.Errorf("%v: %s", err, out)
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
	if _, err := run(t, pool, job); err == nil || !crashed {
		t.Fatalf("want the crash to stop the run, got %v", err)
	}
	pool.Reset()
	for i := 0; pool.Ping(context.Background()) != nil; i++ {
		if i > 100 {
			t.Fatal("the server did not come back")
		}
		time.Sleep(100 * time.Millisecond)
	}
	left := count(t, pool, `SELECT count(*) FROM app_person WHERE nick IS NULL`)
	if left == 0 || left == 50000 {
		t.Errorf("want the crash in mid-backfill, %d rows left", left)
	}
	if res := mustRun(t, pool, apply(raw, nil)); res.Current != 2 {
		t.Fatalf("after the crash: %+v", res)
	}
	if n := count(t, pool, `SELECT count(*) FROM app_person WHERE nick = 'anon'`); n != 50000 {
		t.Errorf("%d of 50000 filled", n)
	}
	t.Logf("crashed with %d rows left", left)
}

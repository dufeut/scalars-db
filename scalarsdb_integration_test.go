//go:build integration

package scalarsdb_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/bundle"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/dufeut/scalars-db/internal/history"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

const url16, url18 = "SCALARS_DB_TEST_URL", "SCALARS_DB_TEST_URL_18"

func intp(n int) *int { return &n }

func run(t *testing.T, pool *pgxpool.Pool, job scalarsdb.Job) (*scalarsdb.Result, error) {
	t.Helper()
	return scalarsdb.Run(context.Background(), job, pool)
}

func mustRun(t *testing.T, pool *pgxpool.Pool, job scalarsdb.Job) *scalarsdb.Result {
	t.Helper()
	res, err := run(t, pool, job)
	if err != nil {
		t.Fatalf("%s: %v", job.Action, err)
	}
	return res
}

func apply(raw []byte, to *int) scalarsdb.Job {
	return scalarsdb.Job{Action: scalarsdb.Apply, Bundle: raw, To: to, ConfirmDestroy: true}
}

// rows is the history; none when the history tables do not exist.
func rows(t *testing.T, pool *pgxpool.Pool) []history.Applied {
	t.Helper()
	if ok, err := history.Exists(context.Background(), pool); err != nil || !ok {
		if err != nil {
			t.Fatal(err)
		}
		return nil
	}
	st, err := history.Load(context.Background(), pool)
	if err != nil {
		t.Fatal(err)
	}
	return st.Applied
}

func versions(a []history.Applied) []int {
	out := []int{}
	for _, r := range a {
		out = append(out, r.Version)
	}
	return out
}

func count(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func exec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func tableExists(t *testing.T, pool *pgxpool.Pool, name string) bool {
	t.Helper()
	var ok bool
	if err := pool.QueryRow(context.Background(), `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

func userTables(t *testing.T, pool *pgxpool.Pool) int {
	return count(t, pool, `SELECT count(*) FROM information_schema.tables
		WHERE table_schema NOT IN ('pg_catalog', 'information_schema', 'scalars', 'scalars_db')`)
}

// edit decodes raw, lets f change it, and rechains the checksums.
func edit(t *testing.T, raw []byte, f func(top *jsonx.Object)) []byte {
	t.Helper()
	v, err := jsonx.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	f(v.(*jsonx.Object))
	out, err := jsonx.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if out, err = bundletest.Rechain(out); err != nil {
		t.Fatal(err)
	}
	return out
}

// genesis builds a bundle from empty with the given revisions (each with up,
// down, risk and snapshot; the rest is filled in) and rechains it.
func genesis(t *testing.T, projectID string, revs ...map[string]any) []byte {
	t.Helper()
	zero := "0000000000000000000000000000000000000000000000000000000000000000"
	list := []any{}
	for i, r := range revs {
		v := i + 1
		r["revision"] = []string{"001", "002", "003", "004"}[i]
		r["version"] = v
		if _, ok := r["name"]; !ok {
			r["name"] = "revision"
		}
		r["message"] = r["name"]
		r["createdAt"] = "2026-01-01T00:00:00.000Z"
		r["scalarsVersion"] = "0.10.0"
		r["hasProblems"] = false
		r["checksum"] = zero
		list = append(list, r)
	}
	top := map[string]any{
		"format":    "scalars-migrations/1",
		"project":   map[string]any{"id": projectID, "name": "Fixture"},
		"from":      nil,
		"to":        map[string]any{"version": len(revs), "checksum": zero},
		"base":      map[string]any{},
		"revisions": list,
	}
	raw, err := json.Marshal(top)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err = bundletest.Rechain(raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func js(t *testing.T, s string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("%s: %v", s, err)
	}
	return v
}

// people is a two-revision bundle: v1 creates app_person (name), v2 adds a
// required nick, with backfill when backfill is not nil.
func people(t *testing.T, backfill any) []byte {
	t.Helper()
	add := map[string]any{"kind": "add_field", "domain": "app", "model": "person", "name": "nick", "definition": "string", "index": 1}
	if backfill != nil {
		add["backfill"] = backfill
	}
	return genesis(t, "people",
		map[string]any{
			"name": "create_person",
			"up": js(t, `[{"kind":"add_domain","name":"app","contents":{}},
				{"kind":"add_model","domain":"app","name":"person","definition":{},"index":0},
				{"kind":"add_field","domain":"app","model":"person","name":"name","definition":"string","index":0}]`),
			"down": js(t, `[{"kind":"remove_field","domain":"app","model":"person","name":"name","definition":"string","index":0},
				{"kind":"remove_model","domain":"app","name":"person","definition":{},"index":0},
				{"kind":"remove_domain","name":"app","contents":{}}]`),
			"risk":     js(t, `{"up":[[],[],[]],"down":[["destructive"],["destructive"],[]]}`),
			"snapshot": js(t, `{"app":{"person":{"name":"string"}}}`),
		},
		map[string]any{
			"name":     "add_nick",
			"up":       []any{add},
			"down":     js(t, `[{"kind":"remove_field","domain":"app","model":"person","name":"nick","definition":"string","index":1}]`),
			"risk":     js(t, `{"up":[[]],"down":[["destructive"]]}`),
			"snapshot": js(t, `{"app":{"person":{"name":"string","nick":"string"}}}`),
		},
	)
}

// insertPeople adds n rows to app_person with valid uuid_v7 ids.
func insertPeople(t *testing.T, pool *pgxpool.Pool, n int) {
	t.Helper()
	exec(t, pool, `INSERT INTO "app_person" ("id", "name")
		SELECT (lpad(to_hex(g), 12, '0') || '70008000' || lpad(to_hex(g), 12, '0'))::uuid, 'n' || g
		FROM generate_series(1, $1) g`, n)
}

func TestApplyFromEmpty(t *testing.T) {
	pool := testdb.New(t, url16)
	res := mustRun(t, pool, apply(sample(t, "shop-v0-v4"), nil))
	if res.Current != 4 || len(res.Revisions) != 4 {
		t.Fatalf("want 4 applied, at 4; got %+v", res)
	}
	for _, r := range res.Revisions {
		if r.State != "applied" || r.SQL == "" {
			t.Errorf("revision %d: state %q, SQL %q", r.Version, r.State, r.SQL)
		}
	}
	// The account table lives in the auth domain's schema.
	if !tableExists(t, pool, "auth.account") || !tableExists(t, pool, "shop.order") {
		t.Error("want auth.account and shop.order")
	}
	if got := rows(t, pool); len(got) != 4 || got[3].Partial || got[3].SegmentsDone == 0 {
		t.Errorf("want 4 complete history rows, got %+v", got)
	}
}

func TestApplyIsIdempotent(t *testing.T) {
	pool := testdb.New(t, url16)
	mustRun(t, pool, apply(sample(t, "shop-v0-v4"), nil))
	before := rows(t, pool)
	res := mustRun(t, pool, apply(sample(t, "shop-v0-v4"), nil))
	if len(res.Revisions) != 0 || res.Current != 4 {
		t.Fatalf("second run: want nothing applied, got %+v", res)
	}
	after := rows(t, pool)
	if len(after) != 4 || !after[3].AppliedAt.Equal(before[3].AppliedAt) {
		t.Errorf("history changed: %+v", after)
	}
}

func TestRollbackToStartAndReapply(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := sample(t, "shop-v0-v4")
	mustRun(t, pool, apply(raw, nil))
	res := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(0), ConfirmDestroy: true})
	if res.Current != 0 || len(res.Revisions) != 4 || res.Revisions[0].Version != 4 || res.Revisions[0].State != "rolled_back" {
		t.Fatalf("want v4..v1 rolled back, got %+v", res)
	}
	if n := userTables(t, pool); n != 0 {
		t.Errorf("want no tables left, got %d", n)
	}
	if got := rows(t, pool); len(got) != 0 {
		t.Errorf("want empty history, got %+v", got)
	}
	if res := mustRun(t, pool, apply(raw, nil)); res.Current != 4 {
		t.Fatalf("reapply: want 4, got %d", res.Current)
	}
}

func TestRollbackPartway(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := sample(t, "shop-v0-v4")
	mustRun(t, pool, apply(raw, nil))
	res := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(2), ConfirmDestroy: true})
	if res.Current != 2 || len(res.Revisions) != 2 {
		t.Fatalf("want v4, v3 rolled back, got %+v", res)
	}
	if got := versions(rows(t, pool)); len(got) != 2 {
		t.Errorf("want history 1, 2, got %v", got)
	}
}

func TestRollbackRefusals(t *testing.T) {
	pool := testdb.New(t, url16)
	mustRun(t, pool, apply(sample(t, "shop-v0-v4"), nil))
	cases := []struct {
		name string
		job  scalarsdb.Job
		want scalarsdb.Code
	}{
		{"below from", scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: sample(t, "shop-v2-v4"), To: intp(1), ConfirmDestroy: true}, scalarsdb.RollbackBeyondBundle},
		{"below baseline", scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: sample(t, "shop-checkpoint-v2-v4"), To: intp(1), ConfirmDestroy: true}, scalarsdb.RollbackBeyondBundle},
		{"destructive", scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: sample(t, "shop-v0-v4"), To: intp(0)}, scalarsdb.DestructiveNotConfirmed},
	}
	for _, c := range cases {
		if _, err := run(t, pool, c.job); codeOf(err) != c.want {
			t.Errorf("%s: want %s, got %v", c.name, c.want, err)
		}
	}
	if _, err := run(t, pool, scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: sample(t, "shop-v0-v4")}); err == nil {
		t.Error("rollback without To: want an error")
	}
	exec(t, pool, `UPDATE scalars_db.revisions SET partial = true WHERE version = 4`)
	if _, err := run(t, pool, scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: sample(t, "shop-v0-v4"), To: intp(2), ConfirmDestroy: true}); codeOf(err) != scalarsdb.PartialRevision {
		t.Errorf("partial: want partial_revision, got %v", err)
	}
	if got := rows(t, pool); len(got) != 4 || userTables(t, pool) == 0 {
		t.Errorf("refusals changed the database: %v", versions(got))
	}
}

func TestPartway(t *testing.T) {
	pool := testdb.New(t, url16)
	if res := mustRun(t, pool, apply(sample(t, "shop-v0-v4"), intp(3))); res.Current != 3 || len(res.Revisions) != 3 {
		t.Fatalf("want at 3, got %+v", res)
	}
	res := mustRun(t, pool, apply(sample(t, "shop-v2-v4"), nil))
	if res.Current != 4 || len(res.Revisions) != 1 || res.Revisions[0].Version != 4 {
		t.Fatalf("want only v4, got %+v", res)
	}

	fresh := testdb.New(t, url16)
	mustRun(t, fresh, apply(sample(t, "shop-v0-v4"), intp(1)))
	if _, err := run(t, fresh, apply(sample(t, "shop-v2-v4"), nil)); codeOf(err) != scalarsdb.BehindBundle {
		t.Fatalf("at v1: want behind_bundle, got %v", err)
	}
	empty := testdb.New(t, url16)
	if _, err := run(t, empty, apply(sample(t, "shop-v2-v4"), nil)); codeOf(err) != scalarsdb.BehindBundle {
		t.Fatalf("empty: want behind_bundle, got %v", err)
	}
}

func TestStateRefusals(t *testing.T) {
	pool := testdb.New(t, url16)
	mustRun(t, pool, apply(sample(t, "shop-v0-v4"), intp(3)))
	if _, err := run(t, pool, apply(sample(t, "shop-v0-v4"), intp(2))); codeOf(err) != scalarsdb.AheadOfTarget {
		t.Errorf("to 2 at 3: want ahead_of_target, got %v", err)
	}
	short := edit(t, sample(t, "shop-v0-v4"), func(top *jsonx.Object) {
		revs, _ := top.Get("revisions")
		top.Set("revisions", revs.([]any)[:2])
		to, _ := top.Get("to")
		to.(*jsonx.Object).Set("version", json.Number("2"))
	})
	if _, err := run(t, pool, apply(short, nil)); codeOf(err) != scalarsdb.AheadOfBundle {
		t.Errorf("bundle to 2 at 3: want ahead_of_bundle, got %v", err)
	}
	exec(t, pool, `UPDATE scalars_db.revisions SET checksum = 'x' WHERE version = 3`)
	if _, err := run(t, pool, apply(sample(t, "shop-v0-v4"), nil)); codeOf(err) != scalarsdb.ChecksumMismatch {
		t.Errorf("tampered v3: want checksum_mismatch, got %v", err)
	}
	exec(t, pool, `DELETE FROM scalars_db.revisions WHERE version = 3`)
	exec(t, pool, `UPDATE scalars_db.revisions SET checksum = 'x' WHERE version = 2`)
	if _, err := run(t, pool, apply(sample(t, "shop-v2-v4"), nil)); codeOf(err) != scalarsdb.ChecksumMismatch {
		t.Errorf("tampered start: want checksum_mismatch, got %v", err)
	}
	if got := versions(rows(t, pool)); len(got) != 2 {
		t.Errorf("want history 1, 2, got %v", got)
	}
}

func TestCheckpoint(t *testing.T) {
	pool := testdb.New(t, url16)
	res := mustRun(t, pool, apply(sample(t, "shop-checkpoint-v2-v4"), nil))
	if res.Current != 4 || len(res.Revisions) != 3 {
		t.Fatalf("want base, v3, v4; got %+v", res)
	}
	got := rows(t, pool)
	if len(got) != 3 || got[0].Version != 2 || !got[0].Baseline || got[1].Version != 3 || got[1].Baseline || got[2].Version != 4 {
		t.Fatalf("want history baseline v2, v3, v4; got %+v", got)
	}
	if !tableExists(t, pool, "auth.account") {
		t.Error("want auth.account")
	}

	at4 := testdb.New(t, url16)
	mustRun(t, at4, apply(sample(t, "shop-v0-v4"), nil))
	if res := mustRun(t, at4, apply(sample(t, "shop-checkpoint-v2-v4"), nil)); len(res.Revisions) != 0 || res.Current != 4 {
		t.Fatalf("at v4: want nothing to do, got %+v", res)
	}
	at1 := testdb.New(t, url16)
	mustRun(t, at1, apply(sample(t, "shop-v0-v4"), intp(1)))
	if _, err := run(t, at1, apply(sample(t, "shop-checkpoint-v2-v4"), nil)); codeOf(err) != scalarsdb.BehindBundle {
		t.Fatalf("at v1: want behind_bundle, got %v", err)
	}
}

func TestProjectMismatch(t *testing.T) {
	pool := testdb.New(t, url16)
	mustRun(t, pool, apply(sample(t, "shop-v0-v4"), intp(2)))
	before := rows(t, pool)
	other := edit(t, sample(t, "shop-v0-v4"), func(top *jsonx.Object) {
		p, _ := top.Get("project")
		p.(*jsonx.Object).Set("id", "id-other")
	})
	if _, err := run(t, pool, apply(other, nil)); codeOf(err) != scalarsdb.ProjectMismatch {
		t.Fatalf("want project_mismatch, got %v", err)
	}
	if _, err := run(t, pool, scalarsdb.Job{Action: scalarsdb.Status, Bundle: other}); codeOf(err) != scalarsdb.ProjectMismatch {
		t.Fatalf("status: want project_mismatch, got %v", err)
	}
	after := rows(t, pool)
	if len(after) != len(before) || !after[1].AppliedAt.Equal(before[1].AppliedAt) {
		t.Fatalf("history changed: %+v", after)
	}
}

func TestDestructiveNeedsConfirm(t *testing.T) {
	pool := testdb.New(t, url16)
	mustRun(t, pool, apply(sample(t, "shop-v0-v4"), intp(2)))
	job := apply(sample(t, "shop-v2-v4"), nil)
	job.ConfirmDestroy = false
	if _, err := run(t, pool, job); codeOf(err) != scalarsdb.DestructiveNotConfirmed {
		t.Fatalf("want destructive_not_confirmed, got %v", err)
	}
	if got := versions(rows(t, pool)); len(got) != 2 {
		t.Fatalf("want history 1, 2, got %v", got)
	}
	if !tableExists(t, pool, "shop.order") || count(t, pool, `SELECT count(*) FROM information_schema.columns WHERE table_schema = 'shop' AND table_name = 'order' AND column_name = 'status'`) != 1 {
		t.Fatal("the status column should still be there")
	}
}

func TestBackfillRequired(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := people(t, nil)
	mustRun(t, pool, apply(raw, intp(1)))
	insertPeople(t, pool, 1)
	res, err := run(t, pool, apply(raw, nil))
	if codeOf(err) != scalarsdb.BackfillRequired {
		t.Fatalf("want backfill_required, got %v", err)
	}
	var e *scalarsdb.Error
	errors.As(err, &e)
	if e.Version != 2 {
		t.Errorf("want the error at version 2, got %d", e.Version)
	}
	if res == nil || res.Current != 1 {
		t.Errorf("want the result at 1, got %+v", res)
	}
	if n := count(t, pool, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'app_person' AND column_name = 'nick'`); n != 0 {
		t.Error("the nick column should be absent")
	}
	if got := rows(t, pool); len(got) != 1 || got[0].Partial {
		t.Errorf("want history unchanged at v1, got %+v", got)
	}
}

func TestBackfillResume(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := people(t, "anon")
	mustRun(t, pool, apply(raw, intp(1)))
	insertPeople(t, pool, 12000)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var progress []int64
	job := apply(raw, nil)
	job.OnEvent = func(ev scalarsdb.Event) {
		if ev.Kind == scalarsdb.BackfillProgress {
			progress = append(progress, ev.Rows)
			if len(progress) == 2 {
				cancel()
			}
		}
	}
	if _, err := scalarsdb.Run(ctx, job, pool); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	if len(progress) != 2 || progress[0] != 5000 || progress[1] != 10000 {
		t.Fatalf("want progress 5000, 10000; got %v", progress)
	}
	if n := count(t, pool, `SELECT count(*) FROM "app_person" WHERE "nick" IS NULL`); n != 2000 {
		t.Fatalf("want 2000 rows left to fill, got %d", n)
	}

	st := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Status, Bundle: raw})
	if len(st.Revisions) != 2 || st.Revisions[0].State != "applied" || st.Revisions[1].State != "partial" || st.Current != 1 {
		t.Fatalf("status: want applied, partial at 1; got %+v", st)
	}
	plan := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Plan, Bundle: raw})
	if len(plan.Revisions) != 1 || plan.Revisions[0].State != "partial" {
		t.Fatalf("plan: want the partial revision, got %+v", plan)
	}

	// The time earlier runs spent is kept: pretend the first took an hour.
	exec(t, pool, `UPDATE scalars_db.revisions SET duration_ms = 3600000 WHERE version = 2`)
	res := mustRun(t, pool, apply(raw, nil))
	if res.Current != 2 || len(res.Revisions) != 1 {
		t.Fatalf("resume: want v2 done, got %+v", res)
	}
	if n := count(t, pool, `SELECT count(*) FROM "app_person" WHERE "nick" = 'anon'`); n != 12000 {
		t.Errorf("want every row filled, got %d", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'app_person' AND column_name = 'nick' AND is_nullable = 'NO'`); n != 1 {
		t.Error("want nick NOT NULL")
	}
	if got := rows(t, pool); len(got) != 2 || got[1].Partial {
		t.Errorf("want v2 complete, got %+v", got)
	} else if got[1].Duration < time.Hour {
		t.Errorf("duration %s lost the earlier run's hour", got[1].Duration)
	}
}

func TestConcurrentApply(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := sample(t, "shop-v0-v4")
	var wg sync.WaitGroup
	results := make([]*scalarsdb.Result, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = scalarsdb.Run(context.Background(), apply(raw, nil), pool)
		}()
	}
	wg.Wait()
	total := 0
	for i := range 2 {
		if errs[i] != nil {
			t.Fatalf("run %d: %v", i, errs[i])
		}
		total += len(results[i].Revisions)
	}
	if total != 4 {
		t.Errorf("want the 4 revisions applied once in all, got %d", total)
	}
	if got := rows(t, pool); len(got) != 4 {
		t.Errorf("want 4 history rows, got %d", len(got))
	}
}

// A run does everything on the connection that holds the lock, and hands it
// back with its own settings.
func TestRunUsesOneConnection(t *testing.T) {
	pool := testdb.New(t, url16)
	cfg := pool.Config()
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["lock_timeout"] = "7s"
	cfg.ConnConfig.RuntimeParams["search_path"] = "other, public"
	one, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer one.Close()
	raw := sample(t, "shop-v0-v4")
	mustRun(t, one, apply(raw, nil))
	mustRun(t, one, scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(0), ConfirmDestroy: true})
	var timeout, path string
	if err := one.QueryRow(context.Background(), `SELECT current_setting('lock_timeout'), current_setting('search_path')`).Scan(&timeout, &path); err != nil {
		t.Fatal(err)
	}
	if timeout != "7s" || path != "other, public" {
		t.Errorf("want the connection's own lock_timeout 7s and search_path back, got %q and %q", timeout, path)
	}
}

func TestScalarsInstalledOnce(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := sample(t, "shop-v0-v4")
	installs := 0
	job := apply(raw, intp(1))
	job.OnEvent = func(ev scalarsdb.Event) {
		if ev.Kind == scalarsdb.ScalarsInstalled {
			installs++
		}
	}
	mustRun(t, pool, job)
	if installs != 1 {
		t.Fatalf("first run: want one ScalarsInstalled, got %d", installs)
	}
	job.To = nil
	mustRun(t, pool, job)
	if installs != 1 {
		t.Fatalf("second run: want no ScalarsInstalled, got %d", installs-1)
	}
	skip := apply(raw, nil)
	skip.SkipScalars = true
	if res := mustRun(t, pool, skip); res.Current != 4 {
		t.Fatalf("skip with scalars present: want 4, got %d", res.Current)
	}

	bare := testdb.New(t, url16)
	if _, err := run(t, bare, skip); codeOf(err) != scalarsdb.ScalarsMissing {
		t.Fatalf("want scalars_missing, got %v", err)
	}
	if got := rows(t, bare); len(got) != 0 {
		t.Fatalf("want nothing applied, got %v", versions(got))
	}
}

func TestStatus(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := sample(t, "shop-v0-v4")
	empty := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Status, Bundle: raw})
	if empty.Current != 0 || len(empty.Revisions) != 4 || empty.Revisions[0].State != "pending" {
		t.Fatalf("empty: want 4 pending, got %+v", empty)
	}
	mustRun(t, pool, apply(raw, intp(2)))
	st := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Status, Bundle: raw})
	want := []string{"applied", "applied", "pending", "pending"}
	for i, r := range st.Revisions {
		if r.State != want[i] {
			t.Errorf("revision %d: want %s, got %s", r.Version, want[i], r.State)
		}
	}
	if st.Current != 2 {
		t.Errorf("want current 2, got %d", st.Current)
	}
	cp := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Status, Bundle: sample(t, "shop-checkpoint-v2-v4")})
	if len(cp.Revisions) != 3 || cp.Revisions[0].Version != 2 || cp.Revisions[0].State != "applied" {
		t.Errorf("checkpoint status: want the baseline applied, got %+v", cp.Revisions)
	}

	exec(t, pool, `UPDATE scalars_db.revisions SET checksum = 'x' WHERE version = 2`)
	st, err := run(t, pool, scalarsdb.Job{Action: scalarsdb.Status, Bundle: raw})
	if codeOf(err) != scalarsdb.ChecksumMismatch {
		t.Fatalf("want checksum_mismatch, got %v", err)
	}
	if st == nil || len(st.Revisions) != 1 || st.Revisions[0].Version != 1 {
		t.Fatalf("want the results before the mismatch, got %+v", st)
	}
}

func TestPlanWithDB(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := sample(t, "shop-v0-v4")
	mustRun(t, pool, apply(raw, intp(2)))
	res := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Plan, Bundle: raw})
	if len(res.Revisions) != 2 || res.Revisions[0].Version != 3 || res.Current != 2 {
		t.Fatalf("want v3, v4 planned, got %+v", res)
	}
	if got := versions(rows(t, pool)); len(got) != 2 {
		t.Fatalf("plan changed history: %v", got)
	}
}

func uuidv7Bundle(t *testing.T) []byte {
	return genesis(t, "things", map[string]any{
		"name": "create_thing",
		"up": js(t, `[{"kind":"add_domain","name":"app","contents":{}},
			{"kind":"add_model","domain":"app","name":"thing","definition":{},"index":0},
			{"kind":"add_field","domain":"app","model":"thing","name":"label","definition":"string","index":0},
			{"kind":"set_db","target":{"level":"project"},"key":"id_default","to":"uuidv7"}]`),
		"down": js(t, `[{"kind":"set_db","target":{"level":"project"},"key":"id_default","from":"uuidv7"},
			{"kind":"remove_field","domain":"app","model":"thing","name":"label","definition":"string","index":0},
			{"kind":"remove_model","domain":"app","name":"thing","definition":{},"index":0},
			{"kind":"remove_domain","name":"app","contents":{}}]`),
		"risk":     js(t, `{"up":[[],[],[],[]],"down":[[],["destructive"],["destructive"],[]]}`),
		"snapshot": js(t, `{"app":{"thing":{"label":"string"}},"$db":{"id_default":"uuidv7"}}`),
	})
}

func TestUUIDv7NeedsPG18(t *testing.T) {
	raw := uuidv7Bundle(t)
	t.Run("16", func(t *testing.T) {
		pool := testdb.New(t, url16)
		if _, err := run(t, pool, apply(raw, nil)); codeOf(err) != scalarsdb.UnsupportedServer {
			t.Fatalf("want unsupported_server, got %v", err)
		}
		if got := rows(t, pool); len(got) != 0 || userTables(t, pool) != 0 {
			t.Fatal("want nothing applied")
		}
		untouched(t, pool)
	})
	t.Run("18", func(t *testing.T) {
		pool := testdb.New(t, url18)
		mustRun(t, pool, apply(raw, nil))
		exec(t, pool, `INSERT INTO "app_thing" ("label") VALUES ('x')`)
		if n := count(t, pool, `SELECT count(*) FROM "app_thing" WHERE substr("id"::text, 15, 1) = '7'`); n != 1 {
			t.Fatal("want a uuidv7 id from the default")
		}
	})
}

// TestBackfillValueTypes pins how backfill values are bound: a JSON number
// as its text, a boolean as a bool, a string as a string.
func TestBackfillValueTypes(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := genesis(t, "values",
		map[string]any{
			"name": "create_person",
			"up": js(t, `[{"kind":"add_domain","name":"app","contents":{}},
				{"kind":"add_model","domain":"app","name":"person","definition":{},"index":0},
				{"kind":"add_field","domain":"app","model":"person","name":"name","definition":"string","index":0}]`),
			"down": js(t, `[{"kind":"remove_field","domain":"app","model":"person","name":"name","definition":"string","index":0},
				{"kind":"remove_model","domain":"app","name":"person","definition":{},"index":0},
				{"kind":"remove_domain","name":"app","contents":{}}]`),
			"risk":     js(t, `{"up":[[],[],[]],"down":[["destructive"],["destructive"],[]]}`),
			"snapshot": js(t, `{"app":{"person":{"name":"string"}}}`),
		},
		map[string]any{
			"name": "add_values",
			"up": js(t, `[{"kind":"add_field","domain":"app","model":"person","name":"age","definition":"int32","index":1,"backfill":7},
				{"kind":"add_field","domain":"app","model":"person","name":"active","definition":"boolean","index":2,"backfill":true},
				{"kind":"add_field","domain":"app","model":"person","name":"nick","definition":"string","index":3,"backfill":"it's"}]`),
			"down": js(t, `[{"kind":"remove_field","domain":"app","model":"person","name":"nick","definition":"string","index":3},
				{"kind":"remove_field","domain":"app","model":"person","name":"active","definition":"boolean","index":2},
				{"kind":"remove_field","domain":"app","model":"person","name":"age","definition":"int32","index":1}]`),
			"risk":     js(t, `{"up":[[],[],[]],"down":[["destructive"],["destructive"],["destructive"]]}`),
			"snapshot": js(t, `{"app":{"person":{"name":"string","age":"int32","active":"boolean","nick":"string"}}}`),
		},
	)
	mustRun(t, pool, apply(raw, intp(1)))
	insertPeople(t, pool, 3)
	mustRun(t, pool, apply(raw, nil))
	if n := count(t, pool, `SELECT count(*) FROM "app_person" WHERE "age" = 7 AND "active" AND "nick" = 'it''s'`); n != 3 {
		t.Fatalf("want 3 rows filled, got %d", n)
	}
}

// TestScalarsDowngradeRefused: a database with a newer scalars than this
// build is refused before anything runs, even with SkipScalars.
func TestScalarsDowngradeRefused(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := sample(t, "shop-v0-v4")
	mustRun(t, pool, apply(raw, intp(1)))
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := history.SetScalarsVersion(ctx, tx, "0.99.0"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	skip := apply(raw, nil)
	skip.SkipScalars = true
	jobs := map[string]scalarsdb.Job{
		"apply":    apply(raw, nil),
		"skip":     skip,
		"rollback": {Action: scalarsdb.Rollback, Bundle: raw, To: intp(0), ConfirmDestroy: true},
	}
	for name, job := range jobs {
		if _, err := run(t, pool, job); codeOf(err) != scalarsdb.ScalarsTooOld {
			t.Errorf("%s: want scalars_too_old, got %v", name, err)
		}
	}
	if got := versions(rows(t, pool)); len(got) != 1 {
		t.Errorf("want history at v1 only, got %v", got)
	}
	st, err := history.Load(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if st.ScalarsVersion != "0.99.0" {
		t.Errorf("recorded version changed to %q", st.ScalarsVersion)
	}
}

// TestTwoProjectsRace: the lock is per database, so two projects applying
// to one empty database never both pass the project check.
func TestTwoProjectsRace(t *testing.T) {
	pool := testdb.New(t, url16)
	raws := [][]byte{
		sample(t, "shop-v0-v4"),
		edit(t, sample(t, "shop-v0-v4"), func(top *jsonx.Object) {
			p, _ := top.Get("project")
			p.(*jsonx.Object).Set("id", "id-other")
		}),
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = scalarsdb.Run(context.Background(), apply(raws[i], nil), pool)
		}()
	}
	wg.Wait()
	winner := -1
	for i, err := range errs {
		switch {
		case err == nil:
			if winner != -1 {
				t.Fatal("both projects succeeded")
			}
			winner = i
		case codeOf(err) != scalarsdb.ProjectMismatch:
			t.Fatalf("run %d: want project_mismatch, got %v", i, err)
		}
	}
	if winner == -1 {
		t.Fatalf("no run succeeded: %v", errs)
	}
	st, err := history.Load(context.Background(), pool)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"id-1", "id-other"}[winner]
	if st.ProjectID != want || len(st.Applied) != 4 {
		t.Fatalf("want project %s with 4 rows, got %s with %v", want, st.ProjectID, versions(st.Applied))
	}
}

// untouched fails unless the scalars_db and scalars schemas are absent.
func untouched(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if n := count(t, pool, `SELECT count(*) FROM pg_namespace WHERE nspname IN ('scalars_db', 'scalars')`); n != 0 {
		t.Fatalf("a refusal wrote %d of the scalars_db and scalars schemas", n)
	}
}

// dropName is people's first revision plus a second that removes the name
// field, with risk marks that say nothing about it.
func dropName(t *testing.T) []byte {
	t.Helper()
	v, err := jsonx.Decode(people(t, "x"))
	if err != nil {
		t.Fatal(err)
	}
	revs, _ := v.(*jsonx.Object).Get("revisions")
	r2 := revs.([]any)[1].(*jsonx.Object)
	r2.Set("name", "drop_name")
	r2.Set("up", jsx(t, `[{"kind":"remove_field","domain":"app","model":"person","name":"name","definition":"string","index":0}]`))
	r2.Set("down", jsx(t, `[{"kind":"add_field","domain":"app","model":"person","name":"name","definition":"string","index":0}]`))
	r2.Set("risk", jsx(t, `{"up":[[]],"down":[[]]}`))
	r2.Set("snapshot", jsx(t, `{"app":{"person":{}}}`))
	raw, err := jsonx.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err = bundletest.Rechain(raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func jsx(t *testing.T, s string) any {
	t.Helper()
	v, err := jsonx.Decode([]byte(s))
	if err != nil {
		t.Fatalf("%s: %v", s, err)
	}
	return v
}

// TestUnmarkedDropNeedsConfirm: risk marks are not hashed, so the planner's
// own view decides too. Refused before anything is written, even on an empty
// database.
func TestUnmarkedDropNeedsConfirm(t *testing.T) {
	raw := dropName(t)
	pool := testdb.New(t, url16)
	job := apply(raw, nil)
	job.ConfirmDestroy = false
	if _, err := run(t, pool, job); codeOf(err) != scalarsdb.DestructiveNotConfirmed {
		t.Fatalf("want destructive_not_confirmed, got %v", err)
	}
	if userTables(t, pool) != 0 || len(rows(t, pool)) != 0 {
		t.Fatal("want nothing applied")
	}
	untouched(t, pool)

	mustRun(t, pool, apply(raw, intp(1)))
	if _, err := run(t, pool, job); codeOf(err) != scalarsdb.DestructiveNotConfirmed {
		t.Fatalf("at v1: want destructive_not_confirmed, got %v", err)
	}
	if got := versions(rows(t, pool)); len(got) != 1 {
		t.Fatalf("want history 1, got %v", got)
	}
	mustRun(t, pool, apply(raw, nil))
	if n := count(t, pool, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'app_person' AND column_name = 'name'`); n != 0 {
		t.Fatal("confirmed: want name dropped")
	}
	back := scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(1)}
	mustRun(t, pool, back) // adding the column back is not destructive
	back.To = intp(0)
	if _, err := run(t, pool, back); codeOf(err) != scalarsdb.DestructiveNotConfirmed {
		t.Fatalf("rollback to 0: want destructive_not_confirmed, got %v", err)
	}
}

func TestScalarsMissingLeavesEmptyDBUntouched(t *testing.T) {
	pool := testdb.New(t, url16)
	job := apply(people(t, "x"), nil)
	job.SkipScalars = true
	if _, err := run(t, pool, job); codeOf(err) != scalarsdb.ScalarsMissing {
		t.Fatalf("want scalars_missing, got %v", err)
	}
	if userTables(t, pool) != 0 {
		t.Fatal("want nothing applied")
	}
	untouched(t, pool)
}

// TestNullsAfterBatches: rows written with NULL after the batches are done
// are filled under a lock before SET NOT NULL, so the revision finishes.
func TestNullsAfterBatches(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := people(t, "anon")
	mustRun(t, pool, apply(raw, intp(1)))
	insertPeople(t, pool, 10)

	// The state a run leaves when it stops after the batched segment: the
	// column added, the batches done and recorded (segments 1 and 2 of 3).
	exec(t, pool, `ALTER TABLE "app_person" ADD COLUMN "nick" scalars.string`)
	exec(t, pool, `UPDATE "app_person" SET "nick" = 'anon'`)
	b, err := bundle.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	r2 := b.Revisions[1]
	exec(t, pool, `INSERT INTO scalars_db.revisions (version, revision, name, checksum, segments_done, partial)
		VALUES (2, $1, $2, $3, 2, true)`, r2.Revision, r2.Name, r2.Checksum)
	exec(t, pool, `INSERT INTO "app_person" ("id", "name") VALUES ('0190a0f0-0000-7000-8000-0000000000ff', 'late')`)

	res := mustRun(t, pool, apply(raw, nil))
	if res.Current != 2 {
		t.Fatalf("want at 2, got %+v", res)
	}
	if n := count(t, pool, `SELECT count(*) FROM "app_person" WHERE "nick" = 'anon'`); n != 11 {
		t.Errorf("want 11 rows filled, got %d", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'app_person' AND column_name = 'nick' AND is_nullable = 'NO'`); n != 1 {
		t.Error("want nick NOT NULL")
	}
}

func TestPlanReportsUnmarkedDrop(t *testing.T) {
	res, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.Plan, Bundle: dropName(t)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Revisions) != 2 || res.Revisions[0].Destructive || !res.Revisions[1].Destructive {
		t.Fatalf("want v1 safe, v2 destructive, got %+v", res.Revisions)
	}
}

func TestPlanRollback(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := sample(t, "shop-v0-v4")
	mustRun(t, pool, apply(raw, nil))
	before := rows(t, pool)
	res := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.PlanRollback, Bundle: raw, To: intp(2)})
	if res.Action != scalarsdb.PlanRollback || res.Current != 4 || len(res.Revisions) != 2 ||
		res.Revisions[0].Version != 4 || res.Revisions[1].Version != 3 {
		t.Fatalf("want v4, v3 newest first at current 4, got %+v", res)
	}
	for _, r := range res.Revisions {
		if !r.Destructive || r.SQL == "" || r.State != scalarsdb.StateApplied {
			t.Errorf("v%d: %+v", r.Version, r)
		}
	}
	if got := rows(t, pool); len(got) != len(before) {
		t.Fatalf("plan_rollback changed history: %v", versions(got))
	}
	if _, err := run(t, pool, scalarsdb.Job{Action: scalarsdb.PlanRollback, Bundle: raw}); err == nil {
		t.Error("plan_rollback without To: want an error")
	}
	// the SQL is what Rollback then runs
	back := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(2), ConfirmDestroy: true})
	if len(back.Revisions) != len(res.Revisions) {
		t.Fatalf("rollback ran %d revisions, previewed %d", len(back.Revisions), len(res.Revisions))
	}
	for i := range back.Revisions {
		if back.Revisions[i].SQL != res.Revisions[i].SQL {
			t.Errorf("v%d: rollback ran different SQL than previewed", back.Revisions[i].Version)
		}
	}
	none := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.PlanRollback, Bundle: raw, To: intp(2)})
	if len(none.Revisions) != 0 {
		t.Fatalf("at target: want nothing, got %+v", none.Revisions)
	}
}

func TestPlanRollbackUnmarkedDrop(t *testing.T) {
	raw := dropName(t)
	pool := testdb.New(t, url16)
	mustRun(t, pool, apply(raw, nil))
	to1 := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.PlanRollback, Bundle: raw, To: intp(1)})
	if len(to1.Revisions) != 1 || to1.Revisions[0].Destructive {
		t.Fatalf("to 1: adding the column back is not destructive, got %+v", to1.Revisions)
	}
	to0 := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.PlanRollback, Bundle: raw, To: intp(0)})
	if len(to0.Revisions) != 2 || !to0.Revisions[1].Destructive {
		t.Fatalf("to 0: v1 down drops the table, got %+v", to0.Revisions)
	}
}

func TestPlanRollbackPartialRefused(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := sample(t, "shop-v0-v4")
	mustRun(t, pool, apply(raw, nil))
	exec(t, pool, `UPDATE scalars_db.revisions SET partial = true WHERE version = 4`)
	before := rows(t, pool)
	if _, err := run(t, pool, scalarsdb.Job{Action: scalarsdb.PlanRollback, Bundle: raw, To: intp(2)}); codeOf(err) != scalarsdb.PartialRevision {
		t.Fatalf("want partial_revision, got %v", err)
	}
	after := rows(t, pool)
	if len(after) != len(before) || !after[len(after)-1].Partial {
		t.Fatalf("plan_rollback changed history: %v", versions(after))
	}
}

// A revision with only a virtual model has nothing to run, but is recorded;
// making a table virtual drops it, so it needs ConfirmDestroy.
func TestVirtualModels(t *testing.T) {
	for _, url := range []string{url16, url18} {
		t.Run(url, func(t *testing.T) {
			pool := testdb.New(t, url)
			const form = `"form": {"$kind": "virtual", "mail": "email", "note": "string"}`
			add := js(t, `{"kind": "add_model", "domain": "app", "name": "form", "definition": {"$kind": "virtual", "mail": "email", "note": "string"}, "index": 1}`)
			remove := js(t, `{"kind": "remove_model", "domain": "app", "name": "form", "definition": {"$kind": "virtual", "mail": "email", "note": "string"}, "index": 1}`)
			none := func(up, down []any) map[string]any {
				return map[string]any{"up": lists(len(up)), "down": lists(len(down))}
			}
			rev := func(up, down []any, snapshot string) map[string]any {
				return map[string]any{"up": up, "down": down, "risk": none(up, down), "snapshot": js(t, snapshot)}
			}
			raw := genesis(t, "virtual",
				rev([]any{js(t, `{"kind": "add_domain", "name": "app", "contents": {"m": {"x": "string"}}}`)},
					[]any{js(t, `{"kind": "remove_domain", "name": "app", "contents": {"m": {"x": "string"}}}`)},
					`{"app": {"m": {"x": "string"}}}`),
				rev([]any{add}, []any{remove}, `{"app": {"m": {"x": "string"}, `+form+`}}`),
				rev([]any{js(t, `{"kind": "set_model_kind", "domain": "app", "model": "m", "from": "table", "to": "virtual"}`)},
					[]any{js(t, `{"kind": "set_model_kind", "domain": "app", "model": "m", "from": "virtual", "to": "table"}`)},
					`{"app": {"m": {"$kind": "virtual", "x": "string"}, `+form+`}}`))
			before := 0
			mustRun(t, pool, apply(raw, intp(1)))
			before = userTables(t, pool)
			mustRun(t, pool, apply(raw, intp(2)))
			if got := versions(rows(t, pool)); len(got) != 2 || userTables(t, pool) != before {
				t.Fatalf("history %v, %d tables, want 2 and %d", got, userTables(t, pool), before)
			}
			job := apply(raw, nil)
			job.ConfirmDestroy = false
			if _, err := run(t, pool, job); codeOf(err) != scalarsdb.DestructiveNotConfirmed {
				t.Fatalf("want destructive_not_confirmed, got %v", err)
			}
			mustRun(t, pool, apply(raw, nil))
			if tableExists(t, pool, "app_m") {
				t.Fatal("the table of a virtual model is still there")
			}
			mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(1), ConfirmDestroy: true})
			if got := versions(rows(t, pool)); len(got) != 1 || !tableExists(t, pool, "app_m") {
				t.Fatalf("after the rollback: history %v", got)
			}
		})
	}
}

func TestEmailsAreLowercase(t *testing.T) {
	pool := testdb.New(t, url16)
	raw := genesis(t, "mail", map[string]any{
		"up":       []any{js(t, `{"kind": "add_domain", "name": "app", "contents": {"m": {"mail": "email"}}}`)},
		"down":     []any{js(t, `{"kind": "remove_domain", "name": "app", "contents": {"m": {"mail": "email"}}}`)},
		"risk":     map[string]any{"up": lists(1), "down": lists(1)},
		"snapshot": js(t, `{"app": {"m": {"mail": "email"}}}`),
	})
	mustRun(t, pool, apply(raw, nil))
	const insert = `INSERT INTO app_m (id, mail) VALUES ($1, $2)`
	exec(t, pool, insert, "0190a0f0-0000-7000-8000-000000000001", "ada@example.com")
	if _, err := pool.Exec(t.Context(), insert, "0190a0f0-0000-7000-8000-000000000002", "Ada@example.com"); err == nil {
		t.Fatal("an email with capitals was stored")
	}
}

// lists is n empty risk lists.
func lists(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = []any{}
	}
	return out
}

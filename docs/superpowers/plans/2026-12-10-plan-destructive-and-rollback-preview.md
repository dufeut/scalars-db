# Plan reports destructive revisions; rollback preview — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let a caller learn, before running, which revisions need confirmation, for apply and for rollback, so the private backend can warn users before data is lost.

**Architecture:** One helper decides "needs confirmation" exactly as the refusals do today; Plan results carry it per revision. A new action, `PlanRollback`, reuses the rollback's unit selection (split out of `rollback`) without taking the lock or writing anything, like `Plan` with a database.

**Tech Stack:** Go 1.25, pgx v5, cobra (CLI).

**Spec:** `../scalars-backend/docs/superpowers/specs/2026-12-10-migration-service-design.md`, section "Change in scalars-db (first)".

## Global Constraints

- The core never prints, exits, parses flags or reads the environment.
- Refusals write nothing; `PlanRollback` writes nothing at all (it reads state with `peek`, never `lockAndLoad`).
- "Needs confirmation" means exactly what makes Run refuse with `destructive_not_confirmed`: the revision's risk mark in that direction (`rev.Destructive(down)`) or the planner's `plan.Destructive`. One function decides it for refusals and reports.
- JSON keys stay snake_case; `Result.Revisions` is never `null`.
- Git flow from `CLAUDE.md`: branch `feat/plan-destructive`, unit and integration tests, merge into `main`, push, delete the branch.

## Review Focus

- A revision with no risk mark that still drops a column (the `dropName` bundle) must report `destructive: true` in Plan; the marks alone are not enough. Test in Task 1.
- `PlanRollback` on a database with a partial revision must refuse with `partial_revision`, the same as Rollback, and change nothing. Test in Task 2.
- `PlanRollback` to a target at or above the current version returns no revisions and no error, like Rollback. Test in Task 2.
- `PlanRollback` without a pool or without `To` returns a plain error, like Rollback. Test in Task 2.
- Plan's flag for a partial revision covers the whole revision, not only the unfinished segments (the refusal does the same). Covered by sharing the helper; no extra test.

---

### Task 1: `Destructive` on revision results, set by Plan

**Files:**
- Modify: `job.go` (RevisionResult, revisionJSON, MarshalJSON, UnmarshalJSON)
- Modify: `run.go` (new helper `needsConfirm`)
- Modify: `run_apply.go` (refusal uses the helper; `plan` and `applyUnit` set the field)
- Modify: `run_rollback.go` (refusal uses the helper; `rollbackUnit` sets the field)
- Modify: `cmd/scalars-db/main.go` (`printResult` marks destructive revisions in plan output)
- Test: `scalarsdb_test.go`, `scalarsdb_integration_test.go`, `run_server_test.go`, `cmd/scalars-db/main_test.go`

**Interfaces:**
- Produces: `RevisionResult.Destructive bool`, JSON key `destructive`; `func needsConfirm(u *unit, down bool) bool` in `run.go` (true when `u.rev != nil && u.rev.Destructive(down)` or `u.plan.Destructive`).

- [ ] **Step 1: Write the failing tests**

In `scalarsdb_test.go`:

```go
func TestPlanReportsDestructive(t *testing.T) {
	res, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.Plan, Bundle: sample(t, "shop-v0-v4")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []bool{false, false, true, true} // v3 drops status, v4 restores v2
	for i, r := range res.Revisions {
		if r.Destructive != want[i] {
			t.Errorf("v%d: destructive %v, want %v", r.Version, r.Destructive, want[i])
		}
	}
}
```

In `run_server_test.go`, extend the JSON test (or add `TestRevisionJSONHasDestructive`): marshal `RevisionResult{Version: 3, Destructive: true}` and assert the output contains `"destructive":true`; unmarshal it back and assert `Destructive` is true.

In `scalarsdb_integration_test.go`, next to `TestUnmarkedDropNeedsConfirm`:

```go
func TestPlanReportsUnmarkedDrop(t *testing.T) {
	res, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.Plan, Bundle: dropName(t)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Revisions) != 2 || res.Revisions[0].Destructive || !res.Revisions[1].Destructive {
		t.Fatalf("want v1 safe, v2 destructive, got %+v", res.Revisions)
	}
}
```

In `cmd/scalars-db/main_test.go`: `plan` of `shop-v0-v4` (offline) prints `-- revision 3 drop_status_add_note (destructive)` and `-- revision 1 create_shop` without the suffix.

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./... -run 'Destructive|JSON|Plan'` and `go test -tags=integration . -run TestPlanReportsUnmarkedDrop` (with `SCALARS_DB_TEST_URL` set, see `docs/HANDOFF.md`).
Expected: compile error, `Destructive` undefined.

- [ ] **Step 3: Implement**

Add `Destructive bool` to `RevisionResult` (doc: "Destructive: running this revision in this direction needs ConfirmDestroy; set by Plan, PlanRollback, Apply and Rollback") and to `revisionJSON` as `destructive`, through both (un)marshal functions. Add `needsConfirm` to `run.go`; replace the two inline conditions in `apply` and `rollback` with it. Set the field in `plan` (`needsConfirm(u, false)`), `applyUnit` and `rollbackUnit`. In `printResult`'s Plan case append ` (destructive)` to the header line when set.

- [ ] **Step 4: Run the tests**

Run: `go test ./...` then `go test -tags=integration ./...`
Expected: all PASS. If a CLI JSON golden or snapshot differs only by the new key, update it and say so in the commit.

- [ ] **Step 5: Commit**

```bash
git add job.go run.go run_apply.go run_rollback.go cmd/scalars-db/main.go *_test.go cmd/scalars-db/main_test.go
git commit -m "feat: plan reports which revisions need confirmation"
```

### Task 2: `PlanRollback` action

**Files:**
- Modify: `job.go` (new Action constant, Job.To doc)
- Modify: `run.go` (`Run` dispatch and validation)
- Modify: `run_rollback.go` (split `rollbackUnits`, add `planRollback`)
- Modify: `cmd/scalars-db/main.go` (new command `plan-rollback`, needs `--db` and `--to`)
- Test: `scalarsdb_test.go`, `scalarsdb_integration_test.go`, `cmd/scalars-db/main_integration_test.go`

**Interfaces:**
- Consumes: `needsConfirm` (Task 1).
- Produces: `const PlanRollback Action = "plan_rollback"`; `func (r *runner) rollbackUnits(st *history.State) ([]*unit, error)` returning the units Rollback runs, newest first, already planned down (empty slice, nil error when nothing is above `To`); Result for PlanRollback: `Action: PlanRollback`, `Current: current(st)`, one RevisionResult per unit with `State: StateApplied` (or `StatePartial` never occurs: partial refuses), `SQL` = down SQL, `Destructive = needsConfirm(u, true)`.

- [ ] **Step 1: Write the failing tests**

In `scalarsdb_test.go`:

```go
func TestPlanRollbackNeedsDBAndTo(t *testing.T) {
	_, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.PlanRollback, Bundle: sample(t, "shop-v0-v4"), To: intp(0)}, nil)
	if err == nil || !strings.Contains(err.Error(), "needs a database") {
		t.Fatalf("want needs a database, got %v", err)
	}
}
```

(`intp` lives in the integration file; add a local helper or inline `&to` if the unit file lacks one.) In `scalarsdb_integration_test.go`:

```go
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
	// the SQL is what Rollback then runs
	back := mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(2), ConfirmDestroy: true})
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
```

Plus `TestPlanRollbackPartialRefused`: reuse the setup `TestBackfillResume` uses to leave a partial revision (or the existing partial-state helper), run PlanRollback, assert `codeOf(err) == scalarsdb.PartialRevision` and history unchanged.

In `cmd/scalars-db/main_integration_test.go`: `plan-rollback --to 2` against a database at v4 prints `-- revision 4 restore_v2 (destructive)` before `-- revision 3 ...`; `plan-rollback` without `--to` is a usage error (exit code of usage errors).

- [ ] **Step 2: Run them and see them fail**

Run: `go test ./... -run PlanRollback` and `go test -tags=integration ./... -run PlanRollback`
Expected: compile error, `PlanRollback` undefined.

- [ ] **Step 3: Implement**

`job.go`: add `PlanRollback` with doc "returns the down SQL Rollback to Job.To would run, newest first, without running it or taking the lock; needs a database". Update the `To` doc: required for Rollback and PlanRollback.
`run.go`: `PlanRollback` joins the actions that need a pool, and the `To == nil` check covers it; dispatch to `r.planRollback(ctx)`.
`run_rollback.go`: move everything from `to, start := ...` through `r.planUnits(units, true)` into `rollbackUnits(st)`; `rollback` calls it after `lockAndLoad`, then keeps its refusal (via `needsConfirm`), `checkServer`, `prepare` and loop unchanged; `planRollback` calls `r.peek(ctx)` then `rollbackUnits` and builds the Result. `rollback`'s early return for an empty range stays (return `res` when `len(units) == 0`).
`cmd/scalars-db/main.go`: add `{scalarsdb.PlanRollback, "Print the SQL rollback to --to would run", true, false}` with `Use` `plan-rollback <bundle>` (the command name uses a dash; the action value keeps the underscore), extend the "needs --to" check to it, and print it with the Plan branch of `printResult`.

- [ ] **Step 4: Run the tests**

Run: `go test ./...` then `go test -tags=integration ./...`
Expected: all PASS, including the existing rollback tests (the split must not change Rollback's behaviour).

- [ ] **Step 5: Commit**

```bash
git add job.go run.go run_rollback.go cmd/scalars-db/main.go *_test.go cmd/scalars-db/*_test.go
git commit -m "feat: plan_rollback previews a rollback without running it"
```

### Task 3: Docs and release

**Files:**
- Modify: `README.md` (plan output marks destructive revisions; `plan-rollback` command)
- Modify: `docs/HANDOFF.md` (current state: core + CLI + this change, BSD-3-Clause, the backend lives in `dufeut/scalars-backend`; drop "Next: the worker and agent shells" and the stale `feat/core-and-cli` line; add the rule "Plan, PlanRollback and the refusals share `needsConfirm`")

- [ ] **Step 1: Update both files**
- [ ] **Step 2: Run `go test ./...` and `go test -tags=integration ./...`; expect PASS**
- [ ] **Step 3: Commit, merge `feat/plan-destructive` into `main`, push, delete the branch**
- [ ] **Step 4: Tag `v0.1.0` and push the tag, so the backend can depend on a version** (ask the owner first: tagging is outward-facing)

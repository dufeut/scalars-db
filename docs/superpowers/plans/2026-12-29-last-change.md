# `last_change` Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:executing-plans. Steps use checkboxes.

**Goal:** a field that holds when, or by whom, listed fields of its row were last changed.

**Architecture:** read beside the settings on a status (`internal/models/status.go`), as `StatusRules.Last`. A new row gets its value from a
column default (`now()`, or `scalars_api.signed_in()` as `created_by`); a change from the function behind `scalars_2_since`. The connection
of a run says so in the setting `scalars_db.run`, and then nothing is filled in.

**Tech Stack:** Go, Postgres 16 and 18. **Spec:** `docs/superpowers/specs/2026-12-29-last-change-design.md`

## Global Constraints

- Projects without the setting keep the same SQL and checksums: golden files don't change.
- Runs on Postgres 16 and 18, with and without access rules.
- No expressions in the JSON: a list of fields, or `"any"`.

## Review Focus

- The person who last edited leaves the workspace: their id stays (Task 2).
- A duration set from 1 day to 24 hours counts as a change, as for `change` (Task 2).
- Two versions in one run, the first renaming a listed field, the second with a backfill (Task 2).
- A listed field that is an embedded model stored as columns: any of its columns counts (Task 2).
- Several edits of one row in one upsert, or an upsert that changes nothing (Task 2).

## Tasks

### Task 1: the models

**Files:** `internal/models/status.go`, `access.go`, `step.go`, `dbsettings.go` (through `statusFieldKeys`), `contract/*`, tests beside them.

**Produces:** `type LastChange struct { Field string; Who bool; Fields []string }` (`Fields` nil for `"any"`), `StatusRules.Last []LastChange`.

- [ ] Tests: what fits; each refusal of the design; renames there and back; a listed field can't be removed; `set_db` with a list and `"any"`; the schema agrees.
- [ ] Reader, renames, step, contract. `go test ./internal/models ./contract` passes. Commit.

### Task 2: the database

**Files:** `internal/physical/build.go` (columns in place of fields, defaults), `internal/sqlplan/status.go`, `status_plan.go`, `defaults.go`, `internal/history/lock.go`, tests.

- [ ] Integration test `TestLastChange` on both servers: the table "Who counts", the Review Focus, two people saving at once, add and remove the setting, no drift.
- [ ] Build it. Golden files unchanged, a new one for the wiki's page. Commit.

### Task 3: attack, breaks, page

**Files:** `internal/attack/status.go`, `samples.go`, `scalarsdb_breaks_integration_test.go`, `docs/access.md`, `CHANGELOG.md`, `docs/HANDOFF.md`, `contract/README.md`.

- [ ] Breaks first: the trigger is gone, a listed field is forgotten. Then `attack` finds both.
- [ ] Docs. The full suite passes: `go test ./...`, `-tags=integration`, `-tags=http`. Commit.

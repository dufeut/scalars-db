package scalarsdb

import (
	"log/slog"
	"time"
)

// Action is what a Job does.
type Action string

const (
	// Apply runs the pending revisions up to Job.To (or the bundle's to).
	Apply Action = "apply"
	// Rollback runs the down steps of each applied revision after Job.To,
	// newest first.
	Rollback Action = "rollback"
	// Status reports each revision of the bundle as applied, partial or
	// pending.
	Status Action = "status"
	// Plan returns the SQL Apply would run, without running it.
	Plan Action = "plan"
	// Check verifies the bundle; it needs no database.
	Check Action = "check"
)

// DefaultLockTimeout is how long a run waits for another run on the same
// database when Job.LockTimeout is 0.
const DefaultLockTimeout = 30 * time.Second

// Job is one unit of work.
type Job struct {
	Action Action
	// Bundle is the raw scalars-migrations/1 JSON.
	Bundle []byte
	// To is the target version. nil means the bundle's to for Apply and Plan;
	// Rollback requires it.
	To *int
	// ConfirmDestroy allows steps marked destructive (risk.up for Apply,
	// risk.down for Rollback).
	ConfirmDestroy bool
	// SkipScalars leaves installing the scalars schema to the customer; the
	// run then only checks that it exists.
	SkipScalars bool
	// LockTimeout bounds the wait for the database lock; 0 means
	// DefaultLockTimeout.
	LockTimeout time.Duration
	// OnEvent receives progress events, from the goroutine that called Run.
	// nil means no events.
	OnEvent func(Event)
	// Logger receives log lines; nil discards them.
	Logger *slog.Logger
}

// EventKind names an event.
type EventKind string

const (
	// ScalarsInstalled: the scalars schema was installed or upgraded.
	ScalarsInstalled EventKind = "scalars_installed"
	// RevisionStarted: a revision (or the baseline) starts to apply or roll back.
	RevisionStarted EventKind = "revision_started"
	// BackfillProgress: a backfill batch finished; Rows is the number of rows
	// the batched statement has changed so far in this run.
	BackfillProgress EventKind = "backfill_progress"
	// RevisionDone: a revision was applied or rolled back and recorded.
	RevisionDone EventKind = "revision_done"
	// Failed: a revision failed; Err is the error Run returns.
	Failed EventKind = "failed"
)

// Event reports progress while a run works.
type Event struct {
	Kind     EventKind
	Version  int
	Revision string
	Rows     int64
	Err      error
}

// Revision states in RevisionResult.State.
const (
	StateApplied    = "applied"
	StatePending    = "pending"
	StatePartial    = "partial"
	StateRolledBack = "rolled_back"
)

// Result is what a run did or found.
type Result struct {
	Action Action
	// Current is the version the database is fully at after the run (the
	// latest complete revision; 0 when none). For Plan without a database it
	// is the bundle's start; for Check it is 0.
	Current int
	// Revisions: for Apply, those applied; for Rollback, those rolled back,
	// newest first; for Plan, those Apply would run; for Status, every
	// revision of the bundle (the baseline first, for a checkpoint bundle).
	Revisions []RevisionResult
}

// RevisionResult is one revision of a Result. The baseline of a checkpoint
// bundle has an empty Revision and the Name "baseline".
type RevisionResult struct {
	Version        int
	Revision, Name string
	// State is applied, pending, partial or rolled_back.
	State string
	// SQL is what ran (Apply, Rollback) or would run (Plan), as sqlplan.Text
	// writes it; empty for Status.
	SQL      string
	Duration time.Duration
}

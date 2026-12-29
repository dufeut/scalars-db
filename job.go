package scalarsdb

import (
	"encoding/json"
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
	// PlanRollback returns the down SQL Rollback to Job.To would run, newest
	// first, without running it or taking the lock; it needs a database.
	PlanRollback Action = "plan_rollback"
	// Drift compares the database's tables with the models at the version it
	// is at, to find what was changed by hand (Result.Differences). It changes
	// nothing and takes no lock on the tables, but needs the TEMPORARY
	// privilege, and CREATE on the database when there are access rules.
	Drift Action = "drift"
	// Attack fills an empty database with orgs, people and rows, tries as each
	// of them everything the rules should refuse and everything the roles of
	// Job.Roles allow, and rolls it all back (Result.Findings). It is for a
	// throwaway database made from the same bundle, not for one in use.
	Attack Action = "attack"
	// Check verifies the bundle; it needs no database.
	Check Action = "check"
)

// DefaultLockTimeout is how long a run waits for another run on the same
// database when Job.LockTimeout is 0.
const DefaultLockTimeout = 30 * time.Second

// DefaultTableLockTimeout is how long a statement waits for a table or row
// lock when Job.TableLockTimeout is 0. It is short because the app's own
// queries on the table queue behind a waiting schema change.
const DefaultTableLockTimeout = 5 * time.Second

// Job is one unit of work.
type Job struct {
	Action Action
	// Bundle is the raw scalars-migrations/1 JSON.
	Bundle []byte
	// To is the target version. nil means the bundle's to for Apply and Plan;
	// Rollback and PlanRollback require it.
	To *int
	// ConfirmDestroy allows destructive revisions: steps marked destructive
	// (risk.up for Apply, risk.down for Rollback), or a plan that drops a
	// table, column or type or changes a column's type (the marks are not
	// covered by the checksum, so the plan is checked too).
	ConfirmDestroy bool
	// SkipScalars leaves installing the scalars schema to the customer; the
	// run then only checks that a scalars schema exists, not its version.
	SkipScalars bool
	// UserRole is the signed-in role of the API, Issuer whose tokens to trust
	// and Audience what the app is called in them. A project with access rules
	// needs them the first time; the database remembers them. Later, Issuer and
	// Audience change what is remembered, and UserRole can't.
	UserRole, Issuer, Audience string
	// Roles is a scalars-roles/1 file, for Attack, which needs one.
	Roles []byte
	// Samples gives Attack values for fields for which no example of the
	// type fits: a JSON object of "domain:model.field" to a list of values.
	Samples []byte
	// LockTimeout bounds the wait for a connection of the pool and the
	// database lock together; 0 means DefaultLockTimeout.
	LockTimeout time.Duration
	// TableLockTimeout bounds each statement's wait for a table or row lock
	// held by other work on the database; past it the run fails with
	// TableLocked and can be run again. 0 means DefaultTableLockTimeout.
	TableLockTimeout time.Duration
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
	Action Action `json:"action"`
	// Current is the version the database is fully at after the run (the
	// latest complete revision; 0 when none). For Plan without a database it
	// is the bundle's start; for Check it is 0.
	Current int `json:"current"`
	// Revisions: for Apply, those applied; for Rollback, those rolled back,
	// newest first; for Plan, those Apply would run; for PlanRollback, those
	// Rollback would roll back, newest first; for Status, every
	// revision of the bundle (the baseline first, for a checkpoint bundle).
	Revisions []RevisionResult `json:"revisions"`
	// Differences: for Drift, what the database has otherwise than the models.
	Differences []Difference `json:"differences,omitempty"`
	// Findings: for Attack, what is open and should not be, or the reverse,
	// after Tried tries.
	Findings []Finding `json:"findings,omitempty"`
	Tried    int       `json:"tried,omitempty"`
	// Warnings: for Check, what an API over the last version's tables can't do
	// as one may expect; for Attack, which rules on a status it could not try,
	// and why. Only for a project with access rules.
	Warnings []string `json:"warnings,omitempty"`
}

// Finding is one thing an Attack found. Role is who did it, Table is quoted as
// in the SQL.
type Finding struct {
	Role   string `json:"role"`
	Action string `json:"action"`
	Table  string `json:"table"`
	What   string `json:"what"`
}

// Difference is one thing the database has otherwise than the models at its
// version. State is missing, extra or changed; Kind is table, column,
// constraint, index or enum, and with access rules also rule, right (Name is
// who has it, and the column in brackets), row_rules, function, trigger,
// relation (one beside the models that the signed-in role reaches) or role.
// Table is quoted as in the SQL, the function for a right on one, and empty
// for what is in no table. Want is what the models need, empty for an extra; Have is what the
// database has, empty for a missing one.
type Difference struct {
	State string `json:"state"`
	Kind  string `json:"kind"`
	Table string `json:"table"`
	Name  string `json:"name"`
	Want  string `json:"want"`
	Have  string `json:"have"`
}

// UnknownRows is Drop.Rows when the rows were not counted.
const UnknownRows = -1

// Drop is a table, or a column of one, that a revision drops with its data.
// The names are quoted as in the SQL. Rows is how many the table has now: an
// estimate when Estimated, and UnknownRows without a database, for a table
// that is not there yet, or when it could not be read.
type Drop struct {
	Table     string `json:"table"`
	Column    string `json:"column,omitempty"`
	Rows      int64  `json:"rows"`
	Estimated bool   `json:"estimated,omitempty"`
}

// Rewrite is a column that a revision adds, or changes the type of, by
// rewriting its whole table: the app's reads and writes on the table wait
// meanwhile, longer the larger it is. Column is its name afterwards; the rest
// is as in Drop.
type Rewrite struct {
	Table     string `json:"table"`
	Column    string `json:"column"`
	Rows      int64  `json:"rows"`
	Estimated bool   `json:"estimated,omitempty"`
}

// MarshalJSON writes revisions as [] when there are none, never null.
func (r Result) MarshalJSON() ([]byte, error) {
	type plain Result
	if r.Revisions == nil {
		r.Revisions = []RevisionResult{}
	}
	if r.Action == Drift { // [] when there are none: nothing differs
		if r.Differences == nil {
			r.Differences = []Difference{}
		}
		return json.Marshal(struct {
			plain
			Differences []Difference `json:"differences"`
		}{plain(r), r.Differences})
	}
	if r.Action == Attack {
		if r.Findings == nil {
			r.Findings = []Finding{}
		}
		return json.Marshal(struct {
			plain
			Findings []Finding `json:"findings"`
		}{plain(r), r.Findings})
	}
	return json.Marshal(plain(r))
}

// RevisionResult is one revision of a Result. The baseline of a checkpoint
// bundle has an empty Revision and the Name "baseline".
type RevisionResult struct {
	Version        int    `json:"version"`
	Revision, Name string `json:"-"`
	// State is applied, pending, partial or rolled_back.
	State string `json:"state"`
	// SQL is what ran (Apply, Rollback) or would run (Plan, PlanRollback), as sqlplan.Text
	// writes it; empty for Status.
	SQL string `json:"sql"`
	// Destructive: running this revision in this direction needs
	// ConfirmDestroy; set by Plan, PlanRollback, Apply and Rollback.
	Destructive bool `json:"destructive"`
	// Drops is what goes with its data; set by Plan and PlanRollback.
	Drops []Drop `json:"-"`
	// Rewrites is what rewrites a table there is already; set by Plan and
	// PlanRollback.
	Rewrites []Rewrite     `json:"-"`
	Duration time.Duration `json:"-"`
}

// revisionJSON is the stable JSON form of a RevisionResult: snake_case keys
// and the duration as integer milliseconds.
type revisionJSON struct {
	Version     int       `json:"version"`
	Revision    string    `json:"revision"`
	Name        string    `json:"name"`
	State       string    `json:"state"`
	SQL         string    `json:"sql"`
	Destructive bool      `json:"destructive"`
	Drops       []Drop    `json:"drops,omitempty"`
	Rewrites    []Rewrite `json:"rewrites,omitempty"`
	DurationMS  int64     `json:"duration_ms"`
}

// MarshalJSON writes the stable JSON form (duration_ms is whole milliseconds).
func (r RevisionResult) MarshalJSON() ([]byte, error) {
	return json.Marshal(revisionJSON{r.Version, r.Revision, r.Name, r.State, r.SQL, r.Destructive, r.Drops, r.Rewrites, r.Duration.Milliseconds()})
}

// UnmarshalJSON reads the form MarshalJSON writes.
func (r *RevisionResult) UnmarshalJSON(b []byte) error {
	var j revisionJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	*r = RevisionResult{j.Version, j.Revision, j.Name, j.State, j.SQL, j.Destructive, j.Drops, j.Rewrites, time.Duration(j.DurationMS) * time.Millisecond}
	return nil
}

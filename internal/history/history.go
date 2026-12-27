// Package history keeps what has been applied in the scalars_db schema.
package history

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Querier is satisfied by *pgxpool.Pool and pgx.Tx.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Applied is one row of scalars_db.revisions.
type Applied struct {
	Version      int
	SegmentsDone int
	Revision     string
	Name         string
	Checksum     string
	Plan         string // fingerprint of the segments done; "" from v0.1.0
	Partial      bool
	Baseline     bool
	AppliedAt    time.Time
	Duration     time.Duration // time spent so far, over every run that worked on it
}

// State is what the database says has been applied.
type State struct {
	ProjectID      string
	ProjectName    string
	ScalarsVersion string
	Applied        []Applied // ordered by version
	Outdated       bool      // the tables lack a column Ensure adds
}

const ensureSQL = `
CREATE SCHEMA IF NOT EXISTS scalars_db;
CREATE TABLE IF NOT EXISTS scalars_db.project (
  one boolean PRIMARY KEY DEFAULT true CHECK (one),
  id text NOT NULL, name text NOT NULL, scalars_version text);
CREATE TABLE IF NOT EXISTS scalars_db.revisions (
  version integer PRIMARY KEY, revision text NOT NULL, name text NOT NULL,
  checksum text NOT NULL, segments_done integer NOT NULL,
  partial boolean NOT NULL, baseline boolean NOT NULL DEFAULT false,
  applied_at timestamptz NOT NULL DEFAULT pg_catalog.now(), duration_ms bigint NOT NULL DEFAULT 0,
  plan text);
ALTER TABLE scalars_db.revisions ADD COLUMN IF NOT EXISTS plan text;
`

// Ensure creates the scalars_db schema and tables if missing, and adds the
// columns tables from an older version lack; e is a pool or a transaction.
func Ensure(ctx context.Context, e execer) error {
	return wrap("create the history tables", exec(ctx, e, ensureSQL))
}

// Exists reports whether the history tables exist.
func Exists(ctx context.Context, q Querier) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT pg_catalog.to_regclass('scalars_db.project') IS NOT NULL
		AND pg_catalog.to_regclass('scalars_db.revisions') IS NOT NULL`).Scan(&ok)
	return ok, wrap("look for the history tables", err)
}

// Load reads the project row and every applied revision, also from tables an
// older version made (Outdated).
func Load(ctx context.Context, q Querier) (*State, error) {
	st := &State{}
	var sv *string
	err := q.QueryRow(ctx, `SELECT id, name, scalars_version FROM scalars_db.project`).Scan(&st.ProjectID, &st.ProjectName, &sv)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, wrap("read the project", err)
	}
	if sv != nil {
		st.ScalarsVersion = *sv
	}
	if err := q.QueryRow(ctx, `SELECT NOT EXISTS (SELECT FROM pg_attribute
		WHERE attrelid = 'scalars_db.revisions'::regclass AND attname = 'plan' AND NOT attisdropped)`).Scan(&st.Outdated); err != nil {
		return nil, wrap("read the history's columns", err)
	}
	plan := "coalesce(plan, '')"
	if st.Outdated {
		plan = "''"
	}
	rows, err := q.Query(ctx, `SELECT version, segments_done, revision, name, checksum, partial, baseline, applied_at, duration_ms, `+plan+`
		FROM scalars_db.revisions ORDER BY version`)
	if err != nil {
		return nil, wrap("read the revisions", err)
	}
	defer rows.Close()
	for rows.Next() {
		var a Applied
		var ms int64
		if err := rows.Scan(&a.Version, &a.SegmentsDone, &a.Revision, &a.Name, &a.Checksum, &a.Partial, &a.Baseline, &a.AppliedAt, &ms, &a.Plan); err != nil {
			return nil, wrap("read the revisions", err)
		}
		a.Duration = time.Duration(ms) * time.Millisecond
		st.Applied = append(st.Applied, a)
	}
	if err := rows.Err(); err != nil {
		return nil, wrap("read the revisions", err)
	}
	return st, nil
}

// SetProject records the project identity (insert or update the single row).
func SetProject(ctx context.Context, tx pgx.Tx, id, name string) error {
	return wrapExec(ctx, tx, "record the project", `INSERT INTO scalars_db.project (id, name) VALUES ($1, $2)
		ON CONFLICT (one) DO UPDATE SET id = EXCLUDED.id, name = EXCLUDED.name`, id, name)
}

// SetScalarsVersion records the scalars version of the last applied revision.
func SetScalarsVersion(ctx context.Context, tx pgx.Tx, v string) error {
	return wrapExec(ctx, tx, "record the scalars version", `UPDATE scalars_db.project SET scalars_version = $1`, v)
}

// Upsert inserts or updates a revision row; d is the time the work took in
// total, earlier runs of a resumed revision included.
func Upsert(ctx context.Context, tx pgx.Tx, a Applied, d time.Duration) error {
	return wrapExec(ctx, tx, fmt.Sprintf("record revision %d", a.Version), `INSERT INTO scalars_db.revisions
		(version, revision, name, checksum, segments_done, partial, baseline, duration_ms, plan)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (version) DO UPDATE SET revision = EXCLUDED.revision, name = EXCLUDED.name,
		  checksum = EXCLUDED.checksum, segments_done = EXCLUDED.segments_done,
		  partial = EXCLUDED.partial, baseline = EXCLUDED.baseline,
		  applied_at = pg_catalog.now(), duration_ms = EXCLUDED.duration_ms, plan = EXCLUDED.plan`,
		a.Version, a.Revision, a.Name, a.Checksum, a.SegmentsDone, a.Partial, a.Baseline, d.Milliseconds(), a.Plan)
}

// Delete removes a revision row (used by rollback).
func Delete(ctx context.Context, tx pgx.Tx, version int) error {
	return wrapExec(ctx, tx, fmt.Sprintf("remove revision %d", version), `DELETE FROM scalars_db.revisions WHERE version = $1`, version)
}

// wrap names what failed; nil stays nil.
func wrap(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("history: %s: %w", what, err)
}

func wrapExec(ctx context.Context, e execer, what, sql string, args ...any) error {
	return wrap(what, exec(ctx, e, sql, args...))
}

func exec(ctx context.Context, e execer, sql string, args ...any) error {
	_, err := e.Exec(ctx, sql, args...)
	return err
}

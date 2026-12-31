// Package scalarsdb applies Schema Studio migration bundles
// (scalars-migrations/1) to Postgres.
//
// It is the core every shell calls: build a Job, hand it to Run with a pgx
// pool, and read the Result, the events and the typed Error. The core keeps
// no global state, never prints, never exits, parses no flags and reads no
// environment variables; logging and events are injected through the Job.
// Runs are safe to repeat: an apply that stopped part-way resumes where it
// stopped, and one with nothing to do changes nothing.
package scalarsdb

import (
	"github.com/dufeut/scalars-db/internal/access"
	"github.com/dufeut/scalars-db/internal/errs"
)

// APIRolesSQL is the SQL to run once in the database of a project with access
// rules, with a login that may make roles. userRole is the signed-in role and
// owner the login that applies. issuer, when not "", also becomes a role that may
// do the same: for tokens of a sign-in service, which name no role, the API
// engine takes the issuer as one. Roles belong to the server, so Run never
// makes them.
func APIRolesSQL(userRole, owner, issuer string) (string, error) {
	return access.RolesSQL(userRole, owner, issuer)
}

// Error is a failure with a stable Code, optionally tied to a version and a
// step. Use errors.As to read it.
type Error = errs.Error

// Code names a class of failure; the values are stable.
type Code = errs.Code

// Every code Run, ApplyRoles and OpenAPI can return in an Error.
const (
	InvalidBundle           = errs.InvalidBundle
	ChecksumMismatch        = errs.ChecksumMismatch
	SnapshotMismatch        = errs.SnapshotMismatch
	HasProblems             = errs.HasProblems
	UnsupportedSetting      = errs.UnsupportedSetting
	UnsupportedChange       = errs.UnsupportedChange
	UnsupportedBackfill     = errs.UnsupportedBackfill
	ScalarsTooOld           = errs.ScalarsTooOld
	ScalarsMissing          = errs.ScalarsMissing
	ProjectMismatch         = errs.ProjectMismatch
	BehindBundle            = errs.BehindBundle
	AheadOfBundle           = errs.AheadOfBundle
	AheadOfTarget           = errs.AheadOfTarget
	RollbackBeyondBundle    = errs.RollbackBeyondBundle
	PartialRevision         = errs.PartialRevision
	DestructiveNotConfirmed = errs.DestructiveNotConfirmed
	BackfillRequired        = errs.BackfillRequired
	DuplicateValues         = errs.DuplicateValues
	OutsideLimits           = errs.OutsideLimits
	APIRoleMissing          = errs.APIRoleMissing
	APIIdentityMissing      = errs.APIIdentityMissing
	APINotPrepared          = errs.APINotPrepared
	InvalidRoles            = errs.InvalidRoles
	RoleInUse               = errs.RoleInUse
	AttackNeedsEmpty        = errs.AttackNeedsEmpty
	AttackNeedsSample       = errs.AttackNeedsSample
	ServerTooOld            = errs.ServerTooOld
	AccessNeedsEmptyTable   = errs.AccessNeedsEmptyTable
	EnumValueRemoved        = errs.EnumValueRemoved
	UnsupportedServer       = errs.UnsupportedServer
	LockTimeout             = errs.LockTimeout
	TableLocked             = errs.TableLocked
	SQLFailed               = errs.SQLFailed
	SameName                = errs.SameName
)

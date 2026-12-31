// Package errs is the error type shared by the core and the CLI.
package errs

import "fmt"

// Code names a class of failure.
type Code string

const (
	InvalidBundle           Code = "invalid_bundle"
	ChecksumMismatch        Code = "checksum_mismatch"
	SnapshotMismatch        Code = "snapshot_mismatch"
	HasProblems             Code = "has_problems"
	UnsupportedSetting      Code = "unsupported_setting"
	UnsupportedChange       Code = "unsupported_change"
	UnsupportedBackfill     Code = "unsupported_backfill"
	ScalarsTooOld           Code = "scalars_too_old"
	ScalarsMissing          Code = "scalars_missing"
	ProjectMismatch         Code = "project_mismatch"
	BehindBundle            Code = "behind_bundle"
	AheadOfBundle           Code = "ahead_of_bundle"
	AheadOfTarget           Code = "ahead_of_target"
	RollbackBeyondBundle    Code = "rollback_beyond_bundle"
	PartialRevision         Code = "partial_revision"
	DestructiveNotConfirmed Code = "destructive_not_confirmed"
	BackfillRequired        Code = "backfill_required"
	DuplicateValues         Code = "duplicate_values"
	OutsideLimits           Code = "outside_limits"
	APIRoleMissing          Code = "api_role_missing"
	APIIdentityMissing      Code = "api_identity_missing"
	APINotPrepared          Code = "api_not_prepared"
	InvalidRoles            Code = "invalid_roles"
	RoleInUse               Code = "role_in_use"
	AttackNeedsEmpty        Code = "attack_needs_empty"
	AttackNeedsSample       Code = "attack_needs_sample"
	FrontNeedsAnAnswer      Code = "front_needs_an_answer"
	ServerTooOld            Code = "server_too_old"
	AccessNeedsEmptyTable   Code = "access_needs_empty_table"
	EnumValueRemoved        Code = "enum_value_removed"
	UnsupportedServer       Code = "unsupported_server"
	LockTimeout             Code = "lock_timeout"
	TableLocked             Code = "table_locked"
	SQLFailed               Code = "sql_failed"
	SameName                Code = "same_name"
)

// Error is a coded failure, optionally tied to a version and step.
type Error struct {
	Code    Code
	Version int
	Step    int
	Message string
	Err     error
}

func (e *Error) Error() string { return string(e.Code) + ": " + e.Message }

func (e *Error) Unwrap() error { return e.Err }

// New builds an Error with a formatted message.
func New(code Code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

# Changelog

## Unreleased

- Changed: `apply` and `rollback` do all their work on the connection that
  holds the lock. A run that loses it stops; before, it went on unprotected.
  A run needs one connection, not two.
- Changed: each statement waits at most 5 s for a table or row lock, then the
  run fails with the new code `table_locked` and can be run again. Set it with
  `--table-lock-timeout` or `Job.TableLockTimeout`.
- Changed: tables without a schema of their own always go to `public`; before,
  the connection's `search_path` decided. A database whose tables an earlier
  version put elsewhere needs them moved to `public` first.
- Changed: installs scalars 0.11.0 and accepts bundles made with it. The SQL is
  the same as 0.10.0's apart from the version.
- Added: `--version`.
- Fixed: SIGTERM (`docker stop`) cancels the run cleanly, as Ctrl-C does.

## 0.1.0

First release.

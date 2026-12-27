// Command scalars-db applies a Schema Studio migration bundle to Postgres.
// It is a thin shell over the scalarsdb package: it parses flags, reads the
// environment, prints, and picks the exit code.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/spf13/cobra"
)

// Exit codes.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM) // SIGTERM: docker stop
	code := runContext(ctx, os.Args[1:], os.Stdout, os.Stderr, os.Getenv)
	stop()
	os.Exit(code)
}

// release is the version of a released binary or image, set by its build.
var release string

// version is release, else the module version Go stamps into the binary: the
// tag for go install ...@<tag> and for a build of a tagged checkout.
func version() string {
	if release != "" {
		return release
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "(devel)"
}

// run is main without the process: tests call it directly.
func run(args []string, stdout, stderr io.Writer, env func(string) string) int {
	return runContext(context.Background(), args, stdout, stderr, env)
}

// runFailure marks an error from the work itself (exit 1), as opposed to
// bad usage (exit 2).
type runFailure struct{ err error }

func (e runFailure) Error() string { return e.err.Error() }
func (e runFailure) Unwrap() error { return e.err }

type options struct {
	db             string
	to             int
	confirmDestroy bool
	skipScalars    bool
	lockTimeout    time.Duration
	tableLock      time.Duration
	json           bool
}

func runContext(ctx context.Context, args []string, stdout, stderr io.Writer, env func(string) string) int {
	var o options
	root := &cobra.Command{
		Use:           "scalars-db",
		Short:         "Apply Schema Studio migration bundles to Postgres",
		Version:       version(),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetArgs(args)
	pf := root.PersistentFlags()
	pf.StringVar(&o.db, "db", "", "Postgres URL (default $SCALARS_DB_URL)")
	pf.IntVar(&o.to, "to", 0, "target version (required for rollback and plan-rollback)")
	pf.BoolVar(&o.confirmDestroy, "confirm-destroy", false, "allow steps marked destructive")
	pf.BoolVar(&o.skipScalars, "skip-scalars", false, "do not install the scalars schema; only check it exists")
	pf.DurationVar(&o.lockTimeout, "lock-timeout", scalarsdb.DefaultLockTimeout, "how long to wait for another run on the database")
	pf.DurationVar(&o.tableLock, "table-lock-timeout", scalarsdb.DefaultTableLockTimeout, "how long a statement waits for a table or row lock before the run fails")
	pf.BoolVar(&o.json, "json", false, "print the result as JSON on stdout")

	for _, a := range []struct {
		action  scalarsdb.Action
		short   string
		needsDB bool
		dbOpt   bool
	}{
		{scalarsdb.Apply, "Apply the pending revisions of a bundle", true, false},
		{scalarsdb.Rollback, "Roll back to the version given by --to", true, false},
		{scalarsdb.Status, "Show which revisions are applied, partial or pending", true, false},
		{scalarsdb.Plan, "Print the SQL apply would run (offline without --db)", false, true},
		{scalarsdb.PlanRollback, "Print the SQL rollback to --to would run", true, false},
		{scalarsdb.Check, "Verify a bundle; needs no database", false, false},
	} {
		a := a
		root.AddCommand(&cobra.Command{
			Use:   strings.ReplaceAll(string(a.action), "_", "-") + " <bundle>",
			Short: a.short,
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				if !cmd.Flags().Changed("db") {
					// Read here, not as the flag default: --help prints defaults.
					o.db = env("SCALARS_DB_URL")
				}
				useDB := a.needsDB || (a.dbOpt && o.db != "")
				if a.needsDB && o.db == "" {
					return errors.New("no database: pass --db or set SCALARS_DB_URL")
				}
				if (a.action == scalarsdb.Rollback || a.action == scalarsdb.PlanRollback) && !cmd.Flags().Changed("to") {
					return fmt.Errorf("%s needs --to <version>", cmd.Name())
				}
				err := execute(ctx, a.action, args[0], useDB, &o, cmd.Flags().Changed("to"), stdout, stderr)
				if err != nil {
					return runFailure{err}
				}
				return nil
			},
		})
	}

	err := root.ExecuteContext(ctx)
	if err == nil {
		return exitOK
	}
	var rf runFailure
	if !errors.As(err, &rf) {
		fmt.Fprintf(stderr, "usage error: %v\n", err)
		return exitUsage
	}
	printError(stderr, rf.err)
	return exitError
}

func execute(ctx context.Context, action scalarsdb.Action, path string, useDB bool, o *options, toSet bool, stdout, stderr io.Writer) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	job := scalarsdb.Job{
		Action:           action,
		Bundle:           raw,
		ConfirmDestroy:   o.confirmDestroy,
		SkipScalars:      o.skipScalars,
		LockTimeout:      o.lockTimeout,
		TableLockTimeout: o.tableLock,
		OnEvent:          func(e scalarsdb.Event) { printEvent(stderr, e) },
	}
	if toSet {
		to := o.to
		job.To = &to
	}
	var pool *pgxpool.Pool
	if useDB {
		cfg, err := pgxpool.ParseConfig(o.db)
		if err != nil {
			return fmt.Errorf("bad database URL: %w", err)
		}
		pool, err = pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			return err
		}
		defer pool.Close()
	}
	res, err := scalarsdb.Run(ctx, job, pool)
	if res != nil {
		if o.json {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			if encErr := enc.Encode(res); encErr != nil && err == nil {
				err = encErr
			}
		} else {
			printResult(stdout, res)
		}
	}
	return err
}

func printEvent(w io.Writer, e scalarsdb.Event) {
	switch e.Kind {
	case scalarsdb.ScalarsInstalled:
		fmt.Fprintln(w, "scalars installed")
	case scalarsdb.RevisionStarted:
		fmt.Fprintf(w, "revision %d started\n", e.Version)
	case scalarsdb.BackfillProgress:
		fmt.Fprintf(w, "backfill %d: %d rows\n", e.Version, e.Rows)
	case scalarsdb.RevisionDone:
		fmt.Fprintf(w, "revision %d done\n", e.Version)
	}
}

func printResult(w io.Writer, res *scalarsdb.Result) {
	switch res.Action {
	case scalarsdb.Plan, scalarsdb.PlanRollback:
		for _, r := range res.Revisions {
			mark := ""
			if r.Destructive {
				mark = " (destructive)"
			}
			fmt.Fprintf(w, "-- revision %d %s%s\n%s", r.Version, r.Name, mark, r.SQL)
			if !strings.HasSuffix(r.SQL, "\n") {
				fmt.Fprintln(w)
			}
		}
	case scalarsdb.Status:
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "VERSION\tNAME\tSTATE")
		for _, r := range res.Revisions {
			fmt.Fprintf(tw, "%d\t%s\t%s\n", r.Version, r.Name, r.State)
		}
		tw.Flush()
		fmt.Fprintf(w, "current: %d\n", res.Current)
	case scalarsdb.Check:
		fmt.Fprintln(w, "ok")
	default:
		for _, r := range res.Revisions {
			fmt.Fprintf(w, "%s %d %s\n", r.State, r.Version, r.Name)
		}
		fmt.Fprintf(w, "current: %d\n", res.Current)
	}
}

func printError(w io.Writer, err error) {
	var e *scalarsdb.Error
	if errors.As(err, &e) {
		fmt.Fprintf(w, "error[%s]: %s\n", e.Code, e.Message)
		if e.Version != 0 {
			fmt.Fprintf(w, "  --> revision %d\n", e.Version)
		}
		return
	}
	fmt.Fprintf(w, "error: %v\n", err)
}

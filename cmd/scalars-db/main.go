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
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/front"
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
	userRole       string
	issuer         string
	audience       string
	roles, samples string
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
	pf.StringVar(&o.userRole, "user-role", "", "access rules: the signed-in role of the API (the first time)")
	pf.StringVar(&o.issuer, "issuer", "", "access rules: whose tokens to trust, as in their iss (the first time, or to change it)")
	pf.StringVar(&o.audience, "audience", "", "access rules: the name of this app in tokens, as in their aud (the first time, or to change it)")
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
		{scalarsdb.Drift, "Show what differs in the database from the models; exit 1 when something does", true, false},
		{scalarsdb.Attack, "Try to get past the access rules of an empty database, and undo it; exit 1 when something is open", true, false},
		{scalarsdb.Check, "Verify a bundle; needs no database", false, false},
	} {
		a := a
		cmd := &cobra.Command{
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
				if a.action == scalarsdb.Attack && o.roles == "" {
					return errors.New("attack needs --roles <file>, the scalars-roles/1 file")
				}
				err := execute(ctx, a.action, args[0], useDB, &o, cmd.Flags().Changed("to"), stdout, stderr)
				if err != nil {
					return runFailure{err}
				}
				return nil
			},
		}
		if a.action == scalarsdb.Attack {
			cmd.Flags().StringVar(&o.roles, "roles", "", "the scalars-roles/1 file to test with")
			cmd.Flags().StringVar(&o.samples, "samples", "", "a JSON file with values for fields that need special ones")
		}
		root.AddCommand(cmd)
	}

	var view, outFile string
	shapes := &cobra.Command{
		Use:   "openapi <bundle>",
		Short: "Write the models as OpenAPI, for tools that generate code or docs; needs no database",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if v := scalarsdb.OpenAPIFor(view); v != scalarsdb.ForModels && v != scalarsdb.ForTables {
				return fmt.Errorf("--for is models or tables, not %q", view)
			}
			opts := scalarsdb.OpenAPIOptions{For: scalarsdb.OpenAPIFor(view)}
			if cmd.Flags().Changed("to") {
				opts.To = &o.to
			}
			if err := writeOpenAPI(args[0], outFile, opts, stdout); err != nil {
				return runFailure{err}
			}
			return nil
		},
	}
	shapes.Flags().StringVar(&view, "for", string(scalarsdb.ForModels), "models: as scalars validates them, for an API of your own; tables: as PostgREST and Hasura send them")
	shapes.Flags().StringVar(&outFile, "out", "", "the file to write (default stdout)")
	root.AddCommand(shapes)

	var owner string
	roles := &cobra.Command{
		Use:   "api-roles --user-role <name> --owner <login> [--issuer <url>]",
		Short: "Print the SQL that prepares a server and a database for access rules; needs no database",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if o.userRole == "" || owner == "" {
				return errors.New("api-roles needs --user-role, a name for the signed-in role, and --owner, the login that applies")
			}
			sql, err := scalarsdb.APIRolesSQL(o.userRole, owner, o.issuer)
			if err != nil {
				return err
			}
			fmt.Fprint(stdout, sql)
			return nil
		},
	}
	roles.Flags().StringVar(&owner, "owner", "", "the login that runs apply")
	root.AddCommand(roles)

	var check bool
	setRoles := &cobra.Command{
		Use:   "roles <file>",
		Short: "Make the roles those of a scalars-roles/1 file; with --check only show what would change, and exit 1 when something would",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := needDB(cmd, &o, env); err != nil {
				return err
			}
			if err := applyRoles(ctx, args[0], check, &o, stdout); err != nil {
				return runFailure{err}
			}
			return nil
		},
	}
	setRoles.Flags().BoolVar(&check, "check", false, "change nothing")
	root.AddCommand(setRoles)

	var in front.Input
	var tokenFile, tokensFile string
	ask := &cobra.Command{
		Use:   "front <address>",
		Short: "Test what stands before the database of an API that runs; needs no database",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			in.Address, in.Token = args[0], env("SCALARS_FRONT_TOKEN")
			if tokenFile != "" {
				raw, err := os.ReadFile(tokenFile)
				if err != nil {
					return err
				}
				in.Token = string(raw)
			}
			if in.Token == "" {
				return errors.New("front needs a good token: pass --token-file or set SCALARS_FRONT_TOKEN")
			}
			if tokensFile != "" {
				raw, err := os.ReadFile(tokensFile)
				if err != nil {
					return err
				}
				if in.Tokens, err = front.ParseTokens(raw); err != nil {
					return err
				}
			}
			return askFront(ctx, in, o.json, stdout)
		},
	}
	ask.Flags().StringVar(&tokenFile, "token-file", "", "a file with a good token (default $SCALARS_FRONT_TOKEN)")
	ask.Flags().StringVar(&in.Workspace, "workspace", "", "the id of a workspace that the token's person is in")
	ask.Flags().StringVar(&in.Other, "other-workspace", "", "the id of one that they aren't in")
	ask.Flags().StringVar(&tokensFile, "tokens", "", "a scalars-front/1 file with tokens that must be refused")
	root.AddCommand(ask)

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

// needDB finds the database's URL, or says that there is none.
func needDB(cmd *cobra.Command, o *options, env func(string) string) error {
	if !cmd.Flags().Changed("db") {
		o.db = env("SCALARS_DB_URL")
	}
	if o.db == "" {
		return errors.New("no database: pass --db or set SCALARS_DB_URL")
	}
	return nil
}

func openPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("bad database URL: %w", err)
	}
	return pgxpool.NewWithConfig(ctx, cfg)
}

func writeOpenAPI(path, out string, opts scalarsdb.OpenAPIOptions, stdout io.Writer) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	doc, err := scalarsdb.OpenAPI(raw, opts)
	if err != nil {
		return err
	}
	if out != "" {
		return os.WriteFile(out, doc, 0o644)
	}
	_, err = stdout.Write(doc)
	return err
}

func applyRoles(ctx context.Context, path string, check bool, o *options, stdout io.Writer) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	pool, err := openPool(ctx, o.db)
	if err != nil {
		return err
	}
	defer pool.Close()
	res, err := scalarsdb.ApplyRoles(ctx, raw, check, pool)
	if err != nil {
		return err
	}
	if o.json {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			return err
		}
	} else {
		for _, c := range res.Changes {
			fmt.Fprintln(stdout, c)
		}
		if len(res.Changes) == 0 {
			fmt.Fprintln(stdout, "nothing to change")
		}
		for _, m := range res.Unreached {
			fmt.Fprintf(stdout, "only owners reach %s\n", m)
		}
	}
	if check && len(res.Changes) > 0 {
		return fmt.Errorf("the roles differ from the file (%d changes)", len(res.Changes))
	}
	return nil
}

func askFront(ctx context.Context, in front.Input, asJSON bool, stdout io.Writer) error {
	r, err := front.Run(ctx, in)
	var usage front.Usage
	if errors.As(err, &usage) {
		return err
	}
	if err != nil {
		return runFailure{err}
	}
	failed, notTried := r.Count(front.Failed), r.Count(front.NotTried)
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(r); err != nil {
			return runFailure{err}
		}
	} else {
		w := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		for _, t := range r.Tries {
			state := map[front.State]string{front.Passed: "ok", front.Failed: "FAILED", front.NotTried: "not tried"}[t.State]
			got := ""
			if t.Got != 0 {
				got = fmt.Sprintf("%d", t.Got)
			}
			if t.State == front.Failed && len(t.Want) > 0 && !slices.Contains(t.Want, t.Got) {
				got += fmt.Sprintf(" instead of %d", t.Want[0])
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", state, t.Name, strings.TrimSpace(got), t.Note)
		}
		if err := w.Flush(); err != nil {
			return runFailure{err}
		}
		fmt.Fprintf(stdout, "%d ok, %d failed, %d not tried\n", r.Count(front.Passed), failed, notTried)
	}
	if failed > 0 {
		return runFailure{fmt.Errorf("what stands before the database doesn't keep the contract (%d failed)", failed)}
	}
	return nil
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
		UserRole:         o.userRole,
		Issuer:           o.issuer,
		Audience:         o.audience,
		LockTimeout:      o.lockTimeout,
		TableLockTimeout: o.tableLock,
		OnEvent:          func(e scalarsdb.Event) { printEvent(stderr, e) },
	}
	for path, into := range map[string]*[]byte{o.roles: &job.Roles, o.samples: &job.Samples} {
		if path != "" {
			if *into, err = os.ReadFile(path); err != nil {
				return err
			}
		}
	}
	if toSet {
		to := o.to
		job.To = &to
	}
	var pool *pgxpool.Pool
	if useDB {
		if pool, err = openPool(ctx, o.db); err != nil {
			return err
		}
		defer pool.Close()
	}
	res, err := scalarsdb.Run(ctx, job, pool)
	if res != nil {
		for _, w := range res.Warnings {
			fmt.Fprintln(stderr, oneLine("warning: "+w))
		}
		if o.json {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			if encErr := enc.Encode(res); encErr != nil && err == nil {
				err = encErr
			}
		} else {
			printResult(stdout, res)
		}
		if n := len(res.Differences); n > 0 && err == nil {
			err = fmt.Errorf("the database differs from its models at version %d (%d found)", res.Current, n)
		}
		if n := len(res.Findings); n > 0 && err == nil {
			err = fmt.Errorf("the access rules don't hold (%d found)", n)
		}
	}
	return err
}

// indent keeps the further lines of a function under its first one.
func indent(s string) string {
	return strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n            ")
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
			fmt.Fprintf(w, "-- revision %d %s%s\n", r.Version, r.Name, mark)
			for _, d := range r.Drops {
				fmt.Fprintf(w, "-- %s\n", dropText(d))
			}
			for _, x := range r.Rewrites {
				if x.Rows == scalarsdb.UnknownRows || x.Rows >= slowRows {
					fmt.Fprintf(w, "-- %s\n", rewriteText(x))
				}
			}
			fmt.Fprint(w, r.SQL)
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
	case scalarsdb.Drift:
		for _, d := range res.Differences {
			name := d.Name
			if d.Table != "" && d.Table != d.Name {
				name += " of " + d.Table
			}
			fmt.Fprintf(w, "%s %s %s\n", d.State, d.Kind, name)
			if d.Want != "" {
				fmt.Fprintf(w, "  models:   %s\n", indent(d.Want))
			}
			if d.Have != "" {
				fmt.Fprintf(w, "  database: %s\n", indent(d.Have))
			}
		}
		switch {
		case res.Current == 0:
			fmt.Fprintln(w, "nothing is applied yet, so there is nothing to compare")
		case len(res.Differences) == 0:
			fmt.Fprintf(w, "no differences at version %d\n", res.Current)
		}
	case scalarsdb.Attack:
		for _, f := range res.Findings {
			fmt.Fprintln(w, oneLine(fmt.Sprintf("%s: %s %s: %s", f.Role, f.Action, f.Table, f.What)))
		}
		fmt.Fprintf(w, "%d tries at version %d, %d findings\n", res.Tried, res.Current, len(res.Findings))
	case scalarsdb.Check:
		fmt.Fprintln(w, "ok")
	default:
		for _, r := range res.Revisions {
			fmt.Fprintf(w, "%s %d %s\n", r.State, r.Version, r.Name)
		}
		fmt.Fprintf(w, "current: %d\n", res.Current)
	}
}

// dropText says what goes, on one line: names come from the bundle.
func dropText(d scalarsdb.Drop) string {
	s := "drops table " + d.Table
	if d.Column != "" {
		s = "drops column " + d.Column + " of " + d.Table
	}
	return oneLine(s + rowsText(d.Rows, d.Estimated))
}

// slowRows is from how many rows a rewrite is worth a warning; a smaller
// table takes milliseconds.
const slowRows = 10000

// rewriteText warns of a table rewrite, on one line.
func rewriteText(x scalarsdb.Rewrite) string {
	return oneLine("rewrites table " + x.Table + rowsText(x.Rows, x.Estimated) + " for column " + x.Column + "; its reads and writes wait meanwhile")
}

func rowsText(n int64, estimated bool) string {
	switch {
	case n == scalarsdb.UnknownRows:
		return ""
	case estimated:
		return fmt.Sprintf(" (about %d rows)", n)
	case n == 1:
		return " (1 row)"
	}
	return fmt.Sprintf(" (%d rows)", n)
}

func oneLine(s string) string { return strings.NewReplacer("\n", " ", "\r", " ").Replace(s) }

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

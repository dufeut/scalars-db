// Package sqlplan turns Studio steps into ordered Postgres SQL. For each step
// it builds the physical schema before and after, maps old keys to new ones
// when the step is a rename (so renames stay renames), and emits the
// difference in dependency order, with data moves and batched backfills.
package sqlplan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/bundle"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/models"
	"github.com/dufeut/scalars-db/internal/physical"
)

// BatchSize is the number of rows one backfill batch changes at most.
const BatchSize = 5000

// uuidv7Server is the server_version_num from which uuidv7() exists.
const uuidv7Server = 180000

// Statement is one SQL statement. A batched statement is one batch: the runner
// repeats it until it changes no rows. It returns one boolean per row it
// changed: whether the row still lacks the value (a trigger undid it). Args are bound as $1, $2, ...
type Statement struct {
	SQL     string
	Args    []any
	Batched bool
	// Rewrites is the column whose change makes Postgres rewrite its table, nil
	// for most statements. A table the revision itself makes does not count.
	Rewrites *Rewrite
	// MustBeEmpty is a table, quoted, that this statement locks: if it has
	// rows then, the transaction must not go on. "" for most statements.
	MustBeEmpty string
	// TakesOut: it converts an enum column to a type that may have fewer
	// values, so a row stops it that got one of the others while the run was on.
	TakesOut bool
	// Depends: it brings a check of fields that depend on each other, so a row
	// stops it that got others while the run was on.
	Depends bool

	first *first // set until the plan is whole: the default or check that this is for, which may be over by then
}

// Rewrite is a column that is added, or changes type, by rewriting its whole
// table, with the app's reads and writes waiting. The names are quoted: the
// table's from before the revision, the column's from after the statement.
type Rewrite struct {
	Table, Column string
}

// Segment is a run of statements: one transaction, or, when Batched, batches
// run outside any transaction.
type Segment struct {
	Statements []Statement
	Batched    bool

	// sealed: nothing may be merged after it (new enum values must commit
	// before the statements that could use them).
	sealed bool
}

// RevisionPlan is the SQL of one revision in one direction. NeedsServer is
// the lowest server_version_num it runs on (180000 when it uses uuidv7()),
// else 0. Destructive is true when the SQL drops a table, column or type, or
// changes a column's type, that has data from before the revision, whatever
// the bundle's risk marks say.
type RevisionPlan struct {
	Version                  int
	Revision, Name, Checksum string
	Baseline                 bool
	Segments                 []Segment
	NeedsServer              int
	Destructive              bool
	Probes                   []Probe      // to check before the first segment
	Outside                  []Outside    // to check after Probes, also before a rollback
	Duplicates               []Duplicates // the same
	Losses                   []Loss
	// MustBeEmpty are the tables whose access changes, by their names from
	// before the revision; to check before Probes, also before a rollback.
	MustBeEmpty []string
	// Before maps each table there is after the revision, and was before it,
	// to its name then. nil when the revision changes no table.
	Before map[string]string
}

// Loss is a table, or a column of one, that the revision drops with its data.
// The names are quoted, and those from before the revision.
type Loss struct {
	Table, Column string
}

// Fingerprint identifies the first done segments of the plan: a partial
// revision may resume only when they are the ones that ran.
func (rp *RevisionPlan) Fingerprint(done int) string {
	h := sha256.New()
	for _, seg := range rp.Segments[:done] {
		text := Text([]Segment{seg})
		fmt.Fprintf(h, "%d %t\n%s", len(text), seg.Batched, text)
	}
	return hex.EncodeToString(h.Sum(nil))
}

type planner struct {
	cat         *catalog.Catalog
	role        string            // the signed-in role, for access rules
	first       *physical.Schema  // before the revision, nil until the first diff
	domains     map[string]string // a domain there was before: its name then
	hadDomains  []string          // those there were before, also without a table
	uuidv7      bool
	destructive bool
	origins     origins // nil until the first diff
	holding     holding // nil until the first diff
	probes      []Probe
	outside     []Outside
	duplicates  []Duplicates
	losses      []Loss
	empty       []string                  // tables that must have no rows
	dropped     map[*physical.Column]bool // columns from before without their default for now
	firsts      map[colKey]*first         // the last place of each default
	checks      map[colKey]*first         // the last place of each check that isn't in its ADD COLUMN
	written     map[string]*writtenStatus // the rules on a status in the database, by table key
	linked      map[string][]string       // the functions of linked rows in the database, by table key before the revision
	last        *physical.Schema          // after the last diff
	down        bool                      // the plan is of a rollback
	enums       map[string]*enumType      // by their keys of now
	grown       map[string][]string       // enum key from before → the values it needs on the way down
	newEnums    []*enumType               // those that the revision makes, in order
	remade      map[*physical.Column]bool // columns of first or last whose type is made again
	built       *physical.Schema          // of the models file builtOf: the next step starts from it
	builtOf     *jsonx.Object
}

// PlanSteps is the SQL that takes a database from the models file start
// through steps.
func PlanSteps(start *jsonx.Object, steps []models.Step, cat *catalog.Catalog) ([]Segment, error) {
	p := &planner{cat: cat}
	return p.steps(context.Background(), start, steps)
}

// PlanBase is the SQL that builds the models file base on an empty database.
func PlanBase(base *jsonx.Object, cat *catalog.Catalog) ([]Segment, error) {
	p := &planner{cat: cat}
	return p.base(base)
}

func (p *planner) base(base *jsonx.Object) ([]Segment, error) {
	after, err := physical.Build(base, p.cat)
	if err != nil {
		return nil, err
	}
	segs, err := p.diff(&physical.Schema{}, after, identity())
	if err != nil {
		return nil, err
	}
	return p.made(appendSegments(p.defaults(segs), Segment{Statements: p.dependsAfter()}, Segment{Statements: p.rules()})), nil
}

// steps plans the steps one by one, but a run of plain adds as one step: that
// gives a CREATE TABLE with its columns instead of an ALTER TABLE for each.
// Such a run is only DDL outside batches, so the segments split where they
// would for single steps, and a revision left partial can still resume.
func (p *planner) steps(ctx context.Context, start *jsonx.Object, steps []models.Step) ([]Segment, error) {
	state := start
	p.domains, p.hadDomains = map[string]string{}, start.Keys()
	for _, d := range p.hadDomains {
		p.domains[d] = d
	}
	var out []Segment
	for i := 0; i < len(steps); {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := 1
		if plainAdd(steps[i]) {
			for i+n < len(steps) && plainAdd(steps[i+n]) {
				n++
			}
		}
		run := steps[i : i+n]
		next, at, err := models.ApplyRun(state, run)
		if err != nil {
			return nil, stepErr(i+at, run[at], err)
		}
		segs, err := p.step(state, next, run[0])
		if err != nil {
			at := p.blame(state, run, err)
			return nil, stepErr(i+at, run[at], err)
		}
		out = appendSegments(out, segs...)
		state = next
		i += n
	}
	p.enumRows()
	grow, middle, shrink := p.grow(), p.defaults(out), p.shrink()
	// Only now is it known which types are made again, and so which checks go.
	out = appendSegments(nil, append([]Segment{{Statements: p.dependsBefore()}, {Statements: grow}}, middle...)...)
	return p.made(appendSegments(out, Segment{Statements: shrink}, Segment{Statements: p.dependsAfter()}, Segment{Statements: p.rules()})), nil
}

// plainAdd reports a step that only adds, with no rows to fill.
func plainAdd(s models.Step) bool {
	switch s.Kind {
	case "add_domain", "add_model":
		return true
	case "add_field":
		return !s.HasBackfill
	}
	return false
}

// blame is the index of the first step of run after which the models file
// cannot be built for the reason err gives; the last one when none matches.
func (p *planner) blame(state *jsonx.Object, run []models.Step, err error) int {
	for i := range run[:len(run)-1] {
		next, applyErr := models.ApplyStep(state, run[i])
		if applyErr != nil {
			break
		}
		if _, buildErr := physical.Build(next, p.cat); buildErr != nil && buildErr.Error() == err.Error() {
			return i
		}
		state = next
	}
	return len(run) - 1
}

// step plans the change from before to after; s is the step between them, or
// the first of a run of plain adds.
func (p *planner) step(before, after *jsonx.Object, s models.Step) ([]Segment, error) {
	bs := p.built
	if p.builtOf != before {
		var err error
		if bs, err = physical.Build(before, p.cat); err != nil {
			return nil, err
		}
	}
	as, err := physical.Build(after, p.cat)
	if err != nil {
		return nil, err
	}
	p.built, p.builtOf = as, after
	switch s.Kind {
	case "rename_domain":
		from, to := s.From.(string), s.To.(string)
		if was, ok := p.domains[from]; ok {
			p.domains[to] = was
			delete(p.domains, from)
		}
	case "remove_domain":
		delete(p.domains, s.Name)
	}
	h, err := hintFor(s, before, after, p.cat)
	if err != nil {
		return nil, err
	}
	return p.diff(bs, as, h)
}

func stepErr(i int, s models.Step, err error) error {
	e := &errs.Error{Code: errs.InvalidBundle, Step: i + 1, Err: err, Message: err.Error()}
	if ee, ok := err.(*errs.Error); ok {
		e.Code, e.Message = ee.Code, ee.Message
	}
	e.Message = fmt.Sprintf("step %d (%s): %s", i+1, s.Kind, e.Message)
	return e
}

// appendSegments adds segs to out, dropping empty ones and merging a segment
// into the previous one when both are batched or both are not. A sealed
// segment (new enum values) is never merged with another.
func appendSegments(out []Segment, segs ...Segment) []Segment {
	for _, s := range segs {
		if len(s.Statements) == 0 {
			continue
		}
		if n := len(out); n > 0 && out[n-1].Batched == s.Batched && !out[n-1].sealed && !s.sealed {
			out[n-1].Statements = append(out[n-1].Statements, s.Statements...)
			continue
		}
		out = append(out, Segment{Statements: append([]Statement(nil), s.Statements...), Batched: s.Batched, sealed: s.sealed})
	}
	return out
}

// PlanRevision is the SQL of revision version of b, up or down. Up starts
// from the previous revision's snapshot (Base for the first); down starts
// from the revision's own snapshot. The baseline version of a checkpoint
// bundle plans Base from empty. role is the signed-in role that access rules
// are for. It stops with ctx's error when ctx ends.
func PlanRevision(ctx context.Context, b *bundle.Bundle, version int, down bool, cat *catalog.Catalog, role string) (*RevisionPlan, error) {
	p := &planner{cat: cat, role: role, down: down}
	if b.Baseline != nil && version == b.Baseline.Version {
		if down {
			return nil, errs.New(errs.RollbackBeyondBundle, "version %d is the bundle's baseline; it cannot be rolled back", version)
		}
		segs, err := p.base(b.Base)
		if err != nil {
			return nil, err
		}
		return p.result(&RevisionPlan{Version: version, Checksum: b.Baseline.Checksum, Baseline: true, Segments: segs}), nil
	}
	for i, r := range b.Revisions {
		if r.Version != version {
			continue
		}
		start, steps := b.Base, r.Up
		if i > 0 {
			start = b.Revisions[i-1].Snapshot
		}
		if down {
			start, steps = r.Snapshot, r.Down
		}
		if start == nil {
			return nil, errs.New(errs.InvalidBundle, "revision %d: no models file to start from", version)
		}
		segs, err := p.steps(ctx, start, steps)
		if err != nil {
			if e, ok := err.(*errs.Error); ok {
				e.Version = version
			}
			return nil, err
		}
		return p.result(&RevisionPlan{Version: version, Revision: r.Revision, Name: r.Name, Checksum: r.Checksum, Segments: segs}), nil
	}
	return nil, errs.New(errs.InvalidBundle, "the bundle has no revision %d", version)
}

func (p *planner) result(rp *RevisionPlan) *RevisionPlan {
	if p.uuidv7 {
		rp.NeedsServer = uuidv7Server
	}
	rp.Destructive = p.destructive
	rp.Probes, rp.Duplicates, rp.MustBeEmpty = p.probes, p.duplicates, p.empty
	for _, o := range p.outside {
		if o.check == nil || !o.check.over {
			o.check = nil
			rp.Outside = append(rp.Outside, o)
		}
	}
	// A table that goes takes its columns with it, also those dropped first.
	for _, l := range p.losses {
		if l.Column == "" || !slices.Contains(p.losses, Loss{Table: l.Table}) {
			rp.Losses = append(rp.Losses, l)
		}
	}
	if p.last != nil {
		rp.Before = map[string]string{}
		for _, t := range p.last.Tables {
			if o := p.origins[t.Key]; o != nil {
				rp.Before[tq(t)] = o.name
			}
		}
	}
	return rp
}

// Text is the plan as SQL text: statements end with ";", segments are
// separated by a blank line, a batched statement is preceded by a comment,
// and bound arguments are shown as comments ("-- $1 = <json>").
func Text(segs []Segment) string {
	parts := make([]string, 0, len(segs))
	for _, seg := range segs {
		stmts := make([]string, 0, len(seg.Statements))
		for _, st := range seg.Statements {
			var b strings.Builder
			if st.Batched {
				b.WriteString("-- batched, repeats until no rows change\n")
			}
			for i, a := range st.Args {
				var j []byte
				if s, ok := a.(JSONArg); ok {
					j = []byte(s)
				} else if m, err := jsonx.Marshal(a); err == nil {
					j = m
				} else {
					j = []byte(fmt.Sprintf("%q", fmt.Sprint(a)))
				}
				fmt.Fprintf(&b, "-- $%d = %s\n", i+1, j)
			}
			b.WriteString(st.SQL)
			stmts = append(stmts, b.String())
		}
		parts = append(parts, strings.Join(stmts, ";\n")+";")
	}
	return strings.Join(parts, "\n\n")
}

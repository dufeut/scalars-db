// Package bundle reads a scalars-migrations/1 bundle, validates it against the
// published JSON Schema and verifies its checksum chain.
package bundle

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/dufeut/scalars-db/contract"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/models"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Project names the project a bundle belongs to.
type Project struct{ ID, Name string }

// VersionRef is a version with its checksum.
type VersionRef struct {
	Version  int
	Checksum string
}

// Revision is one version of a bundle.
type Revision struct {
	Revision, Name, Message, CreatedAt, ScalarsVersion, Checksum string
	Version                                                      int
	HasProblems                                                  bool
	Up, Down                                                     []models.Step
	RiskUp, RiskDown                                             [][]string
	Snapshot                                                     *jsonx.Object

	raw *jsonx.Object
}

// Bundle is a parsed, schema-valid bundle.
type Bundle struct {
	Project        Project
	From, Baseline *VersionRef
	To             VersionRef
	Base           *jsonx.Object
	Revisions      []*Revision
}

var (
	schemaOnce sync.Once
	schema     *jsonschema.Schema
	schemaErr  error
)

func compiled() (*jsonschema.Schema, error) {
	schemaOnce.Do(func() {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(contract.Schema))
		if err != nil {
			schemaErr = err
			return
		}
		c := jsonschema.NewCompiler()
		if schemaErr = c.AddResource("schema.json", doc); schemaErr != nil {
			return
		}
		schema, schemaErr = c.Compile("schema.json")
	})
	return schema, schemaErr
}

func invalid(format string, args ...any) error {
	return errs.New(errs.InvalidBundle, format, args...)
}

// Parse validates b against the bundle schema and decodes it.
func Parse(b []byte) (*Bundle, error) {
	sch, err := compiled()
	if err != nil {
		return nil, fmt.Errorf("bundle: compile schema: %w", err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return nil, invalid("not valid JSON: %v", err)
	}
	if err := sch.Validate(inst); err != nil {
		return nil, invalid("%v", err)
	}
	v, err := jsonx.Decode(b)
	if err != nil {
		return nil, invalid("%v", err)
	}
	top, ok := v.(*jsonx.Object)
	if !ok {
		return nil, invalid("a bundle is a JSON object")
	}

	out := &Bundle{}
	proj, _ := object(top, "project")
	out.Project = Project{ID: str(proj, "id"), Name: str(proj, "name")}
	out.From = versionRef(top, "from")
	out.Baseline = versionRef(top, "baseline")
	if to := versionRef(top, "to"); to != nil {
		out.To = *to
	}
	out.Base, _ = object(top, "base")

	revs, _ := top.Get("revisions")
	list, _ := revs.([]any)
	for i, rv := range list {
		ro, ok := rv.(*jsonx.Object)
		if !ok {
			return nil, invalid("revisions[%d] is not an object", i)
		}
		r, err := parseRevision(ro)
		if err != nil {
			return nil, err
		}
		out.Revisions = append(out.Revisions, r)
	}

	start := out.Start().Version
	for i, r := range out.Revisions {
		if r.Version != start+1+i {
			return nil, invalid("revision %d has version %d, want %d", i, r.Version, start+1+i)
		}
	}
	if n := len(out.Revisions); n == 0 || out.Revisions[n-1].Version != out.To.Version {
		return nil, invalid("the last revision must be version %d (to.version)", out.To.Version)
	}
	return out, nil
}

func parseRevision(o *jsonx.Object) (*Revision, error) {
	r := &Revision{
		Revision:       str(o, "revision"),
		Name:           str(o, "name"),
		Message:        str(o, "message"),
		CreatedAt:      str(o, "createdAt"),
		ScalarsVersion: str(o, "scalarsVersion"),
		Checksum:       str(o, "checksum"),
		Version:        integer(o, "version"),
		raw:            o,
	}
	if hp, _ := o.Get("hasProblems"); hp == true {
		r.HasProblems = true
	}
	var err error
	if r.Up, err = steps(o, "up"); err != nil {
		return nil, invalid("revision %d: up: %v", r.Version, err)
	}
	if r.Down, err = steps(o, "down"); err != nil {
		return nil, invalid("revision %d: down: %v", r.Version, err)
	}
	if risk, ok := object(o, "risk"); ok {
		r.RiskUp = riskLists(risk, "up")
		r.RiskDown = riskLists(risk, "down")
	}
	r.Snapshot, _ = object(o, "snapshot")
	return r, nil
}

func steps(o *jsonx.Object, key string) ([]models.Step, error) {
	v, _ := o.Get(key)
	list, _ := v.([]any)
	out := make([]models.Step, 0, len(list))
	for i, e := range list {
		so, ok := e.(*jsonx.Object)
		if !ok {
			return nil, fmt.Errorf("step %d is not an object", i)
		}
		s, err := models.ParseStep(so)
		if err != nil {
			return nil, fmt.Errorf("step %d: %w", i, err)
		}
		out = append(out, s)
	}
	return out, nil
}

func riskLists(risk *jsonx.Object, key string) [][]string {
	v, _ := risk.Get(key)
	list, _ := v.([]any)
	out := make([][]string, 0, len(list))
	for _, e := range list {
		inner, _ := e.([]any)
		row := make([]string, 0, len(inner))
		for _, s := range inner {
			if str, ok := s.(string); ok {
				row = append(row, str)
			}
		}
		out = append(out, row)
	}
	return out
}

func object(o *jsonx.Object, key string) (*jsonx.Object, bool) {
	v, _ := o.Get(key)
	obj, ok := v.(*jsonx.Object)
	return obj, ok
}

func str(o *jsonx.Object, key string) string {
	if o == nil {
		return ""
	}
	v, _ := o.Get(key)
	s, _ := v.(string)
	return s
}

func integer(o *jsonx.Object, key string) int {
	v, _ := o.Get(key)
	n, _ := v.(json.Number)
	i, _ := n.Int64()
	return int(i)
}

func versionRef(o *jsonx.Object, key string) *VersionRef {
	ref, ok := object(o, key)
	if !ok {
		return nil
	}
	return &VersionRef{Version: integer(ref, "version"), Checksum: str(ref, "checksum")}
}

// Start is where the chain begins: from, else baseline, else genesis.
func (b *Bundle) Start() VersionRef {
	switch {
	case b.From != nil:
		return *b.From
	case b.Baseline != nil:
		return *b.Baseline
	}
	return VersionRef{Version: 0, Checksum: "genesis"}
}

// StartFile is the models file the first revision applies to.
func (b *Bundle) StartFile() *jsonx.Object { return b.Base }

// Destructive reports whether any step of the revision is marked destructive.
func (r *Revision) Destructive(down bool) bool {
	lists := r.RiskUp
	if down {
		lists = r.RiskDown
	}
	for _, l := range lists {
		for _, s := range l {
			if s == "destructive" {
				return true
			}
		}
	}
	return false
}

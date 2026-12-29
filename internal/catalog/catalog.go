// Package catalog embeds the scalars type catalogue and applies its column
// rule: which Postgres type and CHECKs a field gets.
package catalog

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/dufeut/scalars-db/internal/jsonx"
)

//go:embed scalars.json
var scalarsJSON []byte

//go:embed scalars.sql
var scalarsSQL string

// Catalog is the parsed scalars catalogue, keyed by type name and every alias.
type Catalog struct {
	Version string
	Types   map[string]*Type
}

// Type is one scalars type.
type Type struct {
	Name     string
	PG       Postgres
	Examples []string // valid values, as text; JSON for one that is not a string
}

// Postgres is a type's Postgres mapping.
type Postgres struct {
	Domain      string            `json:"domain"`
	Type        string            `json:"type"`
	DomainCheck string            `json:"domain_check"`
	Typmods     []string          `json:"typmods"`
	Checks      map[string]string `json:"checks"`
	Attr        []string          `json:"attr"`
}

var (
	once sync.Once
	def  *Catalog
)

// Default returns the embedded catalogue, parsed once. It panics if the
// embedded file is broken.
func Default() *Catalog {
	once.Do(func() {
		var raw struct {
			Version string `json:"version"`
			Types   map[string]struct {
				Aliases  []string `json:"aliases"`
				Postgres Postgres `json:"postgres"`
				Examples struct {
					Valid []json.RawMessage `json:"valid"`
				} `json:"examples"`
			} `json:"types"`
		}
		if err := json.Unmarshal(scalarsJSON, &raw); err != nil {
			panic("catalog: broken embedded scalars.json: " + err.Error())
		}
		c := &Catalog{Version: raw.Version, Types: map[string]*Type{}}
		for name, t := range raw.Types {
			ty := &Type{Name: name, PG: t.Postgres}
			for _, e := range t.Examples.Valid {
				var s string
				if t.Postgres.Type == "jsonb" || json.Unmarshal(e, &s) != nil {
					s = string(e)
				}
				ty.Examples = append(ty.Examples, s)
			}
			c.Types[name] = ty
			for _, a := range t.Aliases {
				c.Types[a] = ty
			}
		}
		def = c
	})
	return def
}

// SQL returns the embedded scalars.sql.
func SQL() string { return scalarsSQL }

// Sorted is every type once, by name.
func (c *Catalog) Sorted() []*Type {
	var out []*Type
	for name, t := range c.Types {
		if name == t.Name {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Lookup finds a type by name or alias.
func (c *Catalog) Lookup(name string) (*Type, bool) {
	t, ok := c.Types[name]
	return t, ok
}

var valueWord = regexp.MustCompile(`\bVALUE\b`)

func withColumn(expr, column string) string {
	return valueWord.ReplaceAllLiteralString(expr, column)
}

var plainInt = regexp.MustCompile(`^[0-9]+$`)

// format returns a setting value as SQL text. Only plain non-negative
// integers are accepted, since the result is pasted into DDL.
func format(v any) (string, error) {
	n, ok := v.(json.Number)
	if !ok || !plainInt.MatchString(n.String()) {
		return "", fmt.Errorf("catalog: setting value %v must be a non-negative integer", v)
	}
	return n.String(), nil
}

// Column returns the SQL type and column CHECKs for a field of type t with the
// given settings. column is already quoted. With domains, a field with no
// typmods is typed by its domain; otherwise by the native type plus the
// domain's rule as a CHECK. Setting CHECKs follow in sorted key order. enum is
// not handled here.
func (c *Catalog) Column(t *Type, settings *jsonx.Object, column string, domains bool) (string, []string, error) {
	if t.Name == "enum" {
		return "", nil, errors.New("catalog: enum has no domain; it is handled by the physical layer")
	}
	has := func(k string) (any, bool) {
		if settings == nil {
			return nil, false
		}
		return settings.Get(k)
	}
	var mods []string
	for _, m := range t.PG.Typmods {
		v, ok := has(m)
		if !ok {
			break
		}
		s, err := format(v)
		if err != nil {
			return "", nil, err
		}
		mods = append(mods, s)
	}
	var sqlType string
	var checks []string
	switch {
	case len(mods) > 0:
		sqlType = t.PG.Type + "(" + strings.Join(mods, ", ") + ")"
		if t.PG.DomainCheck != "" {
			checks = append(checks, withColumn(t.PG.DomainCheck, column))
		}
	case domains:
		sqlType = t.PG.Domain
	default:
		sqlType = t.PG.Type
		if t.PG.DomainCheck != "" {
			checks = append(checks, withColumn(t.PG.DomainCheck, column))
		}
	}
	keys := make([]string, 0, len(t.PG.Checks))
	for k := range t.PG.Checks {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v, ok := has(k)
		if !ok {
			continue
		}
		s, err := format(v)
		if err != nil {
			return "", nil, err
		}
		// The setting goes in before the column, so a column named like a
		// placeholder ("{length}") is left alone.
		expr := strings.ReplaceAll(t.PG.Checks[k], "{"+k+"}", s)
		checks = append(checks, withColumn(expr, column))
	}
	return sqlType, checks, nil
}

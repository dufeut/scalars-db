// Package catalog embeds the scalars type catalogue and applies its column
// rule: which Postgres type and CHECKs a field gets.
package catalog

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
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
	Name string
	PG   Postgres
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
			} `json:"types"`
		}
		if err := json.Unmarshal(scalarsJSON, &raw); err != nil {
			panic("catalog: broken embedded scalars.json: " + err.Error())
		}
		c := &Catalog{Version: raw.Version, Types: map[string]*Type{}}
		for name, t := range raw.Types {
			ty := &Type{Name: name, PG: t.Postgres}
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
// domain's rule as a CHECK. enum is not handled here.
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
	if settings != nil {
		for _, k := range settings.Keys() {
			expr, ok := t.PG.Checks[k]
			if !ok {
				continue
			}
			v, _ := settings.Get(k)
			s, err := format(v)
			if err != nil {
				return "", nil, err
			}
			checks = append(checks, strings.ReplaceAll(withColumn(expr, column), "{"+k+"}", s))
		}
	}
	return sqlType, checks, nil
}

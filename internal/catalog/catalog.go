// Package catalog embeds the scalars type catalogue and applies its column
// rule: which Postgres type and CHECKs a field gets.
package catalog

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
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
	Examples []string      // valid values, as text; JSON for one that is not a string
	Schema   *jsonx.Object // JSON Schema of a value; not to be changed
	Label    string
	Hint     string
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
				Aliases  []string        `json:"aliases"`
				Label    string          `json:"label"`
				Hint     string          `json:"hint"`
				Schema   json.RawMessage `json:"schema"`
				Postgres Postgres        `json:"postgres"`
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
			ty := &Type{Name: name, PG: t.Postgres, Label: t.Label, Hint: t.Hint}
			schema, err := jsonx.Decode(t.Schema)
			if err != nil {
				panic("catalog: broken embedded scalars.json: " + err.Error())
			}
			ty.Schema = schema.(*jsonx.Object)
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

var number = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

// limits are the settings that hold a value of the field's type; the others
// are whole numbers.
var limits = []string{"gt", "gte", "lt", "lte"}

// format returns the value of setting k as SQL text. Only a number is
// accepted, and false for blank, since the result is pasted into DDL.
func format(k string, v any) (string, error) {
	if k == "blank" {
		if v == false {
			return "false", nil
		}
		return "", fmt.Errorf("catalog: blank: %v must be false", v)
	}
	limit := slices.Contains(limits, k)
	switch x := v.(type) {
	case int:
		return strconv.Itoa(x), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case float64:
		if s := strconv.FormatFloat(x, 'g', -1, 64); limit && number.MatchString(s) {
			return s, nil
		}
	case string:
		if limit && number.MatchString(x) {
			return x, nil
		}
	}
	if limit {
		return "", fmt.Errorf("catalog: %s: %v must be a number", k, v)
	}
	return "", fmt.Errorf("catalog: %s: %v must be a whole number", k, v)
}

// Column returns the SQL type and column CHECKs for a field of type t with the
// given settings, by exact name as models.SettingsOf gives them. column is already quoted. With domains, a field with no
// typmods is typed by its domain; otherwise by the native type plus the
// domain's rule as a CHECK. Setting CHECKs follow in sorted key order. enum is
// not handled here.
func (c *Catalog) Column(t *Type, settings map[string]any, column string, domains bool) (string, []string, error) {
	if t.Name == "enum" {
		return "", nil, errors.New("catalog: enum has no domain; it is handled by the physical layer")
	}
	var mods []string
	for _, m := range t.PG.Typmods {
		v, ok := settings[m]
		if !ok {
			break
		}
		s, err := format(m, v)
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
	own, err := t.Checks(settings, column)
	if err != nil {
		return "", nil, err
	}
	return sqlType, append(checks, own...), nil
}

// Checks are the column CHECKs of the settings alone, in sorted key order.
func (t *Type) Checks(settings map[string]any, column string) ([]string, error) {
	var checks []string
	keys := make([]string, 0, len(t.PG.Checks))
	for k := range t.PG.Checks {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v, ok := settings[k]
		if !ok {
			continue
		}
		s, err := format(k, v)
		if err != nil {
			return nil, err
		}
		// The setting goes in before the column, so a column named like a
		// placeholder ("{length}") is left alone.
		expr := strings.ReplaceAll(t.PG.Checks[k], "{"+k+"}", s)
		checks = append(checks, withColumn(expr, column))
	}
	return checks, nil
}

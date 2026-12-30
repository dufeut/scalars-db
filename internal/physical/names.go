package physical

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode/utf8"

	"github.com/dufeut/scalars-db/internal/errs"
)

// maxIdent is Postgres's identifier limit in bytes (NAMEDATALEN - 1).
const maxIdent = 63

// Ident returns s as a Postgres identifier: unchanged up to 63 bytes, else its
// first 54 bytes (cut at a UTF-8 boundary) + "_" + the first 8 hex chars of
// sha256(s), so a long name stays distinct and stable.
func Ident(s string) string {
	if len(s) <= maxIdent {
		return s
	}
	cut := 54
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	sum := sha256.Sum256([]byte(s))
	return s[:cut] + "_" + hex.EncodeToString(sum[:])[:8]
}

// Quote double-quotes an identifier, doubling any quote inside it.
func Quote(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// QName is the quoted, schema-qualified name: "s"."n", or "n" with no schema.
func QName(schema, name string) string {
	if schema == "" {
		return Quote(name)
	}
	return Quote(schema) + "." + Quote(name)
}

// PrimaryKeyName is the name of a table's primary key: <table>_pkey.
func PrimaryKeyName(table string) string { return Ident(table + "_pkey") }

// CheckName is the name of a column's CHECK: <table>_<column>_check.
func CheckName(table, column string) string { return constraintName(table, column, "check") }

// DependsName is the name of the check of a column that depends on others:
// <table>_<column>_depends.
func DependsName(table, column string) string { return constraintName(table, column, "depends") }

// UniqueName is the name of a constraint that a model's $db asks for:
// <table>__<column>__<column>_key. With one "_" between the parts, column
// item_code of order and code of order_item would need the same name. A name
// made different only when two are the same would change with other models.
func UniqueName(table string, columns []string) string {
	return Ident(table + "__" + strings.Join(columns, "__") + "_key")
}

func constraintName(table, column, suffix string) string {
	return Ident(table + "_" + column + "_" + suffix)
}

// reservedSchema reports a schema scalars, scalars-db or Postgres keeps for
// itself.
func reservedSchema(s string) bool {
	switch s {
	case "scalars", "scalars_db", "scalars_api", "scalars_access", "scalars_rules", "public", "information_schema":
		return true
	}
	return strings.HasPrefix(s, "pg_")
}

// namespace remembers which object took each name.
type namespace map[string]string

func (n namespace) claim(name, source string) error {
	if prev, ok := n[name]; ok {
		return errs.New(errs.InvalidBundle, "%s and %s both need the name %q", prev, source, name)
	}
	n[name] = source
	return nil
}

// checkNames refuses a schema Postgres could not create: two columns of a
// table, two constraints of a table, or two of the tables, indexes and types
// of a schema with the same name.
func checkNames(s *Schema) error {
	relations := map[string]namespace{}
	rel := func(schema string) namespace {
		if relations[schema] == nil {
			relations[schema] = namespace{}
		}
		return relations[schema]
	}
	for _, t := range s.Tables {
		if err := rel(t.Schema).claim(t.Name, "table "+t.Key); err != nil {
			return err
		}
	}
	for _, e := range s.Enums {
		if err := rel(e.Schema).claim(e.Name, "enum "+e.Key); err != nil {
			return err
		}
	}
	for _, t := range s.Tables {
		cols, cons := namespace{}, namespace{}
		for _, c := range t.Columns {
			if err := cols.claim(c.Name, "column "+c.Key+" of "+t.Key); err != nil {
				return err
			}
			if c.Check != "" {
				if err := cons.claim(CheckName(t.Name, c.Name), "check of "+c.Key+" of "+t.Key); err != nil {
					return err
				}
			}
		}
		for _, d := range t.Depends {
			if err := cons.claim(d.Name, "what "+d.Field+" of "+t.Key+" depends on"); err != nil {
				return err
			}
		}
		// The primary key, uniques and indexes are also relations.
		indexes := []string{PrimaryKeyName(t.Name)}
		sources := []string{"primary key of " + t.Key}
		for _, u := range t.Uniques {
			indexes, sources = append(indexes, u.Name), append(sources, "unique on "+strings.Join(u.Columns, ", ")+" of "+t.Key)
		}
		for _, x := range t.Indexes {
			indexes, sources = append(indexes, x.Name), append(sources, "index on "+strings.Join(x.Columns, ", ")+" of "+t.Key)
		}
		for i, name := range indexes {
			if err := rel(t.Schema).claim(name, sources[i]); err != nil {
				return err
			}
			if i <= len(t.Uniques) { // the primary key and uniques are constraints too
				if err := cons.claim(name, sources[i]); err != nil {
					return err
				}
			}
		}
		for _, fk := range t.ForeignKeys {
			if err := cons.claim(fk.Name, "foreign key on "+strings.Join(fk.Columns, ", ")+" of "+t.Key); err != nil {
				return err
			}
		}
	}
	return nil
}

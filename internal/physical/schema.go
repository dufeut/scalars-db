// Package physical turns a scalars models file into a description of the
// Postgres objects it needs, keyed by logical identity so that a rename only
// changes names, never keys.
//
// Keys: table "domain:model"; join table "domain:model.field"; column the
// field path ("id", "email", "ship_to.city"; "owner" and "target" in a join
// table); enum "tableKey#columnKey". Names are unquoted identifiers already
// passed through Ident. Column lists in keys, foreign keys and indexes hold
// column keys.
package physical

// Schema is every Postgres object a models file needs.
type Schema struct {
	Schemas []string
	Enums   []*Enum
	Tables  []*Table

	byKey map[string]*Table // Tables by key, made by Table
}

// Table is one table.
type Table struct {
	Key, Schema, Name string
	Columns           []*Column
	PrimaryKey        []string
	ForeignKeys       []*ForeignKey
	Uniques           []*Unique
	Indexes           []*Index
}

// Column is one column. Check is one expression (several are ANDed), empty
// when none; Enum is the key of the enum type the column uses.
type Column struct {
	Key, Name, Type, Default, Check string
	NotNull                         bool
	Enum                            string
}

// ForeignKey references the id of the table whose key is RefTable.
type ForeignKey struct {
	Name, Column, RefTable, OnDelete string
}

// Unique is a UNIQUE constraint.
type Unique struct {
	Name    string
	Columns []string
}

// Index is a plain index.
type Index struct {
	Name    string
	Columns []string
}

// Enum is a named enum type.
type Enum struct {
	Key, Schema, Name string
	Values            []string
}

// Table finds a table by key, or nil. Not for use by several goroutines.
func (s *Schema) Table(key string) *Table {
	if len(s.byKey) != len(s.Tables) {
		s.byKey = make(map[string]*Table, len(s.Tables))
		for _, t := range s.Tables {
			s.byKey[t.Key] = t
		}
	}
	return s.byKey[key]
}

// Enum finds an enum by key, or nil.
func (s *Schema) Enum(key string) *Enum {
	for _, e := range s.Enums {
		if e.Key == key {
			return e
		}
	}
	return nil
}

// Column finds a column by key, or nil.
func (t *Table) Column(key string) *Column {
	for _, c := range t.Columns {
		if c.Key == key {
			return c
		}
	}
	return nil
}

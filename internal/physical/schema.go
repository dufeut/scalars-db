// Package physical turns a scalars models file into a description of the
// Postgres objects it needs, keyed by logical identity so that a rename only
// changes names, never keys.
//
// Keys: table "domain:model"; join table "domain:model.field"; column the
// field path ("id", "email", "ship_to.city"; "owner" and "target" in a join
// table); enum "tableKey#columnKey". Names are unquoted identifiers already
// passed through Ident. Column lists in keys, foreign keys and indexes hold
// column keys. A table of a model with access "workspace" also has the column
// WorkspaceKey, which its keys, uniques and links start with, and AuthorKey.
package physical

import (
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/models"
)

// WorkspaceKey is the key of the column that holds a row's workspace.
const WorkspaceKey = "$workspace"

// AuthorKey is the key of the column that holds who added a row, a token's sub.
const AuthorKey = "$author"

// Links to the platform's own tables, which are the same in every app.
const (
	MembersTable    = "$members"
	WorkspacesTable = "$workspaces"
)

// Schema is every Postgres object a models file needs.
type Schema struct {
	Schemas []string
	Enums   []*Enum
	Tables  []*Table

	byKey map[string]*Table // Tables by key, made by Table
}

// Table is one table. Access is "" in a project without access rules, else
// workspace, shared or private. Model is the key of the model its rights go
// by: that of a join table is its owner. Status is what a status allows, nil for
// everything; the Fields of its Last are the keys of columns, all of them also for
// "any". A join table has the Change of its record, for whatever is done to
// it: Link is "owner" for a field of the record, and "owner.<link>" for one of the
// row that a link of the record leads to.
type Table struct {
	Key, Schema, Name string
	Access, Model     string
	Columns           []*Column
	PrimaryKey        []string
	ForeignKeys       []*ForeignKey
	Uniques           []*Unique
	Indexes           []*Index
	Status            *models.StatusRules
	Depends           []*Depend
	Own               []string // change, delete: only by who added the row, or for a join table the record, whatever their role
}

// Depend is the check of a column that depends on others of the row. Check is
// its SQL; Dependency has the keys of the columns.
type Depend struct {
	Name, Check string
	models.Dependency
}

// Columns are the keys of all columns in d, its own first.
func (d *Depend) Columns() []string {
	out := []string{d.Field}
	for _, g := range slices.Concat(d.Required, d.Only) {
		if !slices.Contains(out, g.Field) {
			out = append(out, g.Field)
		}
	}
	return out
}

// Fits is the check with another SQL for its columns: col gives that of a key.
// It is never NULL.
func (d *Depend) Fits(col func(key string) string) string {
	holds := func(list []models.Given) string {
		var all []string
		for _, g := range list {
			if g.Values == nil {
				all = append(all, col(g.Field)+" IS NOT NULL")
				continue
			}
			values := make([]string, len(g.Values))
			for i, v := range g.Values {
				values[i] = literal(v)
			}
			all = append(all, col(g.Field)+" IN ("+strings.Join(values, ", ")+")")
		}
		return "(" + strings.Join(all, " AND ") + ")"
	}
	var out []string
	if d.Required != nil {
		out = append(out, "("+holds(d.Required)+" IS NOT TRUE OR "+col(d.Field)+" IS NOT NULL)")
	}
	if d.Only != nil {
		out = append(out, "("+col(d.Field)+" IS NULL OR "+holds(d.Only)+" IS TRUE)")
	}
	return strings.Join(out, " AND ")
}

// Column is one column. Check is one expression (several are ANDed), empty
// when none; Enum is the key of the enum type the column uses, and Values are
// the values of an enum stored as text. Set is when the API may give it: once,
// later or never, "" for at any time. Default is the platform's, for a column of
// its own; First is the author's, as SQL, "" for none.
type Column struct {
	Key, Name, Type, Default, Check string
	NotNull                         bool
	Enum                            string
	Values                          []string
	Set, First                      string
}

// SignedIn is who sends the request, as SQL: NULL for nobody.
const SignedIn = "scalars_api.signed_in()"

// Platform reports whether the column is not one of the author's.
func (c *Column) Platform() bool {
	return c.Key == "id" || c.Key == WorkspaceKey || c.Key == AuthorKey
}

// ForeignKey references RefColumns of the table whose key is RefTable, or of a
// table of the platform. SetNull are the columns ON DELETE SET NULL empties,
// nil for all.
type ForeignKey struct {
	Name       string
	Columns    []string
	RefTable   string
	RefColumns []string
	OnDelete   string
	SetNull    []string
}

// Target is the quoted name of the table fk references, and of its columns.
// A table without a schema is named alone.
func (s *Schema) Target(fk *ForeignKey) (table string, columns []string) {
	switch fk.RefTable {
	case WorkspacesTable:
		return `"scalars_access"."workspaces"`, []string{`"id"`}
	case MembersTable:
		return `"scalars_access"."members"`, []string{`"workspace_id"`, `"user_id"`}
	}
	t := s.Table(fk.RefTable)
	for _, k := range fk.RefColumns {
		columns = append(columns, Quote(t.Column(k).Name))
	}
	return QName(t.Schema, t.Name), columns
}

// OnDeleteSQL is what fk of table t does when the row it references goes.
func (fk *ForeignKey) OnDeleteSQL(t *Table) string {
	if fk.SetNull == nil {
		return fk.OnDelete
	}
	names := make([]string, len(fk.SetNull))
	for i, k := range fk.SetNull {
		names[i] = Quote(t.Column(k).Name)
	}
	return fk.OnDelete + " (" + strings.Join(names, ", ") + ")"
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

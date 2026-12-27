package sqlplan

import (
	"strings"

	"github.com/dufeut/scalars-db/internal/physical"
)

// holding is the tables and columns, by their current keys, that have data
// from before the revision: those there were, and those a move filled from
// them. Only losing or converting these is destructive; what the revision
// itself added is empty, or has the bundle's own backfill.
type holding map[string]map[string]bool

func holdingOf(s *physical.Schema) holding {
	out := holding{}
	for _, t := range s.Tables {
		out.fill(t)
	}
	return out
}

func (hs holding) fill(t *physical.Table) {
	hs[t.Key] = map[string]bool{}
	for _, c := range t.Columns {
		hs[t.Key][c.Key] = true
	}
}

// follow moves the keys through a step's renames.
func (hs holding) follow(h *hint) holding {
	out := holding{}
	for k, cols := range hs {
		nk := h.table(k)
		out[nk] = map[string]bool{}
		for c := range cols {
			out[nk][h.column(nk, c)] = true
		}
	}
	return out
}

// keep forgets what the step dropped: a later table or column with the same
// key is another one.
func (hs holding) keep(after *physical.Schema) {
	for k, cols := range hs {
		t := after.Table(k)
		if t == nil {
			delete(hs, k)
			continue
		}
		for c := range cols {
			if t.Column(c) == nil {
				delete(cols, c)
			}
		}
	}
}

func (hs holding) column(table, column string) bool { return hs[table][column] }

func (hs holding) table(key string) bool { return hs[key] != nil }

// enum reports whether the column of the enum type with this key,
// "<table>#<column>", has data.
func (hs holding) enum(key string) bool {
	table, column, _ := strings.Cut(key, "#")
	return hs.column(table, column)
}

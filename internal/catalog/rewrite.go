package catalog

import (
	"regexp"
	"strconv"
)

var typmod = regexp.MustCompile(`^(.*?)(?:\((\d+)(?:, *(\d+))?\))?$`)

// native is the Postgres type a column type is stored as, and whether it is a
// scalars domain with a check.
func (c *Catalog) native(sqlType string) (string, bool) {
	for _, t := range c.Types {
		if t.PG.Domain == sqlType {
			return t.PG.Type, t.PG.DomainCheck != ""
		}
	}
	return sqlType, false
}

// AddRewrites reports whether Postgres rewrites a table to add a column of
// this type, with no default: it does for a domain with a check, but not for
// an array of one.
func (c *Catalog) AddRewrites(sqlType string) bool {
	_, checked := c.native(sqlType)
	return checked
}

// ChangeRewrites reports whether Postgres rewrites a table to change a
// column's type. It does not when the values are stored the same and need no
// check. Between timestamp and timestamptz that holds only in a session whose
// time zone is UTC, so it counts as a rewrite.
func (c *Catalog) ChangeRewrites(from, to string) bool {
	if from == to {
		return false
	}
	a, _ := c.native(from)
	b, checked := c.native(to)
	if checked {
		return true
	}
	x, y := typmod.FindStringSubmatch(a), typmod.FindStringSubmatch(b)
	if x == nil || y == nil {
		return true
	}
	text := func(s string) bool { return s == "text" || s == "varchar" }
	same := x[1] == y[1] || text(x[1]) && text(y[1]) || x[1] == "cidr" && y[1] == "inet"
	switch {
	case !same:
		return true
	case y[2] == "": // no limit any more
		return false
	case x[2] == "":
		return true
	}
	size := func(s string) int { n, _ := strconv.Atoi(s); return n }
	return size(y[2]) < size(x[2]) || size(x[3]) != size(y[3])
}

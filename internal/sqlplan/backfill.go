package sqlplan

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/physical"
)

// backfills turns the step's backfill into batches, each safe to repeat
// (it only touches rows still missing the value), and the SET NOT NULL that
// follows them, after a last fill under a lock on the table. The value
// is always bound as $1, never spliced, and probed before the revision runs.
func (d *differ) backfills() error {
	locked := map[string]bool{}
	for _, f := range d.fills {
		expr, arg, err := bind(f.c, f.value)
		if err != nil {
			return err
		}
		if err := d.probe(f, expr, arg); err != nil {
			return err
		}
		d.filled(f, expr, arg)
		t, c := tq(f.t), physical.Quote(f.c.Name)
		d.batch = append(d.batch, Statement{
			SQL:     fmt.Sprintf("UPDATE %s SET %s = %s WHERE ctid IN (SELECT ctid FROM %s WHERE %s IS NULL LIMIT %d) RETURNING %s IS NULL", t, c, expr, t, c, BatchSize, c),
			Args:    []any{arg},
			Batched: true,
		})
		if !f.notNull {
			continue
		}
		// Rows written with NULL after the batches would make SET NOT NULL
		// fail on every retry: lock the table, fill what is left, then set it.
		// SET NOT NULL needs ACCESS EXCLUSIVE, so take that at once: a weaker
		// lock raised later deadlocks with an app transaction that has read
		// the table and now writes to it.
		if !locked[t] {
			locked[t] = true
			d.post = append(d.post, Statement{SQL: fmt.Sprintf("LOCK TABLE %s IN ACCESS EXCLUSIVE MODE", t)})
		}
		d.post = append(d.post,
			Statement{SQL: fmt.Sprintf("UPDATE %s SET %s = %s WHERE %s IS NULL", t, c, expr, c), Args: []any{arg}},
			Statement{SQL: fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s SET NOT NULL", t, c)})
	}
	for _, j := range d.h.jsons {
		at, bt := d.a.Table(j.table), d.b.Table(j.table)
		if at == nil || bt == nil || at.Column(j.column) == nil || bt.Column(j.column) == nil {
			continue // a new table or column has no rows to fill
		}
		text, err := jsonText(j.value)
		arg := JSONArg(text)
		if err != nil {
			return err
		}
		t, c, p := tq(at), physical.Quote(at.Column(j.column).Name), pathLit(j.path)
		rows := func(c string) (missing, where string) {
			missing = fmt.Sprintf("NOT (%s #> %s) IS NOT NULL", c, p)
			if j.change {
				missing = fmt.Sprintf("(%s OR pg_catalog.jsonb_typeof(%s #> %s) = 'null')", missing, c, p)
			}
			where = c + " IS NOT NULL AND " + missing
			if len(j.path) > 1 {
				// jsonb_set does nothing when the parent is missing: skip those
				// rows, or the batch would repeat forever.
				where += fmt.Sprintf(" AND pg_catalog.jsonb_typeof(%s #> %s) = 'object'", c, pathLit(j.path[:len(j.path)-1]))
			}
			return missing, where
		}
		missing, where := rows(c)
		d.changedInside(at, j.column, func(c string) (string, string) {
			_, where := rows(c)
			return fmt.Sprintf("pg_catalog.jsonb_set(%s, %s, %s::jsonb)", c, p, argMark), where
		}, arg)
		d.batch = append(d.batch, Statement{
			SQL:     fmt.Sprintf("UPDATE %s SET %s = pg_catalog.jsonb_set(%s, %s, $1::jsonb) WHERE ctid IN (SELECT ctid FROM %s WHERE %s LIMIT %d) RETURNING %s", t, c, c, p, t, where, BatchSize, missing),
			Args:    []any{arg},
			Batched: true,
		})
	}
	return nil
}

// bind is the SQL for $1 in column c, cast to the column's type, and the
// argument to bind: jsonb and array columns take the value as JSON text.
func bind(c *physical.Column, v any) (string, any, error) {
	switch {
	case c.Type == "jsonb":
		s, err := jsonText(v)
		return "$1::jsonb", JSONArg(s), err
	case strings.HasSuffix(c.Type, "[]"):
		if _, ok := v.([]any); !ok {
			return "", nil, errs.New(errs.UnsupportedBackfill, "column %s: the backfill of a list must be a list", c.Name)
		}
		s, err := jsonText(v)
		return "ARRAY(SELECT pg_catalog.jsonb_array_elements_text($1::jsonb))::" + c.Type, JSONArg(s), err
	}
	switch v.(type) {
	case string, json.Number, bool:
		return "$1::" + c.Type, v, nil
	}
	return "", nil, errs.New(errs.UnsupportedBackfill, "column %s: the backfill %v is not a plain value", c.Name, v)
}

// JSONArg is an argument that is already JSON text (bound as $1::jsonb). It
// is bound as a plain string and shown as it is.
type JSONArg string

func jsonText(v any) (string, error) {
	b, err := jsonx.Marshal(v)
	if err != nil {
		return "", errs.New(errs.UnsupportedBackfill, "the backfill cannot be written as JSON: %v", err)
	}
	return string(b), nil
}

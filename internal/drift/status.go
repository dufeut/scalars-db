package drift

import (
	"context"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/physical"
	"github.com/dufeut/scalars-db/internal/sqlplan"
	"github.com/jackc/pgx/v5"
)

// freshRules is the name of the schema of the rules on a status in the copy to
// compare with.
const freshRules = "scalars_drift_rules"

// realRules puts the real schema in a description of the copy, at the one place
// where Postgres names it: in front of the function. The values and names of the
// author's come before that in a trigger and after it in a function.
func realRules(def string) string {
	const before = "FUNCTION "
	at := strings.Index(def, before+freshRules+".")
	if strings.HasPrefix(def, "CREATE TRIGGER") {
		at = strings.LastIndex(def, before+freshRules+".")
	}
	if at < 0 {
		return def
	}
	at += len(before)
	return def[:at] + sqlplan.StatusSchema + def[at+len(freshRules):]
}

// compareStatus makes the functions of the rules on a status once more, in a
// schema of their own, and compares both schemas. It leaves the savepoint
// scalars_db_status open and the functions there: the triggers of the temporary
// tables need them. They name no temporary table, so their text is the real one.
func compareStatus(ctx context.Context, tx pgx.Tx, s *physical.Schema, user string) ([]Difference, error) {
	have, err := describe(ctx, tx, []string{sqlplan.StatusSchema})
	if err != nil {
		return nil, err
	}
	sql := []string{"SAVEPOINT scalars_db_status"}
	for _, t := range s.Tables {
		functions, _ := sqlplan.TempStatus(s, t, freshRules)
		sql = append(append(sql, functions...), sqlplan.LinkedSQL(s, t, freshRules, user)...)
	}
	if len(sql) > 1 {
		sql = slices.Insert(sql, 1, "CREATE SCHEMA "+freshRules, "REVOKE ALL ON SCHEMA "+freshRules+" FROM PUBLIC")
	}
	if _, err := tx.Exec(ctx, strings.Join(sql, ";\n")); err != nil {
		return nil, err
	}
	want, err := describe(ctx, tx, []string{freshRules})
	if err != nil {
		return nil, err
	}
	for i := range want {
		w := &want[i]
		w.table, w.name = realName(w.table), realName(w.name)
		if w.kind == Function {
			w.def = realRules(w.def)
		}
	}
	return inShort(differences(want, have)), nil
}

// realName is the name of a schema, or of something in it, of the copy.
func realName(name string) string {
	if rest, ok := strings.CutPrefix(name, freshRules); ok {
		return sqlplan.StatusSchema + rest
	}
	return name
}

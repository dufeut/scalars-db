package scalarsdb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dufeut/scalars-db/internal/access"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/history"
	"github.com/dufeut/scalars-db/internal/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// RolesResult is what ApplyRoles changed, or would change.
type RolesResult struct {
	// Changes has one line for each role or right added, changed or removed.
	Changes []string `json:"changes"`
	// Unreached are the models that only owners reach.
	Unreached []string `json:"unreached"`
}

// ApplyRoles makes the roles of a database with access rules those of a
// scalars-roles/1 file, in one transaction; they count from the next request
// on. With check it only says what would change. It refuses a file that names
// a model there isn't, or that drops a role people have.
func ApplyRoles(ctx context.Context, raw []byte, check bool, pool *pgxpool.Pool) (*RolesResult, error) {
	roles, err := access.ParseRoles(raw)
	if err != nil {
		return nil, err
	}
	if pool == nil {
		return nil, errors.New("scalarsdb: roles needs a database")
	}
	var db interface {
		access.Querier
		BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
	} = pool
	if !check {
		conn, release, err := history.Lock(ctx, pool, DefaultLockTimeout)
		if err != nil {
			return nil, err
		}
		defer release()
		db = conn
	}
	s, err := access.Load(ctx, db)
	if err != nil {
		return nil, fmt.Errorf("scalarsdb: %w", err)
	}
	if s == nil {
		return nil, errs.New(errs.APINotPrepared, "the database has no access rules yet; apply a version whose project has access first")
	}
	mode := pgx.TxOptions{}
	if check {
		mode = pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	}
	tx, err := db.BeginTx(ctx, mode)
	if err != nil {
		return nil, fmt.Errorf("scalarsdb: %w", err)
	}
	defer rollbackTx(tx)
	res, err := setRoles(ctx, tx, roles, check)
	if err == nil && !check {
		err = tx.Commit(ctx)
	}
	var coded *errs.Error
	if err != nil && !errors.As(err, &coded) {
		return nil, &errs.Error{Code: failCode(err), Err: err, Message: fmt.Sprintf("set the roles: %v", err)}
	}
	return res, err
}

func setRoles(ctx context.Context, tx pgx.Tx, roles *access.Roles, check bool) (*RolesResult, error) {
	if !check {
		// Nobody gets a role while it goes.
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'; LOCK TABLE scalars_access.members IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return nil, err
		}
	}
	known, err := accessModels(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, r := range roles.Rights() {
		if why := unknownModel(known, r.Model); why != "" {
			return nil, errs.New(errs.InvalidRoles, "%s: %s: %s", r.Role, r.Model, why)
		}
	}
	rows, err := tx.Query(ctx, `SELECT pg_catalog.format('"%s" (%s people)', r.role, count(DISTINCT m.user_id)) FROM scalars_api.roles r JOIN scalars_access.members m ON r.role = ANY (m.roles)
		WHERE r.role <> ALL ($1) GROUP BY r.role ORDER BY r.role`, roles.Names())
	if err != nil {
		return nil, err
	}
	used, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	if len(used) > 0 {
		return nil, errs.New(errs.RoleInUse, "the file leaves out roles that people have: %s; give them another one first", strings.Join(used, ", "))
	}

	res := &RolesResult{Changes: []string{}, Unreached: []string{}}
	rows, err = tx.Query(ctx, `SELECT role FROM scalars_api.roles ORDER BY role COLLATE "C"`)
	if err != nil {
		return nil, err
	}
	had, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, `SELECT role, model, actions, own, linked FROM scalars_api.rights ORDER BY role COLLATE "C", model COLLATE "C"`)
	if err != nil {
		return nil, err
	}
	rights, err := pgx.CollectRows(rows, pgx.RowToStructByPos[access.Right])
	if err != nil {
		return nil, err
	}
	res.Changes = append(res.Changes, roleChanges(had, rights, roles)...)
	for model, a := range known {
		if a == models.AccessWorkspace && !slices.ContainsFunc(roles.Names(), func(r string) bool { return len(roles.Of([]string{r}, model)) > 0 }) {
			res.Unreached = append(res.Unreached, model)
		}
	}
	slices.Sort(res.Unreached)
	if check || len(res.Changes) == 0 {
		return res, nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM scalars_api.rights`); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM scalars_api.roles WHERE role <> ALL ($1)`, roles.Names()); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO scalars_api.roles SELECT pg_catalog.unnest($1::text[]) ON CONFLICT DO NOTHING`, roles.Names()); err != nil {
		return nil, err
	}
	for _, r := range roles.Rights() {
		if _, err := tx.Exec(ctx, `INSERT INTO scalars_api.rights (role, model, actions, own, linked) VALUES ($1, $2, $3, $4, $5)`, r.Role, r.Model, r.Actions, r.Own, r.Linked); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// accessModels is the access of each model of the applied version.
func accessModels(ctx context.Context, tx pgx.Tx) (map[string]string, error) {
	rows, err := tx.Query(ctx, `SELECT model, access FROM scalars_api.models`)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	var model, a string
	_, err = pgx.ForEachRow(rows, []any{&model, &a}, func() error { out[model] = a; return nil })
	return out, err
}

// unknownModel says why a right on pattern means nothing, or "".
func unknownModel(known map[string]string, pattern string) string {
	domain, model, _ := strings.Cut(pattern, ":")
	switch {
	case model == "": // *, $members, $workspace
		return ""
	case model == "*":
		for k := range known {
			if strings.HasPrefix(k, domain+":") {
				return ""
			}
		}
		return "the database has no such domain"
	}
	switch known[pattern] {
	case "":
		return "the database has no such model"
	case models.AccessPrivate:
		return "the model is private, so nobody reaches it through the API"
	case models.AccessShared:
		return "the model is shared: everybody signed in reads it and nobody changes it"
	}
	return ""
}

func roleChanges(had []string, rights []access.Right, roles *access.Roles) []string {
	var out []string
	say := func(r access.Right) string {
		if len(r.Actions) == 0 {
			return "none"
		}
		words := slices.Clone(r.Actions)
		for i, a := range words {
			if a == "read" && r.Linked {
				words[i] += " (linked)"
			} else if slices.Contains(r.Own, a) {
				words[i] += " (own)"
			}
		}
		return strings.Join(words, ", ")
	}
	find := func(in []access.Right, r access.Right) int {
		return slices.IndexFunc(in, func(o access.Right) bool { return o.Role == r.Role && o.Model == r.Model })
	}
	for _, r := range had {
		if !slices.Contains(roles.Names(), r) {
			out = append(out, "remove role "+r)
		}
	}
	for _, r := range roles.Names() {
		if !slices.Contains(had, r) {
			out = append(out, "add role "+r)
		}
	}
	for _, r := range rights {
		switch i := find(roles.Rights(), r); {
		case i < 0 && slices.Contains(roles.Names(), r.Role):
			out = append(out, fmt.Sprintf("%s: remove %s (%s)", r.Role, r.Model, say(r)))
		case i >= 0 && say(roles.Rights()[i]) != say(r):
			out = append(out, fmt.Sprintf("%s: change %s from %s to %s", r.Role, r.Model, say(r), say(roles.Rights()[i])))
		}
	}
	for _, r := range roles.Rights() {
		if find(rights, r) < 0 {
			out = append(out, fmt.Sprintf("%s: add %s (%s)", r.Role, r.Model, say(r)))
		}
	}
	return out
}

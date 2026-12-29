package scalarsdb

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/dufeut/scalars-db/internal/access"
	"github.com/dufeut/scalars-db/internal/attack"
	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
	"github.com/dufeut/scalars-db/internal/physical"
	"github.com/jackc/pgx/v5"
)

// attack tries to get past the access rules at the version the database is at.
// It works in one transaction that is always rolled back.
func (r *runner) attack(ctx context.Context) (*Result, error) {
	if r.job.Roles == nil {
		return nil, errors.New("scalarsdb: attack needs the roles (Roles)")
	}
	roles, err := access.ParseRoles(r.job.Roles)
	if err != nil {
		return nil, err
	}
	samples, err := parseSamples(r.job.Samples)
	if err != nil {
		return nil, err
	}
	release, st, err := r.lockAndLoad(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	res := &Result{Action: Attack, Current: current(st)}
	settings, err := access.Load(ctx, r.db)
	if err != nil {
		return nil, fmt.Errorf("scalarsdb: %w", err)
	}
	if settings == nil || len(st.Applied) == 0 {
		return nil, errs.New(errs.APINotPrepared, "the database has no access rules to attack; apply a version whose project has access first")
	}
	snapshot, err := r.appliedSnapshot(st)
	if err != nil {
		return nil, err
	}
	schema, err := physical.Build(snapshot, r.cat)
	if err != nil {
		return nil, err
	}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("scalarsdb: %w", err)
	}
	defer rollbackTx(tx)
	// Whatever the database's default is: at another level a move with needs is refused.
	if _, err := tx.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL READ COMMITTED"); err != nil {
		return nil, attackErr(err)
	}
	if err := isEmpty(ctx, tx, schema); err != nil {
		return nil, err
	}
	if _, err := setRoles(ctx, tx, roles, false); err != nil {
		return nil, attackErr(err)
	}
	known, err := accessModels(ctx, tx)
	if err != nil {
		return nil, attackErr(err)
	}
	report, err := attack.Run(ctx, tx, attack.Input{Schema: schema, Models: slices.Sorted(maps.Keys(known)), Roles: roles, Settings: *settings, Cat: r.cat, Samples: samples})
	if err != nil {
		return nil, attackErr(err)
	}
	res.Tried, res.Warnings = report.Tried, report.Notes
	for _, f := range report.Findings {
		res.Findings = append(res.Findings, Finding(f))
	}
	return res, nil
}

func attackErr(err error) error {
	var coded *errs.Error
	if errors.As(err, &coded) {
		return err
	}
	return &errs.Error{Code: failCode(err), Err: err, Message: err.Error()}
}

// isEmpty refuses a database that somebody uses.
func isEmpty(ctx context.Context, tx pgx.Tx, s *physical.Schema) error {
	tables := []string{`"scalars_access"."orgs"`}
	for _, t := range s.Tables {
		tables = append(tables, physical.QName(t.Schema, t.Name))
	}
	for _, t := range tables {
		var some bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM "+t+")").Scan(&some); err != nil {
			return attackErr(fmt.Errorf("look for rows in %s: %w", t, err))
		}
		if some {
			return errs.New(errs.AttackNeedsEmpty, "%s has rows; attack only a throwaway database made from the same bundle", t)
		}
	}
	return nil
}

func parseSamples(raw []byte) (map[string][]string, error) {
	if raw == nil {
		return nil, nil
	}
	bad := func(format string, args ...any) error {
		return errs.New(errs.AttackNeedsSample, "the samples file: "+format, args...)
	}
	v, err := jsonx.Decode(raw)
	if err != nil {
		return nil, bad("%v", err)
	}
	o, _ := v.(*jsonx.Object)
	if o == nil {
		return nil, bad(`must be an object: "domain:model.field" to a list of values`)
	}
	out := map[string][]string{}
	for _, k := range o.Keys() {
		e, _ := o.Get(k)
		list, ok := e.([]any)
		if !ok || len(list) == 0 {
			return nil, bad("%s: must be a list of values", k)
		}
		for _, x := range list {
			s, ok := x.(string)
			if !ok {
				b, err := jsonx.Marshal(x)
				if err != nil {
					return nil, bad("%s: %v", k, err)
				}
				s = string(b)
			}
			out[k] = append(out[k], s)
		}
	}
	return out, nil
}

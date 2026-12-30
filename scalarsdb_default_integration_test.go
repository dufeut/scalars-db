//go:build integration

package scalarsdb_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/dufeut/scalars-db/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

// addD and dropD are the domain d with these models.
func addD(models string) string { return `{"kind":"add_domain","name":"d","contents":` + models + `}` }
func dropD(models string) string {
	return `{"kind":"remove_domain","name":"d","contents":` + models + `}`
}

func field(kind, name, def, more string) string {
	return fmt.Sprintf(`{"kind":"%s_field","domain":"d","model":"m","name":%q,"definition":%s,"index":0%s}`, kind, name, def, more)
}

func change(name, from, to, more string) string {
	return fmt.Sprintf(`{"kind":"change_field","domain":"d","model":"m","name":%q,"from":%s,"to":%s%s}`, name, from, to, more)
}

// setDef changes the default of a field of d:m; "" for none.
func setDef(name, from, to string) string {
	s := fmt.Sprintf(`{"kind":"set_db","target":{"level":"field","domain":"d","model":"m","field":%q},"key":"default"`, name)
	if from != "" {
		s += `,"from":` + from
	}
	if to != "" {
		s += `,"to":` + to
	}
	return s + "}"
}

// v7 is a new id, which must be a UUID v7 on every server.
const v7 = `overlay(gen_random_uuid()::text placing '7' from 15)::uuid`

func steps(s ...string) string { return "[" + strings.Join(s, ",") + "]" }

// upDown makes the first version with d, and the second with up.
func upDown(models, up, down string) []byte {
	return bundletest.Make("def", [2]string{steps(addD(models)), steps(dropD(models))}, [2]string{up, down})
}

func rollback(raw []byte, to int) scalarsdb.Job {
	j := apply(raw, intp(to))
	j.Action, j.ConfirmDestroy = scalarsdb.Rollback, true
	return j
}

func confirmed(raw []byte, to *int) scalarsdb.Job {
	j := apply(raw, to)
	j.ConfirmDestroy = true
	return j
}

// gives adds a row with only an id and reads col of it, as text.
func gives(t *testing.T, pool *pgxpool.Pool, table, col, want string) {
	t.Helper()
	got := one(t, pool, `INSERT INTO `+table+` (id) VALUES (`+v7+`) RETURNING coalesce(`+col+`::text, '<null>')`)
	if got != want {
		t.Errorf("%s.%s is %q, want %q", table, col, got, want)
	}
}

func TestDefaultNewRows(t *testing.T) {
	const models = `{"m":{
		"s":{"type":"string","$db":{"default":"x"}},
		"e":{"type":"enum","values":["open","done"],"$db":{"default":"open"}},
		"b":{"type":"boolean","$db":{"default":false}},
		"i":{"type":"int32","$db":{"default":3}},
		"n":{"type":"decimal","precision":6,"scale":2,"$db":{"default":"0.50"}},
		"z":{"type":"string","nullable":true,"$db":{"default":"z"}},
		"t":{"type":"date_time","$db":{"default":"now"}},
		"day":{"type":"date","$db":{"default":"now"}}}}`
	project := func(k string) string {
		return fmt.Sprintf(`{"kind":"set_db","target":{"level":"project"},"key":"access",%q:"workspace"}`, k)
	}
	for name, raw := range map[string][]byte{
		"open":   bundletest.Make("def", [2]string{steps(addD(models)), steps(dropD(models))}),
		"access": bundletest.Make("def", [2]string{steps(project("to"), addD(models)), steps(dropD(models), project("from"))}),
	} {
		t.Run(name, func(t *testing.T) {
			onBoth(t, func(t *testing.T, env string) {
				pool, _ := at.New(t, env)
				mustRun(t, pool, ownJob(raw, nil))
				insert := `INSERT INTO d_m (id) VALUES (` + v7 + `)`
				if name == "access" {
					if _, err := at.By("boss", "").One(pool, `SELECT workspace_id FROM scalars_access.create_org('A')`); err != nil {
						t.Fatal(err)
					}
					insert = `INSERT INTO d_m (id, workspace_id) SELECT ` + v7 + `, id FROM scalars_access.workspaces`
				}
				const read = ` RETURNING concat_ws('|', s, e, b, i, n, z, t = now(), day = (now() AT TIME ZONE 'UTC')::date)`
				for _, zone := range []string{"UTC", "Pacific/Kiritimati", "Pacific/Pago_Pago"} {
					tx, err := pool.Begin(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					var got string
					if _, err = tx.Exec(t.Context(), `SET LOCAL timezone = '`+zone+`'`); err == nil {
						err = tx.QueryRow(t.Context(), insert+read).Scan(&got)
					}
					if undo := tx.Rollback(t.Context()); err != nil || undo != nil {
						t.Fatal(err, undo)
					}
					if want := "x|open|f|3|0.50|z|t|t"; got != want {
						t.Errorf("%s: %s, want %s", zone, got, want)
					}
				}
				given := strings.NewReplacer("(id", "(s, z, id", "VALUES (", "VALUES ('y', NULL, ", "SELECT over", "SELECT 'y', NULL, over").Replace(insert)
				if got := one(t, pool, given+` RETURNING s || coalesce(z, '<null>')`); got != "y<null>" {
					t.Errorf("given: %s", got)
				}
				noDrift(t, pool, raw)
			})
		})
	}
}

func TestDefaultLeavesRows(t *testing.T) {
	const start = `{"m":{"a":{"type":"string","nullable":true}}}`
	const can, must = `{"type":"string","nullable":true,"$db":{"default":"new"}}`, `{"type":"string","$db":{"default":"new"}}`
	for name, c := range map[string]struct{ def, fill, old string }{
		"nullable": {can, "", "<null>"}, "required": {must, `,"backfill":"old"`, "old"}, "required, none": {must, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			raw := upDown(start, steps(field("add", "f", c.def, c.fill)), steps(field("remove", "f", c.def, "")))
			onBoth(t, func(t *testing.T, env string) {
				pool := testdb.New(t, env)
				mustRun(t, pool, apply(raw, intp(1)))
				exec(t, pool, `INSERT INTO d_m (id) VALUES (`+v7+`)`)
				if c.old == "" {
					_, err := run(t, pool, apply(raw, nil))
					if codeOf(err) != scalarsdb.BackfillRequired {
						t.Errorf("without a backfill: %v", err)
					}
					return
				}
				mustRun(t, pool, apply(raw, nil))
				if got := one(t, pool, `SELECT coalesce(f, '<null>') FROM d_m`); got != c.old {
					t.Errorf("the old row has %q, want %q", got, c.old)
				}
				gives(t, pool, "d_m", "f", "new")
				noDrift(t, pool, raw)
			})
		})
	}
}

// there and back: at each version a new row has what defaults says, twice.
func thereAndBack(t *testing.T, raw []byte, table, col [2]string, want [2]string) {
	t.Helper()
	onBoth(t, func(t *testing.T, env string) {
		pool := testdb.New(t, env)
		mustRun(t, pool, apply(raw, intp(1)))
		for range 2 {
			gives(t, pool, table[0], col[0], want[0])
			noDrift(t, pool, raw)
			mustRun(t, pool, confirmed(raw, nil))
			gives(t, pool, table[1], col[1], want[1])
			noDrift(t, pool, raw)
			exec(t, pool, `DELETE FROM `+table[1])
			mustRun(t, pool, rollback(raw, 1))
		}
	})
}

func TestDefaultAndTypes(t *testing.T) {
	m, f := [2]string{"d_m", "d_m"}, [2]string{"f", "f"}
	num := func(db string) string { return `{"type":"int32"` + db + `}` }
	str := func(db string) string { return `{"type":"string"` + db + `}` }
	d := func(v string) string { return `,"$db":{"default":` + v + `}` }
	enum := func(values, db string) string { return `{"type":"enum","values":[` + values + `]` + db + `}` }
	for name, c := range map[string]struct {
		first, up, down string
		want            [2]string
	}{
		"the type, then the default": {num(d("3")),
			steps(change("f", num(d("3")), str(d("3")), ""), setDef("f", "3", `"three"`)),
			steps(setDef("f", `"three"`, "3"), change("f", str(d("3")), num(d("3")), "")), [2]string{"3", "three"}},
		"the default, then the type": {num(d("3")),
			steps(setDef("f", "3", `"three"`), change("f", num(d(`"three"`)), str(d(`"three"`)), "")),
			steps(change("f", str(d(`"three"`)), num(d(`"three"`)), ""), setDef("f", `"three"`, "3")), [2]string{"3", "three"}},
		"a type that takes it too": {num(d("3")),
			steps(change("f", num(d("3")), `{"type":"int64"`+d("3")+`}`, "")),
			steps(change("f", `{"type":"int64"`+d("3")+`}`, num(d("3")), "")), [2]string{"3", "3"}},
		"there and back in one version": {num(d("3")),
			steps(change("f", num(d("3")), str(d("3")), ""), change("f", str(d("3")), num(d("3")), "")),
			steps(change("f", num(d("3")), str(d("3")), ""), change("f", str(d("3")), num(d("3")), "")), [2]string{"3", "3"}},
		"none any more": {`{"type":"string","nullable":true` + d(`"x"`) + `}`,
			steps(setDef("f", `"x"`, "")), steps(setDef("f", "", `"x"`)), [2]string{"x", "<null>"}},
		"another enum": {enum(`"a","b"`, d(`"a"`)),
			steps(change("f", enum(`"a","b"`, d(`"a"`)), str(d(`"a"`)), "")),
			steps(change("f", str(d(`"a"`)), enum(`"a","b"`, d(`"a"`)), "")), [2]string{"a", "a"}},
	} {
		t.Run(name, func(t *testing.T) {
			thereAndBack(t, upDown(`{"m":{"f":`+c.first+`}}`, c.up, c.down), m, f, c.want)
		})
	}
	t.Run("an old word of an enum", func(t *testing.T) { // the rollback uses it in the transaction that brings it back
		thereAndBack(t, upDown(`{"m":{"f":`+enum(`"a","b"`, d(`"b"`))+`}}`,
			steps(setDef("f", `"b"`, `"a"`), change("f", enum(`"a","b"`, d(`"a"`)), enum(`"a"`, d(`"a"`)), "")),
			steps(change("f", enum(`"a"`, d(`"a"`)), enum(`"a","b"`, d(`"a"`)), ""), setDef("f", `"a"`, `"b"`))), m, f, [2]string{"b", "a"})
	})
	t.Run("a new word of an enum", func(t *testing.T) {
		raw := upDown(`{"m":{"f":`+enum(`"a"`, d(`"a"`))+`}}`,
			steps(change("f", enum(`"a"`, d(`"a"`)), enum(`"a","b"`, d(`"a"`)), ""), setDef("f", `"a"`, `"b"`)),
			steps(setDef("f", `"b"`, `"a"`), change("f", enum(`"a","b"`, d(`"a"`)), enum(`"a"`, d(`"a"`)), "")))
		thereAndBack(t, raw, m, f, [2]string{"a", "b"})
	})
}

func TestDefaultTexts(t *testing.T) {
	for _, s := range []string{`it's`, `a\\b`, `\\'); DROP TABLE d_m; --`, `100%`, `%s`, `now()`, `now`, `$1`, `'); DROP TABLE d_m; --`, ``} {
		t.Run(s, func(t *testing.T) {
			models := `{"m":{"f":{"type":"string","$db":{"default":"` + s + `"}}}}`
			raw := bundletest.Make("def", [2]string{steps(addD(models)), steps(dropD(models))})
			onBoth(t, func(t *testing.T, env string) {
				pool := testdb.New(t, env)
				// The old way to read a backslash, which a database may still have.
				exec(t, pool, `ALTER DATABASE "`+pool.Config().ConnConfig.Database+`" SET standard_conforming_strings = off`)
				pool.Reset()
				mustRun(t, pool, apply(raw, nil))
				gives(t, pool, "d_m", "f", strings.ReplaceAll(s, `\\`, `\`))
				noDrift(t, pool, raw)
			})
		})
	}
}

func TestDefaultMoves(t *testing.T) {
	const x, y = `{"type":"string","nullable":true,"$db":{"default":"x"}}`, `{"type":"string","nullable":true,"$db":{"default":"y"}}`
	const start = `{"m":{"a":` + x + `,"b":` + y + `}}`
	tables := func(from, to string) string {
		s := `{"kind":"set_db","target":{"level":"project"},"key":"tables"`
		if from != "" {
			s += `,"from":"` + from + `"`
		}
		if to != "" {
			s += `,"to":"` + to + `"`
		}
		return s + "}"
	}
	renameField := func(from, to, more string) string {
		return `{"kind":"rename_field","domain":"d","model":"m","from":"` + from + `","to":"` + to + `","rewrites":[]` + more + `}`
	}
	const back = `,"reversed":true`
	for name, c := range map[string]struct {
		up, down   string
		table, col [2]string
		want       [2]string
	}{
		"a field": {steps(renameField("a", "c", "")), steps(renameField("c", "a", back)),
			[2]string{"d_m", "d_m"}, [2]string{"a", "c"}, [2]string{"x", "x"}},
		"a model": {steps(`{"kind":"rename_model","domain":"d","from":"m","to":"n","rewrites":[]}`), steps(`{"kind":"rename_model","domain":"d","from":"n","to":"m","rewrites":[],"reversed":true}`),
			[2]string{"d_m", "d_n"}, [2]string{"a", "a"}, [2]string{"x", "x"}},
		"a domain": {steps(`{"kind":"rename_domain","from":"d","to":"g","rewrites":[]}`), steps(`{"kind":"rename_domain","from":"g","to":"d","rewrites":[],"reversed":true}`),
			[2]string{"d_m", "g_m"}, [2]string{"a", "a"}, [2]string{"x", "x"}},
		"schemas": {steps(tables("", "schema")), steps(tables("schema", "")),
			[2]string{"d_m", "d.m"}, [2]string{"a", "a"}, [2]string{"x", "x"}},
		"the name of another": {steps(field("remove", "a", x, ""), renameField("b", "a", "")), steps(renameField("a", "b", back), field("add", "a", x, "")),
			[2]string{"d_m", "d_m"}, [2]string{"a", "a"}, [2]string{"x", "y"}},
		"two change names": {steps(renameField("a", "c", ""), renameField("b", "a", ""), renameField("c", "b", "")), steps(renameField("b", "c", back), renameField("a", "b", back), renameField("c", "a", back)),
			[2]string{"d_m", "d_m"}, [2]string{"a", "a"}, [2]string{"x", "y"}},
	} {
		t.Run(name, func(t *testing.T) { thereAndBack(t, upDown(start, c.up, c.down), c.table, c.col, c.want) })
	}
}

// A default its column would refuse is found before anything changes: Postgres
// takes it, and refuses each new row later.
func TestWrongDefault(t *testing.T) {
	def := func(typ, v string) string { return `{` + typ + `,"$db":{"default":` + v + `}}` }
	const can = `"nullable":true,`
	for name, c := range map[string]struct{ typ, value string }{
		"a phone":      {`"type":"phone"`, `"abc"`},
		"an email":     {`"type":"email"`, `"A@b.co"`},
		"too long":     {`"type":"string","max":3`, `"long"`},
		"no whole one": {`"type":"int32"`, `1.5`},
		"too large":    {`"type":"int16"`, `70000`},
		"no such day":  {`"type":"date"`, `"2026-02-31"`},
		"not an uuid":  {`"type":"uuid"`, `"x"`},
	} {
		t.Run(name, func(t *testing.T) {
			bad := def(can+c.typ, c.value)
			start := `{"m":{"a":{"type":"string","nullable":true}}}`
			plain := `{"type":"string","nullable":true,"$db":{"default":` + c.value + `}}`
			var typed []byte // a type that makes a default wrong that was right
			if strings.HasPrefix(c.value, `"`) {
				typed = upDown(`{"m":{"f":`+plain+`}}`, steps(change("f", plain, bad, "")), steps(change("f", bad, plain, "")))
			}
			for way, raw := range map[string][]byte{
				"first": upDown(`{"m":{"f":`+bad+`}}`, steps(setDef("f", c.value, "")), steps(setDef("f", "", c.value))),
				"later": upDown(start, steps(field("add", "f", bad, "")), steps(field("remove", "f", bad, ""))),
				"typed": typed,
			} {
				if raw == nil {
					continue
				}
				t.Run(way, func(t *testing.T) {
					onBoth(t, func(t *testing.T, env string) {
						pool := testdb.New(t, env)
						version := 1
						if way != "first" {
							mustRun(t, pool, apply(raw, intp(1)))
							exec(t, pool, `INSERT INTO d_m (id) VALUES (`+v7+`)`)
							version = 2
						}
						_, err := run(t, pool, confirmed(raw, intp(version)))
						if codeOf(err) != scalarsdb.UnsupportedSetting || !strings.Contains(err.Error(), "default") || !strings.Contains(err.Error(), `"f"`) || !strings.Contains(err.Error(), "nothing of the revision was applied") {
							t.Fatalf("%v", err)
						}
						if got := rows(t, pool); len(got) != version-1 {
							t.Errorf("history: %+v", got)
						}
						if version == 2 {
							noDrift(t, pool, raw)
						} else if n := count(t, pool, `SELECT count(*) FROM pg_class WHERE relname = 'd_m'`); n != 0 {
							t.Error("the table is there")
						}
					})
				})
			}
		})
	}
}

// Stopped after every statement, a version still ends with its defaults.
func TestStoppedDefaults(t *testing.T) {
	num, str := `{"type":"int32","$db":{"default":3}}`, `{"type":"string","$db":{"default":3}}`
	add := `{"type":"string","$db":{"default":"new"}}`
	raw := upDown(`{"m":{"f":`+num+`,"g":{"type":"enum","values":["a"],"$db":{"default":"a"}}}}`,
		steps(change("f", num, `{"type":"string","$db":{"default":3}}`, ""), setDef("f", "3", `"three"`),
			field("add", "h", add, `,"backfill":"old"`),
			change("g", `{"type":"enum","values":["a"],"$db":{"default":"a"}}`, `{"type":"enum","values":["a","b"],"$db":{"default":"a"}}`, ""), setDef("g", `"a"`, `"b"`)),
		steps(setDef("g", `"b"`, `"a"`), change("g", `{"type":"enum","values":["a","b"],"$db":{"default":"a"}}`, `{"type":"enum","values":["a"],"$db":{"default":"a"}}`, ""),
			field("remove", "h", add, ""), setDef("f", `"three"`, "3"), change("f", str, num, "")))
	onBoth(t, func(t *testing.T, env string) {
		pool := testdb.New(t, env)
		mustRun(t, pool, apply(raw, intp(1)))
		exec(t, pool, `INSERT INTO d_m (id) VALUES (`+v7+`)`)
		trace := &stopper{}
		cfg := pool.Config().Copy()
		cfg.ConnConfig.Tracer, cfg.MaxConns = trace, 1
		traced, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer traced.Close()
		state, stops, moved := position(t, pool), 0, 0
		for n := 1; ; n++ {
			ctx, cancel := context.WithCancel(t.Context())
			trace.left, trace.stop = n, cancel
			_, err := scalarsdb.Run(ctx, confirmed(raw, nil), traced)
			trace.stop = nil
			cancel()
			if err == nil {
				break
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("stopped after %d statements: %v", n, err)
			}
			if stops++; stops > 2000 {
				t.Fatal("it never ends")
			}
			if now := position(t, pool); now != state {
				state, n = now, 0
				moved++
				if moved == 2 { // the app goes on writing, and knows nothing of h
					exec(t, pool, `INSERT INTO d_m (id, f, g) VALUES (`+v7+`, '7', 'a')`)
				}
			}
		}
		if moved < 2 {
			t.Errorf("left partial only %d times", moved)
		}
		gives(t, pool, "d_m", "concat_ws('|', f, g, h)", "three|b|new")
		if got := one(t, pool, `SELECT string_agg(concat_ws('|', f, g, h), ' ' ORDER BY f) FROM d_m WHERE f <> 'three'`); got != "3|a|old 7|a|new" {
			t.Errorf("old rows: %s", got)
		}
		noDrift(t, pool, raw)
	})
}

func TestAttackKnowsDefaults(t *testing.T) {
	const models = `{"m":{"title":"string",
		"state":{"type":"string","$db":{"default":"open","set":"later"}},
		"kind":{"type":"string","nullable":true,"$db":{"default":"x"}},
		"done":{"type":"date_time","nullable":true,"$db":{"default":"now","set":"never"}}},
		"empty":{"at":{"type":"date_time","$db":{"default":"now","set":"never"}}},
		"tree":{"up":{"type":"link","to":"tree"},"n":{"type":"int32","$db":{"default":0}}},
		"list":{"$db":{"access":"shared"},"n":{"type":"int32","$db":{"default":0}}}}`
	raw := bundletest.Make("def", [2]string{steps(fmt.Sprintf(ownProject, "to"), addD(models)), steps(dropD(models), fmt.Sprintf(ownProject, "from"))})
	roles := rolesOf(`{"agent":{"d:*":{"read":"all","add":"all","change":"own","delete":"own"}},"asker":{"d:m":{"read":"own","add":"all"}}}`)
	for _, b := range []struct{ name, sql, table, action, what string }{
		{"as it should be", "", "", "", ""},
		{"a required one gone", `ALTER TABLE d_m ALTER state DROP DEFAULT`, "d_m", "add", "state"},
		{"an optional one gone", `ALTER TABLE d_m ALTER kind DROP DEFAULT`, "d_m", "add", "kind"},
		{"one nobody writes gone", `ALTER TABLE d_m ALTER done DROP DEFAULT`, "d_m", "add", "done"},
		{"a shared model's gone", `ALTER TABLE d_list ALTER n DROP DEFAULT`, "d_list", "add", "n"},
		{"given too early", `GRANT INSERT (state) ON d_m TO ` + at.User, "d_m", "add", "state"},
	} {
		t.Run(b.name, func(t *testing.T) {
			onBoth(t, func(t *testing.T, env string) {
				pool, _ := at.New(t, env)
				mustRun(t, pool, ownJob(raw, nil))
				if b.sql != "" {
					exec(t, pool, b.sql)
				}
				res, err := run(t, pool, scalarsdb.Job{Action: scalarsdb.Attack, Bundle: raw, Roles: roles})
				if err != nil {
					t.Fatal(err)
				}
				if b.sql == "" && len(res.Findings) > 0 {
					t.Error(show(res.Findings))
				}
				if b.sql != "" && !found(res.Findings, `"public"."`+b.table+`"`, b.action, b.what) {
					t.Errorf("not noticed; found\n%s", show(res.Findings))
				}
			})
		})
	}
}

// An app goes on adding rows, as version 1 has them, while version 2 fills in
// what is there: at every point where the run could stop, its rows are taken.
func TestAppWritesWhileDefaultsCome(t *testing.T) {
	const three, wide = `{"type":"int32","$db":{"default":3}}`, `{"type":"int64","$db":{"default":3}}`
	const a, b = `{"type":"string","$db":{"default":"a"}}`, `{"type":"string","$db":{"default":"b"}}`
	for name, c := range map[string][3]string{
		"two new fields": {`{"m":{"f":` + three + `}}`,
			steps(field("add", "a", a, `,"backfill":"old"`), field("add", "b", b, `,"backfill":"old"`)),
			steps(field("remove", "b", b, ""), field("remove", "a", a, ""))},
		"a new type, then a new field": {`{"m":{"f":` + three + `}}`,
			steps(change("f", three, wide, ""), field("add", "b", b, `,"backfill":"old"`)),
			steps(field("remove", "b", b, ""), change("f", wide, three, ""))},
		"a default in a step of its own": {`{"m":{"f":` + three + `}}`,
			steps(field("add", "a", `"string"`, `,"backfill":"old"`), setDef("a", "", `"a"`), field("add", "b", b, `,"backfill":"old"`)),
			steps(field("remove", "b", b, ""), setDef("a", `"a"`, ""), field("remove", "a", `"string"`, ""))},
		"a new type, then a new word": {`{"m":{"f":` + three + `,"e":{"type":"enum","values":["x"],"nullable":true}}}`,
			steps(change("f", three, wide, ""), change("e", `{"type":"enum","values":["x"],"nullable":true}`, `{"type":"enum","values":["x","y"],"nullable":true}`, "")),
			steps(change("e", `{"type":"enum","values":["x","y"],"nullable":true}`, `{"type":"enum","values":["x"],"nullable":true}`, ""), change("f", wide, three, ""))},
	} {
		t.Run(name, func(t *testing.T) {
			raw := upDown(c[0], c[1], c[2])
			onBoth(t, func(t *testing.T, env string) {
				pool := testdb.New(t, env)
				mustRun(t, pool, apply(raw, intp(1)))
				write := func() {
					t.Helper()
					if _, err := pool.Exec(t.Context(), `INSERT INTO d_m (id) VALUES (`+v7+`)`); err != nil {
						t.Errorf("at %s: %v", position(t, pool), err)
					}
				}
				write()
				trace := &stopper{}
				cfg := pool.Config().Copy()
				cfg.ConnConfig.Tracer, cfg.MaxConns = trace, 1
				traced, err := pgxpool.NewWithConfig(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer traced.Close()
				state, stops := position(t, pool), 0
				for n := 1; ; n++ {
					ctx, cancel := context.WithCancel(t.Context())
					trace.left, trace.stop = n, cancel
					_, err := scalarsdb.Run(ctx, confirmed(raw, nil), traced)
					trace.stop = nil
					cancel()
					if err == nil {
						break
					}
					if !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
					if now := position(t, pool); now != state {
						state, n = now, 0
						stops++
						write()
					}
					if stops > 50 || n > 500 {
						t.Fatal("it never ends")
					}
				}
				if stops == 0 {
					t.Error("never left partial, so nothing was tried")
				}
				write()
				if n := count(t, pool, `SELECT count(*) FROM d_m WHERE f <> 3`); n != 0 {
					t.Errorf("%d rows without the default", n)
				}
				noDrift(t, pool, raw)
			})
		})
	}
}

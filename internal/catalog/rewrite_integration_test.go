//go:build integration

package catalog

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/dufeut/scalars-db/internal/testdb"
)

// Postgres itself says which changes rewrite a table: each scalars type added
// as a column, and each kind of storage changed to each other one.
func TestRewritesAsPostgres(t *testing.T) {
	for _, env := range []string{"SCALARS_DB_TEST_URL", "SCALARS_DB_TEST_URL_18"} {
		t.Run(env, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			c := Default()
			pool := testdb.New(t, env)
			if _, err := pool.Exec(ctx, SQL()); err != nil {
				t.Fatal(err)
			}
			conn, err := pool.Acquire(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Release()
			// rewritten runs change on a new empty table and rolls back; ok is
			// false when Postgres refuses it.
			rewritten := func(create, change string) (yes, ok bool) {
				tx, err := conn.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback(ctx)
				var before, after uint32
				if _, err := tx.Exec(ctx, "SET LOCAL TimeZone = 'America/New_York'"); err != nil {
					t.Fatal(err)
				}
				if _, err := tx.Exec(ctx, "CREATE TABLE e ("+create+")"); err != nil {
					t.Fatal(create, err)
				}
				if err := tx.QueryRow(ctx, "SELECT pg_relation_filenode('e')").Scan(&before); err != nil {
					t.Fatal(err)
				}
				if _, err := tx.Exec(ctx, change); err != nil {
					return false, false
				}
				if err := tx.QueryRow(ctx, "SELECT pg_relation_filenode('e')").Scan(&after); err != nil {
					t.Fatal(err)
				}
				return before != after, true
			}

			names := make([]string, 0, len(c.Types))
			for n, ty := range c.Types {
				if n == ty.Name { // not an alias
					names = append(names, n)
				}
			}
			slices.Sort(names)
			some := []string{"varchar(5)", "varchar(9)", "numeric(12)", "numeric(12, 2)", "numeric(14, 2)", "numeric(14, 3)", "text[]", "scalars.email[]"}
			storage := map[string]bool{}
			added := 0
			for _, n := range names {
				pg := c.Types[n].PG
				if pg.Domain == "" {
					continue
				}
				for _, typ := range []string{pg.Domain, pg.Type, pg.Domain + "[]"} {
					got, ok := rewritten("i int", "ALTER TABLE e ADD COLUMN c "+typ)
					if !ok {
						t.Fatalf("add %s refused", typ)
					}
					if want := c.AddRewrites(typ); got != want {
						t.Errorf("add %s: Postgres rewrites %t, AddRewrites %t", typ, got, want)
					}
					added++
				}
				if k := fmt.Sprint(pg.Type, pg.DomainCheck != ""); !storage[k] {
					storage[k] = true
					some = append(some, pg.Domain)
					if !slices.Contains(some, pg.Type) {
						some = append(some, pg.Type)
					}
				}
			}
			changed := 0
			for _, a := range some {
				for _, b := range some {
					if a == b {
						continue
					}
					got, ok := rewritten("c "+a, "ALTER TABLE e ALTER COLUMN c TYPE "+b+" USING c::"+b)
					if !ok {
						continue
					}
					if want := c.ChangeRewrites(a, b); got != want {
						t.Errorf("%s to %s: Postgres rewrites %t, ChangeRewrites %t", a, b, got, want)
					}
					changed++
				}
			}
			t.Logf("%d adds, %d changes between %d types", added, changed, len(some))
			if added < 100 || changed < 300 {
				t.Error("too few to mean anything")
			}
		})
	}
}

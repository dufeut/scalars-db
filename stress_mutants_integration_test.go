//go:build integration && stress

package scalarsdb_test

import (
	"context"
	"fmt"
	"math/rand"
	"sync"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/chaos"
	"github.com/dufeut/scalars-db/internal/testdb"
)

// A damaged bundle that still passes every check must also run: up, down to
// its start and up again, with the same schema. SDB-R10 collects the ones
// Postgres refuses instead (a check accepted what no database can hold).
func TestStressMutantsApply(t *testing.T) {
	want := 60
	if chaos.Soak() {
		want = 3000
	}
	base := seed(t)
	var mu sync.Mutex
	refused := map[string]string{}
	const parts = 6
	for p := range parts {
		t.Run(fmt.Sprint(p), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewSource(base + int64(p)))
			for done := 0; done < want/parts; {
				raw := mutant(t, r, sample(t, "shop-v0-v4"))
				if _, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.Plan, Bundle: raw}, nil); err != nil {
					continue
				}
				done++
				t.Run("bundle", func(t *testing.T) {
					pool := testdb.New(t, url18)
					if _, err := run(t, pool, apply(raw, nil)); err != nil {
						mu.Lock()
						refused[fmt.Sprintf("%.160v", err)] = string(raw)
						mu.Unlock()
						if codeOf(err) != scalarsdb.SQLFailed {
							t.Errorf("%v on bundle:\n%s", err, raw)
						}
						return
					}
					up := fingerprint(t, pool)
					noDrift(t, pool, raw)
					for v := 3; v > 0; v-- {
						mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(v), ConfirmDestroy: true})
						noDrift(t, pool, raw)
					}
					mustRun(t, pool, scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(0), ConfirmDestroy: true})
					if n := userTables(t, pool); n != 0 {
						t.Errorf("%d tables left after rolling back to 0:\n%s", n, raw)
					}
					mustRun(t, pool, apply(raw, nil))
					if again := fingerprint(t, pool); again != up {
						t.Errorf("up, down, up differs:\n%s\nfirst:\n%s\nbundle:\n%s", again, up, raw)
					}
				})
			}
		})
	}
	t.Cleanup(func() {
		for e := range refused {
			t.Logf("refused by Postgres only: %s", e)
		}
	})
}

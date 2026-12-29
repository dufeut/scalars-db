package sqlplan_test

import (
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dufeut/scalars-db/contract"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/sqlplan"
)

var update = flag.Bool("update", false, "rewrite the golden SQL files")

// golden compares got with testdata/golden/<dir>/<file>, or rewrites it.
func golden(t *testing.T, dir, file, got string) {
	t.Helper()
	path := filepath.Join("testdata", "golden", dir, file)
	got += "\n"
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs from the plan:\n--- want\n%s\n--- got\n%s", path, want, got)
	}
}

func TestGolden(t *testing.T) {
	names, err := fs.Glob(contract.Examples, "examples/*.migrations.json")
	if err != nil || len(names) == 0 {
		t.Fatalf("no samples: %v", err)
	}
	cat := catalog.Default()
	for _, n := range names {
		name := strings.TrimSuffix(filepath.Base(n), ".migrations.json")
		t.Run(name, func(t *testing.T) {
			b := sample(t, name)
			if b.Baseline != nil {
				segs, err := sqlplan.PlanBase(b.Base, cat)
				if err != nil {
					t.Fatalf("PlanBase: %v", err)
				}
				golden(t, name, "base.sql", sqlplan.Text(segs))
			}
			for _, r := range b.Revisions {
				for _, down := range []bool{false, true} {
					p, err := sqlplan.PlanRevision(t.Context(), b, r.Version, down, cat, "app_user")
					if err != nil {
						t.Fatalf("revision %d (down %v): %v", r.Version, down, err)
					}
					dir := "up"
					if down {
						dir = "down"
					}
					golden(t, name, r.Revision+"."+dir+".sql", sqlplan.Text(p.Segments))
				}
			}
		})
	}
}

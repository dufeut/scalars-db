//go:build integration

package scalarsdb_test

import (
	"context"
	"strings"
	"testing"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/bundle"
	"github.com/dufeut/scalars-db/internal/catalog"
	"github.com/dufeut/scalars-db/internal/sqlplan"
	"github.com/dufeut/scalars-db/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

// shapeSQL describes every column, constraint, index and enum, one per line.
const shapeSQL = `SELECT string_agg(l, E'\n' ORDER BY l) FROM (
 SELECT 'col '||c.oid::regclass||'.'||a.attname||' '||format_type(a.atttypid,a.atttypmod)||' nn='||a.attnotnull||' def='||coalesce(pg_get_expr(d.adbin,d.adrelid),'') l
 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace JOIN pg_attribute a ON a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped
 LEFT JOIN pg_attrdef d ON d.adrelid=c.oid AND d.adnum=a.attnum WHERE c.relkind='r' AND n.nspname NOT IN ('pg_catalog','information_schema','scalars','scalars_db', 'scalars_api', 'scalars_access')
 UNION ALL SELECT 'con '||conrelid::regclass||' '||conname||' '||pg_get_constraintdef(o.oid) FROM pg_constraint o JOIN pg_class c ON c.oid=conrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname NOT IN ('pg_catalog','information_schema','scalars','scalars_db', 'scalars_api', 'scalars_access')
 UNION ALL SELECT 'idx '||indexdef FROM pg_indexes WHERE schemaname NOT IN ('pg_catalog','information_schema','scalars','scalars_db', 'scalars_api', 'scalars_access')
 UNION ALL SELECT 'enum '||t.oid::regtype||' '||string_agg(enumlabel, ',' ORDER BY enumsortorder) FROM pg_enum e JOIN pg_type t ON t.oid=enumtypid GROUP BY t.oid) x`

func shape(t *testing.T, p *pgxpool.Pool) string {
	var s *string
	if err := p.QueryRow(context.Background(), shapeSQL).Scan(&s); err != nil {
		t.Fatal(err)
	}
	if s == nil {
		return ""
	}
	return *s
}

// A migrated database must have exactly the schema of one built from the
// snapshot, at every version, going up and coming back down.
func TestMigratedMatchesFresh(t *testing.T) {
	raw := sample(t, "shop-v0-v4")
	b, err := bundle.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Check(catalog.Default()); err != nil {
		t.Fatal(err)
	}
	up := testdb.New(t, url16)
	want := map[int]string{0: ""}
	for i, rev := range b.Revisions {
		fresh := testdb.New(t, url16)
		if _, err := fresh.Exec(context.Background(), catalog.SQL()); err != nil {
			t.Fatal(err)
		}
		segs, err := sqlplan.PlanBase(rev.Snapshot, catalog.Default())
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range segs {
			for _, st := range s.Statements {
				exec(t, fresh, st.SQL)
			}
		}
		want[i+1] = shape(t, fresh)
		mustRun(t, up, apply(raw, intp(i+1)))
		if got := shape(t, up); got != want[i+1] {
			t.Errorf("UP to %d\n-- migrated\n%s\n-- fresh\n%s", i+1, got, want[i+1])
		}
		noDrift(t, up, raw)
	}
	for k := len(b.Revisions) - 1; k >= 0; k-- {
		mustRun(t, up, scalarsdb.Job{Action: scalarsdb.Rollback, Bundle: raw, To: intp(k), ConfirmDestroy: true})
		if got := shape(t, up); got != want[k] {
			t.Errorf("DOWN to %d\n-- migrated\n%s\n-- fresh\n%s", k, got, want[k])
		}
		noDrift(t, up, raw)
	}
}

// Tables go to public even when the connection's search_path starts elsewhere:
// a later run on another connection must find them.
func TestSearchPathIgnored(t *testing.T) {
	pool := testdb.New(t, url16)
	exec(t, pool, `CREATE SCHEMA other`)
	cfg := pool.Config()
	cfg.ConnConfig.RuntimeParams["search_path"] = "other, public"
	elsewhere, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer elsewhere.Close()

	raw := people(t, "anon")
	mustRun(t, elsewhere, apply(raw, intp(1)))
	if !tableExists(t, pool, "public.app_person") {
		t.Error("want app_person in public")
	}
	mustRun(t, pool, apply(raw, nil))
}

// scalars.sql holds characters that only UTF-8 has.
func TestOnlyUTF8(t *testing.T) {
	raw := sample(t, "shop-v0-v4")
	for _, env := range []string{url16, url18} {
		for _, encoding := range []string{"LATIN1", "SQL_ASCII"} {
			pool := testdb.NewEncoded(t, env, encoding)
			_, err := run(t, pool, apply(raw, nil))
			if codeOf(err) != scalarsdb.UnsupportedServer || !strings.Contains(err.Error(), "UTF-8") || !strings.Contains(err.Error(), encoding) {
				t.Errorf("%s: %v", encoding, err)
			}
			if n := count(t, pool, `SELECT count(*) FROM pg_namespace WHERE nspname LIKE 'scalars%'`); n != 0 {
				t.Errorf("%s: something was made", encoding)
			}
		}
	}
}

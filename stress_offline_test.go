//go:build stress

package scalarsdb_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	scalarsdb "github.com/dufeut/scalars-db"
	"github.com/dufeut/scalars-db/internal/bundletest"
	"github.com/dufeut/scalars-db/internal/chaos"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

// oneRevision is a bundle of one revision; every down step is given.
func oneRevision(t testing.TB, up, down, snapshot string) []byte {
	t.Helper()
	zero := strings.Repeat("0", 64)
	risk := func(steps string) string {
		return "[" + strings.TrimSuffix(strings.Repeat("[],", strings.Count(steps, `"kind"`)), ",") + "]"
	}
	raw := fmt.Sprintf(`{"format":"scalars-migrations/1","project":{"id":"stress","name":"Stress"},"from":null,
		"to":{"version":1,"checksum":"%[1]s"},"base":{},"revisions":[{"revision":"001","version":1,"name":"a","message":"a",
		"createdAt":"2026-01-01T00:00:00.000Z","scalarsVersion":"0.10.0","hasProblems":false,"up":[%[2]s],"down":[%[3]s],
		"risk":{"up":%[4]s,"down":%[5]s},"snapshot":%[6]s,"checksum":"%[1]s"}]}`, zero, up, down, risk(up), risk(down), snapshot)
	out, err := bundletest.Rechain([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// domainBundle adds domain app with contents in one step.
func domainBundle(t testing.TB, contents string) []byte {
	return oneRevision(t, `{"kind":"add_domain","name":"app","contents":`+contents+`}`,
		`{"kind":"remove_domain","name":"app","contents":`+contents+`}`, `{"app":`+contents+`}`)
}

func checkBundle(raw []byte) error {
	_, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.Check, Bundle: raw}, nil)
	return err
}

// within fails when Check of raw takes longer than limit. The check cannot be
// cancelled (that is part of the issue), so its goroutine is left behind.
func within(t *testing.T, raw []byte, limit time.Duration) {
	t.Helper()
	done := make(chan error, 1)
	t0 := time.Now()
	go func() { done <- checkBundle(raw) }()
	select {
	case <-done:
		t.Logf("%d bytes checked in %s", len(raw), time.Since(t0))
	case <-time.After(limit):
		t.Errorf("checking a %d byte bundle took more than %s", len(raw), limit)
	}
}

// SDB-R01: every integer in a bundle goes through big.Rat, where 9 bytes
// ("1e1000000") cost about 25 ms.
func TestStressHugeExponents(t *testing.T) {
	zero := strings.Repeat("0", 64)
	path := strings.TrimSuffix(strings.Repeat("1e1000000,", 200), ",")
	step := `{"kind":"rename_domain","from":"a","to":"b","rewrites":[{"at":{"domain":"a","model":"m","field":"f","path":[` + path + `]},"from":"x","to":"y"}]}`
	raw := fmt.Sprintf(`{"format":"scalars-migrations/1","project":{"id":"p","name":"P"},"from":null,"to":{"version":1,"checksum":"%[1]s"},
		"base":{},"revisions":[{"revision":"001","version":1,"name":"a","message":"a","createdAt":"2026-01-01T00:00:00.000Z",
		"scalarsVersion":"0.10.0","hasProblems":false,"up":[%[2]s],"down":[],"risk":{"up":[[]],"down":[]},"snapshot":{},"checksum":"%[1]s"}]}`, zero, step)
	within(t, []byte(raw), time.Second)
}

// SDB-R02: value models stored as columns multiply: 18 levels of two fields
// each are 262144 columns from a 7 kB bundle.
func TestStressValueModelExpansion(t *testing.T) {
	within(t, domainBundle(t, nestedValues(18)), time.Second)
}

// nestedValues is entity e holding value model m0, whose two fields hold m1,
// and so on for depth levels, all stored as columns.
func nestedValues(depth int) string {
	col := func(i int) string { return fmt.Sprintf(`{"type":"m%d","$db":{"store":"columns"}}`, i) }
	var b strings.Builder
	b.WriteString("{")
	for i := 0; i < depth; i++ {
		fmt.Fprintf(&b, `"m%d":{"$value":true,"a":%s,"b":%s},`, i, col(i+1), col(i+1))
	}
	fmt.Fprintf(&b, `"m%d":{"$value":true,"x":"string"},"e":{"v":%s}}`, depth, col(0))
	return b.String()
}

// SDB-R03: a chain of n fields that each copy the next costs n^3.
func TestStressCopyChain(t *testing.T) {
	var f []string
	for i := 0; i < 400; i++ {
		f = append(f, fmt.Sprintf(`"f%d":"e.f%d"`, i, i+1))
	}
	within(t, domainBundle(t, `{"e":{`+strings.Join(f, ",")+`,"f400":"string"}}`), time.Second)
}

// SDB-R11: every step of a plan clones and rebuilds the whole models file, so
// a revision that adds n models costs between n^2 and n^3, and nothing
// checks the context meanwhile.
func TestStressPlanManySteps(t *testing.T) {
	chaos.Known(t, "SDB-R11")
	const n = 800
	up := []string{`{"kind":"add_domain","name":"app","contents":{}}`}
	var down, snap []string
	for i := 0; i < n; i++ {
		def := fmt.Sprintf(`"domain":"app","name":"m%d","definition":{"x":"string"},"index":%d}`, i, i)
		up = append(up, `{"kind":"add_model",`+def)
		down = append(down, `{"kind":"remove_model",`+def)
		snap = append(snap, fmt.Sprintf(`"m%d":{"x":"string"}`, i))
	}
	slices.Reverse(down)
	down = append(down, `{"kind":"remove_domain","name":"app","contents":{}}`)
	raw := oneRevision(t, strings.Join(up, ","), strings.Join(down, ","), `{"app":{`+strings.Join(snap, ",")+`}}`)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	t0 := time.Now()
	_, err := scalarsdb.Run(ctx, scalarsdb.Job{Action: scalarsdb.Plan, Bundle: raw}, nil)
	if d := time.Since(t0); d > 2500*time.Millisecond {
		t.Errorf("planning %d models took %s under a 2 s context (err %v)", n, d, err)
	}
}

// SDB-R04: JCS rounds numbers to doubles, but the SQL uses the digits as
// written, so two bundles with one checksum can write different values.
func TestStressChecksumCoversNumbers(t *testing.T) {
	chaos.Known(t, "SDB-R04")
	contents := `{"e":{"n":"int"}}`
	with := func(v string) []byte {
		return oneRevision(t,
			`{"kind":"add_domain","name":"app","contents":{"e":{}}},{"kind":"add_field","domain":"app","model":"e","name":"n","definition":"int","index":0,"backfill":`+v+`}`,
			`{"kind":"remove_field","domain":"app","model":"e","name":"n","definition":"int","index":0},{"kind":"remove_domain","name":"app","contents":{"e":{}}}`,
			`{"app":`+contents+`}`)
	}
	a, b := with("9007199254740992"), with("9007199254740993")
	sum := func(raw []byte) string {
		var v struct{ To struct{ Checksum string } }
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		return v.To.Checksum
	}
	plan := func(raw []byte) string {
		res, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.Plan, Bundle: raw}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return res.Revisions[0].SQL
	}
	if sum(a) == sum(b) && plan(a) != plan(b) {
		t.Errorf("same checksum %s, different SQL:\n%s\n---\n%s", sum(a), plan(a), plan(b))
	}
}

// Duplicate keys, trailing data, deep nesting, truncation and wrong encodings
// are refused with invalid_bundle, never a panic.
func TestStressMalformedInput(t *testing.T) {
	good := sample(t, "shop-v0-v4")
	cases := map[string][]byte{
		"empty":          nil,
		"null":           []byte("null"),
		"truncated":      good[:len(good)/2],
		"trailing":       append(append([]byte{}, good...), []byte(`{}`)...),
		"duplicate key":  []byte(strings.Replace(string(good), `"base":`, `"base":{},"base":`, 1)),
		"deep array":     []byte(strings.Repeat("[", 1_000_000)),
		"deep object":    []byte(strings.Repeat(`{"a":`, 1_000_000)),
		"utf-16":         {0xff, 0xfe, '{', 0, '}', 0},
		"byte order":     append([]byte("\xef\xbb\xbf"), good...),
		"NaN":            []byte(`{"format":NaN}`),
		"huge exponent":  []byte(`{"format":1e999999999999}`),
		"nul in the top": []byte("\x00{}"),
	}
	for name, raw := range cases {
		if err := checkBundle(raw); codeOf(err) != scalarsdb.InvalidBundle {
			t.Errorf("%s: want invalid_bundle, got %.200v", name, err)
		}
	}
}

// mutate changes one random place of a decoded bundle's revisions or base.
func mutate(r *rand.Rand, v any) any {
	pool := []any{nil, true, json.Number("0"), json.Number("-1"), json.Number("1e3"), json.Number("2147483648"), "", "x", "$db", "$value",
		"id", "link", "enum", "shop:order", "a.b", "'; drop", "\x00", "é漢", []any{}, jsonx.NewObject(), strings.Repeat("n", 70)}
	switch x := v.(type) {
	case *jsonx.Object:
		keys := x.Keys()
		if len(keys) == 0 || r.Intn(12) == 0 {
			x.Set([]string{"type", "to", "many", "nullable", "$db", "items", "values", "backfill", "extra"}[r.Intn(9)], pool[r.Intn(len(pool))])
			return x
		}
		k := keys[r.Intn(len(keys))]
		switch r.Intn(14) {
		case 0:
			x.Delete(k)
		case 1:
			x.Rename(k, []string{"id", "type", "Ünï", "select", k + "x"}[r.Intn(5)])
		default:
			c, _ := x.Get(k)
			x.Set(k, mutate(r, c))
		}
		return x
	case []any:
		if len(x) == 0 {
			return []any{pool[r.Intn(len(pool))]}
		}
		i := r.Intn(len(x))
		switch r.Intn(14) {
		case 0:
			return append(x[:i:i], x[i+1:]...)
		case 1:
			return append(x, x[i])
		}
		x[i] = mutate(r, x[i])
		return x
	}
	return pool[r.Intn(len(pool))]
}

// mutant is a rechained mutation of a sample, or nil when it has no shape.
func mutant(t testing.TB, r *rand.Rand, raw []byte) []byte {
	v, err := jsonx.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	top := v.(*jsonx.Object)
	for n := 1 + r.Intn(3); n > 0; n-- {
		k := []string{"revisions", "revisions", "revisions", "base", "project"}[r.Intn(5)]
		c, _ := top.Get(k)
		top.Set(k, mutate(r, c))
	}
	out, err := jsonx.Marshal(top)
	if err != nil {
		return nil
	}
	if re, err := bundletest.Rechain(out); err == nil {
		return re
	}
	return out
}

func seed(t testing.TB) int64 {
	s := time.Now().UnixNano()
	if v := os.Getenv("STRESS_SEED"); v != "" {
		s, _ = strconv.ParseInt(v, 10, 64)
	}
	t.Logf("STRESS_SEED=%d", s)
	return s
}

// Random structural damage, with the checksums recomputed so it gets past
// them, must give an error or a plan: never a panic, never an uncoded error.
func TestStressMutatedBundles(t *testing.T) {
	n := 12000
	if chaos.Soak() {
		n = 400000
	}
	samples := [][]byte{sample(t, "shop-v0-v4"), sample(t, "shop-v2-v4"), sample(t, "shop-checkpoint-v2-v4")}
	base := seed(t)
	const parts = 8
	for p := range parts {
		t.Run(fmt.Sprint(p), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewSource(base + int64(p)))
			passed := 0
			for i := 0; i < n/parts; i++ {
				raw := mutant(t, r, samples[r.Intn(len(samples))])
				func() {
					defer func() {
						if e := recover(); e != nil {
							t.Errorf("panic %v on bundle:\n%s", e, raw)
						}
					}()
					_, err := scalarsdb.Run(context.Background(), scalarsdb.Job{Action: scalarsdb.Plan, Bundle: raw}, nil)
					if err == nil {
						passed++
					} else if codeOf(err) == "" {
						t.Errorf("uncoded error %v on bundle:\n%s", err, raw)
					}
				}()
				if t.Failed() {
					return
				}
			}
			t.Logf("%d of %d mutants still plan", passed, n/parts)
		})
	}
}

// FuzzCheck is for go test -fuzz: raw bytes, no rechaining.
func FuzzCheck(f *testing.F) {
	for _, n := range []string{"shop-v0-v4", "shop-v2-v4", "shop-checkpoint-v2-v4"} {
		f.Add(sample(f, n))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		if err := checkBundle(raw); err != nil && codeOf(err) == "" {
			t.Fatalf("uncoded error: %v", err)
		}
	})
}

// SDB-R10: Postgres cannot store a NUL, so Check must refuse it.
func TestStressNulPassesCheck(t *testing.T) {
	raw := domainBundle(t, `{"e":{"k":{"type":"enum","values":["ok","ab"]}}}`)
	raw = []byte(strings.ReplaceAll(string(raw), `"ab"`, `"a\u0000b"`))
	if err := checkBundle(raw); codeOf(err) != scalarsdb.InvalidBundle || !strings.Contains(err.Error(), "NUL") {
		t.Errorf("want invalid_bundle naming the NUL, got %v", err)
	}
}

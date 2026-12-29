#!/usr/bin/env bash
# Reruns every resilience test: this repo, scalars-backend beside it, and
# Studio's bundle export. See docs/resilience/README.md.
#
#   scripts/stress.sh            about a quarter of an hour; known issues are skipped
#   scripts/stress.sh --known    runs only the known issues and says which are fixed
#   scripts/stress.sh --soak     long versions of the random tests
#   scripts/stress.sh --race     everything under the race detector, in a Linux container
#   scripts/stress.sh --down     removes the servers it started
#
# KEEP=1 leaves the servers up afterwards. BACKEND_DIR and STUDIO_DIR name the
# other checkouts (default: siblings of this one); a missing one is skipped.
# ESBUILD_DIR is a node_modules that has esbuild, for the Studio part.
set -uo pipefail
cd "$(dirname "$0")/.."
here=$PWD
mode=${1:-}
backend=${BACKEND_DIR:-$here/../scalars-backend}
studio=${STUDIO_DIR:-$here/../scalars-gui}
compose() { docker compose -p scalars-stress -f "$here/docker-compose.stress.yml" "$@"; }
down() { compose down -v --remove-orphans >/dev/null 2>&1; }

case $mode in
"" | --known | --soak | --race) ;;
--down) down; docker volume rm scalars-stress-gomod scalars-stress-gocache >/dev/null 2>&1; exit 0 ;;
*) sed -n '2,15p' "$0"; exit 2 ;;
esac

out=$(mktemp -d)
trap '[ -n "${KEEP:-}" ] || down; rm -rf "$out"' EXIT
compose up -d --wait --quiet-pull >/dev/null 2>&1 || { echo "cannot start the servers"; exit 1; }
for _ in $(seq 60); do
  docker exec scalars-stress-pg16-1 psql -h localhost -qU postgres -c 'select 1' >/dev/null 2>&1 &&
    docker exec scalars-stress-pg18-1 psql -h localhost -qU postgres -c 'select 1' >/dev/null 2>&1 && break
  sleep 0.5
done
# A 48 MB tablespace, for the disk-full test.
docker exec scalars-stress-pg16-1 psql -h localhost -qU postgres -c "create tablespace small location '/small'" >/dev/null 2>&1

pg16=postgres://postgres:postgres@localhost:55316/postgres
pg18=postgres://postgres:postgres@localhost:55318/postgres
export SCALARS_DB_TEST_URL=$pg16 SCALARS_DB_TEST_URL_18=$pg18
export SCALARS_BACKEND_TEST_URL=$pg16 SCALARS_BACKEND_TEST_URL_18=$pg18
export STRESS_MODFILE=go.stress.mod
tags=integration,stress limit=1800s
[ "$mode" = --soak ] && export STRESS_SOAK=1 limit=3600s
have_backend=; [ -f "$backend/go.stress.mod" ] && have_backend=1

if [ "$mode" = --race ]; then
  root=$(cd "$here/.." && (pwd -W 2>/dev/null || pwd))
  MSYS_NO_PATHCONV=1 docker run --rm --name scalars-stress-race --network scalars-stress_default -m 6g --cpus 8 \
    -v "$root:/w" -v scalars-stress-gomod:/go/pkg/mod -v scalars-stress-gocache:/root/.cache/go-build \
    -e SCALARS_DB_TEST_URL=postgres://postgres:postgres@pg16:5432/postgres -e SCALARS_DB_TEST_URL_18=postgres://postgres:postgres@pg18:5432/postgres \
    -e SCALARS_BACKEND_TEST_URL=postgres://postgres:postgres@pg16:5432/postgres -e SCALARS_BACKEND_TEST_URL_18=postgres://postgres:postgres@pg18:5432/postgres \
    golang:1.26 sh -c "cd /w/$(basename "$here") && go test -race -tags $tags -count=1 -timeout 3600s ./... && { [ -z '$have_backend' ] || { cd /w/$(basename "$backend") && go test -race -modfile=go.stress.mod -tags $tags -count=1 -timeout 3600s ./...; }; }"
  exit
fi

if [ "$mode" = --known ]; then
  export STRESS_KNOWN=1
  pick=$(grep -h -B1 'chaos.Known(t, "' ./*_test.go "$backend"/internal/*/stress*_test.go "$backend"/cmd/*/stress*_test.go 2>/dev/null |
    sed -n 's/^func \(Test[A-Za-z0-9]*\).*/\1/p' | paste -sd'|' -)
  run="^($pick|TestStressRoleSettings|TestStressPanicStopsService)\$"
else
  run=.
fi

# job <name> <dir> <command...>: runs in the background, output to a file.
names=() pids=()
job() {
  local name=$1 dir=$2; shift 2
  (cd "$dir" && t=$SECONDS && "$@" >"$out/$name" 2>&1; code=$?; echo $((SECONDS - t)) >"$out/$name.s"; exit $code) &
  names+=("$name") pids+=($!)
}
start=$SECONDS
job core "$here" go test -tags $tags -run "$run" -v -count=1 -timeout $limit . ./cmd/...
[ "$mode" = --known ] || job core-units "$here" go test -tags $tags -count=1 -timeout $limit ./internal/... ./contract
if [ -n "$have_backend" ]; then
  job backend "$backend" go test -modfile=go.stress.mod -tags $tags -run "$run" -v -count=1 -timeout $limit ./...
fi
esbuild=${ESBUILD_DIR:-$studio/node_modules}
if [ -d "$studio/packages/schema-studio" ] && [ -d "$esbuild/esbuild" ]; then
  job studio "$here" sh -c 'go build -o "$1/sdb.exe" ./cmd/scalars-db && node scripts/studio-contract.mjs "$2" "$3" "$1/sdb.exe"' _ \
    "$(cygpath -m "$out" 2>/dev/null || echo "$out")" "$studio/packages/schema-studio" "$esbuild"
else
  echo "skipped: studio contract (no $studio, or no esbuild in $esbuild)"
fi
bad=0
for i in "${!pids[@]}"; do
  wait "${pids[$i]}" && r=ok || { r=FAILED; bad=1; }
  printf '%-11s %s in %ss\n' "${names[$i]}" "$r" "$(cat "$out/${names[$i]}.s")"
done

if [ "$mode" = --known ]; then
  echo; echo "Known issues (FAIL: still there, PASS: fixed, delete its chaos.Known):"
  grep -ahE '^( {4})?--- (PASS|FAIL): ' "$out"/core "$out"/backend 2>/dev/null | grep -vE '/pg1[68] |RoleSettings \(|RoleSettings/.*PASS' | sed 's/^ *//' | grep -v -- '--- PASS: TestStressRoleSettings' | sort
  grep -ah 'GUI-R\|lone surrogate\|NUL' "$out/studio" 2>/dev/null
  exit 0
fi

# This one crashes the server under every session, so it runs alone.
STRESS_CRASH_CONTAINER=scalars-stress-pg18-1 go test -tags $tags -run TestStressServerCrash -count=1 . >"$out/crash" 2>&1 && r=ok || { r=FAILED; bad=1; }
echo "crash       $r"
if [ $bad != 0 ]; then
  for f in "$out"/*; do
    grep -aqE -- '--- FAIL|^FAIL|panic:' "$f" || continue
    echo "== ${f##*/}"
    grep -aE -B8 -A8 -- '--- FAIL|panic:' "$f" | grep -avE '=== (RUN|PAUSE|CONT)|--- (PASS|SKIP)' | cut -c1-400 | head -80
  done
fi
grep -ahoE 'known issue [A-Z]+-[A-Z0-9]+' "$out"/* | sort -u | sed 's/^/skipped: /'
echo "$([ $bad = 0 ] && echo PASS || echo FAIL) in $((SECONDS - start))s"
exit $bad

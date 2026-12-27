#!/usr/bin/env bash
# Prints the CHANGELOG section of a version: scripts/release-notes.sh v0.2.0
# Fails when there is none, so a release cannot go out without its notes.
set -euo pipefail
cd "$(dirname "$0")/.."
notes=$(awk -v v="## ${1#v}" '/^## /{on = ($0 == v || index($0, v " ") == 1); next} on' CHANGELOG.md)
if [ -z "${notes//[[:space:]]/}" ]; then
  echo "CHANGELOG.md has no section \"## ${1#v}\"" >&2
  exit 1
fi
printf '%s\n' "$notes"

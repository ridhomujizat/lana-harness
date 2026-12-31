#!/usr/bin/env bash
# Run the tests of one package in several processes at the same time.
# Usage: .github/test-shards.sh <package directory> <shards>
# internal/orchestration needs this: in one process it takes longer than the
# 10 minutes that go test allows on the macOS runner.
# The race detector is on. Set RACE to an empty value to turn it off.
set -euo pipefail

pkg="$1"
shards="$2"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# shellcheck disable=SC2086 # an empty RACE must add no argument
CGO_ENABLED=1 go test ${RACE--race} -c -o "$tmp/tests" "./$pkg"
cd "$pkg"
"$tmp/tests" -test.list . >"$tmp/all"
[ -s "$tmp/all" ] || { echo "no tests in $pkg" >&2; exit 1; }

# Every test goes to exactly one shard.
awk -v n="$shards" -v dir="$tmp" '{ print > (dir "/shard" (NR % n)) }' "$tmp/all"

pids=()
for list in "$tmp"/shard*; do
  "$tmp/tests" -test.timeout 20m -test.run "^($(paste -sd '|' "$list"))\$" >"$list.log" 2>&1 &
  pids+=("$!")
done

failed=0
for pid in "${pids[@]}"; do
  wait "$pid" || failed=1
done
for log in "$tmp"/shard*.log; do
  if [ "$(tail -n 1 "$log")" = PASS ]; then
    echo "ok $pkg $(basename "$log" .log): $(wc -l <"${log%.log}" | tr -d ' ') tests"
  else
    failed=1
    echo "FAIL $pkg $(basename "$log" .log)"
    cat "$log"
  fi
done
exit "$failed"

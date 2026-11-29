#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# Copyright The Muster Authors

# Prints the `go test -run` pattern of shard i of n of the tests in the packages that `go list` names with the
# remaining arguments: `test-shard.sh 2/3 -tags integration ./...`. It reads the names of the top-level Test, Example
# and Fuzz functions in the *_test.go files of each package directory (TestMain excepted) and keeps those whose name
# hashes to i-1 modulo n. A name declared in several packages lands in the same shard in each, so the n shards together
# run every test exactly once; a shard without a test gets ^$. A third of the repository's ~3200 test names makes a
# pattern of about 25 KB, and Linux caps one argument at 128 KB. Nothing is printed when go list fails, so a caller
# never runs a partial shard.

set -euo pipefail

usage() {
  echo "usage: $0 <i>/<n> <go list arguments...>, with integers 1 <= i <= n" >&2
  exit 2
}

[ $# -ge 1 ] || usage
[[ $1 =~ ^([0-9]+)/([0-9]+)$ ]] || usage
i=$((10#${BASH_REMATCH[1]}))
n=$((10#${BASH_REMATCH[2]}))
if [ "$i" -lt 1 ] || [ "$i" -gt "$n" ]; then
  usage
fi
shift

dirs=$("${GO:-go}" list -f '{{.Dir}}' "$@")

pattern=$(
  while IFS= read -r dir; do
    [ -n "$dir" ] || continue
    find "$dir" -maxdepth 1 -name '*_test.go' -exec awk '
      /^func (Test|Example|Fuzz)[A-Za-z0-9_]*\(/ {
        sub(/^func /, ""); sub(/\(.*/, "")
        if ($0 != "TestMain") print
      }' {} +
  done <<<"$dirs" |
    LC_ALL=C sort -u |
    awk -v i="$i" -v n="$n" '
      BEGIN { chars = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ_abcdefghijklmnopqrstuvwxyz" }
      {
        h = 0
        for (k = 1; k <= length($0); k++) h = (h * 31 + index(chars, substr($0, k, 1))) % 1000003
        if (h % n == i - 1) names = names (names == "" ? "" : "|") $0
      }
      END { print (names == "" ? "^$" : "^(" names ")$") }'
)
echo "$pattern"

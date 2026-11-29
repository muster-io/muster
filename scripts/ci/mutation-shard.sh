#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# Copyright The Muster Authors

# Prints the gremlins --exclude-files pattern that leaves shard i of n of a package's own Go files to mutate:
# `mutation-shard.sh 1/2 internal/groups`. The files are the *.go of the directory itself, without *_test.go and
# *.gen.go, in byte order; a file that starts at line s of their T lines (wc -l) belongs to shard floor(s*n/T)+1, so
# each shard is a run of whole files of about T/n lines. The pattern matches the files of the other shards, or nothing
# (^$) when there are none.

set -euo pipefail

usage() {
  echo "usage: $0 <i>/<n> <package directory>, with integers 1 <= i <= n" >&2
  exit 2
}

[ $# -eq 2 ] || usage
[[ $1 =~ ^([0-9]+)/([0-9]+)$ ]] || usage
i=$((10#${BASH_REMATCH[1]}))
n=$((10#${BASH_REMATCH[2]}))
if [ "$i" -lt 1 ] || [ "$i" -gt "$n" ]; then
  usage
fi
dir=$2

files=()
for path in "$dir"/*.go; do
  name=${path##*/}
  case $name in
    *_test.go | *.gen.go) continue ;;
  esac
  if [ -f "$path" ]; then files+=("$name"); fi
done
if [ ${#files[@]} -eq 0 ]; then
  echo "$0: $dir has no Go files to mutate" >&2
  exit 1
fi

printf '%s\n' "${files[@]}" |
  LC_ALL=C sort |
  while IFS= read -r name; do
    printf '%d\t%s\n' "$(wc -l <"$dir/$name")" "$name"
  done |
  awk -F '\t' -v i="$i" -v n="$n" '
    function quote(s,   out, c, k) {
      out = ""
      for (k = 1; k <= length(s); k++) {
        c = substr(s, k, 1)
        out = out (index(".+*?()[]{}^$|\\", c) ? "\\" c : c)
      }
      return out
    }
    { lines[NR] = $1; names[NR] = $2; total += $1 }
    END {
      if (total == 0) total = 1
      s = 0
      for (k = 1; k <= NR; k++) {
        if (int(s * n / total) + 1 != i) excluded = excluded (excluded == "" ? "" : "|") quote(names[k])
        s += lines[k]
      }
      print (excluded == "" ? "^$" : "^(" excluded ")$")
    }'

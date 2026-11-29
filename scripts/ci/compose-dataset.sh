#!/bin/bash
# SPDX-License-Identifier: AGPL-3.0-only
# Copyright The Muster Authors

# Checks the compose example's PostgreSQL limits with a dataset of Alert Groups through an upgrade, as the weekly
# workflow compose-dataset runs it; it runs the same way on any Linux host with Docker, Go, curl, jq and openssl:
#
#   scripts/ci/compose-dataset.sh <image under test>
#
# 1. The previous release is the newest release tag vX.Y.Z of the repository whose newest migration is older than this
#    checkout's and whose image is published, so that the upgrade migrates; COMPOSE_DATASET_PREVIOUS names one instead.
#    Only when no release qualifies does it take the version release-please last released, and the upgrade runs no
#    migration, which the summary says.
# 2. The compose example, deploy/compose/docker-compose.yml with an override that only publishes its app and internal
#    listeners on loopback, starts on a fresh volume with the previous release.
# 3. A sampler reads the memory cgroup of the PostgreSQL container every second: memory.current, anon, shmem, file and
#    kernel of memory.stat, and oom_kill of memory.events.
# 4. The load test's dataset scenario builds the Alert Groups (50,000 by default) and acknowledges 40 % and resolves
#    30 % of them through the public API.
# 5. Its light scenario then runs (30 minutes by default). After 3 minutes the muster service is upgraded as compose
#    upgrades it: its container is recreated with the image under test, which migrates on start. The restart window
#    runs from just before the upgrade until 15 s after /health/ready answers again. The light load's requests go one
#    after another, each with a timeout of 15 s, so an outage shows as a few failed requests, not as one per second.
# 6. It fails when the dataset scenario failed, when a request of the light load failed outside the restart window,
#    when the schema is not the previous release's before the upgrade or not at the newest migration of this checkout
#    after it, or dirty, when the image under test did not log the migrations from the one to the other, when the muster
#    container does not run the image under test, when PostgreSQL lost a process to the OOM killer
#    (scripts/ci/compose-oom-check.sh), or when no memory sample was taken.
#
# It writes the summary (summary.md, Markdown) and the logs to report/ under COMPOSE_DATASET_DIR, by default
# compose-dataset under $RUNNER_TEMP or bin/, and stops the example and removes its volume at the end. Settings:
# COMPOSE_DATASET_PREVIOUS (a release tag vX.Y.Z), COMPOSE_DATASET_PROJECT (the compose project, muster-dataset),
# COMPOSE_DATASET_APP_PORT (8080), COMPOSE_DATASET_INTERNAL_PORT (8082), COMPOSE_DATASET_GROUPS (50000),
# COMPOSE_DATASET_SETTLE (how long the dataset scenario waits for processing after its last webhook, 45m),
# COMPOSE_DATASET_FLAGS (more flags of the dataset scenario), COMPOSE_DATASET_LIGHT (30m), COMPOSE_DATASET_UPGRADE_AFTER
# (180 seconds) and COMPOSE_DATASET_KEEP=1, which leaves the example running.

set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
repository=ghcr.io/muster-io/muster
project=${COMPOSE_DATASET_PROJECT:-muster-dataset}
app_port=${COMPOSE_DATASET_APP_PORT:-8080}
internal_port=${COMPOSE_DATASET_INTERNAL_PORT:-8082}
groups=${COMPOSE_DATASET_GROUPS:-50000}
settle=${COMPOSE_DATASET_SETTLE:-45m}
light=${COMPOSE_DATASET_LIGHT:-30m}
upgrade_after=${COMPOSE_DATASET_UPGRADE_AFTER:-180}
# grace is how long after /health/ready answers again the restart window still runs, in seconds.
grace=15

# now is the time in the format of the light load's failures: RFC 3339 in UTC with milliseconds, of a fixed width, so
# that times compare as strings.
now() { date -u +%Y-%m-%dT%H:%M:%S.%3NZ; }

# newest_migration prints the number of the newest migration in the commit or tag $2 of the Git repository $1, or of
# its working tree without $2.
newest_migration() {
  if [ -n "${2:-}" ]; then
    git -C "$1" ls-tree --name-only "$2" internal/db/migrations/ 2>/dev/null
  else
    (cd "$1" && printf '%s\n' internal/db/migrations/*.up.sql)
  fi | sed -n 's|^internal/db/migrations/0*\([0-9][0-9]*\)_.*\.up\.sql$|\1|p' | sort -n | tail -n 1
}

published() { docker manifest inspect "$repository:$1" >/dev/null 2>&1; }

# resolve_previous chooses the previous release for the repository $1, whose working tree has the newest migration
# $2, and prints its tag, its newest migration and how it was chosen. $3 names a release instead; else it is the newest
# published release tag whose newest migration is older than $2, or, when there is none, the version of
# .release-please-manifest.json. It fails on a release that is not a tag vX.Y.Z of the repository or not published.
resolve_previous() {
  local repo=$1 newest=$2 tag=${3:-} n
  if [ -n "$tag" ]; then
    if ! [[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || ! n=$(newest_migration "$repo" "$tag") || [ -z "$n" ]; then
      printf 'the previous release %q is not a release tag vX.Y.Z of the repository\n' "$tag" >&2
      return 1
    fi
    if ! published "$tag"; then
      echo "$repository:$tag is not found or unreachable" >&2
      return 1
    fi
    echo "$tag $n named by COMPOSE_DATASET_PREVIOUS"
    return 0
  fi
  while read -r tag; do
    if ! [[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then continue; fi
    n=$(newest_migration "$repo" "$tag")
    if [ -z "$n" ] || [ "$n" -ge "$newest" ]; then continue; fi
    if published "$tag"; then
      echo "$tag $n the newest published release with an older schema"
      return 0
    fi
    echo "skipping $tag: $repository:$tag is not found or unreachable" >&2
  done < <(git -C "$repo" tag -l 'v*' --sort=-v:refname)
  tag=v$(jq -r '."."' "$repo/.release-please-manifest.json")
  n=$(newest_migration "$repo" "$tag" || true)
  if [ -z "$n" ] || ! published "$tag"; then
    echo "no release has an older schema, and the last release $tag has no tag or no published image" >&2
    return 1
  fi
  echo "$tag $n the last release, as no release has an older schema: no migration runs"
}

# failures_outside prints the failures of the light load's JSON-lines file $1 that ended before $2 or after $3.
failures_outside() {
  jq -c --arg from "$2" --arg to "$3" 'select(.time < $from or .time > $to)' "$1"
}

compose() {
  docker compose -p "$project" --env-file "$work/env" -f "$root/deploy/compose/docker-compose.yml" \
    -f "$work/ports.yml" "$@"
}

sql() { compose exec -T postgres psql -U muster -d muster -Atc "$1"; }

# facts prints the dataset as the database holds it, one Markdown table cell each: the Alert Groups by status, the
# Timeline entries, the database's size and the schema.
facts() {
  printf '%s | %s | %s | %s\n' \
    "$(sql "SELECT coalesce(string_agg(status || ' ' || n, ', ' ORDER BY status), 'none') || ' (' ||
      coalesce(sum(n), 0) || ')' FROM (SELECT status, count(*) AS n FROM alert_groups GROUP BY 1) s" || echo n/a)" \
    "$(sql 'SELECT count(*) FROM timeline_entries' || echo n/a)" \
    "$(sql "SELECT pg_size_pretty(pg_database_size('muster'))" || echo n/a)" \
    "$(schema || echo n/a)"
}

schema() { sql "SELECT version || CASE WHEN dirty THEN ' dirty' ELSE ' clean' END FROM schema_migrations"; }

ready() {
  local deadline=$((SECONDS + $1))
  until curl -fs -o /dev/null "http://127.0.0.1:$internal_port/health/ready"; do
    if [ "$SECONDS" -ge "$deadline" ]; then return 1; fi
    sleep 1
  done
}

# load runs the load test. It replaces the shell it runs in, so it runs only in a subshell, such as a pipeline or a
# background job, whose process is then the load test's.
load() {
  export MUSTER_PUBLIC_URL="http://localhost:$app_port" MUSTER_INGEST_URL="http://localhost:$app_port"
  export MUSTER_LOAD_ADMIN_EMAIL=admin@example.org MUSTER_LOAD_ADMIN_PASSWORD="$admin_password"
  exec "$work/load" "$@"
}

# sample appends a line every second until $work/sampler.stop exists: the time and, in bytes, memory.current, then
# anon, shmem, file and kernel of memory.stat, then oom_kill of memory.events of the PostgreSQL container's cgroup,
# read from the host.
sample() {
  trap - EXIT
  set +e
  local cg="" id pid path line
  while [ ! -e "$work/sampler.stop" ]; do
    if [ -z "$cg" ]; then
      id=$(compose ps -q postgres 2>/dev/null | head -n 1)
      pid=$(docker inspect -f '{{.State.Pid}}' "$id" 2>/dev/null)
      path=""
      if [ -n "$pid" ] && [ "$pid" != 0 ]; then
        path=$(cut -d: -f3 "/proc/$pid/cgroup" 2>/dev/null)
      fi
      if [ -n "$path" ] && [ "$path" != / ] && [ -r "/sys/fs/cgroup$path/memory.stat" ]; then
        cg=/sys/fs/cgroup$path
      fi
    fi
    if [ -n "$cg" ] && line=$(awk -v t="$(date +%s)" '
      FILENAME ~ /memory\.current$/ { current = $1 }
      FILENAME ~ /memory\.stat$/ && ($1 == "anon" || $1 == "shmem" || $1 == "file" || $1 == "kernel") { v[$1] = $2 }
      FILENAME ~ /memory\.events$/ && $1 == "oom_kill" { oom = $2 }
      END { print t, current, v["anon"] + 0, v["shmem"] + 0, v["file"] + 0, v["kernel"] + 0, oom + 0 }' \
      "$cg/memory.current" "$cg/memory.stat" "$cg/memory.events" 2>/dev/null); then
      echo "$line" >>"$report/memory.log"
    else
      cg=""
    fi
    sleep 1
  done
}

# peaks prints the peaks in MiB between the times $1 and $2 (seconds) as Markdown table cells: anon, shmem, non-file
# (anon + shmem + kernel), memory.current, then the number of samples.
peaks() {
  awk -v from="$1" -v to="$2" '
    $1 >= from && $1 <= to && NF == 7 {
      n++
      if ($3 > anon) anon = $3
      if ($4 > shmem) shmem = $4
      if ($3 + $4 + $6 > nonfile) nonfile = $3 + $4 + $6
      if ($2 > current) current = $2
    }
    END {
      m = 1048576
      if (n) printf "%.1f | %.1f | %.1f | %.1f | %d", anon / m, shmem / m, nonfile / m, current / m, n
      else printf "n/a | n/a | n/a | n/a | 0"
    }' "$report/memory.log"
}

mark() {
  marks[$1]=$(date +%s)
  echo "== $(now) $1"
}

took() {
  if [ -n "${marks[$1]:-}" ] && [ -n "${marks[$2]:-}" ]; then
    echo "$((marks[$2] - marks[$1])) s"
  else
    echo "did not run"
  fi
}

fail() {
  echo "check failed: $1"
  failures+=("$1")
}

# finish runs on exit: it stops the light load and the sampler, writes the summary of a run that stopped early, keeps
# the containers' logs, and stops the example and removes its volume.
finish() {
  local code=$?
  if [ -n "${light_pid:-}" ]; then kill "$light_pid" 2>/dev/null || true; fi
  touch "$work/sampler.stop"
  if [ -n "${sampler_pid:-}" ]; then wait "$sampler_pid" 2>/dev/null || true; fi
  if [ -z "${summarized:-}" ]; then
    fail "the run stopped early with exit code $code"
    summary || true
  fi
  compose logs --no-color postgres >"$report/postgres.log" 2>&1 || true
  compose logs --no-color muster >"$report/muster.log" 2>&1 || true
  if [ "${COMPOSE_DATASET_KEEP:-}" != 1 ]; then compose down -v >/dev/null 2>&1 || true; fi
}

summary() {
  local dataset_window light_window ok end
  summarized=1
  end=${marks[checks]:-$(date +%s)}
  dataset_window=$(peaks "${marks[dataset]:-0}" "${marks[light]:-$end}")
  light_window=$(peaks "${marks[light]:-9999999999}" "$end")
  ok="**passed**"
  if [ "${#failures[@]}" -gt 0 ]; then ok="**failed**"; fi
  # shellcheck disable=SC2016 # the backticks are Markdown
  {
    printf '## Compose example with a dataset through an upgrade: %s\n\n' "$ok"
    printf '`%s` with %s Alert Groups, then %s of light load with the upgrade to `%s` after %s s.\n\n' \
      "$previous" "$groups" "$light" "$under_test" "$upgrade_after"
    if [ "$previous_schema" = "$expected" ]; then
      printf '**No migration ran**: no published release has an older schema than this checkout (%s).\n\n' "$expected"
    fi
    if [ "${#failures[@]}" -gt 0 ]; then
      printf 'Failed checks:\n\n'
      printf -- '- %s\n' "${failures[@]}"
      printf '\n'
    fi
    printf '| Checked | Result |\n|---|---|\n'
    printf '| Previous release | `%s`, schema %s: %s |\n' "$previous_tag" "$previous_schema" "$chosen_why"
    if [ "$previous_schema" = "$expected" ]; then
      printf '| Migrations of the upgrade | none |\n'
    else
      printf '| Migrations of the upgrade | %s → %s |\n' "$previous_schema" "$expected"
    fi
    printf '| Failed requests of the light load outside the restart window (%s to %s) | %s, %s inside |\n' \
      "${window_start:-n/a}" "${window_end:-n/a}" "${outside:-n/a}" "${inside:-n/a}"
    printf '| Schema before, after the dataset, after the upgrade (expected) | %s, %s, %s (%s) |\n' \
      "${schema_before:-n/a}" "${schema_dataset:-n/a}" "${schema_after:-n/a}" "$expected"
    printf '| Migrations logged by the image under test | %s |\n' "${migrations:-n/a}"
    printf '| Image of the muster container at the end | `%s` |\n' "${image_after:-n/a}"
    printf '| PostgreSQL log lines with terminated by signal 9 | %s |\n\n' "${signal9:-n/a}"
    printf '### Dataset\n\n| | Alert Groups | Timeline entries | Database | Schema |\n|---|---|---|---|---|\n'
    printf '| After the dataset | %s |\n| At the end | %s |\n\n' "${facts_dataset:-n/a | n/a | n/a | n/a}" \
      "${facts_end:-n/a | n/a | n/a | n/a}"
    printf '### Phases\n\n| Phase | Duration |\n|---|---|\n'
    printf '| Start of the previous release | %s |\n| Dataset | %s |\n' "$(took start dataset)" "$(took dataset light)"
    printf '| Light load before the upgrade | %s |\n| Upgrade until /health/ready | %s |\n' \
      "$(took light upgrade)" "$(took upgrade ready)"
    printf '| Light load after the upgrade | %s |\n| Total | %s |\n\n' "$(took ready checks)" "$(took start checks)"
    printf '### PostgreSQL memory\n\nPeaks of the container'\''s memory cgroup in MiB, of a limit of %s MiB.\n\n' \
      "${limit:-n/a}"
    printf '| Phase | anon | shmem | non-file (anon + shmem + kernel) | memory.current | Samples |\n'
    printf '|---|---|---|---|---|---|\n| Dataset | %s |\n| Light load and upgrade | %s |\n| Whole run | %s |\n\n' \
      "$dataset_window" "$light_window" "$(peaks 0 9999999999)"
    printf '### OOM check\n\n```\n%s\n```\n\n' "$(cat "$report/oom-check.txt" 2>/dev/null || echo 'did not run')"
    printf '### Load test\n\n```\n%s\n%s\n```\n' "$(cat "$report/dataset.log" 2>/dev/null || echo 'no dataset')" \
      "$(grep -E '^load test: light: [0-9]+ ticks' "$report/light.log" 2>/dev/null || echo 'no light load')"
    if [ -s "$report/failures.jsonl" ]; then
      printf '\nFailed requests of the light load, the first 20:\n\n```\n%s\n```\n' \
        "$(head -n 20 "$report/failures.jsonl")"
    fi
  } >"$report/summary.md"
}

main() {
  under_test=${1:?usage: compose-dataset.sh <image under test>}
  work=${COMPOSE_DATASET_DIR:-${RUNNER_TEMP:-$root/bin}/compose-dataset}
  report=$work/report
  declare -gA marks=()
  failures=()
  expected=$(newest_migration "$root")
  local chosen
  if ! chosen=$(resolve_previous "$root" "$expected" "${COMPOSE_DATASET_PREVIOUS:-}"); then
    echo "no previous release to upgrade from" >&2
    exit 1
  fi
  read -r previous_tag previous_schema chosen_why <<<"$chosen"
  previous=$repository:$previous_tag
  echo "previous release: $previous, schema $previous_schema, $chosen_why; this checkout's schema: $expected"

  mkdir -p "$work"
  rm -rf "$report" "$work/sampler.stop" "$work/state.json"
  mkdir -p "$report"
  : >"$report/memory.log"
  local key postgres_password
  key=$(openssl rand -base64 32)
  postgres_password=$(openssl rand -hex 16)
  admin_password=$(openssl rand -hex 16)
  if [ -n "${GITHUB_ACTIONS:-}" ]; then
    echo "::add-mask::$key"
    echo "::add-mask::$postgres_password"
    echo "::add-mask::$admin_password"
  fi
  (umask 077 && sed -e "s|^MUSTER_SECRET_KEYS=.*|MUSTER_SECRET_KEYS=$key|" \
    -e "s|^POSTGRES_PASSWORD=.*|POSTGRES_PASSWORD=$postgres_password|" \
    -e "s|^MUSTER_BOOTSTRAP_ADMIN_EMAIL=.*|MUSTER_BOOTSTRAP_ADMIN_EMAIL=admin@example.org|" \
    -e "s|^MUSTER_BOOTSTRAP_ADMIN_PASSWORD=.*|MUSTER_BOOTSTRAP_ADMIN_PASSWORD=$admin_password|" \
    -e "s|^MUSTER_PUBLIC_URL=.*|MUSTER_PUBLIC_URL=http://localhost:$app_port|" \
    "$root/deploy/compose/.env.example" >"$work/env")
  printf 'services:\n  muster:\n    ports: !override\n      - "127.0.0.1:%s:8080"\n      - "127.0.0.1:%s:8082"\n' \
    "$app_port" "$internal_port" >"$work/ports.yml"
  trap finish EXIT
  (cd "$root" && go build -o "$work/load" ./test/load)

  mark start
  export MUSTER_IMAGE=$previous
  if ! compose up -d --wait --wait-timeout 300 || ! ready 180; then
    fail "$previous did not start, or did not answer /health/ready within 180 s"
  fi
  schema_before=$(schema || echo n/a)
  limit=$(compose exec -T postgres cat /sys/fs/cgroup/memory.max | awk '{ printf "%.0f", $1 / 1048576 }' || true)
  sample &
  sampler_pid=$!

  mark dataset
  if [ "${#failures[@]}" -eq 0 ]; then
    # shellcheck disable=SC2086 # COMPOSE_DATASET_FLAGS is a list of flags
    if ! load -scenario dataset -groups "$groups" -settle "$settle" -state "$work/state.json" \
      ${COMPOSE_DATASET_FLAGS:-} 2>&1 | tee "$report/dataset.log"; then
      fail "the dataset scenario failed"
    fi
  fi
  facts_dataset=$(facts)
  schema_dataset=$(schema || echo n/a)
  if [ "$schema_dataset" != "$previous_schema clean" ]; then
    fail "the schema of $previous_tag is $schema_dataset, not $previous_schema clean"
  fi

  if [ "${#failures[@]}" -eq 0 ]; then
    mark light
    load -scenario light -duration "$light" -state "$work/state.json" -failures "$report/failures.jsonl" \
      >"$report/light.log" 2>&1 &
    light_pid=$!
    sleep "$upgrade_after"
    compose logs --no-color muster >"$report/muster-previous.log" 2>&1 || true
    mark upgrade
    window_start=$(now)
    export MUSTER_IMAGE=$under_test
    if compose up -d --wait --wait-timeout 300 muster && ready 300; then
      mark ready
      local ready_ms
      ready_ms=$(date +%s%3N)
      window_end=$(date -u -d "@$((ready_ms / 1000 + grace)).$(printf '%03d' $((ready_ms % 1000)))" \
        +%Y-%m-%dT%H:%M:%S.%3NZ)
      echo "restart window: $window_start to $window_end"
      if ! wait "$light_pid"; then fail "the light scenario could not run"; fi
      light_pid=""
    else
      fail "$under_test did not start, or did not answer /health/ready within 300 s of the upgrade"
      kill "$light_pid" 2>/dev/null || true
      wait "$light_pid" 2>/dev/null || true
      light_pid=""
    fi
  fi
  mark checks
  touch "$work/sampler.stop"
  wait "$sampler_pid" || true
  sampler_pid=""

  if [ -n "${window_end:-}" ] && [ -f "$report/failures.jsonl" ]; then
    grep -E '^load test: light: [0-9]+ ticks' "$report/light.log" || fail "the light scenario printed no summary"
    outside=$(failures_outside "$report/failures.jsonl" "$window_start" "$window_end" | wc -l | tr -d ' ')
    inside=$(($(wc -l <"$report/failures.jsonl") - outside))
    if [ "$outside" != 0 ]; then
      fail "$outside requests of the light load failed outside the restart window"
      failures_outside "$report/failures.jsonl" "$window_start" "$window_end" | head -n 20
    fi
  fi
  schema_after=$(schema || echo n/a)
  if [ "$schema_after" != "$expected clean" ]; then
    fail "the schema is $schema_after, not $expected clean"
  fi
  if [ -n "${marks[ready]:-}" ]; then
    migrations=$(compose logs --no-color --no-log-prefix muster 2>/dev/null |
      jq -R -r 'fromjson? | select(.event == "migrations_applied" or .event == "migrations_current") |
        if .event == "migrations_applied" then "migrations_applied \(.from) to \(.to)"
        else "migrations_current \(.version)" end' | paste -sd ';' - || true)
    want="migrations_applied $previous_schema to $expected"
    if [ "$previous_schema" = "$expected" ]; then want="migrations_current $expected"; fi
    if [ "$migrations" != "$want" ]; then
      fail "the image under test logged ${migrations:-no migration event}, not $want"
    fi
    image_after=$(docker inspect -f '{{.Config.Image}}' "$(compose ps -q muster)" 2>/dev/null || echo n/a)
    if [ "$image_after" != "$under_test" ]; then
      fail "the muster container runs $image_after, not $under_test"
    fi
  fi
  facts_end=$(facts)
  if ! "$root/scripts/ci/compose-oom-check.sh" -p "$project" --env-file "$work/env" \
    -f "$root/deploy/compose/docker-compose.yml" -f "$work/ports.yml" 2>&1 | tee "$report/oom-check.txt"; then
    fail "the OOM check failed: PostgreSQL lost a process to the OOM killer, or its container is missing"
  fi
  signal9=$(compose logs --no-color postgres 2>/dev/null | grep -c -F 'terminated by signal 9' || true)
  if [ ! -s "$report/memory.log" ]; then
    fail "no memory sample of the PostgreSQL container was taken"
  fi

  summary
  cat "$report/summary.md"
  if [ "${#failures[@]}" -gt 0 ]; then
    exit 1
  fi
}

# Sourced, it only defines the functions, such as failures_outside, so that they can be tried on their own.

if [ "${BASH_SOURCE[0]}" = "$0" ]; then
  main "$@"
fi

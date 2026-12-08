#!/bin/bash
# SPDX-License-Identifier: AGPL-3.0-only
# Copyright The Muster Authors

# Fails when the OOM killer ended a process of the compose example's PostgreSQL: a backend, which PostgreSQL logs as
# terminated by signal 9 and the container's memory cgroup counts as oom_kill, or the postmaster, after which Docker
# marks the container OOM-killed and restarts it with a fresh cgroup. A running container whose memory.events cannot
# be read fails it too. The arguments are those of docker compose that name the example, such as
# `-f deploy/compose/docker-compose.yml`, or a project name, an env file and an override as well. The nightly load test
# and scripts/ci/compose-dataset.sh run it.

set -euo pipefail

compose=(docker compose "$@")
id=$("${compose[@]}" ps -aq postgres)
if [ -z "$id" ]; then
  echo "the compose example has no PostgreSQL container"
  exit 1
fi
failed=0
state=$(docker inspect -f '{{.State.Running}} {{.State.OOMKilled}} {{.RestartCount}}' "$id")
echo "PostgreSQL container: running, OOM-killed, restarts: $state"
if [ "${state#* }" != "false 0" ]; then
  echo "the PostgreSQL container was OOM-killed or restarted"
  failed=1
fi
if [ "${state%% *}" = true ]; then
  if oom=$(docker exec "$id" sed -n 's/^oom_kill //p' /sys/fs/cgroup/memory.events) && [ -n "$oom" ]; then
    echo "oom_kill of its memory cgroup: $oom"
    if [ "$oom" != 0 ]; then failed=1; fi
  else
    echo "the memory.events of the running PostgreSQL container cannot be read"
    failed=1
  fi
fi
killed=$("${compose[@]}" logs --no-color postgres | grep -F -A 1 'terminated by signal 9' || true)
if [ -n "$killed" ]; then
  printf 'The OOM killer ended a PostgreSQL process:\n%s\n' "$killed"
  failed=1
fi
exit "$failed"

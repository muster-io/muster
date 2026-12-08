---
id: S-191
title: Which Alert Groups a window keeps back — the rules of the three objects, Urgent, the Internal alerts of an Integration, and maintenance_started and maintenance_ended (BE)
capability: C-34
kind: be
layer: L2
depends_on: [S-190, S-111, S-118, S-121, S-169]
covers: [C-34.FR-6, C-34.FR-7, C-34.FR-8, C-34.FR-9, C-34.FR-10, C-34.FR-13, C-34.FR-21, C-34.FR-22, C-34.AC-3, C-34.AC-7, C-34.AC-8, C-34.AC-11, C-34.AC-12, C-34.AC-15, C-34.AC-17, C-34.AC-18, C-09.FR-1, C-09.FR-22]
files_touched:
  - api/openapi.yaml
  - internal/db/migrations/00NN_alert_groups_kept_back.up.sql
  - internal/db/migrations/00NN_alert_groups_kept_back.down.sql
  - design/db/schema.md
  - internal/db/migrate_test.go
  - internal/maintenance/keepback.go
  - internal/maintenance/keepback_test.go
  - internal/maintenance/query.sql
  - internal/maintenance/keepback_integration_test.go
  - internal/maintenance/windows.go
  - internal/groups/maintenance.go
  - internal/groups/maintenance_test.go
  - internal/groups/dispatcher.go
  - internal/groups/dispatcher_test.go
  - internal/groups/events.go
  - internal/groups/events_test.go
  - internal/groups/loudness.go
  - internal/groups/loudness_test.go
  - internal/groups/updates_test.go
  - internal/groups/read.go
  - internal/groups/list.go
  - internal/groups/counts.go
  - internal/groups/filters.go
  - internal/groups/list_test.go
  - internal/groups/query.sql
  - internal/groups/groups_integration_test.go
  - internal/teams/teams.go
  - internal/teams/teams_test.go
  - internal/logging/events.go
  - internal/api/alertgroups.go
  - internal/api/alertgroups_test.go
  - internal/runtime/runtime.go
  - internal/runtime/runtime_test.go
  - internal/delivery/enqueue.go
  - internal/delivery/enqueue_test.go
  - internal/metrics/catalogue.go
  - internal/metrics/metrics_test.go
  - web/src/test/fixtures/alert-groups.ts
  - design/prd/l1/reference.md
  - internal/db/db_test.go
  - docs/install/versions.md
  - test/e2e/maintenance_keep_back_test.go
acceptance:
  - "[C-34.FR-6, C-34.AC-3, C-34.AC-15] A window of a Route keeps back every open Alert Group of the Route that is created or moved into it; during one, an Alert Group created from a webhook has its Alerts on its page and in the Alerts view and a Timeline with `created` and a Quiet `maintenance_started` of the kind `system` naming the window; moving the open Alert Groups of the Route to the Default route (C-09.FR-19) records `maintenance_ended` with the cause `moved`, unless a window of the Default route covers them (`keepback_integration_test.go`, `keepback_test.go`, `test/e2e/maintenance_keep_back_test.go`)."
  - "[C-34.FR-6, C-34.AC-7] A window of an Integration keeps back an Alert Group only while every Integration of its Alerts is in a window; an Alert Group whose Alerts all come from it is kept back, and so are the `MusterHeartbeatLost` and `MusterSnapshotTruncated` of that Integration and every other Internal alert that carries its `integration` label, because the window of an Integration covers the Internal alerts about it; one with Alerts from it and from an Integration outside a window is not (`keepback_test.go`, `test/e2e/maintenance_keep_back_test.go`)."
  - "[C-34.FR-7, C-34.AC-8] A window of a Team keeps back an Alert Group only while every Team of the Alert Group is in a window; an Alert Group of payments alone is kept back, one of payments and analytics is not, and when an Alert of analytics joins the first it records `maintenance_ended` with the cause `team_joined` naming the Team; the Team that owns the Route is not counted, and an Alert Group without a Team is never kept back by a Team's window; a Team that joins an Alert Group never makes it kept back (`keepback_test.go`, `groups_integration_test.go`)."
  - "[C-34.FR-8] At the moments of this story only creation and a move to another Route make an Alert Group kept back — the start of a window is S-242's —; a joining Alert or Team, becoming Urgent and a raised Minimum severity only release; each change of the state records `maintenance_started` or `maintenance_ended` once, as a system transition of the dispatcher, and stores the windows that keep the Alert Group back; one that the rules no longer keep back is not kept back again by a later Alert, Team or fall of its Severity level (`keepback_test.go`, `maintenance_test.go`, `test/e2e/maintenance_keep_back_test.go`)."
  - "[C-34.FR-9, C-34.AC-12] An Alert Group that is Urgent when it is created during a window is kept back unless every window that would keep it back lets Urgent Alert Groups through; a rise to critical of an Alert Group kept back by a window with `urgent_passes` stops keeping it back with `maintenance_ended` (cause `urgent`), and so does raising its Route's Minimum severity; under two overlapping windows of which only one lets them through the same rise keeps it back; when the Severity level falls again it is not kept back again (`keepback_test.go`, `updates_test.go`)."
  - "[C-34.FR-10, C-34.AC-11] While it is kept back an Alert Group is ingested and grouped as usual: Alerts join and resolve, the Reopen window and the Grace period apply, the system resolves it, its Severity level and Teams follow its Alerts; a Snooze that ends makes it firing with `snooze_ended` and Acknowledge from a Command acknowledges it, each in the Timeline (`maintenance_test.go`, `groups_integration_test.go`)."
  - "[C-34.FR-10] Before any other query `KeepBack` asks whether any window of the Organization is active at the business clock, with one `EXISTS` on the index `(org_id, ends_at)` of `maintenance_windows`; with none it answers \"not kept back\" at once, so that with no window active a Snapshot pays one index probe more: a test counts the queries that deciding an Alert Group makes with no window active (`keepback_integration_test.go`)."
  - "[C-34.FR-13, C-34.AC-18, C-09.FR-22] `maintenance_started` is Quiet without Mentions and `maintenance_ended` records its cause (`window_ended`, `window_closed`, `window_changed`, `window_deleted`, `urgent`, `team_joined`, `integration_joined`, `moved`) and is Loud with the Mentions of the entries for `new_alert_group` when the Alert Group is firing and nobody owns it, Quiet otherwise, each of the Timeline kind `system` and a system transition of the dispatcher with Muster as the actor; a table-driven test checks that every row of the L2 lifecycle event table for these events produces exactly one Timeline entry with its `event`, kind, `loudness` and `mentions` (`events_test.go`)."
  - "[C-34.FR-21, C-09.FR-1] `getAlertGroup` reads `kept_back` and the `maintenance_windows` that keep it back; `listAlertGroups` takes `kept_back`; the window's read and the `maintenance` of `getIntegration`, `getRoute` and `getTeam` count the Alert Groups kept back in `kept_back_count` (`alertgroups_test.go`, `list_test.go`, `keepback_integration_test.go`)."
  - "[C-34.FR-22, C-34.AC-17] `muster_maintenance_kept_back_total{route}` counts the Alert Groups that became kept back at their creation or a move, by Route `public_id`, and its row joins the metrics catalogue of reference.md (`metrics_test.go`)."
  - "[NFR-2] On one host, `make load-test` with its defaults and with `LOAD_TEST_FLAGS='-scenario l2'`, against `muster dev` built from this branch and from `master`, interleaved ABBA with at least 3 runs per arm and no window active: P-44 (ingestion's 99th percentile at most 1 s) holds in every run of the branch, NFR-2 (delivery's 95th percentile at most 5 s) passes in at least as many runs as on `master`, and the Snapshots are no slower: the samples are the per-run mean `duration_ms` of `snapshot_processed` (n ≥ 3 per arm, `muster dev` restarted on a fresh database and `dev.log` truncated before each run), and the statement fails when the branch's mean exceeds 1.02 × `master`'s and a one-sided Welch's t-test gives p < 0.05; the pull request carries the table of runs."
verify: "make ci test-integration e2e-go docs-check"
operator_attention: false
issue: 798
---

# S-191. Which Alert Groups a window keeps back — the rules of the three objects, Urgent, the Internal alerts of an Integration, and maintenance_started and maintenance_ended (BE)

## Scope

**IN**

- The state "kept back" of an Alert Group and the windows that keep it back, and the rules that decide it: the Route,
  the Integration with every Integration of its Alerts, the Team with every Team of its Alerts and the Route's Team not
  counted, the Internal alerts of an Integration, the Urgent pass of each window, overlapping windows (C-34.FR-6 to
  FR-9).
- The moments of an Alert Group's own that decide it: creation, a move to another Route, a joining Alert or Team, a
  rise to critical and a raised Minimum severity (C-34.FR-8), and `KeepBack.Decide`, which decides one Alert Group, so
  that S-242's batches reuse it at a window's moments.
- The fast path: with no window active in the Organization, the decision costs one index probe.
- Ingestion and grouping going on while kept back (C-34.FR-10).
- The lifecycle events `maintenance_started` and `maintenance_ended` as system transitions of the dispatcher, with the
  Timeline and the Loud and Quiet rules (C-34.FR-13).
- `kept_back` in the Alert Group's read and the list filter, `kept_back_count` in the reads of a window and of its
  object, and the metric `muster_maintenance_kept_back_total`.

**OUT**

- A window's start, end, early close, change and deletion on the Alert Groups it covers, in batches, and the log events
  `maintenance_window_started` and `maintenance_window_ended`: S-242. The timer and work rows of those moments: S-241.
- What is delivered, the marks, the Storms and events mode: S-192; the release with the publication and the Thread
  reply at the end: S-243. Until S-192 merges, an Alert Group kept back is still delivered, and `maintenance_ended` is
  recorded Loud with its Mentions but sends nothing of its own.
- The chains, Notification rules, calls, ack timeout and Reminders: S-193.
- An Alert Group attached to a main Alert Group (C-37) is kept back with its main Alert Group, whatever windows cover
  its own Route, Integrations and Teams (C-34.FR-8 as revised, journal D768): S-204 and S-205, which follow C-34.
- The window objects and their API: S-190. The pages: S-194, S-195.

## Contracts

- **Spec**: `AlertGroup` gains the required `kept_back` and `maintenance_windows` (`MaintenanceWindowRef`[]), in the
  list, the read and the result of a Command alike; `listAlertGroups` gains the filter `kept_back`, and so does
  `getAlertGroupCounts`, which takes the same filters as the list; `LifecycleEvent` gains `maintenance_started` and
  `maintenance_ended` (`x-event-kinds` `system`), `WebhookEventName` too; `TimelineSystemEntry` gains
  `maintenance_window` (`MaintenanceWindowRef`, null once deleted), `cause` (`MaintenanceEndedCause`, the values below)
  and `team` (`TeamRef`, the joined Team of the cause `team_joined`, which C-34.AC-8 names); `HintEvent` `alert-group`
  covers a change of `kept_back`;
  `kept_back_count` of `MaintenanceWindow` and of the `maintenance` of `Integration`, `Route` and `Team` (S-190) counts.
- **Schema** (a new migration, expand only; the number is assigned by the orchestrator at dispatch; `schema.md`):
  `alert_groups.kept_back boolean NOT NULL DEFAULT false`, `alert_group_maintenance_windows` (`org_id`,
  `alert_group_id` FK cascade, `maintenance_window_id` FK `ON DELETE CASCADE`, so that the retention of S-241 never
  fails on a leftover row; primary key both) — the windows that keep it back, so the banner and the cause name them —
  and an index of the kept-back open Alert Groups by Route. The index is built in a
  transaction of its own with `SET LOCAL lock_timeout = '5s'` and `SET LOCAL statement_timeout = '5min'`, as `0053` to
  `0055` do (finding M6), so that on a busy `alert_groups` the migration fails fast instead of queueing Snapshots behind
  its lock. The two events have the Timeline kind `system` and a `system_event`, so the migration replaces four CHECKs
  of `timeline_entries` — `timeline_entries_event_v4_check` (the event names), `timeline_entries_event_kind_v4_check`
  (the pairs of event and kind, which lists the `system` events one by one), `timeline_entries_system_event_v3_check`
  (the `system_event` names) and `timeline_entries_system_v3_check` (kind `system` exactly when `system_event` is set,
  with the pairs of the events that carry the same name in both) — each added `NOT VALID`, validated in a second
  transaction and the old one dropped in a third, with the next version in the order the stories merge and every value
  present when it merges; it adds `timeline_entries.maintenance_window_id` (no foreign key, as the actor columns have
  none: the Timeline outlives the window) and `timeline_entries.cause`, the cause of a `maintenance_ended`.
  `timeline_entries.cause` is `text` without a CHECK of its values: the spec's `MaintenanceEndedCause` is the contract,
  which S-204 extends with `attached` and `detached` (C-34.FR-13 as revised) without a migration. The migration also
  replaces `webhook_events_event_v4_check` on the table `webhook_events` (the CHECK of the event names, as S-118 and
  S-121 extend it) with the next version in the order the stories merge. The Timeline kind `system` already exists; the
  kinds of `open_group_updates` that a window's moments need are S-241's.
- **Packages and their imports** (ADR-0016; as S-169; the same choice as S-190 and S-241, so that no import cycle
  arises: `groups` imports `routing` and `teams`, which declare `WindowCloser` and import no `maintenance`): `groups`
  imports none of `maintenance` and declares the interface it consumes, `groups.KeepBack` (`Decide(ctx, tx, g)
  (Decision, error)`), which `maintenance` implements and `internal/runtime` wires; `maintenance` imports `groups` for
  the types of the Alert Group and its transitions, and none of `routing`, `teams`, `integrations` or `delivery`: the
  Route, the Integrations and the Teams of an Alert Group's Alerts, and the `integration` label of an Internal alert,
  are read by queries of its own in `internal/maintenance/query.sql`. `Decision` carries whether the Alert Group is kept
  back and by which windows. `Decide` decides one Alert Group, in the caller's transaction, and S-242's batches call it
  for each Alert Group they walk. The rules sit in `maintenance/keepback.go` as pure functions over the Alert Group's
  Route, the Integrations and Teams of its Alerts (and the `integration` label of an Internal alert), the windows active
  at the business clock and their `urgent_passes`; `groups/maintenance.go` holds the transitions `MaintenanceStarted`
  and `MaintenanceEnded`, which the dispatcher runs after every transition that can change the result — creation, move,
  Alerts that join, a Team that joins, a rise — and which S-242's batches run at a window's start, end, close, change
  and deletion.
- **Windows read under their row lock** (S-241): when `Decide` keeps an Alert Group back, it reads the windows that keep
  it back `FOR SHARE` in the caller's transaction, as S-242's batches do, and counts a window whose `released_at` is set
  as no longer active. The end of a window, its early close and the close of its object lock the window's row
  `FOR UPDATE` and stamp `released_at` before they insert its release row, so a creation or a move that commits around
  that moment is either not kept back by the window or listed in `alert_group_maintenance_windows` before the release
  row exists, and the release finds it (S-242).
- **Fast path** (finding M5, journal D768): before any other query, `Decide` asks whether any window of the Organization
  is active at the business clock — one `EXISTS` on `maintenance_windows` that the index `(org_id, ends_at)` of S-190
  answers — and with none answers "not kept back" at once, without reading the Alert Group's Integrations and Teams; an
  Alert Group that is kept back always reads its windows. So the Snapshot path of an Organization with no window active
  pays one index probe per decision.
- **Order of the rules** (C-34.FR-8): the dispatcher asks `KeepBack` for the current state; becoming kept back happens
  only on creation, a move or the start of a covering window (S-242), so a joining Alert, a joining Team and a rise ask
  only whether it is still kept back; the result is stored with its windows, `maintenance_started` and
  `maintenance_ended` are recorded once on the change, and the cause of a release is the first of: the window's end,
  close, change or deletion (S-242), a rise to Urgent, a joining Team, a joining Alert of an Integration that no window
  covers (`integration_joined`), a move. Any Alert that joins a kept-back Alert Group decides it again, since an
  Internal alert of the built-in Integration may name, in its `integration` label, an Integration outside every window.
- **Raised Minimum severity** (`internal/groups/updates_test.go`): the system transition `minimumSeverityChanged` of
  `internal/groups/updates.go`, which re-evaluates the open Alert Groups of a Route whose Minimum severity was raised,
  is left unchanged: it runs through the dispatcher, which asks `KeepBack` after any transition that makes a kept-back
  Alert Group Urgent, so that the release on a rise to Urgent through the Route's setting records `maintenance_ended`
  with the cause `urgent`.
- **Internal alerts** (C-34.FR-22): the window of an Integration covers every Internal alert that carries its
  `integration` label — the immutable id of the Integration (C-06.FR-14) — read as "the Integration of the Alert" for
  the Alert Groups of the built-in Integration, `MusterHeartbeatLost` and `MusterSnapshotTruncated` among them.
- **Loudness** (`internal/groups/loudness.go`, `loudness_test.go`): `maintenance_started` and `maintenance_ended` join
  the always-Loud list of `loudness.go` (S-198), which merges first in the order of journal D768, with their own rules
  of C-34.FR-13; the test that every row of `Table` is governed or always Loud meets them (S-198 Notes).
- **Delivery's view** (`internal/delivery/enqueue.go`): the re-render after the change carries `kept_back` and the
  cause in `groups.Rendering`, which S-192 and S-243 read; this story adds the fields and a test that the table of
  events knows the two rows (`enqueue_test.go`).
- **Metrics** (`internal/metrics/catalogue.go`): `muster_maintenance_kept_back_total{route}`, which S-242 also counts at
  a window's start; its row moves from "Metrics added in L2" of reference.md into the metrics catalogue that
  `TestCatalogueConstructed` checks; the reference pages regenerate. `muster_maintenance_released_total` is S-243's.
- **Log events** (`internal/logging/events.go`): `maintenance_release_unexplained` (WARN), for a release at an Alert
  Group's own moment that no cause explains — every window still active and only its urgency changed, which the
  rules say cannot happen. It is recorded with the cause `urgent`, the cause of the rise and one whose mark names no
  window's end, naming the first window, rather than failing the change, which would fail every retry of the Snapshot
  behind it and stop its Integration's Snapshots; the reference page regenerates. The log events of a window's moments
  are S-242's.
- **Settings**: `maintenance.urgent_passes`; `route.minimum_severity`, whose raise is a configuration change of C-26
  that now releases.
- **Web fixture** (`web/src/test/fixtures/alert-groups.ts`): the builder sets `kept_back` to false and
  `maintenance_windows` to `[]`, so that `make generate` keeps the TypeScript check green.
- **Documents**: reference.md's L2 lifecycle event table is consulted, and changed only where its rows for the two
  events need the causes named; its metric row moves as above.
- **Load test** (finding M5, journal D768): no code change to `test/load`; the runs of the Steps measure the common
  path, with no window active.

## Steps

1. Write the migration and `schema.md`. Check: `make test-integration` runs up, down and up; the index is built in its
   own transaction with the two timeouts.
2. Write the rules and a table of overlapping windows, with the fast path first. Check: `keepback_test.go` covers a
   Route, an Integration with one and two Integrations, a Team with one, two and no Team, the Route's Team, the Internal
   alerts, Urgent with one and two windows; `keepback_integration_test.go` counts the queries with no window active.
3. Write the transitions and wire them into the dispatcher at creation, move, join and rise, and the raised Minimum
   severity. Check: `maintenance_test.go`, `updates_test.go`, `keepback_integration_test.go`.
4. Add the reads, the filter, `kept_back_count` and the spec. Check: `make generate-check`; `alertgroups_test.go`,
   `list_test.go`.
5. Add the metric; write `test/e2e/maintenance_keep_back_test.go`. Check: the Verification below.
6. Run the load test of NFR-2 on one host, ABBA against `master`, with `muster dev` restarted on a fresh database and
   `dev.log` truncated before each run. Check: the table of runs and the one-sided Welch's t-test on the per-run means
   meet the statement `[NFR-2]`; they go into the pull request.

## Verification

```sh
make dev > dev.log 2>&1 &
# as in S-190: A, the Teams payments (TP) and analytics (TA), the Integration "sev" with NOTIFY, PUTA and AG, the Route R
# for its Alerts, CLK; the fake Mattermost at 127.0.0.1:18065 still receives, as delivery is S-192's
API=localhost:8080/api/v1
W=$(curl -s -H "$A" -X POST $API/maintenance-windows -d '{...Team payments, now, +30 min...}' | jq -r .id)
curl -s -X PUT 127.0.0.1:19093/_fake/groups/e1 -d '{"receiver":"sev","route":"{}","labels":{"alertname":"PaymentsAPIDown"}}' > /dev/null
PUTA e1 a '{"labels":{"team":"payments","severity":"warning"}}'; NOTIFY e1 '{"reason":"first notification"}'
G=$(AG 'alertname%3D%22PaymentsAPIDown%22'); sleep 1
curl -s -H "$A" $API/alert-groups/$G | jq -c '{kept_back, w: [.maintenance_windows[].id] == ["'$W'"]}'   # {"kept_back":true,"w":true}
curl -s -H "$A" "$API/alert-groups/$G/timeline?kind=system" | jq -c '[.items[] | {e: .event, l: .loudness}]'
# [{"e":"maintenance_started","l":"quiet"}]
curl -s -H "$A" "$API/alert-groups?kept_back=true" | jq '.items | length'                                 # 1
curl -s -H "$A" $API/maintenance-windows/$W | jq -r .kept_back_count                                       # 1
# a Team of the Alert Group outside a window releases it: an Alert of analytics joins
PUTA e1 b '{"labels":{"team":"analytics","severity":"warning"}}'; NOTIFY e1 '{"reason":"another alert"}'; sleep 1
curl -s -H "$A" $API/alert-groups/$G | jq -r .kept_back                                                   # false
curl -s -H "$A" "$API/alert-groups/$G/timeline?kind=system" | jq -c '[.items[] | {e: .event, c: .cause, l: .loudness}] | last'
# {"e":"maintenance_ended","c":"team_joined","l":"loud"}   (firing, nobody owns it)
curl -s localhost:8082/metrics | grep 'muster_maintenance_kept_back_total'                                # route="RT..."} 1
# the Route rule: a window on R; a new Alert Group of R is kept back; moving the open Alert Groups of R to the Default
# route releases it with the cause moved
# an Internal alert: a window on the Integration "sev"; its MusterHeartbeatLost group is kept back (advance the clock past the Heartbeat timeout)
# Urgent: a window with urgent_passes; PUTA a critical severity; the group is released with cause urgent
```

`test/e2e/maintenance_keep_back_test.go` repeats these checks and adds: scenario 3 of C-34 (payments and analytics in one
group), the Internal alerts of an Integration, two overlapping windows of which one lets Urgent through, the move to the
Default route (C-34.AC-15), a raised Minimum severity, a Snooze that ends and an Acknowledge from a Command while kept
back (C-34.AC-11), and the table of C-34.AC-18.

The load test (NFR-2): on one host, `make load-test` with its defaults and with `LOAD_TEST_FLAGS='-scenario l2'`,
against `make dev` built from this branch and from `master` in turn, interleaved ABBA (`master`, branch, branch,
`master`, …) with at least 3 runs per arm and no window active, `muster dev` restarted on a fresh database and `dev.log`
truncated before each run. The samples are the per-run mean `duration_ms` of the `snapshot_processed` lines of
`dev.log`; the statement fails when the branch's mean exceeds 1.02 × `master`'s and a one-sided Welch's t-test gives
p < 0.05. The pull request carries the table of runs — for each, the arm, ingestion's 99th percentile and delivery's
95th percentile from the report, and the run's mean `duration_ms` — and the result of the test.

## Open questions

1. **Telemetry (settled).** C-34.FR-22 says the Features category of the opt-in telemetry reports whether Maintenance
   windows are used (ADR-0019), but the opt-in telemetry item of L2 §1.5 has no capability or story yet. Settled by the
   maintainer (journal D764): reporting it belongs to the capability of the opt-in telemetry, which reads the rows of
   `maintenance_windows` ("used" is `count(maintenance_windows) > 0`); this story reports nothing.
2. **Columns of the state (settled).** As in S-190, the PRD names no columns; `alert_groups.kept_back`,
   `alert_group_maintenance_windows`, `timeline_entries.maintenance_window_id` and `timeline_entries.cause` are named
   here. Settled by the maintainer (journal D764): the names of the 0.2.x stories are accepted.
3. **Names of the causes (settled).** The PRD names the causes of `maintenance_ended` in prose only; the seven enum
   values `window_ended`, `window_closed`, `window_changed`, `window_deleted`, `urgent`, `team_joined` and `moved`
   (`MaintenanceEndedCause`) are this contract's names. Settled by the maintainer (journal D764): the names are
   accepted; C-37 adds `attached` and `detached` in S-204 (journal D768). S-192, S-195, S-196, S-242 and S-243 use them.
   This story adds an eighth value, `integration_joined`: C-34.FR-8 lets a joining Alert release an Alert Group kept
   back by the rule of every Integration, when its Integration is in no window, and C-34.FR-13 names no cause for it.
   Settled by the maintainer (journal D775): `integration_joined` is accepted as written, with its row in reference.md;
   an Alert of an Integration that no window covers, joining a kept-back Alert Group, releases it.
4. **Internal alerts and the Integration rule (settled).** The `integration` label of `MusterHeartbeatLost` and
   `MusterSnapshotTruncated` is the immutable id of an Integration (C-06.FR-14); the rule reads it as "the Integration
   of the Alert" for the Alert Groups of the built-in Integration. Settled by the maintainer (journal D768): the rule
   holds for every Internal alert that carries an `integration` label, not only the two the PRD names.

## Notes

- Suggested commit: `feat(maintenance): keep back the alert groups a window covers and record it on them`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. The migration number
  is assigned by the orchestrator at dispatch; it replaces `timeline_entries_event_v4_check`,
  `timeline_entries_event_kind_v4_check`, `timeline_entries_system_event_v3_check` and
  `timeline_entries_system_v3_check`, and `webhook_events_event_v4_check`, each with the next version in merge order.
- The index of the kept-back open Alert Groups locks `alert_groups` while it is built; its transaction's
  `lock_timeout` and `statement_timeout`, as in `0053` to `0055`, make the migration fail fast on a busy table rather
  than hold the Snapshots that wait behind it (finding M6).
- Interim on `edge` until S-242, S-192, S-243 and S-193 merge: a window's start keeps back no open Alert Group and its
  end releases none (S-242), an Alert Group kept back is still delivered (S-192), nothing is published at the end
  (S-243) and its chains still run (S-193), and `maintenance_ended` sends nothing; do not open windows on an
  installation that relies on them until all four merge; the end-to-end tests of this story use their own data.
- The kept-back state is part of the Alert Group's read under `alert-groups:read`; no new Permission.
- A Team that joins never makes an Alert Group kept back (C-34.FR-7, FR-8); the test for it names the unchanged chains
  S-193 owns.
- Lock order: object, then window. The cascade of S-241 locks a deleted Integration, Route or Team and then its windows
  `FOR UPDATE`. A Snapshot's transaction that takes the windows `FOR SHARE` in `Decide` and only later locks its
  Integration (ingestion does so at the end of a Snapshot today) takes the other order, so a Snapshot and the delete of
  its Integration can deadlock; PostgreSQL breaks it and the Snapshot retries, which is wasted work on the hot path.
  Take the object's lock before the windows in every transaction that does both, or show in the pull request that the
  two never meet. As built: `Decide` takes the objects of the windows `FOR KEY SHARE` in id order, then the windows
  `FOR SHARE`; the delete of a Team closes its windows right after it releases the Routes it owns and before it takes
  the membership lock of its Destinations (`internal/teams/teams.go`), the order a dispatch takes them in (Routes,
  `Decide`, then the membership locks of delivery). A transaction that changes several Alert Groups can still take a
  Team's membership lock for one and that Team's windows for a later one; against the delete of that Team PostgreSQL
  breaks the rare deadlock, and whichever transaction it ends runs again: the Snapshot retries, and the deletion of
  the Team runs again up to three times on SQLSTATE `40P01`, as the deletion of a Destination does
  (`TestDeleteRunsAgainAfterADeadlock` in `internal/teams/teams_test.go`).

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-34.FR-6 | full | |
| C-34.FR-7 | partial | the rule and the release; the chains left running are S-193 |
| C-34.FR-8 | partial | creation, a move, joining Alerts and Teams, a rise and a raised Minimum severity; a window's start, end, close, change and deletion are S-242's; Attach and Detach are S-204's |
| C-34.FR-9 | partial | an Urgent Alert Group at its creation and a rise to Urgent; a new window that keeps back Urgent ones and `urgent_passes` turned on in an active window are S-242's |
| C-34.FR-10 | partial | ingestion, status and Commands from the API, and the fast path; the buttons of existing Root messages answered on the interactive path are S-192 |
| C-34.FR-13 | partial | the events and the Timeline at an Alert Group's own moments; at a window's moments S-242; the messenger effects S-192 and S-243; an attached Alert Group S-204; the texts S-195 |
| C-34.FR-21 | partial | `kept_back` on Alert Groups and `kept_back_count`; in webhook events S-192 |
| C-34.FR-22 | partial | `muster_maintenance_kept_back_total` at creation and moves; the count at a window's start and the log events are S-242's, `muster_maintenance_released_total` S-243's; the telemetry category reads the rows of `maintenance_windows` (S-190), and reporting it belongs to the capability of the opt-in telemetry (journal D764) |
| C-34.AC-3 | partial | everything but "the fake servers receive nothing" and the Storm, S-192, and the chain, S-193 |
| C-34.AC-7 | full | |
| C-34.AC-8 | partial | the rule and `maintenance_ended` naming the Team; the chains left running are S-193 |
| C-34.AC-11 | partial | the Snooze and the Command from the API; the button of a Root message is S-192 |
| C-34.AC-12 | partial | the release by a rise and by a raised Minimum severity; a new window keeping back Urgent ones and `urgent_passes` turned on are S-242's, the Loud publication S-243's |
| C-34.AC-15 | full | |
| C-34.AC-17 | partial | `muster_maintenance_kept_back_total` at creation and moves; the log events and the count at a window's start are S-242's, `muster_maintenance_released_total` S-243's |
| C-34.AC-18 | full | |
| C-09.FR-1 | partial | revised for L2: kept back by Maintenance windows, named in its read; the rest of the revision is S-111's, S-118's, S-168's, S-169's, S-202's and S-203's |
| C-09.FR-22 | partial | revised for L2: the rows `maintenance_started` and `maintenance_ended`; nothing new delivered while kept back is S-192's |

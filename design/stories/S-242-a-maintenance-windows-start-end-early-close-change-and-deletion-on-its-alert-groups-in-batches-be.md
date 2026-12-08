---
id: S-242
title: A Maintenance window's start, end, early close, change and deletion on the Alert Groups it covers, in batches of work rows, with the log events of its start and end (BE)
capability: C-34
kind: be
layer: L2
depends_on: [S-191, S-241]
covers: [C-34.FR-5, C-34.FR-8, C-34.FR-9, C-34.FR-13, C-34.FR-16, C-34.FR-22, C-34.AC-4, C-34.AC-9, C-34.AC-12, C-34.AC-17]
files_touched:
  - internal/groups/updates.go
  - internal/groups/updates_test.go
  - internal/groups/maintenance.go
  - internal/groups/maintenance_test.go
  - internal/groups/query.sql
  - internal/groups/groups_integration_test.go
  - internal/maintenance/effects.go
  - internal/maintenance/effects_test.go
  - internal/maintenance/query.sql
  - internal/maintenance/windows.go
  - internal/maintenance/timers_test.go
  - internal/maintenance/maintenance_integration_test.go
  - internal/runtime/runtime.go
  - internal/runtime/runtime_test.go
  - internal/logging/events.go
  - internal/metrics/metrics_test.go
  - test/e2e/maintenance_window_effects_test.go
  - test/e2e/maintenance_window_timers_test.go
  - design/db/schema.md
  - test/load/main.go
  - test/load/l2.go
acceptance:
  - "[C-34.FR-16, C-34.AC-9] The worker of `open_group_updates` on every replica claims the rows `maintenance_window_keep_back` and `maintenance_window_release` and walks them as every kind: 50 Alert Groups a batch by id after `after_alert_group_id`, each batch one transaction that checks the lease, reads the window `FOR SHARE`, locks the Alert Groups in id order under the lock order of grouping, decides each with `KeepBack.Decide` and records the change through the dispatcher as a system transition, then adds to `affected_count` and moves the cursor and the lease; the transaction of the last batch deletes the row; a lost lease leaves the row to another replica, which resumes after the last committed batch, and an Alert Group already as decided is skipped, so a batch that runs twice records nothing more (`maintenance_test.go`, `updates_test.go`, `groups_integration_test.go`, `test/e2e/maintenance_window_effects_test.go` with `E2E_REPLICAS=2`)."
  - "[C-34.FR-8, C-34.FR-13, C-34.AC-9] At the start of a window its keep_back row decides every open Alert Group that the window's object covers — of its Route; with an Alert of its Integration; with its Team among its Teams —, published or not, and each that the rules now keep back records a Quiet `maintenance_started` naming the window, once; one that another window already keeps back gains the window without a second entry; a keep_back row whose window is no longer active at the business clock is deleted without changing an Alert Group (`maintenance_test.go`, `effects_test.go`, `groups_integration_test.go`)."
  - "[C-34.FR-8, C-34.FR-13, C-34.FR-16, C-34.AC-9] At the end, the early close or the deletion of a window with its object, its release row decides again every Alert Group that `alert_group_maintenance_windows` lists for the window: one that another window still keeps back stays so, naming the windows left, until that one ends; the others record `maintenance_ended` with the row's cause — `window_ended`, `window_closed` or `window_deleted` — Loud with the Mentions of the entries for `new_alert_group` when firing and nobody owns it, Quiet otherwise (`maintenance_test.go`, `groups_integration_test.go`, `test/e2e/maintenance_window_effects_test.go`)."
  - "[C-34.FR-8, C-34.FR-16] A creation that commits around the end of its window is released by the window's release row: in an integration test with two transactions, one creating an Alert Group that the window would keep back and one running the end handler, in either order of their locks, the Alert Group is either not kept back by the window or kept back and then released by the release row, whose last batch deletes the row only once no Alert Group lists the window in `alert_group_maintenance_windows` (`groups_integration_test.go`)."
  - "[C-34.FR-13, C-34.AC-4] A window closed early after the Alerts of its Alert Group resolved records on that Alert Group a Quiet `maintenance_ended` with the cause `window_closed` (`maintenance_test.go`, `test/e2e/maintenance_window_effects_test.go`)."
  - "[C-34.FR-8, C-34.FR-9, C-34.AC-12] A new window keeps back the Urgent Alert Groups it covers unless it lets Urgent Alert Groups through; turning `urgent_passes` on in an active window releases its Urgent Alert Groups at once with the cause `window_changed`, unless another window that does not let them through still keeps them back; an extended end and `urgent_passes` turned off again take back nothing already released (`maintenance_test.go`, `groups_integration_test.go`)."
  - "[C-34.FR-8, C-34.FR-16] An end of an active window moved later or earlier without ending it leaves one release row `window_changed`, as `urgent_passes` turned on does; its batches release nothing for the moved end and render every Alert Group the window keeps back again, as does every batch for an Alert Group that stays kept back while a window starts or ends among those that keep it back: without a lifecycle event and as a change of configuration — no Timeline entry, nothing Loud, no `maintenance_started` or `maintenance_ended`, nothing saved —, with its `alert-group` hint, so that its read and the time on its Root messages (S-192) follow; a change made while the row walks makes it walk again from the first Alert Group, and a `window_changed` row whose window has ended is deleted without effect, leaving the Alert Groups to the release row of that end, as one whose other window ended is left to the release row of that window (`maintenance_test.go`, `timers_test.go`, `effects_test.go`, `groups_integration_test.go`, `test/e2e/maintenance_window_effects_test.go`)."
  - "[C-34.FR-5, C-34.FR-22, C-34.AC-17] `maintenance_window_started` and `maintenance_window_ended` (INFO) are logged once each, after the last batch of a keep_back row and of a release row whose cause is `window_ended`, `window_closed` or `window_deleted`, with the window's `public_id`, its object and `affected_count`; a `window_changed` row logs nothing; with two replicas each is logged once; `muster_maintenance_kept_back_total{route}` also counts the Alert Groups that a start keeps back (`effects_test.go`, `metrics_test.go`, `test/e2e/maintenance_window_effects_test.go` with `E2E_REPLICAS=2`)."
  - "[NFR-2] On one host, `make load-test` with `LOAD_TEST_FLAGS='-scenario l2 -maintenance-teams 20'` and with `LOAD_TEST_FLAGS='-scenario l2'` against the same `muster dev` built from this branch, interleaved ABBA with at least 3 runs per arm: P-44 (ingestion's 99th percentile at most 1 s) holds in every run, NFR-2 (delivery's 95th percentile at most 5 s), for the Alert Groups that no window kept back, passes in at least as many runs with the flag as without it, every keep_back row of the run finishes within 60 s of its window's start, and the time the release rows took after the close is reported; the pull request carries the table of runs."
verify: "make ci test-integration e2e-go docs-check"
operator_attention: false
issue: 849
---

# S-242. A Maintenance window's start, end, early close, change and deletion on the Alert Groups it covers, in batches of work rows, with the log events of its start and end (BE)

## Scope

**IN**

- The claim and the walk of the work rows of S-241 by the worker of `open_group_updates`, in batches: at a window's
  start every open Alert Group its object covers is decided and may become kept back; at its end, early close, change
  and deletion with its object every Alert Group it keeps back is decided again (C-34.FR-8, FR-9, FR-16). One that
  stays kept back while its windows or the end of one changed is rendered again and hinted, so that the time its Root
  messages show while kept back follows (C-34.FR-11 for the mark, S-192's).
- `maintenance_started` and `maintenance_ended` at these moments, with the causes `window_ended`, `window_closed`,
  `window_changed` and `window_deleted` (C-34.FR-13).
- `maintenance.Effects`, what the batches call for the window, and the log events `maintenance_window_started` and
  `maintenance_window_ended` with the counts (C-34.FR-5, FR-22).
- A flag of the load test that opens windows in the middle of a storm, and its run.

**OUT**

- The timer rows and the work rows themselves, the cascade and retention: S-241. The rules, `KeepBack.Decide`, the
  events and the state at an Alert Group's own moments: S-191.
- What is delivered while kept back: S-192; the release with its publication, mark and Thread reply: S-243. The
  chains: S-193.
- An attached Alert Group follows its main Alert Group in these batches, in the same transaction: S-204 (journal D768).

## Contracts

- **The worker** (`internal/groups/updates.go`, `query.sql`; schema.md §5): the worker of `open_group_updates` on every
  replica handles the kinds `maintenance_window_keep_back` and `maintenance_window_release` of S-241, so its claim takes
  them and `RETURNING` carries `maintenance_window_id` and `cause`. It walks them like every kind: the Alert Groups by
  id after `after_alert_group_id`, 50 a batch, each batch one transaction that checks the lease, reads the window
  through `maintenance.Effects`, locks the Alert Groups in id order under the lock order of grouping, decides each with
  S-191's `KeepBack.Decide`, records `maintenance_started` or `maintenance_ended` through the dispatcher as system
  transitions with Muster as the actor (`groups/maintenance.go`), adds the Alert Groups it changed to `affected_count`
  and moves the cursor and the lease (60 s, real clock); the transaction of the last batch deletes the row. Safe to run
  twice (ADR-0007): an Alert Group already as decided is skipped.
  - A keep_back row walks the open Alert Groups that the window's object covers, published or not: those of its Route
    by `route_id`; for an Integration, those with an Alert of it, the Internal alerts that carry its `integration`
    label among them; for a Team, those with the Team among their Teams. A row whose window is no longer active at the
    business clock — closed, or ended before the row was claimed — is deleted without changing an Alert Group.
  - A release row walks the Alert Groups that `alert_group_maintenance_windows` lists for the window and decides each
    again: one that another window still keeps back stays so, with its windows updated; the others record
    `maintenance_ended` with the row's cause. A `window_changed` row releases the Urgent ones that every remaining
    window lets through, and no other: an Alert Group that the decision no longer keeps back because another window
    stopped — its release queued, or its end passed before its timer ran — is left as it is, with its windows, for the
    release row of that window, which names that window and its cause.
  - A change of an active window's end, later or earlier but still after now (an end at or before now is refused, and
    closing it early is `endMaintenanceWindow`), leaves a release row `window_changed` under the window's lock, as
    `urgent_passes` turned on does (`internal/maintenance/windows.go`). Its batches release nothing for the moved end:
    the window still keeps back what it kept back. A `window_changed` row whose window is no longer active — closed or
    ended while the row waited — is deleted without effect, so that the release row of that end releases with its own
    cause.
  - The re-render of a change of the windows (C-34.FR-11, S-192's mark "In a Maintenance window until {time}"): in
    every batch, an Alert Group that stays kept back while the windows that keep it back changed — a keep_back row added
    its window, a release row removed its window — or that a `window_changed` row walks, is rendered again by the
    dispatcher's re-render step without a lifecycle event and as a change of configuration, after the decisions and the
    shared membership locks of the batch (its locks are taken up front with those of the changes), and gets its
    `alert-group` hint. Nothing of it is saved and nothing is recorded in its Timeline but a Route template that failed
    for a Root message it changed; delivery edits, Quietly, only the Root messages whose Desired state changed. The
    Snapshot path is unchanged: an Alert Group's own moment re-renders and hints it in its dispatch already.
  - A `window_changed` row covers the change of the window at its `requested_at`, which `internal/maintenance` sets to
    the window's `updated_at` of that change. A later change that finds the row waiting inserts none (`ON CONFLICT DO
    NOTHING`); a batch that reads the window with another `updated_at` walks again from the first Alert Group and
    stores that `updated_at` as the row's `requested_at` (`AdvanceWindowUpdate`), so that no Alert Group keeps the end
    of an earlier change. The batch compares two copies of the window's own column, so no clock is involved.
  - Each batch reads the window `FOR SHARE`, so a close waits for a running batch of the start and a batch after the
    close finds the window ended.
  - The last batch of a release row whose window is released (`released_at` set by S-241: every cause but
    `window_changed`) checks in its transaction that no Alert Group still lists the window in
    `alert_group_maintenance_windows` before it deletes the row; when one does — an Alert Group that a creation or a
    move kept back by the window while the walk ran — it sets `after_alert_group_id` back to 0 and walks again. With
    S-191's `Decide` reading the window `FOR SHARE` and counting a released window as no longer active, this closes the
    race between a creation and the end of its window.
  - The walk queries are `groups`' own in `internal/groups/query.sql`, with `org_id` in every one (lint 1).
- **`maintenance.Effects`** (`internal/maintenance/effects.go`, moved from S-191): the implementation of the interface
  that `groups` declares and consumes for the batches (ADR-0016: declared by its consumer), which `internal/runtime`
  wires into `groups.UpdateWorker.Windows`; a worker without it claims neither kind. It reads the window in the
  batch's transaction — its object, its state at the business clock, its `urgent_passes`, its `public_id` and its
  `updated_at` — after its object: the Integration `FOR KEY SHARE`, the Route or the Team `FOR SHARE`, then the window
  `FOR SHARE`, so that
  the batch and the delete of the object meet at the object (S-191's lock order) — and, once the transaction of the
  last batch commits, logs the window's event. `groups` still imports no `maintenance`. The log events
  `open_group_update_done` and `open_group_update_failed` gain the field `maintenance_window` for these kinds.
- **Log events** (`internal/logging/events.go`, moved from S-190; the reference pages regenerate):
  `maintenance_window_started` and `maintenance_window_ended` (INFO), logged once after the last batch of a keep_back
  row — with the count 0 when the row is deleted without effect — and of a release row whose cause is `window_ended`,
  `window_closed` or `window_deleted`, with the window's `public_id`, its object (type and `public_id`) and
  `affected_count`; a `window_changed` row logs nothing.
- **Metrics**: `muster_maintenance_kept_back_total{route}` of S-191 also counts the Alert Groups a start keeps back, by
  the Route of each.
- **Load test** (`test/load/main.go`, `test/load/l2.go`; finding M5, journal D768): a flag `-maintenance-teams N`,
  `0` by default and taken by the scenario `l2` only, opens, when half the storm has been sent, a window from now on N
  of the run's Teams through `createMaintenanceWindow`. Through the database connection that `l2.go` already holds, it
  waits until no keep_back row of those windows is left in `open_group_updates`, and the report adds how long that took
  from the windows' start to their last batch; the run fails when it took longer than 60 s. At the end of the storm it
  reads `/metrics` as always, before it closes the windows, and its check of NFR-2 expects the deliveries of the Alert
  Groups that no window kept back: the run's Alert Groups less the windows' `kept_back_count`, read through
  `getMaintenanceWindow`, so that the flagged run does not fail by construction once S-192 holds the deliveries of the
  kept-back ones. It then closes the windows with `endMaintenanceWindow`, waits through the same connection until no
  `open_group_updates` row of the windows is left, and reports how long the release rows took from the close.
- **Settings**: `maintenance.urgent_passes`.

## Steps

1. Add the two kinds to the worker's claim and walk, with the walk queries and the check of the last batch of a release
   row. Check: `updates_test.go`, `groups_integration_test.go` (a lost lease resumes after the last batch; a batch twice
   records nothing more; a creation and the end of its window in two transactions, in either order of their locks).
2. Write `maintenance.Effects` and the transitions at a window's moments. Check: `effects_test.go`,
   `maintenance_test.go` (the start of a window over published and unpublished Alert Groups, an end with an overlapping
   window left, a close after the Alerts resolved, `urgent_passes` turned on).
3. Register the log events and count the metric at the start; wire `Effects`. Check: `effects_test.go`,
   `metrics_test.go`, `runtime_test.go`, `make generate-check` for the reference pages.
4. Write `test/e2e/maintenance_window_effects_test.go`. Check: the Verification below with two replicas.
5. Add `-maintenance-teams` to the load test and run it on one host, ABBA against the run without the flag. Check: the
   table of runs meets the statement `[NFR-2]`; it goes into the pull request.

## Verification

```sh
make dev > dev.log 2>&1 &
# as in S-191: A, the Team payments (TP), the Integration "sev" with NOTIFY, PUTA and AG, the Route R, CLK
API=localhost:8080/api/v1; CLK=localhost:8082/_dev/clock
# a published, firing Alert Group G of R before any window
PUTA e1 a '{"labels":{"alertname":"PaymentsAPIDown","team":"payments","severity":"warning"}}'; NOTIFY e1 '{"reason":"first notification"}'
G=$(AG 'alertname%3D%22PaymentsAPIDown%22'); sleep 1
# a planned window on R starts: G is kept back by the batch of its keep_back row
P=$(curl -s -H "$A" -X POST $API/maintenance-windows -d '{...the Route R, start now+5 min, end now+30 min...}' | jq -r .id)
curl -s -X POST $CLK -d '{"advance_seconds": 330}' > /dev/null; sleep 2
curl -s -H "$A" $API/alert-groups/$G | jq -c '{kept_back, w: [.maintenance_windows[].id]}'          # {"kept_back":true,"w":["MW..."]}
curl -s -H "$A" "$API/alert-groups/$G/timeline?kind=system" | jq -c '[.items[] | {e: .event, l: .loudness}] | last'
# {"e":"maintenance_started","l":"quiet"}
psql "$MUSTER_DB" -Atc "select count(*) from open_group_updates where kind like 'maintenance_window_%'"      # 0: the row is done
grep '"event":"maintenance_window_started"' dev.log | grep -c "$P"                                     # 1, with affected_count 1
# the window ends: G is decided again and released
curl -s -X POST $CLK -d '{"advance_seconds": 1500}' > /dev/null; sleep 2
curl -s -H "$A" "$API/alert-groups/$G/timeline?kind=system" | jq -c '[.items[] | {e: .event, c: .cause, l: .loudness}] | last'
# {"e":"maintenance_ended","c":"window_ended","l":"loud"}   (firing, nobody owns it)
grep '"event":"maintenance_window_ended"' dev.log | grep -c "$P"                                       # 1, with affected_count 1
curl -s localhost:8082/metrics | grep 'muster_maintenance_kept_back_total'                            # route="RT..."} counts G
# overlapping windows: W1 and W2 on R, W1 closed early: G stays kept back by W2 until W2 ends
# urgent_passes turned on in an active window: its Urgent Alert Groups record maintenance_ended with cause window_changed
# the end of an active window extended (updateMaintenanceWindow, If-Match): its kept-back Alert Groups name the new end
# in maintenance_windows, without an entry; once S-192 marks Root messages, one Quiet PUT per Root message shows it
# a window closed after the Alerts of its Alert Group resolved: a Quiet maintenance_ended with cause window_closed
```

`test/e2e/maintenance_window_effects_test.go` repeats these checks with `E2E_REPLICAS=2` — each Alert Group decided
once, each log event once — and adds the windows of an Integration and of a Team at their start, more Alert Groups than
one batch, the deletion of a Team with an active window (`window_deleted`), an extended end and `urgent_passes` turned
off again, which take back nothing.

The load test (NFR-2): on one host, `make load-test` with `LOAD_TEST_FLAGS='-scenario l2 -maintenance-teams 20'` and
with `LOAD_TEST_FLAGS='-scenario l2'`, against the same `make dev` built from this branch, interleaved ABBA with at
least 3 runs per arm. The pull request carries the table of runs — for each, the arm, ingestion's 99th percentile,
delivery's 95th percentile for the Alert Groups that no window kept back and, with the flag, the windows'
`kept_back_count`, how long the keep_back rows took from the start and how long the release rows took from the close.

## Open questions

None.

## Notes

- Suggested commit: `feat(maintenance): keep back and release the alert groups of a window at its start and end in batches`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. No migration: the
  kinds, columns and indexes are S-241's.
- The rows that waited on `edge` between S-241 and this story are claimed when it runs: a keep_back row of a window that
  has ended meanwhile is deleted without effect, and a release row releases what S-191 kept back meanwhile.
- Interim on `edge` until S-192, S-243 and S-193 merge: an Alert Group kept back is still delivered and its chains
  still run, and nothing is published at the end (S-191 Notes).
- `test/e2e/maintenance_window_timers_test.go` (S-241) asserted that the work rows wait unclaimed; with this story they
  are walked and gone, so its checks change, and its retention check keeps a window whose release row a gone replica
  still leases. `design/db/schema.md` says who claims and walks the rows, with the lock order of a batch.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-34.FR-5 | partial | the start and the end as log events and as lifecycle events of the Alert Groups; the Audit log is S-190's and S-241's |
| C-34.FR-8 | partial | the start, end, close, change and deletion of a window; creation, a move, joins and a rise are S-191's, Attach and Detach S-204's |
| C-34.FR-9 | partial | a new window keeps back Urgent ones, and `urgent_passes` turned on releases them at once; an Urgent Alert Group at its creation and a rise are S-191's |
| C-34.FR-13 | partial | the events at a window's moments with their causes; at an Alert Group's own moments S-191; the messenger effects S-192 and S-243 |
| C-34.FR-16 | partial | every Alert Group the window kept back is decided again on any replica, and a creation around the end is not lost; with S-241, the durable release row, complete; what is published then is S-243's, under FR-17 to FR-19 |
| C-34.FR-22 | partial | the log events and their counts, and the count of the start in `muster_maintenance_kept_back_total`; the metric at creation and moves is S-191's, `muster_maintenance_released_total` S-243's |
| C-34.AC-4 | partial | the Quiet `maintenance_ended` of an early close; "Not posted" is S-243's |
| C-34.AC-9 | partial | the decision at the start and the end with two replicas, each logged once; the times are S-241's, the Root message S-192's, the Thread reply S-243's, the chain S-193's |
| C-34.AC-12 | partial | a new window keeps back Urgent ones, and `urgent_passes` turned on releases them; the rise is S-191's, the Loud publication S-243's |
| C-34.AC-17 | partial | the log events with the window's `public_id` and the count of the start; the count at creation and moves is S-191's, `muster_maintenance_released_total` S-243's |

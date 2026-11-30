---
id: S-241
title: The timer rows of a Maintenance window's start and end, the work rows they leave for its Alert Groups, retention and the cascade of a deleted object (BE)
capability: C-34
kind: be
layer: L2
depends_on: [S-190]
covers: [C-34.FR-1, C-34.FR-3, C-34.FR-5, C-34.FR-16, C-34.AC-2, C-34.AC-9]
files_touched:
  - internal/db/migrations/00NN_maintenance_window_timers.up.sql
  - internal/db/migrations/00NN_maintenance_window_timers.down.sql
  - design/db/schema.md
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - internal/timers/query.sql
  - internal/timers/worker.go
  - internal/timers/worker_test.go
  - internal/maintenance/timers.go
  - internal/maintenance/timers_test.go
  - internal/maintenance/windows.go
  - internal/maintenance/windows_test.go
  - internal/maintenance/query.sql
  - internal/maintenance/maintenance_integration_test.go
  - internal/integrations/integrations.go
  - internal/integrations/integrations_test.go
  - internal/routing/routes.go
  - internal/routing/routes_test.go
  - internal/teams/teams.go
  - internal/teams/teams_test.go
  - internal/leader/tasks.go
  - internal/leader/leader_test.go
  - internal/runtime/runtime.go
  - internal/runtime/runtime_test.go
  - design/prd/l1/defaults.md
  - docs/install/versions.md
  - test/e2e/maintenance_window_timers_test.go
  - test/e2e/maintenancewindows_test.go
acceptance:
  - "[C-34.FR-1, C-34.AC-9] The start and the end of a window are `timers` rows of the kinds `maintenance_window_start` and `maintenance_window_end` with the window in `maintenance_window_id`; `ClaimDueTimers` returns the window with the row, and the timer worker of any replica hands each kind to its handler in `internal/maintenance` as it hands every kind to its own, so with two replicas each fires once, on the business clock, and the development clock moves them (`worker_test.go`, `timers_test.go`, `test/e2e/maintenance_window_timers_test.go` with `E2E_REPLICAS=2`)."
  - "[C-34.FR-1, C-34.FR-3] Creating a window sets its two timer rows, the start of a window opened from now due at once; a change of a planned or active window moves them, closing it with `endMaintenanceWindow` and deleting a planned one remove them, and an ended window has none (`timers_test.go`, `maintenance_integration_test.go`)."
  - "[C-34.FR-16, C-34.AC-9] The start handler inserts, in the timer's transaction and only while the window is active at the business clock, one row `maintenance_window_keep_back` of `open_group_updates` with the window, and the end handler one row `maintenance_window_release` with the cause `window_ended`, each with a `NOTIFY` on `muster_open_group_updates`; with two replicas there is one row of each, and a stale start of a window closed meanwhile inserts none (`timers_test.go`, `maintenance_integration_test.go`, `test/e2e/maintenance_window_timers_test.go` with `E2E_REPLICAS=2`)."
  - "[C-34.FR-16] The end handler, the early close and the cascade's close lock the window's row `FOR UPDATE` and stamp `released_at` under that lock before they insert the release row, in one transaction; a second transaction that holds the row `FOR SHARE` delays the release until it commits (`timers_test.go`, `maintenance_integration_test.go`)."
  - "[C-34.FR-3, C-34.FR-16] Closing an active window early removes its timer rows and inserts a release row with the cause `window_closed`; a change of an active window that can only release, `urgent_passes` turned on, inserts one with the cause `window_changed`; an insert for a window, kind and cause that already has a row waiting inserts nothing, through the unique index `open_group_updates_maintenance_window_key` and `ON CONFLICT DO NOTHING` (`timers_test.go`, `maintenance_integration_test.go`)."
  - "[C-34.FR-3, C-34.FR-5, C-34.AC-2] Deleting an Integration, a Route or a Team closes its active windows, each with a release row of the cause `window_deleted`, and deletes its planned ones, in the transaction of the delete, each recorded in the Audit log with a before/after diff, the actor and the Transport of the delete; an ended window stays (`maintenance_integration_test.go`, `test/e2e/maintenance_window_timers_test.go`)."
  - "[C-34.FR-3] The Leader's task `maintenance_window_retention` deletes in batches the windows that ended longer ago than `retention.audit_log` once their release is done (`released_at` set and no work row waiting), and is safe to run twice (`leader_test.go`, `maintenance_integration_test.go`)."
  - "[C-34.FR-1, C-34.FR-16] The migration replaces `timers_kind_v3_check`, `timers_subject_v3_check` and `open_group_updates_kind_v9_check` with their next versions in the order the stories merge, adds `open_group_updates_cause_check` and `open_group_updates_maintenance_window_scope_check`, and runs up, down and up; the down migration deletes the timers and work rows of the new kinds first (`migrate_test.go`)."
verify: "make ci test-integration e2e-go docs-check"
operator_attention: false
issue: 848
---

# S-241. The timer rows of a Maintenance window's start and end, the work rows they leave for its Alert Groups, retention and the cascade of a deleted object (BE)

## Scope

**IN**

- The timer rows of a window's start and end, which any replica claims with its lease on the business clock, set,
  moved and removed with the window (C-34.FR-1).
- The durable work rows that the start, the end, an early close, a change that can only release and the deletion of
  a window's object leave in `open_group_updates` for the Alert Groups it covers, one per moment, safe to insert twice
  (C-34.FR-16).
- The cascade of a deleted Integration, Route or Team, with its Audit log, and the Leader's pruning of ended windows
  (C-34.FR-3, FR-5).

**OUT**

- The window as an object, its API and the Audit log of what the API does to it: S-190.
- Claiming the work rows and deciding each Alert Group in batches, and the log events `maintenance_window_started` and
  `maintenance_window_ended`: S-242. Which Alert Groups a window keeps back at their own moments: S-191.
- Delivery: S-192 and S-243. Chains, Notification rules, calls, the ack timeout and Reminders: S-193.

## Contracts

- **Schema** (a new migration `00NN_maintenance_window_timers`, expand only; the number is assigned by the orchestrator
  at dispatch; `schema.md` §4.10, §5 and its paragraph "Open Alert Group updates"; each transaction sets
  `SET LOCAL lock_timeout = '5s'`, as `0049` does):
  - `timers`: `kind` gains `maintenance_window_start` and `maintenance_window_end`, and the table gains
    `maintenance_window_id` (FK to `maintenance_windows`, `ON DELETE CASCADE`). The migration replaces
    `timers_kind_vN_check` and `timers_subject_vN_check` (today `timers_kind_v3_check` and `timers_subject_v3_check` of
    `0049`) with the next versions in the order the stories merge — each added `NOT VALID`, validated in a second
    transaction and the old one dropped in a third, as `0047` and `0049` do — the subject of these kinds being the
    window (`alert_group_id`, `storm_id`, `escalation_run_id` and `notification_rule_run_id` null) and
    `maintenance_window_id` null for every other kind. A unique partial index `timers_maintenance_window_key` on
    `(maintenance_window_id, kind)` where `maintenance_window_id` is set keeps one timer per window and kind.
  - `open_group_updates` (the durable work rows of the window's moments): `kind` gains `maintenance_window_keep_back`
    and `maintenance_window_release`; the table gains `maintenance_window_id` (FK to `maintenance_windows`, `ON DELETE
    CASCADE`), `cause text` — null for every other kind and for a keep_back row, one of `window_ended`,
    `window_closed`, `window_changed` and `window_deleted` for a release row, checked by
    `open_group_updates_cause_check` — and `affected_count integer NOT NULL DEFAULT 0`, the Alert Groups its batches
    changed, which S-242 adds to and logs. `open_group_updates_kind_v9_check` (of `0041`) is replaced with the next
    version in the order the stories merge, with every kind present when it merges, and
    `open_group_updates_maintenance_window_scope_check` requires `maintenance_window_id` exactly for the two kinds; both
    are added `NOT VALID`, validated in a second transaction, and the old kind CHECK is dropped in a third, as `0041`
    does. The unique index `open_group_updates_maintenance_window_key` on
    `(maintenance_window_id, kind, coalesce(cause, ''))` where `maintenance_window_id` is set keeps one waiting row
    per window, kind and cause.
  - The down migration deletes the timers and the work rows of the new kinds first, then drops the columns and indexes
    and restores the previous CHECKs.
  - `schema.md` §5 says what each new kind walks, which S-242 implements: a keep_back row the open Alert Groups that the
    window's object covers, a release row the Alert Groups that `alert_group_maintenance_windows` (S-191) lists for the
    window; and §4 says that `maintenance_windows.released_at` is stamped under the window's row lock, in the
    transaction that inserts its release row, and that a window with `released_at` set keeps nothing back any more.
- **Timers** (`internal/timers`, finding M1 of the plan review): in `query.sql`, `ClaimDueTimers … RETURNING` gains
  `t.maintenance_window_id`, so that a claimed row carries its window; in `worker.go`, `Timer` gains
  `MaintenanceWindowID`, the claim fills it, and the worker dispatches the two kinds to their handlers through
  `Handlers`, as it dispatches every kind; `worker_test.go` checks that a claimed window timer carries its window and
  reaches its handler. `schedule.go` is not changed: the window's timer rows are written by
  `internal/maintenance/query.sql`, as `groups` writes its own.
- **Package** (`internal/maintenance`): `timers.go` holds the two handlers (`timers.Handler`), which `internal/runtime`
  registers in the worker's `Handlers`. Each locks the window's row in the timer's transaction and checks it against
  the business clock, so a timer of a window moved or closed meanwhile changes nothing:
  - the start handler, only while the window is active, inserts one `maintenance_window_keep_back` row with a `NOTIFY`
    on `muster_open_group_updates`;
  - the end handler, once the window has ended, inserts one `maintenance_window_release` row with the cause
    `window_ended` and the `NOTIFY`.

  `windows.go` (S-190's create, update, close and delete) sets, moves and removes the timer rows in the transaction of
  the change: creating a window sets both, the start of a window opened from now due at once; a change of a planned
  window moves both, of an active one its end; closing early (`endMaintenanceWindow`) removes them and inserts a release
  row `window_closed`; a change of an active window that can only release, `urgent_passes` turned on, inserts a release
  row `window_changed`; deleting a planned window removes them with the window (`ON DELETE CASCADE`).
- **Release under the window's row lock**: the end handler, the early close and the cascade's close each lock the
  window's row `FOR UPDATE` and, under that lock and in the same transaction, stamp `maintenance_windows.released_at`
  (S-190's column; the close also sets `ends_at` and `closed_at`) before they insert the release row. S-191's `Decide`
  reads the windows that would keep an Alert Group back `FOR SHARE` and counts a window whose `released_at` is set as
  no longer active, so a creation or a move that waited for the lock reads the window as released and is not kept back
  by it, while one that took its lock first commits its `alert_group_maintenance_windows` row before the release row
  exists, and S-242's walk finds it. A change that turns `urgent_passes` on updates the row, which takes the same lock.
- **Safe to run twice** (ADR-0007): every insert of a work row is `INSERT … ON CONFLICT DO NOTHING` against
  `open_group_updates_maintenance_window_key`, so a second row for the same window, kind and cause is not inserted while
  one waits. A release row of another cause is a row of its own: a close or a deletion must release what an earlier
  change left kept back, and each Alert Group records the cause of the row that releases it. Once a row's last batch
  has deleted it, the same moment can insert it again, and S-242 skips an Alert Group already as decided.
- **The rows wait** for a replica that handles their kinds (schema.md §5: a replica claims only the kinds it knows), so
  until S-242 merges nothing claims them; S-242 claims and walks them.
- **Cascade** (moved from S-190; ADR-0016: an interface is declared by its consumer, the same choice as S-190 and S-191,
  so that no import cycle arises): the packages `integrations`, `routing` and `teams` each declare the small interface
  they consume in the transaction of their delete, `WindowCloser` (`CloseOnDelete(ctx, tx, orgID, objectID, actor,
  transport, address)`, with the `dbgen.DBTX` of its own package and the actor, Transport and address of the delete for
  the Audit log), and `internal/runtime` wires `maintenance` into the three through one generic adapter over
  `maintenance.Service.CloseOnDelete`, since the three `dbgen.DBTX` types differ; a nil `WindowCloser` closes nothing.
  `maintenance` imports none of them and holds all the SQL, so the three packages' `query.sql` do not change. In the
  transaction of the delete it closes the object's active windows — under the window's row lock, `ends_at`,
  `closed_at` and `released_at` set to now, the timer rows removed, a release row `window_deleted` inserted — and
  deletes its planned ones, each with an Audit log entry (`maintenance_window.updated` or `maintenance_window.deleted`)
  with a before/after diff and the actor and Transport of the delete; an ended window stays. The objects are deleted softly, so the foreign keys of
  S-190 never act.
- **Leader** (`internal/leader/tasks.go`): a new `Work` function field, `MaintenanceWindowRetention`, and its task
  `maintenance_window_retention` (as `thread_reply_retention`), which deletes in batches the windows that ended longer
  ago than `retention.audit_log` once their release is done (`released_at` set and no work row waiting), so that
  pruning never drops a release that S-242 has not walked; the SQL is in `internal/maintenance/query.sql`,
  `internal/runtime` wires it; it is safe to run twice (ADR-0007).
- **Settings**: `retention.audit_log`, now also the ended windows (`defaults.md`).
- **Log events and metrics**: none here; the log events of the start and the end are S-242's, logged when their work
  rows are done.
- **Documents**: `defaults.md`; `docs/install/versions.md` notes the migration.

## Steps

1. Write the migration and `schema.md`. Check: `make test-integration` runs up, down and up; `migrate_test.go` finds the
   CHECK versions, the two unique indexes and the scope and cause CHECKs.
2. Carry the window in the claim of `timers` and dispatch the two kinds. Check: `worker_test.go`.
3. Write the handlers, the timer rows that `windows.go` sets, moves and removes, and the work rows. Check:
   `timers_test.go` with a manual clock (a stale start, a moved end, a close, `urgent_passes` turned on, an insert
   twice); `maintenance_integration_test.go`.
4. Write the cascade of the three owning domains and wire it. Check: `maintenance_integration_test.go` closes and
   deletes on the delete of a Team, a Route and an Integration; `runtime_test.go`.
5. Add the Leader's pruning and the documents. Check: `leader_test.go`; `make ci test-integration docs-check`.
6. Write `test/e2e/maintenance_window_timers_test.go`. Check: the Verification below with two replicas.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; CLK=localhost:8082/_dev/clock   # A: the admin's token; the Route R and the Team "payments" (TP) as in S-190
WID() { psql "$MUSTER_DB" -Atc "select id from maintenance_windows where public_id = '$1'"; }
P=$(curl -s -H "$A" -X POST $API/maintenance-windows -d "{...the Route R, start now+10 min, end now+20 min...}" | jq -r .id)
psql "$MUSTER_DB" -Atc "select kind from timers where maintenance_window_id = $(WID $P) order by kind"
# maintenance_window_end
# maintenance_window_start
curl -s -X POST $CLK -d '{"advance_seconds": 660}' > /dev/null; sleep 2
psql "$MUSTER_DB" -Atc "select kind, coalesce(cause, '-') from open_group_updates where maintenance_window_id = $(WID $P)"
# maintenance_window_keep_back|-          (one row: no replica claims it until S-242)
curl -s -X POST $CLK -d '{"advance_seconds": 700}' > /dev/null; sleep 2
psql "$MUSTER_DB" -Atc "select kind, coalesce(cause, '-') from open_group_updates where maintenance_window_id = $(WID $P) order by id"
# maintenance_window_keep_back|-
# maintenance_window_release|window_ended
psql "$MUSTER_DB" -Atc "select count(*) from timers where maintenance_window_id = $(WID $P)"                 # 0
# an active window closed early: its timer rows go, a release row window_closed waits
W=$(curl -s -H "$A" -X POST $API/maintenance-windows -d "{...the Team TP, now, +30 min...}" | jq -r .id); sleep 2
curl -s -H "$A" -X POST $API/maintenance-windows/$W/end | jq -r .state                                     # ended
psql "$MUSTER_DB" -Atc "select count(*) from timers where maintenance_window_id = $(WID $W)"                 # 0
psql "$MUSTER_DB" -Atc "select cause from open_group_updates where maintenance_window_id = $(WID $W) and kind = 'maintenance_window_release'"   # window_closed
# deleting a Team closes its active window and deletes its planned one, each in the Audit log
WA=$(curl -s -H "$A" -X POST $API/maintenance-windows -d "{...the Team TQ, now, +30 min...}" | jq -r .id)
WP=$(curl -s -H "$A" -X POST $API/maintenance-windows -d "{...the Team TQ, now+1 hour, +2 hours...}" | jq -r .id)
curl -s -o /dev/null -w '%{http_code}\n' -H "$A" -X DELETE $API/teams/$TQ                                   # 204
curl -s -H "$A" $API/maintenance-windows/$WA | jq -r .state                                                 # ended
curl -s -o /dev/null -w '%{http_code}\n' -H "$A" $API/maintenance-windows/$WP                               # 404
psql "$MUSTER_DB" -Atc "select cause from open_group_updates where maintenance_window_id = $(WID $WA) and kind = 'maintenance_window_release'"  # window_deleted
curl -s -H "$A" "$API/audit-log?limit=5" | jq -c '[.items[].action] | map(select(startswith("maintenance_window")))'
# ["maintenance_window.deleted","maintenance_window.updated", ...]
```

`test/e2e/maintenance_window_timers_test.go` repeats these checks with `E2E_REPLICAS=2` — one keep_back row at the
start and one release row `window_ended` at the end, once each — and adds the delete of a Route and of an Integration
with an active and a planned window, a moved end, `urgent_passes` turned on in an active window (`window_changed`),
and the pruning past `retention.audit_log` with the development clock, calling the API with a Personal access token
made before the advance.

## Open questions

None.

## Notes

- Suggested commit: `feat(maintenance): start and end maintenance windows on any replica and close them with their object`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. The migration number
  is assigned by the orchestrator at dispatch; it replaces `timers_kind_vN_check`, `timers_subject_vN_check` and
  `open_group_updates_kind_vN_check` with the next versions in the order the stories merge.
- Interim on `edge` until S-242: the work rows wait unclaimed, so a window keeps back no Alert Group that was open when
  it started, and nothing is released at its end except what S-191 releases at an Alert Group's own moments; the rows
  are durable, and S-242 claims those still waiting once it runs, a keep_back row whose window has ended meanwhile
  being deleted without effect. Do not open windows on an installation that relies on them until S-242 merges.
- The work rows are the queue of the batches of ADR-0007 that schema.md §5 describes for every change that reaches the
  open Alert Groups, so that the start or the end of a window over many Alert Groups never runs in one transaction and
  never stalls a Snapshot (finding M5, journal D768).

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-34.FR-1 | partial | the timer rows that any replica claims on the business clock; the object and its state are S-190's |
| C-34.FR-3 | partial | the cascade of a deleted object and the retention of ended windows; the rules of the API are S-190's |
| C-34.FR-5 | partial | the Audit log of the cascade; that of the API is S-190's, the start and the end as log events and lifecycle events are S-242's |
| C-34.FR-16 | partial | the durable release row of an end or an early close that any replica claims; deciding each Alert Group again is S-242's |
| C-34.AC-2 | partial | the cascade of a deleted Team, Route or Integration with an active and a planned window; the changes and refusals are S-190's |
| C-34.AC-9 | partial | the start and the end at their times, once each with two replicas, one work row each; the decision and the log events are S-242's, the Root message and Thread reply S-192's and S-243's, the chain S-193's |

---
id: S-204
title: Escalation chains, Notification rules, calls, the ack timeout and Reminders stop on Attach and start over on Detach (BE)
capability: C-37
kind: be
layer: L2
depends_on: [S-203, S-169, S-155, S-157, S-168, S-242, S-193]
covers: [C-37.FR-4, C-37.FR-5, C-37.FR-6, C-37.FR-7, C-37.FR-8, C-37.AC-2, C-37.AC-5, C-37.AC-6, C-37.AC-13, C-34.FR-8, C-34.FR-13, C-32.FR-5, C-17.FR-1]
files_touched:
  - api/openapi.yaml
  - design/db/schema.md
  - internal/escalation/query.sql
  - internal/delivery/enqueue.go
  - internal/delivery/enqueue_test.go
  - internal/delivery/footer_integration_test.go
  - internal/groups/maintenance.go
  - internal/groups/maintenance_test.go
  - internal/groups/assignees.go
  - internal/groups/assignees_test.go
  - internal/groups/pages_test.go
  - internal/groups/list_integration_test.go
  - internal/groups/escalation.go
  - internal/groups/escalation_test.go
  - internal/groups/timers.go
  - internal/groups/timers_test.go
  - internal/groups/attach.go
  - internal/groups/attach_test.go
  - internal/groups/follow.go
  - internal/groups/follow_test.go
  - internal/groups/snooze.go
  - internal/groups/dispatcher.go
  - internal/groups/query.sql
  - internal/groups/move.go
  - internal/groups/updates.go
  - internal/groups/teams.go
  - internal/groups/loudness_test.go
  - internal/groups/groups_integration_test.go
  - internal/escalation/engine.go
  - internal/escalation/engine_test.go
  - internal/escalation/pages.go
  - internal/escalation/pages_test.go
  - internal/escalation/runs.go
  - internal/escalation/calls.go
  - internal/escalation/runs_integration_test.go
  - internal/notificationrules/runs.go
  - internal/webhooks/body.go
  - internal/webhooks/body_test.go
  - internal/gateways/calls.go
  - internal/gateways/query.sql
  - internal/gateways/calls_integration_test.go
  - docs/concepts/escalation-chains.md
  - web/src/components/timeline.tsx
  - web/src/components/timeline.test.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - test/e2e/attach_chains_test.go
acceptance:
  - "[C-37.FR-4, C-37.AC-2] A firing `#1288` with a running chain, attached to a firing `#1287`: its running runs stop, so no later step is recorded, a queued call through a Notification gateway is not made, the runs of Notification rules for its Pages stop, no ack timeout notice comes for it with the clock advanced by an hour, its Assignees stay as the chain left them and it stays not Unclaimed; once `#1287` is acknowledged, the Assignees of `#1288` are cleared with `assignees_changed` (`escalation_test.go`, `engine_test.go`, `pages_test.go`, `runs_integration_test.go`, `calls_integration_test.go`, `test/e2e/attach_chains_test.go`)."
  - "[C-37.FR-4] Attach also ends the Alert Group's own ack timeout, its Reminders and the end of its Snooze, and its count of unanswered Reminders: an acknowledged `#1288` with Reminders running, attached to a firing `#1287`, sends none, and nothing of its own auto-unacknowledges it; the timer rows are removed and no timer of an attached Alert Group fires with the clock advanced (`timers_test.go`, `test/e2e/attach_chains_test.go`)."
  - "[C-37.FR-5] Following never starts the attached Alert Group's own Escalation chains, ack timeout or Reminders, whatever status it takes: Unacknowledge of the main Alert Group makes the attached one firing and starts none of them, and the main Alert Group's own chains and ack timeout run for it (`follow_test.go`, `escalation_test.go`, `test/e2e/attach_chains_test.go`)."
  - "[C-37.FR-8, C-37.AC-6] Detaching `#1290` while `#1287` is acknowledged by Ivan keeps `#1290` acknowledged, and its Reminders start for Ivan from the Detach: the first Reminder comes 4 hours after it on the development clock; detaching a firing Alert Group starts its chains over at their first step, and where none applies its ack timeout starts over; detaching a snoozed one ends its Snooze at the end it kept (`attach_test.go`, `timers_test.go`, `test/e2e/attach_chains_test.go`)."
  - "[C-37.FR-6, C-37.AC-5] An Alert Group that the system detaches when its main Alert Group resolved by itself, and still has firing Alerts, is firing and its chain starts at step 1 and its ack timeout, where no chain applies, starts over (`attach_test.go`, `test/e2e/attach_chains_test.go`)."
  - "[C-32.FR-5] The table-driven test of the points that start, start over and stop the chains has the rows of an attachment: Attach stops, Detach of a firing Alert Group starts over, Detach of an acknowledged or snoozed one starts none, following starts none (`escalation_test.go`)."
  - "[C-34.FR-8, C-34.FR-13, C-37.FR-7, C-37.AC-13] With a Maintenance window on the Route of `#1287` only, `#1288` attached to `#1287` is kept back with it and records a Quiet `maintenance_started` without Mentions naming that window; when the window ends `#1288` is released with `#1287` in the same transaction, Quietly, and starts none of its chains. An Alert Group kept back by a window of its own Route and attached to `#1287` while no window keeps `#1287` back records a Quiet `maintenance_ended` with the cause `attached`; detached while its own window is still active, it is kept back again with `maintenance_started` and starts no chain, ack timeout or Reminder until that window ends; an Alert Group kept back only through its main Alert Group records `maintenance_ended` with the cause `detached` when it is detached (`maintenance_test.go`, `attach_test.go`, `groups_integration_test.go`, `test/e2e/attach_chains_test.go`)."
  - "[C-37.FR-8, C-34.FR-8] An Attach of an Alert Group kept back by a window of its own Route to a main Alert Group kept back by another window records no event and names the main Alert Group's window in `maintenance_windows`; a Detach of a firing, unowned Alert Group that also ends its keeping back starts its chains over at their first step once, with one new `chain_generation`, or its ack timeout once where no chain applies (`maintenance_test.go`, `attach_test.go`, `escalation_test.go`)."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 811
---

# S-204. Escalation chains, Notification rules, calls, the ack timeout and Reminders stop on Attach and start over on Detach (BE)

## Scope

**IN**

- What stops when an Alert Group is attached: its running Escalation chains, the runs of Notification rules for its Pages,
  its waiting calls through Notification gateways, its ack timeout, Reminders, the end of its Snooze and its count of
  unanswered Reminders; and that its Assignees and Unclaimed change only as its status does (C-37.FR-4).
- What starts again on Detach, by the status it keeps: chains or the ack timeout for a firing one, Reminders for an
  acknowledged one, the end of the Snooze for a snoozed one (C-37.FR-8), also for an Alert Group that the system
  detaches (C-37.FR-6).
- The guard that following starts none of these (C-37.FR-5).
- Keeping an attached Alert Group back with its main Alert Group (C-34.FR-8 and FR-13, C-37.FR-7 and FR-8, as revised
  by journal D768): an Attach to a kept-back main Alert Group keeps it back (`maintenance_started`, naming the main
  Alert Group's windows); an Attach of a kept-back Alert Group to a main one that is not kept back releases it
  (`maintenance_ended`, cause `attached`); when the main Alert Group becomes kept back or is released — at S-191's
  moments and in S-242's batches — its attached ones follow in the same transaction under the lock order of
  C-37.FR-3; a Detach decides it again by its own Route, Integrations and Teams as at its creation
  (`maintenance_started`, or `maintenance_ended` with the cause `detached`), and a Detach of a kept-back Alert Group
  starts no chain until the window ends.

**OUT**

- The state, the Commands and their refusals: S-202. Following and the endings on a resolve: S-203.
- The line and the Thread replies in messengers: S-205, which also holds back the line of a kept-back attached Alert
  Group and publishes it at the release. Statistics, the list filter, bulk Attach and webhook events: S-206.
- The rules of Maintenance windows and the window's own moments: S-191 and S-242; the chains of a kept-back Alert Group:
  S-193.
- The pages: S-207. The documentation of the escalation page: this story adds one row to
  `docs/concepts/escalation-chains.md`; the capability's own page is S-208.

## Contracts

- **The predicate** (`internal/groups/escalation.go`, `timers.go`): S-193 made "Maintenance windows keep it back" part
  of the one predicate of the dispatcher's sync, `timerState.chainsRun` and `timerState.ackTimeoutRuns`; this story adds
  "attached to a main Alert Group" to both (`timerState.attached`), so that every path that compares them — the sync of
  the chains, of the ack timeout and `stopChains` — sees an Attach as a stop and a Detach as a return to firing.
  `Group.Escalates` (firing, kept back by no window and attached to no main Alert Group) is the same predicate for the
  packages of Paging, which see a `*groups.Group`.
- **Stopping** (`internal/groups/escalation.go`, `internal/escalation/engine.go`, `pages.go`, `runs.go`, `calls.go`,
  `internal/notificationrules/runs.go`, `internal/gateways/calls.go`, `query.sql`): Attach stops every running run of
  the Alert Group in its transaction as at a start-over (`stopChains`) — the stop command is the existing
  `started_over`, so `escalation_runs.stop_command` needs no new CHECK value — with the entry `attached` as the event
  that stopped them (`ChainStop.EventSeq`), whatever status the Attach takes; `Runs.Stop` stops the runs of Notification
  rules that those runs started with them (`StopForGroup`), so that the stop check of C-30.FR-4 drops the waiting calls
  and a call the chain queued is not sent. The engine's check before each step (`FireStep`) and the action of a rule run
  (`FireRule`, whose `Advance` is told whether the Alert Group is firing) read `Group.Escalates`, so a step or an action
  due at the moment of the Attach is not made, and the stop check of a queued call (`ListCallGroups`) counts an attached
  Alert Group as stopped, so that the call of a run that ran out at its last step is not made either. Its Assignees and
  Unclaimed stay as they are; they change when the status does (S-202, S-203; `clearAssignees` clears them whenever the
  status leaves firing, following included).
- **Timers** (`internal/groups/timers.go`, `snooze.go`): the timer rows of the ack timeout, the Reminders and the end of
  a Snooze of an attached Alert Group are removed by the Attach and not set while it is attached (`syncAckTimeout`
  through the predicate, `syncReminders`, and `syncSnoozeTimer` through `snoozeTimerDeadline`, the end of a Snooze that
  has a timer: none while attached); a timer that fires for an Alert Group found attached does nothing (`ackNotice`
  and `endSnooze` are not due, `FireReminder` returns at once), and the timer worker deletes a fired timer whose
  handler changed nothing, so `internal/timers` is unchanged; the count of unanswered Reminders, `reminders_sent`,
  `last_reminder_at` and `owner_answered_at` are zeroed by the Attach, so that auto-unacknowledge counts nothing from
  before and "Still on it" finds no Reminder waiting.
- **Following** (`follow.go`): the transitions it applies set `noChains` and `follows`, and the predicate is false for
  an attached Alert Group, so that whatever status the attached Alert Group takes it starts no chain, ack timeout or
  Reminder of its own; the main Alert Group's own chains and ack timeout run for it as they do.
- **Detach** (`attach.go`, `follow.go`): a Detach, by a person (`detachFrom`) or by the system (`detachedBySystem`), is
  a point at which the Alert Group becomes firing again when it is firing (ADR-0004, C-17.FR-1, C-32.FR-5): `syncChains`
  starts the chains that apply over at their first step (a new `chain_generation`), and where none applies the ack
  timeout starts over from `route.ack_timeout`; kept acknowledged it sets `acknowledged_at` to the Detach and
  `syncReminders` starts its Reminders for the Owner from it, the first `route.reminders` first interval (4 hours)
  later; kept snoozed it sets the end-of-Snooze timer at the end it kept, or none for a Snooze without an end. Unclaimed
  is evaluated as at any return to firing. Both mark the change (`change.detached`) for the decision of the keeping
  back below. An acknowledged Alert Group that a Detach leaves kept back keeps the schedule of its Reminders from the
  Detach, of which none due while it is kept back is sent (C-34.FR-15).
- **Interplay with C-34** (C-34.FR-8 and FR-13, C-37.FR-7 and FR-8, as revised by journal D768): whether a Maintenance
  window keeps an attached Alert Group back is decided on its main Alert Group only. `internal/groups/maintenance.go`
  answers for an attached Alert Group from its main Alert Group — kept back exactly while it is, by its windows,
  whatever windows cover its own Route, Integrations and Teams — before it ever calls S-191's `KeepBack.Decide`, which
  is asked for the main Alert Group, by its own Alerts, never by those of its attached ones; `internal/maintenance`
  stays unaware of attachments and this story changes none of its files. In `internal/groups/maintenance.go`, as merged
  by S-191 and S-242: `keepBackAfter` decides after the transition of an Attach (`attachTo`, which names the main Alert
  Group in `change.keepBackWith`) from the main Alert Group's state and its windows (`ListKeptBackWindows`), recording
  `maintenance_started` (the main Alert Group's windows, naming its first) in the change or returning the system
  transition `maintenanceEnded` (cause `attached`) to run after it; an Attach of a kept-back Alert Group to a kept-back
  main one changes no state and records no event, but replaces its `alert_group_maintenance_windows` rows with the main
  Alert Group's windows, so that the banner names the window that keeps it back now. At any other moment of its own
  (S-191's: a move, Alerts or a Team that join, a rise to Urgent) an attached Alert Group is not decided. When a main
  Alert Group becomes kept back or is released (`maintenanceStarted`, `maintenanceEnded`), or the windows that keep it
  back change, whether at S-191's moments (`keepBackAfter` and `release`) or in a batch of S-242 (`startWindow` and
  `releaseWindow` of `windowBatch`), the dispatcher applies the same transition to its attached Alert Groups in the same
  transaction (`followKeptBack`), locked after it in the order of C-37.FR-3, with the main Alert Group's windows, the
  window its entry names and its cause, so that `alert_group_maintenance_windows` of an attached Alert Group names its
  main Alert Group's windows. A batch decides no attached Alert Group by its own Route, Integrations or Teams — the
  start of a window on its own Route keeps nothing back — and reads the attached Alert Groups of the main ones it
  changes in one statement (`ListAttachedGroupsOf`, on `alert_groups_attached_to_idx`), locks them after them and takes
  their membership locks up front with the others. Changing only the end of a window refreshes the time on the Root
  messages of the main and attached Alert Groups even when the set of windows stays the same. The batch reads the
  attachments together so that following adds no statement per Alert Group and no lock out
  of order; one listed by the release of a window that its main Alert Group no longer keeps it back by is released with
  the batch, so that the walk ends. A Detach (`change.detached`) decides it again with `KeepBack.Decide`, by its own
  Route, Integrations and Teams, as at its creation, and records `maintenance_started` or `maintenance_ended` (cause
  `detached`). `windowEnded` counts neither cause as the end of a window, so the mark and the Thread reply of a release
  that they caused name no end (C-34.FR-18, FR-19 as revised). While attached, both events are Quiet and
  carry no Mentions, as every event on it (C-37.FR-7, S-203); a Detach records its event on an Alert Group no longer
  attached, so its `maintenance_ended` follows C-34.FR-13 as any other. An Alert Group that is kept back after a
  Detach starts nothing until no window keeps it back, as S-193 says: the two guards are one predicate in
  `escalation.go` and `timers.go`, which S-193 writes, since C-34 comes before C-37 in the maintainer's order (journal
  D768), and this story extends.
- **One start-over on a Detach that releases**: a Detach of a firing Alert Group that nobody owns, which also ends its
  keeping back (cause `detached`), is one point of C-32.FR-5 for C-37.FR-8 and C-34.FR-19 together: `syncChains`
  starts its chains over at their first step once — one new `chain_generation` — or its ack timeout once where no
  chain applies, at the moment of the Detach. The Detach itself leaves it kept back, so it starts nothing; its release
  runs right after it as a system transition of its own (`keepBackAfter` returns it), which starts them. An open
  Alert Group first released on Attach may still have no Root message. On a Detach by a person or by Muster,
  `enqueue.go` reports through `Rendering.Unreached` when it has no Destination or only Broken ones, so its chains
  start without waiting for a Publication that cannot happen (C-32.FR-5, C-37.FR-8). This story owns that rule and
  its tests in groups and delivery. When a Detach keeps it acknowledged or snoozed, check reach again when it
  returns to firing. A Reminder skipped during a window counts neither as a delivery nor as a missed answer to a
  Reminder from before Attach. S-205 sends the messages of the same Detach.
- **Assignees** (C-32.FR-12, C-37.FR-4): an Attach that leaves the Alert Group firing keeps the Assignees. A late
  delivery of the previous run cannot change them while attached or after a restart. The first successful Page of
  people in a new run replaces the previous Assignees of that chain only. A chain deleted while the Page is in
  flight leaves its id in the run's sources so that its runs still match each other after the deletion clears
  their foreign key. This id stays internal and does not restore a link to a deleted chain.
- **Actor** (`dispatcher.go`, `maintenance.go`): every `maintenance_started` is recorded with Muster as its actor through
  the Transport `system` (`entry.BySystem`, set by `maintenanceStarted.apply`), as C-34.FR-13 says of both events,
  whatever change records it: one that an Attach or a Detach by a person, or a person's move of an Alert Group to
  another Route, records in its own change included, which before recorded the person. The Detach records it in its own
  change, not as a transition after it, so that a firing Alert Group that a window of its own keeps back starts no
  chain in between. The actor of that event in outgoing webhooks is also Muster. A release caused by a Team
  joining the main Alert Group names that Team on its attached Alert Groups too.
- **Counts and locks of the walks** (`maintenance.go`, `updates.go`, `teams.go`): `followKeptBack` returns how many
  attached Alert Groups it made kept back or released, which a batch of a window's moment adds to its `affected_count`
  (the lines `maintenance_window_started` and `maintenance_window_ended`), beside the attached ones it releases itself;
  a batch reads the windows of each main Alert Group once (`attachedListed`). The walks that may release a kept-back
  Alert Group at its own moment — a raised Minimum severity (`applyMinimumSeverity`) and the evaluation of the Teams
  (`evaluateTeams`, `evaluateAndRerender`) — read the Alert Groups attached to the kept-back ones among their Alert
  Groups in one statement (`ListAttachedGroupsOf`), lock them after them and share their membership locks up front
  with the others (`shareWithAttached`), so that no dispatch of a walk takes a membership lock below one it holds.
  Each batch and each attempt to move a Route's open Alert Groups (`move.go`) keeps one locked copy per Alert
  Group (`withHeld`). If a main Alert Group and an attached one are in the same batch, the second change keeps
  the result of the first, including its windows and Timeline sequence.
- **Spec** (`api/openapi.yaml`): `MaintenanceEndedCause` gains `attached` and `detached`; the web UI's Timeline
  (`web/src/components/timeline.tsx`) names both causes in English and Russian. The test of every cause of the API
  covers them in both languages and still checks that an unknown cause shows as it is. No migration:
  `timeline_entries.cause` is `text` without a CHECK of its values (migration 0065), and `started_over` is already a
  value of `escalation_runs.stop_command`.
- **Query** (`internal/groups/query.sql`): `ListAttachedGroupsOf` lists the Alert Groups attached to any of a set of
  main Alert Groups, with their main one, for the batches of a window's moments.
- **Documentation**: `docs/concepts/escalation-chains.md` gains the row "An attached Alert Group" in the table of what
  stops the chains, and its list of what stops a run names an Attach; the row links to no page yet, since
  `docs/concepts/attach-and-detach.md` does not exist before S-208, which adds the link with the page (`make docs-check`
  fails on a link to a missing page).
- **Settings**: `route.ack_timeout`, `route.reminders`, `route.auto_unacknowledge`.
- **Log events and metrics**: none new.

## Steps

1. Make the stopping of runs, rules and calls part of the Attach transition and the engine's step check. Check:
   `escalation_test.go`, `engine_test.go`, `pages_test.go`, `runs_integration_test.go`, `calls_integration_test.go`.
2. Remove and refuse the timers of an attached Alert Group. Check: `timers_test.go`.
3. Make following start nothing. Check: `follow_test.go`.
4. Write the three Detach cases and the system detach. Check: `attach_test.go`, `groups_integration_test.go`,
   `runs_integration_test.go`.
5. Keep attached Alert Groups back with their main Alert Group at Attach, Detach and the main Alert Group's changes,
   and add the two causes to the spec. Check: `maintenance_test.go`, `attach_test.go`, `groups_integration_test.go`;
   `make generate-check`.
6. Write `test/e2e/attach_chains_test.go` and the escalation page's row. Check: the Verification below;
   `make docs-check` for the row.

## Verification

```sh
make dev > dev.log 2>&1 &
set -e
API=localhost:8080/api/v1; CLK=localhost:8082/_dev/clock
# A and I are the authorization headers of the Admin and Ivan. AG1287, AG1288 and AG1290 hold public ids.
# Use #1287 on "databases" and #1288 and #1290 on "payments", with a chain that Pages Ivan and waits 5 minutes.
# #1288 (firing, chain step 1 made, a call queued) is attached to #1287 (firing)
curl -fsS -H "$I" -X POST $API/alert-groups/$AG1288/attach --json "{\"main_alert_group_id\":\"$AG1287\"}" > /dev/null
curl -fsS -H "$I" -X POST $API/alert-groups/$AG1290/attach --json "{\"main_alert_group_id\":\"$AG1287\"}" > /dev/null
curl -fsS -H "$A" "$API/alert-groups/$AG1288" | jq -c '{chains: [.escalation_chains[] | .state], unclaimed}'   # {"chains":["stopped"],"unclaimed":false}
curl -fsS -X POST $CLK --json '{"advance_seconds": 3600}' > /dev/null; sleep 3
curl -fsS -H "$A" "$API/alert-groups/$AG1288/timeline?kind=escalation&kind=timers&order=asc" | jq -c '[.items[].event]'   # no step, no ack_timeout after the attach
curl -fsS 127.0.0.1:18094/_fake/notifications | jq 'length'                                        # the calls made before the attach only (the fake bridge)
psql "$MUSTER_DB" -c "select kind from timers where alert_group_id = (select id from alert_groups where number = 1288)"   # no ack_timeout, reminder or snooze_end row
# the main Alert Group is acknowledged: the Assignees of #1288 are cleared
curl -fsS -H "$I" -X POST $API/alert-groups/$AG1287/acknowledge > /dev/null
curl -fsS -H "$A" "$API/alert-groups/$AG1288/timeline?kind=escalation&order=asc" | jq -c '[.items[].event] | last'   # "assignees_changed"
# Unacknowledge of the main Alert Group starts none of #1288's chains
curl -fsS -H "$I" -X POST $API/alert-groups/$AG1287/unacknowledge > /dev/null; sleep 1
curl -fsS -H "$A" "$API/alert-groups/$AG1288" | jq -c '{status, chains: [.escalation_chains[] | .state]}'   # {"status":"firing","chains":["stopped"]}
# Detach while the main one is acknowledged: kept acknowledged, Reminders from the Detach
curl -fsS -H "$I" -X POST $API/alert-groups/$AG1287/acknowledge > /dev/null
curl -fsS -H "$I" -X POST $API/alert-groups/$AG1290/detach | jq -c '{status: .alert_group.status, owner: .alert_group.owner.login}'   # {"status":"acknowledged","owner":"ivan"}
curl -fsS -X POST $CLK --json '{"advance_seconds": 14500}' > /dev/null; sleep 3
curl -fsS -H "$A" "$API/alert-groups/$AG1290/timeline?kind=timers&order=asc" | jq -c '[.items[].event]'        # ["reminder"]  (first, 4 hours after the Detach)
# Detach of a firing Alert Group: the first new Page is at step 1
curl -fsS -H "$I" -X POST $API/alert-groups/$AG1287/unacknowledge > /dev/null
pages() {
  curl -fsS -H "$A" "$API/alert-groups/$AG1288/timeline?kind=escalation&order=asc" |
    jq -c '[.items[] | select(.event=="paged") | .step]'
}
before=$(pages | jq length)
curl -fsS -H "$I" -X POST $API/alert-groups/$AG1288/detach | jq -e '.alert_group.status == "firing"'
# Wait for the worker to record a new Page. Never accept a Page from before the Detach.
for _ in $(seq 1 30); do
  steps=$(pages)
  if printf '%s\n' "$steps" | jq -e --argjson n "$before" 'length > $n' >/dev/null; then break; fi
  sleep 0.2
done
printf '%s\n' "$steps" | jq -e --argjson n "$before" '.[$n] == 1'
```

`test/e2e/attach_chains_test.go` repeats these checks and adds the Notification rule run and the waiting call dropped on
Attach, a Snooze without an end kept through Detach, the system detach starting a chain at step 1, auto-unacknowledge
counting nothing from before an Attach, and a chain with `E2E_REPLICAS=2`.

Keeping back with the main Alert Group (C-37.AC-13): a window on the Route "databases" of `#1287` only, from now for 30
minutes; `#1288` of "payments", firing, is attached to it.

```sh
# RDB and RPAY are the public ids of the two Routes. Use the development clock for both windows.
window() {
  start=$(curl -fsS "$CLK" | jq -r '.now | split(".")[0] | sub("Z$"; "") + "Z"')
  data=$(jq -n --arg id "$1" --arg start "$start" \
    '{object:{type:"route", id:$id}, start:$start, end:($start | fromdateiso8601 + 1800 | todateiso8601)}')
  curl -fsS -H "$A" "$API/maintenance-windows" --json "$data" | jq -er '.id'
}
wait_window() {
  for _ in $(seq 1 60); do
    if curl -fsS -H "$A" "$API/alert-groups/$1" | jq -e --arg id "$2" '
      if $id == "" then .kept_back == false and (.maintenance_windows | length) == 0
      else .kept_back == true and any(.maintenance_windows[]; .id == $id) end' > /dev/null; then
      return 0
    fi
    sleep 0.2
  done
  return 1
}
W=$(window "$RDB")
wait_window "$AG1287" "$W"
curl -fsS -H "$I" -X POST $API/alert-groups/$AG1288/attach --json "{\"main_alert_group_id\":\"$AG1287\"}" > /dev/null
curl -fsS -H "$A" $API/alert-groups/$AG1288 | jq -c '{kept_back, w: ([.maintenance_windows[].id] == ["'$W'"])}'   # {"kept_back":true,"w":true}
curl -fsS -H "$A" "$API/alert-groups/$AG1288/timeline?kind=system&order=asc" | jq -c '[.items[] | {e: .event, l: .loudness, m: .mentions}] | last'
# {"e":"maintenance_started","l":"quiet","m":[]}
curl -fsS -X POST $CLK --json '{"advance_seconds": 1860}' > /dev/null
wait_window "$AG1287" ""
wait_window "$AG1288" ""
curl -fsS -H "$A" $API/alert-groups/$AG1288 | jq -c '{kept_back, chains: [.escalation_chains[] | .state]}'   # {"kept_back":false,"chains":["stopped"]}
curl -fsS -H "$A" "$API/alert-groups/$AG1288/timeline?kind=system&order=asc" | jq -c '[.items[] | {e: .event, c: .cause, l: .loudness}] | last'
# {"e":"maintenance_ended","c":"window_ended","l":"quiet"}
# a window on "payments" only: attached, #1288 stays released; detached, it is kept back by its own Route's window;
# attached again to #1287, which no window keeps back, it is released with the cause attached
P=$(window "$RPAY")
wait_window "$AG1290" "$P"
curl -fsS -H "$A" $API/alert-groups/$AG1288 | jq -r .kept_back                                     # false
curl -fsS -H "$I" -X POST $API/alert-groups/$AG1288/detach > /dev/null
curl -fsS -H "$A" "$API/alert-groups/$AG1288/timeline?kind=system&order=asc" | jq -c '[.items[] | .event] | last'          # "maintenance_started" (its own window)
curl -fsS -H "$I" -X POST $API/alert-groups/$AG1288/attach --json "{\"main_alert_group_id\":\"$AG1287\"}" > /dev/null
curl -fsS -H "$A" "$API/alert-groups/$AG1288/timeline?kind=system&order=asc" | jq -c '[.items[] | {e: .event, c: .cause}] | last'
# {"e":"maintenance_ended","c":"attached"}
```

## Open questions

None.

## Notes

- Suggested commit: `feat(groups): stop the chains and timers of an attached alert group and start them over on detach`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. No migration: the stop
  command `started_over` already exists.
- The chain page's "How it went" shows a run stopped by an Attach as stopped at the `attached` entry, with the existing
  rendering of `started_over`; S-207 adds nothing for it.
- The causes `attached` and `detached` need no migration (S-191). Their Timeline texts come with the API change
  so that every known cause has a translation as soon as it appears. S-207 adds the links to the other Alert Groups.
- Placed after S-242 and S-193, in the maintainer's order C-36, C-34, C-37 (journal D768), so that the batches of a
  window's moments and the predicate of the chains exist when attached Alert Groups take their main one's keeping back.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-37.FR-4 | partial | the chains, ack timeout, Reminders and the end of a Snooze; the status taken, the Assignees and Unclaimed are completed by S-202 |
| C-37.FR-5 | partial | the chains, ack timeout and Reminders never start by following; the status itself is completed by S-203 |
| C-37.FR-6 | partial | the chain and the ack timeout of an Alert Group that the system detaches; the endings themselves are S-203's |
| C-37.FR-7 | partial | revised for L2 (journal D768): kept back exactly while its main Alert Group is, Quietly, and starting nothing of its own when released; the status, the loudness and the independence of the main Alert Group are completed by S-203, the messengers by S-205 |
| C-37.FR-8 | partial | chains, ack timeout and Reminders starting over — once on a Detach that also ends the keeping back — and whether a window keeps it back decided again on Detach (journal D768); what Detach keeps is completed by S-202, the messages of a releasing Detach by S-205 |
| C-17.FR-1 | partial | revised for L2: the ack timeout and chains stop on Attach and start over on Detach; the first chain stops it (S-169), new Alerts that remove an acknowledgement start them over (S-199) |
| C-32.FR-5 | partial | the rows of an attachment in the table of the points that start, start over and stop chains; the Maintenance-window rows are S-193's, the removal's S-199's |
| C-37.AC-2 | full | |
| C-37.AC-5 | partial | the chain at step 1 after a system detach; the statuses and the Root message are S-203 and S-205 |
| C-37.AC-6 | partial | Ivan keeps the Alert Group and the first Reminder comes 4 hours after the Detach; the Root message edited back is S-205 |
| C-37.AC-13 | partial | kept back with the main Alert Group, the Quiet events, the causes `attached` and `detached` and no chain; the line not published and no Thread reply at the end are S-205's |
| C-34.FR-8 | partial | revised for L2 (journal D768): an attached Alert Group kept back exactly while its main Alert Group is, at Attach, Detach and the main Alert Group's changes; the rest is S-191's and S-242's |
| C-34.FR-13 | partial | revised for L2 (journal D768): the events of an attached Alert Group, Quiet while attached, and the causes `attached` and `detached`; the rest is S-191's, S-242's, S-192's, S-243's and S-195's |

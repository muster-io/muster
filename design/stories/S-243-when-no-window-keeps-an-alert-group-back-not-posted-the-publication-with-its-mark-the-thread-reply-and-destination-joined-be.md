---
id: S-243
title: "When no window keeps an Alert Group back any more: Not posted, the publication with its mark, the Thread reply of the end and destination_joined (BE)"
capability: C-34
kind: be
layer: L2
depends_on: [S-192, S-242]
covers: [C-34.FR-13, C-34.FR-17, C-34.FR-18, C-34.FR-19, C-34.FR-22, C-34.AC-4, C-34.AC-5, C-34.AC-9, C-34.AC-12, C-34.AC-13, C-34.AC-17, C-26.FR-5, C-11.FR-6]
files_touched:
  - api/openapi.yaml
  - internal/db/migrations/0067_deliveries_maintenance_release.up.sql
  - internal/db/migrations/0067_deliveries_maintenance_release.down.sql
  - design/db/schema.md
  - docs/install/versions.md
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - design/prd/l1/reference.md
  - design/prd/l2/C-34-maintenance-windows.md
  - internal/api/alertgroups.go
  - internal/delivery/delivery.go
  - internal/delivery/enqueue.go
  - internal/delivery/enqueue_test.go
  - internal/delivery/publication.go
  - internal/delivery/publication_test.go
  - internal/delivery/storm.go
  - internal/delivery/storm_test.go
  - internal/delivery/membership.go
  - internal/delivery/membership_test.go
  - internal/delivery/threads_test.go
  - internal/delivery/render.go
  - internal/delivery/worker.go
  - internal/delivery/worker_test.go
  - internal/delivery/query.sql
  - internal/delivery/maintenance_integration_test.go
  - internal/delivery/live_test.go
  - internal/groups/dispatcher.go
  - internal/groups/dispatcher_test.go
  - internal/groups/query.sql
  - internal/groups/maintenance.go
  - internal/groups/maintenance_test.go
  - internal/messages/query.sql
  - internal/messages/texts/en.json
  - internal/messages/texts/ru.json
  - internal/messages/render.go
  - internal/messages/render_test.go
  - internal/messages/replies.go
  - internal/messages/default_test.go
  - internal/messages/layout_test.go
  - internal/metrics/catalogue.go
  - internal/metrics/metrics_test.go
  - test/e2e/maintenance_release_test.go
  - test/e2e/maintenance_delivery_test.go
  - test/load/l2.go
acceptance:
  - "[C-34.FR-17, C-34.AC-4] An Alert Group that stops being kept back after it resolved is not published: the delivery state of each Destination where it was never published reads `withheld` with the `withheld_reason` `resolved_in_maintenance` in `listAlertGroupDeliveries`, the Root messages it had before the window get their final update, and `muster_maintenance_released_total{outcome=\"resolved\"}` counts it (`publication_test.go`, `maintenance_test.go`, `maintenance_integration_test.go`)."
  - "[C-34.FR-13, C-34.FR-18, C-34.AC-5] An open Alert Group that stops being kept back and was never published is published in every Destination it reaches now, with the mark \"Published after a Maintenance window that ended at {time}\", in the rendered text and in the bridge `layout`: Loudly, with the Mentions of the entries for `new_alert_group`, when firing and nobody owns it, Quietly in its status when acknowledged or snoozed, without a `destination_joined` of its own; its first Publication starts its ack timeout and chains as C-17.FR-1 and C-32.FR-5 say (`publication_test.go`, `render_test.go`, `layout_test.go`, `test/e2e/maintenance_release_test.go`)."
  - "[C-34.FR-18, C-34.AC-5, C-11.FR-6] More Alert Groups than `route.storm_threshold` stopping at once are published each on its own through the limiters, Urgent first, and no Storm summary is posted, since a release never starts a Storm; an Alert Group created kept back counts toward no Storm even once released, so a new Alert Group right after the end counts without them; a Storm of the Route still active holds those that are not Urgent (`storm_test.go`, `maintenance_integration_test.go`)."
  - "[C-34.FR-13, C-34.FR-19, C-34.AC-9, C-34.AC-12] An open Alert Group published before the window has its Root messages brought to their current state with the mark removed; where it is firing and nobody owns it one Loud Thread reply \"The Maintenance window ended: still firing, {N} alerts\" is sent in each of its Destinations and the lifecycle events recorded meanwhile are not sent one by one; one released because it became Urgent is published at once, Loudly (`threads_test.go`, `maintenance_integration_test.go`, `test/e2e/maintenance_release_test.go`)."
  - "[C-34.FR-18, C-34.FR-19] A release whose cause is not a window's end says no window ended: an Alert Group never published that becomes Urgent under a window with `urgent_passes`, or that `urgent_passes` turned on in an active window releases (`window_changed`), is published with the mark \"Published after a Maintenance window\", and one published before the window that a joined Team releases while it is firing and nobody owns it gets the Thread reply \"No longer kept back by a Maintenance window: still firing, {N} alerts\", in English and in Russian (`render_test.go`, `threads_test.go`, `default_test.go`, `maintenance_test.go`, `test/e2e/maintenance_release_test.go`)."
  - "[C-34.FR-19, C-34.AC-13, C-26.FR-5] A Destination reached meanwhile by a rise in Severity level or a joined Team records `destination_joined` at the end — Loudly with the Mentions of `new_alert_group` if firing, Quietly if acknowledged or snoozed — for an Alert Group published before the window, and is part of the first Publication, with no `destination_joined`, for one never published; one that a change of configuration adds meanwhile — a Route entry, a changed Minimum severity, a saved Team — gets its Quiet Publication at the end, with no `destination_joined` and no Thread reply of the end (`membership_test.go`, `maintenance_integration_test.go`)."
  - "[C-34.FR-17, C-34.FR-18, C-34.FR-19] The release works the same whatever released the Alert Group — the end, the early close or the deletion of a window in S-242's batches, a rise to Urgent, a joining Team or a move at S-191's moments — since delivery decides it from the `groups.Rendering` of `maintenance_ended` (`maintenance_test.go`, `enqueue_test.go`)."
  - "[NFR-2] On one host, `make load-test` with `LOAD_TEST_FLAGS='-scenario l2 -maintenance-teams 20'` and with `LOAD_TEST_FLAGS='-scenario l2'` against the same `muster dev` built from this branch, interleaved ABBA with at least 3 runs per arm: P-44 (ingestion's 99th percentile at most 1 s) holds in every run, NFR-2 (delivery's 95th percentile at most 5 s), for the Alert Groups that no window kept back, passes in at least as many runs with the flag as without it, and the time from the close of the windows to the last Publication of a released Alert Group is reported, with no bound; the pull request carries the table of runs. A release by a window's moment adds no observation to `muster_delivery_latency_seconds`, and one by a Snapshot is observed from that Snapshot (`enqueue_test.go`, `maintenance_integration_test.go`)."
  - "[C-34.FR-22, C-34.AC-17] `muster_maintenance_released_total{route,outcome}` counts the Alert Groups by `published`, `updated` and `resolved`, and its row moves from \"Metrics added in L2\" into the metrics catalogue of reference.md that `TestCatalogueConstructed` checks (`metrics_test.go`)."
verify: "make ci test-integration e2e-go docs-check"
operator_attention: false
issue: 850
---

# S-243. When no window keeps an Alert Group back any more: Not posted, the publication with its mark, the Thread reply of the end and destination_joined (BE)

## Scope

**IN**

- The release of an Alert Group that stops being kept back, whatever released it: resolved meanwhile is "Not posted",
  never published (C-34.FR-17); never published and open is published with the mark "Published after a Maintenance
  window that ended at {time}", gradually through the limiters, Urgent first, with no Storm of its own (C-34.FR-18);
  published before gets its Root messages brought to date with one Loud Thread reply "The Maintenance window ended:
  still firing, {N} alerts", and a Destination reached meanwhile records `destination_joined` (C-34.FR-19).
- `withheld_reason` of a delivery, `muster_maintenance_released_total`, and the built-in texts of the mark and the
  Thread reply, in English and Russian.

**OUT**

- The state, rules and events: S-191 and S-242. Holding delivery while kept back, the mark "In a Maintenance window
  until {time}", Storms while kept back and events mode: S-192.
- The chains and the ack timeout that start or start over at the release: S-193 (this story only starts them at the
  first Publication through the existing `MarkPublished`).
- An attached Alert Group, kept back with its main Alert Group, gets no Thread reply of its own at the end and its line
  is published Quietly (C-37.FR-7 as revised, journal D768): S-205.
- The pages that show `withheld_reason` and the Timeline: S-195.

## Contracts

- **Spec**: `AlertGroupDelivery` (read through `listAlertGroupDeliveries`, `GET /alert-groups/{id}/deliveries`, not
  through `getAlertGroup`) gains `withheld_reason` (a nullable enum `WithheldReason`, whose only value is
  `resolved_in_maintenance`, "Not posted: resolved during a Maintenance window" in the UI; null for every other
  delivery, a Storm's and a Broken Destination's withheld ones included).
- **Schema** (a new migration `0067_deliveries_maintenance_release`, expand only; the number was assigned by the
  orchestrator at dispatch; `schema.md`): the mark's time comes from the window, so the migration adds
  `deliveries.published_after_maintenance_at timestamptz` (the end that released it, for the mark on its Root message;
  cleared by a rejoin that publishes the delivery afresh, `RejoinDelivery`) and `deliveries.withheld_reason text` with
  `deliveries_withheld_reason_check CHECK (withheld_reason IN ('resolved_in_maintenance'))` (null passes; the reason
  is cleared when a delivery comes back from `withheld`), and `alert_groups.created_kept_back boolean NOT NULL DEFAULT
  false` (a constant default, a change of the catalog only, added in the first transaction under its `lock_timeout`,
  before `deliveries`, the order in which the dispatcher locks their rows): set by `internal/groups` when windows keep
  an Alert Group back at its creation and never cleared, so that the Storm count of the last minute
  (`CountRecentGroups`) and the calm of a Storm (`GetStormRankTime`) leave it out even once released (C-34.FR-12,
  C-11.FR-6: a release never starts a Storm); the down migration drops it. The `thread_replies` event CHECK `thread_replies_event_v2_check` (of `0049`) gains `maintenance_ended`, the event of the
  Loud Thread reply of the end, so the migration replaces it with the next version in the order the stories merge,
  added `NOT VALID`, validated in a second transaction and the old one dropped in a third, with every value present when
  it merges. The down migration deletes the Thread replies of `maintenance_ended` first.
- **Release** (`internal/groups/maintenance.go`, S-191's transitions): `MaintenanceEnded` hands delivery a
  `groups.Rendering` with `Released` (`groups.Release`: the cause, the window's end, whether it resolved, whether it was
  ever published, whether its `maintenance_ended` is Loud), whether S-191's moments or S-242's batches record it; the
  decision of FR-17 to FR-19 is made in `Enqueue` from that, in the dispatcher's transaction. The window's end is its
  `ends_at` for `window_ended`, `window_closed` and `window_deleted` (a close or a deletion sets it to the close time,
  and a batch that runs late still names it), nil for any other cause — `window_changed` included, since a change that
  turns `urgent_passes` on leaves the window running; the transition counts `muster_maintenance_released_total`, and
  the creation that windows keep back sets `created_kept_back` in the save of its change (`SaveGroup` of
  `internal/groups/query.sql`). The dispatcher
  (`dispatcher.go`) records at the release, in the same change, the `destination_joined` that S-192 held back for an
  Alert Group published before: a release counts as a rise for `joinDestinations`, so each Destination its reach has
  without a Root message joins (C-26.FR-5). `withheld_reason` is read for `listAlertGroupDeliveries` by delivery's
  `States` (`delivery.go`, `ListGroupDeliveries` of `query.sql`) and written by `internal/api/alertgroups.go`, not by
  `internal/groups`, which does not read deliveries.
- **Delivery** (`internal/delivery`): `publication.go` releases the deliveries that S-192 held (`held_by_maintenance`
  cleared and `next_attempt_at`, `'infinity'` while held, set to the business clock's now, by one statement on every
  delivery of the Alert Group after the locks `Enqueue` takes, as the `held_by_maintenance` rule of `schema.md` says),
  settles the resolved ones as `withheld` with the reason and gives the final update to the Root messages they
  had, and makes the first Publication of one never published of those never published whose Publication never
  started (`ReleaseMaintenance`: a Publication in flight when the window started keeps its loudness and gets no mark,
  as its Root message may already be posted), and gives each held delivery, and each it publishes, the receipt of
  the Snapshot behind the release as `desired_received_at` — none for a window's moment, a timer or a person's change
  (`groups.Rendering.ReceivedAt`) — so that `muster_delivery_latency_seconds` (NFR-2) never counts the window: a
  release by a window's end, close, change or deletion is not observed, one by a Snapshot (a rise to Urgent, a joined
  Team or Integration) is observed from that Snapshot; the queries that make a delivery pending again (`SetDesired`,
  `RejoinDelivery`, and `RecordDelivered` of `outcomes.go`) clear the reason when a delivery comes back from
  `withheld`; Publications that follow go through
  the existing limiters and `urgent` ordering of C-11.FR-3, and a release never calls `joinStorm` (`storm.go`), while a
  Storm of the Route still active holds those that are not Urgent, and `CountRecentGroups` and `GetStormRankTime` of
  `query.sql` leave out the Alert Groups created kept back; `enqueue.go` queues the one Loud Thread reply of the
  end (the row `maintenance_ended`/firing of its table, a reply only for an Alert Group published before, and only in
  a Destination where it has a Root message), which
  `threads.go` sends as any reply; `enqueue.go`'s `withJoined` publishes the `destination_joined` the dispatcher
  recorded at the end. A Destination that a change of configuration adds while an Alert Group published before is
  kept back — a Route entry (`membership.go`), a changed Minimum severity or a saved Team (`heldBack` of
  `enqueue.go`, which S-192 made add no Destination at all) — gets its Quiet Publication held by the windows
  (`held_by_maintenance`, Quiet `publication_loud`, due at `'infinity'`), which the dispatcher counts as a delivery
  (`ListReachEntries`), so that the release records no `destination_joined` there and publishes it Quietly
  (C-26.FR-5, FR-6); a rise or a Team that joins by its Alerts still adds no delivery, and its Destination joins at the
  end (C-34.FR-19). `render.go` no longer passes the mark of S-192 to an Alert Group that is not kept back, and the
  mark of the release, `published_after_maintenance_at` (`'-infinity'` for the mark without a time), is added by the
  worker (`worker.go`, `releasedMark` of `publication.go`) to every call of the delivery, its Publication and its edits,
  from the leased row, as the notes of a late or republished Root message are, so that no rendering reads it and it
  stays on later edits.
- **Messages** (`internal/messages/texts/en.json` and `ru.json`, the built-in texts, both languages): the mark
  "Published after a Maintenance window that ended at {time}" as a `notice.*` key rendered like the existing notes
  (`render.go`, tested in `render_test.go` and `default_test.go`), and the Thread reply "The Maintenance window ended:
  still firing, {N} alerts" as a `reply.*` key built in `replies.go`, with {N} the Alerts firing when it is sent and the
  cause read with its entry (`GetReplyEntry` of `internal/messages/query.sql`); the time variants are only for
  `window_ended`, `window_closed` and `window_deleted`. For a release whose cause is not a window's end (`urgent`,
  `team_joined`, `integration_joined` — accepted by the maintainer, journal D775 — `moved`, and `window_changed`, a
  change that turns `urgent_passes` on and leaves its window running; `attached` and `detached` arrive with S-205), the
  mark "Published after a Maintenance window" and the reply "No longer kept back by a Maintenance window: still
  firing, {N} alerts" (C-34.FR-18, FR-19; Open question 3), each its own key; the time is in the Destination's or the
  Organization's time zone as other times of a Root message.
  The mark is part of the `layout` a bridge receives (`layout.go` lays out the notices of the message of each call,
  C-29.FR-8, so it needs no change; tested in `layout_test.go`), as S-192's is.
- **Load test** (`test/load/l2.go`; finding M5, journal D768): the flag `-maintenance-teams` of S-242 reports, after
  its wait for the release rows, the time from the close of the windows to the last Publication of a released Alert
  Group — the latest `deliveries.published_at` of the Alert Groups that the windows kept back, read through the
  database connection of `l2.go` once their deliveries are settled — with no bound.
- **Metrics** (`internal/metrics/catalogue.go`): `muster_maintenance_released_total{route,outcome}`; the reference pages
  regenerate. Finding L1 of the plan review: the story that registers it moves its row from "Metrics added in L2" of
  `design/prd/l1/reference.md` into the metrics catalogue, which `internal/metrics/metrics_test.go` checks, so the row
  is in the catalogue when the metric is in the registry.
- **The end-to-end test of S-192** (`test/e2e/maintenance_delivery_test.go`): its interim check that the Alert Group
  created during the window stays unposted after the window is closed early ("waits for the release of S-243") becomes
  the check that it is published then with the mark of the close.
- **Settings**: `route.storm_threshold`, `route.ack_timeout`, the limiters of the Connections.
- **Live updates**: the `HintEvent` of S-191 triggers the page refresh; nothing new.

## Steps

1. Write the migration and `schema.md`. Check: `make test-integration` runs up, down and up.
2. The release: Not posted, the held deliveries released and published with the mark through the limiters, the Thread
   reply, `destination_joined`. Check: `publication_test.go`, `outcomes_test.go`, `threads_test.go`,
   `membership_test.go`, `maintenance_integration_test.go` with more Alert Groups than the Storm threshold.
3. Texts, the spec field, the metric and its row of reference.md. Check: `render_test.go`, `layout_test.go`,
   `metrics_test.go`; `make generate-check`.
4. Write `test/e2e/maintenance_release_test.go`. Check: the Verification below; `make docs-check`.
5. Report the time from the close to the last Publication of a released Alert Group in the flag `-maintenance-teams`
   of S-242, and run the flagged load test on one host, ABBA against the run without the flag. Check: the table of runs
   meets the statement `[NFR-2]`; it goes into the pull request.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; FAM=127.0.0.1:18065/_fake; CLK=localhost:8082/_dev/clock
# a window on the Route R, now +30 min; an Alert Group G1 of R created during it, still firing at the end
curl -s -X POST $CLK -d '{"advance_seconds": 1860}' > /dev/null; sleep 2
curl -s $FAM/requests | jq -r '.[-1].body' | grep -c 'Published after a Maintenance window that ended at'   # 1
curl -s -H "$A" "$API/alert-groups/$G1/timeline?kind=system" | jq -c '[.items[] | {e: .event, l: .loudness}] | last'
# {"e":"maintenance_ended","l":"loud"}  (the Mentions of the entries for new_alert_group are in the post)
# G2 resolved during the window: never posted
curl -s -H "$A" $API/alert-groups/$G2/deliveries | jq -c '[.items[] | {state, withheld_reason}]'   # [{"state":"withheld","withheld_reason":"resolved_in_maintenance"}]
curl -s localhost:8082/metrics | grep 'muster_maintenance_released_total'   # outcome="published" 1, outcome="resolved" 1
# G3, published before the window: at the end its Root message loses the mark and one Loud Thread reply is posted
curl -s $FAM/requests | jq -r '.[] | select(.path | test("posts")) | .body' | grep -c 'The Maintenance window ended: still firing, 2 alerts'   # 1
# Storm: more groups than route.storm_threshold released at once -> no summary
curl -s $FAM/requests | jq '[.[] | select(.body | tostring | test("Storm"))] | length'   # 0
```

`test/e2e/maintenance_release_test.go` repeats these checks and adds: an acknowledged Alert Group published Quietly in
its status, a window closed early, a rise in Severity level during the window for an Alert Group never published and
one published before (C-34.AC-13), the release by `urgent_passes`, the mark in the `layout` of the fake bridge, and the
Telegram and Slack fakes.

The load test (NFR-2): on one host, `make load-test` with `LOAD_TEST_FLAGS='-scenario l2 -maintenance-teams 20'` and
with `LOAD_TEST_FLAGS='-scenario l2'`, against the same `make dev` built from this branch, now that S-192 holds and this
story releases the kept-back Alert Groups, interleaved ABBA with at least 3 runs per arm. The pull request carries the
table of runs — for each, the arm, ingestion's 99th percentile, delivery's 95th percentile for the Alert Groups that
no window kept back and, with the flag, the time from the close to the last Publication of a released Alert Group,
which has no bound and is reported.

## Open questions

1. **The mark's time on a Root message (settled).** The mark says "ended at {time}"; for an early close that is the
   close time. Settled by C-34.FR-3, under which closing early sets the end to now: the contract takes the window's
   `ends_at` after the close; no PRD change.
2. **Columns and the spec field (settled).** `deliveries.published_after_maintenance_at` and
   `deliveries.withheld_reason` with its value `resolved_in_maintenance`, and the field `withheld_reason` of
   `AlertGroupDelivery` (the existing schema has no reason of the `withheld` state at all), are named here, since the
   PRD names none; S-195 reads them.
   Settled by the maintainer (journal D764): the names of the 0.2.x stories are accepted.
3. **The texts of a release that is not a window's end (settled).** For a release with the cause `urgent`,
   `team_joined`, `moved`, `attached` or `detached`, no window ended, so "Published after a Maintenance window that
   ended at {time}" and "The Maintenance window ended: still firing, {N} alerts" would be false. Settled by the
   maintainer (journal D768): for those causes the mark reads "Published after a Maintenance window", without a time,
   and the Thread reply "No longer kept back by a Maintenance window: still firing, {N} alerts"; C-34.FR-18, C-34.FR-19
   and reference.md carry the texts.
   The same texts apply to `integration_joined` (journal D775) and to `window_changed`, which leaves its window running
   (the pull request proposes dropping "change" from the window-end wording of C-34.FR-18, FR-19 and reference.md);
   `attached` and `detached` arrive with S-205.

## Notes

- Suggested commit: `feat(delivery): publish alert groups with a mark when no maintenance window keeps them back`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. The migration number is
  assigned by the orchestrator at dispatch; it replaces `thread_replies_event_v2_check` with the next version in the
  order the stories merge (it gains `maintenance_ended`) and adds `deliveries_withheld_reason_check`.
- Interim on `edge` until S-193: the chains of an Alert Group released at the end start at its first Publication, but
  those of one published before the window still run while it is kept back and do not start over at the end.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-34.FR-13 | partial | the messenger effects of `maintenance_ended` at the release, Loud or Quiet; the events are S-191's and S-242's, the update of `maintenance_started` S-192's, the texts S-195's |
| C-34.FR-17 | partial | the rule and the reason `withheld_reason`; the delivery state's text in the UI is completed by S-195 |
| C-34.FR-18 | partial | the publication with the mark; the chains that start at it are S-193 |
| C-34.FR-19 | partial | the Thread reply and `destination_joined`; the chains starting over are S-193 |
| C-34.FR-22 | partial | `muster_maintenance_released_total` |
| C-34.AC-4 | partial | "Not posted" and the final update; the Quiet `maintenance_ended` is S-242's |
| C-34.AC-5 | partial | the publications and the Storm; the chain and the ack timeout notice are S-193 |
| C-34.AC-9 | partial | the Thread reply of the end; the decision is S-242's, the mark S-192's, the chain S-193's |
| C-34.AC-12 | partial | the Loud publication; the release and its event are S-191's and S-242's |
| C-34.AC-13 | full | |
| C-34.AC-17 | partial | `muster_maintenance_released_total`; `muster_maintenance_kept_back_total` and the log events are S-191's and S-242's |
| C-26.FR-5 | partial | `destination_joined` recorded at the end of a Maintenance window, and the Quiet Publication without it of a Destination a change of configuration added meanwhile; its waiting is S-192's |
| C-11.FR-6 | partial | revised for L2: the end of a window starts no Storm, and a Storm still active holds what is not Urgent, and one created kept back counts toward none once released; a kept-back Alert Group counting toward none is S-192's |

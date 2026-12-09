---
id: S-192
title: Nothing new delivered for a kept-back Alert Group, the mark on its Root messages, Storms and events-mode webhooks (BE)
capability: C-34
kind: be
layer: L2
depends_on: [S-191, S-242, S-121, S-140, S-169, S-155]
covers: [C-34.FR-10, C-34.FR-11, C-34.FR-12, C-34.FR-13, C-34.FR-21, C-34.AC-3, C-34.AC-9, C-34.AC-11, C-34.AC-14, C-26.FR-5, C-09.FR-22, C-11.FR-6, C-17.FR-1]
files_touched:
  - api/openapi.yaml
  - internal/db/migrations/0066_deliveries_held_by_maintenance.up.sql
  - internal/db/migrations/0066_deliveries_held_by_maintenance.down.sql
  - design/db/schema.md
  - docs/install/versions.md
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - internal/delivery/delivery.go
  - internal/delivery/enqueue.go
  - internal/delivery/enqueue_test.go
  - internal/delivery/refresh.go
  - internal/delivery/rerender.go
  - internal/delivery/rerender_test.go
  - internal/delivery/storm.go
  - internal/delivery/storm_test.go
  - internal/delivery/worker.go
  - internal/delivery/worker_test.go
  - internal/delivery/membership.go
  - internal/delivery/membership_test.go
  - internal/delivery/render.go
  - internal/delivery/render_test.go
  - internal/delivery/webhookevents.go
  - internal/delivery/webhookevents_test.go
  - internal/delivery/query.sql
  - internal/delivery/maintenance_integration_test.go
  - internal/systemstatus/query.sql
  - internal/groups/dispatcher.go
  - internal/groups/events_test.go
  - internal/messages/texts/en.json
  - internal/messages/texts/ru.json
  - internal/messages/render.go
  - internal/messages/render_test.go
  - internal/messages/layout_test.go
  - internal/messages/default_test.go
  - internal/messages/query.sql
  - internal/messages/preview.go
  - internal/messages/preview_test.go
  - internal/messages/default.go
  - internal/messages/destinationtest_test.go
  - internal/webhooks/body.go
  - internal/webhooks/body_test.go
  - docs/outgoing-webhooks/events.md
  - test/e2e/maintenance_delivery_test.go
  - design/stories/S-243-when-no-window-keeps-an-alert-group-back-not-posted-the-publication-with-its-mark-the-thread-reply-and-destination-joined-be.md
acceptance:
  - "[C-34.FR-11, C-34.AC-3, C-26.FR-5, C-09.FR-22] While an Alert Group is kept back no Root message is published and no Thread reply is sent — new Alerts, Reopens, the end of a Snooze, a rise to Urgent, ack timeout notices, Reminders, Pages and the replies of a resolution by the system — so the fake Mattermost, Telegram, Slack and bridge servers receive nothing for it and nobody is mentioned; a reply due while kept back is dropped, not delayed; `destination_joined` waits for the end of the window; the Destination test, Destination checks and the direct messages of Account links go on (`enqueue_test.go`, `worker_test.go`, `membership_test.go`, `test/e2e/maintenance_delivery_test.go`)."
  - "[C-34.FR-11] The creation of a kept-back Alert Group records its deliveries `pending` with `held_by_maintenance`, which the queue index of due deliveries skips, so that only the release of S-243 lets them go (`enqueue_test.go`, `maintenance_integration_test.go`)."
  - "[C-34.FR-11, C-34.FR-13, C-34.AC-9, C-34.AC-11] The Root messages an Alert Group already has are still edited, Quietly, and show \"In a Maintenance window until {time}\" while it is kept back — the Root message update of `maintenance_started`, whether at its creation's moments or at a window's start, after which the Alerts that join it get no Thread reply —, and the `layout` a bridge receives carries the mark; the time follows the windows — an extended end, a window that starts or is closed early among those that keep it back edit the Root message once, Quietly, to the end the mark names then (S-242's re-render) —; a press of Acknowledge on such a message acknowledges it, answered on the interactive path, and the Root message is edited to show it (`render_test.go`, `layout_test.go`, `default_test.go`, `maintenance_integration_test.go`, `test/e2e/maintenance_delivery_test.go`)."
  - "[C-34.FR-11] The preview of a kept-back Alert Group (C-38.FR-10, the message layout editor's and C-16.FR-4's) and a test message built from it (C-16.FR-1, C-38.FR-17) show the mark \"In a Maintenance window until {time}\" with the end its Root messages name, as delivery adds it, in every markup and in the bridge `layout`; the example and an Alert Group no window keeps back show none (`preview_test.go`, `destinationtest_test.go`, `maintenance_integration_test.go`)."
  - "[C-34.FR-12, C-34.AC-3, C-11.FR-6] An Alert Group created while kept back counts toward no Storm threshold of its Route and is in no Storm summary (`storm_test.go`)."
  - "[C-34.FR-12, C-34.AC-14, C-17.FR-1] An outgoing webhook Destination in events mode receives `created`, `maintenance_started` and `maintenance_ended` of a kept-back Alert Group with `kept_back` in `alert_group`; the template mode is kept back like a messenger; a delivered `created` event is not a Publication, so the Route whose only Destination is such a webhook starts no ack timeout and no chain until the window ends (`webhookevents_test.go`, `body_test.go`, `test/e2e/maintenance_delivery_test.go`)."
  - "[C-34.FR-13, C-34.FR-21] `maintenance_started` and `maintenance_ended` reach outgoing webhooks in events mode with the field `kept_back`, and `docs/outgoing-webhooks/events.md` describes both and the field (`body_test.go`, `make docs-check`)."
verify: "make ci test-integration e2e-go docs-check"
operator_attention: false
issue: 799
---

# S-192. Nothing new delivered for a kept-back Alert Group, the mark on its Root messages, Storms and events-mode webhooks (BE)

## Scope

**IN**

- What delivery does for an Alert Group that S-191 or S-242 marks kept back: no Root message, no Thread reply (dropped,
  not delayed), no Page, `destination_joined` waits; the deliveries of one created while kept back are held; the Root
  messages it already has are edited Quietly with the mark "In a Maintenance window until {time}", in the rendered text
  and in the bridge `layout` (C-34.FR-11); the preview of such an Alert Group and a test message built from it show
  the same mark (C-38.FR-10, FR-17).
- Presses on those Root messages answered on the interactive path as usual (C-34.FR-10).
- Storms: nothing kept back counts or is summarised (C-34.FR-12); events-mode outgoing webhooks receive every event with
  `kept_back`, template mode is kept back (C-34.FR-12), with `docs/outgoing-webhooks/events.md`.
- The built-in text of the mark, in English and Russian.

**OUT**

- The state, rules and the events themselves: S-191 and S-242.
- The release when no window keeps an Alert Group back any more — "Not posted" for one that resolved meanwhile, the
  publication with the mark "Published after a Maintenance window that ended at {time}", the Thread reply of the end,
  `destination_joined` at the end, `muster_maintenance_released_total` and `withheld_reason`: S-243.
- The chains, Notification rules, calls, ack timeout and Reminders: S-193.
- The line of a kept-back Alert Group attached to a main Alert Group, which is kept back with it (C-34.FR-8 as revised,
  journal D768): S-205.
- The pages that show the marks and delivery states: S-195.

## Contracts

- **Spec**: `WebhookAlertGroup` gains `kept_back`; `MaintenanceEndedCause` is S-191's; `withheld_reason` is S-243's.
- **Schema** (a new migration `0066_deliveries_held_by_maintenance`, expand only; the number is assigned by the
  orchestrator at dispatch; `schema.md`): `deliveries.held_by_maintenance boolean NOT NULL DEFAULT false` (kept back by
  a window, like `held_by_storm_id` for Storms; the Alert Group's own `kept_back` decides, the column keeps the queue
  index), and the queue index of due deliveries that skips it, `deliveries_due_v3_idx` in place of
  `deliveries_due_v2_idx`. The index is built in a transaction of its own with `SET LOCAL lock_timeout = '5s'` and
  `SET LOCAL statement_timeout = '5min'`, as `0053` to `0055` do (finding M6), so that on a busy `deliveries` the
  migration fails fast instead of holding delivery behind its lock. No CHECK is replaced. A held delivery is due at
  `'infinity'`, so that the reads of a Destination's first pending delivery and its queue depth stop before it; the
  down migration makes it due again.
- **Delivery** (`internal/delivery`): `enqueue.go` reads `groups.Rendering.KeptBack` (S-191): after the first
  Publication it enqueues the Root message update only, Quietly, with the mark, for a Destination that has a Root
  message, and adds no Destination (`heldBack`); the creation of a kept-back Alert Group, and a change of the Desired
  state of a delivery without a Root message while it is kept back, record the delivery `pending` and
  `held_by_maintenance`, due at `'infinity'`, as a Storm holds its own, so that only the release lets it go (S-243).
  Every Thread reply of a kept-back Alert Group, the reply of a Page included, is created dropped in `enqueue.go` —
  dropped, not delayed, and the Timeline has the story; the worker's round settles a Page whose reply was dropped —
  and the rendering of `maintenance_started` drops the replies queued before and still to be sent; `ListPageRoots`
  leaves held deliveries out of the Destinations of a Page. `membership.go` and `enqueue.go`'s `withJoined` skip
  `destination_joined` while kept back. `worker.go` holds a leased first Publication that it finds kept back, or held,
  without a call (`HoldLeased`, in a transaction of its own that reads `kept_back` again under a lock of the Alert
  Group taken before the delivery's), and the record of a Publication (`RecordDelivered`) ends a hold that a window
  made while it was in flight, so its Root message gets the mark. `storm.go` and its queries (`CountRecentGroups`,
  `GetStormRankTime`) leave a kept-back Alert Group out of the count, the calm and the summaries;
  `webhookevents.go` and `internal/webhooks/body.go` send events mode as usual with `kept_back`; `render.go` passes
  the mark to the renderer. Presses on existing Root messages are answered on the interactive path as before
  (`interactive.go` and `layout.go` need no change). The queue depth of the system status page
  (`internal/systemstatus`) leaves held deliveries out, as `muster_delivery_queue` does.
- **Messages** (`internal/messages/texts/en.json` and `ru.json`, the built-in texts, both languages): the mark "In a
  Maintenance window until {time}" as a `notice.*` key rendered like the existing notes (`LateNote` and its neighbours
  in `render.go`, tested in `render_test.go` and `default_test.go`), with the time in the Destination's or the
  Organization's time zone as other times of a Root message. The mark is part of the `layout` a bridge receives
  (`layout.go`, C-29.FR-8): the Root message's data, not only its rendered text, carries it, as S-205 does for the line
  of an attached Alert Group. The preview renders an Alert Group "through the same path as the messages Muster sends"
  with its notices (C-38.FR-10), and a test message built from it is the same render (C-38.FR-17), so both show the
  mark too: `GetGroupIDByPublicID` (`query.sql`) reads the end it names as delivery's `GetMaintenanceUntil` does,
  `readGroup` (`preview.go`) keeps it on the `Source`, and `Preview` and `TestRoot` (`default.go`) add the mark to the
  Root message; the example never has one.
- **Events documentation** (`docs/outgoing-webhooks/events.md`): the two events and the field `kept_back`.
- **Settings**: `route.storm_threshold`.
- **Live updates**: the `HintEvent` of S-191 triggers the page refresh; nothing new.

## Steps

1. Write the migration and `schema.md`. Check: `make test-integration` runs up, down and up; the index is built in its
   own transaction with the two timeouts.
2. Enqueue, the held deliveries, the edits with the mark, and no replies, Pages or `destination_joined` while kept back.
   Check: `enqueue_test.go`, `worker_test.go`, `render_test.go`, `layout_test.go`, `membership_test.go`.
3. Exclude from Storms and send events mode with `kept_back`. Check: `storm_test.go`, `webhookevents_test.go`,
   `body_test.go`.
4. Texts, events documentation and `test/e2e/maintenance_delivery_test.go`. Check: the Verification below;
   `make docs-check`.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; FAM=127.0.0.1:18065/_fake; CLK=localhost:8082/_dev/clock
# a window on the Route R, now +30 min; an Alert Group G1 of R created during it
# G1's alertname is PaymentsAPIDown; the fake records every request, so filter by what only G1 puts in a post
curl -s $FAM/requests | jq '[.[] | select(.path | test("posts")) | select(.body | contains("PaymentsAPIDown"))] | length'   # 0: nothing posted for G1
curl -s -H "$A" $API/alert-groups/$G1/deliveries | jq -c '[.items[] | .state]'   # nothing published; ["pending"]
psql "$MUSTER_DB" -Atc "select held_by_maintenance from deliveries where alert_group_id = (select id from alert_groups where public_id = '$G1')"   # t
# G3, published before a second window on its Route starts: at the start its Root message is edited Quietly with the mark
curl -s $FAM/requests | jq -r '[.[] | select(.method == "PUT")] | last | .body.message' | grep -c 'In a Maintenance window until'   # 1
N=$(curl -s $FAM/requests | jq '[.[] | select(.path | test("/posts$"))] | length')
# an Alert joins G3 while it is kept back: no Thread reply
PUTA e3 b '{"labels":{"severity":"warning","host":"b"}}'; NOTIFY e3 '{"reason":"another alert"}'; sleep 2
curl -s $FAM/requests | jq '[.[] | select(.path | test("/posts$"))] | length'   # still $N
# Storm: more Alert Groups than route.storm_threshold created during the window -> no Storm summary
curl -s $FAM/requests | jq '[.[] | select(.body | tostring | test("Storm"))] | length'   # 0
```

`test/e2e/maintenance_delivery_test.go` repeats these checks and adds: a press of Acknowledge on an existing Root
message during the window, a webhook Destination in events mode receiving `created`, `maintenance_started` and
`maintenance_ended` with `kept_back` and starting no chain (C-34.AC-14), a rise in Severity level during the window that
records no `destination_joined`, the mark in the `layout` of the fake bridge, and the Telegram and Slack fakes.

## Open questions

1. **Columns (settled).** `deliveries.held_by_maintenance` is named here, since the PRD names none. Settled by the
   maintainer (journal D764): the names of the 0.2.x stories are accepted. The columns of the release,
   `published_after_maintenance_at` and `withheld_reason`, are S-243's.

## Notes

- Suggested commit: `feat(delivery): hold back the messages of kept-back alert groups and mark their root messages`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. The migration number is
  assigned by the orchestrator at dispatch.
- The index on `deliveries` locks the table while it is built; its transaction's `lock_timeout` and
  `statement_timeout`, as in `0053` to `0055`, make the migration fail fast on a busy table (finding M6).
- The Thread replies due while kept back are dropped, not delayed (C-34.FR-11), unlike a Storm's held replies; the
  Timeline records what happened.
- The preview and the test message show the mark since the message layout editor of C-38 previews and tests the layout
  on real Alert Groups of any Route (#912, #914): a preview without it would show a kept-back Alert Group otherwise than
  its messengers do. "Published after a Maintenance window" stays out of both: it belongs to a delivery first published
  at the release, which neither is.
- Interim on `edge` until S-243: nothing is published when a window ends — the held deliveries of an Alert Group created
  during a window stay held, and the mark stays on the Root messages of one published before — and until S-193 the
  chains and the ack timeout of an Alert Group published before the window still run while it is kept back. Do not open
  windows on an installation that relies on them until both merge.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-34.FR-10 | partial | the buttons of existing Root messages answered on the interactive path; the rest is S-191 |
| C-34.FR-11 | full | |
| C-34.FR-12 | full | |
| C-34.FR-13 | partial | the Root message update of `maintenance_started` and both events in events mode; the events are S-191's and S-242's, the effects of `maintenance_ended` at the release S-243's |
| C-34.FR-21 | partial | `kept_back` in webhook events |
| C-34.AC-3 | partial | nothing delivered and no Storm; the state and Timeline are S-191's, the chain step that does not run is completed by S-193 |
| C-34.AC-9 | partial | the mark on the Root message at the start and no Thread reply for the Alerts that join; the decision is S-242's, the Thread reply of the end S-243's, the chain S-193's |
| C-34.AC-11 | partial | the button of a Root message answered on the interactive path; the Snooze and the Command from the API are S-191's |
| C-34.AC-14 | partial | the events; "starts no chain" is checked with S-193 |
| C-26.FR-5 | partial | `destination_joined` waits while a Maintenance window keeps the Alert Group back; its record at the end is S-243's |
| C-09.FR-22 | partial | revised for L2: nothing new delivered while kept back; the rows `maintenance_started` and `maintenance_ended` are S-191's |
| C-11.FR-6 | partial | revised for L2: a kept-back Alert Group counts toward no Storm; that the end of a window starts none is S-243's |
| C-17.FR-1 | partial | revised for L2: a `created` event of a kept-back Alert Group is not its Publication; the ack timeout stopping and starting with a window is S-193's |

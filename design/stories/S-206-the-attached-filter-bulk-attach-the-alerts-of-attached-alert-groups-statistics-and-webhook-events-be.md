---
id: S-206
title: The attached filter and counts of the Alert Group list, bulk Attach, the Alerts of attached Alert Groups, statistics and webhook events (BE)
capability: C-37
kind: be
layer: L2
depends_on: [S-203, S-174, S-168, S-044]
covers: [C-37.FR-9, C-37.FR-12, C-37.FR-13, C-37.FR-14, C-37.FR-15, C-37.AC-4, C-37.AC-9, C-37.AC-10, C-37.AC-11, C-09.FR-13, C-09.FR-14, C-09.FR-15, C-10.FR-14, C-15.FR-2]
files_touched:
  - api/openapi.yaml
  - design/db/schema.md
  - docs/install/versions.md
  - internal/db/migrations/0071_replica_attachments.up.sql
  - internal/db/migrations/0071_replica_attachments.down.sql
  - internal/db/migrations/0072_attachment_state.up.sql
  - internal/db/migrations/0072_attachment_state.down.sql
  - internal/db/migrations/0073_webhook_reach.up.sql
  - internal/db/migrations/0073_webhook_reach.down.sql
  - internal/db/migrations/0074_attachment_writes.up.sql
  - internal/db/migrations/0074_attachment_writes.down.sql
  - internal/db/migrations/0075_attachment_drain.up.sql
  - internal/db/migrations/0075_attachment_drain.down.sql
  - internal/db/migrations/0076_attachment_upgrade.up.sql
  - internal/db/migrations/0076_attachment_upgrade.down.sql
  - internal/db/migrations/0077_team_webhook_condition.up.sql
  - internal/db/migrations/0077_team_webhook_condition.down.sql
  - internal/db/migrations/0078_team_webhook_reach.up.sql
  - internal/db/migrations/0078_team_webhook_reach.down.sql
  - internal/db/migrations/0079_legacy_webhook_rise.up.sql
  - internal/db/migrations/0079_legacy_webhook_rise.down.sql
  - internal/db/migrations/0080_route_webhook_reach.up.sql
  - internal/db/migrations/0080_route_webhook_reach.down.sql
  - internal/db/migrations/0081_team_webhook_membership.up.sql
  - internal/db/migrations/0081_team_webhook_membership.down.sql
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - internal/keyring/query.sql
  - internal/keyring/status.go
  - internal/keyring/status_test.go
  - internal/runtime/runtime.go
  - internal/groups/grouping.go
  - internal/groups/bulk.go
  - internal/groups/bulk_test.go
  - internal/groups/attach.go
  - internal/groups/attach_test.go
  - internal/groups/list.go
  - internal/groups/list_test.go
  - internal/groups/filters.go
  - internal/groups/counts.go
  - internal/groups/read.go
  - internal/groups/dispatcher.go
  - internal/groups/updates.go
  - internal/groups/dispatcher_test.go
  - internal/groups/statistics.go
  - internal/groups/statistics_integration_test.go
  - internal/groups/query.sql
  - internal/groups/groups_integration_test.go
  - internal/groups/list_integration_test.go
  - internal/api/alertgroups.go
  - internal/api/alertgroups_test.go
  - internal/api/commands.go
  - internal/api/commands_test.go
  - internal/webhooks/testevent.go
  - internal/webhooks/testevent_test.go
  - internal/webhooks/body.go
  - internal/webhooks/body_test.go
  - internal/webhooks/query.sql
  - internal/api/escalationchains.go
  - internal/api/escalationruns_test.go
  - internal/escalation/runs.go
  - internal/publicid/publicid.go
  - internal/delivery/membership.go
  - internal/delivery/membership_test.go
  - internal/teams/query.sql
  - internal/delivery/reach_integration_test.go
  - internal/delivery/query.sql
  - internal/delivery/enqueue_test.go
  - internal/delivery/worker.go
  - internal/delivery/worker_test.go
  - internal/escalation/runs_integration_test.go
  - internal/delivery/live_test.go
  - internal/delivery/enqueue.go
  - internal/delivery/webhookevents_test.go
  - internal/delivery/webhookevents_integration_test.go
  - test/e2e/attach_api_test.go
acceptance:
  - "[C-37.FR-13, C-37.AC-11] `runBulkCommand` takes `attach` with `main_alert_group_id` as its argument and the Permission `alert-groups:attach`, checked once before the arguments and any Alert Group: a bulk Attach of three Alert Groups to `#1287`, one of them resolved, attaches two and refuses one with `already_resolved`, each item through the dispatcher with its own Audit log entry and outcome; with `alert_group.attach_max` reached the next item gets `attach_limit_reached`; `main_alert_group_id` missing with `attach`, given with another command or naming no Alert Group is `422` (`bulk_test.go`, `commands_test.go`, `test/e2e/attach_api_test.go`)."
  - "[C-37.FR-9, C-37.AC-4] A bulk Acknowledge that includes an attached Alert Group refuses that item with the outcome `refused` and the code `alert_group_attached` and acknowledges the others (`bulk_test.go`, `test/e2e/attach_api_test.go`)."
  - "[C-37.FR-13] `listAlertGroups` and `getAlertGroupCounts` take `attached` (`any`, the default, `only`, `none`) and `attached_to={id}`, combined with every other filter by AND and repeated with the cursor as the other filters are; each item of `listAlertGroups` carries `attached_to`, `attached_count` and `resolved_with` as `getAlertGroup` does, and its `allowed_commands` follow from them (an attached Alert Group offers only `add_note` and `detach`, a main one no `attach`), so a main Alert Group shows how many are attached to it, and `attached_to={id}` lists the Alert Groups of a main one with their Route, status and firing and total Alerts (`list_test.go`, `list_integration_test.go`, `alertgroups_test.go`, `test/e2e/attach_api_test.go`)."
  - "[C-37.FR-12] `listAlertGroupAlerts` of a main Alert Group lists its own Alerts and then those of each attached Alert Group in the order of their numbers, each with the `alert_group` it belongs to (null for its own), unless `include_attached` is false; the Severity level, Urgent flag, Teams and Destinations of the main Alert Group do not count them (`dispatcher_test.go`, `alertgroups_test.go`, `groups_integration_test.go`)."
  - "[C-37.FR-14, C-37.AC-10] On a statistics period with `#1287` and `#1288` resolved together by hand while attached, By Route counts one Alert Group and By people credits Ivan once, and the list item keeps `resolved_with` on `#1288`; after a Detach and a later resolve of its own, `#1288` counts on its own, and one resolved by the system while attached counts as any other. The same holds for every other read of the statistics — By Integration, By Team, `group_by=all`, `getAlertTitleStatistics` and `getPageStatistics` (journal D773) — whose plans still start from `alert_groups_started_idx` (`statistics_integration_test.go`, `dashboard_plans_integration_test.go`, `test/e2e/attach_api_test.go`)."
  - "[C-37.FR-15, C-37.AC-9] A table-driven test over every row of FR-15 checks that it records exactly one Timeline entry with its `event`, kind, `loudness` and `mentions`, and that an outgoing webhook Destination in events mode receives each one to one with `alert_group.attached_to`, the state of the Alert Group after the change (C-15.FR-2): the `public_id` and number of the main Alert Group on `attached` and on a `status_followed` that keeps it attached, null on `detached`, on the `status_followed` of a resolve that ends the attachment, on `alert_group_attached` and `alert_group_detached` of the main Alert Group, and on every event of an Alert Group that is not attached (`body_test.go`, `webhookevents_test.go`, `webhookevents_integration_test.go`, `test/e2e/attach_api_test.go`)."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 813
---

# S-206. The attached filter and counts of the Alert Group list, bulk Attach, the Alerts of attached Alert Groups, statistics and webhook events (BE)

## Scope

**IN**

- The filter `attached`, the filter `attached_to`, the count of attached Alert Groups on every item, and the bulk Attach
  with its per-item outcomes and bulk refusal of an attached Alert Group (C-37.FR-13, FR-9).
- The Alerts of the attached Alert Groups in the Alerts view of a main one (C-37.FR-12, the API half).
- The statistics that leave out an Alert Group resolved with its main one (C-37.FR-14).
- `attached_to` in the `alert_group` of every outgoing webhook event, and the five events of FR-15 in events mode
  (C-37.FR-15).

**OUT**

- The Commands, the state and the events: S-202, S-203. Chains and timers: S-204. Messengers: S-205.
- The page, the dialog, the list mark and the bulk bar: S-207. The documentation of statistics and of webhook events:
  S-208.

## Contracts

- **Spec** (`api/openapi.yaml`, changed first, then generated): `listAlertGroups` and `getAlertGroupCounts`, whose
  tabs count the list's other filters (C-09.FR-13), gain `attached` (`any`, `only`, `none`) and `attached_to` (a
  `PublicId`); `listAlertGroups` adds `resolved_with` to the attachment fields and `allowed_commands` from S-202; `BulkCommandRequest` gains `main_alert_group_id`, required with
  `attach` and refused with `422` for any other command, and its `command` enum `attach`; `x-permission` of
  `runBulkCommand` names `alert-groups:attach` for it; `listAlertGroupAlerts` gains `include_attached` (default true)
  and its items the `alert_group` (an `AlertGroupRef`, null for an Alert of the Alert Group itself); `HintEvent`
  `alert-groups` already covers a list change. The webhook event schema's `alert_group` (`WebhookAlertGroup`) gains
  `attached_to` (an `AlertGroupRef` with `id` and `number`, or null).
- **Filters and list** (`internal/groups/filters.go`, `list.go`, `counts.go`, `query.sql`; ADR-0016 flat CRUD,
  `org_id` in every query): `attached=only` is `attached_to_id IS NOT NULL`, `none` its negation, and `attached_to` an
  equality on the main Alert Group's id looked up by `public_id` (an unknown one is `422` `unknown_id` at
  `/query/attached_to`, as the other filters by id), served by `alert_groups_attached_to_idx`; the four orders of the
  list and `CountGroups` take both, folded away when unset (`Store.CustomPlans`). The cursor of the list is a position
  in its order, as before: the client repeats the filters with it, as it does every other filter, and no `OFFSET`
  is used. The items of the list carry `attached_to`, `attached_count` and `resolved_with` as `getAlertGroup` reads
  them. As in S-202 each batch reads the attachment and the count together, using `alert_groups_attached_to_idx`.
  It also reads `resolved_with_id`. One query per page names the main Alert Groups (`ListTimelineGroups`).
  Label Matchers applied in Go may require several batches to fill one page. Read those batches in one read-only
  repeatable read transaction with custom plans (`Store.ListSnapshot` in `dispatcher.go`), so that a concurrent
  Attach cannot split the count on the main Alert Group from the attachment on the same page. Check with
  `TestIntegrationListBetweenBatches`. Read the related names and Maintenance windows in that snapshot too,
  even when the page fits in a single batch. Read the runs of Escalation chains in the same transaction.
  A Detach between those reads must not show a new start on the attached Alert Group.
- **Rolling updates** (NFR-11, ADR-0006). A replica from before Attach can still resolve the main Alert Group
  without resolving the attached ones. Migration `0071_replica_attachments` adds `replicas.supports_attachments`,
  false by default. Each capable replica sets it when recording its keys. While any live replica lacks support,
  single and bulk Attach return `409` `attachment_upgrade_in_progress` after the Permission check and before writing
  anything. Use the real clock and `replica.live_expiry` for this check. Migration 0075 keeps the latest
  refresh time of earlier replicas after removal, so Attach still waits for that same deadline while an earlier
  replica finishes requests, including a change of Route entries. If it removed its record before migration
  0075, the first registration on a database with Alert Groups allows one live interval for those requests.
  Mark this first registration separately from deletions of replica records (0076).
  Test both forms of Attach and a restart at the boundary. Other Commands and ingestion continue.
  Test with an earlier replica record, its last refresh and removal, a new record, and up, down and up again.
  Keep the Keyring status query of `muster doctor` usable before migration 0071 by reading the replica id and
  key ids alone. A stopped replica can finish a request after removing its record. Migration 0072 checks at
  commit that a change of status, Owner or Snooze end leaves both sides of every affected attachment open and
  in the same state. Migration 0074 also guards a SaveGroup by an earlier replica that changes no status,
  such as a Note added during shutdown. Test writes on both sides and recovery with and without committed DDL.
- Return canonical public ids for bulk items, including a repeated Attach that is refused and an id of the wrong type.
- **Bulk** (`internal/groups/bulk.go`, `attach.go`): `BulkRequest` gains `Main`; the Permission of the command is
  checked once before the arguments and any Alert Group (`alert-groups:attach` for `attach`); `Main` is required with
  `attach` (`422` `required` at `/main_alert_group_id`), refused with any other command (`422` `unsupported`), and
  resolved once before the items (`422` `unknown_id` for one that names no Alert Group of the Organization); then each
  item runs the transaction of `Service.Attach` (`pair`, run again after a deadlock) in the order of the request with
  its own Audit log and Timeline entries, and a refusal of one never stops the others (C-10.FR-14); outcomes `done`,
  `refused` (with the code of C-37.FR-2, and the item's number, `attach_to_itself` included) and `failed` (`not_found`);
  `alert_group.bulk_max` applies. Items that name an attached Alert Group in Acknowledge, Resolve, Snooze or Unsnooze
  get `refused` with `alert_group_attached` from S-203's precondition; bulk Unacknowledge and Detach have no bulk form,
  as before.
- **Alerts view** (`internal/groups/read.go`, `query.sql`): own Alerts first, then those of each attached Alert Group in
  the order of their numbers, firing before resolved within each, each item naming its Alert Group; the cursor carries
  the place of the Alert Group (0 for its own, else the attached one's number) beside the rank and id, so a cursor of
  0.2.0 still reads the own Alerts; a main Alert Group's own aggregates (Severity level, Urgent, Teams, Destinations)
  read only its own Alerts and are untouched.
- **Statistics** (`internal/groups/query.sql`, and the selection's comment in `statistics.go`; `titlestatistics.go` and
  `pagestatistics.go` select "as Statistics selects them" and need no change): every read
  of the statistics leaves out Alert Groups with `resolved_with_id` set — `RouteStatistics`, `IntegrationStatistics`,
  `TeamStatistics`, `AllStatistics` (`group_by=all`), `TitleStatistics` (`getAlertTitleStatistics`, S-223, merged
  first), `ActorStatistics` (`getAlertGroupActorStatistics`), `PageStatistics` (`getPageStatistics`, S-224, merged
  first: its Pages and its "Acknowledged first" too, journal D773) and `ListStatisticsGroupLabels`, the selection of the
  Matchers Go applies; one that was detached, or resolved on its own while attached, counts as any other. By people
  credits an acknowledgement through `first_acknowledged_at` as C-09.FR-27 says; an Alert Group resolved with its main
  one is no longer counted, so the acknowledgement that following set on it is not credited a second time, while that
  of a detached one is (see the Open question). The condition is a filter on each row that the period's
  `alert_groups_started_idx` reads (C-40.FR-10): no index is added, every plan still starts from the period, and
  `TestDashboardPlans` on the data of P-96 proves it; `schema.md` records it beside the measured plans.
- **Webhooks** (`internal/webhooks/body.go`, `query.sql`): the body of every event carries `alert_group.attached_to`,
  the state of the Alert Group after the change as every field of `alert_group` (C-15.FR-2): the main Alert Group on
  `attached` and on a `status_followed` that keeps it attached; null on `detached`, on the `status_followed` of a
  resolve that ends the attachment (which `resolved_with` on the API names), on `alert_group_attached` and
  `alert_group_detached`, recorded on the main Alert Group, which is never attached, and on every event of an Alert
  Group that is not attached. `attached`, `alert_group_attached`, `status_followed`, `detached` and
  `alert_group_detached` are delivered one to one in events mode, `notify` false as every event of an attached Alert
  Group is Quiet, to every events-mode Destination of the Alert Group's Route as the other events are
  (`internal/delivery/webhookevents.go` already queues every lifecycle event of a rendering and needs no change);
  `WebhookEventName` and `webhook_events_event_v6_check` (S-202) hold the five. No Destination chooses events by name:
  an events-mode Destination receives every event (C-15.FR-2).
- **Webhook compatibility**. A preview or test using a real Alert Group names the main one when attached.
  Synthetic test steps keep their independent state. Events queued before the upgrade keep their original body
  and may omit `attached_to`. Pruning delivered events must not stop a still-reached events-mode Destination
  from receiving subsequent lifecycle events alongside a messenger. Keep the reached Destination ids for both
  webhook modes that send events (migration 0073), even when the first Root message is held back. A fall in
  Severity cannot add a Destination. A webhook must still be named by the Route or one of its Teams. A move
  sends to the Default route only. Migration 0074 marks removed webhook pairs inactive so events queued
  before removal cannot restore them. Cover changes to Route and Team entries, withheld Root messages and pruning.
  Record a Team entry's effect on event recipients in the save transaction so an Attach before the worker
  runs cannot miss it. Removing the last entry also stops events on a resolved Alert Group. Re-adding under
  an unmet condition cannot revive a withheld Root message. Keep an unconditional events webhook reachable
  after a previous version removed its last event. A pending change from an earlier replica still reaches a
  matching webhook. Mark a Team save that already checked the webhook conditions in the queued update (0076).
  On a new or changed Team entry, read the result for its current condition (0077) even if an earlier worker
  already claimed the change or the save reused a pending row. Check the condition in the database on writes
  by either version (0078). The new worker cannot add a webhook on a fall even after a save on the earlier
  version. If an earlier replica queues a rise to critical for a webhook added back with that condition,
  reactivate the pair for subsequent events (0079). Recheck that pair when either version changes a Route
  entry (0080). Removing the last entry and adding one with an unmet condition must stop events even if
  the earlier replica made both changes. Check with Acknowledge and Attach. Resume events on a matching
  Team entry when the Team joins or the Route starts delivering to Teams (0081).
  An unmet condition is distinct from a removal.
  Test removing an entry before and after a change of webhook mode, and Resolve after a Team
  removes a published webhook but before the worker runs. Exclude `escalation_webhook` and keep no event body
  beyond retention.
- **Web**: the TypeScript check stays green without a change of `web/src/test/fixtures/alert-groups.ts`: its builder
  of `AlertGroup` carries `attached_to`, `attached_count` and `resolved_with` since S-202, and no web test builds an
  `AlertGroupAlert` by its type; the generated client carries the new fields, which S-207 shows.
- **Settings**: `alert_group.attach_max`, `alert_group.bulk_max`.

## Steps

1. Add the filters, the attachments of the list items and the Alerts view. Check: `list_test.go`,
   `dispatcher_test.go`, `list_integration_test.go`, `alertgroups_test.go`, `groups_integration_test.go`.
2. Add the bulk Attach and its outcomes. Check: `bulk_test.go`, `commands_test.go`.
3. Leave resolved-with Alert Groups out of every read of the statistics. Check: `statistics_integration_test.go`, and
   `TestDashboardPlans` on the data of `go run ./test/load -scenario dashboard-data`.
4. Add `attached_to` to the webhook bodies and the five events. Check: `body_test.go`, `webhookevents_test.go`,
   `webhookevents_integration_test.go`.
5. Add the spec and write the e2e tests. Check: `make generate-check`; the Verification below.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1   # A: Admin; I: Ivan; AG1287 acknowledged by Ivan, AG1288, AG1289 (resolved), AG1290 firing
curl -s -H "$I" -X POST $API/alert-groups/bulk-commands -d "{\"command\":\"attach\",\"main_alert_group_id\":\"$AG1287\",\"alert_group_ids\":[\"$AG1288\",\"$AG1289\",\"$AG1290\"]}" | jq -c '[.results[] | {n: .number, o: .outcome, c: .code}]'
# [{"n":1288,"o":"done","c":null},{"n":1289,"o":"refused","c":"already_resolved"},{"n":1290,"o":"done","c":null}]
curl -s -H "$A" "$API/alert-groups?attached=only" | jq -c '[.items[].number]'                 # [1290,1288]
curl -s -H "$A" "$API/alert-groups?attached=none" | jq -c '[.items[].number] | index(1288)'  # null
curl -s -H "$A" "$API/alert-groups?attached_to=$AG1287" | jq '.items | length'                # 2
curl -s -H "$A" "$API/alert-groups?number=1287" | jq -c '.items[0] | [.attached_count, .allowed_commands]'   # 2, no attach
curl -s -H "$A" "$API/alert-groups?number=1288" | jq -c '.items[0] | [.attached_to.number, .allowed_commands]' # 1287, [add_note, detach]
curl -s -H "$A" "$API/alert-group-counts?attached=only" | jq -c .                               # acknowledged 2
curl -s -H "$A" "$API/alert-groups/$AG1287/alerts" | jq -c '[.items[] | .alert_group.number]' # own Alerts null first, then 1288, 1290
curl -s -H "$I" -X POST $API/alert-groups/bulk-commands -d "{\"command\":\"acknowledge\",\"alert_group_ids\":[\"$AG1288\",\"$AG1291\"]}" | jq -c '[.results[] | {n: .number, o: .outcome, c: .code}]'
# [{"n":1288,"o":"refused","c":"alert_group_attached"},{"n":1291,"o":"done","c":null}]
# statistics: #1287 and #1288 resolved together by hand
curl -s -H "$I" -X POST $API/alert-groups/$AG1287/resolve -d '{}' > /dev/null
curl -s -H "$A" "$API/alert-group-statistics?group_by=route&from=...&to=..." | jq -c '[.items[] | .alert_group_count] | add'   # 1 for #1287 and #1288 together
curl -s -H "$A" "$API/alert-group-actor-statistics?from=...&to=..." | jq -c '[.items[] | select(.actor.login=="ivan") | .acknowledged_first_count]'   # [1]
curl -s -H "$A" "$API/page-statistics?from=...&to=..." | jq -c '[.items[] | .acknowledged_first_count] | add'   # the Alert Groups resolved with their main one left out
# the outgoing webhook receives the events: a fake webhook Destination in events mode on the Route
curl -s 127.0.0.1:18093/_fake/received/live | jq -c '[.[].body | select(.event=="attached") | {a: .alert_group.number, to: .alert_group.attached_to.number}]'   # [{"a":1288,"to":1287}, …]
curl -s 127.0.0.1:18093/_fake/received/live | jq -c '[.[].body | select(.event=="created") | .alert_group.attached_to] | unique'   # [null]
```

`test/e2e/attach_api_test.go` repeats these checks and adds the bulk Attach over `alert_group.attach_max`, the Alert Groups
filter with every other filter at once, the statistics of every view, and the table of FR-15's rows with the outgoing
webhook; the checks live in that one file, on the setup of scenario 1, rather than in the existing e2e files of the
list, the statistics and the events.

## Open questions

1. **One acknowledgement credited once (settled).** C-37.FR-14 says that one acknowledgement is credited once
   (C-09.FR-27, FR-28), and that an Alert Group that was detached counts as any other. An Alert Group attached to an
   acknowledged main one gets a first acknowledgement by following (C-37.FR-5), then is detached and resolved on its
   own: it counts on its own and, by `first_acknowledged_at`, credits the Owner of its main Alert Group a second time
   for the one acknowledgement. Settled by the maintainer (journal D764, as this story recommended): no suppression; the
   contract follows the text literally, and a first acknowledgement set by following is not marked.
2. **`include_attached` default (settled).** The PRD says the Alerts section lists the attached Alerts after its own, so
   the default is true; a client of 0.2.0 reading an Alert Group that has attached ones then sees extra items. No Alert
   Group has any before 0.2.x, so this is safe on upgrade. Settled by the maintainer (journal D764): the name
   `include_attached` and the default true are accepted.

## Notes

- Suggested commit: `feat(groups): filter the alert group list by attachment, attach in bulk and leave resolved-with alert groups out of the statistics`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. Migrations 0071, 0072, 0074, 0075, 0076, 0077, 0078, 0079, 0080 and 0081 guard
  the rolling update. Migrations 0073 and 0074 keep track of which webhooks still receive events after retention.
  `attached_to_id` and `resolved_with_id` are S-202's.
- `alert_groups.attached_to_id` is indexed by S-202 with `org_id` first, so lint 1 holds for every new query.
- `internal/groups/titlestatistics.go` and its test are S-223's files, and `pagestatistics.go` and its test S-224's;
  both merged before this story, so it leaves out the Alert Groups resolved with their main one there too (Contracts,
  Statistics; journal D773 for `getPageStatistics`).
- The webhook body names no other Alert Group beside `attached_to`: a receiver learns the main Alert Group of a
  `detached` from the `attached` before it, and the Alert Group of an `alert_group_attached` from the Timeline
  (`getAlertGroupTimeline`). A field for it is not in the PRD; it is left for the maintainer to propose.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-37.FR-9 | partial | the bulk item; the Commands' refusal from any Transport is completed by S-203 |
| C-37.FR-12 | partial | the API for the page's section and Alerts; the page is S-207 |
| C-37.FR-13 | partial | the filter, the count and the bulk Attach in the API; the mark, the filter control and the bar are S-207 |
| C-37.FR-14 | partial | every read of the statistics, those of C-40's dashboard included (journal D773), and `resolved_with` on the list items; `resolved_with` on the read is S-203's, "Resolved with #{M}" on the page S-207's |
| C-37.FR-15 | partial | webhook events one to one with `attached_to`; the Timeline rows are S-202 and S-203, the messenger column S-205 |
| C-37.AC-4 | partial | the bulk Acknowledge; the refusals of FR-2 and `403` are S-202's, `alert_group_attached` S-203's |
| C-37.AC-9 | full | |
| C-37.AC-10 | full | |
| C-37.AC-11 | partial | the bulk Attach; the limit is completed by S-202 |
| C-09.FR-13 | partial | revised for L2: the filter Attached and the count, in the API; the mark in the list is S-207's |
| C-09.FR-14 | partial | revised for L2: the Alerts of attached Alert Groups and the attached ones of a main one, in the API; the notice, the section and the Alerts on the page are S-207's, the Root message's line S-205's |
| C-09.FR-15 | full | revised for L2: an Alert Group resolved with its main one is left out of the statistics |
| C-10.FR-14 | full | revised for L2: the bulk Attach, and the bulk refusal of an attached Alert Group |
| C-15.FR-2 | partial | revised for L2: the five events of Attach and Detach and `attached_to` in `alert_group` in events mode |

---
id: S-246
title: "Pages by direct message from Notification rules: the Page kind, the queue, skipped actions, the stop and overdue actions (BE)"
capability: C-43
kind: be
layer: L2
depends_on: [S-245, S-155, S-157, S-168, S-169, S-178, S-193, S-222, S-235]
covers: [C-43.FR-1, C-43.FR-2, C-43.FR-5, C-43.FR-9, C-43.FR-17, C-43.FR-18, C-43.FR-21, C-43.FR-23, C-43.FR-24, C-43.AC-1, C-43.AC-9, C-43.AC-11, C-43.AC-12, C-43.AC-14, C-43.AC-16, C-31.FR-3, C-32.FR-19, C-42.FR-8]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/db/migrations/0083_direct_messages.up.sql
  - internal/db/migrations/0083_direct_messages.down.sql
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - design/db/schema.md
  - docs/install/versions.md
  - internal/publicid/publicid.go
  - internal/publicid/publicid_test.go
  - internal/notificationrules/runs.go
  - internal/notificationrules/runs_test.go
  - internal/notificationrules/rules_test.go
  - internal/notificationrules/rules_integration_test.go
  - internal/notificationrules/directlinks.go
  - internal/notificationrules/query.sql
  - internal/escalation/directmessages.go
  - internal/escalation/directmessages_test.go
  - internal/escalation/pages.go
  - internal/escalation/pages_test.go
  - internal/escalation/calls.go
  - internal/escalation/calls_test.go
  - internal/escalation/engine.go
  - internal/escalation/query.sql
  - internal/escalation/runs.go
  - internal/groups/dispatcher.go
  - internal/groups/events.go
  - internal/groups/read.go
  - internal/groups/pages.go
  - internal/groups/pages_test.go
  - internal/groups/pagestatistics_test.go
  - internal/groups/statistics_integration_test.go
  - internal/groups/escalation.go
  - internal/groups/query.sql
  - internal/delivery/directmessages.go
  - internal/delivery/directmessages_test.go
  - internal/delivery/directmessages_integration_test.go
  - internal/delivery/query.sql
  - internal/delivery/enqueue.go
  - internal/delivery/enqueue_test.go
  - internal/webhooks/body.go
  - internal/webhooks/body_test.go
  - internal/delivery/webhookevents_test.go
  - internal/escalation/play.go
  - internal/escalation/play_test.go
  - docs/outgoing-webhooks/events.md
  - internal/api/destinations.go
  - internal/api/alertgroups.go
  - internal/api/escalationchains.go
  - internal/api/escalationruns_test.go
  - internal/runtime/runtime.go
  - internal/logging/events.go
  - design/prd/l1/reference.md
  - web/src/lib/chain-play.ts
  - web/src/lib/chain-play.test.ts
  - web/src/components/escalation-chain-runs.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/src/test/fixtures/chain-play.ts
  - web/src/test/fixtures/escalation-chains.tsx
  - test/e2e/direct_message_pages_test.go
acceptance:
  - "[C-43.FR-5, C-43.FR-17, C-43.FR-18, C-32.FR-19] When an Escalation step Pages a person whose rule of the step's importance starts with a direct-message action, the dispatcher's transaction records `paged` with the kind `direct_message` — Quiet, with no Mention, the Timeline kind `escalation`, nothing in any Thread — and writes, with it, one `pages` row of the kind `direct_message` naming the person in `page_users` and the link's Connection in `direct_connection_id`, and one `direct_messages` row per Page, person and Account link, `waiting`, with its `DM` `public_id`, the Alert Group, the person, the link, the Connection, the run of the chain and the rule run, and no text; the Page and its person read `pending`, `getAlertGroupTimeline` shows `paged` with `direct_connection` and `listEscalationChainRuns` the Page of the kind `direct_message` with `direct_connection` (`directmessages_test.go` of `escalation` and `delivery`, `pages_test.go`, `escalationruns_test.go`, `test/e2e/direct_message_pages_test.go`)."
  - "[C-43.FR-1, C-43.FR-5, C-31.FR-3, C-43.AC-1] With the important rule \"Direct message\", wait 3 minutes, \"Direct message\", an important Page queues one direct message at once and, with the development clock advanced by 3 minutes, a second one as a new row and a new Page of the step, never touching the first; an Acknowledge, Snooze or Resolve before then, or a start-over of the chains, stops the rule run and queues nothing more (`TestDirectMessageRuleRun`, `TestDirectMessagePages` in `test/e2e`)."
  - "[C-43.FR-5, C-43.AC-1] A direct message still `waiting` when its rule run or its chain's run stops — the Alert Group acknowledged, snoozed, resolved, kept back by a Maintenance window, attached to a main Alert Group (C-37.FR-4, through the stop of S-204) or its chains started over — ends `dropped` in the dispatcher's transaction, its Page ends `not_delivered` without a reason, its person stays `pending`, nothing is recorded in the Timeline and nothing is counted; a row leased by a send in flight is left to that send (`directmessages_integration_test.go`, `pages_test.go`, `test/e2e/direct_message_pages_test.go`)."
  - "[C-43.FR-5, C-43.FR-23, C-43.AC-9, C-43.AC-14] A direct-message action is skipped, with the person, as `escalation_step_skipped` with its reason (C-32.FR-14), and makes no Page and no row: `direct_messages_disabled` while `organization.direct_messages` is off, `account_link_deleted` when its link no longer exists, `connection_deleted` when the link's Connection was deleted; the rule's other actions run; turned on again, the next Page queues one (`directmessages_test.go` of `escalation`, `test/e2e/direct_message_pages_test.go`)."
  - "[C-43.FR-17] A direct-message action whose link exists but no longer qualifies — a Bridge whose `info` stopped declaring the Page support — makes a Page that ends `not_delivered` at once with `no_account_link` and records `page_not_delivered` with the person and the reason, as a Page by Mention of a person without an Account link does; it queues no row (`TestDirectMessageActions`, `TestDirectMessagePages` in `internal/groups`)."
  - "[C-43.FR-2, C-43.FR-5, C-43.AC-14, C-43.AC-16] Two direct-message actions with no wait between them, through two links, queue two rows and two Pages at the same moment; after a pause of Muster in which three waits of a rule ran out, the direct-message actions that came due during it through one link queue one row and one Page when its timer fires, and those through two links two; actions due at the moment the run makes them are each queued, as FR-1 says (`TestDirectMessageRuleRun`, `TestDirectMessagePages` in `test/e2e`)."
  - "[C-43.FR-21, C-43.AC-11] A step \"Page a whole Team or everyone in the chat\" and a Team mention never make a direct message; a repeat of a step starts a new rule run whose direct messages are new rows; a Route that names a chain and no Destination, whose On-call's rule is a direct message, queues it — its Mention Pages end `no_root_message` as before, the direct message needs no Root message (`directmessages_test.go` of `escalation`, `test/e2e/direct_message_pages_test.go`)."
  - "[C-43.FR-9, C-43.FR-24, C-43.AC-12] `direct_messages` rows have their `org_id` in every query (lint 1), are written only by `internal/delivery` and only in the dispatcher's transaction of their Page, hold no text, and go with their Page and their Alert Group (`ON DELETE CASCADE`); a deleted Account link sets `account_link_id` to null and a deleted User's Pages show the User pseudonymized as every Page does (`directmessages_integration_test.go`, `make lint-arch`)."
  - "[C-43.FR-18] Events-mode outgoing webhooks receive `paged` and `page_not_delivered` of a direct message with `page.direct_connection`, and no Thread reply is written for either; Outgoing webhooks → Events names `page.direct_connection` and the new reasons of `page_not_delivered` (`TestWebhookEventsDirectMessage`, `TestBodyPageNotDelivered`, `TestBodyPageBeforeDirectMessages`, `TestWebhookEventsRetryBeforeDirectMessages`, `make docs-check`)."
  - "[C-42.FR-8] Playing a chain (S-235) shows a direct-message action of a person's rule with its own waits as \"would send a direct message to @{login} in {messenger}\", or as skipped with the reasons this story decides — the Organization's setting off, the link or its Connection deleted, the link no longer qualifying — through the same decision as `ruleDirect`, never as a Mention and never failing the play; the link's unreachable mark joins it with S-253 (`TestPlayDirectMessages`)."
verify: "make ci test-integration e2e-go docs-check"
operator_attention: false
issue: 931
---

# S-246. Pages by direct message from Notification rules: the Page kind, the queue, skipped actions, the stop and overdue actions (BE)

## Scope

**IN**

- The run of a direct-message action: the Page of the kind `direct_message` and its queued direct message, written in
  the dispatcher's transaction (C-43.FR-5, FR-9, FR-17, FR-18).
- The table `direct_messages` with its `public_id`, and the Page's kind, Connection and reasons in the schema and the
  API, all reasons of FR-17 at once so that no later story re-versions a CHECK.
- The skips of FR-5, the stop that drops what is still waiting, overdue actions after a pause, two links at one moment,
  steps that never make a direct message (C-43.FR-1, FR-2, FR-5, FR-21).
- The reads: the Timeline, "How it went" and events-mode webhooks name the kind and the Connection.
- Preserve the existing `getPageStatistics` contract through S-252. Record `outside_working_hours` on each direct
  Page. Only Mentions and calls contribute people, counts and the earliest recorded Page to these statistics.

**OUT**

- Sending, the rank, the spacing, retries, Not delivered answers, Assignees and the metric: S-247 for Telegram,
  S-249 for Mattermost and Slack, S-250 for Bridges. Until S-247 merges every row stays `waiting` and its Page
  `pending`; the Notes name the interim.
- Statistics for direct messages belong to S-253. It adds `direct_messages_count`, includes direct Pages in the
  other counts and the earliest recorded Page, and updates the ordering of the people Paged.
- The single edit and presses: S-248 to S-250. The unreachable mark of a link: S-253. The pages of the web UI: S-255.

## Contracts

- **Spec** (`api/openapi.yaml`, changed first, then generated): `EscalationRunPage.kind` gains `direct_message`, and
  `EscalationRunPage`, `TimelineEscalationEntry` and `WebhookPage` gain `direct_connection` (`ConnectionRef`, the
  Connection of a direct message, deleted ones included; null for the other kinds), as `gateway` names a call's
  gateway. On `WebhookPage` alone the field is optional as well as nullable. New events always include it, with
  explicit null for Mentions and calls. A `paged` or `page_not_delivered` queued by an earlier version can omit it.
  A retry keeps the original body byte for byte and the same `webhook-id`.
  The Timeline also gives the direct Page’s current `outcome` and `reason` on `paged`, read through
  `timeline_entries.direct_page_id`, with `page_kind = direct_message`. This nullable internal id, like the run id
  without a foreign key on the partitioned Timeline, distinguishes even duplicate actions for one link at the same
  instant. The descriptions of `paged` and `page_not_delivered` name the direct message. `EscalationSkipReason` gains
  `account_link_deleted`, `connection_deleted` and `direct_messages_disabled`. `PageNotDeliveredReason` gains every
  reason of C-43.FR-17 — `account_link_deleted`, `connection_deleted`, `direct_messages_disabled`, `bot_blocked`,
  `account_unavailable`, `direct_messages_not_accepted`, `direct_refused`, `direct_unknown`, `direct_budget_used` —
  `no_account_link` being there already; each description says which kind gives it. `api/README.md` adds the prefix
  `DM` to its table.
- **Schema** (a new migration, expand only; 0083; `schema.md` §2,
  §4.18 and §5; `docs/install/versions.md` gets its upgrade note):
  - `direct_messages` — `id`, `org_id`, `public_id` (prefix `DM`, `CHECK ~ '^DM[0-9A-HJKMNP-TV-Z]{12}$'`, added to
    `internal/publicid`), `page_id` (unique, `ON DELETE CASCADE`), `alert_group_id` (`ON DELETE CASCADE`), `user_id`,
    `account_link_id` (`ON DELETE SET NULL`, the mark of an unlinked account, C-43.FR-24), `connection_id` (Connections
    are soft-deleted), `escalation_run_id` and `notification_rule_run_id` (the stop check, `ON DELETE SET NULL`),
    `critical` (the Alert Group's Severity level was critical when it was queued), `state` — `waiting`, `sending`,
    `sent`, `not_delivered` or `dropped` — with `reason` exactly when `not_delivered`
    (`direct_messages_reason_check`, the reasons of FR-17), `ended_at` exactly when ended, `chat_id` and `message_id`
    exactly once sent, `next_attempt_at`, `lease_until`, `lease_owner`, `attempts`, `first_failed_at`, `last_error_class`,
    `last_error`, `created_at`, `sent_at`; and the one edit of S-248: `edit_state` (`none`, `due`, `edited` or
    `failed`), `edit_status` (`acknowledged`, `snoozed` or `resolved`, the state the edit shows), `edit_actor_user_id`
    or `edit_actor_service_account_id` (who made the change, neither for a system resolve), `edit_at` (when the change
    was made) and `edit_until` (the end of a Snooze), `edit_next_attempt_at`, `edit_attempts`, `edit_first_failed_at`
    and `edit_error`. `direct_messages_edit_check`: `edit_state` other than `none` only on a `sent` row, with
    `edit_status`, `edit_at` and an optional `edit_until` only for a timed Snooze. While a send is in
    flight the first status change can already be saved with `edit_state = none`, so a later Reopen cannot replace it.
    The edit becomes due only after a successful send. `edit_next_attempt_at` exactly while `due`; `edit_error`
    exactly when `failed`. The lease, `direct_messages_lease_check`: `lease_until` is set only while the row is sent
    (`state IN ('waiting', 'sending')`) or its edit is due (`edit_state = 'due'`), so one column leases both the send
    and the edit, which never overlap. A lease always has a fresh owner per claim. Completion in
    S-247 and S-248 must match the owner and unexpired lease. A partial unique index on
    `(org_id, connection_id, user_id)` allows only one lease at a time across replicas, including during reclaim. `UNIQUE (org_id, public_id)`, as every table with a `public_id`. Indexes:
    `direct_messages_due_idx` on `(org_id, next_attempt_at) WHERE state IN ('waiting', 'sending')`,
    `direct_messages_edit_due_idx` on `(org_id, edit_next_attempt_at) WHERE edit_state = 'due'`, the claims of the
    sends and the edits; `direct_messages_person_idx` on `(org_id, connection_id, user_id, sent_at)`;
    `direct_messages_group_idx` on `(alert_group_id)`, which serves the stop, the edit's trigger and the cascade of an
    Alert Group's deletion; and the indexes of the other foreign keys that act (`account_link_id`, `escalation_run_id`,
    `notification_rule_run_id`, partial on not null). Times are of the business clock but `lease_until`, of the real
    clock. Written only by `delivery` (§2); this story writes no edit column, which S-248 fills, so S-248 needs no
    migration.
  - `pages`: `direct_connection_id` with its foreign key and `pages_direct_check` (`(kind = 'direct_message') =
    (direct_connection_id IS NOT NULL)`); `pages_kind_v2_check` adds `direct_message` and replaces the inline CHECK of
    0049; `pages_reason_v3_check` and `page_users_reason_v3_check` add the reasons above and replace the `_v2` CHECKs
    of 0051. As 0051 does, the constraints are added `NOT VALID` with the indexes in a first transaction under `SET
    LOCAL lock_timeout = '5s'` and `statement_timeout = '5min'`, validated in a second, and the old CHECKs dropped in
    a third; down drops the table and the column and restores the earlier CHECKs after deleting the rows of the new
    kind.
- **Runs** (`internal/notificationrules/runs.go`): `walk`, `Started`, `Due` and `Moment` carry actions in rule order
  so a direct message retains its place among Mentions and calls. A direct message names its Account link.
  `Started` also names the person and rule run of each action. The first simultaneous Mentions still share a Page.
  The actions due at the
  moment the run makes them are each made (FR-1); those that came due before that moment — after a wait that ended
  while Muster was down — collapse into one per link (FR-5). `directlinks.go` gains the read of a link in the
  dispatcher's transaction (`DirectTarget`): the link, its Connection, whether it qualifies (S-245's `Qualify`) and the
  Organization's setting.
- **Pages** (`internal/escalation/directmessages.go`, `pages.go`; `internal/groups/pages.go`, `escalation.go`): as
  `calls.go` does for calls, `ruleDirect` makes each direct-message action of a rule run a Page of the step with a
  `groups.StepDirect` — the Connection and `Queue`, which queues the row through delivery in the dispatcher's
  transaction once the Alert Groups are locked — or skips the person with `direct_messages_disabled`,
  `account_link_deleted` or `connection_deleted`. Each delayed direct message rechecks whether its person can still be
  Paged, recording a skip with `disabled` or `viewer` when needed (C-32.FR-14). Skips retain their place among actions.
  A link that exists but does not qualify makes a Page that ends at
  once with `no_account_link`. `groups` records `paged` (Quiet) with the kind and the Connection, writes the Page with
  `outside_working_hours` (S-222), and ends the Pages of the rows the stop drops `not_delivered` without a reason,
  counting nothing (`countPages` skips them). `PageKindDirectMessage`, the new reasons in `PageReasons` and the skip
  reasons in `escalation.go`.
- **Queue and stop** (`internal/delivery/directmessages.go`): `QueueDirect` inserts the row in the dispatcher's
  transaction; `DropForGroup`, called immediately after `StopRules` on a stop or start-over in the same transaction, drops the
  `waiting` rows of the Alert Group whose rule run or chain run stopped, excluding leased ones, and returns their Pages. This includes queued
  actions of finished rules and chains that ran out when the Alert Group stops escalating or changes generation.
  Finishing a rule or running out of steps alone drops nothing. Lock
  order: the Alert Groups, the rule runs, then the rows of `direct_messages` by id (`schema.md` §5). A step "Page a
  whole Team" never reaches this code.
- **Reads** (`internal/api/alertgroups.go`, `escalationchains.go`; `internal/webhooks/body.go`):
  `direct_connection` in the Timeline, the runs' Pages and the webhook's `page`; `docs/outgoing-webhooks/events.md`
  names `page.direct_connection` and the new reasons of `page_not_delivered`.
- **Play** (`internal/escalation/play.go`, S-235): from S-245 a rule may hold `direct_message`, and the play shows each
  action of a person's rule (C-42.FR-8), so it learns the kind here: `ChainPlayEntry` gains the kind `direct_message`
  with the `messenger` and the reason it would not be sent, decided by the same function as `ruleDirect`, which S-235
  requires of every step's decision. S-253 adds the link's unreachable mark to the entry.
- **Log events** (`internal/logging/events.go`, regenerating the reference pages): `direct_message_queued` and
  `direct_message_dropped`, each with the Connection, the Alert Group and the `public_id`, never the person's account
  id.
- **reference.md**: the rows `paged` and `page_not_delivered` of the L2 lifecycle events name the direct message —
  Quiet, nothing in any Thread, the Timeline kind `escalation`.
- **Web fixtures**: the builders of run Pages and play entries (`web/src/test/fixtures/escalation-chains.tsx`
  and `web/src/test/fixtures/chain-play.ts`) gain the new fields. The optional Timeline fields need no fixture changes.
  Handle the enum additions in existing consumers so intermediate builds pass. The Schedule warning change belongs to
  S-253, which adds its enum.

## Steps

1. Write the migration, `schema.md`, `versions.md`, the prefix. Check: `make test-integration` runs up, down and up;
   `migrate_test.go`, `publicid_test.go`.
2. Write the spec parts. Check: `make generate-check`, `make lint`.
3. Write the runs' direct-message actions. Check: `runs_test.go` (at once, after a wait, two links, overdue per link,
   actions due now each made).
4. Write `ruleDirect`, `StepDirect`, the Page kind and the skips. Check: `directmessages_test.go` of `escalation`,
   `pages_test.go`.
5. Write the queue, the stop and the reads. Check: `directmessages_test.go`, `directmessages_integration_test.go`
   (cascade, the stop, a leased row left, lint 1), `webhookevents_test.go`, `escalationruns_test.go`; `make lint-arch`.
6. Teach the play the kind and document the webhook's fields. Check: `play_test.go`; `make docs-check`.
7. Write the log events, the wiring and `test/e2e/direct_message_pages_test.go`. Check: the Verification below.

## Verification

Run the Go end-to-end suite against `muster dev`, including a second pass with two replicas.

```sh
make e2e-go
E2E_REPLICAS=2 make e2e-go
```

`TestDirectMessagePages` uses the public API to set a person's important rule, start a chain through a real
Snapshot, read the Timeline and the Pages of its run, advance the development clock and stop the run. Check
`direct_connection.type`, `outcome` and `reason` in both reads. Two actions at one instant, a repeat after three
minutes and a repeat of the step each make new Pages. The test covers Acknowledge, indefinite Snooze, Resolve,
Attach, a new generation after Unacknowledge and a Maintenance window. It exercises a Route without a Destination,
a Team mention, everyone in the chat, disabling and re-enabling direct messages, a deleted Account link and a
deleted Connection. Check that a stop leaves its person pending and adds no `page_not_delivered`. Check that
a direct message on a Route with a Destination adds no Thread reply.

`TestBodyPageBeforeDirectMessages` validates both event kinds with an omitted `page.direct_connection` and with
an explicit null against `OutgoingWebhookEvent`. `TestWebhookEventsRetryBeforeDirectMessages` retries stored events
on the manual clock and compares the original bytes and `webhook-id` on both attempts.

`TestPageStatisticsDirectMessages` and `TestIntegrationPageStatistics` check that an outside-hours direct Page
keeps its record while pending and after a stop. It neither creates a statistics item nor changes the counts
or the earliest recording time of Mentions and calls. The same applies to a direct Page that reached nobody.

`TestIntegrationDirectMessagePages` checks the migration, including earlier writes and competing leases.
`TestIntegrationDirectMessageStop` checks the queue state and public id, rollback, the cascade, unlinking, a
pseudonymized User and both Timeline orders for duplicate actions with different outcomes.
Inspect the rows during the live check, scoped to the test Alert Group, with the development database role.

```sql
SELECT d.public_id, d.state, p.state, p.reason, u.outcome
FROM direct_messages d
JOIN pages p ON p.org_id = d.org_id AND p.id = d.page_id
JOIN page_users u ON u.org_id = p.org_id AND u.page_id = p.id
JOIN alert_groups g ON g.org_id = p.org_id AND g.id = p.alert_group_id
WHERE g.public_id = :'alert_group' ORDER BY d.id;
```

Expect `waiting|pending||pending` before a stop and `dropped|not_delivered||pending` after it.
A single advance past three waits exercises overdue actions across two links without stopping a timer worker.
Also compare Timeline order with the rule after a single advance past two waits and at a single moment.
Disable the person or change their Role to Viewer during a wait. Check the skip names the person and no second Page
or queue row appears. `TestDirectMessageLink` checks both rule plans with their exact links and times. The
chain-play tests check the action and skip texts in English and Russian.
`TestDirectMessageRuleRun` also checks that actions due at the current instant remain distinct from overdue ones.

## Open questions

None.

## Notes

- Suggested commit: `feat(escalation): queue pages by direct message from notification rules`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. Migration 0083
  replaces `pages_kind_check` (with `_v2`) and the reason CHECKs of
  `pages` and `page_users` (with `_v3`), in the order of section 4 of the README.
- The interim on `edge` until S-247: rows stay `waiting`, their Pages `pending`, and nothing is sent; nobody becomes an
  Assignee by them. The capability ships whole.
- Dropping at the stop, in the dispatcher's transaction, rather than at the next attempt makes "queued but not sent"
  exact (C-43.FR-5) and gives S-247's worker nothing to decide about a stopped row it never leased; a row leased by an
  attempt in flight is that attempt's, as a call's first attempt is (C-30.FR-4), and S-247 settles it.
- `no_account_link` is the reason FR-17 gives for "no link in a messenger that qualifies"; a stored action names its
  link, so the only way to reach it is a link that stopped qualifying, which FR-4 keeps stored and runs "with the
  reasons of FR-17".
- The play of C-42 (S-235) merges before this story; once S-245 lets a rule hold the action, the play would show it
  wrongly until it learns the kind, so this story teaches it (plan review of #928), and S-253 completes it.
- `direct_connection` on `WebhookPage` is not named in the API surface of C-43; without it an events-mode receiver
  could not tell a Page by direct message from a Page by Mention, since both have no gateway.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-43.FR-1 | partial | each action that runs queues a new message; the send S-247, the edit S-248 |
| C-43.FR-2 | partial | two links at one moment; the naming is S-245, Bridges S-250 |
| C-43.FR-5 | partial | the Page per Alert Group, the stop, not counted, the skips, overdue per link; the stop at an attempt in flight S-247 |
| C-43.FR-9 | partial | the table, its `public_id`, written in the dispatcher's transaction, no text; the worker S-247 |
| C-43.FR-17 | partial | the Page kind, `direct_connection_id`, every reason in the CHECKs and the spec, `no_account_link`; the answers S-247, S-249, S-250 |
| C-43.FR-18 | partial | `paged` Quiet with nothing in any Thread, `page_not_delivered` of `no_account_link`; Assignees and the metric S-247 |
| C-43.FR-21 | full | |
| C-43.FR-23 | partial | stored actions skipped with `direct_messages_disabled`; the queued ones S-247 |
| C-43.FR-24 | partial | the cascade, no text, the mark of an unlinked account; the Request log S-247, S-249, S-250; no edit once unlinked S-248 |
| C-43.AC-1 | partial | the queue at once and after 3 minutes, none after an Acknowledge, the dropped one; sent and counted S-247 |
| C-43.AC-9 | partial | the skips in the Timeline |
| C-43.AC-11 | partial | no direct message from a Team step or a Team mention; a Route without a Destination queues it; sent S-247, the warning S-255 |
| C-43.AC-12 | partial | the rows and Pages with their Alert Group, a deleted User, no text; edits S-248, the Request log S-247 |
| C-43.AC-14 | partial | two actions at one moment, the deleted link skipped |
| C-43.AC-16 | full | |
| C-31.FR-3 | partial | the run makes direct-message actions; the text of C-31.FR-3 is revised by S-256 |
| C-32.FR-19 | partial | the kind `direct_message` of `paged` and in the Page reads; the metric S-247, the text S-256 |
| C-42.FR-8 | partial | revised for L2: the play shows a direct-message action and the reasons decided here; the unreachable mark S-253, the timeline S-255, the text S-256 |

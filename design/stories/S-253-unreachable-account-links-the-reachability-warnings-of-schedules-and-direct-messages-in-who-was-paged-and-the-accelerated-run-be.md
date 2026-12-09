---
id: S-253
title: Unreachable Account links, the reachability warnings of Schedules, and direct messages in Who was Paged and the accelerated run (BE)
capability: C-43
kind: be
layer: L2
depends_on: [S-247, S-248, S-249, S-250, S-164, S-172, S-224, S-235]
covers: [C-43.FR-4, C-43.FR-19, C-43.FR-20, C-43.AC-6, C-43.AC-17, C-27.FR-8, C-40.FR-6, C-42.FR-8, C-18.FR-10]
files_touched:
  - api/openapi.yaml
  - internal/db/migrations/00NN_account_links_direct_unreachable.up.sql
  - internal/db/migrations/00NN_account_links_direct_unreachable.down.sql
  - internal/db/migrate_test.go
  - design/db/schema.md
  - docs/install/versions.md
  - internal/accountlinks/accountlinks.go
  - internal/accountlinks/directmessages.go
  - internal/accountlinks/accountlinks_test.go
  - internal/accountlinks/query.sql
  - internal/delivery/directmessages.go
  - internal/delivery/directmessages_integration_test.go
  - internal/delivery/presses.go
  - internal/notificationrules/rules.go
  - internal/notificationrules/rules_test.go
  - internal/schedules/reach.go
  - internal/schedules/reach_test.go
  - internal/schedules/reach_integration_test.go
  - internal/schedules/query.sql
  - internal/groups/pagestatistics.go
  - internal/groups/pagestatistics_test.go
  - internal/groups/query.sql
  - internal/escalation/play.go
  - internal/escalation/play_test.go
  - internal/api/accountlinks.go
  - internal/api/notificationrules.go
  - internal/api/schedules.go
  - internal/api/schedules_test.go
  - internal/api/alertgroups.go
  - internal/api/destinations.go
  - internal/logging/events.go
  - web/src/test/fixtures/schedules.ts
  - web/src/test/fixtures/dashboard.ts
  - web/src/test/fixtures/chain-play.ts
  - test/e2e/direct_message_reach_test.go
acceptance:
  - "[C-43.FR-19, C-43.AC-6] When a direct message ends `bot_blocked`, `account_unavailable` or `direct_messages_not_accepted`, its Account link records `direct_unreachable_at` and `direct_unreachable_reason` in the same transaction, once per Page and never per retry; the next direct message through that link is still tried; a delivered one, a press from that account and linking the account again each clear both (`directmessages_integration_test.go`, `accountlinks_test.go`, `test/e2e/direct_message_reach_test.go`)."
  - "[C-43.FR-19, C-18.FR-10, C-43.FR-4, C-43.AC-6] While they are set, the link's `direct_messages` reads `state` `unreachable` with the `reason` and `since` in `listMyAccountLinks` and `listUserAccountLinks`, and the `account_link` of a direct-message action in the rules' reads carries the same state, so that the editor offers no new action for it, while the stored action stays `available` and runs (`accountlinks_test.go`, `rules_test.go`, `test/e2e/direct_message_reach_test.go`)."
  - "[C-43.FR-19, C-27.FR-8, C-43.AC-6] `getScheduleOnCall` warns, for a segment whose On-call's rules in effect name an unreachable link in a direct-message action, with the kind `direct_unreachable`, the `messenger` of the link and its `direct_reason` — the words \"Unreachable by direct message in {messenger}: {reason}.\" are the page's —; the warning goes once the mark is cleared (`reach_test.go`, `reach_integration_test.go`, `test/e2e/direct_message_reach_test.go`)."
  - "[C-43.FR-20, C-27.FR-8, C-43.AC-17] The `unreachable` warnings of a Schedule and the `OnCallReach` of the Teams' On call now gain `direct_message_reaches`, true when the On-call's normal or important rule in effect has a direct-message action through a link that qualifies and is not unreachable while `organization.direct_messages` is on, and false otherwise, beside `gateway_reaches` (`reach_test.go`, `test/e2e/direct_message_reach_test.go`)."
  - "[C-40.FR-6] `getPageStatistics` gives each person `direct_messages_count`, the Pages by direct message that named them, beside `paged_count` and `calls_count`; `outside_working_hours_count` and `not_reached_count` count Pages of every kind; items go by the sum of the three kinds, most first, then by name (`pagestatistics_test.go`, `test/e2e/direct_message_reach_test.go`)."
  - "[C-42.FR-8] Playing a chain, which shows a direct-message action since S-246 — \"would send a direct message to @{login} in {messenger}\" or why it would not —, adds to it the link's unreachable mark: an action through a link marked `bot_blocked`, `account_unavailable` or `direct_messages_not_accepted` still reads \"would send\", since Muster still tries (C-43.FR-19), with the reason the last one failed; playing writes, sends and counts nothing, as every play (`play_test.go`)."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: null
---

# S-253. Unreachable Account links, the reachability warnings of Schedules, and direct messages in Who was Paged and the accelerated run (BE)

## Scope

**IN**

- The unreachable mark of an Account link after a direct message the messenger could not deliver to the person, its
  clearing, and its reads (C-43.FR-19, FR-4).
- The warnings of Schedules: the On-call's unreachable link, and "A direct message works." beside the text about calls
  (C-43.FR-20, C-27.FR-8).
- The reads that other capabilities revise for direct messages: "Who was Paged" of the dashboard (C-40.FR-6) and the
  accelerated run of the Escalation chains (C-42.FR-8).

**OUT**

- The pages: S-254 (the profile and the editor), S-255 (the Schedule page, the dashboard, the chains' timeline and the
  Route form's warning, whose text alone changes, C-32.FR-17).

## Contracts

- **Schema** (a new migration, expand only; the number is assigned by the orchestrator at dispatch; `schema.md` §4.5;
  `docs/install/versions.md` gets its upgrade note): `account_links.direct_unreachable_at` (`timestamptz`, the business
  clock) and `direct_unreachable_reason` (`bot_blocked`, `account_unavailable` or `direct_messages_not_accepted`), both
  null or both set (`account_links_direct_unreachable_check`); no CHECK is replaced; down drops them.
- **Mark and clear** (`internal/accountlinks/directmessages.go`, `query.sql`): `MarkUnreachable` and
  `ClearUnreachable`, the table's owner's functions, called in the caller's transaction: by delivery when a direct
  message ends with one of the three reasons or is delivered (`internal/delivery/directmessages.go`), by the press path
  of S-248 when a press comes from the link (`internal/delivery/presses.go`), and by `relink` when the account is linked
  again (`accountlinks.go`). The mark is written once per Page, where the direct message ends, so a retry writes
  nothing. A log event `account_link_unreachable` with the messenger, the Connection and the reason, never the account.
- **Reads** (`api/openapi.yaml`; `internal/api/accountlinks.go`, `notificationrules.go`): `AccountLinkDirectMessages`
  answers `unreachable` with its `reason` and `since`; `NotificationRuleAction.account_link` gains `direct_messages`, the
  same object.
- **Schedules** (`internal/schedules/reach.go`, `query.sql`; `internal/api/schedules.go`): `ScheduleWarningKind` gains
  `direct_unreachable`, with `messenger` and `direct_reason` (`DirectUnreachableReason`), for a segment whose On-call's
  rules in effect name an unreachable link in a direct-message action; `ScheduleWarning` and `OnCallReach` gain
  `direct_message_reaches` beside `gateway_reaches`. The rules in effect are read as `notificationrules.Effective`
  reads them, the Organization's when the person follows them, and the qualification is S-245's `Qualify`.
- **Statistics** (`internal/groups/pagestatistics.go`, `query.sql`; `internal/api/alertgroups.go`):
  `PageStatisticsItem.direct_messages_count`; the descriptions of the other counts say "every kind".
- **Play** (`internal/escalation/play.go`; `internal/api/destinations.go`): the entry of the kind `direct_message`
  that S-246 added to `ChainPlayEntry`, with its `messenger` and the reason it would not be sent, gains
  `direct_unreachable_reason`, the link's mark, read with the link as `ruleDirect` reads it.
- **Web fixtures**: the builders of Schedule warnings, the dashboard's people and the play's entries gain the new
  required fields; no page changes.

## Steps

1. Write the migration, `schema.md` and `versions.md`. Check: `make test-integration` runs up, down and up;
   `migrate_test.go`.
2. Write the mark, the clearing and the reads of links and rules. Check: `accountlinks_test.go`, `rules_test.go`,
   `directmessages_integration_test.go` (once per Page, cleared three ways).
3. Write the Schedule warnings. Check: `reach_test.go`, `reach_integration_test.go`, `schedules_test.go`.
4. Write the statistics and the play. Check: `pagestatistics_test.go`, `play_test.go`.
5. Write `test/e2e/direct_message_reach_test.go`. Check: the Verification below.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; FTG=127.0.0.1:18081/_fake
# Anna (scenario 3): rules "Direct message" in Telegram and "Direct message" in Mattermost with no wait between them;
# she blocks the Telegram bot.
curl -s -X PUT $FTG/private/$ANNA_TG -d '{"blocked":true}'
# a new Alert Group Pages her: Telegram ends bot_blocked, Mattermost is delivered
curl -s "${AN[@]}" $API/me/account-links | jq -c '.items[] | {messenger, dm: .direct_messages}'
# {"messenger":"telegram","dm":{"state":"unreachable","reason":"bot_blocked","since":"…"}}
# {"messenger":"mattermost","dm":{"state":"available","reason":null,"since":null}}
curl -s "${A[@]}" "$API/schedules/$S/on-call?from=…&to=…" | jq -c '[.warnings[] | select(.kind=="direct_unreachable") | {messenger, direct_reason}]'
# [{"messenger":"telegram","direct_reason":"bot_blocked"}]
curl -s -X PUT $FTG/private/$ANNA_TG -d '{"blocked":false}'
# the next Page delivers in Telegram: the mark is gone
curl -s "${AN[@]}" $API/me/account-links | jq -r '.items[] | select(.messenger=="telegram") | .direct_messages.state'   # available
# AC-17: an On-call whose Destination cannot mention them, with a direct-message rule
curl -s "${A[@]}" "$API/schedules/$S/on-call?from=…&to=…" | jq -c '[.warnings[] | select(.kind=="unreachable") | .direct_message_reaches]'   # [true]
curl -s "${A[@]}" "$API/page-statistics?from=…&to=…" | jq -c '.items[] | select(.user.login=="anna") | {paged_count, calls_count, direct_messages_count}'
```

`test/e2e/direct_message_reach_test.go` repeats these and adds a press from the blocked link after an unblock, a link
made again, the setting off (`direct_message_reaches` false), and a played chain naming the direct message.

## Open questions

None.

## Notes

- Suggested commit: `feat(accountlinks): mark links that direct messages cannot reach and warn about them`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. The migration number
  is assigned by the orchestrator at dispatch; it replaces no CHECK.
- The play of C-42.FR-8 is S-235's; S-246 teaches it the kind and this story completes it with the unreachable mark
  (plan review of #928).
- An unreachable link stays `available` in a stored action: Muster still tries the next direct message (C-43.FR-19),
  and only the editor stops offering a new action through it (FR-4). The API accepts a new action through such a link,
  since the link qualifies; the editor's offer is the guard.
- "The person's rules for the Schedule's Pages" (C-43.FR-20) is read as their normal or their important rule in
  effect, as C-43.AC-17 says "whose rules include".

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-43.FR-4 | partial | the state of a link in the rules' read; the editor S-254 |
| C-43.FR-19 | partial | the mark, its clearing and its reads; the profile S-254, the Schedule page S-255 |
| C-43.FR-20 | partial | `direct_message_reaches`; the texts S-255 |
| C-43.AC-6 | partial | through the API; the profile and the editor S-254, the Schedule page S-255 |
| C-43.AC-17 | partial | through the API; the page S-255 |
| C-27.FR-8 | partial | revised for L2: the warnings of an unreachable link and "A direct message works."; the page S-255, the text S-256 |
| C-40.FR-6 | partial | revised for L2: the count of direct messages; the table S-255, the text S-256 |
| C-42.FR-8 | partial | revised for L2: the unreachable mark in the play; the kind S-246, the timeline S-255, the text S-256 |
| C-18.FR-10 | partial | revised for L2: the profile's read lists an unreachable link; the page S-254 |

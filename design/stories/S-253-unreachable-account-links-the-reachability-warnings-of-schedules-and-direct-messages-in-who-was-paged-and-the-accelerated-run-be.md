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
  - internal/db/migrations/0087_account_links_direct_unreachable.up.sql
  - internal/db/migrations/0087_account_links_direct_unreachable.down.sql
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - design/db/schema.md
  - docs/install/versions.md
  - internal/accountlinks/accountlinks.go
  - internal/accountlinks/directmessages.go
  - internal/accountlinks/accountlinks_test.go
  - internal/accountlinks/slack_test.go
  - internal/accountlinks/query.sql
  - internal/delivery/delivery.go
  - internal/delivery/directmessages.go
  - internal/delivery/directmessages_integration_test.go
  - internal/delivery/query.sql
  - internal/delivery/rounds_test.go
  - internal/delivery/presses.go
  - internal/delivery/presses_test.go
  - internal/notificationrules/directlinks.go
  - internal/notificationrules/query.sql
  - internal/notificationrules/rules_test.go
  - internal/schedules/reach.go
  - internal/schedules/result.go
  - internal/schedules/reach_test.go
  - internal/schedules/reach_integration_test.go
  - internal/schedules/query.sql
  - internal/groups/pagestatistics.go
  - internal/groups/pagestatistics_test.go
  - internal/groups/statistics_integration_test.go
  - internal/groups/query.sql
  - internal/escalation/play.go
  - internal/escalation/play_test.go
  - internal/api/accountlinks.go
  - internal/api/notificationrules.go
  - internal/api/notificationrules_test.go
  - internal/api/schedules.go
  - internal/api/schedules_test.go
  - internal/api/alertgroups.go
  - internal/api/alertgroups_test.go
  - internal/api/destinations.go
  - internal/logging/events.go
  - web/src/components/schedule-warnings.tsx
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
issue: 938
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

- **Schema** (migration 0087, expand only, after 0086; `schema.md` §4.5;
  `docs/install/versions.md` gets its upgrade note): `account_links.direct_unreachable_at` (`timestamptz`, the business
  clock) and `direct_unreachable_reason` (`bot_blocked`, `account_unavailable` or `direct_messages_not_accepted`), both
  null or both set (`account_links_direct_unreachable_check`). A relink writes `connection_id` even where unchanged.
  A trigger clears both fields and advances the link version on that write, including from a running 0086 replica.
  Store the link revision in `account_links.direct_link_version` and the native bot revision in
  `connections.direct_bot_version`. Only a change of the bot token or endpoint advances the latter. Keep the
  existing `bridge_bot_version` for a Bridge. Each new mark increments `account_links.direct_refusal_version`
  from an initial zero, even for identical reasons and timestamps. For a Bridge, freeze
  `direct_messages.direct_link_version` and `direct_messages.direct_refusal_version` with the first offer
  before HTTP and preserve them across retries and lease recovery. A replay uses those original revisions,
  including unknown ones from an earlier sender. A fresh delivery records the link
  revision of the actual send. Store `direct_messages.direct_bot_version` with the link revision on delivery.
  A rename or Master key rotation does not invalidate a press. A relink
  to the same account and bot still advances the link revision. Earlier senders leave both message revisions
  null. Their verified Commands work as before, but lack the evidence needed to clear a later mark.
  Down removes the additions and preserves the links and Pages. No CHECK is replaced.
- **Mark and clear** (`internal/accountlinks/directmessages.go`, `query.sql`): `MarkUnreachable` and
  `ClearUnreachable`, the table's owner's functions, called in the caller's transaction: by delivery when a direct
  message ends with one of the three reasons or is delivered (`internal/delivery/directmessages.go`), by the press path
  of S-248 after verification (`internal/delivery/presses.go`). Relinking clears through `UpdateAccountLink` as above.
  Lock the Alert Group first, the original Account link `FOR NO KEY UPDATE` next and the message last, both for
  settlement and for a press. An unlink takes the link before the message through `ON DELETE SET NULL`. Never upgrade
  a shared link lock. Keep HTTP outside transactions. Recheck Organization, User, link, Connection, original bot,
  message, lease owner and real expiry after waiting. A stale answer cannot change a new link or another bot's mark.
  A native Connection save can wait on its messenger. Preserve the key share that allows a press during that
  save and conflicts with deletion. Settlement must also let the press through. Read the committed bot revision
  after the link and message locks. Preserve the stronger Bridge press check and recheck the link revision
  on both sends and edits after reading Bridge info.
  Use the delivery worker's existing `DirectContent.Check` transaction to recheck the bot and link revisions
  after client lookup and before every native HTTP request, including Mattermost's intermediate requests and
  Slack's plain retry. A replacement between preparation and lookup defers the attempt without spending a retry.
  Renewing a lease leaves the original offer intact. An edit still requires the delivering bot and original
  account. The Organization switch and the User's Role govern new sends only.
  Before every native edit, including after a deferral, compare the delivered bot revision with the current
  one. A known mismatch fails only the edit with `no_account_link`. Keep the existing edit and Command
  checks for messages from earlier senders without a bot revision.
  A Bridge replay can clear only a mark unchanged since the first offer. A later refusal on the same
  link survives the replay until a fresh delivery or verified press, including a press on that message.
  Neither the replay nor that press can clear the mark of a later relink.
  A refused Command rolls back the clearing. Only a final Page writes the mark, and only after commit log
  `account_link_unreachable` with the messenger, the Connection and the reason, never the account.
- **Reads** (`api/openapi.yaml`; `internal/api/accountlinks.go`, `notificationrules.go`): `AccountLinkDirectMessages`
  answers `unreachable` with its `reason` and `since`; `NotificationRuleAction.account_link` gains `direct_messages`, the
  same object on reads. Extend the existing reason enum. Keep earlier PUT bodies valid. If the Organization disables
  direct messages, retain the mark and answer `unsupported` with `direct_messages_disabled`.
- **Schedules** (`internal/schedules/reach.go`, `query.sql`; `internal/api/schedules.go`): `ScheduleWarningKind` gains
  `direct_unreachable`, with `messenger` and `direct_reason` (`DirectUnreachableReason`), for a segment whose On-call's
  rules in effect name an unreachable link in a direct-message action; `ScheduleWarning` and `OnCallReach` gain
  `direct_message_reaches` beside `gateway_reaches`. The rules in effect are read as `notificationrules.Effective`
  reads them, the Organization's when the person follows them. Read both sequences in bulk, using `Qualify` and
  `BridgePages` with evidence for the current bot. Warn once per affected link per segment even without a Destination,
  including its User, interval and source. Send false explicitly for both reads of `direct_message_reaches`.
- **Statistics** (`internal/groups/pagestatistics.go`, `query.sql`; `internal/api/alertgroups.go`):
  `PageStatisticsItem.direct_messages_count`. Both the counts and `FirstRecordedPage` omit dropped Pages (Not
  delivered without a reason for a call or direct message) and include `no_account_link` even without a
  `direct_messages` row. A Mention still counts when its people have different reasons and no shared one.
- **Play** (`internal/escalation/play.go`; `internal/api/destinations.go`): the entry of the kind `direct_message`
  that S-246 added to `ChainPlayEntry`, with its `messenger` and the reason it would not be sent, gains
  `direct_unreachable_reason` (`DirectUnreachableReason` as in Schedule warnings), separate from a skip.
- **Web fixtures**: keep the builders and the exhaustive Schedule warning switch buildable between stories.
  S-255 supplies the localized texts.

## Steps

1. Write migration 0087, `schema.md` and the recovery instructions in `versions.md`. Check up, down and up with
   existing data, both halves of the constraint and an earlier replica's relink. Expect clean version 87 and
   reject version 88 in `db_test.go` and `migrate_test.go`. Change the OpenAPI contract before its implementation.
2. Write the mark, the clearing and the reads of links and rules. Check: `accountlinks_test.go`, `rules_test.go`,
   `directmessages_integration_test.go` (once per Page, cleared three ways, two concurrent presses on different
   Alert Groups, unlink, relink, replacement bot, an ordinary Connection save, expired lease and no event after
   rollback). Run `TestDirectMessagesTelegramSave` and `TestDirectMessagesBridge` alongside the new live scenario.
   Exercise a client replacement before HTTP in all three native adapters and the next edit round after
   backoff, including rename, Master key rotation and earlier sender controls. Test Bridge replays with
   an unchanged mark, a later refusal at the same business time and a relink, including verified presses,
   fresh deliveries and earlier senders, in the delivery round and integration tests.
3. Write the Schedule warnings. Check: `reach_test.go`, `reach_integration_test.go`, `schedules_test.go`.
4. Write the statistics and the play. Check the period, sorting and dropped Pages in `pagestatistics_test.go`
   and `statistics_integration_test.go`, then the mark in `play_test.go`.
5. Write `test/e2e/direct_message_reach_test.go`. Check: the Verification below.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; FTG=127.0.0.1:18081/_fake
# Anna (scenario 3): rules "Direct message" in Telegram and "Direct message" in Mattermost with no wait between them;
# she blocks the Telegram bot.
curl -s -X PUT $FTG/people/7001 -d '{"blocked":true}'
# a new Alert Group Pages her: Telegram ends bot_blocked, Mattermost is delivered
curl -s "${AN[@]}" $API/me/account-links | jq -c '.items[] | {messenger, dm: .direct_messages}'
# {"messenger":"telegram","dm":{"state":"unreachable","reason":"bot_blocked","since":"…"}}
# {"messenger":"mattermost","dm":{"state":"available","reason":null,"since":null}}
curl -s "${A[@]}" "$API/schedules/$S/on-call?from=…&to=…" | jq -c '[.warnings[] | select(.kind=="direct_unreachable") | {messenger, direct_reason}]'
# [{"messenger":"telegram","direct_reason":"bot_blocked"}]
curl -s -X PUT $FTG/people/7001 -d '{"started":true,"blocked":false}'
# the next Page delivers in Telegram: the mark is gone
curl -s "${AN[@]}" $API/me/account-links | jq -r '.items[] | select(.messenger=="telegram") | .direct_messages.state'   # available
# AC-17: an On-call whose Destination cannot mention them, with a direct-message rule
curl -s "${A[@]}" "$API/schedules/$S/on-call?from=…&to=…" | jq -c '[.warnings[] | select(.kind=="unreachable") | .direct_message_reaches]'   # [true]
curl -s "${A[@]}" "$API/page-statistics?from=…&to=…" | jq -c '.items[] | select(.user.login=="anna") | {paged_count, calls_count, direct_messages_count}'
```

`test/e2e/direct_message_reach_test.go` uses `newDirectFixture` without a Destination. Obtain a real button before
blocking. Test each reason and each clearing path separately, retries, a saved action and a PUT without new fields.
Include a Route with a Destination unable to mention the On-call for AC-17 and a played chain. Check the setting
off (`direct_message_reaches` false) and on. Run `make test-integration` on PostgreSQL 14 and 17 and
`make e2e-go` with one replica and with `E2E_REPLICAS=2`.

## Open questions

None.

## Notes

- Suggested commit: `feat(accountlinks): mark links that direct messages cannot reach and warn about them`.
- The mark and its dependent reads ship together. The path list includes the delivery store and its fake,
  the actual rule queries and their API tests, the Schedule result and warning switch, the statistics integration
  expectations and both schema version checks so this change builds and verifies independently of S-254 and S-255.
  The locked press test double scans the recipient lock and the message separately. The statistics handler test
  checks the complete JSON response, including zero counts.
  The Slack lookup test in the Account links package uses an opaque upstream error to avoid an import cycle
  now that delivery calls Account links. The API test still checks the real limiter error and Retry-After.
  The three native adapters already call the worker after lookup and before every request. Checking revisions
  there keeps the lease, recipient and hold checks together without separate adapter changes.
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

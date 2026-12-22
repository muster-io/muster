---
id: S-250
title: "Pages by direct message through Bridges: the Bridge protocol, the Bridge adapter, muster bridge check and the fake bridge (BE)"
capability: C-43
kind: be
layer: L2
depends_on: [S-248, S-074, S-075, S-076, S-078, S-126, S-212]
covers: [C-43.FR-2, C-43.FR-6, C-43.FR-7, C-43.FR-8, C-43.FR-11, C-43.FR-12, C-43.FR-13, C-43.FR-14, C-43.FR-15, C-43.FR-16, C-43.FR-17, C-43.FR-24, C-43.AC-2, C-43.AC-3, C-43.AC-4, C-43.AC-5, C-43.AC-7, C-43.AC-10, C-22.FR-8, C-22.FR-11, C-22.FR-12, C-22.FR-20, C-22.FR-21, C-22.AC-15, C-23.FR-3]
files_touched:
  - api/bridge.yaml
  - api/openapi.yaml
  - api/bridge-oasdiff-ignore.txt
  - design/db/schema.md
  - docs/install/versions.md
  - internal/accountlinks/accountlinks.go
  - internal/accountlinks/query.sql
  - internal/accountlinks/live_test.go
  - internal/api/connections.go
  - internal/api/connections_test.go
  - internal/archlint/secretleak.go
  - internal/bridge/info.go
  - internal/bridge/info_test.go
  - internal/bridge/client.go
  - internal/bridge/client_test.go
  - internal/bridge/links_test.go
  - internal/bridge/directmessages.go
  - internal/bridge/delivery.go
  - internal/bridge/delivery_test.go
  - internal/bridge/directmessages_test.go
  - internal/bridge/classify.go
  - internal/bridge/events.go
  - internal/bridge/events_test.go
  - internal/bridge/poller_test.go
  - internal/bridge/push_test.go
  - internal/bridge/presses.go
  - internal/bridge/presses_test.go
  - internal/bridge/conformance.go
  - internal/bridge/conformance_test.go
  - internal/cli/bridge.go
  - internal/cli/bridge_test.go
  - internal/connections/bridge.go
  - internal/connections/bridge_test.go
  - internal/connections/connections_test.go
  - internal/connections/query.sql
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - internal/db/migrations/0086_direct_bridge_bot.up.sql
  - internal/db/migrations/0086_direct_bridge_bot.down.sql
  - internal/delivery/delivery.go
  - internal/delivery/directmessages.go
  - internal/delivery/directmessages_integration_test.go
  - internal/delivery/rounds_test.go
  - internal/delivery/query.sql
  - internal/delivery/telegram.go
  - internal/delivery/worker.go
  - internal/delivery/threads.go
  - internal/delivery/presses.go
  - internal/delivery/presses_test.go
  - internal/messages/directmessage.go
  - internal/messages/directmessage_test.go
  - internal/notificationrules/directlinks.go
  - internal/notificationrules/directlinks_test.go
  - internal/notificationrules/query.sql
  - internal/outbound/client.go
  - internal/fakes/fakebridge/fakebridge.go
  - internal/fakes/fakebridge/people.go
  - internal/fakes/fakebridge/events.go
  - internal/fakes/fakebridge/fakebridge_test.go
  - internal/requestlog/mask.go
  - internal/requestlog/requestlog.go
  - internal/requestlog/mask_test.go
  - internal/requestlog/inbound_test.go
  - internal/logging/events.go
  - AGENTS.md
  - test/e2e/direct_messages_bridge_test.go
  - test/e2e/bridge_check_test.go
  - test/e2e/bridge_example_test.go
acceptance:
  - "[C-43.FR-13, C-43.FR-2, C-43.AC-10] `api/bridge.yaml` (MIT, additive in version 1, ADR-0017): `capabilities.direct_messages` gains the optional boolean `pages`; `sendDirectMessage` takes the optional structured `layout` of C-29 and `buttons` with signed action data of at most 64 bytes, answers `message_id`, `replayed` and the direct chat’s `chat_id` (required for Pages, optional for Account link codes); its description no longer says it is offered only with `bot_can_start`; a new operation `editDirectMessage` edits the message; the `forbidden` problem gains the `reason` `bot_blocked` and `account_unavailable`; a `press` made in a direct message names the direct chat and the message id; `make generate-check` and the Redocly lint pass (bidirectional oasdiff as in CI, `links_test.go`, `directmessages_test.go`)."
  - "[C-43.FR-2, C-43.AC-10] A Bridge link qualifies once its Connection's stored `info` offers the messenger role and `direct_messages.pages` with either `bot_can_start` or proof of an inbound link token for this bot (0082): its Account link reads `available` and the action is offered; a bridge that declares `direct_messages` without `pages` stays `unsupported` (`bridge_no_direct_messages`), its links are offered no action and it receives no Page — a stored action through it ends `no_account_link` (`directlinks_test.go`, `accountlinks/live_test.go`, `directmessages_integration_test.go`, `test/e2e/direct_messages_bridge_test.go`). Confirmation, both reads, save, preview, execution and retry agree. Changing bot, relinking by code or losing support invalidates eligibility and keeps the stored action."
  - "[C-43.FR-6, C-43.FR-7, C-43.FR-13, C-43.AC-2, C-43.AC-10, C-43.AC-5] The delivery worker sends a direct message through a qualifying bridge with `sendDirectMessage`, the `Idempotency-Key` `direct/<public_id>`, the `layout` with the lines of C-43.FR-6, the plain `body` beside it, and, when the bridge declares `buttons`, Acknowledge and the Route's Snooze durations; without `buttons`, the plain text with the link and the line on the web UI; Transient answers are retried under the same key, including without buttons and after a lost answer. A low limit drops the longest durations while preserving signed Route indices across retries (0085). The fake bridge lists the message with its layout and buttons at `/_fake/direct-messages` (`directmessages_test.go`, `test/e2e/direct_messages_bridge_test.go`)."
  - "[C-43.FR-11, C-43.FR-12, C-43.FR-17, C-22.FR-8, C-43.AC-5, C-43.AC-7] A bridge's answers end a direct message with the reasons of C-43.FR-17: `forbidden` with `reason` `bot_blocked` `bot_blocked`, with `account_unavailable` `account_unavailable`, without a reason `direct_messages_not_accepted`; `invalid` and `gone` `direct_refused`; an unclassified answer `direct_unknown`; Transient ones past the budget `direct_budget_used`; `rate_limited` holds the Connection whatever its `scope`; a revoked token (401) ends it `direct_refused`. The hold starts on receipt, before recording the request, and covers Root messages and other people on all replicas, isolated per Connection. Nothing becomes Broken (`directmessages_integration_test.go`, `directmessages_test.go`, `test/e2e/direct_messages_bridge_test.go`)."
  - "[C-43.FR-8, C-43.AC-3] The one edit goes through `editDirectMessage` with the edited `layout` and `body` and no buttons; a `gone` answer ends it `failed` (`directmessages_test.go`, `test/e2e/direct_messages_bridge_test.go`)."
  - "[C-43.FR-14, C-43.FR-15, C-43.FR-16, C-22.FR-12, C-43.AC-3, C-43.AC-4] A `press` event in a direct message, polled or pushed, is bound to the direct message by the Connection, the direct chat and the message id, runs the Command as the linked User with the Transport `bridge`, and uses `CheckDirect` and `NoTakeover` for both Commands. Refusals are answered through `answerEvent`; a press by an account linked to another User answers \"This message was not sent to you\", logged as `bridge_press` with `other_user` and its `direct_message` without personal ids. The subject and chat must agree, including where message ids coincide. Stale Snooze indices are refused (`presses_test.go`, `test/e2e/direct_messages_bridge_test.go`)."
  - "[C-22.FR-21, C-43.AC-10] `muster bridge check` reads `pages` and, when it is declared with `bot_can_start` and a `user_lookup`, sends the person of `--handle` a direct message with a `layout` and the buttons of the most bytes a button's data may have, edits it with `editDirectMessage` and checks both answers; without `pages` it reports the step skipped; the check passes against the fake bridge with `pages` on and off (`conformance_test.go`, `test/e2e/bridge_check_test.go`)."
  - "[C-43.FR-24, C-23.FR-3] The Request log masks the person's `user_external_id` and the direct chat of `sendDirectMessage` and `editDirectMessage` before truncation, including URLs, headers, bodies, answers, pushes, polls, presses, errors and logs (`mask_test.go`, `presses_test.go`, lint 5)."
  - "[C-22.FR-20] The marked copies BridgeCapabilities and BridgePressEvent in api/openapi.yaml and generated clients agree with the protocol (TestBridgeSchemaCopies and TestBridgeSchemaCopiesFindDifferences)."
  - "[C-43.FR-2, C-43.FR-11] A slow info refresh cannot authorize sending or editing through an obsolete Connection or an unlinked account. A hold is shared before the Request log write and checked after info for Root messages and replies (directmessages_integration_test.go, directmessages_test.go, rounds_test.go)."
  - "[C-22.FR-11, C-22.AC-15, C-43.FR-16] Poll and push ignore foreign messages before account lookup. An invalid action on a known direct message gets a private answer, in the direct chat when an ephemeral answer or pop-up is unavailable (presses_test.go, fakebridge_test.go, direct_messages_bridge_test.go)."
  - "[C-43.FR-6, C-43.FR-24] CommonMark alone preserves line breaks and a clickable Alert Group link within the limit on send and edit (directmessage_test.go). Lint 5 probes private pushes past the truncation boundary and malformed requests."
  - "[C-43.FR-2, C-43.AC-10] A delayed getInfo cannot replace a peer's withdrawal of Page support at the same Connection version, even when the business clock gives both reads the same time. The cache and the worker use the stored winner (info_test.go, bridge_test.go, directmessages_integration_test.go)."
  - "[C-22.FR-8, C-43.FR-11] A rate_limited problem with HTTP 500 and Retry-After 9 holds the Connection on receipt, before the Request log write, for exactly nine seconds (directmessages_test.go, directmessages_integration_test.go)."
  - "[C-43.FR-7, C-43.AC-2, C-43.AC-5] The first send uses refreshed button support and limits. Newly available buttons appear immediately and a lower limit costs no extra attempt. A retry keeps the original signed Route indices (rounds_test.go, directmessages_integration_test.go)."
  - "[C-43.FR-2, C-43.FR-8, C-43.FR-14, C-43.FR-15] Migration 0086 records the Bridge bot version before the first send. A replacement bot cannot retry a possibly accepted send, edit the original message or use its buttons, even after a switch back. Other Connection changes preserve the binding. Check both binding and dispatch (migrate_test.go, rounds_test.go, directmessages_integration_test.go)."
  - "[C-43.FR-6, C-43.FR-7, C-43.AC-2] After waiting for the Alert Group lock, the worker and adapter use the same current stored info for the layout, body and signed buttons. A change of limits at the same Connection version takes effect on the first request (rounds_test.go)."
  - "[C-43.FR-7, C-43.FR-11, C-43.AC-5] A Connection hold during getInfo defers the first send before saving the bot and buttons. The first POST after the hold uses newly available buttons. A possible replay keeps the original bot, key and Route indices (rounds_test.go, directmessages_integration_test.go)."
  - "[C-43.FR-24, C-23.FR-3] The Request log and poll errors keep opaque cursors private even when a private batch is followed by an ordinary batch or a failed poll. Ordinary events remain visible (client_test.go, mask_test.go)."
  - "[C-22.FR-11, C-22.FR-12, C-43.FR-14] Reject unusable direct chat, message and person identifiers before any lookup. Push returns 400 and poll skips the malformed event and handles the rest of the batch (events_test.go, push_test.go, poller_test.go)."
  - "[C-43.FR-11, C-22.FR-8] A failed hold read after getInfo spends no Root message or Thread reply attempt, even at the retry limit, and cannot make a Destination Broken (rounds_test.go)."
  - "[C-43.FR-14, C-22.FR-11, C-22.FR-12] A verified press on an outstanding Page through the same Connection and bot waits for redelivery without recording the event id. Only the settled message with matching chat, message and signed id can run a Command, even when ids coincide. Foreign messages remain unanswered (presses_test.go, directmessages_integration_test.go)."
  - "[C-22.FR-8, C-43.FR-11] A failed hold read before HTTP cancels the current Publication start and preserves any earlier unanswered start. Recovery and removal of the Destination respect that distinction (rounds_test.go)."
  - "[C-43.FR-2, C-43.FR-8, C-43.FR-12] A rename of the same Bridge Connection before or during info refresh defers an unsent Page or edit without spending its last attempt or erasing retry history. The next worker can deliver it with fresh settings (rounds_test.go, directmessages_integration_test.go)."
  - "[C-43.FR-11, C-43.FR-12] The general error mapping in api/bridge.yaml spells out the direct Page exceptions for Connection holds, Broken Destinations and republication (make lint generate-check)."
  - "[C-22.FR-8, C-43.FR-8, C-43.FR-12] A 407 from a configured proxy stays Transient for a direct Page send or edit, even if its body looks like a Bridge refusal (TestProxyRefused in delivery_test.go)."
  - "[C-22.FR-21, C-43.FR-6, C-43.FR-8] The direct_message_page check sends and edits a Page with the same layout and CommonMark as delivery, including the web prompt only on a send without buttons (TestConformanceDirectPage)."
  - "[C-22.FR-11, C-43.FR-8] message_deleted describes channel messages only. A deleted Page answers gone on edit without affecting a Root message with the same id, and a channel deletion leaves the Page alone (events_test.go, directmessages_integration_test.go)."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 935
---

# S-250. Pages by direct message through Bridges: the Bridge protocol, the Bridge adapter, muster bridge check and the fake bridge (BE)

## Scope

**IN**

- The Bridge protocol's part of C-43, as "What changes elsewhere" lists it: `pages`, the extension of
  `sendDirectMessage`, `editDirectMessage`, the problem's reasons and presses in a direct message, all additive in
  version 1 (ADR-0017).
- The Bridge adapter's `DirectMessenger`, its answers, the presses through `answerEvent`, and Bridge links that qualify
  once their bridge declares `pages` (C-43.FR-2, FR-13).
- `muster bridge check` of the Page support, and the fake bridge's direct messages.

**OUT**

- The Go and Python bridge libraries: S-251, S-252, in their repositories.
- The shared worker, edit trigger and binding are from S-247 and S-248. Enabling Bridge work and holds is in scope. The guide for bridge authors: S-256.

## Contracts

- **Bridge protocol** (`api/bridge.yaml`, changed first, then `internal/bridge/gen/` generated):
  - `capabilities.direct_messages.pages` — optional boolean, false when left out: the bridge accepts a direct message
    with `layout` and, where it declares `buttons`, buttons, and answers its id; a bridge with `bot_can_start` false
    qualifies only with proof of a token sent to the current bot (C-22.FR-15).
  - `DirectMessageInput` gains the optional `layout` (the `Layout` of C-29 with `order`) and `buttons` (the
    `Button` of `postMessage`, with action data within 64 bytes); `body` stays required, the CommonMark of the
    same lines. `DirectMessageSent` gains `chat_id`, the direct chat, required for Pages only, since S-246 keeps the chat and the
    message id of every sent direct message and binds a press by both; a bridge that predates it sends direct messages
    only for Account link codes, whose answer Muster reads without a chat, so no bridge in use breaks, and the check
    fails a bridge with `pages` that leaves it out.
  - `sendDirectMessage`'s description, "Offered when `capabilities.direct_messages` is declared with `bot_can_start`",
    becomes: offered when `direct_messages` is declared — with `bot_can_start` for the codes of Account links to a
    person who never wrote to the bot, with `pages` for Pages to a person linked through the bot, whatever
    `bot_can_start` says.
  - `editDirectMessage` (`PUT /v1/direct-messages/{message_id}`, tag People, offered with `pages`): the URL carries the message id separately from the body of `chat_id`, `body`
    and `layout`, no buttons; answers `204`, `404` `gone` for a message that no longer exists.
  - `client_test.go` checks the masked Account link code and person id. The 403 response uses `DirectMessageProblem`, a copy of `Problem` whose `reason` adds `bot_blocked` and `account_unavailable`, for `forbidden` on `sendDirectMessage`.
  - The `press` event gains `direct_chat_id`, set exactly for a press in a direct message, whose `message_id` is the
    one `sendDirectMessage` answered (C-22.FR-12).
- **Info** (`internal/bridge/info.go`): `pages` read and stored with the `info` of the Connection; `Qualify` in
  `internal/notificationrules/directlinks.go` (S-245) accepts a Bridge link whose Connection's stored `info` declares it
  and the messenger role, with bot initiation or a current inbound token. All reads compare the proof to the bot version, else `bridge_no_direct_messages`.
- **Adapter** (`internal/bridge/directmessages.go`, `client.go`, `classify.go`): `SendDirect` with the
  `Idempotency-Key` `direct/<public_id>`, which every retry keeps, and `replayed` taken as the first answer;
  `EditDirect`; the mapping of C-22.FR-8 gains the rows of the reasons above, and a `rate_limited` of a direct message
  holds the Connection whatever its `scope` (C-43.FR-11).
- **Database** (0086): `direct_messages.bridge_bot_version` records `connections.bridge_bot_version`
  (0082) with the first attempted send. A Bridge retry, edit or press requires the original bot.
  Other messengers leave the column null.
- **Presses** (`internal/bridge/events.go`, `presses.go`): a `press` with `direct_chat_id` and the subject `d` goes to
  `DirectBinding` (S-248); answers through `answerEvent` (C-43.FR-16); `bridge_press` gains the outcome `other_user`
  and the attribute `direct_message`, the direct message's `public_id`, empty for a press on any other message.
- **Check** (`internal/bridge/conformance.go`): the step `direct_message_page`, after `direct_message`, with the person
  of `--handle`; skipped, as `direct_message` is, when `pages` is not declared, when `bot_can_start` is false (the
  check's person never wrote to the bot), when `user_lookup` is `none`, without a handle and when no person was found;
  it fails a `pages` answer without `chat_id`.
- **Fake bridge** (`internal/fakes/fakebridge/`): `pages` in its `info`, set through `/_fake/config` with the other
  capabilities; the direct messages and their edits with `layout` and buttons at `/_fake/direct-messages`; a press in a
  direct message through the existing `POST /_fake/press` (`message_id`, `user_id`, `button`), reported with the
  message's `direct_chat_id`; `PUT /_fake/config` replaces `capabilities` as a whole, as today; faults with the new reasons. AGENTS.md's paragraph
  on the fake bridge names them.
- **Request log** (`internal/requestlog/mask.go`): `user_external_id` and `chat_id` of the two operations masked as
  `sendNotification`'s contact is (C-23.FR-3 as revised).

## Steps

1. Extend the protocol first, regenerate and check the old code response. Run Redocly, both directions of
   oasdiff as in CI and `links_test.go`. Align the library contracts with the URL and optional interface.
2. Write the info, the qualification and the fake bridge. Check: `info_test.go`, `directlinks_test.go`,
   `fakebridge_test.go`, `accountlinks/live_test.go` (including a change of bot and relinking).
3. Enable Bridge sends and edits in the existing worker and all its wake, count and claim queries. Use the
   Connection without a Destination, recheck after waiting and use its shared hold. Pass the business clock from
   the Connection into the Bridge client to date a 429 before a slow Request log write. Check `directmessages_test.go`
   and `directmessages_integration_test.go` for retries, lost answers, original Snooze indices and support loss. Check shortened layout parity in `messages/directmessage_test.go`.
4. Write the presses, the check and the masking. Check: `presses_test.go`, `conformance_test.go`, `mask_test.go`, lint 5 (including an oversized valid push and malformed payload masking), and the exact CLI output in `cli/bridge_test.go`.
5. Exercise poll and push and the check, including the pinned example’s exact steps. Check: the Verification below.

6. Check both specs, regenerate, then test private answer fallback and CommonMark rendering. Bind a direct
   chat and message to the Connection before resolving the person. Exercise foreign presses in both modes.
7. After a slow info read, validate the current Connection, recipient and lease before HTTP.
   Check the run, Organization switch and User eligibility only for a send. As in S-248, a delivered
   Page still gets its one edit after a demotion or the switch being turned off. Check both changes
   before and during refresh and on recovery from a stale client.
   Share holds before the recorder runs and check them after refresh for sends, edits and replies. Exercise
   these waits on two workers with deterministic barriers and check lease or read failures in worker unit tests. Extend the Request log probes and run lint 5.
8. Guard the stored info against a concurrent read, since two replicas can read different capabilities for
   one Connection version. Check overlapping reads through the cache and the Connection store. Classify a
   Bridge problem before the recorder can block, including a rate limit on a 500. Exercise the hold on two
   workers. Choose and save the first buttons after refreshing info, then check both changes of support
   and limits on the first request and the signed indices after a lost answer.
9. Expand the schema to keep the original bot across attempts. Check token and URL changes before
   retries, edits and presses, including changes during a request and before the Command commits.
   Read the stored info again under the Alert Group lock and check the Connection hold before
   recording the first offer. Exercise changed limits and a held first send in the worker tests.
10. Check successive poll batches, including a cursor echoed in a failure. Reject malformed private
    identifiers on push and poll. Exercise a failed hold read after refreshing info on the last
    provider attempt. Use the existing event retry on a signed press arriving before its send settles
    and check redelivery, duplicate event ids, colliding message ids and foreign presses.
11. Clarify the direct Page exceptions in the protocol and regenerate. Exercise recovery and removal
    after a failed hold read with and without an earlier unanswered Publication. Rename the Connection
    during preparation of a send and an edit on the last attempt and check the next worker succeeds.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; FBR=127.0.0.1:18094/_fake
# alice linked through "Example Bridge" (S-076); without pages his link is unsupported:
curl -s "${P[@]}" $API/me/account-links | jq -c '.items[] | select(.messenger=="bridge") | .direct_messages.state'   # "unsupported"
# PUT /_fake/config replaces capabilities as a whole, so send the current ones with pages added (buttons kept)
C=$(curl -s $FBR/config | jq -c '.capabilities | .direct_messages = {bot_can_start: true, pages: true}')
curl -s -X PUT $FBR/config -d '{"capabilities":'"$C"'}'
# check the Connection again so that Muster stores the new info, then:
curl -s "${P[@]}" $API/me/account-links | jq -c '.items[] | select(.messenger=="bridge") | .direct_messages.state'   # "available"
# alice's important rule: "Direct message" through the Bridge link; a new Alert Group G Pages him
curl -s $FBR/direct-messages | jq -c '.[-1] | {key: .key, blocks: .layout.order, buttons: [.buttons[].label]}'
# {"key":"direct/DM…","blocks":[…],"buttons":["Acknowledge","Snooze 1h",…]}
M=$(curl -s $FBR/direct-messages | jq -r '.[-1].id')
# POST /_fake/press takes {message_id, user_id, button}; on a direct message the fake reports direct_chat_id itself
curl -s -X POST $FBR/press -d '{"message_id":"'$M'","user_id":"u-alice","button":"Acknowledge"}' > /dev/null
curl -s "${A[@]}" $API/alert-groups/$G | jq -r .status                                         # acknowledged
curl -s $FBR/direct-messages | jq '.[-1].edits | length'                                       # 1
T=$(mktemp); trap 'rm -f "$T"' EXIT; printf %s muster-dev-bridge-token-b > "$T"
./bin/muster bridge check http://127.0.0.1:18094 --token-file "$T" --channel ch-alerts --handle alice --no-interactive | grep direct_message_page
# PASS direct_message_page
```

Use the direct message’s `id` as the `message_id` in a press. A failed edit uses a `gone` problem. Script problems with
`application/problem+json`. The e2e tests repeat these and add `forbidden` with each reason, a Transient answer retried under the same key, a
bridge without `buttons`, and the check against the fake bridge with `pages` off (`SKIP`).

## Open questions

None.

## Notes

- Suggested commit: `feat(bridge): page people by direct message through bridges that declare it`.
- Implementation starts after the tag of 0.2.0. These capabilities ship in 0.2.x patch releases.
  The expand migration 0086 is needed because a new bot on the same Connection can reuse a direct
  chat and message id. The Connection configuration version also changes on unrelated updates.
- The libraries' copy checks fail on their `master` from this story's merge until S-251 and S-252 merge; that failure
  is expected, as for S-212.
- What an edit through a bridge does depends on its messenger (C-43.FR-8, Pending); the fake bridge records it, and
  the documentation (S-256) tells bridge authors to edit without a notification where the messenger allows it.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-43.FR-2 | partial | Bridge links count with `pages`; the rest S-245, S-246 |
| C-43.FR-6 | partial | the `layout` and `body` of a bridge |
| C-43.FR-7 | partial | the buttons where the bridge declares them, plain text otherwise |
| C-43.FR-8 | partial | `editDirectMessage` |
| C-43.FR-11 | partial | `rate_limited` holds the Connection |
| C-43.FR-12 | partial | a bridge's answers |
| C-43.FR-13 | partial | Muster's side of the Bridge; the libraries S-251, S-252 |
| C-43.FR-14 | partial | a press in a bridge's direct message |
| C-43.FR-15 | partial | Bridges |
| C-43.FR-16 | partial | `answerEvent` |
| C-43.FR-17 | partial | a bridge's reasons |
| C-43.FR-24 | partial | the Request log for Bridges |
| C-43.AC-2 | partial | Bridges |
| C-43.AC-3 | partial | Bridges |
| C-43.AC-4 | partial | Bridges |
| C-43.AC-5 | partial | the retries under one `Idempotency-Key` |
| C-43.AC-7 | partial | Bridges |
| C-43.AC-10 | partial | the protocol, the qualification and the check; the libraries S-251, S-252 |
| C-22.FR-11 | partial | bind a press before looking up the account |
| C-22.FR-20 | partial | copy the added fields into the API |
| C-22.AC-15 | partial | ignore a foreign direct message on poll and push |
| C-22.FR-8 | partial | revised for L2: the rows of a direct message; the text S-256 |
| C-22.FR-12 | partial | revised for L2: a press bound to a direct message; the text S-256 |
| C-22.FR-21 | partial | revised for L2: the check of the Page support |
| C-23.FR-3 | partial | revised for L2: the bridge's ids masked |

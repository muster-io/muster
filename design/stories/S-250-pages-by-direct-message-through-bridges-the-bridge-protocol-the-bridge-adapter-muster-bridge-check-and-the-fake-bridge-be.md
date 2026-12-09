---
id: S-250
title: "Pages by direct message through Bridges: the Bridge protocol, the Bridge adapter, muster bridge check and the fake bridge (BE)"
capability: C-43
kind: be
layer: L2
depends_on: [S-248, S-074, S-075, S-076, S-078, S-126, S-212]
covers: [C-43.FR-2, C-43.FR-6, C-43.FR-7, C-43.FR-8, C-43.FR-11, C-43.FR-12, C-43.FR-13, C-43.FR-14, C-43.FR-15, C-43.FR-16, C-43.FR-17, C-43.FR-24, C-43.AC-2, C-43.AC-3, C-43.AC-4, C-43.AC-5, C-43.AC-7, C-43.AC-10, C-22.FR-8, C-22.FR-12, C-22.FR-21, C-23.FR-3]
files_touched:
  - api/bridge.yaml
  - internal/bridge/info.go
  - internal/bridge/info_test.go
  - internal/bridge/client.go
  - internal/bridge/client_test.go
  - internal/bridge/directmessages.go
  - internal/bridge/directmessages_test.go
  - internal/bridge/delivery.go
  - internal/bridge/classify.go
  - internal/bridge/classify_test.go
  - internal/bridge/events.go
  - internal/bridge/presses.go
  - internal/bridge/presses_test.go
  - internal/bridge/conformance.go
  - internal/bridge/conformance_test.go
  - internal/notificationrules/directlinks.go
  - internal/notificationrules/directlinks_test.go
  - internal/notificationrules/query.sql
  - internal/fakes/fakebridge/fakebridge.go
  - internal/fakes/fakebridge/messages.go
  - internal/fakes/fakebridge/events.go
  - internal/fakes/fakebridge/fakebridge_test.go
  - internal/requestlog/mask.go
  - internal/requestlog/mask_test.go
  - internal/logging/events.go
  - AGENTS.md
  - test/e2e/direct_messages_bridge_test.go
  - test/e2e/bridge_check_test.go
acceptance:
  - "[C-43.FR-13, C-43.FR-2, C-43.AC-10] `api/bridge.yaml` (MIT, additive in version 1, ADR-0017): `capabilities.direct_messages` gains the optional boolean `pages`; `sendDirectMessage` takes the optional structured `layout` of C-29 and `buttons` with signed action data of at most 64 bytes, still answers `message_id` and `replayed` and may add the direct chat's `chat_id`; a new operation `editDirectMessage` edits the message; the `forbidden` problem gains the `reason` `bot_blocked` and `account_unavailable`; a `press` made in a direct message names the direct chat and the message id; `make generate-check` and the Redocly lint pass (`spec` checks of `make lint`, `client_test.go`)."
  - "[C-43.FR-2, C-43.AC-10] A Bridge link qualifies once its Connection's stored `info` declares `direct_messages` with `pages` true: its Account link reads `available` and the action is offered; a bridge that declares `direct_messages` without `pages` stays `unsupported` (`bridge_no_direct_messages`), its links are offered no action and it receives no Page — a stored action through it ends `no_account_link` (`directlinks_test.go`, `test/e2e/direct_messages_bridge_test.go`)."
  - "[C-43.FR-6, C-43.FR-7, C-43.FR-13, C-43.AC-2, C-43.AC-10, C-43.AC-5] The delivery worker sends a direct message through a qualifying bridge with `sendDirectMessage`, the `Idempotency-Key` `direct/<public_id>`, the `layout` with the lines of C-43.FR-6, the plain `body` beside it, and, when the bridge declares `buttons`, Acknowledge and the Route's Snooze durations; without `buttons`, the plain text with the link and the line on the web UI; Transient answers are retried under the same key; the fake bridge lists the message with its layout and buttons at `/_fake/direct-messages` (`directmessages_test.go`, `test/e2e/direct_messages_bridge_test.go`)."
  - "[C-43.FR-11, C-43.FR-12, C-43.FR-17, C-22.FR-8, C-43.AC-5, C-43.AC-7] A bridge's answers end a direct message with the reasons of C-43.FR-17: `forbidden` with `reason` `bot_blocked` `bot_blocked`, with `account_unavailable` `account_unavailable`, without a reason `direct_messages_not_accepted`; `invalid` and `gone` `direct_refused`; an unclassified answer `direct_unknown`; Transient ones past the budget `direct_budget_used`; `rate_limited` holds the Connection whatever its `scope`; nothing makes a Destination or the Connection Broken (`classify_test.go`, `test/e2e/direct_messages_bridge_test.go`)."
  - "[C-43.FR-8, C-43.AC-3] The one edit goes through `editDirectMessage` with the edited `layout` and `body` and no buttons; a `gone` answer ends it `failed` (`directmessages_test.go`, `test/e2e/direct_messages_bridge_test.go`)."
  - "[C-43.FR-14, C-43.FR-15, C-43.FR-16, C-22.FR-12, C-43.AC-3, C-43.AC-4] A `press` event in a direct message, polled or pushed, is bound to the direct message by the Connection, the direct chat and the message id, runs the Command as the linked User with the Transport `bridge`, and is answered through `answerEvent`; a press by an account linked to another User answers \"This message was not sent to you\", logged as `bridge_press` with `not_recipient` (`presses_test.go`, `test/e2e/direct_messages_bridge_test.go`)."
  - "[C-22.FR-21, C-43.AC-10] `muster bridge check` reads `pages` and, when it is declared, sends the person of `--handle` a direct message with a `layout` and the buttons of the most bytes a button's data may have, edits it with `editDirectMessage` and checks both answers; without `pages` it reports the step skipped; the check passes against the fake bridge with `pages` on and off (`conformance_test.go`, `test/e2e/bridge_check_test.go`)."
  - "[C-43.FR-24, C-23.FR-3] The Request log masks the person's `user_external_id` and the direct chat of `sendDirectMessage` and `editDirectMessage` in requests and answers, as a gateway's contact is (`mask_test.go`)."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: null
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
- The worker, the edit's trigger and the binding: S-247, S-248. The guide for bridge authors: S-256.

## Contracts

- **Bridge protocol** (`api/bridge.yaml`, changed first, then `internal/bridge/gen/` generated):
  - `capabilities.direct_messages.pages` — optional boolean, false when left out: the bridge accepts a direct message
    with `layout` and, where it declares `buttons`, buttons, and answers its id; a bridge with `bot_can_start` false
    still qualifies, as every link through it was made by a token the person sent to the bot (C-22.FR-15).
  - `DirectMessageInput` gains the optional `layout` (the `Layout` of C-29 with `order`) and `buttons` (the
    `ButtonInput` of `postMessage`, with action data within 64 bytes); `body` stays required, the CommonMark of the
    same lines. `DirectMessageSent` gains the optional `chat_id` of the direct chat.
  - `editDirectMessage` (`PUT /v1/direct-messages/{message_id}`, tag People, offered with `pages`): `chat_id`, `body`
    and `layout`, no buttons; answers `204`, `404` `gone` for a message that no longer exists.
  - `Problem.reason` gains `bot_blocked` and `account_unavailable`, for `forbidden` on `sendDirectMessage`.
  - The `press` event gains `direct_chat_id`, set exactly for a press in a direct message, whose `message_id` is the
    one `sendDirectMessage` answered (C-22.FR-12).
- **Info** (`internal/bridge/info.go`): `pages` read and stored with the `info` of the Connection; `Qualify` in
  `internal/notificationrules/directlinks.go` (S-245) accepts a Bridge link whose Connection's stored `info` declares it
  (`query.sql` reads it), else `bridge_no_direct_messages`.
- **Adapter** (`internal/bridge/directmessages.go`, `delivery.go`, `client.go`, `classify.go`): `SendDirect` with the
  `Idempotency-Key` `direct/<public_id>`, which every retry keeps, and `replayed` taken as the first answer;
  `EditDirect`; the mapping of C-22.FR-8 gains the rows of the reasons above, and a `rate_limited` of a direct message
  holds the Connection whatever its `scope` (C-43.FR-11).
- **Presses** (`internal/bridge/events.go`, `presses.go`): a `press` with `direct_chat_id` and the subject `d` goes to
  `DirectBinding` (S-248); answers through `answerEvent` (C-43.FR-16); `bridge_press` gains `not_recipient`.
- **Check** (`internal/bridge/conformance.go`): the step `direct_message_page`, after `direct_message`, with the person
  of `--handle`; skipped without `pages` or without a handle.
- **Fake bridge** (`internal/fakes/fakebridge/`): `pages` in its `info`, set through `/_fake/config` with the other
  capabilities; the direct messages and their edits with `layout` and buttons at `/_fake/direct-messages`; a press in a
  direct message through `POST /_fake/press` with `direct_chat_id`; faults with the new reasons. AGENTS.md's paragraph
  on the fake bridge names them.
- **Request log** (`internal/requestlog/mask.go`): `user_external_id` and `chat_id` of the two operations masked as
  `sendNotification`'s contact is (C-23.FR-3 as revised).

## Steps

1. Write the protocol's parts. Check: `make generate-check`, `make lint` (Redocly), `client_test.go`.
2. Write the info, the qualification and the fake bridge. Check: `info_test.go`, `directlinks_test.go`,
   `fakebridge_test.go`.
3. Write the adapter's send, edit and mapping. Check: `directmessages_test.go`, `classify_test.go`.
4. Write the presses, the check and the masking. Check: `presses_test.go`, `conformance_test.go`, `mask_test.go`.
5. Write the two e2e tests. Check: the Verification below.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; FBR=127.0.0.1:18094/_fake
# ivan linked through "Example Bridge" (S-076); without pages his link is unsupported:
curl -s "${P[@]}" $API/me/account-links | jq -c '.items[] | select(.messenger=="bridge") | .direct_messages.state'   # "unsupported"
curl -s -X POST $FBR/config -d '{"capabilities":{"direct_messages":{"bot_can_start":true,"pages":true}}}'
# check the Connection again so that Muster stores the new info, then:
curl -s "${P[@]}" $API/me/account-links | jq -c '.items[] | select(.messenger=="bridge") | .direct_messages.state'   # "available"
# ivan's important rule: "Direct message" through the Bridge link; a new Alert Group G Pages him
curl -s $FBR/direct-messages | jq -c '.[-1] | {key: .idempotency_key, blocks: .layout.order, buttons: [.buttons[].label]}'
# {"key":"direct/DM…","blocks":[…],"buttons":["Acknowledge","Snooze 1h",…]}
curl -s -X POST $FBR/press -d '{"user":"u-ivan","direct_chat_id":"'$C'","message_id":"'$M'","button":"Acknowledge"}' > /dev/null
curl -s "${A[@]}" $API/alert-groups/$G | jq -r .status                                         # acknowledged
curl -s $FBR/direct-messages | jq '.[-1].edits | length'                                       # 1
echo -n muster-dev-bridge-token > /tmp/bt
./bin/muster bridge check http://127.0.0.1:18094 --token-file /tmp/bt --channel demo --handle ivan | grep direct_message_page
# PASS direct_message_page
```

The e2e tests repeat these and add `forbidden` with each reason, a Transient answer retried under the same key, a
bridge without `buttons`, and the check against the fake bridge with `pages` off (`SKIP`).

## Open questions

None.

## Notes

- Suggested commit: `feat(bridge): page people by direct message through bridges that declare it`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. No migration.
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
| C-22.FR-8 | partial | revised for L2: the rows of a direct message; the text S-256 |
| C-22.FR-12 | partial | revised for L2: a press bound to a direct message; the text S-256 |
| C-22.FR-21 | partial | revised for L2: the check of the Page support |
| C-23.FR-3 | partial | revised for L2: the bridge's ids masked |

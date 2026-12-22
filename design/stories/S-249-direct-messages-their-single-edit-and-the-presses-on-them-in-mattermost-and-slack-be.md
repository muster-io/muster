---
id: S-249
title: Direct messages, their single edit and the presses on them in Mattermost and Slack (BE)
capability: C-43
kind: be
layer: L2
depends_on: [S-248, S-061, S-099, S-100, S-101, S-102]
covers: [C-43.FR-6, C-43.FR-7, C-43.FR-8, C-43.FR-11, C-43.FR-12, C-43.FR-13, C-43.FR-14, C-43.FR-15, C-43.FR-16, C-43.FR-17, C-43.FR-24, C-43.AC-2, C-43.AC-3, C-43.AC-4, C-43.AC-5, C-43.AC-7, C-13.FR-5, C-24.FR-8, C-23.FR-3]
files_touched:
  - internal/delivery/query.sql
  - internal/delivery/delivery.go
  - internal/delivery/attempts.go
  - internal/delivery/worker.go
  - internal/delivery/worker_test.go
  - internal/delivery/gate_test.go
  - internal/delivery/telegram.go
  - internal/delivery/threads.go
  - internal/delivery/directmessages.go
  - internal/delivery/directmessages_integration_test.go
  - internal/delivery/rounds_test.go
  - internal/telegram/directmessages.go
  - internal/telegram/directmessages_test.go
  - internal/connections/connections.go
  - internal/connections/slack.go
  - internal/runtime/runtime.go
  - internal/runtime/runtime_test.go
  - internal/archlint/secretleak.go
  - internal/messages/message.go
  - internal/messages/directmessage.go
  - internal/messages/directmessage_test.go
  - internal/mattermost/directmessages.go
  - internal/mattermost/directmessages_test.go
  - internal/mattermost/client.go
  - internal/mattermost/classify.go
  - internal/mattermost/adapter.go
  - internal/mattermost/callback.go
  - internal/mattermost/callback_test.go
  - internal/slack/directmessages.go
  - internal/slack/directmessages_test.go
  - internal/slack/client.go
  - internal/slack/classify.go
  - internal/slack/classify_test.go
  - internal/slack/adapter.go
  - internal/slack/callback.go
  - internal/slack/presses.go
  - internal/slack/presses_test.go
  - internal/slack/answers.go
  - internal/slack/links.go
  - internal/slack/links_test.go
  - internal/fakes/fakemattermost/fakemattermost.go
  - internal/fakes/fakemattermost/posts.go
  - internal/fakes/fakemattermost/presses.go
  - internal/fakes/fakemattermost/fakemattermost_test.go
  - internal/fakes/fakeslack/messages.go
  - internal/fakes/fakeslack/people.go
  - internal/fakes/fakeslack/presses.go
  - internal/fakes/fakeslack/fakeslack_test.go
  - internal/requestlog/inbound.go
  - internal/requestlog/requestlog.go
  - internal/requestlog/mask.go
  - internal/requestlog/mask_test.go
  - internal/logging/events.go
  - AGENTS.md
  - test/e2e/direct_message_pages_test.go
  - test/e2e/direct_messages_mattermost_test.go
  - test/e2e/direct_messages_slack_test.go
acceptance:
  - "[C-43.FR-13, C-43.FR-6, C-43.FR-7, C-43.AC-2] Through a Mattermost Connection the delivery worker reads the person with `GET /api/v4/users/{user_id}` before the send — never before the edit —, opens the direct channel with `POST /api/v4/channels/direct` for the bot's and the person's ids, and posts there an interactive attachment with the lines of C-43.FR-6, the buttons Acknowledge and one Snooze per duration of the Route, and the Connection's callback address; the fake Mattermost server records the post in the direct channel of the person, with no label or annotation of the Alert Group (`directmessages_test.go` of `mattermost`, `test/e2e/direct_messages_mattermost_test.go`)."
  - "[C-43.FR-13, C-43.FR-6, C-43.FR-7, C-43.AC-2] Through a Slack Connection it calls `chat.postMessage` with `channel` the person's `U…` id and Block Kit blocks — the lines, an Acknowledge button and the Snooze menu of the Route's durations —, and keeps the `D…` channel and `ts` it answers; the fake Slack server records the message in the person's direct chat (`directmessages_test.go` of `slack`, `test/e2e/direct_messages_slack_test.go`)."
  - "[C-43.FR-12, C-43.FR-13, C-43.FR-17, C-13.FR-5, C-24.FR-8, C-43.AC-5] Mattermost: a person whose `delete_at` is above 0 ends `account_unavailable` unsent, and so does `400` `api.channel.create_direct_channel.invalid_user.app_error`; a refusal of the direct channel for the bot's permissions ends `direct_messages_not_accepted`. Slack: `messages_tab_disabled` and `cannot_dm_bot` end `direct_messages_not_accepted`, `user_not_found`, `channel_not_found` and a scripted deactivated recipient (Pending) end `account_unavailable`. `account_inactive` remains a token failure. Other Fatal answers end `direct_refused`, unknown ones `direct_unknown`, Transient ones past the budget `direct_budget_used`; each records `page_not_delivered` once (`classify_test.go`, `directmessages_test.go` of both, `test/e2e/direct_messages_*_test.go`)."
  - "[C-43.FR-11, C-43.FR-12, C-43.AC-5, C-43.AC-7] A RetryAfter of either, including each of the three Mattermost requests, holds the Connection for other people and Root messages on every replica, leaves another Connection free, and a direct message's answer never makes a Destination or the Connection Broken nor raises an Internal alert (`directmessages_test.go` of both, `directmessages_integration_test.go`, `test/e2e/direct_messages_*_test.go`)."
  - "[C-43.FR-8, C-43.AC-3] The one edit: Mattermost updates the post with the edited lines and no actions; Slack calls `chat.update` with the `D…` channel and the `ts`, without the actions block; a deleted message ends the edit `failed` (`directmessages_test.go` of both, `test/e2e/direct_messages_*_test.go`)."
  - "[C-43.FR-14, C-43.AC-3] A press on Acknowledge calls Mattermost's integration URL with the direct channel and the post, or arrives as Slack's `block_actions` with the `D…` channel and the message's `ts`, in Socket Mode and over HTTP against the fake server; it is bound to the direct message by the Connection, the chat and the message id, runs Acknowledge as the linked User with the Transport `mattermost` or `slack`, and the message is then edited once (`callback_test.go`, `presses_test.go` of `slack`, `test/e2e/direct_messages_*_test.go`)."
  - "[C-43.FR-15, C-43.FR-16, C-43.AC-4] The refusals of C-43.FR-15 are answered privately: in Mattermost as C-13.FR-4 answers a press on a Root message — an ephemeral post without `root_id`, or with a bot of the role Member the answer's `ephemeral_text`, which the server shows in the thread of the pressed post —; in Slack through the press's `response_url`, in the direct chat; a press from an account linked to another User answers \"This message was not sent to you\" and is logged with the outcome `other_user` (`callback_test.go`, `presses_test.go` of `slack`, `test/e2e/direct_messages_*_test.go`)."
  - "[C-43.FR-24, C-23.FR-3] The Request log masks the person's Mattermost user id in `GET /api/v4/users/{user_id}` and in the body of `POST /api/v4/channels/direct`, and the Slack `U…` id and the `D…` channel of a direct message in `chat.postMessage` and `chat.update`, in requests and answers. This includes private presses, their answers, URLs, headers, errors and echoes before truncation, while ordinary channel diagnostics remain available (`mask_test.go`, lint 5, both e2e tests)."
  - "[C-43.FR-11, C-43.AC-2, C-43.AC-7] The same worker wakes for, counts and claims sends and edits on each supported Connection without a Destination. TestDirectMessagePages proves that the Mattermost Page was delivered while Telegram still waits, including overdue actions and stopping the run."
  - "[C-43.FR-14, C-43.FR-15, C-43.AC-4] Only the exact chat and message on the Connection and the original Account link authorize a press. Reject a wrong Mattermost callback secret, a changed Snooze duration and an attempt to take over an owned Alert Group with either button (callback and press tests, integration and e2e)."
  - "[C-43.FR-11, C-43.AC-7] A Root message already prepared by another replica when a private send gets a 429 waits for the shared deadline without calling the messenger, recording a start or spending an attempt. Check again before an edit, Thread reply and plain retry (TestIntegrationDirectNativePreparedHold and worker tests)."
  - "[C-43.FR-11, C-43.AC-7] While a Root message or Thread reply has a 429 awaiting settlement, a Page and its edit wait without spending a token or an attempt. A hold committed during a Mattermost lookup or channel creation stops the next request. Slow Request log writes never extend a hold or revive an expired one (rounds_test.go)."
  - "[C-43.FR-6, C-43.FR-8, C-24.FR-8] A Slack markup rejection gets one resend as plain text within 3,000 bytes, on send and edit. Both forms retain the complete Alert Group link and number, status and Route even with long escaped names. A plain Page offers no actions and cannot authorize a press (directmessages_test.go, rounds_test.go and integration)."
  - "[C-43.FR-8, C-43.FR-11, C-43.FR-13, C-43.FR-24, C-43.AC-3, C-43.AC-7] A change during the Connection lookup or a Mattermost request prevents a stale send or edit. TestIntegrationDirectMattermostInFlight and TestIntegrationDirectNativeLookup pause at those boundaries. TestDirectNativeBeforeRequest checks loss of the lease, original Account link, permission and holds without charging a second token or attempt."
  - "[C-43.FR-24, C-23.FR-3] A refused Slack press with conflicting or repeated channel fields retains the privacy of the original payload in each outbound answer and the slack_press log, including echoed addresses. TestDirectMessagePressPrivacy also checks that ordinary channel diagnostics remain available."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 934
---

# S-249. Direct messages, their single edit and the presses on them in Mattermost and Slack (BE)

## Scope

**IN**

- `DirectMessenger` for the Mattermost and Slack adapters: the send with the buttons, the one edit, the answers and
  their reasons, and the holds of a RetryAfter (C-43.FR-6 to FR-8, FR-11 to FR-13, FR-17).
- The presses on a direct message in both, bound by S-248's `DirectBinding`, with the refusals and the private answers
  (C-43.FR-14 to FR-16), in both of Slack's event modes.
- The fake servers' people, direct chats and faults, and the masking of the Request log.

**OUT**

- The existing rank, spacing, leases and Page settlement of S-247 stay unchanged. The edit's trigger and `NoTakeover`: S-248.
- Bridges: S-250. The unreachable mark: S-253.

## Contracts

- **Delivery and runtime**. Use the Connection type at preparation for adapter selection. The next wake, counts
  and claims for both sends and edits include Telegram, Mattermost and Slack only, even without any Destination.
  Keep the existing lock order and lease checks, re-read eligibility and the exact Account link after waiting,
  and make HTTP calls outside the transaction. Store the returned chat and message ids. Only Telegram equates
  the account with the chat, waits for a pending Telegram press and uses a chat hold. Other RetryAfter answers
  hold the shared Connection bucket, including for a Root message and another recipient on another replica.
  A delivery or Thread reply may already have taken a token when a different replica received the answer.
  Read the persisted hold at its turn, including a retry without markup, without locking across a call.
  If the round already holds a prepared Root message or Thread reply, the shared `heldCall` in
  `telegram.go` also checks the Mattermost or Slack Connection. Wait for the later deadline without
  applying a Destination's longer hold to the whole Connection (`TestGateNativePreparedRows`).
  Reuse its absolute deadline and release the lease without charging an attempt or marking a Publication started.
  A direct send or edit checks the round's Connection hold before taking a token, even if the preceding
  delivery has yet to record its answer. Respect the later of the local and persisted deadlines. Recheck
  after looking up the Connection and immediately before each HTTP request of a send or edit, including
  the optional Mattermost bot lookup and Slack's plain retry. Share the final check of S-247 and S-248
  across these adapters. Under the Alert Group, message and Connection bucket locks check the original
  live lease, renew it, then read the original Account link, account and Connection again. Check the run,
  Organization setting and eligibility on sends. Edits keep the first change even after a stop, but cannot
  continue after an unlink or a move to another account. Check the latest hold without issuing another
  receipt or spending a second token. Leave a lost or expired lease to its owner. Release all locks before
  HTTP. Pass the business clock
  from the Connection to each native client as for Telegram. Date a delivery 429 at receipt through
  `OnRetryAfter`, before writing the Request log, including on the plain retry.
- **Presses**. Bind the signed direct message id, Connection, chat and message independently of channel
  deliveries, even for identical message ids. Verify the Mattermost callback secret and retain Slack's
  verification in both modes. Dispatch Acknowledge and Snooze only, with the Alert Group from the binding,
  `NoTakeover` and `CheckDirect` for the Account link, current permissions and the offered duration from 0085
  under the dispatcher's locks. Answer privately through the Connection without a Destination.

- **Mattermost** (`internal/mattermost/directmessages.go`, `client.go`, `classify.go`, `adapter.go`, `callback.go`):
  `SendDirect` reads `GET /api/v4/users/{user_id}` and ends `account_unavailable` when `delete_at` is above 0 (F-145;
  journal D765), creates the direct channel with the bot's user id (`createDirectChannel` of the Account link codes,
  now also in the delivery class) and posts the attachment with `props.attachments[0].actions`, each with the
  Connection's callback address and the signed action id as context; `EditDirect` updates the post with the lines and
  without actions. The response mapping (C-13.FR-5) adds the rows of "What changes elsewhere": `invalid_user` and a
  deactivated person to `account_unavailable`, the channel refused for the bot's permissions — whose answer is Pending
  (F-145) — to `direct_messages_not_accepted`; a `429` holds the Connection. `callback.go` hands a press whose action
  id has the subject `d` to `DirectBinding` and answers as C-13.FR-4 does; F-026's ephemeral post in a direct channel is
  Pending, and the fake server shows it.
- **Slack** (`internal/slack/directmessages.go`, `client.go`, `classify.go`, `adapter.go`, `presses.go`, `answers.go`):
  `SendDirect` calls `chat.postMessage` with the `U…` id (F-096) and keeps the answered `D…` channel and `ts`;
  `EditDirect` calls `chat.update`; the blocks are the lines as `mrkdwn` text and an actions block with Acknowledge and
  the Snooze menu, as the Root message builds them (S-099). Cap the offered durations at Slack's
  100 menu options before the worker freezes the snapshot in 0085. Fit the escaped fields around the number
  and link. Keep the field boundaries in the transient message so shortening never has to parse
  translated lines or mistake a separator in a name for a label. On markup rejection retry once as plain text in the same attempt, with neither blocks nor actions.
  A plain acceptance leaves the choices unconfirmed and does not bind either button. Record the rejection
  as `direct_message_attempt_failed` with `error_class=markup_rejected` and both calls in the masked Request
  log. Count the final Page once. A delivery event and the delivery attempt metric require a Destination
  (C-11.FR-8), which a private message does not have.
  The mapping (C-24.FR-8) adds `messages_tab_disabled` and
  `cannot_dm_bot` (`direct_messages_not_accepted`), `user_not_found` and `channel_not_found` of a direct message
  (`account_unavailable`, F-152; journal D765) and a scripted deactivated recipient
  (`account_unavailable`, Pending, F-152). Keep `account_inactive` a token failure under C-24.FR-8. A `block_actions` press with a `D…` channel and
  the subject `d` goes to `DirectBinding`; the answer is the press's `response_url` with an ephemeral text, which shows
  in the direct chat (F-151); HTTP mode is checked against the fake server only (Pending).
- **Fake Mattermost** (`internal/fakes/fakemattermost/fakemattermost.go`, `posts.go`, `presses.go`): today
  `GET /_fake/posts` leaves the posts of direct channels out and `GET /_fake/dms` lists them without `props` or edits,
  no `GET /api/v4/users/{user_id}` exists, and `POST /api/v4/channels/direct` answers an unknown user with a generic
  invalid body. The story adds `GET /api/v4/users/{user_id}`, with `delete_at` per person settable through
  `PUT /_fake/config`; answers an unknown user of `channels/direct` with `400`
  `api.channel.create_direct_channel.invalid_user.app_error` (F-145); gives each entry of `/_fake/dms` its `props`
  (the attachment and its actions) and its edits in order; and takes `POST /_fake/press` (`post_id`, `action_id`,
  `user_id`) on a direct post, as on a channel post.
- **Fake Slack** (`internal/fakes/fakeslack/messages.go`, `people.go`, `presses.go`): `GET /_fake/dms` gives each direct
  message its blocks and its edits (`chat.update`); `messages_tab_off`, per app in `PUT /_fake/config`, stays the way
  to turn the Messages tab off; `POST /_fake/press` presses a button of a direct message with its `D…` channel, in both
  event modes.
- **Faults per person**: the shared `Fault`'s `body_contains` (S-247, `internal/fakes/fakeserver`) aims a `429`, a
  Transient answer, the channel creation refused for the bot's permissions or a Slack `error` at one person's request —
  `"U0FAKEDORA"` in the body of `chat.postMessage`, or the person's Mattermost id in the body of `channels/direct` —
  since a fault without it matches the path alone and would hit every person. AGENTS.md's paragraph on the fakes names
  the new endpoints.
- **Request log** (`internal/requestlog/mask.go`): the person's Mattermost user id in the path and the body, and the
  Slack `U…` id and `D…` channel of a direct message, masked as a gateway's contact is (C-23.FR-3 as revised,
  C-43.FR-24). Mask also the confirmation of a private Slack Socket Mode envelope, which is stored separately
  from its body. Mask Account link codes and confirmations on these same operations before recording them,
  including the Slack recipient the previous test checked in the record. Check the recipient on the wire instead.
  Preserve the lengths before masking. For a Slack press use the original payload, including every
  occurrence of a channel field and the direct message action, to decide whether to mask outbound
  answers and suppress errors that can echo personal data. The channel used to route the answer
  cannot undo that decision.
- **Log events**: `mattermost_press` and `slack_press` gain the outcome `other_user` and the attribute
  `direct_message`, the direct message's `public_id`, empty for a press on any other message; the events of S-247 and
  S-248 serve the sends and edits.
- **Settings**: `connection.mattermost.limiter`, `connection.slack.limiter`; the budget of Slack's limiter is shared
  with every Root-message edit, and direct messages add no limiter of their own (P-98, C-43.FR-11).

## Steps

1. Extend the fake servers: Mattermost's user read with `delete_at`, `invalid_user`, the `props` and edits of
   `/_fake/dms` and presses on direct posts; Slack's blocks and edits of `/_fake/dms` and presses in a direct chat.
   Check: `fakemattermost_test.go`, `fakeslack_test.go`.
2. Write Mattermost's send, edit, mapping and press. Check: `directmessages_test.go`, `callback_test.go` of
   `mattermost`.
3. Write Slack's send, edit, mapping and press. Check: `directmessages_test.go`, `classify_test.go`, `presses_test.go`
   of `slack`.
4. Connect both adapters to the worker and runtime. Check the shared queue, Connection holds and Telegram
   regressions with `rounds_test.go` and `directmessages_integration_test.go`.
5. Extend the masking, log events and probes. Check `mask_test.go`, `make lint-arch` and `make ci`.
6. Write the two e2e tests. In TestDirectMessagePages check each Page by its own id in the Timeline, run
   and database for both simultaneous and overdue actions, preserving the Telegram chat hold and the stop
   checks. Check the Verification below on one and two replicas.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; FMM=127.0.0.1:18065/_fake; FSL=127.0.0.1:18097/_fake
# Scenario 2 with alice: linked in Mattermost only; the Route's Destination is the demo Telegram channel; her
# important rule is "Direct message" through the Mattermost link. A new Alert Group G Pages her.
curl -s $FMM/dms | jq -c '.[-1] | {lines: (.props.attachments[0].text | split("\n") | length), actions: [.props.attachments[0].actions[].name]}'
# {"lines":5,"actions":["Acknowledge","Snooze 1h","Snooze 4h",…]}
P=$(curl -s $FMM/dms | jq -r '.[-1].post_id')
curl -s -X POST $FMM/press -d '{"post_id":"'$P'","action_id":"ack","user_id":"'$ALICE_MM'"}' > /dev/null
curl -s "${A[@]}" $API/alert-groups/$G | jq -r .status                                          # acknowledged
curl -s $FMM/dms | jq -c '.[] | select(.post_id=="'$P'") | {edits: (.edits | length), actions: (.props.attachments[0].actions // [] | length)}'
# {"edits":1,"actions":0}
# Scenario 4 with dora: linked in Slack, the demo app's Messages tab turned off (messages_tab_off is per app)
curl -s -X PUT $FSL/config -d '{"messages_tab_off":["'$DEMO_SLACK_APP'"]}'
# a new Alert Group H Pages her:
curl -s "${A[@]}" $API/alert-groups/$H/timeline | jq -c '[.items[] | select(.event=="page_not_delivered") | .reason]'
# ["direct_messages_not_accepted"]
# a deactivated Mattermost person: PUT /_fake/config sets alice's delete_at; the next Page ends account_unavailable,
# and the fake server received GET /api/v4/users/<alice's id> and no post
# one person's fault: {"path":"/api/chat.postMessage","status":200,"body":"{\"ok\":false,\"error\":\"user_not_found\"}",
#   "body_contains":"U0FAKEDORA"} ends dora's next direct message account_unavailable and no one else's
```

The two e2e tests repeat these and add a press by another User's account in each messenger, a Slack press over HTTP
and in Socket Mode, a `429` holding the Connection, and the Request log's masked ids.

## Open questions

None.

## Notes

- Suggested commit: `feat(delivery): send pages by direct message in mattermost and slack`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. No migration.
- Three answers are Pending in the facts (C-43 Facts): Mattermost's refusal of a direct channel for a bot without the
  permission, a deactivated Slack user, and a Slack press in HTTP mode. The mapping takes the PRD's reasons for them
  and the fakes script them; a check on the test stands that answers otherwise corrects the mapping in a later pull
  request.
- Slack's budget of 50 requests a minute is shared with every Root-message edit; many direct chats of one workspace at
  once was not measured (Pending), and no limiter beyond the Connection's and the spacing is added (C-43.FR-11).

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-43.FR-6 | partial | Mattermost and Slack; Telegram S-247, Bridges S-250 |
| C-43.FR-7 | partial | Mattermost's attachment and Slack's blocks; S-247, S-250 |
| C-43.FR-8 | partial | Mattermost and Slack; S-248, S-250 |
| C-43.FR-11 | partial | Mattermost and Slack; S-247, S-250 |
| C-43.FR-12 | partial | Mattermost and Slack; S-247, S-250 |
| C-43.FR-13 | partial | Mattermost and Slack; S-247, S-250 |
| C-43.FR-14 | partial | Mattermost and Slack; S-248, S-250 |
| C-43.FR-15 | partial | Mattermost and Slack; S-248, S-250 |
| C-43.FR-16 | partial | Mattermost and Slack; S-248, S-250 |
| C-43.FR-17 | partial | the reasons of Mattermost and Slack; S-246, S-247, S-250 |
| C-43.FR-24 | partial | the Request log for Mattermost and Slack; S-246 to S-248, S-250 |
| C-43.AC-2 | partial | Mattermost and Slack |
| C-43.AC-3 | partial | Mattermost and Slack |
| C-43.AC-4 | partial | Mattermost and Slack |
| C-43.AC-5 | partial | Mattermost's and Slack's faults |
| C-43.AC-7 | partial | Mattermost and Slack |
| C-13.FR-5 | partial | revised for L2: the rows of a direct message; the text S-256 |
| C-24.FR-8 | partial | revised for L2: the rows of a direct message; the text S-256 |
| C-23.FR-3 | partial | revised for L2: the Mattermost and Slack ids masked |

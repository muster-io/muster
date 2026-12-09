---
id: S-249
title: Direct messages, their single edit and the presses on them in Mattermost and Slack (BE)
capability: C-43
kind: be
layer: L2
depends_on: [S-248, S-061, S-099, S-100, S-101, S-102]
covers: [C-43.FR-6, C-43.FR-7, C-43.FR-8, C-43.FR-11, C-43.FR-12, C-43.FR-13, C-43.FR-14, C-43.FR-15, C-43.FR-16, C-43.FR-17, C-43.FR-24, C-43.AC-2, C-43.AC-3, C-43.AC-4, C-43.AC-5, C-43.AC-7, C-13.FR-5, C-24.FR-8, C-23.FR-3]
files_touched:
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
  - internal/slack/presses.go
  - internal/slack/presses_test.go
  - internal/slack/answers.go
  - internal/fakes/fakemattermost/fakemattermost.go
  - internal/fakes/fakemattermost/posts.go
  - internal/fakes/fakemattermost/presses.go
  - internal/fakes/fakemattermost/fakemattermost_test.go
  - internal/fakes/fakeslack/messages.go
  - internal/fakes/fakeslack/people.go
  - internal/fakes/fakeslack/presses.go
  - internal/fakes/fakeslack/fakeslack_test.go
  - internal/requestlog/mask.go
  - internal/requestlog/mask_test.go
  - internal/logging/events.go
  - AGENTS.md
  - test/e2e/direct_messages_mattermost_test.go
  - test/e2e/direct_messages_slack_test.go
acceptance:
  - "[C-43.FR-13, C-43.FR-6, C-43.FR-7, C-43.AC-2] Through a Mattermost Connection the delivery worker reads the person with `GET /api/v4/users/{user_id}` before the send — never before the edit —, opens the direct channel with `POST /api/v4/channels/direct` for the bot's and the person's ids, and posts there an interactive attachment with the lines of C-43.FR-6, the buttons Acknowledge and one Snooze per duration of the Route, and the Connection's callback address; the fake Mattermost server records the post in the direct channel of the person, with no label or annotation of the Alert Group (`directmessages_test.go` of `mattermost`, `test/e2e/direct_messages_mattermost_test.go`)."
  - "[C-43.FR-13, C-43.FR-6, C-43.FR-7, C-43.AC-2] Through a Slack Connection it calls `chat.postMessage` with `channel` the person's `U…` id and Block Kit blocks — the lines, an Acknowledge button and the Snooze menu of the Route's durations —, and keeps the `D…` channel and `ts` it answers; the fake Slack server records the message in the person's direct chat (`directmessages_test.go` of `slack`, `test/e2e/direct_messages_slack_test.go`)."
  - "[C-43.FR-12, C-43.FR-13, C-43.FR-17, C-13.FR-5, C-24.FR-8, C-43.AC-5] Mattermost: a person whose `delete_at` is above 0 ends `account_unavailable` unsent, and so does `400` `api.channel.create_direct_channel.invalid_user.app_error`; a refusal of the direct channel for the bot's permissions ends `direct_messages_not_accepted`. Slack: `messages_tab_disabled` and `cannot_dm_bot` end `direct_messages_not_accepted`, `user_not_found`, `channel_not_found` and the answer for a deactivated user `account_unavailable`. Other Fatal answers end `direct_refused`, unknown ones `direct_unknown`, Transient ones past the budget `direct_budget_used`; each records `page_not_delivered` once (`classify_test.go`, `directmessages_test.go` of both, `test/e2e/direct_messages_*_test.go`)."
  - "[C-43.FR-11, C-43.FR-12, C-43.AC-5, C-43.AC-7] A RetryAfter of either holds the whole Connection, as their Root messages' does, and a direct message's answer never makes a Destination or the Connection Broken nor raises an Internal alert (`directmessages_test.go` of both, `test/e2e/direct_messages_*_test.go`)."
  - "[C-43.FR-8, C-43.AC-3] The one edit: Mattermost updates the post with the edited lines and no actions; Slack calls `chat.update` with the `D…` channel and the `ts`, without the actions block; a deleted message ends the edit `failed` (`directmessages_test.go` of both, `test/e2e/direct_messages_*_test.go`)."
  - "[C-43.FR-14, C-43.AC-3] A press on Acknowledge calls Mattermost's integration URL with the direct channel and the post, or arrives as Slack's `block_actions` with the `D…` channel and the message's `ts`, in Socket Mode and over HTTP against the fake server; it is bound to the direct message by the Connection, the chat and the message id, runs Acknowledge as the linked User with the Transport `mattermost` or `slack`, and the message is then edited once (`callback_test.go`, `presses_test.go` of `slack`, `test/e2e/direct_messages_*_test.go`)."
  - "[C-43.FR-15, C-43.FR-16, C-43.AC-4] The refusals of C-43.FR-15 are answered privately: in Mattermost as C-13.FR-4 answers a press on a Root message — an ephemeral post without `root_id`, or with a bot of the role Member the answer's `ephemeral_text`, which the server shows in the thread of the pressed post —; in Slack through the press's `response_url`, in the direct chat; a press from an account linked to another User answers \"This message was not sent to you\" and is logged with the outcome `not_recipient` (`callback_test.go`, `presses_test.go` of `slack`, `test/e2e/direct_messages_*_test.go`)."
  - "[C-43.FR-24, C-23.FR-3] The Request log masks the person's Mattermost user id in `GET /api/v4/users/{user_id}` and in the body of `POST /api/v4/channels/direct`, and the Slack `U…` id and the `D…` channel of a direct message in `chat.postMessage` and `chat.update`, in requests and answers, as a gateway's contact is (`mask_test.go`)."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: null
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

- The worker, the rank, the spacing and the Page's outcome: S-247. The edit's trigger and `NoTakeover`: S-248.
- Bridges: S-250. The unreachable mark: S-253.

## Contracts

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
  the Snooze menu, as the Root message builds them (S-099). The mapping (C-24.FR-8) adds `messages_tab_disabled` and
  `cannot_dm_bot` (`direct_messages_not_accepted`), `user_not_found` and `channel_not_found` of a direct message
  (`account_unavailable`, F-152; journal D765) and the answer for a deactivated user, which the mapping of C-24 already
  takes for an unusable account (`account_unavailable`; Pending, F-152). A `block_actions` press with a `D…` channel and
  the subject `d` goes to `DirectBinding`; the answer is the press's `response_url` with an ephemeral text, which shows
  in the direct chat (F-151); HTTP mode is checked against the fake server only (Pending).
- **Fake servers** (`internal/fakes/fakemattermost/`, `fakeslack/`): the people of the development data (alice, bob,
  carol, dora and the demo Admin) with `delete_at` settable through `/_fake/config`, their direct channels with the bot,
  the posts and edits in them at `/_fake/posts` (Mattermost) and `/_fake/messages` (Slack, by the `D…` channel), presses
  on them through `/_fake/press`, and faults at `/_fake/faults` — the channel creation refused, `messages_tab_disabled`
  for a person, `429` and Transient answers. AGENTS.md's paragraph on the fakes names them.
- **Request log** (`internal/requestlog/mask.go`): the person's Mattermost user id in the path and the body, and the
  Slack `U…` id and `D…` channel of a direct message, masked as a gateway's contact is (C-23.FR-3 as revised,
  C-43.FR-24).
- **Log events**: `mattermost_press` and `slack_press` gain the outcome `not_recipient` and name the direct message's
  `public_id`; the events of S-247 and S-248 serve the sends and edits.
- **Settings**: `connection.mattermost.limiter`, `connection.slack.limiter`; the budget of Slack's limiter is shared
  with every Root-message edit, and direct messages add no limiter of their own (P-98, C-43.FR-11).

## Steps

1. Write the fake servers' people, direct chats, presses and faults. Check: `fakemattermost_test.go`,
   `fakeslack_test.go`.
2. Write Mattermost's send, edit, mapping and press. Check: `directmessages_test.go`, `callback_test.go` of
   `mattermost`.
3. Write Slack's send, edit, mapping and press. Check: `directmessages_test.go`, `classify_test.go`, `presses_test.go`
   of `slack`.
4. Write the masking and the log events. Check: `mask_test.go`; `make ci`.
5. Write the two e2e tests. Check: the Verification below.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; FMM=127.0.0.1:18065/_fake; FSL=127.0.0.1:18097/_fake
# Scenario 2 with alice: linked in Mattermost only; the Route's Destination is the demo Telegram channel; her
# important rule is "Direct message" through the Mattermost link. A new Alert Group G Pages her.
curl -s $FMM/posts | jq -c '[.[] | select(.channel_type=="D")][-1] | {lines: (.props.attachments[0].text | split("\n") | length), actions: [.props.attachments[0].actions[].name]}'
# {"lines":5,"actions":["Acknowledge","Snooze 1h","Snooze 4h",…]}
curl -s -X POST $FMM/press -d '{"user":"alice","post_id":"'$P'","action":"acknowledge"}' > /dev/null
curl -s "${A[@]}" $API/alert-groups/$G | jq -r .status                                          # acknowledged
curl -s $FMM/posts | jq -c '.[] | select(.id=="'$P'") | {edits: (.edits | length), actions: (.props.attachments[0].actions // [] | length)}'
# {"edits":1,"actions":0}
# Scenario 4 with dora: linked in Slack, the app's Messages tab turned off
curl -s -X POST $FSL/faults -d '{"method":"chat.postMessage","user":"U0FAKEDORA","error":"messages_tab_disabled"}'
# a new Alert Group H Pages her:
curl -s "${A[@]}" $API/alert-groups/$H/timeline | jq -c '[.items[] | select(.event=="page_not_delivered") | .reason]'
# ["direct_messages_not_accepted"]
# a deactivated Mattermost person: /_fake/config sets delete_at; the next Page ends account_unavailable, and the fake
# server received GET /api/v4/users/… and no post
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

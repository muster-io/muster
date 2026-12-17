---
id: S-234
title: The presses on the Test message of a run in every messenger, and Text commands in the Thread of a Bridge's Test message (BE)
capability: C-42
kind: be
layer: L2
depends_on: [S-231, S-232, S-233, S-067, S-075, S-100, S-061]
covers: [C-42.FR-5, C-42.FR-6, C-42.AC-3]
files_touched:
  - internal/db/migrations/0069_destination_test_presses.up.sql
  - internal/db/migrations/0069_destination_test_presses.down.sql
  - internal/db/migrate_test.go
  - internal/db/db_test.go
  - internal/db/checks.go
  - internal/archlint/secretleak.go
  - docs/install/versions.md
  - design/db/schema.md
  - api/openapi.yaml
  - internal/api/destinations.go
  - internal/api/destinations_test.go
  - internal/destinations/query.sql
  - internal/destinations/testruns.go
  - internal/destinations/testruns_test.go
  - internal/destinations/testpresses.go
  - internal/destinations/testpresses_test.go
  - internal/destinations/testruns_integration_test.go
  - internal/delivery/presses.go
  - internal/delivery/teststeps.go
  - internal/delivery/teststeps_test.go
  - internal/mattermost/callback.go
  - internal/mattermost/callback_test.go
  - internal/mattermost/testmsg.go
  - internal/mattermost/testmsg_test.go
  - internal/mattermost/testmsg_internal_test.go
  - internal/mattermost/teststeps.go
  - internal/mattermost/teststeps_test.go
  - internal/telegram/presses.go
  - internal/telegram/presses_test.go
  - internal/telegram/teststeps.go
  - internal/telegram/teststeps_test.go
  - internal/slack/presses.go
  - internal/slack/presses_test.go
  - internal/slack/teststeps.go
  - internal/slack/teststeps_test.go
  - internal/bridge/events.go
  - internal/bridge/presses.go
  - internal/bridge/commands.go
  - internal/bridge/presses_test.go
  - internal/bridge/commands_test.go
  - internal/bridge/teststeps.go
  - internal/bridge/teststeps_test.go
  - internal/runtime/runtime.go
  - internal/logging/events.go
  - test/e2e/destination_test_presses_test.go
acceptance:
  - "[C-42.FR-5, C-42.AC-3] A press on any button of the Test message of a run, by anyone, in the fake Mattermost, Telegram, Slack and bridge servers, changes nothing — no Command is run, no Alert Group, Timeline, Note or Assignee is written — and is answered privately with \"This is a test message; nothing was changed\" (an ephemeral post in Mattermost and Slack, a callback answer in Telegram, the answer of the press event through a Bridge), the same answer a press on the one-message test of C-16 gets; the Test message is recognised by the signed data of its buttons and the run found by `message_ref`, or by the `reply_ref` of the step whose Thread reply carries the button (the Reminder's), so a press on a run that has ended or expired is answered the same way (`testpresses_test.go`, `presses_test.go` of each messenger, `callback_test.go`, `test/e2e/destination_test_presses_test.go`)."
  - "[C-42.FR-5, C-42.AC-3] `getDestinationTestRun` lists each press that reached Muster in `presses`, with the person — the User when the press carries an Account link, else the messenger's own name of the person —, the button's action, the step whose message it was on and the time on the business clock; the press is stored in `destination_test_presses`, deleted with its run, and shown while the run lives, which is the proof that presses reach Muster for every messenger, a Slack and a Bridge Destination included, where the bot cannot press its own button (C-24.FR-13) (`testpresses_test.go`, `testruns_integration_test.go`, `destinations_test.go` of `api`, `test/e2e/destination_test_presses_test.go`)."
  - "[C-42.FR-5] A Mattermost run presses the first button of its first step through the bot, as the test of C-16.FR-3 does, and records it as a press with the bot as the person; when the fake server answers \"Action integration error\" the step's result says what to do about `AllowedUntrustedInternalConnections`, as the one-message test says, and the run goes on (`callback_test.go`, `teststeps_test.go` of `mattermost`, `testruns_test.go`, `test/e2e/destination_test_presses_test.go`)."
  - "[C-42.FR-5] Text commands in the Thread of a Bridge Destination's Test message (C-22.FR-14) — `ack`, `resolve`, a Snooze preset — are answered as the press is, \"This is a test message; nothing was changed\", and appear in the run's presses with the command in the button's place; a Text command in the Thread of a real Root message is handled as before (`commands_test.go` of `bridge`, `test/e2e/destination_test_presses_test.go`)."
  - "[C-42.FR-6, C-42.AC-3] A press on a Test message counts in no `muster_commands_total` and writes no Alert Group, Timeline entry, Note, Assignee or `audit_log` row, only the Request log's record of the inbound request (C-23.FR-2); the Test message of a run and the one-message test are told apart in no log field that identifies a person beyond the login the press already logs (`testpresses_test.go`, `testruns_integration_test.go`, `test/e2e/destination_test_presses_test.go`, `make lint-arch`)."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 841
---

# S-234. The presses on the Test message of a run in every messenger, and Text commands in the Thread of a Bridge's Test message (BE)

## Scope

**IN**

- Recognising a press on the Test message of a run in Mattermost, Telegram, Slack and through a Bridge, answering it
  privately and recording it on the run (C-42.FR-5, AC-3).
- The bot's press of the first button of a Mattermost run's first step, and the Text commands of a Bridge's Test
  message.

**OUT**

- The run and its steps: S-231 to S-233. The page that shows the presses: S-237.
- The Commands themselves and the press attribution of real messages: unchanged (C-10, C-18).

## Contracts

- **Schema** (a new migration `0069_destination_test_presses`, expand only; `schema.md` §4.5):
  `destination_test_presses` — `id`, `org_id`, `run_id`
  (`destination_test_runs`, `ON DELETE CASCADE`), `step` (one of the eight `TestRunStepName`s), `action` (the button's
  Command or a Text command's), `person` (text: the User's login, or the messenger's name of the person), `user_id`
  (nullable), `pressed_at` (business clock); an index on `(org_id, run_id)`. No CHECK replaces another; down drops the
  table. The step of a run locks it `FOR NO KEY UPDATE NOWAIT` (S-231's `LockDestinationTestRun` said `FOR UPDATE`),
  which still lets one call only make a step, so that a press recorded while a step is being made, whose foreign key
  takes `FOR KEY SHARE` of the run, does not wait for the step.
- **Spec** (`api/openapi.yaml`): `DestinationTestRun.presses` (introduced empty by S-231) becomes a list of
  `DestinationTestPress` — `person`, `user` (`EntityRef` or null), `action` (the Commands of buttons, an enum), `step`
  (`TestRunStepName`), `pressed_at`, which replace S-231's placeholder `at`, `person` and `button`; `TestRunRequest.name`
  gains `press`, the bot's press, and `TestRunRequest` gains `error_code` (`NullableTestStepErrorCode`), as `TestStep`
  has it; no new operation.
- **Recognising the Test message**: the buttons of a Test message already carry a signed marker that makes the press
  answered as a test (C-16.FR-3; `buttons.SubjectTest` with the Destination's public_id); the press handler of each
  messenger (`internal/mattermost/callback.go`, `internal/telegram/presses.go`, `internal/slack/presses.go`,
  `internal/bridge/{presses,commands}.go`) answers it as it answers a press on the one-message test — in English in
  Mattermost and Telegram, in the profile language of the linked User in Slack and through a Bridge — and calls one
  function, `TestPress` of `internal/destinations/testpresses.go`, with a `delivery.TestPress` (the Connection, the
  Destination the signed data name, the message, the Telegram chat, the Command, the account and its name in the
  messenger; `internal/delivery/presses.go`, which the messenger packages and `destinations` both import), which finds
  the run among the runs of the Connection's Destinations that have not expired, records the press and says whether it
  did — and nothing else; it never reaches the dispatcher. The Account link is only read (`GetTestPressUser`), so
  recording a press leaves the link's last use as it is; the answer's language in Slack and through a Bridge is the
  lookup a press on the one-message test already makes. A Text command uses the language from the read-only
  lookup that names the person on the run. Telegram's `callback_data` takes 64 bytes
  (`buttons.MaxLen`) and already holds the action id, the key id and the signature, so for Telegram the marker is not
  extended: `message_ref` holds a Telegram run's channel post id as S-232 stores it (not `{chat_id}:{message_id}`), and
  the handler passes the chat of the callback's message, which must be the Destination's channel
  (`telegram_channel_chat_id`) for the Root message and its discussion group (`telegram_discussion_chat_id`) for a
  Thread reply; before a check learned the channel's id, when the Root message went to the channel's @username, any
  chat but the discussion group is the channel, so that a Thread reply whose id is the channel post's is never taken
  for the Root message. For the other messengers `message_ref` is the Root message's own identifier (a Mattermost post id, a
  Slack message timestamp, a bridge's message id). A press on a Thread reply's buttons — the Reminder's "Still on it"
  and "Unack" — names the reply, not the Root message, so each step keeps the identifier of the Thread reply it posted
  in its result, `reply_ref`, which no read shows (`delivery.StepOutcome.ReplyRef`, set by the four messengers'
  steppers, `internal/{mattermost,telegram,slack,bridge}/teststeps.go`). A Text command names no Destination: its run
  is found among those of the Bridge Connection's Destinations by the message whose Thread it is in, and on any other
  unknown message it is ignored as before. A press whose run is gone is answered the same and recorded nowhere; a
  Text command on a message whose run is gone is no longer known as a test and is ignored as before.
- **Bot press** (`internal/mattermost/teststeps.go`): once the step created posted the Root message, the stepper
  presses its first button through `POST /api/v4/posts/{post_id}/actions/{action_id}` as a second interactive request,
  as `testmsg.go` does for C-16.FR-3, waiting for the callback through the same `PressWaits` and nonce, and the step's
  result carries it as the request `press`. The run's row is not committed before that step ends, so the callback
  cannot find the run: it answers the bot's press with nothing as for C-16, and the step reports the press that reached
  Muster (`delivery.StepOutcome.BotPress`), which the run records in the step's transaction with the bot's username
  (`connections.bot_username`, `GetTestRunBot`) as the person. A press that does not reach Muster, or a bot no check
  has learned, is shown with `error_code` `press_not_reached` or `bot_unknown` and fails no step
  (`StepOutcome.OK` leaves the `press` request out): posting the Root message again would not make it reach Muster, and
  the run goes on to its next step. A cancelled or failed press request also leaves the posted step and its Audit
  log entry intact. The bot's press is dated when the callback reaches Muster. A person's press on the first
  visible post can arrive on any replica before the step commits. In that case the handler waits for that run's
  transaction and repeats the lookup by Connection, Destination and message. The bot callback never waits for it.
  After an edit succeeds but its Thread reply fails the run remembers which step the Root message shows, even
  when a retry fails before editing it again.
- **Fake servers**: the `POST /_fake/press` of the four fakes and the fake bridge's `POST /_fake/thread-message` press a
  button or send a Text command in the Thread of a message they hold, Thread replies included, by message and button,
  as they do for real messages; none lacks anything, so none changes.
- **Log events**: `destination_test_press` in `internal/logging/events.go` — `destination`, `run`, `step`, `action`, no
  person — regenerating the reference pages, and `bridge_text_command` gains the outcome `test`; no metric.
- **Wiring** (`internal/runtime/runtime.go`): one `destinations.TestPresses` over the main pool for the four handlers,
  and the Mattermost stepper's `Waits`.

## Steps

1. Write the migration, `schema.md` and the spec part. Check: `make test-integration` runs up, down and up;
   `make generate-check`.
2. Write `testpresses.go` and the lookup of a run by its message (Telegram by chat and message id), the `reply_ref` of
   each step and the presses of a run's read. Check: `testpresses_test.go` (the run found, a gone run, a linked and an
   unlinked person), `testruns_test.go`, `testruns_integration_test.go`, `destinations_test.go` of `api`.
3. Wire the four messengers' handlers and the Bridge's Text commands. Check: `presses_test.go` of each,
   `callback_test.go`, `commands_test.go` of `bridge`, `teststeps_test.go` of each (the reply refs).
4. Add the bot's press to the Mattermost stepper. Check: its test (reached, "Action integration error", the bot
   unknown, client cancellation, a concurrent human press and a delayed notification after losing the action
   response). Extend the lint-5 probe through the bot action.
5. Write `test/e2e/destination_test_presses_test.go`. Check: the Verification below; `make lint-arch`.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; FMM=127.0.0.1:18065/_fake; FTG=127.0.0.1:18081/_fake; FSL=127.0.0.1:18097/_fake; FBR=127.0.0.1:18094/_fake
# A: the Admin's header array. muster dev seeds no Destination: create infra-critical (Example Mattermost, team-dev,
# ch-alerts), tg-alerts (Example Telegram, @muster_alerts, then checked), slack-alerts (Example Slack, C0FAKEALERTS) and
# bridge-alerts (Example Bridge, ch-alerts) through the API; link u-ivan, ivan's Mattermost account, to the User ivan.
RID=$(curl -s -X POST "${A[@]}" $API/destinations/$MM/test-runs -d '{"source":{"kind":"example"},"severity_level":"critical"}' | jq -r .id)
# Mattermost: the first step is message:none,press:none and the bot's press of the first button is recorded at once
curl -s "${A[@]}" $API/destinations/$MM/test-runs/$RID | jq -c '.presses[] | {person, action, step}'   # muster-dev-bot, acknowledge, created
# C-42.AC-3: ivan (linked) and alice press Acknowledge on the Test message in the fake Mattermost server
POST=$(curl -s $FMM/posts | jq -r '[.[] | select(.root_id=="")] | last | .id')
ACK=$(curl -s $FMM/posts | jq -r --arg p $POST '.[] | select(.id==$p) | .props.attachments[0].actions[0].id')
curl -s -X POST $FMM/press -d "{\"post_id\":\"$POST\",\"action_id\":\"$ACK\",\"user_id\":\"u-ivan\"}" | jq -c .
curl -s $FMM/ephemeral | jq -r '.[-1].message'        # This is a test message; nothing was changed
# three steps more; alice presses "Still on it" on the Reminder, the last reply under $POST
curl -s "${A[@]}" $API/destinations/$MM/test-runs/$RID | jq -c '[.presses[] | {person, user: .user.name, action, step}]'
# [muster-dev-bot … created, ivan (Ivan) acknowledge created, alice acknowledge created, alice still_on_it reminder]
psql "$MUSTER_DB" -c "select count(*) from alert_groups"                                  # 0
curl -s localhost:8082/metrics | grep '^muster_commands_total' | md5sum                   # the same as before
# "Action integration error": with allowed_untrusted_internal_connections "" a new run's first step is
# message:none,press:unknown with press_not_reached and the error naming AllowedUntrustedInternalConnections; next_step new_alert
# Telegram, Slack and the bridge: the same press by their fakes' POST /_fake/press
curl -s -X POST $FTG/press -d "{\"chat\":-1001000000001,\"message_id\":$PID,\"from\":{\"id\":5001,\"username\":\"u5001\"},\"button\":\"Ack\"}"
curl -s $FTG/answers | jq -r '.[-1].text'             # This is a test message; nothing was changed
curl -s -X POST $FSL/press -d "{\"app\":\"a\",\"channel\":\"C0FAKEALERTS\",\"ts\":\"$TS\",\"action\":\"ack\",\"user\":\"U0FAKEALICE\"}"
curl -s $FSL/ephemeral | jq -r '.[-1].text'           # the same, as an ephemeral message
curl -s -X POST $FBR/press -d "{\"message_id\":\"$MID\",\"user_id\":\"u-alice\",\"button\":\"$LABEL\"}"
curl -s $FBR/answers | jq -r '.[-1].text'             # the same, as the answer of the press event
# the Reminder's buttons of each, after three steps: the comment in the discussion group -1001000000002, the reply's ts,
# the bridge reply's id; each press is listed in the run's `presses` with the person, the action and the step
# a Text command in the Thread of the Bridge's Test message
curl -s -X POST $FBR/thread-message -d "{\"message_id\":\"$MID\",\"user_id\":\"u-bob\",\"text\":\"ack\"}"
curl -s $FBR/answers | jq -r '.[-1].text'             # This is a test message; nothing was changed
# a press after the run ended (its eighth step) or expired is answered the same and recorded nowhere
curl -s -X POST localhost:8082/_dev/clock -d '{"advance_seconds": 3660}'
curl -s -X POST $FMM/press -d "{\"post_id\":\"$XPOST\",\"action_id\":\"$XACK\",\"user_id\":\"u-alice\"}"; curl -s $FMM/ephemeral | jq -r '.[-1].message'
make lint-arch
```

`test/e2e/destination_test_presses_test.go` repeats these for all four messengers with the exact bodies of each fake,
and for the Mattermost fake's "Action integration error" fault.

## Open questions

None.

## Notes

- Suggested commit: `feat(destinations): record and answer presses on the test message of a step-by-step run`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. Migration 0069
  follows S-231's 0068. `migrate_test.go`, `db_test.go` and the 0.2.4 entry of `docs/install/versions.md` name it.
  The migration replaces no CHECK and needs no re-versioning.
- The presses are the proof that buttons reach Muster for every messenger: a Slack bot cannot press its own button
  (C-24.FR-13), so a person presses and the page shows the press (S-237).
- Presses on the one-message test of C-16 are answered as before and are not recorded: only a run has a place to show
  them.
- The bot's press failing no step is this story's reading of C-42.FR-3 and FR-5: a Mattermost server that does not
  allow Muster's address would otherwise stop every run at its first step, and "Try again" would post another Root
  message without the press ever reaching Muster; the step shows why, as the one-message test does.
- A Bridge Root message posted again past the bridge's edit window (S-233) replaces the run's `message_ref`: a press on
  the buttons of the older one is answered as a test and recorded nowhere, since a run keeps only its current Root
  message (journal D768).
- There is no `commands` table: a Command that ran would show as a Timeline entry, an Audit log entry with the
  Transport of the messenger and a series of `muster_commands_total`, which the e2e test checks are unchanged.
- A press or a Text command through a Bridge is recorded through the main pool, outside the claim of its event (the
  transaction of `HandleEventOnce`, whose queries are the `connections` package's): an event whose claim fails to
  commit after the press was recorded, or a crash in between, comes again and records the press a second time.
  Accepted: the cost is a duplicate row in the run's presses, which writes nothing else and goes with the run;
  recording inside the claim would hand the claim's transaction to `destinations` for this one write.
- The bot's press of a Mattermost run's first step is made inside the transaction that creates the run: the run's row
  and a connection of the main pool stay held while the press goes through Mattermost and its callback comes back,
  for up to `delivery.interactive_budget` (5 s) more than the post itself. A known cost, accepted: it is one press per
  run, on the first step only, and the callback that reports it does not touch the run's row.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-42.FR-5 | full | the buttons themselves are S-231 to S-233's; the page shows the presses in S-237 |
| C-42.FR-6 | partial | a press writes nothing and counts in no command metric; the steps' own part is S-231 to S-233 |
| C-42.AC-3 | full | |

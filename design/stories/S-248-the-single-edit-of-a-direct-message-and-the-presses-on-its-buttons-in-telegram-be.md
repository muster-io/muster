---
id: S-248
title: The single edit of a direct message and the presses on its buttons in Telegram (BE)
capability: C-43
kind: be
layer: L2
depends_on: [S-247, S-067, S-051, S-173, S-203]
covers: [C-43.FR-1, C-43.FR-8, C-43.FR-14, C-43.FR-15, C-43.FR-16, C-43.FR-24, C-43.AC-3, C-43.AC-4, C-43.AC-12, C-11.FR-2, C-11.FR-3, C-18.FR-6]
files_touched:
  - api/openapi.yaml
  - internal/db/migrations/0085_direct_snooze_buttons.up.sql
  - internal/db/migrations/0085_direct_snooze_buttons.down.sql
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - design/db/schema.md
  - docs/install/versions.md
  - internal/delivery/directmessages.go
  - internal/delivery/directmessages_probe.go
  - internal/delivery/directmessages_test.go
  - internal/delivery/directmessages_integration_test.go
  - internal/delivery/delivery.go
  - internal/archlint/archlint.go
  - internal/archlint/secretleak.go
  - internal/archlint/archlint_test.go
  - internal/archlint/testdata/rule3/**
  - internal/delivery/worker.go
  - internal/connections/query.sql
  - internal/delivery/threads.go
  - internal/delivery/attempts.go
  - internal/delivery/rounds_test.go
  - internal/delivery/worker_test.go
  - internal/delivery/enqueue.go
  - internal/delivery/presses.go
  - internal/delivery/presses_test.go
  - internal/delivery/query.sql
  - internal/messages/directmessage.go
  - internal/messages/directmessage_test.go
  - internal/messages/texts/en.json
  - internal/messages/texts/ru.json
  - internal/telegram/directmessages.go
  - internal/telegram/directmessages_test.go
  - internal/telegram/client.go
  - internal/outbound/client.go
  - internal/outbound/record.go
  - internal/outbound/record_test.go
  - internal/requestlog/requestlog.go
  - internal/buttons/buttons.go
  - internal/buttons/buttons_test.go
  - internal/requestlog/mask.go
  - internal/requestlog/mask_test.go
  - internal/telegram/presses.go
  - internal/telegram/presses_test.go
  - internal/groups/commands.go
  - internal/groups/commands_test.go
  - internal/fakes/faketelegram/presses.go
  - internal/fakes/faketelegram/faketelegram_test.go
  - internal/logging/events.go
  - internal/api/escalationchains.go
  - internal/escalation/query.sql
  - internal/escalation/runs.go
  - internal/api/escalationruns_test.go
  - web/src/test/fixtures/escalation-chains.tsx
  - AGENTS.md
  - test/e2e/direct_messages_telegram_presses_test.go
  - test/e2e/telegram_test.go
acceptance:
  - "[C-43.FR-8, C-11.FR-2, C-43.AC-3] When an Alert Group stops being firing for its sent direct messages — Acknowledge, Snooze or Resolve, by anyone, from any Transport, a system resolve and following a main Alert Group included — the change marks each of them due for its one edit in the dispatcher's transaction, and the delivery worker edits it with `editMessageText` without `reply_markup`, so the buttons go, to its lines with \"Acknowledged by {name} at {time}\", \"Snoozed by {name} until {time}\" or \"Resolved at {time}\" under the first line, times in the person's time zone, else the Organization's; the fake Telegram server shows one edit and no other request about the message (`directmessages_test.go`, `directmessages_integration_test.go`, `test/e2e/direct_messages_telegram_presses_test.go`)."
  - "[C-43.FR-1, C-43.FR-8, C-43.AC-3] A message is edited at most once: a Reopen, Unacknowledge, Unsnooze, the end of a Snooze, Unresolve, a new Owner and a Takeover edit nothing, and a Reopen that Pages again sends a new message; a send in flight retains the first change even across Acknowledge, Resolve and Reopen, and only success makes that edit due, including a Snooze without an end; a second direct-message action never edits or deletes an earlier message (`directmessages_integration_test.go`, `test/e2e/direct_messages_telegram_presses_test.go`)."
  - "[C-43.FR-8, C-11.FR-3] Edits share the rank of Thread replies, take a token of the Connection's limiter and none of `direct_message.person_spacing`; an edit the messenger refuses — the message deleted by the person — ends `failed` with its error after the usual classification, is not retried beyond it, and the Page, still `delivered`, reads `direct_edit` `failed` in `listEscalationChainRuns` (`directmessages_integration_test.go`, `escalationruns_test.go`)."
  - "[C-43.FR-14, C-43.AC-3] Pressing Acknowledge on a direct message in the fake Telegram server runs Acknowledge through the dispatcher as the User linked to the account that pressed, with the Transport `telegram`: the press's `callback_query` in a private chat carries the signed action id of the subject `d` with the direct message's `public_id`, bound to the row by the Connection, the chat and the message id, answered with `answerCallbackQuery` at once; the Alert Group is acknowledged by that User and the message is then edited once to \"Acknowledged by {name} at {time}\"; Snooze uses the duration shown. Changing or removing that duration before a press or while it waits refuses the press. Earlier messages without a snapshot still accept Acknowledge (`presses_test.go` of `telegram` and `delivery`, `test/e2e/direct_messages_telegram_presses_test.go`)."
  - "[C-43.FR-15, C-43.FR-16, C-43.AC-4] A press changes nothing and is answered privately: from an account linked to another User than the one the message was sent to — \"This message was not sent to you\", logged as `telegram_press` with the outcome `other_user` —; from an unlinked account, the answer of C-18.FR-8 with the link to the profile; from a Viewer or a disabled User, the texts of C-18.FR-8; on an Alert Group another User owns, both Acknowledge and Snooze answer \"Already taken by {name}\" with no Takeover, as for the Transport `gateway`; on a resolved one, the refusal of the Command (`presses_test.go`, `commands_test.go`, `test/e2e/direct_messages_telegram_presses_test.go`)."
  - "[C-43.FR-24, C-18.FR-6, C-43.AC-12] Once the Account link of a sent direct message is removed — by the person, an Admin or the User's deletion — the row keeps its ids, its `account_link_id` is null, it is never edited, and Muster deletes no message in the messenger, before or after (`directmessages_integration_test.go`, `test/e2e/direct_messages_telegram_presses_test.go`)."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 933
---

# S-248. The single edit of a direct message and the presses on its buttons in Telegram (BE)

## Scope

**IN**

- The one edit of a sent direct message when its Alert Group stops being firing for it, made by the delivery worker in
  the rank of Thread replies, and the record of an edit the messenger refuses (C-43.FR-8).
- The presses on a direct message's buttons in Telegram: the binding to the row, the Commands with the linked User and
  the Transport `telegram`, the refusals and the answers (C-43.FR-14 to FR-16).
- No edit of a message whose Account link was removed, and no deletion ever (C-43.FR-24).

**OUT**

- Mattermost and Slack: S-249; Bridges: S-250 — each reuses the binding and the edit of this story.
- Clearing the unreachable mark of a link by a press from it: S-253.

## Contracts

- **The edit's trigger** (`internal/delivery/enqueue.go`, `directmessages.go`), on the columns S-246's migration made:
  delivery's `Enqueue`, which the dispatcher already calls with every change in its transaction, sets on the Alert
  Group's `sent` direct messages with `edit_state = 'none'` and a link, through `direct_messages_group_idx`, when the
  change takes the Alert Group out of firing — acknowledged, snoozed or resolved —: `edit_state = 'due'`,
  `edit_status`, `edit_actor_user_id` or `edit_actor_service_account_id` (neither for a system resolve), `edit_at`,
  `edit_until` for a Snooze, and `edit_next_attempt_at` now; any later change leaves the rows alone. A send that ends
  after the Alert Group stopped being firing promotes the first change to due only on success. While the send
  is in flight the dispatcher records the same facts with `edit_state = 'none'` and no due time, keeping them
  even across a Reopen. Failure, cancellation or recovery without delivery clears that provisional change.
  A Snooze with no end has no `edit_until`. Store the time of the transition, including a followed
  status, separately from the time the worker can take the edit. A change wakes delivery even with no
  Destination. During a rolling upgrade an earlier sender can settle a send after the new dispatcher
  stored a provisional change. Migration 0085 handles only those earlier settlements in a trigger, keeping
  the original checks. Test the earlier sender's SQL on success, refusal, retry, cancellation and unlink.
- **The edit** (`directmessages.go`, `worker.go`, `query.sql`): the worker claims due edits through
  `direct_messages_edit_due_idx` in the rank of Thread replies (C-43.FR-9), leasing the row with `lease_until` as
  `direct_messages_lease_check` allows while `edit_state = 'due'`, takes a token of the Connection's limiter, never of
  the spacing, and calls `DirectMessenger.EditDirect`; classified as a Thread reply, a Transient answer moves
  `edit_next_attempt_at` and counts `edit_attempts` from `edit_first_failed_at` within `delivery.transient_backoff` and
  `delivery.transient_budget`, and the edit ends `edited`, or `failed` with `edit_error` after a Fatal answer or the
  budget. Sends and edits use the same per-person lease and check its owner and expiry before the call and
  at settlement. HTTP runs outside all transactions. Edits share a batch with Thread replies in due order
  (`threads.go`), observe the chat and Connection holds of S-247 and recheck the exact Account link after any
  wait. Distinguish a removed Account link from a link whose id survives a move to another
  Connection. Only a null `account_link_id` can retire an edit and clear its first change.
  If the original link no longer matches the person, Connection or chat, end the edit as
  `failed` with `no_account_link` and keep the original change and ids. Apply this check
  before the edit and when an unsuccessful answer arrives, including a 429. An accepted
  edit stays `edited`. Keep the delivered Page and any Telegram hold. Check two bots before
  and during the edit, a change during the send, and unlinking. Returning to the original
  bot and resolving the Alert Group must never replace the first change or trigger another edit.
  After the bot lookup, even a failed lookup, repeat the checks of S-247 before `editMessageText`.
  Lock the Alert Group, leased message and Connection bucket in that order. Check both Telegram holds,
  renew only the current owner's live edit lease and read the original Account link and Connection
  again. Retire an unlinked edit under that lease. A moved link or a deleted Connection fails the
  edit before any wait. The Page stays delivered, with its recipient, message ids and Snooze buttons
  unchanged. The stop and eligibility checks of a new Page do not apply to this edit.
  Release all locks and check expiry again before HTTP. A worker that lost its lease neither calls
  Telegram nor settles. Take no second token. For a hold observed before HTTP, return `NotSent`
  and defer the edit until the later active deadline. Keep only the Connection deadline at the
  local gate and record no new receipt, attempt or failure. Test changes during lookup, renewal and
  lock waits in `rounds_test.go` and `directmessages_integration_test.go`, including a hold from an
  Account link reply, expiry, unlinking and a successful edit after a slow lookup.
  A short batch can expose another due edit of the same person. Recheck those heads within a
  bounded visit at the rank of Thread replies before configuration edits of non-urgent Alert Groups.
  A later Thread reply or another person's later edit must leave the next token on that Connection to
  an earlier edit that the current lease hides. Keep claiming other Connections while it is in flight.
  In `attempts.go` signal the end of an attempt so the worker can recheck the next available head
  without waiting for every busy Connection.
  Test two overdue edits and a lower-ranked configuration edit competing for two tokens. With serial
  and concurrent workers, check a Thread reply due before, between and after the edits, including
  more than two waiting edits and a Connection with only two tokens.
  A higher-ranked send can also hide an earlier edit of the same person under its lease. Keep older
  Thread replies eligible, defer later replies and non-urgent configuration edits on that Connection,
  and recheck the hidden edit when this round's send finishes. Never wait in the round for another
  replica or an abandoned lease. Exercise both reply orders while a reply on another Connection
  releases the send, and protect the token during a concurrent round on a second replica.
  Keep the same boundary while a due Page waits without a live lease, including at expiry
  and after another send returns a Transient answer. Only wait for a live attempt of this
  round. In `TestIntegrationDirectEditBehindSend`, queue two critical Pages for one person,
  give the Connection two tokens and release the first send after the worker sees its lease
  at the rank of Thread replies. When a local attempt finishes, check the remaining
  Pages of the bounded visit before comparing edits and replies again, even after
  an empty batch. The second Page takes the remaining token before an earlier or
  later Thread reply, another person's earlier or equally due edit, or a non-urgent
  configuration edit. Preserve the due order of replies and edits once no Page is due.
  A pending direct edit must not occupy the round waiting for an earlier call on the same Connection.
  Compare the next due item on that Connection again as the line clears. Check two people with one
  or several edits, an earlier Thread reply or send, and independent work behind full and short
  batches. Keep the serial worker and a Connection alone making progress.
  Between batches of configuration edits of non-urgent Alert Groups, carry the Connections
  with a waiting direct message edit from the live Thread reply pass into the next configuration
  claim. Recheck the order as each Connection becomes free and keep other Connections eligible.
  This includes edits beyond the SQL batch limit. During the live pass, report their
  Connections without locking or leasing those extra edits. Check the lock limit on
  PostgreSQL and cover a Thread reply displacing a full batch of earlier edits in
  `TestLiveReplyDisplacesDirectEdit`. Unrelated configuration edits can still run.
  In `rounds_test.go`, use one row per batch, two workers and two tokens. Make a direct message
  edit due while the first configuration edit is in flight and verify it gets the second token.
  In that live pass, exclude busy Connections before comparing edit times with Thread replies.
  Keep one batch of eligible work, including when several Connections are busy. Preserve the
  boundaries of edits hidden by sends. Check a free Connection with one token and a Thread reply
  competing with a configuration edit. Model the SQL ordering and batch limit in the fake
  `ClaimDueReplies` in `worker_test.go`. Cover an earlier eligible direct message edit and ties.
  A claimed edit can hide the next edit on that Connection. Keep the Connection out of the
  next non-urgent configuration claim until the worker can compare the next head. In
  `rounds_test.go`, make two edits for one person due during a batch of two configuration edits
  on another Connection. The first two tokens go to those edits, even if the second needs an
  immediate new round. Keep each live pass to one batch.
  A Page due for the same person on the same Connection takes precedence over an expired edit
  lease (C-43.FR-9). In `query.sql`, reclaim only the expired edit lease with the selected Page,
  in the same bounded claim. Keep critical Pages first, skip locked rows and respect live leases
  across replicas. A competing edit claim must yield to the due Page. Keep the edit due and
  preserve its first change. In `TestIntegrationDirectEditLease` in
  `directmessages_integration_test.go`, give the second replica one token after spacing and
  expiry. The critical Page goes first. The old owner's late answer changes neither the edit
  nor the holds. The edit can use the next token after refill.
  The end clears the lease. The edit's name and times are rendered at the edit from the actor's ids.
- **Lint 3** (`internal/archlint/archlint.go`, a fixture in `testdata/rule3/`): `EditDirect` is added to the
  `DirectMessenger` configuration of S-247 with the method itself — the lint fails on a configured method the
  interface lacks —, allowed only in `internal/delivery/directmessages.go`. Exercise the existing traversal of
  `callrules.go` with allowed and forbidden calls. Lint 5 probes the edit and press. Mask account ids, signed
  button data and provider echoes before truncation in the Request log and keep them out of failures and events.
  Match the Telegram decoder's case-insensitive JSON keys and decode escaped keys and values for
  private callbacks in webhooks and polling. Telegram merges repeated members of a callback in one
  update. Mask every part, including nested repetitions, while keeping other channel updates readable.
  A private chat marker anywhere in those parts is enough, including if repeated JSON members later
  replace it or have the wrong type. Cover both a webhook and polling.
  Cover incomplete callbacks, truncation and a real `getUpdates` request through outbound masking.
  Protect a press in a private chat before verifying its action. A refusal of its answer must expose no
  account, callback id or action in the Request log or `telegram_press`, even when Telegram echoes them.
  Carry the privacy of the original callback through the answer and event even when the decoded
  chat type was replaced or the message became null. Protect overwritten fields in provider echoes
  too. This classification grants no authority to run a Command. Use real `ParseUpdate` inputs with
  repeated and split callback fields in `internal/telegram/presses_test.go`. Check an invalid action,
  an accepted answer, a 400 echo and the retained diagnostics for an ordinary channel press.
  A private `answerCallbackQuery` may receive an echo with arbitrary escaping, repeated fields or
  malformed JSON. Mask the callback id by its field and retain only trusted response diagnostics in
  the record. Keep a normal success body intact, the HTTP status, outcome, Telegram error code,
  retry information and original body sizes for truncation (C-23.FR-2, FR-3). Do not copy provider
  text from headers, errors or other response members. Use an optional record mask on the individual
  outbound request, applied only to a copy before recording. Telegram selects it for a private
  answer and for private sends and edits. Mask the chat address and button data by field. Keep a
  successful message's id and matching sent text without copying arbitrary provider fields, even
  when an echo uses escapes or conflicting JSON members. Cover private sends and edits through
  the recorder in `directmessages_test.go`, including malformed replies and headers. Test that
  the client receives its original result, including retries, and that channel diagnostics and
  Account linking still work.
  A general Secret can match a JSON key, the word `private` or a digit. Run the operation's
  mask on a copy of the original bodies before replacing any Secrets, including on `getUpdates`.
  Apply the same callback masking before other text filters on a webhook. Keep all general
  redaction, including headers and errors, and the original sizes. Preserve the caller's
  results and diagnostics of neighbouring channel updates even when a replacement changes the
  JSON structure. Exercise the real client, outbound and Request log Writer together, including
  the private answer, sends and edits. Check the same collisions through the webhook.
  Treat a direct message action in any original callback part as another sign of a private
  press, even if the message or chat type is missing or the chat claims to be a channel.
  Recognise the version and subject in `internal/buttons` for masking only, even with an
  expired, invalid or cut signature. Only a verified, bound action can run a Command.
  Exercise signed actions, split, repeated and escaped fields in webhooks and polling.
  Check both logs on refusal, the unchanged client result and neighbouring channel
  presses through the recorder.
- **Text** (`internal/messages/directmessage.go`, `texts/en.json`, `ru.json`): the edited lines are those of the send
  with, under the first line, "Acknowledged by {name} at {time}", "Snoozed by {name} until {time}" or "Resolved at
  {time}", or "Snoozed by {name} indefinitely" for no end, in the person's language and time zone (the person's, else `organization.time_zone`), and no buttons; the
  answer "This message was not sent to you" in both languages; "Already taken by {name}" is the existing text of
  the gateway's Acknowledge.
- **Telegram** (`internal/telegram/directmessages.go`, `presses.go`): `EditDirect` with `editMessageText` and no
  `reply_markup` (F-133). For a refused edit, use the HTTP status when the Bot API omitted
  `error_code`. A 400 saying the message is not modified is success (C-14.FR-7), and a missing
  message fails permanently. Test both and nonmatching responses in `TestEditDirect`.
  A `callback_query` whose `message.chat.type` is `private` and whose action id has the subject
  `d` goes to `delivery.DirectBinding` (`internal/delivery/presses.go`): the row of that `public_id`, Connection, chat
  and message id, and its person. The pressing account's User comes from the link in the Identity space `telegram`;
  answers go through the interactive path with `answerCallbackQuery` (C-14.FR-5, F-010). `telegram_press` gains the
  outcome `other_user` and the attribute `direct_message`, the direct message's `public_id`, empty for a press on any
  other message. Check the empty value on the refused answer to a Root message in `test/e2e/telegram_test.go`.
- **Snooze buttons** (migration 0085, C-43.FR-7 and FR-14). The signed argument is the index in the
  Route's durations. A direct message keeps its keyboard until the first change out of firing. Store the
  durations offered, up to the button limit, when preparing the first send and reuse them for any retry of
  that message. Mark the snapshot confirmed only when this binary records success, so an older replica
  recording delivery cannot vouch for a different keyboard. With the Alert Group locked, require the same
  duration at the signed index on both the sent keyboard and the current Route. Without a confirmed
  snapshot, refuse only Snooze. Keep the signed format and the behaviour of Root messages. Document
  the rolling upgrade and recovery from a dirty version 85 in the installation guide.
  Document the limit of migration 0085 in `docs/install/versions.md`. It cannot detect a bot
  replacement on the same Connection. Do not add the Direct message action on intermediate
  builds. Wait for the complete C-43 release and for every replica to run a build supporting
  schema 87 or later, with the database upgraded. S-253 adds the bot revision check in migration
  0087. Earlier messages have no recorded bot revision even after that upgrade. Do not replace
  the bot on a Connection with such messages.
- **Commands** (`internal/groups/commands.go`): `Caller` gains `NoTakeover`, which a press on a direct message sets:
  Acknowledge and Snooze both refuse an Alert Group another User owns with `owned_by_other` and the Owner
  (C-43.FR-15). The dispatcher checks this on the locked Alert Group, rechecking the live User and Permissions,
  pressing account, original Account link, Connection, private chat and message in that transaction.
  After authorization, an attached Alert Group first refuses Acknowledge and Snooze with the main
  Alert Group's number (C-37.FR-9), even if someone else owns it. Test both delayed presses in
  `TestDirectPressNoTakeover`. Other
  Commands and the Transport `gateway` keep their preconditions. A press and its private answer must
  finish while an ordinary Connection save holds the row through `setWebhook`. The press takes a key
  share lock on the Connection. Only its deletion takes a conflicting row lock in `MarkConnectionDeleted`
  (`internal/connections/query.sql`). Check both orders against deletion and a real press under the save lock.
- **Spec and read** (`api/openapi.yaml`, `internal/api/escalationchains.go`): `EscalationRunPage` gains `direct_edit`
  — `edited`, `failed` or null — the outcome of the message's one edit, which C-43.FR-8 records with the Page; the web
  fixture of run Pages gains it. Read the outcome by the Page id in `internal/escalation/query.sql` and
  `runs.go` without changing the Page's delivery outcome.
- **Fake Telegram** (`internal/fakes/faketelegram/`): the edits of a Direct message recorded in order in
  `GET /_fake/messages`, and `POST /_fake/press` on a Direct message as any account (`from` a `Sender`); AGENTS.md's
  paragraph on the fakes names it.
- **Log events**: `direct_message_edited`, `direct_message_edit_failed` (the Connection, the Alert Group, the
  `public_id`, the error class), and the outcome `other_user` and attribute `direct_message` of `telegram_press`.

## Steps

1. Write the trigger, the edit's claim and its text. Check: `directmessage_test.go`, `directmessages_test.go`,
   `directmessages_integration_test.go` (one edit, the later changes, a send after the stop, the refused edit, the
   rank, an unlinked account), `rounds_test.go` (limiter, retries and lease expiry).
2. Write `NoTakeover`. Check: `commands_test.go`.
3. Write the binding and the Telegram presses with their answers. Check: `presses_test.go` of `delivery` and
   `telegram`, `faketelegram_test.go`. Include delayed presses after an Owner change, unlink, relink and deletion.
4. Write the read of `direct_edit` and the log events. Check: `escalationruns_test.go`; `make ci`.
5. Expand the schema for the button snapshot and check the press against it. Check: the upgrade with
   old writes and a rollback in `migrate_test.go`, a changed Route before and during the press, retries and
   Acknowledge on an earlier message in `directmessages_integration_test.go`.
6. Write `test/e2e/direct_messages_telegram_presses_test.go`. Check: the Verification below.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; FTG=127.0.0.1:18081/_fake
# As in S-247: ivan's direct message about the Alert Group G, delivered; M its message id in ivan's private chat.
IVAN='{"id":'$IVAN_TG',"is_bot":false,"first_name":"Ivan"}'; OLGA='{"id":'$OLGA_TG',"is_bot":false,"first_name":"Olga"}'
curl -s -X POST $FTG/press -d '{"from":'"$IVAN"',"chat":'$IVAN_TG',"message_id":'$M',"button":"Acknowledge"}' | jq -c .
curl -s "${A[@]}" $API/alert-groups/$G | jq -c '{status, owner: .owner.login}'          # {"status":"acknowledged","owner":"ivan"}
curl -s "${A[@]}" $API/alert-groups/$G/timeline | jq -c '[.items[] | select(.event=="acknowledged") | .actor.transport]'   # ["telegram"]
MSG() { curl -s $FTG/messages | jq ".[] | select(.chat == $IVAN_TG and .message_id == $1)"; }
MSG $M | jq -r '.edits[-1].text' | sed -n 2p                                            # Acknowledged by Ivan at 03:21
MSG $M | jq '(.edits | length), (.edits[-1] | has("reply_markup"))'                     # 1, false
# a Reopen edits nothing; the reopened Alert Group's next Page sends a new message
# a press by olga, linked to another User, on ivan's next message N:
curl -s -X POST $FTG/press -d '{"from":'"$OLGA"',"chat":'$IVAN_TG',"message_id":'$N',"button":"Acknowledge"}' > /dev/null
grep '"event":"telegram_press"' dev.log | tail -1 | jq -c '{outcome, direct_message}'   # {"outcome":"other_user","direct_message":"DM…"}
# the answer "This message was not sent to you" is in the fake's record of answerCallbackQuery
# another User owns the Alert Group of N: Acknowledge answers "Already taken by Olga", no Takeover
```

`test/e2e/direct_messages_telegram_presses_test.go` repeats these and adds the unlinked account, the Viewer, the
disabled User, Snooze with a duration, a Resolve by the system, a message deleted by the person before the edit
(`direct_edit` `failed`) and an Account link removed before the Acknowledge (no edit).

## Open questions

None.

## Notes

- Suggested commit: `feat(telegram): edit a direct message once and act on the presses of its buttons`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. S-246 made the
  edit's columns, its index and its lease (plan review of #928). Migration 0085 adds the original durations
  because a signed index alone can select a different duration after the Route changes.
- S-246 already documents these columns in schema.md. The existing fake records private edits and routes
  presses. Exercise those paths in tests. Keep the change together so the new buttons, dispatcher checks,
  worker and Page read can be verified on the same binary.
- S-203 is a dependency because an attached Alert Group that follows its main Alert Group out of firing edits its
  direct messages like any other change.
- The edit is triggered from `Enqueue` because every change of an Alert Group already reaches delivery there, in the
  dispatcher's transaction; a separate trigger would have to repeat the list of the changes that end firing.
- `NoTakeover` is a property of where the press comes from, not of the Transport, which stays `telegram` (C-43.FR-14);
  the gateway's Acknowledge keeps deciding it by its Transport.
- Whether Telegram still edits a Direct message days old is Pending (C-43 Facts); a refusal is recorded the same way.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-43.FR-1 | partial | a later action never edits or deletes an earlier message |
| C-43.FR-8 | partial | the one edit, its texts and the refused edit, in Telegram; Mattermost and Slack S-249, Bridges S-250 |
| C-43.FR-14 | partial | Telegram; S-249, S-250 |
| C-43.FR-15 | partial | Telegram; S-249, S-250 |
| C-43.FR-16 | partial | Telegram; S-249, S-250 |
| C-43.FR-24 | partial | no edit once unlinked, no deletion |
| C-43.AC-3 | partial | Telegram; S-249, S-250 |
| C-43.AC-4 | partial | Telegram; S-249, S-250 |
| C-43.AC-12 | partial | an unlinked account's messages not edited, none deleted |
| C-11.FR-2 | partial | revised for L2: the delivery worker edits a direct message once |
| C-11.FR-3 | partial | revised for L2: the edits share the rank of Thread replies |
| C-18.FR-6 | partial | unlinking stops the editing of its messages; the text S-256 |

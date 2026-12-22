---
id: S-247
title: Direct messages sent in Telegram by the delivery worker, with their rank, spacing, retries and Not delivered reasons (BE)
capability: C-43
kind: be
layer: L2
depends_on: [S-246, S-034, S-035, S-042, S-067, S-088, S-167, S-168]
covers: [C-43.FR-1, C-43.FR-5, C-43.FR-6, C-43.FR-7, C-43.FR-9, C-43.FR-10, C-43.FR-11, C-43.FR-12, C-43.FR-13, C-43.FR-17, C-43.FR-18, C-43.FR-22, C-43.FR-23, C-43.FR-24, C-43.AC-1, C-43.AC-2, C-43.AC-5, C-43.AC-7, C-43.AC-8, C-43.AC-9, C-43.AC-11, C-43.AC-12, C-11.FR-2, C-11.FR-3, C-14.FR-7, C-23.FR-3, C-32.FR-10, C-32.FR-12, C-32.FR-19]
files_touched:
  - internal/db/migrations/0084_telegram_chat_holds.up.sql
  - internal/db/migrations/0084_telegram_chat_holds.down.sql
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - internal/delivery/attempts.go
  - internal/delivery/limiter.go
  - internal/delivery/interactive.go
  - internal/delivery/telegram.go
  - internal/delivery/directmessages.go
  - internal/delivery/directmessages_probe.go
  - internal/delivery/directmessages_test.go
  - internal/delivery/directmessages_integration_test.go
  - internal/delivery/delivery.go
  - internal/delivery/worker.go
  - internal/delivery/threads.go
  - internal/delivery/worker_test.go
  - internal/delivery/rounds_test.go
  - internal/delivery/gate_test.go
  - internal/delivery/query.sql
  - internal/messages/directmessage.go
  - internal/messages/directmessage_test.go
  - internal/messages/texts/en.json
  - internal/messages/texts/ru.json
  - internal/buttons/buttons.go
  - internal/buttons/buttons_test.go
  - internal/telegram/directmessages.go
  - internal/telegram/directmessages_test.go
  - internal/telegram/client.go
  - internal/outbound/client.go
  - internal/connections/telegram.go
  - internal/telegram/classify.go
  - internal/telegram/adapter.go
  - internal/telegram/adapter_test.go
  - internal/telegram/start.go
  - internal/telegram/start_test.go
  - internal/telegram/testmsg.go
  - internal/telegram/testmsg_test.go
  - internal/telegram/teststeps.go
  - internal/telegram/teststeps_test.go
  - internal/groups/pages.go
  - internal/groups/pages_test.go
  - internal/fakes/faketelegram/chats.go
  - internal/fakes/faketelegram/faketelegram.go
  - internal/fakes/faketelegram/faketelegram_test.go
  - internal/fakes/fakeserver/fakeserver.go
  - internal/fakes/fakeserver/fakeserver_test.go
  - internal/requestlog/requestlog.go
  - internal/requestlog/mask.go
  - internal/requestlog/mask_test.go
  - internal/leader/tasks.go
  - internal/leader/leader_test.go
  - internal/logging/events.go
  - internal/metrics/catalogue.go
  - internal/runtime/runtime.go
  - internal/archlint/archlint.go
  - internal/archlint/archlint_test.go
  - internal/archlint/callrules.go
  - internal/archlint/secretleak.go
  - internal/archlint/testdata/rule3/internal/delivery/adapter.go
  - internal/archlint/testdata/rule3/internal/delivery/directmessages.go
  - internal/archlint/testdata/rule3/internal/delivery/interactive.go
  - internal/archlint/testdata/rule3/internal/delivery/retry.go
  - AGENTS.md
  - design/db/schema.md
  - docs/install/versions.md
  - design/prd/l1/reference.md
  - test/e2e/direct_message_pages_test.go
  - test/e2e/direct_messages_telegram_test.go
  - test/e2e/destination_test_runs_telegram_test.go
acceptance:
  - "[C-43.FR-1, C-43.FR-9, C-43.FR-13, C-11.FR-2, C-32.FR-19, C-43.AC-1] The delivery worker of any replica claims a `waiting` direct message with a lease on the real clock, takes one token of its Connection's limiter and none of a Destination's, and sends it in the delivery client class: through a Telegram Connection with `sendMessage` to the private chat whose id is the Account link's Telegram user id, with the inline keyboard and without `disable_notification`; the row becomes `sent` with the chat and message ids, the Page and its person `delivered`, and `muster_pages_total{kind=\"direct_message\",outcome=\"delivered\"}` counts it; with the rule of S-246, the fake Telegram server receives one message at once, one after the development clock moves by 3 minutes and none after an Acknowledge in between, and the dropped one is counted nowhere (`directmessages_test.go`, `directmessages_integration_test.go`, `test/e2e/direct_messages_telegram_test.go`)."
  - "[C-43.FR-6, C-43.FR-7, C-43.FR-22, C-43.AC-2] The message is plain text in the person's profile language, else English, in this order: \"Page · {Severity level}\"; \"Step {n} of the chain {chain} · On-call of {Team} {Schedule} · important\", or \"· important, again\" for a rule's later action, without the On-call part for a step of people; the title cut to 200 characters (`direct_message.title`); \"#{number}\" and the link to the Alert Group page; \"Route {Route} · Team {Team}\", without the Team where the Alert Group has none — and nothing else: a fixture with labels, Alerts, annotations, a description and an Instance label shows none of them; the keyboard has Acknowledge and one Snooze button per Snooze duration of the Alert Group's Route up to the 254 duration arguments of a Root message, never Resolve, Takeover, Unacknowledge or a Note; every text exists in English and Russian (`directmessage_test.go`, `directmessages_test.go` of `telegram`)."
  - "[C-43.FR-9, C-43.FR-10, C-11.FR-3, C-43.AC-8] Direct-message sends are a rank of their own, after the Root-message work of Urgent Alert Groups and before their configuration edits, critical Alert Groups first within it; a person's direct messages through one Connection go at most one per `direct_message.person_spacing` (1 s) and are never dropped for waiting: of ten Pages queued for one person within one second, the fake Telegram server receives ten messages, at least one second apart, the critical Alert Groups' first; a Page held by the spacing is still dropped by an Acknowledge (`rounds_test.go`, `directmessages_integration_test.go`, `test/e2e/direct_messages_telegram_test.go`)."
  - "[C-43.FR-12, C-43.FR-13, C-43.FR-17, C-43.FR-18, C-32.FR-10, C-43.AC-5] Telegram's answers end a direct message Not delivered with its reason, recorded once per Page as `page_not_delivered` with the person, never per retry: `403` \"bot was blocked by the user\" `bot_blocked`; `403` \"user is deactivated\" and `400` \"chat not found\" `account_unavailable`; `403` \"bot can't initiate conversation with a user\" `direct_messages_not_accepted`; other Fatal answers `direct_refused`, unknown ones `direct_unknown`; Transient answers are retried within `delivery.transient_backoff` until `delivery.transient_budget`, then `direct_budget_used`; `muster_pages_total{outcome=\"not_delivered\"}` counts each (`classify` tests in `directmessages_test.go` of `telegram`, `directmessages_integration_test.go`, `test/e2e/direct_messages_telegram_test.go`)."
  - "[C-43.FR-11, C-14.FR-7, C-43.AC-5] A `429` with `retry_after` holds the person's private chat for Pages and Account link replies. Only two distinct chats limited within 60 seconds hold the whole Connection, as for the chats of Destinations. Held Pages are due again at the hold's end and nothing is dropped. The bot answers an Account link on the interactive path only when the chat and Connection allow it (`directmessages_test.go` and `start_test.go` of `telegram`, `directmessages_integration_test.go`)."
  - "[C-43.FR-12, C-43.AC-7] A Broken Destination of the same Connection withholds no direct message; no answer to a direct message, a Connection-wide Fatal one such as a revoked token included, makes a Destination, a Connection or a Notification gateway Broken or raises an Internal alert: each direct message through such a Connection ends `direct_refused` (`directmessages_integration_test.go`, `test/e2e/direct_messages_telegram_test.go`)."
  - "[C-43.FR-18, C-32.FR-12, C-43.AC-5] A delivered direct message makes its person an Assignee of the Page's run, as a delivered Mention does, and one that ends Not delivered makes none (`pages_test.go`, `test/e2e/direct_messages_telegram_test.go`)."
  - "[C-43.FR-5, C-43.FR-23, C-43.AC-9] At its attempt a direct message whose rule or chain stopped, and that was never sent, ends `dropped` uncounted; with `organization.direct_messages` off it ends `direct_messages_disabled`, with its link gone `account_link_deleted`, with its Connection deleted `connection_deleted`, and nothing is sent; turned on again, the next Page sends (`directmessages_integration_test.go`)."
  - "[C-43.FR-24, C-23.FR-3, C-43.AC-12] The Request log records each `sendMessage` of a direct message with the person's Telegram id masked in the request and the answer, as a gateway's contact is, and the message's text as any message's; the rows hold no text (`mask_test.go`, `test/e2e/direct_messages_telegram_test.go`)."
  - "[C-43.FR-9, C-43.AC-11] Lint 3 allows `SendDirect` of `delivery.DirectMessenger` only in the delivery worker's `internal/delivery/directmessages.go`, and its fixtures prove a call elsewhere is reported; a Route that names a chain and no Destination delivers its On-call's direct message (`make lint-arch`, `test/e2e/direct_messages_telegram_test.go`)."
  - "[C-11.FR-3] `make load-test` on a lab VM, against `master` in interleaved runs under the e2e lock, shows the Snapshot and delivery figures of NFR-2 unchanged on the common path without direct messages."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 932
---

# S-247. Direct messages sent in Telegram by the delivery worker, with their rank, spacing, retries and Not delivered reasons (BE)

## Scope

**IN**

- The delivery worker's sending of `direct_messages`: the claim, the lease, the token of the Connection's limiter, the
  rank, critical first, the spacing per person and Connection, retries, the stop at an attempt, and the Page's
  outcome with its Assignee and metric (C-43.FR-9 to FR-12, FR-17, FR-18).
- The text and the buttons of a direct message, built at the send from the person's language and the Alert Group,
  never stored (C-43.FR-6, FR-7, FR-22).
- Telegram, the first messenger, end to end: the send, the answers and their reasons, the holds of a `429`, the fake
  server's private chats and the masking in the Request log (C-43.FR-13, C-14.FR-7).
- Lint 3 and its AGENTS.md row: direct messages are sent only by the delivery worker.

**OUT**

- The single edit and the presses on the buttons: S-248 (Telegram), S-249, S-250. Until S-248 merges a press on a
  direct message's button is answered as a button that is no longer valid; the Notes name it.
- Mattermost and Slack: S-249. Bridges: S-250. The unreachable mark of a link after these reasons: S-253.

## Contracts

- **Worker** (`internal/delivery/directmessages.go`, `worker.go`, `query.sql`): `ClaimDueDirectMessages` claims due
  Telegram rows only until other messengers have senders. It takes at most one candidate per Organization,
  Connection and User with `FOR UPDATE SKIP LOCKED` with a lease of the real clock, critical first, then by `next_attempt_at` and id, in a
  rank after rank 1 (the Root-message work of Urgent Alert Groups) and before rank 2 (their configuration edits),
  with bounded visits so other ranks and other people keep moving. Check for Pages after rank 1 on every
  visit, including an empty first claim, after each nonempty batch of Urgent configuration edits and
  after later ranks. This includes the final short batch before lower ranks can claim tokens. Each
  Page drain fixes its cutoff and count at the start and keeps them until the drain ends. Revisit rank 1
  after each nonempty batch of Pages. One head per person means a short batch can still expose a due
  successor, for example after refusing a Page whose Account link was deleted. Give that successor a turn
  before an Urgent configuration edit can take the token. On one replica, a Connection
  token refused to a row of an earlier rank stays reserved through `TokenMargin` for that row. Include direct
  messages in the worker's refusal memo, between rank 1 and rank 2. Across replicas keep a person's
  critical Pages ahead of warnings on the same Connection throughout a limiter wait, including the
  margin. This covers both the existing queue and warnings arriving during the margin. A critical Page
  in Transient backoff leaves due warnings eligible. When a shared spacing or token deadline extends
  that retry, the shared deadline takes priority. Keep the attempt count, the first failure time and
  any longer provider backoff intact. The claim passes its own fresh owner through
  `attempts.go`. A send and a future edit share the unique lease of 0083. An expired lease gets a new owner.
  Lock the Alert Group before the direct message and verify the owner and lease at preparation and settlement.
  At preparation lock the Connection bucket next, then read eligibility and the chat hold again under
  READ COMMITTED. A change to the User, Organization, link, Connection, run or hold that committed during the
  wait takes effect before any token or send. On first use check eligibility before creating a bucket.
  Take a savepoint before the limiter. On a terminal refusal release the bucket by rolling back to that
  savepoint before dispatching the outcome. Keep the Alert Group and message locks. A concurrent Root
  edit takes the delivery row before the bucket. Never re-render while holding the bucket.
  Ignore a stale result. Call the messenger outside a transaction under the worker's context. Once the
  adapter returns an answer, allow up to one `outbound.CallTimeout` to record it even during graceful
  shutdown, under the original owner and lease. A cancelled call with no Telegram answer (Transient
  with no status) keeps the existing lease recovery without spending a retry. Bound the storage of a
  received 429 in the Telegram adapter and interactive path by the same timeout.
  Wake delivery on queueing even without a
  Destination and include the next send and lease expiry in the worker's next wake. A row is due no earlier than the last send to the same
  person through the same Connection plus `direct_message.person_spacing`; one claimed earlier is put back to that
  time without an attempt. Each attempt first applies the stop check of S-246 to a row never sent (`dropped`), then
  the User's status and Role, the Organization's setting, the exact link and the Connection (`direct_messages_disabled`, `account_link_deleted`,
  `connection_deleted`, `no_account_link`), then takes a token of the Connection's limiter only (`subject{connection}`
  of `limiter.go`), and sends. Classification follows the Thread replies' (C-11.FR-8): Transient retried within
  `delivery.transient_backoff` and `delivery.transient_budget` (`direct_budget_used`), Fatal to the reasons of FR-12
  and FR-17. A direct message has no Destination, is never part of a Broken front and is never probed; nothing it
  answers records a Broken state.
- **Adapter interface** (`internal/delivery/delivery.go`): `DirectMessenger`, an optional interface of an `Adapter`
  as `Idempotent` is, with `SendDirect(ctx, c Call, m DirectContent) DirectOutcome` (`EditDirect` comes with S-248);
  `DirectMessage` remains the queue identity and `DirectContent` holds the account's id in the messenger, the language, the lines and the buttons; `DirectOutcome`
  the chat and message ids or the `Outcome` with a reason. The person's account id is personal data: no log line and no
  error carries it.
- **Settle** (`internal/groups/pages.go`, `query.sql`): `SettleDirectMessage`, through the dispatcher as a system
  transition in delivery's transaction, as `SettleCall` is: delivered — the person `delivered`, an Assignee of the
  Page's run (`reachAssignees`, C-32.FR-12), the Page `delivered`; Not delivered — `page_not_delivered` with the
  person and the reason, once per Page; `dropped` — no reason, nothing recorded; `countPages` counts the first two with
  the kind `direct_message`. Count an immediate `no_account_link` once after commit too.
- **Message** (`internal/messages/directmessage.go`, `texts/en.json`, `ru.json`): the lines of C-43.FR-6 from the
  Page, the run's chain, the Schedule and its Team, the Alert Group's Severity level, title, number, link, Route and
  Team, in the person's language (`users.language`, else English), the title cut by `direct_message.title`; the
  buttons Acknowledge and Snooze with the Route's Snooze durations — no Snooze preset, as C-43.FR-7 names only the
  durations — and at most `buttons.MaxSnoozeDurations` as on a Root message. The remaining arguments 254
  and 255 are reserved for presets. Leave the Route intact. Sign the buttons with `internal/buttons` with the new subject `SubjectDirect` (`d`) and the direct message's
  `public_id`. Fit Telegram text to 4096 UTF-16 code units, shortening a long list of Teams at a character
  boundary and keeping the heading, link and buttons. Where a Connection cannot take presses, the plain-text variant with the link and the built-in line that
  says to act in the web UI.
- **Telegram** (`internal/telegram/directmessages.go`, `client.go`, `classify.go`, `adapter.go`): `sendMessage` to the
  person's private chat with `reply_markup` and without `disable_notification`; the answers of C-43.FR-13 and "What
  changes elsewhere" — `403` blocked `bot_blocked`, `403` deactivated and `400` "chat not found" `account_unavailable`,
  `403` "can't initiate conversation" `direct_messages_not_accepted` — while "bot was kicked" stays Fatal for the chats
  of Destinations; the scope tracker of a `429` keys on the chat, the person's private chat for a direct message, so
  two chats within `ConnectionWindow` (60 s) hold the Connection (C-14.FR-7). Expand migration 0084 stores
  `telegram_chat_holds` by Organization, Connection, chat and real-clock receipt time. Pair each 429
  with its business deadline, for ordinary chats and private chats alike. Capture both clocks before
  recording the HTTP response or waiting for any database lock. A callback in `internal/outbound`
  observes a RetryAfter with no access to request or response data. Supply the business clock from
  `internal/connections` alongside the Telegram client's real clock. The Request log and masking stay
  unchanged. The chat keeps its longest hold. For each pair of distinct chats within the window, the
  later answer holds the Connection until its own deadline, whichever commits first. Equal receipt
  times use the longer deadline. Keep the Connection deadline separate from the individual chat's
  deadline in the worker, the interactive path, the bucket, the local gate and the retry time. Preserve the existing
  token margin for Destination retries. A wait past the deadline cannot start another delay. Prune after
  the business hold and a real-clock grace period of one `TelegramWindow` plus one delivery `Lease` expire,
  leaving the full 60-second comparison available to an answer waiting on a lock. A new send
  or future edit observes the hold across replicas, a restart and cancellation of the Page. Two Destinations
  of the same chat count as one chat. In `internal/telegram/start.go` the bot answers an Account link
  through the interactive path after the link decision. Before `sendMessage` check the same holds as
  for a Page and record any new `429` against the same private chat. A held reply leaves the link
  decision intact and never queues. Calls without a chat keep their existing scope.
  Once Telegram has answered, preserve the shared hold even if a test
  budget or the caller's context ends while waiting for the Connection bucket. Use the existing Connection
  bucket, with no synthetic Destination. An ordinary post, edit or reply, including those of Destination
  tests, can wait for its turn after taking a token. Just before HTTP read both the chat and Connection
  holds from one committed snapshot, including a Connection hold another replica set during the wait.
  Reschedule for the later active deadline, keeping each hold's own expiry. A local gate that already
  prevents a call still checks the shared deadlines for its target, the channel for a post or edit
  and the discussion group for a reply. A short Connection hold cannot make a prepared row spend a
  second token during a longer chat hold. Other chats keep their own deadlines. A Page takes its
  token after waiting for its turn. After looking up the bot and preparing the request, make a final
  check before `sendMessage`. Lock the Alert Group, the leased message and the Connection bucket in
  that order. Check the private chat and Connection holds under the bucket lock and read the current
  run, User, Organization, exact Account link and Connection again. Verify the lease on the real clock
  after any waits. An expired or replaced owner must neither send nor settle. Apply the same stop and
  refusal rules as at preparation, before a hold. Take no second token. Renew the current lease for
  the call, release all locks and check expiry again before HTTP. A stop during the call still leaves
  an accepted Page delivered. If a hold appeared during the lookup, return `NotSent` and retry at
  the later active deadline. Keep only the Connection deadline at the local gate. Record no new
  `429` receipt, attempt, error class or `direct_message_attempt_failed` for this wait.
  A shared hold before HTTP reschedules the work without counting
  a `muster_delivery_attempts_total` attempt or logging `delivery_attempt`, including an edit, a reply, a
  pointer or a fallback. A prior request still counts. In a Destination test run a hold makes no
  `destination.tested` entry unless an earlier request of the step left Muster (C-42.FR-10). When a
  shared hold prevents a plain retry after a rejected HTML request, the Destination test and each step
  show the actual HTML request with its 400 response. The step still counts that request as sent.
- **Fake Telegram** (`internal/fakes/faketelegram/`): the messages to a person's private chat are listed by the
  existing `GET /_fake/messages` (their `chat` is the person's id, with the text, `reply_markup`,
  `disable_notification` and edits); new is the state of a person towards a bot, `PUT /_fake/people/{user}` with
  `{"started": false}` or `{"blocked": true}`, which `sendMessage` answers as Telegram does (F-132) — `POST
  /_fake/private` keeps its meaning, a person's message to the bot. Faults per chat: the shared `Fault`
  (`internal/fakes/fakeserver/fakeserver.go`) gains `body_contains`, a text the request's body must contain for the
  fault to hit, so that `/_fake/faults` scripts `429`, Transient and Fatal answers on one person's `sendMessage`
  (`"chat_id":<id>`) without hitting every other one; every fake takes it. AGENTS.md's paragraph on the fakes names
  them. Match both path and body and answer a Telegram 429 with its JSON parameters.
- **Request log** (`internal/requestlog/mask.go`): the `chat_id` of a `sendMessage` to a person's private chat, and the
  chat and user ids of its answer, are masked as a gateway's contact is (C-23.FR-3 as revised; C-43.FR-24).
  Mask echoes before truncation. The lint 5 probe in `secretleak.go` checks the sender, errors and Request log,
  including the URL. A lint-only entry exercises the worker’s send without a database. Account ids and tokens stay out of log fields and metrics.
- **Lint 3** (`internal/archlint/archlint.go`, a third `MessengerConfig` for `DirectMessenger` with `SendDirect` only,
  allowed only in `internal/delivery/directmessages.go` — the lint fails on a configured method the interface lacks
  (`callrules.go`), so `EditDirect` joins the configuration with the method, in S-248; fixtures in `testdata/rule3/`);
  check allowed and forbidden calls through the actual walk of `callrules.go`. AGENTS.md's row of lint 3 names the direct message as a send that only the delivery worker makes.
- **Metrics and log events**: `muster_pages_total`'s `kind` gains `direct_message` (`PageKinds` in
  `internal/metrics/catalogue.go`, the HELP text and its row in `reference.md`); `direct_message_sent`, `direct_message_not_delivered`
  and `direct_message_attempt_failed` with the Connection, the Alert Group, the `public_id`, the reason or the error
  class, never the person's account id. Register `telegram_chat_holds` in `metrics.ShortLivedTables` so the
  Leader can count the rows it deletes in `muster_short_lived_rows_pruned_total`.
- **schema.md** §5: the claim of `direct_messages`, its lease, its rank and the spacing.
- **Settings**: `direct_message.person_spacing` (P-98, decided), `direct_message.title` (P-99),
  `connection.telegram.limiter`, `delivery.transient_backoff`, `delivery.transient_budget`.

## Steps

1. Write the message and its texts, and the button subject. Check: `directmessage_test.go` (the lines, the languages,
   no label, the cut title), `buttons_test.go` (the subject within 64 bytes).
2. Write `DirectMessenger`, the claim, the rank, the spacing, the attempt and the settle. Check:
   `directmessages_test.go`, `rounds_test.go` (the rank order), `pages_test.go`, `directmessages_integration_test.go`
   (spacing, critical first, the stop at an attempt, retries, the budget, no Broken state).
3. Write the Telegram sender, its mapping, the fake server's people and the faults by body. Check:
   `directmessages_test.go` of `telegram`, `faketelegram_test.go`, `fakeserver_test.go`.
4. Write the masking, the metric, the log events, lint 3 and the wiring. Check: `mask_test.go`, `make lint-arch`, the
   metric catalogue check of `make ci`. Check 0084 up/down/up, the previous replica's writes and two replicas
  sharing spacing and holds (two private chats, a private and an ordinary chat, two Destinations of one chat).
  Check a stopped Page followed by a new one, expiry and a late answer, relinking and a change of Role.
  Cover 254 through 257 Snooze durations, 21 Team names of 200 characters, a shared chat hold during a
  Destination test run, arrival during a backlog and a refused Connection token across rounds. Advance the
  clock during a batch of Urgent configuration edits, then queue a Page. Cancel after a 429 while the
  Connection bucket is locked. Check the shared chat's request, metric, log and retry time.
  Cancel the worker as Telegram confirms delivery. Advance the real clock beyond the lease and run a
  second replica. Check one send, the delivered Page and person, and one increment of the metric.
  Check an interrupted request without an answer separately from a received refusal or Transient answer.
  With a Connection bucket locked, disable direct messages, demote the User or set a hold before releasing
  the lock and verify no token or call is spent. Of a seven-second hold only two seconds remain after a
  five-second lock wait. Two chats limited 59 seconds apart share a Connection hold despite a late settlement.
  Test swapped delays and commit orders, a third chat, repeated and simultaneous answers, and an enabled
  Request log that advances both clocks. Race a refused Page against a pending edit on the same Connection.
  Test a one-token-per-second limiter with a second replica at the token boundary, a new warning before the
  margin ends and a Transient backoff. Combine a shorter Transient backoff with each shared delay and
  check the next token on a second replica. Queue a Page during two Urgent configuration edits in a
  batch of three and verify it takes the last token before a non-Urgent edit. Queue a Page during an
  empty rank 1 claim and replace a link with
  a second Page already due for that person. Check the HTML request and 400 response when the plain
  retry is held on the Destination test, the post, the edit and the reply of a test run. Pause a prepared
  Root message before its turn. Have a second replica commit a Connection hold from two private chats.
  Check no HTTP call, attempt metric or attempt log before the deadline, then check delivery. Cover
  overlapping and expired holds, edits, replies, Destination tests and the already-held path. Pause two
  prepared posts for one chat before their turns. Test a 30-second chat hold and a seven-second Connection
  hold in both orders. Both rows retry after the longer wait. When only the chat remains held, the
  Connection token stays available to another chat. Check shared holds between Account link replies
  and Pages on the fake Telegram server with manual clocks. Pause a Page during the Connection
  lookup and set the hold from another replica before resuming. Repeat with a new owner, a stop
  and changes in eligibility. Advance the real clock during the final bucket wait.
5. Write `test/e2e/direct_messages_telegram_test.go`. Check: the Verification below; the load test on a lab VM.

## Verification

`TestIntegrationTelegramAccountLinkHolds` in `internal/delivery` checks that a Page's hold prevents
the bot from replying to `/start` in that chat. A reply's hold leaves a Page to a different chat
free to send. Two seconds after a reply in chat A gets a one-second hold, a `429` on a Page in chat B
holds the Connection for a Page in chat C. A reply and a Page limited in the same chat count once.

`TestIntegrationTelegramPreparedPage` pauses a Page after it took a token. While it looks up the bot,
one Account link reply holds its chat or replies in two other chats hold the Connection. Check that
the fake sees only the replies and that the Page waits without a new receipt, failure log or attempt.
After expiry the fake receives the Page once. `TestTelegramPreparedPage` also checks overlapping
deadlines and advances the business clock between the last read and settlement.

`TestIntegrationTelegramPageBeforeSend` pauses the same lookup. Expire the lease and deliver
on a second replica. Resuming the first makes no second request and changes no outcome. In separate
runs delete the Account link, turn off direct messages, demote the User or Acknowledge the Alert
Group. Check the refusal reason or the drop, the person's outcome and the absence of a request,
attempt or second token. `TestTelegramPageBeforeSend` checks lease expiry and cancellation during
the final check with manual clocks and the fake Telegram server.

`TestShortLivedPruningOfTelegramChatHolds` in `internal/leader` runs the Leader's `short_lived_pruning`
task twice. Deleting two expired holds raises `muster_short_lived_rows_pruned_total{table="telegram_chat_holds"}`
by two. The second run finds no rows and leaves the counter unchanged.

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; CLK=localhost:8082/_dev/clock; FTG=127.0.0.1:18081/_fake
# As in S-246: ivan's Telegram link and the rule Direct message, wait 3 minutes, Direct message; a new Alert Group G.
DM() { curl -s $FTG/messages | jq --argjson id "$IVAN_TG" '[.[] | select(.chat == $id and (.text | startswith("Page · "))) ]'; }     # ivan's private chat with the bot
DM | jq -r '.[-1].text'
# Page · critical
# Step 1 of the chain devops · On-call of Infrastructure Main · important
# PaymentsAPIDown
# #123 http://localhost:8080/alert-groups/AG…
# Route Payments · Team Infrastructure
DM | jq -c '.[-1].reply_markup.inline_keyboard | map(map(.text))'   # [["Acknowledge"],["Snooze 1h","Snooze 4h",…]]
DM | jq '.[-1].disable_notification'                                   # false
curl -s localhost:8082/metrics | grep 'muster_pages_total{.*kind="direct_message"'       # …outcome="delivered"} 1
curl -s "${A[@]}" $API/alert-groups/$G | jq -c '[.assignees[].user.login]'               # ["ivan"]
curl -s -X POST $CLK -d '{"advance_seconds": 180}'; DM | jq length                  # 2
# blocked: the next Page ends bot_blocked
curl -s -X PUT $FTG/people/$IVAN_TG -d '{"blocked":true}'
# a new Alert Group H:
curl -s "${A[@]}" $API/alert-groups/$H/timeline | jq -c '[.items[] | select(.event=="page_not_delivered") | .reason]'   # ["bot_blocked"]
# spacing: ten Pages for ivan within a second (ten Alert Groups through the fake Alertmanager), unblocked
# Advance the development clock in 2-second steps between sends. The fake dates are real time.
DM | jq '.[-10:][] | .text | split("\n")[0]'    # the critical ones first
psql postgres://muster:muster@127.0.0.1:55432/muster -tAc "
  WITH batch AS (SELECT sent_at, message_id::bigint AS id FROM direct_messages
                 WHERE state = 'sent' AND chat_id = '$IVAN_TG' ORDER BY sent_at DESC LIMIT 10)
  SELECT count(*), min(elapsed) FROM (
    SELECT sent_at - lag(sent_at) OVER (ORDER BY id) AS elapsed FROM batch
  ) s"   # 10 rows, at least one second apart
# a fault on ivan's chat only: {"path":"/bot*/sendMessage","status":429,"retry_after_seconds":5,"body_contains":"\"chat_id\":'$IVAN_TG'"}
# the Request log masks ivan's Telegram id
R=$(curl -s "${A[@]}" "$API/request-log?connection=$TGCONN&operation=sendMessage&limit=1" | jq -r '.items[0].id')
curl -s "${A[@]}" $API/request-log/$R | jq -r '.request_body, .response_body' | grep -c "$IVAN_TG"     # 0
```

`test/e2e/direct_messages_telegram_test.go` repeats these and adds each fault of AC-5 through `/_fake/faults`, a `429`
on two chats within a minute holding the Connection, a Broken Destination of the same Connection while a direct
message is delivered, the setting turned off while a row waits, and the Acknowledge while a Page waits for the
spacing. Keep `TestDirectMessagePages`'s pending and stop checks deterministic by
holding Telegram on the real limiter or with a scripted 429. Distinguish Account link replies from Pages.
Check the ten sends on the business clock and the stored rows on two replicas. The pull request attaches the
load-test result against `master`.

## Open questions

None.

## Notes

- Suggested commit: `feat(delivery): send pages by direct message in telegram from the delivery worker`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. Migration 0084 adds the
  shared chat holds. 0083 remains unchanged.
- Hot path (lead rules): the rank and the claim are in `Round`, so the pull request attaches `make load-test` against
  `master` on a lab VM (NFR-2), on the common path without direct messages.
- The interim on `edge` until S-248: the buttons are sent and signed, and a press on them, whose subject the press
  path does not know yet, is answered as a press it cannot bind and changes nothing; the message is not edited.
- A time in a later line (S-248) is in the person's time zone, else the Organization's (`organization.time_zone`), as
  the language is the person's, else English.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-43.FR-1 | partial | one message per action that runs, in Telegram; the edit of an earlier one never happens, S-248 |
| C-43.FR-5 | partial | the stop at an attempt; the rest is S-246 |
| C-43.FR-6 | partial | the text, in Telegram; Mattermost and Slack S-249, Bridges S-250 |
| C-43.FR-7 | partial | Telegram's keyboard; S-249, S-250 for the others |
| C-43.FR-9 | partial | the worker's claim, lease, token, classification and rank; the table is S-246 |
| C-43.FR-10 | full | |
| C-43.FR-11 | partial | Telegram's holds; Mattermost and Slack S-249, Bridges S-250 |
| C-43.FR-12 | partial | never Broken, Telegram's answers; S-249, S-250 |
| C-43.FR-13 | partial | Telegram; S-249, S-250 |
| C-43.FR-17 | partial | the outcomes and Telegram's reasons; S-249, S-250 |
| C-43.FR-18 | partial | Assignees, `page_not_delivered`, the metric's kind |
| C-43.FR-22 | partial | the content of a message; the documentation S-256 |
| C-43.FR-23 | partial | queued messages not sent while the setting is off |
| C-43.FR-24 | partial | the Request log for Telegram; S-249, S-250 |
| C-43.AC-1 | partial | sent and counted; the queue is S-246 |
| C-43.AC-2 | partial | Telegram; S-249, S-250 |
| C-43.AC-5 | partial | Telegram's faults; S-249, and S-250 with the `Idempotency-Key` |
| C-43.AC-7 | partial | Telegram; S-249, S-250 send through the same worker |
| C-43.AC-8 | full | |
| C-43.AC-9 | partial | nothing sent while off, the next Page sends once on |
| C-43.AC-11 | partial | the direct message of a Route without a Destination is sent; the warning S-255 |
| C-43.AC-12 | partial | the Request log masks the person's Telegram id |
| C-11.FR-2 | partial | revised for L2: the delivery worker sends the direct messages of Pages; their edit S-248; the text S-256 |
| C-11.FR-3 | partial | revised for L2: the rank of direct-message sends; the edits' rank S-248 |
| C-14.FR-7 | partial | the reasons of a direct message and the hold of a person's chat; the text S-256 |
| C-23.FR-3 | partial | revised for L2: the person's Telegram id masked; S-249, S-250, the text S-256 |
| C-32.FR-10 | partial | `page_not_delivered` with the reasons of a direct message; the text S-256 |
| C-32.FR-12 | partial | a delivered direct message makes an Assignee; the text S-256 |
| C-32.FR-19 | partial | `muster_pages_total`'s kind `direct_message` |

---
id: S-233
title: The steps of a test run for Bridge and outgoing webhook Destinations (BE)
capability: C-42
kind: be
layer: L2
depends_on: [S-231, S-074, S-081, S-126, S-044, S-045, S-177, S-212]
covers: [C-42.FR-2, C-42.FR-3, C-42.FR-4, C-42.FR-6, C-42.FR-11, C-42.AC-2, C-42.AC-4]
files_touched:
  - api/openapi.yaml
  - internal/api/destinations.go
  - internal/api/destinations_test.go
  - internal/bridge/teststeps.go
  - internal/bridge/teststeps_test.go
  - internal/bridge/testmsg.go
  - internal/bridge/client.go
  - internal/webhooks/teststeps.go
  - internal/webhooks/teststeps_test.go
  - internal/webhooks/testevent.go
  - internal/webhooks/template.go
  - internal/destinations/query.sql
  - internal/destinations/testruns.go
  - internal/destinations/testruns_test.go
  - internal/destinations/testmentions.go
  - internal/destinations/testmentions_test.go
  - internal/delivery/teststeps.go
  - internal/delivery/teststeps_test.go
  - internal/runtime/runtime.go
  - design/db/schema.md
  - test/e2e/destination_test_runs_bridge_test.go
  - test/e2e/destination_test_runs_webhook_test.go
acceptance:
  - "[C-42.FR-2, C-42.FR-3] A step-by-step test of a Bridge Destination makes the eight steps of S-231 in order as the Bridge protocol's requests that delivery sends for each lifecycle event — the Publication of the Root message, of the kind `test` and Quiet, with the `layout` and its `order`, the edits within the bridge's edit window — past it, as `limits.edit_max_age_seconds` of `info` less `bridge.edit_window_margin` on the business clock or the bridge's refusal `edit_window_closed` says, no call for a status the message shows and otherwise the Root message posted again with the pointer reply under the old one — and the Thread replies under the last `thread_ref`, each request under an idempotency key of the run, the step and the request — each through the interactive path with the Connection's and the Destination's limiters, the token masked, the answer truncated and masked, and the error class of the Bridge's classification; the Root message carries \"🧪 Test message\" as the first of the layout's `notices`, as `api/bridge.yaml` says of a test message, and a bridge that answers `rate_limited` ends the step `retry_after`, while `limited` stays for a step that finds no limiter token within the budget (`teststeps_test.go` of `bridge`, `test/e2e/destination_test_runs_bridge_test.go`)."
  - "[C-42.FR-11] The built-in texts of the Test message of a Bridge or webhook run — the marker, the buttons' labels, \"Would mention:\", and the names of the example people, which are all an outgoing webhook's requests carry of them — are in the language of the source's Route, for the built-in example that of the first Route, by name, that names the Destination; the notice of a Bridge run and the `layout` it carries read \"🧪 Тестовое сообщение\" for a Route in Russian (`teststeps_test.go` of `bridge` and `webhooks`, `test/e2e/destination_test_runs_bridge_test.go`)."
  - "[C-42.FR-2, C-42.AC-2] A step-by-step test of an outgoing webhook Destination in events mode delivers one event for each step, marked `test: true` like the `test` event of C-16.FR-1 — the events `created` for Created, `alerts_added` for New Alert, then the events of the lifecycle step in its place (`acknowledged`, `reminder`, `takeover`, `snoozed`, `resolved`, `unresolved`) — each with `version` 1, the number of its step as its `sequence`, Quiet, under a `webhook-id` that the step keeps when it is made again, and the signature of the Signing secret, which the fake endpoint verifies; its answers are shown masked, truncated and as untrusted text; in mode `both` the `event` request comes before the template request of each step (`teststeps_test.go` of `webhooks`, `test/e2e/destination_test_runs_webhook_test.go`)."
  - "[C-42.FR-2, C-42.AC-2] In template mode the fake endpoint receives the \"create\", \"update\" and \"reply in thread\" requests that the Destination's templates build for each step — after \"open thread\" once, when the Destination has it, and none of a Thread reply without \"reply in thread\", as delivery sends none — with the extraction rules applied to the \"create\" answer and the extracted id used by the next steps' \"update\" and \"reply in thread\" as delivery uses it, Secrets masked in the shown requests and the values extracted shown; a step whose template fails to render ends with the template error as the step's error and stops the run (`teststeps_test.go`, `test/e2e/destination_test_runs_webhook_test.go`)."
  - "[C-42.FR-4, C-42.AC-4] Each Loud step of a Bridge or webhook run lists whom the Destination's Mention entries would mention with the reason of each that would mention nobody — a person with no Account link in the Identity space of the bridge's Connection, a group or everyone that the bridge's `info` does not declare, while an outgoing webhook takes every person as data, by their login, the Owner of a Reminder too — and the names are plain text after \"Would mention:\": the `mentions` of a Bridge request and the Mentions as data of a webhook request are empty, no \"Mention not delivered\" is recorded and no warning of the Destination changes (`testmentions_test.go`, `teststeps_test.go`, the e2e tests)."
  - "[C-42.FR-3, C-42.FR-6] A Bridge or webhook run adds no row of `deliveries`, `thread_replies` or `webhook_events`, writes no Alert Group, Alert, Timeline, Note or Assignee, never reconciles its messages and counts only in `muster_client_requests_total` with the client `interactive`; the first step of a successful run ends the Broken state of a Broken Destination as C-16.FR-7 says; a webhook run's outgoing requests pass the outbound address policy and are masked in the Request log as the kind `test` under one check run (`teststeps_test.go`, the e2e tests, `make lint-arch`)."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 840
---

# S-233. The steps of a test run for Bridge and outgoing webhook Destinations (BE)

## Scope

**IN**

- The stepper of S-231 for a Bridge and for an outgoing webhook in events mode, template mode and `both`: the eight
  steps as protocol requests and as events or templated requests, with masking, classes, "Would mention:" and no Mention
  data (C-42.FR-2, FR-3, FR-4, FR-6).

**OUT**

- The run, the order, the expiry and the Audit log: S-231. Mattermost: S-231; Telegram and Slack: S-232.
- The presses on a Bridge's Test message and the text commands in its Thread: S-234.
- The `order` of the blocks in a bridge's layout: S-212, which this story reads.

## Contracts

- **Stepper**: `delivery.Stepper` of S-231 implemented by `*bridge.Tester` in `internal/bridge/teststeps.go` beside
  `testmsg.go`, and by `*webhooks.Tester` in `internal/webhooks/teststeps.go` beside `testevent.go`. The Bridge stepper
  builds the envelope of each step from the `messages.Source` of S-231 with the bridge adapter's own layout, edit-window
  rules and idempotency keys (S-074, S-081, S-126), sending through `internal/bridge`'s client — the protocol client
  stays the only caller, its edit and Thread reply also returning the answer, which a step shows (`client.go`); the
  webhook stepper renders the event of each step with `internal/webhooks`'s body builder (`testevent.go`), or the
  template requests with its template engine and the Destination's Secrets, and extracts values from the "create"
  answer.
- **State of a run** (`delivery.StepInput` and `StepOutcome`, `testruns.go`): what a stepper keeps between steps — a
  Bridge's last `thread_ref`, when its Root message was posted and the status it shows, an outgoing webhook's extracted
  values and whether "open thread" ran — is the `State` of a step, stored with its result in `results` and never shown
  by a read; a step is given the run's public_id, who makes it, its business time and the State of the last step that
  succeeded, so that a step made again starts from it. No migration.
- **Spec** (`api/openapi.yaml`, then generated): `TestRunRequest.name` gains `pointer_reply` (a Bridge), `event`,
  `create` and `open_thread` (an outgoing webhook, whose "update" and "reply in thread" are `update` and
  `reply_in_thread`) and `TestRunRequest` gains `extracted`, as `TestStep` has it, which `internal/api/destinations.go`
  maps; `OutgoingWebhookEvent.test` and `sequence` describe the events of a run; `createDestinationTestRun` names every
  type as having steps.
- **Registry and wiring**: `internal/destinations/testruns.go` gains the two types; `internal/runtime/runtime.go` wires
  them; with this story merged no Destination type answers `501` for a run.
- **Mentions**: the reasons of these types are those `testmentions.go` has — `no_account_link`, `mention_unavailable`
  for a target a bridge's `info` does not declare — and an outgoing webhook takes every person as data, by their login:
  `GetTestRunUser` (`query.sql`) names a webhook's Owner so. The webhook's "Mentions as data" and the bridge's
  `mentions` are left empty in the requests (the names are text, as in S-231).
- **Events** (events mode): the event for each step is the event name delivery uses for that lifecycle event
  (`webhook_events` names, C-15.FR-2), with `test: true`, the number of the step as its `sequence`, and `version` 1;
  the signing is the one of S-044.
- **Fake servers**: `internal/fakes/fakebridge` and `internal/fakes/fakewebhook` keep the requests in order, the
  bridge's edits and Thread replies with the `thread_ref` sent, the chat's messages, edits and threads, and verify
  signatures, as they do: unchanged.
- **Log events, metrics, settings**: those of S-231; none are added.

## Steps

1. Write the Bridge stepper. Check: `teststeps_test.go` of `bridge` (the envelopes, the edit window and the pointer
   reply, masking, `rate_limited`, `layout.order`).
2. Write the webhook stepper for events and template modes. Check: `teststeps_test.go` of `webhooks` (the events with
   `test: true`, the signature, the three templated requests, the extracted id, `both`, a template error).
3. Register the two types, keep the State of a step in the run, and name a webhook's Owner by login. Check:
   `testruns_test.go`, `testmentions_test.go`, `TestIntegrationTestRuns`.
4. Write the e2e tests; the two fakes already record what they read. Check: the Verification below; `make lint-arch`.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; FBR=127.0.0.1:18094/_fake; FWH=127.0.0.1:18093
# A: the Admin's header array, as in S-231. muster dev seeds none of the Destinations "bridge-alerts" (the demo Connection
# "Example Bridge", channel ch-alerts), "auto" (events mode, /hook/auto, its Signing secret registered with PUT
# $FWH/_fake/secrets/auto) and "chat" (template mode, the chat recipe of /chat/chat, the Secret token): create them through the API
step_all() { D=$(curl -s "${A[@]}" $API/destinations | jq -r --arg n "$1" '.items[] | select(.name==$n) | .id')
  RID=$(curl -s -X POST "${A[@]}" $API/destinations/$D/test-runs -d '{"source":{"kind":"example"},"severity_level":"critical"}' | jq -r .id)
  for i in 2 3 4 5 6 7 8; do curl -s -X POST "${A[@]}" $API/destinations/$D/test-runs/$RID/steps | jq -r '.name + " " + (.requests[0].response_status|tostring)'; done; }
step_all bridge-alerts
# the Publication is the envelope, each later step an edit of it (the whole envelope Muster sent) or a Thread reply
curl -s $FBR/messages | jq -c '.[-1] | {k: .envelope.kind, t: (.envelope.layout.notices[0] | test("Test message")), e: (.edits | length), r: (.replies | length)}'
# {"k":"test","t":true,"e":6,"r":3}; the last edit: curl -s $FBR/messages | jq -c '.[-1].edits[-1].layout.notices[0]'
# past an edit window (PUT $FBR/config limits.edit_max_age_seconds 300, a Connection check, the development clock
# advanced 240 s): a new status posts the Root message again and the pointer reply under the old one
# C-42.AC-2: events mode: one event per step, marked test: true, verified with the Signing secret
step_all auto
curl -s $FWH/_fake/received/auto | jq -c '[.[] | {e: .body.event, t: .body.test, ok: (.signatures_valid > 0)}]'
# [{"e":"created","t":true,"ok":true},{"e":"alerts_added",…}, ... eight in order, all signed correctly]
# template mode: "create", "update" and "reply in thread"
step_all chat
curl -s $FWH/_fake/requests | jq -r '[.[] | .path] | join(" ")'     # the create path, then the update and the reply paths of the templates, in order
# the extracted id of the "create" answer is used by the later requests; Secrets are [redacted] in the result of a step
R=$(curl -s -X POST "${A[@]}" $API/destinations/$D/test-runs -d '{"source":{"kind":"example"}}')
jq -c '.steps[0].requests[0].request.headers' <<<"$R"   # the Secret's header reads [redacted]
# C-42.AC-4 and no Mention data
curl -s $FBR/messages | jq -c '[.[] | .envelope.mentions] | flatten | length'      # 0
psql "$MUSTER_DB" -c "select (select count(*) from webhook_events), (select count(*) from deliveries)"   # as before
```

`test/e2e/destination_test_runs_bridge_test.go` and `…_webhook_test.go` repeat these through the API, as S-231's
`destination_test_runs_test.go` does, for mode `both` too (the `event` request before the template request), with a
template that fails to render, where the run stops with the template error, with `rate_limited` answered once and the
step made again, past an edit window, on a Broken Destination whose first step ends its Broken state, and in Russian.

## Open questions

None.

## Notes

- Suggested commit: `feat(destinations): add step-by-step test runs for bridge and outgoing webhook destinations`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. No migration.
- A webhook that is an outgoing endpoint of a third party receives these requests for real, marked `test: true` in
  events mode; in template mode the templates build the requests from the Alert Group they read, so nothing Muster adds
  marks a test there: the built-in example reads as an Alert Group "HighErrorRate" whose summary is "Error rate above
  5%" (the Note said "Test message" in the summary, which the example does not have). The documentation page of S-239
  says so.
- The Bridge protocol's client stays the one place that talks to a bridge (lint 4 and ADR-0017); the stepper calls it
  and the `muster bridge check` command is unchanged.
- The Test message of a Bridge run is of the kind `test`, which `api/bridge.yaml` gives a test message sent from the
  Destination page, and Quiet (`notify: false`) on every step, as the Test message of C-16 and every Test message of a
  Telegram run are (S-232, C-42.FR-4). Whether a Quiet message makes a sound depends on the bridge. The Verification
  previously said `root`. The line "Would mention:" stands after the mark in the body and among the notices of the `layout`, so that a
  bridge that renders `layout` shows it too.
- A step's requests to a bridge have the idempotency keys `test-<Destination>-<run>-<step>-<request>`, so that a step
  made again after a lost answer gets the first result, replayed; the replayed message shows the same step, so no edit
  follows it. An outgoing webhook's event keeps a `webhook-id` of the run and the step; its template requests get a new
  one each, as delivery's do.
- Past a bridge's edit window a test run follows delivery's rules (S-081): no call for the status the message shows, a
  Root message posted again with the pointer reply otherwise; a test run never retires its Root message, so it has no
  final edit (the contract said "the pointer reply and final edit where `info` says it cannot edit"; `info` says how
  long the bot can edit, and the final edit is only for a Destination that leaves). An edit the bridge refuses as
  `edit_window_closed` is shown with its answer and the class `none`, as delivery counts it no failure, and the step
  goes on by the rules of the window at once.
- The example people of a run are no Users, so an event of an outgoing webhook names no `owner` while they own its Alert
  Group (`OutgoingWebhookEvent.test` says so); the person who runs the test is its `owner` while they do.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-42.FR-2 | partial | the steps for a Bridge and a webhook; Mattermost is S-231, Telegram and Slack S-232 |
| C-42.FR-3 | partial | the interactive path, masking and classes for the two; the others are S-231, S-232 |
| C-42.FR-4 | partial | "Would mention" and no Mention data for the two; the others are S-231, S-232 |
| C-42.FR-6 | partial | no writes and no counts for the two; the others are S-231, S-232 |
| C-42.FR-11 | partial | the language of the Test message's texts for a Bridge and a webhook; Mattermost is S-231, Telegram and Slack S-232 |
| C-42.AC-2 | full | |
| C-42.AC-4 | partial | the entry that mentions nobody in a Bridge and a webhook; Mattermost is S-231, Telegram and Slack S-232 |

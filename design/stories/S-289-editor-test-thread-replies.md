---
id: S-289
title: "Keep one editable test reply per root and event (BE)"
capability: C-45
kind: be
layer: L2
depends_on: [S-288, S-233]
covers: [C-45.FR-6, C-45.FR-10, C-45.FR-11, C-45.AC-6, C-11.FR-2]
files_touched:
  - internal/api/messagetests.go
  - internal/api/messagetests_test.go
  - internal/messagetests/query.sql
  - internal/messagetests/sessions_integration_test.go
  - internal/messagetests/replies.go
  - internal/messagetests/replies_test.go
  - internal/archlint/callrules.go
  - internal/archlint/archlint.go
  - internal/archlint/archlint_test.go
  - internal/archlint/secretleak.go
  - internal/archlint/testdata/editorcalls/**
  - internal/requestlog/mask.go
  - internal/requestlog/mask_test.go
  - internal/mattermost/adapter.go
  - internal/mattermost/client.go
  - internal/mattermost/editortest_test.go
  - internal/telegram/adapter.go
  - internal/telegram/client.go
  - internal/telegram/editortest_test.go
  - internal/slack/adapter.go
  - internal/slack/client.go
  - internal/slack/editortest_test.go
  - internal/bridge/delivery.go
  - internal/bridge/client.go
  - internal/bridge/editortest_test.go
  - internal/fakes/fakemattermost/editortests.go
  - internal/fakes/faketelegram/editortests.go
  - internal/fakes/fakeslack/editortests.go
  - internal/fakes/fakebridge/editortests.go
  - internal/delivery/interactive.go
  - internal/delivery/delivery.go
  - internal/delivery/telegram.go
  - internal/telegram/copies.go
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - internal/outbound/client.go
  - internal/outbound/client_test.go
  - test/e2e/editor_test_thread_replies_test.go
acceptance:
  - "[C-45.FR-6, C-45.AC-6] Editing the same event twice keeps a single current reply. Choosing another event starts a separate slot. Replacing the root leaves its former replies available for manual cleanup only."
  - "[C-45.FR-10, C-45.FR-11, C-45.AC-6] A reply without a root prompts for one. Losing an answer or the Bridge replay store leaves the outcome unknown. No implicit retry creates a second reply. A different discussion chat cannot inherit an old ID."
verify: "make ci test-integration e2e-go E2E_REPLICAS=2"
operator_attention: false
issue: 1018
---

# S-289. Keep one editable test reply per root and event (BE)

## Scope

**IN**

- A test reply belongs to its own current root and event type. Edit the known reply only at its original address. On Bridge use editThreadReply only if advertised. Missing support offers a confirmed new reply.

**OUT**

- S-302 owns removal. Ordinary C-42 posts and Alert Group replies never become editor-owned.

## Contracts

- [C-45](../prd/l2/C-45-message-previews-and-editor-tests.md) · C-45.FR-6, C-45.FR-10, C-45.FR-11, C-45.AC-6.
- `createMessageTestOperation`, `message_test_posts`, `message_test_operations`, `delivery.Adapter`, `replyInThread`, `editThreadReply`, `edit_thread_replies`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Extend interactive delivery, fake edit operations and architecture checks together. Model Telegram channel posts and linked discussion copies separately. Check the event ID, current root and thread address immediately before a call. Use the same no-replay transport policy as the S-288 test root while retaining the Bridge key. Surface gone with edit_window_closed as a reason to offer a confirmed replacement only.
3. Prove the successful and refused or degraded cases in `test/e2e/editor_test_thread_replies_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go E2E_REPLICAS=2`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

Send one test reply of each kind to a root and then update one twice. Inspect fake IDs and edit counts. Toggle Bridge flags and replays independently. With a lost response retry the same operation on replica two and require one create, no renewal and no invented ID. Warm the connection, accept a reply and close before headers with replays=false. Count HTTP creates at the fake across both replicas. Expect exactly one before confirmation and no binding without an ID. Run the required race in the Go e2e suite with `E2E_REPLICAS=2`. Send the first request to replica one and the identical operation to replica two. Assert both replica IDs actually participated before counting requests captured at the fake.

**Failure check.** A reply without a root prompts for one. Losing an answer or the Bridge replay store leaves the outcome unknown. No implicit retry creates a second reply. A different discussion chat cannot inherit an old ID.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-302. Never send to an installation used by customers.
- Suggested commit — `feat(destinations): keep one editable test reply per root and event`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-45.FR-6 | full | — |
| C-45.FR-10 | partial | S-284, S-285, S-286, S-288, S-290 |
| C-45.FR-11 | partial | S-287, S-288, S-302, S-290 |
| C-45.AC-6 | full | — |
| C-11.FR-2 | partial | S-288, S-302 |

---
id: S-289
title: "Keep one editable test reply per root and event (BE)"
capability: C-45
kind: be
layer: L2
depends_on: [S-288, S-233]
covers: [C-45.FR-6, C-45.FR-10, C-45.FR-11, C-45.AC-6, C-11.FR-2]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/api/messagetests.go
  - internal/api/messagetests_test.go
  - internal/api/messageprofiles.go
  - internal/api/messageprofiles_test.go
  - internal/api/problem.go
  - internal/messagetests/query.sql
  - internal/messagetests/operations.go
  - internal/messagetests/operations_test.go
  - internal/messagetests/replies.go
  - internal/messagetests/replies_test.go
  - internal/messagetests/sessions_integration_test.go
  - internal/delivery/interactive.go
  - internal/delivery/limiter_test.go
  - internal/archlint/archlint.go
  - internal/archlint/archlint_test.go
  - internal/archlint/secretleak.go
  - internal/archlint/testdata/rule3/internal/delivery/adapter.go
  - internal/archlint/testdata/rule3/internal/delivery/interactive.go
  - internal/requestlog/mask_test.go
  - internal/mattermost/editortest.go
  - internal/mattermost/testmsg.go
  - internal/slack/editortest.go
  - internal/slack/profile.go
  - internal/telegram/editortest.go
  - internal/telegram/client.go
  - internal/bridge/editortest.go
  - internal/bridge/client.go
  - internal/fakes/faketelegram/chats.go
  - internal/fakes/faketelegram/faketelegram_test.go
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
- `createMessageTestOperation`, `getMessageTestSession`, `getMessageTestOperation`, `ProfilePreview.Reply`,
  `message_test_sessions`, `message_test_posts`, `message_test_operations`, `telegram_post_copies`,
  `delivery.Editor`, `replyInThread`, `editThreadReply`, `edit_thread_replies`.
- The slot is `root` or the exact `PreviewThreadEvent` selected by `draft.simulation.event` with an
  explicit source. A reply needs a current root generation and the expected event revision, zero for
  the first send. The session exposes the latest operation for each attempted event of that generation.
  `last_operation` continues to describe the root. Count editor sends, keeping a Telegram automatic
  copy as a separate known address for cleanup without counting it as a second send.
- A missing root returns `409 message_test_root_required`. A missing verified Telegram association
  returns `409 message_test_thread_unavailable`. Neither starts a send. Keep these independent of
  `409 message_test_slot_conflict` for a stale or busy slot. While a Bridge create or replacement is
  pending, another creation under the same root returns that conflict. After reading the result, a
  new request uses the last confirmed Thread reference. Edits keep the reference returned for that
  particular reply. Different event slots can be edited independently.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Extend OpenAPI and the API conventions before code. Add scoped sqlc queries on the existing
   0097 tables. Run `make generate` and lint the specification. Check the existing root input.
2. Under the session lock check generation, revision, prior outcomes and confirmation. Learn Telegram
   copies from the verified buffer by Organization, Connection, channel, post and discussion. Test
   current and former addresses, equal local IDs, concurrent claims, late results and failed result
   commits on PostgreSQL 14 and 17. Keep the root revision and other event slots intact on reply changes.
3. Extend the narrow interactive editor methods, architecture rule 3 and its fixtures, rule 5 probes
   and Request log tests together. Verify the exact Thread address and inert payload on all four
   channels. Preserve the Thread ID in the fake Telegram edit response. Keep the mandatory Bridge key
   and the root's single-attempt transport. Run adapter and delivery tests and `make lint-arch`.
4. Select the matching `ProfilePreview.Reply` through the existing draft path. Reject a missing or
   mismatched selection before acceptance. Check credentials, source, binding, slot, deadlines and
   capabilities after waits at the start boundary. Call the verified client outside the transaction.
   Commit the result, address, activity and audit together. Test both reads, duplicate requests, access
   changes and expired claims. Keep the installation gate closed and support at 2.
5. Exercise `test/e2e/editor_test_thread_replies_test.go` on two running processes. Check the rendered
   preview against the actual requests and verify the acceptance statements and regressions below.
   Finish with `make ci test-integration e2e-go E2E_REPLICAS=2`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

Send one test reply of each kind to a root and then update one twice. Inspect fake IDs and edit counts. Toggle Bridge flags and replays independently. With a lost response retry the same operation on replica two and require one create, no renewal and no invented ID. Warm the connection, accept a reply and close before headers with replays=false. Count HTTP creates at the fake across both replicas. Expect exactly one before confirmation and no binding without an ID. Run the required race in the Go e2e suite with `E2E_REPLICAS=2`. Send the first request to replica one and the identical operation to replica two. Assert both replica IDs actually participated before counting requests captured at the fake.

On all channels compare the marked draft and selected event with the preview. Inspect inert actions,
mentions, Audit log, Broken and delivery counters. Include legacy and structured Bridge layouts, keys
retained, keys lost and `replays=false`. Check cancellation, explicit confirmation and one additional
send with a new key. Reject a concurrent Bridge creation and use the previous answer's Thread
reference on the next one. Verify unsupported edits, `gone` and `edit_window_closed` separately.

**Failure check.** Reject an absent root, unknown publication, missing or mismatched Telegram copy,
changed discussion, wrong Mattermost author, channel or root, and missing or foreign Slack `thread_ts`.
Do not fall back to another address, silently create a root or delete an unexpected post. A lost answer,
failed commit or lost Bridge replay store cannot authorize an automatic retry or activity renewal.
A former generation's result remains readable by the authorized owner but cannot replace a current reply.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-302. Never send to an installation used by customers.
- The 32 paths follow the S-288 implementation. The operation and session already exist, so extend
  their handlers, shared draft renderer and transaction checks without another operation registration
  or migration. The existing Telegram learner verifies the incoming pair. Read its buffer without
  changing production delivery. The existing interactive editor, single-attempt transport, Request log
  masks and disconnect fault cover the new calls. Register methods in the existing rule 3 configuration
  and actual fixtures. Exercise the four clients together in `internal/messagetests/replies_test.go`.
- Mattermost and Slack need a test mark on the reply form as well as the root. The native fakes and
  Bridge already store and edit replies, including the original Thread reference. Only the Telegram
  fake needs to carry that reference into its edit response. Reuse the two-process root harness for
  the same lost-response and recovery evidence without changing ordinary C-11 behavior.
- Suggested commit — `feat(destinations): keep one editable test reply per root and event`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-45.FR-6 | full | — |
| C-45.FR-10 | partial | S-284, S-285, S-286, S-288, S-290 |
| C-45.FR-11 | partial | S-287, S-288, S-302, S-290 |
| C-45.AC-6 | full | — |
| C-11.FR-2 | partial | S-288, S-302 |

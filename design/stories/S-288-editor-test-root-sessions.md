---
id: S-288
title: "Send and update a marked test Root message in an editor session (BE)"
capability: C-45
kind: be
layer: L2
depends_on: [S-284, S-287, S-234]
covers: [C-45.FR-5, C-45.FR-10, C-45.FR-11, C-45.AC-5, C-11.FR-2, C-16.FR-1]
files_touched:
  - api/openapi.yaml
  - internal/api/problem.go
  - design/db/schema.md
  - internal/db/migrate_test.go
  - internal/db/migrations/0096_message_test_sessions.up.sql
  - internal/db/migrations/0096_message_test_sessions.down.sql
  - internal/runtime/runtime.go
  - internal/api/server.go
  - design/prd/l1/defaults.md
  - internal/api/messagetests.go
  - internal/api/messagetests_test.go
  - internal/messagetests/query.sql
  - internal/messagetests/sessions_integration_test.go
  - internal/messagetests/operations.go
  - internal/messagetests/operations_test.go
  - internal/archlint/callrules.go
  - internal/archlint/archlint.go
  - internal/archlint/archlint_test.go
  - internal/archlint/secretleak.go
  - internal/archlint/testdata/editorcalls/**
  - internal/requestlog/mask.go
  - internal/requestlog/mask_test.go
  - internal/delivery/interactive.go
  - internal/delivery/destinationtest.go
  - internal/delivery/delivery.go
  - internal/mattermost/editortest.go
  - internal/telegram/editortest.go
  - internal/slack/editortest.go
  - internal/bridge/editortest.go
  - internal/fakes/fakebridge/editortests.go
  - internal/fakes/fakeserver/fakeserver.go
  - internal/fakes/fakeserver/fakeserver_test.go
  - api/README.md
  - sqlc.yaml
  - internal/leader/tasks.go
  - internal/outbound/client.go
  - internal/outbound/client_test.go
  - internal/bridge/client.go
  - internal/bridge/client_test.go
  - test/e2e/editor_test_root_sessions_test.go
acceptance:
  - "[C-45.FR-5, C-45.AC-5] A successful edit keeps the same ID. When editing is impossible only explicit confirmation starts a new operation. A lost reply, worker crash or failed result commit never authorizes automatic recreation, even on Bridge."
  - "[C-45.FR-10, C-45.FR-11, C-45.AC-5] Another user, changed target or expired session cannot edit. A failed or unknown outcome never renews activity. No real mentions, commands, Broken change or real delivery counts occur. Audit the operation and outcome. On a reused connection even a transport replay counts as a second request."
verify: "make ci test-integration e2e-go E2E_REPLICAS=2"
operator_attention: false
issue: 1017
---

# S-288. Send and update a marked test Root message in an editor session (BE)

## Scope

**IN**

- An authorized user can publish a marked test root and edit it in a session bound to that user, Organization and target. Expire after four idle business hours. A repeated operation returns recorded state without sending again after an uncertain result.

**OUT**

- S-289 owns reply slots. S-302 removes known posts manually. S-290 owns restoring a tab.

## Contracts

- [C-45](../prd/l2/C-45-message-previews-and-editor-tests.md) · C-45.FR-5, C-45.FR-10, C-45.FR-11, C-45.AC-5.
- `createMessageTestSession`, `getMessageTestSession`, `createMessageTestOperation`, `getMessageTestOperation`, `message_test_sessions`, `message_test_operations`, `message_test_posts`, `message_test.idle_timeout`, `ADR-0005`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Prepare the additive migration and document the read and write boundary. Verify the previous state remains readable and a disposable database completes up, down and up.
2. Persist identity and claim state before an interactive delivery call. Serialize the root slot across replicas and commit result, binding and renewal together. Mask Request log entries and test inert buttons, duplicate requests and late results. Carry a no-replay policy for editor creates through the Bridge and outbound clients. Retain the required Idempotency-Key. Exercise the transport on a reused connection and verify actual requests at the fake. Leave ordinary C-11 retries unchanged. Refuse expired operations immediately and make removal of inactive bindings idempotent.
3. Prove the successful and refused or degraded cases in `test/e2e/editor_test_root_sessions_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go E2E_REPLICAS=2`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

On two replicas POST one test root and lose the fake response. Repeat the same operation through the other replica. Expect unknown and one external create. Advance the dev clock to just before and exactly four hours. Compare success and failure with C-38 and C-42 on a Broken Destination. Warm the Bridge connection and enable replays=false. Have the fake persist the root and disconnect before response headers. Count HTTP creates at the fake, including any transport repeats. Exactly one request with its key precedes confirmation, activity does not advance and the ID stays unknown. Run the required race in the Go e2e suite with `E2E_REPLICAS=2`. Send the first request to replica one and the identical operation to replica two. Assert both replica IDs actually participated before counting requests captured at the fake.

**Failure check.** Another user, changed target or expired session cannot edit. A failed or unknown outcome never renews activity. No real mentions, commands, Broken change or real delivery counts occur. Audit the operation and outcome. On a reused connection even a transport replay counts as a second request.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-302. Never send to an installation used by customers.
- Suggested commit — `feat(destinations): send and update a marked test Root message in an editor session`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-45.FR-5 | full | — |
| C-45.FR-10 | partial | S-284, S-285, S-286, S-289, S-290 |
| C-45.FR-11 | partial | S-287, S-289, S-302, S-290 |
| C-45.AC-5 | full | — |
| C-11.FR-2 | partial | S-289, S-302 |
| C-16.FR-1 | partial | S-270, S-271, S-272, S-273 |

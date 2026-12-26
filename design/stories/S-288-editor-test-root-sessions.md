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
  - api/README.md
  - design/db/schema.md
  - internal/api/messageprofiles.go
  - internal/api/messageprofiles_test.go
  - internal/api/messagetests.go
  - internal/api/messagetests_test.go
  - internal/api/problem.go
  - internal/api/server.go
  - internal/archlint/archlint.go
  - internal/archlint/archlint_test.go
  - internal/archlint/callrules.go
  - internal/archlint/secretleak.go
  - internal/archlint/testdata/rule3/internal/delivery/adapter.go
  - internal/archlint/testdata/rule3/internal/delivery/interactive.go
  - internal/bridge/client.go
  - internal/bridge/client_test.go
  - internal/bridge/editortest.go
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - internal/db/migrations/0097_message_test_sessions.up.sql
  - internal/db/migrations/0097_message_test_sessions.down.sql
  - internal/delivery/interactive.go
  - internal/delivery/limiter_test.go
  - internal/fakes/fakeserver/fakeserver.go
  - internal/fakes/fakeserver/fakeserver_test.go
  - internal/mattermost/editortest.go
  - internal/messageprofiles/impact_store.go
  - internal/messagetests/operations.go
  - internal/messagetests/operations_test.go
  - internal/messagetests/query.sql
  - internal/messagetests/sessions_integration_test.go
  - internal/messagetests/target.go
  - internal/metrics/catalogue.go
  - internal/outbound/client.go
  - internal/outbound/client_test.go
  - internal/publicid/publicid.go
  - internal/publicid/publicid_test.go
  - internal/requestlog/mask.go
  - internal/requestlog/mask_test.go
  - internal/runtime/runtime.go
  - internal/slack/editortest.go
  - internal/telegram/editortest.go
  - test/e2e/editor_test_root_sessions_test.go
  - test/e2e/mark_test_destinations_test.go
  - test/upgrade/editor_test.go
  - test/upgrade/identity.go
acceptance:
  - "[C-45.FR-5, C-45.AC-5] A successful edit keeps the same ID. When editing is impossible only explicit confirmation starts a new operation. A lost reply, worker crash or failed result commit never authorizes automatic recreation, even on Bridge."
  - "[C-45.FR-10, C-45.FR-11, C-45.AC-5] Another user, changed target or expired session cannot edit. A failed or unknown outcome never renews activity. No real mentions, commands, Broken change or real delivery counts occur. Audit the operation and outcome. On a reused connection even a transport replay counts as a second request."
verify: "make ci test-integration e2e-go E2E_REPLICAS=2 upgrade-check"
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

1. Specify session and operation requests, responses, public IDs, authorization, conflicts and recovery in
   OpenAPI and the API conventions first. Document and expand the schema in 0097. Include the confirmed current
   and previous addresses, root generations, event slots, separate Telegram pairs and per-address cleanup
   outcomes required by S-289 and S-302. Add scoped sqlc queries. Run `make generate` and lint the specification.
2. Verify up, down and up on disposable PostgreSQL 14 and 17, including the boundary at 0096. Test the
   scoped state transitions, duplicate and concurrent keys, slot serialization and real failed result commit.
   Keep the installation gate closed and support at 2. Reuse the short-lived pruning task for expired rows.
   Preserve the original audit context at acceptance. Finalize abandoned operations in the pruning
   transaction before cascading the session deletion. Verify a second pass and a crash with no intervening read.
3. Build the interactive editor path with its own narrow adapter methods and architecture rule 3 fixtures.
   Retain the mandatory Bridge key and exclude transport replay even on a reused connection. Test the shared
   fake's disconnect after persistence, all four channels, inert buttons, masking and rule 5. Run the client
   and adapter checks and `make lint-arch`. Check the editor operations directly in delivery, including
   invalid inputs, limiter refusal and the handling of ambiguous results. Keep ordinary C-11 retries unchanged.
   Mask Telegram copies and edits in polling and webhook Request log bodies, including a lost creation
   response. Preserve the address evidence for S-289.
4. Register the operations. Reuse draft validation and rendering. Check the source, target, actor, editor,
   credential and expiry again after waiting, immediately before committing started. Dispatch through the
   verified client. Audit acceptance and outcome without content. Commit the result, slot and activity
   together. Test lost ownership, late results, explicit confirmation and both sides of the four-hour boundary.
   Recheck both original deadlines after the last Audit log wait. Exercise lock contention between a live
   probe and dispatch with changing Telegram permissions and Bridge limits. Compare the effective Bridge
   properties. Verify both reads on a stale source and field pointers rooted at `/draft` for both writes.
5. Exercise the two running processes in `test/e2e/editor_test_root_sessions_test.go`. Compare fake requests,
   saved addresses, activity, Audit log, Broken and delivery observations. Run `make ci test-integration e2e-go
   E2E_REPLICAS=2` and the two upgrade checks below.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

On two replicas POST one test root and lose the fake response. Repeat the same operation through the other replica. Expect unknown and one external create. Advance the dev clock to just before and exactly four hours. Compare success and failure with C-38 and C-42 on a Broken Destination. Warm the Bridge connection and enable replays=false. Have the fake persist the root and disconnect before response headers. Count HTTP creates at the fake, including any transport repeats. Exactly one request with its key precedes confirmation, activity does not advance and the ID stays unknown. Run the required race in the Go e2e suite with `E2E_REPLICAS=2`. Send the first request to replica one and the identical operation to replica two. Assert both replica IDs actually participated before counting requests captured at the fake.

Run `make upgrade-check PREVIOUS_MUSTER=… CANDIDATE_MUSTER=…` separately for v0.2.5 at
`0095e25396c89bfa23ebc4ad3f55c825ffed1433` (schema 87) and C-44 at
`905ab81c0c8945d53e6865593e55bf32da974162` (schema 95). Keep both executable checks. On PostgreSQL 14
and 17 verify the old process writes before and after expansion, the marker survives, old work finishes
and the candidate restarts on schema 97. At 96 only the marker and gate exist. At 97 the session tables
exist but the mixed installation cannot admit an editor write, create work or send a message.

**Failure check.** Another user, changed target or expired session cannot edit. A failed or unknown outcome never renews activity. No real mentions, commands, Broken change or real delivery counts occur. Audit the operation and outcome. On a reused connection even a transport replay counts as a second request.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-302. Never send to an installation used by customers.
- The same two-replica acceptance check must cover the committed claim, transport and actual request count.
  Keep the six transport and fake paths with the session work for that proof. The shared fake server can
  disconnect after a successful write. The existing Bridge fake already supports retained and lost keys.
  Register the new public IDs and update the previous tests that stopped at schema 96. The API server already
  has the editor service. Register the four methods in `internal/api/server.go`. The existing
  `TestNotImplemented` checks that map against the entire specification. The sqlc configuration already
  covers this package and the four-hour default is documented.
- Reuse the target reader, profile draft handler and interactive limiter. Put the adapter boundary in
  `interactive.go` and extend the actual rule 3 fixture. Use `limiter_test.go` beside the existing interactive
  operation tests to verify which adapter methods can run and what an editor receives from them. The four
  channel tests in messagetests exercise this path across packages, outside delivery's own coverage.
  The existing short-lived pruning task accepts another
  table through runtime registration and the metric catalogue. No new Leader task or external deletion is needed.
  The interface remains unavailable outside isolated development before S-302.
- Share the existing `CheckDraft` checks from `internal/messageprofiles/impact_store.go`. The editor must
  check the same credential, permissions, retention and reference versions in the transaction that records
  the start of the operation, without opening another transaction or holding locks during a messenger call.
- For the temporary dev path lock the phase and require an active, fresh Organization, the original
  `editor_since` cutoff for new rows, a live caller and the C-44 checks for earlier or unknown owners.
  Both supported upgrade pairs predate 0096 and remain closed even under `muster dev`. The support
  number alone cannot identify a build. The intermediate 0096 server has no session handlers or worker.
- Review of failure paths exposed a gap when an editor does not reopen after a crash. Extend the
  unshipped 0097 operation row to preserve only the audit metadata needed to record a terminal result.
  The same pruning task can then record the outcome after a target or permission change. Use the
  business clock for publication and edit windows and the real clock for ownership. No earlier migration
  or new hand-written path is needed.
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

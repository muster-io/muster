---
id: S-287
title: "Mark test Destinations and bind confirmation to the actual target (BE)"
capability: C-45
kind: be
layer: L2
depends_on: [S-283, S-231]
covers: [C-45.FR-4, C-45.FR-11, C-45.AC-4]
files_touched:
  - Makefile
  - api/openapi.yaml
  - api/README.md
  - design/db/schema.md
  - internal/api/destinations.go
  - internal/api/destinations_test.go
  - internal/api/messagetests.go
  - internal/api/messagetests_test.go
  - internal/api/problem.go
  - internal/api/profile.go
  - internal/api/server.go
  - internal/api/server_test.go
  - internal/archlint/secretleak.go
  - internal/connections/connections.go
  - internal/connections/connections_test.go
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - internal/db/migrations/0096_test_destinations.up.sql
  - internal/db/migrations/0096_test_destinations.down.sql
  - internal/destinations/destinations.go
  - internal/destinations/mark_only_test.go
  - internal/destinations/query.sql
  - internal/destinations/write.go
  - internal/keyring/keyring.go
  - internal/keyring/replicas.go
  - internal/keyring/replicas_test.go
  - internal/keyring/replicas_integration_test.go
  - internal/messagetests/query.sql
  - internal/messagetests/target.go
  - internal/messagetests/target_test.go
  - internal/messagetests/target_integration_test.go
  - internal/runtime/runtime.go
  - internal/runtime/runtime_test.go
  - sqlc.yaml
  - test/e2e/mark_test_destinations_test.go
  - test/upgrade/editor_test.go
  - test/upgrade/harness.go
  - test/upgrade/identity.go
  - test/upgrade/identity_test.go
  - test/upgrade/migrations_test.go
acceptance:
  - "[C-45.FR-4, C-45.AC-4] An upgraded Destination starts unmarked. Marking requires destinations:write. A user without destinations:test cannot send even to a marked Destination. Replacing the Connection or chat revokes a prior confirmation."
  - "[C-45.FR-11, C-45.AC-4] The target analysis is testable in isolated dev. Before activation editor session operations remain closed and cannot enqueue work. A feature flag alone is not sufficient evidence of edit, delete or replay support. Verify each row of the channel matrix before accepting new operations."
verify: "make ci test-integration e2e-go upgrade-check"
operator_attention: false
issue: 1016
---

# S-287. Mark test Destinations and bind confirmation to the actual target (BE)

## Scope

**IN**

- A Destination is ordinary unless explicitly marked for tests. Filter and identify marked Destinations. For an ordinary target preview its actual address and require an explicit warning acknowledgement bound to that address and revision.

**OUT**

- S-288 introduces the session tables in 0097 and consumes confirmations. S-290 owns the Destination form.
  Only S-302 advertises support 3 and enables all Editor test session operations together. No editor send,
  edit, removal or background dispatch belongs here.

## Contracts

- [C-45](../prd/l2/C-45-message-previews-and-editor-tests.md) · C-45.FR-4, C-45.FR-11, C-45.AC-4.
- `createDestination`, `getDestination`, `listDestinations`, `updateDestination`, `previewMessageTestTarget`, `destinations.is_test`, `MessageTestTarget`, `message_profile_upgrade`, `RecordReplica`, `replicas`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Specify `is_test`, the list filter, `previewMessageTestTarget`, its errors and `Me.message_tests_ready`
   in OpenAPI and the API conventions first. Expand to 0096 and document the schema. Add scoped sqlc inputs for
   the marker, target and independent editor readiness. Run `make generate` and lint the specification.
2. Check the migration on PostgreSQL 14 and 17, including up, down and up on disposable databases. Keep profile
   activation, writer 2 and the existing registration SQL compatible. Keep the editor gate closed. Order the last
   incompatible refresh, removal, re-registration and activation through the phase row. Test a populated database
   with a vanished replica, a fresh install, a returning old replica, both commit orders, rollback, restart,
   remaining claims, pending preparation and the real-clock drain. Race a retained lease outside the pending
   indexes against the scan, checking commit and rollback on both database versions. A live support-3 owner's
   work remains valid. Hold `LockPresentationBatch` while changing display labels, refreshing and replacing real
   registrations and removing earlier replicas. Check that registration and removal take phase locks before
   updating the shared history. Bind each scan to the revision at its first phase lock. Test a second candidate
   opening the gate between that lock and the scan, then closing it while a writer holds a lease. Check that all
   registration paths of the current binary still report 2.
3. Implement marker reads, writes and filtering for the four messengers. Exercise the default, an omitted marker
   on update, explicit false, If-Match, `managed_by`, the Audit log, an Outgoing webhook and an unchanged Broken
   Destination. Test user, token and Service account permissions separately.
4. Resolve the actual target under the C-44 access rules. Use the interactive clients with fresh bot and channel
   checks, including Telegram's numeric channel and linked discussion and the current Bridge `info` and
   `checkChannel`. Test changed addresses, revisions, bot identity at the same revision, capabilities, edit and
   delete limits and revocation during a wait. Expire a token and a session while waiting for a Destination lock.
   Exercise a reflected bot token on success and failure through lint 5. Check the ordinary warning and a stale
   confirmation in isolated dev.
5. Exercise the running binary in `test/e2e/mark_test_destinations_test.go`. Compare fake requests, Broken,
   delivery and audit observations. Run `make ci test-integration e2e-go` and both `make upgrade-check` pairs below.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

Read an existing messenger Destination and expect `is_test=false`. Mark it, filter both ways, update through
an old client and explicitly clear it. POST `/message-test-targets/preview` and change the chat while keeping
the public ID. Resubmit the previous proof and expect 409. Check the closed editor readiness independently of
Message profiles and verify that no Editor test session or operation exists and no message was sent.

For each previous revision run `make upgrade-check PREVIOUS_MUSTER=… CANDIDATE_MUSTER=…` on PostgreSQL 14 and 17.
Preserve the v0.2.5 checks at `0095e25396c89bfa23ebc4ad3f55c825ffed1433` (schema 87). Run the separate C-44
checks at `905ab81c0c8945d53e6865593e55bf32da974162` (schema 95). Verify executable digests, full VCS revisions,
reported versions and both schema versions. Refuse identical, unverified or unexpected inputs. Start and write
with the old process first. Observe old work finishing, old reads and writes after expansion, the marker across
an old update and candidate restart, queue counts and zero new editor operations. Reverse migrations only in the
separate disposable migration check.

**Failure check.** The target analysis is testable in isolated dev. Before activation editor session operations remain closed and cannot enqueue work. A feature flag alone is not sufficient evidence of edit, delete or replay support. Verify each row of the channel matrix before accepting new operations.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-302. Never send to an installation used by customers.
- The original steps put migration before the API contract and omitted the second upgrade fixture, schema-version
  assertions, caller readiness, Connection client access, confirmation key purpose and tests for these boundaries.
  The two starting versions exercise the same expansion and its compatibility with old writes.
- `messagetests` owns the editor gate and binding queries together. A database trigger also covers old `RecordReplica`
  calls, refreshes and removals. The existing profile readiness query and registration SQL stay unchanged.
  The mixed-version backfill check exposed a lock cycle when a presentation batch held the phase and waited for
  an Alert Group. Record the latest incompatible refresh in the installation-wide drain. A display-only change
  leaves this history alone. Only an active Organization needs an editor gate change. Order the existing profile
  drain trigger after the phase locks on removal too, restoring the old name on reversal.
  Use the existing `GetConnection` to build clients and the C-44 permission checks for current credentials.
  The Bridge protocol scopes each bot to one token. Bind it privately, keeping the same identity after re-encryption.
  The active profile phase stops tracking retained claims. A separate revision on `message_profile_drain`
  keeps the editor switch short without reversing the lock order of presentation changes.
  The [defaults](../prd/l1/defaults.md#message-profiles) already define `destination.is_test` as false.
- The target integration test uses database lock observation and the business clock to reproduce credential
  expiry between messenger reads and before issuing a confirmation. The rule 5 registry exercises the new
  credential path through the same target reader and checks its output, errors and logs.
- Suggested commit — `feat(destinations): mark test Destinations and bind confirmation to the actual target`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-45.FR-4 | full | — |
| C-45.FR-11 | partial | S-288, S-289, S-302, S-290 |
| C-45.AC-4 | full | — |

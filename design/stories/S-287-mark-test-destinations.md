---
id: S-287
title: "Mark test Destinations and bind confirmation to the actual target (BE)"
capability: C-45
kind: be
layer: L2
depends_on: [S-283, S-231]
covers: [C-45.FR-4, C-45.FR-11, C-45.AC-4]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - design/db/schema.md
  - internal/db/migrate_test.go
  - internal/db/migrations/0096_test_destinations.up.sql
  - internal/db/migrations/0096_test_destinations.down.sql
  - internal/runtime/runtime.go
  - internal/api/server.go
  - design/prd/l1/defaults.md
  - internal/destinations/destinations.go
  - internal/destinations/write.go
  - internal/destinations/query.sql
  - internal/api/destinations.go
  - internal/api/destinations_test.go
  - internal/messagetests/target.go
  - internal/messagetests/target_test.go
  - internal/messageprofiles/upgrade.go
  - test/upgrade/editor_test.go
  - sqlc.yaml
  - internal/keyring/query.sql
  - internal/keyring/replicas.go
  - internal/keyring/replicas_test.go
  - internal/keyring/replicas_integration_test.go
  - test/e2e/mark_test_destinations_test.go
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

- S-288 consumes confirmations. S-290 owns the Destination form. S-302 activates the editor operations together.

## Contracts

- [C-45](../prd/l2/C-45-message-previews-and-editor-tests.md) · C-45.FR-4, C-45.FR-11, C-45.AC-4.
- `createDestination`, `getDestination`, `listDestinations`, `updateDestination`, `previewMessageTestTarget`, `destinations.is_test`, `MessageTestTarget`, `message_profile_upgrade`, `RecordReplica`, `replicas`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Prepare the additive migration and document the read and write boundary. Verify the previous state remains readable and a disposable database completes up, down and up.
2. Add the optional field, filter and target analysis. Verify actual capabilities, effective windows, bot identity and thread addressing against clients and fakes. Reserve an editor-only dispatch boundary and a new activation phase. Advertise C-45 phase support on registration and refresh only for a capable binary. Exercise the marker on the isolated candidate. Check the old API still works and session writes fail closed before the new tables exist.
3. Prove the successful and refused or degraded cases in `test/e2e/mark_test_destinations_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go upgrade-check`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

GET an old Destination and expect is_test=false. Mark it, filter the list, reset it and POST /message-test-targets/preview. Change the chat without changing the public ID. Check the old confirmation is invalid. Run the mixed-version fixture to verify session writes stay closed. Do not issue a live editor operation until S-302.

**Failure check.** The target analysis is testable in isolated dev. Before activation editor session operations remain closed and cannot enqueue work. A feature flag alone is not sufficient evidence of edit, delete or replay support. Verify each row of the channel matrix before accepting new operations.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-302. Never send to an installation used by customers.
- For `upgrade-check` supply `PREVIOUS_MUSTER` and `CANDIDATE_MUSTER` as distinct binaries. Use the preceding C-44 build. Record both SHAs, database version, queue counts and outcomes.
- Suggested commit — `feat(destinations): mark test Destinations and bind confirmation to the actual target`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-45.FR-4 | full | — |
| C-45.FR-11 | partial | S-288, S-289, S-302, S-290 |
| C-45.AC-4 | full | — |

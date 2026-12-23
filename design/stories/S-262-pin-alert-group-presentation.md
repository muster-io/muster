---
id: S-262
title: "Pin complete presentation at Alert Group creation (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-300, S-208, S-245]
covers: [C-44.FR-7, C-44.FR-31, C-44.FR-32, C-44.AC-7, C-12.FR-1]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/api/server_test.go
  - design/db/schema.md
  - internal/db/migrate_test.go
  - internal/db/db_test.go
  - internal/runtime/runtime_test.go
  - internal/groups/presentation_integration_test.go
  - internal/routing/messageprofiles.go
  - internal/messageprofiles/profiles.go
  - test/upgrade/migrations_test.go
  - test/upgrade/rolling_test.go
  - internal/db/migrations/0090_group_presentations.up.sql
  - internal/db/migrations/0090_group_presentations.down.sql
  - internal/runtime/runtime.go
  - internal/api/server.go
  - internal/groups/presentation.go
  - internal/groups/presentation_test.go
  - internal/messageprofiles/upgrade.go
  - internal/messageprofiles/upgrade_test.go
  - internal/groups/grouping.go
  - internal/groups/dispatcher.go
  - internal/groups/dispatcher_test.go
  - internal/logging/events.go
  - internal/groups/query.sql
  - internal/messageprofiles/query.sql
  - internal/api/messageprofiles.go
  - test/upgrade/presentations_test.go
  - internal/keyring/query.sql
  - internal/keyring/replicas.go
  - internal/keyring/replicas_test.go
  - internal/keyring/keyring_test.go
  - test/e2e/pin_alert_group_presentation_test.go
  - test/e2e/preview_message_profile_drafts_test.go
acceptance:
  - "[C-44.FR-7, C-44.AC-7] A pre-upgrade Alert Group keeps the last known 0.2.5 presentation. For a new Alert Group a concurrent profile save produces exactly one coherent revision, including for later Destinations and Reopen."
  - "[C-44.FR-31, C-44.FR-32, C-44.AC-7] A late legacy write leaves dirty work or is refused at activation. Crash and resume creates neither holes nor duplicates. No backfill alone publishes or edits a Root message."
verify: "make ci test-integration e2e-go upgrade-check"
operator_attention: false
issue: 991
---

# S-262. Pin complete presentation at Alert Group creation (BE)

## Scope

**IN**

- The Alert Group keeps a self-contained effective document for every channel and Thread for its lifetime. Its frozen choices include all status styles, templates, exclusions and selected Link rule IDs. Retained versions and the source profile may disappear independently.

**OUT**

- S-301 stores subsequent compatibility effects. S-276 performs the production cutover.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-7, C-44.FR-31, C-44.FR-32, C-44.AC-7.
- `alert_groups`, `alert_group_presentations`, `message_profile_upgrade`, `message_profile_dirty`, `replicas`, `organizations`, `message_profiles`, `routes`, `getMessageProfileUpgradeStatus`, `system-status:read`, `RecordReplica`, `replicas`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Prepare the additive migration and document the read and write boundary. Verify the previous state remains readable and a disposable database completes up, down and up.
2. Install the write fence and dirty tracking before the first batch. Materialize at creation only through groups. Exercise changed Organization inputs, Route deletion, late commit, old leases and idempotent backfill. Expose phase and counts to an authorized operator without document contents. Record the supported phase through RecordReplica on registration, refresh and re-registration. Missing support means legacy. Exercise two binaries with identical displayed dev labels but different support, SHAs and replica IDs.
3. Prove the successful and refused or degraded cases in `test/e2e/pin_alert_group_presentation_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go upgrade-check`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

Run the S-300 fixture, interrupt after one committed batch, change time_zone or instance_labels and a Route from 0.2.5, then resume. Compare the status endpoint and psql counts of Alert Groups without a presentation. Expect zero after reconciliation and no fake writes. On a separate isolated candidate change the new palette and race creation. Expect one coherent presentation. Never rely on a palette write from the 0.2.5 API.

**Failure check.** A late legacy write leaves dirty work or is refused at activation. Crash and resume creates neither holes nor duplicates. No backfill alone publishes or edits a Root message.

## Open questions

None.

## Notes

- The schema version and migration sequence are pinned in db_test.go as well as migrate_test.go.
  The runtime test double covers the worker, the database tests cover the transaction boundary,
  and the existing rolling and migration checks inspect the new guard and registration.
  Reuse the Route's legacy reader and the Message profile store for the snapshot and status.
  The groups transaction interface and its test double include the new queries. Register
  a content-free diagnostic for a failed batch so a stalled copy is observable.
  Replica integration cases live in replicas_test.go and the recorder double in keyring_test.go.
  The existing migration runner, profile bootstrap and API problem catalogue need no changes.

- In the preview isolation fixture, insert the foreign Organization and its Message profile in
  separate statements so the Organization trigger creates the upgrade row before the profile guard runs.
- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- For `upgrade-check` supply `PREVIOUS_MUSTER` and `CANDIDATE_MUSTER` as distinct binaries. Use the 0.2.5 baseline. Record both SHAs, database version, queue counts and outcomes.
- Suggested commit — `feat(messages): pin complete presentation at Alert Group creation`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-7 | full | — |
| C-44.FR-31 | partial | S-260, S-301, S-276 |
| C-44.FR-32 | partial | S-300, S-301, S-268, S-276 |
| C-44.AC-7 | full | — |
| C-12.FR-1 | partial | S-265, S-276 |

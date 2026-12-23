---
id: S-295
title: "Retain versioned Message profile content on save (BE)"
capability: C-46
kind: be
layer: L2
depends_on: [S-291]
covers: [C-46.FR-1, C-46.FR-9, C-46.AC-1]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - design/db/schema.md
  - internal/db/migrate_test.go
  - internal/db/migrations/0096_profile_history.up.sql
  - internal/db/migrations/0096_profile_history.down.sql
  - internal/api/messageprofiles.go
  - internal/api/messageprofiles_test.go
  - internal/messageprofiles/profiles.go
  - internal/messageprofiles/profiles_test.go
  - internal/messageprofiles/query.sql
  - sqlc.yaml
  - internal/messageprofiles/profiles_integration_test.go
  - internal/messageprofiles/history.go
  - internal/messageprofiles/history_test.go
  - internal/messageprofiles/upgrade.go
  - internal/messageprofiles/impact.go
  - internal/messageprofiles/write.go
  - internal/api/organization.go
  - internal/organization/settings.go
  - internal/organization/query.sql
  - design/prd/l1/defaults.md
  - internal/runtime/runtime.go
  - internal/api/server.go
  - test/upgrade/history_test.go
  - internal/keyring/query.sql
  - internal/keyring/replicas.go
  - internal/keyring/replicas_test.go
  - internal/keyring/replicas_integration_test.go
  - test/e2e/retain_message_profile_versions_test.go
acceptance:
  - "[C-46.FR-1, C-46.AC-1] With a full history at 1 or 50, a concurrent save changes version identity even though the count stays constant. An older deletion confirmation is rejected. Confirmed deletion removes all versions with the profile, keeping Audit log and pinned presentations."
  - "[C-46.FR-9, C-46.AC-1] Only semantic document changes advance history. A no-op, rename or transfer alone creates no content version. A failed save creates none. Lowering the limit cannot remove current content or reuse a number. A current impact handle alone does not confirm version loss. Decline a deletion lacking separate explicit acknowledgement, including requests from earlier clients."
verify: "make ci test-integration e2e-go upgrade-check"
operator_attention: false
issue: null
---

# S-295. Retain versioned Message profile content on save (BE)

## Scope

**IN**

- When history becomes available, initialize exactly one current version for each existing custom profile. Save later content changes and the attributed version atomically. The Organization keeps the latest 50 by default and may select 1 through 100 including current.

**OUT**

- S-292 uses the current editor revision as a draft base. S-296 and S-297 expose history and restoration.

## Contracts

- [C-46](../prd/l2/C-46-message-drafts-and-profile-history.md) · C-46.FR-1, C-46.FR-9, C-46.AC-1.
- `listMessageProfileVersions`, `getMessageProfileVersion`, `MessageProfileVersion`, `message_profile_versions`, `updateOrganization`, `organization.message_profile_history_limit`, `ProfileImpact`, `message_profile_upgrade`, `version_loss_acknowledgement`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Prepare the additive migration and document the read and write boundary. Verify the previous state remains readable and a disposable database completes up, down and up.
2. Add version writes and initial reconciliation behind the C-46 boundary. Exercise two writers, lowering retention during save and a late C-45 save or deletion. Bind analysis to head version, retained set, limit and assignments, and prune in the same protected write. Publish support for the C-46 phase on registration and refresh. Require a separate version_loss_acknowledgement with the displayed count and identity of the retained set. Returning the opaque impact handle alone fails with 409 even for a fresh analysis. Enforce this on every profile deletion path.
3. Prove the successful and refused or degraded cases in `test/e2e/retain_message_profile_versions_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go upgrade-check`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

Run make upgrade-check on PostgreSQL 14 and 17 with C-45 and C-46, interrupt and resume the initial pass, then GET versions. Verify one initial record and no invented history. Test limits 0, 1, 50, 100 and 101, stale deletion and a Reopen after confirmed deletion. Use the old S-281 UI and S-282 provider request shapes, each carrying a freshly computed impact without the new acknowledgement. At both 1 and 50 retained versions expect 409, unchanged assignments, history and audit. Supply the correct explicit acknowledgement in a new API request and verify deletion.

**Failure check.** Only semantic document changes advance history. A no-op, rename or transfer alone creates no content version. A failed save creates none. Lowering the limit cannot remove current content or reuse a number. A current impact handle alone does not confirm version loss. Decline a deletion lacking separate explicit acknowledgement, including requests from earlier clients.

## Open questions

None.

## Notes

- For `upgrade-check` supply `PREVIOUS_MUSTER` and `CANDIDATE_MUSTER` as distinct binaries. Use the preceding C-45 build. Record both SHAs, database version, queue counts and outcomes.
- Suggested commit — `feat(profiles): retain versioned Message profile content on save`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-46.FR-1 | full | — |
| C-46.FR-9 | partial | S-296, S-297, S-298 |
| C-46.AC-1 | full | — |

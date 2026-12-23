---
id: S-301
title: "Preserve the recipients and order of legacy edits (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-262, S-211]
covers: [C-44.FR-8, C-44.FR-31, C-44.FR-32, C-44.AC-8]
files_touched:
  - design/db/schema.md
  - internal/db/migrate_test.go
  - internal/db/migrations/0091_presentation_changes.up.sql
  - internal/db/migrations/0091_presentation_changes.down.sql
  - internal/groups/presentationchanges.go
  - internal/groups/presentationchanges_test.go
  - internal/groups/updates.go
  - internal/groups/move.go
  - internal/groups/query.sql
  - internal/delivery/rerender.go
  - internal/routing/query.sql
  - internal/routing/routes.go
  - internal/organization/query.sql
  - internal/organization/settings.go
  - internal/messageprofiles/projection.go
  - internal/api/routes.go
  - internal/api/organization.go
  - internal/runtime/runtime.go
  - internal/api/server.go
  - test/upgrade/legacy_test.go
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - test/e2e/apply_legacy_message_changes_test.go
acceptance:
  - "[C-44.FR-8, C-44.AC-8] With the worker paused a change to 3 followed by a switch to Detailed with 10 leaves the first Alert Group at 3 and a later one at 10. A second old write affects only those open at its own commit."
  - "[C-44.FR-31, C-44.FR-32, C-44.AC-8] An ambiguous pinned variant prevents even a uniquely mapped current Route update. Repeating a claimed job cannot restore stale Desired state or leak the patch to another Route."
verify: "make ci test-integration e2e-go upgrade-check"
operator_attention: false
issue: null
---

# S-301. Preserve the recipients and order of legacy edits (BE)

## Scope

**IN**

- An accepted legacy write fixes its target Alert Group IDs, changed fields, resolved reset values and their revision at commit. The effect is visible to later events even while the Route rerender worker is stopped. Only wake-ups may coalesce.

**OUT**

- S-276 verifies external edits. S-260 owns the projection used for matching.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-8, C-44.FR-31, C-44.FR-32, C-44.AC-8.
- `updateRoute`, `updateOrganization`, `moveOpenAlertGroups`, `alert_group_presentation_changes`, `routes`, `alert_group_presentations`, `open_group_updates`, `delivery Desired state`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Prepare the additive migration and document the read and write boundary. Verify the previous state remains readable and a disposable database completes up, down and up.
2. Order the save with creation, movement, Resolve and Reopen. Write the overlay and work revision together. Test same-field last write, independent fields, closed-at-save groups, shared base documents and transfer of pending work before Route deletion.
3. Prove the successful and refused or degraded cases in `test/e2e/apply_legacy_message_changes_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go upgrade-check`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

On the isolated candidate pause rerender claims, issue two legacy writes around the switch, Resolve and Reopen. Inspect persisted target IDs and effective previews before resuming. Replay an older job and compare applied revisions and stored values. A failed 422 leaves no work row or success diff.

**Failure check.** An ambiguous pinned variant prevents even a uniquely mapped current Route update. Repeating a claimed job cannot restore stale Desired state or leak the patch to another Route.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- For `upgrade-check` supply `PREVIOUS_MUSTER` and `CANDIDATE_MUSTER` as distinct binaries. Use the 0.2.5 baseline. Record both SHAs, database version, queue counts and outcomes.
- Suggested commit — `feat(messages): preserve the recipients and order of legacy edits`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-8 | full | — |
| C-44.FR-31 | partial | S-260, S-262, S-276 |
| C-44.FR-32 | partial | S-300, S-262, S-268, S-276 |
| C-44.AC-8 | full | — |

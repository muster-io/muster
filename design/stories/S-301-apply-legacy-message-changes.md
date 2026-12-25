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
  - internal/db/db_test.go
  - internal/db/migrations/0091_presentation_changes.up.sql
  - internal/db/migrations/0091_presentation_changes.down.sql
  - internal/groups/presentationchanges.go
  - internal/groups/presentationchanges_test.go
  - internal/groups/updates.go
  - internal/groups/move.go
  - internal/groups/query.sql
  - internal/groups/presentation.go
  - internal/groups/presentationchanges_integration_test.go
  - internal/messages/render.go
  - internal/messages/render_test.go
  - internal/messages/profilepreview.go
  - internal/messages/preview.go
  - internal/routing/query.sql
  - internal/routing/routes.go
  - internal/organization/query.sql
  - internal/organization/organization.go
  - internal/organization/organization_test.go
  - internal/archlint/secretleak.go
  - internal/routing/messageprofiles.go
  - internal/routing/messageprofiles_test.go
  - internal/messageprofiles/upgrade.go
  - internal/messageprofiles/upgrade_test.go
  - internal/messageprofiles/impact_test.go
  - internal/messageprofiles/projection.go
  - internal/messageprofiles/templates.go
  - internal/runtime/runtime.go
  - test/upgrade/migrations_test.go
  - test/upgrade/legacy_test.go
  - api/openapi.yaml
  - api/README.md
  - test/e2e/apply_legacy_message_changes_test.go
  - test/e2e/managed_by_test.go
  - test/e2e/route_message_layout_render_test.go
  - test/e2e/message_profile_impact_test.go
acceptance:
  - "[C-44.FR-8, C-44.AC-8] With the worker paused a change to 3 followed by a switch to Detailed with 10 leaves the first Alert Group at 3 and a later one at 10. A second old write affects only those open at its own commit."
  - "[C-44.FR-31, C-44.FR-32, C-44.AC-8] An ambiguous pinned variant prevents even a uniquely mapped current Route update. Repeating a claimed job cannot restore stale Desired state or leak the patch to another Route."
verify: "make ci test-integration e2e-go upgrade-check"
operator_attention: false
issue: 1030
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

- The database version inventory and upgrade fixture both pin the schema. Exercise the locked
  worker and its transaction in groups. Use the existing profile projection and the creation
  snapshot for the overlay. Organization writes live in organization.go and its transaction
  accessor also belongs on the settings test and lint doubles. The common Renderer loads the
  same result for ordinary events, retries and key rotation. Delivery's rerender.go covers only
  the last of those. No new API operation, permission or problem code is needed.

- Reuse the profile sandbox and single-line checks when an old visibility edit
  enables a private template on an existing recipient. A display key change
  without a change to computed labels requires no delivery revision.
- Extend the impact tests through binding the reset and calling updateRoute.
  A confirmed block deletion can leave a shorter order in the saved positions.
- Exercise both the full C-38 representation and the narrower per-recipient
  delta in routing tests, including a reset under a changed channel parent.
- Keep both draft sample readers independent of the delivery reader. Test the
  saved result through the same reader as delivery and compare Desired state.
- C-38's delayed edit check now pauses the real queue claim. Holding a recipient
  itself would block the first save, which now orders with lifecycle changes.
  Both tests assert one durable wake-up and no duplicate edit.
- In `TestManagedBy`, two Routes each have one open Alert Group. Saving only
  `managed_by` must schedule no work and edit neither Root message. Changing
  the Organization's time zone must edit each original Root message once and
  log one `organization_message_settings` completion per Route with `alert_groups=1`
  across all replicas.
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

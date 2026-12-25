---
id: S-261
title: "Confirm profile changes and bulk replacements atomically (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-260, S-115]
covers: [C-44.FR-5, C-44.FR-30, C-44.FR-35, C-44.AC-5]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/audit/audit.go
  - internal/audit/audit_test.go
  - internal/api/problem.go
  - internal/api/server_test.go
  - internal/api/routes.go
  - internal/api/routes_test.go
  - internal/routing/messageprofiles.go
  - internal/routing/messageprofiles_test.go
  - internal/routing/routes.go
  - internal/routing/query.sql
  - internal/routing/routes_integration_test.go
  - internal/api/messageprofiles.go
  - internal/api/messageprofiles_test.go
  - internal/messageprofiles/profiles.go
  - internal/messageprofiles/profiles_test.go
  - internal/messageprofiles/query.sql
  - sqlc.yaml
  - internal/messageprofiles/profiles_integration_test.go
  - internal/keyring/keyring.go
  - internal/keyring/keyring_test.go
  - internal/managedby/queries_test.go
  - internal/messageprofiles/projection.go
  - internal/messageprofiles/impact.go
  - internal/messageprofiles/impact_store.go
  - internal/messageprofiles/impact_test.go
  - internal/teams/teams.go
  - internal/teams/teams_test.go
  - internal/teams/query.sql
  - internal/api/teams.go
  - internal/api/teams_test.go
  - internal/organization/query.sql
  - internal/api/organization.go
  - internal/runtime/runtime.go
  - internal/api/server.go
  - test/e2e/message_profile_impact_test.go
acceptance:
  - "[C-44.FR-5, C-44.AC-5] Switching the Organization default from A to B moves clean inheritors to B, pins customized inheritors to A and leaves explicit choices intact. Choosing a reset instead clears the displayed local changes only after confirmation."
  - "[C-44.FR-30, C-44.FR-35, C-44.AC-5] A new dependent Route, revoked permission or changed owner invalidates the analysis. An unused Team profile also blocks deletion of its Team. No partial reassignment or success audit survives a failed confirmation."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 990
---

# S-261. Confirm profile changes and bulk replacements atomically (BE)

## Scope

**IN**

- Before deleting a referenced block or profile, changing an assignment, moving a profile or changing a Route owner, show the exact affected objects and local differences. Commit confirmed effects and Audit log entries in one transaction after checking rights and resource revisions again.

**OUT**

- S-281 owns the dialogs. S-295 binds confirmations to retained version identities.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-5, C-44.FR-30, C-44.FR-35, C-44.AC-5.
- `analyzeMessageProfileChange`, `applyMessageProfileChange`, `ProfileImpact`, `deleteTeam`, `updateRoute`, `message_profiles`, `routes`, `teams`, `organizations`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Compute the final ownership graph and an opaque confirmation bound to actor, action, objects and revisions. Test cancellation, loss of one block, Route reassignment, deletion with replacement and transfer to a Team. Verify rollback after the first affected Route.
3. Prove the successful and refused or degraded cases in `test/e2e/message_profile_impact_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

POST /message-profile-changes/preview for a Team transfer, edit an affected Route, then POST /message-profile-changes with the stale analysis. Expect 409. Re-analyse and confirm. Query the Route choices and Audit log together to check only incompatible assignments changed.

**Failure check.** A new dependent Route, revoked permission or changed owner invalidates the analysis. An unused Team profile also blocks deletion of its Team. No partial reassignment or success audit survives a failed confirmation.

## Open questions

None.

## Notes

- Defer the logging copy of an impact batch until its transaction has committed. Reuse the same Audit
  log checks and redaction for these entries. Existing single-entry writers keep immediate logging.
- Propose adding `message-profile-change` to the purposes in ADR-0011 for maintainer review.
  Confirmation uses a separate Keyring sub-key on every replica. The key isolation test covers that purpose.
- Check the old assignment in the Route compatibility writer when one PUT changes both owner and
  profile. Otherwise a replacement in that same request could bypass confirmation.
- Restore saved order inputs by ID on reset after an approved block deletion. The old layout
  writer can no longer find all five positions in that case. New ambiguous edits still fail.
- Keep the graph calculation separate from the locked reads and audited writes in `impact_store.go`.
  Register the new queries that handle management marks and cover the Team deletion guard in its store fixture.
  Include the top-level management mark of the analysis in the API validation inventory.

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): confirm profile changes and bulk replacements atomically`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-5 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-259, S-260, S-270, S-271, S-272, S-273, S-277, S-278, S-281 |
| C-44.FR-35 | partial | S-259, S-277, S-280, S-281, S-282 |
| C-44.AC-5 | full | — |

---
id: S-257
title: "Read the built-in Message profiles and their status styles (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-055, S-115, S-210, S-215, S-245]
covers: [C-44.FR-1, C-44.FR-30, C-44.AC-1]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - design/db/schema.md
  - internal/db/migrate_test.go
  - internal/db/db_test.go
  - internal/db/migrations/0088_message_profiles.up.sql
  - internal/db/migrations/0088_message_profiles.down.sql
  - internal/runtime/runtime.go
  - internal/runtime/runtime_test.go
  - internal/api/server.go
  - internal/api/messageprofiles.go
  - internal/api/messageprofiles_test.go
  - internal/messageprofiles/profiles.go
  - internal/messageprofiles/profiles_test.go
  - internal/messageprofiles/query.sql
  - internal/managedby/queries_test.go
  - sqlc.yaml
  - internal/messageprofiles/profiles_integration_test.go
  - internal/auth/permissions.go
  - internal/auth/permissions_test.go
  - internal/auth/auth_integration_test.go
  - internal/publicid/publicid.go
  - internal/publicid/publicid_test.go
  - internal/runtime/bootstrap.go
  - internal/organization/settings.go
  - internal/organization/query.sql
  - design/prd/l1/reference.md
  - design/prd/l1/defaults.md
  - internal/api/roles.go
  - test/e2e/built_in_message_profiles_test.go
  - test/e2e/managed_by_test.go
acceptance:
  - "[C-44.FR-1, C-44.AC-1] Two startups show exactly one profile per built-in key in the Organization, the same public IDs, Compact selected and the five configured styles."
  - "[C-44.FR-30, C-44.AC-1] A token without profile read access cannot list profiles. A foreign ID exposes neither content nor ownership. A catalogue read cannot grant access to Organization secrets."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 986
---

# S-257. Read the built-in Message profiles and their status styles (BE)

## Scope

**IN**

- Every Organization has immutable Compact and Detailed profiles with stable keys. Admin, Responder and Viewer can list and inspect them. Only Admin receives profile write permission. A new Organization selects Compact.

**OUT**

- S-259 owns refusals on writes and custom copies. S-276 opens the production path.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-1, C-44.FR-30, C-44.AC-1.
- `listMessageProfiles`, `getMessageProfile`, `MessageProfileSummary`, `MessageProfile`, `StatusStyle`, `message_profiles`, `organization.default_message_profile_id`, `message-profiles:read`, `message-profiles:write`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Prepare the additive migration and document the read and write boundary. Verify the previous state remains readable and a disposable database completes up, down and up.
2. Seed each key idempotently in bootstrap after the Organization exists. Race two starters and compare key counts and references. Register permission rows, public ID type and the audit resource before exposing reads.
3. Prove the successful and refused or degraded cases in `test/e2e/built_in_message_profiles_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

GET /message-profiles as all three Roles, follow each ID, restart twice and compare IDs and style values. Query message_profiles grouped by org_id and system key. Expect two singleton rows per Organization and no duplicate inserts.

**Failure check.** A token without profile read access cannot list profiles. A foreign ID exposes neither content nor ownership. A catalogue read cannot grant access to Organization secrets.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): read the built-in Message profiles and their status styles`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-1 | full | — |
| C-44.FR-30 | partial | S-258, S-259, S-260, S-261, S-270, S-271, S-272, S-273, S-277, S-278, S-281 |
| C-44.AC-1 | full | — |

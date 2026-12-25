---
id: S-259
title: "Create independent profiles and choose the Organization defaults (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-258, S-055]
covers: [C-44.FR-3, C-44.FR-30, C-44.FR-35, C-44.AC-3]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/api/auditlog.go
  - internal/api/auditlog_test.go
  - internal/api/problem.go
  - internal/api/server_test.go
  - internal/api/teams_test.go
  - internal/api/messageprofiles.go
  - internal/api/messageprofiles_test.go
  - internal/messageprofiles/profiles.go
  - internal/messageprofiles/profiles_test.go
  - internal/messageprofiles/resolve.go
  - internal/messageprofiles/validate.go
  - internal/messageprofiles/validate_test.go
  - internal/managedby/queries_test.go
  - internal/archlint/secretleak.go
  - internal/messageprofiles/query.sql
  - sqlc.yaml
  - internal/messageprofiles/profiles_integration_test.go
  - internal/messageprofiles/write.go
  - internal/messageprofiles/write_test.go
  - internal/messageprofiles/templates.go
  - internal/messageprofiles/templates_test.go
  - internal/templates/sandbox.go
  - internal/api/organization.go
  - internal/api/organization_test.go
  - Makefile
  - internal/tools/emoji.mjs
  - internal/organization/settings.go
  - internal/organization/organization.go
  - internal/organization/organization_test.go
  - internal/organization/query.sql
  - design/prd/l1/defaults.md
  - internal/runtime/runtime.go
  - internal/api/server.go
  - web/src/components/audit-diff.tsx
  - web/src/components/audit-diff.test.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - test/e2e/manage_message_profiles_test.go
acceptance:
  - "[C-44.FR-3, C-44.AC-3] A copy has fresh block identities and remapped references. Editing it does not affect the source. A no-op preserves its content revision. A successful material update records one before and after diff."
  - "[C-44.FR-30, C-44.FR-35, C-44.AC-3] Reject a system write, stale ETag, foreign Team, invalid emoji or failing title, body, line or Ack Timeout template without changing stored content. Require the impact operation for dependent resets."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 988
---

# S-259. Create independent profiles and choose the Organization defaults (BE)

## Scope

**IN**

- An Admin creates a profile from scratch or an independent copy, edits or renames it and sets the Organization profile, per-status emoji and colour, and excluded label patterns. Validate the whole document and every enabled template before writing.

**OUT**

- S-261 owns operations that change dependent assignments. S-295 creates retained versions.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-3, C-44.FR-30, C-44.FR-35, C-44.AC-3.
- `createMessageProfile`, `updateMessageProfile`, `getOrganization`, `updateOrganization`, `message_profiles`, `organizations`, `managed_by`, `organization.message_status_styles`, `organization.message_label_exclusions`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Separate content revision from resource ETag and format version. Dry-run using the ADR-0012 sandbox and appropriate data per template, including copied templates. Check profile read and write scopes independently and preserve managed_by on UI writes.
3. Prove the successful and refused or degraded cases in `test/e2e/manage_message_profiles_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

POST /message-profiles using Detailed as source, edit the copy with If-Match, repeat a no-op, then try the old tag and a failing template. Expect 412 then 422. GET both profiles and the Audit log. Verify no shared block references or partial style changes.

**Failure check.** Reject a system write, stale ETag, foreign Team, invalid emoji or failing title, body, line or Ack Timeout template without changing stored content. Require the impact operation for dependent resets.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): create independent profiles and choose the Organization defaults`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-3 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-260, S-261, S-270, S-271, S-272, S-273, S-277, S-278, S-281 |
| C-44.FR-35 | partial | S-261, S-277, S-280, S-281, S-282 |
| C-44.AC-3 | full | — |

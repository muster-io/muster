---
id: S-266
title: "Render existing templates and track independent failures (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-262, S-264, S-265, S-301, S-036]
covers: [C-44.FR-12, C-44.FR-33, C-44.AC-12, C-12.FR-2, C-12.FR-6]
files_touched:
  - design/db/schema.md
  - internal/db/migrate_test.go
  - internal/db/migrations/0092_profile_template_failures.up.sql
  - internal/db/migrations/0092_profile_template_failures.down.sql
  - internal/messages/profiletemplates.go
  - internal/messages/profiletemplates_test.go
  - internal/messages/templatefailures.go
  - internal/messages/templatefailures_test.go
  - internal/messages/query.sql
  - internal/messages/render.go
  - internal/messages/fallback.go
  - internal/messages/profilepreview.go
  - internal/messageprofiles/templates.go
  - internal/templates/data.go
  - internal/templates/sandbox.go
  - internal/groups/events.go
  - internal/groups/query.sql
  - internal/routing/query.sql
  - internal/logging/events.go
  - internal/metrics/catalogue.go
  - internal/internalalerts/registry.go
  - internal/internalalerts/query.sql
  - internal/internalalerts/internalalerts_test.go
  - docs/operations/runbooks/MusterTemplateError.md
  - design/prd/l1/reference.md
  - internal/runtime/runtime.go
  - internal/api/server.go
  - sqlc.yaml
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - internal/messages/message.go
  - internal/systemstatus/query.sql
  - internal/systemstatus/status.go
  - internal/systemstatus/status_integration_test.go
  - internal/api/system.go
  - internal/api/system_test.go
  - internal/messages/templatefailures_integration_test.go
  - test/e2e/message_profile_template_recovery_test.go
acceptance:
  - "[C-44.FR-12, C-44.AC-12] Two failing blocks on one Route stay independently visible. A successful substitute, another channel or saving a different profile cannot clear the outstanding failure. The final recovery clears the Route warning and MusterTemplateError."
  - "[C-44.FR-33, C-44.AC-12] A preview failure is local to the editor. A stale successful render cannot clear a newer error. A broken root never calls itself recursively or publishes all excluded labels."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: null
---

# S-266. Render existing templates and track independent failures (BE)

## Scope

**IN**

- Keep existing Root message, Alert line and Ack Timeout notice templates until their owner transfers them through a draft. Support repeatable custom text. A failed part has a local substitute. A failed legacy root uses the pinned profile once, then the protected minimum.

**OUT**

- S-269 owns the final minimum. S-276 proves transitions in real delivery. S-280 supplies the transfer UI.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-12, C-44.FR-33, C-44.AC-12.
- `previewMessageProfile`, `TemplateBlock`, `profile_template_failures`, `routes`, `timeline_entries`, `MusterTemplateError`, `muster_template_errors_total`, `ADR-0012`, `getSystemStatus`, `TemplateKind`, `ProfileTemplateFailure`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Prepare the additive migration and document the read and write boundary. Verify the previous state remains readable and a disposable database completes up, down and up.
2. Extend the sandbox contexts and diagnostic schema. Key failures by pinned content, Alert Group, channel, block and slot. Test rollback, migration of the old Route flag, successful replacement and retirement. Keep event names and metric labels bounded. Keep the 0001 constraint and old TemplateKind enum intact. Migration 0092 stores individual causes separately. Project one active cause to the legacy Route fields using line, ack_timeout_notice or root_message. A new optional list on getSystemStatus exposes distinct cause identities only under authorized reads. Test both representations.
3. Prove the successful and refused or degraded cases in `test/e2e/message_profile_template_recovery_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

POST a draft with a valid existing template, compare its transferred result and cancel. Submit invalid syntax and expect a field problem. Run make test-integration against PostgreSQL with two failing blocks, count active causes before and after each recovery and verify preview adds none. On an isolated candidate with two persistent failures, GET /system-status. Expect two distinct causes and one compatible Route summary. After the first recovery expect one cause and the warning. After the second expect neither.

**Failure check.** A preview failure is local to the editor. A stale successful render cannot clear a newer error. A broken root never calls itself recursively or publishes all excluded labels.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): render existing templates and track independent failures`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-12 | full | — |
| C-44.FR-33 | partial | S-263, S-264, S-265, S-267, S-268, S-269, S-279 |
| C-44.AC-12 | full | — |
| C-12.FR-2 | partial | S-280 |
| C-12.FR-6 | partial | S-269, S-276 |

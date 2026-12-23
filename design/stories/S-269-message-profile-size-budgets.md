---
id: S-269
title: "Keep a protected minimum when blocks fail or a message is too long (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-268, S-211]
covers: [C-44.FR-15, C-44.FR-33, C-44.AC-15, C-12.FR-6, C-12.FR-11]
files_touched:
  - internal/messages/profilebudget.go
  - internal/messages/profilebudget_test.go
  - internal/messages/shorten.go
  - internal/messages/shorten_test.go
  - internal/messages/safe.go
  - internal/messages/fallback.go
  - internal/messages/profilepreview.go
  - internal/messages/profilealerts.go
  - internal/messages/profilelinks.go
  - internal/messages/texts/en.json
  - internal/messages/texts/ru.json
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - internal/messages/message.go
  - internal/messages/message_test.go
  - test/e2e/message_profile_size_budgets_test.go
acceptance:
  - "[C-44.FR-15, C-44.AC-15] At each channel boundary, one unit below and above it, the preview explains every discarded block. Overflow counts and surviving links describe exactly the visible rows. A failed profile still produces the protected minimum. The final overflow link carries separate counts of omitted firing and resolved Alerts, excluding hidden rows."
  - "[C-44.FR-33, C-44.AC-15] No split grapheme, open markup, broken link, accidental mention or partial strike survives. Never restore hidden buttons, disclose excluded labels or emit a second message to fit content."
verify: "make ci e2e-go"
operator_attention: false
issue: null
---

# S-269. Keep a protected minimum when blocks fail or a message is too long (BE)

## Scope

**IN**

- Fit a single message to each channel. Reserve the protected minimum first. Drop optional blocks by priority, remaining extra links, additional assignees and verbose notices in order before shortening the Alert name and finally using the minimum.

**OUT**

- S-270 through S-273 verify native payloads. S-276 proves live failure recovery.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-15, C-44.FR-33, C-44.AC-15.
- `previewMessageProfile`, `ProfileRenderBudget`, `BlockDiagnostic`, `message.value_cap`, `delivery limits`, `ADR-0005`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Use a single monotonic reduction pass with stable ties. Test the six steps, fallback body and JSON overhead. Recompute consumers of removed pairs, never re-add a discarded block. Verify failure accounting for two unrelated templates.
3. Prove the successful and refused or degraded cases in `test/e2e/message_profile_size_budgets_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

POST a long Unicode draft at each limit with active and resolved rows, several assignees and a bad optional block. Compare ordered diagnostics and counts with the rendered output. Corrupt the pinned fixture on an isolated test database and prove the minimum path works without it.

**Failure check.** No split grapheme, open markup, broken link, accidental mention or partial strike survives. Never restore hidden buttons, disclose excluded labels or emit a second message to fit content.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): keep a protected minimum when blocks fail or a message is too long`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-15 | full | — |
| C-44.FR-33 | partial | S-263, S-264, S-265, S-266, S-267, S-268, S-279 |
| C-44.AC-15 | full | — |
| C-12.FR-6 | partial | S-266, S-276 |
| C-12.FR-11 | full | L2 revision only |

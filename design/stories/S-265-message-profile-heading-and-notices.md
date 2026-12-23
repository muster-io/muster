---
id: S-265
title: "Render the linked heading, independent text, time and service information (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-259, S-263, S-113, S-168]
covers: [C-44.FR-11, C-44.FR-33, C-44.AC-11, C-12.FR-1]
files_touched:
  - internal/messages/profileheading.go
  - internal/messages/profileheading_test.go
  - internal/messages/profileservice.go
  - internal/messages/profileservice_test.go
  - internal/messages/profilepreview.go
  - internal/messages/render.go
  - internal/messages/texts/en.json
  - internal/messages/texts/ru.json
  - internal/messageprofiles/validate.go
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - test/e2e/message_profile_heading_and_notices_test.go
acceptance:
  - "[C-44.FR-11, C-44.AC-11] At 10:00 a new Alert Group has no duration. At resolution at 10:20 it shows 20 minutes when enabled, hides it on Reopen and shows 40 minutes at 10:40 after a second resolution."
  - "[C-44.FR-33, C-44.AC-11] A custom title without a number leaves the API title unchanged. Hiding service detail or buttons cannot suppress required warnings, assigned people before acknowledgement or Unclaimed, or enable an unavailable action."
verify: "make ci e2e-go"
operator_attention: false
issue: null
---

# S-265. Render the linked heading, independent text, time and service information (BE)

## Scope

**IN**

- Prefix the linked heading with the current status emoji once. Preserve machine status and the Alert Group title. Summary and Description have independent sources, emphasis, limits and handling of different values. The Destination owns its buttons.

**OUT**

- S-266 supplies template execution. S-270 through S-273 translate blocks to channel formats.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-11, C-44.FR-33, C-44.AC-11.
- `previewMessageProfile`, `HeaderBlock`, `TextBlock`, `InformationBlock`, `ServiceBlock`, `ButtonBlock`, `organization.message_status_styles`, `organization.time_zone`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Add sources for time, acknowledgement, escalation, maintenance and assignment. Test repeated Information blocks, a single Summary, each status, a different time zone and two distinct descriptions without an annotation block.
3. Prove the successful and refused or degraded cases in `test/e2e/message_profile_heading_and_notices_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

Preview Compact and Detailed in both languages against one Alert Group. Use the development clock and the dispatcher to Resolve and Reopen within its window. Inspect the linked heading and duration at each transition. GET the Alert Group again to compare its original title.

**Failure check.** A custom title without a number leaves the API title unchanged. Hiding service detail or buttons cannot suppress required warnings, assigned people before acknowledgement or Unclaimed, or enable an unavailable action.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): render the linked heading, independent text, time and service information`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-11 | full | — |
| C-44.FR-33 | partial | S-263, S-264, S-266, S-267, S-268, S-269, S-279 |
| C-44.AC-11 | full | — |
| C-12.FR-1 | partial | S-262, S-276 |

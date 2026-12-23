---
id: S-264
title: "Order and format the Alerts inside a message (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-263]
covers: [C-44.FR-10, C-44.FR-33, C-44.AC-10]
files_touched:
  - internal/messages/profilealerts.go
  - internal/messages/profilealerts_test.go
  - internal/messages/profilelabels.go
  - internal/messages/profilepreview.go
  - internal/messageprofiles/validate.go
  - internal/messages/texts/en.json
  - internal/messages/texts/ru.json
  - design/prd/l1/defaults.md
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - test/e2e/profile_alert_lists_test.go
acceptance:
  - "[C-44.FR-10, C-44.AC-10] Active Alerts take the available places first. With a limit of one and ten eligible Alerts, show one and a link for the remaining nine. One eligible Alert with no instance or selected label produces no empty bullet or one-of-one count. After shortening, one link distinguishes remaining firing Alerts from remaining resolved ones. Enabled annotations that differ default to per-Alert text."
  - "[C-44.FR-33, C-44.AC-10] Reject incompatible compact choices before saving. Natural pod-2 precedes pod-10. A hidden resolved Alert contributes neither a row nor an overflow count, while an eligible clipped one contributes to the count."
verify: "make ci e2e-go"
operator_attention: false
issue: null
---

# S-264. Order and format the Alerts inside a message (BE)

## Scope

**IN**

- Each Alert list selects one differing label, all differences, named labels or named labels followed by the rest. Support a compact list, a line, a section, or a line with annotations below it. Strike every line of a resolved Alert or use its pinned resolved emoji.

**OUT**

- S-266 adds custom Alert line templates. S-269 recomputes counts after channel shortening.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-10, C-44.FR-33, C-44.AC-10.
- `previewMessageProfile`, `AlertListBlock`, `AlertDisplayRow`, `ProfileOverride`, `organization.instance_labels`, `message_profile.alert_limit`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Implement the format matrix, fallback label selection and deterministic sorting before slicing. Verify both languages, limits 1 and 20, missing sort key, ties, repeated firing, per-line resolution and counts at 1, 2 and 5. For differing annotations in an enabled block use per-Alert values by default. Count omitted firing and resolved Alerts separately after shortening and link both counts to the Alert Group in one link.
3. Prove the successful and refused or degraded cases in `test/e2e/profile_alert_lists_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

POST the same mixed Alert Group to /message-profile-previews with each format, then hide resolved Alerts and reverse the sort. Compare stable row identities and the link counts. A limit of 21 returns 422 at the limit field. Use six eligible Alerts, two firing and four resolved. When only one firing row fits, require one link for one more firing and four resolved. Hide resolved Alerts and verify their remainder disappears.

**Failure check.** Reject incompatible compact choices before saving. Natural pod-2 precedes pod-10. A hidden resolved Alert contributes neither a row nor an overflow count, while an eligible clipped one contributes to the count.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): order and format the Alerts inside a message`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-10 | full | — |
| C-44.FR-33 | partial | S-263, S-265, S-266, S-267, S-268, S-269, S-279 |
| C-44.AC-10 | full | — |

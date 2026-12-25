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
  - internal/messages/message.go
  - internal/messages/query.sql
  - internal/messages/profiledata.go
  - internal/messages/profiledata_test.go
  - internal/messages/profilelabels.go
  - internal/messages/profilelabels_test.go
  - internal/messages/profileannotations.go
  - internal/messages/profileannotations_test.go
  - internal/messages/preview.go
  - internal/messages/profilepreview.go
  - internal/messages/profilepreview_test.go
  - internal/messageprofiles/validate.go
  - internal/messageprofiles/validate_test.go
  - internal/messages/texts/en.json
  - internal/messages/texts/ru.json
  - design/prd/l1/defaults.md
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - internal/api/messageprofiles.go
  - internal/api/templates_test.go
  - test/e2e/profile_alert_lists_test.go
  - test/e2e/preview_message_profile_drafts_test.go
  - test/e2e/profile_labels_and_annotations_test.go
  - test/load/profile_test.go
acceptance:
  - "[C-44.FR-10, C-44.AC-10] Active Alerts take the available places first. With a limit of one and ten eligible Alerts, show one and a link for the remaining nine. One eligible Alert with no instance or selected label produces no empty bullet or one-of-one count. After shortening, one link distinguishes remaining firing Alerts from remaining resolved ones. Enabled annotations that differ default to per-Alert text."
  - "[C-44.FR-33, C-44.AC-10] Reject incompatible compact choices before saving. Natural pod-2 precedes pod-10. A hidden resolved Alert contributes neither a row nor an overflow count, while an eligible clipped one contributes to the count."
verify: "make ci e2e-go"
operator_attention: false
issue: 993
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

POST a draft for the same mixed Alert Group to `/message-profile-previews` with each format and label
selection. Check the example, a Stored Snapshot and a real Alert Group separately. Keep the saved
presentation and C-38 unchanged. Compare the returned rows by Integration public ID, fingerprint and
episode. Verify separate ordering of active and resolved rows before the SQL limit with natural values,
missing keys and equal values. Check both ends of 1–20 and require a 422 at the field for 21, a missing
sort key or incompatible A, including a save attempt. Verify the effective inherited Thread settings.

Use two firing Alerts and four resolved. When only one firing row fits, require one link for one more
firing and four resolved. Hide resolved Alerts and verify their remainder disappears. Compare a limit
of one over ten with a single eligible Alert with no usable label. Exercise counts 1, 2 and 5 in English
and Russian, per-Alert annotations and resolved multiline entries on each channel. Re-run the S-263
refire, moved and 1001-Alert cases. In the lab run
`go test -tags integration -count=1 -v -run '^TestIntegrationProfileReadCost$' ./test/load` on PostgreSQL
14 and 17 for plans, client allocations and bounded reads with the first rows outside the old limit.

For a Stored Snapshot with equal sort values and ascending start times, verify that the new list
and its first annotation keep webhook order while the C-38 preview keeps newest first. Compare
repeated real and sample previews with a differing empty label name. Check a present empty value
in the single Alert's all-label view. With a limit of one and an empty first row, verify one link
for every omitted eligible Alert, including the hidden-resolved variant. Exercise Unicode line
breaks in label names, values and annotations on all four channels.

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

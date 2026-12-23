---
id: S-267
title: "Bind Link rules to displayed values and Alerts (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-262, S-264, S-265, S-125]
covers: [C-44.FR-13, C-44.FR-33, C-44.AC-13]
files_touched:
  - internal/messages/profilelinks.go
  - internal/messages/profilelinks_test.go
  - internal/messages/profilepreview.go
  - internal/messages/query.sql
  - internal/messages/render.go
  - internal/messages/profilelabels.go
  - internal/messages/profilealerts.go
  - internal/groups/presentation.go
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - internal/messageprofiles/rules.go
  - internal/messageprofiles/rules_test.go
  - test/e2e/profile_link_rules_test.go
acceptance:
  - "[C-44.FR-13, C-44.AC-13] A previously unmatched selected rule can match later. Updating a lookup changes the target on rerender. Deleting and recreating a rule under the same name does not add its new ID to an old Alert Group."
  - "[C-44.FR-33, C-44.AC-13] When two URLs match one displayed value, the first links the value and the other remains named beside it. Removing the label or shortening its row never moves either URL to a different Alert."
verify: "make ci e2e-go"
operator_attention: false
issue: null
---

# S-267. Bind Link rules to displayed values and Alerts (BE)

## Scope

**IN**

- Select all current Link rules or explicit IDs per profile. Pin the selection before condition matching. Evaluate the current definitions and Lookup tables when rendering. Deduplicate equal URLs and use named links for Runbook, Dashboard, Source and rule output.

**OUT**

- S-269 handles clipping. S-276 checks quiet delivery updates.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-13, C-44.FR-33, C-44.AC-13.
- `previewMessageProfile`, `ProfileLinkBlock`, `link_rules`, `lookup_tables`, `alert_group_presentations`, `C-12.FR-9`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Bind by original label and Alert identities before applying display names. Test the shared list, per-Alert placement and linked label values against rule changes, stale IDs, lookup failure and two equal URLs.
3. Prove the successful and refused or degraded cases in `test/e2e/profile_link_rules_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

Preview a pinned sample, edit one referenced Lookup table, then delete and recreate a selected rule. Compare the resulting href and ID in all three placements. A broken optional rule leaves the body usable and a diagnostic on the preview.

**Failure check.** When two URLs match one displayed value, the first links the value and the other remains named beside it. Removing the label or shortening its row never moves either URL to a different Alert.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): bind Link rules to displayed values and Alerts`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-13 | full | — |
| C-44.FR-33 | partial | S-263, S-264, S-265, S-266, S-268, S-269, S-279 |
| C-44.AC-13 | full | — |

---
id: S-263
title: "Compute Group Labels, Common Labels and annotations across the whole Alert Group (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-258, S-125]
covers: [C-44.FR-9, C-44.FR-33, C-44.AC-9]
files_touched:
  - internal/messages/profilelabels.go
  - internal/messages/profilelabels_test.go
  - internal/messages/profileannotations.go
  - internal/messages/profileannotations_test.go
  - internal/messages/query.sql
  - internal/messages/profilepreview.go
  - internal/messages/default.go
  - internal/api/messageprofiles.go
  - test/load/profile_test.go
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - internal/messages/message.go
  - internal/messages/message_test.go
  - internal/delivery/render.go
  - internal/delivery/render_test.go
  - test/e2e/profile_labels_and_annotations_test.go
acceptance:
  - "[C-44.FR-9, C-44.AC-9] Two Integrations sharing a fingerprint produce two rows. Another firing from the first Integration replaces only its row. A difference on Alert 1001 still prevents a common value when only five rows fit. A legacy Desired state reads and re-encodes with the original hash. A new document round-trips each distinct block ID, repeated block kinds and all status styles."
  - "[C-44.FR-33, C-44.AC-9] An excluded key does not leak through another alias. A block may opt back in without changing a sibling. A removed block or a count alone never consumes a detailed value."
verify: "make ci e2e-go"
operator_attention: false
issue: null
---

# S-263. Compute Group Labels, Common Labels and annotations across the whole Alert Group (BE)

## Scope

**IN**

- Use the Group key values for Group Labels. For every Alert take the highest episode of its membership, exclude a moved last episode, filter hidden resolved Alerts and only then compare labels and annotations. Missing differs from empty. Display limits never change the comparison set.

**OUT**

- S-264 orders the rows. S-268 consumes event identity in the Thread.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-9, C-44.FR-33, C-44.AC-9.
- `previewMessageProfile`, `ProfileLabelBlock`, `ProfileAnnotationBlock`, `alerts`, `alert_group_alerts`, `organization.instance_labels`, `messages.Message`, `Desired state`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Compute exact aggregates separately from the bounded ordered rows. Compare plans and memory with the old ReadAlerts query. Exercise missing keys, repeated aliases, distinct sources, moved episodes, empty values and both resolved filters. Own the optional ordered semantic blocks and complete status styles in the shared DTO before adapter work. Keep diagnostics out of persisted data. Round-trip an old JSON fixture and require the same hash and zero traffic. Round-trip a new fixture and verify order, repeated kinds and styles survive.
3. Prove the successful and refused or degraded cases in `test/e2e/profile_labels_and_annotations_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

In dev ingest two Snapshots into different Integrations with identical fingerprints and one Group key. POST a preview for the resulting Alert Group. Compare alert_id and episode with psql. Add a last differing row beyond 1000 and inspect Common Labels and annotations before limiting.

**Failure check.** An excluded key does not leak through another alias. A block may opt back in without changing a sibling. A removed block or a count alone never consumes a detailed value.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): compute Group Labels, Common Labels and annotations across the whole Alert Group`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-9 | full | — |
| C-44.FR-33 | partial | S-264, S-265, S-266, S-267, S-268, S-269, S-279 |
| C-44.AC-9 | full | — |

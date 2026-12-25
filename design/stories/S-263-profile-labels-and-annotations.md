---
id: S-263
title: "Compute Group Labels, Common Labels and annotations across the whole Alert Group (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-258, S-125]
covers: [C-44.FR-9, C-44.FR-33, C-44.AC-9]
files_touched:
  - internal/messageprofiles/validate.go
  - internal/messageprofiles/validate_test.go
  - internal/messages/profiledata.go
  - internal/messages/profiledata_test.go
  - internal/messages/profilelabels.go
  - internal/messages/profilelabels_test.go
  - internal/messages/profileannotations.go
  - internal/messages/profileannotations_test.go
  - internal/messages/query.sql
  - internal/messages/render.go
  - internal/messages/render_test.go
  - internal/runtime/runtime.go
  - internal/runtime/runtime_test.go
  - internal/messages/preview.go
  - internal/messages/preview_test.go
  - internal/messages/profilepreview.go
  - internal/messages/profilepreview_test.go
  - internal/messages/default.go
  - internal/messages/default_test.go
  - internal/messages/texts/en.json
  - internal/messages/texts/ru.json
  - internal/api/messageprofiles.go
  - internal/api/templates_test.go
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
issue: 992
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

In an isolated development database ingest two Snapshots through different Integrations with an identical
fingerprint, one Group key and different pod and annotation values. POST the draft to
`/message-profile-previews`. Compare each Integration public ID, fingerprint and episode with the join of
`integrations`, `alerts` and `alert_group_alerts` in psql. Never expose the internal Alert ID in the API.
Resolve and fire the first Alert again. Check that only its row changes. Move its last episode and check
that the earlier one does not reappear. With two firing Alerts and one differing resolved Alert, toggle
`show_resolved` at limit two. Test missing and empty values separately.

With a difference only on Alert 1001, require exact Common Labels, annotations and distinct counts with
five rows. Compare the SQL plans with `EXPLAIN (ANALYZE, BUFFERS)` and Go allocations with the old
`ListRenderAlerts` at `ReadAlerts` on the same data. Keep the full comparison and bounded rows in one
database snapshot with the Alert Group, its title source, status, Route and Organization settings.
Commit a second alertname between reading the title and reading the memberships. The in-flight preview
must show only the old version and the next preview must show the new one. When the heading switches
to the Group key, verify alias, hidden title and explicit repetition against that key.
S-264 supplies the configurable row order before the limit.

Run `go test -tags integration -count=1 -v -run '^TestIntegrationProfileReadCost$' ./test/load` in the lab.
The test creates the same 1001-Alert fixture on PostgreSQL 14 and 17, captures each sqlc statement and
bindings, and logs its plan, buffers, time and client bytes and allocations per read. Repeat with
a shared `reason` and 1001 different 8 KiB annotations outside the requested unique selection.
Check the aggregate payload size, exact counts and explicit empty selection. Keep those figures
separate from the whole-installation working set measured at S-276.

Check hidden and repeated blocks, aliases, exclusions and a local exception in the example, Stored Snapshot
and Alert Group paths. Verify the invalid setting pointer. Round-trip a legacy Desired state byte for byte
and check its hash. Restart with settled deliveries and compare the hashes, versions and fake sends. Round-trip
the ordered representation with repeated kinds, distinct IDs and all five styles, without editor diagnostics.
Exercise the existing C-38 preview separately. Keep delivery on the compatibility path until S-276.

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

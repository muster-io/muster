---
id: S-284
title: "Preview examples, real Alert Groups and Alertmanager JSON (BE)"
capability: C-45
kind: be
layer: L2
depends_on: [S-283, S-215]
covers: [C-45.FR-1, C-45.FR-10, C-45.AC-1, C-16.FR-4]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - internal/messages/profilepreview.go
  - internal/messages/simulation.go
  - internal/messages/simulation_test.go
  - internal/api/messageprofiles.go
  - internal/api/messageprofiles_test.go
  - internal/messages/query.sql
  - internal/mattermost/preview.go
  - internal/mattermost/preview_test.go
  - internal/telegram/preview.go
  - internal/telegram/preview_test.go
  - internal/slack/preview.go
  - internal/slack/preview_test.go
  - internal/bridge/preview.go
  - internal/bridge/preview_test.go
  - internal/runtime/runtime.go
  - internal/api/server.go
  - test/e2e/simulate_message_previews_test.go
acceptance:
  - "[C-45.FR-1, C-45.AC-1] A real example from Route A previewed on B uses B's choices and restrictions. The response includes root, selected reply, diagnostics, normalized payload and any assumed limits."
  - "[C-45.FR-10, C-45.AC-1] An oversized or invalid input, an unavailable Alert Group or a missing read permission fails before rendering. Simulation never ingests, persists a sample, creates an Alert Group, runs an action or sends a request to the channel."
verify: "make ci e2e-go"
operator_attention: false
issue: 1013
---

# S-284. Preview examples, real Alert Groups and Alertmanager JSON (BE)

## Scope

**IN**

- Simulate an Alert Group from a built-in example, an accessible Alert Group or supplied Alertmanager JSON. Select status, time, counts, resolved membership and a Thread event. The selected draft controls presentation even when another Route supplies data.

**OUT**

- S-285 and S-286 present the result. C-42 retains the complete Destination lifecycle.

## Contracts

- [C-45](../prd/l2/C-45-message-previews-and-editor-tests.md) · C-45.FR-1, C-45.FR-10, C-45.AC-1.
- `previewMessageProfile`, `MessagePreviewSource`, `PreviewSimulation`, `MessageProfilePreview`, `templates:preview`, `alerts:read`, `alert-groups:read`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Extend the S-258 input with mutually exclusive sources, validated parameters and a channel-specific sanitized response. Exercise retained data and Stored Snapshot authorization separately. Verify stale or foreign identifiers cannot expose evidence.
3. Prove the successful and refused or degraded cases in `test/e2e/simulate_message_previews_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

POST /message-profile-previews for all three sources and two statuses. Compare returned event bodies, limit diagnostics and absence of effective callback data. Check counts in alert_groups, timeline_entries, deliveries and the fake logs before and after.

**Failure check.** An oversized or invalid input, an unavailable Alert Group or a missing read permission fails before rendering. Simulation never ingests, persists a sample, creates an Alert Group, runs an action or sends a request to the channel.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-302. Never send to an installation used by customers.
- Suggested commit — `feat(destinations): preview examples, real Alert Groups and Alertmanager JSON`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-45.FR-1 | full | — |
| C-45.FR-10 | partial | S-285, S-286, S-288, S-289, S-290 |
| C-45.AC-1 | full | — |
| C-16.FR-4 | partial | S-258 |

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
  - .redocly.lint-ignore.yaml
  - internal/api/server.go
  - internal/api/messageprofiles.go
  - internal/api/messageprofiles_test.go
  - internal/api/destinations.go
  - internal/api/destinations_test.go
  - internal/messages/query.sql
  - internal/messages/render.go
  - internal/messages/render_test.go
  - internal/messages/profiledata.go
  - internal/messages/profilelinks.go
  - internal/messages/profilelinkowners.go
  - internal/messages/profilepreview.go
  - internal/messages/profilepreview_test.go
  - internal/messages/profilethread.go
  - internal/messages/profilethread_test.go
  - internal/messages/simulation.go
  - internal/messages/simulation_test.go
  - internal/requestlog/preview.go
  - internal/requestlog/preview_test.go
  - internal/archlint/secretleak.go
  - internal/mattermost/preview.go
  - internal/mattermost/preview_test.go
  - internal/telegram/preview.go
  - internal/telegram/preview_test.go
  - internal/slack/preview.go
  - internal/slack/preview_test.go
  - internal/bridge/preview.go
  - internal/bridge/preview_test.go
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

- S-285 and S-286 present the result and compare exports with controlled sends. S-288 and S-289 own editor sends.
  C-42 retains the complete Destination lifecycle. No changes to ingestion, live presentation or delivery.

## Contracts

- [C-45](../prd/l2/C-45-message-previews-and-editor-tests.md) · C-45.FR-1, C-45.FR-10, C-45.AC-1.
- Extend `previewMessageProfile` and `MessageProfileDraft` with `MessagePreviewSource` and `PreviewSimulation`.
  An explicit source returns the Root message in `MessageProfilePreview` and the selected reply alongside it.
  Without an explicit source retain S-258, including the default example, either sample ID, event, Timeline
  selection and republication. Keep the independent `previewTemplate` and original `testDestination` requests.
- Apply the [C-44 access table](../prd/l2/C-44-message-profiles.md#access). Require `templates:preview` and
  applicable profile, Route, Destination and explicit Link rule reads together, including token scopes.
  Real data requires both `alerts:read` and `alert-groups:read`. A Stored Snapshot also requires
  `stored-snapshots:read`. Check Organization, visibility, retention and parent validators.
- Use the C-44 renderers, budgets and fallbacks, cached Bridge capabilities and C-23 masking.
  Follow ADR-0008 for field problems and ADR-0016 for scoped reads and secret probes.

## Steps

1. Extend OpenAPI and the API conventions before implementation. Specify the exclusive source, compatible
   requests, effective simulation, separate message results, technical views and problems. Add the scoped
   membership read for simulation. Run `make generate` and check the existing S-258 preview and Destination
   test client and schema cases against the generated types.
2. Reject ambiguous samples and event selectors, simulation without a source and either new field in
   `testDestination.profile_draft` before any send. Validate nested Alertmanager data and time and count
   combinations. Check each required permission before reading the protected data. Exercise field pointers,
   the app body limit, missing rights and unchanged requests in API tests. Include impossible calendar
   dates rejected by the generated decoder and check their exact field paths before rendering.
3. Use one read-only snapshot. Take values from A, presentation, language and limits from the draft and
   selected context B. Apply simulation once to a private copy. Render the Root message and optional supported
   Thread reply independently from that state, without replacing simulated membership with a later read.
   Test both results, latest episodes, moved and resolved Alerts, sorting, time, counts, retention and fallback.
   Bound explicit resizing at 1000 Alerts and the additional copies at 1 MiB. Check original counts and
   aggregates beyond 1000, including an override of resolved membership without resizing. Compare ordinary
   reads with the original results, including Link rule owners, when simulation is absent. Check that a
   concurrent Organization change cannot mix inherited buttons with later styles or exclusions. Preserve
   an Alert's supplied end time until its membership state changes.
4. Build the four channel payloads with the adapters without network calls. Remove working actions, callback
   data, credentials, signatures and sensitive link parameters, including inside visible text and nested Layout.
   Test both messages, Bridge with and without Layout, assumed limits, masking and the rule 5 probe.
   Include parentheses in sensitive query values and ordinary text and aliases in all four channels.
5. Prove the cases below in `test/e2e/simulate_message_previews_test.go` and finish with `make ci e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

Create a real Alert Group through a webhook on Route A. POST `/message-profile-previews` for a draft on
Route B with different settings. Check B's language, effective sources, restrictions and limit against A's
values. Exercise all three sources, the four built-in examples, two statuses, times, counts and selected
resolved Alerts. Inspect the root and chosen reply together, their diagnostics, discarded parts and safe
payloads for all four messengers. Check a Bridge without cached capabilities as well.

Repeat the previous example, Alert Group, Stored Snapshot and Thread requests. Try conflicting selectors,
invalid nested labels, annotations and timestamps, a body over 1 MiB, missing and foreign IDs, stale validators
and data past retention. Check each missing permission with scoped Personal access tokens and Service accounts.
Verify 400 or 422 field pointers, 413 for size, and no disclosure on 403 or 404. Reject new preview input at
the Destination test endpoint. Compare `alert_groups`, `timeline_entries`, `deliveries`, Stored Snapshots,
Destination health, live template diagnostics and the fake request logs before and after preview and refusal.

**Failure check.** An oversized or invalid input, an unavailable Alert Group or a missing read permission fails before rendering. Simulation never ingests, persists a sample, creates an Alert Group, runs an action or sends a request to the channel.

## Open questions

None.

## Notes

- The shared draft also reaches the Destination test. Guard that consumer against silent fallback to the
  default example. The app middleware provides body limits and schema problems. A calendar date can pass
  the schema's format check and fail in the strict decoder. The server's request error handler identifies
  those fields for this operation while keeping the generated time types and the other operations intact. The renderer
  and adapter entry points are already wired. The additional read, Thread path, masking and tests cover the
  two results and the new technical views. The aggregate and Link rule owner queries need the same
  membership selection as the bounded rows. Reusing `AlertmanagerWebhook` for validated input removes
  its unused-component exception from the spec lint.
- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-302. Never send to an installation used by customers.
- Suggested commit — `feat(destinations): preview examples, real Alert Groups and Alertmanager JSON`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-45.FR-1 | full | — |
| C-45.FR-10 | partial | S-285, S-286, S-288, S-289, S-290 |
| C-45.AC-1 | full | — |
| C-16.FR-4 | partial | S-258 |

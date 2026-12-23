---
id: S-276
title: "Activate profiles and reconcile existing Root messages (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-301, S-270, S-271, S-272, S-273, S-256, S-239]
covers: [C-44.FR-22, C-44.FR-31, C-44.FR-32, C-44.FR-34, C-44.AC-22, C-12.FR-1, C-12.FR-6]
files_touched:
  - internal/runtime/runtime.go
  - internal/api/server.go
  - internal/runtime/bootstrap.go
  - internal/messageprofiles/upgrade.go
  - internal/groups/grouping.go
  - internal/groups/updates.go
  - internal/groups/presentation.go
  - internal/groups/dispatcher.go
  - internal/delivery/render.go
  - internal/delivery/rerender.go
  - internal/delivery/threads.go
  - internal/delivery/worker.go
  - internal/delivery/query.sql
  - internal/messages/render.go
  - internal/messages/replies.go
  - internal/messages/query.sql
  - internal/api/messageprofiles.go
  - test/upgrade/activation_test.go
  - test/e2e/compact_layout_test.go
  - test/e2e/bridge_layout_test.go
  - test/e2e/layout_preview_test.go
  - test/e2e/layout_test_message_test.go
  - web/e2e/route-message-layout-preview.spec.ts
  - test/load/main.go
  - test/load/profile_test.go
  - Makefile
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - design/prd/l1/defaults.md
  - test/e2e/bridge_layout_order_test.go
  - internal/delivery/storm.go
  - internal/delivery/storm_test.go
  - internal/delivery/storm_integration_test.go
  - internal/messages/message.go
  - internal/delivery/render_test.go
  - test/e2e/activate_message_profile_delivery_test.go
acceptance:
  - "[C-44.FR-22, C-44.AC-22] On both supported PostgreSQL test versions a mixed 0.2.5 upgrade resumes after interruption without a missing presentation. An addition and a resolution preserve each editable root ID and the correct Thread across all four channels."
  - "[C-44.FR-31, C-44.FR-32, C-44.FR-34, C-44.AC-22] An old write after the boundary cannot bypass the fence. A saved profile never bulk-edits previous messages. Old jobs, delayed success, unavailable edit windows, Attach, Detach, Reopen and later Destinations obey their original delivery rules."
verify: "make ci test-integration e2e upgrade-check"
operator_attention: false
issue: 1005
---

# S-276. Activate profiles and reconcile existing Root messages (BE)

## Scope

**IN**

- Activate profile-aware delivery only after all readers and writers are ready, legacy claims have drained and reconciliation is complete. The upgrade itself causes no sends. Subsequent Alert changes edit the original Root message through delivery.

**OUT**

- S-277 through S-281 supply the UI after activation. S-283 consolidates the acceptance evidence.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-22, C-44.FR-31, C-44.FR-32, C-44.FR-34, C-44.AC-22.
- `message_profile_upgrade`, `alert_group_presentations`, `open_group_updates`, `deliveries`, `thread_replies`, `Desired state`, `C-11`, `C-29.FR-2`, `C-38.FR-14`, `NFR-1 through NFR-3`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Connect the dispatcher and delivery renderer to the pinned document and accepted overrides. Exercise real events against each native adapter and Bridge with old and new payloads. Keep separate expected results in TestCompactLayout, TestBridgeLayout, TestLayoutPreview, TestLayoutTestMessage and TestBridgeAttachedLine. Apply only the configured Storm style to a Storm summary. Compare its text, batching and notification effects before and after. Verify the old Desired state hash and compare the new blocks after a restart.
3. Prove the successful and refused or degraded cases in `web/e2e/route-message-layout-preview.spec.ts`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e upgrade-check`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

Run make upgrade-check with the S-300 fixture and old queued work. In dev compare preview, C-38 and a saved equivalent on all fakes, then add and resolve an Alert and count edits by original ID. Include the existing Route preview Playwright spec in make e2e and compare the original assertion set with the profile path.

**Required separate load evidence.** Run after the automated checks release their ports. Follow the two isolated environments in the nightly load job at the candidate revision. Start a fresh `muster dev` with fake Mattermost, wait for readiness, select the profile under test and run `make load-test` against it. Save the ingestion and handoff reports and stop this fixture. Separately start the compose example with the candidate image, the C-01.FR-15 database settings and its metrics listener bound to loopback. Confirm readiness and collect peak working sets while running `make load-test LOAD_TEST_FLAGS=-destination=none` with the compose test identity and metrics URL. Save both peaks and the sum, check the NFR-3 budget explicitly and tear down the isolated fixture. Compare 0.2.5 and both candidate presets on equivalent data. Missing samples do not pass. The extra large Alert Group case is measured separately.

**Failure check.** An old write after the boundary cannot bypass the fence. A saved profile never bulk-edits previous messages. Old jobs, delayed success, unavailable edit windows, Attach, Detach, Reopen and later Destinations obey their original delivery rules.

## Open questions

None.

## Notes

- For `upgrade-check` supply `PREVIOUS_MUSTER` and `CANDIDATE_MUSTER` as distinct binaries. Use the 0.2.5 baseline. Record both SHAs, database version, queue counts and outcomes.
- Suggested commit — `feat(messages): activate profiles and reconcile existing Root messages`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-22 | full | — |
| C-44.FR-31 | partial | S-260, S-262, S-301 |
| C-44.FR-32 | partial | S-300, S-262, S-301, S-268 |
| C-44.FR-34 | partial | S-270, S-271, S-272, S-273, S-274, S-275, S-278 |
| C-44.AC-22 | full | — |
| C-12.FR-1 | partial | S-262, S-265 |
| C-12.FR-6 | partial | S-266, S-269 |

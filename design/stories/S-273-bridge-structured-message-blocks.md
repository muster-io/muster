---
id: S-273
title: "Negotiate structured Bridge blocks and independent Thread editing (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-270, S-233, S-250]
covers: [C-44.FR-19, C-44.FR-30, C-44.FR-34, C-44.AC-19, C-16.FR-1, C-22.FR-4, C-22.FR-20, C-22.FR-21]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - api/bridge.yaml
  - api/bridge_test.go
  - api/bridge-oasdiff-ignore.txt
  - api/testdata/profile-blocks/**
  - internal/bridge/client.go
  - internal/bridge/info.go
  - internal/bridge/info_test.go
  - internal/bridge/envelope.go
  - internal/bridge/envelope_test.go
  - internal/bridge/delivery.go
  - internal/bridge/preview.go
  - internal/bridge/conformance.go
  - internal/bridge/conformance_test.go
  - internal/cli/bridge.go
  - internal/delivery/destinationtest.go
  - internal/delivery/destinationtest_test.go
  - internal/destinations/preview.go
  - internal/api/destinations.go
  - internal/api/destinations_test.go
  - internal/fakes/fakebridge/fakebridge.go
  - internal/fakes/fakebridge/fakebridge_test.go
  - internal/fakes/fakebridge/messages.go
  - test/e2e/bridge_layout_test.go
  - test/e2e/bridge_profiles_test.go
  - test/e2e/bridge_check_test.go
  - test/e2e/bridge_example_test.go
  - test/e2e/bridge_structured_message_blocks_test.go
acceptance:
  - "[C-44.FR-19, C-44.AC-19] All four flag combinations work. The old body, required root fields and Page layout remain valid. An unknown block uses its own fallback. A damaged layout or missing fallback yields exactly one complete body."
  - "[C-44.FR-30, C-44.FR-34, C-44.AC-19] Neither a missing edit capability nor a lost one issues editThreadReply. A legacy layout that would restore hidden content is omitted. A resolved row inside an active Alert Group uses its own pinned emoji."
verify: "make ci e2e-go"
operator_attention: false
issue: 1002
---

# S-273. Negotiate structured Bridge blocks and independent Thread editing (BE)

## Scope

**IN**

- Bridge v1 extends Root messages and every Thread reply with optional ordered blocks. The bridge advertises structured_blocks and edit_thread_replies independently in /v1/info. A missing flag is false. Deletion stays independent.

**OUT**

- S-274 and S-275 implement the SDK handlers. S-289 uses the optional edit for editor replies.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-19, C-44.FR-30, C-44.FR-34, C-44.AC-19.
- `api/bridge.yaml`, `api/openapi.yaml`, `Capabilities`, `BridgeCapabilities`, `StructuredBlock`, `postMessage`, `editMessage`, `replyInThread`, `editThreadReply`, `deleteMessage`, `TestBridgeSchemaCopies`, `muster bridge check`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Update both schemas together before generation, the info shape check, adapters, CLI and fake. Freeze a shared corpus and matching spec URL, server image and revision. Check both oasdiff directions, open kind versus closed LayoutBlock, 511/512/513 title lengths and payload size limits. Define the reply edit success and error classes alongside editMessage. Update the exact PASS and SKIP assertions in TestBridgeCheck and TestBridgeExampleCheck for supported and unsupported optional operations. Run TestBridgeExampleFlows and preserve the old example path.
3. Prove the successful and refused or degraded cases in `test/e2e/bridge_layout_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

Exercise the C-38 Bridge test and muster bridge check on the dev fake at port 18094. Toggle both flags, inspect /_fake/messages and the CLI results. Compare ordered repeated kinds, a missing handler, an unknown middle block and a broken final block. Keep TestBridgeAttachedLine green.

**Failure check.** Neither a missing edit capability nor a lost one issues editThreadReply. A legacy layout that would restore hidden content is omitted. A resolved row inside an active Alert Group uses its own pinned emoji.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): negotiate structured Bridge blocks and independent Thread editing`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-19 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-259, S-260, S-261, S-270, S-271, S-272, S-277, S-278, S-281 |
| C-44.FR-34 | partial | S-270, S-271, S-272, S-274, S-275, S-276, S-278 |
| C-44.AC-19 | full | — |
| C-16.FR-1 | partial | S-270, S-271, S-272, S-288 |
| C-22.FR-4 | full | L2 revision only |
| C-22.FR-20 | full | L2 revision only |
| C-22.FR-21 | partial | S-274, S-275 |

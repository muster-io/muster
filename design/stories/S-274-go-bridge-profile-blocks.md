---
id: S-274
title: "Support structured messages and optional Thread editing in the Go SDK (BE)"
capability: C-44
kind: be
layer: L2
repository: muster-io/muster-bridge-go
depends_on: [S-273, S-251]
covers: [C-44.FR-20, C-44.FR-34, C-44.AC-20, C-22.FR-21]
files_touched:
  - api/bridge.yaml
  - Makefile
  - bridge.go
  - bridge_test.go
  - server.go
  - server_test.go
  - blocks.go
  - blocks_test.go
  - spec_test.go
  - example_test.go
  - doc.go
  - examples/minimal/main.go
  - testdata/profile-blocks/**
  - README.md
  - problem.go
  - problem_test.go
acceptance:
  - "[C-44.FR-20, C-44.AC-20] The example and an old Messenger consume the same v1 body. The new example edits the supplied reply ID only when configured. Declaring support without the handler fails at configuration. The new operation preserves the declared Bridge problem class and reason, including gone with edit_window_closed."
  - "[C-44.FR-34, C-44.AC-20] Before strict decoding isolate an invalid optional layout for post, edit, reply and reply edit. A malformed required envelope still fails. The unknown-block and no-fallback cases match the shared corpus."
verify: "make ci conformance"
operator_attention: true
issue: null
---

# S-274. Support structured messages and optional Thread editing in the Go SDK (BE)

## Scope

**IN**

- The Go SDK exposes typed data for known blocks, preserves unfamiliar kinds and accepts old Bridge requests. Existing Messenger implementations compile unchanged. Thread editing is an additional optional handler.

**OUT**

- S-273 owns the server schema. S-283 verifies both libraries against the integrated server. Publishing an SDK is outside this contract.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-20, C-44.FR-34, C-44.AC-20.
- `api/bridge.yaml`, `Messenger`, `ThreadReplyEditor`, `EditThreadReply`, `Capabilities`, `StructuredBlock`, `MUSTER_SPEC_URL`, `MUSTER_IMAGE`, `editThreadReply operation problem registry`.
- The handwritten paths and Make targets belong to `muster-io/muster-bridge-go` under its own AGENTS.md and MIT licence. Link the PR with `Part of muster-io/muster#<issue>` once assigned.

## Steps

1. Verify the shared Bridge schema and the two flag combinations with editing disabled against an old Messenger before extending the example.
2. Sync the S-273 specification byte for byte and regenerate. Check unknown kind dispatch, layout isolation before typed decoding, capability registration and example output. Keep the existing direct message handler and old examples compiling. Register the operation in the error mapping table before using the handler. Check 200, 400, 401, 403, 404, 429 and 500 with the declared classes. A 404 with class gone and reason edit_window_closed stays terminal for this edit. An unclassified 404 is not evidence of gone.
3. Prove the successful and refused or degraded cases in `bridge_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci conformance`.

## Verification

Run in the SDK repository with the shared fixtures and matching server image. Use the specification and server from the same commit.

Start the Go example against the S-273 server checker. Run make ci and make conformance separately on the pinned pair. Record exact PASS and SKIP sets with and without the optional handler, then replay 0.2.5 requests and the shared corpus. Script a refusal with gone and edit_window_closed and inspect the complete response. Require no automatic create, no transient downgrade and no handler dispatch error.

**Failure check.** Before strict decoding isolate an invalid optional layout for post, edit, reply and reply edit. A malformed required envelope still fails. The unknown-block and no-fallback cases match the shared corpus.

## Open questions

None.

## Notes

- The maintainer handles repository releases and closure of the linked Muster issue after merge. No release is a prerequisite for this story.
- Suggested commit — `feat(bridge): support structured messages and optional Thread editing in the Go SDK`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-20 | full | — |
| C-44.FR-34 | partial | S-270, S-271, S-272, S-273, S-275, S-276, S-278 |
| C-44.AC-20 | full | — |
| C-22.FR-21 | partial | S-273, S-275 |

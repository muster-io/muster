---
id: S-275
title: "Support structured messages and optional Thread editing in the Python SDK (BE)"
capability: C-44
kind: be
layer: L2
repository: muster-io/muster-bridge-python
depends_on: [S-273, S-252]
covers: [C-44.FR-21, C-44.FR-34, C-44.AC-21, C-22.FR-21]
files_touched:
  - api/bridge.yaml
  - Makefile
  - examples/memory_bridge.py
  - src/muster_bridge/__init__.py
  - src/muster_bridge/app.py
  - src/muster_bridge/config.py
  - src/muster_bridge/messenger.py
  - src/muster_bridge/blocks.py
  - tests/test_spec.py
  - tests/test_app.py
  - tests/test_config.py
  - tests/test_blocks.py
  - tests/fixtures/profile-blocks/**
  - README.md
  - src/muster_bridge/problems.py
  - tests/test_problems.py
acceptance:
  - "[C-44.FR-21, C-44.AC-21] The runtime-checkable ThreadReplyEditor accepts an edit of the original reply. A bridge without it runs unchanged and cannot advertise editing. Structured blocks work independently of editing. The new operation preserves the declared Bridge problem class and reason, including gone with edit_window_closed."
  - "[C-44.FR-34, C-44.AC-21] An unknown middle kind with fallback keeps the surrounding blocks. Damage to the final block discards the entire optional layout before model validation. Invalid required fields remain errors."
verify: "make ci conformance"
operator_attention: true
issue: 1004
---

# S-275. Support structured messages and optional Thread editing in the Python SDK (BE)

## Scope

**IN**

- The Python SDK provides the same optional data and behaviour without changing the required Messenger protocol. The example advertises only capabilities selected by its author.

**OUT**

- S-273 maintains common fixtures and S-283 integrates both SDKs. No SDK release is requested here.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-21, C-44.FR-34, C-44.AC-21.
- `api/bridge.yaml`, `Messenger`, `ThreadReplyEditor`, `edit_thread_reply`, `Capabilities`, `StructuredBlock`, `MUSTER_SPEC_URL`, `MUSTER_IMAGE`, `editThreadReply operation problem registry`.
- The handwritten paths and Make targets belong to `muster-io/muster-bridge-python` under its own AGENTS.md and MIT licence. Link the PR with `Part of muster-io/muster#<issue>` once assigned.

## Steps

1. Verify the shared Bridge schema and the two flag combinations with editing disabled against an old Messenger before extending the example.
2. Regenerate from the exact S-273 revision. Separate optional layout validation for all four envelopes. Verify runtime handler checks, the typed example and parity with every shared expected output, including Page and Attached. Register the operation in the error mapping table before using the handler. Check 200, 400, 401, 403, 404, 429 and 500 with the declared classes. A 404 with class gone and reason edit_window_closed stays terminal for this edit. An unclassified 404 is not evidence of gone.
3. Prove the successful and refused or degraded cases in `tests/test_spec.py`. Compare observed side effects with the acceptance statements. Finish with `make ci conformance`.

## Verification

Run in the SDK repository with the shared fixtures and matching server image. Use the specification and server from the same commit.

Run the memory bridge example and the checker from the pinned image. Run make ci and separately make conformance with the same inputs as Go. Record expected PASS and SKIP sets, inspect a reply edit by ID and replay old-server fixtures. Script a refusal with gone and edit_window_closed and inspect the complete response. Require no automatic create, no transient downgrade and no handler dispatch error.

**Failure check.** An unknown middle kind with fallback keeps the surrounding blocks. Damage to the final block discards the entire optional layout before model validation. Invalid required fields remain errors.

## Open questions

None.

## Notes

- The maintainer handles repository releases and closure of the linked Muster issue after merge. No release is a prerequisite for this story.
- Suggested commit — `feat(bridge): support structured messages and optional Thread editing in the Python SDK`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-21 | full | — |
| C-44.FR-34 | partial | S-270, S-271, S-272, S-273, S-274, S-276, S-278 |
| C-44.AC-21 | full | — |
| C-22.FR-21 | partial | S-273, S-274 |

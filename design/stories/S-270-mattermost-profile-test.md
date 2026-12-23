---
id: S-270
title: "Send a C-38 test of a Message profile to Mattermost (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-269, S-216, S-249]
covers: [C-44.FR-16, C-44.FR-30, C-44.FR-34, C-44.AC-16, C-16.FR-1]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - internal/mattermost/layout.go
  - internal/mattermost/layout_test.go
  - internal/mattermost/preview.go
  - internal/mattermost/preview_test.go
  - internal/mattermost/adapter.go
  - internal/mattermost/adapter_test.go
  - internal/delivery/destinationtest.go
  - internal/delivery/destinationtest_test.go
  - internal/destinations/preview.go
  - internal/api/destinations.go
  - internal/api/destinations_test.go
  - internal/runtime/runtime.go
  - internal/api/server.go
  - internal/fakes/fakemattermost/fakemattermost.go
  - internal/fakes/fakemattermost/fakemattermost_test.go
  - internal/fakes/fakemattermost/posts.go
  - test/e2e/layout_test_message_test.go
  - internal/archlint/callrules.go
  - internal/archlint/archlint.go
  - internal/archlint/archlint_test.go
  - internal/archlint/secretleak.go
  - internal/archlint/testdata/editorcalls/**
  - internal/requestlog/mask.go
  - internal/requestlog/mask_test.go
  - test/e2e/mattermost_profile_test_test.go
acceptance:
  - "[C-44.FR-16, C-44.AC-16] The test post and preview agree on section order, linked heading, button visibility, named links and the strike on every resolved line. Its test marker is visible and its controls are inert."
  - "[C-44.FR-30, C-44.FR-34, C-44.AC-16] Reject missing combined permissions before sending. Never commit the draft. A successful C-38 send clears Broken as before, a failure does not. Neither changes the Alert Group."
verify: "make ci e2e-go"
operator_attention: false
issue: null
---

# S-270. Send a C-38 test of a Message profile to Mattermost (BE)

## Scope

**IN**

- An unsaved profile draft can be sent through the existing Destination test path. Mattermost preserves the selected order of important text, labels and per-Alert detail, even when the attachment field grid cannot express it.

**OUT**

- S-271 through S-273 extend this entry point. S-276 owns the real post update on a lifecycle event.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-16, C-44.FR-30, C-44.FR-34, C-44.AC-16.
- `testDestination`, `previewMessageProfile`, `MessageProfileDraft`, `DestinationTest`, `Mattermost attachment`, `delivery interactive path`, `C-16.FR-5 and FR-7`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Add a mutually exclusive draft input beside the old C-38 input. Reuse the existing interactive delivery path and enforce source permissions. Test the 16,383-character budget, text sections in place of reordered fields and masked requests.
3. Prove the successful and refused or degraded cases in `test/e2e/layout_test_message_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

POST /destinations/{destination_id}/tests against the dev Mattermost Destination. Inspect port 18065 /_fake/requests. Compare the draft preview and post, then repeat without destinations:test and observe no additional request. Read the Route ETag and Broken state.

**Failure check.** Reject missing combined permissions before sending. Never commit the draft. A successful C-38 send clears Broken as before, a failure does not. Neither changes the Alert Group.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): send a C-38 test of a Message profile to Mattermost`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-16 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-259, S-260, S-261, S-271, S-272, S-273, S-277, S-278, S-281 |
| C-44.FR-34 | partial | S-271, S-272, S-273, S-274, S-275, S-276, S-278 |
| C-44.AC-16 | full | — |
| C-16.FR-1 | partial | S-271, S-272, S-273, S-288 |

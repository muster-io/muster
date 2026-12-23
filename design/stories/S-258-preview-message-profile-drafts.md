---
id: S-258
title: "Resolve four layers and preview an unsaved Message profile (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-257, S-036, S-215]
covers: [C-44.FR-2, C-44.FR-30, C-44.AC-2, C-16.FR-4]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - internal/api/messageprofiles.go
  - internal/api/server.go
  - internal/messageprofiles/resolve.go
  - internal/messageprofiles/resolve_test.go
  - internal/messageprofiles/validate.go
  - internal/messageprofiles/validate_test.go
  - internal/messages/preview.go
  - internal/messages/profilepreview.go
  - internal/messages/profilepreview_test.go
  - internal/api/templates.go
  - internal/api/templates_test.go
  - test/e2e/preview_message_profile_drafts_test.go
acceptance:
  - "[C-44.FR-2, C-44.AC-2] A Telegram limit of 5 over a base of 10 becomes 20 under a Route override and 7 under its Telegram override. Resetting those two overrides in sequence gives 20 then 5. Empty and false are explicit."
  - "[C-44.FR-30, C-44.AC-2] Reject duplicate IDs, a second Summary, cycles and invalid placement with a field path. Moving neighbours around an inserted block preserves previous relative order. A preview creates no deliveries."
verify: "make ci e2e-go"
operator_attention: false
issue: 987
---

# S-258. Resolve four layers and preview an unsaved Message profile (BE)

## Scope

**IN**

- The server resolves a document before storage and returns ordered blocks, inherited sources, effective values, validation problems and a basic rendered preview. The old layout request stays valid. Unsupported block renderers give explicit diagnostics until available.

**OUT**

- S-263 through S-269 supply detailed content. S-270 starts channel tests. Simulation belongs to S-284.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-2, C-44.FR-30, C-44.AC-2.
- `previewMessageProfile`, `MessageProfileDraft`, `MessageProfilePreview`, `BlockSource`, `ProfileOverride`, `previewTemplate`, `RouteMessageLayout`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Implement the precedence and insertion cases in the inheritance table. Use C-38 data and the existing safe basic renderer for the first supported subset. Return a result or a named unavailable section for each requested block. Compare both old and new requests.
3. Prove the successful and refused or degraded cases in `test/e2e/preview_message_profile_drafts_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

POST /message-profile-previews with both the reversed-neighbours fixture and missing anchors. Inspect sources by block ID, then repeat with a disabled field and empty list. Compare Route ETag and fake request counts before and after.

**Failure check.** Reject duplicate IDs, a second Summary, cycles and invalid placement with a field path. Moving neighbours around an inserted block preserves previous relative order. A preview creates no deliveries.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): resolve four layers and preview an unsaved Message profile`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-2 | full | — |
| C-44.FR-30 | partial | S-257, S-259, S-260, S-261, S-270, S-271, S-272, S-273, S-277, S-278, S-281 |
| C-44.AC-2 | full | — |
| C-16.FR-4 | partial | S-284 |

---
id: S-272
title: "Render Slack profile blocks and notification text (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-270, S-232, S-249]
covers: [C-44.FR-18, C-44.FR-30, C-44.FR-34, C-44.AC-18, C-16.FR-1]
files_touched:
  - internal/slack/layout.go
  - internal/slack/layout_test.go
  - internal/slack/preview.go
  - internal/slack/preview_test.go
  - internal/slack/adapter.go
  - internal/slack/adapter_test.go
  - internal/delivery/destinationtest.go
  - internal/delivery/destinationtest_test.go
  - internal/destinations/preview.go
  - internal/api/destinations.go
  - internal/api/destinations_test.go
  - internal/fakes/fakeslack/fakeslack.go
  - internal/fakes/fakeslack/fakeslack_test.go
  - internal/fakes/fakeslack/messages.go
  - test/e2e/slack_message_profiles_test.go
acceptance:
  - "[C-44.FR-18, C-44.AC-18] A section at 3000 characters and a payload at 50 blocks fit. One unit above either limit triggers explained shortening and still produces a single valid message."
  - "[C-44.FR-30, C-44.FR-34, C-44.AC-18] Text resembling a mention stays literal, a resolved multiline Alert retains each strike, and hidden controls cannot be reintroduced by shortening or fallback."
verify: "make ci e2e-go"
operator_attention: false
issue: null
---

# S-272. Render Slack profile blocks and notification text (BE)

## Scope

**IN**

- Slack uses the same semantic order for its blocks and accessible notification text. Preserve link and button meaning when converting to Slack markup.

**OUT**

- S-276 verifies chat.update and Thread identity on a real Alert Group.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-18, C-44.FR-30, C-44.FR-34, C-44.AC-18.
- `testDestination`, `previewMessageProfile`, `chat.postMessage`, `chat.update`, `blocks`, `text`, `thread_ts`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Capture a failing fixture for the acceptance case and a control on the existing path. Confirm only the intended assertion fails.
2. Map block budgets to both section fields and action elements, then compare plain notification text and escaped markup. Exercise absent optional scopes and validate the final payload against the fake.
3. Prove the successful and refused or degraded cases in `test/e2e/slack_message_profiles_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

Send a boundary draft and an over-budget draft to the dev Slack Destination via C-38. Read port 18097 /_fake/requests. Check channel, fallback text, block counts, button set and one chat.postMessage per test.

**Failure check.** Text resembling a mention stays literal, a resolved multiline Alert retains each strike, and hidden controls cannot be reintroduced by shortening or fallback.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): render Slack profile blocks and notification text`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-18 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-259, S-260, S-261, S-270, S-271, S-273, S-277, S-278, S-281 |
| C-44.FR-34 | partial | S-270, S-271, S-273, S-274, S-275, S-276, S-278 |
| C-44.AC-18 | full | — |
| C-16.FR-1 | partial | S-270, S-271, S-273, S-288 |

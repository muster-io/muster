---
id: S-271
title: "Render Telegram profiles and address channel comments (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-270, S-232, S-248]
covers: [C-44.FR-17, C-44.FR-30, C-44.FR-34, C-44.AC-17, C-16.FR-1]
files_touched:
  - internal/telegram/layout.go
  - internal/telegram/layout_test.go
  - internal/telegram/preview.go
  - internal/telegram/preview_test.go
  - internal/telegram/adapter.go
  - internal/telegram/adapter_test.go
  - internal/delivery/destinationtest.go
  - internal/delivery/destinationtest_test.go
  - internal/destinations/preview.go
  - internal/api/destinations.go
  - internal/api/destinations_test.go
  - internal/telegram/copies.go
  - internal/delivery/telegram.go
  - internal/fakes/faketelegram/faketelegram.go
  - internal/fakes/faketelegram/faketelegram_test.go
  - internal/fakes/faketelegram/chats.go
  - test/e2e/telegram_message_profiles_test.go
acceptance:
  - "[C-44.FR-17, C-44.AC-17] The C-38 test and preview preserve nested formatting, visible text, emoji and links up to the 4096-character channel limit after markup processing."
  - "[C-44.FR-30, C-44.FR-34, C-44.AC-17] A long resolved entry shortens without losing its strike or link. A mismatched discussion target never becomes a posting address. No forum topic support is introduced."
verify: "make ci e2e-go"
operator_attention: false
issue: 1000
---

# S-271. Render Telegram profiles and address channel comments (BE)

## Scope

**IN**

- Telegram renders a single HTML message with a linked heading, optional keyboard and the configured status. A channel post and its comment in the linked discussion chat keep their own chat and message IDs.

**OUT**

- S-276 verifies real comments. S-289 and S-302 handle test replies and removal. C-35 is independent.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-17, C-44.FR-30, C-44.FR-34, C-44.AC-17.
- `testDestination`, `previewMessageProfile`, `sendMessage`, `editMessageText`, `Telegram chat and message IDs`, `C-14.FR-3`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Capture a failing fixture for the acceptance case and a control on the existing path. Confirm only the intended assertion fails.
2. Encode text and links independently. Account for parsed length, combining characters and keyboard rules. Verify the published channel address and the mapping to the discussion copy with synthetic updates.
3. Prove the successful and refused or degraded cases in `test/e2e/telegram_message_profiles_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

Send the same draft to the dev Telegram chat and channel via the C-38 test operation. Read port 18081 /_fake/requests and /_fake/messages. Count one post per test and compare HTML, keyboard, destination chat and shortened text with preview.

**Failure check.** A long resolved entry shortens without losing its strike or link. A mismatched discussion target never becomes a posting address. No forum topic support is introduced.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): render Telegram profiles and address channel comments`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-17 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-259, S-260, S-261, S-270, S-272, S-273, S-277, S-278, S-281 |
| C-44.FR-34 | partial | S-270, S-272, S-273, S-274, S-275, S-276, S-278 |
| C-44.AC-17 | full | — |
| C-16.FR-1 | partial | S-270, S-272, S-273, S-288 |

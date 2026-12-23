---
id: S-302
title: "Manually remove known test posts of the active editor session (BE)"
capability: C-45
kind: be
layer: L2
depends_on: [S-289, S-234]
covers: [C-45.FR-7, C-45.FR-11, C-45.AC-7, C-11.FR-2]
files_touched:
  - api/openapi.yaml
  - internal/api/problem.go
  - internal/api/messagetests.go
  - internal/api/messagetests_test.go
  - internal/messagetests/query.sql
  - internal/messagetests/sessions_integration_test.go
  - internal/messagetests/cleanup.go
  - internal/messagetests/cleanup_test.go
  - internal/archlint/callrules.go
  - internal/archlint/archlint.go
  - internal/archlint/archlint_test.go
  - internal/archlint/secretleak.go
  - internal/archlint/testdata/editorcalls/**
  - internal/requestlog/mask.go
  - internal/requestlog/mask_test.go
  - internal/mattermost/adapter.go
  - internal/mattermost/client.go
  - internal/mattermost/editortest_test.go
  - internal/telegram/adapter.go
  - internal/telegram/client.go
  - internal/telegram/editortest_test.go
  - internal/slack/adapter.go
  - internal/slack/client.go
  - internal/slack/editortest_test.go
  - internal/bridge/delivery.go
  - internal/bridge/client.go
  - internal/bridge/editortest_test.go
  - internal/fakes/fakemattermost/editortests.go
  - internal/fakes/faketelegram/editortests.go
  - internal/fakes/fakeslack/editortests.go
  - internal/fakes/fakebridge/editortests.go
  - internal/delivery/delivery.go
  - internal/delivery/interactive.go
  - internal/messageprofiles/upgrade.go
  - test/upgrade/editor_test.go
  - internal/runtime/runtime.go
  - internal/api/server.go
  - test/e2e/remove_editor_test_messages_test.go
acceptance:
  - "[C-45.FR-7, C-45.AC-7] After partial success a second cleanup attempts only unfinished eligible addresses. Same local IDs in different chats remain distinct. Expiry drops bindings and leaves all remaining posts untouched. An earlier worker cannot claim a real editor operation in the mixed-version test."
  - "[C-45.FR-11, C-45.AC-7] No target change, lost permission, missing ID, unsupported delete capability or expired session can trigger a delete on another message. Never clean C-42 or live posts. A stale test button stays inert."
verify: "make ci test-integration e2e-go upgrade-check"
operator_attention: false
issue: 1031
---

# S-302. Manually remove known test posts of the active editor session (BE)

## Scope

**IN**

- Manual cleanup affects only confirmed addresses belonging to this editor session. Attempt replies before roots, including known previous posts. Report removed, already absent, unsupported, uncertain or retryable outcomes per address.

**OUT**

- S-290 presents partial results. S-295 adds history independently of these bindings.

## Contracts

- [C-45](../prd/l2/C-45-message-previews-and-editor-tests.md) · C-45.FR-7, C-45.FR-11, C-45.AC-7.
- `cleanupMessageTests`, `message_test_sessions`, `message_test_operations`, `message_test_posts`, `deleteMessage`, `capabilities.delete`, `delivery.Adapter`, `message_profile_upgrade`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Add delete through delivery with exact address matching. Check each adapter, fake, redaction and lint rule. Finish the C-45 compatibility barrier only after every operation can run and old workers cannot consume new work. Use the session tables delivered by S-288. In a mixed-version fixture stage an actual pending operation on the isolated candidate. Show zero claims by C-44, then one authorized execution on the current version after activation.
3. Prove the successful and refused or degraded cases in `test/e2e/remove_editor_test_messages_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go upgrade-check`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

POST /message-test-sessions/{session_id}/cleanup twice after scripting a successful deletion, a refusal and a missing ID. Inspect call order, final statuses and unchanged live posts. Restart across C-44 and C-45 and repeat after idle expiry with zero deletes. Inspect the previous worker claim log with a pending session operation and confirm only a current worker can process it.

**Failure check.** No target change, lost permission, missing ID, unsupported delete capability or expired session can trigger a delete on another message. Never clean C-42 or live posts. A stale test button stays inert.

## Open questions

None.

## Notes

- For `upgrade-check` supply `PREVIOUS_MUSTER` and `CANDIDATE_MUSTER` as distinct binaries. Use the preceding C-44 build. Record both SHAs, database version, queue counts and outcomes.
- Suggested commit — `feat(destinations): manually remove known test posts of the active editor session`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-45.FR-7 | full | — |
| C-45.FR-11 | partial | S-287, S-288, S-289, S-290 |
| C-45.AC-7 | full | — |
| C-11.FR-2 | partial | S-288, S-289 |

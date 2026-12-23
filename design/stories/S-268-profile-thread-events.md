---
id: S-268
title: "Render Thread replies from the correct Alert episode (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-266, S-267, S-168]
covers: [C-44.FR-14, C-44.FR-32, C-44.FR-33, C-44.AC-14]
files_touched:
  - design/db/schema.md
  - internal/db/migrate_test.go
  - internal/db/migrations/0093_thread_presentation_data.up.sql
  - internal/db/migrations/0093_thread_presentation_data.down.sql
  - internal/messages/profilethread.go
  - internal/messages/profilethread_test.go
  - internal/messages/replies.go
  - internal/messages/replies_test.go
  - internal/messages/profilepreview.go
  - internal/messages/query.sql
  - internal/groups/events.go
  - internal/groups/query.sql
  - internal/delivery/threads.go
  - internal/delivery/enqueue.go
  - internal/delivery/query.sql
  - internal/delivery/render.go
  - internal/runtime/runtime.go
  - internal/api/server.go
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - test/e2e/thread_presentation_test.go
  - test/e2e/profile_thread_events_test.go
acceptance:
  - "[C-44.FR-14, C-44.AC-14] Two Integrations with one fingerprint keep their distinct reply values after a refire. Ack Timeout, Reminder, Attach and Detach retain their notices and original action semantics."
  - "[C-44.FR-32, C-44.FR-33, C-44.AC-14] An old queued body remains usable. If only an ambiguous fingerprint survives and there is no body, deliver the safe event text without guessing a source or dropping the reply."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: null
---

# S-268. Render Thread replies from the correct Alert episode (BE)

## Scope

**IN**

- Thread replies inherit the root Alert style unless overridden. Every supported event has a structured representation and a complete text body. Capture the Alert ID, episode and event values at enqueue time so later firings cannot change a waiting reply.

**OUT**

- S-273 defines the Bridge wire shape. S-289 adds editing of editor test replies only.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-14, C-44.FR-32, C-44.FR-33, C-44.AC-14.
- `previewMessageProfile`, `ThreadPresentation`, `ThreadEventData`, `timeline_entries`, `thread_replies`, `alert_group_alerts`, `ReplyInput`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Prepare the additive migration and document the read and write boundary. Verify the previous state remains readable and a disposable database completes up, down and up.
2. Extend the versioned event data at the dispatcher and queue boundaries. Read legacy, current and expired episode references. Exercise the Thread inventory, inherited selection and overrides without changing who is notified or when.
3. Prove the successful and refused or degraded cases in `test/e2e/thread_presentation_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

In dev queue two replies, stop their consumer and refire one Alert. Inspect the stored episode references with psql. Preview both captured events and restore a legacy ambiguous fixture. Expect two distinct values and one generic legacy body.

**Failure check.** An old queued body remains usable. If only an ambiguous fingerprint survives and there is no body, deliver the safe event text without guessing a source or dropping the reply.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): render Thread replies from the correct Alert episode`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-14 | full | — |
| C-44.FR-32 | partial | S-300, S-262, S-301, S-276 |
| C-44.FR-33 | partial | S-263, S-264, S-265, S-266, S-267, S-269, S-279 |
| C-44.AC-14 | full | — |

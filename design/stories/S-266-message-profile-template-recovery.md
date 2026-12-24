---
id: S-266
title: "Render existing templates and track independent failures (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-262, S-264, S-265, S-301, S-036]
covers: [C-44.FR-12, C-44.FR-33, C-44.AC-12, C-12.FR-2, C-12.FR-6]
files_touched:
  - design/adr/0012-template-sandbox.md
  - design/prd/l1/C-12-messages.md
  - design/db/schema.md
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - internal/db/migrations/0092_profile_template_failures.up.sql
  - internal/db/migrations/0092_profile_template_failures.down.sql
  - test/upgrade/migrations_test.go
  - test/upgrade/legacy_test.go
  - internal/messages/default.go
  - internal/messages/default_test.go
  - internal/messages/profiletemplates.go
  - internal/messages/profiletemplates_test.go
  - internal/messages/texts/en.json
  - internal/messages/texts/ru.json
  - internal/messages/templatefailures.go
  - internal/messages/templatefailures_test.go
  - internal/messages/templatefailures_integration_test.go
  - internal/messages/templateconcurrency_integration_test.go
  - internal/messages/query.sql
  - internal/messages/render.go
  - internal/messages/replies.go
  - internal/messages/profilepreview.go
  - internal/messages/profilepreview_test.go
  - internal/messages/profileheading_test.go
  - internal/messages/profilealerts.go
  - internal/messages/profiledata.go
  - internal/messages/message.go
  - internal/messages/message_test.go
  - internal/messageprofiles/templates.go
  - internal/messageprofiles/validate.go
  - internal/messageprofiles/upgrade_test.go
  - internal/groups/presentation.go
  - internal/groups/presentation_test.go
  - internal/groups/presentationchanges_integration_test.go
  - internal/groups/presentationchanges.go
  - internal/groups/query.sql
  - internal/delivery/render.go
  - internal/delivery/enqueue.go
  - internal/logging/events.go
  - internal/metrics/catalogue.go
  - internal/internalalerts/registry.go
  - docs/operations/runbooks/MusterTemplateError.md
  - design/prd/l1/reference.md
  - internal/runtime/runtime.go
  - api/openapi.yaml
  - api/README.md
  - internal/api/messageprofiles.go
  - internal/api/messageprofiles_test.go
  - internal/systemstatus/query.sql
  - internal/systemstatus/status.go
  - internal/api/system.go
  - internal/api/system_test.go
  - test/e2e/mattermost_test.go
  - test/e2e/preview_message_profile_drafts_test.go
  - test/e2e/message_profile_template_recovery_test.go
acceptance:
  - "[C-44.FR-12, C-44.AC-12] Two failing blocks on one Route stay independently visible. A successful substitute, another channel or saving a different profile cannot clear the outstanding failure. The final recovery clears the Route warning and MusterTemplateError."
  - "[C-44.FR-33, C-44.AC-12] A preview failure is local to the editor. A stale successful render cannot clear a newer error. A broken root never calls itself recursively or publishes all excluded labels."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 995
---

# S-266. Render existing templates and track independent failures (BE)

## Scope

**IN**

- Keep existing Root message, Alert line and Ack Timeout notice templates until their owner transfers them through a draft. Support repeatable custom text. A failed part has a local substitute. A failed legacy root uses the pinned profile once, then the protected minimum.

**OUT**

- S-269 owns the final minimum. S-276 proves transitions in real delivery. S-280 supplies the transfer UI.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-12, C-44.FR-33, C-44.AC-12.
- `previewMessageProfile`, `TemplateBlock`, `profile_template_results`, `profile_template_failures`, `profile_template_projections`, `profile_result_failed`, `routes`, `timeline_entries`, `MusterTemplateError`, `muster_template_errors_total`, `ADR-0012`, `getSystemStatus`, `TemplateKind`, `ProfileTemplateFailure`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Prepare the additive migration and document the read and write boundary. Verify the previous state remains readable and a disposable database completes up, down and up.
2. Extend the sandbox contexts and diagnostic schema. Key failures by pinned content, Alert Group, channel, block and slot. Test rollback, migration of the old Route flag, successful replacement and retirement. Keep event names and metric labels bounded. Keep the 0001 constraint and old TemplateKind enum intact. Migration 0092 stores individual causes separately. Project one active cause to the legacy Route fields using line, ack_timeout_notice or root_message. A new optional list on getSystemStatus exposes distinct cause identities only under authorized reads. Test both representations.
3. Prove the successful and refused or degraded cases in `test/e2e/message_profile_template_recovery_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

POST a draft with a valid existing template, compare its transferred result and cancel. Submit invalid syntax and expect a field problem. Run make test-integration against PostgreSQL with two failing blocks, count active causes before and after each recovery and verify preview adds none. On an isolated candidate with two persistent failures, GET /system-status. Expect two distinct causes and one compatible Route summary. After the first recovery expect one cause and the warning. After the second expect neither.

Exercise migration 0092 up, down and up on PostgreSQL 14 and 17 with a pre-existing Route
warning. Preserve the old constraints, public enums and old reader. Carry the pin identity, legacy flag,
overlay revision and attempt into settlement. Cover two slots and two channels, retry, rollback, stale
success and stale failure within a revision, compatible edits, changing another profile, a move to the
Default route and retirement. Check the oldest active summary, one Timeline entry per new failure,
bounded counters after commit and final recovery of the Internal alert. Check a token with status
access alone and one with all relevant read permissions. A template-free render needs no new record.

Exercise Heading, Summary, Description, repeated Custom text, Alert lines, inherited and overridden
Thread lines and Ack Timeout notices. Check both languages, local diagnostics by occurrence and
unsigned buttons. Show that an unreadable pin and a broken root cannot reveal excluded labels or
restore hidden buttons. Compare the isolated development renderer and the preceding fallback. Verify
the queue, the fake messenger, system status, Timeline and metrics before and after preview.

Use synchronized PostgreSQL sessions holding shared Route locks and the Alert Group counter.
Commit the first warning without a lock upgrade. Hold a concurrent presentation edit while applying
an Ack timeout result. Verify a separate read after the wait rejects the earlier revision. Pause
backfill for a temporary legacy pin, edit its Route, refresh a document with unchanged version
columns and reject a late result. Exercise a later Telegram Destination, rollback, restart and two
replicas draining results in attempt order. Verify the old Ack timeout flag survives a successful
Root message and clears on its own success. Delay a result past bounded retention cleanup. Compare
GeneratorURL and trusted template Mentions on Loud and Quiet Mattermost messages. Verify a successful
legacy body also recovers its separate Heading and keeps the selected buttons and exclusions.

Keep the original Ack timeout warning through a failed Root message. Test both recovery orders,
coincident diagnostics, writer changes, Route deletion and rollback. Remove the last template and
repeat the render with hidden buttons and excluded fields. Move a group without recipients and remove
its template before and after the move result. Neither action should publish a new message. Record
a delayed result after the original Timeline partition has expired, then process another group.
Keep later results for a blocked group behind its earliest attempt. Compare a multiline legacy Line
on the Compact profile with its original output. Compare the Ack timeout preview with the live
context at a displayed Alert limit of one. Check separate fallback wording in English and Russian.

Queue a successful Ack timeout before the previous writer sets or replaces its warning. Repeat with
identical kind, time and diagnostic. Only a later success that observed that warning may clear it.
Check that an unrelated Route edit preserves the warning generation and that writing the warning
preserves the configuration version and ETag. Read and update the expanded Route with the previous
executable. Check generation and marker cleanup through downgrade. Retire an inherited Root message
through the legacy API while Custom text still fails. Restore a projection cleared by a previous
writer on the next repeated failure with no second Timeline entry. After removing templates check
the individual Labels and Alerts exclusions and opt-ins on both the first and the next render.

**Failure check.** A preview failure is local to the editor. A stale successful render cannot clear a newer error. A broken root never calls itself recursively or publishes all excluded labels.

## Open questions

None.

## Notes

- Repeated warnings can have identical times, kinds and diagnostics. Reuse the attempt sequence
  in migration 0092 for a nullable Route warning generation. Capture the inherited generation at the
  start of a render and compare it under the Route lock. The original warning predating expansion
  reads as generation zero. This identity is separate from the configuration version and ETag.
  Reconcile the projection independently of starting a Timeline entry, including when a legacy save
  removes the inherited template. The Compact identifier must consult the Alerts block separately
  from the Labels block so an exception in one cannot expose a key in the other.

- An inherited Route warning has no Alert Group or channel identity. Keep it on the Route until
  its own slot recovers or is retired. A marker in the unapplied migration 0092 identifies only warnings projected
  by the profile renderer. This keeps the transition compatible with older writers even when their
  diagnostic text matches a profile code. Record delayed Timeline entries at application time while
  retaining the original failure time on the cause. The protected fallback needs its own translations.

- The review found a lock upgrade between grouping and Route error projection, and delivery paths
  without a shared after-commit callback. Expand 0092 with a durable result recorded in the same
  transaction as the message. Use the existing presentation loop in development. It processes bounded
  batches after commit, locks Routes before Alert Groups and pins, checks identity and retention in a
  fresh statement and commits Timeline, causes, Route and Internal alert together with result deletion.
  This also covers a later Destination, button refresh and key rotation. No extra Leader task or setting.
  Pending results contain IDs, digests, attempt numbers and outcome flags only. A temporary legacy
  document remains a backfill input until activation.

- The original scope omitted the reads of the frozen document, the dispatcher-to-delivery result,
  schema-version checks, observability registries and previews affected by template execution.
  Include their inputs and tests so the same attempt reaches the compatibility summary, Timeline
  and authorized details. The versioned API changes are additive.

- A split between migration and accounting, then rendering and API, was considered because the
  change spans several packages. Keep both as separately verified steps in the same pull request.
  The shared acceptance checks require the renderer to produce exactly the identities and outcomes
  the status reader and recovery path consume.
- Proposed for maintainer review in this pull request, ADR-0012 (Failure at runtime) and C-12.FR-6 /
  AC-3. After profile activation replace a failed part locally. On root failure try the pinned profile
  once without the failing template, then use an independent protected minimum. Clear only the
  recovered or retired cause. The all-label fallback can expose labels excluded by the profile.
  This proposal preserves the preceding behaviour before activation and leaves webhooks unchanged.
- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): render existing templates and track independent failures`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-12 | full | — |
| C-44.FR-33 | partial | S-263, S-264, S-265, S-267, S-268, S-269, S-279 |
| C-44.AC-12 | full | — |
| C-12.FR-2 | partial | S-280 |
| C-12.FR-6 | partial | S-269, S-276 |

---
id: S-268
title: "Render Thread replies from the correct Alert episode (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-266, S-267, S-168]
covers: [C-44.FR-14, C-44.FR-32, C-44.FR-33, C-44.AC-14]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - design/db/schema.md
  - internal/api/messageprofiles.go
  - internal/api/messageprofiles_test.go
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - internal/db/migrations/0093_thread_presentation_data.up.sql
  - internal/db/migrations/0093_thread_presentation_data.down.sql
  - internal/delivery/editwindow.go
  - internal/delivery/enqueue.go
  - internal/delivery/pages.go
  - internal/delivery/query.sql
  - internal/delivery/render.go
  - internal/delivery/threads.go
  - internal/delivery/threads_test.go
  - internal/delivery/worker.go
  - internal/delivery/worker_test.go
  - internal/groups/commands_test.go
  - internal/groups/dispatcher.go
  - internal/groups/dispatcher_test.go
  - internal/groups/events.go
  - internal/groups/grouping.go
  - internal/groups/query.sql
  - internal/groups/snooze.go
  - internal/groups/transitions.go
  - internal/links/render.go
  - internal/messageprofiles/validate.go
  - internal/messages/page.go
  - internal/messages/profilealerts.go
  - internal/messages/profiledata.go
  - internal/messages/profilelinks.go
  - internal/messages/profilelinks_test.go
  - internal/messages/profilepreview.go
  - internal/messages/profiletemplates.go
  - internal/messages/profiletemplates_test.go
  - internal/messages/profilethread.go
  - internal/messages/profilethread_test.go
  - internal/messages/query.sql
  - internal/messages/render.go
  - internal/messages/render_test.go
  - internal/messages/replies.go
  - internal/messages/texts/en.json
  - internal/messages/texts/ru.json
  - test/e2e/destination_chain_play_test.go
  - test/e2e/pages_test.go
  - test/e2e/profile_labels_and_annotations_test.go
  - test/e2e/thread_presentation_test.go
  - test/e2e/profile_thread_events_test.go
  - test/upgrade/migrations_test.go
acceptance:
  - "[C-44.FR-14, C-44.AC-14] Two Integrations with one fingerprint keep their distinct reply values after a refire. Ack Timeout, Reminder, Attach and Detach retain their notices and original action semantics."
  - "[C-44.FR-32, C-44.FR-33, C-44.AC-14] An old queued body remains usable. If only an ambiguous fingerprint survives and there is no body, deliver the safe event text without guessing a source or dropping the reply."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 997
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

On PostgreSQL 14 and 17 run 0092 → 0093 → 0092 → 0093 with a pending 0.2.5 row, an existing Timeline
partition and a newly created one. Confirm the former columns remain readable. A real 0.2.5 reply has
event numbers and fingerprints without a stored body. Separately exercise a document that does supply
a body. Keep that text ahead of legacy recovery. A missing or expired entry and an ambiguous fingerprint
retain a safe notice. Check mixed collecting batches in both write orders, rollback and retry on another
replica, including all original event numbers and the notification and Mention decisions.

Use two Integrations with one fingerprint, distinct labels, annotations and Source URLs. Change a Static
label, continue and resolve an Alert and refire it while a reply waits. Inspect exact identities and
values on the queued events and compare delivery and preview by Timeline entry ID through the real handler.
Exercise replacement, Reopen, Snooze end, common and separate Thread settings including link placement,
the limit and exclusions. Check Alert links after the display order changes. Verify English and Russian
bodies and semantic blocks for all supported replies, including Page by Mention, the separate pointer
after republication, Ack Timeout, Reminder, Attach and Detach. Keep Unclaimed's original trigger.
Check Reminder actions, no new actions on other replies, and unchanged notification behaviour.
Compare pointer replies after an edit window on a Compact Root without blocks with the previous
reader and the pinned reader. Verify that the Line template in a collected reply sees the group
values of each event, even when its display order differs from the queue order.

In `TestProfileThreadAddedIdentifier` compare delivery with Timeline preview after a refire.
Check Instance labels, multiple differing keys, exclusions, explicit selection, hidden rows and
the fallback when common labels are unavailable. Limit a batch of two Alerts to one visible row
and keep the original counts and comparison set. In `TestNewAlertsRemoveAck` require `service: web`
and the original Mentions. In `TestTelegram` and `TestTelegramThreads` require `b.example.org`.
In `TestDestinationChainPlay` wait for the first Publication to be marked before taking the
baseline. Playing from that Alert Group must leave the Page and Link rule metrics unchanged.

Refuse conflicting samples and insufficient permissions. Preview must send nothing and leave the
queue, Timeline, diagnostics, counters and logs unchanged. For a configured Ack Timeout notice use
1000 Alerts with 8 KiB annotations and multiple recipients. Compare the number and size of stored
contexts and reads to one recipient and to the built-in notice. Check expiration and the absence of
the private data from ordinary Timeline reads, exports, webhook bodies and API responses.
For a built-in Ack Timeout change the Alerts' Source, Runbook and Dashboard URLs before sending.
Only the original addresses may appear. Check the pinned rule selection against live Lookup data,
including missing prior details, without retaining a second template context.

Select a real event by its public `TE` ID from the Timeline API. Reject mismatched events, groups
and inaccessible Destinations. For a Page, use one authorized Destination in the requested channel.
Require an explicit choice for an ambiguous match. Compare the inert English and Russian preview to
Page delivery for a Team, Schedule, people, importance and repeat interval. Keep Mention delivery unchanged.
Without a Timeline sample, compare a Thread with the equivalent Root over 1001 Alerts, including
a refire, a later move, the oldest row, counts, Integration identity and Links. Extend
`TestProfileLabelsAndAnnotations` so the same real membership feeds both renders.

On both PostgreSQL versions queue a previous writer's Snooze end with an Alert that joined and resolved
during the Snooze beside an older Alert with the same fingerprint. Also process two Snapshots received
before the first event. A later update must not supply annotations or URLs even when the receipt time
precedes the event. Exercise delivery and preview, including an unchanged control.
Combine events with different common labels in both orders. Check matchers, owner labels, Explore
expressions and updated Lookup data independently of display order. Read selected rules once per batch.
Measure a built-in Ack Timeout with Links enabled against the same input with Links off. Only the former
needs a compact shared context. Neither may retain unrelated annotation maps.

For built-in and custom Ack Timeout notices, compare preview and delivery with a firing and a
resolved Alert. Hidden resolved Alerts supply no rule, Runbook, Dashboard or Source link. Keep the
approved URL when its value is excluded from the caption. Exercise inherited, Organization and
Thread exclusions, as well as an explicit override. With Root Links off, enable them for the Thread
and preview Alerts added, replacement, Reopen, Snooze end and resolution on the same real group
without selecting a Timeline entry. Check Source and label links for the same owners.

For a Page compare the saved body, missing, expired and damaged inputs with current names and a
different Schedule. Require the saved or generic text in both languages and keep the delivery
Mention lead and targets. Preview has no active Mention. Check the preceding Page renderer separately.

**Failure check.** An old queued body remains usable. If only an ambiguous fingerprint survives and there is no body, deliver the safe event text without guessing a source or dropping the reply.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Considered splitting event capture and rendering. Keep two separately verified steps in one story
  because queued identity, the reader and the consumer must agree on one version and retention boundary.
  The actual producers are the grouping transitions and the dispatcher. The existing profile handler
  owns preview, and republication supplies its own pointer outside the lifecycle event table.
- Preserve the old queue columns. Add versioned data by event sequence in the same transaction.
  A configured Ack Timeout notice with a queued recipient reuses the existing bounded template input.
  Keep the large part only once on the corresponding Timeline entry, through groups and under its
  existing retention. Keep it out of general reads. Use the same isolation as the profile reader.
- Pass the optional Thread settings `placement` and `links_enabled` to S-279 and S-282. They inherit
  the Links block when absent and cannot add a Link rule ID. The public preview exposes only visible
  data and uses the usual permissions for a sample and all referenced resources.
- The Timeline already supplies public entry IDs. Keep event sequences private and use those IDs in
  drafts and previews. Page text varies by Destination. Reuse the Page display input and renderer
  while retaining the original decision about who receives a Mention.
- A built-in notice with Links needs the ordered original label owners and source expressions for
  Explore and label rules. Reuse the private Timeline column for that smaller input. A template on
  any real recipient requires the full input instead. Save only one input for the event.
- Keep these corrections in the same review because the same captured data drives both preview and
  delivery. The additional test and implementation paths cover Page composition and rule evaluation
  in batches. Review storage and readers first, then composition and public samples.
- Resolve Thread settings before deciding which data to read and which label values to print beside
  links. Keep the Ack Timeout template input intact. Share the existing Page Mention lead in
  `internal/messages/page.go` so the worker can notify the original recipients even when the
  captured text is the only usable content.
- A single new Alert can share the first Route label with the rest of the Alert Group. In
  `profiledata.go` keep the captured common labels separate from the batch aggregates. In
  `profilealerts.go` use them for automatic selection after Instance labels and before the Route
  fallback. This preserves the event values without another membership read.
- The first Publication triggers a separate transaction that renders the Root message again.
  The delivery queue may already be empty. In `destination_chain_play_test.go` wait for the
  transaction to commit so that the Link rule measurement covers only the play.
- Suggested commit — `feat(messages): render Thread replies from the correct Alert episode`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-14 | full | — |
| C-44.FR-32 | partial | S-300, S-262, S-301, S-276 |
| C-44.FR-33 | partial | S-263, S-264, S-265, S-266, S-267, S-269, S-279 |
| C-44.AC-14 | full | — |

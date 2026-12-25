---
id: S-271
title: "Render Telegram profiles and address channel comments (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-270, S-232, S-248]
covers: [C-44.FR-17, C-44.FR-30, C-44.FR-34, C-44.AC-17, C-16.FR-1]
files_touched:
  - api/README.md
  - design/db/schema.md
  - design/stories/README.md
  - design/stories/S-287-mark-test-destinations.md
  - design/stories/S-288-editor-test-root-sessions.md
  - design/stories/S-295-retain-message-profile-versions.md
  - internal/db/migrations/0094_telegram_publications.up.sql
  - internal/db/migrations/0094_telegram_publications.down.sql
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - internal/telegram/layout.go
  - internal/telegram/layout_test.go
  - internal/telegram/preview.go
  - internal/telegram/preview_test.go
  - internal/telegram/adapter.go
  - internal/telegram/adapter_test.go
  - internal/telegram/testmsg.go
  - internal/telegram/testmsg_test.go
  - internal/telegram/copies.go
  - internal/telegram/copies_test.go
  - internal/delivery/destinationtest.go
  - internal/delivery/delivery.go
  - internal/delivery/threads.go
  - internal/delivery/worker.go
  - internal/delivery/outcomes.go
  - internal/delivery/broken.go
  - internal/delivery/copies.go
  - internal/delivery/copies_test.go
  - internal/delivery/worker_test.go
  - internal/delivery/copies_integration_test.go
  - internal/delivery/query.sql
  - internal/destinations/test.go
  - internal/destinations/test_test.go
  - internal/destinations/query.sql
  - internal/api/destinations.go
  - internal/api/destinations_test.go
  - internal/api/messageprofiles.go
  - internal/messageprofiles/impact_store.go
  - internal/messageprofiles/query.sql
  - internal/messages/profilealerts.go
  - internal/messages/profilethread_test.go
  - internal/messages/profilehtml.go
  - internal/messages/profilebudget.go
  - internal/messages/profilebudget_test.go
  - internal/messages/profileprojection.go
  - internal/messages/profileprojection_test.go
  - internal/messages/profiletemplates.go
  - internal/messages/profilemeasure.go
  - internal/runtime/runtime.go
  - test/e2e/telegram_message_profiles_test.go
  - test/e2e/mattermost_profile_test.go
acceptance:
  - "[C-44.FR-17, C-44.AC-17] The C-38 test and preview preserve nested formatting, visible text, emoji and links up to the 4096-character channel limit after markup processing."
  - "[C-44.FR-30, C-44.FR-34, C-44.AC-17] A long resolved entry shortens without losing its strike or link. A mismatched discussion target never becomes a posting address. No forum topic support is introduced."
verify: "make ci test-integration e2e-go"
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
3. Prove the successful and refused or degraded cases in `test/e2e/telegram_message_profiles_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

Use the shared `DestinationTestRequest` with only `profile_draft` on a checked Telegram Destination.
C-14.FR-2 supports a channel with a linked discussion group. A test sends one Quiet Root message
to the channel. There is no separate group or forum test. Read port 18081 `/_fake/requests` and
`/_fake/messages`. Compare the linked heading, status, HTML, escaped values, ordered blocks,
keyboard and parsed text with preview, allowing the test marker and signed identifiers. Press a
test control and check the private answer and absence of changes to the Alert Group. Omit permissions
and change the Connection or either chat during the limiter wait. A refusal sends nothing. A late
success cannot recover a different binding. Retain the old source test and C-42 and C-43 controls.

Run `TestTelegramMessageProfiles` with one replica and two. Before the first refusal or draft
request, wait for the normal edit and its Line result to settle in one database snapshot.
Compare the Alert Groups, Timeline, delivery versions, Thread replies, open group updates,
queued template results and applied template attempts separately. Check the original post,
discussion and inert test press as well.

Run `TestLegacyThreadEvidence` from S-270 to replay a sent row without its original event data.
Verify NULL at the write, then check the sent row for any unexpected keys. Only the private
`_profile` retry data for that same reply may appear. Compare the posted body with the preview
of its public Timeline entry. Verify the degraded Snooze end, changed Alert, unchanged Alert
and absence of private data in preview.

Check 4,095, 4,096 and 4,097 UTF-16 units after parsing, with astral emoji, combining marks,
entities, nested tags, multiline strike, named links and callback data of 63, 64 and 65 bytes.
Verify that a shortened resolved Alert in format B retains the label and value addressed by every
inline Link rule. With 100 long Mentions retain whole user links in order after reserving the minimum,
report the people left out and send the next Alert Group normally. Validate the returned message ID
and numeric chat of each send, preserving username addressing.

S-268 selects the identifying label for a single added Alert from the captured event.
In `TestProfileThreadAddedIdentifier` compare the preview with the Telegram `ProfileBody`,
including the case where the captured common labels are empty.
In `TestTelegramThreads` and `TestTelegram` verify that the first reply identifies the added
Alert by `b.example.org` even though its cluster is shared. In delivery and Timeline preview
check the original event after a refire, multiple differing keys, exclusions, explicit selection,
the ordinary fallback and a multi-Alert batch limited to one visible row. Use the existing event
data without a new membership read. Retain the aggregate counts before applying the display limit.

Check Publication, edit with the full replacement keyboard, retry, plain fallback and actual
Thread replies to the discussion copy. The same numeric message ID in two chats is not sufficient
to match a copy. Before and after the Publication response, accept a correct copy after an unrelated
one and keep the first matching copy on duplicates. On PostgreSQL 14 and 17 exercise a changed
discussion, a stale buffered copy, loss, late association and a reply chain. On both database versions
move between channels with the same post number, with copies before and after the save. Check that
the old post and its history remain intact, that no edit or reply targets an unrelated post and that a new
Publication on the second channel works. Exercise a Destination save against a concurrent fatal reply
with a two-transaction barrier. Check 0094 up, down and up, the 0.2.5 upgrade, ambiguous old rows
and a late answer from an older writer. Retain editability of a verified old Publication. Invalidate
anchors at read time, with no delivery locks in the Destination save. Hold a channel change uncommitted
while an old replica publishes in the original channel. A timestamp that precedes the send is no proof
of the new address. Reject edits, replies and presses on the unrelated post. Run the old SQL that
rewrites a copy or chain after moving the discussion from A to B and then return to A. Reusing a number
must not confirm the old address. Verify that normal new-writer Root edits preserve a valid copy.

Check a refused send at the last Transient attempt, for both a Root and a Thread reply. Re-read a
changed address without spending the failure budget. A post that cannot be verified ends Not delivered.
Check a Fatal result against a concurrent save and assert both the lack of a deadlock and the health
of the replacement. A late failure must not replace the current reason when already Broken.
Reject HTML for a message containing firing and resolved Alerts. Check that plain fallback uses
the pinned resolved emoji only for resolved entries. Keep the Alert Group URL even with the number
and keyboard hidden. Check that the retry has no HTML and fits 4,096 UTF-16 units, including the URL.
Verify real comments in S-276.

Compare preview and C-38 for an expandable blockquote containing a bold link across two lines.
Close and reopen nested tags for each resolved line. Count only visible text. Reject other bare
attributes and malformed nesting. In `TestProfileBudgetTelegramLineURL` check that a generator URL
with `@` and `&` decodes exactly in the Root message and Thread reply, including `ProfileBody`.
Keep visible text that resembles a Mention inert.

**Failure check.** A long resolved entry shortens without losing its strike or link. A mismatched discussion target never becomes a posting address. No forum topic support is introduced.

## Open questions

None.

## Notes

- A Telegram post number is unique within one channel. The saved Destination is mutable and cannot
  identify an earlier Publication. Keep migration 0094, the delivery and press checks and the save race
  together so no reader treats an unverified number as a current address. Only the proposed numbers
  for S-287, S-288 and S-295 move one place. S-287 follows S-271 through S-283 and S-276, S-288
  follows S-287 and S-295 follows S-288 through S-291, S-290, S-302 and S-289.

- A Thread reply can have just one new Alert in a larger Alert Group. The shared renderer
  needs the common labels saved at that event to identify the added Alert in automatic mode.
  Reuse those pairs only for the single eligible row. Keep the ordinary Instance labels first
  and respect explicit selection. This also covers the path used after a new Publication.

- The delivery worker can cache a rendered reply even for a legacy queue row. Verify the original
  event separately from that private cache. A successful Line result from a real Root edit also
  settles independently of the Telegram request. Both checks need the queue state at the
  corresponding transaction boundary.

- The actual adapter, test sender, shared draft checks, post-template projection and runtime wiring
  own this path. The copy buffer lives in delivery. Correct its scoped queries and the saved-address
  checks together. Use the recorded discussion when settling a dropped Thread reply. A Destination
  save must never wait on a delivery that may itself have to mark the Destination Broken.
  Guard health transitions in the same SQL statements that write them. A comparison before the
  update would allow a stale result to win after waiting on the Destination. Migration 0094 tracks
  writes that prove the discussion because an older writer can set the same message number again.
  The existing Telegram fake already records both chats, delivers synthetic updates
  and enforces parsed HTML length and keyboard limits. Keep the existing test for an unready channel
  by naming one that has not been enabled.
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

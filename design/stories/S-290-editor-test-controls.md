---
id: S-290
title: "Manage editor tests and resume a restored tab (FE)"
capability: C-45
kind: fe
layer: L2
depends_on: [S-286, S-302, S-237]
covers: [C-45.FR-8, C-45.FR-10, C-45.FR-11, C-45.AC-8]
files_touched:
  - web/src/components/destination-form.tsx
  - web/src/components/destination-form.test.tsx
  - web/src/components/telegram-destination-fields.test.tsx
  - web/src/components/slack-destination-fields.test.tsx
  - web/src/components/bridge-destination-fields.test.tsx
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/components/message-profile-sample.tsx
  - web/src/components/message-test-panel.tsx
  - web/src/components/message-test-panel.test.tsx
  - web/src/components/message-test-target.tsx
  - web/src/components/message-test-target.test.tsx
  - web/src/components/message-test-results.tsx
  - web/src/components/message-test-results.test.tsx
  - web/src/lib/message-profiles.ts
  - web/src/lib/message-profiles.test.ts
  - web/src/lib/message-test-session.ts
  - web/src/lib/message-test-session.test.ts
  - web/src/lib/message-test-operations.ts
  - web/src/lib/message-test-operations.test.ts
  - web/src/test/fixtures/message-tests.ts
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/editor-test-fixtures.ts
  - web/e2e/editor-test-controls.spec.ts
acceptance:
  - "[C-45.FR-8, C-45.FR-10] A writer can mark or unmark any messenger Destination. A concurrent change keeps unsaved input on 412. The editor uses the current preview draft and checks readiness, the actual address and every required permission."
  - "[C-45.FR-8, C-45.AC-8] A valid restored tab shows the target, message count, remaining time and Continue or Start new. A new or duplicated tab has no automatic control over another session. An ordinary target requires a warning."
  - "[C-45.FR-10, C-45.FR-11, C-45.AC-8] Without a valid reference, matching user, permissions and unexpired session the old posts stay inaccessible. Cancellation makes no call. Unknown results show the duplicate risk and explain why cleanup may be impossible."
  - "[C-45.FR-8, C-45.FR-11] A lost answer allows an explicit repeat of the original request. Only a confirmed replacement can create another message after uncertainty. Manual cleanup reports each address, unfinished work and sends without an address separately."
verify: "make ci e2e"
operator_attention: false
issue: 1019
---

# S-290. Manage editor tests and resume a restored tab (FE)

## Scope

**IN**

- The Destination form exposes the test marker. The editor identifies the actual target and offers Send, Update, confirmed replacement and manual cleanup. Reloading the same tab continues an active session. Restoring a closed tab requires a choice.

**OUT**

- S-292 persists draft content without test references. S-291 owns the guide and documentation screenshots.
  Keep the Destination's read-only profile preview, C-16, C-38 and the C-42 step-by-step test independent,
  including their own permissions, messages, timeouts and effects on Broken. No API or delivery changes.

## Contracts

- [C-45](../prd/l2/C-45-message-previews-and-editor-tests.md) · C-45.FR-8, C-45.FR-10, C-45.FR-11, C-45.AC-8.
- [Access table](../prd/l2/C-44-message-profiles.md#access), [API conventions](../../api/README.md#check-the-target-of-an-editor-test-session),
  [G7 and G8](README.md#cross-story-verification), `destination.is_test` and `message_test.idle_timeout`.
- `getMe`, `createDestination`, `getDestination`, `listDestinations`, `updateDestination`, `previewMessageProfile`,
  `previewMessageTestTarget`, `createMessageTestSession`, `getMessageTestSession`, `createMessageTestOperation`,
  `getMessageTestOperation` and `cleanupMessageTests`. Use `MessageProfileDraft`, `MessageTestTarget`,
  `MessageTestSession`, `MessageTestOperation` and `MessageTestCleanup` from the generated client.
- Destination creation and editing, `/message-profiles/{profile_id}` and `/routes/{route_id}/message-layout`.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. On the S-302 base check the generated calls and record the current Admin and Viewer paths. Use
   `interactive-message-preview.spec.ts`, the Destination form tests and the independent C-38 and C-42 tests.
2. Add **Test destination** to the shared form values, dirty and version comparisons, creation and update
   for Mattermost, Telegram, Slack and Bridge. Default to false and send explicit false to clear the mark.
   Omit the control and field for an Outgoing webhook. Verify `destinations:write`, read-only display, each
   request body and a concurrent mark change with a clean and a dirty form, including If-Match and 412.
   Identify marked choices and allow filtering in the editor's versioned Destination picker.
3. Gate the panel on an affirmative `Me.message_tests_ready` for the signed-in User. Test omission, false,
   read failure even with cached data, 501 and loss of readiness with an active session. Require
   `destinations:test`, `destinations:read`, `templates:preview` and all applicable profile, Route, Link rule
   and sample reads together. Exercise loss of each, including `alerts:read` and `alert-groups:read`
   separately for a real Alert Group and `stored-snapshots:read` for a Stored Snapshot. The marker
   grants no access. Check the actual target explicitly. Show the name, Connection, team or workspace,
   chat and linked discussion before requesting `acknowledge_ordinary` for an ordinary Destination.
   Discard consent on a changed selection, proof, address, capability, actor or revision. Test late reads,
   refusals and a changed Connection with the same Destination ID. Opening a session sends nothing.
4. Keep the opaque `MS` reference and `editor_id` separate from the draft. Require exclusive control by
   the tab independently of copied `sessionStorage`. Test simultaneous opens, a duplicate with copied state,
   a new tab, missing storage, same-tab reload, restoration after closing and ambiguous restoration.
   Verify the active reference with a fresh session GET before showing previous data or enabling actions.
   The server rechecks Organization, User, editor, target, sources, permissions and expiry. A verified
   reload continues. A new tab or duplicate starts separately. A verified restoration shows the Destination,
   `known_message_count`, remaining time and **Continue** or **Start new** first. Never grant automatic
   control on ambiguity. Require a direct reload of this editor document for automatic continuation.
   Test leaving the editor by full navigation, duplicating the catalogue, reloading the copy and returning
   through a client-side link. Repeat with a Route's Layout and profile editor sharing one path.
   Reloading Layout then opening the editor requires a choice. Directly reloading the editor with
   `?profile=true` continues its own session. Start new leaves old messages untouched. Check a User
   switch, lost rights, failed reads and late results. A delayed or retried GET must preserve any newer
   Destination, channel and Timeline selection. Show the checked session separately until the User
   selects its target again.
5. Use only the successful current `preview.request` with the selected Destination and ETag. Test changed
   input during a check, A to B to A, invalid JSON, stale parents and a late result. Keep C-38's
   `profile-test` selector and original request separate. For a Thread reply require a confirmed current
   Root message, explicit source and `slot` equal to `draft.simulation.event`. Offer the root first if missing.
   Test independent event revisions, edits and a replacement root with empty reply slots.
   Keep the exact request and key for the operation. After a lost answer read the session and check the
   operation when its ID is known. Allow only an explicit identical repeat. Never queue or replay writes on
   reload, focus or reconnect. Test accepted, started, succeeded, failed and unknown outcomes. Even revision
   zero cannot authorize create after an unknown send. Allow an unsupported edit to obtain the server's
   refusal. Offer **Send new** or **Cancel** only with `replacement_available`. Require the same draft,
   slot, generation and revision, the previous `MT` in `replaces_operation_id`, a fresh key and explicit
   `acknowledge_duplicate`. Invalidate confirmation on change. Check zero calls on cancellation, including
   two simultaneous replacement offers with distinct keyboard-accessible names in both languages.
   Only the tab that holds the lock may retain bounded recovery metadata with its session reference.
   Store opaque keys and IDs, slot, intent, revisions and a fingerprint for matching the exact request.
   Never store the body, source values, sample content or confirmations. After a fresh GET and matching
   preview allow an explicit repeat or a newly confirmed replacement. Exercise reload after an unsupported
   edit, an unknown send and an interrupted request. Changed input and restoration alone issue no writes.
6. Read the session for each new cleanup decision. Confirm its `cleanup_revision` with a fresh key.
   Lose the browser response to a successful Bridge publication and reload with a different sample.
   Allow manual cleanup of confirmed addresses without the original preview. Require a fresh decision,
   never replay publication, and keep new cleanup blocked while a send or cleanup is accepted or started.
   After a lost answer read again and allow an explicit repeat with the original revision and key.
   Recheck after 409 or 403, including a subsequent grant of source access. If the request was already
   accepted, allow only an explicit repeat with its original key and revision, even after reload or
   arrival of a Telegram copy. A conflict before acceptance requires a new decision and a fresh key.
   Test an empty selection, a late Telegram copy, a concurrent
   edit, an interrupted cleanup and loss of source access after an uncertain edit. Check `cleanup.items`
   by generation, slot, revision and discussion copy, including earlier messages. Use `current` and the
   address state before offering an edit or reply. Send history survives removal. Display every outcome,
   `remaining_count` and `unlocated_count` separately. Verify only a newly confirmed `removed` result
   renews activity during cleanup. Check partial progress and a fresh request for unfinished work.
7. Prove the successful and refused paths in `web/e2e/editor-test-controls.spec.ts` as below.
   Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.

Use isolated test data and local fakes only. Check **Test destination** and **Тестовое место доставки**
as a writer and a reader. Compare the warning with the actual addresses and verify no send before consent.
Exercise the profile and Route editors. Compare the preview draft with the request. Send a Root message
and a Reminder, reload and update both at their original addresses. Duplicate the tab while the original
remains active. Close and restore a tab and exercise **Continue** and **Start new** separately. Capture
the restored choice and Bridge without Layout. Use distinct keyboard-accessible names for each action.

Use two running processes on the same test database for recovery. Observe a request through one process
and read its state through the other. Lose a browser response and a messenger response separately.
Check the original key and request on explicit repeat and count actual fake requests. For an unknown send
show the duplicate and cleanup warning. Cancel, then confirm a replacement and require exactly one extra
create. Check the live Mattermost root stays in place, Telegram publication and discussion copy remain
distinct, Slack replies stay in their Thread and Bridge reports `removed_or_absent` on 204. Exercise
Bridge without reply editing. Verify remaining messages, unchanged Broken and no effect on real Alert
Groups or other tests. Advance the development clock to four idle hours and verify access ends without
external removal.

**Failure check.** Without a valid reference, matching user, permissions and unexpired session the old posts stay inaccessible. Cancellation makes no call. Unknown results show the duplicate risk and explain why cleanup may be impossible.

## Open questions

None.

## Notes

- Both Destination routes already pass the common form input to the generated operations. The edit page
  uses the form's settings comparison. The four request assertions live in the form test and
  the Telegram, Slack and Bridge field tests. The profile and Route editors share the sample picker,
  the current preview and the shell's profile read. Keep readiness independent of `message_profiles_ready`.
- Separate tab ownership from operation and cleanup decisions so their failure cases can be tested with
  shared fixtures. Isolate the second process in the editor Playwright fixture. `E2E_REPLICAS=2` applies
  to the Go suite only. Keep test messages distinct from the visual editor's existing fake request counts.
- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): manage editor tests and resume a restored tab`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-45.FR-8 | full | — |
| C-45.FR-10 | partial | S-284, S-285, S-286, S-288, S-289 |
| C-45.FR-11 | partial | S-287, S-288, S-289, S-302 |
| C-45.AC-8 | full | — |

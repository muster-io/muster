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
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/components/message-test-panel.tsx
  - web/src/components/message-test-panel.test.tsx
  - web/src/components/message-test-results.tsx
  - web/src/components/message-test-results.test.tsx
  - web/src/lib/message-test-session.ts
  - web/src/lib/message-test-session.test.ts
  - web/src/routes/destinations.$destinationId.tsx
  - web/src/routes/destinations.new.tsx
  - web/src/components/message-test-target.tsx
  - web/src/components/message-test-target.test.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/editor-test-controls.spec.ts
acceptance:
  - "[C-45.FR-8, C-45.AC-8] A valid restored tab shows the target, message count, remaining time and Continue or Start new. A new or duplicated tab has no automatic control over another session. An ordinary target requires a warning."
  - "[C-45.FR-10, C-45.FR-11, C-45.AC-8] Without a valid reference, matching user, permissions and unexpired session the old posts stay inaccessible. Cancellation makes no call. Unknown results show the duplicate risk and explain why cleanup may be impossible."
verify: "make ci e2e"
operator_attention: false
issue: null
---

# S-290. Manage editor tests and resume a restored tab (FE)

## Scope

**IN**

- The Destination form exposes the test marker. The editor identifies the actual target and offers Send, Update, confirmed replacement and manual cleanup. Reloading the same tab continues an active session. Restoring a closed tab requires a choice.

**OUT**

- S-292 persists draft content without test references. Full lifecycle simulation remains in C-42.

## Contracts

- [C-45](../prd/l2/C-45-message-previews-and-editor-tests.md) · C-45.FR-8, C-45.FR-10, C-45.FR-11, C-45.AC-8.
- `updateDestination`, `previewMessageTestTarget`, `getMessageTestSession`, `createMessageTestSession`, `createMessageTestOperation`, `getMessageTestOperation`, `cleanupMessageTests`.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Implement the Destination checkbox and a session reference separate from drafts. Test reload, restore, browser ambiguity, revoked rights and simultaneous tabs. Require a new confirmation when the address or content of a replacement changes.
3. Prove the successful and refused or degraded cases in `web/e2e/editor-test-controls.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.

Mark a Destination as Test destination. Send one root and a Reminder, reload and update both. Duplicate the tab, restore a closed tab and exercise both choices. Simulate an unknown result and cancel Send new. Verify status and cleanup results on the small screen.

**Failure check.** Without a valid reference, matching user, permissions and unexpired session the old posts stay inaccessible. Cancellation makes no call. Unknown results show the duplicate risk and explain why cleanup may be impossible.

## Open questions

None.

## Notes

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): manage editor tests and resume a restored tab`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-45.FR-8 | full | — |
| C-45.FR-10 | partial | S-284, S-285, S-286, S-288, S-289 |
| C-45.FR-11 | partial | S-287, S-288, S-289, S-302 |
| C-45.AC-8 | full | — |

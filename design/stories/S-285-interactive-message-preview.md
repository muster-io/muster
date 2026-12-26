---
id: S-285
title: "Control the preview source, mode and selected event (FE)"
capability: C-45
kind: fe
layer: L2
depends_on: [S-284, S-218]
covers: [C-45.FR-2, C-45.FR-10, C-45.AC-2]
files_touched:
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/components/message-profile-preview.tsx
  - web/src/components/message-profile-preview.test.tsx
  - web/src/components/message-profile-sample.tsx
  - web/src/components/message-profile-test.tsx
  - web/src/components/message-thread-sample.tsx
  - web/src/components/message-preview-controls.tsx
  - web/src/components/destination-profile-preview.tsx
  - web/src/routes/destinations.$destinationId.tsx
  - web/src/lib/message-profile-requests.ts
  - web/src/lib/message-profile-validation.ts
  - web/src/lib/message-profile-validation.test.ts
  - web/src/lib/message-preview.ts
  - web/src/lib/message-preview.test.ts
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/interactive-message-preview.spec.ts
  - web/e2e/visual-message-profile-fixtures.ts
acceptance:
  - "[C-45.FR-2, C-45.AC-2] Changing status and source rapidly displays the latest result. Collapsing the root leaves the chosen Thread event visible. Switching the target preserves the draft and updates the displayed source of inherited settings."
  - "[C-45.FR-10, C-45.AC-2] Invalid JSON identifies the field. An expired real example cannot leave another user's result on screen. Changing an input during a request invalidates even a late successful response."
verify: "make ci e2e"
operator_attention: false
issue: 1014
---

# S-285. Control the preview source, mode and selected event (FE)

## Scope

**IN**

- The profile editor starts in Profile only. Route and Destination contexts start in Effective on Route. A user can change the simulated data and inspect one reply alongside the collapsible root, including removed blocks and their reasons.

**OUT**

- S-286 supplies technical views. S-290 supplies explicit editor test actions.

## Contracts

- [C-45](../prd/l2/C-45-message-previews-and-editor-tests.md) · C-45.FR-2, C-45.FR-10, C-45.AC-2.
- `previewMessageProfile`, `MessagePreviewSource`, `PreviewSimulation`, `/message-profiles/{profile_id}`, `/routes/{route_id}/message-layout` and `/destinations/{destination_id}`.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Keep the save target and draft independent of the preview context. On a Destination, choose an
   explicit Route among its references and resolve its assigned profile. Apply the C-44 read and preview
   rights independently of the old test. Keep the original sample, Timeline and C-38 send on their own
   input path. Never send a simulation through that path. Test edits in Route and Route channel
   layers in Profile only. Resolve a refused field against the submitted PUT even if preview mode
   changed in the meantime. Check Thread focus and blocked resubmission with and without preview
   when the PUT inherits Alerts from an unchanged Route layer. Verify that a refreshed Route still
   includes the Destination. Pause on failed reads without losing same-user input on a transient error.
3. Offer the four built-ins, an Alert Group from any Route and unsaved Alertmanager JSON. Check field
   errors, status, UTC times, counts, resolved positions and one supported event. Hide the previous
   result on every revision, including A to B to A, user, access and target changes. Exercise late
   success and refusal, retention, both budgets, discarded blocks and the independent reply in browser
   component tests and test the request builder with the generated schemas.
4. Prove the successful and refused or degraded cases in `web/e2e/interactive-message-preview.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.

Open Profile only, select Mixed statuses, switch to Effective on Route and choose a real Alert Group from another Route. Collapse Root message and select Reminder. Check the reply text itself in the 360 px viewport in both languages. Paste malformed JSON and verify the inline error and that no send occurs.

**Failure check.** Invalid JSON identifies the field. An expired real example cannot leave another user's result on screen. Changing an input during a request invalidates even a late successful response.

## Open questions

None.

## Notes

- The existing editor owns draft requests, parent checks and sending. Test those paths in the mounted
  editor. Share the generated schema and controls with a separate read-only Destination panel because the
  C-16 panel is mounted only for a user with test permission and handles its own samples. Reuse the Thread labels and keep transient input outside the saved layers.
  The original S-218 editor and the catalogue were checked with the visual editor and viewer Playwright
  scenarios at both widths in English and Russian and the read-only editor component tests.
- The request helper sends sparse Route sections. Read the rejected field from the submitted layer
  and resolve its inherited Alerts settings against the pinned document and unchanged Route layer.
  Profile only omits local layers. Cover omitted and explicitly cleared sections separately in the
  validator tests because only omission preserves the saved settings.
- Reuse the visual editor configuration before its first delivery. The visual editor checks the
  exact number of posts containing its own marker across the shared fake messengers. The interactive
  preview needs only a real Alert Group from the other Route, using the registered receiver.
- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): control the preview source, mode and selected event`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-45.FR-2 | full | — |
| C-45.FR-10 | partial | S-284, S-286, S-288, S-289, S-290 |
| C-45.AC-2 | full | — |

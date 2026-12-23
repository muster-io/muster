---
id: S-285
title: "Control the preview source, mode and selected event (FE)"
capability: C-45
kind: fe
layer: L2
depends_on: [S-284, S-218]
covers: [C-45.FR-2, C-45.FR-10, C-45.AC-2]
files_touched:
  - web/src/components/message-profile-preview.tsx
  - web/src/components/message-profile-preview.test.tsx
  - web/src/components/message-preview-controls.tsx
  - web/src/components/message-preview-controls.test.tsx
  - web/src/components/message-preview-source.tsx
  - web/src/components/message-preview-source.test.tsx
  - web/src/components/message-preview-event.tsx
  - web/src/components/message-preview-event.test.tsx
  - web/src/lib/message-profile-state.ts
  - web/src/lib/message-profile-state.test.ts
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/interactive-message-preview.spec.ts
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
- `previewMessageProfile`, `MessagePreviewSource`, `PreviewSimulation`, `/message-profiles/{profile_id}`, `/routes/{route_id}/message-layout`.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Expose source, mode, status, count and time controls with conditional validation. Test outstanding requests, unavailable data and conditional limits without creating a saved example.
3. Prove the successful and refused or degraded cases in `web/e2e/interactive-message-preview.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.

Open Profile only, select Mixed statuses, switch to Effective on Route and choose a real Alert Group from another Route. Collapse Root message and select Reminder. Paste malformed JSON and verify the inline error and that no send occurs.

**Failure check.** Invalid JSON identifies the field. An expired real example cannot leave another user's result on screen. Changing an input during a request invalidates even a late successful response.

## Open questions

None.

## Notes

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): control the preview source, mode and selected event`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-45.FR-2 | full | — |
| C-45.FR-10 | partial | S-284, S-286, S-288, S-289, S-290 |
| C-45.AC-2 | full | — |

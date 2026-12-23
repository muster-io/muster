---
id: S-280
title: "Override channel and Route structure and transfer templates (FE)"
capability: C-44
kind: fe
layer: L2
depends_on: [S-278]
covers: [C-44.FR-26, C-44.FR-35, C-44.AC-26, C-12.FR-2]
files_touched:
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/components/message-profile-overrides.tsx
  - web/src/components/message-profile-overrides.test.tsx
  - web/src/components/message-thread-style.tsx
  - web/src/components/message-thread-style.test.tsx
  - web/src/components/message-template-transfer.tsx
  - web/src/components/message-template-transfer.test.tsx
  - web/src/components/route-form.tsx
  - web/src/components/route-form.test.tsx
  - web/src/lib/message-profile-state.ts
  - web/src/lib/message-profile-state.test.ts
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/profile-channel-and-route-overrides.spec.ts
acceptance:
  - "[C-44.FR-26, C-44.AC-26] An added parent block appears after the nearest retained predecessor even when its neighbours are reversed. A Telegram limit of 7 resets to 20 and then 5. Other channels and existing local order are unchanged."
  - "[C-44.FR-35, C-44.AC-26] Cancelling a transfer leaves old templates active. Local changes on deleted blocks require impact confirmation. A conflicting save retains the open draft."
verify: "make ci e2e"
operator_attention: false
issue: 1009
---

# S-280. Override channel and Route structure and transfer templates (FE)

## Scope

**IN**

- Users add, hide and reorder blocks independently by channel and Route, inspect each source, reset a single parameter, and choose inherited or separate Thread formatting. Template transfer begins in a draft and shows both results before save.

**OUT**

- S-281 confirms losses. S-293 handles three-way conflict resolution.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-26, C-44.FR-35, C-44.AC-26.
- `getRoute`, `updateRoute`, `previewMessageProfile`, `MessageProfileDraft`, `ProfileOverride`, `/routes/{route_id}/message-layout`.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Implement explicit reset independently from false and empty values. Test missing anchors, reverse order, repeated block kinds and per-Thread overrides. Transfer Root message, Alert line and Ack Timeout separately and compare rendered drafts.
3. Prove the successful and refused or degraded cases in `web/e2e/profile-channel-and-route-overrides.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.

Open a Route, switch to Telegram and override a limit. Inspect Source before and after each Reset. Add a parent annotation block between reversed neighbours. Compare Mattermost and Telegram, then cancel Transfer template and reload.

**Failure check.** Cancelling a transfer leaves old templates active. Local changes on deleted blocks require impact confirmation. A conflicting save retains the open draft.

## Open questions

None.

## Notes

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): override channel and Route structure and transfer templates`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-26 | full | — |
| C-44.FR-35 | partial | S-259, S-261, S-277, S-281, S-282 |
| C-44.AC-26 | full | — |
| C-12.FR-2 | partial | S-266 |

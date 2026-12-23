---
id: S-278
title: "Edit structure beside a live Message profile preview (FE)"
capability: C-44
kind: fe
layer: L2
depends_on: [S-276, S-277, S-218]
covers: [C-44.FR-24, C-44.FR-30, C-44.FR-34, C-44.AC-24]
files_touched:
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/components/message-block-tree.tsx
  - web/src/components/message-block-tree.test.tsx
  - web/src/components/message-profile-preview.tsx
  - web/src/components/message-profile-preview.test.tsx
  - web/src/components/message-layout-editor.tsx
  - web/src/components/message-layout-editor.test.tsx
  - web/src/routes/message-profiles.$profileId.tsx
  - web/src/routes/routes.$routeId_.message-layout.tsx
  - web/src/lib/message-profile-state.ts
  - web/src/lib/message-profile-state.test.ts
  - web/e2e/route-message-layout-preview.spec.ts
  - web/src/components/route-policy-message.tsx
  - web/src/components/route-policy-message.test.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/visual-message-profile-editor.spec.ts
acceptance:
  - "[C-44.FR-24, C-44.AC-24] Moving a block with the keyboard or pointer changes the unsaved preview. A draft with two label blocks, a channel override, a Route difference and an Alert line can be previewed and tested on all four channels before saving."
  - "[C-44.FR-30, C-44.FR-34, C-44.AC-24] A slow response for an older draft never replaces a later preview. If-Match failure retains input. Viewing a draft never sends or saves it. A test requires the appropriate permissions."
verify: "make ci e2e"
operator_attention: false
issue: 1007
---

# S-278. Edit structure beside a live Message profile preview (FE)

## Scope

**IN**

- The same three-panel editor opens from a Message profile and from a Route. Selecting a block highlights its rendered portion in either direction. Small screens switch panels while keeping selection and scroll. Existing Route links remain valid.

**OUT**

- S-279 and S-280 add all parameter controls. S-284 adds advanced sources. S-292 persists local drafts.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-24, C-44.FR-30, C-44.FR-34, C-44.AC-24.
- `previewMessageProfile`, `testDestination`, `getRoute`, `updateRoute`, `/message-profiles/{profile_id}`, `/routes/{route_id}/message-layout`.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Share the document state and selection by ID. Test stale requests, focus restoration, inherited source hints, diagnostics and the legacy entry point. Verify C-38 test results against the current draft revision.
3. Prove the successful and refused or degraded cases in `web/e2e/route-message-layout-preview.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.

Open Message profiles → Operations. Select Common Labels from the preview and verify Properties highlights its source. Move it before Alerts, switch to the Route view and send a marked C-38 test. Reload before saving, then save an equivalent edit and reopen.

**Failure check.** A slow response for an older draft never replaces a later preview. If-Match failure retains input. Viewing a draft never sends or saves it. A test requires the appropriate permissions.

## Open questions

None.

## Notes

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): edit structure beside a live Message profile preview`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-24 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-259, S-260, S-261, S-270, S-271, S-272, S-273, S-277, S-281 |
| C-44.FR-34 | partial | S-270, S-271, S-272, S-273, S-274, S-275, S-276 |
| C-44.AC-24 | full | — |

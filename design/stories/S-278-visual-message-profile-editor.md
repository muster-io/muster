---
id: S-278
title: "Edit structure beside a live Message profile preview (FE)"
capability: C-44
kind: fe
layer: L2
depends_on: [S-276, S-277, S-218]
covers: [C-44.FR-24, C-44.FR-30, C-44.FR-34, C-44.AC-24]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/api/messageprofiles.go
  - internal/api/messageprofiles_test.go
  - internal/api/destinations_test.go
  - web/src/components/message-profile-list.tsx
  - web/src/components/message-profile-list.test.tsx
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/components/message-block-tree.tsx
  - web/src/components/message-block-tree.test.tsx
  - web/src/components/message-block-properties.tsx
  - web/src/components/message-profile-preview.tsx
  - web/src/components/message-profile-preview.test.tsx
  - web/src/components/message-profile-markup.tsx
  - web/src/components/message-profile-sample.tsx
  - web/src/components/message-profile-test.tsx
  - web/src/routes/message-profiles.$profileId.tsx
  - web/src/routes/routes.$routeId_.message-layout.tsx
  - web/src/lib/message-profiles.ts
  - web/src/lib/message-profile-state.ts
  - web/src/lib/message-profile-state.test.ts
  - web/src/lib/message-profile-requests.ts
  - web/src/test/fixtures/message-profiles.ts
  - web/src/components/message-layout-fields.test.tsx
  - web/e2e/route-message-layout.spec.ts
  - web/e2e/route-message-layout-preview.spec.ts
  - web/src/components/route-form.tsx
  - web/src/components/route-policy-message.tsx
  - web/src/components/route-policy-message.test.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/visual-message-profile-editor.spec.ts
  - web/e2e/visual-message-profile-fixtures.ts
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
- `getMe`, `listMessageProfiles`, `getMessageProfile`, `updateMessageProfile`, `listRoutes`, `getRoute`, `updateRoute`, `listAlertGroups`, `listDestinations`, `getDestination`, `previewMessageProfile`, `testDestination`, `/message-profiles/{profile_id}`, `/routes/{route_id}/message-layout`.
- The original Route address keeps C-38. Open the same address with `?profile=true` from the Route or its layout to edit the local order. On the catalogue page preview an assigned Route without changing where the profile order saves. Both views identify the edited layer and the layers of the effective preview.
- A Destination can change channel after the browser's last read without changing the Route ETag. Add optional `destination_etag` to `MessageProfileDraft`. The editor sends it for both preview and test. Check it against the resolved Destination before rendering and keep the existing checks before dispatch. Older requests that omit the field remain valid.
- Use `Me.message_profiles_ready` plus each applicable Permission. Resolve a null assignment from the catalogue default. An omitted Route presentation is unavailable. A Route ID supplies context and a validator only. Send the document, both applicable ETags, existing sparse layers, and the same sample, channel, language and Destination for preview and test. A test sends only `profile_draft` for a Root message without event fields.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Share the document state and selection by ID. Test stale requests, focus restoration, inherited source hints, diagnostics and the legacy entry point. Verify C-38 test results against the current draft revision.
3. Prove the successful and refused or degraded cases in `web/e2e/visual-message-profile-editor.spec.ts` and keep the C-38 checks in `web/e2e/route-message-layout-preview.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at 1280 px and 360 px. Check focus, three independent scrolling areas, preserved selection and scroll after switching panels, visible result text and no horizontal page scroll. Capture both widths in both languages.

1. Before edits verify the generated operations and run `route-message-layout-preview.spec.ts` on the starting binary for Admin, Viewer, Responder, all four channels, Russian at both widths and expired details. Verify the catalogue baseline as well.
2. Create a profile through the API with two Labels blocks, Common Labels initially after Alerts, an Alert line and a channel difference. Create an assigned Route with a local difference and a Destination on each fake. Open the profile from the catalogue. Select Common Labels in the preview and inspect its source. Select the other Labels occurrence in Structure. Move by keyboard and pointer and check the new preview order before saving.
3. Select the Route as preview context. Verify both stored ETags, the untouched sparse differences and the order in the preview request. Check the same Root draft in a marked Destination test on Mattermost, Telegram, Slack and Bridge. Inspect all four fakes. Read the unchanged Route and profile before saving. Reload to discard the edit, repeat and save the equivalent change, reopen, and compare the four results with the saved version. Check the separate local order through the Route link. Clean up fixtures and restore changed defaults.
4. Exercise the unchanged C-38 link and tests, including `route-message-layout.spec.ts` and `phone-width.spec.ts`. Keep the Message layout link used by the Routes and templates screenshot guide. Compare an older delayed response with the current result, and discard a test outcome after another edit.
5. Reuse the Compact delivery checks from [S-276](S-276-activate-message-profile-delivery.md) in `route-message-layout.spec.ts`. Update only the English and Russian fields hint assertions to explain both the block order in a Message profile and the attachment grid. Run `TestRouteMessageLayoutRender` on its existing `legacyLayouts` fixture to verify the original field grid, order, limits and Quiet edits before activation.
6. With a different order in a channel or the preview Route, compare the visible editable order, keyboard and pointer moves, preview and PUT. Keep channel-only IDs out of the common order. A move followed by an independent reset on a clean inheritor leaves nothing to save. Check literal Custom text, quoted labels, underscores and resolved lines beside firing ones in all four formats. Open both save targets with unbroken 90-character names at 360 px in both languages.
7. Set the query client's online manager offline before clicking each action, change the sample or leave the editor, then reconnect. No discarded test or save may be queued for reconnect. Check that a fresh click online sends once.
8. With and without a Route, change the chosen Destination's name and channel in a second session while its ID and the Route ETag stay the same. Recheck the selected Destination ETag immediately before a test. A changed Destination clears the choice, preview and result. Check that the fake receives nothing until a new choice, preview and explicit send.
9. Check Telegram expandable quotes with nested bold and inert links on two struck lines. In Mattermost and Bridge distinguish underscore emphasis from literal and escaped underscores. Check the accessible descriptions of four Custom text occurrences in both languages.

**Failure checks.** Viewing never sends or saves. Separate profile, Route, preview, sample, Link rule and Destination permissions. Exercise absent readiness, absent presentation and unsupported operations. Keep the draft on a failed write or stale parent, including a second session changing the Organization default without changing the old profile or the inheriting Route ETag. Recheck parents before testing and saving. Never automatically replay a write or confirm dependent effects.

## Open questions

None.

## Notes

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Catalogue links and Route search state keep the old layout available without mounting two editors. The existing C-38 component stays intact. The shared draft helpers separate the order being edited from effective sections, the sample, read permissions and parent checks. Properties show effective values and sources. The sample and test controls use separate components because a preview never dispatches a test.
- The Route form knows whether the saved read includes a presentation. Pass that availability to both instances of the Message section so an omitted field never becomes a link to an inferred default.
- Use isolated live fixtures and the existing fake APIs. The built-in Detailed order can already put Common Labels before Alerts. Start with the reverse order so a move has a visible effect. Parameter and channel editing follow in S-279 and S-280. Impact confirmation belongs to S-281.
- The original C-38 screen serves both generations of messages. A new Compact Root message puts Mattermost fields in its ordered text and links the count of remaining firing Alerts. Its attachment grid is empty. Keep the pre-activation grid assertions in the live Go fixture and describe both renderers in the existing fields hint. Legacy writes still update the original open Alert Group, while changes in the profile editor apply to future Alert Groups.
- Structure shows the order being edited. Preview and Properties include later overrides. Keep noneditable occurrences selectable, separately from the common order. A small renderer for the four messenger formats preserves emphasis, escaped values and strikethrough without activating links or inserting user HTML inside a block button.
- Suggested commit — `feat(web): edit structure beside a live Message profile preview`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-24 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-259, S-260, S-261, S-270, S-271, S-272, S-273, S-277, S-281 |
| C-44.FR-34 | partial | S-270, S-271, S-272, S-273, S-274, S-275, S-276 |
| C-44.AC-24 | full | — |

---
id: S-280
title: "Override channel and Route structure and transfer templates (FE)"
capability: C-44
kind: fe
layer: L2
depends_on: [S-278, S-279]
covers: [C-44.FR-26, C-44.FR-35, C-44.AC-26, C-12.FR-2]
files_touched:
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/components/message-block-actions.tsx
  - web/src/components/message-block-controls.tsx
  - web/src/components/message-block-properties.tsx
  - web/src/components/message-alert-options.tsx
  - web/src/components/message-profile-sample.tsx
  - web/src/components/message-profile-preview.tsx
  - web/src/components/message-profile-preview.test.tsx
  - web/src/components/message-profile-test.tsx
  - web/src/components/message-profile-overrides.tsx
  - web/src/components/message-profile-overrides.test.tsx
  - web/src/components/message-thread-style.tsx
  - web/src/components/message-thread-style.test.tsx
  - web/src/components/message-thread-sample.tsx
  - web/src/components/message-template-transfer.tsx
  - web/src/components/message-template-transfer.test.tsx
  - web/src/components/message-template-comparison.tsx
  - web/src/lib/message-profile-requests.ts
  - web/src/lib/message-profile-state.ts
  - web/src/lib/message-profile-state.test.ts
  - web/src/lib/message-profile-layers.ts
  - web/src/lib/message-profile-validation.ts
  - web/src/lib/message-profile-validation.test.ts
  - web/src/lib/message-template-transfer.ts
  - web/src/lib/message-template-transfer.test.ts
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/profile-override-fixtures.ts
  - web/e2e/profile-channel-and-route-overrides.spec.ts
  - web/e2e/message-template-transfer.spec.ts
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
- [C-12](../prd/l1/C-12-messages.md) · C-12.FR-2. Preserve the system heading, links, notices, service and buttons when transferring a Root body.
- `getRoute`, `updateRoute`, `getMessageProfile`, `createMessageProfile`, `updateMessageProfile`, `previewTemplate`, `previewMessageProfile`, `getAlertGroupTimeline`, `testDestination`, `MessageProfileDraft`, `ProfileOverride`, `/message-profiles/{profile_id}`, `/routes/{route_id}/message-layout?profile=true`.
- Select a common or channel layer explicitly. Preserve unedited differences and resets and compare both parent revisions and the current assignment. Thread settings inherit Alert rows independently of their visibility. Thread placement and link visibility inherit Links independently, with rule selection always on Links.
- Transfer a saved Route template through a comparison draft. A separate editable profile protects shared profiles, built-ins and document-only settings. Keep any required assignment confirmation separate. Check the saved target and assignment again before the explicit action that disables just the selected Route template.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Implement explicit reset independently from false and empty values. Test missing anchors, reverse order, repeated block kinds and per-Thread overrides. Transfer Root message, Alert line and Ack Timeout separately and compare rendered drafts.
3. Prove the successful and refused or degraded cases in `web/e2e/profile-channel-and-route-overrides.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

1. Use the visual editor and block properties baselines on the starting binary. Verify read and write permissions and preview, test, Timeline and template operations. Use both editor pages in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.
2. Test additions, hiding, movement and reset by occurrence ID in each layer. Include missing anchors, repeated kinds, explicit false, empty lists, equal pins and a channel change while editing. In Playwright set Detailed's 10 to 5 for Telegram, then 20 on the Route and 7 on its Telegram layer. Reset to 20 and 5 and verify the sources and saved sparse layers. Insert a parent annotation after a block whose neighbours were reversed locally. Compare both channels and reload.
3. Check Thread inheritance, separate formatting and reset, including placement shared, beside_alert and label, and explicit links_enabled false. Inspect Alerts added and Ack Timeout output. Offer only supported events and only matching Timeline entries for the selected group and event. Check the independent republication pointer. Verify no event fields reach Destination tests. Test a reader without preview permission, revoked access, delayed responses, a changed default and a 412 with retained input.
4. Compare the original Root, Line and Ack Timeout separately with the candidate, using the same sample, channel and language for both previews. Verify body and system frame, Alerts settings and document-level notice. Cancel before saving and reload. Check Compact, shared profiles, a Route with differences, confirmation required, a conflict and a partial save. Verify actual saved state and continuation after reopening, preserving unrelated slots and Routes. Deliver a fresh Alert Group by webhook and advance the development clock through Ack Timeout. Inspect the fake messenger. Clean up isolated fixtures.
5. Delay a version check during assignment and again before disabling a locally transferred template. Refresh the target or parent and verify that the old response cannot authorize a write. Keep a channel-only Line visible through Root transfer and an explicitly hidden Line hidden. Compare the Mattermost Ack Timeout preview with the Runbook in the delivered reply, switch Thread links off and on, and verify that each preview format displays the link once. For Bridge, check the editor and template comparison with and without a Destination. Expect the Runbook once with links enabled and never with them disabled.

**Failure check.** Cancelling a transfer leaves old templates active. Local changes on deleted blocks require impact confirmation. A conflicting save retains the open draft.

## Open questions

None.

## Notes

- The block properties panel and Alerts options both hide settings. Keep a focused sort key visible until focus leaves the field, even when the first character clears the error. Follow the source of the sort order in the layer being checked, including when a Route selected for preview overrides it in the Thread.
- S-279 supplies the shared option controls, provenance and validation. Reuse its editor and the existing Route link to keep one draft and avoid resubmitting the whole Route form. The layer helpers handle ordering and sparse writes. The sample and preview components distinguish Thread requests from Root tests. Separate the comparison and transfer helpers and live fixtures because creating, assigning and disabling a slot have independent results and versions.
- Cover the rendered preview directly because Mattermost and Bridge without a Destination supply extra Ack Timeout links in a separate section. A native Bridge payload already includes those links in the output.
- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): override channel and Route structure and transfer templates`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-26 | full | — |
| C-44.FR-35 | partial | S-259, S-261, S-277, S-281, S-282 |
| C-44.AC-26 | full | — |
| C-12.FR-2 | partial | S-266 |

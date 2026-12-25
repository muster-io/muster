---
id: S-279
title: "Configure block content, order, visibility and shortening (FE)"
capability: C-44
kind: fe
layer: L2
depends_on: [S-278]
covers: [C-44.FR-25, C-44.FR-33, C-44.AC-25]
files_touched:
  - internal/messageprofiles/templates.go
  - internal/messageprofiles/templates_test.go
  - web/src/components/message-block-properties.tsx
  - web/src/components/message-block-properties.test.tsx
  - web/src/components/message-block-controls.tsx
  - web/src/components/message-block-fields.tsx
  - web/src/components/message-block-actions.tsx
  - web/src/components/message-label-options.tsx
  - web/src/components/message-label-options.test.tsx
  - web/src/components/message-alert-options.tsx
  - web/src/components/message-alert-options.test.tsx
  - web/src/components/message-link-options.tsx
  - web/src/components/message-link-options.test.tsx
  - web/src/components/message-heading-options.tsx
  - web/src/components/message-heading-options.test.tsx
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/components/message-profile-preview.tsx
  - web/src/components/message-profile-preview.test.tsx
  - web/src/test/fixtures/message-blocks.tsx
  - web/src/lib/message-profiles.ts
  - web/src/lib/message-profile-state.ts
  - web/src/lib/message-profile-state.test.ts
  - web/src/lib/message-profile-validation.ts
  - web/src/lib/message-profile-validation.test.ts
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/message-block-properties.spec.ts
  - web/e2e/message-block-fixtures.ts
acceptance:
  - "[C-44.FR-25, C-44.AC-25] The example with two RabbitMQ Alerts shows Group Labels and Common Labels once, every differing pair per Alert and every resolved line struck. The visible link and emoji occur once."
  - "[C-44.FR-33, C-44.AC-25] An incompatible compact format reports the responsible field before save. Switching to the detailed format preserves selected labels. Disabling buttons does not change the Destination set."
verify: "make ci e2e"
operator_attention: false
issue: 1008
---

# S-279. Configure block content, order, visibility and shortening (FE)

## Scope

**IN**

- Each block exposes only applicable controls. A user can build Detailed without templates or set a separate heading template, independent Summary and Description, repeatable labels and annotations, list format, link placement, service fields and buttons.
- Apply the existing single-line check for format B to an omitted format in the server's Line template dry run. Keep the stored setting absent.

**OUT**

- S-280 owns channel and Route structure, the Thread editor and template transfer. S-281 owns dependent deletion confirmation.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-25, C-44.FR-33, C-44.AC-25.
- `MessageProfileDraft`, `previewMessageProfile`, `listLinkRules`, `ProfileOverride`, `updateMessageProfile`, `updateRoute`, `/message-profiles/{profile_id}`, `/routes/{route_id}/message-layout?profile=true`.
- Add or remove common profile occurrences. Edit common settings on the profile or as sparse Route differences. Separate the edited values from the preview's channel and Route sources. A reset changes only the named setting. An explicit false, empty list or equal value remains a choice.
- Reuse the Links placement and visibility controls for Thread settings. An absent `placement` or `links_enabled` inherits its value independently from Links. The Thread cannot supply rule IDs.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Create typed controls using the API constraints. Test rename versus deduplication, exact and wildcard exclusions, field help and error association by ID after reorder. Validate hidden defaults separately from explicit false.
3. Prove the successful and refused or degraded cases in `web/e2e/message-block-properties.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

1. Run the visual editor baseline on the starting binary. Check existing reads, permissions, preview, test and version behaviour. Run it again with the new controls.
2. In browser component tests check defaults, explicit values, sparse resets, translated property and source names, stable IDs through moves, exact and wildcard exclusions and display aliases. Check all three placements and independent inheritance for Thread links. With no Link rule read permission never list rules or submit explicit IDs. Keep unsaved input after a refusal.
3. Use Playwright against `muster dev` in English and Russian at desktop width and 360 px on both pages. Check keyboard focus, no page-level horizontal scroll and visible result text. Create an isolated profile, Route and Integration. Deliver two RabbitMQ Alerts through a webhook and resolve one. Use this Alert Group in the editor. Configure repeated Labels, pod and instance differences and per-Alert text. Verify exact occurrences, heading link, status emoji and each resolved line in the rendered result.
4. Switch Alerts to A, verify the inline error and disabled save, move the block, then switch to D. Check that the selected labels survive. Disable Buttons, inspect the outgoing edit and saved document, reopen and read the unchanged Destination. Check the reader view and the absence of forbidden writes. Remove the isolated fixtures.
5. Check an unselected channel and a Thread that inherit Alert settings. Identify the format's source and mark the editable input before any write, including without preview permission. Cover reset and explicit Thread choices, a hidden Root list, and the effective values of a re-enabled block. Enter two display names with a shared prefix one character at a time. Keep literal label names in both languages.
6. For both explicit B and an omitted format, open a saved Line template with a multiline comment and a single-line result. Save an independent edit. Check that multiline output from an expression returns 422 at the template field, preserves the ETag and leaves the editor input intact. In the browser check literal lines in both cases. Run the Message profile tests for Root and Thread defaults, C and D, and re-enabled pinned templates.

**Failure check.** An incompatible compact format reports the responsible field before save. Switching to the detailed format preserves selected labels. Disabling buttons does not change the Destination set.

## Open questions

None.

## Notes

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- The editor's live format check exposed a server mismatch. A PUT without a format stored an expression producing two lines and changed the ETag. The [format table](../prd/l2/C-44-message-profiles.md#block-catalogue-and-rendering) and `MessageProfileDocument` require a single line for B, the renderer's default. Only the server sandbox can check the result of expressions. Use its existing dry run for the implicit default too, without changing the API.
- The existing editor owns the draft and save checks. Shared controls, field lists and a common browser fixture keep common and Route settings consistent. The state helpers retain sparse edits, order and stable IDs. The preview must explain invalid input without retaining an older result. The live fixture uses a real Alert Group because the built-in example contains two firing Alerts and no resolved row. The preview exposes the real heading link separately from the block selection button, with a test for unsafe or missing addresses.
- Suggested commit — `feat(web): configure block content, order, visibility and shortening`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-25 | full | — |
| C-44.FR-33 | partial | S-263, S-264, S-265, S-266, S-267, S-268, S-269 |
| C-44.AC-25 | full | — |

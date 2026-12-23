---
id: S-279
title: "Configure block content, order, visibility and shortening (FE)"
capability: C-44
kind: fe
layer: L2
depends_on: [S-278]
covers: [C-44.FR-25, C-44.FR-33, C-44.AC-25]
files_touched:
  - web/src/components/message-block-properties.tsx
  - web/src/components/message-block-properties.test.tsx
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
  - web/src/lib/message-profile-validation.ts
  - web/src/lib/message-profile-validation.test.ts
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/message-block-properties.spec.ts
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

**OUT**

- S-280 owns channel structure and template transfer. S-281 owns dependent deletion confirmation.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-25, C-44.FR-33, C-44.AC-25.
- `MessageProfileDraft`, `previewMessageProfile`, `listLinkRules`, `ProfileOverride`, `/message-profiles/{profile_id}`.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Create typed controls using the API constraints. Test rename versus deduplication, exact and wildcard exclusions, field help and error association by ID after reorder. Validate hidden defaults separately from explicit false.
3. Prove the successful and refused or degraded cases in `web/e2e/message-block-properties.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.

Build the example in the editor with Labels twice, differing pod and instance values and one resolved Alert. Inspect the preview, choose one-label compact format with per-Alert descriptions, expect an inline error, switch back and save.

**Failure check.** An incompatible compact format reports the responsible field before save. Switching to the detailed format preserves selected labels. Disabling buttons does not change the Destination set.

## Open questions

None.

## Notes

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): configure block content, order, visibility and shortening`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-25 | full | — |
| C-44.FR-33 | partial | S-263, S-264, S-265, S-266, S-267, S-268, S-269 |
| C-44.AC-25 | full | — |

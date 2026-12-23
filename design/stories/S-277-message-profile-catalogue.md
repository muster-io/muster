---
id: S-277
title: "Open the Message profile catalogue and select an Organization default (FE)"
capability: C-44
kind: fe
layer: L2
depends_on: [S-276, S-056, S-218]
covers: [C-44.FR-23, C-44.FR-30, C-44.FR-35, C-44.AC-23]
files_touched:
  - web/src/components/message-profile-list.tsx
  - web/src/components/message-profile-list.test.tsx
  - web/src/components/message-profile-defaults.tsx
  - web/src/components/message-profile-defaults.test.tsx
  - web/src/components/organization-form.tsx
  - web/src/components/organization-form.test.tsx
  - web/src/routes/message-profiles.index.tsx
  - web/src/routes/admin.organization.alert-handling.tsx
  - web/src/components/organization-nav.tsx
  - web/src/components/organization-nav.test.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/message-profile-catalogue.spec.ts
acceptance:
  - "[C-44.FR-23, C-44.AC-23] Copying Detailed produces an independent editable entry. Choosing it as default on a clean Organization leaves a Route explicitly set to Compact unchanged. Reload shows persisted styles."
  - "[C-44.FR-30, C-44.FR-35, C-44.AC-23] Protected profiles have no save or delete action. A change requiring dependent resets is held for impact confirmation. A failed save keeps the entered values."
verify: "make ci e2e"
operator_attention: false
issue: 1006
---

# S-277. Open the Message profile catalogue and select an Organization default (FE)

## Scope

**IN**

- The catalogue exposes the two protected presets and editable copies with owner, current use and management mark. Readers can inspect profiles without mutation controls. The Organization page edits status styles, excluded labels and its default.

**OUT**

- S-278 adds the editor. S-281 completes impact dialogs for dependent objects.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-23, C-44.FR-30, C-44.FR-35, C-44.AC-23.
- `listMessageProfiles`, `getMessageProfile`, `createMessageProfile`, `updateMessageProfile`, `updateOrganization`, `/message-profiles`, `/admin/organization/alert-handling`.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Add a reader-accessible catalogue and permission-aware actions. Test a fresh blank profile separately from a copy and show the managed_by warning. Surface an impact-required result without bypassing confirmation.
3. Prove the successful and refused or degraded cases in `web/e2e/message-profile-catalogue.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.

Open Message profiles as Viewer, inspect Detailed and verify Copy and Save are unavailable. As Admin copy it to Operations, select Operations on the Organization page, reload, then verify an explicit Compact Route is unchanged.

**Failure check.** Protected profiles have no save or delete action. A change requiring dependent resets is held for impact confirmation. A failed save keeps the entered values.

## Open questions

None.

## Notes

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): open the Message profile catalogue and select an Organization default`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-23 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-259, S-260, S-261, S-270, S-271, S-272, S-273, S-278, S-281 |
| C-44.FR-35 | partial | S-259, S-261, S-280, S-281, S-282 |
| C-44.AC-23 | full | — |

---
id: S-297
title: "Restore historical content through a reviewable draft (FE)"
capability: C-46
kind: fe
layer: L2
depends_on: [S-294, S-296]
covers: [C-46.FR-6, C-46.FR-9, C-46.FR-10, C-46.AC-6]
files_touched:
  - web/src/components/message-version-restore.tsx
  - web/src/components/message-version-restore.test.tsx
  - web/src/components/message-profile-versions.tsx
  - web/src/components/message-profile-versions.test.tsx
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/components/message-merge.tsx
  - web/src/components/message-merge.test.tsx
  - web/src/lib/message-profile-diff.ts
  - web/src/lib/message-profile-diff.test.ts
  - web/src/lib/message-drafts.ts
  - web/src/lib/message-drafts.test.ts
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/restore-message-profile-content.spec.ts
acceptance:
  - "[C-46.FR-6, C-46.AC-6] After an old version is selected the server stays unchanged. A changed save creates one new monotonic version. Unchanged content creates none. Formerly removed local differences never reappear."
  - "[C-46.FR-9, C-46.FR-10, C-46.AC-6] An evicted version, deleted profile, missing rule, second writer or cancelled operation cannot overwrite local work. A removed dependency must be repaired or explicitly removed before save."
verify: "make ci e2e"
operator_attention: false
issue: null
---

# S-297. Restore historical content through a reviewable draft (FE)

## Scope

**IN**

- Open a retained version as a candidate draft. Preserve current profile name, ownership, assignments, Organization settings and current Route differences. Offer a separate copy or merge with unsaved work. Require current validation, preview and impact review before save.

**OUT**

- S-295 owns server retention. Deleted profiles have no recovery bin. Undo is local to S-294.

## Contracts

- [C-46](../prd/l2/C-46-message-drafts-and-profile-history.md) · C-46.FR-6, C-46.FR-9, C-46.FR-10, C-46.AC-6.
- `getMessageProfileVersion`, `previewMessageProfile`, `analyzeMessageProfileChange`, `updateMessageProfile`, `applyMessageProfileChange`, `MessageProfileDraft`.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Transfer content only. Exercise alias and order conflicts, existing local changes, changed Team owner, removed Link rules, reassigned Routes and the last version expiring during restore.
3. Prove the successful and refused or degraded cases in `web/e2e/restore-message-profile-content.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.

Open Restore as draft with unsaved text. Cancel once and verify the text survives. Reopen, resolve one missing Link rule, compare parameters and preview. Save, then compare name, owner, assignments, Organization defaults, Audit log and version numbers field by field.

**Failure check.** An evicted version, deleted profile, missing rule, second writer or cancelled operation cannot overwrite local work. A removed dependency must be repaired or explicitly removed before save.

## Open questions

None.

## Notes

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): restore historical content through a reviewable draft`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-46.FR-6 | full | — |
| C-46.FR-9 | partial | S-295, S-296, S-298 |
| C-46.FR-10 | partial | S-292, S-293, S-294, S-296 |
| C-46.AC-6 | full | — |

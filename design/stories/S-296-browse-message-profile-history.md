---
id: S-296
title: "Inspect saved versions and confirm irreversible history deletion (FE)"
capability: C-46
kind: fe
layer: L2
depends_on: [S-293, S-295]
covers: [C-46.FR-5, C-46.FR-9, C-46.FR-10, C-46.AC-5]
files_touched:
  - web/src/routes/message-profiles.$profileId.versions.tsx
  - web/src/components/message-profile-versions.tsx
  - web/src/components/message-profile-versions.test.tsx
  - web/src/components/message-profile-impact.tsx
  - web/src/components/message-profile-impact.test.tsx
  - web/src/components/message-profile-defaults.tsx
  - web/src/components/message-profile-defaults.test.tsx
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/lib/message-profile-diff.ts
  - web/src/lib/message-profile-diff.test.ts
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/browse-message-profile-history.spec.ts
acceptance:
  - "[C-46.FR-5, C-46.AC-5] At a full limit of 1 or 50, another writer changes the head after analysis. The dialog refreshes and demands confirmation again even if the number shown is identical. Only explicit acceptance of the displayed count and version set permits a deletion submission."
  - "[C-46.FR-9, C-46.FR-10, C-46.AC-5] An evicted version is reported unavailable. Missing rules are identified. Readers without preview or write permission cannot exercise those operations. Cancelling a lower limit preserves history."
verify: "make ci e2e"
operator_attention: false
issue: null
---

# S-296. Inspect saved versions and confirm irreversible history deletion (FE)

## Scope

**IN**

- A reader can browse versions, author, time and revision, compare content and preview it with current dependencies when permitted. A writer can create an independent copy. Organization settings expose retention. Deletion displays the exact irreversible loss.

**OUT**

- S-297 handles restoration into a draft. S-281 owns the shared assignment dialog.

## Contracts

- [C-46](../prd/l2/C-46-message-drafts-and-profile-history.md) · C-46.FR-5, C-46.FR-9, C-46.FR-10, C-46.AC-5.
- `listMessageProfileVersions`, `getMessageProfileVersion`, `updateOrganization`, `analyzeMessageProfileChange`, `applyMessageProfileChange`, `/message-profiles/{profile_id}/versions`, `version_loss_acknowledgement`.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Add paged history, field-level comparison, restricted preview and create-copy action. Check retention boundaries, stale confirmations, transfer and the difference between a missing profile and a removed version. Show the current count and irreversible effect. Only after the user acknowledges this exact loss send the count and retained-set identity separately from the impact handle. Discard the acknowledgement after any new analysis.
3. Prove the successful and refused or degraded cases in `web/e2e/browse-message-profile-history.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.

Set the limit to 1, preview Delete profile and save changed content as another Admin. Confirm the old analysis, expect Review changes again, verify the current version remains, then repeat at 50. Open history read-only and check the disabled actions. Inspect the submitted request. Cancelling emits no write, an opaque handle alone cannot delete and a changed retained set requires fresh consent.

**Failure check.** An evicted version is reported unavailable. Missing rules are identified. Readers without preview or write permission cannot exercise those operations. Cancelling a lower limit preserves history.

## Open questions

None.

## Notes

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): inspect saved versions and confirm irreversible history deletion`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-46.FR-5 | full | — |
| C-46.FR-9 | partial | S-295, S-297, S-298 |
| C-46.FR-10 | partial | S-292, S-293, S-294, S-297 |
| C-46.AC-5 | full | — |

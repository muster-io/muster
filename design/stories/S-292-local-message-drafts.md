---
id: S-292
title: "Recover separate browser drafts for concurrent editors (FE)"
capability: C-46
kind: fe
layer: L2
depends_on: [S-295]
covers: [C-46.FR-2, C-46.FR-10, C-46.AC-2]
files_touched:
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/components/message-draft-recovery.tsx
  - web/src/components/message-draft-recovery.test.tsx
  - web/src/lib/message-drafts.ts
  - web/src/lib/message-drafts.test.ts
  - web/src/lib/message-profile-state.ts
  - web/src/lib/message-profile-state.test.ts
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/local-message-drafts.spec.ts
acceptance:
  - "[C-46.FR-2, C-46.AC-2] Two tabs of one Admin edit the same profile independently. A successful save in the first does not erase the second or newer local input entered while the save was pending. Reopening can recover the matching draft."
  - "[C-46.FR-10, C-46.AC-2] A storage failure keeps the form and last good copy, with a visible warning. Real examples, imported JSON, rendered output, payloads, test references and Undo stacks never enter persisted drafts."
verify: "make ci e2e"
operator_attention: false
issue: null
---

# S-292. Recover separate browser drafts for concurrent editors (FE)

## Scope

**IN**

- Autosave only the editable profile or Route message settings, base content, revision, ETag and differences in the browser. Scope each draft to the installation, Organization, user, object and editing identity. No application quota or draft export is introduced.

**OUT**

- S-293 resolves server divergence. S-294 manages the in-memory Undo history.

## Contracts

- [C-46](../prd/l2/C-46-message-drafts-and-profile-history.md) · C-46.FR-2, C-46.FR-10, C-46.AC-2.
- `getMessageProfile`, `getRoute`, `MessageProfileDraft`, `profile revision and base version`, `Route and profile ETag`, `local browser storage`.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Use per-edit identity and conditional local revision updates on write and cleanup. Separate duplicate tabs and users, handle an unsaved new profile, and test quota failure while an earlier copy exists.
3. Prove the successful and refused or degraded cases in `web/e2e/local-message-drafts.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.

Open two tabs under one Admin, type different descriptions and save the first. Reopen the second and choose Recover draft. Simulate browser storage failure, verify the warning, previous copy and current input. Sign in as another user and verify no draft is offered.

**Failure check.** A storage failure keeps the form and last good copy, with a visible warning. Real examples, imported JSON, rendered output, payloads, test references and Undo stacks never enter persisted drafts.

## Open questions

None.

## Notes

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): recover separate browser drafts for concurrent editors`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-46.FR-2 | full | — |
| C-46.FR-10 | partial | S-293, S-294, S-296, S-297 |
| C-46.AC-2 | full | — |

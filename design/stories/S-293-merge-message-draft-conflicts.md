---
id: S-293
title: "Compare and merge conflicting profile and Route edits (FE)"
capability: C-46
kind: fe
layer: L2
depends_on: [S-292]
covers: [C-46.FR-3, C-46.FR-10, C-46.AC-3]
files_touched:
  - web/src/lib/message-profile-diff.ts
  - web/src/lib/message-profile-diff.test.ts
  - web/src/lib/message-drafts.ts
  - web/src/lib/message-drafts.test.ts
  - web/src/components/message-merge.tsx
  - web/src/components/message-merge.test.tsx
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/components/message-profile-impact.tsx
  - web/src/components/message-profile-impact.test.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/merge-message-draft-conflicts.spec.ts
acceptance:
  - "[C-46.FR-3, C-46.AC-3] The user can keep a local label alias and a remote colour change together, choose block order as a unit and preview the recomputed result before saving against the new ETag."
  - "[C-46.FR-10, C-46.AC-3] A second concurrent change restarts comparison. Cancelling, an invalid merged document or a rejected impact analysis never discards the draft or silently resurrects a deleted block."
verify: "make ci e2e"
operator_attention: false
issue: 1022
---

# S-293. Compare and merge conflicting profile and Route edits (FE)

## Scope

**IN**

- Compare the draft base, latest server value and local changes by stable block identity and parameter. Merge disjoint edits and ask for an explicit choice for conflicting values, deletion versus modification and competing block orders.

**OUT**

- S-297 reuses comparison for a retained version. Profile assignments still use S-281.

## Contracts

- [C-46](../prd/l2/C-46-message-drafts-and-profile-history.md) · C-46.FR-3, C-46.FR-10, C-46.AC-3.
- `getMessageProfile`, `getRoute`, `previewMessageProfile`, `analyzeMessageProfileChange`, `If-Match`, `MessageProfileDraft`.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Build a three-way comparison using stable block IDs. Test additions, moves, omission versus false and empty, broken references, changed inherited sources and a second 412 after resolving the first.
3. Prove the successful and refused or degraded cases in `web/e2e/merge-message-draft-conflicts.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.

Edit the same block in two Admin sessions, delete it in the second and save. In the first select Compare changes, resolve the conflict and choose the remote order. Save from the second again, expect a fresh conflict and cancel without losing input.

**Failure check.** A second concurrent change restarts comparison. Cancelling, an invalid merged document or a rejected impact analysis never discards the draft or silently resurrects a deleted block.

## Open questions

None.

## Notes

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): compare and merge conflicting profile and Route edits`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-46.FR-3 | full | — |
| C-46.FR-10 | partial | S-292, S-294, S-296, S-297 |
| C-46.AC-3 | full | — |

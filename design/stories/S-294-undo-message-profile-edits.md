---
id: S-294
title: "Undo and redo the last hundred editor actions (FE)"
capability: C-46
kind: fe
layer: L2
depends_on: [S-293]
covers: [C-46.FR-4, C-46.FR-10, C-46.AC-4]
files_touched:
  - web/src/lib/message-edit-history.ts
  - web/src/lib/message-edit-history.test.ts
  - web/src/lib/message-profile-state.ts
  - web/src/lib/message-profile-state.test.ts
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/components/message-history-controls.tsx
  - web/src/components/message-history-controls.test.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/undo-message-profile-edits.spec.ts
acceptance:
  - "[C-46.FR-4, C-46.AC-4] After 101 independent actions Undo can reverse exactly the last 100. Redo restores them in order. A new action after Undo clears the redo branch."
  - "[C-46.FR-10, C-46.AC-4] A successful save and page reload start a fresh stack. A failed save preserves it. Neither command can repeat a send, revoke a server save, remove a post or change a live assignment."
verify: "make ci e2e"
operator_attention: false
issue: 1023
---

# S-294. Undo and redo the last hundred editor actions (FE)

## Scope

**IN**

- Keep at most 100 reversible editing actions per active editor in memory. Group continuous typing into meaningful actions. Structural edits, parameter resets and channel-specific changes restore their previous local values.

**OUT**

- S-295 owns persistent server versions. S-297 restores historical content as a new draft change.

## Contracts

- [C-46](../prd/l2/C-46-message-drafts-and-profile-history.md) · C-46.FR-4, C-46.FR-10, C-46.AC-4.
- `MessageProfileDraft`, `editor commands`, `local change history`, `previewMessageProfile`.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Define the editor action boundary and grouping for typing, keyboard moves, drag completion and multi-parameter merges. Verify state and preview selection in another channel after each reversal.
3. Prove the successful and refused or degraded cases in `web/e2e/undo-message-profile-edits.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.

Apply 101 distinct changes and count enabled Undo actions, reverse a move and redo it, then start a new branch. Check Redo is disabled. Send a test, reverse a local action and inspect the fake for zero new calls. Reload and inspect the stack.

**Failure check.** A successful save and page reload start a fresh stack. A failed save preserves it. Neither command can repeat a send, revoke a server save, remove a post or change a live assignment.

## Open questions

None.

## Notes

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): undo and redo the last hundred editor actions`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-46.FR-4 | full | — |
| C-46.FR-10 | partial | S-292, S-293, S-296, S-297 |
| C-46.AC-4 | full | — |

---
id: S-281
title: "Confirm assignment changes and incompatible Team ownership (FE)"
capability: C-44
kind: fe
layer: L2
depends_on: [S-279, S-280, S-119, S-123]
covers: [C-44.FR-27, C-44.FR-30, C-44.FR-35, C-44.AC-27]
files_touched:
  - web/src/components/message-profile-impact.tsx
  - web/src/components/message-profile-impact.test.tsx
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/components/message-profile-list.tsx
  - web/src/components/message-profile-list.test.tsx
  - web/src/components/message-profile-defaults.tsx
  - web/src/components/message-profile-defaults.test.tsx
  - web/src/components/route-form.tsx
  - web/src/components/route-form.test.tsx
  - web/src/components/team-form.tsx
  - web/src/components/team-form.test.tsx
  - web/src/routes/teams.$teamId.tsx
  - web/src/routes/routes.$routeId.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/profile-assignment-dialogs.spec.ts
acceptance:
  - "[C-44.FR-27, C-44.AC-27] Moving a shared profile to Team X first replaces its Organization default if needed. Routes owned by X keep compatible differences. Only incompatible Routes need a substitute. Removing a Route owner follows the same flow."
  - "[C-44.FR-30, C-44.FR-35, C-44.AC-27] Cancelling keeps every previous value. A concurrent assignment invalidates the old confirmation and displays a new analysis. Team deletion remains blocked until even unused profiles have been moved or deleted."
verify: "make ci e2e"
operator_attention: false
issue: null
---

# S-281. Confirm assignment changes and incompatible Team ownership (FE)

## Scope

**IN**

- A single impact dialog lists inherited choices, explicit ones, pins, substitutions and deleted differences before changing a Route, Organization, Team or profile. Display all incompatible assignments and preserve compatible ones.

**OUT**

- S-296 adds the irreversible version count and stale-version handling.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-27, C-44.FR-30, C-44.FR-35, C-44.AC-27.
- `analyzeMessageProfileChange`, `applyMessageProfileChange`, `deleteTeam`, `/teams/{team_id}`, `/routes/{route_id}`, `/message-profiles`.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Open the current page with read-only and editing permissions. Verify the generated operations needed by the controls exist and record the original state.
2. Share the consequences UI across all entry points. Cover deleting a single overridden block, whole choice reset and replacement of an in-use profile. Exercise revoked permissions and an additional affected Route while the dialog is open.
3. Prove the successful and refused or degraded cases in `web/e2e/profile-assignment-dialogs.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at desktop width and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text.

Open two Admin sessions. Preview a transfer with three differently owned Routes. In the second session change one Route. Confirm in the first and expect Review changes again. Reanalyse, confirm and inspect each Route and the Audit log.

**Failure check.** Cancelling keeps every previous value. A concurrent assignment invalidates the old confirmation and displays a new analysis. Team deletion remains blocked until even unused profiles have been moved or deleted.

## Open questions

None.

## Notes

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): confirm assignment changes and incompatible Team ownership`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-27 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-259, S-260, S-261, S-270, S-271, S-272, S-273, S-277, S-278 |
| C-44.FR-35 | partial | S-259, S-261, S-277, S-280, S-282 |
| C-44.AC-27 | full | — |

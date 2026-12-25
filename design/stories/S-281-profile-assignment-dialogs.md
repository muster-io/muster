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
  - web/src/components/message-profile-effects.tsx
  - web/src/lib/message-profile-impact.ts
  - web/src/components/message-profile-impact.test.tsx
  - web/src/components/message-profile-settings.test.tsx
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-block-properties.tsx
  - web/src/components/message-profile-list.tsx
  - web/src/components/message-profile-list.test.tsx
  - web/src/components/message-template-transfer.tsx
  - web/src/components/message-template-comparison.tsx
  - web/src/components/message-template-transfer.test.tsx
  - web/src/routes/admin.organization.alert-handling.tsx
  - web/src/components/route-form.tsx
  - web/src/components/route-editor.test.tsx
  - web/src/routes/teams.$teamId.tsx
  - web/src/routes/routes.$routeId.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/profile-assignment-dialogs.spec.ts
  - web/e2e/profile-assignment-fixtures.ts
  - web/e2e/teams.spec.ts
  - web/e2e/message-profile-catalogue.spec.ts
  - web/e2e/profile-channel-and-route-overrides.spec.ts
acceptance:
  - "[C-44.FR-27, C-44.AC-27] Moving a shared profile to Team X first replaces its Organization default if needed. Routes owned by X keep compatible differences. Only incompatible Routes need a substitute. Removing a Route owner follows the same flow."
  - "[C-44.FR-30, C-44.FR-35, C-44.AC-27] Cancelling keeps every previous value. A concurrent assignment invalidates the old confirmation and displays a new analysis. Team deletion remains blocked until even unused profiles have been moved or deleted."
verify: "make ci e2e"
operator_attention: false
issue: 1010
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

Check the generated analyze and apply calls for exactly one operation, a complete analysis, its confirmation and the initiating resource's If-Match. Include an additional assignment between requests, a Route with only an order and one with only Thread differences. Compare stored versions, local choices and successful Audit entries before and after refusal, cancellation and application. Read the changed objects again after application.

Exercise a required replacement default in the same transfer, an owner removal with a substitute, pin and reset, explicit assignment and inheritance, deletion of an in-use profile and removal of one saved block. Verify unrelated edits survive a separate confirmation without an implicit PUT. Resume a template transfer after assignment with its slot still enabled. Cover interrupted requests and permission loss in the browser component suite.

Delay the Route read after confirmation and edit its own labels in a second session. The first form must keep its draft and show a conflict. Also check that removing the last label or the whole list survives a compatible owner change and a separate save. Navigate between two cached Routes with equal ETags, including with an open dialog. After a conflict makes one replacement obsolete, retain every applicable choice and confirm a fresh analysis. Delay or degrade the comparison of an updated template target after a refused assignment. Check the Organization default with and without permission to read the Default route.

On Compact, set the Route's own labels to `pod` and override the Labels block with `zone`. The impact still reports `pod` from the stored column. A compatible owner change must leave the draft reset available for a separate save only while the reread Route retains the original projection. Repeat with a second session restoring `pod` in the block before that read and verify that the draft cannot overwrite the concurrent change.

**Failure check.** Cancelling keeps every previous value. A concurrent assignment invalidates the old confirmation and displays a new analysis. Team deletion remains blocked until even unused profiles have been moved or deleted.

## Open questions

None.

## Notes

- The catalogue can refresh after a confirmed deletion even if the Organization read fails. Exercise these independent responses in the catalogue tests. Show a save notice only while the catalogue contains the saved profile ID and name.
- The shared dialog separates consequences from request and refresh logic. The Organization page owns submission, the Team page owns deletion and the block panel owns the removal control. The template transfer can now resume an assignment that needs confirmation. These entry points replace the originally listed passive fields. Their live suites cover the changed actions and the shared browser tests exercise confirmation failures.
- The Alert handling permission test now checks the default change request and a separate unrelated save against the reread Organization revision.
- The Route editor tests control warm query caches across navigation. The template comparison owns the validity of both previews, so its browser tests also exercise the later review step. These cases protect the identity and revision of the confirmed change across reads.
- One confirmation covers one saved operation. A changed default or Route owner leaves other form edits pending for a separate save. A saved block can be removed only from a clean profile. Newly inserted blocks remain local until saved. Team deletion continues to use its own API and server-side dependency check.

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- Suggested commit — `feat(web): confirm assignment changes and incompatible Team ownership`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-27 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-259, S-260, S-261, S-270, S-271, S-272, S-273, S-277, S-278 |
| C-44.FR-35 | partial | S-259, S-261, S-277, S-280, S-282 |
| C-44.AC-27 | full | — |

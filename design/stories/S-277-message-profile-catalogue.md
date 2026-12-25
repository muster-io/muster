---
id: S-277
title: "Open the Message profile catalogue and select an Organization default (FE)"
capability: C-44
kind: fe
layer: L2
depends_on: [S-276, S-056, S-218]
covers: [C-44.FR-23, C-44.FR-30, C-44.FR-35, C-44.AC-23]
files_touched:
  - web/src/lib/message-profiles.ts
  - web/src/lib/message-profiles.test.ts
  - web/src/test/fixtures/message-profiles.ts
  - web/src/components/message-profile-list.tsx
  - web/src/components/message-profile-list.test.tsx
  - web/src/components/message-profile-form.tsx
  - web/src/components/message-profile-read-error.tsx
  - web/src/components/message-profile-defaults.tsx
  - web/src/components/message-profile-defaults.test.tsx
  - web/src/components/message-profile-settings.test.tsx
  - web/src/components/managed-by.tsx
  - web/src/components/managed-by.test.tsx
  - web/src/components/organization-form.tsx
  - web/src/components/organization-form.test.tsx
  - web/src/routes/message-profiles.index.tsx
  - web/src/routes/admin.organization.alert-handling.tsx
  - web/src/components/organization-nav.tsx
  - web/src/components/organization-nav.test.tsx
  - web/src/components/app-shell.test.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/admin-language.ts
  - web/e2e/message-profile-catalogue.spec.ts
  - web/e2e/navigation.spec.ts
  - web/e2e/organization-settings.spec.ts
  - web/e2e/phone-width.spec.ts
  - test/e2e/harness.go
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
- `getMe`, `listMessageProfiles`, `getMessageProfile`, `createMessageProfile`, `updateMessageProfile`, `listRoutes`, `listTeams`, `getOrganization`, `updateOrganization`, `/message-profiles`, `/admin/organization/alert-handling`.
- Follow the [activation and access rules](../../api/README.md#message-profiles). Require `Me.message_profiles_ready` and check Permissions separately. Keep the existing Route layout entry available.
- Playwright creates Route fixtures with the existing Route operations. Only fixture cleanup uses `analyzeMessageProfileChange` and `applyMessageProfileChange` to remove the temporary profiles.
- The shared Playwright fixture in `web/e2e/admin-language.ts` signs in as the bootstrap Admin. Extra active Admins would prevent the OIDC test from exercising its last active Admin check. Use `getMe` and `updateMe` to change only the language and restore its original value after each test, including on failure.
- On a fresh database, `/health/ready` can succeed before the Message profile catalogue activates. In `test/e2e/harness.go`, only `Start(t, DevProcess)` waits up to `readyTimeout` for the Organization's committed `active` phase before returning. Keep the first API assertions, product readiness, mixed-version runs and explicit backfill fixtures unchanged.
- Use the generated API client, translated text in both locales, accessible controls and the existing query and form conventions.

## Steps

1. Before implementation open Organization → Alert handling and the proposed catalogue address as Viewer, Responder and Admin. Record the links, access and heading of each page, readiness and effective Permissions. Verify the generated operations needed by the controls exist.
2. Add a reader-accessible catalogue and permission-aware actions. Test a fresh blank profile separately from a copy and show the managed_by warning. Surface an impact-required result without bypassing confirmation.
3. Prove the successful and refused or degraded cases in `web/e2e/message-profile-catalogue.spec.ts`. Check the rendered text and outgoing request. Finish with `make ci e2e`.

## Verification

Use Playwright against `muster dev` in English and Russian at 1280 px and 360 px. Check keyboard focus, no page-level horizontal scroll and visible result text. Capture the catalogue, inspection and default settings in both languages at both widths.

1. On the starting revision, check that `/message-profiles` shows “Page not found”, that Admin can save Alert handling and that Viewer and Responder see “No access” there. Record the Organization links. Check the generated endpoints under `web/src/api/gen/endpoints/` and the readiness flag on `Me`.
2. After activation open Organization → Message profiles as Viewer and Responder. Inspect Detailed, including both Labels blocks. Check that Create, Copy, Save and Delete are absent. As Admin check that protected profiles allow Copy and have no Save or Delete. Verify the Team owner and the Managed by mark of a custom profile and the warning before editing it.
3. As Admin create a blank profile with one Heading and a fresh `MB` ID. Separately copy Detailed to Operations with `source_id` and `source_etag`. Check distinct block IDs and rename the copy with its own `If-Match`. Read back the unchanged source and restore the copy's name. Check current use against all Routes, including the Default route, distinguishing explicit choices and inheritance. Check a second catalogue page.
4. On a clean Organization, explicitly assign Compact to one Route. In Alert handling select Operations, change all five status styles and set exact and wildcard exclusions. Check the outgoing update and its `If-Match`, reload and compare the settings with the API. Verify the explicit choice and the inherited choice separately. A Team profile must be absent from the selector. Clear exclusions with an empty list. Restore the original settings and remove the test data.
5. Save and read back 👩‍❤️‍💋‍👩 (eight code points). Refuse 👩🏿‍❤️‍💋‍👩, two emoji and plain text. Keep the server's field errors and the entered values visible. Verify that a save elsewhere in Organization omits the presentation fields.
6. Activate while editing Instance labels at the same Organization ETag. Save the draft without sending unchanged presentation values. With Organization write only, save a legacy change. Add profile read alone to select a default. Compare Copy and Rename with explicit Link rule IDs and with all rules.
7. Delay a save and try closing its dialog. Deliver an old read after a successful rename and check the next version used. Fail background reads with 503 during a rename and a palette edit. Preserve both drafts while access remains. After a 501 change Instance labels, wait for the live Organization refresh and check that only an explicit reload retries the catalogue.

**Failure checks.** Exercise a missing or false readiness flag and missing read permission, including direct navigation. Check no catalogue, preview, change or test requests and no new Organization inputs. A 501 leaves the existing interface usable without retrying the unavailable operation. Exercise separate profile and Organization write rights. For a customized inheriting Route, changing the default must stop at `409 profile_impact_required`. Also provoke a stale ETag (412). Preserve the draft in both cases, with no automatic retry, confirmation or partial update.

## Open questions

None.

## Notes

- The browser check must cover an allowed user and the corresponding unavailable action. Preserve unsaved input on a failed request.
- The Organization sub-navigation owns the catalogue link at its own address, after Link rules. The shell derives its Permissions from that list. Its component test and the navigation, Organization and phone Playwright specs assert the exact Permissions, links or count.
- The shared profile helpers and fixtures cover activation, cursor pages, fresh block IDs and usage. `MessageProfileSummary` has no counts. Resolve usage from the catalogue default and authorized Route reads, and Team names from authorized Team reads. The profile form handles creation, copy and rename. Add the Message profile kind to the shared Managed by warning so it names the correct object.
- The common Organization form currently spreads the read model into every update. Omit presentation settings unless explicitly edited. Refine the generated input schema for emoji by Unicode code point. The response schema and HTML `maxlength` count UTF-16 code units. The API validates the complete emoji.
- Share the failed-read message and explicit reload between the catalogue, profile detail and Organization form. Exercise activation and independent Permissions in the real Alert handling form with controlled API responses, since the built-in roles do not separate these Permissions.
- S-281 owns the confirmation dialog. Until then surface the refusal and retain the pending change for review.
- Suggested commit — `feat(web): open the Message profile catalogue and select an Organization default`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-23 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-259, S-260, S-261, S-270, S-271, S-272, S-273, S-278, S-281 |
| C-44.FR-35 | partial | S-259, S-261, S-280, S-281, S-282 |
| C-44.AC-23 | full | — |

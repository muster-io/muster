---
id: S-291
title: "Document preview, test recovery and cleanup"
capability: C-45
kind: docs
layer: L2
depends_on: [S-290, S-239]
covers: [C-45.FR-9, C-45.AC-9]
files_touched:
  - design/prd/l1/reference.md
  - web/src/lib/docs-links.json
  - web/e2e/docs-links.spec.ts
  - web/e2e/message-profile-guide.ts
  - web/e2e/message-profile-guide.spec.ts
  - web/e2e/message-test-fakes.ts
  - web/e2e/editor-test-fixtures.ts
  - docs/llms.txt.tmpl
  - web/src/components/destination-form.tsx
  - web/src/components/destination-form.test.tsx
  - web/src/components/message-test-panel.tsx
  - web/src/components/message-test-panel.test.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - docs/configure/message-profiles.md
  - docs/messengers/bridge.md
  - web/e2e/screenshots/message-profiles.spec.ts
acceptance:
  - "[C-45.FR-9, C-45.AC-9] The documented sequence works with both a native fake and Bridge. A disabled edit capability or expired window yields the documented confirmation. Both copies of exported JSON agree."
  - "[C-45.AC-9] The instructions distinguish C-38, C-42 and editor effects on Broken, timeouts and cleanup. They never imply that an unknown post can be located or removed."
verify: "make e2e-web && make docs-screenshots GUIDES=message-profiles && make ci docs-check"
operator_attention: false
issue: 1020
---

# S-291. Document preview, test recovery and cleanup

## Scope

**IN**

- An operator can follow one guide from JSON import to a safe test root, an edited reply, recovery after a connection failure and manual cleanup.

**OUT**

- S-299 explains local drafts and saved versions. No saved-example library is introduced.

## Contracts

- [C-45](../prd/l2/C-45-message-previews-and-editor-tests.md) · C-45.FR-9, C-45.AC-9.
- [Access](../prd/l2/C-44-message-profiles.md#access), [session calls](../../api/README.md#editor-test-sessions),
  `message_test.idle_timeout`, `destination_test.idle_timeout`, [help links](../prd/l1/reference.md#documentation-links).
- The Message profiles page is already in `mkdocs.yml`. Keep the current title links. Add versioned
  **Learn more** links at the messenger Destination marker and in the Editor test session panel.
  The link suite checks navigation. A separate live spec exercises the documented input and compares
  each export to what the local fake actually received. Share its setup with the screenshot spec.
- Share the narrow Mattermost and Bridge fake readers with the editor tests. Select only the marked
  test messages and their own replies. Keep headers, other messages and raw responses out of diagnostics.

## Steps

1. Reconcile the prerequisite evidence by revision. Reuse unchanged readiness, access, duplicate tab,
   recovery across two processes, replacement, channel and idle expiry checks from S-290. Run focused
   regressions for the affected forms and verify the additional paths below.
2. Write the walkthrough and update the Bridge page and llms task list. Cover all three sources,
   ordinary and marked Destinations, source and target access, the operation states, explicit repeats,
   duplicate risk, restoration and the per-address cleanup results and limits on all four channels.
   Distinguish browser response loss from a recorded operation, state the storage and tab ownership
   requirements for recovery and distinguish the one-shot C-38 test, C-42 run and Editor test session.
3. Add both form links and component checks. With `make e2e-web` verify the links in
   `web/e2e/docs-links.spec.ts` and follow the guide in `web/e2e/message-profile-guide.spec.ts`.
   Use the English and Russian UI, keyboard controls and desktop and 360 px widths without overflow.
4. Capture the restored session before a decision and Bridge without Layout, retaining the existing
   images. Run `make docs-screenshots GUIDES=message-profiles` in the pinned Linux container.
   Inspect the illustrations. Run `make ci docs-check` and verify the two links against the built page.

## Verification

Use an isolated dev installation with fakes. Capture the documented visible results with Playwright and build the site with the project toolchain.

Read the webhook example from the guide itself. Try a built-in source, an existing isolated Alert Group
and invalid and valid JSON. On Mattermost and Bridge compare the displayed Root message and Reminder
payloads with both clipboard and download, then match each to the actual editor request recorded by
the fake. Normalize only dynamic addresses, the test mark and inactive controls. Compare actual IDs
and edits, and verify the unsupported reply decision, cancellation and explicit replacement.
After losing a send or cleanup response before and after acceptance, use **Check session** and
verify no writes before the explicit repeat with the original request, key and revision. Switch
from Mattermost to Bridge in the same tab and reset the simulated status before sending.
Verify no extra sends, change to Broken, new Alert Group or action on the example. Use a synthetic
header marker to verify failure messages omit fake data. No contact with real messengers or the public site.

Check the localized accessible names, versioned anchors, new tab and absence of a Referer from each
form. After the build rerun the link cases with the test-only `MUSTER_E2E_DOCS_SITE` set to the
absolute path of `site/` to serve the built page locally and check the linked sections and example.

**Failure check.** The instructions distinguish C-38, C-42 and editor effects on Broken, timeouts and cleanup. They never imply that an unknown post can be located or removed.

## Open questions

None.

## Notes

- Suggested commit — `docs(docs): document preview, test recovery and cleanup`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-45.FR-9 | full | — |
| C-45.AC-9 | full | — |

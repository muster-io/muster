---
id: S-283
title: "Document and verify the change from legacy layouts to Message profiles"
capability: C-44
kind: docs
layer: L2
depends_on: [S-274, S-275, S-276, S-281, S-282, S-219]
covers: [C-44.FR-29, C-44.AC-29]
files_touched:
  - mkdocs.yml
  - design/prd/l1/reference.md
  - web/src/lib/docs-links.json
  - web/e2e/docs-links.spec.ts
  - docs/llms.txt.tmpl
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - docs/configure/message-profiles.md
  - docs/configure/messages-and-templates.md
  - docs/configure/organization.md
  - docs/messengers/bridge.md
  - docs/messengers/write-a-bridge.md
  - docs/messengers/mattermost.md
  - docs/messengers/telegram.md
  - docs/messengers/slack.md
  - web/e2e/screenshots/message-profiles.spec.ts
acceptance:
  - "[C-44.FR-29, C-44.AC-29] An operator following the guide on an upgraded data set can select Detailed for new Alert Groups, retain one Compact Route and verify the old Alert Group remains unchanged until its next applicable event."
  - "[C-44.AC-29] The guide distinguishes body-only bridges, prior layouts and current blocks, documents a failed ambiguous write and makes no downgrade promise. No release relies on a future provider tag."
verify: "make ci docs-check"
operator_attention: false
issue: null
---

# S-283. Document and verify the change from legacy layouts to Message profiles

## Scope

**IN**

- The upgrade guide explains choosing Detailed, preserving explicit Route settings and legacy templates, the old API exception for open Alert Groups, safe initial migration, changed defaults, Bridge negotiation and provider adoption.

**OUT**

- S-291 documents simulation and editor tests. S-299 documents drafts and versions.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-29, C-44.AC-29.
- `C-44 acceptance`, `C-38`, `C-22`, `C-33`, `NFR-1 through NFR-3 and NFR-11`, `Message profile documentation links`.
- Update help and screenshot sources with the guide. Regenerate screenshots through the approved documentation target.

## Steps

1. Reconcile versioned evidence from the prerequisite stories against the running example. Identify and rerun only missing or invalidated live cases.
2. Consolidate migration, API, content, delivery, SDK and UI evidence by exact revision. Check the final Bridge pair against both SDKs and confirm measured peak memory separately. Capture current screenshots and localized help.
3. Prove the successful and refused or degraded cases in `web/e2e/docs-links.spec.ts`. Check references and examples against the built pages. Finish with `make ci docs-check`.

## Verification

Use an isolated dev installation with fakes. Capture the documented visible results with Playwright and build the site with the project toolchain.

Follow the guide on the upgraded dev server. Compare the RabbitMQ example in Mattermost and Bridge, the old and new Root IDs and the Route override. Build the docs and verify the in-product links and screenshots at both widths. On a verified server SHA containing S-281, repeat the S-282 drift fixture from the web UI in Terraform and OpenTofu. Record the server SHA, matching schema and image. A stale destructive plan must fail without changing the Route.

**Failure check.** The guide distinguishes body-only bridges, prior layouts and current blocks, documents a failed ambiguous write and makes no downgrade promise. No release relies on a future provider tag.

## Open questions

None.

## Notes

- Suggested commit — `docs(docs): document and verify the change from legacy layouts to Message profiles`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-29 | full | — |
| C-44.AC-29 | full | — |

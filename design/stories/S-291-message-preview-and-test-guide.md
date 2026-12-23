---
id: S-291
title: "Document preview, test recovery and cleanup"
capability: C-45
kind: docs
layer: L2
depends_on: [S-290, S-239]
covers: [C-45.FR-9, C-45.AC-9]
files_touched:
  - mkdocs.yml
  - design/prd/l1/reference.md
  - web/src/lib/docs-links.json
  - web/e2e/docs-links.spec.ts
  - docs/llms.txt.tmpl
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
verify: "make ci docs-check"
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
- `C-45 acceptance`, `message_test.idle_timeout`, `destination_test.idle_timeout`, `editor help and Destination forms`.
- Update help and screenshot sources with the guide. Regenerate screenshots through the approved documentation target.

## Steps

1. Reconcile versioned evidence from the prerequisite stories against the running example. Identify and rerun only missing or invalidated live cases.
2. Check all three data sources, compare the capability and outcome tables with test evidence and document the ordinary-target warning. Capture the actual restored-session and missing-layout states.
3. Prove the successful and refused or degraded cases in `web/e2e/docs-links.spec.ts`. Check references and examples against the built pages. Finish with `make ci docs-check`.

## Verification

Use an isolated dev installation with fakes. Capture the documented visible results with Playwright and build the site with the project toolchain.

Follow the guide on muster dev from the example input through edit and cleanup. Compare the channel log and Alert Group state before and after. Build the site and follow help links from both forms.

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

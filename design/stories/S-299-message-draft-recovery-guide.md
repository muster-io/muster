---
id: S-299
title: "Document recovery, retention and the limits of restoration"
capability: C-46
kind: docs
layer: L2
depends_on: [S-297, S-298]
covers: [C-46.FR-8, C-46.AC-8]
files_touched:
  - mkdocs.yml
  - design/prd/l1/reference.md
  - web/src/lib/docs-links.json
  - web/e2e/docs-links.spec.ts
  - docs/llms.txt.tmpl
  - web/src/components/message-profile-versions.tsx
  - web/src/components/message-profile-versions.test.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - docs/configure/message-profiles.md
  - docs/configure/organization.md
  - web/e2e/screenshots/message-profiles.spec.ts
  - design/stories/coverage.md
acceptance:
  - "[C-46.FR-8, C-46.AC-8] An operator following the guide can reconcile two editors, restore a retained version through a draft and verify an earlier Alert Group keeps its appearance after a profile is replaced and deleted."
  - "[C-46.AC-8] The guide identifies what F5, closing a tab, loss of storage, pruning and deletion remove. It never promises exported drafts, restoration of deleted assignments or undoing a messenger action."
verify: "make ci docs-check"
operator_attention: false
issue: 1028
---

# S-299. Document recovery, retention and the limits of restoration

## Scope

**IN**

- The guide distinguishes local drafts, tab-bound test references, Undo, current server content, retained versions, Audit log and the lifetime presentation of an Alert Group.

**OUT**

- Product release, deployment, team-specific grants and a Bridge-local composer are separate work.

## Contracts

- [C-46](../prd/l2/C-46-message-drafts-and-profile-history.md) · C-46.FR-8, C-46.AC-8.
- `C-46 acceptance`, `Message profile history`, `Organization retention`, `help links`, `coverage of C-44 through C-46`.
- Update help and screenshot sources with the guide. Regenerate screenshots through the approved documentation target.

## Steps

1. Reconcile versioned evidence from the prerequisite stories against the running example. Identify and rerun only missing or invalidated live cases.
2. Consolidate version migration, concurrent editing, permission and provider evidence. Confirm the coverage table matches the final contracts and update screenshots and localized help without duplicating verified checks.
3. Prove the successful and refused or degraded cases in `web/e2e/docs-links.spec.ts`. Check references and examples against the built pages. Finish with `make ci docs-check`.

## Verification

Use an isolated dev installation with fakes. Capture the documented visible results with Playwright and build the site with the project toolchain.

Follow the recovery guide with two Admin sessions, including a conflict, a storage refusal, a version restore and irreversible deletion. Check the Audit log and a Reopened Alert Group. Build the site and follow links from history and the editor.

**Failure check.** The guide identifies what F5, closing a tab, loss of storage, pruning and deletion remove. It never promises exported drafts, restoration of deleted assignments or undoing a messenger action.

## Open questions

None.

## Notes

- Suggested commit — `docs(docs): document recovery, retention and the limits of restoration`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-46.FR-8 | full | — |
| C-46.AC-8 | full | — |

---
id: S-283
title: "Document and verify the change from legacy layouts to Message profiles"
capability: C-44
kind: docs
layer: L2
depends_on: [S-274, S-275, S-276, S-281, S-282, S-219]
covers: [C-44.FR-29, C-44.AC-29]
files_touched:
  - design/stories/S-282-terraform-message-profiles.md
  - design/stories/README.md
  - mkdocs.yml
  - design/prd/l1/reference.md
  - web/src/lib/docs-links.json
  - web/e2e/docs-links.spec.ts
  - docs/llms.txt.tmpl
  - web/src/components/docs-link.tsx
  - web/src/components/docs-link.test.tsx
  - web/src/components/organization-nav.tsx
  - web/src/components/organization-nav.test.tsx
  - web/src/components/message-profile-list.test.tsx
  - web/src/components/message-profile-editor.tsx
  - web/src/components/message-profile-editor.test.tsx
  - web/src/routes/routes.$routeId_.message-layout.tsx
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
  - web/e2e/screenshots/routes-and-templates.spec.ts
  - test/upgrade/message_profiles_test.go
acceptance:
  - "[C-44.FR-29, C-44.AC-29] An operator following the guide on an upgraded data set can select Detailed for new Alert Groups, retain one Compact Route and verify the old Alert Group remains unchanged until its next applicable event."
  - "[C-44.AC-29] The guide distinguishes body-only bridges, prior layouts and current blocks, documents a failed ambiguous write and makes no downgrade promise. No release relies on a future provider tag."
verify: "make ci docs-check"
operator_attention: false
issue: 1012
---

# S-283. Document and verify the change from legacy layouts to Message profiles

## Scope

**IN**

- The upgrade guide explains choosing Detailed, preserving explicit Route settings and legacy templates, the old API exception for open Alert Groups, safe initial migration, changed defaults, Bridge negotiation and provider adoption.
- Connect the guide to the catalogue, standalone editor and Route editor. Verify the documented upgrade on
  existing data and capture the guide's illustrations separately on a fresh installation.

**OUT**

- S-291 documents simulation and editor tests. S-299 documents drafts and versions.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-29, C-44.AC-29.
- [Cross-story verification](README.md#cross-story-verification) G1–G6, [delivery and performance evidence](../prd/l2/C-44-message-profiles.md#delivery-and-performance-evidence),
  [Bridge v1](../prd/l2/C-44-message-profiles.md#bridge-v1), C-38, C-22, C-33, NFR-1 through NFR-3 and NFR-11.
- `getMessageProfileUpgradeStatus`, `getRoute`, `updateRoute`, `api/bridge.yaml`, `muster bridge check`,
  `docs-links.json`, `GUIDE_ABOUT`, `organizationDocs`, `PageTitle` and the S-300 upgrade fixture.

## Steps

1. Map G1–G6 and the C-44 acceptance cases to named checks, exact revisions, inputs and observed results.
   Reuse valid results from prerequisite stories. Identify missing evidence and rerun each affected case
   when its implementation, fixture or contract changed. Check the integrated server with both SDKs and the
   provider, and compare the load and memory measurements below.
2. Follow the upgrade on the two real binaries. Check the historical and new RabbitMQ Alert Groups, one
   accepted legacy edit and one rejected edit against the fake requests, API and database. Record the results
   before writing the walkthrough.
3. Write the guide and update the Organization, Messages and templates, messenger and bridge author pages,
   navigation, reference and `llms.txt` template. Preserve existing anchors. Cover backup before expansion,
   automatic reconciliation, activation, legacy templates and explicit overrides. State that downgrades
   are unsupported. Explain adoption with either CLI without requiring a future provider tag.
   Check examples against the actual API responses and rendered messages.
4. Add the versioned guide link and localized accessible name. Check both editor entry points, the catalogue
   and the previous layout link with component tests and Playwright. Inspect the prior screenshot spec and
   capture the new guide through the documentation target. Check the resulting pages, anchors and images.
   Finish with `make ci docs-check`.

## Verification

**Upgraded data.** Run `make upgrade-check` with `PREVIOUS_MUSTER` pointing to 0.2.5 and `CANDIDATE_MUSTER`
to a distinct candidate. On PostgreSQL 14 and 17 start 0.2.5 first, before expansion. On each database send
`RabbitMQUnroutableMessages` through the fake Alertmanager. Keep an open Alert Group with its original heading,
explicit layout, templates and delivery history. Record the binary revisions and hashes, schema, Alert Group
and Root message IDs, Thread addresses and fake request counts. Upgrade that same database. Verify activation,
intact history and no publication or edit from the upgrade.

Follow the guide as Admin with Playwright on the upgraded installation. Confirm Compact initially,
explicitly select Compact on one Route and leave a clean Route inheriting. Choose Detailed for the
Organization, change the palette and reload. Check that the explicit
choice remains and no profile or palette change edited an existing Root message. Send new Alerts with distinct
Group key values so they form new Alert Groups. Compare Compact and inherited Detailed on Mattermost and Bridge.
In Detailed check the linked heading, shared labels once, differing pod and instance values and one resolved
row. Add and resolve an Alert in the historical Alert Group. Compare the edits at the original addresses,
the same Root message IDs and the Pinned presentation. Record which fields an accepted old API edit can
change on open Alert Groups and verify its effect separately.

**Failure check.** Read a Route with two Labels blocks and a visible labels projection. Use its
`If-Match` in a legacy PUT, set `own_message_layout=true` and change `message_layout.show_labels` from true
to false. Require 422 `ambiguous_message_profile_field` at `/message_layout/show_labels` with a remedy by
block ID. Show that remedy in the guide. Compare the Route, ETag, Audit log, queued work and fake requests
before and after the refusal. No change may survive.

**Links and illustrations.** Register the guide in `docs-links.json` and `GUIDE_ABOUT`. The catalogue gets
its link through Organization navigation and `PageHeading`. Use `PageTitle` in the standalone editor. On
`/routes/$routeId/message-layout?profile=true` use the Route page's existing title for the profile guide.
Opening the Route without that query still links to `configure/messages-and-templates.md#message-layout`.
Run `make e2e-web` including `web/e2e/docs-links.spec.ts`. At 360 px and a wide viewport in English and
Russian check exactly one localized Guide or Руководство link beside each heading, its accessible name,
versioned destination and new tab. Check read-only access, missing permissions and readiness. Retain
the existing access checks and avoid horizontal page scrolling.

Inspect `web/e2e/screenshots/routes-and-templates.spec.ts` for the previous layout, its anchor and images.
Preserve its checks and rerun `make docs-screenshots GUIDES=routes-and-templates` if affected. Run
`make docs-screenshots GUIDES=message-profiles` on Linux with Docker in the pinned Playwright image. This
starts fresh `muster dev` data and captures English at 1280 × 800. Inspect and commit the referenced images.
Keep Russian and narrow-screen Playwright evidence separate. Only the upgrade fixture proves what survives
from 0.2.5.

**Integrated evidence.** Record the following with the G1–G6 results in the pull request.

- Compare the S-282 UI drift case on Terraform and OpenTofu with the same verified S-281 or later server,
  matching specification and image. Record full revisions. After a UI change the saved destructive plan
  must fail without a partial write. Check both explicit and omitted assignments.
- For each of the Go and Python SDKs match `MUSTER_SPEC_URL` and `MUSTER_IMAGE` to the same final server
  revision. Run `make spec-check`, `make generate-check`, `make ci` and separately `make conformance`.
  Compare the exact PASS and SKIP sets. Check 0.2.5 with current SDKs and the candidate with earlier and
  current SDKs. Keep `TestBridgeSchemaCopies` and `TestBridgeAttachedLine`. Replay the shared corpus through
  the CLI, fake and both examples for all four combinations of `structured_blocks` and `edit_thread_replies`.
  Compare body-only requests, faithful old layouts, ordered blocks, Root edits, Thread replies and Pages.
  An unknown middle block uses its fallback in place. Damage or a missing fallback yields one complete body.
  Verify the original reply ID and address on edit, no edit after capability loss, independent `deleteMessage`
  support and no replacement after `gone` with `edit_window_closed`.
- Compare 0.2.5, Compact and Detailed under the same NFR-1 load. Check zero loss and errors at 50 webhooks/s
  for one minute with 10,000 active Alerts in 1,000 open Alert Groups. Verify ingestion p99 ≤ 1 s and handoff
  p95 ≤ 5 s on fake Mattermost with room in the limiters. Separately check the compose run without a Destination
  under C-01.FR-15. Record the Muster and PostgreSQL peak working sets and compare their sum with 256,000,000
  bytes. Missing samples leave the check open. Report large Alert Groups and repeated renders separately.

## Open questions

None.

## Notes

- Suggested commit — `docs(docs): document and verify the change from legacy layouts to Message profiles`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-29 | full | — |
| C-44.AC-29 | full | — |

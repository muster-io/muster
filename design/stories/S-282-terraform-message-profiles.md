---
id: S-282
title: "Manage Message profiles and explicit assignments in Terraform and OpenTofu (BE)"
capability: C-44
kind: be
layer: L2
repository: muster-io/terraform-provider-muster
depends_on: [S-276, S-281, S-182, S-183, S-187]
covers: [C-44.FR-28, C-44.FR-35, C-44.AC-28]
files_touched:
  - api/openapi.yaml
  - api/MUSTER_VERSION
  - api/MUSTER_COMMIT
  - internal/provider/version.go
  - internal/provider/version_test.go
  - internal/provider/complete_test.go
  - internal/provider/singleton_test.go
  - templates/guides/compatibility.md.tmpl
  - internal/provider/provider.go
  - internal/provider/provider_test.go
  - internal/provider/enums_test.go
  - internal/provider/resource_message_profile.go
  - internal/provider/resource_message_profile_test.go
  - internal/provider/data_source_message_profile_builtin.go
  - internal/provider/data_source_message_profile_builtin_test.go
  - internal/provider/profile_blocks.go
  - internal/provider/profile_blocks_test.go
  - internal/provider/profile_assignment.go
  - internal/provider/profile_assignment_test.go
  - internal/provider/profile_change.go
  - internal/provider/profile_change_test.go
  - internal/provider/profile_plan_test.go
  - internal/provider/route_common.go
  - internal/provider/resource_route.go
  - internal/provider/resource_route_test.go
  - internal/provider/resource_default_route.go
  - internal/provider/resource_default_route_test.go
  - internal/provider/resource_organization.go
  - internal/provider/resource_organization_test.go
  - examples/resources/muster_message_profile/resource.tf
  - examples/resources/muster_message_profile/import.sh
  - examples/data-sources/muster_message_profile_builtin/data-source.tf
  - examples/resources/muster_default_route/resource.tf
  - examples/complete/main.tf
  - templates/guides/upgrading-muster.md.tmpl
acceptance:
  - "[C-44.FR-28, C-44.AC-28] Both tools import a configured Default route without reset. The next apply sets managed_by to terraform. A second plan is empty. Explicit inheritance resets only after the displayed impact is confirmed."
  - "[C-44.FR-35, C-44.AC-28] Drift after planning invalidates a destructive operation. Removing a singleton resource with destroy clears the management mark only. Removing it only from state keeps the mark. An unsupported server fails before mutation."
verify: "make ci testacc"
operator_attention: true
issue: 1011
---

# S-282. Manage Message profiles and explicit assignments in Terraform and OpenTofu (BE)

## Scope

**IN**

- The provider exposes a custom profile resource, read-only built-in lookup by key, ordered blocks with stable IDs and explicit differences. Omission on the Organization or Default route preserves the actual server choice, including first apply.
- Both tools show the effects of an assignment, owner change, transfer or deletion before apply and carry the confirmed operation through a saved plan, including a destroy.

**OUT**

- S-298 adds the test flag and history limit. S-240 retains Maintenance windows and S-244 keeps Loud and Quiet. No provider publication.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-28, C-44.FR-35, C-44.AC-28.
- [C-33](../prd/l2/C-33-terraform-provider.md) · FR-7–9, FR-13–14 and FR-17–19. The existing `profile` on
  `muster_route` selects a Route profile for routing. Keep `message_profile` separate on `muster_route` and
  `muster_default_route`. Use `default_message_profile_id`, `message_status_styles` and `message_label_exclusions`
  on `muster_organization`.
- `muster_message_profile`, `muster_message_profile_builtin`, `getMessageProfileUpgradeStatus`, `listMessageProfiles`,
  `getMessageProfile`, `createMessageProfile`, `updateMessageProfile`, `RouteMessageProfile`, `ProfileOverride`,
  `analyzeMessageProfileChange`, `ProfileImpact`, `ConfirmedProfileChange` and `applyMessageProfileChange`.
- The paths and Make targets belong to `muster-io/terraform-provider-muster` under its own AGENTS.md and MIT licence.
  Only the MIT specification is copied from Muster. Link the provider pull request with `Part of muster-io/muster#1011`.

## Steps

1. Record the provider baseline, existing pin, CLI versions and acceptance matrix. Check the generated client and
   the current Route and Organization schemas, including any changes from S-240 and S-244. Keep their scope separate.
2. Rehearse on an isolated Linux VM with a verified S-281 revision containing S-276. Use the exact
   `api/openapi.yaml` blob and an image built from that same full revision. Record the revision, blob identity
   and image digest. Run a separate `muster dev` from that image and set `MUSTER_ENDPOINT` for `make testacc`.
   Verify the running binary and compare the specification byte for byte. Regenerate the client for this
   rehearsal. Keep the Makefile unchanged. Reserve the public `make spec-sync COMMIT=<full-sha>` and matching
   development image for the check after S-281 merges, before the provider pull request.
3. Register the resource and data source. Check 26 resources and four data sources in `provider_test.go`
   (previously 25 and three). Extend `enums_test.go` to walk the new and changed request bodies, including
   profile creation, update, analysis and confirmation. Check each exposed enumeration with `OneOf` and the
   generated values. Give a reason for each unexposed enumeration. Check the lookup, document and assignment
   round trips below with the generated client.
4. Implement analysis and confirmation for one exact `ProfileChange` at a time. Test saved plans, import,
   management marks and failed confirmations, including destroy. Compare the resulting state with fresh reads.
5. Add the import, resource and data source examples and update the compatibility and upgrade guides.
   Run `make docs` and check the generated pages with `TestDocs_everyPageHasItsExampleAndImport`. Extend
   `TestAccComplete` for the fourth data source and the custom profile, including its collection, object count,
   read by ID, management mark, empty second plan and removal. Exercise import of the custom profile.
   Run `make ci testacc` and run the acceptance tests with each CLI.
6. Before opening the provider pull request, select a public Muster commit on `master` containing the merged
   S-281 changes. Run `make spec-sync COMMIT=<full-sha>` and `make spec-check generate-check` with the ordinary
   public sources. Verify the matching `ghcr.io/muster-io/muster:sha-<first-seven-hex-digits>` image and its
   running revision. Reevaluate any differences from the rehearsal and rerun `make ci testacc` and the CLI
   acceptance matrix on this pair. Only the public pin belongs in the provider pull request.

## Verification

Run in the provider repository on Terraform and OpenTofu, selecting each with `TF_ACC_TERRAFORM_PATH`.
Keep redacted plan output, resource diffs, API results and observed effects for each CLI. Keep credentials,
confirmation values and raw plan files out of the evidence.

**Compatibility and access.** Keep the general minimum at 0.2.0. Exercise an existing configuration on an older
supported server. Before any write requiring Message profiles, distinguish an absent API, an upgrade still in
backfill and denied access. Use a Service account without calling `/me`. Check activation and the required
permissions separately, including profile read, the initiating write, writes to affected resources and access
to referenced Link rules. Follow catalogue cursors and locate Compact and Detailed by `system_key`. Check an
unknown key, a custom name resembling a preset and refusal to manage a built-in as a custom profile.

**Presentation.** Create, read, reorder, edit and import a custom profile. Compare IDs across repeated block
kinds, insertions and moves. Preserve common and per-channel differences, `before` and `after` placement,
local order, Thread overrides and individual resets. Check that a parent edit leaves explicit equal values,
`false` and `[]` pinned. On a new regular Route omission inherits. On update omission keeps the choice.
Use an explicit `inherit` choice in configuration so that omission and a null configuration value cannot
trigger a reset. Compare requests with an absent `profile_id`, explicit inheritance (`profile_id: null`)
and an explicit ID. Distinguish each omitted layer from `{}` clearing it. Check both legacy ownership flags
independently. A change of presentation leaves routing, recipients, language and independent templates intact.

**Adoption and drift.** Configure the Default route outside the provider with an explicit assignment, local
differences and no management mark. Record its ETag and Audit log. Import without a write. With the choice
omitted, the first apply must set `managed_by=terraform` even when the mark is the only change. Read it back
and require an empty second plan. Also adopt the Organization and Default route directly with unrelated fields
only. Keep the Organization's concrete choice and omitted settings on first apply and updates. Change an
assignment in the web UI, observe the warning and retained mark, then verify that an explicit configuration
plans to restore the choice and omission keeps the UI change. Destroy each singleton and check the warning
and removal from state. All settings must survive with only the mark cleared. In a separate run remove
just the state entry and check that the mark remains.

**Review and apply.** Analyze an explicit return to inheritance, a default switch, an owner change, a transfer,
a block deletion and a used profile's destruction. Show the affected IDs, compatible choices, pins, replacements,
resets and every loss from the before and after values, including Thread settings, local order, legacy labels,
layout and saved positions. Include the replacement default and all required Route choices even for destroy.
Refuse an incomplete, incompatible or combined proposal before any write. Complete the replacements and review
the resulting analysis. Save the exact change, opaque confirmation and target ETag with the plan. Set
`managed_by=terraform` on the initiating create or update only. Omit `managed_by` on `delete_profile`.

With each CLI save a plan with `plan -out=...` and apply that file in a fresh process. Submit one logical
operation with the reviewed change, confirmation and original `If-Match`. Only the shared transport may
repeat a write after 429, respecting `Retry-After` (C-33.FR-17). Count requests and verify identical bodies
and preconditions on each attempt. Verify one atomic bulk replacement and reread committed objects and
ETags for state. The impact response describes the earlier revisions. Check the next plan.

**Failure check.** Change the Organization default after saving a Route assignment plan, leaving the Route
ETag unchanged. Check both safeguards independently.

1. During apply the CLI can issue a second `PlanResourceChange` with the prior state and configuration alone.
   This request may read the analysis again. Bind the reviewed change and its dependencies to the computed
   `profile_change_id`. On drift require each CLI to reject the inconsistent final plan specifically at
   `.profile_change_id` before any write. Verify that the Route, ETag and management mark are unchanged.
2. Submit the original change directly to the server with the original confirmation and `If-Match`.
   Require 409 and verify the unchanged Route again. Make a fresh plan, review it and apply it.

Repeat with a stale target (412), a new dependent Route before destroy (409) and withdrawn rights (403).
Use both an API change with `If-Match` and the assignment UI. In `ApplyResourceChange`, including destroy,
never analyze again, refresh the precondition or start another operation. Explain in the plan warning and guide when
to discard a saved plan and review a new one. Check that no partial state, reassignment, successful Audit log
entry or queued work resulted from a refusal. Share the UI drift case and its expected results with S-283.

## Open questions

None.

## Notes

- The maintainer handles repository releases and closure of the linked Muster issue after merge. No release is a prerequisite for this story.
- Suggested commit — `feat(provider): manage Message profiles and explicit assignments in Terraform and OpenTofu`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-28 | full | — |
| C-44.FR-35 | partial | S-259, S-261, S-277, S-280, S-281 |
| C-44.AC-28 | full | — |

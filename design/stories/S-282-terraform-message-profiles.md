---
id: S-282
title: "Manage Message profiles and explicit assignments in Terraform and OpenTofu (BE)"
capability: C-44
kind: be
layer: L2
repository: muster-io/terraform-provider-muster
depends_on: [S-276, S-182, S-183, S-187]
covers: [C-44.FR-28, C-44.FR-35, C-44.AC-28]
files_touched:
  - api/openapi.yaml
  - api/MUSTER_VERSION
  - internal/provider/version.go
  - internal/provider/version_test.go
  - internal/provider/complete_test.go
  - templates/guides/compatibility.md.tmpl
  - internal/provider/provider.go
  - internal/provider/resource_message_profile.go
  - internal/provider/resource_message_profile_test.go
  - internal/provider/data_source_message_profile_builtin.go
  - internal/provider/data_source_message_profile_builtin_test.go
  - internal/provider/profile_blocks.go
  - internal/provider/profile_blocks_test.go
  - internal/provider/route_common.go
  - internal/provider/resource_route.go
  - internal/provider/resource_route_test.go
  - internal/provider/resource_default_route.go
  - internal/provider/resource_default_route_test.go
  - internal/provider/resource_organization.go
  - internal/provider/resource_organization_test.go
  - examples/resources/muster_message_profile/resource.tf
  - examples/resources/muster_default_route/resource.tf
  - templates/guides/upgrading-muster.md.tmpl
  - api/MUSTER_COMMIT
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

**OUT**

- S-298 adds the test flag and history limit. S-240 retains Maintenance windows and S-244 keeps Loud and Quiet. No provider publication.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-28, C-44.FR-35, C-44.AC-28.
- `muster_message_profile`, `muster_message_profile_builtin`, `muster_route`, `muster_default_route`, `muster_organization`, `analyzeMessageProfileChange`, `applyMessageProfileChange`, `C-33.FR-13 and FR-14`.
- The handwritten paths and Make targets belong to `muster-io/terraform-provider-muster` under its own AGENTS.md and MIT licence. Link the PR with `Part of muster-io/muster#<issue>` once assigned.

## Steps

1. Check the server revision, the generated client baseline and the provider acceptance matrix. Confirm the chosen image matches the spec.
2. Pin the merged S-276 server contract and matching image. Synchronize the client and check schema evolution from S-240 and S-244. Test ordering, omission, import, parent changes, explicit reset and a single confirmed bulk replacement with both CLIs. Use the API for authoritative drift on the S-276 baseline. The Assignment UI is delivered later. Supply the fixture to S-283 for an additional UI-originated drift check.
3. Prove the successful and refused or degraded cases in `internal/provider/version_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci testacc`.

## Verification

Run in the provider repository against the server revision named in the PRD. Save both plan outputs and the resource diff, omitting sensitive values.

Run make testacc with the pinned server. Import an already customized Default route, apply only unrelated fields and inspect two plans. Change the assignment through the server API with If-Match, exercise the stale plan, replan and confirm inheritance. Destroy the singleton and read the surviving object.

**Failure check.** Drift after planning invalidates a destructive operation. Removing a singleton resource with destroy clears the management mark only. Removing it only from state keeps the mark. An unsupported server fails before mutation.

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

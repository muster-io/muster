---
id: S-298
title: "Manage test markers and profile history limits in both Terraform tools (BE)"
capability: C-46
kind: be
layer: L2
repository: muster-io/terraform-provider-muster
depends_on: [S-282, S-287, S-295, S-183, S-185]
covers: [C-46.FR-7, C-46.FR-9, C-46.AC-7]
files_touched:
  - api/openapi.yaml
  - api/MUSTER_VERSION
  - internal/provider/version.go
  - internal/provider/version_test.go
  - internal/provider/complete_test.go
  - templates/guides/compatibility.md.tmpl
  - internal/provider/resource_organization.go
  - internal/provider/resource_organization_test.go
  - internal/provider/destination_common.go
  - internal/provider/destination_common_test.go
  - internal/provider/resource_mattermost_destination.go
  - internal/provider/resource_mattermost_destination_test.go
  - internal/provider/resource_telegram_destination.go
  - internal/provider/resource_telegram_destination_test.go
  - internal/provider/resource_slack_destination.go
  - internal/provider/resource_slack_destination_test.go
  - internal/provider/resource_bridge_destination.go
  - internal/provider/resource_bridge_destination_test.go
  - examples/resources/muster_organization/resource.tf
  - examples/resources/muster_mattermost_destination/resource.tf
  - api/MUSTER_COMMIT
  - internal/provider/resource_message_profile.go
  - internal/provider/resource_message_profile_test.go
  - examples/resources/muster_message_profile/resource.tf
acceptance:
  - "[C-46.FR-7, C-46.AC-7] Each tool imports a marked Destination and an Organization with a custom limit, preserves both when omitted, applies explicit changes and produces an empty second plan."
  - "[C-46.FR-9, C-46.AC-7] Limits below 1 or above 100 fail before mutation. A stale destructive change requires a fresh plan. Destroying the Organization resource leaves settings in Muster. Neither tool controls the session timeout. Neither an implicit destroy nor a stale acknowledgement can remove profile versions."
verify: "make ci testacc"
operator_attention: true
issue: 1027
---

# S-298. Manage test markers and profile history limits in both Terraform tools (BE)

## Scope

**IN**

- Terraform and OpenTofu can set the test marker on supported messenger Destinations and configure the Organization retention limit. Omitted fields preserve imported server values. Sessions, versions and drafts are never independent resources.

**OUT**

- S-282 owns the profile schema. Test sessions, per-version resources, a public provider release and a new timeout setting are excluded.

## Contracts

- [C-46](../prd/l2/C-46-message-drafts-and-profile-history.md) · C-46.FR-7, C-46.FR-9, C-46.AC-7.
- `muster_organization`, `destination_common`, `is_test`, `message_profile_history_limit`, `C-33.FR-13 and FR-14`, `api/MUSTER_VERSION`, `muster_message_profile`, `version_loss_acknowledgement`.
- The handwritten paths and Make targets belong to `muster-io/terraform-provider-muster` under its own AGENTS.md and MIT licence. Link the PR with `Part of muster-io/muster#<issue>` once assigned.

## Steps

1. Check the server revision, the generated client baseline and the provider acceptance matrix. Confirm the chosen image matches the spec.
2. Pin the S-295 server containing S-287 and ensure the client includes S-282. Exercise all four Destination resources, optional values, false, import and a retention reduction with a changed server revision. Preserve singleton and managed_by semantics. Present irreversible history loss with the count and retained-set identity in a reviewable plan. Require explicit matching acknowledgement in configuration before destructive apply. Refuse a blind destroy or changed analysis. Use the S-295 API for retention drift before the S-296 UI exists.
3. Prove the successful and refused or degraded cases in `internal/provider/version_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci testacc`.

## Verification

Run in the provider repository against the server revision named in the PRD. Save both plan outputs and the resource diff, omitting sensitive values.

Run make testacc against the same pinned image with Terraform and OpenTofu. Check state after import, two plans, rejected 0 and 101, a stale update after changing the test marker in the UI and the limit through the API and singleton destroy. GET the Organization again and compare the remaining versions. Try deletion with a fresh opaque handle only, then the explicit acknowledgement. Interpose a save at a full limit and verify a replan is required in both tools.

**Failure check.** Limits below 1 or above 100 fail before mutation. A stale destructive change requires a fresh plan. Destroying the Organization resource leaves settings in Muster. Neither tool controls the session timeout. Neither an implicit destroy nor a stale acknowledgement can remove profile versions.

## Open questions

None.

## Notes

- The maintainer handles repository releases and closure of the linked Muster issue after merge. No release is a prerequisite for this story.
- Suggested commit — `feat(provider): manage test markers and profile history limits in both Terraform tools`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-46.FR-7 | full | — |
| C-46.FR-9 | partial | S-295, S-296, S-297 |
| C-46.AC-7 | full | — |

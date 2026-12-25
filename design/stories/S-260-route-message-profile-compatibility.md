---
id: S-260
title: "Assign a Message profile to a Route and preserve the old REST view (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-259, S-210]
covers: [C-44.FR-4, C-44.FR-30, C-44.FR-31, C-44.AC-4]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - design/db/schema.md
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - internal/db/migrations/0089_route_message_profiles.up.sql
  - internal/db/migrations/0089_route_message_profiles.down.sql
  - internal/api/auditlog.go
  - internal/api/auditlog_test.go
  - internal/api/messageprofiles.go
  - internal/api/routes.go
  - internal/api/routes_test.go
  - internal/routing/messageprofiles.go
  - internal/routing/messageprofiles_test.go
  - internal/routing/routes.go
  - internal/routing/query.sql
  - internal/routing/routes_integration_test.go
  - internal/organization/query.sql
  - internal/messageprofiles/profiles.go
  - internal/messageprofiles/resolve.go
  - internal/messageprofiles/write.go
  - internal/messageprofiles/write_test.go
  - internal/messageprofiles/assignment.go
  - internal/messageprofiles/templates.go
  - internal/messageprofiles/templates_test.go
  - internal/messageprofiles/projection.go
  - internal/messageprofiles/projection_test.go
  - internal/routing/messagelayout.go
  - internal/messageprofiles/query.sql
  - design/prd/l1/defaults.md
  - internal/runtime/runtime.go
  - internal/api/server.go
  - test/e2e/manage_message_profiles_test.go
  - test/e2e/route_message_profile_compatibility_test.go
acceptance:
  - "[C-44.FR-4, C-44.AC-4] Returning a GET unchanged or omitting both flags preserves inheritance. Explicit false resets just its own setting and ignores the accompanying value. True with an empty label list stays explicit."
  - "[C-44.FR-30, C-44.FR-31, C-44.AC-4] An ambiguous field in an extended profile returns 422 with an RFC 9457 pointer and a remedy. Reject conflicting old and new inputs atomically. A token restricted to routes:write can still perform a valid old update."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 989
---

# S-260. Assign a Message profile to a Route and preserve the old REST view (BE)

## Scope

**IN**

- A Route including the Default route stores either an explicit choice or inheritance plus sparse common and per-channel differences. The v1 representation keeps both independent ownership flags for labels and layout. The four old blocks are a projection.

**OUT**

- S-301 applies accepted legacy fields to the exact open Alert Groups. S-261 handles destructive switches.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-4, C-44.FR-30, C-44.FR-31, C-44.AC-4.
- `createRoute`, `getRoute`, `updateRoute`, `RouteMessageLayout`, `RouteMessageProfile`, `routes`, `own_message_labels`, `own_message_layout`, `ambiguous_message_profile_field`, `C-38.FR-5`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Prepare the additive migration and document the read and write boundary. Verify the previous state remains readable and a disposable database completes up, down and up.
2. Define a typed correspondence between old fields and stable slots for every relevant channel. Check a unique mapping for explicit deltas, including split text, while preserving unrelated order and overrides. Test route and profile permissions together for new references.
3. Prove the successful and refused or degraded cases in `test/e2e/route_message_profile_compatibility_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

PUT /routes/{route_id} with If-Match on ordinary and Default routes. Read projected labels, clear only the layout and round-trip the response. Try changing show_labels against two indistinguishable label blocks. Check /message_layout/show_labels and the original ETag.

**Failure check.** An ambiguous field in an extended profile returns 422 with an RFC 9457 pointer and a remedy. Reject conflicting old and new inputs atomically. A token restricted to routes:write can still perform a valid old update.

## Open questions

None.

## Notes

- The file list includes the migration version checks, profile and Organization writes that must preserve
  dependent Route differences, the shared override encoder and the Route Audit log permission checks.
  The Organization impact fixture now changes the Alerts limit because Detailed has two Labels blocks.
  The shared template checks also need to exercise Route templates hidden by every channel override.
  Keep assignment and projection separate from the Route CRUD and exercise both independently.

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): assign a Message profile to a Route and preserve the old REST view`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-4 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-259, S-261, S-270, S-271, S-272, S-273, S-277, S-278, S-281 |
| C-44.FR-31 | partial | S-262, S-301, S-276 |
| C-44.AC-4 | full | — |

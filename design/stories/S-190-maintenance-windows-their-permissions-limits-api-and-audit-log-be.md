---
id: S-190
title: Maintenance windows with their Permissions, limits, API and Audit log (BE)
capability: C-34
kind: be
layer: L2
depends_on: [S-115, S-118, S-169]
covers: [C-34.FR-1, C-34.FR-2, C-34.FR-3, C-34.FR-4, C-34.FR-5, C-34.FR-21, C-34.AC-1, C-34.AC-2]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/db/migrations/00NN_maintenance_windows.up.sql
  - internal/db/migrations/00NN_maintenance_windows.down.sql
  - design/db/schema.md
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - internal/publicid/publicid.go
  - internal/publicid/publicid_test.go
  - sqlc.yaml
  - internal/maintenance/windows.go
  - internal/maintenance/windows_test.go
  - internal/maintenance/limits.go
  - internal/maintenance/limits_test.go
  - internal/maintenance/query.sql
  - internal/maintenance/maintenance_integration_test.go
  - internal/api/maintenancewindows.go
  - internal/api/maintenancewindows_test.go
  - internal/api/integrations.go
  - internal/api/routes.go
  - internal/api/teams.go
  - internal/api/problem.go
  - internal/api/server.go
  - internal/api/server_test.go
  - internal/runtime/runtime.go
  - internal/auth/auth_integration_test.go
  - design/prd/l1/reference.md
  - design/prd/l1/defaults.md
  - design/prd/L2.md
  - design/prd/l2/C-34-maintenance-windows.md
  - docs/install/versions.md
  - test/e2e/maintenancewindows_test.go
acceptance:
  - "[C-34.FR-2, C-34.FR-5, C-34.AC-1] A Service account whose Role is Responder opens a window on a Team with `createMaintenanceWindow`, a Responder who is not in the Team closes it with `endMaintenanceWindow` (the API half of C-34.AC-1; the close from the UI is S-194's), and the Audit log records `maintenance_window.created` and `maintenance_window.updated` with a before/after diff, the actor and the Transport; a Viewer reads windows with `maintenance:read` and gets `403` on `createMaintenanceWindow` (`maintenancewindows_test.go`, `test/e2e/maintenancewindows_test.go`)."
  - "[C-34.FR-4, C-34.AC-1] The API takes the start and the end as RFC 3339 times with an offset (a `+03:00` offset and a `Z` time name the same instant) and returns them in UTC (`maintenancewindows_test.go`)."
  - "[C-34.FR-3, C-34.AC-1] A window whose end is not after its start or is in the past, whose planned start is in the past, that lasts longer or starts further ahead than `maintenance.limits` (7 days, 90 days), or whose object is the built-in \"Muster\" Integration is refused with `422` at the pointer of the field; a missing or stale `If-Match` gets `428` and `412` (`windows_test.go`, `limits_test.go`, `maintenancewindows_test.go`)."
  - "[C-34.FR-1, C-34.FR-3, C-34.AC-2] A planned window changes in every field but its object and is deleted; an active one changes its end, its reason and `maintenance.urgent_passes` only (a change of its start gets `422`), is closed with `endMaintenanceWindow`, which sets its end to now, and is refused deletion with `409`; an ended one refuses every change with `409`; the object never changes (`windows_test.go`, `maintenancewindows_test.go`)."
  - "[C-34.FR-1] A window is one row, and its state — `planned`, `active`, `ended` — is read from `starts_at`, `ends_at` and `closed_at` at the business clock, with no `timers` row: a planned window reads `active` once the development clock passes its start and `ended` once it passes its end, and a closed one reads `ended` at once (`windows_test.go`, `maintenance_integration_test.go`, `test/e2e/maintenancewindows_test.go`)."
  - "[C-34.FR-1, C-34.FR-21] `listMaintenanceWindows` pages by cursor and filters by `object_type`, `object_id` and `state`; `getIntegration`, `getRoute` and `getTeam` read `maintenance` {`windows`: the active windows, `kept_back_count`}, which is 0 until S-191 (`maintenancewindows_test.go`, `maintenance_integration_test.go`)."
  - "[C-34.FR-2] The migration adds the Permissions `maintenance:read` (Admin, Responder, Viewer) and `maintenance:write` (Admin, Responder), and reference.md moves them from the table of L2 into the main tables, so `TestIntegrationRoleMatrix` counts them (`auth_integration_test.go`)."
verify: "make ci test-integration e2e-go docs-check"
operator_attention: true
issue: 797
---

# S-190. Maintenance windows with their Permissions, limits, API and Audit log (BE)

## Scope

**IN**

- The window as an object: one row covering one Integration, one Route or one Team, a start, an end, a reason and
  `maintenance.urgent_passes`; planned, active and ended by the business clock, read from its start, its end and its
  early close with no timer; created from now or planned, changed, closed and deleted by the rules of C-34.FR-3, with
  `maintenance.limits`, `If-Match` and the refusal of a window on the built-in "Muster" Integration (C-34.FR-1, FR-3,
  FR-4).
- The Permissions `maintenance:read` and `maintenance:write`, the Audit log entries of what the API does to a window and
  the API resource `maintenance-windows` with `public_id` prefix `MW`, with its `end` operation (C-34.FR-2, FR-5,
  FR-21).
- The active windows on the reads of an Integration, a Route and a Team (C-34.FR-21).

**OUT**

- The timer rows of the start and the end, the work rows they leave for the Alert Groups, the Leader's pruning of ended
  windows and the cascade of a deleted Integration, Route or Team: S-241.
- Which Alert Groups a window keeps back: S-191 (the rules and the state at an Alert Group's own moments) and S-242 (a
  window's start, end, early close, change and deletion, and the log events `maintenance_window_started` and
  `maintenance_window_ended`). What is delivered: S-192 and S-243. Chains, Notification rules, calls, the ack timeout
  and Reminders: S-193.
- The `kept_back` filter and fields of Alert Groups and `kept_back_count`: S-191. The metrics: S-191, S-242 and S-243.
- The pages: S-194 and S-195. The documentation: S-196. The Terraform resource `muster_maintenance_window`: S-240, in
  the provider's repository.

## Contracts

- **Spec** (`api/openapi.yaml`, changed first, then generated): tag `maintenance-windows` with `listMaintenanceWindows`
  (`GET /maintenance-windows`, `maintenance:read`; `cursor`, `limit`, `object_type`, `object_id`, `state`),
  `createMaintenanceWindow` (`POST`, `maintenance:write`), `getMaintenanceWindow`, `updateMaintenanceWindow` (`PUT`,
  `If-Match`), `deleteMaintenanceWindow` (planned only) and `endMaintenanceWindow`
  (`POST /maintenance-windows/{maintenance_window_id}/end`). Schemas `MaintenanceWindow` {`id`, `object` ({`type`:
  `integration`, `route` or `team`; `id`; `name`}), `start`, `end` (RFC 3339 with an offset in, UTC out), `reason`,
  `urgent_passes`, `state`, `created_by` (`ActorRef`), `kept_back_count`}, `MaintenanceWindowInput`,
  `MaintenanceWindowRef`; `Integration`, `Route` and `Team` gain `maintenance` {`windows`, `kept_back_count`};
  `PublicId` and `api/README.md` gain the prefix `MW`; the problem codes of the refusals (`maintenance_window_ended`,
  `maintenance_window_active`, `maintenance_window_planned` — `endMaintenanceWindow` on a window that has not started,
  which is deleted instead —, `maintenance_object_builtin`, `out_of_range` at `/start` and `/end`) join
  `internal/api/problem.go`. The Permissions join the `Permission` schema. `kept_back_count` reads 0 until S-191 counts
  it.
- **Schema** (a new migration, expand only; the number is assigned by the orchestrator at dispatch; `schema.md` §4 and
  §5): `maintenance_windows` — `id`, `org_id`, `public_id` (`CHECK ~ '^MW[0-9A-HJKMNP-TV-Z]{12}$'`), `object_type`,
  `integration_id`, `route_id`, `team_id` (exactly one set, by a CHECK; each FK `ON DELETE RESTRICT`, since the owning
  domain closes or deletes the windows first, S-241), `starts_at`, `ends_at` (`CHECK (ends_at > starts_at)`), `reason`,
  `urgent_passes boolean NOT NULL DEFAULT false`, `created_by_user_id` and `created_by_service_account_id` (exactly one
  set, by a CHECK, as in `schedule_overrides`, since a Service account opens windows), `created_at`, `updated_at`,
  `closed_at`, `released_at` (the
  moment the window's release row was inserted, by its end, its early close or the close of its object; written by
  S-241 under the window's row lock and read by S-191, added here so that the table's one migration carries every
  column, as S-202 adds `resolved_with_id`), `version` for the ETag; indexes by object and by `(org_id, ends_at)`,
  which the pruning of S-241 and the check of S-191 for an active window read. The Permissions are seeded by the
  migration as `0025` and `0046` do for theirs. The `timers` table is not changed here: the timer rows of a window are
  S-241's.
- **State** (C-34.FR-1): `planned` while the business clock is before `starts_at`, `active` from `starts_at` until
  `ends_at`, `ended` from `ends_at`; closing early sets `ends_at` and `closed_at` to now. The state is computed on every
  read and in the filter `state` of `listMaintenanceWindows` from the business clock, so no timer is needed to read it.
  `released_at` stays null here; S-241 stamps it.
- **Package** (`internal/maintenance`, ADR-0016: flat CRUD, `org_id` in every query): `windows.go` — the rules of
  C-34.FR-3, the state by the business clock and the Audit log with a before/after diff; `limits.go` —
  `maintenance.limits`.
- **Imports** (ADR-0016: an interface is declared by its consumer; the same choice is stated in S-191 and S-241, so that
  no import cycle arises, `groups` → `routing` → `maintenance` → `groups` among them): `maintenance` imports none of
  `routing`, `teams`, `integrations`, `groups` or `delivery`; it reads the names it needs for the windows' objects
  (`MaintenanceWindow.object.name`, the existence of the object, its `org_id`) with its own queries in
  `internal/maintenance/query.sql`. The API handlers import `maintenance`, and `internal/api/integrations.go`,
  `routes.go` and `teams.go` read the active windows of their object through it; `internal/runtime` builds the service.
- **Settings**: `maintenance.limits` (P-92), `maintenance.start_grace`, `maintenance.presets` (read by the UI),
  `maintenance.urgent_passes`. `maintenance.start_grace` (`StartGrace` in `limits.go`): a start up to 5 minutes before
  the business clock's now opens the window from now, at now to the second, as an Override's start may be
  (`OverrideGrace`), so that a request that sends its own "now" is not refused for the time it took to arrive; the
  maintainer confirmed it with P-92.
- **Log events**: none here; `maintenance_window_started` and `maintenance_window_ended` are S-242's.
- **Documents**: reference.md moves the two Permissions into the Permissions tables; defaults.md and L2.md §5.3 confirm
  P-92 after the live check below; `docs/install/versions.md` notes the migration.

## Steps

1. Write the migration, `schema.md` and the public id prefix. Check: `make test-integration` runs up, down and up;
   `migrate_test.go` finds the table and the Permissions.
2. Write the domain package: rules, limits, state by clock, the Audit log. Check: `windows_test.go`, `limits_test.go`
   with a manual clock (a planned start in the past, a length over 7 days, a start over 90 days ahead, the built-in
   Integration, the state before, during and after a window).
3. Add the spec, the handlers and the reads of the three objects. Check: `make generate-check`;
   `maintenancewindows_test.go`; `maintenance_integration_test.go` (the filters of the list and the state by the
   business clock).
4. Add the documents. Check: `make ci test-integration docs-check` (`docs/install/versions.md` and the reference pages
   are checked there).
5. Write `test/e2e/maintenancewindows_test.go` (not `maintenance_windows_test.go`: Go reads the suffix `_windows` as
   a build constraint and would build that file on Windows only). Check: the Verification below.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; CLK=localhost:8082/_dev/clock   # A: the admin's token; S: a Service account (Responder) token; R: a Responder's token, a person who is not in the Team "payments"; V: a Viewer's
NOW=$(curl -s $CLK | jq -r .now)
# a Service account opens a window on the Team "payments" (TP) for 30 minutes
W=$(curl -s -H "$S" -X POST $API/maintenance-windows -d "{\"object\":{\"type\":\"team\",\"id\":\"$TP\"},\"start\":\"$NOW\",\"end\":\"$(date -u -d "$NOW +30 min" +%FT%TZ)\",\"reason\":\"deploy\"}" | jq -r .id)
curl -s -H "$A" $API/maintenance-windows/$W | jq -c '{state, reason, urgent_passes}'   # {"state":"active","reason":"deploy","urgent_passes":false}
curl -s -H "$A" $API/teams/$TP | jq -c '.maintenance | {n: (.windows | length), kept_back_count}'   # {"n":1,"kept_back_count":0}
curl -s -o /dev/null -w '%{http_code}\n' -H "$V" -X POST $API/maintenance-windows -d "{\"object\":{\"type\":\"team\",\"id\":\"$TP\"},\"start\":\"$NOW\",\"end\":\"$(date -u -d "$NOW +30 min" +%FT%TZ)\"}"  # 403
curl -s -H "$V" $API/maintenance-windows | jq '.items | length'                            # 1
# refusals
curl -s -H "$A" -X POST $API/maintenance-windows -d "{\"object\":{\"type\":\"team\",\"id\":\"$TP\"},\"start\":\"$NOW\",\"end\":\"$(date -u -d "$NOW +8 days" +%FT%TZ)\"}" | jq -c '{status, code: .errors[0].code}'   # {"status":422,"code":"out_of_range"}
curl -s -H "$A" -X POST $API/maintenance-windows -d "{\"object\":{\"type\":\"integration\",\"id\":\"$MUSTER_INTEGRATION\"},\"start\":\"$NOW\",\"end\":\"$(date -u -d "$NOW +1 hour" +%FT%TZ)\"}" | jq -c '{status, code: .errors[0].code}'  # {"status":422,"code":"maintenance_object_builtin"}
# an active window refuses deletion and a change of its start; it is closed, never deleted
curl -s -o /dev/null -w '%{http_code}\n' -H "$A" -X DELETE $API/maintenance-windows/$W   # 409
# a planned window reads active and then ended as the development clock passes its times, with no timer
P=$(curl -s -H "$A" -X POST $API/maintenance-windows -d "{...a Route R, start now+10 min, end now+20 min...}" | jq -r .id)
curl -s -H "$A" $API/maintenance-windows/$P | jq -r .state                                   # planned
curl -s -X POST $CLK -d '{"advance_seconds": 660}' > /dev/null
curl -s -H "$A" $API/maintenance-windows/$P | jq -r .state                                   # active
curl -s -H "$A" "$API/maintenance-windows?state=active&object_type=route" | jq '.items | length'   # 1
curl -s -X POST $CLK -d '{"advance_seconds": 700}' > /dev/null
curl -s -H "$A" $API/maintenance-windows/$P | jq -r .state                                   # ended
# the Responder closes the first window; the Audit log has both entries
curl -s -H "$R" -X POST $API/maintenance-windows/$W/end | jq -r .state                       # ended
curl -s -H "$A" "$API/audit-log?limit=10" | jq -c '[.items[].action] | map(select(startswith("maintenance_window")))'
# ["maintenance_window.updated","maintenance_window.created", ...]
```

`test/e2e/maintenancewindows_test.go` repeats these checks and adds a planned window changed in every field and
deleted, a stale `If-Match`, and the filters of the list by object and by state.

## Open questions

1. **Columns (settled).** The PRD names the table and its fields in prose only; this contract names the columns above.
   Settled by the maintainer (journal D764): the names of the 0.2.x stories are accepted.

## Notes

- Suggested commit: `feat(maintenance): add maintenance windows with their api, permissions and audit log`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. The migration number
  is assigned by the orchestrator at dispatch; it replaces no CHECK.
- Interim on `edge` until S-191: `kept_back_count` reads 0; nothing is kept back yet, so this is true. Until S-241 a
  window has no timer rows: its state follows the clock, but nothing happens at its start and end, and until S-242
  nothing is decided there.
- Interim on `edge` until S-241: Integrations, Routes and Teams are deleted softly, so the foreign keys of
  `maintenance_windows` never act on their deletion, and nothing closes or deletes the windows of a deleted object yet:
  its planned windows still start and its active ones run to their end. Do not delete an object that has a window on
  `edge` until S-241 merges.
- `operator_attention` is true because the maintainer confirms P-92 (the 7 and 90 days) after the live check, as
  S-131 does for its provisional values.
- Windows never repeat (C-34.FR-1): the documentation of S-196 shows a scheduled CI job.
- A window on the Default route is allowed: it is a Route.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-34.FR-1 | partial | the object and its state by the business clock; the timer rows that any replica claims are S-241's |
| C-34.FR-2 | full | |
| C-34.FR-3 | partial | the rules of opening, planning, changing, closing and deleting; the cascade of a deleted object and the retention of ended windows are completed by S-241 |
| C-34.FR-4 | partial | the API's times (RFC 3339 in, UTC out); the UI's time zone is completed by S-194 |
| C-34.FR-5 | partial | the Audit log of what the API does to a window; that of the cascade is S-241's; the start and the end as log events and as lifecycle events of the Alert Groups are S-242's |
| C-34.FR-21 | partial | the resource and the reads of the three objects; `kept_back` on Alert Groups and `kept_back_count` are S-191's, in webhooks S-192's |
| C-34.AC-1 | partial | the API half: the Service account, the Responder who closes through the API, the Viewer, the refusals; "a Responder closes it from the UI" is completed by S-194 |
| C-34.AC-2 | partial | the changes, the close and the refusals; the cascade of a deleted Team, Route or Integration is completed by S-241 |

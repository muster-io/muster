-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

-- Maintenance windows (C-34): the windows of the Organization with their objects and who opened them, and the
-- Integrations, Routes and Teams a window may cover, read here so that this package imports none of their domains.

-- ListWindows reads a page of the windows, the latest start first, after a cursor, each with the name of its object
-- and its maker. The filters are optional: @object_type, one object by the public_id of its type — the caller sets
-- the one of @integration_public_id, @route_public_id and @team_public_id that its prefix names, and the id is
-- resolved in its own table, so that the index of that object column serves the filter — and @state at @now, the
-- business clock: planned before the start, active from the start until the end, ended from the end or the early
-- close, which set the end to its time.
-- name: ListWindows :many
SELECT w.id, w.public_id, w.object_type, w.starts_at, w.ends_at, w.reason, w.urgent_passes, w.created_at,
       w.closed_at, w.version,
       (SELECT count(*)
        FROM alert_group_maintenance_windows k
        WHERE k.org_id = w.org_id AND k.maintenance_window_id = w.id)::bigint AS kept_back_count,
       coalesce(i.public_id, r.public_id, t.public_id)::text AS object_public_id,
       coalesce(i.name, r.name, t.name)::text AS object_name,
       u.public_id AS by_user_public_id, u.name AS by_user_name, u.login AS by_user_login,
       u.status AS by_user_status, sa.public_id AS by_service_account_public_id,
       sa.name AS by_service_account_name, sa.status AS by_service_account_status
FROM maintenance_windows w
LEFT JOIN integrations i ON i.org_id = w.org_id AND i.id = w.integration_id
LEFT JOIN routes r ON r.org_id = w.org_id AND r.id = w.route_id
LEFT JOIN teams t ON t.org_id = w.org_id AND t.id = w.team_id
LEFT JOIN users u ON u.org_id = w.org_id AND u.id = w.created_by_user_id
LEFT JOIN service_accounts sa ON sa.org_id = w.org_id AND sa.id = w.created_by_service_account_id
WHERE w.org_id = @org_id
  AND (sqlc.narg('object_type')::text IS NULL OR w.object_type = sqlc.narg('object_type')::text)
  AND (sqlc.narg('integration_public_id')::text IS NULL
       OR w.integration_id = (SELECT oi.id FROM integrations oi
                              WHERE oi.org_id = @org_id AND oi.public_id = sqlc.narg('integration_public_id')::text))
  AND (sqlc.narg('route_public_id')::text IS NULL
       OR w.route_id = (SELECT orr.id FROM routes orr
                        WHERE orr.org_id = @org_id AND orr.public_id = sqlc.narg('route_public_id')::text))
  AND (sqlc.narg('team_public_id')::text IS NULL
       OR w.team_id = (SELECT ot.id FROM teams ot
                       WHERE ot.org_id = @org_id AND ot.public_id = sqlc.narg('team_public_id')::text))
  AND (sqlc.narg('state')::text IS NULL
       OR (sqlc.narg('state')::text = 'planned' AND w.starts_at > @now AND w.closed_at IS NULL)
       OR (sqlc.narg('state')::text = 'active' AND w.starts_at <= @now AND w.ends_at > @now
           AND w.closed_at IS NULL)
       OR (sqlc.narg('state')::text = 'ended' AND (w.ends_at <= @now OR w.closed_at IS NOT NULL)))
  AND (sqlc.narg('after_id')::bigint IS NULL
       OR (w.starts_at, w.id) < (sqlc.narg('after_start')::timestamptz, sqlc.narg('after_id')::bigint))
ORDER BY w.starts_at DESC, w.id DESC
LIMIT @page_size;

-- ListActiveWindows reads the windows of one object that are active at @now, the business clock, the earliest start
-- first, at most @page_size, each with the name of its object and its maker. The caller sets the one of
-- @integration_public_id, @route_public_id and @team_public_id of the object's type; its id is resolved in its own
-- table and the window's end is bounded by @now, so that the index of that object column, or the one on
-- (org_id, ends_at), serves the read and the windows that have ended are never scanned.
-- name: ListActiveWindows :many
SELECT w.id, w.public_id, w.object_type, w.starts_at, w.ends_at, w.reason, w.urgent_passes, w.created_at,
       w.closed_at, w.version,
       (SELECT count(*)
        FROM alert_group_maintenance_windows k
        WHERE k.org_id = w.org_id AND k.maintenance_window_id = w.id)::bigint AS kept_back_count,
       coalesce(i.public_id, r.public_id, t.public_id)::text AS object_public_id,
       coalesce(i.name, r.name, t.name)::text AS object_name,
       u.public_id AS by_user_public_id, u.name AS by_user_name, u.login AS by_user_login,
       u.status AS by_user_status, sa.public_id AS by_service_account_public_id,
       sa.name AS by_service_account_name, sa.status AS by_service_account_status
FROM maintenance_windows w
LEFT JOIN integrations i ON i.org_id = w.org_id AND i.id = w.integration_id
LEFT JOIN routes r ON r.org_id = w.org_id AND r.id = w.route_id
LEFT JOIN teams t ON t.org_id = w.org_id AND t.id = w.team_id
LEFT JOIN users u ON u.org_id = w.org_id AND u.id = w.created_by_user_id
LEFT JOIN service_accounts sa ON sa.org_id = w.org_id AND sa.id = w.created_by_service_account_id
WHERE w.org_id = @org_id
  AND w.ends_at > @now AND w.starts_at <= @now AND w.closed_at IS NULL
  AND (sqlc.narg('integration_public_id')::text IS NULL
       OR w.integration_id = (SELECT oi.id FROM integrations oi
                              WHERE oi.org_id = @org_id AND oi.public_id = sqlc.narg('integration_public_id')::text))
  AND (sqlc.narg('route_public_id')::text IS NULL
       OR w.route_id = (SELECT orr.id FROM routes orr
                        WHERE orr.org_id = @org_id AND orr.public_id = sqlc.narg('route_public_id')::text))
  AND (sqlc.narg('team_public_id')::text IS NULL
       OR w.team_id = (SELECT ot.id FROM teams ot
                       WHERE ot.org_id = @org_id AND ot.public_id = sqlc.narg('team_public_id')::text))
ORDER BY w.starts_at, w.id
LIMIT @page_size;

-- GetWindow reads a window with the name of its object and its maker.
-- name: GetWindow :one
SELECT w.id, w.public_id, w.object_type, w.starts_at, w.ends_at, w.reason, w.urgent_passes, w.created_at,
       w.closed_at, w.version,
       (SELECT count(*)
        FROM alert_group_maintenance_windows k
        WHERE k.org_id = w.org_id AND k.maintenance_window_id = w.id)::bigint AS kept_back_count,
       coalesce(i.public_id, r.public_id, t.public_id)::text AS object_public_id,
       coalesce(i.name, r.name, t.name)::text AS object_name,
       u.public_id AS by_user_public_id, u.name AS by_user_name, u.login AS by_user_login,
       u.status AS by_user_status, sa.public_id AS by_service_account_public_id,
       sa.name AS by_service_account_name, sa.status AS by_service_account_status
FROM maintenance_windows w
LEFT JOIN integrations i ON i.org_id = w.org_id AND i.id = w.integration_id
LEFT JOIN routes r ON r.org_id = w.org_id AND r.id = w.route_id
LEFT JOIN teams t ON t.org_id = w.org_id AND t.id = w.team_id
LEFT JOIN users u ON u.org_id = w.org_id AND u.id = w.created_by_user_id
LEFT JOIN service_accounts sa ON sa.org_id = w.org_id AND sa.id = w.created_by_service_account_id
WHERE w.org_id = @org_id AND w.public_id = @public_id;

-- LockWindow locks a window FOR UPDATE for a change, its close or its deletion.
-- name: LockWindow :one
SELECT id
FROM maintenance_windows
WHERE org_id = @org_id AND public_id = @public_id
FOR UPDATE;

-- InsertWindow opens or plans a window.
-- name: InsertWindow :exec
INSERT INTO maintenance_windows (
    org_id, public_id, object_type, integration_id, route_id, team_id, starts_at, ends_at, reason, urgent_passes,
    created_by_user_id, created_by_service_account_id, created_at, updated_at
)
VALUES (
    @org_id, @public_id, @object_type, sqlc.narg('integration_id')::bigint, sqlc.narg('route_id')::bigint,
    sqlc.narg('team_id')::bigint, @starts_at, @ends_at, @reason, @urgent_passes,
    sqlc.narg('created_by_user_id')::bigint, sqlc.narg('created_by_service_account_id')::bigint, @now, @now
);

-- UpdateWindow replaces the span, the reason, the setting and the early close of a window and bumps its version.
-- name: UpdateWindow :exec
UPDATE maintenance_windows
SET starts_at = @starts_at, ends_at = @ends_at, reason = @reason, urgent_passes = @urgent_passes,
    closed_at = sqlc.narg('closed_at')::timestamptz, updated_at = @now, version = version + 1
WHERE org_id = @org_id AND id = @id;

-- DeleteWindow deletes a planned window.
-- name: DeleteWindow :exec
DELETE FROM maintenance_windows
WHERE org_id = @org_id AND id = @id;

-- LockIntegration reads an Integration that is not deleted, with whether it is the built-in one, FOR SHARE before a
-- window of it is created: a deletion of the Integration, which locks it first, either sees the window or makes the
-- creation wait and then find the Integration deleted.
-- name: LockIntegration :one
SELECT id, public_id, name, builtin
FROM integrations
WHERE org_id = @org_id AND public_id = @public_id AND deleted_at IS NULL
FOR SHARE;

-- LockRoute reads a Route that is not deleted FOR SHARE before a window of it is created, as LockIntegration, and
-- before a batch of a window's work row locks the window (effects.go), so that the Route's deletion, which locks it
-- FOR NO KEY UPDATE before its windows, waits for the batch or the batch for it.
-- name: LockRoute :one
SELECT id, public_id, name
FROM routes
WHERE org_id = @org_id AND public_id = @public_id AND deleted_at IS NULL
FOR SHARE;

-- LockTeam reads a Team that is not deleted FOR SHARE before a window of it is created, and before a batch of a
-- window's work row locks the window, as LockRoute.
-- name: LockTeam :one
SELECT id, public_id, name
FROM teams
WHERE org_id = @org_id AND public_id = @public_id AND deleted_at IS NULL
FOR SHARE;

-- The moments of a window (C-34.FR-1, FR-16): the timer rows of its start and its end, which the timer worker of any
-- replica claims on the business clock, and the work rows they leave in open_group_updates for the Alert Groups the
-- window covers (schema.md §4.10, §5).

-- SetWindowTimer sets the timer of the start or the end of a window at its deadline, a new lease to claim. The subject
-- is the window: the conflict is on timers_maintenance_window_key, never timers_alert_group_key.
-- name: SetWindowTimer :exec
INSERT INTO timers (org_id, maintenance_window_id, kind, deadline, created_at, updated_at)
VALUES (@org_id, @maintenance_window_id::bigint, @kind::text, @deadline, @now, @now)
ON CONFLICT (maintenance_window_id, kind) WHERE maintenance_window_id IS NOT NULL
DO UPDATE SET deadline = excluded.deadline, lease_owner = NULL, lease_until = NULL, attempts = 0,
              updated_at = excluded.updated_at;

-- DeleteWindowTimers removes the timers of a window that is closed or released.
-- name: DeleteWindowTimers :exec
DELETE FROM timers
WHERE org_id = @org_id AND maintenance_window_id = @maintenance_window_id::bigint;

-- LockWindowByID locks a window FOR UPDATE in the transaction of its timer and reads its span, its early close and
-- whether its release was queued.
-- name: LockWindowByID :one
SELECT id, public_id, starts_at, ends_at, closed_at, released_at
FROM maintenance_windows
WHERE org_id = @org_id AND id = @id
FOR UPDATE;

-- ReleaseWindow stamps the moment the release of a window was queued, under the window's row lock and in the
-- transaction that inserts its release row: a window whose released_at is set keeps nothing back any more.
-- name: ReleaseWindow :exec
UPDATE maintenance_windows
SET released_at = @now::timestamptz
WHERE org_id = @org_id AND id = @id AND released_at IS NULL;

-- InsertWindowUpdate inserts the work row of a moment of a window, a keep_back row without a cause or a release row
-- with its cause, unless a row of the window, kind and cause still waits: that row covers the moment, since its run
-- reads the window as it is then.
-- name: InsertWindowUpdate :exec
INSERT INTO open_group_updates (org_id, kind, maintenance_window_id, cause, requested_at)
VALUES (@org_id, @kind::text, @maintenance_window_id::bigint, sqlc.narg('cause')::text, @requested_at)
ON CONFLICT (maintenance_window_id, kind, (coalesce(cause, ''))) WHERE maintenance_window_id IS NOT NULL
DO NOTHING;

-- NotifyWorkers wakes the workers that listen on @channel on every replica once the transaction commits: the timer
-- workers after a timer was set, the open Alert Group update workers after a work row was inserted.
-- name: NotifyWorkers :exec
SELECT pg_notify(@channel::text, '');

-- LockIntegrationWindows locks FOR UPDATE, in id order, the windows of the Integration @object_id that neither ended
-- at @now nor were closed: the active and planned windows that its deletion closes or deletes. The object column is
-- compared alone and the end bounded by @now, so that maintenance_windows_integration_idx serves the read under any
-- plan and the ended windows, which stay, are never scanned.
-- name: LockIntegrationWindows :many
SELECT w.public_id
FROM maintenance_windows w
WHERE w.org_id = @org_id AND w.integration_id = @object_id::bigint AND w.ends_at > @now AND w.closed_at IS NULL
ORDER BY w.id
FOR UPDATE;

-- LockRouteWindows locks the windows of the Route @object_id that its deletion closes or deletes, on
-- maintenance_windows_route_idx, as LockIntegrationWindows.
-- name: LockRouteWindows :many
SELECT w.public_id
FROM maintenance_windows w
WHERE w.org_id = @org_id AND w.route_id = @object_id::bigint AND w.ends_at > @now AND w.closed_at IS NULL
ORDER BY w.id
FOR UPDATE;

-- LockTeamWindows locks the windows of the Team @object_id that its deletion closes or deletes, on
-- maintenance_windows_team_idx, as LockIntegrationWindows.
-- name: LockTeamWindows :many
SELECT w.public_id
FROM maintenance_windows w
WHERE w.org_id = @org_id AND w.team_id = @object_id::bigint AND w.ends_at > @now AND w.closed_at IS NULL
ORDER BY w.id
FOR UPDATE;

-- GetRetentionAuditLogDays reads retention.audit_log, in days, for which ended windows are kept (C-34.FR-3).
-- name: GetRetentionAuditLogDays :one
SELECT retention_audit_log_days
FROM organizations
WHERE id = @org_id;

-- DeleteEndedWindows deletes at most @batch_size windows that ended before @cutoff and whose release is done — queued,
-- released_at set, and no work row of the window left waiting — skipping rows another transaction holds; their timers
-- go with them (ON DELETE CASCADE). A window whose release still waits stays until its last work row is gone. The batch
-- is chosen once, in a materialized CTE, on maintenance_windows_ends_at_idx, each candidate's work rows looked up on
-- open_group_updates_maintenance_window_key, as DeleteExpiredReplies does.
-- name: DeleteEndedWindows :execrows
WITH doomed AS MATERIALIZED (
    SELECT w.id
    FROM maintenance_windows w
    WHERE w.org_id = @org_id AND w.ends_at < @cutoff AND w.released_at IS NOT NULL
      AND NOT EXISTS (SELECT 1 FROM open_group_updates u
                      WHERE u.org_id = @org_id AND u.maintenance_window_id = w.id)
    ORDER BY w.ends_at, w.id
    LIMIT @batch_size
    FOR UPDATE OF w SKIP LOCKED
)
DELETE FROM maintenance_windows m
USING doomed d
WHERE m.org_id = @org_id AND m.id = d.id;

-- Which Alert Groups a window keeps back (C-34.FR-6 to FR-10, keepback.go): a window keeps something back while it is
-- active at @now, the business clock — started, not ended, not closed early — and its release was not queued; the
-- end, the early close and the close with its object stamp released_at under the window's row lock.

-- AnyActiveWindow asks whether any window of the Organization is active at @now, before any other query of the
-- decision: maintenance_windows_ends_at_idx reads only the windows that have not ended, so with none active a Snapshot
-- pays this one index probe per decision.
-- name: AnyActiveWindow :one
SELECT EXISTS (
    SELECT 1
    FROM maintenance_windows
    WHERE org_id = @org_id AND ends_at > @now AND starts_at <= @now AND closed_at IS NULL AND released_at IS NULL
)::boolean;

-- ListBuiltinIntegrations names the built-in Integration among the Integrations @ids, whose Alerts are Internal alerts
-- (C-06.FR-14); none when it is not among them.
-- name: ListBuiltinIntegrations :many
SELECT id
FROM integrations
WHERE org_id = @org_id AND id = ANY(@ids::bigint[]) AND builtin;

-- ListInternalAlertIntegrations reads, for the Alerts of the Alert Group @alert_group_id of the built-in Integration
-- @builtin_id, the Integration each is about: the one its integration label names by its public_id (C-34.FR-22), or
-- the built-in Integration itself for an Alert without the label or whose label names none.
-- name: ListInternalAlertIntegrations :many
SELECT DISTINCT coalesce(li.id, a.integration_id)::bigint AS integration_id
FROM alert_group_alerts m
JOIN alerts a ON a.org_id = m.org_id AND a.id = m.alert_id
LEFT JOIN integrations li ON li.org_id = a.org_id AND li.public_id = a.labels ->> 'integration'
WHERE m.org_id = @org_id AND m.alert_group_id = @alert_group_id AND a.integration_id = @builtin_id::bigint;

-- ListAlertGroupTeams reads the Teams of an Alert Group (C-25.FR-6), those of every Alert that ever joined it.
-- name: ListAlertGroupTeams :many
SELECT team_id
FROM alert_group_teams
WHERE org_id = @org_id AND alert_group_id = @alert_group_id
ORDER BY team_id;

-- ListCoveringWindows reads, without a lock, the windows active at @now of the Route @route_id, of the Integrations
-- @integration_ids and of the Teams @team_ids, in id order, with their object and urgent_passes.
-- name: ListCoveringWindows :many
SELECT w.id, w.object_type, coalesce(w.integration_id, w.route_id, w.team_id)::bigint AS object_id, w.urgent_passes
FROM maintenance_windows w
WHERE w.org_id = @org_id AND w.ends_at > @now AND w.starts_at <= @now AND w.closed_at IS NULL
  AND w.released_at IS NULL
  AND (w.route_id = @route_id::bigint OR w.integration_id = ANY(@integration_ids::bigint[])
       OR w.team_id = ANY(@team_ids::bigint[]))
ORDER BY w.id;

-- ShareIntegrations, ShareRoutes and ShareTeams lock the objects of the windows that keep an Alert Group back FOR KEY
-- SHARE, in id order, before the windows (lock order: object, then window). The deletion of an Integration locks it
-- FOR UPDATE and then its windows, so it waits here for a decision or the decision waits for it; the deletions of a
-- Route and of a Team lock their row FOR NO KEY UPDATE, which FOR KEY SHARE lets through, and keep the order by the
-- locks around the decision (keepback.go). FOR KEY SHARE lets the updates of a Snapshot's own Integration row through.
-- name: ShareIntegrations :many
SELECT id
FROM integrations
WHERE org_id = @org_id AND id = ANY(@ids::bigint[])
ORDER BY id
FOR KEY SHARE;

-- name: ShareRoutes :many
SELECT id
FROM routes
WHERE org_id = @org_id AND id = ANY(@ids::bigint[])
ORDER BY id
FOR KEY SHARE;

-- name: ShareTeams :many
SELECT id
FROM teams
WHERE org_id = @org_id AND id = ANY(@ids::bigint[])
ORDER BY id
FOR KEY SHARE;

-- ShareWindows reads the windows @ids FOR SHARE, in id order, with what decides whether each is active: a window whose
-- end, early close or object's deletion stamped released_at while this transaction waited keeps nothing back, and a
-- creation or a move that locked it first is listed in alert_group_maintenance_windows before its release row exists.
-- Its updated_at tells a release row window_changed whether the window changed again while the row walked.
-- name: ShareWindows :many
SELECT id, object_type, coalesce(integration_id, route_id, team_id)::bigint AS object_id, urgent_passes, starts_at,
       ends_at, closed_at, released_at, updated_at
FROM maintenance_windows
WHERE org_id = @org_id AND id = ANY(@ids::bigint[])
ORDER BY id
FOR SHARE;

-- GetWindowObject reads, without a lock, the public_id of a window and its object, by type, id and public_id, which
-- never change: a batch of its work rows locks the object by it before the window (effects.go).
-- name: GetWindowObject :one
SELECT w.public_id, w.object_type, coalesce(w.integration_id, w.route_id, w.team_id)::bigint AS object_id,
       coalesce(i.public_id, r.public_id, t.public_id)::text AS object_public_id
FROM maintenance_windows w
LEFT JOIN integrations i ON i.org_id = w.org_id AND i.id = w.integration_id
LEFT JOIN routes r ON r.org_id = w.org_id AND r.id = w.route_id
LEFT JOIN teams t ON t.org_id = w.org_id AND t.id = w.team_id
WHERE w.org_id = @org_id AND w.id = @id;

-- CountKeptBack counts the Alert Groups that the windows @ids keep back, each once.
-- name: CountKeptBack :one
SELECT count(DISTINCT k.alert_group_id)::bigint
FROM alert_group_maintenance_windows k
WHERE k.org_id = @org_id AND k.maintenance_window_id = ANY(@ids::bigint[]);

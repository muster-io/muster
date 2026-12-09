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

-- LockRoute reads a Route that is not deleted FOR SHARE before a window of it is created, as LockIntegration.
-- name: LockRoute :one
SELECT id, public_id, name
FROM routes
WHERE org_id = @org_id AND public_id = @public_id AND deleted_at IS NULL
FOR SHARE;

-- LockTeam reads a Team that is not deleted FOR SHARE before a window of it is created, as LockIntegration.
-- name: LockTeam :one
SELECT id, public_id, name
FROM teams
WHERE org_id = @org_id AND public_id = @public_id AND deleted_at IS NULL
FOR SHARE;

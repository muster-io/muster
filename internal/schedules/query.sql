-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

-- Schedules (C-27): the Schedules of the Teams, their Rotation layers with the people in turn, and the Overrides.

-- GetOrganizationTimeZone reads the Organization's time zone, which a Schedule created without one takes (P-77).
-- name: GetOrganizationTimeZone :one
SELECT time_zone
FROM organizations
WHERE id = @org_id;

-- LockScheduleTeam locks a Team that is not deleted for a change of its Schedules, FOR NO KEY UPDATE: the changes of
-- one Team's Schedules and the Team's deletion, which takes the same lock, run one after the other, so that the first
-- Schedule is the main one and a Team with Schedules is never deleted.
-- name: LockScheduleTeam :one
SELECT id, public_id, name, slug
FROM teams
WHERE org_id = @org_id AND public_id = @public_id AND deleted_at IS NULL
FOR NO KEY UPDATE;

-- LockScheduleTeamByID is LockScheduleTeam for the Team of a stored Schedule.
-- name: LockScheduleTeamByID :one
SELECT id, public_id, name, slug
FROM teams
WHERE org_id = @org_id AND id = @id
FOR NO KEY UPDATE;

-- CountTeamSchedules counts the Schedules of a Team.
-- name: CountTeamSchedules :one
SELECT count(*)::bigint
FROM schedules
WHERE org_id = @org_id AND team_id = @team_id;

-- ListSchedules reads a page of the Schedules by name, after a cursor, with their Team: of the Team @team, or of the
-- Teams of the User @member_id ("My Teams"), when one is set; @q matches the name, ignoring case.
-- name: ListSchedules :many
SELECT s.id, s.public_id, s.name, s.time_zone, s.main, s.gap_alert, s.version, s.created_at, s.managed_by, s.team_id,
       t.public_id AS team_public_id, t.name AS team_name, t.slug AS team_slug,
       (t.deleted_at IS NOT NULL)::boolean AS team_deleted, lower(s.name)::text AS sort_name
FROM schedules s
JOIN teams t ON t.org_id = s.org_id AND t.id = s.team_id
WHERE s.org_id = @org_id
  AND (sqlc.narg('team')::text IS NULL OR t.public_id = sqlc.narg('team')::text)
  AND (sqlc.narg('member_id')::bigint IS NULL OR EXISTS (
        SELECT 1
        FROM team_users tu
        WHERE tu.org_id = @org_id AND tu.team_id = s.team_id AND tu.user_id = sqlc.narg('member_id')::bigint))
  AND (sqlc.narg('q')::text IS NULL OR strpos(lower(s.name), lower(sqlc.narg('q')::text)) > 0)
  AND (sqlc.narg('after_id')::bigint IS NULL
       OR (lower(s.name), s.id) > (sqlc.narg('after_name')::text, sqlc.narg('after_id')::bigint))
ORDER BY lower(s.name), s.id
LIMIT @page_size;

-- GetSchedule reads a Schedule with its Team.
-- name: GetSchedule :one
SELECT s.id, s.public_id, s.name, s.time_zone, s.main, s.gap_alert, s.version, s.created_at, s.managed_by, s.team_id,
       t.public_id AS team_public_id, t.name AS team_name, t.slug AS team_slug,
       (t.deleted_at IS NOT NULL)::boolean AS team_deleted
FROM schedules s
JOIN teams t ON t.org_id = s.org_id AND t.id = s.team_id
WHERE s.org_id = @org_id AND s.public_id = @public_id;

-- GetTeamMainSchedule reads the main Schedule of a Team that is not deleted, for its On-call at a moment (C-27.FR-4,
-- C-28.FR-3).
-- name: GetTeamMainSchedule :one
SELECT s.id, s.public_id, s.name, s.time_zone, s.main, s.gap_alert, s.version, s.created_at, s.team_id,
       t.public_id AS team_public_id, t.name AS team_name, t.slug AS team_slug
FROM schedules s
JOIN teams t ON t.org_id = s.org_id AND t.id = s.team_id
WHERE s.org_id = @org_id AND s.team_id = @team_id AND s.main AND t.deleted_at IS NULL;

-- FindScheduleTeam reads the Team of a Schedule, to lock it before the Schedule.
-- name: FindScheduleTeam :one
SELECT team_id
FROM schedules
WHERE org_id = @org_id AND public_id = @public_id;

-- LockSchedule locks a Schedule for a change of it or of its Overrides.
-- name: LockSchedule :one
SELECT id
FROM schedules
WHERE org_id = @org_id AND public_id = @public_id
FOR UPDATE;

-- InsertSchedule creates a Schedule.
-- name: InsertSchedule :one
INSERT INTO schedules (
    org_id, public_id, team_id, name, time_zone, main, gap_alert, managed_by, created_at, updated_at
)
VALUES (
    @org_id, @public_id, @team_id, @name, @time_zone, @main, @gap_alert, sqlc.narg('managed_by')::text, @now, @now
)
RETURNING id;

-- UpdateSchedule replaces the configured fields of a Schedule and bumps its version.
-- name: UpdateSchedule :exec
UPDATE schedules
SET name = @name, time_zone = @time_zone, main = @main, gap_alert = @gap_alert,
    managed_by = sqlc.narg('managed_by')::text, updated_at = @now, version = version + 1
WHERE org_id = @org_id AND id = @id;

-- ClearMainSchedule takes the mark main off the Team's main Schedule other than @keep_id, with a new version, and
-- returns it.
-- name: ClearMainSchedule :many
UPDATE schedules
SET main = false, updated_at = @now, version = version + 1
WHERE org_id = @org_id AND team_id = @team_id AND main AND id <> @keep_id
RETURNING public_id, name;

-- DeleteSchedule deletes a Schedule with its Rotation layers and Overrides.
-- name: DeleteSchedule :exec
DELETE FROM schedules
WHERE org_id = @org_id AND id = @id;

-- ListRotationLayers reads the Rotation layers of Schedules, from the lowest.
-- name: ListRotationLayers :many
SELECT id, public_id, schedule_id, position, name, shift_length, shift_seconds, handover_time, handover_day,
       start_date, limit_days, limit_start, limit_end
FROM rotation_layers
WHERE org_id = @org_id AND schedule_id = ANY(@schedule_ids::bigint[])
ORDER BY schedule_id, position;

-- ListRotationLayerUsers reads the people of Rotation layers in turn, with their Role and status.
-- name: ListRotationLayerUsers :many
SELECT ru.rotation_layer_id, ru.position, u.id, u.public_id, u.name, u.login, u.role, u.status
FROM rotation_layer_users ru
JOIN users u ON u.org_id = ru.org_id AND u.id = ru.user_id
WHERE ru.org_id = @org_id AND ru.rotation_layer_id = ANY(@rotation_layer_ids::bigint[])
ORDER BY ru.rotation_layer_id, ru.position;

-- InsertRotationLayer adds a Rotation layer to a Schedule.
-- name: InsertRotationLayer :one
INSERT INTO rotation_layers (
    org_id, public_id, schedule_id, position, name, shift_length, shift_seconds, handover_time, handover_day,
    start_date, limit_days, limit_start, limit_end
)
VALUES (
    @org_id, @public_id, @schedule_id, @position, @name, @shift_length, sqlc.narg('shift_seconds')::integer,
    @handover_time, sqlc.narg('handover_day')::text, @start_date, sqlc.narg('limit_days')::text[],
    sqlc.narg('limit_start')::text, sqlc.narg('limit_end')::text
)
RETURNING id;

-- UpdateRotationLayer replaces a Rotation layer that a save keeps.
-- name: UpdateRotationLayer :exec
UPDATE rotation_layers
SET position = @position, name = @name, shift_length = @shift_length,
    shift_seconds = sqlc.narg('shift_seconds')::integer, handover_time = @handover_time,
    handover_day = sqlc.narg('handover_day')::text, start_date = @start_date,
    limit_days = sqlc.narg('limit_days')::text[], limit_start = sqlc.narg('limit_start')::text,
    limit_end = sqlc.narg('limit_end')::text
WHERE org_id = @org_id AND id = @id;

-- DeleteRotationLayers deletes the Rotation layers of a Schedule that a save does not keep, with their people.
-- name: DeleteRotationLayers :exec
DELETE FROM rotation_layers
WHERE org_id = @org_id AND schedule_id = @schedule_id AND NOT (id = ANY(@keep::bigint[]));

-- DeleteRotationLayerUsers removes the people of a Rotation layer, which a save writes again.
-- name: DeleteRotationLayerUsers :exec
DELETE FROM rotation_layer_users
WHERE org_id = @org_id AND rotation_layer_id = @rotation_layer_id;

-- InsertRotationLayerUsers writes the people of a Rotation layer in turn, from position 1.
-- name: InsertRotationLayerUsers :exec
INSERT INTO rotation_layer_users (org_id, rotation_layer_id, position, user_id)
SELECT @org_id, @rotation_layer_id, p.ord::integer, p.user_id
FROM unnest(@user_ids::bigint[]) WITH ORDINALITY AS p (user_id, ord);

-- LookupUsers reads the Users that are not deleted among public ids, with their Role and status.
-- name: LookupUsers :many
SELECT id, public_id, name, login, role, status
FROM users
WHERE org_id = @org_id AND public_id = ANY(@public_ids::text[]) AND status <> 'deleted';

-- FindUser reads the internal id of a User, a deleted one included.
-- name: FindUser :one
SELECT id
FROM users
WHERE org_id = @org_id AND public_id = @public_id;

-- ListPageable reads Users with whether they are in a Team, for "may be Paged": active, not a Viewer and in the Team.
-- name: ListPageable :many
SELECT u.id, u.public_id, u.name, u.login, u.role, u.status,
       EXISTS (SELECT 1
               FROM team_users tu
               WHERE tu.org_id = u.org_id AND tu.team_id = @team_id AND tu.user_id = u.id)::boolean AS in_team
FROM users u
WHERE u.org_id = @org_id AND u.id = ANY(@user_ids::bigint[]);

-- ListPageableInTeams reads Users with the Teams among @team_ids they are in, for "may be Paged" in each: active, not
-- a Viewer and in the Team.
-- name: ListPageableInTeams :many
SELECT u.id, u.role, u.status,
       coalesce((SELECT array_agg(tu.team_id ORDER BY tu.team_id)
                 FROM team_users tu
                 WHERE tu.org_id = u.org_id AND tu.user_id = u.id AND tu.team_id = ANY(@team_ids::bigint[])),
                '{}')::bigint[] AS team_ids
FROM users u
WHERE u.org_id = @org_id AND u.id = ANY(@user_ids::bigint[]);

-- IsTeamUser reports whether a User is in a Team.
-- name: IsTeamUser :one
SELECT EXISTS (SELECT 1
               FROM team_users
               WHERE org_id = @org_id AND team_id = @team_id AND user_id = @user_id)::boolean;

-- ListScheduleOverrides reads a page of the Overrides of a Schedule that end after @period_start and, when
-- @period_end is set, start before it, by start, after a cursor.
-- name: ListScheduleOverrides :many
SELECT o.id, o.public_id, o.starts_at, o.ends_at, o.version, o.created_at,
       u.public_id AS user_public_id, u.name AS user_name, u.login AS user_login, u.status AS user_status,
       r.public_id AS replaces_public_id, r.name AS replaces_name, r.login AS replaces_login,
       r.status AS replaces_status,
       cu.public_id AS by_user_public_id, cu.name AS by_user_name, cu.login AS by_user_login,
       cu.status AS by_user_status,
       sa.public_id AS by_service_account_public_id, sa.name AS by_service_account_name,
       sa.status AS by_service_account_status
FROM schedule_overrides o
JOIN users u ON u.org_id = o.org_id AND u.id = o.user_id
LEFT JOIN users r ON r.org_id = o.org_id AND r.id = o.replaces_user_id
LEFT JOIN users cu ON cu.org_id = o.org_id AND cu.id = o.created_by_user_id
LEFT JOIN service_accounts sa ON sa.org_id = o.org_id AND sa.id = o.created_by_service_account_id
WHERE o.org_id = @org_id AND o.schedule_id = @schedule_id AND o.ends_at > @period_start
  AND (sqlc.narg('period_end')::timestamptz IS NULL OR o.starts_at < sqlc.narg('period_end')::timestamptz)
  AND (sqlc.narg('after_id')::bigint IS NULL
       OR (o.starts_at, o.id) > (sqlc.narg('after_start')::timestamptz, sqlc.narg('after_id')::bigint))
ORDER BY o.starts_at, o.id
LIMIT @page_size;

-- ListPeriodOverrides reads the Overrides of Schedules that overlap a period, in the order they were created: by id,
-- which every replica takes from the same sequence, where created_at may skew between replicas (P-65).
-- name: ListPeriodOverrides :many
SELECT o.schedule_id, o.id, o.public_id, o.user_id, o.starts_at, o.ends_at, o.version, o.created_at,
       u.public_id AS user_public_id, u.name AS user_name, u.login AS user_login, u.status AS user_status,
       r.public_id AS replaces_public_id, r.name AS replaces_name, r.login AS replaces_login,
       r.status AS replaces_status,
       cu.public_id AS by_user_public_id, cu.name AS by_user_name, cu.login AS by_user_login,
       cu.status AS by_user_status,
       sa.public_id AS by_service_account_public_id, sa.name AS by_service_account_name,
       sa.status AS by_service_account_status
FROM schedule_overrides o
JOIN users u ON u.org_id = o.org_id AND u.id = o.user_id
LEFT JOIN users r ON r.org_id = o.org_id AND r.id = o.replaces_user_id
LEFT JOIN users cu ON cu.org_id = o.org_id AND cu.id = o.created_by_user_id
LEFT JOIN service_accounts sa ON sa.org_id = o.org_id AND sa.id = o.created_by_service_account_id
WHERE o.org_id = @org_id AND o.schedule_id = ANY(@schedule_ids::bigint[]) AND o.ends_at > @period_start
  AND o.starts_at < @period_end
ORDER BY o.id;

-- CountOverlappingOverrides counts the Overrides of a Schedule other than @except_id that overlap a span.
-- name: CountOverlappingOverrides :one
SELECT count(*)::bigint
FROM schedule_overrides
WHERE org_id = @org_id AND schedule_id = @schedule_id AND id <> @except_id AND ends_at > @span_start
  AND starts_at < @span_end;

-- GetScheduleOverride reads an Override of a Schedule.
-- name: GetScheduleOverride :one
SELECT o.id, o.public_id, o.user_id, o.replaces_user_id, o.starts_at, o.ends_at, o.version, o.created_at,
       u.public_id AS user_public_id, u.name AS user_name, u.login AS user_login, u.status AS user_status,
       r.public_id AS replaces_public_id, r.name AS replaces_name, r.login AS replaces_login,
       r.status AS replaces_status,
       cu.public_id AS by_user_public_id, cu.name AS by_user_name, cu.login AS by_user_login,
       cu.status AS by_user_status,
       sa.public_id AS by_service_account_public_id, sa.name AS by_service_account_name,
       sa.status AS by_service_account_status
FROM schedule_overrides o
JOIN users u ON u.org_id = o.org_id AND u.id = o.user_id
LEFT JOIN users r ON r.org_id = o.org_id AND r.id = o.replaces_user_id
LEFT JOIN users cu ON cu.org_id = o.org_id AND cu.id = o.created_by_user_id
LEFT JOIN service_accounts sa ON sa.org_id = o.org_id AND sa.id = o.created_by_service_account_id
WHERE o.org_id = @org_id AND o.schedule_id = @schedule_id AND o.public_id = @public_id;

-- LockScheduleOverride locks an Override of a Schedule for a change.
-- name: LockScheduleOverride :one
SELECT id
FROM schedule_overrides
WHERE org_id = @org_id AND schedule_id = @schedule_id AND public_id = @public_id
FOR UPDATE;

-- InsertScheduleOverride creates an Override.
-- name: InsertScheduleOverride :one
INSERT INTO schedule_overrides (
    org_id, public_id, schedule_id, user_id, replaces_user_id, starts_at, ends_at, created_by_user_id,
    created_by_service_account_id, created_at, updated_at
)
VALUES (
    @org_id, @public_id, @schedule_id, @user_id, sqlc.narg('replaces_user_id')::bigint, @starts_at, @ends_at,
    sqlc.narg('created_by_user_id')::bigint, sqlc.narg('created_by_service_account_id')::bigint, @now, @now
)
RETURNING id;

-- UpdateScheduleOverride replaces the people and the span of an Override and bumps its version.
-- name: UpdateScheduleOverride :exec
UPDATE schedule_overrides
SET user_id = @user_id, replaces_user_id = sqlc.narg('replaces_user_id')::bigint, starts_at = @starts_at,
    ends_at = @ends_at, updated_at = @now, version = version + 1
WHERE org_id = @org_id AND id = @id;

-- DeleteScheduleOverride deletes an Override.
-- name: DeleteScheduleOverride :exec
DELETE FROM schedule_overrides
WHERE org_id = @org_id AND id = @id;

-- ListScheduleInfo lists the Schedules, for muster_schedule_info.
-- name: ListScheduleInfo :many
SELECT public_id, name
FROM schedules
WHERE org_id = @org_id;

-- ListUserSchedules reads the Schedules of the Teams of a User, with their Team: the only Schedules in which the User
-- can be On-call, since a person who is not in the Team is never Paged in its Schedules (C-27.FR-5).
-- name: ListUserSchedules :many
SELECT s.id, s.public_id, s.name, s.time_zone, s.main, s.version, s.created_at, s.team_id,
       t.public_id AS team_public_id, t.name AS team_name, t.slug AS team_slug,
       (t.deleted_at IS NOT NULL)::boolean AS team_deleted
FROM schedules s
JOIN teams t ON t.org_id = s.org_id AND t.id = s.team_id
WHERE s.org_id = @org_id
  AND EXISTS (SELECT 1
              FROM team_users tu
              WHERE tu.org_id = @org_id AND tu.team_id = s.team_id AND tu.user_id = @user_id)
ORDER BY s.id;

-- ReplaceIcalFeed issues the iCal feed of an active User in one statement, replacing the one they had, so that its
-- token stops working at once (C-27.FR-10); replaced says whether there was one. It reads the User FOR SHARE, which
-- waits for a deletion or a disabling that holds the User's row and then sees its new status: a User who is not
-- active gets no row and no feed, so a feed never outlives the deletion of its User.
-- name: ReplaceIcalFeed :one
INSERT INTO ical_feeds (org_id, user_id, token_hash, issued_at)
SELECT u.org_id, u.id, @token_hash, @now
FROM users u
WHERE u.org_id = @org_id AND u.id = @user_id AND u.status = 'active'
FOR SHARE
ON CONFLICT (user_id) DO UPDATE
SET token_hash = EXCLUDED.token_hash, issued_at = EXCLUDED.issued_at
WHERE ical_feeds.org_id = EXCLUDED.org_id
RETURNING (xmax <> 0)::boolean AS replaced;

-- GetIcalFeed reads when the iCal feed of a User was issued.
-- name: GetIcalFeed :one
SELECT issued_at
FROM ical_feeds
WHERE org_id = @org_id AND user_id = @user_id;

-- DeleteIcalFeed deletes the iCal feed of a User: its token stops working at once.
-- name: DeleteIcalFeed :execrows
DELETE FROM ical_feeds
WHERE org_id = @org_id AND user_id = @user_id;

-- GetFeedUser reads a User who is not deleted by public_id, for an Admin's revoke of their iCal feed.
-- name: GetFeedUser :one
SELECT id, public_id
FROM users
WHERE org_id = @org_id AND public_id = @public_id AND status <> 'deleted';

-- FindIcalFeed finds an iCal feed by the SHA-256 of its token, with its Organization and its User's status.
-- name: FindIcalFeed :one
-- archlint:org-exempt by-hash lookup: the token in the path of the feed is all the request carries
SELECT f.org_id, f.user_id, u.public_id AS user_public_id, u.status AS user_status
FROM ical_feeds f
JOIN users u ON u.org_id = f.org_id AND u.id = f.user_id
WHERE f.token_hash = @token_hash;

-- ListGapScanSchedules reads every Schedule with its Team, for the gap scan (C-27.FR-7).
-- name: ListGapScanSchedules :many
SELECT s.id, s.public_id, s.name, s.time_zone, s.main, s.gap_alert, s.version, s.created_at, s.team_id,
       t.public_id AS team_public_id, t.name AS team_name, t.slug AS team_slug,
       (t.deleted_at IS NOT NULL)::boolean AS team_deleted
FROM schedules s
JOIN teams t ON t.org_id = s.org_id AND t.id = s.team_id
WHERE s.org_id = @org_id
ORDER BY s.id;

-- GetOrganizationTeamLabel reads the Team label (organization.team_label), under which an Internal alert about a
-- Team's object carries the Team's slug (C-25.FR-5).
-- name: GetOrganizationTeamLabel :one
SELECT team_label
FROM organizations
WHERE id = @org_id;

-- ListOnCallTeams reads the Teams that are not deleted by name, of the User @member_id when it is set, each with its
-- main Schedule, for "On call now" (C-27.FR-9).
-- name: ListOnCallTeams :many
SELECT t.id, t.public_id, t.name, t.slug, s.id AS schedule_id, s.public_id AS schedule_public_id,
       s.name AS schedule_name, s.time_zone AS schedule_time_zone
FROM teams t
LEFT JOIN schedules s ON s.org_id = t.org_id AND s.team_id = t.id AND s.main
WHERE t.org_id = @org_id AND t.deleted_at IS NULL
  AND (sqlc.narg('member_id')::bigint IS NULL OR EXISTS (
        SELECT 1
        FROM team_users tu
        WHERE tu.org_id = @org_id AND tu.team_id = t.id AND tu.user_id = sqlc.narg('member_id')::bigint))
ORDER BY lower(t.name), t.id;

-- ListTeamReach reads the Destinations of the Teams @team_ids that are not deleted — their part of the reach rule of
-- C-26.FR-1, every condition included, as delivery reads them — by Team and the Destination's name, with what decides
-- whether a Mention of an On-call reaches each (C-27.FR-8): the Connection, the mode of an outgoing webhook and
-- whether its template has a "reply in thread" request, whether the info the Connection of a Bridge Destination last
-- read declares native_mentions — false while none was read — and the Users the last check of a Telegram Destination
-- saw outside its discussion group.
-- name: ListTeamReach :many
SELECT td.team_id, d.id, d.public_id, d.name, d.type, d.health, d.broken_since, d.broken_reason, d.connection_id,
       coalesce(d.webhook_mode, '')::text AS webhook_mode,
       coalesce(jsonb_typeof(d.webhook_template_config -> 'reply_in_thread') = 'object', false)::boolean
           AS reply_in_thread,
       coalesce(c.bridge_info -> 'capabilities' -> 'native_mentions' = 'true'::jsonb, false)::boolean
           AS native_mentions,
       coalesce(d.telegram_absent_user_ids, '{}')::bigint[] AS telegram_absent_user_ids
FROM team_destinations td
JOIN destinations d ON d.org_id = td.org_id AND d.id = td.destination_id
LEFT JOIN connections c ON c.org_id = d.org_id AND c.id = d.connection_id
WHERE td.org_id = @org_id AND td.team_id = ANY(@team_ids::bigint[]) AND d.deleted_at IS NULL
ORDER BY td.team_id, lower(d.name), d.id;

-- ListChainReach reads, for each of the Schedules @schedule_ids, the Destinations that are not deleted in whose
-- Threads the Escalation chains that Page it write (C-27.FR-8, C-32.FR-8): those of the Routes and of the Teams that
-- are not deleted and name a chain with a page_on_call step on the Schedule — a Route's chain Pages in the Route's
-- Destinations and a Team's chain in the Team's, every condition included, as delivery.PageTargets finds them for a
-- run —, each once by Schedule and the Destination's name, with what ListTeamReach reads of each. A call of the
-- On-call through a Notification gateway writes nothing in a Thread (C-32.FR-9), so its step adds no Destination.
-- schedules imports no package of Paging, so it reads the chains itself.
-- name: ListChainReach :many
SELECT x.schedule_id::bigint AS schedule_id, d.id, d.public_id, d.name, d.type, d.health, d.broken_since,
       d.broken_reason, d.connection_id,
       coalesce(d.webhook_mode, '')::text AS webhook_mode,
       coalesce(jsonb_typeof(d.webhook_template_config -> 'reply_in_thread') = 'object', false)::boolean
           AS reply_in_thread,
       coalesce(c.bridge_info -> 'capabilities' -> 'native_mentions' = 'true'::jsonb, false)::boolean
           AS native_mentions,
       coalesce(d.telegram_absent_user_ids, '{}')::bigint[] AS telegram_absent_user_ids
FROM (SELECT st.schedule_id, rd.destination_id
      FROM escalation_steps st
      JOIN route_escalation_chains rc ON rc.org_id = st.org_id AND rc.chain_id = st.chain_id
      JOIN routes r ON r.org_id = rc.org_id AND r.id = rc.route_id
      JOIN route_destinations rd ON rd.org_id = rc.org_id AND rd.route_id = rc.route_id
      WHERE st.org_id = @org_id AND st.schedule_id = ANY(@schedule_ids::bigint[])
        AND st.kind = 'page_on_call' AND r.deleted_at IS NULL
      UNION
      SELECT st.schedule_id, td.destination_id
      FROM escalation_steps st
      JOIN team_escalation_chains tc ON tc.org_id = st.org_id AND tc.chain_id = st.chain_id
      JOIN teams t ON t.org_id = tc.org_id AND t.id = tc.team_id
      JOIN team_destinations td ON td.org_id = tc.org_id AND td.team_id = tc.team_id
      WHERE st.org_id = @org_id AND st.schedule_id = ANY(@schedule_ids::bigint[])
        AND st.kind = 'page_on_call' AND t.deleted_at IS NULL) x
JOIN destinations d ON d.org_id = @org_id AND d.id = x.destination_id
LEFT JOIN connections c ON c.org_id = d.org_id AND c.id = d.connection_id
WHERE d.deleted_at IS NULL
ORDER BY x.schedule_id, lower(d.name), d.id;

-- As in notificationrules.Effective, a missing row means the Organization's sequences.
-- Check membership once per link even for repeated actions or a link in both rules.
-- name: ListAccountLinkSpaces :many
SELECT a.user_id, a.identity_space, a.messenger, a.direct_unreachable_reason,
       c.bridge_info, (c.deleted_at IS NOT NULL)::boolean AS connection_deleted,
       coalesce(a.bridge_inbound_bot_version = c.bridge_bot_version, false)::boolean AS bridge_inbound,
       o.direct_messages,
       ((coalesce(n.normal, o.notification_rules->'normal') || coalesce(n.important, o.notification_rules->'important'))
           @> jsonb_build_array(jsonb_build_object('kind', 'direct_message', 'account_link_id', a.public_id)))::boolean
           AS direct_action
FROM account_links a
JOIN organizations o ON o.id = a.org_id
JOIN connections c ON c.org_id = a.org_id AND c.id = a.connection_id
LEFT JOIN notification_rules n ON n.org_id = a.org_id AND n.user_id = a.user_id
WHERE a.org_id = @org_id AND a.user_id = ANY(@user_ids::bigint[])
ORDER BY a.user_id, a.identity_space;

-- ListGatewayReachUsers reads which of the Users @user_ids have a confirmed contact at a Notification gateway, a Bridge
-- Connection that is not deleted and whose stored info has the role gateway; whether the gateway is Broken is not
-- considered (C-27.FR-8). schedules imports no package of Paging, so it reads gateway_contacts itself.
-- name: ListGatewayReachUsers :many
SELECT DISTINCT g.user_id
FROM gateway_contacts g
JOIN connections c ON c.org_id = g.org_id AND c.id = g.connection_id
WHERE g.org_id = @org_id AND g.user_id = ANY(@user_ids::bigint[]) AND g.confirmed_at IS NOT NULL
  AND c.type = 'bridge' AND c.deleted_at IS NULL AND c.bridge_info->'roles' @> '["gateway"]'::jsonb
ORDER BY g.user_id;

-- ListScheduleChains lists the Escalation chains whose steps name a Schedule, each once, by name, which refuse its
-- deletion (schedule_in_use, C-27.FR-12). The deletion holds the Schedule locked FOR UPDATE, and a save of a chain
-- reads the Schedules its steps name FOR KEY SHARE, so a step saved meanwhile is either seen here or waits and finds it
-- gone.
-- name: ListScheduleChains :many
SELECT DISTINCT c.id, c.public_id, c.name, lower(c.name)::text AS sort_name
FROM escalation_steps s
JOIN escalation_chains c ON c.org_id = s.org_id AND c.id = s.chain_id
WHERE s.org_id = @org_id AND s.schedule_id = @schedule_id
ORDER BY sort_name, c.id;

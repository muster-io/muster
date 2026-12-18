-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

-- Teams (C-25): the Teams with their Working hours, the people in them, and the owners their deletion clears.

-- GetOrganizationWorkingHours reads the Organization's Working hours, which a Team without its own follows.
-- name: GetOrganizationWorkingHours :one
SELECT working_days, workday_start, workday_end, time_zone
FROM organizations
WHERE id = @org_id;

-- ListTeams reads a page of the Teams that are not deleted by name, after a cursor, with the number of people in each;
-- @q matches the name or the slug, ignoring case.
-- name: ListTeams :many
SELECT t.id, t.public_id, t.name, t.slug, t.description, t.own_working_hours, t.working_days, t.working_start,
       t.working_end, t.working_time_zone, t.created_at, t.version, t.managed_by,
       (SELECT count(*)
        FROM team_users tu
        JOIN users u ON u.org_id = tu.org_id AND u.id = tu.user_id
        WHERE tu.org_id = t.org_id AND tu.team_id = t.id AND u.status <> 'deleted')::bigint AS user_count,
       lower(t.name)::text AS sort_name
FROM teams t
WHERE t.org_id = @org_id AND t.deleted_at IS NULL
  AND (sqlc.narg('q')::text IS NULL OR strpos(lower(t.name), lower(sqlc.narg('q')::text)) > 0
       OR strpos(t.slug, lower(sqlc.narg('q')::text)) > 0)
  AND (sqlc.narg('after_id')::bigint IS NULL
       OR (lower(t.name), t.id) > (sqlc.narg('after_name')::text, sqlc.narg('after_id')::bigint))
ORDER BY lower(t.name), t.id
LIMIT @page_size;

-- GetTeam reads a Team that is not deleted with the number of people in it.
-- name: GetTeam :one
SELECT t.id, t.public_id, t.name, t.slug, t.description, t.own_working_hours, t.working_days, t.working_start,
       t.working_end, t.working_time_zone, t.created_at, t.version, t.managed_by,
       (SELECT count(*)
        FROM team_users tu
        JOIN users u ON u.org_id = tu.org_id AND u.id = tu.user_id
        WHERE tu.org_id = t.org_id AND tu.team_id = t.id AND u.status <> 'deleted')::bigint AS user_count
FROM teams t
WHERE t.org_id = @org_id AND t.public_id = @public_id AND t.deleted_at IS NULL;

-- LockTeam locks a Team that is not deleted for a change, FOR NO KEY UPDATE: a Route or a Destination saved with the
-- Team as its owner reads the Team FOR SHARE first, before its own row, so it waits for this lock and then finds a
-- deleted Team gone; the key share lock of their foreign key does not conflict with it. A deletion takes this lock,
-- then the Destinations and then the Routes the Team owns, each set in id order.
-- name: LockTeam :one
SELECT id
FROM teams
WHERE org_id = @org_id AND public_id = @public_id AND deleted_at IS NULL
FOR NO KEY UPDATE;

-- InsertTeam creates a Team.
-- name: InsertTeam :one
INSERT INTO teams (
    org_id, public_id, name, slug, description, own_working_hours, working_days, working_start, working_end,
    working_time_zone, managed_by, created_at, updated_at
)
VALUES (
    @org_id, @public_id, @name, @slug, @description, @own_working_hours, sqlc.narg('working_days')::text[],
    sqlc.narg('working_start')::text, sqlc.narg('working_end')::text, sqlc.narg('working_time_zone')::text,
    sqlc.narg('managed_by')::text, @now, @now
)
RETURNING id;

-- UpdateTeam replaces the configured fields of a Team and bumps its version.
-- name: UpdateTeam :exec
UPDATE teams
SET name = @name, slug = @slug, description = @description, own_working_hours = @own_working_hours,
    working_days = sqlc.narg('working_days')::text[], working_start = sqlc.narg('working_start')::text,
    working_end = sqlc.narg('working_end')::text, working_time_zone = sqlc.narg('working_time_zone')::text,
    managed_by = sqlc.narg('managed_by')::text, updated_at = @now, version = version + 1
WHERE org_id = @org_id AND id = @id;

-- DeleteTeam soft-deletes a Team and removes its Working hours: the row stays for the names that point at it, and its
-- name and slug are free at once.
-- name: DeleteTeam :exec
UPDATE teams
SET deleted_at = @now, updated_at = @now, own_working_hours = false, working_days = NULL, working_start = NULL,
    working_end = NULL, working_time_zone = NULL, version = version + 1
WHERE org_id = @org_id AND id = @id;

-- ListTeamSchedules lists the Schedules of a Team by name, which refuse its deletion (P-64).
-- name: ListTeamSchedules :many
SELECT public_id, name
FROM schedules
WHERE org_id = @org_id AND team_id = @team_id
ORDER BY lower(name), id;

-- DeleteTeamUsers removes every person from a Team.
-- name: DeleteTeamUsers :exec
DELETE FROM team_users
WHERE org_id = @org_id AND team_id = @team_id;

-- ReleaseOwnedDestinations leaves the Destinations that are not deleted and that the Team owns without an owner, each
-- with a new version, as a save of the Destination gives it, locking them in id order.
-- name: ReleaseOwnedDestinations :many
UPDATE destinations d
SET owning_team_id = NULL, updated_at = @now, version = d.version + 1
FROM (SELECT x.id
      FROM destinations x
      WHERE x.org_id = @org_id AND x.owning_team_id = @team_id AND x.deleted_at IS NULL
      ORDER BY x.id
      FOR NO KEY UPDATE OF x) AS locked
WHERE d.org_id = @org_id AND d.id = locked.id
RETURNING d.public_id, d.name;

-- ReleaseOwnedRoutes leaves the Routes that are not deleted and that the Team owns without an owner, each with a new
-- version, as a save of the Route gives it, locking them in id order.
-- name: ReleaseOwnedRoutes :many
UPDATE routes r
SET owning_team_id = NULL, updated_at = @now, version = r.version + 1
FROM (SELECT x.id
      FROM routes x
      WHERE x.org_id = @org_id AND x.owning_team_id = @team_id AND x.deleted_at IS NULL
      ORDER BY x.id
      FOR NO KEY UPDATE OF x) AS locked
WHERE r.org_id = @org_id AND r.id = locked.id
RETURNING r.public_id, r.name;

-- ListTeamUsers lists the people in a Team, by name, with their Role and status, how they are in it and the entries
-- of the identity provider that matched them; a deleted User, whom the deletion took out of every Team, is never
-- listed.
-- name: ListTeamUsers :many
SELECT u.id, u.public_id, u.name, u.login, u.role, u.status, tu.by_hand, tu.by_idp, tu.idp_matches
FROM team_users tu
JOIN users u ON u.org_id = tu.org_id AND u.id = tu.user_id
WHERE tu.org_id = @org_id AND tu.team_id = @team_id AND u.status <> 'deleted'
ORDER BY lower(u.name), u.id;

-- ListLinkedMessengers lists the Account links of the Users through Connections that are not deleted, by the name of
-- the Connection.
-- name: ListLinkedMessengers :many
SELECT al.user_id, c.type, c.public_id, c.name
FROM account_links al
JOIN connections c ON c.org_id = al.org_id AND c.id = al.connection_id
WHERE al.org_id = @org_id AND al.user_id = ANY(@user_ids::bigint[]) AND c.deleted_at IS NULL
ORDER BY al.user_id, c.name, c.id;

-- LockTeamUser reads a User that is not deleted to add to a Team, in share mode, so that the User's deletion, which
-- locks the row for update, either waits for the addition or is seen by it.
-- name: LockTeamUser :one
SELECT id, public_id, name, login, role, status
FROM users
WHERE org_id = @org_id AND public_id = @public_id AND status <> 'deleted'
FOR SHARE;

-- GetTeamUser reads one person in a Team.
-- name: GetTeamUser :one
SELECT u.id, u.public_id, u.name, u.login, u.role, u.status, tu.by_hand, tu.by_idp, tu.idp_matches
FROM team_users tu
JOIN users u ON u.org_id = tu.org_id AND u.id = tu.user_id
WHERE tu.org_id = @org_id AND tu.team_id = @team_id AND u.public_id = @public_id;

-- LockTeamMember reads one person in a Team and locks their row in it, so that a removal by hand decides from what a
-- sign-in that changes the same row committed; a removal locks the Team first, a sign-in the User first, and both then
-- the row.
-- name: LockTeamMember :one
SELECT u.id, u.public_id, u.name, u.login, u.role, u.status, tu.by_hand, tu.by_idp, tu.idp_matches
FROM team_users tu
JOIN users u ON u.org_id = tu.org_id AND u.id = tu.user_id
WHERE tu.org_id = @org_id AND tu.team_id = @team_id AND u.public_id = @public_id
FOR UPDATE OF tu;

-- InsertTeamUser adds a User to a Team by hand, or marks a person who is in it through the identity provider as added
-- by hand too; it changes nothing, and counts no row, when the User is in it by hand already.
-- name: InsertTeamUser :execrows
INSERT INTO team_users (org_id, team_id, user_id, by_hand, created_at)
VALUES (@org_id, @team_id, @user_id, true, @now)
ON CONFLICT (team_id, user_id) DO UPDATE SET by_hand = true
WHERE NOT team_users.by_hand;

-- DeleteTeamUser takes a User out of a Team.
-- name: DeleteTeamUser :execrows
DELETE FROM team_users
WHERE org_id = @org_id AND team_id = @team_id AND user_id = @user_id;

-- ClearByHand takes away the source by_hand of a person who is in a Team through the identity provider too.
-- name: ClearByHand :execrows
UPDATE team_users
SET by_hand = false
WHERE org_id = @org_id AND team_id = @team_id AND user_id = @user_id AND by_hand AND by_idp;

-- ListTeamIdpEntries lists the entries of the identity provider of the Teams, in their order.
-- name: ListTeamIdpEntries :many
SELECT team_id, claim, group_name
FROM team_idp_entries
WHERE org_id = @org_id AND team_id = ANY (@team_ids::bigint[])
ORDER BY team_id, position;

-- DeleteTeamIdpEntries removes the entries of the identity provider of a Team, which an update replaces as a whole.
-- name: DeleteTeamIdpEntries :exec
DELETE FROM team_idp_entries
WHERE org_id = @org_id AND team_id = @team_id;

-- InsertTeamIdpEntries stores the entries of a Team in their order; an empty claim reads the groups claim.
-- name: InsertTeamIdpEntries :exec
INSERT INTO team_idp_entries (org_id, team_id, claim, group_name, position)
SELECT @org_id, @team_id, nullif(c.claim, ''), g.group_name, g.position::integer
FROM unnest(@group_names::text[]) WITH ORDINALITY AS g (group_name, position)
JOIN unnest(@claims::text[]) WITH ORDINALITY AS c (claim, position) ON c.position = g.position;

-- ListIdpEntryClaims lists the claims the entries of the Teams that are not deleted read, the empty string for the
-- groups claim, so that a sign-in reads them.
-- name: ListIdpEntryClaims :many
SELECT DISTINCT coalesce(e.claim, '')::text AS claim
FROM team_idp_entries e
JOIN teams t ON t.org_id = e.org_id AND t.id = e.team_id
WHERE e.org_id = @org_id AND t.deleted_at IS NULL
ORDER BY 1;

-- ListIdpEntries lists the entries of the identity provider of every Team that is not deleted, by Team and in their
-- order, with the Team as the Audit log names it.
-- name: ListIdpEntries :many
SELECT e.team_id, t.public_id, t.name, e.claim, e.group_name
FROM team_idp_entries e
JOIN teams t ON t.org_id = e.org_id AND t.id = e.team_id
WHERE e.org_id = @org_id AND t.deleted_at IS NULL
ORDER BY e.team_id, e.position;

-- LockUserMemberships locks the rows of a User in the Teams that are not deleted, in Team order, with how they are in
-- each and the entries that matched them.
-- name: LockUserMemberships :many
SELECT tu.team_id, t.public_id, t.name, tu.by_hand, tu.by_idp, tu.idp_matches
FROM team_users tu
JOIN teams t ON t.org_id = tu.org_id AND t.id = tu.team_id
WHERE tu.org_id = @org_id AND tu.user_id = @user_id AND t.deleted_at IS NULL
ORDER BY tu.team_id
FOR UPDATE OF tu;

-- DeleteUserRowsOfDeletedTeams removes the rows of a User in Teams that are deleted, which a sign-in that raced the
-- deletion of a Team may have left: the sign-in holds the row of the User, and the deletion took the people out of the
-- Team before it.
-- name: DeleteUserRowsOfDeletedTeams :execrows
DELETE FROM team_users tu
USING teams t
WHERE tu.org_id = @org_id AND tu.user_id = @user_id AND t.org_id = @org_id AND t.id = tu.team_id
    AND t.deleted_at IS NOT NULL;

-- GetMember reads the User whose membership the identity provider changes, as the Audit log names them.
-- name: GetMember :one
SELECT public_id, name
FROM users
WHERE org_id = @org_id AND id = @id AND status <> 'deleted';

-- JoinThroughIdp puts a User into a Team through the identity provider with the entries that matched them, or adds the
-- source idp to a person added by hand.
-- name: JoinThroughIdp :exec
INSERT INTO team_users (org_id, team_id, user_id, by_hand, by_idp, idp_matches, created_at)
VALUES (@org_id, @team_id, @user_id, false, true, @idp_matches, @now)
ON CONFLICT (team_id, user_id) DO UPDATE SET by_idp = true, idp_matches = excluded.idp_matches;

-- SetIdpMatches records the entries that matched a person who stays in a Team through the identity provider.
-- name: SetIdpMatches :exec
UPDATE team_users
SET idp_matches = @idp_matches
WHERE org_id = @org_id AND team_id = @team_id AND user_id = @user_id;

-- LeaveThroughIdp takes away the source idp of a person who is in a Team by hand too.
-- name: LeaveThroughIdp :exec
UPDATE team_users
SET by_idp = false, idp_matches = '[]'
WHERE org_id = @org_id AND team_id = @team_id AND user_id = @user_id AND by_hand;

-- DeleteUserTeams takes a deleted User out of every Team and returns the Teams with the User, as the deletion left
-- their name, and how they were in each.
-- name: DeleteUserTeams :many
WITH removed AS (
    DELETE FROM team_users
    WHERE org_id = @org_id AND user_id = @user_id
    RETURNING team_id, by_hand, by_idp
)
SELECT t.public_id, t.name, u.public_id AS user_public_id, u.name AS user_name, r.by_hand, r.by_idp
FROM teams t
JOIN removed r ON r.team_id = t.id
JOIN users u ON u.org_id = t.org_id AND u.id = @user_id
WHERE t.org_id = @org_id
ORDER BY t.id;

-- ListTeamInfo lists the Teams that are not deleted, for muster_team_info.
-- name: ListTeamInfo :many
SELECT public_id, name
FROM teams
WHERE org_id = @org_id AND deleted_at IS NULL;

-- ListTeamMatchers lists the Team matchers of Teams, each Team's in their order.
-- name: ListTeamMatchers :many
SELECT team_id, label, op, value
FROM team_matchers
WHERE org_id = @org_id AND team_id = ANY(@team_ids::bigint[])
ORDER BY team_id, position;

-- DeleteTeamMatchers removes the Team matchers of a Team, which a save replaces as a whole.
-- name: DeleteTeamMatchers :exec
DELETE FROM team_matchers
WHERE org_id = @org_id AND team_id = @team_id;

-- InsertTeamMatchers writes the Team matchers of a Team in their order.
-- name: InsertTeamMatchers :exec
INSERT INTO team_matchers (org_id, team_id, label, op, value, position)
SELECT @org_id, @team_id, m.label, m.op, m.value, m.position
FROM (SELECT unnest(@labels::text[]) AS label, unnest(@ops::text[]) AS op, unnest(@matcher_values::text[]) AS value,
             generate_subscripts(@labels::text[], 1) - 1 AS position) AS m;

-- LockTeamsVersion locks the Organization's row FOR NO KEY UPDATE before a change of a Team, ahead of the Team's own
-- row: the lock order of a Route or a Destination saved with an owning Team, which takes the row of the Organization to
-- bump the order of its list first. The foreign-key checks of rows that name the Organization take a key share lock,
-- which this one lets through.
-- name: LockTeamsVersion :one
SELECT teams_version
FROM organizations
WHERE id = @org_id
FOR NO KEY UPDATE;

-- BumpTeamsVersion raises organizations.teams_version, the stamp of the cached classification of every replica, after
-- a change of a Team or of the Team label.
-- name: BumpTeamsVersion :exec
UPDATE organizations
SET teams_version = teams_version + 1
WHERE id = @org_id;

-- ListClassifiedTeams lists the Teams that are not deleted, which the Team label and the Team matchers name.
-- name: ListClassifiedTeams :many
SELECT id, public_id, name, slug
FROM teams
WHERE org_id = @org_id AND deleted_at IS NULL
ORDER BY id;

-- ListClassifiedMatchers lists the Team matchers of the Teams that are not deleted, each Team's in their order.
-- name: ListClassifiedMatchers :many
SELECT m.team_id, m.label, m.op, m.value
FROM team_matchers m
JOIN teams t ON t.org_id = m.org_id AND t.id = m.team_id
WHERE m.org_id = @org_id AND t.deleted_at IS NULL
ORDER BY m.team_id, m.position;

-- GetTeamLabel reads the Team label of the Organization (organization.team_label).
-- name: GetTeamLabel :one
SELECT team_label
FROM organizations
WHERE id = @org_id;

-- ListTeamLabelValues lists the values of the label @label, with the Static labels applied, of the Alerts last seen at
-- @since or later, leaving out empty values and the slugs of the Teams that are not deleted: each with when an Alert
-- that carries it was last seen and how many such Alerts there are, the most recently seen first. At most @max_values
-- values; the index alerts_org_last_seen_idx serves the window.
-- name: ListTeamLabelValues :many
SELECT (a.labels ->> @label::text)::text AS value, max(a.last_seen_at)::timestamptz AS last_seen_at,
       count(*)::bigint AS alerts
FROM alerts a
WHERE a.org_id = @org_id AND a.last_seen_at >= @since::timestamptz AND a.labels ->> @label::text <> ''
  AND NOT EXISTS (SELECT 1
                  FROM teams t
                  WHERE t.org_id = @org_id AND t.deleted_at IS NULL AND t.slug = a.labels ->> @label::text)
GROUP BY 1
ORDER BY 2 DESC, 1
LIMIT @max_values;

-- InsertTeamUpdate requests, in the transaction of a save of the Team @team_id, that the save reach the open Alert
-- Groups with a row of @kind: team_evaluation for the evaluation of their Teams (C-25.FR-13), team_name for the
-- re-render of the Root messages of those that have the Team after a rename (C-29.FR-1). The open_group_updates worker
-- of any replica claims the row. A row team_evaluation that no worker has claimed yet already covers the save, since
-- its run classifies with the Teams as they are then, and so does a row team_name of the same Team, which renders the
-- Team's name as it is then: it is locked, so that no worker claims it before this transaction commits, and no second
-- one is inserted.
-- name: InsertTeamUpdate :exec
WITH pending AS (
    SELECT u.id
    FROM open_group_updates u
    WHERE u.org_id = @org_id AND u.kind = @kind::text AND u.leased_by IS NULL
      AND (@kind::text = 'team_evaluation' OR u.team_id = @team_id)
    FOR UPDATE
)
INSERT INTO open_group_updates (org_id, kind, team_id, requested_at)
SELECT @org_id, @kind::text, @team_id, @requested_at::timestamptz
WHERE NOT EXISTS (SELECT 1 FROM pending);

-- InsertTeamDestinationsUpdate inserts the open_group_updates row team_destinations of a Team and, when the change
-- added or changed the Team's entry of a Destination, of that Destination, unless such a row is still unclaimed, which
-- it locks so that no worker claims it before the change commits. This save checked the current entry even
-- when the pending row came from an earlier replica.
-- name: InsertTeamDestinationsUpdate :exec
WITH pending AS (
    UPDATE open_group_updates u SET webhook_reach_checked = true
    WHERE u.org_id = @org_id AND u.kind = 'team_destinations' AND u.leased_by IS NULL AND u.team_id = @team_id
      AND u.destination_id IS NOT DISTINCT FROM sqlc.narg('destination_id')::bigint
    RETURNING u.id
)
INSERT INTO open_group_updates (org_id, kind, team_id, destination_id, requested_at, webhook_reach_checked)
SELECT @org_id, 'team_destinations', @team_id, sqlc.narg('destination_id')::bigint, @requested_at::timestamptz, true
WHERE NOT EXISTS (SELECT 1 FROM pending);

-- NotifyOpenGroupUpdates wakes the open Alert Group update workers of every replica once the transaction commits.
-- name: NotifyOpenGroupUpdates :exec
SELECT pg_notify(@channel::text, '');

-- The Destinations of the Teams (C-26.FR-1).

-- ListTeamDestinations lists the Destinations that are not deleted of the Teams with their Severity conditions and
-- their health, by Team, then by public_id.
-- name: ListTeamDestinations :many
SELECT td.team_id, td.destination_id, td.severity_condition, d.public_id, d.name, d.type, d.health, d.broken_since,
       d.broken_reason
FROM team_destinations td
JOIN destinations d ON d.org_id = td.org_id AND d.id = td.destination_id
WHERE td.org_id = @org_id AND td.team_id = ANY(@team_ids::bigint[]) AND d.deleted_at IS NULL
ORDER BY td.team_id, d.public_id;

-- ResolveTeamDestinations reads the Destinations that are not deleted among the public_ids, for the Destinations of
-- a Team.
-- name: ResolveTeamDestinations :many
SELECT id, public_id
FROM destinations
WHERE org_id = @org_id AND public_id = ANY(@public_ids::text[]) AND deleted_at IS NULL;

-- DropDeletedTeamDestinations removes from a Team the entries of Destinations that are deleted: one a save wrote while
-- the Destination's deletion committed, which no read returns.
-- name: DropDeletedTeamDestinations :exec
DELETE FROM team_destinations td
USING destinations d
WHERE td.org_id = @org_id AND td.team_id = @team_id AND d.org_id = td.org_id AND d.id = td.destination_id
  AND d.deleted_at IS NOT NULL;

-- DeleteTeamDestinations removes Destinations from a Team.
-- name: DeleteTeamDestinations :exec
DELETE FROM team_destinations
WHERE org_id = @org_id AND team_id = @team_id AND destination_id = ANY(@destination_ids::bigint[]);

-- DeleteAllTeamDestinations removes every Destination of a deleted Team.
-- name: DeleteAllTeamDestinations :exec
DELETE FROM team_destinations
WHERE org_id = @org_id AND team_id = @team_id;

-- LockTeamMembership takes, until the transaction ends, the membership lock of a Team exclusively (class
-- db.TeamMembershipLockClass) before its Destination entries change: whatever reads them for an Alert Group takes it
-- shared, so that the change and an Enqueue that reaches the Team's Destinations serialize.
-- name: LockTeamMembership :exec
SELECT pg_advisory_xact_lock(@lock_class::int, hashint8(@team_id::bigint));

-- UpsertTeamDestinations adds Destinations to a Team with their Severity conditions, added now, and changes the
-- condition of those it keeps, which keep when they were added.
-- name: UpsertTeamDestinations :exec
INSERT INTO team_destinations (org_id, team_id, destination_id, severity_condition, added_at)
SELECT @org_id, @team_id, d.id, d.condition, @now
FROM (SELECT unnest(@destination_ids::bigint[]) AS id, unnest(@conditions::text[]) AS condition) AS d
ON CONFLICT (team_id, destination_id) DO UPDATE SET severity_condition = excluded.severity_condition;

-- SyncTeamWebhookReach records reach in every webhook mode under the Team's membership lock, before the
-- next Command can record an event. Only a new or changed entry
-- meeting the level adds open Alert Groups. Removal also applies to resolved ones, but only to pairs
-- already reached (possibly before retention kept ids) that no Route or other Team entry still names.
-- name: SyncTeamWebhookReach :exec
WITH changed AS (
    SELECT d.id, td.severity_condition
    FROM destinations d
    LEFT JOIN team_destinations td ON td.org_id = d.org_id AND td.team_id = @team_id AND td.destination_id = d.id
    WHERE d.org_id = @org_id AND d.type = 'webhook' AND d.deleted_at IS NULL
      AND (d.id = ANY(@touched::bigint[]) OR (td.destination_id IS NULL AND d.public_id = ANY(@before_ids::text[])))
), checked AS (
    -- Even with no open Alert Groups, this save evaluated the current condition. A worker may
    -- still hold an earlier update for this entry, or an earlier replica may reuse this one.
    UPDATE team_destinations td SET webhook_reach_checked = true
    FROM changed c
    WHERE td.org_id = @org_id AND td.team_id = @team_id AND td.destination_id = c.id
)
INSERT INTO webhook_reach (org_id, alert_group_id, destination_id, active)
SELECT g.org_id, g.id, c.id, c.severity_condition IS NOT NULL
FROM alert_group_teams t
JOIN alert_groups g ON g.org_id = t.org_id AND g.id = t.alert_group_id
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id AND r.deliver_to_teams
CROSS JOIN changed c
LEFT JOIN webhook_reach h ON h.org_id = g.org_id AND h.alert_group_id = g.id AND h.destination_id = c.id
WHERE t.org_id = @org_id AND t.team_id = @team_id
  AND CASE WHEN c.severity_condition IS NOT NULL THEN
          g.status <> 'resolved' AND h.active IS NOT TRUE
          AND (c.severity_condition = 'any' OR (c.severity_condition = 'critical') = (g.severity_level = 'critical'))
      ELSE
          coalesce(h.active, EXISTS (SELECT 1 FROM webhook_events e
                                     WHERE e.org_id = g.org_id AND e.alert_group_id = g.id AND e.destination_id = c.id
                                       AND e.event <> 'escalation_webhook')
                             OR EXISTS (SELECT 1 FROM deliveries x
                                        WHERE x.org_id = g.org_id AND x.alert_group_id = g.id AND x.destination_id = c.id))
          AND NOT EXISTS (SELECT 1 FROM route_destinations rd
                          WHERE rd.org_id = g.org_id AND rd.route_id = g.route_id AND rd.destination_id = c.id)
          AND NOT EXISTS (SELECT 1 FROM alert_group_teams a
                          JOIN team_destinations td ON td.org_id = a.org_id AND td.team_id = a.team_id
                          WHERE a.org_id = g.org_id AND a.alert_group_id = g.id AND td.destination_id = c.id)
      END
ORDER BY g.id, c.id
ON CONFLICT (alert_group_id, org_id, destination_id) DO UPDATE
SET active = excluded.active
WHERE webhook_reach.org_id = @org_id AND webhook_reach.active <> excluded.active;

-- The Team mentions of the Teams (C-25.FR-8): the group that mentions a Team through each Connection whose messenger
-- can mention a group. What a Connection can mention is read from the Connection: its type, whether the last check of a
-- Slack Connection found usergroups:read, and whether the stored info of a Bridge declares group_mentions and the role
-- messenger — the role every bridge has that declares no roles (C-30.FR-1).

-- ListTeamMentions lists the Team mentions of the Teams for Connections that are not deleted, each with its Connection
-- and what the Connection can mention, by Team, then by the Connection's name and public_id.
-- name: ListTeamMentions :many
SELECT m.team_id, m.connection_id, m.group_name, m.slack_usergroup_id, c.public_id, c.name, c.type,
       c.slack_usergroups_read,
       coalesce(c.bridge_info->'capabilities'->'group_mentions' = 'true'::jsonb, false)::boolean AS group_mentions,
       (c.bridge_info->'roles' IS NULL OR c.bridge_info->'roles' @> '["messenger"]'::jsonb)::boolean AS messenger
FROM team_mentions m
JOIN connections c ON c.org_id = m.org_id AND c.id = m.connection_id
WHERE m.org_id = @org_id AND m.team_id = ANY(@team_ids::bigint[]) AND c.deleted_at IS NULL
ORDER BY m.team_id, c.name, c.public_id;

-- ListMentionConnections lists the Connections that are not deleted and may have a Destination — every Connection but
-- a Bridge whose stored info lists roles without messenger, a Notification gateway only (S-145) — with what each can
-- mention, by name and public_id.
-- name: ListMentionConnections :many
SELECT c.id, c.public_id, c.name, c.type, c.slack_usergroups_read,
       coalesce(c.bridge_info->'capabilities'->'group_mentions' = 'true'::jsonb, false)::boolean AS group_mentions
FROM connections c
WHERE c.org_id = @org_id AND c.deleted_at IS NULL
  AND (c.type <> 'bridge' OR c.bridge_info->'roles' IS NULL OR c.bridge_info->'roles' @> '["messenger"]'::jsonb)
ORDER BY c.name, c.public_id;

-- ResolveMentionConnections reads the Connections that are not deleted among the public_ids, with what each can
-- mention, for the Team mentions of a save, FOR SHARE in id order after the Team's own row: the deletion of a
-- Connection, which locks the Teams of its Team mentions and then the Connection, either waits for the save and deletes
-- what it wrote, or commits first and the save finds the Connection deleted.
-- name: ResolveMentionConnections :many
SELECT c.id, c.public_id, c.name, c.type, c.slack_usergroups_read,
       coalesce(c.bridge_info->'capabilities'->'group_mentions' = 'true'::jsonb, false)::boolean AS group_mentions,
       (c.bridge_info->'roles' IS NULL OR c.bridge_info->'roles' @> '["messenger"]'::jsonb)::boolean AS messenger
FROM connections c
WHERE c.org_id = @org_id AND c.public_id = ANY(@public_ids::text[]) AND c.deleted_at IS NULL
ORDER BY c.id
FOR SHARE OF c;

-- DeleteTeamMentions removes the Team mentions of a Team: before a save writes them again, and at its deletion.
-- name: DeleteTeamMentions :exec
DELETE FROM team_mentions
WHERE org_id = @org_id AND team_id = @team_id;

-- InsertTeamMentions adds the Team mentions of a Team, each a Connection with its group and, for a Slack Connection,
-- the user group's id, empty for the others.
-- name: InsertTeamMentions :exec
INSERT INTO team_mentions (org_id, team_id, connection_id, group_name, slack_usergroup_id, created_at)
SELECT @org_id, @team_id, m.connection_id, m.group_name, nullif(m.usergroup_id, ''), @now
FROM (SELECT unnest(@connection_ids::bigint[]) AS connection_id, unnest(@group_names::text[]) AS group_name,
             unnest(@usergroup_ids::text[]) AS usergroup_id) AS m;

-- GetTeamMention reads the Team mention of a Team that is not deleted for a Connection that is not deleted, with what
-- the Connection can mention, for delivery (S-140).
-- name: GetTeamMention :one
SELECT m.group_name, m.slack_usergroup_id, c.type, c.slack_usergroups_read,
       coalesce(c.bridge_info->'capabilities'->'group_mentions' = 'true'::jsonb, false)::boolean AS group_mentions,
       (c.bridge_info->'roles' IS NULL OR c.bridge_info->'roles' @> '["messenger"]'::jsonb)::boolean AS messenger
FROM team_mentions m
JOIN connections c ON c.org_id = m.org_id AND c.id = m.connection_id
JOIN teams t ON t.org_id = m.org_id AND t.id = m.team_id
WHERE m.org_id = @org_id AND m.team_id = @team_id AND m.connection_id = @connection_id AND c.deleted_at IS NULL
  AND t.deleted_at IS NULL;

-- ListTeamOwnedChains lists the Escalation chains a Team owns by name, which refuse its deletion (C-25.FR-10).
-- name: ListTeamOwnedChains :many
SELECT public_id, name
FROM escalation_chains
WHERE org_id = @org_id AND owning_team_id = @team_id
ORDER BY lower(name), id;

-- ListTeamChains lists the Escalation chains of the Teams with their Severity conditions and their owning Teams, by
-- Team, then by public_id.
-- name: ListTeamChains :many
SELECT tc.team_id, tc.severity_condition, c.public_id, c.name, o.public_id AS owner_public_id, o.name AS owner_name,
       o.slug AS owner_slug, (o.deleted_at IS NOT NULL)::boolean AS owner_deleted
FROM team_escalation_chains tc
JOIN escalation_chains c ON c.org_id = tc.org_id AND c.id = tc.chain_id
LEFT JOIN teams o ON o.org_id = c.org_id AND o.id = c.owning_team_id
WHERE tc.org_id = @org_id AND tc.team_id = ANY(@team_ids::bigint[])
ORDER BY tc.team_id, c.public_id;

-- ResolveTeamChains reads the Escalation chains among the public_ids FOR KEY SHARE, for the chains of a Team: the
-- deletion of a chain locks it FOR UPDATE and then reads the entries that name it, so it either sees this save's entry
-- or this save waits and then finds the chain gone.
-- name: ResolveTeamChains :many
SELECT id, public_id
FROM escalation_chains
WHERE org_id = @org_id AND public_id = ANY(@public_ids::text[])
ORDER BY id
FOR KEY SHARE;

-- DeleteTeamChainsExcept removes the Escalation chains of a Team other than those it keeps.
-- name: DeleteTeamChainsExcept :exec
DELETE FROM team_escalation_chains
WHERE org_id = @org_id AND team_id = @team_id AND chain_id <> ALL(@keep_ids::bigint[]);

-- UpsertTeamChains adds Escalation chains to a Team now with their Severity conditions, and changes the condition of
-- those it has, which keep the time they were added.
-- name: UpsertTeamChains :exec
INSERT INTO team_escalation_chains (org_id, team_id, chain_id, severity_condition, added_at)
SELECT @org_id, @team_id, x.id, x.condition, @now
FROM (SELECT unnest(@chain_ids::bigint[]) AS id, unnest(@conditions::text[]) AS condition) AS x
ON CONFLICT (team_id, chain_id) DO UPDATE SET severity_condition = excluded.severity_condition;

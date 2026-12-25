-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

-- ListRoutes lists the Routes that are not deleted in evaluation order, the Default route last, with their template
-- error and their active Storm, and the Organization's severity and Team labels, from which a Route's "Labels in the
-- message" are computed while it has no list of its own. message_layout is null while the Route follows Muster's
-- default layout.
-- name: ListRoutes :many
SELECT r.id, r.public_id, r.name, r.description, r.position, r.is_default, r.minimum_severity, r.group_key,
       r.reopen_window_seconds, r.grace_period_seconds, r.urgent_rise_removes_ack, r.snooze_durations_seconds,
       r.thread_batching_window_seconds, r.storm_threshold, r.language, r.template_root_message, r.template_line,
       r.template_ack_timeout_notice, r.ack_timeout_enabled, r.ack_timeout_first_interval_seconds,
       r.reminders_enabled, r.reminders_first_interval_seconds, r.reminders_cap_seconds, r.auto_unacknowledge,
       r.created_at, r.version, r.template_error_since, r.template_error, s.started_at AS storm_since,
       s.alert_group_count AS storm_alert_group_count, r.owning_team_id, t.public_id AS owning_team_public_id,
       t.name AS owning_team_name, t.slug AS owning_team_slug,
       (t.deleted_at IS NOT NULL)::boolean AS owning_team_deleted, r.message_labels, org.severity_label, org.team_label,
       r.deliver_to_teams, r.run_team_chains, r.managed_by, r.loud_events, r.new_alerts_remove_ack, r.message_layout,
       r.message_profile_id, r.message_overrides, mp.public_id AS profile_public_id,
       mp.system_key AS profile_key, mp.document AS profile_document
FROM routes r
JOIN organizations org ON org.id = r.org_id
LEFT JOIN message_profiles mp ON mp.org_id = r.org_id AND mp.id = coalesce(r.message_profile_id, org.default_message_profile_id)
    AND EXISTS (SELECT FROM message_profile_upgrade u WHERE u.org_id = @org_id AND u.phase = 'active')
LEFT JOIN storms s ON s.org_id = r.org_id AND s.route_id = r.id AND s.ended_at IS NULL
LEFT JOIN teams t ON t.org_id = r.org_id AND t.id = r.owning_team_id
WHERE r.org_id = @org_id AND r.deleted_at IS NULL
ORDER BY r.is_default, r.position, r.id;

-- GetRoute reads a Route that is not deleted with its place in evaluation order, zero-based, its template error, its
-- active Storm and the Organization's severity and Team labels, as ListRoutes does.
-- name: GetRoute :one
SELECT r.id, r.public_id, r.name, r.description, r.position, r.is_default, r.minimum_severity, r.group_key,
       r.reopen_window_seconds, r.grace_period_seconds, r.urgent_rise_removes_ack, r.snooze_durations_seconds,
       r.thread_batching_window_seconds, r.storm_threshold, r.language, r.template_root_message, r.template_line,
       r.template_ack_timeout_notice, r.ack_timeout_enabled, r.ack_timeout_first_interval_seconds,
       r.reminders_enabled, r.reminders_first_interval_seconds, r.reminders_cap_seconds, r.auto_unacknowledge,
       r.created_at, r.version, r.template_error_since, r.template_error,
       (SELECT count(*)
        FROM routes o
        WHERE o.org_id = @org_id AND o.deleted_at IS NULL
          AND (o.is_default, o.position, o.id) < (r.is_default, r.position, r.id))::bigint AS place,
       s.started_at AS storm_since, s.alert_group_count AS storm_alert_group_count,
       r.owning_team_id, t.public_id AS owning_team_public_id, t.name AS owning_team_name, t.slug AS owning_team_slug,
       (t.deleted_at IS NOT NULL)::boolean AS owning_team_deleted, r.message_labels, org.severity_label, org.team_label,
       r.deliver_to_teams, r.run_team_chains, r.managed_by, r.loud_events, r.new_alerts_remove_ack, r.message_layout,
       r.message_profile_id, r.message_overrides, mp.public_id AS profile_public_id,
       mp.system_key AS profile_key, mp.document AS profile_document
FROM routes r
JOIN organizations org ON org.id = r.org_id
LEFT JOIN message_profiles mp ON mp.org_id = r.org_id AND mp.id = coalesce(r.message_profile_id, org.default_message_profile_id)
    AND EXISTS (SELECT FROM message_profile_upgrade u WHERE u.org_id = @org_id AND u.phase = 'active')
LEFT JOIN storms s ON s.org_id = r.org_id AND s.route_id = r.id AND s.ended_at IS NULL
LEFT JOIN teams t ON t.org_id = r.org_id AND t.id = r.owning_team_id
WHERE r.org_id = @org_id AND r.public_id = @public_id AND r.deleted_at IS NULL;

-- name: LockRoutePresentation :one
-- Before reading the old fields for an update, order the choice of writer
-- with activation. The next statement reads the matching Route projection.
SELECT (phase = 'active')::boolean FROM message_profile_upgrade
WHERE org_id = @org_id FOR KEY SHARE;

-- LockRoute locks a Route that is not deleted for a change; the lock leaves the key alone, so that routing, whose
-- foreign key check on alerts.route_id takes a key share lock, never waits for it.
-- name: LockRoute :one
SELECT id
FROM routes
WHERE org_id = @org_id AND public_id = @public_id AND deleted_at IS NULL
FOR NO KEY UPDATE;

-- ListRouteMatchers lists the Matchers of the Routes, in their order.
-- name: ListRouteMatchers :many
SELECT route_id, label, op, value
FROM route_matchers
WHERE org_id = @org_id AND route_id = ANY(@route_ids::bigint[])
ORDER BY route_id, position;

-- BumpRouteOrder bumps the version of the Route list, the list ETag, and returns the new one; with @expected it
-- returns no row unless the version is still that one. The row lock serializes the changes of the list.
-- name: BumpRouteOrder :one
UPDATE organizations
SET route_order_version = route_order_version + 1
WHERE id = @org_id
  AND (sqlc.narg('expected')::bigint IS NULL OR route_order_version = sqlc.narg('expected')::bigint)
RETURNING route_order_version;

-- GetRouteOrderVersion reads the version of the Route list.
-- name: GetRouteOrderVersion :one
SELECT route_order_version
FROM organizations
WHERE id = @org_id;

-- InsertRoute creates a Route at the last position before the Default route, or with @first at the top of the list.
-- urgent is written as minimum_severity = 'critical', which a 0.1 replica of a rolling update still reads (C-26.FR-10).
-- name: InsertRoute :one
INSERT INTO routes (
    org_id, public_id, name, description, position, is_default, minimum_severity, urgent, group_key,
    reopen_window_seconds, grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds,
    thread_batching_window_seconds, storm_threshold, language, template_root_message, template_line,
    template_ack_timeout_notice,
    ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled, reminders_first_interval_seconds,
    reminders_cap_seconds, auto_unacknowledge, owning_team_id, message_labels, deliver_to_teams, run_team_chains,
    managed_by, loud_events, new_alerts_remove_ack, message_layout, message_profile_id, message_overrides, created_at, updated_at
)
SELECT @org_id, @public_id, @name, @description,
       coalesce((SELECT CASE WHEN @first::boolean THEN min(p.position) - 1 ELSE max(p.position) + 1 END
                 FROM routes p
                 WHERE p.org_id = @org_id AND NOT p.is_default AND p.deleted_at IS NULL), 0),
       false, @minimum_severity, @minimum_severity = 'critical', @group_key::text[], @reopen_window_seconds,
       @grace_period_seconds, @urgent_rise_removes_ack,
       @snooze_durations_seconds::bigint[], @thread_batching_window_seconds, @storm_threshold, @language,
       sqlc.narg('template_root_message'), sqlc.narg('template_line'), sqlc.narg('template_ack_timeout_notice'),
       @ack_timeout_enabled, @ack_timeout_first_interval_seconds, @reminders_enabled,
       @reminders_first_interval_seconds, @reminders_cap_seconds, @auto_unacknowledge,
       sqlc.narg('owning_team_id')::bigint, sqlc.narg('message_labels')::text[], @deliver_to_teams, @run_team_chains,
       sqlc.narg('managed_by')::text, @loud_events::text[], @new_alerts_remove_ack,
       sqlc.narg('message_layout')::jsonb, sqlc.narg('message_profile_id')::bigint, sqlc.narg('message_overrides')::jsonb, @now, @now
RETURNING id;

-- EnsureDefaultRoute creates the Default route of the Organization when it has none, and returns its public_id only
-- when it created it.
-- name: EnsureDefaultRoute :one
INSERT INTO routes (
    org_id, public_id, name, description, position, is_default, minimum_severity, urgent, group_key,
    reopen_window_seconds, grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds,
    thread_batching_window_seconds, storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds,
    reminders_enabled, reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, loud_events,
    new_alerts_remove_ack, created_at, updated_at
)
VALUES (
    @org_id, @public_id, @name, @description, 0, true, @minimum_severity, @minimum_severity = 'critical',
    @group_key::text[], @reopen_window_seconds,
    @grace_period_seconds, @urgent_rise_removes_ack, @snooze_durations_seconds::bigint[],
    @thread_batching_window_seconds, @storm_threshold, @language, @ack_timeout_enabled,
    @ack_timeout_first_interval_seconds, @reminders_enabled, @reminders_first_interval_seconds, @reminders_cap_seconds,
    @auto_unacknowledge, @loud_events::text[], @new_alerts_remove_ack, @now, @now
)
ON CONFLICT (org_id) WHERE is_default DO NOTHING
RETURNING public_id;

-- UpdateRoute replaces the configured fields of a Route and bumps its version; urgent is written as minimum_severity =
-- 'critical', which a 0.1 replica of a rolling update still reads (C-26.FR-10).
-- name: UpdateRoute :exec
UPDATE routes
SET name = @name, description = @description, minimum_severity = @minimum_severity,
    urgent = @minimum_severity = 'critical', group_key = @group_key::text[],
    reopen_window_seconds = @reopen_window_seconds, grace_period_seconds = @grace_period_seconds,
    urgent_rise_removes_ack = @urgent_rise_removes_ack, snooze_durations_seconds = @snooze_durations_seconds::bigint[],
    thread_batching_window_seconds = @thread_batching_window_seconds, storm_threshold = @storm_threshold,
    language = @language, template_root_message = sqlc.narg('template_root_message'),
    template_line = sqlc.narg('template_line'), template_ack_timeout_notice = sqlc.narg('template_ack_timeout_notice'),
    ack_timeout_enabled = @ack_timeout_enabled, ack_timeout_first_interval_seconds = @ack_timeout_first_interval_seconds,
    reminders_enabled = @reminders_enabled, reminders_first_interval_seconds = @reminders_first_interval_seconds,
    reminders_cap_seconds = @reminders_cap_seconds, auto_unacknowledge = @auto_unacknowledge,
    owning_team_id = sqlc.narg('owning_team_id')::bigint, message_labels = sqlc.narg('message_labels')::text[],
    deliver_to_teams = @deliver_to_teams, run_team_chains = @run_team_chains,
    managed_by = sqlc.narg('managed_by')::text, loud_events = @loud_events::text[],
    new_alerts_remove_ack = @new_alerts_remove_ack, message_layout = sqlc.narg('message_layout')::jsonb,
    message_profile_id = sqlc.narg('message_profile_id')::bigint, message_overrides = sqlc.narg('message_overrides')::jsonb,
    updated_at = @now, version = version + 1
WHERE org_id = @org_id AND id = @id;

-- DeleteRouteMatchers removes the Matchers of a Route before they are written again.
-- name: DeleteRouteMatchers :exec
DELETE FROM route_matchers
WHERE org_id = @org_id AND route_id = @route_id;

-- InsertRouteMatcher writes one Matcher of a Route at its position.
-- name: InsertRouteMatcher :exec
INSERT INTO route_matchers (route_id, org_id, position, label, op, value)
VALUES (@route_id, @org_id, @position, @label, @op, @value);

-- DeleteRoute soft-deletes a Route: it leaves every list and the evaluation order at once.
-- name: DeleteRoute :exec
UPDATE routes
SET deleted_at = @now, updated_at = @now, version = version + 1
WHERE org_id = @org_id AND id = @id AND NOT is_default;

-- SetRoutePositions rewrites the positions of the Routes.
-- name: SetRoutePositions :exec
UPDATE routes r
SET position = p.position
FROM (SELECT unnest(@ids::bigint[]) AS id, unnest(@positions::bigint[]) AS position) AS p
WHERE r.org_id = @org_id AND r.id = p.id;

-- ListRouteInfo lists the Routes that are not deleted for muster_route_info.
-- name: ListRouteInfo :many
SELECT public_id, name
FROM routes
WHERE org_id = @org_id AND deleted_at IS NULL;

-- GetRoutingStamp reads what decides whether the cached evaluation order is current — the version of the Route list,
-- which creation, deletion and reordering bump, with the sum of the versions of the Routes, which every edit bumps —
-- and the Severity level settings of the Organization.
-- name: GetRoutingStamp :one
SELECT o.route_order_version,
       (SELECT coalesce(sum(r.version), 0)
        FROM routes r
        WHERE r.org_id = @org_id AND r.deleted_at IS NULL)::bigint AS route_versions,
       o.severity_label, o.severity_mapping, o.team_label, o.teams_version
FROM organizations o
WHERE o.id = @org_id;

-- ShareTeamEvaluation takes the transaction advisory lock of the evaluation of the Teams (db.TeamEvaluationLockClass,
-- keyed by the Organization) shared, before the Snapshot reads the stamp of the classification: the evaluation of a
-- save takes it exclusively, so it waits for a Snapshot that classified with the Teams before the save.
-- name: ShareTeamEvaluation :exec
SELECT pg_advisory_xact_lock_shared(@lock_class::int, hashint8(@org_id::bigint));

-- ListAlertLabels reads the labels of Alerts, with their Static labels applied: the Alerts ids, and the Alerts
-- listed_ids that fire without a Route.
-- name: ListAlertLabels :many
SELECT id, labels
FROM alerts
WHERE org_id = @org_id
  AND (id = ANY(@ids::bigint[])
       OR (id = ANY(@listed_ids::bigint[]) AND status = 'firing' AND route_id IS NULL));

-- SetAlertRoutes records the Route and the Severity level of the current firing of each Alert; a route id of 0 and
-- an empty raw value are null.
-- name: SetAlertRoutes :exec
UPDATE alerts a
SET route_id = nullif(r.route_id, 0), severity_level = r.severity_level, severity_raw = nullif(r.severity_raw, '')
FROM (SELECT unnest(@ids::bigint[]) AS id, unnest(@route_ids::bigint[]) AS route_id,
             unnest(@severity_levels::text[]) AS severity_level, unnest(@severity_raws::text[]) AS severity_raw) AS r
WHERE a.org_id = @org_id AND a.id = r.id;

-- ResetAlertTeams forgets the Teams of Alerts that start firing, which InsertAlertTeams then records anew, and records
-- the value of the Team label that names no Team, empty for none; an Alert whose value stays the same is not written.
-- name: ResetAlertTeams :exec
WITH gone AS (
    DELETE FROM alert_teams
    WHERE org_id = @org_id AND alert_id = ANY(@ids::bigint[])
)
UPDATE alerts a
SET unknown_team_value = nullif(v.value, '')
FROM (SELECT unnest(@ids::bigint[]) AS id, unnest(@unknown_values::text[]) AS value) AS v
WHERE a.org_id = @org_id AND a.id = v.id AND a.unknown_team_value IS DISTINCT FROM nullif(v.value, '');

-- InsertAlertTeams records the Teams of Alerts that start firing with the rule that decided each, and the Team matcher
-- of the rule matcher; an empty matcher is null.
-- name: InsertAlertTeams :exec
INSERT INTO alert_teams (org_id, alert_id, team_id, rule, matcher)
SELECT @org_id, t.alert_id, t.team_id, t.rule, nullif(t.matcher, '')
FROM (SELECT unnest(@alert_ids::bigint[]) AS alert_id, unnest(@team_ids::bigint[]) AS team_id,
             unnest(@rules::text[]) AS rule, unnest(@matchers::text[]) AS matcher) AS t;

-- ListHeartbeatIntegrations lists the Integrations that are not deleted and have their Heartbeat on, with what
-- MusterHeartbeatLost carries of them: the public_id, the name and the Static labels.
-- name: ListHeartbeatIntegrations :many
SELECT public_id, name, static_labels
FROM integrations
WHERE org_id = @org_id AND deleted_at IS NULL AND heartbeat_enabled
ORDER BY id;

-- ListAlertingIntegrations lists the Integrations that are not deleted, the built-in one aside, with what the Internal
-- alerts about an Integration carry of them: the public_id, the name and the Static labels.
-- name: ListAlertingIntegrations :many
SELECT public_id, name, static_labels
FROM integrations
WHERE org_id = @org_id AND deleted_at IS NULL AND NOT builtin
ORDER BY id;

-- ListAlertingDestinations lists the Destinations that are not deleted, of every type, with what the Internal alerts
-- about a Destination carry of them: the public_id and the name.
-- name: ListAlertingDestinations :many
SELECT public_id, name
FROM destinations
WHERE org_id = @org_id AND deleted_at IS NULL
ORDER BY id;

-- ListAlertingSchedules lists the Schedules with what MusterScheduleGap carries of them: the public_id and the name,
-- the public_id, the name and the slug of their Team, and the Organization's Team label, under which the slug goes.
-- name: ListAlertingSchedules :many
SELECT s.public_id, s.name, t.public_id AS team_public_id, t.name AS team_name, t.slug AS team_slug, o.team_label
FROM schedules s
JOIN teams t ON t.org_id = s.org_id AND t.id = s.team_id
JOIN organizations o ON o.id = s.org_id
WHERE s.org_id = @org_id
ORDER BY s.id;

-- ListAlertingGateways lists the Notification gateways — the Bridge Connections that are not deleted whose stored info
-- declares the role gateway — with what MusterNotificationGatewayBroken carries of them: the public_id and the name.
-- name: ListAlertingGateways :many
SELECT public_id, name
FROM connections
WHERE org_id = @org_id AND type = 'bridge' AND deleted_at IS NULL AND bridge_info->'roles' @> '["gateway"]'::jsonb
ORDER BY id;

-- ListRouteSuggestionDismissals lists the Route suggestions a User dismissed.
-- name: ListRouteSuggestionDismissals :many
SELECT suggestion
FROM route_suggestion_dismissals
WHERE org_id = @org_id AND user_id = @user_id;

-- DismissRouteSuggestion records that a User dismissed a Route suggestion; a second dismissal changes nothing.
-- name: DismissRouteSuggestion :exec
INSERT INTO route_suggestion_dismissals (user_id, suggestion, org_id, dismissed_at)
VALUES (@user_id, @suggestion, @org_id, @dismissed_at)
ON CONFLICT (user_id, suggestion) DO NOTHING;

-- CountOpenAlertGroups counts the open Alert Groups of a Route, read-only (only groups writes alert_groups); a
-- deletion counts them after LockRoute, so that a Snapshot grouping on the Route either committed before or waits.
-- name: CountOpenAlertGroups :one
SELECT count(*)::bigint
FROM alert_groups
WHERE org_id = @org_id AND route_id = @route_id AND status <> 'resolved' AND moved_from_route_id IS NULL;

-- ListOpenAlertGroupCounts counts the open Alert Groups of each Route that has any (Route.open_alert_group_count).
-- name: ListOpenAlertGroupCounts :many
SELECT route_id, count(*)::bigint AS count
FROM alert_groups
WHERE org_id = @org_id AND status <> 'resolved' AND moved_from_route_id IS NULL
GROUP BY route_id;

-- RestampAlertRoutes records another Route for the current firing of Alerts: the Default route, for Alerts whose Route
-- was deleted while their Snapshot waited for it.
-- name: RestampAlertRoutes :exec
UPDATE alerts
SET route_id = @route_id
WHERE org_id = @org_id AND id = ANY(@ids::bigint[]);

-- ResolveDestinations reads the Destinations that are not deleted among the public_ids, for the Destinations of a
-- Route.
-- name: ResolveDestinations :many
SELECT id, public_id
FROM destinations
WHERE org_id = @org_id AND public_id = ANY(@public_ids::text[]) AND deleted_at IS NULL;

-- ListRouteDestinationIDs lists the Destinations that are not deleted of the Routes with their Severity conditions,
-- by public_id.
-- name: ListRouteDestinationIDs :many
SELECT rd.route_id, rd.destination_id, d.public_id, rd.severity_condition
FROM route_destinations rd
JOIN destinations d ON d.org_id = rd.org_id AND d.id = rd.destination_id
WHERE rd.org_id = @org_id AND rd.route_id = ANY(@route_ids::bigint[]) AND d.deleted_at IS NULL
ORDER BY rd.route_id, d.public_id;

-- InsertRouteDestinations adds Destinations to a Route with their Severity conditions, one each, added now.
-- name: InsertRouteDestinations :exec
INSERT INTO route_destinations (route_id, destination_id, org_id, severity_condition, added_at)
SELECT @route_id, d.id, @org_id, d.condition, @now
FROM (SELECT unnest(@destination_ids::bigint[]) AS id, unnest(@conditions::text[]) AS condition) AS d;

-- SetRouteDestinationConditions changes the Severity conditions of Destinations a Route keeps, one each.
-- name: SetRouteDestinationConditions :exec
UPDATE route_destinations rd
SET severity_condition = d.condition
FROM (SELECT unnest(@destination_ids::bigint[]) AS id, unnest(@conditions::text[]) AS condition) AS d
WHERE rd.org_id = @org_id AND rd.route_id = @route_id AND rd.destination_id = d.id;

-- DropDeletedRouteDestinations removes from a Route the entries of Destinations that are deleted: one a save wrote
-- while the Destination's deletion committed, which no read returns.
-- name: DropDeletedRouteDestinations :exec
DELETE FROM route_destinations rd
USING destinations d
WHERE rd.org_id = @org_id AND rd.route_id = @route_id AND d.org_id = rd.org_id AND d.id = rd.destination_id
  AND d.deleted_at IS NOT NULL;

-- DeleteRouteDestinations removes Destinations from a Route.
-- name: DeleteRouteDestinations :exec
DELETE FROM route_destinations
WHERE org_id = @org_id AND route_id = @route_id AND destination_id = ANY(@destination_ids::bigint[]);

-- LockRouteMembership takes, until the transaction ends, the membership lock of a Route exclusively before its
-- Destinations change: delivery's Enqueue takes it shared (ShareRouteMembership, class db.RouteMembershipLockClass),
-- so that a change of the Destinations and an Enqueue on the Route serialize.
-- name: LockRouteMembership :exec
SELECT pg_advisory_xact_lock(@lock_class::int, hashint8(@route_id::bigint));

-- ListTeamsOfDestination lists, in id order, the Teams whose Destination entries name a Destination about to be
-- deleted.
-- name: ListTeamsOfDestination :many
SELECT DISTINCT team_id
FROM team_destinations
WHERE org_id = @org_id AND destination_id = @destination_id
ORDER BY team_id;

-- LockTeamMembership takes, until the transaction ends, the membership lock of a Team exclusively (class
-- db.TeamMembershipLockClass) before the Team's Destination entries change: whatever reads them for an Alert Group
-- takes it shared, so that the change and an Enqueue that reaches the Team's Destinations serialize.
-- name: LockTeamMembership :exec
SELECT pg_advisory_xact_lock(@lock_class::int, hashint8(@team_id::bigint));

-- DeleteDestinationTeams removes a deleted Destination from every Team.
-- name: DeleteDestinationTeams :exec
DELETE FROM team_destinations
WHERE org_id = @org_id AND destination_id = @destination_id;

-- BumpRoutesOfDestination gives each Route that is not deleted of a Destination about to leave them a new version,
-- locking them in id order, and returns them in that order.
-- name: BumpRoutesOfDestination :many
UPDATE routes r
SET version = r.version + 1, updated_at = @now
FROM (SELECT x.id
      FROM routes x
      WHERE x.org_id = @org_id AND x.deleted_at IS NULL
        AND x.id IN (SELECT rd.route_id
                     FROM route_destinations rd
                     WHERE rd.org_id = @org_id AND rd.destination_id = @destination_id)
      ORDER BY x.id
      FOR NO KEY UPDATE OF x) AS locked
WHERE r.org_id = @org_id AND r.id = locked.id
RETURNING r.id, r.public_id;

-- HasOpenAlertGroups reports whether a Route has open Alert Groups, read-only (only groups writes alert_groups),
-- those moved to it included: a changed Minimum severity reaches them through open_group_updates.
-- name: HasOpenAlertGroups :one
SELECT EXISTS (
    SELECT 1
    FROM alert_groups
    WHERE org_id = @org_id AND route_id = @route_id AND status <> 'resolved'
)::boolean AS open;

-- InsertOpenGroupUpdate requests that a change of configuration of the Route @route_id reach its open Alert Groups
-- (C-26.FR-9): the worker of any replica claims the row. A row of the Route that no worker has claimed yet already
-- covers the save when it is of the same kind, or when both kinds re-render the Root messages (route_message_labels and
-- route_message_settings, which share their run): its run reads the Route as it is then. It is locked, so that no worker
-- claims it before this transaction commits, and no second one is inserted.
-- name: InsertOpenGroupUpdate :exec
WITH pending AS (
    SELECT u.id
    FROM open_group_updates u
    WHERE u.org_id = @org_id AND u.route_id = @route_id AND NOT u.presentation_work AND u.leased_by IS NULL
      AND (u.kind = @kind::text
           OR (u.kind IN ('route_message_labels', 'route_message_settings')
               AND @kind::text IN ('route_message_labels', 'route_message_settings')))
    FOR UPDATE
)
INSERT INTO open_group_updates (org_id, kind, route_id, requested_at)
SELECT @org_id, @kind::text, @route_id, @requested_at::timestamptz
WHERE NOT EXISTS (SELECT 1 FROM pending);

-- NotifyOpenGroupUpdates wakes the open Alert Group update workers of every replica once the transaction commits.
-- name: NotifyOpenGroupUpdates :exec
SELECT pg_notify(@channel::text, '');

-- LockOwningTeam reads the Team that is not deleted that a Route is to name as its owner, in share mode, so that the
-- Team's deletion, which locks it for update, either waits for the save or is seen by it.
-- name: LockOwningTeam :one
SELECT id, public_id, name, slug
FROM teams
WHERE org_id = @org_id AND public_id = @public_id AND deleted_at IS NULL
FOR SHARE;

-- ListUserTeams lists the public_ids of the Teams that are not deleted and that the User is in: "My Teams".
-- name: ListUserTeams :many
SELECT t.public_id
FROM team_users tu
JOIN teams t ON t.org_id = tu.org_id AND t.id = tu.team_id
WHERE tu.org_id = @org_id AND tu.user_id = @user_id AND t.deleted_at IS NULL
ORDER BY t.id;

-- ListRouteLabelSuggestions lists the labels of the Alerts of the Route's Alert Groups created since @since, each with
-- its most frequent value, the smallest of equally frequent ones, and the number of those Alert Groups whose Alerts
-- carry it, most frequent first, at most @lim, for "Labels in the message" (C-29.FR-2). What it reads is bounded before
-- any label is expanded: the @group_lim most recent of those Alert Groups, through alert_groups_route_idx, then the
-- memberships of one Alert Group after another, the most recent Alert Group and the newest membership first, through
-- alert_group_alerts_group_idx, until @alert_lim of them are taken; the subquery r keeps the order of the Alert Groups
-- known to the planner, so that the outer LIMIT stops the nested loop instead of sorting every membership. An Alert
-- that fired again in an Alert Group, one membership per Episode, counts once there.
-- name: ListRouteLabelSuggestions :many
WITH recent AS MATERIALIZED (
    SELECT g.id, g.created_at
    FROM alert_groups g
    WHERE g.org_id = @org_id AND g.route_id = @route_id AND g.created_at >= @since::timestamptz
    ORDER BY g.created_at DESC, g.id DESC
    LIMIT @group_lim::int
), members AS MATERIALIZED (
    SELECT r.id AS alert_group_id, m.alert_id
    FROM (SELECT q.id, q.created_at FROM recent q ORDER BY q.created_at DESC, q.id DESC) r
    CROSS JOIN LATERAL (
        SELECT n.id, n.alert_id
        FROM alert_group_alerts n
        WHERE n.org_id = @org_id AND n.alert_group_id = r.id
        ORDER BY n.id DESC
        LIMIT @alert_lim::int
    ) m
    ORDER BY r.created_at DESC, r.id DESC, m.id DESC
    LIMIT @alert_lim::int
)
SELECT l.name::text AS label, (mode() WITHIN GROUP (ORDER BY l.value))::text AS example_value,
       count(DISTINCT x.alert_group_id)::bigint AS alert_group_count
FROM (SELECT DISTINCT y.alert_group_id, y.alert_id FROM members y) x
JOIN alerts a ON a.org_id = @org_id AND a.id = x.alert_id
CROSS JOIN LATERAL jsonb_each_text(a.labels) AS l(name, value)
GROUP BY l.name
ORDER BY count(DISTINCT x.alert_group_id) DESC, l.name
LIMIT @lim;

-- ListPreviewTeams reads the Teams that are not deleted among the ids with their names and slugs, for the Teams the
-- preview "Where alerts go" names.
-- name: ListPreviewTeams :many
SELECT id, public_id, name, slug
FROM teams
WHERE org_id = @org_id AND id = ANY(@team_ids::bigint[]) AND deleted_at IS NULL
ORDER BY id;

-- ListPreviewTeamEntries lists the Destination entries of the Teams whose Destinations are not deleted, as delivery
-- reads them, for the preview "Where alerts go".
-- name: ListPreviewTeamEntries :many
SELECT td.team_id, td.destination_id, td.severity_condition
FROM team_destinations td
JOIN destinations d ON d.org_id = td.org_id AND d.id = td.destination_id
WHERE td.org_id = @org_id AND td.team_id = ANY(@team_ids::bigint[]) AND d.deleted_at IS NULL
ORDER BY td.team_id, td.destination_id;

-- ListPreviewDestinations reads the Destinations that are not deleted among the ids with their names, types and
-- health, for the preview "Where alerts go".
-- name: ListPreviewDestinations :many
SELECT id, public_id, name, type, health, broken_since, broken_reason
FROM destinations
WHERE org_id = @org_id AND id = ANY(@ids::bigint[]) AND deleted_at IS NULL
ORDER BY id;

-- ListRouteChains lists the Escalation chains of the Routes with their Severity conditions and their owning Teams, by
-- Route, then by public_id.
-- name: ListRouteChains :many
SELECT rc.route_id, rc.severity_condition, c.public_id, c.name, o.public_id AS owner_public_id, o.name AS owner_name,
       o.slug AS owner_slug, (o.deleted_at IS NOT NULL)::boolean AS owner_deleted
FROM route_escalation_chains rc
JOIN escalation_chains c ON c.org_id = rc.org_id AND c.id = rc.chain_id
LEFT JOIN teams o ON o.org_id = c.org_id AND o.id = c.owning_team_id
WHERE rc.org_id = @org_id AND rc.route_id = ANY(@route_ids::bigint[])
ORDER BY rc.route_id, c.public_id;

-- ResolveRouteChains reads the Escalation chains among the public_ids FOR KEY SHARE, for the chains of a Route: the
-- deletion of a chain locks it FOR UPDATE and then reads the entries that name it, so it either sees this save's entry
-- or this save waits and then finds the chain gone.
-- name: ResolveRouteChains :many
SELECT id, public_id
FROM escalation_chains
WHERE org_id = @org_id AND public_id = ANY(@public_ids::text[])
ORDER BY id
FOR KEY SHARE;

-- DeleteRouteChainsExcept removes the Escalation chains of a Route other than those it keeps.
-- name: DeleteRouteChainsExcept :exec
DELETE FROM route_escalation_chains
WHERE org_id = @org_id AND route_id = @route_id AND chain_id <> ALL(@keep_ids::bigint[]);

-- UpsertRouteChains adds Escalation chains to a Route now with their Severity conditions, and changes the condition of
-- those it has, which keep the time they were added.
-- name: UpsertRouteChains :exec
INSERT INTO route_escalation_chains (org_id, route_id, chain_id, severity_condition, added_at)
SELECT @org_id, @route_id, x.id, x.condition, @now
FROM (SELECT unnest(@chain_ids::bigint[]) AS id, unnest(@conditions::text[]) AS condition) AS x
ON CONFLICT (route_id, chain_id) DO UPDATE SET severity_condition = excluded.severity_condition;

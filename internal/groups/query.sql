-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

-- The queries of the Alert Group lifecycle. Only this package writes alert_groups, alert_group_alerts,
-- alert_group_teams, timeline_entries, notes and alert_group_counters (lint 2). Times are business times passed in from
-- Go.

-- GetGroupingSettings reads the Organization settings grouping needs: the Instance labels.
-- name: GetGroupingSettings :one
SELECT instance_labels
FROM organizations
WHERE id = @org_id;

-- ListChangedAlerts reads the Alerts of a Snapshot's changes, with the Route and Severity level routing stamped, and
-- whether routing recorded no Team and no value of the Team label that names no Team on each (no_teams).
-- name: ListChangedAlerts :many
SELECT a.id, a.integration_id, i.public_id AS integration_public_id, a.generator_url,
       a.fingerprint, a.labels, a.annotations, a.static_label_conflicts, a.status,
       a.starts_at, a.episode, a.route_id, a.severity_level,
       (a.unknown_team_value IS NULL
        AND NOT EXISTS (SELECT 1
                        FROM alert_teams t
                        WHERE t.org_id = a.org_id AND t.alert_id = a.id))::boolean AS no_teams
FROM alerts a
JOIN integrations i ON i.org_id = a.org_id AND i.id = a.integration_id
WHERE a.org_id = @org_id AND a.id = ANY(@ids::bigint[]);

-- ListFiringMemberships reads where the Alerts fire: an Alert lives in at most one Alert Group at a time.
-- name: ListFiringMemberships :many
SELECT id, alert_group_id, alert_id, episode, starts_at, annotations
FROM alert_group_alerts
WHERE org_id = @org_id AND alert_id = ANY(@alert_ids::bigint[]) AND state = 'firing';

-- LockRoutes locks the Routes that are not deleted FOR SHARE before grouping creates or joins an Alert Group on
-- them, in id order: a deletion, which locks its Route FOR NO KEY UPDATE and then counts the open Alert Groups, waits
-- for the Snapshot, or commits first and leaves the Route out of the result. Its columns are those of GetRoutePolicy,
-- in the same order, as are those of LockDefaultRoute: grouping reads all three as one policy.
-- name: LockRoutes :many
SELECT id, public_id, is_default, minimum_severity, group_key, reopen_window_seconds, grace_period_seconds,
       urgent_rise_removes_ack, loud_events, new_alerts_remove_ack
FROM routes
WHERE org_id = @org_id AND id = ANY(@ids::bigint[]) AND deleted_at IS NULL
ORDER BY id
FOR SHARE;

-- LockDefaultRoute locks the Default route FOR SHARE, for the Alerts whose Route was deleted meanwhile.
-- name: LockDefaultRoute :one
SELECT id, public_id, is_default, minimum_severity, group_key, reopen_window_seconds, grace_period_seconds,
       urgent_rise_removes_ack, loud_events, new_alerts_remove_ack
FROM routes
WHERE org_id = @org_id AND is_default
FOR SHARE;

-- GetRoutePolicy reads the policy of a Route, deleted or not, that an existing Alert Group belongs to, with the Loud
-- events that decide the loudness of the rows it records (route.loud_events, C-36.FR-2) and whether new Alerts remove
-- the acknowledgement (route.new_alerts_remove_ack, C-36.FR-6).
-- name: GetRoutePolicy :one
SELECT id, public_id, is_default, minimum_severity, group_key, reopen_window_seconds, grace_period_seconds,
       urgent_rise_removes_ack, loud_events, new_alerts_remove_ack
FROM routes
WHERE org_id = @org_id AND id = @id;

-- GetTimerPolicy reads the timer policy of a Route, deleted or not, at the time a timer is set or fires (C-17): the
-- ack timeout, the Reminders and auto-unacknowledge, and the Loud events that decide the loudness of the notices
-- (route.loud_events, C-36.FR-2).
-- name: GetTimerPolicy :one
SELECT ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled, reminders_first_interval_seconds,
       reminders_cap_seconds, auto_unacknowledge, loud_events
FROM routes
WHERE org_id = @org_id AND id = @id;

-- FindOpenGroup finds the open Alert Group of a Route and Group key values; Alert Groups moved to the Default route
-- are left out, as alert_groups_open_key leaves them out.
-- name: FindOpenGroup :one
SELECT id
FROM alert_groups
WHERE org_id = @org_id AND route_id = @route_id AND group_key_sha256 = @group_key_sha256
  AND status <> 'resolved' AND moved_from_route_id IS NULL;

-- FindReopenableGroup finds the latest system-resolved Alert Group of a Route and Group key values whose Reopen
-- window is still open at now.
-- name: FindReopenableGroup :one
SELECT id
FROM alert_groups
WHERE org_id = @org_id AND route_id = @route_id AND group_key_sha256 = @group_key_sha256
  AND reopen_deadline > @now::timestamptz
ORDER BY resolved_at DESC, id DESC
LIMIT 1;

-- PeekGroup reads, without a lock, the Route and the Grace period of an Alert Group, so that the end of its Grace
-- period finds the Alert Groups it changes before it locks them all in id order.
-- name: PeekGroup :one
SELECT route_id, grace_deadline
FROM alert_groups
WHERE org_id = @org_id AND id = @id;

-- LockGroups locks Alert Groups for a change, with the main Alert Group of each attached one among them, in one order,
-- so that two transactions never wait for each other: each main Alert Group right before the Alert Groups attached to
-- it, those by id, and every other Alert Group by id (C-37.FR-3) — the order of a Command on a main Alert Group, which
-- locks it and then, through following, its attached ones by id. Only when both a main Alert Group and one attached
-- to it are requested, look up the other attached ones below the highest requested id on alert_groups_attached_to_idx.
-- Otherwise following could first lock a lower id after a higher one. The order is that of the statement's snapshot; an
-- attachment committed while it waits for a lock is the caller's to check (lock). The lock is FOR NO KEY UPDATE, as a
-- change never deletes an Alert Group or changes its id: it excludes every other change, but not the FOR KEY SHARE
-- that a foreign-key check of a row referencing the Alert Group takes, such as a delivery row its transaction updates
-- a second time while the dispatcher waits for that row (the lock order of the delivery worker,
-- internal/delivery/worker.go).
-- name: LockGroups :many
SELECT g.id, g.public_id, g.number, g.route_id, g.moved_from_route_id, g.group_key_labels, g.group_key_values,
       g.group_key_sha256, g.title, g.title_from_group_key, g.summary, g.description, g.common_labels,
       g.common_annotations, g.integration_ids, g.status, g.severity_level, g.urgent, g.owner_user_id,
       g.acknowledged_at, g.snooze_until, g.snooze_no_end, g.snoozed_while_urgent, g.snoozed_by_user_id,
       g.snoozed_by_service_account_id, g.firing_alert_count, g.resolved_alert_count, g.reopen_count, g.resolved_at,
       g.resolved_by_kind, g.resolved_by_user_id, g.resolved_by_service_account_id, g.resolve_reason,
       g.resolve_reason_text, g.reopen_deadline, g.prior_status, g.prior_owner_user_id, g.prior_snooze_until,
       g.prior_snooze_no_end, g.prior_snoozed_while_urgent, g.prior_snoozed_by_user_id,
       g.prior_snoozed_by_service_account_id, g.grace_deadline, g.firing_again_after_id, g.event_seq, g.created_at,
       g.last_changed_at, g.first_acknowledged_at, g.first_published_at, g.ack_timeout_started_at,
       g.ack_timeout_notices_sent, g.unclaimed, g.reminders_sent, g.reminders_unanswered, g.last_reminder_at,
       g.owner_answered_at, g.first_acknowledged_by_user_id, g.chain_generation, g.kept_back, g.attached_to_id,
       g.resolved_with_id
FROM alert_groups g
WHERE g.org_id = @org_id AND g.id = ANY(ARRAY(
    SELECT x.id
    FROM unnest(@ids::bigint[]) AS x(id)
    UNION
    SELECT extra.id
    FROM (
        SELECT a.attached_to_id AS main_id, max(a.id) AS last_id
        FROM alert_groups a
        WHERE a.org_id = @org_id AND a.id = ANY(@ids::bigint[]) AND a.attached_to_id IS NOT NULL
        GROUP BY a.attached_to_id
    ) m
    CROSS JOIN LATERAL (
        SELECT m.main_id AS id
        UNION ALL
        SELECT s.id
        FROM alert_groups s
        WHERE m.main_id = ANY(@ids::bigint[]) AND s.org_id = @org_id
          AND s.attached_to_id = m.main_id AND s.id < m.last_id
    ) extra))
ORDER BY coalesce(g.attached_to_id, g.id), g.attached_to_id IS NOT NULL, g.id
FOR NO KEY UPDATE OF g;

-- EnsureCounter creates the Organization's row of alert_group_counters on first use.
-- name: EnsureCounter :exec
INSERT INTO alert_group_counters (org_id)
VALUES (@org_id)
ON CONFLICT (org_id) DO NOTHING;

-- SavepointGrouping marks where grouping that joins open Alert Groups without the counter row starts, so that it can
-- start again under the counter row when an Alert Group it found turns out to need a creation or a Reopen.
-- name: SavepointGrouping :exec
SAVEPOINT grouping;

-- RollbackGrouping undoes grouping back to SavepointGrouping, releasing the Alert Group locks it took since.
-- name: RollbackGrouping :exec
ROLLBACK TO SAVEPOINT grouping;

-- LockCounter locks the Organization's counter row: every change that makes an Alert Group open — a creation or a
-- Reopen — takes it first, so that two of them never race for one Route and Group key.
-- name: LockCounter :one
SELECT last_number
FROM alert_group_counters
WHERE org_id = @org_id
FOR UPDATE;

-- LockRouteStorm locks the active Storm of a Route that grouping creates an Alert Group in FOR NO KEY UPDATE, and
-- ShareRouteStorm the active Storm of any other Route whose Alert Groups it changes FOR SHARE: both before the first
-- change of an Alert Group, in Route id order, so that every grouping transaction takes its Storms in one order and
-- none upgrades a Storm it shares (delivery's JoinStorm after its LockActiveStorm, the same predicate).
-- name: LockRouteStorm :many
SELECT id
FROM storms
WHERE org_id = @org_id AND route_id = @route_id AND ended_at IS NULL
FOR NO KEY UPDATE;

-- name: ShareRouteStorm :many
SELECT id
FROM storms
WHERE org_id = @org_id AND route_id = @route_id AND ended_at IS NULL
FOR SHARE;

-- NextNumber takes the next #N; a rollback returns it, so no gap appears.
-- name: NextNumber :one
UPDATE alert_group_counters
SET last_number = last_number + 1
WHERE org_id = @org_id
RETURNING last_number;

-- InsertGroup creates an Alert Group, firing.
-- name: InsertGroup :one
INSERT INTO alert_groups (
    org_id, public_id, number, route_id, group_key_labels, group_key_values, group_key_sha256, title,
    title_from_group_key, summary, description, common_labels, common_annotations, integration_ids, status,
    severity_level, urgent, firing_again_after_id, created_at, last_changed_at
)
VALUES (
    @org_id, @public_id, @number, @route_id, @group_key_labels::text[], @group_key_values, @group_key_sha256, @title,
    @title_from_group_key, sqlc.narg('summary'), sqlc.narg('description'), @common_labels, @common_annotations,
    @integration_ids::bigint[], 'firing', @severity_level, @urgent, sqlc.narg('firing_again_after_id'), @created_at, @created_at
)
RETURNING id;

-- SaveGroup writes the state of an Alert Group after a change; @created_kept_back marks the one its creation made kept
-- back, which nothing clears (C-34.FR-12). Mark the transaction as attachment-aware for the guard
-- of migration 0074. The setting is local to this transaction, including through a pooler.
-- name: SaveGroup :exec
UPDATE alert_groups
SET route_id = @route_id, moved_from_route_id = sqlc.narg('moved_from_route_id'), title = @title,
    title_from_group_key = @title_from_group_key, summary = sqlc.narg('summary'),
    description = sqlc.narg('description'), common_labels = @common_labels,
    common_annotations = @common_annotations, integration_ids = @integration_ids::bigint[], status = @status,
    severity_level = @severity_level, urgent = @urgent, owner_user_id = sqlc.narg('owner_user_id'),
    acknowledged_at = sqlc.narg('acknowledged_at'), snooze_until = sqlc.narg('snooze_until'),
    snooze_no_end = @snooze_no_end, snoozed_while_urgent = @snoozed_while_urgent,
    snoozed_by_user_id = sqlc.narg('snoozed_by_user_id'),
    snoozed_by_service_account_id = sqlc.narg('snoozed_by_service_account_id'),
    firing_alert_count = @firing_alert_count, resolved_alert_count = @resolved_alert_count,
    reopen_count = @reopen_count, resolved_at = sqlc.narg('resolved_at'),
    resolved_by_kind = sqlc.narg('resolved_by_kind'), resolved_by_user_id = sqlc.narg('resolved_by_user_id'),
    resolved_by_service_account_id = sqlc.narg('resolved_by_service_account_id'),
    resolve_reason = sqlc.narg('resolve_reason'), resolve_reason_text = sqlc.narg('resolve_reason_text'),
    reopen_deadline = sqlc.narg('reopen_deadline'), prior_status = sqlc.narg('prior_status'),
    prior_owner_user_id = sqlc.narg('prior_owner_user_id'), prior_snooze_until = sqlc.narg('prior_snooze_until'),
    prior_snooze_no_end = sqlc.narg('prior_snooze_no_end'),
    prior_snoozed_while_urgent = sqlc.narg('prior_snoozed_while_urgent'),
    prior_snoozed_by_user_id = sqlc.narg('prior_snoozed_by_user_id'),
    prior_snoozed_by_service_account_id = sqlc.narg('prior_snoozed_by_service_account_id'),
    grace_deadline = sqlc.narg('grace_deadline'), event_seq = @event_seq, last_changed_at = @last_changed_at,
    first_acknowledged_at = sqlc.narg('first_acknowledged_at'),
    first_acknowledged_by_user_id = sqlc.narg('first_acknowledged_by_user_id'),
    first_published_at = sqlc.narg('first_published_at'), ack_timeout_started_at = sqlc.narg('ack_timeout_started_at'),
    ack_timeout_notices_sent = @ack_timeout_notices_sent, unclaimed = @unclaimed, reminders_sent = @reminders_sent,
    reminders_unanswered = @reminders_unanswered, last_reminder_at = sqlc.narg('last_reminder_at'),
    owner_answered_at = sqlc.narg('owner_answered_at'), chain_generation = @chain_generation, kept_back = @kept_back,
    created_kept_back = created_kept_back OR @created_kept_back::boolean,
    attached_to_id = sqlc.narg('attached_to_id'), resolved_with_id = sqlc.narg('resolved_with_id')
FROM (SELECT set_config('muster.attachment_writer', 'on', true)) AS writer
WHERE org_id = @org_id AND id = @id;

-- IsActiveUser reports whether a User can still own an Alert Group: a disabled or deleted Owner has no
-- acknowledgements.
-- name: IsActiveUser :one
SELECT EXISTS (
    SELECT 1
    FROM users
    WHERE org_id = @org_id AND id = @id AND status = 'active'
)::boolean AS active;

-- LockActiveUser locks the row of a User who acknowledges, FOR SHARE, while they are active: a disable or a delete of
-- that User, which releases their acknowledgements, waits for the acknowledgement or makes it refused.
-- name: LockActiveUser :many
SELECT id
FROM users
WHERE org_id = @org_id AND id = @id AND status = 'active'
FOR SHARE;

-- ShareUser locks the row of a User who snoozes, FOR SHARE, before the Alert Group, as LockActiveUser does for who
-- acknowledges: a change of the User's display name or Account links, which locks the row and then writes the
-- re-render of the open Alert Groups whose footer names them, waits for the Snooze, whose Alert Group it then finds,
-- or the Snooze renders the footer after the change.
-- name: ShareUser :many
SELECT id
FROM users
WHERE org_id = @org_id AND id = @id
FOR SHARE;

-- ShareServiceAccount locks the row of a Service account that snoozes, FOR SHARE, before the Alert Group: a rename of
-- it, which locks the row and then writes the re-render of the open Alert Groups it snoozed, waits for the Snooze, or
-- the Snooze renders the footer after the rename.
-- name: ShareServiceAccount :many
SELECT id
FROM service_accounts
WHERE org_id = @org_id AND id = @id
FOR SHARE;

-- InsertMemberships adds Alerts to Alert Groups, firing.
-- name: InsertMemberships :exec
INSERT INTO alert_group_alerts (org_id, alert_group_id, alert_id, episode, state, joined_at, starts_at, annotations)
SELECT @org_id, unnest(@alert_group_ids::bigint[]), unnest(@alert_ids::bigint[]), unnest(@episodes::bigint[]),
       'firing', @joined_at, unnest(@starts_ats::timestamptz[]), unnest(@annotations::jsonb[]);

-- ResolveMemberships ends firing memberships whose Alerts resolved, each with its reason.
-- name: ResolveMemberships :exec
UPDATE alert_group_alerts m
SET state = 'resolved', ended_at = @ended_at::timestamptz, resolve_reason = r.reason, resolve_reason_text = r.reason_text
FROM (SELECT unnest(@ids::bigint[]) AS id, unnest(@reasons::text[]) AS reason,
             unnest(@reason_texts::text[]) AS reason_text) AS r
WHERE m.org_id = @org_id AND m.id = r.id AND m.state = 'firing';

-- MoveMemberships ends firing memberships whose Alerts were grouped again, into the Alert Group that took them.
-- name: MoveMemberships :exec
UPDATE alert_group_alerts m
SET state = 'moved', ended_at = @ended_at::timestamptz, moved_to_alert_group_id = r.moved_to
FROM (SELECT unnest(@ids::bigint[]) AS id, unnest(@moved_tos::bigint[]) AS moved_to) AS r
WHERE m.org_id = @org_id AND m.id = r.id AND m.state = 'firing';

-- UpdateMemberships records the startsAt of a Continuation and the annotations as last seen.
-- name: UpdateMemberships :exec
UPDATE alert_group_alerts m
SET starts_at = r.starts_at, annotations = r.annotations
FROM (SELECT unnest(@ids::bigint[]) AS id, unnest(@starts_ats::timestamptz[]) AS starts_at,
             unnest(@annotations::jsonb[]) AS annotations) AS r
WHERE m.org_id = @org_id AND m.id = r.id;

-- ListGroupFiringAlerts lists the Alerts firing in Alert Groups with their labels: the comparison of a Replacement,
-- and the tails that a Grace period end groups again.
-- name: ListGroupFiringAlerts :many
SELECT m.id, m.alert_group_id, m.alert_id, m.episode, m.starts_at, m.annotations, a.integration_id, a.fingerprint,
       i.public_id AS integration_public_id, a.generator_url, a.labels, a.static_label_conflicts, a.severity_level, a.status
FROM alert_group_alerts m
JOIN alerts a ON a.org_id = m.org_id AND a.id = m.alert_id
JOIN integrations i ON i.org_id = a.org_id AND i.id = a.integration_id
WHERE m.org_id = @org_id AND m.alert_group_id = ANY(@alert_group_ids::bigint[]) AND m.state = 'firing'
ORDER BY m.alert_group_id, m.id;

-- InsertTimelineEntry records one Timeline entry: a lifecycle event or a system entry.
-- name: InsertTimelineEntry :exec
INSERT INTO timeline_entries (
    org_id, public_id, alert_group_id, at, kind, event, event_seq, system_event, loudness, mentions, actor_kind,
    actor_user_id, actor_service_account_id, api_token_id, token_name, transport, reason, from_status, to_status,
    owner_user_id, previous_owner_user_id, snooze_until, fingerprints, replaced_label, label_conflicts, period_from,
    period_to, detail, notice_number, missed_count, team_id, team_rule, team_matcher, team_value, destination_id,
    paged_user_ids, gateway_connection_id, escalation_run_id, escalation_chain_id, step_number, page_everyone,
    page_importance, assignees, maintenance_window_id, cause, other_alert_group_id, caused_by_user_id,
    caused_by_service_account_id, direct_page_id
)
VALUES (
    @org_id, @public_id, @alert_group_id, @at, @kind, sqlc.narg('event'), sqlc.narg('event_seq'),
    sqlc.narg('system_event'), sqlc.narg('loudness'), @mentions::text[], @actor_kind, sqlc.narg('actor_user_id'),
    sqlc.narg('actor_service_account_id'), sqlc.narg('api_token_id'), sqlc.narg('token_name'), @transport,
    sqlc.narg('reason'), sqlc.narg('from_status'), sqlc.narg('to_status'), sqlc.narg('owner_user_id'),
    sqlc.narg('previous_owner_user_id'), sqlc.narg('snooze_until'), sqlc.narg('fingerprints')::text[],
    sqlc.narg('replaced_label'), sqlc.narg('label_conflicts')::text[], sqlc.narg('period_from'),
    sqlc.narg('period_to'), sqlc.narg('detail'), sqlc.narg('notice_number'), sqlc.narg('missed_count'),
    sqlc.narg('team_id'), sqlc.narg('team_rule'), sqlc.narg('team_matcher'), sqlc.narg('team_value'),
    sqlc.narg('destination_id'), sqlc.narg('paged_user_ids')::bigint[], sqlc.narg('gateway_connection_id'),
    sqlc.narg('escalation_run_id'), sqlc.narg('escalation_chain_id'), sqlc.narg('step_number'),
    sqlc.narg('page_everyone'), sqlc.narg('page_importance'), sqlc.narg('assignees')::jsonb,
    sqlc.narg('maintenance_window_id')::bigint, sqlc.narg('cause')::text, sqlc.narg('other_alert_group_id')::bigint,
    sqlc.narg('caused_by_user_id')::bigint, sqlc.narg('caused_by_service_account_id')::bigint, sqlc.narg('direct_page_id')::bigint
);

-- Only the dispatcher's existing Ack Timeout entry receives this context.
-- Match the partition key and skip additional recipients of the same event.
-- name: SaveThreadNotice :execrows
UPDATE timeline_entries
SET thread_notice = @notice::jsonb
WHERE org_id = @org_id AND alert_group_id = @alert_group_id AND at = @at
  AND event_seq = @event_seq::bigint AND event = 'ack_timeout' AND thread_notice IS NULL;

-- InsertNote records a Note with the event_seq of its note_added lifecycle event (C-10.FR-8).
-- name: InsertNote :exec
INSERT INTO notes (
    org_id, public_id, alert_group_id, event_seq, body, actor_kind, actor_user_id, actor_service_account_id,
    api_token_id, token_name, transport, created_at
)
VALUES (
    @org_id, @public_id, @alert_group_id, @event_seq, @body, @actor_kind, sqlc.narg('actor_user_id'),
    sqlc.narg('actor_service_account_id'), sqlc.narg('api_token_id'), sqlc.narg('token_name'), @transport,
    @created_at
);

-- ListJoinedDuringSnooze lists the fingerprints of the Alerts that joined an Alert Group during its current Snooze
-- (C-09.FR-8): after the last Timeline entry that took it into snoozed from another status, and, when that entry is a
-- Reopen into snoozed, the Alerts that reopened it.
-- name: ListJoinedDuringSnooze :many
WITH snoozed AS (
    SELECT t.at, t.event
    FROM timeline_entries t
    WHERE t.org_id = @org_id AND t.alert_group_id = @alert_group_id AND t.to_status = 'snoozed'
      AND t.from_status IS DISTINCT FROM 'snoozed'
    ORDER BY t.at DESC, t.id DESC
    LIMIT 1
)
SELECT a.fingerprint, m.alert_id, m.episode, i.public_id AS integration_public_id, m.starts_at, m.ended_at, m.state,
       (a.episode = m.episode)::boolean AS current_episode, a.labels, m.annotations, a.generator_url
FROM alert_group_alerts m
JOIN alerts a ON a.org_id = m.org_id AND a.id = m.alert_id
JOIN integrations i ON i.org_id = a.org_id AND i.id = a.integration_id
JOIN snoozed s ON m.joined_at > s.at OR (s.event = 'reopened' AND m.joined_at = s.at)
WHERE m.org_id = @org_id AND m.alert_group_id = @alert_group_id
ORDER BY a.fingerprint, m.id;

-- ListOwnedGroups lists the Alert Groups a User owns, for the release of a disabled or deleted Owner (C-03.FR-13):
-- acknowledged by them, or resolved by the system inside a Reopen window that would reopen them acknowledged by
-- them.
-- name: ListOwnedGroups :many
SELECT id
FROM alert_groups
WHERE org_id = @org_id
  AND ((status = 'acknowledged' AND owner_user_id = @user_id::bigint)
       OR (status = 'resolved' AND prior_status = 'acknowledged' AND prior_owner_user_id = @user_id::bigint))
ORDER BY id;

-- ListOpenGroupIDs lists the open Alert Groups of the Organization, for the downtime entries.
-- name: ListOpenGroupIDs :many
SELECT id
FROM alert_groups
WHERE org_id = @org_id AND status <> 'resolved'
ORDER BY id;

-- InsertDowntimeEntries records "Muster was unavailable from … to …" on Alert Groups.
-- name: InsertDowntimeEntries :exec
INSERT INTO timeline_entries (org_id, public_id, alert_group_id, at, kind, system_event, actor_kind, transport,
                              period_from, period_to)
SELECT @org_id, unnest(@public_ids::text[]), unnest(@alert_group_ids::bigint[]), @at, 'system',
       'muster_unavailable', 'system', 'system', @period_from::timestamptz, @period_to::timestamptz;

-- UpsertTimer sets the deadline of an Alert Group's timer of a kind, with the number of the notice or Reminder it
-- stands for, free of any lease.
-- name: UpsertTimer :exec
INSERT INTO timers (org_id, alert_group_id, kind, deadline, notice_number, created_at, updated_at)
VALUES (@org_id, @alert_group_id::bigint, @kind, @deadline, sqlc.narg('notice_number'), @now, @now)
ON CONFLICT (alert_group_id, kind) WHERE alert_group_id IS NOT NULL
DO UPDATE SET deadline = excluded.deadline, notice_number = excluded.notice_number, lease_owner = NULL,
              lease_until = NULL, attempts = 0, updated_at = excluded.updated_at;

-- GetGroupTimer reads the deadline of an Alert Group's timer of a kind, after the Alert Group is locked: a timer fired
-- after another change moved it finds a deadline other than the one it was claimed with.
-- name: GetGroupTimer :one
SELECT deadline
FROM timers
WHERE org_id = @org_id AND alert_group_id = @alert_group_id::bigint AND kind = @kind;

-- GetLastReminderSeq reads the lifecycle event number of the last Reminder of an Alert Group: a reminder, or a
-- notices_missed that stands for Reminders, which mentions the Owner (C-17.FR-5, FR-7).
-- name: GetLastReminderSeq :one
SELECT event_seq::bigint
FROM timeline_entries
WHERE org_id = @org_id AND alert_group_id = @alert_group_id
  AND (event = 'reminder' OR (event = 'notices_missed' AND 'owner' = ANY(mentions)))
ORDER BY event_seq DESC
LIMIT 1;

-- DeleteTimer stops an Alert Group's timer of a kind.
-- name: DeleteTimer :exec
DELETE FROM timers
WHERE org_id = @org_id AND alert_group_id = @alert_group_id::bigint AND kind = @kind;

-- NotifyTimers wakes the timer workers of every replica once the transaction commits.
-- name: NotifyTimers :exec
SELECT pg_notify(@channel::text, '');

-- LockRouteForMove locks a Route that is not deleted against grouping, which takes it FOR SHARE, while its open
-- Alert Groups move to the Default route.
-- name: LockRouteForMove :one
SELECT id, public_id, name, is_default
FROM routes
WHERE org_id = @org_id AND public_id = @public_id AND deleted_at IS NULL
FOR NO KEY UPDATE;

-- ListOpenGroupsOfRoute lists the open Alert Groups of a Route.
-- name: ListOpenGroupsOfRoute :many
SELECT id
FROM alert_groups
WHERE org_id = @org_id AND route_id = @route_id AND status <> 'resolved' AND moved_from_route_id IS NULL
ORDER BY id;

-- GetGroup reads an Alert Group by public_id with its Route, the #N of the Alert Group it fires again after, the
-- label of its latest Replacement, the Alerts still firing in it, retention.alert_details, its Owner and Snooze, and,
-- when a person resolved it, the open Alert Group of the same Route and key that takes part in grouping (C-10.FR-7),
-- and whether its Route was deleted, which Unresolve needs. Urgency is derived from the Severity level alone, Urgent
-- exactly when critical (C-26.FR-8), whatever routes.urgent and organizations.critical_is_urgent hold, which a 0.1
-- replica of a rolling update may still write. It has a Delivery problem (C-13.FR-12) when a delivery of it is Not delivered or deleted in the messenger, waits for a Broken Destination, or
-- has a Thread not attached. Its next notice is the earliest of its ack_timeout and reminder timers (C-17.FR-9): an
-- empty kind and the zero time 0001-01-01 when it has none. A Reminder waits for its Owner's answer while it is
-- acknowledged, a Reminder was sent and the Owner has not answered since the last one (C-17.FR-10).
-- name: GetGroup :one
SELECT g.id, g.public_id, g.number, g.title, g.summary, g.status, g.severity_level,
       (g.severity_level = 'critical')::boolean AS urgent, g.group_key_values,
       g.common_labels, g.common_annotations, g.integration_ids, g.reopen_count, g.firing_alert_count,
       g.resolved_alert_count, g.resolved_at, g.resolved_by_kind, g.resolved_by_user_id,
       g.resolved_by_service_account_id, g.resolve_reason, g.resolve_reason_text, g.created_at, g.last_changed_at,
       r.public_id AS route_public_id, r.name AS route_name,
       coalesce((SELECT p.number
                 FROM alert_groups p
                 WHERE p.org_id = g.org_id AND p.id = g.firing_again_after_id), 0)::bigint AS firing_again_after_number,
       coalesce((SELECT e.replaced_label
                 FROM timeline_entries e
                 WHERE e.org_id = g.org_id AND e.alert_group_id = g.id AND e.event = 'alert_replaced'
                 ORDER BY e.at DESC, e.id DESC
                 LIMIT 1), '')::text AS replaced_label,
       (SELECT count(*)
        FROM alert_group_alerts m
        WHERE m.org_id = g.org_id AND m.alert_group_id = g.id AND m.state = 'firing')::bigint AS still_firing,
       o.retention_alert_details_days, g.owner_user_id, g.snooze_until, g.snoozed_by_user_id,
       g.snoozed_by_service_account_id,
       coalesce(nw.public_id, '')::text AS newer_public_id, coalesce(nw.number, 0)::bigint AS newer_number,
       (r.deleted_at IS NOT NULL)::boolean AS route_deleted, dp.delivery_problem::boolean AS delivery_problem,
       g.unclaimed, g.kept_back, coalesce(nn.kind, '')::text AS next_notice_kind,
       coalesce(nn.deadline, '0001-01-01 00:00:00+00')::timestamptz AS next_notice_at,
       (g.status = 'acknowledged' AND g.reminders_sent > 0
        AND (g.owner_answered_at IS NULL OR g.owner_answered_at < g.last_reminder_at))::boolean AS reminder_pending,
       coalesce(mg.public_id, '')::text AS attached_to_public_id, coalesce(mg.number, 0)::bigint AS attached_to_number,
       coalesce(mg.title, '')::text AS attached_to_title,
       (SELECT count(*)
        FROM alert_groups a
        WHERE a.org_id = g.org_id AND a.attached_to_id = g.id)::bigint AS attached_count,
       coalesce(wg.public_id, '')::text AS resolved_with_public_id,
       coalesce(wg.number, 0)::bigint AS resolved_with_number, coalesce(wg.title, '')::text AS resolved_with_title
FROM alert_groups g
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
JOIN organizations o ON o.id = g.org_id
LEFT JOIN alert_groups mg ON mg.org_id = g.org_id AND mg.id = g.attached_to_id
LEFT JOIN alert_groups wg ON wg.org_id = g.org_id AND wg.id = g.resolved_with_id
LEFT JOIN LATERAL (SELECT n.public_id, n.number
                   FROM alert_groups n
                   WHERE g.resolved_by_kind = 'user' AND g.moved_from_route_id IS NULL AND n.org_id = g.org_id
                     AND n.route_id = g.route_id AND n.group_key_sha256 = g.group_key_sha256
                     AND n.status <> 'resolved' AND n.moved_from_route_id IS NULL
                   LIMIT 1) nw ON true
JOIN LATERAL (SELECT EXISTS (SELECT 1
                             FROM deliveries d
                             JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
                             WHERE d.org_id = g.org_id AND d.alert_group_id = g.id
                               AND (d.state IN ('not_delivered', 'deleted_in_messenger')
                                    OR (d.state = 'pending' AND ds.health = 'broken')
                                    OR d.thread_state = 'unattached')) AS delivery_problem) dp ON true
LEFT JOIN LATERAL (SELECT t.kind, t.deadline
                   FROM timers t
                   WHERE t.org_id = g.org_id AND t.alert_group_id = g.id AND t.kind IN ('ack_timeout', 'reminder')
                   ORDER BY t.deadline
                   LIMIT 1) nn ON true
WHERE g.org_id = @org_id AND g.public_id = @public_id;

-- GetGroupID reads the id of an Alert Group by public_id, with when it was resolved and retention.alert_details, which
-- decide whether its details are removed.
-- name: GetGroupID :one
SELECT g.id, g.resolved_at, g.owner_user_id, o.retention_alert_details_days
FROM alert_groups g
JOIN organizations o ON o.id = g.org_id
WHERE g.org_id = @org_id AND g.public_id = @public_id;

-- GetGroupRef names an Alert Group by id: its public_id and #N.
-- name: GetGroupRef :one
SELECT public_id, number
FROM alert_groups
WHERE org_id = @org_id AND id = @id;

-- ListIntegrationRefs names Integrations, deleted ones included.
-- name: ListIntegrationRefs :many
SELECT id, public_id, name
FROM integrations
WHERE org_id = @org_id AND id = ANY(@ids::bigint[])
ORDER BY name, id;

-- ListUserRefs names Users, deleted ones included.
-- name: ListUserRefs :many
SELECT id, public_id, name, login, status
FROM users
WHERE org_id = @org_id AND id = ANY(@ids::bigint[]);

-- ListServiceAccountRefs names Service accounts, deleted ones included.
-- name: ListServiceAccountRefs :many
SELECT id, public_id, name, status
FROM service_accounts
WHERE org_id = @org_id AND id = ANY(@ids::bigint[]);

-- ListGroupAlerts lists the Alerts of an Alert Group, firing first, then those that ended, and with @include_attached
-- after them those of each Alert Group attached to it, in the order of their numbers, firing first within each
-- (C-37.FR-12), after a position: seq is the place of the Alert Group, 0 for its own and the number of an attached one,
-- @rank 0 for firing and 1 for ended. The attached Alert Groups are read from alert_groups_attached_to_idx; each row
-- names its Alert Group.
-- name: ListGroupAlerts :many
SELECT m.id, (m.state <> 'firing')::boolean AS ended, m.state, m.starts_at, m.annotations, m.ended_at,
       m.resolve_reason, m.resolve_reason_text, a.id AS alert_id, a.fingerprint, a.labels, a.generator_url,
       a.last_seen_at, i.public_id AS integration_public_id, i.name AS integration_name,
       (CASE WHEN g.id = @alert_group_id::bigint THEN 0 ELSE g.number END)::bigint AS seq,
       g.public_id AS alert_group_public_id, g.number AS alert_group_number, g.title AS alert_group_title
FROM alert_groups g
JOIN alert_group_alerts m ON m.org_id = g.org_id AND m.alert_group_id = g.id
JOIN alerts a ON a.org_id = m.org_id AND a.id = m.alert_id
JOIN integrations i ON i.org_id = a.org_id AND i.id = a.integration_id
WHERE g.org_id = @org_id
  AND g.id IN (SELECT @alert_group_id::bigint
               UNION ALL
               SELECT x.id
               FROM alert_groups x
               WHERE x.org_id = @org_id AND @include_attached::boolean AND x.attached_to_id = @alert_group_id::bigint)
  AND (@all_states::boolean OR (m.state = 'firing') = @firing::boolean)
  AND ((CASE WHEN g.id = @alert_group_id::bigint THEN 0 ELSE g.number END), (m.state <> 'firing')::int, m.id)
      > (@after_seq::bigint, @after_rank::int, @after_id::bigint)
ORDER BY seq, (m.state <> 'firing')::int, m.id
LIMIT @lim;

-- ListAlertGroupKeys lists the Alertmanager groupKeys that listed each Alert during its current or last firing.
-- name: ListAlertGroupKeys :many
SELECT p.alert_id, g.group_key
FROM alert_presences p
JOIN alerts a ON a.org_id = p.org_id AND a.id = p.alert_id
JOIN alertmanager_groups g ON g.org_id = p.org_id AND g.id = p.alertmanager_group_id
WHERE p.org_id = @org_id AND p.alert_id = ANY(@alert_ids::bigint[]) AND p.last_seen_at >= a.fired_at
ORDER BY p.alert_id, g.group_key;

-- The Timeline merges three sources by (at, source, id): its entries (source 0), Notes (1) and delivery events (2).
-- A page reads up to @lim of each after the position of the previous page and keeps the first @lim of the merge.

-- ListTimelineDesc reads the Timeline entries of an Alert Group, newest first, before a position.
-- name: ListTimelineDesc :many
SELECT t.id, t.public_id, t.at, t.kind, t.event, t.event_seq, t.system_event, t.loudness, t.mentions, t.actor_kind, t.actor_user_id,
       t.actor_service_account_id, t.token_name, t.transport, t.reason, t.from_status, t.to_status, t.owner_user_id,
       t.previous_owner_user_id, t.snooze_until, t.fingerprints, t.replaced_label, t.label_conflicts, t.notice_number,
       t.missed_count, t.period_from, t.period_to, t.detail, t.team_id, t.team_rule, t.team_matcher, t.team_value, t.destination_id,
       t.paged_user_ids, t.gateway_connection_id, t.escalation_run_id, t.escalation_chain_id, t.step_number, t.assignees,
       t.page_everyone, t.page_importance, t.maintenance_window_id, t.cause, t.other_alert_group_id, t.caused_by_user_id,
       t.caused_by_service_account_id,
       dc.public_id AS direct_public_id, dc.name AS direct_name, dc.type AS direct_type,
       p.state AS direct_outcome, p.reason AS direct_reason
FROM timeline_entries t
LEFT JOIN pages p ON p.org_id = t.org_id AND p.id = t.direct_page_id AND p.alert_group_id = t.alert_group_id
LEFT JOIN connections dc ON dc.org_id = p.org_id AND dc.id = p.direct_connection_id
WHERE t.org_id = @org_id AND t.alert_group_id = @alert_group_id
  AND (cardinality(@kinds::text[]) = 0 OR t.kind = ANY(@kinds::text[]))
  AND (sqlc.narg('at')::timestamptz IS NULL
       OR (t.at, 0, t.id) < (sqlc.narg('at')::timestamptz, @source::int, @id::bigint))
ORDER BY t.at DESC, t.id DESC
LIMIT @lim;

-- ListTimelineAsc reads the Timeline entries of an Alert Group, oldest first, after a position.
-- name: ListTimelineAsc :many
SELECT t.id, t.public_id, t.at, t.kind, t.event, t.event_seq, t.system_event, t.loudness, t.mentions, t.actor_kind, t.actor_user_id,
       t.actor_service_account_id, t.token_name, t.transport, t.reason, t.from_status, t.to_status, t.owner_user_id,
       t.previous_owner_user_id, t.snooze_until, t.fingerprints, t.replaced_label, t.label_conflicts, t.notice_number,
       t.missed_count, t.period_from, t.period_to, t.detail, t.team_id, t.team_rule, t.team_matcher, t.team_value, t.destination_id,
       t.paged_user_ids, t.gateway_connection_id, t.escalation_run_id, t.escalation_chain_id, t.step_number, t.assignees,
       t.page_everyone, t.page_importance, t.maintenance_window_id, t.cause, t.other_alert_group_id, t.caused_by_user_id,
       t.caused_by_service_account_id,
       dc.public_id AS direct_public_id, dc.name AS direct_name, dc.type AS direct_type,
       p.state AS direct_outcome, p.reason AS direct_reason
FROM timeline_entries t
LEFT JOIN pages p ON p.org_id = t.org_id AND p.id = t.direct_page_id AND p.alert_group_id = t.alert_group_id
LEFT JOIN connections dc ON dc.org_id = p.org_id AND dc.id = p.direct_connection_id
WHERE t.org_id = @org_id AND t.alert_group_id = @alert_group_id
  AND (cardinality(@kinds::text[]) = 0 OR t.kind = ANY(@kinds::text[]))
  AND (sqlc.narg('at')::timestamptz IS NULL
       OR (t.at, 0, t.id) > (sqlc.narg('at')::timestamptz, @source::int, @id::bigint))
ORDER BY t.at, t.id
LIMIT @lim;

-- ListTimelineNotes reads the Notes of an Alert Group for the Timeline, newest first with @descending, after a
-- position.
-- name: ListTimelineNotes :many
SELECT id, public_id, created_at, body, actor_kind, actor_user_id, actor_service_account_id, token_name, transport
FROM notes
WHERE org_id = @org_id AND alert_group_id = @alert_group_id
  AND (sqlc.narg('at')::timestamptz IS NULL
       OR (@descending::boolean AND (created_at, 1, id) < (sqlc.narg('at')::timestamptz, @source::int, @id::bigint))
       OR (NOT @descending::boolean
           AND (created_at, 1, id) > (sqlc.narg('at')::timestamptz, @source::int, @id::bigint)))
ORDER BY CASE WHEN @descending::boolean THEN created_at END DESC, CASE WHEN @descending::boolean THEN id END DESC,
         created_at, id
LIMIT @lim;

-- ListTimelineDeliveryEvents reads the delivery events of an Alert Group for the Timeline, newest first with
-- @descending, after a position: every kind but mention_delivered, which only closes the warnings of a Destination
-- (C-28.FR-3), with the detail of a mention_not_delivered and the Team its entry's target names.
-- name: ListTimelineDeliveryEvents :many
SELECT e.id, e.public_id, e.occurred_at, e.kind, e.loudness, e.mentions, e.error, d.public_id AS destination_public_id,
       d.name AS destination_name, e.detail, coalesce(mt.public_id, '')::text AS mention_team_public_id,
       coalesce(mt.name, '')::text AS mention_team_name, coalesce(mt.slug, '')::text AS mention_team_slug,
       (mt.deleted_at IS NOT NULL)::boolean AS mention_team_deleted
FROM delivery_events e
JOIN destinations d ON d.org_id = e.org_id AND d.id = e.destination_id
LEFT JOIN teams mt ON mt.org_id = e.org_id AND e.kind = 'mention_not_delivered'
                  AND mt.public_id = e.detail -> 'target' ->> 'team_id'
WHERE e.org_id = @org_id AND e.alert_group_id = @alert_group_id::bigint AND e.kind <> 'mention_delivered'
  AND (sqlc.narg('at')::timestamptz IS NULL
       OR (@descending::boolean
           AND (e.occurred_at, 2, e.id) < (sqlc.narg('at')::timestamptz, @source::int, @id::bigint))
       OR (NOT @descending::boolean
           AND (e.occurred_at, 2, e.id) > (sqlc.narg('at')::timestamptz, @source::int, @id::bigint)))
ORDER BY CASE WHEN @descending::boolean THEN e.occurred_at END DESC,
         CASE WHEN @descending::boolean THEN e.id END DESC, e.occurred_at, e.id
LIMIT @lim;

-- CountOpenGroupsByRoute counts the open Alert Groups per Route that is not deleted and status, for
-- muster_alert_groups.
-- name: CountOpenGroupsByRoute :many
SELECT r.public_id, g.status, count(*)::bigint AS count
FROM alert_groups g
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
WHERE g.org_id = @org_id AND g.status <> 'resolved'
GROUP BY r.public_id, g.status;

-- ListRoutePublicIDs lists the Routes that are not deleted, for the zero series of muster_alert_groups.
-- name: ListRoutePublicIDs :many
SELECT public_id
FROM routes
WHERE org_id = @org_id AND deleted_at IS NULL;

-- The Alert Group list (C-09.FR-13) reads the summary rows in one of four orders. Every query runs with the plan of its
-- parameters (Store.CustomPlans), so that the filters left unset fold away and the planner picks the index of the
-- filters that are set: the partial open index for the default tab, the started or changed index for a range, the
-- trigram indexes for text, the jsonb_path_ops index for = label Matchers, the unique (org_id, number) for #N. The time
-- range selects lifetimes that overlap it — created_at < to AND (resolved_at IS NULL OR resolved_at >= from), written
-- with the status that the CHECK ties to resolved_at, so that the open index and alert_groups_resolved_idx serve it —
-- and is ignored for a number. Label Matchers other than = with a value are matched in Go on common_labels, after
-- these conditions; urgency and the newer open Alert Group are derived as in GetGroup. The Owner filter, with
-- @owner_set, selects the Alert Groups the User @owner_id owns, or nobody owns when it is null; @assignee the firing
-- ones where that User is an Assignee (C-32.FR-18), through alert_group_assignees_user_idx — only a firing Alert Group
-- has Assignees, and the rows a replica without migration 0050 left after an acknowledgement never show. The Delivery
-- problem
-- (C-13.FR-12) and the next notice (C-17.FR-9) are derived as in GetGroup; @unclaimed selects the Unclaimed Alert Groups
-- or the others (C-09.FR-13). @attached selects the Alert Groups attached to a main one, or the others, and
-- @attached_to those attached to that main Alert Group, through alert_groups_attached_to_idx (C-37.FR-13); each row
-- carries attached_to_id and resolved_with_id, which one read per page names (ListTimelineGroups).

-- ListGroupsStartedDesc reads a batch of the Alert Group list, newest start first, after the cursor when given.
-- name: ListGroupsStartedDesc :many
SELECT g.id, g.public_id, g.number, g.title, g.summary, g.status, g.severity_level,
       (g.severity_level = 'critical')::boolean AS urgent, g.common_labels,
       g.integration_ids, g.reopen_count, g.firing_alert_count, g.resolved_alert_count, g.resolved_at,
       g.resolved_by_kind, g.resolved_by_user_id, g.resolved_by_service_account_id, g.resolve_reason,
       g.resolve_reason_text, g.created_at, g.last_changed_at, r.public_id AS route_public_id, r.name AS route_name,
       g.owner_user_id, g.snooze_until, g.snoozed_by_user_id, g.snoozed_by_service_account_id,
       coalesce(nw.public_id, '')::text AS newer_public_id, coalesce(nw.number, 0)::bigint AS newer_number,
       (r.deleted_at IS NOT NULL)::boolean AS route_deleted, dp.delivery_problem::boolean AS delivery_problem,
       g.unclaimed, g.kept_back, coalesce(nn.kind, '')::text AS next_notice_kind,
       coalesce(nn.deadline, '0001-01-01 00:00:00+00')::timestamptz AS next_notice_at,
       (g.status = 'acknowledged' AND g.reminders_sent > 0
        AND (g.owner_answered_at IS NULL OR g.owner_answered_at < g.last_reminder_at))::boolean AS reminder_pending,
       g.attached_to_id, g.resolved_with_id,
       (SELECT count(*) FROM alert_groups a
        WHERE a.org_id = g.org_id AND a.attached_to_id = g.id)::bigint AS attached_count
FROM alert_groups g
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
LEFT JOIN LATERAL (SELECT n.public_id, n.number
                   FROM alert_groups n
                   WHERE g.resolved_by_kind = 'user' AND g.moved_from_route_id IS NULL AND n.org_id = g.org_id
                     AND n.route_id = g.route_id AND n.group_key_sha256 = g.group_key_sha256
                     AND n.status <> 'resolved' AND n.moved_from_route_id IS NULL
                   LIMIT 1) nw ON true
JOIN LATERAL (SELECT EXISTS (SELECT 1
                             FROM deliveries d
                             JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
                             WHERE d.org_id = g.org_id AND d.alert_group_id = g.id
                               AND (d.state IN ('not_delivered', 'deleted_in_messenger')
                                    OR (d.state = 'pending' AND ds.health = 'broken')
                                    OR d.thread_state = 'unattached')) AS delivery_problem) dp ON true
LEFT JOIN LATERAL (SELECT t.kind, t.deadline
                   FROM timers t
                   WHERE t.org_id = g.org_id AND t.alert_group_id = g.id AND t.kind IN ('ack_timeout', 'reminder')
                   ORDER BY t.deadline
                   LIMIT 1) nn ON true
WHERE g.org_id = @org_id AND g.status = ANY(@statuses::text[])
  AND (sqlc.narg('number')::bigint IS NULL OR g.number = sqlc.narg('number')::bigint)
  AND (sqlc.narg('number')::bigint IS NOT NULL
       OR (g.created_at < @range_to::timestamptz
           AND (g.status <> 'resolved' OR (g.status = 'resolved' AND g.resolved_at >= @range_from::timestamptz))))
  AND (cardinality(@route_ids::bigint[]) = 0 OR g.route_id = ANY(@route_ids::bigint[]))
  AND (cardinality(@integration_ids::bigint[]) = 0 OR g.integration_ids && @integration_ids::bigint[])
  AND (cardinality(@severities::text[]) = 0 OR g.severity_level = ANY(@severities::text[]))
  AND (sqlc.narg('urgent')::boolean IS NULL
       OR (g.severity_level = 'critical') = sqlc.narg('urgent')::boolean)
  AND (sqlc.narg('resolved_by')::text IS NULL OR g.resolved_by_kind = sqlc.narg('resolved_by')::text)
  AND (sqlc.narg('resolve_reason')::text IS NULL OR g.resolve_reason = sqlc.narg('resolve_reason')::text)
  AND (sqlc.narg('reopened')::boolean IS NULL OR (g.reopen_count > 0) = sqlc.narg('reopened')::boolean)
  AND (NOT @owner_set::boolean OR g.owner_user_id IS NOT DISTINCT FROM sqlc.narg('owner_id')::bigint)
  AND (sqlc.narg('assignee')::bigint IS NULL
       OR (g.status = 'firing'
           AND EXISTS (SELECT 1
                       FROM alert_group_assignees ga
                       WHERE ga.org_id = g.org_id AND ga.user_id = sqlc.narg('assignee')::bigint
                         AND ga.alert_group_id = g.id)))
  AND (NOT @team_set::boolean
       OR EXISTS (SELECT 1
                  FROM alert_group_teams gt
                  WHERE gt.org_id = g.org_id AND gt.alert_group_id = g.id AND gt.team_id = ANY(@team_ids::bigint[])))
  AND (sqlc.narg('snoozed_no_end')::boolean IS NULL
       OR (g.status = 'snoozed' AND g.snooze_no_end) = sqlc.narg('snoozed_no_end')::boolean)
  AND (sqlc.narg('delivery_problem')::boolean IS NULL
       OR dp.delivery_problem = sqlc.narg('delivery_problem')::boolean)
  AND (sqlc.narg('unclaimed')::boolean IS NULL OR g.unclaimed = sqlc.narg('unclaimed')::boolean)
  AND (sqlc.narg('kept_back')::boolean IS NULL OR g.kept_back = sqlc.narg('kept_back')::boolean)
  AND (sqlc.narg('attached')::boolean IS NULL OR (g.attached_to_id IS NOT NULL) = sqlc.narg('attached')::boolean)
  AND (sqlc.narg('attached_to')::bigint IS NULL OR g.attached_to_id = sqlc.narg('attached_to')::bigint)
  AND (sqlc.narg('contains')::jsonb IS NULL OR g.common_labels @> sqlc.narg('contains')::jsonb)
  AND (sqlc.narg('pattern')::text IS NULL OR g.title ILIKE sqlc.narg('pattern')::text
       OR g.summary ILIKE sqlc.narg('pattern')::text)
  AND (sqlc.narg('after_at')::timestamptz IS NULL
       OR (g.created_at, g.id) < (sqlc.narg('after_at')::timestamptz, sqlc.narg('after_id')::bigint))
ORDER BY g.created_at DESC, g.id DESC
LIMIT @lim;

-- ListGroupsStartedAsc reads a batch of the Alert Group list, oldest start first, after the cursor when given.
-- name: ListGroupsStartedAsc :many
SELECT g.id, g.public_id, g.number, g.title, g.summary, g.status, g.severity_level,
       (g.severity_level = 'critical')::boolean AS urgent, g.common_labels,
       g.integration_ids, g.reopen_count, g.firing_alert_count, g.resolved_alert_count, g.resolved_at,
       g.resolved_by_kind, g.resolved_by_user_id, g.resolved_by_service_account_id, g.resolve_reason,
       g.resolve_reason_text, g.created_at, g.last_changed_at, r.public_id AS route_public_id, r.name AS route_name,
       g.owner_user_id, g.snooze_until, g.snoozed_by_user_id, g.snoozed_by_service_account_id,
       coalesce(nw.public_id, '')::text AS newer_public_id, coalesce(nw.number, 0)::bigint AS newer_number,
       (r.deleted_at IS NOT NULL)::boolean AS route_deleted, dp.delivery_problem::boolean AS delivery_problem,
       g.unclaimed, g.kept_back, coalesce(nn.kind, '')::text AS next_notice_kind,
       coalesce(nn.deadline, '0001-01-01 00:00:00+00')::timestamptz AS next_notice_at,
       (g.status = 'acknowledged' AND g.reminders_sent > 0
        AND (g.owner_answered_at IS NULL OR g.owner_answered_at < g.last_reminder_at))::boolean AS reminder_pending,
       g.attached_to_id, g.resolved_with_id,
       (SELECT count(*) FROM alert_groups a
        WHERE a.org_id = g.org_id AND a.attached_to_id = g.id)::bigint AS attached_count
FROM alert_groups g
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
LEFT JOIN LATERAL (SELECT n.public_id, n.number
                   FROM alert_groups n
                   WHERE g.resolved_by_kind = 'user' AND g.moved_from_route_id IS NULL AND n.org_id = g.org_id
                     AND n.route_id = g.route_id AND n.group_key_sha256 = g.group_key_sha256
                     AND n.status <> 'resolved' AND n.moved_from_route_id IS NULL
                   LIMIT 1) nw ON true
JOIN LATERAL (SELECT EXISTS (SELECT 1
                             FROM deliveries d
                             JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
                             WHERE d.org_id = g.org_id AND d.alert_group_id = g.id
                               AND (d.state IN ('not_delivered', 'deleted_in_messenger')
                                    OR (d.state = 'pending' AND ds.health = 'broken')
                                    OR d.thread_state = 'unattached')) AS delivery_problem) dp ON true
LEFT JOIN LATERAL (SELECT t.kind, t.deadline
                   FROM timers t
                   WHERE t.org_id = g.org_id AND t.alert_group_id = g.id AND t.kind IN ('ack_timeout', 'reminder')
                   ORDER BY t.deadline
                   LIMIT 1) nn ON true
WHERE g.org_id = @org_id AND g.status = ANY(@statuses::text[])
  AND (sqlc.narg('number')::bigint IS NULL OR g.number = sqlc.narg('number')::bigint)
  AND (sqlc.narg('number')::bigint IS NOT NULL
       OR (g.created_at < @range_to::timestamptz
           AND (g.status <> 'resolved' OR (g.status = 'resolved' AND g.resolved_at >= @range_from::timestamptz))))
  AND (cardinality(@route_ids::bigint[]) = 0 OR g.route_id = ANY(@route_ids::bigint[]))
  AND (cardinality(@integration_ids::bigint[]) = 0 OR g.integration_ids && @integration_ids::bigint[])
  AND (cardinality(@severities::text[]) = 0 OR g.severity_level = ANY(@severities::text[]))
  AND (sqlc.narg('urgent')::boolean IS NULL
       OR (g.severity_level = 'critical') = sqlc.narg('urgent')::boolean)
  AND (sqlc.narg('resolved_by')::text IS NULL OR g.resolved_by_kind = sqlc.narg('resolved_by')::text)
  AND (sqlc.narg('resolve_reason')::text IS NULL OR g.resolve_reason = sqlc.narg('resolve_reason')::text)
  AND (sqlc.narg('reopened')::boolean IS NULL OR (g.reopen_count > 0) = sqlc.narg('reopened')::boolean)
  AND (NOT @owner_set::boolean OR g.owner_user_id IS NOT DISTINCT FROM sqlc.narg('owner_id')::bigint)
  AND (sqlc.narg('assignee')::bigint IS NULL
       OR (g.status = 'firing'
           AND EXISTS (SELECT 1
                       FROM alert_group_assignees ga
                       WHERE ga.org_id = g.org_id AND ga.user_id = sqlc.narg('assignee')::bigint
                         AND ga.alert_group_id = g.id)))
  AND (NOT @team_set::boolean
       OR EXISTS (SELECT 1
                  FROM alert_group_teams gt
                  WHERE gt.org_id = g.org_id AND gt.alert_group_id = g.id AND gt.team_id = ANY(@team_ids::bigint[])))
  AND (sqlc.narg('snoozed_no_end')::boolean IS NULL
       OR (g.status = 'snoozed' AND g.snooze_no_end) = sqlc.narg('snoozed_no_end')::boolean)
  AND (sqlc.narg('delivery_problem')::boolean IS NULL
       OR dp.delivery_problem = sqlc.narg('delivery_problem')::boolean)
  AND (sqlc.narg('unclaimed')::boolean IS NULL OR g.unclaimed = sqlc.narg('unclaimed')::boolean)
  AND (sqlc.narg('kept_back')::boolean IS NULL OR g.kept_back = sqlc.narg('kept_back')::boolean)
  AND (sqlc.narg('attached')::boolean IS NULL OR (g.attached_to_id IS NOT NULL) = sqlc.narg('attached')::boolean)
  AND (sqlc.narg('attached_to')::bigint IS NULL OR g.attached_to_id = sqlc.narg('attached_to')::bigint)
  AND (sqlc.narg('contains')::jsonb IS NULL OR g.common_labels @> sqlc.narg('contains')::jsonb)
  AND (sqlc.narg('pattern')::text IS NULL OR g.title ILIKE sqlc.narg('pattern')::text
       OR g.summary ILIKE sqlc.narg('pattern')::text)
  AND (sqlc.narg('after_at')::timestamptz IS NULL
       OR (g.created_at, g.id) > (sqlc.narg('after_at')::timestamptz, sqlc.narg('after_id')::bigint))
ORDER BY g.created_at, g.id
LIMIT @lim;

-- ListGroupsChangedDesc reads a batch of the Alert Group list, latest change first, after the cursor when given.
-- name: ListGroupsChangedDesc :many
SELECT g.id, g.public_id, g.number, g.title, g.summary, g.status, g.severity_level,
       (g.severity_level = 'critical')::boolean AS urgent, g.common_labels,
       g.integration_ids, g.reopen_count, g.firing_alert_count, g.resolved_alert_count, g.resolved_at,
       g.resolved_by_kind, g.resolved_by_user_id, g.resolved_by_service_account_id, g.resolve_reason,
       g.resolve_reason_text, g.created_at, g.last_changed_at, r.public_id AS route_public_id, r.name AS route_name,
       g.owner_user_id, g.snooze_until, g.snoozed_by_user_id, g.snoozed_by_service_account_id,
       coalesce(nw.public_id, '')::text AS newer_public_id, coalesce(nw.number, 0)::bigint AS newer_number,
       (r.deleted_at IS NOT NULL)::boolean AS route_deleted, dp.delivery_problem::boolean AS delivery_problem,
       g.unclaimed, g.kept_back, coalesce(nn.kind, '')::text AS next_notice_kind,
       coalesce(nn.deadline, '0001-01-01 00:00:00+00')::timestamptz AS next_notice_at,
       (g.status = 'acknowledged' AND g.reminders_sent > 0
        AND (g.owner_answered_at IS NULL OR g.owner_answered_at < g.last_reminder_at))::boolean AS reminder_pending,
       g.attached_to_id, g.resolved_with_id,
       (SELECT count(*) FROM alert_groups a
        WHERE a.org_id = g.org_id AND a.attached_to_id = g.id)::bigint AS attached_count
FROM alert_groups g
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
LEFT JOIN LATERAL (SELECT n.public_id, n.number
                   FROM alert_groups n
                   WHERE g.resolved_by_kind = 'user' AND g.moved_from_route_id IS NULL AND n.org_id = g.org_id
                     AND n.route_id = g.route_id AND n.group_key_sha256 = g.group_key_sha256
                     AND n.status <> 'resolved' AND n.moved_from_route_id IS NULL
                   LIMIT 1) nw ON true
JOIN LATERAL (SELECT EXISTS (SELECT 1
                             FROM deliveries d
                             JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
                             WHERE d.org_id = g.org_id AND d.alert_group_id = g.id
                               AND (d.state IN ('not_delivered', 'deleted_in_messenger')
                                    OR (d.state = 'pending' AND ds.health = 'broken')
                                    OR d.thread_state = 'unattached')) AS delivery_problem) dp ON true
LEFT JOIN LATERAL (SELECT t.kind, t.deadline
                   FROM timers t
                   WHERE t.org_id = g.org_id AND t.alert_group_id = g.id AND t.kind IN ('ack_timeout', 'reminder')
                   ORDER BY t.deadline
                   LIMIT 1) nn ON true
WHERE g.org_id = @org_id AND g.status = ANY(@statuses::text[])
  AND (sqlc.narg('number')::bigint IS NULL OR g.number = sqlc.narg('number')::bigint)
  AND (sqlc.narg('number')::bigint IS NOT NULL
       OR (g.created_at < @range_to::timestamptz
           AND (g.status <> 'resolved' OR (g.status = 'resolved' AND g.resolved_at >= @range_from::timestamptz))))
  AND (cardinality(@route_ids::bigint[]) = 0 OR g.route_id = ANY(@route_ids::bigint[]))
  AND (cardinality(@integration_ids::bigint[]) = 0 OR g.integration_ids && @integration_ids::bigint[])
  AND (cardinality(@severities::text[]) = 0 OR g.severity_level = ANY(@severities::text[]))
  AND (sqlc.narg('urgent')::boolean IS NULL
       OR (g.severity_level = 'critical') = sqlc.narg('urgent')::boolean)
  AND (sqlc.narg('resolved_by')::text IS NULL OR g.resolved_by_kind = sqlc.narg('resolved_by')::text)
  AND (sqlc.narg('resolve_reason')::text IS NULL OR g.resolve_reason = sqlc.narg('resolve_reason')::text)
  AND (sqlc.narg('reopened')::boolean IS NULL OR (g.reopen_count > 0) = sqlc.narg('reopened')::boolean)
  AND (NOT @owner_set::boolean OR g.owner_user_id IS NOT DISTINCT FROM sqlc.narg('owner_id')::bigint)
  AND (sqlc.narg('assignee')::bigint IS NULL
       OR (g.status = 'firing'
           AND EXISTS (SELECT 1
                       FROM alert_group_assignees ga
                       WHERE ga.org_id = g.org_id AND ga.user_id = sqlc.narg('assignee')::bigint
                         AND ga.alert_group_id = g.id)))
  AND (NOT @team_set::boolean
       OR EXISTS (SELECT 1
                  FROM alert_group_teams gt
                  WHERE gt.org_id = g.org_id AND gt.alert_group_id = g.id AND gt.team_id = ANY(@team_ids::bigint[])))
  AND (sqlc.narg('snoozed_no_end')::boolean IS NULL
       OR (g.status = 'snoozed' AND g.snooze_no_end) = sqlc.narg('snoozed_no_end')::boolean)
  AND (sqlc.narg('delivery_problem')::boolean IS NULL
       OR dp.delivery_problem = sqlc.narg('delivery_problem')::boolean)
  AND (sqlc.narg('unclaimed')::boolean IS NULL OR g.unclaimed = sqlc.narg('unclaimed')::boolean)
  AND (sqlc.narg('kept_back')::boolean IS NULL OR g.kept_back = sqlc.narg('kept_back')::boolean)
  AND (sqlc.narg('attached')::boolean IS NULL OR (g.attached_to_id IS NOT NULL) = sqlc.narg('attached')::boolean)
  AND (sqlc.narg('attached_to')::bigint IS NULL OR g.attached_to_id = sqlc.narg('attached_to')::bigint)
  AND (sqlc.narg('contains')::jsonb IS NULL OR g.common_labels @> sqlc.narg('contains')::jsonb)
  AND (sqlc.narg('pattern')::text IS NULL OR g.title ILIKE sqlc.narg('pattern')::text
       OR g.summary ILIKE sqlc.narg('pattern')::text)
  AND (sqlc.narg('after_at')::timestamptz IS NULL
       OR (g.last_changed_at, g.id) < (sqlc.narg('after_at')::timestamptz, sqlc.narg('after_id')::bigint))
ORDER BY g.last_changed_at DESC, g.id DESC
LIMIT @lim;

-- ListGroupsChangedAsc reads a batch of the Alert Group list, earliest change first, after the cursor when given.
-- name: ListGroupsChangedAsc :many
SELECT g.id, g.public_id, g.number, g.title, g.summary, g.status, g.severity_level,
       (g.severity_level = 'critical')::boolean AS urgent, g.common_labels,
       g.integration_ids, g.reopen_count, g.firing_alert_count, g.resolved_alert_count, g.resolved_at,
       g.resolved_by_kind, g.resolved_by_user_id, g.resolved_by_service_account_id, g.resolve_reason,
       g.resolve_reason_text, g.created_at, g.last_changed_at, r.public_id AS route_public_id, r.name AS route_name,
       g.owner_user_id, g.snooze_until, g.snoozed_by_user_id, g.snoozed_by_service_account_id,
       coalesce(nw.public_id, '')::text AS newer_public_id, coalesce(nw.number, 0)::bigint AS newer_number,
       (r.deleted_at IS NOT NULL)::boolean AS route_deleted, dp.delivery_problem::boolean AS delivery_problem,
       g.unclaimed, g.kept_back, coalesce(nn.kind, '')::text AS next_notice_kind,
       coalesce(nn.deadline, '0001-01-01 00:00:00+00')::timestamptz AS next_notice_at,
       (g.status = 'acknowledged' AND g.reminders_sent > 0
        AND (g.owner_answered_at IS NULL OR g.owner_answered_at < g.last_reminder_at))::boolean AS reminder_pending,
       g.attached_to_id, g.resolved_with_id,
       (SELECT count(*) FROM alert_groups a
        WHERE a.org_id = g.org_id AND a.attached_to_id = g.id)::bigint AS attached_count
FROM alert_groups g
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
LEFT JOIN LATERAL (SELECT n.public_id, n.number
                   FROM alert_groups n
                   WHERE g.resolved_by_kind = 'user' AND g.moved_from_route_id IS NULL AND n.org_id = g.org_id
                     AND n.route_id = g.route_id AND n.group_key_sha256 = g.group_key_sha256
                     AND n.status <> 'resolved' AND n.moved_from_route_id IS NULL
                   LIMIT 1) nw ON true
JOIN LATERAL (SELECT EXISTS (SELECT 1
                             FROM deliveries d
                             JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
                             WHERE d.org_id = g.org_id AND d.alert_group_id = g.id
                               AND (d.state IN ('not_delivered', 'deleted_in_messenger')
                                    OR (d.state = 'pending' AND ds.health = 'broken')
                                    OR d.thread_state = 'unattached')) AS delivery_problem) dp ON true
LEFT JOIN LATERAL (SELECT t.kind, t.deadline
                   FROM timers t
                   WHERE t.org_id = g.org_id AND t.alert_group_id = g.id AND t.kind IN ('ack_timeout', 'reminder')
                   ORDER BY t.deadline
                   LIMIT 1) nn ON true
WHERE g.org_id = @org_id AND g.status = ANY(@statuses::text[])
  AND (sqlc.narg('number')::bigint IS NULL OR g.number = sqlc.narg('number')::bigint)
  AND (sqlc.narg('number')::bigint IS NOT NULL
       OR (g.created_at < @range_to::timestamptz
           AND (g.status <> 'resolved' OR (g.status = 'resolved' AND g.resolved_at >= @range_from::timestamptz))))
  AND (cardinality(@route_ids::bigint[]) = 0 OR g.route_id = ANY(@route_ids::bigint[]))
  AND (cardinality(@integration_ids::bigint[]) = 0 OR g.integration_ids && @integration_ids::bigint[])
  AND (cardinality(@severities::text[]) = 0 OR g.severity_level = ANY(@severities::text[]))
  AND (sqlc.narg('urgent')::boolean IS NULL
       OR (g.severity_level = 'critical') = sqlc.narg('urgent')::boolean)
  AND (sqlc.narg('resolved_by')::text IS NULL OR g.resolved_by_kind = sqlc.narg('resolved_by')::text)
  AND (sqlc.narg('resolve_reason')::text IS NULL OR g.resolve_reason = sqlc.narg('resolve_reason')::text)
  AND (sqlc.narg('reopened')::boolean IS NULL OR (g.reopen_count > 0) = sqlc.narg('reopened')::boolean)
  AND (NOT @owner_set::boolean OR g.owner_user_id IS NOT DISTINCT FROM sqlc.narg('owner_id')::bigint)
  AND (sqlc.narg('assignee')::bigint IS NULL
       OR (g.status = 'firing'
           AND EXISTS (SELECT 1
                       FROM alert_group_assignees ga
                       WHERE ga.org_id = g.org_id AND ga.user_id = sqlc.narg('assignee')::bigint
                         AND ga.alert_group_id = g.id)))
  AND (NOT @team_set::boolean
       OR EXISTS (SELECT 1
                  FROM alert_group_teams gt
                  WHERE gt.org_id = g.org_id AND gt.alert_group_id = g.id AND gt.team_id = ANY(@team_ids::bigint[])))
  AND (sqlc.narg('snoozed_no_end')::boolean IS NULL
       OR (g.status = 'snoozed' AND g.snooze_no_end) = sqlc.narg('snoozed_no_end')::boolean)
  AND (sqlc.narg('delivery_problem')::boolean IS NULL
       OR dp.delivery_problem = sqlc.narg('delivery_problem')::boolean)
  AND (sqlc.narg('unclaimed')::boolean IS NULL OR g.unclaimed = sqlc.narg('unclaimed')::boolean)
  AND (sqlc.narg('kept_back')::boolean IS NULL OR g.kept_back = sqlc.narg('kept_back')::boolean)
  AND (sqlc.narg('attached')::boolean IS NULL OR (g.attached_to_id IS NOT NULL) = sqlc.narg('attached')::boolean)
  AND (sqlc.narg('attached_to')::bigint IS NULL OR g.attached_to_id = sqlc.narg('attached_to')::bigint)
  AND (sqlc.narg('contains')::jsonb IS NULL OR g.common_labels @> sqlc.narg('contains')::jsonb)
  AND (sqlc.narg('pattern')::text IS NULL OR g.title ILIKE sqlc.narg('pattern')::text
       OR g.summary ILIKE sqlc.narg('pattern')::text)
  AND (sqlc.narg('after_at')::timestamptz IS NULL
       OR (g.last_changed_at, g.id) > (sqlc.narg('after_at')::timestamptz, sqlc.narg('after_id')::bigint))
ORDER BY g.last_changed_at, g.id
LIMIT @lim;

-- CountGroups counts the Alert Groups of the list's filters per status, without the status and the cursor; with
-- @with_labels it groups them by common_labels too, for the Matchers that Go applies.
-- name: CountGroups :many
SELECT g.status, (CASE WHEN @with_labels::boolean THEN g.common_labels END)::jsonb AS common_labels,
       count(*)::bigint AS count
FROM alert_groups g
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
JOIN LATERAL (SELECT EXISTS (SELECT 1
                             FROM deliveries d
                             JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
                             WHERE d.org_id = g.org_id AND d.alert_group_id = g.id
                               AND (d.state IN ('not_delivered', 'deleted_in_messenger')
                                    OR (d.state = 'pending' AND ds.health = 'broken')
                                    OR d.thread_state = 'unattached')) AS delivery_problem) dp ON true
WHERE g.org_id = @org_id
  AND (sqlc.narg('number')::bigint IS NULL OR g.number = sqlc.narg('number')::bigint)
  AND (sqlc.narg('number')::bigint IS NOT NULL
       OR (g.created_at < @range_to::timestamptz
           AND (g.status <> 'resolved' OR (g.status = 'resolved' AND g.resolved_at >= @range_from::timestamptz))))
  AND (cardinality(@route_ids::bigint[]) = 0 OR g.route_id = ANY(@route_ids::bigint[]))
  AND (cardinality(@integration_ids::bigint[]) = 0 OR g.integration_ids && @integration_ids::bigint[])
  AND (cardinality(@severities::text[]) = 0 OR g.severity_level = ANY(@severities::text[]))
  AND (sqlc.narg('urgent')::boolean IS NULL
       OR (g.severity_level = 'critical') = sqlc.narg('urgent')::boolean)
  AND (sqlc.narg('resolved_by')::text IS NULL OR g.resolved_by_kind = sqlc.narg('resolved_by')::text)
  AND (sqlc.narg('resolve_reason')::text IS NULL OR g.resolve_reason = sqlc.narg('resolve_reason')::text)
  AND (sqlc.narg('reopened')::boolean IS NULL OR (g.reopen_count > 0) = sqlc.narg('reopened')::boolean)
  AND (NOT @owner_set::boolean OR g.owner_user_id IS NOT DISTINCT FROM sqlc.narg('owner_id')::bigint)
  AND (sqlc.narg('assignee')::bigint IS NULL
       OR (g.status = 'firing'
           AND EXISTS (SELECT 1
                       FROM alert_group_assignees ga
                       WHERE ga.org_id = g.org_id AND ga.user_id = sqlc.narg('assignee')::bigint
                         AND ga.alert_group_id = g.id)))
  AND (NOT @team_set::boolean
       OR EXISTS (SELECT 1
                  FROM alert_group_teams gt
                  WHERE gt.org_id = g.org_id AND gt.alert_group_id = g.id AND gt.team_id = ANY(@team_ids::bigint[])))
  AND (sqlc.narg('snoozed_no_end')::boolean IS NULL
       OR (g.status = 'snoozed' AND g.snooze_no_end) = sqlc.narg('snoozed_no_end')::boolean)
  AND (sqlc.narg('delivery_problem')::boolean IS NULL
       OR dp.delivery_problem = sqlc.narg('delivery_problem')::boolean)
  AND (sqlc.narg('unclaimed')::boolean IS NULL OR g.unclaimed = sqlc.narg('unclaimed')::boolean)
  AND (sqlc.narg('kept_back')::boolean IS NULL OR g.kept_back = sqlc.narg('kept_back')::boolean)
  AND (sqlc.narg('attached')::boolean IS NULL OR (g.attached_to_id IS NOT NULL) = sqlc.narg('attached')::boolean)
  AND (sqlc.narg('attached_to')::bigint IS NULL OR g.attached_to_id = sqlc.narg('attached_to')::bigint)
  AND (sqlc.narg('contains')::jsonb IS NULL OR g.common_labels @> sqlc.narg('contains')::jsonb)
  AND (sqlc.narg('pattern')::text IS NULL OR g.title ILIKE sqlc.narg('pattern')::text
       OR g.summary ILIKE sqlc.narg('pattern')::text)
GROUP BY g.status, (CASE WHEN @with_labels::boolean THEN g.common_labels END);

-- GetListSettings reads what the list, the reads of one Alert Group and the Snooze presets need of the Organization:
-- retention.alert_details, organization.time_zone, organization.workday_start and organization.week_start.
-- name: GetListSettings :one
SELECT retention_alert_details_days, time_zone, workday_start, week_start
FROM organizations
WHERE id = @org_id;

-- GetUserTimeZone reads the profile time zone of a User, in which the Snooze presets of that User's Commands end; empty
-- while the profile follows the browser.
-- name: GetUserTimeZone :one
SELECT coalesce(time_zone, '')::text AS time_zone
FROM users
WHERE org_id = @org_id AND id = @id;

-- ListRoutesByPublicID names Routes, deleted ones included, by public_id: the Route filter of the list and of the
-- statistics.
-- name: ListRoutesByPublicID :many
SELECT id, public_id, name
FROM routes
WHERE org_id = @org_id AND public_id = ANY(@public_ids::text[]);

-- ListUsersByPublicID names Users, deleted ones included, by public_id: the Owner filter of the list.
-- name: ListUsersByPublicID :many
SELECT id, public_id, name
FROM users
WHERE org_id = @org_id AND public_id = ANY(@public_ids::text[]);

-- ListIntegrationsByPublicID names Integrations, deleted ones included, by public_id.
-- name: ListIntegrationsByPublicID :many
SELECT id, public_id, name
FROM integrations
WHERE org_id = @org_id AND public_id = ANY(@public_ids::text[]);

-- GetGroupKey reads the Route and the Group key of an Alert Group, for its related Alert Groups.
-- name: GetGroupKey :one
SELECT id, route_id, group_key_sha256
FROM alert_groups
WHERE org_id = @org_id AND public_id = @public_id;

-- ListRelatedGroups lists the other Alert Groups of a Route with the same Group key values, newest first, after the
-- cursor when given (C-09.FR-20; alert_groups_related_idx).
-- name: ListRelatedGroups :many
SELECT g.id, g.public_id, g.number, g.status, g.created_at, g.resolved_at, g.resolved_by_kind, g.resolved_by_user_id,
       g.resolved_by_service_account_id, g.resolve_reason, g.resolve_reason_text
FROM alert_groups g
WHERE g.org_id = @org_id AND g.route_id = @route_id AND g.group_key_sha256 = @group_key_sha256 AND g.id <> @id
  AND (sqlc.narg('after_at')::timestamptz IS NULL
       OR (g.created_at, g.id) < (sqlc.narg('after_at')::timestamptz, sqlc.narg('after_id')::bigint))
ORDER BY g.created_at DESC, g.id DESC
LIMIT @lim;

-- The statistics (C-09.FR-15, FR-28 to FR-30) aggregate the summary rows that started in [@range_from, @range_to) and
-- match the filters, which the list resolves the same way: the Routes @route_ids, the Integrations @integration_ids
-- (an overlap), the Severity levels @severities, @urgent, @reopened, with @team_set the Teams @team_ids, the = Matchers
-- @contains, the User of the first acknowledgement @first_acknowledged_by, and with @ids_set only the Alert Groups @ids
-- that passed the Matchers Go applies. Every read of the statistics leaves out an Alert Group resolved by following its
-- main Alert Group's resolve (resolved_with_id set, C-37.FR-14): its main Alert Group stands for the problem and is
-- counted; one detached or resolved on its own counts as any other. Every aggregation starts from the period on
-- alert_groups_started_idx, the condition on resolved_with_id a filter of the rows it reads. Per
-- subject, and per subject and day of start in the time zone @time_zone: the critical ones apart, by the rule of the
-- Urgent filter (C-26.FR-8); time to resolve counts the resolved ones, time to acknowledge those acknowledged at least
-- once; both are seconds, their median and 95th percentile interpolated, and 0 when their count is 0.

-- RouteStatistics aggregates the Alert Groups per Route.
-- name: RouteStatistics :many
SELECT s.subject_id, s.day, (GROUPING(s.day) = 1)::boolean AS total, count(*)::bigint AS alert_group_count,
       count(*) FILTER (WHERE s.critical)::bigint AS critical_count, count(s.resolve)::bigint AS resolve_count,
       coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY s.resolve), 0)::float8 AS resolve_median,
       coalesce(percentile_cont(0.95) WITHIN GROUP (ORDER BY s.resolve), 0)::float8 AS resolve_p95,
       count(s.ack)::bigint AS ack_count,
       coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY s.ack), 0)::float8 AS ack_median,
       coalesce(percentile_cont(0.95) WITHIN GROUP (ORDER BY s.ack), 0)::float8 AS ack_p95
FROM (SELECT g.route_id AS subject_id, (g.created_at AT TIME ZONE @time_zone::text)::date AS day,
             g.severity_level = 'critical' AS critical,
             extract(epoch FROM g.resolved_at - g.created_at)::float8 AS resolve,
             extract(epoch FROM g.first_acknowledged_at - g.created_at)::float8 AS ack
      FROM alert_groups g
      WHERE g.org_id = @org_id AND g.created_at >= @range_from::timestamptz AND g.created_at < @range_to::timestamptz
        AND g.resolved_with_id IS NULL
        AND (cardinality(@route_ids::bigint[]) = 0 OR g.route_id = ANY(@route_ids::bigint[]))
        AND (cardinality(@integration_ids::bigint[]) = 0 OR g.integration_ids && @integration_ids::bigint[])
        AND (cardinality(@severities::text[]) = 0 OR g.severity_level = ANY(@severities::text[]))
        AND (sqlc.narg('urgent')::boolean IS NULL
             OR (g.severity_level = 'critical') = sqlc.narg('urgent')::boolean)
        AND (sqlc.narg('reopened')::boolean IS NULL OR (g.reopen_count > 0) = sqlc.narg('reopened')::boolean)
        AND (NOT @team_set::boolean
             OR EXISTS (SELECT 1
                        FROM alert_group_teams gt
                        WHERE gt.org_id = g.org_id AND gt.alert_group_id = g.id
                          AND gt.team_id = ANY(@team_ids::bigint[])))
        AND (sqlc.narg('contains')::jsonb IS NULL OR g.common_labels @> sqlc.narg('contains')::jsonb)
        AND (sqlc.narg('first_acknowledged_by')::bigint IS NULL
             OR g.first_acknowledged_by_user_id = sqlc.narg('first_acknowledged_by')::bigint)
        AND (NOT @ids_set::boolean OR g.id = ANY(@ids::bigint[]))) AS s
GROUP BY GROUPING SETS ((s.subject_id), (s.subject_id, s.day))
ORDER BY s.subject_id, s.day NULLS FIRST;

-- IntegrationStatistics aggregates the Alert Groups per Integration — one with Alerts from several counts for each —
-- only the Integrations @integration_ids when set.
-- name: IntegrationStatistics :many
SELECT s.subject_id, s.day, (GROUPING(s.day) = 1)::boolean AS total, count(*)::bigint AS alert_group_count,
       count(*) FILTER (WHERE s.critical)::bigint AS critical_count, count(s.resolve)::bigint AS resolve_count,
       coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY s.resolve), 0)::float8 AS resolve_median,
       coalesce(percentile_cont(0.95) WITHIN GROUP (ORDER BY s.resolve), 0)::float8 AS resolve_p95,
       count(s.ack)::bigint AS ack_count,
       coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY s.ack), 0)::float8 AS ack_median,
       coalesce(percentile_cont(0.95) WITHIN GROUP (ORDER BY s.ack), 0)::float8 AS ack_p95
FROM (SELECT i.integration_id::bigint AS subject_id, (g.created_at AT TIME ZONE @time_zone::text)::date AS day,
             g.severity_level = 'critical' AS critical,
             extract(epoch FROM g.resolved_at - g.created_at)::float8 AS resolve,
             extract(epoch FROM g.first_acknowledged_at - g.created_at)::float8 AS ack
      FROM alert_groups g
      CROSS JOIN LATERAL unnest(g.integration_ids) AS i(integration_id)
      WHERE g.org_id = @org_id AND g.created_at >= @range_from::timestamptz AND g.created_at < @range_to::timestamptz
        AND g.resolved_with_id IS NULL
        AND (cardinality(@route_ids::bigint[]) = 0 OR g.route_id = ANY(@route_ids::bigint[]))
        AND (cardinality(@integration_ids::bigint[]) = 0 OR g.integration_ids && @integration_ids::bigint[])
        AND (cardinality(@severities::text[]) = 0 OR g.severity_level = ANY(@severities::text[]))
        AND (sqlc.narg('urgent')::boolean IS NULL
             OR (g.severity_level = 'critical') = sqlc.narg('urgent')::boolean)
        AND (sqlc.narg('reopened')::boolean IS NULL OR (g.reopen_count > 0) = sqlc.narg('reopened')::boolean)
        AND (NOT @team_set::boolean
             OR EXISTS (SELECT 1
                        FROM alert_group_teams gt
                        WHERE gt.org_id = g.org_id AND gt.alert_group_id = g.id
                          AND gt.team_id = ANY(@team_ids::bigint[])))
        AND (sqlc.narg('contains')::jsonb IS NULL OR g.common_labels @> sqlc.narg('contains')::jsonb)
        AND (sqlc.narg('first_acknowledged_by')::bigint IS NULL
             OR g.first_acknowledged_by_user_id = sqlc.narg('first_acknowledged_by')::bigint)
        AND (NOT @ids_set::boolean OR g.id = ANY(@ids::bigint[]))
        AND (cardinality(@integration_ids::bigint[]) = 0 OR i.integration_id = ANY(@integration_ids::bigint[]))) AS s
GROUP BY GROUPING SETS ((s.subject_id), (s.subject_id, s.day))
ORDER BY s.subject_id, s.day NULLS FIRST;

-- TeamStatistics aggregates the Alert Groups per Team of alert_group_teams — one with several Teams counts for each,
-- one without a Team for none — only the Teams @team_ids with @team_set.
-- name: TeamStatistics :many
SELECT s.subject_id, s.day, (GROUPING(s.day) = 1)::boolean AS total, count(*)::bigint AS alert_group_count,
       count(*) FILTER (WHERE s.critical)::bigint AS critical_count, count(s.resolve)::bigint AS resolve_count,
       coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY s.resolve), 0)::float8 AS resolve_median,
       coalesce(percentile_cont(0.95) WITHIN GROUP (ORDER BY s.resolve), 0)::float8 AS resolve_p95,
       count(s.ack)::bigint AS ack_count,
       coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY s.ack), 0)::float8 AS ack_median,
       coalesce(percentile_cont(0.95) WITHIN GROUP (ORDER BY s.ack), 0)::float8 AS ack_p95
FROM (SELECT t.team_id AS subject_id, (g.created_at AT TIME ZONE @time_zone::text)::date AS day,
             g.severity_level = 'critical' AS critical,
             extract(epoch FROM g.resolved_at - g.created_at)::float8 AS resolve,
             extract(epoch FROM g.first_acknowledged_at - g.created_at)::float8 AS ack
      FROM alert_groups g
      JOIN alert_group_teams t ON t.org_id = g.org_id AND t.alert_group_id = g.id
      WHERE g.org_id = @org_id AND g.created_at >= @range_from::timestamptz AND g.created_at < @range_to::timestamptz
        AND g.resolved_with_id IS NULL
        AND (cardinality(@route_ids::bigint[]) = 0 OR g.route_id = ANY(@route_ids::bigint[]))
        AND (cardinality(@integration_ids::bigint[]) = 0 OR g.integration_ids && @integration_ids::bigint[])
        AND (cardinality(@severities::text[]) = 0 OR g.severity_level = ANY(@severities::text[]))
        AND (sqlc.narg('urgent')::boolean IS NULL
             OR (g.severity_level = 'critical') = sqlc.narg('urgent')::boolean)
        AND (sqlc.narg('reopened')::boolean IS NULL OR (g.reopen_count > 0) = sqlc.narg('reopened')::boolean)
        AND (NOT @team_set::boolean
             OR EXISTS (SELECT 1
                        FROM alert_group_teams gt
                        WHERE gt.org_id = g.org_id AND gt.alert_group_id = g.id
                          AND gt.team_id = ANY(@team_ids::bigint[])))
        AND (sqlc.narg('contains')::jsonb IS NULL OR g.common_labels @> sqlc.narg('contains')::jsonb)
        AND (sqlc.narg('first_acknowledged_by')::bigint IS NULL
             OR g.first_acknowledged_by_user_id = sqlc.narg('first_acknowledged_by')::bigint)
        AND (NOT @ids_set::boolean OR g.id = ANY(@ids::bigint[]))
        AND (NOT @team_set::boolean OR t.team_id = ANY(@team_ids::bigint[]))) AS s
GROUP BY GROUPING SETS ((s.subject_id), (s.subject_id, s.day))
ORDER BY s.subject_id, s.day NULLS FIRST;

-- AllStatistics aggregates the Alert Groups of the whole selection (C-40.FR-4, FR-5): in total, and per day of start
-- in the time zone, or with @hourly per hour of start in it, hour as its start in UTC.
-- name: AllStatistics :many
SELECT s.day, s.hour, (GROUPING(s.day) = 1)::boolean AS total, count(*)::bigint AS alert_group_count,
       count(*) FILTER (WHERE s.critical)::bigint AS critical_count, count(s.resolve)::bigint AS resolve_count,
       coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY s.resolve), 0)::float8 AS resolve_median,
       coalesce(percentile_cont(0.95) WITHIN GROUP (ORDER BY s.resolve), 0)::float8 AS resolve_p95,
       count(s.ack)::bigint AS ack_count,
       coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY s.ack), 0)::float8 AS ack_median,
       coalesce(percentile_cont(0.95) WITHIN GROUP (ORDER BY s.ack), 0)::float8 AS ack_p95
FROM (SELECT (CASE WHEN NOT @hourly::boolean THEN (g.created_at AT TIME ZONE @time_zone::text)::date END)::date AS day,
             (CASE WHEN @hourly::boolean
                   THEN date_trunc('hour', g.created_at, @time_zone::text) AT TIME ZONE 'UTC' END)::timestamp AS hour,
             g.severity_level = 'critical' AS critical,
             extract(epoch FROM g.resolved_at - g.created_at)::float8 AS resolve,
             extract(epoch FROM g.first_acknowledged_at - g.created_at)::float8 AS ack
      FROM alert_groups g
      WHERE g.org_id = @org_id AND g.created_at >= @range_from::timestamptz AND g.created_at < @range_to::timestamptz
        AND g.resolved_with_id IS NULL
        AND (cardinality(@route_ids::bigint[]) = 0 OR g.route_id = ANY(@route_ids::bigint[]))
        AND (cardinality(@integration_ids::bigint[]) = 0 OR g.integration_ids && @integration_ids::bigint[])
        AND (cardinality(@severities::text[]) = 0 OR g.severity_level = ANY(@severities::text[]))
        AND (sqlc.narg('urgent')::boolean IS NULL
             OR (g.severity_level = 'critical') = sqlc.narg('urgent')::boolean)
        AND (sqlc.narg('reopened')::boolean IS NULL OR (g.reopen_count > 0) = sqlc.narg('reopened')::boolean)
        AND (NOT @team_set::boolean
             OR EXISTS (SELECT 1
                        FROM alert_group_teams gt
                        WHERE gt.org_id = g.org_id AND gt.alert_group_id = g.id
                          AND gt.team_id = ANY(@team_ids::bigint[])))
        AND (sqlc.narg('contains')::jsonb IS NULL OR g.common_labels @> sqlc.narg('contains')::jsonb)
        AND (sqlc.narg('first_acknowledged_by')::bigint IS NULL
             OR g.first_acknowledged_by_user_id = sqlc.narg('first_acknowledged_by')::bigint)
        AND (NOT @ids_set::boolean OR g.id = ANY(@ids::bigint[]))) AS s
GROUP BY GROUPING SETS ((), (s.day, s.hour))
ORDER BY s.day NULLS FIRST, s.hour NULLS FIRST;

-- TitleStatistics aggregates the Alert Groups per title (C-40.FR-7), the titles with more than one only: the sum of
-- their Reopen counts, the resolved ones never acknowledged, time to resolve as the aggregations above count it and
-- the Routes they came through; most Alert Groups first, then the most Reopens, then by title, at most @lim.
-- name: TitleStatistics :many
SELECT s.title, count(*)::bigint AS alert_group_count, sum(s.reopen_count)::bigint AS reopen_count,
       count(*) FILTER (WHERE s.resolve IS NOT NULL AND NOT s.acknowledged)::bigint AS never_acknowledged_count,
       count(s.resolve)::bigint AS resolve_count,
       coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY s.resolve), 0)::float8 AS resolve_median,
       coalesce(percentile_cont(0.95) WITHIN GROUP (ORDER BY s.resolve), 0)::float8 AS resolve_p95,
       array_agg(DISTINCT s.route_id)::bigint[] AS route_ids
FROM (SELECT g.title, g.reopen_count, g.route_id, g.first_acknowledged_at IS NOT NULL AS acknowledged,
             extract(epoch FROM g.resolved_at - g.created_at)::float8 AS resolve
      FROM alert_groups g
      WHERE g.org_id = @org_id AND g.created_at >= @range_from::timestamptz AND g.created_at < @range_to::timestamptz
        AND g.resolved_with_id IS NULL
        AND (cardinality(@route_ids::bigint[]) = 0 OR g.route_id = ANY(@route_ids::bigint[]))
        AND (cardinality(@integration_ids::bigint[]) = 0 OR g.integration_ids && @integration_ids::bigint[])
        AND (cardinality(@severities::text[]) = 0 OR g.severity_level = ANY(@severities::text[]))
        AND (sqlc.narg('urgent')::boolean IS NULL
             OR (g.severity_level = 'critical') = sqlc.narg('urgent')::boolean)
        AND (sqlc.narg('reopened')::boolean IS NULL OR (g.reopen_count > 0) = sqlc.narg('reopened')::boolean)
        AND (NOT @team_set::boolean
             OR EXISTS (SELECT 1
                        FROM alert_group_teams gt
                        WHERE gt.org_id = g.org_id AND gt.alert_group_id = g.id
                          AND gt.team_id = ANY(@team_ids::bigint[])))
        AND (sqlc.narg('contains')::jsonb IS NULL OR g.common_labels @> sqlc.narg('contains')::jsonb)
        AND (sqlc.narg('first_acknowledged_by')::bigint IS NULL
             OR g.first_acknowledged_by_user_id = sqlc.narg('first_acknowledged_by')::bigint)
        AND (NOT @ids_set::boolean OR g.id = ANY(@ids::bigint[]))) AS s
GROUP BY s.title
HAVING count(*) > 1
ORDER BY count(*) DESC, sum(s.reopen_count) DESC, s.title
LIMIT @lim;

-- ActorStatistics aggregates the Alert Groups twice and joins both by actor (C-09.FR-28): per User of their first
-- acknowledgement, with its count, median and 95th percentile of time to acknowledge in seconds (0 without any), the
-- Alert Groups acknowledged with no User making one row with acknowledged_by_user_id null; and per resolver of a
-- Resolve by a User or a Service account. A User who did both is one row; a Service account only resolves.
-- name: ActorStatistics :many
WITH selected AS (
    SELECT g.first_acknowledged_by_user_id, g.resolved_by_kind, g.resolved_by_user_id,
           g.resolved_by_service_account_id,
           extract(epoch FROM g.first_acknowledged_at - g.created_at)::float8 AS ack
    FROM alert_groups g
    WHERE g.org_id = @org_id AND g.created_at >= @range_from::timestamptz AND g.created_at < @range_to::timestamptz
        AND g.resolved_with_id IS NULL
        AND (cardinality(@route_ids::bigint[]) = 0 OR g.route_id = ANY(@route_ids::bigint[]))
        AND (cardinality(@integration_ids::bigint[]) = 0 OR g.integration_ids && @integration_ids::bigint[])
        AND (cardinality(@severities::text[]) = 0 OR g.severity_level = ANY(@severities::text[]))
        AND (sqlc.narg('urgent')::boolean IS NULL
             OR (g.severity_level = 'critical') = sqlc.narg('urgent')::boolean)
        AND (sqlc.narg('reopened')::boolean IS NULL OR (g.reopen_count > 0) = sqlc.narg('reopened')::boolean)
        AND (NOT @team_set::boolean
             OR EXISTS (SELECT 1
                        FROM alert_group_teams gt
                        WHERE gt.org_id = g.org_id AND gt.alert_group_id = g.id
                          AND gt.team_id = ANY(@team_ids::bigint[])))
        AND (sqlc.narg('contains')::jsonb IS NULL OR g.common_labels @> sqlc.narg('contains')::jsonb)
        AND (sqlc.narg('first_acknowledged_by')::bigint IS NULL
             OR g.first_acknowledged_by_user_id = sqlc.narg('first_acknowledged_by')::bigint)
        AND (NOT @ids_set::boolean OR g.id = ANY(@ids::bigint[]))
), acknowledged AS (
    SELECT first_acknowledged_by_user_id AS user_id, count(*)::bigint AS n,
           percentile_cont(0.5) WITHIN GROUP (ORDER BY ack) AS median,
           percentile_cont(0.95) WITHIN GROUP (ORDER BY ack) AS p95
    FROM selected
    WHERE ack IS NOT NULL
    GROUP BY first_acknowledged_by_user_id
), resolved AS (
    SELECT resolved_by_user_id AS user_id, resolved_by_service_account_id AS service_account_id, count(*)::bigint AS n
    FROM selected
    WHERE resolved_by_kind = 'user'
    GROUP BY resolved_by_user_id, resolved_by_service_account_id
)
SELECT a.user_id AS acknowledged_by_user_id, r.user_id AS resolved_by_user_id, r.service_account_id,
       coalesce(a.n, 0)::bigint AS acknowledged_first_count, coalesce(r.n, 0)::bigint AS resolved_count,
       coalesce(a.median, 0)::float8 AS ack_median, coalesce(a.p95, 0)::float8 AS ack_p95
FROM acknowledged a
FULL OUTER JOIN resolved r ON r.user_id = a.user_id;

-- PageStatistics aggregates the Pages of the Alert Groups of the selection per User they name (C-40.FR-6), whenever
-- they were made: the Pages by Mention, the Pages by a call — one per Page, as a call that combined several Alert
-- Groups has a Page on each —, direct messages and all Pages outside Working hours, a Page without the record counting as
-- inside, and those that did not reach the User; with the Alert Groups of the selection whose first acknowledgement
-- the User made. A Page of a Team or of everyone in the chat has no page_users row and makes no row; a User with a
-- first acknowledgement and no Page makes none either. At the sizes of P-96 the Pages and their people are joined by
-- hash (design/db/schema.md, section 4.9).
-- name: PageStatistics :many
WITH selected AS (
    SELECT g.id, g.first_acknowledged_by_user_id
    FROM alert_groups g
    WHERE g.org_id = @org_id AND g.created_at >= @range_from::timestamptz AND g.created_at < @range_to::timestamptz
        AND g.resolved_with_id IS NULL
        AND (cardinality(@route_ids::bigint[]) = 0 OR g.route_id = ANY(@route_ids::bigint[]))
        AND (cardinality(@integration_ids::bigint[]) = 0 OR g.integration_ids && @integration_ids::bigint[])
        AND (cardinality(@severities::text[]) = 0 OR g.severity_level = ANY(@severities::text[]))
        AND (sqlc.narg('urgent')::boolean IS NULL
             OR (g.severity_level = 'critical') = sqlc.narg('urgent')::boolean)
        AND (sqlc.narg('reopened')::boolean IS NULL OR (g.reopen_count > 0) = sqlc.narg('reopened')::boolean)
        AND (NOT @team_set::boolean
             OR EXISTS (SELECT 1
                        FROM alert_group_teams gt
                        WHERE gt.org_id = g.org_id AND gt.alert_group_id = g.id
                          AND gt.team_id = ANY(@team_ids::bigint[])))
        AND (sqlc.narg('contains')::jsonb IS NULL OR g.common_labels @> sqlc.narg('contains')::jsonb)
        AND (sqlc.narg('first_acknowledged_by')::bigint IS NULL
             OR g.first_acknowledged_by_user_id = sqlc.narg('first_acknowledged_by')::bigint)
        AND (NOT @ids_set::boolean OR g.id = ANY(@ids::bigint[]))
), paged AS (
    SELECT pu.user_id, count(*) FILTER (WHERE p.kind = 'mention')::bigint AS paged_count,
           count(*) FILTER (WHERE p.kind = 'call')::bigint AS calls_count,
           count(*) FILTER (WHERE p.kind = 'direct_message')::bigint AS direct_messages_count,
           count(*) FILTER (WHERE coalesce(p.outside_working_hours, false))::bigint AS outside_working_hours_count,
           count(*) FILTER (WHERE pu.outcome = 'not_delivered')::bigint AS not_reached_count
    FROM selected s
    JOIN pages p ON p.org_id = @org_id AND p.alert_group_id = s.id
        -- Mentions can have different failures per person and no shared reason.
        AND (p.kind NOT IN ('call', 'direct_message') OR p.state <> 'not_delivered' OR p.reason IS NOT NULL)
    JOIN page_users pu ON pu.org_id = p.org_id AND pu.page_id = p.id
    GROUP BY pu.user_id
), acknowledged AS (
    SELECT first_acknowledged_by_user_id AS user_id, count(*)::bigint AS n
    FROM selected
    WHERE first_acknowledged_by_user_id IS NOT NULL
    GROUP BY first_acknowledged_by_user_id
)
SELECT p.user_id, p.paged_count, p.calls_count, p.direct_messages_count, p.outside_working_hours_count, p.not_reached_count,
       coalesce(a.n, 0)::bigint AS acknowledged_first_count
FROM paged p
LEFT JOIN acknowledged a ON a.user_id = p.user_id;

-- FirstRecordedPage covers the same Page kinds as PageStatistics: the earliest Page in the Organization
-- that records whether it was made outside Working hours (migration 0061), no row while none does.
-- name: FirstRecordedPage :one
SELECT created_at
FROM pages
WHERE org_id = @org_id AND outside_working_hours IS NOT NULL
  AND (kind NOT IN ('call', 'direct_message') OR state <> 'not_delivered' OR reason IS NOT NULL)
ORDER BY created_at
LIMIT 1;

-- ListStatisticsGroupLabels reads the common labels of the Alert Groups of the statistics' filters, with the ids of
-- the Alert Groups that have them, for the Matchers that Go applies.
-- name: ListStatisticsGroupLabels :many
SELECT g.common_labels, array_agg(g.id ORDER BY g.id)::bigint[] AS ids
FROM alert_groups g
WHERE g.org_id = @org_id AND g.created_at >= @range_from::timestamptz AND g.created_at < @range_to::timestamptz
        AND g.resolved_with_id IS NULL
        AND (cardinality(@route_ids::bigint[]) = 0 OR g.route_id = ANY(@route_ids::bigint[]))
        AND (cardinality(@integration_ids::bigint[]) = 0 OR g.integration_ids && @integration_ids::bigint[])
        AND (cardinality(@severities::text[]) = 0 OR g.severity_level = ANY(@severities::text[]))
        AND (sqlc.narg('urgent')::boolean IS NULL
             OR (g.severity_level = 'critical') = sqlc.narg('urgent')::boolean)
        AND (sqlc.narg('reopened')::boolean IS NULL OR (g.reopen_count > 0) = sqlc.narg('reopened')::boolean)
        AND (NOT @team_set::boolean
             OR EXISTS (SELECT 1
                        FROM alert_group_teams gt
                        WHERE gt.org_id = g.org_id AND gt.alert_group_id = g.id
                          AND gt.team_id = ANY(@team_ids::bigint[])))
        AND (sqlc.narg('contains')::jsonb IS NULL OR g.common_labels @> sqlc.narg('contains')::jsonb)
        AND (sqlc.narg('first_acknowledged_by')::bigint IS NULL
             OR g.first_acknowledged_by_user_id = sqlc.narg('first_acknowledged_by')::bigint)
GROUP BY g.common_labels;

-- ListStatisticsRoutes lists the subjects of the statistics per Route: those that are not deleted and @with_ids (the
-- deleted ones with Alert Groups in the period), or only @only_ids when set.
-- name: ListStatisticsRoutes :many
SELECT id, public_id, name
FROM routes
WHERE org_id = @org_id
  AND (CASE WHEN cardinality(@only_ids::bigint[]) > 0 THEN id = ANY(@only_ids::bigint[])
            ELSE deleted_at IS NULL OR id = ANY(@with_ids::bigint[]) END)
ORDER BY name, id;

-- ListStatisticsIntegrations lists the subjects of the statistics per Integration, as ListStatisticsRoutes does.
-- name: ListStatisticsIntegrations :many
SELECT id, public_id, name
FROM integrations
WHERE org_id = @org_id
  AND (CASE WHEN cardinality(@only_ids::bigint[]) > 0 THEN id = ANY(@only_ids::bigint[])
            ELSE deleted_at IS NULL OR id = ANY(@with_ids::bigint[]) END)
ORDER BY name, id;

-- ListStatisticsTeams lists the subjects of the statistics per Team, as ListStatisticsRoutes does.
-- name: ListStatisticsTeams :many
SELECT id, public_id, name
FROM teams
WHERE org_id = @org_id
  AND (CASE WHEN cardinality(@only_ids::bigint[]) > 0 THEN id = ANY(@only_ids::bigint[])
            ELSE deleted_at IS NULL OR id = ANY(@with_ids::bigint[]) END)
ORDER BY name, id;

-- CountOpenGroupsByIntegration counts the open Alert Groups with an Alert from each of the Integrations
-- (C-09.FR-21): those that deleting it would resolve.
-- name: CountOpenGroupsByIntegration :many
SELECT i.public_id, count(*)::bigint AS count
FROM alert_groups g
CROSS JOIN LATERAL unnest(g.integration_ids) AS u(integration_id)
JOIN integrations i ON i.org_id = g.org_id AND i.id = u.integration_id
WHERE g.org_id = @org_id AND g.status <> 'resolved' AND i.public_id = ANY(@public_ids::text[])
GROUP BY i.public_id;

-- Retention (C-09.FR-16; design/db/schema.md §6) deletes in batches on the Leader, the rows that already qualify only,
-- so that running it twice deletes nothing more. Details go first: the Alerts inside Alert Groups that ended
-- retention.alert_details ago; then the summary rows resolved retention.alert_group_summaries ago, with their Notes,
-- timers, deliveries and queue rows by cascade.

-- GetRetentionPeriods reads retention.alert_details and retention.alert_group_summaries, in days.
-- name: GetRetentionPeriods :one
SELECT retention_alert_details_days, retention_alert_group_summaries_days
FROM organizations
WHERE id = @org_id;

-- DeleteExpiredRunSteps deletes at most @batch_size steps of the runs of Escalation chains on Alert Groups resolved
-- before @cutoff, the details of those Alert Groups ("How it went"); the runs stay with their summary rows. It starts
-- from the steps still present that were made before the cutoff (escalation_run_steps_at_idx) — a step is made while
-- its Alert Group fires, so before it resolves — and not from every Alert Group resolved long ago, whose steps are
-- mostly gone. Rows another transaction holds wait for the next run. The batch is chosen once, in a materialized CTE,
-- as PruneLinkRequests does: a subquery that a plan scans again for each deleted row skips the rows the statement
-- already deleted, as locked by itself, and takes more than the batch.
-- name: DeleteExpiredRunSteps :execrows
WITH doomed AS MATERIALIZED (
    SELECT x.run_id, x.seq
    FROM escalation_run_steps x
    JOIN escalation_runs r ON r.org_id = x.org_id AND r.id = x.run_id
    JOIN alert_groups g ON g.org_id = r.org_id AND g.id = r.alert_group_id
    WHERE x.org_id = @org_id AND x.at < @cutoff::timestamptz AND g.status = 'resolved'
      AND g.resolved_at < @cutoff::timestamptz
    LIMIT @batch_size
    FOR UPDATE OF x SKIP LOCKED
)
DELETE FROM escalation_run_steps s
USING doomed d
WHERE s.org_id = @org_id AND s.run_id = d.run_id AND s.seq = d.seq;

-- DeleteExpiredMemberships deletes at most @batch_size Alerts inside Alert Groups that ended before @cutoff; rows
-- another transaction holds wait for the next run. The batch is chosen once, in a materialized CTE, as
-- PruneLinkRequests does.
-- name: DeleteExpiredMemberships :execrows
WITH doomed AS MATERIALIZED (
    SELECT e.id
    FROM alert_group_alerts e
    WHERE e.org_id = @org_id AND e.state <> 'firing' AND e.ended_at < @cutoff::timestamptz
    ORDER BY e.ended_at
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED
)
DELETE FROM alert_group_alerts m
USING doomed d
WHERE m.org_id = @org_id AND m.id = d.id;

-- DeleteExpiredGroups deletes at most @batch_size summary rows resolved before @cutoff. A summary row that an Alert
-- inside another Alert Group still names as where it moved waits for the details of that one to go first; a later
-- Alert Group that fires again after it keeps its row, without the reference (ON DELETE SET NULL). The batch is
-- chosen once, in a materialized CTE, as PruneLinkRequests does.
-- name: DeleteExpiredGroups :execrows
WITH doomed AS MATERIALIZED (
    SELECT e.id
    FROM alert_groups e
    WHERE e.org_id = @org_id AND e.status = 'resolved' AND e.resolved_at < @cutoff::timestamptz
      AND NOT EXISTS (SELECT 1
                      FROM alert_group_alerts m
                      WHERE m.org_id = @org_id AND m.moved_to_alert_group_id = e.id)
    ORDER BY e.resolved_at
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED
)
DELETE FROM alert_groups g
USING doomed d
WHERE g.org_id = @org_id AND g.id = d.id;

-- GetSnapshotReceivedAt reads when the Stored Snapshot behind a change was received, for the latency of its delivery.
-- name: GetSnapshotReceivedAt :one
SELECT received_at
FROM stored_snapshots
WHERE org_id = @org_id AND id = @id;

-- The queue of the changes of configuration that reach the open Alert Groups after the save (open_group_updates,
-- schema.md §5): a row is claimed by one worker with a lease on the real clock, walks the open Alert Groups of its scope
-- by id in batches, and is deleted with its last batch.

-- ClaimOpenGroupUpdate leases the earliest row of the kinds this replica handles whose lease is free or ran out, with
-- the public_id of its Route, its Destination, its Team, its User, its Service account or its Maintenance window, if
-- any, for its log lines, and the cause of a release row of a window; another claimer skips the row this one locked. A
-- row of a kind that a later version adds waits for a replica that handles it.
-- name: ClaimOpenGroupUpdate :many
WITH due AS MATERIALIZED (
    SELECT d.id
    FROM open_group_updates d
    WHERE d.org_id = @org_id AND d.kind = ANY(@kinds::text[])
      AND (d.lease_until IS NULL OR d.lease_until <= @now::timestamptz)
    ORDER BY d.requested_at, d.id
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
UPDATE open_group_updates u
SET leased_by = @owner::text, lease_until = @lease_until::timestamptz
WHERE u.org_id = @org_id AND u.id = ANY (ARRAY(SELECT due.id FROM due))
RETURNING u.id, u.kind, u.route_id, u.requested_at, u.after_alert_group_id, u.presentation_work,
          coalesce((SELECT r.public_id
                    FROM routes r
                    WHERE r.org_id = @org_id AND r.id = u.route_id), '')::text AS route_public_id,
          u.destination_id, u.team_id,
          coalesce((SELECT d.public_id
                    FROM destinations d
                    WHERE d.org_id = @org_id AND d.id = u.destination_id), '')::text AS destination_public_id,
          coalesce((SELECT t.public_id
                    FROM teams t
                    WHERE t.org_id = @org_id AND t.id = u.team_id), '')::text AS team_public_id,
          u.user_id, u.service_account_id,
          coalesce((SELECT p.public_id
                    FROM users p
                    WHERE p.org_id = @org_id AND p.id = u.user_id), '')::text AS user_public_id,
          coalesce((SELECT a.public_id
                    FROM service_accounts a
                    WHERE a.org_id = @org_id AND a.id = u.service_account_id), '')::text AS service_account_public_id,
          u.maintenance_window_id, u.cause,
          coalesce((SELECT w.public_id
                    FROM maintenance_windows w
                    WHERE w.org_id = @org_id AND w.id = u.maintenance_window_id), '')::text
              AS maintenance_window_public_id;

-- LockOpenGroupUpdate locks a claimed row in the transaction of a batch while its lease is still this replica's at
-- now, and reads where its run stands — with the Alert Groups the batches of a Maintenance window's row changed so far
-- and the change of the window that its walk covers (requested_at) — no row when the lease was lost.
-- name: LockOpenGroupUpdate :one
SELECT id, kind, route_id, destination_id, team_id, user_id, service_account_id, after_alert_group_id,
       maintenance_window_id, cause, affected_count, requested_at, webhook_reach_checked, presentation_work
FROM open_group_updates
WHERE org_id = @org_id AND id = @id AND leased_by = @owner::text AND lease_until > @now::timestamptz
FOR NO KEY UPDATE;

-- AdvanceOpenGroupUpdate records the last Alert Group a batch reached and renews the lease.
-- name: AdvanceOpenGroupUpdate :exec
UPDATE open_group_updates
SET after_alert_group_id = @after_alert_group_id, lease_until = @lease_until::timestamptz
WHERE org_id = @org_id AND id = @id;

-- AdvanceWindowUpdate records the last Alert Group a batch of a Maintenance window's row reached, 0 to walk again from
-- the first, the Alert Groups its batches changed so far and the change of the window its walk covers, and renews the
-- lease.
-- name: AdvanceWindowUpdate :exec
UPDATE open_group_updates
SET after_alert_group_id = @after_alert_group_id, affected_count = @affected_count,
    requested_at = @requested_at::timestamptz, lease_until = @lease_until::timestamptz
WHERE org_id = @org_id AND id = @id;

-- DeleteOpenGroupUpdate removes a row with its last batch: the table holds only work still to do.
-- name: DeleteOpenGroupUpdate :exec
DELETE FROM open_group_updates
WHERE org_id = @org_id AND id = @id;

-- NextOpenGroupUpdate is when the next row of the kinds this replica handles can be claimed: now when one is free at
-- the real time now, else the earliest end of a lease still held; the zero time 0001-01-01 when there is none.
-- name: NextOpenGroupUpdate :one
SELECT coalesce(min(CASE WHEN lease_until IS NULL OR lease_until <= @now::timestamptz THEN @now::timestamptz
                         ELSE lease_until END),
                '0001-01-01 00:00:00+00')::timestamptz AS next
FROM open_group_updates
WHERE org_id = @org_id AND kind = ANY(@kinds::text[]);

-- ListFiringLevels reads the highest Severity level of the firing Alerts of each of the Alert Groups that has any; an
-- Alert without a level counts as info.
-- name: ListFiringLevels :many
SELECT m.alert_group_id,
       (CASE max(CASE a.severity_level WHEN 'critical' THEN 2 WHEN 'warning' THEN 1 ELSE 0 END)
            WHEN 2 THEN 'critical' WHEN 1 THEN 'warning' ELSE 'info' END)::text AS severity_level
FROM alert_group_alerts m
JOIN alerts a ON a.org_id = m.org_id AND a.id = m.alert_id
WHERE m.org_id = @org_id AND m.alert_group_id = ANY(@alert_group_ids::bigint[]) AND m.state = 'firing'
GROUP BY m.alert_group_id;

-- The walks of a change of configuration below take, besides the open Alert Groups, the resolved ones whose final edit
-- still waits — those with a pending delivery — so that the final edit shows the change: delivery renders such an
-- Alert Group again only in the Destinations where its delivery is still pending, so a final edit that went out, or a
-- delivery that ended, is never sent again. Each walk is a UNION of two branches, each ordered by id and limited to
-- the batch: the open Alert Groups, read as before, and the resolved ones, read from the pending deliveries after the
-- cursor in the order of their Alert Group through deliveries_alert_group_pending_idx, once each; the batch is the
-- first of both by id. That branch's conditions imply the index predicate whatever the parameters are —
-- p.state = 'pending' is a constant, and p.alert_group_id > @after_id holds for no null Alert Group — so generic plans
-- use the index too. It looks up the Alert Group of each pending delivery in a LATERAL subquery with LIMIT 1, which
-- PostgreSQL keeps as a lookup by primary key per delivery: as a join, it merged the deliveries with alert_groups_pkey
-- walked from the cursor, every resolved Alert Group up to the first pending one.

-- ListOpenGroupsOfDestinationAfter lists, by id after a cursor, a batch of the open Alert Groups with a delivery in a
-- Destination that is not being retired, and of the resolved ones whose delivery there is pending and not being
-- retired, whose Root messages its button set (C-28.FR-9) and its Connection (C-12.FR-12) re-render.
-- name: ListOpenGroupsOfDestinationAfter :many
SELECT w.id
FROM ((SELECT g.id
       FROM alert_groups g
       WHERE g.org_id = @org_id AND g.status <> 'resolved' AND g.id > @after_id
         AND EXISTS (SELECT 1
                     FROM deliveries d
                     WHERE d.org_id = @org_id AND d.alert_group_id = g.id AND d.destination_id = @destination_id
                       AND NOT d.desired_retire)
       ORDER BY g.id
       LIMIT @lim)
      UNION
      (SELECT DISTINCT p.alert_group_id AS id
       FROM deliveries p
       JOIN LATERAL (SELECT g.id
                     FROM alert_groups g
                     WHERE g.org_id = @org_id AND g.id = p.alert_group_id AND g.status = 'resolved'
                     LIMIT 1) g ON true
       WHERE p.org_id = @org_id AND p.state = 'pending' AND p.alert_group_id > @after_id
         AND p.destination_id = @destination_id AND NOT p.desired_retire
       ORDER BY p.alert_group_id
       LIMIT @lim)) AS w
ORDER BY w.id
LIMIT @lim;

-- ListOpenGroupsFollowingOrganizationAfter lists, by id after a cursor, a batch of the open Alert Groups with a
-- delivery that is not being retired in a messenger Destination that is not deleted and follows the Organization's
-- button set, and of the resolved ones whose delivery in such a Destination is pending, whose Root messages a change
-- of that set re-renders (C-28.FR-9).
-- name: ListOpenGroupsFollowingOrganizationAfter :many
SELECT w.id
FROM ((SELECT g.id
       FROM alert_groups g
       WHERE g.org_id = @org_id AND g.status <> 'resolved' AND g.id > @after_id
         AND EXISTS (SELECT 1
                     FROM deliveries d
                     JOIN destinations x ON x.org_id = d.org_id AND x.id = d.destination_id
                     WHERE d.org_id = @org_id AND d.alert_group_id = g.id AND NOT d.desired_retire
                       AND x.buttons IS NULL AND x.type <> 'webhook' AND x.deleted_at IS NULL)
       ORDER BY g.id
       LIMIT @lim)
      UNION
      (SELECT DISTINCT p.alert_group_id AS id
       FROM deliveries p
       JOIN destinations x ON x.org_id = p.org_id AND x.id = p.destination_id
       JOIN LATERAL (SELECT g.id
                     FROM alert_groups g
                     WHERE g.org_id = @org_id AND g.id = p.alert_group_id AND g.status = 'resolved'
                     LIMIT 1) g ON true
       WHERE p.org_id = @org_id AND p.state = 'pending' AND p.alert_group_id > @after_id AND NOT p.desired_retire
         AND x.org_id = @org_id AND x.buttons IS NULL AND x.type <> 'webhook' AND x.deleted_at IS NULL
       ORDER BY p.alert_group_id
       LIMIT @lim)) AS w
ORDER BY w.id
LIMIT @lim;

-- ListOpenGroupsOfTeamAfter lists, by id after a cursor, a batch of the open Alert Groups that have the Team, and of
-- the resolved ones with a pending delivery, whose Root messages show its name, which a rename re-renders; a change of
-- the Team's Destination entries walks the same list and leaves the resolved ones out.
-- name: ListOpenGroupsOfTeamAfter :many
SELECT w.id
FROM ((SELECT g.id
       FROM alert_groups g
       WHERE g.org_id = @org_id AND g.status <> 'resolved' AND g.id > @after_id
         AND EXISTS (SELECT 1
                     FROM alert_group_teams t
                     WHERE t.org_id = @org_id AND t.alert_group_id = g.id AND t.team_id = @team_id)
       ORDER BY g.id
       LIMIT @lim)
      UNION
      (SELECT DISTINCT p.alert_group_id AS id
       FROM deliveries p
       JOIN LATERAL (SELECT g.id
                     FROM alert_groups g
                     WHERE g.org_id = @org_id AND g.id = p.alert_group_id AND g.status = 'resolved'
                       AND EXISTS (SELECT 1
                                   FROM alert_group_teams t
                                   WHERE t.org_id = @org_id AND t.alert_group_id = g.id AND t.team_id = @team_id)
                     LIMIT 1) g ON true
       WHERE p.org_id = @org_id AND p.state = 'pending' AND p.alert_group_id > @after_id
       ORDER BY p.alert_group_id
       LIMIT @lim)) AS w
ORDER BY w.id
LIMIT @lim;

-- ListOpenGroupsOfRouteAfter lists, by id after a cursor, a batch of the open Alert Groups of a Route, those moved to
-- it included, and of its resolved ones with a pending delivery, which a change of the Route's settings re-renders;
-- its Minimum severity leaves the resolved ones as they are.
-- name: ListOpenGroupsOfRouteAfter :many
SELECT w.id
FROM ((SELECT g.id
       FROM alert_groups g
       WHERE g.org_id = @org_id AND g.route_id = @route_id AND g.status <> 'resolved' AND g.id > @after_id
       ORDER BY g.id
       LIMIT @lim)
      UNION
      (SELECT DISTINCT p.alert_group_id AS id
       FROM deliveries p
       JOIN LATERAL (SELECT g.id
                     FROM alert_groups g
                     WHERE g.org_id = @org_id AND g.id = p.alert_group_id AND g.route_id = @route_id
                       AND g.status = 'resolved'
                     LIMIT 1) g ON true
       WHERE p.org_id = @org_id AND p.state = 'pending' AND p.alert_group_id > @after_id
       ORDER BY p.alert_group_id
       LIMIT @lim)) AS w
ORDER BY w.id
LIMIT @lim;

-- ListOpenGroupsAfter lists, by id after a cursor, a batch of the open Alert Groups of the Organization, and of the
-- resolved ones with a pending delivery, whose links a change of a Link rule or of a Lookup table re-renders.
-- name: ListOpenGroupsAfter :many
SELECT w.id
FROM ((SELECT g.id
       FROM alert_groups g
       WHERE g.org_id = @org_id AND g.status <> 'resolved' AND g.id > @after_id
       ORDER BY g.id
       LIMIT @lim)
      UNION
      (SELECT DISTINCT p.alert_group_id AS id
       FROM deliveries p
       JOIN LATERAL (SELECT g.id
                     FROM alert_groups g
                     WHERE g.org_id = @org_id AND g.id = p.alert_group_id AND g.status = 'resolved'
                     LIMIT 1) g ON true
       WHERE p.org_id = @org_id AND p.state = 'pending' AND p.alert_group_id > @after_id
       ORDER BY p.alert_group_id
       LIMIT @lim)) AS w
ORDER BY w.id
LIMIT @lim;

-- ListOpenGroupsOfUserAfter lists, by id after a cursor, a batch of the Alert Groups whose footer names the User
-- (C-12.FR-12) — their Owner while acknowledged, who snoozed them while snoozed, an Assignee of them while firing
-- (C-32.FR-12), through alert_group_assignees_user_idx and once however many chains made them one, and who resolved
-- them while their final edit still waits, with a pending delivery — which a change of the User's display name or
-- Account links re-renders. An Assignee row left on an Alert Group that no longer fires names nobody, as in
-- ListGroupAssignees.
-- name: ListOpenGroupsOfUserAfter :many
SELECT w.id
FROM ((SELECT g.id
       FROM alert_groups g
       WHERE g.org_id = @org_id AND g.status <> 'resolved' AND g.id > @after_id
         AND (g.owner_user_id = @user_id OR g.snoozed_by_user_id = @user_id)
       ORDER BY g.id
       LIMIT @lim)
      UNION
      (SELECT DISTINCT a.alert_group_id AS id
       FROM alert_group_assignees a
       JOIN alert_groups g ON g.org_id = a.org_id AND g.id = a.alert_group_id
       WHERE a.org_id = @org_id AND a.user_id = @user_id AND a.alert_group_id > @after_id AND g.org_id = @org_id
         AND g.status = 'firing'
       ORDER BY a.alert_group_id
       LIMIT @lim)
      UNION
      (SELECT DISTINCT p.alert_group_id AS id
       FROM deliveries p
       JOIN LATERAL (SELECT g.id
                     FROM alert_groups g
                     WHERE g.org_id = @org_id AND g.id = p.alert_group_id AND g.status = 'resolved'
                       AND g.resolved_by_user_id = @user_id
                     LIMIT 1) g ON true
       WHERE p.org_id = @org_id AND p.state = 'pending' AND p.alert_group_id > @after_id
       ORDER BY p.alert_group_id
       LIMIT @lim)) AS w
ORDER BY w.id
LIMIT @lim;

-- ListOpenGroupsOfServiceAccountAfter lists, by id after a cursor, a batch of the Alert Groups whose footer names the
-- Service account — who snoozed them, and who resolved them while their final edit still waits, with a pending
-- delivery — which a rename of it re-renders.
-- name: ListOpenGroupsOfServiceAccountAfter :many
SELECT w.id
FROM ((SELECT g.id
       FROM alert_groups g
       WHERE g.org_id = @org_id AND g.status <> 'resolved' AND g.id > @after_id
         AND g.snoozed_by_service_account_id = @service_account_id
       ORDER BY g.id
       LIMIT @lim)
      UNION
      (SELECT DISTINCT p.alert_group_id AS id
       FROM deliveries p
       JOIN LATERAL (SELECT g.id
                     FROM alert_groups g
                     WHERE g.org_id = @org_id AND g.id = p.alert_group_id AND g.status = 'resolved'
                       AND g.resolved_by_service_account_id = @service_account_id
                     LIMIT 1) g ON true
       WHERE p.org_id = @org_id AND p.state = 'pending' AND p.alert_group_id > @after_id
       ORDER BY p.alert_group_id
       LIMIT @lim)) AS w
ORDER BY w.id
LIMIT @lim;

-- LockTeamEvaluation takes the transaction advisory lock of the evaluation of the Teams (db.TeamEvaluationLockClass,
-- keyed by the Organization) exclusively, before a batch of team_evaluation, organization_message_settings, team_name,
-- organization_links, user_name, account_links or service_account_name lists its Alert Groups: it waits for every Snapshot in flight, which routing takes it shared
-- for before it reads the stamp of the classification, so that the batch lists the Alert Groups those Snapshots created
-- or changed. Marked work can carry a Team label regardless of kind and takes it before LockPresentationWork.
-- name: LockTeamEvaluation :exec
SELECT pg_advisory_xact_lock(@lock_class::int, hashint8(@org_id::bigint));

-- ShareTeamEvaluation takes the transaction advisory lock of the evaluation of the Teams (db.TeamEvaluationLockClass,
-- keyed by the Organization) shared, before the outcome of a Page locks its Alert Group (SettlePage), as a Snapshot
-- does: a batch of user_name or account_links takes it exclusively before it lists, so it waits for the Assignees an
-- outcome in flight makes, and an outcome that starts later renders their name and Account links after the change.
-- name: ShareTeamEvaluation :exec
SELECT pg_advisory_xact_lock_shared(@lock_class::int, hashint8(@org_id::bigint));

-- ListEvaluatedGroupsAfter lists, by id after a cursor, a batch of the Alert Groups whose firing Alerts the evaluation
-- on a save of a Team or of the Team label classifies again (C-25.FR-13): the open ones, and those a person resolved
-- that are still in their Grace period, whose firing tails the end of the Grace period groups again; and those with a
-- pending delivery, whose final edit a change of the Organization's message settings re-renders (the evaluation leaves
-- a resolved Alert Group outside its Grace period as it is). The first branch reads alert_groups_evaluated_idx, not the
-- primary key from the cursor: its condition implies the index predicate with constants only, no parameters, so
-- generic plans use it too.
-- name: ListEvaluatedGroupsAfter :many
SELECT w.id
FROM ((SELECT g.id
       FROM alert_groups g
       WHERE g.org_id = @org_id AND (g.status <> 'resolved' OR g.grace_deadline IS NOT NULL) AND g.id > @after_id
       ORDER BY g.id
       LIMIT @lim)
      UNION
      (SELECT DISTINCT p.alert_group_id AS id
       FROM deliveries p
       JOIN LATERAL (SELECT g.id
                     FROM alert_groups g
                     WHERE g.org_id = @org_id AND g.id = p.alert_group_id AND g.status = 'resolved'
                     LIMIT 1) g ON true
       WHERE p.org_id = @org_id AND p.state = 'pending' AND p.alert_group_id > @after_id
       ORDER BY p.alert_group_id
       LIMIT @lim)) AS w
ORDER BY w.id
LIMIT @lim;

-- GetTeamsStamp reads the stamp of the classification by Teams: the Team label and organizations.teams_version, which
-- every change of a Team or of the Team label raises.
-- name: GetTeamsStamp :one
SELECT team_label, teams_version
FROM organizations
WHERE id = @org_id;

-- AddAlertTeams adds Teams to the Teams of firing Alerts, with the rule that decided each and the Team matcher of the
-- rule matcher, an empty matcher being null: the evaluation on save only adds, so a Team an Alert already has keeps
-- its rule. The rows go in the order (Alert, Team); the lock of the evaluation (LockTeamEvaluation) keeps Snapshots and
-- other batches from writing the same rows meanwhile.
-- name: AddAlertTeams :exec
INSERT INTO alert_teams (org_id, alert_id, team_id, rule, matcher)
SELECT @org_id, t.alert_id, t.team_id, t.rule, nullif(t.matcher, '')
FROM (SELECT unnest(@alert_ids::bigint[]) AS alert_id, unnest(@team_ids::bigint[]) AS team_id,
             unnest(@rules::text[]) AS rule, unnest(@matchers::text[]) AS matcher) AS t
ORDER BY t.alert_id, t.team_id
ON CONFLICT (alert_id, team_id) DO NOTHING;

-- ListAlertTeams reads, for Alerts that join an Alert Group, the Teams routing gave each when it started firing — those
-- that are not deleted, with the rule and the Team matcher — and the value of its Team label that named no Team, empty
-- once it is the slug of a Team that is not deleted, with a row of team_id 0 for an Alert without a Team.
-- name: ListAlertTeams :many
SELECT a.id AS alert_id,
       (CASE WHEN EXISTS (SELECT 1
                          FROM teams n
                          WHERE n.org_id = a.org_id AND n.deleted_at IS NULL AND n.slug = a.unknown_team_value)
             THEN '' ELSE coalesce(a.unknown_team_value, '') END)::text AS unknown_team_value,
       coalesce(t.team_id, 0)::bigint AS team_id, coalesce(t.rule, '')::text AS rule,
       coalesce(t.matcher, '')::text AS matcher
FROM alerts a
LEFT JOIN alert_teams t ON t.org_id = a.org_id AND t.alert_id = a.id
    AND EXISTS (SELECT 1
                FROM teams tm
                WHERE tm.org_id = t.org_id AND tm.id = t.team_id AND tm.deleted_at IS NULL)
WHERE a.org_id = @org_id AND a.id = ANY(@alert_ids::bigint[])
ORDER BY a.id, t.team_id;

-- AddGroupTeams adds Teams to the Teams of an Alert Group, which only grow, and returns those it added: a Team the
-- Alert Group already has keeps its rule and when it joined.
-- name: AddGroupTeams :many
INSERT INTO alert_group_teams (org_id, alert_group_id, team_id, rule, matcher, joined_at)
SELECT @org_id, @alert_group_id, t.team_id, t.rule, nullif(t.matcher, ''), @joined_at
FROM (SELECT unnest(@team_ids::bigint[]) AS team_id, unnest(@rules::text[]) AS rule,
             unnest(@matchers::text[]) AS matcher) AS t
ON CONFLICT (alert_group_id, team_id) DO NOTHING
RETURNING team_id;

-- AddUnknownTeamValues adds values of the Team label that name no Team to those an Alert Group recorded, and returns
-- the values it added, sorted: each is recorded once per Alert Group.
-- name: AddUnknownTeamValues :one
WITH cur AS (
    SELECT g.unknown_team_values
    FROM alert_groups g
    WHERE g.org_id = @org_id AND g.id = @id
), added AS (
    SELECT coalesce(array_agg(DISTINCT v.value ORDER BY v.value), '{}')::text[] AS vals
    FROM unnest(@team_values::text[]) AS v (value), cur c
    WHERE v.value <> ALL(c.unknown_team_values)
)
UPDATE alert_groups g
SET unknown_team_values = g.unknown_team_values || added.vals
FROM added
WHERE g.org_id = @org_id AND g.id = @id
RETURNING added.vals::text[] AS added;

-- ListGroupTeams lists the Teams of Alert Groups, deleted ones included with their name, each Alert Group's in the
-- order they joined.
-- name: ListGroupTeams :many
SELECT gt.alert_group_id, t.public_id, t.name, t.slug, (t.deleted_at IS NOT NULL)::boolean AS deleted, gt.rule,
       gt.matcher, gt.joined_at
FROM alert_group_teams gt
JOIN teams t ON t.org_id = gt.org_id AND t.id = gt.team_id
WHERE gt.org_id = @org_id AND gt.alert_group_id = ANY(@alert_group_ids::bigint[])
ORDER BY gt.alert_group_id, gt.joined_at, gt.team_id;

-- ListGroupAlertTeams lists the Teams of Alerts as routing decided them, deleted ones included with their name.
-- name: ListGroupAlertTeams :many
SELECT x.alert_id, t.public_id, t.name, t.slug, (t.deleted_at IS NOT NULL)::boolean AS deleted, x.rule, x.matcher
FROM alert_teams x
JOIN teams t ON t.org_id = x.org_id AND t.id = x.team_id
WHERE x.org_id = @org_id AND x.alert_id = ANY(@alert_ids::bigint[])
ORDER BY x.alert_id, t.name, t.id;

-- ListTeamRefs names Teams, deleted ones included: the Teams of the Timeline entries.
-- name: ListTeamRefs :many
SELECT id, public_id, name, slug, (deleted_at IS NOT NULL)::boolean AS deleted
FROM teams
WHERE org_id = @org_id AND id = ANY(@ids::bigint[]);

-- ListTeamsByPublicID names Teams, deleted ones included, by public_id: the filter by Team of the list.
-- name: ListTeamsByPublicID :many
SELECT id, public_id, name
FROM teams
WHERE org_id = @org_id AND public_id = ANY(@public_ids::text[]);

-- ListUserTeamIDs lists the Teams of a User, "My Teams" of the list.
-- name: ListUserTeamIDs :many
SELECT team_id
FROM team_users
WHERE org_id = @org_id AND user_id = @user_id
ORDER BY team_id;

-- The reach of an Alert Group (C-26.FR-2 to FR-5): the dispatcher reads it, under the Route's membership lock, after a
-- transition that Alerts made, to record destination_joined in each Destination it reaches without a delivery yet.

-- ShareRouteMembership takes, until the transaction ends, the shared membership lock of a Route (class
-- db.RouteMembershipLockClass), which a change of its Destinations takes exclusively, before the reach is read: the
-- dispatcher takes it after its lock of the Alert Group, the order Enqueue keeps, which takes it again.
-- name: ShareRouteMembership :exec
SELECT pg_advisory_xact_lock_shared(@lock_class::int, hashint8(@route_id::bigint));

-- ShareTeamMembership takes, until the transaction ends, the shared membership lock of a Team (class
-- db.TeamMembershipLockClass), which a change of the Team's Destination entries takes exclusively, before the Team's
-- entries are read: after the Route's membership lock, by Team id.
-- name: ShareTeamMembership :exec
SELECT pg_advisory_xact_lock_shared(@lock_class::int, hashint8(@team_id::bigint));

-- ListGroupsTeamIDs lists the Teams of the Alert Groups, deleted ones included, by Alert Group and Team.
-- name: ListGroupsTeamIDs :many
SELECT alert_group_id, team_id
FROM alert_group_teams
WHERE org_id = @org_id AND alert_group_id = ANY(@alert_group_ids::bigint[])
ORDER BY alert_group_id, team_id;

-- GetRouteDeliverToTeams reads "Also to the Teams from the label" of a Route, deleted or not.
-- name: GetRouteDeliverToTeams :one
SELECT deliver_to_teams
FROM routes
WHERE org_id = @org_id AND id = @id;

-- ListGroupTeamIDs lists the Teams of an Alert Group by id, deleted ones included.
-- name: ListGroupTeamIDs :many
SELECT team_id
FROM alert_group_teams
WHERE org_id = @org_id AND alert_group_id = @alert_group_id
ORDER BY team_id;

-- ListReachEntries lists the Destination entries the reach of an Alert Group is computed from: those of its Route and
-- those of its Teams, each with its Severity condition, of the Destinations that are not deleted and have a Root
-- message — an outgoing webhook in the events mode has none — with whether the Alert Group already has a Root message
-- there: one whose final edit was made, or that was withheld, does not count, so the Destination joins it again with a
-- new Publication; one whose final edit still waits counts, as its Root message stays, and the growth keeps it current
-- instead of giving it the final edit (delivery's Enqueue) — by Destination.
-- name: ListReachEntries :many
SELECT e.kind, e.team_id, e.destination_id, e.severity_condition, d.public_id, d.name, d.type,
       EXISTS (SELECT 1
               FROM deliveries x
               WHERE x.org_id = @org_id AND x.alert_group_id = @alert_group_id::bigint
                 AND x.destination_id = e.destination_id AND x.state NOT IN ('withheld', 'retired')
                 AND (NOT x.desired_retire OR x.published_at IS NOT NULL
                      OR x.publication_started_at IS NOT NULL))::boolean AS delivered
FROM (SELECT 'route'::text AS kind, 0::bigint AS team_id, rd.destination_id, rd.severity_condition
      FROM route_destinations rd
      WHERE rd.org_id = @org_id AND rd.route_id = @route_id
      UNION ALL
      SELECT 'team'::text, td.team_id, td.destination_id, td.severity_condition
      FROM team_destinations td
      WHERE td.org_id = @org_id
        AND td.team_id IN (SELECT t.team_id
                           FROM alert_group_teams t
                           WHERE t.org_id = @org_id AND t.alert_group_id = @alert_group_id::bigint)) e
JOIN destinations d ON d.org_id = @org_id AND d.id = e.destination_id
WHERE d.deleted_at IS NULL AND (d.type <> 'webhook' OR d.webhook_mode IS DISTINCT FROM 'events')
ORDER BY e.destination_id, e.kind, e.team_id;

-- ListTimelineDestinations names the Destinations of destination_joined and escalation_webhook entries, deleted ones
-- included, with their health.
-- name: ListTimelineDestinations :many
SELECT id, public_id, name, type, health, broken_since, broken_reason
FROM destinations
WHERE org_id = @org_id AND id = ANY(@ids::bigint[]);

-- ListTimelineChains names the chains of the escalation entries by their runs: the chain with its owning Team, null
-- once deleted, and the name of the chain and its steps when the run started (P-73), which give the condition of the
-- step of an entry.
-- name: ListTimelineChains :many
SELECT r.id AS run_id, r.chain_name, r.steps, c.public_id AS chain_public_id, c.name AS chain_name_now,
       t.public_id AS team_public_id, t.name AS team_name, t.slug AS team_slug,
       (t.deleted_at IS NOT NULL)::boolean AS team_deleted
FROM escalation_runs r
LEFT JOIN escalation_chains c ON c.org_id = r.org_id AND c.id = r.chain_id
LEFT JOIN teams t ON t.org_id = r.org_id AND t.id = c.owning_team_id
WHERE r.org_id = @org_id AND r.id = ANY(@ids::bigint[]);

-- SetChainGeneration writes the start of the chains of an Alert Group that the re-render step found no Destination
-- for, after the dispatcher saved it.
-- name: SetChainGeneration :exec
UPDATE alert_groups
SET chain_generation = @chain_generation
WHERE org_id = @org_id AND id = @id;

-- ListTimelinePages reads the Pages by Mention of the runs and steps of the paged and page_not_delivered entries of a
-- page of the Timeline, made at or before @until, which entryPages links the entries to: each with its step, when it
-- was made and when it ended, its Team or token, the people it names with the reason it did not reach each, empty
-- while it may, and the types of the Destinations of its Thread replies, each once in alphabetical order, deleted ones
-- included: those stored with the Page, else, for a Page written before migration 0058, those of the Thread replies it
-- still has, as ListRunPages of escalation reads them.
-- name: ListTimelinePages :many
SELECT p.id, p.escalation_run_id::bigint AS run_id, p.step_number, p.created_at, p.ended_at, p.team_id, p.everyone,
       coalesce(u.user_ids, '{}')::bigint[] AS user_ids, coalesce(u.user_reasons, '{}')::text[] AS user_reasons,
       coalesce(p.destination_types,
                ARRAY(SELECT DISTINCT d.type
                      FROM thread_replies r
                      JOIN destinations d ON d.org_id = r.org_id AND d.id = r.destination_id
                      WHERE r.org_id = p.org_id AND r.page_id = p.id
                      ORDER BY d.type))::text[] AS destination_types
FROM pages p
LEFT JOIN LATERAL (SELECT array_agg(pu.user_id ORDER BY pu.user_id) AS user_ids,
                          array_agg(coalesce(pu.reason, '') ORDER BY pu.user_id) AS user_reasons
                   FROM page_users pu
                   WHERE pu.org_id = p.org_id AND pu.page_id = p.id) u ON true
WHERE p.org_id = @org_id AND p.escalation_run_id = ANY(@run_ids::bigint[])
  AND p.step_number = ANY(@steps::integer[]) AND p.kind = 'mention' AND p.created_at <= @until::timestamptz
ORDER BY p.escalation_run_id, p.created_at, p.id;

-- ListTimelineGateways names the Notification gateways of the escalation entries of calls, deleted ones included.
-- name: ListTimelineGateways :many
SELECT id, public_id, name
FROM connections
WHERE org_id = @org_id AND id = ANY(@ids::bigint[]);

-- InsertPage writes a Page of a step or of an action of a Notification rule (C-32.FR-9, schema.md §4.18): by Mention,
-- pending until its Thread replies end, or ended at once, as not_delivered for no_root_message; or a call through the
-- Notification gateway gateway_connection_id, pending until its call ends. The first Mentions of a step and the calls
-- of a call step carry the seq of its run step. destination_types are the types of the Destinations its Thread replies
-- go to, empty for none, never null here; null marks a Page written before migration 0058. outside_working_hours is
-- whether the Page was made outside the Working hours of its chain, which escalation decides, never null here; null
-- marks a Page written before migration 0061.
-- name: InsertPage :one
INSERT INTO pages (org_id, alert_group_id, escalation_run_id, notification_rule_run_id, step_number, kind, team_id,
                   everyone, importance, schedule_id, chain_team_id, again_seconds, again, state, reason, created_at,
                   ended_at, run_step_seq, gateway_connection_id, direct_connection_id, destination_types, outside_working_hours)
VALUES (@org_id, @alert_group_id, sqlc.narg('escalation_run_id'), sqlc.narg('notification_rule_run_id'),
        @step_number, @kind, sqlc.narg('team_id'), sqlc.narg('everyone'), sqlc.narg('importance'),
        sqlc.narg('schedule_id'), sqlc.narg('chain_team_id'), sqlc.narg('again_seconds'), @again, @state,
        sqlc.narg('reason'), @now, sqlc.narg('ended_at'), sqlc.narg('run_step_seq'),
        sqlc.narg('gateway_connection_id'), sqlc.narg('direct_connection_id'), coalesce(@destination_types::text[], '{}'),
        @outside_working_hours::boolean)
RETURNING id;

-- SetPageCall records the call through a Notification gateway that a Page of the kind call joined, whose end settles
-- it.
-- name: SetPageCall :exec
UPDATE pages
SET gateway_call_id = @gateway_call_id
WHERE org_id = @org_id AND id = @id AND kind = 'call';

-- ListCallPages lists the pending Pages that joined the call gateway_call_id, with their Alert Groups, in id order.
-- name: ListCallPages :many
SELECT id, alert_group_id
FROM pages
WHERE org_id = @org_id AND gateway_call_id = @gateway_call_id AND state = 'pending'
ORDER BY id;

-- MissCallPageUsers marks not_delivered, with the reason of its call, the person of a Page of the kind call still
-- pending once the call ended Not delivered.
-- name: MissCallPageUsers :many
UPDATE page_users
SET outcome = 'not_delivered', reason = @reason
WHERE org_id = @org_id AND page_id = @page_id AND outcome = 'pending'
RETURNING user_id;

-- InsertPageUser writes a person a Page names with their outcome and its reason.
-- name: InsertPageUser :exec
INSERT INTO page_users (org_id, page_id, user_id, outcome, reason)
VALUES (@org_id, @page_id, @user_id, @outcome, sqlc.narg('reason'));

-- LockPage locks a Page whose outcome its Thread replies settle, after its Alert Group, with the run, the chain and the
-- step that made it, the importance of a Page of people, empty for none, the generation, state and owning Team of the run,
-- which its Assignees take, and run_step_seq, the run step whose Page it is (C-32.FR-12): that of the rule run of a
-- later Mention of a rule, which the step that started it made, else the Page's own; null for a Page or a rule run
-- written before migration 0050. The state of the rule run, when the run and the rule run ended and when a later
-- start of the chains superseded the run — the start of its first run — tell whether the chain or the rule of a call
-- stopped before the call's first attempt; empty, null and 9999-12-31 for none.
-- name: LockPage :one
SELECT p.id, p.alert_group_id, p.kind, p.state, p.step_number, (p.team_id IS NOT NULL OR p.everyone IS NOT NULL)::boolean AS team,
       coalesce(p.importance, '')::text AS importance,
       p.escalation_run_id, coalesce(r.generation, 0)::bigint AS run_generation,
       r.chain_id, coalesce(c.public_id, '')::text AS chain_public_id,
       coalesce(r.chain_name, '')::text AS chain_name, coalesce(r.state, '')::text AS run_state, r.owning_team_id,
       coalesce(rr.run_step_seq, p.run_step_seq) AS run_step_seq,
       coalesce(rr.state, '')::text AS rule_run_state,
       r.ended_at AS run_ended_at, rr.ended_at AS rule_run_ended_at,
       coalesce((SELECT min(n.started_at) FROM escalation_runs n
                 WHERE n.org_id = r.org_id AND n.alert_group_id = r.alert_group_id
                   AND n.generation > r.generation), '9999-12-31 00:00:00+00')::timestamptz AS run_superseded_at
FROM pages p
LEFT JOIN escalation_runs r ON r.org_id = p.org_id AND r.id = p.escalation_run_id
LEFT JOIN escalation_chains c ON c.org_id = r.org_id AND c.id = r.chain_id
LEFT JOIN notification_rule_runs rr ON rr.org_id = p.org_id AND rr.id = p.notification_rule_run_id
WHERE p.org_id = @org_id AND p.id = @id AND p.alert_group_id = @alert_group_id
FOR NO KEY UPDATE OF p;

-- ReachPageUsers marks delivered the people of a Page still pending whom a delivered Thread reply mentioned.
-- name: ReachPageUsers :many
UPDATE page_users
SET outcome = 'delivered'
WHERE org_id = @org_id AND page_id = @page_id AND outcome = 'pending' AND user_id = ANY(@user_ids::bigint[])
RETURNING user_id;

-- MissPageUsers marks not_delivered, with the reason not_delivered, the people of a Page still pending once every
-- Thread reply of it ended without reaching them.
-- name: MissPageUsers :many
UPDATE page_users
SET outcome = 'not_delivered', reason = 'not_delivered'
WHERE org_id = @org_id AND page_id = @page_id AND outcome = 'pending'
RETURNING user_id;

-- CountPageUsers counts the people of a Page and those it reached.
-- name: CountPageUsers :one
SELECT count(*)::bigint AS total, count(*) FILTER (WHERE outcome = 'delivered')::bigint AS delivered
FROM page_users
WHERE org_id = @org_id AND page_id = @page_id;

-- EndPage ends a Page with its outcome.
-- name: EndPage :exec
UPDATE pages
SET state = @state, reason = sqlc.narg('reason'), ended_at = @now::timestamptz
WHERE org_id = @org_id AND id = @id AND state = 'pending';

-- The Assignees of Alert Groups (C-32.FR-12, schema.md §4.9): per run of a chain, the people its latest step Paging
-- people by name reached; only the dispatcher writes them, and only while the Alert Group is firing.

-- ListChainAssignees includes previous runs of the same chain on this Alert Group. Once a chain is deleted, its
-- chain_id is null. Use the identity kept at deletion, never a name or two null references.
-- name: ListChainAssignees :many
SELECT a.escalation_run_id, a.user_id, a.run_step_seq, a.team_id, a.since
FROM alert_group_assignees a
JOIN escalation_runs r ON r.org_id = a.org_id AND r.alert_group_id = a.alert_group_id AND r.id = a.escalation_run_id
WHERE a.org_id = @org_id AND a.alert_group_id = @alert_group_id
  AND (a.escalation_run_id = @escalation_run_id OR r.chain_id = sqlc.narg('chain_id')
       OR (r.chain_id IS NULL AND r.sources->0->>'deleted_chain_id' = (
           SELECT current_run.sources->0->>'deleted_chain_id' FROM escalation_runs current_run
           WHERE current_run.org_id = @org_id AND current_run.alert_group_id = @alert_group_id
             AND current_run.id = @escalation_run_id)))
ORDER BY r.generation, a.user_id;

-- UpsertAssignee makes a person an Assignee of a run, or moves an Assignee to the step that reached them again,
-- keeping since when they are one.
-- name: UpsertAssignee :exec
INSERT INTO alert_group_assignees (org_id, alert_group_id, escalation_run_id, step_number, run_step_seq, user_id,
                                   team_id, since)
VALUES (@org_id, @alert_group_id, @escalation_run_id, @step_number, sqlc.narg('run_step_seq'), @user_id,
        sqlc.narg('team_id'), @since)
ON CONFLICT (alert_group_id, escalation_run_id, user_id)
DO UPDATE SET step_number = EXCLUDED.step_number, run_step_seq = EXCLUDED.run_step_seq;

-- DeleteRunAssigneesExcept removes the Assignees of the current run other than @keep and those of earlier runs
-- of its chain. The people reached again in this run get rows of the new run with their original since.
-- name: DeleteRunAssigneesExcept :exec
DELETE FROM alert_group_assignees
WHERE org_id = @org_id AND alert_group_id = @alert_group_id
  AND ((escalation_run_id = @escalation_run_id AND NOT (user_id = ANY(@keep::bigint[])))
       OR escalation_run_id = ANY(@previous_runs::bigint[]));

-- DeleteGroupAssignees removes every Assignee of an Alert Group: Acknowledge, Snooze and Resolve clear them.
-- name: DeleteGroupAssignees :execrows
DELETE FROM alert_group_assignees
WHERE org_id = @org_id AND alert_group_id = @alert_group_id;

-- ListGroupAssignees lists the Assignees of the firing ones of Alert Groups by internal ids, by chain in the order the
-- runs started, then in the order they became Assignees: only a firing Alert Group has Assignees, and the rows a
-- replica without migration 0050 left after an acknowledgement never show.
-- name: ListGroupAssignees :many
SELECT a.alert_group_id, a.escalation_run_id, a.user_id, a.team_id, a.since
FROM alert_group_assignees a
JOIN alert_groups g ON g.org_id = a.org_id AND g.id = a.alert_group_id AND g.status = 'firing'
WHERE a.org_id = @org_id AND a.alert_group_id = ANY(@alert_group_ids::bigint[])
ORDER BY a.alert_group_id, a.escalation_run_id, a.since, a.user_id;

-- Kept back (C-34.FR-6 to FR-9, FR-13, FR-21): alert_groups.kept_back and the Maintenance windows that keep an Alert
-- Group back, alert_group_maintenance_windows, which only the dispatcher writes, on the locked Alert Group.

-- DeleteGroupMaintenanceWindows removes the windows of an Alert Group other than @keep: those that no longer keep it
-- back, or every one at its release. It returns how many it removed.
-- name: DeleteGroupMaintenanceWindows :execrows
DELETE FROM alert_group_maintenance_windows
WHERE org_id = @org_id AND alert_group_id = @alert_group_id AND NOT (maintenance_window_id = ANY(@keep::bigint[]));

-- AddGroupMaintenanceWindows records the windows that keep an Alert Group back, those it has already kept, and returns
-- how many it added.
-- name: AddGroupMaintenanceWindows :execrows
INSERT INTO alert_group_maintenance_windows (org_id, alert_group_id, maintenance_window_id)
SELECT @org_id, @alert_group_id, w
FROM unnest(@window_ids::bigint[]) AS w
ON CONFLICT (alert_group_id, maintenance_window_id) DO NOTHING;

-- ListKeptBackWindows lists the windows that keep an Alert Group back, in id order, with what decides whether each
-- still keeps anything back at @now, the business clock, and whether its object was deleted, which closed it: the
-- cause of a release names the first that no longer does (C-34.FR-13).
-- name: ListKeptBackWindows :many
SELECT w.id, w.starts_at, w.ends_at, w.closed_at, w.released_at,
       (coalesce(i.deleted_at, r.deleted_at, t.deleted_at) IS NOT NULL)::boolean AS object_deleted
FROM alert_group_maintenance_windows k
JOIN maintenance_windows w ON w.org_id = k.org_id AND w.id = k.maintenance_window_id
LEFT JOIN integrations i ON i.org_id = w.org_id AND i.id = w.integration_id
LEFT JOIN routes r ON r.org_id = w.org_id AND r.id = w.route_id
LEFT JOIN teams t ON t.org_id = w.org_id AND t.id = w.team_id
WHERE k.org_id = @org_id AND k.alert_group_id = @alert_group_id
ORDER BY w.id;

-- ListGroupsMaintenanceWindows names the windows that keep the Alert Groups of @alert_group_ids back, with their object
-- and span, for their reads, each Alert Group's in id order.
-- name: ListGroupsMaintenanceWindows :many
SELECT k.alert_group_id, w.id, w.public_id, w.object_type, w.starts_at, w.ends_at,
       coalesce(i.public_id, r.public_id, t.public_id)::text AS object_public_id,
       coalesce(i.name, r.name, t.name)::text AS object_name
FROM alert_group_maintenance_windows k
JOIN maintenance_windows w ON w.org_id = k.org_id AND w.id = k.maintenance_window_id
LEFT JOIN integrations i ON i.org_id = w.org_id AND i.id = w.integration_id
LEFT JOIN routes r ON r.org_id = w.org_id AND r.id = w.route_id
LEFT JOIN teams t ON t.org_id = w.org_id AND t.id = w.team_id
WHERE k.org_id = @org_id AND k.alert_group_id = ANY(@alert_group_ids::bigint[])
ORDER BY k.alert_group_id, w.id;

-- ListWindowRefs names the Maintenance windows of the Timeline entries by id, with their object and span; a window
-- deleted since is not listed.
-- name: ListWindowRefs :many
SELECT w.id, w.public_id, w.object_type, w.starts_at, w.ends_at,
       coalesce(i.public_id, r.public_id, t.public_id)::text AS object_public_id,
       coalesce(i.name, r.name, t.name)::text AS object_name
FROM maintenance_windows w
LEFT JOIN integrations i ON i.org_id = w.org_id AND i.id = w.integration_id
LEFT JOIN routes r ON r.org_id = w.org_id AND r.id = w.route_id
LEFT JOIN teams t ON t.org_id = w.org_id AND t.id = w.team_id
WHERE w.org_id = @org_id AND w.id = ANY(@ids::bigint[]);

-- The walks of a Maintenance window's work rows (C-34.FR-8, FR-16, schema.md §5): a keep_back row walks the open
-- Alert Groups that the window's object covers, published or not, and a release row those that
-- alert_group_maintenance_windows lists for the window, each by id after a cursor, a batch at a time.

-- ListCoveredRouteGroupsAfter lists, by id after a cursor, a batch of the open Alert Groups of the Route @route_id,
-- those moved to it included.
-- name: ListCoveredRouteGroupsAfter :many
SELECT g.id
FROM alert_groups g
WHERE g.org_id = @org_id AND g.route_id = @route_id AND g.status <> 'resolved' AND g.id > @after_id
ORDER BY g.id
LIMIT @lim;

-- ListCoveredIntegrationGroupsAfter lists, by id after a cursor, a batch of the open Alert Groups with an Alert of the
-- Integration @integration_id: those whose Integrations it is among, and those of the built-in Integration with an
-- Internal alert whose integration label names it by its public_id (C-34.FR-22).
-- name: ListCoveredIntegrationGroupsAfter :many
SELECT g.id
FROM alert_groups g
WHERE g.org_id = @org_id AND g.status <> 'resolved' AND g.id > @after_id
  AND (g.integration_ids @> ARRAY[@integration_id::bigint]
       OR (g.integration_ids && ARRAY(SELECT b.id FROM integrations b WHERE b.org_id = @org_id AND b.builtin)
           AND EXISTS (SELECT 1
                       FROM alert_group_alerts m
                       JOIN alerts a ON a.org_id = m.org_id AND a.id = m.alert_id
                       JOIN integrations b ON b.org_id = a.org_id AND b.id = a.integration_id
                       WHERE m.org_id = @org_id AND m.alert_group_id = g.id AND b.builtin
                         AND a.labels ->> 'integration' = @integration_public_id::text)))
ORDER BY g.id
LIMIT @lim;

-- ListCoveredTeamGroupsAfter lists, by id after a cursor, a batch of the open Alert Groups with the Team @team_id among
-- their Teams, from alert_group_teams_team_idx.
-- name: ListCoveredTeamGroupsAfter :many
SELECT t.alert_group_id
FROM alert_group_teams t
JOIN alert_groups g ON g.org_id = t.org_id AND g.id = t.alert_group_id
WHERE t.org_id = @org_id AND t.team_id = @team_id AND t.alert_group_id > @after_id AND g.org_id = @org_id
  AND g.status <> 'resolved'
ORDER BY t.alert_group_id
LIMIT @lim;

-- ListKeptBackGroupsAfter lists, by id after a cursor, a batch of the Alert Groups, open or resolved, that the window
-- @maintenance_window_id keeps back, from alert_group_maintenance_windows_window_idx.
-- name: ListKeptBackGroupsAfter :many
SELECT k.alert_group_id
FROM alert_group_maintenance_windows k
WHERE k.org_id = @org_id AND k.maintenance_window_id = @maintenance_window_id AND k.alert_group_id > @after_id
ORDER BY k.alert_group_id
LIMIT @lim;

-- WindowKeepsBack asks whether any Alert Group still lists the window @maintenance_window_id among the windows that
-- keep it back: the last batch of a release row of a released window deletes the row only when none does.
-- name: WindowKeepsBack :one
SELECT EXISTS (
    SELECT 1
    FROM alert_group_maintenance_windows k
    WHERE k.org_id = @org_id AND k.maintenance_window_id = @maintenance_window_id
)::boolean;

-- AttachmentUpgradeInProgress checks the installation's replica records before a single or bulk Attach.
-- As in the Keyring's ListLiveReplicas, @live_since is on the real clock.
-- name: AttachmentUpgradeInProgress :one
SELECT EXISTS (
    SELECT 1
    FROM replicas
    WHERE replicas.refreshed_at > @live_since AND NOT supports_attachments
    UNION ALL
    SELECT 1 FROM attachment_drain WHERE attachment_drain.refreshed_at > @live_since
)::boolean;

-- CountAttachedGroups counts the Alert Groups attached to the main Alert Group @id (C-37.FR-2, FR-16), from
-- alert_groups_attached_to_idx: under the lock of the main Alert Group, which every Attach to it takes first, the count
-- holds until the transaction ends.
-- name: CountAttachedGroups :one
SELECT count(*)::bigint
FROM alert_groups
WHERE org_id = @org_id AND attached_to_id = @id::bigint;

-- ListAttachedGroups lists the Alert Groups attached to the main Alert Group @id, by id, from
-- alert_groups_attached_to_idx: under the lock of the main Alert Group, which every Attach and Detach of one of them
-- takes first, the list holds until the transaction ends (C-37.FR-3, FR-5).
-- name: ListAttachedGroups :many
SELECT id
FROM alert_groups
WHERE org_id = @org_id AND attached_to_id = @id::bigint
ORDER BY id;

-- ListAttachedGroupsOf lists the Alert Groups attached to any of the main Alert Groups @ids, by id, each with its main
-- Alert Group, from alert_groups_attached_to_idx: a batch of a window's moments reads them once for the main Alert
-- Groups it changes, under their locks, which every Attach and Detach of one of them takes first, so that the list
-- holds until the transaction ends (C-37.FR-3, FR-7). The page queries read attached_count themselves (FR-13).
-- name: ListAttachedGroupsOf :many
SELECT id, attached_to_id::bigint AS attached_to_id
FROM alert_groups
WHERE org_id = @org_id AND attached_to_id = ANY(@ids::bigint[])
ORDER BY id;

-- PeekAttachedTo reads, without a lock, the main Alert Group an Alert Group is attached to, 0 for none: a Detach locks
-- that main Alert Group first and then the Alert Group, and checks again (C-37.FR-3).
-- name: PeekAttachedTo :one
SELECT coalesce(attached_to_id, 0)::bigint
FROM alert_groups
WHERE org_id = @org_id AND id = @id;

-- ListTimelineGroups names the other Alert Groups of the Timeline entries of Attach and Detach by id, with their
-- titles, and the main Alert Groups of a page of the list (attached_to, resolved_with); an Alert Group summary
-- retention deleted is missing.
-- name: ListTimelineGroups :many
SELECT id, public_id, number, title
FROM alert_groups
WHERE org_id = @org_id AND id = ANY(@ids::bigint[]);

-- A stopped direct message ends only the Page, leaving the person's outcome pending.
-- name: EndDroppedDirectPages :execrows
UPDATE pages SET state = 'not_delivered', ended_at = @at::timestamptz
WHERE org_id = @org_id AND alert_group_id = @alert_group_id AND id = ANY(@ids::bigint[])
  AND kind = 'direct_message' AND state = 'pending';

-- The phase lock precedes the choice of presentation. A transaction that
-- waited for the switch reads the committed phase under READ COMMITTED.
-- name: StartPresentation :one
SELECT (phase = 'backfill')::boolean AS legacy
FROM message_profile_upgrade
WHERE org_id = @org_id
FOR KEY SHARE;

-- name: LockPresentationBatch :one
-- One batch per Organization on any replica. The lock is compatible with source
-- writers' KEY SHARE locks. A crash releases it with the uncommitted checkpoint.
SELECT u.org_id FROM message_profile_upgrade u
WHERE u.org_id = @org_id AND u.phase = 'backfill'
  AND EXISTS (SELECT FROM message_profile_dirty d WHERE d.org_id = @org_id)
FOR NO KEY UPDATE OF u SKIP LOCKED;

-- name: NextPresentationSource :one
-- Reconcile common inputs even if groups keep arriving. The primary
-- key supplies both the priority and the oldest ID within that source.
SELECT d.source, d.source_id, d.revision, d.after_group_id
FROM message_profile_dirty d WHERE d.org_id = @org_id
  AND d.source = coalesce((SELECT x.source FROM message_profile_dirty x
                           WHERE x.org_id = @org_id AND x.source IN ('organization', 'route')
                           ORDER BY x.source LIMIT 1), 'group')
ORDER BY d.source_id LIMIT 1;

-- name: PresentationGroups :many
-- The retention worker may delete a summary. Protect only the ids in this batch.
SELECT g.id FROM alert_groups g
LEFT JOIN alert_group_presentations p ON p.org_id = @org_id AND p.alert_group_id = g.id
WHERE g.org_id = @org_id AND g.id > @after_group_id AND (p.legacy OR p.alert_group_id IS NULL)
  AND (@source::text = 'organization' OR (@source::text = 'route' AND g.route_id = @source_id)
       OR (@source::text = 'group' AND g.id = @source_id))
ORDER BY g.id
LIMIT @batch_size
FOR KEY SHARE OF g;

-- name: PresentationInputs :one
-- One MVCC snapshot supplies all channels, including future Destinations.
-- Both the document and its revisions come from these very same tuples.
SELECT r.id AS route_id, r.public_id AS route_public_id, r.version AS route_revision,
       r.language, r.snooze_durations_seconds, r.template_root_message, r.template_line, r.template_ack_timeout_notice,
       r.message_layout, r.message_labels, r.group_key, r.message_overrides,
       o.version AS organization_revision, o.time_zone, o.workday_start, o.week_start, o.severity_label,
       o.team_label, o.instance_labels, o.message_status_styles, o.message_label_exclusions,
       p.public_id AS profile_id, p.version AS profile_revision, p.content_revision, p.format_version, p.document,
       p.system_key,
       ARRAY(SELECT l.public_id FROM link_rules l WHERE l.org_id = @org_id ORDER BY l.id)::text[] AS rule_ids
FROM alert_groups g
JOIN routes r ON r.org_id = @org_id AND r.id = g.route_id
JOIN organizations o ON o.id = @org_id
JOIN message_profiles p ON p.org_id = @org_id AND
    CASE WHEN @legacy::boolean THEN p.system_key = 'compact'
    ELSE p.id = coalesce(r.message_profile_id, o.default_message_profile_id) END
WHERE g.org_id = @org_id AND g.id = @alert_group_id;

-- name: SavePresentation :exec
INSERT INTO alert_group_presentations
    (org_id, alert_group_id, legacy, route_id, route_revision, organization_revision,
     profile_id, profile_revision, content_revision, format_version, document)
VALUES (@org_id, @alert_group_id, @legacy, @route_id, @route_revision, @organization_revision,
        @profile_id, @profile_revision, @content_revision, @format_version, @document)
ON CONFLICT (org_id, alert_group_id) DO UPDATE SET
    route_id = excluded.route_id, route_revision = excluded.route_revision,
    organization_revision = excluded.organization_revision, profile_id = excluded.profile_id,
    profile_revision = excluded.profile_revision, content_revision = excluded.content_revision,
    format_version = excluded.format_version, document = excluded.document
WHERE alert_group_presentations.org_id = @org_id AND alert_group_presentations.legacy AND excluded.legacy
  AND (alert_group_presentations.route_id, alert_group_presentations.route_revision,
       alert_group_presentations.organization_revision, alert_group_presentations.document)
      IS DISTINCT FROM (excluded.route_id, excluded.route_revision, excluded.organization_revision, excluded.document);

-- name: CheckpointPresentation :exec
-- Never acknowledge a change committed during the batch. Its new revision
-- restarts the sweep, including rows already copied under the earlier revision.
WITH completed AS (
    DELETE FROM message_profile_dirty
    WHERE org_id = @org_id AND source = @source AND source_id = @source_id AND revision = @revision
      AND @finished::boolean
)
UPDATE message_profile_dirty d SET after_group_id = @after_group_id
WHERE d.org_id = @org_id AND d.source = @source AND d.source_id = @source_id AND d.revision = @revision
  AND NOT @finished::boolean;

-- The Route lock taken by a save or a move precedes this lock. An Organization
-- save takes all the Route locks in ID order. Grouping and Unresolve hold a
-- shared lock on the Route before they open or reopen a group.
-- name: LockPresentationRoutes :exec
SELECT id FROM routes
WHERE org_id = @org_id AND deleted_at IS NULL
ORDER BY id FOR NO KEY UPDATE;

-- Serialize saves, transfers and claims before locking group or queue rows.
-- KEY SHARE by ordinary writers remains compatible. A pending upgrade or a
-- mixed installation still runs the preceding walk.
-- name: LockPresentationWork :one
SELECT org_id FROM message_profile_upgrade
WHERE org_id = @org_id
FOR NO KEY UPDATE;

-- name: PresentationRecipients :many
-- Use the dispatcher's main-before-attached order. A resolution while
-- waiting for a lock rechecks the open predicate under READ COMMITTED.
SELECT g.id, g.route_id, g.group_key_labels, coalesce(p.legacy, true)::boolean AS legacy,
       coalesce(c.desired_revision, 0)::bigint AS revision, coalesce(c.document, p.document)::jsonb AS document
FROM alert_groups g
LEFT JOIN alert_group_presentations p ON p.org_id = @org_id AND p.alert_group_id = g.id
LEFT JOIN alert_group_presentation_changes c ON c.org_id = @org_id AND c.alert_group_id = g.id
WHERE g.org_id = @org_id AND (@route_id::bigint = 0 OR g.route_id = @route_id)
  AND g.status <> 'resolved'
ORDER BY coalesce(g.attached_to_id, g.id), g.attached_to_id IS NOT NULL, g.id
FOR NO KEY UPDATE OF g;

-- name: RememberDisplayGroupKey :execrows
-- The save holds the same locks as SavePresentationChange. Preserve all
-- pending fields and progress when only the display input has changed.
INSERT INTO alert_group_presentation_changes
    (org_id, alert_group_id, work_route_id, desired_revision, fields, document)
VALUES (@org_id, @alert_group_id, @work_route_id, 0, '{}', @document::jsonb)
ON CONFLICT (org_id, alert_group_id) DO UPDATE SET document = excluded.document
WHERE alert_group_presentation_changes.org_id = @org_id
  AND alert_group_presentation_changes.desired_revision = @revision::bigint;

-- name: SavePresentationChange :execrows
INSERT INTO alert_group_presentation_changes
    (org_id, alert_group_id, work_route_id, desired_revision, fields, document)
VALUES (@org_id, @alert_group_id, @work_route_id, @revision::bigint, @fields::jsonb, @document::jsonb)
ON CONFLICT (org_id, alert_group_id) DO UPDATE SET
    work_route_id = excluded.work_route_id, desired_revision = excluded.desired_revision,
    fields = alert_group_presentation_changes.fields || excluded.fields, document = excluded.document
WHERE alert_group_presentation_changes.org_id = @org_id
  AND alert_group_presentation_changes.desired_revision + 1 = excluded.desired_revision;

-- name: EffectivePresentation :one
SELECT coalesce(c.document, p.document)::jsonb AS document, coalesce(c.desired_revision, 0)::bigint AS revision,
       p.profile_id, p.content_revision, p.legacy, p.format_version,
       coalesce(c.fields->'/message_labels'->>'reset' = 'true', false)::boolean AS labels_reset,
       (EXISTS (SELECT FROM profile_template_failures f
                WHERE f.org_id = @org_id AND f.alert_group_id = p.alert_group_id
                  AND (f.slot <> 'profile' OR f.since IS NOT NULL))
        OR EXISTS (SELECT FROM profile_template_results t
                   WHERE t.org_id = @org_id AND t.alert_group_id = p.alert_group_id))::boolean AS tracked
FROM alert_group_presentations p
LEFT JOIN alert_group_presentation_changes c ON c.org_id = @org_id AND c.alert_group_id = p.alert_group_id
WHERE p.org_id = @org_id AND p.alert_group_id = @alert_group_id
  AND EXISTS (SELECT FROM message_profile_upgrade u
              WHERE u.org_id = @org_id AND u.phase = 'active');

-- name: WakePresentationRoute :exec
-- LockPresentationWork serializes this insert with the last batch, even
-- when the existing row has already been leased. Never invalidate its lease.
INSERT INTO open_group_updates (org_id, kind, route_id, requested_at, presentation_work)
SELECT @org_id, @kind::text, @route_id::bigint, @requested_at::timestamptz, true
WHERE NOT EXISTS (SELECT FROM open_group_updates u
    WHERE u.org_id = @org_id AND u.route_id = @route_id AND u.presentation_work);

-- name: NotifyPresentationWork :exec
SELECT pg_notify('muster_open_group_updates', '');

-- name: PendingPresentationChanges :many
-- LockPresentationWork excludes moves and new saves. The dispatcher then
-- takes the Alert Group locks, including attached groups, in its own order.
SELECT c.alert_group_id, c.desired_revision,
       (coalesce((c.fields->'/team_label'->>'revision')::bigint, 0) > c.applied_revision)::boolean AS evaluate_teams
FROM alert_group_presentation_changes c
JOIN alert_groups g ON g.org_id = @org_id AND g.id = c.alert_group_id
WHERE c.org_id = @org_id AND c.work_route_id = @route_id AND g.route_id = @route_id
  AND c.applied_revision < c.desired_revision
ORDER BY c.alert_group_id LIMIT @lim;

-- name: FinishPresentationChange :execrows
UPDATE alert_group_presentation_changes SET applied_revision = @revision::bigint
WHERE org_id = @org_id AND alert_group_id = @alert_group_id AND work_route_id = @route_id
  AND desired_revision = @revision AND applied_revision < @revision;

-- name: TransferPresentationWork :execrows
UPDATE alert_group_presentation_changes c SET work_route_id = @to_route_id::bigint
FROM alert_groups g
WHERE c.org_id = @org_id AND c.work_route_id = @from_route_id
  AND g.org_id = @org_id AND g.id = c.alert_group_id
  AND g.moved_from_route_id = @from_route_id AND g.route_id = @to_route_id
  AND c.applied_revision < c.desired_revision;

-- name: PresentationCandidate :one
-- Keep the retained summary scan and exclusive lock out of the normal
-- poll while an earlier reader is live or the safety interval is open.
-- A few newly pinned groups can be reconciled in the final transaction.
-- Sample at most five IDs even on an installation with a large backlog.
SELECT u.phase, u.claim_revision,
       (u.phase = 'backfill' AND u.writer_since IS NOT NULL
        AND u.writer_since <= @live_since::timestamptz
        AND EXISTS (SELECT FROM message_profile_drain d
                    WHERE d.registered AND d.refreshed_at <= @live_since)
        AND EXISTS (SELECT FROM replicas r WHERE r.replica_id = @replica_id::text
                    AND r.message_profile_phase >= 2 AND r.refreshed_at > @live_since)
        AND NOT EXISTS (SELECT FROM replicas r
                        WHERE r.message_profile_phase < 2 AND r.refreshed_at > @live_since)
        AND (SELECT count(*) <= 4 AND coalesce(bool_and(t.source = 'group' AND p.alert_group_id IS NOT NULL), true)
             FROM (SELECT d.source, d.source_id FROM message_profile_dirty d
                   WHERE d.org_id = @org_id LIMIT 5) t
             LEFT JOIN alert_group_presentations p ON p.org_id = @org_id AND p.alert_group_id = t.source_id)
       )::boolean AS eligible
FROM message_profile_upgrade u
WHERE u.org_id = @org_id;

-- name: RepairPresentationGap :execrows
-- Do the anti-join without the exclusive phase lock. Every concurrent
-- insertion or removal of a retained group's document leaves either a
-- complete pin or a dirty checkpoint. Repair a pre-existing hole by
-- restarting the bounded sweep, never by copying all groups at once.
WITH gap AS (
    SELECT g.org_id
    FROM alert_groups g
    JOIN message_profile_upgrade u ON u.org_id = @org_id AND u.phase = 'backfill'
    WHERE g.org_id = @org_id AND NOT EXISTS (
        SELECT FROM alert_group_presentations p WHERE p.org_id = @org_id AND p.alert_group_id = g.id)
      AND NOT EXISTS (SELECT FROM message_profile_dirty d
                      WHERE d.org_id = @org_id AND d.source = 'group' AND d.source_id = g.id)
    LIMIT 1 FOR KEY SHARE OF u
)
INSERT INTO message_profile_dirty (org_id, source, source_id)
SELECT @org_id::bigint, 'organization', @org_id::bigint FROM gap
ON CONFLICT (org_id, source, source_id) DO UPDATE
SET revision = message_profile_dirty.revision + 1, after_group_id = 0
WHERE message_profile_dirty.org_id = @org_id;

-- name: RetainedPresentationClaims :one
-- An outstanding call can have a lease after the row leaves the
-- pending index. Read history before locking the phase. The claim
-- revision was read before this snapshot. Keep at most one
-- deadline per live owner and never take the lock with unknown owners.
WITH held AS (
    SELECT d.lease_owner, d.lease_until FROM deliveries d
    WHERE d.org_id = @org_id AND d.state <> 'pending' AND d.lease_until > @real_now::timestamptz
    UNION ALL SELECT t.lease_owner, t.lease_until FROM thread_replies t
    WHERE t.org_id = @org_id AND t.state NOT IN ('pending','collecting') AND t.lease_until > @real_now
), owners AS (
    SELECT coalesce(h.lease_owner, '') AS owner, max(h.lease_until) AS deadline FROM held h GROUP BY h.lease_owner
)
SELECT coalesce(jsonb_object_agg(o.owner, o.deadline) FILTER (WHERE r.replica_id IS NOT NULL), '{}')::jsonb AS retained,
       coalesce(bool_and(r.replica_id IS NOT NULL), true)::boolean AS supported
FROM owners o LEFT JOIN replicas r ON r.replica_id = o.owner AND o.owner <> ''
    AND r.refreshed_at > @live_since::timestamptz AND r.message_profile_phase >= 2;

-- name: LockPresentationActivation :one
-- This must be a separate statement from ActivatePresentations. A prior
-- writer can commit after the snapshot taken by this command. Queue
-- behind short writers, with a local lock timeout for a long transaction.
SELECT org_id FROM message_profile_upgrade WHERE org_id = @org_id AND phase = 'backfill'
FOR UPDATE;

-- name: PresentationActivationTail :many
-- No source writer can finish while the activation lock is held. Read
-- at most one more ID than the limit. A common source or a larger set
-- always goes through ordinary preparation batches outside this lock.
SELECT d.source, d.source_id, d.revision, (g.id IS NOT NULL)::boolean AS retained
FROM message_profile_dirty d
LEFT JOIN alert_groups g ON g.org_id = @org_id AND g.id = d.source_id
WHERE d.org_id = @org_id LIMIT 5;

-- name: ActivatePresentations :execrows
-- Registration, removal and every protected write take KEY SHARE before
-- commit. Read pending work through its partial indexes. The retained
-- deadlines still describe all other states only at the same revision.
WITH live AS (
    SELECT replica_id, message_profile_phase FROM replicas WHERE refreshed_at > @live_since::timestamptz
), claims AS (
    SELECT d.lease_owner, false AS ingest FROM deliveries d
    WHERE d.org_id = @org_id AND d.state = 'pending' AND d.lease_until > @real_now::timestamptz
    UNION ALL SELECT t.lease_owner, false FROM thread_replies t
    WHERE t.org_id = @org_id AND t.state IN ('pending','collecting') AND t.lease_until > @real_now
    UNION ALL SELECT c.key, false FROM jsonb_each_text(@retained::jsonb) c WHERE c.value::timestamptz > @real_now
    UNION ALL SELECT w.leased_by, false FROM open_group_updates w WHERE w.org_id = @org_id AND w.lease_until > @real_now
    UNION ALL SELECT m.lease_owner, false FROM timers m WHERE m.org_id = @org_id AND m.lease_until > @real_now
    UNION ALL SELECT i.lease_owner, true FROM ingest_claims i WHERE i.org_id = @org_id AND i.lease_until > @real_now
)
UPDATE message_profile_upgrade u SET phase = 'active'
WHERE u.org_id = @org_id AND u.phase = 'backfill'
  AND u.claim_revision = @claim_revision::bigint
  AND jsonb_typeof(@retained::jsonb) = 'object'
  AND current_setting('muster.message_profile_writer', true) = '2'
  AND u.writer_since <= @live_since
  AND EXISTS (SELECT FROM message_profile_drain d WHERE d.registered AND d.refreshed_at <= @live_since)
  AND EXISTS (SELECT FROM live WHERE replica_id = @replica_id::text AND message_profile_phase >= 2)
  AND NOT EXISTS (SELECT FROM live WHERE message_profile_phase < 2)
  AND NOT EXISTS (SELECT FROM message_profile_dirty d WHERE d.org_id = @org_id)
  AND NOT EXISTS (SELECT FROM open_group_updates w
                  WHERE w.org_id = @org_id AND NOT w.presentation_work
                    AND w.kind IN ('route_message_labels', 'route_message_settings', 'organization_message_settings'))
  AND NOT EXISTS (SELECT FROM claims c WHERE NOT EXISTS (
      SELECT FROM live r WHERE r.message_profile_phase >= 2 AND r.replica_id <> ''
        AND (c.lease_owner = r.replica_id OR (c.ingest AND c.lease_owner = r.replica_id || '/stale-scan'))));

-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

-- Messages (C-12): the reads a message is rendered from — through the caller's transaction at the dispatcher's
-- re-render step — the samples of dry runs and previews, and the template error state of a Route.

-- GetRenderGroup reads what a message of an Alert Group shows: the Alert Group, its Route with the Route's
-- templates, language, Snooze durations, template error, Group key, own "Labels in the message" and own message layout
-- (C-38.FR-2, null for Muster's default), the Organization's
-- time zone, start of the working day and first day of the week, which the labels of the Snooze presets name, its
-- severity and Team labels, from which the computed "Labels in the message" are made, and its Instance labels, and the
-- names of its Owner, of who snoozed it and of who resolved it; with them the names of its Teams, which its Root
-- message shows in the field Teams (C-25.FR-6), in the order they joined, deleted ones included with their name, and
-- whether it has Assignees, which ListRenderAssignees then lists. Its attachment (C-37.FR-10, FR-11): the main Alert
-- Group it is attached to, by public_id, number and title, which its line names, the first five numbers of the Alert
-- Groups attached to it and how many there are, which the line of a main Alert Group names, and the number of the main
-- Alert Group whose resolve resolved it (resolved_with_id), each read through the partial indexes of 0070. It reads
-- through the caller's transaction, so that a change the dispatcher made is seen before it commits.
-- name: GetRenderGroup :one
SELECT g.id, g.public_id, g.number, g.title, g.summary, g.description, g.status, g.severity_level, g.urgent,
       g.title_from_group_key, g.group_key_labels, g.resolved_at, g.acknowledged_at, g.resolve_reason_text,
       (g.status = 'firing' AND EXISTS (
           SELECT 1 FROM escalation_runs er
           WHERE er.org_id = g.org_id AND er.alert_group_id = g.id
             AND er.generation = g.chain_generation AND er.state = 'running'))::boolean AS escalating,

       g.group_key_values, g.common_labels, g.common_annotations, g.firing_alert_count, g.reopen_count,
       g.resolved_by_kind, g.resolve_reason, g.snooze_until, g.snooze_no_end, g.unclaimed, g.created_at,
       r.id AS route_id, r.public_id AS route_public_id, r.name AS route_name, r.language,
       r.snooze_durations_seconds, r.template_root_message, r.template_line, r.template_error_template,
       r.template_ack_timeout_notice, r.group_key AS route_group_key, r.message_labels, r.message_layout, o.time_zone,
       o.workday_start,
       o.week_start, o.severity_label, o.team_label, o.instance_labels,
       coalesce(ou.name, '')::text AS owner_name,
       coalesce(su.name, ss.name, '')::text AS snoozed_by_name,
       coalesce(ru.name, rs.name, '')::text AS resolved_by_name,
       (g.status = 'acknowledged'
        AND EXISTS (SELECT 1
                    FROM escalation_runs er
                    WHERE er.org_id = g.org_id AND er.alert_group_id = g.id AND er.generation = g.chain_generation
                      AND er.stop_command = 'acknowledge'))::boolean AS chains_stopped,
       ARRAY(SELECT t.name
             FROM alert_group_teams gt
             JOIN teams t ON t.org_id = gt.org_id AND t.id = gt.team_id
             WHERE gt.org_id = g.org_id AND gt.alert_group_id = g.id
             ORDER BY gt.joined_at, gt.team_id)::text[] AS team_names,
       EXISTS (SELECT 1
               FROM alert_group_assignees a
               WHERE a.org_id = g.org_id AND a.alert_group_id = g.id)::boolean AS has_assignees,
       coalesce(am.public_id, '')::text AS attached_to_public_id, coalesce(am.number, 0)::bigint AS attached_to_number,
       coalesce(am.title, '')::text AS attached_to_title,
       ARRAY(SELECT x.number
             FROM alert_groups x
             WHERE x.org_id = g.org_id AND x.attached_to_id = g.id
             ORDER BY x.number
             LIMIT 5)::bigint[] AS attached_numbers,
       (SELECT count(*)
        FROM alert_groups x
        WHERE x.org_id = g.org_id AND x.attached_to_id = g.id)::bigint AS attached_count,
       coalesce(rw.number, 0)::bigint AS resolved_with_number
FROM alert_groups g
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
JOIN organizations o ON o.id = g.org_id
LEFT JOIN alert_groups am ON am.org_id = g.org_id AND am.id = g.attached_to_id
LEFT JOIN alert_groups rw ON rw.org_id = g.org_id AND rw.id = g.resolved_with_id
LEFT JOIN users ou ON ou.org_id = g.org_id AND ou.id = g.owner_user_id
LEFT JOIN users su ON su.org_id = g.org_id AND su.id = g.snoozed_by_user_id
LEFT JOIN service_accounts ss ON ss.org_id = g.org_id AND ss.id = g.snoozed_by_service_account_id
LEFT JOIN users ru ON ru.org_id = g.org_id AND ru.id = g.resolved_by_user_id
LEFT JOIN service_accounts rs ON rs.org_id = g.org_id AND rs.id = g.resolved_by_service_account_id
WHERE g.org_id = @org_id AND g.id = @id;

-- ListRenderAssignees lists the Assignees of an Alert Group, which item 7 of its Root message names before an
-- acknowledgement (C-29.FR-1, C-32.FR-12): each person by id and display name with the name of the owning Team of
-- their chain, empty for none, by name and then Team, so that the line does not change with the order in which the
-- chains started or their replies were delivered.
-- name: ListRenderAssignees :many
SELECT a.user_id, u.name, coalesce(t.name, '')::text AS team_name
FROM alert_group_assignees a
JOIN users u ON u.org_id = a.org_id AND u.id = a.user_id
LEFT JOIN teams t ON t.org_id = a.org_id AND t.id = a.team_id
WHERE a.org_id = @org_id AND a.alert_group_id = @alert_group_id
ORDER BY u.name, a.user_id, team_name, a.escalation_run_id;

-- GetGroupIDByPublicID reads the internal id of an Alert Group by its public_id, for a preview or a test message, with
-- when it was resolved and retention.alert_details, after which the preview offers it no more (C-38.FR-11), and, while
-- Maintenance windows keep it back, the end that the mark of its Root messages names, as GetMaintenanceUntil of
-- internal/delivery reads it (C-34.FR-11): by object type, the earliest of the latest ends of the windows of each
-- object, and the latest of those; the zero time when none keeps it back.
-- name: GetGroupIDByPublicID :one
SELECT g.id, g.resolved_at, o.retention_alert_details_days,
       (SELECT coalesce(max(per_type.ends_at), '0001-01-01 00:00:00+00')
        FROM (SELECT per_object.object_type, min(per_object.ends_at) AS ends_at
              FROM (SELECT w.object_type, coalesce(w.integration_id, w.route_id, w.team_id) AS object_id,
                           max(w.ends_at) AS ends_at
                    FROM alert_group_maintenance_windows gw
                    JOIN maintenance_windows w ON w.org_id = gw.org_id AND w.id = gw.maintenance_window_id
                    WHERE gw.org_id = g.org_id AND gw.alert_group_id = g.id
                    GROUP BY w.object_type, coalesce(w.integration_id, w.route_id, w.team_id)) per_object
              GROUP BY per_object.object_type) per_type)::timestamptz AS maintenance_until
FROM alert_groups g
JOIN organizations o ON o.id = g.org_id
WHERE g.org_id = @org_id AND g.public_id = @public_id;

-- ListRenderAlerts lists the Alerts of an Alert Group that a message shows — those still firing in it and those
-- resolved in it, not those that moved on — firing first and newest first, at most lim of them, with how many there
-- are in all. The profile reader also checks for a later episode, even a
-- move. Keep the full legacy template context and its order unchanged.
-- name: ListRenderAlerts :many
SELECT m.alert_id, m.episode, a.fingerprint, a.labels, m.annotations, m.starts_at, m.ended_at, a.generator_url, m.state,
       (@check_latest::boolean AND EXISTS (
          SELECT FROM alert_group_alerts later
          WHERE later.org_id = @org_id AND later.alert_group_id = @alert_group_id
            AND later.alert_id = m.alert_id AND later.episode > m.episode
       ))::boolean AS superseded,
       count(*) OVER ()::bigint AS total
FROM alert_group_alerts m
JOIN alerts a ON a.org_id = m.org_id AND a.id = m.alert_id
WHERE m.org_id = @org_id AND m.alert_group_id = @alert_group_id AND m.state IN ('firing', 'resolved')
ORDER BY m.state = 'firing' DESC, m.starts_at DESC, m.id DESC
LIMIT @lim;

-- GetPreviewMembership counts all current Alerts before visibility and display limits.
-- Resolve the last N by a single boundary in Alert ID order. Return individual IDs only
-- for explicitly selected positions. Neither positions nor IDs cross the API boundary
-- on output. A moved latest episode never makes an earlier one eligible.
-- name: GetPreviewMembership :one
WITH latest AS (
    SELECT DISTINCT ON (m.alert_id) m.alert_id, m.state
    FROM alert_group_alerts m
    WHERE m.org_id = @org_id AND m.alert_group_id = @alert_group_id
    ORDER BY m.alert_id, m.episode DESC
), numbered AS MATERIALIZED (
    SELECT l.alert_id, l.state, row_number() OVER (ORDER BY l.alert_id) - 1 AS pos
    FROM latest l
    WHERE l.state IN ('firing', 'resolved')
), totals AS (
    SELECT count(*) FILTER (WHERE state = 'firing')::bigint AS firing,
           count(*) FILTER (WHERE state = 'resolved')::bigint AS resolved
    FROM numbered
)
SELECT t.firing, t.resolved,
       coalesce((SELECT n.alert_id FROM numbered n
                 WHERE n.pos = t.firing + t.resolved - @resolved_count::bigint), 0)::bigint AS resolved_from,
       ARRAY(SELECT n.alert_id FROM numbered n
             WHERE n.pos IN (SELECT unnest(@resolved_indices::bigint[]))
             ORDER BY n.pos)::bigint[] AS resolved_ids
FROM totals t;

-- ListPreviewAlerts reads a bounded prefix for explicit resizing (source_order) or
-- the C-12 sample for links and notices after a membership change. Apply the same
-- selection to the full aggregates and link owners below. A positive boundary means
-- a suffix, a non-NULL array an exact set (including empty). Zero and NULL together
-- keep the stored state, including for every ordinary render.
-- name: ListPreviewAlerts :many
WITH latest AS (
    SELECT DISTINCT ON (m.alert_id) m.id, m.alert_id, m.state, m.starts_at
    FROM alert_group_alerts m
    WHERE m.org_id = @org_id AND m.alert_group_id = @alert_group_id
    ORDER BY m.alert_id, m.episode DESC
), selected AS (
    SELECT l.id, l.alert_id, l.starts_at,
           CASE WHEN @preview_resolved_from::bigint > 0 THEN l.alert_id < @preview_resolved_from
                WHEN @preview_resolved_ids::bigint[] IS NULL THEN l.state = 'firing'
                ELSE l.alert_id NOT IN (SELECT unnest(@preview_resolved_ids::bigint[])) END AS firing
    FROM latest l
    WHERE l.state IN ('firing', 'resolved')
), sample AS (
    SELECT s.id, s.alert_id, s.firing, s.starts_at
    FROM selected s
    ORDER BY CASE WHEN @source_order::boolean THEN s.alert_id END, s.firing DESC, s.starts_at DESC, s.id DESC
    LIMIT @lim
)
SELECT s.alert_id, m.episode, i.public_id AS integration_id, a.fingerprint, a.labels,
       m.annotations, a.generator_url, s.starts_at, m.ended_at, s.firing::boolean AS firing
FROM sample s
JOIN alert_group_alerts m ON m.org_id = @org_id AND m.alert_group_id = @alert_group_id AND m.id = s.id
JOIN alerts a ON a.org_id = @org_id AND a.id = s.alert_id
JOIN integrations i ON i.org_id = @org_id AND i.id = a.integration_id
ORDER BY CASE WHEN @source_order::boolean THEN s.alert_id END, s.firing DESC, s.starts_at DESC, s.id DESC;

-- ListProfileLinkOwners is needed only for missing pairs beyond ListRenderAlerts.
-- Resolve all pairs together in the same order as that read. As in GetProfileAlerts,
-- remove superseded memberships before filtering by state. Sort IDs, not labels or
-- annotations, and transfer an owner's labels only once across all matching keys.
-- name: ListProfileLinkOwners :many
WITH latest AS (
    SELECT DISTINCT ON (m.alert_id) m.alert_id, m.episode, m.state, m.starts_at, m.id
    FROM alert_group_alerts m
    WHERE m.org_id = @org_id AND m.alert_group_id = @alert_group_id
    ORDER BY m.alert_id, m.episode DESC
), selected AS (
    SELECT l.id, l.alert_id, l.episode, l.starts_at,
           CASE WHEN @preview_resolved_from::bigint > 0 THEN l.alert_id < @preview_resolved_from
                WHEN @preview_resolved_ids::bigint[] IS NULL THEN l.state = 'firing'
                ELSE l.alert_id NOT IN (SELECT unnest(@preview_resolved_ids::bigint[])) END AS firing
    FROM latest l
    WHERE l.state IN ('firing', 'resolved')
), first_match AS (
    SELECT DISTINCT ON (l.key, l.value) l.key, m.alert_id, m.episode, m.firing, m.starts_at, m.id
    FROM selected m
    JOIN alerts a ON a.org_id = @org_id AND a.id = m.alert_id
    CROSS JOIN LATERAL jsonb_each_text(a.labels) AS l(key, value)
    JOIN jsonb_to_recordset(@pairs::jsonb) AS p(key text, value text)
      ON p.key = l.key AND p.value = l.value
    WHERE m.firing OR @show_resolved::boolean
    ORDER BY l.key, l.value, m.firing DESC, m.starts_at DESC, m.id DESC
), owners AS (
    SELECT f.alert_id, f.episode, f.firing, f.starts_at, f.id, array_agg(f.key)::text[] AS keys
    FROM first_match f
    GROUP BY f.alert_id, f.episode, f.firing, f.starts_at, f.id
)
SELECT o.alert_id, o.episode, o.keys, a.labels
FROM owners o JOIN alerts a ON a.org_id = @org_id AND a.id = o.alert_id
ORDER BY o.firing DESC, o.starts_at DESC, o.id DESC;

-- ListAlertsByFingerprint lists the Alerts of an Alert Group with the fingerprints a Thread reply names, newest
-- first.
-- name: ListAlertsByFingerprint :many
SELECT DISTINCT ON (a.fingerprint) a.fingerprint, a.labels, m.annotations, m.starts_at
FROM alert_group_alerts m
JOIN alerts a ON a.org_id = m.org_id AND a.id = m.alert_id
WHERE m.org_id = @org_id AND m.alert_group_id = @alert_group_id AND a.fingerprint = ANY(@fingerprints::text[])
ORDER BY a.fingerprint, m.id DESC;

-- GetReplyEntry reads the reason, the replaced label, the count of missed notices, the status before, the name of the
-- Owner of the lifecycle event a Thread reply is about — the Owner after it, or the previous Owner of one that removed
-- the acknowledgement — and the cause of a maintenance_ended; for attached and detached, the number of the other Alert
-- Group, the main one, 0 once it is gone, and who made the change, a User by login and a Service account by name, empty
-- for the system (C-37.FR-10).
-- name: GetReplyEntry :one
SELECT coalesce(e.reason, '')::text AS reason, coalesce(e.replaced_label, '')::text AS replaced_label,
       coalesce(e.missed_count, 0)::bigint AS missed_count, coalesce(u.name, '')::text AS owner_name,
       coalesce(e.from_status, '')::text AS from_status, coalesce(e.cause, '')::text AS cause,
       coalesce(og.number, 0)::bigint AS other_number, e.actor_kind,
       coalesce(au.login, sa.name, '')::text AS actor_login
FROM timeline_entries e
LEFT JOIN users u ON u.org_id = e.org_id AND u.id = coalesce(e.owner_user_id, e.previous_owner_user_id)
LEFT JOIN alert_groups og ON og.org_id = e.org_id AND og.id = e.other_alert_group_id
LEFT JOIN users au ON au.org_id = e.org_id AND au.id = e.actor_user_id
LEFT JOIN service_accounts sa ON sa.org_id = e.org_id AND sa.id = e.actor_service_account_id
WHERE e.org_id = @org_id AND e.alert_group_id = @alert_group_id AND e.event_seq = @event_seq::bigint
  AND (sqlc.narg('since')::timestamptz IS NULL OR e.at >= sqlc.narg('since')::timestamptz)
LIMIT 1;

-- GetPreviewRoute reads a Route that is not deleted by public_id, for a preview or a test message, with its Group key,
-- own "Labels in the message", own message layout and its root_message and line templates, which a test message
-- renders with.
-- name: GetPreviewRoute :one
SELECT id, public_id, name, language, snooze_durations_seconds, group_key, message_labels, message_layout,
       template_root_message, template_line
FROM routes
WHERE org_id = @org_id AND public_id = @public_id AND deleted_at IS NULL;

-- GetRenderSettings reads the Organization's time zone, start of the working day, first day of the week, severity and
-- Team labels and Instance labels, and the Default route's language, Snooze durations, Group key, own "Labels in the
-- message" and own message layout, for a preview without a Route.
-- name: GetRenderSettings :one
SELECT o.time_zone, o.workday_start, o.week_start, o.severity_label, o.team_label, o.instance_labels, r.name,
       o.message_label_exclusions, o.message_status_styles,
       r.language, r.snooze_durations_seconds, r.group_key, r.message_labels, r.message_layout
FROM organizations o
JOIN routes r ON r.org_id = @org_id AND r.is_default AND r.deleted_at IS NULL
WHERE o.id = @org_id;

-- ListRouteSnapshots lists the bodies of the most recent Stored Snapshots whose Alerts the Route took, newest first,
-- within the retention of Stored Snapshots, for a dry run.
-- name: ListRouteSnapshots :many
SELECT s.public_id, b.body
FROM stored_snapshots s
JOIN snapshot_bodies b ON b.org_id = @org_id AND b.body_sha256 = s.body_sha256 AND b.body_day = s.body_day
WHERE s.org_id = @org_id AND @route_id::bigint = ANY(s.route_ids) AND s.source = 'webhook' AND s.state = 'processed'
  AND s.received_at >= @not_before::timestamptz
ORDER BY s.received_at DESC, s.id DESC
LIMIT @lim;

-- GetSnapshotBody reads the body of a Stored Snapshot by public_id within the retention of Stored Snapshots.
-- name: GetSnapshotBody :one
SELECT b.body
FROM stored_snapshots s
JOIN snapshot_bodies b ON b.org_id = @org_id AND b.body_sha256 = s.body_sha256 AND b.body_day = s.body_day
WHERE s.org_id = @org_id AND s.public_id = @public_id AND s.received_at >= @not_before::timestamptz
LIMIT 1;

-- GetSnapshotRetention reads retention.stored_snapshots in days.
-- name: GetSnapshotRetention :one
SELECT retention_stored_snapshots_days
FROM organizations
WHERE id = @org_id;

-- SetTemplateError records that a template of the Route keeps failing, when no template error is recorded yet. The
-- Route's row is skipped when another transaction holds it — grouping holds it for share — so that a render never
-- waits for it; the next failing render tries again. It returns the Route's name when it recorded the error.
-- name: SetTemplateError :many
UPDATE routes r
SET template_error_since = @now::timestamptz, template_error = @error::text, template_error_template = @template::text
FROM (SELECT l.id
      FROM routes l
      WHERE l.org_id = @org_id AND l.id = @id AND l.template_error IS NULL
      FOR UPDATE SKIP LOCKED) locked
WHERE r.org_id = @org_id AND r.id = locked.id
RETURNING r.name;

-- ClearTemplateError clears the template error of the Route when it is about the template given, once that template
-- rendered again; the Route's row is skipped while another transaction holds it, as in SetTemplateError.
-- name: ClearTemplateError :many
UPDATE routes r
SET template_error_since = NULL, template_error = NULL, template_error_template = NULL
FROM (SELECT l.id
      FROM routes l
      WHERE l.org_id = @org_id AND l.id = @id AND l.template_error_template = @template::text
        AND NOT EXISTS (SELECT FROM profile_template_failures f
            WHERE f.org_id = @org_id AND f.route_id = l.id AND f.since IS NOT NULL)
      FOR UPDATE SKIP LOCKED) locked
WHERE r.org_id = @org_id AND r.id = locked.id
RETURNING r.public_id;

-- GetProfileAlerts shares a statement snapshot between the exact aggregates
-- and the separately bounded Alert rows. Filtering before DISTINCT ON would
-- resurrect an older episode of a moved or hidden Alert.
-- name: GetProfileAlerts :one
WITH latest AS (
    SELECT DISTINCT ON (m.alert_id) m.alert_id, m.episode, m.state, m.starts_at, m.ended_at, m.annotations
    FROM alert_group_alerts m
    WHERE m.org_id = @org_id AND m.alert_group_id = @alert_group_id
    ORDER BY m.alert_id, m.episode DESC
), selected AS (
    SELECT l.alert_id, l.episode, l.starts_at, l.ended_at, l.annotations,
           CASE WHEN @preview_resolved_from::bigint > 0 THEN l.alert_id < @preview_resolved_from
                WHEN @preview_resolved_ids::bigint[] IS NULL THEN l.state = 'firing'
                ELSE l.alert_id NOT IN (SELECT unnest(@preview_resolved_ids::bigint[])) END AS firing
    FROM latest l
    WHERE l.state IN ('firing', 'resolved')
), eligible AS MATERIALIZED (
    SELECT m.alert_id, m.episode, i.public_id AS integration_id, a.fingerprint, a.labels, m.annotations, a.generator_url,
           m.starts_at, CASE WHEN NOT m.firing THEN coalesce(m.ended_at, sqlc.narg('preview_at')::timestamptz) END AS ended_at,
           m.firing
    FROM selected m
    JOIN alerts a ON a.org_id = @org_id AND a.id = m.alert_id
    JOIN integrations i ON i.org_id = @org_id AND i.id = a.integration_id
    WHERE m.firing OR @show_resolved::boolean
), label_values AS MATERIALIZED (
    -- Reuse these exact counts for identifier selection and label aggregates.
    SELECT l.key, l.value, count(*) AS occurrences
    FROM eligible e CROSS JOIN LATERAL jsonb_each_text(e.labels) AS l(key, value)
    GROUP BY l.key, l.value
), identifier AS (
    SELECT l.key
    FROM label_values l
    WHERE l.key = ANY(@allowed_keys::text[]) OR NOT EXISTS (
        SELECT 1 FROM unnest(@excluded_keys::text[]) AS x(mask)
        WHERE l.key LIKE replace(replace(replace(replace(x.mask, '!', '!!'), '%', '!%'), '_', '!_'), '*', '%') ESCAPE '!')
    GROUP BY l.key
    HAVING count(*) > 1 OR sum(l.occurrences) < (SELECT count(*) FROM eligible)
    ORDER BY array_position(@instance_labels::text[], l.key) NULLS LAST, l.key COLLATE "C"
    LIMIT 1
), keyed AS (
    SELECT e.alert_id, e.firing, e.starts_at, e.ended_at,
           e.labels ->> CASE WHEN e.firing THEN
                CASE @active_order::text WHEN 'identifier' THEN (SELECT key FROM identifier)
                     WHEN 'label' THEN @order_label::text END
           ELSE CASE @resolved_order::text WHEN 'identifier' THEN (SELECT key FROM identifier)
                     WHEN 'label' THEN @resolved_order_label::text END END AS sort_value
    FROM eligible e
), ordered AS MATERIALIZED (
    -- Sort only keys and IDs. The same position selects the first annotation
    -- and the bounded rows. Empty strings sort before missing keys.
    SELECT k.alert_id, row_number() OVER (ORDER BY k.firing DESC,
        CASE WHEN k.firing AND @active_order::text = 'oldest' THEN k.starts_at END,
        CASE WHEN k.firing AND @active_order::text = 'newest' THEN k.starts_at END DESC,
        CASE WHEN NOT k.firing AND @resolved_order::text = 'latest' THEN k.ended_at END DESC NULLS LAST,
        CASE WHEN k.sort_value IS NOT NULL THEN coalesce((
            SELECT string_agg(CASE WHEN part[1] ~ '^[0-9]'
                   THEN '0' || lpad(length(ltrim(part[1], '0'))::text, 10, '0') || ltrim(part[1], '0')
                   ELSE part[1] END, '' ORDER BY ord)
            FROM regexp_matches(k.sort_value, '[0-9]+|[^0-9]+', 'g') WITH ORDINALITY AS tokens(part, ord)
        ), '') END COLLATE "C" NULLS LAST, k.alert_id) AS pos
    FROM keyed k
), distinct_pairs AS (
    SELECT false AS annotation, l.key, l.value, l.occurrences, NULL::bigint AS first_pos, false AS collect_unique
    FROM label_values l
    UNION ALL
    -- A NULL array selects all keys, an empty array selects none. Keep exact
    -- counts for every key without collecting unrequested annotation text.
    SELECT true, n.key, n.value, count(*), min(o.pos),
           (sqlc.narg('unique_annotation_keys')::text[] IS NULL
            OR n.key = ANY(sqlc.narg('unique_annotation_keys')::text[]))
    FROM eligible e JOIN ordered o ON o.alert_id = e.alert_id
    CROSS JOIN LATERAL jsonb_each_text(e.annotations) AS n(key, value)
    GROUP BY n.key, n.value
), ranked AS (
    -- Numeric runs compare by length and then digits, without a numeric cast
    -- or a locale-dependent collation. The raw value breaks ties such as 2/02.
    SELECT d.*, min(first_pos) OVER (PARTITION BY d.annotation, d.key) AS earliest,
           min(first_pos) FILTER (WHERE d.value <> '') OVER (PARTITION BY d.annotation, d.key) AS first_text_pos,
           row_number() OVER (PARTITION BY d.annotation, d.key ORDER BY
        CASE WHEN (NOT d.annotation AND @label_limit::bigint > 0) OR d.collect_unique
         THEN (SELECT string_agg(CASE WHEN part[1] ~ '^[0-9]'
                   THEN '0' || lpad(length(ltrim(part[1], '0'))::text, 10, '0') || ltrim(part[1], '0')
                   ELSE part[1] END, '' ORDER BY ord)
               FROM regexp_matches(d.value, '[0-9]+|[^0-9]+', 'g') WITH ORDINALITY AS tokens(part, ord))
         END COLLATE "C" NULLS FIRST, d.value COLLATE "C") AS rank
    FROM distinct_pairs d
), aggregates AS (
    SELECT annotation, key, sum(occurrences)::bigint AS present, count(*) AS distinct_count,
           max(value) FILTER (WHERE first_pos = earliest AND (
              sqlc.narg('annotation_keys')::text[] IS NULL OR key = ANY(sqlc.narg('annotation_keys')::text[]))) AS first_value,
           -- A present empty annotation is significant to Annotations. Text
           -- needs the first nonempty value only when it differs from first_value.
           max(value) FILTER (WHERE first_pos = first_text_pos AND first_pos <> earliest
              AND key = ANY(@text_keys::text[])) AS first_text,
           array_agg(value ORDER BY rank) FILTER (WHERE collect_unique
              OR (NOT annotation AND (rank = 1 OR rank <= @label_limit::bigint))) AS samples
    FROM ranked
    GROUP BY annotation, key
), displayed AS (
    SELECT e.alert_id, e.integration_id, e.fingerprint, e.episode, e.labels, e.annotations, e.generator_url,
           e.starts_at, e.ended_at, e.firing, o.pos
    FROM eligible e JOIN (SELECT alert_id, pos FROM ordered ORDER BY pos LIMIT @lim) o ON o.alert_id = e.alert_id
)
SELECT count(*) FILTER (WHERE firing)::bigint AS firing,
       count(*) FILTER (WHERE NOT firing)::bigint AS resolved,
       -- The Information block counts the whole group, even if the list hides resolved rows.
       CASE WHEN @show_resolved::boolean THEN count(*)
            ELSE (SELECT count(*) FROM latest WHERE state IN ('firing', 'resolved')) END::bigint AS total,
       coalesce((SELECT jsonb_agg(v) FROM aggregates v), '[]'::jsonb)::jsonb AS pairs,
       coalesce((SELECT jsonb_agg(d ORDER BY d.pos) FROM displayed d), '[]'::jsonb)::jsonb AS alerts
FROM eligible;

-- Capture only an inherited warning, before executing any template.
-- No lock upgrade in the caller's delivery transaction.
-- name: NextProfileAttempt :one
SELECT nextval('profile_template_attempt')::bigint AS attempt,
       CASE WHEN r.template_error_since IS NOT NULL AND NOT EXISTS (
           SELECT FROM profile_template_projections p
           WHERE p.org_id = @org_id AND p.route_id = r.id)
           THEN coalesce(r.template_error_generation, 0) ELSE -1 END::bigint AS observed_generation
FROM routes r WHERE r.org_id = @org_id AND r.id = @route_id;

-- name: QueueProfileAttempt :exec
INSERT INTO profile_template_results (org_id, attempt, alert_group_id, route_id, profile_id,
        content_revision, legacy, revision, document_hash, observed_generation, rendered_at, outcomes)
VALUES (@org_id, @attempt, @alert_group_id, @route_id, @profile_id,
        @content_revision, @legacy, @revision, @document_hash, sqlc.narg('observed_generation'), @rendered_at, @outcomes)
ON CONFLICT (org_id, attempt) DO NOTHING;

-- Skip an entire group while its oldest committed attempt is in flight.
-- name: ClaimProfileAttempt :one
SELECT t.* FROM profile_template_results t
WHERE t.org_id = @org_id AND t.attempt > @after_attempt AND NOT EXISTS (
    SELECT FROM profile_template_results earlier
    WHERE earlier.org_id = @org_id AND earlier.alert_group_id = t.alert_group_id
        AND earlier.attempt < t.attempt)
ORDER BY t.attempt LIMIT 1 FOR UPDATE OF t SKIP LOCKED;

-- name: FinishProfileAttempt :exec
DELETE FROM profile_template_results WHERE org_id = @org_id AND attempt = @attempt;

-- Routes in ID order, then the group, then the pin. The following identity
-- read must be another statement to see changes committed during either wait.
-- name: LockProfileGroup :one
SELECT public_id FROM alert_groups WHERE org_id = @org_id AND id = @alert_group_id
FOR NO KEY UPDATE;

-- name: LockProfilePin :one
SELECT alert_group_id FROM alert_group_presentations
WHERE org_id = @org_id AND alert_group_id = @alert_group_id FOR NO KEY UPDATE;

-- name: CurrentProfileAttempt :one
SELECT g.route_id, p.profile_id, p.content_revision, p.legacy,
       coalesce(c.desired_revision, 0)::bigint AS revision,
       sha256(convert_to(coalesce(c.document, p.document)::text, 'UTF8'))::bytea AS document_hash
FROM alert_group_presentations p
JOIN alert_groups g ON g.org_id = @org_id AND g.id = p.alert_group_id
JOIN organizations o ON o.id = @org_id
LEFT JOIN alert_group_presentation_changes c ON c.org_id = @org_id AND c.alert_group_id = p.alert_group_id
WHERE p.org_id = @org_id AND p.alert_group_id = @alert_group_id
  AND (NOT p.legacy OR EXISTS (SELECT FROM message_profile_upgrade u
       WHERE u.org_id = @org_id AND u.phase = 'active'))
  AND (g.resolved_at IS NULL OR g.resolved_at >= sqlc.arg(clock_time)::timestamptz - o.retention_alert_details_days * interval '24 hours');

-- name: ProfileAttempts :many
SELECT * FROM profile_template_failures
WHERE org_id = @org_id AND alert_group_id = @alert_group_id
ORDER BY channel, block_id, slot;

-- name: SaveProfileAttempt :exec
INSERT INTO profile_template_failures (org_id, alert_group_id, route_id, profile_id, content_revision,
        legacy, revision, channel, block_id, slot, source_hash, attempt, since, diagnostic)
VALUES (@org_id, @alert_group_id, @route_id, @profile_id, @content_revision, @legacy, @revision,
        @channel, @block_id, @slot, @source_hash, @attempt, sqlc.narg('since'), @diagnostic)
ON CONFLICT (org_id, alert_group_id, channel, block_id, slot) DO UPDATE SET
    route_id = excluded.route_id, revision = excluded.revision, profile_id = excluded.profile_id,
    content_revision = excluded.content_revision, legacy = excluded.legacy,
    source_hash = excluded.source_hash, attempt = excluded.attempt,
    since = excluded.since, diagnostic = excluded.diagnostic
WHERE profile_template_failures.org_id = @org_id AND profile_template_failures.attempt < excluded.attempt;

-- name: RetireProfilePart :exec
DELETE FROM profile_template_failures
WHERE org_id = @org_id AND alert_group_id = @alert_group_id
  AND channel = @channel AND block_id = @block_id AND slot = @slot;

-- name: TransferProfilePart :exec
UPDATE profile_template_failures SET route_id = @route_id, revision = @revision
WHERE org_id = @org_id AND alert_group_id = @alert_group_id
  AND channel = @channel AND block_id = @block_id AND slot = @slot;

-- Lock the affected Routes in the same order on every replica, before taking
-- the fresh READ COMMITTED snapshot for each oldest outstanding cause.
-- name: LockProfileRoutes :many
SELECT id, public_id, name, coalesce(template_error_template,'')::text AS previous,
       coalesce(template_error_generation, 0)::bigint AS generation,
       (deleted_at IS NOT NULL)::boolean AS deleted
FROM routes r WHERE r.org_id = @org_id AND (r.id = ANY(@route_ids::bigint[]) OR r.id IN (
    SELECT f.route_id FROM profile_template_failures f
    WHERE f.org_id = @org_id AND f.alert_group_id = @alert_group_id AND f.since IS NOT NULL))
ORDER BY id FOR NO KEY UPDATE;

-- Always check in a fresh statement after waiting for the Route lock.
-- name: HasProfileProjection :one
SELECT EXISTS (SELECT FROM profile_template_projections
               WHERE org_id = @org_id AND route_id = @route_id);

-- name: MarkProfileProjection :exec
INSERT INTO profile_template_projections (org_id, route_id) VALUES (@org_id, @route_id);

-- name: ProjectProfileCause :one
WITH oldest AS (
    SELECT f.since, f.diagnostic,
      CASE WHEN f.slot IN ('line','thread_line') THEN 'line'
           WHEN f.slot = 'ack_timeout_notice' THEN f.slot ELSE 'root_message' END AS kind
    FROM profile_template_failures f
    WHERE f.org_id = @org_id AND f.route_id = @route_id AND f.since IS NOT NULL
    ORDER BY f.since, f.alert_group_id, f.channel, f.block_id, f.slot LIMIT 1
)
UPDATE routes r SET
    template_error_since = CASE WHEN r.deleted_at IS NULL THEN (SELECT since FROM oldest) END,
    template_error = CASE WHEN r.deleted_at IS NULL THEN (SELECT diagnostic FROM oldest) END,
    template_error_template = CASE WHEN r.deleted_at IS NULL THEN (SELECT kind FROM oldest) END
WHERE r.org_id = @org_id AND r.id = @route_id
RETURNING coalesce(r.template_error_template,'')::text AS current_kind;

-- name: ExpiredProfileRoute :one
SELECT f.route_id FROM profile_template_failures f
JOIN alert_groups g ON g.org_id = @org_id AND g.id = f.alert_group_id
JOIN organizations o ON o.id = @org_id
WHERE f.org_id = @org_id AND g.status = 'resolved'
  AND g.resolved_at < sqlc.arg(clock_time)::timestamptz - o.retention_alert_details_days * interval '24 hours'
ORDER BY g.resolved_at, g.id LIMIT 1;

-- name: ExpireProfileAttempts :many
WITH expired AS (
    SELECT f.alert_group_id, f.channel, f.block_id, f.slot
    FROM profile_template_failures f
    JOIN alert_groups g ON g.org_id = @org_id AND g.id = f.alert_group_id
    JOIN organizations o ON o.id = @org_id
    WHERE f.org_id = @org_id AND f.route_id = @route_id AND g.status = 'resolved'
      AND g.resolved_at < sqlc.arg(clock_time)::timestamptz - o.retention_alert_details_days * interval '24 hours'
    ORDER BY g.id, f.channel, f.block_id, f.slot LIMIT 100 FOR NO KEY UPDATE OF g
)
DELETE FROM profile_template_failures f USING expired e
WHERE f.org_id = @org_id AND f.alert_group_id = e.alert_group_id AND f.channel = e.channel
  AND f.slot = e.slot AND f.block_id = e.block_id
RETURNING f.route_id, f.since;

-- Resolve the public Timeline ID against this group and lifecycle event.
-- The private event sequence identifies the member within a collected reply.
-- Page text belongs to its Destination. Reject ambiguous channel matches.
-- name: GetThreadPreview :one
SELECT coalesce(e.event_seq, 0)::bigint AS seq, count(*) OVER ()::bigint AS matches,
       CASE WHEN r.event_data ? e.event_seq::text
            THEN jsonb_build_object(e.event_seq::text, r.event_data -> e.event_seq::text)
            ELSE NULL END::jsonb AS event_data,
       r.fingerprints, r.mentions, o.retention_alert_details_days
FROM timeline_entries e
JOIN thread_replies r ON r.org_id = e.org_id AND r.alert_group_id = e.alert_group_id
    AND r.event = e.event AND e.event_seq = ANY(r.event_seqs)
JOIN organizations o ON o.id = r.org_id
JOIN destinations d ON d.org_id = r.org_id AND d.id = r.destination_id
WHERE e.org_id = @org_id AND e.alert_group_id = @alert_group_id
  AND e.public_id = @timeline_entry_id::text AND e.event = @event::text
  AND (r.event <> 'paged' OR (d.type = @channel::text AND d.deleted_at IS NULL
      AND (@destination::text = '' OR d.public_id = @destination::text)))
ORDER BY (r.event_data ? e.event_seq::text) DESC NULLS LAST,
         (r.event_data -> e.event_seq::text ->> 'notice' = 'true') DESC NULLS LAST, r.id
LIMIT 1;

-- name: GetThreadNotice :one
SELECT e.thread_notice
FROM timeline_entries e
WHERE e.org_id = @org_id AND e.alert_group_id = @alert_group_id AND e.event_seq = @event_seq::bigint
  AND e.event = 'ack_timeout' AND e.at = @at AND e.at >= @since AND e.thread_notice IS NOT NULL
LIMIT 1;

-- Prove uniqueness before testing freshness. A moved or superseded Alert
-- must not make another Integration's Alert appear unambiguous. The time
-- of receipt alone cannot detect changes made later by an ingest worker.
-- A previous Snooze end can identify an Alert that has already resolved.
-- name: ListLegacyThreadAlerts :many
SELECT e.event_seq::bigint AS seq, a.fingerprint, m.alert_id, m.episode, i.public_id AS integration_public_id,
       a.labels, m.annotations, m.starts_at, a.generator_url,
       (a.episode = m.episode AND a.last_seen_at <= e.at AND a.updated_at <= e.at AND m.state <> 'moved'
        AND cardinality(array_positions(e.fingerprints, a.fingerprint)) = 1)::boolean AS unchanged,
       count(*) OVER (PARTITION BY e.event_seq, a.fingerprint)::bigint AS matches
FROM timeline_entries e
JOIN alert_group_alerts m ON m.org_id = e.org_id AND m.alert_group_id = e.alert_group_id
JOIN alerts a ON a.org_id = m.org_id AND a.id = m.alert_id
JOIN integrations i ON i.org_id = a.org_id AND i.id = a.integration_id
WHERE e.org_id = @org_id AND e.alert_group_id = @alert_group_id AND e.event = @event
  AND e.event_seq = ANY(@seqs::bigint[]) AND e.at >= @since
  AND m.joined_at <= e.at AND e.event <> 'snooze_ended'
  AND a.fingerprint = ANY(e.fingerprints) AND a.fingerprint = ANY(@fingerprints::text[])
ORDER BY e.event_seq, m.id;

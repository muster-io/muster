-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

-- InsertSnapshotBody stores a body once per Organization and UTC day; the same bytes received again that day are
-- already there.
-- name: InsertSnapshotBody :exec
INSERT INTO snapshot_bodies (org_id, body_sha256, body_day, body)
VALUES (@org_id, @body_sha256, @body_day, @body)
ON CONFLICT DO NOTHING;

-- InsertStoredSnapshot stores a received webhook as pending, for processing.
-- name: InsertStoredSnapshot :exec
INSERT INTO stored_snapshots (
    org_id, public_id, integration_id, source, received_at, body_day, body_sha256, size_bytes, content_type, state
)
VALUES (
    @org_id, @public_id, @integration_id, 'webhook', @received_at::timestamptz, @body_day, @body_sha256, @size_bytes,
    sqlc.narg('content_type'), 'pending'
);

-- NotifySnapshot wakes the processing workers once the transaction commits.
-- name: NotifySnapshot :exec
SELECT pg_notify(@channel::text, @payload::text);

-- GetRetention returns how many days the Organization keeps Stored Snapshots.
-- name: GetRetention :one
SELECT retention_stored_snapshots_days
FROM organizations
WHERE id = @org_id;

-- FindSnapshotIntegration finds an Integration by its public_id, a deleted one included: its Stored Snapshots stay
-- until retention.
-- name: FindSnapshotIntegration :one
SELECT id, public_id, name
FROM integrations
WHERE org_id = @org_id AND public_id = @public_id;

-- ListStoredSnapshots lists the Stored Snapshots of an Integration received since @not_before, newest first, in the
-- time range and the processing states when given, after the cursor (received_at, id) when given.
-- name: ListStoredSnapshots :many
SELECT s.id, s.public_id, s.received_at, s.processed_at, s.size_bytes, s.state, s.processing_error, s.group_key,
       s.alert_count, s.truncated_alerts
FROM stored_snapshots s
WHERE s.org_id = @org_id AND s.integration_id = @integration_id AND s.received_at >= @not_before::timestamptz
  AND (sqlc.narg('from')::timestamptz IS NULL OR s.received_at >= sqlc.narg('from')::timestamptz)
  AND (sqlc.narg('to')::timestamptz IS NULL OR s.received_at < sqlc.narg('to')::timestamptz)
  AND (cardinality(@states::text[]) = 0 OR s.state = ANY(@states::text[]))
  AND (sqlc.narg('after_at')::timestamptz IS NULL
       OR (s.received_at, s.id) < (sqlc.narg('after_at')::timestamptz, sqlc.narg('after_id')::bigint))
ORDER BY s.received_at DESC, s.id DESC
LIMIT @page_size;

-- GetStoredSnapshot reads a Stored Snapshot received since @not_before with its body and its Integration, a deleted
-- one included; @not_before_day, the UTC day of @not_before, keeps the older partitions of the bodies out.
-- name: GetStoredSnapshot :one
SELECT s.id, s.public_id, s.received_at, s.processed_at, s.size_bytes, s.content_type, s.state, s.processing_error,
       s.group_key, s.alert_count, s.truncated_alerts, b.body,
       i.public_id AS integration_public_id, i.name AS integration_name
FROM stored_snapshots s
JOIN snapshot_bodies b ON b.org_id = @org_id AND b.body_sha256 = s.body_sha256 AND b.body_day = s.body_day
    AND b.body_day >= @not_before_day::date
JOIN integrations i ON i.org_id = @org_id AND i.id = s.integration_id
WHERE s.org_id = @org_id AND s.public_id = @public_id AND s.received_at >= @not_before::timestamptz
LIMIT 1;

-- ListPreviewIntegrations lists the Integrations other than the built-in one, deleted ones included, with their
-- current Static labels, for the Group key preview.
-- name: ListPreviewIntegrations :many
SELECT id, static_labels
FROM integrations
WHERE org_id = @org_id AND NOT builtin;

-- ListPreviewBodies lists the distinct bodies of each Integration among the webhook Stored Snapshots received in
-- [@received_from, @received_to) on the UTC day @body_day that did not fail, each with its newest receipt, newest
-- first, then by Integration and hash, after the cursor (@after_at, @after_integration_id, @after_sha256) when it is
-- given. One day is one partition, and its bodies are de-duplicated per day, so a page reads one partition; past the
-- first page only the rows received at or before the cursor are grouped, so a body listed already may come again
-- with an older receipt, which the reader skips.
-- name: ListPreviewBodies :many
SELECT s.integration_id, s.body_sha256, max(s.received_at)::timestamptz AS received_at,
       max(s.size_bytes)::bigint AS size_bytes
FROM stored_snapshots s
WHERE s.org_id = @org_id AND s.source = 'webhook' AND s.state <> 'failed' AND s.body_day = @body_day
  AND s.received_at >= @received_from::timestamptz AND s.received_at < @received_to::timestamptz
  AND (sqlc.narg('after_at')::timestamptz IS NULL OR s.received_at <= sqlc.narg('after_at')::timestamptz)
GROUP BY s.integration_id, s.body_sha256
HAVING sqlc.narg('after_at')::timestamptz IS NULL
    OR max(s.received_at) < sqlc.narg('after_at')::timestamptz
    OR (max(s.received_at) = sqlc.narg('after_at')::timestamptz
        AND (s.integration_id, s.body_sha256) > (sqlc.narg('after_integration_id')::bigint,
                                                  sqlc.narg('after_sha256')::bytea))
ORDER BY 3 DESC, s.integration_id, s.body_sha256
LIMIT @page_size;

-- ListPreviewSnapshotBodies reads the bodies of the pairs of hash and UTC day; the days also prune the partitions.
-- name: ListPreviewSnapshotBodies :many
SELECT b.body_sha256, b.body_day, b.body
FROM snapshot_bodies b
JOIN (SELECT unnest(@body_sha256s::bytea[]) AS body_sha256, unnest(@body_days::date[]) AS body_day) AS k
    ON k.body_sha256 = b.body_sha256 AND k.body_day = b.body_day
WHERE b.org_id = @org_id AND b.body_day = ANY(@body_days::date[]);

-- ListPendingIntegrations finds the Integrations with pending Stored Snapshots received since @horizon; the partial
-- index holds only pending rows.
-- name: ListPendingIntegrations :many
SELECT DISTINCT integration_id
FROM stored_snapshots
WHERE org_id = @org_id AND state = 'pending' AND received_at >= @horizon::timestamptz;

-- EnsureIngestClaims creates the claim rows of Integrations that have none yet.
-- name: EnsureIngestClaims :exec
INSERT INTO ingest_claims (integration_id, org_id)
SELECT i.id, i.org_id
FROM integrations i
WHERE i.org_id = @org_id AND i.id = ANY(@integration_ids::bigint[])
ON CONFLICT (integration_id) DO NOTHING;

-- ClaimIntegrations leases at most @batch_size of the Integrations whose lease is free or ran out at @now (real
-- clock); a claim row another transaction holds is skipped. The choice is a materialized CTE, run once, as in the
-- other claims.
-- name: ClaimIntegrations :many
WITH free AS MATERIALIZED (
    SELECT f.integration_id
    FROM ingest_claims f
    WHERE f.org_id = @org_id AND f.integration_id = ANY(@integration_ids::bigint[])
      AND (f.lease_until IS NULL OR f.lease_until <= @now::timestamptz)
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED
)
UPDATE ingest_claims c
SET lease_owner = @owner, lease_until = @lease_until
FROM integrations i
WHERE c.org_id = @org_id AND i.org_id = @org_id AND i.id = c.integration_id
  AND c.integration_id = ANY (ARRAY(SELECT free.integration_id FROM free))
RETURNING c.integration_id, i.public_id;

-- RenewIngestLease extends the lease this replica holds and returns what processing needs of the Integration; the
-- processing worker renews it while it holds the Integration, and the Stale scan in its transaction. No row means the
-- lease went to another replica.
-- name: RenewIngestLease :one
UPDATE ingest_claims c
SET lease_until = @lease_until
FROM integrations i
WHERE c.org_id = @org_id AND c.integration_id = @integration_id AND c.lease_owner = @owner
  AND i.org_id = @org_id AND i.id = c.integration_id
RETURNING i.public_id, i.name, i.builtin, i.static_labels, i.duplicate_window_seconds, i.liveness_clock_ms,
    i.heartbeat_state, i.heartbeat_last_signal_at, i.heartbeat_timeout_seconds, i.deleted_at;

-- CheckIngestLease checks, in a Snapshot's transaction, that this replica still holds the lease, and returns what
-- processing needs of the Integration; a lease that ran out at @now (real clock) is not held, even by this replica's
-- own Stale scan. FOR KEY SHARE keeps the claim row until the transaction ends without blocking
-- the holder's renewal, and another replica's claim (FOR UPDATE SKIP LOCKED) skips the row meanwhile. No row means
-- the lease went to another replica.
-- name: CheckIngestLease :one
SELECT i.public_id, i.name, i.builtin, i.static_labels, i.duplicate_window_seconds, i.liveness_clock_ms,
    i.heartbeat_state, i.heartbeat_last_signal_at, i.heartbeat_timeout_seconds, i.deleted_at
FROM ingest_claims c
JOIN integrations i ON i.org_id = @org_id AND i.id = c.integration_id
WHERE c.org_id = @org_id AND c.integration_id = @integration_id AND c.lease_owner = @owner
  AND c.lease_until > @now::timestamptz
FOR KEY SHARE OF c;

-- ReleaseIngestClaim frees the lease this replica holds.
-- name: ReleaseIngestClaim :exec
UPDATE ingest_claims
SET lease_owner = NULL, lease_until = NULL
WHERE org_id = @org_id AND integration_id = @integration_id AND lease_owner = @owner;

-- ListPendingSnapshots reads the oldest pending Stored Snapshots of an Integration with their bodies and sources,
-- apart from those the worker already holds, at most @page_size of them, and whether a replay set each back to pending.
-- name: ListPendingSnapshots :many
SELECT s.id, s.public_id, s.received_at, s.source, b.body, (s.replayed_at IS NOT NULL)::boolean AS replayed
FROM stored_snapshots s
JOIN snapshot_bodies b ON b.org_id = @org_id AND b.body_sha256 = s.body_sha256 AND b.body_day = s.body_day
WHERE s.org_id = @org_id AND s.integration_id = @integration_id AND s.state = 'pending'
  AND s.received_at >= @horizon::timestamptz AND NOT (s.id = ANY(@held_ids::bigint[]))
ORDER BY s.received_at, s.id
LIMIT @page_size;

-- FinishSnapshot marks a pending Stored Snapshot processed or failed, with what processing read of its payload and
-- the Routes that took its Alerts, added to those of an earlier processing, and returns whether it leaves pending for
-- the first time: a replayed one was counted when it did. No row means it is no longer pending.
-- name: FinishSnapshot :one
UPDATE stored_snapshots
SET state = @state, processed_at = @processed_at, processing_error = sqlc.narg('processing_error'),
    group_key = sqlc.narg('group_key'), alert_count = sqlc.narg('alert_count'),
    truncated_alerts = sqlc.narg('truncated_alerts'),
    route_ids = ARRAY(SELECT DISTINCT unnest(route_ids || @route_ids::bigint[]) ORDER BY 1)
WHERE org_id = @org_id AND id = @id AND received_at = @received_at::timestamptz AND state = 'pending'
RETURNING (replayed_at IS NULL)::boolean AS first_time;

-- CountSnapshot counts a Stored Snapshot on its Integration when it leaves pending for the first time; it is the last
-- statement of the Snapshot's transaction, so that the lanes of an Integration hold the row only through the commit,
-- and the ingestion path never updates the Integration row.
-- name: CountSnapshot :exec
UPDATE integrations
SET snapshot_count = snapshot_count + 1, last_snapshot_at = greatest(last_snapshot_at, @received_at::timestamptz)
WHERE org_id = @org_id AND id = @integration_id;

-- UpsertAlertmanagerRoute finds or creates the Alertmanager route of a groupKey without locking it, since every
-- Alertmanager group of the route shares the row; TouchAlertmanagerRoute and LockAlertmanagerRoute write it at the end
-- of the transaction. No row means another transaction created it at the same time; a second call finds it.
-- name: UpsertAlertmanagerRoute :one
WITH found AS (
    SELECT r.id
    FROM alertmanager_routes r
    WHERE r.org_id = @org_id AND r.integration_id = @integration_id AND r.route_path_sha256 = @route_path_sha256
), created AS (
    INSERT INTO alertmanager_routes (org_id, integration_id, route_path, route_path_sha256, first_seen_at, last_seen_at)
    SELECT @org_id, @integration_id, @route_path, @route_path_sha256, @seen_at, @seen_at
    WHERE NOT EXISTS (SELECT 1 FROM found)
    ON CONFLICT (integration_id, route_path_sha256) DO NOTHING
    RETURNING id
)
SELECT id FROM found
UNION ALL
SELECT id FROM created;

-- TouchAlertmanagerRoute refreshes when the Alertmanager route was last seen.
-- name: TouchAlertmanagerRoute :exec
UPDATE alertmanager_routes
SET last_seen_at = @seen_at
WHERE org_id = @org_id AND id = @id AND last_seen_at < @seen_at;

-- LockAlertmanagerRoute locks the Alertmanager route and reads its repeat-interval ring, so that a learned gap is
-- added to what other transactions added meanwhile.
-- name: LockAlertmanagerRoute :one
SELECT learned_repeat_interval_ms, repeat_observations, recent_repeat_gaps_ms
FROM alertmanager_routes
WHERE org_id = @org_id AND id = @id
FOR NO KEY UPDATE;

-- UpsertAlertmanagerGroup finds or creates the Alertmanager group of a groupKey and locks its row.
-- name: UpsertAlertmanagerGroup :one
INSERT INTO alertmanager_groups (
    org_id, integration_id, alertmanager_route_id, group_key, group_key_sha256, first_seen_at, last_snapshot_at,
    last_snapshot_clock_ms
)
VALUES (
    @org_id, @integration_id, @alertmanager_route_id, @group_key, @group_key_sha256, @seen_at, @seen_at,
    @clock_ms
)
ON CONFLICT (integration_id, group_key_sha256) DO UPDATE
SET alertmanager_route_id = alertmanager_groups.alertmanager_route_id
RETURNING id, window_seq, window_started_at, window_truncated, truncated, truncated_since, last_repeat_at,
    last_content_sha256, last_content_at, last_snapshot_at, last_snapshot_clock_ms;

-- UpdateAlertmanagerGroup writes the duplicate window, truncation and repeat bookkeeping of a groupKey.
-- name: UpdateAlertmanagerGroup :exec
UPDATE alertmanager_groups
SET last_snapshot_at = @last_snapshot_at, last_snapshot_clock_ms = @last_snapshot_clock_ms, window_seq = @window_seq,
    window_started_at = sqlc.narg('window_started_at'), window_truncated = @window_truncated,
    truncated = @truncated, truncated_since = sqlc.narg('truncated_since'),
    last_repeat_at = sqlc.narg('last_repeat_at'), last_content_sha256 = sqlc.narg('last_content_sha256'),
    last_content_at = sqlc.narg('last_content_at')
WHERE org_id = @org_id AND id = @id;

-- UpdateRepeatInterval stores a learned repeat interval and the ring of gaps it is the median of, and when the
-- Alertmanager route was last seen.
-- name: UpdateRepeatInterval :exec
UPDATE alertmanager_routes
SET learned_repeat_interval_ms = @learned_repeat_interval_ms, repeat_observations = @repeat_observations,
    recent_repeat_gaps_ms = @recent_repeat_gaps_ms::bigint[], last_seen_at = greatest(last_seen_at, @seen_at)
WHERE org_id = @org_id AND id = @id;

-- ListSnapshotAlerts reads the Alerts a Snapshot touches, and locks them until the Snapshot's transaction ends so that
-- the retention of the Alerts view skips them: those it lists by fingerprint and those with an active presence in its
-- groupKey. The ids are found first, each way by its own index, so that the Alerts of the Integration are not scanned.
-- name: ListSnapshotAlerts :many
SELECT a.id, a.fingerprint, a.labels, a.annotations, a.generator_url, a.static_label_conflicts, a.status,
       a.starts_at, a.ends_at, a.episode, a.fired_at, a.first_seen_at, a.last_seen_at, a.resolved_at,
       a.resolve_reason, a.resolve_reason_text
FROM alerts a
WHERE a.org_id = @org_id AND a.integration_id = @integration_id
  AND a.id = ANY(ARRAY(SELECT f.id
                       FROM alerts f
                       WHERE f.org_id = @org_id AND f.integration_id = @integration_id
                         AND f.fingerprint = ANY(@fingerprints::text[])
                       UNION
                       SELECT p.alert_id
                       FROM alert_presences p
                       WHERE p.org_id = @org_id AND p.alertmanager_group_id = @alertmanager_group_id
                         AND p.state IN ('listed', 'missed')))
ORDER BY a.id
FOR NO KEY UPDATE OF a;

-- ListActivePresences reads the active presences of a groupKey, and whether each Alert has an active presence in
-- another groupKey.
-- name: ListActivePresences :many
SELECT p.alert_id, p.state, p.last_listed_window, p.missed_since,
       EXISTS (SELECT 1
               FROM alert_presences o
               WHERE o.org_id = @org_id AND o.alert_id = p.alert_id
                 AND o.alertmanager_group_id <> p.alertmanager_group_id
                 AND o.state IN ('listed', 'missed'))::boolean AS active_elsewhere
FROM alert_presences p
WHERE p.org_id = @org_id AND p.alertmanager_group_id = @alertmanager_group_id AND p.state IN ('listed', 'missed');

-- InsertAlerts creates the rows of newly firing fingerprints, given as a JSON array of rows.
-- name: InsertAlerts :many
INSERT INTO alerts (
    org_id, integration_id, fingerprint, labels, annotations, generator_url, static_label_conflicts, status,
    starts_at, episode, fired_at, first_seen_at, last_seen_at, updated_at
)
SELECT @org_id, @integration_id, u.fingerprint, u.labels, u.annotations, u.generator_url,
       u.static_label_conflicts, 'firing', u.starts_at, 1, @seen_at, @seen_at, @seen_at, @updated_at
FROM jsonb_to_recordset(@rows::jsonb) AS u(fingerprint text, labels jsonb, annotations jsonb, generator_url text,
                                           static_label_conflicts text[], starts_at timestamptz)
RETURNING id, fingerprint;

-- UpdateAlerts writes the new state of existing Alerts, given as a JSON array of rows.
-- name: UpdateAlerts :exec
UPDATE alerts a
SET labels = u.labels, annotations = u.annotations, generator_url = u.generator_url,
    static_label_conflicts = u.static_label_conflicts, status = u.status, starts_at = u.starts_at,
    ends_at = u.ends_at, episode = u.episode, fired_at = u.fired_at, last_seen_at = u.last_seen_at,
    resolved_at = u.resolved_at, resolve_reason = u.resolve_reason, resolve_reason_text = u.resolve_reason_text,
    updated_at = @updated_at
FROM jsonb_to_recordset(@rows::jsonb) AS u(id bigint, labels jsonb, annotations jsonb, generator_url text,
                                           static_label_conflicts text[], status text, starts_at timestamptz,
                                           ends_at timestamptz, episode bigint, fired_at timestamptz,
                                           last_seen_at timestamptz, resolved_at timestamptz,
                                           resolve_reason text, resolve_reason_text text)
WHERE a.org_id = @org_id AND a.id = u.id;

-- UpsertListedPresences records the Alerts a Snapshot lists as listed in its groupKey and current window.
-- name: UpsertListedPresences :exec
INSERT INTO alert_presences (
    alert_id, alertmanager_group_id, org_id, integration_id, state, first_listed_at, last_seen_at,
    last_seen_clock_ms, last_listed_window
)
SELECT u.alert_id, @alertmanager_group_id, @org_id, @integration_id, 'listed', @seen_at, @seen_at, @clock_ms,
       @window_seq
FROM unnest(@alert_ids::bigint[]) AS u(alert_id)
ON CONFLICT (alert_id, alertmanager_group_id) DO UPDATE
SET state = 'listed',
    first_listed_at = CASE WHEN alert_presences.state IN ('gone', 'stale') THEN excluded.first_listed_at
                           ELSE alert_presences.first_listed_at END,
    last_seen_at = excluded.last_seen_at, last_seen_clock_ms = excluded.last_seen_clock_ms,
    last_listed_window = excluded.last_listed_window, missed_since = NULL;

-- MarkPresencesMissed records listed presences of a groupKey as missed since the start of its current window.
-- name: MarkPresencesMissed :exec
UPDATE alert_presences
SET state = 'missed', missed_since = @missed_since
WHERE org_id = @org_id AND alertmanager_group_id = @alertmanager_group_id AND alert_id = ANY(@alert_ids::bigint[])
  AND state = 'listed';

-- EndPresences ends active presences: in one groupKey when it is given (Gone there), or in every groupKey for Alerts
-- that resolved.
-- name: EndPresences :exec
UPDATE alert_presences
SET state = 'gone', missed_since = NULL
WHERE org_id = @org_id AND alert_id = ANY(@alert_ids::bigint[]) AND state IN ('listed', 'missed')
  AND (sqlc.narg('alertmanager_group_id')::bigint IS NULL
       OR alertmanager_group_id = sqlc.narg('alertmanager_group_id')::bigint);

-- CountPendingSnapshots is the backlog of an Organization: its pending Stored Snapshots.
-- name: CountPendingSnapshots :one
SELECT count(*)
FROM stored_snapshots
WHERE org_id = @org_id AND state = 'pending';

-- FindViewIntegration finds an Integration for its Alerts view, a deleted one included: its Alerts stay readable
-- until retention (C-06.FR-16). It returns the Organization's retention.alert_details.
-- name: FindViewIntegration :one
SELECT i.id, o.retention_alert_details_days
FROM integrations i
JOIN organizations o ON o.id = i.org_id
WHERE i.org_id = @org_id AND i.public_id = @public_id;

-- ListViewAlertsByLastSeen is a batch of the Alerts view, newest last seen first, after the cursor when given:
-- firing Alerts and those resolved since @resolved_since, in the state when given, whose labels contain @contains,
-- each with the Route that took it, deleted since or not, and its Severity level.
-- name: ListViewAlertsByLastSeen :many
SELECT a.id, a.fingerprint, a.labels, a.annotations, a.static_label_conflicts, a.status, a.starts_at, a.last_seen_at,
       a.fired_at, a.resolved_at, a.resolve_reason, a.resolve_reason_text, r.public_id AS route_public_id,
       r.name AS route_name, a.severity_level, a.severity_raw
FROM alerts a
LEFT JOIN routes r ON r.org_id = @org_id AND r.id = a.route_id
WHERE a.org_id = @org_id AND a.integration_id = @integration_id
  AND (a.status = 'firing' OR a.resolved_at >= @resolved_since::timestamptz)
  AND (sqlc.narg('status')::text IS NULL OR a.status = sqlc.narg('status')::text)
  AND a.labels @> @contains::jsonb
  AND (sqlc.narg('after_at')::timestamptz IS NULL
       OR (a.last_seen_at, a.id) < (sqlc.narg('after_at')::timestamptz, sqlc.narg('after_id')::bigint))
ORDER BY a.last_seen_at DESC, a.id DESC
LIMIT @batch_size;

-- ListViewAlertsByLastSeenAsc is ListViewAlertsByLastSeen, oldest last seen first.
-- name: ListViewAlertsByLastSeenAsc :many
SELECT a.id, a.fingerprint, a.labels, a.annotations, a.static_label_conflicts, a.status, a.starts_at, a.last_seen_at,
       a.fired_at, a.resolved_at, a.resolve_reason, a.resolve_reason_text, r.public_id AS route_public_id,
       r.name AS route_name, a.severity_level, a.severity_raw
FROM alerts a
LEFT JOIN routes r ON r.org_id = @org_id AND r.id = a.route_id
WHERE a.org_id = @org_id AND a.integration_id = @integration_id
  AND (a.status = 'firing' OR a.resolved_at >= @resolved_since::timestamptz)
  AND (sqlc.narg('status')::text IS NULL OR a.status = sqlc.narg('status')::text)
  AND a.labels @> @contains::jsonb
  AND (sqlc.narg('after_at')::timestamptz IS NULL
       OR (a.last_seen_at, a.id) > (sqlc.narg('after_at')::timestamptz, sqlc.narg('after_id')::bigint))
ORDER BY a.last_seen_at, a.id
LIMIT @batch_size;

-- ListViewAlertsByStartsAt is ListViewAlertsByLastSeen sorted by startsAt, newest first.
-- name: ListViewAlertsByStartsAt :many
SELECT a.id, a.fingerprint, a.labels, a.annotations, a.static_label_conflicts, a.status, a.starts_at, a.last_seen_at,
       a.fired_at, a.resolved_at, a.resolve_reason, a.resolve_reason_text, r.public_id AS route_public_id,
       r.name AS route_name, a.severity_level, a.severity_raw
FROM alerts a
LEFT JOIN routes r ON r.org_id = @org_id AND r.id = a.route_id
WHERE a.org_id = @org_id AND a.integration_id = @integration_id
  AND (a.status = 'firing' OR a.resolved_at >= @resolved_since::timestamptz)
  AND (sqlc.narg('status')::text IS NULL OR a.status = sqlc.narg('status')::text)
  AND a.labels @> @contains::jsonb
  AND (sqlc.narg('after_at')::timestamptz IS NULL
       OR (a.starts_at, a.id) < (sqlc.narg('after_at')::timestamptz, sqlc.narg('after_id')::bigint))
ORDER BY a.starts_at DESC, a.id DESC
LIMIT @batch_size;

-- ListViewAlertsByStartsAtAsc is ListViewAlertsByLastSeen sorted by startsAt, oldest first.
-- name: ListViewAlertsByStartsAtAsc :many
SELECT a.id, a.fingerprint, a.labels, a.annotations, a.static_label_conflicts, a.status, a.starts_at, a.last_seen_at,
       a.fired_at, a.resolved_at, a.resolve_reason, a.resolve_reason_text, r.public_id AS route_public_id,
       r.name AS route_name, a.severity_level, a.severity_raw
FROM alerts a
LEFT JOIN routes r ON r.org_id = @org_id AND r.id = a.route_id
WHERE a.org_id = @org_id AND a.integration_id = @integration_id
  AND (a.status = 'firing' OR a.resolved_at >= @resolved_since::timestamptz)
  AND (sqlc.narg('status')::text IS NULL OR a.status = sqlc.narg('status')::text)
  AND a.labels @> @contains::jsonb
  AND (sqlc.narg('after_at')::timestamptz IS NULL
       OR (a.starts_at, a.id) > (sqlc.narg('after_at')::timestamptz, sqlc.narg('after_id')::bigint))
ORDER BY a.starts_at, a.id
LIMIT @batch_size;

-- ListViewGroupKeys lists the groupKeys that listed each Alert during its current or last firing.
-- name: ListViewGroupKeys :many
SELECT p.alert_id, g.group_key
FROM alert_presences p
JOIN alerts a ON a.org_id = @org_id AND a.id = p.alert_id
JOIN alertmanager_groups g ON g.org_id = @org_id AND g.id = p.alertmanager_group_id
WHERE p.org_id = @org_id AND p.alert_id = ANY(@alert_ids::bigint[]) AND p.last_seen_at >= a.fired_at
ORDER BY p.alert_id, g.group_key;

-- ListViewAlertGroups names, for each Alert, the Alert Group of its latest membership: the one it fires in, or the
-- last one it fired in (read-only: only groups writes the Alert Group tables).
-- name: ListViewAlertGroups :many
SELECT DISTINCT ON (m.alert_id) m.alert_id, g.public_id, g.number
FROM alert_group_alerts m
JOIN alert_groups g ON g.org_id = m.org_id AND g.id = m.alert_group_id
WHERE m.org_id = @org_id AND m.alert_id = ANY(@alert_ids::bigint[])
ORDER BY m.alert_id, m.id DESC;

-- ListViewAlertTeams lists the Teams of each Alert as routing decided them when it last started firing, deleted ones
-- included with their name (C-25.FR-5).
-- name: ListViewAlertTeams :many
SELECT x.alert_id, t.public_id, t.name, t.slug, (t.deleted_at IS NOT NULL)::boolean AS deleted, x.rule, x.matcher
FROM alert_teams x
JOIN teams t ON t.org_id = x.org_id AND t.id = x.team_id
WHERE x.org_id = @org_id AND x.alert_id = ANY(@alert_ids::bigint[])
ORDER BY x.alert_id, t.name, t.id;

-- CountTruncatedGroups counts the truncated groupKeys of an Integration (MusterSnapshotTruncated).
-- name: CountTruncatedGroups :one
SELECT count(*)
FROM alertmanager_groups
WHERE org_id = @org_id AND integration_id = @integration_id AND truncated;

-- ResolveIntegrationAlerts resolves every firing Alert of a deleted Integration with the reason integration_deleted
-- and returns them (C-06.FR-16).
-- name: ResolveIntegrationAlerts :many
UPDATE alerts
SET status = 'resolved', resolved_at = @resolved_at::timestamptz, resolve_reason = 'integration_deleted',
    resolve_reason_text = @reason_text::text, updated_at = @updated_at::timestamptz
WHERE org_id = @org_id AND integration_id = @integration_id AND status = 'firing'
RETURNING id, fingerprint, episode;

-- ClearTruncation ends the truncation of every groupKey of a deleted Integration and returns how many were truncated.
-- name: ClearTruncation :execrows
UPDATE alertmanager_groups
SET truncated = false, truncated_since = NULL
WHERE org_id = @org_id AND integration_id = @integration_id AND truncated;

-- FindReplayIntegration finds an Integration that is not deleted by its name, for muster ingest replay.
-- name: FindReplayIntegration :one
SELECT id, public_id, name
FROM integrations
WHERE org_id = @org_id AND name = @name AND deleted_at IS NULL;

-- ReplaySnapshots sets the Stored Snapshots received since @since that left pending, of one Integration when it is
-- given, back to pending and marks them replayed (C-06.FR-17); it returns the Integration of each.
-- name: ReplaySnapshots :many
UPDATE stored_snapshots
SET state = 'pending', processed_at = NULL, processing_error = NULL, replayed_at = @replayed_at::timestamptz
WHERE org_id = @org_id AND received_at >= @since::timestamptz AND state <> 'pending'
  AND (sqlc.narg('integration_id')::bigint IS NULL OR integration_id = sqlc.narg('integration_id')::bigint)
RETURNING integration_id;

-- FindRoutesIntegration finds an Integration that is not deleted, for its learned Alertmanager routes.
-- name: FindRoutesIntegration :one
SELECT id, builtin
FROM integrations
WHERE org_id = @org_id AND public_id = @public_id AND deleted_at IS NULL;

-- ListAlertmanagerRoutes lists the Alertmanager routes of an Integration in the order of their paths, with the
-- learned repeat interval and the count of their truncated groupKeys.
-- name: ListAlertmanagerRoutes :many
SELECT r.route_path, r.learned_repeat_interval_ms,
       (SELECT count(*)
        FROM alertmanager_groups g
        WHERE g.org_id = @org_id AND g.alertmanager_route_id = r.id AND g.truncated)::bigint AS truncated_group_count
FROM alertmanager_routes r
WHERE r.org_id = @org_id AND r.integration_id = @integration_id
ORDER BY r.route_path, r.id;

-- GetAlertRetention returns retention.alert_details of an Organization, in days.
-- name: GetAlertRetention :one
SELECT retention_alert_details_days
FROM organizations
WHERE id = @org_id;

-- DeleteExpiredAlerts deletes at most @batch_size Alerts resolved before @cutoff, with their presences (the foreign
-- key cascades); rows another transaction holds wait for the next run. The batch is chosen once, in a materialized
-- CTE, as PruneLinkRequests does: a subquery that a plan scans again for each deleted row skips the rows the statement
-- already deleted, as locked by itself, and takes more than the batch.
-- name: DeleteExpiredAlerts :execrows
WITH doomed AS MATERIALIZED (
    SELECT e.id
    FROM alerts e
    WHERE e.org_id = @org_id AND e.status = 'resolved' AND e.resolved_at < @cutoff::timestamptz
    ORDER BY e.resolved_at
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED
)
DELETE FROM alerts a
USING doomed d
WHERE a.org_id = @org_id AND a.id = d.id;

-- LockIntegrationName locks the Integration's row and reads its current name, before a Snapshot that changed the
-- truncation of a groupKey counts the truncated groupKeys: the lanes of the Integration decide MusterSnapshotTruncated
-- one after the other, each seeing what the earlier ones committed. A rename in progress commits first; one that starts
-- later waits for the Snapshot's transaction and then sees its raise.
-- name: LockIntegrationName :one
SELECT name
FROM integrations
WHERE org_id = @org_id AND id = @integration_id
FOR NO KEY UPDATE;

-- ListLiveIntegrations lists the Integrations whose Heartbeat is live, for the Stale scan; the built-in one never has a
-- Heartbeat.
-- name: ListLiveIntegrations :many
SELECT id
FROM integrations
WHERE org_id = @org_id AND deleted_at IS NULL AND heartbeat_state = 'live' AND NOT builtin
ORDER BY id;

-- HasPendingSnapshots reports whether an Integration has Stored Snapshots received since @horizon that wait for
-- processing; the Stale scan leaves such an Integration to the next run, so that it never resolves an Alert that a
-- Snapshot waiting in the queue still lists.
-- name: HasPendingSnapshots :one
SELECT EXISTS (SELECT 1
               FROM stored_snapshots
               WHERE org_id = @org_id AND integration_id = @integration_id AND state = 'pending'
                 AND received_at >= @horizon::timestamptz)::boolean AS pending;

-- ListStalePresences lists the active presences of an Integration that are Stale at the liveness clock @clock_ms: the
-- clock is more than stale_after of their Alertmanager route past their reference, which is the clock when they were
-- last listed or, while their groupKey is truncated, the clock at its last Snapshot. stale_after is @factor learned
-- repeat intervals, or @unlearned_ms before one is learned.
-- name: ListStalePresences :many
SELECT p.alert_id, p.alertmanager_group_id
FROM alert_presences p
JOIN alertmanager_groups g ON g.org_id = @org_id AND g.id = p.alertmanager_group_id
JOIN alertmanager_routes r ON r.org_id = @org_id AND r.id = g.alertmanager_route_id
WHERE p.org_id = @org_id AND p.integration_id = @integration_id AND p.state IN ('listed', 'missed')
  AND CASE WHEN g.truncated THEN greatest(p.last_seen_clock_ms, g.last_snapshot_clock_ms)
           ELSE p.last_seen_clock_ms END
      + coalesce(r.learned_repeat_interval_ms * @factor::bigint, @unlearned_ms::bigint) < @clock_ms::bigint
ORDER BY p.alert_id, p.alertmanager_group_id;

-- MarkPresencesStale makes active presences, given as parallel arrays of Alert and Alertmanager group ids, Stale.
-- name: MarkPresencesStale :exec
UPDATE alert_presences p
SET state = 'stale', missed_since = NULL
WHERE p.org_id = @org_id AND p.state IN ('listed', 'missed')
  AND (p.alert_id, p.alertmanager_group_id) IN (SELECT unnest(@alert_ids::bigint[]),
                                                       unnest(@alertmanager_group_ids::bigint[]));

-- ResolveStaleAlerts resolves, with the reason stale, the firing Alerts among @alert_ids that have no active presence
-- left (C-06.FR-7), and returns them.
-- name: ResolveStaleAlerts :many
UPDATE alerts a
SET status = 'resolved', resolved_at = @resolved_at::timestamptz, resolve_reason = 'stale',
    resolve_reason_text = @reason_text::text, updated_at = @updated_at::timestamptz
WHERE a.org_id = @org_id AND a.integration_id = @integration_id AND a.id = ANY(@alert_ids::bigint[])
  AND a.status = 'firing'
  AND NOT EXISTS (SELECT 1
                  FROM alert_presences o
                  WHERE o.org_id = @org_id AND o.alert_id = a.id AND o.state IN ('listed', 'missed'))
RETURNING a.id, a.fingerprint, a.episode;

-- ExpireTruncation ends the truncation of the groupKeys of an Integration whose last Snapshot is more than
-- stale_after of their Alertmanager route behind the liveness clock @clock_ms (C-06.FR-6), and returns how many ended.
-- name: ExpireTruncation :execrows
UPDATE alertmanager_groups g
SET truncated = false, truncated_since = NULL
FROM alertmanager_routes r
WHERE g.org_id = @org_id AND g.integration_id = @integration_id AND g.truncated
  AND r.org_id = @org_id AND r.id = g.alertmanager_route_id
  AND g.last_snapshot_clock_ms + coalesce(r.learned_repeat_interval_ms * @factor::bigint, @unlearned_ms::bigint)
      < @clock_ms::bigint;

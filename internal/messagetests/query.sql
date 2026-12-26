-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

-- Read the Destination before its Connection, in the same order as a
-- Destination save. Release both locks before any interactive read.
-- Repeat under the same locks when checking the result of that read.
-- name: LockMessageTestDestination :one
SELECT id, public_id, name, type, version, is_test, connection_id,
       mattermost_team_id, mattermost_channel_id,
       telegram_channel_id, telegram_channel_chat_id, telegram_discussion_chat_id,
       slack_channel_id, bridge_channel_id
FROM destinations
WHERE org_id = @org_id AND public_id = @public_id AND deleted_at IS NULL
FOR SHARE;

-- Read credentials only through connections.GetConnection on this transaction.
-- name: LockMessageTestConnection :one
SELECT public_id FROM connections
WHERE org_id = @org_id AND id = @connection_id AND type = @channel AND deleted_at IS NULL
FOR SHARE;

-- The UI sees only committed availability. A missing row or an earlier
-- binary cannot authorize a session.
-- name: MessageTestsReady :one
SELECT (phase = 'active' AND editor_ready)::boolean
FROM message_profile_upgrade WHERE org_id = @org_id;

-- Check again inside the session transaction. SHARE also conflicts with
-- the non-key update closing the gate on an incompatible registration.
-- name: LockMessageTestGate :one
SELECT (phase = 'active' AND editor_ready)::boolean
FROM message_profile_upgrade WHERE org_id = @org_id
FOR SHARE;

-- Check liveness and both drains before doing work or waiting for a
-- writer. A caller must identify its own live registration.
-- name: EditorActivationCandidate :one
SELECT EXISTS (
    SELECT FROM message_profile_upgrade u
    WHERE u.org_id = @org_id AND u.phase = 'active' AND NOT u.editor_ready
      AND u.editor_since <= @live_since::timestamptz
      AND EXISTS (SELECT FROM message_profile_drain h
                  WHERE h.singleton AND h.registered AND h.editor_legacy_at <= @live_since)
      AND EXISTS (SELECT FROM replicas r WHERE r.replica_id = @replica_id::text AND r.replica_id <> ''
                  AND r.refreshed_at > @live_since AND r.message_profile_phase >= 3)
      AND NOT EXISTS (SELECT FROM replicas r WHERE r.refreshed_at > @live_since AND r.message_profile_phase < 3)
      AND NOT EXISTS (SELECT FROM message_profile_dirty d WHERE d.org_id = @org_id)
)::boolean;

-- Use in two separate short transactions. First fence writers that saw
-- an earlier open gate. Keep this revision and release the phase lock
-- before scanning retained leases. Take the lock again before the final
-- fresh-snapshot activation check. Only the phase row needs a lock.
-- name: LockEditorActivation :one
SELECT h.editor_claim_revision
FROM message_profile_upgrade u CROSS JOIN message_profile_drain h
WHERE u.org_id = @org_id AND u.phase = 'active' AND NOT u.editor_ready
  AND h.singleton AND h.registered
FOR UPDATE OF u;

-- Read retained deadlines in one snapshot without the phase lock. A
-- competing activation invalidates the first lock even if a previous
-- replica has already closed the gate again. Restart at that lock on
-- a different revision, an open gate or an absent or unsupported owner.
-- name: RetainedEditorClaims :one
WITH held AS (
    SELECT d.lease_owner, d.lease_until FROM deliveries d
    WHERE d.org_id = @org_id AND d.state <> 'pending' AND d.lease_until > @real_now::timestamptz
    UNION ALL SELECT t.lease_owner, t.lease_until FROM thread_replies t
    WHERE t.org_id = @org_id AND t.state NOT IN ('pending', 'collecting') AND t.lease_until > @real_now
), owners AS (
    SELECT coalesce(h.lease_owner, '') AS owner, max(h.lease_until) AS deadline
    FROM held h GROUP BY h.lease_owner
)
SELECT h.editor_claim_revision AS claim_revision,
       coalesce(jsonb_object_agg(o.owner, o.deadline) FILTER (WHERE o.owner IS NOT NULL), '{}')::jsonb AS retained
FROM message_profile_drain h
LEFT JOIN owners o ON true
LEFT JOIN replicas r ON r.replica_id = o.owner AND o.owner <> ''
    AND r.refreshed_at > @live_since::timestamptz AND r.message_profile_phase >= 3
WHERE h.singleton AND h.registered AND h.editor_claim_revision = @fence_revision::bigint
  AND EXISTS (SELECT FROM message_profile_upgrade u
              WHERE u.org_id = @org_id AND u.phase = 'active' AND NOT u.editor_ready)
GROUP BY h.editor_claim_revision
HAVING bool_and(o.owner IS NULL OR r.replica_id IS NOT NULL);

-- A new statement after LockEditorActivation sees earlier commits. Use
-- only the pending queue indexes and the verified retained deadlines.
-- Opening advances the revision too: an old scan must never be usable
-- across an intervening activation and return of an incompatible reader.
-- name: ActivateMessageTests :execrows
WITH live AS (
    SELECT replica_id, message_profile_phase FROM replicas WHERE refreshed_at > @live_since::timestamptz
), claims AS (
    SELECT d.lease_owner, false AS ingest FROM deliveries d
    WHERE d.org_id = @org_id AND d.state = 'pending' AND d.lease_until > @real_now::timestamptz
    UNION ALL SELECT t.lease_owner, false FROM thread_replies t
    WHERE t.org_id = @org_id AND t.state IN ('pending', 'collecting') AND t.lease_until > @real_now
    UNION ALL SELECT c.key, false FROM jsonb_each_text(@retained::jsonb) c WHERE c.value::timestamptz > @real_now
    UNION ALL SELECT w.leased_by, false FROM open_group_updates w WHERE w.org_id = @org_id AND w.lease_until > @real_now
    UNION ALL SELECT m.lease_owner, false FROM timers m WHERE m.org_id = @org_id AND m.lease_until > @real_now
    UNION ALL SELECT i.lease_owner, true FROM ingest_claims i WHERE i.org_id = @org_id AND i.lease_until > @real_now
), activated AS (
    UPDATE message_profile_upgrade u SET editor_ready = true
    WHERE u.org_id = @org_id AND u.phase = 'active' AND NOT u.editor_ready
      AND current_setting('muster.message_profile_writer', true) = '2'
      AND u.editor_since <= @live_since
      AND EXISTS (SELECT FROM message_profile_drain h
                  WHERE h.singleton AND h.registered AND h.editor_legacy_at <= @live_since
                    AND h.editor_claim_revision = @claim_revision::bigint)
      AND jsonb_typeof(@retained::jsonb) = 'object'
      AND EXISTS (SELECT FROM live WHERE replica_id = @replica_id::text AND replica_id <> '' AND message_profile_phase >= 3)
      AND NOT EXISTS (SELECT FROM live WHERE message_profile_phase < 3)
      AND NOT EXISTS (SELECT FROM message_profile_dirty d WHERE d.org_id = @org_id)
      AND NOT EXISTS (SELECT FROM open_group_updates w
                      WHERE w.org_id = @org_id AND NOT w.presentation_work
                        AND w.kind IN ('route_message_labels', 'route_message_settings', 'organization_message_settings'))
      AND NOT EXISTS (SELECT FROM claims c WHERE NOT EXISTS (
          SELECT FROM live r WHERE r.message_profile_phase >= 3 AND r.replica_id <> ''
            AND (c.lease_owner = r.replica_id OR (c.ingest AND c.lease_owner = r.replica_id || '/stale-scan'))))
    RETURNING true
)
UPDATE message_profile_drain SET editor_claim_revision = editor_claim_revision + 1
WHERE singleton AND EXISTS (SELECT FROM activated);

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

-- Only isolated development can use local fakes before activation. Both
-- supported upgrades predate 0096 and lack this fresh Organization cutoff.
-- Recheck the caller, live registrations and C-44 claims after the wait.
-- The shared lock permits an ordinary C-44 writer while excluding activation.
-- name: LockDevelopmentMessageTestGate :one
SELECT (phase = 'active' AND NOT preexisting AND NOT editor_ready
        AND editor_since IS NOT DISTINCT FROM '-infinity'::timestamptz)::boolean AS fresh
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

-- Opening does not reserve a slot or authorize any future request.
-- name: CreateMessageTestSession :one
INSERT INTO message_test_sessions (
    org_id, public_id, actor_kind, actor_id, editor_id, destination_id, destination_public_id,
    destination_version, connection_id, connection_version, channel, team_id, chat_id,
    discussion_chat_id, binding_key_id, binding_digest, source_access, created_at, last_activity_at
) VALUES (
    @org_id, @public_id, @actor_kind, @actor_id, @editor_id, @destination_id, @destination_public_id,
    @destination_version, @connection_id, @connection_version, @channel, @team_id, @chat_id,
    @discussion_chat_id, @binding_key_id, @binding_digest, @source_access, @now, @now
)
RETURNING *;

-- Always lock the session before its slots. Read the business clock after
-- the wait and reject idle sessions before using even a recorded result.
-- name: LockMessageTestSession :one
SELECT * FROM message_test_sessions
WHERE org_id = @org_id AND public_id = @public_id AND editor_id = @editor_id
  AND actor_kind = @actor_kind AND actor_id = @actor_id
FOR UPDATE;

-- name: CountMessageTestPosts :one
SELECT count(*) FROM message_test_posts
WHERE org_id = @org_id AND session_id = @session_id
  AND removal_state NOT IN ('removed', 'absent', 'removed_or_absent');

-- name: CurrentMessageTestPost :one
SELECT * FROM message_test_posts
WHERE org_id = @org_id AND session_id = @session_id AND is_current
  AND slot = @slot AND root_generation = @root_generation;

-- name: MessageTestOperationByKey :one
SELECT * FROM message_test_operations
WHERE org_id = @org_id AND session_id = @session_id AND operation_key = @operation_key;

-- name: MessageTestOperationByID :one
SELECT * FROM message_test_operations
WHERE org_id = @org_id AND session_id = @session_id AND public_id = @public_id;

-- The last attempt in a slot is the only one that can offer replacement.
-- Order by acceptance under the session lock, even at a frozen clock.
-- name: LatestMessageTestOperation :one
SELECT * FROM message_test_operations
WHERE org_id = @org_id AND session_id = @session_id AND slot = @slot
ORDER BY id DESC LIMIT 1;

-- A failed replacement cannot hide an earlier uncertain publication.
-- An empty slot alone does not establish permission to create.
-- name: UncertainMessageTestPublication :one
SELECT EXISTS (
    SELECT FROM message_test_operations
    WHERE org_id = @org_id AND session_id = @session_id AND slot = @slot
      AND root_generation = @root_generation AND state = 'unknown' AND intent IN ('create', 'replace')
)::boolean;

-- Root changes exclude work on any reply, including a reply already
-- claimed by another replica. Distinct event slots remain independent.
-- name: MessageTestSlotBusy :one
SELECT EXISTS (
    SELECT FROM message_test_operations
    WHERE org_id = @org_id AND session_id = @session_id AND state IN ('accepted', 'started')
      AND (@slot::text = 'root' OR slot IN ('root', @slot) OR intent = 'remove')
)::boolean;

-- Use the same locked session for the checks above and acceptance. Commit
-- the accepted row and Audit log entry before starting the interactive path.
-- name: AcceptMessageTestOperation :one
INSERT INTO message_test_operations (
    org_id, session_id, public_id, operation_key, request_digest, content_digest, source_access,
    intent, slot, root_generation, slot_revision, replaces_operation_id, post_id, accepted_at, audit_context
) VALUES (
    @org_id, @session_id, @public_id, @operation_key, @request_digest, @content_digest, @source_access,
    @intent, @slot, @root_generation, @slot_revision, @replaces_operation_id, @post_id, @now, @audit_context
)
RETURNING *;

-- After limiter waits recheck gate, rights, address, capability, expiry
-- and slot in the same transaction. Dispatch only on a successful commit.
-- Skip a competing locker instead of starting with a probe from before
-- the wait. The caller bounds all other lock waits in this transaction.
-- name: StartMessageTestOperation :one
UPDATE message_test_operations o
SET state = 'started', started_by = @replica_id::text, started_at = @now::timestamptz,
    claim_until = @deadline::timestamptz
WHERE o.org_id = @org_id AND o.session_id = @session_id AND o.id = (
    SELECT c.id FROM message_test_operations c
    WHERE c.org_id = @org_id AND c.session_id = @session_id AND c.id = @operation_id
    FOR UPDATE SKIP LOCKED
)
  AND o.state = 'accepted' AND o.request_digest = @request_digest
RETURNING *;

-- A preflight refusal never crosses the dispatch boundary.
-- name: RefuseMessageTestOperation :one
UPDATE message_test_operations
SET state = 'failed', reason = @reason, finished_at = @now::timestamptz
WHERE org_id = @org_id AND session_id = @session_id AND id = @operation_id AND state = 'accepted'
RETURNING *;

-- Hold the parent locks for a read, a late result or a batch of idle
-- sessions. Only started work can have reached the messenger. A live
-- accepted operation remains resumable through an authorized repeat.
-- name: ExpireMessageTestClaims :many
UPDATE message_test_operations o
SET state = CASE WHEN o.state = 'started' THEN 'unknown' ELSE 'failed' END,
    reason = CASE WHEN o.state = 'started' THEN 'outcome_unknown' ELSE 'unavailable' END,
    finished_at = @now::timestamptz
WHERE o.org_id = @org_id AND o.session_id = ANY(@session_ids::bigint[])
  AND o.state IN ('accepted', 'started')
  AND (o.claim_until <= @real_now::timestamptz OR EXISTS (
      SELECT FROM message_test_sessions s
      WHERE s.org_id = @org_id AND s.id = o.session_id AND s.last_activity_at <= @idle_before::timestamptz
  ))
RETURNING *;

-- Commit together with any slot change, new address, activity and audit.
-- Zero rows invalidates the entire result transaction.
-- name: FinishMessageTestOperation :one
UPDATE message_test_operations
SET state = @outcome::text, reason = @reason, finished_at = @now::timestamptz,
    post_id = coalesce(sqlc.narg(confirmed_post_id)::bigint, post_id)
WHERE org_id = @org_id AND session_id = @session_id AND id = @operation_id
  AND state = 'started' AND started_by = @replica_id::text AND claim_until > @real_now::timestamptz
  AND @outcome IN ('succeeded', 'failed', 'unknown')
RETURNING *;

-- Advance the generation only for a new publication. Updating the current
-- message increments its revision while keeping its original address.
-- name: ConfirmMessageTestRoot :one
UPDATE message_test_sessions
SET root_generation = root_generation + CASE WHEN @new_root::boolean THEN 1 ELSE 0 END,
    root_revision = root_revision + 1, source_access = @source_access,
    last_activity_at = greatest(last_activity_at, @now::timestamptz)
WHERE org_id = @org_id AND id = @session_id AND last_activity_at > @idle_before::timestamptz
  AND root_generation = @expected_generation::bigint AND root_revision = @expected_revision::bigint
RETURNING *;

-- A new generation begins without any current reply or discussion copy.
-- Preserve the exact earlier addresses for manual cleanup.
-- name: RetireMessageTestGeneration :execrows
UPDATE message_test_posts SET is_current = false
WHERE org_id = @org_id AND session_id = @session_id AND root_generation = @root_generation AND is_current;

-- name: RecordMessageTestRoot :one
INSERT INTO message_test_posts (
    org_id, session_id, root_generation, slot, revision, is_current,
    in_discussion, message_id, thread_ref, published_at
) VALUES (
    @org_id, @session_id, @root_generation, 'root', @revision, true,
    false, @message_id, @thread_ref, @published_at
)
RETURNING *;

-- name: RecordMessageTestRootEdit :one
UPDATE message_test_posts SET revision = revision + 1
WHERE org_id = @org_id AND session_id = @session_id AND id = @post_id
  AND slot = 'root' AND is_current AND root_generation = @root_generation AND revision = @revision
  AND removal_state = 'pending'
RETURNING *;

-- Keep the original target while recording the outcomes of abandoned
-- operations, even if the Destination has since changed or been removed.
-- name: LockIdleMessageTestSessions :many
SELECT id, destination_public_id FROM message_test_sessions
WHERE org_id = @org_id AND last_activity_at <= @idle_before::timestamptz
ORDER BY last_activity_at, id LIMIT @batch_size::integer FOR UPDATE SKIP LOCKED;

-- Delete only the locked batch, after the outcome entries in this same
-- transaction. A pending operation must never disappear in a cascade.
-- name: PruneMessageTestSessions :execrows
DELETE FROM message_test_sessions s
WHERE s.org_id = @org_id AND s.id = ANY(@session_ids::bigint[])
  AND s.last_activity_at <= @idle_before::timestamptz AND NOT EXISTS (
      SELECT FROM message_test_operations o
      WHERE o.org_id = @org_id AND o.session_id = s.id AND o.state IN ('accepted', 'started')
  );

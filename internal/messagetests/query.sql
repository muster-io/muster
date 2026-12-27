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

-- After the gate lock, take a fresh real-clock cutoff. A missing caller
-- cannot exercise an open gate. Neither a display version nor readiness
-- on a different replica establishes this process's support.
-- name: MessageTestCallerReady :one
SELECT EXISTS (
    SELECT FROM replicas r
    WHERE r.replica_id = @replica_id::text AND r.replica_id <> ''
      AND r.refreshed_at > @live_since::timestamptz AND r.message_profile_phase >= 3
      AND NOT EXISTS (
          SELECT FROM replicas other
          WHERE other.refreshed_at > @live_since AND other.message_profile_phase < 3)
)::boolean;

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

-- An automatic copy is a separate address for cleanup, not a second
-- message sent by the editor.
-- name: CountMessageTestPosts :one
SELECT count(*) FROM message_test_posts
WHERE org_id = @org_id AND session_id = @session_id
  AND slot <> 'discussion_copy' AND removal_state NOT IN ('removed', 'absent', 'removed_or_absent');

-- Learn only copies of confirmed publications. A copy may arrive before
-- the response or after a replacement. The latter stays non-current.
-- Materialize the Telegram parents before converting their numeric IDs.
-- The session lock serializes attachment with publication and retirement.
-- name: BindMessageTestDiscussionCopies :execrows
WITH parents AS MATERIALIZED (
    SELECT p.org_id, p.session_id, p.root_generation, p.is_current, p.message_id, p.published_at,
           s.connection_id, s.chat_id, s.discussion_chat_id
    FROM message_test_posts p
    JOIN message_test_sessions s ON s.org_id = p.org_id AND s.id = p.session_id
    WHERE p.org_id = @org_id AND p.session_id = @session_id AND s.channel = 'telegram'
      AND p.slot = 'root' AND p.removal_state NOT IN ('removed', 'absent', 'removed_or_absent')
      AND NOT EXISTS (
          SELECT FROM message_test_posts d
          WHERE d.org_id = p.org_id AND d.session_id = p.session_id
            AND d.root_generation = p.root_generation AND d.slot = 'discussion_copy')
)
INSERT INTO message_test_posts (
    org_id, session_id, root_generation, slot, revision, is_current,
    in_discussion, message_id, thread_ref, published_at
)
SELECT p.org_id, p.session_id, p.root_generation, 'discussion_copy', 1, p.is_current,
       true, c.copy_message_id::text, p.message_id, p.published_at
FROM parents p
JOIN telegram_post_copies c ON c.org_id = p.org_id AND c.connection_id = p.connection_id
    AND c.channel_chat_id = p.chat_id::bigint AND c.channel_message_id = p.message_id::bigint
    AND c.discussion_chat_id = p.discussion_chat_id::bigint
WHERE c.org_id = @org_id AND c.copy_message_id > 0
ON CONFLICT DO NOTHING;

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
WHERE org_id = @org_id AND session_id = @session_id AND slot = @slot AND intent <> 'remove'
  AND (@slot::text = 'root' OR root_generation = @root_generation)
ORDER BY id DESC LIMIT 1;

-- The last attempt carries the current revision even after a failed or
-- unknown send. Historical generations are visible only by operation ID.
-- name: ListMessageTestReplyOperations :many
SELECT DISTINCT ON (slot) * FROM message_test_operations
WHERE org_id = @org_id AND session_id = @session_id AND root_generation = @root_generation
  AND slot NOT IN ('root', 'discussion_copy') AND intent <> 'remove'
ORDER BY slot, id DESC;

-- A failed attempt can use a different source from the confirmed reply.
-- Recheck the current source too, for one slot or the entire session.
-- name: ListMessageTestReplySources :many
SELECT DISTINCT ON (p.slot) o.source_access
FROM message_test_posts p
JOIN message_test_operations o
  ON o.org_id = p.org_id AND o.session_id = p.session_id AND o.post_id = p.id
WHERE p.org_id = @org_id AND p.session_id = @session_id AND p.root_generation = @root_generation
  AND p.is_current AND p.slot NOT IN ('root', 'discussion_copy') AND (@slot::text = '' OR p.slot = @slot)
  AND o.slot = p.slot AND o.root_generation = p.root_generation AND o.state = 'succeeded' AND o.intent <> 'remove'
ORDER BY p.slot, o.id DESC;

-- A failed replacement cannot hide an earlier uncertain publication.
-- An empty slot alone does not establish permission to create.
-- name: UncertainMessageTestPublication :one
SELECT EXISTS (
    SELECT FROM message_test_operations
    WHERE org_id = @org_id AND session_id = @session_id AND slot = @slot
      AND root_generation = @root_generation AND state = 'unknown' AND intent IN ('create', 'replace')
)::boolean;

-- Root changes exclude work on any reply, including a reply already
-- claimed by another replica. Only Bridge creations, including confirmed
-- replacements, share a mutable Thread reference across event slots.
-- name: MessageTestSlotBusy :one
SELECT EXISTS (
    SELECT FROM message_test_operations
    WHERE org_id = @org_id AND session_id = @session_id AND state IN ('accepted', 'started')
      AND (@slot::text = 'root' OR slot IN ('root', @slot) OR intent = 'remove'
           OR (@bridge_create::boolean AND intent IN ('create', 'replace')))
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

-- A reply renews the session only in the generation it addressed. Leave
-- the root revision and its source alone. The operation holds the reply
-- source. The session lock covers this check and all post writes below.
-- name: ConfirmMessageTestReply :execrows
UPDATE message_test_sessions s
SET last_activity_at = greatest(s.last_activity_at, @now::timestamptz)
WHERE s.org_id = @org_id AND s.id = @session_id AND s.last_activity_at > @idle_before::timestamptz
  AND s.root_generation = @expected_generation::bigint AND @slot::text NOT IN ('root', 'discussion_copy')
  AND EXISTS (
      SELECT FROM message_test_posts r
      WHERE r.org_id = s.org_id AND r.session_id = s.id AND r.root_generation = s.root_generation
        AND r.slot = 'root' AND r.is_current AND r.message_id = @root_message_id::text AND r.removal_state = 'pending')
  AND coalesce((
      SELECT p.revision FROM message_test_posts p
      WHERE p.org_id = s.org_id AND p.session_id = s.id AND p.root_generation = s.root_generation
        AND p.slot = @slot AND p.is_current
  ), 0) = @expected_revision::bigint;

-- Only a confirmed Bridge creation advances the reference for subsequent
-- replies. Editing uses the reference stored on the reply itself.
-- name: SetMessageTestThreadRef :execrows
UPDATE message_test_posts SET thread_ref = @next_ref::text
WHERE org_id = @org_id AND session_id = @session_id AND root_generation = @root_generation
  AND slot = 'root' AND is_current AND message_id = @root_message_id::text AND removal_state = 'pending'
  AND thread_ref IS NOT DISTINCT FROM sqlc.narg(previous_ref)::text AND @next_ref <> '';

-- A new generation begins without any current reply or discussion copy.
-- Preserve the exact earlier addresses for manual cleanup.
-- name: RetireMessageTestGeneration :execrows
UPDATE message_test_posts SET is_current = false
WHERE org_id = @org_id AND session_id = @session_id AND root_generation = @root_generation AND is_current;

-- A confirmed new reply retires only its own previous address.
-- name: RetireMessageTestReply :execrows
UPDATE message_test_posts SET is_current = false
WHERE org_id = @org_id AND session_id = @session_id AND root_generation = @root_generation
  AND slot = @slot AND slot NOT IN ('root', 'discussion_copy')
  AND is_current AND revision = @revision AND removal_state = 'pending';

-- name: RecordMessageTestPost :one
INSERT INTO message_test_posts (
    org_id, session_id, root_generation, slot, revision, is_current,
    in_discussion, message_id, thread_ref, published_at
) VALUES (
    @org_id, @session_id, @root_generation, @slot, @revision, true,
    @in_discussion, @message_id, @thread_ref, @published_at
)
RETURNING *;

-- name: RecordMessageTestEdit :one
UPDATE message_test_posts SET revision = revision + 1
WHERE org_id = @org_id AND session_id = @session_id AND id = @post_id
  AND slot = @slot AND is_current AND root_generation = @root_generation AND revision = @revision
  AND removal_state = 'pending'
RETURNING *;

-- Select only the locked session's confirmed addresses. Multiple posts
-- can occupy the same event across replacements, including in a single
-- generation. The session lock serializes writes between these reads.
-- name: ListMessageTestCleanupPosts :many
SELECT * FROM message_test_posts
WHERE org_id = @org_id AND session_id = @session_id
ORDER BY CASE slot WHEN 'root' THEN 2 WHEN 'discussion_copy' THEN 1 ELSE 0 END,
         root_generation, id;

-- A later edit with an unknown outcome may have changed the content
-- at the same address. Keep every such source until a confirmed write
-- supersedes it. The session lock orders writes to each post by ID.
-- Unlocated publications stay distinct and confer no delete address.
-- name: ListMessageTestCleanupSources :many
WITH writes AS (
    SELECT id, post_id, intent, slot, root_generation, slot_revision, state, source_access,
           max(id) FILTER (WHERE state = 'succeeded') OVER (PARTITION BY post_id) AS confirmed_id
    FROM message_test_operations
    WHERE org_id = @org_id AND session_id = @session_id
      AND ((state = 'succeeded' AND intent <> 'remove' AND post_id IS NOT NULL)
        OR (state = 'unknown' AND intent = 'update' AND post_id IS NOT NULL)
        OR (state = 'unknown' AND intent IN ('create', 'replace') AND post_id IS NULL))
)
SELECT post_id, intent, slot, root_generation, slot_revision, state, source_access
FROM writes
WHERE post_id IS NULL OR id >= confirmed_id;

-- At most one pending removal per session. A duplicate request can resume
-- that accepted attempt only under the original request digest. Reads
-- expose progress separately from the publication and edit history.
-- name: LastMessageTestRemoval :one
SELECT * FROM message_test_operations
WHERE org_id = @org_id AND session_id = @session_id AND intent = 'remove'
ORDER BY id DESC LIMIT 1;

-- Between two removals a different request can win the session lock.
-- End the pass on any intervening operation, even one already finished.
-- name: MessageTestCleanupSuperseded :one
SELECT EXISTS (
    SELECT FROM message_test_operations
    WHERE org_id = @org_id AND session_id = @session_id AND id > @after_operation_id::bigint
)::boolean;

-- Record the checked outcome in the transaction finishing this exact
-- operation, including an expired claim discovered by an active read.
-- Never change the message revision, address or publication history.
-- name: RecordMessageTestRemoval :execrows
UPDATE message_test_posts p
SET removal_state = @removal_state, removal_checked_at = o.finished_at
FROM message_test_operations o
WHERE p.org_id = @org_id AND p.session_id = @session_id AND p.id = @post_id
  AND o.org_id = @org_id AND o.session_id = p.session_id AND o.post_id = p.id
  AND o.id = @operation_id::bigint AND o.intent = 'remove'
  AND o.root_generation = p.root_generation AND o.slot = p.slot AND o.slot_revision = p.revision
  AND p.removal_state NOT IN ('removed', 'absent', 'removed_or_absent')
  AND ((o.state = 'succeeded' AND @removal_state IN ('removed', 'absent', 'removed_or_absent'))
    OR (o.state = 'failed' AND @removal_state IN ('absent', 'unsupported', 'inaccessible', 'retryable'))
    OR (o.state = 'unknown' AND @removal_state = 'unknown'));

-- Only a newly confirmed deletion advances activity. Absence and Bridge
-- v1's combined 204 result settle the address without advancing the clock.
-- Use the same original idle deadline and owner checks as for a send.
-- name: RenewMessageTestCleanup :execrows
UPDATE message_test_sessions s
SET last_activity_at = greatest(s.last_activity_at, @now::timestamptz)
WHERE s.org_id = @org_id AND s.id = @session_id::bigint
  AND s.last_activity_at > @idle_before::timestamptz
  AND EXISTS (
      SELECT FROM message_test_posts p
      WHERE p.org_id = s.org_id AND p.session_id = s.id AND p.id = @post_id::bigint
        AND p.removal_state = 'removed' AND p.removal_checked_at = @now
  );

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

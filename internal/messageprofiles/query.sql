-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

-- Serialize two starters and a concurrent change to the Organization default.
-- name: LockOrganization :one
SELECT id FROM organizations WHERE id = @org_id FOR NO KEY UPDATE;

-- name: EnsureBuiltin :exec
INSERT INTO message_profiles (org_id, public_id, system_key, name, format_version, document, created_at, updated_at)
SELECT @org_id, @public_id::text, @system_key::text, @name::text, @format_version::bigint, @document::jsonb,
       @created_at::timestamptz, @created_at::timestamptz
WHERE NOT EXISTS (SELECT 1 FROM message_profiles WHERE org_id = @org_id AND system_key = @system_key)
ON CONFLICT (org_id, system_key) DO NOTHING;

-- name: EnsureSettings :exec
UPDATE organizations AS o
SET default_message_profile_id = coalesce(o.default_message_profile_id, p.id),
    message_status_styles = coalesce(o.message_status_styles, @styles::jsonb)
FROM message_profiles p
WHERE o.id = @org_id AND p.org_id = @org_id AND p.system_key = 'compact'
    AND (o.default_message_profile_id IS NULL OR o.message_status_styles IS NULL);

-- The current choice, palette and page share a snapshot. Even a cursor beyond the
-- last profile returns the settings. Do not select the Organization's Secrets.
-- name: ListProfiles :many
SELECT chosen.public_id AS default_public_id, o.message_status_styles, o.message_label_exclusions,
       p.id, p.public_id, p.system_key, p.name, p.created_at, p.version, p.managed_by, t.public_id AS team_public_id
FROM organizations o
JOIN message_profiles chosen ON chosen.org_id = @org_id AND chosen.id = o.default_message_profile_id
LEFT JOIN message_profiles p ON p.org_id = @org_id AND p.id > @after_id
LEFT JOIN teams t ON t.org_id = @org_id AND t.id = p.owning_team_id
WHERE o.id = @org_id
ORDER BY p.id
LIMIT @page_size;

-- name: GetProfile :one
SELECT p.public_id, p.system_key, p.name, p.created_at, p.version, p.managed_by, t.public_id AS team_public_id,
       p.format_version, p.content_revision, p.document
FROM message_profiles p
LEFT JOIN teams t ON t.org_id = @org_id AND t.id = p.owning_team_id
WHERE p.org_id = @org_id AND p.public_id = @public_id;

-- The Organization row serializes writes, copies and default selection. Take
-- share locks on referenced objects until the document and its audit commit.
-- name: LockProfileTeam :one
SELECT id FROM teams
WHERE org_id = @org_id AND public_id = @public_id AND deleted_at IS NULL
FOR SHARE;

-- name: LockProfileRules :many
SELECT public_id FROM link_rules
WHERE org_id = @org_id AND public_id = ANY(@ids::text[])
ORDER BY id
FOR SHARE;

-- name: InsertProfile :exec
INSERT INTO message_profiles
    (org_id, public_id, name, owning_team_id, managed_by, format_version, document, created_at, updated_at)
VALUES (@org_id, @public_id, @name, sqlc.narg('owning_team_id')::bigint, sqlc.narg('managed_by')::text,
        @format_version, @document, @now, @now);

-- name: UpdateProfile :execrows
UPDATE message_profiles
SET name = @name, managed_by = sqlc.narg('managed_by')::text,
    content_revision = content_revision + CASE WHEN document IS DISTINCT FROM @document::jsonb THEN 1 ELSE 0 END,
    document = @document::jsonb, version = version + 1, updated_at = @now
WHERE org_id = @org_id AND public_id = @public_id AND version = @expected AND system_key IS NULL;

-- Resolve inheritance and an explicit choice under the same Organization lock as
-- profile writes. A Team label never authorizes use of a Team profile.
-- name: RouteProfile :one
SELECT p.id, p.public_id, p.system_key, p.document, p.owning_team_id
FROM organizations o
JOIN message_profiles p ON p.org_id = @org_id
WHERE o.id = @org_id
  AND CASE WHEN @choice::text = '' THEN p.id = o.default_message_profile_id ELSE p.public_id = @choice::text END;

-- name: DependentRouteOverrides :many
SELECT r.message_overrides
FROM routes r
JOIN organizations o ON o.id = r.org_id
JOIN message_profiles p ON p.org_id = r.org_id AND p.id = coalesce(r.message_profile_id, o.default_message_profile_id)
WHERE r.org_id = @org_id AND p.public_id = @public_id AND r.deleted_at IS NULL AND r.message_overrides IS NOT NULL
ORDER BY r.id;

-- Authentication precedes acquiring the Organization lock. Recheck the active
-- credential, principal and current Role under share locks inside the transaction.
-- name: ImpactPermissions :many
WITH session_user_role AS (
    SELECT u.role
    FROM users u
    JOIN sessions s ON s.org_id = @org_id AND s.user_id = u.id
    WHERE u.org_id = @org_id AND u.id = @actor_id AND u.public_id = @actor_public_id AND u.status = 'active'
      AND s.id = @session_id AND s.state = 'active' AND s.ended_at IS NULL
      AND s.idle_expires_at > @now AND s.expires_at > @now
    FOR SHARE OF u, s
), token_owner AS (
    SELECT t.id, t.user_id, t.service_account_id
    FROM api_tokens t
    WHERE t.org_id = @org_id AND t.id = @token_id AND t.revoked_at IS NULL
      AND (t.expires_at IS NULL OR t.expires_at > @now)
    FOR SHARE
), personal AS (
    SELECT u.role FROM users u
    JOIN token_owner t ON u.id = t.user_id
    JOIN organizations o ON o.id = u.org_id
    WHERE u.org_id = @org_id AND u.id = @actor_id AND u.public_id = @actor_public_id AND u.status = 'active'
      AND (u.oidc_subject IS NULL OR
           (u.oidc_refused_at IS NULL AND (u.oidc_offline_token_ciphertext IS NOT NULL OR
            u.oidc_last_contact_at + o.oidc_token_grace_seconds * interval '1 second' >= @now::timestamptz)))
    FOR SHARE OF u
), account AS (
    SELECT a.role FROM service_accounts a
    JOIN token_owner t ON a.id = t.service_account_id
    WHERE a.org_id = @org_id AND a.id = @actor_id AND a.public_id = @actor_public_id AND a.status = 'active'
    FOR SHARE OF a
), scopes AS (
    SELECT permission FROM api_token_permissions
    WHERE org_id = @org_id AND api_token_id = @token_id
    FOR SHARE
)
SELECT rp.permission FROM role_permissions rp
WHERE rp.role IN (SELECT role FROM session_user_role UNION ALL SELECT role FROM account)
   OR (rp.role IN (SELECT role FROM personal) AND rp.permission IN (SELECT permission FROM scopes))
ORDER BY rp.permission
FOR SHARE OF rp;

-- LockOrganization is taken first, as in ordinary Route, Team and profile writes.
-- name: ImpactOrganization :one
SELECT o.public_id, o.name, o.version, o.managed_by, p.public_id AS default_profile
FROM organizations o
JOIN message_profiles p ON p.org_id = @org_id AND p.id = o.default_message_profile_id
WHERE o.id = @org_id;

-- name: ImpactTeams :many
SELECT id, public_id, version FROM teams
WHERE org_id = @org_id AND deleted_at IS NULL
ORDER BY id FOR SHARE;

-- name: ImpactProfiles :many
SELECT p.id, p.public_id, p.system_key, p.version, p.content_revision, t.public_id AS team_id
FROM message_profiles p
LEFT JOIN teams t ON t.org_id = @org_id AND t.id = p.owning_team_id
WHERE p.org_id = @org_id
ORDER BY p.id FOR NO KEY UPDATE OF p;

-- name: ImpactRoutes :many
SELECT r.public_id, r.name, r.version, r.managed_by, r.message_labels, r.message_layout, r.message_overrides,
       t.public_id AS team_id, p.public_id AS profile_id
FROM routes r
LEFT JOIN teams t ON t.org_id = @org_id AND t.id = r.owning_team_id
LEFT JOIN message_profiles p ON p.org_id = @org_id AND p.id = r.message_profile_id
WHERE r.org_id = @org_id AND r.deleted_at IS NULL
  AND (@all_routes::boolean OR r.public_id = @route_id::text
       OR (@profile_id::text <> '' AND coalesce(p.public_id, @inherited::text) = @profile_id::text))
ORDER BY r.id FOR NO KEY UPDATE OF r;

-- name: ApplyRouteChoice :execrows
UPDATE routes
SET owning_team_id = sqlc.narg('owning_team_id')::bigint, message_profile_id = sqlc.narg('message_profile_id')::bigint,
    message_labels = sqlc.narg('message_labels')::text[], message_layout = sqlc.narg('message_layout')::jsonb,
    message_overrides = sqlc.narg('message_overrides')::jsonb, managed_by = sqlc.narg('managed_by')::text,
    version = version + 1, updated_at = @now
WHERE org_id = @org_id AND public_id = @public_id AND version = @expected AND deleted_at IS NULL;

-- name: ApplyProfileDefault :execrows
UPDATE organizations
SET default_message_profile_id = @profile_id::bigint, managed_by = sqlc.narg('managed_by')::text,
    version = version + 1, updated_at = @now
WHERE id = @org_id AND version = @expected;

-- name: ApplyProfileChange :execrows
UPDATE message_profiles
SET owning_team_id = sqlc.narg('owning_team_id')::bigint, managed_by = sqlc.narg('managed_by')::text,
    content_revision = content_revision + CASE WHEN document IS DISTINCT FROM @document::jsonb THEN 1 ELSE 0 END,
    document = @document::jsonb, version = version + 1, updated_at = @now
WHERE org_id = @org_id AND public_id = @public_id AND version = @expected AND system_key IS NULL;

-- A soft-deleted Route cannot be selected, but still holds its foreign key.
-- name: ReleaseDeletedRoutes :exec
UPDATE routes SET message_profile_id = NULL
WHERE org_id = @org_id AND message_profile_id = @profile_id::bigint AND deleted_at IS NOT NULL;

-- name: RemoveProfile :execrows
DELETE FROM message_profiles
WHERE org_id = @org_id AND id = @id AND version = @expected AND system_key IS NULL;

-- name: ProfilesReady :one
-- Availability is safe to expose without any operator information.
SELECT (phase = 'active')::boolean FROM message_profile_upgrade WHERE org_id = @org_id;

-- name: ReadProfileUpgrade :one
-- Only the status operation counts the complete backlog. The worker itself
-- reads one checkpoint and at most one batch. An unknown lease owner, even
-- after graceful unregistration, is conservative evidence of an old claim.
WITH live AS (
    SELECT replica_id, message_profile_phase FROM replicas WHERE refreshed_at > @live_since::timestamptz
), claims AS (
    -- Only the stale Alert scanner shares a replica's identity under
    -- another owner. Its suffix is valid exclusively on ingest_claims.
    SELECT lease_owner, false AS ingest FROM deliveries WHERE org_id = @org_id AND lease_until > @real_now::timestamptz
    UNION ALL SELECT lease_owner, false FROM thread_replies WHERE org_id = @org_id AND lease_until > @real_now::timestamptz
    UNION ALL SELECT leased_by, false FROM open_group_updates WHERE org_id = @org_id AND lease_until > @real_now::timestamptz
    UNION ALL SELECT lease_owner, false FROM timers WHERE org_id = @org_id AND lease_until > @real_now::timestamptz
    UNION ALL SELECT lease_owner, true FROM ingest_claims WHERE org_id = @org_id AND lease_until > @real_now::timestamptz
), progress AS (
    SELECT count(*) AS total, count(*) FILTER (WHERE p.alert_group_id IS NULL) AS missing
    FROM alert_groups g
    LEFT JOIN alert_group_presentations p ON p.org_id = @org_id AND p.alert_group_id = g.id
    WHERE g.org_id = @org_id
)
SELECT u.phase, progress.total, progress.missing,
       (SELECT count(*) FROM message_profile_dirty d WHERE d.org_id = @org_id) AS dirty_sources,
       (SELECT count(*) FROM live WHERE message_profile_phase < 2) AS legacy_replicas,
       (u.writer_since IS NULL OR u.writer_since > @live_since::timestamptz OR NOT EXISTS (
           SELECT FROM message_profile_drain drain
           WHERE drain.registered AND drain.refreshed_at <= @live_since::timestamptz))::integer AS draining,
       (SELECT count(*) FROM claims c WHERE NOT EXISTS
          (SELECT FROM live r WHERE r.message_profile_phase >= 2 AND r.replica_id <> ''
             AND (c.lease_owner = r.replica_id OR (c.ingest AND c.lease_owner = r.replica_id || '/stale-scan')))) AS legacy_leases
FROM message_profile_upgrade u CROSS JOIN progress
WHERE u.org_id = @org_id;

-- A test may have waited in the interactive limiter. Check the binding and
-- every selected revision in one snapshot before handing it to the adapter.
-- name: CheckDraftReferences :one
SELECT EXISTS (
    SELECT 1
    FROM destinations d
    JOIN connections c ON c.org_id = @org_id AND c.id = d.connection_id
    JOIN organizations o ON o.id = d.org_id
    WHERE d.org_id = @org_id AND d.id = @destination_id AND d.deleted_at IS NULL
      AND d.type = @channel AND d.version = @destination_version
      AND c.id = @connection_id AND c.version = @connection_version AND c.deleted_at IS NULL
      AND o.version = @organization_version
      AND ((d.type = 'mattermost' AND d.mattermost_channel_id = @chat::text)
           OR (d.type = 'slack' AND d.slack_channel_id = @chat)
           OR (d.type = 'bridge' AND d.bridge_channel_id = @chat)
           OR (d.type = 'telegram' AND d.telegram_channel_chat_id::text = @chat
               AND d.telegram_discussion_chat_id::text = @discussion::text))
      AND (@profile::text = '' OR EXISTS (
          SELECT 1 FROM message_profiles p WHERE p.org_id = @org_id
            AND p.public_id = @profile AND p.version = @profile_version))
      AND (@route::text = '' OR EXISTS (
          SELECT 1 FROM routes r
          JOIN route_destinations rd ON rd.org_id = @org_id AND rd.route_id = r.id
          WHERE r.org_id = @org_id AND r.public_id = @route AND r.version = @route_version
            AND r.deleted_at IS NULL AND rd.destination_id = d.id))
      AND (@alert_group::text = '' OR EXISTS (
          SELECT 1 FROM alert_groups g WHERE g.org_id = @org_id AND g.public_id = @alert_group
            AND (g.resolved_at IS NULL OR g.resolved_at >= sqlc.arg(now)::timestamptz - o.retention_alert_details_days * interval '24 hours')))
      AND (@snapshot::text = '' OR EXISTS (
          SELECT 1 FROM stored_snapshots s
          JOIN snapshot_bodies b ON b.org_id = @org_id AND b.body_sha256 = s.body_sha256 AND b.body_day = s.body_day
          WHERE s.org_id = @org_id AND s.public_id = @snapshot
            AND s.received_at >= sqlc.arg(now)::timestamptz - o.retention_stored_snapshots_days * interval '24 hours'))
      AND NOT EXISTS (
          SELECT 1 FROM jsonb_each_text(@rules::jsonb) AS expected
          WHERE NOT EXISTS (
              SELECT 1 FROM link_rules k WHERE k.org_id = @org_id
                AND k.public_id = expected.key AND k.version = expected.value::bigint))
) AS current;

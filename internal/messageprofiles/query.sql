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

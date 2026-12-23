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

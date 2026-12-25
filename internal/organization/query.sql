-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

-- name: GetOrganization :one
SELECT id, public_id, name, time_zone, workday_start, week_start, severity_label, severity_mapping, severity_styles,
       instance_labels, retention_stored_snapshots_days, retention_alert_details_days,
       retention_alert_group_summaries_days, retention_audit_log_days, totp_required, oidc_token_grace_seconds,
       working_days, workday_end, team_label
FROM organizations
ORDER BY id
LIMIT 1;

-- name: CreateOrganization :one
INSERT INTO organizations (
    public_id, name, time_zone, workday_start, week_start, severity_label, severity_mapping, severity_styles,
    critical_is_urgent, instance_labels, retention_stored_snapshots_days, retention_alert_details_days,
    retention_alert_group_summaries_days, retention_audit_log_days, totp_required, oidc_token_grace_seconds,
    working_days, workday_end, team_label, created_at, updated_at
)
VALUES (
    @public_id, @name, @time_zone, @workday_start, @week_start, @severity_label, @severity_mapping, @severity_styles,
    @critical_is_urgent, @instance_labels, @retention_stored_snapshots_days, @retention_alert_details_days,
    @retention_alert_group_summaries_days, @retention_audit_log_days, @totp_required, @oidc_token_grace_seconds,
    @working_days::text[], @workday_end, @team_label, @created_at, @created_at
)
RETURNING id;

-- CreateOutboundPolicy writes the Organization's outbound address policy; it changes nothing when one exists.
-- name: CreateOutboundPolicy :execrows
INSERT INTO outbound_policies (org_id, policy, allowed, denied, updated_at)
VALUES (@org_id, @policy, @allowed, @denied, @updated_at)
ON CONFLICT (org_id) DO NOTHING;

-- name: GetOutboundPolicy :one
SELECT policy, allowed, denied
FROM outbound_policies
WHERE org_id = @org_id;

-- GetOutboundPolicySettings reads the outbound address policy as the API shows it, with its version, the ETag, and the
-- mark of the tool that keeps it as code (C-33.FR-11).
-- name: GetOutboundPolicySettings :one
SELECT policy, allowed, denied, version, managed_by
FROM outbound_policies
WHERE org_id = @org_id;

-- LockOutboundPolicy locks the outbound address policy until the transaction ends and returns its version.
-- name: LockOutboundPolicy :one
SELECT version
FROM outbound_policies
WHERE org_id = @org_id
FOR UPDATE;

-- UpdateOutboundPolicy replaces the outbound address policy, its lists and its mark managed_by, and moves its version.
-- name: UpdateOutboundPolicy :execrows
UPDATE outbound_policies
SET policy = @policy, allowed = @allowed, denied = @denied, managed_by = sqlc.narg('managed_by')::text,
    version = version + 1, updated_at = @updated_at
WHERE org_id = @org_id;

-- ListSeverityValues counts the Alerts last seen at @since or later by their value of the label @label, the most
-- frequent first; Alerts without the label or with an empty value are left out. At most @max_values values.
-- name: ListSeverityValues :many
SELECT (labels ->> @label::text)::text AS value, count(*)::bigint AS alerts
FROM alerts
WHERE org_id = @org_id AND last_seen_at >= @since::timestamptz AND labels ->> @label::text <> ''
GROUP BY 1
ORDER BY alerts DESC, value
LIMIT @max_values;

-- GetSettings reads the organization resource, with the state of its Secrets but not their values. critical_is_urgent
-- is not read: it is true from 0.2.0 (C-26.FR-10).
-- name: GetSettings :one
SELECT id, public_id, name, time_zone, workday_start, week_start, severity_label, severity_mapping, severity_styles,
       instance_labels, retention_stored_snapshots_days, retention_alert_details_days,
       retention_alert_group_summaries_days, retention_audit_log_days, totp_required, oidc_token_grace_seconds,
       (outgoing_heartbeat_url_ciphertext IS NOT NULL)::boolean AS outgoing_heartbeat_url_set,
       outgoing_heartbeat_url_updated_at, outgoing_heartbeat_proxy,
       (outgoing_heartbeat_proxy_password_ciphertext IS NOT NULL)::boolean AS outgoing_heartbeat_proxy_password_set,
       outgoing_heartbeat_proxy_password_updated_at, version, working_days, workday_end, buttons, team_label,
       notification_rules, direct_messages, managed_by, message_status_styles, message_label_exclusions,
       coalesce((SELECT p.public_id FROM message_profiles p
                 WHERE p.org_id = @org_id AND p.id = organizations.default_message_profile_id), '')::text AS default_profile
FROM organizations
WHERE id = @org_id;

-- name: LockDefaultProfile :one
SELECT id FROM message_profiles
WHERE org_id = @org_id AND public_id = @public_id AND owning_team_id IS NULL
FOR SHARE;

-- Only inheriting Routes depend on a change to the default. Even an empty
-- explicit label list is a difference that cannot be discarded here.
-- name: HasPresentationOverrides :one
SELECT EXISTS (SELECT 1 FROM routes WHERE org_id = @org_id AND deleted_at IS NULL
               AND message_profile_id IS NULL
               AND (message_labels IS NOT NULL OR message_layout IS NOT NULL OR message_overrides IS NOT NULL))::boolean;

-- LockSettings locks the organization row until the transaction ends and returns its version.
-- name: LockSettings :one
SELECT version
FROM organizations
WHERE id = @org_id
FOR UPDATE;

-- GetOutgoingHeartbeatSecrets reads the stored Secrets of the outgoing heartbeat, for an update that keeps them.
-- name: GetOutgoingHeartbeatSecrets :one
SELECT outgoing_heartbeat_url_ciphertext, outgoing_heartbeat_url_key_id, outgoing_heartbeat_url_updated_at,
       outgoing_heartbeat_proxy_password_ciphertext, outgoing_heartbeat_proxy_password_key_id,
       outgoing_heartbeat_proxy_password_updated_at
FROM organizations
WHERE id = @org_id;

-- UpdateSettings writes the editable fields of the organization resource and moves its version. A new or cleared
-- URL of the outgoing heartbeat starts without a result, so that the last result never belongs to another URL. A
-- null button set keeps the stored one, as a null Team label and null Notification rules do; a changed Team label raises teams_version, the
-- stamp of the classification that every replica caches (C-25.FR-5).
-- name: UpdateSettings :execrows
UPDATE organizations
SET name                                         = @name,
    time_zone                                    = @time_zone,
    workday_start                                = @workday_start,
    week_start                                   = @week_start,
    working_days                                 = @working_days::text[],
    workday_end                                  = @workday_end,
    severity_label                               = @severity_label,
    severity_mapping                             = @severity_mapping,
    severity_styles                              = @severity_styles,
    instance_labels                              = @instance_labels,
    retention_stored_snapshots_days              = @retention_stored_snapshots_days,
    retention_alert_details_days                 = @retention_alert_details_days,
    retention_alert_group_summaries_days         = @retention_alert_group_summaries_days,
    retention_audit_log_days                     = @retention_audit_log_days,
    oidc_token_grace_seconds                     = @oidc_token_grace_seconds,
    totp_required                                = @totp_required,
    outgoing_heartbeat_url_ciphertext            = @url_ciphertext,
    outgoing_heartbeat_url_key_id                = @url_key_id,
    outgoing_heartbeat_url_updated_at            = @url_updated_at,
    outgoing_heartbeat_proxy                     = @proxy,
    outgoing_heartbeat_proxy_password_ciphertext = @proxy_password_ciphertext,
    outgoing_heartbeat_proxy_password_key_id     = @proxy_password_key_id,
    outgoing_heartbeat_proxy_password_updated_at = @proxy_password_updated_at,
    buttons                                      = coalesce(sqlc.narg('buttons')::jsonb, buttons),
    team_label                                   = coalesce(sqlc.narg('team_label')::text, team_label),
    default_message_profile_id = coalesce(sqlc.narg('default_message_profile_id')::bigint, default_message_profile_id),
    message_status_styles = coalesce(sqlc.narg('message_status_styles')::jsonb, message_status_styles),
    message_label_exclusions = coalesce(sqlc.narg('message_label_exclusions')::text[], message_label_exclusions),
    direct_messages = @direct_messages,
    notification_rules = coalesce(sqlc.narg('notification_rules')::jsonb, notification_rules),
    managed_by = sqlc.narg('managed_by')::text,
    teams_version = teams_version + CASE WHEN team_label <> coalesce(sqlc.narg('team_label')::text, team_label)
                                         THEN 1 ELSE 0 END,
    outgoing_heartbeat_last_attempt_at = CASE WHEN @url_changed::boolean THEN NULL
                                              ELSE outgoing_heartbeat_last_attempt_at END,
    outgoing_heartbeat_last_ok         = CASE WHEN @url_changed::boolean THEN NULL ELSE outgoing_heartbeat_last_ok END,
    outgoing_heartbeat_last_error      = CASE WHEN @url_changed::boolean THEN NULL
                                              ELSE outgoing_heartbeat_last_error END,
    updated_at = @now,
    version = version + 1
WHERE id = @org_id;

-- ListRuleGateways lists every Bridge Connection, deleted ones included, which a call of the Organization's default
-- Notification rules may name, with whether it is a Notification gateway now: not deleted, its info declaring the role
-- gateway (C-31.FR-1).
-- name: ListRuleGateways :many
SELECT id, public_id, name,
       (deleted_at IS NULL AND coalesce(bridge_info -> 'roles' @> '["gateway"]'::jsonb, false))::boolean AS live
FROM connections
WHERE org_id = @org_id AND type = 'bridge'
ORDER BY lower(name), id;

-- ClaimOutgoingHeartbeat takes the send of the outgoing heartbeat that is due: with a URL set and no attempt since
-- @due_before, it records the attempt at @now and returns what the send needs. A second claim in the same interval
-- returns no row, so that two Leaders at once send once. A last attempt after @now, left by a clock that moved
-- backward, is due too, so that the heartbeat does not stop until the clock catches up. It is runtime state: the
-- version and updated_at of the resource stay.
-- name: ClaimOutgoingHeartbeat :one
UPDATE organizations
SET outgoing_heartbeat_last_attempt_at = @now::timestamptz
WHERE id = @org_id
  AND outgoing_heartbeat_url_ciphertext IS NOT NULL
  AND (outgoing_heartbeat_last_attempt_at IS NULL OR outgoing_heartbeat_last_attempt_at <= @due_before::timestamptz
       OR outgoing_heartbeat_last_attempt_at > @now::timestamptz)
RETURNING outgoing_heartbeat_url_ciphertext, outgoing_heartbeat_url_key_id, outgoing_heartbeat_url_updated_at,
          outgoing_heartbeat_proxy, outgoing_heartbeat_proxy_password_ciphertext,
          outgoing_heartbeat_proxy_password_key_id, outgoing_heartbeat_proxy_password_updated_at;

-- RecordOutgoingHeartbeat stores the result of the attempt claimed at @attempt_at and returns the result before it;
-- the result of an attempt that a newer claim or a changed URL replaced is not stored and returns no row. It leaves
-- the version and updated_at of the resource.
-- name: RecordOutgoingHeartbeat :one
UPDATE organizations o
SET outgoing_heartbeat_last_ok = @ok::boolean, outgoing_heartbeat_last_error = sqlc.narg(last_error)
FROM (
    SELECT x.id, x.outgoing_heartbeat_last_ok AS previous
    FROM organizations x
    WHERE x.id = @org_id
    FOR UPDATE
) p
WHERE o.id = p.id AND o.outgoing_heartbeat_last_attempt_at = @attempt_at::timestamptz
RETURNING p.previous;

-- InsertOrganizationUpdate requests that a change of the Organization reach its open Alert Groups, with a row of
-- @kind without a scope: organization_buttons for the open Root messages of the Destinations that follow the
-- Organization's button set (C-28.FR-9), team_evaluation for the Teams of the open Alert Groups after a new Team label
-- (C-25.FR-13), organization_message_settings for every open Root message after a change of a setting it shows
-- (C-29.FR-1 to FR-3). The open_group_updates worker of any replica claims the row. A row team_evaluation or
-- organization_message_settings that no worker has claimed yet already covers the change, since its run classifies
-- with the Teams and renders with the settings as they are then: it is locked, so that no worker claims it before this
-- transaction commits, and no second one is inserted.
-- name: InsertOrganizationUpdate :exec
WITH pending AS (
    SELECT u.id
    FROM open_group_updates u
    WHERE u.org_id = @org_id AND u.kind = @kind::text AND NOT u.presentation_work AND u.leased_by IS NULL
      AND @kind::text IN ('team_evaluation', 'organization_message_settings')
    FOR UPDATE
)
INSERT INTO open_group_updates (org_id, kind, requested_at)
SELECT @org_id, @kind::text, @requested_at::timestamptz
WHERE NOT EXISTS (SELECT 1 FROM pending);

-- NotifyOpenGroupUpdates wakes the open Alert Group update workers of every replica once the transaction commits.
-- name: NotifyOpenGroupUpdates :exec
SELECT pg_notify(@channel::text, '');

-- Serialize settings with other profile assignments. Avoid blocking the
-- Organization foreign keys taken by a concurrent resolving command.
-- name: LockPresentationSettings :one
SELECT version FROM organizations WHERE id = @org_id FOR NO KEY UPDATE;

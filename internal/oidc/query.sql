-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

-- GetSettings reads the OIDC settings of the Organization, with the state of their Secrets.
-- name: GetSettings :one
SELECT org_id, enabled, display_name, issuer_url, client_id, client_secret_ciphertext, client_secret_key_id,
       client_secret_updated_at, client_secret_expires_on, scopes, groups_claim, group_mappings, unmatched_role,
       sync_role, skip_totp_with_idp_mfa, proxy, proxy_password_ciphertext, proxy_password_key_id,
       proxy_password_updated_at, groups_claim_missing_since, version, updated_at, groups_claim_seen_at, role_mappings,
       claims_seen, claims_missing, claims_supported, managed_by
FROM oidc_settings
WHERE org_id = @org_id;

-- LockSettings locks the settings row until the transaction ends and returns its version.
-- name: LockSettings :one
SELECT version
FROM oidc_settings
WHERE org_id = @org_id
FOR UPDATE;

-- InsertSettings stores the first OIDC settings of the Organization; it changes nothing when they exist, so that two
-- first saves at once leave one row and the second answers a version mismatch. role_mappings holds every entry of the
-- Role mapping; group_mappings, which a replica of 0.1 reads, only those it reads the same way.
-- name: InsertSettings :execrows
INSERT INTO oidc_settings (
    org_id, enabled, display_name, issuer_url, client_id, client_secret_ciphertext, client_secret_key_id,
    client_secret_updated_at, client_secret_expires_on, scopes, groups_claim, group_mappings, role_mappings,
    unmatched_role, sync_role, skip_totp_with_idp_mfa, proxy, proxy_password_ciphertext, proxy_password_key_id,
    proxy_password_updated_at, managed_by, version, updated_at
)
VALUES (
    @org_id, @enabled, sqlc.narg('display_name'), @issuer_url, @client_id, sqlc.narg('client_secret_ciphertext'),
    sqlc.narg('client_secret_key_id'), sqlc.narg('client_secret_updated_at'), sqlc.narg('client_secret_expires_on'),
    @scopes, @groups_claim, @group_mappings, @role_mappings, @unmatched_role, @sync_role, @skip_totp_with_idp_mfa,
    @proxy, sqlc.narg('proxy_password_ciphertext'), sqlc.narg('proxy_password_key_id'),
    sqlc.narg('proxy_password_updated_at'), sqlc.narg('managed_by')::text, 1, @updated_at
)
ON CONFLICT (org_id) DO NOTHING;

-- UpdateSettings replaces the settings at the version that was read. Another groups claim, issuer, client ID or scopes
-- forgets which claims sign-ins carried and which the last check found missing; another issuer forgets what its
-- discovery listed.
-- name: UpdateSettings :execrows
UPDATE oidc_settings
SET enabled = @enabled, display_name = sqlc.narg('display_name'), issuer_url = @issuer_url, client_id = @client_id,
    client_secret_ciphertext = sqlc.narg('client_secret_ciphertext'),
    client_secret_key_id = sqlc.narg('client_secret_key_id'),
    client_secret_updated_at = sqlc.narg('client_secret_updated_at'),
    client_secret_expires_on = sqlc.narg('client_secret_expires_on'), scopes = @scopes, groups_claim = @groups_claim,
    group_mappings = @group_mappings, role_mappings = @role_mappings, unmatched_role = @unmatched_role,
    sync_role = @sync_role, skip_totp_with_idp_mfa = @skip_totp_with_idp_mfa, proxy = @proxy,
    proxy_password_ciphertext = sqlc.narg('proxy_password_ciphertext'),
    proxy_password_key_id = sqlc.narg('proxy_password_key_id'),
    proxy_password_updated_at = sqlc.narg('proxy_password_updated_at'), managed_by = sqlc.narg('managed_by')::text,
    groups_claim_missing_since = CASE
        WHEN groups_claim = @groups_claim AND issuer_url = @issuer_url AND client_id = @client_id
            AND scopes = @scopes THEN groups_claim_missing_since
    END,
    groups_claim_seen_at = CASE
        WHEN groups_claim = @groups_claim AND issuer_url = @issuer_url AND client_id = @client_id
            AND scopes = @scopes THEN groups_claim_seen_at
    END,
    claims_seen = CASE
        WHEN groups_claim = @groups_claim AND issuer_url = @issuer_url AND client_id = @client_id
            AND scopes = @scopes THEN claims_seen
        ELSE '{}'::jsonb
    END,
    claims_missing = CASE
        WHEN groups_claim = @groups_claim AND issuer_url = @issuer_url AND client_id = @client_id
            AND scopes = @scopes THEN claims_missing
        ELSE '{}'::text[]
    END,
    claims_supported = CASE WHEN issuer_url = @issuer_url THEN claims_supported ELSE '{}'::text[] END,
    version = version + 1, updated_at = @updated_at
WHERE org_id = @org_id AND version = @version;

-- RecordClaimsSeen records the claims that a sign-in or a link found in an ID token or in userinfo, each in
-- claims_seen as {"at": the first time, "id_token": whether the refreshed ID token of a re-check ever carried it} —
-- @id_token_claims are those the refreshed ID token of this re-check carried, none at a sign-in — and clears its
-- warning for good, until an Admin saves another groups claim, issuer, client
-- ID or scopes; the groups claim is also recorded in groups_claim_seen_at and groups_claim_missing_since, which a
-- replica of 0.1 reads. A claim a sign-in lacks is not recorded: identity providers leave a claim out for a user in no
-- group. It changes nothing when an Admin saved other values of those four since the sign-in read them, and writes no
-- row when every claim is already seen, where it was seen, and none is missing. The warnings are not configured
-- values, so the version stays.
-- name: RecordClaimsSeen :execrows
UPDATE oidc_settings
SET claims_seen = claims_seen || coalesce(
        (SELECT jsonb_object_agg(c.claim, jsonb_build_object(
                'at', coalesce(oidc_settings.claims_seen -> c.claim -> 'at', to_jsonb(@at::timestamptz)),
                'id_token', coalesce((oidc_settings.claims_seen -> c.claim ->> 'id_token')::boolean, false)
                    OR c.claim = ANY (@id_token_claims::text[])))
         FROM unnest(@claims::text[]) AS c (claim)
         WHERE NOT (oidc_settings.claims_seen ? c.claim)
            OR (c.claim = ANY (@id_token_claims::text[])
                AND NOT coalesce((oidc_settings.claims_seen -> c.claim ->> 'id_token')::boolean, false))),
        '{}'::jsonb),
    claims_missing = array(SELECT m FROM unnest(claims_missing) AS m WHERE NOT (m = ANY (@claims::text[]))),
    groups_claim_seen_at = CASE
        WHEN groups_claim = ANY (@claims::text[]) THEN coalesce(groups_claim_seen_at, @at::timestamptz)
        ELSE groups_claim_seen_at
    END,
    groups_claim_missing_since = CASE
        WHEN groups_claim = ANY (@claims::text[]) THEN NULL
        ELSE groups_claim_missing_since
    END
WHERE org_id = @org_id AND groups_claim = @groups_claim AND issuer_url = @issuer_url AND client_id = @client_id
    AND scopes = @scopes::text[]
    AND (EXISTS (SELECT 1 FROM unnest(@claims::text[]) AS n (claim)
            WHERE NOT (claims_seen ? n.claim)
                OR (n.claim = ANY (@id_token_claims::text[])
                    AND NOT coalesce((claims_seen -> n.claim ->> 'id_token')::boolean, false)))
        OR claims_missing && @claims::text[]
        OR (groups_claim = ANY (@claims::text[])
            AND (groups_claim_seen_at IS NULL OR groups_claim_missing_since IS NOT NULL)));

-- RecordClaimsAdvertised records what a check found in discovery: the claims it listed, and @missing, the claims the
-- mapping reads that it did not list and no sign-in has seen. A claim is shown as missing only while no sign-in has
-- seen it, since discovery's list of claims is optional and identity providers leave the claims of their mappers out
-- of it. The groups claim is
-- also recorded in groups_claim_missing_since, which a replica of 0.1 reads: an unlisted claim raises it while no
-- sign-in has seen the claim, a listed one clears it, and a warning that an older replica raised next to a claim seen
-- is cleared. It changes nothing when an Admin saved another groups claim, issuer, client ID or scopes since the check
-- read them, and writes no row when nothing changes.
-- name: RecordClaimsAdvertised :execrows
UPDATE oidc_settings
SET claims_missing = @missing::text[], claims_supported = @supported::text[],
    groups_claim_missing_since = CASE
        WHEN @groups_advertised::boolean OR groups_claim_seen_at IS NOT NULL THEN NULL
        ELSE coalesce(groups_claim_missing_since, @at::timestamptz)
    END
WHERE org_id = @org_id AND groups_claim = @groups_claim AND issuer_url = @issuer_url AND client_id = @client_id
    AND scopes = @scopes::text[]
    AND (claims_missing IS DISTINCT FROM @missing::text[] OR claims_supported IS DISTINCT FROM @supported::text[]
        OR (groups_claim_missing_since IS NOT NULL)
            <> (NOT @groups_advertised::boolean AND groups_claim_seen_at IS NULL));

-- LatestKeptAdmin reads the latest entry in which Role sync kept the last active Admin, with the user it names, that
-- user's last OIDC contact and how many active Admins there are now.
-- name: LatestKeptAdmin :one
SELECT a.at, (a.details ->> 'mapped_role')::text AS mapped_role, u.public_id, u.name, u.login, u.role, u.status,
       u.oidc_last_contact_at,
       (SELECT count(*) FROM users c WHERE c.org_id = @org_id AND c.role = 'admin' AND c.status = 'active')::bigint
           AS active_admins
FROM audit_log a
JOIN users u ON u.org_id = @org_id AND u.public_id = a.resource_public_id
WHERE a.org_id = @org_id AND a.action = 'user.role_sync_kept_admin'
ORDER BY a.at DESC, a.id DESC
LIMIT 1;

-- InsertAuthRequest stores an OIDC redirect in flight, keyed by the hash of its state, unless the Organization already
-- has max_pending requests that have not expired: starts need no credentials, so their rows are bounded.
-- name: InsertAuthRequest :execrows
INSERT INTO oidc_auth_requests (
    state_hash, org_id, purpose, link_user_id, link_session_id, nonce, code_verifier_ciphertext, code_verifier_key_id,
    return_to, created_at, expires_at
)
SELECT @state_hash, @org_id, @purpose, sqlc.narg('link_user_id'), sqlc.narg('link_session_id'), @nonce,
       @code_verifier_ciphertext, @code_verifier_key_id, sqlc.narg('return_to'), @created_at, @expires_at
WHERE (SELECT count(*) FROM oidc_auth_requests p WHERE p.org_id = @org_id AND p.expires_at > @created_at)
      < @max_pending::bigint;

-- TakeAuthRequest removes and returns the request of a state, so that a callback uses it once.
-- name: TakeAuthRequest :one
DELETE FROM oidc_auth_requests
WHERE org_id = @org_id AND state_hash = @state_hash
RETURNING purpose, link_user_id, link_session_id, nonce, code_verifier_ciphertext, code_verifier_key_id, return_to,
    expires_at;

-- PruneAuthRequests deletes up to batch_size requests that expired before @before. A request being taken is skipped
-- and goes at the next run. The batch is chosen once, in a materialized CTE, as PruneLinkRequests does: a subquery
-- that a plan scans again for each deleted row skips the rows the statement already deleted, as locked by itself, and
-- takes more than the batch.
-- name: PruneAuthRequests :execrows
WITH doomed AS MATERIALIZED (
    SELECT o.state_hash FROM oidc_auth_requests o
    WHERE o.org_id = @org_id AND o.expires_at < @before::timestamptz
    ORDER BY o.state_hash
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED
)
DELETE FROM oidc_auth_requests r
USING doomed d
WHERE r.org_id = @org_id AND r.state_hash = d.state_hash;

-- GetIdentityUser finds the account that holds an OIDC identity, with whether it has TOTP and the Organization's TOTP
-- policy.
-- name: GetIdentityUser :one
SELECT u.id, u.public_id, u.login, u.name, u.role, u.status,
       EXISTS (
           SELECT 1 FROM user_totp t
           WHERE t.org_id = u.org_id AND t.user_id = u.id AND t.enrolled_at IS NOT NULL
       ) AS totp_enrolled,
       o.totp_required
FROM users u
JOIN organizations o ON o.id = u.org_id
WHERE u.org_id = @org_id AND u.oidc_issuer = @issuer AND u.oidc_subject = @subject;

-- LoginTaken reports whether an account has the login, compared lowercased.
-- name: LoginTaken :one
SELECT EXISTS (SELECT 1 FROM users WHERE org_id = @org_id AND lower(login) = lower(@login))::boolean AS taken;

-- CreateIdentityUser creates the account of an OIDC identity at its first sign-in.
-- name: CreateIdentityUser :one
INSERT INTO users (
    org_id, public_id, login, name, email, role, source, status, oidc_issuer, oidc_subject, created_at, updated_at
)
VALUES (
    @org_id, @public_id, @login, @name, sqlc.narg('email'), @role, 'oidc', 'active', @issuer, @subject, @created_at,
    @created_at
)
RETURNING id;

-- LockActiveAdmins locks the rows of the active Admins, as the last_admin check of user administration does, before
-- the row of the user whose Role sync may lower an Admin.
-- name: LockActiveAdmins :many
SELECT id
FROM users
WHERE org_id = @org_id AND role = 'admin' AND status = 'active'
ORDER BY id
FOR NO KEY UPDATE;

-- LockUser locks the user whose Role sync runs and reads the Role and status it has now.
-- name: LockUser :one
SELECT role, status
FROM users
WHERE org_id = @org_id AND id = @id
FOR NO KEY UPDATE;

-- SetRole gives a user the Role the identity provider maps them to.
-- name: SetRole :execrows
UPDATE users
SET role = @role, updated_at = @now::timestamptz, version = version + 1
WHERE org_id = @org_id AND id = @id AND status = 'active';

-- EndUserSessions ends every session of a user that has not ended, with the reason.
-- name: EndUserSessions :execrows
UPDATE sessions
SET ended_at = @now::timestamptz, end_reason = @end_reason
WHERE org_id = @org_id AND user_id = @user_id AND ended_at IS NULL;

-- RecordContact records a successful contact with the identity provider and lifts an earlier refusal.
-- name: RecordContact :exec
UPDATE users
SET oidc_last_contact_at = @now::timestamptz, oidc_refused_at = NULL
WHERE org_id = @org_id AND id = @id;

-- InsertDemoSettings stores the demo OIDC configuration of `muster dev` when the Organization has none.
-- name: InsertDemoSettings :execrows
INSERT INTO oidc_settings (
    org_id, enabled, display_name, issuer_url, client_id, client_secret_ciphertext, client_secret_key_id,
    client_secret_updated_at, scopes, groups_claim, group_mappings, role_mappings, unmatched_role, sync_role,
    skip_totp_with_idp_mfa, version, updated_at
)
VALUES (
    @org_id, true, @display_name, @issuer_url, @client_id, @client_secret_ciphertext, @client_secret_key_id, @updated_at,
    @scopes, @groups_claim, @group_mappings, @role_mappings, 'none', true, false, 1, @updated_at
)
ON CONFLICT (org_id) DO NOTHING;

-- RenameDemoSettings gives the settings that still carry the demo configuration's earlier display name its current
-- one; `muster dev` runs it at start, and any other settings stay as they are.
-- name: RenameDemoSettings :execrows
UPDATE oidc_settings
SET display_name = @display_name, version = version + 1, updated_at = @updated_at
WHERE org_id = @org_id AND display_name = @was;

-- AllowNetwork adds a network to the Organization's allowed outbound networks when it is not listed; `muster dev`
-- allows loopback this way so that Muster may call the fake servers.
-- name: AllowNetwork :execrows
UPDATE outbound_policies
SET allowed = array_append(allowed, @network::text), version = version + 1, updated_at = @updated_at
WHERE org_id = @org_id AND NOT (@network::text = ANY (allowed));

-- TakeLinkRequest removes and returns the link request of a state only for the web session that started it, so that
-- a callback in another session neither uses nor spends it.
-- name: TakeLinkRequest :one
DELETE FROM oidc_auth_requests
WHERE org_id = @org_id AND state_hash = @state_hash AND purpose = 'link' AND link_session_id = @session_id
    AND link_user_id = @user_id
RETURNING nonce, code_verifier_ciphertext, code_verifier_key_id, expires_at;

-- LockLinkUser locks the account a link adds the identity to and reads whether it can take one: active, with a
-- password and without an identity.
-- name: LockLinkUser :one
SELECT id, public_id, name, status, (password_hash IS NOT NULL)::boolean AS has_password,
       (oidc_subject IS NOT NULL)::boolean AS has_identity
FROM users
WHERE org_id = @org_id AND id = @id
FOR NO KEY UPDATE;

-- LinkIdentity adds the OIDC identity to an active account with a password and wipes the password in the same update,
-- so that the account never holds both (users_one_credential_check).
-- name: LinkIdentity :execrows
UPDATE users
SET oidc_issuer = @issuer, oidc_subject = @subject, password_hash = NULL, oidc_last_contact_at = @now::timestamptz,
    oidc_refused_at = NULL, updated_at = @now::timestamptz, version = version + 1
WHERE org_id = @org_id AND id = @id AND status = 'active' AND password_hash IS NOT NULL AND oidc_subject IS NULL;

-- EndOtherUserSessions ends every session of a user but the one that made the change, with the reason.
-- name: EndOtherUserSessions :execrows
UPDATE sessions
SET ended_at = @now::timestamptz, end_reason = @end_reason
WHERE org_id = @org_id AND user_id = @user_id AND id <> @keep_id AND ended_at IS NULL;

-- ContinueAsOIDCSession turns the web session that linked an identity into an OIDC session; without an offline token
-- it ends at @expires_at at the latest.
-- name: ContinueAsOIDCSession :execrows
UPDATE sessions
SET method = 'oidc', idp_mfa = @idp_mfa, expires_at = least(expires_at, @expires_at::timestamptz)
WHERE org_id = @org_id AND id = @id AND ended_at IS NULL;

-- StoreOfflineToken keeps the offline token the identity provider granted, encrypted, in place of the previous one.
-- name: StoreOfflineToken :exec
UPDATE users
SET oidc_offline_token_ciphertext = @ciphertext, oidc_offline_token_key_id = @key_id,
    oidc_offline_token_updated_at = @now::timestamptz
WHERE org_id = @org_id AND id = @id;

-- WipeOfflineToken removes the offline token of a user whose sign-in granted none.
-- name: WipeOfflineToken :exec
UPDATE users
SET oidc_offline_token_ciphertext = NULL, oidc_offline_token_key_id = NULL, oidc_offline_token_updated_at = NULL
WHERE org_id = @org_id AND id = @id;

-- ScheduleCheck makes the re-check of a user who holds an offline token due at @deadline; a re-check in flight for
-- the token it replaced loses its lease, so that its outcome is not recorded.
-- name: ScheduleCheck :exec
INSERT INTO oidc_checks (user_id, org_id, deadline, created_at, updated_at)
VALUES (@user_id, @org_id, @deadline::timestamptz, @now::timestamptz, @now::timestamptz)
ON CONFLICT (user_id) DO UPDATE
SET deadline = excluded.deadline, lease_owner = NULL, lease_until = NULL, last_outcome = NULL,
    updated_at = excluded.updated_at;

-- DeleteCheck removes the re-check of a user who holds no offline token any more.
-- name: DeleteCheck :exec
DELETE FROM oidc_checks
WHERE org_id = @org_id AND user_id = @user_id;

-- DueChecks locks up to batch_size re-checks that are due on the business clock and not leased on the real clock,
-- skipping those another replica holds.
-- name: DueChecks :many
SELECT user_id
FROM oidc_checks
WHERE org_id = @org_id AND deadline <= @due::timestamptz
    AND (lease_until IS NULL OR lease_until <= @now::timestamptz)
ORDER BY deadline, user_id
LIMIT @batch_size
FOR UPDATE SKIP LOCKED;

-- LeaseChecks leases the re-checks DueChecks locked to this replica until @lease_until on the real clock.
-- name: LeaseChecks :exec
UPDATE oidc_checks
SET lease_owner = @owner, lease_until = @lease_until::timestamptz
WHERE org_id = @org_id AND user_id = ANY (@user_ids::bigint[]);

-- GetCheckUser reads the user of a claimed re-check: the offline token and when it was stored, and whether the user
-- has a live session or a Personal access token that has not expired, at @now on the business clock.
-- name: GetCheckUser :one
SELECT u.id, u.public_id, u.name, u.role, u.status, u.oidc_subject, u.oidc_offline_token_ciphertext,
       u.oidc_offline_token_key_id, u.oidc_offline_token_updated_at,
       EXISTS (
           SELECT 1 FROM sessions s
           WHERE s.org_id = u.org_id AND s.user_id = u.id AND s.ended_at IS NULL
               AND s.expires_at > @now::timestamptz AND s.idle_expires_at > @now::timestamptz
       ) AS live_session,
       EXISTS (
           SELECT 1 FROM api_tokens t
           WHERE t.org_id = u.org_id AND t.user_id = u.id AND t.kind = 'personal' AND t.revoked_at IS NULL
               AND (t.expires_at IS NULL OR t.expires_at > @now::timestamptz)
       ) AS usable_token
FROM users u
WHERE u.org_id = @org_id AND u.id = @id;

-- LockCheckUser locks the user whose re-check ends and reads the offline token it holds now.
-- name: LockCheckUser :one
SELECT role, status, oidc_offline_token_updated_at
FROM users
WHERE org_id = @org_id AND id = @id
FOR NO KEY UPDATE;

-- FinishCheck records the outcome of a re-check that still holds its lease, makes it due again at @deadline and
-- releases the lease; no row means the lease was lost and the outcome must not be recorded.
-- name: FinishCheck :execrows
UPDATE oidc_checks
SET deadline = @deadline::timestamptz, last_outcome = @outcome, lease_owner = NULL, lease_until = NULL,
    updated_at = @updated_at::timestamptz
WHERE org_id = @org_id AND user_id = @user_id AND lease_owner = @owner AND lease_until > @now::timestamptz;

-- DropCheck removes a re-check that still holds its lease, when the identity provider refused the user; no row means
-- the lease was lost.
-- name: DropCheck :execrows
DELETE FROM oidc_checks
WHERE org_id = @org_id AND user_id = @user_id AND lease_owner = @owner AND lease_until > @now::timestamptz;

-- RefuseUser records that the identity provider refused the user at a re-check and wipes the offline token.
-- name: RefuseUser :exec
UPDATE users
SET oidc_refused_at = @now::timestamptz, oidc_offline_token_ciphertext = NULL, oidc_offline_token_key_id = NULL,
    oidc_offline_token_updated_at = NULL
WHERE org_id = @org_id AND id = @id;

-- CapOIDCSessions bounds the open OIDC sessions of a user who no longer holds an offline token to @expires_at, since no
-- background re-check can end them any more.
-- name: CapOIDCSessions :execrows
UPDATE sessions
SET expires_at = least(expires_at, @expires_at::timestamptz)
WHERE org_id = @org_id AND user_id = @user_id AND method = 'oidc' AND ended_at IS NULL;

-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

-- Account links (C-18, C-22.FR-15): the messenger accounts linked to Users, one per identity space and User, and the
-- link requests started from the web session — a hashed Telegram deep-link token, a hashed Mattermost code, a hashed
-- Bridge token or code, or a hashed Slack code.

-- LookupAccountLink reads the User that the messenger account external_id of the identity space is linked to, with
-- their profile language, the link's id and last use; a deleted User has no links (C-18.FR-8).
-- name: LookupAccountLink :one
SELECT u.id, u.public_id, u.login, u.name, u.role, u.status, u.language, al.id AS link_id, al.last_used_at
FROM account_links al
JOIN users u ON u.org_id = al.org_id AND u.id = al.user_id
WHERE al.org_id = @org_id AND al.identity_space = @identity_space AND al.external_id = @external_id
  AND u.status <> 'deleted';

-- TouchAccountLink sets the last use of a link unless it was set after stale_before, so that a link is written at
-- most once per account_link touch interval.
-- name: TouchAccountLink :exec
UPDATE account_links
SET last_used_at = @now::timestamptz
WHERE org_id = @org_id AND id = @id AND (last_used_at IS NULL OR last_used_at < @stale_before::timestamptz);

-- GetLinkConnection reads a Connection that is not deleted, for starting a link through it, with the
-- link_url_template of a Bridge Connection's stored info, empty without one.
-- name: GetLinkConnection :one
SELECT id, public_id, type, name, bot_user_id, bot_username, version, bridge_bot_version,
       coalesce(bridge_info->>'link_url_template', '')::text AS link_url_template
FROM connections
WHERE org_id = @org_id AND public_id = @public_id AND deleted_at IS NULL;

-- ListLinkableConnections lists the Connections that are not deleted, by messenger and name (C-18.FR-10), with what
-- a Bridge Connection's stored info says of its links (C-22.FR-15): whether there is one, its user_lookup, and whether
-- its bot can start a direct chat. A Bridge Connection whose stored info lists roles without messenger, a Notification
-- gateway alone, is left out: it looks nobody up and sends no account_link events (C-30.FR-1).
-- name: ListLinkableConnections :many
SELECT public_id, name, type, (bridge_info IS NOT NULL)::boolean AS info_read,
       coalesce(bridge_info->>'user_lookup', '')::text AS user_lookup,
       coalesce((bridge_info->'capabilities'->'direct_messages'->>'bot_can_start')::boolean, false)::boolean
           AS bot_can_start
FROM connections
WHERE org_id = @org_id AND deleted_at IS NULL
  AND (type <> 'bridge' OR bridge_info->'roles' IS NULL OR bridge_info->'roles' @> '["messenger"]'::jsonb)
ORDER BY type, lower(name), id;

-- LockLinkUser locks the User a link is made for, so that the links of one User change one at a time.
-- name: LockLinkUser :one
SELECT id, public_id, login, name, language, status
FROM users
WHERE org_id = @org_id AND id = @id
FOR NO KEY UPDATE;

-- GetUserByPublicID reads a User named by an Admin, deleted ones included.
-- name: GetUserByPublicID :one
SELECT id, public_id, status
FROM users
WHERE org_id = @org_id AND public_id = @public_id;

-- ListAccountLinksOfUser lists the links of a User with the Connection each was made through.
-- name: ListAccountLinksOfUser :many
SELECT al.public_id, al.messenger, al.external_id, al.username, al.display_name, al.last_used_at, al.created_at,
       al.direct_unreachable_reason, al.direct_unreachable_at,
       c.public_id AS connection_public_id, c.name AS connection_name, o.direct_messages,
       c.bridge_info, coalesce(al.bridge_inbound_bot_version = c.bridge_bot_version, false)::boolean AS bridge_inbound,
       (c.deleted_at IS NOT NULL)::boolean AS connection_deleted
FROM account_links al
JOIN organizations o ON o.id = al.org_id
JOIN connections c ON c.org_id = al.org_id AND c.id = al.connection_id
WHERE al.org_id = @org_id AND al.user_id = @user_id
ORDER BY al.messenger, al.created_at, al.id;

-- GetAccountLinkOfUser locks the link public_id of a User, for unlinking it.
-- name: GetAccountLinkOfUser :one
SELECT al.id, al.public_id, al.messenger, al.external_id, al.username, al.display_name,
       c.public_id AS connection_public_id, c.name AS connection_name
FROM account_links al
JOIN connections c ON c.org_id = al.org_id AND c.id = al.connection_id
WHERE al.org_id = @org_id AND al.user_id = @user_id AND al.public_id = @public_id
FOR UPDATE OF al;

-- GetAccountLinkBySpace locks the link of the account external_id of the identity space, whoever it belongs to.
-- name: GetAccountLinkBySpace :one
SELECT id, public_id, user_id
FROM account_links
WHERE org_id = @org_id AND identity_space = @identity_space AND external_id = @external_id
FOR UPDATE;

-- GetUserLinkInSpace locks the link a User has in the identity space, which a new link replaces or, for the same
-- account, keeps.
-- name: GetUserLinkInSpace :one
SELECT al.id, al.public_id, al.messenger, al.external_id, al.username, al.display_name, al.created_at,
       al.last_used_at, c.public_id AS connection_public_id, c.name AS connection_name
FROM account_links al
JOIN connections c ON c.org_id = al.org_id AND c.id = al.connection_id
WHERE al.org_id = @org_id AND al.user_id = @user_id AND al.identity_space = @identity_space
FOR UPDATE OF al;

-- name: DeleteAccountLink :execrows
DELETE FROM account_links
WHERE org_id = @org_id AND id = @id;

-- UpdateAccountLink keeps a link whose account is linked again by its User, with the username, the display name and
-- the Connection of the new link. Writing connection_id also clears the direct message mark, even if unchanged.
-- name: UpdateAccountLink :exec
UPDATE account_links
SET username = @username, display_name = @display_name, connection_id = @connection_id
WHERE org_id = @org_id AND id = @id;

-- Both writes follow the original Account link lock in the caller's transaction.
-- Two Pages may fail for the same reason at the same business time.
-- name: MarkUnreachable :exec
UPDATE account_links
SET direct_unreachable_at = @at::timestamptz, direct_unreachable_reason = @reason::text,
    direct_refusal_version = direct_refusal_version + 1
WHERE org_id = @org_id AND id = @id;

-- name: ClearUnreachable :exec
UPDATE account_links
SET direct_unreachable_at = NULL, direct_unreachable_reason = NULL
WHERE org_id = @org_id AND id = @id AND direct_unreachable_at IS NOT NULL;

-- name: InsertAccountLink :one
INSERT INTO account_links (org_id, public_id, user_id, messenger, connection_id, external_id, username, display_name,
                           created_at)
VALUES (@org_id, @public_id, @user_id, @messenger, @connection_id, @external_id, @username, @display_name,
        @created_at::timestamptz)
RETURNING id;

-- name: InsertLinkRequest :one
INSERT INTO account_link_requests (org_id, public_id, user_id, messenger, connection_id, method, secret_hash,
                                   target_external_id, target_username, target_display_name, created_at, expires_at,
                                   bridge_bot_version)
VALUES (@org_id, @public_id, @user_id, @messenger, @connection_id, @method, @secret_hash, @target_external_id,
        @target_username, @target_display_name, @created_at::timestamptz, @expires_at::timestamptz,
        sqlc.narg('bridge_bot_version'))
RETURNING id;

-- GetTelegramRequestByHash reads the Telegram link request of a token, which `/start` names by its hash alone, with
-- its User and the Connection it is bound to, neither of which changes. It takes no lock: the link locks the User and
-- then the request (LockLinkRequest), as the deletion of the User does, and reads the request's state from that lock.
-- name: GetTelegramRequestByHash :one
SELECT r.id, r.user_id, r.connection_id, u.public_id AS user_public_id, c.public_id AS connection_public_id
FROM account_link_requests r
JOIN users u ON u.org_id = r.org_id AND u.id = r.user_id
JOIN connections c ON c.org_id = r.org_id AND c.id = r.connection_id
WHERE r.org_id = @org_id AND r.messenger = 'telegram' AND r.secret_hash = @secret_hash;

-- GetBridgeTokenRequestByHash reads the Bridge token request of a token, which an account_link event names by its hash
-- alone, with its User and the Connection it is bound to, neither of which changes. It takes no lock: the link locks
-- the User and then the request (LockLinkRequest), as the deletion of the User does, and reads the request's state from
-- that lock.
-- name: GetBridgeTokenRequestByHash :one
SELECT r.id, r.user_id, r.connection_id, u.public_id AS user_public_id, c.public_id AS connection_public_id
FROM account_link_requests r
JOIN users u ON u.org_id = r.org_id AND u.id = r.user_id
JOIN connections c ON c.org_id = r.org_id AND c.id = r.connection_id
WHERE r.org_id = @org_id AND r.messenger = 'bridge' AND r.method = 'token' AND r.secret_hash = @secret_hash;

-- RememberBridgeBot binds proof of an inbound token to the bot the request was issued for.
-- A concurrent change of bot advances the Connection's bot version, invalidating this proof immediately.
-- name: RememberBridgeBot :execrows
UPDATE account_links al
SET bridge_inbound_bot_version = c.bridge_bot_version
FROM connections c
JOIN account_link_requests r ON r.org_id = c.org_id AND r.connection_id = c.id
WHERE al.org_id = @org_id AND c.org_id = @org_id AND al.connection_id = c.id AND al.public_id = @public_id
  AND r.id = @request_id AND r.user_id = al.user_id AND r.method = 'token' AND c.type = 'bridge'
  AND c.version = @version AND c.deleted_at IS NULL AND r.bridge_bot_version = c.bridge_bot_version;

-- GetLinkRequest reads a link request by its public_id, with its Connection and whether that is deleted.
-- name: GetLinkRequest :one
SELECT r.id, r.user_id, r.messenger, r.connection_id, r.method, r.target_external_id, r.target_username,
       r.target_display_name, c.public_id AS connection_public_id, c.name AS connection_name,
       (c.deleted_at IS NOT NULL)::boolean AS connection_deleted
FROM account_link_requests r
JOIN connections c ON c.org_id = r.org_id AND c.id = r.connection_id
WHERE r.org_id = @org_id AND r.public_id = @public_id;

-- LockLinkRequest locks a link request for checking its code or token, after its User (LockLinkUser).
-- name: LockLinkRequest :one
SELECT r.id, r.secret_hash, r.attempts, r.expires_at, r.consumed_at, r.voided_at,
       r.bridge_bot_version, c.version AS connection_version, (c.deleted_at IS NOT NULL)::boolean AS connection_deleted,
       coalesce(r.bridge_bot_version <> c.bridge_bot_version, false)::boolean AS wrong_bot
FROM account_link_requests r
JOIN connections c ON c.org_id = r.org_id AND c.id = r.connection_id
WHERE r.org_id = @org_id AND r.id = @id
FOR UPDATE OF r;

-- Read both parts of the confirmation's availability after the link was written.
-- name: ConsumeLinkRequest :one
UPDATE account_link_requests r
SET consumed_at = @now::timestamptz
FROM connections c
JOIN organizations o ON o.id = c.org_id
JOIN account_links al ON al.org_id = c.org_id AND al.connection_id = c.id AND al.public_id = @link
WHERE r.org_id = @org_id AND c.org_id = @org_id AND c.id = r.connection_id
  AND r.id = @id AND r.consumed_at IS NULL AND r.voided_at IS NULL
RETURNING o.direct_messages, c.bridge_info, coalesce(al.bridge_inbound_bot_version = c.bridge_bot_version, false)::boolean AS bridge_inbound, (c.deleted_at IS NOT NULL)::boolean AS connection_deleted;

-- RecordWrongCode counts a wrong code; the attempt that reaches max_attempts voids the request (C-18.AC-2).
-- name: RecordWrongCode :one
UPDATE account_link_requests
SET attempts = attempts + 1,
    voided_at = CASE WHEN attempts + 1 >= @max_attempts::bigint THEN @now::timestamptz ELSE voided_at END
WHERE org_id = @org_id AND id = @id
RETURNING attempts;

-- VoidPendingMattermostRequests voids the pending Mattermost requests of a User for a Connection, which a new one
-- replaces.
-- name: VoidPendingMattermostRequests :execrows
UPDATE account_link_requests
SET voided_at = @now::timestamptz
WHERE org_id = @org_id AND user_id = @user_id AND connection_id = @connection_id AND messenger = 'mattermost'
  AND consumed_at IS NULL AND voided_at IS NULL;

-- VoidPendingBridgeCodeRequests voids the pending Bridge code requests of a User for a Connection, which a new one
-- replaces.
-- name: VoidPendingBridgeCodeRequests :execrows
UPDATE account_link_requests
SET voided_at = @now::timestamptz
WHERE org_id = @org_id AND user_id = @user_id AND connection_id = @connection_id AND messenger = 'bridge'
  AND method = 'code' AND consumed_at IS NULL AND voided_at IS NULL;

-- VoidPendingSlackRequests voids the pending Slack requests of a User for a Connection, which a new one replaces.
-- name: VoidPendingSlackRequests :execrows
UPDATE account_link_requests
SET voided_at = @now::timestamptz
WHERE org_id = @org_id AND user_id = @user_id AND connection_id = @connection_id AND messenger = 'slack'
  AND consumed_at IS NULL AND voided_at IS NULL;

-- name: VoidLinkRequest :exec
UPDATE account_link_requests
SET voided_at = @now::timestamptz
WHERE org_id = @org_id AND id = @id AND consumed_at IS NULL AND voided_at IS NULL;

-- LockCodeTarget takes, until the transaction ends, the lock of the Mattermost, Bridge or Slack code requests for one
-- account of a Connection (class db.AccountLinkCodeTargetLockClass), so that the count of its requests and the new one
-- of concurrent requests serialize. A collision of the hash only serializes two accounts.
-- name: LockCodeTarget :exec
SELECT pg_advisory_xact_lock(@lock_class::int, hashtext(format('%s/%s/%s', @org_id::bigint, @connection_id::bigint,
                                                                @target_external_id::text)));

-- CountUserCodeRequests counts the Mattermost code requests of a User made after since, with the oldest of them.
-- name: CountUserCodeRequests :one
SELECT count(*)::bigint AS requests, coalesce(min(created_at), @since::timestamptz)::timestamptz AS oldest
FROM account_link_requests
WHERE org_id = @org_id AND user_id = @user_id AND messenger = 'mattermost' AND created_at > @since::timestamptz;

-- CountTargetCodeRequests counts the Mattermost code requests for one account of a Connection made after since: those
-- of any User, and those of the User user_id with the oldest of them.
-- name: CountTargetCodeRequests :one
SELECT count(*)::bigint AS requests, count(*) FILTER (WHERE user_id = @user_id)::bigint AS user_requests,
       coalesce(min(created_at) FILTER (WHERE user_id = @user_id), @since::timestamptz)::timestamptz AS user_oldest
FROM account_link_requests
WHERE org_id = @org_id AND connection_id = @connection_id AND target_external_id = @target_external_id
  AND messenger = 'mattermost' AND created_at > @since::timestamptz;

-- CountUserBridgeCodeRequests counts the Bridge code requests of a User made after since, with the oldest of them.
-- name: CountUserBridgeCodeRequests :one
SELECT count(*)::bigint AS requests, coalesce(min(created_at), @since::timestamptz)::timestamptz AS oldest
FROM account_link_requests
WHERE org_id = @org_id AND user_id = @user_id AND messenger = 'bridge' AND method = 'code'
  AND created_at > @since::timestamptz;

-- CountTargetBridgeCodeRequests counts the Bridge code requests for one account of a Connection made after since:
-- those of any User, and those of the User user_id with the oldest of them.
-- name: CountTargetBridgeCodeRequests :one
SELECT count(*)::bigint AS requests, count(*) FILTER (WHERE user_id = @user_id)::bigint AS user_requests,
       coalesce(min(created_at) FILTER (WHERE user_id = @user_id), @since::timestamptz)::timestamptz AS user_oldest
FROM account_link_requests
WHERE org_id = @org_id AND connection_id = @connection_id AND target_external_id = @target_external_id
  AND messenger = 'bridge' AND method = 'code' AND created_at > @since::timestamptz;

-- CountUserSlackCodeRequests counts the Slack code requests of a User made after since, with the oldest of them.
-- name: CountUserSlackCodeRequests :one
SELECT count(*)::bigint AS requests, coalesce(min(created_at), @since::timestamptz)::timestamptz AS oldest
FROM account_link_requests
WHERE org_id = @org_id AND user_id = @user_id AND messenger = 'slack' AND created_at > @since::timestamptz;

-- CountTargetSlackCodeRequests counts the Slack code requests for one account of a Connection made after since: those
-- of any User, and those of the User user_id with the oldest of them.
-- name: CountTargetSlackCodeRequests :one
SELECT count(*)::bigint AS requests, count(*) FILTER (WHERE user_id = @user_id)::bigint AS user_requests,
       coalesce(min(created_at) FILTER (WHERE user_id = @user_id), @since::timestamptz)::timestamptz AS user_oldest
FROM account_link_requests
WHERE org_id = @org_id AND connection_id = @connection_id AND target_external_id = @target_external_id
  AND messenger = 'slack' AND created_at > @since::timestamptz;

-- DeleteUserAccountLinks deletes every link of a User and returns them with their Connections (C-03.FR-13).
-- name: DeleteUserAccountLinks :many
WITH deleted AS (
    DELETE FROM account_links
    WHERE org_id = @org_id AND user_id = @user_id
    RETURNING id, public_id, messenger, connection_id, external_id, username, display_name
)
SELECT d.public_id, d.messenger, d.external_id, d.username, d.display_name, c.public_id AS connection_public_id,
       c.name AS connection_name
FROM deleted d
JOIN connections c ON c.org_id = @org_id AND c.id = d.connection_id
ORDER BY d.id;

-- name: VoidUserLinkRequests :execrows
UPDATE account_link_requests
SET voided_at = @now::timestamptz
WHERE org_id = @org_id AND user_id = @user_id AND consumed_at IS NULL AND voided_at IS NULL;

-- PruneLinkRequests deletes up to batch_size link requests that expired before @before, consumed and voided ones
-- included, whatever their messenger. A request being used is skipped and taken at the next run. The batch is chosen
-- once, in a materialized CTE: a subquery that a plan scans again for each deleted row skips the rows the statement
-- already deleted, as locked by itself, and takes more than the batch.
-- name: PruneLinkRequests :execrows
WITH doomed AS MATERIALIZED (
    SELECT o.id FROM account_link_requests o
    WHERE o.org_id = @org_id AND o.expires_at < @before::timestamptz
    ORDER BY o.id
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED
)
DELETE FROM account_link_requests r
USING doomed d
WHERE r.org_id = @org_id AND r.id = d.id;

-- InsertAccountLinksUpdate requests, in the transaction of a new, replaced, changed or removed Account link of a User,
-- that it reach the open Root messages whose footer names the User (C-12.FR-12), whose Mention of them the link makes,
-- with a row account_links with the User in user_id, which the open_group_updates worker of any replica claims; its
-- run walks the open Alert Groups whose Owner or snoozer the User is. A row account_links or user_name of the User that
-- no worker has claimed yet already covers the change, since its run renders the name and the links as they are then:
-- it is locked, so that no worker claims it before this transaction commits, and no second one is inserted. The row is
-- written even while no open Alert Group names the User: a Snapshot in flight may be giving one back its Owner or
-- snoozer, which the run waits for under the lock of the evaluation.
-- name: InsertAccountLinksUpdate :execrows
WITH pending AS (
    SELECT u.id
    FROM open_group_updates u
    WHERE u.org_id = @org_id AND u.kind IN ('user_name', 'account_links') AND u.user_id = @user_id
      AND u.leased_by IS NULL
    FOR UPDATE
)
INSERT INTO open_group_updates (org_id, kind, user_id, requested_at)
SELECT @org_id, 'account_links', @user_id, @requested_at::timestamptz
WHERE NOT EXISTS (SELECT 1 FROM pending);

-- NotifyOpenGroupUpdates wakes the open Alert Group update workers of every replica once the transaction commits.
-- name: NotifyOpenGroupUpdates :exec
SELECT pg_notify(@channel::text, '');

-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE account_links
    ADD COLUMN direct_unreachable_at timestamptz,
    ADD COLUMN direct_unreachable_reason text,
    ADD COLUMN direct_link_version bigint NOT NULL DEFAULT 1,
    ADD COLUMN direct_refusal_version bigint NOT NULL DEFAULT 0,
    ADD CONSTRAINT account_links_direct_unreachable_check CHECK (
        (direct_unreachable_at IS NULL) = (direct_unreachable_reason IS NULL)
        AND direct_unreachable_reason IN ('bot_blocked', 'account_unavailable', 'direct_messages_not_accepted'));

-- UpdateAccountLink names connection_id even when the same person links
-- the same account through the same bot, including from an earlier replica.
CREATE FUNCTION relink_direct_messages() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    NEW.direct_link_version := OLD.direct_link_version + 1;
    NEW.direct_unreachable_at := NULL;
    NEW.direct_unreachable_reason := NULL;
    RETURN NEW;
END;
$$;

CREATE TRIGGER account_links_relink_direct_messages
    BEFORE UPDATE OF connection_id ON account_links
    FOR EACH ROW EXECUTE FUNCTION relink_direct_messages();

-- A rename changes the configuration version without replacing the bot.
-- Re-encryption changes the ciphertext without changing the version.
-- A Bridge already has bridge_bot_version (0082).
ALTER TABLE connections ADD COLUMN direct_bot_version bigint NOT NULL DEFAULT 1;

CREATE FUNCTION change_direct_bot() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    NEW.direct_bot_version := OLD.direct_bot_version + 1;
    RETURN NEW;
END;
$$;

CREATE TRIGGER connections_change_direct_bot
    BEFORE UPDATE OF version ON connections
    FOR EACH ROW WHEN (OLD.type <> 'bridge' AND NEW.version <> OLD.version
        AND (NEW.bot_token_ciphertext IS DISTINCT FROM OLD.bot_token_ciphertext
             OR NEW.mattermost_server_url IS DISTINCT FROM OLD.mattermost_server_url
             OR NEW.telegram_bot_api_base_url IS DISTINCT FROM OLD.telegram_bot_api_base_url))
    EXECUTE FUNCTION change_direct_bot();

-- A later press needs the original link and bot. A Bridge replay also
-- needs the refusal version at the first offer, before any lost answer.
ALTER TABLE direct_messages
    ADD COLUMN direct_link_version bigint,
    ADD COLUMN direct_refusal_version bigint,
    ADD COLUMN direct_bot_version bigint;

COMMIT;

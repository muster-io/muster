-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE organizations ADD COLUMN direct_messages boolean NOT NULL DEFAULT true;

-- One token, one bot (Bridge protocol v1). Only a token handed to this bot by the person
-- proves they wrote to it. An earlier link or request says nothing about that.
ALTER TABLE connections ADD COLUMN bridge_bot_version bigint NOT NULL DEFAULT 1;
ALTER TABLE account_link_requests ADD COLUMN bridge_bot_version bigint;
ALTER TABLE account_links ADD COLUMN bridge_inbound_bot_version bigint;

-- Cover changes made by a replica of either version. Re-encrypting the same token during
-- a Master key rotation leaves the configuration version alone.
CREATE FUNCTION change_bridge_bot() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    NEW.bridge_bot_version := OLD.bridge_bot_version + 1;
    RETURN NEW;
END;
$$;

CREATE TRIGGER connections_change_bridge_bot
    BEFORE UPDATE OF version ON connections
    FOR EACH ROW WHEN (OLD.type = 'bridge' AND NEW.version <> OLD.version
        AND (NEW.bridge_base_url IS DISTINCT FROM OLD.bridge_base_url
             OR NEW.bot_token_ciphertext IS DISTINCT FROM OLD.bot_token_ciphertext))
    EXECUTE FUNCTION change_bridge_bot();

-- A relink writes connection_id even when unchanged. Only the inbound token path
-- records the bot again after that write, in the same transaction.
CREATE FUNCTION clear_bridge_inbound_bot() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    NEW.bridge_inbound_bot_version := NULL;
    RETURN NEW;
END;
$$;

CREATE TRIGGER account_links_clear_bridge_inbound_bot
    BEFORE UPDATE OF connection_id ON account_links
    FOR EACH ROW WHEN (OLD.messenger = 'bridge')
    EXECUTE FUNCTION clear_bridge_inbound_bot();

COMMIT;

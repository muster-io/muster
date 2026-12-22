-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER account_links_clear_bridge_inbound_bot ON account_links;
DROP FUNCTION clear_bridge_inbound_bot();
DROP TRIGGER connections_change_bridge_bot ON connections;
DROP FUNCTION change_bridge_bot();
ALTER TABLE account_links DROP COLUMN bridge_inbound_bot_version;
ALTER TABLE account_link_requests DROP COLUMN bridge_bot_version;
ALTER TABLE connections DROP COLUMN bridge_bot_version;
ALTER TABLE organizations DROP COLUMN direct_messages;

COMMIT;

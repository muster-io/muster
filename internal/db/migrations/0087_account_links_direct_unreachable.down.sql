-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER account_links_relink_direct_messages ON account_links;
DROP FUNCTION relink_direct_messages();
ALTER TABLE account_links
    DROP CONSTRAINT account_links_direct_unreachable_check,
    DROP COLUMN direct_link_version,
    DROP COLUMN direct_refusal_version,
    DROP COLUMN direct_unreachable_at,
    DROP COLUMN direct_unreachable_reason;
DROP TRIGGER connections_change_direct_bot ON connections;
DROP FUNCTION change_direct_bot();
ALTER TABLE connections DROP COLUMN direct_bot_version;
ALTER TABLE direct_messages
    DROP COLUMN direct_link_version,
    DROP COLUMN direct_refusal_version,
    DROP COLUMN direct_bot_version;

COMMIT;

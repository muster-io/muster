-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER direct_messages_settle_earlier_send ON direct_messages;
DROP FUNCTION settle_earlier_direct_send();

ALTER TABLE direct_messages
    DROP COLUMN snooze_buttons_confirmed,
    DROP COLUMN snooze_button_seconds;

COMMIT;

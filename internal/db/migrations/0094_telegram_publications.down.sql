-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER guard_telegram_thread ON deliveries;
DROP FUNCTION guard_telegram_thread();
DROP TRIGGER reset_telegram_publication ON deliveries;
DROP FUNCTION reset_telegram_publication();
DROP FUNCTION telegram_chat_matches(bigint, bigint, boolean, text, text);
ALTER TABLE thread_replies DROP COLUMN telegram_discussion_chat_id;
ALTER TABLE deliveries DROP COLUMN telegram_channel_chat_id,
                       DROP COLUMN telegram_discussion_chat_id,
                       DROP COLUMN telegram_thread_revision;

COMMIT;

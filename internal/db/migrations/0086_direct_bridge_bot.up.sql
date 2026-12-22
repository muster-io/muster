-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- A Bridge bot owns its direct chats, message ids and idempotency keys.
ALTER TABLE direct_messages ADD COLUMN bridge_bot_version bigint;

COMMIT;

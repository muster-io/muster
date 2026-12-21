-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- A signed Snooze names an index. Freeze the first keyboard across retries.
-- An earlier replica recording a send cannot confirm that it used these durations.
ALTER TABLE direct_messages
    ADD COLUMN snooze_button_seconds bigint[],
    ADD COLUMN snooze_buttons_confirmed boolean NOT NULL DEFAULT false;

COMMIT;

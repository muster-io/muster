-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE thread_replies ADD COLUMN event_data jsonb;
ALTER TABLE timeline_entries ADD COLUMN thread_notice jsonb;

COMMIT;

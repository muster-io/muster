-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE timeline_entries DROP COLUMN thread_notice;
ALTER TABLE thread_replies DROP COLUMN event_data;

COMMIT;

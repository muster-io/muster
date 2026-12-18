-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0073_webhook_reach.up.sql. Only the reach of events already deleted is lost.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER webhook_events_keep_reach ON webhook_events;
DROP FUNCTION keep_webhook_reach();
DROP TABLE webhook_reach;

COMMIT;

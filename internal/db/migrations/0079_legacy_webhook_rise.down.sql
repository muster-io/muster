-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER webhook_events_legacy_rise ON webhook_events;
DROP FUNCTION remember_legacy_webhook_rise();

COMMIT;

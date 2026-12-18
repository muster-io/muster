-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER route_webhook_reach ON route_destinations;
DROP FUNCTION sync_route_webhook_reach();

COMMIT;

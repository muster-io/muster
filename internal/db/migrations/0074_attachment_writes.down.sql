-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER alert_groups_attachment_writer_check ON alert_groups;
DROP FUNCTION check_attachment_writer();

-- A removed pair is not a record of reach for the earlier schema.
DELETE FROM webhook_reach WHERE NOT active;
ALTER TABLE webhook_reach DROP COLUMN active;

COMMIT;

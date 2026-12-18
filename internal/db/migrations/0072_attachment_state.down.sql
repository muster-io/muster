-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0072_attachment_state.up.sql. All attachments and replica records stay.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER alert_groups_attachment_state_check ON alert_groups;
DROP FUNCTION check_attachment_state();

COMMIT;

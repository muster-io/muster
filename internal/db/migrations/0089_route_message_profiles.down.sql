-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Discard the development selection and differences. Retain both independent old settings.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE routes DROP COLUMN message_overrides, DROP COLUMN message_profile_id;

COMMIT;

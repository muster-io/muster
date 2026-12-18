-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER replicas_attachment_drain ON replicas;
DROP FUNCTION remember_attachment_drain();
DROP TABLE attachment_drain;

COMMIT;

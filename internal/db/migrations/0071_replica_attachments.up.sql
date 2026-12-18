-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- During a rolling update an older replica could resolve a main Alert Group without resolving the attached ones.
-- Existing records and inserts by older replicas keep Attach unavailable until those replicas stop or expire.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE replicas ADD COLUMN supports_attachments boolean NOT NULL DEFAULT false;

COMMIT;

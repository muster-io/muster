-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0071_replica_attachments.up.sql. The replica records and the attachments stay.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE replicas DROP COLUMN supports_attachments;

COMMIT;

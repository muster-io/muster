-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- Discard only editor references. No external message is removed.
DROP TABLE message_test_operations;
DROP TABLE message_test_posts;
DROP TABLE message_test_sessions;

COMMIT;

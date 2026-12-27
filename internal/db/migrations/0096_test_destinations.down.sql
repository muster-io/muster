-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER replica_editor_history ON replicas;
DROP FUNCTION track_editor_registration();
ALTER TRIGGER replica_profile_drain ON replicas RENAME TO message_profile_drain;
DROP TRIGGER editor_retained_claim ON thread_replies;
DROP TRIGGER editor_retained_claim ON deliveries;
DROP FUNCTION track_editor_claim();
ALTER TABLE message_profile_drain
    DROP COLUMN editor_claim_revision,
    DROP COLUMN editor_legacy_at;
ALTER TABLE message_profile_upgrade
    DROP CONSTRAINT editor_ready_check,
    DROP COLUMN editor_since,
    DROP COLUMN editor_ready;
ALTER TABLE destinations
    DROP CONSTRAINT destinations_test_messenger_check,
    DROP COLUMN is_test;

COMMIT;

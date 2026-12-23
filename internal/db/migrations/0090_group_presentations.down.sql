-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER message_profile_drain ON replicas;
DROP TRIGGER message_profile_registration ON replicas;
DROP TRIGGER message_profile_guard ON ingest_claims;
DROP TRIGGER message_profile_guard ON timers;
DROP TRIGGER message_profile_guard ON open_group_updates;
DROP TRIGGER message_profile_guard ON thread_replies;
DROP TRIGGER message_profile_guard ON deliveries;
DROP TRIGGER message_profile_track ON link_rules;
DROP TRIGGER message_profile_guard ON link_rules;
DROP TRIGGER message_profile_track ON message_profiles;
DROP TRIGGER message_profile_guard ON message_profiles;
DROP TRIGGER message_profile_track ON routes;
DROP TRIGGER message_profile_guard ON routes;
DROP TRIGGER message_profile_guard ON alert_group_presentations;
DROP TRIGGER message_profile_track ON alert_groups;
DROP TRIGGER message_profile_guard ON alert_groups;
DROP TRIGGER message_profile_track ON organizations;
DROP TRIGGER message_profile_guard ON organizations;
DROP FUNCTION remember_message_profile_replica();
DROP FUNCTION guard_message_profile_replica();
DROP FUNCTION track_message_profile_source();
DROP FUNCTION guard_message_profile_write();
DROP TABLE alert_group_presentations;
DROP TABLE message_profile_dirty;
DROP TABLE message_profile_upgrade;
DROP TABLE message_profile_drain;
ALTER TABLE replicas DROP COLUMN message_profile_phase;

COMMIT;

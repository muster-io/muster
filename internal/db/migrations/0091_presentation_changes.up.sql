-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- Existing work keeps its old recipient walk. A marked row is only a
-- wake-up for the pending revisions below, never a source of recipients.
ALTER TABLE open_group_updates ADD COLUMN presentation_work boolean NOT NULL DEFAULT false;

CREATE TABLE alert_group_presentation_changes (
    org_id bigint NOT NULL,
    alert_group_id bigint NOT NULL,
    work_route_id bigint NOT NULL,
    desired_revision bigint NOT NULL CHECK (desired_revision > 0),
    applied_revision bigint NOT NULL DEFAULT 0 CHECK (applied_revision BETWEEN 0 AND desired_revision),
    fields jsonb NOT NULL CHECK (jsonb_typeof(fields) = 'object' AND fields <> '{}'),
    document jsonb NOT NULL CHECK (jsonb_typeof(document) = 'object'
        AND document ? 'channels' AND document -> 'channels' ?& ARRAY['mattermost','telegram','slack','bridge']),
    PRIMARY KEY (org_id, alert_group_id),
    FOREIGN KEY (org_id, alert_group_id)
        REFERENCES alert_group_presentations (org_id, alert_group_id) ON DELETE CASCADE
);
CREATE INDEX presentation_changes_pending ON alert_group_presentation_changes (org_id, work_route_id, alert_group_id)
    WHERE applied_revision < desired_revision;

CREATE TRIGGER presentation_change_guard BEFORE INSERT OR UPDATE ON alert_group_presentation_changes
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();

COMMIT;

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
    -- A changed display key can leave the computed labels unchanged. Keep
    -- that input for future edits without creating a delivery revision.
    desired_revision bigint NOT NULL CHECK (desired_revision >= 0),
    applied_revision bigint NOT NULL DEFAULT 0 CHECK (applied_revision BETWEEN 0 AND desired_revision),
    fields jsonb NOT NULL CHECK (jsonb_typeof(fields) = 'object' AND (desired_revision = 0) = (fields = '{}')),
    document jsonb NOT NULL CHECK (jsonb_typeof(document) = 'object'
        AND document ? 'channels' AND document -> 'channels' ?& ARRAY['mattermost','telegram','slack','bridge']),
    CHECK (desired_revision <> 0 OR (document ? 'display_group_key'
        AND jsonb_typeof(document -> 'display_group_key') = 'array')),
    PRIMARY KEY (org_id, alert_group_id),
    FOREIGN KEY (org_id, alert_group_id)
        REFERENCES alert_group_presentations (org_id, alert_group_id) ON DELETE CASCADE
);
CREATE INDEX presentation_changes_pending ON alert_group_presentation_changes (org_id, work_route_id, alert_group_id)
    WHERE applied_revision < desired_revision;

CREATE TRIGGER presentation_change_guard BEFORE INSERT OR UPDATE ON alert_group_presentation_changes
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();

COMMIT;

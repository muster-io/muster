-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- C-44. The previous replica can still create and edit an Organization. Bootstrap supplies
-- its two built-in Message profiles, default and styles together, without changing any Route.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

CREATE TABLE message_profiles (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id           bigint NOT NULL REFERENCES organizations (id),
    public_id        text NOT NULL CHECK (public_id ~ '^MP[0-9A-HJKMNP-TV-Z]{12}$'),
    system_key       text CHECK (system_key IN ('compact', 'detailed')),
    name             text NOT NULL CHECK (name <> ''),
    owning_team_id   bigint REFERENCES teams (id),
    managed_by       text,
    format_version   bigint NOT NULL CHECK (format_version > 0),
    content_revision bigint NOT NULL DEFAULT 1 CHECK (content_revision > 0),
    document         jsonb NOT NULL CHECK (jsonb_typeof(document) = 'object'
                         AND document ? 'blocks' AND jsonb_typeof(document -> 'blocks') = 'array'),
    version          bigint NOT NULL DEFAULT 1,
    created_at       timestamptz NOT NULL,
    updated_at       timestamptz NOT NULL,
    UNIQUE (org_id, id),
    UNIQUE (org_id, public_id),
    UNIQUE (org_id, system_key),
    CHECK (system_key IS NULL OR (owning_team_id IS NULL AND managed_by IS NULL))
);

CREATE UNIQUE INDEX message_profiles_name_key ON message_profiles (org_id, lower(name));
CREATE INDEX message_profiles_team_idx ON message_profiles (org_id, owning_team_id) WHERE owning_team_id IS NOT NULL;

ALTER TABLE organizations
    ADD COLUMN default_message_profile_id bigint,
    ADD COLUMN message_status_styles jsonb,
    ADD COLUMN message_label_exclusions text[] NOT NULL DEFAULT '{}',
    ADD CONSTRAINT organizations_message_profile_fk FOREIGN KEY (id, default_message_profile_id)
        REFERENCES message_profiles (org_id, id) NOT VALID,
    ADD CONSTRAINT organizations_message_styles_check CHECK (jsonb_typeof(message_status_styles) = 'object'
        AND message_status_styles ?& ARRAY['firing', 'acknowledged', 'snoozed', 'resolved', 'storm']) NOT VALID;

INSERT INTO permissions (name) VALUES ('message-profiles:read'), ('message-profiles:write');
INSERT INTO role_permissions (role, permission) VALUES
    ('admin', 'message-profiles:read'), ('admin', 'message-profiles:write'),
    ('responder', 'message-profiles:read'), ('viewer', 'message-profiles:read');

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE organizations VALIDATE CONSTRAINT organizations_message_profile_fk;
ALTER TABLE organizations VALIDATE CONSTRAINT organizations_message_styles_check;

COMMIT;

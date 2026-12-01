-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Migration 0062 adds the Maintenance windows of C-34: maintenance_windows, each covering exactly one Integration, one
-- Route or one Team from its start to its end, with a reason, the setting maintenance.urgent_passes, who opened it — a
-- User or a Service account — and, once closed early, when; and the Permissions maintenance:read, for every Role, and
-- maintenance:write, for Admins and Responders. A window is planned, active or ended by the business clock, read from
-- its start, its end and its early close on every read, so it needs no timer here; released_at, the moment the release
-- of the Alert Groups it kept back was queued, stays null until a later version writes it. Expand only: the table is
-- empty and an earlier binary reads and writes none of it.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

CREATE TABLE maintenance_windows (
    id                            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id                        bigint NOT NULL REFERENCES organizations (id),
    public_id                     text NOT NULL CHECK (public_id ~ '^MW[0-9A-HJKMNP-TV-Z]{12}$'),
    object_type                   text NOT NULL CHECK (object_type IN ('integration', 'route', 'team')),
    -- The object, which the owning domain closes or deletes the windows of before it deletes it.
    integration_id                bigint REFERENCES integrations (id) ON DELETE RESTRICT,
    route_id                      bigint REFERENCES routes (id) ON DELETE RESTRICT,
    team_id                       bigint REFERENCES teams (id) ON DELETE RESTRICT,
    starts_at                     timestamptz NOT NULL,
    ends_at                       timestamptz NOT NULL,
    reason                        text NOT NULL DEFAULT '',
    urgent_passes                 boolean NOT NULL DEFAULT false,
    created_by_user_id            bigint REFERENCES users (id),
    created_by_service_account_id bigint REFERENCES service_accounts (id),
    created_at                    timestamptz NOT NULL,
    updated_at                    timestamptz NOT NULL,
    closed_at                     timestamptz,  -- an early close, which also set ends_at
    released_at                   timestamptz,  -- the release row of its end was inserted, under the window's lock
    version                       bigint NOT NULL DEFAULT 1,
    UNIQUE (org_id, public_id),
    CONSTRAINT maintenance_windows_span_check CHECK (ends_at > starts_at),
    -- Exactly the column of its object_type names the object.
    CONSTRAINT maintenance_windows_object_check CHECK (
        (integration_id IS NOT NULL) = (object_type = 'integration')
        AND (route_id IS NOT NULL) = (object_type = 'route')
        AND (team_id IS NOT NULL) = (object_type = 'team')),
    -- Opened by exactly one User or Service account.
    CONSTRAINT maintenance_windows_created_by_check CHECK (
        (created_by_user_id IS NULL) <> (created_by_service_account_id IS NULL))
);

-- The windows of one object: its reads, the filter of the list and the foreign keys of its deletion.
CREATE INDEX maintenance_windows_integration_idx ON maintenance_windows (org_id, integration_id, ends_at)
    WHERE integration_id IS NOT NULL;
CREATE INDEX maintenance_windows_route_idx ON maintenance_windows (org_id, route_id, ends_at)
    WHERE route_id IS NOT NULL;
CREATE INDEX maintenance_windows_team_idx ON maintenance_windows (org_id, team_id, ends_at)
    WHERE team_id IS NOT NULL;
-- The windows that have not ended at a time: whether any window is active, and the pruning of the ended ones.
CREATE INDEX maintenance_windows_ends_at_idx ON maintenance_windows (org_id, ends_at);

INSERT INTO permissions (name) VALUES ('maintenance:read'), ('maintenance:write');

INSERT INTO role_permissions (role, permission) VALUES
    ('admin', 'maintenance:read'), ('admin', 'maintenance:write'),
    ('responder', 'maintenance:read'), ('responder', 'maintenance:write'),
    ('viewer', 'maintenance:read');

COMMIT;

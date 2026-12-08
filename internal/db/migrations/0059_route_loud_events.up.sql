-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Adds the Loud and Quiet settings of a Route (C-36.FR-1, FR-10): routes.loud_events, the Loud events that are Loud on
-- the Route (route.loud_events), the values of the MentionEvent schema that Mention entries use, and
-- routes.new_alerts_remove_ack, "New Alerts remove the acknowledgement" (route.new_alerts_remove_ack).
-- routes_loud_events_check keeps loud_events within the seven names; a name listed twice cannot be refused by a CHECK,
-- which takes no subquery, so the application refuses it. The defaults give every existing Route, the Default route
-- included, all seven Loud events and new_alerts_remove_ack off, the fixed loudness of L1, whatever profile the Route
-- was created with: profiles are not stored. No Alert Group, Timeline entry or Root message changes.
-- Expand only: the application writes both columns on every create and update, so the defaults matter only to a
-- replica without this migration that still runs during a rolling update; it neither reads nor writes the columns, so
-- the Routes it creates take the defaults, and it records every event with the loudness of L1. One transaction: NOT
-- NULL columns with constant defaults are a change of the catalog only, and the CHECK reads the few rows of routes.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE routes
    ADD COLUMN loud_events text[] NOT NULL
        DEFAULT ARRAY['new_alert_group', 'new_alerts', 'reopen', 'ack_timeout', 'snooze_ended', 'rise_to_urgent',
            'storm_started']::text[]
        CONSTRAINT routes_loud_events_check CHECK (loud_events <@ ARRAY['new_alert_group', 'new_alerts', 'reopen',
            'ack_timeout', 'snooze_ended', 'rise_to_urgent', 'storm_started']::text[]),
    ADD COLUMN new_alerts_remove_ack boolean NOT NULL DEFAULT false;

COMMIT;

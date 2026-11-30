-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0059_route_loud_events.up.sql. The Loud and Quiet settings of every Route are lost, with their CHECK: a
-- replica without the columns records every event with the loudness of L1. Up again gives every Route all seven Loud
-- events and new_alerts_remove_ack off.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE routes
    DROP COLUMN loud_events,
    DROP COLUMN new_alerts_remove_ack;

COMMIT;

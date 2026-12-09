-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Adds destination_test_runs, the step-by-step tests of Destinations (C-42.FR-1): one row per run, with its Destination,
-- who started it — a User or a Service account — its source and Severity level, how many of its steps were made, the
-- result of each step made or tried (results), the identifier of its Root message in its messenger once the first step
-- posted it (message_ref, which lives as long as the run; journal D768), and when it started and last made a step. A
-- run ends when its last step is made, when an Admin ends it, or once it has made no step for
-- destination_test.idle_timeout on the business clock; the next step, read or new run of its Destination that finds it
-- expired deletes it (no Leader task), through the index on (org_id, last_step_at). Its Test messages stay in the
-- messenger: nothing here points at them once the row is gone. The rows go with their Destination's row.
-- Expand only: the table is new and empty, and an earlier binary neither reads nor writes it; no CHECK is replaced.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

CREATE TABLE destination_test_runs (
    id                            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id                        bigint NOT NULL REFERENCES organizations (id),
    public_id                     text NOT NULL CHECK (public_id ~ '^DT[0-9A-HJKMNP-TV-Z]{12}$'),
    destination_id                bigint NOT NULL REFERENCES destinations (id) ON DELETE CASCADE,
    -- who started the run: a User or a Service account, never both; neither is ever deleted as a row
    created_by_user_id            bigint REFERENCES users (id),
    created_by_service_account_id bigint REFERENCES service_accounts (id),
    source                        jsonb NOT NULL,   -- the TestSource: {"kind": …, "alert_group_id": …}
    severity_level                text NOT NULL CHECK (severity_level IN ('critical', 'warning', 'info')),
    step_number                   integer NOT NULL DEFAULT 0 CHECK (step_number BETWEEN 0 AND 8),  -- steps made
    results                       jsonb NOT NULL DEFAULT '[]',  -- the result of each step made or tried, in order
    message_ref                   text,  -- the Root message's identifier in its messenger, null before the first step
    created_at                    timestamptz NOT NULL,
    last_step_at                  timestamptz NOT NULL,
    CONSTRAINT destination_test_runs_creator_check
        CHECK (num_nonnulls(created_by_user_id, created_by_service_account_id) = 1),
    UNIQUE (org_id, public_id)
);

-- The runs of a Destination: its reads, steps and new runs, and the lazy expiry of its idle runs.
CREATE INDEX destination_test_runs_destination_idx ON destination_test_runs (org_id, destination_id);

-- The idle runs of an Organization, by the time of their last step.
CREATE INDEX destination_test_runs_last_step_idx ON destination_test_runs (org_id, last_step_at);

COMMIT;

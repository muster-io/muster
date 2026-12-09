-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Adds destination_test_presses, the presses on the Test messages of a step-by-step test that reached Muster
-- (C-42.FR-5): one row per press on a button of a run's Test message, or per Text command in the Thread of a Bridge
-- run's Test message, with its run, the step whose message it was on, the Command of the button or of the Text command
-- (action), who pressed — the User's login when the account has an Account link, with user_id, else the messenger's
-- own name of the person, as the bot of a Mattermost run's own press is named — and when, on the business clock. The
-- rows go with their run, and with it with its Destination's row; a press whose run has ended is recorded nowhere.
-- Expand only: the table is new and empty, and an earlier binary neither reads nor writes it; no CHECK is replaced.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

CREATE TABLE destination_test_presses (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id     bigint NOT NULL REFERENCES organizations (id),
    run_id     bigint NOT NULL REFERENCES destination_test_runs (id) ON DELETE CASCADE,
    step       text NOT NULL CHECK (step IN ('created', 'new_alert', 'acknowledge', 'reminder', 'takeover', 'snooze',
                                             'resolve', 'unresolve')),
    action     text NOT NULL CHECK (action <> ''),
    person     text NOT NULL CHECK (person <> ''),
    user_id    bigint REFERENCES users (id),  -- the User the account is linked to; null without an Account link
    pressed_at timestamptz NOT NULL
);

-- The presses of a run, which its read lists, and the cascade of its deletion.
CREATE INDEX destination_test_presses_run_idx ON destination_test_presses (org_id, run_id);

COMMIT;

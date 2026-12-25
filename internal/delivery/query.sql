-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

-- Delivery (C-11, ADR-0005, schema.md §4.11 and §5): the Desired state per Alert Group and Destination, its
-- reconciliation by the delivery worker, Thread replies, the shared limiter buckets, the delivery events and the
-- Telegram copy buffer. Only this package writes deliveries, thread_replies, rate_limit_buckets, delivery_events and
-- telegram_post_copies. Due times are business times and leases real times; both come from Go. Row locks follow the
-- lock order of the delivery worker (worker.go): an explicit lock on a row of deliveries, storms or destinations is FOR
-- NO KEY UPDATE, so that the FOR KEY SHARE of a foreign-key check never waits for it, outside the SKIP LOCKED claims.

-- ListRouteDestinations lists the Destinations of a Route that are not deleted, with their Severity conditions, their
-- health, the mode of an outgoing webhook and whether it has a "reply in thread" request, and their button set with the
-- Organization's, which a Destination without its own follows, in id order, for Enqueue.
-- name: ListRouteDestinations :many
SELECT d.id, d.public_id, d.name, d.type, d.connection_id, d.health, d.webhook_mode,
       coalesce(jsonb_typeof(d.webhook_template_config -> 'reply_in_thread') = 'object', false)::boolean AS webhook_replies,
       d.buttons, o.buttons AS organization_buttons, rd.severity_condition
FROM route_destinations rd
JOIN destinations d ON d.org_id = rd.org_id AND d.id = rd.destination_id
JOIN organizations o ON o.id = d.org_id
WHERE rd.org_id = @org_id AND rd.route_id = @route_id AND d.deleted_at IS NULL
ORDER BY d.id;

-- ListTeamDestinations lists the Destinations of the Teams that are not deleted, with the Team and the Severity
-- condition of each and what ListRouteDestinations reads of them, by Team and Destination (C-26.FR-2).
-- name: ListTeamDestinations :many
SELECT td.team_id, d.id, d.public_id, d.name, d.type, d.connection_id, d.health, d.webhook_mode,
       coalesce(jsonb_typeof(d.webhook_template_config -> 'reply_in_thread') = 'object', false)::boolean AS webhook_replies,
       d.buttons, o.buttons AS organization_buttons, td.severity_condition, td.webhook_reach_checked
FROM team_destinations td
JOIN destinations d ON d.org_id = td.org_id AND d.id = td.destination_id
JOIN organizations o ON o.id = d.org_id
WHERE td.org_id = @org_id AND td.team_id = ANY(@team_ids::bigint[]) AND d.deleted_at IS NULL
ORDER BY td.team_id, d.id;

-- ListDestinationsByID reads, as ListRouteDestinations does, the Destinations that are not deleted among @ids: those
-- the dispatcher recorded destination_joined for, which the reach Enqueue reads again may have lost meanwhile.
-- name: ListDestinationsByID :many
SELECT d.id, d.public_id, d.name, d.type, d.connection_id, d.health, d.webhook_mode,
       coalesce(jsonb_typeof(d.webhook_template_config -> 'reply_in_thread') = 'object', false)::boolean AS webhook_replies,
       d.buttons, o.buttons AS organization_buttons
FROM destinations d
JOIN organizations o ON o.id = d.org_id
WHERE d.org_id = @org_id AND d.id = ANY(@ids::bigint[]) AND d.deleted_at IS NULL
ORDER BY d.id;

-- ListGroupDestinations lists the deliveries of the Alert Group and its outgoing webhook recipients, in id order.
-- The latter are independent of Root messages (C-34.FR-12). Until a change of membership or retention records
-- the pair, the first event other than escalation_webhook gives the answer. A removed pair overrides old events,
-- pending or delivered, and the retention trigger never changes an existing pair (C-15.FR-2, C-26.FR-4 to FR-6).
-- name: ListGroupDestinations :many
SELECT d.id, d.public_id, d.name, d.type, d.connection_id, d.health, d.webhook_mode,
       coalesce(jsonb_typeof(d.webhook_template_config -> 'reply_in_thread') = 'object', false)::boolean AS webhook_replies,
       d.buttons, o.buttons AS organization_buttons, x.id AS delivery_id,
       coalesce(x.state, '')::text AS state, x.held_by_storm_id, coalesce(x.desired_retire, false)::boolean AS retiring,
       coalesce(r.active, e.found, false)::boolean AS receives_events, (r.active IS FALSE)::boolean AS inactive
FROM destinations d
JOIN organizations o ON o.id = d.org_id
LEFT JOIN deliveries x ON x.org_id = @org_id AND x.alert_group_id = @alert_group_id::bigint AND x.destination_id = d.id
LEFT JOIN webhook_reach r ON r.org_id = @org_id AND r.alert_group_id = @alert_group_id::bigint AND r.destination_id = d.id
LEFT JOIN LATERAL (SELECT true AS found
                   FROM webhook_events w
                   WHERE w.org_id = @org_id AND w.alert_group_id = @alert_group_id::bigint AND w.destination_id = d.id
                     AND d.type = 'webhook' AND r.active IS NULL AND w.event <> 'escalation_webhook'
                   LIMIT 1) e ON true
WHERE d.org_id = @org_id AND d.deleted_at IS NULL AND (x.id IS NOT NULL OR r.active IS NOT NULL OR e.found)
ORDER BY d.id;

-- SetWebhookReach records only changes of membership, including those without a lifecycle event. An inactive
-- pair keeps the queued events of the old membership from making a removed Destination a recipient again.
-- name: SetWebhookReach :exec
INSERT INTO webhook_reach (org_id, alert_group_id, destination_id, active)
SELECT @org_id::bigint, unnest(@alert_group_ids::bigint[]), unnest(@destination_ids::bigint[]), unnest(@active::boolean[])
ON CONFLICT (alert_group_id, org_id, destination_id) DO UPDATE
SET active = excluded.active
WHERE webhook_reach.org_id = @org_id AND webhook_reach.active <> excluded.active;

-- ShareRouteMembership takes, until the transaction ends, the shared membership lock of a Route, which a change of its
-- Destinations takes exclusively (routing's LockRouteMembership, class db.RouteMembershipLockClass): an Enqueue and a
-- change of the Route's Destinations serialize, so that neither misses a delivery the other creates or retires. An
-- advisory lock, not a lock of the Route's row: the move of open Alert Groups to the Default route holds that row and
-- then locks the Alert Groups, which a Command holds before its Enqueue.
-- name: ShareRouteMembership :exec
SELECT pg_advisory_xact_lock_shared(@lock_class::int, hashint8(@route_id::bigint));

-- ShareTeamMembership takes, until the transaction ends, the shared membership lock of a Team (class
-- db.TeamMembershipLockClass), which a change of the Team's Destination entries, the Team's deletion and the deletion
-- of a Destination it names take exclusively: after the Route's membership lock, by Team id, before the Team's entries
-- are read.
-- name: ShareTeamMembership :exec
SELECT pg_advisory_xact_lock_shared(@lock_class::int, hashint8(@team_id::bigint));

-- GetRouteDelivery reads what delivery needs of a Route, deleted or not: its public_id and name, its language, its
-- Thread batching window, its Storm threshold, "Also to the Teams from the label" and its Loud events, which decide
-- the loudness of the delivery events that follow the Route's settings at the moment delivery decides (C-36.FR-3,
-- FR-4).
-- name: GetRouteDelivery :one
SELECT public_id, name, language, thread_batching_window_seconds, storm_threshold, deliver_to_teams, loud_events
FROM routes
WHERE org_id = @org_id AND id = @id;

-- GetCreatedLoudness reads the loudness the created entry of an Alert Group was recorded with, for a Destination
-- that a later rendering publishes as part of its first Publication (C-36.FR-4); no row when the entry is gone.
-- name: GetCreatedLoudness :one
SELECT loudness
FROM timeline_entries
WHERE org_id = @org_id AND alert_group_id = @alert_group_id AND event = 'created'
LIMIT 1;

-- GetStormLoudEvents reads the Loud events of the Route of a Storm, deleted or not, when the first publication of its
-- Storm summary is made: it is Loud only where the Route lists storm_started then (C-36.FR-2 to FR-4).
-- name: GetStormLoudEvents :one
SELECT r.loud_events
FROM storms s
JOIN routes r ON r.org_id = s.org_id AND r.id = s.route_id
WHERE s.org_id = @org_id AND s.id = @id;

-- EnsureDelivery creates the delivery of an Alert Group and a Destination when it is missing, held by the Storm
-- @held_by_storm_id when one stands for it, or by a Maintenance window (@held_by_maintenance) that keeps its Alert
-- Group back (C-34.FR-11), due at 'infinity' then, as every delivery a window holds, and locks it either way; inserted
-- tells a new one, state whether it ended and held_by_storm_id whether a Storm holds it, unpublished whether it has no
-- Root message for Thread replies to wait for. The @entries that reach it are appended to those it has, each Route or
-- Team once with the condition it first reached it with (C-26.FR-3). A delivery the release of a Maintenance window
-- creates as part of the first Publication of an Alert Group never published before carries the mark of that
-- Publication (@published_after_maintenance_at, ReleaseMaintenance); every other one none.
-- name: EnsureDelivery :one
INSERT INTO deliveries (org_id, destination_id, alert_group_id, held_by_storm_id, held_by_maintenance, state, urgent,
                        publication_loud, entries, next_attempt_at, published_after_maintenance_at, created_at,
                        updated_at)
VALUES (@org_id, @destination_id, @alert_group_id, sqlc.narg('held_by_storm_id')::bigint,
        @held_by_maintenance::boolean, 'pending', @urgent, sqlc.narg('publication_loud')::boolean, @entries::jsonb,
        CASE WHEN @held_by_maintenance::boolean THEN 'infinity'::timestamptz ELSE @now END,
        sqlc.narg('published_after_maintenance_at')::timestamptz, @now, @now)
ON CONFLICT (alert_group_id, destination_id) WHERE alert_group_id IS NOT NULL
DO UPDATE SET updated_at = deliveries.updated_at,
              entries    = deliveries.entries
                           || coalesce((SELECT jsonb_agg(e.value)
                                        FROM jsonb_array_elements(excluded.entries) AS e
                                        WHERE NOT deliveries.entries @> jsonb_build_array(e.value - 'severity_condition')),
                                       '[]'::jsonb)
RETURNING id, desired_version, desired_hash, thread_batch_until, state, held_by_storm_id, late_note,
          (xmax = 0)::boolean AS inserted, (published_at IS NULL)::boolean AS unpublished;

-- SetDesired stores a new Desired state: the next version, its text, payload and hash, the key that signed its
-- buttons, the receipt time of the oldest Snapshot it carries that is not delivered yet, and makes the delivery due
-- now, and returns the state it leaves. A delivery that was pending and waits out the backoff of a counted Transient
-- error (attempts > 0) keeps that time, or a later wait set since, so that a change neither retries it at once nor
-- uses up the attempts of delivery.transient_budget sooner (C-11.FR-8); its next attempt sends the newest version. A
-- delivery deleted in the messenger or retired stays so; a withheld one stays so, its budget kept, unless its Alert
-- Group is open again (@open), when it is published after all, Loud when it is @firing (C-11.FR-19), with a fresh
-- Transient budget: the attempts and the last error of a Transient error counted before it was withheld are forgotten
-- (C-11.FR-8); a Not delivered one starts a new delivery (C-11.FR-10), Quiet when it was never published and the
-- change is one of configuration (@quiet: a re-render without lifecycle events, or only rises that the Route's Minimum
-- severity made). An open Alert Group carries no late note: a late Publication whose Alert Group opened again before
-- it was made loses the note and takes the loudness of the recovery rule, Loud when @firing (C-11.FR-11): Enqueue
-- passes firing and the Route listing new_alert_group (C-36.FR-2); only Enqueue reaches this branch for an open
-- Alert Group, as only a Reopen opens one again, so the firing that the re-renders of refresh.go and rerender.go pass
-- never decides a governed Publication.
-- configuration_only marks the edit of a published Root message that a change of configuration alone made
-- (@configuration_only, configurationOnly in enqueue.go), which ClaimDueDeliveries takes after the rest: set only on a
-- delivered row, kept on a pending row that had it, cleared once the edit is delivered (MarkDelivered, RecordDelivered,
-- RecordRepublished) and by any other change, so that a Publication, a final edit, a delivery restarted after Not
-- delivered and a re-render on top of the pending change of an Alert or a Command keep their place. A change that is
-- not one of configuration (not @quiet) clears published_by_configuration: an Alert or a Command restarting the first
-- Publication makes it one that starts the Escalation chains. While a Maintenance window keeps the Alert Group back
-- (@kept_back), a delivery without a Root message is held (held_by_maintenance), so that its Publication waits for the
-- release; its Root messages are edited as usual (C-34.FR-11). Only a withheld delivery published after all takes the
-- hold afresh; nothing else here clears it. A delivery left pending and held is due at 'infinity', behind every due
-- delivery of its Destination, so that the reads of a Destination's first pending delivery stop before it; the
-- release makes it due again. One whose first Publication is in flight is held too: its outcome, which publishes it,
-- clears the hold (RecordDelivered), so that its edits — the mark among them — go out. A withheld delivery published
-- after all loses the reason it was withheld for (withheld_reason, C-34.FR-17).
-- name: SetDesired :one
UPDATE deliveries
SET desired_version     = desired_version + 1,
    desired_text        = @desired_text::text,
    desired_payload     = @desired_payload,
    desired_hash        = @desired_hash,
    desired_button_key_id = sqlc.narg('button_key_id')::text,
    desired_received_at = coalesce(desired_received_at, sqlc.narg('received_at')::timestamptz),
    state               = CASE
                              WHEN state IN ('deleted_in_messenger', 'retired') THEN state
                              WHEN state = 'withheld' AND NOT @open::boolean THEN state
                              ELSE 'pending'
                          END,
    withheld_reason     = CASE WHEN state = 'withheld' AND NOT @open::boolean THEN withheld_reason END,
    publication_loud    = CASE
                              WHEN @quiet::boolean AND state = 'not_delivered' AND published_at IS NULL THEN false
                              WHEN (state = 'withheld' OR (late_note AND published_at IS NULL)) AND @open::boolean
                                  THEN @firing::boolean
                              ELSE publication_loud
                          END,
    late_note           = CASE WHEN @open::boolean THEN false ELSE late_note END,
    published_by_configuration = published_by_configuration AND @quiet::boolean,
    held_by_maintenance = CASE
                              WHEN state = 'withheld' AND @open::boolean
                                  THEN @kept_back::boolean AND published_at IS NULL
                              WHEN state IN ('withheld', 'deleted_in_messenger', 'retired') THEN held_by_maintenance
                              ELSE held_by_maintenance OR (@kept_back::boolean AND published_at IS NULL)
                          END,
    configuration_only  = @configuration_only::boolean AND published_at IS NOT NULL AND NOT desired_retire
                          AND (state = 'delivered' OR (state = 'pending' AND configuration_only)),
    urgent              = @urgent,
    attempts            = CASE WHEN state = 'withheld' AND @open::boolean THEN 0 ELSE attempts END,
    first_failed_at     = CASE WHEN state = 'withheld' AND @open::boolean THEN NULL ELSE first_failed_at END,
    last_error_class    = CASE WHEN state = 'withheld' AND @open::boolean THEN NULL ELSE last_error_class END,
    last_error          = CASE WHEN state = 'withheld' AND @open::boolean THEN NULL ELSE last_error END,
    next_attempt_at     = CASE
                              WHEN CASE
                                       WHEN state = 'withheld' AND @open::boolean
                                           THEN @kept_back::boolean AND published_at IS NULL
                                       WHEN state IN ('withheld', 'deleted_in_messenger', 'retired') THEN false
                                       ELSE held_by_maintenance OR (@kept_back::boolean AND published_at IS NULL)
                                   END
                                  THEN 'infinity'::timestamptz
                              WHEN state = 'pending' AND attempts > 0 THEN greatest(next_attempt_at, @now)
                              ELSE @now
                          END,
    updated_at          = @now
WHERE org_id = @org_id AND id = @id
RETURNING state;

-- GetDesiredMessage reads, after EnsureDelivery locked the delivery, its stored message, whether its Root message may
-- have been shown — published, or its Publication started and still pending, so possibly in flight — and the type and
-- Connection of its Destination as they are now, which a change of the Connection committed since the rendering read
-- them may have changed, for a rendering whose hash is the stored one (storedNeeds in render.go, C-12.FR-12).
-- name: GetDesiredMessage :one
SELECT d.desired_payload,
       (d.published_at IS NOT NULL OR (d.publication_started_at IS NOT NULL AND d.state = 'pending'))::boolean AS shown,
       ds.type AS destination_type, ds.connection_id, coalesce(ds.bridge_channel_id, '')::text AS bridge_channel_id,
       c.bridge_info
FROM deliveries d
JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
LEFT JOIN connections c ON c.org_id = d.org_id AND c.id = ds.connection_id AND ds.type = 'bridge'
WHERE d.org_id = @org_id AND d.id = @id;

-- RefreshDesiredMessage writes the text and payload of a rendering that reads as the stored Desired state, whose hash
-- @desired_hash it keeps, but whose stored message is older in what it keeps for other identity spaces than its
-- Destination's (storedNeeds in render.go, C-12.FR-12): the version, the state, the due time and the hash stay, so
-- nothing is sent, and a later send — after a change of the Destination's Connection — writes the footer of the new
-- space as it is now. A delivery whose hash changed meanwhile is left to the change that made it.
-- name: RefreshDesiredMessage :exec
UPDATE deliveries
SET desired_text = @desired_text::text, desired_payload = @desired_payload
WHERE org_id = @org_id AND id = @id AND desired_hash = @desired_hash;

-- SetDeliveryUrgent follows the urgency of the Alert Group when its message did not change.
-- name: SetDeliveryUrgent :exec
UPDATE deliveries
SET urgent = @urgent, updated_at = @now
WHERE org_id = @org_id AND id = @id AND urgent <> @urgent;

-- SetThreadBatchUntil opens or moves the Thread batching window of a delivery.
-- name: SetThreadBatchUntil :exec
UPDATE deliveries
SET thread_batch_until = @until::timestamptz, updated_at = @now
WHERE org_id = @org_id AND id = @id;

-- InsertThreadReply queues a Thread reply, due at @due: pending, or dropped while its Destination is Broken.
-- name: InsertThreadReply :exec
INSERT INTO thread_replies (org_id, delivery_id, alert_group_id, destination_id, event, event_seqs, loudness,
                            mentions, fingerprints, state, next_attempt_at, created_at, page_id, paged_user_ids,
                            page_source, event_data)
VALUES (@org_id, @delivery_id, @alert_group_id, @destination_id, @event, @event_seqs::bigint[], @loudness,
        @mentions::text[], @fingerprints::text[], @state::text, @due, @now, sqlc.narg('page_id'),
        sqlc.narg('paged_user_ids')::bigint[], sqlc.narg('page_source'), sqlc.narg('event_data')::jsonb);

-- CollectAlerts adds new Alerts to the open batch of a delivery, due when its Thread batching window closes, creating
-- the batch when there is none; inserted tells a new batch. A batch takes the loudness and Mentions of the loudest
-- event it carries, and keeps its due time.
-- name: CollectAlerts :one
INSERT INTO thread_replies (org_id, delivery_id, alert_group_id, destination_id, event, event_seqs, loudness,
                            mentions, fingerprints, state, next_attempt_at, created_at, event_data)
VALUES (@org_id, @delivery_id, @alert_group_id, @destination_id, 'alerts_added', @event_seqs::bigint[], @loudness,
        @mentions::text[], @fingerprints::text[], 'collecting', @due, @now, sqlc.narg('event_data')::jsonb)
ON CONFLICT (delivery_id) WHERE state = 'collecting'
DO UPDATE SET event_seqs   = thread_replies.event_seqs || excluded.event_seqs,
              event_data   = CASE WHEN excluded.event_data IS NULL THEN thread_replies.event_data
                                  ELSE coalesce(thread_replies.event_data, '{}'::jsonb) || excluded.event_data END,
              fingerprints = ARRAY(SELECT u.f
                                   FROM unnest(thread_replies.fingerprints || excluded.fingerprints)
                                        WITH ORDINALITY AS u(f, n)
                                   GROUP BY u.f
                                   ORDER BY min(u.n)),
              mentions     = CASE
                                 WHEN excluded.loudness = thread_replies.loudness
                                     THEN ARRAY(SELECT DISTINCT m FROM unnest(thread_replies.mentions || excluded.mentions) AS m ORDER BY m)
                                 WHEN excluded.loudness = 'loud' THEN excluded.mentions
                                 ELSE thread_replies.mentions
                             END,
              loudness     = CASE WHEN excluded.loudness = 'loud' THEN 'loud' ELSE thread_replies.loudness END
RETURNING (xmax = 0)::boolean AS inserted;

-- NotifyDelivery wakes the delivery workers of every replica once the transaction commits.
-- name: NotifyDelivery :exec
SELECT pg_notify(@channel::text, '');

-- ClaimDueDeliveries leases the due pending deliveries of healthy Destinations whose lease is free or ran out, of one
-- rank: Urgent or not (@urgent), and configuration only or not (@configuration_only, which a change of configuration
-- alone sets, SetDesired). Within the rank, the earliest first, then the one delivered longest ago, so that deliveries
-- waiting for the same token take turns; another claimer skips the rows this one locked. The worker's round claims the
-- Urgent deliveries that are not configuration only, then the Urgent configuration edits, the first due by the start of
-- each of its drains and the second by the start of the round; then, due by the start and each until a claim comes back
-- short, the other deliveries that are not configuration only, the Thread replies and the head events of outgoing
-- webhooks, and last the other configuration edits, with one batch each of those three, due now, between two of their
-- batches; after every later batch that claimed a row it claims the two Urgent ranks again, the second due by then, and
-- one batch of the first due now after each drain of it and at the end of a visit, after a last batch of the second
-- that claimed a row or a full batch due now (Round). So a re-render of every open Root message never delays a
-- Publication, an edit of a Root message that an Alert or a Command made, or a Thread reply of its urgency or below,
-- and the Root messages of Urgent Alert Groups wait behind work that is not Urgent for at most one claimed batch of it;
-- Thread replies and webhook events, Urgent or not, come after the Root-message work of both. @skip_destinations and
-- the Destinations of @skip_connections are those behind a limiter that refused a take (Round): for the claims of the
-- work that is not Urgent, every limiter that refused in the round or whose refused token's time plus TokenMargin is
-- still to come when the round starts; for the Urgent claims, those whose refused token is not due yet, and, for those
-- bounded by the start of a drain or a visit, also those refused during the current visit of the Urgent ranks and, for
-- the Urgent configuration edits, those that refused an Urgent delivery that is not configuration only, until its
-- token's time plus TokenMargin. Their rows are left untouched, so a spent limiter costs a round at most one claimed
-- batch of refused takes of the work that is not Urgent, and of the Urgent work one per visit of the Urgent ranks and
-- one per batch due now that finds its token due; NULL skips none. It is a filter, not part of the index range: the
-- claim reads past the skipped rows due before the others, and with nothing else due it read every due row of its rank
-- to come back empty, 0.4 s under a custom plan and 0.9 s under a generic one for 320,000 due rows of the only
-- Connection held. So, with a skip list, the claim first looks for a healthy Destination outside the lists with a
-- pending delivery due by @due, probing each one's range of deliveries_destination_pending_idx for its first row, and
-- claims nothing without one: a Var-free condition, a one-time filter that skips the whole choice and leaves its row
-- estimates as they are. Any delivery the claim could take passes the probe, which ignores the rank, the lease, the
-- Storm and a deletion, so the probe only spares work. It costs 1.4 to 2.4 µs for each healthy Destination outside
-- the lists that it probes before it finds due work, 2 buffers each and 3 behind the index of 400,000 pending
-- deliveries: 1.5 to 2.5 ms more per claim for 1,000 to 1,251 idle Destinations, and a round makes several such
-- claims, one per rank and batch, while a limiter holds. The ORDER BY of the probe keeps it on that index: a LIMIT 1
-- alone lets a plan that expects every row to match take any index, and with every delivery on one Destination it
-- read each of them for each idle Destination it probed. A claim of one rank still reads past the skipped rows when
-- the Destinations outside the lists have due work of other ranks only. Within one replica no row takes a token that
-- a refused row of an earlier rank waits for; within a rank the order is by due time, and a refused row is due at its
-- token's time plus TokenMargin. Configuration edits wait as long as the work before them uses up the limiter — Alert
-- Groups that keep flapping, for one — and none is dropped: an edit that waits is carried by the next change of its
-- Alert Group, which ends the mark, and a delivered edit ends it too. A claimed edit without a token is released at
-- once, due when the token is (RescheduleDelivery), so a claimed batch never holds a token or a lease against the work
-- before it. A delivery a Storm holds waits for its Storm, one a Maintenance window holds waits for its release and is
-- not in the index at all (held_by_maintenance, C-34.FR-11), and one of a deleted Destination is claimed only for its
-- final edit or, never published there, to end it (prepare): an Enqueue that read the Destination's entries before its
-- deletion committed can create one after the deletion ended the others, and a Publication claimed before it committed
-- can fail meanwhile (C-11.FR-14). The choice is a materialized CTE, run once: as a subquery in FROM, PostgreSQL may
-- plan it as the inner side of a nested loop over every delivery, run once per row. The two equalities bound a range
-- of deliveries_due_v3_idx, whose predicate NOT held_by_maintenance repeats, read in next_attempt_at order; an OR of
-- ranks would be a filter over every pending
-- delivery. The skip lists are each a CASE on NULL, not a coalesce: a generic plan, which sees neither array, takes
-- `<> ALL` of an array for ten values it does not know, each kept by 1 − 1/n of a column with n distinct values, so
-- with one Connection it expected no Destination to pass, looped over every Destination through its pending
-- deliveries and sorted them all to keep a batch; it takes the CASE for half the rows and reads deliveries_due_v3_idx
-- in order, while a custom plan folds it to true or to the `<> ALL` of its array, estimated as before.
-- The update finds the chosen rows by their primary key, as one array of ids the choice yields once: joined to the
-- CTE, a plan that expects many chosen rows, as a generic plan does, which cannot know @lim and expects a tenth of the
-- due rows, may hash the choice against a sequential scan of the whole table. The rows come back in no particular
-- order, not that of the choice; the worker sorts them. The claims of ClaimDueReplies, ClaimDueWebhookEvents and
-- ClaimBrokenProbes here, of ClaimDueTimers (internal/timers), ClaimDueCalls and ClaimGatewayProbes
-- (internal/gateways), ClaimOpenGroupUpdate (internal/groups) and ClaimIntegrations (internal/ingest) copy this shape,
-- without the ranks, which only Root messages have; a fix of it applies to them too. Only ClaimDueReplies and
-- ClaimDueWebhookEvents have skip lists, and so a gate of their own. The health of a Destination is a filter too, and
-- the due work of a Broken Destination stays at the front of its rank's range while it is Broken, so the claim reads
-- past it row by row: 80 ms and 112,000 buffers per claim of the work that is neither Urgent nor configuration only
-- behind 37,000 such rows. The worker claims a rank whose front is Broken (BrokenFronts) with
-- ClaimDueDeliveriesPastBroken instead, which takes the same rows past them.
-- name: ClaimDueDeliveries :many
WITH due AS MATERIALIZED (
    SELECT x.id
    FROM deliveries x
    JOIN destinations ds ON ds.org_id = x.org_id AND ds.id = x.destination_id
    WHERE x.org_id = @org_id AND x.state = 'pending' AND NOT x.held_by_maintenance
      AND x.next_attempt_at <= @due::timestamptz
      AND (x.lease_until IS NULL OR x.lease_until <= @now::timestamptz) AND ds.health = 'healthy'
      AND x.held_by_storm_id IS NULL
      AND (ds.deleted_at IS NULL OR x.desired_retire OR x.published_at IS NULL)
      AND x.urgent = @urgent::boolean AND x.configuration_only = @configuration_only::boolean
      AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
               ELSE x.destination_id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
      AND (ds.connection_id IS NULL
           OR CASE WHEN sqlc.narg('skip_connections')::bigint[] IS NULL THEN true
                   ELSE ds.connection_id <> ALL (sqlc.narg('skip_connections')::bigint[]) END)
      AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL
                    AND sqlc.narg('skip_connections')::bigint[] IS NULL THEN true
               ELSE EXISTS (SELECT 1
                            FROM destinations h
                            CROSS JOIN LATERAL (SELECT 1
                                                FROM deliveries y
                                                WHERE y.org_id = h.org_id AND y.destination_id = h.id
                                                  AND y.state = 'pending' AND y.next_attempt_at <= @due::timestamptz
                                                ORDER BY y.next_attempt_at
                                                LIMIT 1) w
                            WHERE h.org_id = @org_id AND h.health = 'healthy'
                              AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
                                       ELSE h.id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
                              AND (h.connection_id IS NULL
                                   OR CASE WHEN sqlc.narg('skip_connections')::bigint[] IS NULL THEN true
                                           ELSE h.connection_id <> ALL (sqlc.narg('skip_connections')::bigint[])
                                      END)) END
    ORDER BY x.next_attempt_at, x.last_delivered_at NULLS FIRST, x.id
    LIMIT @lim
    FOR UPDATE OF x SKIP LOCKED
)
UPDATE deliveries d
SET lease_owner = @owner::text, lease_until = @lease_until::timestamptz
WHERE d.org_id = @org_id AND d.id = ANY (ARRAY(SELECT due.id FROM due))
RETURNING d.id, d.next_attempt_at, d.last_delivered_at;

-- BrokenFronts says, for each rank of ClaimDueDeliveries, whether its front is Broken: whether the first 32 pending
-- deliveries of the rank due by @due that no Maintenance window holds, in the range of deliveries_due_v3_idx, all
-- belong to Broken Destinations. The health of a Destination is a filter of the
-- claim, not part of its range, and the due work of a Broken Destination stopped moving when it broke, so it sits at
-- the front of the range while the healthy work keeps coming due behind it, and every claim of the rank reads past it
-- row by row (ClaimDueDeliveries). The worker reads this once per round, with @due the start of the round, after the
-- round's probes, so that a recovery is seen first, and claims a rank whose front is Broken with
-- ClaimDueDeliveriesPastBroken, which starts past the run; both claim the same rows, so a front that turns Broken or
-- healthy during the round costs speed only. Per rank it reads the first row of the range, and the first 32 only when
-- that one is a Broken Destination's: the second subquery runs only when the first is true, and each looks up the
-- health of a row's Destination by its primary key, row by row, so that the LIMIT bounds what it reads; joined to
-- destinations, the 32 rows were read once per Destination of a test. 32 rows and not the first alone, because the
-- start of the bounded claim costs a probe of every healthy Destination: with the work of Broken Destinations among the
-- healthy work, a first row of a Broken Destination cost the claim 252 probes for a run of a row or two. A count over a
-- LIMIT of 32 rather than a skip to the 32nd row, which query.sql never uses. Only the health counts: a row of a healthy
-- Destination that a Storm holds or that is leased ends the run, as it would end the range that the bounded claim
-- skips, whose start ignores both; the skip lists, which change during the round, do not count either. On 1,000,000
-- deliveries it reads 8 to 243 buffers in 0.1 to 0.7 ms and plans in 0.4 to 0.8 ms; plan_cache_mode auto keeps its
-- custom plans where the first row of a rank is a Broken Destination's, 0.8 to 1 ms a call, and goes generic
-- otherwise, 0.3 to 0.7 ms. A claim of ClaimDueDeliveries takes 1.6 to 2.2 ms under auto, and a round makes several.
-- name: BrokenFronts :many
SELECT r.urgent::boolean AS urgent, r.configuration_only::boolean AS configuration_only,
       coalesce((SELECT (SELECT f.health = 'broken'
                         FROM destinations f
                         WHERE f.org_id = @org_id AND f.id = z.destination_id)
                 FROM deliveries z
                 WHERE z.org_id = @org_id AND z.state = 'pending' AND NOT z.held_by_maintenance
                   AND z.urgent = r.urgent AND z.configuration_only = r.configuration_only
                   AND z.next_attempt_at <= @due::timestamptz
                 ORDER BY z.next_attempt_at
                 LIMIT 1), false)
       AND (SELECT count(*) = 32 AND bool_and(n.broken)
            FROM (SELECT (SELECT f.health = 'broken'
                          FROM destinations f
                          WHERE f.org_id = @org_id AND f.id = z.destination_id) AS broken
                  FROM deliveries z
                  WHERE z.org_id = @org_id AND z.state = 'pending' AND NOT z.held_by_maintenance
                    AND z.urgent = r.urgent AND z.configuration_only = r.configuration_only
                    AND z.next_attempt_at <= @due::timestamptz
                  ORDER BY z.next_attempt_at
                  LIMIT 32) n) AS broken
FROM (VALUES (true, false), (true, true), (false, false), (false, true)) AS r (urgent, configuration_only);

-- ClaimDueDeliveriesPastBroken is ClaimDueDeliveries for a rank whose front is Broken (BrokenFronts): it claims the same
-- rows in the same order, but its choice starts at the earliest pending delivery due by @due of the healthy
-- Destinations outside the skip lists, which no row the claim can take precedes, instead of at the front of the range.
-- The start comes from a probe of each such Destination's range of deliveries_destination_pending_idx for its first
-- row, as the gate of the skip lists in ClaimDueDeliveries does, which it replaces: without such a Destination the
-- start is NULL and the claim takes nothing, reading no row of the range. It ignores the rank, the lease, the Storm and
-- a deletion, so it may start early, never late. Past 37,000 due deliveries of 28 Broken Destinations of 280, due six
-- hours before the healthy work, it takes 2.9 to 5.4 ms and 1,600 buffers, against 78 to 94 ms and 112,000 for
-- ClaimDueDeliveries; past 2,700, 1.9 to 3.5 ms and 1,200 buffers against 7 to 9 ms and 8,600. Without a run at the
-- front it pays the probes of the 252 healthy Destinations for nothing, 3 to 5 ms and 1,400 to 1,650 buffers where
-- ClaimDueDeliveries takes 1 to 2 ms and 400 to 650, and as a second choice within ClaimDueDeliveries it made every claim
-- plan for 1.3 ms longer, so the worker takes it only for a Broken front. Apart, it plans in 0.7 to 1.3 ms, as
-- ClaimDueDeliveries does, and plan_cache_mode auto gives it generic plans after five calls. The start, unknown to the
-- planner, is a row comparison, (next_attempt_at, id) >= (start, 0), which bounds the same range of
-- deliveries_due_v3_idx: as `next_attempt_at >= start` beside `<= @due` it made a range the planner expects a
-- two-hundredth of the rank's due rows in, so with a few thousand due rows it read them all and sorted them, 3,322 rows
-- past a run of 40; past the row comparison it expects a third of them. A custom plan of a rank that the planner
-- expects few rows of may still sort the healthy due rows past the start: 6 ms and 3,144 buffers for 2,143
-- configuration edits behind 286 of Broken Destinations, where ClaimDueDeliveries takes 2.2 ms; the generic plan reads
-- them in order, 1.8 to 2.8 ms, and 2.2 to 2.4 ms a call under auto against 2.6.
-- name: ClaimDueDeliveriesPastBroken :many
WITH due AS MATERIALIZED (
    SELECT x.id
    FROM deliveries x
    JOIN destinations ds ON ds.org_id = x.org_id AND ds.id = x.destination_id
    WHERE x.org_id = @org_id AND x.state = 'pending' AND NOT x.held_by_maintenance
      AND x.next_attempt_at <= @due::timestamptz
      AND (x.lease_until IS NULL OR x.lease_until <= @now::timestamptz) AND ds.health = 'healthy'
      AND x.held_by_storm_id IS NULL
      AND (ds.deleted_at IS NULL OR x.desired_retire OR x.published_at IS NULL)
      AND x.urgent = @urgent::boolean AND x.configuration_only = @configuration_only::boolean
      AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
               ELSE x.destination_id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
      AND (ds.connection_id IS NULL
           OR CASE WHEN sqlc.narg('skip_connections')::bigint[] IS NULL THEN true
                   ELSE ds.connection_id <> ALL (sqlc.narg('skip_connections')::bigint[]) END)
      AND (x.next_attempt_at, x.id) >= ((SELECT min(w.at)
                                         FROM destinations h
                                         CROSS JOIN LATERAL (SELECT y.next_attempt_at AS at
                                                             FROM deliveries y
                                                             WHERE y.org_id = h.org_id AND y.destination_id = h.id
                                                               AND y.state = 'pending'
                                                               AND y.next_attempt_at <= @due::timestamptz
                                                             ORDER BY y.next_attempt_at
                                                             LIMIT 1) w
                                         WHERE h.org_id = @org_id AND h.health = 'healthy'
                                           AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
                                                    ELSE h.id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
                                           AND (h.connection_id IS NULL
                                                OR CASE WHEN sqlc.narg('skip_connections')::bigint[] IS NULL THEN true
                                                        ELSE h.connection_id
                                                             <> ALL (sqlc.narg('skip_connections')::bigint[])
                                                   END)), 0)
    ORDER BY x.next_attempt_at, x.last_delivered_at NULLS FIRST, x.id
    LIMIT @lim
    FOR UPDATE OF x SKIP LOCKED
)
UPDATE deliveries d
SET lease_owner = @owner::text, lease_until = @lease_until::timestamptz
WHERE d.org_id = @org_id AND d.id = ANY (ARRAY(SELECT due.id FROM due))
RETURNING d.id, d.next_attempt_at, d.last_delivered_at;

-- GetLeasedDelivery reads, and locks, a delivery whose lease this replica still holds at the real time now: its latest
-- Desired state, whether its next call is the final edit, its actual message — published or not, and for an outgoing
-- webhook in the template mode the values extracted from its responses — its notes, its Destination with its health
-- and, for Telegram, its channel and discussion group, and its Alert Group, or its Storm for a Storm summary, whose
-- Alert Group fields are empty, with whether the Alert Group still waits for its first Publication to be marked
-- (C-17.FR-1), whether it is attached (C-37.FR-7) and whether a Maintenance window keeps it back (C-34.FR-11) —
-- read from the Alert Group without a lock,
-- so possibly from before a change that committed while this waited for the delivery's lock — and whether one holds
-- the delivery (held_by_maintenance), read as locked. A bridge's Root message also brings its
-- Thread anchor, the status it shows, whether it is past its edit window and the start of a republication past it
-- (C-22.FR-9), and every delivery its rank (urgent, configuration_only), which the memo of refused limiters records
-- (Round). No row when the lease ran out or went to another replica. A delivery first published at the release of a
-- Maintenance window brings its mark (C-34.FR-18): published_after_maintenance_at, the end of the window it names,
-- '-infinity' for a mark without a time, read into a pgtype.Timestamptz with its infinity modifier.
-- name: GetLeasedDelivery :one
SELECT d.id, coalesce(d.alert_group_id, 0)::bigint AS alert_group_id, d.storm_id, d.desired_version,
       d.desired_payload, d.desired_hash, d.desired_received_at, d.desired_retire, d.publication_loud, d.late_note,
       d.republished_after_delete, d.actual_hash, d.message_id, d.message_url, d.publication_started_at, d.attempts,
       d.published_at, d.publications, d.response_values, d.thread_opened, d.actual_button_key_id, d.thread_anchor_id,
       d.actual_status, d.past_edit_window, d.republication_started_at, d.urgent, d.configuration_only,
       d.published_by_configuration, d.held_by_maintenance, d.published_after_maintenance_at,
       ds.id AS destination_id,
       ds.public_id AS destination_public_id, ds.name AS destination_name,
       ds.type AS destination_type, ds.connection_id, ds.health AS destination_health, ds.telegram_channel_chat_id,
       ds.telegram_discussion_chat_id, (ds.deleted_at IS NOT NULL)::boolean AS destination_deleted,
       (ds.type = 'telegram' AND d.message_id IS NOT NULL AND NOT telegram_chat_matches(d.telegram_channel_chat_id, ds.telegram_channel_chat_id,
                              ds.version = 1, d.message_url, d.message_id))::boolean AS wrong_telegram_channel,
       coalesce(g.public_id, '')::text AS alert_group_public_id, coalesce(g.number, 0)::bigint AS number,
       coalesce(g.status, '')::text AS group_status, coalesce(g.created_at, d.created_at)::timestamptz AS group_created_at,
       g.resolved_at AS group_resolved_at, (g.id IS NOT NULL AND g.first_published_at IS NULL)::boolean AS group_unpublished,
       coalesce(g.kept_back, false)::boolean AS group_kept_back, g.attached_to_id
FROM deliveries d
JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
LEFT JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
WHERE d.org_id = @org_id AND d.id = @id AND d.lease_owner = @owner::text AND d.lease_until > @now::timestamptz
FOR NO KEY UPDATE OF d;

-- GetPublicationState checks the lease, the loudness, the effective late note and whether to stop a new message.
-- Apply the same condition as publicationNotes, including on old rows with a stale late_note after Reopen. Read the
-- Alert Group itself: a template-mode request need not change at all on Attach (C-15.FR-3, C-37.FR-7).
-- name: GetPublicationState :one
SELECT g.attached_to_id, (g.kept_back OR d.held_by_maintenance)::boolean AS kept_back, d.publication_loud,
       (d.late_note AND g.status = 'resolved' AND g.resolved_at IS NOT NULL)::boolean AS late_note
FROM deliveries d
JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
WHERE d.org_id = @org_id AND d.id = @id AND d.lease_owner = @owner::text AND d.lease_until > @now::timestamptz;

-- RenewDeliveryLease extends the lease of a delivery this replica holds before its call, so that the call is made
-- under a whole lease.
-- name: RenewDeliveryLease :exec
UPDATE deliveries
SET lease_until = @lease_until::timestamptz
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text;

-- RenewHeldDeliveryLease renews, when the call of a prepared delivery gets its turn late in a round (Round), the lease
-- this replica still holds at the real time @now, so that the call is made under a lease that outlasts it; no row when
-- the lease ran out meanwhile, as another replica may have claimed the delivery, and the call is then not made.
-- name: RenewHeldDeliveryLease :execrows
UPDATE deliveries
SET lease_until = @lease_until::timestamptz
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text AND lease_until > @now::timestamptz;

-- MarkDelivered records that the actual message already shows the desired version, or that a bridge's Root message
-- past its edit window takes no edit for it (@past_edit_window, C-22.FR-9): nothing to call. A delivered row starts
-- the Transient budget afresh, as a delivered call does: the failures of an edit that is no longer due are not those of
-- the next call.
-- name: MarkDelivered :exec
UPDATE deliveries
SET state = 'delivered', desired_received_at = NULL, past_edit_window = past_edit_window OR @past_edit_window::boolean,
    attempts = 0, first_failed_at = NULL, last_error_class = NULL, last_error = NULL, configuration_only = false,
    lease_owner = NULL, lease_until = NULL, updated_at = @now
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text AND desired_version = @version;

-- RescheduleDelivery releases a delivery that waits for its limiter tokens until @at, without failing it.
-- name: RescheduleDelivery :exec
UPDATE deliveries
SET next_attempt_at = @at, lease_owner = NULL, lease_until = NULL, updated_at = @now
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text;

-- TryShareUpdateLock tries to take, until the transaction ends, the update lock of a Telegram Connection shared,
-- without waiting (connections' LockUpdates, class db.TelegramUpdateLockClass, keyed by hashint8 of its id): false
-- while an update of the Connection is being handled, such as a press that has not been answered yet. The worker
-- tries it after reading the Desired state of an edit of a Telegram Root message, so that the edit a press's Command
-- caused never goes out before the press's answer (C-14.FR-5, AC-18), and reschedules the edit instead of waiting.
-- name: TryShareUpdateLock :one
SELECT pg_try_advisory_xact_lock_shared(@lock_class::int, hashint8(@connection_id::bigint))::boolean AS free;

-- StartPublication records, before the call, that a Publication started; a retry after it publishes again. With @keep,
-- for an adapter whose messenger keeps idempotency keys (C-22.FR-6), the start of an earlier attempt of the same
-- Publication is kept: it dates a Publication the messenger replays, and its retry records a possible duplicate only
-- when the answer is not replayed.
-- On its first turn (@waiting), start only if the release mark still agrees with preparation. A window
-- may have both started and ended in the meantime. The release must still recognize a Publication that has not
-- started and set its mark and loudness (C-34.FR-18). Guard on the delivery row that release updates. Check
-- attachment, loudness and the late note in a separate statement after this UPDATE has acquired its lock (GetPublicationState).
-- name: StartPublication :execrows
UPDATE deliveries
SET publication_started_at = CASE
                                 WHEN @keep::boolean THEN coalesce(publication_started_at, @now::timestamptz)
                                 ELSE @now::timestamptz
                             END,
    updated_at             = @now::timestamptz
WHERE deliveries.org_id = @org_id AND deliveries.id = @id AND deliveries.lease_owner = @owner::text
  AND (NOT @waiting::boolean OR
       (lease_until > @real_now::timestamptz AND state = 'pending' AND NOT desired_retire
        AND NOT held_by_maintenance AND held_by_storm_id IS NULL
        AND published_after_maintenance_at IS NOT DISTINCT FROM sqlc.narg('published_after')::timestamptz));

-- StartRepublication records, before the call, that a republication past a bridge's edit window started (C-22.FR-6,
-- FR-9), as StartPublication does with @keep for a first Publication: the start of an earlier attempt of the same
-- republication is kept, so that it dates the republication the bridge replays, and a retry that is not replayed
-- records a possible duplicate.
-- name: StartRepublication :exec
UPDATE deliveries
SET republication_started_at = coalesce(republication_started_at, @now::timestamptz), updated_at = @now::timestamptz
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text;

-- RecordDelivered records a successful call that brought the actual message to @version: the delivery is delivered
-- unless the Desired state grew meanwhile, or its Destination left the Route while the call was made, in which cases it
-- stays pending and the next call carries the newest state or the final edit. The delivered version clears the receipt
-- time, so a later call never observes a Snapshot already delivered. A Publication marks the Root message published —
-- an outgoing webhook in the template mode may have no message id — and replaces the values extracted from responses
-- with those of its "create" (@response_values, none for a messenger), whose Thread "open thread" has not opened yet. A
-- row that ended while the call was in flight — withheld, retired or deleted in the messenger — stays so, with the
-- actual message recorded, unless the call was a Publication that created a message on a row that had none (raced): a
-- Storm summary is then retired with it; an Alert Group whose Destination was deleted, or that its Route reaches no
-- longer — neither among the Route's Destinations nor, with deliver_to_teams, among the Destinations of the Alert
-- Group's Teams — gets the final edit of that message (pending, desired_retire); any other row follows the rule above,
-- so that the message that now exists is kept current. The key that signed the buttons of the message sent becomes the
-- actual one (@button_key_id, none for a message without buttons). A bridge's `thread_ref` (@thread_ref) becomes the
-- Thread anchor. A Publication the messenger @replayed (C-22.FR-6) records its message, url and `thread_ref`, is dated
-- from the start of its first attempt, when the message was really posted, and stays pending without an actual version,
-- its Snapshot's receipt time kept: the replayed message shows the state of that attempt, so the next call is an edit
-- to the latest Desired state. @possible_duplicate records a possible duplicate that the outcome decided. The status
-- the message shows (@actual_status) is unknown after a replay. A Publication clears the start of a republication past
-- a bridge's edit window, which only a published Root message has: one left by the deleted Root message flow of an
-- older replica would otherwise republish the new Root message. A Publication ends the hold of a Maintenance window
-- (held_by_maintenance, C-34.FR-11) and makes the delivery due: a window that started to keep the Alert Group back
-- while its first Publication was in flight held the delivery, which had no Root message until this records one, and
-- the hold would keep its edits — the mark of the window among them — from ever being claimed. Clearing it here holds
-- whatever order the window's transaction and this record commit in; a delivery with a Root message is never held. A
-- withheld row that comes back, its Publication having raced the withholding, loses the reason it was withheld for
-- (withheld_reason, C-34.FR-17).
-- name: RecordDelivered :one
UPDATE deliveries d
SET actual_version      = CASE WHEN @replayed::boolean THEN d.actual_version ELSE @version::bigint END,
    actual_hash         = CASE WHEN @replayed::boolean THEN NULL
                               ELSE coalesce(sqlc.narg('published_profile_hash')::bytea, @hash::bytea) END,
    -- A Bridge can learn its capabilities between enqueue and the first POST.
    -- Only that Publication's unchanged Desired state shares the corrected hash.
    desired_hash        = CASE WHEN @published::boolean AND NOT @replayed::boolean AND d.publications = 0
                                   AND NOT f.ended AND NOT d.desired_retire
                                   AND d.desired_version = @version::bigint AND d.desired_hash = @hash::bytea
                                   AND sqlc.narg('published_profile_hash')::bytea IS NOT NULL
                               THEN sqlc.narg('published_profile_hash')::bytea ELSE d.desired_hash END,
    actual_status       = CASE WHEN @replayed::boolean THEN NULL ELSE sqlc.narg('actual_status')::text END,
    actual_button_key_id = sqlc.narg('button_key_id')::text,
    message_id          = coalesce(sqlc.narg('message_id')::text, d.message_id),
    telegram_channel_chat_id = coalesce(sqlc.narg('telegram_channel_chat_id')::bigint, d.telegram_channel_chat_id),
    message_url         = coalesce(sqlc.narg('message_url')::text, d.message_url),
    thread_anchor_id    = coalesce(sqlc.narg('thread_ref')::text, d.thread_anchor_id),
    -- Preserve the existing Telegram Thread on a Root edit. Only a bridge supplies thread_ref.
    telegram_thread_revision = d.telegram_thread_revision + CASE WHEN d.thread_state <> 'none' THEN 1 ELSE 0 END,
    published_at        = CASE
                              WHEN @published::boolean THEN coalesce(d.published_at,
                                  CASE WHEN @replayed::boolean THEN d.publication_started_at END, @now::timestamptz)
                              ELSE d.published_at
                          END,
    possible_duplicate  = d.possible_duplicate OR @possible_duplicate::boolean,
    publications        = d.publications + CASE WHEN @published::boolean THEN 1 ELSE 0 END,
    republication_started_at = CASE WHEN @published::boolean THEN NULL ELSE d.republication_started_at END,
    response_values     = CASE
                              WHEN @published::boolean THEN coalesce(sqlc.narg('response_values')::jsonb, '{}'::jsonb)
                              ELSE d.response_values
                          END,
    thread_opened       = d.thread_opened AND NOT @published::boolean,
    last_delivered_at   = @now::timestamptz,
    state               = CASE
                              WHEN f.ended AND NOT f.raced THEN d.state
                              WHEN f.raced AND d.storm_id IS NOT NULL THEN 'retired'
                              WHEN f.raced AND f.left_destination THEN 'pending'
                              WHEN d.desired_version = @version::bigint AND NOT d.desired_retire
                                  AND (sqlc.narg('published_profile_hash')::bytea IS NULL OR d.desired_hash = @hash::bytea)
                                  AND NOT @replayed::boolean THEN 'delivered'
                              ELSE 'pending'
                          END,
    withheld_reason     = CASE WHEN f.ended AND NOT f.raced THEN d.withheld_reason END,
    configuration_only  = d.configuration_only AND ((f.ended AND NOT f.raced) OR d.desired_version <> @version::bigint
                                                    OR d.desired_retire OR @replayed::boolean),
    desired_retire      = d.desired_retire OR (f.raced AND d.storm_id IS NULL AND f.left_destination),
    desired_received_at = CASE WHEN @replayed::boolean THEN d.desired_received_at END,
    held_by_maintenance = d.held_by_maintenance AND NOT @published::boolean,
    next_attempt_at     = CASE
                              WHEN d.held_by_maintenance AND NOT @published::boolean THEN d.next_attempt_at
                              ELSE @now::timestamptz
                          END,
    attempts            = 0,
    first_failed_at     = NULL,
    last_error_class    = NULL,
    last_error          = NULL,
    lease_owner         = NULL,
    lease_until         = NULL,
    updated_at          = @now::timestamptz
FROM (SELECT x.id,
             x.state IN ('withheld', 'retired', 'deleted_in_messenger') AS ended,
             (x.state IN ('withheld', 'retired', 'deleted_in_messenger') AND x.published_at IS NULL
              AND @published::boolean) AS raced,
             (EXISTS (SELECT 1
                      FROM destinations ds
                      WHERE ds.org_id = x.org_id AND ds.id = x.destination_id AND ds.deleted_at IS NOT NULL)
              OR (NOT EXISTS (SELECT 1
                              FROM alert_groups g
                              JOIN route_destinations rd ON rd.org_id = g.org_id AND rd.route_id = g.route_id
                              WHERE g.org_id = x.org_id AND g.id = x.alert_group_id
                                AND rd.destination_id = x.destination_id)
                  AND NOT EXISTS (SELECT 1
                                  FROM alert_groups g
                                  JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id AND r.deliver_to_teams
                                  JOIN alert_group_teams t ON t.org_id = g.org_id AND t.alert_group_id = g.id
                                  JOIN team_destinations td ON td.org_id = t.org_id AND td.team_id = t.team_id
                                  WHERE g.org_id = x.org_id AND g.id = x.alert_group_id
                                    AND td.destination_id = x.destination_id))) AS left_destination
      FROM deliveries x
      WHERE x.org_id = @org_id AND x.id = @id) AS f
WHERE d.org_id = @org_id AND d.id = f.id AND d.lease_owner = @owner::text
-- RefreshDesiredMessage can replace the profile plan without changing
-- its version or hash. Compare that plan while the outcome holds the lock.
RETURNING d.state, d.published_at, d.urgent,
          (CASE WHEN sqlc.narg('published_profile_hash')::bytea IS NOT NULL AND d.state = 'delivered'
                THEN d.desired_payload END)::jsonb AS published_profile_payload;

-- RecordRepublished records a Root message published again past its bridge's edit window (C-22.FR-9): the new
-- message, its url and its `thread_ref`, which later Thread replies go under, replace the old one, whose id joins
-- superseded_message_ids, so that presses and Text commands on it still reach the delivery, and the key that signed its
-- buttons joins superseded_button_key_ids, one element per older Root message with buttons, since they still verify
-- with it (C-20.FR-6); the Publication count grows
-- and the new message's edit window starts now — or, when the bridge @replayed it, at the start of the republication,
-- when the message was really posted (C-22.FR-6), and the start is cleared. It is delivered unless the Desired state
-- grew meanwhile, the Destination left (desired_retire) or the answer was @replayed, after which the status it shows
-- is unknown and the next call edits it; a row that ended while the call was in flight stays so.
-- @possible_duplicate records a possible duplicate that the outcome decided. No row when the lease went to another
-- replica.
-- name: RecordRepublished :execrows
UPDATE deliveries
SET superseded_message_ids   = CASE
                                   WHEN message_id IS NULL THEN superseded_message_ids
                                   ELSE array_append(superseded_message_ids, message_id)
                               END,
    superseded_button_key_ids = CASE
                                    WHEN message_id IS NULL OR actual_button_key_id IS NULL
                                        THEN superseded_button_key_ids
                                    ELSE array_append(superseded_button_key_ids, actual_button_key_id)
                                END,
    message_id               = @message_id::text,
    message_url              = sqlc.narg('message_url')::text,
    thread_anchor_id         = sqlc.narg('thread_ref')::text,
    published_at             = CASE
                                   WHEN @replayed::boolean THEN coalesce(republication_started_at, @now::timestamptz)
                                   ELSE @now::timestamptz
                               END,
    republication_started_at = NULL,
    possible_duplicate       = possible_duplicate OR @possible_duplicate::boolean,
    publications             = publications + 1,
    actual_version           = CASE WHEN @replayed::boolean THEN actual_version ELSE @version::bigint END,
    actual_hash              = CASE WHEN @replayed::boolean THEN NULL ELSE @hash::bytea END,
    actual_status            = CASE WHEN @replayed::boolean THEN NULL ELSE sqlc.narg('actual_status')::text END,
    actual_button_key_id     = sqlc.narg('button_key_id')::text,
    past_edit_window         = false,
    configuration_only       = configuration_only AND (state IN ('withheld', 'retired', 'deleted_in_messenger')
                                                       OR desired_version <> @version::bigint OR desired_retire
                                                       OR @replayed::boolean),
    last_delivered_at        = @now::timestamptz,
    state                    = CASE
                                   WHEN state IN ('withheld', 'retired', 'deleted_in_messenger') THEN state
                                   WHEN desired_version = @version::bigint AND NOT desired_retire
                                       AND NOT @replayed::boolean THEN 'delivered'
                                   ELSE 'pending'
                               END,
    desired_received_at      = CASE WHEN @replayed::boolean THEN desired_received_at END,
    next_attempt_at          = @now::timestamptz,
    attempts                 = 0,
    first_failed_at          = NULL,
    last_error_class         = NULL,
    last_error               = NULL,
    lease_owner              = NULL,
    lease_until              = NULL,
    updated_at               = @now::timestamptz
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text;

-- RecordEditWindowClosed records an edit a bridge refused only because of the Root message's age (C-22.FR-8, FR-9):
-- the Root message is past its edit window, and the delivery is due at once, so that the rule of a Root message past
-- its window decides its Desired state. The refusal is an answer, not a failure: the Transient budget starts afresh for
-- the call the rule makes. No row when the lease went to another replica.
-- name: RecordEditWindowClosed :execrows
UPDATE deliveries
SET past_edit_window = true, next_attempt_at = @now::timestamptz, attempts = 0, first_failed_at = NULL,
    last_error_class = NULL, last_error = NULL, lease_owner = NULL, lease_until = NULL, updated_at = @now::timestamptz
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text;

-- RecordDeliveryRetry records an outcome that is retried at @at: a RetryAfter or a Fatal error, which leave the
-- budget untouched, or a Transient error, which is @counted: attempts grows and the time budget starts. The messenger
-- did not take a Publication, so its start is cleared, unless @keep_started: for an adapter whose messenger keeps
-- idempotency keys, a Publication that may have reached it — started before this attempt, or a request without an
-- answer — keeps the start of its first attempt for the retry (C-22.FR-6). The start of a republication past a bridge's
-- edit window is kept by @keep_started alone (C-22.FR-9): unlike publication_started_at, it is not kept for a published
-- row, since only the attempts of a republication set it. A Publication that a Maintenance window held while it was in
-- flight stays held, due at 'infinity', until the release (C-34.FR-11). No row when the lease went to another replica.
-- Cancelling a prepared call (@cancelled) leaves the previous error for SettleResolvedPublication (C-11.FR-11).
-- name: RecordDeliveryRetry :one
UPDATE deliveries
SET next_attempt_at          = CASE WHEN held_by_maintenance THEN 'infinity'::timestamptz ELSE @at::timestamptz END,
    attempts                 = attempts + CASE WHEN @counted::boolean THEN 1 ELSE 0 END,
    first_failed_at          = CASE
                                   WHEN @counted::boolean THEN coalesce(first_failed_at, @now)
                                   ELSE first_failed_at
                               END,
    publication_started_at   = CASE
                                   WHEN published_at IS NULL AND NOT @keep_started::boolean THEN NULL
                                   ELSE publication_started_at
                               END,
    republication_started_at = CASE WHEN @keep_started::boolean THEN republication_started_at END,
    last_error_class         = CASE WHEN @cancelled::boolean THEN last_error_class ELSE sqlc.narg('error_class')::text END,
    last_error               = CASE WHEN @cancelled::boolean THEN last_error ELSE sqlc.narg('error')::text END,
    lease_owner              = NULL,
    lease_until              = NULL,
    updated_at               = @now
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text
RETURNING attempts, first_failed_at;

-- RecordNotDelivered ends a delivery as Not delivered with the error class and the masked error (C-11.FR-10); a later
-- change of its Desired state makes it pending again. A final edit that was due ends with it, and a row that ended
-- while the call was in flight stays so. No row when the lease went to another replica.
-- name: RecordNotDelivered :one
UPDATE deliveries
SET state                    = CASE
                                   WHEN state IN ('withheld', 'retired', 'deleted_in_messenger') THEN state
                                   ELSE 'not_delivered'
                               END,
    desired_retire           = false,
    attempts                 = 0,
    first_failed_at          = NULL,
    publication_started_at   = CASE WHEN published_at IS NULL THEN NULL ELSE publication_started_at END,
    republication_started_at = NULL,
    last_error_class         = @error_class::text,
    last_error               = @error::text,
    lease_owner              = NULL,
    lease_until              = NULL,
    updated_at               = @now
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text
RETURNING id;

-- MarkPossibleDuplicate records that a Publication starts again after an earlier start that was never recorded as
-- taken (C-11.FR-12).
-- name: MarkPossibleDuplicate :exec
UPDATE deliveries
SET possible_duplicate = true, updated_at = @now
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text;

-- GetLatestRepublishedAt is when the Root message of an Alert Group in a Destination was last found deleted, the time
-- the note of its republication shows; the zero time when it never was.
-- name: GetLatestRepublishedAt :one
SELECT coalesce(max(occurred_at), '0001-01-01 00:00:00+00')::timestamptz AS at
FROM delivery_events
WHERE org_id = @org_id AND alert_group_id = @alert_group_id::bigint AND destination_id = @destination_id
  AND kind = 'republished';

-- ResetForRepublish makes a delivery whose Root message was deleted in the messenger publish again, Quietly and once
-- (C-11.FR-13): the actual message and its Thread are forgotten, and its pending Thread replies wait for the new Root
-- message. A delivery republished once already, or ended, is left alone. The new Root message has an edit window of
-- its own; the older ones a republication past a window replaced stay known (superseded_message_ids).
-- name: ResetForRepublish :execrows
UPDATE deliveries
SET message_id               = NULL,
    actual_button_key_id     = NULL,
    message_url              = NULL,
    published_at             = NULL,
    response_values          = '{}',
    thread_opened            = false,
    actual_version           = NULL,
    actual_hash              = NULL,
    actual_status            = NULL,
    past_edit_window         = false,
    publication_started_at   = NULL,
    republication_started_at = NULL,
    thread_state             = 'none',
    thread_anchor_id         = NULL,
    thread_chain_last_id     = NULL,
    republished_after_delete = true,
    publication_loud         = false,
    late_note                = false,
    configuration_only       = false,
    state                    = 'pending',
    attempts                 = 0,
    first_failed_at          = NULL,
    last_error_class         = NULL,
    last_error               = NULL,
    next_attempt_at          = @now,
    lease_owner              = NULL,
    lease_until              = NULL,
    updated_at               = @now
WHERE org_id = @org_id AND id = @id AND NOT republished_after_delete
  AND state NOT IN ('withheld', 'deleted_in_messenger', 'retired');

-- MarkDeletedInMessenger leaves a delivery whose Root message was deleted in the messenger alone for good.
-- name: MarkDeletedInMessenger :execrows
UPDATE deliveries
SET state = 'deleted_in_messenger', lease_owner = NULL, lease_until = NULL, updated_at = @now
WHERE org_id = @org_id AND id = @id AND state NOT IN ('withheld', 'deleted_in_messenger', 'retired');

-- DropPendingReplies drops the Thread replies of a delivery that are still to be sent.
-- name: DropPendingReplies :exec
UPDATE thread_replies
SET state = 'dropped', lease_owner = NULL, lease_until = NULL
WHERE org_id = @org_id AND delivery_id = @delivery_id AND state IN ('collecting', 'pending');

-- DropOnAttach runs after EnsureDelivery locked the delivery. End its batching window and drop its waiting replies
-- in the transaction of Attach, before a Detach could make them eligible again (C-37.FR-7, FR-10). Earlier replies
-- of Attach and Detach still go out unless a Maintenance window keeps it back (C-34.FR-11). The worker settles
-- Pages whose last reply this drops through ListEndedPages.
-- name: DropOnAttach :exec
WITH reset AS (
    UPDATE deliveries d
    SET thread_batch_until = NULL
    WHERE d.org_id = @org_id AND d.id = @delivery_id AND d.thread_batch_until IS NOT NULL
)
UPDATE thread_replies r
SET state = 'dropped', lease_owner = NULL, lease_until = NULL
WHERE r.org_id = @org_id AND r.delivery_id = @delivery_id AND r.state IN ('collecting', 'pending')
  AND (@kept_back::boolean OR r.event NOT IN ('attached', 'detached'));

-- DropPageReplies drops the Thread replies of Pages of a delivery that are still to be sent, which wait for a Root
-- message whose Publication ended Not delivered (C-32.FR-10), and returns their Pages; the other replies keep waiting
-- for a later Publication (C-11.FR-10).
-- name: DropPageReplies :many
UPDATE thread_replies
SET state = 'dropped', lease_owner = NULL, lease_until = NULL
WHERE org_id = @org_id AND delivery_id = @delivery_id AND page_id IS NOT NULL AND state IN ('collecting', 'pending')
RETURNING page_id::bigint;

-- DropBrokenPageReplies drops at most @lim Thread replies of Pages still to be sent whose Destination is Broken, as a
-- Page reply queued while it is Broken is (PageTargets), and returns their Pages with their Alert Groups, which the
-- round settles (C-32.FR-10): a Page does not wait for the recovery. The replies that are not Pages wait for it
-- (C-11.FR-19). A reply whose lease is still running at the real time @now, its attempt in flight, and one that another
-- transaction holds are skipped; a later round drops them once their outcome is recorded. It locks no delivery and
-- waits for no row, so it closes no cycle with a transaction that locks a delivery and then its replies, nor with a
-- recovery that holds the Destination's row.
-- name: DropBrokenPageReplies :many
WITH broken AS MATERIALIZED (
    SELECT x.id
    FROM thread_replies x
    JOIN destinations ds ON ds.org_id = x.org_id AND ds.id = x.destination_id
    WHERE x.org_id = @org_id AND x.page_id IS NOT NULL AND x.state IN ('collecting', 'pending')
      AND (x.lease_until IS NULL OR x.lease_until <= @now::timestamptz) AND ds.health = 'broken'
    ORDER BY x.id
    LIMIT @lim
    FOR UPDATE OF x SKIP LOCKED
)
UPDATE thread_replies r
SET state = 'dropped', lease_owner = NULL, lease_until = NULL
FROM broken
WHERE r.org_id = @org_id AND r.id = broken.id
RETURNING r.page_id::bigint AS page_id, r.alert_group_id;

-- SettleResolvedPublication decides the first Publication of a resolved Alert Group that is still pending (C-11.FR-11,
-- FR-19): withheld while its Destination is Broken, so that nothing waits for it; Quiet with the late note when it
-- waited for a RetryAfter or Transient retries; unchanged otherwise, also when no error was ever recorded
-- (last_error_class is null, which coalesce turns into false rather than a null late_note). Storm summaries and the
-- deliveries a Storm or a Maintenance window holds are not touched: the release decides those (C-34.FR-17). A lease
-- stays: the record of a call in flight, such as a probe's, then follows the rule of RecordDelivered for a row that
-- ended meanwhile.
-- name: SettleResolvedPublication :exec
UPDATE deliveries d
SET state            = CASE WHEN ds.health = 'broken' THEN 'withheld' ELSE d.state END,
    late_note        = d.late_note
                       OR coalesce(ds.health = 'healthy' AND d.last_error_class IN ('retry_after', 'transient'), false),
    publication_loud = CASE
                           WHEN ds.health = 'healthy' AND d.last_error_class IN ('retry_after', 'transient') THEN false
                           ELSE d.publication_loud
                       END,
    updated_at       = @now
FROM destinations ds
WHERE d.org_id = @org_id AND d.id = @id AND ds.org_id = @org_id AND ds.id = d.destination_id
  AND d.state = 'pending' AND d.published_at IS NULL AND d.held_by_storm_id IS NULL AND NOT d.held_by_maintenance
  AND d.storm_id IS NULL;

-- EnsureBuckets creates the limiter buckets of a Destination and of its Connection, full, on first use.
-- name: EnsureBuckets :exec
INSERT INTO rate_limit_buckets (subject_kind, subject_id, org_id, tokens, refilled_at)
SELECT s.kind, s.id, @org_id, s.cap, @now
FROM (SELECT 'destination'::text AS kind, d.id, d.limiter_limit::float8 AS cap
      FROM destinations d
      WHERE d.org_id = @org_id AND d.id = sqlc.narg('destination_id')::bigint
      UNION ALL
      SELECT 'connection'::text, c.id, c.limiter_limit::float8
      FROM connections c
      WHERE c.org_id = @org_id AND c.id = sqlc.narg('connection_id')::bigint) AS s
ON CONFLICT (subject_kind, subject_id) DO NOTHING;

-- TakeTokens takes one token from each bucket of a Destination and its Connection, or from none: each bucket refills
-- at limit / per_seconds up to limit since refilled_at, which may lie in the future after a RetryAfter. It locks the
-- buckets in one order, so that two takers never wait for each other. taken says whether the tokens were taken; due is
-- when every bucket that has none will hold one, destination_due and connection_due when the Destination's and the
-- Connection's will, each the zero time when that bucket has a token or there is none.
-- name: TakeTokens :one
WITH clock AS (
    SELECT @now::timestamptz AS now
), want AS (
    SELECT 'destination'::text AS kind, d.id, d.limiter_limit::float8 AS cap,
           d.limiter_limit::float8 / d.limiter_per_seconds::float8 AS rate
    FROM destinations d
    WHERE d.org_id = @org_id AND d.id = sqlc.narg('destination_id')::bigint
    UNION ALL
    SELECT 'connection'::text, c.id, c.limiter_limit::float8, c.limiter_limit::float8 / c.limiter_per_seconds::float8
    FROM connections c
    WHERE c.org_id = @org_id AND c.id = sqlc.narg('connection_id')::bigint
), cur AS (
    SELECT b.subject_kind, b.subject_id, w.rate,
           least(w.cap, b.tokens + extract(epoch FROM (k.now - b.refilled_at))::float8 * w.rate) AS avail
    FROM rate_limit_buckets b
    JOIN want w ON w.kind = b.subject_kind AND w.id = b.subject_id
    CROSS JOIN clock k
    WHERE b.org_id = @org_id
    ORDER BY b.subject_kind DESC, b.subject_id
    FOR UPDATE OF b
), verdict AS (
    SELECT count(*) = (SELECT count(*) FROM want) AND coalesce(bool_and(avail >= 1), false) AS ok
    FROM cur
), took AS (
    UPDATE rate_limit_buckets b
    SET tokens = c.avail - 1, refilled_at = k.now
    FROM cur c, verdict v, clock k
    WHERE b.org_id = @org_id AND b.subject_kind = c.subject_kind AND b.subject_id = c.subject_id AND v.ok
    RETURNING b.subject_id
)
SELECT v.ok::boolean AS taken,
       coalesce((SELECT max(k.now + ((1 - c.avail) / c.rate) * interval '1 second')
                 FROM cur c
                 CROSS JOIN clock k
                 WHERE NOT v.ok AND c.avail < 1),
                '0001-01-01 00:00:00+00')::timestamptz AS due,
       coalesce((SELECT k.now + ((1 - c.avail) / c.rate) * interval '1 second'
                 FROM cur c
                 CROSS JOIN clock k
                 WHERE NOT v.ok AND c.avail < 1 AND c.subject_kind = 'destination'),
                '0001-01-01 00:00:00+00')::timestamptz AS destination_due,
       coalesce((SELECT k.now + ((1 - c.avail) / c.rate) * interval '1 second'
                 FROM cur c
                 CROSS JOIN clock k
                 WHERE NOT v.ok AND c.avail < 1 AND c.subject_kind = 'connection'),
                '0001-01-01 00:00:00+00')::timestamptz AS connection_due
FROM verdict v;

-- LimiterDues reads, without locking, when the bucket of each Destination of @destination_ids and each Connection of
-- @connection_ids holds a token at @now, by the current limits and with the refill of TakeTokens: @now itself when it
-- holds one already. A subject without a bucket has no row. The worker reads the limiters its memo carries into a
-- round, so that a limit raised since the refusal shortens the wait of the Urgent claims (Round).
-- name: LimiterDues :many
WITH clock AS (
    SELECT @now::timestamptz AS now
), want AS (
    SELECT 'destination'::text AS kind, d.id, d.limiter_limit::float8 AS cap,
           d.limiter_limit::float8 / d.limiter_per_seconds::float8 AS rate
    FROM destinations d
    WHERE d.org_id = @org_id AND d.id = ANY (@destination_ids::bigint[])
    UNION ALL
    SELECT 'connection'::text, c.id, c.limiter_limit::float8, c.limiter_limit::float8 / c.limiter_per_seconds::float8
    FROM connections c
    WHERE c.org_id = @org_id AND c.id = ANY (@connection_ids::bigint[])
)
SELECT w.kind, w.id,
       (k.now + greatest(0, 1 - least(w.cap, b.tokens + extract(epoch FROM (k.now - b.refilled_at))::float8 * w.rate))
                / w.rate * interval '1 second')::timestamptz AS due
FROM want w
JOIN rate_limit_buckets b ON b.org_id = @org_id AND b.subject_kind = w.kind AND b.subject_id = w.id
CROSS JOIN clock k;

-- A token may have been reserved before another replica recorded a 429.
-- Read the absolute deadline at the call's turn without taking another token.
-- name: NativeConnectionHold :one
SELECT coalesce(max(refilled_at), '0001-01-01 00:00:00+00')::timestamptz AS held_until
FROM rate_limit_buckets
WHERE org_id = @org_id AND subject_kind = 'connection' AND subject_id = @connection_id AND tokens = 1;

-- HoldBucket empties a bucket until @until after a RetryAfter: no token before then, and one token at that time; a
-- longer hold already in place stays.
-- name: HoldBucket :exec
UPDATE rate_limit_buckets
SET tokens = 1, refilled_at = @until
WHERE org_id = @org_id AND subject_kind = @subject_kind AND subject_id = @subject_id AND refilled_at < @until;

-- ClaimDueReplies leases the due Thread replies whose delivery has a Root message, of healthy Destinations, one
-- delivery's replies in id order: a reply waits while an earlier one of its delivery is pending. A collecting batch
-- that comes due closes: it becomes pending, and new Alerts start the next batch. The worker's round claims them, due
-- by its start, after the Urgent deliveries, after the other deliveries that are not configuration only and before the
-- webhook events and the other configuration edits, with one batch due now between two batches of those, and skips the
-- Destinations of @skip_destinations and of the Connections of @skip_connections as ClaimDueDeliveries does
-- (ClaimDueDeliveries, Round). The choice is a materialized CTE, run once, as in ClaimDueDeliveries: planned as the
-- inner side of a nested loop over every reply, it ran once per row and took seconds once replies had piled up. The
-- skip lists are CASEs on NULL, as there. With a skip list the claim first looks for a healthy Destination outside the
-- lists and claims nothing without one, a one-time filter as in ClaimDueDeliveries: when the lists cover every healthy
-- Destination, the only Connection held for one, it read every due reply to come back empty, 0.1 s for 106,600 of
-- them, and now reads none. No index finds the replies of one Destination, so it looks for no due reply there, and a
-- Destination outside the lists with no due reply still lets the claim read past the skipped ones. Each reply comes
-- back with its delivery, whose attempt in flight the worker waits for before it prepares the reply (Round).
-- A Bridge Attach or Detach can replace an already published Root message (C-37.FR-10, C-22.FR-9).
-- Wait across replicas and retries while a replacement is possible (prepare, shownStatus and ruleOf).
-- An edit in flight, even one of configuration, may have changed the message although the stored
-- hash and status still match a later change. With no lease or started republication, a final edit,
-- matching hash or known unchanged status cannot replace the Root message. A line has no known status.
-- Keep this check in NextDeliveryWork, both paths of NextLeasedWork and RenewHeldReplyLease too.
-- This round can claim behind its own active delivery to keep the reply ahead of configuration
-- edits. It waits for that delivery and checks its result before taking a token (prepareReply).
-- A direct message edit and a Thread reply compete on due time in the same
-- batch. Lock up to a batch of each, then lease only the first @lim of both.
-- name: ClaimDueReplies :many
WITH replies AS MATERIALIZED (
    SELECT x.id, x.next_attempt_at, ds.connection_id
    FROM thread_replies x
    JOIN deliveries d ON d.org_id = x.org_id AND d.id = x.delivery_id
    JOIN destinations ds ON ds.org_id = x.org_id AND ds.id = x.destination_id
    WHERE x.org_id = @org_id AND x.state IN ('collecting', 'pending') AND x.next_attempt_at <= @due::timestamptz
      AND (x.lease_until IS NULL OR x.lease_until <= @now::timestamptz) AND d.published_at IS NOT NULL
      AND CASE WHEN ds.type = 'bridge' AND d.state = 'pending' AND x.event IN ('attached', 'detached')
               THEN (d.lease_owner = @owner::text AND d.id = ANY(@active_deliveries::bigint[]))
                    OR (d.republication_started_at IS NULL AND d.lease_until IS NULL
                        AND (d.desired_retire OR d.actual_hash = d.desired_hash
                             OR (d.actual_status = d.desired_payload->>'colour'
                                 AND NOT (d.desired_payload @> '{"attached":true}'))))
               ELSE true END
      AND ds.health = 'healthy'
      AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
               ELSE x.destination_id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
      AND (ds.connection_id IS NULL
           OR CASE WHEN sqlc.narg('skip_connections')::bigint[] IS NULL THEN true
                   ELSE ds.connection_id <> ALL (sqlc.narg('skip_connections')::bigint[]) END)
      AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL
                    AND sqlc.narg('skip_connections')::bigint[] IS NULL THEN true
               ELSE EXISTS (SELECT 1
                            FROM destinations h
                            WHERE h.org_id = @org_id AND h.health = 'healthy'
                              AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
                                       ELSE h.id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
                              AND (h.connection_id IS NULL
                                   OR CASE WHEN sqlc.narg('skip_connections')::bigint[] IS NULL THEN true
                                           ELSE h.connection_id <> ALL (sqlc.narg('skip_connections')::bigint[])
                                      END)) END
      -- Recheck replies after this Connection's earliest edit once its
      -- turn has ended. A reply at the same time wins the tie.
      AND CASE WHEN sqlc.narg('stop_connections')::bigint[] IS NULL THEN true
               ELSE NOT EXISTS (
                 SELECT 1 FROM (
                   SELECT unnest(sqlc.narg('stop_connections')::bigint[]) AS connection_id,
                          unnest(@stop_at::timestamptz[]) AS through
                 ) stop WHERE stop.connection_id = ds.connection_id AND x.next_attempt_at > stop.through
               ) END
      AND NOT EXISTS (SELECT 1
                      FROM thread_replies p
                      WHERE p.org_id = x.org_id AND p.delivery_id = x.delivery_id AND p.state = 'pending'
                        AND p.id < x.id)
    ORDER BY x.next_attempt_at, x.id
    LIMIT @lim
    FOR UPDATE OF x SKIP LOCKED
), due AS MATERIALIZED (
    SELECT id, next_attempt_at, connection_id, false AS edit FROM replies
    UNION ALL
    SELECT 0::bigint, unnest(@edit_times::timestamptz[]), NULL::bigint, true AS edit
    ORDER BY next_attempt_at, edit, id
    LIMIT @lim
), chosen AS MATERIALIZED (
    -- Keep one turn on a line with an edit due. Count before shortening
    -- the batch so a later edit cannot take a place ahead of these replies.
    SELECT id, connection_id, row_number() OVER (PARTITION BY connection_id ORDER BY next_attempt_at, id) AS position
    FROM due WHERE NOT edit
)
UPDATE thread_replies r
SET lease_owner = @owner::text, lease_until = @lease_until::timestamptz, state = 'pending'
WHERE r.org_id = @org_id AND r.id = ANY (ARRAY(
    SELECT c.id FROM chosen c WHERE c.position = 1 OR c.connection_id IS NULL
        OR sqlc.narg('stop_connections')::bigint[] IS NULL
        OR c.connection_id <> ALL (sqlc.narg('stop_connections')::bigint[])
))
RETURNING r.id, r.next_attempt_at, r.delivery_id,
          coalesce((SELECT c.connection_id FROM chosen c WHERE c.id = r.id), 0)::bigint AS connection_id,
          (SELECT count(*) FROM chosen) AS chosen_count;

-- Only the first edit on a Connection can take its turn immediately.
-- The person's lease still excludes a concurrent send on any replica.
-- name: LockDueDirectEdits :many
WITH edits AS MATERIALIZED (
    -- A due Page precedes the edit even between leases. Only a live
    -- owner can finish an attempt that this round might wait for.
    SELECT m.id, m.edit_next_attempt_at AS due_at, m.connection_id, m.user_id, m.alert_group_id,
           busy.id IS NOT NULL AS leased,
           CASE WHEN busy.lease_until > @now::timestamptz THEN busy.lease_owner ELSE '' END AS blocker,
           EXISTS (SELECT 1 FROM direct_messages page
                   WHERE page.org_id = m.org_id AND page.connection_id = m.connection_id
                     AND page.user_id = m.user_id AND page.state IN ('waiting', 'sending')
                     AND page.next_attempt_at <= @due::timestamptz) AS page_due
    FROM direct_messages m
    LEFT JOIN direct_messages busy ON busy.org_id = m.org_id AND busy.connection_id = m.connection_id
         AND busy.user_id = m.user_id AND busy.lease_until IS NOT NULL AND busy.id <> m.id
    JOIN connections c ON c.org_id = m.org_id AND c.id = m.connection_id AND c.type IN ('telegram', 'mattermost', 'slack', 'bridge')
    WHERE m.org_id = @org_id AND m.edit_state = 'due' AND m.edit_next_attempt_at <= @due
      AND (m.lease_until IS NULL OR m.lease_until <= @now)
      AND (sqlc.narg('skip_connections')::bigint[] IS NULL
           OR m.connection_id <> ALL (sqlc.narg('skip_connections')::bigint[]))
), hidden AS MATERIALIZED (
    -- The earliest hidden edit on each Connection keeps its place
    -- ahead of later work without taking a place in the batch.
    SELECT DISTINCT ON (connection_id) id, due_at, connection_id, user_id, alert_group_id, blocker
    FROM edits
    WHERE blocker <> '' OR page_due
    ORDER BY connection_id, due_at, id
), heads AS MATERIALIZED (
    SELECT DISTINCT ON (m.connection_id) m.id, m.due_at, m.connection_id, m.user_id, m.alert_group_id
    FROM edits m
    WHERE NOT m.leased AND NOT m.page_due
      -- A send can finish between the Page claim and this comparison.
      -- Leave the next token to the Page that just became eligible.
      AND NOT EXISTS (SELECT 1 FROM hidden h
                      WHERE h.connection_id = m.connection_id AND (h.blocker = '' OR h.due_at < m.due_at))
    ORDER BY m.connection_id, m.due_at, m.id
), claimed AS (
    SELECT d.id, d.edit_next_attempt_at::timestamptz AS due_at, d.connection_id, d.user_id, d.alert_group_id,
           -- Bound a drain even if new edits arrive at the very same clock instant.
           (SELECT count(*) FROM direct_messages all_due
            JOIN connections ac ON ac.org_id = all_due.org_id AND ac.id = all_due.connection_id
                AND ac.type IN ('telegram', 'mattermost', 'slack', 'bridge')
            WHERE all_due.org_id = @org_id
              AND all_due.edit_state = 'due' AND all_due.edit_next_attempt_at <= @due) AS due_count,
           ''::text AS blocker
    FROM direct_messages d
    JOIN heads h ON h.id = d.id
    WHERE d.org_id = @org_id AND d.edit_state = 'due'
      AND d.edit_next_attempt_at <= @due AND (d.lease_until IS NULL OR d.lease_until <= @now)
    ORDER BY d.edit_next_attempt_at, d.id
    LIMIT @lim::bigint
    FOR NO KEY UPDATE OF d SKIP LOCKED
)
SELECT id, due_at, connection_id, user_id, alert_group_id, due_count, blocker, false AS hidden, false AS deferred FROM claimed
UNION ALL
SELECT id, due_at, connection_id, user_id, alert_group_id, 0::bigint, blocker, true, false FROM hidden
UNION ALL
-- The live pass has no second batch. Keep the Connections of the
-- remaining heads out of configuration work without locking them.
SELECT h.id, h.due_at, h.connection_id, h.user_id, h.alert_group_id, 0::bigint, ''::text, false, true
FROM heads h
WHERE @live::boolean AND NOT EXISTS (SELECT 1 FROM claimed c WHERE c.id = h.id)
ORDER BY due_at, id;

-- name: LeaseDirectEdits :execrows
UPDATE direct_messages
SET lease_owner = @owner::text, lease_until = @lease_until::timestamptz
WHERE org_id = @org_id AND id = ANY(@ids::bigint[]) AND edit_state = 'due';

-- RecordThreadRef stores the `thread_ref` a bridge returned for a Thread reply as the Thread anchor of its delivery,
-- which the next reply sends (C-22.FR-6); a Root message published again meanwhile, with another message id, is left
-- alone. The record of the reply locked the delivery first (LockReplyDelivery).
-- name: RecordThreadRef :exec
UPDATE deliveries
SET thread_anchor_id = @thread_ref::text, updated_at = @now::timestamptz
WHERE org_id = @org_id AND id = @id AND message_id = @message_id::text;

-- LockReplyDelivery locks the delivery of a Thread reply, before the reply itself: a transaction that writes a Thread
-- reply takes its delivery's row first, in the lock order of worker.go. Nothing is locked when the reply is gone.
-- name: LockReplyDelivery :exec
SELECT d.id
FROM deliveries d
JOIN thread_replies r ON r.org_id = d.org_id AND r.delivery_id = d.id
WHERE r.org_id = @org_id AND r.id = @id AND d.org_id = @org_id
FOR NO KEY UPDATE OF d;

-- GetLeasedReply reads without locking a Thread reply whose lease this replica still holds at the real time now, with its
-- delivery's Root message, its Thread and the start of its Publication, for an outgoing webhook in the template mode
-- the latest Desired state, the values extracted so far and whether "open thread" ran, its Destination with, for
-- Telegram, its channel and discussion group, its Alert Group, whether that is attached to a main Alert Group, whose
-- Thread replies but those of Attach and Detach are dropped (C-37.FR-7, FR-10), and the language of its Route.
-- name: GetLeasedReply :one
SELECT r.id, r.delivery_id, r.alert_group_id, r.event, r.event_seqs, r.loudness, r.mentions, r.fingerprints,
       r.event_data, o.retention_alert_details_days, r.created_at, ds.version AS destination_version,
       r.attempts, d.message_id, d.thread_state, d.thread_anchor_id, d.thread_chain_last_id, d.republished_after_delete,
       (ds.type = 'telegram' AND d.message_id IS NOT NULL AND NOT telegram_chat_matches(d.telegram_channel_chat_id, ds.telegram_channel_chat_id,
                              ds.version = 1, d.message_url, d.message_id))::boolean AS wrong_telegram_channel,
       (ds.type = 'telegram' AND NOT telegram_chat_matches(d.telegram_discussion_chat_id, ds.telegram_discussion_chat_id,
                              ds.version = 1 AND d.telegram_thread_revision = 0, NULL, NULL))::boolean AS changed_discussion,
       d.publication_started_at, d.published_at, d.desired_payload, d.response_values, d.thread_opened,
       ds.id AS destination_id, ds.public_id AS destination_public_id, ds.name AS destination_name,
       ds.type AS destination_type, ds.connection_id, ds.telegram_channel_chat_id, ds.telegram_discussion_chat_id,
       g.public_id AS alert_group_public_id, g.number, g.title, g.status, g.urgent,
       rt.language, r.page_id, r.paged_user_ids, r.page_source,
       (g.attached_to_id IS NOT NULL)::boolean AS attached
FROM thread_replies r
JOIN deliveries d ON d.org_id = r.org_id AND d.id = r.delivery_id
JOIN organizations o ON o.id = r.org_id
JOIN destinations ds ON ds.org_id = r.org_id AND ds.id = r.destination_id
JOIN alert_groups g ON g.org_id = r.org_id AND g.id = r.alert_group_id
JOIN routes rt ON rt.org_id = r.org_id AND rt.id = g.route_id
WHERE r.org_id = @org_id AND r.id = @id AND r.lease_owner = @owner::text AND r.lease_until > @now::timestamptz;

-- RenewReplyLease locks and rechecks the reply after any Telegram copy and delivery locks, before taking tokens.
-- name: RenewReplyLease :execrows
UPDATE thread_replies
SET lease_until = @lease_until::timestamptz
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text AND lease_until > @now::timestamptz;

-- RenewHeldReplyLease counts a lease renewed before taking tokens or at the reply's turn.
-- Release a live lease if a Bridge Attach or Detach needs a fresh preparation (ClaimDueReplies):
-- the Root message changed or can be replaced. Keep its original due time and leave dropped,
-- expired and reassigned replies alone. Only at the reply's turn can this replica already have
-- claimed a configuration edit behind its prepared reply. The edit waits for this reply
-- before preparation (flight.await), so it cannot have changed the Root message yet.
-- name: RenewHeldReplyLease :one
WITH target AS MATERIALIZED (
    SELECT sqlc.narg('bridge_root')::text IS NULL OR EXISTS (
        SELECT 1 FROM deliveries d
        WHERE d.org_id = @org_id AND d.id = @delivery_id AND d.message_id = sqlc.narg('bridge_root')::text
          AND (d.state <> 'pending' OR (d.republication_started_at IS NULL
               AND (d.lease_until IS NULL OR (@at_turn::boolean AND d.configuration_only AND d.lease_owner = @owner::text))
               AND (d.desired_retire OR d.actual_hash = d.desired_hash
                    OR (d.actual_status = d.desired_payload->>'colour'
                        AND NOT (d.desired_payload @> '{"attached":true}')))))
    ) AS ready
), renewed AS (
    UPDATE thread_replies r
    SET lease_owner = CASE WHEN t.ready THEN r.lease_owner END,
        lease_until = CASE WHEN t.ready THEN @lease_until::timestamptz END
    FROM target t
    WHERE r.org_id = @org_id AND r.id = @id AND r.delivery_id = @delivery_id
      AND r.lease_owner = @owner::text AND r.lease_until > @now::timestamptz
    RETURNING r.lease_owner
)
SELECT count(lease_owner) FROM renewed;

-- DropLeasedReply drops a Thread reply this replica leased and will not send: its Alert Group was attached meanwhile
-- (C-37.FR-7, FR-10).
-- name: DropLeasedReply :exec
UPDATE thread_replies
SET state = 'dropped', lease_owner = NULL, lease_until = NULL
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text;

-- RescheduleReply releases a Thread reply that waits for its limiter tokens until @at.
-- name: RescheduleReply :exec
UPDATE thread_replies
SET next_attempt_at = @at, lease_owner = NULL, lease_until = NULL
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text;

-- RecordThreadOpened records that "open thread" of an outgoing webhook in the template mode ran for a delivery, with
-- the values its extraction rules found added to those of "create" (C-15.FR-3); it runs once per Root message, so a
-- Root message published again while the reply was in flight (another published_at) is left alone.
-- name: RecordThreadOpened :exec
UPDATE deliveries
SET thread_opened = true, response_values = response_values || coalesce(sqlc.narg('response_values')::jsonb, '{}'),
    updated_at = @now
WHERE org_id = @org_id AND id = @id AND published_at = @published_at::timestamptz;

-- SetDestinationTemplateError records that a request template of an outgoing webhook failed (C-15.FR-7), when no
-- template error is recorded yet. The Destination's row is skipped when another transaction holds it, so that a call's
-- record never waits for it; the next failing request tries again. It returns the Destination's public_id and name
-- when it recorded the error.
-- name: SetDestinationTemplateError :many
UPDATE destinations ds
SET template_error_since = @now::timestamptz, template_error = @error::text
FROM (SELECT l.id
      FROM destinations l
      WHERE l.org_id = @org_id AND l.id = @id AND l.template_error IS NULL
      FOR NO KEY UPDATE SKIP LOCKED) locked
WHERE ds.org_id = @org_id AND ds.id = locked.id
RETURNING ds.public_id, ds.name;

-- ClearDestinationTemplateError clears the template error of an outgoing webhook once one of its requests rendered
-- again; the row is skipped while another transaction holds it, as in SetDestinationTemplateError. It returns the
-- Destination's public_id when it cleared one.
-- name: ClearDestinationTemplateError :many
UPDATE destinations ds
SET template_error_since = NULL, template_error = NULL
FROM (SELECT l.id
      FROM destinations l
      WHERE l.org_id = @org_id AND l.id = @id AND l.template_error IS NOT NULL
      FOR NO KEY UPDATE SKIP LOCKED) locked
WHERE ds.org_id = @org_id AND ds.id = locked.id
RETURNING ds.public_id;

-- RecordReplySent records a Thread reply the messenger accepted, with its message id and the key that signed its
-- buttons (a Reminder's), for the presses on them. The reply of a Page whose Mention line left out some of its people
-- for length (C-12.FR-11), or named some by the plain name for want of a marker (C-22.FR-16), mentions only
-- @paged_user_ids, which replace those decided when it was queued; null keeps them.
-- name: RecordReplySent :execrows
UPDATE thread_replies
SET state = 'sent', sent_at = @now::timestamptz, message_id = sqlc.narg('message_id')::text,
    telegram_discussion_chat_id = sqlc.narg('telegram_discussion_chat_id')::bigint,
    button_key_id = sqlc.narg('button_key_id')::text, last_error_class = NULL, last_error = NULL, lease_owner = NULL,
    lease_until = NULL, paged_user_ids = coalesce(sqlc.narg('paged_user_ids')::bigint[], paged_user_ids)
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text;

-- RecordReplyRetry records an outcome of a Thread reply that is retried at @at; a Transient error is @counted against
-- the budget. No row when the lease went to another replica.
-- name: RecordReplyRetry :one
UPDATE thread_replies
SET next_attempt_at  = @at,
    attempts         = attempts + CASE WHEN @counted::boolean THEN 1 ELSE 0 END,
    first_failed_at  = CASE WHEN @counted::boolean THEN coalesce(first_failed_at, @now::timestamptz) ELSE first_failed_at END,
    last_error_class = sqlc.narg('error_class')::text,
    last_error       = sqlc.narg('error')::text,
    lease_owner      = NULL,
    lease_until      = NULL
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text
RETURNING attempts, first_failed_at;

-- RecordReplyNotDelivered ends a Thread reply as Not delivered with the error class and the masked error. No row when
-- the lease went to another replica.
-- name: RecordReplyNotDelivered :one
UPDATE thread_replies
SET state = 'not_delivered', last_error_class = @error_class::text, last_error = @error::text, lease_owner = NULL,
    lease_until = NULL
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text
RETURNING id;

-- NextDeliveryWork is when the next delivery, Thread reply, outgoing webhook event or Broken probe can be claimed: the
-- earliest due time of free work on the business clock, and the earliest end of a lease still held on the real clock;
-- each the zero time when there is none. A Broken Destination marked for its next due delivery wakes the worker when
-- that one is due; deliveries a Storm holds, and those of a deleted Destination other than its final edits, are not
-- work, nor is the work of @skip_destinations and of the Destinations of @skip_connections, whose limiters refused a
-- take and which the worker leaves alone until it wakes for their tokens (Round); NULL skips none. It reads the first
-- row of each queue of work, free or leased, instead of every pending row: the first pending delivery of each
-- Destination whose deliveries are work, from its range of deliveries_destination_pending_idx, and the first Thread
-- reply and the first head event of an outgoing webhook that are work, from thread_replies_due_idx and
-- webhook_events_due_idx. A free first row is the earliest free work of its queue, and no lease behind it matters: a
-- row behind it is due no earlier, so it cannot be claimed before the free first row wakes the worker. A leased first
-- row may hide free work and other leases behind it, so its queue comes back in leased_destinations, reply_leased or
-- event_leased, and NextLeasedWork reads behind it when no free work is due now (Worker.next). Reading every pending
-- row took 0.84 to 0.86 s per call at 400,000 pending deliveries on 280 Destinations under the generic plan that
-- plan_cache_mode auto keeps after five calls, and 0.1 s at 30,000; this reads about 1,000 buffers in 2 to 3 ms at
-- 400,000, about 3 buffers per Destination with work, and auto keeps its generic plan too, which is that of its custom
-- plans. The ORDER BY of each first row keeps it on its index: a LIMIT 1 alone lets a plan that expects every row to
-- match take another index (ClaimDueDeliveries). Deleted Destinations, whose final edits only are work, have a branch
-- of their own: the rule of the final edits refers to the Destination, which PostgreSQL estimates as true for 0.5 % of
-- the rows, so beside the Storm in one first-row read it expected no row of a Destination with few pending ones to
-- match, and read them all and sorted them, 3,600 buffers for 300 Destinations of 10 instead of 900; the rule of the
-- Storm alone is estimated from the whole table. The skip lists are CASEs on NULL, as in the claims, so that a generic
-- plan neither expects every Destination to be skipped nor reads the first rows in another order. No index finds the
-- Thread replies or the events of one Destination, so their first rows are read past the replies and events of Broken
-- and skipped Destinations due before them, as the claims read past them: 10 ms for 10,600 replies of Broken
-- Destinations due before all others, and 60 to 110 ms with every Destination that has replies skipped, against 0.35 s
-- before. A first row is also read past the rows before it that are not work: the replies and events behind a head
-- that is due later, as when the head waits out a backoff and the rows behind it are due, and the deliveries of a
-- Destination that a Storm holds, due before its first one that no Storm holds. Those rows cost what reading every
-- pending row cost, up to the whole backlog per call, and the 3 buffers per Destination hold only without them. The
-- deliveries a Maintenance window holds cost nothing (C-34.FR-11): each is due at 'infinity' while it is held
-- (held_by_maintenance), so the range of a Destination ends before them (next_attempt_at < 'infinity'), and a window
-- that holds thousands of Alert Groups for hours adds no read to a call; NOT held_by_maintenance decides.
-- While a direct send or edit hides another due edit, keep its lease
-- expiry in the wake calculation. Only later edits, later replies and
-- non-urgent configuration edits wait for it, here and in NextLeasedWork.
-- name: NextDeliveryWork :one
WITH due AS (
    -- A free message behind a lease of the same person must not make another replica spin.
    SELECT 'direct' AS kind, CASE WHEN m.edit_state = 'due' THEN m.edit_next_attempt_at ELSE m.next_attempt_at END AS at,
           m.lease_until, NULL::bigint AS destination_id
    FROM direct_messages m
    JOIN connections c ON c.org_id = m.org_id AND c.id = m.connection_id AND c.type IN ('telegram', 'mattermost', 'slack', 'bridge')
    WHERE m.org_id = @org_id AND (m.state IN ('waiting', 'sending') OR m.edit_state = 'due')
      AND (sqlc.narg('skip_connections')::bigint[] IS NULL
           OR m.connection_id <> ALL (sqlc.narg('skip_connections')::bigint[]))
      AND (m.lease_until IS NOT NULL OR m.edit_state <> 'due' OR CASE WHEN sqlc.narg('stop_connections')::bigint[] IS NULL THEN true
              ELSE m.edit_next_attempt_at <= coalesce((@stop_at::timestamptz[])[array_position(
                  sqlc.narg('stop_connections')::bigint[], m.connection_id)], 'infinity'::timestamptz) END)
      AND (m.lease_until IS NOT NULL OR NOT EXISTS (
          SELECT 1 FROM direct_messages busy
          WHERE busy.org_id = m.org_id AND busy.connection_id = m.connection_id
            AND busy.user_id = m.user_id AND busy.lease_until IS NOT NULL))
    UNION ALL
    SELECT 'delivery' AS kind, f.at, f.lease_until, ds.id AS destination_id
    FROM destinations ds
    CROSS JOIN LATERAL (SELECT y.next_attempt_at AS at, y.lease_until
                        FROM deliveries y
                        WHERE y.org_id = ds.org_id AND y.destination_id = ds.id AND y.state = 'pending'
                          AND y.next_attempt_at < 'infinity'
                          AND y.held_by_storm_id IS NULL AND NOT y.held_by_maintenance
                          AND (sqlc.narg('stop_connections')::bigint[] IS NULL OR y.urgent OR NOT y.configuration_only
                               OR ds.connection_id IS NULL OR ds.connection_id <> ALL (sqlc.narg('stop_connections')::bigint[]))
                        ORDER BY y.next_attempt_at
                        LIMIT 1) f
    WHERE ds.org_id = @org_id AND ds.deleted_at IS NULL AND (ds.health = 'healthy' OR ds.next_probe_at = 'infinity')
      AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
               ELSE ds.id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
      AND (ds.connection_id IS NULL
           OR CASE WHEN sqlc.narg('skip_connections')::bigint[] IS NULL THEN true
                   ELSE ds.connection_id <> ALL (sqlc.narg('skip_connections')::bigint[]) END)
    UNION ALL
    SELECT 'delivery', f.at, f.lease_until, ds.id
    FROM destinations ds
    CROSS JOIN LATERAL (SELECT y.next_attempt_at AS at, y.lease_until
                        FROM deliveries y
                        WHERE y.org_id = ds.org_id AND y.destination_id = ds.id AND y.state = 'pending'
                          AND y.next_attempt_at < 'infinity'
                          AND y.held_by_storm_id IS NULL AND NOT y.held_by_maintenance
                          AND (sqlc.narg('stop_connections')::bigint[] IS NULL OR y.urgent OR NOT y.configuration_only
                               OR ds.connection_id IS NULL OR ds.connection_id <> ALL (sqlc.narg('stop_connections')::bigint[]))
                          AND (y.desired_retire OR y.published_at IS NULL)
                        ORDER BY y.next_attempt_at
                        LIMIT 1) f
    WHERE ds.org_id = @org_id AND ds.deleted_at IS NOT NULL
      AND (ds.health = 'healthy' OR ds.next_probe_at = 'infinity')
      AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
               ELSE ds.id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
      AND (ds.connection_id IS NULL
           OR CASE WHEN sqlc.narg('skip_connections')::bigint[] IS NULL THEN true
                   ELSE ds.connection_id <> ALL (sqlc.narg('skip_connections')::bigint[]) END)
    UNION ALL
    SELECT 'probe', b.next_probe_at, NULL::timestamptz, NULL::bigint
    FROM destinations b
    WHERE b.org_id = @org_id AND b.health = 'broken' AND b.next_probe_at <> 'infinity'
      AND (b.deleted_at IS NULL
           OR EXISTS (SELECT 1
                      FROM deliveries w
                      WHERE w.org_id = b.org_id AND w.destination_id = b.id AND w.state = 'pending'))
    UNION ALL
    (SELECT 'reply', y.next_attempt_at, y.lease_until, NULL::bigint
     FROM thread_replies y
     JOIN deliveries d ON d.org_id = y.org_id AND d.id = y.delivery_id
     JOIN destinations ds ON ds.org_id = y.org_id AND ds.id = y.destination_id
     WHERE y.org_id = @org_id AND y.state IN ('collecting', 'pending') AND d.published_at IS NOT NULL
       AND CASE WHEN ds.type = 'bridge' AND d.state = 'pending' AND y.event IN ('attached', 'detached')
                THEN d.republication_started_at IS NULL
                     AND d.lease_until IS NULL
                     AND (d.desired_retire OR d.actual_hash = d.desired_hash
                          OR (d.actual_status = d.desired_payload->>'colour'
                              AND NOT (d.desired_payload @> '{"attached":true}')))
                ELSE true END
       AND ds.health = 'healthy'
       AND CASE WHEN sqlc.narg('stop_connections')::bigint[] IS NULL THEN true
              ELSE y.next_attempt_at <= coalesce((@stop_at::timestamptz[])[array_position(
                  sqlc.narg('stop_connections')::bigint[], ds.connection_id)], 'infinity'::timestamptz) END
       AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
                ELSE y.destination_id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
       AND (ds.connection_id IS NULL
            OR CASE WHEN sqlc.narg('skip_connections')::bigint[] IS NULL THEN true
                    ELSE ds.connection_id <> ALL (sqlc.narg('skip_connections')::bigint[]) END)
       AND NOT EXISTS (SELECT 1
                       FROM thread_replies p
                       WHERE p.org_id = y.org_id AND p.delivery_id = y.delivery_id AND p.state = 'pending'
                         AND p.id < y.id)
     ORDER BY y.next_attempt_at
     LIMIT 1)
    UNION ALL
    (SELECT 'event', e.next_attempt_at, e.lease_until, NULL::bigint
     FROM webhook_events e
     JOIN destinations ds ON ds.org_id = e.org_id AND ds.id = e.destination_id
     WHERE e.org_id = @org_id AND e.state = 'pending' AND ds.deleted_at IS NULL
       AND (ds.health = 'healthy' OR ds.next_probe_at = 'infinity')
       AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
                ELSE e.destination_id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
       AND NOT EXISTS (SELECT 1
                       FROM webhook_events p
                       WHERE p.org_id = e.org_id AND p.destination_id = e.destination_id
                         AND p.alert_group_id = e.alert_group_id AND p.state = 'pending' AND p.sequence < e.sequence)
     ORDER BY e.next_attempt_at
     LIMIT 1)
)
SELECT coalesce(min(at) FILTER (WHERE lease_until IS NULL OR lease_until <= @now::timestamptz),
                '0001-01-01 00:00:00+00')::timestamptz AS free_at,
       coalesce(min(lease_until) FILTER (WHERE lease_until > @now::timestamptz),
                '0001-01-01 00:00:00+00')::timestamptz AS lease_end,
       coalesce(array_agg(destination_id ORDER BY destination_id)
                    FILTER (WHERE kind = 'delivery' AND lease_until > @now::timestamptz), '{}')::bigint[]
           AS leased_destinations,
       coalesce(bool_or(kind = 'reply' AND lease_until > @now::timestamptz), false)::boolean AS reply_leased,
       coalesce(bool_or(kind = 'event' AND lease_until > @now::timestamptz), false)::boolean AS event_leased
FROM due;

-- NextLeasedWork reads behind the leased first rows that NextDeliveryWork came back with: for each Destination of
-- @destinations, and for the Thread replies when @replies and the head events of outgoing webhooks when @events, the
-- earliest due time of their free work and the earliest end of a lease still held on their work due before it, by the
-- rules of NextDeliveryWork; each the zero time when there is none. A lease on work due no earlier than the first free
-- work of its queue cannot let a claim take anything before that free work wakes the worker, since a claim takes due
-- rows only. The Worker reads it only when a first row is leased and no free work is due now, as when another replica
-- works the same queues; the queues not asked for are left out of a custom plan. A Destination's deliveries are read
-- up to its first free one, twice: past the leased ones, which the claims hold a batch at a time, and those a Storm
-- holds, never into those a Maintenance window holds, due at 'infinity' (NextDeliveryWork). Walking the due order of
-- the Thread replies and of the events so read every row behind their leased heads,
-- twice, with a head probe each: 0.85 to 0.98 s and 365,000 buffers a call with the 5 head events of 120,000 leased,
-- and 0.63 to 0.78 s and 503,000 buffers with the first replies of 20 deliveries of 5,000 each. So each of these
-- queues looks for its first free head that is work among its first 100 rows due (reply_first, event_first), more than
-- the claims of a few replicas hold, Batch rows each and Concurrency at once, and reads the leases due before it,
-- which lie among those rows; only when none of them is one does it read every head instead (reply_heads,
-- event_heads): the first pending reply of each delivery, one step of thread_replies_pending_idx each, beside the
-- collecting batches with no pending reply before them, from thread_replies_collecting_key; and the head event of each
-- Alert Group of each Destination whose events are work, one step of webhook_events_head_idx each, and one step for
-- any other Destination, whose Alert Groups the next step skips. That is at most 100 rows and their head probes, then
-- the heads, never the rows behind them: 330 to 1,400 buffers in 1.5 to 2.9 ms in those cases, on PostgreSQL 14 and 17
-- under custom and generic plans; with a few heads leased and free work right behind them, 20 to 70 buffers in about
-- 1 ms, as before. The first 100 rows also hold no free head while rows of skipped or Broken Destinations are due
-- first, as while a limiter holds back a backlog; reading the heads is then the usual path, and its cost grows with the
-- heads, never past the read of every row. thread_replies_pending_idx has no org_id, so with several Organizations each
-- step of the replies also reads past the pending replies of the others. Under plan_cache_mode auto it is planned for
-- every call, as before: 6 to 7.5 ms of planning, about 1 ms more.
-- name: NextLeasedWork :one
WITH RECURSIVE reply_first AS (
    SELECT p.at
    FROM (SELECT y.id, y.delivery_id, y.destination_id, y.event, y.next_attempt_at AS at, y.lease_until
          FROM thread_replies y
          WHERE y.org_id = @org_id AND y.state IN ('collecting', 'pending') AND @replies::boolean
          ORDER BY y.next_attempt_at
          LIMIT 100) p
    JOIN deliveries d ON d.org_id = @org_id AND d.id = p.delivery_id
    JOIN destinations ds ON ds.org_id = @org_id AND ds.id = p.destination_id
    WHERE d.published_at IS NOT NULL AND ds.health = 'healthy'
      AND CASE WHEN ds.type = 'bridge' AND d.state = 'pending' AND p.event IN ('attached', 'detached')
               THEN d.republication_started_at IS NULL
                    AND d.lease_until IS NULL
                    AND (d.desired_retire OR d.actual_hash = d.desired_hash
                         OR (d.actual_status = d.desired_payload->>'colour'
                             AND NOT (d.desired_payload @> '{"attached":true}')))
               ELSE true END
      AND CASE WHEN sqlc.narg('stop_connections')::bigint[] IS NULL THEN true
              ELSE p.at <= coalesce((@stop_at::timestamptz[])[array_position(
                  sqlc.narg('stop_connections')::bigint[], ds.connection_id)], 'infinity'::timestamptz) END
      AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
               ELSE p.destination_id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
      AND (ds.connection_id IS NULL
           OR CASE WHEN sqlc.narg('skip_connections')::bigint[] IS NULL THEN true
                   ELSE ds.connection_id <> ALL (sqlc.narg('skip_connections')::bigint[]) END)
      AND (p.lease_until IS NULL OR p.lease_until <= @now::timestamptz)
      AND NOT EXISTS (SELECT 1
                      FROM thread_replies q
                      WHERE q.org_id = @org_id AND q.delivery_id = p.delivery_id AND q.state = 'pending'
                        AND q.id < p.id)
    ORDER BY p.at
    LIMIT 1
), reply_heads AS (
    (SELECT y.delivery_id, y.destination_id, y.event, y.next_attempt_at AS at, y.lease_until
     FROM thread_replies y
     WHERE y.org_id = @org_id AND y.state = 'pending' AND @replies::boolean AND NOT EXISTS (SELECT 1 FROM reply_first)
     ORDER BY y.delivery_id, y.id
     LIMIT 1)
    UNION ALL
    SELECT z.delivery_id, z.destination_id, z.event, z.at, z.lease_until
    FROM reply_heads r
    CROSS JOIN LATERAL (SELECT y.delivery_id, y.destination_id, y.event, y.next_attempt_at AS at, y.lease_until
                        FROM thread_replies y
                        WHERE y.org_id = @org_id AND y.state = 'pending' AND y.delivery_id > r.delivery_id
                        ORDER BY y.delivery_id, y.id
                        LIMIT 1) z
), reply_work AS (
    SELECT u.at, u.lease_until
    FROM (SELECT r.delivery_id, r.destination_id, r.event, r.at, r.lease_until
          FROM reply_heads r
          UNION ALL
          SELECT c.delivery_id, c.destination_id, c.event, c.next_attempt_at, c.lease_until
          FROM thread_replies c
          WHERE c.org_id = @org_id AND c.state = 'collecting' AND @replies::boolean
            AND NOT EXISTS (SELECT 1 FROM reply_first)
            AND NOT EXISTS (SELECT 1
                            FROM thread_replies q
                            WHERE q.org_id = c.org_id AND q.delivery_id = c.delivery_id AND q.state = 'pending'
                              AND q.id < c.id)) u
    JOIN deliveries d ON d.org_id = @org_id AND d.id = u.delivery_id
    JOIN destinations ds ON ds.org_id = @org_id AND ds.id = u.destination_id
    WHERE d.published_at IS NOT NULL AND ds.health = 'healthy'
      AND CASE WHEN ds.type = 'bridge' AND d.state = 'pending' AND u.event IN ('attached', 'detached')
               THEN d.republication_started_at IS NULL
                    AND d.lease_until IS NULL
                    AND (d.desired_retire OR d.actual_hash = d.desired_hash
                         OR (d.actual_status = d.desired_payload->>'colour'
                             AND NOT (d.desired_payload @> '{"attached":true}')))
               ELSE true END
      AND CASE WHEN sqlc.narg('stop_connections')::bigint[] IS NULL THEN true
              ELSE u.at <= coalesce((@stop_at::timestamptz[])[array_position(
                  sqlc.narg('stop_connections')::bigint[], ds.connection_id)], 'infinity'::timestamptz) END
      AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
               ELSE u.destination_id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
      AND (ds.connection_id IS NULL
           OR CASE WHEN sqlc.narg('skip_connections')::bigint[] IS NULL THEN true
                   ELSE ds.connection_id <> ALL (sqlc.narg('skip_connections')::bigint[]) END)
), event_first AS (
    SELECT p.at
    FROM (SELECT e.destination_id, e.alert_group_id, e.sequence, e.next_attempt_at AS at, e.lease_until
          FROM webhook_events e
          WHERE e.org_id = @org_id AND e.state = 'pending' AND @events::boolean
          ORDER BY e.next_attempt_at
          LIMIT 100) p
    JOIN destinations ds ON ds.org_id = @org_id AND ds.id = p.destination_id
    WHERE ds.deleted_at IS NULL AND (ds.health = 'healthy' OR ds.next_probe_at = 'infinity')
      AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
               ELSE p.destination_id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
      AND (p.lease_until IS NULL OR p.lease_until <= @now::timestamptz)
      AND NOT EXISTS (SELECT 1
                      FROM webhook_events q
                      WHERE q.org_id = @org_id AND q.destination_id = p.destination_id
                        AND q.alert_group_id = p.alert_group_id AND q.state = 'pending' AND q.sequence < p.sequence)
    ORDER BY p.at
    LIMIT 1
), event_heads AS (
    (SELECT e.destination_id, e.alert_group_id, e.next_attempt_at AS at, e.lease_until,
            EXISTS (SELECT 1
                    FROM destinations ds
                    WHERE ds.org_id = @org_id AND ds.id = e.destination_id AND ds.deleted_at IS NULL
                      AND (ds.health = 'healthy' OR ds.next_probe_at = 'infinity')
                      AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
                               ELSE ds.id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END) AS work
     FROM webhook_events e
     WHERE e.org_id = @org_id AND e.state = 'pending' AND @events::boolean AND NOT EXISTS (SELECT 1 FROM event_first)
     ORDER BY e.destination_id, e.alert_group_id, e.sequence
     LIMIT 1)
    UNION ALL
    SELECT z.destination_id, z.alert_group_id, z.at, z.lease_until, z.work
    FROM event_heads r
    CROSS JOIN LATERAL (SELECT e.destination_id, e.alert_group_id, e.next_attempt_at AS at, e.lease_until,
                               EXISTS (SELECT 1
                                       FROM destinations ds
                                       WHERE ds.org_id = @org_id AND ds.id = e.destination_id
                                         AND ds.deleted_at IS NULL
                                         AND (ds.health = 'healthy' OR ds.next_probe_at = 'infinity')
                                         AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
                                                  ELSE ds.id <> ALL (sqlc.narg('skip_destinations')::bigint[])
                                             END) AS work
                        FROM webhook_events e
                        WHERE e.org_id = @org_id AND e.state = 'pending'
                          AND (e.destination_id, e.alert_group_id)
                              > (r.destination_id,
                                 CASE WHEN r.work THEN r.alert_group_id ELSE 9223372036854775807 END)
                        ORDER BY e.destination_id, e.alert_group_id, e.sequence
                        LIMIT 1) z
), work AS (
    SELECT n.at AS free_at, l.lease_end
    FROM destinations ds
    LEFT JOIN LATERAL (SELECT y.next_attempt_at AS at
                       FROM deliveries y
                       WHERE y.org_id = ds.org_id AND y.destination_id = ds.id AND y.state = 'pending'
                         AND y.next_attempt_at < 'infinity'
                         AND y.held_by_storm_id IS NULL AND NOT y.held_by_maintenance
                         AND (sqlc.narg('stop_connections')::bigint[] IS NULL OR y.urgent OR NOT y.configuration_only
                               OR ds.connection_id IS NULL OR ds.connection_id <> ALL (sqlc.narg('stop_connections')::bigint[]))
                         AND CASE WHEN ds.deleted_at IS NULL THEN true
                                  ELSE y.desired_retire OR y.published_at IS NULL END
                         AND (y.lease_until IS NULL OR y.lease_until <= @now::timestamptz)
                       ORDER BY y.next_attempt_at
                       LIMIT 1) n ON true
    CROSS JOIN LATERAL (SELECT min(y.lease_until) AS lease_end
                        FROM deliveries y
                        WHERE y.org_id = ds.org_id AND y.destination_id = ds.id AND y.state = 'pending'
                          AND y.held_by_storm_id IS NULL AND NOT y.held_by_maintenance
                          AND (ds.deleted_at IS NULL OR y.desired_retire OR y.published_at IS NULL)
                          AND y.lease_until > @now::timestamptz
                          AND y.next_attempt_at < coalesce(n.at, 'infinity')) l
    WHERE ds.org_id = @org_id AND ds.id = ANY (@destinations::bigint[])
    UNION ALL
    SELECT f.at, (SELECT min(y.lease_until)
                  FROM thread_replies y
                  JOIN deliveries d ON d.org_id = y.org_id AND d.id = y.delivery_id
                  JOIN destinations ds ON ds.org_id = y.org_id AND ds.id = y.destination_id
                  WHERE y.org_id = @org_id AND y.state IN ('collecting', 'pending') AND y.next_attempt_at < f.at
                    AND y.lease_until > @now::timestamptz AND d.published_at IS NOT NULL AND ds.health = 'healthy'
                    AND CASE WHEN ds.type = 'bridge' AND d.state = 'pending' AND y.event IN ('attached', 'detached')
                             THEN d.republication_started_at IS NULL
                                  AND d.lease_until IS NULL
                                  AND (d.desired_retire OR d.actual_hash = d.desired_hash
                                       OR (d.actual_status = d.desired_payload->>'colour'
                                           AND NOT (d.desired_payload @> '{"attached":true}')))
                             ELSE true END
                    AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
                             ELSE y.destination_id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
                    AND (ds.connection_id IS NULL
                         OR CASE WHEN sqlc.narg('skip_connections')::bigint[] IS NULL THEN true
                                 ELSE ds.connection_id <> ALL (sqlc.narg('skip_connections')::bigint[]) END)
                    AND NOT EXISTS (SELECT 1
                                    FROM thread_replies q
                                    WHERE q.org_id = y.org_id AND q.delivery_id = y.delivery_id
                                      AND q.state = 'pending' AND q.id < y.id))
    FROM reply_first f
    UNION ALL
    SELECT x.free_at, (SELECT min(h.lease_until)
                       FROM reply_work h
                       WHERE h.lease_until > @now::timestamptz AND h.at < coalesce(x.free_at, 'infinity'))
    FROM (SELECT min(h.at) FILTER (WHERE h.lease_until IS NULL OR h.lease_until <= @now::timestamptz) AS free_at
          FROM reply_work h) x
    UNION ALL
    SELECT f.at, (SELECT min(e.lease_until)
                  FROM webhook_events e
                  JOIN destinations ds ON ds.org_id = e.org_id AND ds.id = e.destination_id
                  WHERE e.org_id = @org_id AND e.state = 'pending' AND e.next_attempt_at < f.at
                    AND e.lease_until > @now::timestamptz AND ds.deleted_at IS NULL
                    AND (ds.health = 'healthy' OR ds.next_probe_at = 'infinity')
                    AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
                             ELSE e.destination_id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
                    AND NOT EXISTS (SELECT 1
                                    FROM webhook_events q
                                    WHERE q.org_id = e.org_id AND q.destination_id = e.destination_id
                                      AND q.alert_group_id = e.alert_group_id AND q.state = 'pending'
                                      AND q.sequence < e.sequence))
    FROM event_first f
    UNION ALL
    SELECT x.free_at, (SELECT min(h.lease_until)
                       FROM event_heads h
                       WHERE h.work AND h.lease_until > @now::timestamptz AND h.at < coalesce(x.free_at, 'infinity'))
    FROM (SELECT min(h.at) FILTER (WHERE h.lease_until IS NULL OR h.lease_until <= @now::timestamptz) AS free_at
          FROM event_heads h
          WHERE h.work) x
)
SELECT coalesce(min(free_at), '0001-01-01 00:00:00+00')::timestamptz AS free_at,
       coalesce(min(lease_end), '0001-01-01 00:00:00+00')::timestamptz AS lease_end
FROM work;

-- InsertDeliveryEvent records what happened while delivering to a Destination (C-11.FR-21).
-- name: InsertDeliveryEvent :exec
INSERT INTO delivery_events (org_id, public_id, occurred_at, destination_id, alert_group_id, storm_id, kind, loudness,
                             mentions, error_class, error, detail)
VALUES (@org_id, @public_id, @occurred_at, @destination_id, sqlc.narg('alert_group_id')::bigint,
        sqlc.narg('storm_id')::bigint, @kind, @loudness, @mentions::text[], sqlc.narg('error_class')::text,
        sqlc.narg('error')::text, sqlc.narg('detail')::jsonb);

-- ListOpenMentions reads which of the people @user_ids, and which groups and mentions of everyone that a bridge's
-- entries named, have an open warning about an undelivered Mention on the Destination (C-28.FR-3, C-12.FR-11): the
-- person — 0 for a group or everyone — the Mention — null for a person — and the entry's target of each latest
-- mention_not_delivered or mention_delivered of the Destination per person or Mention and target since @since, the
-- start of retention.alert_details, whose latest is mention_not_delivered. A template's token, which names no entry,
-- has no warning. On delivery_events_mentions_idx.
-- name: ListOpenMentions :many
SELECT coalesce(latest.user_id::bigint, 0)::bigint AS user_id, latest.mention::jsonb AS mention,
       latest.target::jsonb AS target
FROM (SELECT DISTINCT ON (e.detail ->> 'user_id', e.detail -> 'mention', e.detail -> 'target')
             e.detail ->> 'user_id' AS user_id, e.detail -> 'mention' AS mention, e.detail -> 'target' AS target,
             e.kind
      FROM delivery_events e
      WHERE e.org_id = @org_id AND e.destination_id = @destination_id
        AND e.kind IN ('mention_not_delivered', 'mention_delivered') AND e.occurred_at >= @since
        AND (e.detail ->> 'user_id' = ANY(@user_ids::text[]) OR e.detail -> 'mention' IS NOT NULL)
        AND e.detail -> 'target' IS NOT NULL
      ORDER BY e.detail ->> 'user_id', e.detail -> 'mention', e.detail -> 'target', e.occurred_at DESC, e.id DESC) latest
WHERE latest.kind = 'mention_not_delivered';

-- GetGroupForDeliveries reads the id of an Alert Group by public_id.
-- name: GetGroupForDeliveries :one
SELECT id
FROM alert_groups
WHERE org_id = @org_id AND public_id = @public_id;

-- ListGroupDeliveries reads the delivery state of an Alert Group per Destination, with the entries that reached each
-- and the reason a withheld one was withheld for, by Destination name.
-- name: ListGroupDeliveries :many
SELECT d.state, CASE WHEN ds.type = 'telegram' AND NOT (telegram_chat_matches(d.telegram_channel_chat_id, ds.telegram_channel_chat_id,
                              ds.version = 1, d.message_url, d.message_id)
                   AND telegram_chat_matches(d.telegram_discussion_chat_id, ds.telegram_discussion_chat_id,
                              ds.version = 1 AND d.telegram_thread_revision = 0, NULL, NULL)) THEN 'none'
                     ELSE d.thread_state END::text AS thread_state, d.possible_duplicate, d.past_edit_window, d.message_url, d.last_error, d.updated_at,
       d.entries, d.withheld_reason,
       ds.public_id AS destination_public_id, ds.name AS destination_name, ds.type AS destination_type, ds.health,
       ds.broken_since, ds.broken_reason
FROM deliveries d
JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
WHERE d.org_id = @org_id AND d.alert_group_id = @alert_group_id::bigint
ORDER BY ds.name, ds.id;

-- ClaimBrokenProbes claims the Broken Destinations whose probe is due (C-11.FR-9, schema.md §5): next_probe_at has
-- passed, or it is marked 'infinity' and one of its deliveries or outgoing webhook events came due. Moving next_probe_at to @next_probe is the
-- lease; another claimer skips the rows this one locked. A deleted Destination is probed only while a final edit of
-- it waits.
-- name: ClaimBrokenProbes :many
WITH due AS MATERIALIZED (
    SELECT x.id
    FROM destinations x
    WHERE x.org_id = @org_id AND x.health = 'broken'
      AND (x.deleted_at IS NULL
           OR EXISTS (SELECT 1
                      FROM deliveries p
                      WHERE p.org_id = x.org_id AND p.destination_id = x.id AND p.state = 'pending'))
      AND (x.next_probe_at <= @due::timestamptz
           OR (x.next_probe_at = 'infinity'
               AND (EXISTS (SELECT 1
                            FROM deliveries w
                            WHERE w.org_id = x.org_id AND w.destination_id = x.id AND w.state = 'pending'
                              AND w.held_by_storm_id IS NULL AND NOT w.held_by_maintenance
                              AND w.next_attempt_at <= @due::timestamptz
                              AND (w.lease_until IS NULL OR w.lease_until <= @now::timestamptz))
                    OR EXISTS (SELECT 1
                               FROM webhook_events e
                               WHERE e.org_id = x.org_id AND e.destination_id = x.id AND e.state = 'pending'
                                 AND e.next_attempt_at <= @due::timestamptz
                                 AND (e.lease_until IS NULL OR e.lease_until <= @now::timestamptz)))))
    ORDER BY x.next_probe_at, x.id
    LIMIT @lim
    FOR UPDATE OF x SKIP LOCKED
)
UPDATE destinations ds
SET next_probe_at = @next_probe::timestamptz
WHERE ds.org_id = @org_id AND ds.id = ANY (ARRAY(SELECT due.id FROM due))
RETURNING ds.id, ds.public_id, ds.name, ds.type, ds.connection_id,
          ds.telegram_channel_chat_id, ds.telegram_discussion_chat_id;

-- LeaseOldestWaiting is the probe's delivery: the oldest pending delivery of a Destination that neither a Storm nor a
-- Maintenance window holds, leased to this replica when its lease is free; those a window holds are due at 'infinity',
-- past the end of the range it reads (NextDeliveryWork). No row when nothing waits; free is false when it is leased
-- elsewhere. A first Publication of an Alert Group it leases follows the recovery rule: Loud only when the Alert Group
-- is firing at that moment and its Route lists new_alert_group then, and without the late note (C-11.FR-19, C-36.FR-2
-- to FR-4).
-- name: LeaseOldestWaiting :one
WITH oldest AS (
    SELECT x.id, (x.lease_until IS NULL OR x.lease_until <= @now::timestamptz) AS free
    FROM deliveries x
    WHERE x.org_id = @org_id AND x.destination_id = @destination_id AND x.state = 'pending'
      AND x.next_attempt_at < 'infinity' AND x.held_by_storm_id IS NULL AND NOT x.held_by_maintenance
    ORDER BY x.next_attempt_at, x.id
    LIMIT 1
    FOR UPDATE OF x
), leased AS (
    UPDATE deliveries d
    SET lease_owner      = @owner::text,
        lease_until      = @lease_until::timestamptz,
        publication_loud = CASE
                               WHEN d.published_at IS NULL AND d.alert_group_id IS NOT NULL
                                   THEN coalesce((SELECT g.status = 'firing' AND 'new_alert_group' = ANY(r.loud_events)
                                                  FROM alert_groups g
                                                  JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
                                                  WHERE g.org_id = d.org_id AND g.id = d.alert_group_id), false)
                               ELSE d.publication_loud
                           END,
        late_note        = CASE WHEN d.published_at IS NULL THEN false ELSE d.late_note END
    FROM oldest o
    WHERE d.org_id = @org_id AND d.id = o.id AND o.free
    RETURNING d.id
)
SELECT o.id, o.free::boolean AS free
FROM oldest o;

-- MarkProbeOnNextDelivery marks a Broken Destination whose type has no Destination check: its next delivery that
-- comes due is the probe and is attempted at once.
-- name: MarkProbeOnNextDelivery :exec
UPDATE destinations
SET next_probe_at = 'infinity'
WHERE org_id = @org_id AND id = @id AND health = 'broken';

-- ProbeBrokenNow makes the probe of a Broken Destination due at once after a person saved it, so that a configuration
-- fixed by the save does not wait for delivery.broken_probe_interval (C-11.FR-9). A healthy or deleted Destination is
-- left as it is.
-- name: ProbeBrokenNow :execrows
UPDATE destinations
SET next_probe_at = @now::timestamptz
WHERE org_id = @org_id AND id = @id AND health = 'broken' AND deleted_at IS NULL;

-- BreakDestination makes a healthy Destination Broken (C-11.FR-9, FR-18), probed first at @next_probe. No row when it
-- is Broken already or the Telegram pair changed. Compare the attempted address in the UPDATE
-- itself so PostgreSQL rechecks it after waiting for a concurrent save.
-- name: BreakDestination :one
UPDATE destinations
SET health = 'broken', broken_since = @now::timestamptz, broken_cause = @cause::text, broken_reason = @reason::text,
    next_probe_at = @next_probe::timestamptz
WHERE org_id = @org_id AND id = @id AND health = 'healthy'
  AND (type <> 'telegram' OR (
          connection_id IS NOT DISTINCT FROM sqlc.narg('telegram_connection_id')::bigint
      AND telegram_channel_chat_id IS NOT DISTINCT FROM nullif(@telegram_channel::bigint, 0)
      AND telegram_discussion_chat_id IS NOT DISTINCT FROM nullif(@telegram_discussion::bigint, 0)))
RETURNING public_id, name;

-- UpdateBrokenReason keeps a Broken Destination Broken with the error of its last failure as the reason, and its cause
-- when one is given.
-- name: UpdateBrokenReason :exec
UPDATE destinations
SET broken_reason = @reason::text, broken_cause = coalesce(sqlc.narg('cause')::text, broken_cause)
WHERE org_id = @org_id AND id = @id AND health = 'broken'
  AND (type <> 'telegram' OR (
          connection_id IS NOT DISTINCT FROM sqlc.narg('telegram_connection_id')::bigint
      AND telegram_channel_chat_id IS NOT DISTINCT FROM nullif(@telegram_channel::bigint, 0)
      AND telegram_discussion_chat_id IS NOT DISTINCT FROM nullif(@telegram_discussion::bigint, 0)));

-- ResetDestinationBudgets gives the pending deliveries and Thread replies of a recovered Destination a fresh Transient
-- budget. It runs in the recovery, while no other replica works the Destination's rows: the claims skip a Broken
-- Destination, so no transaction of another replica holds them and waits for the Destination's row in return. The one
-- statement of DropBrokenPageReplies may hold some of its Page replies meanwhile, which this waits for; it waits for
-- nothing itself, so that closes no cycle.
-- name: ResetDestinationBudgets :exec
WITH replies AS (
    UPDATE thread_replies r
    SET attempts = 0, first_failed_at = NULL
    WHERE r.org_id = @org_id AND r.destination_id = @destination_id AND r.state IN ('collecting', 'pending')
    RETURNING r.id
)
UPDATE deliveries d
SET attempts = 0, first_failed_at = NULL
WHERE d.org_id = @org_id AND d.destination_id = @destination_id AND d.state = 'pending';

-- ListPendingGroups lists the Alert Groups with a pending delivery to a Destination, whose delivery state a change of
-- its health turns into waiting or back, for their alert-group hints.
-- name: ListPendingGroups :many
SELECT DISTINCT g.public_id
FROM deliveries d
JOIN alert_groups g ON g.org_id = @org_id AND g.id = d.alert_group_id
WHERE d.org_id = @org_id AND d.destination_id = @destination_id AND d.state = 'pending';

-- MarkDestinationHealthy ends the Broken state of a Destination and tells whether it is deleted. No row when it is
-- healthy already. Worker results check the Telegram address under the lock.
-- A manual check already holds its own binding lock.
-- name: MarkDestinationHealthy :one
UPDATE destinations d
SET health = 'healthy', broken_since = NULL, broken_cause = NULL, broken_reason = NULL, next_probe_at = NULL
FROM (SELECT x.id, x.broken_since
      FROM destinations x
      WHERE x.org_id = @org_id AND x.id = @id AND x.health = 'broken'
        AND (NOT @check_telegram::boolean OR (
                x.connection_id IS NOT DISTINCT FROM sqlc.narg('telegram_connection_id')::bigint
            AND x.telegram_channel_chat_id IS NOT DISTINCT FROM nullif(@telegram_channel::bigint, 0)
            AND x.telegram_discussion_chat_id IS NOT DISTINCT FROM nullif(@telegram_discussion::bigint, 0)))
      FOR NO KEY UPDATE OF x) AS old
WHERE d.org_id = @org_id AND d.id = old.id
RETURNING d.public_id, d.name, old.broken_since::timestamptz AS was_broken_since,
          (d.deleted_at IS NOT NULL)::boolean AS deleted;

-- DropDueReplies drops the Thread replies of a recovered Destination that came due while it was Broken (C-11.FR-19).
-- name: DropDueReplies :exec
UPDATE thread_replies
SET state = 'dropped', lease_owner = NULL, lease_until = NULL
WHERE org_id = @org_id AND destination_id = @destination_id AND state IN ('collecting', 'pending')
  AND next_attempt_at <= @now::timestamptz;

-- WithholdResolvedUnpublished withholds, on a recovered Destination, the deliveries never published there whose Alert
-- Group resolved meanwhile (C-11.FR-19); those a Maintenance window holds wait for its release (C-34.FR-17).
-- name: WithholdResolvedUnpublished :exec
UPDATE deliveries d
SET state = 'withheld', lease_owner = NULL, lease_until = NULL, updated_at = @now
FROM alert_groups g
WHERE d.org_id = @org_id AND d.destination_id = @destination_id AND d.state = 'pending' AND d.published_at IS NULL
  AND d.held_by_storm_id IS NULL AND NOT d.held_by_maintenance AND g.org_id = @org_id AND g.id = d.alert_group_id
  AND g.status = 'resolved';

-- RecoverUnpublished makes the open Alert Groups never published on a recovered Destination due now: Loud when it is
-- firing at that moment and its Route lists new_alert_group then, Quiet otherwise (C-11.FR-19, C-36.FR-2 to FR-4);
-- those a Maintenance window holds wait for its release.
-- name: RecoverUnpublished :exec
UPDATE deliveries d
SET publication_loud = (g.status = 'firing' AND 'new_alert_group' = ANY(r.loud_events)), late_note = false,
    next_attempt_at = @now, updated_at = @now
FROM alert_groups g
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
WHERE d.org_id = @org_id AND d.destination_id = @destination_id AND d.state = 'pending' AND d.published_at IS NULL
  AND d.held_by_storm_id IS NULL AND NOT d.held_by_maintenance AND g.org_id = @org_id AND g.id = d.alert_group_id
  AND g.status <> 'resolved';

-- RecoverPublished makes the published Root messages of a recovered Destination due now: one edit to the current
-- state each (C-11.FR-19), except a new Publication past an edit window that Maintenance holds (C-34.FR-11).
-- name: RecoverPublished :exec
UPDATE deliveries
SET next_attempt_at = @now, updated_at = @now
WHERE org_id = @org_id AND destination_id = @destination_id AND state = 'pending' AND published_at IS NOT NULL
  AND held_by_storm_id IS NULL AND NOT held_by_maintenance;

-- ListDestinationHealth lists the health of each Destination that is not deleted, for muster_destination_broken.
-- name: ListDestinationHealth :many
SELECT public_id, health
FROM destinations
WHERE org_id = @org_id AND deleted_at IS NULL;

-- CountDeliveryQueues counts, per Destination that is not deleted, its pending deliveries that neither a Storm nor a
-- Maintenance window holds, its Thread replies due at @now and its pending outgoing webhook events, for
-- muster_delivery_queue. Those a window holds are due at 'infinity', past the range it counts (NextDeliveryWork). It
-- counts as ListDeliveryQueues of internal/systemstatus counts; a change of one changes the other.
-- name: CountDeliveryQueues :many
SELECT ds.public_id,
       ((SELECT count(*)
        FROM deliveries d
        WHERE d.org_id = ds.org_id AND d.destination_id = ds.id AND d.state = 'pending'
          AND d.next_attempt_at < 'infinity' AND d.held_by_storm_id IS NULL AND NOT d.held_by_maintenance)::bigint
       + (SELECT count(*)
          FROM thread_replies r
          WHERE r.org_id = ds.org_id AND r.destination_id = ds.id AND r.state IN ('collecting', 'pending')
            AND r.next_attempt_at <= @now::timestamptz)
       + (SELECT count(*)
          FROM webhook_events e
          WHERE e.org_id = ds.org_id AND e.destination_id = ds.id AND e.state = 'pending'))::bigint AS queued
FROM destinations ds
WHERE ds.org_id = @org_id AND ds.deleted_at IS NULL;

-- GetRetentionDetailsDays reads retention.alert_details, in days.
-- name: GetRetentionDetailsDays :one
SELECT retention_alert_details_days
FROM organizations
WHERE id = @org_id;

-- DeleteExpiredDeliveries deletes at most @batch_size deliveries of Alert Groups resolved before @cutoff and last
-- changed before it, their Thread replies by cascade (C-09.FR-16, C-11.FR-16), skipping the ones a worker still needs —
-- pending, under a lease that has not run out at the real time @real_now, or with a Thread reply still collecting or
-- pending — and rows another transaction holds. A lease that ran out, kept by a withheld Publication or by a replica
-- that stopped, holds nothing: no worker claims a delivery that is not pending. A delivery
-- that changed meanwhile is checked again on its new row: the Unresolve that makes it pending commits with the change
-- of its Alert Group. It walks deliveries_retention_idx by updated_at, whose rows before @cutoff are almost all
-- deleted, instead of every Alert Group resolved before @cutoff, whose summary rows stay for
-- retention.alert_group_summaries; a final edit after the resolution only defers its delivery by as long. The
-- deliveries of Storm summaries go with their Storms. The batch is chosen once, in a materialized CTE, as
-- PruneLinkRequests does: a subquery that a plan scans again for each deleted row skips the rows the statement already
-- deleted, as locked by itself, and takes more than the batch.
-- name: DeleteExpiredDeliveries :execrows
WITH doomed AS MATERIALIZED (
    SELECT d.id
    FROM deliveries d
    JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
    WHERE d.org_id = @org_id AND d.state <> 'pending'
      AND d.alert_group_id IS NOT NULL AND d.updated_at < @cutoff::timestamptz
      AND (d.lease_owner IS NULL OR d.lease_until <= @real_now::timestamptz)
      AND g.org_id = @org_id AND g.status = 'resolved'
      AND g.resolved_at < @cutoff::timestamptz
      AND NOT EXISTS (SELECT 1
                      FROM thread_replies r
                      WHERE r.org_id = @org_id AND r.delivery_id = d.id
                        AND r.state IN ('collecting', 'pending'))
    ORDER BY d.updated_at, d.id
    LIMIT @batch_size
    FOR UPDATE OF d SKIP LOCKED
)
DELETE FROM deliveries t
USING doomed x
WHERE t.org_id = @org_id AND t.id = x.id;

-- DeleteExpiredReplies deletes at most @batch_size Thread replies that are sent, dropped or not delivered and were
-- created before @cutoff, skipping rows another transaction holds. The batch is chosen once, in a materialized CTE, as
-- PruneLinkRequests does.
-- name: DeleteExpiredReplies :execrows
WITH doomed AS MATERIALIZED (
    SELECT r.id
    FROM thread_replies r
    WHERE r.org_id = @org_id AND r.state IN ('sent', 'dropped', 'not_delivered')
      AND r.created_at < @cutoff
    ORDER BY r.created_at, r.id
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED
)
DELETE FROM thread_replies t
USING doomed d
WHERE t.org_id = @org_id AND t.id = d.id;

-- Storms (C-11.FR-6; storms, timers kind storm_calm_check, deliveries.storm_id and held_by_storm_id).

-- CountRecentGroups counts the Alert Groups of a Route created after @since that no Maintenance window keeps back and
-- none kept back when they were created, the Storm count of the last minute: one created kept back counts toward no
-- Storm threshold (C-34.FR-12), even once a window's end released it, since a release never starts a Storm (C-11.FR-6).
-- name: CountRecentGroups :one
SELECT count(*)::bigint
FROM alert_groups
WHERE org_id = @org_id AND route_id = @route_id AND created_at > @since::timestamptz AND NOT kept_back
  AND NOT created_kept_back;

-- JoinStorm adds a new Alert Group to the active Storm of a Route, counting it Urgent when it is, and records it among
-- the Alert Groups the Storm counts. No row when the Route has no active Storm.
-- name: JoinStorm :one
WITH s AS (
    UPDATE storms
    SET alert_group_count = alert_group_count + 1,
        urgent_count      = urgent_count + CASE WHEN @urgent::boolean THEN 1 ELSE 0 END
    WHERE storms.org_id = @org_id AND storms.route_id = @route_id AND storms.ended_at IS NULL
    RETURNING id, org_id, started_at, alert_group_count, urgent_count
), m AS (
    INSERT INTO storm_alert_groups (org_id, storm_id, alert_group_id)
    SELECT s.org_id, s.id, @alert_group_id::bigint FROM s
    ON CONFLICT (storm_id, alert_group_id) DO NOTHING
)
SELECT s.id, s.started_at, s.alert_group_count, s.urgent_count FROM s;

-- StartStorm starts the Storm of a Route with the Alert Group that started it, recorded as the first Alert Group the
-- Storm counts. No row when another transaction started one first.
-- name: StartStorm :one
WITH s AS (
    INSERT INTO storms (org_id, route_id, started_at, alert_group_count, urgent_count)
    VALUES (@org_id, @route_id, @now, 1, CASE WHEN @urgent::boolean THEN 1 ELSE 0 END)
    ON CONFLICT (route_id) WHERE ended_at IS NULL DO NOTHING
    RETURNING id, org_id, started_at, alert_group_count, urgent_count
), m AS (
    INSERT INTO storm_alert_groups (org_id, storm_id, alert_group_id)
    SELECT s.org_id, s.id, @alert_group_id::bigint FROM s
)
SELECT s.id, s.started_at, s.alert_group_count, s.urgent_count FROM s;

-- SetStormTimer sets the deadline of the calm check of a Storm, free of any lease.
-- name: SetStormTimer :exec
INSERT INTO timers (org_id, storm_id, kind, deadline, created_at, updated_at)
VALUES (@org_id, @storm_id::bigint, 'storm_calm_check', @deadline, @now, @now)
ON CONFLICT (storm_id, kind) WHERE storm_id IS NOT NULL
DO UPDATE SET deadline = excluded.deadline, lease_owner = NULL, lease_until = NULL, attempts = 0,
              updated_at = excluded.updated_at;

-- EnsureStormSummary creates the Storm summary of a Storm in a Destination when it is missing, Loud at its first
-- Publication, and locks it either way. One that left the Destination — retired or withheld when the Destination left
-- the reach of the Route's Alert Groups during the Storm — is published there afresh: its message, its Thread and its
-- desired hash are cleared as RejoinDelivery clears them, so that the caller stores its Desired state again, and it
-- starts with a fresh Transient budget as there (C-11.FR-8); Loud only when it was never published, its first
-- Publication (C-11.FR-6), and Quiet otherwise, as a change of configuration publishes (ADR-0018).
-- name: EnsureStormSummary :one
INSERT INTO deliveries (org_id, destination_id, storm_id, state, urgent, publication_loud, next_attempt_at, created_at,
                        updated_at)
VALUES (@org_id, @destination_id, @storm_id, 'pending', false, true, @now, @now, @now)
ON CONFLICT (storm_id, destination_id) WHERE storm_id IS NOT NULL
DO UPDATE SET updated_at             = deliveries.updated_at,
              state                  = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN 'pending'
                                            ELSE deliveries.state END,
              message_id             = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN NULL
                                            ELSE deliveries.message_id END,
              message_url            = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN NULL
                                            ELSE deliveries.message_url END,
              published_at           = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN NULL
                                            ELSE deliveries.published_at END,
              publication_started_at = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN NULL
                                            ELSE deliveries.publication_started_at END,
              actual_version         = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN NULL
                                            ELSE deliveries.actual_version END,
              actual_hash            = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN NULL
                                            ELSE deliveries.actual_hash END,
              actual_status          = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN NULL
                                            ELSE deliveries.actual_status END,
              past_edit_window       = deliveries.past_edit_window AND deliveries.state NOT IN ('retired', 'withheld'),
              thread_state           = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN 'none'
                                            ELSE deliveries.thread_state END,
              thread_anchor_id       = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN NULL
                                            ELSE deliveries.thread_anchor_id END,
              republication_started_at = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN NULL
                                              ELSE deliveries.republication_started_at END,
              desired_hash           = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN NULL
                                            ELSE deliveries.desired_hash END,
              publication_loud       = CASE WHEN deliveries.state IN ('retired', 'withheld')
                                                THEN deliveries.published_at IS NULL
                                            ELSE deliveries.publication_loud END,
              response_values        = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN '{}'
                                            ELSE deliveries.response_values END,
              thread_opened          = deliveries.thread_opened AND deliveries.state NOT IN ('retired', 'withheld'),
              thread_chain_last_id   = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN NULL
                                            ELSE deliveries.thread_chain_last_id END,
              late_note              = deliveries.late_note AND deliveries.state NOT IN ('retired', 'withheld'),
              republished_after_delete = deliveries.republished_after_delete
                                         AND deliveries.state NOT IN ('retired', 'withheld'),
              desired_retire         = deliveries.desired_retire AND deliveries.state NOT IN ('retired', 'withheld'),
              attempts               = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN 0
                                            ELSE deliveries.attempts END,
              first_failed_at        = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN NULL
                                            ELSE deliveries.first_failed_at END,
              last_error_class       = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN NULL
                                            ELSE deliveries.last_error_class END,
              last_error             = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN NULL
                                            ELSE deliveries.last_error END,
              next_attempt_at        = CASE WHEN deliveries.state IN ('retired', 'withheld') THEN @now
                                            ELSE deliveries.next_attempt_at END
RETURNING id, desired_hash;

-- ListStormSummaries lists the Storm summaries of a Storm, in every Destination it reached, with the Destination, its
-- type and its public_id.
-- name: ListStormSummaries :many
SELECT d.id, d.desired_hash, d.destination_id, ds.type AS destination_type, ds.public_id AS destination_public_id,
       d.state
FROM deliveries d
JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
WHERE d.org_id = @org_id AND d.storm_id = @storm_id::bigint
ORDER BY d.id;

-- ReleaseHeld lets an Alert Group a Storm holds be published at once: it became Urgent. A release that a change of
-- configuration made — a raised Minimum severity — publishes Quietly (@loud false) and marks the Publication as made by
-- configuration, which starts no Escalation chain (published_by_configuration); one that an Alert made keeps the
-- loudness the delivery was created with. One that a Maintenance window holds too stays held, due at 'infinity', until
-- the window's release (C-34.FR-11), here and in ReleaseHeldOpen.
-- name: ReleaseHeld :exec
UPDATE deliveries
SET held_by_storm_id = NULL, publication_loud = (publication_loud AND @loud::boolean),
    published_by_configuration = NOT @loud::boolean,
    next_attempt_at = CASE WHEN held_by_maintenance THEN next_attempt_at ELSE @now END, updated_at = @now
WHERE org_id = @org_id AND id = @id AND held_by_storm_id IS NOT NULL;

-- LockStorm reads, and locks, a Storm that has not ended, with the public_id and Storm threshold of its Route. The
-- Route's row is not locked, so a lock that waited for a save of the Route still reads the Route as it was before: the
-- end of the Storm reads the name and the language the summaries show again, in a statement of its own
-- (GetRouteDelivery).
-- name: LockStorm :one
SELECT s.id, s.route_id, s.started_at, s.calm_since, s.alert_group_count, s.urgent_count, r.public_id AS route_public_id,
       r.storm_threshold
FROM storms s
JOIN routes r ON r.org_id = s.org_id AND r.id = s.route_id
WHERE s.org_id = @org_id AND s.id = @id AND s.ended_at IS NULL
FOR NO KEY UPDATE OF s;

-- GetStormRankTime is when the @rank-th most recent Alert Group of a Route created after @floor that no Maintenance
-- window keeps back was created: one more than the Storm threshold, so that the count of the last minute fell to the
-- threshold one minute after it. The Alert Groups kept back, or created so, count toward no Storm (C-34.FR-12), here
-- as in CountRecentGroups, so those created while the Storm runs do not keep it from calming, released or not.
-- name: GetStormRankTime :one
SELECT x.created_at
FROM (SELECT g.created_at, row_number() OVER (ORDER BY g.created_at DESC, g.id DESC) AS n
      FROM alert_groups g
      WHERE g.org_id = @org_id AND g.route_id = @route_id AND g.created_at > @floor::timestamptz
        AND NOT g.kept_back AND NOT g.created_kept_back) AS x
WHERE x.n = @rank::bigint;

-- SetStormCalmSince records since when the count of a Storm stayed at or below the threshold, null while it does not.
-- name: SetStormCalmSince :exec
UPDATE storms
SET calm_since = sqlc.narg('calm_since')::timestamptz
WHERE org_id = @org_id AND id = @id;

-- CountHeldOpen counts the open Alert Groups a Storm holds, which its end publishes.
-- name: CountHeldOpen :one
SELECT count(DISTINCT d.alert_group_id)::bigint
FROM deliveries d
JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
WHERE d.org_id = @org_id AND d.held_by_storm_id = @storm_id::bigint AND d.state = 'pending'
  AND g.status <> 'resolved';

-- ReleaseHeldOpen publishes the open Alert Groups a Storm held, Loud as @loud, within the limiters (C-11.FR-6), as
-- Publications that start the Escalation chains, whatever released them before (published_by_configuration). It locks
-- the held deliveries by Alert Group, then by Destination, the order of Enqueue and of the re-render after a rotation.
-- name: ReleaseHeldOpen :exec
UPDATE deliveries d
SET held_by_storm_id = NULL, publication_loud = @loud::boolean, published_by_configuration = false,
    next_attempt_at = CASE WHEN d.held_by_maintenance THEN d.next_attempt_at ELSE @now END, updated_at = @now
FROM (SELECT x.id
      FROM deliveries x
      JOIN alert_groups g ON g.org_id = x.org_id AND g.id = x.alert_group_id
      WHERE x.org_id = @org_id AND x.held_by_storm_id = @storm_id::bigint AND g.status <> 'resolved'
      ORDER BY x.alert_group_id, x.destination_id
      FOR NO KEY UPDATE OF x) AS held
WHERE d.org_id = @org_id AND d.id = held.id;

-- WithholdHeldResolved withholds the Alert Groups a Storm held that resolved meanwhile: never published. It returns
-- their public_ids, once per delivery, for their alert-group hints. It locks the held deliveries in the order of
-- ReleaseHeldOpen.
-- name: WithholdHeldResolved :many
UPDATE deliveries d
SET held_by_storm_id = NULL, state = 'withheld', updated_at = @now
FROM (SELECT x.id, g.public_id
      FROM deliveries x
      JOIN alert_groups g ON g.org_id = x.org_id AND g.id = x.alert_group_id
      WHERE x.org_id = @org_id AND x.held_by_storm_id = @storm_id::bigint AND x.state = 'pending'
        AND g.status = 'resolved'
      ORDER BY x.alert_group_id, x.destination_id
      FOR NO KEY UPDATE OF x) AS held
WHERE d.org_id = @org_id AND d.id = held.id
RETURNING held.public_id;

-- QuietStormSummaries makes the Storm summaries of a Storm that were never published Quiet: a summary first published
-- after its Storm ended announces nothing new.
-- name: QuietStormSummaries :exec
UPDATE deliveries
SET publication_loud = false, updated_at = @now
WHERE org_id = @org_id AND storm_id = @storm_id::bigint AND published_at IS NULL;

-- LockActiveStorm reads the active Storm of a Route and locks it FOR SHARE until the transaction ends, for a change of
-- the Route's Destinations before it writes any delivery: the deliveries it holds for the Storm then commit before a
-- calm check, which locks the Storm FOR NO KEY UPDATE, ends it, and a Storm the calm check ended meanwhile is no row.
-- name: LockActiveStorm :one
SELECT id, started_at, alert_group_count, urgent_count
FROM storms
WHERE org_id = @org_id AND route_id = @route_id AND ended_at IS NULL
FOR SHARE;

-- RetireStormSummary ends the Storm summary of the active Storm of a Route in a Destination that left it, once no
-- open Alert Group of the Route has a delivery there that is kept current: retired when published there, withheld
-- otherwise; it receives nothing more.
-- name: RetireStormSummary :exec
UPDATE deliveries d
SET state = CASE WHEN d.published_at IS NULL THEN 'withheld' ELSE 'retired' END, updated_at = @now
FROM storms s
WHERE d.org_id = @org_id AND d.destination_id = @destination_id AND d.storm_id = s.id AND s.org_id = @org_id
  AND s.route_id = @route_id AND s.ended_at IS NULL AND d.state NOT IN ('withheld', 'deleted_in_messenger', 'retired')
  AND NOT EXISTS (SELECT 1
                  FROM deliveries x
                  JOIN alert_groups g ON g.org_id = x.org_id AND g.id = x.alert_group_id
                  WHERE x.org_id = @org_id AND x.destination_id = @destination_id AND g.route_id = @route_id
                    AND g.status <> 'resolved' AND NOT x.desired_retire
                    AND x.state NOT IN ('withheld', 'deleted_in_messenger', 'retired'));

-- EndStorm ends a Storm.
-- name: EndStorm :exec
UPDATE storms
SET ended_at = @now::timestamptz, calm_since = coalesce(calm_since, sqlc.narg('calm_since')::timestamptz)
WHERE org_id = @org_id AND id = @id AND ended_at IS NULL;

-- ListStormActivity lists the Routes that are not deleted with whether a Storm is active, for muster_storm_active.
-- name: ListStormActivity :many
SELECT r.public_id,
       EXISTS (SELECT 1
               FROM storms s
               WHERE s.org_id = r.org_id AND s.route_id = r.id AND s.ended_at IS NULL)::boolean AS active
FROM routes r
WHERE r.org_id = @org_id AND r.deleted_at IS NULL;

-- Destinations joining and leaving Routes, and deleted Destinations (C-11.FR-14, C-09.FR-19, C-11.FR-20).

-- ListWebhookTeams lists the Teams whose entries could keep a removed webhook on a resolved Alert
-- Group. Share their membership locks too before checking the remaining entries, in the same order.
-- name: ListWebhookTeams :many
SELECT DISTINCT td.team_id
FROM team_destinations td
JOIN destinations d ON d.org_id = td.org_id AND d.id = td.destination_id
WHERE td.org_id = @org_id AND td.destination_id = ANY(@removed::bigint[])
  AND d.type = 'webhook' AND d.deleted_at IS NULL
  AND EXISTS (SELECT 1 FROM alert_group_teams t
              JOIN alert_groups g ON g.org_id = t.org_id AND g.id = t.alert_group_id
              WHERE t.org_id = td.org_id AND t.team_id = td.team_id AND g.route_id = @route_id AND g.status = 'resolved')
ORDER BY td.team_id;

-- RemoveRouteWebhookReach stops events even on resolved Alert Groups. Restrict the check to removed
-- entries and, when delivery to Teams stops, entries of those Teams. A different entry still naming
-- a Destination keeps it regardless of condition. An old event or delivery can be the only evidence
-- of membership until retention records the pair.
-- name: RemoveRouteWebhookReach :exec
INSERT INTO webhook_reach (org_id, alert_group_id, destination_id, active)
SELECT g.org_id, g.id, d.id, false
FROM alert_groups g
JOIN LATERAL (
    SELECT unnest(@removed::bigint[]) AS destination_id
    UNION
    SELECT td.destination_id FROM alert_group_teams t
    JOIN team_destinations td ON td.org_id = t.org_id AND td.team_id = t.team_id
    WHERE @teams_off::boolean AND t.org_id = g.org_id AND t.alert_group_id = g.id
) removed ON true
JOIN destinations d ON d.org_id = g.org_id AND d.id = removed.destination_id
LEFT JOIN webhook_reach h ON h.org_id = g.org_id AND h.alert_group_id = g.id AND h.destination_id = d.id
WHERE g.org_id = @org_id AND g.route_id = @route_id
  AND d.type = 'webhook' AND d.deleted_at IS NULL
  AND coalesce(h.active, EXISTS (SELECT 1 FROM webhook_events e
                               WHERE e.org_id = g.org_id AND e.alert_group_id = g.id AND e.destination_id = d.id
                                 AND e.event <> 'escalation_webhook')
                          OR EXISTS (SELECT 1 FROM deliveries x
                                     WHERE x.org_id = g.org_id AND x.alert_group_id = g.id AND x.destination_id = d.id))
  AND NOT EXISTS (SELECT 1 FROM route_destinations rd
                  WHERE rd.org_id = g.org_id AND rd.route_id = g.route_id AND rd.destination_id = d.id)
  AND NOT EXISTS (SELECT 1 FROM alert_group_teams a
                  JOIN team_destinations td ON td.org_id = a.org_id AND td.team_id = a.team_id
                  WHERE @to_teams::boolean AND a.org_id = g.org_id AND a.alert_group_id = g.id AND td.destination_id = d.id)
ORDER BY g.id, d.id
ON CONFLICT (alert_group_id, org_id, destination_id) DO UPDATE
SET active = false
WHERE webhook_reach.org_id = @org_id AND webhook_reach.active;

-- ListOpenGroupsOfRoute lists the open Alert Groups of a Route, as delivery renders them, in id order, with their
-- Severity level, their Teams by id, deleted ones included, and whether the active Storm @storm_id of the Route,
-- started at @storm_started, holds it: not Urgent, and created since the Storm started or held by it in another
-- Destination. held is false when there is no Storm. kept_back is whether a Maintenance window keeps it back and
-- unpublished whether its first Publication is still to come (C-34.FR-11).
-- name: ListOpenGroupsOfRoute :many
SELECT g.id, g.public_id, g.number, g.title, g.status, g.urgent, g.severity_level, g.kept_back,
       (g.first_published_at IS NULL)::boolean AS unpublished,
       coalesce((SELECT array_agg(t.team_id ORDER BY t.team_id)
                 FROM alert_group_teams t
                 WHERE t.org_id = g.org_id AND t.alert_group_id = g.id), '{}')::bigint[] AS team_ids,
       coalesce(NOT g.urgent AND sqlc.narg('storm_id')::bigint IS NOT NULL
                AND (g.created_at >= sqlc.narg('storm_started')::timestamptz
                     OR EXISTS (SELECT 1
                                FROM deliveries h
                                WHERE h.org_id = g.org_id AND h.alert_group_id = g.id
                                  AND h.held_by_storm_id = sqlc.narg('storm_id')::bigint)), false)::boolean AS held
FROM alert_groups g
WHERE g.org_id = @org_id AND g.route_id = @route_id AND g.status <> 'resolved'
ORDER BY g.id;

-- ListGroupTeams lists the Teams of an Alert Group by id, deleted ones included.
-- name: ListGroupTeams :many
SELECT team_id
FROM alert_group_teams
WHERE org_id = @org_id AND alert_group_id = @alert_group_id
ORDER BY team_id;

-- ListEntryDeliveries lists the deliveries of the Alert Groups, with their state, whether their final edit waits and
-- the entries that reached them, by Alert Group and Destination (C-26.FR-6): what a change of the Destinations of a
-- Route or a Team publishes again or gives the final edit.
-- name: ListEntryDeliveries :many
SELECT id, alert_group_id::bigint AS alert_group_id, destination_id, state, desired_retire, entries
FROM deliveries
WHERE org_id = @org_id AND alert_group_id = ANY(@alert_group_ids::bigint[])
ORDER BY alert_group_id, destination_id;

-- AppendDeliveryEntries appends to the entries of a delivery the @entries it does not hold yet, each Route or Team
-- once (C-26.FR-3): the entries that still name its Destination after one that reached it was taken away.
-- name: AppendDeliveryEntries :exec
UPDATE deliveries
SET entries = entries || coalesce((SELECT jsonb_agg(e.value)
                                   FROM jsonb_array_elements(@entries::jsonb) AS e
                                   WHERE NOT deliveries.entries @> jsonb_build_array(e.value - 'severity_condition')),
                                  '[]'::jsonb)
WHERE org_id = @org_id AND id = @id;

-- RejoinDelivery makes the delivery of an open Alert Group in a Destination that joins its Route current again: one
-- that left (retired) or was never published there (withheld) is published afresh, Quiet as @loud, held by the active
-- Storm @held_by_storm_id when one holds the Alert Group, its earlier release by configuration forgotten
-- (published_by_configuration), with a fresh Transient budget: the attempts and the last error of a Transient error
-- counted before it left are forgotten, so that time spent away does not count against delivery.transient_budget; one
-- whose final edit still waits keeps its Root message and its budget and is edited to the current state instead, at
-- once, or when it waits out the backoff of a counted Transient error (attempts > 0) at that time or a later wait set
-- since (C-11.FR-8). One published afresh is not held by a Maintenance window: the change of its Desired state that
-- follows holds it while its Alert Group is kept back, and the worker holds it if none does (C-34.FR-11); a withheld
-- one loses the reason it was withheld for (withheld_reason, C-34.FR-17), and one published afresh the mark of a
-- first Publication at a release (published_after_maintenance_at, C-34.FR-18), which its new Root message is not.
-- name: RejoinDelivery :execrows
UPDATE deliveries
SET message_id               = CASE WHEN state IN ('retired', 'withheld') THEN NULL ELSE message_id END,
    message_url              = CASE WHEN state IN ('retired', 'withheld') THEN NULL ELSE message_url END,
    published_at             = CASE WHEN state IN ('retired', 'withheld') THEN NULL ELSE published_at END,
    response_values          = CASE WHEN state IN ('retired', 'withheld') THEN '{}' ELSE response_values END,
    thread_opened            = thread_opened AND state NOT IN ('retired', 'withheld'),
    actual_version           = CASE WHEN state IN ('retired', 'withheld') THEN NULL ELSE actual_version END,
    actual_hash              = CASE WHEN state IN ('retired', 'withheld') THEN NULL ELSE actual_hash END,
    actual_status            = CASE WHEN state IN ('retired', 'withheld') THEN NULL ELSE actual_status END,
    past_edit_window         = past_edit_window AND state NOT IN ('retired', 'withheld'),
    thread_state             = CASE WHEN state IN ('retired', 'withheld') THEN 'none' ELSE thread_state END,
    thread_anchor_id         = CASE WHEN state IN ('retired', 'withheld') THEN NULL ELSE thread_anchor_id END,
    thread_chain_last_id     = CASE WHEN state IN ('retired', 'withheld') THEN NULL ELSE thread_chain_last_id END,
    telegram_thread_revision = telegram_thread_revision + CASE WHEN thread_state <> 'none' THEN 1 ELSE 0 END,
    publication_started_at   = CASE WHEN state IN ('retired', 'withheld') THEN NULL ELSE publication_started_at END,
    republication_started_at = CASE WHEN state IN ('retired', 'withheld') THEN NULL ELSE republication_started_at END,
    publication_loud         = CASE WHEN state IN ('retired', 'withheld') THEN @loud::boolean ELSE publication_loud END,
    published_by_configuration = published_by_configuration AND state NOT IN ('retired', 'withheld'),
    republished_after_delete = CASE WHEN state IN ('retired', 'withheld') THEN false ELSE republished_after_delete END,
    late_note                = false,
    desired_retire           = false,
    configuration_only       = false,
    held_by_storm_id         = CASE WHEN state IN ('retired', 'withheld') THEN sqlc.narg('held_by_storm_id')::bigint END,
    held_by_maintenance      = held_by_maintenance AND state NOT IN ('retired', 'withheld'),
    withheld_reason          = NULL,
    published_after_maintenance_at = CASE
                                         WHEN state IN ('retired', 'withheld') THEN NULL
                                         ELSE published_after_maintenance_at
                                     END,
    attempts                 = CASE WHEN state IN ('retired', 'withheld') THEN 0 ELSE attempts END,
    first_failed_at          = CASE WHEN state IN ('retired', 'withheld') THEN NULL ELSE first_failed_at END,
    last_error_class         = CASE WHEN state IN ('retired', 'withheld') THEN NULL ELSE last_error_class END,
    last_error               = CASE WHEN state IN ('retired', 'withheld') THEN NULL ELSE last_error END,
    state                    = 'pending',
    next_attempt_at          = CASE
                                   WHEN state = 'pending' AND attempts > 0 THEN greatest(next_attempt_at, @now)
                                   ELSE @now
                               END,
    updated_at               = @now
WHERE org_id = @org_id AND alert_group_id = @alert_group_id::bigint AND destination_id = @destination_id
  AND (state IN ('retired', 'withheld') OR desired_retire);

-- RetireDeliveries gives deliveries of open Alert Groups whose Destination no entry names any more their final edit
-- (C-11.FR-14, C-26.FR-6): a published Root message is edited once more, and one never published there is withheld.
-- The final edit is due at once, or, for a delivery that waits out the backoff of a counted Transient error
-- (attempts > 0), at that time or a later wait set since (C-11.FR-8), as in RetireGroupDeliveries and
-- RetireDestinationDeliveries; one that a Maintenance window held, due at 'infinity', is due at once. It returns the
-- deliveries it changed; one that ended meanwhile is left as it is.
-- name: RetireDeliveries :many
UPDATE deliveries
SET state            = CASE WHEN published_at IS NULL AND publication_started_at IS NULL THEN 'withheld' ELSE 'pending' END,
    desired_retire   = NOT (published_at IS NULL AND publication_started_at IS NULL),
    configuration_only = false,
    held_by_storm_id = NULL,
    held_by_maintenance = false,
    next_attempt_at  = CASE
                           WHEN state = 'pending' AND attempts > 0 AND NOT held_by_maintenance
                                AND NOT (published_at IS NULL AND publication_started_at IS NULL)
                               THEN greatest(next_attempt_at, @now)
                           ELSE @now
                       END,
    updated_at       = @now
WHERE org_id = @org_id AND id = ANY(@ids::bigint[]) AND NOT desired_retire
  AND state NOT IN ('withheld', 'deleted_in_messenger', 'retired')
RETURNING id;

-- RetireGroupDeliveries gives the deliveries of an Alert Group in the Destinations other than @keep their final edit:
-- it moved to a Route they are not Destinations of (C-09.FR-19). The final edit is due as in RetireDeliveries, so an
-- Alert Group that moves back and forth does not cut short the backoff of a Transient error.
-- name: RetireGroupDeliveries :many
UPDATE deliveries
SET state            = CASE WHEN published_at IS NULL AND publication_started_at IS NULL THEN 'withheld' ELSE 'pending' END,
    desired_retire   = NOT (published_at IS NULL AND publication_started_at IS NULL),
    configuration_only = false,
    held_by_storm_id = NULL,
    held_by_maintenance = false,
    next_attempt_at  = CASE
                           WHEN state = 'pending' AND attempts > 0 AND NOT held_by_maintenance
                                AND NOT (published_at IS NULL AND publication_started_at IS NULL)
                               THEN greatest(next_attempt_at, @now)
                           ELSE @now
                       END,
    updated_at       = @now
WHERE org_id = @org_id AND alert_group_id = @alert_group_id::bigint AND destination_id <> ALL(@keep::bigint[])
  AND state NOT IN ('withheld', 'deleted_in_messenger', 'retired')
RETURNING id;

-- RetireDestinationDeliveries gives the deliveries of the open Alert Groups in a deleted Destination their final edit,
-- due as in RetireDeliveries.
-- name: RetireDestinationDeliveries :many
UPDATE deliveries d
SET state            = CASE WHEN d.published_at IS NULL AND d.publication_started_at IS NULL THEN 'withheld' ELSE 'pending' END,
    desired_retire   = NOT (d.published_at IS NULL AND d.publication_started_at IS NULL),
    configuration_only = false,
    held_by_storm_id = NULL,
    held_by_maintenance = false,
    next_attempt_at  = CASE
                           WHEN d.state = 'pending' AND d.attempts > 0 AND NOT d.held_by_maintenance
                                AND NOT (d.published_at IS NULL AND d.publication_started_at IS NULL)
                               THEN greatest(d.next_attempt_at, @now)
                           ELSE @now
                       END,
    updated_at       = @now
FROM alert_groups g
WHERE d.org_id = @org_id AND d.destination_id = @destination_id AND g.org_id = @org_id AND g.id = d.alert_group_id
  AND g.status <> 'resolved' AND d.state NOT IN ('withheld', 'deleted_in_messenger', 'retired')
RETURNING d.id;

-- SettleDestinationLeftovers ends the other deliveries of a deleted Destination without a call: the pending ones of
-- resolved Alert Groups, and its Storm summaries, which the end of their Storm would otherwise edit again; retired when
-- published there, withheld otherwise.
-- name: SettleDestinationLeftovers :exec
UPDATE deliveries d
SET state            = CASE WHEN d.published_at IS NULL THEN 'withheld' ELSE 'retired' END,
    desired_retire   = false,
    held_by_storm_id = NULL,
    held_by_maintenance = false,
    updated_at       = @now
WHERE d.org_id = @org_id AND d.destination_id = @destination_id AND NOT d.desired_retire
  AND (d.state = 'pending' OR (d.storm_id IS NOT NULL AND d.state NOT IN ('withheld', 'deleted_in_messenger', 'retired')))
  AND NOT EXISTS (SELECT 1
                  FROM alert_groups g
                  WHERE g.org_id = d.org_id AND g.id = d.alert_group_id AND g.status <> 'resolved');

-- DropDeliveryReplies drops the Thread replies still to be sent of deliveries that get their final edit.
-- name: DropDeliveryReplies :exec
UPDATE thread_replies
SET state = 'dropped', lease_owner = NULL, lease_until = NULL
WHERE org_id = @org_id AND delivery_id = ANY(@delivery_ids::bigint[]) AND state IN ('collecting', 'pending');

-- DropDestinationReplies drops the Thread replies still to be sent of a deleted Destination.
-- name: DropDestinationReplies :exec
UPDATE thread_replies
SET state = 'dropped', lease_owner = NULL, lease_until = NULL
WHERE org_id = @org_id AND destination_id = @destination_id AND state IN ('collecting', 'pending');

-- RetireLeased makes a leased delivery of a deleted Destination that was never published there a final edit
-- (C-11.FR-14): withheld when its Publication never succeeded, edited to the final state when it may exist. A
-- Maintenance window's hold ends with it, as in the other retirements, so that no final edit waits for a release.
-- name: RetireLeased :exec
UPDATE deliveries
SET desired_retire = true, held_by_storm_id = NULL, held_by_maintenance = false, updated_at = @now
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text;

-- RecordRetired records the final edit of a delivery, or a Root message found deleted at it: the row is retired,
-- keeps the link to its last message and receives nothing more; one withheld or deleted in the messenger while the
-- call was in flight stays so. One that its Destination joined again while the call was in flight (RejoinDelivery
-- cleared desired_retire) is not retired: its Root message shows the final edit, so it stays pending, due now, without
-- an actual state, and the next call edits it back to the current state. The final edit carries no buttons, so no key
-- is actual any more. No row when the lease went to another replica.
-- name: RecordRetired :one
UPDATE deliveries
SET state = CASE
                WHEN state IN ('withheld', 'deleted_in_messenger') THEN state
                WHEN desired_retire THEN 'retired'
                ELSE 'pending'
            END,
    actual_hash = CASE WHEN desired_retire OR state IN ('withheld', 'deleted_in_messenger') THEN actual_hash END,
    actual_status = CASE WHEN desired_retire OR state IN ('withheld', 'deleted_in_messenger') THEN actual_status END,
    next_attempt_at = CASE
                          WHEN desired_retire OR state IN ('withheld', 'deleted_in_messenger') THEN next_attempt_at
                          ELSE @now::timestamptz
                      END,
    desired_retire = false, attempts = 0, first_failed_at = NULL, last_error_class = NULL,
    actual_button_key_id = NULL, republication_started_at = NULL,
    last_error = NULL, last_delivered_at = @now::timestamptz, lease_owner = NULL, lease_until = NULL,
    updated_at = @now::timestamptz
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text
RETURNING id;

-- WithholdLeased withholds a leased delivery whose Destination left before it was ever published there.
-- name: WithholdLeased :exec
UPDATE deliveries
SET state = 'withheld', desired_retire = false, lease_owner = NULL, lease_until = NULL, updated_at = @now
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text;

-- HoldLeased holds a new message whose Alert Group @alert_group_id a Maintenance window keeps back, pending and
-- due at 'infinity', for the release (C-34.FR-11). A published Root message past its bridge's edit window keeps
-- that flag, so the release follows the same rule even if the bridge's info is unavailable. It also holds a delivery
-- that no change of its Desired state held, such as one published afresh in a Destination its Route joined, or one the
-- worker read as kept back. It reads kept_back again, under a lock of the Alert Group FOR SHARE taken before the
-- delivery's (the materialized CTE, which the update of the delivery waits for), in a transaction of its own that
-- holds nothing before it: the dispatcher's order, the Alert Group and then its deliveries (worker.go). So a release
-- in flight, which holds the Alert Group FOR NO KEY UPDATE until it commits, is waited for, and then read: the
-- delivery is not held, as it would stay held forever when the release cleared the holds before this one; and a
-- release that comes after waits for this hold to commit and clears it. Not kept back any more, the delivery is
-- released as it is, its hold ended, due no later than @now, for the next claim to publish. held says whether it
-- holds it; no row when the lease went to another replica.
-- name: HoldLeased :one
WITH g AS MATERIALIZED (
    SELECT x.kept_back
    FROM alert_groups x
    WHERE x.org_id = @org_id AND x.id = @alert_group_id::bigint
    FOR SHARE
), k AS (
    SELECT coalesce((SELECT g.kept_back FROM g), false) AS kept
)
UPDATE deliveries d
SET held_by_maintenance = k.kept,
    past_edit_window    = d.past_edit_window OR @past_edit_window::boolean,
    next_attempt_at     = CASE
                              WHEN k.kept THEN 'infinity'::timestamptz
                              ELSE least(d.next_attempt_at, @now::timestamptz)
                          END,
    lease_owner         = NULL,
    lease_until         = NULL,
    updated_at          = @now::timestamptz
FROM k
WHERE d.org_id = @org_id AND d.id = @id AND d.lease_owner = @owner::text
RETURNING d.held_by_maintenance AS held;

-- GetMaintenanceUntil is the end of the keeping back of an Alert Group by the Maintenance windows that keep it back,
-- as its Root messages show it (C-34.FR-11): by object type, the earliest of the latest ends of the windows of each
-- object — a window of a Route keeps it back while one of the Route's is active, one of an Integration or a Team only
-- while every Integration or Team of its Alerts is in a window — and the latest of those; the zero time when none
-- keeps it back. It locks nothing: the dispatcher's KeepBack.Decide read the windows under their locks in the same
-- transaction.
-- name: GetMaintenanceUntil :one
SELECT coalesce(max(o.ends_at), '0001-01-01 00:00:00+00')::timestamptz AS until
FROM (SELECT b.object_type, min(b.ends_at) AS ends_at
      FROM (SELECT w.object_type, coalesce(w.integration_id, w.route_id, w.team_id) AS object_id,
                   max(w.ends_at) AS ends_at
            FROM alert_group_maintenance_windows gw
            JOIN maintenance_windows w ON w.org_id = gw.org_id AND w.id = gw.maintenance_window_id
            WHERE gw.org_id = @org_id AND gw.alert_group_id = @alert_group_id
            GROUP BY w.object_type, coalesce(w.integration_id, w.route_id, w.team_id)) b
      GROUP BY b.object_type) o;

-- ReleaseMaintenance is the release of the Alert Group @alert_group_id that no Maintenance window keeps back any more
-- (C-34.FR-17 to FR-19), one statement on every delivery of it, run by Enqueue in the dispatcher's transaction after the
-- Alert Group's lock, the membership locks and the Route's Storm, and before it locks any delivery (schema.md,
-- held_by_maintenance): it locks them in Destination order, the order of Enqueue, ends every hold of a window and makes
-- each held delivery due at @now, so that no delivery that is not held stays due at 'infinity'. A delivery never
-- published there, and whose Publication never started, of an Alert Group that resolved while kept back (@resolved) is
-- withheld with the reason resolved_in_maintenance, never to be published, and leaves any Storm (C-34.FR-17). One never
-- published of an open Alert Group never published before (@publish) is part of its first Publication: @loud as its
-- maintenance_ended, a Publication that starts the Escalation chains (not published_by_configuration), held by the
-- Route's active Storm @held_by_storm_id, null when there is none or the Alert Group is Urgent, as the Storm holds any
-- Alert Group that is not Urgent (C-11.FR-6), and marked with @published_after, the end of the window that released it
-- or '-infinity' for a mark without a time (C-34.FR-18). The deliveries of an Alert Group published before only lose
-- their hold (C-34.FR-19). A held delivery, and one the release publishes, kept the receipt of the Snapshot that last
-- changed it while held (desired_received_at), the window's length behind its call: the release gives it the receipt
-- of the Snapshot behind the release, @received_at, null for a window's moment, a timer or a person's change, so that
-- muster_delivery_latency_seconds observes only a release that a Snapshot made, from that Snapshot (NFR-2).
-- name: ReleaseMaintenance :exec
UPDATE deliveries d
SET held_by_maintenance            = false,
    next_attempt_at                = CASE WHEN d.held_by_maintenance THEN @now::timestamptz ELSE d.next_attempt_at END,
    desired_received_at            = CASE
                                         WHEN d.held_by_maintenance OR r.publish
                                             THEN sqlc.narg('received_at')::timestamptz
                                         ELSE d.desired_received_at
                                     END,
    state                          = CASE WHEN r.withhold THEN 'withheld' ELSE d.state END,
    withheld_reason                = CASE WHEN r.withhold THEN 'resolved_in_maintenance' ELSE d.withheld_reason END,
    held_by_storm_id               = CASE
                                         WHEN r.withhold THEN NULL
                                         WHEN r.publish THEN sqlc.narg('held_by_storm_id')::bigint
                                         ELSE d.held_by_storm_id
                                     END,
    publication_loud               = CASE WHEN r.publish THEN @loud::boolean ELSE d.publication_loud END,
    published_by_configuration     = d.published_by_configuration AND NOT r.publish,
    published_after_maintenance_at = CASE
                                         WHEN r.publish THEN sqlc.narg('published_after')::timestamptz
                                         ELSE d.published_after_maintenance_at
                                     END,
    updated_at                     = @now::timestamptz
FROM (SELECT x.id,
             (@resolved::boolean AND x.state IN ('pending', 'not_delivered') AND x.published_at IS NULL
              AND x.publication_started_at IS NULL) AS withhold,
             (@publish::boolean AND NOT @resolved::boolean AND x.state IN ('pending', 'not_delivered')
              AND x.published_at IS NULL AND x.publication_started_at IS NULL) AS publish
      FROM deliveries x
      WHERE x.org_id = @org_id AND x.alert_group_id = @alert_group_id::bigint
      ORDER BY x.destination_id
      FOR NO KEY UPDATE OF x) AS r
WHERE d.org_id = @org_id AND d.id = r.id;

-- GetDestinationState reads the public_id and health of a Destination, deleted or not.
-- name: GetDestinationState :one
SELECT public_id, health, (template_error IS NOT NULL)::boolean AS template_error_set
FROM destinations
WHERE org_id = @org_id AND id = @id;

-- WipeDestinationSecrets wipes the secrets of a deleted Destination once none of its deliveries is pending and no call
-- of it — a delivery or an outgoing webhook event — holds a lease at the real time @now, because a call in flight
-- still makes its final edit or signs its request with them: the Signing secrets, the proxy password and its named
-- Secrets (C-11.FR-14, C-15.FR-12); the delete of the named Secrets runs whether or not the update reads it. It
-- changes nothing otherwise, and nothing the second time. @id null wipes every deleted Destination of the
-- Organization that qualifies, which the retention of outgoing webhook events runs for a call whose replica stopped.
-- The Destinations it changes are locked in id order where they are picked, before the update, which alone would lock
-- them in the order of its scan: a transaction that locks several of them in id order, as key activation locks the
-- outgoing webhooks, would otherwise deadlock with it.
-- name: WipeDestinationSecrets :exec
WITH gone AS (
    SELECT x.id
    FROM destinations x
    WHERE x.org_id = @org_id AND (sqlc.narg('id')::bigint IS NULL OR x.id = sqlc.narg('id')::bigint)
      AND x.deleted_at IS NOT NULL
      AND (x.signing_secret_ciphertext IS NOT NULL OR x.previous_signing_secret_ciphertext IS NOT NULL
           OR x.proxy_password_ciphertext IS NOT NULL
           OR EXISTS (SELECT 1 FROM destination_secrets n WHERE n.org_id = x.org_id AND n.destination_id = x.id))
      AND NOT EXISTS (SELECT 1
                      FROM deliveries p
                      WHERE p.org_id = x.org_id AND p.destination_id = x.id
                        AND (p.state = 'pending' OR p.lease_until > @now::timestamptz))
      AND NOT EXISTS (SELECT 1
                      FROM webhook_events e
                      WHERE e.org_id = x.org_id AND e.destination_id = x.id AND e.lease_until > @now::timestamptz)
    ORDER BY x.id
    FOR NO KEY UPDATE
), secrets AS (
    DELETE FROM destination_secrets s
    USING gone
    WHERE s.org_id = @org_id AND s.destination_id = gone.id
    RETURNING s.destination_id
)
UPDATE destinations d
SET signing_secret_ciphertext          = NULL,
    signing_secret_key_id              = NULL,
    signing_secret_updated_at          = NULL,
    previous_signing_secret_ciphertext = NULL,
    previous_signing_secret_key_id     = NULL,
    previous_signing_secret_since      = NULL,
    proxy_password_ciphertext          = NULL,
    proxy_password_key_id              = NULL,
    proxy_password_updated_at          = NULL
FROM gone
WHERE d.org_id = @org_id AND d.id = gone.id;

-- AbandonConnectionDeliveries ends the deliveries still pending in the deleted Destinations of a deleted Connection as
-- Not delivered with @error (C-11.FR-14), with what the delivery_not_delivered line names: the public_ids of the
-- Destination and of the Alert Group, empty for a Storm summary, whether the call it ends was the final edit, and
-- whether it was a Publication.
-- name: AbandonConnectionDeliveries :many
UPDATE deliveries d
SET state = 'not_delivered', desired_retire = false, last_error_class = 'unknown', last_error = @error::text,
    lease_owner = NULL, lease_until = NULL, updated_at = @now
FROM (SELECT x.id, x.desired_retire, ds.public_id
      FROM deliveries x
      JOIN destinations ds ON ds.org_id = x.org_id AND ds.id = x.destination_id
      WHERE x.org_id = @org_id AND x.state = 'pending' AND ds.connection_id = @connection_id
        AND ds.deleted_at IS NOT NULL
      FOR NO KEY UPDATE OF x) AS old
WHERE d.org_id = @org_id AND d.id = old.id
RETURNING d.id, d.destination_id, d.alert_group_id, d.storm_id, old.public_id AS destination_public_id,
          old.desired_retire AS final_edit, (d.published_at IS NULL)::boolean AS unpublished,
          coalesce((SELECT g.public_id
                    FROM alert_groups g
                    WHERE g.org_id = d.org_id AND g.id = d.alert_group_id), '')::text AS alert_group_public_id;

-- ListDeletedDestinationsOfConnection lists the deleted Destinations of a Connection.
-- name: ListDeletedDestinationsOfConnection :many
SELECT id
FROM destinations
WHERE org_id = @org_id AND connection_id = @connection_id AND deleted_at IS NOT NULL
ORDER BY id;

-- GetPressBinding reads what a button press on the Root message message_id of the Alert Group group_public_id is bound
-- to (C-13.FR-4): the delivery of that Alert Group to a Mattermost Destination of the Connection that is not deleted
-- and whose Root message is message_id, with the Destination's channel, the Route's language and Snooze durations, and
-- the Alert Group's internal id for the Request log.
-- In each current Root binding, a historical, unversioned Snooze can
-- rely only on this delivery's applied buttons. MarkDelivered can leave
-- unequal versions with equal hashes after an edit with a lost answer.
-- name: GetPressBinding :one
SELECT ds.id AS destination_id, ds.public_id AS destination_public_id, ds.name AS destination_name,
       coalesce(ds.mattermost_channel_id, '')::text AS channel_id, r.language, r.snooze_durations_seconds,
       g.id AS alert_group_id,
       (CASE WHEN u.phase = 'backfill' THEN NULL
             WHEN p.format_version = 1 THEN jsonb_build_object(
                  'seconds', coalesce(c.document, p.document)->'snooze_durations_seconds',
                  'revisions', coalesce(c.document, p.document)->'snooze_button_revisions',
                  'time_zone', coalesce(c.document, p.document)->'time_zone',
                  'workday_start', coalesce(c.document, p.document)->'workday_start',
                  'week_start', coalesce(c.document, p.document)->'week_start',
                  'visible', coalesce(c.document, p.document)#>'{channels,mattermost,blocks}' @> '[{"kind":"buttons"}]'::jsonb
                       AND NOT (coalesce(c.document, p.document)#>'{channels,mattermost,blocks}'
                                @> '[{"kind":"buttons","settings":{"enabled":false}}]'::jsonb),
                  'legacy', p.legacy,
                  'confirmed', CASE WHEN p.legacy AND d.published_at IS NOT NULL
                       AND d.state = 'delivered' AND NOT d.desired_retire
                       AND d.actual_version = d.desired_version AND d.actual_hash = d.desired_hash
                       AND d.actual_button_key_id = d.desired_button_key_id
                       THEN jsonb_build_object('key_id', d.actual_button_key_id,
                            'language', d.desired_payload->'language', 'time_zone', d.desired_payload->'time_zone',
                            'buttons', d.desired_payload->'buttons', 'snooze_seconds', d.desired_payload->'snooze_seconds') END,
                  'buttons', ds.buttons, 'organization_buttons', o.buttons)
             ELSE '{}'::jsonb END)::jsonb AS snooze_pin
FROM deliveries d
JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
JOIN organizations o ON o.id = g.org_id
JOIN message_profile_upgrade u ON u.org_id = @org_id
LEFT JOIN alert_group_presentations p ON p.org_id = @org_id AND p.alert_group_id = g.id AND u.phase = 'active'
LEFT JOIN alert_group_presentation_changes c ON c.org_id = @org_id AND c.alert_group_id = p.alert_group_id
WHERE d.org_id = @org_id AND ds.connection_id = @connection_id AND ds.type = 'mattermost' AND ds.deleted_at IS NULL
  AND g.public_id = @group_public_id AND d.message_id = @message_id::text
ORDER BY d.id
LIMIT 1;

-- GetTelegramPressBinding reads what a press on the channel post message_id of the chat chat_id that names the Alert
-- Group group_public_id is bound to (C-14.FR-4): the delivery of that Alert Group to a Telegram Destination of the
-- Connection that is not deleted, whose channel is chat_id and whose Root message is message_id, with the Route's
-- language and Snooze durations.
-- name: GetTelegramPressBinding :one
SELECT ds.id AS destination_id, ds.public_id AS destination_public_id, ds.name AS destination_name, r.language,
       r.snooze_durations_seconds,
       (CASE WHEN u.phase = 'backfill' THEN NULL
             WHEN p.format_version = 1 THEN jsonb_build_object(
                  'seconds', coalesce(c.document, p.document)->'snooze_durations_seconds',
                  'revisions', coalesce(c.document, p.document)->'snooze_button_revisions',
                  'time_zone', coalesce(c.document, p.document)->'time_zone',
                  'workday_start', coalesce(c.document, p.document)->'workday_start',
                  'week_start', coalesce(c.document, p.document)->'week_start',
                  'visible', coalesce(c.document, p.document)#>'{channels,telegram,blocks}' @> '[{"kind":"buttons"}]'::jsonb
                       AND NOT (coalesce(c.document, p.document)#>'{channels,telegram,blocks}'
                                @> '[{"kind":"buttons","settings":{"enabled":false}}]'::jsonb),
                  'legacy', p.legacy,
                  'confirmed', CASE WHEN p.legacy AND d.published_at IS NOT NULL
                       AND d.state = 'delivered' AND NOT d.desired_retire
                       AND d.actual_version = d.desired_version AND d.actual_hash = d.desired_hash
                       AND d.actual_button_key_id = d.desired_button_key_id
                       THEN jsonb_build_object('key_id', d.actual_button_key_id,
                            'language', d.desired_payload->'language', 'time_zone', d.desired_payload->'time_zone',
                            'buttons', d.desired_payload->'buttons', 'snooze_seconds', d.desired_payload->'snooze_seconds') END,
                  'buttons', ds.buttons, 'organization_buttons', o.buttons)
             ELSE '{}'::jsonb END)::jsonb AS snooze_pin
FROM deliveries d
JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
JOIN organizations o ON o.id = g.org_id
JOIN message_profile_upgrade u ON u.org_id = @org_id
LEFT JOIN alert_group_presentations p ON p.org_id = @org_id AND p.alert_group_id = g.id AND u.phase = 'active'
LEFT JOIN alert_group_presentation_changes c ON c.org_id = @org_id AND c.alert_group_id = p.alert_group_id
WHERE d.org_id = @org_id AND ds.connection_id = @connection_id AND ds.type = 'telegram' AND ds.deleted_at IS NULL
  AND ds.telegram_channel_chat_id = @chat_id::bigint AND g.public_id = @group_public_id
  AND telegram_chat_matches(d.telegram_channel_chat_id, ds.telegram_channel_chat_id,
                              ds.version = 1, d.message_url, d.message_id)
  AND d.message_id = @message_id::text
ORDER BY d.id
LIMIT 1;

-- GetReplyPressBinding reads what a press on the Reminder message_id of the Alert Group group_public_id is bound to
-- (C-13.FR-4): a sent Reminder of that Alert Group to a Mattermost Destination of the Connection that is not deleted,
-- with the Destination's channel, the Root message the Reminder replies to, the Route's language and Snooze durations,
-- and the Alert Group's internal id for the Request log.
-- name: GetReplyPressBinding :one
SELECT ds.id AS destination_id, ds.public_id AS destination_public_id, ds.name AS destination_name,
       coalesce(ds.mattermost_channel_id, '')::text AS channel_id, coalesce(d.message_id, '')::text AS root_message_id,
       r.language, r.snooze_durations_seconds, g.id AS alert_group_id
FROM deliveries d
JOIN thread_replies t ON t.org_id = d.org_id AND t.delivery_id = d.id
JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
WHERE d.org_id = @org_id AND ds.connection_id = @connection_id AND ds.type = 'mattermost' AND ds.deleted_at IS NULL
  AND g.public_id = @group_public_id AND t.event = 'reminder' AND t.state = 'sent'
  AND t.message_id = @message_id::text
ORDER BY t.id
LIMIT 1;

-- GetTelegramReplyPressBinding reads what a press on the message message_id of the chat chat_id that names the Alert
-- Group group_public_id is bound to (C-14.FR-4): a sent Reminder of that Alert Group, the message message_id of the
-- discussion group chat_id of a Telegram Destination of the Connection that is not deleted, with the Route's language
-- and Snooze durations.
-- name: GetTelegramReplyPressBinding :one
SELECT ds.id AS destination_id, ds.public_id AS destination_public_id, ds.name AS destination_name, r.language,
       r.snooze_durations_seconds
FROM deliveries d
JOIN thread_replies t ON t.org_id = d.org_id AND t.delivery_id = d.id
JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
WHERE d.org_id = @org_id AND ds.connection_id = @connection_id AND ds.type = 'telegram' AND ds.deleted_at IS NULL
  AND ds.telegram_discussion_chat_id = @chat_id::bigint AND g.public_id = @group_public_id
  AND telegram_chat_matches(d.telegram_channel_chat_id, ds.telegram_channel_chat_id,
                              ds.version = 1, d.message_url, d.message_id)
  AND telegram_chat_matches(t.telegram_discussion_chat_id, ds.telegram_discussion_chat_id,
                            ds.version = 1, NULL, NULL)
  AND t.event = 'reminder' AND t.state = 'sent' AND t.message_id = @message_id::text
ORDER BY t.id
LIMIT 1;

-- GetPostDestination reads the Mattermost Destination of the Connection, not deleted, whose channel is channel_id and
-- to which some delivery posted message_id.
-- name: GetPostDestination :one
SELECT ds.id, ds.public_id, ds.name
FROM destinations ds
WHERE ds.org_id = @org_id AND ds.connection_id = @connection_id AND ds.type = 'mattermost' AND ds.deleted_at IS NULL
  AND ds.mattermost_channel_id = @channel_id::text
  AND EXISTS (SELECT 1 FROM deliveries d
              WHERE d.org_id = @org_id AND d.destination_id = ds.id AND d.message_id = @message_id::text)
ORDER BY ds.id
LIMIT 1;

-- GetTestDestination reads the Mattermost Destination public_id of the Connection, not deleted, whose channel is
-- channel_id: the Destination whose test message a person pressed (C-16.FR-3).
-- name: GetTestDestination :one
SELECT ds.id, ds.public_id, ds.name
FROM destinations ds
WHERE ds.org_id = @org_id AND ds.connection_id = @connection_id AND ds.type = 'mattermost' AND ds.deleted_at IS NULL
  AND ds.public_id = @public_id::text AND ds.mattermost_channel_id = @channel_id::text;

-- GetBridgeRootBinding reads what a press on the message message_id of the Bridge Connection is bound to when it is
-- the current Root message (C-22.FR-12): the delivery of an Alert Group to a Bridge Destination of the Connection that
-- is not deleted whose Root message it is, with the Alert Group, its Route's language and Snooze durations, and the
-- Organization's first day of the week, which the Snooze presets of Text commands name (C-22.FR-14). A message id
-- names one message of a bot, so at most one delivery has it.
-- name: GetBridgeRootBinding :one
SELECT g.public_id AS group_public_id, r.language, r.snooze_durations_seconds, o.week_start,
       (CASE WHEN u.phase = 'backfill' THEN NULL
             WHEN p.format_version = 1 THEN jsonb_build_object(
                  'seconds', coalesce(c.document, p.document)->'snooze_durations_seconds',
                  'revisions', coalesce(c.document, p.document)->'snooze_button_revisions',
                  'time_zone', coalesce(c.document, p.document)->'time_zone',
                  'workday_start', coalesce(c.document, p.document)->'workday_start',
                  'week_start', coalesce(c.document, p.document)->'week_start',
                  'visible', coalesce(c.document, p.document)#>'{channels,bridge,blocks}' @> '[{"kind":"buttons"}]'::jsonb
                       AND NOT (coalesce(c.document, p.document)#>'{channels,bridge,blocks}'
                                @> '[{"kind":"buttons","settings":{"enabled":false}}]'::jsonb),
                  'legacy', p.legacy,
                  'confirmed', CASE WHEN p.legacy AND d.published_at IS NOT NULL
                       AND d.state = 'delivered' AND NOT d.desired_retire
                       AND d.actual_version = d.desired_version AND d.actual_hash = d.desired_hash
                       AND d.actual_button_key_id = d.desired_button_key_id
                       THEN jsonb_build_object('key_id', d.actual_button_key_id,
                            'language', d.desired_payload->'language', 'time_zone', d.desired_payload->'time_zone',
                            'buttons', d.desired_payload->'buttons', 'snooze_seconds', d.desired_payload->'snooze_seconds') END,
                  'buttons', ds.buttons, 'organization_buttons', o.buttons)
             ELSE '{}'::jsonb END)::jsonb AS snooze_pin
FROM destinations ds
JOIN deliveries d ON d.org_id = ds.org_id AND d.destination_id = ds.id
JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
JOIN organizations o ON o.id = g.org_id
JOIN message_profile_upgrade u ON u.org_id = @org_id
LEFT JOIN alert_group_presentations p ON p.org_id = @org_id AND p.alert_group_id = g.id AND u.phase = 'active'
LEFT JOIN alert_group_presentation_changes c ON c.org_id = @org_id AND c.alert_group_id = p.alert_group_id
WHERE ds.org_id = @org_id AND ds.connection_id = @connection_id AND ds.type = 'bridge' AND ds.deleted_at IS NULL
  AND d.message_id = @message_id::text
ORDER BY d.id
LIMIT 1;

-- GetBridgeSupersededBinding is GetBridgeRootBinding for an older Root message that a republication past the bridge's
-- edit window replaced (C-22.FR-9). The emptiness check beside @> lets the partial GIN index deliveries_superseded_idx
-- serve it; it is a query of its own because an OR with the current message id would scan the deliveries.
-- name: GetBridgeSupersededBinding :one
SELECT g.public_id AS group_public_id, r.language, r.snooze_durations_seconds, o.week_start,
       (CASE WHEN u.phase = 'backfill' THEN NULL
             WHEN p.format_version = 1 THEN jsonb_build_object(
                  'seconds', coalesce(c.document, p.document)->'snooze_durations_seconds',
                  'revisions', coalesce(c.document, p.document)->'snooze_button_revisions',
                  'time_zone', coalesce(c.document, p.document)->'time_zone',
                  'workday_start', coalesce(c.document, p.document)->'workday_start',
                  'week_start', coalesce(c.document, p.document)->'week_start',
                  'visible', coalesce(c.document, p.document)#>'{channels,bridge,blocks}' @> '[{"kind":"buttons"}]'::jsonb
                       AND NOT (coalesce(c.document, p.document)#>'{channels,bridge,blocks}'
                                @> '[{"kind":"buttons","settings":{"enabled":false}}]'::jsonb),
                  'legacy', p.legacy, -- An older Root has no confirmed payload of its own.
                  'buttons', ds.buttons, 'organization_buttons', o.buttons)
             ELSE '{}'::jsonb END)::jsonb AS snooze_pin
FROM destinations ds
JOIN deliveries d ON d.org_id = ds.org_id AND d.destination_id = ds.id
JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
JOIN organizations o ON o.id = g.org_id
JOIN message_profile_upgrade u ON u.org_id = @org_id
LEFT JOIN alert_group_presentations p ON p.org_id = @org_id AND p.alert_group_id = g.id AND u.phase = 'active'
LEFT JOIN alert_group_presentation_changes c ON c.org_id = @org_id AND c.alert_group_id = p.alert_group_id
WHERE ds.org_id = @org_id AND ds.connection_id = @connection_id AND ds.type = 'bridge' AND ds.deleted_at IS NULL
  AND d.superseded_message_ids <> '{}' AND d.superseded_message_ids @> ARRAY[@message_id::text]
ORDER BY d.id
LIMIT 1;

-- GetBridgeReminderBinding reads what a press on the message message_id of the Bridge Connection is bound to when it is
-- a Reminder (C-22.FR-12, C-17.FR-6): a sent Reminder of an Alert Group to a Bridge Destination of the Connection that
-- is not deleted, with the columns of GetBridgeRootBinding, found through the partial index
-- thread_replies_reminder_message_idx.
-- name: GetBridgeReminderBinding :one
SELECT g.public_id AS group_public_id, r.language, r.snooze_durations_seconds, o.week_start,
       NULL::jsonb AS snooze_pin
FROM destinations ds
JOIN thread_replies t ON t.org_id = ds.org_id AND t.destination_id = ds.id
JOIN alert_groups g ON g.org_id = t.org_id AND g.id = t.alert_group_id
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
JOIN organizations o ON o.id = g.org_id
WHERE ds.org_id = @org_id AND ds.connection_id = @connection_id AND ds.type = 'bridge' AND ds.deleted_at IS NULL
  AND t.event = 'reminder' AND t.state = 'sent' AND t.message_id = @message_id::text
ORDER BY t.id
LIMIT 1;

-- LockBridgeDeletedRoot locks, for a message_deleted event of the Bridge Connection (C-22.FR-10), the delivery whose
-- current Root message is message_id, to a Bridge Destination of the Connection that is not deleted, while the delivery
-- is neither retiring nor ended, with what the deleted Root message flow needs. It locks the delivery row only, never
-- its Alert Group, whose status it reads without a lock, as the worker does after a gone answer (D307): the dispatcher
-- locks the Alert Group first and then the delivery. An older Root message, a Thread reply or a message of another
-- Connection is no row.
-- name: LockBridgeDeletedRoot :one
SELECT d.id, d.destination_id, d.alert_group_id, d.storm_id, coalesce(g.public_id, '')::text AS group_public_id,
       coalesce(g.status = 'resolved', false)::boolean AS resolved, d.republished_after_delete
FROM deliveries d
JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
LEFT JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
WHERE d.org_id = @org_id AND ds.connection_id = @connection_id AND ds.type = 'bridge' AND ds.deleted_at IS NULL
  AND d.message_id = @message_id::text AND NOT d.desired_retire
  AND d.state NOT IN ('withheld', 'deleted_in_messenger', 'retired')
ORDER BY d.id
LIMIT 1
FOR NO KEY UPDATE OF d;

-- GetSlackRootBinding reads what a press on the message message_id of the channel channel_id of the Slack Connection
-- is bound to when it is a Root message (C-24.FR-10): the delivery of an Alert Group to a Slack Destination of the
-- Connection that is not deleted, whose channel is channel_id and whose Root message is message_id, with the
-- Destination, the Alert Group, and its Route's Snooze durations: the answers are in the profile language of the
-- person who pressed, not the Route's (C-24.FR-11). A Slack ts is unique within its channel only, so the channel is
-- part of the lookup, through deliveries_message_idx.
-- name: GetSlackRootBinding :one
SELECT ds.id AS destination_id, ds.public_id AS destination_public_id, ds.name AS destination_name,
       g.id AS alert_group_id, g.public_id AS group_public_id, r.snooze_durations_seconds,
       (CASE WHEN u.phase = 'backfill' THEN NULL
             WHEN p.format_version = 1 THEN jsonb_build_object(
                  'seconds', coalesce(c.document, p.document)->'snooze_durations_seconds',
                  'revisions', coalesce(c.document, p.document)->'snooze_button_revisions',
                  'time_zone', coalesce(c.document, p.document)->'time_zone',
                  'workday_start', coalesce(c.document, p.document)->'workday_start',
                  'week_start', coalesce(c.document, p.document)->'week_start',
                  'visible', coalesce(c.document, p.document)#>'{channels,slack,blocks}' @> '[{"kind":"buttons"}]'::jsonb
                       AND NOT (coalesce(c.document, p.document)#>'{channels,slack,blocks}'
                                @> '[{"kind":"buttons","settings":{"enabled":false}}]'::jsonb),
                  'legacy', p.legacy,
                  'confirmed', CASE WHEN p.legacy AND d.published_at IS NOT NULL
                       AND d.state = 'delivered' AND NOT d.desired_retire
                       AND d.actual_version = d.desired_version AND d.actual_hash = d.desired_hash
                       AND d.actual_button_key_id = d.desired_button_key_id
                       THEN jsonb_build_object('key_id', d.actual_button_key_id,
                            'language', d.desired_payload->'language', 'time_zone', d.desired_payload->'time_zone',
                            'buttons', d.desired_payload->'buttons', 'snooze_seconds', d.desired_payload->'snooze_seconds') END,
                  'buttons', ds.buttons, 'organization_buttons', o.buttons)
             ELSE '{}'::jsonb END)::jsonb AS snooze_pin
FROM destinations ds
JOIN deliveries d ON d.org_id = ds.org_id AND d.destination_id = ds.id
JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
JOIN organizations o ON o.id = g.org_id
JOIN message_profile_upgrade u ON u.org_id = @org_id
LEFT JOIN alert_group_presentations p ON p.org_id = @org_id AND p.alert_group_id = g.id AND u.phase = 'active'
LEFT JOIN alert_group_presentation_changes c ON c.org_id = @org_id AND c.alert_group_id = p.alert_group_id
WHERE ds.org_id = @org_id AND ds.connection_id = @connection_id AND ds.type = 'slack' AND ds.deleted_at IS NULL
  AND ds.slack_channel_id = @channel_id::text AND d.message_id = @message_id::text
ORDER BY d.id
LIMIT 1;

-- GetSlackReminderBinding reads what a press on the message message_id of the channel channel_id of the Slack
-- Connection is bound to when it is a Reminder (C-24.FR-5, C-17.FR-6): a sent Reminder of an Alert Group to a Slack
-- Destination of the Connection that is not deleted, whose channel is channel_id, with the columns of
-- GetSlackRootBinding and the Root message it replies to, found through thread_replies_reminder_message_idx.
-- name: GetSlackReminderBinding :one
SELECT ds.id AS destination_id, ds.public_id AS destination_public_id, ds.name AS destination_name,
       g.id AS alert_group_id, g.public_id AS group_public_id, r.snooze_durations_seconds,
       coalesce(d.message_id, '')::text AS root_message_id
FROM destinations ds
JOIN thread_replies t ON t.org_id = ds.org_id AND t.destination_id = ds.id
JOIN deliveries d ON d.org_id = t.org_id AND d.id = t.delivery_id
JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
WHERE ds.org_id = @org_id AND ds.connection_id = @connection_id AND ds.type = 'slack' AND ds.deleted_at IS NULL
  AND ds.slack_channel_id = @channel_id::text AND t.event = 'reminder' AND t.state = 'sent'
  AND t.message_id = @message_id::text
ORDER BY t.id
LIMIT 1;

-- GetSlackTestDestination reads the Slack Destination public_id of the Connection, not deleted, whose channel is
-- channel_id: the Destination whose test message a person pressed (C-24.FR-13).
-- name: GetSlackTestDestination :one
SELECT ds.id, ds.public_id, ds.name
FROM destinations ds
WHERE ds.org_id = @org_id AND ds.connection_id = @connection_id AND ds.type = 'slack' AND ds.deleted_at IS NULL
  AND ds.public_id = @public_id::text AND ds.slack_channel_id = @channel_id::text;

-- Telegram comment Threads (C-14.FR-3, schema.md §4.11): the automatic copy of a channel post in the discussion group
-- meets the answer to sendMessage in telegram_post_copies, keyed by the Connection, the channel and the post, in either
-- order and on any replica. Both sides take the lock of the post first, so that whichever comes second attaches the
-- Thread; a Thread reply that waits for the copy looks it up again under the same lock.

-- LockPostCopy takes, until the transaction ends, the lock of the copy of one channel post: learning the copy and
-- recording the Publication of the post serialize on it. A collision of the hash only serializes two posts.
-- name: LockPostCopy :exec
SELECT pg_advisory_xact_lock(@lock_class::int, hashtext(format('%s/%s/%s', @connection_id::bigint,
                                                                @channel_chat_id::bigint, @channel_message_id::bigint)));

-- Buffer only a checked pair. The first matching copy wins. A copy from
-- another discussion left by an older worker or a prior binding cannot
-- prevent the first matching copy from attaching.
-- name: InsertPostCopy :exec
INSERT INTO telegram_post_copies (connection_id, channel_chat_id, channel_message_id, org_id, discussion_chat_id,
                                  copy_message_id, learned_from, received_at)
SELECT @connection_id::bigint, @channel_chat_id::bigint, @channel_message_id::bigint, @org_id::bigint,
       @discussion_chat_id::bigint, @copy_message_id::bigint, @learned_from::text, @now::timestamptz
WHERE EXISTS (
    SELECT 1 FROM destinations ds
    WHERE ds.org_id = @org_id AND ds.type = 'telegram' AND ds.deleted_at IS NULL
      AND ds.connection_id = @connection_id AND ds.telegram_channel_chat_id = @channel_chat_id
      AND ds.telegram_discussion_chat_id = @discussion_chat_id)
ON CONFLICT (connection_id, channel_chat_id, channel_message_id) DO UPDATE
SET discussion_chat_id = excluded.discussion_chat_id, copy_message_id = excluded.copy_message_id,
    learned_from = excluded.learned_from, received_at = excluded.received_at
WHERE telegram_post_copies.org_id = @org_id
  AND telegram_post_copies.discussion_chat_id <> excluded.discussion_chat_id;

-- GetPostCopy reads the buffered copy of a channel post: its discussion group and its message id there.
-- name: GetPostCopy :one
SELECT discussion_chat_id, copy_message_id
FROM telegram_post_copies
WHERE org_id = @org_id AND connection_id = @connection_id AND channel_chat_id = @channel_chat_id
  AND channel_message_id = @channel_message_id;

-- AttachCopy attaches to the copy @copy_message_id the Threads of the Alert Group deliveries, to the Telegram
-- Destinations of the Connection with that channel and discussion group, whose Root message is the post @message_id and
-- whose Thread is not attached: a Thread that lost this very copy stays lost. It returns their Alert Groups.
-- name: AttachCopy :many
UPDATE deliveries d
SET thread_state = 'attached', thread_anchor_id = @copy_message_id::text, thread_chain_last_id = NULL,
    telegram_channel_chat_id = ds.telegram_channel_chat_id,
    telegram_thread_revision = d.telegram_thread_revision + 1,
    telegram_discussion_chat_id = ds.telegram_discussion_chat_id, updated_at = @now::timestamptz
FROM destinations ds
WHERE d.org_id = @org_id AND ds.org_id = @org_id AND ds.id = d.destination_id AND ds.type = 'telegram'
  AND ds.connection_id = @connection_id::bigint AND ds.telegram_channel_chat_id = @channel_chat_id::bigint
  AND ds.deleted_at IS NULL AND ds.telegram_discussion_chat_id = @discussion_chat_id::bigint
  AND d.message_id = @message_id::text AND d.alert_group_id IS NOT NULL
  AND telegram_chat_matches(d.telegram_channel_chat_id, ds.telegram_channel_chat_id,
                              ds.version = 1, d.message_url, d.message_id)
  AND (NOT telegram_chat_matches(d.telegram_discussion_chat_id, ds.telegram_discussion_chat_id,
                              ds.version = 1 AND d.telegram_thread_revision = 0, NULL, NULL)
       OR (d.thread_state <> 'attached' AND d.thread_anchor_id IS DISTINCT FROM @copy_message_id::text))
RETURNING coalesce((SELECT g.public_id
                    FROM alert_groups g
                    WHERE g.org_id = @org_id AND g.id = d.alert_group_id), '')::text AS alert_group_public_id;

-- WakeCopyReplies makes due at @now the Thread replies that wait, without an error, under the post @message_id of the
-- Connection's channel once its Thread is attached, so that they do not wait out telegram.copy_wait.
-- name: WakeCopyReplies :execrows
UPDATE thread_replies r
SET next_attempt_at = @now::timestamptz
FROM deliveries d
JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
WHERE r.org_id = @org_id AND d.org_id = @org_id AND d.id = r.delivery_id AND ds.type = 'telegram'
  AND ds.connection_id = @connection_id::bigint AND ds.telegram_channel_chat_id = @channel_chat_id::bigint
  AND ds.deleted_at IS NULL AND ds.telegram_discussion_chat_id = @discussion_chat_id::bigint
  AND d.message_id = @message_id::text AND d.thread_state = 'attached' AND r.state = 'pending'
  AND telegram_chat_matches(d.telegram_channel_chat_id, ds.telegram_channel_chat_id,
                              ds.version = 1, d.message_url, d.message_id)
  AND telegram_chat_matches(d.telegram_discussion_chat_id, ds.telegram_discussion_chat_id,
                              ds.version = 1 AND d.telegram_thread_revision = 0, NULL, NULL)
  AND r.next_attempt_at > @now::timestamptz AND r.last_error_class IS NULL;

-- LockDeliveryThread reads, and locks, the Thread of a delivery with the Root message it belongs to.
-- name: LockDeliveryThread :one
SELECT d.thread_state, d.thread_anchor_id, d.thread_chain_last_id, d.message_id,
       ds.connection_id, ds.telegram_channel_chat_id, ds.telegram_discussion_chat_id,
       (ds.type = 'telegram' AND d.message_id IS NOT NULL AND NOT telegram_chat_matches(d.telegram_channel_chat_id, ds.telegram_channel_chat_id,
                              ds.version = 1, d.message_url, d.message_id))::boolean AS wrong_telegram_channel,
       (ds.type = 'telegram' AND NOT telegram_chat_matches(d.telegram_discussion_chat_id, ds.telegram_discussion_chat_id,
                              ds.version = 1 AND d.telegram_thread_revision = 0, NULL, NULL))::boolean AS changed_discussion
FROM deliveries d
JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
WHERE d.org_id = @org_id AND d.id = @id
FOR NO KEY UPDATE OF d;

-- SetThread sets the Thread of a delivery: its state, the copy it is attached to, or lost, and the last reply of its
-- unattached chain.
-- name: SetThread :exec
UPDATE deliveries
SET thread_state = @thread_state::text, thread_anchor_id = sqlc.narg('anchor_id')::text,
    telegram_discussion_chat_id = @discussion_chat_id::bigint,
    telegram_thread_revision = telegram_thread_revision + 1,
    thread_chain_last_id = sqlc.narg('chain_last_id')::text, updated_at = @now::timestamptz
WHERE org_id = @org_id AND id = @id;

-- PrunePostCopies deletes at most @batch_size buffered copies received before @before, skipping rows another
-- transaction holds. The batch is chosen once, in a materialized CTE, as PruneLinkRequests does: a subquery that a plan
-- scans again for each deleted row skips the rows the statement already deleted, as locked by itself, and takes more
-- than the batch.
-- name: PrunePostCopies :execrows
WITH doomed AS MATERIALIZED (
    SELECT c.connection_id, c.channel_chat_id, c.channel_message_id
    FROM telegram_post_copies c
    WHERE c.org_id = @org_id AND c.received_at < @before::timestamptz
    ORDER BY c.received_at
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED
)
DELETE FROM telegram_post_copies t
USING doomed d
WHERE t.org_id = @org_id AND t.connection_id = d.connection_id AND t.channel_chat_id = d.channel_chat_id
  AND t.channel_message_id = d.channel_message_id;

-- Outgoing webhook events (C-15.FR-2, schema.md §4.11 and §5): one row per lifecycle event and events-mode
-- Destination, sent in order per Alert Group — only the head event of an Alert Group and Destination is claimed — at
-- least once and never collapsed.

-- InsertWebhookEvent queues one lifecycle event of an Alert Group for an events-mode Destination, due now, with its
-- body rendered now; the event is queued once whatever the retries of the change, and not for a Destination that is
-- deleted, as one whose deletion committed while a webhook step read it (C-32.FR-13).
-- name: InsertWebhookEvent :exec
INSERT INTO webhook_events (org_id, destination_id, alert_group_id, sequence, webhook_id, event, notify, occurred_at,
                            body, state, next_attempt_at, received_at, created_at)
SELECT @org_id::bigint, d.id, @alert_group_id::bigint, @sequence::bigint, @webhook_id::text, @event::text,
       @notify::boolean, @now::timestamptz, @body::jsonb, 'pending', @now::timestamptz,
       sqlc.narg('received_at')::timestamptz, @now::timestamptz
FROM destinations d
WHERE d.org_id = @org_id::bigint AND d.id = @destination_id::bigint AND d.deleted_at IS NULL
ON CONFLICT (destination_id, alert_group_id, sequence) DO NOTHING;

-- ClaimDueWebhookEvents leases the due head events of the healthy Destinations that are not deleted: the pending event
-- with the lowest sequence of its Alert Group and Destination, whose lease is free or ran out; the next one waits until
-- it is delivered or Not delivered, while the events of other Alert Groups go on. The worker's round claims them, due
-- by its start, after the deliveries that are not configuration only and the Thread replies, and before the
-- configuration edits that are not Urgent, with one batch due now between two batches of those, skipping the
-- Destinations of @skip_destinations as ClaimDueDeliveries does (Round): a Destination in the mode both shares its
-- bucket with its Root requests, which a change of configuration can re-render. The choice is a materialized CTE, run
-- once, as in ClaimDueDeliveries, and the skip list a CASE on NULL as there: with one webhook Destination, a generic
-- plan expected `<> ALL` of the array it cannot see to keep no event, and probed the head of every due event before
-- sorting them. With a skip list the claim first looks for a healthy Destination outside it that is not deleted and
-- has a pending event, probing each one's range of webhook_events_head_idx for its first row, and claims nothing
-- without one, a one-time filter as in ClaimDueDeliveries: with its only Destination skipped, it read every due event
-- to come back empty, 0.04 s under a custom plan and 0.09 s under a generic one for 120,000 pending events, and now
-- reads none. The probe ignores the due time, the lease and the head, so it only spares work, at about 1 µs per
-- Destination it probes. Its ORDER BY keeps it on that index: with every event on one Destination, a plan that expects
-- any Destination to match took LIMIT 1 of another index and read every pending event for each Destination it
-- probed, 11 s for 251 of them. Each event comes back with its Destination and Alert Group, whose event in flight the
-- worker waits for before it prepares the next (Round).
-- name: ClaimDueWebhookEvents :many
WITH due AS MATERIALIZED (
    SELECT x.id
    FROM webhook_events x
    JOIN destinations ds ON ds.org_id = x.org_id AND ds.id = x.destination_id
    WHERE x.org_id = @org_id AND x.state = 'pending' AND x.next_attempt_at <= @due::timestamptz
      AND (x.lease_until IS NULL OR x.lease_until <= @now::timestamptz) AND ds.health = 'healthy'
      AND ds.deleted_at IS NULL
      AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
               ELSE x.destination_id <> ALL (sqlc.narg('skip_destinations')::bigint[]) END
      AND CASE WHEN sqlc.narg('skip_destinations')::bigint[] IS NULL THEN true
               ELSE EXISTS (SELECT 1
                            FROM destinations h
                            CROSS JOIN LATERAL (SELECT 1
                                                FROM webhook_events y
                                                WHERE y.org_id = h.org_id AND y.destination_id = h.id
                                                  AND y.state = 'pending'
                                                ORDER BY y.alert_group_id, y.sequence
                                                LIMIT 1) w
                            WHERE h.org_id = @org_id AND h.health = 'healthy' AND h.deleted_at IS NULL
                              AND h.id <> ALL (sqlc.narg('skip_destinations')::bigint[])) END
      AND NOT EXISTS (SELECT 1
                      FROM webhook_events p
                      WHERE p.org_id = x.org_id AND p.destination_id = x.destination_id
                        AND p.alert_group_id = x.alert_group_id AND p.state = 'pending' AND p.sequence < x.sequence)
    ORDER BY x.next_attempt_at, x.id
    LIMIT @lim
    FOR UPDATE OF x SKIP LOCKED
)
UPDATE webhook_events e
SET lease_owner = @owner::text, lease_until = @lease_until::timestamptz
WHERE e.org_id = @org_id AND e.id = ANY (ARRAY(SELECT due.id FROM due))
RETURNING e.id, e.next_attempt_at, e.destination_id, e.alert_group_id;

-- GetLeasedWebhookEvent reads, and locks, a pending event whose lease this replica still holds at the real time now,
-- with its Destination and its Alert Group, whether the Alert Group still waits for its first Publication to be
-- marked (C-17.FR-1) and whether a Maintenance window keeps it back, whose events are no Publication (C-34.FR-12). No
-- row when the lease ran out, went to another replica, or the event ended meanwhile.
-- name: GetLeasedWebhookEvent :one
SELECT e.id, e.alert_group_id, e.sequence, e.webhook_id, e.event, e.body, e.attempts, e.received_at,
       ds.id AS destination_id, ds.public_id AS destination_public_id, ds.name AS destination_name,
       ds.type AS destination_type, ds.health AS destination_health, g.public_id AS alert_group_public_id, g.number,
       (g.first_published_at IS NULL)::boolean AS group_unpublished, g.kept_back AS group_kept_back
FROM webhook_events e
JOIN destinations ds ON ds.org_id = e.org_id AND ds.id = e.destination_id
JOIN alert_groups g ON g.org_id = e.org_id AND g.id = e.alert_group_id
WHERE e.org_id = @org_id AND e.id = @id AND e.state = 'pending' AND e.lease_owner = @owner::text
  AND e.lease_until > @now::timestamptz
FOR UPDATE OF e;

-- GetCreatedEventDeliveredAt reads when the created event of an Alert Group was delivered to an outgoing webhook in
-- the events mode, its first Publication there (C-17.FR-1); no row while it is not delivered, nor once Maintenance
-- windows kept the Alert Group back: the events mode receives every event (C-15.FR-2), so an Alert Group not yet
-- published with a maintenance_started event in that Destination was kept back before its Publication, whether at its
-- creation or before its created event was delivered, and that event is no Publication (C-34.FR-12, FR-18).
-- name: GetCreatedEventDeliveredAt :one
SELECT e.delivered_at::timestamptz AS delivered_at
FROM webhook_events e
WHERE e.org_id = @org_id AND e.destination_id = @destination_id AND e.alert_group_id = @alert_group_id
  AND e.event = 'created' AND e.state = 'delivered'
  AND NOT EXISTS (SELECT 1
                  FROM webhook_events m
                  WHERE m.org_id = @org_id AND m.destination_id = @destination_id
                    AND m.alert_group_id = @alert_group_id AND m.event = 'maintenance_started')
ORDER BY e.sequence
LIMIT 1;

-- RenewWebhookEventLease extends the lease of an event this replica holds before its call.
-- name: RenewWebhookEventLease :exec
UPDATE webhook_events
SET lease_until = @lease_until::timestamptz
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text;

-- RescheduleWebhookEvent releases an event that waits for its limiter token until @at, without failing it.
-- name: RescheduleWebhookEvent :exec
UPDATE webhook_events
SET next_attempt_at = @at, lease_owner = NULL, lease_until = NULL
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text;

-- RecordWebhookEventDelivered records an event the endpoint accepted. No row when the lease went to another replica or
-- the event ended meanwhile, because its Destination was deleted.
-- name: RecordWebhookEventDelivered :one
UPDATE webhook_events
SET state = 'delivered', delivered_at = @now::timestamptz, last_error_class = NULL, last_error = NULL,
    lease_owner = NULL, lease_until = NULL
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text AND state = 'pending'
RETURNING id;

-- RecordWebhookEventRetry records an outcome of an event that is retried at @at with the same webhook-id and body; a
-- Transient error is @counted against the budget. No row when the lease went to another replica or the event ended.
-- name: RecordWebhookEventRetry :one
UPDATE webhook_events
SET next_attempt_at  = @at,
    attempts         = attempts + CASE WHEN @counted::boolean THEN 1 ELSE 0 END,
    first_failed_at  = CASE WHEN @counted::boolean THEN coalesce(first_failed_at, @now::timestamptz) ELSE first_failed_at END,
    last_error_class = sqlc.narg('error_class')::text,
    last_error       = sqlc.narg('error')::text,
    lease_owner      = NULL,
    lease_until      = NULL
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text AND state = 'pending'
RETURNING attempts, first_failed_at;

-- RecordWebhookEventNotDelivered ends an event as Not delivered with the error class and the masked error; the next
-- event of its Alert Group follows. No row when the lease went to another replica or the event ended.
-- name: RecordWebhookEventNotDelivered :one
UPDATE webhook_events
SET state = 'not_delivered', last_error_class = @error_class::text, last_error = @error::text, lease_owner = NULL,
    lease_until = NULL
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text AND state = 'pending'
RETURNING id;

-- ReleaseWebhookEventLease gives up the lease this replica holds on an event that ended before or while its call was
-- made, because its Destination was deleted, and returns the Destination, whose secrets may now be wiped. No row when
-- the lease is not this replica's.
-- name: ReleaseWebhookEventLease :one
UPDATE webhook_events
SET lease_owner = NULL, lease_until = NULL
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text
RETURNING destination_id;

-- LeaseOldestWaitingEvent is the probe's event: among the head events of the Destination's Alert Groups, the oldest
-- one that is due at @due — so that a Retry-After is kept — else the oldest one, leased to this replica when its lease
-- is free. No row when nothing waits; free is false when it is leased elsewhere.
-- name: LeaseOldestWaitingEvent :one
WITH oldest AS (
    SELECT x.id, (x.lease_until IS NULL OR x.lease_until <= @now::timestamptz) AS free
    FROM webhook_events x
    WHERE x.org_id = @org_id AND x.destination_id = @destination_id AND x.state = 'pending'
      AND NOT EXISTS (SELECT 1
                      FROM webhook_events p
                      WHERE p.org_id = x.org_id AND p.destination_id = x.destination_id
                        AND p.alert_group_id = x.alert_group_id AND p.state = 'pending' AND p.sequence < x.sequence)
    ORDER BY (x.next_attempt_at <= @due::timestamptz) DESC, x.id
    LIMIT 1
    FOR UPDATE OF x
), leased AS (
    UPDATE webhook_events e
    SET lease_owner = @owner::text, lease_until = @lease_until::timestamptz
    FROM oldest o
    WHERE e.org_id = @org_id AND e.id = o.id AND o.free
    RETURNING e.id
)
SELECT o.id, o.free::boolean AS free
FROM oldest o;

-- AbandonWebhookEvents ends the pending events of a deleted Destination as Not delivered with @error (C-15.FR-12), in
-- the transaction that deletes it, with what their delivery events and log lines name. A lease in flight stays, so
-- that the secrets wait for its call.
-- name: AbandonWebhookEvents :many
UPDATE webhook_events e
SET state = 'not_delivered', last_error_class = 'unknown', last_error = @error::text
FROM alert_groups g
WHERE e.org_id = @org_id AND e.destination_id = @destination_id AND e.state = 'pending' AND g.org_id = @org_id
  AND g.id = e.alert_group_id
RETURNING e.alert_group_id, e.event, g.public_id AS alert_group_public_id;

-- ResetWebhookEventBudgets gives the pending events of a recovered Destination a fresh Transient budget and makes
-- those that waited for a backoff due now; a Retry-After still in the future is kept.
-- name: ResetWebhookEventBudgets :exec
UPDATE webhook_events
SET attempts         = 0,
    first_failed_at  = NULL,
    next_attempt_at  = CASE WHEN last_error_class = 'retry_after' THEN next_attempt_at
                            ELSE least(next_attempt_at, @now::timestamptz) END
WHERE org_id = @org_id AND destination_id = @destination_id AND state = 'pending';

-- DeleteExpiredWebhookEvents deletes at most @batch_size events that are delivered or Not delivered and were created
-- before @cutoff, skipping rows another transaction holds. The batch is chosen once, in a materialized CTE, as
-- PruneLinkRequests does. Take the key share the webhook_events_keep_reach trigger needs for its foreign key
-- here, skipping Alert Groups whose deletion could otherwise wait for the very events we lock.
-- name: DeleteExpiredWebhookEvents :execrows
WITH doomed AS MATERIALIZED (
    SELECT e.id
    FROM webhook_events e
    JOIN alert_groups g ON g.org_id = e.org_id AND g.id = e.alert_group_id
    WHERE e.org_id = @org_id AND e.state <> 'pending' AND e.created_at < @cutoff
    ORDER BY e.created_at, e.id
    LIMIT @batch_size
    FOR UPDATE OF e SKIP LOCKED
    FOR KEY SHARE OF g SKIP LOCKED
)
DELETE FROM webhook_events t
USING doomed d
WHERE t.org_id = @org_id AND t.id = d.id;

-- ReminderReached reports whether the Reminder recorded as the lifecycle event @seq of an Alert Group reached at least
-- one Destination (C-17.FR-5, D298): a Thread reply carrying it was sent, or its reminder event was delivered to an
-- events-mode outgoing webhook. A reply dropped while its Destination was Broken, or still waiting, did not reach it.
-- name: ReminderReached :one
SELECT (EXISTS (SELECT 1
                FROM deliveries d
                JOIN thread_replies r ON r.org_id = d.org_id AND r.delivery_id = d.id
                WHERE d.org_id = @org_id AND d.alert_group_id = @alert_group_id::bigint AND r.org_id = @org_id
                  AND r.state = 'sent' AND @seq::bigint = ANY(r.event_seqs))
        OR EXISTS (SELECT 1
                   FROM destinations ds
                   JOIN webhook_events e ON e.org_id = ds.org_id AND e.destination_id = ds.id
                   WHERE ds.org_id = @org_id AND ds.type = 'webhook' AND e.org_id = @org_id
                     AND e.alert_group_id = @alert_group_id::bigint AND e.sequence = @seq::bigint
                     AND e.state = 'delivered'))::boolean AS reached;

-- The re-render after a key rotation (C-20.FR-7, rerender.go): the deliveries of open Alert Groups whose Desired state
-- has buttons a key other than the active one signed and that have a Root message to edit or still to publish —
-- pending or delivered, or Not delivered with a Root message — held by a Storm or not; withheld, retired and deleted
-- deliveries and final edits are left alone. Outgoing webhooks carry no buttons and are never selected.

-- ListRerenderGroups lists, in id order after @after, the open Alert Groups with such a delivery.
-- name: ListRerenderGroups :many
SELECT DISTINCT g.id
FROM deliveries d
JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
WHERE d.org_id = @org_id AND g.status <> 'resolved' AND g.id > @after::bigint
  AND d.desired_button_key_id IS NOT NULL AND d.desired_button_key_id <> @active_key_id::text AND NOT d.desired_retire
  AND (d.state IN ('pending', 'delivered') OR (d.state = 'not_delivered' AND d.published_at IS NOT NULL))
ORDER BY g.id
LIMIT @lim;

-- LockRerenderGroup locks an open Alert Group as the dispatcher does, FOR NO KEY UPDATE, and reads what its Root
-- message is rendered from, with whether a Maintenance window keeps it back, whose mark it carries (C-34.FR-11); no row
-- when it resolved meanwhile or a Command holds it, which re-renders it itself.
-- name: LockRerenderGroup :one
SELECT id, public_id, number, title, status, urgent, route_id, kept_back
FROM alert_groups
WHERE org_id = @org_id AND id = @id AND status <> 'resolved'
FOR NO KEY UPDATE SKIP LOCKED;

-- LockRerenderDeliveries locks the deliveries of the Alert Group to re-render, after its Route's membership lock, in
-- the order Enqueue locks them (by Destination), with their Destination and its button set with the Organization's.
-- name: LockRerenderDeliveries :many
SELECT d.id, d.desired_version, d.desired_hash, d.desired_button_key_id, ds.id AS destination_id,
       ds.public_id AS destination_public_id,
       ds.name AS destination_name, ds.type AS destination_type, ds.connection_id, ds.buttons,
       o.buttons AS organization_buttons
FROM deliveries d
JOIN destinations ds ON ds.org_id = d.org_id AND ds.id = d.destination_id
JOIN organizations o ON o.id = d.org_id
WHERE d.org_id = @org_id AND d.alert_group_id = @alert_group_id::bigint
  AND d.desired_button_key_id IS NOT NULL AND d.desired_button_key_id <> @active_key_id::text AND NOT d.desired_retire
  AND (d.state IN ('pending', 'delivered') OR (d.state = 'not_delivered' AND d.published_at IS NOT NULL))
ORDER BY d.destination_id
FOR NO KEY UPDATE OF d;

-- LockButtonKey takes, until the transaction ends, the lock of the key @key_id as the outcome of an edit replaces it on a
-- Root message, so that of two outcomes that replace the last two carriers of a key the later one sees the other.
-- name: LockButtonKey :exec
SELECT pg_advisory_xact_lock(@lock_class::int, hashtext(@key_id::text));

-- ButtonKeyInUse reports whether a delivery of an open Alert Group that is not deleted in the messenger, retired or
-- withheld — the deliveries the re-render never re-signs — still carries buttons the key @key_id signed: on its Root
-- message, or on an older one a republication past a bridge's edit window replaced, whose buttons still work
-- (C-22.FR-9). The second lookup repeats superseded_button_key_ids <> '{}' so that it uses the partial GIN index.
-- name: ButtonKeyInUse :one
SELECT EXISTS (SELECT 1
               FROM deliveries d
               JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
               WHERE d.org_id = @org_id
                 AND (d.actual_button_key_id = @key_id::text
                      OR (d.superseded_button_key_ids <> '{}'
                          AND d.superseded_button_key_ids @> ARRAY[@key_id::text]))
                 AND d.state NOT IN ('deleted_in_messenger', 'retired', 'withheld')
                 AND g.status <> 'resolved')::boolean AS in_use;

-- ListEntryTeams names the Teams of the entries of deliveries, deleted ones included.
-- name: ListEntryTeams :many
SELECT id, public_id, name, slug, (deleted_at IS NOT NULL)::boolean AS deleted
FROM teams
WHERE org_id = @org_id AND id = ANY(@ids::bigint[]);

-- ListPageRoots lists the Destinations that are not deleted where an Alert Group has its Root message, which a Page of
-- its chains may reply under (C-32.FR-8): a delivery with a message that has not ended, or whose first Publication is
-- on its way — the chains start with the first Publication in one Destination, often before the others — and that
-- neither a Storm nor a Maintenance window holds, with the type, the Connection and the health of its Destination,
-- and the entries that reached the delivery, which tell the sources that own it (where.go); whether an outgoing
-- webhook has a "reply in thread"
-- request, and what the Connection can mention (C-28.FR-2): whether the last check of a Slack Connection found
-- usergroups:read, and from a Bridge's stored info whether it declares group mentions and native mentions — neither
-- while no info was read —, the role messenger and which mentions of everyone, as GetMentionConnection reads them.
-- name: ListPageRoots :many
SELECT d.id, d.type, d.connection_id, d.health, x.entries,
       coalesce(jsonb_typeof(d.webhook_template_config -> 'reply_in_thread') = 'object', false)::boolean AS webhook_replies,
       coalesce(c.slack_usergroups_read, false)::boolean AS usergroups_read,
       coalesce(c.bridge_info->'capabilities'->'group_mentions' = 'true'::jsonb, false)::boolean AS group_mentions,
       coalesce(c.bridge_info->'capabilities'->'native_mentions' = 'true'::jsonb, false)::boolean AS native_mentions,
       (c.bridge_info->'roles' IS NULL OR c.bridge_info->'roles' @> '["messenger"]'::jsonb)::boolean AS messenger,
       (CASE jsonb_typeof(c.bridge_info->'capabilities'->'everyone_mentions')
            WHEN 'array' THEN ARRAY(SELECT jsonb_array_elements_text(c.bridge_info->'capabilities'->'everyone_mentions'))
            ELSE '{}'::text[] END)::text[] AS everyone_mentions
FROM deliveries x
JOIN destinations d ON d.org_id = x.org_id AND d.id = x.destination_id
LEFT JOIN connections c ON c.org_id = d.org_id AND c.id = d.connection_id
WHERE x.org_id = @org_id AND x.alert_group_id = @alert_group_id::bigint AND x.held_by_storm_id IS NULL
  AND NOT x.held_by_maintenance
  AND (x.message_id IS NOT NULL OR (x.state = 'pending' AND x.published_at IS NULL))
  AND x.state NOT IN ('withheld', 'deleted_in_messenger', 'retired') AND NOT x.desired_retire
  AND d.deleted_at IS NULL
ORDER BY d.id;

-- ListPlayRoots reads the Destinations among @ids that are not deleted as ListPageRoots does, without a delivery: the
-- Destinations an Alert Group played from a chain would reach (C-42.FR-8), with the type, the Connection and the
-- health of each, whether an outgoing webhook has a "reply in thread" request, what the Connection can mention
-- and the body limit a Bridge declares, for the line of Mentions (C-12.FR-11).
-- name: ListPlayRoots :many
SELECT d.id, d.type, d.connection_id, d.health,
       coalesce((c.bridge_info->'limits'->>'max_body_length')::bigint, 0)::bigint AS max_body_length,
       coalesce(jsonb_typeof(d.webhook_template_config -> 'reply_in_thread') = 'object', false)::boolean AS webhook_replies,
       coalesce(c.slack_usergroups_read, false)::boolean AS usergroups_read,
       coalesce(c.bridge_info->'capabilities'->'group_mentions' = 'true'::jsonb, false)::boolean AS group_mentions,
       coalesce(c.bridge_info->'capabilities'->'native_mentions' = 'true'::jsonb, false)::boolean AS native_mentions,
       (c.bridge_info->'roles' IS NULL OR c.bridge_info->'roles' @> '["messenger"]'::jsonb)::boolean AS messenger,
       (CASE jsonb_typeof(c.bridge_info->'capabilities'->'everyone_mentions')
            WHEN 'array' THEN ARRAY(SELECT jsonb_array_elements_text(c.bridge_info->'capabilities'->'everyone_mentions'))
            ELSE '{}'::text[] END)::text[] AS everyone_mentions
FROM destinations d
LEFT JOIN connections c ON c.org_id = d.org_id AND c.id = d.connection_id
WHERE d.org_id = @org_id AND d.id = ANY(@ids::bigint[]) AND d.deleted_at IS NULL
ORDER BY d.id;

-- ListPlayBridgeLinks reads the people a Page would mention through a Bridge, with the names and ids of their
-- markers, in the order the reply takes them (ListPageReplyUsers). A play has no page_users to read.
-- name: ListPlayBridgeLinks :many
SELECT u.id, u.public_id, u.name, al.identity_space, al.external_id, coalesce(al.display_name, '')::text AS display_name
FROM account_links al
JOIN users u ON u.org_id = al.org_id AND u.id = al.user_id
WHERE al.org_id = @org_id AND al.user_id = ANY(@user_ids::bigint[]) AND al.identity_space = ANY(@spaces::text[])
ORDER BY u.id;

-- ListPageLinks lists which of the people have an Account link in which of the Identity spaces.
-- name: ListPageLinks :many
SELECT user_id, identity_space
FROM account_links
WHERE org_id = @org_id AND user_id = ANY(@user_ids::bigint[]) AND identity_space = ANY(@spaces::text[]);

-- GetPageReply reads what the Thread reply of a Page says (C-32.FR-9): the step, the importance and the next Mention of
-- the rule, a later Mention, the Team, with its slug for an outgoing webhook, or the token of a page_team step, the
-- Schedule of a page_on_call step with its Team, and the Team of "Chain of the Team"; and the name of the chain when its
-- run started, which names the Page of a Team mention or everyone that the reply leaves out (C-12.FR-11).
-- name: GetPageReply :one
SELECT p.step_number, coalesce(p.importance, '')::text AS importance, coalesce(p.again_seconds, 0)::integer AS again_seconds,
       p.again, coalesce(p.everyone, '')::text AS everyone, p.team_id, coalesce(t.name, '')::text AS team_name,
       coalesce(t.slug, '')::text AS team_slug,
       coalesce(s.name, '')::text AS schedule_name, coalesce(st.name, '')::text AS schedule_team_name,
       coalesce(ct.name, '')::text AS chain_team_name, (p.schedule_id IS NOT NULL)::boolean AS on_call,
       coalesce(er.chain_name, '')::text AS chain_name
FROM pages p
LEFT JOIN teams t ON t.org_id = p.org_id AND t.id = p.team_id
LEFT JOIN schedules s ON s.org_id = p.org_id AND s.id = p.schedule_id
LEFT JOIN teams st ON st.org_id = s.org_id AND st.id = s.team_id
LEFT JOIN teams ct ON ct.org_id = p.org_id AND ct.id = p.chain_team_id
LEFT JOIN escalation_runs er ON er.org_id = p.org_id AND er.id = p.escalation_run_id
WHERE p.org_id = @org_id AND p.id = @id;

-- ListPageReplyUsers lists the people of a Page by id, with the username, the messenger's user
-- id and the display name of their Account link in the Identity space, empty without one, and the reason the Page
-- recorded for them when it was queued, empty for none: no_account_link when they had no Account link in any of its
-- Destinations' Identity spaces.
-- name: ListPageReplyUsers :many
SELECT u.id, u.public_id, u.name, u.login, coalesce(al.username, '')::text AS username,
       coalesce(al.external_id, '')::text AS external_id, coalesce(al.display_name, '')::text AS display_name,
       coalesce(pu.reason, '')::text AS reason
FROM page_users pu
JOIN users u ON u.org_id = pu.org_id AND u.id = pu.user_id
LEFT JOIN account_links al ON al.org_id = pu.org_id AND al.user_id = pu.user_id
                          AND al.identity_space = @identity_space::text
WHERE pu.org_id = @org_id AND pu.page_id = @page_id
ORDER BY u.id;

-- ListPageReplies lists the Thread replies of a Page with their state and the people each mentions: for a sent one,
-- those its Mention line did not leave out for length nor name by the plain name for want of a marker.
-- name: ListPageReplies :many
SELECT state, coalesce(paged_user_ids, '{}')::bigint[] AS paged_user_ids
FROM thread_replies
WHERE org_id = @org_id AND page_id = @page_id::bigint;

-- ListEndedPages lists, in id order after @after, the Pages still pending none of whose Thread replies is still to be
-- sent, which the delivery worker settles: their replies were sent, ended Not delivered or were withheld, as when their
-- Destination is Broken (C-32.FR-10). A Page of the kind call has no replies: the end of its call settles it.
-- name: ListEndedPages :many
SELECT p.id, p.alert_group_id
FROM pages p
WHERE p.org_id = @org_id AND p.state = 'pending' AND p.id > @after::bigint AND p.kind = 'mention'
  AND NOT EXISTS (SELECT 1
                  FROM thread_replies r
                  WHERE r.org_id = p.org_id AND r.page_id = p.id AND r.state IN ('collecting', 'pending'))
ORDER BY p.id
LIMIT @lim;

-- Queue one direct message for a Page, without the person's messenger id or message text.
-- name: InsertDirectMessage :exec
INSERT INTO direct_messages (org_id, public_id, page_id, alert_group_id, user_id, account_link_id, connection_id,
                             escalation_run_id, notification_rule_run_id, critical, state, created_at, next_attempt_at)
VALUES (@org_id, @public_id, @page_id, @alert_group_id, @user_id, @link_id::bigint, @connection_id,
        @run_id::bigint, @rule_run_id::bigint, @critical, 'waiting', @at, @at);

-- Only an explicit stop or start-over calls this. A completed rule or chain alone leaves the Page pending.
-- name: DropDirectMessages :many
WITH waiting AS (
    SELECT m.id FROM direct_messages m
    WHERE m.org_id = @org_id AND m.alert_group_id = @alert_group_id AND m.state = 'waiting' AND m.lease_until IS NULL
    ORDER BY m.id FOR NO KEY UPDATE
)
UPDATE direct_messages d SET state = 'dropped', ended_at = @at::timestamptz
FROM waiting w, connections c
WHERE d.org_id = @org_id AND d.id = w.id AND c.org_id = @org_id AND c.id = d.connection_id
RETURNING d.page_id, d.public_id, c.public_id AS connection_public_id;

-- Bound a visit even when a new Page is queued at the very same instant.
-- A short claim of heads can still expose other due Pages for the same people.
-- name: CountDueDirectMessages :one
SELECT count(*) FROM direct_messages m
JOIN connections c ON c.org_id = m.org_id AND c.id = m.connection_id AND c.type IN ('telegram', 'mattermost', 'slack', 'bridge')
WHERE m.org_id = @org_id AND m.state IN ('waiting', 'sending')
  AND m.next_attempt_at <= @due::timestamptz;

-- Pick a single head before skipping locks so another replica never takes a second
-- row of a person. A Page can take over an expired edit lease. Lock the two
-- rows together, then release the edit before inserting the Page's unique
-- lease. An expired send still has to recover its own attempt first.
-- name: ClaimDueDirectMessages :many
WITH heads AS MATERIALIZED (
    SELECT DISTINCT ON (m.connection_id, m.user_id) m.id, busy.id AS edit_id
    FROM direct_messages m
    JOIN connections c ON c.org_id = m.org_id AND c.id = m.connection_id AND c.type IN ('telegram', 'mattermost', 'slack', 'bridge')
    LEFT JOIN direct_messages busy ON busy.org_id = m.org_id AND busy.connection_id = m.connection_id
         AND busy.user_id = m.user_id AND busy.lease_until IS NOT NULL AND busy.id <> m.id
    WHERE m.org_id = @org_id AND m.state IN ('waiting', 'sending')
      AND m.next_attempt_at <= @due::timestamptz
      AND (sqlc.narg('skip_connections')::bigint[] IS NULL
           OR m.connection_id <> ALL (sqlc.narg('skip_connections')::bigint[]))
      AND (m.lease_until IS NULL OR m.lease_until <= @real_now::timestamptz)
      AND (busy.id IS NULL OR (busy.edit_state = 'due' AND busy.lease_until <= @real_now))
    ORDER BY m.connection_id, m.user_id, m.critical DESC, m.next_attempt_at, m.id
), due AS MATERIALIZED (
    SELECT d.id, h.edit_id FROM direct_messages d
    JOIN heads h ON h.id = d.id
    JOIN direct_messages holder ON holder.org_id = d.org_id AND holder.id = coalesce(h.edit_id, d.id)
    WHERE d.org_id = @org_id AND d.state IN ('waiting', 'sending')
      AND d.next_attempt_at <= @due::timestamptz AND (d.lease_until IS NULL OR d.lease_until <= @real_now)
      AND (h.edit_id IS NULL OR (holder.edit_state = 'due' AND holder.lease_until <= @real_now))
    ORDER BY d.critical DESC, d.next_attempt_at, d.id
    LIMIT @batch_size::bigint
    FOR NO KEY UPDATE OF d, holder SKIP LOCKED
), released AS (
    UPDATE direct_messages e SET lease_owner = NULL, lease_until = NULL
    FROM due
    WHERE e.org_id = @org_id AND e.id = due.edit_id AND e.edit_state = 'due' AND e.lease_until <= @real_now
    RETURNING e.id
), claimed AS (
    UPDATE direct_messages x
    SET lease_owner = @owner::text, lease_until = @until::timestamptz
    FROM due LEFT JOIN released ON released.id = due.edit_id
    WHERE x.org_id = @org_id AND x.id = due.id AND (due.edit_id IS NULL OR released.id IS NOT NULL)
    RETURNING x.id, x.connection_id, x.alert_group_id, x.user_id, x.critical, x.next_attempt_at
)
SELECT id, connection_id, alert_group_id, user_id FROM claimed ORDER BY critical DESC, next_attempt_at, id;

-- A send in flight keeps the first change provisional until its outcome.
-- Only a sent message goes due. Later changes cannot overwrite either.
-- name: CaptureDirectEdits :execrows
UPDATE direct_messages
SET edit_status = @status::text, edit_actor_user_id = sqlc.narg('actor_user_id')::bigint,
    edit_actor_service_account_id = sqlc.narg('actor_service_account_id')::bigint,
    edit_at = @at::timestamptz, edit_until = sqlc.narg('until')::timestamptz,
    edit_state = CASE WHEN state = 'sent' THEN 'due' ELSE 'none' END,
    edit_next_attempt_at = CASE WHEN state = 'sent' THEN @due::timestamptz END
WHERE org_id = @org_id AND alert_group_id = @alert_group_id AND account_link_id IS NOT NULL
  AND edit_status IS NULL AND (state = 'sent' OR (state = 'sending' AND lease_until IS NOT NULL));

-- Unlink locks the Account link before ON DELETE SET NULL touches the message.
-- Take the write lock directly, even for presses on different Alert Groups.
-- name: LockDirectRecipient :one
SELECT direct_link_version
FROM account_links
WHERE org_id = @org_id AND id = @id AND user_id = @user_id AND connection_id = @connection_id
  AND external_id = @external_id
FOR NO KEY UPDATE;

-- As for a press, serialize with deletion but let an ordinary save through.
-- Waiting on setWebhook here would hold the Account link needed to answer a
-- press. GetDirectAttempt checks the bot again after the message lock.
-- name: LockDirectSender :one
SELECT id FROM connections
WHERE org_id = @org_id AND id = @id AND deleted_at IS NULL
  AND (CASE WHEN type = 'bridge' THEN bridge_bot_version ELSE direct_bot_version END) = @bot_version::bigint
FOR KEY SHARE;

-- Lock only after the dispatcher locked the Alert Group. Check expiry after acquiring the lock.
-- name: LockDirectMessage :one
SELECT lease_until FROM direct_messages
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text
  AND (state IN ('waiting', 'sending') OR edit_state = 'due')
FOR NO KEY UPDATE;

-- Read afresh after the locks. A completed chain or rule still Pages, a stopped one does not.
-- name: GetDirectAttempt :one
SELECT m.id, m.public_id, m.page_id, m.user_id, m.connection_id, m.account_link_id, m.attempts, m.first_failed_at,
       coalesce(a.direct_link_version, 0)::bigint AS link_version,
       coalesce(m.direct_link_version, 0)::bigint AS original_link_version,
       coalesce(a.direct_refusal_version, 0)::bigint AS refusal_version,
       m.direct_refusal_version AS original_refusal_version, m.direct_bot_version AS delivered_bot_version,
       c.public_id AS connection_public_id, c.name AS connection_name, c.type AS messenger, c.version AS connection_version,
       (CASE WHEN c.type = 'bridge' THEN c.bridge_bot_version ELSE c.direct_bot_version END)::bigint AS current_bot_version,
       m.bridge_bot_version AS original_bot_version,
       c.bridge_info, coalesce(a.bridge_inbound_bot_version = c.bridge_bot_version, false)::boolean AS bridge_inbound,
       (m.snooze_button_seconds IS NOT NULL)::boolean AS buttons_frozen,
       m.chat_id, m.message_id, m.edit_status, m.edit_at, m.edit_until, m.edit_attempts, m.edit_first_failed_at,
       coalesce(actor.name, sa.name, '')::text AS edit_actor,
       coalesce(u.time_zone, o.time_zone)::text AS time_zone,
       (c.deleted_at IS NOT NULL)::boolean AS deleted, o.direct_messages AS enabled,
       (m.account_link_id IS NULL)::boolean AS unlinked,
       coalesce(a.external_id, '')::text AS account, coalesce(u.language, 'en')::text AS language,
       (u.status = 'active' AND u.role IN ('admin', 'responder'))::boolean AS eligible,
       r.chain_name, r.generation, (r.state = 'stopped' OR n.state = 'stopped')::boolean AS stopped,
       p.step_number, p.again, coalesce(p.importance, n.importance)::text AS importance,
       coalesce(s.name, '')::text AS schedule, coalesce(st.name, '')::text AS on_call_team,
       rt.name AS route, coalesce(m.snooze_button_seconds, rt.snooze_durations_seconds)::bigint[] AS snooze_durations_seconds,
       coalesce((SELECT string_agg(t.name, ', ' ORDER BY gt.joined_at, gt.team_id)
                 FROM alert_group_teams gt JOIN teams t ON t.org_id = gt.org_id AND t.id = gt.team_id
                 WHERE gt.org_id = m.org_id AND gt.alert_group_id = m.alert_group_id), '')::text AS teams,
       -- Before a warning takes a token, honor a critical Page already due and
       -- the same account's shared wait, including the margin after a refusal.
       -- A provider error has its own retry deadline, checked only once due.
       coalesce((SELECT min(earlier.next_attempt_at) FROM direct_messages earlier
                 WHERE NOT m.critical AND earlier.org_id = m.org_id AND earlier.connection_id = m.connection_id
                   AND earlier.user_id = m.user_id AND earlier.critical AND earlier.state = 'waiting'
                   AND (earlier.next_attempt_at <= @due::timestamptz OR
                        (earlier.created_at <= @due::timestamptz AND earlier.last_error_class IS NULL
                         AND earlier.account_link_id = m.account_link_id))),
                '0001-01-01 00:00:00+00')::timestamptz AS critical_at,
       coalesce((SELECT max(prev.sent_at) FROM direct_messages prev
                 WHERE prev.org_id = m.org_id AND prev.connection_id = m.connection_id AND prev.user_id = m.user_id),
                '0001-01-01 00:00:00+00')::timestamptz AS last_sent_at
FROM direct_messages m
JOIN organizations o ON o.id = m.org_id
JOIN users u ON u.org_id = m.org_id AND u.id = m.user_id
JOIN connections c ON c.org_id = m.org_id AND c.id = m.connection_id
LEFT JOIN users actor ON actor.org_id = m.org_id AND actor.id = m.edit_actor_user_id
LEFT JOIN service_accounts sa ON sa.org_id = m.org_id AND sa.id = m.edit_actor_service_account_id
JOIN pages p ON p.org_id = m.org_id AND p.id = m.page_id
JOIN escalation_runs r ON r.org_id = m.org_id AND r.id = m.escalation_run_id
JOIN notification_rule_runs n ON n.org_id = m.org_id AND n.id = m.notification_rule_run_id
JOIN routes rt ON rt.org_id = m.org_id AND rt.id = @route_id
LEFT JOIN account_links a ON a.org_id = m.org_id AND a.id = m.account_link_id
    AND a.user_id = m.user_id AND a.connection_id = m.connection_id
LEFT JOIN schedules s ON s.org_id = p.org_id AND s.id = p.schedule_id
LEFT JOIN teams st ON st.org_id = s.org_id AND st.id = s.team_id
WHERE m.org_id = @org_id AND m.id = @id;

-- A Bridge can replay the first offer even after lease recovery. Freeze the
-- link and refusal versions with that offer. An older sender froze the bot alone.
-- name: StartDirectSend :execrows
UPDATE direct_messages SET state = 'sending', lease_until = @until::timestamptz,
    direct_link_version = CASE WHEN bridge_bot_version IS NULL AND sqlc.narg('bot_version')::bigint IS NOT NULL
                               THEN @link_version::bigint ELSE direct_link_version END,
    direct_refusal_version = CASE WHEN bridge_bot_version IS NULL AND sqlc.narg('bot_version')::bigint IS NOT NULL
                                  THEN @refusal_version::bigint ELSE direct_refusal_version END,
    bridge_bot_version = coalesce(bridge_bot_version, sqlc.narg('bot_version')::bigint),
    snooze_button_seconds = coalesce(snooze_button_seconds, @button_seconds::bigint[])
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text AND lease_until > @real_now::timestamptz;

-- A refusal by the limiter or a 429 does not spend a retry.
-- name: RecordDirectAttempt :execrows
UPDATE direct_messages SET state = @state, reason = sqlc.narg('reason'), lease_owner = NULL, lease_until = NULL,
    ended_at = CASE WHEN @state = 'waiting' THEN NULL ELSE @at::timestamptz END,
    next_attempt_at = @due::timestamptz, chat_id = sqlc.narg('chat_id'), message_id = sqlc.narg('message_id'),
    sent_at = CASE WHEN @state = 'sent' THEN @at::timestamptz END,
    direct_link_version = CASE WHEN @state = 'sent' THEN nullif(@link_version::bigint, 0)
                               WHEN @state = 'waiting' THEN direct_link_version END,
    direct_bot_version = CASE WHEN @state = 'sent' AND @link_version::bigint <> 0 THEN @bot_version::bigint END,
    snooze_buttons_confirmed = (@state = 'sent' AND NOT @plain::boolean),
    snooze_button_seconds = coalesce(sqlc.narg('offered_seconds')::bigint[], snooze_button_seconds),
    edit_state = CASE WHEN @state = 'sent' AND edit_status IS NOT NULL AND account_link_id IS NOT NULL THEN 'due' ELSE 'none' END,
    edit_next_attempt_at = CASE WHEN @state = 'sent' AND edit_status IS NOT NULL AND account_link_id IS NOT NULL THEN @at::timestamptz END,
    edit_status = CASE WHEN @state = 'sent' AND account_link_id IS NOT NULL THEN edit_status END,
    edit_at = CASE WHEN @state = 'sent' AND account_link_id IS NOT NULL THEN edit_at END,
    edit_until = CASE WHEN @state = 'sent' AND account_link_id IS NOT NULL THEN edit_until END,
    edit_actor_user_id = CASE WHEN @state = 'sent' AND account_link_id IS NOT NULL THEN edit_actor_user_id END,
    edit_actor_service_account_id = CASE WHEN @state = 'sent' AND account_link_id IS NOT NULL THEN edit_actor_service_account_id END,
    attempts = attempts + CASE WHEN @counted::boolean THEN 1 ELSE 0 END,
    last_error_class = CASE WHEN @cancelled::boolean THEN last_error_class ELSE sqlc.narg('error_class')::text END,
    first_failed_at = CASE WHEN sqlc.narg('error_class')::text = 'transient'
                           THEN coalesce(first_failed_at, @at::timestamptz) ELSE first_failed_at END
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text AND lease_until > @real_now::timestamptz;

-- Move the waiting set to the shared spacing or token deadline together. Otherwise a clock
-- advance between two separate deferrals can let a warning pass a critical Page.
-- Leave a row being stopped by another transaction to that transaction. A row queued
-- concurrently sees the same shared wait in GetDirectAttempt. When it extends
-- a provider retry, clear the class as on an individual limiter refusal.
-- A longer retry, the attempt count and first failure time stay untouched.
-- name: SpaceDirectMessages :exec
UPDATE direct_messages m SET next_attempt_at = @until::timestamptz, last_error_class = NULL
WHERE m.org_id = @org_id AND m.id IN (
    SELECT d.id FROM direct_messages d
    WHERE d.org_id = @org_id AND d.connection_id = @connection_id AND d.user_id = @user_id
      AND d.state = 'waiting' AND d.lease_until IS NULL AND d.next_attempt_at < @until
    FOR NO KEY UPDATE SKIP LOCKED
);

-- name: TelegramChatHold :one
SELECT coalesce(max(held_until), '0001-01-01 00:00:00+00')::timestamptz AS held_until
FROM telegram_chat_holds
WHERE org_id = @org_id AND connection_id = @connection_id AND chat_id = @chat_id;

-- A prepared post, edit or reply can wait for its turn after taking a token.
-- Read the latest chat hold and the Connection bucket in a single snapshot
-- before HTTP. A future refill with one token is the hold set by HoldBucket.
-- The adapter supplies the chat. When the local gate prevents calling it,
-- use the channel or discussion group of the Destination on this Connection.
-- name: TelegramSendHold :one
SELECT coalesce((SELECT max(h.held_until) FROM telegram_chat_holds h
                 WHERE h.org_id = @org_id AND h.connection_id = @connection_id
                   AND h.chat_id = CASE WHEN @destination_id::bigint = 0 THEN @chat_id::text ELSE (
                       SELECT CASE WHEN @discussion::boolean THEN d.telegram_discussion_chat_id::text
                                   ELSE coalesce(d.telegram_channel_chat_id::text, d.telegram_channel_id) END
                       FROM destinations d
                       WHERE d.org_id = @org_id AND d.id = @destination_id AND d.connection_id = @connection_id
                   ) END),
                '0001-01-01 00:00:00+00')::timestamptz AS chat_until,
       coalesce((SELECT b.refilled_at FROM rate_limit_buckets b
                 WHERE b.org_id = @org_id AND b.subject_kind = 'connection'
                   AND b.subject_id = @connection_id AND b.tokens = 1),
                '0001-01-01 00:00:00+00')::timestamptz AS connection_until;

-- Keep the Alert Group and direct message locks if a refusal must re-render
-- the delivery. Root edits take the delivery before the Connection bucket.
-- name: SavepointDirectBucket :exec
SAVEPOINT direct_bucket;

-- name: RollbackDirectBucket :exec
ROLLBACK TO SAVEPOINT direct_bucket;

-- All replicas take the Connection bucket first, then see the previous writer's chat in a new statement.
-- name: LockTelegramBucket :one
SELECT refilled_at FROM rate_limit_buckets
WHERE org_id = @org_id AND subject_kind = 'connection' AND subject_id = @connection_id
FOR UPDATE;

-- name: HoldTelegramChat :one
INSERT INTO telegram_chat_holds (org_id, connection_id, chat_id, held_until, limited_at)
VALUES (@org_id, @connection_id, @chat_id, @until, @at)
ON CONFLICT (org_id, connection_id, chat_id, limited_at) DO UPDATE
    SET held_until = greatest(telegram_chat_holds.held_until, excluded.held_until)
WHERE telegram_chat_holds.org_id = @org_id
RETURNING held_until;

-- The chat keeps the longest of its own delays. The Connection takes the deadline
-- of the later answer of each pair, including when an earlier answer commits last.
-- name: TelegramDeadlines :one
SELECT coalesce(max(held_until) FILTER (WHERE chat_id = @chat_id),
                '0001-01-01 00:00:00+00')::timestamptz AS chat_until,
       coalesce(max(CASE WHEN limited_at > @at::timestamptz THEN held_until
                         WHEN limited_at < @at::timestamptz THEN @until::timestamptz
                         ELSE greatest(held_until, @until::timestamptz) END)
                FILTER (WHERE chat_id <> @chat_id),
                '0001-01-01 00:00:00+00')::timestamptz AS connection_until
FROM telegram_chat_holds
WHERE org_id = @org_id AND connection_id = @connection_id
  AND (chat_id = @chat_id OR limited_at BETWEEN @since::timestamptz AND @through::timestamptz);

-- name: PruneTelegramChatHolds :execrows
DELETE FROM telegram_chat_holds h
WHERE h.org_id = @org_id AND (h.connection_id, h.chat_id, h.limited_at) IN (
    SELECT v.connection_id, v.chat_id, v.limited_at FROM telegram_chat_holds v
    WHERE v.org_id = @org_id AND v.limited_at < @before::timestamptz AND v.held_until <= @due::timestamptz
    ORDER BY v.limited_at, v.connection_id, v.chat_id LIMIT @batch_size::integer FOR UPDATE SKIP LOCKED
);

-- After the bot lookup the worker reads the Account link again under this
-- lease. An unlink during the lookup needs the same owner to retire the edit.
-- name: RenewDirectEdit :execrows
UPDATE direct_messages SET lease_until = @until::timestamptz
WHERE org_id = @org_id AND id = @id AND edit_state = 'due'
  AND lease_owner = @owner::text AND lease_until > @real_now::timestamptz;

-- Only a removed Account link can discard the first change. A link
-- moved to another Connection still has its id. No change touches the Page.
-- name: RecordDirectEdit :execrows
UPDATE direct_messages
SET lease_owner = NULL, lease_until = NULL, edit_state = @state,
    edit_error = sqlc.narg('error')::text,
    edit_next_attempt_at = CASE WHEN @state = 'due' THEN @due::timestamptz END,
    edit_attempts = edit_attempts + CASE WHEN @counted::boolean THEN 1 ELSE 0 END,
    edit_first_failed_at = coalesce(edit_first_failed_at, sqlc.narg('failed_at')::timestamptz),
    edit_status = CASE WHEN @state <> 'none' THEN edit_status END,
    edit_at = CASE WHEN @state <> 'none' THEN edit_at END,
    edit_until = CASE WHEN @state <> 'none' THEN edit_until END,
    edit_actor_user_id = CASE WHEN @state <> 'none' THEN edit_actor_user_id END,
    edit_actor_service_account_id = CASE WHEN @state <> 'none' THEN edit_actor_service_account_id END
WHERE org_id = @org_id AND id = @id AND edit_state = 'due'
  AND (@state <> 'none' OR account_link_id IS NULL)
  AND lease_owner = @owner::text AND lease_until > @real_now::timestamptz;

-- A press on an unlinked message still gets a private answer. In one
-- snapshot prefer the signed Page over another message with the same
-- external ids. Until a Bridge send settles, only its signed id and
-- original bot can identify a possible press. It cannot run a Command.
-- name: GetDirectBinding :one
SELECT m.public_id, m.user_id, m.account_link_id, m.alert_group_id, g.public_id AS group_public_id,
       (m.state <> 'sent')::boolean AS pending,
       coalesce(u.language, 'en')::text AS language,
       (CASE WHEN m.snooze_buttons_confirmed THEN m.snooze_button_seconds ELSE '{}' END)::bigint[] AS snooze_durations_seconds
FROM direct_messages m
JOIN connections c ON c.org_id = m.org_id AND c.id = m.connection_id AND c.deleted_at IS NULL
JOIN alert_groups g ON g.org_id = m.org_id AND g.id = m.alert_group_id
JOIN users u ON u.org_id = m.org_id AND u.id = m.user_id
WHERE m.org_id = @org_id AND m.connection_id = @connection_id
  AND (c.type <> 'bridge' OR m.bridge_bot_version = c.bridge_bot_version)
  AND (NOT @bridge_chat::boolean OR c.type = 'bridge')
  AND ((m.state = 'sent' AND (c.type NOT IN ('slack', 'bridge') OR m.snooze_buttons_confirmed)
        AND (m.public_id = @public_id OR @bridge_chat::boolean)
        AND m.chat_id = @chat_id::text AND m.message_id = @message_id::text)
       OR (@bridge_chat::boolean AND m.public_id = @public_id
           AND m.state IN ('sending', 'waiting') AND cardinality(m.snooze_button_seconds) > 0))
ORDER BY (m.public_id = @public_id) DESC, m.id DESC
LIMIT 1;

-- Recheck the exact sent message and the original Account link in the
-- dispatcher's transaction. A new link to the same person cannot substitute.
-- The recipient lock already excludes newer marks. Return the revisions
-- recorded on delivery. LockDirectSender checks the bot after any wait here.
-- name: LockDirectPress :one
SELECT u.role, u.status, r.snooze_durations_seconds, m.direct_link_version, m.direct_bot_version,
       (CASE WHEN m.snooze_buttons_confirmed THEN m.snooze_button_seconds ELSE '{}' END)::bigint[] AS button_seconds
FROM direct_messages m
JOIN connections c ON c.org_id = m.org_id AND c.id = m.connection_id AND c.deleted_at IS NULL
JOIN account_links a ON a.org_id = m.org_id AND a.id = m.account_link_id AND a.user_id = m.user_id
    AND a.connection_id = m.connection_id
JOIN users u ON u.org_id = m.org_id AND u.id = m.user_id
JOIN routes r ON r.org_id = m.org_id AND r.id = @route_id
WHERE m.org_id = @org_id AND (c.type NOT IN ('slack', 'bridge') OR m.snooze_buttons_confirmed)
  -- Hold the original bot through the Command. A key share alone allows
  -- concurrent changes of the token or URL.
  AND (c.type <> 'bridge' OR EXISTS (
      SELECT 1 FROM connections bot
      WHERE bot.org_id = m.org_id AND bot.id = m.connection_id AND bot.deleted_at IS NULL
        AND bot.bridge_bot_version = m.bridge_bot_version FOR SHARE OF bot))
  AND m.public_id = @public_id AND m.alert_group_id = @alert_group_id
  AND m.user_id = @user_id AND m.account_link_id = @link_id::bigint AND m.state = 'sent'
  AND m.connection_id = @connection_id AND m.chat_id = @chat_id::text AND m.message_id = @message_id::text
  AND a.identity_space = @identity_space AND a.external_id = @external_id
FOR SHARE OF m, u, r
FOR KEY SHARE OF c;

-- Read the address and negotiated capabilities once for the whole projection, including all shortening attempts.
-- name: ProfileBridgeTarget :one
SELECT coalesce(d.bridge_channel_id, '')::text AS bridge_channel_id, c.bridge_info
FROM destinations d
JOIN connections c ON c.org_id = d.org_id AND c.id = d.connection_id
WHERE d.org_id = @org_id AND d.id = @destination_id AND d.connection_id = @connection_id::bigint AND d.type = 'bridge';

-- Keep the numeric event keys intact for mixed workers and Timeline previews.
-- name: StoreReplyProfile :execrows
UPDATE thread_replies
SET event_data = jsonb_set(coalesce(event_data, '{}'::jsonb), '{_profile}', @payload::jsonb)
WHERE org_id = @org_id AND id = @id AND lease_owner = @owner::text
  AND lease_until > @now::timestamptz AND event_seqs = @seqs::bigint[];

-- name: GetStormStyle :one
-- Read once for the batch. A Storm uses only its own palette entry.
SELECT CASE WHEN u.phase = 'active' THEN o.message_status_styles->'storm' END::jsonb AS style
FROM message_profile_upgrade u
JOIN organizations o ON o.id = u.org_id
WHERE u.org_id = @org_id;

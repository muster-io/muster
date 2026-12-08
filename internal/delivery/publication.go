// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
)

// Publications that need more than one call (C-11.FR-11, FR-12, FR-13): the late Publication of an Alert Group that
// resolved while its first Publication waited, the possible duplicate after a Publication whose outcome was never
// recorded, and the Root message deleted in the messenger. Their notes are rendered in the language and time zone of
// the message (C-12.FR-3); they are added at call time and never change the hash of the Desired state.
//
// A bridge keeps idempotency keys (C-22.FR-6, Idempotent): every retry of a Publication carries the key of its first
// attempt, whose start is kept, so the bridge posts it once. Its possible duplicate is decided by the outcome, not
// before the call: a retry after a started Publication records one when its answer is not replayed — the bridge did not
// know the key — and none when it is.

// The release of an Alert Group that no Maintenance window keeps back any more (C-34.FR-17 to FR-19), which delivery
// decides from the groups.Release of the rendering of its maintenance_ended, whatever released it: a window's end,
// early close, change or deletion in the batches of its work rows, or the Alert Group's own moment — a rise to Urgent,
// a Team or an Integration that joined, a move. Enqueue releases its deliveries in one statement (release) and renders
// it as any other change, with these differences:
//
//   - resolved while kept back, it is published nowhere new: its deliveries never published are withheld with the
//     reason resolved_in_maintenance, "Not posted: resolved during a Maintenance window", and the Root messages it had
//     before the window get their final update, the mark of the window gone (C-34.FR-17);
//   - open and never published, it is published in every Destination it reaches now, the Destinations it reached
//     meanwhile included, as its first Publication, Loud as its maintenance_ended with the Mentions of
//     new_alert_group, Quiet in its status when acknowledged or snoozed, through the limiters, Urgent first; a Storm of
//     the Route still active holds it unless it is Urgent, and the release never joins or starts a Storm (C-34.FR-18,
//     C-11.FR-6); each of its Root messages carries the mark of the release (ReleasedNote), and its first Publication
//     starts its ack timeout and its chains through MarkPublished, as any first Publication does;
//   - open and published before, its Root messages are brought to date with the mark of the window removed, one Thread
//     reply of maintenance_ended, Loud when it is firing and nobody owns it, is sent in each Destination where it has a
//     Root message, and each Destination it reached meanwhile publishes it as its destination_joined, which the
//     dispatcher records at the release (C-34.FR-19, C-26.FR-5).

// release is the statement of the release of the Alert Group of the rendering r by r.Released, in the dispatcher's
// transaction, after the locks Enqueue takes — the Route's and the Teams' membership locks and the Route's Storm st —
// and before Enqueue locks any delivery (ReleaseMaintenance): every hold of a window ends, a held delivery is due now,
// and the deliveries never published are settled by the release. st holds the first Publication of an Alert Group
// that is not Urgent. The deliveries it makes due carry the receipt of the Snapshot behind the release, none for a
// window's moment (r.ReceivedAt), so that the latency of delivery never counts the window (NFR-2).
func (s *Service) release(ctx context.Context, q queries, r groups.Rendering, st *storm, now time.Time) error {
	g, rel := r.Group, r.Released
	p := dbgen.ReleaseMaintenanceParams{OrgID: s.orgID, AlertGroupID: g.ID, Resolved: rel.Resolved,
		Publish: !rel.Published, Loud: rel.Loud, PublishedAfter: markOf(rel), Now: now}
	if st != nil && !g.Urgent {
		p.HeldByStormID = pgtype.Int8{Int64: st.id, Valid: true}
	}
	if r.ReceivedAt != nil {
		p.ReceivedAt = pgtype.Timestamptz{Time: r.ReceivedAt.UTC(), Valid: true}
	}
	if err := q.ReleaseMaintenance(ctx, p); err != nil {
		return fmt.Errorf("release the deliveries of alert group #%d from its maintenance windows: %w", g.Number, err)
	}
	return nil
}

// firstRelease reports whether the rendering releases an open Alert Group never published before, whose deliveries
// the release makes its first Publication (C-34.FR-18).
func firstRelease(r groups.Rendering) bool {
	return r.Released != nil && !r.Released.Resolved && !r.Released.Published
}

// releaseReplies reports whether the Thread reply of the maintenance_ended of the rendering is sent: only for an open
// Alert Group published before the window, in the Destinations where it has a Root message (C-34.FR-19); one never
// published has its Publication instead.
func releaseReplies(r groups.Rendering) bool {
	return r.Released != nil && !r.Released.Resolved && r.Released.Published
}

// markOf is published_after_maintenance_at of the deliveries of a first Publication at the release rel: the end of the
// window that released it, or '-infinity' for the mark without a time when no window's end released it.
func markOf(rel *groups.Release) pgtype.Timestamptz {
	if rel.End == nil {
		return pgtype.Timestamptz{InfinityModifier: pgtype.NegativeInfinity, Valid: true}
	}
	return pgtype.Timestamptz{Time: rel.End.UTC(), Valid: true}
}

// releasedMark adds to the message m of the leased delivery row the mark of its release, when its Root message was
// first published at the release of a Maintenance window (published_after_maintenance_at, C-34.FR-18): at every call,
// its Publication and its edits, of a Root message; an outgoing webhook renders its requests from its templates.
func releasedMark(row dbgen.GetLeasedDeliveryRow, m Message) Message {
	at := row.PublishedAfterMaintenanceAt
	if !at.Valid || sendsRequests(row.DestinationType) || m.Kind != messages.KindRoot {
		return m
	}
	if at.InfinityModifier != pgtype.Finite {
		return messages.ReleasedNote(m, nil)
	}
	end := at.Time.UTC()
	return messages.ReleasedNote(m, &end)
}

// settleResolved decides, when an Alert Group resolves, its first Publication in a Destination that is still pending
// (C-11.FR-11, FR-19): withheld while the Destination is Broken; Quiet with the late note when it waited for a
// RetryAfter or for Transient retries within the budget.
func (s *Service) settleResolved(ctx context.Context, q queries, deliveryID int64, now time.Time) error {
	return q.SettleResolvedPublication(ctx, dbgen.SettleResolvedPublicationParams{OrgID: s.orgID, ID: deliveryID,
		Now: now})
}

// publicationNotes adds to the message of a first Publication its notes: the late note of an Alert Group still
// resolved, and the note of a Root message published again after a deletion. late says whether the late note is
// there.
func publicationNotes(ctx context.Context, q queries, org int64, row dbgen.GetLeasedDeliveryRow, m Message) (Message,
	bool, error) {
	late := false
	if row.LateNote && row.GroupStatus == string(groups.StatusResolved) && row.GroupResolvedAt.Valid {
		m = messages.LateNote(m, row.GroupCreatedAt, row.GroupResolvedAt.Time)
		late = true
	}
	if row.RepublishedAfterDelete {
		at, err := q.GetLatestRepublishedAt(ctx, dbgen.GetLatestRepublishedAtParams{OrgID: org,
			AlertGroupID: row.AlertGroupID, DestinationID: row.DestinationID})
		if err != nil {
			return m, false, fmt.Errorf("read when the root message was deleted: %w", err)
		}
		if at.Year() > 1 {
			m = messages.DeletedNote(m, at)
		}
	}
	return m, late, nil
}

// possibleDuplicate records, before a Publication whose earlier start was never recorded as taken or refused, that
// the messenger may show it twice (C-11.FR-12): possible_duplicate, the delivery event and, once committed, the
// delivery_possible_duplicate line. The Publication goes ahead: never skipped, never searched for in the messenger.
func (w *Worker) possibleDuplicate(ctx context.Context, q queries, org int64, row dbgen.GetLeasedDeliveryRow,
	now time.Time, logs *after) error {
	if err := q.MarkPossibleDuplicate(ctx, dbgen.MarkPossibleDuplicateParams{OrgID: org, ID: row.ID,
		Owner: w.Lease.Owner, Now: now}); err != nil {
		return fmt.Errorf("mark the possible duplicate: %w", err)
	}
	if err := hintGroup(ctx, q, org, row.AlertGroupPublicID); err != nil {
		return err
	}
	return duplicateRecorded(ctx, q, org, row, now, logs)
}

// duplicateRecorded records, once possible_duplicate of the delivery row is set, the possible_duplicate delivery event
// and, once committed, the delivery_possible_duplicate line: before the call for most adapters, from the outcome for
// an Idempotent one.
func duplicateRecorded(ctx context.Context, q queries, org int64, row dbgen.GetLeasedDeliveryRow, now time.Time,
	logs *after) error {
	if err := RecordEvent(ctx, q, org, Event{At: now, DestinationID: row.DestinationID, AlertGroupID: groupOf(row),
		StormID: int8Of(row.StormID), Kind: EventPossibleDuplicate}); err != nil {
		return err
	}
	destination, group := row.DestinationPublicID, row.AlertGroupPublicID
	logs.add(func(ctx context.Context, log *logging.Logger) {
		log.Log(ctx, logging.DeliveryPossibleDuplicate, logging.F("destination", destination),
			logging.F("group", group))
	})
	return nil
}

// rootOf is a delivery whose Root message the messenger reports deleted: its Alert Group with its public_id, or the
// Storm of a Storm summary, whether the Alert Group is resolved, and whether the Root message was published again once
// already.
type rootOf struct {
	delivery, destination int64
	group, storm          *int64
	groupPublicID         string
	resolved, republished bool
}

// RootDeleted starts at once the deleted Root message flow (C-11.FR-13) for a message_deleted event of the Bridge
// Connection connectionID (C-22.FR-10) when messageID is the current Root message of a delivery to a Bridge
// Destination of the Connection, not deleted: the Root message of an open Alert Group is published again, Quietly,
// with the deletion note, and the delivery workers are woken; the republished one, or one of a resolved Alert Group,
// marks the pair deleted in the messenger. Any other message — an older Root message a republication past the edit
// window replaced, a Thread reply, a message of another Connection, or the Root message of a delivery that retires or
// ended — changes nothing; a retiring delivery learns of the deletion from the gone answer to its final edit. As after
// a gone answer, it locks the delivery row only, never the Alert Group before it (D307).
func (s *Service) RootDeleted(ctx context.Context, connectionID int64, messageID string) error {
	err := s.store.inTx(ctx, func(q queries) error {
		r, err := q.LockBridgeDeletedRoot(ctx, dbgen.LockBridgeDeletedRootParams{OrgID: s.orgID,
			ConnectionID: pgtype.Int8{Int64: connectionID, Valid: true}, MessageID: messageID})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock the delivery of the deleted root message: %w", err)
		}
		return rootGone(ctx, q, s.orgID, rootOf{delivery: r.ID, destination: r.DestinationID,
			group: int8Of(r.AlertGroupID), storm: int8Of(r.StormID), groupPublicID: r.GroupPublicID,
			resolved: r.Resolved, republished: r.RepublishedAfterDelete}, s.clock.Now().UTC())
	})
	if err != nil {
		return fmt.Errorf("handle the deleted root message of the connection %d: %w", connectionID, err)
	}
	return nil
}

// rootGone is the deleted Root message flow (C-11.FR-13): the Root message of an open Alert Group is published again
// once, Quietly, with the note and a new Thread, its pending Thread replies waiting for it; a Root message published
// again already, or one of a resolved Alert Group, marks the pair deleted in the messenger, which is left alone and
// whose pending Thread replies are dropped.
func rootGone(ctx context.Context, q queries, org int64, r rootOf, now time.Time) error {
	if !r.resolved && !r.republished {
		n, err := q.ResetForRepublish(ctx, dbgen.ResetForRepublishParams{OrgID: org, ID: r.delivery, Now: now})
		if err != nil {
			return fmt.Errorf("publish the deleted root message again: %w", err)
		}
		if n == 0 {
			return nil
		}
		if err := hintGroup(ctx, q, org, r.groupPublicID); err != nil {
			return err
		}
		if err := RecordEvent(ctx, q, org, Event{At: now, DestinationID: r.destination, AlertGroupID: r.group,
			StormID: r.storm, Kind: EventRepublished,
			Loudness: deliveryEvent(DeliveryRepublication).Loudness}); err != nil {
			return err
		}
		return q.NotifyDelivery(ctx, Channel)
	}
	n, err := q.MarkDeletedInMessenger(ctx, dbgen.MarkDeletedInMessengerParams{OrgID: org, ID: r.delivery, Now: now})
	if err != nil {
		return fmt.Errorf("mark the root message deleted in the messenger: %w", err)
	}
	if n == 0 {
		return nil
	}
	if err := hintGroup(ctx, q, org, r.groupPublicID); err != nil {
		return err
	}
	if err := q.DropPendingReplies(ctx, dbgen.DropPendingRepliesParams{OrgID: org,
		DeliveryID: r.delivery}); err != nil {
		return fmt.Errorf("drop the thread replies of the deleted root message: %w", err)
	}
	return RecordEvent(ctx, q, org, Event{At: now, DestinationID: r.destination, AlertGroupID: r.group,
		StormID: r.storm, Kind: EventDeletedInMessenger})
}

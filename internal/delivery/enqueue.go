// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/routing"
)

// Form is how a lifecycle event appears in a messenger (the last column of the lifecycle event tables): a new Root
// message, an update of it, a Thread reply, both, or nothing. The Root message follows its Desired state whatever the
// form; a Loud event is always a new message, and an edit is always Quiet (C-11.FR-7).
type Form string

// The messenger forms of the lifecycle events.
const (
	FormPublication    Form = "publication"
	FormUpdate         Form = "update"
	FormReply          Form = "reply"
	FormReplyAndUpdate Form = "reply_and_update"
	FormNothing        Form = "nothing"
)

// VariantSystem is resolved by the system (C-09.FR-22), whose row differs from a person's Resolve (C-10.FR-15, the
// variant groups.VariantCommand); the groups package records both as one event.
const VariantSystem groups.Variant = "system"

// Row is one row of the lifecycle event tables as delivery reads it: its event and variant and its messenger form. Its
// loudness and Mentions are those the event was recorded with (groups.Recorded), which the Loud events of the Alert
// Group's Route decided when it was recorded (C-36.FR-2 to FR-4): delivery takes them from the event, never from a
// table of its own.
type Row struct {
	Event   groups.Event
	Variant groups.Variant
	Form    Form
}

// Table is the closed table of the lifecycle events of C-09.FR-22, C-10.FR-15, C-17.FR-11, C-25, C-26, C-30 and C-32
// that delivery turns into messages (C-11.FR-20), keyed by event and variant: an event whose rows differ by actor or reason has a row
// per variant. moved_to_default_route changes the Destinations of the Alert Group (C-09.FR-19): the final edit in those
// it leaves, a Quiet Publication in those it joins, an update in those of both. destination_joined is a new Root message
// in the Destination it names only (C-26.FR-5, C-11.FR-20 revised); the others see an update. paged is a Thread reply
// only in the Destinations of its Page, those of its chain (C-32.FR-8, where.go); the paged of a call through a
// Notification gateway shows nothing, as the gateway calls (C-32.FR-9). page_not_delivered and
// escalation_step_skipped show nothing in a messenger (C-30.FR-7, C-32.FR-14): outgoing webhooks in events mode receive
// them. escalation_webhook shows nothing in a messenger either, and goes only to the outgoing webhook Destination its
// step names, whether or not the Alert Group is delivered there (C-32.FR-13, C-15.FR-2 revised): queueEvents.
// assignees_changed edits the Root messages Quietly, whose item 7 names the Assignees (C-32.FR-12, C-11.FR-20 revised).
// alerts_added that removes the acknowledgement is a Thread reply and the update of the Root message to firing
// (C-36.FR-6). maintenance_started updates the Root messages an Alert Group has with the mark "In a Maintenance window
// until {time}" (C-34.FR-11, FR-13); the re-render of maintenance_ended takes the mark away and releases what was kept
// back (publication.go, C-34.FR-17 to FR-19): firing, it is the Thread reply "The Maintenance window ended: still
// firing, {N} alerts" of an Alert Group published before the window, whose Root messages are updated, and the
// Publication of one never published, which is no row of this table; acknowledged, snoozed or resolved, its Root
// messages are updated or it is published Quietly. The five events of Attach and Detach are those of C-37.FR-15:
// attached edits the Root messages of the Alert Group to its line and replies in its Thread, detached edits them back
// to its status and replies, status_followed updates its line — on a resolve, the Root message of its resolved status
// — and alert_group_attached and alert_group_detached update the line "Attached: …" of the main Alert Group, whose
// Thread stays for the problem itself (C-37.FR-10, FR-11). Every other event of an Alert Group attached before or after
// its change (Rendering.Attached) shows only as an update of its line, its Thread replies dropped (C-37.FR-7). Whether
// a Publication or a Thread reply of a row is Loud is the event's (Row).
var Table = []Row{
	{groups.EventCreated, groups.VariantAny, FormPublication},
	{groups.EventAlertsAdded, groups.VariantFiring, FormReply},
	{groups.EventAlertsAdded, groups.VariantAcknowledged, FormReplyAndUpdate},
	{groups.EventAlertsAdded, groups.VariantSnoozed, FormUpdate},
	{groups.EventAlertsAdded, groups.VariantRemoves, FormReplyAndUpdate},
	{groups.EventAlertReplaced, groups.VariantAny, FormReply},
	{groups.EventAlertResolved, groups.VariantAny, FormUpdate},
	{groups.EventAlertContinued, groups.VariantAny, FormUpdate},
	{groups.EventAnnotationsChanged, groups.VariantAny, FormUpdate},
	{groups.EventSeverityRaised, groups.VariantAny, FormUpdate},
	{groups.EventTeamJoined, groups.VariantAny, FormUpdate},
	{groups.EventUrgencyRaised, groups.VariantRemoves, FormReply},
	{groups.EventUrgencyRaised, groups.VariantRemovesNone, FormUpdate},
	{groups.EventReopened, groups.VariantFiring, FormReply},
	{groups.EventReopened, groups.VariantAcknowledged, FormReply},
	{groups.EventReopened, groups.VariantSnoozed, FormUpdate},
	{groups.EventSnoozeEnded, groups.VariantAny, FormReply},
	{groups.EventResolved, VariantSystem, FormReplyAndUpdate},
	{groups.EventMovedToDefaultRoute, groups.VariantAny, FormUpdate},
	{groups.EventMaintenanceStarted, groups.VariantAny, FormUpdate},
	{groups.EventMaintenanceEnded, groups.VariantFiring, FormReply},
	{groups.EventMaintenanceEnded, groups.VariantAcknowledged, FormNothing},
	{groups.EventMaintenanceEnded, groups.VariantSnoozed, FormNothing},
	{groups.EventMaintenanceEnded, groups.VariantResolved, FormNothing},
	{groups.EventUnknownTeamValue, groups.VariantAny, FormNothing},
	{groups.EventPaged, groups.VariantAny, FormReply},
	{groups.EventPaged, groups.VariantCall, FormNothing},
	{groups.EventPaged, groups.VariantDirectMessage, FormNothing},
	{groups.EventPageNotDelivered, groups.VariantAny, FormNothing},
	{groups.EventEscalationStepSkipped, groups.VariantAny, FormNothing},
	{groups.EventEscalationWebhook, groups.VariantAny, FormNothing},
	{groups.EventAssigneesChanged, groups.VariantAny, FormUpdate},
	{groups.EventDestinationJoined, groups.VariantFiring, FormPublication},
	{groups.EventDestinationJoined, groups.VariantAcknowledged, FormPublication},
	{groups.EventDestinationJoined, groups.VariantSnoozed, FormPublication},
	{groups.EventUnacknowledged, groups.VariantOwnerReleased, FormReplyAndUpdate},
	{groups.EventAcknowledged, groups.VariantAny, FormUpdate},
	{groups.EventTakeover, groups.VariantAny, FormReply},
	{groups.EventUnacknowledged, groups.VariantCommand, FormUpdate},
	{groups.EventResolved, groups.VariantCommand, FormUpdate},
	{groups.EventUnresolved, groups.VariantAny, FormUpdate},
	{groups.EventSnoozed, groups.VariantAny, FormUpdate},
	{groups.EventUnsnoozed, groups.VariantAny, FormUpdate},
	{groups.EventNoteAdded, groups.VariantAny, FormNothing},
	{groups.EventAckTimeout, groups.VariantAny, FormReply},
	{groups.EventUnclaimed, groups.VariantAny, FormUpdate},
	{groups.EventReminder, groups.VariantAny, FormReply},
	{groups.EventReminderAnswered, groups.VariantAny, FormNothing},
	{groups.EventAutoUnacknowledged, groups.VariantAny, FormReply},
	{groups.EventNoticesMissed, groups.VariantAny, FormReply},
	{groups.EventAttached, groups.VariantAny, FormReplyAndUpdate},
	{groups.EventAlertGroupAttached, groups.VariantAny, FormUpdate},
	{groups.EventStatusFollowed, groups.VariantAny, FormUpdate},
	{groups.EventDetached, groups.VariantAny, FormReplyAndUpdate},
	{groups.EventAlertGroupDetached, groups.VariantAny, FormUpdate},
}

// EventRow is a row of the Loud/Quiet table of delivery events (reference.md, Loud and Quiet): what delivery
// itself sends to one Destination, apart from the lifecycle events — a new message, an edit, or nothing — with its
// loudness and symbolic Mentions. LoudWhenFiring is the row that is Loud only for an Alert Group firing at that moment.
type EventRow struct {
	Name           string
	Form           Form
	Loudness       groups.Loudness
	Mentions       []groups.Mention
	LoudWhenFiring bool
}

// The names of the rows of DeliveryEvents.
const (
	DeliveryAddedDestination   = "publication_into_added_destination"
	DeliveryStormSummary       = "storm_summary_first_publication"
	DeliveryStormUpdate        = "storm_summary_update"
	DeliveryAfterStorm         = "gradual_publication_after_storm"
	DeliveryLate               = "delivered_late"
	DeliveryAfterRecovery      = "publication_after_recovery"
	DeliveryUpdateRecovery     = "update_after_recovery"
	DeliveryRepliesWhileBroken = "thread_replies_while_broken"
	DeliveryResolvedBroken     = "resolved_while_broken"
	DeliveryRepublication      = "republication_after_deletion"
	DeliveryFinalEdit          = "final_edit"
	DeliveryPastEditWindow     = "republication_past_edit_window"
	// DeliveryMentionNotDelivered is a person whom a Mention entry names and a delivered Loud message does not
	// mention as their messenger mentions them (C-28.FR-3): nothing is sent, the delivery event is recorded.
	DeliveryMentionNotDelivered = "mention_not_delivered"
)

// DeliveryEvents is the closed Loud/Quiet table of delivery events (C-11.FR-20, reference.md): every message delivery
// sends of its own, or decides not to send, reads its loudness and Mentions here.
var DeliveryEvents = []EventRow{
	{DeliveryAddedDestination, FormPublication, groups.Quiet, nil, false},
	{DeliveryStormSummary, FormPublication, groups.Loud, []groups.Mention{MentionStormStarted}, false},
	{DeliveryStormUpdate, FormUpdate, groups.Quiet, nil, false},
	{DeliveryAfterStorm, FormPublication, groups.Quiet, nil, false},
	{DeliveryLate, FormPublication, groups.Quiet, nil, false},
	{DeliveryAfterRecovery, FormPublication, groups.Loud, []groups.Mention{groups.MentionNewAlertGroup}, true},
	{DeliveryUpdateRecovery, FormUpdate, groups.Quiet, nil, false},
	{DeliveryRepliesWhileBroken, FormNothing, groups.Quiet, nil, false},
	{DeliveryResolvedBroken, FormNothing, groups.Quiet, nil, false},
	{DeliveryRepublication, FormPublication, groups.Quiet, nil, false},
	{DeliveryFinalEdit, FormUpdate, groups.Quiet, nil, false},
	{DeliveryPastEditWindow, FormPublication, groups.Quiet, nil, false},
	{DeliveryMentionNotDelivered, FormNothing, groups.Quiet, nil, false},
}

// deliveryEvent is the row name of DeliveryEvents; a name outside the table is a programming error.
func deliveryEvent(name string) EventRow {
	for _, r := range DeliveryEvents {
		if r.Name == name {
			return r
		}
	}
	panic("delivery: no row " + name + " in the table of delivery events")
}

// loud says whether the row is Loud for an Alert Group that is firing or not.
func (r EventRow) loud(firing bool) bool {
	return r.Loudness == groups.Loud && (!r.LoudWhenFiring || firing)
}

// rowOf is the row of a recorded event made by actor; false for an event outside the table.
func rowOf(e groups.Recorded, actor groups.Actor) (Row, bool) {
	v := e.Variant
	if e.Event == groups.EventResolved {
		v = groups.VariantCommand
		if actor.Kind == audit.ActorSystem {
			v = VariantSystem
		}
	}
	for _, r := range Table {
		if r.Event == e.Event && r.Variant == v {
			return r, true
		}
	}
	return Row{}, false
}

// replies says whether the form queues a Thread reply.
func (f Form) replies() bool { return f == FormReply || f == FormReplyAndUpdate }

// mentionsOf is the symbolic Mentions a recorded event carries: none for a Quiet one (C-36.FR-3).
func mentionsOf(e groups.Recorded) []string {
	out := make([]string, 0, len(e.Mentions))
	for _, m := range e.Mentions {
		out = append(out, string(m))
	}
	return out
}

// lists reports whether a Route whose Loud events are loud (route.loud_events) lists the Loud event m: what a delivery
// event that follows the Route's settings at the moment delivery decides reads (C-36.FR-2 to FR-4). loud is the column
// as read, never a sentinel: nil or empty lists none (unlike the unread settings of groups, which list every one).
func lists(loud []string, m groups.Mention) bool {
	return slices.Contains(loud, string(m))
}

// Enqueue is the re-render step of the dispatcher (C-11.FR-1, FR-20; groups.Rerender), in the dispatcher's transaction
// tx. It renders the Root message once per markup of the Destinations the Alert Group reaches, reading through tx, and
// reports each Route template that failed, whose message is the Fallback template, through r.Fallback (C-12.FR-6). The
// Destinations are those of its reach — its Route's entries whose Severity condition its level meets and, with "Also to
// the Teams from the label", those of its Teams (routing.Reach, C-26.FR-2) — and those it reached before, which keep
// their deliveries and are kept current until their final state (C-26.FR-4). For each it creates the delivery when it
// is missing, with the entries that reach it appended (C-26.FR-3), and, when what its Root message shows changed,
// stores it as the next Desired state, due now; the lifecycle events whose form is a Thread reply queue one, new Alerts
// within the Thread batching window, or drop it while the Destination is Broken, a Storm holds the delivery or it
// ended. A delivery created by `created` is a Loud Publication unless a Storm of the Route holds it (C-11.FR-6), and so
// is one a Team or a rise adds before the first Publication, as part of it; one created by destination_joined is the
// Publication of its row, Loud while the Alert Group fires, held during a Storm of the Route unless the Alert Group is
// Urgent (C-26.FR-5); a missing delivery of a change of configuration, such as a raised Minimum severity or a Team
// evaluated on a save (C-26.FR-9, C-25.FR-13), is a Quiet Publication, held where a Storm holds the Alert Group; none
// has the Thread replies of its change. Only the causes by which the Destinations grow create deliveries (grows): a
// fall of the level, a resolution or a Command updates those the Alert Group has. The first Publication of an Alert
// Group that resolves is settled by the rules of late Publications and Broken Destinations; an Alert Group moved to the
// Default route gets the final edit in the Destinations it leaves and a Quiet Publication in those it joins
// (C-09.FR-19). An outgoing webhook in the events mode has no Root message: each lifecycle event is queued for it as
// one event (C-15.FR-2), whether it is Broken or a Storm holds the Alert Group, except escalation_webhook, which is
// queued only for the Destination of its step, even one the Alert Group does not reach (C-32.FR-13). It wakes the
// delivery workers once tx commits.
//
// While Maintenance windows keep the Alert Group back (Rendering.KeptBack, C-34.FR-11, FR-12), nothing new is
// delivered for it: its creation records its deliveries pending and held (held_by_maintenance), as a Storm's held
// ones, so that only the release publishes them, and joins no Storm, counting toward none and in no summary; after its
// first Publication only the Root messages it has are edited, Quietly, with the mark of the windows (roots), and no
// Destination is added (heldBack), destination_joined included (withJoined); every Thread reply is created dropped,
// and those queued before are dropped by the rendering that starts to keep it back. Outgoing webhooks in the events
// mode are not kept back: they receive every event, with kept_back in alert_group. The rendering of its release
// (Rendering.Released) releases its deliveries in one statement after the Route's Storm and before any delivery is
// locked, and publishes what was kept back as publication.go says: never in a Storm of its own (C-34.FR-17 to FR-19).
//
// It first takes the Route's membership lock shared (ShareRouteMembership), which a change of the Route's Destinations
// and the deletion of one of them take exclusively, so that an Enqueue and such a change serialize: neither misses a
// delivery the other creates or retires. The dispatcher took the same lock before it read the reach it recorded joined
// Destinations from, so the reach applied here is that one. The membership lock closes no cycle: grouping holds the
// Route's row FOR SHARE and takes this lock after it, and a change of the Destinations takes the row before this lock,
// so it waits for grouping before it takes the lock; a Command or a timer holds only its Alert Group, FOR NO KEY
// UPDATE, which a change of the Destinations never locks in a mode that waits for it — the foreign-key checks of its
// deliveries take FOR KEY SHARE; the move to the Default route holds the Route's row and then the Alert Groups, but
// never this lock, which an Enqueue takes without the row. While it waits nobody waits for a delivery row it holds: an
// Enqueue locks the deliveries of its Route only after the lock, and a change of the Destinations locks those of its
// Route only after it. When the Route delivers to the Teams, it then takes the membership lock of each Team of the
// Alert Group shared, by Team id (ShareTeamMembership), which a change of the Team's Destination entries, its deletion
// and the deletion of a Destination it names take exclusively, before it reads the Teams' entries: an Enqueue and such
// a change serialize as they do for the Route, and the change takes none of the rows an Enqueue holds before it takes
// the lock (lock order of worker.go). Then it takes the Route's Storm, before any delivery: the creation joins or
// starts it, any other rendering locks the active one FOR SHARE, as a change of the Route's Destinations does. The
// deliveries and Thread replies it then locks follow the lock order of worker.go.
func (s *Service) Enqueue(ctx context.Context, tx groups.DBTX, r groups.Rendering) error {
	q := s.store.queries(tx)
	g := r.Group
	if err := q.ShareRouteMembership(ctx, dbgen.ShareRouteMembershipParams{LockClass: db.RouteMembershipLockClass,
		RouteID: g.RouteID}); err != nil {
		return fmt.Errorf("lock the destinations of the route of alert group #%d: %w", g.Number, err)
	}
	later := r.After
	if later == nil {
		later = func(f func(ctx context.Context)) { f(ctx) }
	}
	var replies []reply
	var created, moved, createdLoud, statusChanged bool
	for _, e := range r.Events {
		row, ok := rowOf(e, r.Actor)
		if !ok {
			return fmt.Errorf("alert group #%d: the lifecycle event %s (%s) has no row in the delivery table", g.Number,
				e.Event, e.Variant)
		}
		if e.Event == groups.EventCreated {
			created, createdLoud = true, e.Loudness == groups.Loud
		}
		moved = moved || e.Event == groups.EventMovedToDefaultRoute
		statusChanged = statusChanged || e.Event == groups.EventAcknowledged || e.Event == groups.EventSnoozed ||
			e.Event == groups.EventResolved || e.Event == groups.EventAttached || e.Event == groups.EventStatusFollowed
		if row.Form.replies() && (e.Event != groups.EventMaintenanceEnded || releaseReplies(r)) {
			rp := reply{event: e}
			if e.Thread != nil {
				rp.capture = &replyCapture{}
			}
			replies = append(replies, rp)
		}
	}
	route, err := q.GetRouteDelivery(ctx, dbgen.GetRouteDeliveryParams{OrgID: s.orgID, ID: g.RouteID})
	if err != nil {
		return fmt.Errorf("read the route of alert group #%d: %w", g.Number, err)
	}
	// newGroup is whether the Route lists new_alert_group now, which the recovery rule follows (C-36.FR-2 to FR-4).
	newGroup := lists(route.LoudEvents, groups.MentionNewAlertGroup)
	if route.DeliverToTeams {
		if err := s.shareTeams(ctx, q, r.Teams); err != nil {
			return fmt.Errorf("alert group #%d: %w", g.Number, err)
		}
	}
	n, err := s.namingOf(ctx, q, g.RouteID, route.DeliverToTeams, r.Teams)
	if err != nil {
		return fmt.Errorf("read the destinations of alert group #%d: %w", g.Number, err)
	}
	reached := n.targets(string(g.Severity), r.Teams)
	if reached, err = s.withJoined(ctx, q, r, reached); err != nil {
		return err
	}
	now := s.clock.Now().UTC()
	var edits int64
	if statusChanged && g.Status != groups.StatusFiring {
		edits, err = captureDirectEdits(ctx, q, s.orgID, g, now)
		if err != nil {
			return err
		}
	}
	// The Route's Storm comes before every delivery the rendering locks (worker.go): the creation joins or starts it,
	// any other rendering takes the active one FOR SHARE, and so does the creation of an Alert Group that Maintenance
	// windows keep back, which counts toward no Storm and is in no Storm summary (joinStorm, C-34.FR-12).
	kept := r.KeptBack
	var st *storm
	if created {
		st, err = s.joinStorm(ctx, q, g, route, now, later)
	} else {
		st, err = s.activeStorm(ctx, q, g.RouteID)
	}
	if err != nil {
		return err
	}
	if r.Released != nil {
		// The release, after every lock above and before any delivery is locked below (publication.go).
		if err := s.release(ctx, q, r, st, now); err != nil {
			return err
		}
	}
	left := 0
	if moved {
		rows := make([]dbgen.ListRouteDestinationsRow, len(reached))
		for i, t := range reached {
			rows[i] = t.dest
		}
		if left, err = s.leave(ctx, q, g, rows, now); err != nil {
			return err
		}
	}
	// An Alert Group that this transaction created has reached no Destination yet: nothing is read.
	var had []dbgen.ListGroupDestinationsRow
	if !created {
		if had, err = q.ListGroupDestinations(ctx, dbgen.ListGroupDestinationsParams{OrgID: s.orgID,
			AlertGroupID: g.ID}); err != nil {
			return fmt.Errorf("list the destinations alert group #%d reached: %w", g.Number, err)
		}
	}
	// A Team save can remove a webhook before the worker gives its Root message the final edit.
	// Once resolved, the Alert Group will no longer be among the open ones the worker visits.
	if g.Status == groups.StatusResolved && (records(r, groups.EventResolved) || records(r, groups.EventStatusFollowed)) {
		var ids, destinations []int64
		for _, h := range had {
			if h.Inactive && h.DeliveryID.Valid && !gone(&h) {
				ids = append(ids, h.DeliveryID.Int64)
				destinations = append(destinations, h.ID)
			}
		}
		retired, err := s.retire(ctx, q, g.PublicID, ids, destinations, now)
		if err != nil {
			return err
		}
		if err := s.retireSummaries(ctx, q, g.RouteID, retired, n, now); err != nil {
			return err
		}
		left += len(retired)
	}
	// Only before the first Publication can an empty list mean that no Destination has received the Alert Group.
	// After it, deleting the last Destination cannot turn a fall in Severity into a first Publication.
	// The whole reach is published by a creation, a move, a first Publication and a rise; a Team that joined adds its
	// own entries, destination_joined its Destination and a change of a Team's entries the Destination it touched.
	// The release of an Alert Group never published publishes it wherever it reaches now (C-34.FR-18), and that of
	// one that resolved while kept back publishes it nowhere new (C-34.FR-17).
	adds := growth{joined: r.Joined(), teams: joinedTeams(r), grows: n.teamGrowth(r.Grows)}
	grow := created || moved || (len(had) == 0 && g.FirstPublishedAt == nil) || grows(r) || firstRelease(r)
	if r.Released != nil && r.Released.Resolved {
		grow = false
	}
	targets := withReached(reached, had, grow, adds)
	if finalEditsOnly(r) {
		targets = slices.DeleteFunc(slices.Clone(targets), func(t target) bool {
			return t.had == nil || t.had.State != statePending
		})
	}
	// The dispatcher asks at creation, release, Detach and a return to firing before the first Publication.
	// A healthy Destination held by a Storm still counts as reachable (C-32.FR-5, C-37.FR-8).
	if r.Unreached != nil && !kept && g.FirstPublishedAt == nil && len(r.Events) > 0 && !reachable(targets) {
		r.Unreached()
	}
	var dests []target
	var eventDests []dbgen.ListRouteDestinationsRow
	var changes webhookChanges
	for _, t := range targets {
		added := (grow && len(t.entries) > 0) || adds.adds(t)
		// Events survive a change of Severity and even a withheld Root message. They stop at the last
		// removed entry. A move starts with the Default route's reach alone (C-15.FR-2, C-34.FR-12).
		if t.dest.Type == TypeWebhook {
			_, named := n.dests[t.dest.ID]
			previous := t.receivesEvents || (t.had != nil && !gone(t.had))
			active := named && (added || (!moved && previous))
			if active && sendsEvents(t.dest) {
				eventDests = append(eventDests, t.dest)
			}
			// The created event itself records the initial reach. Later changes can be silent (a
			// Team save) or override a removal even while old events are still queued.
			if !created && active != t.receivesEvents {
				changes.set(g.ID, t.dest.ID, active)
			}
		}
		// In the mode both, events alone neither create a Root message nor revive one that ended.
		if hasRoot(t.dest) && !heldBack(r, created, t) && (t.had != nil || added) {
			dests = append(dests, t)
		}
	}
	if err := changes.save(ctx, q, s.orgID); err != nil {
		return err
	}
	// An escalation_webhook still goes to its step's Destination, which the Alert Group need not reach.
	queued, err := s.queueEvents(ctx, tx, q, r, eventDests, route, now)
	if err != nil {
		return err
	}
	if len(dests) == 0 {
		// The last template can disappear even without a recipient.
		// A lifecycle change can also pick up a pending revision.
		if renderer, ok := s.renderer.(MessageRenderer); ok {
			if err := renderer.ReconcileProfileAttempts(ctx, tx, g.ID, g.RouteID); err != nil {
				return err
			}
		}
		return s.wake(ctx, q, left > 0 || queued || edits != 0)
	}
	joined := r.Joined()
	window := time.Duration(route.ThreadBatchingWindowSeconds) * time.Second
	types := make([]string, len(dests))
	for i, t := range dests {
		types[i] = t.dest.Type
	}
	roots, err := s.roots(ctx, tx, q, viewOf(g), markupsOf(types))
	if err != nil {
		return fmt.Errorf("render alert group #%d: %w", g.Number, err)
	}
	if roots.After != nil {
		later(roots.After)
	}
	for _, f := range roots.Failures {
		if r.Fallback != nil {
			r.Fallback(groups.TemplateFailure{Template: f.Template, Detail: f.Detail()})
		}
	}
	how := enqueueing{created: created, moved: moved, replies: replies, now: now, window: window, roots: roots, tx: tx,
		newGroup: newGroup}
	first, err := s.firstLoudness(ctx, q, r, firstCase{created: created, createdLoud: createdLoud, moved: moved,
		newGroup: newGroup}, dests, joined)
	if err != nil {
		return err
	}
	released := firstRelease(r)
	if released {
		// The first Publication at the release is Loud as its maintenance_ended, and marked (C-34.FR-18).
		first, how.mark = r.Released.Loud, markOf(r.Released)
	}
	held := heldBy(had)
	var summaries []stormDest
	for _, t := range dests {
		d := t.dest
		dst := Destination{ID: d.ID, PublicID: d.PublicID, Name: d.Name, Type: d.Type, Connection: int8Of(d.ConnectionID),
			Buttons: buttonSetOf(d.Buttons, d.OrganizationButtons)}
		h := how
		if sendsRequests(d.Type) && !d.WebhookReplies {
			h.replies = nil // an outgoing webhook without a "reply in thread" request has no Thread
		}
		if h.entries, err = json.Marshal(t.entries); err != nil {
			return fmt.Errorf("encode the entries of alert group #%d in %s: %w", g.Number, d.PublicID, err)
		}
		// A Destination the rendering adds again, whose delivery got its final edit or was withheld, publishes there
		// afresh: Loud or Quiet as its destination_joined, Quiet for a change of configuration (C-26.FR-4, FR-5). One
		// whose final edit still waits keeps its Root message, current again, and the final edit is not made: the
		// dispatcher counts it as delivered and records no destination_joined for it.
		h.rejoin = !moved && gone(t.had) && len(t.entries) > 0 && (grows(r) || adds.adds(t))
		h.loud, h.heldBy = publicationOf(r, g, created, moved, first, joined[d.ID], st, held)
		switch {
		case kept:
			// Maintenance windows hold what a Storm would: the Publication waits for their release (C-34.FR-11).
			h.heldBy = nil
		case released:
			// The Route's active Storm holds the first Publication at the release unless the Alert Group is Urgent, in
			// every Destination, with the Storm summary standing for it there (C-34.FR-18, C-11.FR-6).
			h.heldBy = nil
			if st != nil && !g.Urgent {
				h.heldBy = &st.id
			}
		}
		if h.heldBy != nil && (created || t.had == nil || (h.rejoin && gone(t.had)) || released) {
			summaries = append(summaries, stormDest{id: d.ID, publicID: d.PublicID, typ: d.Type})
		}
		if err := s.enqueue(ctx, q, r, dst, d.Health == healthBroken, h); err != nil {
			return err
		}
	}
	// All actual recipients have now chosen the one input of this
	// event. A custom notice takes precedence over a Links-only input.
	for _, rp := range replies {
		if rp.capture != nil && rp.capture.notice != nil {
			if err := groups.SaveThreadNotice(ctx, tx, rp.event.Thread, rp.capture.notice); err != nil {
				return err
			}
		}
	}
	if st != nil && created && !kept {
		if summaries, err = s.withSummaries(ctx, q, st, dests); err != nil {
			return err
		}
	}
	if st != nil && len(summaries) > 0 {
		if err := s.renderSummaries(ctx, q, st, stormRoute{publicID: route.PublicID, name: route.Name,
			language: route.Language}, summaries, now); err != nil {
			return err
		}
	}
	return s.wake(ctx, q, true)
}

// reachable reports whether a Destination that is not Broken reaches the Alert Group among the targets of this
// rendering (C-32.FR-5).
func reachable(targets []target) bool {
	for _, t := range targets {
		if len(t.entries) > 0 && t.dest.Health != healthBroken {
			return true
		}
	}
	return false
}

// reachQueries are the queries of the reach of an Alert Group (C-26.FR-2 to FR-4).
type reachQueries interface {
	ListTeamDestinations(ctx context.Context, arg dbgen.ListTeamDestinationsParams) (
		[]dbgen.ListTeamDestinationsRow, error)
	ListGroupDestinations(ctx context.Context, arg dbgen.ListGroupDestinationsParams) (
		[]dbgen.ListGroupDestinationsRow, error)
	ListEntryTeams(ctx context.Context, arg dbgen.ListEntryTeamsParams) ([]dbgen.ListEntryTeamsRow, error)
	ListDestinationsByID(ctx context.Context, arg dbgen.ListDestinationsByIDParams) (
		[]dbgen.ListDestinationsByIDRow, error)
	GetCreatedLoudness(ctx context.Context, arg dbgen.GetCreatedLoudnessParams) (pgtype.Text, error)
}

// target is a Destination of a rendering: its row, the entries that reach it now — none for a Destination the Alert
// Group reached before and no longer reaches — and the delivery it had, nil when it had none.
type target struct {
	dest           dbgen.ListRouteDestinationsRow
	entries        []routing.Reaching
	had            *dbgen.ListGroupDestinationsRow
	receivesEvents bool
}

// targets are the Destinations the Alert Group reaches now. n.dests also includes those still named
// whose Severity conditions it no longer meets (C-26.FR-4).
func (n naming) targets(level string, teams []int64) []target {
	reached := n.reach(level, teams)
	out := make([]target, len(reached))
	for i, rc := range reached {
		out[i] = target{dest: n.dests[rc.DestinationID], entries: rc.Entries}
	}
	return out
}

// withJoined adds to the reach the Destinations the dispatcher recorded destination_joined for that the reach read
// here no longer has, with the entries the dispatcher read: a destination_joined must not stay in the Timeline and the
// outgoing webhook events without its Root message. Both reads are under the membership locks of the Route and its
// Teams, which no change of their Destinations commits between, so this is only a guard. A Destination deleted
// meanwhile is left out. While Maintenance windows keep the Alert Group back, destination_joined waits for the end of
// the window (C-26.FR-5, C-34.FR-11): the dispatcher records none, and none adds a Destination here.
func (s *Service) withJoined(ctx context.Context, q queries, r groups.Rendering, reached []target) ([]target, error) {
	if r.KeptBack {
		return reached, nil
	}
	var missing []int64
	entries := map[int64][]routing.Reaching{}
	for id, e := range r.Joined() {
		if !slices.ContainsFunc(reached, func(t target) bool { return t.dest.ID == id }) {
			missing = append(missing, id)
			entries[id] = e.Destination.Entries
		}
	}
	if len(missing) == 0 {
		return reached, nil
	}
	slices.Sort(missing)
	rows, err := q.ListDestinationsByID(ctx, dbgen.ListDestinationsByIDParams{OrgID: s.orgID, Ids: missing})
	if err != nil {
		return nil, fmt.Errorf("read the destinations alert group #%d joined: %w", r.Group.Number, err)
	}
	for _, d := range rows {
		reached = append(reached, target{dest: dbgen.ListRouteDestinationsRow{ID: d.ID, PublicID: d.PublicID,
			Name: d.Name, Type: d.Type, ConnectionID: d.ConnectionID, Health: d.Health, WebhookMode: d.WebhookMode,
			WebhookReplies: d.WebhookReplies, Buttons: d.Buttons, OrganizationButtons: d.OrganizationButtons},
			entries: entries[d.ID]})
	}
	slices.SortFunc(reached, func(a, b target) int { return cmp.Compare(a.dest.ID, b.dest.ID) })
	return reached, nil
}

// withReached combines the Destinations the Alert Group reaches now with the deliveries and event
// recipients it already had (C-26.FR-4). An explicit removal overrides a retained delivery, even a
// withheld one: SetDesired would otherwise publish it again when the level falls. Only growth can
// bring it back. A Team save records event recipients itself, so its delayed worker must not add one
// based on a level the Alert Group fell to after the save.
func withReached(reached []target, had []dbgen.ListGroupDestinationsRow, grow bool, adds growth) []target {
	previous := make(map[int64]*dbgen.ListGroupDestinationsRow, len(had))
	for i := range had {
		previous[had[i].ID] = &had[i]
	}
	out := make([]target, 0, len(reached))
	for _, t := range reached {
		h := previous[t.dest.ID]
		delete(previous, t.dest.ID)
		if h != nil {
			t.receivesEvents = h.ReceivesEvents
			if h.DeliveryID.Valid {
				t.had = h
			}
		}
		if !grow && !adds.adds(t) {
			switch {
			case h == nil:
				// Before migration 0073 retention could delete the only record of a webhook.
				// An unconditional entry always reached it. Never infer a conditional one from
				// today's level, or create a Root message from this inference in the mode both.
				if !sendsEvents(t.dest) || !slices.ContainsFunc(t.entries, func(e routing.Reaching) bool {
					return e.Condition == routing.ConditionAny
				}) {
					continue
				}
				t.receivesEvents = true
			case h.Inactive:
				continue
			}
		}
		if t.entries == nil {
			t.entries = []routing.Reaching{}
		}
		out = append(out, t)
	}
	for _, h := range previous {
		if h.Inactive || (gone(h) && !h.ReceivesEvents) {
			continue
		}
		t := target{dest: dbgen.ListRouteDestinationsRow{ID: h.ID, PublicID: h.PublicID, Name: h.Name, Type: h.Type,
			ConnectionID: h.ConnectionID, Health: h.Health, WebhookMode: h.WebhookMode, WebhookReplies: h.WebhookReplies,
			Buttons: h.Buttons, OrganizationButtons: h.OrganizationButtons}, entries: []routing.Reaching{}}
		t.receivesEvents = h.ReceivesEvents
		if h.DeliveryID.Valid && !gone(h) {
			t.had = h
		}
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b target) int { return cmp.Compare(a.dest.ID, b.dest.ID) })
	return out
}

// grownBy requires the changed Team entry to reach this Destination now. A Team save that
// evaluated the webhook condition has already recorded its reach in every mode. Only earlier
// replicas leave that decision to the worker, including on re-adding a removed entry.
func grownBy(t target, g *groups.Growth) bool {
	if g == nil || t.dest.ID != g.Destination {
		return false
	}
	if g.WebhookReachChecked && t.dest.Type == TypeWebhook && !t.receivesEvents {
		return false
	}
	return slices.ContainsFunc(t.entries, func(e routing.Reaching) bool {
		return e.Kind == routing.EntryTeam && e.TeamID == g.Team
	})
}

// gone reports whether the delivery a target had left its Destination: its final edit is done or waits, or it was
// withheld, so that publishing it again needs a Storm summary where a Storm holds it.
func gone(had *dbgen.ListGroupDestinationsRow) bool {
	return had != nil && had.DeliveryID.Valid && (ended(had.State) || had.Retiring)
}

// heldBy is the Storm that holds the Alert Group in a Destination it has a delivery in, nil when none does.
func heldBy(had []dbgen.ListGroupDestinationsRow) *int64 {
	for _, h := range had {
		if h.HeldByStormID.Valid {
			id := h.HeldByStormID.Int64
			return &id
		}
	}
	return nil
}

// unpublished reports whether the Alert Group's first Publication is still to come: a Destination that a Team or a
// rise adds before it is part of it (C-26.FR-5).
func unpublishedGroup(g *groups.Group) bool {
	return g.FirstPublishedAt == nil && g.Status != groups.StatusResolved
}

// heldBack reports whether the rendering r of an Alert Group that Maintenance windows keep back leaves out the
// Destination of the target t (C-34.FR-11): after its first Publication, nothing new is published for it — a
// Destination that a rise or a Team that joined reaches where it has no delivery kept current, or one that ended,
// waits for the end of the window, as its destination_joined does (C-26.FR-5, C-34.FR-19) — while its Root messages
// are still edited. Before its first Publication every Destination it reaches is part of that Publication, which the
// windows hold until their release (held_by_maintenance). A Destination that a change of configuration adds — a saved
// Team, a changed Minimum severity — gets its Quiet Publication held by the windows instead (configurationOnly), so
// that the release publishes it Quietly, with no destination_joined, which a Destination with a delivery does not
// record (C-26.FR-5, FR-6).
func heldBack(r groups.Rendering, created bool, t target) bool {
	if !r.KeptBack || created || unpublishedGroup(r.Group) || configurationOnly(r) {
		return false
	}
	return t.had == nil || !t.had.DeliveryID.Valid || ended(t.had.State)
}

// records reports whether this change records the event, as distinct from a later change while the Alert Group
// stays attached or kept back.
func records(r groups.Rendering, event groups.Event) bool {
	return slices.ContainsFunc(r.Events, func(e groups.Recorded) bool {
		return e.Event == event
	})
}

// grows reports whether a rendering may create the deliveries of every Destination the Alert Group reaches without
// one (C-26.FR-4, FR-9): a rise of its level, by an Alert or by the Route's Minimum severity, after which it reaches
// what its level now meets. A Team that joined it, by its Alerts or by the evaluation of the Teams on a save, adds only
// the Destinations of its own entries, destination_joined only its Destination, and a change of a Team's Destination
// entries only the Destination of the entry it added or changed (withReached), so that none brings back a Destination
// below critical that a fall of the level did not bring. Any other rendering — a fall of the level, a resolution, a
// Command, Alerts that bring neither a Team nor a rise, or the re-render of a change of configuration such as a
// renamed Team or a button set — updates the deliveries the Alert Group has and creates none; only an Alert Group
// without any delivery yet and still awaiting its first Publication is published wherever it reaches.
func grows(r groups.Rendering) bool {
	return slices.ContainsFunc(r.Events, func(e groups.Recorded) bool {
		return e.Event == groups.EventSeverityRaised || e.Event == groups.EventUrgencyRaised
	})
}

// joinedTeams are the Teams that joined the Alert Group in the rendering.
func joinedTeams(r groups.Rendering) []int64 {
	var out []int64
	for _, e := range r.Events {
		if e.Event == groups.EventTeamJoined && e.Team != 0 {
			out = append(out, e.Team)
		}
	}
	return out
}

// growth is what a rendering adds to the Destinations of the Alert Group besides a rise (grows): those of its
// destination_joined events, those an entry of a Team that joined reaches, and the one of a change of a Team's
// Destination entries.
type growth struct {
	joined map[int64]groups.Recorded
	teams  []int64
	grows  *groups.Growth
}

// adds reports whether the growth adds the target.
func (a growth) adds(t target) bool {
	if _, ok := a.joined[t.dest.ID]; ok || grownBy(t, a.grows) {
		return true
	}
	return slices.ContainsFunc(t.entries, func(e routing.Reaching) bool {
		return e.Kind == routing.EntryTeam && slices.Contains(a.teams, e.TeamID)
	})
}

// activeStorm locks the active Storm of the Route FOR SHARE, before any delivery it holds is written, and returns it,
// nil when the Route has none.
func (s *Service) activeStorm(ctx context.Context, q queries, routeID int64) (*storm, error) {
	active, err := q.LockActiveStorm(ctx, dbgen.LockActiveStormParams{OrgID: s.orgID, RouteID: routeID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lock the storm of route %d: %w", routeID, err)
	}
	return &storm{id: active.ID, started: active.StartedAt, count: active.AlertGroupCount,
		urgent: active.UrgentCount}, nil
}

// publicationOf is the loudness of the Publication of a delivery that the rendering creates, and the Storm that holds
// it. st is the Route's active Storm, which an Urgent Alert Group is never held by, and held the Storm that holds the
// Alert Group in a Destination it already has; first is the loudness of its first Publication, that of its created
// entry (firstLoudness, C-36.FR-4). As its created
// at the creation of the Alert Group, held by its Storm; Quiet in a Destination it joins by a move; the loudness of its
// destination_joined in a Destination it joined, held by the Route's Storm (C-26.FR-5); Quiet for a change of
// configuration (C-26.FR-9, ADR-0018); as first as part of a first Publication still to come; and Quiet otherwise.
// Outside the creation and destination_joined, a delivery is held when the active Storm holds the Alert Group elsewhere
// or the Alert Group was created since the Storm started, so that a Destination new to a held Alert Group holds it
// too, as a Destination added to the Route does (C-11.FR-6). A delivery that exists keeps its own loudness.
func publicationOf(r groups.Rendering, g *groups.Group, created, moved, first bool, joined groups.Recorded,
	st *storm, held *int64) (pgtype.Bool, *int64) {
	quiet := pgtype.Bool{Bool: deliveryEvent(DeliveryAddedDestination).loud(false), Valid: true}
	loud := pgtype.Bool{Bool: first, Valid: true}
	var storm, holds *int64
	if st != nil && !g.Urgent {
		storm = &st.id
		// The Storm holds an Alert Group created since it started, as the change of a Route's Destinations reads it
		// (ListOpenGroupsOfRoute), even where a final edit cleared its hold, and one it holds elsewhere.
		if (held != nil && *held == st.id) || !g.CreatedAt.Before(st.started) {
			holds = storm
		}
	}
	switch {
	case created:
		return loud, storm
	case moved:
		return quiet, nil
	case joined.Destination != nil:
		return pgtype.Bool{Bool: joined.Loudness == groups.Loud, Valid: true}, storm
	case configurationOnly(r):
		return quiet, holds
	case unpublishedGroup(g):
		return loud, holds
	}
	return quiet, holds
}

// firstCase is what decides the loudness of the first Publication of an Alert Group in a rendering: whether it created
// the Alert Group, with the loudness its created was recorded with, whether it moved it, and whether the Route lists
// new_alert_group now.
type firstCase struct {
	created, createdLoud, moved, newGroup bool
}

// firstLoudness is the loudness of the first Publication of the Alert Group in the deliveries the rendering creates:
// that of its created in the rendering that creates it; in a later rendering before its first Publication, where a
// rise or a Team adds a Destination as part of it, that of its created entry too, read then (GetCreatedLoudness), so
// that a Route edit between them gives no Destination another loudness (C-36.FR-4) — or the Route's new_alert_group
// now for an Alert Group whose created entry is gone. The entry is read only when a Destination it does not have, or
// one it left, is published as part of that first Publication, which publicationOf decides the same way.
func (s *Service) firstLoudness(ctx context.Context, q queries, r groups.Rendering, c firstCase, dests []target,
	joined map[int64]groups.Recorded) (bool, error) {
	if c.created {
		return c.createdLoud, nil
	}
	if c.moved || configurationOnly(r) || !unpublishedGroup(r.Group) || !slices.ContainsFunc(dests, func(t target) bool {
		return joined[t.dest.ID].Destination == nil && (t.had == nil || gone(t.had))
	}) {
		return c.newGroup, nil
	}
	loud, err := q.GetCreatedLoudness(ctx, dbgen.GetCreatedLoudnessParams{OrgID: s.orgID, AlertGroupID: r.Group.ID})
	switch {
	case errors.Is(err, pgx.ErrNoRows) || (err == nil && !loud.Valid):
		return c.newGroup, nil
	case err != nil:
		return false, fmt.Errorf("read the created entry of alert group #%d: %w", r.Group.Number, err)
	}
	return loud.String == string(groups.Loud), nil
}

// wake wakes the delivery workers once the transaction commits, when changed.
func (s *Service) wake(ctx context.Context, q queries, changed bool) error {
	if !changed {
		return nil
	}
	if err := q.NotifyDelivery(ctx, Channel); err != nil {
		return fmt.Errorf("wake the delivery workers: %w", err)
	}
	return nil
}

// reply is a lifecycle event of a rendering whose form queues a Thread reply.
type reply struct {
	capture *replyCapture
	data    []byte
	event   groups.Recorded
}

// All actual messenger recipients share an immutable encoded document.
// A built-in Ack Timeout on one channel need not preclude a configured
// notice on another. Only the latter saves the large template input.
type replyCapture struct {
	data, notice []byte
	page         *dbgen.GetPageReplyRow
}

func (rp *reply) prepare(ctx context.Context, q queries, how enqueueing, d Destination) error {
	if rp.capture == nil || how.roots.backfill || sendsRequests(d.Type) {
		return nil
	}
	if rp.capture.data != nil {
		rp.data = rp.capture.data
		return nil
	}
	e := rp.event.Thread
	if how.roots.capture != nil {
		notice, err := how.roots.capture(e, markupOf(d.Type))
		if err != nil {
			return err
		}
		if len(notice) > 0 {
			rp.capture.notice = notice
		}
	}
	if target, ok := pageOf(rp.event, d.ID); ok && rp.event.Event == groups.EventPaged {
		if rp.capture.page == nil {
			p, err := q.GetPageReply(ctx, dbgen.GetPageReplyParams{OrgID: e.OrgID, ID: rp.event.Page.ID})
			if err != nil {
				return fmt.Errorf("capture the Page of a Thread reply: %w", err)
			}
			rp.capture.page = &p
		}
		// The source and the people without an account vary by Destination.
		// Keep their plain display values only. The worker decides Mentions.
		e.Page = pageInput(*rp.capture.page, d.Type, target.Source)
		users := slices.Clone(rp.event.Page.Users)
		slices.SortFunc(users, func(a, b groups.PagedUser) int { return cmp.Compare(a.ID, b.ID) })
		for _, user := range users {
			if !rp.capture.page.OnCall {
				e.Page.People = append(e.Page.People, user.Login)
			}
			if !slices.Contains(target.Linked, user.ID) && !slices.Contains(target.Named, user.ID) {
				e.Page.Unlinked = append(e.Page.Unlinked, user.Login)
			}
		}
	}
	raw, err := json.Marshal(map[int64]*messages.ThreadEventData{e.Seq: e})
	if err != nil {
		return fmt.Errorf("encode Thread event: %w", err)
	}
	rp.data = raw
	if rp.event.Event != groups.EventPaged && (rp.event.Event != groups.EventAckTimeout || e.Notice && !e.LinksOnly) {
		rp.capture.data = raw
	}
	return nil
}

// enqueueing is how a rendering reaches each Destination: its Root messages by markup, whether the Alert Group was
// created or moved or the delivery joins again, the loudness of the Publication of a delivery it creates and the Storm that holds it, the entries
// that reach the Destination, encoded, its Thread replies, the time, the Thread batching window and the transaction of
// the change, which the request of an outgoing webhook is rendered through. newGroup says whether the Route lists
// new_alert_group now, which the recovery rule of a late or withheld Publication of an Alert Group open again follows
// (C-11.FR-11, C-36.FR-2).
type enqueueing struct {
	roots          Roots
	created, moved bool
	newGroup       bool
	// rejoin publishes again, Quietly, a delivery that left its Destination, in the Destination a change of a Team's
	// Destination entries added or changed the Team's entry of (groups.Rendering.Grows).
	rejoin  bool
	loud    pgtype.Bool
	heldBy  *int64
	entries []byte
	replies []reply
	now     time.Time
	window  time.Duration
	tx      dbgen.DBTX
	// mark is the mark of a delivery the release of an Alert Group never published creates as part of its first
	// Publication (published_after_maintenance_at, C-34.FR-18), null for every other rendering.
	mark pgtype.Timestamptz
}

// enqueue sets the Desired state of the Alert Group in one Destination and queues its Thread replies; while the
// Destination is Broken, while a Storm holds the delivery, while Maintenance windows keep the Alert Group back, or once
// the delivery ended, they are created dropped (C-11.FR-6, FR-13, FR-19, C-34.FR-11): a reply due while it is kept
// back is dropped, not delayed, and its Timeline has the story; so is each reply of an attached Alert Group but those of
// Attach and Detach, and those are queued for a change its release follows (splitReplies). A delivery the rendering
// creates outside the creation
// of the Alert Group has none, nor has one without a Root message the Thread reply of a release: its Publication
// shows the current state. An Urgent Alert Group that a Storm holds is
// released at once. While it is kept back, a delivery without a Root message is held (held_by_maintenance), created so
// or by the change of its Desired state, and the rendering that starts to keep it back drops the replies of the
// delivery still to be sent, after the delivery's lock (worker.go).
func (s *Service) enqueue(ctx context.Context, q queries, r groups.Rendering, d Destination, broken bool,
	how enqueueing) error {
	g, now := r.Group, how.now
	how.replies = slices.DeleteFunc(slices.Clone(how.replies), func(rp reply) bool {
		_, ok := pageOf(rp.event, d.ID)
		return rp.event.Event == groups.EventPaged && !ok
	})
	entries := how.entries
	if entries == nil {
		entries = []byte("[]")
	}
	row, err := q.EnsureDelivery(ctx, dbgen.EnsureDeliveryParams{OrgID: s.orgID, DestinationID: d.ID,
		AlertGroupID: pgtype.Int8{Int64: g.ID, Valid: true}, HeldByStormID: nullInt(how.heldBy),
		HeldByMaintenance: r.KeptBack, Urgent: g.Urgent, PublicationLoud: how.loud, Entries: entries,
		PublishedAfterMaintenanceAt: how.mark, Now: now})
	if err != nil {
		return fmt.Errorf("create the delivery of alert group #%d to %s: %w", g.Number, d.PublicID, err)
	}
	if !row.Inserted && r.Attached && records(r, groups.EventAttached) {
		if err := q.DropOnAttach(ctx, dbgen.DropOnAttachParams{OrgID: s.orgID, DeliveryID: row.ID,
			KeptBack: r.KeptBack && !r.Releases}); err != nil {
			return fmt.Errorf("drop the thread replies on attaching alert group #%d in %s: %w", g.Number, d.PublicID, err)
		}
	} else if !row.Inserted && r.KeptBack && records(r, groups.EventMaintenanceStarted) {
		if err := q.DropDeliveryReplies(ctx, dbgen.DropDeliveryRepliesParams{OrgID: s.orgID,
			DeliveryIds: []int64{row.ID}}); err != nil {
			return fmt.Errorf("drop the thread replies of the kept-back alert group #%d in %s: %w", g.Number,
				d.PublicID, err)
		}
	}
	if row.Inserted && !how.created {
		how.replies = nil
	}
	if r.Released != nil && row.Unpublished {
		// The Thread reply of the end goes only where the Alert Group has a Root message, such as not one a change of
		// configuration added while it was kept back: its Publication shows the current state (C-34.FR-19).
		how.replies = slices.DeleteFunc(how.replies, func(rp reply) bool {
			return rp.event.Event == groups.EventMaintenanceEnded
		})
	}
	if finalEditsOnly(r) && row.State != statePending {
		// The final edit went out, or the delivery ended, since the rendering listed the Destinations.
		return nil
	}
	state := row.State
	if (how.moved || how.rejoin) && !row.Inserted {
		p := dbgen.RejoinDeliveryParams{OrgID: s.orgID, AlertGroupID: g.ID, DestinationID: d.ID,
			Loud: deliveryEvent(DeliveryAddedDestination).loud(false), Now: now}
		if how.rejoin {
			p.Loud, p.HeldByStormID = how.loud.Bool, nullInt(how.heldBy)
		}
		n, err := q.RejoinDelivery(ctx, p)
		if err != nil {
			return fmt.Errorf("publish alert group #%d in %s again: %w", g.Number, d.PublicID, err)
		}
		if n > 0 {
			state = statePending
			// Published afresh, the Root message shows the current state: no Thread reply of the change.
			how.replies = nil
			if r.Changed != nil {
				r.Changed()
			}
		}
	}
	held := row.HeldByStormID.Valid
	if held && g.Urgent {
		// A change of configuration publishes Quietly (C-26.FR-9, ADR-0018).
		if err := q.ReleaseHeld(ctx, dbgen.ReleaseHeldParams{OrgID: s.orgID, ID: row.ID, Now: now,
			Loud: !configurationOnly(r)}); err != nil {
			return fmt.Errorf("release the urgent alert group #%d from its storm: %w", g.Number, err)
		}
		held = false
	}
	msg, err := s.desiredOf(ctx, how.tx, d, how.roots)
	if err != nil {
		return fmt.Errorf("render the request of alert group #%d in %s: %w", g.Number, d.PublicID, err)
	}
	// A template-mode webhook can render the same update on Resolve and Reopen. Its
	// pending create still needs the new loudness and its late note cleared (C-11.FR-11).
	reopened := row.Unpublished && state == statePending && row.LateNote && g.Status != groups.StatusResolved
	same := !reopened && sameHash(row.DesiredHash, msg.hash, row.DesiredVersion)
	due, refresh := false, false
	if same {
		if due, refresh, err = s.storedNeeds(ctx, q, row.ID, d, msg); err != nil {
			return fmt.Errorf("read the desired state of alert group #%d in %s: %w", g.Number, d.PublicID, err)
		}
	}
	if !same || due {
		// The repair of a stored message that a send may have shown wrong is a change of configuration whatever
		// rendering found it: Quiet, and claimed after the edits of Alerts and Commands (C-11.FR-3, ADR-0018).
		quiet := configurationOnly(r) || due
		if due {
			msg.hash = repairHash(msg.hash, row.DesiredVersion+1)
		}
		var received pgtype.Timestamptz
		if r.ReceivedAt != nil {
			received = pgtype.Timestamptz{Time: r.ReceivedAt.UTC(), Valid: true}
		}
		if state, err = q.SetDesired(ctx, dbgen.SetDesiredParams{OrgID: s.orgID, ID: row.ID, DesiredText: msg.text,
			DesiredPayload: msg.payload, DesiredHash: msg.hash, ButtonKeyID: nonEmpty(msg.keyID), ReceivedAt: received,
			Open:   g.Status != groups.StatusResolved,
			Firing: deliveryEvent(DeliveryAfterRecovery).loud(g.Status == groups.StatusFiring) && how.newGroup,
			Urgent: g.Urgent, Quiet: quiet, ConfigurationOnly: quiet, KeptBack: r.KeptBack, Now: now}); err != nil {
			return fmt.Errorf("set the desired state of alert group #%d in %s: %w", g.Number, d.PublicID, err)
		}
		if r.Changed != nil {
			r.Changed()
		}
	} else {
		if refresh {
			if err := s.refreshDesired(ctx, q, row.ID, row.DesiredHash, msg); err != nil {
				return fmt.Errorf("refresh the desired state of alert group #%d in %s: %w", g.Number, d.PublicID, err)
			}
		}
		if err := q.SetDeliveryUrgent(ctx, dbgen.SetDeliveryUrgentParams{OrgID: s.orgID, ID: row.ID,
			Urgent: g.Urgent, Now: now}); err != nil {
			return fmt.Errorf("set the urgency of alert group #%d in %s: %w", g.Number, d.PublicID, err)
		}
	}
	if g.Status == groups.StatusResolved {
		if err := s.settleResolved(ctx, q, row.ID, now); err != nil {
			return fmt.Errorf("settle the publication of alert group #%d in %s: %w", g.Number, d.PublicID, err)
		}
	}
	queued, dropped := splitReplies(r, how.replies, row.Unpublished)
	if broken || held || ended(state) {
		queued, dropped = nil, how.replies
	}
	for _, rp := range dropped {
		if err := q.InsertThreadReply(ctx, s.replyParams(row.ID, g.ID, d, rp, replyDropped, now)); err != nil {
			return fmt.Errorf("drop the %s reply of alert group #%d in %s: %w", rp.event.Event, g.Number,
				d.PublicID, err)
		}
	}
	// A Page reply waits for no Root message whose Publication ended Not delivered, as after the worker recorded it
	// since the Page chose its Destinations: it is queued dropped and the round settles its Page (C-32.FR-10); the
	// other replies wait for a later Publication (C-11.FR-10).
	rootless := state == stateNotDelivered && row.Unpublished
	until := timeOf(row.ThreadBatchUntil)
	for _, rp := range queued {
		if rootless && rp.event.Event == groups.EventPaged {
			if err := q.InsertThreadReply(ctx, s.replyParams(row.ID, g.ID, d, rp, replyDropped, now)); err != nil {
				return fmt.Errorf("drop the paged reply of alert group #%d in %s: %w", g.Number, d.PublicID, err)
			}
			continue
		}
		if err := rp.prepare(ctx, q, how, d); err != nil {
			return err
		}
		var err error
		if until, err = s.queueReply(ctx, q, row.ID, g.ID, d, rp, until, now, how.window); err != nil {
			return fmt.Errorf("queue the %s reply of alert group #%d in %s: %w", rp.event.Event, g.Number, d.PublicID,
				err)
		}
	}
	return nil
}

// splitReplies splits the Thread replies of the rendering r in a Destination where the Alert Group has a Root message
// unless unpublished into those it queues and those it creates dropped, whose Timeline has the story: while
// Maintenance windows keep the Alert Group back, every reply is dropped (C-34.FR-11), but for the attached and detached
// of a change whose release follows it in the transaction, which are queued where it has a Root message, since it is
// no longer kept back once the transaction commits (C-37.FR-7, FR-8); on an Alert Group attached before or after the
// change every reply but attached and detached is dropped, since its Root message shows only its line (C-37.FR-7,
// FR-10). A Destination that is Broken, a Storm that holds the delivery or a delivery that ended drops them all.
func splitReplies(r groups.Rendering, replies []reply, unpublished bool) (queued, dropped []reply) {
	for _, rp := range replies {
		attach := attachReply(rp.event.Event)
		switch {
		case r.Attached && !attach, r.KeptBack && (!attach || !r.Releases || unpublished):
			dropped = append(dropped, rp)
		default:
			queued = append(queued, rp)
		}
	}
	return queued, dropped
}

// attachReply reports whether a Thread reply is one of Attach or Detach, the only replies an attached Alert Group gets
// (C-37.FR-10).
func attachReply(e groups.Event) bool {
	return e == groups.EventAttached || e == groups.EventDetached
}

// storedNeeds reads the stored message of the delivery id, locked, and tells what it needs from msg, whose hash is its
// own (storedNeeds). An outgoing webhook keeps no footers, and a rendering without a footer has a stored message
// without one either, since the hash covers the footer, so neither is read.
func (s *Service) storedNeeds(ctx context.Context, q queries, id int64, d Destination, msg encoded) (due, refresh bool,
	err error) {
	// A private plan can also change under an unchanged visible hash.
	if sendsRequests(d.Type) || (!msg.footer && !msg.profile) {
		return false, false, nil
	}
	stored, err := q.GetDesiredMessage(ctx, dbgen.GetDesiredMessageParams{OrgID: s.orgID, ID: id})
	if err != nil {
		return false, false, err
	}
	due, refresh = s.compareStored(stored, msg, d)
	return due, refresh, nil
}

// refreshDesired writes msg over the stored message of the delivery id, whose stored hash stored it keeps, without
// making it due (storedNeeds, RefreshDesiredMessage).
func (s *Service) refreshDesired(ctx context.Context, q queries, id int64, stored []byte, msg encoded) error {
	return q.RefreshDesiredMessage(ctx, dbgen.RefreshDesiredMessageParams{OrgID: s.orgID, ID: id,
		DesiredText: msg.text, DesiredPayload: msg.payload, DesiredHash: stored})
}

// configurationOnly reports whether a rendering comes from a change of configuration, not from an Alert or a Command:
// the dispatcher marks it so (groups.Rendering.Configuration), as the evaluation of the Teams of the open Alert Groups
// on a save (C-25.FR-13) and the re-render of a changed button set, or it has no lifecycle event, or only rises that
// the Route's Minimum severity made (groups.ReasonMinimumSeverity). Such a change publishes Quietly, and its edit of a
// published Root message is claimed after the other due deliveries of its urgency and, when it is not Urgent, after the
// Thread replies and webhook events (SetDesired, ClaimDueDeliveries, Worker.Round). A change that Alerts or a Command
// make always records a lifecycle event — new, continued or resolved Alerts, changed annotations, a rise, a change of
// status — so a rendering without one is a re-render of configuration, the mark of the first Publication or the end
// of a Reopen window or a Grace period.
func configurationOnly(r groups.Rendering) bool {
	if r.Configuration {
		return true
	}
	for _, e := range r.Events {
		if e.Reason != groups.ReasonMinimumSeverity ||
			(e.Event != groups.EventUrgencyRaised && e.Event != groups.EventSeverityRaised) {
			return false
		}
	}
	return true
}

// finalEditsOnly reports whether a rendering is the re-render of a change of configuration of a resolved Alert Group,
// whose final edit still waits (C-12.FR-12, C-26.FR-9): it renders the Root messages whose delivery is pending again,
// Quietly, so that the final edit shows the change, and touches no other — a final edit that went out is not sent
// again, a delivery that ended or is Not delivered is not revived, and no Destination is added.
func finalEditsOnly(r groups.Rendering) bool {
	return r.Configuration && r.Group.Status == groups.StatusResolved
}

// ended reports whether a delivery is in a state that a change of the Desired state does not revive: withheld,
// deleted in the messenger or retired.
func ended(state string) bool {
	return state == "withheld" || state == "deleted_in_messenger" || state == "retired"
}

// statePending is a delivery with work to do, stateNotDelivered one whose last call ended Not delivered.
const (
	statePending      = "pending"
	stateNotDelivered = "not_delivered"
)

// The states a Thread reply is queued in, the open batch of new Alerts, and a reply that was sent.
const (
	replyPending    = "pending"
	replyDropped    = "dropped"
	replyCollecting = "collecting"
	replySent       = "sent"
)

// replyParams queue the Thread reply of one lifecycle event in a state, due now, with the loudness and Mentions the
// event was recorded with: a reply queued before a change of the Route keeps them (C-36.FR-4).
func (s *Service) replyParams(deliveryID, groupID int64, d Destination, rp reply, state string,
	now time.Time) dbgen.InsertThreadReplyParams {
	fingerprints := rp.event.Fingerprints
	if fingerprints == nil {
		fingerprints = []string{}
	}
	p := dbgen.InsertThreadReplyParams{OrgID: s.orgID, DeliveryID: deliveryID, AlertGroupID: groupID,
		DestinationID: d.ID, Event: string(rp.event.Event), EventSeqs: []int64{rp.event.Seq},
		Loudness: string(rp.event.Loudness), Mentions: mentionsOf(rp.event), Fingerprints: fingerprints,
		State: state, Due: now, Now: now, EventData: rp.data}
	if t, ok := pageOf(rp.event, d.ID); ok && rp.event.Event == groups.EventPaged {
		p = pageParams(p, rp.event, t)
	}
	return p
}

// queueReply queues the Thread reply of one lifecycle event and returns the end of the Thread batching window
// (C-11.FR-4). New Alerts with no open window are replied to at once and open one; within the window they join the
// delivery's one collecting batch, which is due when the window ends, and a new batch moves the end of the window to
// its due time plus the window, so that Alerts that keep arriving make one reply per window. The batching keys on the
// row, not on the event alone: new Alerts that removed the acknowledgement (C-36.FR-6) are never collected into an open
// batch, but replied to at once, and open the window as the first new Alerts do. Other events are replied to at once.
func (s *Service) queueReply(ctx context.Context, q queries, deliveryID, groupID int64, d Destination, rp reply,
	until *time.Time, now time.Time, window time.Duration) (*time.Time, error) {
	e := rp.event
	p := s.replyParams(deliveryID, groupID, d, rp, replyPending, now)
	if e.Event != groups.EventAlertsAdded {
		return until, q.InsertThreadReply(ctx, p)
	}
	if until == nil || !until.After(now) || e.Variant == groups.VariantRemoves {
		// A batch the removal finds still collecting keeps its due time, the end of the window it opened.
		end := now.Add(window)
		if err := q.InsertThreadReply(ctx, p); err != nil {
			return nil, err
		}
		return &end, s.setBatchUntil(ctx, q, deliveryID, end, now)
	}
	inserted, err := q.CollectAlerts(ctx, dbgen.CollectAlertsParams{OrgID: s.orgID, DeliveryID: deliveryID,
		AlertGroupID: groupID, DestinationID: d.ID, EventSeqs: p.EventSeqs, Loudness: p.Loudness,
		Mentions: p.Mentions, Fingerprints: p.Fingerprints, EventData: p.EventData, Due: *until, Now: now})
	if err != nil || !inserted {
		return until, err
	}
	end := until.Add(window)
	return &end, s.setBatchUntil(ctx, q, deliveryID, end, now)
}

func (s *Service) setBatchUntil(ctx context.Context, q queries, deliveryID int64, until, now time.Time) error {
	return q.SetThreadBatchUntil(ctx, dbgen.SetThreadBatchUntilParams{OrgID: s.orgID, ID: deliveryID, Until: until,
		Now: now})
}

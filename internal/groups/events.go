// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"fmt"

	"github.com/muster-io/muster/internal/groups/dbgen"
	msg "github.com/muster-io/muster/internal/messages"
)

// Event is a lifecycle event (C-09.FR-22, C-10.FR-15, C-17.FR-11): the name a Timeline entry carries.
type Event string

// The lifecycle events of C-09.FR-22.
const (
	EventCreated             Event = "created"
	EventAlertsAdded         Event = "alerts_added"
	EventAlertReplaced       Event = "alert_replaced"
	EventAlertResolved       Event = "alert_resolved"
	EventAlertContinued      Event = "alert_continued"
	EventAnnotationsChanged  Event = "annotations_changed"
	EventSeverityRaised      Event = "severity_raised"
	EventUrgencyRaised       Event = "urgency_raised"
	EventReopened            Event = "reopened"
	EventSnoozeEnded         Event = "snooze_ended"
	EventResolved            Event = "resolved"
	EventMovedToDefaultRoute Event = "moved_to_default_route"
	EventUnacknowledged      Event = "unacknowledged"
)

// The lifecycle events of the Commands (C-10.FR-15); note_added is recorded by its Note in notes, not in
// timeline_entries.
const (
	EventAcknowledged Event = "acknowledged"
	EventTakeover     Event = "takeover"
	EventUnresolved   Event = "unresolved"
	EventSnoozed      Event = "snoozed"
	EventUnsnoozed    Event = "unsnoozed"
	EventNoteAdded    Event = "note_added"
)

// The lifecycle events of the timers (C-17.FR-11). notices_missed stands for overdue ack timeout notices or Reminders
// collapsed into one, and carries the Mentions of the notices it stands for.
const (
	EventAckTimeout         Event = "ack_timeout"
	EventUnclaimed          Event = "unclaimed"
	EventReminder           Event = "reminder"
	EventReminderAnswered   Event = "reminder_answered"
	EventAutoUnacknowledged Event = "auto_unacknowledged"
	EventNoticesMissed      Event = "notices_missed"
)

// The lifecycle events of the Teams of an Alert Group (C-25.FR-6, FR-7, revised C-09.FR-22): a Team that joins its
// Teams, and a value of the Team label that names no Team, once per value.
const (
	EventTeamJoined       Event = "team_joined"
	EventUnknownTeamValue Event = "unknown_team_value"
)

// EventDestinationJoined is the lifecycle event of C-26.FR-5 (revised C-09.FR-22): an Alert Group that reaches a
// Destination after its first Publication elsewhere, because its Alerts raised its Severity level into the
// Destination's condition or brought a Team, publishes there — Loud with the Mentions of a new Alert Group while it is
// firing, Quiet while it is acknowledged or snoozed. One is recorded per Destination it joins.
const EventDestinationJoined Event = "destination_joined"

// EventPageNotDelivered is the lifecycle event of C-30.FR-7 and C-32.FR-10 (revised C-09.FR-22): a Page that reached
// its person nowhere, here a call through a Notification gateway that ended Not delivered — Quiet, without Mentions,
// of the Timeline kind escalation, nothing in a messenger. Its entry names the people in paged_user_ids, the gateway
// and the reason. escalation_step_skipped and escalation_webhook are in escalation.go.
const EventPageNotDelivered Event = "page_not_delivered"

// EventAssigneesChanged is the lifecycle event of C-32.FR-12 (revised C-09.FR-22): the Assignees of an Alert Group
// changed — a Page reached someone, or Acknowledge, Snooze or Resolve cleared them — Quiet, without Mentions, of the
// Timeline kind escalation, an update of the Root messages. Its entry keeps the Assignees after the change in
// assignees (assignees.go).
const EventAssigneesChanged Event = "assignees_changed"

// The lifecycle events of Maintenance windows (C-34.FR-13, revised C-09.FR-22), both of the Timeline kind system with
// the system entry of the same name, and system transitions with Muster as the actor (maintenance.go):
// maintenance_started, Quiet without Mentions, when a window starts to keep the Alert Group back, naming the window;
// maintenance_ended when it stops being kept back, naming its cause — Loud with the Mentions of a new Alert Group while
// it is firing and nobody owns it, whatever the cause, Quiet while it is acknowledged, snoozed or resolved.
const (
	EventMaintenanceStarted Event = "maintenance_started"
	EventMaintenanceEnded   Event = "maintenance_ended"
)

// EventPaged is the lifecycle event of C-32.FR-9 and FR-19 (revised C-09.FR-22): an Escalation step, or an action of a
// Notification rule, Pages people, a Team or everyone in the chat by Mention — Loud with the Mention paged, of the
// Timeline kind escalation, a Thread reply in the Threads of its chain's Destinations (C-32.FR-8). Its entry names
// the people in paged_user_ids, or the Team of a page_team step in team_id and its token in page_everyone, and the
// importance of a Page of people in page_importance. A Page by a call through a Notification gateway (VariantCall,
// C-30.FR-4) is Quiet, without Mentions, nothing in a messenger: the gateway calls; its entry names the person and
// the gateway in gateway_connection_id.
const EventPaged Event = "paged"

// The lifecycle events of Attach and Detach (C-37.FR-15, revised C-09.FR-22), all Quiet without Mentions, whose
// entries name the other Alert Group (entry.Other): attached, of the kind status, when the Alert Group is attached to a
// main Alert Group and takes its status (C-37.FR-4); alert_group_attached, of the kind system with the system entry of
// the same name, on the main Alert Group; status_followed, of the kind status, when an attached Alert Group takes a new
// status of its main Alert Group (C-37.FR-5, FR-6, recorded from S-203); detached, of the kind status, when it is
// detached by a person or by the system (C-37.FR-6, FR-8); alert_group_detached, of the kind system, on the main Alert
// Group.
const (
	EventAttached           Event = "attached"
	EventAlertGroupAttached Event = "alert_group_attached"
	EventStatusFollowed     Event = "status_followed"
	EventDetached           Event = "detached"
	EventAlertGroupDetached Event = "alert_group_detached"
)

// ReachEvents are the lifecycle events by which the Destinations an Alert Group reaches can grow (C-26.FR-4, FR-5): a
// Team that joins it, which adds the Team's Destinations, and a rise of its Severity level, which adds the Destinations
// whose condition it now meets. The dispatcher records destination_joined only after one of them that Alerts made, and
// delivery creates the deliveries of newly reached Destinations only after one of them, so that both read the same
// notion of a growing reach; Alerts that join without a Team or a rise add no Destination.
var ReachEvents = []Event{EventTeamJoined, EventSeverityRaised, EventUrgencyRaised}

// Kind is the Timeline kind of an entry.
type Kind string

// The Timeline kinds stored in timeline_entries; Notes and delivery events are merged in from their own tables.
const (
	KindStatus   Kind = "status"
	KindAlerts   Kind = "alerts"
	KindTimers   Kind = "timers"
	KindSystem   Kind = "system"
	KindNotes    Kind = "notes"
	KindDelivery Kind = "delivery"
	// KindEscalation is the kind of the events of Escalation chains and Pages (C-32.FR-19), from L2.
	KindEscalation Kind = "escalation"
)

// Loudness says whether an event asks for attention (Loud) or only updates what is shown (Quiet).
type Loudness string

// The loudness of a lifecycle event.
const (
	Loud  Loudness = "loud"
	Quiet Loudness = "quiet"
)

// Mention is a symbolic Mention that each Destination turns into real Mentions from C-12 on.
type Mention string

// The symbolic Mentions: the Owner before the transition, the previous Owner of a Takeover, or the name of a
// Destination setting of C-12.FR-8.
const (
	MentionOwner         Mention = "owner"
	MentionPreviousOwner Mention = "previous_owner"
	MentionNewAlertGroup Mention = "new_alert_group"
	MentionNewAlerts     Mention = "new_alerts"
	MentionReopen        Mention = "reopen"
	MentionAckTimeout    Mention = "ack_timeout"
	MentionSnoozeEnded   Mention = "snooze_ended"
	MentionRiseToUrgent  Mention = "rise_to_urgent"
	// MentionPaged is the Mention of paged: the people of the Page by their Account links, or the Team mention or the
	// token of a page_team step, in the Destinations of the chain (C-32.FR-9).
	MentionPaged Mention = "paged"
)

// Variant tells apart the rows of one event: the status an Alert Group had or returns to, or whether a rise to
// Urgent, or new Alerts, removed an acknowledgement or a Snooze.
type Variant string

// The variants of the rows of C-09.FR-22 and C-10.FR-15; VariantAny is an event with a single row. unacknowledged
// has two: by the Command Unacknowledge, and when its Owner is disabled or deleted. paged may be by Mention, by direct message or by a
// call through a Notification gateway (VariantCall). alerts_added has VariantRemoves for new Alerts that removed the
// acknowledgement where the Route says so (C-36.FR-6), as urgency_raised has it for a rise that removed one.
const (
	VariantAny           Variant = ""
	VariantFiring        Variant = "firing"
	VariantAcknowledged  Variant = "acknowledged"
	VariantSnoozed       Variant = "snoozed"
	VariantRemoves       Variant = "removes"
	VariantRemovesNone   Variant = "removes_none"
	VariantCommand       Variant = "command"
	VariantOwnerReleased Variant = "owner_released"
	VariantCall          Variant = "call"
	VariantDirectMessage Variant = "direct_message"
	// VariantResolved is the row of maintenance_ended of an Alert Group that resolved while it was kept back.
	VariantResolved Variant = "resolved"
)

// Row is one row of the lifecycle event table: its event and variant, its Timeline kind, loudness and Mentions.
type Row struct {
	Event    Event
	Variant  Variant
	Kind     Kind
	Loudness Loudness
	Mentions []Mention
}

// Table is the lifecycle event table of C-09.FR-22 with the rows of C-10.FR-15, C-17.FR-11, C-25, C-26, C-30, C-32,
// C-34 and C-37, a closed list:
// every transition and change of an Alert Group records exactly one entry of one of its rows. The CHECKs of
// timeline_entries back the kinds and Mentions. notices_missed has no Mentions of its own: its entry carries those of
// the notices it stands for (ack_timeout or owner). The loudness and Mentions are those of L1, which a Route that lists
// all seven Loud events records; the Loud events of the Alert Group's Route make the rows they govern Quiet
// (loudness.go, C-36.FR-2).
var Table = []Row{
	{EventCreated, VariantAny, KindStatus, Loud, []Mention{MentionNewAlertGroup}},
	{EventAlertsAdded, VariantFiring, KindAlerts, Loud, []Mention{MentionNewAlerts}},
	{EventAlertsAdded, VariantAcknowledged, KindAlerts, Quiet, nil},
	{EventAlertsAdded, VariantSnoozed, KindAlerts, Quiet, nil},
	{EventAlertsAdded, VariantRemoves, KindAlerts, Loud, []Mention{MentionOwner, MentionNewAlerts}},
	{EventAlertReplaced, VariantAny, KindAlerts, Quiet, nil},
	{EventAlertResolved, VariantAny, KindAlerts, Quiet, nil},
	{EventAlertContinued, VariantAny, KindAlerts, Quiet, nil},
	{EventAnnotationsChanged, VariantAny, KindAlerts, Quiet, nil},
	{EventSeverityRaised, VariantAny, KindAlerts, Quiet, nil},
	{EventTeamJoined, VariantAny, KindAlerts, Quiet, nil},
	{EventUrgencyRaised, VariantRemoves, KindStatus, Loud, []Mention{MentionOwner, MentionRiseToUrgent}},
	{EventUrgencyRaised, VariantRemovesNone, KindStatus, Quiet, nil},
	{EventReopened, VariantFiring, KindStatus, Loud, []Mention{MentionReopen}},
	{EventReopened, VariantAcknowledged, KindStatus, Loud, []Mention{MentionOwner}},
	{EventReopened, VariantSnoozed, KindStatus, Quiet, nil},
	{EventSnoozeEnded, VariantAny, KindStatus, Loud, []Mention{MentionSnoozeEnded}},
	{EventResolved, VariantAny, KindStatus, Quiet, nil},
	{EventMovedToDefaultRoute, VariantAny, KindSystem, Quiet, nil},
	{EventUnknownTeamValue, VariantAny, KindSystem, Quiet, nil},
	{EventDestinationJoined, VariantFiring, KindSystem, Loud, []Mention{MentionNewAlertGroup}},
	{EventDestinationJoined, VariantAcknowledged, KindSystem, Quiet, nil},
	{EventDestinationJoined, VariantSnoozed, KindSystem, Quiet, nil},
	{EventUnacknowledged, VariantOwnerReleased, KindStatus, Loud, nil},
	{EventAcknowledged, VariantAny, KindStatus, Quiet, nil},
	{EventTakeover, VariantAny, KindStatus, Loud, []Mention{MentionPreviousOwner}},
	{EventUnacknowledged, VariantCommand, KindStatus, Quiet, nil},
	{EventUnresolved, VariantAny, KindStatus, Quiet, nil},
	{EventSnoozed, VariantAny, KindStatus, Quiet, nil},
	{EventUnsnoozed, VariantAny, KindStatus, Quiet, nil},
	{EventNoteAdded, VariantAny, KindNotes, Quiet, nil},
	{EventAckTimeout, VariantAny, KindTimers, Loud, []Mention{MentionAckTimeout}},
	{EventUnclaimed, VariantAny, KindTimers, Quiet, nil},
	{EventReminder, VariantAny, KindTimers, Loud, []Mention{MentionOwner}},
	{EventReminderAnswered, VariantAny, KindTimers, Quiet, nil},
	{EventAutoUnacknowledged, VariantAny, KindStatus, Loud, []Mention{MentionOwner}},
	{EventNoticesMissed, VariantAny, KindTimers, Loud, nil},
	{EventPaged, VariantAny, KindEscalation, Loud, []Mention{MentionPaged}},
	{EventPaged, VariantCall, KindEscalation, Quiet, nil},
	{EventPaged, VariantDirectMessage, KindEscalation, Quiet, nil},
	{EventPageNotDelivered, VariantAny, KindEscalation, Quiet, nil},
	{EventEscalationStepSkipped, VariantAny, KindEscalation, Quiet, nil},
	{EventEscalationWebhook, VariantAny, KindEscalation, Quiet, nil},
	{EventAssigneesChanged, VariantAny, KindEscalation, Quiet, nil},
	{EventMaintenanceStarted, VariantAny, KindSystem, Quiet, nil},
	{EventMaintenanceEnded, VariantFiring, KindSystem, Loud, []Mention{MentionNewAlertGroup}},
	{EventMaintenanceEnded, VariantAcknowledged, KindSystem, Quiet, nil},
	{EventMaintenanceEnded, VariantSnoozed, KindSystem, Quiet, nil},
	{EventMaintenanceEnded, VariantResolved, KindSystem, Quiet, nil},
	{EventAttached, VariantAny, KindStatus, Quiet, nil},
	{EventAlertGroupAttached, VariantAny, KindSystem, Quiet, nil},
	{EventStatusFollowed, VariantAny, KindStatus, Quiet, nil},
	{EventDetached, VariantAny, KindStatus, Quiet, nil},
	{EventAlertGroupDetached, VariantAny, KindSystem, Quiet, nil},
}

// rowOf is the row of the event and variant; an event outside the table is a programming error.
func rowOf(e Event, v Variant) Row {
	for _, r := range Table {
		if r.Event == e && r.Variant == v {
			return r
		}
	}
	panic(fmt.Sprintf("groups: no lifecycle event %s (%s)", e, v))
}

// statusVariant is the variant of the rows that depend on a status: alerts_added, reopened and destination_joined.
func statusVariant(s Status) Variant {
	switch s {
	case StatusAcknowledged:
		return VariantAcknowledged
	case StatusSnoozed:
		return VariantSnoozed
	default:
		return VariantFiring
	}
}

// endedVariant is the variant of the maintenance_ended of an Alert Group in the status s: firing, which nobody owns
// (C-34.FR-13), acknowledged, snoozed, or resolved while it was kept back.
func endedVariant(s Status) Variant {
	if s == StatusResolved {
		return VariantResolved
	}
	return statusVariant(s)
}

// SystemEvent is the system_event of a system entry.
type SystemEvent string

// The system entries this capability writes, fallback_template_used, which the dispatcher records when the
// re-render step reports a Route template that failed (C-12.FR-6), and unknown_team_value, the system entry of the
// lifecycle event of the same name (C-25.FR-7), and destination_joined, the system entry of its lifecycle event
// (C-26.FR-5).
const (
	SystemMovedToDefaultRoute  SystemEvent = "moved_to_default_route"
	SystemMusterUnavailable    SystemEvent = "muster_unavailable"
	SystemFallbackTemplateUsed SystemEvent = "fallback_template_used"
	SystemUnknownTeamValue     SystemEvent = "unknown_team_value"
	SystemDestinationJoined    SystemEvent = "destination_joined"
	SystemMaintenanceStarted   SystemEvent = "maintenance_started"
	SystemMaintenanceEnded     SystemEvent = "maintenance_ended"
	SystemAlertGroupAttached   SystemEvent = "alert_group_attached"
	SystemAlertGroupDetached   SystemEvent = "alert_group_detached"
)

// ReasonMinimumSeverity is the reason of a severity_raised, or of the Quiet urgency_raised that removes nothing, that
// the Minimum severity of the Route made rather than an Alert (C-26.FR-9); ReasonCodeMinimumSeverity is its code.
const (
	ReasonMinimumSeverity     = "Minimum severity of the Route"
	ReasonCodeMinimumSeverity = "minimum_severity"
)

// ReasonNewAlerts is the reason of the alerts_added that removes the acknowledgement (C-36.FR-6); ReasonCodeNewAlerts
// is its code.
const (
	ReasonNewAlerts     = "New Alerts arrived"
	ReasonCodeNewAlerts = "new_alerts"
)

// threadEvent keeps the actual producer's rows. A later join on fingerprints
// cannot distinguish Integrations or reconstruct changed Static labels.
func threadEvent(p dbgen.InsertTimelineEntryParams, rows []*alertRow) *msg.ThreadEventData {
	e := &msg.ThreadEventData{Version: 1, OrgID: p.OrgID, GroupID: p.AlertGroupID, Seq: p.EventSeq.Int64, Event: p.Event.String, At: p.At,
		Reason: p.Reason.String, ReplacedLabel: p.ReplacedLabel.String, FromStatus: p.FromStatus.String, MissedCount: p.MissedCount.Int64, Cause: p.Cause.String}
	for _, a := range rows {
		if a.IntegrationPublicID == "" {
			continue
		}
		end := a.EndedAt
		if !a.Firing && end == nil {
			end = &p.At
		}
		e.Alerts = append(e.Alerts, msg.SourceAlert{AlertID: a.ID, IntegrationID: a.IntegrationPublicID, Episode: a.Episode, Fingerprint: a.Fingerprint,
			Labels: a.Labels, Annotations: a.Annotations, StartsAt: a.StartsAt, EndsAt: end, GeneratorURL: a.GeneratorURL, Firing: a.Firing})
	}
	return e
}

// SaveThreadNotice stores one bounded Ack Timeout input after the first real
// recipient is known, in the transaction that inserted the Timeline entry.
func SaveThreadNotice(ctx context.Context, tx DBTX, e *msg.ThreadEventData, notice []byte) error {
	n, err := dbgen.New(tx).SaveThreadNotice(ctx, dbgen.SaveThreadNoticeParams{OrgID: e.OrgID, AlertGroupID: e.GroupID, EventSeq: e.Seq, At: e.At, Notice: notice})
	if err != nil {
		return fmt.Errorf("save Ack Timeout notice: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("save Ack Timeout notice: expected one event, updated %d", n)
	}
	return nil
}

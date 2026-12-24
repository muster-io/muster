// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages/dbgen"
)

// Thread replies and the Storm summary (C-12.FR-3, FR-10), in the language of the Route.

// The lifecycle events a Thread reply is about (C-09.FR-22, C-10.FR-15, C-17.FR-11).
const (
	EventAlertsAdded        = "alerts_added"
	EventAlertReplaced      = "alert_replaced"
	EventReopened           = "reopened"
	EventTakeover           = "takeover"
	EventSnoozeEnded        = "snooze_ended"
	EventUrgencyRaised      = "urgency_raised"
	EventResolved           = "resolved"
	EventUnacknowledged     = "unacknowledged"
	EventAckTimeout         = "ack_timeout"
	EventUnclaimed          = "unclaimed"
	EventReminder           = "reminder"
	EventAutoUnacknowledged = "auto_unacknowledged"
	EventNoticesMissed      = "notices_missed"
	EventMaintenanceEnded   = "maintenance_ended"
	EventAttached           = "attached"
	EventDetached           = "detached"
)

// The causes of a maintenance_ended by which a window ended — its end, its early close or the deletion of its object —
// whose Thread reply says so (C-34.FR-19 as revised); any other cause, window_changed included, which leaves its window
// running, says that no window keeps the Alert Group back any more.
var windowCauses = []string{"window_ended", "window_closed", "window_deleted"}

// ReplyInput is a Thread reply to render: its lifecycle event, the number of the first event it stands for, the
// fingerprints of the new Alerts it lists and how many it lists at most, and the symbolic Mentions it carries. An ack
// timeout notice renders the Route's template for Markup, plain text when empty; a failing template is reported to
// Fallback with its detail, and what to run once the transaction of the render committed — the counter and the log
// line of a failure — is handed to After, or run at once when After is nil.
type ReplyInput struct {
	Page         *PageInput
	EventSeqs    []int64
	EventData    []byte
	DetailsSince time.Time
	Event        string
	Seq          int64
	Fingerprints []string
	Listed       int
	Mentions     []string
	Markup       Markup
	After        func(f func(context.Context))
	Fallback     func(detail string)
}

// Reply renders the Thread reply in of the Alert Group groupID, reading through db.
func (r *Renderer) Reply(ctx context.Context, db DBTX, groupID int64, in ReplyInput) (Message, error) {
	var src *Source
	var err error
	if r.pinned != nil && (len(in.EventSeqs) > 0 || !in.DetailsSince.IsZero() || len(in.EventData) > 0 || in.Page != nil) {
		src, err = r.loadGroup(ctx, db, groupID)
		if err != nil {
			return Message{}, err
		}
		// A captured event requires the event-time reader even if the pin
		// is unavailable. Ordinary rows still use the old path in backfill.
		if src.presentation != nil || len(in.EventData) != 0 {
			if src.presentation == nil {
				src.presentation = &Presentation{}
			}
			return r.queuedThread(ctx, db, src, in)
		}
		if in.Page != nil {
			return PageMessage(src.Route.Language, src.Route.Name, src.TimeZone, src.Status, *in.Page), nil
		}
	}
	if in.Event == EventAckTimeout {
		return r.ackTimeoutNotice(ctx, db, groupID, in)
	}
	if src == nil {
		src, err = r.loadGroup(ctx, db, groupID)
		if err != nil {
			return Message{}, err
		}
	}
	lang := language(src.Route.Language)
	m := Message{Kind: KindReply, Language: lang, TimeZone: src.TimeZone, Colour: src.Status, Buttons: []Button{}}
	q := r.q(db)
	entry := func() (dbgen.GetReplyEntryRow, error) {
		e, err := q.GetReplyEntry(ctx, dbgen.GetReplyEntryParams{OrgID: r.orgID, AlertGroupID: groupID,
			EventSeq: in.Seq})
		if errors.Is(err, pgx.ErrNoRows) {
			return e, nil
		}
		if err != nil {
			return e, fmt.Errorf("read the event of the thread reply of alert group #%d: %w", src.Number, err)
		}
		return e, nil
	}
	switch in.Event {
	case EventAlertsAdded:
		lines, err := r.newAlerts(ctx, q, src, in)
		if err != nil {
			return Message{}, err
		}
		// New Alerts that removed the acknowledgement (C-36.FR-6) are the only ones that mention the Owner, whom they
		// always mention (C-36.FR-2), and whose entry changed the status from acknowledged: their reply says so first
		// and names the Owner they removed, read from that entry, which no other reply of new Alerts needs.
		if slices.Contains(in.Mentions, mentions.Owner) {
			e, err := entry()
			if err != nil {
				return Message{}, err
			}
			if e.FromStatus == ColourAcknowledged {
				lines = append([]string{T(lang, "reply.newAlertsRemoveAck", Args{"owner": Value(e.OwnerName)})},
					lines...)
			}
		}
		m.Lines = lines
	case EventAlertReplaced:
		e, err := entry()
		if err != nil {
			return Message{}, err
		}
		if e.ReplacedLabel == "" {
			m.Lines = []string{T(lang, "reply.replacedUnknown", nil)}
		} else {
			m.Lines = []string{T(lang, "reply.replaced", Args{"label": e.ReplacedLabel})}
		}
	case EventUnacknowledged:
		e, err := entry()
		if err != nil {
			return Message{}, err
		}
		key := "reply.ownerDisabled"
		if e.Reason == "owner_deleted" {
			key = "reply.ownerDeleted"
		}
		m.Lines = []string{T(lang, key, nil)}
	case EventNoticesMissed:
		e, err := entry()
		if err != nil {
			return Message{}, err
		}
		m.Lines = []string{N(lang, "reply.noticesMissed", max(e.MissedCount, 1), nil)}
	case EventMaintenanceEnded:
		// The one reply of the release of an Alert Group published before a Maintenance window kept it back
		// (C-34.FR-19): its Alerts still firing now, and whether a window ended, by the cause of the entry.
		e, err := entry()
		if err != nil {
			return Message{}, err
		}
		key := "reply.maintenanceReleased"
		if slices.Contains(windowCauses, e.Cause) {
			key = "reply.maintenanceEnded"
		}
		m.Lines = []string{N(lang, key, src.FiringCount, nil)}
	case EventReminder:
		e, err := entry()
		if err != nil {
			return Message{}, err
		}
		m.Lines = []string{T(lang, "reply.reminder", Args{"user": Value(cmp.Or(e.OwnerName, src.Owner))})}
		m.Buttons = r.reminderButtons(src.PublicID, lang)
	case EventAttached, EventDetached:
		e, err := entry()
		if err != nil {
			return Message{}, err
		}
		m.Lines = []string{attachReply(lang, in.Event, e)}
	default:
		m.Lines = []string{replyText(src, lang, in.Event)}
	}
	return m, nil
}

// reminderButtons are the buttons of a Reminder (C-17.FR-4): "Still on it" and "Unack", whose action ids of the
// subject reply name the Alert Group publicID, signed with the active key when the reply is rendered. A Reminder whose
// buttons cannot both be signed — no Keyring, or no active key — goes without buttons.
func (r *Renderer) reminderButtons(publicID, lang string) []Button {
	if r.keys == nil {
		return []Button{}
	}
	out := make([]Button, 0, 2)
	for _, cmd := range []string{buttons.CommandStillOnIt, buttons.CommandUnacknowledge} {
		id, kid, err := buttons.Sign(r.keys, buttons.Action{Subject: buttons.SubjectReply, PublicID: publicID,
			Command: cmd})
		if err != nil {
			return []Button{}
		}
		out = append(out, Button{Command: cmd, Label: buttonLabel(lang, buttons.Button{Command: cmd}, nil),
			ActionID: id, KeyID: kid})
	}
	return out
}

// attachReply is the Thread reply of attached or detached from its entry e (C-37.FR-10): "Attached to #1287 by @ivan;
// it follows the status of #1287.", "Detached from #1287 by @ivan", or for the Detach the system made when the main
// Alert Group resolved by itself "Detached from #1287: #1287 resolved by itself" (C-37.FR-6); one whose main Alert
// Group is gone from the summary rows names none.
func attachReply(lang, event string, e dbgen.GetReplyEntryRow) string {
	if e.OtherNumber == 0 {
		return T(lang, "reply."+event+"Unknown", nil)
	}
	number := strconv.FormatInt(e.OtherNumber, 10)
	if event == EventDetached && e.ActorLogin == "" {
		return T(lang, "reply.detachedBySystem", Args{"number": number})
	}
	actor := e.ActorLogin
	if e.ActorKind == "user" {
		actor = "@" + actor
	}
	return T(lang, "reply."+event, Args{"number": number, "actor": Value(actor)})
}

// Done is the answer to a press whose Command ran: "Done: {command}", the Command named in lang.
func Done(lang, command string) string {
	key := map[string]string{buttons.CommandStillOnIt: "stillOnIt"}[command]
	return T(lang, "press.done", Args{"command": T(lang, "command."+cmp.Or(key, command), nil)})
}

// DoneFor is the answer to a press or a Text command whose Command ran on the Alert Group #number and was followed by
// attached Alert Groups attached to it (C-37.FR-11): "Acknowledged #1287 and 2 attached Alert Groups" in lang, with
// "Took over" for an Acknowledge that was a Takeover and the Command's own word for the others (journal D764); with
// none attached, Done.
func DoneFor(lang, command string, takeover bool, number int64, attached int) string {
	if attached <= 0 {
		return Done(lang, command)
	}
	did := command
	if takeover && command == buttons.CommandAcknowledge {
		did = "takeover"
	}
	return N(lang, "press.withAttached", int64(attached), Args{"did": T(lang, "press.did."+did, nil),
		"number": strconv.FormatInt(number, 10)})
}

// replyText is the text of a Thread reply that needs nothing but the Alert Group.
func replyText(src *Source, lang, event string) string {
	switch event {
	case EventReopened:
		return T(lang, "reply.reopened", nil)
	case EventTakeover:
		return T(lang, "reply.takeover", Args{"user": Value(src.Owner)})
	case EventSnoozeEnded:
		return T(lang, "reply.snoozeEnded", nil)
	case EventUrgencyRaised:
		return T(lang, "reply.urgent", nil)
	case EventResolved:
		return T(lang, "reply.resolvedAutomatically", Args{"reason": reason(lang, src.ResolveReason)})
	case EventUnclaimed:
		return T(lang, "reply.unclaimed", nil)
	case EventAutoUnacknowledged:
		return T(lang, "reply.autoUnacknowledged", nil)
	}
	return "#" + strconv.FormatInt(src.Number, 10) + " " + event
}

// ackTimeoutNotice is an ack timeout notice (C-17.FR-2, C-12.FR-4): the Route's ack_timeout_notice template, or the
// built-in one, rendered in the sandbox on the Alert Group with its Alerts, and only links — "Open in Muster" and the
// Alert Group's links — without buttons. A Route template that fails gives way to the built-in one and is settled as
// for the Root message (C-12.FR-6): the Route's template error and MusterTemplateError in the transaction db, and
// muster_template_errors_total and the log line once it committed.
func (r *Renderer) ackTimeoutNotice(ctx context.Context, db DBTX, groupID int64, in ReplyInput) (Message, error) {
	src, err := r.Load(ctx, db, groupID)
	if err != nil {
		return Message{}, err
	}
	lang, markup := language(src.Route.Language), cmp.Or(in.Markup, MarkupPlain)
	if p := src.presentation; p != nil && !p.Unreadable {
		ch := p.Channels[channelName(markup)]
		thread := ProfileRequest{Event: EventAckTimeout, Blocks: ch.Blocks, Thread: ch.Thread}.withThread()
		thread.links, err = r.threadLinks(ctx, db, profileLabels{src: src}, thread, false)
		if err != nil {
			return Message{}, err
		}
		src.Links = thread.threadCaptions(p.Exclusions)
	}
	builtin := BuiltinSource(TemplateAckTimeoutNotice, lang)
	source := cmp.Or(deref(src.Route.AckTimeoutNotice), builtin)
	attempt, err := r.BeginProfileAttempt(ctx, db, src)
	if err != nil {
		return Message{}, err
	}
	channel := channelName(markup)
	if attempt != nil && channel != "" {
		p := src.presentation
		source = cmp.Or(p.AckTimeout, deref(p.Channels[channel].AckTimeoutNotice), builtin)
		if p.Unreadable {
			attempt.record(templatePart{channel, "", "profile"}, "profile", true)
		}
	} else {
		attempt = nil
	}
	var failures []Failure
	var rendered []string
	text, err := r.notice(source, src, markup)
	switch {
	case err != nil && source != builtin:
		failures = []Failure{{Template: TemplateAckTimeoutNotice, Error: sandboxError(err)}}
		if text, err = r.notice(builtin, src, markup); err != nil {
			return Message{}, fmt.Errorf("render the built-in ack timeout notice: %w", err)
		}
	case err != nil:
		return Message{}, fmt.Errorf("render the built-in ack timeout notice: %w", err)
	case source != builtin:
		rendered = []string{TemplateAckTimeoutNotice}
	}
	var after func(context.Context)
	if attempt != nil {
		if source != builtin {
			attempt.record(templatePart{channel, "", TemplateAckTimeoutNotice}, source, len(failures) != 0)
		}
		err = r.QueueProfileAttempt(ctx, db, attempt)
		failures = nil
	} else {
		after, err = r.Settle(ctx, db, src, failures, rendered)
	}
	if err != nil {
		return Message{}, err
	}
	for _, f := range failures {
		if in.Fallback != nil {
			in.Fallback(f.Detail())
		}
	}
	if after != nil {
		if in.After != nil {
			in.After(after)
		} else {
			after(ctx)
		}
	}
	return Message{Kind: KindReply, Language: lang, TimeZone: src.TimeZone, Colour: src.Status, Buttons: []Button{},
		Body: &Body{Text: Neutralize(text), Markup: markup},
		Links: append([]Link{{Text: T(lang, "link.open", nil), URL: r.GroupURL(src.PublicID)}},
			linksOf(src.Links, lang)...)}, nil
}

// notice runs the ack_timeout_notice template source on src for markup and records how long it took.
func (r *Renderer) notice(source string, src *Source, markup Markup) (string, error) {
	start := r.real.Now()
	defer func() { observe(TemplateAckTimeoutNotice, r.real.Now().Sub(start)) }()
	return r.execute(TemplateAckTimeoutNotice, source, SafeData(r.data(src), markup))
}

// newAlerts are the lines of a new-Alert Thread reply: "New alerts (N):", one line per new Alert with its labels that
// the Alert Group's common labels do not already say, at most in.Listed of them, then "…and K more — open in Muster".
func (r *Renderer) newAlerts(ctx context.Context, q queries, src *Source, in ReplyInput) ([]string, error) {
	lang := language(src.Route.Language)
	lines := []string{T(lang, "reply.alertsAdded", Args{"count": strconv.Itoa(len(in.Fingerprints))})}
	listed := in.Fingerprints
	if in.Listed >= 0 && len(listed) > in.Listed {
		listed = listed[:in.Listed]
	}
	rows, err := q.ListAlertsByFingerprint(ctx, dbgen.ListAlertsByFingerprintParams{OrgID: r.orgID,
		AlertGroupID: src.ID, Fingerprints: listed})
	if err != nil {
		return nil, fmt.Errorf("read the new alerts of alert group #%d: %w", src.Number, err)
	}
	byFingerprint := make(map[string]map[string]string, len(rows))
	for _, a := range rows {
		byFingerprint[a.Fingerprint] = jsonMap(a.Labels)
	}
	for _, fp := range listed {
		labels := byFingerprint[fp]
		var parts []string
		for _, name := range slices.Sorted(maps.Keys(labels)) {
			if slices.Contains(excludedLabels, name) || src.CommonLabels[name] == labels[name] {
				continue
			}
			parts = append(parts, Value(name)+": "+Value(labels[name]))
		}
		if len(parts) == 0 {
			parts = []string{Value(cmp.Or(labels["alertname"], fp))}
		}
		lines = append(lines, "• "+strings.Join(parts, ", "))
	}
	if more := len(in.Fingerprints) - len(listed); more > 0 {
		lines = append(lines, T(lang, "reply.more", Args{"count": strconv.Itoa(more)}))
	}
	return lines, nil
}

// Storm is the Storm summary of an active Storm of a Route (C-12.FR-10): "⛈ Storm on {Route}: K Alert Groups, C
// urgent — open in Muster", with the link to the Route's Alert Groups.
func (r *Renderer) Storm(routePublicID, routeName, lang string, count, urgent int64) Message {
	lang = language(lang)
	return Message{Kind: KindStorm, Language: lang, Colour: ColourStorm, Buttons: []Button{},
		Lines: []string{T(lang, "storm.active", Args{"route": Value(routeName),
			"groups": N(lang, "storm.groups", count, nil), "urgent": N(lang, "storm.urgent", urgent, nil)})},
		Links: []Link{{Text: T(lang, "link.open", nil), URL: r.routeURL(routePublicID)}}}
}

// StormOver is the final state of the Storm summary: "Storm over: M Alert Groups still open".
func (r *Renderer) StormOver(routePublicID, lang string, open int64) Message {
	lang = language(lang)
	return Message{Kind: KindStorm, Language: lang, Colour: ColourStorm, Buttons: []Button{},
		Lines: []string{N(lang, "storm.over", open, nil)},
		Links: []Link{{Text: T(lang, "link.open", nil), URL: r.routeURL(routePublicID)}}}
}

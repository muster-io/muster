// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/links"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages/dbgen"
	"github.com/muster-io/muster/internal/templates"
)

// Republication is a pointer under the previous Publication, never a lifecycle event.
const Republication = "republication"

// ErrThreadDestination requires a specific authorized Destination for a Page.
var ErrThreadDestination = errors.New("multiple Page Destinations in this channel")

// ThreadEventData is private to the queue. Each collecting batch keeps one
// versioned value per sequence, even if the old fingerprint list coalesced.
type ThreadEventData struct {
	Version       int           `json:"version"`
	OrgID         int64         `json:"org_id"`
	GroupID       int64         `json:"alert_group_id"`
	Seq           int64         `json:"event_seq"`
	Event         string        `json:"event"`
	At            time.Time     `json:"at"`
	Body          string        `json:"body,omitempty"`
	Alerts        []SourceAlert `json:"alerts,omitempty"`
	Values        *threadValues `json:"values,omitempty"`
	Notice        bool          `json:"notice,omitempty"`
	LinksOnly     bool          `json:"-"`
	Page          *PageInput    `json:"page,omitempty"`
	Title         string        `json:"title,omitempty"`
	Reason        string        `json:"reason,omitempty"`
	Cause         string        `json:"cause,omitempty"`
	FromStatus    string        `json:"from_status,omitempty"`
	ReplacedLabel string        `json:"replaced_label,omitempty"`
	MissedCount   int64         `json:"missed_count,omitempty"`
	FiringCount   int64         `json:"firing_count,omitempty"`
	Owner         string        `json:"owner,omitempty"`
	OtherNumber   int64         `json:"other_number,omitempty"`
	ActorLogin    string        `json:"actor_login,omitempty"`
	ActorKind     string        `json:"actor_kind,omitempty"`
}

// Keep just the template inputs, without Route configuration, presentation
// documents, account links, actions or Mention targets.
type threadValues struct {
	Group             templates.AlertGroup `json:"group"`
	GroupLabels       map[string]string    `json:"group_labels,omitempty"`
	CommonLabels      map[string]string    `json:"common_labels,omitzero"`
	CommonAnnotations map[string]string    `json:"common_annotations,omitempty"`
}

type threadNotice struct {
	LinksOnly  bool          `json:"links_only,omitempty"`
	Values     threadValues  `json:"values"`
	Alerts     []SourceAlert `json:"alerts"`
	Superseded []int         `json:"superseded,omitempty"`
}

func (v *threadValues) apply(src *Source) {
	g := v.Group
	src.Title, src.Summary, src.Status, src.Route.Name = g.Title, g.Summary, g.Status, g.Route
	src.SeverityLevel, src.Urgent, src.StartedAt, src.ReopenCount, src.Owner = g.SeverityLevel, g.Urgent, g.StartedAt, g.ReopenCount, g.Owner
	src.KeyValues, src.CommonLabels, src.CommonAnnotations = v.GroupLabels, v.CommonLabels, v.CommonAnnotations
}

// CaptureThread is called only for a queued messenger reply in the original
// transaction. A configured notice reuses the Root's bounded template read.
// Its large part is stored by groups once, never in each recipient's row.
func (r *Renderer) CaptureThread(ctx context.Context, db DBTX, src *Source, e *ThreadEventData, markup Markup) ([]byte, error) {
	values := func() threadValues {
		return threadValues{Group: r.groupData(src), GroupLabels: src.KeyValues, CommonLabels: src.CommonLabels, CommonAnnotations: src.CommonAnnotations}
	}
	if len(e.Alerts) > 0 {
		v := values()
		e.Values = &v
	}
	switch e.Event {
	case EventAckTimeout:
		e.Title = src.Title
		p := src.presentation
		if p == nil || p.Unreadable {
			return nil, nil
		}
		ch := p.Channels[channelName(markup)]
		linksOnly := cmp.Or(p.AckTimeout, deref(ch.AckTimeoutNotice)) == ""
		if linksOnly && (e.Notice || linkBlock(ProfileRequest{Event: EventAckTimeout, Blocks: ch.Blocks, Thread: ch.Thread}.withThread().Blocks) < 0) {
			return nil, nil
		}
		input := threadNotice{Values: values(), Alerts: src.Alerts, LinksOnly: linksOnly}
		if linksOnly {
			input.Alerts = slices.Clone(src.Alerts)
			input.Values.CommonAnnotations = noticeAddresses(src.CommonAnnotations)
		}
		for i, a := range input.Alerts {
			if linksOnly {
				input.Alerts[i].Annotations = noticeAddresses(a.Annotations)
			}
			if a.superseded {
				input.Superseded = append(input.Superseded, i)
			}
		}
		e.LinksOnly = linksOnly
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, fmt.Errorf("encode Ack Timeout notice: %w", err)
		}
		e.Notice = true
		return raw, nil
	case "paged":
		e.Title = src.Route.Name
	case EventMaintenanceEnded:
		e.FiringCount = src.FiringCount
	case EventReminder, EventTakeover:
		e.Owner = src.Owner
	case EventAlertsAdded, EventAttached, EventDetached:
		if e.Event == EventAlertsAdded && e.FromStatus != ColourAcknowledged {
			return nil, nil
		}
		row, err := r.q(db).GetReplyEntry(ctx, dbgen.GetReplyEntryParams{OrgID: e.OrgID, AlertGroupID: e.GroupID, EventSeq: e.Seq})
		if err != nil {
			return nil, fmt.Errorf("read Thread event: %w", err)
		}
		e.Owner, e.ActorLogin, e.ActorKind, e.OtherNumber = row.OwnerName, row.ActorLogin, row.ActorKind, row.OtherNumber
	}
	return nil, nil
}

// Preserve only URL annotations for a built-in notice. Owner labels and
// GeneratorURL are needed by current label rules and Explore at send time.
func noticeAddresses(values map[string]string) map[string]string {
	var m map[string]string
	for _, key := range []string{"runbook_url", "dashboard_url"} {
		if address := templates.SafeURL(values[key]); address != "" {
			if m == nil {
				m = make(map[string]string)
			}
			m[key] = address
		}
	}
	return m
}

func threadRows(event string) bool {
	switch event {
	case EventAlertsAdded, EventAlertReplaced, EventReopened, EventSnoozeEnded, EventResolved:
		return true
	}
	return false
}

// ThreadSupported lists only existing replies and the republication pointer.
func ThreadSupported(event string) bool {
	switch event {
	case EventTakeover, EventUrgencyRaised, EventUnacknowledged, EventAckTimeout, EventUnclaimed, EventReminder, EventAutoUnacknowledged, EventNoticesMissed, EventMaintenanceEnded, EventAttached, EventDetached, "paged", Republication:
		return true
	}
	return threadRows(event)
}

// ThreadPresentation contains only display data. The actions remain on
// Message and preview supplies labels without signing or executing them.
type ThreadPresentation struct {
	Kind, Notice    string
	TimelineEntryID string
	Degraded        bool
	Buttons         *ButtonBlock
}

type threadInput struct {
	current  bool
	entry    dbgen.GetReplyEntryRow
	bodies   []string
	degraded bool
	mentions []string
	page     *PageInput
	count    int64
}

func (r *Renderer) threadInput(ctx context.Context, db DBTX, src *Source, in ReplyInput, profile ProfileRequest) (threadInput, error) {
	custom := deref(profile.AckTimeoutNotice) != ""
	var docs map[string]json.RawMessage
	damaged := len(in.EventData) > 0 && json.Unmarshal(in.EventData, &docs) != nil
	q := r.q(db)
	input := threadInput{mentions: in.Mentions, degraded: len(in.EventSeqs) == 0}
	var missing []int64
	events := make(map[int64]ThreadEventData, len(in.EventSeqs))
	for _, seq := range in.EventSeqs {
		raw, present := docs[strconv.FormatInt(seq, 10)]
		if !present {
			if damaged {
				input.degraded = true
				continue
			}
			missing = append(missing, seq)
			continue
		}
		var e ThreadEventData
		if json.Unmarshal(raw, &e) != nil || e.Version != 1 || e.OrgID != r.orgID || e.GroupID != src.ID || e.Seq != seq || e.Event != in.Event || e.At.IsZero() {
			input.degraded = true
			continue
		}
		if strings.TrimSpace(e.Body) != "" {
			events[seq] = e
			continue
		}
		if e.Body != "" || e.At.Before(in.DetailsSince) {
			input.degraded = true
			continue
		}
		events[seq] = e
	}
	if len(missing) > 0 && threadRows(in.Event) && in.Event != EventSnoozeEnded && len(in.Fingerprints) > 0 {
		rows, err := q.ListLegacyThreadAlerts(ctx, dbgen.ListLegacyThreadAlertsParams{OrgID: r.orgID, AlertGroupID: src.ID, Since: in.DetailsSince, Seqs: missing,
			Fingerprints: in.Fingerprints, Event: pgtype.Text{String: in.Event, Valid: true}})
		if err != nil {
			return input, fmt.Errorf("read previous Thread events: %w", err)
		}
		for _, a := range rows {
			if !a.Unchanged || a.Matches != 1 {
				input.degraded = true
				continue
			}
			e := events[a.Seq]
			e.Alerts = append(e.Alerts, SourceAlert{AlertID: a.AlertID, Episode: a.Episode, IntegrationID: a.IntegrationPublicID, Fingerprint: a.Fingerprint,
				StartsAt: a.StartsAt, Labels: jsonMap(a.Labels), Annotations: jsonMap(a.Annotations), Firing: in.Event != EventResolved, GeneratorURL: a.GeneratorUrl.String})
			events[a.Seq] = e
		}
	}
	// Never substitute the latest Alert Group's mutable values for lost data.
	src.Alerts = nil
	src.Owner, src.ResolveReason, src.Title, src.Summary = "", "", "", ""
	src.CommonLabels, src.CommonAnnotations, src.KeyValues = nil, nil, nil
	src.FiringCount = 0
	if in.Event == "paged" {
		src.Route.Name = ""
	}
	for _, seq := range in.EventSeqs {
		e, ok := events[seq]
		if e.Body != "" {
			input.bodies = append(input.bodies, Neutralize(templates.StripTokens(e.Body)))
			continue
		}
		if !ok {
			input.degraded = true
		}
		if len(in.EventSeqs) == 1 && len(missing) == 1 && in.Event != EventAckTimeout && in.Event != EventPaged {
			old, err := q.GetReplyEntry(ctx, dbgen.GetReplyEntryParams{OrgID: r.orgID, AlertGroupID: src.ID, EventSeq: seq, Since: pgtype.Timestamptz{Time: in.DetailsSince, Valid: !in.DetailsSince.IsZero()}})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return input, fmt.Errorf("read previous Thread notice: %w", err)
			}
			input.entry = old
			src.Owner, src.ResolveReason = old.OwnerName, old.Reason
		}
		if !ok {
			continue
		}
		if in.Event == EventAlertsAdded && len(e.Alerts) == 0 {
			input.degraded = true
		}
		if e.Version == 1 && seq == in.EventSeqs[0] {
			input.entry = dbgen.GetReplyEntryRow{OwnerName: e.Owner, ReplacedLabel: e.ReplacedLabel, FromStatus: e.FromStatus, Reason: e.Reason, Cause: e.Cause,
				MissedCount: e.MissedCount, OtherNumber: e.OtherNumber, ActorKind: e.ActorKind, ActorLogin: e.ActorLogin}
			src.FiringCount, src.Owner, src.ResolveReason, src.Title = e.FiringCount, e.Owner, e.Reason, e.Title
			if in.Event == EventPaged {
				if e.Page == nil || e.Page.Step <= 0 {
					input.degraded = true
				} else {
					src.Route.Name, input.page = e.Title, e.Page
				}
			}
			if e.Values != nil {
				e.Values.apply(src)
			}
		}
		// A custom notice and built-in Links share one entry. A newly
		// configured template cannot run on the compact representation.
		if in.Event == EventAckTimeout && (custom || linkBlock(profile.Blocks) >= 0) {
			if !e.Notice {
				input.degraded = true
				continue
			}
			raw, err := q.GetThreadNotice(ctx, dbgen.GetThreadNoticeParams{OrgID: r.orgID, AlertGroupID: src.ID, EventSeq: seq, At: e.At, Since: in.DetailsSince})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return input, fmt.Errorf("read Ack Timeout notice: %w", err)
			}
			var notice threadNotice
			if err != nil || json.Unmarshal(raw, &notice) != nil || notice.Values.Group.Number != src.Number || len(notice.Alerts) > ReadAlerts {
				input.degraded = true
				continue
			}
			notice.Values.apply(src)
			src.Alerts = notice.Alerts
			for _, i := range notice.Superseded {
				if i >= 0 && i < len(src.Alerts) {
					src.Alerts[i].superseded = true
				}
			}
			if custom && notice.LinksOnly {
				input.degraded = true
			}
			continue
		}
		if e.Values == nil {
			e.Values = &threadValues{Group: templates.AlertGroup{Number: src.Number, URL: r.GroupURL(src.PublicID)}}
		}
		for _, a := range e.Alerts {
			if a.AlertID <= 0 || a.Episode <= 0 || a.IntegrationID == "" || a.Fingerprint == "" || a.Labels == nil {
				input.degraded = true
				continue
			}
			a.threadValues = e.Values
			src.Alerts = append(src.Alerts, a)
		}
	}
	src.TotalAlerts = int64(len(src.Alerts))
	return input, nil
}

// StructureThread adds a semantic notice to the existing neutral reply.
// Page by Mention retains its separate Lead and republication its own link.
func StructureThread(m *Message, event string) {
	notice := ProfileBlock{ID: "thread_event", Kind: "thread_event", Source: event, Text: strings.Join(m.Lines, "\n")}
	if m.Body != nil {
		notice.Text = m.Body.Text
		notice.Format = string(m.Body.Markup)
	}
	for _, link := range m.Links {
		notice.Links = append(notice.Links, ProfileLink{Kind: "group", Name: link.Text, Href: link.URL})
	}
	if len(m.Buttons) > 0 {
		notice.Buttons = &ButtonBlock{}
		for _, b := range m.Buttons {
			notice.Buttons.Items = append(notice.Buttons.Items, ProfileButton{Command: b.Command, Argument: b.Argument, Label: b.Label})
		}
	}
	m.Blocks = append([]ProfileBlock{notice}, m.Blocks...)
}

func (input threadInput) lines(src *Source, event, groupURL string) []string {
	lang, e := src.Route.Language, input.entry
	lines := slices.Clone(input.bodies)
	if len(lines) > 0 && len(src.Alerts) == 0 && !input.degraded {
		return lines
	}
	// A missing Timeline entry is not evidence of a particular cause,
	// Owner or count. Never infer those from the group's current state.
	var generic string
	switch {
	case event == EventUnacknowledged && e.Reason == "":
		generic = "reply.unacknowledgedUnknown"
	case event == EventNoticesMissed && e.MissedCount == 0:
		generic = "reply.missedUnknown"
	case event == EventMaintenanceEnded && input.degraded:
		generic = "reply.maintenanceUnknown"
	case event == EventReminder && e.OwnerName == "" && src.Owner == "":
		generic = "reply.reminderUnknown"
	case event == EventTakeover && src.Owner == "":
		generic = "reply.takeoverUnknown"
	case event == EventResolved && src.ResolveReason == "":
		generic = "reply.resolvedUnknown"
	case event == EventPaged && (input.degraded || src.Route.Name == ""):
		generic = "reply.pageUnknown"
	}
	if generic != "" {
		return append(lines, T(lang, generic, nil))
	}
	var text string
	switch event {
	case EventAlertsAdded:
		if slices.Contains(input.mentions, mentions.Owner) && e.FromStatus == ColourAcknowledged && e.OwnerName != "" {
			lines = append(lines, T(lang, "reply.newAlertsRemoveAck", Args{"owner": Value(e.OwnerName)}))
		}
		text = T(lang, "reply.alertsUnknown", nil)
		if input.count > 0 && !input.degraded {
			text = T(lang, "reply.alertsAdded", Args{"count": strconv.FormatInt(input.count, 10)})
		}
	case EventAlertReplaced:
		text = T(lang, "reply.replacedUnknown", nil)
		if e.ReplacedLabel != "" {
			text = T(lang, "reply.replaced", Args{"label": Value(e.ReplacedLabel)})
		}
	case EventUnacknowledged:
		key := "reply.ownerDisabled"
		if e.Reason == "owner_deleted" {
			key = "reply.ownerDeleted"
		}
		text = T(lang, key, nil)
	case EventNoticesMissed:
		text = N(lang, "reply.noticesMissed", max(e.MissedCount, 1), nil)
	case EventMaintenanceEnded:
		key := "reply.maintenanceReleased"
		if slices.Contains(windowCauses, e.Cause) {
			key = "reply.maintenanceEnded"
		}
		text = N(lang, key, src.FiringCount, nil)
	case EventReminder:
		text = T(lang, "reply.reminder", Args{"user": Value(cmp.Or(e.OwnerName, src.Owner))})
	case EventAttached, EventDetached:
		text = attachReply(lang, event, e)
	case Republication:
		text = T(lang, "reply.pointer", Args{"link": groupURL})
	case "paged":
		text = T(lang, "page.chainOfRoute", Args{"route": Value(src.Route.Name)})
	default:
		text = replyText(src, lang, event)
	}
	return append(lines, text)
}

func (r *Renderer) previewThread(ctx context.Context, db DBTX, src *Source, in ProfileRequest, set settings, res ProfilePreview) (ProfilePreview, error) {
	in = in.withThread()
	var input threadInput
	if in.TimelineEntryID != "" {
		row, err := r.q(db).GetThreadPreview(ctx, dbgen.GetThreadPreviewParams{OrgID: r.orgID, AlertGroupID: src.ID, Event: in.Event, TimelineEntryID: in.TimelineEntryID, Destination: in.DestinationID, Channel: channelName(in.Format)})
		if errors.Is(err, pgx.ErrNoRows) {
			return res, ErrNotFound
		}
		if err != nil {
			return res, fmt.Errorf("read Thread sample: %w", err)
		}
		if in.Event == EventPaged && row.Matches > 1 && in.DestinationID == "" {
			return res, ErrThreadDestination
		}
		input, err = r.threadInput(ctx, db, src, ReplyInput{Event: in.Event, EventSeqs: []int64{row.Seq}, EventData: row.EventData,
			DetailsSince: r.business.Now().UTC().Add(-time.Duration(row.RetentionAlertDetailsDays) * 24 * time.Hour), Mentions: row.Mentions, Fingerprints: row.Fingerprints}, in)
		if err != nil {
			return res, err
		}
	} else if in.Event == EventAckTimeout || threadRows(in.Event) {
		input.current = src.ID != 0
		if src.ID != 0 && in.Simulation == nil && (in.Event == EventAckTimeout || linkBlock(in.Blocks) >= 0) {
			if err := r.readRenderAlerts(ctx, db, src, true); err != nil {
				return res, err
			}
		} else if src.ID == 0 && in.Event == EventAckTimeout {
			legacySnapshotOrder(src)
			src.Alerts = src.Alerts[:min(len(src.Alerts), ReadAlerts)]
		}
	}
	src.Route.Language = language(cmp.Or(in.Language, src.Route.Language))
	m := Message{Language: src.Route.Language, TimeZone: src.TimeZone, Colour: src.Status}
	if len(set.styles) != 0 {
		if err := json.Unmarshal(set.styles, &m.StatusStyles); err != nil {
			return res, fmt.Errorf("read Thread styles: %w", err)
		}
	}
	return r.renderThread(ctx, db, res, src, in, input, set, m, true)
}

func (r *Renderer) queuedThread(ctx context.Context, db DBTX, src *Source, queued ReplyInput) (Message, error) {
	p := src.presentation
	ch := p.Channels[channelName(queued.Markup)]
	thread := ch.Thread
	if p.Line != "" {
		thread = maps.Clone(thread)
		if thread == nil {
			thread = map[string]any{}
		}
		thread["template"], thread["format"] = p.Line, "d"
	}
	custom := cmp.Or(p.AckTimeout, deref(ch.AckTimeoutNotice))
	in := ProfileRequest{prepare: !p.Legacy, BridgeLimit: bridgeMaximum, Event: queued.Event, Blocks: ch.Blocks, Thread: thread, AckTimeoutNotice: &custom, PreviewRequest: PreviewRequest{Format: queued.Markup}}
	in = in.withThread()
	input, err := r.threadInput(ctx, db, src, queued, in)
	if err != nil {
		return Message{}, err
	}
	if p.Unreadable {
		input.degraded = true
		src.Alerts = nil
		in.Blocks = nil
	}
	if p.Unreadable || (queued.Event == EventAckTimeout && !input.degraded && len(input.bodies) == 0 && custom != "") || threadRows(in.Event) && len(src.Alerts) != 0 && profileString(thread["template"]) != "" {
		in.attempt, err = r.BeginProfileAttempt(ctx, db, src)
		if err != nil {
			return Message{}, err
		}
		if p.Unreadable {
			in.attempt.record(templatePart{channelName(in.Format), "", "profile"}, "profile", true)
		}
	}
	src.Route.Language = language(src.Route.Language)
	m := Message{Language: src.Route.Language, TimeZone: src.TimeZone, Colour: src.Status, StatusStyles: &p.Styles}
	if queued.Event == EventPaged {
		// The worker resolves targets now. It cannot replace a prepared
		// body or recover lost text from current people and schedules.
		if input.page != nil {
			input.page.Mentioned = queued.Page != nil && queued.Page.Mentioned
		} else if queued.Page != nil {
			m.Lead = queued.Page.lead(m.Language)
		}
	}
	result, err := r.renderThread(ctx, db, ProfilePreview{}, src, in, input, settings{exclusions: p.Exclusions}, m, false)
	if err != nil {
		return Message{}, err
	}
	if in.attempt != nil {
		if err := r.QueueProfileAttempt(ctx, db, in.attempt); err != nil {
			return Message{}, err
		}
	}
	return result.Message, nil
}

// renderThread is shared by delivery and the read-only draft. Use the
// event's in-memory sample for both display order and Link rule ownership.
func (r *Renderer) renderThread(ctx context.Context, db DBTX, res ProfilePreview, src *Source, in ProfileRequest, input threadInput, set settings, m Message, preview bool) (ProfilePreview, error) {
	event := in.Event
	kind := &ThreadPresentation{Kind: event, TimelineEntryID: in.TimelineEntryID, Degraded: input.degraded}
	res.ThreadEvent = kind
	m.Kind, m.Buttons = KindReply, []Button{}
	notice := event == EventAckTimeout && len(input.bodies) == 0
	current := input.current
	rows := threadRows(event) && (current || len(src.Alerts) > 0) && len(in.Blocks) > 0
	var data profileData
	if notice || rows {
		if rows {
			in.Event = EventAlertsAdded
		}
		if notice && input.degraded {
			in.AckTimeoutNotice = nil
		}
		sample := *src
		if !current {
			sample.ID = 0
			for i := range sample.Alerts {
				sample.Alerts[i].sampleIndex = i + 1
			}
		}
		var err error
		if rows {
			data, err = r.loadProfileData(ctx, r.q(db), &sample, in.Blocks, set.exclusions)
			if err != nil {
				return res, err
			}
			input.count = data.firing + data.resolved
			// A limit of one can also yield a single displayed row. In
			// that case the batch still supplies the comparison set.
			if event == EventAlertsAdded && input.count == 1 && len(data.rows) == 1 {
				if v := data.rows[0].threadValues; v != nil {
					data.addedCommon = v.CommonLabels
				}
			}
		}
		if !input.degraded || rows {
			in.links, err = r.threadLinks(ctx, db, profileLabels{src: &sample, data: data, exclusions: set.exclusions}, in, preview)
			if err != nil {
				return res, err
			}
		}
		if rows {
			res = r.renderProfile(res, &sample, in, data, set, m)
			m.Blocks = res.Message.Blocks
		}
	}
	if !rows {
		for _, b := range in.Blocks {
			res.Sections = append(res.Sections, ProfileSection{ID: b.ID, Status: "hidden"})
		}
	}
	if notice {
		section := r.profileNotice(src, in, "thread_event")
		linkIndex := linkBlock(in.Blocks)
		if len(res.Sections) > 0 {
			slot := 0
			if linkIndex == 0 && len(res.Sections) > 1 {
				slot = 1
			}
			section.ID = res.Sections[slot].ID
			res.Sections[slot] = section
		}
		m.Body = &Body{Text: section.Output, Markup: in.Format}
		m.Links = []Link{{Text: T(m.Language, "link.open", nil), URL: r.GroupURL(src.PublicID)}}
		if in.links != nil {
			shared := in.threadCaptions(set.exclusions)
			more := linksOf(shared, m.Language)
			m.Links = append(m.Links, more...)
			if linkIndex >= 0 {
				part := &res.Sections[linkIndex]
				part.Links = &ProfileLinkBlock{Placement: "shared"}
				part.Block = ProfileBlock{ID: part.ID, Kind: "links"}
				for j, l := range shared {
					item := ProfileLink{Kind: l.Kind, Name: more[j].Text, Href: l.URL}
					part.Block.Links = append(part.Block.Links, item)
					part.Links.Items = append(part.Links.Items, ProfileLinkTarget{ProfileLink: item, RuleID: l.Rule, BlockID: part.ID})
				}
				part.rendered(namedProfileLinks(part.Block.Links, in.Format))
				if in.links.Failed {
					part.Diagnostic = "link_rule_failed"
				}
			}
		}
		res.Output = section.Output
	} else {
		if event == EventAlertsAdded && res.Output == "" {
			// A hidden or unavailable list should not leave a dangling count.
			input.count = 0
		}
		if event == EventPaged && input.page != nil {
			p := *input.page
			p.Mentioned = p.Mentioned && !preview
			m = PageMessage(m.Language, src.Route.Name, m.TimeZone, m.Colour, p)
		} else {
			m.Lines = input.lines(src, event, r.GroupURL(src.PublicID))
		}
		if event == EventReminder {
			if preview {
				for _, command := range []string{buttons.CommandStillOnIt, buttons.CommandUnacknowledge} {
					m.Buttons = append(m.Buttons, Button{Command: command, Label: buttonLabel(m.Language, buttons.Button{Command: command}, nil)})
				}
			} else {
				m.Buttons = r.reminderButtons(src.PublicID, m.Language)
			}
		}
	}
	StructureThread(&m, event)
	if notice && len(m.Links) > 1 {
		// The first link always opens the Alert Group. Keep the original
		// kind for each rule, Source, Runbook and Dashboard after it.
		if i := linkBlock(in.Blocks); i >= 0 {
			copy(m.Blocks[0].Links[1:], res.Sections[i].Block.Links)
		}
	}
	kind.Notice, kind.Buttons = m.Blocks[0].Text, m.Blocks[0].Buttons
	if !notice {
		text := Escaper(in.Format)(kind.Notice)
		if res.Output != "" {
			text += "\n" + res.Output
			m.Lines = nil
			m.Body = &Body{Text: text, Markup: in.Format}
		}
		res.Output = text
	}
	res.Message = m
	res.fitProfile(src, in, data, set, m, &input)
	return res, nil
}

// A collected reply uses a single rule selection, but every event has its
// own group matchers and Alert owners. Combine only the resulting candidates.
// Candidate indices address the concatenated owner list before display sorting.
func (r *Renderer) threadLinks(ctx context.Context, db DBTX, labels profileLabels, in ProfileRequest, preview bool) (*profileLinks, error) {
	alerts := labels.src.Alerts
	if linkBlock(in.Blocks) < 0 || len(alerts) == 0 || alerts[0].threadValues == nil {
		return r.readBatchLinks(ctx, db, labels, in, preview, nil)
	}
	var batch links.Batch
	var set *profileLinks
	for len(alerts) > 0 {
		values := alerts[0].threadValues
		n := 1
		for n < len(alerts) && alerts[n].threadValues == values {
			n++
		}
		src := *labels.src
		values.apply(&src)
		src.Alerts, alerts = alerts[:n], alerts[n:]
		part := labels
		part.src = &src
		if set == nil && len(alerts) == 0 {
			return r.readBatchLinks(ctx, db, part, in, preview, nil)
		}
		part.data.rows = slices.DeleteFunc(slices.Clone(labels.data.rows), func(a SourceAlert) bool { return a.threadValues != values })
		rules, err := r.readBatchLinks(ctx, db, part, in, preview, &batch)
		if err != nil {
			return nil, err
		}
		if set == nil {
			set = rules
			continue
		}
		for _, l := range rules.Links {
			if l.Index >= 0 {
				l.Index += len(set.owners)
			}
			set.Links = append(set.Links, l)
		}
		set.owners = append(set.owners, rules.owners...)
		set.Failed = set.Failed || rules.Failed
	}
	return set, nil
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/links"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages/dbgen"
)

const threadEntry = "TE0000000000AB"

func threadFixture(t *testing.T, g *Source, ch messageprofiles.Channel) (*Renderer, *fakeQueries) {
	t.Helper()
	f := &fakeQueries{group: g}
	r := withFake(t, f)
	g.presentation = &Presentation{Channels: map[string]messageprofiles.Channel{"telegram": ch}, Language: g.Route.Language, InstanceLabels: g.InstanceLabels,
		Exclusions: []string{"secret*"}, TimeZone: g.TimeZone}
	r.SetPinnedPresentations(func(context.Context, DBTX, int64) (*Presentation, error) { return g.presentation, nil })
	return r, f
}

func captured(event string, seq int64, alerts ...SourceAlert) ThreadEventData {
	return ThreadEventData{Version: 1, OrgID: 1, GroupID: 9, Event: event, Seq: seq, At: t0, Alerts: alerts}
}

func queuedEvents(t *testing.T, entries ...ThreadEventData) ReplyInput {
	t.Helper()
	events := map[int64]ThreadEventData{}
	in := ReplyInput{Seq: entries[0].Seq, Event: entries[0].Event, DetailsSince: t0.Add(-time.Hour), Markup: MarkupHTML, Fingerprints: []string{"same"}}
	for _, e := range entries {
		events[e.Seq] = e
		in.EventSeqs = append(in.EventSeqs, e.Seq)
	}
	v, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	in.EventData = v
	return in
}

func TestProfileThreadCapturedEpisodes(t *testing.T) {
	g := linkSample()
	in := linkRequest(g, "label")
	style := map[string]any{"labels": []string{"pod", "secret"}, "annotations": []string{"reason"}, "order": "label", "order_label": "pod", "format": "d", "single": "all"}
	r, f := threadFixture(t, g, messageprofiles.Channel{Blocks: in.Blocks[:2], Thread: style})
	a, b := g.Alerts[0], g.Alerts[1]
	a.Labels["secret"] = "hidden"
	a.Annotations["reason"], b.Annotations["reason"] = "old-east", "old-west"
	queued := queuedEvents(t, captured(EventAlertsAdded, 8, a), captured(EventAlertsAdded, 9, b))
	g.Alerts[0].Episode++
	g.Alerts[0].Labels["pod"] = "refire"
	g.Alerts[1].Annotations["reason"] = "continued"
	f.fail = map[string]error{"ListRenderAlerts": errBoom, "ListAlertsByFingerprint": errBoom, "GetProfileAlerts": errBoom, "GetReplyEntry": errBoom}
	for range 2 {
		got, err := r.Reply(t.Context(), nil, g.ID, queued)
		if err != nil || len(got.Blocks) != 2 || got.Body == nil || !strings.Contains(got.Body.Text, "New alerts (2)") || strings.Contains(got.Body.Text, "hidden") || strings.Contains(got.Body.Text, "continued") || strings.Contains(got.Body.Text, "refire") ||
			!strings.Contains(got.Body.Text, "old-east") || !strings.Contains(got.Body.Text, "old-west") || len(got.Blocks[1].Rows) != 2 || got.Blocks[1].Rows[0].AlertID != b.AlertID || got.Blocks[1].Rows[1].Episode != a.Episode {
			t.Fatalf("replay: %+v %v %s", got, err, got.Text())
		}
	}
	in.Blocks, in.Thread, in.Event, in.TimelineEntryID = in.Blocks[:2], style, EventAlertsAdded, threadEntry
	f.thread = dbgen.GetThreadPreviewRow{Seq: 9, EventData: queued.EventData, RetentionAlertDetailsDays: 90}
	preview := mustLinkPreview(t, r, in)
	if preview.ThreadEvent == nil || preview.ThreadEvent.Degraded || preview.ThreadEvent.TimelineEntryID != threadEntry || !strings.Contains(preview.Output, "old-west") || strings.Contains(preview.Output, "old-east") || f.legacyReads != 0 || len(f.internal) != 0 {
		t.Fatalf("single preview %+v", preview)
	}
	f.fail["GetThreadPreview"] = pgx.ErrNoRows
	if _, err := r.PreviewProfile(t.Context(), in); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing sample %v", err)
	}
}

// The single added Alert belongs to a larger group. Only the captured
// pairs tell us which of its labels identified it when it joined.
func TestProfileThreadAddedIdentifier(t *testing.T) {
	for _, tc := range []struct {
		name   string
		thread map[string]any
		want   string
	}{
		{"automatic", nil, "domain: b.example.org"},
		{"instance", nil, "instance: web-1"},
		{"exclude", map[string]any{"exclude": []string{"dom*"}}, "zone: rack-3"},
		{"fallback", map[string]any{"exclude": []string{"dom*", "zone"}}, "cluster: t1"},
		{"common", nil, "cluster: t1"},
		{"empty_common_labels", map[string]any{"exclude": []string{"alertname"}}, "domain: b.example.org"},
		{"no_captured_labels", nil, "cluster: t1"},
		{"explicit", map[string]any{"labels": []string{"team"}}, "team: tg"},
		{"priority", map[string]any{"label_priority": []string{"zone"}}, "zone: rack-3"},
		{"hidden", map[string]any{"single": "hidden"}, "New alerts arrived."},
		{"limited_batch", map[string]any{"limit": 1}, "zone: rack-2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := linkSample()
			g.Route.MessageLabels = []string{"cluster", "team"}
			g.CommonLabels = map[string]string{"alertname": "CertExpiry", "cluster": "t1", "team": "tg"}
			in := linkRequest(g, "shared")
			in.Blocks = in.Blocks[:2]
			in.Blocks[1].Settings = map[string]any{"format": "a", "labels": "distinguishing", "single": "instance", "order": "identifier"}
			in.Event, in.TimelineEntryID, in.Thread = EventAlertsAdded, threadEntry, tc.thread
			r, f := threadFixture(t, g, messageprofiles.Channel{Blocks: in.Blocks, Thread: tc.thread})
			g.presentation.Labels = g.Route.MessageLabels
			f.exclusions, g.presentation.Exclusions = []string{"blocked*"}, []string{"blocked*"}
			f.fail = map[string]error{"ListRenderAlerts": errBoom, "GetProfileAlerts": errBoom, "ListAlertsByFingerprint": errBoom, "GetReplyEntry": errBoom}
			for i, zone := range []string{"rack-3", "rack-2"} {
				g.Alerts[i].Labels = map[string]string{"alertname": "CertExpiry", "team": "tg", "cluster": "t1",
					"absent": "", "blocked_key": "private", "domain": "b.example.org", "zone": zone}
			}
			count := 1
			switch tc.name {
			case "instance":
				g.Alerts[0].Labels["instance"] = "web-1"
			case "common":
				g.CommonLabels = g.Alerts[0].Labels
			case "empty_common_labels":
				g.KeyLabels, g.KeyValues = []string{"cluster"}, map[string]string{}
				g.Alerts[0].Labels = map[string]string{"alertname": "CertExpiry", "domain": "b.example.org"}
				g.Alerts[1].Labels = map[string]string{"alertname": "CertInvalid", "domain": "a.example.org"}
				g.CommonLabels = map[string]string{}
			case "limited_batch":
				// Both new Alerts have the same domain, but different zones.
				count = 2
			}
			e := captured(EventAlertsAdded, 8, g.Alerts[:count]...)
			if _, err := r.CaptureThread(t.Context(), nil, g, &e, MarkupHTML); err != nil {
				t.Fatal(err)
			}
			if tc.name == "no_captured_labels" {
				e.Values = nil
			}
			q := queuedEvents(t, e)
			f.thread = dbgen.GetThreadPreviewRow{Seq: e.Seq, EventData: q.EventData, RetentionAlertDetailsDays: 90}
			g.Alerts[0].Episode++
			g.Alerts[0].Labels["domain"] = "refired.example.org"
			g.CommonLabels = map[string]string{"domain": "b.example.org"}
			preview := mustLinkPreview(t, r, in)
			got, err := r.Reply(t.Context(), nil, g.ID, q)
			if err != nil {
				t.Fatal(err)
			}
			for _, text := range []string{preview.Output, got.ProfileBody(MarkupHTML)} {
				if !strings.Contains(text, tc.want) || strings.Contains(text, "private") || strings.Contains(text, "refired") {
					t.Fatalf("want %q in %q", tc.want, text)
				}
				if !strings.Contains(tc.want, "b.example.org") && strings.Contains(text, "b.example.org") {
					t.Fatalf("unexpected identifier in %q", text)
				}
			}
			if count == 2 {
				rows := preview.Sections[1]
				if rows.Alerts == nil || rows.Alerts.MoreFiring != 1 || rows.Block.Firing != 2 || len(rows.Block.Rows) != 1 || !strings.Contains(got.ProfileBody(MarkupHTML), "New alerts (2)") {
					t.Fatalf("limited before comparing: %+v %s", rows, got.ProfileBody(MarkupHTML))
				}
			}
		})
	}
}

func TestProfileThreadLegacyAndExpiry(t *testing.T) {
	g := linkSample()
	style := map[string]any{"labels": []string{"pod"}, "single": "all", "format": "d"}
	r, f := threadFixture(t, g, messageprofiles.Channel{Blocks: linkRequest(g, "shared").Blocks[:2], Thread: style})
	one := captured(EventAlertsAdded, 5, g.Alerts[0])
	run := func(in ReplyInput) string {
		t.Helper()
		got, err := r.Reply(t.Context(), nil, g.ID, in)
		if err != nil || len(got.Blocks) == 0 || got.Text() == "" {
			t.Fatalf("lost reply: %+v %v", got, err)
		}
		return got.Text()
	}
	in := queuedEvents(t, one)
	in.EventData = nil
	f.legacy = []dbgen.ListLegacyThreadAlertsRow{{Seq: 5, Fingerprint: "same", IntegrationPublicID: "NT0000000000AB", AlertID: 456, Episode: 4, Labels: []byte(`{"pod":"legacy-pod"}`), Matches: 2, Unchanged: true}}
	if got := run(in); got != "New alerts arrived." {
		t.Fatalf("ambiguous: %q", got)
	}
	f.legacy[0].Matches = 1
	if got := run(in); !strings.Contains(got, "legacy-pod") {
		t.Fatalf("old: %s", got)
	}
	f.legacy[0].Unchanged = false
	if got := run(in); got != "New alerts arrived." {
		t.Fatalf("changed: %q", got)
	}
	f.legacy[0].Unchanged = true
	mixed := queuedEvents(t, captured(EventAlertsAdded, 6, g.Alerts[1]))
	mixed.EventSeqs = []int64{5, 6}
	if got := run(mixed); !strings.Contains(got, "legacy-pod") || !strings.Contains(got, "pod-2") {
		t.Fatalf("mixed: %q", got)
	}
	f.fail["ListLegacyThreadAlerts"] = errBoom
	snooze := in
	snooze.Event = EventSnoozeEnded
	if got := run(snooze); got != "Snooze ended while alerts still fire." {
		t.Fatalf("old Snooze attributed to a surviving Alert: %q", got)
	}
	old := one
	old.Body = "rendered text"
	if got := run(queuedEvents(t, old)); got != "rendered text" {
		t.Fatalf("body: %q", got)
	}
	in.EventData = []byte("invalid")
	if got := run(in); got != "New alerts arrived." {
		t.Fatalf("damaged batch: %q", got)
	}
	if got := run(queuedEvents(t, old, captured(EventAlertsAdded, 6, g.Alerts[1]))); !strings.Contains(got, "rendered text") || !strings.Contains(got, "pod-2") {
		t.Fatalf("mixed body: %q", got)
	}
	for _, mutate := range []func(*ThreadEventData){
		func(e *ThreadEventData) { e.Version++ }, func(e *ThreadEventData) { e.At = t0.Add(-2 * time.Hour) },
		func(e *ThreadEventData) { e.OrgID++ }, func(e *ThreadEventData) { e.GroupID++ },
		func(e *ThreadEventData) { e.Alerts = nil },
	} {
		bad := one
		mutate(&bad)
		if got := run(queuedEvents(t, bad)); got != "New alerts arrived." {
			t.Fatalf("unsafe fallback: %q", got)
		}
	}
}

func TestProfileThreadDuringBackfill(t *testing.T) {
	g := linkSample()
	r, _ := threadFixture(t, g, messageprofiles.Channel{})
	g.presentation = nil
	in := ReplyInput{Event: EventSnoozeEnded, Seq: 11, EventSeqs: []int64{11}, DetailsSince: t0, Markup: MarkupHTML}
	m, err := r.Reply(t.Context(), nil, g.ID, in)
	if err != nil || m.HasProfile() || len(m.Blocks) != 0 || len(m.Lines) != 1 || m.Lines[0] != T("en", "reply.snoozeEnded", nil) {
		t.Fatalf("backfill changed an old Thread reply: %+v %v", m, err)
	}
	in.Page = &PageInput{}
	m, err = r.Reply(t.Context(), nil, g.ID, in)
	want, pageErr := r.Page(t.Context(), nil, g.ID, *in.Page)
	if err != nil || pageErr != nil || m.HasProfile() || m.Text() != want.Text() {
		t.Fatalf("backfill changed a Page: %q %v %v", m.Text(), err, pageErr)
	}
}

func TestProfileThreadMissingPresentation(t *testing.T) {
	for _, lang := range []string{"en", "ru"} {
		g := linkSample()
		g.Route.Language = lang
		r, f := threadFixture(t, g, messageprofiles.Channel{})
		g.presentation = nil
		f.fail = map[string]error{"ListAlertsByFingerprint": errBoom, "ListRenderAlerts": errBoom}
		e := captured(EventAlertsAdded, 5, g.Alerts[0])
		check := func(in ReplyInput, want string) {
			t.Helper()
			m, err := r.Reply(t.Context(), nil, g.ID, in)
			if err != nil || len(m.Blocks) != 1 || m.Blocks[0].Text != want || (len(m.Buttons) != 0) != (in.Event == EventReminder) {
				t.Fatalf("lost safe reply for %s: %q want %q, err %v", in.Event, m.Text(), want, err)
			}
		}
		check(queuedEvents(t, e), T(lang, "reply.alertsUnknown", nil))
		e.Body = "prepared"
		check(queuedEvents(t, e), e.Body)
		for event, key := range map[string]string{EventAlertsAdded: "alerts", EventUnacknowledged: "unacknowledged", EventMaintenanceEnded: "maintenance", EventNoticesMissed: "missed", EventReminder: "reminder", EventTakeover: "takeover", EventResolved: "resolved", "paged": "page"} {
			old := captured(event, 6)
			old.At = t0.Add(-2 * time.Hour)
			old.Owner, old.Title, old.Reason, old.MissedCount = "past", "before", "owner_deleted", 35
			in := queuedEvents(t, old)
			check(in, T(lang, "reply."+key+"Unknown", nil))
			in.EventSeqs = nil
			check(in, T(lang, "reply."+key+"Unknown", nil))
		}
	}
}

func TestProfileThreadLinks(t *testing.T) {
	g := linkSample()
	f := &fakeQueries{group: g}
	r, store := linkRenderer(t, f)
	in := linkRequest(g, "shared")
	in.Event, in.TimelineEntryID = EventAlertsAdded, threadEntry
	in.Blocks[2].Settings["rules"] = []string{firstRule}
	in.Thread = map[string]any{"labels": []string{"pod"}, "format": "d", "order": "label", "order_label": "pod", "limit": 1}
	f.thread = dbgen.GetThreadPreviewRow{Seq: 3, EventData: queuedEvents(t, captured(in.Event, 3, g.Alerts...)).EventData, RetentionAlertDetailsDays: 90}
	for _, placement := range []string{"shared", "beside_alert", "label"} {
		in.Thread["placement"] = placement
		out := mustLinkPreview(t, r, in)
		if links := out.Sections[2].Links; links == nil || links.Placement != placement || len(links.Items) == 0 || strings.Contains(out.Output, "https://graph/") ||
			!strings.Contains(out.Output, "https://logs/west") || placement != "shared" && strings.Contains(out.Output, "https://logs/east") {
			t.Fatalf("%s: %+v %s", placement, links, out.Output)
		}
	}
	reads := store.reads
	in.Thread["links_enabled"] = false
	if out := mustLinkPreview(t, r, in); out.Sections[2].Links != nil || store.reads != reads || strings.Contains(out.Output, "https://logs/") {
		t.Fatalf("disabled: %+v", out)
	}
}

func TestProfileThreadNotices(t *testing.T) {
	for _, lang := range []string{"en", "ru"} {
		g := source("firing", 1)
		g.Route.Language = lang
		r, f := threadFixture(t, g, messageprofiles.Channel{})
		f.entry = dbgen.GetReplyEntryRow{ActorKind: "user", ActorLogin: "zoe", OtherNumber: 29}
		for _, event := range []string{EventAlertsAdded, EventAlertReplaced, EventReopened, EventTakeover, EventSnoozeEnded, EventUrgencyRaised, EventResolved, EventUnacknowledged,
			EventAckTimeout, EventUnclaimed, EventReminder, EventAutoUnacknowledged, EventNoticesMissed, EventMaintenanceEnded, EventAttached, EventDetached} {
			g.Owner = "original"
			e := captured(event, 6)
			e.MissedCount, e.FromStatus, e.Reason, e.ReplacedLabel, e.Cause = 3, ColourAcknowledged, "gone", "pod", "window_closed"
			f.entry.OwnerName, g.FiringCount = "original", 3
			if payload, err := r.CaptureThread(t.Context(), nil, g, &e, MarkupHTML); err != nil || payload != nil {
				t.Fatalf("unexpected notice %s: %v", event, err)
			}
			g.Owner, g.FiringCount = "later", 44
			queued := queuedEvents(t, e)
			queued.Mentions = []string{mentions.Owner}
			got, err := r.Reply(t.Context(), nil, g.ID, queued)
			if err != nil || got.Text() == "" || len(got.Blocks) != 1 || got.Blocks[0].Kind != "thread_event" || got.Blocks[0].Source != event || got.Heading != nil || strings.Contains(got.Text(), "later") || strings.Contains(got.Text(), "44") {
				t.Fatalf("%s %s: %+v err %v", lang, event, got, err)
			}
			if event == EventReminder {
				if len(got.Buttons) != 2 || got.Buttons[0].Command != buttons.CommandStillOnIt || got.Buttons[1].Command != buttons.CommandUnacknowledge || got.Buttons[0].ActionID == "" || !strings.Contains(got.Text(), "original") {
					t.Fatalf("Reminder %+v", got)
				}
			} else if len(got.Buttons) != 0 {
				t.Fatalf("buttons on %s", event)
			}
			if (event == EventAttached || event == EventDetached) && (!strings.Contains(got.Text(), "#29") || !strings.Contains(got.Text(), "zoe")) {
				t.Fatalf("relationship %s", got.Text())
			}
			f.thread = dbgen.GetThreadPreviewRow{Seq: 6, EventData: queued.EventData, Mentions: queued.Mentions, RetentionAlertDetailsDays: 1}
			sample := mustLinkPreview(t, r, ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML}, Event: event, TimelineEntryID: threadEntry})
			if sample.ThreadEvent == nil || sample.ThreadEvent.Notice != got.Blocks[0].Text || (sample.ThreadEvent.Buttons != nil) != (event == EventReminder) {
				t.Fatalf("preview %s: %+v", event, sample)
			}
			for _, b := range sample.Message.Buttons {
				if b.KeyID != "" || b.ActionID != "" {
					t.Fatal("signed a preview")
				}
			}
		}
		for _, event := range []string{"paged", Republication} {
			got := mustLinkPreview(t, r, ProfileRequest{PreviewRequest: PreviewRequest{Language: lang, Format: MarkupHTML}, Event: event})
			if got.Output == "" || got.Message.Heading != nil || len(got.Message.Blocks) != 1 || got.Message.Blocks[0].Source != event || len(got.Message.Buttons) != 0 {
				t.Fatalf("%s: %+v", event, got)
			}
		}
	}
}

func TestProfileThreadNoticeInput(t *testing.T) {
	g := linkSample()
	const notice = "notice {{ (index .Alerts 1).Labels.pod }} {{ .AlertGroup.Title }}"
	r, f := threadFixture(t, g, messageprofiles.Channel{})
	e := captured(EventAckTimeout, 7)
	if raw, err := r.CaptureThread(t.Context(), nil, g, &e, MarkupHTML); err != nil || raw != nil || e.Notice {
		t.Fatalf("extra read %s, %v", raw, err)
	}
	g.presentation.AckTimeout = notice
	raw, err := r.CaptureThread(t.Context(), nil, g, &e, MarkupHTML)
	if err != nil || !e.Notice || len(raw) == 0 {
		t.Fatalf("notice %s, %v", raw, err)
	}
	f.notice = raw
	g.Title, g.Alerts[1].Labels["pod"] = "later", "refire"
	f.fail["ListRenderAlerts"] = errBoom
	f.thread = dbgen.GetThreadPreviewRow{Seq: e.Seq, EventData: queuedEvents(t, e).EventData, RetentionAlertDetailsDays: 90}
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML}, Event: e.Event, TimelineEntryID: threadEntry, AckTimeoutNotice: new(notice)}
	if got := mustLinkPreview(t, r, in); got.Output != "notice pod-2 PodDown" || f.noticeReads != 1 || got.ThreadEvent.Degraded {
		t.Fatalf("notice preview %+v", got)
	}
	in.AckTimeoutNotice = nil
	if got := mustLinkPreview(t, r, in); strings.Contains(got.Output, "later") || f.noticeReads != 1 {
		t.Fatalf("unexpected heavy read %+v", got)
	}
	in.AckTimeoutNotice = new(notice)
	f.fail["GetThreadNotice"] = pgx.ErrNoRows
	if got := mustLinkPreview(t, r, in); !got.ThreadEvent.Degraded || strings.Contains(got.Output, "notice pod-2") || strings.Contains(got.Output, "refire") {
		t.Fatalf("missing notice %+v", got)
	}
	e.At = t0.Add(-91 * 24 * time.Hour)
	f.thread.EventData = queuedEvents(t, e).EventData
	if got := mustLinkPreview(t, r, in); !got.ThreadEvent.Degraded || f.noticeReads != 2 || got.Output == "" {
		t.Fatalf("expired notice %+v", got)
	}
}

func TestProfileThreadLineGroupAtEvent(t *testing.T) {
	g := linkSample()
	r := withFake(t, &fakeQueries{group: g})
	in := linkRequest(g, "shared")
	in.Blocks = in.Blocks[:2]
	in.Event = EventAlertsAdded
	in.Thread = map[string]any{"template": "{{ .AlertGroup.Title }} {{ .Labels.pod }}", "order": "label", "order_label": "pod", "format": "d"}
	first := captured(in.Event, 5, g.Alerts[0])
	second := captured(in.Event, 6, g.Alerts[1])
	for i, event := range []*ThreadEventData{&first, &second} {
		g.Title = []string{"before", "after"}[i]
		if _, err := r.CaptureThread(t.Context(), nil, g, event, MarkupHTML); err != nil {
			t.Fatal(err)
		}
	}
	g.Title = "later"
	in = in.withThread()
	data, err := r.threadInput(t.Context(), nil, g, queuedEvents(t, first, second), in)
	if err != nil {
		t.Fatal(err)
	}
	result, err := r.renderThread(t.Context(), nil, ProfilePreview{}, g, in, data, settings{}, Message{Language: "en"}, true)
	if err != nil || !strings.Contains(result.Output, "before pod-10") || !strings.Contains(result.Output, "after pod-2") ||
		strings.Index(result.Output, "before") < strings.Index(result.Output, "after") || strings.Contains(result.Output, "later") {
		t.Fatalf("group changed: %s %v", result.Output, err)
	}
}

func TestProfileThreadBuiltinAckLinksAtEvent(t *testing.T) {
	g := linkSample()
	g.Alerts = g.Alerts[:1]
	delete(g.CommonLabels, "environment")
	a := &g.Alerts[0]
	a.GeneratorURL = "https://source/old?g0.expr=up%7Bold%7D"
	a.Annotations = map[string]string{"runbook_url": "https://runbook/old", "dashboard_url": "https://dash/old", "why": "large-secret"}
	in := linkRequest(g, "shared")
	in.Blocks[2].Settings["rules"] = []string{firstRule, secondRule}
	ch := messageprofiles.Channel{Blocks: in.Blocks}
	r, f := threadFixture(t, g, ch)
	preview, store := linkRenderer(t, f)
	store.rules[0].ScopeType = links.ScopeAlertGroup
	store.rules[0].ScopeLabel.Valid = false
	store.rules[0].UrlTemplate = links.ExploreTemplate
	store.rules[1].UrlTemplate = `{{ lookup "hosts" .CommonLabels.cluster "address" }}/{{.Labels.node}}/{{.Value}}`
	store.host = "https://lookup.example.org"
	r.links = preview.links.(previewRuleService).Service
	e := captured(EventAckTimeout, 4)
	input, err := r.CaptureThread(t.Context(), nil, g, &e, MarkupHTML)
	if err != nil || !e.Notice || !e.LinksOnly || len(input) == 0 || strings.Contains(string(input), "large-secret") {
		t.Fatalf("compact Ack input: %s %v", input, err)
	}
	f.notice = input
	queued := queuedEvents(t, e)
	if strings.Contains(string(queued.EventData), "large-secret") || strings.Contains(string(queued.EventData), `"alerts"`) {
		t.Fatalf("stored Alert maps: %s", queued.EventData)
	}
	f.thread = dbgen.GetThreadPreviewRow{Seq: e.Seq, EventData: queued.EventData, RetentionAlertDetailsDays: 90}
	f.fail["ListRenderAlerts"] = errBoom
	a.GeneratorURL = "https://source/refire"
	a.Annotations["runbook_url"] = "https://runbook/refire"
	a.Annotations["dashboard_url"] = "https://dash/refire"
	a.Episode++
	a.Labels["pod"], a.Labels["node"] = "refire", "refire"
	g.CommonLabels["cluster"] = "later"
	store.host = "https://changed.example.org"
	got, err := r.Reply(t.Context(), nil, g.ID, queued)
	if err != nil || len(got.Links) != 6 || f.noticeReads != 1 {
		t.Fatalf("built-in notice %+v, %v", got, err)
	}
	in.Event, in.TimelineEntryID = e.Event, threadEntry
	sample := mustLinkPreview(t, preview, in)
	for _, m := range []Message{got, sample.Message} {
		raw, _ := json.Marshal(m.Links)
		if strings.Contains(string(raw), "refire") || !strings.Contains(string(raw), "https://changed.example.org/east/pod-10") || !strings.Contains(string(raw), "https://changed.example.org/explore?") || !strings.Contains(string(raw), "up%7Bold%7D") || strings.Count(string(raw), "/old") != 3 {
			t.Fatalf("incorrect notice URLs: %s", raw)
		}
	}
	if sample.Sections[2].Links == nil || len(sample.Sections[2].Links.Items) != 5 {
		t.Fatalf("missing notice links: %+v", sample)
	}
	in.Blocks[0], in.Blocks[2] = in.Blocks[2], in.Blocks[0]
	first := mustLinkPreview(t, preview, in)
	if first.Sections[0].Links == nil || len(first.Sections[0].Links.Items) != 5 || first.Message.Blocks[0].Links[5].Kind != links.KindSource || first.ThreadEvent.Notice != sample.ThreadEvent.Notice {
		t.Fatalf("lost links in first position: %+v", first)
	}
	// Removing a custom notice still uses its original source addresses.
	old := linkSample()
	old.presentation = g.presentation
	old.presentation.AckTimeout = "original {{len .Alerts}}"
	old.Alerts = old.Alerts[:1]
	old.Alerts[0].GeneratorURL = "https://source/before-removal"
	e = captured(EventAckTimeout, 5)
	f.notice, err = r.CaptureThread(t.Context(), nil, old, &e, MarkupHTML)
	if err != nil || !e.Notice {
		t.Fatalf("capture before removal: %v", err)
	}
	old.presentation.AckTimeout = ""
	got, err = r.Reply(t.Context(), nil, g.ID, queuedEvents(t, e))
	after, _ := json.Marshal(got.Links)
	if err != nil || !strings.Contains(string(after), "before-removal") || strings.Contains(string(after), "refire") || f.noticeReads != 4 {
		t.Fatalf("notice removal: %s %v", after, err)
	}
	queued.EventData = nil
	if got, err = r.Reply(t.Context(), nil, g.ID, queued); err != nil || len(got.Links) != 1 {
		t.Fatalf("legacy URL guessed %+v %v", got, err)
	}
}

func TestProfileThreadEventLinkIsolation(t *testing.T) {
	g := linkSample()
	in := linkRequest(g, "beside_alert")
	in.Blocks[2].Settings["rules"] = []string{firstRule}
	in.Thread = map[string]any{"format": "d", "labels": []string{"pod"}, "single": "all", "order": "label", "order_label": "pod"}
	in.Event = EventAlertsAdded
	ch := messageprofiles.Channel{Blocks: in.Blocks, Thread: in.Thread}
	r, f := threadFixture(t, g, ch)
	preview, store := linkRenderer(t, f)
	store.prodOnly = true
	r.links = preview.links.(previewRuleService).Service
	prod, dev := captured(in.Event, 10, g.Alerts[0]), captured(in.Event, 11, g.Alerts[1])
	for i, event := range []*ThreadEventData{&prod, &dev} {
		cluster := []string{"prod", "dev"}[i]
		event.Alerts[0].Labels["cluster"] = cluster
		g.CommonLabels = map[string]string{"cluster": cluster}
		if _, err := r.CaptureThread(t.Context(), nil, g, event, MarkupHTML); err != nil {
			t.Fatal(err)
		}
	}
	for _, events := range [][]ThreadEventData{{prod, dev}, {dev, prod}} {
		before := store.reads
		got, err := r.Reply(t.Context(), nil, g.ID, queuedEvents(t, events...))
		if err != nil || store.reads-before != 1 || !strings.Contains(got.Text(), "https://logs/east") || strings.Contains(got.Text(), "https://logs/west") || len(got.Blocks) != 2 || len(got.Blocks[1].Rows) != 2 || got.Blocks[1].Rows[0].AlertID != dev.Alerts[0].AlertID || len(got.Blocks[1].Rows[0].Links) != 0 || len(got.Blocks[1].Rows[1].Links) != 1 {
			t.Fatalf("mixed event contexts: %+v err %v reads %d", got, err, store.reads-before)
		}
		for _, e := range events {
			f.thread = dbgen.GetThreadPreviewRow{Seq: e.Seq, EventData: queuedEvents(t, events...).EventData, RetentionAlertDetailsDays: 10}
			in.TimelineEntryID = threadEntry
			out := mustLinkPreview(t, preview, in)
			if strings.Contains(out.Output, "https://logs/east") != (e.Seq == prod.Seq) || strings.Contains(out.Output, "https://logs/west") {
				t.Fatalf("wrong event Link: %s", out.Output)
			}
		}
	}
	// A missing older member cannot erase the sole remaining event's
	// matcher input, even though its source is not first in the batch.
	mixed := queuedEvents(t, prod)
	mixed.EventSeqs = []int64{9, prod.Seq}
	got, err := r.Reply(t.Context(), nil, g.ID, mixed)
	if err != nil || !strings.Contains(got.Text(), "https://logs/east") || strings.Contains(got.Text(), "https://logs/west") {
		t.Fatalf("lost the surviving event context: %s %v", got.Text(), err)
	}
}

func TestProfileThreadCurrentSample(t *testing.T) {
	g := source("firing", 1003)
	for i := range g.Alerts {
		a := &g.Alerts[i]
		a.AlertID, a.IntegrationID, a.Episode, a.Firing = int64(i+1), "NT0000000000AB", 1, true
	}
	// Two old rows are hidden by a refire and a later move respectively.
	g.Alerts[1001].AlertID, g.Alerts[1001].superseded, g.Alerts[1001].Firing = 1, true, false
	g.Alerts[0].Episode = 2
	g.Alerts[1002].superseded, g.Alerts[1002].Firing = true, false
	g.Alerts[1000].Labels["node"] = "oldest"
	f := &fakeQueries{group: g}
	r, _ := linkRenderer(t, f)
	in := linkRequest(g, "beside_alert")
	in.Blocks[1].Settings = map[string]any{"order": "oldest", "format": "d", "labels": []string{"pod"}, "limit": 1}
	in.Blocks[2].Settings["rules"] = []string{firstRule}
	in.Thread = in.Blocks[1].Settings
	root := mustLinkPreview(t, r, in)
	in.Event = EventAlertsAdded
	got := mustLinkPreview(t, r, in)
	for _, result := range []ProfilePreview{root, got} {
		list := result.Sections[1]
		if list.Block.Firing != 1001 || list.Block.Resolved != 0 || len(list.Block.Rows) != 1 || list.Block.Rows[0].AlertID != 1001 || list.Block.Rows[0].IntegrationID != "NT0000000000AB" || list.Alerts.MoreFiring != 1000 || !strings.Contains(result.Output, "https://logs/oldest") {
			t.Fatalf("limited or stale preview: %+v %s", list, result.Output)
		}
	}
	if !strings.Contains(got.Output, "New alerts (1001)") {
		t.Fatalf("wrong notice: %s", got.Output)
	}
}

func TestProfileThreadPageSample(t *testing.T) {
	for _, lang := range []string{"en", "ru"} {
		g := linkSample()
		g.Route.Language = lang
		r, f := threadFixture(t, g, messageprofiles.Channel{})
		e := captured(EventPaged, 11)
		e.Title = "original route"
		e.Page = &PageInput{Source: PageSourceTeam, ChainTeam: "infra", OnCallTeam: "payments", Schedule: "Main", Step: 2, Importance: "important", AgainSeconds: 300, Messenger: "telegram", Unlinked: []string{"alex"}}
		queue := queuedEvents(t, e)
		queue.Page = &PageInput{Mentioned: true}
		f.thread = dbgen.GetThreadPreviewRow{Seq: e.Seq, EventData: queue.EventData, RetentionAlertDetailsDays: 1, Matches: 2}
		in := ProfileRequest{Event: e.Event, TimelineEntryID: threadEntry, PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML, Language: lang}}
		if _, err := r.PreviewProfile(t.Context(), in); !errors.Is(err, ErrThreadDestination) {
			t.Fatalf("ambiguous Page %v", err)
		}
		in.DestinationID = "DS0000000000AC"
		f.thread.Matches = 1
		preview := mustLinkPreview(t, r, in)
		got, err := r.Reply(t.Context(), nil, g.ID, queue)
		if err != nil || got.Lead == nil || preview.Message.Lead != nil || preview.ThreadEvent.Notice != got.Blocks[0].Text || got.Blocks[0].Text != strings.Join(PageMessage(lang, e.Title, g.TimeZone, g.Status, *e.Page).Lines, "\n") || !strings.Contains(preview.Output, "payments Main") || !strings.Contains(preview.Output, "infra") || !strings.Contains(preview.Output, "alex") {
			t.Fatalf("page %s %+v %+v %v", lang, preview, got, err)
		}
		e.Page.Schedule = strings.Repeat("s", ValueCap)
		queue = queuedEvents(t, e)
		queue.Page = &PageInput{Mentioned: true}
		f.thread.EventData = queue.EventData
		preview = mustLinkPreview(t, r, in)
		got, err = r.Reply(t.Context(), nil, g.ID, queue)
		if err != nil || !preview.Budget.Fits || preview.ThreadEvent.Notice != got.Blocks[0].Text || got.Lead == nil || preview.Message.Lead != nil {
			t.Fatalf("Page with a long schedule %s: %+v %v", lang, preview.Budget, err)
		}
		mustKeep(t, preview.ThreadEvent.Notice, T(lang, "page.notDelivered", Args{"login": Value("@alex"), "messenger": "Telegram"}),
			"infra", T(lang, "page.important", nil))
		e.Page.Schedule = "Main"
		for _, size := range []int{100, 600} {
			e.Page.Unlinked = nil
			for i := range size {
				e.Page.Unlinked = append(e.Page.Unlinked, "person"+strconv.Itoa(i))
			}
			queue = queuedEvents(t, e)
			queue.Page = &PageInput{Mentioned: true}
			f.thread.EventData = queue.EventData
			preview := mustLinkPreview(t, r, in)
			got, err := r.Reply(t.Context(), nil, g.ID, queue)
			text := preview.ThreadEvent.Notice
			shown := strings.Count(text, Value("@person"))
			if err != nil || !preview.Budget.Fits || got.Lead == nil || preview.Message.Lead != nil ||
				text != got.Blocks[0].Text || strings.Contains(text, "@person") || shown == 0 || (shown == size) != (size == 100) {
				t.Fatalf("Page %s %d: shown %d, %+v %.180s %v", lang, size, shown, preview.Budget, text, err)
			}
			people := make([]string, shown)
			for i, login := range e.Page.Unlinked[:shown] {
				people[i] = Value("@" + login)
			}
			names := strings.Join(people, ", ")
			if shown < size {
				names += " " + T(lang, "alerts.more", Args{"count": strconv.Itoa(size - shown)})
			}
			mustKeep(t, text, T(lang, "page.notDeliveredMany", Args{"messenger": "Telegram", "people": names}),
				T(lang, "page.leadBefore", Args{"step": "2"}), "infra")
		}
	}
}

func TestProfileThreadBudgetAckRemoval(t *testing.T) {
	for _, lang := range []string{"en", "ru"} {
		g := linkSample()
		g.Route.Language, g.Owner = lang, "new owner"
		r, f := threadFixture(t, g, messageprofiles.Channel{})
		e := captured(EventAlertsAdded, 11, g.Alerts[0])
		e.FromStatus, e.Owner = ColourAcknowledged, "Alice @all "+strings.Repeat("x", ValueCap)
		queue := queuedEvents(t, e)
		queue.Mentions = []string{mentions.Owner}
		f.thread = dbgen.GetThreadPreviewRow{Seq: e.Seq, EventData: queue.EventData, Mentions: queue.Mentions, RetentionAlertDetailsDays: 1}
		in := ProfileRequest{Event: e.Event, TimelineEntryID: threadEntry, PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML, Language: lang}}
		preview := mustLinkPreview(t, r, in)
		got, err := r.Reply(t.Context(), nil, g.ID, queue)
		text := preview.ThreadEvent.Notice
		if err != nil || !preview.Budget.Fits || text != got.Blocks[0].Text || strings.Contains(text, "new owner") ||
			strings.Contains(text, "@all") || len(preview.Diagnostics) == 0 || preview.Diagnostics[0].BlockID != "thread_event" {
			t.Fatalf("Ack removal %s: %+v %.180s %v", lang, preview.Budget, text, err)
		}
		short, _ := fitGraphemes(e.Owner, 32, 0)
		mustKeep(t, text, T(lang, "reply.newAlertsRemoveAck", Args{"owner": Value(short)}))
	}
}

// TestProfileThreadAckVisibility checks both composition paths. The Ack
// template keeps its existing bounded input even when Links hide a row.
func TestProfileThreadAckVisibility(t *testing.T) {
	for _, custom := range []string{"", "Notice {{len .Alerts}}"} {
		for _, mode := range []string{"thread", "inherited", "organization", "override", "no-list"} {
			t.Run(mode+"/"+custom, func(t *testing.T) {
				g := linkSample()
				g.Alerts[1].Firing = false
				for i, host := range []string{"live", "resolved"} {
					g.Alerts[i].Annotations = map[string]string{"runbook_url": "https://manual/" + host, "dashboard_url": "https://dashboard/" + host}
					g.Alerts[i].GeneratorURL = "https://source/" + host
				}
				in := linkRequest(g, "shared")
				in.Event, in.TimelineEntryID = EventAckTimeout, threadEntry
				in.AckTimeoutNotice = &custom
				in.Blocks[2].Settings["rules"] = []string{firstRule}
				in.Thread = map[string]any{"show_resolved": false, "exclude": []string{"po*"}}
				var exclusions []string
				switch mode {
				case "inherited":
					in.Blocks[1].Settings["show_resolved"] = false
					in.Blocks[1].Settings["exclude"] = []string{"pod"}
					in.Thread = nil
				case "organization":
					delete(in.Thread, "exclude")
					exclusions = []string{"pod"}
				case "override":
					in.Blocks[1].Settings["show_resolved"] = false
					in.Blocks[1].Settings["exclude"] = []string{"pod"}
					in.Thread = map[string]any{"show_resolved": true, "allow": []string{"pod"}}
				case "no-list":
					in.Blocks = append(in.Blocks[:1], in.Blocks[2])
				}
				ch := messageprofiles.Channel{Blocks: in.Blocks, Thread: in.Thread, AckTimeoutNotice: &custom}
				r, f := threadFixture(t, g, ch)
				f.exclusions, g.presentation.Exclusions = exclusions, exclusions
				preview, _ := linkRenderer(t, f)
				r.links = preview.links.(previewRuleService).Service
				e := captured(EventAckTimeout, 3)
				raw, err := r.CaptureThread(t.Context(), nil, g, &e, MarkupHTML)
				if err != nil || len(raw) == 0 {
					t.Fatalf("capture: %v", err)
				}
				f.notice = raw
				q := queuedEvents(t, e)
				f.thread = dbgen.GetThreadPreviewRow{Seq: e.Seq, EventData: q.EventData, RetentionAlertDetailsDays: 90}
				draft := mustLinkPreview(t, preview, in)
				var sent Message
				if custom == "" {
					sent, err = r.Reply(t.Context(), nil, g.ID, q)
				} else {
					// Supply the attempt to the delivery renderer directly so
					// the test does not need a PostgreSQL result transaction.
					src := *g
					req := in.withThread()
					req.attempt = &ProfileAttempt{src: &src, results: map[templatePart]templateResult{}}
					input, readErr := r.threadInput(t.Context(), nil, &src, q, req)
					if readErr != nil {
						t.Fatal(readErr)
					}
					result, renderErr := r.renderThread(t.Context(), nil, ProfilePreview{}, &src, req, input, settings{exclusions: exclusions}, Message{Language: "en"}, false)
					sent, err = result.Message, renderErr
				}
				if err != nil {
					t.Fatal(err)
				}
				for _, message := range []Message{draft.Message, sent} {
					body, _ := json.Marshal(message.Blocks)
					text := string(body)
					show := mode == "override"
					if !strings.Contains(text, "https://logs/east") || !strings.Contains(text, "https://manual/live") || !strings.Contains(text, "https://dashboard/live") || !strings.Contains(text, "https://source/live") ||
						strings.Contains(text, "pod-10") != show || strings.Contains(text, "pod-2") != show || strings.Contains(text, "https://logs/west") != show || strings.Contains(text, "https://manual/resolved") != show || strings.Contains(text, "https://dashboard/resolved") != show || strings.Contains(text, "https://source/resolved") ||
						custom != "" && message.Body.Text != "Notice 2" {
						t.Errorf("wrong Ack visibility: %s", body)
					}
				}
			})
		}
	}
}

func TestProfileThreadLinksWithoutEntry(t *testing.T) {
	g := linkSample()
	g.Alerts[0].GeneratorURL = "https://source/live"
	r, _ := linkRenderer(t, &fakeQueries{group: g})
	in := linkRequest(g, "beside_alert")
	in.Blocks[2].Settings["enabled"] = false
	in.Blocks[2].Settings["rules"] = []string{firstRule}
	in.Thread = map[string]any{"links_enabled": true}
	for _, event := range []string{EventAlertsAdded, EventAlertReplaced, EventReopened, EventSnoozeEnded, EventResolved} {
		in.Event = event
		got := mustLinkPreview(t, r, in)
		if !strings.Contains(got.Output, "https://source/live") || !strings.Contains(got.Output, "https://logs/east") || !strings.Contains(got.Output, "https://logs/west") {
			t.Errorf("missing %s links: %s", event, got.Output)
		}
	}
}

func TestProfileThreadPageTextPriority(t *testing.T) {
	for _, lang := range []string{"en", "ru"} {
		g := linkSample()
		g.Route.Language = lang
		r, f := threadFixture(t, g, messageprofiles.Channel{})
		for _, mode := range []string{"body", "expired", "damaged", "missing", "incomplete"} {
			e := captured(EventPaged, 11)
			e.Title = "captured route"
			e.Page = &PageInput{Source: PageSourceTeam, ChainTeam: "old team", Schedule: "old schedule", Step: 2}
			want := T(lang, "reply.pageUnknown", nil)
			switch mode {
			case "body":
				e.Body, want = "saved Page text", "saved Page text"
				e.At = t0.Add(-100 * 24 * time.Hour)
			case "expired":
				e.At = t0.Add(-100 * 24 * time.Hour)
			case "damaged":
				e.Version++
			case "incomplete":
				e.Page = nil
			}
			queue := queuedEvents(t, e)
			if mode == "missing" {
				queue.EventData = nil
			}
			f.thread = dbgen.GetThreadPreviewRow{Seq: e.Seq, EventData: queue.EventData, RetentionAlertDetailsDays: 1}
			in := ProfileRequest{Event: e.Event, TimelineEntryID: threadEntry, PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML, Language: lang}}
			draft := mustLinkPreview(t, r, in)
			if draft.ThreadEvent.Notice != want || draft.Message.Lead != nil || draft.ThreadEvent.Degraded != (mode != "body") {
				t.Errorf("%s %s preview: %+v", lang, mode, draft.ThreadEvent)
			}
			for _, mentioned := range []bool{true, false} {
				queue.Page = &PageInput{Step: 2, Mentioned: mentioned, Source: PageSourceTeam, ChainTeam: "new team", Schedule: "new schedule", Unlinked: []string{"new person"}}
				got, err := r.Reply(t.Context(), nil, g.ID, queue)
				if err != nil || len(got.Blocks) != 1 || got.Blocks[0].Text != want || got.Text() != want || (got.Lead != nil) != mentioned || got.Lead != nil && got.Lead.Before != T(lang, "page.leadBefore", Args{"step": "2"}) {
					t.Errorf("%s %s delivery: %q %+v %v", lang, mode, got.Text(), got.Lead, err)
				}
			}
		}
	}
}

func TestSimulationThreadSharesSelection(t *testing.T) {
	g := linkSample()
	f := &fakeQueries{group: g, fail: map[string]error{"ListRenderAlerts": errBoom, "GetThreadPreview": errBoom}}
	r, _ := linkRenderer(t, f)
	in := linkRequest(g, "label")
	in.Blocks[1].Settings["show_resolved"] = false
	in.Simulation = &Simulation{Event: EventAlertsAdded, ResolvedIndices: []int64{1}}
	for _, count := range []*int{nil, new(2)} {
		in.Simulation.AlertCount = count
		out := mustLinkPreview(t, r, in)
		if out.ThreadEvent != nil || out.Reply == nil || out.Reply.ThreadEvent.Kind != EventAlertsAdded ||
			out.Reply.Message.Kind != KindReply || out.Message.Kind != KindRoot || out.State.Firing != 1 ||
			!strings.Contains(out.Output, g.Title) || strings.Contains(out.Reply.Output, g.Title) {
			t.Fatalf("root %s, reply %+v", out.Output, out.Reply)
		}
		for _, result := range []ProfilePreview{out, *out.Reply} {
			if strings.Contains(result.Output, "west") || !strings.Contains(result.Output, "east") || !result.Budget.Fits {
				t.Fatalf("wrong membership or budget: %+v", result)
			}
		}
	}
	in.Simulation.AlertCount = nil
	for _, event := range []string{EventAckTimeout, EventReminder, Republication} {
		in.Simulation.Event = event
		got := mustLinkPreview(t, r, in)
		if got.Reply == nil || got.Reply.ThreadEvent.Kind != event || got.Reply.Output == "" || got.Output == "" ||
			got.Reply.ThreadEvent.TimelineEntryID != "" || len(f.internal) != 0 {
			t.Fatalf("event %s: %+v", event, got)
		}
	}
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/buttons"
	idb "github.com/muster-io/muster/internal/internalalerts/dbgen"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/links"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages/dbgen"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/templates"
)

var errBoom = errors.New("boom")

// fakeQueries keep one Alert Group, its Route, the Route's Stored Snapshots and its template error in memory, and
// record the synthetic Stored Snapshots of Internal alerts.
type fakeQueries struct {
	thread                   dbgen.GetThreadPreviewRow
	legacy                   []dbgen.ListLegacyThreadAlertsRow
	notice                   []byte
	noticeReads, legacyReads int
	group                    *Source
	profileData              *dbgen.GetProfileAlertsRow
	profileRead              dbgen.GetProfileAlertsParams
	ownerReads               []dbgen.ListProfileLinkOwnersParams
	exclusions               []string
	styles                   []byte
	// layout is what routes.message_layout of the group's Route stores, nil for Muster's default.
	layout    []byte
	snapshots [][]byte
	entry     dbgen.GetReplyEntryRow
	routeErr  string
	locked    bool
	internal  []string
	fail      map[string]error
	retention int64
	// resolvedAt is when the group was resolved, nil while it is not, and details retention.alert_details in days.
	resolvedAt *time.Time
	details    int64
	// maintenanceUntil is the end that the mark of the group's Root messages names while Maintenance windows keep it
	// back, the zero time while none does.
	maintenanceUntil time.Time
	// other is a second Route a preview may name, and otherLayout what its routes.message_layout stores.
	other       *RouteRef
	otherLayout []byte
	// defaultLayout is what routes.message_layout of the Default route stores.
	defaultLayout []byte
}

// pgText is a template column: NULL for nil.
func pgText(p *string) pgtype.Text {
	if p == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *p, Valid: true}
}

func (f *fakeQueries) err(name string) error { return f.fail[name] }

func (f *fakeQueries) GetRenderGroup(_ context.Context, arg dbgen.GetRenderGroupParams) (dbgen.GetRenderGroupRow,
	error) {
	if err := f.err("GetRenderGroup"); err != nil {
		return dbgen.GetRenderGroupRow{}, err
	}
	s := f.group
	if s == nil || arg.ID != s.ID {
		return dbgen.GetRenderGroupRow{}, pgx.ErrNoRows
	}
	js := func(m map[string]string) []byte { b, _ := json.Marshal(m); return b }
	text := func(p *string) pgtype.Text {
		if p == nil {
			return pgtype.Text{}
		}
		return pgtype.Text{String: *p, Valid: true}
	}
	row := dbgen.GetRenderGroupRow{ID: s.ID, PublicID: s.PublicID, Number: s.Number, Title: s.Title, TitleFromGroupKey: s.TitleFromGroupKey,
		Summary:     pgtype.Text{String: s.Summary, Valid: s.Summary != ""},
		Description: pgtype.Text{String: s.Description, Valid: s.Description != ""}, Status: s.Status,
		SeverityLevel: s.SeverityLevel, GroupKeyLabels: s.KeyLabels, GroupKeyValues: js(s.KeyValues),
		CommonLabels: js(s.CommonLabels), CommonAnnotations: js(s.CommonAnnotations), FiringAlertCount: s.FiringCount,
		ReopenCount: s.ReopenCount, ResolvedByKind: pgtype.Text{String: s.ResolvedByKind, Valid: s.ResolvedByKind != ""},
		ResolveReason: pgtype.Text{String: s.ResolveReason, Valid: s.ResolveReason != ""}, CreatedAt: s.StartedAt,
		RouteID: s.Route.ID, RoutePublicID: s.Route.PublicID, RouteName: s.Route.Name, Language: s.Route.Language,
		SnoozeDurationsSeconds: s.Route.SnoozeDurations, TemplateRootMessage: text(s.Route.RootMessage),
		TemplateLine: text(s.Route.Line), TemplateAckTimeoutNotice: text(s.Route.AckTimeoutNotice),
		TemplateErrorTemplate: pgtype.Text{String: f.routeErr,
			Valid: f.routeErr != ""}, TimeZone: s.TimeZone, WorkdayStart: s.WorkdayStart, WeekStart: s.WeekStart,
		OwnerName: s.Owner, RouteGroupKey: s.KeyLabels, MessageLabels: s.Route.MessageLabels, SeverityLabel: "severity",
		TeamLabel: "team", InstanceLabels: s.InstanceLabels, ChainsStopped: s.ChainsStopped,
		Unclaimed: s.Unclaimed, SnoozedByName: s.SnoozedBy, SnoozeNoEnd: s.SnoozeNoEnd, ResolvedByName: s.ResolvedBy,
		TeamNames: slices.Clone(s.Teams), HasAssignees: len(s.Assignees) > 0, MessageLayout: f.layout,
		AttachedNumbers: slices.Clone(s.AttachedNumbers), AttachedCount: s.AttachedCount,
		ResolvedWithNumber: s.ResolvedWith}
	if a := s.AttachedTo; a != nil {
		row.AttachedToPublicID, row.AttachedToNumber, row.AttachedToTitle = a.PublicID, a.Number, a.Title
	}
	row.Escalating = s.Escalating
	row.ResolveReasonText = pgtype.Text{String: s.ResolveReasonText, Valid: s.ResolveReasonText != ""}
	if at := s.AcknowledgedAt; at != nil {
		row.AcknowledgedAt = pgtype.Timestamptz{Time: *at, Valid: true}
	}
	if at := s.ResolvedAt; at != nil {
		row.ResolvedAt = pgtype.Timestamptz{Time: *at, Valid: true}
	}
	if s.SnoozeUntil != nil {
		row.SnoozeUntil = pgtype.Timestamptz{Time: *s.SnoozeUntil, Valid: true}
	}
	return row, nil
}

// ListRenderAssignees answers the Assignees of the group as they are, so that a person twice with one Team shows the
// read's deduplication.
func (f *fakeQueries) ListRenderAssignees(context.Context, dbgen.ListRenderAssigneesParams) (
	[]dbgen.ListRenderAssigneesRow, error) {
	var out []dbgen.ListRenderAssigneesRow
	for _, a := range f.group.Assignees {
		out = append(out, dbgen.ListRenderAssigneesRow{UserID: a.ID, Name: a.Name, TeamName: a.Team})
	}
	return out, f.err("ListRenderAssignees")
}

func (f *fakeQueries) GetGroupIDByPublicID(_ context.Context, arg dbgen.GetGroupIDByPublicIDParams) (
	dbgen.GetGroupIDByPublicIDRow, error) {
	if f.group == nil || arg.PublicID != f.group.PublicID {
		return dbgen.GetGroupIDByPublicIDRow{}, pgx.ErrNoRows
	}
	row := dbgen.GetGroupIDByPublicIDRow{ID: f.group.ID, RetentionAlertDetailsDays: cmp.Or(f.details, 90),
		MaintenanceUntil: f.maintenanceUntil}
	if row.MaintenanceUntil.IsZero() {
		row.MaintenanceUntil = time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if at := f.group.ResolvedAt; at != nil {
		row.ResolvedAt = pgtype.Timestamptz{Time: *at, Valid: true}
	}
	if f.resolvedAt != nil {
		row.ResolvedAt = pgtype.Timestamptz{Time: *f.resolvedAt, Valid: true}
	}
	return row, f.err("GetGroupIDByPublicID")
}

func (f *fakeQueries) ListRenderAlerts(_ context.Context, p dbgen.ListRenderAlertsParams) ([]dbgen.ListRenderAlertsRow,
	error) {
	var out []dbgen.ListRenderAlertsRow
	for _, a := range f.group.Alerts {
		labels, _ := json.Marshal(a.Labels)
		annotations, _ := json.Marshal(a.Annotations)
		row := dbgen.ListRenderAlertsRow{AlertID: a.AlertID, Episode: a.Episode, Superseded: a.superseded, Fingerprint: a.Fingerprint, Labels: labels, Annotations: annotations,
			StartsAt: a.StartsAt, State: "resolved", Total: int64(len(f.group.Alerts)),
			GeneratorUrl: pgtype.Text{String: a.GeneratorURL, Valid: true}}
		if a.Firing {
			row.State = "firing"
		} else {
			row.EndedAt = pgtype.Timestamptz{Time: a.StartsAt.Add(time.Minute), Valid: true}
		}
		out = append(out, row)
	}
	return out[:min(len(out), int(p.Lim))], f.err("ListRenderAlerts")
}

// The fake group keeps ListRenderAlerts order, including the tail.
func (f *fakeQueries) ListProfileLinkOwners(_ context.Context, p dbgen.ListProfileLinkOwnersParams) ([]dbgen.ListProfileLinkOwnersRow, error) {
	f.ownerReads = append(f.ownerReads, p)
	var pairs []ownerPair
	if err := json.Unmarshal(p.Pairs, &pairs); err != nil {
		return nil, err
	}
	var out []dbgen.ListProfileLinkOwnersRow
	for _, a := range f.group.Alerts {
		a.Firing = fakePreviewFiring(a, p.PreviewResolvedFrom, p.PreviewResolvedIds)
		if a.superseded || !a.Firing && !p.ShowResolved {
			continue
		}
		row := dbgen.ListProfileLinkOwnersRow{AlertID: a.AlertID, Episode: a.Episode}
		pairs = slices.DeleteFunc(pairs, func(pair ownerPair) bool {
			if a.Labels[pair.Key] != pair.Value {
				return false
			}
			row.Keys = append(row.Keys, pair.Key)
			return true
		})
		if len(row.Keys) > 0 {
			row.Labels, _ = json.Marshal(a.Labels)
			out = append(out, row)
		}
	}
	return out, f.err("ListProfileLinkOwners")
}

func (f *fakeQueries) GetProfileAlerts(_ context.Context, p dbgen.GetProfileAlertsParams) (dbgen.GetProfileAlertsRow, error) {
	f.profileRead = p
	if f.profileData != nil {
		return *f.profileData, f.err("GetProfileAlerts")
	}
	eligible := slices.DeleteFunc(slices.Clone(f.group.Alerts), func(a SourceAlert) bool { return a.superseded })
	for i, a := range eligible {
		eligible[i].Firing = fakePreviewFiring(a, p.PreviewResolvedFrom, p.PreviewResolvedIds)
	}
	data := sampleProfileData(eligible, p)
	var pairs []profileAggregate
	for _, values := range []map[string]profileAggregate{data.labels, data.annotations} {
		for _, aggregate := range values {
			pairs = append(pairs, aggregate)
		}
	}
	out := dbgen.GetProfileAlertsRow{Firing: data.firing, Resolved: data.resolved, Total: data.total}
	out.Pairs, _ = json.Marshal(pairs)
	out.Alerts, _ = json.Marshal(data.rows)
	return out, f.err("GetProfileAlerts")
}

func (f *fakeQueries) ListAlertsByFingerprint(_ context.Context, arg dbgen.ListAlertsByFingerprintParams) (
	[]dbgen.ListAlertsByFingerprintRow, error) {
	var out []dbgen.ListAlertsByFingerprintRow
	for _, a := range f.group.Alerts {
		for _, fp := range arg.Fingerprints {
			if fp == a.Fingerprint {
				labels, _ := json.Marshal(a.Labels)
				out = append(out, dbgen.ListAlertsByFingerprintRow{Fingerprint: fp, Labels: labels})
			}
		}
	}
	return out, f.err("ListAlertsByFingerprint")
}

func (f *fakeQueries) GetThreadPreview(context.Context, dbgen.GetThreadPreviewParams) (dbgen.GetThreadPreviewRow, error) {
	return f.thread, f.err("GetThreadPreview")
}
func (f *fakeQueries) GetThreadNotice(context.Context, dbgen.GetThreadNoticeParams) ([]byte, error) {
	f.noticeReads++
	return f.notice, f.err("GetThreadNotice")
}
func (f *fakeQueries) ListLegacyThreadAlerts(context.Context, dbgen.ListLegacyThreadAlertsParams) ([]dbgen.ListLegacyThreadAlertsRow, error) {
	f.legacyReads++
	return f.legacy, f.err("ListLegacyThreadAlerts")
}
func (f *fakeQueries) GetReplyEntry(context.Context, dbgen.GetReplyEntryParams) (dbgen.GetReplyEntryRow, error) {
	return f.entry, f.err("GetReplyEntry")
}

func (f *fakeQueries) GetPreviewRoute(_ context.Context, arg dbgen.GetPreviewRouteParams) (dbgen.GetPreviewRouteRow,
	error) {
	if f.other != nil && arg.PublicID == f.other.PublicID {
		r := f.other
		return dbgen.GetPreviewRouteRow{ID: r.ID, PublicID: r.PublicID, Name: r.Name, Language: r.Language,
			SnoozeDurationsSeconds: r.SnoozeDurations, MessageLabels: r.MessageLabels,
			MessageLayout: f.otherLayout, TemplateRootMessage: pgText(r.RootMessage),
			TemplateLine: pgText(r.Line)}, f.err("GetPreviewRoute")
	}
	if f.group == nil || arg.PublicID != f.group.Route.PublicID {
		return dbgen.GetPreviewRouteRow{}, pgx.ErrNoRows
	}
	r := f.group.Route
	row := dbgen.GetPreviewRouteRow{ID: r.ID, PublicID: r.PublicID, Name: r.Name, Language: r.Language,
		SnoozeDurationsSeconds: r.SnoozeDurations, MessageLabels: r.MessageLabels, MessageLayout: f.layout,
		TemplateRootMessage: pgText(r.RootMessage), TemplateLine: pgText(r.Line)}
	return row, f.err("GetPreviewRoute")
}

func (f *fakeQueries) GetRenderSettings(context.Context, int64) (dbgen.GetRenderSettingsRow, error) {
	row := dbgen.GetRenderSettingsRow{TimeZone: "UTC", WorkdayStart: "09:00", WeekStart: "monday", Name: "Default",
		MessageLabelExclusions: f.exclusions, MessageStatusStyles: f.styles,
		Language: "en", SnoozeDurationsSeconds: []int64{3600}, MessageLayout: f.defaultLayout}
	row.SeverityLabel, row.TeamLabel = "severity", "team"
	if f.group != nil && f.group.WorkdayStart != "" {
		row.WorkdayStart, row.WeekStart = f.group.WorkdayStart, f.group.WeekStart
	}
	return row, f.err("GetRenderSettings")
}

func (f *fakeQueries) ListRouteSnapshots(_ context.Context, arg dbgen.ListRouteSnapshotsParams) (
	[]dbgen.ListRouteSnapshotsRow, error) {
	var out []dbgen.ListRouteSnapshotsRow
	for i, b := range f.snapshots {
		if int32(i) < arg.Lim {
			out = append(out, dbgen.ListRouteSnapshotsRow{PublicID: fmt.Sprintf("SS%012d", i), Body: b})
		}
	}
	return out, f.err("ListRouteSnapshots")
}

func (f *fakeQueries) GetSnapshotBody(_ context.Context, arg dbgen.GetSnapshotBodyParams) ([]byte, error) {
	if len(f.snapshots) == 0 || arg.PublicID != "SS000000000000" {
		return nil, pgx.ErrNoRows
	}
	return f.snapshots[0], f.err("GetSnapshotBody")
}

func (f *fakeQueries) GetSnapshotRetention(context.Context, int64) (int64, error) {
	return f.retention, f.err("GetSnapshotRetention")
}

func (f *fakeQueries) SetTemplateError(_ context.Context, arg dbgen.SetTemplateErrorParams) ([]string, error) {
	if err := f.err("SetTemplateError"); err != nil {
		return nil, err
	}
	if f.routeErr != "" || f.locked {
		return []string{}, nil
	}
	f.routeErr = arg.Template
	return []string{f.group.Route.Name}, nil
}

func (f *fakeQueries) ClearTemplateError(_ context.Context, arg dbgen.ClearTemplateErrorParams) ([]string, error) {
	if err := f.err("ClearTemplateError"); err != nil {
		return nil, err
	}
	if f.routeErr != arg.Template || f.locked {
		return []string{}, nil
	}
	f.routeErr = ""
	return []string{f.group.Route.PublicID}, nil
}

func (f *fakeQueries) FindBuiltinIntegration(context.Context, int64) (int64, error) {
	return 1, f.err("FindBuiltinIntegration")
}

func (f *fakeQueries) InsertInternalBody(_ context.Context, arg idb.InsertInternalBodyParams) error {
	f.internal = append(f.internal, string(arg.Body))
	return nil
}

func (*fakeQueries) InsertInternalSnapshot(context.Context, idb.InsertInternalSnapshotParams) error {
	return nil
}
func (*fakeQueries) NotifyInternalSnapshot(context.Context, idb.NotifyInternalSnapshotParams) error {
	return nil
}
func (*fakeQueries) ListOpenInternalAlerts(context.Context, idb.ListOpenInternalAlertsParams) (
	[]idb.ListOpenInternalAlertsRow, error) {
	return nil, nil
}
func (*fakeQueries) ListPendingInternalRaises(context.Context, int64) ([][]byte, error) {
	return nil, nil
}

// Queries are supplied separately. Expose a transaction so a preview can
// check that every read uses the same snapshot, including its settings.
type previewPool struct {
	DBTX
	f *fakeQueries
}

func (p previewPool) BeginTx(_ context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	if opts.IsoLevel != pgx.RepeatableRead || opts.AccessMode != pgx.ReadOnly {
		return nil, fmt.Errorf("unexpected preview transaction: %+v", opts)
	}
	return &previewTx{f: p.f}, p.f.err("BeginTx")
}

type previewTx struct {
	pgx.Tx
	f *fakeQueries
}

func (tx *previewTx) Commit(context.Context) error { return tx.f.err("Commit") }
func (*previewTx) Rollback(context.Context) error  { return nil }

// withFake is a Renderer over the fake queries.
func withFake(t *testing.T, f *fakeQueries) *Renderer {
	t.Helper()
	r := newRenderer(t)
	r.db = previewPool{f: f}
	r.queries = func(DBTX) queries { return f }
	if f.fail == nil {
		f.fail = map[string]error{}
	}
	if f.retention == 0 {
		f.retention = 14
	}
	return r
}

func ptr(s string) *string { return &s }

// TestRouteTemplates is C-29.FR-5, C-29.AC-5 and C-12.FR-2: a Route's root_message template replaces items 3 to 5 —
// the summary, the description, the key labels and the Alerts — and keeps Muster's heading with the status word, the
// fields, the notices, the footer, the links and the buttons around its body; its line template renders each listed
// Alert on a line of its own, firing ones first, with "…and K more" for the rest, alert data escaped for the markup;
// muster_template_render_duration_seconds is observed for every render.
func TestRouteTemplates(t *testing.T) {
	r := newRenderer(t)
	before := histogramCount(t, "root_message") + histogramCount(t, "line")
	src := source("acknowledged", 3)
	src.Owner, src.ReopenCount = "Alice", 1
	src.Route.RootMessage = ptr(`{{ .AlertGroup.Title }} has {{ len .Alerts.Firing }} firing; ` +
		`owner {{ .CommonLabels.owner }} {{ .CommonLabels.team }}`)
	src.CommonLabels["team"] = "web_ops"
	out := r.Root(src, MarkupMarkdown)
	m := out.Message
	if out.Failure != nil || m.Body == nil || m.Body.Text != "PodDown has 2 firing; owner @\u200bchannel web\\_ops" ||
		m.Summary != "" || m.Description != "" || m.KeyLabels != nil || m.AlertsLine != nil || m.Alerts != nil ||
		m.Footer != "Acknowledged by Alice" || len(m.Buttons) != 7 || len(m.Links) != 1 || m.Heading.Title != "PodDown" ||
		len(m.Fields) != 4 || len(out.Rendered) != 1 {
		t.Errorf("root template %+v", out)
	}
	want := strings.Join([]string{
		"[#12 PodDown](https://muster.example.org/alert-groups/AGK7M3QX9P2RTA) — 🟠 Acknowledged",
		"Severity: critical", "Route: db", "Teams: payments", "Started: 2026-10-04 14:05 UTC",
		"PodDown has 2 firing; owner @\u200bchannel web\\_ops",
		"🔁 Reopened ×1",
		"Acknowledged by Alice",
		"[Open in Muster](https://muster.example.org/alert-groups/AGK7M3QX9P2RTA)",
	}, "\n")
	if got := Layout(m, MarkupMarkdown); !strings.HasPrefix(got, want+"\n[Unack]") {
		t.Errorf("layout\n%s\nwant\n%s", got, want)
	}
	src = source("firing", 3)
	src.Route.Line = ptr(`{{ .Labels.pod }} on {{ .Labels.cluster }} of #{{ .AlertGroup.Number }}`)
	out = r.Root(src, MarkupHTML)
	a := out.Message.AlertsLine
	if out.Failure != nil || a == nil || len(a.Lines) != 3 || a.Lines[0].Text != "p1 on prod of #12" ||
		a.Lines[0].Markup != MarkupHTML || !a.Lines[2].Resolved || len(a.Values) != 3 || out.Message.Summary == "" ||
		len(out.Rendered) != 1 || out.Rendered[0] != "line" {
		t.Errorf("line template %+v", out)
	}
	if got := Layout(out.Message, MarkupHTML); !strings.Contains(got, "\n• p1 on prod of #12\n• p3 on prod of #12\n"+
		"• <s>p2 on prod of #12</s>\n") {
		t.Errorf("layout %s", got)
	}
	// Above message.compact_alerts_listed the line template renders the listed Alerts, then "…and K more"; one Alert
	// renders no line.
	src = source("firing", 11)
	src.Route.Line = ptr(`{{ .Labels.pod }}`)
	out = r.Root(src, MarkupMarkdown)
	if got := Layout(out.Message, MarkupMarkdown); len(out.Rendered) != 1 ||
		!strings.Contains(got, "\n- p1\n- p3\n- p4\n- p5\n- p6\n…and 6 more\n") {
		t.Errorf("many alerts %+v\n%s", out.Rendered, got)
	}
	src = source("firing", 1)
	src.Route.Line = ptr(`{{ .Labels.pod }}`)
	if out := r.Root(src, MarkupMarkdown); len(out.Rendered) != 0 || out.Message.AlertsLine != nil {
		t.Errorf("one alert %+v", out)
	}
	if after := histogramCount(t, "root_message") + histogramCount(t, "line"); after < before+3+3 {
		t.Errorf("render durations observed %d times", after-before)
	}
}

// TestTemplatesUnderLayout is C-38.FR-8 and C-38.AC-6: on a Route with a root_message template, its body stands at the
// place of the first of the text, the key labels and the Alert list in the layout's order, while the fields and their
// order and the other links follow the layout; a line template still renders each listed Alert, as many as the
// layout lists; the Fallback template keeps every label and ignores the layout — Muster's default fields, every link
// and no order; HasLayout is false for the first and the last and true for the layout alone.
func TestTemplatesUnderLayout(t *testing.T) {
	r := newRenderer(t)
	link := "https://muster.example.org/alert-groups/AGK7M3QX9P2RTA"
	src := source("acknowledged", 3)
	src.Owner = "Alice"
	src.Links = []links.Link{{Kind: links.KindRunbook, URL: "https://runbooks.example.org/x"}}
	src.Route.RootMessage = ptr(`Body of {{ .AlertGroup.Title }}`)
	l := LayoutSettings{Order: []string{"alerts", "fields", "text", "labels"},
		Fields:      []routing.LayoutField{{Field: routing.FieldStarted}, {Field: routing.FieldSeverity}},
		ShowSummary: true, ShowDescription: true, ShowLabels: true, ShowAlerts: true, AlertsListed: 2}
	src.Route.Layout = &l
	out := r.Root(src, MarkupHTML)
	want := strings.Join([]string{
		`<a href="` + link + `">#12 PodDown</a> — 🟠 Acknowledged`,
		"Body of PodDown",
		"Started: 2026-10-04 14:05 UTC",
		"Severity: critical",
		"Acknowledged by Alice",
		`<a href="` + link + `">Open in Muster</a>`,
	}, "\n")
	if got := Layout(out.Message, MarkupHTML); out.Failure != nil || !strings.HasPrefix(got, want+"\n[Unack]") ||
		HasLayout(out.Message) || !slices.Equal(out.Message.Order, []string{"text", "fields"}) {
		t.Errorf("the body first %v\n%s\nwant\n%s", out.Message.Order, got, want)
	}
	// In Markdown the fields are under the attachment's text wherever they stand: the body alone is the order of
	// Muster's default.
	if md := r.Root(src, MarkupMarkdown).Message; md.Order != nil || md.Body == nil {
		t.Errorf("markdown order %v", md.Order)
	}
	l.Order, l.ShowLinks = []string{"fields", "labels", "text", "alerts"}, true
	html := Layout(r.Root(src, MarkupHTML).Message, MarkupHTML)
	if !strings.Contains(html, "\nStarted: 2026-10-04 14:05 UTC\nSeverity: critical\nBody of PodDown\n"+
		"Acknowledged by Alice\n") || !strings.Contains(html, `">Runbook</a>`) {
		t.Errorf("the body after the fields, with the other links\n%s", html)
	}
	commonMark := Layout(r.Root(src, MarkupCommonMark).Message, MarkupCommonMark)
	if !strings.Contains(commonMark, "Started: 2026-10-04 14:05 UTC\\\nSeverity: critical\n\nBody of PodDown\n\n") {
		t.Errorf("commonmark\n%s", commonMark)
	}

	// A line template renders each listed Alert, as many as the layout lists, at the place of the Alert list.
	src = source("firing", 4)
	src.Route.Line = ptr(`{{ .Labels.pod }} on {{ .Labels.cluster }}`)
	l = acLayout()
	l.AlertsListed = 2
	src.Route.Layout = &l
	out = r.Root(src, MarkupMarkdown)
	if got := Layout(out.Message, MarkupMarkdown); out.Failure != nil || len(out.Rendered) != 1 ||
		!strings.Contains(got, "\nPods are down\n- p1 on prod\n- p3 on prod\n…and 2 more\nnamespace=shop\n") ||
		HasLayout(out.Message) {
		t.Errorf("line template %+v\n%s", out.Rendered, got)
	}
	if src.Route.Line = nil; !HasLayout(r.Root(src, MarkupMarkdown).Message) {
		t.Error("the layout alone has no layout")
	}

	// The Fallback template ignores the layout.
	src.Route.RootMessage = ptr(`{{ fail }}`)
	src.Links = []links.Link{{Kind: links.KindRunbook, URL: "https://runbooks.example.org/x"}}
	l.ShowLinks = false
	out = r.Root(src, MarkupMarkdown)
	m := out.Message
	if out.Failure == nil || m.Order != nil || len(m.Fields) != 4 || m.Fields[1].Name != "Route" || len(m.Links) != 2 ||
		len(m.CommonLabels) == 0 || m.Alerts == nil || HasLayout(m) {
		t.Errorf("fallback %+v", m)
	}
}

// TestLineTemplateWithoutListedAlerts is C-29.FR-3 and C-12.FR-6 on a Route with a line template: an Alert Group with
// no Alert to list — none left in it, as a person-resolved one whose Alerts still firing moved to another Alert Group
// at the end of its Grace period, none read, or a single one — has no Alerts line, so its Root message renders in
// every markup without the line template, without a Failure and without a panic; read through Load and settled as
// delivery.MessageRenderer.Roots does, it leaves the Route's template error alone and raises no Internal alert.
func TestLineTemplateWithoutListedAlerts(t *testing.T) {
	const line = `{{ .Labels.instance }} {{ .Annotations.summary }}`
	markups := []Markup{MarkupMarkdown, MarkupHTML, MarkupPlain, MarkupCommonMark, MarkupMrkdwn}
	for _, tc := range []struct {
		name   string
		status string
		alerts int
		total  int64
	}{
		{name: "grace_period_ended", status: ColourResolved},
		{name: "firing_without_alerts", status: ColourFiring},
		{name: "alerts_not_read", status: ColourFiring, total: 3},
		{name: "one_alert", status: ColourFiring, alerts: 1, total: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := source(tc.status, tc.alerts)
			src.TotalAlerts, src.Route.Line = tc.total, ptr(line)
			if tc.status == ColourResolved {
				src.ResolvedByKind, src.ResolvedBy = "user", "Alice"
			}
			r := newRenderer(t)
			for _, mk := range markups {
				out := r.Root(src, mk)
				m := out.Message
				if out.Failure != nil || slices.Contains(out.Rendered, TemplateLine) || m.AlertsLine != nil ||
					m.Kind != KindRoot || m.Heading == nil || m.Heading.Number != 12 || m.Summary != "Pods are down" {
					t.Errorf("%s: %+v", mk, out)
				}
				if tc.status == ColourResolved && !strings.Contains(m.Footer, "Alice") {
					t.Errorf("%s: footer %q", mk, m.Footer)
				}
				if got := Layout(m, mk); !strings.Contains(got, "PodDown") {
					t.Errorf("%s layout\n%s", mk, got)
				}
			}
		})
	}
	t.Run("load_and_settle", func(t *testing.T) {
		g := source(ColourResolved, 0)
		g.Route.Line, g.ResolvedByKind = ptr(line), "user"
		f := &fakeQueries{group: g}
		r := withFake(t, f)
		src, err := r.Load(t.Context(), nil, g.ID)
		if err != nil || len(src.Alerts) != 0 || src.TotalAlerts != 0 || src.Route.Line == nil {
			t.Fatalf("load %+v, %v", src, err)
		}
		var failures []Failure
		var rendered []string
		for _, mk := range markups {
			out := r.Root(src, mk)
			if out.Failure != nil {
				failures = append(failures, *out.Failure)
			}
			rendered = append(rendered, out.Rendered...)
			if out.Message.AlertsLine != nil || out.Message.Heading == nil {
				t.Errorf("%s: %+v", mk, out)
			}
		}
		after, err := r.Settle(t.Context(), nil, src, failures, rendered)
		if err != nil || after == nil || len(failures) != 0 || len(rendered) != 0 || f.routeErr != "" ||
			len(f.internal) != 0 {
			t.Errorf("settle %v: failures %+v, rendered %v, route error %q, internal %v", err, failures, rendered,
				f.routeErr, f.internal)
		}
	})
}

// histogramCount is the number of observations of muster_template_render_duration_seconds for a kind.
func histogramCount(t *testing.T, kind string) uint64 {
	t.Helper()
	rec := httptest.NewRecorder()
	metrics.Handler(func() bool { return true }).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(),
		http.MethodGet, "/metrics", nil))
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if strings.HasPrefix(line, `muster_template_render_duration_seconds_count{template="`+kind+`"}`) {
			var n uint64
			_, _ = fmt.Sscanf(line[strings.LastIndex(line, " ")+1:], "%d", &n)
			return n
		}
	}
	return 0
}

// TestFallbackTemplate is C-12.FR-6: a Route template that fails produces the Fallback template — every label of the
// Alert Group and of each Alert under Muster's heading, footer and buttons — and the failure with its position; the
// Fallback template never fails, whatever the labels.
func TestFallbackTemplate(t *testing.T) {
	r := newRenderer(t)
	src := source("firing", 2)
	src.Route.RootMessage = ptr("{{ index .Alerts 5 }}")
	out := r.Root(src, MarkupMarkdown)
	if out.Failure == nil || out.Failure.Template != "root_message" || out.Failure.Error.Line != 1 ||
		!strings.HasPrefix(out.Failure.Detail(), "root_message template failed: line 1, column") {
		t.Fatalf("failure %+v", out.Failure)
	}
	text := Layout(out.Message, MarkupMarkdown)
	for _, want := range []string{"[#12 PodDown](", "— 🔴 Firing\nSeverity: critical\n",
		"The message template of this Route failed",
		"prometheus: mon/k8s", "severity: critical", `- alertname=PodDown, cluster=prod, namespace=shop, owner=@`,
		"pod=p1", "~~alertname=PodDown", "[Open in Muster]", "[Ack] [Resolve] [Snooze 1 h]"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	src = source("firing", 2)
	src.Route.Line = ptr(`{{ .Labels.pod | nosuch }}`)
	if out := r.Root(src, MarkupHTML); out.Failure == nil || out.Failure.Template != "line" ||
		out.Failure.Error.Code != templates.CodeUnknownFunction || out.Message.Notices[0] == "" {
		t.Errorf("line failure %+v", out)
	}
	// Fuzzed labels: every label shows, the layout never fails, in every markup.
	rnd := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a fixed seed makes the fuzzed labels repeatable
	chars := []rune("aZ09_-@<>&*[]`~|\\\"'é😀\u200b\n ")
	word := func() string {
		w := make([]rune, rnd.IntN(12))
		for i := range w {
			w[i] = chars[rnd.IntN(len(chars))]
		}
		return string(w)
	}
	for range 200 {
		src := source("firing", 0)
		src.Route.RootMessage = ptr("{{ fail }}")
		src.CommonLabels, src.KeyValues = map[string]string{word(): word()}, map[string]string{word(): word()}
		for range rnd.IntN(15) {
			labels := map[string]string{}
			for range rnd.IntN(5) {
				labels[word()] = word()
			}
			src.Alerts = append(src.Alerts, SourceAlert{Labels: labels, Firing: rnd.IntN(2) == 0})
		}
		src.TotalAlerts = int64(len(src.Alerts)) + int64(rnd.IntN(3))
		for _, mk := range []Markup{MarkupMarkdown, MarkupHTML, MarkupPlain} {
			out := r.Root(src, mk)
			if out.Failure == nil || out.Message.Heading == nil || len(out.Message.Buttons) == 0 {
				t.Fatalf("fallback %+v", out)
			}
			_ = Layout(out.Message, mk)
		}
	}
}

// TestSettle is the template error state of C-12.FR-6 and C-12.AC-3: a failure records the Route's template error
// once, raises MusterTemplateError and, once committed, counts muster_template_errors_total and logs
// fallback_template_used; the next successful render of that template clears the error, resolves the Internal alert
// and logs template_recovered; saving a new template clears it too.
func TestSettle(t *testing.T) {
	f := &fakeQueries{group: source("firing", 2)}
	r := withFake(t, f)
	var log strings.Builder
	r.log = logging.New(&log, logging.LevelInfo)
	before := counter(t)
	fail := Failure{Template: "root_message", Error: &templates.Error{Code: "template_syntax", Line: 3, Detail: "x"}}
	after, err := r.Settle(t.Context(), nil, f.group, []Failure{fail}, nil)
	if err != nil || f.routeErr != "root_message" || len(f.internal) != 1 ||
		!strings.Contains(f.internal[0], `"status":"firing"`) || !strings.Contains(f.internal[0], "MusterTemplateError") ||
		!strings.Contains(f.internal[0], `"template":"root_message"`) {
		t.Fatalf("settle = %v, error %q, internal %v", err, f.routeErr, f.internal)
	}
	if counter(t) != before || strings.Contains(log.String(), "fallback_template_used") {
		t.Error("counted or logged before the commit")
	}
	after(t.Context())
	if counter(t) != before+1 || !strings.Contains(log.String(), `"event":"fallback_template_used","route":"RTAAAAAAAAAAA1",`+
		`"group":"AGK7M3QX9P2RTA","template":"root_message","error":"line 3: x"`) {
		t.Errorf("after commit: %v, log %s", counter(t)-before, log.String())
	}
	// A second failure while the error is set raises nothing more.
	if _, err := r.Settle(t.Context(), nil, f.group, []Failure{fail}, nil); err != nil || len(f.internal) != 1 {
		t.Errorf("second failure: %v, %d", err, len(f.internal))
	}
	// Another template rendering does not clear it; the failing one does.
	f.group.Route.ErrorTemplate = "root_message"
	if _, err := r.Settle(t.Context(), nil, f.group, nil, []string{"line"}); err != nil || f.routeErr == "" {
		t.Errorf("another template cleared it: %v", err)
	}
	f.locked = true
	if _, err := r.Settle(t.Context(), nil, f.group, nil, []string{"root_message"}); err != nil || f.routeErr == "" {
		t.Errorf("a locked route was cleared: %v", err)
	}
	f.locked = false
	after, err = r.Settle(t.Context(), nil, f.group, nil, []string{"root_message"})
	if err != nil || f.routeErr != "" || len(f.internal) != 2 || !strings.Contains(f.internal[1], `"status":"resolved"`) {
		t.Fatalf("recovery = %v, %q, %v", err, f.routeErr, f.internal)
	}
	after(t.Context())
	if !strings.Contains(log.String(), `"event":"template_recovered","route":"RTAAAAAAAAAAA1","template":"root_message"`) {
		t.Errorf("log %s", log.String())
	}
	// A rendered root_message template ends an error of the line template, which it puts out of use.
	f.routeErr, f.group.Route.ErrorTemplate = "line", "line"
	if _, err := r.Settle(t.Context(), nil, f.group, nil, []string{"root_message"}); err != nil || f.routeErr != "" ||
		len(f.internal) != 3 {
		t.Errorf("stale line error = %v, %q", err, f.routeErr)
	}
	// Saving a new template clears the error and resolves the Internal alert.
	f.routeErr = "line"
	if err := r.TemplateSaved(t.Context(), nil, 3, "RTAAAAAAAAAAA1", []string{"root_message", "line"}); err != nil ||
		f.routeErr != "" || len(f.internal) != 4 {
		t.Errorf("saved = %v, %q, %d", err, f.routeErr, len(f.internal))
	}
	if err := r.TemplateSaved(t.Context(), nil, 3, "RTAAAAAAAAAAA1", []string{"line"}); err != nil ||
		len(f.internal) != 4 {
		t.Errorf("saved without an error = %v", err)
	}
	for _, q := range []string{"SetTemplateError", "ClearTemplateError", "FindBuiltinIntegration"} {
		f.fail = map[string]error{q: errBoom}
		f.routeErr, f.group.Route.ErrorTemplate = "", "root_message"
		_, err1 := r.Settle(t.Context(), nil, f.group, []Failure{fail}, nil)
		f.routeErr = "root_message"
		_, err2 := r.Settle(t.Context(), nil, f.group, nil, []string{"root_message"})
		err3 := r.TemplateSaved(t.Context(), nil, 3, "RTAAAAAAAAAAA1", []string{"root_message"})
		if !errors.Is(errors.Join(err1, err2, err3), errBoom) {
			t.Errorf("%s: %v %v %v", q, err1, err2, err3)
		}
	}
}

// counter is muster_template_errors_total of the Route of the fixtures.
func counter(t *testing.T) uint64 {
	t.Helper()
	return metrics.TemplateErrors.With("RTAAAAAAAAAAA1", "", "root_message").Get()
}

func TestLoadProfileServiceFields(t *testing.T) {
	g := source(ColourFiring, 1)
	r := withFake(t, &fakeQueries{group: g})
	load := func() *Source {
		t.Helper()
		s, err := r.Load(t.Context(), nil, g.ID)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	g.Escalating = true
	if s := load(); !s.Escalating || s.ResolvedAt != nil || s.AcknowledgedAt != nil {
		t.Fatalf("firing: %+v", s)
	}
	g.Status, g.Escalating, g.AcknowledgedAt = ColourAcknowledged, false, &t0
	if s := load(); s.Escalating || s.AcknowledgedAt == nil || !s.AcknowledgedAt.Equal(t0) {
		t.Fatalf("acknowledged: %+v", s)
	}
	at := t0.Add(20 * time.Minute)
	g.Status, g.AcknowledgedAt, g.ResolvedAt, g.ResolveReasonText = ColourResolved, nil, &at, "recovered"
	if s := load(); s.AcknowledgedAt != nil || s.ResolvedAt == nil || !s.ResolvedAt.Equal(at) || s.ResolveReasonText != g.ResolveReasonText {
		t.Fatalf("resolved: %+v", s)
	}
}

// TestLoadAndReplies reads an Alert Group through the queries and renders its Thread replies in its language (C-12.FR-3,
// C-12.AC-5): new Alerts with the labels the common labels do not already say and "…and K more"; Takeover,
// Replacement, the release of a disabled or deleted Owner and the others.
func TestLoadAndReplies(t *testing.T) {
	f := &fakeQueries{group: source("acknowledged", 3)}
	f.group.Owner = "Alice"
	f.group.Alerts[0].GeneratorURL = "http://prometheus/graph"
	r := withFake(t, f)
	src, err := r.Load(t.Context(), nil, 9)
	if err != nil || len(src.Alerts) != 3 || src.TotalAlerts != 3 || src.Alerts[1].EndsAt == nil ||
		src.CommonLabels["team"] != "web" || src.Route.SnoozeDurations[2] != 86400 || src.Owner != "Alice" {
		t.Fatalf("load %+v %v", src, err)
	}
	if _, err := r.Load(t.Context(), nil, 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown group: %v", err)
	}
	reply := func(lang, event string, fps ...string) string {
		t.Helper()
		f.group.Route.Language = lang
		m, err := r.Reply(t.Context(), nil, 9, ReplyInput{Event: event, Seq: 4, Fingerprints: fps, Listed: 2})
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(m.Lines, "\n")
	}
	if got := reply("ru", EventAlertsAdded, "fp1", "fp2", "fp3"); got !=
		"Новые алерты (3):\n• pod: p1\n• pod: p2\n…и ещё 1 — смотрите в Muster" {
		t.Errorf("ru alerts %q", got)
	}
	if got := reply("en", EventAlertsAdded, "fpX"); got != "New alerts (1):\n• fpX" {
		t.Errorf("unknown alert %q", got)
	}
	f.entry = dbgen.GetReplyEntryRow{ReplacedLabel: "pod"}
	for event, want := range map[string]string{
		EventTakeover:           "Alice took over this Alert Group.",
		EventAlertReplaced:      "Alerts were replaced because pod changed.",
		EventUnacknowledged:     "The owner was disabled — this Alert Group has no owner now.",
		EventReopened:           "Reopened: the alerts fire again.",
		EventSnoozeEnded:        "Snooze ended while alerts still fire.",
		EventUrgencyRaised:      "This Alert Group is Urgent now.",
		EventResolved:           "Resolved automatically: all alerts resolved",
		EventUnclaimed:          "⚠ Nobody has taken this",
		EventReminder:           "Reminder: Alice, are you still on it?",
		EventAutoUnacknowledged: "The acknowledgement was released: nobody answered the Reminders.",
		EventNoticesMissed:      "1 notice was missed while Muster was unavailable.",
		"something_else":        "#12 something_else",
	} {
		if got := reply("en", event); got != want {
			t.Errorf("%s = %q", event, got)
		}
	}
	f.entry = dbgen.GetReplyEntryRow{Reason: "owner_deleted", MissedCount: 5}
	if got := reply("ru", EventUnacknowledged); got != "Владелец удалён — у этой группы алертов больше нет владельца." {
		t.Errorf("deleted %q", got)
	}
	if got := reply("ru", EventNoticesMissed); got != "Пока Muster был недоступен, пропущено 5 уведомлений." {
		t.Errorf("missed %q", got)
	}
	if got := reply("ru", EventAlertReplaced); got != "Алерты заменились, потому что изменилась метка." {
		t.Errorf("replaced %q", got)
	}
	for _, q := range []string{"GetRenderGroup", "ListRenderAlerts", "ListAlertsByFingerprint", "GetReplyEntry"} {
		f.fail = map[string]error{q: errBoom}
		_, err1 := r.Load(t.Context(), nil, 9)
		_, err2 := r.Reply(t.Context(), nil, 9, ReplyInput{Event: EventAlertsAdded, Fingerprints: []string{"fp1"}})
		_, err3 := r.Reply(t.Context(), nil, 9, ReplyInput{Event: EventAlertReplaced})
		_, err4 := r.Reply(t.Context(), nil, 9, ReplyInput{Event: EventUnacknowledged})
		_, err5 := r.Reply(t.Context(), nil, 9, ReplyInput{Event: EventNoticesMissed})
		if !errors.Is(errors.Join(err1, err2, err3, err4, err5), errBoom) {
			t.Errorf("%s: no error", q)
		}
	}
	f.fail = map[string]error{"GetReplyEntry": pgx.ErrNoRows}
	if got := reply("en", EventAlertReplaced); got != "Alerts were replaced because a label changed." {
		t.Errorf("no entry %q", got)
	}
}

// TestStormAndNotes is C-12.FR-10 and the notes of S-035 in the language and time zone of the message.
func TestStormAndNotes(t *testing.T) {
	r := newRenderer(t)
	m := r.Storm("RTAAAAAAAAAAA1", "db", "en", 21, 1)
	if m.Lines[0] != "⛈ Storm on db: 21 Alert Groups, 1 urgent — open in Muster" ||
		m.Links[0].URL != "https://muster.example.org/alert-groups?route=RTAAAAAAAAAAA1" {
		t.Errorf("storm %+v", m)
	}
	// A value that holds a placeholder is never filled in turn.
	for range 20 {
		if m := r.Storm("RT", "{urgent}", "en", 2, 1); m.Lines[0] !=
			"⛈ Storm on {urgent}: 2 Alert Groups, 1 urgent — open in Muster" {
			t.Fatalf("placeholder in a value %q", m.Lines[0])
		}
	}
	if m := r.StormOver("RTAAAAAAAAAAA1", "en", 4); m.Lines[0] != "Storm over: 4 Alert Groups still open" {
		t.Errorf("over %+v", m)
	}
	if m := r.Storm("RT", "db", "ru", 2, 5); m.Lines[0] != "⛈ Шторм в маршруте db: 2 группы алертов, 5 срочных — смотрите в Muster" {
		t.Errorf("ru storm %q", m.Lines[0])
	}
	if m := r.StormOver("RT", "ru", 1); m.Lines[0] != "Шторм закончился: открытой осталась 1 группа алертов" {
		t.Errorf("ru over %q", m.Lines[0])
	}
	base := Message{Language: "ru", TimeZone: "Europe/Moscow", Notices: []string{"n"}, Buttons: []Button{{Label: "x"}}}
	late := LateNote(base, t0, t0.Add(time.Hour))
	if late.Notices[1] != "Доставлено с опозданием: группа алертов началась в 17:05 и закрылась в 18:05, пока доставка сюда не работала." {
		t.Errorf("late %q", late.Notices)
	}
	if d := DeletedNote(Message{}, t0); d.Notices[0] != "The previous message was deleted at 14:05." {
		t.Errorf("deleted %q", d.Notices)
	}
	// The mark of C-34.FR-11 names the end of the Maintenance windows with its date, in the message's time zone.
	kept := MaintenanceNote(base, t0.Add(36*time.Hour))
	if !slices.Equal(kept.Notices, []string{"n", "В окне обслуживания до 2026-10-06 05:05 MSK"}) ||
		len(base.Notices) != 1 {
		t.Errorf("ru mark %q, base %q", kept.Notices, base.Notices)
	}
	if m := MaintenanceNote(Message{}, t0); !slices.Equal(m.Notices,
		[]string{"In a Maintenance window until 2026-10-04 14:05 UTC"}) {
		t.Errorf("en mark %q", m.Notices)
	}
	// The mark of C-34.FR-18 names the end of the window that released the Alert Group in the message's time zone, or
	// no time when no window's end released it (C-34.FR-18 as revised), in English and in Russian.
	for _, c := range []struct {
		m    Message
		end  *time.Time
		want string
	}{
		{Message{}, &t0, "Published after a Maintenance window that ended at 14:05"},
		{Message{}, nil, "Published after a Maintenance window"},
		{base, &t0, "Опубликовано после окна обслуживания, закончившегося в 17:05"},
		{base, nil, "Опубликовано после окна обслуживания"},
	} {
		released := ReleasedNote(c.m, c.end)
		if got := released.Notices[len(released.Notices)-1]; got != c.want ||
			len(released.Notices) != len(c.m.Notices)+1 || len(base.Notices) != 1 {
			t.Errorf("released %q, want %q", released.Notices, c.want)
		}
	}
	final := FinalEdit(base, "https://m/ag")
	if final.Notices[1] != "Здесь больше не обновляется; текущее состояние — в Muster: https://m/ag" ||
		len(final.Buttons) != 0 || len(base.Notices) != 1 || len(base.Buttons) != 1 {
		t.Errorf("final %+v, base %+v", final, base)
	}
}

// webhook is the body of a Stored Snapshot with Alerts of PodDown, one per pod.
func webhook(pods ...string) []byte {
	var alerts []string
	for _, p := range pods {
		alerts = append(alerts, fmt.Sprintf(`{"status":"firing","labels":{"alertname":"PodDown","pod":%q,`+
			`"cluster":"prod"},"annotations":{"summary":"down"},"startsAt":"2026-10-04T13:00:00Z","fingerprint":"f%s"}`,
			p, p))
	}
	return []byte(`{"receiver":"muster","status":"firing","groupLabels":{"alertname":"PodDown"},` +
		`"alerts":[` + strings.Join(alerts, ",") + `]}`)
}

// TestPreview is previewTemplate (C-12.FR-5, C-12.AC-2): an unregistered function is valid false with
// unknown_function and its position; an empty template previews the built-in one — the whole default Root message,
// shortened to a length limit — and returns its source in the requested language; html lays the output out as
// Telegram HTML; the sample is the Alert Group, a Stored Snapshot, the Route's recent Stored Snapshots or the
// example.
func TestPreview(t *testing.T) {
	f := &fakeQueries{group: source("firing", 25)}
	f.group.Description = strings.Repeat("d", 4000)
	r := withFake(t, f)
	ctx := t.Context()
	res, err := r.Preview(ctx, PreviewRequest{Kind: "root_message", Template: `{{ env "HOME" }}`})
	if err != nil || res.Valid || len(res.Errors) != 1 || res.Errors[0].Code != "unknown_function" ||
		res.Errors[0].Line != 1 || res.Errors[0].Column != 4 || res.Output != "" || res.Source != `{{ env "HOME" }}` {
		t.Errorf("env = %+v, %v", res, err)
	}
	res, err = r.Preview(ctx, PreviewRequest{Kind: "root_message", AlertGroupID: "AGK7M3QX9P2RTA", LengthLimit: 4096})
	if err != nil || !res.Valid || !res.Truncated || len([]rune(res.Output)) > 4096 || res.Sample != "alert_group" ||
		res.Format != MarkupMarkdown || res.Source != BuiltinSource("root_message", "en") {
		t.Fatalf("group = %+v, %v", res, err)
	}
	mustKeep(t, res.Output, "[#12 PodDown](", "— 🔴 Firing\nSeverity: critical", "Pods are down",
		"pod: p1, p3, p4, p5, p6 …and 20 more", "namespace=shop · cluster=prod", "Open in Muster",
		"[Ack] [Resolve] [Snooze 1 h]")
	if strings.Contains(res.Output, "ddd") {
		t.Errorf("the description is not cut first:\n%s", res.Output)
	}
	f.group.Status, f.group.ResolvedByKind, f.group.ResolveReason = "resolved", "system", "resolved"
	res, err = r.Preview(ctx, PreviewRequest{Kind: "root_message", AlertGroupID: "AGK7M3QX9P2RTA", Language: "ru",
		Format: MarkupHTML})
	if err != nil || !strings.Contains(res.Output, "\nЗакрыта автоматически: все алерты закрыты") ||
		!strings.Contains(res.Output, `<a href="https://muster.example.org/alert-groups/AGK7M3QX9P2RTA">`) ||
		res.Source != BuiltinSource("root_message", "ru") || res.Format != MarkupHTML {
		t.Errorf("ru html = %+v, %v", res, err)
	}
	// A template is laid out with alert data escaped for the markup.
	f.group.CommonLabels["team"] = "<b>web</b>"
	res, _ = r.Preview(ctx, PreviewRequest{Kind: "root_message", Template: "team {{ .CommonLabels.team }}",
		AlertGroupID: "AGK7M3QX9P2RTA", Format: MarkupHTML})
	if !res.Valid || !strings.Contains(res.Output, "\nteam &lt;b&gt;web&lt;/b&gt;\n") {
		t.Errorf("escaped %+v", res)
	}
	// The Route's recent Stored Snapshots, all of them rendered; the output is that of the most recent.
	f.snapshots = [][]byte{webhook("a", "b"), []byte("not json"), webhook("c")}
	res, err = r.Preview(ctx, PreviewRequest{Kind: "line", Template: "{{ .Labels.pod }} on {{ .Labels.cluster }}",
		RouteID: "RTAAAAAAAAAAA1"})
	if err != nil || !res.Valid || res.Sample != "stored_snapshot" || res.Output != "- a on prod\n- b on prod" {
		t.Errorf("route snapshots = %+v, %v", res, err)
	}
	res, _ = r.Preview(ctx, PreviewRequest{Kind: "line", Template: `{{ if eq .Labels.pod "c" }}{{ fail }}{{ end }}`,
		RouteID: "RTAAAAAAAAAAA1"})
	if res.Valid || res.Errors[0].Code != "unknown_function" {
		t.Errorf("a template failing on an older snapshot %+v", res)
	}
	res, _ = r.Preview(ctx, PreviewRequest{Kind: "line", Template: `{{ if eq .Labels.pod "c" }}{{ index . 1 }}{{ end }}`,
		RouteID: "RTAAAAAAAAAAA1"})
	if res.Valid || res.Errors[0].Code != "template_syntax" || res.Sample != "stored_snapshot" {
		t.Errorf("a template failing on an older snapshot %+v", res)
	}
	res, err = r.Preview(ctx, PreviewRequest{Kind: "ack_timeout_notice", Template: "", SnapshotID: "SS000000000000"})
	if err != nil || !res.Valid || res.Sample != "stored_snapshot" || res.Output != "Nobody has acknowledged #1 PodDown yet." {
		t.Errorf("snapshot = %+v, %v", res, err)
	}
	// Without Stored Snapshots, the example.
	f.snapshots = nil
	res, err = r.Preview(ctx, PreviewRequest{Kind: "line", RouteID: "RTAAAAAAAAAAA1", Language: "ru"})
	if err != nil || !res.Valid || res.Sample != "example" || res.Output != "- cluster: prod namespace: shop pod: checkout-1 \n"+
		"- cluster: prod namespace: shop pod: checkout-2 " ||
		res.Source != BuiltinSource("line", "ru") {
		t.Errorf("example = %+v, %v", res, err)
	}
	res, err = r.Preview(ctx, PreviewRequest{Kind: "root_message", Template: "{{ .AlertGroup.Title }}"})
	if err != nil || !res.Valid || res.Sample != "example" || !strings.Contains(res.Output, "\nHighErrorRate\n") {
		t.Errorf("no route = %+v, %v", res, err)
	}
	f.snapshots = [][]byte{[]byte(`{"status":"firing","alerts":[]}`)}
	if res, err := r.Preview(ctx, PreviewRequest{Kind: "line", SnapshotID: "SS000000000000"}); err != nil ||
		!res.Valid || res.Output != "" {
		t.Errorf("a snapshot without alerts = %+v, %v", res, err)
	}
	f.snapshots = [][]byte{[]byte("nope")}
	if res, err := r.Preview(ctx, PreviewRequest{Kind: "line", SnapshotID: "SS000000000000"}); err != nil || res.Valid ||
		res.Errors[0].Code != "invalid_format" {
		t.Errorf("not a webhook = %+v, %v", res, err)
	}
	for _, tc := range []struct {
		req  PreviewRequest
		want error
	}{
		{PreviewRequest{Kind: "link_rule"}, ErrUnsupportedKind},
		{PreviewRequest{Kind: "line", RouteID: "RTZZZZZZZZZZZZ"}, ErrRouteNotFound},
		{PreviewRequest{Kind: "line", RouteID: "bad"}, ErrRouteNotFound},
		{PreviewRequest{Kind: "line", AlertGroupID: "AGZZZZZZZZZZZZ"}, ErrNotFound},
		{PreviewRequest{Kind: "line", AlertGroupID: "bad"}, ErrNotFound},
		{PreviewRequest{Kind: "line", SnapshotID: "SSZZZZZZZZZZZZ"}, ErrSnapshotNotFound},
		{PreviewRequest{Kind: "line", SnapshotID: "bad"}, ErrSnapshotNotFound},
	} {
		if _, err := r.Preview(ctx, tc.req); !errors.Is(err, tc.want) {
			t.Errorf("%+v = %v", tc.req, err)
		}
	}
	for q, req := range map[string]PreviewRequest{
		"GetRenderSettings":    {Kind: "line"},
		"GetPreviewRoute":      {Kind: "line", RouteID: "RTAAAAAAAAAAA1"},
		"GetGroupIDByPublicID": {Kind: "line", AlertGroupID: "AGK7M3QX9P2RTA"},
		"GetSnapshotRetention": {Kind: "line", RouteID: "RTAAAAAAAAAAA1"},
		"ListRouteSnapshots":   {Kind: "line", RouteID: "RTAAAAAAAAAAA1"},
		"GetSnapshotBody":      {Kind: "line", SnapshotID: "SS000000000000"},
	} {
		f.fail = map[string]error{q: errBoom}
		if _, err := r.Preview(ctx, req); !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", q, err)
		}
		f.fail = map[string]error{}
	}
	f.fail = map[string]error{"GetSnapshotRetention": errBoom}
	if _, err := r.Preview(ctx, PreviewRequest{Kind: "line", SnapshotID: "SS000000000000"}); !errors.Is(err, errBoom) {
		t.Errorf("retention: %v", err)
	}
}

// TestCheckTemplate is the dry run on save (C-12.FR-5): a template is parsed, then rendered against the Route's most
// recent Stored Snapshots, or the example for a new Route or one without any; the first failure is returned with its
// code and position.
func TestCheckTemplate(t *testing.T) {
	f := &fakeQueries{group: source("firing", 1)}
	r := withFake(t, f)
	ctx := t.Context()
	var te *templates.Error
	if err := r.CheckTemplate(ctx, 0, "root_message", `{{ env "HOME" }}`, "en"); !errors.As(err, &te) ||
		te.Code != "unknown_function" || te.Line != 1 || te.Column != 4 {
		t.Errorf("env = %v", err)
	}
	if err := r.CheckTemplate(ctx, 0, "line", "{{ .Labels.pod }} on {{ .Labels.cluster }}", "en"); err != nil {
		t.Errorf("valid on the example = %v", err)
	}
	f.snapshots = [][]byte{webhook("a"), webhook("b")}
	if err := r.CheckTemplate(ctx, 3, "line", `{{ if eq .Labels.pod "b" }}{{ index . 1 }}{{ end }}`, "en"); !errors.As(err,
		&te) || te.Code != "template_syntax" {
		t.Errorf("fails on an older snapshot = %v", err)
	}
	if err := r.CheckTemplate(ctx, 3, "ack_timeout_notice", "#{{ .AlertGroup.Number }}", "ru"); err != nil {
		t.Errorf("valid on the snapshots = %v", err)
	}
	for _, q := range []string{"GetRenderSettings", "ListRouteSnapshots"} {
		f.fail = map[string]error{q: errBoom}
		if err := r.CheckTemplate(ctx, 3, "line", "x", "en"); !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", q, err)
		}
	}
	// The cache of parsed templates is emptied when it is full.
	f.fail = map[string]error{}
	for i := range cacheSize + 1 {
		if _, err := r.compile("line", fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.cache) >= cacheSize {
		t.Errorf("cache of %d", len(r.cache))
	}
}

// fakeLinks give every Alert Group a Link rule's link, a runbook and a source, and render a URL template by its
// source; fail makes them fail.
type fakeLinks struct {
	inputs  []links.Input
	fail    error
	profile func(links.DBTX, links.Input, links.Selection) (links.ProfileResult, error)
}

func (f *fakeLinks) EvaluateProfile(_ context.Context, db links.DBTX, in links.Input, selection links.Selection) (links.ProfileResult, error) {
	if f.profile != nil {
		return f.profile(db, in, selection)
	}
	return links.ProfileResult{}, f.fail
}

func (f *fakeLinks) Evaluate(_ context.Context, _ links.DBTX, in links.Input) ([]links.Link, error) {
	f.inputs = append(f.inputs, in)
	return []links.Link{{Kind: links.KindRule, Name: "Logs: @here", URL: "https://logs.example.org/x(1)"},
		{Kind: links.KindRunbook, Name: links.NameRunbook, URL: "https://runbooks.example.org/a"},
		{Kind: links.KindSource, Name: links.NameSource, URL: "https://prometheus.example.org/g"}}, f.fail
}

func (f *fakeLinks) RenderURL(_ context.Context, _ links.DBTX, source string, in links.Input) (string, error) {
	f.inputs = append(f.inputs, in)
	if strings.Contains(source, "fail") {
		return "", &templates.Error{Code: templates.CodeSyntax, Line: 1, Column: 3, Detail: "failed"}
	}
	return source + "|" + in.Data.CommonLabels["cluster"], f.fail
}

// fakeNames are the footer's user with a Mattermost and a Telegram Account link.
type fakeNames struct{ fail, assigneesFail error }

func (f fakeNames) FooterUsers(context.Context, mentions.DBTX, int64) (map[string]mentions.User, error) {
	return map[string]mentions.User{"mattermost:3": {Name: "Alice Smith", Username: "alice.mm"},
		"telegram": {Name: "Alice Smith", ExternalID: "7001"}}, f.fail
}

// AssigneeUsers link ivan (1) in Mattermost and Telegram and petr (2) in Mattermost only.
func (f fakeNames) AssigneeUsers(context.Context, mentions.DBTX, int64) (map[int64]map[string]mentions.User, error) {
	return map[int64]map[string]mentions.User{
		1: {"mattermost:3": {Name: "Ivan", Username: "ivan.mm"}, "telegram": {Name: "Ivan", ExternalID: "7101"}},
		2: {"mattermost:3": {Name: "Petr", Username: "petr.mm"}}}, f.assigneesFail
}

// TestLinksMentionsAndFooters (C-12.FR-1 item 9, C-12.FR-7, C-12.FR-8, C-12.FR-12): the links follow "Open in
// Muster" on one line, a rule's by its neutral name and the others in the message's language; a literal @all of a
// template is neutralized while `mention` leaves a token the layout shows as @all; the footer of each identity space
// where the user has an Account link carries the token of the user, which its adapter writes as a Mention, and the
// display name elsewhere; a link_rule preview renders the URL template.
func TestLinksMentionsAndFooters(t *testing.T) {
	ctx := t.Context()
	f := &fakeQueries{group: source("acknowledged", 2)}
	f.group.Owner = "Alice Smith"
	f.group.Route.RootMessage = ptr(`{{ mention "all" }} and @all {{ mention "group" "db-oncall" }} {{ mention "owner" }}`)
	r := withFake(t, f)
	fl := &fakeLinks{}
	r.links, r.names = fl, fakeNames{}
	src, err := r.Load(ctx, nil, 9)
	if err != nil {
		t.Fatal(err)
	}
	if len(fl.inputs) != 1 || fl.inputs[0].Group != "AGK7M3QX9P2RTA" || fl.inputs[0].Route != "RTAAAAAAAAAAA1" ||
		fl.inputs[0].Data.CommonLabels["owner"] != "@channel" {
		t.Fatalf("link input %+v", fl.inputs)
	}
	rd := r.Root(src, MarkupMarkdown)
	m := rd.Message
	if len(m.Links) != 4 || m.Links[1].Text != "Logs: @\u200bhere" || m.Links[2].Text != "Runbook" ||
		m.Links[3].Text != "Source" {
		t.Fatalf("links %+v", m.Links)
	}
	userToken := templates.MentionToken(templates.Token{Name: FooterUserToken})
	if m.Footer != "Acknowledged by Alice Smith" || m.FooterIn("mattermost:3") != "Acknowledged by "+userToken ||
		m.FooterIn("telegram") != "Acknowledged by "+userToken || m.FooterIn("mattermost:4") != m.Footer ||
		len(m.Footers) != 2 || m.FooterUsers["mattermost:3"].Username != "alice.mm" ||
		m.FooterUsers["telegram"].ExternalID != "7001" {
		t.Errorf("footers %q %v %v", m.Footer, m.Footers, m.FooterUsers)
	}
	mention := func(u mentions.User) string { return "@" + u.Username }
	if f := m.WithFooterIn("mattermost:3", mention); Layout(f, MarkupMarkdown) == Layout(m, MarkupMarkdown) ||
		!strings.Contains(Layout(f, MarkupMarkdown), "\nAcknowledged by @alice.mm\n[Open in Muster]") {
		t.Errorf("mattermost footer\n%s", Layout(f, MarkupMarkdown))
	}
	if tokens := templates.Tokens(m.Body.Text); len(tokens) != 3 || tokens[0].Name != "all" ||
		tokens[1].Group != "db-oncall" || tokens[2].Name != "owner" {
		t.Errorf("tokens %v in %q", tokens, m.Body.Text)
	}
	out := Layout(m, MarkupMarkdown)
	mustKeep(t, out, "@all and @\u200ball @db-oncall @owner",
		"[Open in Muster](https://muster.example.org/alert-groups/AGK7M3QX9P2RTA) · [Logs: @\u200bhere](https://logs.example.org/x%281%29) · [Runbook](https://runbooks.example.org/a) · [Source](https://prometheus.example.org/g)")
	if strings.ContainsAny(out, "") || strings.ContainsAny(m.Text(), "") {
		t.Error("token characters reach the layout")
	}
	mustKeep(t, Layout(m, MarkupHTML), `<a href="https://logs.example.org/x(1)">Logs: @`+"\u200b"+`here</a>`)
	ru := *src
	ru.Route.Language = "ru"
	mustKeep(t, Layout(r.Root(&ru, MarkupPlain).Message, MarkupPlain), "Ранбук https://runbooks.example.org/a",
		"Источник https://prometheus.example.org/g")
	// Alert data cannot forge a token: its token characters are dropped.
	f.group.CommonLabels["team"] = "all"
	f.group.Route.RootMessage = ptr("{{ .CommonLabels.team }}")
	src, _ = r.Load(ctx, nil, 9)
	if body := r.Root(src, MarkupMarkdown).Message.Body.Text; body != "all" {
		t.Errorf("forged token %q", body)
	}
	// Nor can a label name or a fingerprint, in the built-in templates or in the default layout.
	forged := "team\ue000channel\ue002"
	f.group.CommonLabels = map[string]string{forged: "x", "cluster": "prod"}
	f.group.KeyLabels = append(f.group.KeyLabels, forged)
	f.group.KeyValues[forged] = "y"
	f.group.Alerts[0].Fingerprint = "\ue000here\ue002"
	f.group.Alerts[0].Labels[forged] = "z"
	f.group.Route.RootMessage = ptr(BuiltinSource(TemplateRootMessage, "en") + "{{ range .Alerts }}{{ .Fingerprint }}{{ end }}")
	src, _ = r.Load(ctx, nil, 9)
	for _, m := range []Message{r.Root(src, MarkupMarkdown).Message, func() Message {
		def := *src
		def.Route.RootMessage = nil
		return r.Root(&def, MarkupMarkdown).Message
	}()} {
		out := Layout(m, MarkupMarkdown)
		body := ""
		if m.Body != nil {
			body = m.Body.Text
		}
		if tk := templates.Tokens(body); len(tk) != 0 || strings.Contains(out, "@channel") ||
			strings.Contains(out, "@here") || strings.ContainsAny(out, "\ue000\ue001\ue002") {
			t.Errorf("forged tokens %v in %q", tk, out)
		}
	}
	// A line template is neutralized the same way.
	f.group.Route.RootMessage, f.group.Route.Line = nil, ptr("@here {{ .Labels.pod }}")
	src, _ = r.Load(ctx, nil, 9)
	if line := r.Root(src, MarkupMarkdown).Message.AlertsLine.Lines[0].Text; line != "@\u200bhere p1" {
		t.Errorf("line %q", line)
	}
	// Failing links or names fail the load.
	fl.fail = errBoom
	if _, err := r.Load(ctx, nil, 9); !errors.Is(err, errBoom) {
		t.Errorf("failing links: %v", err)
	}
	fl.fail, r.names = nil, fakeNames{fail: errBoom}
	if _, err := r.Load(ctx, nil, 9); !errors.Is(err, errBoom) {
		t.Errorf("failing names: %v", err)
	}
	r.names = nil
	// The preview of a URL template, against the example and against a Stored Snapshot.
	res, err := r.Preview(ctx, PreviewRequest{Kind: TemplateLinkRule, Template: "https://x/{{ .Labels.cluster }}"})
	if err != nil || !res.Valid || res.Output != "https://x/{{ .Labels.cluster }}|prod" || res.Format != "" ||
		res.Sample != SampleExample {
		t.Errorf("link preview %+v %v", res, err)
	}
	f.snapshots = [][]byte{webhook("a")}
	res, _ = r.Preview(ctx, PreviewRequest{Kind: TemplateLinkRule, Template: "fail", SnapshotID: "SS000000000000"})
	if res.Valid || len(res.Errors) != 1 || res.Errors[0].Line != 1 || res.Sample != SampleStoredSnapshot {
		t.Errorf("failing link preview %+v", res)
	}
	// A root_message preview of a sample shows the sample's links.
	fl.inputs = nil
	res, err = r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, SnapshotID: "SS000000000000"})
	if err != nil || !strings.Contains(res.Output, "[Runbook](https://runbooks.example.org/a)") || len(fl.inputs) != 1 {
		t.Errorf("root preview %+v %v", res, err)
	}
	fl.fail = errBoom
	if _, err := r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, SnapshotID: "SS000000000000"}); err == nil {
		t.Error("failing links fail the preview")
	}
	r.links = nil
	if _, err := r.Preview(ctx, PreviewRequest{Kind: TemplateLinkRule, Template: "x"}); !errors.Is(err,
		ErrUnsupportedKind) {
		t.Errorf("no links: %v", err)
	}
	// The preview of an outgoing webhook request template renders the data unescaped through the RequestPreviewer.
	if _, err := r.Preview(ctx, PreviewRequest{Kind: TemplateWebhookRequest, Template: "x"}); !errors.Is(err,
		ErrUnsupportedKind) {
		t.Errorf("no request previewer: %v", err)
	}
	fl.fail = nil
	r.SetRequests(fakeRequests{})
	res, err = r.Preview(ctx, PreviewRequest{Kind: TemplateWebhookRequest, Template: "#{{ .AlertGroup.Number }}"})
	if err != nil || !res.Valid || res.Output != "#{{ .AlertGroup.Number }}|1|HighErrorRate" || res.Format != "" ||
		res.Source != "#{{ .AlertGroup.Number }}" {
		t.Errorf("request preview %+v %v", res, err)
	}
	res, _ = r.Preview(ctx, PreviewRequest{Kind: TemplateWebhookRequest, Template: "fail"})
	if res.Valid || len(res.Errors) != 1 || res.Errors[0].Line != 3 {
		t.Errorf("failing request preview %+v", res)
	}
	if Neutralize(Neutralize("a@b @@")) != "a@\u200bb @\u200b@\u200b" {
		t.Error("neutralizing twice changes nothing")
	}
}

// fakeRequests previews a request template as its source, the sample's number and its first Alert's alertname, raw;
// "fail" fails at line 3.
type fakeRequests struct{}

func (fakeRequests) PreviewRequest(src string, d templates.Data) (string, error) {
	if src == "fail" {
		return "", &templates.Error{Code: templates.CodeSyntax, Line: 3, Detail: "failed"}
	}
	return src + "|" + strconv.FormatInt(d.AlertGroup.Number, 10) + "|" + d.Alerts[0].Labels["alertname"], nil
}

// TestAckTimeoutNotice is C-17.FR-2, C-12.FR-4 and C-12.FR-6 for the ack timeout notice: the built-in template in the
// Route's language, or the Route's ack_timeout_notice template run in the sandbox on the Alert Group with its Alerts,
// its data escaped for the markup of the Destination, and only links — "Open in Muster" and the Alert Group's links —
// without buttons; a failing Route template gives way to the built-in one, is reported with its detail, sets the
// Route's template error and counts muster_template_errors_total{template="ack_timeout_notice"} once the transaction
// committed; a Route template that renders again clears the error.
func TestAckTimeoutNotice(t *testing.T) {
	f := &fakeQueries{group: source("firing", 2)}
	f.group.Title = "Pod_Down"
	r := withFake(t, f)
	ctx := t.Context()
	notice := func(markup Markup) (Message, []string, []func(context.Context)) {
		t.Helper()
		var fallbacks []string
		var after []func(context.Context)
		m, err := r.Reply(ctx, nil, 9, ReplyInput{Event: EventAckTimeout, Seq: 3, Markup: markup,
			After:    func(f func(context.Context)) { after = append(after, f) },
			Fallback: func(d string) { fallbacks = append(fallbacks, d) }})
		if err != nil {
			t.Fatal(err)
		}
		return m, fallbacks, after
	}
	m, fallbacks, after := notice("")
	if m.Kind != KindReply || m.Body == nil || m.Body.Text != "Nobody has acknowledged #12 Pod_Down yet." ||
		m.Body.Markup != MarkupPlain || len(m.Buttons) != 0 || len(m.Links) == 0 ||
		m.Links[0].URL != "https://muster.example.org/alert-groups/AGK7M3QX9P2RTA" || len(fallbacks) != 0 ||
		len(after) != 1 {
		t.Errorf("built-in = %+v, fallbacks %v", m, fallbacks)
	}
	f.group.Route.Language = "ru"
	if m, _, _ := notice(MarkupMarkdown); m.Body.Text != "Группу алертов #12 Pod\\_Down ещё никто не подтвердил." ||
		m.Body.Markup != MarkupMarkdown {
		t.Errorf("ru markdown = %q", m.Body.Text)
	}
	f.group.Route.Language = "en"
	f.group.Route.AckTimeoutNotice = ptr(`{{ len .Alerts }} alerts of {{ .AlertGroup.Title }} wait`)
	if m, _, _ := notice(MarkupHTML); m.Body.Text != "2 alerts of Pod_Down wait" {
		t.Errorf("route template = %q", m.Body.Text)
	}
	f.group.Route.AckTimeoutNotice = ptr(`{{ env "HOME" }}`)
	before := metrics.TemplateErrors.With("RTAAAAAAAAAAA1", "", TemplateAckTimeoutNotice).Get()
	m, fallbacks, after = notice(MarkupPlain)
	if m.Body.Text != "Nobody has acknowledged #12 Pod_Down yet." || len(fallbacks) != 1 ||
		!strings.HasPrefix(fallbacks[0], "ack_timeout_notice template failed: ") || f.routeErr != TemplateAckTimeoutNotice {
		t.Errorf("failing = %q, fallbacks %v, route error %q", m.Body.Text, fallbacks, f.routeErr)
	}
	if metrics.TemplateErrors.With("RTAAAAAAAAAAA1", "", TemplateAckTimeoutNotice).Get() != before {
		t.Error("counted before the commit")
	}
	for _, a := range after {
		a(ctx)
	}
	if metrics.TemplateErrors.With("RTAAAAAAAAAAA1", "", TemplateAckTimeoutNotice).Get() != before+1 {
		t.Error("not counted after the commit")
	}
	// Without After the counter runs at once; a template that renders again clears the error.
	if _, err := r.Reply(ctx, nil, 9, ReplyInput{Event: EventAckTimeout}); err != nil ||
		metrics.TemplateErrors.With("RTAAAAAAAAAAA1", "", TemplateAckTimeoutNotice).Get() != before+2 {
		t.Errorf("without after = %v", err)
	}
	f.group.Route.ErrorTemplate = TemplateAckTimeoutNotice
	f.group.Route.AckTimeoutNotice = ptr(`late`)
	if m, _, _ := notice(MarkupPlain); m.Body.Text != "late" || f.routeErr != "" {
		t.Errorf("recovered = %q, route error %q", m.Body.Text, f.routeErr)
	}
	for _, q := range []string{"GetRenderGroup", "ListRenderAlerts", "SetTemplateError"} {
		f.fail = map[string]error{q: errBoom}
		f.routeErr, f.group.Route.ErrorTemplate = "", ""
		f.group.Route.AckTimeoutNotice = ptr(`{{ env "HOME" }}`)
		if _, err := r.Reply(ctx, nil, 9, ReplyInput{Event: EventAckTimeout}); !errors.Is(err, errBoom) {
			t.Errorf("%s failing = %v", q, err)
		}
	}
	f.fail = map[string]error{}
	if _, err := r.Reply(ctx, nil, 99, ReplyInput{Event: EventAckTimeout}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown group = %v", err)
	}
}

// TestReminderReply is C-17.FR-4 and C-17.FR-5 on the messages: a Reminder names the Owner — "Reminder: {user}, are
// you still on it?" — with the buttons "Still on it" and "Unack", whose action ids of the subject reply name the Alert
// Group and are signed with the active key; auto_unacknowledged gives its reason and notices_missed how many notices
// were missed, without buttons, in English and Russian. The Owner named is the one the Reminder's Timeline entry
// mentions, not whoever owns the Alert Group when the reply is prepared. Without a Keyring, or when signing fails, the
// Reminder goes without buttons.
func TestReminderReply(t *testing.T) {
	f := &fakeQueries{group: source("acknowledged", 1), entry: dbgen.GetReplyEntryRow{MissedCount: 3}}
	f.group.Owner = "Bob"
	r := withFake(t, f)
	for _, c := range []struct {
		lang, event, want string
		labels            []string
	}{
		{"en", EventReminder, "Reminder: Bob, are you still on it?", []string{"Still on it", "Unack"}},
		{"ru", EventReminder, "Напоминание: Bob, вы ещё работаете над этим?",
			[]string{"Ещё работаю", "Снять подтверждение"}},
		{"en", EventAutoUnacknowledged, "The acknowledgement was released: nobody answered the Reminders.", nil},
		{"en", EventNoticesMissed, "3 notices were missed while Muster was unavailable.", nil},
		{"ru", EventNoticesMissed, "Пока Muster был недоступен, пропущено 3 уведомления.", nil},
	} {
		f.group.Route.Language = c.lang
		m, err := r.Reply(t.Context(), nil, 9, ReplyInput{Event: c.event, Seq: 5})
		if err != nil || strings.Join(m.Lines, "\n") != c.want || len(m.Buttons) != len(c.labels) || m.Body != nil {
			t.Errorf("%s %s = %q %+v %v", c.lang, c.event, m.Lines, m.Buttons, err)
			continue
		}
		for i, b := range m.Buttons {
			cmd := []string{buttons.CommandStillOnIt, buttons.CommandUnacknowledge}[i]
			a, err := buttons.Verify(fakeKeys{}, b.ActionID, b.KeyID)
			if b.Label != c.labels[i] || b.Command != cmd || b.KeyID != "k-0123456789abcdef" || err != nil ||
				a != (buttons.Action{Subject: buttons.SubjectReply, PublicID: "AGK7M3QX9P2RTA", Command: cmd}) {
				t.Errorf("%s button %d = %+v, %+v %v", c.lang, i, b, a, err)
			}
		}
	}
	f.group.Route.Language = "en"
	f.entry.OwnerName = "Carol"
	if m, err := r.Reply(t.Context(), nil, 9, ReplyInput{Event: EventReminder, Seq: 5}); err != nil ||
		strings.Join(m.Lines, "\n") != "Reminder: Carol, are you still on it?" {
		t.Errorf("owner of the entry = %q %v", m.Lines, err)
	}
	for _, k := range []buttons.Keys{nil, failingKeys{}} {
		r.keys = k
		if m, err := r.Reply(t.Context(), nil, 9, ReplyInput{Event: EventReminder, Seq: 5}); err != nil ||
			m.Buttons == nil || len(m.Buttons) != 0 {
			t.Errorf("keys %v: buttons %+v %v", k, m.Buttons, err)
		}
	}
	r.keys = fakeKeys{}
	f.fail = map[string]error{"GetReplyEntry": errBoom}
	if _, err := r.Reply(t.Context(), nil, 9, ReplyInput{Event: EventReminder, Seq: 5}); !errors.Is(err, errBoom) {
		t.Errorf("a failing read = %v", err)
	}
}

// failingKeys cannot sign: a Keyring without an active key.
type failingKeys struct{ fakeKeys }

func (failingKeys) Sign(keyring.Purpose, []byte) ([]byte, string, error) {
	return nil, "", keyring.ErrNoActiveKey
}

// TestAttachedLine is C-37.FR-10 and C-37.AC-1: the Root message of an attached Alert Group, read as delivery reads it,
// is in a messenger one line, "Attached to #1287 PostgresPrimaryDown" in the language of its Route, linked to the main
// Alert Group's page, with no heading, status, colour, fields, text, labels, Alerts, footer or buttons and without its
// Route's templates, which neither run nor are settled, so that a status it follows changes nothing of it; in
// CommonMark, a bridge's, it keeps the number, title and status its layout requires, with the line as its one notice
// and "Open #1287 in Muster" as its one link. It is marked Attached in every markup.
func TestAttachedLine(t *testing.T) {
	f := &fakeQueries{group: source("acknowledged", 3)}
	f.group.Number, f.group.Title, f.group.Owner = 1288, "CheckoutLatencyHigh", "Ivan"
	f.group.AttachedTo = &MainRef{PublicID: "AGMAIN00000001", Number: 1287, Title: "PostgresPrimaryDown"}
	f.group.Route.RootMessage = ptr("{{ .AlertGroup.Title }} by its template")
	f.group.Route.Layout = &LayoutSettings{ShowSummary: true}
	r := withFake(t, f)
	const mainURL = "https://muster.example.org/alert-groups/AGMAIN00000001"
	for _, c := range []struct{ lang, word, line, link string }{
		{"en", "Acknowledged", "Attached to #1287 PostgresPrimaryDown", "Open #1287 in Muster"},
		{"ru", "Подтверждена", "Присоединена к #1287 PostgresPrimaryDown", "Открыть #1287 в Muster"},
	} {
		f.group.Route.Language = c.lang
		src, err := r.Load(t.Context(), nil, 9)
		if err != nil || src.AttachedTo == nil || src.AttachedTo.Number != 1287 {
			t.Fatalf("load %+v %v", src, err)
		}
		for _, mk := range []Markup{MarkupMarkdown, MarkupHTML, MarkupMrkdwn, MarkupPlain} {
			rd := r.Root(src, mk)
			m := rd.Message
			if !m.Attached || m.Kind != KindRoot || m.Heading != nil || m.StatusWord != "" || m.Colour != "" ||
				len(m.Notices) != 0 || len(m.Lines) != 0 || !slices.Equal(m.Links, []Link{{Text: c.line, URL: mainURL}}) ||
				len(m.Buttons) != 0 || m.Buttons == nil || len(m.Fields) != 0 || m.Summary != "" || m.Body != nil ||
				m.AlertsLine != nil || m.Footer != "" || m.Owner != "" || len(m.SnoozeSeconds) != 0 ||
				rd.Failure != nil || len(rd.Rendered) != 0 || rd.KeyID != "" {
				t.Errorf("%s %s: %+v", c.lang, mk, rd)
			}
			// The status it follows changes nothing of it, so no edit comes of it (C-37.FR-7).
			for _, status := range []string{ColourFiring, ColourSnoozed} {
				other := *src
				other.Status = status
				a, _ := json.Marshal(m)
				b, _ := json.Marshal(r.Root(&other, mk).Message)
				if string(a) != string(b) {
					t.Errorf("%s %s: %s changes the line: %s, %s", c.lang, mk, status, a, b)
				}
			}
		}
		rd := r.Root(src, MarkupCommonMark)
		m := rd.Message
		if !m.Attached || m.Heading == nil || m.Heading.Number != 1288 || m.Heading.Title != "CheckoutLatencyHigh" ||
			m.Heading.URL != "https://muster.example.org/alert-groups/AGK7M3QX9P2RTA" || m.StatusWord != c.word ||
			m.Colour != ColourAcknowledged || !slices.Equal(m.Notices, []string{c.line}) ||
			!slices.Equal(m.Links, []Link{{Text: c.link, URL: mainURL}}) || len(m.Buttons) != 0 ||
			len(m.Fields) != 0 || m.Body != nil || m.Owner != "" || len(m.SnoozeSeconds) != 0 || rd.Failure != nil {
			t.Errorf("%s commonmark: %+v", c.lang, rd)
		}
		l := LayoutOf(m)
		if !HasLayout(m) || l.Number != 1288 || !slices.Equal(l.Notices, []string{c.line}) || len(l.Links) != 1 ||
			len(l.Fields) != 0 || len(l.Labels) != 0 || l.Alerts != nil || l.Owner != nil || len(l.Assignees) != 0 ||
			l.Summary != "" || l.StatusWord != c.word {
			t.Errorf("%s: layout %+v", c.lang, l)
		}
	}
	f.group.Route.Language = "en"
	src, _ := r.Load(t.Context(), nil, 9)
	for mk, want := range map[Markup]string{
		MarkupMarkdown: "[Attached to #1287 PostgresPrimaryDown](" + mainURL + ")",
		MarkupHTML:     `<a href="` + mainURL + `">Attached to #1287 PostgresPrimaryDown</a>`,
		MarkupMrkdwn:   "<" + mainURL + "|Attached to #1287 PostgresPrimaryDown>",
	} {
		if got := Layout(r.Root(src, mk).Message, mk); got != want {
			t.Errorf("%s %q", mk, got)
		}
	}
	plain := r.Root(src, MarkupPlain).Message
	if b, _ := json.Marshal(plain); !strings.Contains(string(b), `"attached":true`) {
		t.Errorf("the desired state %s", b)
	}
	f.group.AttachedTo = nil
	src, _ = r.Load(t.Context(), nil, 9)
	if m := r.Root(src, MarkupPlain).Message; m.Attached || m.Body == nil {
		t.Errorf("living on its own: %+v", m)
	} else if b, _ := json.Marshal(m); strings.Contains(string(b), `"attached"`) {
		t.Errorf("the desired state of an alert group on its own %s", b)
	}
}

// TestMainAndResolvedWith is C-37.FR-11 and C-37.FR-6 in the Root message: an open main Alert Group has the notice
// "Attached: #1288, #1290", at most five numbers and then "+{K} more" with the Russian plural, without links, beside its
// own layout and buttons; a resolved one has none; one that its main Alert Group's resolve resolved has "Resolved with
// #1287" in the Root message of its resolved status.
func TestMainAndResolvedWith(t *testing.T) {
	r := newRenderer(t)
	notices := func(s *Source) []string {
		t.Helper()
		return r.Root(s, MarkupMarkdown).Message.Notices
	}
	main := func(status, lang string, numbers []int64, count int64) *Source {
		s := source(status, 3)
		s.Route.Language, s.AttachedNumbers, s.AttachedCount = lang, numbers, count
		return s
	}
	for _, c := range []struct {
		lang    string
		numbers []int64
		count   int64
		want    string
	}{
		{"en", []int64{1288, 1290}, 2, "Attached: #1288, #1290"},
		{"en", []int64{1288}, 1, "Attached: #1288"},
		{"en", []int64{2, 3, 4, 5, 6}, 7, "Attached: #2, #3, #4, #5, #6 +2 more"},
		{"en", []int64{2, 3, 4, 5, 6}, 6, "Attached: #2, #3, #4, #5, #6 +1 more"},
		{"ru", []int64{1288, 1290}, 2, "Присоединённые: #1288, #1290"},
		{"ru", []int64{2, 3, 4, 5, 6}, 6, "Присоединённые: #2, #3, #4, #5, #6 и ещё 1 группа"},
		{"ru", []int64{2, 3, 4, 5, 6}, 8, "Присоединённые: #2, #3, #4, #5, #6 и ещё 3 группы"},
		{"ru", []int64{2, 3, 4, 5, 6}, 10, "Присоединённые: #2, #3, #4, #5, #6 и ещё 5 групп"},
		{"ru", []int64{2, 3, 4, 5, 6, 7}, 7, "Присоединённые: #2, #3, #4, #5, #6 и ещё 2 группы"},
	} {
		s := main("firing", c.lang, c.numbers, c.count)
		m := r.Root(s, MarkupMarkdown).Message
		if got := m.Notices; len(got) == 0 || got[len(got)-1] != c.want || m.Attached || len(m.Buttons) == 0 {
			t.Errorf("%s %v of %d: %q", c.lang, c.numbers, c.count, got)
		}
	}
	if got := notices(main("acknowledged", "en", []int64{1288}, 1)); !slices.Contains(got, "Attached: #1288") {
		t.Errorf("acknowledged %q", got)
	}
	if got := notices(main("resolved", "en", []int64{1288}, 1)); slices.ContainsFunc(got, func(n string) bool {
		return strings.HasPrefix(n, "Attached")
	}) {
		t.Errorf("resolved %q", got)
	}
	if got := notices(main("firing", "en", nil, 0)); slices.ContainsFunc(got, func(n string) bool {
		return strings.HasPrefix(n, "Attached")
	}) {
		t.Errorf("none attached %q", got)
	}
	for lang, want := range map[string]string{"en": "Resolved with #1287", "ru": "Закрыта вместе с #1287"} {
		s := source("resolved", 3)
		s.Route.Language, s.ResolvedWith, s.ResolvedByKind, s.ResolvedBy = lang, 1287, "user", "Ivan"
		m := r.Root(s, MarkupMarkdown).Message
		if len(m.Notices) == 0 || m.Notices[0] != want || m.Attached || m.StatusWord == "" {
			t.Errorf("%s resolved with %q", lang, m.Notices)
		}
	}
	if got := notices(source("resolved", 3)); slices.ContainsFunc(got, func(n string) bool {
		return strings.HasPrefix(n, "Resolved with")
	}) {
		t.Errorf("resolved on its own %q", got)
	}
}

// TestAttachReplies is the Thread replies of Attach and Detach (C-37.FR-10) in both languages: by a User's login, by a
// Service account's name, the Detach of the system when the main Alert Group resolved by itself, and a main Alert Group
// gone from the summary rows.
func TestAttachReplies(t *testing.T) {
	f := &fakeQueries{group: source("acknowledged", 3)}
	r := withFake(t, f)
	reply := func(lang, event string, e dbgen.GetReplyEntryRow) string {
		t.Helper()
		f.group.Route.Language, f.entry = lang, e
		m, err := r.Reply(t.Context(), nil, 9, ReplyInput{Event: event, Seq: 4})
		if err != nil || m.Kind != KindReply || len(m.Buttons) != 0 || m.Buttons == nil {
			t.Fatalf("%s: %+v %v", event, m, err)
		}
		return strings.Join(m.Lines, "\n")
	}
	ivan := dbgen.GetReplyEntryRow{OtherNumber: 1287, ActorKind: "user", ActorLogin: "ivan"}
	robot := dbgen.GetReplyEntryRow{OtherNumber: 1287, ActorKind: "service_account", ActorLogin: "deploy bot"}
	system := dbgen.GetReplyEntryRow{OtherNumber: 1287, ActorKind: "system", Reason: "#1287 resolved by itself"}
	zw := string(rune(0x200b)) // the zero-width space that neutralizes an `@`
	for _, c := range []struct {
		lang, event string
		e           dbgen.GetReplyEntryRow
		want        string
	}{
		// The login is text, its `@` neutralized as every value is: the reply mentions nobody (C-37.FR-7).
		{"en", EventAttached, ivan, "Attached to #1287 by @" + zw + "ivan; it follows the status of #1287."},
		{"ru", EventAttached, ivan, "Присоединена к #1287 (@" + zw + "ivan); теперь она следует за статусом #1287."},
		{"en", EventAttached, robot, "Attached to #1287 by deploy bot; it follows the status of #1287."},
		{"en", EventDetached, ivan, "Detached from #1287 by @" + zw + "ivan"},
		{"ru", EventDetached, ivan, "Отсоединена от #1287 (@" + zw + "ivan)"},
		{"en", EventDetached, system, "Detached from #1287: #1287 resolved by itself"},
		{"ru", EventDetached, system, "Отсоединена от #1287: #1287 закрылась сама"},
		{"en", EventAttached, dbgen.GetReplyEntryRow{}, "Attached to a main Alert Group; it follows its status."},
		{"en", EventDetached, dbgen.GetReplyEntryRow{}, "Detached from its main Alert Group"},
		{"ru", EventDetached, dbgen.GetReplyEntryRow{}, "Отсоединена от основной группы алертов"},
	} {
		if got := reply(c.lang, c.event, c.e); got != c.want {
			t.Errorf("%s %s %+v = %q", c.lang, c.event, c.e, got)
		}
	}
	f.fail = map[string]error{"GetReplyEntry": errBoom}
	if _, err := r.Reply(t.Context(), nil, 9, ReplyInput{Event: EventDetached}); !errors.Is(err, errBoom) {
		t.Errorf("a failed read = %v", err)
	}
}

// TestDoneFor is the private answer to a press whose Command attached Alert Groups followed (C-37.FR-11, journal
// D764), with the Russian plural, the Takeover's own word, and Done without attached Alert Groups.
func TestDoneFor(t *testing.T) {
	for _, c := range []struct {
		lang, command string
		takeover      bool
		attached      int
		want          string
	}{
		{"en", buttons.CommandAcknowledge, false, 1, "Acknowledged #1287 and 1 attached Alert Group"},
		{"en", buttons.CommandAcknowledge, false, 2, "Acknowledged #1287 and 2 attached Alert Groups"},
		{"en", buttons.CommandAcknowledge, true, 1, "Took over #1287 and 1 attached Alert Group"},
		{"en", buttons.CommandResolve, true, 3, "Resolved #1287 and 3 attached Alert Groups"},
		{"en", buttons.CommandUnacknowledge, false, 1, "Unacknowledged #1287 and 1 attached Alert Group"},
		{"en", buttons.CommandSnooze, false, 1, "Snoozed #1287 and 1 attached Alert Group"},
		{"en", buttons.CommandUnsnooze, false, 1, "Unsnoozed #1287 and 1 attached Alert Group"},
		{"ru", buttons.CommandAcknowledge, false, 1, "Подтверждены: #1287 и 1 присоединённая группа алертов"},
		{"ru", buttons.CommandAcknowledge, false, 3, "Подтверждены: #1287 и 3 присоединённые группы алертов"},
		{"ru", buttons.CommandAcknowledge, false, 5, "Подтверждены: #1287 и 5 присоединённых групп алертов"},
		{"ru", buttons.CommandAcknowledge, false, 21, "Подтверждены: #1287 и 21 присоединённая группа алертов"},
		{"ru", buttons.CommandAcknowledge, true, 2, "Перехвачены: #1287 и 2 присоединённые группы алертов"},
		{"ru", buttons.CommandSnooze, false, 11, "Отложены: #1287 и 11 присоединённых групп алертов"},
		{"en", buttons.CommandAcknowledge, false, 0, "Done: Acknowledge"},
		{"ru", buttons.CommandStillOnIt, false, 0, "Готово: Ещё работаю"},
	} {
		if got := DoneFor(c.lang, c.command, c.takeover, 1287, c.attached); got != c.want {
			t.Errorf("%s %s takeover %v with %d = %q", c.lang, c.command, c.takeover, c.attached, got)
		}
	}
}

// TestDone: the answer to a press whose Command ran names the Command in the language, "Still on it" included.
func TestDone(t *testing.T) {
	for _, c := range []struct{ lang, command, want string }{
		{"en", buttons.CommandStillOnIt, "Done: Still on it"},
		{"ru", buttons.CommandStillOnIt, "Готово: Ещё работаю"},
		{"en", buttons.CommandUnacknowledge, "Done: Unacknowledge"},
		{"ru", buttons.CommandAcknowledge, "Готово: Подтвердить"},
	} {
		if got := Done(c.lang, c.command); got != c.want {
			t.Errorf("%s %s = %q", c.lang, c.command, got)
		}
	}
}

// TestButtonStyleNotStored: a button's style hint is buttons.StyleOf of its Command, and the JSON of a rendered Root
// message — the Desired state's payload and the input of its hash — has no style, so the styles change no Desired
// state.
func TestButtonStyleNotStored(t *testing.T) {
	out := newRenderer(t).Root(source("firing", 3), MarkupPlain)
	m := out.Message
	if out.Failure != nil || len(m.Buttons) != 7 {
		t.Fatalf("root %+v", out)
	}
	want := []buttons.Style{buttons.StylePrimary, buttons.StyleSuccess, buttons.StyleNeutral, buttons.StyleNeutral,
		buttons.StyleNeutral, buttons.StyleNeutral, buttons.StyleNeutral}
	for i, b := range m.Buttons {
		if b.Style() != want[i] || b.Style() != buttons.StyleOf(b.Command) {
			t.Errorf("button %d %s = %s, want %s", i, b.Command, b.Style(), want[i])
		}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var stored struct {
		Buttons []map[string]any `json:"buttons"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil || len(stored.Buttons) != 7 ||
		strings.Contains(string(raw), `"style"`) {
		t.Errorf("stored %s: %v", raw, err)
	}
	for i, b := range stored.Buttons {
		if _, ok := b["style"]; ok || b["command"] != m.Buttons[i].Command {
			t.Errorf("stored button %d = %v", i, b)
		}
	}
}

// TestLayoutCommonMark is C-22.FR-4 and C-29.FR-1 on the renderer: the default Root message in CommonMark is one block
// per item — the heading with the status word, the fields joined by hard line breaks, the summary, the description,
// the key labels and the Alerts line with resolved ones struck through — with alert data escaped for CommonMark and
// `@` neutralized; a Route's root_message and line templates write CommonMark around alert data escaped for it; the
// label sections of the Fallback template are block quotes of bold names; text lines, distinct values, links — still
// before the notices and the footer, where L1 put them, until the Bridge protocol carries the layout — notices and
// buttons have their blocks too.
func TestLayoutCommonMark(t *testing.T) {
	r := newRenderer(t)
	src := source("acknowledged", 3)
	src.Owner, src.ReopenCount = "Alice", 2
	for i := range src.Alerts {
		src.Alerts[i].Labels["team"] = "web_*ops*"
	}
	out := r.Root(src, MarkupCommonMark)
	want := strings.Join([]string{
		"[#12 PodDown](https://muster.example.org/alert-groups/AGK7M3QX9P2RTA) — 🟠 Acknowledged",
		"Severity: critical\\\nRoute: db\\\nTeams: payments\\\nStarted: 2026-10-04 14:05 UTC",
		"Pods are down",
		"The pods of the shop do not answer.",
		"namespace=shop · team=web\\_\\*ops\\* · cluster=prod",
		"pod: p1, p3, ~~p2~~",
		"[Open in Muster](https://muster.example.org/alert-groups/AGK7M3QX9P2RTA)",
		"🔁 Reopened ×2",
		"Acknowledged by Alice",
		"\\[Unack\\] \\[Resolve\\] \\[Snooze 1 h\\] \\[Snooze 4 h\\] \\[Snooze 24 h\\] \\[Until tomorrow 09:00\\] " +
			"\\[Until Monday 09:00\\]",
	}, "\n\n")
	if got := Layout(out.Message, MarkupCommonMark); out.Failure != nil || got != want {
		t.Errorf("layout\n%s\nwant\n%s", got, want)
	}

	// A line template writes CommonMark around escaped alert data; resolved lines are struck through, trimmed.
	src = source("firing", 3)
	src.Alerts[0].Labels["pod"] = "<p1>"
	src.Route.Line = ptr(`{{ .Labels.pod }} *on* {{ .Labels.cluster }} `)
	out = r.Root(src, MarkupCommonMark)
	if l := out.Message.AlertsLine.Lines; out.Failure != nil || len(l) != 3 || l[0].Text != `\<p1\> *on* prod ` ||
		l[0].Markup != MarkupCommonMark {
		t.Fatalf("line template %+v", out)
	}
	mustKeep(t, Layout(out.Message, MarkupCommonMark), "\n\n- \\<p1\\> *on* prod \n- p3 *on* prod \n- ~~p2 *on* prod~~\n\n")

	// A later line of alert data, indented by spaces or a tab, stays text inside its paragraph or list item: no
	// heading, nested list, ordered list or setext underline forms, from the Alerts line or from a line template.
	src = source("firing", 4)
	src.Alerts[0].Labels["pod"] = "a\n    # head"
	src.Alerts[1].Labels["pod"] = "b\n\t- x"
	src.Alerts[2].Labels["pod"] = "c\n    1. x"
	src.Alerts[3].Labels["pod"] = "d\n    ==="
	out = r.Root(src, MarkupCommonMark)
	mustKeep(t, Layout(out.Message, MarkupCommonMark),
		"\n\npod: a\n    \\# head, c\n    1\\. x, d\n    \\===, ~~b\n\t\\- x~~\n\n")
	src.Route.Line = ptr(`{{ .Annotations.description }}`)
	src.Alerts[0].Annotations["description"] = "x\n\t# y\n  \t1) z"
	src.Alerts[1].Annotations["description"] = "w"
	out = r.Root(src, MarkupCommonMark)
	mustKeep(t, Layout(out.Message, MarkupCommonMark), "\n\n- x\n\t\\# y\n  \t1\\) z\n- ")

	// A blank line of alert data starts no indented code block and ends no block quote: the rest of the value continues
	// its paragraph, the summary and the description, the key labels, the Alerts line and the quoted labels of the
	// Fallback template, from the default layout or from a line template.
	src = source("firing", 3)
	src.Alerts[0].Labels["pod"] = "a\n\n      code *x*"
	src.Summary, src.Description = "sum\n\n    code", "desc\n \t\n\nrest *x*"
	src.Route.MessageLabels = []string{"zone"}
	for i := range src.Alerts {
		src.Alerts[i].Labels["zone"] = "z\n\n    code"
	}
	out = r.Root(src, MarkupCommonMark)
	mustKeep(t, Layout(out.Message, MarkupCommonMark), "\n\nsum\n    code\n\ndesc\nrest \\*x\\*\n\n",
		"\n\nzone=z\n    code\n\n", "\n\npod: a\n      code \\*x\\*, p3, ~~p2~~\n\n")
	fallback := Message{Language: "en", CommonLabels: []Label{{Name: "team", Value: "web\n \t\n\nrest *x*"},
		{Name: "zone", Value: "z"}}}
	mustKeep(t, Layout(fallback, MarkupCommonMark), "> **team** web\nrest \\*x\\*\\\n> **zone** z")
	src.Route.Line = ptr(`{{ .Annotations.description }}`)
	src.Alerts[0].Annotations["description"] = "\n\n\tcode"
	src.Alerts[1].Annotations["description"] = "w"
	out = r.Root(src, MarkupCommonMark)
	mustKeep(t, Layout(out.Message, MarkupCommonMark), "\n\n- code\n- ")

	// A root_message template replaces the body; its Mention tokens show as `@` names.
	src = source("firing", 1)
	src.CommonLabels["team"] = "web_ops"
	src.Route.RootMessage = ptr("**{{ .AlertGroup.Title }}** for {{ .CommonLabels.team }} " +
		templates.MentionToken(templates.Token{Name: templates.MentionAll}) + "\n")
	out = r.Root(src, MarkupCommonMark)
	if b := out.Message.Body; out.Failure != nil || b == nil || b.Markup != MarkupCommonMark ||
		!strings.HasPrefix(b.Text, "**PodDown** for web\\_ops ") {
		t.Fatalf("root template %+v", out)
	}
	mustKeep(t, Layout(out.Message, MarkupCommonMark), "\n\n**PodDown** for web\\_ops @all\n\n")

	// The other sections: a label without a value, a padded summary, distinct values above message.alerts_listed and
	// the full list, text lines, a link with a space and parentheses, a link without a URL and the notices.
	m := Message{Kind: KindReply, Language: "en", Colour: ColourFiring, Buttons: []Button{},
		CommonLabels: []Label{{Name: "empty"}}, Summary: "  padded  ",
		Alerts: &AlertList{Lines: nil, Distinct: []Distinct{{Label: "pod", Values: []string{"p1", "p_2"}, More: 3},
			{Label: "zone", Values: []string{"a"}}}, FullList: &Link{Text: "Full list in Muster",
			URL: "https://muster.example.org/a b(1)"}},
		Lines:   []string{"New alerts (2):", "", "# not a heading"},
		Links:   []Link{{Text: "Runbook", URL: "https://runbooks.example.org/x"}, {Text: "no_url"}},
		Notices: []string{"⚠ one", "* two"}}
	want = strings.Join([]string{
		"> **empty**",
		"*padded*",
		"pod: p1, p\\_2 +3 more\\\nzone: a",
		"[Full list in Muster](https://muster.example.org/a%20b%281%29)",
		"New alerts (2):\\\n\\# not a heading",
		"[Runbook](https://runbooks.example.org/x) · no\\_url",
		"⚠ one",
		"\\* two",
	}, "\n\n")
	if got := Layout(m, MarkupCommonMark); got != want {
		t.Errorf("sections\n%s\nwant\n%s", got, want)
	}
	// Alert lines win over the distinct values; an empty resolved line and a blank summary leave nothing, and a heading
	// without a colour or a URL is its text.
	m = Message{Colour: "unknown", Summary: " ", Heading: &Heading{Number: 3, Title: "-x"},
		Alerts: &AlertList{Lines: []AlertLine{{Text: " ", Resolved: true}, {Text: "a"}},
			Distinct: []Distinct{{Label: "pod", Values: []string{"p1"}}}}}
	if got := Layout(m, MarkupCommonMark); got != "#3 \\-x\n\n- a" {
		t.Errorf("lines over distinct values %q", got)
	}
}

// TestPreviewCommonMark is C-22.FR-4 for previewTemplate: the format commonmark renders the default Root message, a
// Root message template and a line template in CommonMark with alert data escaped, and answers commonmark.
func TestPreviewCommonMark(t *testing.T) {
	f := &fakeQueries{group: source("firing", 3)}
	f.group.Alerts[0].Labels["pod"] = "*p1*"
	f.group.CommonLabels["team"] = "<b>web</b>"
	for i := range f.group.Alerts {
		f.group.Alerts[i].Labels["team"] = "<b>web</b>"
	}
	r := withFake(t, f)
	ctx := t.Context()
	res, err := r.Preview(ctx, PreviewRequest{Kind: "root_message", AlertGroupID: "AGK7M3QX9P2RTA",
		Format: MarkupCommonMark})
	if err != nil || !res.Valid || res.Format != MarkupCommonMark {
		t.Fatalf("default = %+v, %v", res, err)
	}
	mustKeep(t, res.Output, "[#12 PodDown](https://muster.example.org/alert-groups/AGK7M3QX9P2RTA) — 🔴 Firing\n\n",
		"\n\nSeverity: critical\\\nRoute: db\\\n", "\n\nnamespace=shop · team=\\<b\\>web\\</b\\> · cluster=prod\n\n",
		"\n\npod: \\*p1\\*, p3, ~~p2~~\n\n", "\\[Ack\\] \\[Resolve\\] \\[Snooze 1 h\\]")
	res, err = r.Preview(ctx, PreviewRequest{Kind: "root_message", Template: "team **{{ .CommonLabels.team }}**",
		AlertGroupID: "AGK7M3QX9P2RTA", Format: MarkupCommonMark})
	if err != nil || !res.Valid || res.Format != MarkupCommonMark ||
		!strings.Contains(res.Output, "\n\nteam **\\<b\\>web\\</b\\>**\n\n") {
		t.Errorf("root template = %+v, %v", res, err)
	}
	res, err = r.Preview(ctx, PreviewRequest{Kind: "line", Template: "{{ .Labels.pod }} **{{ .Labels.cluster }}**",
		AlertGroupID: "AGK7M3QX9P2RTA", Format: MarkupCommonMark})
	if err != nil || !res.Valid || res.Format != MarkupCommonMark ||
		res.Output != "- \\*p1\\* **prod**\n- p3 **prod**\n- ~~p2 **prod**~~" {
		t.Errorf("line template = %+v, %v", res, err)
	}
}

// TestSnoozeSecondsOnlyInCommonMark (C-22.FR-5): a Root message rendered in CommonMark carries a copy of the Route's
// Snooze durations, for a bridge's commands line and its Snooze buttons, also as the Fallback template and as a test
// message; in Markdown, HTML and plain text it has none, so their stored Desired states and hashes do not change.
// mrkdwn carries them too, for Slack's Snooze menu (TestRootSnoozeSecondsMrkdwn).
func TestSnoozeSecondsOnlyInCommonMark(t *testing.T) {
	r := newRenderer(t)
	src := source("firing", 2)
	cm := r.Root(src, MarkupCommonMark).Message
	src.Route.SnoozeDurations[0] = 60
	if !slices.Equal(cm.SnoozeSeconds, []int64{3600, 14400, 86400}) {
		t.Errorf("commonmark snooze seconds %v", cm.SnoozeSeconds)
	}
	for _, mk := range []Markup{MarkupMarkdown, MarkupHTML, MarkupPlain} {
		m := r.Root(src, mk).Message
		raw, _ := json.Marshal(m)
		if m.SnoozeSeconds != nil || strings.Contains(string(raw), "snooze_seconds") {
			t.Errorf("%s: %v %s", mk, m.SnoozeSeconds, raw)
		}
	}
	if raw, _ := json.Marshal(cm); !strings.Contains(string(raw), `"snooze_seconds":[3600,14400,86400]`) {
		t.Errorf("commonmark json %s", raw)
	}
	src.Route.Line = ptr(`{{ env "HOME" }}`)
	if out := r.Root(src, MarkupCommonMark); out.Failure == nil || !slices.Equal(out.Message.SnoozeSeconds,
		[]int64{60, 14400, 86400}) {
		t.Errorf("fallback %+v", out)
	}
	src.Route.Line = nil
	if m := r.TestRoot(src, MarkupCommonMark, "DSAAAAAAAAAA11").Message; len(m.SnoozeSeconds) != 3 {
		t.Errorf("test message %v", m.SnoozeSeconds)
	}
}

// TestLayoutMrkdwn is C-24.FR-4, C-24.FR-7 and C-29.FR-1 on the renderer: the default Root message in Slack's mrkdwn —
// the heading as a link `<url|#N title>` with the status word, the fields, the summary and the description as plain
// text, the key labels, the Alerts line with resolved ones struck through in `~…~`, the links as `<url|text>` — with
// alert data escaped for mrkdwn and `@` neutralized; a Route's line template writes mrkdwn around alert data escaped
// for it; distinct values, the full list, text lines, links with the characters that break a link's URL, notices and
// buttons have their lines too.
func TestLayoutMrkdwn(t *testing.T) {
	r := newRenderer(t)
	src := source("acknowledged", 3)
	src.Owner, src.ReopenCount = "Alice", 2
	for i := range src.Alerts {
		src.Alerts[i].Labels["team"] = "web_*ops*"
	}
	out := r.Root(src, MarkupMrkdwn)
	want := strings.Join([]string{
		"<https://muster.example.org/alert-groups/AGK7M3QX9P2RTA|#12 PodDown> — 🟠 Acknowledged",
		"Severity: critical",
		"Route: db",
		"Teams: payments",
		"Started: 2026-10-04 14:05 UTC",
		"Pods are down",
		"The pods of the shop do not answer.",
		"namespace=shop · team=web_\u200b*\u200bops*\u200b · cluster=prod",
		"pod: p1, p3, ~p2~",
		"🔁 Reopened ×2",
		"Acknowledged by Alice",
		"<https://muster.example.org/alert-groups/AGK7M3QX9P2RTA|Open in Muster>",
		"[Unack] [Resolve] [Snooze 1 h] [Snooze 4 h] [Snooze 24 h] [Until tomorrow 09:00] [Until Monday 09:00]",
	}, "\n")
	if got := Layout(out.Message, MarkupMrkdwn); out.Failure != nil || got != want {
		t.Errorf("layout\n%s\nwant\n%s", got, want)
	}

	// A line template writes mrkdwn around escaped alert data; resolved lines are struck through, trimmed.
	src = source("firing", 3)
	src.Alerts[0].Labels["pod"] = "<p1>"
	src.Route.Line = ptr(`{{ .Labels.pod }} *on* {{ .Labels.cluster }} `)
	out = r.Root(src, MarkupMrkdwn)
	if l := out.Message.AlertsLine.Lines; out.Failure != nil || len(l) != 3 || l[0].Text != "&lt;p1&gt; *on* prod " ||
		l[0].Markup != MarkupMrkdwn {
		t.Fatalf("line template %+v", out)
	}
	mustKeep(t, Layout(out.Message, MarkupMrkdwn), "\n• &lt;p1&gt; *on* prod \n• p3 *on* prod \n• ~p2 *on* prod~\n")

	// The other sections: a padded summary, distinct values above message.alerts_listed and the full list whose URL
	// holds `&`, `<`, `>`, `|` and a space, text lines, a link text with `>`, a link without a URL and the notices.
	m := Message{Kind: KindReply, Language: "en", Colour: ColourFiring, Buttons: []Button{}, Summary: "  padded_x  ",
		Alerts: &AlertList{Distinct: []Distinct{{Label: "pod", Values: []string{"p1", "p_2"}, More: 30}},
			FullList: &Link{Text: "Full list in Muster", URL: "https://muster.example.org/a b?x=1&y=<2>|z"}},
		Lines: []string{"New alerts (2):", "<!here> *x*"},
		Links: []Link{{Text: "Runbook", URL: "https://runbooks.example.org/x"}, {Text: "a>b", URL: "https://x.org"},
			{Text: "no_url"}},
		Notices: []string{"⚠ one", "* two"}}
	want = strings.Join([]string{
		"padded_\u200bx",
		"pod: p1, p_\u200b2 +30 more",
		"<https://muster.example.org/a%20b?x=1&amp;y=%3C2%3E%7Cz|Full list in Muster>",
		"New alerts (2):",
		"&lt;!here&gt; *\u200bx*\u200b",
		"⚠ one",
		"*\u200b two",
		"<https://runbooks.example.org/x|Runbook> · <https://x.org|a&gt;b> · no_\u200burl",
	}, "\n")
	if got := Layout(m, MarkupMrkdwn); got != want {
		t.Errorf("sections\n%s\nwant\n%s", got, want)
	}
}

// TestPreviewMrkdwn is C-24.FR-7 and C-24.AC-6 for previewTemplate: the format mrkdwn renders the default Root message,
// a Root message template and a line template in mrkdwn with alert data escaped as Slack receives them — the label
// value of C-24.AC-6 included, and a generator URL that a line template writes into a link stays one link — and
// answers mrkdwn.
func TestPreviewMrkdwn(t *testing.T) {
	f := &fakeQueries{group: source("firing", 3)}
	f.group.CommonLabels["note"] = ac6
	f.group.Route.MessageLabels = []string{"note"}
	for i := range f.group.Alerts {
		f.group.Alerts[i].Labels["note"] = ac6
	}
	f.group.Alerts[0].Labels["pod"] = "*p1*"
	r := withFake(t, f)
	ctx := t.Context()
	res, err := r.Preview(ctx, PreviewRequest{Kind: "root_message", AlertGroupID: "AGK7M3QX9P2RTA",
		Format: MarkupMrkdwn})
	if err != nil || !res.Valid || res.Format != MarkupMrkdwn {
		t.Fatalf("default = %+v, %v", res, err)
	}
	mustKeep(t, res.Output, "<https://muster.example.org/alert-groups/AGK7M3QX9P2RTA|#12 PodDown> — 🔴 Firing\n",
		"\nnote="+ac6Mrkdwn+"\n", "\npod: *\u200bp1*\u200b, p3, ~p2~\n",
		"\n<https://muster.example.org/alert-groups/AGK7M3QX9P2RTA|Open in Muster>\n", "[Ack] [Resolve] [Snooze 1 h]")
	res, err = r.Preview(ctx, PreviewRequest{Kind: "root_message", Template: "*Note:* {{ .CommonLabels.note }}",
		AlertGroupID: "AGK7M3QX9P2RTA", Format: MarkupMrkdwn})
	if err != nil || !res.Valid || res.Format != MarkupMrkdwn ||
		!strings.Contains(res.Output, "\n*Note:* "+ac6Mrkdwn+"\n") {
		t.Errorf("root template = %+v, %v", res, err)
	}
	f.group.Alerts[0].Labels["pod"] = ac6
	res, err = r.Preview(ctx, PreviewRequest{Kind: "line", Template: "{{ .Labels.pod }} *{{ .Labels.cluster }}*",
		AlertGroupID: "AGK7M3QX9P2RTA", Format: MarkupMrkdwn})
	if err != nil || !res.Valid || res.Format != MarkupMrkdwn ||
		res.Output != "• "+ac6Mrkdwn+" *prod*\n• p3 *prod*\n• ~p2 *prod*~" {
		t.Errorf("line template = %+v, %v", res, err)
	}
	f.group.Alerts[0].GeneratorURL = hostileURL
	res, err = r.Preview(ctx, PreviewRequest{Kind: "line", Template: "<{{ .GeneratorURL }}|Source>",
		AlertGroupID: "AGK7M3QX9P2RTA", Format: MarkupMrkdwn})
	if err != nil || !res.Valid || !strings.HasPrefix(res.Output, "• <"+hostileURLMrkdwn+"|Source>\n") ||
		strings.Contains(res.Output, "<https://phish") {
		t.Errorf("generator url in a line template = %+v, %v", res, err)
	}
	res, err = r.Preview(ctx, PreviewRequest{Kind: "root_message",
		Template:     `<!here> <!channel> <@U0123ABCD> {{ mention "channel" }} <https://e.org|runbook>`,
		AlertGroupID: "AGK7M3QX9P2RTA", Format: MarkupMrkdwn})
	if err != nil || !res.Valid || !strings.Contains(res.Output,
		"\n&lt;!here> &lt;!channel> &lt;@\u200bU0123ABCD> @channel <https://e.org|runbook>\n") ||
		strings.Contains(res.Output, "<!") || strings.Contains(res.Output, "<@") {
		t.Errorf("literal Mentions of a root template = %+v, %v", res, err)
	}
	res, err = r.Preview(ctx, PreviewRequest{Kind: "line", Template: "<!here> {{ .Labels.pod }}",
		AlertGroupID: "AGK7M3QX9P2RTA", Format: MarkupMrkdwn})
	if err != nil || !res.Valid || !strings.HasPrefix(res.Output, "• &lt;!here> ") || strings.Contains(res.Output, "<!") {
		t.Errorf("literal Mentions of a line template = %+v, %v", res, err)
	}
	res, err = r.Preview(ctx, PreviewRequest{Kind: "ack_timeout_notice", Template: "<!channel> nobody acknowledged",
		AlertGroupID: "AGK7M3QX9P2RTA", Format: MarkupMrkdwn})
	if err != nil || !res.Valid || res.Output != "&lt;!channel> nobody acknowledged" {
		t.Errorf("literal Mentions of an ack timeout notice = %+v, %v", res, err)
	}
	res, err = r.Preview(ctx, PreviewRequest{Kind: "root_message", Template: "<!here>",
		AlertGroupID: "AGK7M3QX9P2RTA", Format: MarkupMarkdown})
	if err != nil || !res.Valid || !strings.Contains(res.Output, "\n<!here>\n") {
		t.Errorf("Markdown keeps the text as written = %+v, %v", res, err)
	}
}

// TestRootSnoozeSecondsMrkdwn (C-24.FR-5): a Root message rendered in mrkdwn carries a copy of the Route's Snooze
// durations, which Slack's Snooze menu names as its options in the words of a Text command, also as a test message;
// Markdown and HTML still carry none. The menu's placeholder is a built-in text in both languages.
func TestRootSnoozeSecondsMrkdwn(t *testing.T) {
	r := newRenderer(t)
	src := source("firing", 2)
	m := r.Root(src, MarkupMrkdwn).Message
	src.Route.SnoozeDurations[0] = 60
	if !slices.Equal(m.SnoozeSeconds, []int64{3600, 14400, 86400}) {
		t.Errorf("mrkdwn snooze seconds %v", m.SnoozeSeconds)
	}
	if raw, _ := json.Marshal(m); !strings.Contains(string(raw), `"snooze_seconds":[3600,14400,86400]`) {
		t.Errorf("mrkdwn json %s", raw)
	}
	if tm := r.TestRoot(src, MarkupMrkdwn, "DSAAAAAAAAAA11").Message; !slices.Equal(tm.SnoozeSeconds,
		[]int64{60, 14400, 86400}) {
		t.Errorf("test message %v", tm.SnoozeSeconds)
	}
	for _, mk := range []Markup{MarkupMarkdown, MarkupHTML} {
		if s := r.Root(src, mk).Message.SnoozeSeconds; s != nil {
			t.Errorf("%s: %v", mk, s)
		}
	}
	if CommandDuration("en", m.SnoozeSeconds[0]) != "1h" || CommandDuration("ru", m.SnoozeSeconds[2]) != "24ч" ||
		T("en", "button.snoozeMenu", nil) != "Snooze…" || T("ru", "button.snoozeMenu", nil) != "Отложить…" {
		t.Error("the texts of the snooze menu")
	}
}

// TestShortenMrkdwnCountsEntities (C-24.FR-4, C-12.FR-11): the length of a message in mrkdwn is counted on the text as
// sent — an entity as its characters, a zero-width space as one and a link with its URL — so that shortening keeps a
// Slack section within its limit, where the same message in Markdown, whose `&` is one character, needs no
// shortening.
func TestShortenMrkdwnCountsEntities(t *testing.T) {
	for _, c := range []struct {
		m    Message
		want string
	}{
		{Message{Lines: []string{"a & b"}}, "a &amp; b"},
		{Message{Lines: []string{"*x*"}}, "*\u200bx*\u200b"},
		{Message{Links: []Link{{Text: "Open", URL: "https://x.org/a"}}}, "<https://x.org/a|Open>"},
	} {
		if got := Length(c.m, MarkupMrkdwn); Layout(c.m, MarkupMrkdwn) != c.want ||
			got != utf8.RuneCountInString(c.want) {
			t.Errorf("length of %q = %d, want %d", Layout(c.m, MarkupMrkdwn), got, utf8.RuneCountInString(c.want))
		}
	}
	r := newRenderer(t)
	src := source("firing", 3)
	src.Description = strings.Repeat("&", 500)
	m := r.Root(src, MarkupMrkdwn).Message
	limit := Length(m, MarkupMrkdwn) - 100
	short, cut := Shorten(m, limit, MarkupMrkdwn)
	if out := Layout(short, MarkupMrkdwn); !cut || Length(short, MarkupMrkdwn) > limit || strings.Contains(out, "&amp;") {
		t.Errorf("shortened %v to %d of %d:\n%s", cut, Length(short, MarkupMrkdwn), limit, out)
	}
	mustKeep(t, Layout(short, MarkupMrkdwn), "<https://muster.example.org/alert-groups/AGK7M3QX9P2RTA|#12 PodDown>",
		"<https://muster.example.org/alert-groups/AGK7M3QX9P2RTA|Open in Muster>", "[Ack] [Resolve]")
	if _, cut := Shorten(m, limit, MarkupMarkdown); cut {
		t.Error("the message in markdown was shortened")
	}
}

// TestStatusColour: the colours and emoji of item 1 by the colour of a message, which a Mattermost attachment and a
// bridge's envelope show.
func TestStatusColour(t *testing.T) {
	for colour, want := range map[string][2]string{
		ColourFiring: {"#d32f2f", "🔴"}, ColourAcknowledged: {"#f57c00", "🟠"}, ColourResolved: {"#388e3c", "🟢"},
		ColourSnoozed: {"#9e9e9e", "⚪"}, ColourStorm: {"#6a1b9a", "⛈"}, "unknown": {"", ""},
	} {
		if StatusColour(colour) != want[0] || StatusEmoji(colour) != want[1] {
			t.Errorf("%s = %q %q", colour, StatusColour(colour), StatusEmoji(colour))
		}
	}
}

// TestCommandsLine is C-22.FR-5 and C-22.AC-11 on the renderer: the Text commands of a Root message's buttons in its
// language, with the first Snooze duration only, as a Text command writes it; "mentioning the bot" for a bridge that
// forwards only mentions; none for a resolved message.
func TestCommandsLine(t *testing.T) {
	r := newRenderer(t)
	line := func(status, lang string, mentionsOnly bool) string {
		src := source(status, 1)
		src.Route.Language = lang
		return CommandsLine(r.Root(src, MarkupCommonMark).Message, mentionsOnly)
	}
	for _, tc := range []struct {
		status, lang string
		mentionsOnly bool
		want         string
	}{
		{"firing", "en", false, "Reply in the Thread: ack · resolve · snooze 1h"},
		{"acknowledged", "en", false, "Reply in the Thread: unack · resolve · snooze 1h"},
		{"snoozed", "en", false, "Reply in the Thread: ack · unsnooze · resolve"},
		{"resolved", "en", false, ""},
		{"firing", "en", true, "Reply in the Thread, mentioning the bot: ack · resolve · snooze 1h"},
		{"firing", "ru", false, "Ответьте в треде: взял · решено · отложить 1ч"},
		{"acknowledged", "ru", true, "Ответьте в треде, упомянув бота: отпускаю · решено · отложить 1ч"},
		{"snoozed", "ru", false, "Ответьте в треде: взял · вернуть · решено"},
		{"resolved", "ru", true, ""},
	} {
		if got := line(tc.status, tc.lang, tc.mentionsOnly); got != tc.want {
			t.Errorf("%s/%s/%v = %q, want %q", tc.status, tc.lang, tc.mentionsOnly, got, tc.want)
		}
	}
	reminder := Message{Language: "en", Buttons: []Button{{Command: buttons.CommandStillOnIt},
		{Command: buttons.CommandUnacknowledge}}}
	if got := CommandsLine(reminder, false); got != "Reply in the Thread: still on it · unack" {
		t.Errorf("reminder %q", got)
	}
	// Without the durations — a message of another markup — the Snooze command is left out.
	if got := CommandsLine(r.Root(source("firing", 1), MarkupMarkdown).Message, false); got !=
		"Reply in the Thread: ack · resolve" {
		t.Errorf("without durations %q", got)
	}
	for _, tc := range []struct {
		lang    string
		seconds int64
		want    string
	}{
		{"en", 1800, "30m"}, {"en", 90, "2m"}, {"en", 5400, "90m"}, {"en", 3600, "1h"}, {"en", 86400, "24h"},
		{"en", 172800, "2d"}, {"ru", 172800, "2д"}, {"ru", 14400, "4ч"}, {"ru", 600, "10м"},
	} {
		if got := commandDuration(tc.lang, tc.seconds); got != tc.want {
			t.Errorf("%s %d = %q, want %q", tc.lang, tc.seconds, got, tc.want)
		}
	}
}

// TestPreviewLayout is C-29.FR-7 and C-16.FR-4 for previewTemplate: the preview of a Root message carries its layout —
// the number and the title apart, the status by its key and word, the fields, the key labels with "N values", the
// Alerts with their total, the notices with the footer last and the links — with the length of its output as its
// messenger counts it, UTF-16 for Telegram, and the limit of that messenger; a line preview carries none.
func TestPreviewLayout(t *testing.T) {
	f := &fakeQueries{group: source("acknowledged", 12)}
	f.group.Owner = "Alice"
	f.group.ReopenCount = 1
	f.group.Alerts[0].Labels["namespace"] = "checkout"
	r := withFake(t, f)
	res, err := r.Preview(t.Context(), PreviewRequest{Kind: "root_message", AlertGroupID: "AGK7M3QX9P2RTA",
		Format: MarkupHTML, LengthLimit: 4096})
	l := res.Layout
	if err != nil || l == nil || l.Number != 12 || l.Title != "PodDown" || l.Status != "acknowledged" ||
		l.StatusWord != "Acknowledged" || len(l.Fields) != 4 || l.Fields[2] != (Label{Name: "Teams", Value: "payments"}) ||
		l.Summary != "Pods are down" || l.Description != "The pods of the shop do not answer." ||
		!slices.Equal(l.Labels, []Label{{Name: "namespace", Value: "2 values"}, {Name: "cluster", Value: "prod"}}) ||
		l.Alerts == nil || l.Alerts.Label != "pod" || l.Alerts.Total != 12 || len(l.Alerts.Values) != 5 ||
		!slices.Equal(l.Notices, []string{"🔁 Reopened ×1", "Acknowledged by Alice"}) ||
		l.Links[0].Text != "Open in Muster" {
		t.Fatalf("layout = %+v, %v", l, err)
	}
	if res.MessengerLimit != 4096 || res.Length != MessengerLength(res.Output, MarkupHTML) ||
		res.Length <= utf8.RuneCountInString(res.Output) {
		t.Errorf("length %d of %d", res.Length, res.MessengerLimit)
	}
	for markup, limit := range map[Markup]int{MarkupMarkdown: 16383, MarkupMrkdwn: 3000, MarkupCommonMark: 0} {
		if MessengerLimit(markup) != limit {
			t.Errorf("%s: %d", markup, MessengerLimit(markup))
		}
	}
	if MessengerLength("🔴a", MarkupHTML) != 3 || MessengerLength("🔴a", MarkupMarkdown) != 2 {
		t.Error("messenger length")
	}
	res, _ = r.Preview(t.Context(), PreviewRequest{Kind: "line", AlertGroupID: "AGK7M3QX9P2RTA"})
	if res.Layout != nil || res.Length != 0 || res.MessengerLimit != 0 {
		t.Errorf("line %+v", res)
	}
	one := LayoutOf(Message{Heading: &Heading{Number: 3, Title: "x"}, AlertsLine: &AlertsLine{Lines: []AlertLine{
		{Text: "t"}}, Total: 2}})
	if one.Alerts != nil || one.Notices != nil {
		t.Errorf("without a label %+v", one)
	}
}

func TestPinnedPresentationReader(t *testing.T) {
	original := source("firing", 2)
	r := withFake(t, &fakeQueries{group: original})
	ctx := t.Context()
	boom := errors.New("presentation unavailable")
	r.SetPinnedPresentations(func(context.Context, DBTX, int64) (*Presentation, error) { return nil, boom })
	if _, err := r.loadGroup(ctx, nil, original.ID); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if _, err := r.PreviewProfile(ctx, ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupHTML, AlertGroupID: original.PublicID}}); err != nil {
		t.Fatalf("draft read delivery overlay: %v", err)
	}
	if _, err := r.readGroup(ctx, nil, original.PublicID, true); err != nil {
		t.Fatalf("sample read delivery overlay: %v", err)
	}
	p := &Presentation{TimeZone: "Asia/Tokyo", WorkdayStart: "10:00", WeekStart: "sunday", Language: "ru", Root: "saved", Labels: []string{"pod"}, Layouts: map[string]routing.MessageLayout{}}
	for name, n := range map[string]int{"mattermost": 3, "slack": 4, "telegram": 5, "bridge": 6} {
		l := routing.DefaultMessageLayout()
		l.AlertsListed = n
		p.Layouts[name] = l
	}
	r.SetPinnedPresentations(func(_ context.Context, _ DBTX, id int64) (*Presentation, error) {
		if id != original.ID {
			t.Fatalf("group %d", id)
		}
		return p, nil
	})
	got, err := r.loadGroup(ctx, nil, original.ID)
	if err != nil || got.Route.Language != "ru" || got.TimeZone != p.TimeZone || got.Route.RootMessage == nil || *got.Route.RootMessage != p.Root || got.Route.Line != nil {
		t.Fatalf("%+v %v", got, err)
	}
	before := got.Route.Layout
	for m, n := range map[Markup]int{MarkupMarkdown: 3, MarkupMrkdwn: 4, MarkupHTML: 5, MarkupCommonMark: 6} {
		copyOf := got.forMarkup(m)
		if copyOf.Route.Layout == nil || copyOf.Route.Layout.AlertsListed != n || got.Route.Layout != before || !slices.Equal(copyOf.Route.MessageLabels, p.Labels) {
			t.Fatalf("%v: %+v", m, copyOf.Route)
		}
	}
}

func TestProfileWebhookInput(t *testing.T) {
	group := source("firing", 2)
	group.TimeZone, group.Route.Language = "Asia/Tokyo", "ru"
	r := withFake(t, &fakeQueries{group: group})
	load := func() *Source {
		t.Helper()
		src, err := r.Load(t.Context(), nil, group.ID)
		if err != nil {
			t.Fatal(err)
		}
		return src
	}
	const tpl = `{{ .AlertGroup.StartedAt }} {{ (index .Alerts 0).StartsAt }}`
	render := func(data templates.Data) string {
		t.Helper()
		s, err := r.execute(TemplateRootMessage, tpl, data)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	old := load()
	r.SetPinnedPresentations(func(context.Context, DBTX, int64) (*Presentation, error) {
		return &Presentation{TimeZone: "UTC", Language: "en"}, nil
	})
	current := load()
	before, after := render(r.Data(old)), render(r.Data(current))
	pinned := render(r.data(current))
	if before != after || strings.Count(after, "+0900") != 2 || strings.Count(pinned, "+0000") != 2 ||
		current.RequestLanguage() != old.RequestLanguage() || current.Route.Language != "en" {
		t.Fatalf("old %q webhook %q messenger %q, languages %q/%q", before, after, pinned, current.RequestLanguage(), current.Route.Language)
	}
}

func fakePreviewFiring(a SourceAlert, from int64, ids []int64) bool {
	if from > 0 {
		return a.AlertID < from
	}
	if ids != nil {
		return !slices.Contains(ids, a.AlertID)
	}
	return a.Firing
}

func (f *fakeQueries) previewRows() []SourceAlert {
	eligible := slices.DeleteFunc(slices.Clone(f.group.Alerts), func(a SourceAlert) bool { return a.superseded })
	slices.SortFunc(eligible, func(a, b SourceAlert) int { return cmp.Compare(a.AlertID, b.AlertID) })
	return eligible
}

func (f *fakeQueries) GetPreviewMembership(_ context.Context, p dbgen.GetPreviewMembershipParams) (dbgen.GetPreviewMembershipRow, error) {
	var group dbgen.GetPreviewMembershipRow
	rows := f.previewRows()
	for i, a := range rows {
		if a.Firing {
			group.Firing++
		} else {
			group.Resolved++
		}
		if int64(len(rows)-i) == p.ResolvedCount {
			group.ResolvedFrom = a.AlertID
		}
		if slices.Contains(p.ResolvedIndices, int64(i)) {
			group.ResolvedIds = append(group.ResolvedIds, a.AlertID)
		}
	}
	return group, f.err("GetPreviewMembership")
}

func (f *fakeQueries) ListPreviewAlerts(_ context.Context, p dbgen.ListPreviewAlertsParams) ([]dbgen.ListPreviewAlertsRow, error) {
	rows := f.previewRows()
	for i, a := range rows {
		rows[i].Firing = fakePreviewFiring(a, p.PreviewResolvedFrom, p.PreviewResolvedIds)
	}
	if !p.SourceOrder {
		legacySnapshotOrder(&Source{Alerts: rows})
	}
	var out []dbgen.ListPreviewAlertsRow
	for _, a := range rows[:min(len(rows), int(p.Lim))] {
		labels, _ := json.Marshal(a.Labels)
		annotations, _ := json.Marshal(a.Annotations)
		out = append(out, dbgen.ListPreviewAlertsRow{AlertID: a.AlertID, Episode: a.Episode, Labels: labels,
			Fingerprint: a.Fingerprint, Annotations: annotations, StartsAt: a.StartsAt, Firing: a.Firing})
	}
	return out, f.err("ListPreviewAlerts")
}

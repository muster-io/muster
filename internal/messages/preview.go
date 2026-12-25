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
	"github.com/muster-io/muster/internal/messages/dbgen"
	"github.com/muster-io/muster/internal/publicid"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/templates"
)

// Dry runs and previews (C-12.FR-5): a template is parsed, then rendered against up to template.dry_run_sample of the
// most recent Stored Snapshots whose Alerts the Route took, or a built-in example when there are none. A preview
// renders through the same path as the messages Muster sends, laid out in Mattermost Markdown or Telegram HTML and
// shortened to a length limit when one is given. A preview of a Root message renders with an unsaved message layout
// and the button set of a Destination, any Alert Group of the Organization as if the Route had taken it, and gives
// what shortening cut and the message from which the API builds its messenger's payload (C-38.FR-10 to FR-12);
// nothing is sent and nothing is written.

// DryRunSample is template.dry_run_sample.
const DryRunSample = 20

// The samples a preview renders against.
const (
	SampleStoredSnapshot = "stored_snapshot"
	SampleAlertGroup     = "alert_group"
	SampleExample        = "example"
)

// The kinds a preview takes; link_rule needs the links of the Renderer, webhook_request its RequestPreviewer.
var previewKinds = []string{TemplateRootMessage, TemplateLine, TemplateAckTimeoutNotice, TemplateLinkRule,
	TemplateWebhookRequest}

// RequestPreviewer renders one request template of an outgoing webhook against the template data of a sample, alert
// data unescaped and its Secrets masked (C-12.FR-4, C-15.FR-10), declared by its consumer; *webhooks.Adapter
// implements it. A template that fails is a *templates.Error.
type RequestPreviewer interface {
	PreviewRequest(src string, sample templates.Data) (string, error)
}

// SetRequests sets what previews the request templates of outgoing webhooks, before any preview.
func (r *Renderer) SetRequests(p RequestPreviewer) {
	r.requests = p
}

// ErrUnsupportedKind is a preview of a kind of template this build does not render.
var ErrUnsupportedKind = errors.New("the kind of template has no preview yet")

// CodeInvalidSample is the code of a Stored Snapshot that cannot serve as a sample.
const CodeInvalidSample = "invalid_format"

// ErrDetailsRemoved is an Alert Group a preview names that was resolved longer than retention.alert_details ago, whose
// details are removed, which the preview no longer offers (C-38.FR-11).
var ErrDetailsRemoved = errors.New("the details of the alert group are removed")

// PreviewActionPrefix starts the action id that stands for the signed one on each button of a previewed Root message,
// which is never pressed: "preview:" with its Command and, for a Snooze button, ":" and its argument.
const PreviewActionPrefix = "preview:"

// PreviewRequest is previewTemplate: the kind and the template, empty for the built-in one; the markup, Markdown by
// default; the Route; the sample — a Stored Snapshot or an Alert Group of any Route, by default the Route's recent
// Stored Snapshots or the example; the language, by default the Route's; and a length limit, 0 for none. A Root
// message also takes an unsaved Layout of the Route, nil for its effective one (C-38.FR-10); the Buttons of the set of
// a Destination or of the Organization, nil for every button (C-28.FR-8); and BridgeLimit, the limits.max_body_length
// of the Connection of the Bridge Destination it is for, the limit of CommonMark, 0 for none (C-38.FR-12).
type PreviewRequest struct {
	Kind         string
	Template     string
	Format       Markup
	RouteID      string
	SnapshotID   string
	AlertGroupID string
	Language     string
	LengthLimit  int
	Layout       *LayoutSettings
	Buttons      *buttons.Set
	BridgeLimit  int
	// Fit fits a Root message to its messenger's limit as the adapter of the markup does to send it, so that what the
	// preview reports cut is what the payload lacks (C-38.FR-12); nil shortens it to MessengerLimit as Layout counts.
	// A LengthLimit given takes its place. BridgeFit fits it as the bridge of the request's Bridge Destination does,
	// for the layout; nil shortens it to BridgeLimit in CommonMark, or not at all for 0.
	Fit       func(Message) Fit
	BridgeFit func(Message) Fit
}

// PreviewResult is what a preview shows: whether the template rendered against every sample, the output against the
// first one in the requested markup, whether it was shortened, the source of the template — the built-in one for an
// empty template — the sample and the errors with their positions. A Root message also has its Layout, nil when the
// template failed or when its content is not Muster's compact default (HasLayout), as a bridge then receives none, its
// order that of CommonMark, the four blocks hidden ones included, whatever the markup (C-38.FR-6), shortened only as a
// bridge would shorten it; the Length of the message as its adapter measures it against the MessengerLimit of the
// adapter of its markup, 0 for none, or of its output for a length limit given (C-29.FR-7); Cut, the blocks removed to
// fit — as the adapter of the markup fits it (PreviewRequest.Fit), or to the length limit given — in the order they
// went, and CutAlerts, the number of Alerts the Alert list named when it went (C-38.FR-12); and Message, the Root
// message as delivery hands it to the adapter of the markup — not shortened, with the buttons of the set, each with an
// action id of PreviewActionPrefix — from which the API builds the payload of the messenger. Message is nil when the
// template failed.
type PreviewResult struct {
	Valid          bool
	Output         string
	Truncated      bool
	Format         Markup
	Source         string
	Sample         string
	Errors         []*templates.Error
	Layout         *MessageLayout
	Length         int
	MessengerLimit int
	Cut            []string
	CutAlerts      int
	Message        *Message
}

// settings are what a preview takes from its Route, or from the Default route without one, and from the
// Organization: its time zone, start of the working day and first day of the week, its Instance labels and the
// severity and Team labels its computed "Labels in the message" are made of, and the Route's own message layout, nil
// for Muster's default, which only a preview applies. The route of a Route named by public_id carries its root_message
// and line templates, which a test message with an unsaved layout renders with and a preview replaces with the
// request's template.
type settings struct {
	exclusions     []string
	styles         []byte
	route          RouteRef
	layout         *LayoutSettings
	tz             string
	workdayStart   string
	weekStart      string
	instanceLabels []string
	severityLabel  string
	teamLabel      string
}

// Preview renders a template against its sample (previewTemplate), reading the main pool and writing nothing. An
// unknown Route, Stored Snapshot or Alert Group is ErrRouteNotFound, ErrSnapshotNotFound or ErrNotFound, an Alert Group
// past retention.alert_details ErrDetailsRemoved; a template that fails is a result with Valid false, never an error.
// An Alert Group of another Route than the request's renders as if that Route had taken it: its status, Alerts,
// Owner or Assignees, notices and links with the Route's language, Snooze durations, "Labels in the message" and
// layout (C-38.FR-10).
func (r *Renderer) Preview(ctx context.Context, req PreviewRequest) (PreviewResult, error) {
	db := r.db
	if !slices.Contains(previewKinds, req.Kind) || (req.Kind == TemplateLinkRule && r.links == nil) ||
		(req.Kind == TemplateWebhookRequest && r.requests == nil) {
		return PreviewResult{}, ErrUnsupportedKind
	}
	format := cmp.Or(req.Format, MarkupMarkdown)
	q := r.q(db)
	set, err := r.settings(ctx, q, req.RouteID)
	if err != nil {
		return PreviewResult{}, err
	}
	layout := set.layout
	var group *Source
	if req.AlertGroupID != "" {
		if group, err = r.readGroup(ctx, db, req.AlertGroupID, true); err != nil {
			return PreviewResult{}, err
		}
		if req.RouteID == "" {
			set.route, layout = group.Route, group.Route.Layout
		} else {
			group.Route = set.route
		}
	}
	if req.Kind == TemplateRootMessage && req.Layout != nil {
		layout = req.Layout
	}
	lang := language(cmp.Or(req.Language, set.route.Language))
	res := PreviewResult{Format: format, Source: req.Template}
	builtin := req.Template == "" && req.Kind != TemplateWebhookRequest
	if builtin {
		res.Source = BuiltinSource(req.Kind, lang)
	}
	if _, err := r.compile(req.Kind, res.Source); err != nil {
		res.Errors = []*templates.Error{sandboxError(err)}
		return res, nil
	}
	var samples []*Source
	switch {
	case group != nil:
		samples, res.Sample = []*Source{group}, SampleAlertGroup
	case req.SnapshotID != "":
		s, err := r.snapshotSample(ctx, q, req.SnapshotID, set)
		if errors.Is(err, templates.ErrNotWebhook) {
			res.Errors = []*templates.Error{{Code: CodeInvalidSample,
				Detail: "The Stored Snapshot is not an Alertmanager webhook."}}
			return res, nil
		}
		if err != nil {
			return PreviewResult{}, err
		}
		samples, res.Sample = []*Source{legacySnapshotOrder(s)}, SampleStoredSnapshot
	default:
		if samples, err = r.routeSamples(ctx, q, set); err != nil {
			return PreviewResult{}, err
		}
		res.Sample = SampleStoredSnapshot
		if len(samples) == 0 {
			samples, res.Sample = []*Source{r.example(set)}, SampleExample
		}
	}
	switch req.Kind {
	case TemplateLinkRule:
		return r.previewLink(ctx, res, samples), nil
	case TemplateWebhookRequest:
		return r.previewRequest(res, samples), nil
	}
	tmpl := &res.Source
	if builtin {
		tmpl = nil
	}
	for i, s := range samples {
		if i == 0 && req.Kind == TemplateRootMessage && group == nil {
			if err := r.withLinks(ctx, db, s); err != nil {
				return PreviewResult{}, err
			}
		}
		s.Route.Language, s.Route.Layout = lang, layout
		m, err := r.previewMessage(s, req.Kind, tmpl, format)
		if err != nil {
			// What the samples before rendered goes: the template failed.
			return PreviewResult{Format: res.Format, Source: res.Source, Sample: res.Sample,
				Errors: []*templates.Error{sandboxError(err)}}, nil
		}
		switch {
		case i > 0:
		case req.Kind == TemplateRootMessage:
			previewRoot(&res, s, maintenanceMarked(s, m), req, format)
		default:
			m, res.Truncated = Shorten(m, req.LengthLimit, format)
			res.Output = Layout(m, format)
		}
	}
	res.Valid = true
	return res, nil
}

// previewRoot fills res with the Root message m of the sample src in format (C-38.FR-10 to FR-12): m with the buttons
// of the request's set, each with a placeholder for its signed action id, as the Message the payload is built from;
// fitted as the adapter of the markup fits it (req.Fit) — or shortened to the request's length limit, or to
// MessengerLimit as Layout counts — as the output without what was cut, with the blocks cut and the length as it was
// measured; and its layout as a bridge receives it whatever the markup (bridgeLayout).
func previewRoot(res *PreviewResult, src *Source, m Message, req PreviewRequest, format Markup) {
	m = withPreviewActions(ShownButtons(m, req.Buttons, src.Route.SnoozeDurations))
	res.MessengerLimit = MessengerLimit(format)
	if format == MarkupCommonMark {
		res.MessengerLimit = max(req.BridgeLimit, 0)
	}
	var fit Fit
	var short Message
	if req.LengthLimit <= 0 && req.Fit != nil {
		fit = req.Fit(m)
		short = Fitted(m, fit.Short)
	} else {
		fit = FitTo(m, cmp.Or(req.LengthLimit, res.MessengerLimit), format)
		short = fit.Short
		fit.Length = MessengerLength(Layout(short, format), format)
	}
	res.Output, res.Truncated, res.Cut, res.CutAlerts = Layout(short, format), fit.Shortened, fit.Cut,
		AlertsCut(m, fit.Cut)
	res.Length, res.Message = fit.Length, &m
	if HasLayout(m) {
		res.Layout = bridgeLayout(m, src.Route.layout(), req)
	}
}

// bridgeLayout is the layout of the Root message m of the Route's layout l as a bridge receives it, whatever the markup
// of m (C-38.FR-6, C-29.FR-8): m fitted as the bridge of the request's Bridge Destination fits it (req.BridgeFit), or
// shortened to req.BridgeLimit in CommonMark, or not at all without one — never to the request's length limit — with
// the order that CommonMark carries, the four blocks of l, hidden ones included.
func bridgeLayout(m Message, l LayoutSettings, req PreviewRequest) *MessageLayout {
	var short Message
	if req.BridgeFit != nil {
		short = Fitted(m, req.BridgeFit(m).Short)
	} else {
		short = Fitted(m, FitTo(m, req.BridgeLimit, MarkupCommonMark).Short)
	}
	short.Order = orderFor(short, l, MarkupCommonMark)
	out := LayoutOf(short)
	return &out
}

// withPreviewActions is m with an action id of PreviewActionPrefix in place of the signed one of each button, and no
// key, so that the adapters lay its buttons out as they lay out signed ones while nothing of the preview can be
// pressed.
func withPreviewActions(m Message) Message {
	m.Buttons = slices.Clone(m.Buttons)
	for i, b := range m.Buttons {
		id := PreviewActionPrefix + b.Command
		if b.Command == buttons.CommandSnooze {
			id += ":" + strconv.Itoa(b.Argument)
		}
		m.Buttons[i].ActionID, m.Buttons[i].KeyID = id, ""
	}
	return m
}

// previewLink renders the URL template of a Link rule against the samples, as the scope alert_group renders it, with
// the Lookup tables of the Organization: the output against the first, which has no markup.
func (r *Renderer) previewLink(ctx context.Context, res PreviewResult, samples []*Source) PreviewResult {
	res.Format = ""
	for i, s := range samples {
		out, err := r.links.RenderURL(ctx, r.db, res.Source, r.linkInput(s))
		if err != nil {
			res.Errors, res.Output = []*templates.Error{sandboxError(err)}, ""
			return res
		}
		if i == 0 {
			res.Output = out
		}
	}
	res.Valid = true
	return res
}

// previewRequest renders the request template of an outgoing webhook against the samples, as its requests render it:
// the output against the first, which has no markup, with its Secrets as [redacted] (C-12.FR-4).
func (r *Renderer) previewRequest(res PreviewResult, samples []*Source) PreviewResult {
	res.Format = ""
	for i, s := range samples {
		out, err := r.requests.PreviewRequest(res.Source, r.data(s))
		if err != nil {
			res.Errors, res.Output = []*templates.Error{sandboxError(err)}, ""
			return res
		}
		if i == 0 {
			res.Output = out
		}
	}
	res.Valid = true
	return res
}

// previewMessage renders one sample: the whole Root message for root_message, the Alert lines for line and the notice
// for ack_timeout_notice; tmpl nil is the built-in template. The buttons of a preview are not signed.
func (r *Renderer) previewMessage(src *Source, kind string, tmpl *string, format Markup) (Message, error) {
	src.Route.RootMessage, src.Route.Line = nil, nil
	switch kind {
	case TemplateRootMessage:
		src.Route.RootMessage = tmpl
		out := r.root(src, format, false)
		if out.Failure != nil {
			return Message{}, out.Failure.Error
		}
		return out.Message, nil
	case TemplateLine:
		src.Route.Line = tmpl
		if src.Route.Line == nil {
			src.Route.Line = new(lineSource)
		}
		listed := *src
		listed.Alerts = src.Alerts[:min(len(src.Alerts), AlertsListed)]
		listed.TotalAlerts = int64(len(listed.Alerts))
		line, fail := r.alertsLine(&listed, format, true)
		if fail != nil {
			return Message{}, fail.Error
		}
		return Message{Language: src.Route.Language, AlertsLine: line}, nil
	}
	source := cmp.Or(deref(tmpl), BuiltinSource(TemplateAckTimeoutNotice, src.Route.Language))
	start := r.real.Now()
	out, err := r.execute(TemplateAckTimeoutNotice, source, SafeData(r.data(src), format))
	observe(TemplateAckTimeoutNotice, r.real.Now().Sub(start))
	if err != nil {
		return Message{}, err
	}
	return Message{Language: src.Route.Language, Body: &Body{Text: Neutralize(out), Markup: format}}, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// CheckTemplate is the dry run of a Route template on save (C-12.FR-5), reading the main pool: it parses source and
// renders it as kind against the most recent Stored Snapshots the Route routeID took — none for a new Route, 0 — or
// the example; the first failure is the *templates.Error returned.
func (r *Renderer) CheckTemplate(ctx context.Context, routeID int64, kind, source, lang string) error {
	if _, err := r.compile(kind, source); err != nil {
		return sandboxError(err)
	}
	q := r.q(r.db)
	set, err := r.settings(ctx, q, "")
	if err != nil {
		return err
	}
	set.route.ID, set.route.Language = routeID, lang
	var samples []*Source
	if routeID > 0 {
		if samples, err = r.routeSamples(ctx, q, set); err != nil {
			return err
		}
	}
	if len(samples) == 0 {
		samples = []*Source{r.example(set)}
	}
	for _, s := range samples {
		if _, err := r.previewMessage(s, kind, &source, MarkupMarkdown); err != nil {
			return sandboxError(err)
		}
	}
	return nil
}

// settings reads the Organization's settings and the Route of a preview: the Route publicID, or the Default route.
func (r *Renderer) settings(ctx context.Context, q queries, publicID string) (settings, error) {
	s, err := q.GetRenderSettings(ctx, r.orgID)
	if err != nil {
		return settings{}, fmt.Errorf("read the settings of a preview: %w", err)
	}
	set := settings{tz: s.TimeZone, workdayStart: s.WorkdayStart, weekStart: s.WeekStart,
		exclusions: s.MessageLabelExclusions, styles: s.MessageStatusStyles,
		instanceLabels: s.InstanceLabels, severityLabel: s.SeverityLabel, teamLabel: s.TeamLabel,
		route: RouteRef{Name: s.Name, Language: s.Language, SnoozeDurations: s.SnoozeDurationsSeconds,
			MessageLabels: routing.MessageLabels(s.MessageLabels, s.GroupKey, s.SeverityLabel, s.TeamLabel)},
		layout: storedLayout(s.MessageLayout)}
	if publicID == "" {
		return set, nil
	}
	id, err := publicid.Parse(publicid.Route, publicID)
	if err != nil {
		return settings{}, ErrRouteNotFound
	}
	rt, err := q.GetPreviewRoute(ctx, dbgen.GetPreviewRouteParams{OrgID: r.orgID, PublicID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return settings{}, ErrRouteNotFound
	}
	if err != nil {
		return settings{}, fmt.Errorf("read the route %s: %w", id, err)
	}
	set.route = RouteRef{ID: rt.ID, PublicID: rt.PublicID, Name: rt.Name, Language: rt.Language,
		SnoozeDurations: rt.SnoozeDurationsSeconds, RootMessage: textOf(rt.TemplateRootMessage),
		Line:          textOf(rt.TemplateLine),
		MessageLabels: routing.MessageLabels(rt.MessageLabels, rt.GroupKey, set.severityLabel, set.teamLabel)}
	set.layout = storedLayout(rt.MessageLayout)
	return set, nil
}

// storedLayout is the layout routes.message_layout stores, nil for Muster's default and for a layout that cannot be
// read, which renders as Muster's default (ParseLayout).
func storedLayout(stored []byte) *LayoutSettings {
	if stored == nil {
		return nil
	}
	l, err := ParseLayout(stored)
	if err != nil {
		return nil
	}
	return &l
}

// previewGroup reads the Alert Group publicID with its Alerts.
func (r *Renderer) previewGroup(ctx context.Context, db DBTX, publicID string) (*Source, error) {
	return r.readGroup(ctx, db, publicID, false)
}

// readGroup reads the Alert Group publicID with its Alerts and, while Maintenance windows keep it back, the end their
// mark names (Source.MaintenanceUntil). With offered, one resolved longer than retention.alert_details ago at the
// business clock's now is ErrDetailsRemoved, as the reads of Alert Groups hide its details from then on whether or not
// the Leader deleted them yet (C-38.FR-11, C-09.FR-16).
func (r *Renderer) readGroup(ctx context.Context, db DBTX, publicID string, offered bool) (*Source, error) {
	return r.readGroupWith(ctx, db, publicID, offered, func(ctx context.Context, db DBTX, id int64) (*Source, error) {
		return r.withAlerts(ctx, db, id, r.groupSample)
	})
}

// readGroupWith shares scope, retention and maintenance checks between the full
// C-38 source and the group fields used by the basic Message profile preview.
func (r *Renderer) readGroupWith(ctx context.Context, db DBTX, publicID string, offered bool,
	load func(context.Context, DBTX, int64) (*Source, error)) (*Source, error) {
	id, err := publicid.Parse(publicid.AlertGroup, publicID)
	if err != nil {
		return nil, ErrNotFound
	}
	g, err := r.q(db).GetGroupIDByPublicID(ctx, dbgen.GetGroupIDByPublicIDParams{OrgID: r.orgID, PublicID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read the alert group %s: %w", id, err)
	}
	// The same test as the reads of internal/groups (detailsRemoved, C-09.FR-16).
	removedBefore := r.business.Now().Add(-time.Duration(g.RetentionAlertDetailsDays) * 24 * time.Hour)
	if offered && g.ResolvedAt.Valid && g.ResolvedAt.Time.Before(removedBefore) {
		return nil, ErrDetailsRemoved
	}
	src, err := load(ctx, db, g.ID)
	if err != nil {
		return nil, err
	}
	src.ResolvedAt, src.AcknowledgedAt = timeOf(g.ResolvedAt), timeOf(g.AcknowledgedAt)
	src.ResolveReasonText, src.Escalating = g.ResolveReasonText.String, g.Escalating
	if g.MaintenanceUntil.Year() > 1 {
		src.MaintenanceUntil = g.MaintenanceUntil
	}
	return src, nil
}

// maintenanceMarked is the Root message m of src with the mark of a Root message whose Alert Group Maintenance windows
// keep back (MaintenanceNote, C-34.FR-11), as delivery adds it to every rendering of such a Root message, so that a
// preview and a test message of it show what its messengers show; m itself when none keeps it back.
func maintenanceMarked(src *Source, m Message) Message {
	if src.MaintenanceUntil.IsZero() {
		return m
	}
	return MaintenanceNote(m, src.MaintenanceUntil)
}

// notBefore is the oldest receipt time of a Stored Snapshot within retention.stored_snapshots.
func (r *Renderer) notBefore(ctx context.Context, q queries) (time.Time, error) {
	days, err := q.GetSnapshotRetention(ctx, r.orgID)
	if err != nil {
		return time.Time{}, fmt.Errorf("read retention.stored_snapshots: %w", err)
	}
	return r.business.Now().UTC().AddDate(0, 0, -int(days)), nil
}

// snapshotSample is the Stored Snapshot publicID as a sample.
func (r *Renderer) snapshotSample(ctx context.Context, q queries, publicID string, set settings) (*Source,
	error) {
	id, err := publicid.Parse(publicid.StoredSnapshot, publicID)
	if err != nil {
		return nil, ErrSnapshotNotFound
	}
	since, err := r.notBefore(ctx, q)
	if err != nil {
		return nil, err
	}
	body, err := q.GetSnapshotBody(ctx, dbgen.GetSnapshotBodyParams{OrgID: r.orgID, PublicID: id, NotBefore: since})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrSnapshotNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read the stored snapshot %s: %w", id, err)
	}
	d, err := templates.FromWebhook(body)
	if err != nil {
		return nil, err
	}
	return r.sampleSource(d, set), nil
}

// routeSamples are the most recent Stored Snapshots of the Route of set that are Alertmanager webhooks, as samples.
func (r *Renderer) routeSamples(ctx context.Context, q queries, set settings) ([]*Source, error) {
	if set.route.ID == 0 {
		return nil, nil
	}
	since, err := r.notBefore(ctx, q)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListRouteSnapshots(ctx, dbgen.ListRouteSnapshotsParams{OrgID: r.orgID, RouteID: set.route.ID,
		NotBefore: since, Lim: DryRunSample})
	if err != nil {
		return nil, fmt.Errorf("read the stored snapshots of the route: %w", err)
	}
	var out []*Source
	for _, row := range rows {
		if d, err := templates.FromWebhook(row.Body); err == nil && len(d.Alerts) > 0 {
			out = append(out, legacySnapshotOrder(r.sampleSource(d, set)))
		}
	}
	return out, nil
}

// sampleSource is an Alert Group made from the template data of a Stored Snapshot or of the example: #1, titled by
// its group labels, with its Alerts.
func (r *Renderer) sampleSource(d templates.Data, set settings) *Source {
	src := &Source{Number: 1, Status: ColourResolved, SeverityLevel: "warning", KeyLabels: d.GroupLabels.Names(),
		KeyValues: d.GroupLabels, CommonLabels: d.CommonLabels, CommonAnnotations: d.CommonAnnotations,
		Summary: d.CommonAnnotations["summary"], Route: set.route, TimeZone: set.tz, WorkdayStart: set.workdayStart,
		WeekStart: set.weekStart, InstanceLabels: set.instanceLabels, TotalAlerts: int64(len(d.Alerts)),
		StartedAt: r.business.Now().UTC()}
	for _, a := range d.Alerts {
		if v := a.Annotations["description"]; v != "" {
			src.Description = v
			break
		}
	}
	if len(src.CommonLabels) == 0 && len(d.Alerts) > 0 {
		src.CommonLabels = commonOf(d.Alerts)
	}
	src.Title = cmp.Or(d.GroupLabels["alertname"], src.CommonLabels["alertname"])
	if src.Title == "" {
		src.Title = strings.Join(d.GroupLabels.Values(), " ")
		src.TitleFromGroupKey = src.Title != ""
	}
	for _, a := range d.Alerts {
		firing := a.Status == templates.StatusFiring
		sa := SourceAlert{Fingerprint: a.Fingerprint, Labels: a.Labels, Annotations: a.Annotations,
			StartsAt: a.StartsAt, GeneratorURL: a.GeneratorURL, Firing: firing}
		if !a.EndsAt.IsZero() {
			ends := a.EndsAt
			sa.EndsAt = &ends
		}
		if firing {
			src.Status = ColourFiring
		}
		if !a.StartsAt.IsZero() && a.StartsAt.Before(src.StartedAt) {
			src.StartedAt = a.StartsAt
		}
		src.Alerts = append(src.Alerts, sa)
	}
	return src
}

// Keep the original webhook order until the consumer chooses its ordering.
// A profile uses it for ties. C-38 sorts active Alerts first, newest first.
func legacySnapshotOrder(src *Source) *Source {
	slices.SortStableFunc(src.Alerts, func(a, b SourceAlert) int {
		if a.Firing != b.Firing {
			if a.Firing {
				return -1
			}
			return 1
		}
		return b.StartsAt.Compare(a.StartsAt)
	})
	return src
}

// commonOf are the labels every Alert has with the same value.
func commonOf(alerts templates.Alerts) templates.KV {
	out := maps.Clone(alerts[0].Labels)
	for _, a := range alerts[1:] {
		for k, v := range out {
			if other, ok := a.Labels[k]; !ok || other != v {
				delete(out, k)
			}
		}
	}
	return out
}

// example is the built-in example of a dry run without Stored Snapshots: two firing Alerts of one rule in a
// production cluster, ten minutes old.
func (r *Renderer) example(set settings) *Source {
	return r.exampleOf(set, "checkout-1", "checkout-2")
}

// exampleOf is the built-in example with one firing Alert per pod.
func (r *Renderer) exampleOf(set settings, pods ...string) *Source {
	now := r.business.Now().UTC()
	alert := func(pod string) templates.Alert {
		return templates.Alert{Status: templates.StatusFiring,
			Labels: templates.KV{"alertname": "HighErrorRate", "cluster": "prod", "namespace": "shop", "pod": pod,
				"severity": "critical"},
			Annotations: templates.KV{"summary": "Error rate above 5%",
				"description": "The checkout service answers 5% of requests with errors.",
				"runbook_url": "https://runbooks.example.org/high-error-rate"},
			StartsAt: now.Add(-10 * time.Minute), GeneratorURL: "https://prometheus.example.org/graph",
			Fingerprint: "example-" + pod}
	}
	alerts := make(templates.Alerts, 0, len(pods))
	for _, pod := range pods {
		alerts = append(alerts, alert(pod))
	}
	return r.sampleSource(templates.Data{Status: templates.StatusFiring, Alerts: alerts,
		GroupLabels:       templates.KV{"alertname": "HighErrorRate"},
		CommonLabels:      commonOf(alerts),
		CommonAnnotations: alerts[0].Annotations}, set)
}

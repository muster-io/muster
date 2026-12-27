// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/internalalerts"
	"github.com/muster-io/muster/internal/links"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages/dbgen"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/templates"
)

// Config is what a Renderer needs: the Organization, the main pool that previews and dry runs read, MUSTER_PUBLIC_URL
// for the links to Muster, the business clock of `now` and of the template error state, the real clock of the
// sandbox's execution limit and of the render durations, the Keyring that signs the buttons (nil leaves them
// unsigned), the logger, MUSTER_RUNBOOK_BASE_URL, the links of Alert Groups and the Account links of the users a
// footer names (nil for none).
type Config struct {
	OrgID       int64
	DB          Pool
	PublicURL   string
	Business    clock.Clock
	Real        clock.Clock
	Keys        buttons.Keys
	Log         *logging.Logger
	RunbookBase string
	Links       Links
	Names       Names
}

// Links are the links of an Alert Group and the preview of a Link rule's URL template (C-12.FR-9), declared by their
// consumer; *links.Service implements them.
type Links interface {
	Evaluate(ctx context.Context, db links.DBTX, in links.Input) ([]links.Link, error)
	EvaluateProfile(ctx context.Context, db links.DBTX, in links.Input, selection links.Selection) (links.ProfileResult, error)
	RenderURL(ctx context.Context, db links.DBTX, source string, in links.Input) (string, error)
}

// Names are the user the footer of an Alert Group names, and its Assignees by id, by the identity spaces where their
// Account link lets the messenger mention them (C-12.FR-12, C-32.FR-12), declared by their consumer; *mentions.Service
// implements them.
type Names interface {
	FooterUsers(ctx context.Context, db mentions.DBTX, groupID int64) (map[string]mentions.User, error)
	AssigneeUsers(ctx context.Context, db mentions.DBTX, groupID int64) (map[int64]map[string]mentions.User, error)
}

// Renderer renders the messages of an Organization (C-12): Root messages, with a Route's templates or the default
// content and the Fallback template when a template fails; Thread replies; Storm summaries; previews and dry runs.
type Renderer struct {
	pinned    func(context.Context, DBTX, int64) (*Presentation, error)
	orgID     int64
	db        Pool
	publicURL string
	business  clock.Clock
	real      clock.Clock
	keys      buttons.Keys
	log       *logging.Logger
	internal  *internalalerts.Raiser
	sandbox   *templates.Sandbox
	links     Links
	names     Names
	requests  RequestPreviewer

	mu    sync.Mutex
	cache map[string]*templates.Template
	// queries are the queries of the package over a pool or a transaction; tests replace them.
	queries func(db DBTX) queries
}

// queries are the queries of the package and the Internal alerts it raises and resolves.
type queries interface {
	GetRenderGroup(ctx context.Context, arg dbgen.GetRenderGroupParams) (dbgen.GetRenderGroupRow, error)
	ListRenderAssignees(ctx context.Context, arg dbgen.ListRenderAssigneesParams) ([]dbgen.ListRenderAssigneesRow,
		error)
	GetGroupIDByPublicID(ctx context.Context, arg dbgen.GetGroupIDByPublicIDParams) (dbgen.GetGroupIDByPublicIDRow,
		error)
	ListRenderAlerts(ctx context.Context, arg dbgen.ListRenderAlertsParams) ([]dbgen.ListRenderAlertsRow, error)
	GetPreviewMembership(ctx context.Context, arg dbgen.GetPreviewMembershipParams) (dbgen.GetPreviewMembershipRow, error)
	ListPreviewAlerts(ctx context.Context, arg dbgen.ListPreviewAlertsParams) ([]dbgen.ListPreviewAlertsRow, error)
	ListProfileLinkOwners(ctx context.Context, arg dbgen.ListProfileLinkOwnersParams) ([]dbgen.ListProfileLinkOwnersRow, error)
	GetProfileAlerts(ctx context.Context, arg dbgen.GetProfileAlertsParams) (dbgen.GetProfileAlertsRow, error)
	ListAlertsByFingerprint(ctx context.Context, arg dbgen.ListAlertsByFingerprintParams) (
		[]dbgen.ListAlertsByFingerprintRow, error)
	GetThreadPreview(ctx context.Context, arg dbgen.GetThreadPreviewParams) (dbgen.GetThreadPreviewRow, error)
	GetThreadNotice(ctx context.Context, arg dbgen.GetThreadNoticeParams) ([]byte, error)
	ListLegacyThreadAlerts(ctx context.Context, arg dbgen.ListLegacyThreadAlertsParams) ([]dbgen.ListLegacyThreadAlertsRow, error)
	GetReplyEntry(ctx context.Context, arg dbgen.GetReplyEntryParams) (dbgen.GetReplyEntryRow, error)
	GetPreviewRoute(ctx context.Context, arg dbgen.GetPreviewRouteParams) (dbgen.GetPreviewRouteRow, error)
	GetRenderSettings(ctx context.Context, orgID int64) (dbgen.GetRenderSettingsRow, error)
	ListRouteSnapshots(ctx context.Context, arg dbgen.ListRouteSnapshotsParams) ([]dbgen.ListRouteSnapshotsRow, error)
	GetSnapshotBody(ctx context.Context, arg dbgen.GetSnapshotBodyParams) ([]byte, error)
	GetSnapshotRetention(ctx context.Context, orgID int64) (int64, error)
	SetTemplateError(ctx context.Context, arg dbgen.SetTemplateErrorParams) ([]string, error)
	ClearTemplateError(ctx context.Context, arg dbgen.ClearTemplateErrorParams) ([]string, error)
	internalalerts.Store
}

// pgQueries are the queries over a pool or a transaction.
type pgQueries struct {
	*dbgen.Queries
	internalalerts.Store
}

// q are the queries over db.
func (r *Renderer) q(db DBTX) queries {
	return r.queries(db)
}

// New is the Renderer of cfg.
func New(cfg Config) *Renderer {
	return &Renderer{orgID: cfg.OrgID, db: cfg.DB, publicURL: strings.TrimSuffix(cfg.PublicURL, "/"), business: cfg.Business,
		real: cfg.Real, keys: cfg.Keys, log: cfg.Log, internal: internalalerts.NewRaiser(cfg.OrgID, cfg.RunbookBase),
		sandbox: templates.New(cfg.Business, cfg.Real), cache: map[string]*templates.Template{},
		links: cfg.Links, names: cfg.Names,
		queries: func(db DBTX) queries {
			return pgQueries{Queries: dbgen.New(db), Store: internalalerts.NewStore(db)}
		}}
}

// DBTX is the pool, connection or transaction the Renderer reads and writes through.
type DBTX = dbgen.DBTX

// Pool also starts a consistent, read-only snapshot for a Message profile preview.
type Pool interface {
	DBTX
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}

// The samples and Routes a preview names that do not exist in the Organization, or a Stored Snapshot past
// retention.stored_snapshots.
var (
	ErrNotFound         = errors.New("no such alert group")
	ErrRouteNotFound    = errors.New("no such route")
	ErrSnapshotNotFound = errors.New("no such stored snapshot")
)

// ReadAlerts caps the C-38 read. Message profiles compare every eligible Alert before limiting the rows.
const ReadAlerts = 1000

// Source is an Alert Group as its messages show it, read through the transaction of the change, with the
// Organization's time zone, start of the working day (organization.workday_start, HH:MM) and first day of the week
// (organization.week_start, monday to sunday), which the labels of the Snooze presets name (C-10.FR-18), and its
// Instance labels, which name the Alerts first (C-29.FR-3). Teams are the names of the Alert Group's Teams in the
// order they joined (C-25.FR-6), and Description the description annotation of its first Alert that has one, set
// once like the summary (C-29.FR-1); an Alert Group created before 0.2.0 has none. Buttons is the
// button set of the Destination a test message or a preview is for, which TestRoot applies (C-16.FR-4); nil shows
// every button. Delivery applies each Destination's set to the Root messages it stores (ShownButtons).
type Source struct {
	selection previewSelection
	// Retain the live Route and Organization settings for outgoing webhooks.
	requestZone, requestLanguage string

	presentation      *Presentation
	ID                int64
	PublicID          string
	Number            int64
	Title             string
	TitleFromGroupKey bool
	Summary           string
	Description       string
	Status            string
	SeverityLevel     string
	Urgent            bool
	KeyLabels         []string
	KeyValues         map[string]string
	CommonLabels      map[string]string
	CommonAnnotations map[string]string
	FiringCount       int64
	ReopenCount       int64
	ResolvedByKind    string
	ResolveReason     string
	ResolveReasonText string
	AcknowledgedAt    *time.Time
	ResolvedAt        *time.Time
	Escalating        bool
	SnoozeUntil       *time.Time
	SnoozeNoEnd       bool
	Unclaimed         bool
	StartedAt         time.Time
	Route             RouteRef
	TimeZone          string
	WorkdayStart      string
	WeekStart         string
	InstanceLabels    []string
	Teams             []string
	Owner             string
	SnoozedBy         string
	ResolvedBy        string
	Alerts            []SourceAlert
	TotalAlerts       int64
	// Links are its links after "Open in Muster"; FooterUsers the user its footer names, by the identity spaces
	// where their Account link lets the messenger mention them.
	Links       []links.Link
	FooterUsers map[string]mentions.User
	Buttons     *buttons.Set
	// Assignees are its Assignees, whom item 7 names before an acknowledgement (C-29.FR-1, C-32.FR-12), and
	// ChainsStopped whether its acknowledgement stopped running chains, which item 7 says after it.
	Assignees     []SourceAssignee
	ChainsStopped bool
	// MaintenanceUntil is, for an Alert Group that Maintenance windows keep back, the end that the mark of its Root
	// messages names (C-34.FR-11), which a preview and a test message of it show as delivery does (C-38.FR-10, FR-17);
	// zero when none keeps it back, for the example and for what delivery renders, which adds the mark itself.
	MaintenanceUntil time.Time
	// AttachedTo is the main Alert Group it is attached to, nil while it lives on its own, whose line its Root messages
	// are then (C-37.FR-10); AttachedNumbers are the first numbers of the Alert Groups attached to it, in order, of
	// AttachedCount in all, which the line of a main Alert Group names (C-37.FR-11); ResolvedWith is the number of the
	// main Alert Group whose resolve resolved it, 0 for none (C-37.FR-6).
	AttachedTo      *MainRef
	AttachedNumbers []int64
	AttachedCount   int64
	ResolvedWith    int64
	// teamNames are the names of its Teams and hasAssignees whether it has Assignees, as the read of the Alert Group
	// found them; Load takes the Teams and reads the Assignees only then.
	teamNames    []string
	hasAssignees bool
}

// MainRef is the main Alert Group of an attached one as its line names it: its public_id, number and title.
type MainRef struct {
	PublicID string
	Number   int64
	Title    string
}

// SourceAssignee is an Assignee of an Alert Group: the User by id and display name, the name of the owning Team of
// their chain, empty for none, and the User by the identity spaces where their Account link lets the messenger mention
// them.
type SourceAssignee struct {
	ID    int64
	Name  string
	Team  string
	Links map[string]mentions.User
}

// RouteRef is the Route of an Alert Group as its messages use it: its templates — nil for the built-in one — the
// template its error state is about, empty when there is none, its effective "Labels in the message" (C-29.FR-2) and
// its message layout (C-38.FR-2).
type RouteRef struct {
	ID              int64
	PublicID        string
	Name            string
	Language        string
	SnoozeDurations []int64
	RootMessage     *string
	Line            *string
	// AckTimeoutNotice is the Route's ack_timeout_notice template, nil for the built-in one.
	AckTimeoutNotice *string
	ErrorTemplate    string
	MessageLabels    []string
	// Layout is the Route's message layout, nil for Muster's default (DefaultLayout); a preview or a test message sets
	// an unsaved one here.
	Layout *LayoutSettings
	// layoutError says why the stored layout of the Route could not be read, which then renders as Muster's default;
	// Settle logs it. Empty for any other.
	layoutError string
}

// layout is the message layout r renders with.
func (r RouteRef) layout() LayoutSettings {
	if r.Layout == nil {
		return DefaultLayout(CompactAlertsListed)
	}
	return *r.Layout
}

// SourceAlert is one Alert of an Alert Group.
type SourceAlert struct {
	superseded   bool
	sampleIndex  int
	threadValues *threadValues
	// Only an Alert Group read for a profile supplies membership identity.
	AlertID       int64             `json:"alert_id"`
	IntegrationID string            `json:"integration_id"`
	Episode       int64             `json:"episode"`
	Fingerprint   string            `json:"fingerprint"`
	Labels        map[string]string `json:"labels"`
	Annotations   map[string]string `json:"annotations"`
	StartsAt      time.Time         `json:"starts_at"`
	EndsAt        *time.Time        `json:"ended_at"`
	GeneratorURL  string            `json:"generator_url"`
	Firing        bool              `json:"firing"`
}

// readRenderAlerts supplies the same bounded context to live templates and
// read-only notice previews, without evaluating links or touching delivery.
func (r *Renderer) readRenderAlerts(ctx context.Context, db DBTX, src *Source, checkLatest bool) error {
	rows, err := r.q(db).ListRenderAlerts(ctx, dbgen.ListRenderAlertsParams{OrgID: r.orgID,
		AlertGroupID: src.ID, Lim: ReadAlerts, CheckLatest: checkLatest})
	if err != nil {
		return fmt.Errorf("read the alerts of alert group #%d: %w", src.Number, err)
	}
	for _, a := range rows {
		src.TotalAlerts = a.Total
		sa := SourceAlert{Fingerprint: a.Fingerprint, Labels: jsonMap(a.Labels), Annotations: jsonMap(a.Annotations),
			StartsAt: a.StartsAt.UTC(), GeneratorURL: a.GeneratorUrl.String, Firing: a.State == "firing"}
		if checkLatest {
			sa.AlertID, sa.Episode, sa.superseded = a.AlertID, a.Episode, a.Superseded
		}
		if a.EndedAt.Valid {
			t := a.EndedAt.Time.UTC()
			sa.EndsAt = &t
		}
		src.Alerts = append(src.Alerts, sa)
	}
	return nil
}

// Load reads the Alert Group groupID and its Alerts through db.
func (r *Renderer) Load(ctx context.Context, db DBTX, groupID int64) (*Source, error) {
	return r.withAlerts(ctx, db, groupID, r.loadGroup)
}

func (r *Renderer) withAlerts(ctx context.Context, db DBTX, groupID int64, load func(context.Context, DBTX, int64) (*Source, error)) (*Source, error) {
	src, err := load(ctx, db, groupID)
	if err != nil {
		return nil, err
	}
	if err := r.readRenderAlerts(ctx, db, src, src.presentation != nil); err != nil {
		return nil, err
	}
	src.Teams = src.teamNames
	if err := r.withLinks(ctx, db, src); err != nil {
		return nil, err
	}
	// The footer of a firing Alert Group names no user.
	if r.names != nil && src.Status != ColourFiring {
		if src.FooterUsers, err = r.names.FooterUsers(ctx, db, groupID); err != nil {
			return nil, err
		}
	}
	if err := r.withAssignees(ctx, db, src, true); err != nil {
		return nil, err
	}
	return src, nil
}

// withAssignees reads the Assignees of src through db while it is firing and has any, each with their Account links,
// once per person and Team.
func (r *Renderer) withAssignees(ctx context.Context, db DBTX, src *Source, includeLinks bool) error {
	if src.Status != ColourFiring || !src.hasAssignees {
		return nil
	}
	rows, err := r.q(db).ListRenderAssignees(ctx, dbgen.ListRenderAssigneesParams{OrgID: r.orgID,
		AlertGroupID: src.ID})
	if err != nil {
		return fmt.Errorf("read the assignees of alert group #%d: %w", src.Number, err)
	}
	if len(rows) == 0 {
		return nil
	}
	var linked map[int64]map[string]mentions.User
	if includeLinks && r.names != nil {
		if linked, err = r.names.AssigneeUsers(ctx, db, src.ID); err != nil {
			return err
		}
	}
	for _, a := range rows {
		if slices.ContainsFunc(src.Assignees, func(s SourceAssignee) bool {
			return s.ID == a.UserID && s.Team == a.TeamName
		}) {
			continue
		}
		src.Assignees = append(src.Assignees, SourceAssignee{ID: a.UserID, Name: a.Name, Team: a.TeamName,
			Links: linked[a.UserID]})
	}
	return nil
}

// withLinks computes the links of src through db (C-12.FR-9).
func (r *Renderer) withLinks(ctx context.Context, db DBTX, src *Source) error {
	// The profile reader selects the channel's frozen IDs before evaluating
	// anything, including templates that would report a live failure.
	if r.links == nil || src.presentation != nil {
		return nil
	}
	var err error
	src.Links, err = r.links.Evaluate(ctx, db, r.linkInput(src))
	return err
}

// linkInput is src as its links are computed from: the values as received.
func (r *Renderer) linkInput(src *Source) links.Input {
	return links.Input{Group: src.PublicID, Route: src.Route.PublicID, Data: r.data(src)}
}

// Presentation is independent of its sources. The legacy column on the row
// selects the previous heading, Alert lines and template semantics. A later
// Destination uses its own channel from the same creation, even after Reopen.
type Presentation struct {
	DocumentHash []byte `json:"-"`
	// These columns are read next to the document. The document cannot
	// choose its own version or claim an earlier attempt.
	ProfileID       string                             `json:"-"`
	ContentRevision int64                              `json:"-"`
	Revision        int64                              `json:"-"`
	Legacy          bool                               `json:"-"`
	LabelsReset     bool                               `json:"-"`
	Unreadable      bool                               `json:"-"`
	Tracked         bool                               `json:"-"`
	Channels        map[string]messageprofiles.Channel `json:"channels"`
	Layouts         map[string]routing.MessageLayout   `json:"layouts,omitempty"`
	Styles          messageprofiles.Styles             `json:"status_styles"`
	Exclusions      []string                           `json:"label_exclusions"`
	Route           string                             `json:"route"`
	Language        string                             `json:"language"`
	SnoozeDurations []int64                            `json:"snooze_durations_seconds"`
	Root            string                             `json:"template_root_message"`
	Line            string                             `json:"template_line"`
	AckTimeout      string                             `json:"template_ack_timeout_notice"`
	OwnLabels       bool                               `json:"own_message_labels"`
	OwnLayout       bool                               `json:"own_message_layout"`
	Labels          []string                           `json:"message_labels"`
	DisplayGroupKey []string                           `json:"display_group_key"`
	TimeZone        string                             `json:"time_zone"`
	WorkdayStart    string                             `json:"workday_start"`
	WeekStart       string                             `json:"week_start"`
	SeverityLabel   string                             `json:"severity_label"`
	TeamLabel       string                             `json:"team_label"`
	InstanceLabels  []string                           `json:"instance_labels"`
	// Only Root arguments changed by a later edit need a signed revision.
	SnoozeButtonRevisions map[int]uint64 `json:"snooze_button_revisions,omitempty"`
}

// SetPinnedPresentations installs the phase-aware reader. All
// delivery paths use it, including re-publication and a later Destination.
func (r *Renderer) SetPinnedPresentations(f func(context.Context, DBTX, int64) (*Presentation, error)) {
	r.pinned = f
}

// UsesPinnedPresentations reports which renderer this process has enabled.
// A Compact Root can be identical on both sides of the upgrade.
func (r *Renderer) UsesPinnedPresentations() bool { return r != nil && r.pinned != nil }

// HasPresentation is the phase observed in the delivery transaction.
func (src *Source) HasPresentation() bool { return src.presentation != nil }

func (src *Source) usePresentation(p *Presentation) {
	if src.presentation == nil {
		src.requestZone, src.requestLanguage = src.TimeZone, src.Route.Language
	}
	src.presentation = p
	if p.Unreadable {
		return
	}
	src.TimeZone, src.WorkdayStart, src.WeekStart = p.TimeZone, p.WorkdayStart, p.WeekStart
	src.InstanceLabels, src.Route.MessageLabels = p.InstanceLabels, p.Labels
	src.Route.Language, src.Route.SnoozeDurations = p.Language, p.SnoozeDurations
	text := func(v string) *string {
		if v == "" {
			return nil
		}
		return &v
	}
	src.Route.RootMessage, src.Route.Line = text(p.Root), text(p.Line)
	src.Route.AckTimeoutNotice = text(p.AckTimeout)
}

// Historical groups and explicit Route templates use the group's own
// compatibility projection without re-reading its parent.
func (src *Source) forMarkup(markup Markup) *Source {
	if src.presentation == nil {
		return src
	}
	name := channelName(markup)
	layout, ok := src.presentation.Layouts[name]
	if !ok {
		return src
	}
	out := *src
	l := LayoutSettings(layout)
	out.Route.Layout = &l
	// FreezeLegacy materialized the initial computed list. Only a later
	// explicit reset replaces it with the resolved parent for each channel.
	if !src.presentation.Legacy || src.presentation.OwnLabels || src.presentation.LabelsReset {
		out.Route.MessageLabels = src.presentation.Channels[name].LegacyLabels(src.presentation.Labels)
	}
	return &out
}

// loadGroup reads the Alert Group groupID without its Alerts.
func (r *Renderer) loadGroup(ctx context.Context, db DBTX, groupID int64) (*Source, error) {
	src, err := r.groupSample(ctx, db, groupID)
	if err != nil || r.pinned == nil {
		return src, err
	}
	p, err := r.pinned(ctx, db, groupID)
	if err != nil {
		return nil, err
	}
	if p != nil {
		src.usePresentation(p)
	}
	return src, nil
}

// A draft preview uses the Alert Group as sample data only. Its selected
// Route and draft settings never depend on the delivery overlay.
func (r *Renderer) groupSample(ctx context.Context, db DBTX, groupID int64) (*Source, error) {
	g, err := r.q(db).GetRenderGroup(ctx, dbgen.GetRenderGroupParams{OrgID: r.orgID, ID: groupID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read alert group %d for its message: %w", groupID, err)
	}
	src := &Source{ID: g.ID, PublicID: g.PublicID, Number: g.Number, Title: g.Title,
		TitleFromGroupKey: g.TitleFromGroupKey, Summary: g.Summary.String,
		Description: g.Description.String,
		Status:      g.Status, SeverityLevel: g.SeverityLevel, Urgent: g.Urgent, KeyLabels: g.GroupKeyLabels,
		KeyValues: jsonMap(g.GroupKeyValues), CommonLabels: jsonMap(g.CommonLabels),
		CommonAnnotations: jsonMap(g.CommonAnnotations), FiringCount: g.FiringAlertCount, ReopenCount: g.ReopenCount,
		ResolvedByKind: g.ResolvedByKind.String, ResolveReason: g.ResolveReason.String,
		ResolvedAt: timeOf(g.ResolvedAt), AcknowledgedAt: timeOf(g.AcknowledgedAt),
		ResolveReasonText: g.ResolveReasonText.String, Escalating: g.Escalating,
		SnoozeUntil: timeOf(g.SnoozeUntil), SnoozeNoEnd: g.SnoozeNoEnd, Unclaimed: g.Unclaimed,
		StartedAt: g.CreatedAt.UTC(), TimeZone: g.TimeZone, WorkdayStart: g.WorkdayStart, WeekStart: g.WeekStart,
		InstanceLabels: g.InstanceLabels, Owner: g.OwnerName, SnoozedBy: g.SnoozedByName, ResolvedBy: g.ResolvedByName,
		ChainsStopped: g.ChainsStopped,
		Route: RouteRef{ID: g.RouteID, PublicID: g.RoutePublicID, Name: g.RouteName, Language: g.Language,
			SnoozeDurations: g.SnoozeDurationsSeconds, RootMessage: textOf(g.TemplateRootMessage),
			Line: textOf(g.TemplateLine), AckTimeoutNotice: textOf(g.TemplateAckTimeoutNotice),
			ErrorTemplate: g.TemplateErrorTemplate.String,
			MessageLabels: routing.MessageLabels(g.MessageLabels, g.RouteGroupKey, g.SeverityLabel, g.TeamLabel)},
		teamNames: g.TeamNames, hasAssignees: g.HasAssignees, AttachedNumbers: g.AttachedNumbers,
		AttachedCount: g.AttachedCount, ResolvedWith: g.ResolvedWithNumber}
	if src.teamNames == nil {
		src.teamNames = []string{}
	}
	if g.AttachedToPublicID != "" {
		src.AttachedTo = &MainRef{PublicID: g.AttachedToPublicID, Number: g.AttachedToNumber, Title: g.AttachedToTitle}
	}
	if g.MessageLayout != nil {
		layout, err := ParseLayout(g.MessageLayout)
		if err != nil {
			src.Route.layoutError = err.Error()
		} else {
			src.Route.Layout = &layout
		}
	}
	return src, nil
}

func jsonMap(b []byte) map[string]string {
	m := map[string]string{}
	_ = json.Unmarshal(b, &m) // the columns are JSON objects of strings (schema.md)
	return m
}

func timeOf(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	u := t.Time.UTC()
	return &u
}

func textOf(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

// Failure is a Route template that failed while rendering a message: its kind and the error with its position.
type Failure struct {
	profileDetail string
	Template      string
	Error         *templates.Error
}

// Detail is the failure as the Timeline and the Route show it: "root_message template failed: line 4, column 7: …".
func (f Failure) Detail() string {
	if f.profileDetail != "" {
		return f.profileDetail
	}
	return f.Template + " template failed: " + f.Error.Error()
}

// Rendered is a Root message, the key that signed its buttons, the Route template that failed, if any — the message
// is then the Fallback template — and the Route templates that rendered.
type Rendered struct {
	Message  Message
	KeyID    string
	Failure  *Failure
	Rendered []string
}

// Root renders the Root message of src for a markup (C-29.FR-1, FR-5, C-12.FR-6): Muster's colour, heading with the
// status word, fields, links, notices, footer and buttons around the body of the Route's root_message template or the
// compact default content with the Route's line template; when a Route template fails, the Fallback template. In CommonMark and mrkdwn it also carries
// the Route's Snooze durations, for a bridge's commands line and Slack's Snooze menu, and in CommonMark the Owner of an
// acknowledged Alert Group with whether its acknowledgement stopped chains, and the Assignees of a firing one, for the
// `owner`, the notices and the `assignees` of a bridge's layout.
func (r *Renderer) Root(src *Source, markup Markup) Rendered {
	// Only delivery substitutes the attached line. A Destination test or layout preview uses the Alert Group
	// as sample data for the layout being tested, including its heading and buttons (C-16.FR-4, C-38.FR-10).
	if src.AttachedTo != nil {
		return Rendered{Message: r.attachedLine(src, language(src.Route.Language), markup)}
	}
	if src.presentation == nil {
		return r.root(src, markup, true)
	}
	if src.presentation.Unreadable {
		return r.profileMinimum(src)
	}
	projected, buttons := src.forMarkup(markup).profileCompatibility(markup)
	rd := r.root(projected, markup, buttons)
	if !buttons {
		rd.Message.Buttons = nil
		rd.KeyID = ""
	}
	return rd
}

// adapterFields are shared by both layouts. Bridge commands and Slack
// menus use Snooze arguments as indices into the pinned Route durations.
func (m *Message) adapterFields(src *Source, markup Markup) {
	if markup == MarkupCommonMark || markup == MarkupMrkdwn {
		m.SnoozeSeconds = slices.Clone(src.Route.SnoozeDurations)
	}
	if markup == MarkupCommonMark && src.Status == ColourAcknowledged {
		m.Owner, m.ChainsStopped = Value(src.Owner), src.ChainsStopped
	}
	if markup == MarkupCommonMark && src.Status == ColourFiring {
		for _, a := range src.Assignees {
			m.Assignees = append(m.Assignees, Person{Name: Value(a.Name), Team: Value(a.Team)})
		}
	}
}

// root renders the Root message of src, with its buttons signed when sign is set, in the Route's message layout
// (C-38.FR-2): its fields, the order of its blocks, the blocks it shows and the other links. A root_message template
// renders the summary, the description, the key labels and the Alert list as one body, which stands at the place of the
// first of them in the layout's order (C-38.FR-8); the Fallback template ignores the layout.
func (r *Renderer) root(src *Source, markup Markup, sign bool) Rendered {
	// The earlier template still receives its original bounded .Alerts.
	// Compact fields and rows use only the latest eligible memberships.
	templateSource := src
	if src.presentation != nil && slices.ContainsFunc(src.Alerts, func(a SourceAlert) bool { return a.superseded }) {
		copyOf := *src
		copyOf.Alerts = slices.DeleteFunc(slices.Clone(src.Alerts), func(a SourceAlert) bool { return a.superseded })
		copyOf.TotalAlerts -= int64(len(src.Alerts) - len(copyOf.Alerts))
		src = &copyOf
	}
	lang := language(src.Route.Language)
	start := r.real.Now()
	defer func() { observe(TemplateRootMessage, r.real.Now().Sub(start)) }()
	layout := src.Route.layout()
	m, keyID := r.frame(src, lang, sign, layout)
	m.adapterFields(src, markup)
	out := Rendered{KeyID: keyID}
	// The Fallback template keeps every label in Muster's default frame: the fields of C-29.FR-1 and every link.
	fallback := func() Message {
		if src.presentation != nil {
			return m
		}
		m.Fields, m.Links, m.Order = fields(src, lang, DefaultLayout(CompactAlertsListed)), r.messageLinks(src, lang,
			true), nil
		return r.fallback(m, src, lang)
	}
	if t := src.Route.RootMessage; t != nil {
		body, err := r.execute(TemplateRootMessage, *t, SafeData(r.data(templateSource), markup))
		if err != nil {
			out.Failure = &Failure{Template: TemplateRootMessage, Error: sandboxError(err)}
			out.Message = fallback()
			return out
		}
		m.Body = &Body{Text: Neutralize(body), Markup: markup}
		m.Order = orderFor(m, layout, markup)
		out.Rendered = append(out.Rendered, TemplateRootMessage)
		out.Message = m
		return out
	}
	if fail := r.compactBody(&m, src, markup, layout); fail != nil {
		out.Failure = fail
		if m.AlertsLine != nil {
			// The pinned historical Line already substituted only failed
			// rows. Preserve the original block order and failure evidence.
			m.Order = orderFor(m, layout, markup)
			out.Message = m
			return out
		}
		out.Message = fallback()
		return out
	}
	m.Order = orderFor(m, layout, markup)
	if src.Route.Line != nil && m.AlertsLine != nil && len(m.AlertsLine.Lines) > 0 {
		out.Rendered = append(out.Rendered, TemplateLine)
	}
	out.Message = m
	return out
}

// ShownButtons is the Root message m with only the buttons that set shows on a Route with the Snooze durations given,
// in seconds, in their order (C-28.FR-8): Unsnooze always; a Thread reply, a Storm summary and a nil set keep every
// button, and so does a set of every button, which leaves m as it is.
func ShownButtons(m Message, set *buttons.Set, durations []int64) Message {
	if set == nil || set.All || m.Kind != KindRoot {
		return m
	}
	out := m
	out.Buttons = slices.DeleteFunc(slices.Clone(m.Buttons), func(b Button) bool {
		return !set.Shows(buttons.Button{Command: b.Command, Argument: b.Argument}, durations)
	})
	if out.Buttons == nil {
		out.Buttons = []Button{}
	}
	return out
}

// observe records the time a template of a kind took (C-12.FR-13).
func observe(kind string, d time.Duration) {
	metrics.TemplateRenderDuration.With(kind).Update(d.Seconds())
}

// compile parses a template once and keeps it; the cache is emptied when it grows past its size.
func (r *Renderer) compile(kind, source string) (*templates.Template, error) {
	key := kind + "\x00" + source
	r.mu.Lock()
	t, ok := r.cache[key]
	r.mu.Unlock()
	if ok {
		return t, nil
	}
	t, err := r.sandbox.Parse(kind, source)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	if len(r.cache) >= cacheSize {
		clear(r.cache)
	}
	r.cache[key] = t
	r.mu.Unlock()
	return t, nil
}

// cacheSize bounds the parsed templates the Renderer keeps.
const cacheSize = 512

// execute parses and runs a template on data.
func (r *Renderer) execute(kind, source string, data any) (string, error) {
	t, err := r.compile(kind, source)
	if err != nil {
		return "", err
	}
	return t.Execute(data)
}

// GroupURL is the page of an Alert Group in Muster, under MUSTER_PUBLIC_URL.
func (r *Renderer) GroupURL(publicID string) string {
	return r.publicURL + "/alert-groups/" + publicID
}

// routeURL is the Alert Group list of a Route in Muster.
func (r *Renderer) routeURL(publicID string) string {
	return r.publicURL + "/alert-groups?route=" + publicID
}

// data is the template data of src, as received: SafeData makes it safe for a markup. Times are in the
// Organization's time zone.
func (r *Renderer) data(src *Source) templates.Data {
	loc := location(src.TimeZone)
	d := templates.Data{Status: templates.StatusResolved, Alerts: make(templates.Alerts, 0, len(src.Alerts)),
		GroupLabels: templates.KV(clone(src.KeyValues)), CommonLabels: templates.KV(clone(src.CommonLabels)),
		CommonAnnotations: templates.KV(clone(src.CommonAnnotations)), ExternalURL: r.publicURL,
		AlertGroup: r.groupData(src)}
	for _, a := range src.Alerts {
		d.Alerts = append(d.Alerts, alertData(a, loc))
		if a.Firing {
			d.Status = templates.StatusFiring
		}
	}
	return d
}

// Data is the template data of src with alert data as received, unescaped for any markup: what the request templates
// of an outgoing webhook read, whose receiver's format Muster does not know (C-15.FR-3).
func (r *Renderer) Data(src *Source) templates.Data {
	if src.presentation != nil {
		request := *src
		request.TimeZone = src.requestZone
		return r.data(&request)
	}
	return r.data(src)
}

// RequestLanguage is the current Route language for outgoing webhooks.
func (src *Source) RequestLanguage() string {
	if src.presentation != nil {
		return src.requestLanguage
	}
	return src.Route.Language
}

func alertData(a SourceAlert, loc *time.Location) templates.Alert {
	out := templates.Alert{Status: templates.StatusResolved, Labels: templates.KV(clone(a.Labels)),
		Annotations: templates.KV(clone(a.Annotations)), StartsAt: a.StartsAt.In(loc),
		GeneratorURL: a.GeneratorURL, Fingerprint: a.Fingerprint}
	if a.Firing {
		out.Status = templates.StatusFiring
	}
	if a.EndsAt != nil {
		out.EndsAt = a.EndsAt.In(loc)
	}
	return out
}

func (r *Renderer) groupData(src *Source) templates.AlertGroup {
	return templates.AlertGroup{Number: src.Number, Title: src.Title, Summary: src.Summary, Status: src.Status,
		Route: src.Route.Name, SeverityLevel: src.SeverityLevel, Urgent: src.Urgent,
		StartedAt: src.StartedAt.In(location(src.TimeZone)), URL: r.GroupURL(src.PublicID), ReopenCount: src.ReopenCount,
		Owner: src.Owner}
}

func clone(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Settle records, in the transaction db of the render, what the Route templates of src came to (C-12.FR-6): a
// failure sets the Route's template error when none is set and raises MusterTemplateError; a template that rendered
// again clears the error about it and resolves the Internal alert. It returns what to run once the transaction
// committed: the counter muster_template_errors_total and the log lines.
func (r *Renderer) Settle(ctx context.Context, db DBTX, src *Source, failures []Failure, rendered []string) (
	func(context.Context), error) {
	q := r.q(db)
	now := r.business.Now().UTC()
	var after []func(context.Context)
	route, group := src.Route.PublicID, src.PublicID
	for _, f := range failures {
		names, err := q.SetTemplateError(ctx, dbgen.SetTemplateErrorParams{OrgID: r.orgID, ID: src.Route.ID, Now: now,
			Error: f.Detail(), Template: f.Template})
		if err != nil {
			return nil, fmt.Errorf("record the template error of route %s: %w", route, err)
		}
		if len(names) > 0 {
			if err := r.internal.Raise(ctx, q, now, internalalerts.TemplateError,
				internalalerts.Entity{ID: route, Name: names[0]}, map[string]string{"template": f.Template}); err != nil {
				return nil, err
			}
		}
		tmpl, detail := f.Template, f.Error.Error()
		after = append(after, func(ctx context.Context) {
			metrics.TemplateErrors.With(route, "", tmpl).Inc()
			r.log.Log(ctx, logging.FallbackTemplateUsed, logging.F("route", route), logging.F("group", group),
				logging.F("template", tmpl), logging.F("error", detail))
		})
	}
	if detail := src.Route.layoutError; detail != "" {
		// A stored layout that no longer reads renders as Muster's default: it is reported like a template that failed,
		// without the Route's template error or a failed delivery, since the message is whole.
		after = append(after, func(ctx context.Context) {
			r.log.Log(ctx, logging.FallbackTemplateUsed, logging.F("route", route), logging.F("group", group),
				logging.F("template", LayoutSetting), logging.F("error", detail))
		})
	}
	for _, t := range rendered {
		// A rendered root_message template also ends an error of the line template, which it puts out of use.
		if t != src.Route.ErrorTemplate && (t != TemplateRootMessage || src.Route.ErrorTemplate != TemplateLine) {
			continue
		}
		t := src.Route.ErrorTemplate
		ids, err := q.ClearTemplateError(ctx, dbgen.ClearTemplateErrorParams{OrgID: r.orgID, ID: src.Route.ID,
			Template: t})
		if err != nil {
			return nil, fmt.Errorf("clear the template error of route %s: %w", route, err)
		}
		if len(ids) == 0 {
			continue
		}
		if err := r.internal.Resolve(ctx, q, now, internalalerts.TemplateError,
			route); err != nil {
			return nil, err
		}
		after = append(after, func(ctx context.Context) {
			r.log.Log(ctx, logging.TemplateRecovered, logging.F("route", route), logging.F("template", t))
		})
	}
	return func(ctx context.Context) {
		for _, f := range after {
			f(ctx)
		}
	}, nil
}

// TemplateSaved clears the template error of the Route routeID and resolves MusterTemplateError, in the transaction
// db that saved a new template of the kind the error is about (C-12.FR-6).
func (r *Renderer) TemplateSaved(ctx context.Context, db DBTX, routeID int64, publicID string, kinds []string) error {
	if r.pinned != nil {
		return r.retireInheritedTemplate(ctx, db, routeID, kinds)
	}
	q := r.q(db)
	for _, kind := range kinds {
		ids, err := q.ClearTemplateError(ctx, dbgen.ClearTemplateErrorParams{OrgID: r.orgID, ID: routeID,
			Template: kind})
		if err != nil {
			return fmt.Errorf("clear the template error of route %s: %w", publicID, err)
		}
		if len(ids) > 0 {
			return r.internal.Resolve(ctx, q, r.business.Now().UTC(),
				internalalerts.TemplateError, publicID)
		}
	}
	return nil
}

// LateNote adds the note of a late Publication to m (C-11.FR-11): started and resolved in m's time zone.
func LateNote(m Message, started, resolved time.Time) Message {
	m.Notices = append(m.Notices, T(m.Language, "notice.late", Args{"started": NoteTime(started, m.TimeZone),
		"resolved": NoteTime(resolved, m.TimeZone)}))
	return m
}

// MaintenanceNote adds the mark of a Root message whose Alert Group a Maintenance window keeps back to m (C-34.FR-11):
// "In a Maintenance window until {time}", with until in m's time zone and its date, since a window may end on another
// day. Unlike the other notes it is part of the Desired state, so the Root messages are edited when it comes and goes,
// and the `layout` a bridge receives carries it among its notices (C-29.FR-8).
func MaintenanceNote(m Message, until time.Time) Message {
	m.Notices = append(append([]string{}, m.Notices...), T(m.Language, "notice.maintenance",
		Args{"time": FullTime(until, m.TimeZone)}))
	return m
}

// ReleasedNote adds to m the mark of a Root message first published when no Maintenance window kept its Alert Group
// back any more (C-34.FR-18): "Published after a Maintenance window that ended at {time}", with end in m's time zone,
// or "Published after a Maintenance window" when no window's end released it, end nil (C-34.FR-18 as revised). Like
// the notes of a late or republished Root message it is added at call time and never changes the hash of the Desired
// state; unlike them it is added to every call of the delivery, its Publication and its edits, so that it stays, and
// the `layout` a bridge receives carries it among its notices (C-29.FR-8).
func ReleasedNote(m Message, end *time.Time) Message {
	note := T(m.Language, "notice.maintenanceReleased", nil)
	if end != nil {
		note = T(m.Language, "notice.maintenanceEnded", Args{"time": NoteTime(*end, m.TimeZone)})
	}
	m.Notices = append(append([]string{}, m.Notices...), note)
	return m
}

// DeletedNote adds the note of a Root message published again after it was deleted in the messenger (C-11.FR-13).
func DeletedNote(m Message, at time.Time) Message {
	m.Notices = append(m.Notices, T(m.Language, "notice.deleted", Args{"time": NoteTime(at, m.TimeZone)}))
	return m
}

// FinalEdit is the last state of a Root message in a Destination it leaves (C-11.FR-14): what it shows with the
// note "No longer updated here" and the link to Muster, and no buttons, since nothing there is answered any more.
func FinalEdit(m Message, link string) Message {
	m.Notices = append(append([]string{}, m.Notices...), T(m.Language, "notice.final", Args{"link": link}))
	m.Buttons = []Button{}
	return m
}

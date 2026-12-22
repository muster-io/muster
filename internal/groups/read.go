// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/links"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/publicid"
	"github.com/muster-io/muster/internal/routing"
)

// readQueries are the queries of the reads and of muster_alert_groups.
type readQueries interface {
	GetGroup(ctx context.Context, arg dbgen.GetGroupParams) (dbgen.GetGroupRow, error)
	GetGroupID(ctx context.Context, arg dbgen.GetGroupIDParams) (dbgen.GetGroupIDRow, error)
	ListIntegrationRefs(ctx context.Context, arg dbgen.ListIntegrationRefsParams) ([]dbgen.ListIntegrationRefsRow,
		error)
	ListUserRefs(ctx context.Context, arg dbgen.ListUserRefsParams) ([]dbgen.ListUserRefsRow, error)
	ListServiceAccountRefs(ctx context.Context, arg dbgen.ListServiceAccountRefsParams) (
		[]dbgen.ListServiceAccountRefsRow, error)
	ListGroupAlerts(ctx context.Context, arg dbgen.ListGroupAlertsParams) ([]dbgen.ListGroupAlertsRow, error)
	ListAlertGroupKeys(ctx context.Context, arg dbgen.ListAlertGroupKeysParams) ([]dbgen.ListAlertGroupKeysRow, error)
	ListTimelineDesc(ctx context.Context, arg dbgen.ListTimelineDescParams) ([]dbgen.ListTimelineDescRow, error)
	ListTimelineAsc(ctx context.Context, arg dbgen.ListTimelineAscParams) ([]dbgen.ListTimelineAscRow, error)
	ListTimelineNotes(ctx context.Context, arg dbgen.ListTimelineNotesParams) ([]dbgen.ListTimelineNotesRow, error)
	ListTimelineDeliveryEvents(ctx context.Context, arg dbgen.ListTimelineDeliveryEventsParams) (
		[]dbgen.ListTimelineDeliveryEventsRow, error)
	CountOpenGroupsByRoute(ctx context.Context, orgID int64) ([]dbgen.CountOpenGroupsByRouteRow, error)
	ListRoutePublicIDs(ctx context.Context, orgID int64) ([]string, error)
	ListGroupTeams(ctx context.Context, arg dbgen.ListGroupTeamsParams) ([]dbgen.ListGroupTeamsRow, error)
	ListGroupAlertTeams(ctx context.Context, arg dbgen.ListGroupAlertTeamsParams) ([]dbgen.ListGroupAlertTeamsRow,
		error)
	ListTeamRefs(ctx context.Context, arg dbgen.ListTeamRefsParams) ([]dbgen.ListTeamRefsRow, error)
	ListTimelineDestinations(ctx context.Context, arg dbgen.ListTimelineDestinationsParams) (
		[]dbgen.ListTimelineDestinationsRow, error)
	ListTimelineGateways(ctx context.Context, arg dbgen.ListTimelineGatewaysParams) (
		[]dbgen.ListTimelineGatewaysRow, error)
	ListTimelineChains(ctx context.Context, arg dbgen.ListTimelineChainsParams) ([]dbgen.ListTimelineChainsRow, error)
	ListTimelinePages(ctx context.Context, arg dbgen.ListTimelinePagesParams) ([]dbgen.ListTimelinePagesRow, error)
	ListTimelineGroups(ctx context.Context, arg dbgen.ListTimelineGroupsParams) ([]dbgen.ListTimelineGroupsRow, error)
}

// The notices of the Alert Group page (AlertGroupNotice).
const (
	NoticeAlertsStillFiring             = "alerts_still_firing"
	NoticeReplacement                   = "replacement"
	NoticeFiringAgainAfterManualResolve = "firing_again_after_manual_resolve"
	NoticeDetailsRemoved                = "details_removed"
	NoticeNewerAlertGroupExists         = "newer_alert_group_exists"
)

// Ref names an entity by its public_id and name.
type Ref struct {
	PublicID string
	Name     string
}

// ActorRef is a User or a Service account as the API shows it; Deactivated when it was deleted.
type ActorRef struct {
	Kind        string
	PublicID    string
	Name        string
	Login       string
	Deactivated bool
	// id is the row id of a reference that actors has yet to name.
	id int64
}

// Resolution is who resolved an Alert Group: a person, or the system with the reason of its last Alert.
type Resolution struct {
	By         string
	Actor      *ActorRef
	Reason     *string
	ReasonCode *string
}

// Notice is a banner of the Alert Group page.
type Notice struct {
	Kind           string
	Count          *int64
	Label          *string
	ResolvedNumber *int64
	RetentionDays  *int64
	// Related is the newer open Alert Group of newer_alert_group_exists.
	Related *GroupRef
}

// View is an Alert Group as getAlertGroup reads it.
type View struct {
	PublicID     string
	Number       int64
	Title        string
	Summary      *string
	Status       Status
	Severity     organization.SeverityLevel
	Urgent       bool
	Route        Ref
	Integrations []Ref
	// Teams are its Teams in the order they joined (C-25.FR-6).
	Teams             []GroupTeam
	StartedAt         time.Time
	LastChangedAt     time.Time
	ResolvedAt        *time.Time
	ReopenCount       int64
	FiringCount       int64
	ResolvedCount     int64
	Resolution        *Resolution
	GroupLabels       map[string]string
	CommonLabels      map[string]string
	CommonAnnotations map[string]string
	Notices           []Notice
	// DetailsRemoved is set once retention.alert_details passed since the resolution: the Alerts and the Timeline
	// are gone, the summary and the Notes stay (C-09.FR-16).
	DetailsRemoved bool
	// LabelValues are the values of the labels the list asked for that the Alerts share.
	LabelValues map[string]string
	// Owner is the Owner while acknowledged; SnoozeUntil, nil for no end, and SnoozedBy the Snooze while snoozed.
	Owner       *ActorRef
	SnoozeUntil *time.Time
	SnoozedBy   *ActorRef
	// Newer is, for an Alert Group a person resolved, the open Alert Group of its Route and key that takes part in
	// grouping (C-10.FR-7).
	Newer *GroupRef
	// Links are its links, computed on read (C-09.FR-14, C-12.FR-9).
	Links []Link
	// DeliveryProblem is set while a delivery of it is Not delivered or deleted in the messenger, waits for a Broken
	// Destination, or has a Thread not attached (C-13.FR-12).
	DeliveryProblem bool
	// Unclaimed is set after the last notice of its ack timeout until it stops being firing (C-17.FR-3), and
	// NextNotice is its next ack timeout notice or Reminder, nil when none is scheduled (C-17.FR-9).
	Unclaimed  bool
	NextNotice *NextNotice
	// Assignees are its Assignees, by chain in the order the runs started (C-32.FR-12, FR-18).
	Assignees []Assignee
	// KeptBack says that Maintenance windows keep it back, and MaintenanceWindows are those windows, in id order
	// (C-34.FR-21).
	KeptBack           bool
	MaintenanceWindows []WindowRef
	// AttachedTo is the main Alert Group it is attached to, with its title, nil while it lives on its own, and
	// AttachedCount how many Alert Groups are attached to it (C-37.FR-1, FR-13).
	AttachedTo    *GroupRef
	AttachedCount int64
	// ResolvedWith is the main Alert Group whose resolve by a person resolved it, with its title, nil otherwise
	// (C-37.FR-6, FR-14).
	ResolvedWith *GroupRef
	// ownerID is the Owner's id, stillFiring the Alerts still firing in it, routeDeleted whether its Route was
	// deleted and reminderPending whether a Reminder waits for the Owner's answer, which allowed_commands needs.
	ownerID         int64
	stillFiring     int64
	routeDeleted    bool
	reminderPending bool
}

// NextNotice is the next scheduled ack timeout notice or Reminder of an Alert Group: the kind of its timer and when it
// is due.
type NextNotice struct {
	Kind string
	At   time.Time
}

// nextNoticeOf is the next notice of a read row: none for the empty kind of an Alert Group without one.
func nextNoticeOf(kind string, at time.Time) *NextNotice {
	if kind == "" {
		return nil
	}
	return &NextNotice{Kind: kind, At: at.UTC()}
}

// Link is a link of an Alert Group: its kind, its name and its http(s) URL.
type Link = links.Link

// Linker computes the links of the Alert Group id on read (C-12.FR-9): its Link rules, runbook_url, dashboard_url and
// generatorURL; (*links.Service).ForGroup is the one of the runtime.
type Linker func(ctx context.Context, id int64) ([]Link, error)

// SetLinks fills the links of Get.
func (s *Service) SetLinks(l Linker) {
	s.links = l
}

// owned sets the Owner, the Snooze and the newer open Alert Group of a View from its row and the Users and Service
// accounts that refs read.
func (v *View) owned(r refs, owner, snoozedByUser, snoozedByAccount pgtype.Int8, snoozeUntil pgtype.Timestamptz,
	newerID string, newerNumber int64) {
	v.Owner = r.actor(owner, pgtype.Int8{})
	v.ownerID = owner.Int64
	if v.Status == StatusSnoozed {
		v.SnoozeUntil = timeOf(snoozeUntil)
		v.SnoozedBy = r.actor(snoozedByUser, snoozedByAccount)
	}
	if newerID != "" {
		v.Newer = &GroupRef{PublicID: newerID, Number: newerNumber}
	}
}

// detailsRemoved reports whether retention.alert_details, in days, passed at now since an Alert Group was resolved:
// the reads hide its details from then on, whether or not the Leader deleted them yet (design/db/schema.md §6).
func detailsRemoved(resolvedAt pgtype.Timestamptz, days int64, now time.Time) bool {
	return resolvedAt.Valid && resolvedAt.Time.Before(now.Add(-time.Duration(days)*24*time.Hour))
}

// groupID reads the id of the Alert Group publicID and whether its details are removed; an unknown or malformed one
// is ErrNotFound.
func (s *Service) groupID(ctx context.Context, publicID string) (int64, bool, error) {
	id, err := publicid.Parse(publicid.AlertGroup, publicID)
	if err != nil {
		return 0, false, ErrNotFound
	}
	r, err := s.store.GetGroupID(ctx, dbgen.GetGroupIDParams{OrgID: s.orgID, PublicID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, ErrNotFound
	}
	if err != nil {
		return 0, false, fmt.Errorf("read alert group %s: %w", id, err)
	}
	return r.ID, detailsRemoved(r.ResolvedAt, r.RetentionAlertDetailsDays, s.clock.Now()), nil
}

// Get reads the Alert Group publicID (C-09.FR-1, FR-10, FR-14): its status, Route, Integrations, title and summary,
// Severity level, urgency as that level gives it (critical, C-26.FR-8), counts, the resolution, its
// Owner and Snooze, whether Maintenance windows keep it back and which (C-34.FR-21), its labels, its links and the
// notices of its page — newer_alert_group_exists for a person-resolved one whose
// key another open Alert Group took (C-10.FR-7); once its details are removed, the notice details_removed with the
// period (C-09.FR-16).
func (s *Service) Get(ctx context.Context, publicID string) (View, error) {
	id, err := publicid.Parse(publicid.AlertGroup, publicID)
	if err != nil {
		return View{}, ErrNotFound
	}
	r, err := s.store.GetGroup(ctx, dbgen.GetGroupParams{OrgID: s.orgID, PublicID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return View{}, ErrNotFound
	}
	if err != nil {
		return View{}, fmt.Errorf("read alert group %s: %w", id, err)
	}
	v := View{PublicID: r.PublicID, Number: r.Number, Title: r.Title, Summary: textOf(r.Summary),
		Status: Status(r.Status), Severity: organization.SeverityLevel(r.SeverityLevel), Urgent: r.Urgent,
		Route: Ref{PublicID: r.RoutePublicID, Name: r.RouteName}, StartedAt: r.CreatedAt.UTC(),
		LastChangedAt: r.LastChangedAt.UTC(), ResolvedAt: timeOf(r.ResolvedAt), ReopenCount: r.ReopenCount,
		FiringCount: r.FiringAlertCount, ResolvedCount: r.ResolvedAlertCount, Integrations: []Ref{},
		Notices: []Notice{}, Links: []Link{}, DeliveryProblem: r.DeliveryProblem, Unclaimed: r.Unclaimed,
		NextNotice: nextNoticeOf(r.NextNoticeKind, r.NextNoticeAt), KeptBack: r.KeptBack,
		MaintenanceWindows: []WindowRef{}, AttachedCount: r.AttachedCount}
	if r.AttachedToPublicID != "" {
		v.AttachedTo = &GroupRef{PublicID: r.AttachedToPublicID, Number: r.AttachedToNumber, Title: r.AttachedToTitle}
	}
	if r.ResolvedWithPublicID != "" {
		v.ResolvedWith = &GroupRef{PublicID: r.ResolvedWithPublicID, Number: r.ResolvedWithNumber,
			Title: r.ResolvedWithTitle}
	}
	for _, f := range []struct {
		raw  []byte
		into *map[string]string
	}{{r.GroupKeyValues, &v.GroupLabels}, {r.CommonLabels, &v.CommonLabels},
		{r.CommonAnnotations, &v.CommonAnnotations}} {
		if err := json.Unmarshal(f.raw, f.into); err != nil {
			return View{}, fmt.Errorf("read alert group %s: %w", id, err)
		}
	}
	if len(r.IntegrationIds) > 0 {
		refs, err := s.store.ListIntegrationRefs(ctx, dbgen.ListIntegrationRefsParams{OrgID: s.orgID,
			Ids: r.IntegrationIds})
		if err != nil {
			return View{}, fmt.Errorf("read the integrations of alert group %s: %w", id, err)
		}
		for _, ref := range refs {
			v.Integrations = append(v.Integrations, Ref{PublicID: ref.PublicID, Name: ref.Name})
		}
	}
	refs, err := s.refs(ctx, []int64{r.ResolvedByUserID.Int64, r.OwnerUserID.Int64, r.SnoozedByUserID.Int64},
		[]int64{r.ResolvedByServiceAccountID.Int64, r.SnoozedByServiceAccountID.Int64})
	if err != nil {
		return View{}, err
	}
	if r.ResolvedByKind.Valid {
		v.Resolution = &Resolution{By: r.ResolvedByKind.String, Reason: textOf(r.ResolveReasonText),
			ReasonCode: textOf(r.ResolveReason), Actor: refs.actor(r.ResolvedByUserID, r.ResolvedByServiceAccountID)}
	}
	v.owned(refs, r.OwnerUserID, r.SnoozedByUserID, r.SnoozedByServiceAccountID, r.SnoozeUntil, r.NewerPublicID,
		r.NewerNumber)
	v.stillFiring, v.routeDeleted, v.reminderPending = r.FiringAlertCount, r.RouteDeleted, r.ReminderPending
	if r.ResolvedByKind.String == ResolvedByUser && r.StillFiring > 0 {
		v.Notices = append(v.Notices, Notice{Kind: NoticeAlertsStillFiring, Count: &r.StillFiring})
	}
	if r.ReplacedLabel != "" {
		v.Notices = append(v.Notices, Notice{Kind: NoticeReplacement, Label: &r.ReplacedLabel})
	}
	if r.FiringAgainAfterNumber > 0 {
		v.Notices = append(v.Notices, Notice{Kind: NoticeFiringAgainAfterManualResolve,
			ResolvedNumber: &r.FiringAgainAfterNumber})
	}
	if v.Newer != nil {
		v.Notices = append(v.Notices, Notice{Kind: NoticeNewerAlertGroupExists, Related: v.Newer})
	}
	if detailsRemoved(r.ResolvedAt, r.RetentionAlertDetailsDays, s.clock.Now()) {
		v.DetailsRemoved = true
		v.Notices = append(v.Notices, Notice{Kind: NoticeDetailsRemoved, RetentionDays: &r.RetentionAlertDetailsDays})
	}
	if s.links != nil {
		links, err := s.links(ctx, r.ID)
		if err != nil {
			return View{}, fmt.Errorf("compute the links of alert group %s: %w", id, err)
		}
		v.Links = append(v.Links, links...)
	}
	teams, err := s.groupTeams(ctx, []int64{r.ID})
	if err != nil {
		return View{}, err
	}
	v.Teams = orNoTeams(teams[r.ID])
	assignees, err := s.groupAssignees(ctx, []int64{r.ID})
	if err != nil {
		return View{}, err
	}
	v.Assignees = orNoTeams(assignees[r.ID])
	if v.KeptBack {
		windows, err := s.groupWindows(ctx, []int64{r.ID})
		if err != nil {
			return View{}, err
		}
		v.MaintenanceWindows = orNoTeams(windows[r.ID])
	}
	return v, nil
}

// orNoTeams is ts, or an empty list for nil.
func orNoTeams[T any](ts []T) []T {
	if ts == nil {
		return []T{}
	}
	return ts
}

// refs are Users and Service accounts by id.
type refs struct {
	users    map[int64]ActorRef
	accounts map[int64]ActorRef
}

// refs reads the Users and Service accounts of the ids; zero ids are skipped.
func (s *Service) refs(ctx context.Context, userIDs, accountIDs []int64) (refs, error) {
	out := refs{users: map[int64]ActorRef{}, accounts: map[int64]ActorRef{}}
	userIDs = slices.DeleteFunc(slices.Clone(userIDs), func(id int64) bool { return id == 0 })
	accountIDs = slices.DeleteFunc(slices.Clone(accountIDs), func(id int64) bool { return id == 0 })
	if len(userIDs) > 0 {
		rows, err := s.store.ListUserRefs(ctx, dbgen.ListUserRefsParams{OrgID: s.orgID, Ids: userIDs})
		if err != nil {
			return out, fmt.Errorf("read users: %w", err)
		}
		for _, u := range rows {
			out.users[u.ID] = ActorRef{Kind: "user", PublicID: u.PublicID, Name: u.Name, Login: u.Login,
				Deactivated: u.Status == "deleted"}
		}
	}
	if len(accountIDs) > 0 {
		rows, err := s.store.ListServiceAccountRefs(ctx, dbgen.ListServiceAccountRefsParams{OrgID: s.orgID,
			Ids: accountIDs})
		if err != nil {
			return out, fmt.Errorf("read service accounts: %w", err)
		}
		for _, a := range rows {
			out.accounts[a.ID] = ActorRef{Kind: "service_account", PublicID: a.PublicID, Name: a.Name,
				Deactivated: a.Status == "deleted"}
		}
	}
	return out, nil
}

// actor is the User or Service account of one of the ids, nil when neither is known.
func (r refs) actor(user, account pgtype.Int8) *ActorRef {
	if a, ok := r.users[user.Int64]; ok && user.Valid {
		return &a
	}
	if a, ok := r.accounts[account.Int64]; ok && account.Valid {
		return &a
	}
	return nil
}

// AlertPosition is the place of an Alert in the list of an Alert Group: those of the Alert Group itself (Seq 0) before
// those of each Alert Group attached to it (Seq its number), and within each, firing ones (rank 0) before the others.
type AlertPosition struct {
	Seq  int64
	Rank int
	ID   int64
}

// AlertFilter selects a page of the Alerts of an Alert Group: firing or resolved when State is set, only its own
// without those of the Alert Groups attached to it when OwnOnly, after the position After when it is set.
type AlertFilter struct {
	State   string
	OwnOnly bool
	After   *AlertPosition
	Limit   int
}

// GroupAlert is an Alert inside an Alert Group (AlertGroupAlert); an Alert that left a person-resolved Alert Group
// for another one shows as resolved there, without a reason.
type GroupAlert struct {
	Fingerprint string
	Integration Ref
	Labels      map[string]string
	Annotations map[string]string
	Firing      bool
	Reason      *string
	ReasonText  *string
	StartsAt    time.Time
	ResolvedAt  *time.Time
	LastSeenAt  time.Time
	GroupKeys   []string
	SourceURL   *string
	// Teams are the Teams it belongs to, decided when it last started firing (C-25.FR-5).
	Teams []TeamMembership
	// AlertGroup is the attached Alert Group it belongs to, with its title, in the Alerts of its main Alert Group
	// (C-37.FR-12); nil for an Alert of the Alert Group itself.
	AlertGroup *GroupRef
}

// AlertPage is a page of the Alerts of an Alert Group; Next is nil on the last page.
type AlertPage struct {
	Alerts []GroupAlert
	Next   *AlertPosition
}

// Alerts lists the Alerts of the Alert Group publicID (C-09.FR-14, C-06.FR-19): firing first, then resolved with
// their reason, each with its Integration, labels, the annotations as last seen in it, the Alertmanager groups that
// listed it and its source link; none once its details are removed (C-09.FR-16). After its own, unless OwnOnly, come
// the Alerts of each Alert Group attached to it, in the order of their numbers and the same way, each naming its Alert
// Group (C-37.FR-12).
func (s *Service) Alerts(ctx context.Context, publicID string, f AlertFilter) (AlertPage, error) {
	gid, removed, err := s.groupID(ctx, publicID)
	if err != nil {
		return AlertPage{}, err
	}
	if removed {
		return AlertPage{Alerts: []GroupAlert{}}, nil
	}
	p := dbgen.ListGroupAlertsParams{OrgID: s.orgID, AlertGroupID: gid, IncludeAttached: !f.OwnOnly,
		AllStates: f.State == "", Firing: f.State == string(StatusFiring), AfterRank: -1,
		Lim: int32(f.Limit + 1)} //nolint:gosec // G115: limit is at most the page size
	if f.After != nil {
		p.AfterSeq, p.AfterRank, p.AfterID = f.After.Seq, int32(f.After.Rank), f.After.ID //nolint:gosec // G115: rank is 0 or 1
	}
	rows, err := s.store.ListGroupAlerts(ctx, p)
	if err != nil {
		return AlertPage{}, fmt.Errorf("list the alerts of alert group %s: %w", publicID, err)
	}
	out := AlertPage{Alerts: make([]GroupAlert, 0, min(len(rows), f.Limit))}
	if len(rows) > f.Limit {
		rows = rows[:f.Limit]
		last := rows[len(rows)-1]
		out.Next = &AlertPosition{Seq: last.Seq, Rank: rankOf(last.Ended), ID: last.ID}
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.AlertID
	}
	keys := map[int64][]string{}
	if len(ids) > 0 {
		gk, err := s.store.ListAlertGroupKeys(ctx, dbgen.ListAlertGroupKeysParams{OrgID: s.orgID, AlertIds: ids})
		if err != nil {
			return AlertPage{}, fmt.Errorf("read the alertmanager groups of the alerts: %w", err)
		}
		for _, k := range gk {
			keys[k.AlertID] = append(keys[k.AlertID], k.GroupKey)
		}
	}
	teams, err := s.alertTeams(ctx, ids)
	if err != nil {
		return AlertPage{}, err
	}
	for _, r := range rows {
		a := GroupAlert{Fingerprint: r.Fingerprint, Integration: Ref{PublicID: r.IntegrationPublicID,
			Name: r.IntegrationName}, Firing: !r.Ended, Reason: textOf(r.ResolveReason),
			ReasonText: textOf(r.ResolveReasonText), StartsAt: r.StartsAt.UTC(), ResolvedAt: timeOf(r.EndedAt),
			LastSeenAt: r.LastSeenAt.UTC(), GroupKeys: orEmpty(keys[r.AlertID]),
			SourceURL: textOf(r.GeneratorUrl), Teams: orNoTeams(teams[r.AlertID])}
		if r.Seq != 0 {
			a.AlertGroup = &GroupRef{PublicID: r.AlertGroupPublicID, Number: r.AlertGroupNumber,
				Title: r.AlertGroupTitle}
		}
		if err := json.Unmarshal(r.Labels, &a.Labels); err != nil {
			return AlertPage{}, fmt.Errorf("read the labels of alert %s: %w", r.Fingerprint, err)
		}
		if err := json.Unmarshal(r.Annotations, &a.Annotations); err != nil {
			return AlertPage{}, fmt.Errorf("read the annotations of alert %s: %w", r.Fingerprint, err)
		}
		out.Alerts = append(out.Alerts, a)
	}
	return out, nil
}

func rankOf(ended bool) int {
	if ended {
		return 1
	}
	return 0
}

// The sources the Timeline merges, in the order they take at the same time.
const (
	sourceEntries  = 0
	sourceNotes    = 1
	sourceDelivery = 2
)

// TimelinePosition is the place of an entry in the Timeline: its time, its source and its id there.
type TimelinePosition struct {
	At     time.Time
	Source int
	ID     int64
}

func (p TimelinePosition) compare(o TimelinePosition) int {
	return cmp.Or(p.At.Compare(o.At), cmp.Compare(p.Source, o.Source), cmp.Compare(p.ID, o.ID))
}

// TimelineFilter selects a page of a Timeline: only the Kinds when set, oldest first when Ascending, after the
// position After when it is set.
type TimelineFilter struct {
	Kinds     []Kind
	Ascending bool
	After     *TimelinePosition
	Limit     int
}

// TimelineActor is who caused an entry and how.
type TimelineActor struct {
	Kind      string
	Ref       *ActorRef
	TokenName *string
	Transport string
	Reason    *string
}

// NoteView is a Note as its Timeline entry shows it.
type NoteView struct {
	PublicID  string
	Body      string
	Author    *ActorRef
	Transport string
	CreatedAt time.Time
}

// DeliveryView is a delivery event as the Timeline shows it, with the undelivered Mention of a mention_not_delivered.
type DeliveryView struct {
	Event       string
	Destination Ref
	Error       *string
	Mention     *MentionView
}

// MentionView is an undelivered Mention as the Timeline shows it (C-28.FR-3): the person — or, through a bridge whose
// Mention line left it out for length (C-12.FR-11), the group or everyone in the chat, with no person — the entry that
// named them — its position and target then, no target for a template's token — the Loud event, empty for a token, and
// the reason. The Team mention or everyone of a Page has no entry and no event but its Page (C-32.FR-9).
type MentionView struct {
	User     *ActorRef
	Mention  *MentionName
	Position int
	Target   *MentionTarget
	Event    string
	Reason   string
	Page     *MentionPage
}

// MentionPage is the Page whose Thread reply left out the Team mention or everyone in the chat that it named: the
// number of its step and the name of its chain when the chain's run started.
type MentionPage struct {
	Step      int    `json:"step"`
	ChainName string `json:"chain_name"`
}

// MentionName is a group — a group entry or a Team mention — or everyone in the chat as a Mention names it: its kind,
// group or everyone, and its name, the group's name or the word.
type MentionName struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// MentionTarget is the target of a Mention entry — a person, the On-call of a Team or of the Teams from the label, a
// Team, the Teams from the label, a group or everyone — with its User or Team by public_id, its group or its word, and
// the User or the Team it names.
type MentionTarget struct {
	Kind     string    `json:"kind"`
	UserID   string    `json:"user_id,omitempty"`
	TeamID   string    `json:"team_id,omitempty"`
	Group    string    `json:"group,omitempty"`
	GroupID  string    `json:"group_id,omitempty"`
	Everyone string    `json:"everyone,omitempty"`
	User     *ActorRef `json:"-"`
	Team     *TeamRef  `json:"-"`
}

// mentionDetail is the detail of a mention_not_delivered delivery event, as delivery writes it: user_id for a person
// and mention for a group or everyone, no entry for a template's token, and the Page in place of the entry for the
// Team mention or everyone of a Page.
type mentionDetail struct {
	UserID   int64          `json:"user_id"`
	Mention  *MentionName   `json:"mention"`
	Position int            `json:"position"`
	Target   *MentionTarget `json:"target"`
	Event    string         `json:"event"`
	Reason   string         `json:"reason"`
	Page     *MentionPage   `json:"page"`
}

// TimelineEntry is one entry of the Timeline (TimelineEntry): a lifecycle event or a system entry, a Note or a
// delivery event. Event is empty for a system entry without a lifecycle event; ReasonCode is StatusReasonCode of
// Reason.
type TimelineEntry struct {
	PublicID       string
	At             time.Time
	Kind           Kind
	Event          string
	Loudness       Loudness
	Mentions       []string
	System         string
	Actor          TimelineActor
	Reason         *string
	ReasonCode     string
	From, To       Status
	Owner          *ActorRef
	PreviousOwner  *ActorRef
	SnoozeUntil    *time.Time
	Fingerprints   []string
	ReplacedLabel  *string
	LabelConflicts []string
	NoticeNumber   *int64
	MissedCount    *int64
	PeriodFrom     *time.Time
	PeriodTo       *time.Time
	Detail         *string
	Note           *NoteView
	Delivery       *DeliveryView
	// Team, TeamRule and TeamMatcher are the Team of a team_joined, the rule that brought it and its Team matcher;
	// TeamValue is the value of an unknown_team_value (C-25.FR-6, FR-7).
	Team        *TeamRef
	TeamRule    *string
	TeamMatcher *string
	TeamValue   *string
	// Destination is the Destination of a destination_joined (C-26.FR-5), or the outgoing webhook Destination of an
	// escalation_webhook (C-32.FR-13).
	Destination *TimelineDestination
	// PagedUsers are the people a Page names and Gateway the Notification gateway of a call, for an event of the kind
	// escalation (C-32.FR-19, C-30.FR-7), the reason being Reason, or of the call an acknowledgement through the
	// Transport gateway came from (C-30.FR-6).
	PagedUsers       []*ActorRef
	Gateway          *Ref
	DirectConnection *PageConnection
	DirectOutcome    string
	// Everyone is the word for everyone in the chat that a page_team step wrote, and Importance how a step Paged its
	// people, normal or important, of a Page by Mention's paged and page_not_delivered (C-32.FR-19); the Team of a
	// page_team step is Team.
	Everyone   *string
	Importance *string
	// Chain and Step are the Escalation chain and the number of the step of an event of a chain, such as
	// escalation_step_skipped, whose reason is Reason (C-32.FR-14); Chain is nil once the chain was deleted, and
	// ChainName is the name it had when the run started.
	Chain     *ChainRef
	ChainName string
	Step      *int
	// Condition is the condition of the step of an event of a chain as its run's own copy of the chain's steps has it,
	// whatever the chain says since (C-32.FR-16, P-73), nil for a wait or a repeat step and for an event of no step;
	// DestinationTypes are the types of the Destinations that the Page of a paged or page_not_delivered by Mention wrote
	// its Thread replies in (entryPages), empty for the other events.
	Condition        *StepCondition
	DestinationTypes []string
	// Assignees are the Assignees after an assignees_changed (C-32.FR-12), none once cleared; assignees are those of
	// its row, which entryAssignees names.
	Assignees []Assignee
	// Window is the Maintenance window a maintenance_started or maintenance_ended names, nil once deleted, and Cause the
	// cause of a maintenance_ended (C-34.FR-13); windowID is the id of Window, which entryWindows names.
	Window   *WindowRef
	Cause    *string
	windowID int64
	// Other is the other Alert Group of an event of Attach and Detach with its title — the main one of attached,
	// status_followed and detached, the attached one of alert_group_attached and alert_group_detached — nil once
	// summary retention deleted it (C-37.FR-15); otherID is its id, which entryGroups names.
	Other   *GroupRef
	otherID int64
	// CausedBy is the User or the Service account whose Command on the main Alert Group a status_followed follows, the
	// resolver of a resolve, nil for a change the system made (C-37.FR-5, FR-6).
	CausedBy  *ActorRef
	assignees []assigneeRecord
	position  TimelinePosition
	// teamID is the id of Team, which entryTeams names, destinationID the id of Destination, which entryDestinations
	// names, and gatewayID the id of Gateway, which entryGateways names.
	teamID        int64
	destinationID int64
	gatewayID     int64
	runID         int64
	// pagedIDs are the users.id of PagedUsers, which entryPages links the entry to its Page by.
	pagedIDs []int64
}

// ChainRef is an Escalation chain as a Timeline entry names it, with its owning Team, nil when none.
type ChainRef struct {
	PublicID   string
	Name       string
	OwningTeam *TeamRef
}

// StepCondition is the condition of a step of a chain (C-32.FR-3, C-25.FR-9): its Severity condition and whether it
// is limited to Working hours.
type StepCondition struct {
	Severity         string
	WorkingHoursOnly bool
}

// The kinds of the steps of a chain that take no condition (C-32.FR-3), which escalation names its kinds by.
const (
	StepKindWait   = "wait"
	StepKindRepeat = "repeat"
)

// RunStepConditions reads the conditions of the steps of a run's own copy of its chain's steps, escalation_runs.steps
// as escalation writes it, by step number, whatever the chain says since (C-32.FR-16, P-73): the Severity condition of
// each, any when the copy has none, and whether it is limited to Working hours. A wait or a repeat step takes none
// and is not in the map, nor is a number the copy does not have. Both the runs of escalation and the Timeline read
// them here, so that the two say the same.
func RunStepConditions(steps []byte) (map[int]*StepCondition, error) {
	var copied []struct {
		Number           int    `json:"number"`
		Kind             string `json:"kind"`
		WorkingHoursOnly bool   `json:"working_hours_only"`
		Severity         string `json:"severity_condition"`
	}
	if err := json.Unmarshal(steps, &copied); err != nil {
		return nil, fmt.Errorf("read the steps of a run: %w", err)
	}
	out := make(map[int]*StepCondition, len(copied))
	for _, st := range copied {
		if st.Kind == StepKindWait || st.Kind == StepKindRepeat {
			continue
		}
		out[st.Number] = &StepCondition{Severity: cmp.Or(st.Severity, string(routing.ConditionAny)),
			WorkingHoursOnly: st.WorkingHoursOnly}
	}
	return out, nil
}

// TimelineDestination is the Destination of a Timeline entry with its type and health, deleted or not.
type TimelineDestination struct {
	PublicID     string
	Name         string
	Type         string
	Health       string
	BrokenSince  *time.Time
	BrokenReason *string
}

// TimelinePage is a page of a Timeline; Next is nil on the last page.
type TimelinePage struct {
	Entries []TimelineEntry
	Next    *TimelinePosition
}

// Timeline reads the Timeline of the Alert Group publicID (C-09.FR-11, FR-14): its entries with the Notes and the
// delivery events merged by time, newest first unless Ascending, filtered by kind, each with its actor and
// Transport and, for a lifecycle event, its event, loudness and Mentions. Once its details are removed only the Notes
// remain (C-09.FR-16).
func (s *Service) Timeline(ctx context.Context, publicID string, f TimelineFilter) (TimelinePage, error) {
	gid, removed, err := s.groupID(ctx, publicID)
	if err != nil {
		return TimelinePage{}, err
	}
	if removed {
		if len(f.Kinds) > 0 && !slices.Contains(f.Kinds, KindNotes) {
			return TimelinePage{Entries: []TimelineEntry{}}, nil
		}
		f.Kinds = []Kind{KindNotes}
	}
	want := func(k Kind) bool { return len(f.Kinds) == 0 || slices.Contains(f.Kinds, k) }
	var stored []string
	for _, k := range f.Kinds {
		if k != KindNotes && k != KindDelivery {
			stored = append(stored, string(k))
		}
	}
	lim := int32(f.Limit + 1) //nolint:gosec // G115: limit is at most the page size
	at, source, after := pgtype.Timestamptz{}, int32(0), int64(0)
	if f.After != nil {
		at = pgtype.Timestamptz{Time: f.After.At, Valid: true}
		source, after = int32(f.After.Source), f.After.ID //nolint:gosec // G115: a source is 0, 1 or 2
	}
	var all []TimelineEntry
	if len(f.Kinds) == 0 || len(stored) > 0 {
		entries, err := s.entries(ctx, gid, f.Ascending, stored, at, source, after, lim)
		if err != nil {
			return TimelinePage{}, err
		}
		all = append(all, entries...)
	}
	if want(KindNotes) {
		notes, err := s.notes(ctx, gid, !f.Ascending, at, source, after, lim)
		if err != nil {
			return TimelinePage{}, err
		}
		all = append(all, notes...)
	}
	if want(KindDelivery) {
		events, err := s.deliveryEvents(ctx, gid, !f.Ascending, at, source, after, lim)
		if err != nil {
			return TimelinePage{}, err
		}
		all = append(all, events...)
	}
	slices.SortFunc(all, func(a, b TimelineEntry) int {
		if f.Ascending {
			return a.position.compare(b.position)
		}
		return b.position.compare(a.position)
	})
	out := TimelinePage{Entries: all}
	if len(all) > f.Limit {
		out.Entries = all[:f.Limit]
		next := out.Entries[f.Limit-1].position
		out.Next = &next
	}
	if err := s.actors(ctx, out.Entries); err != nil {
		return TimelinePage{}, err
	}
	if err := s.entryTeams(ctx, out.Entries); err != nil {
		return TimelinePage{}, err
	}
	if err := s.entryDestinations(ctx, out.Entries); err != nil {
		return TimelinePage{}, err
	}
	if err := s.entryGateways(ctx, out.Entries); err != nil {
		return TimelinePage{}, err
	}
	if err := s.entryChains(ctx, out.Entries); err != nil {
		return TimelinePage{}, err
	}
	if err := s.entryPages(ctx, out.Entries); err != nil {
		return TimelinePage{}, err
	}
	if err := s.entryAssignees(ctx, out.Entries); err != nil {
		return TimelinePage{}, err
	}
	if err := s.entryWindows(ctx, out.Entries); err != nil {
		return TimelinePage{}, err
	}
	if err := s.entryGroups(ctx, out.Entries); err != nil {
		return TimelinePage{}, err
	}
	return out, nil
}

// entryGroups names the other Alert Group of the entries of Attach and Detach, with its title; one that summary
// retention deleted stays nil.
func (s *Service) entryGroups(ctx context.Context, entries []TimelineEntry) error {
	var ids []int64
	for _, e := range entries {
		if e.otherID != 0 {
			ids = append(ids, e.otherID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.store.ListTimelineGroups(ctx, dbgen.ListTimelineGroupsParams{OrgID: s.orgID, Ids: ids})
	if err != nil {
		return fmt.Errorf("read the alert groups of the timeline: %w", err)
	}
	named := make(map[int64]GroupRef, len(rows))
	for _, r := range rows {
		named[r.ID] = GroupRef{PublicID: r.PublicID, Number: r.Number, Title: r.Title}
	}
	for i := range entries {
		if ref, ok := named[entries[i].otherID]; ok {
			entries[i].Other = &ref
		}
	}
	return nil
}

// entryRow is a row of either order of the Timeline entries.
type entryRow = dbgen.ListTimelineDescRow

// entries reads the Timeline entries of an Alert Group in one direction.
func (s *Service) entries(ctx context.Context, gid int64, asc bool, kinds []string, at pgtype.Timestamptz,
	source int32, after int64, lim int32) ([]TimelineEntry, error) {
	if kinds == nil {
		kinds = []string{}
	}
	var rows []entryRow
	if asc {
		asc, err := s.store.ListTimelineAsc(ctx, dbgen.ListTimelineAscParams{OrgID: s.orgID, AlertGroupID: gid,
			Kinds: kinds, At: at, Source: source, ID: after, Lim: lim})
		if err != nil {
			return nil, fmt.Errorf("read the timeline: %w", err)
		}
		for _, r := range asc {
			rows = append(rows, entryRow(r))
		}
	} else {
		var err error
		if rows, err = s.store.ListTimelineDesc(ctx, dbgen.ListTimelineDescParams{OrgID: s.orgID,
			AlertGroupID: gid, Kinds: kinds, At: at, Source: source, ID: after, Lim: lim}); err != nil {
			return nil, fmt.Errorf("read the timeline: %w", err)
		}
	}
	out := make([]TimelineEntry, 0, len(rows))
	for _, r := range rows {
		e := TimelineEntry{PublicID: r.PublicID, At: r.At.UTC(), Kind: Kind(r.Kind), Event: r.Event.String,
			Loudness: Loudness(r.Loudness.String), System: r.SystemEvent.String,
			Actor: TimelineActor{Kind: r.ActorKind, TokenName: textOf(r.TokenName), Transport: r.Transport,
				Reason: textOf(r.Reason)},
			Reason: textOf(r.Reason), ReasonCode: StatusReasonCode(r.Reason.String),
			From: Status(r.FromStatus.String), To: Status(r.ToStatus.String),
			SnoozeUntil: timeOf(r.SnoozeUntil), Fingerprints: r.Fingerprints, ReplacedLabel: textOf(r.ReplacedLabel),
			LabelConflicts: r.LabelConflicts, NoticeNumber: int8Of(r.NoticeNumber),
			MissedCount: int8Of(r.MissedCount), PeriodFrom: timeOf(r.PeriodFrom), PeriodTo: timeOf(r.PeriodTo),
			Detail: textOf(r.Detail), position: TimelinePosition{At: r.At.UTC(), Source: sourceEntries, ID: r.ID},
			TeamRule: textOf(r.TeamRule), TeamMatcher: textOf(r.TeamMatcher), TeamValue: textOf(r.TeamValue),
			teamID: r.TeamID.Int64, destinationID: r.DestinationID.Int64, gatewayID: r.GatewayConnectionID.Int64,
			runID: r.EscalationRunID.Int64, Everyone: textOf(r.PageEveryone), Importance: textOf(r.PageImportance),
			windowID: r.MaintenanceWindowID.Int64, Cause: textOf(r.Cause), otherID: r.OtherAlertGroupID.Int64}
		if r.StepNumber.Valid {
			e.Step = ptr(int(r.StepNumber.Int32))
		}
		if r.Event.Valid {
			e.Mentions = orEmpty(r.Mentions)
		}
		if e.Kind == KindEscalation {
			if r.DirectPublicID.Valid {
				e.DirectConnection = &PageConnection{PublicID: r.DirectPublicID.String, Name: r.DirectName.String, Type: r.DirectType.String}
				e.DirectOutcome, e.Reason = r.DirectOutcome.String, textOf(r.DirectReason)
			}
			e.PagedUsers = make([]*ActorRef, len(r.PagedUserIds))
			for i, id := range r.PagedUserIds {
				e.PagedUsers[i] = &ActorRef{Kind: "user", id: id}
			}
			e.pagedIDs, e.DestinationTypes = r.PagedUserIds, []string{}
		}
		if len(r.Assignees) > 0 {
			if err := json.Unmarshal(r.Assignees, &e.assignees); err != nil {
				return nil, fmt.Errorf("read the assignees of timeline entry %s: %w", r.PublicID, err)
			}
		}
		e.Owner, e.PreviousOwner = userRef(r.OwnerUserID), userRef(r.PreviousOwnerUserID)
		e.Actor.Ref = pendingRef(r.ActorUserID, r.ActorServiceAccountID)
		e.CausedBy = pendingRef(r.CausedByUserID, r.CausedByServiceAccountID)
		out = append(out, e)
	}
	return out, nil
}

// notes reads the Notes of an Alert Group for the Timeline.
func (s *Service) notes(ctx context.Context, gid int64, desc bool, at pgtype.Timestamptz, source int32, after int64,
	lim int32) ([]TimelineEntry, error) {
	rows, err := s.store.ListTimelineNotes(ctx, dbgen.ListTimelineNotesParams{OrgID: s.orgID, AlertGroupID: gid,
		At: at, Descending: desc, Source: source, ID: after, Lim: lim})
	if err != nil {
		return nil, fmt.Errorf("read the notes: %w", err)
	}
	out := make([]TimelineEntry, 0, len(rows))
	for _, r := range rows {
		author := pendingRef(r.ActorUserID, r.ActorServiceAccountID)
		out = append(out, TimelineEntry{PublicID: r.PublicID, At: r.CreatedAt.UTC(), Kind: KindNotes,
			Event: "note_added", Loudness: Quiet, Mentions: []string{},
			Actor: TimelineActor{Kind: r.ActorKind, Ref: author, TokenName: textOf(r.TokenName),
				Transport: r.Transport},
			Note: &NoteView{PublicID: r.PublicID, Body: r.Body, Author: author, Transport: r.Transport,
				CreatedAt: r.CreatedAt.UTC()},
			position: TimelinePosition{At: r.CreatedAt.UTC(), Source: sourceNotes, ID: r.ID}})
	}
	return out, nil
}

// deliveryEvents reads the delivery events of an Alert Group for the Timeline.
func (s *Service) deliveryEvents(ctx context.Context, gid int64, desc bool, at pgtype.Timestamptz, source int32,
	after int64, lim int32) ([]TimelineEntry, error) {
	rows, err := s.store.ListTimelineDeliveryEvents(ctx, dbgen.ListTimelineDeliveryEventsParams{OrgID: s.orgID,
		AlertGroupID: gid, At: at, Descending: desc, Source: source, ID: after, Lim: lim})
	if err != nil {
		return nil, fmt.Errorf("read the delivery events: %w", err)
	}
	out := make([]TimelineEntry, 0, len(rows))
	for _, r := range rows {
		e := TimelineEntry{PublicID: r.PublicID, At: r.OccurredAt.UTC(), Kind: KindDelivery,
			Loudness: Loudness(r.Loudness), Mentions: orEmpty(r.Mentions),
			Actor: TimelineActor{Kind: "system", Transport: "system"},
			Delivery: &DeliveryView{Event: r.Kind, Destination: Ref{PublicID: r.DestinationPublicID,
				Name: r.DestinationName}, Error: textOf(r.Error)},
			position: TimelinePosition{At: r.OccurredAt.UTC(), Source: sourceDelivery, ID: r.ID}}
		if r.Kind == deliveryMentionNotDelivered {
			m, err := mentionOf(r)
			if err != nil {
				return nil, err
			}
			e.Delivery.Mention = m
		}
		out = append(out, e)
	}
	return out, nil
}

// deliveryMentionNotDelivered is the kind of the delivery event of an undelivered Mention.
const deliveryMentionNotDelivered = "mention_not_delivered"

// mentionOf is the undelivered Mention of a mention_not_delivered row: its person by id, which actors names, or its
// group or everyone in the chat, and the Team its entry's target names; a template's token has no entry.
func mentionOf(r dbgen.ListTimelineDeliveryEventsRow) (*MentionView, error) {
	var d mentionDetail
	if err := json.Unmarshal(r.Detail, &d); err != nil {
		return nil, fmt.Errorf("read the undelivered mention of delivery event %s: %w", r.PublicID, err)
	}
	m := &MentionView{Mention: d.Mention, Position: d.Position, Target: d.Target, Event: d.Event, Reason: d.Reason,
		Page: d.Page}
	if d.Mention == nil {
		m.User = &ActorRef{Kind: "user", id: d.UserID}
	}
	if d.Target == nil {
		return m, nil
	}
	if d.Target.UserID != "" && m.User != nil {
		// A person entry names the person it did not mention.
		m.Target.User = m.User
	}
	if r.MentionTeamPublicID != "" {
		m.Target.Team = &TeamRef{PublicID: r.MentionTeamPublicID, Name: r.MentionTeamName, Slug: r.MentionTeamSlug,
			Deleted: r.MentionTeamDeleted}
	}
	return m, nil
}

// pendingRef is a reference to a User or a Service account by id, which actors replaces with its name.
func pendingRef(user, account pgtype.Int8) *ActorRef {
	switch {
	case user.Valid:
		return &ActorRef{Kind: "user", id: user.Int64}
	case account.Valid:
		return &ActorRef{Kind: "service_account", id: account.Int64}
	}
	return nil
}

func userRef(id pgtype.Int8) *ActorRef {
	if !id.Valid {
		return nil
	}
	return &ActorRef{Kind: "user", id: id.Int64}
}

// actors replaces the pending references of the entries with the Users and Service accounts they name.
func (s *Service) actors(ctx context.Context, entries []TimelineEntry) error {
	var users, accounts []int64
	each := func(f func(r *ActorRef)) {
		for i := range entries {
			e := &entries[i]
			for _, r := range append([]*ActorRef{e.Actor.Ref, e.Owner, e.PreviousOwner, e.CausedBy}, e.PagedUsers...) {
				if r != nil {
					f(r)
				}
			}
			if e.Delivery != nil && e.Delivery.Mention != nil && e.Delivery.Mention.User != nil {
				f(e.Delivery.Mention.User)
			}
			if e.Note != nil && e.Note.Author != nil && e.Note.Author != e.Actor.Ref {
				f(e.Note.Author)
			}
		}
	}
	each(func(r *ActorRef) {
		if r.Kind == "user" {
			users = append(users, r.id)
		} else {
			accounts = append(accounts, r.id)
		}
	})
	if len(users) == 0 && len(accounts) == 0 {
		return nil
	}
	found, err := s.refs(ctx, users, accounts)
	if err != nil {
		return err
	}
	each(func(r *ActorRef) {
		src := found.users
		if r.Kind != "user" {
			src = found.accounts
		}
		if ref, ok := src[r.id]; ok {
			*r = ref
		} else {
			*r = ActorRef{Kind: r.Kind, Deactivated: true}
		}
	})
	return nil
}

// gaugeRoutes are the Routes whose muster_alert_groups series this replica exports.
var (
	gaugeMu     sync.Mutex
	gaugeRoutes = map[string]bool{}
)

// openStatuses are the status label values of muster_alert_groups.
var openStatuses = []Status{StatusFiring, StatusAcknowledged, StatusSnoozed}

// ExportGauges sets muster_alert_groups to the open Alert Groups per Route and status, as a Leader task: a series
// for every status of every Route that is not deleted, and of any Route that still has open ones; the series of a
// Route that has neither are removed. Running it twice sets the same values.
func (s *Service) ExportGauges(ctx context.Context) error {
	routes, err := s.store.ListRoutePublicIDs(ctx, s.orgID)
	if err != nil {
		return fmt.Errorf("list the routes for muster_alert_groups: %w", err)
	}
	counts, err := s.store.CountOpenGroupsByRoute(ctx, s.orgID)
	if err != nil {
		return fmt.Errorf("count the open alert groups: %w", err)
	}
	values := map[string]map[Status]int64{}
	for _, r := range routes {
		values[r] = map[Status]int64{}
	}
	for _, c := range counts {
		if values[c.PublicID] == nil {
			values[c.PublicID] = map[Status]int64{}
		}
		values[c.PublicID][Status(c.Status)] = c.Count
	}
	gaugeMu.Lock()
	defer gaugeMu.Unlock()
	for r := range gaugeRoutes {
		if values[r] == nil {
			for _, st := range openStatuses {
				metrics.AlertGroups.Delete(r, string(st))
			}
			delete(gaugeRoutes, r)
		}
	}
	for r, byStatus := range values {
		for _, st := range openStatuses {
			metrics.AlertGroups.With(r, string(st)).Set(float64(byStatus[st]))
		}
		gaugeRoutes[r] = true
	}
	return nil
}

// orEmpty is s, or an empty list for nil.
func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// entryDestinations names the Destinations of the destination_joined and escalation_webhook entries.
func (s *Service) entryDestinations(ctx context.Context, entries []TimelineEntry) error {
	var ids []int64
	for _, e := range entries {
		if e.destinationID != 0 {
			ids = append(ids, e.destinationID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	rows, err := s.store.ListTimelineDestinations(ctx, dbgen.ListTimelineDestinationsParams{OrgID: s.orgID,
		Ids: slices.Compact(ids)})
	if err != nil {
		return fmt.Errorf("read the destinations of the timeline: %w", err)
	}
	refs := make(map[int64]TimelineDestination, len(rows))
	for _, r := range rows {
		refs[r.ID] = TimelineDestination{PublicID: r.PublicID, Name: r.Name, Type: r.Type, Health: r.Health,
			BrokenSince: timeOf(r.BrokenSince), BrokenReason: textOf(r.BrokenReason)}
	}
	for i := range entries {
		if ref, ok := refs[entries[i].destinationID]; ok {
			entries[i].Destination = &ref
		}
	}
	return nil
}

// entryGateways names the Notification gateways of the entries of calls — escalation entries, and acknowledgements
// through the Transport gateway — deleted ones included.
func (s *Service) entryGateways(ctx context.Context, entries []TimelineEntry) error {
	var ids []int64
	for _, e := range entries {
		if e.gatewayID != 0 {
			ids = append(ids, e.gatewayID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	rows, err := s.store.ListTimelineGateways(ctx, dbgen.ListTimelineGatewaysParams{OrgID: s.orgID,
		Ids: slices.Compact(ids)})
	if err != nil {
		return fmt.Errorf("read the gateways of the timeline: %w", err)
	}
	refs := make(map[int64]Ref, len(rows))
	for _, r := range rows {
		refs[r.ID] = Ref{PublicID: r.PublicID, Name: r.Name}
	}
	for i := range entries {
		if ref, ok := refs[entries[i].gatewayID]; ok {
			entries[i].Gateway = &ref
		}
	}
	return nil
}

// entryChains names the Escalation chains of the entries of chains by their runs, with the name each had when its run
// started (C-32.FR-14), and gives each entry of a step the condition the step had then (C-32.FR-16, P-73).
func (s *Service) entryChains(ctx context.Context, entries []TimelineEntry) error {
	var ids []int64
	for _, e := range entries {
		if e.runID != 0 {
			ids = append(ids, e.runID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	rows, err := s.store.ListTimelineChains(ctx, dbgen.ListTimelineChainsParams{OrgID: s.orgID,
		Ids: slices.Compact(ids)})
	if err != nil {
		return fmt.Errorf("read the escalation chains of the timeline: %w", err)
	}
	byRun := make(map[int64]dbgen.ListTimelineChainsRow, len(rows))
	conditions := make(map[int64]map[int]*StepCondition, len(rows))
	for _, r := range rows {
		byRun[r.RunID] = r
		c, err := RunStepConditions(r.Steps)
		if err != nil {
			return fmt.Errorf("read the conditions of run %d of the timeline: %w", r.RunID, err)
		}
		conditions[r.RunID] = c
	}
	for i := range entries {
		r, ok := byRun[entries[i].runID]
		if !ok {
			continue
		}
		entries[i].ChainName = r.ChainName
		if entries[i].Step != nil {
			entries[i].Condition = conditions[r.RunID][*entries[i].Step]
		}
		if !r.ChainPublicID.Valid {
			continue
		}
		ref := &ChainRef{PublicID: r.ChainPublicID.String, Name: r.ChainNameNow.String}
		if r.TeamPublicID.Valid {
			ref.OwningTeam = &TeamRef{PublicID: r.TeamPublicID.String, Name: r.TeamName.String, Slug: r.TeamSlug.String,
				Deleted: r.TeamDeleted}
		}
		entries[i].Chain = ref
	}
	return nil
}

// pageEntry reports whether e is the paged or page_not_delivered of a Page by Mention of a step of a run.
func pageEntry(e TimelineEntry) bool {
	return e.Kind == KindEscalation && (e.Event == string(EventPaged) || e.Event == string(EventPageNotDelivered)) &&
		e.gatewayID == 0 && e.DirectConnection == nil && e.runID != 0 && e.Step != nil
}

// entryPages gives the paged and page_not_delivered entries of Pages by Mention the types of the Destinations their
// Page wrote its Thread replies in (C-32.FR-8, FR-19), in one query for a page of the Timeline.
func (s *Service) entryPages(ctx context.Context, entries []TimelineEntry) error {
	var runs []int64
	var steps []int32
	var until time.Time
	for _, e := range entries {
		if pageEntry(e) {
			runs = append(runs, e.runID)
			steps = append(steps, int32(*e.Step)) //nolint:gosec // G115: a step number is at most 20
			until = maxTime(until, e.At)
		}
	}
	if len(runs) == 0 {
		return nil
	}
	slices.Sort(runs)
	slices.Sort(steps)
	rows, err := s.store.ListTimelinePages(ctx, dbgen.ListTimelinePagesParams{OrgID: s.orgID,
		RunIds: slices.Compact(runs), Steps: slices.Compact(steps), Until: until})
	if err != nil {
		return fmt.Errorf("read the pages of the timeline: %w", err)
	}
	for i := range entries {
		if !pageEntry(entries[i]) {
			continue
		}
		if p := pageOfEntry(rows, entries[i]); p != nil && len(p.DestinationTypes) > 0 {
			entries[i].DestinationTypes = p.DestinationTypes
		}
	}
	return nil
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// pageOfEntry is the Page among pages, in the order they were made, of the paged or page_not_delivered e, which does
// not name it: among the Pages by Mention of its run and step made at or before it that name everyone e names — for a
// page_not_delivered, each not reached for e's reason — or, for a Team or everyone in the chat, its Team or token, the
// one whose latest moment at or before e is the latest, nil for none. That moment is when it ended, if at or before e,
// else when it was made. A Page and the entries of a change that makes or ends it are written in one transaction, the
// Page's time read first, so e finds the Page of its own change: the one made then, as for no_account_link, or the one
// that ended then, as for a not_delivered that the end of its replies records, even when a later Page of the same
// person and step, such as a later Mention of their Notification rule or a repeat, was made since and missed them too.
func pageOfEntry(pages []dbgen.ListTimelinePagesRow, e TimelineEntry) *dbgen.ListTimelinePagesRow {
	missed := e.Event == string(EventPageNotDelivered)
	reason := ""
	if e.Reason != nil {
		reason = *e.Reason
	}
	// names reports whether the Page p names the person id, not reached for reason on a page_not_delivered.
	names := func(p *dbgen.ListTimelinePagesRow, id int64) bool {
		j := slices.Index(p.UserIds, id)
		return j >= 0 && (!missed || (j < len(p.UserReasons) && p.UserReasons[j] == reason))
	}
	var found *dbgen.ListTimelinePagesRow
	var latest time.Time
	for i := range pages {
		p := &pages[i]
		if p.RunID != e.runID || int(p.StepNumber) != *e.Step || p.CreatedAt.After(e.At) {
			continue
		}
		moment := p.CreatedAt
		if p.EndedAt.Valid && !p.EndedAt.Time.After(e.At) {
			moment = maxTime(moment, p.EndedAt.Time)
		}
		var ok bool
		switch {
		case e.teamID != 0:
			ok = p.TeamID.Int64 == e.teamID
		case e.Everyone != nil:
			ok = p.Everyone.String == *e.Everyone
		default:
			ok = len(e.pagedIDs) > 0 && !slices.ContainsFunc(e.pagedIDs, func(id int64) bool { return !names(p, id) })
		}
		// Pages come in the order they were made, so of two at the same moment the later one wins.
		if ok && (found == nil || !moment.Before(latest)) {
			found, latest = p, moment
		}
	}
	return found
}

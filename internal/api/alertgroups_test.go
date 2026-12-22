// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/routing"
)

const groupID = "AGAAAAAAAAAAAA"

var errBoom = errors.New("boom")

func ptr[T any](v T) *T { return &v }

// fakeAlertGroups stands for internal/groups: one Alert Group, resolved by the system, with two Alerts and a
// Timeline of one entry of each kind; presets records the callers and time zones of the reads of the Snooze presets.
type fakeAlertGroups struct {
	view      groups.View
	alerts    []groups.AlertFilter
	timelines []groups.TimelineFilter
	moved     []groups.Requester
	lists     []groups.ListRequest
	counts    []groups.Filter
	related   []*groups.ListPosition
	stats     []groups.StatisticsRequest
	actors    []groups.Filter
	open      map[string]int64
	notes     []*groups.NotePosition
	presets   []string
	callers   []groups.Caller
	err       error

	// titles are the filters of the reads per title, titleZones their time zones.
	titles     []groups.Filter
	titleZones []string
	// pages are the filters of the reads of the people Paged; pagesSince is when their Pages began to record outside
	// Working hours, none when nil.
	pages      []groups.Filter
	pagesSince *time.Time
	// alertGroup is the attached Alert Group the second Alert of a page belongs to, none when nil, and next the
	// position of the next page of Alerts, {1, 9} when nil.
	alertGroup *groups.GroupRef
	next       *groups.AlertPosition
}

// PageStatistics answers Petr and Ivan with the moment of the record pagesSince, or the error of the fake.
func (f *fakeAlertGroups) PageStatistics(_ context.Context, fl groups.Filter) (groups.PageStatistics, error) {
	f.pages = append(f.pages, fl)
	return groups.PageStatistics{From: t0.Add(-7 * 24 * time.Hour), To: t0, OutsideWorkingHoursSince: f.pagesSince,
		Items: []groups.PageStatisticsItem{
			{User: groups.ActorRef{Kind: "user", PublicID: "SRAAAAAAAAAAP1", Name: "Petr", Login: "petr"}, Paged: 2,
				Calls: 2, DirectMessages: 3, OutsideWorkingHours: 2, NotReached: 1, AcknowledgedFirst: 1},
			{User: groups.ActorRef{Kind: "user", PublicID: "SRAAAAAAAAAAI1", Name: "Ivan", Login: "ivan"}, Paged: 1},
		}}, f.err
}

// SnoozePresets answers the ends of a Tuesday 02:00 in Berlin, the caller's time zone, or invalid_format for Mars/Base,
// as the command layer reports it.
func (f *fakeAlertGroups) SnoozePresets(_ context.Context, c groups.Caller, zone string) (groups.PresetList, error) {
	f.presets, f.callers = append(f.presets, zone), append(f.callers, c)
	if zone == "Mars/Base" {
		return groups.PresetList{}, &groups.FieldError{Pointer: "/query/time_zone", Code: groups.CodeInvalid,
			Detail: "The time zone is not an IANA time zone name."}
	}
	return groups.PresetList{TimeZone: "Europe/Berlin", WorkdayStart: "09:00", WeekStart: "monday",
		Ends: []groups.PresetEnd{{Preset: groups.PresetTomorrow, Until: t0.Add(5 * time.Hour)},
			{Preset: groups.PresetWeekStart, Until: t0.Add(6*24*time.Hour + 6*time.Hour)}}}, f.err
}

func (f *fakeAlertGroups) Notes(_ context.Context, id string, after *groups.NotePosition, limit int) (groups.NotePage,
	error) {
	f.notes = append(f.notes, after)
	if id != groupID {
		return groups.NotePage{}, groups.ErrNotFound
	}
	page := groups.NotePage{Notes: []groups.NoteView{{PublicID: "NEAAAAAAAAAAAA", Body: "Rolled back.",
		Author: &groups.ActorRef{Kind: "user", PublicID: "SRAAAAAAAAAAAA", Name: "gone", Login: "gone",
			Deactivated: true}, Transport: "ui", CreatedAt: t0}, {PublicID: "NEAAAAAAAAAAAB", Body: "x",
		Author:    &groups.ActorRef{Kind: "service_account", PublicID: "SAAAAAAAAAAAAA", Name: "robot"},
		Transport: "api", CreatedAt: t0}}}
	if after == nil && limit == 2 {
		page.Next = &groups.NotePosition{At: t0, ID: 9}
	}
	return page, f.err
}

func newFakeAlertGroups() *fakeAlertGroups {
	summary, reason, code, label, count := "Disk on i1 is full", "Integration lab deleted", "integration_deleted",
		"pod", int64(2)
	return &fakeAlertGroups{view: groups.View{PublicID: groupID, Number: 412, Title: "DiskFull", Summary: &summary,
		Status: groups.StatusResolved, Severity: "critical", Urgent: true,
		Route:        groups.Ref{PublicID: routeID, Name: "payments"},
		Integrations: []groups.Ref{{PublicID: "NTAAAAAAAAAAAA", Name: "lab"}}, StartedAt: t0,
		LastChangedAt: t0.Add(time.Hour), ResolvedAt: ptr(t0.Add(time.Hour)), ReopenCount: 1, ResolvedCount: 2,
		Resolution:  &groups.Resolution{By: "system", Reason: &reason, ReasonCode: &code},
		GroupLabels: map[string]string{"alertname": "DiskFull"}, CommonLabels: map[string]string{"cluster": "a"},
		CommonAnnotations: map[string]string{"summary": summary},
		Notices: []groups.Notice{{Kind: groups.NoticeReplacement, Label: &label},
			{Kind: groups.NoticeAlertsStillFiring, Count: &count},
			{Kind: groups.NoticeFiringAgainAfterManualResolve, ResolvedNumber: &count}}}}
}

func (f *fakeAlertGroups) Get(_ context.Context, id string) (groups.View, error) {
	if id != groupID {
		return groups.View{}, groups.ErrNotFound
	}
	return f.view, f.err
}

func (f *fakeAlertGroups) Alerts(_ context.Context, id string, fl groups.AlertFilter) (groups.AlertPage, error) {
	f.alerts = append(f.alerts, fl)
	if id != groupID {
		return groups.AlertPage{}, groups.ErrNotFound
	}
	reason, text, url := "resolved", "resolved by Alertmanager", "http://prometheus/graph"
	page := groups.AlertPage{Alerts: []groups.GroupAlert{
		{Fingerprint: "a", Integration: groups.Ref{PublicID: "NTAAAAAAAAAAAA", Name: "lab"},
			Labels: map[string]string{"pod": "i1"}, Annotations: map[string]string{"summary": "s"}, Firing: true,
			StartsAt: t0, LastSeenAt: t0, GroupKeys: []string{`{}:{alertname="DiskFull"}`}, SourceURL: &url,
			Teams: []groups.TeamMembership{{Team: groups.TeamRef{PublicID: "TM0000000000CH", Name: "Checkout",
				Slug: "checkout-team", Deleted: true}, Rule: groups.TeamRuleMatcher, Matcher: ptr(`pod=~"i.*"`)}}},
		{Fingerprint: "b", Integration: groups.Ref{PublicID: "NTAAAAAAAAAAAA", Name: "lab"},
			Labels: map[string]string{"pod": "i2"}, StartsAt: t0, LastSeenAt: t0, ResolvedAt: ptr(t0),
			Reason: &reason, ReasonText: &text, GroupKeys: []string{}, AlertGroup: f.alertGroup},
	}}
	if fl.After == nil {
		page.Next = &groups.AlertPosition{Rank: 1, ID: 9}
		if f.next != nil {
			page.Next = f.next
		}
	}
	return page, f.err
}

func (f *fakeAlertGroups) Timeline(_ context.Context, id string, fl groups.TimelineFilter) (groups.TimelinePage,
	error) {
	f.timelines = append(f.timelines, fl)
	if id != groupID {
		return groups.TimelinePage{}, groups.ErrNotFound
	}
	reason, label, period := "resolved", "pod", t0.Add(-10*time.Minute)
	alice := &groups.ActorRef{Kind: "user", PublicID: "SRAAAAAAAAAAAA", Name: "Alice", Login: "alice"}
	system := groups.TimelineActor{Kind: "system", Transport: "system"}
	page := groups.TimelinePage{Entries: []groups.TimelineEntry{
		{PublicID: "TEAAAAAAAAAAA1", At: t0, Kind: groups.KindStatus, Event: "resolved", Loudness: groups.Quiet,
			Mentions: []string{}, Actor: system, Reason: &reason, ReasonCode: reason, From: groups.StatusFiring,
			To: groups.StatusResolved, Fingerprints: []string{"a"}, Owner: alice, PreviousOwner: alice},
		{PublicID: "TEAAAAAAAAAAA2", At: t0, Kind: groups.KindStatus, Event: "created", Loudness: groups.Loud,
			Mentions: []string{"new_alert_group"}, Actor: system, To: groups.StatusFiring,
			LabelConflicts: []string{"team"}},
		{PublicID: "TEAAAAAAAAAAA3", At: t0, Kind: groups.KindAlerts, Event: "alert_replaced", Loudness: groups.Quiet,
			Mentions: []string{}, Actor: system, ReplacedLabel: &label, Fingerprints: []string{"b"},
			LabelConflicts: []string{"team"}},
		{PublicID: "TEAAAAAAAAAAA4", At: t0, Kind: groups.KindTimers, Event: "reminder", Loudness: groups.Loud,
			Mentions: []string{"owner"}, Actor: system, NoticeNumber: ptr(int64(1)), MissedCount: ptr(int64(2))},
		{PublicID: "NEAAAAAAAAAAAA", At: t0, Kind: groups.KindNotes, Event: "note_added", Loudness: groups.Quiet,
			Mentions: []string{}, Actor: groups.TimelineActor{Kind: "user", Ref: alice, Transport: "ui"},
			Note: &groups.NoteView{PublicID: "NEAAAAAAAAAAAA", Body: "looking", Author: alice, Transport: "ui",
				CreatedAt: t0}},
		{PublicID: "DEAAAAAAAAAAAA", At: t0, Kind: groups.KindDelivery, Loudness: groups.Loud, Mentions: []string{},
			Actor: system, Delivery: &groups.DeliveryView{Event: "publication",
				Destination: groups.Ref{PublicID: "DSAAAAAAAAAAAA", Name: "ops"}}},
		{PublicID: "TEAAAAAAAAAAA5", At: t0, Kind: groups.KindSystem, System: "muster_unavailable", Actor: system,
			PeriodFrom: &period, PeriodTo: ptr(t0)},
		{PublicID: "TEAAAAAAAAAAA6", At: t0, Kind: groups.KindSystem, System: "moved_to_default_route",
			Event: "moved_to_default_route", Loudness: groups.Quiet, Mentions: []string{}, Actor: system},
	}}
	if fl.After == nil {
		page.Next = &groups.TimelinePosition{At: t0, Source: 1, ID: 3}
	}
	return page, f.err
}

func (f *fakeAlertGroups) ListWith(_ context.Context, r groups.ListRequest, read func(groups.DBTX, []groups.View) error) (groups.ListPage, error) {
	f.lists = append(f.lists, r)
	item := f.view
	item.Notices, item.GroupLabels, item.CommonLabels, item.CommonAnnotations = nil, nil, nil, nil
	item.LabelValues = map[string]string{"namespace": "payments"}
	page := groups.ListPage{Groups: []groups.View{item}}
	if f.err == nil && read != nil {
		if err := read(nil, page.Groups); err != nil {
			return groups.ListPage{}, err
		}
	}
	if r.After == nil {
		page.Next = &groups.ListPosition{At: t0, ID: 7}
	}
	return page, f.err
}

func (f *fakeAlertGroups) Counts(_ context.Context, fl groups.Filter) (groups.Counts, error) {
	f.counts = append(f.counts, fl)
	return groups.Counts{Firing: 1, Acknowledged: 2, Snoozed: 3, Resolved: 4, All: 10}, f.err
}

func (f *fakeAlertGroups) Related(_ context.Context, id string, after *groups.ListPosition, limit int) (
	groups.RelatedPage, error) {
	f.related = append(f.related, after)
	if id != groupID {
		return groups.RelatedPage{}, groups.ErrNotFound
	}
	hour := time.Hour
	page := groups.RelatedPage{Groups: []groups.Related{
		{PublicID: "AGBBBBBBBBBBBB", Number: 411, Status: groups.StatusResolved, StartedAt: t0.Add(-2 * time.Hour),
			Duration: &hour, Resolution: &groups.Resolution{By: "system", ReasonCode: ptr("resolved")}},
		{PublicID: "AGCCCCCCCCCCCC", Number: 413, Status: groups.StatusFiring, StartedAt: t0},
	}}
	if after == nil && limit == 2 {
		page.Next = &groups.ListPosition{At: t0, ID: 3}
	}
	return page, f.err
}

func (f *fakeAlertGroups) Statistics(_ context.Context, r groups.StatisticsRequest) (groups.Statistics, error) {
	f.stats = append(f.stats, r)
	if r.TimeZone == "Mars/Olympus" {
		return groups.Statistics{}, &groups.FieldError{Pointer: "/query/time_zone", Code: groups.CodeInvalid,
			Detail: "x"}
	}
	median := int64(1200)
	if r.GroupBy == groups.ByAll {
		return groups.Statistics{GroupBy: r.GroupBy, From: t0.Add(-24 * time.Hour), To: t0,
			Items: []groups.StatisticsItem{{AlertGroupCount: 5, PerDay: []groups.StatisticsDay{},
				TimeToResolve: groups.DurationStats{Count: 1, Median: &median, P95: &median},
				PerHour: []groups.StatisticsHour{{Hour: time.Date(2026, 10, 7, 9, 30, 0, 0, time.UTC),
					AlertGroupCount: 5, CriticalCount: 2,
					TimeToResolve: groups.DurationStats{Count: 1, Median: &median, P95: &median}}}}}}, f.err
	}
	return groups.Statistics{GroupBy: r.GroupBy, From: t0.Add(-7 * 24 * time.Hour), To: t0,
		Items: []groups.StatisticsItem{{Subject: &groups.Ref{PublicID: routeID, Name: "payments"}, AlertGroupCount: 3,
			TimeToResolve: groups.DurationStats{Count: 3, Median: &median, P95: &median},
			PerDay: []groups.StatisticsDay{{Date: time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC), AlertGroupCount: 3,
				CriticalCount: 1, TimeToResolve: groups.DurationStats{Count: 3, Median: &median, P95: &median}}}}}}, f.err
}

// TitleStatistics answers two titles, the first on two Routes, or invalid_format for the time zone Mars/Olympus, or
// the error of the fake.
func (f *fakeAlertGroups) TitleStatistics(_ context.Context, fl groups.Filter, zone string) (groups.TitleStatistics,
	error) {
	f.titles, f.titleZones = append(f.titles, fl), append(f.titleZones, zone)
	if zone == "Mars/Olympus" {
		return groups.TitleStatistics{}, &groups.FieldError{Pointer: "/query/time_zone", Code: groups.CodeInvalid,
			Detail: "x"}
	}
	m, p := int64(600), int64(1170)
	return groups.TitleStatistics{From: t0.Add(-7 * 24 * time.Hour), To: t0, Items: []groups.TitleStatisticsItem{
		{Title: "KubePodCrashLooping", AlertGroupCount: 3, ReopenCount: 2, NeverAcknowledgedCount: 2,
			TimeToResolve: groups.DurationStats{Count: 2, Median: &m, P95: &p},
			Routes:        []groups.Ref{{PublicID: routeID, Name: "payments"}, {PublicID: "RTBBBBBBBBBBBB", Name: "search"}}},
		{Title: "NodeDown", AlertGroupCount: 2, ReopenCount: 1, Routes: []groups.Ref{}},
	}}, f.err
}

// ActorStatistics answers Alice, the Service account terraform and the item of the Alert Groups whose first
// acknowledgement names nobody, or the error of the fake.
func (f *fakeAlertGroups) ActorStatistics(_ context.Context, fl groups.Filter) (groups.ActorStatistics, error) {
	f.actors = append(f.actors, fl)
	m, p := int64(240), int64(1644)
	u := int64(600)
	return groups.ActorStatistics{From: t0.Add(-7 * 24 * time.Hour), To: t0, Items: []groups.ActorStatisticsItem{
		{Actor: &groups.ActorRef{Kind: "user", PublicID: "SRAAAAAAAAAAA9", Name: "Alice", Login: "alice"},
			AcknowledgedFirst: 3, TimeToAcknowledge: groups.DurationStats{Count: 3, Median: &m, P95: &p}},
		{Actor: &groups.ActorRef{Kind: "service_account", PublicID: "SAAAAAAAAAAA20", Name: "terraform",
			Deactivated: true}, Resolved: 1},
		{AcknowledgedFirst: 1, TimeToAcknowledge: groups.DurationStats{Count: 1, Median: &u, P95: &u}},
	}}, f.err
}

func (f *fakeAlertGroups) OpenCounts(_ context.Context, ids []string) (map[string]int64, error) {
	out := map[string]int64{}
	for _, id := range ids {
		if n, ok := f.open[id]; ok {
			out[id] = n
		}
	}
	return out, f.err
}

func (f *fakeAlertGroups) MoveOpenAlertGroups(_ context.Context, r groups.Requester, id string) (int, error) {
	f.moved = append(f.moved, r)
	switch id {
	case defaultRouteID:
		return 0, groups.ErrDefaultRoute
	case routeID:
		return 2, f.err
	}
	return 0, groups.ErrRouteNotFound
}

// The tokens of the Alert Group tests: alert-groups:read with alerts:read, as every Role holds them, and a token
// without either.
const (
	groupsReader = "mstr_pat_groups_read"
	groupsNone   = "mstr_pat_groups_none"
)

func newAlertGroupsAPI(t *testing.T) (*testAPI, *fakeAlertGroups, *fakeRoutes) {
	t.Helper()
	x, fr := newRoutesAPI(t)
	ft := x.srv.tokens.(*fakeTokens)
	owner := ft.idents[fullToken].Session
	ft.idents[groupsReader] = &auth.Identity{Session: owner, Permissions: []auth.Permission{"alert-groups:read",
		"alerts:read"}, Transport: audit.TransportAPI, Token: &auth.Token{ID: 41, Name: "groups"}}
	ft.idents[groupsNone] = &auth.Identity{Session: owner, Permissions: []auth.Permission{"routes:read"},
		Transport: audit.TransportAPI, Token: &auth.Token{ID: 42, Name: "none"}}
	fg := newFakeAlertGroups()
	x.srv.alertGroups = fg
	return x, fg, fr
}

// TestGetAlertGroupAPI is getAlertGroup (C-09.FR-1, FR-10, FR-14): the Alert Group with its Route, Integrations,
// resolution, labels and notices, and the fields of later stories at their defaults.
func TestGetAlertGroupAPI(t *testing.T) {
	x, _, _ := newAlertGroupsAPI(t)
	a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID, "")
	var g gen.AlertGroup
	decodeInto(t, a, &g)
	if a.status != http.StatusOK || g.Number != 412 || g.Title != "DiskFull" ||
		g.Summary.MustGet() != "Disk on i1 is full" || g.Status != gen.AlertGroupStatusResolved || !g.Urgent ||
		g.Route.Name != "payments" || len(g.Integrations) != 1 || g.ReopenCount != 1 || g.ResolvedAlertCount != 2 ||
		g.Resolution == nil || g.Resolution.By != gen.ResolverKindSystem ||
		g.Resolution.Reason.MustGet() != "Integration lab deleted" ||
		g.Resolution.ReasonCode.MustGet() != gen.NullableResolveReasonIntegrationDeleted || g.Unclaimed ||
		g.DeliveryProblem || len(g.AllowedCommands) != 0 || (*g.GroupLabels)["alertname"] != "DiskFull" ||
		len(*g.Notices) != 3 || (*g.Notices)[0].Label.MustGet() != "pod" || (*g.Notices)[1].Count.MustGet() != 2 ||
		(*g.Notices)[2].ResolvedNumber.MustGet() != 2 || len(*g.Links) != 0 || g.Owner != nil {
		t.Errorf("alert group = %d %s", a.status, a.body)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/AGZZZZZZZZZZZZ", ""); a.status !=
		http.StatusNotFound {
		t.Errorf("unknown = %d %s", a.status, a.body)
	}
	if a := x.as(t, groupsNone, http.MethodGet, "/api/v1/alert-groups/"+groupID, ""); a.status != http.StatusForbidden {
		t.Errorf("without the permission = %d", a.status)
	}
	// A person's resolution names the actor.
	x.srv.alertGroups.(*fakeAlertGroups).view.Resolution = &groups.Resolution{By: "user",
		Actor: &groups.ActorRef{Kind: "service_account", PublicID: saPublicID, Name: "bot"}}
	decodeInto(t, x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID, ""), &g)
	if g.Resolution.Actor == nil || g.Resolution.Actor.Name != "bot" || g.Resolution.Actor.Login != nil ||
		!g.Resolution.ReasonCode.IsNull() {
		t.Errorf("person's resolution %+v", g.Resolution)
	}
}

// TestListAlertGroupAlertsAPI is listAlertGroupAlerts (C-09.FR-14, C-06.FR-19): firing first, then resolved with
// their reason, by cursor, filtered by state.
func TestListAlertGroupAlertsAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/alerts?limit=2&state=firing", "")
	var list gen.AlertGroupAlertList
	decodeInto(t, a, &list)
	if a.status != http.StatusOK || len(list.Items) != 2 || list.Items[0].State != gen.AlertStateFiring ||
		list.Items[0].SourceUrl.MustGet() != "http://prometheus/graph" || list.Items[0].Integration.Name != "lab" ||
		!list.Items[0].ResolveReason.IsNull() || list.Items[1].State != gen.AlertStateResolved ||
		list.Items[1].ResolveReason.MustGet() != gen.NullableResolveReasonResolved ||
		len(list.Items[1].AlertmanagerGroups) != 0 || list.NextCursor.IsNull() {
		t.Fatalf("alerts = %d %s", a.status, a.body)
	}
	if f := fg.alerts[0]; f.State != "firing" || f.Limit != 2 || f.After != nil {
		t.Errorf("filter %+v", f)
	}
	cursor := list.NextCursor.MustGet()
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/alerts?state=firing&cursor="+cursor, "")
	decodeInto(t, a, &list)
	if f := fg.alerts[1]; a.status != http.StatusOK || f.After == nil || *f.After != (groups.AlertPosition{Rank: 1,
		ID: 9}) || !list.NextCursor.IsNull() {
		t.Errorf("next page %d %+v", a.status, f)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/alerts?cursor="+cursor, ""); a.status !=
		http.StatusBadRequest {
		t.Errorf("a cursor of another filter = %d", a.status)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/AGZZZZZZZZZZZZ/alerts", ""); a.status !=
		http.StatusNotFound {
		t.Errorf("unknown = %d", a.status)
	}
}

// TestGetAlertGroupTimelineAPI is getAlertGroupTimeline (C-09.FR-11, FR-14): every kind of entry with its actor,
// Transport and, for a lifecycle event, its event, loudness and Mentions; newest first by default, by cursor, filtered
// by kind.
func TestGetAlertGroupTimelineAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/timeline?kind=status&kind=notes", "")
	var raw struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	if err := json.Unmarshal(a.body, &raw); err != nil || a.status != http.StatusOK || len(raw.Items) != 8 ||
		raw.NextCursor == nil {
		t.Fatalf("timeline = %d %s", a.status, a.body)
	}
	if f := fg.timelines[0]; f.Ascending || !slices.Equal(f.Kinds, []groups.Kind{groups.KindStatus, groups.KindNotes}) {
		t.Errorf("filter %+v", f)
	}
	var list gen.TimelineEntryList
	decodeInto(t, a, &list)
	resolved, err := list.Items[0].AsTimelineStatusEntry()
	if err != nil || resolved.Event != gen.LifecycleEventResolved || resolved.Loudness != gen.Quiet ||
		len(resolved.Mentions) != 0 || resolved.FromStatus.MustGet() != gen.NullableAlertGroupStatusFiring ||
		*resolved.ToStatus != gen.AlertGroupStatusResolved || resolved.Reason.MustGet() != "resolved" ||
		resolved.ReasonCode.MustGet() != gen.NullableStatusChangeReasonResolved ||
		resolved.Owner == nil || resolved.Owner.Name != "Alice" || resolved.PreviousOwner == nil ||
		resolved.Fingerprints == nil || (*resolved.Fingerprints)[0] != "a" || resolved.Actor.Kind != gen.ActorKindSystem ||
		*resolved.Actor.Transport != gen.TransportSystem || !resolved.Actor.Id.IsNull() {
		t.Errorf("resolved %+v, %v", resolved, err)
	}
	created, _ := list.Items[1].AsTimelineStatusEntry()
	if !created.FromStatus.IsNull() || len(*created.LabelConflicts) != 1 || created.Mentions[0] != "new_alert_group" ||
		!created.ReasonCode.IsNull() {
		t.Errorf("created %+v", created)
	}
	replaced, _ := list.Items[2].AsTimelineAlertsEntry()
	if replaced.ReplacedLabel.MustGet() != "pod" || (*replaced.Fingerprints)[0] != "b" || len(*replaced.LabelConflicts) != 1 {
		t.Errorf("replaced %+v", replaced)
	}
	timer, _ := list.Items[3].AsTimelineTimersEntry()
	if timer.NoticeNumber.MustGet() != 1 || timer.MissedCount.MustGet() != 2 {
		t.Errorf("timer %+v", timer)
	}
	note, _ := list.Items[4].AsTimelineNoteEntry()
	if note.Note.Body != "looking" || note.Note.Author.Name != "Alice" || note.Actor.Name.MustGet() != "Alice" ||
		note.Actor.Id.MustGet() != "SRAAAAAAAAAAAA" {
		t.Errorf("note %+v", note)
	}
	delivery, _ := list.Items[5].AsTimelineDeliveryEntry()
	if delivery.Destination.Name != "ops" || delivery.DeliveryEvent != gen.DeliveryEventKindPublication || delivery.Loudness != gen.Loud {
		t.Errorf("delivery %+v", delivery)
	}
	down, _ := list.Items[6].AsTimelineSystemEntry()
	if down.SystemEvent != "muster_unavailable" || down.Event != nil || down.Mentions != nil ||
		!down.PeriodFrom.MustGet().Equal(t0.Add(-10*time.Minute)) {
		t.Errorf("downtime %+v", down)
	}
	moved, _ := list.Items[7].AsTimelineSystemEntry()
	if moved.Event == nil || *moved.Event != gen.LifecycleEventMovedToDefaultRoute || moved.Mentions == nil ||
		len(*moved.Mentions) != 0 {
		t.Errorf("moved %+v", moved)
	}
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+
		"/timeline?kind=status&kind=notes&order=asc", "")
	if a.status != http.StatusOK || !fg.timelines[1].Ascending {
		t.Errorf("ascending = %d", a.status)
	}
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/timeline?kind=status&kind=notes&cursor="+
		*raw.NextCursor, "")
	if f := fg.timelines[2]; a.status != http.StatusOK || f.After == nil || f.After.Source != 1 || f.After.ID != 3 ||
		!f.After.At.Equal(t0) {
		t.Errorf("next page %d %+v", a.status, f)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/timeline?cursor="+
		*raw.NextCursor, ""); a.status != http.StatusBadRequest {
		t.Errorf("a cursor of another filter = %d", a.status)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/AGZZZZZZZZZZZZ/timeline", ""); a.status !=
		http.StatusNotFound {
		t.Errorf("unknown = %d", a.status)
	}
	if _, err := timelineEntryOf(groups.TimelineEntry{Kind: "unknown"}); err != nil {
		t.Errorf("an unknown kind encodes as a system entry: %v", err)
	}
	// C-30.FR-6: an acknowledgement through the Transport gateway names the gateway of its call, as an escalation
	// entry does; any other status entry has none.
	for _, c := range []struct {
		gateway *groups.Ref
		want    string
	}{{&groups.Ref{PublicID: "CN00000000GW10", Name: "Example Gateway"},
		`"gateway":{"id":"CN00000000GW10","name":"Example Gateway"}`}, {nil, `"gateway":null`}} {
		v, err := timelineEntryOf(groups.TimelineEntry{PublicID: "TEAAAAAAAAAAA9", At: t0, Kind: groups.KindStatus,
			Event: string(groups.EventAcknowledged), Loudness: groups.Quiet, Mentions: []string{},
			To: groups.StatusAcknowledged, Gateway: c.gateway,
			Actor: groups.TimelineActor{Kind: "user", Transport: "gateway"}})
		raw, _ := json.Marshal(v)
		if err != nil || !strings.Contains(string(raw), c.want) {
			t.Errorf("an acknowledgement through the gateway %s, %v", raw, err)
		}
	}
}

// TestMoveAndDeleteRouteAPI is C-09.FR-19 and C-09.AC-9 at the API: deleteRoute refuses a Route with open Alert
// Groups as route-has-open-alert-groups with their count; moveOpenAlertGroups moves them with routes:write, refuses
// the Default route and an unknown Route.
func TestMoveAndDeleteRouteAPI(t *testing.T) {
	x, fg, fr := newAlertGroupsAPI(t)
	fr.err = &routing.OpenAlertGroupsError{Count: 3}
	a := x.as(t, routesWriter, http.MethodDelete, "/api/v1/routes/"+routeID, "")
	if a.status != http.StatusConflict || !strings.HasSuffix(a.json(t)["type"].(string), "/route-has-open-alert-groups") ||
		a.json(t)["open_alert_group_count"] != 3.0 || a.json(t)["title"] != "Route has open Alert Groups" {
		t.Errorf("delete = %d %s", a.status, a.body)
	}
	fr.err = nil
	a = x.as(t, routesWriter, http.MethodPost, "/api/v1/routes/"+routeID+"/move-open-alert-groups", "")
	if a.status != http.StatusOK || a.json(t)["moved"] != 2.0 || fg.moved[0].Actor.TokenName != "routes" ||
		fg.moved[0].Transport != audit.TransportAPI {
		t.Errorf("move = %d %s %+v", a.status, a.body, fg.moved)
	}
	if strings.Contains(string(x.as(t, routesWriter, http.MethodDelete, "/api/v1/routes/"+defaultRouteID, "").body),
		"open_alert_group_count") {
		t.Error("another problem carries the count")
	}
	for id, want := range map[string]int{defaultRouteID: http.StatusConflict, "RTZZZZZZZZZZZZ": http.StatusNotFound} {
		if a := x.as(t, routesWriter, http.MethodPost, "/api/v1/routes/"+id+"/move-open-alert-groups", ""); a.status !=
			want {
			t.Errorf("move %s = %d %s", id, a.status, a.body)
		}
	}
	if a := x.as(t, routesReader, http.MethodPost, "/api/v1/routes/"+routeID+"/move-open-alert-groups", ""); a.status !=
		http.StatusForbidden {
		t.Errorf("without routes:write = %d", a.status)
	}
	fg.err = errBoom
	if a := x.as(t, routesWriter, http.MethodPost, "/api/v1/routes/"+routeID+"/move-open-alert-groups", ""); a.status !=
		http.StatusInternalServerError {
		t.Errorf("a failure = %d", a.status)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID, ""); a.status !=
		http.StatusInternalServerError {
		t.Errorf("a failed read = %d", a.status)
	}
	for _, path := range []string{"/alerts", "/timeline"} {
		if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+path, ""); a.status !=
			http.StatusInternalServerError {
			t.Errorf("a failed %s = %d", path, a.status)
		}
	}
}

// TestListAlertGroupsAPI is listAlertGroups (C-09.FR-13): every filter reaches internal/groups, the items carry
// label_values and details_removed without the labels of the page, the cursor keeps the sort, and the filter of a
// later story answers 422 unsupported.
func TestListAlertGroupsAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	q := url.Values{"status": {"firing", "resolved"}, "route": {routeID}, "integration": {"NTAAAAAAAAAAAA"},
		"severity": {"critical"}, "urgent": {"true"}, "resolved_by": {"system"}, "resolve_reason": {"gone"},
		"reopened": {"false"}, "label": {`namespace="payments"`, `pod=~"api-.*"`}, "from": {"2026-10-01T00:00:00Z"},
		"to": {"2026-10-08T00:00:00Z"}, "number": {"412"}, "q": {"postgres"}, "sort": {"last_changed_at"},
		"label_columns": {"namespace"}, "limit": {"5"}}
	a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups?"+q.Encode(), "")
	var list gen.AlertGroupList
	decodeInto(t, a, &list)
	if a.status != http.StatusOK || len(list.Items) != 1 || list.NextCursor.IsNull() ||
		(*list.Items[0].LabelValues)["namespace"] != "payments" || list.Items[0].GroupLabels != nil ||
		list.Items[0].Notices != nil || list.Items[0].DetailsRemoved == nil || *list.Items[0].DetailsRemoved {
		t.Fatalf("list = %d %s", a.status, a.body)
	}
	r := fg.lists[0]
	if !slices.Equal(r.Statuses, []groups.Status{groups.StatusFiring, groups.StatusResolved}) ||
		!slices.Equal(r.Routes, []string{routeID}) || !slices.Equal(r.Integrations, []string{"NTAAAAAAAAAAAA"}) ||
		len(r.Severities) != 1 || !*r.Urgent || *r.ResolvedBy != "system" || *r.ResolveReason != "gone" ||
		*r.Reopened || len(r.Matchers) != 2 || r.Matchers[1].String() != `pod=~"api-.*"` || !r.From.Equal(time.Date(2026, 10, 1, 0,
		0, 0, 0, time.UTC)) || *r.Number != 412 || r.Query != "postgres" || r.Sort != groups.SortChanged ||
		!slices.Equal(r.LabelColumns, []string{"namespace"}) || r.Limit != 5 || r.After != nil {
		t.Errorf("request %+v", r)
	}
	cursor := list.NextCursor.MustGet()
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups?sort=last_changed_at&cursor="+cursor, "")
	if r := fg.lists[1]; a.status != http.StatusOK || r.After == nil || r.After.ID != 7 || !r.After.At.Equal(t0) ||
		r.Sort != groups.SortChanged || r.Statuses != nil {
		t.Errorf("next page %d %+v", a.status, r)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups?cursor="+cursor, ""); a.status !=
		http.StatusBadRequest {
		t.Errorf("a cursor of another sort = %d", a.status)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups", ""); a.status != http.StatusOK ||
		fg.lists[2].Sort != groups.SortStartedDesc || fg.lists[2].Limit != 50 {
		t.Errorf("defaults = %d %+v", a.status, fg.lists[2])
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups?label=pod%3D~%22%28%22", ""); a.status !=
		http.StatusBadRequest || a.json(t)["errors"].([]any)[0].(map[string]any)["code"] != "invalid_regex" {
		t.Errorf("a bad matcher = %d %s", a.status, a.body)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-group-counts?label=pod", ""); a.status !=
		http.StatusBadRequest {
		t.Errorf("counts with a bad matcher = %d %s", a.status, a.body)
	}
	if a := x.as(t, groupsNone, http.MethodGet, "/api/v1/alert-groups", ""); a.status != http.StatusForbidden {
		t.Errorf("without the permission = %d", a.status)
	}
	fg.err = &groups.FieldError{Pointer: "/query/route", Code: groups.CodeUnknownID, Detail: "No such route."}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups?route=RTZZZZZZZZZZZZ", ""); a.status !=
		http.StatusUnprocessableEntity || a.json(t)["errors"].([]any)[0].(map[string]any)["code"] != "unknown_id" {
		t.Errorf("an unknown route = %d %s", a.status, a.body)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-group-counts", ""); a.status !=
		http.StatusUnprocessableEntity {
		t.Errorf("counts failing = %d %s", a.status, a.body)
	}
}

// TestOwnerFiltersAPI is C-10.FR-13 and C-10.AC-19 on the API: owner and snoozed_no_end reach the list and the counts
// with the caller, whom owner=me names; a Service account's owner=me is the 422 unsupported that groups reports.
func TestOwnerFiltersAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	for _, path := range []string{"/api/v1/alert-groups", "/api/v1/alert-group-counts"} {
		a := x.as(t, groupsReader, http.MethodGet, path+"?owner=me&snoozed_no_end=true", "")
		if a.status != http.StatusOK {
			t.Fatalf("%s = %d %s", path, a.status, a.body)
		}
	}
	for _, f := range []groups.Filter{fg.lists[0].Filter, fg.counts[0]} {
		if f.Owner != groups.OwnerMe || f.Me.Kind != audit.ActorUser || f.Me.ID == 0 || f.SnoozedNoEnd == nil ||
			!*f.SnoozedNoEnd {
			t.Errorf("filter %+v", f)
		}
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups?owner=none", ""); a.status != http.StatusOK ||
		fg.lists[1].Owner != groups.OwnerNone {
		t.Errorf("owner=none = %d %+v", a.status, fg.lists[1].Filter)
	}
	if a := x.as(t, serviceToken, http.MethodGet, "/api/v1/alert-group-counts?owner=SRAAAAAAAAAAAA", ""); a.status !=
		http.StatusOK || fg.counts[1].Owner != "SRAAAAAAAAAAAA" || fg.counts[1].Me.Kind != audit.ActorServiceAccount {
		t.Errorf("owner=<id> = %d %+v", a.status, fg.counts[1])
	}
	fg.err = &groups.FieldError{Pointer: "/query/owner", Code: groups.CodeUnsupported, Detail: "x"}
	a := x.as(t, serviceToken, http.MethodGet, "/api/v1/alert-groups?owner=me", "")
	if a.status != http.StatusUnprocessableEntity || a.json(t)["errors"].([]any)[0].(map[string]any)["code"] !=
		"unsupported" {
		t.Errorf("owner=me by a service account = %d %s", a.status, a.body)
	}
}

// TestDeliveryProblemAPI is C-13.FR-12 and C-13.AC-10 on the API: delivery_problem reaches the list and the counts,
// and the Alert Group and the list items carry delivery_problem.
func TestDeliveryProblemAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	fg.view.DeliveryProblem = true
	for _, path := range []string{"/api/v1/alert-groups", "/api/v1/alert-group-counts"} {
		for _, v := range []string{"true", "false"} {
			if a := x.as(t, groupsReader, http.MethodGet, path+"?delivery_problem="+v, ""); a.status != http.StatusOK {
				t.Fatalf("%s %s = %d %s", path, v, a.status, a.body)
			}
		}
	}
	for i, f := range []groups.Filter{fg.lists[0].Filter, fg.lists[1].Filter, fg.counts[0], fg.counts[1]} {
		if f.DeliveryProblem == nil || *f.DeliveryProblem != (i%2 == 0) {
			t.Errorf("filter %d %+v", i, f)
		}
	}
	a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups", "")
	var list gen.AlertGroupList
	decodeInto(t, a, &list)
	if a.status != http.StatusOK || len(list.Items) != 1 || !list.Items[0].DeliveryProblem ||
		fg.lists[2].DeliveryProblem != nil {
		t.Errorf("list = %d %s", a.status, a.body)
	}
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID, "")
	var g gen.AlertGroup
	decodeInto(t, a, &g)
	if a.status != http.StatusOK || !g.DeliveryProblem {
		t.Errorf("alert group = %d %s", a.status, a.body)
	}
}

// TestUnclaimedAPI is C-09.FR-13, C-17.FR-3, FR-9 and C-17.AC-6 on the API: unclaimed reaches the list and the counts,
// and the Alert Group and the list items carry unclaimed and next_notice, which is absent when none is scheduled.
func TestUnclaimedAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	for _, path := range []string{"/api/v1/alert-groups", "/api/v1/alert-group-counts"} {
		for _, v := range []string{"true", "false"} {
			if a := x.as(t, groupsReader, http.MethodGet, path+"?unclaimed="+v, ""); a.status != http.StatusOK {
				t.Fatalf("%s %s = %d %s", path, v, a.status, a.body)
			}
		}
	}
	for i, f := range []groups.Filter{fg.lists[0].Filter, fg.lists[1].Filter, fg.counts[0], fg.counts[1]} {
		if f.Unclaimed == nil || *f.Unclaimed != (i%2 == 0) {
			t.Errorf("filter %d %+v", i, f)
		}
	}
	a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID, "")
	if a.status != http.StatusOK || strings.Contains(string(a.body), "next_notice") {
		t.Errorf("without a next notice = %d %s", a.status, a.body)
	}
	at := time.Date(2026, 10, 7, 12, 15, 0, 0, time.UTC)
	fg.view.Unclaimed, fg.view.NextNotice = true, &groups.NextNotice{Kind: groups.TimerAckTimeout, At: at}
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID, "")
	var g gen.AlertGroup
	decodeInto(t, a, &g)
	if a.status != http.StatusOK || !g.Unclaimed || g.NextNotice == nil ||
		g.NextNotice.Kind != gen.NextNoticeKindAckTimeout || !g.NextNotice.At.Equal(at) {
		t.Errorf("alert group = %d %s", a.status, a.body)
	}
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups", "")
	var list gen.AlertGroupList
	decodeInto(t, a, &list)
	if a.status != http.StatusOK || len(list.Items) != 1 || !list.Items[0].Unclaimed ||
		list.Items[0].NextNotice == nil || list.Items[0].NextNotice.Kind != gen.NextNoticeKindAckTimeout {
		t.Errorf("list = %d %s", a.status, a.body)
	}
}

// TestKeptBackAPI is C-34.FR-21 and C-09.FR-1 on the API: kept_back reaches the list and the counts, and the Alert
// Group and the list items carry kept_back and maintenance_windows, an empty list while it is not kept back, under
// alert-groups:read.
func TestKeptBackAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	for _, path := range []string{"/api/v1/alert-groups", "/api/v1/alert-group-counts"} {
		for _, v := range []string{"true", "false"} {
			if a := x.as(t, groupsReader, http.MethodGet, path+"?kept_back="+v, ""); a.status != http.StatusOK {
				t.Fatalf("%s %s = %d %s", path, v, a.status, a.body)
			}
		}
	}
	for i, f := range []groups.Filter{fg.lists[0].Filter, fg.lists[1].Filter, fg.counts[0], fg.counts[1]} {
		if f.KeptBack == nil || *f.KeptBack != (i%2 == 0) {
			t.Errorf("filter %d %+v", i, f)
		}
	}
	a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID, "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body), `"kept_back":false`) ||
		!strings.Contains(string(a.body), `"maintenance_windows":[]`) {
		t.Errorf("not kept back = %d %s", a.status, a.body)
	}
	start := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	fg.view.KeptBack = true
	fg.view.MaintenanceWindows = []groups.WindowRef{{PublicID: "MW0000000000K1", Start: start,
		End: start.Add(30 * time.Minute), Object: groups.WindowObject{Type: "team", PublicID: "TM0000000000PA",
			Name: "payments"}}}
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID, "")
	var g gen.AlertGroup
	decodeInto(t, a, &g)
	if a.status != http.StatusOK || !g.KeptBack || len(g.MaintenanceWindows) != 1 ||
		g.MaintenanceWindows[0].Id != "MW0000000000K1" || g.MaintenanceWindows[0].Object.Name != "payments" ||
		g.MaintenanceWindows[0].Object.Type != gen.MaintenanceObjectTypeTeam ||
		!g.MaintenanceWindows[0].End.Equal(start.Add(30*time.Minute)) {
		t.Errorf("alert group = %d %s", a.status, a.body)
	}
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups", "")
	var list gen.AlertGroupList
	decodeInto(t, a, &list)
	if a.status != http.StatusOK || len(list.Items) != 1 || !list.Items[0].KeptBack ||
		len(list.Items[0].MaintenanceWindows) != 1 {
		t.Errorf("list = %d %s", a.status, a.body)
	}
}

// TestTimelineMaintenanceAPI is C-34.FR-13 and C-09.FR-22 on the API: maintenance_started and maintenance_ended are
// system entries with their event, naming the window, null once deleted, the cause of a maintenance_ended, and the
// Team of the cause team_joined; the other system entries carry none of these fields.
func TestTimelineMaintenanceAPI(t *testing.T) {
	system := groups.TimelineActor{Kind: "system", Transport: "system"}
	start := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	entry := func(event string, e groups.TimelineEntry) string {
		t.Helper()
		e.PublicID, e.At, e.Kind, e.Event, e.System, e.Actor = "TEAAAAAAAAAAM1", t0, groups.KindSystem, event, event,
			system
		e.Loudness, e.Mentions = groups.Quiet, []string{}
		v, err := timelineEntryOf(e)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(v)
		return string(raw)
	}
	started := entry("maintenance_started", groups.TimelineEntry{Window: &groups.WindowRef{PublicID: "MW0000000000K1",
		Start: start, End: start.Add(time.Hour), Object: groups.WindowObject{Type: "route",
			PublicID: "RT0000000000DB", Name: "db"}}})
	for _, want := range []string{`"system_event":"maintenance_started"`, `"event":"maintenance_started"`,
		`"maintenance_window":{"end":"2026-10-07T13:00:00Z","id":"MW0000000000K1","object":{"id":"RT0000000000DB",` +
			`"name":"db","type":"route"},"start":"2026-10-07T12:00:00Z"}`, `"cause":null`, `"team":null`} {
		if !strings.Contains(started, want) {
			t.Errorf("maintenance_started lacks %s: %s", want, started)
		}
	}
	ended := entry("maintenance_ended", groups.TimelineEntry{Cause: ptr("team_joined"),
		Team: &groups.TeamRef{PublicID: "TM0000000000AN", Name: "Analytics", Slug: "analytics"}})
	for _, want := range []string{`"cause":"team_joined"`, `"maintenance_window":null`,
		`"team":{"deleted":false,"id":"TM0000000000AN","name":"Analytics","slug":"analytics"}`} {
		if !strings.Contains(ended, want) {
			t.Errorf("maintenance_ended lacks %s: %s", want, ended)
		}
	}
	if other := entry("unknown_team_value", groups.TimelineEntry{}); strings.Contains(other, "maintenance_window") ||
		strings.Contains(other, "cause") {
		t.Errorf("another system entry %s", other)
	}
}

// TestAttachedToAPI is C-37.FR-1 and C-37.FR-16 on the API: an Alert Group carries attached_to, null while it lives on
// its own and its main Alert Group with its title while attached, and attached_count; allowed_commands lists detach for
// an attached one and attach for one on its own, in the order of CommandName.
func TestAttachedToAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	ft := x.srv.tokens.(*fakeTokens)
	ft.idents["mstr_pat_attach"] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"alert-groups:read", "alert-groups:note", "alert-groups:attach"},
		Transport:   audit.TransportAPI, Token: &auth.Token{ID: 44, Name: "attach"}}
	fg.view.Status, fg.view.Resolution = groups.StatusFiring, nil
	a := x.as(t, "mstr_pat_attach", http.MethodGet, "/api/v1/alert-groups/"+groupID, "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body), `"attached_to":null`) ||
		!strings.Contains(string(a.body), `"attached_count":0`) ||
		!strings.Contains(string(a.body), `"allowed_commands":["add_note","attach"]`) {
		t.Errorf("on its own = %d %s", a.status, a.body)
	}
	fg.view.AttachedCount = 2
	a = x.as(t, "mstr_pat_attach", http.MethodGet, "/api/v1/alert-groups/"+groupID, "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body), `"attached_count":2`) ||
		!strings.Contains(string(a.body), `"allowed_commands":["add_note"]`) {
		t.Errorf("a main alert group = %d %s", a.status, a.body)
	}
	fg.view.AttachedCount = 0
	fg.view.AttachedTo = &groups.GroupRef{PublicID: "AGBBBBBBBBBBBB", Number: 1287, Title: "PostgresPrimaryDown"}
	a = x.as(t, "mstr_pat_attach", http.MethodGet, "/api/v1/alert-groups/"+groupID, "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body),
		`"attached_to":{"id":"AGBBBBBBBBBBBB","number":1287,"title":"PostgresPrimaryDown"}`) ||
		!strings.Contains(string(a.body), `"attached_count":0`) ||
		!strings.Contains(string(a.body), `"allowed_commands":["add_note","detach"]`) {
		t.Errorf("attached = %d %s", a.status, a.body)
	}
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups", "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body), `"attached_to":{"id":"AGBBBBBBBBBBBB"`) {
		t.Errorf("list = %d %s", a.status, a.body)
	}
	if r := alertGroupRefOf(groups.GroupRef{PublicID: "AGBBBBBBBBBBBB", Number: 3}); r.Title != nil {
		t.Errorf("a reference without a title %+v", r)
	}
}

// TestResolvedWithAPI is C-37.FR-6 and FR-14 on the API: an Alert Group carries resolved_with, null unless the resolve
// of its main Alert Group by a person resolved it, and then that main Alert Group with its title in both the list and the detail.
func TestResolvedWithAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID, "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body), `"resolved_with":null`) {
		t.Errorf("on its own = %d %s", a.status, a.body)
	}
	fg.view.ResolvedWith = &groups.GroupRef{PublicID: "AGBBBBBBBBBBBB", Number: 1287, Title: "PostgresPrimaryDown"}
	const with = `"resolved_with":{"id":"AGBBBBBBBBBBBB","number":1287,"title":"PostgresPrimaryDown"}`
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID, "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body), with) {
		t.Errorf("resolved with its main alert group = %d %s", a.status, a.body)
	}
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups", "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body), with) {
		t.Errorf("list = %d %s", a.status, a.body)
	}
}

// TestAttachedFilterAPI is C-37.FR-13 on the API: listAlertGroups and getAlertGroupCounts take attached — only and
// none select, any (the default) does not — and attached_to, a main Alert Group's public_id, into the filter of the
// list and of the counts; another value of attached or a malformed attached_to is 400; the list items carry
// attached_to, attached_count and resolved_with, and the allowed_commands that follow from them, as the read does.
func TestAttachedFilterAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	const main = "AGBBBBBBBBBBBB"
	for _, path := range []string{"/api/v1/alert-groups", "/api/v1/alert-group-counts"} {
		for _, q := range []string{"attached=only", "attached=none", "attached=any", "", "attached_to=" + main,
			"attached=none&attached_to=" + main} {
			if a := x.as(t, groupsReader, http.MethodGet, path+"?"+q, ""); a.status != http.StatusOK {
				t.Fatalf("%s?%s = %d %s", path, q, a.status, a.body)
			}
		}
		for _, q := range []string{"attached=some", "attached_to=nonsense"} {
			if a := x.as(t, groupsReader, http.MethodGet, path+"?"+q, ""); a.status != http.StatusBadRequest {
				t.Errorf("%s?%s = %d %s", path, q, a.status, a.body)
			}
		}
	}
	yes, no := true, false
	want := []struct {
		attached   *bool
		attachedTo string
	}{{&yes, ""}, {&no, ""}, {nil, ""}, {nil, ""}, {nil, main}, {&no, main}}
	for i, w := range want {
		for _, f := range []groups.Filter{fg.lists[i].Filter, fg.counts[i]} {
			if !reflect.DeepEqual(f.Attached, w.attached) || f.AttachedTo != w.attachedTo {
				t.Errorf("filter %d: attached %v to %q", i, f.Attached, f.AttachedTo)
			}
		}
	}
	fg.err = &groups.FieldError{Pointer: "/query/attached_to", Code: groups.CodeUnknownID, Detail: "No such Alert Group."}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups?attached_to=AGZZZZZZZZZZZZ", ""); a.status !=
		http.StatusUnprocessableEntity || !strings.Contains(string(a.body), "/query/attached_to") {
		t.Errorf("an unknown main alert group = %d %s", a.status, a.body)
	}
	fg.err = nil

	ft := x.srv.tokens.(*fakeTokens)
	ft.idents["mstr_pat_attach"] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"alert-groups:read", "alert-groups:note", "alert-groups:resolve",
			"alert-groups:attach"}, Transport: audit.TransportAPI, Token: &auth.Token{ID: 44, Name: "attach"}}
	fg.view.Status, fg.view.Resolution = groups.StatusFiring, nil
	for _, c := range []struct {
		to      *groups.GroupRef
		count   int64
		with    *groups.GroupRef
		body    []string
		allowed string
	}{
		{nil, 0, nil, []string{`"attached_to":null`, `"attached_count":0`, `"resolved_with":null`},
			`"allowed_commands":["resolve","add_note","attach"]`},
		{nil, 2, nil, []string{`"attached_to":null`, `"attached_count":2`}, `"allowed_commands":["resolve","add_note"]`},
		{&groups.GroupRef{PublicID: main, Number: 1287, Title: "PostgresPrimaryDown"}, 0, nil,
			[]string{`"attached_to":{"id":"AGBBBBBBBBBBBB","number":1287,"title":"PostgresPrimaryDown"}`},
			`"allowed_commands":["add_note","detach"]`},
	} {
		fg.view.AttachedTo, fg.view.AttachedCount, fg.view.ResolvedWith = c.to, c.count, c.with
		a := x.as(t, "mstr_pat_attach", http.MethodGet, "/api/v1/alert-groups", "")
		for _, want := range append(c.body, c.allowed) {
			if a.status != http.StatusOK || !strings.Contains(string(a.body), want) {
				t.Errorf("the list item lacks %s: %d %s", want, a.status, a.body)
			}
		}
	}
}

// TestAlertsOfAttachedAPI is C-37.FR-12 on the API: listAlertGroupAlerts lists the Alerts of the attached Alert Groups
// after the Alert Group's own unless include_attached is false, each item naming its alert_group, null for its own,
// and its cursor carries the place of the Alert Group; a cursor without it, of 0.2.0, reads the own Alerts.
func TestAlertsOfAttachedAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	for i, q := range []string{"", "?include_attached=true", "?include_attached=false"} {
		if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/alerts"+q, ""); a.status !=
			http.StatusOK || !strings.Contains(string(a.body), `"alert_group":null`) {
			t.Fatalf("%s = %d %s", q, a.status, a.body)
		}
		if fg.alerts[i].OwnOnly != (i == 2) {
			t.Errorf("%s: own only %v", q, fg.alerts[i].OwnOnly)
		}
	}
	fg.alertGroup = &groups.GroupRef{PublicID: "AGBBBBBBBBBBBB", Number: 1288, Title: "CheckoutLatencyHigh"}
	fg.next = &groups.AlertPosition{Seq: 1288, Rank: 1, ID: 9}
	a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/alerts?limit=2", "")
	var list gen.AlertGroupAlertList
	decodeInto(t, a, &list)
	if a.status != http.StatusOK || !list.Items[0].AlertGroup.IsNull() ||
		list.Items[1].AlertGroup.MustGet().Number != 1288 || *list.Items[1].AlertGroup.MustGet().Title !=
		"CheckoutLatencyHigh" {
		t.Fatalf("alerts = %d %s", a.status, a.body)
	}
	cursor := list.NextCursor.MustGet()
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/alerts?cursor="+cursor, ""); a.status !=
		http.StatusOK || *fg.alerts[len(fg.alerts)-1].After != (groups.AlertPosition{Seq: 1288, Rank: 1, ID: 9}) {
		t.Errorf("next page %d %+v", a.status, fg.alerts[len(fg.alerts)-1].After)
	}
	old := encodeCursor(alertGroupAlertsCursor, struct {
		Rank int   `json:"r"`
		ID   int64 `json:"i"`
	}{1, 4})
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/alerts?cursor="+old, ""); a.status !=
		http.StatusOK || *fg.alerts[len(fg.alerts)-1].After != (groups.AlertPosition{Rank: 1, ID: 4}) {
		t.Errorf("a cursor of 0.2.0 = %d %+v", a.status, fg.alerts[len(fg.alerts)-1].After)
	}
}

// TestTimelineAttachAPI is C-37.FR-15 and C-09.FR-22 on the API: attached, status_followed and detached are status
// entries naming their main Alert Group with its title in main_alert_group, omitted once it is gone;
// alert_group_attached and alert_group_detached are system entries with their event naming the attached Alert Group in
// attached_alert_group; the other entries carry neither field.
func TestTimelineAttachAPI(t *testing.T) {
	ivan := &groups.ActorRef{Kind: "user", PublicID: "SRAAAAAAAAAAJ1", Name: "Ivan", Login: "ivan"}
	actor := groups.TimelineActor{Kind: "user", Ref: ivan, Transport: "api"}
	main := &groups.GroupRef{PublicID: "AGBBBBBBBBBBBB", Number: 1287, Title: "PostgresPrimaryDown"}
	entry := func(kind groups.Kind, event string, other *groups.GroupRef) string {
		t.Helper()
		e := groups.TimelineEntry{PublicID: "TEAAAAAAAAAAT1", At: t0, Kind: kind, Event: event, Actor: actor,
			Loudness: groups.Quiet, Mentions: []string{}, From: groups.StatusFiring, To: groups.StatusAcknowledged,
			Owner: ivan, Other: other}
		if kind == groups.KindSystem {
			e.System = event
		}
		v, err := timelineEntryOf(e)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(v)
		return string(raw)
	}
	const named = `{"id":"AGBBBBBBBBBBBB","number":1287,"title":"PostgresPrimaryDown"}`
	// status_followed names the person behind it in caused_by, null for a change the system made; no other entry has
	// the field (C-37.FR-5, FR-6).
	followed := func(cause *groups.ActorRef) string {
		t.Helper()
		v, err := timelineEntryOf(groups.TimelineEntry{PublicID: "TEAAAAAAAAAAT2", At: t0, Kind: groups.KindStatus,
			Event: "status_followed", Actor: groups.TimelineActor{Kind: "system", Transport: "system"},
			Loudness: groups.Quiet, Mentions: []string{}, From: groups.StatusFiring, To: groups.StatusResolved,
			Other: main, CausedBy: cause})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(v)
		return string(raw)
	}
	if got := followed(ivan); !strings.Contains(got,
		`"caused_by":{"deactivated":false,"id":"SRAAAAAAAAAAJ1","kind":"user","login":"ivan","name":"Ivan"}`) {
		t.Errorf("status_followed caused by ivan: %s", got)
	}
	if got := followed(nil); !strings.Contains(got, `"caused_by":null`) {
		t.Errorf("status_followed by the system: %s", got)
	}
	if got := entry(groups.KindStatus, "attached", main); strings.Contains(got, "caused_by") {
		t.Errorf("attached carries caused_by: %s", got)
	}
	for _, event := range []string{"attached", "status_followed", "detached"} {
		got := entry(groups.KindStatus, event, main)
		for _, want := range []string{`"kind":"status"`, `"event":"` + event + `"`, `"loudness":"quiet"`,
			`"mentions":[]`, `"main_alert_group":` + named, `"to_status":"acknowledged"`} {
			if !strings.Contains(got, want) {
				t.Errorf("%s lacks %s: %s", event, want, got)
			}
		}
		if gone := entry(groups.KindStatus, event, nil); strings.Contains(gone, `"main_alert_group"`) {
			t.Errorf("%s of a main alert group gone: %s", event, gone)
		}
	}
	for _, event := range []string{"alert_group_attached", "alert_group_detached"} {
		got := entry(groups.KindSystem, event, main)
		for _, want := range []string{`"kind":"system"`, `"system_event":"` + event + `"`, `"event":"` + event + `"`,
			`"attached_alert_group":` + named} {
			if !strings.Contains(got, want) {
				t.Errorf("%s lacks %s: %s", event, want, got)
			}
		}
		if gone := entry(groups.KindSystem, event, nil); strings.Contains(gone, `"attached_alert_group"`) {
			t.Errorf("%s of an attached alert group gone: %s", event, gone)
		}
		if strings.Contains(got, "main_alert_group") {
			t.Errorf("%s names a main alert group: %s", event, got)
		}
	}
	if other := entry(groups.KindStatus, "acknowledged", nil) + entry(groups.KindSystem, "destination_joined", nil); strings.Contains(
		other, "main_alert_group") || strings.Contains(other, "attached_alert_group") {
		t.Errorf("another entry %s", other)
	}
}

// TestAlertGroupNotesAPI is listAlertGroupNotes and createAlertGroupNote (C-10.FR-8, C-04.AC-6, C-10.AC-18): the
// Notes by cursor with their author, readable with alert-groups:read; a Note created through the dispatcher, which
// checks alert-groups:note, so a reader is refused with 403; a Note longer than alert_group.note_max_length is
// refused by the request validation with too_long.
func TestAlertGroupNotesAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	fc := &fakeCommands{}
	x.srv.commands = fc
	ft := x.srv.tokens.(*fakeTokens)
	ft.idents["mstr_pat_note"] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"alert-groups:read", "alert-groups:note"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 43, Name: "note"}}
	path := "/api/v1/alert-groups/" + groupID + "/notes"
	a := x.as(t, groupsReader, http.MethodGet, path+"?limit=2", "")
	var list gen.NoteList
	decodeInto(t, a, &list)
	if a.status != http.StatusOK || len(list.Items) != 2 || !list.Items[0].Author.Deactivated ||
		list.Items[0].Author.Kind != gen.ActorRefKindUser || list.Items[1].Transport != gen.TransportApi ||
		list.NextCursor.IsNull() {
		t.Fatalf("notes = %d %s", a.status, a.body)
	}
	a = x.as(t, groupsReader, http.MethodGet, path+"?cursor="+list.NextCursor.MustGet(), "")
	if a.status != http.StatusOK || fg.notes[1] == nil || fg.notes[1].ID != 9 || !fg.notes[1].At.Equal(t0) ||
		a.json(t)["next_cursor"] != nil {
		t.Errorf("second page = %d %s", a.status, a.body)
	}
	if a := x.as(t, groupsReader, http.MethodGet, path+"?cursor=e30", ""); a.status != http.StatusBadRequest {
		t.Errorf("a bad cursor = %d", a.status)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/AGZZZZZZZZZZZZ/notes", ""); a.status !=
		http.StatusNotFound {
		t.Errorf("an unknown alert group = %d", a.status)
	}
	if a := x.as(t, groupsNone, http.MethodGet, path, ""); a.status != http.StatusForbidden {
		t.Errorf("notes without alert-groups:read = %d", a.status)
	}

	a = x.as(t, "mstr_pat_note", http.MethodPost, path, `{"body":"Restarted the disk daemon."}`)
	var n gen.Note
	decodeInto(t, a, &n)
	if a.status != http.StatusCreated || n.Body != "Restarted the disk daemon." || n.Author.Name != "robot" ||
		len(fc.notes) != 1 || fc.callers[0].Actor.TokenName != "note" || fc.calls[0] != "add_note "+groupID {
		t.Errorf("create = %d %s, %v", a.status, a.body, fc.calls)
	}
	// The dispatcher checks the Permission: the middleware lets a reader through, the command layer refuses.
	if a := x.as(t, groupsReader, http.MethodPost, path, `{"body":"x"}`); a.status != http.StatusForbidden ||
		fc.calls[len(fc.calls)-1] != "add_note "+groupID {
		t.Errorf("a reader's note = %d %s", a.status, a.body)
	}
	long := strings.Repeat("x", 4001)
	if a := x.as(t, "mstr_pat_note", http.MethodPost, path, `{"body":"`+long+`"}`); a.status !=
		http.StatusBadRequest || a.json(t)["errors"].([]any)[0].(map[string]any)["code"] != "too_long" {
		t.Errorf("a note too long = %d %s", a.status, a.body)
	}
	fc.err = errBoom
	if a := x.as(t, "mstr_pat_note", http.MethodPost, path, `{"body":"x"}`); a.status !=
		http.StatusInternalServerError {
		t.Errorf("a failing note = %d", a.status)
	}
}

// TestAlertGroupCountsAPI is getAlertGroupCounts: the counts per status tab for the filters of the list.
func TestAlertGroupCountsAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-group-counts?label=namespace%3D%22payments%22&q=%2312", "")
	var c gen.AlertGroupCounts
	decodeInto(t, a, &c)
	if a.status != http.StatusOK || c != (gen.AlertGroupCounts{Firing: 1, Acknowledged: 2, Snoozed: 3, Resolved: 4,
		All: 10}) || len(fg.counts[0].Matchers) != 1 || fg.counts[0].Query != "#12" {
		t.Errorf("counts = %d %s %+v", a.status, a.body, fg.counts)
	}
}

// TestListRelatedAlertGroupsAPI is listRelatedAlertGroups (C-09.FR-20): number, status, start, duration and who
// resolved them, by cursor.
func TestListRelatedAlertGroupsAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/related?limit=2", "")
	var list gen.RelatedAlertGroupList
	decodeInto(t, a, &list)
	if a.status != http.StatusOK || len(list.Items) != 2 || list.Items[0].Number != 411 ||
		list.Items[0].DurationSeconds.MustGet() != 3600 || list.Items[0].Resolution.By != gen.ResolverKindSystem ||
		!list.Items[1].DurationSeconds.IsNull() || list.Items[1].Resolution != nil || list.NextCursor.IsNull() {
		t.Fatalf("related = %d %s", a.status, a.body)
	}
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/related?cursor="+
		list.NextCursor.MustGet(), "")
	decodeInto(t, a, &list)
	if a.status != http.StatusOK || fg.related[1] == nil || fg.related[1].ID != 3 || !list.NextCursor.IsNull() {
		t.Errorf("next page %d %+v", a.status, fg.related)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/related?cursor=x", ""); a.status !=
		http.StatusBadRequest {
		t.Errorf("a bad cursor = %d", a.status)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/AGZZZZZZZZZZZZ/related", ""); a.status !=
		http.StatusNotFound {
		t.Errorf("unknown = %d", a.status)
	}
}

// TestAlertGroupStatisticsAPI is getAlertGroupStatistics (C-09.FR-15): totals and days per subject, durations null
// without any, and a field error as 422.
func TestAlertGroupStatisticsAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-group-statistics?group_by=route&route="+routeID+
		"&integration=NTAAAAAAAAAAAA&time_zone=Europe/Berlin&from=2026-10-01T00:00:00Z&to=2026-10-08T00:00:00Z", "")
	var st gen.AlertGroupStatistics
	decodeInto(t, a, &st)
	if a.status != http.StatusOK || st.GroupBy != gen.AlertGroupStatisticsGroupByRoute || len(st.Items) != 1 ||
		st.Items[0].AlertGroupCount != 3 || st.Items[0].TimeToResolve.MedianSeconds.MustGet() != 1200 ||
		!st.Items[0].TimeToAcknowledge.MedianSeconds.IsNull() || st.Items[0].PerDay[0].Date.String() != "2026-10-07" {
		t.Fatalf("statistics = %d %s", a.status, a.body)
	}
	if r := fg.stats[0]; r.GroupBy != "route" || r.TimeZone != "Europe/Berlin" || !slices.Equal(r.Filter.Routes,
		[]string{routeID}) || len(r.Filter.Integrations) != 1 || r.Filter.From == nil || r.Filter.To == nil ||
		r.Filter.Me.Kind != audit.ActorUser || r.Filter.Me.ID == 0 {
		t.Errorf("request %+v", r)
	}
	// Per Team, with the filters of the list and the User of the first acknowledgement (C-09.FR-29, FR-30).
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-group-statistics?group_by=team&team=mine"+
		"&severity=critical&urgent=true&reopened=false&label=namespace%3D%22payments%22&label=pod%3D~%22api-.%2A%22"+
		"&first_acknowledged_by=me&route="+routeID+"&integration=NTAAAAAAAAAAAA", "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body), `"group_by":"team"`) {
		t.Fatalf("per team = %d %s", a.status, a.body)
	}
	if f := fg.stats[1].Filter; fg.stats[1].GroupBy != groups.ByTeam || f.Team != groups.TeamMine ||
		len(f.Severities) != 1 || !*f.Urgent || *f.Reopened || len(f.Matchers) != 2 ||
		f.FirstAcknowledgedBy != groups.OwnerMe || len(f.Routes) != 1 || len(f.Integrations) != 1 ||
		f.Me.Kind != audit.ActorUser || f.Me.ID == 0 {
		t.Errorf("filter %+v", f)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-group-statistics?group_by=team&label=%3D%3D",
		""); a.status != http.StatusBadRequest {
		t.Errorf("a bad matcher = %d %s", a.status, a.body)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-group-statistics?group_by=route&time_zone=Mars/Olympus",
		""); a.status != http.StatusUnprocessableEntity {
		t.Errorf("a bad zone = %d %s", a.status, a.body)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-group-statistics", ""); a.status !=
		http.StatusBadRequest {
		t.Errorf("without group_by = %d", a.status)
	}
	fg.err = errBoom
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-group-statistics?group_by=integration", ""); a.status !=
		http.StatusInternalServerError {
		t.Errorf("a failure = %d", a.status)
	}
}

// TestAlertGroupStatisticsAllAPI is getAlertGroupStatistics?group_by=all (C-40.FR-2, FR-4, FR-5, C-40.AC-6): one item
// with subject null, per_day empty and per_hour with the critical ones for a period of a day, every filter reaching
// the service with the caller; an item of a Route has subject, per_day with critical_count and no per_hour. A
// Viewer's and a Responder's session and a token with only alert-groups:read read the Admin's answer, a token without
// it gets 403 and no credentials 401.
func TestAlertGroupStatisticsAllAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	responder := user(7, "SREEEEEEEEEEEE", "responder", auth.RoleResponder)
	x.users.users[7] = responder
	x.sessions.sessions[responderCookie] = session(7, responder, auth.StateActive)
	x.sessions.cookies[7] = responderCookie
	path := "/api/v1/alert-group-statistics?group_by=all&route=" + routeID + "&integration=NTAAAAAAAAAAAA" +
		"&severity=critical&urgent=true&team=mine&reopened=false&label=cluster%3D~%22s.%22&first_acknowledged_by=me" +
		"&from=2026-10-06T12:00:00Z&to=2026-10-07T12:00:00Z&time_zone=Asia/Kolkata"
	a := x.as(t, groupsReader, http.MethodGet, path, "")
	want := `{"from":"2026-10-04T12:00:00Z","group_by":"all","items":[{"alert_group_count":5,"per_day":[],` +
		`"per_hour":[{"alert_group_count":5,"critical_count":2,"hour":"2026-10-07T09:30:00Z","time_to_acknowledge":` +
		`{"count":0,"median_seconds":null,"p95_seconds":null},"time_to_resolve":{"count":1,"median_seconds":1200,` +
		`"p95_seconds":1200}}],"subject":null,"time_to_acknowledge":{"count":0,"median_seconds":null,` +
		`"p95_seconds":null},"time_to_resolve":{"count":1,"median_seconds":1200,"p95_seconds":1200}}],` +
		`"to":"2026-10-05T12:00:00Z"}`
	if a.status != http.StatusOK || strings.TrimSpace(string(a.body)) != want {
		t.Fatalf("all = %d %s", a.status, a.body)
	}
	if r := fg.stats[0]; r.GroupBy != groups.ByAll || r.TimeZone != "Asia/Kolkata" || len(r.Filter.Routes) != 1 ||
		len(r.Filter.Integrations) != 1 || len(r.Filter.Severities) != 1 || !*r.Filter.Urgent ||
		r.Filter.Team != groups.TeamMine || *r.Filter.Reopened || len(r.Filter.Matchers) != 1 ||
		r.Filter.FirstAcknowledgedBy != groups.OwnerMe || r.Filter.From == nil || r.Filter.To == nil ||
		r.Filter.Me.Kind != audit.ActorUser || r.Filter.Me.ID == 0 {
		t.Errorf("request %+v", r)
	}
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-group-statistics?group_by=route", "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body), `"per_day":[{"alert_group_count":3,`+
		`"critical_count":1,"date":"2026-10-07"`) || !strings.Contains(string(a.body), `"subject":{"id":"`+routeID) ||
		strings.Contains(string(a.body), "per_hour") {
		t.Errorf("by route = %d %s", a.status, a.body)
	}
	all := "/api/v1/alert-group-statistics?group_by=all"
	for name, a := range map[string]answer{
		"reader":      x.as(t, groupsReader, http.MethodGet, all, ""),
		"viewer":      x.call(t, http.MethodGet, all, "", "Cookie", viewerCookie),
		"responder":   x.call(t, http.MethodGet, all, "", "Cookie", responderCookie),
		"none":        x.as(t, groupsNone, http.MethodGet, all, ""),
		"no identity": x.call(t, http.MethodGet, all, ""),
	} {
		want := map[string]int{"none": http.StatusForbidden, "no identity": http.StatusUnauthorized}[name]
		if want == 0 {
			want = http.StatusOK
			if strings.TrimSpace(string(a.body)) != strings.TrimSpace(string(x.as(t, fullToken, http.MethodGet, all,
				"").body)) {
				t.Errorf("%s reads other values: %s", name, a.body)
			}
		}
		if a.status != want {
			t.Errorf("%s = %d %s", name, a.status, a.body)
		}
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-group-statistics?group_by=page", ""); a.status !=
		http.StatusBadRequest {
		t.Errorf("an unknown group_by = %d", a.status)
	}
}

// TestAlertTitleStatisticsAPI is getAlertTitleStatistics (C-40.FR-3, FR-7, C-40.AC-5, AC-6): the titles with their
// counts, time to resolve and Routes, every filter and the time zone reaching the service with the caller; a Viewer's
// and a Responder's session and a token with only alert-groups:read read the Admin's answer, a token without it gets
// 403 and no credentials 401; the refusals of the service — an unknown Team or Route, me from a Service account, a
// time zone that is not one — are 422 at their parameter, a malformed Route id 400.
func TestAlertTitleStatisticsAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	responder := user(7, "SREEEEEEEEEEEE", "responder", auth.RoleResponder)
	x.users.users[7] = responder
	x.sessions.sessions[responderCookie] = session(7, responder, auth.StateActive)
	x.sessions.cookies[7] = responderCookie
	path := "/api/v1/alert-title-statistics"
	a := x.as(t, groupsReader, http.MethodGet, path+"?route="+routeID+"&integration=NTAAAAAAAAAAAA&severity=critical"+
		"&urgent=false&team=TM0000000000PA&reopened=true&label=cluster%3D~%22s.%22&first_acknowledged_by=SRAAAAAAAAAAA9"+
		"&from=2026-10-01T00:00:00Z&to=2026-10-08T00:00:00Z&time_zone=Europe/Berlin", "")
	want := `{"from":"2026-09-28T12:00:00Z","items":[{"alert_group_count":3,"never_acknowledged_count":2,` +
		`"reopen_count":2,"routes":[{"id":"` + routeID + `","name":"payments"},{"id":"RTBBBBBBBBBBBB","name":"search"}],` +
		`"time_to_resolve":{"count":2,"median_seconds":600,"p95_seconds":1170},"title":"KubePodCrashLooping"},` +
		`{"alert_group_count":2,"never_acknowledged_count":0,"reopen_count":1,"routes":[],"time_to_resolve":` +
		`{"count":0,"median_seconds":null,"p95_seconds":null},"title":"NodeDown"}],"to":"2026-10-05T12:00:00Z"}`
	if a.status != http.StatusOK || strings.TrimSpace(string(a.body)) != want {
		t.Fatalf("titles = %d %s", a.status, a.body)
	}
	if f := fg.titles[0]; len(f.Routes) != 1 || len(f.Integrations) != 1 || len(f.Severities) != 1 || *f.Urgent ||
		f.Team != "TM0000000000PA" || !*f.Reopened || len(f.Matchers) != 1 || f.FirstAcknowledgedBy != "SRAAAAAAAAAAA9" ||
		f.From == nil || f.To == nil || f.Me.Kind != audit.ActorUser || f.Me.ID == 0 ||
		fg.titleZones[0] != "Europe/Berlin" {
		t.Errorf("filter %+v, zone %v", f, fg.titleZones)
	}
	if a := x.as(t, groupsReader, http.MethodGet, path, ""); a.status != http.StatusOK ||
		fg.titleZones[len(fg.titleZones)-1] != "" {
		t.Errorf("without a time zone = %d %v", a.status, fg.titleZones)
	}
	for name, a := range map[string]answer{
		"admin":       x.as(t, fullToken, http.MethodGet, path, ""),
		"reader":      x.as(t, groupsReader, http.MethodGet, path, ""),
		"viewer":      x.call(t, http.MethodGet, path, "", "Cookie", viewerCookie),
		"responder":   x.call(t, http.MethodGet, path, "", "Cookie", responderCookie),
		"none":        x.as(t, groupsNone, http.MethodGet, path, ""),
		"no identity": x.call(t, http.MethodGet, path, ""),
	} {
		want := map[string]int{"none": http.StatusForbidden, "no identity": http.StatusUnauthorized}[name]
		if want == 0 {
			want = http.StatusOK
			if strings.TrimSpace(string(a.body)) != strings.TrimSpace(string(x.as(t, fullToken, http.MethodGet, path,
				"").body)) {
				t.Errorf("%s reads other values: %s", name, a.body)
			}
		}
		if a.status != want {
			t.Errorf("%s = %d %s", name, a.status, a.body)
		}
	}
	if a := x.as(t, groupsReader, http.MethodGet, path+"?time_zone=Mars/Olympus", ""); a.status !=
		http.StatusUnprocessableEntity || problemCode(t, a) != "/query/time_zone invalid_format" {
		t.Errorf("a bad zone = %d %s", a.status, a.body)
	}
	for _, p := range []string{path + "?route=bad", path + "?integration=bad", path + "?label=%3D%3D"} {
		if a := x.as(t, groupsReader, http.MethodGet, p, ""); a.status != http.StatusBadRequest {
			t.Errorf("%s = %d %s", p, a.status, a.body)
		}
	}
	for _, c := range []struct {
		token, query, err string
	}{
		{serviceToken, "?first_acknowledged_by=me", "/query/first_acknowledged_by unsupported"},
		{groupsReader, "?team=TM0000000000X", "/query/team unknown_id"},
		{groupsReader, "?route=RTZZZZZZZZZZZZ", "/query/route unknown_id"},
	} {
		parts := strings.SplitN(c.err, " ", 2)
		fg.err = &groups.FieldError{Pointer: parts[0], Code: parts[1], Detail: "x"}
		if a := x.as(t, c.token, http.MethodGet, path+c.query, ""); a.status != http.StatusUnprocessableEntity ||
			problemCode(t, a) != c.err {
			t.Errorf("%s = %d %s", c.query, a.status, a.body)
		}
	}
	fg.err = errBoom
	if a := x.as(t, groupsReader, http.MethodGet, path, ""); a.status != http.StatusInternalServerError {
		t.Errorf("a failure = %d", a.status)
	}
}

// TestPageStatisticsAPI is getPageStatistics (C-40.FR-3, FR-6, C-40.AC-4, AC-6): the people Paged with their counts
// and the moment from which Pages outside Working hours are recorded, null while none is; every filter reaches the
// service with the caller; a Viewer's and a Responder's session and a token with only alert-groups:read read the
// Admin's answer, a token without it gets 403 and no credentials 401; the refusals of the service are 422 at their
// parameter, a malformed id 400, and a failure 500.
func TestPageStatisticsAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	responder := user(7, "SREEEEEEEEEEEE", "responder", auth.RoleResponder)
	x.users.users[7] = responder
	x.sessions.sessions[responderCookie] = session(7, responder, auth.StateActive)
	x.sessions.cookies[7] = responderCookie
	path := "/api/v1/page-statistics"
	since := time.Date(2026, 9, 30, 8, 15, 0, 0, time.UTC)
	fg.pagesSince = &since
	a := x.as(t, groupsReader, http.MethodGet, path+"?route="+routeID+"&integration=NTAAAAAAAAAAAA&severity=critical"+
		"&urgent=true&team=mine&reopened=false&label=cluster%3D~%22s.%22&first_acknowledged_by=me"+
		"&from=2026-10-01T00:00:00Z&to=2026-10-08T00:00:00Z", "")
	want := `{"from":"2026-09-28T12:00:00Z","items":[{"acknowledged_first_count":1,"calls_count":2,` +
		`"direct_messages_count":3,"not_reached_count":1,"outside_working_hours_count":2,"paged_count":2,"user":{"deactivated":false,` +
		`"id":"SRAAAAAAAAAAP1","kind":"user","login":"petr","name":"Petr"}},{"acknowledged_first_count":0,` +
		`"calls_count":0,"direct_messages_count":0,"not_reached_count":0,"outside_working_hours_count":0,"paged_count":1,"user":` +
		`{"deactivated":false,"id":"SRAAAAAAAAAAI1","kind":"user","login":"ivan","name":"Ivan"}}],` +
		`"outside_working_hours_since":"2026-09-30T08:15:00Z","to":"2026-10-05T12:00:00Z"}`
	if a.status != http.StatusOK || strings.TrimSpace(string(a.body)) != want {
		t.Fatalf("paged = %d %s", a.status, a.body)
	}
	if f := fg.pages[0]; len(f.Routes) != 1 || len(f.Integrations) != 1 || len(f.Severities) != 1 || !*f.Urgent ||
		f.Team != groups.TeamMine || *f.Reopened || len(f.Matchers) != 1 || f.FirstAcknowledgedBy != groups.OwnerMe ||
		f.From == nil || f.To == nil || f.Me.Kind != audit.ActorUser || f.Me.ID == 0 {
		t.Errorf("filter %+v", f)
	}
	fg.pagesSince = nil
	if a := x.as(t, groupsReader, http.MethodGet, path, ""); a.status != http.StatusOK ||
		!strings.Contains(string(a.body), `"outside_working_hours_since":null`) {
		t.Errorf("nothing recorded = %d %s", a.status, a.body)
	}
	for name, a := range map[string]answer{
		"admin":       x.as(t, fullToken, http.MethodGet, path, ""),
		"reader":      x.as(t, groupsReader, http.MethodGet, path, ""),
		"viewer":      x.call(t, http.MethodGet, path, "", "Cookie", viewerCookie),
		"responder":   x.call(t, http.MethodGet, path, "", "Cookie", responderCookie),
		"none":        x.as(t, groupsNone, http.MethodGet, path, ""),
		"no identity": x.call(t, http.MethodGet, path, ""),
	} {
		want := map[string]int{"none": http.StatusForbidden, "no identity": http.StatusUnauthorized}[name]
		if want == 0 {
			want = http.StatusOK
			if strings.TrimSpace(string(a.body)) != strings.TrimSpace(string(x.as(t, fullToken, http.MethodGet, path,
				"").body)) {
				t.Errorf("%s reads other values: %s", name, a.body)
			}
		}
		if a.status != want {
			t.Errorf("%s = %d %s", name, a.status, a.body)
		}
	}
	for _, p := range []string{path + "?route=bad", path + "?integration=bad", path + "?label=%3D%3D",
		path + "?from=yesterday"} {
		if a := x.as(t, groupsReader, http.MethodGet, p, ""); a.status != http.StatusBadRequest {
			t.Errorf("%s = %d %s", p, a.status, a.body)
		}
	}
	for _, c := range []struct {
		token, query, err string
	}{
		{serviceToken, "?first_acknowledged_by=me", "/query/first_acknowledged_by unsupported"},
		{groupsReader, "?team=TM0000000000X", "/query/team unknown_id"},
		{groupsReader, "?from=2026-10-08T00:00:00Z&to=2026-10-01T00:00:00Z", "/query/from out_of_range"},
	} {
		parts := strings.SplitN(c.err, " ", 2)
		fg.err = &groups.FieldError{Pointer: parts[0], Code: parts[1], Detail: "x"}
		if a := x.as(t, c.token, http.MethodGet, path+c.query, ""); a.status != http.StatusUnprocessableEntity ||
			problemCode(t, a) != c.err {
			t.Errorf("%s = %d %s", c.query, a.status, a.body)
		}
	}
	fg.err = errBoom
	if a := x.as(t, groupsReader, http.MethodGet, path, ""); a.status != http.StatusInternalServerError {
		t.Errorf("a failure = %d", a.status)
	}
}

// TestAlertGroupActorStatisticsAPI is getAlertGroupActorStatistics (C-09.FR-28, FR-30, C-09.AC-30, AC-32, AC-33): the
// items with their actor, a Service account marked as one and deactivated, and the item of nobody with actor null;
// the filters reach the service with the caller, whom me and mine name; a Viewer's session and a token with only
// alert-groups:read read it, as an Admin's does, without it the answer is 403 and without authentication 401; the
// refusals of the service — me or mine from a Service account, an unknown id — are 422 at their parameter.
func TestAlertGroupActorStatisticsAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	path := "/api/v1/alert-group-actor-statistics"
	a := x.as(t, groupsReader, http.MethodGet, path+"?route="+routeID+"&integration=NTAAAAAAAAAAAA&severity=critical"+
		"&urgent=true&team=TM0000000000PA&reopened=true&label=cluster%3D~%22s.%22&first_acknowledged_by=SRAAAAAAAAAAA9"+
		"&from=2026-10-01T00:00:00Z&to=2026-10-08T00:00:00Z", "")
	want := `{"from":"2026-09-28T12:00:00Z","items":[{"acknowledged_first_count":3,"actor":{"deactivated":false,` +
		`"id":"SRAAAAAAAAAAA9","kind":"user","login":"alice","name":"Alice"},"resolved_count":0,` +
		`"time_to_acknowledge":{"count":3,"median_seconds":240,"p95_seconds":1644}},{"acknowledged_first_count":0,` +
		`"actor":{"deactivated":true,"id":"SAAAAAAAAAAA20","kind":"service_account","name":"terraform"},` +
		`"resolved_count":1,"time_to_acknowledge":{"count":0,"median_seconds":null,"p95_seconds":null}},` +
		`{"acknowledged_first_count":1,"actor":null,"resolved_count":0,"time_to_acknowledge":{"count":1,` +
		`"median_seconds":600,"p95_seconds":600}}],"to":"2026-10-05T12:00:00Z"}`
	if a.status != http.StatusOK || strings.TrimSpace(string(a.body)) != want {
		t.Fatalf("by people = %d %s", a.status, a.body)
	}
	if f := fg.actors[0]; len(f.Routes) != 1 || len(f.Integrations) != 1 || len(f.Severities) != 1 || !*f.Urgent ||
		f.Team != "TM0000000000PA" || !*f.Reopened || len(f.Matchers) != 1 || f.FirstAcknowledgedBy != "SRAAAAAAAAAAA9" ||
		f.From == nil || f.To == nil || f.Me.Kind != audit.ActorUser || f.Me.ID == 0 {
		t.Errorf("filter %+v", f)
	}
	for name, a := range map[string]answer{
		"admin":       x.as(t, fullToken, http.MethodGet, path, ""),
		"reader":      x.as(t, groupsReader, http.MethodGet, path, ""),
		"viewer":      x.call(t, http.MethodGet, path, "", "Cookie", viewerCookie),
		"none":        x.as(t, groupsNone, http.MethodGet, path, ""),
		"no identity": x.call(t, http.MethodGet, path, ""),
		"no identity, per route": x.call(t, http.MethodGet, "/api/v1/alert-group-statistics?group_by=route",
			""),
	} {
		want := map[string]int{"none": http.StatusForbidden, "no identity": http.StatusUnauthorized,
			"no identity, per route": http.StatusUnauthorized}[name]
		if want == 0 {
			want = http.StatusOK
			if strings.TrimSpace(string(a.body)) != strings.TrimSpace(string(x.as(t, fullToken, http.MethodGet, path,
				"").body)) {
				t.Errorf("%s reads other values: %s", name, a.body)
			}
		}
		if a.status != want {
			t.Errorf("%s = %d %s", name, a.status, a.body)
		}
	}
	if a := x.as(t, serviceToken, http.MethodGet, path+"?team=mine&first_acknowledged_by=me", ""); a.status !=
		http.StatusOK || fg.actors[len(fg.actors)-1].Me.Kind != audit.ActorServiceAccount ||
		fg.actors[len(fg.actors)-1].Me.ID == 0 {
		t.Errorf("a service account's filter = %d %+v", a.status, fg.actors[len(fg.actors)-1])
	}
	if a := x.as(t, groupsReader, http.MethodGet, path+"?label=%3D%3D", ""); a.status != http.StatusBadRequest {
		t.Errorf("a bad matcher = %d %s", a.status, a.body)
	}
	// A malformed id of a Route or an Integration is refused by the validation of the request, as on the statistics
	// per subject.
	for _, p := range []string{path + "?route=bad", path + "?integration=bad",
		"/api/v1/alert-group-statistics?group_by=route&route=bad",
		"/api/v1/alert-group-statistics?group_by=integration&integration=bad"} {
		if a := x.as(t, groupsReader, http.MethodGet, p, ""); a.status != http.StatusBadRequest ||
			!strings.Contains(string(a.body), `"pointer":"/query/`) {
			t.Errorf("%s = %d %s", p, a.status, a.body)
		}
	}
	for _, c := range []struct {
		token, query, err string
	}{
		{serviceToken, "?first_acknowledged_by=me", "/query/first_acknowledged_by unsupported"},
		{serviceToken, "?team=mine", "/query/team unsupported"},
		{groupsReader, "?first_acknowledged_by=SAAAAAAAAAAA20", "/query/first_acknowledged_by unknown_id"},
		{groupsReader, "?team=TMZZZZZZZZZZZZ", "/query/team unknown_id"},
	} {
		parts := strings.SplitN(c.err, " ", 2)
		fg.err = &groups.FieldError{Pointer: parts[0], Code: parts[1], Detail: "x"}
		for _, p := range []string{path + c.query, "/api/v1/alert-group-statistics" + c.query + "&group_by=route"} {
			if a := x.as(t, c.token, http.MethodGet, p, ""); a.status != http.StatusUnprocessableEntity ||
				problemCode(t, a) != c.err {
				t.Errorf("%s = %d %s", p, a.status, a.body)
			}
		}
	}
	fg.err = errBoom
	if a := x.as(t, groupsReader, http.MethodGet, path, ""); a.status != http.StatusInternalServerError {
		t.Errorf("a failure = %d", a.status)
	}
}

// TestGetAlertGroupDetailsRemovedAPI: the notice details_removed carries the retention period.
func TestGetAlertGroupDetailsRemovedAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	days := int64(90)
	fg.view.DetailsRemoved = true
	fg.view.Notices = []groups.Notice{{Kind: groups.NoticeDetailsRemoved, RetentionDays: &days}}
	var g gen.AlertGroup
	decodeInto(t, x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID, ""), &g)
	if g.DetailsRemoved == nil || !*g.DetailsRemoved || len(*g.Notices) != 1 ||
		(*g.Notices)[0].Kind != gen.DetailsRemoved || (*g.Notices)[0].RetentionDays.MustGet() != 90 {
		t.Errorf("alert group %+v", g)
	}
}

// TestAlertGroupDeliveriesPastEditWindowAPI: listAlertGroupDeliveries reports past_edit_window (C-22.FR-9), true for
// a delivered Bridge Root message past its edit window and false for every other delivery.
func TestAlertGroupDeliveriesPastEditWindowAPI(t *testing.T) {
	x, _, fdl := newDestinationsAPI(t)
	fdl.states[groupID] = append(fdl.states[groupID], delivery.State{
		Destination: delivery.Ref{PublicID: "DSAAAAAAAAAAA4", Name: "bridged", Type: "bridge", Health: "healthy"},
		State:       "delivered", PastEditWindow: true, MessageURL: ptr("https://bridge.example.org/m/2"), UpdatedAt: t0})
	var list gen.AlertGroupDeliveryList
	decodeInto(t, x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/deliveries", ""), &list)
	got := map[string]bool{}
	for _, it := range list.Items {
		got[it.Destination.Id] = it.PastEditWindow
	}
	want := map[string]bool{mattermostID: false, telegramID: false, "DSAAAAAAAAAAA4": true}
	if len(got) != len(want) {
		t.Fatalf("items %+v", list.Items)
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s past_edit_window = %v, want %v", id, got[id], w)
		}
	}
	a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/deliveries", "")
	if !strings.Contains(string(a.body), `"past_edit_window":false`) {
		t.Errorf("the flag is not always present: %s", a.body)
	}
}

// TestListSnoozePresetsAPI is listSnoozePresets (C-10.FR-18, C-10.AC-22): the caller and the time zone of the request
// reach the command layer, the ends come back in its order with the time zone used and the Organization's settings,
// an unknown time zone is 422 invalid_format at /query/time_zone, and the middleware refuses a caller without
// alert-groups:snooze before the command layer.
func TestListSnoozePresetsAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	a := x.as(t, fullToken, http.MethodGet, "/api/v1/snooze-presets?time_zone=Europe/Berlin", "")
	var l gen.SnoozePresetList
	decodeInto(t, a, &l)
	if a.status != http.StatusOK || l.TimeZone != "Europe/Berlin" || l.WorkdayStart != "09:00" ||
		l.WeekStart != gen.Monday || len(l.Items) != 2 || l.Items[0].Preset != gen.Tomorrow ||
		!l.Items[0].Until.Equal(t0.Add(5*time.Hour)) || l.Items[1].Preset != gen.WeekStart {
		t.Fatalf("presets = %d %s", a.status, a.body)
	}
	if c := fg.callers[0]; fg.presets[0] != "Europe/Berlin" || c.Actor.Kind != audit.ActorUser ||
		c.Actor.TokenName != "full" || c.Transport != audit.TransportAPI {
		t.Errorf("request %q %+v", fg.presets[0], c)
	}
	if a := x.as(t, serviceToken, http.MethodGet, "/api/v1/snooze-presets", ""); a.status != http.StatusOK ||
		fg.presets[1] != "" || fg.callers[1].Actor.Kind != audit.ActorServiceAccount {
		t.Errorf("without a time zone = %d %s %q", a.status, a.body, fg.presets)
	}
	a = x.as(t, fullToken, http.MethodGet, "/api/v1/snooze-presets?time_zone=Mars/Base", "")
	if a.status != http.StatusUnprocessableEntity || problemCode(t, a) != "/query/time_zone invalid_format" {
		t.Errorf("Mars/Base = %d %s", a.status, a.body)
	}
	calls := len(fg.presets)
	for name, a := range map[string]answer{
		"viewer":      x.call(t, http.MethodGet, "/api/v1/snooze-presets", "", "Cookie", viewerCookie),
		"reader":      x.as(t, groupsReader, http.MethodGet, "/api/v1/snooze-presets", ""),
		"no identity": x.call(t, http.MethodGet, "/api/v1/snooze-presets", ""),
	} {
		want := http.StatusForbidden
		if name == "no identity" {
			want = http.StatusUnauthorized
		}
		if a.status != want {
			t.Errorf("%s = %d %s", name, a.status, a.body)
		}
	}
	if len(fg.presets) != calls {
		t.Errorf("a refused read reached the command layer: %q", fg.presets[calls:])
	}
	fg.err = errBoom
	if a := x.as(t, fullToken, http.MethodGet, "/api/v1/snooze-presets", ""); a.status != http.StatusInternalServerError {
		t.Errorf("a failure = %d", a.status)
	}
}

// TestTeamsAPI is C-25.FR-6, C-06.FR-19, C-09.FR-11 and C-09.FR-13 revised for L2 on the API: getAlertGroup and
// listAlertGroups carry the Teams of the Alert Group, each with the Team, the rule, the matcher and when it joined, a
// deleted Team marked deleted with its name; listAlertGroupAlerts carries the Teams of each Alert; the team_joined
// and unknown_team_value entries of the Timeline carry the Team, the rule, the matcher and the value; listAlertGroups
// and getAlertGroupCounts take team, a Team's public_id or mine, and answer the refusal of the service at /query/team.
func TestAlertGroupTeamsAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	matcher := `namespace=~"checkout|billing"`
	fg.view.Teams = []groups.GroupTeam{
		{TeamMembership: groups.TeamMembership{Team: groups.TeamRef{PublicID: "TM0000000000PA", Name: "Payments",
			Slug: "payments"}, Rule: groups.TeamRuleLabel}, JoinedAt: t0},
		{TeamMembership: groups.TeamMembership{Team: groups.TeamRef{PublicID: "TM0000000000CH", Name: "Checkout",
			Slug: "checkout-team", Deleted: true}, Rule: groups.TeamRuleMatcher, Matcher: &matcher},
			JoinedAt: t0.Add(time.Minute)},
	}
	want := `"teams":[{"joined_at":"2026-10-05T12:00:00Z","matcher":null,"rule":"label","team":{"deleted":false,` +
		`"id":"TM0000000000PA","name":"Payments","slug":"payments"}},{"joined_at":"2026-10-05T12:01:00Z",` +
		`"matcher":"namespace=~\"checkout|billing\"","rule":"matcher","team":{"deleted":true,"id":"TM0000000000CH",` +
		`"name":"Checkout","slug":"checkout-team"}}]`
	a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID, "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body), want) {
		t.Errorf("alert group = %d %s", a.status, a.body)
	}
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups?team=mine", "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body), want) || fg.lists[0].Team != groups.TeamMine ||
		fg.lists[0].Me.Kind != audit.ActorUser {
		t.Errorf("list = %d %s, filter %+v", a.status, a.body, fg.lists[0].Filter)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-group-counts?team=TM0000000000SE", ""); a.status !=
		http.StatusOK || fg.counts[0].Team != "TM0000000000SE" {
		t.Errorf("counts = %d %+v", a.status, fg.counts)
	}
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/alerts", "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body), `"teams":[{"matcher":"pod=~\"i.*\"",`+
		`"rule":"matcher","team":{"deleted":true,"id":"TM0000000000CH","name":"Checkout","slug":"checkout-team"}}]`) ||
		!strings.Contains(string(a.body), `"teams":[]`) {
		t.Errorf("alerts = %d %s", a.status, a.body)
	}
	joined, err := timelineEntryOf(groups.TimelineEntry{PublicID: "TEAAAAAAAAAAA7", At: t0, Kind: groups.KindAlerts,
		Event: string(groups.EventTeamJoined), Loudness: groups.Quiet, Mentions: []string{},
		Actor: groups.TimelineActor{Kind: "system", Transport: "system"}, Team: &groups.TeamRef{
			PublicID: "TM0000000000CH", Name: "Checkout", Slug: "checkout-team"}, TeamRule: ptr(groups.TeamRuleMatcher),
		TeamMatcher: &matcher})
	raw, _ := json.Marshal(joined)
	if err != nil || !strings.Contains(string(raw), `"team":{"deleted":false,"id":"TM0000000000CH","name":"Checkout",`+
		`"slug":"checkout-team"},"team_matcher":"namespace=~\"checkout|billing\"","team_rule":"matcher"`) {
		t.Errorf("team_joined %s, %v", raw, err)
	}
	unknown, err := timelineEntryOf(groups.TimelineEntry{PublicID: "TEAAAAAAAAAAA8", At: t0, Kind: groups.KindSystem,
		System: string(groups.SystemUnknownTeamValue), Event: string(groups.EventUnknownTeamValue),
		Loudness: groups.Quiet, Mentions: []string{}, Actor: groups.TimelineActor{Kind: "system", Transport: "system"},
		TeamValue: ptr("Payments")})
	raw, _ = json.Marshal(unknown)
	if err != nil || !strings.Contains(string(raw), `"event":"unknown_team_value"`) ||
		!strings.Contains(string(raw), `"system_event":"unknown_team_value"`) ||
		!strings.Contains(string(raw), `"team_value":"Payments"`) {
		t.Errorf("unknown_team_value %s, %v", raw, err)
	}
	fg.err = &groups.FieldError{Pointer: "/query/team", Code: groups.CodeUnsupported, Detail: "x"}
	a = x.as(t, serviceToken, http.MethodGet, "/api/v1/alert-groups?team=mine", "")
	if a.status != http.StatusUnprocessableEntity || !strings.Contains(string(a.body), `"pointer":"/query/team"`) {
		t.Errorf("team=mine by a service account = %d %s", a.status, a.body)
	}
}

// TestTimelineRemovalAPI is C-36.FR-6 at the API: the alerts_added of new Alerts that removed the acknowledgement is an
// entry of the kind alerts with from_status, to_status, previous_owner and the reason_code new_alerts; any other
// alerts_added has none of the three.
func TestTimelineRemovalAPI(t *testing.T) {
	system := groups.TimelineActor{Kind: "system", Transport: "system"}
	alice := &groups.ActorRef{Kind: "user", PublicID: "SR0000000000AL", Name: "Alice", Login: "alice"}
	removal, err := timelineEntryOf(groups.TimelineEntry{PublicID: "TEAAAAAAAAAAA9", At: t0, Kind: groups.KindAlerts,
		Event: string(groups.EventAlertsAdded), Loudness: groups.Loud, Mentions: []string{"owner", "new_alerts"},
		Actor: system, Reason: ptr(groups.ReasonNewAlerts), ReasonCode: groups.ReasonCodeNewAlerts,
		From: groups.StatusAcknowledged, To: groups.StatusFiring, PreviousOwner: alice,
		Fingerprints: []string{"fp1"}})
	raw, _ := json.Marshal(removal)
	var v map[string]any
	_ = json.Unmarshal(raw, &v)
	owner, _ := v["previous_owner"].(map[string]any)
	if err != nil || v["kind"] != "alerts" || v["from_status"] != "acknowledged" || v["to_status"] != "firing" ||
		v["reason_code"] != "new_alerts" || v["reason"] != "New Alerts arrived" || owner["login"] != "alice" ||
		v["loudness"] != "loud" {
		t.Errorf("removal %s, %v", raw, err)
	}
	added, err := timelineEntryOf(groups.TimelineEntry{PublicID: "TEAAAAAAAAAAB0", At: t0, Kind: groups.KindAlerts,
		Event: string(groups.EventAlertsAdded), Loudness: groups.Quiet, Mentions: []string{}, Actor: system,
		Fingerprints: []string{"fp2"}})
	raw, _ = json.Marshal(added)
	v = map[string]any{}
	_ = json.Unmarshal(raw, &v)
	_, from := v["from_status"]
	_, to := v["to_status"]
	_, previous := v["previous_owner"]
	if err != nil || from || to || previous || v["reason_code"] != nil {
		t.Errorf("alerts_added %s, %v", raw, err)
	}
}

// TestTimelineMentionNotDeliveredAPI is C-28.FR-3, AC-4 and C-11.FR-21 at the API: a mention_not_delivered delivery
// entry carries mention — the person, the entry's position and target with its User or Team, the Loud event and the
// reason — and the other delivery events none.
func TestTimelineMentionNotDeliveredAPI(t *testing.T) {
	bob := &groups.ActorRef{Kind: "user", PublicID: "SR0000000000BB", Name: "Bob", Login: "bob"}
	system := groups.TimelineActor{Kind: "system", Transport: "system"}
	onCall, err := timelineEntryOf(groups.TimelineEntry{PublicID: "DEAAAAAAAAAAA1", At: t0, Kind: groups.KindDelivery,
		Loudness: groups.Quiet, Mentions: []string{}, Actor: system, Delivery: &groups.DeliveryView{
			Event: "mention_not_delivered", Destination: groups.Ref{PublicID: "DSAAAAAAAAAAAA", Name: "payments-notice"},
			Mention: &groups.MentionView{User: bob, Position: 1, Target: &groups.MentionTarget{Kind: "on_call_of_team",
				TeamID: "TM0000000000PA", Team: &groups.TeamRef{PublicID: "TM0000000000PA", Name: "Payments",
					Slug: "payments"}}, Event: "new_alert_group", Reason: "no_account_link"}}})
	raw, _ := json.Marshal(onCall)
	if err != nil || !strings.Contains(string(raw), `"delivery_event":"mention_not_delivered"`) ||
		!strings.Contains(string(raw), `"mention":{"entry":{"position":1,"target":{"kind":"on_call_of_team",`+
			`"team":{"deleted":false,"id":"TM0000000000PA","name":"Payments","slug":"payments"},`+
			`"team_id":"TM0000000000PA"}},"event":"new_alert_group","reason":"no_account_link",`+
			`"user":{"deactivated":false,"id":"SR0000000000BB","login":"bob","name":"Bob"}}`) {
		t.Errorf("on-call %s, %v", raw, err)
	}
	person, err := timelineEntryOf(groups.TimelineEntry{PublicID: "DEAAAAAAAAAAA2", At: t0, Kind: groups.KindDelivery,
		Loudness: groups.Quiet, Mentions: []string{}, Actor: system, Delivery: &groups.DeliveryView{
			Event: "mention_not_delivered", Destination: groups.Ref{PublicID: "DSAAAAAAAAAAAA", Name: "bridge"},
			Mention: &groups.MentionView{User: bob, Target: &groups.MentionTarget{Kind: "user", UserID: "SR0000000000BB",
				User: bob}, Event: "reopen", Reason: "bridge_cannot_mention_people"}}})
	raw, _ = json.Marshal(person)
	if err != nil || !strings.Contains(string(raw), `"target":{"kind":"user","user":{"deactivated":false,`+
		`"id":"SR0000000000BB","login":"bob","name":"Bob"},"user_id":"SR0000000000BB"}}`) ||
		!strings.Contains(string(raw), `"reason":"bridge_cannot_mention_people"`) {
		t.Errorf("person %s, %v", raw, err)
	}
	// A group a bridge's Mention line left out names the group and no person (#626); a token names no entry or event.
	ops, err := timelineEntryOf(groups.TimelineEntry{PublicID: "DEAAAAAAAAAAA4", At: t0, Kind: groups.KindDelivery,
		Loudness: groups.Quiet, Mentions: []string{}, Actor: system, Delivery: &groups.DeliveryView{
			Event: "mention_not_delivered", Destination: groups.Ref{PublicID: "DSAAAAAAAAAAAA", Name: "bridge"},
			Mention: &groups.MentionView{Mention: &groups.MentionName{Kind: "group", Name: "ops"}, Position: 2,
				Target: &groups.MentionTarget{Kind: "group", Group: "ops"}, Event: "new_alerts",
				Reason: "message_too_long"}}})
	raw, _ = json.Marshal(ops)
	if err != nil || !strings.Contains(string(raw), `"mention":{"entry":{"position":2,"target":{"group":"ops",`+
		`"kind":"group"}},"event":"new_alerts","mention":{"kind":"group","name":"ops"},"reason":"message_too_long"}`) {
		t.Errorf("group %s, %v", raw, err)
	}
	here, err := timelineEntryOf(groups.TimelineEntry{PublicID: "DEAAAAAAAAAAA5", At: t0, Kind: groups.KindDelivery,
		Loudness: groups.Quiet, Mentions: []string{}, Actor: system, Delivery: &groups.DeliveryView{
			Event: "mention_not_delivered", Destination: groups.Ref{PublicID: "DSAAAAAAAAAAAA", Name: "bridge"},
			Mention: &groups.MentionView{Mention: &groups.MentionName{Kind: "everyone", Name: "here"},
				Target: &groups.MentionTarget{Kind: "everyone", Everyone: "here"}, Event: "reopen",
				Reason: "message_too_long"}}})
	raw, _ = json.Marshal(here)
	if err != nil || !strings.Contains(string(raw), `"target":{"everyone":"here","kind":"everyone"}`) {
		t.Errorf("everyone %s, %v", raw, err)
	}
	token, err := timelineEntryOf(groups.TimelineEntry{PublicID: "DEAAAAAAAAAAA6", At: t0, Kind: groups.KindDelivery,
		Loudness: groups.Quiet, Mentions: []string{}, Actor: system, Delivery: &groups.DeliveryView{
			Event: "mention_not_delivered", Destination: groups.Ref{PublicID: "DSAAAAAAAAAAAA", Name: "bridge"},
			Mention: &groups.MentionView{Mention: &groups.MentionName{Kind: "everyone", Name: "channel"},
				Reason: "message_too_long"}}})
	raw, _ = json.Marshal(token)
	if err != nil || !strings.Contains(string(raw),
		`"mention":{"mention":{"kind":"everyone","name":"channel"},"reason":"message_too_long"}`) {
		t.Errorf("token %s, %v", raw, err)
	}
	// The Team mention a Page's reply left out names the Page in place of an entry (#690).
	paged, err := timelineEntryOf(groups.TimelineEntry{PublicID: "DEAAAAAAAAAAA7", At: t0, Kind: groups.KindDelivery,
		Loudness: groups.Quiet, Mentions: []string{}, Actor: system, Delivery: &groups.DeliveryView{
			Event: "mention_not_delivered", Destination: groups.Ref{PublicID: "DSAAAAAAAAAAAA", Name: "bridge"},
			Mention: &groups.MentionView{Mention: &groups.MentionName{Kind: "group", Name: "payments_team"},
				Page: &groups.MentionPage{Step: 2, ChainName: "Primary"}, Reason: "message_too_long"}}})
	raw, _ = json.Marshal(paged)
	if err != nil || !strings.Contains(string(raw), `"mention":{"mention":{"kind":"group","name":"payments_team"},`+
		`"page":{"chain_name":"Primary","step":2},"reason":"message_too_long"}`) {
		t.Errorf("page %s, %v", raw, err)
	}
	publication, err := timelineEntryOf(groups.TimelineEntry{PublicID: "DEAAAAAAAAAAA3", At: t0,
		Kind: groups.KindDelivery, Loudness: groups.Loud, Mentions: []string{}, Actor: system,
		Delivery: &groups.DeliveryView{Event: "publication", Destination: groups.Ref{PublicID: "DSAAAAAAAAAAAA",
			Name: "ops"}}})
	raw, _ = json.Marshal(publication)
	if err != nil || strings.Contains(string(raw), `"mention"`) {
		t.Errorf("publication %s, %v", raw, err)
	}
}

// TestTimelinePageFieldsAPI is C-32.FR-19 at the API: an escalation entry gives the Team of a page_team step's paged,
// the word for everyone in the chat and the importance of a Page of people, each null when the entry has none.
func TestTimelinePageFieldsAPI(t *testing.T) {
	system := groups.TimelineActor{Kind: "system", Transport: "system"}
	entry := func(e groups.TimelineEntry) string {
		t.Helper()
		e.PublicID, e.At, e.Kind, e.Event, e.Loudness, e.Mentions, e.Actor = "TEAAAAAAAAAAP1", t0,
			groups.KindEscalation, string(groups.EventPaged), groups.Loud, []string{"paged"}, system
		v, err := timelineEntryOf(e)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(v)
		return string(raw)
	}
	team := entry(groups.TimelineEntry{Team: &groups.TeamRef{PublicID: "TM0000000000DE", Name: "devops",
		Slug: "devops"}})
	if !strings.Contains(team, `"team":{"deleted":false,"id":"TM0000000000DE","name":"devops","slug":"devops"}`) ||
		!strings.Contains(team, `"everyone":null`) || !strings.Contains(team, `"importance":null`) {
		t.Errorf("a page of a team %s", team)
	}
	here := entry(groups.TimelineEntry{Everyone: ptr("here")})
	if !strings.Contains(here, `"everyone":"here"`) || !strings.Contains(here, `"team":null`) {
		t.Errorf("a page of everyone %s", here)
	}
	people := entry(groups.TimelineEntry{Importance: ptr("important"),
		PagedUsers: []*groups.ActorRef{{Kind: "user", PublicID: "SR0000000000BB", Name: "Bob", Login: "bob"}}})
	if !strings.Contains(people, `"importance":"important"`) || !strings.Contains(people, `"team":null`) ||
		!strings.Contains(people, `"everyone":null`) {
		t.Errorf("a page of people %s", people)
	}
}

// TestAssigneeFilterAPI is C-32.FR-18 and C-09.FR-13 for the parameter assignee: listAlertGroups and
// getAlertGroupCounts pass it, me included, with the caller; a FieldError of the filter, as me from a Service account,
// answers 422 at /query/assignee.
func TestAssigneeFilterAPI(t *testing.T) {
	x, fg, _ := newAlertGroupsAPI(t)
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups?assignee=me", ""); a.status != http.StatusOK ||
		fg.lists[0].Assignee != groups.OwnerMe || fg.lists[0].Me.Kind != audit.ActorUser {
		t.Errorf("list = %d %+v", a.status, fg.lists)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-group-counts?assignee=SR0000000000JV", ""); a.status !=
		http.StatusOK || fg.counts[0].Assignee != "SR0000000000JV" {
		t.Errorf("counts = %d %+v", a.status, fg.counts)
	}
	fg.err = &groups.FieldError{Pointer: "/query/assignee", Code: groups.CodeUnsupported, Detail: "x"}
	for _, path := range []string{"/api/v1/alert-groups?assignee=me", "/api/v1/alert-group-counts?assignee=me"} {
		if a := x.as(t, serviceToken, http.MethodGet, path, ""); a.status != http.StatusUnprocessableEntity ||
			!strings.Contains(string(a.body), `"pointer":"/query/assignee"`) {
			t.Errorf("%s by a service account = %d %s", path, a.status, a.body)
		}
	}
}

// TestAssigneesAPI is C-32.FR-18 for the API forms: an Alert Group reads its Assignees with their User, the owning
// Team of the chain and the chain, null for none, and none as an empty list; assignees_changed reads the Assignees
// after it, an empty list once cleared, and no other escalation entry carries them.
func TestAssigneesAPI(t *testing.T) {
	devops := &groups.TeamRef{PublicID: "TM0000000000DV", Name: "DevOps", Slug: "devops"}
	list := []groups.Assignee{{User: groups.ActorRef{Kind: "user", PublicID: "SRAAAAAAAAAAIV", Name: "Ivan",
		Login: "ivan"}, Team: devops, Chain: &groups.ChainRef{PublicID: "ECAAAAAAAAAADV", Name: "devops",
		OwningTeam: devops}, Since: t0}, {User: groups.ActorRef{Kind: "user", PublicID: "SRAAAAAAAAAAPE",
		Name: "Petr"}, Since: t0}}
	raw, _ := json.Marshal(alertGroupOf(groups.View{Assignees: list}, groups.Caller{}, nil).Assignees)
	want := `[{"chain":{"id":"ECAAAAAAAAAADV","name":"devops","owning_team":{"deleted":false,"id":"TM0000000000DV",` +
		`"name":"DevOps","slug":"devops"}},"since":"` + t0.Format(time.RFC3339) + `","team":{"deleted":false,` +
		`"id":"TM0000000000DV","name":"DevOps","slug":"devops"},"user":{"deactivated":false,"id":"SRAAAAAAAAAAIV",` +
		`"login":"ivan","name":"Ivan"}},{"chain":null,"since":"` + t0.Format(time.RFC3339) + `","team":null,` +
		`"user":{"deactivated":false,"id":"SRAAAAAAAAAAPE","name":"Petr"}}]`
	if string(raw) != want {
		t.Errorf("assignees %s\nwant %s", raw, want)
	}
	if raw, _ := json.Marshal(alertGroupOf(groups.View{}, groups.Caller{}, nil).Assignees); string(raw) != "[]" {
		t.Errorf("none %s", raw)
	}
	system := groups.TimelineActor{Kind: "system", Transport: "system"}
	for _, c := range []struct {
		event     groups.Event
		assignees []groups.Assignee
		want      string
	}{
		{groups.EventAssigneesChanged, list[1:], `"assignees":[{"chain":null`},
		{groups.EventAssigneesChanged, nil, `"assignees":[]`},
		{groups.EventPaged, nil, ""},
	} {
		v, err := timelineEntryOf(groups.TimelineEntry{PublicID: "TEAAAAAAAAAAA6", At: t0, Kind: groups.KindEscalation,
			Event: string(c.event), Loudness: groups.Quiet, Mentions: []string{}, Actor: system,
			Assignees: c.assignees})
		raw, _ := json.Marshal(v)
		if err != nil || (c.want != "" && !strings.Contains(string(raw), c.want)) ||
			(c.want == "" && strings.Contains(string(raw), `"assignees"`)) {
			t.Errorf("%s: %s, %v", c.event, raw, err)
		}
	}
}

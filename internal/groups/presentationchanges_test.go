// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/routing"
)

func TestPresentationFieldChanges(t *testing.T) {
	row := presentationInputs()
	p, err := presentationOf(row, false)
	if err != nil {
		t.Fatal(err)
	}
	a, b := routing.Route{}, routing.Route{OwnMessageLabels: true, MessageLabels: []string{}, GroupKey: row.GroupKey}
	a.Policy.Templates.RootMessage = &p.Root
	b.Policy.Language = "en"
	b.Policy.SnoozeDurationsSeconds = []int64{900}
	line := "pod"
	b.Policy.Templates.Line = &line
	changes, err := messageprofiles.ResolveLegacyEdits(p.Channels, []messageprofiles.LegacyChange{
		{Field: "/message_layout/alerts_listed", Value: 3},
		{Field: "/message_labels", Value: []string{}},
	}, messageprofiles.Legacy{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	edit := routeEdit(a, b, changes)
	if err := edit.apply(&p, row.GroupKey); err != nil {
		t.Fatal(err)
	}
	if !edit.fields["/policy/templates/root_message"].Reset || !p.OwnLabels || p.Labels == nil || len(p.Labels) != 0 || !p.OwnLayout ||
		p.Language != "en" || p.Root != "" || p.Line != line || !slices.Equal(p.SnoozeDurations, []int64{900}) || p.AckTimeout != "notice" || len(edit.fields) != 6 {
		t.Fatalf("%+v %+v", p, edit)
	}
	for name, c := range p.Channels {
		if c.Thread["limit"] != 3 || p.Layouts[name].AlertsListed != 3 {
			t.Fatalf("%s %+v", name, c)
		}
	}
	o := organization.Organization{SeverityLabel: "level", TeamLabel: "unit", TimeZone: "Europe/Paris", WorkdayStart: "09:00", WeekStart: "sunday", InstanceLabels: []string{"host"}}
	org := organizationEdit(organization.Organization{}, o)
	if err := org.apply(&p, row.GroupKey); err != nil {
		t.Fatal(err)
	}
	if len(org.fields) != 6 || p.SeverityLabel != "level" || p.TeamLabel != "unit" || p.TimeZone != o.TimeZone || p.WorkdayStart != o.WorkdayStart ||
		p.WeekStart != o.WeekStart || !slices.Equal(p.InstanceLabels, o.InstanceLabels) || len(p.Labels) != 0 || p.Layouts["slack"].AlertsListed != 3 || p.Styles.Firing.Emoji != "🔥" {
		t.Fatalf("%+v", p)
	}
	p.OwnLabels = false
	if err := org.apply(&p, row.GroupKey); err != nil || !slices.Equal(p.Labels, routing.MessageLabels(nil, row.GroupKey, o.SeverityLabel, o.TeamLabel)) {
		t.Fatalf("%+v %v", p, err)
	}
	if len(routeEdit(b, b, nil).fields) != 0 || len(organizationEdit(o, o).fields) != 0 {
		t.Fatal("unchanged inputs became edits")
	}
	if ok, err := newHarness(t).svc.SaveRoutePresentation(t.Context(), nil, b, b, nil); err != nil || !ok {
		t.Fatalf("no-op %t %v", ok, err)
	}
	for _, bad := range []string{"{", "{}"} {
		if _, err := decodePresentation([]byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

type changeQueries struct {
	presentationDB
	recipients []dbgen.PresentationRecipientsRow
	keys       []dbgen.RememberDisplayGroupKeyParams
	savedEdits []dbgen.SavePresentationChangeParams
	wakes      []dbgen.WakePresentationRouteParams
	limit      int32
	pending    []dbgen.PendingPresentationChangesRow
	applied    []dbgen.FinishPresentationChangeParams
}

func (q *changeQueries) LockPresentationWork(context.Context, int64) (int64, error) {
	return orgID, q.failure("lock")
}
func (q *changeQueries) PresentationRecipients(_ context.Context, p dbgen.PresentationRecipientsParams) ([]dbgen.PresentationRecipientsRow, error) {
	if p.OrgID != orgID || p.RouteID != 0 {
		return nil, errors.New("wrong scope")
	}
	return q.recipients, q.failure("list")
}
func (q *changeQueries) RememberDisplayGroupKey(_ context.Context, p dbgen.RememberDisplayGroupKeyParams) (int64, error) {
	if q.fail == "stale" {
		return 0, nil
	}
	q.keys = append(q.keys, p)
	return 1, q.failure("remember")
}
func (q *changeQueries) SavePresentationChange(_ context.Context, p dbgen.SavePresentationChangeParams) (int64, error) {
	if q.fail == "stale" {
		return 0, nil
	}
	q.savedEdits = append(q.savedEdits, p)
	return 1, q.failure("save")
}
func (q *changeQueries) WakePresentationRoute(_ context.Context, p dbgen.WakePresentationRouteParams) error {
	q.wakes = append(q.wakes, p)
	return q.failure("wake")
}
func (q *changeQueries) NotifyPresentationWork(context.Context) error { return q.failure("notify") }
func (q *changeQueries) PendingPresentationChanges(_ context.Context, p dbgen.PendingPresentationChangesParams) ([]dbgen.PendingPresentationChangesRow, error) {
	if p.OrgID != orgID || p.RouteID != 2 || p.Lim != q.limit {
		return nil, errors.New("wrong claim")
	}
	return q.pending, q.failure("pending")
}
func (q *changeQueries) FinishPresentationChange(_ context.Context, p dbgen.FinishPresentationChangeParams) (int64, error) {
	if q.fail == "stale" {
		return 0, nil
	}
	q.applied = append(q.applied, p)
	return 1, q.failure("finish")
}

func TestPresentationRecipients(t *testing.T) {
	h := newHarness(t)
	ctx, s := t.Context(), h.svc
	doc, err := presentationOf(presentationInputs(), false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	q := &changeQueries{recipients: []dbgen.PresentationRecipientsRow{
		{ID: 4, RouteID: 2, Document: raw, Revision: 7},
		{ID: 5, RouteID: 2, Document: raw},
		{ID: 6, RouteID: 3, Document: raw, Revision: 1},
	}}
	edit := organizationEdit(organization.Organization{}, organization.Organization{TimeZone: "Asia/Tokyo"})
	q.backfill = true
	capture := func() (bool, error) { return s.captureEdit(ctx, q, 0, KindRouteMessageSettings, edit) }
	if got, err := capture(); err != nil || got || len(q.wakes) > 0 {
		t.Fatalf("legacy %v %v", got, err)
	}
	q.backfill = false
	for _, fail := range []string{"start", "lock", "list", "save", "stale", "wake", "notify"} {
		q.fail = fail
		if got, err := capture(); err == nil || got {
			t.Fatalf("failure %s: %t %v", fail, got, err)
		}
	}
	q.fail, q.wakes, q.savedEdits = "", nil, nil
	if got, err := capture(); err != nil || !got || len(q.wakes) != 2 || len(q.savedEdits) != 3 {
		t.Fatalf("capture %t %v %+v", got, err, q.wakes)
	}
	for i, v := range q.savedEdits {
		row := q.recipients[i]
		var fields map[string]presentationField
		p, err := decodePresentation(v.Document)
		if err != nil || p.TimeZone != "Asia/Tokyo" || p.Language != doc.Language || v.OrgID != orgID || v.AlertGroupID != row.ID || v.Revision != row.Revision+1 ||
			v.WorkRouteID != row.RouteID || json.Unmarshal(v.Fields, &fields) != nil || fields["/time_zone"].Revision != v.Revision || len(fields) != 1 {
			t.Fatalf("group %d: %s %v", row.ID, v.Fields, err)
		}
	}
	q.recipients[0].Legacy = true
	q.savedEdits, q.wakes = nil, nil
	if got, err := capture(); err != nil || !got || len(q.savedEdits) != 3 || len(q.wakes) != 2 || q.savedEdits[0].AlertGroupID != 4 {
		t.Fatalf("legacy recipients %v %v: %+v", got, err, q.savedEdits)
	}
	q.recipients[1].Document = nil
	if got, err := capture(); err == nil || got {
		t.Fatal("accepted missing channel data")
	}
}

func TestPresentationProgress(t *testing.T) {
	h := newHarness(t)
	h.svc.d.rerender = nil
	lease := db.Lease{Owner: "r", Duration: UpdateLease, Clocks: clock.Clocks{Real: h.clock, Business: h.clock}}
	q := &changeQueries{limit: 1, pending: []dbgen.PendingPresentationChangesRow{{AlertGroupID: 4, DesiredRevision: 8}}}
	row := dbgen.LockOpenGroupUpdateRow{ID: 1, AfterAlertGroupID: 7, PresentationWork: true}
	row.RouteID.Int64 = 2
	h.db.updates = []*fakeUpdate{{id: 1}}
	run := func() (batchOutcome, error) {
		return h.svc.presentationBatch(t.Context(), h.db, q, lease, row, 1, new(committed))
	}
	for _, fail := range []string{"pending", "stale", "finish"} {
		q.fail = fail
		if _, err := run(); err == nil {
			t.Fatalf("failure %s", fail)
		}
	}
	q.fail, q.applied = "", nil
	if out, err := run(); err != nil || out.done || len(q.applied) != 1 || q.applied[0].Revision != 8 || q.applied[0].AlertGroupID != 4 || h.db.updates[0].after != 4 {
		t.Fatalf("progress %+v %v %+v", out, err, q.applied)
	}
	q.pending = nil
	if out, err := run(); err != nil || !out.done || len(q.applied) != 1 || len(h.db.updates) != 0 {
		t.Fatalf("repeat %+v %v", out, err)
	}
}

func TestPinnedCompatibilityLayout(t *testing.T) {
	row := presentationInputs()
	row.MessageLabels = []string{"cluster"}
	row.MessageOverrides = []byte(`{"route_override":{"changes":[{"id":"MB0000000000AE","settings":{"labels":["cluster"]}}]},"route_channels":{"telegram":{"changes":[{"id":"MB0000000000AD","settings":{"fields":["started_at"]}},{"id":"MB0000000000AF","settings":{"limit":8}}]}}}`)
	got, err := presentationOf(row, false)
	if err != nil {
		t.Fatal(err)
	}
	for ch, layout := range got.Layouts {
		want := routing.DefaultMessageLayout()
		if ch == "telegram" {
			want.Fields = []routing.LayoutField{{Field: routing.FieldStarted}}
			want.AlertsListed = 8
		}
		if !layout.Equal(want) {
			t.Fatalf("%s layout after selecting only labels: %+v", ch, layout)
		}
	}
}

func TestPresentationLabelResetAndKey(t *testing.T) {
	row := presentationInputs()
	row.GroupKey = []string{"alertname", "system"}
	row.MessageOverrides = []byte(`{"route_channels":{"mattermost":{"changes":[{"id":"MB0000000000AE","settings":{"labels":["region"]}}]}}}`)
	parent, err := presentationOf(row, false)
	if err != nil {
		t.Fatal(err)
	}
	row.MessageOverrides, row.MessageLabels = nil, []string{"zone"}
	p, err := presentationOf(row, false)
	if err != nil {
		t.Fatal(err)
	}
	before := routing.Route{OwnMessageLabels: true, GroupKey: row.GroupKey, MessageLabels: row.MessageLabels}
	next := routing.Route{GroupKey: row.GroupKey, MessageLabels: parent.Labels}
	changes, err := messageprofiles.ResolveLegacyEdits(parent.Channels, []messageprofiles.LegacyChange{{Field: "/message_labels", Reset: true}}, messageprofiles.Legacy{Labels: parent.Labels}, nil)
	if err != nil {
		t.Fatal(err)
	}
	reset := routeEdit(before, next, changes)
	if err := reset.apply(&p, row.GroupKey); err != nil || p.OwnLabels {
		t.Fatalf("reset: %v %+v", err, p)
	}
	check := func(want []string) {
		t.Helper()
		if !slices.Equal(p.Labels, want) {
			t.Fatalf("fallback %v, want %v", p.Labels, want)
		}
		for ch, c := range p.Channels {
			expected := want
			if ch == "mattermost" {
				expected = []string{"region"}
			}
			if got := c.LegacyLabels(p.Labels); !slices.Equal(got, expected) {
				t.Fatalf("%s labels %v, want %v", ch, got, expected)
			}
		}
	}
	check([]string{"system", "team", "namespace"})
	changed := next
	changed.GroupKey = []string{"alertname", "cluster"}
	changed.MessageLabels = []string{"cluster", "team", "namespace"}
	keyEdit := routeEdit(next, changed, nil)
	if err := keyEdit.apply(&p, row.GroupKey); err != nil || len(keyEdit.fields) != 1 {
		t.Fatalf("key: %v %+v", err, keyEdit)
	}
	check(changed.MessageLabels)
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	org := organizationEdit(organization.Organization{TeamLabel: "team"}, organization.Organization{TeamLabel: "owner"})
	if err := org.apply(&p, row.GroupKey); err != nil {
		t.Fatal(err)
	}
	check([]string{"cluster", "owner", "namespace"})
	if !slices.Equal(row.GroupKey, []string{"alertname", "system"}) {
		t.Fatal("changed grouping labels")
	}
	changed.OwnMessageLabels = true
	if got := routeEdit(before, changed, nil); len(got.fields) != 0 {
		t.Fatal("explicit selection changed with key")
	}
	if ok, err := newHarness(t).svc.SaveRoutePresentation(t.Context(), nil, next, routing.Route{GroupKey: next.GroupKey, Name: "renamed"}, nil); err != nil || ok {
		t.Fatalf("a rename alone needs its ordinary walk: %v %v", ok, err)
	}
}

func TestPresentationTeamLabelCoalesced(t *testing.T) {
	e := newEvaluation(t)
	_, other := e.fire(t, 2, map[string]string{"alertname": "Reopened", "cluster": "b", "team": "search"})
	_, g := e.fire(t, 2, map[string]string{"alertname": "Probe", "cluster": "a", "team": "search"})
	var r renders
	r.install(t, e.svc)
	row := dbgen.LockOpenGroupUpdateRow{ID: 1, Kind: KindRouteMessageLabels, PresentationWork: true}
	row.RouteID.Int64 = 2
	e.db.updates = []*fakeUpdate{{id: 1}}
	independent := dbgen.PendingPresentationChangesRow{AlertGroupID: other.ID, DesiredRevision: 1}
	work := &changeQueries{limit: 3, pending: []dbgen.PendingPresentationChangesRow{independent, {AlertGroupID: g.ID, DesiredRevision: 3, EvaluateTeams: true}}}
	run := func() (batchOutcome, error) {
		return e.svc.presentationBatch(t.Context(), e.db, work, e.worker.Lease, row, 3, new(committed))
	}
	out, err := run()
	if err != nil || out.done || out.changed != 1 || len(work.applied) != 1 || work.applied[0].AlertGroupID != g.ID || !slices.Equal(r.got, []string{fmt.Sprintf("%d:", g.ID), fmt.Sprintf("%d:team_joined/quiet", g.ID)}) {
		t.Fatalf("coalesced team evaluation %+v %v %v", out, r.got, err)
	}
	work.pending = []dbgen.PendingPresentationChangesRow{independent}
	r.got = nil
	if out, err = run(); err != nil || !out.done || len(work.applied) != 2 || work.applied[1].AlertGroupID != other.ID || !slices.Equal(r.got, []string{fmt.Sprintf("%d:", other.ID)}) {
		t.Fatalf("independent revision %+v %v %v", out, r.got, err)
	}
}

func TestPresentationKeyWithoutVisibleChange(t *testing.T) {
	h := newHarness(t)
	in := presentationInputs()
	in.GroupKey = []string{"alertname", "system", "team"}
	p, err := presentationOf(in, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	before := routing.Route{GroupKey: in.GroupKey, MessageLabels: p.Labels}
	next := before
	next.GroupKey = []string{"alertname", "system", "team", "severity"}
	q := &changeQueries{recipients: []dbgen.PresentationRecipientsRow{
		{ID: 1, RouteID: 2, Document: raw},
		{ID: 2, RouteID: 2, Document: raw, Revision: 7},
	}}
	save := func() (bool, error) {
		return h.svc.captureEdit(t.Context(), q, 0, KindRouteMessageLabels, routeEdit(before, next, nil))
	}
	for _, fail := range []string{"remember", "stale"} {
		q.fail = fail
		if ok, err := save(); ok || err == nil {
			t.Fatalf("key failure %s: %t %v", fail, ok, err)
		}
	}
	q.fail, q.keys = "", nil
	if ok, err := save(); err != nil || !ok || len(q.keys) != 2 || len(q.wakes)+len(q.savedEdits) != 0 {
		t.Fatalf("key triggered work: %v %v %+v", ok, err, q)
	}
	for i, k := range q.keys {
		got, err := decodePresentation(k.Document)
		if err != nil || k.Revision != q.recipients[i].Revision || !slices.Equal(got.DisplayGroupKey, next.GroupKey) || !slices.Equal(got.Labels, p.Labels) {
			t.Fatalf("key %+v %v", got, err)
		}
		org := organizationEdit(organization.Organization{SeverityLabel: "severity"}, organization.Organization{SeverityLabel: "priority"})
		if err := org.apply(got, in.GroupKey); err != nil || !slices.Equal(got.Labels, []string{"system", "team", "severity", "namespace"}) {
			t.Fatalf("later recalculation: %+v %v", got, err)
		}
	}
	// The second recipient missed a Team label change while closed. The
	// current Route projects owner but only the first recipient uses it.
	p.TeamLabel = "owner"
	p.Labels = routing.MessageLabels(nil, p.DisplayGroupKey, p.SeverityLabel, p.TeamLabel)
	raw, err = json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	q.recipients[0].Document = raw
	q.keys = nil
	next.GroupKey = []string{"alertname", "cluster"}
	next.MessageLabels = []string{"cluster", "owner", "namespace"}
	if ok, err := save(); err != nil || !ok || len(q.savedEdits) != 2 || len(q.wakes) != 1 {
		t.Fatalf("changed key: %t %v", ok, err)
	}
	for i, v := range q.savedEdits {
		got, err := decodePresentation(v.Document)
		if err != nil || !slices.Equal(got.Labels, []string{"cluster", []string{"owner", "team"}[i], "namespace"}) {
			t.Fatalf("wrong recipient: %v %v", got, err)
		}
	}
}

func TestSnoozeButtonChanges(t *testing.T) {
	p := Presentation{SnoozeDurations: []int64{300, 900}, TimeZone: "UTC", WeekStart: "monday", WorkdayStart: "09:00"}
	reviseSnoozeButtons(&p, p, 1)
	if p.SnoozeButtonRevisions != nil {
		t.Fatal("unchanged actions acquired a revision")
	}
	change := func(seconds []int64, zone, week string, revision int64, first, second, tomorrow, nextWeek uint64) {
		t.Helper()
		old := p
		p.SnoozeDurations, p.TimeZone, p.WeekStart = seconds, zone, week
		reviseSnoozeButtons(&p, old, revision)
		m := p.SnoozeButtonRevisions
		if m[0] != first || m[1] != second || m[buttons.ArgumentTomorrow] != tomorrow || m[buttons.ArgumentWeekStart] != nextWeek {
			t.Fatalf("revision %d, got %v", revision, m)
		}
	}
	change([]int64{3600, 900}, "UTC", "monday", 2, 2, 0, 0, 0)
	change([]int64{3600}, "UTC", "sunday", 3, 2, 0, 0, 3)
	change([]int64{3600, 900}, "Asia/Tokyo", "sunday", 4, 2, 4, 4, 4)
	change(nil, "UTC", "sunday", 5, 2, 4, 4, 4)
	change([]int64{300}, "UTC", "sunday", 6, 6, 4, 6, 6)
}

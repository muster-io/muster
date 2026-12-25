// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package routing

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/routing/dbgen"
	"github.com/muster-io/muster/internal/templates"
)

const (
	profileID = "MP0000000000AA"
	infoID    = "MB0000000000AD"
	labelID   = "MB0000000000AE"
	alertID   = "MB0000000000AF"
)

func profileRow(t *testing.T) dbgen.GetRouteRow {
	t.Helper()
	var doc messageprofiles.Document
	for i, kind := range []string{"heading", "summary", "description", "information", "labels", "alerts", "links"} {
		b := messageprofiles.Block{ID: "MB0000000000A" + string(rune('A'+i)), Kind: kind, Settings: map[string]any{}}
		switch kind {
		case "information":
			b.Settings["fields"] = []string{"started_at"}
		case "alerts":
			b.Settings["limit"] = 5
		}
		doc.Blocks = append(doc.Blocks, b)
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return dbgen.GetRouteRow{ID: 1, PublicID: "RT0000000000AA", GroupKey: []string{"alertname", "cluster"}, TeamLabel: "team",
		ProfileKey: text(new("compact")), ProfilePublicID: text(new(profileID)), ProfileDocument: data}
}

type profileTransaction struct {
	Queries
	dbgen.DBTX
	source dbgen.GetRouteRow
	team   pgtype.Int8
	err    error
}

func (f *profileTransaction) DB() dbgen.DBTX { return f }
func (f *profileTransaction) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	if !strings.Contains(sql, "RouteProfile") || args[0] != int64(orgID) {
		panic("unscoped profile selection")
	}
	return f
}
func (f *profileTransaction) Scan(dest ...any) error {
	if f.err != nil {
		return f.err
	}
	*dest[0].(*int64) = 11
	*dest[1].(*string) = f.source.ProfilePublicID.String
	*dest[2].(*pgtype.Text) = f.source.ProfileKey
	*dest[3].(*[]byte) = f.source.ProfileDocument
	*dest[4].(*pgtype.Int8) = f.team
	return nil
}

func TestRouteProfileProjectionAndResets(t *testing.T) {
	s, _, clock := newService(t)
	s.SetMessageProfiles(messageprofiles.New(orgID, nil).WithWrites(nil, clock, templates.New(clock, clock)))
	row := profileRow(t)
	q := &profileTransaction{source: row}
	stored := routeOf(row)
	if err := s.readPresentation(&stored, row); err != nil {
		t.Fatal(err)
	}
	if !stored.CompatibilityView().MessageLayout.Equal(DefaultMessageLayout()) {
		t.Fatal("changed the old default")
	}
	old := DefaultMessageLayout()
	old.Fields = []LayoutField{{Field: FieldStarted}, {Field: FieldLabel, Label: "app-name"}}
	old.AlertsListed, old.ShowSummary = 3, false
	old.Order = []string{"alerts", "labels", "fields", "text"}
	saved := stored
	saved.OwnMessageLayout, saved.OwnMessageLabels = true, true
	saved.MessageLayout, saved.MessageLabels = old, []string{}
	if err := s.savePresentation(t.Context(), q, stored, &saved, Input{MessageLayout: &old, MessageLabels: []string{}}); err != nil {
		t.Fatal(err)
	}
	view := saved.CompatibilityView()
	if !view.MessageLayout.Equal(old) || view.MessageLabels == nil || len(view.MessageLabels) != 0 || len(saved.MessageProfile.Legacy) != 9 {
		t.Fatalf("old projection: %+v", view)
	}
	in := Input{MessageLayout: &view.MessageLayout, MessageLabels: view.MessageLabels}
	in.keepProjection(saved)
	if in.MessageLayout != nil || in.MessageLabels != nil {
		t.Fatal("did not recognize read-back")
	}
	next := saved
	if err := s.savePresentation(t.Context(), q, saved, &next, in); err != nil || len(audit.Diff(viewOf(saved), viewOf(next))) != 0 {
		t.Fatalf("not a no-op: %v", err)
	}
	next.OwnMessageLayout = false
	next.MessageLayout = DefaultMessageLayout()
	if err := s.savePresentation(t.Context(), q, saved, &next, Input{OwnMessageLayout: new(false)}); err != nil {
		t.Fatal(err)
	}
	reset, err := next.LegacyEdits()
	if err != nil || len(reset) != 4 {
		t.Fatalf("reset: %+v %v", reset, err)
	}
	for ch, edits := range reset {
		if layout := old.WithLegacy(edits); !layout.Equal(DefaultMessageLayout()) {
			t.Fatalf("%s C-38 reset differs from GET: %+v", ch, layout)
		}
	}
	if len(next.MessageProfile.Legacy) != 1 || next.CompatibilityView().MessageLabels == nil || !next.CompatibilityView().MessageLayout.Equal(DefaultMessageLayout()) {
		t.Fatalf("reset lost explicit labels: %+v", next)
	}
	if _, _, err := profileSelection(next, &MessageProfileInput{ProfileID: new(profileID)}); !errors.Is(err, organization.ErrProfileImpactRequired) {
		t.Fatalf("destructive switch: %v", err)
	}
	row.MessageLabels = []string{}
	row.MessageLayout, _ = storedLayout(&old)
	previous := routeOf(row)
	if err := s.readPresentation(&previous, row); err != nil || !previous.CompatibilityView().MessageLayout.Equal(old) || len(previous.MessageProfile.Legacy) != 9 {
		t.Fatalf("previous replica: %+v %v", previous, err)
	}
	s.SetMessageProfiles(nil)
	row.MessageOverrides = saved.presentation.raw
	previous = routeOf(row)
	if err := s.readPresentation(&previous, row); err != nil || previous.MessageProfile != nil || !slices.Equal(previous.presentation.raw, row.MessageOverrides) {
		t.Fatalf("production path: %v", err)
	}
}

func TestRouteProfileSelectionAndOwner(t *testing.T) {
	s, _, clock := newService(t)
	s.SetMessageProfiles(messageprofiles.New(orgID, nil).WithWrites(nil, clock, templates.New(clock, clock)))
	q := &profileTransaction{source: profileRow(t), team: pgtype.Int8{Int64: 9, Valid: true}}
	in := Input{MessageProfile: &MessageProfileInput{ProfileID: new(strings.ToLower(profileID)), Route: &messageprofiles.Override{Changes: []messageprofiles.Change{{ID: labelID, Settings: map[string]any{"labels": []string{"service"}}}, {ID: infoID, Settings: map[string]any{"fields": []string{"started_at", "duration", "label:zone"}}}}}, Channels: map[string]messageprofiles.Override{"slack": {Thread: map[string]any{"limit": 2}}}}}
	next := Route{ID: 1, MessageLayout: DefaultMessageLayout()}
	save := func(before Route) error { return s.savePresentation(t.Context(), q, before, &next, in) }
	if err := save(Route{}); err == nil {
		t.Fatal("wrong Team")
	}
	next.OwningTeam = &TeamRef{ID: 9}
	if err := save(Route{}); err != nil {
		t.Fatal(err)
	}
	if next.MessageProfile.ProfileID != profileID || next.presentation.id.Int64 != 11 || next.MessageProfile.Channels["slack"].Thread["limit"] != float64(2) {
		t.Fatalf("choice: %+v", next)
	}
	projected := next.CompatibilityView()
	if !slices.Equal(projected.MessageLabels, []string{"service"}) || !slices.Equal(projected.MessageLayout.Fields, []LayoutField{{Field: FieldStarted}, {Field: FieldLabel, Label: "zone"}}) {
		t.Fatalf("projection: %+v", projected)
	}
	before := next
	next.OwningTeam = nil
	in = Input{}
	if err := save(before); !errors.Is(err, organization.ErrProfileImpactRequired) {
		t.Fatalf("left Team: %v", err)
	}
	clean := before
	clean.MessageProfile = &MessageProfile{ProfileID: profileID}
	clean.presentation.raw = nil
	in = Input{MessageProfile: &MessageProfileInput{ProfileID: new("")}}
	if err := save(clean); !errors.Is(err, organization.ErrProfileImpactRequired) {
		t.Fatalf("replacement bypassed confirmation: %v", err)
	}
	in = Input{}
	q.err = pgx.ErrNoRows
	if err := save(before); err == nil || !strings.HasPrefix(err.Error(), "/message_profile/profile_id") {
		t.Fatalf("unknown: %v", err)
	}
	q.err = nil
	q.team = pgtype.Int8{}
	in.MessageProfile = &MessageProfileInput{Route: &messageprofiles.Override{Changes: []messageprofiles.Change{{ID: alertID, Settings: map[string]any{"limit": 22}}}}}
	if err := save(before); err == nil || !strings.HasPrefix(err.Error(), "/message_profile/route_override/changes/0/settings/limit") {
		t.Fatalf("wrong path: %v", err)
	}
}

func TestRouteProfileInheritsAfterParentRemovesSettings(t *testing.T) {
	s, _, clock := newService(t)
	s.SetMessageProfiles(messageprofiles.New(orgID, nil).WithWrites(nil, clock, templates.New(clock, clock)))
	row := profileRow(t)
	row.ProfileKey = pgtype.Text{}
	var parent messageprofiles.Document
	if err := json.Unmarshal(row.ProfileDocument, &parent); err != nil {
		t.Fatal(err)
	}
	parent.Blocks[1].Settings = map[string]any{"enabled": false}
	parent.Blocks[5].Settings = map[string]any{"limit": 9}
	row.ProfileDocument, _ = json.Marshal(parent)
	q := &profileTransaction{source: row}
	before := routeOf(row)
	if err := s.readPresentation(&before, row); err != nil {
		t.Fatal(err)
	}
	requested := before.CompatibilityView()
	if requested.MessageLayout.ShowSummary || requested.MessageLayout.AlertsListed != 9 {
		t.Fatal("missing parent values")
	}
	requested.OwnMessageLayout = true
	requested.MessageLayout.AlertsListed = 3
	if err := s.savePresentation(t.Context(), q, before, &requested, Input{MessageLayout: &requested.MessageLayout}); err != nil {
		t.Fatal(err)
	}
	if len(requested.MessageProfile.Legacy) != 1 {
		t.Fatalf("copied the parent: %+v", requested.MessageProfile)
	}
	row.MessageLayout, _ = storedLayout(&requested.MessageLayout)
	row.MessageOverrides = requested.presentation.raw
	delete(parent.Blocks[1].Settings, "enabled")
	row.ProfileDocument, _ = json.Marshal(parent)
	q.source = row
	saved := routeOf(row)
	if err := s.readPresentation(&saved, row); err != nil {
		t.Fatal(err)
	}
	view := saved.CompatibilityView()
	if !view.MessageLayout.ShowSummary || view.MessageLayout.AlertsListed != 3 {
		t.Fatalf("stale projection: %+v", view.MessageLayout)
	}
	in := Input{MessageLayout: &view.MessageLayout}
	in.keepProjection(saved)
	if in.MessageLayout != nil {
		t.Fatal("read-back retained a stale value")
	}
	view.MessageLayout.ShowSummary = false
	in.MessageLayout = &view.MessageLayout
	in.keepProjection(saved)
	if in.MessageLayout == nil {
		t.Fatal("lost explicit false")
	}
	next := view
	if err := s.savePresentation(t.Context(), q, saved, &next, in); err != nil {
		t.Fatal(err)
	}
	if next.CompatibilityView().MessageLayout.ShowSummary || len(next.MessageProfile.Legacy) != 2 ||
		len(audit.Diff(viewOf(saved), viewOf(next))) == 0 {
		t.Fatalf("missing setting: %+v", next.MessageProfile)
	}
}

func TestRouteLegacyEditsAtCommit(t *testing.T) {
	svc, _, c := newService(t)
	svc.SetMessageProfiles(messageprofiles.New(orgID, nil).WithWrites(nil, c, templates.New(c, c)))
	row := profileRow(t)
	q := &profileTransaction{source: row}
	before := routeOf(row)
	if err := svc.readPresentation(&before, row); err != nil {
		t.Fatal(err)
	}
	saved := before
	saved.OwnMessageLayout = true
	saved.MessageLayout = DefaultMessageLayout()
	saved.MessageLayout.AlertsListed = 3
	if err := svc.savePresentation(t.Context(), q, before, &saved, Input{MessageLayout: &saved.MessageLayout}); err != nil {
		t.Fatal(err)
	}
	delta, err := saved.LegacyEdits()
	if err != nil || len(delta) != 4 || len(saved.MessageProfile.Legacy) != 8 {
		t.Fatalf("whole layout and delta: %+v %v", delta, err)
	}
	for ch, changes := range delta {
		if len(changes) != 1 || changes[0].Field != "/message_layout/alerts_listed" || changes[0].Value != 3 || changes[0].Reset {
			t.Fatalf("%s changed an unrequested field: %+v", ch, changes)
		}
	}
	// A copy now has a channel limit. Read the current parent while saving
	// a reset, before any worker is able to see a later parent.
	var doc messageprofiles.Document
	if err := json.Unmarshal(row.ProfileDocument, &doc); err != nil {
		t.Fatal(err)
	}
	doc.ProfileChannels = map[string]messageprofiles.Override{"telegram": {Changes: []messageprofiles.Change{{ID: alertID, Settings: map[string]any{"limit": 7}}}}}
	q.source.ProfileKey = pgtype.Text{}
	q.source.ProfileDocument, _ = json.Marshal(doc)
	reset := saved
	reset.OwnMessageLayout = false
	reset.MessageLayout = DefaultMessageLayout()
	if err := svc.savePresentation(t.Context(), q, saved, &reset, Input{}); err != nil {
		t.Fatal(err)
	}
	delta, err = reset.LegacyEdits()
	if err != nil || len(delta) != 4 {
		t.Fatalf("reset: %+v %v", delta, err)
	}
	for ch, changes := range delta {
		v := messageprofiles.Legacy{}
		v.ApplyValues(changes)
		if ch == "telegram" && v.Limit != 7 || ch != "telegram" && v.Limit != 5 || slices.ContainsFunc(changes, func(c messageprofiles.LegacyChange) bool { return !c.Reset }) {
			t.Fatalf("reset for %s: %+v", ch, changes)
		}
	}
}

// CanShowProfileFields checks the original Information list before the
// compatibility view can skip unsupported fields or substitute a fallback.
func (l MessageLayout) CanShowProfileFields(names []string) bool {
	l.Fields = layoutFields(names)
	return len(l.Fields) == len(names) && l.Validate() == nil
}

func TestProfileInformationLayoutCompatibility(t *testing.T) {
	ten := []string{"severity", "route", "teams", "started_at", "firing_total", "label:pod", "label:node", "label:zone", "label:app-name", "label:k8s.app"}
	for _, tc := range []struct {
		names []string
		ok    bool
	}{
		{ten, true}, {append(ten, "label:cluster"), false}, {[]string{}, true},
		{[]string{"label:pod", "label:node", "label:pod"}, false},
		{[]string{"label:pod", "label:service name"}, false},
		{[]string{"label:pod", "duration"}, false}, {[]string{"resolved_at"}, false},
	} {
		fallback := DefaultMessageLayout()
		v := Route{MessageLayout: fallback}.legacy()
		v.Fields = tc.names
		layout := layoutFromLegacy(v, fallback)
		before := layout.clone()
		if layout.CanShowProfileFields(tc.names) != tc.ok || !before.Equal(layout) {
			t.Errorf("projection changed the decision or layout for %v: %+v", tc.names, layout)
		}
		if tc.ok && !slices.Equal(Route{MessageLayout: layout}.legacy().Fields, tc.names) {
			t.Errorf("lost fields %v in %+v", tc.names, layout)
		}
	}
}

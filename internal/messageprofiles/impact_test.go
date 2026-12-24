// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	auditdb "github.com/muster-io/muster/internal/audit/dbgen"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/keyring"
	keydb "github.com/muster-io/muster/internal/keyring/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/managedby"
	"github.com/muster-io/muster/internal/messageprofiles/dbgen"
	"github.com/muster-io/muster/internal/organization"
)

const (
	impactA     = "MP0000000000AA"
	impactB     = "MP0000000000BB"
	impactC     = "MP0000000000CC"
	impactTeam  = "TM0000000000AA"
	firstRoute  = "RT0000000000AA"
	secondRoute = "RT0000000000BB"
)

type impactKeys struct {
	keyring.Store
	row keydb.GetKeyringStateRow
}

func (c *impactKeys) GetKeyringState(context.Context) (keydb.GetKeyringStateRow, error) {
	if c.row.ActiveKeyID == "" {
		return c.row, pgx.ErrNoRows
	}
	return c.row, nil
}
func (c *impactKeys) CreateKeyringState(_ context.Context, p keydb.CreateKeyringStateParams) (int64, error) {
	c.row = keydb.GetKeyringStateRow{ActiveKeyID: p.ActiveKeyID, CanaryKeyID: p.ActiveKeyID, CanaryCiphertext: p.CanaryCiphertext}
	return 1, nil
}

func profileKeys(t *testing.T, held string) *keyring.Keyring {
	t.Helper()
	var keys [][]byte
	for _, v := range []byte(held) {
		keys = append(keys, bytes.Repeat([]byte{v}, keyring.KeySize))
	}
	k, err := keyring.New(keys, true)
	if err != nil {
		t.Fatal(err)
	}
	state, err := k.Establish(t.Context(), &impactKeys{}, t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Open(t.Context(), logging.New(io.Discard, logging.LevelInfo), state); err != nil {
		t.Fatal(err)
	}
	return k
}

type impactStore struct {
	*writeStore
	org          dbgen.ImpactOrganizationRow
	teams        []dbgen.ImpactTeamsRow
	choices      []dbgen.ImpactProfilesRow
	routes       []dbgen.ImpactRoutesRow
	rights       []string
	writes       []dbgen.ApplyRouteChoiceParams
	notes        []db.Hint
	profile      dbgen.ApplyProfileChangeParams
	def          dbgen.ApplyProfileDefaultParams
	deleted      int64
	missingRule  bool
	checkedRules []string
	beforeCommit func()
}

func (f *impactStore) InTx(_ context.Context, fn func(Queries) error) error {
	initial := *f
	audits := f.audits
	err := fn(f)
	if err == nil && f.beforeCommit != nil {
		f.beforeCommit()
	}
	if err == nil && f.broken == "commit" {
		err = errWrite
	}
	if err != nil {
		*f = initial
		f.audits = audits
		return err
	}
	return nil
}

func (f *impactStore) LockProfileRules(_ context.Context, p dbgen.LockProfileRulesParams) ([]string, error) {
	if p.OrgID != 7 || f.locked != 7 {
		return nil, errWrite
	}
	f.checkedRules = slices.Clone(p.Ids)
	if f.missingRule {
		return nil, nil
	}
	return f.checkedRules, nil
}

func (f *impactStore) ImpactPermissions(_ context.Context, p dbgen.ImpactPermissionsParams) ([]string, error) {
	if p.Now != t0 || p.OrgID != f.locked || p.ActorID == 0 || p.TokenID+p.SessionID == 0 {
		return nil, errWrite
	}
	return f.rights, nil
}
func (f *impactStore) ImpactOrganization(context.Context, int64) (dbgen.ImpactOrganizationRow, error) {
	return f.org, nil
}
func (f *impactStore) ImpactTeams(context.Context, int64) ([]dbgen.ImpactTeamsRow, error) {
	return f.teams, nil
}
func (f *impactStore) ImpactProfiles(context.Context, int64) ([]dbgen.ImpactProfilesRow, error) {
	return f.choices, nil
}
func (f *impactStore) ImpactRoutes(_ context.Context, a dbgen.ImpactRoutesParams) ([]dbgen.ImpactRoutesRow, error) {
	return slices.DeleteFunc(slices.Clone(f.routes), func(r dbgen.ImpactRoutesRow) bool {
		id := r.ProfileID.String
		if id == "" {
			id = a.Inherited
		}
		return !a.AllRoutes && r.PublicID != a.RouteID && a.ProfileID != id
	}), nil
}
func (f *impactStore) ApplyRouteChoice(_ context.Context, p dbgen.ApplyRouteChoiceParams) (int64, error) {
	if p.OrgID != 7 || p.Now != t0 {
		return 0, errWrite
	}
	f.writes = append(f.writes, p)
	if len(f.writes) == 2 && f.broken == "second" {
		return 0, errWrite
	}
	return 1, nil
}
func (f *impactStore) ApplyProfileChange(_ context.Context, p dbgen.ApplyProfileChangeParams) (int64, error) {
	f.profile = p
	return 1, nil
}
func (f *impactStore) ApplyProfileDefault(_ context.Context, p dbgen.ApplyProfileDefaultParams) (int64, error) {
	f.def = p
	if f.broken == "conflict" {
		return 0, nil
	}
	return 1, nil
}
func (f *impactStore) ReleaseDeletedRoutes(_ context.Context, p dbgen.ReleaseDeletedRoutesParams) error {
	if p.ProfileID == 0 {
		return errWrite
	}
	return nil
}
func (f *impactStore) RemoveProfile(_ context.Context, p dbgen.RemoveProfileParams) (int64, error) {
	f.deleted = p.ID
	return 1, nil
}
func (f *impactStore) Notify(_ context.Context, h db.Hint) error {
	f.notes = append(f.notes, h)
	return nil
}
func (f *impactStore) InsertAuditEntry(_ context.Context, p auditdb.InsertAuditEntryParams) error {
	if f.broken == "audit" && len(f.audits) > 0 {
		return errWrite
	}
	f.audits = append(f.audits, p)
	return nil
}

func mark(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }
func encoded(t *testing.T, x any) []byte {
	t.Helper()
	raw, err := json.Marshal(x)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func newImpact(t *testing.T) (*Service, *impactStore, ImpactRequest) {
	t.Helper()
	_, store := writer()
	f := &impactStore{writeStore: store, org: dbgen.ImpactOrganizationRow{PublicID: "RG0000000000AA", Version: 3, DefaultProfile: impactA, ManagedBy: mark("iac")},
		teams:  []dbgen.ImpactTeamsRow{{ID: 41, PublicID: impactTeam, Version: 1}},
		rights: []string{profileRead, profileWrite, routeRead, routeWrite, orgWrite},
		routes: []dbgen.ImpactRoutesRow{{PublicID: firstRoute, Version: 2}, {PublicID: secondRoute, Version: 3,
			MessageLabels: []string{}, ManagedBy: mark("route-tool")}, {PublicID: "RT0000000000CC", Version: 5, ProfileID: mark(impactB)}},
	}
	for i, id := range []string{impactA, impactB, impactC} {
		row := dbgen.GetProfileRow{PublicID: id, Name: id, Version: 4, ContentRevision: 2, FormatVersion: 1, Document: encoded(t, builtin(Compact)), ManagedBy: mark("editor")}
		if i == 1 {
			row.SystemKey = mark(Compact)
		}
		if i == 2 {
			row.TeamPublicID = mark(impactTeam)
		}
		f.profiles[id] = row
		f.choices = append(f.choices, dbgen.ImpactProfilesRow{ID: int64(i + 1), PublicID: id, Version: 4, ContentRevision: 2, SystemKey: row.SystemKey, TeamID: row.TeamPublicID})
	}
	s := profileWriter(7, f).WithImpact(profileKeys(t, "a"))
	return s, f, ImpactRequest{Requester: Requester{Actor: audit.User(5, "SR0000000000AA").Via(9, "api"), Transport: audit.TransportAPI},
		Permissions: slices.Clone(f.rights), Proposal: Proposal{Action: changeDefault, DefaultProfileID: impactB}}
}

func previewImpact(t *testing.T, s *Service, in ImpactRequest) (Impact, ImpactRequest) {
	t.Helper()
	p, err := s.ChangeProfile(t.Context(), in)
	if err != nil || !p.Complete || p.Applied || p.Confirmation == "" {
		t.Fatalf("incomplete preview or error: %v", err)
	}
	in.Apply, in.Confirmation = true, p.Confirmation
	return p, in
}

func commitImpact(t *testing.T, s *Service, in ImpactRequest) {
	t.Helper()
	p, err := s.ChangeProfile(t.Context(), in)
	if err != nil || !p.Complete || !p.Applied || p.Confirmation != "" {
		t.Fatalf("apply error: %v", err)
	}
}

func (f *impactStore) clean(t *testing.T) {
	t.Helper()
	if len(f.audits)+len(f.notes)+len(f.writes) != 0 || f.def.ProfileID != 0 || f.profile.PublicID != "" || f.deleted != 0 {
		t.Fatal("preview, no-op or refusal wrote configuration, audit or a live hint")
	}
}

func TestProfileImpactDefaultAndConfirmation(t *testing.T) {
	s, f, in := newImpact(t)
	p, apply := previewImpact(t, s, in)
	if len(p.Routes) != 3 || p.Routes[0].Effect != "follow" || p.Routes[0].After.Effective != impactB ||
		p.Routes[1].Effect != "pin" || *p.Routes[1].After.ProfileID != impactA || p.Routes[1].After.Labels == nil ||
		p.Routes[2].Effect != "unchanged" || p.ETag != `"3"` {
		t.Fatalf("incorrect effects: %+v", p.Routes)
	}
	f.clean(t)
	for _, change := range []func(*ImpactRequest){
		func(r *ImpactRequest) { r.Actor.ID++ }, func(r *ImpactRequest) { r.Actor.TokenID++ },
		func(r *ImpactRequest) { r.SessionID = 10 }, func(r *ImpactRequest) { r.Confirmation = "" },
		func(r *ImpactRequest) { r.Confirmation += "!" }, func(r *ImpactRequest) { r.Confirmation = "unknown.bad" },
		func(r *ImpactRequest) { r.Proposal.ManagedBy = managedby.Clear },
		func(r *ImpactRequest) { r.Proposal.ResetRouteIDs = []string{secondRoute} },
		func(r *ImpactRequest) { r.Proposal = Proposal{Action: deleteProfile, ProfileID: new(impactC)} },
	} {
		r := apply
		change(&r)
		if _, err := s.ChangeProfile(t.Context(), r); !errors.Is(err, organization.ErrProfileImpactRequired) {
			t.Fatalf("accepted different intent or actor: %v", err)
		}
		f.clean(t)
	}
	apply.Version = new(int64(1))
	if _, err := s.ChangeProfile(t.Context(), apply); !errors.Is(err, ErrVersionMismatch) {
		t.Fatal(err)
	}
	apply.Version = new(int64(3))
	f.rights = slices.Delete(slices.Clone(in.Permissions), 3, 4)
	if _, err := s.ChangeProfile(t.Context(), apply); !errors.Is(err, Denied(routeWrite)) {
		t.Fatal(err)
	}
	f.rights = in.Permissions
	f.clean(t)
	for _, failure := range []string{"second", "audit", "conflict"} {
		f.broken = failure
		f.routes[0].MessageLayout = []byte(`{"order":[]}`)
		_, both := previewImpact(t, s, in)
		if _, err := s.ChangeProfile(t.Context(), both); err == nil {
			t.Fatalf("committed after %s", failure)
		}
		f.clean(t)
	}
	f.routes[0].MessageLayout = nil
	f.broken = ""
	other := profileWriter(7, f).WithImpact(profileKeys(t, "b"))
	if _, err := other.ChangeProfile(t.Context(), apply); !errors.Is(err, organization.ErrProfileImpactRequired) {
		t.Fatal(err)
	}
	other.WithImpact(profileKeys(t, "ba"))
	commitImpact(t, other, apply)
	if len(f.writes) != 1 || f.writes[0].PublicID != secondRoute || f.writes[0].MessageProfileID.Int64 != 1 || f.writes[0].MessageLabels == nil ||
		f.writes[0].ManagedBy.String != "route-tool" || f.def.ProfileID != 2 || f.def.ManagedBy.String != "iac" || len(f.audits) != 2 || len(f.notes) != 2 {
		t.Fatalf("wrong writes: %v %v", f.writes, f.def)
	}
}

func TestProfileImpactResetAndNoOp(t *testing.T) {
	s, f, in := newImpact(t)
	f.routes[1].MessageOverrides = []byte(`{"route_channels":{"slack":{"changes":[{"id":"MB0000000000AB","settings":{"enabled":false}}]}}}`)
	for _, noop := range []Proposal{
		{Action: changeDefault, DefaultProfileID: impactA},
		{Action: assignRoute, RouteID: secondRoute, ProfileID: new("")},
		{Action: changeOwner, RouteID: secondRoute, Owner: new("")},
		{Action: transferProfile, ProfileID: new(impactA), Owner: new("")},
	} {
		req := in
		req.Proposal = noop
		_, apply := previewImpact(t, s, req)
		commitImpact(t, s, apply)
		f.clean(t)
	}
	in.Proposal.ResetRouteIDs = []string{secondRoute}
	in.Proposal.ManagedBy = managedby.Clear
	p, apply := previewImpact(t, s, in)
	e := p.Routes[1]
	if e.Effect != "reset" || len(e.LostBlockIDs) != 1 || !e.Before.customized() || e.After.customized() || e.After.ProfileID != nil || e.After.Effective != impactB {
		t.Fatalf("wrong reset %+v", e)
	}
	commitImpact(t, s, apply)
	if len(f.writes) != 1 || f.writes[0].MessageLabels != nil || f.writes[0].MessageOverrides != nil || f.def.ManagedBy.Valid {
		t.Fatal(f.writes)
	}
}

func TestProfileImpactTransferDeletionAndOwner(t *testing.T) {
	for _, action := range []string{transferProfile, deleteProfile} {
		s, f, in := newImpact(t)
		f.routes[1].TeamID = mark(impactTeam)
		f.routes[2].ProfileID = mark(impactA)
		in.Proposal = Proposal{Action: action, ProfileID: new(impactA)}
		if action == transferProfile {
			in.Proposal.Owner = new(impactTeam)
		}
		incomplete, err := s.ChangeProfile(t.Context(), in)
		if err != nil || incomplete.Complete || !incomplete.DefaultRequired || incomplete.Confirmation != "" || incomplete.Routes[2].Effect != "needs_replacement" {
			t.Fatalf("incomplete transfer: %v, %v", incomplete.Routes, err)
		}
		in.Proposal.DefaultProfileID = impactB
		in.Proposal.Replacements = []Replacement{{RouteID: f.routes[2].PublicID}}
		if action == deleteProfile {
			in.Proposal.ResetRouteIDs = []string{secondRoute}
		}
		p, apply := previewImpact(t, s, in)
		if p.Routes[2].After.ProfileID != nil || p.Routes[2].After.Effective != impactB || len(p.Teams) != 1 {
			t.Fatal(p.Routes)
		}
		for _, mutate := range []func(){
			func() { f.routes[2].Version++ }, func() { f.teams[0].Version++ }, func() { f.choices[1].ContentRevision++ },
			func() { f.routes[2].TeamID = mark(impactTeam) }, func() {
				f.routes = append(f.routes, dbgen.ImpactRoutesRow{PublicID: "RT0000000000DD", ProfileID: mark(impactA)})
			},
		} {
			rows, teams, profiles := slices.Clone(f.routes), slices.Clone(f.teams), slices.Clone(f.choices)
			mutate()
			if _, err := s.ChangeProfile(t.Context(), apply); !errors.Is(err, organization.ErrProfileImpactRequired) {
				t.Fatalf("stale: %v", err)
			}
			f.clean(t)
			f.routes, f.teams, f.choices = rows, teams, profiles
		}
		commitImpact(t, s, apply)
		if f.def.ProfileID != 2 || len(f.writes) != 2 {
			t.Fatal("incomplete reassignment")
		}
		if action == deleteProfile {
			if f.deleted != 1 || f.writes[0].MessageLabels != nil || f.audits[len(f.audits)-1].Action != "message_profile.deleted" {
				t.Fatal("incorrect deletion")
			}
		} else if f.profile.OwningTeamID.Int64 != 41 || f.writes[0].MessageProfileID.Int64 != 1 || f.writes[0].MessageLabels == nil {
			t.Fatal("customized Team inheritor did not pin the transferred profile")
		}
	}
	s, f, in := newImpact(t)
	f.routes[1].TeamID, f.routes[1].ProfileID = mark(impactTeam), mark(impactC)
	in.Proposal = Proposal{Action: changeOwner, RouteID: secondRoute, Owner: new(""), Replacements: []Replacement{{RouteID: secondRoute, ProfileID: impactA}}}
	p, apply := previewImpact(t, s, in)
	if len(p.Routes) != 1 || p.Routes[0].After.Owner != nil || p.Routes[0].After.customized() {
		t.Fatal(p.Routes)
	}
	commitImpact(t, s, apply)
	if f.writes[0].OwningTeamID.Valid || f.writes[0].MessageProfileID.Int64 != 1 || len(f.audits) != 1 {
		t.Fatal(f.writes)
	}
}

func TestProfileImpactBlockReferences(t *testing.T) {
	s, f, in := newImpact(t)
	doc := builtin(Compact)
	gone, keep, labels := doc.Blocks[5].ID, doc.Blocks[3].ID, doc.Blocks[4].ID
	settings := map[string]any{"enabled": false}
	doc.ProfileChannels = map[string]Override{"slack": {Changes: []Change{{ID: keep, Before: gone, Settings: settings}}}}
	row := f.profiles[impactA]
	row.Document = encoded(t, doc)
	f.profiles[impactA] = row
	common := Override{Order: []string{labels, gone, keep}, Changes: []Change{{ID: keep, After: gone, Settings: settings}, {ID: gone, Settings: settings}}}
	saved := orderState{Order: []string{keep, gone, labels}, Changes: []Change{{ID: labels, Before: gone, After: keep}, {ID: gone, After: keep}}}
	d := Differences{Route: common, Channels: map[string]Override{"telegram": {Changes: []Change{{ID: gone, Settings: settings}}}},
		Legacy: map[LegacyField]bool{orderField: true}, LegacyPositions: map[string]orderState{"": saved, "telegram": saved}}
	f.routes[0].MessageOverrides = encoded(t, d)
	f.routes[1].MessageOverrides = encoded(t, Differences{Legacy: maps.Clone(d.Legacy), LegacyPositions: maps.Clone(d.LegacyPositions)})
	in.Proposal = Proposal{Action: deleteBlock, ProfileID: new(impactA), BlockID: strings.ToLower(gone)}
	p, apply := previewImpact(t, s, in)
	if len(p.Routes) != 2 || p.Profiles[0].Before == nil || p.Profiles[0].After == nil || len(p.Profiles[0].Before.Blocks) != len(doc.Blocks) {
		t.Fatal("missing document or references")
	}
	for _, e := range p.Routes {
		if e.Effect != "remove_block" || !slices.Equal(e.LostBlockIDs, []string{gone}) ||
			!bytes.Contains(encoded(t, e.Before), []byte(gone)) || bytes.Contains(encoded(t, e.After), []byte(gone)) ||
			e.After.LegacyPositions[""].Changes[0].After != keep || !slices.Equal(e.After.LegacyPositions["telegram"].Order, []string{keep, labels}) {
			t.Fatal(e)
		}
	}
	if !slices.Equal(p.Routes[0].After.Route.Order, []string{labels, keep}) || p.Routes[0].After.Route.Changes[0].Settings["enabled"] != false ||
		!sameValue(p.Profiles[0].After.ProfileChannels["slack"].Changes[0].Settings, settings) {
		t.Fatal("unrelated settings changed")
	}
	f.clean(t)
	commitImpact(t, s, apply)
	if len(f.writes) != 2 || len(f.audits) != 3 || bytes.Contains(f.profile.Document, []byte(gone)) {
		t.Fatal("incomplete block deletion")
	}
}

func TestProfileImpactLegacyResetAfterDelete(t *testing.T) {
	s, f, in := newImpact(t)
	doc := builtin(Compact)
	row := f.profiles[impactA]
	row.Document = encoded(t, doc)
	f.profiles[impactA] = row
	label, info, alerts := doc.Blocks[4].ID, doc.Blocks[3].ID, doc.Blocks[6].ID
	original := Differences{Route: Override{Changes: []Change{{ID: info, After: alerts}}}}
	saved, err := ApplyLegacy(doc, original, original, []LegacyChange{{Field: orderField, Value: []string{"alerts", "labels", "fields", "text"}},
		{Field: labelsField, Value: []string{}}})
	if err != nil {
		t.Fatal(err)
	}
	f.routes[1].MessageOverrides = encoded(t, saved)
	in.Proposal = Proposal{Action: deleteBlock, ProfileID: new(impactA), BlockID: label}
	preview, _ := previewImpact(t, s, in)
	after := preview.Routes[1].After
	if after.Labels != nil || after.Legacy[labelsField] || !after.Legacy[orderField] {
		t.Fatalf("deleted Labels still owned: %v", after)
	}
	restored, err := ApplyLegacy(*preview.Profiles[0].After, after.Differences, after.Differences, []LegacyChange{{Field: orderField, Reset: true}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := restored.Encode()
	if err != nil || !bytes.Equal(raw, encoded(t, original)) {
		t.Fatalf("legacy reset: %s %v", raw, err)
	}
	current, err := Freeze(*preview.Profiles[0].After, restored, nil)
	if err != nil {
		t.Fatal(err)
	}
	order := []string{"fields", "text", "labels", "alerts"}
	edits, err := ResolveLegacyEdits(current, []LegacyChange{{Field: orderField, Reset: true}}, Legacy{Order: order}, nil)
	if err != nil {
		t.Fatal(err)
	}
	old, err := Freeze(doc, saved, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range channels {
		var view Legacy
		view.ApplyValues(edits[ch])
		if !slices.Equal(view.Order, []string{"text", "labels", "alerts", "fields"}) ||
			!bytes.Equal(encoded(t, edits[ch][0].Value), encoded(t, view.Order)) {
			t.Fatalf("%s: reset order %v", ch, view.Order)
		}
		for _, c := range []Channel{current[ch], old[ch]} {
			if err := c.ApplyPinned(edits[ch], nil); err != nil {
				t.Fatalf("%s: %v", ch, err)
			}
		}
	}
	if _, err := ResolveLegacyEdits(current, []LegacyChange{{Field: orderField, Value: order}}, Legacy{Order: order}, nil); err == nil {
		t.Fatal("missing Labels accepted outside a reset")
	}
}

func TestProfileImpactRefusals(t *testing.T) {
	s, f, in := newImpact(t)
	doc := builtin(Compact)
	row := f.profiles[impactA]
	row.Document = encoded(t, doc)
	f.profiles[impactA] = row
	for _, proposal := range []Proposal{
		{}, {Action: changeDefault}, {Action: assignRoute, RouteID: firstRoute},
		{Action: transferProfile, ProfileID: new(""), Owner: new("")},
		{Action: deleteBlock, ProfileID: new(impactA), BlockID: doc.Blocks[0].ID},
		{Action: deleteBlock, ProfileID: new(impactA), BlockID: "MB0000000000ZZ"},
		{Action: changeDefault, DefaultProfileID: impactC},
		{Action: changeDefault, DefaultProfileID: impactB, ResetRouteIDs: []string{secondRoute, secondRoute}},
		{Action: changeDefault, DefaultProfileID: impactB, ResetRouteIDs: []string{firstRoute}},
		{Action: changeOwner, RouteID: firstRoute, Owner: new("TM0000000000ZZ")},
		{Action: assignRoute, RouteID: firstRoute, ProfileID: new(impactC)},
		{Action: assignRoute, RouteID: firstRoute, ProfileID: new(impactB), ManagedBy: managedby.Set("Bad Mark")},
		{Action: deleteProfile, ProfileID: new(impactC), DefaultProfileID: impactB},
		{Action: deleteProfile, ProfileID: new(impactC), Replacements: []Replacement{{RouteID: firstRoute}}},
		{Action: deleteProfile, ProfileID: new(impactC), Replacements: []Replacement{{RouteID: firstRoute}, {RouteID: firstRoute}}},
		{Action: deleteProfile, ProfileID: new(impactA), Replacements: []Replacement{{RouteID: secondRoute, ProfileID: impactC}}},
	} {
		req := in
		req.Proposal = proposal
		_, err := s.ChangeProfile(t.Context(), req)
		if _, ok := errors.AsType[*FieldError](err); !ok {
			t.Fatalf("bad proposal %v: %v", proposal, err)
		}
		f.clean(t)
	}
	for _, right := range []string{routeRead, profileRead, orgWrite, routeWrite} {
		req := in
		req.Permissions = slices.DeleteFunc(slices.Clone(in.Permissions), func(s string) bool { return s == right })
		if _, err := s.ChangeProfile(t.Context(), req); !errors.Is(err, Denied(right)) {
			t.Fatalf("missing %s: %v", right, err)
		}
	}
	in.Proposal = Proposal{Action: deleteProfile, ProfileID: new(impactB)}
	if _, err := s.ChangeProfile(t.Context(), in); !errors.Is(err, ErrBuiltinImmutable) {
		t.Fatal(err)
	}
	in.Proposal = Proposal{Action: assignRoute, RouteID: firstRoute, ProfileID: new(impactB), ManagedBy: managedby.Set("agent")}
	_, confirm := previewImpact(t, s, in)
	f.clean(t)
	commitImpact(t, s, confirm)
	if len(f.writes) != 1 || f.writes[0].MessageProfileID.Int64 != 2 || f.writes[0].ManagedBy.String != "agent" {
		t.Fatal("explicit assignment missing")
	}
}

func TestProfileImpactRetainedRules(t *testing.T) {
	const rule = "KR0000000000AA"
	for _, layer := range []string{"profile", "profile_channel", "route_channel"} {
		t.Run(layer, func(t *testing.T) {
			s, f, in := newImpact(t)
			doc := builtin(Compact)
			removed, links := doc.Blocks[5].ID, doc.Blocks[7].ID
			settings := map[string]any{"rules": []string{rule}}
			switch layer {
			case "profile":
				doc.Blocks[7].Settings = settings
			case "profile_channel":
				doc.ProfileChannels = map[string]Override{"slack": {Changes: []Change{{ID: links, Settings: settings}}}}
			case "route_channel":
				d := Differences{Channels: map[string]Override{"bridge": {Changes: []Change{{ID: links, Settings: settings}, {ID: removed, Settings: map[string]any{"enabled": true}}}}}}
				f.routes[0].MessageOverrides = encoded(t, d)
			}
			row := f.profiles[impactA]
			row.Document = encoded(t, doc)
			f.profiles[impactA] = row
			in.Proposal = Proposal{Action: deleteBlock, ProfileID: new(impactA), BlockID: removed}
			f.rights = append(f.rights, "link-rules:read")
			if _, err := s.ChangeProfile(t.Context(), in); !errors.Is(err, ErrRuleRead) || f.checkedRules != nil {
				t.Fatalf("narrowed token received a preview or resolved Link rules: %v", err)
			}
			in.Permissions = slices.Clone(f.rights)
			_, apply := previewImpact(t, s, in)
			if !slices.Equal(f.checkedRules, []string{rule}) {
				t.Fatal("preview did not lock the retained rule")
			}
			f.rights = f.rights[:len(f.rights)-1]
			if _, err := s.ChangeProfile(t.Context(), apply); !errors.Is(err, ErrRuleRead) {
				t.Fatalf("revoked Link rule access: %v", err)
			}
			f.rights = in.Permissions
			f.missingRule = true
			if _, err := s.ChangeProfile(t.Context(), apply); !errors.Is(err, organization.ErrProfileImpactRequired) {
				t.Fatalf("stale rule: %v", err)
			}
			f.clean(t)
		})
	}
	s, f, in := newImpact(t)
	doc := builtin(Compact)
	doc.Blocks[7].Settings["rules"] = []string{rule}
	row := f.profiles[impactA]
	row.Document = encoded(t, doc)
	f.profiles[impactA] = row
	in.Proposal = Proposal{Action: deleteBlock, ProfileID: new(impactA), BlockID: doc.Blocks[7].ID}
	_, apply := previewImpact(t, s, in)
	commitImpact(t, s, apply)
	if f.checkedRules != nil || bytes.Contains(f.profile.Document, []byte(rule)) {
		t.Fatal("deleting the only reference needed the removed rule")
	}
}

func TestProfileImpactResetCycle(t *testing.T) {
	for _, ch := range []string{"", "telegram"} {
		s, f, in := newImpact(t)
		doc := builtin(Compact)
		gone, info, labels := doc.Blocks[5].ID, doc.Blocks[3].ID, doc.Blocks[4].ID
		row := f.profiles[impactA]
		row.Document = encoded(t, doc)
		f.profiles[impactA] = row
		moves := Override{Changes: []Change{{ID: info, After: gone, Before: labels}, {ID: labels, After: info}}}
		original := Differences{Route: moves}
		if ch != "" {
			original = Differences{Channels: map[string]Override{ch: moves}}
		}
		d, err := ApplyLegacy(doc, original, original, []LegacyChange{{Field: orderField, Value: []string{"fields", "text", "labels", "alerts"}}})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := d.Encode()
		if err != nil || !bytes.Contains(raw, []byte("legacy_positions")) {
			t.Fatalf("no saved positions: %v %s", err, raw)
		}
		f.routes[0].MessageOverrides = raw
		f.routes[0].MessageLayout = []byte(`{"order":["fields","text","labels","alerts"]}`)
		in.Proposal = Proposal{Action: deleteBlock, ProfileID: new(impactA), BlockID: gone}
		plan, err := s.ChangeProfile(t.Context(), in)
		if field, ok := errors.AsType[*FieldError](err); !ok || field.Pointer != "/block_id" || plan.Confirmation != "" {
			t.Fatalf("channel %q: confirmed a deletion that would make reset cyclic: %v", ch, err)
		}
		f.clean(t)
	}
}

func TestProfileImpactKeepsUnrelatedReset(t *testing.T) {
	s, f, in := newImpact(t)
	doc := builtin(Compact)
	reset := Change{ID: doc.Blocks[4].ID, Reset: []string{"enabled"}}
	doc.ProfileChannels = map[string]Override{"slack": {Changes: []Change{reset, {ID: doc.Blocks[3].ID}}}}
	row := f.profiles[impactA]
	row.Document = encoded(t, doc)
	f.profiles[impactA] = row
	in.Proposal = Proposal{Action: deleteBlock, ProfileID: new(impactA), BlockID: doc.Blocks[5].ID}
	p, apply := previewImpact(t, s, in)
	if !sameValue(p.Profiles[0].After.ProfileChannels, doc.ProfileChannels) {
		t.Fatal("preview dropped reset")
	}
	commitImpact(t, s, apply)
	var saved Document
	if err := json.Unmarshal(f.profile.Document, &saved); err != nil || !sameValue(saved.ProfileChannels, doc.ProfileChannels) {
		t.Fatalf("saved reset: %v %v", saved.ProfileChannels, err)
	}
}

func TestProfileImpactAuditAfterCommit(t *testing.T) {
	s, f, in := newImpact(t)
	var lines bytes.Buffer
	s.audit = audit.NewWriter(logging.New(&lines, logging.LevelInfo), s.business)
	_, apply := previewImpact(t, s, in)
	f.beforeCommit = func() {
		if len(f.audits) != 2 || lines.Len() != 0 {
			t.Fatal("audit rows must precede commit, external events must follow it")
		}
	}
	for _, fail := range []string{"audit", "commit"} {
		f.broken = fail
		if _, err := s.ChangeProfile(t.Context(), apply); !errors.Is(err, errWrite) || lines.Len() != 0 {
			t.Fatalf("%s failure left a success event: %v", fail, err)
		}
		f.clean(t)
	}
	f.broken = ""
	commitImpact(t, s, apply)
	if len(f.audits) != 2 || strings.Count(lines.String(), `"event":"audit_entry"`) != 2 || strings.Contains(lines.String(), apply.Confirmation) {
		t.Fatal("missing, duplicate or unsafe audit events")
	}
	for _, entry := range f.audits {
		if !strings.Contains(lines.String(), entry.PublicID) {
			t.Fatal("logged entry differs from stored audit")
		}
	}
}

func (f *impactStore) CheckDraftReferences(_ context.Context, p dbgen.CheckDraftReferencesParams) (bool, error) {
	if p.Now != t0 || p.OrgID != 7 || p.DestinationVersion != 3 || p.ConnectionVersion != 4 || p.Chat != "alerts" || string(p.Rules) != "{\"KR0000000000AA\":2}" {
		return false, errWrite
	}
	return p.RouteVersion == 8, nil
}

func TestDraftAccessAtDispatch(t *testing.T) {
	s, f, in := newImpact(t)
	f.locked = 7
	f.rights = []string{"destinations:test", "templates:preview"}
	a := DraftAccess{Actor: in.Actor, Required: slices.Clone(f.rights), DestinationVersion: 3, ConnectionVersion: 4, Chat: "alerts", Rules: map[string]int64{"KR0000000000AA": 2}, RouteVersion: 8}
	if err := s.CheckDraft(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	a.RouteVersion++
	if err := s.CheckDraft(t.Context(), a); !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("stale: %v", err)
	}
	f.rights = f.rights[:1]
	if err := s.CheckDraft(t.Context(), a); !errors.Is(err, Denied("templates:preview")) {
		t.Fatalf("revoked: %v", err)
	}
}

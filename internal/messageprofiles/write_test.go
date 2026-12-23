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
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	auditdb "github.com/muster-io/muster/internal/audit/dbgen"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/managedby"
	"github.com/muster-io/muster/internal/messageprofiles/dbgen"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/templates"
)

func (f *writeStore) DependentRouteOverrides(_ context.Context, p dbgen.DependentRouteOverridesParams) ([][]byte, error) {
	if p.OrgID != 7 || p.PublicID == "" || f.broken == "dependents" {
		return nil, errWrite
	}
	return f.dependents, nil
}

type writeStore struct {
	dependents [][]byte
	fakeStore
	profiles map[string]dbgen.GetProfileRow
	audits   []auditdb.InsertAuditEntryParams
	broken   string
}

var errWrite = errors.New("write failed")
var author = Requester{Actor: audit.CLI("test"), Transport: audit.TransportCLI, CanReadRules: true}

func profileWriter(orgID int64, store Store) *Service {
	c := clock.NewManual(t0)
	return New(orgID, store).WithWrites(audit.NewWriter(logging.New(io.Discard, logging.LevelInfo), c), c, templates.New(c, clock.Real{}))
}

func writer() (*Service, *writeStore) {
	store := &writeStore{profiles: map[string]dbgen.GetProfileRow{}}
	return profileWriter(7, store), store
}

func (f *writeStore) InTx(_ context.Context, fn func(Queries) error) error {
	prev := maps.Clone(f.profiles)
	if err := fn(f); err != nil {
		f.profiles = prev
		return err
	}
	return nil
}
func (f *writeStore) GetProfile(_ context.Context, p dbgen.GetProfileParams) (dbgen.GetProfileRow, error) {
	row, ok := f.profiles[p.PublicID]
	if !ok || p.OrgID != 7 || f.broken == "read" {
		return row, pgx.ErrNoRows
	}
	return row, nil
}
func (f *writeStore) LockProfileTeam(_ context.Context, p dbgen.LockProfileTeamParams) (int64, error) {
	if f.broken == "team" {
		return 0, errWrite
	}
	if p.OrgID != 7 || p.PublicID != "TM0000000000AA" {
		return 0, pgx.ErrNoRows
	}
	return 41, nil
}
func (f *writeStore) LockProfileRules(_ context.Context, p dbgen.LockProfileRulesParams) ([]string, error) {
	if f.broken == "rule" {
		return nil, errWrite
	}
	if p.OrgID != 7 || !slices.Equal(p.Ids, []string{"KR0000000000AB"}) {
		return nil, nil
	}
	return p.Ids, nil
}
func (f *writeStore) InsertProfile(_ context.Context, p dbgen.InsertProfileParams) error {
	if f.broken == "insert" || f.locked != 7 || p.OrgID != 7 || p.Now != t0 {
		return errWrite
	}
	for _, row := range f.profiles {
		if strings.EqualFold(row.Name, p.Name) {
			return &pgconn.PgError{Code: "23505", ConstraintName: "message_profiles_name_key"}
		}
	}
	row := dbgen.GetProfileRow{PublicID: p.PublicID, Name: p.Name, FormatVersion: p.FormatVersion, Document: p.Document,
		ManagedBy: p.ManagedBy, CreatedAt: p.Now, Version: 1, ContentRevision: 1}
	if p.OwningTeamID.Valid && p.OwningTeamID.Int64 == 41 {
		row.TeamPublicID = pgtype.Text{String: "TM0000000000AA", Valid: true}
	}
	f.profiles[p.PublicID] = row
	return nil
}
func (f *writeStore) UpdateProfile(_ context.Context, p dbgen.UpdateProfileParams) (int64, error) {
	row := f.profiles[p.PublicID]
	if f.broken == "update" || p.OrgID != 7 || p.Expected != row.Version {
		return 0, nil
	}
	if !bytes.Equal(row.Document, p.Document) {
		row.ContentRevision++
	}
	row.Document, row.Name, row.ManagedBy, row.Version = p.Document, p.Name, p.ManagedBy, row.Version+1
	f.profiles[p.PublicID] = row
	return 1, nil
}
func (f *writeStore) InsertAuditEntry(_ context.Context, p auditdb.InsertAuditEntryParams) error {
	if f.broken == "audit" || p.OrgID != 7 || p.ResourceType.String != ResourceType || p.At != t0 {
		return errWrite
	}
	f.audits = append(f.audits, p)
	return nil
}

func copyExample() Document {
	d := profileDraft().Document
	d.Blocks[4].Settings = map[string]any{"rules": []any{"kr0000000000ab"}}
	d.Thread = map[string]any{"limit": 8}
	d.ProfileChannels = map[string]Override{"telegram": {
		Blocks: []Block{{ID: textID, Kind: "custom_text", Settings: map[string]any{"text": labelsID}}},
		Order:  []string{alertsID, labelsID, textID, linksID},
		Changes: []Change{{ID: labelsID, After: textID, Before: linksID, Settings: map[string]any{"labels": []string{}, "enabled": false}},
			{ID: textID, After: alertsID, Before: "MB0000000000ZZ"}},
		Thread: map[string]any{"limit": 5},
	}}
	return d
}

func TestCopyIndependentProfile(t *testing.T) {
	s, f := writer()
	ctx := t.Context()
	doc := copyExample()
	raw, _ := json.Marshal(doc)
	source, err := s.Create(ctx, author, Creation{Input: Input{Name: new(" Shared "), Document: &doc, OwningTeamID: new("tm0000000000aa"), ManagedBy: managedby.Set("terraform")}})
	if err != nil || source.Name != "Shared" || source.ManagedBy != "terraform" || source.OwningTeamID != "TM0000000000AA" {
		t.Fatalf("create %+v %v", source, err)
	}
	if got, _ := json.Marshal(doc); !bytes.Equal(got, raw) {
		t.Fatal("input changed")
	}
	duplicate, err := s.Create(ctx, author, Creation{Input: Input{Name: new("Local")}, SourceID: strings.ToLower(source.PublicID), SourceVersion: new(int64(1))})
	if err != nil || duplicate.PublicID == source.PublicID || duplicate.OwningTeamID != "" || duplicate.ManagedBy != "" || duplicate.ContentRevision != 1 {
		t.Fatalf("copy %+v %v", duplicate, err)
	}
	o := duplicate.Document.ProfileChannels["telegram"]
	b := duplicate.Document.Blocks
	if !slices.Equal(o.Order, []string{b[3].ID, b[1].ID, o.Blocks[0].ID, b[4].ID}) || o.Changes[0].ID != b[1].ID ||
		o.Changes[0].After != o.Blocks[0].ID || o.Changes[0].Before != b[4].ID || o.Changes[1].ID != o.Blocks[0].ID ||
		o.Changes[1].After != b[3].ID || o.Changes[1].Before == "MB0000000000ZZ" || o.Blocks[0].Settings["text"] != labelsID ||
		o.Changes[0].Settings["enabled"] != false || len(o.Changes[0].Settings["labels"].([]any)) != 0 ||
		b[4].Settings["rules"].([]any)[0] != "KR0000000000AB" {
		t.Fatalf("remap %+v", duplicate.Document)
	}
	left := resolveDraft(t, Draft{Document: source.Document})
	right := resolveDraft(t, Draft{Document: duplicate.Document})
	for id := range left.Sources {
		if right.Sources[id] != nil {
			t.Fatalf("shared block %s", id)
		}
	}
	if right.Thread["limit"] != float64(5) {
		t.Fatal("lost channel Thread")
	}
	b[3].Settings["limit"] = 15
	edited, err := s.Update(ctx, author, duplicate.PublicID, &duplicate.Version, Input{Document: &duplicate.Document})
	if err != nil || edited.ContentRevision != 2 || edited.Version != 2 || edited.FormatVersion != 1 || len(f.audits) != 3 {
		t.Fatalf("edit %+v %v", edited, err)
	}
	var diff []audit.Change
	if err := json.Unmarshal(f.audits[2].Diff, &diff); err != nil || len(diff) != 1 || diff[0].Pointer != "/document" || diff[0].Before == nil || diff[0].After == nil ||
		f.audits[2].Action != "message_profile.updated" {
		t.Fatalf("audit %v %v", diff, err)
	}
	again, err := s.Update(ctx, author, edited.PublicID, &edited.Version, Input{Document: &edited.Document})
	if err != nil || again.Version != 2 || again.ContentRevision != 2 || len(f.audits) != 3 {
		t.Fatalf("no-op %+v %v", again, err)
	}
	read, err := s.Get(ctx, source.PublicID)
	if err != nil || read.Version != 1 || read.Document.Blocks[3].Settings["limit"] != float64(10) {
		t.Fatalf("source %+v %v", read, err)
	}
	renamed, err := s.Update(ctx, author, source.PublicID, &source.Version, Input{Name: new("Renamed")})
	if err != nil || renamed.Version != 2 || renamed.ContentRevision != 1 || renamed.ManagedBy != "terraform" || renamed.Name != "Renamed" {
		t.Fatalf("rename %+v %v", renamed, err)
	}
	unmarked, err := s.Update(ctx, author, source.PublicID, &renamed.Version, Input{ManagedBy: managedby.Clear})
	if err != nil || unmarked.Version != 3 || unmarked.ContentRevision != 1 || unmarked.ManagedBy != "" {
		t.Fatalf("unmark %+v %v", unmarked, err)
	}
}

func TestProfileWriteRefusals(t *testing.T) {
	s, f := writer()
	ctx := t.Context()
	doc := copyExample()
	input := Creation{Input: Input{Name: new("Power"), Document: &doc}}
	p, err := s.Create(ctx, author, input)
	if err != nil {
		t.Fatal(err)
	}
	bad := doc
	bad.Blocks = slices.Delete(slices.Clone(doc.Blocks), 1, 2)
	bad.ProfileChannels = nil
	for _, tc := range []struct {
		in   Input
		want string
	}{
		{Input{Name: new(" ")}, "/name"},
		{Input{ManagedBy: managedby.Set("Bad")}, "/managed_by"},
		{Input{OwningTeamID: new("TM0000000000BB")}, "/owning_team_id"},
		{Input{OwningTeamID: new("TM0000000000AA")}, organization.ErrProfileImpactRequired.Error()},
		{Input{Document: &bad}, organization.ErrProfileImpactRequired.Error()},
	} {
		if _, err := s.Update(ctx, author, p.PublicID, &p.Version, tc.in); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("want %s: %v", tc.want, err)
		}
	}
	if _, err := s.Update(ctx, author, p.PublicID, new(int64(2)), Input{}); !errors.Is(err, ErrVersionMismatch) {
		t.Error(err)
	}
	if _, err := s.Update(ctx, author, "", nil, Input{}); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	if _, err := s.Create(ctx, author, input); !errors.Is(err, ErrNameTaken) {
		t.Error(err)
	}
	if _, err := s.Create(ctx, author, Creation{SourceID: p.PublicID, SourceVersion: new(int64(8))}); !errors.Is(err, ErrVersionMismatch) {
		t.Error(err)
	}
	if _, err := s.Create(ctx, author, Creation{SourceID: "MP0000000000ZZ"}); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	if _, err := s.Create(ctx, author, Creation{}); err == nil {
		t.Error("missing document")
	}
	if _, err := s.Create(ctx, author, Creation{Input: input.Input, SourceVersion: new(int64(2))}); err == nil {
		t.Error("source ETag without source")
	}
	if _, err := s.Create(ctx, Requester{}, Creation{Input: Input{Name: new("copy")}, SourceID: p.PublicID}); !errors.Is(err, ErrRuleRead) {
		t.Error(err)
	}
	doc.Blocks[4].Settings["rules"] = []string{"KR0000000000ZZ"}
	if _, err := s.Create(ctx, author, input); err == nil || !strings.Contains(err.Error(), "/document/blocks/4/settings/rules/0") {
		t.Error(err)
	}
	row := f.profiles[p.PublicID]
	row.SystemKey = pgtype.Text{String: Detailed, Valid: true}
	f.profiles[p.PublicID] = row
	if _, err := s.Update(ctx, author, p.PublicID, nil, Input{}); !errors.Is(err, ErrBuiltinImmutable) {
		t.Error(err)
	}
	if len(f.audits) != 1 || len(f.profiles) != 1 {
		t.Fatalf("unexpected writes %v", f.audits)
	}
}

func TestProfileWriteRollback(t *testing.T) {
	ctx := t.Context()
	for _, stage := range []string{"insert", "rule", "audit", "team", "read", "lock"} {
		s, f := writer()
		f.broken, f.fail, f.err = stage, stage, errWrite
		if stage != "lock" {
			f.err = nil
		}
		if _, err := s.Create(ctx, author, Creation{Input: Input{Name: new("Local"), OwningTeamID: new("TM0000000000AA"), Document: new(copyExample())}}); err == nil ||
			len(f.profiles) != 0 || len(f.audits) != 0 {
			t.Errorf("failure at %s: %v", stage, err)
		}
	}
	s, f := writer()
	p, err := s.Create(ctx, author, Creation{Input: Input{Name: new("Local"), Document: new(builtin(Detailed))}})
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"update", "audit"} {
		f.broken = stage
		if _, err := s.Update(ctx, author, p.PublicID, &p.Version, Input{Name: new("Edited")}); err == nil || f.profiles[p.PublicID].Name != "Local" || len(f.audits) != 1 {
			t.Errorf("failure at %s: %v", stage, err)
		}
	}
}

// Disabled values still go to jsonb, including settings on a channel-only block.
func TestProfileNULRefusals(t *testing.T) {
	s, f := writer()
	ctx := t.Context()
	saved, err := s.Create(ctx, author, Creation{Input: Input{Name: new("Original"), Document: new(copyExample())}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		pointer string
		change  func(*Document)
	}{
		{"/document/blocks/0/settings/template", func(d *Document) { d.Blocks[0].Settings = map[string]any{"template": "before\x00after"} }},
		{"/document/blocks/1/settings/labels/1", func(d *Document) { d.Blocks[1].Settings["labels"] = []any{"cluster", "app\x00name"} }},
		{"/document/profile_channels/telegram/blocks/0/settings/text", func(d *Document) {
			d.ProfileChannels["telegram"].Blocks[0].Settings = map[string]any{"text": "A\x00B", "enabled": false}
		}},
		{"/document/profile_channels/telegram/changes/0/settings/caption", func(d *Document) { d.ProfileChannels["telegram"].Changes[0].Settings["caption"] = "x\x00" }},
		{"/document/thread/template", func(d *Document) { d.Thread["template"] = "\x00" }},
		{"/document/ack_timeout_notice", func(d *Document) { d.AckTimeoutNotice = new("notice\x00") }},
	} {
		doc := copyExample()
		tc.change(&doc)
		in := Input{Name: new("Must not save"), Document: &doc}
		_, createErr := s.Create(ctx, author, Creation{Input: in})
		_, editErr := s.Update(ctx, author, saved.PublicID, &saved.Version, in)
		for _, err := range []error{createErr, editErr} {
			if fe, ok := errors.AsType[*FieldError](err); !ok || fe.Pointer != tc.pointer || fe.Code != "invalid_format" {
				t.Errorf("want invalid_format at %s: %v", tc.pointer, err)
			}
		}
	}
	if len(f.profiles) != 1 || len(f.audits) != 1 || f.profiles[saved.PublicID].Version != 1 {
		t.Fatal("a NUL reached storage")
	}
}

func TestDependentRouteOverrides(t *testing.T) {
	ctx := t.Context()
	for _, layer := range append([]string{""}, channels...) {
		name := layer
		if name == "" {
			name = "common"
		}
		t.Run("legacy position/"+name, func(t *testing.T) {
			s, f := writer()
			doc := builtin(Compact)
			p, err := s.Create(t.Context(), author, Creation{Input: Input{Name: new("Parent"), Document: &doc}})
			if err != nil {
				t.Fatal(err)
			}
			info, _ := one(Resolved{Blocks: doc.Blocks}, "information")
			notes, _ := one(Resolved{Blocks: doc.Blocks}, "annotations")
			moved := Override{Changes: []Change{{ID: info.ID, After: notes.ID}}}
			d := Differences{Route: moved}
			if layer != "" {
				d = Differences{Channels: map[string]Override{layer: moved}}
			}
			hidden, err := ApplyLegacy(doc, d, d, []LegacyChange{{orderField, oldLayout().Order, false}})
			if err != nil {
				t.Fatal(err)
			}
			raw, err := hidden.Encode()
			if err != nil {
				t.Fatal(err)
			}
			hidden.LegacyPositions = nil
			active, err := hidden.Encode()
			if err != nil || !bytes.Contains(raw, []byte(notes.ID)) || bytes.Contains(active, []byte(notes.ID)) {
				t.Fatalf("expected Annotations only in the saved positions: %s vs %s, %v", raw, active, err)
			}
			f.dependents = [][]byte{raw}
			next := doc
			next.Blocks = slices.DeleteFunc(slices.Clone(doc.Blocks), func(b Block) bool { return b.ID == notes.ID })
			if _, err = s.Update(t.Context(), author, p.PublicID, &p.Version, Input{Document: &next}); !errors.Is(err, organization.ErrProfileImpactRequired) {
				t.Fatalf("lost saved anchor: %v", err)
			}
			if got := f.profiles[p.PublicID]; got.Version != p.Version || got.ContentRevision != p.ContentRevision || len(f.audits) != 1 {
				t.Fatalf("refusal changed the parent: %+v", got)
			}
		})
	}
	for _, c := range []Change{{ID: labelsID, Settings: map[string]any{"enabled": false}}, {ID: alertsID, After: labelsID}} {
		s, f := writer()
		doc := profileDraft().Document
		p, err := s.Create(ctx, author, Creation{Input: Input{Name: new("Parent"), Document: &doc}})
		if err != nil {
			t.Fatal(err)
		}
		d := Differences{Channels: map[string]Override{"bridge": {Changes: []Change{c}}}}
		raw, err := d.Encode()
		if err != nil {
			t.Fatal(err)
		}
		f.dependents = [][]byte{raw}
		doc.Blocks = slices.Delete(slices.Clone(doc.Blocks), 1, 2)
		if _, err = s.Update(ctx, author, p.PublicID, &p.Version, Input{Document: &doc}); !errors.Is(err, organization.ErrProfileImpactRequired) || len(f.audits) != 1 {
			t.Fatalf("dependent removal: %v", err)
		}
		doc = profileDraft().Document
		doc.Blocks[3].Settings["limit"] = 12
		if changed, err := s.Update(ctx, author, p.PublicID, &p.Version, Input{Document: &doc}); err != nil || changed.ContentRevision != 2 {
			t.Fatalf("compatible edit: %+v %v", changed, err)
		}
	}
}

func TestRouteBlockReferences(t *testing.T) {
	before := profileDraft().Document
	before.ProfileChannels = map[string]Override{"slack": {Blocks: []Block{{ID: textID, Kind: "custom_text", Settings: map[string]any{"text": "note"}}}}}
	after := profileDraft().Document
	removed := removedProfileBlocks(before, after)
	// The target exists in Slack alone. Common overrides and Slack see it,
	// even as the secondary anchor. In other channels it was always absent.
	for _, o := range []Override{
		{Order: []string{alertsID, textID}},
		{Changes: []Change{{ID: textID, Settings: map[string]any{"enabled": false}}}},
		{Changes: []Change{{ID: alertsID, After: textID}}},
		{Changes: []Change{{ID: alertsID, After: notesID, Before: strings.ToLower(textID)}}},
	} {
		for _, layer := range append([]string{""}, channels...) {
			active := Differences{Route: o}
			if layer != "" {
				active = Differences{Channels: map[string]Override{layer: o}}
			}
			saved := Differences{LegacyPositions: map[string]orderState{layer: saveOrder(o)}}
			for _, d := range []Differences{active, saved} {
				if got, want := removed.affectsRoute(d), layer == "" || layer == "slack"; got != want {
					t.Fatalf("layer %q: got impact %v for %+v", layer, got, d)
				}
			}
		}
	}
	// Deleting the Slack-only occurrence is safe for this Telegram Route.
	s, f := writer()
	p, err := s.Create(t.Context(), author, Creation{Input: Input{Name: new("Channels"), Document: &before}})
	if err != nil {
		t.Fatal(err)
	}
	anchor := Override{Changes: []Change{{ID: alertsID, After: textID, Before: notesID}}}
	d := Differences{Channels: map[string]Override{"telegram": anchor}, LegacyPositions: map[string]orderState{"bridge": saveOrder(anchor)}}
	raw, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	f.dependents = [][]byte{raw}
	if updated, err := s.Update(t.Context(), author, p.PublicID, &p.Version, Input{Document: &after}); err != nil || updated.ContentRevision != 2 {
		t.Fatalf("an intentionally absent anchor required confirmation: %v", err)
	}
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/messageprofiles/dbgen"
	"github.com/muster-io/muster/internal/publicid"
)

var t0 = time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)

type fakeStore struct {
	Queries
	locked   int64
	inserts  []dbgen.EnsureBuiltinParams
	settings dbgen.EnsureSettingsParams
	list     dbgen.ListProfilesParams
	get      dbgen.GetProfileParams
	rows     []dbgen.ListProfilesRow
	row      dbgen.GetProfileRow
	fail     string
	err      error
}

func (f *fakeStore) InTx(_ context.Context, fn func(Queries) error) error { return fn(f) }

func (f *fakeStore) LockOrganization(_ context.Context, orgID int64) (int64, error) {
	f.locked = orgID
	if f.fail == "lock" {
		return 0, f.err
	}
	return orgID, nil
}

func (f *fakeStore) EnsureBuiltin(_ context.Context, p dbgen.EnsureBuiltinParams) error {
	f.inserts = append(f.inserts, p)
	if f.fail == p.SystemKey {
		return f.err
	}
	return nil
}

func (f *fakeStore) EnsureSettings(_ context.Context, p dbgen.EnsureSettingsParams) error {
	f.settings = p
	return f.err
}

func (f *fakeStore) ListProfiles(_ context.Context, p dbgen.ListProfilesParams) ([]dbgen.ListProfilesRow, error) {
	f.list = p
	return f.rows, f.err
}

func (f *fakeStore) GetProfile(_ context.Context, p dbgen.GetProfileParams) (dbgen.GetProfileRow, error) {
	f.get = p
	return f.row, f.err
}

func TestEnsureBuiltinProfiles(t *testing.T) {
	store := &fakeStore{}
	if err := Ensure(t.Context(), store, 7, t0); err != nil {
		t.Fatal(err)
	}
	if store.locked != 7 || len(store.inserts) != 2 || store.settings.OrgID != 7 {
		t.Fatalf("startup locked %d, inserted %d profiles and set defaults for %d", store.locked,
			len(store.inserts), store.settings.OrgID)
	}
	var styles Styles
	if err := json.Unmarshal(store.settings.Styles, &styles); err != nil || styles != defaultStyles() {
		t.Fatalf("styles %v, %v", styles, err)
	}
	seen := map[string]bool{}
	for i, p := range store.inserts {
		if _, err := publicid.Parse(publicid.MessageProfile, p.PublicID); err != nil || seen[p.PublicID] ||
			p.OrgID != 7 || p.CreatedAt != t0 || p.FormatVersion != 1 || p.Name != []string{"Compact", "Detailed"}[i] ||
			p.SystemKey != strings.ToLower(p.Name) {
			t.Fatalf("preset %d = %+v, %v", i, p, err)
		}
		seen[p.PublicID] = true
		var doc Document
		if err := json.Unmarshal(p.Document, &doc); err != nil {
			t.Fatal(err)
		}
		var kinds, labels []string
		for _, b := range doc.Blocks {
			if _, err := publicid.Parse(publicid.MessageBlock, b.ID); err != nil || seen[b.ID] {
				t.Fatalf("block ID %q: %v", b.ID, err)
			}
			seen[b.ID] = true
			kinds = append(kinds, b.Kind)
			switch b.Kind {
			case "description":
				if b.Settings["differences"] != []string{"first", "per_alert"}[i] {
					t.Errorf("%s description: %v", p.Name, b.Settings)
				}
			case "labels":
				labels = append(labels, b.Settings["source"].(string))
			case "annotations":
				if b.Settings["enabled"] != false {
					t.Errorf("%s annotations: %v", p.Name, b.Settings)
				}
			case "alerts":
				if b.Settings["limit"] != []float64{5, 10}[i] || b.Settings["format"] != []string{"a", "d"}[i] ||
					b.Settings["labels"] != []string{"distinguishing", "all_differences"}[i] {
					t.Errorf("%s alerts: %v", p.Name, b.Settings)
				}
			}
		}
		want := []string{"heading", "summary", "description", "information", "labels", "annotations", "alerts",
			"links", "service", "buttons"}
		if i == 1 {
			want = slices.Insert(want, 5, "labels")
		}
		if !slices.Equal(kinds, want) || !slices.Equal(labels, [][]string{{"route"}, {"group", "common"}}[i]) {
			t.Errorf("%s blocks %v, label sources %v", p.Name, kinds, labels)
		}
	}
}

func TestEnsureStopsOnFailure(t *testing.T) {
	for _, stage := range []string{"lock", Compact, Detailed, "styles"} {
		store := &fakeStore{fail: stage, err: errors.New("unavailable")}
		if err := Ensure(t.Context(), store, 9, t0); !errors.Is(err, store.err) {
			t.Errorf("%s: %v", stage, err)
		}
		if stage != "styles" && store.settings.OrgID != 0 {
			t.Errorf("set a default after failure at %s", stage)
		}
	}
}

func TestCatalogueScopeAndPagination(t *testing.T) {
	const id = "MP0000000000AA"
	styles, _ := json.Marshal(defaultStyles())
	row := dbgen.ListProfilesRow{
		DefaultPublicID: id, MessageStatusStyles: styles, MessageLabelExclusions: []string{"pod_*"},
		ID: pgtype.Int8{Int64: 37, Valid: true}, PublicID: pgtype.Text{String: id, Valid: true},
		SystemKey: pgtype.Text{String: Compact, Valid: true}, Name: pgtype.Text{String: "Compact", Valid: true},
		CreatedAt: pgtype.Timestamptz{Time: t0, Valid: true}, Version: pgtype.Int8{Int64: 1, Valid: true},
	}
	store := &fakeStore{rows: []dbgen.ListProfilesRow{row, {ID: pgtype.Int8{Int64: 38, Valid: true}}}}
	s := New(7, store)
	page, err := s.List(t.Context(), 29, 1)
	want := Summary{PublicID: id, Name: "Compact", SystemKey: Compact, Version: 1, CreatedAt: t0}
	if err != nil || page.Next != 37 || len(page.Items) != 1 || page.Items[0] != want || page.DefaultID != id ||
		page.Styles != defaultStyles() || !slices.Equal(page.LabelExclusions, []string{"pod_*"}) ||
		store.list != (dbgen.ListProfilesParams{OrgID: 7, AfterID: 29, PageSize: 2}) {
		t.Fatalf("page %+v, query %+v: %v", page, store.list, err)
	}
	store.rows = []dbgen.ListProfilesRow{{DefaultPublicID: id, MessageStatusStyles: styles}}
	last, err := s.List(t.Context(), 38, 5000)
	if err != nil || last.Next != 0 || len(last.Items) != 0 || last.DefaultID != id || store.list.PageSize != 501 {
		t.Fatalf("after last profile: %+v, %v", last, err)
	}
	store.row = dbgen.GetProfileRow{PublicID: id, Name: "Compact", SystemKey: row.SystemKey, Version: 1, CreatedAt: t0,
		FormatVersion: 1, ContentRevision: 1, Document: []byte(`{"blocks":[{"id":"MB0000000000AA","kind":"heading","settings":{}}]}`)}
	p, err := s.Get(t.Context(), "mpOOOOOOOOOOaa")
	if err != nil || store.get != (dbgen.GetProfileParams{OrgID: 7, PublicID: id}) || p.Summary != want ||
		p.ContentRevision != 1 || len(p.Document.Blocks) != 1 || p.Document.Blocks[0].ID != "MB0000000000AA" {
		t.Fatalf("profile %+v, query %+v: %v", p, store.get, err)
	}
}

func TestCatalogueReadFailures(t *testing.T) {
	const id = "MP0000000000AA"
	store := &fakeStore{}
	s := New(7, store)
	if _, err := s.Get(t.Context(), "RT0000000000AA"); !errors.Is(err, ErrNotFound) || store.get.OrgID != 0 {
		t.Errorf("wrong type reached storage or disclosed a different error: %v", err)
	}
	store.err = pgx.ErrNoRows
	if _, err := s.Get(t.Context(), id); !errors.Is(err, ErrNotFound) {
		t.Errorf("foreign profile: %v", err)
	}
	store.err = errors.New("unavailable")
	if _, err := s.Get(t.Context(), id); !errors.Is(err, store.err) {
		t.Errorf("get: %v", err)
	}
	if _, err := s.List(t.Context(), 0, 2); !errors.Is(err, store.err) {
		t.Errorf("list: %v", err)
	}
	store.err = nil
	for _, rows := range [][]dbgen.ListProfilesRow{nil, {{MessageStatusStyles: []byte("[]")}}} {
		store.rows = rows
		if _, err := s.List(t.Context(), 0, 2); err == nil {
			t.Error("listed a catalogue without its presentation settings")
		}
	}
	for _, version := range []int64{2, 1} {
		store.row = dbgen.GetProfileRow{FormatVersion: version, Document: []byte("[]")}
		if _, err := s.Get(t.Context(), id); err == nil {
			t.Errorf("read an unsupported or malformed document of version %d", version)
		}
	}
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/keyring"
	keyringdb "github.com/muster-io/muster/internal/keyring/dbgen"
)

// TestParseDashboard: the dashboard-data scenario takes the size of P-96 by default, or its own, and refuses a size it
// cannot write.
func TestParseDashboard(t *testing.T) {
	tests := []struct {
		name                   string
		args                   []string
		code                   int
		summaries, pages, days int
	}{
		{name: "P-96", args: []string{"-scenario", "dashboard-data"}, code: -1, summaries: 500_000, pages: 50_000,
			days: 365},
		{name: "its own size", args: []string{"-scenario", "dashboard-data", "-summaries", "2000", "-pages", "0",
			"-days", "30"}, code: -1, summaries: 2000, days: 30},
		{name: "no summary rows", args: []string{"-scenario", "dashboard-data", "-summaries", "0"}, code: 2},
		{name: "more Pages than two per row", args: []string{"-scenario", "dashboard-data", "-summaries", "10", "-pages",
			"21"}, code: 2},
		{name: "no days", args: []string{"-scenario", "dashboard-data", "-days", "0"}, code: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			o, code := parse(tt.args, &stderr)
			if code != tt.code {
				t.Fatalf("code %d, want %d; stderr %q", code, tt.code, stderr.String())
			}
			if code >= 0 {
				if !strings.Contains(stderr.String(), "-scenario dashboard-data needs") {
					t.Errorf("stderr %q", stderr.String())
				}
				return
			}
			if o.summaries != tt.summaries || o.pages != tt.pages || o.days != tt.days {
				t.Errorf("options %d %d %d", o.summaries, o.pages, o.days)
			}
		})
	}
}

// fakeKeyringState is keyring_state: no row until the Keyring establishes its canary, or the error err.
type fakeKeyringState struct {
	row *keyringdb.GetKeyringStateRow
	err error
}

func (f *fakeKeyringState) GetKeyringState(context.Context) (keyringdb.GetKeyringStateRow, error) {
	switch {
	case f.err != nil:
		return keyringdb.GetKeyringStateRow{}, f.err
	case f.row == nil:
		return keyringdb.GetKeyringStateRow{}, pgx.ErrNoRows
	}
	return *f.row, nil
}

func (f *fakeKeyringState) CreateKeyringState(_ context.Context, arg keyringdb.CreateKeyringStateParams) (int64,
	error) {
	f.row = &keyringdb.GetKeyringStateRow{ActiveKeyID: arg.ActiveKeyID, ActivatedAt: arg.ActivatedAt,
		CanaryCiphertext: arg.CanaryCiphertext, CanaryKeyID: arg.ActiveKeyID}
	return 1, nil
}

func (f *fakeKeyringState) GetActiveKeyID(context.Context) (string, error) {
	return f.row.ActiveKeyID, nil
}

func (f *fakeKeyringState) RecordReplica(context.Context, keyringdb.RecordReplicaParams) error {
	return nil
}

func (f *fakeKeyringState) DeleteReplica(context.Context, string) error { return nil }

func (f *fakeKeyringState) ListLiveReplicas(context.Context, time.Time) ([]keyringdb.Replica, error) {
	return nil, nil
}

// TestCheckDevelopment: the dashboard-data scenario writes only into a database whose key canary the published
// development key opens, as `muster dev` establishes it; a database with another master key, one without a Keyring
// yet and one that cannot be read are refused before anything is written.
func TestCheckDevelopment(t *testing.T) {
	ctx := t.Context()
	establish := func(keys [][]byte, allowDevelopmentKey bool) *fakeKeyringState {
		t.Helper()
		k, err := keyring.New(keys, allowDevelopmentKey)
		if err != nil {
			t.Fatal(err)
		}
		db := &fakeKeyringState{}
		if _, err := k.Establish(ctx, db, time.Now()); err != nil {
			t.Fatal(err)
		}
		return db
	}
	dev, err := base64.StdEncoding.DecodeString(keyring.DevelopmentKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkDevelopment(ctx, establish([][]byte{dev}, true)); err != nil {
		t.Errorf("the database of muster dev: %v", err)
	}
	production := make([]byte, keyring.KeySize)
	if _, err := rand.Read(production); err != nil {
		t.Fatal(err)
	}
	if err := checkDevelopment(ctx, establish([][]byte{production}, false)); !errors.Is(err, errNotDevelopment) {
		t.Errorf("a database with another master key: %v", err)
	}
	if err := checkDevelopment(ctx, &fakeKeyringState{}); !errors.Is(err, errNotDevelopment) {
		t.Errorf("a database without a Keyring: %v", err)
	}
	boom := errors.New("boom")
	if err := checkDevelopment(ctx, &fakeKeyringState{err: boom}); !errors.Is(err, boom) ||
		errors.Is(err, errNotDevelopment) {
		t.Errorf("a database that cannot be read: %v", err)
	}
}

// TestDashboardPlan: the rows are a step apart over the days, two Pages on every Alert Group of the share, and the
// Pages of the oldest tenth have no record of outside Working hours.
func TestDashboardPlan(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	p := newDashboardPlan(500_000, 50_000, 365, now)
	if p.every != 20 || p.step != 365*86400.0/500_000 || !p.now.Equal(now) ||
		!p.recorded.Equal(now.Add(-time.Duration(0.9*365*24)*time.Hour)) {
		t.Errorf("plan %+v", p)
	}
	if p := newDashboardPlan(1000, 0, 1, now); p.every != 0 {
		t.Errorf("no pages: %+v", p)
	}
	if p := newDashboardPlan(10, 20, 1, now); p.every != 1 {
		t.Errorf("a Page pair on every row: %+v", p)
	}
}

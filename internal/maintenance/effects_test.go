// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package maintenance

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/maintenance/dbgen"
)

// fakeEffectsDB is the transaction of a batch as Effects reads it: the window's object and span, the queries it ran in
// their order, and the failures to answer.
type fakeEffectsDB struct {
	object  dbgen.GetWindowObjectRow
	window  *dbgen.ShareWindowsRow
	deleted bool
	calls   []string
	fail    map[string]error
}

func (f *fakeEffectsDB) call(name string, org int64) error {
	f.calls = append(f.calls, name)
	if org != orgID {
		return errors.New("another organization")
	}
	return f.fail[name]
}

func (f *fakeEffectsDB) GetWindowObject(_ context.Context, p dbgen.GetWindowObjectParams) (dbgen.GetWindowObjectRow,
	error) {
	if err := f.call("GetWindowObject", p.OrgID); err != nil {
		return dbgen.GetWindowObjectRow{}, err
	}
	if f.window == nil || p.ID != f.window.ID {
		return dbgen.GetWindowObjectRow{}, pgx.ErrNoRows
	}
	return f.object, nil
}

func (f *fakeEffectsDB) ShareIntegrations(_ context.Context, p dbgen.ShareIntegrationsParams) ([]int64, error) {
	if err := f.call(fmt.Sprintf("ShareIntegrations %v", p.Ids), p.OrgID); err != nil {
		return nil, err
	}
	return p.Ids, nil
}

func (f *fakeEffectsDB) LockRoute(_ context.Context, p dbgen.LockRouteParams) (dbgen.LockRouteRow, error) {
	if err := f.call("LockRoute "+p.PublicID, p.OrgID); err != nil {
		return dbgen.LockRouteRow{}, err
	}
	if f.deleted {
		return dbgen.LockRouteRow{}, pgx.ErrNoRows
	}
	return dbgen.LockRouteRow{PublicID: p.PublicID}, nil
}

func (f *fakeEffectsDB) LockTeam(_ context.Context, p dbgen.LockTeamParams) (dbgen.LockTeamRow, error) {
	if err := f.call("LockTeam "+p.PublicID, p.OrgID); err != nil {
		return dbgen.LockTeamRow{}, err
	}
	if f.deleted {
		return dbgen.LockTeamRow{}, pgx.ErrNoRows
	}
	return dbgen.LockTeamRow{PublicID: p.PublicID}, nil
}

func (f *fakeEffectsDB) ShareWindows(_ context.Context, p dbgen.ShareWindowsParams) ([]dbgen.ShareWindowsRow, error) {
	if err := f.call("ShareWindows", p.OrgID); err != nil {
		return nil, err
	}
	if f.window == nil || !slices.Equal(p.Ids, []int64{f.window.ID}) {
		return nil, nil
	}
	return []dbgen.ShareWindowsRow{*f.window}, nil
}

// newEffects is the Effects of a Service at the manual business clock t0, over the transaction f, logging to log.
func newEffects(f *fakeEffectsDB, log *bytes.Buffer) (*Effects, *clock.Manual) {
	c := clock.NewManual(t0)
	e := NewEffects(New(Config{OrgID: orgID, Store: newFakeStore(), Business: c}),
		logging.New(log, logging.LevelInfo))
	e.queries = func(DBTX) effectsQueries { return f }
	return e, c
}

// TestEffectsNames: maintenance, which writes the work rows of a window's moments, and groups, which walks them, name
// the kinds, the causes, the objects and the channel alike.
func TestEffectsNames(t *testing.T) {
	if UpdateKeepBack != groups.KindMaintenanceWindowKeepBack || UpdateRelease != groups.KindMaintenanceWindowRelease ||
		OpenGroupUpdatesChannel != groups.OpenGroupUpdatesChannel {
		t.Error("maintenance and groups name the work rows of the windows differently")
	}
	if CauseEnded != string(groups.CauseWindowEnded) || CauseClosed != string(groups.CauseWindowClosed) ||
		CauseChanged != string(groups.CauseWindowChanged) || CauseDeleted != string(groups.CauseWindowDeleted) {
		t.Error("maintenance and groups name the causes of a release differently")
	}
	if ObjectIntegration != groups.WindowOfIntegration || ObjectRoute != groups.WindowOfRoute ||
		ObjectTeam != groups.WindowOfTeam {
		t.Error("maintenance and groups name the objects of the windows differently")
	}
}

// TestEffectsWindow is the lock order of C-34, object then window, for the batches of a window's work rows: the
// window's object is locked first, in the mode its deletion meets — the Integration FOR KEY SHARE, the Route and the
// Team FOR SHARE by their public_id — and then the window FOR SHARE, which is read at the business clock taken once the
// lock is held: active from its start until its end, unless closed or its release queued, with the time it last
// changed.
func TestEffectsWindow(t *testing.T) {
	for _, c := range []struct {
		name, objectType, objectPublicID, lock string
	}{
		{"an Integration", ObjectIntegration, integrationAM, "ShareIntegrations [4]"},
		{"a Route", ObjectRoute, routeDatabases, "LockRoute " + routeDatabases},
		{"a Team", ObjectTeam, teamPayments, "LockTeam " + teamPayments},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeEffectsDB{object: dbgen.GetWindowObjectRow{PublicID: "MW0000000000W1", ObjectType: c.objectType,
				ObjectID: 4, ObjectPublicID: c.objectPublicID}, window: &dbgen.ShareWindowsRow{ID: 9,
				ObjectType: c.objectType, ObjectID: 4, UrgentPasses: true, StartsAt: t0.Add(time.Minute),
				EndsAt: t0.Add(time.Hour), UpdatedAt: t0.Add(-time.Minute)}}
			e, clk := newEffects(f, &bytes.Buffer{})
			var reads []groups.MaintenanceWindow
			read := func() {
				t.Helper()
				w, ok, err := e.Window(t.Context(), nil, 9)
				if err != nil || !ok {
					t.Fatalf("window = %v, %v", ok, err)
				}
				reads = append(reads, w)
			}
			read()
			clk.Advance(time.Minute)
			read()
			f.window.ReleasedAt = pgtype.Timestamptz{Time: clk.Now(), Valid: true}
			read()
			f.window.ReleasedAt = pgtype.Timestamptz{}
			f.window.ClosedAt = pgtype.Timestamptz{Time: clk.Now(), Valid: true}
			read()
			f.window.ClosedAt = pgtype.Timestamptz{}
			clk.Advance(time.Hour)
			read()
			want := groups.MaintenanceWindow{ID: 9, PublicID: "MW0000000000W1", ObjectType: c.objectType, ObjectID: 4,
				ObjectPublicID: c.objectPublicID, UrgentPasses: true, ChangedAt: t0.Add(-time.Minute)}
			active, released := want, want
			active.Active, released.Released = true, true
			if !slices.Equal(reads, []groups.MaintenanceWindow{want, active, released, want, want}) {
				t.Errorf("planned, active, released, closed, ended = %+v", reads)
			}
			if !slices.Equal(f.calls[:3], []string{"GetWindowObject", c.lock, "ShareWindows"}) {
				t.Errorf("queries %v", f.calls)
			}
		})
	}
}

// TestEffectsWindowGoneAndFailures: a window that is gone, before or under its lock, is no window; an object that its
// deletion deleted is not locked; a query that fails fails the batch, naming what it read.
func TestEffectsWindowGoneAndFailures(t *testing.T) {
	row := func() *dbgen.ShareWindowsRow {
		return &dbgen.ShareWindowsRow{ID: 9, ObjectType: ObjectRoute, StartsAt: t0, EndsAt: t0.Add(time.Hour)}
	}
	object := dbgen.GetWindowObjectRow{PublicID: "MW0000000000W1", ObjectType: ObjectRoute, ObjectID: 4,
		ObjectPublicID: routeDatabases}
	if q := NewEffects(New(Config{OrgID: orgID}), nil).queries(nil); q == nil {
		t.Error("no queries over the batch's transaction")
	}
	e, _ := newEffects(&fakeEffectsDB{object: object}, &bytes.Buffer{})
	if _, ok, err := e.Window(t.Context(), nil, 9); ok || err != nil {
		t.Errorf("a window that is gone = %v, %v", ok, err)
	}
	gone := &fakeEffectsDB{object: object, window: row()}
	e, _ = newEffects(gone, &bytes.Buffer{})
	gone.window.ID = 9
	e.queries = func(DBTX) effectsQueries { return goneUnderLock{gone} }
	if _, ok, err := e.Window(t.Context(), nil, 9); ok || err != nil {
		t.Errorf("a window deleted under its lock = %v, %v", ok, err)
	}
	deleted := &fakeEffectsDB{object: object, window: row(), deleted: true}
	e, _ = newEffects(deleted, &bytes.Buffer{})
	if w, ok, err := e.Window(t.Context(), nil, 9); !ok || err != nil || !w.Active {
		t.Errorf("the window of a deleted route = %+v, %v, %v", w, ok, err)
	}
	for _, c := range []struct {
		fail, want, objectType string
	}{
		{"GetWindowObject", "read the maintenance window 9", ObjectRoute},
		{"LockRoute " + routeDatabases, "lock the route " + routeDatabases, ObjectRoute},
		{"ShareWindows", "lock the maintenance window MW0000000000W1", ObjectRoute},
		{"", "unknown type", "cluster"},
	} {
		o := object
		o.ObjectType = c.objectType
		f := &fakeEffectsDB{object: o, window: row(), fail: map[string]error{c.fail: errBoom}}
		e, _ := newEffects(f, &bytes.Buffer{})
		if _, _, err := e.Window(t.Context(), nil, 9); err == nil || !strings.Contains(err.Error(), c.want) ||
			(c.fail != "" && !errors.Is(err, errBoom)) {
			t.Errorf("%s: %v", c.want, err)
		}
	}
}

// goneUnderLock is a transaction in which the window was deleted after its object was read and before its lock.
type goneUnderLock struct{ *fakeEffectsDB }

func (g goneUnderLock) ShareWindows(context.Context, dbgen.ShareWindowsParams) ([]dbgen.ShareWindowsRow, error) {
	return nil, nil
}

// TestEffectsLog is C-34.FR-5, FR-22 and C-34.AC-17: the start and the end of a window are logged at INFO with the
// window's public_id, its object by type and public_id, the count of its batches and, for the end, its cause.
func TestEffectsLog(t *testing.T) {
	var log bytes.Buffer
	e, _ := newEffects(&fakeEffectsDB{}, &log)
	w := groups.MaintenanceWindow{ID: 9, PublicID: "MW0000000000W1", ObjectType: ObjectTeam, ObjectID: 4,
		ObjectPublicID: teamPayments}
	e.Started(t.Context(), w, 3)
	e.Ended(t.Context(), w, groups.CauseWindowClosed, 2)
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines %q", lines)
	}
	for i, want := range [][]string{
		{`"level":"INFO"`, `"event":"maintenance_window_started"`, `"window":"MW0000000000W1"`,
			`"object_type":"team"`, `"object":"` + teamPayments + `"`, `"affected_count":3`},
		{`"level":"INFO"`, `"event":"maintenance_window_ended"`, `"window":"MW0000000000W1"`, `"object_type":"team"`,
			`"object":"` + teamPayments + `"`, `"cause":"window_closed"`, `"affected_count":2`},
	} {
		for _, s := range want {
			if !strings.Contains(lines[i], s) {
				t.Errorf("line %q lacks %s", lines[i], s)
			}
		}
	}
}

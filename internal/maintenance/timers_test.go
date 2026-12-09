// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package maintenance

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/maintenance/dbgen"
	"github.com/muster-io/muster/internal/timers"
)

var errBoom = errors.New("boom")

func (f *fakeStore) On(DBTX) Queries { return f }

func (f *fakeStore) byID(id int64) *fakeWindow {
	for _, w := range f.windows {
		if w.id == id {
			return w
		}
	}
	return nil
}

// cascade drops the timers and the work rows of the deleted window id, as their foreign keys do.
func (f *fakeStore) cascade(id int64) {
	delete(f.timers, id)
	f.updates = slices.DeleteFunc(f.updates, func(u dbgen.InsertWindowUpdateParams) bool {
		return u.MaintenanceWindowID == id
	})
}

func (f *fakeStore) SetWindowTimer(_ context.Context, p dbgen.SetWindowTimerParams) error {
	if err := f.fail["SetWindowTimer"]; err != nil {
		return err
	}
	if f.byID(p.MaintenanceWindowID) == nil || p.OrgID != orgID {
		return errors.New("timers_maintenance_window_id_fkey")
	}
	if f.timers == nil {
		f.timers = map[int64]map[string]time.Time{}
	}
	if f.timers[p.MaintenanceWindowID] == nil {
		f.timers[p.MaintenanceWindowID] = map[string]time.Time{}
	}
	f.timers[p.MaintenanceWindowID][p.Kind] = p.Deadline
	f.moments = append(f.moments, "set "+p.Kind)
	return nil
}

func (f *fakeStore) DeleteWindowTimers(_ context.Context, p dbgen.DeleteWindowTimersParams) error {
	if err := f.fail["DeleteWindowTimers"]; err != nil {
		return err
	}
	if p.OrgID == orgID {
		delete(f.timers, p.MaintenanceWindowID)
	}
	f.moments = append(f.moments, "delete timers")
	return nil
}

func (f *fakeStore) LockWindowByID(_ context.Context, p dbgen.LockWindowByIDParams) (dbgen.LockWindowByIDRow, error) {
	if err := f.fail["LockWindowByID"]; err != nil {
		return dbgen.LockWindowByIDRow{}, err
	}
	w := f.byID(p.ID)
	if w == nil || p.OrgID != orgID {
		return dbgen.LockWindowByIDRow{}, pgx.ErrNoRows
	}
	f.moments = append(f.moments, "lock")
	return dbgen.LockWindowByIDRow{ID: w.id, PublicID: w.p.PublicID, StartsAt: w.p.StartsAt, EndsAt: w.p.EndsAt,
		ClosedAt: w.closedAt, ReleasedAt: w.releasedAt}, nil
}

func (f *fakeStore) ReleaseWindow(_ context.Context, p dbgen.ReleaseWindowParams) error {
	if err := f.fail["ReleaseWindow"]; err != nil {
		return err
	}
	if w := f.byID(p.ID); w != nil && p.OrgID == orgID && !w.releasedAt.Valid {
		w.releasedAt = pgtype.Timestamptz{Time: p.Now, Valid: true}
	}
	f.moments = append(f.moments, "release")
	return nil
}

func (f *fakeStore) InsertWindowUpdate(_ context.Context, p dbgen.InsertWindowUpdateParams) error {
	if err := f.fail["InsertWindowUpdate"]; err != nil {
		return err
	}
	causes := []string{CauseEnded, CauseClosed, CauseChanged, CauseDeleted}
	if (p.Kind == UpdateRelease) != (p.Cause.Valid && slices.Contains(causes, p.Cause.String)) ||
		(p.Kind != UpdateRelease && p.Kind != UpdateKeepBack) || f.byID(p.MaintenanceWindowID) == nil {
		return errors.New("open_group_updates_cause_check")
	}
	f.moments = append(f.moments, "insert "+p.Kind)
	// ON CONFLICT DO NOTHING on open_group_updates_maintenance_window_key.
	for _, u := range f.updates {
		if u.MaintenanceWindowID == p.MaintenanceWindowID && u.Kind == p.Kind && u.Cause.String == p.Cause.String {
			return nil
		}
	}
	f.updates = append(f.updates, p)
	return nil
}

func (f *fakeStore) NotifyWorkers(_ context.Context, channel string) error {
	if err := f.fail["NotifyWorkers"]; err != nil {
		return err
	}
	f.notified = append(f.notified, channel)
	return nil
}

// lockObjectWindows reads the windows of the object id of objectType that neither ended at now nor were closed; the
// object types it was asked for are in f.locked.
func (f *fakeStore) lockObjectWindows(objectType string, org, id int64, now time.Time) ([]string, error) {
	if err := f.fail["LockObjectWindows"]; err != nil {
		return nil, err
	}
	f.locked = append(f.locked, objectType)
	var out []string
	for _, w := range f.windows {
		object := cmp.Or(w.p.IntegrationID.Int64, w.p.RouteID.Int64, w.p.TeamID.Int64)
		if org == orgID && w.p.ObjectType == objectType && object == id && w.p.EndsAt.After(now) &&
			!w.closedAt.Valid {
			out = append(out, w.p.PublicID)
		}
	}
	return out, nil
}

func (f *fakeStore) LockIntegrationWindows(_ context.Context, p dbgen.LockIntegrationWindowsParams) ([]string, error) {
	return f.lockObjectWindows(ObjectIntegration, p.OrgID, p.ObjectID, p.Now)
}

func (f *fakeStore) LockRouteWindows(_ context.Context, p dbgen.LockRouteWindowsParams) ([]string, error) {
	return f.lockObjectWindows(ObjectRoute, p.OrgID, p.ObjectID, p.Now)
}

func (f *fakeStore) LockTeamWindows(_ context.Context, p dbgen.LockTeamWindowsParams) ([]string, error) {
	return f.lockObjectWindows(ObjectTeam, p.OrgID, p.ObjectID, p.Now)
}

func (f *fakeStore) GetRetentionAuditLogDays(_ context.Context, org int64) (int64, error) {
	if err := f.fail["GetRetentionAuditLogDays"]; err != nil || org != orgID {
		return 0, cmp.Or(err, pgx.ErrNoRows)
	}
	return cmp.Or(f.retentionDays, 365), nil
}

func (f *fakeStore) DeleteEndedWindows(_ context.Context, p dbgen.DeleteEndedWindowsParams) (int64, error) {
	if err := f.fail["DeleteEndedWindows"]; err != nil {
		return 0, err
	}
	ended := slices.Clone(f.windows)
	ended = slices.DeleteFunc(ended, func(w *fakeWindow) bool {
		waiting := slices.ContainsFunc(f.updates, func(u dbgen.InsertWindowUpdateParams) bool {
			return u.MaintenanceWindowID == w.id
		})
		return p.OrgID != orgID || !w.p.EndsAt.Before(p.Cutoff) || !w.releasedAt.Valid || waiting
	})
	slices.SortFunc(ended, func(a, b *fakeWindow) int {
		return cmp.Or(a.p.EndsAt.Compare(b.p.EndsAt), cmp.Compare(a.id, b.id))
	})
	ended = ended[:min(len(ended), int(p.BatchSize))]
	for _, w := range ended {
		f.windows = slices.DeleteFunc(f.windows, func(x *fakeWindow) bool { return x == w })
		f.cascade(w.id)
	}
	return int64(len(ended)), nil
}

// timer is the claimed timer of kind of the window w, as the timer worker hands it to its handler.
func timer(w Window, kind string) timers.Timer {
	id := w.ID
	return timers.Timer{ID: 1, MaintenanceWindowID: &id, Kind: kind}
}

// TestTimersOfAWindow is C-34.FR-1 and FR-3: creating a window sets the timers of its start and its end, the start of
// a window opened from now due at once, and wakes the timer workers; a change of a planned window moves both, a change
// of an active one its end alone, a change of neither leaves them; closing a window removes them, and so does deleting
// a planned one, with the window; an ended window has none.
func TestTimersOfAWindow(t *testing.T) {
	s, store, c := newService(t)
	ctx := t.Context()
	planned, err := s.Create(ctx, byCI, input(ObjectRoute, routeDatabases, t0.Add(10*time.Minute),
		t0.Add(20*time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	got := store.timers[planned.ID]
	if len(got) != 2 || !got[TimerStart].Equal(t0.Add(10*time.Minute)) || !got[TimerEnd].Equal(t0.Add(20*time.Minute)) ||
		!slices.Equal(store.notified, []string{TimersChannel}) {
		t.Errorf("the timers of the planned window %v, woken %v", got, store.notified)
	}
	opened, err := s.Create(ctx, byCI, input(ObjectTeam, teamPayments, t0.Add(-time.Minute), t0.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	if got := store.timers[opened.ID]; !got[TimerStart].Equal(t0) || got[TimerStart].After(c.Now()) ||
		!got[TimerEnd].Equal(t0.Add(time.Hour)) {
		t.Errorf("the timers of the window opened from now %v", got)
	}

	moved, err := s.Update(ctx, byCI, planned.PublicID, nil, input(ObjectRoute, routeDatabases,
		t0.Add(30*time.Minute), t0.Add(50*time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	if got := store.timers[planned.ID]; len(got) != 2 || !got[TimerStart].Equal(moved.Start) ||
		!got[TimerEnd].Equal(moved.End) {
		t.Errorf("the timers of the moved planned window %v", got)
	}
	store.moments = nil
	in := input(ObjectRoute, routeDatabases, moved.Start, moved.End)
	in.Reason = str("upgrade")
	if _, err := s.Update(ctx, byCI, planned.PublicID, nil, in); err != nil || len(store.moments) != 0 {
		t.Errorf("a change of the reason alone wrote %v, %v", store.moments, err)
	}

	// The worker deleted the start of the active window once it fired; a change of its end moves the end alone.
	delete(store.timers[opened.ID], TimerStart)
	extended, err := s.Update(ctx, byCI, opened.PublicID, nil, input(ObjectTeam, teamPayments, opened.Start,
		t0.Add(2*time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	if got := store.timers[opened.ID]; len(got) != 1 || !got[TimerEnd].Equal(extended.End) {
		t.Errorf("the timers of the extended active window %v", got)
	}

	c.Advance(5 * time.Minute)
	if _, err := s.End(ctx, byResponder, opened.PublicID); err != nil {
		t.Fatal(err)
	}
	if got, ok := store.timers[opened.ID]; ok {
		t.Errorf("the closed window keeps its timers %v", got)
	}
	if err := s.Delete(ctx, byCI, planned.PublicID, nil); err != nil {
		t.Fatal(err)
	}
	if got, ok := store.timers[planned.ID]; ok || len(store.timers) != 0 {
		t.Errorf("the deleted window keeps its timers %v", got)
	}
}

// TestStartAndEnd is C-34.FR-1, FR-16 and AC-9 with a manual clock: the start handler leaves one keep_back row, with a
// NOTIFY, while the window is active at the business clock, and nothing for a start moved later, for a window closed
// meanwhile, for one deleted, for another Organization, nor a second row while one waits; the end handler, once the
// window has ended, locks it, stamps released_at under the lock, removes its timers and then leaves one release row
// window_ended with a NOTIFY, and nothing for an end moved later or a window already released.
func TestStartAndEnd(t *testing.T) {
	s, store, c := newService(t)
	ctx := t.Context()
	w, err := s.Create(ctx, byCI, input(ObjectRoute, routeDatabases, t0.Add(10*time.Minute), t0.Add(20*time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	fire := func(h timers.Handler, org int64, tm timers.Timer) {
		t.Helper()
		if after, err := h(ctx, nil, org, tm); after != nil || err != nil {
			t.Fatalf("fire %s = %v", tm.Kind, err)
		}
	}
	// A start whose window was moved later, still planned, changes nothing.
	fire(s.FireStart, orgID, timer(w, TimerStart))
	if len(store.updates) != 0 {
		t.Fatalf("a stale start queued %+v", store.updates)
	}
	c.Advance(10 * time.Minute)
	store.notified = nil
	fire(s.FireStart, orgID, timer(w, TimerStart))
	fire(s.FireStart, orgID, timer(w, TimerStart))
	if len(store.updates) != 1 || store.updates[0] != (dbgen.InsertWindowUpdateParams{OrgID: orgID,
		Kind: UpdateKeepBack, MaintenanceWindowID: w.ID, RequestedAt: c.Now()}) ||
		!slices.Equal(store.notified, []string{OpenGroupUpdatesChannel, OpenGroupUpdatesChannel}) {
		t.Errorf("at the start: %+v, woken %v", store.updates, store.notified)
	}
	// An end that fires while the window is still active, its end moved later, changes nothing.
	fire(s.FireEnd, orgID, timer(w, TimerEnd))
	if len(store.updates) != 1 || store.byID(w.ID).releasedAt.Valid {
		t.Errorf("a stale end: %+v", store.updates)
	}

	c.Advance(10 * time.Minute)
	store.moments = nil
	fire(s.FireEnd, orgID, timer(w, TimerEnd))
	end := c.Now()
	if len(store.updates) != 2 || store.updates[1] != (dbgen.InsertWindowUpdateParams{OrgID: orgID,
		Kind: UpdateRelease, MaintenanceWindowID: w.ID, Cause: pgtype.Text{String: CauseEnded, Valid: true},
		RequestedAt: end}) {
		t.Errorf("at the end: %+v", store.updates)
	}
	if r := store.byID(w.ID).releasedAt; !r.Valid || !r.Time.Equal(end) || store.timers[w.ID] != nil {
		t.Errorf("released at %v, timers %v", r, store.timers[w.ID])
	}
	if want := []string{"lock", "release", "delete timers", "insert " + UpdateRelease}; !slices.Equal(store.moments,
		want) {
		t.Errorf("the end ran %v, want %v", store.moments, want)
	}
	// Released once: a second end, and a start of a released window, change nothing.
	fire(s.FireEnd, orgID, timer(w, TimerEnd))
	if len(store.updates) != 2 {
		t.Errorf("a second end: %+v", store.updates)
	}

	// A start of a window closed meanwhile leaves no keep_back row.
	closed, err := s.Create(ctx, byCI, input(ObjectTeam, teamPayments, c.Now(), c.Now().Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.End(ctx, byCI, closed.PublicID); err != nil {
		t.Fatal(err)
	}
	fire(s.FireStart, orgID, timer(closed, TimerStart))
	fire(s.FireEnd, orgID, timer(closed, TimerEnd))
	kinds := map[string]int{}
	for _, u := range store.updates {
		if u.MaintenanceWindowID == closed.ID {
			kinds[u.Kind+":"+u.Cause.String]++
		}
	}
	if len(kinds) != 1 || kinds[UpdateRelease+":"+CauseClosed] != 1 {
		t.Errorf("the rows of the closed window %v", kinds)
	}

	// Another Organization, a timer without a window and a deleted window change nothing.
	before := len(store.updates)
	fire(s.FireStart, orgID+1, timer(w, TimerStart))
	fire(s.FireEnd, orgID, timers.Timer{Kind: TimerEnd})
	fire(s.FireEnd, orgID, timers.Timer{Kind: TimerEnd, MaintenanceWindowID: new(int64(999))})
	if len(store.updates) != before {
		t.Errorf("rows %+v", store.updates[before:])
	}
}

// TestUrgentPassesTurnedOnReleases is C-34.FR-9 and FR-16: turning urgent_passes on in an active window queues one
// release row window_changed in the transaction of the change, and again while that row waits inserts nothing; turning
// it off, or on in a planned window, queues none; a close then queues its own row window_closed.
func TestUrgentPassesTurnedOnReleases(t *testing.T) {
	s, store, c := newService(t)
	ctx := t.Context()
	w, err := s.Create(ctx, byCI, input(ObjectTeam, teamPayments, t0, t0.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	planned, err := s.Create(ctx, byCI, input(ObjectTeam, teamPayments, t0.Add(2*time.Hour), t0.Add(3*time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	c.Advance(time.Minute)
	set := func(id string, start, end time.Time, on bool) {
		t.Helper()
		in := input(ObjectTeam, teamPayments, start, end)
		in.UrgentPasses = &on
		if _, err := s.Update(ctx, byCI, id, nil, in); err != nil {
			t.Fatal(err)
		}
	}
	set(w.PublicID, w.Start, w.End, true)
	set(w.PublicID, w.Start, w.End, false)
	set(w.PublicID, w.Start, w.End, true)
	set(planned.PublicID, planned.Start, planned.End, true)
	if len(store.updates) != 1 || store.updates[0] != (dbgen.InsertWindowUpdateParams{OrgID: orgID,
		Kind: UpdateRelease, MaintenanceWindowID: w.ID, Cause: pgtype.Text{String: CauseChanged, Valid: true},
		RequestedAt: c.Now()}) || store.byID(w.ID).releasedAt.Valid {
		t.Errorf("rows %+v", store.updates)
	}
	if _, err := s.End(ctx, byCI, w.PublicID); err != nil {
		t.Fatal(err)
	}
	if len(store.updates) != 2 || store.updates[1].Cause.String != CauseClosed || !store.byID(w.ID).releasedAt.Valid {
		t.Errorf("after the close %+v", store.updates)
	}
}

// TestActiveEndMovedQueuesChange is C-34.FR-11 and FR-16: extending the end of an active window, or bringing it forward
// without ending it, queues one release row window_changed in the transaction of the change, at the time of the change
// the window records as its last, and a wake of the update workers, so that the Root messages of the Alert Groups it
// keeps back show the new end; another change while that row waits inserts nothing, since its batches read the window
// as it is then. A change of the reason alone and a change of a planned window's span queue none.
func TestActiveEndMovedQueuesChange(t *testing.T) {
	s, store, c := newService(t)
	ctx := t.Context()
	w, err := s.Create(ctx, byCI, input(ObjectTeam, teamPayments, t0, t0.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	planned, err := s.Create(ctx, byCI, input(ObjectTeam, teamPayments, t0.Add(2*time.Hour), t0.Add(3*time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	c.Advance(time.Minute)
	set := func(id string, start, end time.Time, reason string) Window {
		t.Helper()
		in := input(ObjectTeam, teamPayments, start, end)
		if reason != "" {
			in.Reason = str(reason)
		}
		got, err := s.Update(ctx, byCI, id, nil, in)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	set(w.PublicID, w.Start, w.End, "longer")
	set(planned.PublicID, planned.Start.Add(time.Hour), planned.End.Add(time.Hour), "")
	if len(store.updates) != 0 {
		t.Fatalf("rows %+v", store.updates)
	}
	store.notified = nil
	extended := set(w.PublicID, w.Start, w.End.Add(time.Hour), "")
	if len(store.updates) != 1 || store.updates[0] != (dbgen.InsertWindowUpdateParams{OrgID: orgID,
		Kind: UpdateRelease, MaintenanceWindowID: w.ID, Cause: pgtype.Text{String: CauseChanged, Valid: true},
		RequestedAt: c.Now()}) || store.byID(w.ID).releasedAt.Valid ||
		!slices.Contains(store.notified, OpenGroupUpdatesChannel) {
		t.Errorf("extended: rows %+v, woken %v", store.updates, store.notified)
	}
	c.Advance(time.Minute)
	set(w.PublicID, w.Start, t0.Add(30*time.Minute), "")
	if len(store.updates) != 1 || store.byID(w.ID).p.EndsAt.Equal(extended.End) {
		t.Errorf("brought forward while the row waits: rows %+v", store.updates)
	}
}

// TestCloseOnDelete is C-34.FR-3, FR-5 and AC-2: the cascade of a deleted Team, in the transaction of its deletion,
// closes its active window — its end and closed_at now, released_at stamped under its lock, its timers removed, a
// release row window_deleted — and deletes its planned one with its timers, each in the Audit log with a before/after
// diff, the actor and the Transport of the deletion; its ended window and the windows of another Team stay; another
// Organization is refused.
func TestCloseOnDelete(t *testing.T) {
	s, store, c := newService(t)
	ctx := t.Context()
	ended, err := s.Create(ctx, byCI, input(ObjectTeam, teamPayments, t0, t0.Add(5*time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	c.Advance(6 * time.Minute)
	now := c.Now()
	active, err := s.Create(ctx, byCI, input(ObjectTeam, teamPayments, now, now.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	planned, err := s.Create(ctx, byCI, input(ObjectTeam, teamPayments, now.Add(time.Hour), now.Add(2*time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.Create(ctx, byCI, input(ObjectTeam, teamAnalytics, now, now.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	c.Advance(time.Minute)
	now = c.Now()
	entries := len(store.entries)
	store.moments = nil
	if err := s.CloseOnDelete(ctx, nil, orgID, ObjectTeam, 1, byAdmin); err != nil {
		t.Fatal(err)
	}
	closed, err := s.Get(ctx, active.PublicID)
	if err != nil || closed.State != StateEnded || !closed.End.Equal(now) || closed.ClosedAt == nil ||
		!closed.ClosedAt.Equal(now) || !store.byID(active.ID).releasedAt.Time.Equal(now) ||
		store.timers[active.ID] != nil {
		t.Errorf("the active window %+v, %v; timers %v", closed, err, store.timers[active.ID])
	}
	if _, err := s.Get(ctx, planned.PublicID); !errors.Is(err, ErrNotFound) || store.timers[planned.ID] != nil {
		t.Errorf("the planned window = %v", err)
	}
	if got, err := s.Get(ctx, ended.PublicID); err != nil || !got.End.Equal(t0.Add(5*time.Minute)) ||
		got.ClosedAt != nil {
		t.Errorf("the ended window %+v, %v", got, err)
	}
	if got, err := s.Get(ctx, other.PublicID); err != nil || got.State != StateActive || len(store.timers[other.ID]) != 2 {
		t.Errorf("the window of analytics %+v, %v", got, err)
	}
	var rows []string
	for _, u := range store.updates {
		rows = append(rows, u.Kind+":"+u.Cause.String)
	}
	if len(store.updates) != 1 || store.updates[0].MaintenanceWindowID != active.ID ||
		!slices.Equal(rows, []string{UpdateRelease + ":" + CauseDeleted}) {
		t.Errorf("rows %v", rows)
	}
	if want := []string{"release", "delete timers", "insert " + UpdateRelease}; !slices.Equal(store.moments, want) {
		t.Errorf("the close ran %v, want %v", store.moments, want)
	}
	got := store.entries[entries:]
	if len(got) != 2 || got[0].Action != ActionUpdated || got[0].ResourcePublicID.String != active.PublicID ||
		got[0].ActorKind != "user" || got[0].ActorUserID.Int64 != 1 || got[0].Transport != "ui" ||
		got[1].Action != ActionDeleted || got[1].ResourcePublicID.String != planned.PublicID ||
		got[1].ActorUserID.Int64 != 1 || got[1].Transport != "ui" {
		t.Fatalf("entries %+v", got)
	}
	if diff := changes(t, got[0]); len(diff) != 2 || diff["/closed_at"][1] != now.Format(time.RFC3339) {
		t.Errorf("the close's diff %v", diff)
	}
	if diff := changes(t, got[1]); diff["/start"][0] != planned.Start.Format(time.RFC3339) ||
		diff["/start"][1] != nil {
		t.Errorf("the deletion's diff %v", diff)
	}
	// A second cascade finds nothing to close.
	if err := s.CloseOnDelete(ctx, nil, orgID, ObjectTeam, 1, byAdmin); err != nil || len(store.entries) != entries+2 {
		t.Errorf("again: %v, %d entries", err, len(store.entries)-entries)
	}
	if err := s.CloseOnDelete(ctx, nil, orgID+1, ObjectTeam, 1, byAdmin); err == nil {
		t.Error("the windows of another organization were closed")
	}
	// The windows of each type are read with the query of that type; an unknown type is refused.
	for _, objectType := range []string{ObjectIntegration, ObjectRoute} {
		if err := s.CloseOnDelete(ctx, nil, orgID, objectType, 1, byAdmin); err != nil {
			t.Errorf("the cascade of the %s: %v", objectType, err)
		}
	}
	if want := []string{ObjectTeam, ObjectTeam, ObjectIntegration, ObjectRoute}; !slices.Equal(store.locked, want) {
		t.Errorf("locked the windows of %v, want %v", store.locked, want)
	}
	if err := s.CloseOnDelete(ctx, nil, orgID, "rack", 1, byAdmin); err == nil {
		t.Error("the windows of an unknown object type were closed")
	}
}

// TestCloseOnDeleteFailures: a failed statement of the cascade fails the deletion of the object.
func TestCloseOnDeleteFailures(t *testing.T) {
	for _, name := range []string{"LockObjectWindows", "GetWindow", "UpdateWindow", "ReleaseWindow", "InsertAuditEntry",
		"DeleteWindow"} {
		s, store, _ := newService(t)
		start := t0
		if name == "DeleteWindow" {
			start = t0.Add(time.Hour)
		}
		if _, err := s.Create(t.Context(), byCI, input(ObjectRoute, routeDatabases, start,
			start.Add(time.Hour))); err != nil {
			t.Fatal(err)
		}
		store.fail[name] = errBoom
		if err := s.CloseOnDelete(t.Context(), nil, orgID, ObjectRoute, 1, byAdmin); !errors.Is(err, errBoom) {
			t.Errorf("%s failing = %v", name, err)
		}
	}
}

// TestMomentsFailures: a failed statement of a moment fails the change or the timer, which runs again.
func TestMomentsFailures(t *testing.T) {
	for _, name := range []string{"SetWindowTimer", "NotifyWorkers"} {
		s, store, _ := newService(t)
		store.fail[name] = errBoom
		if _, err := s.Create(t.Context(), byCI, input(ObjectTeam, teamPayments, t0, t0.Add(time.Hour))); !errors.Is(err,
			errBoom) {
			t.Errorf("create with %s failing = %v", name, err)
		}
	}
	// Each operation on a window of its own: the fake commits what ran before a failure.
	ops := map[string]func(s *Service, c *clock.Manual, w Window) error{
		"close": func(s *Service, _ *clock.Manual, w Window) error {
			_, err := s.End(t.Context(), byCI, w.PublicID)
			return err
		},
		"start": func(s *Service, _ *clock.Manual, w Window) error {
			_, err := s.FireStart(t.Context(), nil, orgID, timer(w, TimerStart))
			return err
		},
		"end": func(s *Service, c *clock.Manual, w Window) error {
			c.Advance(time.Hour)
			_, err := s.FireEnd(t.Context(), nil, orgID, timer(w, TimerEnd))
			return err
		},
	}
	for name, failing := range map[string][]string{"ReleaseWindow": {"close", "end"},
		"DeleteWindowTimers": {"close", "end"}, "InsertWindowUpdate": {"close", "start", "end"},
		"NotifyWorkers": {"close", "start", "end"}, "LockWindowByID": {"start", "end"}} {
		for _, op := range failing {
			s, store, c := newService(t)
			w, err := s.Create(t.Context(), byCI, input(ObjectTeam, teamPayments, t0, t0.Add(time.Hour)))
			if err != nil {
				t.Fatal(err)
			}
			store.fail[name] = errBoom
			if err := ops[op](s, c, w); !errors.Is(err, errBoom) {
				t.Errorf("%s with %s failing = %v", op, name, err)
			}
		}
	}
	s, store, c := newService(t)
	w, err := s.Create(t.Context(), byCI, input(ObjectTeam, teamPayments, t0, t0.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	c.Advance(time.Minute)
	for _, name := range []string{"SetWindowTimer", "InsertWindowUpdate"} {
		store.fail[name] = errBoom
		in := input(ObjectTeam, teamPayments, w.Start, t0.Add(2*time.Hour))
		if name == "InsertWindowUpdate" {
			in = input(ObjectTeam, teamPayments, w.Start, w.End)
			in.UrgentPasses = yes()
		}
		if _, err := s.Update(t.Context(), byCI, w.PublicID, nil, in); !errors.Is(err, errBoom) {
			t.Errorf("update with %s failing = %v", name, err)
		}
		delete(store.fail, name)
	}
}

// TestPruneEnded is C-34.FR-3: the retention deletes, in batches, the windows that ended longer than
// retention.audit_log before now and whose release is done, with their timers, keeps a window whose release row still
// waits or whose release was never queued until it is done, keeps the others, and a second run deletes nothing.
func TestPruneEnded(t *testing.T) {
	s, store, _ := newService(t)
	add := func(id int64, end time.Time, released bool) *fakeWindow {
		w := &fakeWindow{id: id, p: dbgen.InsertWindowParams{PublicID: "MW", ObjectType: ObjectTeam,
			TeamID: pgtype.Int8{Int64: 1, Valid: true}, StartsAt: end.Add(-time.Hour), EndsAt: end},
			releasedAt: pgtype.Timestamptz{Time: end, Valid: released}}
		store.windows = append(store.windows, w)
		return w
	}
	for i := range int64(RetentionBatch + 2) {
		add(i+1, t0.Add(-400*24*time.Hour+time.Duration(i)*time.Second), true)
	}
	unreleased := add(4000, t0.Add(-400*24*time.Hour), false)
	add(5000, t0.Add(-364*24*time.Hour), true)
	add(5001, t0.Add(time.Hour), false)
	store.updates = []dbgen.InsertWindowUpdateParams{{Kind: UpdateRelease, MaintenanceWindowID: 1}}
	n, err := s.PruneEnded(t.Context(), t0)
	if err != nil || n != RetentionBatch+1 || len(store.windows) != 4 || store.byID(1) == nil ||
		store.byID(4000) == nil || len(store.updates) != 1 {
		t.Errorf("pruned %d, %v; %d windows and %+v left", n, err, len(store.windows), store.updates)
	}
	if n, err := s.PruneEnded(t.Context(), t0); n != 0 || err != nil {
		t.Errorf("again %d, %v", n, err)
	}
	// Once its release row is done, and once its release is queued, each goes.
	store.updates = nil
	unreleased.releasedAt = pgtype.Timestamptz{Time: t0, Valid: true}
	if n, err := s.PruneEnded(t.Context(), t0); n != 2 || err != nil || len(store.windows) != 2 {
		t.Errorf("the released windows %d, %v; %d windows left", n, err, len(store.windows))
	}
	store.retentionDays = 30
	if n, err := s.PruneEnded(t.Context(), t0); n != 1 || err != nil || len(store.windows) != 1 {
		t.Errorf("a shorter retention %d, %v", n, err)
	}
	for _, name := range []string{"GetRetentionAuditLogDays", "DeleteEndedWindows"} {
		store.fail[name] = errBoom
		if _, err := s.PruneEnded(t.Context(), t0); !errors.Is(err, errBoom) {
			t.Errorf("%s failing = %v", name, err)
		}
		delete(store.fail, name)
	}
}

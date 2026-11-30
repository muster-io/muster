// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package maintenance

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	auditdb "github.com/muster-io/muster/internal/audit/dbgen"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/maintenance/dbgen"
)

const orgID = 7

var t0 = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// The objects of the fake Organization.
const (
	integrationAM      = "NT0000000000AM"
	integrationMuster  = "NT0000000000MS"
	integrationGone    = "NT0000000000GN"
	routeDatabases     = "RT0000000000DB"
	teamPayments       = "TM0000000000PA"
	teamAnalytics      = "TM0000000000AN"
	userAdminPublic    = "SR0000000000AD"
	userResponder      = "SR0000000000RS"
	serviceAccountCI   = "SA0000000000C1"
	serviceAccountName = "ci"
)

var (
	byAdmin     = Requester{Actor: audit.User(1, userAdminPublic), Transport: audit.TransportUI}
	byResponder = Requester{Actor: audit.User(2, userResponder).Via(21, "laptop"), Transport: audit.TransportAPI}
	byCI        = Requester{Actor: audit.ServiceAccount(3, serviceAccountCI).Via(31, "pipeline"),
		Transport: audit.TransportAPI}
)

type fakeObject struct {
	id               int64
	publicID, name   string
	builtin, deleted bool
	objectType       string
}

type fakeWindow struct {
	p          dbgen.InsertWindowParams
	id         int64
	closedAt   pgtype.Timestamptz
	releasedAt pgtype.Timestamptz
	version    int64
}

// fakeStore stands for PostgreSQL: the objects, the people, the windows, the Audit log and the hints.
type fakeStore struct {
	objects []fakeObject
	windows []*fakeWindow
	nextID  int64
	entries []auditdb.InsertAuditEntryParams
	hints   []db.Hint
	fail    map[string]error
	// activePageSizes are the page sizes the reads of active windows asked for.
	activePageSizes []int32
	// onLock runs once a window is locked, as a concurrent change that held the lock would have finished by then.
	onLock func()
	// timers are the timer rows of the windows by window id and kind, at their deadlines (timers.go).
	timers map[int64]map[string]time.Time
	// updates are the work rows of open_group_updates, in the order inserted, and notified the channels woken.
	updates  []dbgen.InsertWindowUpdateParams
	notified []string
	// moments are the statements of the moments of the windows in the order they ran, and retentionDays is
	// retention.audit_log, 365 when 0.
	moments       []string
	retentionDays int64
	// locked are the object types whose windows a cascade locked, in order.
	locked []string
}

func newFakeStore() *fakeStore {
	return &fakeStore{fail: map[string]error{}, objects: []fakeObject{
		{id: 1, publicID: integrationAM, name: "am-prod", objectType: ObjectIntegration},
		{id: 2, publicID: integrationMuster, name: "Muster", builtin: true, objectType: ObjectIntegration},
		{id: 3, publicID: integrationGone, name: "am-old", deleted: true, objectType: ObjectIntegration},
		{id: 1, publicID: routeDatabases, name: "Databases", objectType: ObjectRoute},
		{id: 1, publicID: teamPayments, name: "payments", objectType: ObjectTeam},
		{id: 2, publicID: teamAnalytics, name: "analytics", objectType: ObjectTeam},
	}}
}

func (f *fakeStore) InTx(_ context.Context, fn func(Queries) error) error {
	if err := f.fail["InTx"]; err != nil {
		return err
	}
	return fn(f)
}

func (f *fakeStore) object(objectType string, id int64) fakeObject {
	for _, o := range f.objects {
		if o.objectType == objectType && o.id == id {
			return o
		}
	}
	return fakeObject{}
}

func (f *fakeStore) row(w *fakeWindow) dbgen.ListWindowsRow {
	id := w.p.IntegrationID
	if w.p.RouteID.Valid {
		id = w.p.RouteID
	}
	if w.p.TeamID.Valid {
		id = w.p.TeamID
	}
	o := f.object(w.p.ObjectType, id.Int64)
	r := dbgen.ListWindowsRow{ID: w.id, PublicID: w.p.PublicID, ObjectType: w.p.ObjectType, StartsAt: w.p.StartsAt,
		EndsAt: w.p.EndsAt, Reason: w.p.Reason, UrgentPasses: w.p.UrgentPasses, CreatedAt: w.p.Now,
		ClosedAt: w.closedAt, Version: w.version, ObjectPublicID: o.publicID, ObjectName: o.name}
	text := func(s string) pgtype.Text { return pgtype.Text{String: s, Valid: true} }
	if w.p.CreatedByUserID.Valid {
		r.ByUserPublicID, r.ByUserName, r.ByUserLogin, r.ByUserStatus = text(userResponder), text("Petr"),
			text("petr"), text("active")
	} else {
		r.ByServiceAccountPublicID, r.ByServiceAccountName, r.ByServiceAccountStatus = text(serviceAccountCI),
			text(serviceAccountName), text("active")
	}
	return r
}

func (f *fakeStore) ListWindows(_ context.Context, p dbgen.ListWindowsParams) ([]dbgen.ListWindowsRow, error) {
	if err := f.fail["ListWindows"]; err != nil {
		return nil, err
	}
	var out []dbgen.ListWindowsRow
	for _, w := range f.windows {
		r := f.row(w)
		state := StateAt(r.StartsAt, r.EndsAt, r.ClosedAt.Valid, p.Now)
		switch {
		case p.OrgID != orgID,
			p.ObjectType.Valid && r.ObjectType != p.ObjectType.String,
			!objectMatches(r, p.IntegrationPublicID, p.RoutePublicID, p.TeamPublicID),
			p.State.Valid && state != p.State.String,
			p.AfterID.Valid && cmp.Or(r.StartsAt.Compare(p.AfterStart.Time), cmp.Compare(r.ID, p.AfterID.Int64)) >= 0:
			continue
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b dbgen.ListWindowsRow) int {
		return cmp.Or(b.StartsAt.Compare(a.StartsAt), cmp.Compare(b.ID, a.ID))
	})
	return out[:min(len(out), int(p.PageSize))], nil
}

// objectMatches is the filter of the queries by one object: each public_id given is resolved in the table of its type
// only, so a window matches when it is of that type and names that object.
func objectMatches(r dbgen.ListWindowsRow, integration, route, team pgtype.Text) bool {
	for _, f := range []struct {
		objectType string
		id         pgtype.Text
	}{{ObjectIntegration, integration}, {ObjectRoute, route}, {ObjectTeam, team}} {
		if f.id.Valid && (r.ObjectType != f.objectType || r.ObjectPublicID != f.id.String) {
			return false
		}
	}
	return true
}

func (f *fakeStore) ListActiveWindows(_ context.Context, p dbgen.ListActiveWindowsParams) (
	[]dbgen.ListActiveWindowsRow, error) {
	if err := f.fail["ListActiveWindows"]; err != nil {
		return nil, err
	}
	f.activePageSizes = append(f.activePageSizes, p.PageSize)
	var out []dbgen.ListActiveWindowsRow
	for _, w := range f.windows {
		r := f.row(w)
		if p.OrgID != orgID || StateAt(r.StartsAt, r.EndsAt, r.ClosedAt.Valid, p.Now) != StateActive ||
			!objectMatches(r, p.IntegrationPublicID, p.RoutePublicID, p.TeamPublicID) {
			continue
		}
		out = append(out, dbgen.ListActiveWindowsRow(r))
	}
	slices.SortFunc(out, func(a, b dbgen.ListActiveWindowsRow) int {
		return cmp.Or(a.StartsAt.Compare(b.StartsAt), cmp.Compare(a.ID, b.ID))
	})
	return out[:min(len(out), int(p.PageSize))], nil
}

func (f *fakeStore) find(publicID string) *fakeWindow {
	for _, w := range f.windows {
		if w.p.PublicID == publicID {
			return w
		}
	}
	return nil
}

func (f *fakeStore) GetWindow(_ context.Context, p dbgen.GetWindowParams) (dbgen.GetWindowRow, error) {
	if err := f.fail["GetWindow"]; err != nil {
		return dbgen.GetWindowRow{}, err
	}
	w := f.find(p.PublicID)
	if w == nil || p.OrgID != orgID {
		return dbgen.GetWindowRow{}, pgx.ErrNoRows
	}
	return dbgen.GetWindowRow(f.row(w)), nil
}

func (f *fakeStore) LockWindow(_ context.Context, p dbgen.LockWindowParams) (int64, error) {
	if err := f.fail["LockWindow"]; err != nil {
		return 0, err
	}
	w := f.find(p.PublicID)
	if w == nil || p.OrgID != orgID {
		return 0, pgx.ErrNoRows
	}
	if f.onLock != nil {
		f.onLock()
	}
	return w.id, nil
}

func (f *fakeStore) InsertWindow(_ context.Context, p dbgen.InsertWindowParams) error {
	if err := f.fail["InsertWindow"]; err != nil {
		return err
	}
	if !p.EndsAt.After(p.StartsAt) || p.CreatedByUserID.Valid == p.CreatedByServiceAccountID.Valid {
		return errors.New("a CHECK refused the window")
	}
	f.nextID++
	f.windows = append(f.windows, &fakeWindow{p: p, id: f.nextID, version: 1})
	return nil
}

func (f *fakeStore) UpdateWindow(_ context.Context, p dbgen.UpdateWindowParams) error {
	if err := f.fail["UpdateWindow"]; err != nil {
		return err
	}
	if !p.EndsAt.After(p.StartsAt) {
		return errors.New("maintenance_windows_span_check")
	}
	for _, w := range f.windows {
		if w.id == p.ID && p.OrgID == orgID {
			w.p.StartsAt, w.p.EndsAt, w.p.Reason, w.p.UrgentPasses = p.StartsAt, p.EndsAt, p.Reason, p.UrgentPasses
			w.closedAt = p.ClosedAt
			w.version++
		}
	}
	return nil
}

func (f *fakeStore) DeleteWindow(_ context.Context, p dbgen.DeleteWindowParams) error {
	if err := f.fail["DeleteWindow"]; err != nil {
		return err
	}
	f.windows = slices.DeleteFunc(f.windows, func(w *fakeWindow) bool { return w.id == p.ID && p.OrgID == orgID })
	f.cascade(p.ID)
	return nil
}

func (f *fakeStore) lockObject(objectType, publicID string) (fakeObject, error) {
	if err := f.fail["Lock"+objectType]; err != nil {
		return fakeObject{}, err
	}
	for _, o := range f.objects {
		if o.objectType == objectType && o.publicID == publicID && !o.deleted {
			return o, nil
		}
	}
	return fakeObject{}, pgx.ErrNoRows
}

func (f *fakeStore) LockIntegration(_ context.Context, p dbgen.LockIntegrationParams) (dbgen.LockIntegrationRow,
	error) {
	o, err := f.lockObject(ObjectIntegration, p.PublicID)
	return dbgen.LockIntegrationRow{ID: o.id, PublicID: o.publicID, Name: o.name, Builtin: o.builtin}, err
}

func (f *fakeStore) LockRoute(_ context.Context, p dbgen.LockRouteParams) (dbgen.LockRouteRow, error) {
	o, err := f.lockObject(ObjectRoute, p.PublicID)
	return dbgen.LockRouteRow{ID: o.id, PublicID: o.publicID, Name: o.name}, err
}

func (f *fakeStore) LockTeam(_ context.Context, p dbgen.LockTeamParams) (dbgen.LockTeamRow, error) {
	o, err := f.lockObject(ObjectTeam, p.PublicID)
	return dbgen.LockTeamRow{ID: o.id, PublicID: o.publicID, Name: o.name}, err
}

func (f *fakeStore) InsertAuditEntry(_ context.Context, p auditdb.InsertAuditEntryParams) error {
	if err := f.fail["InsertAuditEntry"]; err != nil {
		return err
	}
	f.entries = append(f.entries, p)
	return nil
}

func (f *fakeStore) Notify(_ context.Context, h db.Hint) error {
	if err := f.fail["Notify"]; err != nil {
		return err
	}
	f.hints = append(f.hints, h)
	return nil
}

func newService(t *testing.T) (*Service, *fakeStore, *clock.Manual) {
	t.Helper()
	c := clock.NewManual(t0)
	store := newFakeStore()
	return New(Config{OrgID: orgID, Store: store, Business: c,
		Audit: audit.NewWriter(logging.New(io.Discard, logging.LevelInfo), c)}), store, c
}

func input(objectType, objectID string, start, end time.Time) Input {
	return Input{Object: ObjectInput{Type: objectType, ID: objectID}, Start: start, End: end}
}

func fieldError(t *testing.T, err error, pointer, code string) {
	t.Helper()
	f, ok := errors.AsType[*FieldError](err)
	if !ok || f.Pointer != pointer || f.Code != code || f.Detail == "" {
		t.Errorf("got %v, want a FieldError %s at %s", err, code, pointer)
	}
}

func changes(t *testing.T, e auditdb.InsertAuditEntryParams) map[string][2]any {
	t.Helper()
	var diff []audit.Change
	if err := json.Unmarshal(e.Diff, &diff); err != nil {
		t.Fatal(err)
	}
	out := map[string][2]any{}
	for _, c := range diff {
		out[c.Pointer] = [2]any{c.Before, c.After}
	}
	return out
}

func str(s string) *string { return &s }

func yes() *bool { b := true; return &b }

// TestServiceAccountOpensAndResponderCloses is C-34.AC-1 and C-34.FR-2, FR-5 in the package: a Service account opens a
// window on the Team payments from now — its start, given a minute ago, is the business clock's now — and a Responder
// who is not in the Team closes it early, with no check of who is in the Team; the Audit log records
// maintenance_window.created and maintenance_window.updated with their diffs, the actors with their tokens and the
// Transports, and the Team's live hint announces each change.
func TestServiceAccountOpensAndResponderCloses(t *testing.T) {
	s, store, c := newService(t)
	w, err := s.Create(t.Context(), byCI, Input{Object: ObjectInput{Type: ObjectTeam, ID: strings.ToLower(teamPayments)},
		Start: t0.Add(-time.Minute), End: t0.Add(30 * time.Minute), Reason: str("deploy")})
	if err != nil {
		t.Fatal(err)
	}
	if w.State != StateActive || !w.Start.Equal(t0) || !w.End.Equal(t0.Add(30*time.Minute)) || w.Reason != "deploy" ||
		w.UrgentPasses || w.Object != (Object{Type: ObjectTeam, PublicID: teamPayments, Name: "payments"}) ||
		w.CreatedBy.Kind != "service_account" || w.CreatedBy.PublicID != serviceAccountCI || w.CreatedBy.Deactivated ||
		w.KeptBackCount != 0 || w.Version != 1 || w.ClosedAt != nil || !strings.HasPrefix(w.PublicID, "MW") {
		t.Fatalf("created %+v", w)
	}
	c.Advance(10 * time.Minute)
	closed, err := s.End(t.Context(), byResponder, w.PublicID)
	if err != nil {
		t.Fatal(err)
	}
	now := t0.Add(10 * time.Minute)
	if closed.State != StateEnded || !closed.End.Equal(now) || closed.ClosedAt == nil || !closed.ClosedAt.Equal(now) ||
		closed.Version != 2 {
		t.Errorf("closed %+v", closed)
	}
	if len(store.entries) != 2 {
		t.Fatalf("%d audit entries", len(store.entries))
	}
	created, updated := store.entries[0], store.entries[1]
	if created.Action != ActionCreated || created.ActorKind != "service_account" ||
		created.ActorServiceAccountID.Int64 != 3 || created.TokenName.String != "pipeline" ||
		created.Transport != "api" || created.ResourceType.String != ResourceWindow ||
		created.ResourcePublicID.String != w.PublicID || created.ResourceName.String != "payments" {
		t.Errorf("created entry %+v", created)
	}
	got := changes(t, created)
	if len(got) != 5 || got["/object/type"][1] != "team" || got["/object/id"][1] != teamPayments ||
		got["/reason"][1] != "deploy" || got["/start"][1] != t0.Format(time.RFC3339) ||
		got["/end"][1] != t0.Add(30*time.Minute).Format(time.RFC3339) {
		t.Errorf("created diff %v", got)
	}
	if updated.Action != ActionUpdated || updated.ActorKind != "user" || updated.ActorUserID.Int64 != 2 ||
		updated.TokenName.String != "laptop" || updated.Transport != "api" {
		t.Errorf("updated entry %+v", updated)
	}
	got = changes(t, updated)
	if len(got) != 2 || got["/end"] != [2]any{t0.Add(30 * time.Minute).Format(time.RFC3339), now.Format(time.RFC3339)} ||
		got["/closed_at"] != [2]any{nil, now.Format(time.RFC3339)} {
		t.Errorf("updated diff %v", got)
	}
	var details map[string]any
	_ = json.Unmarshal(updated.Details, &details)
	if details["object_type"] != "team" || details["object_id"] != teamPayments || details["object_name"] != "payments" {
		t.Errorf("details %v", details)
	}
	want := db.Hint{OrgID: orgID, Type: "team", ID: teamPayments}
	if len(store.hints) != 2 || store.hints[0] != want || store.hints[1] != want {
		t.Errorf("hints %v", store.hints)
	}
}

// TestTimesAreRFC3339InAndUTCOut is C-34.FR-4 in the package: a start and an end with an offset name the same instants
// as in UTC, and the window reads them in UTC.
func TestTimesAreRFC3339InAndUTCOut(t *testing.T) {
	s, _, _ := newService(t)
	moscow := time.FixedZone("+03:00", 3*60*60)
	start := t0.Add(24 * time.Hour).In(moscow)
	w, err := s.Create(t.Context(), byAdmin, input(ObjectRoute, routeDatabases, start, start.Add(2*time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	if w.Start.Location() != time.UTC || w.End.Location() != time.UTC || !w.Start.Equal(t0.Add(24*time.Hour)) ||
		w.Start.Format(time.RFC3339) != t0.Add(24*time.Hour).Format(time.RFC3339) || w.State != StatePlanned {
		t.Errorf("window %+v", w)
	}
}

// TestCreateRefusals is C-34.FR-3 and C-34.AC-1 in the package: an end that is not after the start or in the past, a
// planned start in the past, a window longer than 7 days or starting more than 90 days ahead, the built-in "Muster"
// Integration, an object that does not exist or is deleted, a reason that is too long and an actor that is not a
// person or a Service account are refused, each at its field, and nothing is written.
func TestCreateRefusals(t *testing.T) {
	s, store, _ := newService(t)
	day := 24 * time.Hour
	for _, c := range []struct {
		name          string
		in            Input
		pointer, code string
	}{
		{"end before start", input(ObjectTeam, teamPayments, t0.Add(time.Hour), t0.Add(time.Minute)), "/end",
			CodeOutOfRange},
		{"end equal to start", input(ObjectTeam, teamPayments, t0.Add(time.Hour), t0.Add(time.Hour)), "/end",
			CodeOutOfRange},
		{"end in the past", input(ObjectTeam, teamPayments, t0.Add(-2*time.Minute), t0.Add(-time.Minute)), "/end",
			CodeOutOfRange},
		{"planned start in the past", input(ObjectTeam, teamPayments, t0.Add(-StartGrace-time.Second),
			t0.Add(time.Hour)), "/start", CodeOutOfRange},
		{"8 days", input(ObjectTeam, teamPayments, t0, t0.Add(8*day)), "/end", CodeOutOfRange},
		{"over 7 days planned", input(ObjectTeam, teamPayments, t0.Add(day), t0.Add(8*day+time.Second)), "/end",
			CodeOutOfRange},
		{"91 days ahead", input(ObjectTeam, teamPayments, t0.Add(91*day), t0.Add(91*day+time.Hour)), "/start",
			CodeOutOfRange},
		{"built-in Integration", input(ObjectIntegration, integrationMuster, t0, t0.Add(time.Hour)), "/object/id",
			CodeObjectBuiltin},
		{"deleted Integration", input(ObjectIntegration, integrationGone, t0, t0.Add(time.Hour)), "/object/id",
			CodeUnknownID},
		{"no such Route", input(ObjectRoute, "RT0000000000ZZ", t0, t0.Add(time.Hour)), "/object/id", CodeUnknownID},
		{"a Team id for a Route", input(ObjectRoute, teamPayments, t0, t0.Add(time.Hour)), "/object/id",
			CodeUnknownID},
		{"not an id", input(ObjectTeam, "payments", t0, t0.Add(time.Hour)), "/object/id", CodeUnknownID},
		{"reason too long", Input{Object: ObjectInput{Type: ObjectTeam, ID: teamPayments}, Start: t0,
			End: t0.Add(time.Hour), Reason: str(strings.Repeat("я", MaxReasonLength+1))}, "/reason", CodeTooLong},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := s.Create(t.Context(), byAdmin, c.in)
			fieldError(t, err, c.pointer, c.code)
		})
	}
	if _, err := s.Create(t.Context(), Requester{Actor: audit.System, Transport: audit.TransportSystem},
		input(ObjectTeam, teamPayments, t0, t0.Add(time.Hour))); err == nil {
		t.Error("Muster opened a window")
	}
	if len(store.windows) != 0 || len(store.entries) != 0 || len(store.hints) != 0 {
		t.Errorf("refusals wrote %d windows, %d entries, %d hints", len(store.windows), len(store.entries),
			len(store.hints))
	}
	// The limits themselves are allowed: exactly 7 days long, starting exactly 90 days ahead.
	if _, err := s.Create(t.Context(), byAdmin, input(ObjectIntegration, integrationAM, t0.Add(90*day),
		t0.Add(97*day))); err != nil {
		t.Errorf("a window at the limits: %v", err)
	}
}

// TestStateFollowsTheBusinessClock is C-34.FR-1 in the package: a planned window reads active once the business clock
// passes its start and ended once it passes its end, with no timer, in its read and in the filter of the list.
func TestStateFollowsTheBusinessClock(t *testing.T) {
	s, _, c := newService(t)
	w, err := s.Create(t.Context(), byAdmin, input(ObjectRoute, routeDatabases, t0.Add(10*time.Minute),
		t0.Add(20*time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		advance time.Duration
		want    string
	}{{0, StatePlanned}, {10*time.Minute - time.Microsecond, StatePlanned}, {time.Microsecond, StateActive},
		{10*time.Minute - time.Microsecond, StateActive}, {time.Microsecond, StateEnded}} {
		c.Advance(step.advance)
		got, err := s.Get(t.Context(), w.PublicID)
		if err != nil || got.State != step.want {
			t.Errorf("at %s: state %q, %v; want %s", c.Now().Format(time.RFC3339Nano), got.State, err, step.want)
		}
		page, err := s.List(t.Context(), ListFilter{State: step.want})
		if err != nil || len(page.Windows) != 1 {
			t.Errorf("at %s: %d windows %s, %v", c.Now().Format(time.RFC3339Nano), len(page.Windows), step.want, err)
		}
	}
}

// TestPlannedWindowChangesInEveryFieldAndIsDeleted is C-34.FR-3 and C-34.AC-2 in the package: a planned window changes
// its start, its end, its reason and urgent_passes with If-Match, a stale version is refused, a change that changes
// nothing keeps the version, the object never changes, and the window is deleted, each in the Audit log.
func TestPlannedWindowChangesInEveryFieldAndIsDeleted(t *testing.T) {
	s, store, _ := newService(t)
	start := t0.Add(48 * time.Hour)
	w, err := s.Create(t.Context(), byAdmin, input(ObjectIntegration, integrationAM, start, start.Add(2*time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	in := Input{Object: ObjectInput{Type: ObjectIntegration, ID: integrationAM}, Start: start.Add(time.Hour),
		End: start.Add(4 * time.Hour), Reason: str("upgrade"), UrgentPasses: yes()}
	stale := int64(9)
	if _, err := s.Update(t.Context(), byAdmin, w.PublicID, &stale, in); !errors.Is(err, ErrVersionMismatch) {
		t.Errorf("stale If-Match: %v", err)
	}
	v := w.Version
	got, err := s.Update(t.Context(), byResponder, w.PublicID, &v, in)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Start.Equal(start.Add(time.Hour)) || !got.End.Equal(start.Add(4*time.Hour)) || got.Reason != "upgrade" ||
		!got.UrgentPasses || got.Version != 2 || got.State != StatePlanned {
		t.Errorf("updated %+v", got)
	}
	if diff := changes(t, store.entries[1]); store.entries[1].Action != ActionUpdated || len(diff) != 4 ||
		diff["/urgent_passes"] != [2]any{false, true} || diff["/reason"] != [2]any{"", "upgrade"} {
		t.Errorf("updated entry %s %v", store.entries[1].Action, diff)
	}
	again, err := s.Update(t.Context(), byResponder, w.PublicID, nil, Input{Object: in.Object,
		Start: in.Start.In(time.FixedZone("x", 3600)), End: in.End})
	if err != nil || again.Version != 2 || len(store.entries) != 2 {
		t.Errorf("a change that changes nothing: version %d, %v, %d entries", again.Version, err, len(store.entries))
	}
	_, err = s.Update(t.Context(), byAdmin, w.PublicID, nil, Input{Object: ObjectInput{Type: ObjectRoute,
		ID: routeDatabases}, Start: in.Start, End: in.End})
	fieldError(t, err, "/object/type", CodeUnsupported)
	_, err = s.Update(t.Context(), byAdmin, w.PublicID, nil, Input{Object: ObjectInput{Type: ObjectIntegration,
		ID: integrationGone}, Start: in.Start, End: in.End})
	fieldError(t, err, "/object/id", CodeUnsupported)
	_, err = s.Update(t.Context(), byAdmin, w.PublicID, nil, Input{Object: in.Object, Start: t0.Add(-time.Hour),
		End: in.End})
	fieldError(t, err, "/start", CodeOutOfRange)
	_, err = s.Update(t.Context(), byAdmin, w.PublicID, nil, Input{Object: in.Object, Start: in.Start,
		End: in.Start.Add(8 * 24 * time.Hour)})
	fieldError(t, err, "/end", CodeOutOfRange)
	_, err = s.Update(t.Context(), byAdmin, w.PublicID, nil, Input{Object: in.Object, Start: in.Start, End: in.End,
		Reason: str(strings.Repeat("x", MaxReasonLength+1))})
	fieldError(t, err, "/reason", CodeTooLong)
	if _, err := s.End(t.Context(), byAdmin, w.PublicID); !errors.Is(err, ErrNotStarted) {
		t.Errorf("close of a planned window: %v", err)
	}
	if err := s.Delete(t.Context(), byAdmin, w.PublicID, &stale); !errors.Is(err, ErrVersionMismatch) {
		t.Errorf("stale delete: %v", err)
	}
	v = 2
	if err := s.Delete(t.Context(), byAdmin, w.PublicID, &v); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(t.Context(), w.PublicID); !errors.Is(err, ErrNotFound) {
		t.Errorf("read after delete: %v", err)
	}
	last := store.entries[len(store.entries)-1]
	if diff := changes(t, last); last.Action != ActionDeleted || diff["/reason"] != [2]any{"upgrade", nil} ||
		diff["/object/id"] != [2]any{integrationAM, nil} {
		t.Errorf("deleted entry %s %v", last.Action, diff)
	}
	if len(store.hints) != 3 || store.hints[2] != (db.Hint{OrgID: orgID, Type: "integration", ID: integrationAM}) {
		t.Errorf("hints %v", store.hints)
	}
}

// TestPlannedWindowMovedToNowStartsNow: a planned window whose new start is now, within StartGrace, starts at the
// business clock's now and reads active.
func TestPlannedWindowMovedToNowStartsNow(t *testing.T) {
	s, _, _ := newService(t)
	w, err := s.Create(t.Context(), byAdmin, input(ObjectTeam, teamAnalytics, t0.Add(time.Hour), t0.Add(2*time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Update(t.Context(), byAdmin, w.PublicID, nil, input(ObjectTeam, teamAnalytics,
		t0.Add(-time.Minute), t0.Add(2*time.Hour)))
	if err != nil || !got.Start.Equal(t0) || got.State != StateActive {
		t.Errorf("moved to now: %+v, %v", got, err)
	}
}

// TestActiveWindowChangesOnlyItsEndReasonAndUrgentPasses is C-34.FR-3 and C-34.AC-2 in the package: an active window
// changes its end, its reason and urgent_passes; a change of its start is refused at /start, an end in the past or
// beyond 7 days at /end; it is refused deletion with ErrActive and closed instead, which sets its end to now.
func TestActiveWindowChangesOnlyItsEndReasonAndUrgentPasses(t *testing.T) {
	s, store, c := newService(t)
	w, err := s.Create(t.Context(), byAdmin, input(ObjectRoute, routeDatabases, t0, t0.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	c.Advance(5 * time.Minute)
	_, err = s.Update(t.Context(), byAdmin, w.PublicID, nil, input(ObjectRoute, routeDatabases, t0.Add(time.Minute),
		t0.Add(time.Hour)))
	fieldError(t, err, "/start", CodeUnsupported)
	_, err = s.Update(t.Context(), byAdmin, w.PublicID, nil, input(ObjectRoute, routeDatabases, t0,
		t0.Add(4*time.Minute)))
	fieldError(t, err, "/end", CodeOutOfRange)
	_, err = s.Update(t.Context(), byAdmin, w.PublicID, nil, input(ObjectRoute, routeDatabases, t0,
		t0.Add(7*24*time.Hour+time.Second)))
	fieldError(t, err, "/end", CodeOutOfRange)
	got, err := s.Update(t.Context(), byAdmin, w.PublicID, nil, Input{Object: ObjectInput{Type: ObjectRoute,
		ID: routeDatabases}, Start: t0, End: t0.Add(3 * time.Hour), Reason: str("longer"), UrgentPasses: yes()})
	if err != nil || !got.Start.Equal(t0) || !got.End.Equal(t0.Add(3*time.Hour)) || got.Reason != "longer" ||
		!got.UrgentPasses || got.State != StateActive {
		t.Fatalf("extended %+v, %v", got, err)
	}
	if err := s.Delete(t.Context(), byAdmin, w.PublicID, nil); !errors.Is(err, ErrActive) {
		t.Errorf("delete of an active window: %v", err)
	}
	closed, err := s.End(t.Context(), byAdmin, w.PublicID)
	if err != nil || closed.State != StateEnded || !closed.End.Equal(t0.Add(5*time.Minute)) {
		t.Errorf("closed %+v, %v", closed, err)
	}
	if n := len(store.windows); n != 1 {
		t.Errorf("%d windows left", n)
	}
}

// TestEndedWindowRefusesEveryChange is C-34.FR-3 in the package: once ended, by its end or by a close, a window is
// changed, closed and deleted no more.
func TestEndedWindowRefusesEveryChange(t *testing.T) {
	s, store, c := newService(t)
	w, err := s.Create(t.Context(), byAdmin, input(ObjectTeam, teamPayments, t0, t0.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	c.Advance(time.Hour)
	if _, err := s.Update(t.Context(), byAdmin, w.PublicID, nil, input(ObjectTeam, teamPayments, t0,
		t0.Add(2*time.Hour))); !errors.Is(err, ErrEnded) {
		t.Errorf("update: %v", err)
	}
	if _, err := s.End(t.Context(), byAdmin, w.PublicID); !errors.Is(err, ErrEnded) {
		t.Errorf("close: %v", err)
	}
	if err := s.Delete(t.Context(), byAdmin, w.PublicID, nil); !errors.Is(err, ErrEnded) {
		t.Errorf("delete: %v", err)
	}
	if len(store.entries) != 1 {
		t.Errorf("%d entries", len(store.entries))
	}
}

// TestCloseAtTheStart: a window opened from now and closed at the same business time still ends after its start.
func TestCloseAtTheStart(t *testing.T) {
	s, _, _ := newService(t)
	w, err := s.Create(t.Context(), byAdmin, input(ObjectTeam, teamPayments, t0, t0.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	closed, err := s.End(t.Context(), byAdmin, w.PublicID)
	if err != nil || !closed.End.Equal(t0.Add(time.Microsecond)) || !closed.ClosedAt.Equal(t0) ||
		closed.State != StateEnded {
		t.Errorf("closed %+v, %v", closed, err)
	}
}

// TestListFiltersByObjectAndStateAndPages is C-34.FR-1 and FR-21 in the package: the list pages by cursor, the latest
// start first, and filters by object type, by object — by its public_id in any case, with or without its type — and
// by state at the business clock; an object that does not exist lists nothing. Active is the active windows of one
// object, the earliest start first, with kept_back_count 0.
func TestListFiltersByObjectAndStateAndPages(t *testing.T) {
	s, store, c := newService(t)
	h := time.Hour
	for _, w := range []Input{
		input(ObjectTeam, teamPayments, t0, t0.Add(h)),                     // active
		input(ObjectTeam, teamPayments, t0.Add(-time.Minute), t0.Add(2*h)), // active, opened from now
		input(ObjectTeam, teamPayments, t0.Add(3*h), t0.Add(4*h)),          // planned
		input(ObjectTeam, teamAnalytics, t0, t0.Add(h)),                    // active, another Team
		input(ObjectRoute, routeDatabases, t0.Add(h), t0.Add(2*h)),         // planned
		input(ObjectIntegration, integrationAM, t0, t0.Add(time.Minute)),   // ended by then
	} {
		if _, err := s.Create(t.Context(), byAdmin, w); err != nil {
			t.Fatal(err)
		}
	}
	c.Advance(30 * time.Minute)
	count := func(f ListFilter) int {
		t.Helper()
		f.Limit = 50
		page, err := s.List(t.Context(), f)
		if err != nil {
			t.Fatal(err)
		}
		return len(page.Windows)
	}
	for _, x := range []struct {
		f    ListFilter
		want int
	}{
		{ListFilter{}, 6}, {ListFilter{ObjectType: ObjectTeam}, 4}, {ListFilter{ObjectType: ObjectRoute}, 1},
		{ListFilter{ObjectID: strings.ToLower(teamPayments)}, 3},
		{ListFilter{ObjectType: ObjectTeam, ObjectID: teamPayments}, 3},
		{ListFilter{ObjectType: ObjectRoute, ObjectID: teamPayments}, 0}, {ListFilter{ObjectID: "TM0000000000ZZ"}, 0},
		{ListFilter{ObjectID: "nothing"}, 0}, {ListFilter{State: StateActive}, 3}, {ListFilter{State: StatePlanned}, 2},
		{ListFilter{State: StateEnded}, 1}, {ListFilter{ObjectType: ObjectTeam, ObjectID: teamPayments,
			State: StateActive}, 2},
	} {
		if got := count(x.f); got != x.want {
			t.Errorf("%+v: %d windows, want %d", x.f, got, x.want)
		}
	}
	var starts []time.Time
	f := ListFilter{Limit: 4}
	for pages := 1; ; pages++ {
		page, err := s.List(t.Context(), f)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range page.Windows {
			starts = append(starts, w.Start)
		}
		if page.Next == nil {
			if pages != 2 {
				t.Errorf("%d pages", pages)
			}
			break
		}
		f.After = page.Next
	}
	if len(starts) != 6 || !slices.IsSortedFunc(starts, func(a, b time.Time) int { return b.Compare(a) }) {
		t.Errorf("starts %v", starts)
	}
	m, err := s.Active(t.Context(), ObjectTeam, teamPayments)
	if err != nil || len(m.Windows) != 2 || m.KeptBackCount != 0 || !m.Windows[0].Start.Equal(t0) ||
		!m.Windows[1].End.Equal(t0.Add(2*h)) {
		t.Errorf("active windows of payments %+v, %v", m, err)
	}
	if m, err := s.Active(t.Context(), ObjectRoute, routeDatabases); err != nil || len(m.Windows) != 0 {
		t.Errorf("active windows of the Route %+v, %v", m, err)
	}
	for _, id := range []string{"nothing", routeDatabases} {
		if m, err := s.Active(t.Context(), ObjectTeam, id); err != nil || m.Windows == nil || len(m.Windows) != 0 {
			t.Errorf("active windows of the Team %q %+v, %v", id, m, err)
		}
	}
	if m, err := s.Active(t.Context(), "", strings.ToLower(teamAnalytics)); err != nil || len(m.Windows) != 1 ||
		m.Windows[0].Object.PublicID != teamAnalytics {
		t.Errorf("active windows of the Team analytics by its id alone %+v, %v", m, err)
	}
	if !slices.Equal(store.activePageSizes, []int32{MaxActiveWindows, MaxActiveWindows, MaxActiveWindows}) {
		t.Errorf("the reads of active windows asked for %v", store.activePageSizes)
	}
}

// TestWindowOpenedFromNowStartsAtAWholeSecond: at a business clock with a fraction of a second, a window opened from
// now starts at the second it was opened and reads active; an update of the active window that sends back that
// start, as a client reads it in RFC 3339, with a new end is accepted and keeps the start; the length is judged from
// that start, so 7 days from it is allowed.
func TestWindowOpenedFromNowStartsAtAWholeSecond(t *testing.T) {
	s, _, c := newService(t)
	c.Advance(1500*time.Millisecond + 250*time.Microsecond)
	now := c.Now()
	w, err := s.Create(t.Context(), byAdmin, input(ObjectTeam, teamPayments, now, now.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	opened := t0.Add(time.Second)
	if !w.Start.Equal(opened) || w.Start.Nanosecond() != 0 || w.State != StateActive ||
		!w.End.Equal(now.Add(time.Hour).Truncate(time.Microsecond)) {
		t.Fatalf("opened from now %+v", w)
	}
	echoed, err := time.Parse(time.RFC3339, w.Start.Format(time.RFC3339))
	if err != nil {
		t.Fatal(err)
	}
	v := w.Version
	got, err := s.Update(t.Context(), byAdmin, w.PublicID, &v, input(ObjectTeam, teamPayments,
		echoed.In(time.FixedZone("+03:00", 3*60*60)), opened.Add(2*time.Hour)))
	if err != nil || !got.Start.Equal(opened) || !got.End.Equal(opened.Add(2*time.Hour)) || got.Version != 2 ||
		got.State != StateActive {
		t.Errorf("the update that echoes the start %+v, %v", got, err)
	}
	week, err := s.Create(t.Context(), byAdmin, input(ObjectRoute, routeDatabases, now, opened.Add(7*24*time.Hour)))
	if err != nil || !week.Start.Equal(opened) {
		t.Errorf("7 days from the second it was opened %+v, %v", week, err)
	}
}

// TestNowIsTakenOnceTheWindowIsLocked: a change, a close or a deletion that waited for the lock of the window while
// the business clock moved on judges the window at the time it got the lock, not at the time it asked for it.
func TestNowIsTakenOnceTheWindowIsLocked(t *testing.T) {
	s, store, c := newService(t)
	active, err := s.Create(t.Context(), byAdmin, input(ObjectTeam, teamPayments, t0, t0.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	planned, err := s.Create(t.Context(), byAdmin, input(ObjectRoute, routeDatabases, t0.Add(time.Hour),
		t0.Add(2*time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	store.onLock = func() { c.Set(t0.Add(90 * time.Minute)) }
	if _, err := s.End(t.Context(), byAdmin, active.PublicID); !errors.Is(err, ErrEnded) {
		t.Errorf("the close of a window that ended while it waited: %v", err)
	}
	c.Set(t0.Add(30 * time.Minute))
	store.onLock = func() { c.Set(t0.Add(time.Hour)) }
	_, err = s.Update(t.Context(), byAdmin, planned.PublicID, nil, input(ObjectRoute, routeDatabases,
		t0.Add(70*time.Minute), t0.Add(2*time.Hour)))
	fieldError(t, err, "/start", CodeUnsupported)
	c.Set(t0.Add(30 * time.Minute))
	if err := s.Delete(t.Context(), byAdmin, planned.PublicID, nil); !errors.Is(err, ErrActive) {
		t.Errorf("the deletion of a window that started while it waited: %v", err)
	}
	if len(store.entries) != 2 {
		t.Errorf("%d audit entries", len(store.entries))
	}
}

// TestErrorsOfTheStore: an error of a query is returned, wrapped, and an unknown window is ErrNotFound.
func TestErrorsOfTheStore(t *testing.T) {
	s, store, _ := newService(t)
	w, err := s.Create(t.Context(), byAdmin, input(ObjectTeam, teamPayments, t0.Add(time.Hour), t0.Add(2*time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"MW0000000000ZZ", "nothing"} {
		if _, err := s.Get(t.Context(), id); !errors.Is(err, ErrNotFound) {
			t.Errorf("get %s: %v", id, err)
		}
		if _, err := s.End(t.Context(), byAdmin, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("close %s: %v", id, err)
		}
	}
	boom := errors.New("boom")
	in := input(ObjectTeam, teamPayments, t0.Add(time.Hour), t0.Add(3*time.Hour))
	create := func() error { _, err := s.Create(t.Context(), byAdmin, in); return err }
	for _, c := range []struct {
		query string
		op    func() error
	}{
		{"ListWindows", func() error { _, err := s.List(t.Context(), ListFilter{}); return err }},
		{"ListActiveWindows", func() error { _, err := s.Active(t.Context(), ObjectTeam, teamPayments); return err }},
		{"GetWindow", func() error { _, err := s.Get(t.Context(), w.PublicID); return err }},
		{"LockWindow", func() error { _, err := s.Update(t.Context(), byAdmin, w.PublicID, nil, in); return err }},
		{"UpdateWindow", func() error { _, err := s.Update(t.Context(), byAdmin, w.PublicID, nil, in); return err }},
		{"Lockteam", create}, {"InsertWindow", create}, {"InsertAuditEntry", create}, {"Notify", create},
		{"InTx", create},
		{"DeleteWindow", func() error { return s.Delete(t.Context(), byAdmin, w.PublicID, nil) }},
	} {
		store.fail = map[string]error{c.query: boom}
		if err := c.op(); !errors.Is(err, boom) {
			t.Errorf("%s failing: %v", c.query, err)
		}
	}
	store.fail = map[string]error{}
	if _, err := s.Create(t.Context(), byAdmin, input(ObjectTeam, teamPayments, t0, t0.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	active := store.windows[len(store.windows)-1].p.PublicID
	store.fail = map[string]error{"UpdateWindow": boom}
	if _, err := s.End(t.Context(), byAdmin, active); !errors.Is(err, boom) {
		t.Errorf("close with UpdateWindow failing: %v", err)
	}
}

// TestStateAt is C-34.FR-1: the state of a window at a time, planned before its start, active from its start, ended
// from its end, and ended at once when closed.
func TestStateAt(t *testing.T) {
	for _, c := range []struct {
		at     time.Time
		closed bool
		want   string
	}{{t0.Add(-time.Nanosecond), false, StatePlanned}, {t0, false, StateActive},
		{t0.Add(time.Hour - time.Nanosecond), false, StateActive}, {t0.Add(time.Hour), false, StateEnded},
		{t0, true, StateEnded}} {
		if got := StateAt(t0, t0.Add(time.Hour), c.closed, c.at); got != c.want {
			t.Errorf("at %s, closed %v: %s, want %s", c.at, c.closed, got, c.want)
		}
	}
}

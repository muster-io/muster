// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package maintenance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/config"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/maintenance"
	"github.com/muster-io/muster/internal/organization"
)

func TestMain(m *testing.M) {
	os.Exit(dbtest.Main(context.Background(), m))
}

var t0 = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// The objects and people of the Organization.
const (
	teamPayments  = "TM0000000000PA"
	teamAnalytics = "TM0000000000AN"
	teamGone      = "TM0000000000GN"
	routeDB       = "RT0000000000DB"
	integrationAM = "NT0000000000AM"
	integrationMS = "NT0000000000MS"
	userPetr      = "SR0000000000PE"
	serviceCI     = "SA0000000000C1"
)

type env struct {
	d     *db.DB
	orgID int64
	clock *clock.Manual
	svc   *maintenance.Service
	petr  maintenance.Requester
	ci    maintenance.Requester
}

func (e *env) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := e.d.Pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func (e *env) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := e.d.Pool.QueryRow(t.Context(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// setup has the Teams payments, analytics and a deleted one, the Route Databases, the Integration am-prod and the
// built-in "Muster" one, the Responder petr and the Service account ci, whose Role is Responder.
func setup(t *testing.T, s dbtest.Server) *env {
	t.Helper()
	ctx := t.Context()
	conn := config.Database{URL: logging.Secret(s.NewDatabase(t)), SSLMode: "disable"}
	d, err := db.Open(ctx, conn, conn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	logger := logging.New(&bytes.Buffer{}, logging.LevelInfo)
	if err := d.Migrate(ctx, logger); err != nil {
		t.Fatal(err)
	}
	if err := organization.Ensure(ctx, organization.NewStore(d.Pool), logger, t0); err != nil {
		t.Fatal(err)
	}
	org, err := organization.NewStore(d.Pool).GetOrganization(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c := clock.NewManual(t0)
	e := &env{d: d, orgID: org.ID, clock: c, svc: maintenance.New(maintenance.Config{OrgID: org.ID,
		Store: maintenance.NewStore(d.Pool), Audit: audit.NewWriter(logger, c), Business: c})}
	for _, month := range []string{"2026-11-01", "2026-12-01"} {
		end, _ := time.Parse(time.DateOnly, month)
		e.exec(t, `CREATE TABLE audit_log_p`+strings.ReplaceAll(month[:7], "-", "")+` PARTITION OF audit_log
			FOR VALUES FROM ('`+month+` 00:00:00+00') TO ('`+end.AddDate(0, 1, 0).Format(time.DateOnly)+` 00:00:00+00')`)
	}
	for _, team := range []struct{ id, name, deleted string }{{teamPayments, "payments", "NULL"},
		{teamAnalytics, "analytics", "NULL"}, {teamGone, "old", "'2026-11-29'"}} {
		e.exec(t, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at, deleted_at)
			VALUES ($1, $2, $3, $3, $4, $4, `+team.deleted+`)`, org.ID, team.id, team.name, t0)
	}
	e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
		grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
		storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
		reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
		VALUES ($1, $2, 'Databases', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true, 900, false, 60, 60,
			false, $3, $3)`, org.ID, routeDB, t0)
	for _, in := range []struct {
		id, name string
		builtin  bool
	}{{integrationAM, "am-prod", false}, {integrationMS, "Muster", true}} {
		e.exec(t, `INSERT INTO integrations (org_id, public_id, name, connection_mode, static_labels,
			duplicate_window_seconds, heartbeat_enabled, heartbeat_timeout_seconds, heartbeat_state, builtin,
			created_at, updated_at)
			VALUES ($1, $2, $3, 'webhook_only', '{}', 45, false, 300, 'not_configured', $4, $5, $5)`, org.ID, in.id,
			in.name, in.builtin, t0)
	}
	var petr, ci int64
	if err := d.Pool.QueryRow(ctx, `INSERT INTO users (org_id, public_id, login, name, role, source, status,
		created_at, updated_at) VALUES ($1, $2, 'petr', 'Petr', 'responder', 'local', 'active', $3, $3) RETURNING id`,
		org.ID, userPetr, t0).Scan(&petr); err != nil {
		t.Fatal(err)
	}
	if err := d.Pool.QueryRow(ctx, `INSERT INTO service_accounts (org_id, public_id, name, role, status, created_at,
		updated_at) VALUES ($1, $2, 'ci', 'responder', 'active', $3, $3) RETURNING id`, org.ID, serviceCI,
		t0).Scan(&ci); err != nil {
		t.Fatal(err)
	}
	e.petr = maintenance.Requester{Actor: audit.User(petr, userPetr), Transport: audit.TransportUI}
	e.ci = maintenance.Requester{Actor: audit.ServiceAccount(ci, serviceCI).Via(0, "pipeline"),
		Transport: audit.TransportAPI}
	return e
}

func input(objectType, objectID string, start, end time.Time) maintenance.Input {
	return maintenance.Input{Object: maintenance.ObjectInput{Type: objectType, ID: objectID}, Start: start, End: end}
}

// TestIntegrationStateAndFilters is C-34.FR-1 and FR-21 against PostgreSQL: the state of a window is read from its
// start, its end and its close at the business clock, with no timer row, in its read and in the filter state of the
// list; the list filters by object type and by object, pages by cursor, the latest start first; the active windows of
// an object are its maintenance, with kept_back_count 0.
func TestIntegrationStateAndFilters(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		h := time.Hour
		var ids []string
		for _, in := range []maintenance.Input{
			input(maintenance.ObjectTeam, teamPayments, t0.Add(-time.Minute), t0.Add(30*time.Minute)),
			input(maintenance.ObjectTeam, teamPayments, t0.Add(2*h), t0.Add(3*h)),
			input(maintenance.ObjectTeam, teamAnalytics, t0, t0.Add(h)),
			input(maintenance.ObjectRoute, strings.ToLower(routeDB), t0.Add(10*time.Minute), t0.Add(20*time.Minute)),
			input(maintenance.ObjectIntegration, integrationAM, t0, t0.Add(h)),
		} {
			w, err := e.svc.Create(ctx, e.ci, in)
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, w.PublicID)
		}
		if got := e.count(t, `SELECT count(*) FROM maintenance_windows WHERE org_id = $1`, e.orgID); got != 5 {
			t.Fatalf("%d windows", got)
		}
		if got := e.count(t, `SELECT count(*) FROM timers`); got != 0 {
			t.Errorf("%d timer rows", got)
		}
		if got := e.count(t, `SELECT count(*) FROM maintenance_windows WHERE public_id = $1 AND starts_at = $2`, ids[0],
			t0); got != 1 {
			t.Errorf("the window opened from now does not start at now")
		}
		list := func(f maintenance.ListFilter) []string {
			t.Helper()
			f.Limit = 50
			page, err := e.svc.List(ctx, f)
			if err != nil {
				t.Fatal(err)
			}
			out := make([]string, len(page.Windows))
			for i, w := range page.Windows {
				out[i] = w.PublicID + ":" + w.State
			}
			return out
		}
		state := func(id string) string {
			t.Helper()
			w, err := e.svc.Get(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			return w.State
		}
		if got := list(maintenance.ListFilter{State: maintenance.StateActive}); len(got) != 3 {
			t.Errorf("active at t0: %v", got)
		}
		if got := list(maintenance.ListFilter{State: maintenance.StatePlanned, ObjectType: maintenance.ObjectRoute}); len(got) != 1 ||
			got[0] != ids[3]+":planned" || state(ids[3]) != maintenance.StatePlanned {
			t.Errorf("the planned Route window at t0: %v", got)
		}
		e.clock.Advance(11 * time.Minute)
		if got := list(maintenance.ListFilter{State: maintenance.StateActive, ObjectType: maintenance.ObjectRoute}); len(got) != 1 ||
			state(ids[3]) != maintenance.StateActive {
			t.Errorf("the Route window after its start: %v", got)
		}
		e.clock.Advance(10 * time.Minute)
		if got := list(maintenance.ListFilter{State: maintenance.StateEnded}); len(got) != 1 || got[0] != ids[3]+":ended" ||
			state(ids[3]) != maintenance.StateEnded {
			t.Errorf("ended after the Route window's end: %v", got)
		}
		if _, err := e.svc.End(ctx, e.petr, ids[2]); err != nil {
			t.Fatal(err)
		}
		if got := list(maintenance.ListFilter{State: maintenance.StateEnded}); len(got) != 2 || state(ids[2]) != "ended" {
			t.Errorf("ended after a close: %v", got)
		}
		for _, c := range []struct {
			f    maintenance.ListFilter
			want int
		}{
			{maintenance.ListFilter{ObjectType: maintenance.ObjectTeam}, 3},
			{maintenance.ListFilter{ObjectID: strings.ToLower(teamPayments)}, 2},
			{maintenance.ListFilter{ObjectType: maintenance.ObjectTeam, ObjectID: teamPayments,
				State: maintenance.StateActive}, 1},
			{maintenance.ListFilter{ObjectType: maintenance.ObjectIntegration, ObjectID: integrationAM}, 1},
			{maintenance.ListFilter{ObjectType: maintenance.ObjectRoute, ObjectID: integrationAM}, 0},
			{maintenance.ListFilter{ObjectID: teamGone}, 0},
		} {
			if got := list(c.f); len(got) != c.want {
				t.Errorf("%+v: %v, want %d", c.f, got, c.want)
			}
		}
		var paged []string
		f := maintenance.ListFilter{Limit: 2}
		for {
			page, err := e.svc.List(ctx, f)
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range page.Windows {
				paged = append(paged, w.PublicID)
			}
			if page.Next == nil {
				break
			}
			f.After = page.Next
		}
		// The latest start first, the id breaking ties: payments' planned, the Route's, then the three at now.
		if want := []string{ids[1], ids[3], ids[4], ids[2], ids[0]}; strings.Join(paged, " ") != strings.Join(want, " ") {
			t.Errorf("pages %v, want %v", paged, want)
		}
		m, err := e.svc.Active(ctx, maintenance.ObjectTeam, teamPayments)
		if err != nil || len(m.Windows) != 1 || m.Windows[0].PublicID != ids[0] || m.KeptBackCount != 0 ||
			m.Windows[0].Object.Name != "payments" || m.Windows[0].CreatedBy.PublicID != serviceCI {
			t.Errorf("payments' maintenance %+v, %v", m, err)
		}
		if m, err := e.svc.Active(ctx, maintenance.ObjectIntegration, integrationAM); err != nil || len(m.Windows) != 1 {
			t.Errorf("am-prod's maintenance %+v, %v", m, err)
		}
	})
}

// TestIntegrationAuditLog is C-34.FR-2, FR-5 and C-34.AC-1 against PostgreSQL: a Service account opens a window on a
// Team and a Responder closes it; the Audit log has maintenance_window.created and maintenance_window.updated with
// their diffs, the actor, the token and the Transport; a change of a planned window and its deletion are recorded too,
// and each change announces the object's live hint.
func TestIntegrationAuditLog(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		listen, err := e.d.Pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer listen.Release()
		if _, err := listen.Exec(ctx, "LISTEN "+db.HintChannel); err != nil {
			t.Fatal(err)
		}
		w, err := e.svc.Create(ctx, e.ci, maintenance.Input{Object: maintenance.ObjectInput{Type: "team",
			ID: teamPayments}, Start: t0, End: t0.Add(30 * time.Minute), Reason: new("deploy")})
		if err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(5 * time.Minute)
		if _, err := e.svc.End(ctx, e.petr, w.PublicID); err != nil {
			t.Fatal(err)
		}
		p, err := e.svc.Create(ctx, e.petr, input("route", routeDB, t0.Add(24*time.Hour), t0.Add(26*time.Hour)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Update(ctx, e.petr, p.PublicID, &p.Version, maintenance.Input{
			Object: maintenance.ObjectInput{Type: p.Object.Type, ID: p.Object.PublicID}, Start: p.Start.Add(time.Hour),
			End: p.End, UrgentPasses: new(true)}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Delete(ctx, e.petr, p.PublicID, nil); err != nil {
			t.Fatal(err)
		}
		rows, err := e.d.Pool.Query(ctx, `SELECT action, actor_kind, coalesce(actor_user_id, actor_service_account_id),
			coalesce(token_name, ''), transport, resource_type, resource_public_id, resource_name, diff, details
			FROM audit_log WHERE org_id = $1 AND resource_type = 'maintenance_window' ORDER BY id`, e.orgID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		type entry struct {
			action, actorKind, token, transport, resType, resID, resName string
			actor                                                        int64
			diff                                                         []audit.Change
			details                                                      map[string]any
		}
		var entries []entry
		for rows.Next() {
			var x entry
			var diff, details []byte
			if err := rows.Scan(&x.action, &x.actorKind, &x.actor, &x.token, &x.transport, &x.resType, &x.resID,
				&x.resName, &diff, &details); err != nil {
				t.Fatal(err)
			}
			_ = json.Unmarshal(diff, &x.diff)
			_ = json.Unmarshal(details, &x.details)
			entries = append(entries, x)
		}
		if len(entries) != 5 {
			t.Fatalf("%d entries: %+v", len(entries), entries)
		}
		pointers := func(x entry) string {
			var out []string
			for _, c := range x.diff {
				out = append(out, c.Pointer)
			}
			return strings.Join(out, " ")
		}
		created, closed, planned, changed, deleted := entries[0], entries[1], entries[2], entries[3], entries[4]
		if planned.action != maintenance.ActionCreated || planned.actorKind != "user" || planned.resName != "Databases" {
			t.Errorf("planned %+v", planned)
		}
		if created.action != maintenance.ActionCreated || created.actorKind != "service_account" ||
			created.actor != e.ci.Actor.ID || created.token != "pipeline" || created.transport != "api" ||
			created.resID != w.PublicID || created.resName != "payments" ||
			pointers(created) != "/object/type /object/id /start /end /reason" ||
			created.details["object_id"] != teamPayments {
			t.Errorf("created %+v", created)
		}
		if closed.action != maintenance.ActionUpdated || closed.actorKind != "user" || closed.actor != e.petr.Actor.ID ||
			closed.transport != "ui" || pointers(closed) != "/end /closed_at" ||
			closed.diff[0].After != t0.Add(5*time.Minute).Format(time.RFC3339) {
			t.Errorf("closed %+v", closed)
		}
		if changed.action != maintenance.ActionUpdated || pointers(changed) != "/start /urgent_passes" ||
			deleted.action != maintenance.ActionDeleted || deleted.resName != "Databases" {
			t.Errorf("changed %+v, deleted %+v", changed, deleted)
		}
		var hints []string
		for range 5 {
			waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			n, err := listen.Conn().WaitForNotification(waitCtx)
			cancel()
			if err != nil {
				t.Fatalf("hint %d: %v", len(hints)+1, err)
			}
			var h db.Hint
			_ = json.Unmarshal([]byte(n.Payload), &h)
			hints = append(hints, h.Type+":"+h.ID)
		}
		if want := "team:" + teamPayments + " team:" + teamPayments + " route:" + routeDB + " route:" + routeDB +
			" route:" + routeDB; strings.Join(hints, " ") != want {
			t.Errorf("hints %v, want %s", hints, want)
		}
	})
}

// TestIntegrationRules is C-34.FR-3, C-34.AC-1 and C-34.AC-2 against PostgreSQL: the built-in "Muster" Integration and
// a deleted Team are refused at /object/id; the limits at /start and /end; an active window changes its end but not
// its start and is closed rather than deleted; an ended one refuses every change; a stale version is refused; an
// object with a window is not deleted from the table, by RESTRICT.
func TestIntegrationRules(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		field := func(err error) string {
			if f, ok := errors.AsType[*maintenance.FieldError](err); ok {
				return f.Pointer + " " + f.Code
			}
			return "not a FieldError: " + errString(err)
		}
		for _, c := range []struct {
			in   maintenance.Input
			want string
		}{
			{input("integration", integrationMS, t0, t0.Add(time.Hour)), "/object/id maintenance_object_builtin"},
			{input("team", teamGone, t0, t0.Add(time.Hour)), "/object/id unknown_id"},
			{input("team", teamPayments, t0, t0.Add(8*24*time.Hour)), "/end out_of_range"},
			{input("team", teamPayments, t0.Add(91*24*time.Hour), t0.Add(92*24*time.Hour)), "/start out_of_range"},
			{input("team", teamPayments, t0.Add(-time.Hour), t0.Add(time.Hour)), "/start out_of_range"},
			{input("team", teamPayments, t0.Add(time.Hour), t0.Add(time.Hour)), "/end out_of_range"},
		} {
			if _, err := e.svc.Create(ctx, e.petr, c.in); field(err) != c.want {
				t.Errorf("%+v: %s, want %s", c.in, field(err), c.want)
			}
		}
		if got := e.count(t, `SELECT count(*) FROM maintenance_windows`); got != 0 {
			t.Errorf("%d windows after the refusals", got)
		}
		w, err := e.svc.Create(ctx, e.petr, input("team", teamPayments, t0, t0.Add(time.Hour)))
		if err != nil {
			t.Fatal(err)
		}
		stale := w.Version + 1
		if _, err := e.svc.Update(ctx, e.petr, w.PublicID, &stale, input("team", teamPayments, w.Start,
			t0.Add(2*time.Hour))); !errors.Is(err, maintenance.ErrVersionMismatch) {
			t.Errorf("stale: %v", err)
		}
		if _, err := e.svc.Update(ctx, e.petr, w.PublicID, nil, input("team", teamPayments, w.Start.Add(time.Minute),
			t0.Add(2*time.Hour))); field(err) != "/start unsupported" {
			t.Errorf("active start: %s", field(err))
		}
		got, err := e.svc.Update(ctx, e.petr, w.PublicID, &w.Version, input("team", teamPayments, w.Start,
			t0.Add(2*time.Hour)))
		if err != nil || !got.End.Equal(t0.Add(2*time.Hour)) || got.Version != w.Version+1 {
			t.Errorf("active end: %+v, %v", got, err)
		}
		if err := e.svc.Delete(ctx, e.petr, w.PublicID, nil); !errors.Is(err, maintenance.ErrActive) {
			t.Errorf("active deletion: %v", err)
		}
		if _, err := e.d.Pool.Exec(ctx, `DELETE FROM teams WHERE public_id = $1`, teamPayments); err == nil ||
			!strings.Contains(err.Error(), "maintenance_windows_team_id_fkey") {
			t.Errorf("deleting a Team with a window: %v", err)
		}
		e.clock.Advance(2 * time.Hour)
		if _, err := e.svc.Update(ctx, e.petr, w.PublicID, nil, input("team", teamPayments, w.Start,
			t0.Add(3*time.Hour))); !errors.Is(err, maintenance.ErrEnded) {
			t.Errorf("ended change: %v", err)
		}
		if _, err := e.svc.End(ctx, e.petr, w.PublicID); !errors.Is(err, maintenance.ErrEnded) {
			t.Errorf("ended close: %v", err)
		}
		if err := e.svc.Delete(ctx, e.petr, w.PublicID, nil); !errors.Is(err, maintenance.ErrEnded) {
			t.Errorf("ended deletion: %v", err)
		}
	})
}

func errString(err error) string {
	if err == nil {
		return "nil"
	}
	return err.Error()
}

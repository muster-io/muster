// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package maintenance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/config"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/integrations"
	integrationsdb "github.com/muster-io/muster/internal/integrations/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/maintenance"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/routing"
	routingdb "github.com/muster-io/muster/internal/routing/dbgen"
	"github.com/muster-io/muster/internal/teams"
	teamsdb "github.com/muster-io/muster/internal/teams/dbgen"
	"github.com/muster-io/muster/internal/timers"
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
// start, its end and its close at the business clock, whether or not its timers have fired, in its read and in the
// filter state of the list; the list filters by object type and by object, pages by cursor, the latest start first;
// the active windows of an object are its maintenance, with kept_back_count 0.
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
		if got := e.count(t, `SELECT count(*) FROM timers WHERE maintenance_window_id IS NOT NULL`); got != 10 {
			t.Errorf("%d timer rows, want the start and the end of each window", got)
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

// closer adapts the Service to the WindowCloser that the domain whose transactions are T declares, as internal/runtime
// wires it.
type closer[T maintenance.DBTX] struct {
	svc        *maintenance.Service
	objectType string
}

func (c closer[T]) CloseOnDelete(ctx context.Context, tx T, orgID, objectID int64, actor audit.Actor,
	transport audit.Transport, address netip.Addr) error {
	return c.svc.CloseOnDelete(ctx, tx, orgID, c.objectType, objectID,
		maintenance.Requester{Actor: actor, Transport: transport, Address: address})
}

// worker is the timer worker of the replica owner, which fires the starts and the ends of the windows with the Service,
// on the business clock of e.
func (e *env) worker(owner string) *timers.Worker {
	return &timers.Worker{Store: timers.NewStore(e.d.Pool),
		Lease: db.Lease{Owner: owner, Duration: timers.Lease,
			Clocks: clock.Clocks{Business: e.clock, Real: clock.NewManual(t0)}},
		Organizations: func(context.Context) ([]int64, error) { return []int64{e.orgID}, nil },
		Handlers:      map[string]timers.Handler{maintenance.TimerStart: e.svc.FireStart, maintenance.TimerEnd: e.svc.FireEnd},
		Log:           logging.New(io.Discard, logging.LevelInfo)}
}

// strings lists the text of the one column the query reads, in its order.
func (e *env) strings(t *testing.T, sql string, args ...any) []string {
	t.Helper()
	rows, err := e.d.Pool.Query(t.Context(), sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// timerRows lists the timer rows of the window publicID as kind@deadline, by kind.
func (e *env) timerRows(t *testing.T, publicID string) string {
	t.Helper()
	return strings.Join(e.strings(t, `SELECT t.kind || '@' || to_char(t.deadline AT TIME ZONE 'UTC', 'HH24:MI')
		FROM timers t JOIN maintenance_windows w ON w.org_id = t.org_id AND w.id = t.maintenance_window_id
		WHERE w.public_id = $1 ORDER BY t.kind`, publicID), " ")
}

// workRows lists the work rows of the window publicID as kind:cause, in the order inserted.
func (e *env) workRows(t *testing.T, publicID string) string {
	t.Helper()
	return strings.Join(e.strings(t, `SELECT u.kind || ':' || coalesce(u.cause, '-')
		FROM open_group_updates u JOIN maintenance_windows w ON w.org_id = u.org_id AND w.id = u.maintenance_window_id
		WHERE w.public_id = $1 ORDER BY u.id`, publicID), " ")
}

// released is when the release of the window publicID was queued, "" while it was not.
func (e *env) released(t *testing.T, publicID string) string {
	t.Helper()
	return strings.Join(e.strings(t, `SELECT coalesce(to_char(released_at AT TIME ZONE 'UTC', 'HH24:MI'), '')
		FROM maintenance_windows WHERE public_id = $1`, publicID), "")
}

// TestIntegrationTimerRows is C-34.FR-1 and FR-3 against PostgreSQL: creating a window sets the timer rows of its start
// and its end, the start of a window opened from now due at once; a change of a planned window moves both and of an
// active one its end, with a release row window_changed (C-34.FR-11); the timer worker fires the start; closing a
// window early removes its timers, and deleting a planned one removes them with it.
func TestIntegrationTimerRows(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		p, err := e.svc.Create(ctx, e.ci, input("route", routeDB, t0.Add(10*time.Minute), t0.Add(20*time.Minute)))
		if err != nil {
			t.Fatal(err)
		}
		if got := e.timerRows(t, p.PublicID); got != "maintenance_window_end@12:20 maintenance_window_start@12:10" {
			t.Errorf("the timers of the planned window: %s", got)
		}
		o, err := e.svc.Create(ctx, e.ci, input("team", teamPayments, t0, t0.Add(time.Hour)))
		if err != nil {
			t.Fatal(err)
		}
		if got := e.timerRows(t, o.PublicID); got != "maintenance_window_end@13:00 maintenance_window_start@12:00" {
			t.Errorf("the timers of the window opened from now: %s", got)
		}
		if _, err := e.svc.Update(ctx, e.ci, p.PublicID, nil, input("route", routeDB, t0.Add(30*time.Minute),
			t0.Add(50*time.Minute))); err != nil {
			t.Fatal(err)
		}
		if got := e.timerRows(t, p.PublicID); got != "maintenance_window_end@12:50 maintenance_window_start@12:30" {
			t.Errorf("the timers of the moved planned window: %s", got)
		}
		if _, err := e.worker("r1").Round(ctx); err != nil {
			t.Fatal(err)
		}
		if got, rows := e.timerRows(t, o.PublicID), e.workRows(t, o.PublicID); got != "maintenance_window_end@13:00" ||
			rows != "maintenance_window_keep_back:-" {
			t.Errorf("after the start: timers %s, rows %s", got, rows)
		}
		if _, err := e.svc.Update(ctx, e.ci, o.PublicID, nil, input("team", teamPayments, o.Start,
			t0.Add(2*time.Hour))); err != nil {
			t.Fatal(err)
		}
		if got, rows := e.timerRows(t, o.PublicID), e.workRows(t, o.PublicID); got != "maintenance_window_end@14:00" ||
			rows != "maintenance_window_keep_back:- maintenance_window_release:window_changed" {
			t.Errorf("the extended active window: timers %s, rows %s", got, rows)
		}
		e.clock.Advance(5 * time.Minute)
		if _, err := e.svc.End(ctx, e.petr, o.PublicID); err != nil {
			t.Fatal(err)
		}
		if got, rows, at := e.timerRows(t, o.PublicID), e.workRows(t, o.PublicID), e.released(t, o.PublicID); got != "" ||
			rows != "maintenance_window_keep_back:- maintenance_window_release:window_changed "+
				"maintenance_window_release:window_closed" || at != "12:05" {
			t.Errorf("after the close: timers %q, rows %s, released at %q", got, rows, at)
		}
		if err := e.svc.Delete(ctx, e.ci, p.PublicID, nil); err != nil {
			t.Fatal(err)
		}
		if got := e.count(t, `SELECT count(*) FROM timers`); got != 0 {
			t.Errorf("%d timer rows after the deletion", got)
		}
	})
}

// TestIntegrationStartAndEnd is C-34.FR-1, FR-16 and AC-9 against PostgreSQL: the timer workers of two replicas claim
// the start and the end of a window as the business clock reaches them, each once: the start leaves one row
// maintenance_window_keep_back and the end one row maintenance_window_release with the cause window_ended, released_at
// stamped and no timer row left, each with a NOTIFY on muster_open_group_updates; a second end inserts nothing.
func TestIntegrationStartAndEnd(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		listen, err := e.d.Pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer listen.Release()
		if _, err := listen.Exec(ctx, "LISTEN "+maintenance.OpenGroupUpdatesChannel); err != nil {
			t.Fatal(err)
		}
		notified := func(t *testing.T) {
			t.Helper()
			waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if n, err := listen.Conn().WaitForNotification(waitCtx); err != nil ||
				n.Channel != maintenance.OpenGroupUpdatesChannel {
				t.Errorf("no notification of the work row: %v", err)
			}
		}
		p, err := e.svc.Create(ctx, e.ci, input("route", routeDB, t0.Add(10*time.Minute), t0.Add(20*time.Minute)))
		if err != nil {
			t.Fatal(err)
		}
		a, b := e.worker("a"), e.worker("b")
		round := func(t *testing.T) {
			t.Helper()
			var wg sync.WaitGroup
			errs := make([]error, 2)
			wg.Go(func() { _, errs[0] = a.Round(ctx) })
			wg.Go(func() { _, errs[1] = b.Round(ctx) })
			wg.Wait()
			if err := errors.Join(errs...); err != nil {
				t.Fatal(err)
			}
		}
		round(t)
		if got := e.workRows(t, p.PublicID); got != "" {
			t.Errorf("before the start: %s", got)
		}
		e.clock.Advance(11 * time.Minute)
		round(t)
		if got, timer := e.workRows(t, p.PublicID), e.timerRows(t, p.PublicID); got != "maintenance_window_keep_back:-" ||
			timer != "maintenance_window_end@12:20" {
			t.Errorf("after the start: rows %s, timers %s", got, timer)
		}
		notified(t)
		e.clock.Advance(10 * time.Minute)
		round(t)
		if got, timer, at := e.workRows(t, p.PublicID), e.timerRows(t, p.PublicID), e.released(t, p.PublicID); got !=
			"maintenance_window_keep_back:- maintenance_window_release:window_ended" || timer != "" || at != "12:21" {
			t.Errorf("after the end: rows %s, timers %q, released at %q", got, timer, at)
		}
		notified(t)
		var id int64
		if err := e.d.Pool.QueryRow(ctx, `SELECT id FROM maintenance_windows WHERE public_id = $1`,
			p.PublicID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if err := pgx.BeginFunc(ctx, e.d.Pool, func(tx pgx.Tx) error {
			_, err := e.svc.FireEnd(ctx, tx, e.orgID, timers.Timer{Kind: maintenance.TimerEnd, MaintenanceWindowID: &id})
			return err
		}); err != nil || e.workRows(t, p.PublicID) !=
			"maintenance_window_keep_back:- maintenance_window_release:window_ended" {
			t.Errorf("a second end: %v, rows %s", err, e.workRows(t, p.PublicID))
		}
	})
}

// waitForLock waits until a session of the database waits for a lock in the generated query named query, and fails
// when none does: a lock taken by a later statement of the same transaction, such as the update that stamps
// released_at, does not count.
func (e *env) waitForLock(t *testing.T, query string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for e.count(t, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
		AND wait_event_type = 'Lock' AND strpos(query, $1) > 0`, "-- name: "+query+" :") == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("nothing waits for the window's lock in %s; waiting: %v", query, e.strings(t,
				`SELECT coalesce(substr(query, 1, 40), '') FROM pg_stat_activity WHERE datname = current_database()
					AND wait_event_type = 'Lock'`))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestIntegrationReleaseUnderTheWindowLock is C-34.FR-16 against PostgreSQL: the end handler, the early close and the
// cascade's close each lock the window FOR UPDATE and stamp released_at under that lock before they insert the release
// row, in one transaction. While a second transaction holds the window FOR SHARE, as S-191's Decide does when it keeps
// an Alert Group back, each waits in the statement that locks the window, and neither released_at nor the release row
// exists; once it commits, both do. The starts have fired before, so the end is the only timer due when the end
// handler runs.
func TestIntegrationReleaseUnderTheWindowLock(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		ended, err := e.svc.Create(ctx, e.ci, input("route", routeDB, t0, t0.Add(10*time.Minute)))
		if err != nil {
			t.Fatal(err)
		}
		closed, err := e.svc.Create(ctx, e.ci, input("team", teamPayments, t0, t0.Add(time.Hour)))
		if err != nil {
			t.Fatal(err)
		}
		deleted, err := e.svc.Create(ctx, e.ci, input("team", teamAnalytics, t0, t0.Add(time.Hour)))
		if err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(time.Minute)
		if _, err := e.worker("r1").Round(ctx); err != nil {
			t.Fatal(err)
		}
		if got, rows := e.timerRows(t, ended.PublicID), e.workRows(t, ended.PublicID); got !=
			"maintenance_window_end@12:10" || rows != "maintenance_window_keep_back:-" {
			t.Fatalf("after the starts: timers %s, rows %s", got, rows)
		}
		e.clock.Advance(10 * time.Minute)
		if got := e.strings(t, `SELECT kind FROM timers WHERE deadline <= $1`, e.clock.Now()); len(got) != 1 ||
			got[0] != maintenance.TimerEnd {
			t.Fatalf("the timers due: %v, want the end of one window", got)
		}
		teamsSvc := teams.New(teams.Config{OrgID: e.orgID, Store: teams.NewStore(e.d.Pool),
			Audit: audit.NewWriter(logging.New(io.Discard, logging.LevelInfo), e.clock), Business: e.clock,
			Windows: closer[teamsdb.DBTX]{svc: e.svc, objectType: maintenance.ObjectTeam}})
		for _, c := range []struct {
			name, window, cause, lock string
			release                   func() error
		}{
			{"the end handler", ended.PublicID, "window_ended", "LockWindowByID", func() error {
				_, err := e.worker("r1").Round(ctx)
				return err
			}},
			{"the early close", closed.PublicID, "window_closed", "LockWindow", func() error {
				_, err := e.svc.End(ctx, e.petr, closed.PublicID)
				return err
			}},
			{"the deletion of its Team", deleted.PublicID, "window_deleted", "LockTeamWindows", func() error {
				return teamsSvc.Delete(ctx, teams.Requester{Actor: e.petr.Actor, Transport: e.petr.Transport},
					teamAnalytics, nil)
			}},
		} {
			t.Run(c.name, func(t *testing.T) {
				tx, err := e.d.Pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = tx.Rollback(ctx) }()
				if _, err := tx.Exec(ctx, `SELECT id FROM maintenance_windows WHERE org_id = $1 AND public_id = $2
					FOR SHARE`, e.orgID, c.window); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- c.release() }()
				e.waitForLock(t, c.lock)
				if at, rows := e.released(t, c.window), e.workRows(t, c.window); at != "" ||
					strings.Contains(rows, "release") {
					t.Errorf("released while the window is held FOR SHARE: at %q, rows %s", at, rows)
				}
				if err := tx.Commit(ctx); err != nil {
					t.Fatal(err)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if at, rows := e.released(t, c.window), e.workRows(t, c.window); at != "12:11" ||
					!strings.HasSuffix(rows, "maintenance_window_release:"+c.cause) {
					t.Errorf("after the commit: released at %q, rows %s", at, rows)
				}
			})
		}
	})
}

// TestIntegrationCascade is C-34.FR-3, FR-5 and AC-2 against PostgreSQL: deleting a Team, a Route and an Integration,
// each with an active, a planned and an ended window, through their own Services wired as internal/runtime wires them,
// closes the active window, its end and closed_at now, with a release row window_deleted and no timer row left,
// deletes the planned one with its timer rows and keeps the ended one, in the transaction of the deletion; the Audit log
// records maintenance_window.updated and maintenance_window.deleted with their diffs, the actor and the Transport of
// the deletion.
func TestIntegrationCascade(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		for day := t0.Truncate(24 * time.Hour); day.Before(t0.Add(48 * time.Hour)); day = day.AddDate(0, 0, 1) {
			next, name := day.AddDate(0, 0, 1), day.Format("20060102")
			e.exec(t, `CREATE TABLE stored_snapshots_p`+name+` PARTITION OF stored_snapshots FOR VALUES FROM ('`+
				day.Format(time.RFC3339)+`') TO ('`+next.Format(time.RFC3339)+`')`)
			e.exec(t, `CREATE TABLE snapshot_bodies_p`+name+` PARTITION OF snapshot_bodies FOR VALUES FROM ('`+
				day.Format(time.DateOnly)+`') TO ('`+next.Format(time.DateOnly)+`')`)
		}
		writer := audit.NewWriter(logging.New(io.Discard, logging.LevelInfo), e.clock)
		teamsSvc := teams.New(teams.Config{OrgID: e.orgID, Store: teams.NewStore(e.d.Pool), Audit: writer,
			Business: e.clock, Windows: closer[teamsdb.DBTX]{svc: e.svc, objectType: maintenance.ObjectTeam}})
		routesSvc := routing.New(routing.Config{OrgID: e.orgID, Store: routing.NewStore(e.d.Pool), Audit: writer,
			Business: e.clock, Real: e.clock, Log: logging.New(io.Discard, logging.LevelInfo),
			Windows: closer[routingdb.DBTX]{svc: e.svc, objectType: maintenance.ObjectRoute}})
		integrationsSvc := integrations.New(integrations.Config{OrgID: e.orgID,
			Store: integrations.NewStore(e.d.Pool), Audit: writer, Business: e.clock,
			Windows: closer[integrationsdb.DBTX]{svc: e.svc, objectType: maintenance.ObjectIntegration}})
		objects := []struct {
			objectType, id string
			remove         func() error
		}{
			{"team", teamPayments, func() error {
				return teamsSvc.Delete(ctx, teams.Requester{Actor: e.petr.Actor, Transport: e.petr.Transport},
					teamPayments, nil)
			}},
			{"route", routeDB, func() error {
				return routesSvc.Delete(ctx, routing.Requester{Actor: e.petr.Actor, Transport: e.petr.Transport},
					routeDB, nil)
			}},
			{"integration", integrationAM, func() error {
				return integrationsSvc.Delete(ctx, integrations.Requester{Actor: e.petr.Actor,
					Transport: e.petr.Transport}, integrationAM, nil)
			}},
		}
		windows := map[string][3]string{} // ended, active, planned
		for _, o := range objects {
			w, err := e.svc.Create(ctx, e.ci, input(o.objectType, o.id, t0, t0.Add(5*time.Minute)))
			if err != nil {
				t.Fatal(err)
			}
			windows[o.id] = [3]string{w.PublicID}
		}
		e.clock.Advance(6 * time.Minute)
		for _, o := range objects {
			active, err := e.svc.Create(ctx, e.ci, input(o.objectType, o.id, e.clock.Now(),
				e.clock.Now().Add(time.Hour)))
			if err != nil {
				t.Fatal(err)
			}
			planned, err := e.svc.Create(ctx, e.ci, input(o.objectType, o.id, e.clock.Now().Add(2*time.Hour),
				e.clock.Now().Add(3*time.Hour)))
			if err != nil {
				t.Fatal(err)
			}
			windows[o.id] = [3]string{windows[o.id][0], active.PublicID, planned.PublicID}
		}
		e.clock.Advance(time.Minute)
		first := e.count(t, `SELECT coalesce(max(id), 0) FROM audit_log`)
		for _, o := range objects {
			if err := o.remove(); err != nil {
				t.Fatalf("delete the %s: %v", o.objectType, err)
			}
			ended, active, planned := windows[o.id][0], windows[o.id][1], windows[o.id][2]
			w, err := e.svc.Get(ctx, active)
			if err != nil || w.State != maintenance.StateEnded || w.ClosedAt == nil || !w.End.Equal(t0.Add(7*time.Minute)) ||
				e.released(t, active) != "12:07" || e.timerRows(t, active) != "" ||
				e.workRows(t, active) != "maintenance_window_release:window_deleted" {
				t.Errorf("the active window of the %s: %+v, %v; timers %q, rows %q", o.objectType, w, err,
					e.timerRows(t, active), e.workRows(t, active))
			}
			if _, err := e.svc.Get(ctx, planned); !errors.Is(err, maintenance.ErrNotFound) {
				t.Errorf("the planned window of the %s: %v", o.objectType, err)
			}
			if w, err := e.svc.Get(ctx, ended); err != nil || w.ClosedAt != nil || !w.End.Equal(t0.Add(5*time.Minute)) ||
				e.released(t, ended) != "" {
				t.Errorf("the ended window of the %s: %+v, %v", o.objectType, w, err)
			}
		}
		got := e.strings(t, `SELECT action || ' ' || resource_public_id || ' ' || actor_kind || ':' ||
			coalesce(actor_user_id, 0) || ' ' || transport || ' ' || (SELECT string_agg(c->>'pointer', ',')
				FROM jsonb_array_elements(diff) c)
			FROM audit_log WHERE org_id = $1 AND id > $2 AND resource_type = 'maintenance_window' ORDER BY id`,
			e.orgID, first)
		var want []string
		for _, o := range objects {
			by := "user:" + strconv.FormatInt(e.petr.Actor.ID, 10) + " ui "
			want = append(want, maintenance.ActionUpdated+" "+windows[o.id][1]+" "+by+"/end,/closed_at",
				maintenance.ActionDeleted+" "+windows[o.id][2]+" "+by+"/object/type,/object/id,/start,/end")
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("the Audit log:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	})
}

// TestIntegrationRetention is C-34.FR-3 against PostgreSQL: the retention deletes, in batches, the windows that ended
// longer than retention.audit_log before now and whose release is done, with their timers, keeps a window whose
// release row still waits or whose release was never queued until it is done, keeps the others, and a second run
// deletes nothing.
func TestIntegrationRetention(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		// The windows 1 to RetentionBatch+2 were released at their end; the last one never was.
		e.exec(t, `INSERT INTO maintenance_windows (org_id, public_id, object_type, team_id, starts_at, ends_at,
			created_by_user_id, created_at, updated_at, released_at)
			SELECT $1, 'MW' || lpad(i::text, 12, '0'), 'team', (SELECT id FROM teams WHERE public_id = $2),
				$3::timestamptz - interval '400 days' - interval '1 hour', $3::timestamptz - interval '400 days' +
				i * interval '1 second', $4, $3::timestamptz - interval '401 days', $3::timestamptz - interval '401 days',
				CASE WHEN i <= $5 THEN $3::timestamptz - interval '400 days' END
			FROM generate_series(1, $5::int + 1) i`, e.orgID, teamPayments, t0, e.petr.Actor.ID,
			maintenance.RetentionBatch+2)
		kept, err := e.svc.Create(ctx, e.ci, input("team", teamPayments, t0, t0.Add(time.Hour)))
		if err != nil {
			t.Fatal(err)
		}
		e.exec(t, `INSERT INTO open_group_updates (org_id, kind, maintenance_window_id, cause, requested_at)
			SELECT org_id, 'maintenance_window_release', id, 'window_ended', ends_at FROM maintenance_windows
			WHERE public_id = 'MW000000000001'`)
		e.clock.Advance(366 * 24 * time.Hour)
		n, err := e.svc.PruneEnded(ctx, t0)
		if err != nil || n != int64(maintenance.RetentionBatch+1) {
			t.Errorf("pruned %d, %v", n, err)
		}
		left := func(t *testing.T) string {
			t.Helper()
			return strings.Join(e.strings(t, `SELECT public_id || ':' || (SELECT count(*) FROM open_group_updates u
				WHERE u.org_id = w.org_id AND u.maintenance_window_id = w.id) FROM maintenance_windows w ORDER BY id`),
				" ")
		}
		unreleased := fmt.Sprintf("MW%012d", maintenance.RetentionBatch+3)
		if got := left(t); got != "MW000000000001:1 "+unreleased+":0 "+kept.PublicID+":0" {
			t.Errorf("left %s, want the window whose release row waits, the one never released and the one of now", got)
		}
		if n, err := e.svc.PruneEnded(ctx, t0); n != 0 || err != nil {
			t.Errorf("again %d, %v", n, err)
		}
		// Once its release row is done, and once its release is queued, each goes.
		e.exec(t, `DELETE FROM open_group_updates WHERE maintenance_window_id IS NOT NULL`)
		e.exec(t, `UPDATE maintenance_windows SET released_at = ends_at WHERE public_id = $1`, unreleased)
		if n, err := e.svc.PruneEnded(ctx, t0); n != 2 || err != nil || left(t) != kept.PublicID+":0" {
			t.Errorf("the released windows: %d, %v; left %s", n, err, left(t))
		}
		// A year and a day after its end the window of now is kept until its end has fired and its release row is
		// done, then goes with its timers.
		if n, err := e.svc.PruneEnded(ctx, e.clock.Now()); n != 0 || err != nil {
			t.Errorf("the window of now before its end fired: %d, %v", n, err)
		}
		if _, err := e.worker("r1").Round(ctx); err != nil {
			t.Fatal(err)
		}
		if n, err := e.svc.PruneEnded(ctx, e.clock.Now()); n != 0 || err != nil ||
			e.workRows(t, kept.PublicID) != "maintenance_window_release:window_ended" {
			t.Errorf("the window of now while its release row waits: %d, %v, rows %s", n, err,
				e.workRows(t, kept.PublicID))
		}
		e.exec(t, `DELETE FROM open_group_updates WHERE maintenance_window_id IS NOT NULL`)
		if n, err := e.svc.PruneEnded(ctx, e.clock.Now()); n != 1 || err != nil ||
			e.count(t, `SELECT count(*) FROM timers`) != 0 {
			t.Errorf("the window of now: %d, %v", n, err)
		}
		if _, err := e.svc.Get(ctx, kept.PublicID); !errors.Is(err, maintenance.ErrNotFound) {
			t.Errorf("the pruned window reads %v", err)
		}
	})
}

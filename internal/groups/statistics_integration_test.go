// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package groups_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/matchers"
	"github.com/muster-io/muster/internal/organization"
)

// statRow is one summary row of the statistics tests: when it started, its first acknowledgement after the start and
// by whom (0 for nobody), who resolved it (a User, a Service account, or the system with resolvedBySystem) and when
// after the start (an hour after the acknowledgement unless resolve says), its labels, Severity level, Teams,
// Integrations (the env's by default), Reopen count and title ("Stat" by default).
type statRow struct {
	id               int64
	route            int64
	ints             []int64
	reopens          int64
	labels           map[string]string
	severity         string
	title            string
	created          time.Time
	ack              time.Duration
	ackBy            int64
	acked            bool
	resolve          time.Duration
	resolverUser     int64
	resolverAccount  int64
	resolvedBySystem bool
	teams            []int64
}

// statEnv is the integration env with the people and Teams of the statistics tests.
type statEnv struct {
	*env
	route                        int64
	alice, bob, carol, dora      int64
	terraform                    int64
	payments, search, old, gone  int64
	alicePublic, terraformPublic string
	paymentsPublic, searchPublic string
	next                         int64
	alicesActor, terraformsActor audit.Actor
}

func newStatEnv(t *testing.T, e *env) *statEnv {
	t.Helper()
	se := &statEnv{env: e, route: e.route(t, "stats", "stats", "alertname").ID, next: 1000}
	user := func(public, login, status string) int64 {
		t.Helper()
		var deleted any
		if status == "deleted" {
			deleted = t0
		}
		var id int64
		if err := e.d.Pool.QueryRow(t.Context(), `INSERT INTO users (org_id, public_id, login, name, role, source,
			status, deleted_at, created_at, updated_at)
			VALUES ($1, $2, $3, $3, 'responder', 'local', $4, $5, $6, $6) RETURNING id`, e.orgID, public, login, status,
			deleted, t0).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	se.alice, se.alicePublic = user("SR0000000000A1", "alice", "active"), "SR0000000000A1"
	se.bob = user("SR0000000000B1", "bob", "active")
	se.carol = user("SR0000000000C1", "carol", "active")
	se.dora = user("SR0000000000D1", "deleted-user-SR0000000000D1", "deleted")
	se.terraformPublic = "SA0000000000T1"
	if err := e.d.Pool.QueryRow(t.Context(), `INSERT INTO service_accounts (org_id, public_id, name, role, status,
		created_at, updated_at) VALUES ($1, $2, 'terraform', 'responder', 'active', $3, $3) RETURNING id`, e.orgID,
		se.terraformPublic, t0).Scan(&se.terraform); err != nil {
		t.Fatal(err)
	}
	team := func(public, name string, deleted bool) int64 {
		t.Helper()
		var at any
		if deleted {
			at = t0
		}
		var id int64
		if err := e.d.Pool.QueryRow(t.Context(), `INSERT INTO teams (org_id, public_id, name, slug, deleted_at,
			created_at, updated_at) VALUES ($1, $2, $3, lower($3), $4, $5, $5) RETURNING id`, e.orgID, public, name,
			at, t0).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	se.payments, se.paymentsPublic = team("TM0000000000PA", "payments", false), "TM0000000000PA"
	se.search, se.searchPublic = team("TM0000000000SE", "search", false), "TM0000000000SE"
	se.old = team("TM0000000000D1", "old", true)
	se.gone = team("TM0000000000G1", "gone", true)
	if _, err := e.d.Pool.Exec(t.Context(), `INSERT INTO team_users (org_id, team_id, user_id, by_hand, created_at)
		VALUES ($1, $2, $3, true, $4)`, e.orgID, se.payments, se.alice, t0); err != nil {
		t.Fatal(err)
	}
	se.alicesActor = audit.User(se.alice, se.alicePublic)
	se.terraformsActor = audit.ServiceAccount(se.terraform, se.terraformPublic)
	return se
}

// insert writes the summary row r with its Teams.
func (se *statEnv) insert(t *testing.T, r *statRow) {
	t.Helper()
	se.next++
	if r.route == 0 {
		r.route = se.route
	}
	if r.severity == "" {
		r.severity = "warning"
	}
	if r.ints == nil {
		r.ints = []int64{se.intID}
	}
	if r.title == "" {
		r.title = "Stat"
	}
	if r.labels == nil {
		r.labels = map[string]string{}
	}
	labels, _ := json.Marshal(r.labels)
	var firstAck, ackBy, resolvedAt, kind, user, account, reason any
	status := "firing"
	if r.acked || r.ackBy != 0 {
		firstAck = r.created.Add(r.ack)
	}
	if r.ackBy != 0 {
		ackBy = r.ackBy
	}
	if r.resolverUser != 0 || r.resolverAccount != 0 || r.resolvedBySystem {
		after := r.ack + time.Hour
		if r.resolve != 0 {
			after = r.resolve
		}
		status, resolvedAt, kind = "resolved", r.created.Add(after), "user"
		switch {
		case r.resolvedBySystem:
			kind, reason = "system", "resolved"
		case r.resolverUser != 0:
			user = r.resolverUser
		default:
			account = r.resolverAccount
		}
	}
	public := fmt.Sprintf("AG%012d", se.next)
	if err := se.d.Pool.QueryRow(t.Context(), `INSERT INTO alert_groups (org_id, public_id, number, route_id,
		group_key_labels, group_key_values, group_key_sha256, title, common_labels, common_annotations,
		integration_ids, status, severity_level, urgent, resolved_at, resolved_by_kind, resolved_by_user_id,
		resolved_by_service_account_id, resolve_reason, first_acknowledged_at, first_acknowledged_by_user_id,
		reopen_count, created_at, last_changed_at)
		VALUES ($1, $2, $3, $4, '{alertname}', '{}', sha256(convert_to($2::text, 'UTF8')), $18, $5, '{}', $6, $7,
		        $8, false, $9, $10, $11, $12, $13, $14, $15, $16, $17, $17)
		RETURNING id`, se.orgID, public, se.next, r.route, labels, r.ints, status, r.severity, resolvedAt,
		kind, user, account, reason, firstAck, ackBy, r.reopens, r.created, r.title).Scan(&r.id); err != nil {
		t.Fatalf("insert %v: %v", r.labels, err)
	}
	for _, team := range r.teams {
		if _, err := se.d.Pool.Exec(t.Context(), `INSERT INTO alert_group_teams (org_id, alert_group_id, team_id, rule,
			joined_at) VALUES ($1, $2, $3, 'label', $4)`, se.orgID, r.id, team, r.created); err != nil {
			t.Fatal(err)
		}
	}
}

func mustMatchers(t *testing.T, raw ...string) []matchers.Matcher {
	t.Helper()
	var out []matchers.Matcher
	for _, r := range raw {
		m, err := matchers.Parse(r)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

// people is the statistics by people as name/kind/acknowledged first/resolved/median/p95, "-" for a null time and
// "unknown" for the item of nobody.
func people(t *testing.T, e *env, f groups.Filter) []string {
	t.Helper()
	st, err := e.groups.ActorStatistics(t.Context(), f)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range st.Items {
		name := "unknown"
		if it.Actor != nil {
			name = it.Actor.Name + "/" + it.Actor.Kind
			if it.Actor.Deactivated {
				name += "/deactivated"
			}
		}
		m, p := "-", "-"
		if it.TimeToAcknowledge.Median != nil {
			m, p = fmt.Sprint(*it.TimeToAcknowledge.Median), fmt.Sprint(*it.TimeToAcknowledge.P95)
		}
		if it.TimeToAcknowledge.Count != it.AcknowledgedFirst {
			t.Errorf("%s: time to acknowledge counts %d, acknowledged first %d", name, it.TimeToAcknowledge.Count,
				it.AcknowledgedFirst)
		}
		out = append(out, fmt.Sprintf("%s %d %d %s %s", name, it.AcknowledgedFirst, it.Resolved, m, p))
	}
	return out
}

// ackCount is the sum of time_to_acknowledge.count and of alert_group_count over the items of a group_by.
func ackCount(t *testing.T, e *env, groupBy string, f groups.Filter) (int64, int64) {
	t.Helper()
	st, err := e.groups.Statistics(t.Context(), groups.StatisticsRequest{GroupBy: groupBy, Filter: f})
	if err != nil {
		t.Fatal(err)
	}
	var acks, n int64
	for _, it := range st.Items {
		acks, n = acks+it.TimeToAcknowledge.Count, n+it.AlertGroupCount
	}
	return acks, n
}

// TestIntegrationActorStatistics is C-09.FR-28 and C-09.AC-28 on PostgreSQL: Alice acknowledged three Alert Groups
// first, after 2, 4 and 30 minutes, Bob one after 10 minutes, Bob resolved two of Alice's, the Service account
// terraform Bob's and the system Alice's third; a deleted User resolved one nobody acknowledged. By people gives Alice
// 3, 0, a median of 240 and a 95th percentile of 1644 seconds, Bob 1, 2, 600 and 600, the deleted User and terraform
// with 0, 1 and no times, by acknowledged_first_count and then by name; with two Alert Groups acknowledged by nobody
// known, their item comes last with their own times and adds up with By Route (C-09.AC-30); with
// first_acknowledged_by there is no such item.
func TestIntegrationActorStatistics(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		se := newStatEnv(t, e)
		start := t0.Add(-24 * time.Hour)
		rows := []*statRow{
			{ack: 2 * time.Minute, ackBy: se.alice, resolverUser: se.bob},
			{ack: 4 * time.Minute, ackBy: se.alice, resolverUser: se.bob},
			{ack: 30 * time.Minute, ackBy: se.alice, resolvedBySystem: true},
			{ack: 10 * time.Minute, ackBy: se.bob, resolverAccount: se.terraform},
			{resolverUser: se.dora},
			{},
		}
		for i, r := range rows {
			r.created = start.Add(time.Duration(i) * time.Hour)
			r.labels = map[string]string{"cluster": fmt.Sprintf("s%d", i), "scope": "people"}
			se.insert(t, r)
		}
		f := groups.Filter{Matchers: mustMatchers(t, `cluster=~"s.*"`)}
		want := []string{"alice/user 3 0 240 1644", "bob/user 1 2 600 600",
			"deleted-user-SR0000000000D1/user/deactivated 0 1 - -", "terraform/service_account 0 1 - -"}
		if got := people(t, e, f); !slices.Equal(got, want) {
			t.Errorf("by people\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		// The same with an = Matcher, which SQL applies by containment instead of Go, and with no Matcher.
		for _, f := range []groups.Filter{{Matchers: mustMatchers(t, `scope="people"`)}, {}} {
			if got := people(t, e, f); !slices.Equal(got, want) {
				t.Errorf("%v:\n%s", f.Matchers, strings.Join(got, "\n"))
			}
		}
		// Two Alert Groups acknowledged before who made their first acknowledgement was recorded.
		for i, d := range []time.Duration{time.Minute, 3 * time.Minute} {
			se.insert(t, &statRow{created: start.Add(time.Duration(10+i) * time.Hour), ack: d, acked: true,
				labels: map[string]string{"cluster": fmt.Sprintf("u%d", i)}})
		}
		want = append(want, "unknown 2 0 120 174")
		got := people(t, e, groups.Filter{})
		if !slices.Equal(got, want) {
			t.Errorf("with unknown\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		st, err := e.groups.ActorStatistics(t.Context(), groups.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		var sum int64
		for _, it := range st.Items {
			sum += it.AcknowledgedFirst
		}
		if acks, n := ackCount(t, e, groups.ByRoute, groups.Filter{}); acks != sum || sum != 6 || n != 8 {
			t.Errorf("acknowledged first %d, time to acknowledge by route %d of %d", sum, acks, n)
		}
		f = groups.Filter{FirstAcknowledgedBy: se.alicePublic}
		if got := people(t, e, f); !slices.Equal(got, []string{"alice/user 3 0 240 1644", "bob/user 0 2 - -"}) {
			t.Errorf("first acknowledged by alice: %v", got)
		}
		if acks, n := ackCount(t, e, groups.ByRoute, f); acks != 3 || n != 3 {
			t.Errorf("by route, first acknowledged by alice: %d of %d", acks, n)
		}
		f = groups.Filter{FirstAcknowledgedBy: groups.OwnerMe, Me: se.alicesActor}
		if got := people(t, e, f); len(got) != 2 {
			t.Errorf("first acknowledged by me: %v", got)
		}
		// A deleted User can have made a first acknowledgement too; a Service account's id names no User.
		if got := people(t, e, groups.Filter{FirstAcknowledgedBy: "SR0000000000D1"}); len(got) != 0 {
			t.Errorf("first acknowledged by the deleted user: %v", got)
		}
		for _, c := range []struct {
			f    groups.Filter
			code string
		}{
			{groups.Filter{FirstAcknowledgedBy: se.terraformPublic}, groups.CodeUnknownID},
			{groups.Filter{FirstAcknowledgedBy: "SR0000000000ZZ"}, groups.CodeUnknownID},
			{groups.Filter{FirstAcknowledgedBy: groups.OwnerMe, Me: se.terraformsActor}, groups.CodeUnsupported},
			{groups.Filter{Team: groups.TeamMine, Me: se.terraformsActor}, groups.CodeUnsupported},
			{groups.Filter{Team: "TM0000000000ZZ"}, groups.CodeUnknownID},
		} {
			_, err := e.groups.ActorStatistics(t.Context(), c.f)
			_, err2 := e.groups.Statistics(t.Context(), groups.StatisticsRequest{GroupBy: groups.ByTeam, Filter: c.f})
			for _, err := range []error{err, err2} {
				if fe, ok := errors.AsType[*groups.FieldError](err); !ok || fe.Code != c.code {
					t.Errorf("%+v = %v", c.f, err)
				}
			}
		}
	})
}

// itemStats is the totals of an item as count/acknowledged/median/p95/resolved/median/p95, "-" for a null time.
func itemStats(it groups.StatisticsItem) string {
	d := func(s groups.DurationStats) string {
		if s.Median == nil {
			return fmt.Sprintf("%d/-/-", s.Count)
		}
		return fmt.Sprintf("%d/%d/%d", s.Count, *s.Median, *s.P95)
	}
	return fmt.Sprintf("%d/%s/%s", it.AlertGroupCount, d(it.TimeToAcknowledge), d(it.TimeToResolve))
}

// TestIntegrationStatisticsAll is C-40.FR-4, FR-5, C-40.AC-1 and C-40.AC-2 on PostgreSQL: of 5 Alert Groups started in
// the 7 days on two Routes, 2 critical, acknowledged after 2, 4 and 6 minutes and resolved after 10, 20, 40 and 60
// minutes, and 2 in the 7 days before, group_by=all is one item without a subject with 5 Alert Groups, medians of 240
// and 1800 seconds, and days with 2 critical and 3 below critical; its count is the sum of By route, and with one Route
// chosen its totals, medians and 95th percentiles are that Route's. A period of a day goes per hour in the time zone:
// on the half hour in Asia/Kolkata, and twice at 01:00 on the night America/New_York goes back.
func TestIntegrationStatisticsAll(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		se := newStatEnv(t, e)
		ctx := t.Context()
		r2 := e.route(t, "stats2", "stats2", "alertname")
		var r1Public string
		if err := e.d.Pool.QueryRow(ctx, `SELECT public_id FROM routes WHERE id = $1`, se.route).Scan(
			&r1Public); err != nil {
			t.Fatal(err)
		}
		from, to := t0.Add(-7*24*time.Hour), t0
		for _, r := range []*statRow{
			{route: se.route, severity: "critical", created: from.Add(26 * time.Hour), ackBy: se.alice,
				ack: 2 * time.Minute, resolve: 10 * time.Minute, resolverUser: se.bob},
			{route: r2.ID, severity: "critical", created: from.Add(26*time.Hour + time.Minute), ackBy: se.bob,
				ack: 4 * time.Minute, resolve: 20 * time.Minute, resolvedBySystem: true},
			{route: se.route, created: from.Add(50 * time.Hour), acked: true, ack: 6 * time.Minute,
				resolve: 40 * time.Minute, resolverAccount: se.terraform},
			{route: r2.ID, severity: "info", created: from.Add(74 * time.Hour), resolve: time.Hour,
				resolvedBySystem: true},
			{route: se.route, created: from.Add(74*time.Hour + time.Minute)},
			{created: from.Add(-time.Hour)},
			{created: from.Add(-6 * 24 * time.Hour), severity: "critical"},
		} {
			se.insert(t, r)
		}
		read := func(groupBy string, f groups.Filter, zone string) groups.Statistics {
			t.Helper()
			st, err := e.groups.Statistics(ctx, groups.StatisticsRequest{GroupBy: groupBy, Filter: f, TimeZone: zone})
			if err != nil {
				t.Fatal(err)
			}
			return st
		}
		st := read(groups.ByAll, groups.Filter{From: &from, To: &to}, "UTC")
		if len(st.Items) != 1 || st.Items[0].Subject != nil || st.GroupBy != groups.ByAll {
			t.Fatalf("all = %+v", st)
		}
		it := st.Items[0]
		if got := itemStats(it); got != "5/3/240/348/4/1800/3420" || it.PerHour != nil {
			t.Errorf("the 7 days = %s, per hour %v", got, it.PerHour)
		}
		var days []string
		for _, d := range it.PerDay {
			days = append(days, fmt.Sprintf("%s:%d:%d", d.Date.Format(time.DateOnly), d.AlertGroupCount,
				d.CriticalCount))
		}
		if !slices.Equal(days, []string{"2026-10-01:2:2", "2026-10-02:1:0", "2026-10-03:2:0"}) {
			t.Errorf("days %v", days)
		}
		before := from.Add(-7 * 24 * time.Hour)
		if prev := read(groups.ByAll, groups.Filter{From: &before, To: &from}, ""); prev.Items[0].AlertGroupCount != 2 {
			t.Errorf("the 7 days before = %+v", prev.Items[0])
		}
		// C-40.AC-2: the sum of By route, and one Route's item.
		var sum int64
		for _, r := range read(groups.ByRoute, groups.Filter{From: &from, To: &to}, "UTC").Items {
			sum += r.AlertGroupCount
		}
		if sum != it.AlertGroupCount {
			t.Errorf("by route %d, all %d", sum, it.AlertGroupCount)
		}
		for _, route := range []string{r1Public, r2.PublicID} {
			f := groups.Filter{From: &from, To: &to, Routes: []string{route}}
			all, one := read(groups.ByAll, f, "UTC").Items[0], read(groups.ByRoute, f, "UTC").Items[0]
			if itemStats(all) != itemStats(one) || len(all.PerDay) != len(one.PerDay) ||
				all.PerDay[0].CriticalCount != one.PerDay[0].CriticalCount {
				t.Errorf("route %s: all %s %+v, by route %s %+v", route, itemStats(all), all.PerDay, itemStats(one),
					one.PerDay)
			}
		}
		// A day: per hour, in the zone.
		dayFrom, dayTo := from.Add(24*time.Hour), from.Add(48*time.Hour)
		for zone, want := range map[string]string{"UTC": "2026-10-01T14:00:00Z:2:2",
			"Asia/Kolkata": "2026-10-01T13:30:00Z:2:2"} {
			it := read(groups.ByAll, groups.Filter{From: &dayFrom, To: &dayTo}, zone).Items[0]
			var hours []string
			for _, h := range it.PerHour {
				hours = append(hours, fmt.Sprintf("%s:%d:%d", h.Hour.Format(time.RFC3339), h.AlertGroupCount,
					h.CriticalCount))
			}
			if !slices.Equal(hours, []string{want}) || len(it.PerDay) != 0 || it.AlertGroupCount != 2 {
				t.Errorf("%s hours %v, days %v", zone, hours, it.PerDay)
			}
		}
		// 01:30 EDT and 01:30 EST on 1 November 2026 are two hours of New York.
		night := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)
		se.insert(t, &statRow{created: night})
		se.insert(t, &statRow{created: night.Add(time.Hour), severity: "critical"})
		nightFrom, nightTo := night.Add(-90*time.Minute), night.Add(-90*time.Minute+24*time.Hour)
		it = read(groups.ByAll, groups.Filter{From: &nightFrom, To: &nightTo}, "America/New_York").Items[0]
		if len(it.PerHour) != 2 || !it.PerHour[0].Hour.Equal(night.Add(-30*time.Minute)) ||
			!it.PerHour[1].Hour.Equal(night.Add(30*time.Minute)) || it.PerHour[1].CriticalCount != 1 {
			t.Errorf("the night New York goes back = %+v", it.PerHour)
		}
		// That calendar day of New York lasts 25 hours and goes per hour, as does a 24-hour window across the night
		// its clock goes forward; 24 hours and a microsecond of an ordinary day go per day.
		york, err := time.LoadLocation("America/New_York")
		if err != nil {
			t.Fatal(err)
		}
		dayFrom = time.Date(2026, 11, 1, 0, 0, 0, 0, york)
		dayTo = dayFrom.AddDate(0, 0, 1)
		it = read(groups.ByAll, groups.Filter{From: &dayFrom, To: &dayTo}, "America/New_York").Items[0]
		if dayTo.Sub(dayFrom) != 25*time.Hour || len(it.PerHour) != 2 || len(it.PerDay) != 0 {
			t.Errorf("the day New York goes back = %+v", it)
		}
		dayFrom = time.Date(2026, 3, 7, 12, 0, 0, 0, york)
		dayTo = dayFrom.Add(24 * time.Hour)
		if it := read(groups.ByAll, groups.Filter{From: &dayFrom, To: &dayTo}, "America/New_York").Items[0]; it.PerHour ==
			nil {
			t.Errorf("24 hours across the night New York goes forward = %+v", it)
		}
		dayFrom = from.Add(24 * time.Hour)
		dayTo = dayFrom.Add(24*time.Hour + time.Microsecond)
		if it := read(groups.ByAll, groups.Filter{From: &dayFrom, To: &dayTo}, "America/New_York").Items[0]; it.PerHour !=
			nil || len(it.PerDay) == 0 {
			t.Errorf("24 hours and a microsecond = %+v", it)
		}
	})
}

// TestIntegrationTitleStatistics is C-40.FR-7 and C-40.AC-5 on PostgreSQL: three KubePodCrashLooping — one reopened
// twice, two resolved without an acknowledgement —, two NodeDown with one Reopen, on two Routes, two DiskFull and one
// CertExpiring answer KubePodCrashLooping with 3, 2 Reopens and 2 never acknowledged, then NodeDown on both Routes,
// then DiskFull, and no CertExpiring; a Route chosen narrows the titles. Of twelve titles of two Alert Groups and one
// of three, the list stops at dashboard.noisy_alerts, ties by Reopens, then by title.
func TestIntegrationTitleStatistics(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		se := newStatEnv(t, e)
		ctx := t.Context()
		r2 := e.route(t, "stats2", "stats2", "alertname")
		var r1Public string
		if err := e.d.Pool.QueryRow(ctx, `SELECT public_id FROM routes WHERE id = $1`, se.route).Scan(
			&r1Public); err != nil {
			t.Fatal(err)
		}
		from, to := t0.Add(-7*24*time.Hour), t0
		for i, r := range []*statRow{
			{title: "KubePodCrashLooping", reopens: 2},
			{title: "KubePodCrashLooping", resolve: 10 * time.Minute, resolvedBySystem: true},
			{title: "KubePodCrashLooping", resolve: 30 * time.Minute, resolverUser: se.bob},
			{title: "NodeDown", reopens: 1, ackBy: se.alice, ack: time.Minute, resolve: 20 * time.Minute,
				resolverUser: se.alice},
			{title: "NodeDown", route: r2.ID},
			{title: "DiskFull"},
			{title: "DiskFull"},
			{title: "CertExpiring", resolvedBySystem: true},
			{title: "CertExpiring", created: from.Add(-time.Hour)},
		} {
			if r.created.IsZero() {
				r.created = from.Add(time.Duration(i+1) * time.Hour)
			}
			se.insert(t, r)
		}
		read := func(f groups.Filter) []string {
			t.Helper()
			st, err := e.groups.TitleStatistics(ctx, f, "Europe/Berlin")
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, it := range st.Items {
				var routes []string
				for _, r := range it.Routes {
					routes = append(routes, r.Name)
				}
				ttr := "-"
				if it.TimeToResolve.Median != nil {
					ttr = fmt.Sprintf("%d/%d/%d", it.TimeToResolve.Count, *it.TimeToResolve.Median,
						*it.TimeToResolve.P95)
				}
				out = append(out, fmt.Sprintf("%s:%d:%d:%d:%s:%s", it.Title, it.AlertGroupCount, it.ReopenCount,
					it.NeverAcknowledgedCount, ttr, strings.Join(routes, ",")))
			}
			return out
		}
		want := []string{"KubePodCrashLooping:3:2:2:2/1200/1740:stats", "NodeDown:2:1:0:1/1200/1200:stats,stats2",
			"DiskFull:2:0:0:-:stats"}
		if got := read(groups.Filter{From: &from, To: &to}); !slices.Equal(got, want) {
			t.Errorf("titles\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		got := read(groups.Filter{From: &from, To: &to, Routes: []string{r1Public}})
		if !slices.Equal(got, []string{"KubePodCrashLooping:3:2:2:2/1200/1740:stats", "DiskFull:2:0:0:-:stats"}) {
			t.Errorf("titles of the route %v", got)
		}
		if got := read(groups.Filter{From: &from, To: &to, Routes: []string{r2.PublicID}}); len(got) != 0 {
			t.Errorf("titles of the second route %v", got)
		}
		// The order and the limit, in the 7 days after.
		later := to.Add(7 * 24 * time.Hour)
		for i := range 12 {
			title := fmt.Sprintf("T%02d", 12-i)
			for j := range 2 {
				r := &statRow{title: title, created: to.Add(time.Duration(2*i+j+1) * time.Minute)}
				if i == 7 && j == 1 {
					r.reopens = 1
				}
				se.insert(t, r)
			}
		}
		for j := range 3 {
			se.insert(t, &statRow{title: "Z", created: to.Add(time.Duration(30+j) * time.Minute)})
		}
		se.insert(t, &statRow{title: "Alone", created: to.Add(time.Hour)})
		var titles []string
		for _, it := range read(groups.Filter{From: &to, To: &later}) {
			titles = append(titles, strings.SplitN(it, ":", 2)[0])
		}
		if !slices.Equal(titles, []string{"Z", "T05", "T01", "T02", "T03", "T04", "T06", "T07", "T08", "T09"}) ||
			len(titles) != groups.NoisyAlerts {
			t.Errorf("the order %v", titles)
		}
	})
}

// TestIntegrationStatisticsPeriod is C-09.FR-15 and C-09.AC-29 on PostgreSQL: both operations select the Alert
// Groups that started in [from, to): one that started on the last day of a 7-day period and that Alice acknowledged
// first a day after it counts for her, with a time to acknowledge of more than a day; one that started the day before
// the period and that Bob acknowledged first inside it counts for nobody.
func TestIntegrationStatisticsPeriod(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		se := newStatEnv(t, e)
		from, to := t0.Add(-7*24*time.Hour), t0
		se.insert(t, &statRow{created: to.Add(-2 * time.Hour), ack: 26 * time.Hour, ackBy: se.alice,
			labels: map[string]string{"cluster": "late"}})
		se.insert(t, &statRow{created: from.Add(-24 * time.Hour), ack: 25 * time.Hour, ackBy: se.bob,
			labels: map[string]string{"cluster": "early"}})
		f := groups.Filter{From: &from, To: &to}
		if got := people(t, e, f); !slices.Equal(got, []string{"alice/user 1 0 93600 93600"}) {
			t.Errorf("by people %v", got)
		}
		if acks, n := ackCount(t, e, groups.ByRoute, f); acks != 1 || n != 1 {
			t.Errorf("by route %d of %d", acks, n)
		}
		st, err := e.groups.ActorStatistics(t.Context(), f)
		if err != nil || !st.From.Equal(from) || !st.To.Equal(to) {
			t.Errorf("period %+v, %v", st, err)
		}
	})
}

// TestIntegrationTeamStatistics is C-09.FR-29, C-09.AC-31 and C-09.AC-32 on PostgreSQL: with an Alert Group of the
// Teams payments and search, one of payments only, one without a Team and one of the deleted Team old, By Team gives
// payments 2, search 1 and old 1, and no item for the deleted Team gone; with team the items are only that Team, or
// the caller's for mine, and By people only who acted on its Alert Groups. Of four Alert Groups of payments, severity
// critical and namespace="payments" count 2 in every group_by and in By people, also through a Matcher =~ that Go
// applies, and 1 with the first acknowledgement of Alice; route with group_by=integration and integration with
// group_by=route are filters.
func TestIntegrationTeamStatistics(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		se := newStatEnv(t, e)
		start := t0.Add(-24 * time.Hour)
		for i, r := range []*statRow{
			{teams: []int64{se.payments, se.search}, ackBy: se.alice, ack: time.Minute},
			{teams: []int64{se.payments}, ackBy: se.bob, ack: 3 * time.Minute},
			{},
			{teams: []int64{se.old}, resolverUser: se.bob},
		} {
			r.created, r.labels = start.Add(time.Duration(i)*time.Minute), map[string]string{"cluster": fmt.Sprintf("t%d", i)}
			se.insert(t, r)
		}
		f := groups.Filter{Matchers: mustMatchers(t, `cluster=~"t."`)}
		teams := func(f groups.Filter) []string {
			t.Helper()
			st, err := e.groups.Statistics(t.Context(), groups.StatisticsRequest{GroupBy: groups.ByTeam, Filter: f})
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, it := range st.Items {
				out = append(out, fmt.Sprintf("%s:%d:%d:%d", it.Subject.Name, it.AlertGroupCount,
					it.TimeToAcknowledge.Count, len(it.PerDay)))
			}
			return out
		}
		if got := teams(f); !slices.Equal(got, []string{"old:1:0:1", "payments:2:2:1", "search:1:1:1"}) {
			t.Errorf("by team %v", got)
		}
		if got := teams(groups.Filter{}); !slices.Equal(got, []string{"old:1:0:1", "payments:2:2:1", "search:1:1:1"}) {
			t.Errorf("by team without matchers %v", got)
		}
		f.Team = se.searchPublic
		if got := teams(f); !slices.Equal(got, []string{"search:1:1:1"}) {
			t.Errorf("search %v", got)
		}
		if got := people(t, e, f); !slices.Equal(got, []string{"alice/user 1 0 60 60"}) {
			t.Errorf("by people of search %v", got)
		}
		f.Team = se.paymentsPublic
		if got := people(t, e, f); !slices.Equal(got, []string{"alice/user 1 0 60 60", "bob/user 1 0 180 180"}) {
			t.Errorf("by people of payments %v", got)
		}
		f.Team, f.Me = groups.TeamMine, se.alicesActor
		if got := teams(f); !slices.Equal(got, []string{"payments:2:2:1"}) {
			t.Errorf("my teams %v", got)
		}
		if got := teams(groups.Filter{Team: groups.TeamMine, Me: audit.User(se.bob, "SR0000000000B1")}); len(got) != 0 {
			t.Errorf("bob's teams %v", got)
		}

		// C-09.AC-32: four Alert Groups of payments.
		critical := organization.SeverityLevel("critical")
		for i, r := range []*statRow{
			{severity: "critical", labels: map[string]string{"namespace": "payments"}, ackBy: se.alice, ack: time.Minute},
			{severity: "critical", labels: map[string]string{"namespace": "payments"}, ackBy: se.bob, ack: time.Minute},
			{severity: "warning", labels: map[string]string{"namespace": "payments"}},
			{severity: "critical", labels: map[string]string{"namespace": "search"}},
		} {
			r.created, r.teams = start.Add(time.Duration(i)*time.Minute+time.Hour), []int64{se.payments}
			r.labels["cluster"] = fmt.Sprintf("f%d", i)
			se.insert(t, r)
		}
		var routePublic string
		if err := e.d.Pool.QueryRow(t.Context(), `SELECT public_id FROM routes WHERE id = $1`, se.route).Scan(
			&routePublic); err != nil {
			t.Fatal(err)
		}
		var integrationPublic string
		if err := e.d.Pool.QueryRow(t.Context(), `SELECT public_id FROM integrations WHERE id = $1`, se.intID).Scan(
			&integrationPublic); err != nil {
			t.Fatal(err)
		}
		for _, m := range [][]string{{`namespace="payments"`}, {`namespace="payments"`, `cluster=~"f."`}} {
			g := groups.Filter{Severities: []organization.SeverityLevel{critical}, Matchers: mustMatchers(t, m...),
				Routes: []string{routePublic}, Integrations: []string{integrationPublic}}
			for _, by := range []string{groups.ByRoute, groups.ByIntegration, groups.ByTeam} {
				if _, n := ackCount(t, e, by, g); n != 2 {
					t.Errorf("%v by %s: %d", m, by, n)
				}
			}
			if got := people(t, e, g); !slices.Equal(got, []string{"alice/user 1 0 60 60", "bob/user 1 0 60 60"}) {
				t.Errorf("%v by people %v", m, got)
			}
			g.FirstAcknowledgedBy, g.Me = groups.OwnerMe, se.alicesActor
			for _, by := range []string{groups.ByRoute, groups.ByIntegration, groups.ByTeam} {
				if _, n := ackCount(t, e, by, g); n != 1 {
					t.Errorf("%v by %s, first acknowledged by me: %d", m, by, n)
				}
			}
			if got := people(t, e, g); !slices.Equal(got, []string{"alice/user 1 0 60 60"}) {
				t.Errorf("%v by people, first acknowledged by me: %v", m, got)
			}
		}
		yes, no := true, false
		if _, n := ackCount(t, e, groups.ByRoute, groups.Filter{Urgent: &yes}); n != 3 {
			t.Errorf("urgent %d", n)
		}
		if _, n := ackCount(t, e, groups.ByRoute, groups.Filter{Reopened: &no}); n != 8 {
			t.Errorf("not reopened %d", n)
		}
		if _, n := ackCount(t, e, groups.ByRoute, groups.Filter{Reopened: &yes}); n != 0 {
			t.Errorf("reopened %d", n)
		}
	})
}

// TestIntegrationStatisticsAttached is C-37.FR-14, C-37.AC-10 and C-09.FR-15 revised for L2 on PostgreSQL, for every
// read of the statistics (journal D773). Ivan acknowledges #main and attaches #with, #later and #own to it; #later is
// detached and later resolved by Ivan on its own, #own's Alert resolves while it is attached, so the system resolves
// it, and Ivan resolves #main, which resolves #with with it. Before that resolve every Alert Group counts; after it,
// #with — resolved with its main one — is left out of By Route, By Integration, By Team, group_by=all, the noisy alert
// titles, By people, whose Ivan is credited for #main, #later and #own and not for #with, and the people Paged, where
// the Page of Petr on #with counts no more; #later and #own count as any other, with Matchers Go applies and
// first_acknowledged_by too; the list item of #with keeps resolved_with naming #main.
func TestIntegrationStatisticsAttached(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		se := newStatEnv(t, e)
		ctx := t.Context()
		e.route(t, "db", "db", "alertname", "pod")
		e.route(t, "payments", "pay", "alertname", "pod")
		ivanID := e.user(t, "SRAAAAAAAAAAJ1", "ivan")
		petr := e.user(t, "SRAAAAAAAAAAP1", "petr")
		ivan := groups.Caller{Actor: audit.User(ivanID, "SRAAAAAAAAAAJ1"), Transport: audit.TransportAPI,
			Permissions: []auth.Permission{groups.PermissionAcknowledge, groups.PermissionResolve,
				groups.PermissionAttach}}
		const s1 = "2026-10-07T11:00:00Z"
		fire := func(team, pod string) (string, *statRow) {
			e.process(t, gk, alert("firing", s1, "alertname", "DiskFull", "team", team, "pod", pod))
			g := e.groupOf(t, pod)
			r := &statRow{}
			if err := e.d.Pool.QueryRow(ctx, `SELECT id FROM alert_groups WHERE public_id = $1`, g).Scan(
				&r.id); err != nil {
				t.Fatal(err)
			}
			return g, r
		}
		main, mainRow := fire("db", "main")
		with, withRow := fire("pay", "with")
		later, _ := fire("pay", "later")
		own, _ := fire("pay", "own")
		for _, r := range []*statRow{mainRow, withRow} {
			if _, err := e.d.Pool.Exec(ctx, `INSERT INTO alert_group_teams (org_id, alert_group_id, team_id, rule,
				joined_at) VALUES ($1, $2, $3, 'label', $4)`, e.orgID, r.id, se.payments, t0); err != nil {
				t.Fatal(err)
			}
		}
		yes := true
		se.insertPage(t, statPage{group: mainRow, kind: "mention", at: t0, outside: &yes,
			people: map[int64]string{ivanID: "delivered"}}, 0)
		se.insertPage(t, statPage{group: withRow, kind: "mention", at: t0, outside: &yes,
			people: map[int64]string{petr: "delivered"}}, 0)
		if _, err := e.groups.Acknowledge(ctx, ivan, main); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(time.Minute)
		for _, g := range []string{with, later, own} {
			if _, err := e.groups.Attach(ctx, ivan, g, main); err != nil {
				t.Fatal(err)
			}
		}
		from, to := t0.Add(-time.Hour), t0.Add(24*time.Hour)
		period := groups.Filter{From: &from, To: &to}
		count := func(groupBy string, f groups.Filter) map[string]int64 {
			t.Helper()
			st, err := e.groups.Statistics(ctx, groups.StatisticsRequest{GroupBy: groupBy, Filter: f,
				TimeZone: "UTC"})
			if err != nil {
				t.Fatal(err)
			}
			out := map[string]int64{}
			for _, it := range st.Items {
				name := "all"
				if it.Subject != nil {
					name = it.Subject.Name
				}
				if it.AlertGroupCount > 0 {
					out[name] = it.AlertGroupCount
				}
			}
			return out
		}
		if got := count(groups.ByRoute, period); !maps.Equal(got, map[string]int64{"db": 1, "payments": 3}) {
			t.Errorf("while attached, by route %v", got)
		}

		e.clock.Advance(time.Minute)
		if _, err := e.groups.Detach(ctx, ivan, later); err != nil {
			t.Fatal(err)
		}
		e.process(t, gk, alert("resolved", s1, "alertname", "DiskFull", "team", "pay", "pod", "own"))
		e.clock.Advance(time.Minute)
		if _, err := e.groups.Resolve(ctx, ivan, later, nil); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(time.Minute)
		if _, err := e.groups.Resolve(ctx, ivan, main, nil); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups g LEFT JOIN alert_groups m ON m.id = g.resolved_with_id
			WHERE (g.public_id = $1 AND m.public_id = $2 AND g.resolved_by_user_id = $5)
			   OR (g.public_id = $3 AND g.resolved_with_id IS NULL AND g.resolved_by_user_id = $5)
			   OR (g.public_id = $4 AND g.resolved_with_id IS NULL AND g.resolved_by_kind = 'system')`,
			with, main, later, own, ivanID); n != 3 {
			t.Fatalf("%d alert groups resolved as the test sets them up", n)
		}

		for name, c := range map[string]struct {
			groupBy string
			want    map[string]int64
		}{
			"by route":       {groups.ByRoute, map[string]int64{"db": 1, "payments": 2}},
			"by integration": {groups.ByIntegration, map[string]int64{"lab": 3}},
			"by team":        {groups.ByTeam, map[string]int64{"payments": 1}},
			"all":            {groups.ByAll, map[string]int64{"all": 3}},
		} {
			if got := count(c.groupBy, period); !maps.Equal(got, c.want) {
				t.Errorf("%s %v, want %v", name, got, c.want)
			}
		}
		st, err := e.groups.Statistics(ctx, groups.StatisticsRequest{GroupBy: groups.ByAll, Filter: period})
		if err != nil || st.Items[0].TimeToResolve.Count != 3 || st.Items[0].TimeToAcknowledge.Count != 3 {
			t.Errorf("times of the whole selection %+v, %v", st.Items, err)
		}
		if got := people(t, e, period); len(got) != 1 || !strings.HasPrefix(got[0], "ivan/user 3 2 ") {
			t.Errorf("by people %v", got)
		}
		titles, err := e.groups.TitleStatistics(ctx, period, "")
		if err != nil || len(titles.Items) != 1 || titles.Items[0].Title != "DiskFull" ||
			titles.Items[0].AlertGroupCount != 3 || titles.Items[0].TimeToResolve.Count != 3 {
			t.Errorf("noisy alert titles %+v, %v", titles.Items, err)
		}
		if got := pagedPeople(t, e, period); !slices.Equal(got, []string{"ivan:1:0:1:0:3"}) {
			t.Errorf("people paged %v", got)
		}
		rowwise := period
		rowwise.Matchers = mustMatchers(t, `pod=~"main|with|later|own"`)
		if got := count(groups.ByAll, rowwise); !maps.Equal(got, map[string]int64{"all": 3}) {
			t.Errorf("with a Matcher Go applies %v", got)
		}
		byIvan := period
		byIvan.FirstAcknowledgedBy = "SRAAAAAAAAAAJ1"
		if got := count(groups.ByRoute, byIvan); !maps.Equal(got, map[string]int64{"db": 1, "payments": 2}) {
			t.Errorf("acknowledged first by Ivan %v", got)
		}
		var number int64
		if err := e.d.Pool.QueryRow(ctx, `SELECT number FROM alert_groups WHERE public_id = $1`, with).Scan(
			&number); err != nil {
			t.Fatal(err)
		}
		page, err := e.groups.List(ctx, groups.ListRequest{Filter: groups.Filter{Number: &number}, Limit: 1})
		if err != nil || len(page.Groups) != 1 || page.Groups[0].ResolvedWith == nil ||
			page.Groups[0].ResolvedWith.PublicID != main || page.Groups[0].AttachedTo != nil {
			t.Errorf("the list item of #with %+v, %v", page.Groups, err)
		}
	})
}

// TestIntegrationStatisticsPlans checks, against 200,000 summary rows with Teams and first acknowledgements, that
// every statistics query starts from the period on alert_groups_started_idx and never scans alert_groups
// sequentially, with every filter set and with none (design/db/schema.md §4.9): no index is added for them.
func TestIntegrationStatisticsPlans(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		se := newStatEnv(t, e)
		ctx := t.Context()
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO alert_groups (org_id, public_id, number, route_id,
			group_key_labels, group_key_values, group_key_sha256, title, common_labels, common_annotations,
			integration_ids, status, severity_level, urgent, resolved_at, resolved_by_kind, resolved_by_user_id,
			resolve_reason, first_acknowledged_at, first_acknowledged_by_user_id, created_at, last_changed_at)
			SELECT $1, 'AG' || lpad(upper(to_hex(n)), 12, '0'), n, $2, '{alertname}', '{}', sha256(n::text::bytea),
			       'Alert', jsonb_build_object('alertname', 'Alert' || (n % 500), 'namespace', 'ns' || (n % 200)), '{}',
			       ARRAY[$3::bigint], 'resolved', CASE WHEN n % 4 = 0 THEN 'critical' ELSE 'warning' END, false,
			       $4::timestamptz - n * interval '5 minutes' + interval '30 minutes',
			       CASE WHEN n % 3 = 0 THEN 'system' ELSE 'user' END, CASE WHEN n % 3 = 0 THEN NULL ELSE $5::bigint END,
			       CASE WHEN n % 3 = 0 THEN 'resolved' END,
			       CASE WHEN n % 2 = 0 THEN $4::timestamptz - n * interval '5 minutes' + interval '2 minutes' END,
			       CASE WHEN n % 2 = 0 THEN $5::bigint END,
			       $4::timestamptz - n * interval '5 minutes', $4::timestamptz - n * interval '5 minutes'
			FROM generate_series(1, 200000) AS n`, e.orgID, se.route, e.intID, t0, se.alice); err != nil {
			t.Fatal(err)
		}
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO alert_group_teams (org_id, alert_group_id, team_id, rule,
			joined_at) SELECT org_id, id, $1, 'label', created_at FROM alert_groups WHERE number % 5 = 0`,
			se.payments); err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{"alert_groups", "alert_group_teams"} {
			if _, err := e.d.Pool.Exec(ctx, `ANALYZE `+table); err != nil {
				t.Fatal(err)
			}
		}
		capture := &captured{}
		q := dbgen.New(capture)
		none := dbgen.RouteStatisticsParams{TimeZone: "UTC", OrgID: e.orgID, RangeFrom: t0.Add(-groups.ListRange),
			RangeTo: t0, RouteIds: []int64{}, IntegrationIds: []int64{}, Severities: []string{}, TeamIds: []int64{},
			Ids: []int64{}}
		all := none
		all.RouteIds, all.IntegrationIds, all.Severities = []int64{se.route}, []int64{e.intID}, []string{"critical"}
		all.Urgent, all.Reopened = pgtype.Bool{Bool: true, Valid: true}, pgtype.Bool{Bool: false, Valid: true}
		all.TeamSet, all.TeamIds, all.Contains = true, []int64{se.payments}, []byte(`{"namespace":"ns4"}`)
		all.FirstAcknowledgedBy, all.IdsSet, all.Ids = pgtype.Int8{Int64: se.alice, Valid: true}, true, []int64{1, 2, 3}
		actor := func(p dbgen.RouteStatisticsParams) dbgen.ActorStatisticsParams {
			return dbgen.ActorStatisticsParams{OrgID: p.OrgID, RangeFrom: p.RangeFrom, RangeTo: p.RangeTo,
				RouteIds: p.RouteIds, IntegrationIds: p.IntegrationIds, Severities: p.Severities, Urgent: p.Urgent,
				Reopened: p.Reopened, TeamSet: p.TeamSet, TeamIds: p.TeamIds, Contains: p.Contains,
				FirstAcknowledgedBy: p.FirstAcknowledgedBy, IdsSet: p.IdsSet, Ids: p.Ids}
		}
		allParams := func(p dbgen.RouteStatisticsParams, hourly bool) dbgen.AllStatisticsParams {
			return dbgen.AllStatisticsParams{Hourly: hourly, TimeZone: p.TimeZone, OrgID: p.OrgID,
				RangeFrom: p.RangeFrom, RangeTo: p.RangeTo, RouteIds: p.RouteIds, IntegrationIds: p.IntegrationIds,
				Severities: p.Severities, Urgent: p.Urgent, Reopened: p.Reopened, TeamSet: p.TeamSet,
				TeamIds: p.TeamIds, Contains: p.Contains, FirstAcknowledgedBy: p.FirstAcknowledgedBy,
				IdsSet: p.IdsSet, Ids: p.Ids}
		}
		// Every filter of SQL without the ids of the Matchers Go applies.
		sql := all
		sql.IdsSet, sql.Ids = false, []int64{}
		for name, p := range map[string]dbgen.RouteStatisticsParams{"no filter": none, "every filter": all,
			"every filter but the ids": sql} {
			for _, c := range []struct {
				query string
				run   func()
			}{
				{"route", func() { _, _ = q.RouteStatistics(ctx, p) }},
				{"integration", func() { _, _ = q.IntegrationStatistics(ctx, dbgen.IntegrationStatisticsParams(p)) }},
				{"team", func() { _, _ = q.TeamStatistics(ctx, dbgen.TeamStatisticsParams(p)) }},
				{"all", func() { _, _ = q.AllStatistics(ctx, allParams(p, false)) }},
				{"all per hour", func() { _, _ = q.AllStatistics(ctx, allParams(p, true)) }},
				{"title", func() {
					a := actor(p)
					_, _ = q.TitleStatistics(ctx, dbgen.TitleStatisticsParams{OrgID: a.OrgID, RangeFrom: a.RangeFrom,
						RangeTo: a.RangeTo, RouteIds: a.RouteIds, IntegrationIds: a.IntegrationIds,
						Severities: a.Severities, Urgent: a.Urgent, Reopened: a.Reopened, TeamSet: a.TeamSet,
						TeamIds: a.TeamIds, Contains: a.Contains, FirstAcknowledgedBy: a.FirstAcknowledgedBy,
						IdsSet: a.IdsSet, Ids: a.Ids, Lim: groups.NoisyAlerts})
				}},
				{"people", func() { _, _ = q.ActorStatistics(ctx, actor(p)) }},
				{"paged", func() { _, _ = q.PageStatistics(ctx, dbgen.PageStatisticsParams(actor(p))) }},
				{"labels", func() {
					a := actor(p)
					_, _ = q.ListStatisticsGroupLabels(ctx, dbgen.ListStatisticsGroupLabelsParams{OrgID: a.OrgID,
						RangeFrom: a.RangeFrom, RangeTo: a.RangeTo, RouteIds: a.RouteIds,
						IntegrationIds: a.IntegrationIds, Severities: a.Severities, Urgent: a.Urgent,
						Reopened: a.Reopened, TeamSet: a.TeamSet, TeamIds: a.TeamIds, Contains: a.Contains,
						FirstAcknowledgedBy: a.FirstAcknowledgedBy})
				}},
			} {
				c.run()
				plan := explain(t, e, capture)
				if strings.Contains(plan, "Seq Scan on alert_groups") || !strings.Contains(plan, "alert_groups_") {
					t.Errorf("%s, %s:\n%s", c.query, name, plan)
				}
				if name == "no filter" && !strings.Contains(plan, "alert_groups_started_idx") {
					t.Errorf("%s, %s does not start from the period:\n%s", c.query, name, plan)
				}
				t.Logf("%s, %s:\n%s", c.query, name, plan)
			}
		}
	})
}

// TestIntegrationStatisticsFilters is C-09.FR-30 and C-09.AC-29, AC-31, AC-32 on PostgreSQL, table-driven against an
// oracle: two Routes, two Integrations, the Teams payments, search and the deleted old, Alert Groups acknowledged
// first by Alice, Bob, Carol and nobody known, resolved by Users, terraform and the system, with Reopen counts 0 and 1,
// one started exactly at from (in) and one exactly at to (out). Every filter value, without and with a Matcher =~ that
// Go applies and two Alert Groups fail, gives the oracle's numbers of Alert Groups and of those acknowledged
// (time_to_acknowledge.count) By route, By integration and By team, and of acknowledged first and resolved By people,
// every excluded Alert Group having had activity. Alice is in both Teams of the
// Alert Group they share, so team=mine counts it once By route, By integration and By people, and once under each
// Team By team.
func TestIntegrationStatisticsFilters(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		se := newStatEnv(t, e)
		ctx := t.Context()
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO team_users (org_id, team_id, user_id, by_hand, created_at)
			VALUES ($1, $2, $3, true, $4)`, e.orgID, se.search, se.alice, t0); err != nil {
			t.Fatal(err)
		}
		r2 := e.route(t, "stats2", "stats2", "alertname")
		i2, err := e.ints.Create(ctx, by2, integrationInput("lab2"))
		if err != nil {
			t.Fatal(err)
		}
		var r1Public, i1Public string
		if err := e.d.Pool.QueryRow(ctx, `SELECT r.public_id, i.public_id FROM routes r, integrations i
			WHERE r.id = $1 AND i.id = $2`, se.route, e.intID).Scan(&r1Public, &i1Public); err != nil {
			t.Fatal(err)
		}
		r1, i1 := se.route, e.intID
		routeNames := map[int64]string{r1: "stats", r2.ID: "stats2"}
		intNames := map[int64]string{i1: "lab", i2.ID: "lab2"}
		teamNames := map[int64]string{se.payments: "payments", se.search: "search", se.old: "old"}
		people := map[int64]string{se.alice: "alice", se.bob: "bob", se.carol: "carol"}
		from, to := t0.Add(-48*time.Hour), t0.Add(-24*time.Hour)
		at := func(h int) time.Time { return from.Add(time.Duration(h) * time.Hour) }
		labels := func(cluster, ns, keep string) map[string]string {
			return map[string]string{"cluster": cluster, "namespace": ns, "keep": keep}
		}
		rows := []*statRow{
			{route: r1, ints: []int64{i1}, severity: "critical", labels: labels("c1", "payments", "yes"),
				teams: []int64{se.payments, se.search}, ackBy: se.alice, ack: 2 * time.Minute, resolverUser: se.bob},
			{route: r1, ints: []int64{i1, i2.ID}, labels: labels("c2", "payments", "yes"), teams: []int64{se.payments},
				ackBy: se.carol, ack: 4 * time.Minute, resolverAccount: se.terraform, reopens: 1},
			{route: r2.ID, ints: []int64{i2.ID}, severity: "critical", labels: labels("c3", "search", "yes"),
				teams: []int64{se.search}, ackBy: se.bob, ack: 6 * time.Minute, resolverAccount: se.terraform},
			{route: r2.ID, ints: []int64{i1}, labels: labels("c4", "search", "yes"), acked: true, ack: 8 * time.Minute,
				resolverUser: se.alice, reopens: 1},
			{route: r1, ints: []int64{i2.ID}, severity: "critical", labels: labels("c5", "payments", "no"),
				teams: []int64{se.old}, ackBy: se.bob, ack: 10 * time.Minute, resolvedBySystem: true, reopens: 1},
			{route: r2.ID, ints: []int64{i1, i2.ID}, labels: labels("c6", "payments", "no"), teams: []int64{se.payments},
				ackBy: se.alice, ack: 12 * time.Minute, resolverUser: se.carol},
			{route: r1, ints: []int64{i1}, severity: "critical", labels: labels("c7", "search", "yes"),
				teams: []int64{se.search}, resolverUser: se.bob},
			{route: r2.ID, ints: []int64{i1}, labels: labels("c8", "payments", "yes"), teams: []int64{se.payments},
				ackBy: se.carol, ack: time.Minute},
			{route: r1, ints: []int64{i1}, severity: "critical", labels: labels("c9", "payments", "yes"),
				teams: []int64{se.payments, se.search}, ackBy: se.alice, ack: time.Minute, resolverUser: se.bob},
			{route: r2.ID, ints: []int64{i2.ID}, severity: "critical", labels: labels("c10", "payments", "yes"),
				teams: []int64{se.search}, ackBy: se.bob, ack: time.Minute, resolverUser: se.carol},
		}
		for i, r := range rows {
			r.created = at(i + 1)
		}
		rows[7].created, rows[8].created, rows[9].created = from, to, from.Add(-time.Second)
		for _, r := range rows {
			se.insert(t, r)
		}

		type filterCase struct {
			name string
			f    groups.Filter
			keep func(r *statRow) bool
			// teams and ints are the Teams and Integrations that the filter of their kind chooses as items.
			teams, ints []int64
		}
		yes, no := true, false
		critical := []organization.SeverityLevel{"critical"}
		warning := []organization.SeverityLevel{"warning"}
		has := slices.Contains[[]int64]
		overlaps := func(a, b []int64) bool { return slices.ContainsFunc(a, func(id int64) bool { return has(b, id) }) }
		cases := []filterCase{
			{name: "none", keep: func(*statRow) bool { return true }},
			{name: "severity critical", f: groups.Filter{Severities: critical},
				keep: func(r *statRow) bool { return r.severity == "critical" }},
			{name: "severity warning", f: groups.Filter{Severities: warning},
				keep: func(r *statRow) bool { return r.severity == "warning" }},
			{name: "urgent", f: groups.Filter{Urgent: &yes}, keep: func(r *statRow) bool { return r.severity == "critical" }},
			{name: "not urgent", f: groups.Filter{Urgent: &no}, keep: func(r *statRow) bool { return r.severity != "critical" }},
			{name: "reopened", f: groups.Filter{Reopened: &yes}, keep: func(r *statRow) bool { return r.reopens > 0 }},
			{name: "not reopened", f: groups.Filter{Reopened: &no}, keep: func(r *statRow) bool { return r.reopens == 0 }},
			{name: "team payments", f: groups.Filter{Team: se.paymentsPublic},
				keep: func(r *statRow) bool { return has(r.teams, se.payments) }, teams: []int64{se.payments}},
			{name: "team search", f: groups.Filter{Team: se.searchPublic},
				keep: func(r *statRow) bool { return has(r.teams, se.search) }, teams: []int64{se.search}},
			{name: "my teams", f: groups.Filter{Team: groups.TeamMine},
				keep:  func(r *statRow) bool { return overlaps(r.teams, []int64{se.payments, se.search}) },
				teams: []int64{se.payments, se.search}},
			{name: "route stats", f: groups.Filter{Routes: []string{r1Public}},
				keep: func(r *statRow) bool { return r.route == r1 }},
			{name: "route stats2", f: groups.Filter{Routes: []string{r2.PublicID}},
				keep: func(r *statRow) bool { return r.route == r2.ID }},
			{name: "integration lab", f: groups.Filter{Integrations: []string{i1Public}},
				keep: func(r *statRow) bool { return has(r.ints, i1) }, ints: []int64{i1}},
			{name: "integration lab2", f: groups.Filter{Integrations: []string{i2.PublicID}},
				keep: func(r *statRow) bool { return has(r.ints, i2.ID) }, ints: []int64{i2.ID}},
			{name: "namespace=payments", f: groups.Filter{Matchers: mustMatchers(t, `namespace="payments"`)},
				keep: func(r *statRow) bool { return r.labels["namespace"] == "payments" }},
			{name: "namespace!=payments", f: groups.Filter{Matchers: mustMatchers(t, `namespace!="payments"`)},
				keep: func(r *statRow) bool { return r.labels["namespace"] != "payments" }},
			{name: "first acknowledged by alice", f: groups.Filter{FirstAcknowledgedBy: se.alicePublic},
				keep: func(r *statRow) bool { return r.ackBy == se.alice }},
			{name: "first acknowledged by bob", f: groups.Filter{FirstAcknowledgedBy: "SR0000000000B1"},
				keep: func(r *statRow) bool { return r.ackBy == se.bob }},
			{name: "first acknowledged by me", f: groups.Filter{FirstAcknowledgedBy: groups.OwnerMe},
				keep: func(r *statRow) bool { return r.ackBy == se.alice }},
			{name: "critical and namespace=payments", f: groups.Filter{Severities: critical,
				Matchers: mustMatchers(t, `namespace="payments"`)},
				keep: func(r *statRow) bool { return r.severity == "critical" && r.labels["namespace"] == "payments" }},
		}
		inPeriod := func(r *statRow) bool { return !r.created.Before(from) && r.created.Before(to) }
		subjects := func(st groups.Statistics) []string {
			var out []string
			for _, it := range st.Items {
				if it.AlertGroupCount > 0 {
					out = append(out, fmt.Sprintf("%s:%d:%d", it.Subject.Name, it.AlertGroupCount,
						it.TimeToAcknowledge.Count))
				}
			}
			slices.Sort(out)
			return out
		}
		counted := func(m map[string][2]int) []string {
			var out []string
			for name, c := range m {
				out = append(out, fmt.Sprintf("%s:%d:%d", name, c[0], c[1]))
			}
			slices.Sort(out)
			return out
		}
		check := func(c filterCase) {
			t.Helper()
			f := c.f
			f.From, f.To, f.Me = &from, &to, se.alicesActor
			byRoute, byInt, byTeam, byPeople := map[string][2]int{}, map[string][2]int{}, map[string][2]int{},
				map[string][2]int{}
			add := func(m map[string][2]int, key string, ack, resolved int) {
				v := m[key]
				m[key] = [2]int{v[0] + ack, v[1] + resolved}
			}
			// The whole selection: count, acknowledged, critical, and for the title Stat the Reopens and the
			// resolved ones never acknowledged.
			var all, allAcked, critical, reopens, never int
			for _, r := range rows {
				if !inPeriod(r) || !c.keep(r) {
					continue
				}
				ack := 0
				if r.acked || r.ackBy != 0 {
					ack = 1
				}
				all, allAcked, reopens = all+1, allAcked+ack, reopens+int(r.reopens)
				if r.severity == "critical" {
					critical++
				}
				if ack == 0 && (r.resolverUser != 0 || r.resolverAccount != 0 || r.resolvedBySystem) {
					never++
				}
				add(byRoute, routeNames[r.route], 1, ack)
				for _, id := range r.ints {
					if c.ints == nil || has(c.ints, id) {
						add(byInt, intNames[id], 1, ack)
					}
				}
				for _, id := range r.teams {
					if c.teams == nil || has(c.teams, id) {
						add(byTeam, teamNames[id], 1, ack)
					}
				}
				switch {
				case r.ackBy != 0:
					add(byPeople, people[r.ackBy], 1, 0)
				case r.acked:
					add(byPeople, "unknown", 1, 0)
				}
				switch {
				case r.resolverUser != 0:
					add(byPeople, people[r.resolverUser], 0, 1)
				case r.resolverAccount != 0:
					add(byPeople, "terraform", 0, 1)
				}
			}
			for _, v := range []struct {
				groupBy string
				want    map[string][2]int
			}{{groups.ByRoute, byRoute}, {groups.ByIntegration, byInt}, {groups.ByTeam, byTeam}} {
				st, err := e.groups.Statistics(ctx, groups.StatisticsRequest{GroupBy: v.groupBy, Filter: f})
				if err != nil {
					t.Fatalf("%s by %s: %v", c.name, v.groupBy, err)
				}
				if got, want := subjects(st), counted(v.want); !slices.Equal(got, want) {
					t.Errorf("%s by %s: %v, want %v", c.name, v.groupBy, got, want)
				}
			}
			// group_by=all, C-40.AC-2: the selection of the others, the days with their critical ones.
			whole, err := e.groups.Statistics(ctx, groups.StatisticsRequest{GroupBy: groups.ByAll, Filter: f})
			if err != nil {
				t.Fatalf("%s of all: %v", c.name, err)
			}
			// The period is a day, so it goes per hour.
			days := 0
			for _, d := range whole.Items[0].PerDay {
				days += int(d.CriticalCount)
			}
			for _, h := range whole.Items[0].PerHour {
				days += int(h.CriticalCount)
			}
			if it := whole.Items[0]; it.AlertGroupCount != int64(all) || it.TimeToAcknowledge.Count != int64(allAcked) ||
				days != critical {
				t.Errorf("%s of all: %d/%d/%d, want %d/%d/%d", c.name, it.AlertGroupCount, it.TimeToAcknowledge.Count,
					days, all, allAcked, critical)
			}
			ts, err := e.groups.TitleStatistics(ctx, f, "")
			if err != nil {
				t.Fatalf("%s per title: %v", c.name, err)
			}
			var titles, wantTitles []string
			for _, it := range ts.Items {
				titles = append(titles, fmt.Sprintf("%s:%d:%d:%d", it.Title, it.AlertGroupCount, it.ReopenCount,
					it.NeverAcknowledgedCount))
			}
			if all > 1 {
				wantTitles = []string{fmt.Sprintf("Stat:%d:%d:%d", all, reopens, never)}
			}
			if !slices.Equal(titles, wantTitles) {
				t.Errorf("%s per title: %v, want %v", c.name, titles, wantTitles)
			}
			st, err := e.groups.ActorStatistics(ctx, f)
			if err != nil {
				t.Fatalf("%s by people: %v", c.name, err)
			}
			var got []string
			for _, it := range st.Items {
				name := "unknown"
				if it.Actor != nil {
					name = it.Actor.Name
				}
				got = append(got, fmt.Sprintf("%s:%d:%d", name, it.AcknowledgedFirst, it.Resolved))
			}
			slices.Sort(got)
			if want := counted(byPeople); !slices.Equal(got, want) {
				t.Errorf("%s by people: %v, want %v", c.name, got, want)
			}
		}
		for _, c := range cases {
			check(c)
			// The same with a Matcher =~ that Go applies, which the Alert Groups with keep=no fail.
			c.name += ` and keep=~"y.*"`
			c.f.Matchers = append(slices.Clone(c.f.Matchers), mustMatchers(t, `keep=~"y.*"`)...)
			keep := c.keep
			c.keep = func(r *statRow) bool { return keep(r) && r.labels["keep"] == "yes" }
			check(c)
		}
	})
}

// statPage is a Page of the statistics of the people Paged: its Alert Group, its kind, when it was made, whether it
// was made outside Working hours (nil without the record, as before migration 0061), the Team of a page_team step,
// its people with their outcomes, and the call it joined.
type statPage struct {
	group   *statRow
	kind    string
	at      time.Time
	outside *bool
	team    int64
	people  map[int64]string
	call    int64
}

// insertPage writes p with its people, as groups writes a Page and its outcomes: a Page that reached nobody ended
// not_delivered.
func (se *statEnv) insertPage(t *testing.T, p statPage, connection int64) int64 {
	t.Helper()
	ctx := t.Context()
	state, ended := "pending", any(nil)
	for _, outcome := range p.people {
		if outcome != "pending" {
			state, ended = outcome, p.at.Add(time.Minute)
		}
	}
	var importance, team, gw, call, direct any
	switch {
	case p.team != 0:
		team = p.team
	case p.kind == "call":
		importance, gw = "important", connection
	case p.kind == groups.PageKindDirectMessage:
		importance, direct = "important", connection
	default:
		importance = "important"
	}
	if p.call != 0 {
		call = p.call
	}
	var reason any
	if state == "not_delivered" {
		reason = "no_account_link"
	}
	var page int64
	if err := se.d.Pool.QueryRow(ctx, `INSERT INTO pages (org_id, alert_group_id, step_number, kind, team_id,
		importance, state, reason, created_at, ended_at, gateway_connection_id, gateway_call_id, outside_working_hours,
		destination_types, direct_connection_id)
		VALUES ($1, $2, 1, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, '{}', $13) RETURNING id`, se.orgID,
		p.group.id, p.kind, team, importance, state, reason, p.at, ended, gw, call, p.outside, direct).Scan(&page); err != nil {
		t.Fatal(err)
	}
	for user, outcome := range p.people {
		var reason any
		if outcome == "not_delivered" {
			reason = "no_account_link"
		}
		if _, err := se.d.Pool.Exec(ctx, `INSERT INTO page_users (org_id, page_id, user_id, outcome, reason)
			VALUES ($1, $2, $3, $4, $5)`, se.orgID, page, user, outcome, reason); err != nil {
			t.Fatal(err)
		}
	}
	return page
}

// pagedPeople is the statistics of the people Paged as login:paged:calls:outside:not reached:acknowledged first.
func pagedPeople(t *testing.T, e *env, f groups.Filter) []string {
	t.Helper()
	st, err := e.groups.PageStatistics(t.Context(), f)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range st.Items {
		out = append(out, fmt.Sprintf("%s:%d:%d:%d:%d:%d", it.User.Login, it.Paged, it.Calls, it.OutsideWorkingHours,
			it.NotReached, it.AcknowledgedFirst))
	}
	return out
}

// A Mention with different failures per person has no shared reason. It still counts for both.
func TestIntegrationPageStatisticsMixedMention(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		se := newStatEnv(t, e)
		ctx := t.Context()
		r := &statRow{created: t0.Add(-time.Hour)}
		se.insert(t, r)
		outside := true
		id := se.insertPage(t, statPage{group: r, kind: groups.PageKindMention, at: r.created, outside: &outside,
			people: map[int64]string{se.alice: groups.PageNotDelivered, se.bob: groups.PageNotDelivered}}, 0)
		if _, err := e.d.Pool.Exec(ctx, `UPDATE page_users SET reason=$1 WHERE page_id=$2 AND user_id=$3`,
			groups.PageRepliesFailed, id, se.alice); err != nil {
			t.Fatal(err)
		}
		if _, err := e.d.Pool.Exec(ctx, `UPDATE pages SET reason=NULL WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
		if got := pagedPeople(t, e, groups.Filter{}); !slices.Equal(got, []string{"alice:1:0:1:1:0", "bob:1:0:1:1:0"}) {
			t.Errorf("mixed Mention: %v", got)
		}
		st, err := e.groups.PageStatistics(ctx, groups.Filter{})
		if err != nil || st.OutsideWorkingHoursSince == nil || !st.OutsideWorkingHoursSince.Equal(r.created) {
			t.Fatalf("first recorded Mention: %+v, %v", st, err)
		}
	})
}

// TestIntegrationPageStatistics is C-40.FR-6 and C-40.AC-4 on PostgreSQL. Petr is Paged importantly on #1 and #2, his
// rule a Mention and a call, outside Working hours on #1 and inside on #2, where his Mention finds no Account link;
// both calls joined one call; he acknowledged #1 first. On #2 the Team payments is Paged, Alice by a Page without the
// record (before migration 0061) and Bob an hour after the period ends; the deleted Dora is Paged on #1, and Petr on an
// Alert Group of a month ago. Petr also has a direct message without a link on #1. The last 7 days report
// 2 Mentions, 2 calls, 1 direct message, 3 outside, 2 not
// reached and 1 acknowledged first, then Alice and Bob with one Page each inside, by name; the Team, Dora and Carol,
// who acknowledged #3 first but whose only Page was dropped, are not rows. The record starts at the earliest Page,
// whatever the period. The filters select the Alert Groups as the other statistics do: with the Team of #1 alone the
// call that combined both counts once, and so does first_acknowledged_by and a Matcher that Go applies.
func TestIntegrationPageStatistics(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		se := newStatEnv(t, e)
		ctx := t.Context()
		petr := e.user(t, "SR0000000000P1", "petr")
		var gateway, call int64
		if err := e.d.Pool.QueryRow(ctx, `INSERT INTO connections (org_id, public_id, type, name,
			mattermost_server_url, bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit,
			limiter_per_seconds, created_at, updated_at) VALUES ($1, 'CNAAAAAAAAAAG1', 'mattermost', 'gateway',
			'https://mm.example.org', '\x00', 'k1', $2, 1000, 1, $2, $2) RETURNING id`, e.orgID, t0).Scan(
			&gateway); err != nil {
			t.Fatal(err)
		}
		r1 := &statRow{created: t0.Add(-48 * time.Hour), ackBy: petr, ack: 7 * time.Minute, teams: []int64{se.payments},
			labels: map[string]string{"cluster": "a"}}
		r2 := &statRow{created: t0.Add(-24 * time.Hour), labels: map[string]string{"cluster": "b"}}
		r3 := &statRow{created: t0.Add(-12 * time.Hour), ackBy: se.carol, labels: map[string]string{"cluster": "c"}}
		old := &statRow{created: t0.Add(-30 * 24 * time.Hour), labels: map[string]string{"cluster": "o"}}
		for _, r := range []*statRow{r1, r2, r3, old} {
			se.insert(t, r)
		}
		if err := e.d.Pool.QueryRow(ctx, `INSERT INTO gateway_calls (org_id, public_id, connection_id, user_id, state,
			language, notification_id, first_attempt_at, attempts, ended_at, created_at)
			VALUES ($1, 'CA0000000000C1', $2, $3, 'accepted', 'en', 'n1', $4, 1, $4, $5) RETURNING id`, e.orgID,
			gateway, petr, r2.created.Add(6*time.Minute), r1.created).Scan(&call); err != nil {
			t.Fatal(err)
		}
		for _, r := range []*statRow{r1, r2} {
			if _, err := e.d.Pool.Exec(ctx, `INSERT INTO gateway_call_items (org_id, call_id, alert_group_id, queued_at)
				VALUES ($1, $2, $3, $4)`, e.orgID, call, r.id, r.created); err != nil {
				t.Fatal(err)
			}
		}
		yes, no := true, false
		// A pending Page counts. A stop preserves its record but removes it from statistics.
		pending := se.insertPage(t, statPage{group: r3, kind: groups.PageKindDirectMessage, at: r3.created,
			outside: &yes, people: map[int64]string{se.carol: groups.PagePending}}, gateway)
		directOnly := func(state string) {
			t.Helper()
			st, err := e.groups.PageStatistics(ctx, groups.Filter{})
			if err != nil {
				t.Fatal(err)
			}
			if state == groups.PagePending {
				if len(st.Items) != 1 || st.Items[0].DirectMessages != 1 || st.Items[0].OutsideWorkingHours != 1 ||
					st.OutsideWorkingHoursSince == nil || !st.OutsideWorkingHoursSince.Equal(r3.created) {
					t.Errorf("pending direct message: %+v", st)
				}
			} else if len(st.Items) != 0 || st.OutsideWorkingHoursSince != nil {
				t.Errorf("only direct messages (%s): %+v, %v", state, st, err)
			}
			var stored bool
			if err := e.d.Pool.QueryRow(ctx, `SELECT outside_working_hours FROM pages
				WHERE org_id=$1 AND id=$2 AND state=$3`, e.orgID, pending, state).Scan(&stored); err != nil || !stored {
				t.Fatalf("direct message %s: outside Working hours %v, %v", state, stored, err)
			}
		}
		directOnly(groups.PagePending)
		if err := groups.EndDroppedDirectPages(ctx, e.d.Pool, e.orgID, r3.id, []int64{pending}, r3.created.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		directOnly(groups.PageNotDelivered)
		// The first recorded Page can be a direct message outside the period. A direct Page
		// without a queue row counts even when the Account link had already gone.
		se.insertPage(t, statPage{group: old, kind: groups.PageKindDirectMessage, at: old.created,
			outside: &yes, people: map[int64]string{petr: groups.PagePending}}, gateway)
		se.insertPage(t, statPage{group: r1, kind: groups.PageKindDirectMessage, at: r1.created,
			outside: &yes, people: map[int64]string{petr: groups.PageNotDelivered}}, gateway)
		first := old.created.Add(time.Minute)
		for _, p := range []statPage{
			{group: old, kind: "mention", at: first, outside: &no, people: map[int64]string{petr: "delivered"}},
			{group: r1, kind: "mention", at: r1.created.Add(time.Minute), outside: &yes,
				people: map[int64]string{petr: "delivered", se.dora: "delivered"}},
			{group: r1, kind: "call", at: r1.created.Add(6 * time.Minute), outside: &yes,
				people: map[int64]string{petr: "delivered"}, call: call},
			{group: r2, kind: "mention", at: r2.created.Add(time.Minute), outside: &no,
				people: map[int64]string{petr: "not_delivered"}},
			{group: r2, kind: "call", at: r2.created.Add(6 * time.Minute), outside: &no,
				people: map[int64]string{petr: "delivered"}, call: call},
			{group: r2, kind: "mention", at: r2.created.Add(2 * time.Minute), outside: &yes, team: se.payments},
			{group: r2, kind: "mention", at: old.created.Add(-time.Hour), people: map[int64]string{se.alice: "pending"}},
			{group: r2, kind: "mention", at: t0.Add(time.Hour), outside: &yes, people: map[int64]string{se.bob: "pending"}},
		} {
			se.insertPage(t, p, gateway)
		}
		want := []string{"petr:2:2:3:2:1", "alice:1:0:0:0:0", "bob:1:0:1:0:0"}
		if got := pagedPeople(t, e, groups.Filter{}); !slices.Equal(got, want) {
			t.Errorf("paged\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		st, err := e.groups.PageStatistics(ctx, groups.Filter{})
		if err != nil || st.OutsideWorkingHoursSince == nil || !st.OutsideWorkingHoursSince.Equal(old.created) ||
			len(st.Items) != 3 || st.Items[0].DirectMessages != 1 ||
			st.Items[0].User.PublicID != "SR0000000000P1" || st.Items[0].User.Kind != "user" ||
			st.Items[0].User.Name != "petr" || st.Items[0].User.Deactivated {
			t.Errorf("statistics = %+v, %v", st, err)
		}
		for name, f := range map[string]groups.Filter{
			"team":                  {Team: se.paymentsPublic},
			"first acknowledged by": {FirstAcknowledgedBy: "SR0000000000P1"},
			"matcher":               {Matchers: mustMatchers(t, `cluster=~"a|c"`)},
		} {
			if got := pagedPeople(t, e, f); !slices.Equal(got, []string{"petr:1:1:3:1:1"}) {
				t.Errorf("%s: %v", name, got)
			}
		}
		if got := pagedPeople(t, e, groups.Filter{Matchers: mustMatchers(t, `cluster="o"`)}); len(got) != 0 {
			t.Errorf("outside the period: %v", got)
		}
		from := old.created.Add(-time.Hour)
		if got := pagedPeople(t, e, groups.Filter{From: &from, Matchers: mustMatchers(t, `cluster="o"`)}); !slices.Equal(
			got, []string{"petr:1:0:1:0:0"}) {
			t.Errorf("a month ago: %v", got)
		}
		// Nothing recorded yet: no moment.
		if _, err := e.d.Pool.Exec(ctx, `UPDATE pages SET outside_working_hours = NULL
			WHERE org_id = $1`, e.orgID); err != nil {
			t.Fatal(err)
		}
		st, err = e.groups.PageStatistics(ctx, groups.Filter{})
		if err != nil || st.OutsideWorkingHoursSince != nil || st.Items[0].OutsideWorkingHours != 0 {
			t.Errorf("without the record = %+v, %v", st, err)
		}
	})
}

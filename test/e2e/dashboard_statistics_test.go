// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/pkg/apiclient"
)

// TestDashboardStatistics is S-223 against `muster dev`, with E2E_REPLICAS=2 the reads on the second replica, as its
// Verification through the generated client: of 5 Alert Groups in the 7 days, 2 critical — one by the Organization's
// own mapping of P1 to critical —, acknowledged after 2, 4 and 6 minutes and resolved after 10, 20, 40 and 60 minutes
// on the development clock, and 2 in the 7 days before, group_by=all reads 5 with medians of 240 and 1800 seconds and 2
// critical on their days (C-40.AC-1); its count is the sum of By route and one Route's item has that Route's numbers
// (C-40.AC-2); a day goes per hour; the noisy titles of C-40.AC-5; and the Permission of both reads (C-40.AC-6).
func TestDashboardStatistics(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	reader := h.Replicas[len(h.Replicas)-1]
	admin := newAgent(t, r.App)
	if a := admin.signIn(devmode.AdminEmail, devmode.AdminPassword); a.status != http.StatusCreated {
		t.Fatalf("sign in = %d %s", a.status, a.body)
	}
	perms, _ := json.Marshal(admin.json(http.MethodGet, "/api/v1/me", "", http.StatusOK)["permissions"])
	A := patClient{t: t, base: r.App, token: admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens",
		`{"name":"dashboard","permissions":`+string(perms)+`}`, http.StatusCreated)["value"].(string)}
	NP := patClient{t: t, base: r.App, token: admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens",
		`{"name":"routes only","permissions":["routes:read"]}`, http.StatusCreated)["value"].(string)}
	_, V := personWithToken(t, admin, r.App, "victor", "viewer")
	_, RS := personWithToken(t, admin, r.App, "rita", "responder")
	client := func(c *patClient) *apiclient.ClientWithResponses {
		t.Helper()
		var opts []apiclient.ClientOption
		if c != nil {
			opts = append(opts, apiclient.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
				req.Header.Set("Authorization", "Bearer "+c.token)
				return nil
			}))
		}
		cl, err := apiclient.NewClientWithResponses(reader.App+"/api/v1", opts...)
		if err != nil {
			t.Fatal(err)
		}
		return cl
	}
	all := func(c patClient, p apiclient.GetAlertGroupStatisticsParams) apiclient.AlertGroupStatisticsItem {
		t.Helper()
		p.GroupBy = apiclient.GetAlertGroupStatisticsParamsGroupByAll
		resp, err := client(&c).GetAlertGroupStatisticsWithResponse(t.Context(), &p)
		if err != nil || resp.JSON200 == nil || len(resp.JSON200.Items) != 1 || !resp.JSON200.Items[0].Subject.IsNull() ||
			resp.JSON200.GroupBy != apiclient.AlertGroupStatisticsGroupByAll {
			t.Fatalf("all = %v %s", err, resp.Body)
		}
		return resp.JSON200.Items[0]
	}
	byRoute := func(p apiclient.GetAlertGroupStatisticsParams) []apiclient.AlertGroupStatisticsItem {
		t.Helper()
		p.GroupBy = apiclient.GetAlertGroupStatisticsParamsGroupByRoute
		resp, err := client(&A).GetAlertGroupStatisticsWithResponse(t.Context(), &p)
		if err != nil || resp.JSON200 == nil {
			t.Fatalf("by route = %v %s", err, resp.Body)
		}
		return resp.JSON200.Items
	}
	median := func(d apiclient.DurationStats) float64 {
		if d.MedianSeconds.IsNull() {
			return -1
		}
		return float64(d.MedianSeconds.MustGet())
	}
	near := func(got, want, slack float64) bool { return got >= want && got <= want+slack }
	clock := func(seconds int) { advance(t, r, seconds) }

	// The Organization's own mapping: the severity P1 is critical (C-26.FR-8).
	if a := putOrganization(A, func(m map[string]any) {
		m["severity_mapping"] = append(m["severity_mapping"].([]any), map[string]any{"value": "P1",
			"level": "critical"})
	}); a.status != http.StatusOK {
		t.Fatalf("map P1 = %d %s", a.status, a.body)
	}
	s := newAlertSource(t, h, r, A, "dash")
	s2 := newAlertSource(t, h, r, A, "dash2")
	dash := []string{`scope="dash"`}

	// Two Alert Groups in the 7 days before, one critical.
	s.start("prev1", "PrevOne", "warning")
	s.start("prev2", "PrevTwo", "critical")
	clock(7*24*3600 + 3600)

	// C-40.AC-1.
	began := time.Now()
	g1 := s.start("d1", "DashOne", "critical")
	g2 := s.start("d2", "DashTwo", "P1")
	g3 := s.start("d3", "DashThree", "warning")
	s.start("d4", "DashFour", "warning")
	s.start("d5", "DashFive", "info")
	for _, g := range []string{g1, g2, g3} {
		clock(120)
		RS.json(http.MethodPost, "/api/v1/alert-groups/"+g+"/acknowledge", "", http.StatusOK)
	}
	for i, group := range []string{"d1", "d2", "d3", "d4"} {
		clock([]int{240, 600, 1200, 1200}[i])
		s.end(group, "a")
	}
	slack := math.Ceil(time.Since(began).Seconds()) + 1
	if g := A.json(http.MethodGet, "/api/v1/alert-groups/"+g2, "", http.StatusOK); g["severity_level"] != "critical" ||
		g["urgent"] != true {
		t.Errorf("P1 is not critical: %v %v", g["severity_level"], g["urgent"])
	}
	now := readClock(t, r).Now.UTC()
	from := now.Add(-7 * 24 * time.Hour)
	week := apiclient.GetAlertGroupStatisticsParams{From: &from, To: &now, Label: &dash}
	it := all(A, week)
	critical := func(days []apiclient.StatisticsDay) int {
		n := 0
		for _, d := range days {
			n += d.CriticalCount
		}
		return n
	}
	if it.AlertGroupCount != 5 || it.TimeToAcknowledge.Count != 3 || !near(median(it.TimeToAcknowledge), 240, slack) ||
		it.TimeToResolve.Count != 4 || !near(median(it.TimeToResolve), 1800, slack) || critical(it.PerDay) != 2 ||
		it.PerHour != nil {
		t.Errorf("the 7 days = %+v, slack %v", it, slack)
	}
	urgent := true
	u := all(A, apiclient.GetAlertGroupStatisticsParams{From: &from, To: &now, Label: &dash, Urgent: &urgent})
	if u.AlertGroupCount != 2 || critical(u.PerDay) != 2 {
		t.Errorf("urgent = %+v", u)
	}
	before := from.Add(-7 * 24 * time.Hour)
	prev := all(A, apiclient.GetAlertGroupStatisticsParams{From: &before, To: &from, Label: &dash})
	if prev.AlertGroupCount != 2 || critical(prev.PerDay) != 1 {
		t.Errorf("the 7 days before = %+v", prev)
	}
	// C-40.AC-2: the sum of By route, and the item of one Route.
	total := 0
	for _, item := range byRoute(week) {
		total += item.AlertGroupCount
	}
	if total != it.AlertGroupCount {
		t.Errorf("by route %d, all %d", total, it.AlertGroupCount)
	}
	one := week
	one.Route = &[]string{s.route}
	stats := func(i apiclient.AlertGroupStatisticsItem) string {
		d := func(s apiclient.DurationStats) string {
			return fmt.Sprintf("%d/%v/%v", s.Count, s.MedianSeconds, s.P95Seconds)
		}
		return fmt.Sprintf("%d %s %s", i.AlertGroupCount, d(i.TimeToAcknowledge), d(i.TimeToResolve))
	}
	if a, b := stats(all(A, one)), stats(byRoute(one)[0]); a != b {
		t.Errorf("the route's item %s, all with the route %s", b, a)
	}
	// A day: per hour, in the time zone, with the critical ones.
	day := now.Add(-24 * time.Hour)
	zone := "Asia/Kolkata"
	hours := all(A, apiclient.GetAlertGroupStatisticsParams{From: &day, To: &now, Label: &dash, TimeZone: &zone})
	n, c := 0, 0
	if hours.PerHour != nil {
		for _, h := range *hours.PerHour {
			n, c = n+h.AlertGroupCount, c+h.CriticalCount
			if h.Hour.Minute() != 30 {
				t.Errorf("an hour of %s at %s", zone, h.Hour)
			}
		}
	}
	if hours.PerHour == nil || len(*hours.PerHour) > 25 || len(hours.PerDay) != 0 || n != 5 || c != 2 {
		t.Errorf("per hour = %+v", hours)
	}

	// C-40.AC-5: the noisy alerts.
	s.start("k1", "KubePodCrashLooping", "warning")
	s.start("k2", "KubePodCrashLooping", "warning")
	s.start("k3", "KubePodCrashLooping", "warning")
	s.start("n1", "NodeDown", "warning")
	s2.start("n2", "NodeDown", "warning")
	s.start("df1", "DiskFull", "warning")
	s.start("df2", "DiskFull", "warning")
	s.start("c1", "CertExpiring", "warning")
	s.end("k2", "a")
	s.end("k3", "a")
	for _, re := range [][3]string{{"k1", "a", "b"}, {"k1", "b", "c"}, {"n1", "a", "b"}} {
		s.end(re[0], re[1])
		clock(60)
		s.fire(re[0], re[2], "warning")
		s.notify(re[0], "new alerts")
	}
	now = readClock(t, r).Now.UTC()
	from = now.Add(-7 * 24 * time.Hour)
	both := []string{`scope=~"dash2?"`}
	titles := func(c *patClient, p apiclient.GetAlertTitleStatisticsParams) *apiclient.GetAlertTitleStatisticsResponse {
		t.Helper()
		resp, err := client(c).GetAlertTitleStatisticsWithResponse(t.Context(), &p)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	resp := titles(&A, apiclient.GetAlertTitleStatisticsParams{From: &from, To: &now, Label: &both})
	if resp.JSON200 == nil {
		t.Fatalf("titles = %d %s", resp.StatusCode(), resp.Body)
	}
	var got []string
	for _, it := range resp.JSON200.Items {
		var routes []string
		for _, r := range it.Routes {
			routes = append(routes, r.Name)
		}
		got = append(got, fmt.Sprintf("%s:%d:%d:%d:%s", it.Title, it.AlertGroupCount, it.ReopenCount,
			it.NeverAcknowledgedCount, strings.Join(routes, ",")))
	}
	if want := "KubePodCrashLooping:3:2:2:dash NodeDown:2:1:0:dash,dash2 DiskFull:2:0:0:dash"; strings.Join(got,
		" ") != want {
		t.Errorf("titles %v, want %s", got, want)
	}
	if ttr := resp.JSON200.Items[0].TimeToResolve; ttr.Count != 2 || ttr.MedianSeconds.IsNull() {
		t.Errorf("time to resolve of KubePodCrashLooping = %+v", ttr)
	}

	// C-40.AC-6 and C-40.FR-3: a Viewer and a Responder read what an Admin reads, a token without alert-groups:read
	// gets 403 and no credentials 401; an unknown Team or Route is 422 unknown_id.
	week = apiclient.GetAlertGroupStatisticsParams{GroupBy: apiclient.GetAlertGroupStatisticsParamsGroupByAll,
		From: &from, To: &now, Label: &dash}
	titleParams := apiclient.GetAlertTitleStatisticsParams{From: &from, To: &now, Label: &both}
	wantAll, err := client(&A).GetAlertGroupStatisticsWithResponse(t.Context(), &week)
	if err != nil {
		t.Fatal(err)
	}
	wantTitles := titles(&A, titleParams)
	for name, c := range map[string]*patClient{"viewer": &V, "responder": &RS, "no alert-groups:read": &NP,
		"no credentials": nil} {
		want := map[string]int{"no alert-groups:read": http.StatusForbidden,
			"no credentials": http.StatusUnauthorized}[name]
		if want == 0 {
			want = http.StatusOK
		}
		ra, err := client(c).GetAlertGroupStatisticsWithResponse(t.Context(), &week)
		if err != nil {
			t.Fatal(err)
		}
		rt := titles(c, titleParams)
		if ra.StatusCode() != want || rt.StatusCode() != want || (want == http.StatusOK &&
			(string(ra.Body) != string(wantAll.Body) || string(rt.Body) != string(wantTitles.Body))) {
			t.Errorf("%s = %d %s, %d %s", name, ra.StatusCode(), ra.Body, rt.StatusCode(), rt.Body)
		}
	}
	team, route := "TM0000000000ZZ", []string{"RT0000000000ZZ"}
	for _, p := range []apiclient.GetAlertTitleStatisticsParams{{Team: &team}, {Route: &route}} {
		rt := titles(&A, p)
		if rt.StatusCode() != http.StatusUnprocessableEntity || !strings.Contains(string(rt.Body), `"unknown_id"`) {
			t.Errorf("%+v = %d %s", p, rt.StatusCode(), rt.Body)
		}
		ra, err := client(&A).GetAlertGroupStatisticsWithResponse(t.Context(), &apiclient.GetAlertGroupStatisticsParams{
			GroupBy: apiclient.GetAlertGroupStatisticsParamsGroupByAll, Team: p.Team, Route: p.Route})
		if err != nil || ra.StatusCode() != http.StatusUnprocessableEntity {
			t.Errorf("all %+v = %v %d %s", p, err, ra.StatusCode(), ra.Body)
		}
	}
}

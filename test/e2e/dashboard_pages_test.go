// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
)

// pageStats is the answer of getPageStatistics.
type pageStats struct {
	OutsideWorkingHoursSince *time.Time `json:"outside_working_hours_since"`
	Items                    []struct {
		User struct {
			ID    string `json:"id"`
			Kind  string `json:"kind"`
			Login string `json:"login"`
		} `json:"user"`
		Paged             int `json:"paged_count"`
		Calls             int `json:"calls_count"`
		Outside           int `json:"outside_working_hours_count"`
		NotReached        int `json:"not_reached_count"`
		AcknowledgedFirst int `json:"acknowledged_first_count"`
	} `json:"items"`
}

// TestDashboardPages is S-224 against `muster dev`, as its Verification (C-40.FR-6, C-40.AC-4, AC-6): the chain of
// payments, whose Working hours are Monday to Friday 09:00 to 18:00 in Berlin, Pages petr importantly and then the
// whole Team by its Mattermost group; petr's important rule is a Mention, a wait of 5 minutes and a call through the
// demo Notification gateway. An Alert Group at Monday 11:00 in Berlin, with petr's Mattermost Account link, and one
// at the Saturday after, 03:00, once the Admin removed it, advanced with the development clock, give getPageStatistics
// petr with Paged 2, Calls 2, Outside Working hours 2 and Not reached 1; after the Team's Working hours change the
// counts stay; after he acknowledges one first, Acknowledged first 1. The Page of the Team adds no row, and the moment
// from which Pages outside Working hours are recorded is the first Page of the run. A Viewer reads the same answer, a
// token without alert-groups:read gets 403 and no credentials 401.
func TestDashboardPages(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	rep := h.Replicas[len(h.Replicas)-1]
	e := &contactsEnv{mm: newMM(t, h, r), fb: h.Fakes.Bridge + "/_fake"}
	runs := &runs{mm: e.mm}
	api := e.api
	e.gw = e.connectionNamed(devmode.GatewayConnectionName)
	const petrContact = "+10000000002"
	e.secrets = append(e.secrets, petrContact)
	petr := e.person("Petr", "petr")
	e.confirmAt(petr, e.gw, petrContact, 3)
	if a := e.putRules(petr.session, "/api/v1/me/notification-rules", `{"state":"custom",`+
		`"normal":[{"kind":"mention"}],"important":[{"kind":"mention"},{"kind":"wait","wait_seconds":300},`+
		`{"kind":"call","gateway_id":"`+e.gw+`"}]}`); a.status != http.StatusOK {
		t.Fatalf("petr's rules = %d %s", a.status, a.body)
	}
	conn := e.connection(200)
	dest := e.destination("payments-notice", conn, "ch-payments-notice", nil, 100)
	weekdays := []string{"monday", "tuesday", "wednesday", "thursday", "friday"}
	hours := func(start, end string) map[string]any {
		return map[string]any{"days": weekdays, "start": start, "end": end, "time_zone": "Europe/Berlin"}
	}
	b, _ := json.Marshal(map[string]any{"name": "payments", "slug": "payments", "own_working_hours": true,
		"working_hours": hours("09:00", "18:00"), "destination_entries": []any{}})
	tp := api.json(http.MethodPost, "/api/v1/teams", string(b), http.StatusCreated)["id"].(string)
	runs.putTeam(tp, func(m map[string]any) {
		m["team_mentions"] = []map[string]string{{"connection_id": conn, "group": "payments-oncall"}}
	})
	cp := api.json(http.MethodPost, "/api/v1/escalation-chains", `{"name":"payments","owning_team_id":"`+tp+
		`","steps":[{"kind":"page_people","user_ids":["`+petr.id+`"],"importance":"important"},`+
		`{"kind":"page_team"}]}`, http.StatusCreated)["id"].(string)
	var profiles struct {
		Items []struct {
			ID     string         `json:"id"`
			Policy map[string]any `json:"policy"`
		} `json:"items"`
	}
	decode(t, api.do(http.MethodGet, "/api/v1/route-profiles", ""), &profiles)
	var paging map[string]any
	for _, p := range profiles.Items {
		if p.ID == "paging" {
			paging = p.Policy
		}
	}
	b, _ = json.Marshal(map[string]any{"name": "Payments", "group_key": []string{"alertname", "system"},
		"deliver_to_teams": false, "run_team_chains": false, "policy": paging,
		"chain_entries": []map[string]string{{"chain_id": cp}}, "destination_entries": []map[string]string{
			{"destination_id": dest, "severity_condition": "any"}},
		"matchers": []map[string]string{{"label": "category", "op": "=", "value": "payments"}}})
	api.json(http.MethodPost, "/api/v1/routes", string(b), http.StatusCreated)
	fire := func(group string) string {
		t.Helper()
		e.group(group, "DiskFull")
		e.alert(group, "a", fmt.Sprintf(`{"category":"payments","system":%q,"severity":"warning","cluster":%q}`,
			group, group), "")
		e.notify(group, "first notification")
		return e.groupOf(group)
	}
	// period is the week before the development clock's now and the day after it.
	period := func() string {
		t.Helper()
		now := readClock(t, rep).Now.UTC()
		return url.Values{"from": {now.Add(-7 * 24 * time.Hour).Format(time.RFC3339)},
			"to": {now.Add(24 * time.Hour).Format(time.RFC3339)}}.Encode()
	}
	// stats reads getPageStatistics for the period q with the token of c, on the last replica.
	stats := func(c patClient, q string) (answer, pageStats) {
		t.Helper()
		c.base = rep.App
		a := c.do(http.MethodGet, "/api/v1/page-statistics?"+q, "")
		var st pageStats
		if a.status == http.StatusOK {
			decode(t, a, &st)
		}
		return a, st
	}
	// petrs is petr's row as paged/calls/outside/not reached/acknowledged first, and the logins of every row.
	petrs := func() (string, []string) {
		t.Helper()
		_, st := stats(api, period())
		var row string
		var logins []string
		for _, it := range st.Items {
			logins = append(logins, it.User.Login)
			if it.User.Login == "petr" {
				if it.User.ID != petr.id || it.User.Kind != "user" {
					t.Errorf("petr's user %+v", it.User)
				}
				row = fmt.Sprintf("%d/%d/%d/%d/%d", it.Paged, it.Calls, it.Outside, it.NotReached, it.AcknowledgedFirst)
			}
		}
		return row, logins
	}
	waitPetr := func(what, want string) {
		t.Helper()
		eventually(t, what, func() bool {
			got, _ := petrs()
			return got == want
		})
	}
	if _, st := stats(api, period()); len(st.Items) != 0 || st.OutsideWorkingHoursSince != nil {
		t.Errorf("before any Page: %+v", st)
	}
	// petr links his Mattermost account now, as the jumps of the development clock end his sessions.
	e.linkMattermost(petr.session, conn, fakemattermost.PetrUsername, fakemattermost.PetrUserID)

	// The development clock only moves forward: to a Monday 11:00 in Berlin, 7 to 13 days ahead, by the calendar.
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	now := readClock(t, rep).Now.In(berlin)
	day := now.AddDate(0, 0, (8-((int(now.Weekday())+6)%7+1))%7+7)
	monday := time.Date(day.Year(), day.Month(), day.Day(), 11, 0, 0, 0, berlin)
	if monday.Weekday() != time.Monday {
		t.Fatalf("target %v", monday)
	}
	advance(t, rep, int(monday.Sub(readClock(t, rep).Now).Seconds())+1)
	firstPage := readClock(t, rep).Now
	fire("w1")
	waitPetr("the Mention inside Working hours", "1/0/0/0/0")
	advance(t, rep, 300)
	waitPetr("the call of the rule 5 minutes later", "1/1/0/0/0")

	// The Admin removes petr's Account link; the Saturday after, 03:00 in Berlin.
	var links struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	decode(t, api.do(http.MethodGet, "/api/v1/users/"+petr.id+"/account-links", ""), &links)
	if len(links.Items) != 1 {
		t.Fatalf("petr's links %+v", links)
	}
	if a := api.do(http.MethodDelete, "/api/v1/users/"+petr.id+"/account-links/"+links.Items[0].ID, ""); a.status !=
		http.StatusNoContent {
		t.Fatalf("remove petr's link = %d %s", a.status, a.body)
	}
	saturday := time.Date(monday.Year(), monday.Month(), monday.Day()+5, 3, 0, 0, 0, berlin)
	advance(t, rep, int(saturday.Sub(readClock(t, rep).Now).Seconds())+1)
	g2 := fire("w2")
	waitPetr("the Mention outside Working hours, without an Account link", "2/1/1/1/0")
	advance(t, rep, 300)
	waitPetr("the second call, outside Working hours", "2/2/2/1/0")

	// The Team now works from 12:00: the counts stay.
	runs.putTeam(tp, func(m map[string]any) { m["working_hours"] = hours("12:00", "20:00") })
	if got, _ := petrs(); got != "2/2/2/1/0" {
		t.Errorf("after the change of the Working hours: %s", got)
	}
	session := newAgent(t, r.App)
	if a := session.signIn("petr", "petr-password-1"); a.status != http.StatusCreated {
		t.Fatalf("sign in of petr = %d %s", a.status, a.body)
	}
	session.json(http.MethodPost, "/api/v1/alert-groups/"+g2+"/acknowledge", "", http.StatusOK)
	waitPetr("his first acknowledgement", "2/2/2/1/1")
	if n := h.count(t, `SELECT count(*) FROM pages WHERE team_id IS NOT NULL`); n != 2 {
		t.Errorf("%d Pages of the Team, want one on each Alert Group", n)
	}
	if _, logins := petrs(); len(logins) != 1 {
		t.Errorf("rows %v, want petr alone", logins)
	}
	q := period()
	full, st := stats(api, q)
	if st.OutsideWorkingHoursSince == nil || st.OutsideWorkingHoursSince.Before(firstPage.Add(-time.Second)) ||
		st.OutsideWorkingHoursSince.After(firstPage.Add(time.Minute)) {
		t.Errorf("recorded since %v, the first Page at %v", st.OutsideWorkingHoursSince, firstPage)
	}

	// C-40.AC-6.
	admin := newAgent(t, r.App)
	if a := admin.signIn(devmode.AdminEmail, devmode.AdminPassword); a.status != http.StatusCreated {
		t.Fatalf("sign in = %d %s", a.status, a.body)
	}
	_, viewer := personWithToken(t, admin, r.App, "victor", "viewer")
	noPermission := patClient{t: t, token: admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens",
		`{"name":"routes only","permissions":["routes:read"]}`, http.StatusCreated)["value"].(string)}
	if a, _ := stats(viewer, q); a.status != http.StatusOK || string(a.body) != string(full.body) {
		t.Errorf("the Viewer = %d %s", a.status, a.body)
	}
	if a, _ := stats(noPermission, q); a.status != http.StatusForbidden {
		t.Errorf("without alert-groups:read = %d %s", a.status, a.body)
	}
	if a, _ := stats(patClient{t: t}, q); a.status != http.StatusUnauthorized {
		t.Errorf("without credentials = %d %s", a.status, a.body)
	}
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/pkg/apiclient"
)

// chainPlayLines are the entries of a play as "+{minutes} {chain} {kind} {step}", then the importance, whom a Page
// names, the person, the action, the gateway, the reason, the count and the Destinations, each when the entry has
// them.
func chainPlayLines(p *apiclient.ChainPlay) []string {
	var out []string
	for _, m := range p.Moments {
		for _, x := range m.Entries {
			s := fmt.Sprintf("+%d %s %s %d", m.OffsetSeconds/60, x.Chain.Name, x.Kind, x.Step)
			if v, err := x.Importance.Get(); err == nil {
				s += " " + string(v)
			}
			if tg, err := x.Target.Get(); err == nil {
				s += " " + string(tg.Kind)
				if sc, err := tg.Schedule.Get(); err == nil {
					s += "(" + sc.Team.Name + " " + sc.Name + ")"
				}
				if tm, err := tg.Team.Get(); err == nil {
					s += "(" + tm.Name + ")"
				}
				if w, err := tg.Everyone.Get(); err == nil {
					s += "(" + string(w) + ")"
				}
				for _, u := range tg.People {
					s += "@" + *u.Login
				}
			}
			if u, err := x.Person.Get(); err == nil {
				s += " @" + *u.Login
			}
			if a, err := x.Action.Get(); err == nil {
				s += " " + string(a)
			}
			if g, err := x.Gateway.Get(); err == nil {
				s += " via " + g.Name
			}
			if r, err := x.Reason.Get(); err == nil {
				s += " " + string(r)
			}
			if n, err := x.Count.Get(); err == nil {
				s += fmt.Sprintf(" x%d", n)
			}
			var names []string
			for _, d := range x.Destinations {
				names = append(names, d.Name)
			}
			if len(names) > 0 {
				s += " in " + strings.Join(names, ",")
			}
			out = append(out, s)
		}
	}
	return out
}

// TestDestinationChainPlay is S-235 against `muster dev`, as its Verification, through the generated client
// (C-42.FR-8, FR-9, FR-10, C-42.AC-6, AC-7, AC-8): the Route "Infrastructure" names the chain devops — Page the
// On-call of devops' Main normally, wait 10 minutes, Page them importantly —; ivan, the On-call, is linked to the fake
// Mattermost and has a confirmed contact at the demo gateway and the important rule of a Mention, a wait of 5 minutes
// and a call. Played from infra-critical, the timeline reads "+0 min" (the Page and the Mention of the normal rule, in
// both Destinations of the Route), "+10 min" (the important Page and its Mention) and "+15 min" (the call through the
// gateway), the Alert Group Unclaimed at "+10 min"; nothing is written, sent, counted or recorded and neither clock
// moves. The chain payments of the Team payments, played from a Saturday 03:00 of its time zone: its step limited to
// Working hours and its Schedule's gap are skipped, the person who became a Viewer and the disabled one skipped, a
// call to a person without a confirmed contact skipped, everyone in the chat Paged naming nobody, petr not reached
// for want of an Account link, a webhook step "would send" to its Destination, the passes of a repeat folded and the
// Unclaimed moment after its last wait. A Responder and a Viewer get 403, no token 401, a chain the Route does not name
// 422 unknown_id, a start that is not a time 400.
func TestDestinationChainPlay(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	rep := h.Replicas[len(h.Replicas)-1]
	e := &contactsEnv{mm: newMM(t, h, r), fb: h.Fakes.Bridge + "/_fake"}
	api := e.api
	e.gw = e.connectionNamed(devmode.GatewayConnectionName)
	admin := newAgentSignedIn(t, r)
	client := func(c *patClient) *apiclient.ClientWithResponses {
		t.Helper()
		var opts []apiclient.ClientOption
		if c != nil {
			opts = append(opts, apiclient.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
				req.Header.Set("Authorization", "Bearer "+c.token)
				return nil
			}))
		}
		cl, err := apiclient.NewClientWithResponses(r.App+"/api/v1", opts...)
		if err != nil {
			t.Fatal(err)
		}
		return cl
	}
	a := client(&api)

	// The setup of S-169 and S-157.
	ivan, petr := e.person("Ivan", "ivan"), e.person("Petr", "petr")
	const ivanContact = "+10000000011"
	e.secrets = append(e.secrets, ivanContact)
	e.confirmAt(ivan, e.gw, ivanContact, 3)
	if x := e.putRules(ivan.session, "/api/v1/me/notification-rules", `{"state":"custom","normal":`+
		`[{"kind":"mention"}],"important":[{"kind":"mention"},{"kind":"wait","wait_seconds":300},{"kind":"call",`+
		`"gateway_id":"`+e.gw+`"}]}`); x.status != http.StatusOK {
		t.Fatalf("ivan's rules = %d %s", x.status, x.body)
	}
	conn := e.connection(200)
	e.linkMattermost(ivan.session, conn, fakemattermost.IvanUsername, fakemattermost.IvanUserID)
	dests := map[string]string{}
	for _, name := range []string{"infra-critical", "infra-notice", "payments-critical"} {
		dests[name] = e.destination(name, conn, "ch-"+name, nil, 100)
	}
	hook := e.webhook("ops-bot", "chain-play", `[]`)["id"].(string)
	team := func(slug, workingHours string, member string, entries []map[string]string) string {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"name": slug, "slug": slug, "own_working_hours": workingHours != "",
			"destination_entries": entries})
		body := string(b)
		if workingHours != "" {
			body = strings.TrimSuffix(body, "}") + `,"working_hours":` + workingHours + `}`
		}
		id := api.json(http.MethodPost, "/api/v1/teams", body, http.StatusCreated)["id"].(string)
		api.json(http.MethodPost, "/api/v1/teams/"+id+"/users", `{"user_id":"`+member+`"}`, http.StatusCreated)
		return id
	}
	td := team("devops", "", ivan.id, []map[string]string{})
	tp := team("payments", `{"days":["monday","tuesday","wednesday","thursday","friday"],"start":"09:00",`+
		`"end":"18:00","time_zone":"Europe/Berlin"}`, petr.id,
		[]map[string]string{{"destination_id": dests["payments-critical"], "severity_condition": "any"}})
	now := readClock(t, rep).Now.UTC()
	weekAgo := now.AddDate(0, 0, -7).Format(time.DateOnly)
	schedule := func(teamID, name, person, limits string) string {
		t.Helper()
		return api.json(http.MethodPost, "/api/v1/schedules", `{"team_id":"`+teamID+`","name":"`+name+`",`+
			`"time_zone":"Europe/Berlin","rotation_layers":[{"name":"Days","user_ids":["`+person+`"],`+
			`"shift_length":"day","handover_time":"00:00","start_date":"`+weekAgo+`","limits":`+limits+`}]}`,
			http.StatusCreated)["id"].(string)
	}
	main := schedule(td, "Main", ivan.id, "null")
	weekdays := schedule(tp, "Weekdays", petr.id,
		`{"days":["monday","tuesday","wednesday","thursday","friday"]}`)
	olga, dora := e.person("Olga", "olga"), e.person("Dora", "dora")
	chain := func(name, owner, steps string) string {
		t.Helper()
		return api.json(http.MethodPost, "/api/v1/escalation-chains", `{"name":"`+name+`","owning_team_id":"`+owner+
			`","steps":`+steps+`}`, http.StatusCreated)["id"].(string)
	}
	devops := chain("devops", td, `[{"kind":"page_on_call","schedule_id":"`+main+`","importance":"normal"},`+
		`{"kind":"wait","wait_seconds":600},{"kind":"page_on_call","schedule_id":"`+main+`","importance":"important"}]`)
	payments := chain("payments", tp, `[`+
		`{"kind":"page_on_call","schedule_id":"`+weekdays+`","working_hours_only":true},`+
		`{"kind":"page_on_call","schedule_id":"`+weekdays+`"},`+
		`{"kind":"page_people","user_ids":["`+olga.id+`","`+dora.id+`"]},`+
		`{"kind":"call","call_target":"people","user_ids":["`+petr.id+`"]},`+
		`{"kind":"page_team","everyone":"here"},`+
		`{"kind":"page_people","user_ids":["`+petr.id+`"],"importance":"important"},`+
		`{"kind":"webhook","destination_id":"`+hook+`"},`+
		`{"kind":"wait","wait_seconds":300},{"kind":"repeat","repeat_from":6,"repeat_times":2},`+
		`{"kind":"wait","wait_seconds":600}]`)
	// Since the step was saved, olga became a Viewer and dora was disabled.
	user := api.do(http.MethodGet, "/api/v1/users/"+olga.id, "")
	api.json(http.MethodPut, "/api/v1/users/"+olga.id, `{"name":"Olga","role":"viewer"}`, http.StatusOK, "If-Match",
		user.header.Get("ETag"))
	api.json(http.MethodPost, "/api/v1/users/"+dora.id+"/disable", "", http.StatusOK)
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
	b, _ := json.Marshal(map[string]any{"name": "Infrastructure", "group_key": []string{"alertname", "system"},
		"deliver_to_teams": true, "run_team_chains": true, "policy": paging,
		"destination_entries": []map[string]string{{"destination_id": dests["infra-critical"],
			"severity_condition": "any"}, {"destination_id": dests["infra-notice"], "severity_condition": "any"}},
		"chain_entries": []map[string]string{{"chain_id": devops}},
		"matchers":      []map[string]string{{"label": "category", "op": "=", "value": "infra"}}})
	route := api.json(http.MethodPost, "/api/v1/routes", string(b), http.StatusCreated)["id"].(string)
	(&runs{mm: e.mm}).putTeam(tp, func(m map[string]any) {
		m["chain_entries"] = []map[string]string{{"chain_id": payments}}
	})

	const rows = `SELECT (SELECT count(*) FROM escalation_runs) + (SELECT count(*) FROM escalation_run_steps) +
		(SELECT count(*) FROM notification_rule_runs) + (SELECT count(*) FROM pages) + (SELECT count(*) FROM page_users) +
		(SELECT count(*) FROM gateway_calls) + (SELECT count(*) FROM timers) + (SELECT count(*) FROM alert_groups) +
		(SELECT count(*) FROM timeline_entries)`
	playMetrics := func() string {
		var out []string
		for _, x := range h.Replicas {
			for _, l := range strings.Split(string(call(t, http.MethodGet, x.Internal+"/metrics", "").body), "\n") {
				linkRule := strings.Contains(l, `template="link_rule"`) &&
					(strings.HasPrefix(l, "muster_template_render_duration_seconds_count") ||
						strings.HasPrefix(l, "muster_template_errors_total"))
				if strings.HasPrefix(l, "muster_pages_total") || linkRule {
					out = append(out, l)
				}
			}
		}
		return strings.Join(out, "\n")
	}
	beforeRows, beforeAudit, beforeSent := h.count(t, rows), h.count(t, `SELECT count(*) FROM audit_log`),
		len(e.notifications())
	beforeClock, beforeMetrics := readClock(t, rep), playMetrics()
	play := func(c *apiclient.ClientWithResponses, body apiclient.DestinationChainPlayRequest) *apiclient.
		CreateDestinationChainPlayResponse {
		t.Helper()
		resp, err := c.CreateDestinationChainPlayWithResponse(t.Context(), dests["infra-critical"], body)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	critical, warning := apiclient.SeverityLevelCritical, apiclient.SeverityLevelWarning
	example := apiclient.TestSource{Kind: apiclient.TestSourceKindExample}

	// C-42.AC-6: the timeline of devops.
	resp := play(a, apiclient.DestinationChainPlayRequest{Source: example, SeverityLevel: &critical,
		Plays: &[]apiclient.ChainPlayChoice{{ChainId: devops, RouteId: &route}}})
	if resp.JSON200 == nil {
		t.Fatalf("play = %d %s", resp.StatusCode(), resp.Body)
	}
	gw := devmode.GatewayConnectionName
	want := []string{
		"+0 devops page 1 normal on_call(devops Main)@ivan in infra-critical,infra-notice",
		"+0 devops rule_action 1 normal @ivan mention in infra-critical,infra-notice",
		"+10 devops page 3 important on_call(devops Main)@ivan in infra-critical,infra-notice",
		"+10 devops rule_action 3 important @ivan mention in infra-critical,infra-notice",
		"+15 devops call 3 important @ivan call via " + gw,
	}
	p := resp.JSON200
	if got := chainPlayLines(p); !slices.Equal(got, want) {
		t.Errorf("the timeline of devops:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	start := p.Start
	if start.Sub(beforeClock.Now) < 0 || start.Sub(beforeClock.Now) > time.Minute ||
		!p.UnclaimedAt.MustGet().Equal(start.Add(10*time.Minute)) || p.RepeatsWithoutEnd {
		t.Errorf("start %v (clock %v), unclaimed %v", start, beforeClock.Now, p.UnclaimedAt)
	}
	t.Logf("devops: %s", resp.Body)

	// C-42.AC-7: payments from a Saturday 03:00 of its time zone.
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	saturday := now.In(berlin)
	for saturday.Weekday() != time.Saturday {
		saturday = saturday.AddDate(0, 0, 1)
	}
	saturday = time.Date(saturday.Year(), saturday.Month(), saturday.Day(), 3, 0, 0, 0, berlin)
	resp = play(a, apiclient.DestinationChainPlayRequest{Source: example, SeverityLevel: &warning, Start: &saturday,
		Plays: &[]apiclient.ChainPlayChoice{{ChainId: payments, TeamId: &tp}}})
	if resp.JSON200 == nil {
		t.Fatalf("play = %d %s", resp.StatusCode(), resp.Body)
	}
	t.Logf("payments: %s", resp.Body)
	want = []string{
		"+0 payments skipped 1 outside_working_hours",
		"+0 payments skipped 2 schedule_gap",
		"+0 payments skipped 3 @olga viewer",
		"+0 payments skipped 3 @dora disabled",
		"+0 payments skipped 4 people@petr @petr via " + gw + " no_confirmed_contact",
		"+0 payments page 5 everyone(here) in payments-critical",
		"+0 payments page 6 important people@petr in payments-critical",
		"+0 payments rule_action 6 important @petr mention in payments-critical",
		"+0 payments not_reached 6 important @petr no_account_link",
		"+0 payments webhook 7 in ops-bot",
		"+5 payments rule_action 6 important @petr mention in payments-critical",
		"+5 payments not_reached 6 important @petr no_account_link",
		"+5 payments repeats 9 x2",
	}
	p = resp.JSON200
	if got := chainPlayLines(p); !slices.Equal(got, want) {
		t.Errorf("the timeline of payments:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Three passes of steps 6 to 9, 5 minutes each, then the wait of 10 minutes: Unclaimed at +25 min.
	if !p.Start.Equal(saturday) || !p.UnclaimedAt.MustGet().Equal(saturday.Add(25*time.Minute)) {
		t.Errorf("start %v, unclaimed %v", p.Start, p.UnclaimedAt)
	}

	// C-42.FR-9: nothing was written, sent, counted or recorded, and neither clock moved.
	if n := h.count(t, rows); n != beforeRows {
		t.Errorf("rows %d → %d", beforeRows, n)
	}
	if n := h.count(t, `SELECT count(*) FROM audit_log`); n != beforeAudit {
		t.Errorf("audit log %d → %d", beforeAudit, n)
	}
	if n := len(e.notifications()); n != beforeSent {
		t.Errorf("the fake gateway received %d", n-beforeSent)
	}
	if got := readClock(t, rep); got.OffsetSeconds != beforeClock.OffsetSeconds {
		t.Errorf("the development clock moved: %+v → %+v", beforeClock, got)
	}
	if got := playMetrics(); got != beforeMetrics {
		t.Errorf("metrics for the example %q → %q", beforeMetrics, got)
	}

	// C-42.FR-10, C-42.AC-8: the Permission and the refusals.
	_, responder := personWithToken(t, admin, r.App, "rita", "responder")
	_, viewer := personWithToken(t, admin, r.App, "victor", "viewer")
	beforeAudit = h.count(t, `SELECT count(*) FROM audit_log`)
	ok := apiclient.DestinationChainPlayRequest{Source: example,
		Plays: &[]apiclient.ChainPlayChoice{{ChainId: devops, RouteId: &route}}}
	for name, c := range map[string]*patClient{"responder": &responder, "viewer": &viewer} {
		if resp := play(client(c), ok); resp.StatusCode() != http.StatusForbidden {
			t.Errorf("by a %s = %d", name, resp.StatusCode())
		}
	}
	if resp := play(client(nil), ok); resp.StatusCode() != http.StatusUnauthorized {
		t.Errorf("without a token = %d", resp.StatusCode())
	}
	other := apiclient.DestinationChainPlayRequest{Source: example,
		Plays: &[]apiclient.ChainPlayChoice{{ChainId: payments, RouteId: &route}}}
	if resp := play(a, other); resp.StatusCode() != http.StatusUnprocessableEntity ||
		!strings.Contains(string(resp.Body), `"pointer":"/plays/0/route_id"`) ||
		!strings.Contains(string(resp.Body), `"code":"unknown_id"`) {
		t.Errorf("a chain the Route does not name = %d %s", resp.StatusCode(), resp.Body)
	}
	x := api.do(http.MethodPost, "/api/v1/destinations/"+dests["infra-critical"]+"/chain-plays",
		`{"source":{"kind":"example"},"start":"saturday","plays":[{"chain_id":"`+devops+`","route_id":"`+route+`"}]}`)
	if x.status != http.StatusBadRequest {
		t.Errorf("a start that is not a time = %d %s", x.status, x.body)
	}
	if n := h.count(t, `SELECT count(*) FROM audit_log`); n != beforeAudit {
		t.Errorf("audit log %d → %d after the refusals", beforeAudit, n)
	}

	// The real message renders the built-in Explore link. Using its Alert Group as the source of a play must
	// not render that link again. The Route has no chain of its own, so the Snapshot starts no run.
	e.route("Source", "source", []string{dests["infra-critical"]}, nil)
	e.group("source", "DiskFull")
	e.alert("source", "disk", `{"team":"source","cluster":"play","pod":"disk"}`, "")
	e.notify("source", "first notification")
	group := e.groupOf("play")
	e.root(e.number(group))
	// Marking the first Publication renders the Root again after the delivery commits.
	(&routingTeams{mm: e.mm}).published(group)
	// The configuration above may have queued a separate re-render of the new Root message.
	(&compact{mm: e.mm}).settled()
	beforeMetrics = playMetrics()
	if !strings.Contains(beforeMetrics, "muster_template_render_duration_seconds_count") {
		t.Fatal("the real Root message did not exercise the Link rule")
	}
	ok.Source.Kind = apiclient.TestSourceKindAlertGroup
	ok.Source.AlertGroupId.Set(group)
	if res := play(a, ok); res.JSON200 == nil {
		t.Fatalf("play from an Alert Group = %d %s", res.StatusCode(), res.Body)
	}
	if got := playMetrics(); got != beforeMetrics {
		t.Errorf("metrics for an Alert Group %q → %q", beforeMetrics, got)
	}
}

// offerLines are the offers as "{chain} {origin kind} {origin name} in {Destinations}".
func offerLines(o *apiclient.ChainPlayOffers) []string {
	out := []string{}
	for _, x := range o.Items {
		var names []string
		for _, d := range x.Destinations {
			names = append(names, d.Name)
		}
		out = append(out, x.Chain.Name+" "+string(x.Origin.Kind)+" "+x.Origin.Name+" in "+strings.Join(names, ","))
	}
	return out
}

// TestDestinationChainPlayOffers is S-236 against `muster dev`, as its Verification, through the generated client
// (C-42.FR-7 to FR-10, C-42.AC-6, AC-8, AC-10): the Route "Infrastructure" names infra-critical and infra-notice and
// the chain devops — Page the On-call of devops' Main normally, wait 10 minutes, Page them importantly, wait 15
// minutes —, delivers to the Teams and runs their chains; ivan, the On-call, is linked to the fake Mattermost and has a
// confirmed contact at the demo gateway and the important rule "call at once"; the Team payments, with its Working
// hours, names infra-critical and the chain payments — Page its On-call only during Working hours, wait 10 minutes,
// Page petr importantly —, petr without a Mattermost Account link. infra-critical is offered devops of the Route and
// payments of the Team, with the Destinations of their Pages, for a critical and a warning Alert Group, and also
// the Route's chain for below critical for a warning; not the Route's chain that only calls through the gateway, nor
// the chain of the Route "Search", which Pages in infra-critical only below critical and is for critical only. All
// chains from a Saturday 03:00 of the Team's zone play on one timeline: "+0 min · devops · Step 1 · would Page @ivan
// (On-call of devops, Main) normally in infra-critical and infra-notice", "+0 min · payments · Step 1 · skipped: only
// during Working hours", "+10 min · devops · Step 3 · would call @ivan through the gateway", "+10 min · payments · Step
// 3 · would Page @petr importantly: Page not delivered, no Account link" and Unclaimed at "+25 min"; one chain named
// plays only it, in its offer's Destinations. With a step-by-step test of infra-critical going on the offers are the
// same and playing all chains adds no post, no Thread reply to its Test message, no row, no metric and no Audit log
// entry, while the test's step adds one destination.tested; neither clock moves. A Responder and a Viewer get 403 on
// both operations, no token 401.
func TestDestinationChainPlayOffers(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	rep := h.Replicas[len(h.Replicas)-1]
	e := &contactsEnv{mm: newMM(t, h, r), fb: h.Fakes.Bridge + "/_fake"}
	api := e.api
	e.gw = e.connectionNamed(devmode.GatewayConnectionName)
	admin := newAgentSignedIn(t, r)
	client := func(c *patClient) *apiclient.ClientWithResponses {
		t.Helper()
		var opts []apiclient.ClientOption
		if c != nil {
			opts = append(opts, apiclient.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
				req.Header.Set("Authorization", "Bearer "+c.token)
				return nil
			}))
		}
		cl, err := apiclient.NewClientWithResponses(r.App+"/api/v1", opts...)
		if err != nil {
			t.Fatal(err)
		}
		return cl
	}
	a := client(&api)

	// The setup of C-42 scenario 5.
	ivan, petr := e.person("Ivan", "ivan"), e.person("Petr", "petr")
	const ivanContact = "+10000000011"
	e.secrets = append(e.secrets, ivanContact)
	e.confirmAt(ivan, e.gw, ivanContact, 3)
	if x := e.putRules(ivan.session, "/api/v1/me/notification-rules", `{"state":"custom","normal":`+
		`[{"kind":"mention"}],"important":[{"kind":"call","gateway_id":"`+e.gw+`"}]}`); x.status != http.StatusOK {
		t.Fatalf("ivan's rules = %d %s", x.status, x.body)
	}
	conn := e.connection(200)
	e.linkMattermost(ivan.session, conn, fakemattermost.IvanUsername, fakemattermost.IvanUserID)
	dests := map[string]string{}
	for _, name := range []string{"infra-critical", "infra-notice", "search-notice"} {
		dests[name] = e.destination(name, conn, "ch-"+name, nil, 100)
	}
	d := dests["infra-critical"]
	team := func(slug, workingHours string, member string, entries []map[string]string) string {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"name": slug, "slug": slug, "own_working_hours": workingHours != "",
			"destination_entries": entries})
		body := string(b)
		if workingHours != "" {
			body = strings.TrimSuffix(body, "}") + `,"working_hours":` + workingHours + `}`
		}
		id := api.json(http.MethodPost, "/api/v1/teams", body, http.StatusCreated)["id"].(string)
		api.json(http.MethodPost, "/api/v1/teams/"+id+"/users", `{"user_id":"`+member+`"}`, http.StatusCreated)
		return id
	}
	td := team("devops", "", ivan.id, []map[string]string{})
	tp := team("payments", `{"days":["monday","tuesday","wednesday","thursday","friday"],"start":"09:00",`+
		`"end":"18:00","time_zone":"Europe/Berlin"}`, petr.id,
		[]map[string]string{{"destination_id": d, "severity_condition": "any"}})
	now := readClock(t, rep).Now.UTC()
	weekAgo := now.AddDate(0, 0, -7).Format(time.DateOnly)
	schedule := func(teamID, name, person, limits string) string {
		t.Helper()
		return api.json(http.MethodPost, "/api/v1/schedules", `{"team_id":"`+teamID+`","name":"`+name+`",`+
			`"time_zone":"Europe/Berlin","rotation_layers":[{"name":"Days","user_ids":["`+person+`"],`+
			`"shift_length":"day","handover_time":"00:00","start_date":"`+weekAgo+`","limits":`+limits+`}]}`,
			http.StatusCreated)["id"].(string)
	}
	main := schedule(td, "Main", ivan.id, "null")
	weekdays := schedule(tp, "Weekdays", petr.id, `{"days":["monday","tuesday","wednesday","thursday","friday"]}`)
	chain := func(name, owner, steps string) string {
		t.Helper()
		return api.json(http.MethodPost, "/api/v1/escalation-chains", `{"name":"`+name+`","owning_team_id":"`+owner+
			`","steps":`+steps+`}`, http.StatusCreated)["id"].(string)
	}
	devops := chain("devops", td, `[{"kind":"page_on_call","schedule_id":"`+main+`","importance":"normal"},`+
		`{"kind":"wait","wait_seconds":600},{"kind":"page_on_call","schedule_id":"`+main+`","importance":"important"},`+
		`{"kind":"wait","wait_seconds":900}]`)
	payments := chain("payments", tp, `[{"kind":"page_on_call","schedule_id":"`+weekdays+`","working_hours_only":true},`+
		`{"kind":"wait","wait_seconds":600},{"kind":"page_people","user_ids":["`+petr.id+`"],"importance":"important"}]`)
	phone := chain("phone", td, `[{"kind":"call","call_target":"people","user_ids":["`+ivan.id+`"]}]`)
	// Ivan's important rule only calls. The step cannot Page by Mention here.
	calls := chain("calls", td, `[{"kind":"page_people","user_ids":["`+ivan.id+`"],"importance":"important"}]`)
	quiet := chain("quiet", td, `[{"kind":"page_people","user_ids":["`+ivan.id+`"],"importance":"normal"}]`)
	search := chain("search", td, `[{"kind":"page_people","user_ids":["`+ivan.id+`"],"importance":"normal"}]`)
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
	route := func(name string, toTeams bool, entries, chains []map[string]string) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"name": name, "group_key": []string{"alertname", "system"},
			"deliver_to_teams": toTeams, "run_team_chains": toTeams, "policy": paging, "destination_entries": entries,
			"chain_entries": chains, "matchers": []map[string]string{{"label": "category", "op": "=", "value": name}}})
		api.json(http.MethodPost, "/api/v1/routes", string(b), http.StatusCreated)
	}
	route("Infrastructure", true, []map[string]string{
		{"destination_id": d, "severity_condition": "any"},
		{"destination_id": dests["infra-notice"], "severity_condition": "any"}}, []map[string]string{
		{"chain_id": devops}, {"chain_id": phone}, {"chain_id": calls},
		{"chain_id": quiet, "severity_condition": "below_critical"}})
	route("Search", false, []map[string]string{{"destination_id": d, "severity_condition": "below_critical"},
		{"destination_id": dests["search-notice"], "severity_condition": "any"}},
		[]map[string]string{{"chain_id": search, "severity_condition": "critical"}})
	(&runs{mm: e.mm}).putTeam(tp, func(m map[string]any) {
		m["chain_entries"] = []map[string]string{{"chain_id": payments}}
	})

	const rows = `SELECT (SELECT count(*) FROM escalation_runs) + (SELECT count(*) FROM escalation_run_steps) +
		(SELECT count(*) FROM notification_rule_runs) + (SELECT count(*) FROM pages) + (SELECT count(*) FROM page_users) +
		(SELECT count(*) FROM gateway_calls) + (SELECT count(*) FROM timers) + (SELECT count(*) FROM alert_groups) +
		(SELECT count(*) FROM timeline_entries)`
	pagesTotal := func() string {
		var out []string
		for _, x := range h.Replicas {
			for _, l := range strings.Split(string(call(t, http.MethodGet, x.Internal+"/metrics", "").body), "\n") {
				if strings.HasPrefix(l, "muster_pages_total") || strings.HasPrefix(l, "muster_delivery_attempts_total") {
					out = append(out, l)
				}
			}
		}
		return strings.Join(out, "\n")
	}
	beforeRows, beforeAudit, beforeSent := h.count(t, rows), h.count(t, `SELECT count(*) FROM audit_log`),
		len(e.notifications())
	beforeClock, beforePages := readClock(t, rep), pagesTotal()
	critical, warning := apiclient.SeverityLevelCritical, apiclient.SeverityLevelWarning
	offers := func(c *apiclient.ClientWithResponses, level *apiclient.SeverityLevel) *apiclient.
		ListDestinationChainPlayOffersResponse {
		t.Helper()
		resp, err := c.ListDestinationChainPlayOffersWithResponse(t.Context(), d,
			&apiclient.ListDestinationChainPlayOffersParams{
				SourceKind: apiclient.ListDestinationChainPlayOffersParamsSourceKindExample, SeverityLevel: level})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	play := func(c *apiclient.ClientWithResponses, body apiclient.DestinationChainPlayRequest) *apiclient.
		CreateDestinationChainPlayResponse {
		t.Helper()
		resp, err := c.CreateDestinationChainPlayWithResponse(t.Context(), d, body)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	example := apiclient.TestSource{Kind: apiclient.TestSourceKindExample}

	// C-42.FR-7: the offers for a critical Alert Group, for a warning one, and with the source's level.
	both := []string{"devops route Infrastructure in infra-critical,infra-notice",
		"payments team payments in infra-critical"}
	resp := offers(a, &critical)
	if resp.JSON200 == nil || resp.JSON200.SeverityLevel != critical {
		t.Fatalf("offers = %d %s", resp.StatusCode(), resp.Body)
	}
	if got := offerLines(resp.JSON200); !slices.Equal(got, both) {
		t.Errorf("the offers for critical: %v", got)
	}
	t.Logf("offers for critical: %s", resp.Body)
	withQuiet := []string{both[0], both[1], "quiet route Infrastructure in infra-critical,infra-notice"}
	for name, level := range map[string]*apiclient.SeverityLevel{"warning": &warning, "the source's": nil} {
		resp := offers(a, level)
		if resp.JSON200 == nil || resp.JSON200.SeverityLevel != warning || !slices.Equal(offerLines(resp.JSON200),
			withQuiet) {
			t.Errorf("the offers for %s: %d %s", name, resp.StatusCode(), resp.Body)
		}
	}

	// C-42.AC-6 and scenario 5: all chains from a Saturday 03:00 on one timeline.
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	saturday := now.In(berlin)
	for saturday.Weekday() != time.Saturday {
		saturday = saturday.AddDate(0, 0, 1)
	}
	saturday = time.Date(saturday.Year(), saturday.Month(), saturday.Day(), 3, 0, 0, 0, berlin)
	presp := play(a, apiclient.DestinationChainPlayRequest{Source: example, SeverityLevel: &critical, Start: &saturday})
	if presp.JSON200 == nil {
		t.Fatalf("play all = %d %s", presp.StatusCode(), presp.Body)
	}
	t.Logf("all chains: %s", presp.Body)
	gw := devmode.GatewayConnectionName
	want := []string{
		"+0 devops page 1 normal on_call(devops Main)@ivan in infra-critical,infra-notice",
		"+0 devops rule_action 1 normal @ivan mention in infra-critical,infra-notice",
		"+0 payments skipped 1 outside_working_hours",
		"+10 devops call 3 important @ivan call via " + gw,
		"+10 payments page 3 important people@petr in infra-critical",
		"+10 payments rule_action 3 important @petr mention in infra-critical",
		"+10 payments not_reached 3 important @petr no_account_link",
		"+15 payments rule_action 3 important @petr mention in infra-critical",
		"+15 payments not_reached 3 important @petr no_account_link",
	}
	p := presp.JSON200
	if got := chainPlayLines(p); !slices.Equal(got, want) {
		t.Errorf("all chains:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !p.Start.Equal(saturday) || !p.UnclaimedAt.MustGet().Equal(saturday.Add(25*time.Minute)) || p.RepeatsWithoutEnd {
		t.Errorf("start %v, unclaimed %v", p.Start, p.UnclaimedAt)
	}
	// From the business clock's now, the Alert Group Unclaimed 25 minutes on.
	presp = play(a, apiclient.DestinationChainPlayRequest{Source: example, SeverityLevel: &critical})
	if p := presp.JSON200; p == nil || p.Start.Sub(beforeClock.Now) < 0 || p.Start.Sub(beforeClock.Now) > time.Minute ||
		!p.UnclaimedAt.MustGet().Equal(p.Start.Add(25*time.Minute)) {
		t.Errorf("all chains from now = %d %s", presp.StatusCode(), presp.Body)
	}
	// One chain named plays only it, Paging in its offer's Destinations.
	presp = play(a, apiclient.DestinationChainPlayRequest{Source: example, SeverityLevel: &critical, Start: &saturday,
		Plays: &[]apiclient.ChainPlayChoice{{ChainId: payments, TeamId: &tp}}})
	if presp.JSON200 == nil || !slices.Equal(chainPlayLines(presp.JSON200), slices.DeleteFunc(slices.Clone(want),
		func(l string) bool { return strings.Contains(l, " devops ") })) {
		t.Errorf("payments alone = %d %s", presp.StatusCode(), presp.Body)
	}

	// C-42.FR-9, C-42.AC-10: with a step-by-step test of infra-critical going on, the offers are the same and playing
	// all chains adds no post and no Thread reply to its Test message.
	tested := func() int64 { return h.count(t, `SELECT count(*) FROM audit_log WHERE action = 'destination.tested'`) }
	beforeTested := tested()
	var run testRun
	x := api.do(http.MethodPost, "/api/v1/destinations/"+d+"/test-runs",
		`{"source":{"kind":"example"},"severity_level":"critical"}`)
	decode(t, x, &run)
	if x.status != http.StatusCreated || tested() != beforeTested+1 {
		t.Fatalf("test run = %d %s, destination.tested %d → %d", x.status, x.body, beforeTested, tested())
	}
	posts := e.posts()
	var root mmPost
	for _, p := range posts {
		if p.RootID == "" && p.ChannelID == "ch-infra-critical" {
			root = p
		}
	}
	replies := len(e.replies(root.ID))
	if got := offerLines(offers(a, &critical).JSON200); !slices.Equal(got, both) {
		t.Errorf("the offers with a test going on: %v", got)
	}
	afterAudit := h.count(t, `SELECT count(*) FROM audit_log`)
	if presp := play(a, apiclient.DestinationChainPlayRequest{Source: example, SeverityLevel: &critical}); presp.
		JSON200 == nil || len(presp.JSON200.Moments) == 0 {
		t.Errorf("play all with a test going on = %d %s", presp.StatusCode(), presp.Body)
	}
	if n := len(e.posts()); n != len(posts) || len(e.replies(root.ID)) != replies || root.ID == "" {
		t.Errorf("posts %d → %d, replies to the test message %q %d → %d", len(posts), n, root.ID, replies,
			len(e.replies(root.ID)))
	}
	t.Logf("with test run %s going on: %d posts, %d replies to its Test message, before and after", run.ID,
		len(posts), replies)

	// Nothing was written, sent, counted or recorded by the offers and the plays, and neither clock moved.
	if n := h.count(t, rows); n != beforeRows {
		t.Errorf("rows %d → %d", beforeRows, n)
	}
	if n := h.count(t, `SELECT count(*) FROM audit_log`); n != afterAudit || afterAudit != beforeAudit+1 {
		t.Errorf("audit log %d → %d → %d (the test run's step only)", beforeAudit, afterAudit, n)
	}
	if n := len(e.notifications()); n != beforeSent {
		t.Errorf("the fake gateway received %d", n-beforeSent)
	}
	if got := readClock(t, rep); got.OffsetSeconds != beforeClock.OffsetSeconds {
		t.Errorf("the development clock moved: %+v → %+v", beforeClock, got)
	}
	if got := pagesTotal(); got != beforePages {
		t.Errorf("muster_pages_total, muster_delivery_attempts_total %q → %q", beforePages, got)
	}

	// C-42.FR-10, C-42.AC-8: the Permission of both operations.
	_, responder := personWithToken(t, admin, r.App, "rita", "responder")
	_, viewer := personWithToken(t, admin, r.App, "victor", "viewer")
	beforeAudit = h.count(t, `SELECT count(*) FROM audit_log`)
	for name, c := range map[string]*patClient{"responder": &responder, "viewer": &viewer, "nobody": nil} {
		status := http.StatusForbidden
		if c == nil {
			status = http.StatusUnauthorized
		}
		if resp := offers(client(c), &critical); resp.StatusCode() != status {
			t.Errorf("the offers by %s = %d", name, resp.StatusCode())
		}
		if resp := play(client(c), apiclient.DestinationChainPlayRequest{Source: example}); resp.StatusCode() != status {
			t.Errorf("all chains by %s = %d", name, resp.StatusCode())
		}
	}
	if n := h.count(t, `SELECT count(*) FROM audit_log`); n != beforeAudit {
		t.Errorf("audit log %d → %d after the refusals", beforeAudit, n)
	}
}

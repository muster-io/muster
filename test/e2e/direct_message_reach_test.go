// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/pkg/apiclient"
)

// TestDirectMessageReach follows the same link through the three refusals and three independent
// recoveries. A direct message can reach Ivan without any Destination or a reachable Mention.
func TestDirectMessageReach(t *testing.T) {
	x := newDirectFixture(t)
	x.save(x.ivan.id, x.telegram)
	_, button := x.privatePage("button")
	person := func(state string) { t.Helper(); x.fake(http.MethodPut, x.ftg+"/people/7001", state) }
	const started = `{"started":true,"blocked":false}`
	set := func(value bool) {
		t.Helper()
		if a := putOrganization(x.api, func(m map[string]any) { m["direct_messages"] = value }); a.status != http.StatusOK {
			t.Fatalf("direct messages %v: %d", value, a.status)
		}
	}
	person(`{"blocked":true}`)
	x.adv(2)
	blocked := x.fire("blocked", "APIDown", "direct", false)
	x.refused(blocked, "bot_blocked")
	since := x.checkDirectMark("unreachable", "bot_blocked")
	x.checkScheduleReach("bot_blocked", "", false)

	// This Destination belongs to another Route that names the same chain.
	// Ivan has no Mattermost link yet. Neither the play nor a saved rule clears his mark.
	x.mmConn = x.connection(200)
	dest := x.destination("reach", x.mmConn, "ch-infra-critical", nil, 100)
	body, err := json.Marshal(map[string]any{"name": "reach", "group_key": []string{"alertname", "cluster"},
		"matchers":            []map[string]string{{"label": "team", "op": "=", "value": "reach"}},
		"destination_entries": []map[string]string{{"destination_id": dest, "severity_condition": "any"}},
		"chain_entries":       []map[string]string{{"chain_id": x.id}}, "policy": x.routes.paging})
	if err != nil {
		t.Fatal(err)
	}
	route := x.api.json(http.MethodPost, "/api/v1/routes", string(body), http.StatusCreated)["id"].(string)
	x.checkScheduleReach("bot_blocked", dest, false)
	x.checkDirectPlay(dest, route)
	x.save(x.ivan.id, x.telegram) // the earlier PUT without the read-only object
	set(false)
	x.checkDirectMark("unsupported", "direct_messages_disabled")
	x.checkScheduleReach("", dest, false)
	set(true)
	if !x.checkDirectMark("unreachable", "bot_blocked").Equal(since) {
		t.Fatal("the saved rule or setting changed the time of the refusal")
	}

	// The next Page is still attempted. An intermediate hold keeps the old mark and creates
	// no additional Page. Only delivery clears it.
	person(started)
	x.faultChat(7001, fakeserver.Fault{Status: 429, RetryAfterSeconds: 15, Times: 1})
	g := x.fire("retry", "APIDown", "direct", false)
	x.waitDirect(g, `d.state='waiting' AND d.last_error_class='retry_after' AND d.attempts=0`, 1)
	if !x.checkDirectMark("unreachable", "bot_blocked").Equal(since) {
		t.Fatal("retry changed the mark")
	}
	x.adv(16)
	x.delivered(g, 1)
	x.checkDirectMark("available", "")
	x.checkScheduleReach("", dest, true)
	set(false)
	x.checkScheduleReach("", dest, false)
	set(true)
	x.checkDirectStatistics(3, 1)

	x.faultChat(7001, fakeserver.Fault{Status: 400, Times: 1,
		Body: `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`})
	x.adv(2)
	x.refused(x.fire("gone", "APIDown", "direct", false), "account_unavailable")
	x.checkDirectMark("unreachable", "account_unavailable")
	x.checkScheduleReach("account_unavailable", dest, false)
	x.pressPage(button, 7001, "Acknowledge", "Done: Acknowledge")
	x.checkDirectMark("available", "")
	x.checkScheduleReach("", dest, true)

	person(`{"started":false}`)
	x.adv(2)
	x.refused(x.fire("closed", "APIDown", "direct", false), "direct_messages_not_accepted")
	x.checkDirectMark("unreachable", "direct_messages_not_accepted")
	x.checkScheduleReach("direct_messages_not_accepted", dest, false)
	person(started)
	token := x.startTelegram(x.ivan, x.conn)
	if got := x.private(devmode.TelegramConnectionBotToken, 7001, "ivan_t", "/start "+token); got != "Linked to Muster user Ivan (ivan)" {
		t.Fatalf("link Telegram again: %q", got)
	}
	x.checkDirectMark("available", "")
	x.checkScheduleReach("", dest, true)

	// Two actions at the same instant. Delivery in Mattermost cannot clear the Telegram mark.
	x.linkMattermost(x.ivan.session, x.mmConn, "alice", "u-alice")
	links := x.ivan.session.json(http.MethodGet, "/api/v1/me/account-links", "", http.StatusOK)
	mmID := linkOf(t, links, "mattermost")["id"].(string)
	x.save(x.ivan.id, x.telegram, apiclient.NotificationRuleAction{Kind: "direct_message", AccountLinkId: &mmID})
	person(`{"blocked":true}`)
	x.adv(2)
	both := x.fire("both", "APIDown", "direct", false)
	x.waitDirect(both, `d.state='not_delivered' AND p.reason='bot_blocked' AND u.reason=p.reason`, 1)
	x.waitDirect(both, `d.state='sent' AND p.state='delivered' AND u.outcome='delivered'`, 1)
	x.checkDirectMark("unreachable", "bot_blocked")
	x.checkScheduleReach("bot_blocked", "", false)
	links = x.ivan.session.json(http.MethodGet, "/api/v1/me/account-links", "", http.StatusOK)
	if dm := linkOf(t, links, "mattermost")["direct_messages"].(map[string]any); dm["state"] != "available" || dm["reason"] != nil || dm["since"] != nil {
		t.Errorf("Mattermost: %v", dm)
	}
	x.checkDirectStatistics(7, 4)
}

// Both Account link lists and the read of the saved rule agree, including the time.
func (x *directFixture) checkDirectMark(state, reason string) time.Time {
	t := x.t
	t.Helper()
	me := x.ivan.session.json(http.MethodGet, "/api/v1/me/account-links", "", http.StatusOK)
	admin := x.api.json(http.MethodGet, "/api/v1/users/"+x.ivan.id+"/account-links", "", http.StatusOK)
	own := linkOf(t, me, "telegram")["direct_messages"]
	other := linkOf(t, admin, "telegram")["direct_messages"]
	rules, err := x.client.GetUserNotificationRulesWithResponse(t.Context(), x.ivan.id)
	if err != nil || rules.JSON200 == nil || len(rules.JSON200.Important) == 0 {
		t.Fatalf("read saved rules: %v, %v", rules, err)
	}
	action := rules.JSON200.Important[0]
	link := action.AccountLink.MustGet()
	if link.Id != *x.telegram.AccountLinkId || action.Available == nil || *action.Available != (state != "unsupported") || link.DirectMessages == nil {
		t.Fatalf("saved action: %+v", action)
	}
	dm := link.DirectMessages
	body, err := json.Marshal(dm)
	if err != nil {
		t.Fatal(err)
	}
	var saved any
	if err := json.Unmarshal(body, &saved); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(own, other) || !reflect.DeepEqual(own, saved) || string(dm.State) != state ||
		(reason == "" && !dm.Reason.IsNull()) || (reason != "" && string(dm.Reason.MustGet()) != reason) {
		t.Fatalf("Account links: %v, %v, saved action: %v, want %s %s", own, other, saved, state, reason)
	}
	if state == "unreachable" {
		if since := dm.Since.MustGet(); !since.IsZero() {
			return since
		}
		t.Fatal("missing refusal time")
	}
	if !dm.Since.IsNull() {
		t.Errorf("%s: since %v", state, dm.Since)
	}
	return time.Time{}
}

func (x *directFixture) checkScheduleReach(reason, dest string, reaches bool) {
	t := x.t
	t.Helper()
	var now struct{ Items []apiclient.TeamOnCall }
	decode(t, x.api.do(http.MethodGet, "/api/v1/on-call-now?teams=all", ""), &now)
	var schedule string
	for _, it := range now.Items {
		if it.Team.Id != x.team {
			continue
		}
		schedule = it.Schedule.MustGet().Id
		if it.User.MustGet().Id != x.ivan.id || dest == "" && len(it.Unreachable) != 0 ||
			dest != "" && (len(it.Unreachable) != 1 || it.Unreachable[0].Destination.Id != dest ||
				it.Unreachable[0].DirectMessageReaches == nil || *it.Unreachable[0].DirectMessageReaches != reaches) {
			t.Fatalf("On call now: %+v, want Destination %s, reaches %v", it, dest, reaches)
		}
	}
	if schedule == "" {
		t.Fatal("missing main Schedule")
	}
	day := readClock(t, x.r).Now.UTC().Format(time.DateOnly)
	path := "/api/v1/schedules/" + schedule + "/on-call?from=" + day + "T12:00:00Z&to=" + day + "T13:00:00Z"
	var res struct{ Warnings []apiclient.ScheduleWarning }
	decode(t, x.api.do(http.MethodGet, path, ""), &res)
	var marked, mentions int
	for _, w := range res.Warnings {
		switch w.Kind {
		case apiclient.ScheduleWarningKindDirectUnreachable:
			marked++
			if w.User.MustGet().Id != x.ivan.id || w.Messenger.MustGet() != "telegram" || string(w.DirectReason.MustGet()) != reason ||
				w.Start.IsNull() || w.End.IsNull() || w.RotationLayer.IsNull() || !w.Destination.IsNull() || !w.Reason.IsNull() {
				t.Errorf("direct warning: %+v", w)
			}
		case apiclient.ScheduleWarningKindUnreachable:
			mentions++
			if w.Destination.MustGet().Id != dest || w.DirectMessageReaches == nil || *w.DirectMessageReaches != reaches || !w.DirectReason.IsNull() {
				t.Errorf("Mention warning: %+v", w)
			}
		case apiclient.ScheduleWarningKindDisabled, apiclient.ScheduleWarningKindGap,
			apiclient.ScheduleWarningKindNotInTeam, apiclient.ScheduleWarningKindViewer:
			t.Errorf("unexpected Schedule warning: %+v", w)
		}
	}
	if (marked == 1) != (reason != "") || (mentions == 1) != (dest != "") || marked > 1 || mentions > 1 {
		t.Errorf("warnings: %+v, want direct reason %q, Destination %q", res.Warnings, reason, dest)
	}
}

func (x *directFixture) checkDirectPlay(dest, route string) {
	t := x.t
	t.Helper()
	before := x.h.count(t, `SELECT count(*) FROM pages`)
	resp, err := x.client.CreateDestinationChainPlayWithResponse(t.Context(), dest, apiclient.DestinationChainPlayRequest{
		Source: apiclient.TestSource{Kind: apiclient.TestSourceKindExample}, SeverityLevel: new(apiclient.SeverityLevelCritical),
		Plays: &[]apiclient.ChainPlayChoice{{ChainId: x.id, RouteId: &route}}})
	if err != nil || resp.JSON200 == nil {
		t.Fatalf("play: %v, %v", resp, err)
	}
	var direct int
	for _, m := range resp.JSON200.Moments {
		for _, e := range m.Entries {
			if e.Kind == "direct_message" {
				direct++
				if e.Messenger.MustGet() != "telegram" || e.DirectUnreachableReason.MustGet() != "bot_blocked" || !e.Reason.IsNull() {
					t.Errorf("direct action in play: %+v", e)
				}
			}
		}
	}
	if direct != 1 || before != x.h.count(t, `SELECT count(*) FROM pages`) || len(x.privatePages(7001)) != 1 {
		t.Errorf("play: %+v", resp.JSON200)
	}
}

func (x *directFixture) checkDirectStatistics(count, missed int) {
	t := x.t
	t.Helper()
	now := readClock(t, x.r).Now.UTC()
	var stats struct {
		Items []apiclient.PageStatisticsItem
	}
	decode(t, x.api.do(http.MethodGet, "/api/v1/page-statistics?from="+now.Add(-time.Hour).Format(time.RFC3339)+
		"&to="+now.Add(time.Hour).Format(time.RFC3339), ""), &stats)
	for _, item := range stats.Items {
		if item.User.Id == x.ivan.id {
			if item.PagedCount != 0 || item.CallsCount != 0 || item.DirectMessagesCount != count || item.NotReachedCount != missed {
				t.Errorf("Who was Paged: %+v, want %d direct, %d missed", item, count, missed)
			}
			return
		}
	}
	t.Fatal("Ivan is missing from Who was Paged")
}

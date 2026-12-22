// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/pkg/apiclient"
)

// directFixture runs the same On-call and Notification rule through the queue and the sender tests.
type directFixture struct {
	*linksEnv
	client         *apiclient.ClientWithResponses
	ivan           linker
	team, page, id string
	telegram       apiclient.NotificationRuleAction
	routes         *removal
	chain          func(string, string) string
	save           func(string, ...apiclient.NotificationRuleAction)
}

func newDirectFixture(t *testing.T) *directFixture {
	t.Helper()
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	e := &linksEnv{timersEnv: &timersEnv{tgd: newTGD(t, h, r)}}
	api := e.api
	ctx := t.Context()
	client, err := apiclient.NewClientWithResponses(r.App+"/api/v1",
		apiclient.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
			req.Header.Set("Authorization", "Bearer "+api.token)
			return nil
		}))
	if err != nil {
		t.Fatal(err)
	}
	ivan := e.person("Ivan", "ivan", "responder")
	token := e.startTelegram(ivan, e.conn)
	if got := e.private(devmode.TelegramConnectionBotToken, 7001, "ivan_t", "/start "+token); got != "Linked to Muster user Ivan (ivan)" {
		t.Fatalf("link Telegram: %q", got)
	}
	links := ivan.session.json(http.MethodGet, "/api/v1/me/account-links", "", http.StatusOK)
	tg := linkOf(t, links, "telegram")["id"].(string)
	telegram := apiclient.NotificationRuleAction{Kind: "direct_message", AccountLinkId: &tg}
	save := func(user string, actions ...apiclient.NotificationRuleAction) {
		t.Helper()
		get, err := client.GetUserNotificationRulesWithResponse(ctx, user)
		if err != nil || get.JSON200 == nil || get.JSON200.Etag == nil {
			t.Fatalf("read rules: %v, %v", get, err)
		}
		update, err := client.UpdateUserNotificationRulesWithResponse(ctx, user,
			&apiclient.UpdateUserNotificationRulesParams{IfMatch: *get.JSON200.Etag},
			apiclient.NotificationRulesUpdate{State: "custom", Normal: &[]apiclient.NotificationRuleAction{{Kind: "mention"}}, Important: &actions})
		if err != nil || update.JSON200 == nil {
			t.Fatalf("save rules: %v, %v", update, err)
		}
	}
	team := api.json(http.MethodPost, "/api/v1/teams",
		`{"name":"devops","slug":"devops","own_working_hours":false,"destination_entries":[]}`, http.StatusCreated)["id"].(string)
	api.json(http.MethodPost, "/api/v1/teams/"+team+"/users", `{"user_id":"`+ivan.id+`"}`, http.StatusCreated)
	start := readClock(t, r).Now.UTC().AddDate(0, 0, -7).Format("2006-01-02")
	main := api.json(http.MethodPost, "/api/v1/schedules", `{"team_id":"`+team+`","name":"Main","time_zone":"UTC",`+
		`"rotation_layers":[{"name":"Week","user_ids":["`+ivan.id+`"],"shift_length":"week","handover_time":"10:00",`+
		`"handover_day":"monday","start_date":"`+start+`","limits":null}]}`, http.StatusCreated)["id"].(string)
	chain := func(name, steps string) string {
		t.Helper()
		return api.json(http.MethodPost, "/api/v1/escalation-chains", `{"name":"`+name+`","owning_team_id":"`+team+
			`","steps":[`+steps+`]}`, http.StatusCreated)["id"].(string)
	}
	page := `{"kind":"page_on_call","schedule_id":"` + main + `","importance":"important"}`
	id := chain("direct", page)
	routes := &removal{mm: e.mm}
	for _, item := range api.json(http.MethodGet, "/api/v1/route-profiles", "", http.StatusOK)["items"].([]any) {
		if p := item.(map[string]any); p["id"] == "paging" {
			routes.paging = p["policy"].(map[string]any)
		}
	}
	routes.route("direct", nil, []string{id}, nil)
	return &directFixture{linksEnv: e, client: client, ivan: ivan, team: team, page: page, id: id, telegram: telegram, routes: routes, chain: chain, save: save}
}

// TestDirectMessagePages uses real Account links and Alertmanager Snapshots. The single-step chain
// runs out immediately, so every delayed action also checks that exhaustion is not a stop.
func TestDirectMessagePages(t *testing.T) {
	x := newDirectFixture(t)
	e, client, ivan := x.linksEnv, x.client, x.ivan
	h, r, api, ctx := e.h, e.r, e.api, t.Context()
	team, page, id, routes, chain := x.team, x.page, x.id, x.routes, x.chain
	e.mmConn = e.connection(200)
	e.linkMattermost(ivan.session, e.mmConn, "alice", "u-alice")
	links := ivan.session.json(http.MethodGet, "/api/v1/me/account-links", "", http.StatusOK)
	mmID := linkOf(t, links, "mattermost")["id"].(string)
	type action = apiclient.NotificationRuleAction
	telegram := x.telegram
	save := func(actions ...action) { t.Helper(); x.save(ivan.id, actions...) }
	mattermost := action{Kind: "direct_message", AccountLinkId: &mmID}
	wait := action{Kind: "wait", WaitSeconds: new(180)}
	// Keep the queue pending through the clock advances, including the changes of Role.
	// Check that each Page has actually reached this durable hold before changing eligibility.
	e.fake(http.MethodPost, e.ftg+"/faults", `{"path":"/bot*/sendMessage","status":429,"times":1,"retry_after_seconds":7200,"body_contains":"\"chat_id\":7001,"}`)
	dest := e.destination("direct", e.mmConn, "ch-infra-critical", nil, 100)
	routes.route("published", []string{dest}, []string{id}, nil)
	fire := func(cluster string) string { return e.fire(cluster, "APIDown", "direct", false) }

	// Check the exact Page reference and both public reads, also for repeated actions at one instant.
	check := func(g, state string, messengers ...string) {
		t.Helper()
		// Only Telegram waits. Each Mattermost Page already reached Ivan,
		// including after the run stops and only its edit is left.
		outcome := func(m string) string {
			if m == "mattermost" {
				return "delivered"
			}
			return state
		}
		connection := map[string]string{"telegram": e.conn, "mattermost": e.mmConn}
		var count int64
		for _, m := range messengers {
			if m == "telegram" {
				count++
			}
		}
		if n := int64(len(messengers)) - count; n > 0 {
			x.waitDirect(g, "d.state='sent' AND d.lease_until IS NULL AND d.chat_id IS NOT NULL AND d.message_id IS NOT NULL AND p.state='delivered' AND u.outcome='delivered'", n)
		}
		if state == "pending" && count > 0 {
			eventually(t, "all private Pages waiting through the Telegram hold", func() bool {
				return h.count(t, `SELECT count(*) FROM direct_messages d
					JOIN alert_groups g ON g.id=d.alert_group_id
					JOIN telegram_chat_holds h ON h.connection_id=d.connection_id AND h.chat_id='7001'
					WHERE g.public_id='`+g+`' AND d.state='waiting' AND d.lease_until IS NULL AND d.next_attempt_at=h.held_until`) == count
			})
		}
		res, err := client.GetAlertGroupTimelineWithResponse(ctx, g, &apiclient.GetAlertGroupTimelineParams{
			Kind: &[]apiclient.TimelineKind{"escalation"}, Order: new(apiclient.GetAlertGroupTimelineParamsOrder("asc"))})
		if err != nil || res.JSON200 == nil {
			t.Fatalf("read timeline: %v, %v", res, err)
		}
		var got []string
		for _, item := range res.JSON200.Items {
			x, err := item.AsTimelineEscalationEntry()
			if err != nil {
				t.Fatal(err)
			}
			if x.Event != "paged" {
				continue
			}
			c := x.DirectConnection.MustGet()
			messenger := string(c.Type)
			want := outcome(messenger)
			if x.PageKind == nil || *x.PageKind != "direct_message" || x.Outcome == nil || string(*x.Outcome) != want || c.Id != connection[messenger] ||
				x.Loudness != "quiet" || len(x.Mentions) != 0 || !x.Reason.IsNull() || len(x.PagedUsers) != 1 ||
				x.PagedUsers[0].Login == nil || *x.PagedUsers[0].Login != "ivan" || x.Importance.MustGet() != "important" {
				t.Fatalf("direct message Timeline entry: %+v", x)
			}
			queue := map[string]string{"pending": "waiting", "not_delivered": "dropped", "delivered": "sent"}[want]
			// Timeline exposes its entry id, while runs expose ordered Pages.
			// Compare the exact referenced Page and its ordinal, even for two
			// Telegram actions due together with the same timestamp.
			if n := h.count(t, fmt.Sprintf(`SELECT count(*) FROM timeline_entries t
                JOIN pages p ON p.id=t.direct_page_id AND p.alert_group_id=t.alert_group_id
                JOIN direct_messages d ON d.page_id=p.id AND d.alert_group_id=t.alert_group_id AND d.connection_id=p.direct_connection_id
                JOIN connections c ON c.id=d.connection_id
                JOIN alert_groups g ON g.id=t.alert_group_id
                WHERE g.public_id='%s' AND t.public_id='%s' AND c.public_id='%s' AND d.public_id LIKE 'DM%%' AND d.state='%s' AND p.state='%s'
                AND (SELECT count(*) FROM pages earlier WHERE earlier.alert_group_id=g.id AND earlier.kind='direct_message' AND earlier.id<p.id)=%d`,
				g, x.Id, c.Id, queue, want, len(got))); n != 1 {
				t.Fatalf("wrong Page for Timeline entry %s of %s", x.Id, g)
			}
			got = append(got, messenger)
		}
		if !slices.Equal(got, messengers) {
			t.Fatalf("Timeline of %s: got %v, want %v", g, got, messengers)
		}
		list, err := client.ListEscalationChainRunsWithResponse(ctx, id, nil)
		if err != nil || list.JSON200 == nil {
			t.Fatalf("list runs: %v, %v", list, err)
		}
		got = nil
		for _, run := range list.JSON200.Items {
			if run.AlertGroup.Id != g {
				continue
			}
			for _, st := range run.Steps {
				for _, p := range st.Pages {
					if p.Kind == "mention" {
						continue
					}
					c := p.DirectConnection.MustGet()
					messenger := string(c.Type)
					person := "pending"
					if messenger == "mattermost" {
						person = "delivered"
					}
					if p.Kind != "direct_message" || string(p.Outcome) != outcome(messenger) || c.Id != connection[messenger] || !p.Reason.IsNull() ||
						len(p.People) != 1 || p.People[0].User.Login == nil || *p.People[0].User.Login != "ivan" || string(p.People[0].Outcome) != person {
						t.Fatalf("direct message Page: %+v", p)
					}
					got = append(got, string(p.DirectConnection.MustGet().Type))
				}
			}
		}
		if !slices.Equal(got, messengers) {
			t.Fatalf("run of %s: got %v, want %v", g, got, messengers)
		}
		if n := h.count(t, `SELECT count(*) FROM direct_messages d
			JOIN alert_groups a ON a.id=d.alert_group_id
			WHERE a.public_id='`+g+`'`); n != int64(len(messengers)) {
			t.Fatalf("%d queue rows joined to the Timeline of %s", n, g)
		}
	}
	save(telegram, wait, telegram)
	g := e.fire("twice", "APIDown", "published", true)
	check(g, "pending", "telegram")
	e.adv(180)
	check(g, "pending", "telegram", "telegram")
	if replies := e.repliesIn("ch-infra-critical"); len(replies) != 0 {
		t.Fatalf("direct messages added Thread replies: %v", replies)
	}
	// The run started for an eligible person. Losing the right to be Paged during the wait
	// skips only the later action. The first Page remains, with no second queue row.
	userPath := "/api/v1/users/" + ivan.id
	role := func(value string) {
		t.Helper()
		user := api.do(http.MethodGet, userPath, "")
		api.json(http.MethodPut, userPath, `{"name":"Ivan","role":"`+value+`"}`, http.StatusOK, "If-Match", user.header.Get("ETag"))
	}
	for _, reason := range []string{"viewer", "disabled"} {
		group := fire("became-" + reason)
		check(group, "pending", "telegram")
		if reason == "viewer" {
			role("viewer")
		} else {
			api.json(http.MethodPost, userPath+"/disable", "", http.StatusOK)
		}
		e.adv(180)
		if got := e.pageEntries(group, "paged", "escalation_step_skipped"); !slices.Equal(got, []string{
			"paged/ivan", "escalation_step_skipped/" + reason + "/ivan"}) {
			t.Fatalf("became %s while waiting: %v", reason, got)
		}
		check(group, "pending", "telegram")
		if reason == "viewer" {
			role("responder")
		} else {
			api.json(http.MethodPost, userPath+"/enable", "", http.StatusOK)
		}
	}
	// Earlier Snapshots can have gone stale during the eligibility checks.
	mainGroup := fire("main")
	ack, snooze, resolve, attached := fire("ack"), fire("snooze"), fire("resolve"), fire("attached")
	e.command(ack, "acknowledge")
	api.json(http.MethodPost, "/api/v1/alert-groups/"+snooze+"/snooze", `{"no_end":true}`, http.StatusOK)
	e.command(resolve, "resolve")
	api.json(http.MethodPost, "/api/v1/alert-groups/"+attached+"/attach", `{"main_alert_group_id":"`+mainGroup+`"}`, http.StatusOK)
	e.adv(180)
	for _, stopped := range []string{ack, snooze, resolve, attached} {
		check(stopped, "not_delivered", "telegram")
		if entries := e.pageEntries(stopped, "page_not_delivered"); len(entries) != 0 {
			t.Fatalf("stop recorded %v", entries)
		}
	}
	e.command(ack, "unacknowledge")
	e.settle()
	if got := e.pageEntries(ack, "paged"); !slices.Equal(got, []string{"paged/ivan", "paged/ivan"}) {
		t.Fatalf("new generation: %v", got)
	}

	// The public Timeline must retain the relative order of different action kinds, including
	// when a timer catches up on two expired waits in a single dispatch.
	mention := action{Kind: "mention"}
	short := action{Kind: "wait", WaitSeconds: new(60)}
	order := func(group string, want ...string) {
		t.Helper()
		res, err := client.GetAlertGroupTimelineWithResponse(ctx, group, &apiclient.GetAlertGroupTimelineParams{
			Kind: &[]apiclient.TimelineKind{"escalation"}, Order: new(apiclient.GetAlertGroupTimelineParamsOrder("asc"))})
		if err != nil || res.JSON200 == nil {
			t.Fatalf("Timeline: %v, %v", res, err)
		}
		var sequence []string
		for _, entry := range res.JSON200.Items {
			x, err := entry.AsTimelineEscalationEntry()
			if err != nil {
				t.Fatal(err)
			}
			if x.Event != "paged" {
				continue
			}
			if x.PageKind != nil && *x.PageKind == "direct_message" {
				sequence = append(sequence, string(x.DirectConnection.MustGet().Type))
			} else {
				sequence = append(sequence, "mention")
			}
		}
		if !slices.Equal(sequence, want) {
			t.Fatalf("Timeline order: %v, want %v", sequence, want)
		}
	}
	save(short, telegram, short, mention)
	delayed := e.fire("delayed", "APIDown", "published", true)
	without := fire("without")
	e.adv(180)
	order(delayed, "telegram", "mention")
	if got := e.pageEntries(without, "paged", "page_not_delivered"); !slices.Equal(got, []string{"paged/ivan", "page_not_delivered/no_root_message/ivan"}) {
		t.Fatalf("overdue action order without a Destination: %v", got)
	}
	save(telegram, mention, mattermost)
	ordered := e.fire("ordered", "APIDown", "published", true)
	order(ordered, "telegram", "mention", "mattermost")
	x.waitDirect(ordered, "d.state='sent' AND p.state='delivered' AND u.outcome='delivered'", 1)
	e.adv(2)
	save(telegram, mattermost, telegram)
	together := fire("together")
	check(together, "pending", "telegram", "mattermost", "telegram")
	e.command(together, "acknowledge")
	check(together, "not_delivered", "telegram", "mattermost", "telegram")
	save(action{Kind: "mention"}, wait, telegram, wait, telegram, wait, mattermost, telegram)
	late := fire("late")
	e.adv(600)
	check(late, "pending", "telegram", "mattermost")
	if got := e.pageEntries(late, "page_not_delivered"); !slices.Equal(got, []string{"page_not_delivered/no_root_message/ivan"}) {
		t.Fatalf("Mention without a Root message: %v", got)
	}
	e.command(late, "resolve")
	check(late, "not_delivered", "telegram", "mattermost")
	save(telegram)
	(&runs{mm: e.mm}).putTeam(team, func(m map[string]any) {
		m["team_mentions"] = []map[string]string{{"connection_id": e.mmConn, "group": "devops-oncall"}}
	})
	teams := chain("teams", `{"kind":"page_team"},{"kind":"page_team","everyone":"here"}`)
	routes.route("teams", []string{dest}, []string{teams}, nil)
	whole := e.fire("whole", "Everyone", "teams", true)
	if got := e.pageFields(whole); !slices.Equal(got, []string{"team:devops", "everyone:here"}) {
		t.Fatalf("Team Pages: %v", got)
	}
	if n := h.count(t, `SELECT count(*) FROM direct_messages d JOIN alert_groups g ON g.id=d.alert_group_id
		WHERE g.public_id='`+whole+`'`); n != 0 {
		t.Fatal("a Team step made a direct message")
	}
	repeat := chain("repeat", page+`,{"kind":"wait","wait_seconds":60},{"kind":"repeat","repeat_from":1,"repeat_times":1}`)
	routes.route("repeat", nil, []string{repeat}, nil)
	repeated := e.fire("repeated", "APIDown", "repeat", false)
	e.adv(60)
	if n := h.count(t, `SELECT count(DISTINCT d.notification_rule_run_id) FROM direct_messages d
		JOIN alert_groups g ON g.id=d.alert_group_id WHERE g.public_id='`+repeated+`'`); n != 2 {
		t.Fatalf("repeat: %d distinct rule runs", n)
	}

	setEnabled := func(enabled bool) {
		t.Helper()
		if a := putOrganization(api, func(m map[string]any) { m["direct_messages"] = enabled }); a.status != http.StatusOK {
			t.Fatalf("update Organization: %d", a.status)
		}
	}
	skip := func(g string, reasons ...string) {
		t.Helper()
		if got := e.pageEntries(g, "escalation_step_skipped"); !slices.Equal(got, reasons) {
			t.Fatalf("skips: %v, want %v", got, reasons)
		}
	}
	setEnabled(false)
	off := fire("disabled")
	check(off, "pending")
	skip(off, "escalation_step_skipped/direct_messages_disabled/ivan")
	setEnabled(true)
	check(fire("enabled"), "pending", "telegram")
	save(mattermost, telegram)
	api.json(http.MethodDelete, "/api/v1/users/"+ivan.id+"/account-links/"+mmID, "", http.StatusNoContent)
	unlinked := fire("unlinked")
	check(unlinked, "pending", "telegram")
	skip(unlinked, "escalation_step_skipped/account_link_deleted/ivan")
	if got := e.pageEntries(unlinked, "paged", "escalation_step_skipped"); !slices.Equal(got, []string{"escalation_step_skipped/account_link_deleted/ivan", "paged/ivan"}) {
		t.Fatalf("skipped action order: %v", got)
	}
	api.json(http.MethodDelete, "/api/v1/connections/"+e.conn, "", http.StatusNoContent)
	gone := fire("gone")
	skip(gone, "escalation_step_skipped/account_link_deleted/ivan", "escalation_step_skipped/connection_deleted/ivan")
	check(gone, "pending")
	check(unlinked, "pending", "telegram")

	now := readClock(t, r).Now.UTC().Truncate(time.Second)
	api.json(http.MethodPost, "/api/v1/maintenance-windows", fmt.Sprintf(`{"object":{"type":"integration","id":%q},"start":%q,"end":%q}`,
		e.integration, now.Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339)), http.StatusCreated)
	eventually(t, "Maintenance stops earlier direct messages", func() bool {
		return h.count(t, `SELECT count(*) FROM direct_messages WHERE state='waiting'`) == 0
	})
	check(unlinked, "not_delivered", "telegram")
}

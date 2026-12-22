// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	buttonid "github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/pkg/apiclient"
)

func (x *directFixture) directRule(messenger string) {
	x.t.Helper()
	x.api.json(http.MethodDelete, "/api/v1/users/"+x.ivan.id+"/account-links/"+*x.telegram.AccountLinkId, "", http.StatusNoContent)
	links := x.ivan.session.json(http.MethodGet, "/api/v1/me/account-links", "", http.StatusOK)
	id := linkOf(x.t, links, messenger)["id"].(string)
	x.save(x.ivan.id, apiclient.NotificationRuleAction{Kind: "direct_message", AccountLinkId: &id})
}

// Send an Alert with extra labels and annotations. Neither messenger should
// include them, even when the Route also delivers to another messenger.
func (x *directFixture) firstDirectPage(team string) (group, text string) {
	x.t.Helper()
	x.group("first", "PaymentsAPIDown")
	x.alert("first", "a", `{"team":"`+team+`","severity":"critical","cluster":"now","instance":"secret-instance","region":"secret-region"}`,
		`,"annotations":{"description":"secret-description","private":"secret-annotation"}`)
	x.notify("first", "first notification")
	group = x.groupOf("now")
	x.waitDirect(group, "d.state='sent' AND d.edit_state='none' AND p.state='delivered' AND u.outcome='delivered'", 1)
	x.waitAssignees(group, "ivan/devops")
	text = fmt.Sprintf("Page · critical\nStep 1 of the chain direct · On-call of devops Main · important\n"+
		"PaymentsAPIDown\n#%d http://localhost:8080/alert-groups/%s\nRoute %s", x.number(group), group, team)
	return group, text
}

func (x *directFixture) checkPrivateRecords(connection string, operations []string, private ...string) {
	x.t.Helper()
	for _, op := range operations {
		rows := x.waitRecords("private "+op, "connection="+connection+"&operation="+op, 1)
		for _, row := range rows {
			_, record := x.requestRecord(row["id"].(string))
			for _, id := range private {
				if strings.Contains(record, id) {
					x.t.Fatalf("%s exposed private data", op)
				}
			}
			if !strings.Contains(record, "[redacted]") {
				x.t.Fatalf("%s had no masked fields", op)
			}
		}
	}
}

func (x *directFixture) otherUser(group, messenger string) {
	x.t.Helper()
	eventually(x.t, "refusal on the direct message", func() bool {
		for _, r := range x.h.Replicas {
			for _, l := range logLines(r, messenger+"_press") {
				if l["group"] == group && l["outcome"] == "other_user" && strings.HasPrefix(fmt.Sprint(l["direct_message"]), "DM") {
					return true
				}
			}
		}
		return false
	})
	if x.alertGroup(group)["status"] != "firing" {
		x.t.Fatal("another User changed the Alert Group")
	}
}

func (x *directFixture) acknowledgedByIvan(group, messenger string) {
	x.t.Helper()
	x.adv(2)
	x.checkPageEdit(group, "edited")
	first := x.timeline(group, "&kind=status")[0]
	if first.Event != "acknowledged" || first.Actor.Transport != messenger || first.Actor.Name != "Ivan" {
		x.t.Fatalf("acknowledgement %+v", first)
	}
}

type directAttachment struct {
	Text, Fallback string
	Actions        []struct {
		ID, Name    string
		Integration struct {
			URL     string
			Context struct {
				Action, Secret string
				Key            string `json:"key_id"`
			}
		}
	}
}

func (x *directFixture) mattermostPage(group string) (fakemattermost.DM, directAttachment) {
	x.t.Helper()
	x.waitDirect(group, "d.state='sent' AND p.state='delivered' AND u.outcome='delivered'", 1)
	for _, m := range x.dms() {
		if m.UserID != "u-alice" || !strings.Contains(string(m.Props), group) {
			continue
		}
		var props struct{ Attachments []directAttachment }
		if err := json.Unmarshal(m.Props, &props); err != nil || len(props.Attachments) != 1 {
			x.t.Fatal("expected one private attachment")
		}
		x.waitDirect(group, "d.chat_id='"+m.ChannelID+"' AND d.message_id='"+m.PostID+"'", 1)
		return m, props.Attachments[0]
	}
	x.t.Fatal("missing Mattermost Page for " + group)
	return fakemattermost.DM{}, directAttachment{}
}

func TestDirectMessagesMattermost(t *testing.T) {
	x := newDirectFixture(t)
	x.mmConn = x.connection(200)
	x.linkMattermost(x.ivan.session, x.mmConn, "alice", "u-alice")
	olga := x.person("Olga", "olga", "responder")
	x.linkMattermost(olga.session, x.mmConn, "bob", "u-bob")
	x.directRule("mattermost")

	var created struct{ Destination struct{ ID string } }
	decode(t, x.create("channel", "@muster_alerts", 100), &created)
	x.routes.route("channel", []string{created.Destination.ID}, []string{x.id}, nil)
	g, want := x.firstDirectPage("channel")
	m, a := x.mattermostPage(g)
	if x.tgPost(g) == 0 || m.Message != "" || a.Text != want || a.Fallback != want || len(m.Edits) != 0 {
		t.Fatalf("private attachment: %q, want %q", a.Text, want)
	}
	var names []string
	for _, b := range a.Actions {
		if !strings.HasSuffix(b.Integration.URL, "/api/v1/callbacks/mattermost/"+x.mmConn) || !buttonid.LooksDirect(b.Integration.Context.Action) || b.Integration.Context.Secret == "" {
			t.Fatal("wrong callback or unsigned button")
		}
		names = append(names, b.Name)
	}
	if !slices.Equal(names, []string{"Acknowledge", "Snooze 1h", "Snooze 4h", "Snooze 24h"}) {
		t.Fatalf("actions: %v", names)
	}

	// Use the genuine action in a forged callback. Neither the signed
	// action nor knowledge of a post suffices without the callback secret.
	ack := a.Actions[0].Integration.Context
	forged := fmt.Sprintf(`{"user_id":"u-alice","post_id":%q,"channel_id":%q,"context":{"action":%q,"key_id":%q,"secret":"wrong"}}`,
		m.PostID, m.ChannelID, ack.Action, ack.Key)
	x.callback(http.MethodPost, x.mmConn, forged, "{}")
	const refused = "This message was not sent to you"
	if p := x.mm.press(m.PostID, "ack", "u-bob"); p.Status != http.StatusOK || string(p.Answer) != pressAnswer(refused) {
		t.Fatalf("Member answer %d %s", p.Status, p.Answer)
	}
	x.otherUser(g, "mattermost")
	x.fake(http.MethodPut, x.fmm+"/config", `{"bot_system_admin":true}`)
	if p := x.mm.press(m.PostID, "ack", "u-bob"); string(p.Answer) != "{}" {
		t.Fatalf("admin answer %s", p.Answer)
	}
	replies := x.ephemeral()
	if len(replies) == 0 {
		t.Fatal("missing private answer")
	}
	if r := replies[len(replies)-1]; r.UserID != "u-bob" || r.ChannelID != m.ChannelID || r.RootID != "" || r.Message != refused {
		t.Fatalf("private answer: %+v", r)
	}
	if p := x.mm.press(m.PostID, "ack", "u-alice"); string(p.Answer) != "{}" {
		t.Fatalf("acknowledgement %s", p.Answer)
	}
	x.acknowledgedByIvan(g, "mattermost")
	x.command(g, "resolve")
	x.adv(2)
	edited, body := x.mattermostPage(g)
	if edited.PostID != m.PostID || len(edited.Edits) != 1 || len(body.Actions) != 0 || !strings.HasPrefix(body.Text, "Page · critical\nAcknowledged by Ivan at ") || !strings.HasSuffix(body.Text, strings.TrimPrefix(want, "Page · critical")) {
		t.Fatalf("edited Page: %q", body.Text)
	}
	x.checkPrivateRecords(x.mmConn, []string{"getUser", "createDirectChannel", "createPost", "patchPost", "press", "createPostEphemeral"},
		"u-alice", "u-bob", m.ChannelID, ack.Action, ack.Secret)
	if n := len(x.requestLog("connection=" + x.mmConn + "&operation=getUser")); n != 1 {
		t.Fatalf("%d user reads for send and edit", n)
	}

	// Further Pages use the Route without any Destination.
	fire := func(cluster string) string { t.Helper(); x.adv(2); return x.fire(cluster, "APIDown", "direct", false) }
	before := len(x.dms())
	x.fake(http.MethodPut, x.fmm+"/config", `{"delete_at":{"u-alice":123}}`)
	x.refused(fire("deactivated"), "account_unavailable")
	x.fake(http.MethodPut, x.fmm+"/config", `{"delete_at":{}}`)
	x.fault(fakeserver.Fault{Path: "/api/v4/channels/direct", BodyContains: "u-alice", Status: 400, Body: `{"id":"api.channel.create_direct_channel.invalid_user.app_error"}`, Times: 1})
	x.refused(fire("invalid"), "account_unavailable")
	x.fault(fakeserver.Fault{Path: "/api/v4/channels/direct", BodyContains: "u-alice", Status: 403, Body: `{"id":"api.context.permissions.app_error"}`, Times: 1})
	x.refused(fire("forbidden"), "direct_messages_not_accepted")
	if len(x.dms()) != before {
		t.Fatal("posted to a refused account")
	}
	for i, path := range []string{"/api/v4/users/u-alice", "/api/v4/channels/direct", "/api/v4/posts"} {
		x.fault(fakeserver.Fault{Path: path, Status: 429, RetryAfterSeconds: 30, Times: 1})
		held := fire(fmt.Sprintf("held%d", i))
		x.waitDirect(held, "d.state='waiting' AND d.last_error_class='retry_after' AND d.attempts=0", 1)
		x.adv(10)
		x.waitDirect(held, "d.state='waiting' AND d.attempts=0", 1)
		x.adv(21)
		x.mattermostPage(held)
	}
	g = fire("deleted")
	m, _ = x.mattermostPage(g)
	x.fake(http.MethodDelete, x.fmm+"/posts/"+m.PostID, "")
	x.command(g, "acknowledge")
	x.adv(2)
	x.checkPageEdit(g, "failed")
	x.counts(5, 3)
}

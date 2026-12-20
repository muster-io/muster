// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"context"
	"net/http"
	"testing"

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/pkg/apiclient"
)

// TestDirectMessageRules exercises C-43.FR-1 to FR-4 and FR-23 through both editors' API operations.
// Each Account link comes from the person's own web session and the messenger's bot.
func TestDirectMessageRules(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	e := &linksEnv{timersEnv: &timersEnv{tgd: newTGD(t, h, r)}}
	e.mmConn = e.connection(50)
	ivan := e.person("Ivan", "ivan", "responder")
	ctx := t.Context()
	client := func(editor apiclient.RequestEditorFn) *apiclient.ClientWithResponses {
		t.Helper()
		cl, err := apiclient.NewClientWithResponses(r.App+"/api/v1", apiclient.WithRequestEditorFn(editor))
		if err != nil {
			t.Fatal(err)
		}
		return cl
	}
	mine := client(func(_ context.Context, req *http.Request) error {
		for name, value := range ivan.session.cookies {
			req.AddCookie(&http.Cookie{Name: name, Value: value}) //nolint:gosec // G124: a request cookie carries no attributes
		}
		req.Header.Set("X-CSRF-Token", ivan.session.csrf)
		return nil
	})
	admin := client(func(_ context.Context, req *http.Request) error {
		req.Header.Set("Authorization", "Bearer "+e.api.token)
		return nil
	})
	read := func() *apiclient.NotificationRules {
		t.Helper()
		res, err := mine.GetMyNotificationRulesWithResponse(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if res.JSON200 == nil || res.JSON200.Etag == nil {
			t.Fatalf("read rules: %s", res.Body)
		}
		return res.JSON200
	}
	type action = apiclient.NotificationRuleAction
	change := func(actions ...action) apiclient.NotificationRulesUpdate {
		return apiclient.NotificationRulesUpdate{State: "custom", Normal: &[]action{{Kind: "mention"}}, Important: &actions}
	}
	save := func(wantError string, actions ...action) *apiclient.NotificationRules {
		t.Helper()
		params := &apiclient.UpdateMyNotificationRulesParams{IfMatch: *read().Etag}
		res, err := mine.UpdateMyNotificationRulesWithResponse(ctx, params, change(actions...))
		if err != nil {
			t.Fatal(err)
		}
		if wantError != "" {
			if got := fieldError(t, answer{status: res.StatusCode(), body: res.Body}); got != wantError {
				t.Fatalf("update rules: %s, want %s", got, wantError)
			}
		} else if res.JSON200 == nil {
			t.Fatalf("update rules: %d %s", res.StatusCode(), res.Body)
		}
		return res.JSON200
	}
	direct := func(id string) action { return action{Kind: "direct_message", AccountLinkId: &id} }
	automatic := action{Kind: "direct_message"}
	save("account_link_required /important/0", automatic)
	token := e.startTelegram(ivan, e.conn)
	if got := e.private(devmode.TelegramConnectionBotToken, 7001, "ivan_t", "/start "+token); got != "Linked to Muster user Ivan (ivan)" {
		t.Fatalf("Telegram reply: %q", got)
	}
	links, err := mine.ListMyAccountLinksWithResponse(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if links.JSON200 == nil || len(links.JSON200.Items) != 1 {
		t.Fatalf("Account links: %s", links.Body)
	}
	tg := links.JSON200.Items[0]
	if d := tg.DirectMessages; d.State != "available" || !d.Reason.IsNull() || !d.Since.IsNull() {
		t.Fatalf("Telegram: %+v", d)
	}
	saved := save("", automatic, action{Kind: "wait", WaitSeconds: new(180)}, automatic)
	checkTelegram := func(rules *apiclient.NotificationRules) {
		t.Helper()
		if len(rules.Important) != 3 || rules.Important[1].Kind != "wait" {
			t.Fatalf("important: %+v", rules.Important)
		}
		for _, i := range []int{0, 2} {
			a := rules.Important[i]
			link, err := a.AccountLink.Get()
			if err != nil || a.Kind != "direct_message" || a.AccountLinkId == nil || *a.AccountLinkId != tg.Id ||
				link.Id != tg.Id || link.Messenger != "telegram" || link.Connection.Id != e.conn ||
				a.Available == nil || !*a.Available || !a.UnavailableReason.IsNull() {
				t.Fatalf("action %d: %+v", i, a)
			}
		}
	}
	checkTelegram(saved)

	req, code := e.codeFor(ivan, "alice", "u-alice")
	confirmation := e.confirm(ivan, req, code)
	var mmLink apiclient.AccountLink
	decode(t, confirmation, &mmLink)
	if confirmation.status != http.StatusCreated || mmLink.DirectMessages.State != "available" || mmLink.Messenger != "mattermost" {
		t.Fatalf("Mattermost confirmation: %s", confirmation.body)
	}
	checkTelegram(read())
	save("required /important/0/account_link_id", automatic)
	params := &apiclient.UpdateUserNotificationRulesParams{IfMatch: *read().Etag}
	both, err := admin.UpdateUserNotificationRulesWithResponse(ctx, ivan.id, params, change(direct(mmLink.Id), direct(tg.Id)))
	if err != nil {
		t.Fatal(err)
	}
	if both.JSON200 == nil || len(both.JSON200.Important) != 2 || *both.JSON200.Important[0].AccountLinkId != mmLink.Id ||
		*both.JSON200.Important[1].AccountLinkId != tg.Id {
		t.Fatalf("Admin update: %s", both.Body)
	}
	save("", both.JSON200.Important...)

	bridge := &bridgeLinksEnv{linksEnv: e, b: &brd{mm: e.mm, fb: h.Fakes.Bridge + "/_fake", conn: e.connectionNamed(devmode.BridgeConnectionName)}}
	start, err := mine.StartBridgeLinkWithResponse(ctx, apiclient.BridgeLinkRequest{ConnectionId: bridge.b.conn})
	if err != nil {
		t.Fatal(err)
	}
	if start.JSON201 == nil {
		t.Fatalf("start Bridge link: %d", start.StatusCode())
	}
	if got := bridge.sendToken(1, fakebridge.AliceID, start.JSON201.Token); got.Text != "Linked to Muster user Ivan (ivan)" {
		t.Fatalf("Bridge reply: %q", got.Text)
	}
	all, err := admin.ListUserAccountLinksWithResponse(ctx, ivan.id)
	if err != nil {
		t.Fatal(err)
	}
	if all.JSON200 == nil || len(all.JSON200.Items) != 3 {
		t.Fatalf("Admin list: %s", all.Body)
	}
	var bridgeID string
	for _, l := range all.JSON200.Items {
		if l.Messenger == "bridge" {
			bridgeID = l.Id
			if d := l.DirectMessages; d.State != "unsupported" || d.Reason.MustGet() != "bridge_no_direct_messages" || !d.Since.IsNull() {
				t.Errorf("Bridge: %+v", d)
			}
		}
	}
	if bridgeID == "" {
		t.Fatal("missing Bridge link")
	}
	save("account_link_required /important/0", direct(bridgeID))

	refused := putOrganization(e.api, func(m map[string]any) {
		m["notification_rules"].(map[string]any)["important"] = []action{{Kind: "mention"}, direct(tg.Id)}
	})
	if got := fieldError(t, refused); got != "direct_message_not_allowed /notification_rules/important/1" {
		t.Fatalf("Organization rule: %s", got)
	}
	off := putOrganization(e.api, func(m map[string]any) {
		if m["direct_messages"] != true {
			t.Fatal("direct messages disabled by default")
		}
		m["direct_messages"] = false
	})
	if off.status != http.StatusOK {
		t.Fatalf("disable: %s", off.body)
	}
	diff := e.audits("organization.updated")[0]["diff"].([]any)
	d := diff[0].(map[string]any)
	if len(diff) != 1 || d["pointer"] != "/direct_messages" || d["before"] != true || d["after"] != false {
		t.Errorf("audit: %v", diff)
	}
	omitted := putOrganization(e.api, func(m map[string]any) { delete(m, "direct_messages"); m["name"] = "Renamed" })
	var org apiclient.Organization
	decode(t, omitted, &org)
	if omitted.status != http.StatusOK || org.DirectMessages {
		t.Fatalf("omitted: %d, direct messages %t", omitted.status, org.DirectMessages)
	}
	links, err = mine.ListMyAccountLinksWithResponse(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if links.JSON200 == nil || len(links.JSON200.Items) != 3 {
		t.Fatalf("disabled links: %s", links.Body)
	}
	for _, l := range links.JSON200.Items {
		if d := l.DirectMessages; d.State != "unsupported" || d.Reason.MustGet() != "direct_messages_disabled" {
			t.Errorf("disabled %s: %+v", l.Messenger, d)
		}
	}
	for _, a := range save("", read().Important...).Important {
		if *a.Available || a.UnavailableReason.MustGet() != "direct_messages_disabled" {
			t.Errorf("disabled action: %+v", a)
		}
	}
	save("direct_messages_disabled /important/1", direct(tg.Id), direct(tg.Id))
	if a := putOrganization(e.api, func(m map[string]any) { m["direct_messages"] = true }); a.status != http.StatusOK {
		t.Fatalf("enable: %s", a.body)
	}
	if a := ivan.session.do(http.MethodDelete, "/api/v1/me/account-links/"+tg.Id, ""); a.status != http.StatusNoContent {
		t.Fatalf("unlink: %s", a.body)
	}
	kept := save("", read().Important...).Important
	if !*kept[0].Available || *kept[1].Available || !kept[1].AccountLink.IsNull() || *kept[1].AccountLinkId != tg.Id ||
		kept[1].UnavailableReason.MustGet() != "account_link_deleted" {
		t.Fatalf("unlinked: %+v", kept)
	}
	save("account_link_required /important/2", kept[0], kept[1], direct(tg.Id))
}

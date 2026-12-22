// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package mattermost_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
)

const directID = "DMK7M3QX9P2RTA"

func directFixture(t *testing.T, e *callbackEnv) (*mattermost.Adapter, delivery.DirectContent) {
	t.Helper()
	e.conns.conn.BotUserID = fakemattermost.BotUserID
	msg, err := messages.DirectMessage(messages.DirectInput{PublicID: directID, Language: "en", Link: groupPage, Title: "Payments", SnoozeDurations: []int64{3600}}, e.keys)
	if err != nil {
		t.Fatal(err)
	}
	return &mattermost.Adapter{Conns: e.conns, Keys: e.keys, IngestURL: "https://example.org"}, delivery.DirectContent{ConnectionPublicID: connectionPublicID, Account: fakemattermost.BobUserID, Message: msg}
}

func TestSendDirect(t *testing.T) {
	e := newCallback(t)
	a, m := directFixture(t, e)
	m.Message.Lines[2] = "[link](invalid) *text*"
	m.Message.Lines[3] = "#14 https://example.org/my_muster/alert-groups/AG"
	c := delivery.Call{Class: outbound.ClassDelivery}
	send := func() delivery.DirectOutcome { return a.SendDirect(t.Context(), c, m) }
	out := send()
	if out.Kind != delivery.OutcomeOK || len(e.fake.DMs()) != 1 {
		t.Fatal(out.Kind)
	}
	d := e.fake.DMs()[0]
	if d.UserID != m.Account || d.ChannelID != out.ChatID || d.PostID != out.MessageID || !strings.Contains(string(d.Props), mattermost.CallbackPath+connectionPublicID) || !strings.Contains(string(d.Props), "snooze0") || !strings.Contains(string(d.Props), "secret") {
		t.Fatal("wrong direct message")
	}
	if !strings.Contains(string(d.Props), `\\[link\\](invalid) \\*text\\*`) || !strings.Contains(string(d.Props), m.Message.Lines[3]) {
		t.Fatal("did not escape the title or changed the link")
	}
	m.ChatID, m.MessageID = out.ChatID, out.MessageID
	m.Message.Lines = []string{"Acknowledged"}
	if got := a.EditDirect(t.Context(), c, m); got.Kind != delivery.OutcomeOK {
		t.Fatal(got.Kind)
	}
	if d := e.fake.DMs()[0]; len(d.Edits) != 1 || strings.Contains(string(d.Props), "actions") || !strings.Contains(string(d.Props), "Acknowledged") {
		t.Fatal("wrong direct edit")
	}
	calls := e.fake.Requests()
	if len(calls) != 4 || calls[0].Path != "/api/v4/users/u-bob" || calls[1].Path != "/api/v4/channels/direct" || calls[2].Path != "/api/v4/posts" || calls[3].Path != "/api/v4/posts/"+m.MessageID+"/patch" {
		t.Fatal("wrong call order")
	}
	for _, r := range calls {
		fault(t, e.fake, fakeserver.Fault{Path: r.Path, Status: 429, RetryAfterSeconds: 5, Times: 1})
		if r.Method == http.MethodPut {
			out = a.EditDirect(t.Context(), c, m)
		} else {
			out = send()
		}
		if out.Kind != delivery.OutcomeRetryAfter || out.Scope != delivery.ScopeConnection || out.RetryAfter != 5*time.Second || out.Error != "" {
			t.Fatal("wrong hold for " + r.Path)
		}
	}
	for _, tc := range []struct {
		path         string
		status       int
		body, reason string
		kind         delivery.OutcomeKind
	}{
		{"users/u-bob", 200, `{"id":"u-bob","delete_at":1}`, groups.PageAccountUnavailable, delivery.OutcomeFatal},
		{"users/u-bob", 404, "", groups.PageAccountUnavailable, delivery.OutcomeFatal},
		{"users/u-bob", 200, `{"id":"other"}`, "", delivery.OutcomeUnknown},
		{"channels/direct", 400, `{"id":"api.channel.create_direct_channel.invalid_user.app_error"}`, groups.PageAccountUnavailable, delivery.OutcomeFatal},
		{"channels/direct", 403, `{"id":"api.context.permissions.app_error"}`, groups.PageDirectMessagesNotAccepted, delivery.OutcomeFatal},
		{"channels/direct", 201, `{"id":"public","type":"O"}`, "", delivery.OutcomeUnknown},
		{"posts", 401, `{"message":"u-bob"}`, groups.PageDirectRefused, delivery.OutcomeFatal},
		{"posts", 503, "", "", delivery.OutcomeTransient},
		{"posts", 201, `{"id":"elsewhere"}`, "", delivery.OutcomeUnknown},
	} {
		fault(t, e.fake, fakeserver.Fault{Path: "/api/v4/" + tc.path, Status: tc.status, Body: tc.body, Times: 1})
		if got := send(); got.Kind != tc.kind || got.Reason != tc.reason || got.Error != "" || len(e.fake.DMs()) != 1 {
			t.Errorf("%s %d got %s %s", tc.path, tc.status, got.Kind, got.Reason)
		}
	}
	e.conns.conn.BotUserID = ""
	if got := send(); got.Kind != delivery.OutcomeOK {
		t.Fatal("unchecked bot")
	}
	m.ConnectionPublicID = "gone"
	if send().Kind != delivery.OutcomeTransient || a.EditDirect(t.Context(), c, m).Kind != delivery.OutcomeTransient {
		t.Fatal("missing connection")
	}
}

func TestDirectMessageLimit(t *testing.T) {
	e := newCallback(t)
	a, m := directFixture(t, e)
	c := delivery.Call{Class: outbound.ClassDelivery}
	in := messages.DirectInput{PublicID: directID, Language: "en", Link: "https://example.org/alert-groups/AG",
		Number: 7, Chain: strings.Repeat("*", 200), Title: strings.Repeat("_", 200), Route: "devops", Team: strings.Repeat("@", 4096)}
	msg, err := messages.DirectMessage(in, e.keys)
	if err != nil {
		t.Fatal(err)
	}
	m.Message = msg
	out := a.SendDirect(t.Context(), c, m)
	if out.Kind != delivery.OutcomeOK || len(e.fake.DMs()) != 1 {
		t.Fatal("long message was not delivered")
	}
	body := string(e.fake.DMs()[0].Props)
	if !strings.Contains(body, "#7 "+in.Link) || !strings.Contains(body, "Route devops") {
		t.Fatal("private Page lost its link or Route")
	}
	m.ChatID, m.MessageID = out.ChatID, out.MessageID
	in.Link = "https://example.org/" + strings.Repeat("x", mattermost.LengthLimit)
	m.Message = messages.EditedDirectMessage(in, messages.DirectEdit{Status: "resolved", TimeZone: "UTC"})
	if a.EditDirect(t.Context(), c, m).Kind != delivery.OutcomeUnknown || a.SendDirect(t.Context(), c, m).Kind != delivery.OutcomeUnknown || len(e.fake.DMs()) != 1 || len(e.fake.DMs()[0].Edits) != 0 {
		t.Fatal("sent a blank attachment or a partial link")
	}
}

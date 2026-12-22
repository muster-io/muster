// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/fakes/fakeproxy"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/templates"
)

// destPublicID is the public_id of the Destination of the tests.
const destPublicID = "DS0123456789AB"

// The answers of the stand-in bridge by default.
const (
	postedAnswer  = `{"message_id":"m1","url":"https://chat.example.org/m/m1","truncated":false,"replayed":false}`
	editedAnswer  = `{"truncated":false}`
	repliedAnswer = `{"message_id":"r1","thread_ref":"t-m1","truncated":false,"replayed":false}`
	checkedAnswer = `{"channel_id":"ch-alerts","name":"alerts"}`
)

// opOf is the protocol operation of a request to the stand-in bridge.
func opOf(method, path string) string {
	p := path[strings.Index(path, "/v1/")+len("/v1/"):]
	switch {
	case p == "info":
		return "info"
	case p == "messages":
		return "post"
	case strings.HasSuffix(p, "/thread-replies"):
		return "reply"
	case strings.HasPrefix(p, "channels/"):
		return "check"
	case p == "notifications":
		return "notify"
	case method == http.MethodPatch:
		return "edit"
	}
	return "other"
}

// messageBridge is a stand-in bridge that answers info, postMessage, editMessage, replyInThread and checkChannel,
// each as set.
type messageBridge struct {
	*standIn
	mu      sync.Mutex
	answers map[string]http.HandlerFunc
}

func startMessageBridge(t *testing.T, info []byte) *messageBridge {
	t.Helper()
	mb := &messageBridge{answers: map[string]http.HandlerFunc{
		"info":  answerJSON(http.StatusOK, "application/json", string(info)),
		"post":  answerJSON(http.StatusCreated, "application/json", postedAnswer),
		"edit":  answerJSON(http.StatusOK, "application/json", editedAnswer),
		"reply": answerJSON(http.StatusCreated, "application/json", repliedAnswer),
		"check": answerJSON(http.StatusOK, "application/json", checkedAnswer),
	}}
	mb.standIn = startStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		mb.mu.Lock()
		answer, ok := mb.answers[opOf(r.Method, r.URL.Path)]
		mb.mu.Unlock()
		if !ok {
			answer = answerJSON(http.StatusNotFound, "text/plain", "no such path")
		}
		answer(w, r)
	})
	return mb
}

// answer sets the answer of the operation op.
func (mb *messageBridge) answer(op string, h http.HandlerFunc) {
	mb.mu.Lock()
	mb.answers[op] = h
	mb.mu.Unlock()
}

// requests are the requests of the operation op.
func (mb *messageBridge) requests(op string) []seen {
	var out []seen
	for _, s := range mb.seen() {
		if opOf(s.Method, s.Path) == op {
			out = append(out, s)
		}
	}
	return out
}

// targets are the Targets of the tests: Destinations by id, and the info of their Connections through an InfoCache,
// or info and failed reads as set.
type targets struct {
	mu     sync.Mutex
	byID   map[int64]Target
	err    error
	cache  *InfoCache
	fixed  *Info
	failed *Result
}

func (ts *targets) BridgeTarget(_ context.Context, id int64) (Target, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.err != nil {
		return Target{}, ts.err
	}
	t, ok := ts.byID[id]
	if !ok {
		return Target{}, ErrNoTarget
	}
	return t, nil
}

func (ts *targets) BridgeConnection(_ context.Context, id int64) (Conn, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.err != nil {
		return Conn{}, ts.err
	}
	for _, t := range ts.byID {
		if t.Conn.ID == id {
			return t.Conn, nil
		}
	}
	return Conn{}, ErrNoTarget
}

func (ts *targets) BridgeInfo(ctx context.Context, conn Conn, class outbound.Class) (Info, Result) {
	ts.mu.Lock()
	fixed, failed := ts.fixed, ts.failed
	ts.mu.Unlock()
	switch {
	case failed != nil:
		return Info{}, *failed
	case fixed != nil:
		return *fixed, Result{}
	}
	return ts.cache.Info(ctx, conn, class)
}

// adapterEnv is a Bridge delivery whose Destination 1 posts to ch-alerts through the stand-in bridge.
type adapterEnv struct {
	bridge  *messageBridge
	client  *Client
	targets *targets
	adapter *Adapter
	clock   *clock.Manual
	store   *memStore
	log     *bytes.Buffer
}

func newAdapterEnv(t *testing.T, mutate ...func(map[string]any)) *adapterEnv {
	t.Helper()
	e := &adapterEnv{clock: clock.NewManual(time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)), store: &memStore{},
		log: &bytes.Buffer{}}
	e.bridge = startMessageBridge(t, validInfo(t, func(m map[string]any) {
		for _, f := range mutate {
			f(m)
		}
	}))
	e.client = newClient(t, network(t, e.log), Settings{BaseURL: e.bridge.srv.URL, Token: testToken})
	e.targets = &targets{byID: map[int64]Target{1: {Conn: Conn{ID: 1, PublicID: "CB0123456789AB", Version: 1,
		Client: e.client}, ChannelID: "ch-alerts"}},
		cache: NewInfoCache(e.store, e.clock, 0, logging.New(e.log, logging.LevelInfo))}
	e.adapter = &Adapter{Targets: e.targets, Log: logging.New(e.log, logging.LevelInfo)}
	return e
}

// call is a call of the delivery worker for Destination 1.
func call(loud groups.Loudness, key string) delivery.Call {
	conn := int64(1)
	return delivery.Call{Class: outbound.ClassDelivery, Loudness: loud, Key: key, Destination: delivery.Destination{
		ID: 1, PublicID: destPublicID, Name: "alerts", Type: delivery.TypeBridge, Connection: &conn}}
}

// decode reads the JSON body of a request.
func decode(t *testing.T, s seen) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s.Body), &m); err != nil {
		t.Fatalf("%s %s: %v", s.Method, s.Path, err)
	}
	return m
}

// buttonsSent are the buttons of a decoded envelope as label:style.
func buttonsSent(t *testing.T, env map[string]any) []string {
	t.Helper()
	var out []string
	for _, b := range env["buttons"].([]any) {
		b := b.(map[string]any)
		if d := b["data"].(string); len(d) > 64 || d == "" {
			t.Errorf("data %q", d)
		}
		out = append(out, b["label"].(string)+":"+b["style"].(string))
	}
	return out
}

// TestPublishEnvelope covers C-22.FR-4, FR-5, FR-6 and AC-4: a new Alert Group is one postMessage of the kind root
// with its key, the status, colour and emoji, the title and link, the CommonMark body after the Mentions of a Loud
// call, notify true and the buttons with their style hints and signed data; its outcome names the message, its link
// and its Thread. A Quiet Storm summary is of the kind storm_summary, without Mentions.
func TestPublishEnvelope(t *testing.T) {
	e := newAdapterEnv(t)
	c := call(groups.Loud, "pub-"+destPublicID+"-17-1")
	c.Targets = []mentions.Target{{Kind: mentions.TargetUser, User: &mentions.User{Name: "Alice Smith"}}}
	m := rootMessage(t, messages.ColourFiring)
	e.bridge.answer("post", answerJSON(http.StatusCreated, "application/json",
		`{"message_id":"m1","url":"https://chat.example.org/m/m1","thread_ref":"t-0","truncated":true,"replayed":false}`))
	o := e.adapter.Publish(t.Context(), c, m)
	if o.Kind != delivery.OutcomeOK || o.MessageID != "m1" || o.MessageURL != "https://chat.example.org/m/m1" ||
		o.ThreadRef != "t-0" || o.Replayed || o.Unanswered || o.Status != http.StatusCreated {
		t.Fatalf("outcome %+v", o)
	}
	posts := e.bridge.requests("post")
	if len(posts) != 1 || posts[0].Method != http.MethodPost || posts[0].Path != "/v1/messages" ||
		posts[0].Header.Get("Idempotency-Key") != "pub-"+destPublicID+"-17-1" ||
		posts[0].Header.Get("Authorization") != "Bearer "+testToken {
		t.Fatalf("requests %+v", posts)
	}
	env := decode(t, posts[0])
	link, _ := env["link"].(map[string]any)
	if env["kind"] != "root" || env["channel_id"] != "ch-alerts" || env["status"] != "firing" ||
		env["color"] != "#d32f2f" || env["emoji"] != "🔴" || env["title"] != "#42 DiskFull" || env["notify"] != true ||
		link["url"] != groupPage || link["label"] != "Open in Muster" || fmt.Sprint(env["mentions"]) != "[]" {
		t.Fatalf("envelope %v", env)
	}
	if got := fmt.Sprint(buttonsSent(t, env)); got != "[Ack:primary Resolve:success Snooze 1 h:neutral "+
		"Snooze 4 h:neutral Snooze 24 h:neutral Until tomorrow 09:00:neutral Until Monday 09:00:neutral]" {
		t.Fatalf("buttons %s", got)
	}
	body := env["body"].(string)
	if !strings.HasPrefix(body, "Alice Smith\n\nprod · started") || !strings.Contains(body, "> **alertname** DiskFull") ||
		!strings.Contains(body, "- ~~pod: i2~~") || !strings.Contains(body, "[Open in Muster]("+groupPage+")") ||
		strings.Contains(body, "#42") || strings.Contains(body, "[Ack]") {
		t.Fatalf("body %q", body)
	}
	storm := e.adapter.Publish(t.Context(), call(groups.Quiet, "pub-"+destPublicID+"-18-1"), stormMessage())
	env = decode(t, e.bridge.requests("post")[1])
	if storm.Kind != delivery.OutcomeOK || env["kind"] != "storm_summary" || env["status"] != "storm" ||
		env["notify"] != false || env["body"] != "[Open in Muster]("+routePage+")" {
		t.Fatalf("storm summary %+v %v", storm, env)
	}
}

// TestUpdateEnvelope covers C-22.FR-6 and AC-4: Acknowledge is one editMessage of the message with the whole envelope
// of the acknowledged state — its buttons, no Mentions, no notify — without an idempotency key.
func TestUpdateEnvelope(t *testing.T) {
	e := newAdapterEnv(t)
	o := e.adapter.Update(t.Context(), call(groups.Quiet, ""), "m/1", rootMessage(t, messages.ColourAcknowledged))
	if o.Kind != delivery.OutcomeOK || o.MessageID != "m/1" || o.Status != http.StatusOK {
		t.Fatalf("outcome %+v", o)
	}
	edits := e.bridge.requests("edit")
	if len(edits) != 1 || edits[0].RawPath != "/v1/messages/m%2F1" || edits[0].Header.Get("Idempotency-Key") != "" {
		t.Fatalf("requests %+v", edits)
	}
	env := decode(t, edits[0])
	for _, absent := range []string{"mentions", "notify", "kind", "channel_id"} {
		if _, ok := env[absent]; ok {
			t.Errorf("an edit has %s", absent)
		}
	}
	if env["status"] != "acknowledged" || env["color"] != "#f57c00" || env["emoji"] != "🟠" ||
		env["title"] != "#42 DiskFull" || !strings.HasSuffix(env["body"].(string), "Acknowledged by Bob Smith") {
		t.Fatalf("envelope %v", env)
	}
	if got := fmt.Sprint(buttonsSent(t, env)); got != "[Unack:neutral Resolve:success Snooze 1 h:neutral "+
		"Snooze 4 h:neutral Snooze 24 h:neutral Until tomorrow 09:00:neutral Until Monday 09:00:neutral]" {
		t.Fatalf("buttons %s", got)
	}
	e.bridge.answer("edit", answerJSON(http.StatusOK, "application/json", `{"truncated":true}`))
	if o := e.adapter.Update(t.Context(), call(groups.Quiet, ""), "m1", rootMessage(t, messages.ColourResolved)); o.Kind !=
		delivery.OutcomeOK {
		t.Fatalf("a truncated edit = %+v", o)
	}
	if env := decode(t, e.bridge.requests("edit")[1]); fmt.Sprint(env["buttons"]) != "[]" {
		t.Fatalf("a resolved message has buttons: %v", env["buttons"])
	}
}

// TestFooterMarker covers C-12.FR-12 and C-22.FR-16: in a new Root message for a bridge with `native_mentions`, Loud
// or Quiet, the footer names a user linked through the Connection by a marker whose entry is in `mentions` — the entry
// of the Mentions line when they are mentioned too — while an edit, which carries no Mentions, a bridge without
// `native_mentions` and a user without a link there name them by the link's display name, or the Muster display name.
func TestFooterMarker(t *testing.T) {
	token := templates.MentionToken(templates.Token{Name: messages.FooterUserToken})
	bob := mentions.User{Name: "Bob Smith", ExternalID: "u-bob", DisplayName: "Bob [B]"}
	acked := func(space string, u mentions.User) messages.Message {
		m := rootMessage(t, messages.ColourAcknowledged)
		m.Footers[space] = "Acknowledged by " + token
		m.FooterUsers = map[string]messages.FooterUser{space: {Name: u.Name, Username: u.Username,
			ExternalID: u.ExternalID, DisplayName: u.DisplayName}}
		return m
	}
	marker := `[@Bob \[B\]](muster-mention:m%d)`
	e := newAdapterEnv(t)
	loud := call(groups.Loud, "pub-"+destPublicID+"-1-1")
	loud.Targets = []mentions.Target{{Kind: mentions.TargetUser, User: &mentions.User{Name: "Alice", ExternalID: "u-al",
		DisplayName: "Alice"}}, {Kind: mentions.TargetUser, User: &bob}}
	cases := []struct {
		c        delivery.Call
		m        messages.Message
		footer   string
		mentions string
	}{
		{loud, acked("bridge:1", bob), "Acknowledged by " + fmt.Sprintf(marker, 2),
			"[map[display_name:Alice external_id:u-al ref:m1] map[display_name:Bob [B] external_id:u-bob ref:m2]]"},
		{call(groups.Quiet, "pub-"+destPublicID+"-2-1"), acked("bridge:1", bob),
			"Acknowledged by " + fmt.Sprintf(marker, 1), "[map[display_name:Bob [B] external_id:u-bob ref:m1]]"},
		{call(groups.Quiet, "pub-"+destPublicID+"-3-1"), acked("bridge:1", mentions.User{Name: "Bob Smith"}),
			"Acknowledged by Bob Smith", "[]"},
		{call(groups.Quiet, "pub-"+destPublicID+"-4-1"), acked("bridge:9", bob), "Acknowledged by Bob Smith", "[]"},
	}
	for i, tc := range cases {
		if o := e.adapter.Publish(t.Context(), tc.c, tc.m); o.Kind != delivery.OutcomeOK {
			t.Fatalf("publish %d = %+v", i, o)
		}
		env := decode(t, e.bridge.requests("post")[i])
		if body := env["body"].(string); !strings.HasSuffix(body, "\n\n"+tc.footer) ||
			fmt.Sprint(env["mentions"]) != tc.mentions {
			t.Errorf("post %d: body %q, mentions %v", i, body, env["mentions"])
		}
	}
	if o := e.adapter.Update(t.Context(), call(groups.Quiet, ""), "m1", acked("bridge:1", bob)); o.Kind !=
		delivery.OutcomeOK {
		t.Fatalf("update = %+v", o)
	}
	if env := decode(t, e.bridge.requests("edit")[0]); !strings.HasSuffix(env["body"].(string),
		`Acknowledged by Bob \[B\]`) || env["mentions"] != nil {
		t.Errorf("edit %v", env)
	}
	plain := newAdapterEnv(t, func(m map[string]any) { at(m, "capabilities")["native_mentions"] = false })
	if o := plain.adapter.Publish(t.Context(), call(groups.Quiet, "pub-"+destPublicID+"-5-1"),
		acked("bridge:1", bob)); o.Kind != delivery.OutcomeOK {
		t.Fatalf("publish without native_mentions = %+v", o)
	}
	if env := decode(t, plain.bridge.requests("post")[0]); !strings.HasSuffix(env["body"].(string),
		`Acknowledged by Bob \[B\]`) || fmt.Sprint(env["mentions"]) != "[]" {
		t.Errorf("without native_mentions %v", env)
	}
	// A body too short for its links and footer loses the footer's marker, and then its entry; the Mentions line of a
	// Loud call keeps its own.
	tiny := newAdapterEnv(t, set("limits", "max_body_length", MinBodyLength))
	crowded := acked("bridge:1", bob)
	for i := range 12 {
		crowded.Links = append(crowded.Links, messages.Link{Text: fmt.Sprintf("Dashboard %02d", i),
			URL: "https://grafana.example.org/d/" + strings.Repeat("x", 40)})
	}
	for n, c := range []delivery.Call{call(groups.Quiet, "pub-"+destPublicID+"-6-1"), loud} {
		if o := tiny.adapter.Publish(t.Context(), c, crowded); o.Kind != delivery.OutcomeOK {
			t.Fatalf("publish %d to a tiny body = %+v", n, o)
		}
		env := decode(t, tiny.bridge.requests("post")[n])
		body := env["body"].(string)
		want := "[]"
		if n == 1 {
			want = "[map[display_name:Alice external_id:u-al ref:m1] " +
				"map[display_name:Bob [B] external_id:u-bob ref:m2]]"
		}
		if utf8.RuneCountInString(body) > MinBodyLength || strings.Contains(body, "Acknowledged by") ||
			fmt.Sprint(env["mentions"]) != want {
			t.Errorf("tiny body %d: mentions %v, body %q", n, env["mentions"], body)
		}
	}
}

// TestTemplateEveryoneTokens covers C-12.FR-8 and C-22.FR-16 (#586): a template's `{{ mention "here" }}` and its
// siblings stay text that notifies nobody in the body and, in a Loud Root message or Thread reply through a bridge
// that declares the symbolic name, add an entry of the kind everyone to the Mention line after the targets, each once,
// as Slack and Mattermost add them to theirs; a token the bridge does not declare, a Quiet message and an edit add
// none. The tokens of a body, of a line template's Alert lines and of the Alerts line count alike.
func TestTemplateEveryoneTokens(t *testing.T) {
	token := func(name string) string { return templates.MentionToken(templates.Token{Name: name}) }
	m := rootMessage(t, messages.ColourFiring)
	m.Body = &messages.Body{Text: "Paging " + token(templates.MentionHere), Markup: messages.MarkupCommonMark}
	m.Alerts.Lines = []messages.AlertLine{{Text: "**i1** " + token(templates.MentionChannel) + " " +
		token(templates.MentionHere) + " " + token(templates.MentionAll), Markup: messages.MarkupCommonMark}}
	everyone := func(ref, name string) string {
		return "map[display_name:" + name + " external_id:" + name + " kind:everyone ref:" + ref + "]"
	}
	text := func(name string) string { return "@" + zeroWidthSpace + name }
	alice := mentions.Target{Kind: mentions.TargetUser, User: &mentions.User{Name: "Alice", ExternalID: "u-al",
		DisplayName: "Alice"}}

	declared := newAdapterEnv(t, declaring("here", "all"))
	loud := call(groups.Loud, "pub-"+destPublicID+"-1-1")
	loud.Targets = []mentions.Target{alice}
	if o := declared.adapter.Publish(t.Context(), loud, m); o.Kind != delivery.OutcomeOK {
		t.Fatalf("publish = %+v", o)
	}
	env := decode(t, declared.bridge.requests("post")[0])
	body := env["body"].(string)
	if !strings.HasPrefix(body,
		"[@Alice](muster-mention:m1) [@here](muster-mention:m2) [@all](muster-mention:m3)\n\n") ||
		!strings.Contains(body, "Paging "+text("here")) ||
		!strings.Contains(body, "- **i1** "+text("channel")+" "+text("here")+" "+text("all")) ||
		fmt.Sprint(env["mentions"]) != "[map[display_name:Alice external_id:u-al ref:m1] "+everyone("m2", "here")+
			" "+everyone("m3", "all")+"]" {
		t.Fatalf("declared: body %q, mentions %v", body, env["mentions"])
	}

	// The Alerts line of a line template: its token becomes an entry too, and its text never a bare `@all`.
	line := rootMessage(t, messages.ColourFiring)
	line.Alerts = nil
	line.AlertsLine = &messages.AlertsLine{Label: "pod", Values: []messages.AlertValue{{Value: "i1"}},
		Lines: []messages.AlertLine{{Text: "i1 " + token(templates.MentionAll), Markup: messages.MarkupCommonMark}},
		Total: 1}
	if o := declared.adapter.Publish(t.Context(), call(groups.Loud, "pub-"+destPublicID+"-2-1"), line); o.Kind !=
		delivery.OutcomeOK {
		t.Fatalf("publish of an alerts line = %+v", o)
	}
	env = decode(t, declared.bridge.requests("post")[1])
	body = env["body"].(string)
	if !strings.HasPrefix(body, "[@all](muster-mention:m1)\n\n") || !strings.Contains(body, "i1 "+text("all")) ||
		fmt.Sprint(env["mentions"]) != "["+everyone("m1", "all")+"]" {
		t.Fatalf("alerts line: body %q, mentions %v", body, env["mentions"])
	}

	// A Loud Thread reply with template output, an ack timeout notice, mentions as Slack's reply does.
	notice := replyMessage()
	notice.Body = &messages.Body{Text: "Nobody acknowledged " + token(templates.MentionHere),
		Markup: messages.MarkupCommonMark}
	if o := declared.adapter.Reply(t.Context(), call(groups.Loud, "reply-"+destPublicID+"-3"),
		delivery.Root{MessageID: "m1"}, notice); o.Kind != delivery.OutcomeOK {
		t.Fatalf("reply = %+v", o)
	}
	env = decode(t, declared.bridge.requests("reply")[0])
	if body := env["body"].(string); !strings.HasPrefix(body, "[@here](muster-mention:m1)\n\n") ||
		fmt.Sprint(env["mentions"]) != "["+everyone("m1", "here")+"]" {
		t.Fatalf("reply: body %q, mentions %v", body, env["mentions"])
	}

	// Quiet, and an edit: the tokens stay text and nobody is mentioned.
	if o := declared.adapter.Publish(t.Context(), call(groups.Quiet, "pub-"+destPublicID+"-4-1"), m); o.Kind !=
		delivery.OutcomeOK {
		t.Fatalf("quiet publish = %+v", o)
	}
	env = decode(t, declared.bridge.requests("post")[2])
	if body := env["body"].(string); strings.Contains(body, "muster-mention:") ||
		!strings.Contains(body, "Paging "+text("here")) || fmt.Sprint(env["mentions"]) != "[]" {
		t.Fatalf("quiet: body %q, mentions %v", body, env["mentions"])
	}
	if o := declared.adapter.Update(t.Context(), call(groups.Quiet, ""), "m1", m); o.Kind != delivery.OutcomeOK {
		t.Fatalf("update = %+v", o)
	}
	env = decode(t, declared.bridge.requests("edit")[0])
	if body := env["body"].(string); strings.Contains(body, "muster-mention:") || env["mentions"] != nil {
		t.Fatalf("edit: body %q, mentions %v", body, env["mentions"])
	}

	// A bridge that declares no mention of everyone keeps the tokens as text and sends the people alone.
	undeclared := newAdapterEnv(t)
	if o := undeclared.adapter.Publish(t.Context(), loud, m); o.Kind != delivery.OutcomeOK {
		t.Fatalf("publish undeclared = %+v", o)
	}
	env = decode(t, undeclared.bridge.requests("post")[0])
	body = env["body"].(string)
	if !strings.HasPrefix(body, "[@Alice](muster-mention:m1)\n\n") || !strings.Contains(body, "Paging "+text("here")) ||
		fmt.Sprint(env["mentions"]) != "[map[display_name:Alice external_id:u-al ref:m1]]" {
		t.Fatalf("undeclared: body %q, mentions %v", body, env["mentions"])
	}
}

// TestTemplateGroupTokens covers C-12.FR-8 and C-22.FR-16 (#631): a template's `{{ mention "group" "name" }}` stays
// text that notifies nobody in the body and, in a Loud message through a bridge that declares group mentions, adds an
// entry of the kind group with the group's name to the Mention line after the targets, once beside the Destination's
// own group entry for it, within half of the body limit, as Mattermost mentions the group on a Loud Publish; a bridge
// without group mentions, a Quiet message and an edit add none.
func TestTemplateGroupTokens(t *testing.T) {
	group := func(name string) string {
		return templates.MentionToken(templates.Token{Name: templates.MentionGroup, Group: name})
	}
	m := rootMessage(t, messages.ColourFiring)
	m.Body = &messages.Body{Text: "Paging " + group("payments_team"), Markup: messages.MarkupCommonMark}
	text := "Paging @" + zeroWidthSpace + "payments\\_team"
	entry := func(ref, name string) string {
		return "map[display_name:" + name + " external_id:" + name + " kind:group ref:" + ref + "]"
	}

	declared := newAdapterEnv(t, declaring("here"))
	if o := declared.adapter.Publish(t.Context(), call(groups.Loud, "pub-"+destPublicID+"-1-1"), m); o.Kind !=
		delivery.OutcomeOK {
		t.Fatalf("publish = %+v", o)
	}
	env := decode(t, declared.bridge.requests("post")[0])
	body := env["body"].(string)
	if !strings.HasPrefix(body, "[@payments\\_team](muster-mention:m1)\n\n") || !strings.Contains(body, text) ||
		fmt.Sprint(env["mentions"]) != "["+entry("m1", "payments_team")+"]" {
		t.Fatalf("declared: body %q, mentions %v", body, env["mentions"])
	}

	// The Destination's own group entry db-oncall, and the tokens payments_team in the body and db-oncall and
	// payments_team in an Alert line: each group once, the call's targets first, then the tokens in their order.
	own := call(groups.Loud, "pub-"+destPublicID+"-2-1")
	own.Targets = []mentions.Target{{Kind: mentions.TargetGroup, Group: "db-oncall"}}
	both := rootMessage(t, messages.ColourFiring)
	both.Body = m.Body
	both.Alerts.Lines = []messages.AlertLine{{Text: "**i1** " + group("db-oncall") + " " + group("payments_team"),
		Markup: messages.MarkupCommonMark}}
	if o := declared.adapter.Publish(t.Context(), own, both); o.Kind != delivery.OutcomeOK {
		t.Fatalf("publish with an own entry = %+v", o)
	}
	env = decode(t, declared.bridge.requests("post")[1])
	body = env["body"].(string)
	if !strings.HasPrefix(body,
		"[@db-oncall](muster-mention:m1) [@payments\\_team](muster-mention:m2)\n\n") || !strings.Contains(body, text) ||
		fmt.Sprint(env["mentions"]) != "["+entry("m1", "db-oncall")+" "+entry("m2", "payments_team")+"]" {
		t.Fatalf("own entry: body %q, mentions %v", body, env["mentions"])
	}

	// A Loud Thread reply whose Alerts line of a line template has a group token mentions the group.
	reply := replyMessage()
	reply.AlertsLine = &messages.AlertsLine{Label: "pod", Values: []messages.AlertValue{{Value: "i1"}},
		Lines: []messages.AlertLine{{Text: "i1 " + group("payments_team"), Markup: messages.MarkupCommonMark}},
		Total: 1}
	if o := declared.adapter.Reply(t.Context(), call(groups.Loud, "reply-"+destPublicID+"-6"),
		delivery.Root{MessageID: "m1"}, reply); o.Kind != delivery.OutcomeOK {
		t.Fatalf("reply = %+v", o)
	}
	env = decode(t, declared.bridge.requests("reply")[0])
	if body := env["body"].(string); !strings.HasPrefix(body, "[@payments\\_team](muster-mention:m1)\n\n") ||
		fmt.Sprint(env["mentions"]) != "["+entry("m1", "payments_team")+"]" {
		t.Fatalf("reply: body %q, mentions %v", body, env["mentions"])
	}

	// The groups that do not fit half of max_body_length are left out whole; the body is shortened as ever.
	tiny := newAdapterEnv(t, set("limits", "max_body_length", 500), declaring("here"))
	long := rootMessage(t, messages.ColourFiring)
	var tokens []string
	for n := range 4 {
		tokens = append(tokens, group(fmt.Sprintf("g%d%s", n, strings.Repeat("x", 59))))
	}
	long.Body = &messages.Body{Text: strings.Join(tokens, " "), Markup: messages.MarkupCommonMark}
	if o := tiny.adapter.Publish(t.Context(), call(groups.Loud, "pub-"+destPublicID+"-3-1"), long); o.Kind !=
		delivery.OutcomeOK {
		t.Fatalf("publish of long groups = %+v", o)
	}
	env = decode(t, tiny.bridge.requests("post")[0])
	body = env["body"].(string)
	line, _, _ := strings.Cut(body, "\n\n")
	list, _ := env["mentions"].([]any)
	if utf8.RuneCountInString(line) > 250 || len(list) != 2 || strings.Count(line, "muster-mention:") != 2 ||
		utf8.RuneCountInString(body) > 500 || strings.Contains(body, "@g2") || strings.Contains(body, "@g3") {
		t.Fatalf("long groups: %d entries, body %q", len(list), body)
	}

	// Quiet, and an edit: the token stays text and nobody is mentioned.
	if o := declared.adapter.Publish(t.Context(), call(groups.Quiet, "pub-"+destPublicID+"-4-1"), m); o.Kind !=
		delivery.OutcomeOK {
		t.Fatalf("quiet publish = %+v", o)
	}
	env = decode(t, declared.bridge.requests("post")[2])
	if body := env["body"].(string); strings.Contains(body, "muster-mention:") || !strings.Contains(body, text) ||
		fmt.Sprint(env["mentions"]) != "[]" {
		t.Fatalf("quiet: body %q, mentions %v", body, env["mentions"])
	}
	if o := declared.adapter.Update(t.Context(), call(groups.Loud, ""), "m1", m); o.Kind != delivery.OutcomeOK {
		t.Fatalf("update = %+v", o)
	}
	env = decode(t, declared.bridge.requests("edit")[0])
	if body := env["body"].(string); strings.Contains(body, "muster-mention:") || env["mentions"] != nil {
		t.Fatalf("edit: body %q, mentions %v", body, env["mentions"])
	}

	// A bridge without group mentions keeps the token as text and mentions nobody.
	undeclared := newAdapterEnv(t, set("capabilities", "group_mentions", false))
	if o := undeclared.adapter.Publish(t.Context(), call(groups.Loud, "pub-"+destPublicID+"-5-1"), m); o.Kind !=
		delivery.OutcomeOK {
		t.Fatalf("publish undeclared = %+v", o)
	}
	env = decode(t, undeclared.bridge.requests("post")[0])
	if body := env["body"].(string); strings.Contains(body, "muster-mention:") || !strings.Contains(body, text) ||
		fmt.Sprint(env["mentions"]) != "[]" {
		t.Fatalf("undeclared: body %q, mentions %v", body, env["mentions"])
	}
}

// TestReplyThreadRef covers C-22.FR-6 and AC-4: a Thread reply goes under the Root message with its own key and the
// thread_ref of the Root message — null without one — and its outcome returns the thread_ref the bridge answered; a
// Loud reply notifies, with its Mentions first, and a Reminder carries its buttons.
func TestReplyThreadRef(t *testing.T) {
	e := newAdapterEnv(t)
	o := e.adapter.Reply(t.Context(), call(groups.Quiet, "reply-"+destPublicID+"-5"), delivery.Root{MessageID: "m1"},
		replyMessage("New Alert: pod i3"))
	if o.Kind != delivery.OutcomeOK || o.MessageID != "r1" || o.ThreadRef != "t-m1" || o.Replayed {
		t.Fatalf("outcome %+v", o)
	}
	e.bridge.answer("reply", answerJSON(http.StatusCreated, "application/json",
		`{"message_id":"r2","thread_ref":"t-m1b","truncated":false,"replayed":true}`))
	c := call(groups.Loud, "reply-"+destPublicID+"-6")
	c.Targets = []mentions.Target{{Kind: mentions.TargetUser, User: &mentions.User{Name: "Alice Smith"}}}
	reminder := replyMessage("Still unacknowledged")
	reminder.Buttons = signedButtons(t, messages.ColourAcknowledged, "en", nil)
	o = e.adapter.Reply(t.Context(), c, delivery.Root{MessageID: "m1", ThreadAnchorID: o.ThreadRef}, reminder)
	if o.Kind != delivery.OutcomeOK || o.MessageID != "r2" || o.ThreadRef != "t-m1b" || !o.Replayed {
		t.Fatalf("second outcome %+v", o)
	}
	replies := e.bridge.requests("reply")
	if len(replies) != 2 || replies[0].Path != "/v1/messages/m1/thread-replies" ||
		replies[0].Header.Get("Idempotency-Key") != "reply-"+destPublicID+"-5" ||
		replies[1].Header.Get("Idempotency-Key") != "reply-"+destPublicID+"-6" {
		t.Fatalf("requests %+v", replies)
	}
	first, second := decode(t, replies[0]), decode(t, replies[1])
	if v, ok := first["thread_ref"]; !ok || v != nil || first["notify"] != false || first["body"] != "New Alert: pod i3" ||
		fmt.Sprint(first["buttons"]) != "[]" || fmt.Sprint(first["mentions"]) != "[]" {
		t.Fatalf("first reply %v", first)
	}
	if second["thread_ref"] != "t-m1" || second["notify"] != true ||
		second["body"] != "Alice Smith\n\nStill unacknowledged" ||
		fmt.Sprint(buttonsSent(t, second)) != "[Unack:neutral Resolve:success]" {
		t.Fatalf("second reply %v", second)
	}
}

// TestKeys covers C-22.FR-6 and FR-9: a Publication's key is pub-<Destination public_id>-<delivery id>-<publication>,
// a Thread reply's reply-<Destination public_id>-<thread reply id>, the pointer reply's
// pointer-<Destination public_id>-<delivery id>-<publication> and that of a final edit sent as a Thread reply
// final-<Destination public_id>-<delivery id>, all within the protocol's pattern.
func TestKeys(t *testing.T) {
	a := &Adapter{}
	d := delivery.Destination{ID: 4, PublicID: destPublicID}
	pattern := regexp.MustCompile(`^[!-~]{1,255}$`)
	pub, reply := a.PublicationKey(d, 17, 3), a.ReplyKey(d, 99)
	if pub != "pub-DS0123456789AB-17-3" || reply != "reply-DS0123456789AB-99" || !pattern.MatchString(pub) ||
		!pattern.MatchString(reply) || a.PublicationKey(d, 17, 3) != pub {
		t.Fatalf("keys %q %q", pub, reply)
	}
	pointer, final := a.PointerKey(d, 17, 3), a.FinalKey(d, 17)
	if pointer != "pointer-DS0123456789AB-17-3" || final != "final-DS0123456789AB-17" ||
		!pattern.MatchString(pointer) || !pattern.MatchString(final) {
		t.Fatalf("keys %q %q", pointer, final)
	}
	if a.LengthLimit() != MinBodyLength {
		t.Fatalf("length limit %d", a.LengthLimit())
	}
	e := newAdapterEnv(t)
	if o := e.adapter.Publish(t.Context(), call(groups.Quiet, ""), rootMessage(t, messages.ColourFiring)); o.Kind !=
		delivery.OutcomeOK || e.bridge.requests("post")[0].Header.Values("Idempotency-Key") != nil {
		t.Fatalf("a call without a key = %+v", o)
	}
}

// TestUnsafeURL covers C-22.FR-6: the answer's url is the message's link only when messages.SafeURL accepts it.
func TestUnsafeURL(t *testing.T) {
	e := newAdapterEnv(t)
	for url, want := range map[string]string{
		`"javascript:alert(1)"`:           "",
		`"https://chat.example.org/m/m1"`: "https://chat.example.org/m/m1",
		`null`:                            "",
		`"/m/m1"`:                         "",
	} {
		e.bridge.answer("post", answerJSON(http.StatusCreated, "application/json",
			`{"message_id":"m1","url":`+url+`,"truncated":false,"replayed":false}`))
		if o := e.adapter.Publish(t.Context(), call(groups.Quiet, "k"), rootMessage(t, messages.ColourFiring)); o.Kind !=
			delivery.OutcomeOK || o.MessageURL != want {
			t.Errorf("url %s: %+v", url, o)
		}
	}
}

// fired is a context whose deadline passes when fire is called, so that a call times out after its request was
// sent without waiting for real time.
type fired struct {
	context.Context
	done chan struct{}
	once sync.Once
}

func newFired(parent context.Context) *fired {
	return &fired{Context: parent, done: make(chan struct{})}
}

func (f *fired) Done() <-chan struct{} { return f.done }

func (f *fired) Err() error {
	select {
	case <-f.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (f *fired) fire() { f.once.Do(func() { close(f.done) }) }

// TestErrorMapping covers C-22.FR-8 and AC-7 on each call: transient is Transient; rate_limited waits exactly its
// Retry-After for the Destination, or with the scope bot for the Connection, and is Transient without one or with one
// longer than bridge.retry_after_max; gone is Gone on an edit and on a reply, and on an edit with the reason
// edit_window_closed OutcomeEditWindowClosed (C-22.AC-9); forbidden is Fatal with the bridge's
// detail, masked; invalid, an answer that is not the protocol's and a redirect are unknown; a call without an answer is
// Transient, Unanswered when its request was written and may have reached the bridge — never when it was refused or
// timed out while connecting, in a TLS handshake or a proxy's CONNECT — and an address the policy refuses is Fatal.
func TestErrorMapping(t *testing.T) {
	problem := func(status int, body string, header ...string) http.HandlerFunc {
		return answerJSON(status, problemJSON, body, header...)
	}
	for _, tc := range []struct {
		name    string
		op      string
		answer  http.HandlerFunc
		kind    delivery.OutcomeKind
		retry   time.Duration
		scope   delivery.Scope
		message string
	}{
		{"transient", "post", problem(500, `{"class":"transient","detail":"The messenger is down."}`),
			delivery.OutcomeTransient, 0, "", "The messenger is down."},
		{"rate limited", "post", problem(429, `{"class":"rate_limited"}`, "Retry-After", "7"),
			delivery.OutcomeRetryAfter, 7 * time.Second, delivery.ScopeDestination, ""},
		{"rate limited for the bot", "edit", problem(429, `{"class":"rate_limited","scope":"bot"}`, "Retry-After", "7"),
			delivery.OutcomeRetryAfter, 7 * time.Second, delivery.ScopeConnection, ""},
		{"rate limited too long", "reply", problem(429, `{"class":"rate_limited"}`, "Retry-After", "901"),
			delivery.OutcomeTransient, 0, "", ""},
		{"429 without Retry-After", "post", answerJSON(429, "text/plain", "slow down"), delivery.OutcomeTransient, 0,
			"", ""},
		{"gone on an edit", "edit", problem(404, `{"class":"gone","detail":"The message no longer exists."}`),
			delivery.OutcomeGone, 0, "", "The message no longer exists."},
		{"gone with edit_window_closed", "edit", problem(404, `{"class":"gone","reason":"edit_window_closed"}`),
			delivery.OutcomeEditWindowClosed, 0, "", ""},
		{"gone on a reply", "reply", problem(404, `{"class":"gone"}`), delivery.OutcomeGone, 0, "", ""},
		{"gone with edit_window_closed on a reply", "reply",
			problem(404, `{"class":"gone","reason":"edit_window_closed"}`), delivery.OutcomeGone, 0, "", ""},
		{"forbidden", "post", problem(403, `{"class":"forbidden","detail":"The bot was removed from this channel."}`),
			delivery.OutcomeFatal, 0, "", "The bot was removed from this channel."},
		{"forbidden echoing the token", "edit", problem(403, `{"class":"forbidden","detail":"bad token `+testToken+`"}`),
			delivery.OutcomeFatal, 0, "", "bad token [redacted]"},
		{"401", "post", answerJSON(401, "text/plain", "no"), delivery.OutcomeFatal, 0, "", ""},
		{"invalid", "post", problem(400, `{"class":"invalid","detail":"The body is too long."}`),
			delivery.OutcomeUnknown, 0, "", "The body is too long."},
		{"404 is not gone", "edit", answerJSON(404, "text/plain", "not found"), delivery.OutcomeUnknown, 0, "", ""},
		{"not the expected JSON", "post", answerJSON(201, "text/html", "<p>ok</p>"), delivery.OutcomeUnknown, 0, "",
			"POST messages: the answer is not the expected JSON"},
		{"no message_id", "post", answerJSON(201, "application/json", `{"message_id":"","replayed":false}`),
			delivery.OutcomeUnknown, 0, "", "POST messages: the answer is not the expected JSON"},
		{"a thread_ref too long", "post", answerJSON(201, "application/json",
			`{"message_id":"m1","thread_ref":"`+strings.Repeat("t", 513)+`"}`), delivery.OutcomeUnknown, 0, "", ""},
		{"a reply without thread_ref", "reply", answerJSON(201, "application/json", `{"message_id":"r1"}`),
			delivery.OutcomeUnknown, 0, "", "POST messages/{message_id}/thread-replies: the answer is not the " +
				"expected JSON"},
		{"redirect", "edit", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://127.0.0.1:1/x", http.StatusFound)
		}, delivery.OutcomeUnknown, 0, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newAdapterEnv(t)
			e.bridge.answer(tc.op, tc.answer)
			o := callOp(t, e.adapter, tc.op, t.Context())
			if o.Kind != tc.kind || o.RetryAfter != tc.retry || o.Scope != tc.scope || o.Unanswered ||
				(tc.message != "" && string(o.Error) != tc.message) || strings.Contains(string(o.Error), testToken) ||
				o.MessageID != "" {
				t.Fatalf("outcome %+v", o)
			}
			if strings.Contains(e.log.String(), testToken) {
				t.Fatalf("the token leaked into the log: %s", e.log.String())
			}
		})
	}
	t.Run("without an answer", func(t *testing.T) {
		ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		refused := "http://" + ln.Addr().String()
		_ = ln.Close()
		strict, err := outbound.ParsePolicy("standard", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		blocked := network(t, nil)
		blocked.Policy = outbound.StaticPolicy(strict)
		for _, op := range []string{"post", "edit", "reply"} {
			for _, tc := range []struct {
				name       string
				answer     func(f *fired) http.HandlerFunc
				n          Network
				base       string
				proxy      string
				silent     string
				kind       delivery.OutcomeKind
				unanswered bool
			}{
				{name: "connection lost after the request", answer: func(*fired) http.HandlerFunc {
					return func(w http.ResponseWriter, _ *http.Request) {
						conn, _, err := http.NewResponseController(w).Hijack()
						if err == nil {
							_ = conn.Close()
						}
					}
				}, kind: delivery.OutcomeTransient, unanswered: true},
				{name: "timeout after the request", answer: func(f *fired) http.HandlerFunc {
					return func(_ http.ResponseWriter, r *http.Request) {
						f.fire()
						<-r.Context().Done()
					}
				}, kind: delivery.OutcomeTransient, unanswered: true},
				{name: "refused", base: refused, kind: delivery.OutcomeTransient},
				{name: "proxy down", proxy: strings.TrimPrefix(refused, "http://"), kind: delivery.OutcomeTransient},
				{name: "timeout in the TLS handshake", silent: "bridge", kind: delivery.OutcomeTransient},
				{name: "timeout in the proxy's CONNECT", silent: "proxy", kind: delivery.OutcomeTransient},
				{name: "blocked", n: blocked, kind: delivery.OutcomeFatal},
			} {
				t.Run(op+" "+tc.name, func(t *testing.T) {
					e := newAdapterEnv(t)
					info := infoOf(t)
					e.targets.fixed = &info
					ctx := newFired(t.Context())
					if tc.answer != nil {
						e.bridge.answer(op, tc.answer(ctx))
					}
					n, base := network(t, e.log), e.bridge.srv.URL
					if tc.n.Policy != nil {
						n = tc.n
					}
					if tc.base != "" {
						base = tc.base
					}
					proxy := tc.proxy
					switch tc.silent {
					case "bridge":
						base = "https://" + silent(t, ctx)
					case "proxy":
						base, proxy = "https://127.0.0.1:1", silent(t, ctx)
					}
					settings := Settings{BaseURL: base, Token: testToken}
					if proxy != "" {
						settings.Proxy = &outbound.Proxy{Type: outbound.ProxyHTTP, Address: proxy}
					}
					e.targets.byID[1] = Target{Conn: Conn{ID: 1, Version: 1, Client: newClient(t, n, settings)},
						ChannelID: "ch-alerts"}
					o := callOp(t, e.adapter, op, ctx)
					if o.Kind != tc.kind || o.Unanswered != tc.unanswered || o.Status != 0 ||
						strings.Contains(string(o.Error), testToken) {
						t.Fatalf("outcome %+v", o)
					}
				})
			}
		}
	})
}

// silent listens on loopback and accepts connections that never answer, a TLS handshake or a proxy's CONNECT that
// hangs: the first connection fires f, as a timeout while connecting. It returns the address.
func silent(t *testing.T, f *fired) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
			f.fire()
		}
	}()
	return ln.Addr().String()
}

// callOp makes the call of the delivery worker for op — post, edit or reply — of a firing Root message.
func callOp(t *testing.T, a *Adapter, op string, ctx context.Context) delivery.Outcome { //nolint:revive // ctx after t, as the tests read
	t.Helper()
	m := rootMessage(t, messages.ColourFiring)
	switch op {
	case "post":
		return a.Publish(ctx, call(groups.Loud, "pub-"+destPublicID+"-1-1"), m)
	case "edit":
		return a.Update(ctx, call(groups.Quiet, ""), "m1", m)
	}
	return a.Reply(ctx, call(groups.Quiet, "reply-"+destPublicID+"-1"), delivery.Root{MessageID: "m1"},
		replyMessage("New Alert: pod i3"))
}

// TestProxyRefused covers D338 (C-22.FR-2, FR-3, FR-8): a 407 of the Connection's proxy, which refuses Muster's
// credentials, is no answer of the bridge — proxy_refused with Telegram's message in the Connection check and in the
// Destination check, and Transient, never Unanswered, in delivery — and the password never shows; a 407 that a bridge
// reached without a proxy answers is the bridge's own, unknown.
func TestProxyRefused(t *testing.T) {
	const password = "proxy-pw-0hX9"
	e := newAdapterEnv(t)
	proxy, err := fakeproxy.Start(t.Context(), fakeproxy.HTTP, "127.0.0.1:0",
		fakeproxy.Options{Username: "muster", Password: "the-right-one"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proxy.Close() })
	c := newClient(t, network(t, e.log), Settings{BaseURL: e.bridge.srv.URL, Token: testToken,
		Proxy: &outbound.Proxy{Type: outbound.ProxyHTTP, Address: proxy.Addr(), Username: "muster",
			Password: password}})
	_, r := c.GetInfo(t.Context(), outbound.ClassInteractive)
	if r.OK() || r.CheckCode() != delivery.CodeProxyRefused || r.Error != MessageProxyRefused || r.Status != 0 ||
		r.Network != outbound.NetworkProxyAuth || r.Unanswered || r.Outcome().Kind != delivery.OutcomeTransient {
		t.Fatalf("the Connection check's info = %+v", r)
	}
	check, err := CheckDestination(t.Context(), c, direct, "ch-alerts")
	if err != nil || check.OK() || check.Code != delivery.CodeProxyRefused || check.Message != MessageProxyRefused ||
		check.Outcome.Kind != delivery.OutcomeTransient {
		t.Fatalf("the Destination check = %+v, %v", check, err)
	}
	info := infoOf(t)
	e.targets.fixed = &info
	e.targets.byID[1] = Target{Conn: Conn{ID: 1, Version: 1, Client: c}, ChannelID: "ch-alerts"}
	for _, op := range []string{"post", "edit", "reply"} {
		if o := callOp(t, e.adapter, op, t.Context()); o.Kind != delivery.OutcomeTransient || o.Unanswered ||
			o.Error != MessageProxyRefused || o.Status != 0 {
			t.Fatalf("%s = %+v", op, o)
		}
	}
	if o := e.adapter.Check(t.Context(), call(groups.Quiet, "")); o.Kind != delivery.OutcomeTransient ||
		o.Error != MessageProxyRefused {
		t.Fatalf("the probe = %+v", o)
	}
	if len(e.bridge.seen()) != 0 || proxy.Refused() != 6 || strings.Contains(e.log.String(), password) {
		t.Fatalf("bridge %d, refused %d, log %s", len(e.bridge.seen()), proxy.Refused(), e.log.String())
	}
	// Even a problem that looks like a Bridge refusal belongs to the proxy.
	for _, body := range []string{`{"class":"invalid"}`, `{"class":"forbidden","reason":"bot_blocked"}`} {
		t.Run(body, func(t *testing.T) {
			p := startStandIn(t, answerJSON(http.StatusProxyAuthRequired, problemType, body))
			page, call, m, input := pageEnv(t)
			target := page.targets.byID[1]
			target.Conn.Client = newClient(t, network(t, page.log), Settings{BaseURL: page.bridge.srv.URL, Token: testToken,
				Proxy: &outbound.Proxy{Type: outbound.ProxyHTTP, Address: p.srv.Listener.Addr().String()}})
			page.targets.byID[1] = target
			sent := page.adapter.SendDirect(t.Context(), call, m)
			m.ChatID, m.MessageID = "dm", "m1"
			m.Message = messages.EditedDirectMessage(input, messages.DirectEdit{Status: "resolved", At: page.clock.Now()})
			edited := page.adapter.EditDirect(t.Context(), call, m)
			for op, out := range map[string]delivery.DirectOutcome{"send": sent, "edit": edited} {
				if out.Kind != delivery.OutcomeTransient || out.Reason != "" || out.Status != 0 || out.Unanswered {
					t.Errorf("Page %s through a refusing proxy = %+v", op, out)
				}
			}
			if got := p.seen(); len(got) != 2 || got[0].Method != http.MethodPost || got[1].Method != http.MethodPut {
				t.Fatal("expected both Page requests at the proxy")
			}
		})
	}
	own := newAdapterEnv(t)
	own.bridge.answer("post", answerJSON(http.StatusProxyAuthRequired, "text/plain", "who?"))
	if o := callOp(t, own.adapter, "post", t.Context()); o.Kind != delivery.OutcomeUnknown ||
		o.Status != http.StatusProxyAuthRequired {
		t.Fatalf("a bridge's own 407 = %+v", o)
	}
}

// longMessage is an acknowledged Root message with 40 Alerts.
func longMessage(t *testing.T) messages.Message {
	t.Helper()
	m := rootMessage(t, messages.ColourAcknowledged)
	m.Alerts.Lines = nil
	for n := 1; n <= 40; n++ {
		m.Alerts.Lines = append(m.Alerts.Lines, messages.AlertLine{Text: fmt.Sprintf("pod: m%d · instance: "+
			"host-%02d.example.org:9100", n, n)})
	}
	m.Alerts.Distinct = []messages.Distinct{{Label: "pod", Values: []string{"m1", "m2", "m3"}, More: 37}}
	return m
}

// TestBodyFitsMaxBodyLength covers C-22.FR-7 and AC-10: with max_body_length 1,000, an Alert Group with 40 Alerts
// posts a body of at most 1,000 code points that keeps its link line, notices and footer, with the title, link and
// buttons in the envelope; truncated from the bridge is delivered.
func TestBodyFitsMaxBodyLength(t *testing.T) {
	e := newAdapterEnv(t, set("limits", "max_body_length", 1000))
	e.bridge.answer("post", answerJSON(http.StatusCreated, "application/json",
		`{"message_id":"m1","truncated":true,"replayed":false}`))
	if o := e.adapter.Publish(t.Context(), call(groups.Quiet, "k"), longMessage(t)); o.Kind != delivery.OutcomeOK ||
		o.MessageID != "m1" {
		t.Fatalf("outcome %+v", o)
	}
	env := decode(t, e.bridge.requests("post")[0])
	body := env["body"].(string)
	if n := utf8.RuneCountInString(body); n > 1000 || !strings.Contains(body, "[Open in Muster]("+groupPage+") · "+
		"[Runbook]("+runbook+")") || !strings.Contains(body, "🔁 Reopened ×2") ||
		!strings.HasSuffix(body, "Acknowledged by Bob Smith") || strings.Contains(body, "m40") {
		t.Fatalf("%d code points: %q", n, body)
	}
	if env["title"] != "#42 DiskFull" || env["link"].(map[string]any)["label"] != "Open in Muster" ||
		len(env["buttons"].([]any)) != 7 {
		t.Fatalf("envelope %v", env)
	}
	e.bridge.answer("edit", answerJSON(http.StatusOK, "application/json", `{"truncated":true}`))
	if o := e.adapter.Update(t.Context(), call(groups.Quiet, ""), "m1", longMessage(t)); o.Kind != delivery.OutcomeOK ||
		utf8.RuneCountInString(decode(t, e.bridge.requests("edit")[0])["body"].(string)) > 1000 {
		t.Fatalf("a truncated edit = %+v", o)
	}
}

// TestLimitPerConnection covers C-22.FR-7 and AC-10: the limit is that of the Destination's Connection, read through
// the InfoCache — two Connections with different limits shorten the same message differently — and read again past
// bridge.info_max_age, so a new limit applies.
func TestLimitPerConnection(t *testing.T) {
	e := newAdapterEnv(t, set("limits", "max_body_length", 1000))
	other := startMessageBridge(t, validInfo(t, set("limits", "max_body_length", 4000)))
	e.targets.byID[2] = Target{Conn: Conn{ID: 2, PublicID: "CB9999999999AB", Version: 1,
		Client: newClient(t, network(t, e.log), Settings{BaseURL: other.srv.URL, Token: testToken})},
		ChannelID: "ch-other"}
	second := call(groups.Quiet, "k2")
	second.Destination.ID = 2
	m := longMessage(t)
	for _, c := range []delivery.Call{call(groups.Quiet, "k1"), second} {
		if o := e.adapter.Publish(t.Context(), c, m); o.Kind != delivery.OutcomeOK {
			t.Fatalf("outcome %+v", o)
		}
	}
	short := decode(t, e.bridge.requests("post")[0])["body"].(string)
	long := decode(t, other.requests("post")[0])["body"].(string)
	if utf8.RuneCountInString(short) > 1000 || strings.Contains(short, "- pod: m1 ") ||
		utf8.RuneCountInString(long) > 4000 || !strings.Contains(long, "- pod: m40 · instance") {
		t.Fatalf("1000: %d %q\n4000: %d %q", utf8.RuneCountInString(short), short, utf8.RuneCountInString(long), long)
	}
	e.bridge.answer("info", answerJSON(http.StatusOK, "application/json",
		string(validInfo(t, set("limits", "max_body_length", 4000)))))
	_ = e.adapter.Publish(t.Context(), call(groups.Quiet, "k3"), m)
	if got := decode(t, e.bridge.requests("post")[1])["body"].(string); got != short ||
		len(e.bridge.requests("info")) != 1 {
		t.Fatalf("info read again before its maximum age: %d reads", len(e.bridge.requests("info")))
	}
	e.clock.Advance(DefaultInfoMaxAge)
	_ = e.adapter.Publish(t.Context(), call(groups.Quiet, "k4"), m)
	if got := decode(t, e.bridge.requests("post")[2])["body"].(string); got != long ||
		len(e.bridge.requests("info")) != 2 {
		t.Fatalf("after bridge.info_max_age: %d reads, %q", len(e.bridge.requests("info")), got)
	}
}

// TestInfoReadFailure covers C-22.FR-7 and contract gap K4: a call whose Connection's info cannot be read, without
// an earlier copy, ends as the read classifies it, without posting and never Unanswered; with a stale copy, the call
// goes ahead with it.
func TestInfoReadFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer http.HandlerFunc
		kind   delivery.OutcomeKind
		error  string
	}{
		{"down", answerJSON(500, problemJSON, `{"class":"transient","detail":"down"}`), delivery.OutcomeTransient,
			"down"},
		{"token refused", answerJSON(401, "text/plain", "no"), delivery.OutcomeFatal, MessageTokenInvalid},
		{"another protocol", answerJSON(200, "application/json", `{"protocol_version":"2"}`),
			delivery.OutcomeUnknown, "The bridge speaks protocol version 2; this Muster speaks 1."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newAdapterEnv(t)
			e.bridge.answer("info", tc.answer)
			for _, op := range []string{"post", "edit", "reply"} {
				if o := callOp(t, e.adapter, op, t.Context()); o.Kind != tc.kind || string(o.Error) != tc.error {
					t.Fatalf("%s = %+v", op, o)
				}
			}
			if n := len(e.bridge.seen()) - len(e.bridge.requests("info")); n != 0 {
				t.Fatalf("%d messages posted", n)
			}
		})
	}
	e := newAdapterEnv(t)
	e.targets.failed = &Result{Classification: Classification{Class: ClassTransient}, Unanswered: true,
		Error: "timeout"}
	if o := callOp(t, e.adapter, "post", t.Context()); o.Kind != delivery.OutcomeTransient || o.Unanswered {
		t.Fatalf("a read that timed out = %+v", o)
	}
	e.targets.failed = nil
	if o := callOp(t, e.adapter, "post", t.Context()); o.Kind != delivery.OutcomeOK {
		t.Fatalf("first read = %+v", o)
	}
	e.clock.Advance(DefaultInfoMaxAge)
	e.bridge.answer("info", answerJSON(500, problemJSON, `{"class":"transient"}`))
	if o := callOp(t, e.adapter, "edit", t.Context()); o.Kind != delivery.OutcomeOK || len(e.bridge.requests("edit")) != 1 {
		t.Fatalf("with a stale copy = %+v", o)
	}
}

// TestEditWindow covers C-22.FR-9: the edit window is limits.edit_max_age_seconds of the Connection's info, read
// through the InfoCache; none when the info declares null, when it cannot be read, or without a Target.
func TestEditWindow(t *testing.T) {
	e := newAdapterEnv(t, set("limits", "edit_max_age_seconds", 600))
	if d, ok := e.adapter.EditWindow(t.Context(), call(groups.Quiet, "")); !ok || d != 600*time.Second {
		t.Errorf("600 = %v, %v", d, ok)
	}
	if n := len(e.bridge.requests("info")); n != 1 || len(e.bridge.seen()) != 1 {
		t.Errorf("%d info reads, %d requests", n, len(e.bridge.seen()))
	}
	e = newAdapterEnv(t, set("limits", "edit_max_age_seconds", nil))
	if d, ok := e.adapter.EditWindow(t.Context(), call(groups.Quiet, "")); ok || d != 0 {
		t.Errorf("null = %v, %v", d, ok)
	}
	e = newAdapterEnv(t)
	e.bridge.answer("info", answerJSON(500, problemJSON, `{"class":"transient","detail":"down"}`))
	if d, ok := e.adapter.EditWindow(t.Context(), call(groups.Quiet, "")); ok || d != 0 {
		t.Errorf("unreadable info = %v, %v", d, ok)
	}
	other := call(groups.Quiet, "")
	other.Destination.ID = 9
	if d, ok := e.adapter.EditWindow(t.Context(), other); ok || d != 0 {
		t.Errorf("without a target = %v, %v", d, ok)
	}
}

// TestNoTarget: a Destination without a Bridge Connection is Fatal on every call, and one whose Connection could not
// be read is Transient, both without a request.
func TestNoTarget(t *testing.T) {
	e := newAdapterEnv(t)
	other := call(groups.Quiet, "")
	other.Destination.ID = 9
	for name, f := range map[string]func(context.Context) delivery.Outcome{
		"publish": func(ctx context.Context) delivery.Outcome { return e.adapter.Publish(ctx, other, stormMessage()) },
		"update": func(ctx context.Context) delivery.Outcome {
			return e.adapter.Update(ctx, other, "m1", stormMessage())
		},
		"reply": func(ctx context.Context) delivery.Outcome {
			return e.adapter.Reply(ctx, other, delivery.Root{MessageID: "m1"}, replyMessage("x"))
		},
		"check": func(ctx context.Context) delivery.Outcome { return e.adapter.Check(ctx, other) },
	} {
		if o := f(t.Context()); o.Kind != delivery.OutcomeFatal || o.Error != outbound.Untrusted(ErrNoTarget.Error()) {
			t.Errorf("%s without a target = %+v", name, o)
		}
		e.targets.err = errors.New("the database is down")
		if o := f(t.Context()); o.Kind != delivery.OutcomeTransient ||
			o.Error != "the connection of the destination could not be read" {
			t.Errorf("%s with a failed read = %+v", name, o)
		}
		e.targets.err = nil
	}
	if len(e.bridge.seen()) != 0 {
		t.Fatalf("%d requests", len(e.bridge.seen()))
	}
}

// TestCheckIsTheChannelCheck covers C-22.FR-3 and FR-19: the adapter's check, which the Broken probe runs, is one
// checkChannel in the client class of its call — the delivery class for the probe — which posts nothing; a forbidden
// answer is Fatal with the bridge's detail.
func TestCheckIsTheChannelCheck(t *testing.T) {
	e := newAdapterEnv(t)
	counter := metrics.ClientRequests.With(string(outbound.ClassDelivery), string(outbound.OutcomeOK))
	before := counter.Get()
	if o := e.adapter.Check(t.Context(), call(groups.Quiet, "")); o.Kind != delivery.OutcomeOK {
		t.Fatalf("check = %+v", o)
	}
	checks := e.bridge.requests("check")
	if len(checks) != 1 || len(e.bridge.seen()) != 1 || checks[0].Method != http.MethodPost ||
		checks[0].Path != "/v1/channels/ch-alerts/check" || counter.Get() != before+1 {
		t.Fatalf("requests %+v, delivery requests %d → %d", e.bridge.seen(), before, counter.Get())
	}
	e.bridge.answer("check", answerJSON(403, problemJSON, `{"class":"forbidden","detail":"The bot was removed."}`))
	if o := e.adapter.Check(t.Context(), call(groups.Quiet, "")); o.Kind != delivery.OutcomeFatal ||
		o.Error != "The bot was removed." {
		t.Fatalf("forbidden = %+v", o)
	}
	c := call(groups.Quiet, "")
	c.Class = outbound.ClassHeartbeat
	if o := e.adapter.Check(t.Context(), c); o.Kind != delivery.OutcomeUnknown {
		t.Fatalf("a class the client has not = %+v", o)
	}
}

// TestLayoutCutWithTheBody covers C-29.FR-6 and C-29.AC-3 for a bridge: as max_body_length shrinks, the body loses its
// description, then its Alerts, then its summary, then its key labels, and the layout loses each of them with the body
// — never one without the other — while the title, the status, the fields, the notices, the Owner and the links of the
// layout stay whole and the buttons stay in `buttons`, and the notices are those the body keeps; a Root message posted
// to a bridge whose limit forces the cut carries the shortened layout.
func TestLayoutCutWithTheBody(t *testing.T) {
	m := compactMessage(t, messages.ColourAcknowledged)
	m.Description = strings.Repeat("The queue jobs is full. ", 60)
	m.Summary = "Queue full on " + strings.Repeat("node-a ", 30)
	// Fields that are never cut and a long line of key labels, so that the floor of max_body_length cuts the labels.
	m.Fields[1].Value = strings.Repeat("r", 120)
	m.KeyLabels = append(m.KeyLabels, messages.KeyLabel{Name: "cluster", Value: strings.Repeat("c", 120)})
	full := content(m, infoOf(t), nil).Layout
	seen := map[string]bool{}
	for limit := 2400; limit >= MinBodyLength; limit -= 10 {
		c := content(m, infoOf(t, set("limits", "max_body_length", limit)), nil)
		l := c.Layout
		parts := []struct {
			name           string
			inLayout, body bool
		}{
			{"description", l.Description != "", strings.Contains(c.Body, "The queue jobs is full.")},
			{"alerts", !l.Alerts.IsNull(), strings.Contains(c.Body, "api-1")},
			{"summary", l.Summary != "", strings.Contains(c.Body, "Queue full on node-a")},
			{"labels", len(l.Labels) > 0, strings.Contains(c.Body, "svc=br")},
		}
		state, kept := "", ""
		for _, p := range parts {
			if p.inLayout != p.body {
				t.Fatalf("limit %d: the %s is in the layout %v, in the body %v: %q", limit, p.name, p.inLayout, p.body,
					c.Body)
			}
			switch {
			case p.inLayout:
				kept = p.name
			case kept != "":
				t.Fatalf("limit %d: the %s went before the %s", limit, p.name, kept)
			default:
				state += "-" + p.name
			}
		}
		seen[state] = true
		if l.Title != full.Title || l.Number != full.Number || l.Status != full.Status ||
			!slices.Equal(l.Fields, full.Fields) || !slices.Equal(l.Notices, full.Notices[:len(l.Notices)]) ||
			slices.ContainsFunc(l.Notices, func(n string) bool { return !strings.Contains(c.Body, n) }) ||
			!slices.Equal(l.Links, full.Links) || !reflect.DeepEqual(l.Owner, full.Owner) || len(c.Buttons) != 7 ||
			utf8.RuneCountInString(c.Body) > limit {
			t.Fatalf("limit %d: layout %+v, %d buttons, body %d", limit, l, len(c.Buttons),
				utf8.RuneCountInString(c.Body))
		}
	}
	for _, state := range []string{"", "-description", "-description-alerts", "-description-alerts-summary",
		"-description-alerts-summary-labels"} {
		if !seen[state] {
			t.Errorf("no limit left the layout at %q: %v", state, seen)
		}
	}
	// Notices too long for the floor go from their end in the body and in the layout alike; a title longer than an
	// envelope's is cut as the envelope's is.
	crowded := compactMessage(t, messages.ColourFiring)
	crowded.Heading.Title = strings.Repeat("t", 600)
	crowded.Notices = nil
	for n := range 10 {
		crowded.Notices = append(crowded.Notices, fmt.Sprintf("Notice %d %s", n, strings.Repeat("n", 70)))
	}
	c := content(crowded, infoOf(t, set("limits", "max_body_length", MinBodyLength)), nil)
	if n := len(c.Layout.Notices); n == 0 || n == 10 || !slices.Equal(c.Layout.Notices, crowded.Notices[:n]) ||
		!strings.Contains(c.Body, crowded.Notices[n-1]) || strings.Contains(c.Body, crowded.Notices[n]) {
		t.Fatalf("notices %d of 10 in the layout, body %q", n, c.Body)
	}
	if n := utf8.RuneCountInString(c.Layout.Title); n != maxTitle || !strings.HasSuffix(c.Layout.Title, "…") {
		t.Fatalf("a long title has %d characters in the layout", n)
	}
	e := newAdapterEnv(t, set("limits", "max_body_length", 1000))
	if o := e.adapter.Publish(t.Context(), call(groups.Quiet, "k"), m); o.Kind != delivery.OutcomeOK {
		t.Fatalf("outcome %+v", o)
	}
	env := decode(t, e.bridge.requests("post")[0])
	l := layoutOfEnvelope(t, env)
	if body := env["body"].(string); utf8.RuneCountInString(body) > 1000 || l["description"] != "" ||
		strings.Contains(body, "The queue jobs") || l["title"] != "QueueFull" || len(l["links"].([]any)) != 2 ||
		len(env["buttons"].([]any)) != 7 {
		t.Fatalf("a cut Root message: layout %v, body %q", l, body)
	}
}

// TestLayoutOrderCutWithTheBody covers C-38.FR-6 and C-38.FR-3 for a bridge: under a layout with the Alert list first
// and the text last, as max_body_length shrinks, the body and the layout lose the description, the Alerts, the summary
// and the key labels together, in the order of C-29.FR-6 whatever the layout's, while `order` keeps the four blocks in
// the layout's order and `fields` stays whole, so that the two never disagree; a Root message published to a bridge
// whose limit of 1000 cuts the description carries the cut layout with its order and its fields, and so does its edit.
func TestLayoutOrderCutWithTheBody(t *testing.T) {
	l := orderLayout("alerts", "labels", "fields", "text")
	l.ShowDescription = true
	src := orderSource(l)
	src.Description = strings.Repeat("The queue jobs is full. ", 60)
	src.Summary = "Pods are down on " + strings.Repeat("node-a ", 60)
	m := orderRenderer().Root(src, messages.MarkupCommonMark).Message
	want := []string{"alerts", "labels", "fields", "text"}
	full := content(m, infoOf(t), nil).Layout
	if !slices.Equal(orderOf(full), want) || full.Description == "" || len(full.Fields) != 4 {
		t.Fatalf("the whole layout %+v", full)
	}
	states := map[string]bool{}
	for limit := 2400; limit >= MinBodyLength; limit -= 10 {
		c := content(m, infoOf(t, set("limits", "max_body_length", limit)), nil)
		cut := c.Layout
		state := ""
		for _, p := range []struct {
			name           string
			inLayout, body bool
		}{
			{"description", cut.Description != "", strings.Contains(c.Body, "The queue jobs is full.")},
			{"alerts", !cut.Alerts.IsNull(), strings.Contains(c.Body, "pod: p1")},
			{"summary", cut.Summary != "", strings.Contains(c.Body, "Pods are down on")},
			{"labels", len(cut.Labels) > 0, strings.Contains(c.Body, "namespace=shop")},
		} {
			if p.inLayout != p.body {
				t.Fatalf("limit %d: the %s is in the layout %v, in the body %v: %q", limit, p.name, p.inLayout,
					p.body, c.Body)
			}
			if !p.inLayout {
				state += "-" + p.name
			}
		}
		states[state] = true
		if !slices.Equal(orderOf(cut), want) || !slices.Equal(cut.Fields, full.Fields) ||
			utf8.RuneCountInString(c.Body) > limit {
			t.Fatalf("limit %d: order %v, fields %+v, body %d", limit, orderOf(cut), cut.Fields,
				utf8.RuneCountInString(c.Body))
		}
	}
	for _, state := range []string{"", "-description", "-description-alerts", "-description-alerts-summary"} {
		if !states[state] {
			t.Errorf("no limit left the layout at %q: %v", state, states)
		}
	}
	e := newAdapterEnv(t, set("limits", "max_body_length", 1000))
	if o := e.adapter.Publish(t.Context(), call(groups.Quiet, "k"), m); o.Kind != delivery.OutcomeOK {
		t.Fatalf("outcome %+v", o)
	}
	if o := e.adapter.Update(t.Context(), call(groups.Quiet, ""), "m1", m); o.Kind != delivery.OutcomeOK {
		t.Fatalf("update %+v", o)
	}
	for _, s := range []seen{e.bridge.requests("post")[0], e.bridge.requests("edit")[0]} {
		env := decode(t, s)
		lay := layoutOfEnvelope(t, env)
		if body := env["body"].(string); utf8.RuneCountInString(body) > 1000 || lay["description"] != "" ||
			strings.Contains(body, "The queue jobs") || fmt.Sprint(lay["order"]) != "[alerts labels fields text]" ||
			len(lay["fields"].([]any)) != 4 || lay["alerts"] == nil || !strings.Contains(body, "pod: p1") {
			t.Fatalf("a cut Root message %s: layout %v, body %q", s.Method, lay, body)
		}
	}
}

// gatewayInfo makes the info of the stand-in bridge declare the role gateway alone.
func gatewayInfo(m map[string]any) { m["roles"] = []string{RoleGateway} }

// notification is the notification of the tests through the Connection 1.
func notification() delivery.Notification {
	return delivery.Notification{Connection: 1, Contact: "+10000000001", Text: "#7 DiskFull is firing", Language: "ru",
		Action: &delivery.NotificationAction{Data: strings.Repeat("d", 64), Label: "Press 1 to acknowledge"}}
}

// TestNotify is C-30.FR-2, FR-5 and FR-10: Notify sends sendNotification to a bridge in the role gateway with the
// contact, the text, the language, the action and the Idempotency-Key of its call, in its client class; the outcome
// names the notification; gateway_notification_sent logs the Connection, the key and the class, never the contact or
// the text; a replayed answer is Replayed; a notification without an action sends none.
func TestNotify(t *testing.T) {
	e := newAdapterEnv(t, gatewayInfo)
	e.bridge.answer("notify", answerJSON(http.StatusCreated, "application/json",
		`{"notification_id":"n-1","replayed":false}`))
	n := notification()
	o := e.adapter.Notify(t.Context(), delivery.Call{Class: outbound.ClassInteractive, Key: "notify-1"}, n)
	if o.Kind != delivery.OutcomeOK || o.MessageID != "n-1" || o.Replayed {
		t.Fatalf("outcome %+v", o)
	}
	reqs := e.bridge.requests("notify")
	if len(reqs) != 1 || reqs[0].Method != http.MethodPost || reqs[0].Header.Get("Idempotency-Key") != "notify-1" {
		t.Fatalf("requests %+v", reqs)
	}
	body := decode(t, reqs[0])
	want := map[string]any{"contact": "+10000000001", "text": "#7 DiskFull is firing", "language": "ru",
		"action": map[string]any{"data": strings.Repeat("d", 64), "label": "Press 1 to acknowledge"}}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("body %v, want %v", body, want)
	}
	line := lineOf(t, e.log, "gateway_notification_sent")
	if line["connection"] != "CB0123456789AB" || line["key"] != "notify-1" || line["class"] != "ok" ||
		line["level"] != "INFO" {
		t.Errorf("line %v", line)
	}
	if strings.Contains(e.log.String(), n.Contact) || strings.Contains(e.log.String(), n.Text) {
		t.Errorf("the contact or the text reached the log:\n%s", e.log)
	}

	e.bridge.answer("notify", answerJSON(http.StatusCreated, "application/json",
		`{"notification_id":"n-1","replayed":true}`))
	n.Action = nil
	c := delivery.Call{Class: outbound.ClassDelivery, Key: "notify-1"}
	if o := e.adapter.Notify(t.Context(), c, n); !o.Replayed || o.MessageID != "n-1" {
		t.Errorf("replayed %+v", o)
	}
	if body := decode(t, e.bridge.requests("notify")[1]); body["action"] != nil {
		t.Errorf("a confirmation code carries an action: %v", body)
	}
}

// lineOf is the last line of the log event name in log.
func lineOf(t *testing.T, log *bytes.Buffer, name string) map[string]any {
	t.Helper()
	var last map[string]any
	for _, l := range strings.Split(strings.TrimSpace(log.String()), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) == nil && m["event"] == name {
			last = m
		}
	}
	if last == nil {
		t.Fatalf("no %s line in:\n%s", name, log)
	}
	return last
}

// TestNotifyRefused is C-30.FR-2 and FR-10: a bridge whose info does not declare the role gateway, and a Connection
// that is no Bridge Connection, are Fatal without a call; an answer that echoes the contact and the text is classified
// as a delivery's with both masked in its error, and logged with its class.
func TestNotifyRefused(t *testing.T) {
	e := newAdapterEnv(t)
	c := delivery.Call{Class: outbound.ClassDelivery, Key: "notify-2"}
	if o := e.adapter.Notify(t.Context(), c, notification()); o.Kind != delivery.OutcomeFatal ||
		o.Error != MessageNotGateway {
		t.Errorf("a messenger: %+v", o)
	}
	n := notification()
	n.Connection = 9
	if o := e.adapter.Notify(t.Context(), c, n); o.Kind != delivery.OutcomeFatal {
		t.Errorf("no connection: %+v", o)
	}
	e.targets.err = errors.New("the database is down")
	if o := e.adapter.Notify(t.Context(), c, notification()); o.Kind != delivery.OutcomeTransient {
		t.Errorf("the connection could not be read: %+v", o)
	}
	if len(e.bridge.requests("notify")) != 0 {
		t.Fatal("a notification was sent")
	}

	e = newAdapterEnv(t, gatewayInfo)
	n = notification()
	for _, tc := range []struct {
		status int
		class  string
		kind   delivery.OutcomeKind
	}{
		{http.StatusBadRequest, "invalid", delivery.OutcomeUnknown},
		{http.StatusForbidden, "forbidden", delivery.OutcomeFatal},
		{http.StatusServiceUnavailable, "transient", delivery.OutcomeTransient},
	} {
		e.bridge.answer("notify", answerJSON(tc.status, "application/problem+json", fmt.Sprintf(
			`{"title":"refused","class":%q,"detail":"cannot call %s to say %s"}`, tc.class, n.Contact, n.Text)))
		o := e.adapter.Notify(t.Context(), c, n)
		text := string(o.Error)
		if o.Kind != tc.kind || strings.Contains(text, n.Contact) || strings.Contains(text, n.Text) ||
			!strings.Contains(text, "[redacted]") {
			t.Errorf("%s: %+v", tc.class, o)
		}
		if line := lineOf(t, e.log, "gateway_notification_sent"); line["class"] != tc.class {
			t.Errorf("%s: line %v", tc.class, line)
		}
	}
	e.bridge.answer("notify", answerJSON(http.StatusCreated, "application/json", `{"replayed":false}`))
	if o := e.adapter.Notify(t.Context(), c, n); o.Kind != delivery.OutcomeUnknown {
		t.Errorf("no notification_id: %+v", o)
	}
	if strings.Contains(e.log.String(), n.Contact) || strings.Contains(e.log.String(), n.Text) {
		t.Errorf("the contact or the text reached the log:\n%s", e.log)
	}
}

// TestNotifyInteractive is C-30.FR-5: NotifyOp on the interactive path calls Notify with its key, limited by the
// gateway's Connection.
func TestNotifyInteractive(t *testing.T) {
	e := newAdapterEnv(t, gatewayInfo)
	e.bridge.answer("notify", answerJSON(http.StatusCreated, "application/json",
		`{"notification_id":"n-3","replayed":false}`))
	conn := int64(1)
	path := deliverytest.Unlimited(1, clock.Clocks{Business: e.clock, Real: clock.Real{}})
	o, err := path.Do(t.Context(), delivery.Subject{Connection: &conn}, delivery.NotifyOp(e.adapter, "code-1",
		notification()))
	if err != nil || o.Kind != delivery.OutcomeOK || o.MessageID != "n-3" {
		t.Fatalf("outcome %+v, %v", o, err)
	}
	if reqs := e.bridge.requests("notify"); len(reqs) != 1 || reqs[0].Header.Get("Idempotency-Key") != "code-1" {
		t.Errorf("requests %+v", reqs)
	}
}

// TestNotificationMasking: a contact or a text of at least MinMaskedLength characters is a secret of the request and
// masked in an answer that echoes it, plain or as JSON escapes it; a shorter one is neither, so that its characters
// elsewhere — in times and ids — stay, and only its place as a JSON member masks it.
func TestNotificationMasking(t *testing.T) {
	long := delivery.Notification{Contact: "+10000000001", Text: `Your Muster code: 123456. "Quoted" text.`}
	if got := notificationSecrets(long); len(got) != 2 || got[0] != logging.Secret(long.Contact) ||
		got[1] != logging.Secret(long.Text) {
		t.Errorf("secrets of a long contact: %v", got)
	}
	echo := outbound.Untrusted(`refused +10000000001: Your Muster code: 123456. \"Quoted\" text. at 2026-11-07`)
	if got := maskNotification(echo, long); got != "refused [redacted]: [redacted] at 2026-11-07" {
		t.Errorf("masked %q", got)
	}
	short := delivery.Notification{Contact: "+1", Text: "hi 12"}
	if got := notificationSecrets(short); len(got) != 0 {
		t.Errorf("secrets of a short contact: %v", got)
	}
	text := outbound.Untrusted(`{"contact":"+1"} at 2026-11-07T10:00:00+10:00, id n+1, hi 12`)
	if got := maskNotification(text, short); got !=
		`{"contact":"[redacted]"} at 2026-11-07T10:00:00+10:00, id n+1, hi 12` {
		t.Errorf("a short contact masked %q", got)
	}
	cut := delivery.Notification{Contact: "+1", Text: strings.Repeat("я", MaxNotificationText+5)}
	if got := notificationForms(cut); len(got) != 2 || utf8.RuneCountInString(got[1]) != MaxNotificationText {
		t.Errorf("forms of a long text: %d", len(got))
	}
}

// TestNotificationMaskingShortMember: a contact of four digits, a PBX extension, that a bridge echoes as a JSON member
// in its error — plain or quoted inside a JSON string — is masked by its place in the Outcome's error, and the same
// digits elsewhere are kept.
func TestNotificationMaskingShortMember(t *testing.T) {
	n := delivery.Notification{Connection: 1, Contact: "1234",
		Text: "Your Muster code: 123456. It is valid for 10 minutes."}
	for in, want := range map[string]string{
		`refused {"contact":"1234","id":"n1234"} at 12:34`: `refused {"contact":"[redacted]","id":"n1234"} at 12:34`,
		`{"detail":"got {\"contact\":\"1234\",\"text\":\"t\"}"} 1234`: `{"detail":"got {\"contact\":\"[redacted]\",` +
			`\"text\":\"[redacted]\"}"} 1234`,
		`cannot call 1234`: `cannot call 1234`,
	} {
		if got := string(maskNotification(outbound.Untrusted(in), n)); got != want {
			t.Errorf("maskNotification(%s)\n = %s\nwant %s", in, got, want)
		}
	}
	e := newAdapterEnv(t, gatewayInfo)
	e.bridge.answer("notify", answerJSON(http.StatusBadRequest, "application/problem+json",
		`{"title":"refused","class":"invalid","detail":"bad {\"contact\":\"1234\"}"}`))
	o := e.adapter.Notify(t.Context(), delivery.Call{Class: outbound.ClassInteractive, Key: "k"}, n)
	if strings.Contains(string(o.Error), `\"1234\"`) || !strings.Contains(string(o.Error), "[redacted]") {
		t.Errorf("the error of the outcome: %s", o.Error)
	}
}

// TestNotifyNotSent is C-30.FR-8 on the outcomes of Notify: the two refusals of Muster that never reach the gateway —
// info that does not declare the role gateway, and an id that names no Bridge Connection — are NotSent; a request that
// the outbound address policy blocks, and a Fatal answer of the gateway, are not, so that they make it Broken.
func TestNotifyNotSent(t *testing.T) {
	e := newAdapterEnv(t)
	c := delivery.Call{Class: outbound.ClassDelivery, Key: "notify-3"}
	if o := e.adapter.Notify(t.Context(), c, notification()); o.Kind != delivery.OutcomeFatal || !o.NotSent {
		t.Errorf("a messenger: %+v", o)
	}
	n := notification()
	n.Connection = 9
	if o := e.adapter.Notify(t.Context(), c, n); o.Kind != delivery.OutcomeFatal || !o.NotSent {
		t.Errorf("no connection: %+v", o)
	}

	e = newAdapterEnv(t, gatewayInfo)
	e.bridge.answer("notify", answerJSON(http.StatusUnauthorized, "application/problem+json",
		`{"title":"refused","class":"forbidden"}`))
	if o := e.adapter.Notify(t.Context(), c, notification()); o.Kind != delivery.OutcomeFatal || o.NotSent ||
		o.Status != http.StatusUnauthorized {
		t.Errorf("a refused token: %+v", o)
	}

	strict, err := outbound.ParsePolicy("standard", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	blocked := network(t, nil)
	blocked.Policy = outbound.StaticPolicy(strict)
	info, r := e.client.GetInfo(t.Context(), outbound.ClassDelivery)
	if !r.OK() {
		t.Fatalf("info %+v", r)
	}
	e.targets.byID[1] = Target{Conn: Conn{ID: 1, PublicID: "CB0123456789AB", Version: 1,
		Client: newClient(t, blocked, Settings{BaseURL: e.bridge.srv.URL, Token: testToken})}}
	e.targets.fixed = &info
	before := len(e.bridge.requests("notify"))
	if o := e.adapter.Notify(t.Context(), c, notification()); o.Kind != delivery.OutcomeFatal || o.NotSent ||
		len(e.bridge.requests("notify")) != before {
		t.Errorf("a blocked address: %+v", o)
	}
}

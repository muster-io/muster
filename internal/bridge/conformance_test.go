// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/webhooks"
)

// everyFeature are the lines of a run with --no-interactive against the fake bridge with every feature, a messenger
// whose info declares no roles.
var everyFeature = slices.Concat([]string{"PASS info", "ROLES messenger", "PASS channel_check", "PASS post",
	"PASS replayed_key", "PASS buttons", "PASS edit", "PASS thread_reply", "PASS thread_ref", "PASS forbidden_channel",
	"PASS user_lookup", "PASS direct_message", "SKIP direct_message_page: the bridge does not offer direct_messages.pages",
	"SKIP structured_blocks: the bridge does not offer structured_blocks", "SKIP edit_thread_reply: the bridge does not offer edit_thread_replies", "PASS delete", "PASS poll", "SKIP press: --no-interactive",
	"SKIP push: --no-interactive", "PASS answer"}, noGateway)

// noGateway are the last lines of a run against a bridge without the role gateway.
var noGateway = []string{"SKIP notification: the bridge is not in the role gateway",
	"SKIP notification_acknowledged: the bridge is not in the role gateway"}

func startFake(t *testing.T) *fakebridge.Fake {
	t.Helper()
	f := fakebridge.New()
	if err := f.Start(t.Context(), "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close(context.WithoutCancel(t.Context())) })
	return f
}

// configure changes the fake's configuration by patch, as PUT /_fake/config does.
func configure(t *testing.T, f *fakebridge.Fake, patch string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, f.URL()+"/_fake/config",
		strings.NewReader(patch))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /_fake/config %s = %d", patch, resp.StatusCode)
	}
}

// lineWriter collects the lines of a run and hands each to on, if set, as soon as it is written.
type lineWriter struct {
	pending string
	lines   []string
	on      func(line string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.pending += string(p)
	for {
		line, rest, ok := strings.Cut(w.pending, "\n")
		if !ok {
			return len(p), nil
		}
		w.pending = rest
		w.lines = append(w.lines, line)
		if w.on != nil {
			w.on(line)
		}
	}
}

// conf is a run against the fake's second bot, with every flag.
func conf(f *fakebridge.Fake, out io.Writer) ConformanceConfig {
	return ConformanceConfig{BaseURL: f.URL(), Token: fakebridge.SecondToken, Channel: fakebridge.ChannelAlerts,
		ForbiddenChannel: fakebridge.ChannelNoBot, Handle: "alice", Out: out}
}

func run(t *testing.T, cfg ConformanceConfig) ([]string, bool) {
	t.Helper()
	w, ok := cfg.Out.(*lineWriter)
	if !ok {
		w = &lineWriter{}
		cfg.Out = w
	}
	failed, err := RunConformance(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return w.lines, failed
}

func sameLines(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("lines\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestConformanceEveryFeature is C-22.FR-21 and AC-22 against the fake with every feature: every step passes but
// press and push, which --no-interactive skips; the test messages are Quiet messages of the kind test titled by their
// step, the buttons one of each style hint with 64 bytes of data, and the post message was edited, replied to twice and
// deleted by the bot without a message_deleted event. A second run passes too: its keys are new.
func TestConformanceEveryFeature(t *testing.T) {
	f := startFake(t)
	lines, failed := run(t, conf(f, nil))
	sameLines(t, lines, everyFeature)
	if failed {
		t.Fatal("failed")
	}
	ms := f.Messages()
	if len(ms) != 2 {
		t.Fatalf("messages %+v", ms)
	}
	post, buttons := ms[0], ms[1]
	if post.Bot != 2 || !post.Deleted || post.Envelope.Title != "muster bridge check: post" ||
		len(post.Edits) != 1 || post.Edits[0].Title != "muster bridge check: edit" || len(post.Replies) != 2 ||
		post.Replies[0].SentThreadRef != nil || post.Replies[1].SentThreadRef == nil ||
		*post.Replies[1].SentThreadRef != "t-m1" {
		t.Errorf("post %+v", post)
	}
	var styles []string
	for _, b := range buttons.Envelope.Buttons {
		styles = append(styles, string(b.Style))
		if len(b.Data) != 64 || b.Label != string(b.Style) {
			t.Errorf("button %+v", b)
		}
	}
	if !slices.Equal(styles, []string{"primary", "success", "neutral", "danger"}) || buttons.Deleted {
		t.Errorf("buttons %+v", buttons)
	}
	for _, m := range ms {
		if m.Envelope.Kind != "test" || m.Envelope.Notify || m.ChannelID != fakebridge.ChannelAlerts {
			t.Errorf("message %+v", m.Envelope)
		}
	}
	// The fake keeps the layout of every message and edit: the bridge that renders it.
	if l := post.Envelope.Layout; l == nil || l.Title != "muster bridge check: post" ||
		l.Status.Key != gen.LayoutStatusKeyFiring || l.Summary != checkBody || len(l.Links) != 1 ||
		!slices.Equal(l.Notices, []string{"🧪 Test message"}) ||
		buttons.Envelope.Layout == nil || len(post.Edits) != 1 || post.Edits[0].Layout == nil ||
		post.Edits[0].Layout.Status != (gen.LayoutStatus{Key: gen.LayoutStatusKeyAcknowledged, Word: "Acknowledged"}) {
		t.Errorf("layouts %+v %+v", post.Envelope.Layout, post.Edits)
	}
	if evs := f.Events(); len(evs) != 0 {
		t.Errorf("events %+v", evs)
	}
	if dms := f.DirectMessages(); len(dms) != 1 || dms[0].UserExternalID != fakebridge.AliceID || dms[0].Bot != 2 {
		t.Errorf("direct messages %+v", dms)
	}
	lines, failed = run(t, conf(f, nil))
	sameLines(t, lines, everyFeature)
	if failed {
		t.Fatal("the second run failed")
	}
}

// ignoringLayout is a bridge in front of f that ignores `layout`, as a bridge written before it does: it drops
// `layout` from every postMessage and editMessage, counting those that had one, and passes every request on to f.
func ignoringLayout(t *testing.T, f *fakebridge.Fake) (string, *atomic.Int64) {
	t.Helper()
	target, err := url.Parse(f.URL())
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.FlushInterval = -1
	var dropped atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodPost && r.URL.Path == "/v1/messages") ||
			(r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/v1/messages/")) {
			var body map[string]json.RawMessage
			raw, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(raw, &body); err == nil {
				if _, ok := body["layout"]; ok {
					dropped.Add(1)
					delete(body, "layout")
				}
				raw, _ = json.Marshal(body)
			}
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(raw)), int64(len(raw))
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &dropped
}

// TestConformanceLayout covers C-29.FR-8 and C-22.FR-21: muster bridge check sends `layout` with every message it posts
// and edits, and passes against a bridge that ignores it — one that never sees it — as against one that keeps it, the
// fake bridge.
func TestConformanceLayout(t *testing.T) {
	f := startFake(t)
	base, dropped := ignoringLayout(t, f)
	cfg := conf(f, nil)
	cfg.BaseURL = base
	lines, failed := run(t, cfg)
	sameLines(t, lines, everyFeature)
	if failed {
		t.Fatal("failed against a bridge that ignores layout")
	}
	ms := f.Messages()
	// post (and its replay), buttons and edit sent a layout
	if n := dropped.Load(); n != 4 || len(ms) != 2 {
		t.Fatalf("%d layouts dropped, %d messages", n, len(ms))
	}
	for _, m := range ms {
		if m.Envelope.Layout != nil || slices.ContainsFunc(m.Edits, func(c gen.MessageContent) bool {
			return c.Layout != nil
		}) {
			t.Errorf("the bridge saw a layout: %+v", m)
		}
	}
	lines, failed = run(t, conf(f, nil))
	sameLines(t, lines, everyFeature)
	if failed {
		t.Fatal("failed against a bridge that keeps layout")
	}
	if ms := f.Messages(); len(ms) != 4 || ms[2].Envelope.Layout == nil || ms[3].Envelope.Layout == nil {
		t.Fatalf("messages %+v", ms)
	}
}

// refusingOrder is a bridge in front of f that refuses, as invalid, every postMessage and editMessage whose layout has
// `order`, as a bridge that rejects a property it does not know does, which version 1 of the protocol forbids; it
// passes every other request on to f.
func refusingOrder(t *testing.T, f *fakebridge.Fake) string {
	t.Helper()
	target, err := url.Parse(f.URL())
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.FlushInterval = -1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodPost && r.URL.Path == "/v1/messages") ||
			(r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/v1/messages/")) {
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				Layout map[string]json.RawMessage `json:"layout"`
			}
			if err := json.Unmarshal(raw, &body); err == nil && body.Layout["order"] != nil {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"class":"invalid","title":"Invalid","detail":"unknown field layout.order"}`)
				return
			}
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(raw)), int64(len(raw))
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestConformanceLayoutOrder covers C-38.FR-6, C-38.AC-11 and C-22.FR-21: muster bridge check sends the `order` of the
// blocks with the layout of every message it posts and edits — the Alert list first, the key labels empty — and passes
// against a bridge that keeps it, the fake, as against one that ignores it, the fake with ignore_order; only a bridge
// that refuses the additive property fails, on the steps that post or edit a message.
func TestConformanceLayoutOrder(t *testing.T) {
	f := startFake(t)
	lines, failed := run(t, conf(f, nil))
	sameLines(t, lines, everyFeature)
	if failed {
		t.Fatal("failed against a bridge that renders order")
	}
	want := []string{"alerts", "fields", "text", "labels"}
	ms := f.Messages()
	if len(ms) != 2 || len(ms[0].Edits) != 1 {
		t.Fatalf("messages %+v", ms)
	}
	for _, l := range []*gen.Layout{ms[0].Envelope.Layout, ms[0].Edits[0].Layout, ms[1].Envelope.Layout} {
		if !slices.Equal(orderOf(l), want) || l.Labels == nil || len(l.Labels) != 0 || !l.Alerts.IsNull() {
			t.Errorf("a layout of the check %+v", l)
		}
	}

	configure(t, f, `{"ignore_order":true}`)
	lines, failed = run(t, conf(f, nil))
	sameLines(t, lines, everyFeature)
	if failed {
		t.Fatal("failed against a bridge that ignores order")
	}
	if ms := f.Messages(); len(ms) != 4 || ms[2].Envelope.Layout == nil || ms[2].Envelope.Layout.Order != nil ||
		ms[3].Envelope.Layout == nil || ms[3].Envelope.Layout.Order != nil || len(ms[2].Edits) != 1 ||
		ms[2].Edits[0].Layout.Order != nil {
		t.Fatalf("messages to a bridge that ignores order %+v", ms)
	}
	configure(t, f, `{"ignore_order":false}`)

	cfg := conf(f, nil)
	cfg.BaseURL = refusingOrder(t, f)
	lines, failed = run(t, cfg)
	if !failed {
		t.Fatal("passed against a bridge that refuses order")
	}
	for _, step := range []string{"post", "buttons"} {
		if !slices.Contains(lines, "FAIL "+step+": answered 400 invalid: unknown field layout.order") {
			t.Errorf("no failure of %s for the refused order:\n%s", step, strings.Join(lines, "\n"))
		}
	}
	if !slices.Contains(lines, "PASS info") || !slices.Contains(lines, "PASS channel_check") ||
		!slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "FAIL edit:") }) {
		t.Errorf("lines\n%s", strings.Join(lines, "\n"))
	}
}

// TestConformanceReducedFeatures: the steps of a feature the bridge does not offer, or of a flag not given, are
// skipped with the first reason that applies, and the run passes; a person the bridge does not find fails user_lookup
// and skips direct_message.
func TestConformanceReducedFeatures(t *testing.T) {
	f := startFake(t)
	configure(t, f, `{"capabilities":{"thread_messages":"all"},"user_lookup":"none","event_delivery":["poll"]}`)
	cfg := conf(f, nil)
	cfg.ForbiddenChannel, cfg.Handle = "", ""
	lines, failed := run(t, cfg)
	sameLines(t, lines, slices.Concat([]string{"PASS info", "ROLES messenger", "PASS channel_check", "PASS post",
		"PASS replayed_key",
		"SKIP buttons: the bridge does not offer buttons", "PASS edit", "PASS thread_reply", "PASS thread_ref",
		"SKIP forbidden_channel: no --forbidden-channel", "SKIP user_lookup: the bridge looks up nobody",
		"SKIP direct_message: the bridge does not offer direct_messages",
		"SKIP direct_message_page: the bridge does not offer direct_messages.pages",
		"SKIP structured_blocks: the bridge does not offer structured_blocks", "SKIP edit_thread_reply: the bridge does not offer edit_thread_replies",
		"SKIP delete: the bridge does not offer delete", "PASS poll", "SKIP press: the bridge does not offer buttons",
		"SKIP push: the bridge does not offer push", "PASS answer"}, noGateway))
	if failed {
		t.Fatal("failed")
	}

	configure(t, f, `{"capabilities":{"direct_messages":{"bot_can_start":false}},"user_lookup":"login"}`)
	lines, _ = run(t, conf(f, nil))
	if !slices.Contains(lines, "PASS user_lookup") ||
		!slices.Contains(lines, "SKIP direct_message: the bot cannot start a direct chat (bot_can_start is false)") {
		t.Errorf("lines %q", lines)
	}

	configure(t, f, `{"capabilities":{"direct_messages":{"bot_can_start":true}}}`)
	cfg = conf(f, nil)
	cfg.Handle = "nobody"
	lines, failed = run(t, cfg)
	if !failed || !slices.Contains(lines, "FAIL user_lookup: the bridge found nobody with the handle nobody") ||
		!slices.Contains(lines, "SKIP direct_message: no person found") {
		t.Errorf("lines %q", lines)
	}
	cfg.Handle = ""
	if lines, _ = run(t, cfg); !slices.Contains(lines, "SKIP user_lookup: no --handle") ||
		!slices.Contains(lines, "SKIP direct_message: no --handle") {
		t.Errorf("lines %q", lines)
	}

	configure(t, f, `{"user_lookup":"none"}`)
	if lines, _ = run(t, conf(f, nil)); !slices.Contains(lines, "SKIP user_lookup: the bridge looks up nobody") ||
		!slices.Contains(lines, "SKIP direct_message: the bridge looks up nobody") {
		t.Errorf("lines %q", lines)
	}
}

// TestConformanceReplaysOff: a bridge that posts again under a repeated Idempotency-Key fails replayed_key.
func TestConformanceReplaysOff(t *testing.T) {
	f := startFake(t)
	configure(t, f, `{"replays":false}`)
	lines, failed := run(t, conf(f, nil))
	re := regexp.MustCompile(`^FAIL replayed_key: the second request with the same Idempotency-Key created message ` +
		`m\d+ instead of returning m\d+$`)
	if !failed || !re.MatchString(lines[4]) {
		t.Fatalf("failed %v, lines %q", failed, lines)
	}
}

// TestConformanceInfoFails: a bridge of another protocol version and a token it refuses fail info, and nothing else
// runs.
func TestConformanceInfoFails(t *testing.T) {
	f := startFake(t)
	configure(t, f, `{"protocol_version":"2"}`)
	lines, failed := run(t, conf(f, nil))
	sameLines(t, lines, []string{"FAIL info: The bridge speaks protocol version 2; this Muster speaks 1."})
	if !failed {
		t.Fatal("passed")
	}
	if reqs := f.Requests(); len(reqs) != 1 || reqs[0].Method != http.MethodGet || reqs[0].Path != "/v1/info" {
		t.Errorf("requests %+v", reqs)
	}
	configure(t, f, `{"protocol_version":"1"}`)
	cfg := conf(f, nil)
	cfg.Token = "not-a-token"
	lines, _ = run(t, cfg)
	sameLines(t, lines, []string{"FAIL info: answered 401 forbidden: The bridge refused the token."})
}

// TestConformanceStepFailures: a channel the bot can use is not forbidden, a failed post fails the steps that need
// its message, and an event that is not one of the protocol fails poll.
func TestConformanceStepFailures(t *testing.T) {
	f := startFake(t)
	cfg := conf(f, nil)
	cfg.ForbiddenChannel = fakebridge.ChannelAlerts
	if lines, _ := run(t, cfg); !slices.Contains(lines, "FAIL forbidden_channel: answered 200 instead of forbidden") {
		t.Errorf("lines %q", lines)
	}
	cfg.ForbiddenChannel = "ch-unreachable"
	if err := f.SetFault(fakeserver.Fault{Path: "/v1/channels/ch-unreachable/check", Status: http.StatusBadRequest,
		ContentType: "application/problem+json", Body: `{"class":"invalid","detail":"odd"}`, Times: 1}); err != nil {
		t.Fatal(err)
	}
	if lines, _ := run(t, cfg); !slices.Contains(lines,
		"FAIL forbidden_channel: expected forbidden; answered 400 invalid: odd") {
		t.Errorf("lines %q", lines)
	}

	if err := f.SetFault(fakeserver.Fault{Path: "/v1/messages", Status: http.StatusBadRequest,
		ContentType: "application/problem+json", Body: `{"class":"invalid","detail":"no"}`, Times: 1}); err != nil {
		t.Fatal(err)
	}
	lines, failed := run(t, conf(f, nil))
	for _, want := range []string{"FAIL post: answered 400 invalid: no", "FAIL replayed_key: the post step failed",
		"FAIL edit: the post step failed", "FAIL thread_reply: the post step failed",
		"FAIL thread_ref: the thread_reply step failed", "FAIL delete: the post step failed", "PASS buttons"} {
		if !slices.Contains(lines, want) {
			t.Errorf("no %q in %q", want, lines)
		}
	}
	if !failed {
		t.Error("passed")
	}

	if err := f.SetFault(fakeserver.Fault{Path: "/v1/events", Status: http.StatusOK, ContentType: "application/json",
		Body: `{"events":[{"id":"x"}],"next_cursor":"0"}`, Times: 1}); err != nil {
		t.Fatal(err)
	}
	lines, _ = run(t, conf(f, nil))
	if !slices.ContainsFunc(lines, func(l string) bool {
		return strings.HasPrefix(l, "FAIL poll: event 1 of the first answer: the body is not an event")
	}) {
		t.Errorf("lines %q", lines)
	}
	if err := f.SetFault(fakeserver.Fault{Path: "/v1/messages/*", Status: http.StatusOK,
		ContentType: "application/json", Body: `{}`, Times: 2}); err != nil {
		t.Fatal(err)
	}
	if lines, _ = run(t, conf(f, nil)); !slices.Contains(lines, "FAIL delete: answered 200 instead of 204") {
		t.Errorf("lines %q", lines)
	}
}

// interactive is an interactive run against f that points the fake's push target at the listener, with secret when it
// is not empty, and presses the button primary of the message the WAIT line names, with data when it is not nil.
func interactive(t *testing.T, f *fakebridge.Fake, secret string, data *string) (*lineWriter, ConformanceConfig) {
	t.Helper()
	w := &lineWriter{}
	w.on = func(line string) {
		switch kind, rest, _ := strings.Cut(line, " "); kind {
		case "PUSH":
			fields := strings.Fields(rest)
			if secret == "" {
				secret = fields[len(fields)-1]
			}
			b, _ := json.Marshal(map[string]any{"push": map[string]string{"url": fields[0], "secret": secret}})
			configure(t, f, string(b))
		case "WAIT":
			_, id, _ := strings.Cut(rest, ", message_id ")
			if _, err := f.Press(t.Context(), fakebridge.Press{MessageID: id, UserID: fakebridge.AliceID,
				Button: "primary", Data: data}); err != nil {
				t.Error(err)
			}
		}
	}
	cfg := conf(f, w)
	cfg.Interactive = true
	return w, cfg
}

// TestConformanceInteractive is the interactive run: the PUSH line before the WAIT line names the message by its id,
// the press arrives by polling and as a signed push under the same id, and the check answers it.
func TestConformanceInteractive(t *testing.T) {
	f := startFake(t)
	w, cfg := interactive(t, f, "", nil)
	lines, failed := run(t, cfg)
	push := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "PUSH http://127.0.0.1:") })
	wait := slices.IndexFunc(lines, func(l string) bool {
		return strings.HasPrefix(l, `WAIT press: press a button of the message "muster bridge check: buttons" within `+
			`5m0s, message_id m2`)
	})
	if failed || push < 0 || wait != push+1 || len(strings.Fields(lines[push])) != 3 {
		t.Fatalf("failed %v, lines %q", failed, w.lines)
	}
	sameLines(t, slices.Delete(slices.Clone(lines), push, wait+1), slices.Concat(everyFeature[:17],
		[]string{"PASS press", "PASS push", "PASS answer"}, noGateway))
	answers := f.Answers()
	if len(answers) != 1 || answers[0].Bot != 2 || answers[0].EventType != "press" || answers[0].ShownAs != "ephemeral" ||
		answers[0].Text != "muster bridge check: answer" {
		t.Errorf("answers %+v", answers)
	}
}

// TestConformanceWrongPushSecret: a push signed with another secret fails push, though the press came by polling.
func TestConformanceWrongPushSecret(t *testing.T) {
	f := startFake(t)
	_, cfg := interactive(t, f, string(webhooks.NewSigningSecret()), nil)
	lines, failed := run(t, cfg)
	re := regexp.MustCompile(`^FAIL push: the push of event e\d+ has a signature that does not match the push secret$`)
	if !failed || !slices.Contains(lines, "PASS press") || !slices.ContainsFunc(lines, re.MatchString) {
		t.Fatalf("failed %v, lines %q", failed, lines)
	}
}

// TestConformancePushNeverArrives: a bridge that pushes nothing fails push once the wait for it ends.
func TestConformancePushNeverArrives(t *testing.T) {
	f := startFake(t)
	w, cfg := interactive(t, f, "", nil)
	on := w.on
	w.on = func(line string) {
		if !strings.HasPrefix(line, "PUSH ") {
			on(line)
		}
	}
	cfg.timer = firesAtOnce
	lines, failed := run(t, cfg)
	re := regexp.MustCompile(`^FAIL push: no push of event e\d+ reached the listener within 30s$`)
	if !failed || !slices.Contains(lines, "PASS press") || !slices.ContainsFunc(lines, re.MatchString) ||
		!slices.Contains(lines, "PASS answer") {
		t.Fatalf("failed %v, lines %q", failed, lines)
	}
}

// TestConformancePushOnly: a bridge that only pushes is pressed through the listener; a push secret given is not
// printed.
func TestConformancePushOnly(t *testing.T) {
	f := startFake(t)
	configure(t, f, `{"event_delivery":["push"]}`)
	given := webhooks.NewSigningSecret()
	_, cfg := interactive(t, f, string(given), nil)
	cfg.PushSecret = given
	lines, failed := run(t, cfg)
	push := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "PUSH ") })
	if failed || push < 0 || len(strings.Fields(lines[push])) != 2 || strings.Contains(strings.Join(lines, "\n"),
		string(given)) {
		t.Fatalf("failed %v, lines %q", failed, lines)
	}
	for _, want := range []string{"SKIP poll: the bridge does not offer poll", "PASS press", "PASS push",
		"PASS answer"} {
		if !slices.Contains(lines, want) {
			t.Errorf("no %q in %q", want, lines)
		}
	}
}

// TestConformancePushOnlyFailures: a listener that cannot listen fails press and push, and one that receives no press
// fails them once Wait passed, naming the pushes it refused.
func TestConformancePushOnlyFailures(t *testing.T) {
	f := startFake(t)
	configure(t, f, `{"event_delivery":["push"]}`)
	taken, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	cfg := conf(f, nil)
	cfg.Interactive, cfg.PushListen = true, taken.Addr().String()
	lines, failed := run(t, cfg)
	prefix := "the push listener cannot listen on " + taken.Addr().String() + ": "
	if !failed || !slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "FAIL press: "+prefix) }) ||
		!slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "FAIL push: "+prefix) }) {
		t.Fatalf("lines %q", lines)
	}

	cfg = conf(f, nil)
	cfg.Interactive, cfg.timer = true, firesAtOnce
	lines, failed = run(t, cfg)
	if !failed || !slices.Contains(lines, "FAIL press: no press of message m4 within 5m0s") ||
		!slices.Contains(lines, "FAIL push: the press step saw no press") {
		t.Fatalf("lines %q", lines)
	}

	// The summary of the pushes the listener refused, when Wait ends first and when pushGrace after the first refused
	// push does.
	l := newPushListener(webhooks.NewSigningSecret(), clock.Real{})
	l.record(pushAttempt{id: "e1", problem: "has a signature that does not match the push secret"})
	refused := "; the push listener refused 1 push, which has a signature that does not match the push secret"
	var asked []time.Duration
	cn := &conformance{cfg: ConformanceConfig{Wait: time.Minute, timer: firesFor(time.Minute, &asked)}, listener: l,
		buttonsID: "m2"}
	press := func(ev Event) bool { return ev.Type == TypePress && ev.MessageID == "m2" }
	if ev, why := cn.awaitByPush(t.Context(), "press of message m2", press); ev != nil ||
		why != "no press of message m2 within 1m0s"+refused {
		t.Errorf("press %+v, %q", ev, why)
	}
	cn.cfg.timer = firesFor(pushGrace, &asked)
	if ev, why := cn.awaitByPush(t.Context(), "press of message m2", press); ev != nil ||
		why != "no valid press of message m2 within 30s of the first refused push"+refused {
		t.Errorf("press %+v, %q", ev, why)
	}
	if !slices.Equal(asked, []time.Duration{time.Minute, pushGrace, time.Minute, pushGrace}) {
		t.Errorf("waits %v", asked)
	}
}

// TestConformancePushOnlyRefused: at the push listener of a bridge that only pushes, and pushes with another secret,
// the press step stops waiting pushGrace after the first refused push instead of at the end of Wait, and fails naming
// the refused pushes; push fails as it saw no press.
func TestConformancePushOnlyRefused(t *testing.T) {
	f := startFake(t)
	configure(t, f, `{"event_delivery":["push"]}`)
	_, cfg := interactive(t, f, string(webhooks.NewSigningSecret()), nil)
	var asked []time.Duration
	cfg.timer = firesFor(pushGrace, &asked)
	lines, failed := run(t, cfg)
	refused := `; the push listener refused (1 push, which|\d+ pushes, the last of which) has a signature that does not ` +
		`match the push secret$`
	press := regexp.MustCompile(`^FAIL press: no valid press of message m\d+ within 30s of the first refused push` +
		refused)
	push := regexp.MustCompile(`^FAIL push: the press step saw no press` + refused)
	if !failed || !slices.ContainsFunc(lines, press.MatchString) || !slices.ContainsFunc(lines, push.MatchString) ||
		lines[len(lines)-3] != "PASS answer" {
		t.Fatalf("failed %v, lines %q", failed, lines)
	}
	if !slices.Equal(asked, []time.Duration{ConformanceWait, pushGrace}) {
		t.Errorf("waits %v", asked)
	}
}

// firesAtOnce is a timer that has fired.
func firesAtOnce(time.Duration) (<-chan time.Time, func()) {
	ch := make(chan time.Time, 1)
	ch <- time.Time{}
	return ch, func() {}
}

// firesFor is a timer that fires at once for a wait of d and never for another, and adds every wait to asked.
func firesFor(d time.Duration, asked *[]time.Duration) func(time.Duration) (<-chan time.Time, func()) {
	return func(wait time.Duration) (<-chan time.Time, func()) {
		*asked = append(*asked, wait)
		if wait == d {
			return firesAtOnce(wait)
		}
		return make(chan time.Time), func() {}
	}
}

// TestConformancePressTimeout: without a press within Wait, polled on a manual clock in the role of the real clock,
// press fails and answer checks an unknown event id.
func TestConformancePressTimeout(t *testing.T) {
	f := startFake(t)
	configure(t, f, `{"event_delivery":["poll"]}`)
	manual := clock.NewManual(time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC))
	cfg := conf(f, nil)
	cfg.Interactive, cfg.Real, cfg.Wait, cfg.longPoll = true, manual, 3*time.Second, time.Nanosecond
	cfg.sleep = func(_ context.Context, d time.Duration) { manual.Advance(d) }
	lines, failed := run(t, cfg)
	if !failed || !slices.Contains(lines, "FAIL press: no press of message m2 within 3s") ||
		!slices.Contains(lines, "SKIP push: the bridge does not offer push") || lines[len(lines)-3] != "PASS answer" {
		t.Fatalf("lines %q", lines)
	}
}

// TestConformancePressDataChanged: a press whose data is none of the buttons' fails press, and is still answered.
func TestConformancePressDataChanged(t *testing.T) {
	f := startFake(t)
	configure(t, f, `{"event_delivery":["poll"]}`)
	changed := "changed"
	_, cfg := interactive(t, f, "", &changed)
	lines, failed := run(t, cfg)
	if !failed || !slices.Contains(lines, "FAIL press: the press of message m2 carries data that none of its "+
		"buttons has") || lines[len(lines)-3] != "PASS answer" || len(f.Answers()) != 1 {
		t.Fatalf("lines %q", lines)
	}
}

// TestConformanceInterrupted: a run whose context ends while it waits for a person fails the step and returns the
// end of the context.
func TestConformanceInterrupted(t *testing.T) {
	f := startFake(t)
	for _, mode := range []string{`["poll"]`, `["push"]`} {
		configure(t, f, `{"event_delivery":`+mode+`}`)
		ctx, cancel := context.WithCancel(t.Context())
		w := &lineWriter{on: func(line string) {
			if strings.HasPrefix(line, "WAIT ") {
				cancel()
			}
		}}
		cfg := conf(f, w)
		cfg.Interactive = true
		failed, err := RunConformance(ctx, cfg)
		cancel()
		if !failed || !errors.Is(err, context.Canceled) || w.lines[len(w.lines)-1] != "FAIL press: interrupted" {
			t.Fatalf("%s: failed %v, err %v, lines %q", mode, failed, err, w.lines)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if failed, err := RunConformance(ctx, conf(f, nil)); !failed || !errors.Is(err, context.Canceled) {
		t.Fatalf("a run interrupted before it started: %v %v", failed, err)
	}
	if _, err := RunConformance(t.Context(), ConformanceConfig{BaseURL: "ftp://x"}); !errors.Is(err, ErrBaseURL) {
		t.Fatalf("a bad base URL: %v", err)
	}
}

// TestConformanceKeepsSecrets is the secret half of C-22.FR-21: against a bridge whose problems echo the token and the
// push secret, no line, log line or error shows either.
func TestConformanceKeepsSecrets(t *testing.T) {
	echo := "token " + testToken + " push " + testPushSecret
	b := startStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/info" {
			answerJSON(http.StatusOK, "application/json", string(validInfo(t, nil)))(w, r)
			return
		}
		p, _ := json.Marshal(map[string]any{"class": "forbidden", "detail": echo + " " + r.Header.Get("Authorization"),
			"type": "urn:" + testToken})
		answerJSON(http.StatusForbidden, "application/problem+json", string(p))(w, r)
	})
	var log bytes.Buffer
	cfg := ConformanceConfig{BaseURL: b.srv.URL, Token: testToken, PushSecret: testPushSecret, Channel: "c",
		ForbiddenChannel: "f", Handle: "h", Log: logging.New(&log, logging.LevelInfo)}
	lines, failed := run(t, cfg)
	all := strings.Join(lines, "\n") + log.String()
	if !failed || len(lines) != 22 || !strings.Contains(all, "[redacted]") || strings.Contains(all, testToken) ||
		strings.Contains(all, testPushSecret) {
		t.Fatalf("lines %q, log %s", lines, log.String())
	}
	if !slices.Contains(lines, "FAIL answer: expected gone for an unknown event id; answered 403 forbidden: token "+
		"[redacted] push [redacted] Bearer [redacted]") {
		t.Errorf("lines %q", lines)
	}
}

// TestConformanceMasksEscapedSecrets: a token and a push secret that URL escaping changes are masked in their escaped
// forms too, in the message ids and the problems a bridge returns.
func TestConformanceMasksEscapedSecrets(t *testing.T) {
	const token = logging.Secret("brg/s3cr3t+token=77")
	forms := []string{string(token), url.PathEscape(string(token)), url.QueryEscape(string(token)), testPushSecret,
		url.QueryEscape(testPushSecret)}
	var posts atomic.Int32
	b := startStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/info":
			answerJSON(http.StatusOK, "application/json", string(validInfo(t, nil)))(w, r)
		case "/v1/messages":
			id := "m-" + url.QueryEscape(string(token))
			if posts.Add(1) == 2 {
				id = "m-" + url.QueryEscape(testPushSecret)
			}
			answerJSON(http.StatusCreated, "application/json", `{"message_id":"`+id+`","truncated":false,`+
				`"replayed":false}`)(w, r)
		default:
			p, _ := json.Marshal(map[string]any{"class": "forbidden", "detail": strings.Join(forms[1:], " ")})
			answerJSON(http.StatusForbidden, "application/problem+json", string(p))(w, r)
		}
	})
	lines, failed := run(t, ConformanceConfig{BaseURL: b.srv.URL, Token: token, PushSecret: testPushSecret,
		Channel: "c"})
	all := strings.Join(lines, "\n")
	if !failed || !slices.Contains(lines, "FAIL replayed_key: the second request with the same Idempotency-Key "+
		"created message m-[redacted] instead of returning m-[redacted]") ||
		!slices.Contains(lines, "FAIL channel_check: answered 403 forbidden: [redacted] [redacted] [redacted] "+
			"[redacted]") {
		t.Errorf("lines %q", lines)
	}
	for _, f := range forms {
		if strings.Contains(all, f) {
			t.Errorf("%q in %q", f, lines)
		}
	}
}

// signedPush is a push of body under id, signed with secret at at.
func signedPush(t *testing.T, secret logging.Secret, id string, at time.Time, body string) *http.Request {
	t.Helper()
	sig, err := webhooks.Sign([]logging.Secret{secret}, id, at, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/any", strings.NewReader(body))
	r.Header.Set(webhooks.HeaderID, id)
	r.Header.Set(webhooks.HeaderTimestamp, strconv.FormatInt(at.Unix(), 10))
	r.Header.Set(webhooks.HeaderSignature, sig)
	return r
}

// TestPushListener: the listener answers like bridgeEvent and keeps every push, the refused ones with why.
func TestPushListener(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	secret := webhooks.NewSigningSecret()
	l := newPushListener(secret, clock.NewManual(now))
	press := `{"id":"e1","type":"press","occurred_at":"2026-10-01T12:00:00Z","message_id":"m2",` +
		`"user":{"external_id":"u-alice","display_name":"Alice"},"data":"d1"}`
	serve := func(r *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		l.ServeHTTP(rec, r)
		return rec
	}
	unsigned := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(press))
	badSig := signedPush(t, secret, "e1", now, press)
	badSig.Header.Set(webhooks.HeaderSignature, "v1,AAAA")
	for _, tc := range []struct {
		name   string
		req    *http.Request
		status int
	}{
		{"GET", httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil), http.StatusMethodNotAllowed},
		{"unsigned", unsigned, http.StatusUnauthorized},
		{"wrong signature", badSig, http.StatusUnauthorized},
		{"stale", signedPush(t, secret, "e1", now.Add(-6*time.Minute), press), http.StatusUnauthorized},
		{"too large", signedPush(t, secret, "e1", now, strings.Repeat("x", MaxEventBytes+1)), http.StatusBadRequest},
		{"not an event", signedPush(t, secret, "e1", now, `{"id":"e1"}`), http.StatusBadRequest},
		{"id mismatch", signedPush(t, secret, "e9", now, press), http.StatusBadRequest},
		{"valid", signedPush(t, secret, "e1", now, press), http.StatusNoContent},
	} {
		if rec := serve(tc.req); rec.Code != tc.status {
			t.Errorf("%s = %d %s", tc.name, rec.Code, rec.Body)
		}
	}
	pressOf := func(id string) func(Event) bool {
		return func(ev Event) bool { return ev.Type == TypePress && ev.MessageID == id }
	}
	if ev := l.first(pressOf("m2")); ev == nil || ev.ID != "e1" || ev.Data != "d1" || l.first(pressOf("m1")) != nil {
		t.Errorf("press %+v", ev)
	}
	if a, ok := l.attempt("e1"); !ok || a.event == nil {
		t.Errorf("attempt %+v", a)
	}
	if a, ok := l.attempt("e9"); !ok || a.problem != "carries an event whose id is not its webhook-id" {
		t.Errorf("attempt %+v", a)
	}
	if _, ok := l.attempt("e5"); ok {
		t.Error("an attempt that never came")
	}
	if got := l.refusals(); got != "; the push listener refused 6 pushes, the last of which carries an event whose id "+
		"is not its webhook-id" {
		t.Errorf("refusals %q", got)
	}
	l = newPushListener(secret, clock.NewManual(now))
	if l.refusals() != "" {
		t.Error("refusals of none")
	}
	serve(signedPush(t, secret, "e1", now.Add(6*time.Minute), press))
	if got := l.refusals(); got != "; the push listener refused 1 push, which has a webhook-timestamp more than "+
		"5m0s from this machine's clock" {
		t.Errorf("refusals %q", got)
	}
	for range maxAttempts + 5 {
		serve(signedPush(t, secret, "e1", now, press))
	}
	if n := len(l.attempts); n != maxAttempts {
		t.Errorf("%d attempts kept", n)
	}
}

// TestValidPushSecret: a push secret is whsec_ followed by the base64 of a key of at least MinPushSecretBytes, as
// Standard Webhooks recommends; a shorter key is refused, a longer one accepted.
func TestValidPushSecret(t *testing.T) {
	key := func(n int) logging.Secret {
		return logging.Secret("whsec_" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xa5}, n)))
	}
	for s, want := range map[logging.Secret]bool{
		webhooks.NewSigningSecret(): true,
		key(24):                     true,
		key(64):                     true,
		key(65):                     true,
		key(23):                     false,
		"whsec_YQ==":                false,
		"whsec_":                    false,
		"whsec_not base64":          false,
		"YQ==":                      false,
		"":                          false,
	} {
		if ValidPushSecret(s) != want {
			t.Errorf("%q: %v", s, !want)
		}
	}
}

// gatewayLines are the lines of a run against the fake's gateway bot, whose only role is gateway, up to its gateway
// steps: the messenger's steps are skipped, poll and answer run.
var gatewayLines = []string{"PASS info", "ROLES gateway", "SKIP channel_check: " + notMessenger,
	"SKIP post: " + notMessenger, "SKIP replayed_key: " + notMessenger, "SKIP buttons: " + notMessenger,
	"SKIP edit: " + notMessenger, "SKIP thread_reply: " + notMessenger, "SKIP thread_ref: " + notMessenger,
	"SKIP forbidden_channel: " + notMessenger, "SKIP user_lookup: " + notMessenger,
	"SKIP direct_message: " + notMessenger, "SKIP direct_message_page: " + notMessenger,
	"SKIP structured_blocks: " + notMessenger, "SKIP edit_thread_reply: " + notMessenger, "SKIP delete: " + notMessenger, "PASS poll",
	"SKIP press: " + notMessenger, "SKIP push: " + notMessenger, "PASS answer"}

// gatewayConf is a run against the fake's gateway bot with the contact, without a channel.
func gatewayConf(f *fakebridge.Fake, out io.Writer) ConformanceConfig {
	return ConformanceConfig{BaseURL: f.URL(), Token: fakebridge.GatewayToken, Contact: "+10000000001", Out: out}
}

// TestConformanceGateway is C-22.FR-21 as revised and C-30.FR-2: against the gateway bot the run prints its roles,
// skips the messenger's steps without needing --channel, sends one notification to the contact with test action data
// of 64 bytes and the same request again, which must be replayed, and in an interactive run waits for the
// notification_acknowledged, which the fake sends when the notification is acknowledged, and answers it; every step
// passes. Without --contact both gateway steps are skipped; with --no-interactive the second is.
func TestConformanceGateway(t *testing.T) {
	f := startFake(t)
	w := &lineWriter{}
	w.on = func(line string) {
		if _, id, ok := strings.Cut(line, ", notification_id "); ok && strings.HasPrefix(line, "WAIT ") {
			if _, err := f.Acknowledge(t.Context(), fakebridge.Acknowledge{NotificationID: id}); err != nil {
				t.Error(err)
			}
		}
	}
	cfg := gatewayConf(f, w)
	cfg.Interactive = true
	lines, failed := run(t, cfg)
	wait := slices.IndexFunc(lines, func(l string) bool {
		return strings.HasPrefix(l, "WAIT notification_acknowledged: acknowledge the notification sent to the "+
			"contact within 5m0s, notification_id n1")
	})
	if failed || wait < 0 {
		t.Fatalf("failed %v, lines %q", failed, lines)
	}
	sameLines(t, slices.Delete(slices.Clone(lines), wait, wait+1), slices.Concat(gatewayLines,
		[]string{"PASS notification", "PASS notification_acknowledged"}))
	ns := f.Notifications()
	if len(ns) != 1 || ns[0].Contact != "+10000000001" || ns[0].Action == nil || len(ns[0].Action.Data) != 64 ||
		ns[0].Action.Label != checkNotificationLabel || ns[0].Text != checkNotification || ns[0].Language != "en" ||
		ns[0].Bot != 3 {
		t.Errorf("notifications %+v", ns)
	}
	answers := f.Answers()
	if len(answers) != 1 || answers[0].EventType != TypeNotificationAcknowledged ||
		answers[0].ShownAs != "notification" ||
		answers[0].Text != checkTitle+"notification_acknowledged" || answers[0].MessageID != "n1" {
		t.Errorf("answers %+v", answers)
	}

	cfg = gatewayConf(f, nil)
	cfg.Contact = ""
	lines, failed = run(t, cfg)
	sameLines(t, lines, slices.Concat(gatewayLines, []string{"SKIP notification: no --contact",
		"SKIP notification_acknowledged: no --contact"}))
	if failed {
		t.Fatal("failed without --contact")
	}
	lines, failed = run(t, gatewayConf(f, nil))
	sameLines(t, lines, slices.Concat(gatewayLines, []string{"PASS notification",
		"SKIP notification_acknowledged: --no-interactive"}))
	if failed || len(f.Notifications()) != 2 {
		t.Fatalf("failed %v, notifications %+v", failed, f.Notifications())
	}
}

// TestConformanceBothRoles: a bridge with both roles runs the messenger's steps and the gateway's, and a bridge in the
// role messenger needs --channel, whose absence ends the run after info with ErrChannelRequired, before any step of
// the messenger.
func TestConformanceBothRoles(t *testing.T) {
	f := startFake(t)
	configure(t, f, `{"token":"`+fakebridge.SecondToken+`","roles":["messenger","gateway"]}`)
	cfg := conf(f, nil)
	cfg.Contact = "+10000000001"
	lines, failed := run(t, cfg)
	want := slices.Concat([]string{"PASS info", "ROLES messenger gateway"}, everyFeature[2:20],
		[]string{"PASS notification", "SKIP notification_acknowledged: --no-interactive"})
	sameLines(t, lines, want)
	if failed {
		t.Fatal("failed")
	}
	w := &lineWriter{}
	cfg.Channel, cfg.Out = "", w
	failed, err := RunConformance(t.Context(), cfg)
	if !errors.Is(err, ErrChannelRequired) || failed {
		t.Fatalf("without --channel: failed %v, err %v", failed, err)
	}
	sameLines(t, w.lines, []string{"PASS info", "ROLES messenger gateway"})
}

// TestConformanceGatewayFailures: a sendNotification that fails, a replay that is not one, an acknowledgement with
// other data and none at all fail their steps, naming why.
func TestConformanceGatewayFailures(t *testing.T) {
	f := startFake(t)
	fault := func(t *testing.T, body string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.URL()+"/_fake/faults",
			strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		t.Cleanup(f.ResetFaults)
	}
	fault(t, `{"path":"/v1/notifications","status":403,"content_type":"application/problem+json",`+
		`"body":"{\"title\":\"Forbidden\",\"status\":403,\"class\":\"forbidden\",\"detail\":\"bad credentials\"}"}`)
	lines, failed := run(t, gatewayConf(f, nil))
	if !failed || !slices.Contains(lines, "FAIL notification: answered 403 forbidden: bad credentials") ||
		lines[len(lines)-1] != "SKIP notification_acknowledged: --no-interactive" {
		t.Fatalf("a refused notification: lines %q", lines)
	}
	f.ResetFaults()

	configure(t, f, `{"replays":false}`)
	lines, failed = run(t, gatewayConf(f, nil))
	re := regexp.MustCompile(`^FAIL notification: the second request with the same Idempotency-Key sent ` +
		`notification n\d+ instead of returning n\d+$`)
	if !failed || !slices.ContainsFunc(lines, re.MatchString) {
		t.Fatalf("replays off: lines %q", lines)
	}
	configure(t, f, `{"replays":true}`)

	cfg := gatewayConf(f, nil)
	cfg.Interactive = true
	cfg.Wait, cfg.longPoll, cfg.sleep = time.Second, time.Second, func(context.Context, time.Duration) {}
	lines, failed = run(t, cfg)
	if !failed || lines[len(lines)-1] != "FAIL notification_acknowledged: no notification_acknowledged of "+
		"notification n3 within 1s" {
		t.Fatalf("no acknowledgement: lines %q", lines)
	}

	// A stand-in gateway that acknowledges its notification with data that is not the action's.
	var sent atomic.Int32
	b := startStandIn(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/info":
			answerJSON(http.StatusOK, "application/json", string(validInfo(t, func(m map[string]any) {
				m["roles"], m["event_delivery"] = []string{"gateway"}, []string{"poll"}
			})))(w, r)
		case "/v1/notifications":
			answerJSON(http.StatusCreated, "application/json",
				fmt.Sprintf(`{"notification_id":"n-x","replayed":%t}`, sent.Add(1) > 1))(w, r)
		case "/v1/events":
			events := ""
			if sent.Load() > 0 {
				events = `{"id":"x1","type":"notification_acknowledged","occurred_at":"2026-11-07T12:00:00Z",` +
					`"notification_id":"n-x","data":"other"}`
			}
			answerJSON(http.StatusOK, "application/json", `{"events":[`+events+`],"next_cursor":"1"}`)(w, r)
		default:
			answerJSON(http.StatusNotFound, problemType, `{"title":"gone","class":"gone"}`)(w, r)
		}
	})
	cfg = ConformanceConfig{BaseURL: b.srv.URL, Token: testToken, Contact: "+10000000001", Interactive: true,
		longPoll: time.Second}
	lines, failed = run(t, cfg)
	if !failed || lines[len(lines)-1] != "FAIL notification_acknowledged: the notification_acknowledged of "+
		"notification n-x carries data that its action did not have" {
		t.Fatalf("other data: lines %q", lines)
	}
}

// TestConformanceGatewayPushOnly: against a gateway that only pushes, the interactive run opens the push listener for
// the notification_acknowledged, which arrives as a signed push, and answers it.
func TestConformanceGatewayPushOnly(t *testing.T) {
	f := startFake(t)
	configure(t, f, `{"event_delivery":["push"]}`)
	w := &lineWriter{}
	w.on = func(line string) {
		switch kind, rest, _ := strings.Cut(line, " "); kind {
		case "PUSH":
			fields := strings.Fields(rest)
			b, _ := json.Marshal(map[string]any{"push": map[string]string{"url": fields[0], "secret": fields[1]}})
			configure(t, f, string(b))
		case "WAIT":
			_, id, _ := strings.Cut(rest, ", notification_id ")
			if _, err := f.Acknowledge(t.Context(), fakebridge.Acknowledge{NotificationID: id}); err != nil {
				t.Error(err)
			}
		}
	}
	cfg := gatewayConf(f, w)
	cfg.Interactive = true
	lines, failed := run(t, cfg)
	push := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "PUSH http://127.0.0.1:") })
	if failed || push < 0 || lines[len(lines)-1] != "PASS notification_acknowledged" ||
		!slices.Contains(lines, "SKIP poll: the bridge does not offer poll") {
		t.Fatalf("failed %v, lines %q", failed, lines)
	}
}

func TestConformanceDirectPage(t *testing.T) {
	f := startFake(t)
	cfg := conf(f, nil)
	cfg.Real = clock.NewManual(time.Date(2026, 10, 1, 12, 34, 0, 0, time.UTC))
	lookup := func(body string) {
		t.Helper()
		if err := f.SetFault(fakeserver.Fault{Path: "/v1/users", Status: http.StatusOK, Body: body, Times: 1}); err != nil {
			t.Fatal(err)
		}
	}
	checkPage := func(m fakebridge.DirectMessage, buttons int) {
		t.Helper()
		if m.UserExternalID != fakebridge.AliceID {
			t.Error("the Page went to a different person than --handle alice")
		}
		if m.ChatID == "" || m.Layout == nil || len(m.Edits) != 1 || m.Edits[0].ChatId != m.ChatID || len(m.Buttons) != buttons {
			t.Fatalf("Page: %+v", m)
		}
		for _, button := range m.Buttons {
			if len(button.Data) != 64 {
				t.Fatal("the probe did not use the full button data allowance")
			}
		}
		for _, edit := range []bool{false, true} {
			body, layout := m.Body, *m.Layout
			status := gen.LayoutStatus{Key: gen.LayoutStatusKeyFiring, Word: "Firing"}
			notices := []string{"Page · critical", "Step 1 of the chain test · important", "Route test"}
			title := 2
			if edit {
				body, layout = m.Edits[0].Body, m.Edits[0].Layout
				status = gen.LayoutStatus{Key: gen.LayoutStatusKeyAcknowledged, Word: "Acknowledged"}
				notices = slices.Insert(notices, 1, "Acknowledged by Muster at 12:34")
				title++
			} else if buttons == 0 {
				notices = append(notices, "Open the Alert Group in Muster to acknowledge or snooze it.")
			}
			if layout.Number != 1 || layout.Title != checkTitle+"direct_message_page" || layout.Status != status ||
				!slices.Equal(layout.Notices, notices) || !slices.Equal(layout.Links, []gen.LayoutLink{{Label: "#1", Url: checkLink}}) ||
				layout.Order == nil || !slices.Equal(*layout.Order, []gen.LayoutBlock{"fields", "text", "labels", "alerts"}) ||
				layout.Fields == nil || len(layout.Fields) != 0 || layout.Labels == nil || len(layout.Labels) != 0 ||
				layout.Assignees == nil || len(layout.Assignees) != 0 || !layout.Owner.IsNull() || !layout.Alerts.IsNull() ||
				layout.Summary != "" || layout.Description != "" {
				t.Fatalf("Page layout, edit=%t: %+v", edit, layout)
			}
			want := slices.Insert(notices, title, checkTitle+`direct\_message\_page`, `\#1 <`+checkLink+">")
			if body != strings.Join(want, "  \n") || len([]rune(body)) > MinBodyLength {
				t.Fatalf("Page body, edit=%t: %q", edit, body)
			}
		}
	}
	caps := fakebridge.DefaultConfig().Capabilities
	caps.DirectMessages.Pages = new(true)
	caps.Buttons.MaxPerMessage, caps.Buttons.MaxPerRow = 2, 2
	raw, err := json.Marshal(caps)
	if err != nil {
		t.Fatal(err)
	}
	configure(t, f, `{"limits":{"max_body_length":500,"edit_max_age_seconds":null},"capabilities":`+string(raw)+`}`)
	const other = `"ITEMS":[{"external_id":"u-bob","display_name":"Bob","handle":"bob"}]`
	lookup(`{"items":[{"EXTERNAL_ID":"u-vera","external_id":"u-alice","display_name":"Alice","handle":"alice"}],` + other + `}`)
	lines, failed := run(t, cfg)
	want := slices.Clone(everyFeature)
	want[12] = "PASS direct_message_page"
	sameLines(t, lines, want)
	d := f.DirectMessages()
	if failed || len(d) != 2 {
		t.Fatalf("direct messages: %+v", d)
	}
	checkPage(d[1], 2)
	configure(t, f, `{"capabilities":{"direct_messages":{"bot_can_start":true,"pages":true}}}`)
	lookup(`{` + other + `,"items":[{"external_id":"u-alice","EXTERNAL_ID":"u-vera","display_name":"Alice","handle":"alice"}]}`)
	lines, failed = run(t, cfg)
	if failed || !slices.Contains(lines, "PASS direct_message_page") || len(f.DirectMessages()) != 4 {
		t.Fatalf("without buttons %v", lines)
	}
	checkPage(f.DirectMessages()[3], 0)
	configure(t, f, `{"capabilities":{"direct_messages":{"bot_can_start":false,"pages":true}}}`)
	lines, failed = run(t, cfg)
	if failed || !slices.Contains(lines, "SKIP direct_message_page: the bot cannot start a direct chat (bot_can_start is false)") || len(f.DirectMessages()) != 4 {
		t.Fatalf("without initiation %v", lines)
	}
}

func TestConformanceSkipsPageExtension(t *testing.T) {
	f := startFake(t)
	info := validInfo(t, set("capabilities.direct_messages", "Pages", true))
	if err := f.SetFault(fakeserver.Fault{Path: "/v1/info", Status: http.StatusOK, Body: string(info), Times: 1}); err != nil {
		t.Fatal(err)
	}
	lines, failed := run(t, conf(f, nil))
	sameLines(t, lines, everyFeature)
	if failed || len(f.DirectMessages()) != 1 {
		t.Fatal("expected only the Account link message")
	}
	for _, req := range f.Requests() {
		if req.Path == "/v1/direct-messages" && strings.Contains(req.Body, `"layout"`) {
			t.Fatal("the probe sent a Page to a bridge without pages")
		}
	}
}

func TestConformanceRefusesInvalidPage(t *testing.T) {
	f := startFake(t)
	configure(t, f, `{"capabilities":{"direct_messages":{"bot_can_start":true,"pages":true}}}`)
	for _, fault := range []fakeserver.Fault{
		{Path: "/v1/direct-messages", BodyContains: `"layout"`, Status: http.StatusCreated, Body: `{"message_id":"m","replayed":false}`},
		{Path: "/v1/direct-messages", BodyContains: `"layout"`, Status: http.StatusCreated, Body: `{"message_id":"m","CHAT_ID":"c","replayed":false}`},
		{Path: "/v1/direct-messages", BodyContains: `"layout"`, Status: http.StatusCreated, Body: `{"message_id":"m","chat_id":null,"CHAT_ID":"c","replayed":false}`},
		{Path: "/v1/direct-messages", BodyContains: `"layout"`, Status: http.StatusCreated, Body: `{"message_id":"m","chat_id":"c","REPLAYED":false}`},
		{Path: "/v1/direct-messages", BodyContains: `"layout"`, Status: http.StatusCreated, Body: `{"message_id":"m","chat_id":"c","replayed":true,"REPLAYED":false}`},
		{Path: "/v1/direct-messages", BodyContains: `"layout"`, Status: http.StatusCreated, Body: `{"message_id":"m","chat_id":"c","REPLAYED":false,"replayed":true}`},
		{Path: "/v1/direct-messages", BodyContains: `"layout"`, Status: http.StatusCreated, Body: `{"message_id":"m","chat_id":"c","replayed":true}`},
		{Path: "/v1/direct-messages/*", Status: http.StatusOK, Body: `{}`},
		{Path: "/v1/direct-messages/*", Status: http.StatusForbidden, Body: `{"detail":"private-user"}`, ContentType: "application/problem+json"},
	} {
		if fault.ContentType == "" {
			fault.ContentType = "application/json"
		}
		fault.Times = 1
		if err := f.SetFault(fault); err != nil {
			t.Fatal(err)
		}
		before := len(f.Requests())
		lines, failed := run(t, conf(f, nil))
		if !failed || !slices.Contains(lines, "PASS direct_message") || !slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "FAIL direct_message_page:") }) || strings.Contains(strings.Join(lines, " "), "private-user") {
			t.Fatalf("Page failure %d: %v", fault.Status, lines)
		}
		if fault.Status == http.StatusCreated {
			for _, req := range f.Requests()[before:] {
				if strings.HasPrefix(req.Path, "/v1/direct-messages/") {
					t.Fatalf("the probe edited a Page after an invalid send response: %s", fault.Body)
				}
			}
		}
	}
}

func TestConformanceProfileFlags(t *testing.T) {
	for mask := range 4 {
		blocks, edit := mask&1 != 0, mask&2 != 0
		t.Run(fmt.Sprintf("blocks=%t/edit=%t", blocks, edit), func(t *testing.T) {
			f := startFake(t)
			caps := fakebridge.DefaultConfig().Capabilities
			caps.StructuredBlocks, caps.EditThreadReplies = new(blocks), new(edit)
			raw, err := json.Marshal(caps)
			if err != nil {
				t.Fatal(err)
			}
			configure(t, f, `{"capabilities":`+string(raw)+`}`)
			lines, failed := run(t, conf(f, nil))
			want := slices.Clone(everyFeature)
			if blocks {
				want[13] = "PASS structured_blocks"
			}
			if edit {
				want[14] = "PASS edit_thread_reply"
			}
			sameLines(t, lines, want)
			if failed {
				t.Fatal("conformance failed")
			}
			m := f.Messages()[0]
			if len(m.Replies) != 2 || len(m.Replies[1].Edits) != 0 || (m.Replies[0].Input.Layout != nil) != blocks ||
				(len(m.Replies[0].Edits) == 1) != edit || (len(m.Edits) == 2) != blocks {
				t.Fatalf("conformance operations %+v", m)
			}
			if edit {
				got := m.Replies[0].Edits[0]
				if got.ChannelId != m.ChannelID || got.MessageId != m.ID || got.ThreadRef != m.Replies[0].ThreadRef ||
					(got.Layout != nil) != blocks {
					t.Fatalf("wrong reply edit %+v", got)
				}
			}
		})
	}
}

// A bridge can withdraw editing during a check. A declared edit without
// its handler is a failure. Neither case may create a replacement reply.
func TestConformanceReplyEditWithdrawal(t *testing.T) {
	for _, withdraw := range []bool{true, false} {
		f := startFake(t)
		origin, err := url.Parse(f.URL())
		if err != nil {
			t.Fatal(err)
		}
		proxy := httputil.NewSingleHostReverseProxy(origin)
		var checks, edits atomic.Int64
		advertised := string(validInfo(t, profileFlags(false, true)))
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/v1/info" && (checks.Add(1) == 1 || !withdraw):
				answerJSON(http.StatusOK, "application/json", advertised)(w, r)
			case strings.HasPrefix(r.URL.Path, "/v1/thread-replies/"):
				edits.Add(1)
				http.NotFound(w, r)
			default:
				proxy.ServeHTTP(w, r)
			}
		}))
		cfg := conf(f, nil)
		cfg.BaseURL = srv.URL
		lines, failed := run(t, cfg)
		srv.Close()
		if len(f.Messages()[0].Replies) != 2 {
			t.Fatal("unexpected replacement")
		}
		if withdraw {
			if failed || edits.Load() != 0 || !slices.Contains(lines, "SKIP edit_thread_reply: the bridge no longer offers edit_thread_replies") {
				t.Fatalf("withdrawn: %v", lines)
			}
		} else if !failed || edits.Load() != 1 || !strings.Contains(strings.Join(lines, "\n"), "FAIL edit_thread_reply:") {
			t.Fatalf("missing handler: %v", lines)
		}
	}
}

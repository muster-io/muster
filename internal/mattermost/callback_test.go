// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package mattermost_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/accountlinks"
	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/keyring"
	kdb "github.com/muster-io/muster/internal/keyring/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/requestlog"
)

// The fixtures of the callback: Connection 3, whose Destinations 31 and 32 post into ch-alerts and ch-alerts-prod;
// Alert Group A posted as post-a in ch-alerts, Alert Group B as post-b, and post-c in ch-alerts-prod; the Reminders
// reply-a of Alert Group A and reply-b of Alert Group B in the Threads of post-a and post-b.
const (
	groupA = "AG0000000000A1"
	groupB = "AG0000000000B1"
	postA  = "post-a"
	postB  = "post-b"
	postC  = "post-c"
	replyA = "reply-a"
	replyB = "reply-b"
)

var (
	press0  = time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	connID  = int64(3)
	destA   = delivery.Destination{ID: 31, PublicID: "DS0000000000D1", Type: delivery.TypeMattermost, Connection: &connID}
	destB   = delivery.Destination{ID: 32, PublicID: "DS0000000000D2", Type: delivery.TypeMattermost, Connection: &connID}
	roles   = auth.Roles{"responder": {groups.PermissionAcknowledge, groups.PermissionResolve, groups.PermissionSnooze}}
	bobUser = accountlinks.User{ID: 7, PublicID: "SR0000000000B1", Login: "bob", Name: "Bob", Role: "responder",
		Status: accountlinks.StatusActive}
)

// keyState keeps keyring_state in memory.
type keyState struct {
	keyring.Store
	row *kdb.GetKeyringStateRow
}

func (s *keyState) GetKeyringState(context.Context) (kdb.GetKeyringStateRow, error) {
	if s.row == nil {
		return kdb.GetKeyringStateRow{}, pgx.ErrNoRows
	}
	return *s.row, nil
}

func (s *keyState) CreateKeyringState(_ context.Context, p kdb.CreateKeyringStateParams) (int64, error) {
	s.row = &kdb.GetKeyringStateRow{ActiveKeyID: p.ActiveKeyID, CanaryKeyID: p.ActiveKeyID,
		CanaryCiphertext: p.CanaryCiphertext}
	return 1, nil
}

func openKeyring(t *testing.T) *keyring.Keyring {
	t.Helper()
	return openKeyringOf(t, 'b')
}

// openKeyringOf is an opened Keyring of one key of each material of ms, the first active.
func openKeyringOf(t *testing.T, ms ...byte) *keyring.Keyring {
	t.Helper()
	keys := make([][]byte, 0, len(ms))
	for _, m := range ms {
		keys = append(keys, bytes.Repeat([]byte{m}, keyring.KeySize))
	}
	k, err := keyring.New(keys, false)
	if err != nil {
		t.Fatal(err)
	}
	st, err := k.Establish(t.Context(), &keyState{}, press0)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Open(t.Context(), logging.New(&bytes.Buffer{}, logging.LevelInfo), st); err != nil {
		t.Fatal(err)
	}
	return k
}

type fakeConnections struct {
	conn mattermost.Connection
	err  error
}

func (f *fakeConnections) Connection(_ context.Context, publicID string) (mattermost.Connection, error) {
	if f.err != nil {
		return mattermost.Connection{}, f.err
	}
	if publicID != f.conn.PublicID {
		return mattermost.Connection{}, mattermost.ErrNoConnection
	}
	return f.conn, nil
}

type bindingKey struct {
	conn        int64
	group, post string
}

// postKey is a post in a channel.
type postKey struct{ post, channel string }

type fakeBindings struct {
	directChat, directPost string
	bound                  map[bindingKey]delivery.Binding
	replies                map[bindingKey]delivery.Binding
	posts                  map[postKey]delivery.Destination
	err, postErr           error
	// tests are the Destinations whose test messages may be pressed, by public_id and channel.
	tests   map[postKey]delivery.Destination
	testErr error
}

func (f *fakeBindings) PressBinding(_ context.Context, conn int64, group, post string) (delivery.Binding, error) {
	if f.err != nil {
		return delivery.Binding{}, f.err
	}
	b, ok := f.bound[bindingKey{conn, group, post}]
	if !ok {
		return delivery.Binding{}, delivery.ErrNotBound
	}
	return b, nil
}

func (f *fakeBindings) ReplyBinding(_ context.Context, conn int64, group, post string) (delivery.Binding, error) {
	if f.err != nil {
		return delivery.Binding{}, f.err
	}
	b, ok := f.replies[bindingKey{conn, group, post}]
	if !ok {
		return delivery.Binding{}, delivery.ErrNotBound
	}
	return b, nil
}

func (f *fakeBindings) PostDestination(_ context.Context, conn int64, post, channel string) (delivery.Destination,
	bool, error) {
	if f.postErr != nil {
		return delivery.Destination{}, false, f.postErr
	}
	d, ok := f.posts[postKey{post, channel}]
	return d, ok && conn == connID, nil
}

type fakeLinks struct {
	users map[string]accountlinks.User
	space string
	err   error
}

func (f *fakeLinks) Lookup(_ context.Context, space, external string) (accountlinks.User, error) {
	f.space = space
	if f.err != nil {
		return accountlinks.User{}, f.err
	}
	u, ok := f.users[external]
	if !ok {
		return accountlinks.User{}, accountlinks.ErrNotLinked
	}
	return u, nil
}

// dispatched is a Command the callback ran.
type dispatched struct {
	command, group string
	caller         groups.Caller
	end            *groups.SnoozeEnd
	note           *string
}

type fakeCommands struct {
	calls  []dispatched
	result groups.Result
	err    error
	panics bool
}

func (f *fakeCommands) run(d dispatched) (groups.Result, error) {
	f.calls = append(f.calls, d)
	if f.panics {
		panic("token xoxb-secret")
	}
	return f.result, f.err
}

func (f *fakeCommands) Acknowledge(_ context.Context, c groups.Caller, id string) (groups.Result, error) {
	return f.run(dispatched{command: "acknowledge", group: id, caller: c})
}

func (f *fakeCommands) Unacknowledge(_ context.Context, c groups.Caller, id string) (groups.Result, error) {
	return f.run(dispatched{command: "unacknowledge", group: id, caller: c})
}

func (f *fakeCommands) Resolve(_ context.Context, c groups.Caller, id string, note *string) (groups.Result, error) {
	return f.run(dispatched{command: "resolve", group: id, caller: c, note: note})
}

func (f *fakeCommands) Snooze(_ context.Context, c groups.Caller, id string, end groups.SnoozeEnd) (groups.Result,
	error) {
	return f.run(dispatched{command: "snooze", group: id, caller: c, end: &end})
}

func (f *fakeCommands) Unsnooze(_ context.Context, c groups.Caller, id string) (groups.Result, error) {
	return f.run(dispatched{command: "unsnooze", group: id, caller: c})
}

func (f *fakeCommands) AnswerReminder(_ context.Context, c groups.Caller, id string) (groups.Result, error) {
	return f.run(dispatched{command: "still_on_it", group: id, caller: c})
}

type callbackEnv struct {
	fake     *fakemattermost.Fake
	keys     *keyring.Keyring
	conns    *fakeConnections
	bindings *fakeBindings
	links    *fakeLinks
	commands *fakeCommands
	log      *bytes.Buffer
	cfg      mattermost.CallbackConfig
	business *clock.Manual
	// admin is whether the fake's bot has the system admin role, with which its ephemeral posts are made (F-063).
	admin bool
	// recorder, when set, gets the Request log records of the callback wrapped by requestlog.Inbound; answered is the
	// body of the last answer.
	recorder requestlog.InboundRecorder
	answered string
}

func newCallback(t *testing.T) *callbackEnv {
	t.Helper()
	f := startFake(t)
	c := newClient(t, f.URL(), nil)
	e := &callbackEnv{fake: f, keys: openKeyring(t),
		conns: &fakeConnections{conn: mattermost.Connection{ID: connID, PublicID: connectionPublicID, Client: c}},
		bindings: &fakeBindings{
			bound: map[bindingKey]delivery.Binding{
				{connID, groupA, postA}: {Destination: destA, ChannelID: fakemattermost.ChannelAlerts, Language: "en",
					SnoozeSeconds: []int64{3600, 14400}, AlertGroup: 101},
				{connID, groupB, postB}: {Destination: destA, ChannelID: fakemattermost.ChannelAlerts, Language: "ru",
					SnoozeSeconds: []int64{3600}},
			},
			replies: map[bindingKey]delivery.Binding{
				{connID, groupA, replyA}: {Destination: destA, ChannelID: fakemattermost.ChannelAlerts,
					RootMessageID: postA, Language: "en", SnoozeSeconds: []int64{3600, 14400}},
				{connID, groupB, replyB}: {Destination: destA, ChannelID: fakemattermost.ChannelAlerts,
					RootMessageID: postB, Language: "ru", SnoozeSeconds: []int64{3600}},
			},
			posts: map[postKey]delivery.Destination{{postA, fakemattermost.ChannelAlerts}: destA,
				{postB, fakemattermost.ChannelAlerts}: destA, {postC, fakemattermost.ChannelAlertsProd}: destB},
		},
		links:    &fakeLinks{users: map[string]accountlinks.User{fakemattermost.BobUserID: bobUser}},
		commands: &fakeCommands{result: groups.Result{Outcome: groups.OutcomeDone}},
		log:      &bytes.Buffer{}, business: clock.NewManual(press0)}
	e.cfg = mattermost.CallbackConfig{Connections: e.conns, Bindings: e.bindings, Links: e.links,
		Commands: e.commands, Roles: roles, Keys: e.keys,
		Path:     deliverytest.Unlimited(1, clock.Clocks{Business: e.business, Real: clock.NewManual(press0)}),
		Business: e.business, PublicURL: "http://localhost:8080/", Log: logging.New(e.log, logging.LevelInfo)}
	return e
}

// newCallbackAs is newCallback with the fake's bot a system admin when admin is true, and a Member otherwise.
func newCallbackAs(t *testing.T, admin bool) *callbackEnv {
	t.Helper()
	e := newCallback(t)
	e.admin = admin
	e.fake.SetBotSystemAdmin(admin)
	return e
}

// bots runs test once with a bot that has the system admin role and once with a Member bot (D284).
func bots(t *testing.T, test func(t *testing.T, e *callbackEnv)) {
	t.Helper()
	for _, admin := range []bool{true, false} {
		t.Run(map[bool]string{true: "admin bot", false: "member bot"}[admin], func(t *testing.T) {
			test(t, newCallbackAs(t, admin))
		})
	}
}

// ephemeralCalls are the calls of POST /api/v4/posts/ephemeral the fake received, and how it answered them.
func (e *callbackEnv) ephemeralCalls() []int {
	var out []int
	for _, r := range e.fake.Requests() {
		if r.Method == http.MethodPost && r.Path == "/api/v4/posts/ephemeral" {
			out = append(out, r.Status)
		}
	}
	return out
}

// action is a signed action id of the Root message of group.
func (e *callbackEnv) action(t *testing.T, s buttons.Subject, group, command string, arg int) (string, string) {
	t.Helper()
	id, kid, err := buttons.Sign(e.keys, buttons.Action{Subject: s, PublicID: group, Command: command, Argument: arg})
	if err != nil {
		t.Fatal(err)
	}
	return id, kid
}

// body is a MattermostActionRequest as the Mattermost server sends it, with the callback secret of the button action
// that the key keyID signed in a post of the Connection, none when that key is not in the Keyring.
func (e *callbackEnv) body(user, channel, post, action, keyID string) string {
	secret, _ := mattermost.CallbackSecret(e.keys, keyID, connectionPublicID, action)
	return bodyWith(user, channel, post, action, keyID, secret)
}

// press sends a request to the callback of connection, as mounted on the callback mux, checks the answer that every
// request gets — 200 with a JSON object that is either {} or carries only ephemeral_text with skip_slack_parsing,
// never update (C-13.AC-14) — and returns its ephemeral_text.
func (e *callbackEnv) press(t *testing.T, method, connection, payload string) string {
	t.Helper()
	mux := http.NewServeMux()
	h := mattermost.NewCallback(e.cfg)
	if e.recorder != nil {
		h = requestlog.Inbound(e.recorder, clock.NewManual(press0), requestlog.OperationPress, h)
	}
	mux.Handle(mattermost.CallbackPattern, h)
	req := httptest.NewRequestWithContext(t.Context(), method, mattermost.CallbackPath+connection,
		strings.NewReader(payload))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	e.answered = rec.Body.String()
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("answer %d %q %v, want 200 JSON", rec.Code, rec.Body.String(), rec.Header())
	}
	if rec.Body.String() == "{}" {
		return ""
	}
	var a mattermost.PressAnswer
	dec := json.NewDecoder(strings.NewReader(rec.Body.String()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil || a.EphemeralText == "" || !a.SkipSlackParsing {
		t.Fatalf("answer %q (%v), want {} or ephemeral_text with skip_slack_parsing", rec.Body.String(), err)
	}
	return a.EphemeralText
}

// pressAs presses the button command of group on post in channel as user and returns the answer's ephemeral_text.
func (e *callbackEnv) pressAs(t *testing.T, user, channel, post, group, command string, arg int) string {
	t.Helper()
	id, kid := e.action(t, buttons.SubjectRoot, group, command, arg)
	return e.press(t, http.MethodPost, connectionPublicID, e.body(user, channel, post, id, kid))
}

// last is the last mattermost_press line.
func (e *callbackEnv) last(t *testing.T) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(e.log.String()), "\n")
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &m); err != nil || m["event"] != "mattermost_press" {
		t.Fatalf("last line %q: %v", lines[len(lines)-1], err)
	}
	return m
}

func (e *callbackEnv) expectLine(t *testing.T, group, command, outcome string) map[string]any {
	t.Helper()
	m := e.last(t)
	if m["level"] != "INFO" || m["group"] != group || m["command"] != command || m["outcome"] != outcome {
		t.Errorf("line %v, want group %q, command %q, outcome %q", m, group, command, outcome)
	}
	return m
}

// expectAnswer checks that the callback's answer carries the ephemeral_text want, "" for none.
func expectAnswer(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("ephemeral_text %q, want %q", got, want)
	}
}

// expectAnswered checks that the person who pressed read message exactly once more (D284): with an admin bot as an
// ephemeral post in the channel view of channel and an empty answer, logged as ephemeral_post; with a Member bot,
// whose ephemeral post the fake refuses with 403, as the answer's ephemeral_text (got), logged as ephemeral_text
// without an error.
func (e *callbackEnv) expectAnswered(t *testing.T, got, user, channel, message string) {
	t.Helper()
	e.expectAnsweredIn(t, got, user, channel, "", message)
}

// expectAnsweredIn is expectAnswered for an answer whose ephemeral post has the root_id root: in the Thread of the
// Root message root for a press on a Reminder, in the channel view for an empty one.
func (e *callbackEnv) expectAnsweredIn(t *testing.T, got, user, channel, root, message string) {
	t.Helper()
	calls := e.ephemeralCalls()
	eph := e.fake.Ephemeral()
	if len(calls) == 0 {
		t.Fatalf("no ephemeral post was tried")
	}
	m := e.last(t)
	if m["error"] != nil {
		t.Errorf("an answered press logged the error %v", m["error"])
	}
	if !e.admin {
		expectAnswer(t, got, message)
		if calls[len(calls)-1] != http.StatusForbidden || len(eph) != 0 || m["answer"] != "ephemeral_text" {
			t.Errorf("calls %v, ephemeral posts %+v, line %v", calls, eph, m)
		}
		return
	}
	expectAnswer(t, got, "")
	if calls[len(calls)-1] != http.StatusCreated || len(eph) != len(calls) || m["answer"] != "ephemeral_post" {
		t.Fatalf("calls %v, ephemeral posts %+v, line %v", calls, eph, m)
	}
	last := eph[len(eph)-1]
	shown := map[bool]string{true: fakemattermost.ShownInChannel, false: fakemattermost.ShownInThread}[root == ""]
	if last.UserID != user || last.ChannelID != channel || last.RootID != root || last.ShownIn != shown ||
		last.Message != message {
		t.Errorf("ephemeral %+v, want %q to %s in %s", last, message, user, channel)
	}
}

// expectUnanswered checks that a request got an empty answer and no ephemeral post was tried since before of them.
func (e *callbackEnv) expectUnanswered(t *testing.T, got string, before int) {
	t.Helper()
	expectAnswer(t, got, "")
	if calls := e.ephemeralCalls(); len(calls) != before {
		t.Errorf("ephemeral posts tried %v, want %d", calls, before)
	}
	if m := e.last(t); m["answer"] != nil {
		t.Errorf("line %v", m)
	}
}

// tamper changes the end of an action id.
func tamper(id string) string {
	if strings.HasSuffix(id, "AA") {
		return id[:len(id)-2] + "BB"
	}
	return id[:len(id)-2] + "AA"
}

const (
	textNotVerified = "This button could not be verified; nothing was changed."
	textNotLinked   = "Your Mattermost account is not linked to Muster. Link it in your profile: " +
		"http://localhost:8080/profile"
)

// TestPressRunsCommand is C-13.FR-4 and AC-14: a press from a linked Responder runs the Command as that User with the
// Transport mattermost — a Snooze for the pressed duration of the Route — answers {} and sends nothing else.
func TestPressRunsCommand(t *testing.T) {
	e := newCallbackAs(t, true)
	for _, c := range []struct {
		command string
		arg     int
	}{{buttons.CommandAcknowledge, 0}, {buttons.CommandUnacknowledge, 0}, {buttons.CommandResolve, 0},
		{buttons.CommandUnsnooze, 0}, {buttons.CommandSnooze, 1}} {
		e.expectUnanswered(t, e.pressAs(t, fakemattermost.BobUserID, fakemattermost.ChannelAlerts, postA, groupA,
			c.command, c.arg), 0)
		d := e.commands.calls[len(e.commands.calls)-1]
		if d.command != c.command || d.group != groupA || d.caller.Actor != audit.User(7, "SR0000000000B1") ||
			d.caller.Transport != audit.TransportMattermost ||
			!slices.Equal(d.caller.Permissions, roles.Permissions("responder")) || d.note != nil {
			t.Errorf("%s dispatched %+v", c.command, d)
		}
		e.expectLine(t, groupA, c.command, "done")
	}
	if len(e.commands.calls) != 5 || e.links.space != "mattermost:3" {
		t.Fatalf("calls %+v in %s", e.commands.calls, e.links.space)
	}
	if end := e.commands.calls[4].end; end == nil || end.NoEnd || end.Until == nil ||
		!end.Until.Equal(press0.Add(4*time.Hour)) {
		t.Errorf("the Snooze end %+v, want 4 h after the press", end)
	}
	e.commands.result = groups.Result{Outcome: groups.OutcomeUnchanged}
	e.expectUnanswered(t, e.pressAs(t, fakemattermost.BobUserID, fakemattermost.ChannelAlerts, postA, groupA,
		buttons.CommandAcknowledge, 0), 0)
	e.expectLine(t, groupA, buttons.CommandAcknowledge, "unchanged")
	if len(e.fake.Requests()) != 0 || strings.Contains(e.log.String(), `"error"`) {
		t.Errorf("requests %+v, log %s", e.fake.Requests(), e.log)
	}
}

// TestPressSnoozePresets is C-10.FR-18 and C-10.AC-23 at the callback: a press on "Until tomorrow" or "Until {day}"
// from a linked Responder runs a Snooze with that Snooze preset and no time zone — the dispatcher takes the User's
// profile time zone, else the Organization's — as that User with the Transport mattermost, and answers {}; on a Root
// message whose Route lost its Snooze durations after it was published, it changes nothing and is answered "This
// button could not be verified; nothing was changed."; on a test message, "This is a test message; nothing was
// changed".
func TestPressSnoozePresets(t *testing.T) {
	bots(t, func(t *testing.T, e *callbackEnv) {
		alerts := fakemattermost.ChannelAlerts
		for _, c := range []struct {
			arg    int
			preset groups.SnoozePreset
		}{{buttons.ArgumentTomorrow, groups.PresetTomorrow}, {buttons.ArgumentWeekStart, groups.PresetWeekStart}} {
			n := len(e.ephemeralCalls())
			e.expectUnanswered(t, e.pressAs(t, fakemattermost.BobUserID, alerts, postA, groupA, buttons.CommandSnooze,
				c.arg), n)
			d := e.commands.calls[len(e.commands.calls)-1]
			if d.command != buttons.CommandSnooze || d.group != groupA || d.caller.Actor != audit.User(7,
				"SR0000000000B1") || d.caller.Transport != audit.TransportMattermost ||
				!slices.Equal(d.caller.Permissions, roles.Permissions("responder")) || d.end == nil ||
				d.end.Preset != c.preset || d.end.TimeZone != nil || d.end.Until != nil || d.end.NoEnd {
				t.Errorf("preset %d dispatched %+v, the end %+v", c.arg, d, d.end)
			}
			e.expectLine(t, groupA, buttons.CommandSnooze, "done")
		}
		calls := len(e.commands.calls)
		key := bindingKey{connID, groupA, postA}
		b := e.bindings.bound[key]
		b.SnoozeSeconds = nil
		e.bindings.bound[key] = b
		for _, arg := range []int{buttons.ArgumentTomorrow, buttons.ArgumentWeekStart} {
			e.expectAnswered(t, e.pressAs(t, fakemattermost.BobUserID, alerts, postA, groupA, buttons.CommandSnooze,
				arg), fakemattermost.BobUserID, alerts, textNotVerified)
			e.expectLine(t, groupA, buttons.CommandSnooze, "not_verified")
		}
		if len(e.commands.calls) != calls {
			t.Errorf("a preset without durations ran %+v", e.commands.calls[calls:])
		}
		e.bindings.tests = map[postKey]delivery.Destination{{destA.PublicID, alerts}: destA}
		id, kid := e.action(t, buttons.SubjectTest, destA.PublicID, buttons.CommandSnooze, buttons.ArgumentWeekStart)
		text := e.press(t, http.MethodPost, connectionPublicID, e.testBody(fakemattermost.BobUserID, alerts, id, kid, ""))
		want := "This is a test message; nothing was changed"
		if eph := e.fake.Ephemeral(); e.admin && (text != "" || eph[len(eph)-1].Message != want) ||
			!e.admin && text != want {
			t.Errorf("a preset of a test message: answer %q, ephemeral %+v", text, eph)
		}
		if l := e.last(t); l["outcome"] != "test" || l["command"] != buttons.CommandSnooze ||
			len(e.commands.calls) != calls {
			t.Errorf("a preset of a test message: %v, %+v", l, e.commands.calls[calls:])
		}
	})
}

// TestPressRefusals is C-13.AC-4 and C-18.FR-8: an account without an Account link, a disabled User, a User without
// the Permission and a refused Command change nothing more and are answered once each, in the language of the Route:
// in the channel view with an admin bot, in the answer's ephemeral_text with a Member bot (D284).
func TestPressRefusals(t *testing.T) {
	bots(t, func(t *testing.T, e *callbackEnv) {
		e.expectAnswered(t, e.pressAs(t, fakemattermost.AliceUserID, fakemattermost.ChannelAlerts, postA, groupA,
			buttons.CommandAcknowledge, 0), fakemattermost.AliceUserID, fakemattermost.ChannelAlerts, textNotLinked)
		e.expectLine(t, groupA, buttons.CommandAcknowledge, "not_linked")
		if len(e.commands.calls) != 0 {
			t.Fatalf("an unlinked press ran %+v", e.commands.calls)
		}
		e.expectAnswered(t, e.pressAs(t, fakemattermost.AliceUserID, fakemattermost.ChannelAlerts, postB, groupB,
			buttons.CommandAcknowledge, 0), fakemattermost.AliceUserID, fakemattermost.ChannelAlerts,
			"Ваша учётная запись Mattermost не связана с Muster. Свяжите её в профиле: http://localhost:8080/profile")

		disabled := bobUser
		disabled.Status = accountlinks.StatusDisabled
		e.links.users[fakemattermost.BobUserID] = disabled
		e.expectAnswered(t, e.pressAs(t, fakemattermost.BobUserID, fakemattermost.ChannelAlerts, postA, groupA,
			buttons.CommandResolve, 0), fakemattermost.BobUserID, fakemattermost.ChannelAlerts,
			"Your Muster account is disabled")
		e.expectLine(t, groupA, buttons.CommandResolve, "disabled")
		if len(e.commands.calls) != 0 {
			t.Fatalf("a disabled User's press ran %+v", e.commands.calls)
		}
		e.links.users[fakemattermost.BobUserID] = bobUser

		for _, c := range []struct {
			err     error
			text    string
			outcome string
		}{
			{&groups.ForbiddenError{Permission: groups.PermissionResolve}, "You are not permitted to do this",
				"forbidden"},
			{&groups.RefusedError{Code: groups.CodeAlreadyResolved, Message: "already resolved"}, "Already resolved.",
				"refused"},
			// An attached Alert Group refuses it in the language of the Route (C-37.FR-9).
			{&groups.RefusedError{Code: groups.CodeAlertGroupAttached, Number: 1288,
				Related: &groups.GroupRef{PublicID: groupB, Number: 1287}, Message: "#1288 follows #1287"},
				"#1288 follows #1287; act on #1287, or detach it first", "refused"},
		} {
			e.commands.err = c.err
			e.expectAnswered(t, e.pressAs(t, fakemattermost.BobUserID, fakemattermost.ChannelAlerts, postA, groupA,
				buttons.CommandResolve, 0), fakemattermost.BobUserID, fakemattermost.ChannelAlerts, c.text)
			e.expectLine(t, groupA, buttons.CommandResolve, c.outcome)
		}
		for _, fail := range []func(){
			func() { e.commands.err = errors.New("the database is down") },
			func() { e.commands.err, e.links.err = nil, errors.New("the database is down") },
		} {
			fail()
			got := e.pressAs(t, fakemattermost.BobUserID, fakemattermost.ChannelAlerts, postA, groupA,
				buttons.CommandResolve, 0)
			m := e.expectLine(t, groupA, buttons.CommandResolve, "failed")
			if m["error"] != "the database is down" ||
				m["answer"] != map[bool]string{true: "ephemeral_post", false: "ephemeral_text"}[e.admin] {
				t.Errorf("line %v", m)
			}
			want := map[bool]string{true: "", false: "Muster could not run this command; nothing was changed."}
			expectAnswer(t, got, want[e.admin])
		}
	})
}

// TestPressAnswersTheFollowers is C-37.FR-11 and C-37.AC-8 at the callback: a press whose Command attached Alert
// Groups followed is answered privately with how many, in the language of the Route — "Acknowledged #1287 and 1
// attached Alert Group", the Russian plural on a Russian Route, "Took over" for a Takeover — while one that none
// followed stays unanswered, its edited Root message showing it; a refusal of an attached Alert Group is answered in the
// language of the Route.
func TestPressAnswersTheFollowers(t *testing.T) {
	bots(t, func(t *testing.T, e *callbackEnv) {
		alerts := fakemattermost.ChannelAlerts
		e.commands.result = groups.Result{Outcome: groups.OutcomeDone, Group: groups.View{Number: 1287}, Attached: 1}
		e.expectAnswered(t, e.pressAs(t, fakemattermost.BobUserID, alerts, postA, groupA, buttons.CommandAcknowledge,
			0), fakemattermost.BobUserID, alerts, "Acknowledged #1287 and 1 attached Alert Group")
		e.expectLine(t, groupA, buttons.CommandAcknowledge, "done")
		e.commands.result.Attached, e.commands.result.Takeover = 2, true
		e.expectAnswered(t, e.pressAs(t, fakemattermost.BobUserID, alerts, postA, groupA, buttons.CommandAcknowledge,
			0), fakemattermost.BobUserID, alerts, "Took over #1287 and 2 attached Alert Groups")
		e.commands.result.Attached, e.commands.result.Takeover = 5, false
		e.expectAnswered(t, e.pressAs(t, fakemattermost.BobUserID, alerts, postB, groupB, buttons.CommandResolve, 0),
			fakemattermost.BobUserID, alerts, "Закрыты: #1287 и 5 присоединённых групп алертов")
		e.commands.result.Attached = 0
		n := len(e.ephemeralCalls())
		e.expectUnanswered(t, e.pressAs(t, fakemattermost.BobUserID, alerts, postA, groupA, buttons.CommandAcknowledge,
			0), n)
		e.commands.err = &groups.RefusedError{Code: groups.CodeAlertGroupAttached, Number: 1288,
			Related: &groups.GroupRef{Number: 1287}, Message: "#1288 follows #1287"}
		e.expectAnswered(t, e.pressAs(t, fakemattermost.BobUserID, alerts, postB, groupB, buttons.CommandResolve, 0),
			fakemattermost.BobUserID, alerts, "#1288 следует за #1287: действуйте в #1287 или сначала отсоедините её")
		e.expectLine(t, groupB, buttons.CommandResolve, "refused")
	})
}

// TestPressNotVerified is C-13.AC-2 and AC-11: a changed action id, an action id of one Alert Group with the post of
// another, a Thread reply's button and a Snooze duration the Route no longer has change nothing and are answered
// "This button could not be verified; nothing was changed." — but only on a post Muster delivered to a Destination of
// the Connection in the channel of the press, so that a forged callback makes the bot post nowhere else, spends no
// limiter token on a made-up post and gets {}.
func TestPressNotVerified(t *testing.T) {
	bots(t, func(t *testing.T, e *callbackEnv) {
		id, kid := e.action(t, buttons.SubjectRoot, groupA, buttons.CommandAcknowledge, 0)
		tampered := tamper(id)
		check := func(name, answer, channel, group, command string) {
			t.Helper()
			t.Run(name, func(t *testing.T) {
				e.expectAnswered(t, answer, fakemattermost.BobUserID, channel, textNotVerified)
				e.expectLine(t, group, command, "not_verified")
			})
		}
		alerts := fakemattermost.ChannelAlerts
		check("tampered", e.press(t, http.MethodPost, connectionPublicID, e.body(fakemattermost.BobUserID, alerts,
			postA, tampered, kid)), alerts, "", "")
		check("another key id", e.press(t, http.MethodPost, connectionPublicID, e.body(fakemattermost.BobUserID,
			alerts, postA, id, "k-ffffffffffffffff")), alerts, "", "")
		check("another post", e.pressAs(t, fakemattermost.BobUserID, alerts, postB, groupA,
			buttons.CommandAcknowledge, 0), alerts, groupA, buttons.CommandAcknowledge)
		reply, rkid := e.action(t, buttons.SubjectReply, groupA, buttons.CommandStillOnIt, 0)
		check("a Reminder's button on a Root message", e.press(t, http.MethodPost, connectionPublicID,
			e.body(fakemattermost.BobUserID, alerts, postA, reply, rkid)), alerts, groupA, buttons.CommandStillOnIt)
		check("a Snooze duration out of range", e.pressAs(t, fakemattermost.BobUserID, alerts, postA, groupA,
			buttons.CommandSnooze, 2), alerts, groupA, buttons.CommandSnooze)
		check("a Command of Thread replies", e.pressAs(t, fakemattermost.BobUserID, alerts, postA, groupA,
			buttons.CommandStillOnIt, 0), alerts, groupA, buttons.CommandStillOnIt)
		check("another Destination", e.press(t, http.MethodPost, connectionPublicID, e.body(fakemattermost.BobUserID,
			fakemattermost.ChannelAlertsProd, postC, tampered, kid)), fakemattermost.ChannelAlertsProd, "", "")

		n := len(e.ephemeralCalls())
		e.expectUnanswered(t, e.press(t, http.MethodPost, connectionPublicID, e.body(fakemattermost.BobUserID,
			"ch-foreign", postA, tampered, kid)), n)
		e.expectUnanswered(t, e.pressAs(t, fakemattermost.BobUserID, "ch-foreign", postA, groupA,
			buttons.CommandAcknowledge, 0), n)
		e.expectUnanswered(t, e.pressAs(t, fakemattermost.BobUserID, fakemattermost.ChannelAlertsProd, postA, groupA,
			buttons.CommandAcknowledge, 0), n)
		e.expectLine(t, groupA, buttons.CommandAcknowledge, "not_verified")
		if len(e.commands.calls) != 0 {
			t.Fatalf("an unverified press ran %+v", e.commands.calls)
		}
		e.bindings.postErr = errors.New("post read failed")
		e.expectUnanswered(t, e.press(t, http.MethodPost, connectionPublicID, e.body(fakemattermost.BobUserID, alerts,
			postA, tampered, kid)), n)
		if m := e.expectLine(t, "", "", "not_verified"); m["error"] != "post read failed" {
			t.Errorf("line %v", m)
		}
		for _, line := range strings.Split(strings.TrimSpace(e.log.String()), "\n") {
			if strings.Contains(line, tampered) || strings.Contains(line, id) || strings.Contains(line, kid) {
				t.Errorf("an action id or a key id reached the log: %s", line)
			}
		}
	})
}

// bodyWith is a MattermostActionRequest whose context carries secret as the callback secret, none when it is empty.
func bodyWith(user, channel, post, action, keyID, secret string) string {
	c := map[string]string{"action": action, "key_id": keyID}
	if secret != "" {
		c["secret"] = secret
	}
	b, _ := json.Marshal(map[string]any{"user_id": user, "user_name": "someone", "channel_id": channel,
		"team_id": fakemattermost.TeamID, "post_id": post, "trigger_id": "tr", "type": "button", "context": c})
	return string(b)
}

// TestPressWithoutCallbackSecret is #669: a press with a valid action id and key id for a bound post — as anyone who
// reads the same button in Telegram, Slack or a bridge, and the key id in the Request log, could forge it — but
// without the callback secret of the Connection's button is not verified, runs no Command and is logged not_verified:
// with none, a made-up one, the secret of another Connection, of another button, or of the button under another key.
func TestPressWithoutCallbackSecret(t *testing.T) {
	bots(t, func(t *testing.T, e *callbackEnv) {
		id, kid := e.action(t, buttons.SubjectRoot, groupA, buttons.CommandResolve, 0)
		ack, _ := e.action(t, buttons.SubjectRoot, groupA, buttons.CommandAcknowledge, 0)
		secret := func(k mattermost.SecretKeys, keyID, connection, action string) string {
			s, err := mattermost.CallbackSecret(k, keyID, connection, action)
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		other := openKeyringOf(t, 'c')
		alerts := fakemattermost.ChannelAlerts
		for _, c := range []struct{ name, secret string }{
			{"none", ""},
			{"made up", strings.Repeat("A", 43)},
			{"not base64url", "!!"},
			{"another Connection's", secret(e.keys, kid, "CN0000000000C2", id)},
			{"another button's", secret(e.keys, kid, connectionPublicID, ack)},
			{"of another key", secret(other, other.ActiveKeyID(), connectionPublicID, id)},
		} {
			t.Run(c.name, func(t *testing.T) {
				got := e.press(t, http.MethodPost, connectionPublicID, bodyWith(fakemattermost.BobUserID, alerts,
					postA, id, kid, c.secret))
				e.expectAnswered(t, got, fakemattermost.BobUserID, alerts, textNotVerified)
				e.expectLine(t, "", "", "not_verified")
			})
		}
		if len(e.commands.calls) != 0 {
			t.Fatalf("a press without the callback secret ran %+v", e.commands.calls)
		}
		for _, line := range strings.Split(strings.TrimSpace(e.log.String()), "\n") {
			if strings.Contains(line, secret(e.keys, kid, connectionPublicID, id)) {
				t.Errorf("a callback secret reached the log: %s", line)
			}
		}
	})
}

// fakeRefresher records the Root messages the callback had edited again.
type fakeRefresher struct {
	calls [][2]int64
	err   error
}

func (f *fakeRefresher) RefreshButtons(_ context.Context, group, destination int64) (bool, error) {
	f.calls = append(f.calls, [2]int64{group, destination})
	return f.err == nil, f.err
}

// TestPressOnARootMessageWithoutSecret is the rolling upgrade of #669: a press with no callback secret at all, as every
// press on a Root message posted before buttons carried one arrives, on a Root message it is bound to, changes nothing,
// has that Root message edited again so that its buttons carry the secret, and is answered that the buttons are being
// updated; a failed refresh is logged and still answered. A wrong secret, a Reminder's button and a post the action id
// is not bound to are refused as not verified without any refresh.
func TestPressOnARootMessageWithoutSecret(t *testing.T) {
	bots(t, func(t *testing.T, e *callbackEnv) {
		r := &fakeRefresher{}
		e.cfg.Refresh = r
		alerts := fakemattermost.ChannelAlerts
		id, kid := e.action(t, buttons.SubjectRoot, groupA, buttons.CommandResolve, 0)
		outdated := "These buttons are out of date and are being updated; nothing was changed. Press again in a moment."
		got := e.press(t, http.MethodPost, connectionPublicID, bodyWith(fakemattermost.BobUserID, alerts, postA, id,
			kid, ""))
		e.expectAnswered(t, got, fakemattermost.BobUserID, alerts, outdated)
		e.expectLine(t, "", "", "not_verified")
		if len(r.calls) != 1 || r.calls[0] != [2]int64{101, destA.ID} {
			t.Fatalf("refreshed %v, want alert group 101 in %d", r.calls, destA.ID)
		}

		r.err = errors.New("the database is down")
		got = e.press(t, http.MethodPost, connectionPublicID, bodyWith(fakemattermost.BobUserID, alerts, postA, id,
			kid, ""))
		if m := e.last(t); m["outcome"] != "not_verified" ||
			!strings.Contains(fmt.Sprint(m["error"]), "the database is down") {
			t.Errorf("line %v", m)
		}
		if !e.admin {
			expectAnswer(t, got, outdated)
		}
		r.err = nil

		reply, rkid := e.action(t, buttons.SubjectReply, groupA, buttons.CommandStillOnIt, 0)
		for _, c := range []struct{ name, body string }{
			{"a wrong secret", bodyWith(fakemattermost.BobUserID, alerts, postA, id, kid, strings.Repeat("A", 43))},
			{"a Reminder", bodyWith(fakemattermost.BobUserID, alerts, replyA, reply, rkid, "")},
			{"another post", bodyWith(fakemattermost.BobUserID, alerts, postB, id, kid, "")},
		} {
			t.Run(c.name, func(t *testing.T) {
				e.press(t, http.MethodPost, connectionPublicID, c.body)
				e.expectLine(t, "", "", "not_verified")
			})
		}
		if len(r.calls) != 2 || len(e.commands.calls) != 0 {
			t.Errorf("refreshed %v, ran %+v", r.calls, e.commands.calls)
		}
	})
}

// TestPressWithoutSecretLimited: the refresh of a press without a secret takes a token of the Destination's limiter
// first, so that a flood of such presses locks and renders the Alert Group no faster than the Destination may be
// written to; with the limiter exhausted nothing is refreshed, the press is logged with why, and the person is still
// answered in the answer's ephemeral_text.
func TestPressWithoutSecretLimited(t *testing.T) {
	e := newCallbackAs(t, true)
	r := &fakeRefresher{}
	e.cfg.Refresh = r
	limited := &limitedPath{}
	e.cfg.Path = limited
	id, kid := e.action(t, buttons.SubjectRoot, groupA, buttons.CommandResolve, 0)
	got := e.press(t, http.MethodPost, connectionPublicID, bodyWith(fakemattermost.BobUserID,
		fakemattermost.ChannelAlerts, postA, id, kid, ""))
	expectAnswer(t, got, "These buttons are out of date and are being updated; nothing was changed. "+
		"Press again in a moment.")
	m := e.last(t)
	if len(r.calls) != 0 || limited.calls != 2 || m["outcome"] != "not_verified" ||
		!strings.Contains(fmt.Sprint(m["error"]), "the root message was not edited again: no limiter token") {
		t.Errorf("refreshed %v with %d limiter calls, line %v", r.calls, limited.calls, m)
	}
}

// TestPressAcrossRotation is C-20.FR-7 with the callback secret: after a rotation, a Root message whose buttons the old
// key signed, with their secrets, keeps working while that key is in the Keyring, as do the buttons the new key signs;
// a secret derived with another key than the one that signed the action id is refused; once the old key left the
// Keyring its presses are not verified.
func TestPressAcrossRotation(t *testing.T) {
	e := newCallbackAs(t, true)
	alerts := fakemattermost.ChannelAlerts
	oldID, oldKey := e.action(t, buttons.SubjectRoot, groupA, buttons.CommandResolve, 0)
	oldBody := e.body(fakemattermost.BobUserID, alerts, postA, oldID, oldKey)
	e.keys = openKeyringOf(t, 'c', 'b')
	e.cfg.Keys = e.keys
	expectAnswer(t, e.press(t, http.MethodPost, connectionPublicID, oldBody), "")
	e.expectLine(t, groupA, buttons.CommandResolve, "done")
	newID, newKey := e.action(t, buttons.SubjectRoot, groupA, buttons.CommandAcknowledge, 0)
	if newKey == oldKey || newKey != e.keys.ActiveKeyID() {
		t.Fatalf("the new action id is signed by %s, the old one by %s", newKey, oldKey)
	}
	e.press(t, http.MethodPost, connectionPublicID, e.body(fakemattermost.BobUserID, alerts, postA, newID, newKey))
	e.expectLine(t, groupA, buttons.CommandAcknowledge, "done")
	if len(e.commands.calls) != 2 {
		t.Fatalf("ran %+v", e.commands.calls)
	}
	mixed, err := mattermost.CallbackSecret(e.keys, newKey, connectionPublicID, oldID)
	if err != nil {
		t.Fatal(err)
	}
	e.press(t, http.MethodPost, connectionPublicID, bodyWith(fakemattermost.BobUserID, alerts, postA, oldID, oldKey,
		mixed))
	e.expectLine(t, "", "", "not_verified")
	e.keys = openKeyringOf(t, 'c')
	e.cfg.Keys = e.keys
	e.press(t, http.MethodPost, connectionPublicID, oldBody)
	e.expectLine(t, "", "", "not_verified")
	if len(e.commands.calls) != 2 {
		t.Fatalf("an unverified press ran %+v", e.commands.calls)
	}
}

// TestPressThroughTheServer is C-13.FR-4 end to end against the fake server: the adapter posts a Root message whose
// button carries its action id, the key id and the callback secret in its context; the server returns that context
// with a person's press to the callback, which runs the Command as that person. A Root message posted by an adapter
// without the Keyring carries no secret, and its press is refused.
func TestPressThroughTheServer(t *testing.T) {
	env := newTester(t)
	e := env.callbackEnv
	ctx := t.Context()
	publish := func(a *mattermost.Adapter) string {
		t.Helper()
		id, kid := e.action(t, buttons.SubjectRoot, groupA, buttons.CommandResolve, 0)
		m := messages.Message{Kind: messages.KindRoot, Language: "en", Colour: messages.ColourFiring,
			Heading: &messages.Heading{Number: 1, Title: "DiskFull", URL: "http://localhost:8080/alert-groups/" + groupA},
			Buttons: []messages.Button{{Command: buttons.CommandResolve, Label: "Resolve", ActionID: id, KeyID: kid}}}
		out := a.Publish(ctx, delivery.Call{Class: outbound.ClassDelivery, Destination: destA}, m)
		if out.Kind != delivery.OutcomeOK {
			t.Fatalf("publish = %+v", out)
		}
		e.bindings.bound[bindingKey{connID, groupA, out.MessageID}] = delivery.Binding{Destination: destA,
			ChannelID: fakemattermost.ChannelAlerts, Language: "en"}
		actions := attachmentOf(t, postByID(t, e.fake, out.MessageID))["actions"].([]any)
		c := actions[0].(map[string]any)["integration"].(map[string]any)["context"].(map[string]any)
		want, _ := mattermost.CallbackSecret(e.keys, kid, connectionPublicID, id)
		if a.Keys != nil && (c["action"] != id || c["key_id"] != kid || c["secret"] != want) {
			t.Errorf("context %v", c)
		}
		return out.MessageID
	}
	post := publish(env.tester.Adapter)
	if _, err := e.fake.Press(ctx, post, "resolve", fakemattermost.BobUserID); err != nil {
		t.Fatal(err)
	}
	if len(e.commands.calls) != 1 || e.commands.calls[0].command != "resolve" ||
		e.commands.calls[0].caller.Actor.PublicID != bobUser.PublicID {
		t.Fatalf("ran %+v\n%s", e.commands.calls, e.log)
	}
	bare := *env.tester.Adapter
	bare.Keys = nil
	post = publish(&bare)
	if _, err := e.fake.Press(ctx, post, "resolve", fakemattermost.BobUserID); err != nil {
		t.Fatal(err)
	}
	if len(e.commands.calls) != 1 {
		t.Fatalf("a press without the secret ran %+v", e.commands.calls)
	}
}

// TestPressBadRequests is C-13.AC-2: a callback for a Connection that does not exist, a body that is not JSON, does
// not match MattermostActionRequest or is too long, and another method are answered 200 {} and change nothing.
func TestPressBadRequests(t *testing.T) {
	e := newCallbackAs(t, true)
	id, kid := e.action(t, buttons.SubjectRoot, groupA, buttons.CommandAcknowledge, 0)
	good := e.body(fakemattermost.BobUserID, fakemattermost.ChannelAlerts, postA, id, kid)
	e.expectUnanswered(t, e.press(t, http.MethodPost, "CN000000000000", good), 0)
	if m := e.expectLine(t, "", "", "unknown_connection"); m["connection"] != "" {
		t.Errorf("line %v", m)
	}
	for _, payload := range []string{"not json", `[]`, `{"user_id":"u-bob"}`, `{"user_id":1}`,
		e.body(fakemattermost.BobUserID, fakemattermost.ChannelAlerts, postA, "", kid)} {
		e.expectUnanswered(t, e.press(t, http.MethodPost, connectionPublicID, payload), 0)
		e.expectLine(t, "", "", "invalid_request")
	}
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		e.expectUnanswered(t, e.press(t, method, connectionPublicID, good), 0)
		e.expectLine(t, "", "", "invalid_request")
	}
	e.cfg.BodyLimit = 16
	e.expectUnanswered(t, e.press(t, http.MethodPost, connectionPublicID, good), 0)
	if m := e.expectLine(t, "", "", "invalid_request"); m["error"] != "the body could not be read" {
		t.Errorf("line %v", m)
	}
	e.cfg.BodyLimit = 0
	e.conns.err = errors.New("connection read failed")
	e.expectUnanswered(t, e.press(t, http.MethodPost, connectionPublicID, good), 0)
	if m := e.expectLine(t, "", "", "failed"); m["error"] != "connection read failed" {
		t.Errorf("line %v", m)
	}
	e.conns.err = nil
	e.bindings.err = errors.New("binding read failed")
	e.expectUnanswered(t, e.press(t, http.MethodPost, connectionPublicID, good), 0)
	if m := e.expectLine(t, groupA, buttons.CommandAcknowledge, "failed"); m["error"] != "binding read failed" ||
		m["connection"] != connectionPublicID {
		t.Errorf("line %v", m)
	}
	if len(e.commands.calls) != 0 || len(e.fake.Requests()) != 0 {
		t.Fatalf("bad requests ran %+v and sent %+v", e.commands.calls, e.fake.Requests())
	}
}

// TestPressAnswerFallsBack is D284: an ephemeral post that fails in any way other than the 403 of a Member bot — a
// 5xx, no limiter token within the interactive budget, an answer slower than the budget — is logged, and its text
// goes into the answer's ephemeral_text, so that the person still reads it.
func TestPressAnswerFallsBack(t *testing.T) {
	e := newCallbackAs(t, true)
	pressAlice := func() string {
		return e.pressAs(t, fakemattermost.AliceUserID, fakemattermost.ChannelAlerts, postA, groupA,
			buttons.CommandAcknowledge, 0)
	}
	fault(t, e.fake, fakeserver.Fault{Path: "/api/v4/posts/ephemeral", Status: 500, Times: 1})
	expectAnswer(t, pressAlice(), textNotLinked)
	if m := e.expectLine(t, groupA, buttons.CommandAcknowledge, "not_linked"); m["answer"] != "ephemeral_text" ||
		!strings.HasPrefix(fmt.Sprint(m["error"]), "the ephemeral post was not sent: ") {
		t.Errorf("line %v", m)
	}
	fault(t, e.fake, fakeserver.Fault{Path: "/api/v4/posts/ephemeral", Status: 200, DelayMs: 2000, Times: 1})
	e.cfg.Budget = 50 * time.Millisecond
	expectAnswer(t, pressAlice(), textNotLinked)
	if m := e.expectLine(t, groupA, buttons.CommandAcknowledge, "not_linked"); m["answer"] != "ephemeral_text" ||
		!strings.HasPrefix(fmt.Sprint(m["error"]), "the ephemeral post was not sent: ") {
		t.Errorf("line %v", m)
	}
	e.cfg.Budget = 0
	limited := &limitedPath{}
	e.cfg.Path = limited
	expectAnswer(t, pressAlice(), textNotLinked)
	if m := e.expectLine(t, groupA, buttons.CommandAcknowledge, "not_linked"); m["answer"] != "ephemeral_text" ||
		!strings.Contains(fmt.Sprint(m["error"]), "interactive budget") {
		t.Errorf("line %v", m)
	}
	id, kid := e.action(t, buttons.SubjectRoot, groupA, buttons.CommandAcknowledge, 0)
	expectAnswer(t, e.press(t, http.MethodPost, connectionPublicID, e.body(fakemattermost.AliceUserID,
		fakemattermost.ChannelAlerts, postA, tamper(id), kid)), textNotVerified)
	if m := e.expectLine(t, "", "", "not_verified"); !strings.Contains(fmt.Sprint(m["error"]), "interactive budget") {
		t.Errorf("line %v", m)
	}
	if len(e.fake.Ephemeral()) != 0 || limited.calls != 2 {
		t.Errorf("ephemeral posts %+v, limited calls %d", e.fake.Ephemeral(), limited.calls)
	}
}

// TestPressMadeUpPost is the other half of C-13.AC-2: a press with a made-up post id in the channel of a Destination of
// the Connection is refused without an answer, whether its action id is tampered with or valid, and only logged; the
// same tampered id on a real Root message gets the answer.
func TestPressMadeUpPost(t *testing.T) {
	bots(t, func(t *testing.T, e *callbackEnv) {
		id, kid := e.action(t, buttons.SubjectRoot, groupA, buttons.CommandAcknowledge, 0)
		for _, action := range []string{tamper(id), id} {
			e.expectUnanswered(t, e.press(t, http.MethodPost, connectionPublicID, e.body(fakemattermost.BobUserID,
				fakemattermost.ChannelAlerts, "garbage-post", action, kid)), 0)
			if m := e.last(t); m["outcome"] != "not_verified" || m["error"] != nil {
				t.Errorf("line %v", m)
			}
		}
		e.expectAnswered(t, e.press(t, http.MethodPost, connectionPublicID, e.body(fakemattermost.BobUserID,
			fakemattermost.ChannelAlerts, postA, tamper(id), kid)), fakemattermost.BobUserID,
			fakemattermost.ChannelAlerts, textNotVerified)
		if len(e.commands.calls) != 0 {
			t.Fatalf("an unverified press ran %+v", e.commands.calls)
		}
	})
}

// TestPressPanics: a panic while a press is handled is a failed press, logged without the panic's value, and still
// answered 200 {}.
func TestPressPanics(t *testing.T) {
	e := newCallbackAs(t, true)
	e.commands.panics = true
	e.expectUnanswered(t, e.pressAs(t, fakemattermost.BobUserID, fakemattermost.ChannelAlerts, postA, groupA,
		buttons.CommandAcknowledge, 0), 0)
	if m := e.expectLine(t, "", "", "failed"); m["error"] != "the press failed unexpectedly" {
		t.Errorf("line %v", m)
	}
	if len(e.commands.calls) != 1 || len(e.fake.Requests()) != 0 || strings.Contains(e.log.String(), "xoxb") {
		t.Errorf("calls %+v, requests %+v, log %s", e.commands.calls, e.fake.Requests(), e.log)
	}
}

// pressReply presses the Reminder button command of group on post in channel as user, signed by keys, and returns the
// answer's ephemeral_text.
func (e *callbackEnv) pressReply(t *testing.T, keys buttons.Keys, user, channel, post, group, command string) string {
	t.Helper()
	id, kid, err := buttons.Sign(keys, buttons.Action{Subject: buttons.SubjectReply, PublicID: group, Command: command})
	if err != nil {
		t.Fatal(err)
	}
	return e.press(t, http.MethodPost, connectionPublicID, e.body(user, channel, post, id, kid))
}

const textExpired = "This button has expired; use the buttons on the Alert Group's message"

// TestReplyPress is C-17.FR-10, C-17.AC-7 and C-13.FR-4 on Reminders: "Still on it" from the Owner's linked account
// answers the Reminder as that User with the Transport mattermost and is answered "Done: Still on it" in the Thread of
// the Root message, in the language of the Route; "Unack" unacknowledges the Alert Group and gets an empty answer. The
// "not linked" text, a refusal and a failure are answered in the Thread too: as an ephemeral post with the Root message
// as root_id with an admin bot, as the answer's ephemeral_text with a Member bot (D284).
func TestReplyPress(t *testing.T) {
	bots(t, func(t *testing.T, e *callbackEnv) {
		alerts := fakemattermost.ChannelAlerts
		e.expectAnsweredIn(t, e.pressReply(t, e.keys, fakemattermost.BobUserID, alerts, replyA, groupA,
			buttons.CommandStillOnIt), fakemattermost.BobUserID, alerts, postA, "Done: Still on it")
		e.expectLine(t, groupA, buttons.CommandStillOnIt, "done")
		d := e.commands.calls[len(e.commands.calls)-1]
		if len(e.commands.calls) != 1 || d.command != "still_on_it" || d.group != groupA ||
			d.caller.Actor != audit.User(7, "SR0000000000B1") || d.caller.Transport != audit.TransportMattermost {
			t.Fatalf("dispatched %+v", e.commands.calls)
		}
		e.expectAnsweredIn(t, e.pressReply(t, e.keys, fakemattermost.BobUserID, alerts, replyB, groupB,
			buttons.CommandStillOnIt), fakemattermost.BobUserID, alerts, postB, "Готово: Ещё работаю")

		n := len(e.ephemeralCalls())
		e.expectUnanswered(t, e.pressReply(t, e.keys, fakemattermost.BobUserID, alerts, replyA, groupA,
			buttons.CommandUnacknowledge), n)
		e.expectLine(t, groupA, buttons.CommandUnacknowledge, "done")
		if d := e.commands.calls[len(e.commands.calls)-1]; d.command != "unacknowledge" || d.group != groupA ||
			d.caller.Transport != audit.TransportMattermost {
			t.Errorf("dispatched %+v", d)
		}

		e.expectAnsweredIn(t, e.pressReply(t, e.keys, fakemattermost.AliceUserID, alerts, replyA, groupA,
			buttons.CommandStillOnIt), fakemattermost.AliceUserID, alerts, postA, textNotLinked)
		e.expectLine(t, groupA, buttons.CommandStillOnIt, "not_linked")

		e.commands.err = &groups.RefusedError{Code: groups.CodeNotOwner, Message: "only the Owner can answer"}
		e.expectAnsweredIn(t, e.pressReply(t, e.keys, fakemattermost.BobUserID, alerts, replyA, groupA,
			buttons.CommandStillOnIt), fakemattermost.BobUserID, alerts, postA,
			(&groups.RefusedError{Code: groups.CodeNotOwner, Message: "only the Owner can answer"}).Detail())
		e.expectLine(t, groupA, buttons.CommandStillOnIt, "refused")

		e.commands.err = errors.New("the database is down")
		got := e.pressReply(t, e.keys, fakemattermost.BobUserID, alerts, replyA, groupA, buttons.CommandStillOnIt)
		if m := e.expectLine(t, groupA, buttons.CommandStillOnIt, "failed"); m["error"] != "the database is down" {
			t.Errorf("line %v", m)
		}
		expectAnswer(t, got, map[bool]string{true: "",
			false: "Muster could not run this command; nothing was changed."}[e.admin])
		if eph := e.fake.Ephemeral(); e.admin && (len(eph) == 0 || eph[len(eph)-1].RootID != postA) {
			t.Errorf("the failure was not answered in the Thread: %+v", eph)
		}
		e.commands.err = nil
	})
}

// TestReplyPressBinding is C-13.FR-4 on Reminders: a press on a Reminder is bound to it — the post must be a Reminder
// of the Alert Group its action id names in a Destination of the Connection, and the channel that Destination's — and
// a Reminder carries only "Still on it" and Unack; anything else changes nothing and is answered like a bad signature.
func TestReplyPressBinding(t *testing.T) {
	bots(t, func(t *testing.T, e *callbackEnv) {
		alerts := fakemattermost.ChannelAlerts
		// The Reminder's action id on the Root message is answered there, in the channel view.
		e.expectAnswered(t, e.pressReply(t, e.keys, fakemattermost.BobUserID, alerts, postA, groupA,
			buttons.CommandStillOnIt), fakemattermost.BobUserID, alerts, textNotVerified)
		e.expectLine(t, groupA, buttons.CommandStillOnIt, "not_verified")
		// A Reminder of another Alert Group, and the Reminder in another channel, are not posts Muster answers on.
		n := len(e.ephemeralCalls())
		e.expectUnanswered(t, e.pressReply(t, e.keys, fakemattermost.BobUserID, alerts, replyB, groupA,
			buttons.CommandStillOnIt), n)
		e.expectLine(t, groupA, buttons.CommandStillOnIt, "not_verified")
		e.expectUnanswered(t, e.pressReply(t, e.keys, fakemattermost.BobUserID, fakemattermost.ChannelAlertsProd,
			replyA, groupA, buttons.CommandStillOnIt), n)
		e.expectLine(t, groupA, buttons.CommandStillOnIt, "not_verified")
		// A Reminder that carries another Command is not verified, in the Thread.
		e.expectAnsweredIn(t, e.pressReply(t, e.keys, fakemattermost.BobUserID, alerts, replyA, groupA,
			buttons.CommandAcknowledge), fakemattermost.BobUserID, alerts, postA, textNotVerified)
		e.expectLine(t, groupA, buttons.CommandAcknowledge, "not_verified")
		// Nor is a Snooze preset on a Reminder, though its Route has Snooze durations.
		id, kid := e.action(t, buttons.SubjectReply, groupA, buttons.CommandSnooze, buttons.ArgumentTomorrow)
		e.expectAnsweredIn(t, e.press(t, http.MethodPost, connectionPublicID, e.body(fakemattermost.BobUserID, alerts,
			replyA, id, kid)), fakemattermost.BobUserID, alerts, postA, textNotVerified)
		e.expectLine(t, groupA, buttons.CommandSnooze, "not_verified")
		if len(e.commands.calls) != 0 {
			t.Fatalf("an unbound press ran %+v", e.commands.calls)
		}
	})
}

// TestExpiredButton is C-17.FR-6 with a Keyring that lacks the signing key: a press on a Reminder is answered "This
// button has expired; use the buttons on the Alert Group's message" in the Thread of the Root message and changes
// nothing, while a Root message button signed by the same key keeps "This button could not be verified; nothing was
// changed."; an expired Reminder button on a post that is not that Reminder is not verified.
func TestExpiredButton(t *testing.T) {
	bots(t, func(t *testing.T, e *callbackEnv) {
		gone := openKeyringOf(t, 'z')
		alerts := fakemattermost.ChannelAlerts
		e.expectAnsweredIn(t, e.pressReply(t, gone, fakemattermost.BobUserID, alerts, replyA, groupA,
			buttons.CommandStillOnIt), fakemattermost.BobUserID, alerts, postA, textExpired)
		e.expectLine(t, "", "", "expired")
		e.expectAnsweredIn(t, e.pressReply(t, gone, fakemattermost.BobUserID, alerts, replyA, groupA,
			buttons.CommandUnacknowledge), fakemattermost.BobUserID, alerts, postA, textExpired)

		id, kid, err := buttons.Sign(gone, buttons.Action{Subject: buttons.SubjectRoot, PublicID: groupA,
			Command: buttons.CommandAcknowledge})
		if err != nil {
			t.Fatal(err)
		}
		e.expectAnswered(t, e.press(t, http.MethodPost, connectionPublicID, e.body(fakemattermost.BobUserID, alerts,
			postA, id, kid)), fakemattermost.BobUserID, alerts, textNotVerified)
		e.expectLine(t, "", "", "not_verified")

		e.expectAnswered(t, e.pressReply(t, gone, fakemattermost.BobUserID, alerts, postA, groupA,
			buttons.CommandStillOnIt), fakemattermost.BobUserID, alerts, textNotVerified)
		e.expectLine(t, "", "", "not_verified")
		n := len(e.ephemeralCalls())
		e.expectUnanswered(t, e.pressReply(t, gone, fakemattermost.BobUserID, fakemattermost.ChannelAlertsProd,
			replyA, groupA, buttons.CommandStillOnIt), n)
		e.expectLine(t, "", "", "not_verified")
		if len(e.commands.calls) != 0 {
			t.Fatalf("an expired press ran %+v", e.commands.calls)
		}
		e.bindings.err = errors.New("binding read failed")
		e.expectUnanswered(t, e.pressReply(t, gone, fakemattermost.BobUserID, alerts, replyA, groupA,
			buttons.CommandStillOnIt), n)
		if m := e.expectLine(t, "", "", "failed"); m["error"] != "binding read failed" {
			t.Errorf("line %v", m)
		}
	})
}

// TestLinkBots is C-18.FR-3 and FR-11: within one limiter token of the interactive path, the bot finds a person by
// username without case — an unknown one and a bot are not found — and sends them a direct message, opening the
// direct channel with its user id or, before a Connection check learned it, the one of GET /api/v4/users/me. A refused
// call is a MessengerError without Mattermost's text, a 429 a LimitedError; an unknown Connection is
// accountlinks.ErrNoConnection, and no limiter token runs nothing.
func TestLinkBots(t *testing.T) {
	e := newCallback(t)
	lb := mattermost.LinkBots{Conns: e.conns, Path: e.cfg.Path}
	var found accountlinks.MattermostAccount
	err := lb.Session(t.Context(), connectionPublicID, func(ctx context.Context, b accountlinks.MattermostBot) error {
		var err error
		if found, err = b.FindUser(ctx, "DANA"); err != nil {
			return err
		}
		for _, name := range []string{"nobody", fakemattermost.BotUsername} {
			if _, err := b.FindUser(ctx, name); !errors.Is(err, accountlinks.ErrMessengerUserNotFound) {
				t.Errorf("FindUser(%s) = %v", name, err)
			}
		}
		return b.SendDirect(ctx, found.ID, "Your code: ABCD2345")
	})
	if err != nil || found != (accountlinks.MattermostAccount{ID: fakemattermost.DanaUserID, Username: "dana"}) {
		t.Fatalf("Session = %v, found %+v", err, found)
	}
	dms := e.fake.DMs()
	if len(dms) != 1 || dms[0].UserID != fakemattermost.DanaUserID || dms[0].Message != "Your code: ABCD2345" {
		t.Fatalf("dms %+v", dms)
	}
	me := func() int {
		n := 0
		for _, r := range e.fake.Requests() {
			if r.Path == "/api/v4/users/me" {
				n++
			}
		}
		return n
	}
	if me() != 1 {
		t.Errorf("the bot's user was read %d times", me())
	}
	e.conns.conn.BotUserID = fakemattermost.BotUserID
	send := func(text string) error {
		return lb.Session(t.Context(), connectionPublicID, func(ctx context.Context, b accountlinks.MattermostBot) error {
			return b.SendDirect(ctx, fakemattermost.BobUserID, text)
		})
	}
	if err := send("hello"); err != nil || me() != 1 || len(e.fake.DMs()) != 2 {
		t.Errorf("a direct message with a known bot = %v, %d reads of the bot", err, me())
	}
	fault(t, e.fake, fakeserver.Fault{Path: "/api/v4/channels/direct", Status: 403, Times: 1,
		Body: `{"id":"api.context.permissions.app_error","message":"echo Your code: ABCD2345"}`})
	var me1 *accountlinks.MessengerError
	if err := send("Your code: ABCD2345"); !errors.As(err, &me1) || me1.Call != "the direct message" ||
		me1.Status != 403 || strings.Contains(err.Error(), "ABCD2345") {
		t.Errorf("a refused direct message = %v", err)
	}
	fault(t, e.fake, fakeserver.Fault{Path: "/api/v4/posts", Status: 429, RetryAfterSeconds: 2, Times: 1,
		ContentType: "text/plain", Body: "limit exceeded"})
	var limited *delivery.LimitedError
	if err := send("x"); !errors.As(err, &limited) || limited.RetryAfter != 2*time.Second {
		t.Errorf("a 429 = %v", err)
	}
	e.conns.conn.BotUserID = ""
	fault(t, e.fake, fakeserver.Fault{Path: "/api/v4/users/me", Status: 500, Times: 1})
	if err := send("x"); !errors.As(err, &me1) || me1.Call != "the bot's user" {
		t.Errorf("a failed read of the bot = %v", err)
	}
	fault(t, e.fake, fakeserver.Fault{Path: "/api/v4/users/username/*", Status: 502, Times: 1})
	err = lb.Session(t.Context(), connectionPublicID, func(ctx context.Context, b accountlinks.MattermostBot) error {
		_, err := b.FindUser(ctx, "bob")
		return err
	})
	if !errors.As(err, &me1) || me1.Call != "the user lookup" || me1.Outcome != string(delivery.OutcomeTransient) {
		t.Errorf("a failed lookup = %v", err)
	}
	ran := false
	run := func(context.Context, accountlinks.MattermostBot) error { ran = true; return nil }
	if err := lb.Session(t.Context(), "CN0000000000Z9", run); !errors.Is(err, accountlinks.ErrNoConnection) {
		t.Errorf("an unknown Connection = %v", err)
	}
	if err := (mattermost.LinkBots{Conns: e.conns, Path: &limitedPath{}}).Session(t.Context(), connectionPublicID,
		run); !errors.As(err, &limited) || ran {
		t.Errorf("no limiter token = %v, ran %v", err, ran)
	}
	e.conns.err = errors.New("database down")
	if err := lb.Session(t.Context(), connectionPublicID, run); err == nil || ran {
		t.Errorf("a failed lookup of the Connection = %v", err)
	}
}

// inbound keeps the Request log records of the callback.
type inbound struct{ records []requestlog.InboundRecord }

func (r *inbound) RecordInbound(_ context.Context, rec requestlog.InboundRecord) {
	r.records = append(r.records, rec)
}

// TestPressRequestLog covers C-23.FR-1 and FR-2 at the callback of presses: every request for a known Connection is
// recorded as a press with Muster's JSON answer and the Connection, refused ones included, and with the Destination and
// the Alert Group once the press is bound — on a Root message, on a Reminder, also one whose key left the Keyring — or
// with the Destination alone for a press that is not verified on a delivered post and for a person's press of a test
// message; a press for an unknown Connection, answered {} too, and one whose Connection could not be read are not
// recorded.
func TestPressRequestLog(t *testing.T) {
	e := newCallbackAs(t, false)
	rec := &inbound{}
	e.recorder = rec
	b := e.bindings.bound[bindingKey{connID, groupA, postA}]
	b.AlertGroup = 21
	e.bindings.bound[bindingKey{connID, groupA, postA}] = b
	r := e.bindings.replies[bindingKey{connID, groupA, replyA}]
	r.AlertGroup = 21
	e.bindings.replies[bindingKey{connID, groupA, replyA}] = r
	e.bindings.tests = map[postKey]delivery.Destination{{destA.PublicID, fakemattermost.ChannelAlerts}: destA}
	alerts := fakemattermost.ChannelAlerts
	id, kid := e.action(t, buttons.SubjectRoot, groupA, buttons.CommandAcknowledge, 0)
	testID, testKID := e.action(t, buttons.SubjectTest, destA.PublicID, buttons.CommandAcknowledge, 0)
	matched := requestlog.Links{Connection: connID, ConnectionID: connectionPublicID, Destination: destA.ID,
		AlertGroup: 21}
	posted := requestlog.Links{Connection: connID, ConnectionID: connectionPublicID, Destination: destA.ID}
	known := requestlog.Links{Connection: connID, ConnectionID: connectionPublicID}
	for _, c := range []struct {
		name, method, payload string
		press                 func() string
		links                 requestlog.Links
	}{
		{name: "a bound press", payload: e.body(fakemattermost.BobUserID, alerts, postA, id, kid), links: matched},
		{name: "a bound press of a person not linked", payload: e.body(fakemattermost.AliceUserID, alerts, postA, id, kid),
			links: matched},
		{name: "a Reminder whose key left the Keyring", press: func() string {
			return e.pressReply(t, openKeyringOf(t, 'z'), fakemattermost.BobUserID, alerts, replyA, groupA,
				buttons.CommandStillOnIt)
		}, links: matched},
		{name: "not verified on a delivered post", payload: e.body(fakemattermost.BobUserID, alerts, postA, tamper(id),
			kid), links: posted},
		{name: "not verified on a made-up post", payload: e.body(fakemattermost.BobUserID, alerts, "garbage-post",
			tamper(id), kid), links: known},
		{name: "a person's press of a test message", payload: e.testBody(fakemattermost.BobUserID, alerts, testID,
			testKID, ""), links: posted},
		{name: "a GET", method: http.MethodGet, links: known},
		{name: "a body that is no press", payload: "not json", links: known},
	} {
		before := len(rec.records)
		if c.press != nil {
			c.press()
		} else {
			e.press(t, cmp.Or(c.method, http.MethodPost), connectionPublicID, c.payload)
		}
		if len(rec.records) != before+1 {
			t.Fatalf("%s: %d records", c.name, len(rec.records)-before)
		}
		got := rec.records[before]
		if got.Links != c.links || got.Operation != "press" || got.Method != cmp.Or(c.method, http.MethodPost) ||
			got.URL != mattermost.CallbackPath+connectionPublicID || got.Status != http.StatusOK ||
			string(got.Response.Data) != e.answered || !got.Response.Whole || !got.Request.Whole ||
			(c.press == nil && string(got.Request.Data) != c.payload) {
			t.Errorf("%s: record %+v, answered %s", c.name, got, e.answered)
		}
	}
	if !strings.Contains(string(rec.records[1].Response.Data), `"ephemeral_text":"Your Mattermost account is not linked`) {
		t.Errorf("the answer of a person not linked: %s", rec.records[1].Response.Data)
	}

	before := len(rec.records)
	e.press(t, http.MethodPost, "CN000000000000", e.body(fakemattermost.BobUserID, alerts, postA, id, kid))
	if e.answered != "{}" || len(rec.records) != before {
		t.Errorf("an unknown Connection: answered %s, %d records", e.answered, len(rec.records)-before)
	}
	e.conns.err = errors.New("connection read failed")
	e.press(t, http.MethodPost, connectionPublicID, e.body(fakemattermost.BobUserID, alerts, postA, id, kid))
	if e.answered != "{}" || len(rec.records) != before {
		t.Errorf("a Connection that could not be read: answered %s, %d records", e.answered,
			len(rec.records)-before)
	}
}

// runPresses record the presses on Test messages that the callback hands them, as the runs of a step-by-step test do,
// and fail with err.
type runPresses struct {
	got []delivery.TestPress
	err error
}

func (r *runPresses) TestPress(_ context.Context, p delivery.TestPress) (bool, error) {
	r.got = append(r.got, p)
	return r.err == nil, r.err
}

// TestPressRunTestMessage is C-42.FR-5 and AC-3 at the callback: a person's press on the Test message of a
// step-by-step test changes nothing — no Command runs — and is answered privately "This is a test message; nothing was
// changed", as a press on the one-message test is; it is handed to the runs with the Destination its action id names,
// the post, the Command, the account and its username (F-023). A press the runs could not record is answered all the
// same and logs why; the bot's own press is not handed over, since the run records it itself; and a press that is not
// verified is not handed over either.
func TestPressRunTestMessage(t *testing.T) {
	bots(t, func(t *testing.T, e *callbackEnv) {
		alerts := fakemattermost.ChannelAlerts
		runs := &runPresses{}
		e.cfg.RunPresses, e.cfg.TestPresses = runs, &presses{}
		e.conns.conn.BotUserID = fakemattermost.BotUserID
		e.bindings.tests = map[postKey]delivery.Destination{{destA.PublicID, alerts}: destA}
		id, kid := e.action(t, buttons.SubjectTest, destA.PublicID, buttons.CommandResolve, 0)
		want := "This is a test message; nothing was changed"
		answered := func(t *testing.T, text string) {
			t.Helper()
			if eph := e.fake.Ephemeral(); e.admin && (text != "" || len(eph) == 0 || eph[len(eph)-1].Message != want) ||
				!e.admin && text != want {
				t.Errorf("answer %q, ephemeral %+v", text, eph)
			}
		}
		answered(t, e.press(t, http.MethodPost, connectionPublicID, e.testBody(fakemattermost.BobUserID, alerts, id,
			kid, "nonce.DTAAAAAAAAAAA1")))
		pressed := delivery.TestPress{ConnectionID: connID, Destination: destA.PublicID, Message: "post-test",
			StartingRun: "DTAAAAAAAAAAA1",
			Action:      buttons.CommandResolve, IdentitySpace: accountlinks.SpaceMattermost(connID),
			ExternalID: fakemattermost.BobUserID, Name: "someone"}
		if l := e.last(t); l["outcome"] != "test" || l["command"] != buttons.CommandResolve || l["error"] != nil ||
			len(e.commands.calls) != 0 || len(runs.got) != 1 || runs.got[0] != pressed {
			t.Errorf("a press on a run's test message: %v, commands %+v, handed %+v", l, e.commands.calls, runs.got)
		}
		runs.err = errors.New("the runs could not be read")
		answered(t, e.press(t, http.MethodPost, connectionPublicID, e.testBody(fakemattermost.BobUserID, alerts, id,
			kid, "")))
		if l := e.last(t); l["outcome"] != "test" || !strings.Contains(fmt.Sprint(l["error"]),
			"the runs could not be read") || len(e.commands.calls) != 0 {
			t.Errorf("a press the runs could not record: %v", l)
		}
		runs.err = nil
		e.press(t, http.MethodPost, connectionPublicID, e.testBody(fakemattermost.BotUserID, alerts, id, kid, "n1"))
		if l := e.last(t); l["outcome"] != "test_press" || len(runs.got) != 2 {
			t.Errorf("the bot's own press: %v, handed %+v", l, runs.got)
		}
		e.press(t, http.MethodPost, connectionPublicID, e.testBody(fakemattermost.BobUserID,
			fakemattermost.ChannelAlertsProd, id, kid, ""))
		if l := e.last(t); l["outcome"] != "not_verified" || len(runs.got) != 2 {
			t.Errorf("a press in another channel: %v, handed %+v", l, runs.got)
		}
	})
}

func (f *fakeBindings) DirectBinding(_ context.Context, conn int64, id, chat, post string) (delivery.Binding, error) {
	if conn != connID || id != directID || chat != f.directChat || post != f.directPost {
		return delivery.Binding{}, delivery.ErrNotBound
	}
	return delivery.Binding{Language: "en", Direct: &delivery.DirectPress{GroupPublicID: groupB, UserID: bobUser.ID, LinkID: 3}, SnoozeSeconds: []int64{3600}}, f.err
}

func TestDirectMessagePress(t *testing.T) {
	bots(t, func(t *testing.T, e *callbackEnv) {
		a, m := directFixture(t, e)
		out := a.SendDirect(t.Context(), delivery.Call{Class: outbound.ClassDelivery}, m)
		if out.Kind != delivery.OutcomeOK {
			t.Fatal(out.Kind)
		}
		chat, post := out.ChatID, out.MessageID
		e.bindings.directChat, e.bindings.directPost = chat, post
		ack, key := e.action(t, buttons.SubjectDirect, directID, buttons.CommandAcknowledge, 0)
		for _, body := range []string{
			bodyWith("u-bob", chat, post, ack, key, "wrong"),
			e.body("u-bob", chat, postA, ack, key),
			e.body("u-bob", fakemattermost.ChannelAlerts, post, ack, key),
		} {
			got := e.press(t, http.MethodPost, connectionPublicID, body)
			e.expectUnanswered(t, got, 0)
		}
		press := func(user, action, kid string) string {
			return e.press(t, http.MethodPost, connectionPublicID, e.body(user, chat, post, action, kid))
		}
		e.links.users["u-alice"] = accountlinks.User{ID: 81, Status: accountlinks.StatusActive}
		e.expectAnswered(t, press("u-alice", ack, key), "u-alice", chat, messages.T("en", "press.otherUser", nil))
		if e.expectLine(t, groupB, buttons.CommandAcknowledge, "other_user")["direct_message"] != directID {
			t.Fatal("no direct message id")
		}
		if len(e.commands.calls) > 0 {
			t.Fatal("a refused press reached the dispatcher")
		}
		expectAnswer(t, press("u-bob", ack, key), "")
		snooze, k := e.action(t, buttons.SubjectDirect, directID, buttons.CommandSnooze, 0)
		expectAnswer(t, press("u-bob", snooze, k), "")
		if len(e.commands.calls) != 2 {
			t.Fatal("missing command")
		}
		for _, d := range e.commands.calls {
			if !d.caller.NoTakeover || d.caller.CheckPress == nil || d.caller.Transport != audit.TransportMattermost || d.group != groupB {
				t.Fatal("unprotected direct press")
			}
		}
		e.commands.err = delivery.ErrNotBound
		e.expectAnswered(t, press("u-bob", snooze, k), "u-bob", chat, messages.T("en", "press.notVerified", nil))
		e.commands.err = delivery.ErrDirectDisabled
		e.expectAnswered(t, press("u-bob", ack, key), "u-bob", chat, messages.T("en", "press.disabled", nil))
		e.commands.err = errors.New("leaked " + chat)
		press("u-bob", ack, key)
		if strings.Contains(e.log.String(), chat) {
			t.Fatal("private chat reached log")
		}
	})
}

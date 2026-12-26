// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messagetests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/connections"
	conndb "github.com/muster-io/muster/internal/connections/dbgen"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/keyring"
	kdb "github.com/muster-io/muster/internal/keyring/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/messagetests/dbgen"
	"github.com/muster-io/muster/internal/outbound"
)

type keyStore struct {
	keyring.Store
	state *kdb.GetKeyringStateRow
}

func (s *keyStore) GetKeyringState(context.Context) (kdb.GetKeyringStateRow, error) {
	if s.state == nil {
		return kdb.GetKeyringStateRow{}, pgx.ErrNoRows
	}
	return *s.state, nil
}

func (s *keyStore) CreateKeyringState(_ context.Context, a kdb.CreateKeyringStateParams) (int64, error) {
	s.state = &kdb.GetKeyringStateRow{ActiveKeyID: a.ActiveKeyID, ActivatedAt: a.ActivatedAt,
		CanaryCiphertext: a.CanaryCiphertext, CanaryKeyID: a.ActiveKeyID}
	return 1, nil
}

// A transaction serves only the four scoped reads. No updates, queues,
// delivery records or changes to Broken are available to a target check.
type testDB struct {
	messages.Pool
	d      dbgen.LockMessageTestDestinationRow
	c      conndb.GetConnectionRow
	grants []string
	locked bool
}

type transaction struct {
	pgx.Tx
	db *testDB
}

func (db *testDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) {
	if db.locked {
		return nil, errors.New("unexpected nested transaction")
	}
	db.locked = true
	return &transaction{db: db}, nil
}

func (tx *transaction) Commit(context.Context) error {
	tx.db.locked = false
	return nil
}

func (tx *transaction) Rollback(context.Context) error {
	tx.db.locked = false
	return nil
}

type grants struct {
	pgx.Rows
	all []string
}

func (g *grants) Scan(out ...any) error {
	*out[0].(*string) = g.all[0]
	g.all = g.all[1:]
	return nil
}

func (g *grants) Next() bool { return len(g.all) > 0 }
func (g *grants) Close()     {}
func (g *grants) Err() error { return nil }

func (tx *transaction) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	if !strings.Contains(sql, "ImpactPermissions") || args[0] != int64(1) || !tx.db.locked {
		return nil, errors.New("expected scoped permissions")
	}
	return &grants{all: tx.db.grants}, nil
}

type row struct{ data any }

func (r row) Scan(out ...any) error {
	if r.data == nil {
		return pgx.ErrNoRows
	}
	if id, ok := r.data.(string); ok {
		*out[0].(*string) = id
		return nil
	}
	// Both generated rows declare fields in scan order.
	v := reflect.ValueOf(r.data)
	for i, p := range out {
		reflect.ValueOf(p).Elem().Set(v.Field(i))
	}
	return nil
}

func (tx *transaction) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	db := tx.db
	if !db.locked || args[0] != int64(1) {
		return row{}
	}
	switch {
	case strings.Contains(sql, "LockMessageTestDestination") && args[1] == db.d.PublicID:
		return row{db.d}
	case strings.Contains(sql, "LockMessageTestConnection") && args[1] == db.c.ID && args[2] == db.c.Type:
		return row{db.c.PublicID}
	case strings.Contains(sql, "GetConnection") && args[1] == text(db.c.PublicID):
		return row{db.c}
	default:
		return row{}
	}
}

type path struct {
	delivery.TestPath
	db            *testDB
	before, after func()
}

func (p *path) Do(ctx context.Context, s delivery.Subject, op delivery.Op) (delivery.Outcome, error) {
	if p.db.locked || s.Connection == nil || *s.Connection != p.db.c.ID {
		return delivery.Outcome{}, errors.New("held a lock or used the wrong limiter")
	}
	if p.before != nil {
		p.before()
	}
	out, err := p.TestPath.Do(ctx, s, op)
	if p.after != nil {
		p.after()
	}
	return out, err
}

// The fake accepts a fixed set of operations. Telegram keys also
// include the numeric chat and user arguments of each membership check.
type messenger struct {
	t        *testing.T
	mu       sync.Mutex
	replies  map[string]string
	statuses map[string]int
	calls    []string
}

func (m *messenger) answer(key, body string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.statuses, key)
	m.replies[key] = body
}

func (m *messenger) status(key string, code int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.statuses == nil {
		m.statuses = make(map[string]int)
	}
	m.statuses[key] = code
}

func (m *messenger) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.calls)
}

func (m *messenger) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := r.Method + " " + r.URL.Path
	if strings.HasPrefix(r.URL.Path, "/bot") {
		_, key, _ = strings.Cut(r.URL.Path[1:], "/")
		if key != "getMe" {
			var args struct {
				Chat json.RawMessage `json:"chat_id"`
				User json.RawMessage `json:"user_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
				m.t.Error(err)
			}
			key += " " + string(args.Chat)
			if args.User != nil {
				key += " " + string(args.User)
			}
		}
	}
	m.calls = append(m.calls, key)
	if code := m.statuses[key]; code != 0 {
		w.WriteHeader(code)
		return
	}
	answer, ok := m.replies[key]
	if !ok {
		m.t.Errorf("unexpected messenger operation %q", key)
	}
	if answer == "" {
		http.Error(w, "unavailable", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-OAuth-Scopes", "channels:read,chat:write")
	_, _ = io.WriteString(w, answer)
}

type fixture struct {
	svc  *Service
	db   *testDB
	fake *messenger
	path *path
	req  Request
	log  *bytes.Buffer
}

const token = "12345:fixture-token"

func text(v string) pgtype.Text { return pgtype.Text{String: v, Valid: true} }
func num(v int64) pgtype.Int8   { return pgtype.Int8{Int64: v, Valid: true} }

func newFixture(t *testing.T, channel string) *fixture {
	t.Helper()
	fake := &messenger{t: t, replies: map[string]string{}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	buf := &bytes.Buffer{}
	logger := logging.New(buf, logging.LevelInfo)
	keys, err := keyring.New([][]byte{bytes.Repeat([]byte{'a'}, keyring.KeySize),
		bytes.Repeat([]byte{'b'}, keyring.KeySize)}, false)
	if err != nil {
		t.Fatal(err)
	}
	clocks := clock.Clocks{Business: clock.NewManual(time.Unix(100, 0)), Real: clock.Real{}}
	state, err := keys.Establish(t.Context(), &keyStore{}, clocks.Business.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.Open(t.Context(), logger, state); err != nil {
		t.Fatal(err)
	}
	policy, err := outbound.ParsePolicy("standard", []string{"127.0.0.0/8"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	conns := connections.New(connections.Config{OrgID: 1, Clocks: clocks, Log: logger, Keyring: keys,
		Network:    mattermost.Network{Policy: outbound.StaticPolicy(policy), Log: logger, Real: clock.Real{}},
		SlackRoute: func(logging.Secret) string { return server.URL + "/api/" }})
	db := &testDB{grants: []string{"destinations:test", "destinations:read", "templates:preview"},
		d: dbgen.LockMessageTestDestinationRow{ID: 4, PublicID: "DSAAAAAAAAAAA1", Type: channel,
			ConnectionID: num(8), Version: 9, Name: "ops"},
		c: conndb.GetConnectionRow{ID: 8, PublicID: "CNAAAAAAAAAAA1", Type: channel, Version: 2, Name: "chat"}}
	switch channel {
	case "mattermost":
		db.c.MattermostServerUrl = text(server.URL)
		db.d.MattermostTeamID, db.d.MattermostChannelID = text("team"), text("alerts")
	case "telegram":
		db.c.TelegramBotApiBaseUrl = text(server.URL)
		db.d.TelegramChannelID = text("@ops")
		db.d.TelegramChannelChatID, db.d.TelegramDiscussionChatID = num(-1001), num(-1002)
	case "slack":
		db.d.SlackChannelID = text("C0ALERTS")
	case "bridge":
		db.c.BridgeBaseUrl, db.d.BridgeChannelID = text(server.URL), text("ops")
	}
	path := &path{db: db, TestPath: deliverytest.Unlimited(1, clocks)}
	svc := &Service{OrgID: 1, Pool: db, Business: clocks.Business, Keys: keys, Connections: conns, Interactive: path,
		Allow: func(b connections.TestBinding) bool {
			return b.Address == server.URL || b.Address == server.URL+"/api/"
		}}
	f := &fixture{svc: svc, db: db, fake: fake, path: path, log: buf,
		req: Request{Actor: audit.User(7, "SRAAAAAAAAAAA1"), SessionID: 11, EditorID: "editor-1", DestinationID: db.d.PublicID}}
	f.seal(t, token)
	return f
}

func (f *fixture) seal(t *testing.T, value string) {
	t.Helper()
	ct, kid, err := f.svc.Keys.Encrypt("connections.bot_token", []byte(value))
	if err != nil {
		t.Fatal(err)
	}
	f.db.c.BotTokenCiphertext, f.db.c.BotTokenKeyID = ct, text(kid)
}

func (f *fixture) preview(t *testing.T) Target {
	t.Helper()
	got, err := f.svc.Preview(t.Context(), f.req)
	if err != nil {
		t.Fatal(err)
	}
	if got.Confirmation == "" || got.DestinationID != f.db.d.PublicID || !got.Capabilities.Publish ||
		!got.Capabilities.Reply || f.db.locked {
		t.Fatalf("preview = %+v", got)
	}
	data, err := json.Marshal(got)
	if err != nil || bytes.Contains(data, []byte(token)) || strings.Contains(f.log.String(), token) {
		t.Fatal("invalid response or bot token disclosed")
	}
	return got
}

func (f *fixture) refuse(t *testing.T, want error, calls int) {
	t.Helper()
	before := f.fake.count()
	got, err := f.svc.Preview(t.Context(), f.req)
	if !errors.Is(err, want) || got != (Target{}) || f.fake.count()-before != calls || f.db.locked {
		t.Fatalf("preview = %+v, %v after %d reads, want %v after %d", got, err, f.fake.count()-before, want, calls)
	}
}

func mattermostFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, "mattermost")
	f.fake.answer("GET /api/v4/users/me", `{"id":"bot-1","is_bot":true}`)
	f.fake.answer("GET /api/v4/channels/alerts/members/me", `{"channel_id":"alerts"}`)
	f.fake.answer("GET /api/v4/channels/alerts", `{"id":"alerts","team_id":"team","type":"O","name":"alerts"}`)
	return f
}

func TestTargetConfirmation(t *testing.T) {
	f := mattermostFixture(t)
	got := f.preview(t)
	want := ownMessages()
	want.DeleteRoot = false
	if got.IsTest || got.ChatID != "alerts" || got.ChatName != "alerts" || got.TeamID != "team" ||
		got.Capabilities != want {
		t.Fatalf("ordinary Destination = %+v", got)
	}
	f.req.Confirmation = got.Confirmation
	if again := f.preview(t); again != got || f.fake.count() != 6 {
		t.Fatalf("unchanged Destination = %+v after %d reads", again, f.fake.count())
	}
	req, d, c := f.req, f.db.d, f.db.c
	for name, change := range map[string]func(){
		"actor":                func() { f.req.Actor.ID++ },
		"session":              func() { f.req.SessionID++ },
		"token":                func() { f.req.Actor.TokenID++ },
		"editor":               func() { f.req.EditorID = "different" },
		"unknown key":          func() { f.req.Confirmation = "unknown.proof.tag" },
		"destination revision": func() { f.db.d.Version++ },
		"name":                 func() { f.db.d.Name = "support" },
		"address":              func() { f.db.d.MattermostChannelID = text("general") },
		"marker":               func() { f.db.d.IsTest = true },
		"connection revision":  func() { f.db.c.Version++ },
		"connection address":   func() { f.db.c.MattermostServerUrl.String += "/other" },
		"connection identity":  func() { f.db.c.PublicID = "CNAAAAAAAAAAA2" },
		"replacement": func() {
			f.db.c.ID++
			f.db.d.ConnectionID = num(f.db.c.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			change()
			f.refuse(t, ErrChanged, 0)
		})
		f.req, f.db.d, f.db.c = req, d, c
	}
	f.req.Confirmation += "x"
	f.refuse(t, ErrChanged, 3)
	f.req = req
	f.fake.answer("GET /api/v4/users/me", `{"id":"bot-2","is_bot":true}`)
	f.refuse(t, ErrChanged, 3)
	f.req.Confirmation = ""
	f.db.d.IsTest = true
	f.fake.answer("GET /api/v4/channels/alerts", `{"id":"alerts","team_id":"team","type":"P","name":"`+token+`"}`)
	if marked := f.preview(t); !marked.IsTest || marked.ChatName != "[redacted]" {
		t.Fatal("expected a marked Destination and a masked name")
	}
	f.fake.answer("GET /api/v4/channels/alerts", `{"id":"other","team_id":"team","type":"O"}`)
	f.refuse(t, ErrChanged, 3)
	f.fake.answer("GET /api/v4/channels/alerts", `{"id":"alerts","team_id":"team","type":"O","delete_at":1}`)
	f.refuse(t, ErrUnavailable, 3)
	f.fake.answer("GET /api/v4/channels/alerts/members/me", "")
	f.refuse(t, ErrUnavailable, 2)
	f.fake.answer("GET /api/v4/users/me", `{"id":"user","is_bot":false}`)
	f.refuse(t, ErrUnavailable, 1)
}

func TestTargetAuthorization(t *testing.T) {
	f := mattermostFixture(t)
	all := f.db.grants
	f.db.d.IsTest = true
	for _, missing := range all {
		f.db.grants = slices.DeleteFunc(slices.Clone(all), func(p string) bool { return p == missing })
		f.refuse(t, messageprofiles.Denied(missing), 0)
	}
	f.db.grants = all
	f.path.before = func() { f.db.grants = nil }
	f.refuse(t, messageprofiles.Denied("destinations:test"), 0)
	f.db.grants = all
	f.path.before = func() { f.db.c.Version++ }
	f.refuse(t, ErrChanged, 0)
	f.path.before = nil
	f.path.after = func() {
		if f.fake.count() == 3 {
			f.db.grants = all[:2]
		}
	}
	f.refuse(t, messageprofiles.Denied("templates:preview"), 3)
	f.db.grants = all
	f.path.after = func() { f.db.d.Name = "changed" }
	f.refuse(t, ErrChanged, 1)
	f.svc.Allow = nil
	f.refuse(t, ErrUnavailable, 0)
	f.req.DestinationID = "invalid"
	f.refuse(t, destinations.ErrNotFound, 0)
	f.req.DestinationID = "DSAAAAAAAAAAA2"
	f.refuse(t, destinations.ErrNotFound, 0)
	f.req.DestinationID = f.db.d.PublicID
	f.db.c.ID++
	f.refuse(t, ErrUnavailable, 0)
	f.db.d.Type = "webhook"
	_, err := f.svc.Preview(t.Context(), f.req)
	if field, ok := errors.AsType[*destinations.FieldError](err); !ok || field.Code != destinations.CodeUnsupported {
		t.Fatalf("webhook = %v", err)
	}
}

func TestTargetSlack(t *testing.T) {
	f := newFixture(t, "slack")
	const (
		auth = "POST /api/auth.test"
		info = "POST /api/conversations.info"
	)
	f.fake.answer(auth, `{"ok":true,"team_id":"T1","bot_id":"B1","user_id":"U1"}`)
	f.fake.answer(info, `{"ok":true,"channel":{"id":"C0ALERTS","name":"alerts","is_member":true}}`)
	got := f.preview(t)
	if got.TeamID != "T1" || got.ChatID != "C0ALERTS" || got.ChatName != "alerts" ||
		got.Capabilities != ownMessages() || f.fake.count() != 2 {
		t.Fatalf("slack = %+v", got)
	}
	f.req.Confirmation = got.Confirmation
	f.fake.answer(auth, `{"ok":true,"team_id":"T1","bot_id":"B2","user_id":"U1"}`)
	f.refuse(t, ErrChanged, 2)
	f.fake.answer(auth, `{"ok":true,"team_id":"T2","bot_id":"B1","user_id":"U1"}`)
	f.refuse(t, ErrChanged, 2)
	f.fake.answer(info, `{"ok":true,"channel":{"id":"C0ALERTS","is_member":false}}`)
	f.refuse(t, ErrUnavailable, 2)
	f.fake.answer(info, `{"ok":true,"channel":{"id":"C0OTHER","is_member":true}}`)
	f.refuse(t, ErrChanged, 2)
	f.fake.answer(auth, `{"ok":true,"team_id":"T1","user_id":"U1"}`)
	f.refuse(t, ErrUnavailable, 1)
}

func TestTargetTelegram(t *testing.T) {
	f := newFixture(t, "telegram")
	const (
		channel = `getChat "@ops"`
		group   = "getChat -1002"
		post    = "getChatMember -1001 42"
		reply   = "getChatMember -1002 42"
		admin   = `{"ok":true,"result":{"status":"administrator"}}`
	)
	f.fake.answer("getMe", `{"ok":true,"result":{"id":42,"is_bot":true}}`)
	f.fake.answer(channel, `{"ok":true,"result":{"id":-1001,"type":"channel","title":"Ops","linked_chat_id":-1002}}`)
	f.fake.answer(group, `{"ok":true,"result":{"id":-1002,"type":"supergroup","title":"Talk","linked_chat_id":-1001}}`)
	f.fake.answer(post, `{"ok":true,"result":{"status":"administrator","can_post_messages":true}}`)
	f.fake.answer(reply, admin)
	got := f.preview(t)
	caps := got.Capabilities
	if got.ChatID != "-1001" || got.DiscussionChatID != "-1002" || got.ChatName != "Ops" || got.DiscussionName != "Talk" ||
		caps.EditRoot || !caps.EditReply || !caps.DeleteRoot || !caps.DeleteReply || caps.DeleteDiscussionCopy || caps.DeleteMaxAgeSeconds == nil ||
		*caps.DeleteMaxAgeSeconds != 172800 || caps.EditMaxAgeSeconds != nil {
		t.Fatalf("telegram = %+v", got)
	}
	f.req.Confirmation = got.Confirmation
	f.fake.answer("getMe", `{"ok":true,"result":{"id":43,"is_bot":true}}`)
	f.fake.answer("getChatMember -1001 43", `{"ok":true,"result":{"status":"administrator","can_post_messages":true}}`)
	f.fake.answer("getChatMember -1002 43", admin)
	f.refuse(t, ErrChanged, 5)
	f.fake.answer("getMe", `{"ok":true,"result":{"id":42,"is_bot":true}}`)
	f.fake.answer(post, `{"ok":true,"result":{"status":"creator"}}`)
	f.refuse(t, ErrChanged, 5)
	f.req.Confirmation = ""
	if !f.preview(t).Capabilities.EditRoot {
		t.Fatal("creator cannot edit")
	}
	f.fake.answer(reply, `{"ok":true,"result":{"status":"administrator","can_delete_messages":true}}`)
	if !f.preview(t).Capabilities.DeleteDiscussionCopy {
		t.Fatal("missing separate right to delete the discussion copy")
	}
	f.fake.answer(reply, `{"ok":true,"result":{"status":"left"}}`)
	f.refuse(t, ErrUnavailable, 5)
	f.fake.answer(post, admin)
	f.refuse(t, ErrUnavailable, 4)
	f.fake.answer(group, `{"ok":true,"result":{"id":-1002,"type":"supergroup","linked_chat_id":-1003}}`)
	f.refuse(t, ErrChanged, 3)
	f.fake.answer(channel, `{"ok":true,"result":{"id":-1003,"type":"channel","linked_chat_id":-1002}}`)
	f.refuse(t, ErrChanged, 2)
	f.fake.answer(channel, `{"ok":true,"result":{"id":-1001,"type":"channel","linked_chat_id":-1004}}`)
	f.refuse(t, ErrChanged, 2)
	f.fake.answer("getMe", `{"ok":true,"result":{"id":42,"is_bot":false}}`)
	f.refuse(t, ErrUnavailable, 1)
}

func TestTargetBridge(t *testing.T) {
	f := newFixture(t, "bridge")
	const (
		info  = "GET /v1/info"
		check = "POST /v1/channels/ops/check"
		start = `{"protocol_version":"1","bridge":{"name":"b","version":"1"},"messenger":{"name":"chat"},
			"user_lookup":"none","event_delivery":["poll"],`
		full = start + `"capabilities":{"edit_thread_replies":true,"delete":{"max_age_seconds":500}},
			"limits":{"max_body_length":1000,"edit_max_age_seconds":600}}`
		minimal = start + `"capabilities":{},"limits":{"max_body_length":1000,"edit_max_age_seconds":null}}`
	)
	f.db.c.BridgeInfo = []byte(minimal)
	f.fake.answer(info, full)
	f.fake.answer(check, `{"name":"Support"}`)
	got := f.preview(t)
	c := got.Capabilities
	if got.ChatID != "ops" || got.ChatName != "Support" || !c.EditRoot || !c.EditReply || !c.DeleteRoot || !c.DeleteReply ||
		c.EditMaxAgeSeconds == nil || *c.EditMaxAgeSeconds != 540 || c.DeleteMaxAgeSeconds == nil || *c.DeleteMaxAgeSeconds != 500 {
		t.Fatalf("bridge = %+v", got)
	}
	f.req.Confirmation = got.Confirmation
	// A second replica activates another held key and re-encrypts the same token.
	next, err := keyring.New([][]byte{bytes.Repeat([]byte{'b'}, keyring.KeySize)}, false)
	if err != nil {
		t.Fatal(err)
	}
	state, err := next.Establish(t.Context(), &keyStore{}, f.svc.Business.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Keys.Open(t.Context(), logging.New(f.log, logging.LevelInfo), state); err != nil {
		t.Fatal(err)
	}
	old := f.db.c.BotTokenKeyID
	f.seal(t, token)
	if old == f.db.c.BotTokenKeyID || f.preview(t).Confirmation != got.Confirmation || f.fake.count() != 4 {
		t.Fatal("re-encryption invalidated the same bot or skipped a fresh read")
	}
	f.seal(t, "different-bot")
	f.refuse(t, ErrChanged, 0)
	f.seal(t, token)
	f.fake.answer(check, `{"name":"Engineering"}`)
	f.refuse(t, ErrChanged, 2)
	f.fake.answer(check, `{"name":"Support"}`)
	f.fake.answer(info, strings.Replace(full, "600", "900", 1))
	f.refuse(t, ErrChanged, 2)
	f.fake.answer(info, minimal)
	f.refuse(t, ErrChanged, 2)
	f.req.Confirmation = ""
	if c := f.preview(t).Capabilities; c != (Capabilities{Publish: true, Reply: true, EditRoot: true}) {
		t.Fatalf("minimal info = %+v", c)
	}
	f.fake.answer(check, "")
	f.refuse(t, ErrUnavailable, 2)
	f.fake.answer(info, strings.Replace(minimal, `"capabilities":`, `"roles":["gateway"],"capabilities":`, 1))
	f.refuse(t, ErrUnavailable, 1)
	f.fake.answer(info, "{}")
	f.refuse(t, ErrUnavailable, 1)
}

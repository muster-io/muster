// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Package fakebridge is the fake bridge of the Bridge protocol (api/bridge.yaml) for tests and `muster dev`. It serves
// three bots, one per published token, each with its own state, as the protocol's "one token, one bot" asks: Token,
// which the demo Connection "Example Bridge" of `muster dev` uses, SecondToken, and GatewayToken, a Notification
// gateway whose info declares only the role gateway, which the demo Connection "Example Gateway" uses. getInfo answers
// the configured info — the messenger "Example chat", every feature on and both event delivery modes by default; for
// the gateway bot, the provider "Example Gateway" without a messenger's features, with no user lookup — with the roles
// /_fake/config sets for the token, none for the first two bots by default, as a bridge written before roles existed
// sends it; sendNotification records the notifications of each bot (notifications.go), and a bot without the role
// messenger answers 501 to the operations of a messenger; every operation is served under GatewayPrefix too;
// checkChannel answers the configured channels (channels.go), postMessage, editMessage and replyInThread keep the
// messages of each bot with their edits and Thread replies, and deleteMessage marks a message of the bot deleted,
// without a message_deleted event, answering 204 also for one already deleted, of the other bot or unknown
// (messages.go), pollEvents and answerEvent serve the events of each bot (events.go), findUsers and sendDirectMessage
// serve Account links by code (people.go), and every request with any other token, none or a revoked one gets 401.
// Operations that no story has added yet answer 501.
//
// Each bot keeps the Idempotency-Key of every post and Thread reply that succeeded and answers a repeated key with
// its first result and replayed: true, unless replays are turned off, as for a bridge that lost its keys. The faults
// of the harness script the rest: a problem with a class is a fault's body with the content type
// application/problem+json, and a fault with a delay_ms and no status posts and then holds the answer, so that a
// client that stops waiting retries into a replay.
//
// Events are what people do in the fake messenger, made through control endpoints, each queued for the bot of its
// message under the id e<N>: POST /_fake/press {message_id, user_id, button[, data][, occurred_at][, bot]} presses the
// button of that label in the message's latest content, or a Thread reply's, with its data unchanged, or sends the data
// given; POST /_fake/thread-message {message_id, user_id, text[, occurred_at]} writes in the Thread of a message; and
// DELETE /_fake/messages/{id} deletes a message, which queues message_deleted when capabilities.deletion_events is on;
// and POST /_fake/link {user_id, token[, bot][, occurred_at]} sends an Account link token to the bot bot, 1 by default,
// which queues account_link. The people are alice (u-alice, "Alice Smith", alice@example.org), bob (u-bob, "Bob Brown",
// bob@example.org) and vera (u-vera, "Vera Viewer", vera@example.org).
// pollEvents answers the events of the token's bot after the cursor, the index of the next event, and waits up to
// wait seconds for one when there are none; answerEvent records each answer and where it was shown — the answer to an
// account_link event in the direct chat with the bot. With push set in
// /_fake/config to {url, secret}, every later event of either bot is also posted to that one url, in order and signed
// as Standard Webhooks does with the secret, retried with a back-off until it is answered 204, and dropped on 400;
// push null stops pushing and drops what waits. Close stops the pusher.
//
// The control endpoints under /_fake/ come from the fake-server harness (requests, faults) and add GET and PUT
// /_fake/config: the protocol version, the capabilities, the limits, the user lookup, the link_url_template, the event
// delivery modes, the revoked tokens, a padding that makes info larger, the channels, which the bots share, replays,
// the push target, the people the bot cannot write to, the roles of each bot and whether the bots ignore the `order`
// of a layout; GET /_fake/messages, the messages of both bots with their edits and replies, and DELETE
// /_fake/messages/{id}, which deletes a message as a person would; the event endpoints above; GET /_fake/events, the
// events of both bots with their bot; GET /_fake/answers, the answers Muster made; and GET /_fake/direct-messages, the
// direct messages the bots sent; GET /_fake/notifications, the notifications the bots sent, and POST
// /_fake/acknowledge {notification_id[, occurred_at][, data][, bot]}, which
// acknowledges one as its person would and queues notification_acknowledged with its action data, or the data given,
// for its bot, or the bot given, and {event_id} queues that earlier event again under its id (notifications.go). The
// fake answers what it is configured to, also when that breaks the protocol, so that the checks of Muster can be tried
// against a broken bridge.
package fakebridge

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oapi-codegen/nullable"

	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
)

// The published tokens of the three bots.
const (
	Token        = "muster-dev-bridge-token"   //nolint:gosec // G101: the published development token of the fake
	SecondToken  = "muster-dev-bridge-token-b" //nolint:gosec // G101: the published development token of the fake
	GatewayToken = "muster-dev-gateway-token"  //nolint:gosec // G101: the published development token of the fake
)

// What getInfo names; GatewayName is the provider the gateway bot names as its messenger.
const (
	MessengerName = "Example chat"
	GatewayName   = "Example Gateway"
	BridgeName    = "Example bridge"
	BridgeVersion = "1.0.0"
)

// gatewayMaxBodyLength is limits.max_body_length of the gateway bot, the protocol's floor: it posts no messages.
const gatewayMaxBodyLength = 500

// GatewayPrefix is a path prefix under which the fake serves the protocol too, which the demo Connection "Example
// Gateway" of `muster dev` has in its base URL: the faults of the harness and the requests that tests count match the
// paths without it, so that the polls of that Connection never take a fault a test scripted for another Connection's.
const GatewayPrefix = "/gateway"

// MaxPadding bounds info_padding_bytes: enough for an info larger than the 4 MiB the outbound client reads.
const MaxPadding = 8 << 20

// defaultConfig is the configuration of a new fake, in the form GET /_fake/config shows it.
const defaultConfig = `{
  "protocol_version": "1",
  "capabilities": {
    "buttons": {"max_per_message": 10, "max_per_row": 5, "data_max_bytes": 64,
      "styles": ["primary", "danger", "neutral", "success"]},
    "thread_messages": "all",
    "direct_messages": {"bot_can_start": true},
    "private_answers": ["ephemeral", "popup"],
    "native_mentions": true,
    "quiet_messages": true,
    "status_color": true,
    "delete": {"max_age_seconds": null},
    "deletion_events": true
  },
  "limits": {"max_body_length": 4000, "edit_max_age_seconds": null},
  "user_lookup": "login",
  "link_url_template": null,
  "event_delivery": ["poll", "push"],
  "revoked": [],
  "info_padding_bytes": 0,
  "channels": {"ch-alerts": "alerts", "ch-alerts-prod": "alerts-prod", "ch-nobot": null},
  "replays": true,
  "push": null,
  "dm_blocked": [],
  "roles": {"muster-dev-gateway-token": ["gateway"]},
  "ignore_order": false
}`

// Config is the configuration of the fake, as GET and PUT /_fake/config show it. ProtocolVersion, Capabilities, Limits,
// UserLookup, LinkURLTemplate — left out while nil — and EventDelivery are served in info as they are, also when they
// break the protocol; UserLookup is also the kind of handle findUsers searches by and the events carry; Revoked tokens
// get 401; InfoPaddingBytes adds a member "padding" of that many bytes to info, which the protocol allows and Muster
// ignores, to make it larger. Channels are the channels checkChannel knows, by id: the name of one the bot can use, or
// null for one it cannot; any other id is one it cannot use either; postMessage posts only to a channel the bot can
// use. With Replays, a repeated Idempotency-Key answers the first result; without, every request posts again. Push is
// where the events of both bots are pushed to, nil for nowhere. DMBlocked are the people, by external id, to whom the
// bots cannot send a direct message. Roles are the roles the info of each bot declares, by its token; a bot without an
// entry declares none, which the protocol reads as messenger. With IgnoreOrder, the bots drop the `order` of every
// layout they receive before they check and keep the message, as a bridge that ignores `order` does; without, they
// keep it, refusing as invalid an order that does not name the four blocks once each.
type Config struct {
	ProtocolVersion  string                    `json:"protocol_version"`
	Capabilities     gen.Capabilities          `json:"capabilities"`
	Limits           gen.Limits                `json:"limits"`
	UserLookup       gen.InfoUserLookup        `json:"user_lookup"`
	LinkURLTemplate  *string                   `json:"link_url_template"`
	EventDelivery    []gen.InfoEventDelivery   `json:"event_delivery"`
	Revoked          []string                  `json:"revoked"`
	InfoPaddingBytes int                       `json:"info_padding_bytes"`
	Channels         map[string]*string        `json:"channels"`
	Replays          bool                      `json:"replays"`
	Push             *PushTarget               `json:"push"`
	DMBlocked        []string                  `json:"dm_blocked"`
	Roles            map[string][]gen.InfoRole `json:"roles"`
	IgnoreOrder      bool                      `json:"ignore_order"`
}

// configPatch is a PUT of /_fake/config: each field given replaces the whole value, the others are kept, except
// channels, whose entries are added or replaced one by one: a name adds or renames a channel, null forbids it; push
// null stops pushing, and link_url_template null removes the link; and roles, which with token replace the roles of
// that bot only, null removing them, so that its info declares none.
type configPatch struct {
	Token            string                            `json:"token"`
	Roles            nullable.Nullable[[]gen.InfoRole] `json:"roles"`
	ProtocolVersion  *string                           `json:"protocol_version"`
	Capabilities     *gen.Capabilities                 `json:"capabilities"`
	Limits           *gen.Limits                       `json:"limits"`
	UserLookup       *gen.InfoUserLookup               `json:"user_lookup"`
	LinkURLTemplate  nullable.Nullable[string]         `json:"link_url_template"`
	EventDelivery    *[]gen.InfoEventDelivery          `json:"event_delivery"`
	Revoked          *[]string                         `json:"revoked"`
	InfoPaddingBytes *int                              `json:"info_padding_bytes"`
	Channels         map[string]*string                `json:"channels"`
	Replays          *bool                             `json:"replays"`
	Push             nullable.Nullable[PushTarget]     `json:"push"`
	DMBlocked        *[]string                         `json:"dm_blocked"`
	IgnoreOrder      *bool                             `json:"ignore_order"`
}

// DefaultConfig is the configuration of a new fake: protocol version 1, every feature on, a body of up to 4000 code
// points, edits that never expire, user lookup by login, no link_url_template, both event delivery modes, the channels
// ChannelAlerts and ChannelAlertsProd that the bot can use and ChannelNoBot that it cannot, replays on, no push target,
// nobody the bot cannot write to, and the `order` of each layout kept.
func DefaultConfig() Config {
	var c Config
	if err := json.Unmarshal([]byte(defaultConfig), &c); err != nil {
		panic(fmt.Sprintf("fakebridge: the default configuration: %v", err))
	}
	return c
}

// bot is the state of one bot, named by its token, apart from the other bots': its number, 1 for Token, 2 for
// SecondToken and 3 for GatewayToken, which /_fake/messages shows in place of the token, whether its info is the
// gateway's, the answers of its Idempotency-Keys, and its events in the order they happened, whose index is the cursor
// of pollEvents, with the channel that a new event closes to wake the long polls.
type bot struct {
	token   string
	n       int
	gateway bool
	keys    map[string]stored
	events  []json.RawMessage
	changed chan struct{}
}

// Fake is the fake bridge.
type Fake struct {
	*fakeserver.Server

	api    *http.ServeMux
	client *http.Client

	mu     sync.Mutex
	config Config
	bots   map[string]*bot
	// messages are the messages of both bots in the order they were posted; posted and replies count the ids given.
	messages []*Message
	posted   int
	replies  int
	// events are the events of both bots in the order they happened, sent the events by id and eventIDs counts the
	// ids given; answers are the answers Muster made; directMessages the direct messages the bots sent.
	events         []Event
	sent           map[string]sent
	eventIDs       int
	answers        []Answer
	directMessages []DirectMessage
	// notifications are the notifications the bots sent, in order.
	notifications []Notification
	// toPush are the events waiting to be pushed; a pusher runs while pushing, in pushCtx, which pushStop ends and
	// pushers waits for; pushWake makes it retry at once after the target changed; pushStopped once the fake closed.
	toPush      []pending
	pushing     bool
	pushCtx     context.Context
	pushStop    context.CancelFunc
	pushers     sync.WaitGroup
	pushWake    chan struct{}
	pushStopped bool
}

// New returns the fake with DefaultConfig.
func New() *Fake {
	f := &Fake{api: http.NewServeMux(), config: DefaultConfig(), bots: map[string]*bot{
		Token:       {token: Token, n: 1, keys: map[string]stored{}, changed: make(chan struct{})},
		SecondToken: {token: SecondToken, n: 2, keys: map[string]stored{}, changed: make(chan struct{})},
		GatewayToken: {token: GatewayToken, n: 3, gateway: true, keys: map[string]stored{},
			changed: make(chan struct{})}},
		sent: map[string]sent{}, pushWake: make(chan struct{}, 1),
		client: &http.Client{Timeout: pushTimeout + time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}}
	f.api.HandleFunc("GET /v1/info", f.getInfo)
	f.api.HandleFunc("POST /v1/channels/{channel_id}/check", f.checkChannel)
	f.api.HandleFunc("POST /v1/messages", f.postMessage)
	f.api.HandleFunc("PATCH /v1/messages/{message_id}", f.editMessage)
	f.api.HandleFunc("DELETE /v1/messages/{message_id}", f.deleteBotMessage)
	f.api.HandleFunc("POST /v1/messages/{message_id}/thread-replies", f.replyInThread)
	f.api.HandleFunc("PATCH /v1/thread-replies/{reply_id}", f.editThreadReply)
	f.api.HandleFunc("GET /v1/events", f.pollEvents)
	f.api.HandleFunc("POST /v1/answers", f.answerEvent)
	f.api.HandleFunc("GET /v1/users", f.findUsers)
	f.api.HandleFunc("POST /v1/direct-messages", f.sendDirectMessage)
	f.api.HandleFunc("PUT /v1/direct-messages/{message_id}", f.editDirectMessage)
	f.api.HandleFunc("POST /v1/notifications", f.sendNotification)
	f.api.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, http.StatusNotImplemented, gen.ErrorClassInvalid,
			r.Method+" "+r.URL.Path+" is not implemented by the fake bridge")
	})
	f.Server = fakeserver.New("bridge", http.HandlerFunc(f.serve))
	f.HandleControl("GET /_fake/config", func(w http.ResponseWriter, _ *http.Request) {
		fakeserver.WriteJSON(w, http.StatusOK, f.Config())
	})
	f.HandleControl("PUT /_fake/config", f.putConfig)
	f.HandleControl("GET /_fake/messages", func(w http.ResponseWriter, _ *http.Request) {
		fakeserver.WriteJSON(w, http.StatusOK, f.Messages())
	})
	f.HandleControl("DELETE /_fake/messages/{id}", f.deleteMessage)
	f.HandleControl("POST /_fake/press", f.postPress)
	f.HandleControl("POST /_fake/thread-message", f.postThreadMessage)
	f.HandleControl("GET /_fake/events", func(w http.ResponseWriter, _ *http.Request) {
		fakeserver.WriteJSON(w, http.StatusOK, f.Events())
	})
	f.HandleControl("GET /_fake/answers", func(w http.ResponseWriter, _ *http.Request) {
		fakeserver.WriteJSON(w, http.StatusOK, f.Answers())
	})
	f.HandleControl("POST /_fake/link", f.postLink)
	f.HandleControl("GET /_fake/direct-messages", func(w http.ResponseWriter, _ *http.Request) {
		fakeserver.WriteJSON(w, http.StatusOK, f.DirectMessages())
	})
	f.HandleControl("GET /_fake/notifications", func(w http.ResponseWriter, _ *http.Request) {
		fakeserver.WriteJSON(w, http.StatusOK, f.Notifications())
	})
	f.HandleControl("POST /_fake/acknowledge", f.postAcknowledge)
	return f
}

// Close stops the pusher, waiting for it until ctx ends, and then the server.
func (f *Fake) Close(ctx context.Context) error {
	f.stopPushing()
	stopped := make(chan struct{})
	go func() {
		f.pushers.Wait()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-ctx.Done():
	}
	return f.Server.Close(ctx)
}

// Config is the configuration in force.
func (f *Fake) Config() Config {
	f.mu.Lock()
	defer f.mu.Unlock()
	return clone(f.config)
}

// SetConfig replaces the whole configuration; it fails on a padding outside 0…MaxPadding and on a push target the fake
// cannot push to. A pusher for a new target starts with the next event.
func (f *Fake) SetConfig(c Config) error {
	if err := checkPadding(c.InfoPaddingBytes); err != nil {
		return err
	}
	if c.Push != nil {
		if err := c.Push.check(); err != nil {
			return err
		}
	}
	c = clone(normalize(c))
	f.mu.Lock()
	defer f.mu.Unlock()
	old := f.config.Push
	f.config = c
	f.retarget(old)
	return nil
}

func checkPadding(n int) error {
	if n < 0 || n > MaxPadding {
		return fmt.Errorf("info_padding_bytes is from 0 to %d", MaxPadding)
	}
	return nil
}

// normalize returns c with the nullable members it leaves out set to null, as the protocol requires them, where JSON
// would show them as 0, and with no channels and nobody blocked rather than none at all.
func normalize(c Config) Config {
	if c.Channels == nil {
		c.Channels = map[string]*string{}
	}
	if c.DMBlocked == nil {
		c.DMBlocked = []string{}
	}
	if c.Roles == nil {
		c.Roles = map[string][]gen.InfoRole{}
	}
	if !c.Limits.EditMaxAgeSeconds.IsSpecified() {
		c.Limits.EditMaxAgeSeconds = nullable.NewNullNullable[int]()
	}
	if d := c.Capabilities.Delete; d != nil && !d.MaxAgeSeconds.IsSpecified() {
		nd := *d
		nd.MaxAgeSeconds = nullable.NewNullNullable[int]()
		c.Capabilities.Delete = &nd
	}
	return c
}

// clone copies c deeply: the capabilities and limits hold pointers and maps.
func clone(c Config) Config {
	b, err := json.Marshal(c)
	if err == nil {
		var out Config
		if err = json.Unmarshal(b, &out); err == nil {
			return out
		}
	}
	panic(fmt.Sprintf("fakebridge: copy the configuration: %v", err))
}

func (f *Fake) putConfig(w http.ResponseWriter, r *http.Request) {
	var p configPatch
	if err := fakeserver.DecodeJSON(w, r, &p); err != nil {
		fakeserver.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if p.InfoPaddingBytes != nil {
		if err := checkPadding(*p.InfoPaddingBytes); err != nil {
			fakeserver.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if p.Roles.IsSpecified() != (p.Token != "") {
		fakeserver.WriteError(w, http.StatusBadRequest, "roles and token go together")
		return
	}
	if _, ok := f.bots[p.Token]; p.Token != "" && !ok {
		fakeserver.WriteError(w, http.StatusBadRequest, "token is not one of the fake's bots")
		return
	}
	var push *PushTarget
	if p.Push.IsSpecified() && !p.Push.IsNull() {
		target := p.Push.MustGet()
		if err := target.check(); err != nil {
			fakeserver.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		push = &target
	}
	f.mu.Lock()
	c := f.config
	if p.ProtocolVersion != nil {
		c.ProtocolVersion = *p.ProtocolVersion
	}
	if p.Capabilities != nil {
		c.Capabilities = *p.Capabilities
	}
	if p.Limits != nil {
		c.Limits = *p.Limits
	}
	if p.UserLookup != nil {
		c.UserLookup = *p.UserLookup
	}
	if p.LinkURLTemplate.IsSpecified() {
		c.LinkURLTemplate = nil
		if v, err := p.LinkURLTemplate.Get(); err == nil {
			c.LinkURLTemplate = &v
		}
	}
	if p.DMBlocked != nil {
		c.DMBlocked = *p.DMBlocked
	}
	if p.EventDelivery != nil {
		c.EventDelivery = *p.EventDelivery
	}
	if p.Revoked != nil {
		c.Revoked = *p.Revoked
	}
	if p.InfoPaddingBytes != nil {
		c.InfoPaddingBytes = *p.InfoPaddingBytes
	}
	if p.Replays != nil {
		c.Replays = *p.Replays
	}
	if p.IgnoreOrder != nil {
		c.IgnoreOrder = *p.IgnoreOrder
	}
	if p.Roles.IsSpecified() {
		roles := maps.Clone(c.Roles)
		if roles == nil {
			roles = map[string][]gen.InfoRole{}
		}
		delete(roles, p.Token)
		if v, err := p.Roles.Get(); err == nil {
			roles[p.Token] = v
		}
		c.Roles = roles
	}
	if len(p.Channels) > 0 {
		channels := maps.Clone(c.Channels)
		if channels == nil {
			channels = map[string]*string{}
		}
		maps.Copy(channels, p.Channels)
		c.Channels = channels
	}
	old := c.Push
	if p.Push.IsSpecified() {
		c.Push = push
	}
	f.config = normalize(c)
	f.retarget(old)
	f.startPusher(r.Context())
	f.mu.Unlock()
	fakeserver.WriteJSON(w, http.StatusOK, f.Config())
}

// botKey is the key of the request's bot in its context.
type botKey struct{}

// serve answers the requests of the protocol, also under GatewayPrefix: 401 unless the bearer token is one of a bot
// and not revoked, and 501 to an operation of a messenger for a bot whose info lacks the role messenger, as a
// gateway alone serves only info, events, answers and notifications; the handlers find the bot in the request's
// context.
func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	b, ok := f.botOf(r)
	if !ok {
		writeProblem(w, http.StatusUnauthorized, gen.ErrorClassForbidden, "Unauthorized")
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), botKey{}, b))
	if rest, ok := strings.CutPrefix(r.URL.Path, GatewayPrefix+"/"); ok {
		u := *r.URL
		u.Path, u.RawPath = "/"+rest, strings.TrimPrefix(r.URL.RawPath, GatewayPrefix)
		r.URL = &u
	}
	f.mu.Lock()
	messenger := f.hasRole(b, gen.Messenger)
	f.mu.Unlock()
	if !messenger && messengerOperation(r.URL.Path) {
		writeProblem(w, http.StatusNotImplemented, gen.ErrorClassInvalid,
			r.Method+" "+r.URL.Path+" is served by a bot in the role messenger only")
		return
	}
	f.api.ServeHTTP(w, r)
}

// messengerOperation reports whether path is an operation that only a bridge in the role messenger serves: the
// channels, the messages and their Thread replies, and the people with their direct messages.
func messengerOperation(path string) bool {
	for _, p := range []string{"/v1/channels/", "/v1/messages", "/v1/thread-replies/", "/v1/users", "/v1/direct-messages"} {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return false
}

// botOf is the bot of the request's bearer token; false for no token, another one or a revoked one.
func (f *Fake) botOf(r *http.Request) (*bot, bool) {
	scheme, token, found := strings.Cut(r.Header.Get("Authorization"), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return nil, false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.bots[token]
	if !ok || slices.Contains(f.config.Revoked, token) {
		return nil, false
	}
	return b, true
}

// info is the answer of getInfo: Info, and the padding when one is configured.
type info struct {
	gen.Info
	Padding string `json:"padding,omitempty"`
}

// getInfo answers the info of the request's bot: the configured one, or the gateway's — the provider GatewayName, no
// capabilities, the protocol's floor of max_body_length, no user lookup and no link — each with the roles of its token,
// none when it has no entry.
func (f *Fake) getInfo(w http.ResponseWriter, r *http.Request) {
	c, b := f.Config(), botFrom(r)
	i := info{Info: gen.Info{ProtocolVersion: gen.InfoProtocolVersion(c.ProtocolVersion), Capabilities: c.Capabilities,
		Limits: c.Limits, UserLookup: c.UserLookup, EventDelivery: c.EventDelivery},
		Padding: strings.Repeat("x", c.InfoPaddingBytes)}
	i.Bridge.Name, i.Bridge.Version, i.Messenger.Name = BridgeName, BridgeVersion, MessengerName
	if c.LinkURLTemplate != nil && !b.gateway {
		i.LinkUrlTemplate = nullable.NewNullableWithValue(*c.LinkURLTemplate)
	}
	if b.gateway {
		i.Messenger.Name, i.Capabilities, i.UserLookup = GatewayName, gen.Capabilities{}, gen.None
		i.Limits = gen.Limits{MaxBodyLength: gatewayMaxBodyLength, EditMaxAgeSeconds: nullable.NewNullNullable[int]()}
	}
	if roles, ok := c.Roles[b.token]; ok {
		i.Roles = &roles
	}
	fakeserver.WriteJSON(w, http.StatusOK, i)
}

// hasRole reports whether the info of the bot b declares the role, messenger when it declares none. f.mu is held.
func (f *Fake) hasRole(b *bot, role gen.InfoRole) bool {
	roles, ok := f.config.Roles[b.token]
	if !ok {
		return role == gen.Messenger
	}
	return slices.Contains(roles, role)
}

// writeProblem answers a problem of the protocol (RFC 9457) with its class.
func writeProblem(w http.ResponseWriter, status int, class gen.ErrorClass, title string) {
	writeProblemDetail(w, status, class, title, "")
}

// writeProblemDetail is writeProblem with a detail, none when it is empty.
func writeProblemDetail(w http.ResponseWriter, status int, class gen.ErrorClass, title, detail string) {
	p := gen.Problem{Title: &title, Status: &status, Class: &class}
	if detail != "" {
		p.Detail = &detail
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(p)
}

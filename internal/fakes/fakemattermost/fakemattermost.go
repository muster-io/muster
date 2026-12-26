// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Package fakemattermost is the fake Mattermost server. It answers the REST API v4 calls Muster makes for its bot user
// as Mattermost 11.2.2 does in the verified facts (F-022 to F-032, F-054 to F-058, F-062 to F-064): a team with three
// channels and two people, posts, Thread replies, edits, ephemeral posts — refused with 403 unless the bot is a system
// admin — the system roles with their permissions, direct messages, notifications, button presses sent to the
// integration URL with the ephemeral_text of their answers, the rate limit, and the system ping, which answers without
// a token (F-069), and the custom groups GroupPayments and GroupDevops (F-121 to F-123), which GET /api/v4/groups
// lists to any bot unless groups_forbidden is configured. Every other call is recorded and answered 501. The control endpoints under /_fake/ list what
// happened and change the fixtures: posts, notifications, ephemeral posts, presses, the server log, channel members,
// archived channels, the server configuration, and the direct messages of the bots, which the posts leave out.
//
// The server has two bot users: SecondBotToken is the second bot, every other accepted token the first. The bot of the
// request's token is the one the API acts as: it reads itself and its channels, posts, edits, sends ephemeral posts,
// opens direct channels and presses. Both bots share the system admin flag of the configuration.
package fakemattermost

import (
	"crypto/rand"
	"encoding/json"
	"maps"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/muster-io/muster/internal/fakes/fakeserver"
)

// The fixtures: the bot, the people, the team and its channels.
const (
	BotUserID   = "musterdevbotuserfake000000"
	BotUsername = "muster-dev-bot"

	// SecondBotUserID is the second bot user, of SecondBotToken; it is a member of ChannelAlerts only.
	SecondBotUserID   = "musterdevbotbuserfake00000"
	SecondBotUsername = "muster-dev-bot-b"
	SecondBotToken    = "muster-dev-mattermost-token-b" //nolint:gosec // G101: the published development token of the fake

	AliceUserID   = "u-alice"
	AliceUsername = "alice"
	BobUserID     = "u-bob"
	BobUsername   = "bob"
	// DanaUserID is a person in no channel, whom only direct messages reach.
	DanaUserID   = "u-dana"
	DanaUsername = "dana"
	// IvanUserID is the On-call whom the Pages of Escalation chains mention (C-32.FR-9), a member of no channel.
	IvanUserID   = "u-ivan"
	IvanUsername = "ivan"
	// PetrUserID is a second On-call whom the Pages mention, of another Team, a member of no channel: two Assignees
	// with their Teams (C-32.FR-12).
	PetrUserID   = "u-petr"
	PetrUsername = "petr"

	TeamID   = "team-dev"
	TeamName = "dev"

	// ChannelDirect is the type of a direct channel of two people (F-028).
	ChannelDirect = "D"

	ChannelAlerts     = "ch-alerts"
	ChannelAlertsProd = "ch-alerts-prod"
	// ChannelNoBot is a channel the bot is not a member of.
	ChannelNoBot = "ch-nobot"

	// The channels of the checks of routing to Teams by Severity (C-26): operations' and two Teams', for critical
	// Alert Groups and below critical; the bot is a member of each.
	ChannelInfraCritical    = "ch-infra-critical"
	ChannelInfraNotice      = "ch-infra-notice"
	ChannelPaymentsCritical = "ch-payments-critical"
	ChannelPaymentsNotice   = "ch-payments-notice"
	ChannelSearchNotice     = "ch-search-notice"
)

// teamChannels are the channels of the checks of routing to Teams, each named as its id without ch-.
var teamChannels = []string{ChannelInfraCritical, ChannelInfraNotice, ChannelPaymentsCritical, ChannelPaymentsNotice,
	ChannelSearchNotice}

const (
	// Version is the Mattermost version the facts were verified on.
	Version = "11.2.2"
	// MaxPostSize is the longest post message in characters (F-057).
	MaxPostSize = 16_383
	// DefaultPressTimeout is how long the server waits for the answer to a press (F-032).
	DefaultPressTimeout = 30 * time.Second

	// The rate limit once it is on (F-030): 10 requests per second per client address, with a burst of 100 on top of
	// the request itself, which Mattermost reports as X-Ratelimit-Limit 101 (F-031).
	RateLimitPerSecond = 10
	RateLimitBurst     = 100

	// ActionIntegrationError is what a person sees when a press fails (F-022).
	ActionIntegrationError = "Action integration error"

	maxBody = 4 << 20
)

// Fake is the fake Mattermost server. Set PressTimeout and Now before it serves.
type Fake struct {
	*fakeserver.Server
	// PressTimeout bounds the wait for an integration's answer to a press; DefaultPressTimeout unless changed.
	PressTimeout time.Duration
	// Now is the fake's time, of posts, records and the rate limit; nil is the system time.
	Now func() time.Time

	api    *http.ServeMux
	client *http.Client

	mu sync.Mutex
	st state
}

// state is everything the fake changes; reset puts the fixtures back.
type state struct {
	config        Config
	channels      map[string]*Channel
	members       map[string]map[string]bool
	posts         map[string]*post
	order         []string
	ephemeral     []Ephemeral
	notifications []Notification
	presses       []Press
	log           []LogEntry
	buckets       map[string]*bucket
}

// Config is the part of the server configuration the fake models, as GET and PUT /_fake/config show it.
type Config struct {
	DeleteAt map[string]int64 `json:"delete_at,omitempty"`
	// AllowedUntrustedInternalConnections lists host names, IP addresses and CIDR ranges, separated by spaces or
	// commas, that presses may call although they resolve to a reserved address (F-022).
	AllowedUntrustedInternalConnections string          `json:"allowed_untrusted_internal_connections"`
	RateLimit                           RateLimitConfig `json:"rate_limit"`
	// RevokedTokens are refused with 401; every other non-empty token is the bot's.
	RevokedTokens []string `json:"revoked_tokens"`
	// BotSystemAdmin gives the bot the system admin role. Off by default, as for a bot with the role Member, which
	// gets 403 from POST /api/v4/posts/ephemeral (F-063).
	BotSystemAdmin bool `json:"bot_system_admin"`
	// GroupsForbidden makes GET /api/v4/groups answer 403 api.context.permissions.app_error, as for a bot whose role
	// may not read groups. Off by default: a bot with the role Member reads them (F-122).
	GroupsForbidden bool `json:"groups_forbidden"`
}

type RateLimitConfig struct {
	Enabled bool `json:"enabled"`
}

type configPatch struct {
	DeleteAt                            map[string]int64 `json:"delete_at"`
	AllowedUntrustedInternalConnections *string          `json:"allowed_untrusted_internal_connections"`
	RateLimit                           *struct {
		Enabled *bool `json:"enabled"`
	} `json:"rate_limit"`
	RevokedTokens   *[]string `json:"revoked_tokens"`
	BotSystemAdmin  *bool     `json:"bot_system_admin"`
	GroupsForbidden *bool     `json:"groups_forbidden"`
}

// User is a Mattermost user as the API shows it.
type User struct {
	DeleteAt  int64  `json:"delete_at"`
	ID        string `json:"id"`
	Username  string `json:"username"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Roles     string `json:"roles"`
}

type Team struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Type        string `json:"type"`
}

// Channel is a channel as the API shows it; DeleteAt is set once it is archived.
type Channel struct {
	ID          string `json:"id"`
	TeamID      string `json:"team_id"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Type        string `json:"type"`
	DeleteAt    int64  `json:"delete_at"`
}

// LogEntry is a line of the server log, as GET /_fake/server-log lists it.
type LogEntry struct {
	AtMs    int64  `json:"at_ms"`
	Level   string `json:"level"`
	Message string `json:"message"`
}

var (
	users = []User{
		{ID: BotUserID, Username: BotUsername, IsBot: true, Roles: "system_user"},
		{ID: SecondBotUserID, Username: SecondBotUsername, IsBot: true, Roles: "system_user"},
		{ID: AliceUserID, Username: AliceUsername, FirstName: "Alice", Roles: "system_user"},
		{ID: BobUserID, Username: BobUsername, FirstName: "Bob", Roles: "system_user"},
		{ID: DanaUserID, Username: DanaUsername, FirstName: "Dana", Roles: "system_user"},
		{ID: IvanUserID, Username: IvanUsername, FirstName: "Ivan", Roles: "system_user"},
		{ID: PetrUserID, Username: PetrUsername, FirstName: "Petr", Roles: "system_user"},
	}
	devTeam = Team{ID: TeamID, Name: TeamName, DisplayName: "Dev", Type: "O"}
)

func userByID(id string) (User, bool) {
	i := slices.IndexFunc(users, func(u User) bool { return u.ID == id })
	if i < 0 {
		return User{}, false
	}
	return users[i], true
}

func userByName(name string) (User, bool) {
	i := slices.IndexFunc(users, func(u User) bool { return strings.EqualFold(u.Username, name) })
	if i < 0 {
		return User{}, false
	}
	return users[i], true
}

func fixtures() state {
	channels := map[string]*Channel{}
	for _, c := range []Channel{
		{ID: ChannelAlerts, Name: "alerts", DisplayName: "Alerts"},
		{ID: ChannelAlertsProd, Name: "alerts-prod", DisplayName: "Alerts prod"},
		{ID: ChannelNoBot, Name: "no-bot", DisplayName: "No bot"},
	} {
		c.TeamID, c.Type = TeamID, "O"
		channels[c.ID] = &c
	}
	for _, id := range teamChannels {
		name := strings.TrimPrefix(id, "ch-")
		channels[id] = &Channel{ID: id, Name: name, DisplayName: name, TeamID: TeamID, Type: "O"}
	}
	everyone := func(withBot bool) map[string]bool {
		m := map[string]bool{AliceUserID: true, BobUserID: true}
		if withBot {
			m[BotUserID] = true
		}
		return m
	}
	members := map[string]map[string]bool{
		ChannelAlerts:     withSecondBot(everyone(true)),
		ChannelAlertsProd: everyone(true),
		ChannelNoBot:      everyone(false),
	}
	for _, id := range teamChannels {
		members[id] = everyone(true)
	}
	return state{
		config:   Config{RevokedTokens: []string{}},
		channels: channels,
		members:  members,
		posts:    map[string]*post{},
		buckets:  map[string]*bucket{},
	}
}

func withSecondBot(m map[string]bool) map[string]bool {
	m[SecondBotUserID] = true
	return m
}

// botOf returns the user id of the bot the request's token belongs to.
func botOf(r *http.Request) string {
	_, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if strings.TrimSpace(token) == SecondBotToken {
		return SecondBotUserID
	}
	return BotUserID
}

func isBot(id string) bool {
	u, ok := userByID(id)
	return ok && u.IsBot
}

func New() *Fake {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	f := &Fake{
		PressTimeout: DefaultPressTimeout,
		api:          http.NewServeMux(),
		client: &http.Client{
			Transport: t,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		st: fixtures(),
	}
	f.Server = fakeserver.New("Mattermost", http.HandlerFunc(f.serve))

	f.api.HandleFunc("GET "+publicPath, handleSystemPing)
	f.api.HandleFunc("GET /api/v4/users/{user_id}", f.handleUser)
	f.api.HandleFunc("GET /api/v4/users/me", f.handleMe)
	f.api.HandleFunc("GET /api/v4/users/username/{username}", f.handleUserByName)
	f.api.HandleFunc("GET /api/v4/users/me/teams", f.handleMyTeams)
	f.api.HandleFunc("GET /api/v4/users/me/teams/{team_id}/channels", f.handleMyChannels)
	f.api.HandleFunc("GET /api/v4/teams/{team_id}", f.handleTeam)
	f.api.HandleFunc("GET /api/v4/channels/{channel_id}", f.handleChannel)
	f.api.HandleFunc("GET /api/v4/channels/{channel_id}/members/me", f.handleMyMembership)
	f.api.HandleFunc("POST /api/v4/channels/direct", f.handleDirect)
	f.api.HandleFunc("GET /api/v4/config/client", f.handleClientConfig)
	f.api.HandleFunc("POST /api/v4/roles/names", f.handleRolesByNames)
	f.api.HandleFunc("GET /api/v4/groups", f.handleGroups)
	f.api.HandleFunc("POST /api/v4/posts", f.handleCreatePost)
	f.api.HandleFunc("POST /api/v4/posts/ephemeral", f.handleEphemeral)
	f.api.HandleFunc("GET /api/v4/posts/{post_id}", f.handleGetPost)
	f.api.HandleFunc("DELETE /api/v4/posts/{post_id}", f.handleDeleteBotPost)
	f.api.HandleFunc("PUT /api/v4/posts/{post_id}/patch", f.handlePatchPost)
	f.api.HandleFunc("POST /api/v4/posts/{post_id}/actions/{action_id}", f.handleAction)
	f.api.HandleFunc("/", notImplemented)

	f.HandleControl("GET /_fake/config", f.handleGetConfig)
	f.HandleControl("PUT /_fake/config", f.handlePutConfig)
	f.HandleControl("POST /_fake/reset", func(w http.ResponseWriter, _ *http.Request) {
		f.Reset()
		w.WriteHeader(http.StatusNoContent)
	})
	f.HandleControl("GET /_fake/server-log", func(w http.ResponseWriter, _ *http.Request) {
		fakeserver.WriteJSON(w, http.StatusOK, f.ServerLog())
	})
	f.HandleControl("DELETE /_fake/server-log", f.resetter(func(s *state) { s.log = nil }))
	f.HandleControl("PUT /_fake/channels/{id}/members/{user_id}", f.handleMember(true))
	f.HandleControl("DELETE /_fake/channels/{id}/members/{user_id}", f.handleMember(false))
	f.HandleControl("POST /_fake/channels/{id}/archive", f.handleArchive)
	f.HandleControl("GET /_fake/posts", func(w http.ResponseWriter, _ *http.Request) {
		fakeserver.WriteJSON(w, http.StatusOK, f.channelPosts())
	})
	f.HandleControl("GET /_fake/dms", func(w http.ResponseWriter, _ *http.Request) {
		fakeserver.WriteJSON(w, http.StatusOK, f.DMs())
	})
	f.HandleControl("DELETE /_fake/posts", f.resetter(func(s *state) { s.posts, s.order = map[string]*post{}, nil }))
	f.HandleControl("DELETE /_fake/posts/{id}", f.handleDeletePost)
	f.HandleControl("GET /_fake/notifications", func(w http.ResponseWriter, _ *http.Request) {
		fakeserver.WriteJSON(w, http.StatusOK, f.Notifications())
	})
	f.HandleControl("DELETE /_fake/notifications", f.resetter(func(s *state) { s.notifications = nil }))
	f.HandleControl("GET /_fake/ephemeral", func(w http.ResponseWriter, _ *http.Request) {
		fakeserver.WriteJSON(w, http.StatusOK, f.Ephemeral())
	})
	f.HandleControl("DELETE /_fake/ephemeral", f.resetter(func(s *state) { s.ephemeral = nil }))
	f.HandleControl("POST /_fake/press", f.handlePress)
	f.HandleControl("GET /_fake/presses", func(w http.ResponseWriter, _ *http.Request) {
		fakeserver.WriteJSON(w, http.StatusOK, f.Presses())
	})
	f.HandleControl("DELETE /_fake/presses", f.resetter(func(s *state) { s.presses = nil }))
	return f
}

func (f *Fake) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

func (f *Fake) nowMs() int64 { return f.now().UnixMilli() }

// Reset puts the fixtures back: posts, records, members, archived channels and the configuration. The harness's
// recorded requests and faults stay.
func (f *Fake) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.st = fixtures()
}

// Config returns the current configuration.
func (f *Fake) Config() Config {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.st.config
	c.DeleteAt = maps.Clone(c.DeleteAt)
	c.RevokedTokens = slices.Clone(c.RevokedTokens)
	return c
}

// SetAllowedUntrustedInternalConnections sets the addresses presses may call although they are reserved (F-022), such
// as "localhost 127.0.0.1".
func (f *Fake) SetAllowedUntrustedInternalConnections(v string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.st.config.AllowedUntrustedInternalConnections = v
}

// SetBotSystemAdmin gives the bot the system admin role, with which it may make ephemeral posts (F-063), or takes it.
func (f *Fake) SetBotSystemAdmin(admin bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.st.config.BotSystemAdmin = admin
}

// ServerLog returns the server log lines in order.
func (f *Fake) ServerLog() []LogEntry {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]LogEntry{}, f.st.log...)
}

// logLocked adds a server log line; f.mu is held.
func (f *Fake) logLocked(level, msg string) {
	f.st.log = append(f.st.log, LogEntry{AtMs: f.nowMs(), Level: level, Message: msg})
}

func (f *Fake) resetter(reset func(*state)) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		reset(&f.st)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}
}

func (f *Fake) handleGetConfig(w http.ResponseWriter, _ *http.Request) {
	fakeserver.WriteJSON(w, http.StatusOK, f.Config())
}

func (f *Fake) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	var p configPatch
	if err := fakeserver.DecodeJSON(w, r, &p); err != nil {
		fakeserver.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	f.mu.Lock()
	c := &f.st.config
	if p.DeleteAt != nil {
		c.DeleteAt = p.DeleteAt
	}
	if p.AllowedUntrustedInternalConnections != nil {
		c.AllowedUntrustedInternalConnections = *p.AllowedUntrustedInternalConnections
	}
	if p.RateLimit != nil && p.RateLimit.Enabled != nil && *p.RateLimit.Enabled != c.RateLimit.Enabled {
		c.RateLimit.Enabled = *p.RateLimit.Enabled
		clear(f.st.buckets)
	}
	if p.RevokedTokens != nil {
		c.RevokedTokens = append([]string{}, *p.RevokedTokens...)
	}
	if p.BotSystemAdmin != nil {
		c.BotSystemAdmin = *p.BotSystemAdmin
	}
	if p.GroupsForbidden != nil {
		c.GroupsForbidden = *p.GroupsForbidden
	}
	f.mu.Unlock()
	fakeserver.WriteJSON(w, http.StatusOK, f.Config())
}

func (f *Fake) handleMember(add bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, userID := r.PathValue("id"), r.PathValue("user_id")
		if _, ok := userByID(userID); !ok {
			fakeserver.WriteError(w, http.StatusNotFound, "unknown user "+userID)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if _, ok := f.st.channels[id]; !ok {
			fakeserver.WriteError(w, http.StatusNotFound, "unknown channel "+id)
			return
		}
		if add {
			f.st.members[id][userID] = true
		} else {
			delete(f.st.members[id], userID)
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (f *Fake) handleArchive(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.st.channels[id]
	if !ok {
		fakeserver.WriteError(w, http.StatusNotFound, "unknown channel "+id)
		return
	}
	if c.DeleteAt == 0 {
		c.DeleteAt = f.nowMs()
	}
	w.WriteHeader(http.StatusNoContent)
}

// publicPath is the one path of the API that Mattermost answers without a token: the system ping (F-069).
const publicPath = "/api/v4/system/ping"

// serve answers the API: the rate limit first, then the token, which the system ping does not need, then the call.
func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/v4/") {
		if !f.rateLimit(w, r) {
			return
		}
		public := r.Method == http.MethodGet && r.URL.Path == publicPath
		if !public && !f.authorized(r) {
			writeAppError(w, http.StatusUnauthorized, "api.context.session_expired.app_error",
				"Invalid or expired session, please login again.")
			return
		}
	}
	f.api.ServeHTTP(w, r)
}

func (f *Fake) authorized(r *http.Request) bool {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	token = strings.TrimSpace(token)
	if !ok || !strings.EqualFold(scheme, "bearer") || token == "" {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return !slices.Contains(f.st.config.RevokedTokens, token)
}

// bucket is a token bucket of one client address; it holds up to RateLimitBurst+1 requests.
type bucket struct {
	tokens float64
	at     time.Time
}

// rateLimit applies the rate limit when it is on and reports whether the request may go on (F-030, F-031).
func (f *Fake) rateLimit(w http.ResponseWriter, r *http.Request) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.st.config.RateLimit.Enabled {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	const capacity = RateLimitBurst + 1
	now := f.now()
	b, ok := f.st.buckets[host]
	if !ok {
		b = &bucket{tokens: capacity, at: now}
		f.st.buckets[host] = b
	}
	if elapsed := now.Sub(b.at).Seconds(); elapsed > 0 {
		b.tokens = min(capacity, b.tokens+elapsed*RateLimitPerSecond)
	}
	b.at = now
	allowed := b.tokens >= 1
	if allowed {
		b.tokens--
	}
	h := w.Header()
	h.Set("X-Ratelimit-Limit", strconv.Itoa(capacity))
	h.Set("X-Ratelimit-Remaining", strconv.Itoa(int(math.Floor(b.tokens))))
	h.Set("X-Ratelimit-Reset", strconv.Itoa(int(math.Ceil((capacity-b.tokens)/RateLimitPerSecond))))
	if allowed {
		return true
	}
	h.Set("X-Ratelimit-Remaining", "0")
	h.Set("Retry-After", "1")
	h.Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusTooManyRequests)
	_, _ = w.Write([]byte("limit exceeded"))
	return false
}

// appError is the shape of Mattermost's error answers.
type appError struct {
	ID            string `json:"id"`
	Message       string `json:"message"`
	DetailedError string `json:"detailed_error"`
	RequestID     string `json:"request_id"`
	StatusCode    int    `json:"status_code"`
}

func writeAppError(w http.ResponseWriter, status int, id, msg string) {
	fakeserver.WriteJSON(w, status, appError{ID: id, Message: msg, RequestID: newID(), StatusCode: status})
}

// handleSystemPing answers the system ping as Mattermost 11.2 does without a token (F-069).
func handleSystemPing(w http.ResponseWriter, _ *http.Request) {
	fakeserver.WriteJSON(w, http.StatusOK, map[string]string{"ActiveSearchBackend": "database", "status": "OK"})
}

func notImplemented(w http.ResponseWriter, _ *http.Request) {
	writeAppError(w, http.StatusNotImplemented, "fake.not_implemented", "not implemented by the fake Mattermost server")
}

func forbidden(w http.ResponseWriter) {
	writeAppError(w, http.StatusForbidden, "api.context.permissions.app_error",
		"You do not have the appropriate permissions.")
}

func unknownChannel(w http.ResponseWriter, id string) {
	writeAppError(w, http.StatusNotFound, "app.channel.get.existing.app_error",
		"Unable to find the existing channel "+id+".")
}

func invalidBody(w http.ResponseWriter, what string) {
	writeAppError(w, http.StatusBadRequest, "api.context.invalid_body_param.app_error",
		"Invalid or missing "+what+" in request body.")
}

// newID returns a Mattermost-style id: 26 lowercase letters and digits.
func newID() string {
	return strings.ToLower(rand.Text())
}

// decodeBody reads an API request body leniently, as Mattermost does: unknown fields are ignored.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(v)
}

func (f *Fake) handleMe(w http.ResponseWriter, r *http.Request) {
	bot, _ := userByID(botOf(r))
	if f.Config().BotSystemAdmin {
		bot.Roles = "system_admin system_user"
	}
	fakeserver.WriteJSON(w, http.StatusOK, bot)
}

// Role is a Mattermost role as POST /api/v4/roles/names answers it.
type Role struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Permissions []string `json:"permissions"`
	DeleteAt    int64    `json:"delete_at"`
}

// roles are the system roles the fake knows, with a few of their default permissions: only system_admin has
// create_post_ephemeral (F-063).
var roles = []Role{
	{ID: "role-system-user", Name: "system_user", Permissions: []string{"create_direct_channel", "create_team",
		"list_public_teams", "view_members"}},
	{ID: "role-system-admin", Name: "system_admin", Permissions: []string{"create_direct_channel", "create_post",
		"create_post_ephemeral", "manage_system", "read_deleted_posts"}},
}

// handleRolesByNames reads the roles named in the body, as any user with a session may (F-064); unknown names are left
// out.
func (f *Fake) handleRolesByNames(w http.ResponseWriter, r *http.Request) {
	var names []string
	if err := decodeBody(w, r, &names); err != nil || len(names) == 0 {
		invalidBody(w, "rolenames")
		return
	}
	out := []Role{}
	for _, role := range roles {
		if slices.Contains(names, role.Name) {
			out = append(out, role)
		}
	}
	fakeserver.WriteJSON(w, http.StatusOK, out)
}

// The custom groups of the fake (F-121 to F-123): payments_team with alice and devops_team with bob.
const (
	GroupPayments = "payments_team"
	GroupDevops   = "devops_team"
)

// Group is a Mattermost group as GET /api/v4/groups answers it (F-122); MemberCount is there only with
// include_member_count.
type Group struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	DisplayName    string    `json:"display_name"`
	Description    string    `json:"description"`
	Source         string    `json:"source"`
	RemoteID       *string   `json:"remote_id"`
	CreateAt       int64     `json:"create_at"`
	UpdateAt       int64     `json:"update_at"`
	DeleteAt       int64     `json:"delete_at"`
	HasSyncables   bool      `json:"has_syncables"`
	AllowReference bool      `json:"allow_reference"`
	MemberIDs      *[]string `json:"member_ids"`
	MemberCount    *int      `json:"member_count,omitempty"`
}

// groups are the custom groups of the fake, each with its members.
var groups = []struct {
	group   Group
	members []string
}{
	{Group{ID: "groupdevpaymentsfake000000", Name: GroupPayments, DisplayName: "Payments team", Source: "custom",
		CreateAt: 1763200000000, UpdateAt: 1763200000000, AllowReference: true}, []string{AliceUserID}},
	{Group{ID: "groupdevdevopsfake00000000", Name: GroupDevops, DisplayName: "DevOps team", Source: "custom",
		CreateAt: 1763200000000, UpdateAt: 1763200000000, AllowReference: true}, []string{BobUserID}},
}

// handleGroups lists the groups as Mattermost 11.2.2 does to a bot with the role Member (F-122): every group whatever
// its source, those with allow_reference with filter_allow_reference=true — all of them, as a custom group always
// has it (F-123) — with member_count only when include_member_count=true, and at most per_page of them (60 by default).
// With groups_forbidden it answers 403 api.context.permissions.app_error.
func (f *Fake) handleGroups(w http.ResponseWriter, r *http.Request) {
	if f.Config().GroupsForbidden {
		forbidden(w)
		return
	}
	q := r.URL.Query()
	perPage := 60
	if n, err := strconv.Atoi(q.Get("per_page")); err == nil && n > 0 {
		perPage = min(n, 200)
	}
	out := []Group{}
	for _, g := range groups {
		if q.Get("filter_allow_reference") == "true" && !g.group.AllowReference {
			continue
		}
		v := g.group
		if q.Get("include_member_count") == "true" {
			n := len(g.members)
			v.MemberCount = &n
		}
		out = append(out, v)
	}
	fakeserver.WriteJSON(w, http.StatusOK, out[:min(len(out), perPage)])
}

func (f *Fake) handleMyTeams(w http.ResponseWriter, _ *http.Request) {
	fakeserver.WriteJSON(w, http.StatusOK, []Team{devTeam})
}

func (f *Fake) handleTeam(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("team_id") != TeamID {
		writeAppError(w, http.StatusNotFound, "app.team.get.find.app_error", "Unable to find the existing team.")
		return
	}
	fakeserver.WriteJSON(w, http.StatusOK, devTeam)
}

// handleMyChannels lists the live channels of the team that the bot is a member of; everyone is in team dev.
func (f *Fake) handleMyChannels(w http.ResponseWriter, r *http.Request) {
	bot := botOf(r)
	if r.PathValue("team_id") != TeamID {
		writeAppError(w, http.StatusNotFound, "app.team.get.find.app_error", "Unable to find the existing team.")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []Channel{}
	for _, c := range f.st.channels {
		if c.TeamID == TeamID && c.DeleteAt == 0 && f.st.members[c.ID][bot] {
			out = append(out, *c)
		}
	}
	slices.SortFunc(out, func(a, b Channel) int { return strings.Compare(a.Name, b.Name) })
	fakeserver.WriteJSON(w, http.StatusOK, out)
}

// handleChannel answers any channel of team dev, which is public, and a direct channel only to its members.
func (f *Fake) handleChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("channel_id")
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.st.channels[id]
	switch {
	case !ok:
		unknownChannel(w, id)
	case c.TeamID == "" && !f.st.members[id][botOf(r)]:
		forbidden(w)
	default:
		fakeserver.WriteJSON(w, http.StatusOK, *c)
	}
}

func (f *Fake) handleMyMembership(w http.ResponseWriter, r *http.Request) {
	id, bot := r.PathValue("channel_id"), botOf(r)
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.st.channels[id]; !ok {
		unknownChannel(w, id)
		return
	}
	if !f.st.members[id][bot] {
		writeAppError(w, http.StatusNotFound, "app.channel.get_member.missing.app_error",
			"No channel member found for that user ID and channel ID.")
		return
	}
	fakeserver.WriteJSON(w, http.StatusOK, map[string]string{
		"channel_id": id,
		"user_id":    bot,
		"roles":      "channel_user",
	})
}

// handleUser exposes deactivation even though opening a chat and posting still succeed (F-145).
func (f *Fake) handleUser(w http.ResponseWriter, r *http.Request) {
	u, ok := userByID(r.PathValue("user_id"))
	if !ok {
		writeAppError(w, http.StatusNotFound, "store.sql_user.get.app_error", "user not found")
		return
	}
	u.DeleteAt = f.Config().DeleteAt[u.ID]
	fakeserver.WriteJSON(w, http.StatusOK, u)
}

// handleUserByName answers the user with the username, matched without case, as any session may read it; an unknown
// one is 404.
func (f *Fake) handleUserByName(w http.ResponseWriter, r *http.Request) {
	u, ok := userByName(r.PathValue("username"))
	if !ok {
		writeAppError(w, http.StatusNotFound, "store.sql_user.get_by_username.app_error",
			"Unable to find an existing account matching your username for this team.")
		return
	}
	fakeserver.WriteJSON(w, http.StatusOK, u)
}

// DM is a post in the direct channel of a bot and a person, as GET /_fake/dms lists it: the person, the bot, the post,
// its message and when it was posted.
type DM struct {
	ChannelID string          `json:"channel_id"`
	Props     json.RawMessage `json:"props"`
	Edits     []Edit          `json:"edits"`
	UserID    string          `json:"user_id"`
	BotID     string          `json:"bot_id"`
	PostID    string          `json:"post_id"`
	Message   string          `json:"message"`
	CreateAt  int64           `json:"create_at"`
}

// DMs returns the posts of the direct channels of the bots in the order they were created, each with the member who
// is not a bot and the bot.
func (f *Fake) DMs() []DM {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []DM{}
	for _, id := range f.st.order {
		p := f.st.posts[id]
		c, ok := f.st.channels[p.ChannelID]
		if !ok || c.Type != ChannelDirect {
			continue
		}
		person, bot := "", ""
		for m := range f.st.members[p.ChannelID] {
			if isBot(m) {
				bot = m
			} else {
				person = m
			}
		}
		if bot == "" {
			continue
		}
		out = append(out, DM{ChannelID: c.ID, Props: p.Props, Edits: append([]Edit{}, p.edits...),
			UserID: person, BotID: bot, PostID: p.ID, Message: p.Message, CreateAt: p.CreateAt})
	}
	return out
}

// channelPosts are the posts GET /_fake/posts lists: every post but those in direct channels, which GET /_fake/dms
// lists.
func (f *Fake) channelPosts() []RecordedPost {
	all := f.Posts()
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]RecordedPost, 0, len(all))
	for _, p := range all {
		if c, ok := f.st.channels[p.ChannelID]; !ok || c.Type != ChannelDirect {
			out = append(out, p)
		}
	}
	return out
}

// handleDirect returns the direct channel of two users, creating it on the first call (F-028).
func (f *Fake) handleDirect(w http.ResponseWriter, r *http.Request) {
	var ids []string
	if err := decodeBody(w, r, &ids); err != nil || len(ids) != 2 {
		invalidBody(w, "user_ids")
		return
	}
	for _, id := range ids {
		if _, ok := userByID(id); !ok {
			writeAppError(w, http.StatusBadRequest, "api.channel.create_direct_channel.invalid_user.app_error", "invalid user")
			return
		}
	}
	slices.Sort(ids)
	id := ids[0] + "__" + ids[1]
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.st.channels[id]
	if !ok {
		c = &Channel{ID: id, Name: id, Type: ChannelDirect}
		f.st.channels[id] = c
		f.st.members[id] = map[string]bool{ids[0]: true, ids[1]: true}
	}
	fakeserver.WriteJSON(w, http.StatusCreated, *c)
}

// handleClientConfig answers the old format of the client configuration, which reports MaxPostSize (F-057).
func (f *Fake) handleClientConfig(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("format") != "old" {
		notImplemented(w, r)
		return
	}
	fakeserver.WriteJSON(w, http.StatusOK, map[string]string{
		"Version":     Version,
		"BuildNumber": Version,
		"SiteName":    "Mattermost",
		"MaxPostSize": strconv.Itoa(MaxPostSize),
	})
}

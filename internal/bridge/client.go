// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Package bridge is Muster's client of the Bridge protocol (ADR-0017, C-22): requests to `<base>/v1/…` with the
// Connection's token as a bearer token, through internal/outbound with the Connection's proxy, in the client class of
// the caller (ADR-0015), with the token registered for redaction; the classification of every answer by the problem's
// class or the protocol's status mapping (classify.go); `info` with Muster's copy of it (info.go); the Destination
// check and the dry probe of a check without a token (check.go); the Bridge delivery, which posts, edits and replies to
// messages as envelopes (delivery.go, envelope.go); the events of the Connections, polled by the Leader or pushed to
// the ingest listener, handled once per id and answered through answerEvent (events.go, poller.go, push.go, presses.go,
// commands.go); the Account links by a token sent to the bot or a code sent by direct message (links.go); and the
// conformance check `muster bridge check`, which runs the protocol against a bridge outside any installation and also
// deletes its message (conformance.go); and sendNotification of a bridge in the role gateway, a Notification gateway,
// behind the Bridge adapter's Notify (delivery.go). The models are generated from api/bridge.yaml into
// internal/bridge/gen.
package bridge

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/requestlog"
)

// The timeouts of a call and the largest answer read; info has its own, smaller cap (InfoMaxBytes).
const (
	connectTimeout = 5 * time.Second
	callTimeout    = outbound.CallTimeout
	maxAnswerBytes = 4 << 20
)

// ProtocolVersion is the version of the Bridge protocol this Muster speaks.
const ProtocolVersion = "1"

// CallbackPath is the path below MUSTER_INGEST_URL where a bridge in push mode posts the events of a Connection,
// followed by its public_id (C-22.FR-11).
const CallbackPath = "/api/v1/callbacks/bridge/"

// The paths of a Connection's requests (ConnectionPath).
const (
	ViaDirect = "direct"
	ViaProxy  = "proxy"
)

// problemType is the media type of an error answer that the protocol describes.
const problemType = "application/problem+json"

// maxRetryAfter bounds a Retry-After in seconds that is read at all; bridge.retry_after_max applies in Outcome.
const maxRetryAfter = 365 * 24 * time.Hour

// DefaultRetryAfterMax is bridge.retry_after_max: a rate_limited answer that asks for a longer wait counts as
// Transient.
const DefaultRetryAfterMax = 15 * time.Minute

// MessageProxyRefused is the message of a request that the Connection's proxy refused with 407 (D338), as every
// check says it.
const MessageProxyRefused = delivery.MessageProxyRefused

// maxID is the longest message_id and thread_ref of the protocol, in characters.
const maxID = 512

// errNoToken refuses a call with the token on a client that has none: the client of a draft whose stored token may not
// go to its base URL, which makes only the dry probe (C-13.FR-14).
var errNoToken = errors.New("this client has no bot token: only the dry probe runs without one")

// ErrBaseURL is a base URL that breaks the rules of C-22.FR-1.
var ErrBaseURL = errors.New("the base URL is not an absolute http or https URL without user information, query or " +
	"fragment")

// ParseBaseURL checks the base URL of a bridge (C-22.FR-1) and returns it normalized: an absolute http or https URL
// with a host and without user information, query or fragment, whose path prefix is kept without its trailing
// slashes, so that requests go to `<base>/v1/…`.
func ParseBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if strings.ContainsAny(raw, "?#") {
		return "", ErrBaseURL
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" ||
		u.User != nil || u.Opaque != "" {
		return "", ErrBaseURL
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = strings.TrimRight(u.RawPath, "/")
	return u.String(), nil
}

// Segment is id percent-encoded as one path segment, as the protocol sends a message_id or a channel_id; a segment
// of dots only is encoded too, so that no client or server takes `.` or `..` for a step in the path.
func Segment(id string) string {
	if id != "" && strings.Trim(id, ".") == "" {
		return strings.Repeat("%2E", len(id))
	}
	return url.PathEscape(id)
}

// Network is what a Client needs besides its Connection: the outbound address policy, the logger, the real clock of
// the outbound metrics and of Retry-After dates, a resolver (nil: the system resolver) and the Request log, nil for
// none (C-23.FR-1). Its fields are those of mattermost.Network, so that one converts into the other.
type Network struct {
	Policy   outbound.PolicySource
	Log      *logging.Logger
	Real     clock.Clock
	Resolver outbound.Resolver
	Recorder outbound.Recorder
}

// Route names the base URL a Connection's requests go to instead of its own, by that base URL and the token: under
// `muster dev` the fake bridge for https://bridge.example.org with one of its published tokens; an empty answer is the
// Connection's own base URL.
type Route func(baseURL string, token logging.Secret) string

// Settings are a Connection as its client needs it: the normalized base URL, the token, the push secret, which the
// bridge knows too and is masked like the token, and the proxy, nil for none; the Connection whose Request log keeps
// its requests, none for a client that records nothing; and the Route of `muster dev`, nil outside it.
type Settings struct {
	BaseURL    string
	Token      logging.Secret
	PushSecret logging.Secret
	Proxy      *outbound.Proxy
	Owner      outbound.Owner
	Route      Route
	Business   clock.Clock // dates delivery holds before recording the request
}

// Client calls the bridge of one Connection, in the interactive, delivery and background client classes; the
// outbound client of a class is built on its first call.
type Client struct {
	network  Network
	settings Settings
	via      string
	// base is where the requests go: the base URL, or the Route's answer. What the client shows — the address in a
	// check's message, a test message's request — is the base URL.
	base string

	mu      sync.Mutex
	clients map[clientKey]*outbound.Client
}

// clientKey names an outbound client: its class, and whether it makes long polls, which take longer.
type clientKey struct {
	class outbound.Class
	long  bool
}

// timeout bounds each attempt of the client k: callTimeout, or for long polls PollWait plus PollMargin, so that the
// client's timeout is never shorter than the deadline the poller gives a call.
func (k clientKey) timeout() time.Duration {
	if k.long {
		return PollWait + PollMargin
	}
	return callTimeout
}

// NewClient builds the client of the Connection s, checking its settings with the interactive class. Its requests go
// to the base URL, or to what s.Route answers for it and the token when it answers. The token, the push secret and the
// proxy password are registered for redaction.
func NewClient(n Network, s Settings) (*Client, error) {
	c := &Client{network: n, settings: s, via: ViaDirect, base: s.BaseURL, clients: map[clientKey]*outbound.Client{}}
	if s.Route != nil {
		if b := s.Route(s.BaseURL, s.Token); b != "" {
			c.base = b
		}
	}
	if s.Proxy != nil {
		c.via = ViaProxy
	}
	if _, err := c.client(clientKey{class: outbound.ClassInteractive}); err != nil {
		return nil, err
	}
	return c, nil
}

// Via is how the requests of the client travel: ViaDirect or ViaProxy.
func (c *Client) Via() string { return c.via }

func (s Settings) secrets() []logging.Secret { return []logging.Secret{s.Token, s.PushSecret} }

// mask replaces the token and the push secret in a text of the bridge that outbound did not mask, the longer first.
func (s Settings) mask(text string) string {
	secrets := s.secrets()
	slices.SortFunc(secrets, func(a, b logging.Secret) int { return len(b) - len(a) })
	for _, v := range secrets {
		if v != "" {
			text = strings.ReplaceAll(text, string(v), "[redacted]")
		}
	}
	return text
}

func (c *Client) client(k clientKey) (*outbound.Client, error) {
	if k.class != outbound.ClassInteractive && k.class != outbound.ClassDelivery && k.class != outbound.ClassBackground {
		return nil, fmt.Errorf("the Bridge client has no %s class", k.class)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if oc, ok := c.clients[k]; ok {
		return oc, nil
	}
	s, n := c.settings, c.network
	oc, err := outbound.New(outbound.Config{Class: k.class, ConnectTimeout: connectTimeout, Timeout: k.timeout(),
		Proxy: s.Proxy, Secrets: s.secrets(), BaseURL: c.base, Policy: n.Policy, Logger: n.Log,
		Clock: n.Real, Resolver: n.Resolver, MaxBodyBytes: maxAnswerBytes, Recorder: n.Recorder, Owner: s.Owner})
	if err != nil {
		return nil, err
	}
	c.clients[k] = oc
	return oc, nil
}

// Result is how a call ended; a zero Classification is success. Error is the masked text of a failure: the problem's
// detail, or its title, when the bridge sent one, otherwise what outbound reports. Code is the check code the protocol
// names for the failure (token_invalid, protocol_version_unknown, protocol_mismatch), empty otherwise; Network is what
// failed when the call got no answer (outbound.Network*), and Blocked whether the outbound address policy refused it.
// Unanswered is a call without an answer whose request may have reached the bridge: one written in full before the
// answer was lost to a timeout or a lost connection — not one that failed while connecting, which sent nothing.
type Result struct {
	Status                int
	Classification        Classification
	Error                 outbound.Untrusted
	Code                  string
	Network               string
	Blocked               bool
	Unanswered            bool
	infoStoreFailed       bool
	limitedAt, businessAt time.Time
}

// OK reports whether the call succeeded.
func (r Result) OK() bool { return r.Classification.Class == "" }

// CheckCode is the check code of a failed call: the one the protocol names, otherwise that of delivery.FailureCode;
// empty for a call that succeeded.
func (r Result) CheckCode() string {
	switch {
	case r.OK():
		return ""
	case r.Code != "":
		return r.Code
	}
	return delivery.FailureCode(r.Blocked, r.Network)
}

// Outcome is the Result for delivery (C-22.FR-8): rate_limited waits for the channel's Destination or, with the scope
// bot, for every Destination of the Connection, and is Transient without a Retry-After or with one longer than
// DefaultRetryAfterMax, so that a long pause ends in Broken; forbidden is Fatal, gone is Gone and invalid is unknown,
// which ends the delivery as Not delivered. Unanswered is kept, so that delivery knows the request may have been
// posted.
func (r Result) Outcome() delivery.Outcome {
	o := delivery.Outcome{Error: r.Error, Status: r.Status, Unanswered: r.Unanswered}
	switch r.Classification.Class {
	case "":
		o.Kind = delivery.OutcomeOK
	case ClassRateLimited:
		if !r.Classification.HasRetryAfter || r.Classification.RetryAfter > DefaultRetryAfterMax {
			o.Kind = delivery.OutcomeTransient
			break
		}
		o.Kind, o.RetryAfter, o.Scope = delivery.OutcomeRetryAfter, r.Classification.RetryAfter, delivery.ScopeDestination
		if !r.limitedAt.IsZero() {
			o.DateRetryAfter(r.limitedAt, r.businessAt)
		}
		if r.Classification.Scope == ScopeBot {
			o.Scope = delivery.ScopeConnection
		}
	case ClassForbidden:
		o.Kind = delivery.OutcomeFatal
	case ClassGone:
		o.Kind = delivery.OutcomeGone
	case ClassInvalid:
		o.Kind = delivery.OutcomeUnknown
	default:
		o.Kind = delivery.OutcomeTransient
	}
	return o
}

// maxChannelName is the longest channel name checkChannel answers with (api/bridge.yaml ChannelCheck).
const maxChannelName = 200

// CheckChannel calls checkChannel for channelID in class (C-22.FR-3), which posts nothing: the channel's name, masked
// of the token and the push secret, when the bridge answers 200 with a name of 1 to 200 characters without NUL. Any
// other answer is a failed Result; a 200 without such a name is invalid.
func (c *Client) CheckChannel(ctx context.Context, class outbound.Class, channelID string) (string, Result) {
	var out gen.ChannelCheck
	_, r := c.do(ctx, class, "checkChannel", http.MethodPost, "channels/"+Segment(channelID)+"/check", nil, nil, &out)
	if !r.OK() {
		return "", r
	}
	if n := utf8.RuneCountInString(out.Name); n < 1 || n > maxChannelName || strings.ContainsRune(out.Name, 0) {
		return "", Result{Status: r.Status, Classification: Classification{Class: ClassInvalid},
			Error: "POST channels/{channel_id}/check: the channel's name is not 1 to 200 characters without NUL"}
	}
	return c.settings.mask(out.Name), r
}

// PostMessage calls postMessage (C-22.FR-4, FR-6): it posts the envelope in to its channel with the idempotency key,
// sent as Idempotency-Key unless it is empty. A successful answer without a message_id of 1 to 512 characters, or with
// a longer thread_ref, is invalid.
func (c *Client) PostMessage(ctx context.Context, class outbound.Class, key string, in gen.MessageInput) (
	gen.MessagePosted, Result) {
	out, _, r := c.postMessage(ctx, class, key, in)
	return out, r
}

// postMessage is PostMessage that also returns the outbound result, whose answer a test message shows.
func (c *Client) postMessage(ctx context.Context, class outbound.Class, key string, in gen.MessageInput) (
	gen.MessagePosted, outbound.Result, Result) {
	var out gen.MessagePosted
	res, r := c.do(ctx, class, "postMessage", http.MethodPost, "messages", idempotency(key), in, &out)
	if r.OK() && (!validID(out.MessageId) || utf8.RuneCountInString(out.ThreadRef.GetOrEmpty()) > maxID) {
		return gen.MessagePosted{}, res, notExpected(r.Status, "POST messages")
	}
	return out, res, r
}

// postEditorMessage always uses the operation's key, even on a bridge
// without replay storage. Never reuse the ordinary delivery retry policy.
func (c *Client) postEditorMessage(ctx context.Context, key string, in gen.MessageInput) delivery.Outcome {
	return c.createEditorMessage(ctx, key, "", in)
}

func (c *Client) createEditorMessage(ctx context.Context, key, parent string, in any) delivery.Outcome {
	if len(key) == 0 || len(key) > 255 || strings.IndexFunc(key, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	op, path := "postMessage", "messages"
	if parent != "" {
		op, path = "replyInThread", "messages/"+Segment(parent)+"/thread-replies"
	}
	ctx = requestlog.WithEditor(ctx, key, parent)
	res, r := c.do(ctx, outbound.ClassInteractive, op, http.MethodPost, path, idempotency(key), in, nil)
	if !r.OK() {
		return r.Outcome()
	}
	var answer struct {
		MessageID string `json:"message_id"`
		ThreadRef string `json:"thread_ref"`
		Replayed  *bool  `json:"replayed"`
		Truncated *bool  `json:"truncated"`
	}
	if res.Status != http.StatusCreated || unmarshalExact(res.Body, &answer) != nil || answer.Truncated == nil ||
		answer.Replayed == nil || *answer.Replayed || !validID(answer.MessageID) || utf8.RuneCountInString(answer.ThreadRef) > maxID ||
		!c.editorAddress(answer.MessageID) || !c.editorAddress(answer.ThreadRef) ||
		parent != "" && (answer.ThreadRef == "" || answer.MessageID == parent) {
		// A replay on a new operation key cannot prove which draft was posted.
		return delivery.Outcome{Kind: delivery.OutcomeUnknown}
	}
	return delivery.Outcome{Kind: delivery.OutcomeOK, Status: res.Status, MessageID: answer.MessageID, ThreadRef: answer.ThreadRef}
}

func (c *Client) editorAddress(value string) bool {
	return !strings.ContainsRune(value, 0) && c.settings.mask(value) == value
}

// EditMessage calls editMessage (C-22.FR-6): it replaces the message messageID with the envelope in, which has no
// Mentions and is always Quiet.
func (c *Client) EditMessage(ctx context.Context, class outbound.Class, messageID string, in gen.MessageContent) (
	gen.MessageEdited, Result) {
	out, _, r := c.editMessage(ctx, class, messageID, in)
	return out, r
}

// editMessage is EditMessage that also returns the outbound result, whose answer a step of a test run shows.
func (c *Client) editMessage(ctx context.Context, class outbound.Class, messageID string, in gen.MessageContent) (
	gen.MessageEdited, outbound.Result, Result) {
	var out gen.MessageEdited
	res, r := c.do(ctx, class, "editMessage", http.MethodPatch, "messages/"+Segment(messageID), nil, in, &out)
	return out, res, r
}

// ReplyInThread calls replyInThread (C-22.FR-6): it posts the reply in into the Thread of the message messageID with
// the idempotency key, sent as Idempotency-Key unless it is empty. A successful answer without a message_id and a
// thread_ref of 1 to 512 characters each is invalid.
func (c *Client) ReplyInThread(ctx context.Context, class outbound.Class, messageID, key string,
	in gen.ThreadReplyInput) (gen.ThreadReplyPosted, Result) {
	out, _, r := c.replyInThread(ctx, class, messageID, key, in)
	return out, r
}

// replyInThread is ReplyInThread that also returns the outbound result, whose answer a step of a test run shows.
func (c *Client) replyInThread(ctx context.Context, class outbound.Class, messageID, key string,
	in gen.ThreadReplyInput) (gen.ThreadReplyPosted, outbound.Result, Result) {
	var out gen.ThreadReplyPosted
	res, r := c.do(ctx, class, "replyInThread", http.MethodPost, "messages/"+Segment(messageID)+"/thread-replies",
		idempotency(key), in, &out)
	if r.OK() && (!validID(out.MessageId) || !validID(out.ThreadRef)) {
		return gen.ThreadReplyPosted{}, res, notExpected(r.Status, "POST messages/{message_id}/thread-replies")
	}
	return out, res, r
}

// EditThreadReply addresses exactly the reply returned by ReplyInThread.
// A valid parent, channel and Thread reference are independent of its ID.
func (c *Client) EditThreadReply(ctx context.Context, class outbound.Class, replyID string, in gen.ThreadReplyEditInput) (gen.MessageEdited, Result) {
	var out gen.MessageEdited
	if !validID(replyID) || !validID(in.ChannelId) || !validID(in.MessageId) || !validID(in.ThreadRef) {
		return out, Result{Classification: Classification{Class: ClassInvalid}, Error: "invalid Thread reply address"}
	}
	res, r := c.do(ctx, class, "editThreadReply", http.MethodPatch, "thread-replies/"+Segment(replyID), nil, in, &out)
	if r.OK() {
		var success struct {
			Truncated *bool `json:"truncated"`
		}
		if r.Status != http.StatusOK || unmarshalExact(res.Body, &success) != nil || success.Truncated == nil {
			return out, notExpected(r.Status, "PATCH thread-replies/{reply_id}")
		}
	}
	return out, r
}

// DeleteMessage calls deleteMessage in class: it deletes the message messageID of the bot, and a message that no
// longer exists is a success too. Only the conformance check calls it (C-22.FR-21); Muster L1 never deletes a message.
func (c *Client) DeleteMessage(ctx context.Context, class outbound.Class, messageID string) Result {
	_, r := c.do(ctx, class, "deleteMessage", http.MethodDelete, "messages/"+Segment(messageID), nil, nil, nil)
	return r
}

// maxCursor is the longest next_cursor of the protocol, in characters.
const maxCursor = 1024

// Batch is the answer of pollEvents: the events after the cursor sent, oldest first, each as the bridge sent it, and
// the cursor of the next call.
type Batch struct {
	Events     []json.RawMessage
	NextCursor string
}

// PollEvents calls pollEvents (C-22.FR-11): the events after cursor, all the bridge keeps when cursor is nil, which the
// bridge holds open for wait while there are none. It runs in the background client class through the client that
// makes long polls, whose timeout is PollWait plus PollMargin, and the caller's context bounds the call with the
// retries of the class. A successful answer without an array of events and a next_cursor of at most 1024 characters
// is invalid.
func (c *Client) PollEvents(ctx context.Context, cursor *string, wait time.Duration) (Batch, Result) {
	q := url.Values{"wait": {strconv.FormatInt(int64(wait/time.Second), 10)}}
	if cursor != nil {
		q.Set("cursor", *cursor)
		// A cursor can be a private identifier or a single digit. Mask
		// its query pair without replacing digits in unrelated events.
		ctx = outbound.WithSecrets(ctx, logging.Secret("cursor="+url.QueryEscape(*cursor)))
	}
	var out struct {
		Events     *[]json.RawMessage `json:"events"`
		NextCursor *string            `json:"next_cursor"`
	}
	res, r := c.call(ctx, clientKey{class: outbound.ClassBackground, long: true}, "pollEvents", http.MethodGet,
		"events?"+q.Encode(), nil, nil, nil)
	if !r.OK() {
		if cursor != nil {
			// Even a truncated problem or transport error may echo the cursor.
			r.Error = "the poll failed"
		}
		return Batch{}, r
	}
	if unmarshalExact(res.Body, &out) != nil || out.Events == nil || out.NextCursor == nil || utf8.RuneCountInString(*out.NextCursor) > maxCursor {
		return Batch{}, notExpected(r.Status, "GET events")
	}
	return Batch{Events: *out.Events, NextCursor: *out.NextCursor}, r
}

// MaxAnswerLength is the longest text of an answer to an event, in characters (C-22.FR-13).
const MaxAnswerLength = 500

// AnswerEvent calls answerEvent (C-22.FR-13): it shows text, a plain text cut to MaxAnswerLength characters, to the
// person behind the event eventID, with the Idempotency-Key answer-<event id>, and returns where the bridge showed it.
// A successful answer without a shown_as of the protocol is invalid.
func (c *Client) AnswerEvent(ctx context.Context, class outbound.Class, eventID, text string) (gen.AnswerShown,
	Result) {
	var out gen.AnswerShown
	_, r := c.do(ctx, class, "answerEvent", http.MethodPost, "answers", idempotency("answer-"+eventID),
		gen.AnswerInput{EventId: eventID, Text: cutText(text, MaxAnswerLength)}, &out)
	if r.OK() && !out.ShownAs.Valid() {
		return gen.AnswerShown{}, notExpected(r.Status, "POST answers")
	}
	return out, r
}

// MaxDirectMessageLength is the longest body of a direct message, in characters (api/bridge.yaml).
const MaxDirectMessageLength = 2000

// FindUsers calls findUsers (C-22.FR-15) in class for the account with handle: the one person the bridge found, and
// false for none. A successful answer without a list of at most one person within the protocol's bounds is invalid.
// The handle travels in the query, which the texts of a failure leave out.
func (c *Client) FindUsers(ctx context.Context, class outbound.Class, handle string) (gen.Person, bool, Result) {
	var out struct {
		Items *[]json.RawMessage `json:"items"`
	}
	res, r := c.do(ctx, class, "findUsers", http.MethodGet, "users?"+url.Values{"handle": {handle}}.Encode(), nil, nil, nil)
	if !r.OK() {
		return gen.Person{}, false, r
	}
	if unmarshalExact(res.Body, &out) != nil || out.Items == nil || len(*out.Items) > 1 {
		return gen.Person{}, false, notExpected(r.Status, "GET users")
	}
	if len(*out.Items) == 0 {
		return gen.Person{}, false, r
	}
	raw := (*out.Items)[0]
	var p gen.Person
	if unmarshalExact(raw, &p) != nil || checkPerson(raw, p) != nil {
		return gen.Person{}, false, notExpected(r.Status, "GET users")
	}
	return p, true, r
}

// SendDirectMessage calls sendDirectMessage (C-22.FR-15) in class with the Idempotency-Key key: body, CommonMark cut
// to MaxDirectMessageLength characters, to the account externalID, in the direct chat the bridge opens if needed. A
// successful answer without a message_id is invalid.
func (c *Client) SendDirectMessage(ctx context.Context, class outbound.Class, key, externalID, body string) (
	gen.DirectMessageSent, Result) {
	var out gen.DirectMessageSent
	ctx = requestlog.WithDirect(ctx, logging.Secret(externalID))
	res, r := c.do(ctx, class, "sendDirectMessage", http.MethodPost, "direct-messages", idempotency(key),
		gen.DirectMessageInput{UserExternalId: externalID, Body: cutText(body, MaxDirectMessageLength)}, nil)
	if r.OK() && (unmarshalExact(res.Body, &out) != nil || out.MessageId == "") {
		return gen.DirectMessageSent{}, notExpected(r.Status, "POST direct-messages")
	}
	return out, r
}

// A Page, unlike a code, must return both ids and an explicit replay flag.
func (c *Client) sendPage(ctx context.Context, class outbound.Class, key string, in gen.DirectMessageInput) (gen.DirectMessageSent, Result) {
	ctx = requestlog.WithDirect(ctx, logging.Secret(in.UserExternalId))
	res, r := c.do(ctx, class, "sendDirectMessage", http.MethodPost, "direct-messages", idempotency(key), in, nil)
	if !r.OK() {
		return gen.DirectMessageSent{}, directFailure(res, r)
	}
	var fields struct {
		MessageID json.RawMessage `json:"message_id"`
		ChatID    json.RawMessage `json:"chat_id"`
		Replayed  *bool           `json:"replayed"`
	}
	if r.Status == http.StatusCreated && utf8.Valid(res.Body) && unmarshalExact(res.Body, &fields) == nil && fields.Replayed != nil {
		message, chat := directIdentifier(fields.MessageID), directIdentifier(fields.ChatID)
		if message != "" && chat != "" {
			return gen.DirectMessageSent{MessageId: message, ChatId: &chat, Replayed: *fields.Replayed}, r
		}
	}
	return gen.DirectMessageSent{}, notExpected(r.Status, "POST direct-messages (message_id, chat_id and replayed)")
}

// Only identifiers reach PostgreSQL. Check their original escapes before
// accepting them, since decoding replaces lone surrogates with U+FFFD.
func directIdentifier(raw json.RawMessage) string {
	var id string
	if json.Unmarshal(raw, &id) != nil || !validID(id) || unstorableEscape(raw) != "" {
		return ""
	}
	return id
}

func (c *Client) editPage(ctx context.Context, class outbound.Class, id string, in gen.EditDirectMessageInput) Result {
	ctx = requestlog.WithDirect(ctx, logging.Secret(in.ChatId), logging.Secret(id), logging.Secret(Segment(id)))
	res, r := c.do(ctx, class, "editDirectMessage", http.MethodPut, "direct-messages/"+Segment(id), nil, in, nil)
	if !r.OK() {
		return directFailure(res, r)
	}
	if r.Status != http.StatusNoContent {
		return notExpected(r.Status, "PUT direct-messages")
	}
	return r
}

// MaxNotificationText is the longest text of a notification, in characters (api/bridge.yaml NotificationInput).
const MaxNotificationText = 1000

// SendNotification calls sendNotification (C-30.FR-2) in class with the Idempotency-Key key: in, its text cut to
// MaxNotificationText characters, to the person at its contact through a bridge in the role gateway. A successful
// answer without a notification_id of 1 to 512 characters is invalid. The texts of a failure are the bridge's, masked
// of the token and the push secret; the caller masks the contact and the text in them.
func (c *Client) SendNotification(ctx context.Context, class outbound.Class, key string, in gen.NotificationInput) (
	gen.NotificationSent, Result) {
	var out gen.NotificationSent
	in.Text = cutText(in.Text, MaxNotificationText)
	_, r := c.do(ctx, class, "sendNotification", http.MethodPost, "notifications", idempotency(key), in, &out)
	if r.OK() && !validID(out.NotificationId) {
		return gen.NotificationSent{}, notExpected(r.Status, "POST notifications")
	}
	return out, r
}

// cutText is s cut to at most n characters.
func cutText(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// idempotency is the header that carries key, none for an empty key.
func idempotency(key string) http.Header {
	if key == "" {
		return nil
	}
	return http.Header{"Idempotency-Key": {key}}
}

// validID reports whether id is a message_id or thread_ref of the protocol: 1 to 512 characters.
func validID(id string) bool {
	n := utf8.RuneCountInString(id)
	return n >= 1 && n <= maxID
}

// notExpected is the Result of a successful status whose answer does not match the protocol.
func notExpected(status int, call string) Result {
	return Result{Status: status, Classification: Classification{Class: ClassInvalid},
		Error: outbound.Untrusted(call + ": the answer is not the expected JSON")}
}

// Unknown extensions cannot supply or replace protocol fields, even when
// their names differ from those fields only in case.
func unmarshalExact(raw []byte, out any) error {
	return jsonv2.Unmarshal(raw, out, json.DefaultOptionsV1(), jsonv2.MatchCaseInsensitiveNames(false))
}

// do makes one call of the operation op of the protocol, method on path below `<base>/v1/` in the client class, with
// body as JSON unless it is nil and the extra header, such as Idempotency-Key, and reads a successful answer into out
// unless it is nil. It returns the outbound result, whose body the caller may read, and how the call ended. Whether the
// request was written is traced on the request's context: a call without an answer whose request was written may have
// reached the bridge.
func (c *Client) do(ctx context.Context, class outbound.Class, op, method, path string, header http.Header, body,
	out any) (outbound.Result, Result) {
	return c.call(ctx, clientKey{class: class}, op, method, path, header, body, out)
}

// call is do through the outbound client k; a query of path is left out of the texts of its failures. A client without
// a token makes no call. The Request log leaves out a pollEvents that ended without events.
func (c *Client) call(ctx context.Context, k clientKey, op, method, path string, header http.Header, body,
	out any) (outbound.Result, Result) {
	if c.settings.Token == "" {
		return outbound.Result{}, Result{Classification: Classification{Class: ClassInvalid},
			Error: outbound.Untrusted(errNoToken.Error())}
	}
	name, _, _ := strings.Cut(path, "?")
	oc, err := c.client(k)
	if err != nil {
		return outbound.Result{}, Result{Classification: Classification{Class: ClassInvalid},
			Error: outbound.Untrusted(err.Error())}
	}
	h := header.Clone()
	if h == nil {
		h = http.Header{}
	}
	h.Set("Authorization", "Bearer "+string(c.settings.Token))
	h.Set("Accept", "application/json, "+problemType)
	var data []byte
	if body != nil {
		if data, err = json.Marshal(messageWire(body)); err != nil {
			return outbound.Result{}, Result{Classification: Classification{Class: ClassInvalid},
				Error: outbound.Untrusted(method + " " + name + ": the request is not valid JSON")}
		}
		switch op {
		case "postMessage", "editMessage", "replyInThread", "editThreadReply":
			if len(data) > messages.BridgeRequestBytes {
				return outbound.Result{}, Result{Classification: Classification{Class: ClassInvalid},
					Error: "the Bridge message exceeds the JSON request limit"}
			}
		}
		h.Set("Content-Type", "application/json")
	}
	var wrote atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteRequest: func(w httptrace.WroteRequestInfo) {
		if w.Err == nil {
			wrote.Store(true)
		}
	}})
	mask := requestlog.DirectMask(ctx)
	var skip func(int, []byte) bool
	if op == "pollEvents" {
		skip = noEvents
		mask = requestlog.MaskBridgePoll
	}
	req := outbound.Request{Method: method, URL: "v1/" + path, Header: h, Body: data,
		Mapping: mapping, ClassifyBody: problemText, Operation: op, SkipRecord: skip, MaskRecord: mask}
	var r Result
	if k.class == outbound.ClassDelivery && c.settings.Business != nil {
		// A problem's class takes precedence over the status (C-22.FR-8).
		// Classify once, before a synchronous Request log write can delay
		// the hold, even when outbound classified the status as Transient.
		req.OnResponse = func(at time.Time, res outbound.Result, err error) {
			business := c.settings.Business.Now()
			r = c.resultOf(res, err, wrote.Load(), at)
			if r.Classification.Class != ClassRateLimited {
				return
			}
			r.limitedAt, r.businessAt = at, business
			hold, _ := ctx.Value(directHoldKey{}).(func(context.Context, delivery.Outcome))
			if hold != nil {
				if out := directOutcome(r, op == "sendDirectMessage"); out.Kind == delivery.OutcomeRetryAfter {
					hold(ctx, out.Outcome)
				}
			}
		}
	}
	res, err := oc.Do(ctx, req)
	if req.OnResponse == nil || res.Status == 0 {
		r = c.resultOf(res, err, wrote.Load(), time.Time{})
	}
	if !r.OK() && mask != nil && (op != "pollEvents" || requestlog.PrivateBridgeEvent(res.Body)) {
		// A provider can repeat the account, code or press in its problem text.
		r.Error = "the private request failed"
	}
	if !r.OK() || out == nil {
		return res, r
	}
	if err := json.Unmarshal(res.Body, out); err != nil {
		return res, Result{Status: res.Status, Classification: Classification{Class: ClassInvalid},
			Error: outbound.Untrusted(method + " " + name + ": the answer is not the expected JSON")}
	}
	return res, r
}

// dryProbe is `GET <base>/v1/info` without the token (C-22.FR-2), which a bridge answers 401 with a problem. It returns
// the outbound result, whose answer the check names, and how the call ended.
func (c *Client) dryProbe(ctx context.Context, class outbound.Class) (outbound.Result, Result) {
	oc, err := c.client(clientKey{class: class})
	if err != nil {
		return outbound.Result{}, Result{Classification: Classification{Class: ClassInvalid},
			Error: outbound.Untrusted(err.Error())}
	}
	res, err := oc.Do(ctx, outbound.Request{Method: http.MethodGet, URL: "v1/info",
		Header: http.Header{"Accept": {"application/json, " + problemType}}, Mapping: mapping,
		ClassifyBody: problemText, Operation: "getInfo"})
	return res, c.resultOf(res, err, false, time.Time{})
}

// noEvents reports whether the answer body of a pollEvents that succeeded carries no event, which the Request log
// leaves out (C-23.FR-1): a long poll ends so every PollWait while nothing happens.
func noEvents(_ int, body []byte) bool {
	var b struct {
		Events *[]json.RawMessage `json:"events"`
	}
	return unmarshalExact(body, &b) == nil && b.Events != nil && len(*b.Events) == 0
}

// resultOf is the Result of an outbound call: without an answer it is transient — a request that could not be built
// is invalid and a blocked address forbidden — and Unanswered when its request was written (wrote); an error answer
// is classified by Classify, with the masked text of its problem. A 407 through the Connection's proxy is the proxy's
// refusal, not an answer of the bridge (D338): a call without an answer, as the HTTPS CONNECT that a proxy refuses is.
func (c *Client) resultOf(res outbound.Result, err error, wrote bool, received time.Time) Result {
	r := Result{Status: res.Status}
	if err == nil {
		return r
	}
	r.Error = outbound.Untrusted(err.Error())
	switch {
	case res.Status == 0:
		oe, _ := errors.AsType[*outbound.Error](err)
		if oe != nil {
			r.Network = oe.Network
		}
		r.Blocked = res.Outcome == outbound.OutcomeBlocked
		switch {
		case r.Blocked:
			r.Classification = Classification{Class: ClassForbidden}
		case res.Outcome == outbound.OutcomeFatal:
			r.Classification = Classification{Class: ClassInvalid}
		default:
			r.Classification = Classify(0, 0, false, nil)
			r.Unanswered = wrote
		}
	case res.Status == http.StatusProxyAuthRequired && c.settings.Proxy != nil:
		r.Status, r.Network, r.Error = 0, outbound.NetworkProxyAuth, MessageProxyRefused
		r.Classification = Classify(0, 0, false, nil)
	case res.Status < http.StatusMultipleChoices, res.Outcome == outbound.OutcomeRedirect:
		// A successful status whose answer was not read (larger than maxAnswerBytes), and a redirect, never followed.
		r.Classification = Classification{Class: ClassInvalid}
	default:
		p := problemOf(res)
		if received.IsZero() {
			received = c.network.Real.Now()
		}
		delay, has := retryAfter(res.Header, received)
		r.Classification = Classify(res.Status, delay, has, p)
		if p != nil && textOf(*p) != "" {
			r.Error = res.ProviderError
		}
	}
	return r
}

// problemOf is the problem of an error answer, when it is one: application/problem+json that decodes.
func problemOf(res outbound.Result) *gen.Problem {
	mt, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || mt != problemType {
		return nil
	}
	var p gen.Problem
	if unmarshalExact(res.Body, &p) != nil {
		return nil
	}
	return &p
}

// problemText hands outbound the text of an error answer that looks like a problem — its detail, or its title — so
// that outbound masks it into ProviderError; a successful answer reports no error.
func problemText(status int, body []byte) (outbound.BodyError, bool) {
	if status >= http.StatusOK && status < http.StatusMultipleChoices {
		return outbound.BodyError{}, false
	}
	var p gen.Problem
	if unmarshalExact(body, &p) != nil || textOf(p) == "" {
		return outbound.BodyError{}, false
	}
	return outbound.BodyError{Code: status, Text: textOf(p)}, true
}

// textOf is the text of a problem that a person reads: its detail, or its title.
func textOf(p gen.Problem) string {
	if p.Detail != nil && *p.Detail != "" {
		return *p.Detail
	}
	if p.Title != nil {
		return *p.Title
	}
	return ""
}

// mapping classifies a status for outbound — its metrics and the retries of the background class — as the protocol
// does without a problem (ADR-0017): 429, and 503 with Retry-After, wait; 408 and other 5xx are transient; 401 and
// 403 fatal; anything else unknown.
func mapping(status int, _ time.Duration, hasRetryAfter bool) outbound.Outcome {
	switch {
	case status >= http.StatusOK && status < http.StatusMultipleChoices:
		return outbound.OutcomeOK
	case status == http.StatusTooManyRequests, status == http.StatusServiceUnavailable && hasRetryAfter:
		return outbound.OutcomeRetryAfter
	case status == http.StatusRequestTimeout, status >= 500 && status < 600:
		return outbound.OutcomeTransient
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return outbound.OutcomeFatal
	}
	return outbound.OutcomeUnknown
}

// retryAfter reads Retry-After as seconds or as an HTTP date, relative to now; a date in the past is no delay.
func retryAfter(h http.Header, now time.Time) (time.Duration, bool) {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0, false
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n < 0 || n > int64(maxRetryAfter/time.Second) {
			return 0, false
		}
		return time.Duration(n) * time.Second, true
	}
	t, err := http.ParseTime(v)
	if err != nil {
		return 0, false
	}
	return max(t.Sub(now), 0), true
}

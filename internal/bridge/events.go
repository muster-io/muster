// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/requestlog"
)

// The types of the events of the Bridge protocol (C-22.FR-11).
const (
	TypePress                    = "press"
	TypeThreadMessage            = "thread_message"
	TypeAccountLink              = "account_link"
	TypeMessageDeleted           = "message_deleted"
	TypeNotificationAcknowledged = "notification_acknowledged"
)

// The event delivery modes of a Bridge Connection (connection.bridge.event_delivery).
const (
	EventDeliveryPoll = string(gen.Poll)
	EventDeliveryPush = string(gen.Push)
)

// EventDedupWindow is bridge.event_dedup_window: an event id of a Connection is handled once within it, on the
// business clock.
const EventDedupWindow = 24 * time.Hour

// ParallelEvents is bridge.parallel_events: the most Bridge events one process handles at a time, over all its Bridge
// Connections and both event delivery modes; the others wait for a slot. An event being handled holds a connection of
// the main pool for its claim while its Command takes one more, as telegram.ParallelUpdates bounds Telegram updates.
const ParallelEvents = 2

// EventMaxAge is bridge.event_max_age: a press, a Text command or a notification_acknowledged older than this after
// its occurred_at, by the real clock, is dropped, unanswered, and logged.
const EventMaxAge = time.Hour

// The bounds of the members of an event, from api/bridge.yaml.
const (
	maxDisplayName = 200
	maxHandle      = 320
	maxText        = 4000
)

var (
	eventIDRe = regexp.MustCompile(`^[!-~]{1,200}$`)
	tokenRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	// actionDataRe is the data of a button or of a notification's action, as api/bridge.yaml allows it.
	actionDataRe = regexp.MustCompile(`^[!-~]{1,64}$`)
)

// ErrNotAnEvent is a body that is no event of the Bridge protocol: not a JSON object, of a type the protocol does not
// define, or without a member its type requires or with one out of its bounds. The wrapped text names what is wrong,
// never a value of the body.
var ErrNotAnEvent = errors.New("the body is not an event of the bridge protocol")

// ErrNoConnection is a Bridge Connection that is unknown, deleted or not a Bridge Connection.
var ErrNoConnection = errors.New("no such bridge connection")

// Event is one event of the Bridge protocol, checked against api/bridge.yaml, since the generated models check
// nothing. MessageID is a press's, a Thread message's and a message_deleted event's; User a press's, a Thread
// message's and an account_link event's; Data a press's and a notification_acknowledged event's, the action data of
// its notification; Text and ThreadRef a Thread message's; Token an account_link event's; NotificationID a
// notification_acknowledged event's.
type Event struct {
	ID             string
	Type           string
	OccurredAt     time.Time
	MessageID      string
	DirectChatID   string
	User           gen.Person
	Data           string
	Text           string
	ThreadRef      *string
	Token          string
	NotificationID string
}

func (ev Event) privatePress() bool {
	return ev.Type == TypePress && (ev.DirectChatID != "" || buttons.LooksDirect(ev.Data))
}
func (ev Event) logAccount() string {
	if ev.privatePress() {
		return ""
	}
	return ev.User.ExternalId
}

func notAnEvent(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrNotAnEvent, fmt.Sprintf(format, args...))
}

// required are the members each type of event must have, besides id, type and occurred_at.
var required = map[string][]string{
	TypePress:                    {"message_id", "user", "data"},
	TypeThreadMessage:            {"message_id", "thread_ref", "user", "text"},
	TypeAccountLink:              {"token", "user"},
	TypeMessageDeleted:           {"message_id"},
	TypeNotificationAcknowledged: {"notification_id", "data"},
}

// DecodeEvent decodes one event of the Bridge protocol (C-22.FR-11) with the generated models and checks it against
// api/bridge.yaml: a JSON object of one of the five types, with its id, occurred_at and every member its type requires,
// within their bounds; members it does not know are ignored. Anything else is ErrNotAnEvent.
func DecodeEvent(raw []byte) (Event, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil || members == nil {
		return Event{}, notAnEvent("not a JSON object")
	}
	var base gen.EventBase
	if err := unmarshalExact(raw, &base); err != nil {
		return Event{}, notAnEvent("id, type or occurred_at is not of its type")
	}
	names, ok := required[base.Type]
	if !ok {
		return Event{}, notAnEvent("the type is not one of the protocol")
	}
	for _, name := range append([]string{"id", "occurred_at"}, names...) {
		v, ok := members[name]
		if !ok {
			return Event{}, notAnEvent("%s is missing", name)
		}
		if name != "thread_ref" && bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return Event{}, notAnEvent("%s is null", name)
		}
	}
	if !eventIDRe.MatchString(base.Id) {
		return Event{}, notAnEvent("id is not 1 to 200 printable ASCII characters without spaces")
	}
	if base.OccurredAt.IsZero() {
		return Event{}, notAnEvent("occurred_at is not a date-time")
	}
	// Select the generated model by the exact type already checked above.
	// The generated union would read type again with case-insensitive names.
	var v any
	switch base.Type {
	case TypePress:
		v = new(gen.PressEvent)
	case TypeThreadMessage:
		v = new(gen.ThreadMessageEvent)
	case TypeAccountLink:
		v = new(gen.AccountLinkEvent)
	case TypeMessageDeleted:
		v = new(gen.MessageDeletedEvent)
	case TypeNotificationAcknowledged:
		v = new(gen.NotificationAcknowledgedEvent)
	}
	if err := unmarshalExact(raw, v); err != nil {
		return Event{}, notAnEvent("the members of the %s event are not of their types", base.Type)
	}
	ev := Event{ID: base.Id, Type: base.Type, OccurredAt: base.OccurredAt}
	switch e := v.(type) {
	case *gen.PressEvent:
		if chat, present := members["direct_chat_id"]; present {
			user, _ := object(members["user"])
			ev.DirectChatID = directIdentifier(chat)
			if !utf8.Valid(raw) || ev.DirectChatID == "" || directIdentifier(members["message_id"]) == "" ||
				directIdentifier(user["external_id"]) == "" {
				return Event{}, notAnEvent("invalid direct message identifiers")
			}
		}
		ev.MessageID, ev.User, ev.Data = e.MessageId, e.User, e.Data
	case *gen.ThreadMessageEvent:
		ev.MessageID, ev.User, ev.Text = e.MessageId, e.User, e.Text
		if e.ThreadRef.IsSpecified() && !e.ThreadRef.IsNull() {
			ref := e.ThreadRef.MustGet()
			ev.ThreadRef = &ref
		}
		if utf8.RuneCountInString(ev.Text) > maxText {
			return Event{}, notAnEvent("text is longer than %d characters", maxText)
		}
	case *gen.AccountLinkEvent:
		ev.User, ev.Token = e.User, e.Token
		if !tokenRe.MatchString(ev.Token) {
			return Event{}, notAnEvent("token is not 43 characters of base64url")
		}
	case *gen.MessageDeletedEvent:
		ev.MessageID = e.MessageId
	case *gen.NotificationAcknowledgedEvent:
		ev.NotificationID, ev.Data = e.NotificationId, e.Data
		if !validID(ev.NotificationID) {
			return Event{}, notAnEvent("notification_id is not 1 to %d characters", maxID)
		}
		if !actionDataRe.MatchString(ev.Data) {
			return Event{}, notAnEvent("data is not 1 to 64 printable ASCII characters without spaces")
		}
	}
	if ev.Type != TypeMessageDeleted && ev.Type != TypeNotificationAcknowledged {
		if err := checkPerson(members["user"], ev.User); err != nil {
			return Event{}, err
		}
	}
	return ev, nil
}

// checkPerson checks the member user of an event: an object with external_id and display_name within their bounds,
// and a handle that is a string within its bound or null.
func checkPerson(raw json.RawMessage, p gen.Person) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil || members == nil {
		return notAnEvent("user is not an object")
	}
	for _, name := range []string{"external_id", "display_name"} {
		if _, ok := members[name]; !ok {
			return notAnEvent("user.%s is missing", name)
		}
	}
	if n := utf8.RuneCountInString(p.ExternalId); n < 1 || n > maxID {
		return notAnEvent("user.external_id is not 1 to %d characters", maxID)
	}
	if n := utf8.RuneCountInString(p.DisplayName); n < 1 || n > maxDisplayName {
		return notAnEvent("user.display_name is not 1 to %d characters", maxDisplayName)
	}
	if p.Handle.IsSpecified() && !p.Handle.IsNull() && utf8.RuneCountInString(p.Handle.MustGet()) > maxHandle {
		return notAnEvent("user.handle is longer than %d characters", maxHandle)
	}
	return nil
}

// Polled is a Bridge Connection that receives its events by polling, with the stored cursor of its events, nil for
// none. Err is why its client could not be built, such as a token that cannot be opened: the Connection then has no
// client and is not polled.
type Polled struct {
	Conn   Conn
	Cursor *string
	Err    error
}

// Connections are the Bridge Connections as the event paths need them, declared by their consumer;
// *connections.Service implements them and internal/runtime wires it, since internal/connections imports this package.
type Connections interface {
	// PushConnection is the Bridge Connection publicID with its event delivery mode, and in push mode its client,
	// whose settings hold the push secret; a Connection in poll mode has no client, since its secrets are never opened
	// for a push. A Connection that is unknown, deleted or not a Bridge Connection is ErrNoConnection.
	PushConnection(ctx context.Context, publicID string) (Conn, string, error)
	// PollingConnections lists the Bridge Connections that are not deleted and receive their events by polling, each
	// with its client, kept until the Connection changes, and its stored cursor; one whose client cannot be built has
	// Err instead of a client.
	PollingConnections(ctx context.Context) ([]Polled, error)
	// StoreEventsCursor stores the cursor of the events of c, or drops it when cursor is nil, unless the Connection
	// changed since c was read.
	StoreEventsCursor(ctx context.Context, c Conn, cursor *string) error
	// HandleEventOnce runs f for the event eventID of the Connection connectionID unless its id was recorded within
	// EventDedupWindow, under the transaction advisory lock of the event's claim, so that a second copy of the event
	// waits for the first and then finds the id recorded; once f succeeded it records the id and commits. It reports
	// whether f ran. An error of f records nothing, so that the event comes again.
	HandleEventOnce(ctx context.Context, connectionID int64, eventID string, f func(context.Context) error) (bool,
		error)
}

// Acknowledgements handle the notification_acknowledged events of Notification gateways (C-30.FR-6), declared by
// their consumer; S-173 registers them. Acknowledged runs inside the event's claim and returns the text to answer the
// person with, empty for none.
type Acknowledgements interface {
	Acknowledged(ctx context.Context, c Conn, ev Event) (string, error)
}

// handled is what the handling of an event leads to once its claim committed: the line to log, when there is one; the
// text to answer the person behind the event with, empty for none; what failed without failing the event, such as a
// Command, logged with the line; and after, when set, what runs once the answer was made or failed, with its error,
// such as the log of an Account link.
type handled struct {
	line   logging.Event
	fields []logging.Field
	answer string
	err    error
	after  func(ctx context.Context, answerErr error)
}

// Events is the one handler of Bridge events for both event delivery modes (C-22.FR-11, ADR-0017): the poller and the
// push callback hand it every event they decoded. It handles at most Parallel events at a time, claims each event id
// of a Connection through Store, dispatches the event inside the claim — a Command runs through the dispatcher in its
// own transaction — and, once the claim committed, answers the person behind it and logs what it did, all before the
// event is acknowledged. Every event type of the protocol is handled, whatever the Connection's info declares.
type Events struct {
	Store Connections
	// Bindings find the message an event names among the Connection's deliveries, and start the deleted Root message
	// flow.
	Bindings Bindings
	// Links map the account behind an event to its User.
	Links Links
	// Linker links the accounts of account_link events (C-22.FR-15).
	Linker Linker
	// Commands run the Commands of presses and Text commands through the dispatcher.
	Commands Commands
	// Acknowledgements handle notification_acknowledged events; nil records them as handled and logs
	// bridge_event_unhandled.
	Acknowledgements Acknowledgements
	// Runs record the presses and Text commands on the Test messages of step-by-step tests on their runs (C-42.FR-5);
	// nil records none.
	Runs RunPresses
	// Roles are the Permissions of each Role, which a linked User acts with.
	Roles auth.Roles
	// Keys verify the signed data of a press: the Keyring.
	Keys buttons.Keys
	// Path is the interactive path, which the answers take.
	Path Path
	// Budget is delivery.interactive_budget, within which an answer is made or fails; zero is
	// delivery.InteractiveBudget.
	Budget time.Duration
	// PublicURL is MUSTER_PUBLIC_URL, the base of the profile link of an account without an Account link.
	PublicURL string
	// Clocks: the real clock dates the age of a press or a Text command against bridge.event_max_age, and a Snooze
	// lasts its duration from the business clock.
	Clocks clock.Clocks
	// MaxAge is bridge.event_max_age; zero is EventMaxAge.
	MaxAge time.Duration
	// Parallel is bridge.parallel_events; zero is ParallelEvents.
	Parallel int
	Log      *logging.Logger

	slotsOnce sync.Once
	slots     chan struct{}
	// parked, when set, is called when an event finds no free slot and starts to wait for one; tests set it.
	parked func()
}

// slot waits until fewer than Parallel events are being handled, or ctx ends, and returns the release of the slot it
// took.
func (e *Events) slot(ctx context.Context) (func(), error) {
	e.slotsOnce.Do(func() {
		n := e.Parallel
		if n <= 0 {
			n = ParallelEvents
		}
		e.slots = make(chan struct{}, n)
	})
	release := func() { <-e.slots }
	select {
	case e.slots <- struct{}{}:
		return release, nil
	default:
	}
	if e.parked != nil {
		e.parked()
	}
	select {
	case e.slots <- struct{}{}:
		return release, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Handle handles the event ev of the Connection c once a slot is free (C-22.FR-11). An event whose id the Connection
// handled before is acknowledged without handling it. An error — no slot before ctx ended, or a claim or a handling
// that failed, logged as bridge_event_failed unless ctx ended, as when the Leader stops polling — records nothing: the
// poller keeps its cursor and the push callback answers 500, so that the event comes again. Once the claim committed,
// the person behind the event is answered, when there is something to say (C-22.FR-13), before Handle returns and so
// before the poller stores the next cursor or the push callback answers 204; a crash or a failure of the answer
// leaves the person without one, which is logged with the event's line and never retried.
func (e *Events) Handle(ctx context.Context, c Conn, ev Event) error {
	eventID := ev.ID
	if ev.privatePress() {
		eventID = "[redacted]"
		ctx = requestlog.WithDirect(ctx, logging.Secret(ev.ID), logging.Secret(ev.DirectChatID), logging.Secret(ev.User.ExternalId), logging.Secret(ev.MessageID), logging.Secret(ev.Data))
	}
	release, err := e.slot(ctx)
	if err != nil {
		return fmt.Errorf("handle the %s event %s of the connection %s: %w", ev.Type, eventID, c.PublicID, err)
	}
	var h handled
	ran, err := e.Store.HandleEventOnce(ctx, c.ID, ev.ID, func(ctx context.Context) error {
		var err error
		h, err = e.dispatch(ctx, c, ev)
		return err
	})
	release()
	if err != nil && ev.privatePress() {
		err = errors.New("could not handle a direct message press")
	}
	if err != nil {
		if ctx.Err() == nil {
			e.Log.Log(ctx, logging.BridgeEventFailed, logging.F("connection", c.PublicID),
				logging.F("event_id", eventID), logging.F("type", ev.Type), logging.F("error", err.Error()))
		}
		return fmt.Errorf("handle the %s event %s of the connection %s: %w", ev.Type, eventID, c.PublicID, err)
	}
	if !ran {
		return nil
	}
	var answerErr error
	if h.answer != "" {
		answerErr = e.answer(ctx, c, ev.ID, h.answer)
		h.err = errors.Join(h.err, answerErr)
	}
	if h.after != nil {
		h.after(ctx, answerErr)
	}
	if h.line.Name() != "" {
		fields := h.fields
		if h.err != nil {
			text := h.err.Error()
			if ev.privatePress() {
				text = "could not process or answer a direct message press"
			}
			fields = append(slices.Clip(fields), logging.F("error", text))
		}
		e.Log.Log(ctx, h.line, fields...)
	}
	return nil
}

// dispatch handles ev of the Connection c inside its claim and returns what to answer and log once the claim committed;
// it sends nothing. An event whose context ended fails, so that it is not recorded. A press older than MaxAge by the
// real clock is dropped, unanswered; a recent one runs its Command (presses.go). A Thread message that is a Text
// command runs its Command, and any other is ignored (commands.go). A message_deleted event starts the deleted Root
// message flow at once when it names the current Root message of an open delivery, and changes nothing otherwise; a
// failed start fails the event (C-22.FR-10). An account_link event links the sender's account through the Linker,
// whatever its age (links.go). A notification_acknowledged event older than MaxAge is dropped, unanswered; a recent one
// goes to the Acknowledgements, whose answer is made like any other; without them it is recorded as handled, logged as
// bridge_event_unhandled and so acknowledged (C-22.FR-11), whatever the Connection's roles.
func (e *Events) dispatch(ctx context.Context, c Conn, ev Event) (handled, error) {
	if err := ctx.Err(); err != nil {
		return handled{}, err
	}
	switch ev.Type {
	case TypePress:
		if age, old := e.tooOld(ev); old {
			return handled{line: logging.BridgePressDropped, fields: []logging.Field{
				logging.F("connection", c.PublicID), logging.F("external_id", ev.logAccount()),
				logging.F("age_seconds", int64(age/time.Second))}}, nil
		}
		return e.press(ctx, c, ev)
	case TypeThreadMessage:
		return e.thread(ctx, c, ev)
	case TypeAccountLink:
		return e.link(ctx, c, ev)
	case TypeMessageDeleted:
		if err := e.Bindings.RootDeleted(ctx, c.ID, ev.MessageID); err != nil {
			return handled{}, err
		}
	case TypeNotificationAcknowledged:
		// An acknowledgement that comes again after bridge.event_dedup_window, such as from a gateway that restarted
		// without its cursor, must not make the person the Owner again: an old one is dropped, as a press is.
		if age, old := e.tooOld(ev); old {
			return handled{line: logging.BridgeAcknowledgementDropped, fields: []logging.Field{
				logging.F("connection", c.PublicID), logging.F("event_id", ev.ID),
				logging.F("age_seconds", int64(age/time.Second))}}, nil
		}
		if e.Acknowledgements == nil {
			return handled{line: logging.BridgeEventUnhandled, fields: []logging.Field{
				logging.F("connection", c.PublicID), logging.F("event_id", ev.ID), logging.F("type", ev.Type)}}, nil
		}
		answer, err := e.Acknowledgements.Acknowledged(ctx, c, ev)
		if err != nil {
			return handled{}, err
		}
		return handled{answer: answer}, nil
	}
	return handled{}, nil
}

// tooOld reports whether ev happened more than MaxAge ago by the real clock, with its age.
func (e *Events) tooOld(ev Event) (time.Duration, bool) {
	maxAge := e.MaxAge
	if maxAge <= 0 {
		maxAge = EventMaxAge
	}
	age := e.Clocks.Real.Now().Sub(ev.OccurredAt)
	return age, age > maxAge
}

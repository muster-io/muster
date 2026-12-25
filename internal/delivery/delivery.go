// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Package delivery is the delivery engine (C-11, ADR-0005): the Desired state of each Root message per Alert Group and
// Destination, which the dispatcher's re-render step sets through Enqueue; the delivery worker, which brings the
// actual message to the latest Desired state with one call per change, Urgent first and within the limiters of the
// Destination and its Connection; Thread replies with the Thread batching window; the interactive path for calls a
// person waits for; the delivery events; and the Telegram copy buffer of comment Threads. Only this package writes
// deliveries, thread_replies, rate_limit_buckets, delivery_events and telegram_post_copies, and only its worker, its
// Thread replies and its interactive path call the messenger adapters (lint 3).
package delivery

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	bridgegen "github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/internalalerts"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/publicid"
	"github.com/muster-io/muster/internal/routing"
)

// Channel is the LISTEN/NOTIFY channel that wakes the delivery workers of every replica when a Desired state changes
// or a Thread reply is queued.
const Channel = "muster_delivery"

// The built-in settings of delivery (defaults.md): delivery.interactive_budget, delivery.thread_alerts_listed,
// delivery.transient_backoff from its first step up to its longest wait, the attempt and time budgets of
// delivery.transient_budget, delivery.broken_probe_interval, delivery.storm_calm_period, the minute over which the new
// Alert Groups of a Route are counted against route.storm_threshold, and the wait before a Thread reply that Telegram
// refused even without its reply link is attempted again.
const (
	InteractiveBudget       = 5 * time.Second
	ThreadAlertsListed      = 10
	TransientFirstStep      = 2 * time.Second
	TransientBackoffMax     = 5 * time.Minute
	TransientBudgetAttempts = 10
	TransientBudgetTime     = 30 * time.Minute
	BrokenProbeInterval     = 5 * time.Minute
	StormCalmPeriod         = 5 * time.Minute
	StormWindow             = time.Minute
)

// TelegramPressEditDelay is telegram.press_edit_delay (P-51): an edit of a Telegram Root message that comes due while
// an update of its Connection is being handled — a press not answered yet — is tried again this much later, instead of
// waiting for the press, so that a slow press never holds the worker and its answer still goes out before the edit
// (C-14.FR-5, AC-18). The wait is not an attempt, records no error and takes no limiter token.
const TelegramPressEditDelay = 500 * time.Millisecond

// The defaults of the worker: the lease of a claimed row, renewed before its call, which it outlasts; the rows one
// claim takes, few, so that Urgent work that comes due meanwhile waits behind few calls; the margin after the time its
// tokens are due that a delivery without a token, or after a RetryAfter, waits, so that the interactive path takes the
// next token first; the longest wait between rounds, which bounds what a missed notification costs; the
// shortest one; the first wait after a failed round; the most Thread replies or deliveries one delete of their
// retention removes; and the most batches of Pages whose replies all ended that one round settles, so that a backlog of them,
// such as the replies a Broken Destination dropped at its recovery, does not hold back the deliveries and replies of
// the next round.
const (
	Lease             = time.Minute
	Batch             = 10
	TokenMargin       = 200 * time.Millisecond
	MaxWait           = 30 * time.Second
	MinWait           = 100 * time.Millisecond
	FailureBackoff    = time.Second
	RetentionBatch    = 5000
	PageSettleBatches = 4
)

// Concurrency is the attempts a round of the worker makes at once, its claims included, once a second of its claims
// came back full; until then it makes one at a time (Round). An attempt waits for PostgreSQL most of its time — its
// preparation's transaction, its record's and the work after a first Publication or a Page's reply, each statement a
// round trip — and holds at most one connection of the main pool at a time, none
// while the messenger answers, so a replica holds at most Concurrency connections for delivery, beside the half of a
// pool of max(10, CPUs) that processing keeps to, the gateway sender's own and those of Telegram updates and bridge
// events: at the peak more are asked for than the default pool holds, and the others wait in the pool's queue. Measured
// on the L2 load scenario on 8 CPUs, a pool of 10: 0.2 to 0.9 s of waits for the pool in all over about 155,000
// acquires in a run of about three minutes, against 0.1 to 0.5 s over about 106,000 with one attempt at a time. Four
// keep busy the round's goroutine, which claims and prepares one row after another: the call, the record and the work
// after it of an attempt take about three times as long as its preparation. The calls through one Connection, or to
// one Destination without one, take turns (gate); the records and the work after them do not.
const Concurrency = 4

// The Destination types.
const (
	TypeMattermost = "mattermost"
	TypeTelegram   = "telegram"
	TypeWebhook    = "webhook"
	TypeBridge     = "bridge"
	TypeSlack      = "slack"
)

// Destination is a Destination as delivery calls it: Connection is the internal id of its Connection, nil for an
// outgoing webhook. Buttons is its effective button set — its own, else the Organization's — which its Root messages
// show (C-28.FR-8); nil shows every button.
type Destination struct {
	ID         int64
	PublicID   string
	Name       string
	Type       string
	Connection *int64
	Buttons    *buttons.Set
	// A Thread anchor is only valid for the pair seen when the worker prepared the call.
	TelegramChannel, TelegramDiscussion int64
	// The current Bridge copy belongs to this projection only. An empty
	// string means no snapshot. Stored JSON always has at least one byte.
	BridgeChannel string
	BridgeInfo    string
}

// OutcomeKind classifies what an adapter call ended with (C-11.FR-8).
type OutcomeKind string

// The outcomes of an adapter call; outcomes.go gives each its rule (C-11.FR-8).
const (
	// OutcomeOK is a message the messenger accepted; "not modified" is ok too.
	OutcomeOK         OutcomeKind = "ok"
	OutcomeRetryAfter OutcomeKind = "retry_after"
	OutcomeTransient  OutcomeKind = "transient"
	OutcomeFatal      OutcomeKind = "fatal"
	// OutcomeUnknown is an answer the adapter cannot classify.
	OutcomeUnknown        OutcomeKind = "unknown"
	OutcomeMarkupRejected OutcomeKind = "markup_rejected"
	// OutcomeGone is a Root message that no longer exists in the messenger.
	OutcomeGone OutcomeKind = "gone"
	// OutcomeThreadLost is a Thread the messenger refuses replies to.
	OutcomeThreadLost OutcomeKind = "thread_lost"
	// OutcomeTemplateError is a request of an outgoing webhook whose template failed: nothing was sent (C-15.FR-7).
	OutcomeTemplateError OutcomeKind = "template_error"
	// OutcomeEditWindowClosed is an edit a bridge refused only because of the Root message's age: `gone` with the
	// reason `edit_window_closed` (C-22.FR-8, FR-9).
	OutcomeEditWindowClosed OutcomeKind = "edit_window_closed"
)

// Outcomes are every outcome an adapter may answer with.
var Outcomes = []OutcomeKind{OutcomeOK, OutcomeRetryAfter, OutcomeTransient, OutcomeFatal, OutcomeUnknown,
	OutcomeMarkupRejected, OutcomeGone, OutcomeThreadLost, OutcomeTemplateError, OutcomeEditWindowClosed}

// Scope is what a RetryAfter holds: the Destination, or every Destination of its Connection.
type Scope string

// The scopes of a RetryAfter.
const (
	ScopeDestination Scope = "destination"
	ScopeConnection  Scope = "connection"
)

// Outcome is what an adapter call ended with. An ok Publication or Thread reply names its message; a RetryAfter the
// exact delay and its scope; a failure carries the provider's error text, masked of secrets and untrusted. Status is
// the HTTP status of the answer, or the error_code a Telegram answer reports, 0 when the outcome carries no status. An
// outgoing webhook in the template mode also reports the values the extraction rules of its "create" or "open thread"
// found (Values), by rule name, and the rules that found nothing (Missing); that "open thread" ran (ThreadOpened),
// whatever the reply after it came to; that its request templates rendered (Rendered), which ends the Destination's
// template error; and the request it ended with (Request: create, update, open_thread, reply_in_thread or events)
// (C-15.FR-3, FR-4, FR-7). A bridge's Publication or Thread reply also reports the Thread its answer named (ThreadRef,
// the `thread_ref` stored for the next reply), whether the answer was the first result of the call's idempotency key
// (Replayed), and, when the call failed, whether the request may have reached the messenger without its answer — a
// timeout, or a connection lost after the request was sent (Unanswered) (C-22.FR-6), and the public ids of the people
// whose Mentions its Mention line left out for the message's length (LeftOut, C-12.FR-11), the groups and mentions of
// everyone that line left out, by their names, a template's tokens included (LeftOutMentions), and of the people it
// named by the plain name for want of a marker, which mentions nobody (Plain, C-22.FR-16). A notification of a
// Notification gateway that Muster refused without reaching the gateway — its Connection is gone, or its info no
// longer declares the role gateway — is NotSent (C-30.FR-8). An adapter that observes a shared Telegram chat hold
// before HTTP also sets NotSent on its RetryAfter, so the worker reschedules the row without counting a new call.
// A call blocked by the outbound policy reached the policy and is counted.
type Outcome struct {
	Kind            OutcomeKind
	MessageID       string
	MessageURL      string
	RetryAfter      time.Duration
	Scope           Scope
	Error           outbound.Untrusted
	Status          int
	Values          map[string]string
	Missing         []string
	ThreadOpened    bool
	Rendered        bool
	Request         string
	ThreadRef       string
	Replayed        bool
	Unanswered      bool
	NotSent         bool
	LeftOut         []string
	LeftOutMentions []mentions.Target
	Plain           []string
	// PublishedProfile measures a Quiet edit under the Bridge capabilities
	// actually used for a new Root. They may have changed since enqueue.
	PublishedProfile *messages.ProfileRequest
	// The Telegram adapter refused the prepared address before HTTP.
	// A fresh binding can be retried without a messenger failure.
	TelegramAddressChanged bool
	// limitedAt is the real-clock receipt time for a Telegram chat's 429.
	limitedAt time.Time
	// heldUntil is the business deadline of a RetryAfter, captured at receipt before a shared
	// Telegram hold can wait on a lock, or when a round's gate first sees another adapter's answer.
	// The gate, record and interactive path all take this deadline as is.
	heldUntil time.Time
	// A Telegram chat and the whole Connection can have different deadlines
	// when the 429s that triggered the wider hold settled out of order.
	connectionUntil time.Time
	// A failed worker check before HTTP cannot be recorded as a failure
	// of the messenger. A Publication may already have a start to cancel.
	holdErr error
	// A Bridge reply lost its lease or its Root message while waiting for info.
	// The adapter made no request to the Thread and there is no outcome to record.
	staleReply bool
}

// Call is one adapter call: its client class (ADR-0015) — delivery for the worker, interactive for the interactive
// path — its Destination, and for a new message its loudness, its symbolic Mentions and, for a Loud one, their
// targets in the Destination (C-12.FR-8), which the adapter renders in its messenger's syntax. An edit is always Quiet
// and mentions nobody. Plain asks for the same text without markup, after the messenger rejected the markup
// (C-11.FR-8). Key is the idempotency key of a Publication, Thread reply or Page to an Idempotent adapter, empty otherwise.
type Call struct {
	// CheckConnectionHold rechecks a worker call after a Bridge info read.
	CheckConnectionHold func(context.Context) *Outcome
	Class               outbound.Class
	Destination         Destination
	Loudness            groups.Loudness
	Mentions            []groups.Mention
	Targets             []mentions.Target
	Plain               bool
	Key                 string
	// Webhook is what a request of an outgoing webhook in the template mode reads besides the Message, which it does
	// not use; nil for a messenger.
	Webhook *WebhookCall
}

// WebhookCall is what a request of an outgoing webhook in the template mode reads (C-15.FR-3): the Desired state its
// templates render (a RequestState), the values extracted from the responses of its "create" and "open thread",
// whether "open thread" ran, the lifecycle event a Thread reply carries, and the text of the final edit, empty for
// another call.
type WebhookCall struct {
	State        []byte
	Response     map[string]string
	ThreadOpened bool
	Event        string
	Final        string
}

// Requests renders the Desired state of an outgoing webhook in the template mode (C-15.FR-3), declared here by its
// consumer; *webhooks.Adapter implements it. Desired renders, reading the Destination destinationID through db, its
// "update" request for st, with its Secrets and the values extracted from responses left out, and returns the hash of
// the request: a change that leaves the request as it was makes no call, as for a messenger whose text did not change.
// A request that fails to render has a hash of its own for each state, so that the call that fails is made.
type Requests interface {
	Desired(ctx context.Context, db dbgen.DBTX, destinationID int64, st RequestState) ([]byte, error)
}

// MentionStormStarted is the symbolic Mention of the first publication of a Storm summary, which only the Mention
// entries for storm_started apply to (C-28.FR-7, C-11.FR-6 revised for L2); an L1 summary carried new_alert_group.
const MentionStormStarted = groups.Mention(mentions.EventStormStarted)

// Mentioner resolves the symbolic Mentions of a Loud message into the targets of its Destination (C-12.FR-8), and the
// people its entries named into those it mentions and those it does not (C-28.FR-3), reading through the transaction
// of the call's preparation; declared by its consumer, *mentions.Service implements it.
type Mentioner interface {
	Resolve(ctx context.Context, db mentions.DBTX, org int64, r mentions.Request) (mentions.Result, error)
}

// targets are the resolved Mentions of a call of the Destination d about the Alert Group group and its lifecycle event
// seq, or about the Storm storm of a Storm summary (C-28.FR-3, FR-7): none for a Quiet one, without Mentions or without
// a Mentioner. The request carries no time: the Mentioner takes the On-call at the time of the event, which it reads in
// the transaction db, so that a send the limiter delayed or a retry mentions the On-call of the event, not of the
// attempt.
func (w *Worker) targets(ctx context.Context, db mentions.DBTX, org int64, d Destination, group, storm, seq int64,
	loud groups.Loudness, ms []groups.Mention) (mentions.Result, error) {
	if w.Mentions == nil || loud != groups.Loud || len(ms) == 0 {
		return mentions.Result{}, nil
	}
	names := make([]string, len(ms))
	for i, m := range ms {
		names[i] = string(m)
	}
	out, err := w.Mentions.Resolve(ctx, db, org, mentions.Request{DestinationID: d.ID, DestinationType: d.Type,
		ConnectionID: d.Connection, AlertGroupID: group, StormID: storm, Seq: seq, Mentions: names})
	if err != nil {
		return mentions.Result{}, fmt.Errorf("resolve the mentions: %w", err)
	}
	return out, nil
}

// Root is the Root message a Thread reply goes under: its message id and its Thread anchor — in Telegram, the
// automatic copy in the discussion group while the Thread is attached to it, or the last reply of a Thread that is
// not attached, neither for the first reply of an unattached chain; for a bridge, the last `thread_ref` its post or a
// reply returned, empty without one.
type Root struct {
	MessageID      string
	ThreadAnchorID string
	ChainLastID    string
}

// Adapter is what a Destination type implements, declared here by its consumer (ADR-0016). Publish sends a new Root
// message, Update edits one, Reply sends into its Thread; LengthLimit is the longest text the messenger takes. Lint 3
// allows these calls only in worker.go, threads.go and interactive.go.
type Adapter interface {
	Publish(ctx context.Context, c Call, m Message) Outcome
	Update(ctx context.Context, c Call, messageID string, m Message) Outcome
	Reply(ctx context.Context, c Call, root Root, m Message) Outcome
	LengthLimit() int
}

// Idempotent is an Adapter whose messenger keeps idempotency keys (C-22.FR-6): its Publications and Thread replies
// carry the key of their Call, a retry of a started Publication records no possible duplicate before the call, and
// its outcome records one unless it was Replayed. *bridge.Adapter implements it. PublicationKey is the key of the
// Publication number publication of the delivery deliveryID, the same for every retry of it; ReplyKey that of the
// Thread reply replyID.
type Idempotent interface {
	PublicationKey(d Destination, deliveryID, publication int64) string
	ReplyKey(d Destination, replyID int64) string
}

// EditWindowed is an Adapter whose messenger edits a Root message only for a while after its Publication
// (C-22.FR-9); *bridge.Adapter implements it. EditWindow is that while for the Destination of c, read outside any
// transaction from the info of its Connection, again past bridge.info_max_age; ok is false when edits never expire or
// the info cannot be read, and the messenger's own refusal of an edit then marks the Root message past its window.
// PointerKey is the idempotency key of the Thread reply that points from Root message number publication of the
// delivery deliveryID to the one that replaced it; FinalKey that of a final edit sent as a Thread reply.
type EditWindowed interface {
	EditWindow(ctx context.Context, c Call) (time.Duration, bool)
	PointerKey(d Destination, deliveryID, publication int64) string
	FinalKey(d Destination, deliveryID int64) string
}

// Notification is one notification through a Notification gateway (C-30.FR-2): the Connection of the gateway, the
// person's contact, the plain text in the person's language (en or ru), and the action that acknowledges it, nil for a
// confirmation code, which there is nothing to acknowledge in. The contact and the text are personal data: no log line
// and no Outcome's error carries them.
type Notification struct {
	Connection int64
	Contact    string
	Text       string
	Language   string
	Action     *NotificationAction
}

// NotificationAction is how the person acknowledges a notification: Data, signed action data of at most 64 printable
// ASCII bytes like a button's, which the event notification_acknowledged returns unchanged, and Label, how to do it,
// such as "Press 1 to acknowledge".
type NotificationAction struct {
	Data  string
	Label string
}

// Gateway is a Notification gateway (C-30.FR-5), declared here by its consumer (ADR-0016); *bridge.Adapter implements
// it. Notify sends n with the idempotency key of c in its client class, limited by its caller through the gateway
// Connection's limiter; an ok outcome names the notification in MessageID and whether the answer was Replayed. Lint 3
// allows the call only in interactive.go and, from S-148, in the gateway sender.
type Gateway interface {
	Notify(ctx context.Context, c Call, n Notification) Outcome
}

// Checker is the Destination check an adapter may offer (C-13.FR-10, C-14.FR-14): whether the bot can still reach and
// write to its chat, without sending a message. The Broken probe uses it from S-035 on.
type Checker interface {
	Check(ctx context.Context, c Call) Outcome
}

// Adapters are the adapters by Destination type, wired in the runtime.
type Adapters map[string]Adapter

// EventCall is one events-mode request of an outgoing webhook (C-15.FR-2): its client class, its Destination, the
// webhook-id of its event, kept across retries, and the body rendered when the event was queued.
type EventCall struct {
	Class       outbound.Class
	Destination Destination
	WebhookID   string
	Body        []byte
}

// EventSender sends the events-mode requests of outgoing webhooks (C-15.FR-2, FR-6), declared here by its consumer;
// *webhooks.Adapter implements it. Only the worker's events path and the Broken probe call it.
type EventSender interface {
	SendEvent(ctx context.Context, c EventCall) Outcome
}

// EventSource is a change of an Alert Group as the bodies of its events carry it: the Alert Group after the change, its
// Route and the actor of the change.
type EventSource struct {
	Group         *groups.Group
	RoutePublicID string
	RouteName     string
	Actor         groups.Actor
}

// EventBody is one lifecycle event of a change for one events-mode Destination: the event, whether it is Loud, its
// Mentions in that Destination and when it happened.
type EventBody struct {
	Event      groups.Recorded
	Notify     bool
	Mentions   []mentions.Target
	OccurredAt time.Time
}

// BodyFunc renders the version 1 body of one event of a change.
type BodyFunc func(e EventBody) ([]byte, error)

// EventBodies reads, through the transaction of a change, what the bodies of its events carry and returns the
// function that renders each (C-15.FR-2), declared here by its consumer; *webhooks.Service implements it.
type EventBodies interface {
	EventBodies(ctx context.Context, tx groups.DBTX, in EventSource) (BodyFunc, error)
}

// errorClass is the last_error_class of an outcome, empty for those that have none.
func errorClass(k OutcomeKind) string {
	switch k {
	case OutcomeRetryAfter, OutcomeTransient, OutcomeFatal, OutcomeUnknown, OutcomeTemplateError:
		return string(k)
	case OutcomeOK, OutcomeMarkupRejected, OutcomeGone, OutcomeThreadLost, OutcomeEditWindowClosed:
	}
	return ""
}

// metricOutcome is the outcome label of muster_delivery_attempts_total, empty for the outcomes the catalogue does not
// count.
func metricOutcome(k OutcomeKind) string {
	switch k {
	case OutcomeOK:
		return "delivered"
	case OutcomeRetryAfter, OutcomeTransient, OutcomeFatal, OutcomeUnknown, OutcomeMarkupRejected,
		OutcomeTemplateError:
		return string(k)
	case OutcomeGone, OutcomeThreadLost, OutcomeEditWindowClosed:
	}
	return ""
}

// queries are the queries of the package.
type queries interface {
	NativeConnectionHold(context.Context, dbgen.NativeConnectionHoldParams) (time.Time, error)
	ListRouteDestinations(ctx context.Context, arg dbgen.ListRouteDestinationsParams) (
		[]dbgen.ListRouteDestinationsRow, error)
	GetRouteDelivery(ctx context.Context, arg dbgen.GetRouteDeliveryParams) (dbgen.GetRouteDeliveryRow, error)
	ShareRouteMembership(ctx context.Context, arg dbgen.ShareRouteMembershipParams) error
	EnsureDelivery(ctx context.Context, arg dbgen.EnsureDeliveryParams) (dbgen.EnsureDeliveryRow, error)
	DropOnAttach(ctx context.Context, arg dbgen.DropOnAttachParams) error
	SetDesired(ctx context.Context, arg dbgen.SetDesiredParams) (string, error)
	GetDesiredMessage(ctx context.Context, arg dbgen.GetDesiredMessageParams) (dbgen.GetDesiredMessageRow, error)
	RefreshDesiredMessage(ctx context.Context, arg dbgen.RefreshDesiredMessageParams) error
	SetDeliveryUrgent(ctx context.Context, arg dbgen.SetDeliveryUrgentParams) error
	SetThreadBatchUntil(ctx context.Context, arg dbgen.SetThreadBatchUntilParams) error
	InsertThreadReply(ctx context.Context, arg dbgen.InsertThreadReplyParams) error
	CollectAlerts(ctx context.Context, arg dbgen.CollectAlertsParams) (bool, error)
	NotifyDelivery(ctx context.Context, channel string) error
	ClaimDueDeliveries(ctx context.Context, arg dbgen.ClaimDueDeliveriesParams) ([]dbgen.ClaimDueDeliveriesRow, error)
	BrokenFronts(ctx context.Context, arg dbgen.BrokenFrontsParams) ([]dbgen.BrokenFrontsRow, error)
	ClaimDueDeliveriesPastBroken(ctx context.Context, arg dbgen.ClaimDueDeliveriesPastBrokenParams) (
		[]dbgen.ClaimDueDeliveriesPastBrokenRow, error)
	GetLeasedDelivery(ctx context.Context, arg dbgen.GetLeasedDeliveryParams) (dbgen.GetLeasedDeliveryRow, error)
	GetPublicationState(ctx context.Context, arg dbgen.GetPublicationStateParams) (dbgen.GetPublicationStateRow, error)
	RenewDeliveryLease(ctx context.Context, arg dbgen.RenewDeliveryLeaseParams) error
	RenewHeldDeliveryLease(ctx context.Context, arg dbgen.RenewHeldDeliveryLeaseParams) (int64, error)
	MarkDelivered(ctx context.Context, arg dbgen.MarkDeliveredParams) error
	RescheduleDelivery(ctx context.Context, arg dbgen.RescheduleDeliveryParams) error
	TryShareUpdateLock(ctx context.Context, arg dbgen.TryShareUpdateLockParams) (bool, error)
	StartPublication(ctx context.Context, arg dbgen.StartPublicationParams) (int64, error)
	RecordDelivered(ctx context.Context, arg dbgen.RecordDeliveredParams) (dbgen.RecordDeliveredRow, error)
	RecordDeliveryRetry(ctx context.Context, arg dbgen.RecordDeliveryRetryParams) (dbgen.RecordDeliveryRetryRow, error)
	EnsureBuckets(ctx context.Context, arg dbgen.EnsureBucketsParams) error
	TakeTokens(ctx context.Context, arg dbgen.TakeTokensParams) (dbgen.TakeTokensRow, error)
	HoldBucket(ctx context.Context, arg dbgen.HoldBucketParams) error
	ClaimDueReplies(ctx context.Context, arg dbgen.ClaimDueRepliesParams) ([]dbgen.ClaimDueRepliesRow, error)
	LockReplyDelivery(ctx context.Context, arg dbgen.LockReplyDeliveryParams) error
	GetLeasedReply(ctx context.Context, arg dbgen.GetLeasedReplyParams) (dbgen.GetLeasedReplyRow, error)
	RenewReplyLease(ctx context.Context, arg dbgen.RenewReplyLeaseParams) (int64, error)
	RenewHeldReplyLease(ctx context.Context, arg dbgen.RenewHeldReplyLeaseParams) (int64, error)
	RescheduleReply(ctx context.Context, arg dbgen.RescheduleReplyParams) error
	DropLeasedReply(ctx context.Context, arg dbgen.DropLeasedReplyParams) error
	RecordReplySent(ctx context.Context, arg dbgen.RecordReplySentParams) (int64, error)
	RecordReplyRetry(ctx context.Context, arg dbgen.RecordReplyRetryParams) (dbgen.RecordReplyRetryRow, error)
	NextDeliveryWork(ctx context.Context, arg dbgen.NextDeliveryWorkParams) (dbgen.NextDeliveryWorkRow, error)
	NextLeasedWork(ctx context.Context, arg dbgen.NextLeasedWorkParams) (dbgen.NextLeasedWorkRow, error)
	LimiterDues(ctx context.Context, arg dbgen.LimiterDuesParams) ([]dbgen.LimiterDuesRow, error)
	InsertDeliveryEvent(ctx context.Context, arg dbgen.InsertDeliveryEventParams) error
	ListOpenMentions(ctx context.Context, arg dbgen.ListOpenMentionsParams) ([]dbgen.ListOpenMentionsRow, error)
	GetGroupForDeliveries(ctx context.Context, arg dbgen.GetGroupForDeliveriesParams) (int64, error)
	ListGroupDeliveries(ctx context.Context, arg dbgen.ListGroupDeliveriesParams) ([]dbgen.ListGroupDeliveriesRow, error)
	CountDeliveryQueues(ctx context.Context, arg dbgen.CountDeliveryQueuesParams) ([]dbgen.CountDeliveryQueuesRow,
		error)
	GetRetentionDetailsDays(ctx context.Context, orgID int64) (int64, error)
	DeleteExpiredReplies(ctx context.Context, arg dbgen.DeleteExpiredRepliesParams) (int64, error)
	DeleteExpiredDeliveries(ctx context.Context, arg dbgen.DeleteExpiredDeliveriesParams) (int64, error)
	GetPressBinding(ctx context.Context, arg dbgen.GetPressBindingParams) (dbgen.GetPressBindingRow, error)
	GetPostDestination(ctx context.Context, arg dbgen.GetPostDestinationParams) (dbgen.GetPostDestinationRow, error)
	GetTelegramPressBinding(ctx context.Context, arg dbgen.GetTelegramPressBindingParams) (
		dbgen.GetTelegramPressBindingRow, error)
	GetTestDestination(ctx context.Context, arg dbgen.GetTestDestinationParams) (dbgen.GetTestDestinationRow, error)
	GetReplyPressBinding(ctx context.Context, arg dbgen.GetReplyPressBindingParams) (dbgen.GetReplyPressBindingRow,
		error)
	GetTelegramReplyPressBinding(ctx context.Context, arg dbgen.GetTelegramReplyPressBindingParams) (
		dbgen.GetTelegramReplyPressBindingRow, error)
	outcomeQueries
	copyQueries
	webhookEventQueries
	brokenQueries
	stormQueries
	membershipQueries
	rerenderQueries
	editWindowQueries
	bridgePressQueries
	slackPressQueries
	reachQueries
	pageQueries
	directQueries
	maintenanceQueries
	RecordThreadOpened(ctx context.Context, arg dbgen.RecordThreadOpenedParams) error
	SetDestinationTemplateError(ctx context.Context, arg dbgen.SetDestinationTemplateErrorParams) (
		[]dbgen.SetDestinationTemplateErrorRow, error)
	ClearDestinationTemplateError(ctx context.Context, arg dbgen.ClearDestinationTemplateErrorParams) ([]string, error)
	// Internal alerts and live-update hints are written in the transaction of the change they announce.
	internalalerts.Store
	Notify(ctx context.Context, h db.Hint) error
	// RecordSystemEntry writes a system entry to the Timeline of an Alert Group through groups, its only writer.
	RecordSystemEntry(ctx context.Context, e groups.SystemEntry) error
	// DB is the pool or transaction the queries run on, which the request of an outgoing webhook is rendered through.
	DB() dbgen.DBTX
}

// Store runs the queries of the package over the main pool, alone or in short transactions, and over the
// transaction of a change of an Alert Group.
type Store struct {
	begin   db.Beginner
	db      dbgen.DBTX
	queries func(dbgen.DBTX) queries
}

// NewStore is the Store that begins its transactions with b and runs its other queries on d: the main pool for both.
func NewStore(b db.Beginner, d dbgen.DBTX) *Store {
	return &Store{begin: b, db: d, queries: func(d dbgen.DBTX) queries {
		q := pgQueries{Queries: dbgen.New(d), Store: internalalerts.NewStore(d), exec: d}
		if _, inTx := d.(pgx.Tx); inTx {
			return q
		}
		return poolQueries{pgQueries: q, begin: b}
	}}
}

// pgQueries are the queries of the package and of the Internal alerts over one pool or transaction.
type pgQueries struct {
	*dbgen.Queries
	internalalerts.Store
	exec dbgen.DBTX
}

func (q pgQueries) Notify(ctx context.Context, h db.Hint) error {
	return db.NotifyHint(ctx, q.exec, h)
}

func (q pgQueries) DB() dbgen.DBTX { return q.exec }

func (q pgQueries) RecordSystemEntry(ctx context.Context, e groups.SystemEntry) error {
	return groups.RecordSystemEntry(ctx, q.exec, e)
}

// poolQueries wraps only the writes that also run outside a larger
// transaction. In particular, no lease renewal holds a transaction
// through the adapter call. In a transaction pgQueries uses it directly.
type poolQueries struct {
	pgQueries
	begin db.Beginner
}

func (s poolQueries) RescheduleDelivery(ctx context.Context, arg dbgen.RescheduleDeliveryParams) error {
	return db.Write(ctx, s.begin, func(tx pgx.Tx) error {
		return dbgen.New(tx).RescheduleDelivery(ctx, arg)
	})
}

func (s poolQueries) RenewHeldDeliveryLease(ctx context.Context, arg dbgen.RenewHeldDeliveryLeaseParams) (int64, error) {
	return db.WriteOne(ctx, s.begin, func(tx pgx.Tx) (int64, error) {
		return dbgen.New(tx).RenewHeldDeliveryLease(ctx, arg)
	})
}

func (s poolQueries) RenewHeldReplyLease(ctx context.Context, arg dbgen.RenewHeldReplyLeaseParams) (int64, error) {
	return db.WriteOne(ctx, s.begin, func(tx pgx.Tx) (int64, error) {
		return dbgen.New(tx).RenewHeldReplyLease(ctx, arg)
	})
}

func (s poolQueries) WakeCopyReplies(ctx context.Context, arg dbgen.WakeCopyRepliesParams) (int64, error) {
	return db.WriteOne(ctx, s.begin, func(tx pgx.Tx) (int64, error) {
		return dbgen.New(tx).WakeCopyReplies(ctx, arg)
	})
}

func (s poolQueries) RecordDeliveryRetry(ctx context.Context, arg dbgen.RecordDeliveryRetryParams) (dbgen.RecordDeliveryRetryRow, error) {
	return db.WriteOne(ctx, s.begin, func(tx pgx.Tx) (dbgen.RecordDeliveryRetryRow, error) {
		return dbgen.New(tx).RecordDeliveryRetry(ctx, arg)
	})
}

func (s poolQueries) DropBrokenPageReplies(ctx context.Context, arg dbgen.DropBrokenPageRepliesParams) ([]dbgen.DropBrokenPageRepliesRow, error) {
	return db.WriteOne(ctx, s.begin, func(tx pgx.Tx) ([]dbgen.DropBrokenPageRepliesRow, error) {
		return dbgen.New(tx).DropBrokenPageReplies(ctx, arg)
	})
}

func (s poolQueries) DeleteExpiredDeliveries(ctx context.Context, arg dbgen.DeleteExpiredDeliveriesParams) (int64, error) {
	return db.WriteOne(ctx, s.begin, func(tx pgx.Tx) (int64, error) {
		return dbgen.New(tx).DeleteExpiredDeliveries(ctx, arg)
	})
}

func (s poolQueries) DeleteExpiredReplies(ctx context.Context, arg dbgen.DeleteExpiredRepliesParams) (int64, error) {
	return db.WriteOne(ctx, s.begin, func(tx pgx.Tx) (int64, error) {
		return dbgen.New(tx).DeleteExpiredReplies(ctx, arg)
	})
}

// q are the queries over the pool.
func (s *Store) q() queries { return s.queries(s.db) }

// inTx runs f in one short transaction.
func (s *Store) inTx(ctx context.Context, f func(q queries) error) error {
	return db.Write(ctx, s.begin, func(tx pgx.Tx) error { return f(s.queries(tx)) })
}

// inTxWith runs f in one short transaction with the transaction itself, which the renderer reads through.
func (s *Store) inTxWith(ctx context.Context, f func(tx dbgen.DBTX, q queries) error) error {
	return db.Write(ctx, s.begin, func(tx pgx.Tx) error { return f(tx, s.queries(tx)) })
}

// Config is what a Service needs.
type Config struct {
	// ProfileTarget supplies the native size of a Destination's visible envelope.
	ProfileTarget func(Destination) messages.ProfileRequest
	OrgID         int64
	Store         *Store
	// Business is the business clock: due times, windows and the time of delivery events.
	Business clock.Clock
	// Renderer renders Root messages and Storm summaries (C-12).
	Renderer Renderer
	Log      *logging.Logger
	// RunbookBase is MUSTER_RUNBOOK_BASE_URL, the base of the runbook_url of MusterDestinationBroken.
	RunbookBase string
	// Real is the real clock, against which the leases of calls in flight are compared before the secrets of a deleted
	// Destination are wiped; nil is the system's.
	Real clock.Clock
	// Bodies renders the bodies of outgoing webhook events and Mentions resolves their Mentions; without Bodies no
	// event is queued.
	Bodies   EventBodies
	Mentions Mentioner
	// Requests renders the Desired state of outgoing webhooks in the template mode.
	Requests Requests
	// TeamMentions are the Team mentions of the Teams, which tell where a page_team step can Page (C-28.FR-2); nil
	// mentions no Team.
	TeamMentions mentions.TeamMentions
	// BridgePageOmissions fits the Mention line of a played Page with the stored body limit (bridge.PageOmissions).
	BridgePageOmissions func(maxBodyLength int, targets []mentions.Target) []string
}

// Service is the delivery of an Organization: Enqueue for the dispatcher, the delivery state of Alert Groups, the
// delivery events, the end of a Broken state, the calm check of Storms, the hooks of Routes and Destinations that
// change their Destinations, and the Leader tasks of delivery.
type Service struct {
	profileTarget func(Destination) messages.ProfileRequest
	orgID         int64
	store         *Store
	clock         clock.Clock
	renderer      Renderer
	log           *logging.Logger
	internal      *internalalerts.Raiser
	real          clock.Clock
	bodies        EventBodies
	mentions      Mentioner
	requests      Requests
	// teamMentions are the Team mentions a page_team step Pages by.
	teamMentions        mentions.TeamMentions
	bridgePageOmissions func(int, []mentions.Target) []string
}

// New returns the Service of the Organization in cfg.
func New(cfg Config) *Service {
	var realClock clock.Clock = clock.Real{}
	if cfg.Real != nil {
		realClock = cfg.Real
	}
	return &Service{profileTarget: cfg.ProfileTarget, orgID: cfg.OrgID, store: cfg.Store, clock: cfg.Business, renderer: cfg.Renderer, log: cfg.Log,
		internal: internalalerts.NewRaiser(cfg.OrgID, cfg.RunbookBase), real: realClock, bodies: cfg.Bodies,
		mentions: cfg.Mentions, requests: cfg.Requests, teamMentions: cfg.TeamMentions,
		bridgePageOmissions: cfg.BridgePageOmissions}
}

// ErrNotFound is an Alert Group that does not exist in the Organization.
var ErrNotFound = errors.New("no such alert group")

// StateWaitingForBroken is the delivery state the API shows for a pending delivery whose Destination is Broken; it is
// derived, never stored (schema.md §4.11).
const StateWaitingForBroken = "waiting_for_broken_destination"

// State is the delivery state of an Alert Group in one Destination (C-11.FR-16). PastEditWindow is a pending or
// delivered Bridge Root message past its edit window (C-22.FR-9).
type State struct {
	Destination Ref
	// Entries are the entries that reached the Destination, with the condition each first had (C-26.FR-3).
	Entries           []Entry
	State             string
	ThreadNotAttached bool
	PossibleDuplicate bool
	PastEditWindow    bool
	MessageURL        *string
	Error             *string
	UpdatedAt         time.Time
	// WithheldReason is why a withheld delivery was never published where the API names it — WithheldResolved for one
	// whose Alert Group resolved while a Maintenance window kept it back (C-34.FR-17) — nil otherwise.
	WithheldReason *string
}

// WithheldResolved is the withheld_reason of a delivery never published because its Alert Group resolved while a
// Maintenance window kept it back (C-34.FR-17): "Not posted: resolved during a Maintenance window".
const WithheldResolved = "resolved_in_maintenance"

// Entry is an entry that reached a Destination of an Alert Group: the Route's, or a Team's with the Team, and its
// Severity condition.
type Entry struct {
	Kind      string
	Team      *TeamRef
	Condition string
}

// TeamRef names the Team of an entry, deleted or not.
type TeamRef struct {
	PublicID string
	Name     string
	Slug     string
	Deleted  bool
}

// Ref names a Destination with its health.
type Ref struct {
	PublicID     string
	Name         string
	Type         string
	Health       string
	BrokenSince  *time.Time
	BrokenReason *string
}

// States reads the delivery state of the Alert Group publicID in each of its Destinations, by Destination name.
func (s *Service) States(ctx context.Context, publicID string) ([]State, error) {
	id, err := publicid.Parse(publicid.AlertGroup, publicID)
	if err != nil {
		return nil, ErrNotFound
	}
	q := s.store.q()
	gid, err := q.GetGroupForDeliveries(ctx, dbgen.GetGroupForDeliveriesParams{OrgID: s.orgID, PublicID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read the alert group %s: %w", id, err)
	}
	rows, err := q.ListGroupDeliveries(ctx, dbgen.ListGroupDeliveriesParams{OrgID: s.orgID, AlertGroupID: gid})
	if err != nil {
		return nil, fmt.Errorf("read the deliveries of the alert group %s: %w", id, err)
	}
	entries, err := s.entriesOf(ctx, q, rows)
	if err != nil {
		return nil, err
	}
	out := make([]State, 0, len(rows))
	for i, r := range rows {
		st := State{Entries: entries[i], Destination: Ref{PublicID: r.DestinationPublicID, Name: r.DestinationName,
			Type: r.DestinationType, Health: r.Health, BrokenSince: timeOf(r.BrokenSince),
			BrokenReason: textOf(r.BrokenReason)},
			State: r.State, ThreadNotAttached: r.ThreadState == "unattached", PossibleDuplicate: r.PossibleDuplicate,
			PastEditWindow: r.PastEditWindow && (r.State == "pending" || r.State == "delivered"),
			MessageURL:     textOf(r.MessageUrl), UpdatedAt: r.UpdatedAt.UTC()}
		if r.State == "not_delivered" {
			st.Error = textOf(r.LastError)
		}
		if r.State == "withheld" {
			st.WithheldReason = textOf(r.WithheldReason)
		}
		if r.State == "pending" && r.Health == healthBroken {
			st.State = StateWaitingForBroken
		}
		out = append(out, st)
	}
	return out, nil
}

// entriesOf decodes the entries of each delivery and names the Teams of theirs: the Route's first, then the Teams' in
// the order they reached it.
func (s *Service) entriesOf(ctx context.Context, q queries, rows []dbgen.ListGroupDeliveriesRow) ([][]Entry, error) {
	decoded := make([][]routing.Reaching, len(rows))
	var ids []int64
	for i, r := range rows {
		if err := json.Unmarshal(r.Entries, &decoded[i]); err != nil {
			return nil, fmt.Errorf("read the entries of a delivery to %s: %w", r.DestinationPublicID, err)
		}
		for _, e := range decoded[i] {
			if e.Kind == routing.EntryTeam {
				ids = append(ids, e.TeamID)
			}
		}
	}
	teams := map[int64]TeamRef{}
	if len(ids) > 0 {
		slices.Sort(ids)
		refs, err := q.ListEntryTeams(ctx, dbgen.ListEntryTeamsParams{OrgID: s.orgID, Ids: slices.Compact(ids)})
		if err != nil {
			return nil, fmt.Errorf("read the teams of the deliveries: %w", err)
		}
		for _, t := range refs {
			teams[t.ID] = TeamRef{PublicID: t.PublicID, Name: t.Name, Slug: t.Slug, Deleted: t.Deleted}
		}
	}
	out := make([][]Entry, len(rows))
	for i, es := range decoded {
		out[i] = []Entry{}
		// The Route's entry first; the Teams' keep the order they reached the Destination in.
		slices.SortStableFunc(es, func(a, b routing.Reaching) int {
			return cmp.Compare(entryRank(a), entryRank(b))
		})
		for _, e := range es {
			entry := Entry{Kind: e.Kind, Condition: string(e.Condition)}
			if t, ok := teams[e.TeamID]; ok && e.Kind == routing.EntryTeam {
				entry.Team = &t
			}
			out[i] = append(out[i], entry)
		}
	}
	return out, nil
}

// entryRank orders the Route's entry before the Teams'.
func entryRank(e routing.Reaching) int {
	if e.Kind == routing.EntryRoute {
		return 0
	}
	return 1
}

// queueSeries are the Destinations whose muster_delivery_queue series this replica exports.
var (
	queueMu     sync.Mutex
	queueSeries = map[string]bool{}
)

// ExportQueue sets muster_delivery_queue to the pending deliveries and the due Thread replies of each Destination of
// the Organization that is not deleted, as a Leader task; the series of a Destination that is gone is removed.
// Counting twice sets the same values.
func (s *Service) ExportQueue(ctx context.Context) error {
	rows, err := s.store.q().CountDeliveryQueues(ctx, dbgen.CountDeliveryQueuesParams{OrgID: s.orgID,
		Now: s.clock.Now().UTC()})
	if err != nil {
		return fmt.Errorf("count the delivery queues: %w", err)
	}
	queueMu.Lock()
	defer queueMu.Unlock()
	seen := make(map[string]bool, len(rows))
	for _, r := range rows {
		seen[r.PublicID] = true
		queueSeries[r.PublicID] = true
		metrics.DeliveryQueue.With(r.PublicID).Set(float64(r.Queued))
	}
	for id := range queueSeries {
		if !seen[id] {
			metrics.DeliveryQueue.Delete(id)
			delete(queueSeries, id)
		}
	}
	return nil
}

// brokenSeries are the Destinations whose muster_destination_broken series this replica exports.
var (
	brokenMu     sync.Mutex
	brokenSeries = map[string]bool{}
)

// ExportBroken sets muster_destination_broken to 1 for each Broken Destination of the Organization that is not deleted
// and 0 for the healthy ones, as a Leader task; the series of a Destination that is gone is removed. Running it twice
// sets the same values.
func (s *Service) ExportBroken(ctx context.Context) error {
	rows, err := s.store.q().ListDestinationHealth(ctx, s.orgID)
	if err != nil {
		return fmt.Errorf("read the health of the destinations: %w", err)
	}
	brokenMu.Lock()
	defer brokenMu.Unlock()
	seen := make(map[string]bool, len(rows))
	for _, r := range rows {
		seen[r.PublicID] = true
		brokenSeries[r.PublicID] = true
		v := 0.0
		if r.Health == healthBroken {
			v = 1
		}
		metrics.DestinationBroken.With(r.PublicID).Set(v)
	}
	for id := range brokenSeries {
		if !seen[id] {
			metrics.DestinationBroken.Delete(id)
			delete(brokenSeries, id)
		}
	}
	return nil
}

// PruneReplies deletes, in batches of at most RetentionBatch, the Thread replies of the Organization that are sent,
// dropped or not delivered and were created retention.alert_details before now (schema.md §6), until a batch comes
// back short, and returns how many it deleted. Running it twice deletes nothing more.
func (s *Service) PruneReplies(ctx context.Context, now time.Time) (int64, error) {
	q := s.store.q()
	days, err := q.GetRetentionDetailsDays(ctx, s.orgID)
	if err != nil {
		return 0, fmt.Errorf("read retention.alert_details: %w", err)
	}
	cutoff := now.UTC().Add(-time.Duration(days) * 24 * time.Hour)
	var total int64
	for {
		n, err := q.DeleteExpiredReplies(ctx, dbgen.DeleteExpiredRepliesParams{OrgID: s.orgID, Cutoff: cutoff,
			BatchSize: RetentionBatch})
		total += n
		if err != nil {
			return total, fmt.Errorf("delete the expired thread replies: %w", err)
		}
		if n < RetentionBatch {
			return total, nil
		}
	}
}

// PruneDeliveries deletes, in batches of at most RetentionBatch, the deliveries of the Alert Groups of the
// Organization resolved retention.alert_details before now, with their Thread replies (C-09.FR-16, schema.md §6),
// until a batch comes back short, and returns how many it deleted. A delivery that is pending, under a lease that has
// not run out on the real clock, or has a Thread reply still to send stays. Running it twice deletes nothing more.
func (s *Service) PruneDeliveries(ctx context.Context, now time.Time) (int64, error) {
	q := s.store.q()
	days, err := q.GetRetentionDetailsDays(ctx, s.orgID)
	if err != nil {
		return 0, fmt.Errorf("read retention.alert_details: %w", err)
	}
	cutoff := now.UTC().Add(-time.Duration(days) * 24 * time.Hour)
	var total int64
	for {
		n, err := q.DeleteExpiredDeliveries(ctx, dbgen.DeleteExpiredDeliveriesParams{OrgID: s.orgID, Cutoff: cutoff,
			RealNow: s.real.Now().UTC(), BatchSize: RetentionBatch})
		total += n
		if err != nil {
			return total, fmt.Errorf("delete the expired deliveries: %w", err)
		}
		if n < RetentionBatch {
			return total, nil
		}
	}
}

func timeOf(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	u := t.Time.UTC()
	return &u
}

func textOf(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

func int8Of(v pgtype.Int8) *int64 {
	if !v.Valid {
		return nil
	}
	return &v.Int64
}

func nullInt(v *int64) pgtype.Int8 {
	if v == nil {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: *v, Valid: true}
}

func nonEmpty(s string) pgtype.Text {
	if s == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: s, Valid: true}
}

// DirectMessenger sends a Page in a person's chat without a Destination. A messenger
// adapter implements it only once it supports Pages by direct message.
type DirectMessenger interface {
	SendDirect(context.Context, Call, DirectContent) DirectOutcome
	EditDirect(context.Context, Call, DirectContent) DirectOutcome
}

// DirectContent lasts for one attempt. Account is personal data and must never reach a log or error.
type DirectContent struct {
	linkID, linkVersion, botVersion int64
	offer                           func() (messages.Message, *bridgegen.Info)
	onHold                          func(context.Context, Outcome)
	publicID, groupPublicID         string
	ConnectionID, ConnectionVersion int64
	BridgeInbound                   bool
	plain                           bool
	Messenger                       string
	ConnectionPublicID, Account     string
	// ChatID and MessageID identify the sent message for its one edit.
	ChatID, MessageID string
	Message           messages.Message
	// Check is supplied by the delivery worker. A non-nil result
	// prevents HTTP and goes back to the worker unchanged.
	Check func(context.Context) *DirectOutcome
}

// BeforeRequest checks the lease, Account link and holds after a
// Connection lookup and before each subsequent messenger request.
func (m DirectContent) BeforeRequest(ctx context.Context) *DirectOutcome {
	if m.Check == nil {
		return nil
	}
	return m.Check(ctx)
}

// RecheckBridge returns the stored info the worker used under the lease
// after a potentially slow refresh. The adapter uses its limits for the
// entire request. No database lock crosses the HTTP request.
func (m *DirectContent) RecheckBridge(ctx context.Context) (*bridgegen.Info, *DirectOutcome) {
	if stop := m.BeforeRequest(ctx); stop != nil || m.offer == nil {
		return nil, stop
	}
	msg, info := m.offer()
	m.Message = msg
	return info, nil
}

// HoldBridge shares a Page's dated Retry-After before the Request log
// write. Settlement repeats the same absolute deadline under the lease.
func (m DirectContent) HoldBridge(ctx context.Context, out Outcome) {
	if m.onHold != nil && out.Kind == OutcomeRetryAfter {
		m.onHold(ctx, out)
	}
}

// DirectOutcome carries the messenger ids after acceptance, or the Page reason for a refusal.
type DirectOutcome struct {
	Outcome
	ChatID, Reason string
	abandoned      bool // The final lease check failed. Leave the row to its current or next owner.
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/accountlinks"
	bridgegen "github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/notificationrules"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/publicid"
)

// DirectPageSettler locks the Alert Group before the worker locks its message.
// Settlement shares the transaction that records the result of the attempt.
type DirectPageSettler interface {
	LockDirectGroup(context.Context, groups.DBTX, int64) (*groups.Group, error)
	SettleDirectMessage(context.Context, groups.DBTX, *groups.Group, groups.DirectOutcome) (func(context.Context), error)
}

type directQueries interface {
	LockDueDirectEdits(context.Context, dbgen.LockDueDirectEditsParams) ([]dbgen.LockDueDirectEditsRow, error)
	LeaseDirectEdits(context.Context, dbgen.LeaseDirectEditsParams) (int64, error)
	CaptureDirectEdits(context.Context, dbgen.CaptureDirectEditsParams) (int64, error)
	RenewDirectEdit(context.Context, dbgen.RenewDirectEditParams) (int64, error)
	RecordDirectEdit(context.Context, dbgen.RecordDirectEditParams) (int64, error)
	GetDirectBinding(context.Context, dbgen.GetDirectBindingParams) (dbgen.GetDirectBindingRow, error)
	CountDueDirectMessages(context.Context, dbgen.CountDueDirectMessagesParams) (int64, error)
	ClaimDueDirectMessages(context.Context, dbgen.ClaimDueDirectMessagesParams) ([]dbgen.ClaimDueDirectMessagesRow, error)
	GetDirectAttempt(context.Context, dbgen.GetDirectAttemptParams) (dbgen.GetDirectAttemptRow, error)
	LockDirectRecipient(context.Context, dbgen.LockDirectRecipientParams) (int64, error)
	LockDirectSender(context.Context, dbgen.LockDirectSenderParams) (int64, error)
	LockDirectMessage(context.Context, dbgen.LockDirectMessageParams) (pgtype.Timestamptz, error)
	RecordDirectAttempt(context.Context, dbgen.RecordDirectAttemptParams) (int64, error)
	SpaceDirectMessages(context.Context, dbgen.SpaceDirectMessagesParams) error
	StartDirectSend(context.Context, dbgen.StartDirectSendParams) (int64, error)
	TelegramDeadlines(context.Context, dbgen.TelegramDeadlinesParams) (dbgen.TelegramDeadlinesRow, error)
	HoldTelegramChat(context.Context, dbgen.HoldTelegramChatParams) (time.Time, error)
	SavepointDirectBucket(context.Context) error
	RollbackDirectBucket(context.Context) error
	LockTelegramBucket(context.Context, dbgen.LockTelegramBucketParams) (time.Time, error)
	PruneTelegramChatHolds(context.Context, dbgen.PruneTelegramChatHoldsParams) (int64, error)
	TelegramChatHold(context.Context, dbgen.TelegramChatHoldParams) (time.Time, error)
	TelegramSendHold(context.Context, dbgen.TelegramSendHoldParams) (dbgen.TelegramSendHoldRow, error)
}

// DirectMessage is the identity of a Page to queue. Its content is rendered only when sent.
type DirectMessage struct {
	Page, Group, User, Link, Connection, Run, RuleRun int64
	GroupPublicID, ConnectionPublicID                 string
	Critical                                          bool
}

// QueueDirect inserts a distinct row for every Page in the dispatcher's transaction.
// The returned log event belongs to the commit, not the attempt.
func (s *Service) QueueDirect(ctx context.Context, tx groups.DBTX, m DirectMessage) (func(context.Context), error) {
	id := publicid.New(publicid.DirectMessage)
	err := dbgen.New(tx).InsertDirectMessage(ctx, dbgen.InsertDirectMessageParams{
		OrgID: s.orgID, PublicID: id, PageID: m.Page, AlertGroupID: m.Group, UserID: m.User, LinkID: m.Link,
		ConnectionID: m.Connection, RunID: m.Run, RuleRunID: m.RuleRun, Critical: m.Critical, At: s.clock.Now().UTC(),
	})
	if err != nil {
		return nil, fmt.Errorf("insert direct message for page %d: %w", m.Page, err)
	}
	if err := dbgen.New(tx).NotifyDelivery(ctx, Channel); err != nil {
		return nil, fmt.Errorf("wake delivery for the direct message: %w", err)
	}
	return func(ctx context.Context) {
		s.logDirect(ctx, logging.DirectMessageQueued, m.GroupPublicID, m.ConnectionPublicID, id)
	}, nil
}

// DropForGroup is called after the chains and rules of the locked Alert Group have been stopped.
// A leased row belongs to the attempt. A rule which finished before this stop may still have an unsent Page.
func (s *Service) DropForGroup(ctx context.Context, tx groups.DBTX, g *groups.Group, at time.Time) (
	[]int64, func(context.Context), error) {
	rows, err := dbgen.New(tx).DropDirectMessages(ctx, dbgen.DropDirectMessagesParams{
		OrgID: s.orgID, AlertGroupID: g.ID, At: at})
	if err != nil {
		return nil, nil, fmt.Errorf("drop direct messages of alert group #%d: %w", g.Number, err)
	}
	if len(rows) == 0 {
		return nil, nil, nil
	}
	pages := make([]int64, len(rows))
	for i, row := range rows {
		pages[i] = row.PageID
	}
	group := g.PublicID
	return pages, func(ctx context.Context) {
		for _, row := range rows {
			s.logDirect(ctx, logging.DirectMessageDropped, group, row.ConnectionPublicID, row.PublicID)
		}
	}, nil
}

func (s *Service) logDirect(ctx context.Context, event logging.Event, group, connection, id string) {
	if s.log != nil {
		s.log.Log(ctx, event, logging.F("public_id", id), logging.F("connection", connection), logging.F("group", group))
	}
}

// directClaim keeps the owner of this particular lease until settlement, even if
// the same replica claims this message again. Its key is the person on the Connection.
type directClaim struct {
	dbgen.ClaimDueDirectMessagesRow
	owner string
	edit  bool
	// A single resend reuses the text and token of the rejected call.
	plain *DirectContent
}

func directConflict(err error) bool {
	var conflict *pgconn.PgError
	return errors.As(err, &conflict) && conflict.Code == "23505" && conflict.ConstraintName == "direct_messages_lease_key"
}

func directClaimed(r dbgen.ClaimDueDirectMessagesRow, owner string, edit bool) claimedRow {
	return claimedRow{id: r.ID, key: attemptKey{id: r.ConnectionID, group: r.UserID}, direct: &directClaim{ClaimDueDirectMessagesRow: r, owner: owner, edit: edit}}
}

func (w *Worker) claimDirect(until, at time.Time, left int64) claimFunc {
	return func(ctx context.Context, org int64) ([]claimedRow, error) {
		_, skip := refusedUrgent(ctx, at, true, directSend)
		owner := w.Lease.Owner + "/" + rand.Text()
		rows, err := db.Claim(ctx, w.Store.begin, w.Lease, w.batch(), func(ctx context.Context, tx pgx.Tx, p db.ClaimParams) ([]dbgen.ClaimDueDirectMessagesRow, error) {
			return w.Store.queries(tx).ClaimDueDirectMessages(ctx, dbgen.ClaimDueDirectMessagesParams{OrgID: org, Owner: owner, Due: dueBy(p.Due, until),
				SkipConnections: skip, RealNow: p.Now, Until: p.LeaseUntil, BatchSize: min(left, int64(p.Limit))})
		})
		if err != nil {
			// A higher-ranked head inserted between two snapshots can race a claim of the older head.
			if directConflict(err) {
				return nil, nil
			}
			return nil, fmt.Errorf("claim direct messages: %w", err)
		}
		claimed := make([]claimedRow, len(rows))
		for i, r := range rows {
			claimed[i] = directClaimed(r, owner, false)
		}
		return claimed, nil
	}
}

func sendDirect(ctx context.Context, sender DirectMessenger, content DirectContent, edit bool) DirectOutcome {
	if edit {
		return sender.EditDirect(ctx, Call{Class: outbound.ClassDelivery, Loudness: groups.Quiet, Plain: content.plain}, content)
	}
	call := Call{Class: outbound.ClassDelivery, Loudness: groups.Loud, Plain: content.plain}
	if content.Messenger == TypeBridge {
		call.Key = "direct/" + content.publicID
	}
	return sender.SendDirect(ctx, call, content)
}

// Another replica can put the Connection on hold after preparation,
// including while Slack is rejecting the first request's markup.
func (w *Worker) callDirect(ctx context.Context, org int64, c directClaim, content *DirectContent) (DirectOutcome, error) {
	sender, ok := w.Adapters[content.Messenger].(DirectMessenger)
	if !ok {
		return DirectOutcome{Outcome: Outcome{Kind: OutcomeTransient, NotSent: content.Messenger == TypeBridge}}, nil
	}
	if content.Messenger != TypeTelegram {
		hold, err := w.connectionHold(ctx, w.Store.q(), org, c.ConnectionID)
		if err != nil || hold.NotSent {
			return DirectOutcome{Outcome: hold}, err
		}
	}
	request := *content
	var info *bridgegen.Info
	request.Check = func(ctx context.Context) *DirectOutcome {
		var stop *DirectOutcome
		info, stop = w.recheckDirect(ctx, org, c, content)
		return stop
	}
	if content.Messenger == TypeBridge {
		// Check renders the offer from the same snapshot as the limits.
		// Keep it for settlement as well as the adapter's copy.
		request.offer = func() (messages.Message, *bridgegen.Info) {
			return content.Message, info
		}
		request.onHold = func(ctx context.Context, out Outcome) {
			out.Scope = ScopeConnection
			if gate := gateOf(ctx); gate != nil {
				gate.hold(limiterKey{connection: true, id: c.ConnectionID}, out, out.heldUntil)
			}
			record, cancel := context.WithTimeout(context.WithoutCancel(ctx), outbound.CallTimeout)
			defer cancel()
			err := w.Store.q().HoldBucket(record, dbgen.HoldBucketParams{OrgID: org, SubjectKind: string(ScopeConnection), SubjectID: c.ConnectionID, Until: out.heldUntil})
			w.directFailed(ctx, err)
		}
	}
	return sendDirect(ctx, sender, request, c.edit), nil
}

// startDirect takes its token in rank order at its turn on the Connection, so
// there is no wait on the line between rechecking the run and making the call.
func (w *Worker) startDirect(ctx context.Context, org int64, c directClaim) func(context.Context) {
	gate := gateOf(ctx)
	turn := gate.reserveLine(limiterKey{connection: true, id: c.ConnectionID})
	leave, err := gate.waitTurn(ctx, turn)
	if err != nil {
		w.deliveryFailed(ctx, err)
		return nil
	}
	content, err := w.directAttempt(ctx, org, c, nil)
	if err != nil || content == nil {
		leave()
		w.directFailed(ctx, err)
		return nil
	}
	return func(ctx context.Context) {
		defer leave()
		ctx = outbound.WithLinks(ctx, outbound.Links{AlertGroup: c.AlertGroupID})

		out, err := w.callDirect(ctx, org, c, content)
		if err != nil {
			w.directFailed(ctx, err)
			return
		}
		if content.Messenger == TypeSlack && out.Kind == OutcomeMarkupRejected {
			w.Log.Log(ctx, logging.DirectMessageAttemptFailed, logging.F("public_id", content.publicID),
				logging.F("connection", content.ConnectionPublicID), logging.F("group", content.groupPublicID),
				logging.F("error_class", string(OutcomeMarkupRejected)))
			// Recheck the lease, stop, Account link and hold without
			// charging a second token or settling the Page twice.
			c.plain = content
			retry, err := w.directAttempt(ctx, org, c, nil)
			if err != nil || retry == nil {
				w.directFailed(ctx, err)
				return
			}
			content = retry
			out, err = w.callDirect(ctx, org, c, content)
			if err != nil {
				w.directFailed(ctx, err)
				return
			}
			out.Outcome = plain(out.Outcome)
		}
		answer := directAnswer{DirectOutcome: out, messenger: content.Messenger, account: content.Account, sent: content,
			plain: content.Messenger == TypeSlack && (c.plain != nil || len(content.Message.Buttons) == 0)}
		if answer.abandoned {
			return
		}
		if content.Messenger == TypeBridge && answer.Kind == OutcomeOK && !answer.Replayed {
			answer.offered = content.Message.SnoozeSeconds
			answer.plain = len(content.Message.Buttons) == 0
		}
		if ctx.Err() != nil && answer.Kind == OutcomeTransient && answer.Status == 0 {
			// The worker interrupted the request without a response. Leave it
			// to lease recovery without spending the Page's retry budget.
			return
		}
		if answer.Kind == OutcomeRetryAfter && !answer.NotSent {
			if answer.limitedAt.IsZero() {
				answer.DateRetryAfter(w.Lease.Clocks.Real.Now(), w.Lease.Clocks.Business.Now())
			}
			// Keep the receipt for later turns even if settlement fails.
			// Telegram may hold only a chat.
			if answer.messenger != TypeTelegram {
				answer.Scope = ScopeConnection
				gate.hold(limiterKey{connection: true, id: c.ConnectionID}, answer.Outcome, answer.heldUntil)
			}
		}
		// The messenger answered. Give only settlement time to finish on shutdown,
		// under the original owner and lease, so an accepted Page is not sent twice.
		record, cancel := context.WithTimeout(context.WithoutCancel(ctx), outbound.CallTimeout)
		defer cancel()
		_, err = w.directAttempt(record, org, c, &answer)
		w.directFailed(record, err)
	}
}

func (w *Worker) directFailed(ctx context.Context, err error) {
	// Even an unexpected database error can contain personal data from a row.
	if err != nil && ctx.Err() == nil {
		w.deliveryFailed(ctx, errors.New("could not process a direct message"))
	}
}

type directAnswer struct {
	DirectOutcome
	sent               *DirectContent
	messenger, account string
	plain              bool
	offered            []int64
}

const personSpacing = time.Second // direct_message.person_spacing

// A response belongs to the account and bot at the send, before HTTP. Missing
// or changed recipients still get a Page outcome, never an Account link update.
func (a *directAnswer) lockRecipient(ctx context.Context, q queries, org int64, c directClaim) (bool, error) {
	if a == nil || c.edit || a.sent.linkID == 0 || a.Kind != OutcomeOK && a.Kind != OutcomeFatal {
		return false, nil
	}
	version, err := q.LockDirectRecipient(ctx, dbgen.LockDirectRecipientParams{
		OrgID: org, ID: a.sent.linkID, UserID: c.UserID, ConnectionID: c.ConnectionID, ExternalID: a.account,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock the direct message recipient: %w", err)
	}
	if version != a.sent.linkVersion || a.sent.ConnectionID != c.ConnectionID {
		return false, nil
	}
	return lockDirectSender(ctx, q, org, c.ConnectionID, a.sent.botVersion)
}

func lockDirectSender(ctx context.Context, q directQueries, org, connection, version int64) (bool, error) {
	_, err := q.LockDirectSender(ctx, dbgen.LockDirectSenderParams{
		OrgID: org, ID: connection, BotVersion: version,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock the direct message sender: %w", err)
	}
	return true, nil
}

// Lock the Alert Group, then the recipient when an answer may update the
// Account link, then the message. Check expiry after the last lock wait.
func (w *Worker) lockDirect(ctx context.Context, tx dbgen.DBTX, q queries, org int64, c directClaim, answer *directAnswer) (*groups.Group, time.Time, bool, error) {
	g, err := w.DirectPages.LockDirectGroup(ctx, tx, c.AlertGroupID)
	if err != nil {
		return nil, time.Time{}, false, err
	}
	if g == nil {
		return nil, time.Time{}, false, errDirectExpired
	}
	current, err := answer.lockRecipient(ctx, q, org, c)
	if err != nil {
		return nil, time.Time{}, false, err
	}
	lease, err := q.LockDirectMessage(ctx, dbgen.LockDirectMessageParams{OrgID: org, ID: c.ID, Owner: c.owner})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, time.Time{}, false, errDirectExpired
	}
	if err != nil {
		return nil, time.Time{}, false, fmt.Errorf("lock the direct message: %w", err)
	}
	if !db.Held(lease.Time, w.Lease.Clocks.Real.Now()) {
		return nil, time.Time{}, false, errDirectExpired
	}
	return g, lease.Time, current, nil
}

// A lookup or earlier request can outlive the lease or permission to Page. Serialize
// with hold writers first. The last read then sees changes committed during
// any lock wait, with the group, message and both holds stable. Renew only
// the original owner's live lease and release every lock before HTTP.
func (w *Worker) recheckDirect(ctx context.Context, org int64, c directClaim, content *DirectContent) (*bridgegen.Info, *DirectOutcome) {
	var info *bridgegen.Info
	var stopped *DirectOutcome
	var until time.Time
	err := w.Store.inTxWith(ctx, func(tx dbgen.DBTX, q queries) error {
		g, lease, _, err := w.lockDirect(ctx, tx, q, org, c, nil)
		if err != nil {
			return err
		}
		if _, err := q.LockTelegramBucket(ctx, dbgen.LockTelegramBucketParams{OrgID: org, ConnectionID: c.ConnectionID}); err != nil {
			return err
		}
		var telegram dbgen.TelegramSendHoldRow
		var connection time.Time
		if content.Messenger == TypeTelegram {
			telegram, err = q.TelegramSendHold(ctx, dbgen.TelegramSendHoldParams{OrgID: org, ConnectionID: c.ConnectionID, ChatID: content.Account})
		} else {
			connection, err = q.NativeConnectionHold(ctx, dbgen.NativeConnectionHoldParams{OrgID: org, ConnectionID: c.ConnectionID})
		}
		if err != nil {
			return err
		}
		if !db.Held(lease, w.Lease.Clocks.Real.Now()) {
			return errDirectExpired
		}
		// Renew before the final read so a change during the write is visible.
		switch {
		case c.edit:
			until, err = w.renewDirectEdit(ctx, q, org, c.ID, c.owner)
		case content.Messenger == TypeBridge:
			// The first Bridge offer must wait for the hold and refreshed info.
			until = lease
		default:
			until, err = w.startDirectSend(ctx, q, dbgen.StartDirectSendParams{OrgID: org, ID: c.ID, Owner: c.owner})
		}
		if err != nil {
			return err
		}
		row, _, err := w.readDirect(ctx, q, org, g, c, false)
		if err != nil {
			return err
		}
		info, stopped = checkDirectCall(g, row, content, c.edit)
		if stopped != nil {
			return nil
		}
		now := w.Lease.Clocks.Business.Now()
		var hold Outcome
		if content.Messenger == TypeTelegram {
			hold = telegramWait(telegram, now, Outcome{})
		} else {
			hold = connectionWait(connection, now)
		}
		if hold.NotSent {
			stopped = &DirectOutcome{Outcome: hold}
			return nil
		}
		if !c.edit && info != nil {
			// A retry can offer fewer buttons. An earlier request may have
			// succeeded without them, so never add any to a plain offer.
			limit := 0
			if buttons := info.Capabilities.Buttons; buttons != nil && (!row.ButtonsFrozen || len(row.SnoozeDurationsSeconds) != 0) {
				limit = buttons.MaxPerMessage
			}
			content.Message, err = messages.BridgeDirectMessage(w.directInput(g, row), w.DirectKeys, limit)
			if err != nil {
				return err
			}
			until, err = w.startDirectSend(ctx, q, dbgen.StartDirectSendParams{
				OrgID: org, ID: c.ID, Owner: c.owner, ButtonSeconds: content.Message.SnoozeSeconds,
				BotVersion:  pgtype.Int8{Int64: row.CurrentBotVersion, Valid: true},
				LinkVersion: row.LinkVersion, RefusalVersion: row.RefusalVersion,
			})
		}
		return err
	})
	if err != nil || ctx.Err() != nil || !db.Held(until, w.Lease.Clocks.Real.Now()) {
		if !errors.Is(err, errDirectExpired) {
			w.directFailed(ctx, err)
		}
		return nil, &DirectOutcome{Outcome: Outcome{NotSent: true}, abandoned: true}
	}
	return info, stopped
}

// An edit belongs to an already delivered Page. The change that stopped
// the run is precisely what made the edit due.
func checkDirectCall(g *groups.Group, row dbgen.GetDirectAttemptRow, content *DirectContent, edit bool) (*bridgegen.Info, *DirectOutcome) {
	stop := &DirectOutcome{Outcome: Outcome{NotSent: true}}
	if edit && content.Messenger != TypeBridge {
		switch {
		case row.Unlinked:
			return nil, stop
		case !directChatMatches(row) || !content.sameTarget(row):
			stop.Reason = groups.PageNoAccountLink
		case row.Deleted:
			stop.Reason = groups.PageConnectionDeleted
		case !content.sameRevision(row):
			stop.Kind = OutcomeTransient
		default:
			return nil, nil
		}
		return nil, stop
	}
	reason, info := directRefusal(row, edit)
	switch {
	case !edit && directStopped(g, row):
		return nil, stop
	case reason != "":
		stop.Reason = reason
	case content.Messenger == TypeBridge && (info == nil || !content.sameTarget(row)):
		stop.Reason = groups.PageNoAccountLink
	case !content.sameTarget(row):
		stop.Reason = groups.PageAccountLinkDeleted
	case !content.sameRevision(row) || content.Messenger == TypeBridge &&
		(row.ConnectionVersion != content.ConnectionVersion || row.BridgeInbound != content.BridgeInbound):
		// The new version can still qualify, but requires a fresh client.
		stop.Kind = OutcomeTransient
	default:
		return info, nil
	}
	return nil, stop
}

// A relink or bot replacement can restore the same visible account.
func (m *DirectContent) sameRevision(row dbgen.GetDirectAttemptRow) bool {
	return m.linkVersion == row.LinkVersion && m.botVersion == row.CurrentBotVersion
}

// The Slack plain retry must stay on the same Account link and message too.
func (m *DirectContent) sameTarget(row dbgen.GetDirectAttemptRow) bool {
	return m.ConnectionID == row.ConnectionID && m.linkID == row.AccountLinkID.Int64 && m.Account == row.Account &&
		m.ChatID == row.ChatID.String && m.MessageID == row.MessageID.String
}

// directAttempt prepares or settles a Page or its edit.
func (w *Worker) directAttempt(ctx context.Context, org int64, c directClaim, answer *directAnswer) (*DirectContent, error) {
	var content *DirectContent
	var after func(context.Context)
	var wideUntil time.Time
	err := w.Store.inTxWith(ctx, func(tx dbgen.DBTX, q queries) error {
		g, _, current, err := w.lockDirect(ctx, tx, q, org, c, answer)
		if err != nil {
			return err
		}
		if answer != nil && answer.Kind == OutcomeRetryAfter {
			switch {
			case answer.messenger == TypeTelegram && answer.NotSent:
				// Only the Connection's own hold applies to other chats.
				// Waiting for an existing hold creates no new receipt.
				wideUntil = answer.connectionUntil
			case answer.messenger == TypeTelegram:
				deadlines, err := holdTelegram(ctx, q, org, c.ConnectionID, answer.account, answer.limitedAt, answer.heldUntil)
				if err != nil {
					return err
				}
				wideUntil = deadlines.ConnectionUntil
				answer.heldUntil = deadlines.ChatUntil
			case answer.NotSent:
				// A persisted hold already has its absolute deadline.
				wideUntil = answer.heldUntil
			default:
				wideUntil = answer.heldUntil
				if err := q.HoldBucket(ctx, dbgen.HoldBucketParams{OrgID: org, SubjectKind: string(ScopeConnection), SubjectID: c.ConnectionID, Until: wideUntil}); err != nil {
					return fmt.Errorf("hold the Connection limiter: %w", err)
				}
				// Another replica can record a longer hold while the
				// Request log is writing. HoldBucket preserves it.
				hold, err := w.connectionHold(ctx, q, org, c.ConnectionID)
				if err != nil {
					return err
				}
				if hold.heldUntil.After(wideUntil) {
					wideUntil, answer.heldUntil = hold.heldUntil, hold.heldUntil
				}
			}
		}
		// A 429 can wait on the Connection bucket. Read the Account link
		// after that wait, even though the hold belongs to the original chat.
		row, now, err := w.readDirect(ctx, q, org, g, c, answer == nil)
		if err != nil {
			return fmt.Errorf("read the direct message: %w", err)
		}
		if c.edit {
			content, after, err = w.directEdit(ctx, q, org, c, g, row, now, answer)
			return err
		}
		record := dbgen.RecordDirectAttemptParams{OrgID: org, ID: c.ID, Owner: c.owner, At: now, Due: now}
		if answer == nil {
			content, err = w.prepareDirect(ctx, q, g, row, &record, c.plain)
			if err != nil || content != nil {
				return err
			}
			if record.State != "waiting" {
				// A refusal can re-render a Root message. Release the bucket
				// before touching its delivery, keeping both earlier locks.
				if err := q.RollbackDirectBucket(ctx); err != nil {
					return fmt.Errorf("release the direct message limiter: %w", err)
				}
			}
		} else {
			record.Plain = answer.plain
			record.LinkVersion, record.BotVersion = answer.sent.linkVersion, answer.sent.botVersion
			if answer.messenger == TypeBridge && answer.Replayed && answer.Kind == OutcomeOK {
				// A replay confirms the first offer. Preserve the original link for
				// a later press, but never clear a refusal made since that offer.
				record.Plain = len(row.SnoozeDurationsSeconds) == 0
				record.LinkVersion = row.OriginalLinkVersion
				current = current && record.LinkVersion != 0 && record.LinkVersion == answer.sent.linkVersion &&
					row.OriginalRefusalVersion.Valid && row.OriginalRefusalVersion.Int64 == row.RefusalVersion
			} else {
				record.OfferedSeconds = answer.offered
			}
			w.directResult(g, row, answer.DirectOutcome, &record)
		}
		record.RealNow = w.Lease.Clocks.Real.Now().UTC()
		n, err := q.RecordDirectAttempt(ctx, record)
		if err != nil {
			return fmt.Errorf("record the direct message: %w", err)
		}
		if n == 0 {
			return errDirectExpired
		}
		if record.State == "sent" {
			// The dispatcher woke replicas while this send was still in
			// flight. Only this commit makes its provisional edit claimable.
			if row.EditStatus.Valid && !row.Unlinked {
				if err := q.NotifyDelivery(ctx, Channel); err != nil {
					return fmt.Errorf("wake delivery for the direct message edit: %w", err)
				}
			}
			if err := q.SpaceDirectMessages(ctx, dbgen.SpaceDirectMessagesParams{OrgID: org, ConnectionID: row.ConnectionID, UserID: row.UserID, Until: now.Add(personSpacing)}); err != nil {
				return fmt.Errorf("space the next direct messages: %w", err)
			}
		}
		// An ordinary Connection save can commit while we wait for the message.
		// The recipient lock excludes a mark by a later sender until commit.
		current = current && !row.Deleted && row.CurrentBotVersion == answer.sent.botVersion &&
			row.UserID == c.UserID && row.ConnectionID == c.ConnectionID &&
			row.AccountLinkID.Int64 == answer.sent.linkID && row.LinkVersion == answer.sent.linkVersion &&
			row.Account == answer.account && originalDirectBot(row)
		after, err = w.endDirect(ctx, tx, g, row, record, current)
		return err
	})
	if errors.Is(err, errDirectExpired) {
		return nil, nil
	}
	if err == nil && !wideUntil.IsZero() {
		// A Root message already prepared on this replica may own a token.
		// Its turn comes after this commit and must observe the hold too.
		gateOf(ctx).hold(limiterKey{connection: true, id: c.ConnectionID}, answer.Outcome, wideUntil)
	}
	if err == nil && after != nil {
		after(ctx)
	}
	return content, err
}

// Roll back any token or hold if the lease expired while waiting for a database lock.
var errDirectExpired = errors.New("the direct message lease expired")

func directStopped(g *groups.Group, row dbgen.GetDirectAttemptRow) bool {
	return !g.Escalates() || g.ChainGeneration != row.Generation || row.Stopped
}

// A Bridge chat, message and idempotency key belong to the bot that first
// tried to send the Page. A native sender records the bot on delivery.
func originalDirectBot(row dbgen.GetDirectAttemptRow) bool {
	if row.Messenger != TypeBridge {
		return true
	}
	if !row.OriginalBotVersion.Valid {
		return !row.ButtonsFrozen && !row.ChatID.Valid
	}
	return row.OriginalBotVersion.Int64 == row.CurrentBotVersion
}

// The Organization switch and the User's Role govern new Pages. An edit
// still needs the original account and bot and current Bridge Page support.
func directRefusal(row dbgen.GetDirectAttemptRow, edit bool) (string, *bridgegen.Info) {
	switch {
	case !edit && !row.Enabled:
		return groups.PageDirectMessagesDisabled, nil
	case row.Deleted:
		return groups.PageConnectionDeleted, nil
	case row.Account == "":
		return groups.PageAccountLinkDeleted, nil
	case (!edit && !row.Eligible) || !originalDirectBot(row):
		return groups.PageNoAccountLink, nil
	case row.Messenger == TypeBridge:
		info := notificationrules.BridgePageInfo(row.BridgeInfo, row.BridgeInbound)
		if info == nil {
			return groups.PageNoAccountLink, nil
		}
		return "", info
	default:
		return "", nil
	}
}

// readDirect takes the Connection bucket after the Alert Group and message at
// preparation. Only a fresh statement after this wait sees a demotion, a stop
// or a change of settings committed during the wait under READ COMMITTED.
func (w *Worker) readDirect(ctx context.Context, q queries, org int64, g *groups.Group, c directClaim, prepare bool) (dbgen.GetDirectAttemptRow, time.Time, error) {
	read := func() (dbgen.GetDirectAttemptRow, time.Time, error) {
		now := w.Lease.Clocks.Business.Now().UTC()
		row, err := q.GetDirectAttempt(ctx, dbgen.GetDirectAttemptParams{OrgID: org, ID: c.ID, RouteID: g.RouteID, Due: now})
		return row, now, err
	}
	if !prepare {
		return read()
	}
	if err := q.SavepointDirectBucket(ctx); err != nil {
		return dbgen.GetDirectAttemptRow{}, time.Time{}, fmt.Errorf("save the direct message locks: %w", err)
	}
	bucket := dbgen.LockTelegramBucketParams{OrgID: org, ConnectionID: c.ConnectionID}
	_, err := q.LockTelegramBucket(ctx, bucket)
	if errors.Is(err, pgx.ErrNoRows) {
		// On first use, avoid creating a limiter for an already refused Page.
		// A concurrent insert may make EnsureBuckets wait, so read again below.
		row, now, readErr := read()
		reason, _ := directRefusal(row, c.edit)
		if readErr != nil || (!c.edit && (directStopped(g, row) || reason != "")) || (c.edit && (!directChatMatches(row) || row.Deleted)) {
			return row, now, readErr
		}
		if err := ensureBuckets(ctx, q, org, subject{connection: &c.ConnectionID}, now); err != nil {
			return row, now, err
		}
		_, err = q.LockTelegramBucket(ctx, bucket)
	}
	if err != nil {
		return dbgen.GetDirectAttemptRow{}, time.Time{}, fmt.Errorf("lock the Connection limiter: %w", err)
	}
	return read()
}

// A Root message or Thread reply releases the line before its record
// commits. If its answer already holds the Connection, skip taking a token
// but still respect any later deadline committed by another replica.
func (w *Worker) directGate(ctx context.Context, q queries, org int64, row dbgen.GetDirectAttemptRow, now time.Time) (time.Time, error) {
	if row.Messenger == TypeTelegram {
		return time.Time{}, nil
	}
	until := gateOf(ctx).connectionUntil(row.ConnectionID)
	if !until.After(now) {
		return time.Time{}, nil
	}
	hold, err := w.connectionHold(ctx, q, org, row.ConnectionID)
	if err != nil {
		return time.Time{}, err
	}
	if hold.heldUntil.After(until) {
		until = hold.heldUntil
	}
	return until.Add(TokenMargin), nil
}

func (w *Worker) prepareDirect(ctx context.Context, q queries, g *groups.Group, row dbgen.GetDirectAttemptRow, p *dbgen.RecordDirectAttemptParams, retry *DirectContent) (*DirectContent, error) {
	if directStopped(g, row) {
		p.State = "dropped"
		return nil, nil
	}
	if reason, _ := directRefusal(row, false); reason != "" {
		p.State, p.Reason = "not_delivered", nonEmpty(reason)
		return nil, nil
	}
	if retry != nil && !retry.sameTarget(row) {
		p.State, p.Reason = "not_delivered", nonEmpty(groups.PageAccountLinkDeleted)
		return nil, nil
	}
	if retry != nil && !retry.sameRevision(row) {
		p.State, p.Cancelled, p.Due = "waiting", true, p.At.Add(FailureBackoff)
		return nil, nil
	}
	// A critical Page may have arrived or become due since this claim.
	if !row.CriticalAt.IsZero() {
		p.State = "waiting"
		if row.CriticalAt.After(p.At) {
			p.Due = row.CriticalAt
		}
		return nil, nil
	}
	until, err := w.directGate(ctx, q, p.OrgID, row, p.At)
	if err != nil {
		return nil, err
	}
	if row.Messenger == TypeTelegram {
		until, err = q.TelegramChatHold(ctx, dbgen.TelegramChatHoldParams{OrgID: p.OrgID, ConnectionID: row.ConnectionID, ChatID: row.Account})
		if err != nil {
			return nil, fmt.Errorf("read the Telegram hold: %w", err)
		}
	}
	if spacing := row.LastSentAt.Add(personSpacing); spacing.After(until) {
		until = spacing
	}
	if until.After(p.At) {
		p.State, p.Due = "waiting", until
		return nil, nil
	}
	content := directContent(g, row, retry != nil)
	var m messages.Message
	if retry != nil {
		m = retry.Message
		m.Buttons, m.SnoozeSeconds = nil, nil
	} else {
		token, err := takeExistingTokens(ctx, q, p.OrgID, subject{connection: &row.ConnectionID}, p.At)
		if err != nil {
			return nil, err
		}
		if !token.ok {
			if memo, ok := ctx.Value(refusedKey{}).(*refused); ok {
				memo.note(limiterKey{connection: true, id: row.ConnectionID}, token.due, directSend)
			}
			p.State, p.Due = "waiting", token.due.Add(TokenMargin)
			if err := q.SpaceDirectMessages(ctx, dbgen.SpaceDirectMessagesParams{
				OrgID: p.OrgID, ConnectionID: row.ConnectionID, UserID: row.UserID, Until: p.Due,
			}); err != nil {
				return nil, fmt.Errorf("defer the next direct messages until the token: %w", err)
			}
			return nil, nil
		}
		if row.Messenger == TypeBridge {
			// The adapter refreshes info outside this transaction and calls
			// RecheckBridge to render and start the send under the lease.
			return content, nil
		}
		input := w.directInput(g, row)
		if row.Messenger == TypeSlack {
			// Slack's static_select offers at most 100 choices. Freeze only
			// the durations the person can actually choose, in Route order.
			input.SnoozeDurations = input.SnoozeDurations[:min(100, len(input.SnoozeDurations))]
		}
		m, err = messages.DirectMessage(input, w.DirectKeys)
		if err != nil {
			return nil, err
		}
		if row.Messenger == TypeSlack {
			m.SnoozeSeconds = input.SnoozeDurations
		}
	}
	// Record only the durations actually offered. An empty array also
	// freezes a keyboard with no Snooze buttons across a retry.
	durations := make([]int64, max(0, len(m.Buttons)-1))
	copy(durations, row.SnoozeDurationsSeconds)
	if _, err := w.startDirectSend(ctx, q, dbgen.StartDirectSendParams{OrgID: p.OrgID, ID: p.ID, Owner: p.Owner, ButtonSeconds: durations}); err != nil {
		return nil, err
	}
	content.Message = m
	return content, nil
}

func (w *Worker) startDirectSend(ctx context.Context, q queries, p dbgen.StartDirectSendParams) (time.Time, error) {
	p.RealNow = w.Lease.Clocks.Real.Now().UTC()
	p.Until = p.RealNow.Add(w.Lease.Duration)
	n, err := q.StartDirectSend(ctx, p)
	if err != nil {
		return time.Time{}, fmt.Errorf("start the direct message: %w", err)
	}
	if n == 0 {
		return time.Time{}, errDirectExpired
	}
	return p.Until, nil
}

// A stale preparation never issued the send or edit. A changed Connection
// alone is insufficient evidence, since a request may have lost its answer.
func unsentDirect(out Outcome) bool {
	return out.NotSent && !out.Unanswered && out.Status == 0
}

func (w *Worker) directResult(g *groups.Group, row dbgen.GetDirectAttemptRow, out DirectOutcome, p *dbgen.RecordDirectAttemptParams) {
	if !out.NotSent {
		p.Counted = out.Kind != OutcomeRetryAfter
		p.ErrorClass = nonEmpty(errorClass(out.Kind))
	}
	p.State = "not_delivered"
	switch {
	case out.Kind == OutcomeOK && out.ChatID != "" && out.MessageID != "":
		p.State, p.ChatID, p.MessageID = "sent", nonEmpty(out.ChatID), nonEmpty(out.MessageID)
	case directStopped(g, row):
		p.State = "dropped"
	case out.NotSent && out.Reason != "":
		p.Reason = nonEmpty(out.Reason)
	case unsentDirect(out.Outcome) && out.Kind == OutcomeTransient:
		if reason, _ := directRefusal(row, false); reason != "" {
			p.Reason = nonEmpty(reason)
			return
		}
		p.State, p.Cancelled, p.Due = "waiting", true, p.At.Add(FailureBackoff)
	case out.Kind == OutcomeRetryAfter:
		p.State, p.Due = "waiting", out.heldUntil
		if out.NotSent && row.Messenger != TypeTelegram {
			p.Due = p.Due.Add(TokenMargin)
		}
	case out.Kind == OutcomeTransient:
		attempts := int64(row.Attempts) + 1
		if exhausted(attempts, row.FirstFailedAt, p.At) {
			p.Reason = nonEmpty(groups.PageDirectBudgetUsed)
		} else {
			p.State, p.Due = "waiting", p.At.Add(w.backoff(attempts))
		}
	case out.Kind == OutcomeFatal:
		p.Reason = nonEmpty(cmp.Or(out.Reason, groups.PageDirectRefused))
	default:
		p.Reason = nonEmpty(groups.PageDirectUnknown)
	}
}

func (w *Worker) endDirect(ctx context.Context, tx dbgen.DBTX, g *groups.Group, row dbgen.GetDirectAttemptRow, p dbgen.RecordDirectAttemptParams, current bool) (func(context.Context), error) {
	var commit func(context.Context)
	marked := false
	fields := []logging.Field{logging.F("public_id", row.PublicID), logging.F("connection", row.ConnectionPublicID), logging.F("group", g.PublicID)}
	event := logging.DirectMessageDropped
	if p.State == "waiting" {
		if !p.ErrorClass.Valid {
			return nil, nil
		}
		event = logging.DirectMessageAttemptFailed
		fields = append(fields, logging.F("error_class", p.ErrorClass.String))
	} else {
		if p.State == "sent" {
			event = logging.DirectMessageSent
		}
		if p.Reason.Valid {
			event = logging.DirectMessageNotDelivered
			fields = append(fields, logging.F("reason", p.Reason.String))
		}
		var err error
		commit, err = w.DirectPages.SettleDirectMessage(ctx, tx, g, groups.DirectOutcome{Page: row.PageID, User: row.UserID, Delivered: p.State == "sent", Reason: p.Reason.String, Connection: groups.PageConnection{ID: row.ConnectionID, PublicID: row.ConnectionPublicID, Name: row.ConnectionName, Type: row.Messenger}})
		if err != nil {
			return nil, err
		}
		if current {
			switch p.Reason.String {
			case groups.PageBotBlocked, groups.PageAccountUnavailable, groups.PageDirectMessagesNotAccepted:
				err = accountlinks.MarkUnreachable(ctx, tx, p.OrgID, row.AccountLinkID.Int64, p.At, p.Reason.String)
				marked = true
			default:
				if p.State == "sent" {
					err = accountlinks.ClearUnreachable(ctx, tx, p.OrgID, row.AccountLinkID.Int64)
				}
			}
			if err != nil {
				return nil, err
			}
		}
	}
	return func(ctx context.Context) {
		if commit != nil {
			commit(ctx)
		}
		if marked {
			w.Log.Log(ctx, logging.AccountLinkUnreachable, logging.F("messenger", row.Messenger),
				logging.F("connection", row.ConnectionPublicID), logging.F("reason", p.Reason.String))
		}
		w.Log.Log(ctx, event, fields...)
	}, nil
}

// captureDirectEdits runs under the Alert Group lock. A follower has Muster as
// the actor of its transition, so take the people from the resulting status.
func captureDirectEdits(ctx context.Context, q queries, org int64, g *groups.Group, due time.Time) (int64, error) {
	// The dispatcher recorded the change before rendering could wait for
	// locks. The worker is due now, but the status line uses that earlier time.
	p := dbgen.CaptureDirectEditsParams{OrgID: org, AlertGroupID: g.ID, Status: string(g.Status), At: g.LastChangedAt, Due: due}
	switch g.Status {
	case groups.StatusAcknowledged:
		if g.AcknowledgedAt != nil {
			p.At = *g.AcknowledgedAt
		}
		p.ActorUserID = nullInt(g.OwnerUserID)
	case groups.StatusSnoozed:
		p.ActorUserID, p.ActorServiceAccountID = nullInt(g.SnoozedByUserID), nullInt(g.SnoozedByServiceAccount)
		if g.SnoozeUntil != nil {
			p.Until = pgtype.Timestamptz{Time: g.SnoozeUntil.UTC(), Valid: true}
		}
	case groups.StatusResolved:
		if g.ResolvedAt != nil {
			p.At = *g.ResolvedAt
		}
		p.ActorUserID, p.ActorServiceAccountID = nullInt(g.ResolvedByUserID), nullInt(g.ResolvedByServiceAccount)
	default:
		return 0, nil
	}
	n, err := q.CaptureDirectEdits(ctx, p)
	if err != nil {
		return 0, fmt.Errorf("capture the first change for direct messages: %w", err)
	}
	return n, nil
}

func (w *Worker) directInput(g *groups.Group, row dbgen.GetDirectAttemptRow) messages.DirectInput {
	return messages.DirectInput{
		PublicID: row.PublicID, Language: row.Language, Severity: string(g.Severity), Title: g.Title, Number: g.Number, Link: w.link(g.PublicID),
		Chain: row.ChainName, Step: int(row.StepNumber), Schedule: row.Schedule, OnCallTeam: row.OnCallTeam,
		Importance: row.Importance, Again: row.Again, Route: row.Route, Team: row.Teams, SnoozeDurations: row.SnoozeDurationsSeconds,
	}
}

// directEdit runs under the same locks and per-person lease as a send. An
// edit never settles the Page again or moves the person's spacing deadline.
func (w *Worker) directEdit(ctx context.Context, q queries, org int64, c directClaim, g *groups.Group, row dbgen.GetDirectAttemptRow, now time.Time, answer *directAnswer) (*DirectContent, func(context.Context), error) {
	p := dbgen.RecordDirectEditParams{OrgID: org, ID: c.ID, Owner: c.owner, State: "due", Due: now}
	if answer == nil {
		content, err := w.prepareDirectEdit(ctx, q, g, row, &p, c.plain)
		if err != nil || content != nil {
			return content, nil, err
		}
	} else {
		w.editResult(row, answer.DirectOutcome, now, &p)
	}
	p.RealNow = w.Lease.Clocks.Real.Now().UTC()
	n, err := q.RecordDirectEdit(ctx, p)
	if err != nil {
		return nil, nil, fmt.Errorf("record the direct message edit: %w", err)
	}
	if n == 0 {
		return nil, nil, errDirectExpired
	}
	if p.State != "edited" && p.State != "failed" {
		return nil, nil, nil
	}
	return nil, func(ctx context.Context) {
		event := logging.DirectMessageEdited
		fields := []logging.Field{logging.F("public_id", row.PublicID), logging.F("connection", row.ConnectionPublicID), logging.F("group", g.PublicID)}
		if p.State == "failed" {
			event = logging.DirectMessageEditFailed
			fields = append(fields, logging.F("error_class", p.Error.String))
		}
		w.Log.Log(ctx, event, fields...)
	}, nil
}

// Sends and edits carry the revisions seen before the client lookup.
func directContent(g *groups.Group, row dbgen.GetDirectAttemptRow, plain bool) *DirectContent {
	return &DirectContent{linkID: row.AccountLinkID.Int64, publicID: row.PublicID, groupPublicID: g.PublicID,
		linkVersion: row.LinkVersion, botVersion: row.CurrentBotVersion,
		plain: plain, Messenger: row.Messenger, ConnectionID: row.ConnectionID, ConnectionVersion: row.ConnectionVersion,
		BridgeInbound: row.BridgeInbound, ConnectionPublicID: row.ConnectionPublicID, Account: row.Account}
}

func directChatMatches(row dbgen.GetDirectAttemptRow) bool {
	return row.Account != "" && row.ChatID.String != "" && (row.Messenger != TypeTelegram || row.ChatID.String == row.Account)
}

// Only unlinking clears the first change. A link moved to another bot
// still has its id and could move back before the next change.
func stopDirectEdit(row dbgen.GetDirectAttemptRow, p *dbgen.RecordDirectEditParams) bool {
	switch {
	case row.Unlinked:
		p.State = "none"
	case !directChatMatches(row) || !originalDirectBot(row):
		p.State, p.Error = "failed", nonEmpty(groups.PageNoAccountLink)
	default:
		return false
	}
	return true
}

func (w *Worker) prepareDirectEdit(ctx context.Context, q queries, g *groups.Group, row dbgen.GetDirectAttemptRow, p *dbgen.RecordDirectEditParams, retry *DirectContent) (*DirectContent, error) {
	if stopDirectEdit(row, p) {
		return nil, nil
	}
	if retry != nil && !retry.sameTarget(row) {
		p.State, p.Error = "failed", nonEmpty(groups.PageNoAccountLink)
		return nil, nil
	}
	if row.Deleted {
		p.State, p.Error = "failed", nonEmpty(groups.PageConnectionDeleted)
		return nil, nil
	}
	// Every attempt must use the delivering bot, including a new round
	// after a client change. Earlier native senders left no bot revision.
	if row.DeliveredBotVersion.Valid && row.DeliveredBotVersion.Int64 != row.CurrentBotVersion ||
		row.Messenger == TypeBridge && !notificationrules.BridgePages(row.BridgeInfo, row.BridgeInbound) {
		p.State, p.Error = "failed", nonEmpty(groups.PageNoAccountLink)
		return nil, nil
	}
	if retry != nil && !retry.sameRevision(row) {
		p.Due = p.Due.Add(FailureBackoff)
		return nil, nil
	}
	if row.Messenger == TypeTelegram {
		if busy, err := telegramPressPending(ctx, q, row.ConnectionID); err != nil || busy {
			p.Due = p.Due.Add(TelegramPressEditDelay)
			return nil, err
		}
		until, err := q.TelegramChatHold(ctx, dbgen.TelegramChatHoldParams{OrgID: p.OrgID, ConnectionID: row.ConnectionID, ChatID: row.ChatID.String})
		if err != nil {
			return nil, fmt.Errorf("read the Telegram hold: %w", err)
		}
		if until.After(p.Due) {
			p.Due = until
			return nil, nil
		}
	}
	if until, err := w.directGate(ctx, q, p.OrgID, row, p.Due); err != nil {
		return nil, err
	} else if until.After(p.Due) {
		p.Due = until
		return nil, nil
	}
	var msg messages.Message
	if retry != nil {
		msg = retry.Message
	} else {
		token, err := takeExistingTokens(ctx, q, p.OrgID, subject{connection: &row.ConnectionID}, p.Due)
		if err != nil {
			return nil, err
		}
		if !token.ok {
			if memo, ok := ctx.Value(refusedKey{}).(*refused); ok {
				memo.note(limiterKey{connection: true, id: row.ConnectionID}, token.due, otherWork)
			}
			p.Due = token.due.Add(TokenMargin)
			return nil, nil
		}
		msg = messages.EditedDirectMessage(w.directInput(g, row), messages.DirectEdit{Status: row.EditStatus.String, Actor: row.EditActor, TimeZone: row.TimeZone, At: row.EditAt.Time, Until: timeOf(row.EditUntil)})
	}
	if _, err := w.renewDirectEdit(ctx, q, p.OrgID, p.ID, p.Owner); err != nil {
		return nil, err
	}
	content := directContent(g, row, retry != nil)
	content.ChatID, content.MessageID, content.Message = row.ChatID.String, row.MessageID.String, msg
	return content, nil
}

func (w *Worker) renewDirectEdit(ctx context.Context, q queries, org, id int64, owner string) (time.Time, error) {
	now := w.Lease.Clocks.Real.Now().UTC()
	until := now.Add(w.Lease.Duration)
	n, err := q.RenewDirectEdit(ctx, dbgen.RenewDirectEditParams{OrgID: org, ID: id, Owner: owner, RealNow: now, Until: until})
	if err != nil {
		return time.Time{}, fmt.Errorf("renew the direct message edit: %w", err)
	}
	if n == 0 {
		return time.Time{}, errDirectExpired
	}
	return until, nil
}

func (w *Worker) editResult(row dbgen.GetDirectAttemptRow, out DirectOutcome, now time.Time, p *dbgen.RecordDirectEditParams) {
	p.Counted = !out.NotSent && out.Kind != OutcomeRetryAfter
	if out.Kind == OutcomeOK {
		p.State = "edited"
		return
	}
	if stopDirectEdit(row, p) {
		return
	}
	// A link can move back between the last check and settlement.
	if out.NotSent && out.Reason != "" {
		p.State, p.Error = "failed", nonEmpty(out.Reason)
		return
	}
	switch out.Kind {
	case OutcomeRetryAfter:
		p.Due = out.heldUntil
		if out.NotSent && row.Messenger != TypeTelegram {
			p.Due = p.Due.Add(TokenMargin)
		}
	case OutcomeTransient:
		if unsentDirect(out.Outcome) {
			if reason, _ := directRefusal(row, true); reason != "" {
				p.State, p.Error = "failed", nonEmpty(reason)
			} else {
				p.Due = now.Add(FailureBackoff)
			}
			return
		}
		p.FailedAt = pgtype.Timestamptz{Time: now, Valid: true}
		n := int64(row.EditAttempts) + 1
		if exhausted(n, row.EditFirstFailedAt, now) {
			p.State, p.Error = "failed", nonEmpty(groups.PageDirectBudgetUsed)
		} else {
			p.Due = now.Add(w.backoff(n))
		}
	default:
		p.State, p.Error = "failed", nonEmpty(cmp.Or(errorClass(out.Kind), string(OutcomeUnknown)))
	}
}

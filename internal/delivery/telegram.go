// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery

import (
	"context"
	"fmt"
	"time"

	"github.com/muster-io/muster/internal/delivery/dbgen"
)

// TelegramWindow is the real-clock window for two different chats to hold the Connection (C-14.FR-7).
const TelegramWindow = time.Minute

// TelegramHold checks the chat and Connection at an ordinary call's turn,
// after another replica may have held either one. Reschedule the row for the
// later deadline without extending the Connection to a longer chat hold.
func (s *Service) TelegramHold(ctx context.Context, connection int64, chat string) (Outcome, error) {
	d, err := s.store.q().TelegramSendHold(ctx, dbgen.TelegramSendHoldParams{OrgID: s.orgID, ConnectionID: connection, ChatID: chat})
	if err != nil {
		return Outcome{}, fmt.Errorf("read the Telegram hold: %w", err)
	}
	return telegramWait(d, s.clock.Now(), Outcome{}), nil
}

// heldCall is the outcome of a prepared call stopped at its local gate.
// Telegram's chat can be held longer than the Connection, even on the second
// call in a round. Look it up without invoking the adapter or taking a token.
func (w *Worker) heldCall(ctx context.Context, org int64, d Destination, discussion bool, local Outcome) (Outcome, error) {
	if d.Type == TypeMattermost || d.Type == TypeSlack || d.Type == TypeBridge {
		// Another replica may have recorded a later Connection hold.
		// A longer Destination hold must still apply only to that Destination.
		shared, err := w.nativeHold(ctx, w.Store.q(), org, d)
		if err != nil || shared.heldUntil.After(local.heldUntil) {
			return shared, err
		}
		return local, nil
	}
	if d.Type != TypeTelegram || d.Connection == nil {
		return local, nil
	}
	holds, err := w.Store.q().TelegramSendHold(ctx, dbgen.TelegramSendHoldParams{
		OrgID: org, ConnectionID: *d.Connection, DestinationID: d.ID, Discussion: discussion,
	})
	if err != nil {
		return Outcome{}, fmt.Errorf("read the Telegram hold at the gate: %w", err)
	}
	local.NotSent = true
	return telegramWait(holds, w.Lease.Clocks.Business.Now(), local), nil
}

// Keep the Connection deadline separate. A longer chat wait belongs only
// to this row. Never shorten a local hold while its record is still in flight.
func telegramWait(d dbgen.TelegramSendHoldRow, now time.Time, local Outcome) Outcome {
	if local.Scope == ScopeConnection && local.heldUntil.After(d.ConnectionUntil) {
		d.ConnectionUntil = local.heldUntil
	}
	out := Outcome{Kind: OutcomeRetryAfter, Scope: ScopeDestination, NotSent: true, heldUntil: d.ChatUntil, Error: local.Error}
	if d.ConnectionUntil.After(now) {
		out.Scope, out.connectionUntil = ScopeConnection, d.ConnectionUntil
		if d.ConnectionUntil.After(out.heldUntil) {
			out.heldUntil = d.ConnectionUntil
		}
	}
	if local.heldUntil.After(out.heldUntil) {
		out.heldUntil = local.heldUntil
	}
	if !out.heldUntil.After(now) {
		return local
	}
	out.RetryAfter = out.heldUntil.Sub(now)
	return out
}

// DateRetryAfter fixes the window and deadline at receipt, before the Request log
// or the worker can wait for a database lock.
func (o *Outcome) DateRetryAfter(at, business time.Time) {
	o.limitedAt = at.UTC()
	o.heldUntil = business.UTC().Add(o.RetryAfter)
}

// TelegramLimited records the 429 before releasing the adapter's turn. Keep the
// original delay for the log, and its business deadline for every limiter and retry.
func (s *Service) TelegramLimited(ctx context.Context, connection int64, chat string, out Outcome) (Outcome, error) {
	if out.limitedAt.IsZero() {
		out.DateRetryAfter(s.real.Now(), s.clock.Now())
	}
	var deadlines dbgen.TelegramDeadlinesRow
	err := s.store.inTx(ctx, func(q queries) error {
		var err error
		deadlines, err = holdTelegram(ctx, q, s.orgID, connection, chat, out.limitedAt, out.heldUntil)
		return err
	})
	if err == nil {
		out.heldUntil = deadlines.ChatUntil
		if !deadlines.ConnectionUntil.IsZero() {
			out.Scope, out.connectionUntil = ScopeConnection, deadlines.ConnectionUntil
		}
	}
	return out, err
}

// All senders take the same bucket before changing the chat holds. Under READ
// COMMITTED the next statement sees all previously committed receipts, including
// those that arrived later and settled first.
func holdTelegram(ctx context.Context, q queries, org, connection int64, chat string, at, until time.Time) (dbgen.TelegramDeadlinesRow, error) {
	var none dbgen.TelegramDeadlinesRow
	current, err := q.LockTelegramBucket(ctx, dbgen.LockTelegramBucketParams{OrgID: org, ConnectionID: connection})
	if err != nil {
		return none, fmt.Errorf("lock the Telegram limiter: %w", err)
	}
	until, err = q.HoldTelegramChat(ctx, dbgen.HoldTelegramChatParams{OrgID: org, ConnectionID: connection, ChatID: chat, At: at, Until: until})
	if err != nil {
		return none, fmt.Errorf("record the Telegram hold: %w", err)
	}
	d, err := q.TelegramDeadlines(ctx, dbgen.TelegramDeadlinesParams{OrgID: org, ConnectionID: connection, ChatID: chat,
		At: at, Until: until, Since: at.Add(-TelegramWindow), Through: at.Add(TelegramWindow)})
	if err != nil {
		return none, fmt.Errorf("check the Telegram window: %w", err)
	}
	if !d.ConnectionUntil.IsZero() {
		// Preserve any longer Connection-wide hold for the local gate too.
		if current.After(d.ConnectionUntil) {
			d.ConnectionUntil = current
		}
		if err := q.HoldBucket(ctx, dbgen.HoldBucketParams{OrgID: org, SubjectKind: string(ScopeConnection), SubjectID: connection, Until: d.ConnectionUntil}); err != nil {
			return none, fmt.Errorf("hold the Telegram limiter: %w", err)
		}
	}
	return d, nil
}

// PruneTelegramHolds keeps a receipt for one lease past its window so an answer
// waiting for a lock can still find it. Never prune an active chat hold.
func (s *Service) PruneTelegramHolds(ctx context.Context, org int64, now time.Time, limit int32) (int64, error) {
	n, err := s.store.q().PruneTelegramChatHolds(ctx, dbgen.PruneTelegramChatHoldsParams{OrgID: org, Due: now, Before: s.real.Now().UTC().Add(-TelegramWindow - Lease), BatchSize: limit})
	if err != nil {
		return 0, fmt.Errorf("prune Telegram holds: %w", err)
	}
	return n, nil
}

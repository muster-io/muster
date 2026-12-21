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

// TelegramHold gives the RetryAfter of an ordinary Telegram chat held by another
// Destination or replica, or the zero outcome when free. Preserve the deadline
// itself, even if the worker records the remaining wait later.
func (s *Service) TelegramHold(ctx context.Context, connection int64, chat string) (Outcome, error) {
	until, err := s.store.q().TelegramChatHold(ctx, dbgen.TelegramChatHoldParams{OrgID: s.orgID, ConnectionID: connection, ChatID: chat})
	if err != nil {
		return Outcome{}, fmt.Errorf("read the Telegram hold: %w", err)
	}
	wait := until.Sub(s.clock.Now())
	if wait <= 0 {
		return Outcome{}, nil
	}
	return Outcome{Kind: OutcomeRetryAfter, RetryAfter: wait, Scope: ScopeDestination, NotSent: true, heldUntil: until}, nil
}

// TelegramLimited records the 429 before releasing the adapter's turn. Keep the
// original delay for the log, and its business deadline for every limiter and retry.
func (s *Service) TelegramLimited(ctx context.Context, connection int64, chat string, out Outcome) (Outcome, error) {
	at := s.real.Now().UTC()
	out.heldUntil = s.clock.Now().UTC().Add(out.RetryAfter)
	var wide bool
	err := s.store.inTx(ctx, func(q queries) error {
		var err error
		wide, err = holdTelegram(ctx, q, s.orgID, connection, chat, at, out.heldUntil)
		return err
	})
	if err == nil && wide {
		out.Scope = ScopeConnection
	}
	return out, err
}

// All senders take the same bucket before reading or changing the chat holds, so
// simultaneous answers in different replicas see one another under READ COMMITTED.
func holdTelegram(ctx context.Context, q queries, org, connection int64, chat string, at, until time.Time) (bool, error) {
	if _, err := q.LockTelegramBucket(ctx, dbgen.LockTelegramBucketParams{OrgID: org, ConnectionID: connection}); err != nil {
		return false, fmt.Errorf("lock the Telegram limiter: %w", err)
	}
	if _, err := q.HoldTelegramChat(ctx, dbgen.HoldTelegramChatParams{OrgID: org, ConnectionID: connection, ChatID: chat, At: at, Until: until}); err != nil {
		return false, fmt.Errorf("record the Telegram hold: %w", err)
	}
	wide, err := q.AnotherTelegramChat(ctx, dbgen.AnotherTelegramChatParams{OrgID: org, ConnectionID: connection, ChatID: chat,
		Since: at.Add(-TelegramWindow), Through: at.Add(TelegramWindow)})
	if err != nil {
		return false, fmt.Errorf("check the Telegram window: %w", err)
	}
	if wide {
		if err := q.HoldBucket(ctx, dbgen.HoldBucketParams{OrgID: org, SubjectKind: string(ScopeConnection), SubjectID: connection, Until: until}); err != nil {
			return false, fmt.Errorf("hold the Telegram limiter: %w", err)
		}
	}
	return wide, nil
}

// PruneTelegramHolds removes only chats whose business-clock hold and real-clock window both ended.
func (s *Service) PruneTelegramHolds(ctx context.Context, org int64, now time.Time, limit int32) (int64, error) {
	n, err := s.store.q().PruneTelegramChatHolds(ctx, dbgen.PruneTelegramChatHoldsParams{OrgID: org, Due: now, Before: s.real.Now().UTC().Add(-TelegramWindow), BatchSize: limit})
	if err != nil {
		return 0, fmt.Errorf("prune Telegram holds: %w", err)
	}
	return n, nil
}

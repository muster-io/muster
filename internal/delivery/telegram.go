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

// TelegramHold gives the remaining RetryAfter for an ordinary Telegram chat, including
// a hold another Destination or another replica recorded. Private chats check in the attempt.
func (s *Service) TelegramHold(ctx context.Context, connection int64, chat string) (time.Duration, error) {
	until, err := dbgen.New(s.store.db).TelegramChatHold(ctx, dbgen.TelegramChatHoldParams{OrgID: s.orgID, ConnectionID: connection, ChatID: chat})
	if err != nil {
		return 0, fmt.Errorf("read the Telegram hold: %w", err)
	}
	return max(0, until.Sub(s.clock.Now())), nil
}

// TelegramLimited records the 429 of a Destination and reports whether the Connection
// is held too. The adapter calls this before releasing its turn on the Connection.
func (s *Service) TelegramLimited(ctx context.Context, connection int64, chat string, delay time.Duration) (bool, error) {
	var wide bool
	at, until := s.real.Now().UTC(), s.clock.Now().UTC().Add(delay)
	err := s.store.inTxWith(ctx, func(tx dbgen.DBTX, _ queries) error {
		var err error
		wide, err = holdTelegram(ctx, dbgen.New(tx), s.orgID, connection, chat, at, until)
		return err
	})
	return wide, err
}

// All senders take the same bucket before reading or changing the chat holds, so
// simultaneous answers in different replicas see one another under READ COMMITTED.
func holdTelegram(ctx context.Context, q *dbgen.Queries, org, connection int64, chat string, at, until time.Time) (bool, error) {
	if _, err := q.LockTelegramBucket(ctx, dbgen.LockTelegramBucketParams{OrgID: org, ConnectionID: connection}); err != nil {
		return false, fmt.Errorf("lock the Telegram limiter: %w", err)
	}
	if _, err := q.HoldTelegramChat(ctx, dbgen.HoldTelegramChatParams{OrgID: org, ConnectionID: connection, ChatID: chat, At: at, Until: until}); err != nil {
		return false, fmt.Errorf("record the Telegram hold: %w", err)
	}
	wide, err := q.AnotherTelegramChat(ctx, dbgen.AnotherTelegramChatParams{OrgID: org, ConnectionID: connection, ChatID: chat, Since: at.Add(-TelegramWindow)})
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
	n, err := dbgen.New(s.store.db).PruneTelegramChatHolds(ctx, dbgen.PruneTelegramChatHoldsParams{OrgID: org, Due: now, Before: s.real.Now().UTC().Add(-TelegramWindow), BatchSize: limit})
	if err != nil {
		return 0, fmt.Errorf("prune Telegram holds: %w", err)
	}
	return n, nil
}

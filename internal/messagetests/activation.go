// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messagetests

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/messagetests/dbgen"
)

func (s *Service) callerID() string {
	if s.Real == nil || s.ReplicaID == nil {
		return ""
	}
	return s.ReplicaID()
}

func (s *Service) checkCaller(ctx context.Context, q *dbgen.Queries) error {
	id := s.callerID()
	if id == "" {
		return ErrClosed
	}
	live, err := q.MessageTestCallerReady(ctx, dbgen.MessageTestCallerReadyParams{
		ReplicaID: id, LiveSince: s.Real.Now().UTC().Add(-keyring.LiveExpiry),
	})
	if err != nil {
		return err
	}
	if !live {
		return ErrClosed
	}
	return nil
}

// Ready reports committed availability for this replica. It grants no
// access. Each session transaction takes the gate lock and checks again.
func (s *Service) Ready(ctx context.Context) bool {
	q := dbgen.New(s.Pool)
	if s.checkCaller(ctx, q) != nil {
		return false
	}
	open, err := q.MessageTestsReady(ctx, s.OrgID)
	return err == nil && open
}

// Activate runs on the presentation poll, including after an incompatible
// registration closes a previously open gate. No process caches readiness.
func (s *Service) Activate(ctx context.Context) error {
	replica := s.callerID()
	if replica == "" {
		return nil
	}
	err := s.activate(ctx, replica)
	if errors.Is(err, pgx.ErrNoRows) || startLockUnavailable(err) {
		// A competing activation, changed claims, an unsupported owner
		// or a busy writer postpones the attempt until the next poll.
		return nil
	}
	return err
}

func (s *Service) activate(ctx context.Context, replica string) error {
	q := dbgen.New(s.Pool)
	start := s.Real.Now().UTC()
	candidate, err := q.EditorActivationCandidate(ctx, dbgen.EditorActivationCandidateParams{
		OrgID: s.OrgID, ReplicaID: replica, LiveSince: start.Add(-keyring.LiveExpiry),
	})
	if err != nil || !candidate {
		return err
	}
	// Wait out writers from a previous open gate, then release the lock
	// before inspecting leases retained outside the pending indexes.
	var fence int64
	err = s.activationLock(ctx, func(_ *dbgen.Queries, revision int64) error {
		fence = revision
		return nil
	})
	if err != nil {
		return err
	}
	scanned := s.Real.Now().UTC()
	if scanned.Before(start) {
		return nil
	}
	held, err := q.RetainedEditorClaims(ctx, dbgen.RetainedEditorClaimsParams{
		OrgID: s.OrgID, RealNow: scanned, LiveSince: scanned.Add(-keyring.LiveExpiry), FenceRevision: fence,
	})
	if err != nil {
		return err
	}
	return s.activationLock(ctx, func(locked *dbgen.Queries, revision int64) error {
		now := s.Real.Now().UTC()
		if now.Before(scanned) || revision != held.ClaimRevision {
			return nil
		}
		// A separate statement sees registrations committed while waiting.
		_, err := locked.ActivateMessageTests(ctx, dbgen.ActivateMessageTestsParams{
			OrgID: s.OrgID, ReplicaID: replica, RealNow: now, LiveSince: now.Add(-keyring.LiveExpiry),
			ClaimRevision: revision, Retained: held.Retained,
		})
		return err
	})
}

func (s *Service) activationLock(ctx context.Context, fn func(*dbgen.Queries, int64) error) error {
	return pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := db.MarkWriter(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '250ms'"); err != nil {
			return err
		}
		q := dbgen.New(tx)
		revision, err := q.LockEditorActivation(ctx, s.OrgID)
		if err != nil {
			return err
		}
		return fn(q, revision)
	})
}

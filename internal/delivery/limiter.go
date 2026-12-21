// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery

import (
	"context"
	"fmt"
	"time"

	"github.com/muster-io/muster/internal/delivery/dbgen"
)

// The limiters (C-11.FR-3, ADR-0005): a token bucket per Destination and per Connection in rate_limit_buckets, shared by
// every replica, with the capacity limit and a refill of limit / per_seconds on the business clock, created full on
// first use. A send and an edit take one token alike; a delivery takes a token from both buckets of its Destination or
// from neither, and an outgoing webhook has only its Destination's bucket. A RetryAfter holds the bucket of its scope
// until its end.

// taken is the result of taking tokens: whether they were taken, and otherwise when every empty bucket holds one, and
// when the Destination's and the Connection's bucket will, zero for one that has a token.
type taken struct {
	ok          bool
	due         time.Time
	destination time.Time
	connection  time.Time
}

// subject names the buckets of a call: a Destination with its Connection, or a Connection alone.
type subject struct {
	destination *int64
	connection  *int64
}

// subjectOf is the subject of a call to d.
func subjectOf(d Destination) subject {
	id := d.ID
	return subject{destination: &id, connection: d.Connection}
}

// takeTokens takes one token from each bucket of s at now, creating the buckets on first use, in one statement that
// takes from all of them or from none.
func takeTokens(ctx context.Context, q queries, orgID int64, s subject, now time.Time) (taken, error) {
	if err := ensureBuckets(ctx, q, orgID, s, now); err != nil {
		return taken{}, err
	}
	return takeExistingTokens(ctx, q, orgID, s, now)
}

func ensureBuckets(ctx context.Context, q queries, orgID int64, s subject, now time.Time) error {
	if err := q.EnsureBuckets(ctx, dbgen.EnsureBucketsParams{OrgID: orgID, Now: now,
		DestinationID: nullInt(s.destination), ConnectionID: nullInt(s.connection)}); err != nil {
		return fmt.Errorf("create the limiter buckets: %w", err)
	}
	return nil
}

// takeExistingTokens is also used after the direct message's preparation locked its Connection bucket.
func takeExistingTokens(ctx context.Context, q queries, orgID int64, s subject, now time.Time) (taken, error) {
	r, err := q.TakeTokens(ctx, dbgen.TakeTokensParams{OrgID: orgID, Now: now, DestinationID: nullInt(s.destination),
		ConnectionID: nullInt(s.connection)})
	if err != nil {
		return taken{}, fmt.Errorf("take the limiter tokens: %w", err)
	}
	return taken{ok: r.Taken, due: r.Due.UTC(), destination: zeroOf(r.DestinationDue),
		connection: zeroOf(r.ConnectionDue)}, nil
}

// zeroOf is t in UTC, or the zero time for the zero time of the database.
func zeroOf(t time.Time) time.Time {
	if t.Year() <= 1 {
		return time.Time{}
	}
	return t.UTC()
}

// holdBucket holds the bucket that a RetryAfter of d names — d's own or its Connection's — until until: no token
// before then, one at that time, so that the next call to any Destination it covers waits exactly as asked; the calls
// of the round that a preparation readied before the hold was recorded wait at its gate (Round). A longer hold in
// place stays, so that recording the same hold again changes nothing.
func holdBucket(ctx context.Context, q queries, orgID int64, d Destination, o Outcome, until time.Time) error {
	kind, id := string(ScopeDestination), d.ID
	if o.Scope == ScopeConnection && d.Connection != nil {
		kind, id = string(ScopeConnection), *d.Connection
		if !o.connectionUntil.IsZero() {
			until = o.connectionUntil
		}
	}
	if err := q.HoldBucket(ctx, dbgen.HoldBucketParams{OrgID: orgID, SubjectKind: kind, SubjectID: id,
		Until: until}); err != nil {
		return fmt.Errorf("hold the %s limiter: %w", kind, err)
	}
	return nil
}

// ConnectionToken takes, through db — the pool or the caller's transaction — one token of the limiter of the
// Connection connection at now on the business clock, creating its bucket on first use (C-11.FR-3): the gateway sender
// of C-30.FR-4 waits for it before every attempt of a call, as a delivery does for its Connection. ok is false when no
// token is free; due is then when the bucket will hold one.
func ConnectionToken(ctx context.Context, db dbgen.DBTX, orgID, connection int64, now time.Time) (ok bool,
	due time.Time, err error) {
	q := pgQueries{Queries: dbgen.New(db), exec: db}
	t, err := takeTokens(ctx, q, orgID, subject{connection: &connection}, now)
	return t.ok, t.due, err
}

// HoldConnection holds the bucket of the Connection connection, through db, until until on the business clock: a
// gateway's RetryAfter, which holds the whole gateway whatever its scope, as a call has no Destination.
func HoldConnection(ctx context.Context, db dbgen.DBTX, orgID, connection int64, until time.Time) error {
	q := pgQueries{Queries: dbgen.New(db), exec: db}
	return holdBucket(ctx, q, orgID, Destination{Connection: &connection}, Outcome{Scope: ScopeConnection}, until)
}

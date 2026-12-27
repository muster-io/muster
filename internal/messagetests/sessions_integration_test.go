// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package messagetests

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/db/dbtest/migrated"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/keyring"
	keydb "github.com/muster-io/muster/internal/keyring/dbgen"
	"github.com/muster-io/muster/internal/leader"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messagetests/dbgen"
	"github.com/muster-io/muster/internal/publicid"
)

// Use the normal registration statement, a real target and a separate
// business clock. No messenger calls are needed to test the storage boundary.
type editorDB struct {
	*fixture
	pool           *pgxpool.Pool
	q              *dbgen.Queries
	business, real *clock.Manual
	session        dbgen.MessageTestSession
}

func newEditorDB(t *testing.T, server dbtest.Server) *editorDB {
	t.Helper()
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, migrated.NewDatabase(t, server))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f := mattermostFixture(t)
	e := &editorDB{fixture: f, pool: pool, q: dbgen.New(pool), business: f.svc.Business.(*clock.Manual),
		real: clock.NewManual(time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC))}
	f.svc.Pool, f.svc.Real, f.svc.ReplicaID = pool, e.real, func() string { return "one" }
	seedCredential(t, pool, f, false)
	e.setupEditor()
	// The fixture starts the business clock at Unix second 100. There is
	// no Leader to create the monthly partition for the Audit log.
	e.write(t, `CREATE TABLE audit_log_p197001 PARTITION OF audit_log
		FOR VALUES FROM ('1970-01-01 00:00:00+00') TO ('1970-02-01 00:00:00+00')`)
	e.write(t, "UPDATE message_profile_upgrade SET phase='active' WHERE org_id=$1", f.svc.OrgID)
	e.register(t, "one")
	e.register(t, "two")
	if err := f.svc.Activate(ctx); err != nil || !f.svc.Ready(ctx) {
		t.Fatalf("fresh editor activation: %v", err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := f.svc.lockGate(ctx, tx); err != nil {
			return err
		}
		q := dbgen.New(tx)
		d, err := q.LockMessageTestDestination(ctx, dbgen.LockMessageTestDestinationParams{OrgID: f.svc.OrgID, PublicID: f.req.DestinationID})
		if err != nil {
			return err
		}
		e.session, err = q.CreateMessageTestSession(ctx, dbgen.CreateMessageTestSessionParams{
			OrgID: f.svc.OrgID, PublicID: publicid.New(publicid.MessageTestSession), ActorID: f.req.Actor.ID,
			ActorKind: string(f.req.Actor.Kind), EditorID: f.req.EditorID, DestinationID: d.ID, DestinationPublicID: d.PublicID,
			DestinationVersion: d.Version, ConnectionID: d.ConnectionID.Int64, ConnectionVersion: 1,
			Channel: d.Type, TeamID: d.MattermostTeamID.String, ChatID: d.MattermostChannelID.String,
			BindingKeyID: f.svc.Keys.ActiveKeyID(), BindingDigest: digest("binding"), SourceAccess: []byte("{}"), Now: e.business.Now(),
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *editorDB) register(t *testing.T, id string) {
	t.Helper()
	if err := keydb.New(e.pool).RecordReplica(t.Context(), keydb.RecordReplicaParams{
		ReplicaID: id, KeyIds: []string{"key"}, Version: "dev", StartedAt: e.real.Now(), RefreshedAt: e.real.Now(),
		MessageProfilePhase: keyring.MessageTestPhase,
	}); err != nil {
		t.Fatal(err)
	}
}

func (e *editorDB) write(t *testing.T, sql string, args ...any) {
	t.Helper()
	if err := db.Write(t.Context(), e.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), sql, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func (e *editorDB) begin(t *testing.T) pgx.Tx {
	t.Helper()
	tx, err := e.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) })
	return tx
}

type acceptedOperation struct {
	op    dbgen.MessageTestOperation
	added bool
	err   error
}

func (e *editorDB) accept(ctx context.Context, in slotRequest) acceptedOperation {
	in.original = e.req.auditContext()
	var r acceptedOperation
	r.err = pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		if err := e.svc.lockGate(ctx, tx); err != nil {
			return err
		}
		q := dbgen.New(tx)
		session, err := e.svc.lockSession(ctx, q, e.req, e.session.PublicID)
		if err != nil {
			return err
		}
		r.op, r.added, err = e.svc.acceptOperation(ctx, q, session, in)
		return err
	})
	return r
}

func (e *editorDB) accepted(t *testing.T, in slotRequest) dbgen.MessageTestOperation {
	t.Helper()
	r := e.accept(t.Context(), in)
	if r.err != nil || !r.added || r.op.State != "accepted" || r.op.StartedBy.Valid {
		t.Fatalf("accept %s: new=%t state=%s, %v", in.intent, r.added, r.op.State, r.err)
	}
	return r.op
}

func (e *editorDB) claim(op dbgen.MessageTestOperation, replica string) dbgen.StartMessageTestOperationParams {
	return dbgen.StartMessageTestOperationParams{OrgID: op.OrgID, SessionID: op.SessionID, OperationID: op.ID,
		RequestDigest: op.RequestDigest, ReplicaID: replica, Now: e.business.Now(), Deadline: e.real.Now().Add(time.Minute)}
}

func (e *editorDB) start(t *testing.T, op dbgen.MessageTestOperation) dbgen.MessageTestOperation {
	t.Helper()
	owner := e.svc.ReplicaID()
	started, err := e.q.StartMessageTestOperation(t.Context(), e.claim(op, owner))
	if err != nil || started.State != "started" || started.StartedBy.String != owner {
		t.Fatalf("start: %s, %v", started.State, err)
	}
	return started
}

func (e *editorDB) confirm(t *testing.T, op dbgen.MessageTestOperation, message string) error {
	t.Helper()
	ctx := t.Context()
	tx := e.begin(t)
	q := dbgen.New(tx)
	if _, err := e.svc.lockSession(ctx, q, e.req, e.session.PublicID); err != nil {
		t.Fatal(err)
	}
	now := e.business.Now()
	id, err := recordRoot(ctx, q, op, dbgen.MessageTestPost{MessageID: message, PublishedAt: op.StartedAt.Time}, now)
	if err != nil {
		t.Fatal(err)
	}
	done, err := q.FinishMessageTestOperation(ctx, dbgen.FinishMessageTestOperationParams{
		OrgID: op.OrgID, SessionID: op.SessionID, OperationID: op.ID, ReplicaID: op.StartedBy.String,
		Outcome: "succeeded", ConfirmedPostID: num(id), RealNow: e.real.Now(), Now: now,
	})
	if err != nil || done.State != "succeeded" || done.PostID.Int64 != id {
		t.Fatalf("result before COMMIT: %s, %v", done.State, err)
	}
	return tx.Commit(ctx)
}

func (e *editorDB) check(t *testing.T, generation, revision, posts int64, activity time.Time) {
	t.Helper()
	ctx, org := t.Context(), e.svc.OrgID
	s, err := e.svc.lockSession(ctx, e.q, e.req, e.session.PublicID)
	if err != nil || s.RootGeneration != generation || s.RootRevision != revision || !s.LastActivityAt.Equal(activity) {
		t.Fatalf("root %d/%d, activity=%v, want %d/%d at %v: %v", s.RootGeneration, s.RootRevision, s.LastActivityAt,
			generation, revision, activity, err)
	}
	n, err := e.q.CountMessageTestPosts(ctx, dbgen.CountMessageTestPostsParams{OrgID: org, SessionID: s.ID})
	if err != nil || n != posts {
		t.Fatalf("known posts=%d, want %d: %v", n, posts, err)
	}
}

func TestIntegrationMessageTestGate(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e := newEditorDB(t, server)
		ctx, org := t.Context(), e.svc.OrgID
		check := func(want error) {
			t.Helper()
			err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error { return e.svc.lockGate(ctx, tx) })
			if ready := e.svc.Ready(ctx); !errors.Is(err, want) || ready != (want == nil) {
				t.Fatalf("gate: %v, want %v, ready=%t", err, want, ready)
			}
		}
		check(nil)
		if err := keydb.New(e.pool).DeleteReplica(ctx, "one"); err != nil {
			t.Fatal(err)
		}
		check(ErrClosed)
		e.register(t, "one")
		check(nil)
		e.real.Advance(keyring.LiveExpiry)
		check(ErrClosed)
		e.register(t, "one")
		check(nil)
		// The same version label on a genuine C-44 registration must
		// close access even to the other, fully supporting process.
		if err := keydb.New(e.pool).RecordReplica(ctx, keydb.RecordReplicaParams{
			ReplicaID: "two", KeyIds: []string{"key"}, Version: "dev", StartedAt: e.real.Now(),
			RefreshedAt: e.real.Now(), MessageProfilePhase: keyring.MessageProfilePhase,
		}); err != nil {
			t.Fatal(err)
		}
		check(ErrClosed)
		if ok, err := e.q.LockMessageTestGate(ctx, org); err != nil || ok {
			t.Fatalf("incompatible registration left gate open: %t, %v", ok, err)
		}
		e.register(t, "two")
		check(ErrClosed)
		if r := e.accept(ctx, rootInput("never", "create", 0, 0)); !errors.Is(r.err, ErrClosed) || r.added {
			t.Fatal("accepted before reactivation")
		}
		poll := func(want error) {
			t.Helper()
			if err := e.svc.Activate(ctx); err != nil {
				t.Fatal(err)
			}
			check(want)
		}
		e.real.Advance(keyring.LiveExpiry - time.Microsecond)
		e.register(t, "one")
		poll(ErrClosed)
		e.real.Advance(time.Microsecond)
		poll(nil)
		poll(nil)
		// On an existing installation the supporting registration
		// during backfill cannot start the editor drain prematurely.
		e.write(t, "UPDATE message_profile_upgrade SET editor_ready=false,editor_since=NULL,phase='backfill' WHERE org_id=$1", org)
		e.register(t, "one")
		poll(ErrClosed)
		e.real.Advance(keyring.LiveExpiry)
		e.write(t, "UPDATE message_profile_upgrade SET phase='active' WHERE org_id=$1", org)
		e.register(t, "one")
		poll(ErrClosed)
		e.real.Advance(keyring.LiveExpiry - time.Microsecond)
		e.register(t, "one")
		poll(ErrClosed)
		e.real.Advance(time.Microsecond)
		poll(nil)
	})
}

func TestIntegrationMessageTestActivation(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e := newEditorDB(t, server)
		ctx, org := t.Context(), e.svc.OrgID
		e.write(t, "UPDATE replicas SET message_profile_phase=2 WHERE replica_id='two'")
		// A stale lease remains after its owner and the whole drain.
		// The same lease held by a live supporting process is harmless.
		e.write(t, `INSERT INTO open_group_updates(org_id,kind,requested_at,presentation_work,leased_by,lease_until)
			VALUES($1,'organization_message_settings',$2,true,'two',$3)`, org, e.business.Now(), e.real.Now().Add(keyring.LiveExpiry+time.Minute))
		if err := keydb.New(e.pool).DeleteReplica(ctx, "two"); err != nil {
			t.Fatal(err)
		}
		e.real.Advance(keyring.LiveExpiry)
		e.register(t, "one")
		if err := e.svc.Activate(ctx); err != nil || e.svc.Ready(ctx) {
			t.Fatalf("missing lease owner: %v", err)
		}
		e.register(t, "two")
		e.write(t, `CREATE FUNCTION reject_editor_activation() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION 'abort activation'; END; $$;
			CREATE CONSTRAINT TRIGGER reject_editor_activation AFTER UPDATE ON message_profile_upgrade
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.editor_ready)
			EXECUTE FUNCTION reject_editor_activation()`)
		err := e.svc.Activate(ctx)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "P0001" || e.svc.Ready(ctx) {
			t.Fatalf("expected an aborted activation and a closed gate: %v", err)
		}
		e.write(t, "DROP TRIGGER reject_editor_activation ON message_profile_upgrade")
		// Competing polls after rollback can commit only one opening.
		var before, after int64
		const revision = "SELECT editor_claim_revision FROM message_profile_drain WHERE singleton"
		if err := e.pool.QueryRow(ctx, revision).Scan(&before); err != nil {
			t.Fatal(err)
		}
		other := *e.svc
		other.ReplicaID = func() string { return "two" }
		done := make(chan error, 1)
		go func() { done <- other.Activate(ctx) }()
		if err := errors.Join(e.svc.Activate(ctx), <-done); err != nil {
			t.Fatal(err)
		}
		if err := e.pool.QueryRow(ctx, revision).Scan(&after); err != nil || after != before+1 ||
			!e.svc.Ready(ctx) || !other.Ready(ctx) {
			t.Fatalf("competing activation revisions %d -> %d: %v", before, after, err)
		}
	})
}

func TestIntegrationMessageTestConcurrentKeys(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e := newEditorDB(t, server)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		tx := e.begin(t)
		q := dbgen.New(tx)
		session, err := e.svc.lockSession(ctx, q, e.req, e.session.PublicID)
		if err != nil {
			t.Fatal(err)
		}
		in := rootInput("same", "create", 0, 0)
		first, added, err := e.svc.acceptOperation(ctx, q, session, in)
		if err != nil || !added {
			t.Fatalf("first: new=%t, %v", added, err)
		}
		same, other := make(chan acceptedOperation, 1), make(chan acceptedOperation, 1)
		go func() { same <- e.accept(ctx, in) }()
		go func() { other <- e.accept(ctx, rootInput("another", "create", 0, 0)) }()
		for {
			var waiters int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database()
				AND wait_event_type='Lock' AND strpos(query,'LockMessageTestSession')>0`).Scan(&waiters); err != nil {
				t.Fatal(err)
			}
			if waiters == 2 {
				break
			}
			// pg_stat_activity caches a snapshot inside the holding transaction.
			if _, err := tx.Exec(ctx, "SELECT pg_stat_clear_snapshot()"); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if r := <-same; r.err != nil || r.added || r.op.ID != first.ID || r.op.State != "accepted" {
			t.Fatalf("identical repeat: new=%t id=%d state=%s, %v", r.added, r.op.ID, r.op.State, r.err)
		}
		if r := <-other; !errors.Is(r.err, ErrSlotConflict) || r.added {
			t.Fatalf("concurrent key: %v", r.err)
		}
		changed := in
		changed.requestDigest = digest("different")
		if r := e.accept(ctx, changed); !errors.Is(r.err, ErrKeyConflict) {
			t.Fatalf("different input: %v", r.err)
		}
		claims := make(chan error, 2)
		for _, owner := range []string{"one", "two"} {
			go func() {
				_, err := e.q.StartMessageTestOperation(ctx, e.claim(first, owner))
				claims <- err
			}()
		}
		a, b := <-claims, <-claims
		oneWinner := a == nil && errors.Is(b, pgx.ErrNoRows) || b == nil && errors.Is(a, pgx.ErrNoRows)
		if !oneWinner {
			t.Fatalf("claim winners: %v, %v", a, b)
		}
		if r := e.accept(ctx, in); r.err != nil || r.added || r.op.State != "started" || !r.op.StartedBy.Valid {
			t.Fatalf("started repeat: new=%t state=%s, %v", r.added, r.op.State, r.err)
		}
		e.check(t, 0, 0, 0, e.session.CreatedAt)
	})
}

func TestIntegrationMessageTestCommitFailure(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e := newEditorDB(t, server)
		ctx := t.Context()
		in := rootInput("first", "create", 0, 0)
		op := e.start(t, e.accepted(t, in))
		// The insert, root revision, activity and operation all succeeded
		// inside the transaction. Only the actual COMMIT fails.
		e.write(t, `CREATE FUNCTION reject_editor_result() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION 'refused editor result' USING ERRCODE='P0001'; END; $$;
			CREATE CONSTRAINT TRIGGER reject_editor_result AFTER UPDATE ON message_test_operations
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.state='succeeded')
			EXECUTE FUNCTION reject_editor_result()`)
		e.business.Advance(time.Minute)
		err := e.confirm(t, op, "not-committed")
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "P0001" || pe.Message != "refused editor result" {
			t.Fatalf("expected a deferred refusal at COMMIT, got %v", err)
		}
		e.write(t, "DROP TRIGGER reject_editor_result ON message_test_operations")
		e.check(t, 0, 0, 0, e.session.CreatedAt)
		e.svc.ReplicaID = func() string { return "two" }
		if r := e.accept(ctx, in); r.err != nil || r.op.State != "started" || r.op.PostID.Valid || r.added {
			t.Fatalf("after lost COMMIT: state=%s, %v", r.op.State, r.err)
		}
		finish := dbgen.FinishMessageTestOperationParams{OrgID: op.OrgID, SessionID: op.SessionID, OperationID: op.ID,
			ReplicaID: "two", Outcome: "failed", Reason: "refused", Now: e.business.Now(), RealNow: e.real.Now()}
		if _, err := e.q.FinishMessageTestOperation(ctx, finish); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("other claimant finished: %v", err)
		}
		e.real.Set(op.ClaimUntil.Time)
		finish.ReplicaID, finish.RealNow = "one", e.real.Now()
		if _, err := e.q.FinishMessageTestOperation(ctx, finish); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("late claimant finished: %v", err)
		}
		expired, err := e.q.ExpireMessageTestClaims(ctx, dbgen.ExpireMessageTestClaimsParams{
			OrgID: op.OrgID, SessionIds: []int64{op.SessionID}, Now: e.business.Now(), RealNow: e.real.Now(), IdleBefore: e.business.Now().Add(-idleTimeout),
		})
		if err != nil || len(expired) != 1 || expired[0].State != "unknown" || expired[0].PostID.Valid {
			t.Fatalf("expired %d operations: %v", len(expired), err)
		}
		if _, err := e.q.StartMessageTestOperation(ctx, e.claim(op, "two")); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("took over an unknown send: %v", err)
		}
		if r := e.accept(ctx, in); r.err != nil || r.added || r.op.State != "unknown" {
			t.Fatalf("unknown repeat: %s, %v", r.op.State, r.err)
		}
		if r := e.accept(ctx, rootInput("automatic", "create", 0, 0)); !errors.Is(r.err, ErrSlotConflict) {
			t.Fatalf("created again after unknown: %v", r.err)
		}
		replace := rootInput("replacement", "replace", 0, 0)
		replace.replaces, replace.acknowledged = op.PublicID, true
		refused := e.accepted(t, replace)
		if _, err := e.q.RefuseMessageTestOperation(ctx, dbgen.RefuseMessageTestOperationParams{
			OrgID: op.OrgID, SessionID: op.SessionID, OperationID: refused.ID, Reason: "access_denied", Now: e.business.Now(),
		}); err != nil {
			t.Fatal(err)
		}
		if r := e.accept(ctx, rootInput("after-refusal", "create", 0, 0)); !errors.Is(r.err, ErrSlotConflict) {
			t.Fatalf("refusal hid an uncertain publication: %v", r.err)
		}
		replace.key = "stale-confirmation"
		if r := e.accept(ctx, replace); !errors.Is(r.err, ErrConfirmation) {
			t.Fatalf("reused stale confirmation: %v", r.err)
		}
		e.check(t, 0, 0, 0, e.session.CreatedAt)
		replace.replaces = refused.PublicID
		retry := e.start(t, e.accepted(t, replace))
		if err := e.confirm(t, retry, "confirmed"); err != nil {
			t.Fatal(err)
		}
		e.check(t, 1, 1, 1, e.business.Now())
		if _, err := e.q.FinishMessageTestOperation(ctx, finish); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("late result replaced a newer slot: %v", err)
		}
	})
}

func TestIntegrationMessageTestSlots(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e := newEditorDB(t, server)
		ctx, org, id := t.Context(), e.svc.OrgID, e.session.ID
		variants := []Request{e.req, e.req, e.req}
		variants[0].Actor.ID++
		variants[1].Actor.Kind = "service_account"
		variants[2].EditorID += "-other"
		for _, r := range variants {
			if _, err := e.svc.lockSession(ctx, e.q, r, e.session.PublicID); !errors.Is(err, ErrSession) {
				t.Fatalf("foreign session: %v", err)
			}
		}
		in := rootInput("first", "create", 0, 0)
		pub := e.start(t, e.accepted(t, in))
		e.real.Advance(2 * time.Second)
		e.business.Advance(time.Second)
		if err := e.confirm(t, pub, "original"); err != nil {
			t.Fatal(err)
		}
		e.check(t, 1, 1, 1, e.business.Now())
		var published time.Time
		if err := e.pool.QueryRow(ctx, `SELECT published_at FROM message_test_posts WHERE org_id=$1 AND session_id=$2`,
			org, id).Scan(&published); err != nil || !published.Equal(pub.StartedAt.Time) || !published.Equal(e.business.Now().Add(-time.Second)) {
			t.Fatalf("publication at %v, started at %v: %v", published, pub.StartedAt.Time, err)
		}
		edit := rootInput("edit", "update", 1, 1)
		edit.contentDigest = digest("other text")
		update := e.start(t, e.accepted(t, edit))
		e.business.Advance(time.Second)
		if err := e.confirm(t, update, ""); err != nil {
			t.Fatal(err)
		}
		last := e.business.Now()
		e.check(t, 1, 2, 1, last)
		post, err := e.q.CurrentMessageTestPost(ctx, dbgen.CurrentMessageTestPostParams{OrgID: org, SessionID: id, Slot: "root", RootGeneration: 1})
		if err != nil || post.ID != update.PostID.Int64 || post.MessageID != "original" || post.Revision != 2 || !post.PublishedAt.Equal(published) {
			t.Fatalf("changed address on edit: %d rev %d, %v", post.ID, post.Revision, err)
		}
		e.business.Advance(time.Hour)
		if r := e.accept(ctx, in); r.err != nil || r.added || r.op.State != "succeeded" || r.op.PostID.Int64 != post.ID {
			t.Fatalf("successful repeat after edit: %s, %v", r.op.State, r.err)
		}
		edit.key = "stale"
		if r := e.accept(ctx, edit); !errors.Is(r.err, ErrSlotConflict) {
			t.Fatalf("stale edit: %v", r.err)
		}
		failed := e.start(t, e.accepted(t, rootInput("closed", "update", 1, 2)))
		if _, err := e.q.FinishMessageTestOperation(ctx, dbgen.FinishMessageTestOperationParams{
			OrgID: org, SessionID: id, OperationID: failed.ID, ReplicaID: "one", Outcome: "failed",
			Reason: "edit_window_closed", RealNow: e.real.Now(), Now: e.business.Now(),
		}); err != nil {
			t.Fatal(err)
		}
		e.check(t, 1, 2, 1, last)
		replace := rootInput("new", "replace", 1, 2)
		replace.replaces, replace.acknowledged = failed.PublicID, true
		next := e.start(t, e.accepted(t, replace))
		if err := e.confirm(t, next, "new"); err != nil {
			t.Fatal(err)
		}
		e.check(t, 2, 3, 2, e.business.Now())
		var retained bool
		if err := e.pool.QueryRow(ctx, `SELECT NOT is_current AND message_id='original' AND revision=2
			FROM message_test_posts WHERE org_id=$1 AND session_id=$2 AND id=$3`, org, id, post.ID).Scan(&retained); err != nil || !retained {
			t.Fatalf("lost old root: %v", err)
		}
		// The schema already reserves one independent slot per event.
		reply := dbgen.AcceptMessageTestOperationParams{OrgID: org, SessionID: id, PublicID: publicid.New(publicid.MessageTestOperation),
			OperationKey: "reply", RequestDigest: digest("reply"), ContentDigest: digest("event"), SourceAccess: []byte("{}"),
			AuditContext: next.AuditContext, Intent: "create", Slot: "resolved", RootGeneration: 2, Now: e.business.Now()}
		if _, err := e.q.AcceptMessageTestOperation(ctx, reply); err != nil {
			t.Fatal(err)
		}
		for slot, want := range map[string]bool{"root": true, "resolved": true, "reminder": false} {
			busy, err := e.q.MessageTestSlotBusy(ctx, dbgen.MessageTestSlotBusyParams{OrgID: org, SessionID: id, Slot: slot})
			if err != nil || busy != want {
				t.Fatalf("%s busy=%t: %v", slot, busy, err)
			}
		}
		reply.PublicID, reply.OperationKey = publicid.New(publicid.MessageTestOperation), "second-reply"
		_, err = e.q.AcceptMessageTestOperation(ctx, reply)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.ConstraintName != "message_test_operations_pending_idx" {
			t.Fatalf("expected a single in-flight event: %v", err)
		}
		for _, params := range []dbgen.MessageTestOperationByIDParams{
			{OrgID: org + 1, SessionID: id, PublicID: next.PublicID},
			{OrgID: org, SessionID: id + 1, PublicID: next.PublicID},
		} {
			if _, err := e.q.MessageTestOperationByID(ctx, params); !errors.Is(err, pgx.ErrNoRows) {
				t.Fatalf("cross-session result: %v", err)
			}
		}
		if n, err := e.svc.Prune(ctx, org, e.business.Now().Add(idleTimeout), 1); err != nil || n != 1 {
			t.Fatalf("pruning a session with replacements and previous addresses: %d, %v", n, err)
		}
		var refused int
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE org_id=$1 AND action='message_test.finished'
			AND details->>'slot'='resolved' AND details->>'state'='failed' AND details->>'reason'='unavailable'`,
			org).Scan(&refused); err != nil || refused != 1 {
			t.Fatalf("expired acceptance without a send: %d, %v", refused, err)
		}
	})
}

func TestIntegrationMessageTestPruning(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e := newEditorDB(t, server)
		ctx, org := t.Context(), e.svc.OrgID
		pub := e.start(t, e.accepted(t, rootInput("first", "create", 0, 0)))
		e.business.Advance(time.Hour)
		if err := e.confirm(t, pub, "keep-in-channel"); err != nil {
			t.Fatal(err)
		}
		last := e.business.Now()
		wake := &leader.Wakes{}
		tasks := leader.Tasks(leader.Work{
			Organizations: func(context.Context) ([]int64, error) { return []int64{org}, nil },
			Business:      e.business, ClockMoved: wake, Log: logging.New(e.log, logging.LevelInfo),
			PruneDelivery: []leader.PruneTable{{Name: "message_test_sessions",
				Delete: func(ctx context.Context, orgID int64, now time.Time, limit int32) (int64, error) {
					return e.svc.Prune(ctx, orgID, now, limit)
				}}},
		})()
		var prune leader.Task
		for _, task := range tasks {
			if task.Name == "short_lived_pruning" {
				prune = task
			}
		}
		run := func() {
			t.Helper()
			wake.Wake()
			select {
			case <-prune.Wake:
				if err := prune.Run(ctx); err != nil {
					t.Fatal(err)
				}
			default:
				t.Fatal("the development clock did not wake short-lived pruning")
			}
		}
		e.business.Advance(4*time.Hour - time.Microsecond)
		run()
		e.check(t, 1, 1, 1, last)
		tx := e.begin(t)
		if _, err := e.svc.lockSession(ctx, dbgen.New(tx), e.req, e.session.PublicID); err != nil {
			t.Fatal(err)
		}
		e.business.Advance(time.Microsecond)
		run() // Skip the locked row.
		if _, err := e.svc.lockSession(ctx, dbgen.New(tx), e.req, e.session.PublicID); !errors.Is(err, ErrSession) {
			t.Fatalf("exactly four hours: %v", err)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		if n, err := e.svc.Prune(ctx, org+1, e.business.Now(), 1); err != nil || n != 0 {
			t.Fatalf("foreign prune: %d, %v", n, err)
		}
		run()
		run()
		var remaining, targets int
		if err := e.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM message_test_sessions WHERE org_id=$1)
			+ (SELECT count(*) FROM message_test_operations WHERE org_id=$1)
			+ (SELECT count(*) FROM message_test_posts WHERE org_id=$1),
			(SELECT count(*) FROM destinations WHERE org_id=$1 AND deleted_at IS NULL)`, org).Scan(&remaining, &targets); err != nil ||
			remaining != 0 || targets != 1 || e.fake.count() != 0 {
			t.Fatalf("remaining bindings=%d destinations=%d messenger calls=%d: %v", remaining, targets, e.fake.count(), err)
		}
	})
}

func runningEditor(t *testing.T, server dbtest.Server) (*editorDB, Session) {
	t.Helper()
	e := newEditorDB(t, server)
	e.db.d.ID, e.db.d.Version, e.db.c.Version = e.session.DestinationID, e.session.DestinationVersion, e.session.ConnectionVersion
	v := e.open(t)
	session, err := e.svc.lockSession(t.Context(), e.q, e.req, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.session = session
	return e, v
}

func TestIntegrationMessageTestDispatch(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e, v := runningEditor(t, server)
		ctx := t.Context()
		e.write(t, `UPDATE api_tokens SET expires_at=$3 WHERE org_id=$1 AND id=$2`,
			e.svc.OrgID, e.req.Actor.TokenID, e.business.Now().Add(8*time.Hour))
		e.write(t, `CREATE FUNCTION deny_editor_success() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION 'refuse confirmation at commit'; END; $$;
			CREATE CONSTRAINT TRIGGER deny_editor_success AFTER UPDATE ON message_test_operations
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.state='succeeded')
			EXECUTE FUNCTION deny_editor_success()`)
		e.business.Advance(time.Minute)
		in := rootOperation("first", "create", 0, 0)
		op, err := e.svc.Run(ctx, e.req, v.ID, in, e.render)
		if err != nil || op.State != "unknown" || op.StartedAt == nil || !op.ReplacementAvailable || e.writes() != 1 {
			t.Fatalf("lost result: %+v, %v, writes=%d", op, err, e.writes())
		}
		e.check(t, 0, 0, 0, v.CreatedAt)
		e.write(t, "DROP TRIGGER deny_editor_success ON message_test_operations")
		e.svc.ReplicaID = func() string { return "two" }
		if repeat, err := e.svc.Run(ctx, e.req, v.ID, in, nil); err != nil || repeat.ID != op.ID || repeat.State != op.State {
			t.Fatalf("recorded result: %+v, %v", repeat, err)
		}
		if _, err := e.svc.Run(ctx, e.req, v.ID, rootOperation("another", "create", 0, 0), e.render); !errors.Is(err, ErrSlotConflict) || e.writes() != 1 {
			t.Fatalf("fresh key after lost result: %v, writes=%d", err, e.writes())
		}
		replacement := rootOperation("second", "replace", 0, 0)
		replacement.Replaces, replacement.Acknowledged = op.ID, true
		if got, err := e.svc.Run(ctx, e.req, v.ID, replacement, e.render); err != nil || got.State != "succeeded" || e.writes() != 2 {
			t.Fatalf("confirmed replacement: %+v, %v", got, err)
		}
		e.check(t, 1, 1, 1, e.business.Now())
		e.business.Advance(time.Minute)
		edit := rootOperation("third", "update", 1, 1)
		if got, err := e.svc.Run(ctx, e.req, v.ID, edit, e.render); err != nil || got.State != "succeeded" || e.writes() != 3 {
			t.Fatalf("update: %+v, %v", got, err)
		}
		e.check(t, 1, 2, 1, e.business.Now())
		var accepted, finished, leaked int
		if err := e.pool.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE action='message_test.accepted'),
			count(*) FILTER (WHERE action='message_test.finished'),
			count(*) FILTER (WHERE details::text LIKE '%Synthetic%' OR details::text LIKE '%'||$2::text||'%')
			FROM audit_log WHERE org_id=$1 AND resource_public_id=$3`,
			e.svc.OrgID, editorPost, e.session.DestinationPublicID).Scan(&accepted, &finished, &leaked); err != nil ||
			accepted != 3 || finished != 3 || leaked != 0 {
			t.Fatalf("audit: %d/%d content=%d, %v", accepted, finished, leaked, err)
		}
		e.business.Advance(idleTimeout - time.Microsecond)
		if got, err := e.svc.Session(ctx, e.req, v.ID); err != nil || got.RemainingSeconds != 1 || got.KnownMessageCount != 1 {
			t.Fatalf("just before expiry: %+v, %v", got, err)
		}
		e.business.Advance(time.Microsecond)
		if _, err := e.svc.Run(ctx, e.req, v.ID, edit, nil); !errors.Is(err, ErrSession) || e.writes() != 3 {
			t.Fatalf("at expiry: %v, writes=%d", err, e.writes())
		}
	})
}

// Force a committed acceptance to compete with another transaction on
// the operation row. The caller must be able to resume after the conflict.
func (e *editorDB) competingStart(t *testing.T, v Session, in Input) dbgen.MessageTestOperation {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	held := e.begin(t)
	e.svc.Interactive = editorWait{e.svc.Interactive, func() {
		tag, err := held.Exec(ctx, `SELECT id FROM message_test_operations
			WHERE org_id=$1 AND session_id=$2 AND state='accepted' FOR UPDATE`, e.svc.OrgID, e.session.ID)
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("hold the accepted row: %v, %v", tag, err)
		}
	}}
	got, err := e.svc.Run(ctx, e.req, v.ID, in, e.render)
	if err != nil || got.State != "accepted" || e.writes() != 0 {
		t.Fatalf("contended start: %+v, %v, writes=%d", got, err, e.writes())
	}
	if err := held.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	e.svc.Interactive = e.path.TestPath
	op, err := e.q.MessageTestOperationByKey(ctx, dbgen.MessageTestOperationByKeyParams{
		OrgID: e.svc.OrgID, SessionID: e.session.ID, OperationKey: in.Key})
	if err != nil || op.State != "accepted" || op.StartedAt.Valid || op.PublicID != got.ID {
		t.Fatalf("start was not rolled back: %+v, %v", op, err)
	}
	e.check(t, 0, 0, 0, v.CreatedAt)
	return op
}

func TestIntegrationMessageTestStartWait(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e, v := runningEditor(t, server)
		ctx := t.Context()
		in := rootOperation("wait", "create", 0, 0)
		op := e.competingStart(t, v, in)
		e.business.Advance(time.Minute)
		_, err := e.svc.Run(ctx, e.req, v.ID, in, e.render)
		if !errors.Is(err, messageprofiles.Denied("destinations:test")) || e.writes() != 0 {
			t.Fatalf("expired credentials at start: %v, writes=%d", err, e.writes())
		}
		e.write(t, `UPDATE api_tokens SET expires_at=$3 WHERE org_id=$1 AND id=$2`,
			e.svc.OrgID, e.req.Actor.TokenID, e.business.Now().Add(time.Hour))
		if _, err := e.svc.Run(ctx, e.req, v.ID, rootOperation("another", "create", 0, 0), e.render); !errors.Is(err, ErrSlotConflict) || e.writes() != 0 {
			t.Fatalf("a different request took the pending slot: %v, writes=%d", err, e.writes())
		}
		if got, err := e.svc.Run(ctx, e.req, v.ID, in, e.render); err != nil || got.ID != op.PublicID ||
			got.State != "succeeded" || e.writes() != 1 {
			t.Fatalf("resume authorized request: %+v, %v", got, err)
		}
	})
}

func TestIntegrationMessageTestOrphanPruning(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e, v := runningEditor(t, server)
		ctx, org := t.Context(), e.svc.OrgID
		e.req.Address = netip.MustParseAddr("192.0.2.23")
		op := e.start(t, e.competingStart(t, v, rootOperation("lost", "create", 0, 0)))
		e.write(t, `UPDATE destinations SET version=version+1, mattermost_channel_id='other' WHERE org_id=$1 AND id=$2`,
			org, e.session.DestinationID)
		e.write(t, `DELETE FROM api_token_permissions WHERE org_id=$1 AND api_token_id=$2`, org, e.req.Actor.TokenID)
		e.business.Advance(idleTimeout)
		// With real time frozen, the claim is still live. The session
		// expires first. No request or restored permission can be assumed.
		for _, want := range []int64{2, 0} {
			n, err := e.svc.Prune(ctx, org, e.business.Now(), 10)
			if err != nil || n != want || e.writes() != 0 {
				t.Fatalf("pruned %d, want %d: %v", n, want, err)
			}
			e.assertUnknown(t, op.PublicID, "root")
		}
	})
}

func (e *editorDB) assertUnknown(t *testing.T, id, slot string) {
	t.Helper()
	var total, accepted, finished int
	err := e.pool.QueryRow(t.Context(), `SELECT count(*),
		count(*) FILTER (WHERE action='message_test.accepted' AND details->>'state'='accepted'),
		count(*) FILTER (WHERE action='message_test.finished' AND details->>'state'='unknown'
		    AND details->>'reason'='outcome_unknown' AND actor_user_id=$3 AND api_token_id=$4
		    AND token_name='test' AND transport=$5 AND host(source_address)=$6 AND resource_public_id=$7
		    AND details - ARRAY['state','reason','operation_id','slot','intent'] = '{}'::jsonb
		    AND details->>'slot'=$8 AND details->>'intent'='create')
		FROM audit_log WHERE org_id=$1 AND details->>'operation_id'=$2`,
		e.svc.OrgID, id, e.req.Actor.ID, e.req.Actor.TokenID, string(e.req.Transport), e.req.Address.String(),
		e.session.DestinationPublicID, slot).Scan(&total, &accepted, &finished)
	if err != nil || total != 2 || accepted != 1 || finished != 1 {
		t.Fatalf("audit total=%d accepted=%d unknown=%d: %v", total, accepted, finished, err)
	}
}

func TestIntegrationMessageTestAuditWait(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		for _, boundary := range []string{"claim", "session"} {
			t.Run(boundary, func(t *testing.T) {
				e, v := runningEditor(t, server)
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				e.req.Address = netip.MustParseAddr("192.0.2.23")
				e.write(t, `UPDATE api_tokens SET expires_at=$3 WHERE org_id=$1 AND id=$2`,
					e.svc.OrgID, e.req.Actor.TokenID, e.business.Now().Add(8*time.Hour))
				e.write(t, `CREATE FUNCTION hold_editor_result() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN PERFORM pg_advisory_xact_lock(288,2); RETURN NEW; END; $$;
					CREATE TRIGGER hold_editor_result BEFORE INSERT ON audit_log_p197001 FOR EACH ROW
					WHEN (NEW.action='message_test.finished' AND NEW.details->>'state'='succeeded')
					EXECUTE FUNCTION hold_editor_result()`)
				e.business.Advance(10 * time.Second)
				released := e.waitForAudit(ctx, t, func() {
					if boundary == "claim" {
						e.real.Advance(time.Minute)
					} else {
						e.business.Set(v.ExpiresAt)
					}
				})
				op, err := e.svc.Run(ctx, e.req, v.ID, rootOperation("wait", "create", 0, 0), e.render)
				cancel()
				waitErr := <-released
				if err != nil || waitErr != nil || op.State != "unknown" || e.writes() != 1 {
					t.Fatalf("wait=%v, result=%+v, writes=%d: %v", waitErr, op, e.writes(), err)
				}
				e.assertUnknown(t, op.ID, "root")
				s, err := e.svc.lockBoundSession(t.Context(), e.q, e.req, v.ID)
				if err != nil || s.RootGeneration != 0 || s.RootRevision != 0 || !s.LastActivityAt.Equal(v.CreatedAt) {
					t.Fatalf("late result renewed the session: %+v, %v", s, err)
				}
				n, err := e.q.CountMessageTestPosts(t.Context(), dbgen.CountMessageTestPostsParams{OrgID: s.OrgID, SessionID: s.ID})
				if err != nil || n != 0 {
					t.Fatalf("known posts=%d, want 0: %v", n, err)
				}
			})
		}
	})
}

// Check the fake's permissions between the rolled-back PostgreSQL
// statement and the next probe. The sequence survives the rollback.
type afterStartConflict struct {
	delivery.TestPath
	e       *editorDB
	revoked bool
}

func (p *afterStartConflict) Do(ctx context.Context, subject delivery.Subject, op delivery.Op) (delivery.Outcome, error) {
	if subject.Destination == nil && !p.revoked {
		var attempted bool
		if err := p.e.pool.QueryRow(ctx, "SELECT is_called FROM editor_attempt").Scan(&attempted); err != nil {
			return delivery.Outcome{}, err
		}
		if attempted {
			p.e.fake.answer("getChatMember -1001 42", telegramPublishOnly)
			p.revoked = true
		}
	}
	return p.TestPath.Do(ctx, subject, op)
}

func (e *editorDB) telegramRoot(t *testing.T) Session {
	t.Helper()
	ctx := t.Context()
	f := telegramEditorFixture(t)
	f.svc.Pool, f.svc.Business, f.svc.Real, f.svc.ReplicaID = e.pool, e.business, e.real, e.svc.ReplicaID
	f.req.Actor, f.req.SessionID, f.req.DestinationID = e.req.Actor, e.req.SessionID, "DSAAAAAAAAAAC1"
	f.setupEditor()
	c := &f.db.c
	if err := e.pool.QueryRow(ctx, `INSERT INTO connections (org_id,public_id,type,name,
		telegram_bot_api_base_url,telegram_update_mode,bot_token_ciphertext,bot_token_key_id,
		bot_token_updated_at,limiter_limit,limiter_per_seconds,created_at,updated_at)
		VALUES ($1,'CNAAAAAAAAAAC1','telegram','tg',$2,'long_polling',$3,$4,$5,100,1,$5,$5)
		RETURNING id,version,public_id,name`, f.svc.OrgID, c.TelegramBotApiBaseUrl.String, c.BotTokenCiphertext, c.BotTokenKeyID.String,
		e.business.Now()).Scan(&c.ID, &c.Version, &c.PublicID, &c.Name); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `INSERT INTO destinations (org_id,public_id,type,name,connection_id,
		telegram_channel_id,telegram_channel_chat_id,telegram_discussion_chat_id,mentions,limiter_limit,
		limiter_per_seconds,health,created_at,updated_at)
		VALUES ($1,$2,'telegram','channel',$3,'@ops',-1001,-1002,'{}',100,1,'healthy',$4,$4)
		RETURNING id,version,public_id,name,connection_id`, f.svc.OrgID, f.req.DestinationID, c.ID, e.business.Now()).
		Scan(&f.db.d.ID, &f.db.d.Version, &f.db.d.PublicID, &f.db.d.Name, &f.db.d.ConnectionID); err != nil {
		t.Fatal(err)
	}
	e.fixture = f
	f.fake.answer("sendMessage -1001", `{"ok":true,"result":{"message_id":45,"chat":{"id":-1001}}}`)
	v := f.open(t)
	var err error
	e.session, err = e.svc.lockSession(ctx, e.q, e.req, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.Run(ctx, e.req, v.ID, rootOperation("publish", "create", 0, 0), e.render); err != nil || got.State != "succeeded" {
		t.Fatalf("publish: %+v, %v", got, err)
	}
	return v
}

func TestIntegrationMessageTestStartRights(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e := newEditorDB(t, server)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		v := e.telegramRoot(t)
		e.write(t, `CREATE SEQUENCE editor_attempt;
			CREATE FUNCTION hold_editor_claim() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN PERFORM nextval('editor_attempt'); PERFORM pg_advisory_xact_lock(288,3); RETURN NEW; END; $$;
			CREATE TRIGGER hold_editor_claim BEFORE UPDATE ON message_test_operations FOR EACH ROW
			WHEN (NEW.state='started' AND NEW.operation_key='blocked') EXECUTE FUNCTION hold_editor_claim()`)
		held := e.begin(t)
		if _, err := held.Exec(ctx, "SELECT pg_advisory_xact_lock(288,3)"); err != nil {
			t.Fatal(err)
		}
		path := &afterStartConflict{TestPath: e.path.TestPath, e: e}
		e.svc.Interactive = path
		e.business.Advance(time.Second)
		got, err := e.svc.Run(ctx, e.req, v.ID, rootOperation("blocked", "update", 1, 1), e.render)
		if err != nil || !path.revoked || got.State != "failed" || got.Reason != "unsupported" || got.StartedAt != nil {
			t.Fatalf("revocation after conflict: %+v, revoked=%t, %v", got, path.revoked, err)
		}
		if err := held.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		e.check(t, 1, 1, 1, v.CreatedAt)
		e.fake.mu.Lock()
		defer e.fake.mu.Unlock()
		for _, call := range e.fake.calls {
			if call == "editMessageText -1001" {
				t.Fatal("edited after losing permission")
			}
		}
	})
}

// Advance the requested clock only when PostgreSQL confirms the application
// is waiting for this transaction in the actual Audit log insert.
func (e *editorDB) waitForAudit(ctx context.Context, t *testing.T, advance func()) <-chan error {
	t.Helper()
	held := e.begin(t)
	if _, err := held.Exec(ctx, "SELECT pg_advisory_xact_lock(288,2)"); err != nil {
		t.Fatal(err)
	}
	released := make(chan error, 1)
	go func() {
		for {
			var waiting bool
			err := e.pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity
				WHERE datname=current_database() AND wait_event_type='Lock'
				AND $1::int4=ANY(pg_blocking_pids(pid)) AND strpos(query,'InsertAuditEntry')>0)`,
				int64(held.Conn().PgConn().PID())).Scan(&waiting)
			if err != nil || waiting {
				if waiting {
					advance()
				}
				released <- errors.Join(err, held.Rollback(ctx))
				return
			}
		}
	}()
	return released
}

func TestIntegrationMessageTestCallerExpiry(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e, v := runningEditor(t, server)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		e.write(t, `CREATE FUNCTION hold_editor_acceptance() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN PERFORM pg_advisory_xact_lock(288,2); RETURN NEW; END; $$;
			CREATE TRIGGER hold_editor_acceptance BEFORE INSERT ON audit_log_p197001 FOR EACH ROW
			WHEN (NEW.action='message_test.accepted') EXECUTE FUNCTION hold_editor_acceptance()`)
		released := e.waitForAudit(ctx, t, func() { e.real.Advance(keyring.LiveExpiry) })
		in := rootOperation("caller", "create", 0, 0)
		_, err := e.svc.Run(ctx, e.req, v.ID, in, e.render)
		cancel()
		if waitErr := <-released; waitErr != nil || !errors.Is(err, ErrClosed) || e.writes() != 0 {
			t.Fatalf("expired caller: wait=%v, writes=%d, err=%v", waitErr, e.writes(), err)
		}
		if _, err := e.q.MessageTestOperationByKey(t.Context(), dbgen.MessageTestOperationByKeyParams{
			OrgID: e.svc.OrgID, SessionID: e.session.ID, OperationKey: in.Key}); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("acceptance survived an expired caller: %v", err)
		}
		e.register(t, "one")
		if op, err := e.svc.Run(t.Context(), e.req, v.ID, in, e.render); err != nil || op.State != "succeeded" || e.writes() != 1 {
			t.Fatalf("fresh registration: state=%q, writes=%d, err=%v", op.State, e.writes(), err)
		}
	})
}

func TestIntegrationMessageTestReadAuditWait(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		for _, read := range []string{"session", "operation", "repeat"} {
			t.Run(read, func(t *testing.T) {
				e, v := runningEditor(t, server)
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				e.req.Address = netip.MustParseAddr("192.0.2.23")
				e.write(t, `UPDATE api_tokens SET expires_at=$3 WHERE org_id=$1 AND id=$2`,
					e.svc.OrgID, e.req.Actor.TokenID, e.business.Now().Add(8*time.Hour))
				in := rootOperation("orphan", "create", 0, 0)
				op := e.start(t, e.competingStart(t, v, in))
				e.real.Set(op.ClaimUntil.Time)
				e.register(t, "one")
				e.register(t, "two")
				e.write(t, `CREATE FUNCTION hold_editor_unknown() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN PERFORM pg_advisory_xact_lock(288,2); RETURN NEW; END; $$;
					CREATE TRIGGER hold_editor_unknown BEFORE INSERT ON audit_log_p197001 FOR EACH ROW
					WHEN (NEW.action='message_test.finished' AND NEW.details->>'state'='unknown')
					EXECUTE FUNCTION hold_editor_unknown()`)
				released := e.waitForAudit(ctx, t, func() { e.business.Set(v.ExpiresAt) })
				var session Session
				var result Operation
				var err error
				switch read {
				case "session":
					session, err = e.svc.Session(ctx, e.req, v.ID)
				case "operation":
					result, err = e.svc.Operation(ctx, e.req, v.ID, op.PublicID)
				case "repeat":
					result, err = e.svc.Run(ctx, e.req, v.ID, in, e.render)
				}
				cancel()
				waitErr := <-released
				if waitErr != nil || !errors.Is(err, ErrSession) || !reflect.DeepEqual(session, Session{}) || result != (Operation{}) || e.writes() != 0 {
					t.Fatalf("wait=%v, expired read returned %q/%q, writes=%d: %v", waitErr, session.ID, result.ID, e.writes(), err)
				}
				s, err := e.svc.lockBoundSession(t.Context(), e.q, e.req, v.ID)
				if err != nil || !s.LastActivityAt.Equal(v.CreatedAt) || s.RootGeneration != 0 || s.RootRevision != 0 {
					t.Fatalf("expired read changed the session: %+v, %v", s, err)
				}
				for _, want := range []int64{2, 0} {
					n, err := e.svc.Prune(t.Context(), e.svc.OrgID, e.business.Now(), 10)
					if err != nil || n != want || e.writes() != 0 {
						t.Fatalf("pruned %d, want %d, writes=%d: %v", n, want, e.writes(), err)
					}
					e.assertUnknown(t, op.PublicID, "root")
				}
			})
		}
	})
}

// Use the real draft references from opening. Tests of storage below
// provide an external result directly, without any adapter or retry.
func (e *editorDB) slot(key, slot, intent string, generation, revision int64) slotRequest {
	in := rootInput(key, intent, generation, revision)
	in.slot, in.sourceAccess = slot, e.session.SourceAccess
	in.requestDigest = digest(key + slot + intent)
	in.original = e.req.auditContext()
	return in
}

func (e *editorDB) publishRoot(t *testing.T, message string) {
	t.Helper()
	in := e.slot("publish", "root", "create", 0, 0)
	if err := e.confirm(t, e.start(t, e.accepted(t, in)), message); err != nil {
		t.Fatal(err)
	}
}

func (e *editorDB) replaceRoot(t *testing.T, previous int64, message string) {
	t.Helper()
	revision := e.current(t, "root", previous).Revision
	op := e.accepted(t, e.slot("gone"+message, "root", "update", previous, revision))
	if _, err := e.q.RefuseMessageTestOperation(t.Context(), dbgen.RefuseMessageTestOperationParams{
		OrgID: op.OrgID, SessionID: op.SessionID, OperationID: op.ID, Reason: "gone", Now: e.business.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	in := e.slot("replace"+message, "root", "replace", previous, revision)
	in.acknowledged, in.replaces = true, op.PublicID
	if err := e.confirm(t, e.start(t, e.accepted(t, in)), message); err != nil {
		t.Fatal(err)
	}
}

func (e *editorDB) startReply(t *testing.T, op dbgen.MessageTestOperation) *work {
	t.Helper()
	ctx := t.Context()
	w := &work{s: e.svc, r: e.req, id: e.session.PublicID, editor: true}
	err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if err := w.lock(ctx, tx); err != nil {
			return err
		}
		var err error
		w.reply, w.post, err = resolveReply(ctx, q, w.session, op.Slot, op.Intent, op.SlotRevision)
		if err != nil {
			return err
		}
		w.op, err = q.StartMessageTestOperation(ctx, e.claim(op, w.s.ReplicaID()))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func confirmReply(t *testing.T, w *work, message, thread string) Operation {
	t.Helper()
	out, err := w.finish(t.Context(), delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: message, ThreadRef: thread})
	if err != nil || out.State != "succeeded" || out.RootGeneration != w.op.RootGeneration ||
		out.Slot != w.op.Slot || out.SlotRevision != w.op.SlotRevision+1 {
		t.Fatalf("confirm %s: %+v, %v", w.op.Slot, out, err)
	}
	return out
}

func (e *editorDB) current(t *testing.T, slot string, generation int64) dbgen.MessageTestPost {
	t.Helper()
	post, err := e.q.CurrentMessageTestPost(t.Context(), dbgen.CurrentMessageTestPostParams{
		OrgID: e.svc.OrgID, SessionID: e.session.ID, RootGeneration: generation, Slot: slot})
	if err != nil {
		t.Fatalf("current %s: %v", slot, err)
	}
	return post
}

func TestIntegrationMessageTestReplySlots(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		ctx := t.Context()
		e, v := runningEditor(t, server)
		if r := e.accept(ctx, e.slot("empty", "resolved", "create", 0, 0)); !errors.Is(r.err, ErrRootRequired) || r.added {
			t.Fatalf("missing parent: %v", r.err)
		}
		e.publishRoot(t, "p1")
		in := e.slot("one", "resolved", "create", 1, 0)
		first := e.startReply(t, e.accepted(t, in))
		for _, conflict := range []slotRequest{
			e.slot("other", "resolved", "create", 1, 0),
			e.slot("parent", "root", "update", 1, 1),
		} {
			if r := e.accept(ctx, conflict); !errors.Is(r.err, ErrSlotConflict) || r.added {
				t.Fatalf("busy %s: %v", conflict.slot, r.err)
			}
		}
		if r := e.accept(ctx, e.slot("one", "reminder", "create", 1, 0)); !errors.Is(r.err, ErrKeyConflict) {
			t.Fatalf("changed event with same key: %v", r.err)
		}
		second := e.startReply(t, e.accepted(t, e.slot("two", "reminder", "create", 1, 0)))
		e.business.Advance(time.Second)
		other := confirmReply(t, second, "r2", "p1")
		confirmReply(t, first, "r1", "p1")
		post := e.current(t, "resolved", 1)
		for i, key := range []string{"update", "again"} {
			edit := e.startReply(t, e.accepted(t, e.slot(key, "resolved", "update", 1, int64(i+1))))
			e.business.Advance(time.Second)
			confirmReply(t, edit, "r1", "p1")
		}
		if p := e.current(t, "resolved", 1); p.ID != post.ID || p.Revision != 3 || !p.PublishedAt.Equal(post.PublishedAt) {
			t.Fatalf("changed the edit address: %+v", p)
		}
		if r := e.accept(ctx, in); r.err != nil || r.added || r.op.ID != first.op.ID || r.op.State != "succeeded" {
			t.Fatalf("original repeated after edits: %+v", r)
		}
		e.check(t, 1, 1, 3, e.business.Now())
		state, err := e.svc.Session(ctx, e.req, v.ID)
		if err != nil || state.LastOperation == nil || state.LastOperation.Slot != "root" || len(state.ReplyOperations) != 2 ||
			state.ReplyOperations[0].ID != other.ID || state.ReplyOperations[0].SlotRevision != 1 ||
			state.ReplyOperations[1].Slot != "resolved" || state.ReplyOperations[1].SlotRevision != 3 {
			t.Fatalf("wrong slot state: %+v, %v", state, err)
		}
		update := e.start(t, e.accepted(t, e.slot("edit-parent", "root", "update", 1, 1)))
		if err := e.confirm(t, update, ""); err != nil {
			t.Fatal(err)
		}
		e.check(t, 1, 2, 3, e.business.Now())
		if e.current(t, "resolved", 1).ID != post.ID || e.current(t, "reminder", 1).MessageID != "r2" {
			t.Fatal("editing a root discarded a reply")
		}
		lost := e.startReply(t, e.accepted(t, e.slot("lost", "reopened", "create", 1, 0)))
		unknown, err := lost.finish(ctx, delivery.Outcome{Kind: delivery.OutcomeUnknown})
		if err != nil || unknown.State != "unknown" || unknown.SlotRevision != 0 || !unknown.ReplacementAvailable {
			t.Fatalf("unknown creation: %+v, %v", unknown, err)
		}
		if r := e.accept(ctx, e.slot("implicit", "reopened", "create", 1, 0)); !errors.Is(r.err, ErrSlotConflict) || r.added {
			t.Fatalf("second create after unknown: %v", r.err)
		}
		e.replaceRoot(t, 1, "p2")
		state, err = e.svc.Session(ctx, e.req, v.ID)
		if err != nil || len(state.ReplyOperations) != 0 || state.RootGeneration != 2 || state.KnownMessageCount != 4 {
			t.Fatalf("new generation retained current slots: %+v, %v", state, err)
		}
		if r := e.accept(ctx, e.slot("late", "resolved", "update", 1, 3)); !errors.Is(r.err, ErrSlotConflict) {
			t.Fatalf("stale generation: %v", r.err)
		}
		fresh := e.startReply(t, e.accepted(t, e.slot("fresh", "resolved", "create", 2, 0)))
		if fresh.reply.parent != "p2" || fresh.post.ID != 0 {
			t.Fatalf("reused earlier address: %+v", fresh.reply)
		}
		confirmReply(t, fresh, "r3", "p2")
		another := e.startReply(t, e.accepted(t, e.slot("another", "reopened", "create", 2, 0)))
		confirmReply(t, another, "r4", "p2")
		late, err := lost.finish(ctx, delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "late", ThreadRef: "p1"})
		if err != nil || late.State != "unknown" || late.ReplacementAvailable || e.current(t, "reopened", 2).MessageID != "r4" {
			t.Fatalf("late answer under a new root: %+v, %v", late, err)
		}
		e.check(t, 2, 3, 6, e.business.Now())
		old, err := e.svc.Operation(ctx, e.req, v.ID, first.op.PublicID)
		if err != nil || old.RootGeneration != 1 || old.SlotRevision != 1 || old.ReplacementAvailable {
			t.Fatalf("historical operation: %+v, %v", old, err)
		}
		var retained int
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM message_test_posts WHERE org_id=$1 AND session_id=$2
			AND root_generation=1 AND NOT is_current AND removal_state='pending' AND thread_ref='p1' AND message_id IN ('r1','r2')`,
			e.svc.OrgID, e.session.ID).Scan(&retained); err != nil || retained != 2 {
			t.Fatalf("lost former replies: %d, %v", retained, err)
		}
	})
}

func TestIntegrationMessageTestReplyCopies(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e := newEditorDB(t, server)
		ctx, org, other := t.Context(), e.svc.OrgID, e.session.ConnectionID
		v := e.telegramRoot(t)
		id := e.session.ConnectionID
		// Even identical numeric IDs on the wrong Connection, channel,
		// publication or discussion cannot supply the Thread address.
		e.write(t, `INSERT INTO telegram_post_copies
			(org_id,connection_id,channel_chat_id,channel_message_id,discussion_chat_id,copy_message_id,learned_from,received_at)
			VALUES ($1,$2,-1001,45,-1003,81,'automatic_forward',$4),
			       ($1,$2,-1009,45,-1002,82,'automatic_forward',$4),
			       ($1,$2,-1001,44,-1002,83,'automatic_forward',$4),
			       ($1,$3,-1001,45,-1002,84,'automatic_forward',$4)`, org, id, other, e.business.Now())
		in := e.slot("one", "resolved", "create", 1, 0)
		if r := e.accept(ctx, in); !errors.Is(r.err, ErrThreadUnavailable) || r.added {
			t.Fatalf("used a different chat, post or Connection: %v", r.err)
		}
		e.write(t, `UPDATE telegram_post_copies SET discussion_chat_id=-1002,copy_message_id=45
			WHERE org_id=$1 AND connection_id=$2 AND channel_chat_id=-1001 AND channel_message_id=45`, org, id)
		e.business.Advance(3 * time.Second)
		for range 2 {
			state, err := e.svc.Session(ctx, e.req, v.ID)
			if err != nil || !state.LastActivityAt.Equal(v.CreatedAt) || state.KnownMessageCount != 1 ||
				state.RootRevision != 1 || len(state.ReplyOperations) != 0 {
				t.Fatalf("copy changed the session: %+v, %v", state, err)
			}
		}
		p, cp := e.current(t, "root", 1), e.current(t, "discussion_copy", 1)
		if p.ID == cp.ID || p.MessageID != "45" || cp.MessageID != p.MessageID ||
			p.InDiscussion || !cp.InDiscussion || cp.ThreadRef != text("45") {
			t.Fatalf("collapsed two addresses: %+v, %+v", p, cp)
		}
		w := e.startReply(t, e.accepted(t, in))
		if !w.reply.discussion || w.reply.parent != "45" || w.reply.thread != "45" {
			t.Fatalf("wrong discussion: %+v", w.reply)
		}
		confirmReply(t, w, "46", "45")
		e.replaceRoot(t, 1, "46")
		if r := e.accept(ctx, e.slot("second", "resolved", "create", 2, 0)); !errors.Is(r.err, ErrThreadUnavailable) {
			t.Fatalf("borrowed the previous discussion: %v", r.err)
		}
		e.replaceRoot(t, 2, "47")
		e.write(t, `INSERT INTO telegram_post_copies
			(org_id,connection_id,channel_chat_id,channel_message_id,discussion_chat_id,copy_message_id,learned_from,received_at)
			VALUES ($1,$2,-1001,46,-1002,47,'comment',$3), ($1,$2,-1001,47,-1002,48,'automatic_forward',$3)`,
			org, id, e.business.Now())
		if _, err := e.svc.Session(ctx, e.req, v.ID); err != nil {
			t.Fatal(err)
		}
		var former bool
		if err := e.pool.QueryRow(ctx, `SELECT NOT is_current AND in_discussion AND message_id='47' AND thread_ref='46'
			FROM message_test_posts WHERE org_id=$1 AND session_id=$2 AND root_generation=2 AND slot='discussion_copy'`,
			org, e.session.ID).Scan(&former); err != nil || !former {
			t.Fatalf("late copy did not stay with its own root: %v", err)
		}
		current := e.current(t, "discussion_copy", 3)
		if !current.InDiscussion || current.MessageID != "48" || current.ThreadRef != text("47") {
			t.Fatalf("late copy took over the Thread: %+v", current)
		}
		e.check(t, 3, 3, 4, e.business.Now())
	})
}

func bridgeReplyDB(t *testing.T, server dbtest.Server) *editorDB {
	t.Helper()
	e := newEditorDB(t, server)
	ctx := t.Context()
	f := newFixture(t, "bridge")
	f.svc.Pool, f.svc.Business, f.svc.Real, f.svc.ReplicaID = e.pool, e.business, e.real, e.svc.ReplicaID
	f.req.Actor, f.req.SessionID, f.req.DestinationID = e.req.Actor, e.req.SessionID, "DSAAAAAAAAAAB1"
	f.setupEditor()
	f.fake.answer("GET /v1/info", bridgeEditorInfo)
	f.fake.answer("POST /v1/channels/ops/check", `{"name":"Support"}`)
	c := &f.db.c
	if err := e.pool.QueryRow(ctx, `INSERT INTO connections (org_id,public_id,type,name,
		bridge_base_url,bridge_event_delivery,bot_token_ciphertext,bot_token_key_id,
		bot_token_updated_at,limiter_limit,limiter_per_seconds,created_at,updated_at)
		VALUES ($1,'CNAAAAAAAAAAB1','bridge','bridge',$2,'poll',$3,$4,$5,100,1,$5,$5)
		RETURNING id,version,public_id,name`, f.svc.OrgID, c.BridgeBaseUrl.String, c.BotTokenCiphertext,
		c.BotTokenKeyID.String, e.business.Now()).Scan(&c.ID, &c.Version, &c.PublicID, &c.Name); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `INSERT INTO destinations (org_id,public_id,type,name,connection_id,
		bridge_channel_id,mentions,limiter_limit,limiter_per_seconds,health,created_at,updated_at)
		VALUES ($1,$2,'bridge','bridge',$3,'ops','{}',100,1,'healthy',$4,$4)
		RETURNING id,version,public_id,name,connection_id`, f.svc.OrgID, f.req.DestinationID, c.ID, e.business.Now()).
		Scan(&f.db.d.ID, &f.db.d.Version, &f.db.d.PublicID, &f.db.d.Name, &f.db.d.ConnectionID); err != nil {
		t.Fatal(err)
	}
	e.fixture = f
	v := f.open(t)
	var err error
	e.session, err = e.svc.lockSession(ctx, e.q, e.req, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.publishRoot(t, "p")
	return e
}

func TestIntegrationMessageTestReplyBridge(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e := bridgeReplyDB(t, server)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		owner := e.begin(t)
		q := dbgen.New(owner)
		s, err := e.svc.lockSession(ctx, q, e.req, e.session.PublicID)
		if err != nil {
			t.Fatal(err)
		}
		in := e.slot("first", "reminder", "create", 1, 0)
		first, added, err := e.svc.acceptOperation(ctx, q, s, in)
		if err != nil || !added {
			t.Fatalf("first creation: %v", err)
		}
		second := e.slot("second", "resolved", "create", 1, 0)
		competing := make(chan acceptedOperation, 1)
		go func() { competing <- e.accept(ctx, second) }()
		for {
			var waiting bool
			if err := e.pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_stat_activity WHERE datname=current_database()
				AND wait_event_type='Lock' AND $1::int4=ANY(pg_blocking_pids(pid))
				AND strpos(query,'LockMessageTestSession')>0)`, int64(owner.Conn().PgConn().PID())).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting {
				break
			}
		}
		if err := owner.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if r := <-competing; r.added || !errors.Is(r.err, ErrSlotConflict) {
			t.Fatalf("competing creation: %+v", r)
		}
		w := e.startReply(t, first)
		if w.reply.thread != "" || !w.reply.bridge {
			t.Fatalf("invented first reference: %+v", w.reply)
		}
		if r := e.accept(ctx, second); r.added || !errors.Is(r.err, ErrSlotConflict) {
			t.Fatalf("second creation while started: %+v", r)
		}
		confirmReply(t, w, "r1", "t1")
		next := e.startReply(t, e.accepted(t, second))
		if next.reply.thread != "t1" {
			t.Fatalf("lost prior reference: %+v", next.reply)
		}
		confirmReply(t, next, "r2", "t2")
		edit1 := e.startReply(t, e.accepted(t, e.slot("edit1", "reminder", "update", 1, 1)))
		edit2 := e.startReply(t, e.accepted(t, e.slot("edit2", "resolved", "update", 1, 1)))
		if edit1.reply.thread != "t1" || edit2.reply.thread != "t2" {
			t.Fatalf("lost specific reply references: %+v, %+v", edit1.reply, edit2.reply)
		}
		confirmReply(t, edit2, "r2", "t2")
		confirmReply(t, edit1, "r1", "t1")
		if p := e.current(t, "root", 1); p.ThreadRef != text("t2") || p.Revision != 1 {
			t.Fatalf("edit displaced last confirmed reference: %+v", p)
		}
		e.check(t, 1, 1, 3, e.business.Now())
	})
}

func TestIntegrationMessageTestReplyCommitFailure(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		ctx := t.Context()
		e := bridgeReplyDB(t, server)
		other := e.startReply(t, e.accepted(t, e.slot("first", "reminder", "create", 1, 0)))
		confirmReply(t, other, "r1", "t1")
		initial := e.startReply(t, e.accepted(t, e.slot("second", "resolved", "create", 1, 0)))
		confirmReply(t, initial, "r2", "t2")
		edit := e.startReply(t, e.accepted(t, e.slot("edit", "resolved", "update", 1, 1)))
		failed, err := edit.finish(ctx, delivery.Outcome{Kind: delivery.OutcomeEditWindowClosed})
		if err != nil || !failed.ReplacementAvailable || failed.Reason != "edit_window_closed" {
			t.Fatalf("edit: %+v, %v", failed, err)
		}
		in := e.slot("replace", "resolved", "replace", 1, 1)
		in.replaces, in.acknowledged = failed.ID, true
		replace := e.startReply(t, e.accepted(t, in))
		e.write(t, `CREATE FUNCTION reject_reply() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION 'refuse reply at commit'; END; $$;
			CREATE CONSTRAINT TRIGGER reject_reply AFTER UPDATE ON message_test_operations
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.state='succeeded' AND NEW.slot='resolved')
			EXECUTE FUNCTION reject_reply()`)
		e.business.Advance(time.Second)
		late := delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "unconfirmed", ThreadRef: "unconfirmed-thread"}
		_, err = replace.finish(ctx, late)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Message != "refuse reply at commit" {
			t.Fatalf("wrong failure at COMMIT: %v", err)
		}
		e.write(t, "DROP TRIGGER reject_reply ON message_test_operations")
		e.check(t, 1, 1, 3, e.session.CreatedAt)
		if r := e.accept(ctx, in); r.added || r.err != nil || r.op.State != "started" || r.op.PostID.Valid {
			t.Fatalf("resumed after lost result: %+v", r)
		}
		if p := e.current(t, "root", 1); p.ThreadRef != text("t2") {
			t.Fatalf("uncommitted Thread reference: %+v", p)
		}
		if p := e.current(t, "resolved", 1); p.MessageID != "r2" || p.Revision != 1 {
			t.Fatalf("lost previous slot: %+v", p)
		}
		e.real.Set(replace.op.ClaimUntil.Time)
		e.register(t, "one")
		e.register(t, "two")
		e.svc.ReplicaID = func() string { return "two" }
		state, err := e.svc.Operation(ctx, e.req, e.session.PublicID, replace.op.PublicID)
		if err != nil || state.State != "unknown" || !state.ReplacementAvailable || !state.DuplicateRisk {
			t.Fatalf("other replica: %+v %v", state, err)
		}
		e.check(t, 1, 1, 3, e.session.CreatedAt)
		in.key, in.replaces, in.acknowledged = "retry", state.ID, false
		in.requestDigest = digest(in.key)
		if r := e.accept(ctx, in); r.added || !errors.Is(r.err, ErrConfirmation) {
			t.Fatalf("unconfirmed duplicate: %v", r.err)
		}
		in.acknowledged = true
		retry := e.startReply(t, e.accepted(t, in))
		if retry.reply.thread != "t2" {
			t.Fatalf("reused unconfirmed reference: %+v", retry.reply)
		}
		confirmReply(t, retry, "r3", "t3")
		e.svc.ReplicaID = func() string { return "one" }
		e.business.Advance(time.Second)
		out, err := replace.finish(ctx, late)
		if err != nil || out.State != "unknown" || out.ReplacementAvailable {
			t.Fatalf("late owner: %+v, %v", out, err)
		}
		if e.current(t, "resolved", 1).MessageID != "r3" || e.current(t, "reminder", 1).MessageID != "r1" ||
			e.current(t, "root", 1).ThreadRef != text("t3") {
			t.Fatal("late owner displaced a slot")
		}
		e.check(t, 1, 1, 4, e.business.Now().Add(-time.Second))
		var retained bool
		if err := e.pool.QueryRow(ctx, `SELECT NOT is_current AND thread_ref='t2' AND removal_state='pending'
			FROM message_test_posts WHERE org_id=$1 AND session_id=$2 AND message_id='r2'`,
			e.svc.OrgID, e.session.ID).Scan(&retained); err != nil || !retained {
			t.Fatalf("forgot the earlier address: %v", err)
		}
	})
}

func TestIntegrationMessageTestReplySources(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		ctx := t.Context()
		e, v := runningEditor(t, server)
		e.publishRoot(t, "p")
		org, tokenID := e.svc.OrgID, e.req.Actor.TokenID
		const permission = "alerts:read"
		e.req.Permissions = append(e.req.Permissions, permission)
		grant := func() {
			e.write(t, `INSERT INTO api_token_permissions(org_id,api_token_id,permission) VALUES ($1,$2,$3)`, org, tokenID, permission)
		}
		grant()
		var source messageprofiles.DraftAccess
		if err := json.Unmarshal(e.session.SourceAccess, &source); err != nil {
			t.Fatal(err)
		}
		source.Required = append(source.Required, permission)
		restricted, err := json.Marshal(source)
		if err != nil {
			t.Fatal(err)
		}
		original := e.slot("one", "reminder", "create", 1, 0)
		original.sourceAccess = restricted
		confirmReply(t, e.startReply(t, e.accepted(t, original)), "r1", "p")
		other := e.startReply(t, e.accepted(t, e.slot("two", "resolved", "create", 1, 0)))
		allowed := confirmReply(t, other, "r2", "p")
		failed := func(in slotRequest) string {
			t.Helper()
			op := e.accepted(t, in)
			if _, err := e.q.RefuseMessageTestOperation(ctx, dbgen.RefuseMessageTestOperationParams{
				OrgID: org, SessionID: e.session.ID, OperationID: op.ID, Reason: "unavailable", Now: e.business.Now(),
			}); err != nil {
				t.Fatal(err)
			}
			return op.PublicID
		}
		id := failed(e.slot("edit", "reminder", "update", 1, 1))
		repeat := replyOperation("edit", "reminder", "update", 1, 1)
		deny := func() {
			t.Helper()
			e.write(t, `DELETE FROM api_token_permissions WHERE org_id=$1 AND api_token_id=$2 AND permission=$3`, org, tokenID, permission)
			state, err := e.svc.Session(ctx, e.req, v.ID)
			if !errors.Is(err, messageprofiles.Denied(permission)) || !reflect.DeepEqual(state, Session{}) {
				t.Fatalf("session returned inaccessible sources: %+v, %v", state, err)
			}
			if op, err := e.svc.Operation(ctx, e.req, v.ID, id); !errors.Is(err, messageprofiles.Denied(permission)) || op != (Operation{}) {
				t.Fatalf("operation returned inaccessible source: %+v, %v", op, err)
			}
			if op, err := e.svc.Run(ctx, e.req, v.ID, repeat, nil); !errors.Is(err, messageprofiles.Denied(permission)) || op != (Operation{}) {
				t.Fatalf("duplicate returned inaccessible source: %+v, %v", op, err)
			}
			if op, err := e.svc.Operation(ctx, e.req, v.ID, allowed.ID); err != nil || op.ID != allowed.ID {
				t.Fatalf("unrelated operation: %+v, %v", op, err)
			}
			grant()
		}
		deny() // The last failure must not hide the current reply's source.
		latest := e.slot("third", "reopened", "create", 1, 0)
		latest.sourceAccess = restricted
		id = failed(latest)
		repeat = replyOperation("third", "reopened", "create", 1, 0)
		e.business.Advance(time.Second)
		confirmReply(t, e.startReply(t, e.accepted(t, e.slot("changed", "reminder", "update", 1, 1))), "r1", "p")
		deny() // Only the latest attempt of the third event needs this right.
		state, err := e.svc.Session(ctx, e.req, v.ID)
		if err != nil || len(state.ReplyOperations) != 3 || state.ReplyOperations[1].ID != id ||
			state.ReplyOperations[1].State != "failed" || state.ReplyOperations[1].SlotRevision != 0 {
			t.Fatalf("authorized read: %+v, %v", state, err)
		}
		e.check(t, 1, 1, 3, e.business.Now())
	})
}

func TestIntegrationMessageTestReplyDispatch(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		ctx := t.Context()
		e, v := runningEditor(t, server)
		e.req.Address = netip.MustParseAddr("192.0.2.29")
		if op, err := e.svc.Run(ctx, e.req, v.ID, rootOperation("root", "create", 0, 0), e.render); err != nil || op.State != "succeeded" {
			t.Fatalf("root: %+v, %v", op, err)
		}
		e.fake.answer(editorCreate, `{"id":"cdefghijklmnopqrstuvwxyzab","channel_id":"alerts","user_id":"bot-1","root_id":"`+editorPost+`"}`)
		e.write(t, `CREATE FUNCTION deny_reply_success() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION 'refuse reply confirmation'; END; $$;
			CREATE CONSTRAINT TRIGGER deny_reply_success AFTER UPDATE ON message_test_operations
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.state='succeeded' AND NEW.slot='reminder')
			EXECUTE FUNCTION deny_reply_success()`)
		e.business.Advance(time.Second)
		in := replyOperation("one", "reminder", "create", 1, 0)
		render := e.replyDraft(in.Slot)
		op, err := e.svc.Run(ctx, e.req, v.ID, in, render)
		if err != nil || op.State != "unknown" || op.StartedAt == nil || !op.ReplacementAvailable || op.SlotRevision != 0 ||
			op.Slot != in.Slot || e.callsTo(editorCreate) != 2 {
			t.Fatalf("lost reply result: %+v, %v", op, err)
		}
		e.check(t, 1, 1, 1, v.CreatedAt)
		e.assertUnknown(t, op.ID, in.Slot)
		e.write(t, "DROP TRIGGER deny_reply_success ON message_test_operations")
		e.svc.ReplicaID = func() string { return "two" }
		if got, err := e.svc.Run(ctx, e.req, v.ID, in, nil); err != nil || got.ID != op.ID || got.State != "unknown" {
			t.Fatalf("duplicate: %+v, %v", got, err)
		}
		if _, err := e.svc.Run(ctx, e.req, v.ID, replyOperation("new", in.Slot, "create", 1, 0), render); !errors.Is(err, ErrSlotConflict) {
			t.Fatalf("new key after lost result: %v", err)
		}
		replacement := replyOperation("second", in.Slot, "replace", 1, 0)
		replacement.Replaces = op.ID
		if _, err := e.svc.Run(ctx, e.req, v.ID, replacement, render); !errors.Is(err, ErrConfirmation) || e.callsTo(editorCreate) != 2 {
			t.Fatalf("unconfirmed send: %v", err)
		}
		e.replyAnswers()
		replacement.Acknowledged = true
		created, err := e.svc.Run(ctx, e.req, v.ID, replacement, render)
		if err != nil || created.State != "succeeded" || created.StartedAt == nil || created.SlotRevision != 1 || e.callsTo(editorCreate) != 3 {
			t.Fatalf("confirmed replacement: %+v, %v", created, err)
		}
		e.check(t, 1, 1, 2, e.business.Now())
		e.business.Advance(time.Second)
		last, err := e.svc.Run(ctx, e.req, v.ID, replyOperation("edit", in.Slot, "update", 1, 1), render)
		if err != nil || last.State != "succeeded" || last.RootGeneration != 1 || last.SlotRevision != 2 ||
			e.callsTo(replyPut) != 1 || e.callsTo(editorCreate) != 3 || e.callsTo(editorPut) != 0 {
			t.Fatalf("edit: %+v, %v", last, err)
		}
		p := e.current(t, in.Slot, 1)
		if p.MessageID != editorReplyID || p.ThreadRef != text(editorPost) || !p.PublishedAt.Equal(created.StartedAt.UTC()) {
			t.Fatalf("changed confirmed address or publication time: %+v", p)
		}
		activity := e.business.Now()
		e.business.Advance(time.Second)
		got, err := e.svc.Session(ctx, e.req, v.ID)
		if err != nil || len(got.ReplyOperations) != 1 || got.ReplyOperations[0].ID != last.ID ||
			got.LastOperation == nil || got.LastOperation.Slot != "root" || got.KnownMessageCount != 2 {
			t.Fatalf("session after edit: %+v, %v", got, err)
		}
		e.check(t, 1, 1, 2, activity)
		e.replaceRoot(t, 1, "another")
		for _, read := range []func() (Operation, error){
			func() (Operation, error) { return e.svc.Operation(ctx, e.req, v.ID, op.ID) },
			func() (Operation, error) { return e.svc.Run(ctx, e.req, v.ID, in, nil) },
		} {
			before, err := read()
			if err != nil || before.ID != op.ID || before.State != "unknown" || before.ReplacementAvailable ||
				before.RootGeneration != 1 || e.callsTo(editorCreate) != 3 {
				t.Fatalf("former generation: %+v, %v", before, err)
			}
		}
		e.assertUnknown(t, op.ID, in.Slot)
	})
}

func TestIntegrationMessageTestReplyPermissionWait(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		ctx := t.Context()
		e, v := runningEditor(t, server)
		e.publishRoot(t, editorPost)
		e.replyAnswers()
		const permission = "alerts:read"
		org, tokenID := e.svc.OrgID, e.req.Actor.TokenID
		grant := func() {
			e.write(t, `INSERT INTO api_token_permissions(org_id,api_token_id,permission) VALUES ($1,$2,$3)`, org, tokenID, permission)
		}
		grant()
		e.req.Permissions = append(e.req.Permissions, permission)
		in := replyOperation("protected", "resolved", "create", 1, 0)
		render := func(ctx context.Context, destination string, info json.RawMessage) (delivery.EditorRoot, messageprofiles.DraftAccess, error) {
			draft, source, err := e.replyDraft(in.Slot)(ctx, destination, info)
			source.Required = append(source.Required, permission)
			return draft, source, err
		}
		e.svc.Interactive = editorWait{e.path.TestPath, func() {
			e.write(t, `DELETE FROM api_token_permissions WHERE org_id=$1 AND api_token_id=$2 AND permission=$3`, org, tokenID, permission)
		}}
		e.business.Advance(time.Second)
		if got, err := e.svc.Run(ctx, e.req, v.ID, in, render); !errors.Is(err, messageprofiles.Denied(permission)) ||
			got != (Operation{}) || e.writes() != 0 {
			t.Fatalf("revoked permission: %+v, %v", got, err)
		}
		op, err := e.q.MessageTestOperationByKey(ctx, dbgen.MessageTestOperationByKeyParams{OrgID: org, SessionID: e.session.ID, OperationKey: in.Key})
		if err != nil || op.State != "accepted" || op.StartedAt.Valid {
			t.Fatalf("unexpected claim: %+v, %v", op, err)
		}
		e.check(t, 1, 1, 1, v.CreatedAt)
		grant()
		e.svc.Interactive = e.path.TestPath
		if got, err := e.svc.Run(ctx, e.req, v.ID, in, render); err != nil || got.ID != op.PublicID || got.State != "succeeded" || e.writes() != 1 {
			t.Fatalf("authorized continuation: %+v, %v", got, err)
		}
		e.check(t, 1, 1, 2, e.business.Now())
	})
}

type discussionHold struct{ chat string }

func (h *discussionHold) TelegramHold(_ context.Context, _ int64, chat string) (delivery.Outcome, error) {
	h.chat = chat
	return delivery.Outcome{Kind: delivery.OutcomeRetryAfter, Scope: delivery.ScopeDestination, RetryAfter: time.Minute, NotSent: true}, nil
}

func (*discussionHold) TelegramLimited(context.Context, int64, string, delivery.Outcome) (delivery.Outcome, error) {
	return delivery.Outcome{}, errQuery
}

func TestIntegrationMessageTestReplyTelegram(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e := newEditorDB(t, server)
		ctx, v := t.Context(), e.telegramRoot(t)
		in := replyOperation("reply", "reminder", "create", 1, 0)
		render := e.replyDraft(in.Slot)
		if _, err := e.svc.Run(ctx, e.req, v.ID, in, render); !errors.Is(err, ErrThreadUnavailable) || e.callsTo("sendMessage -1001") != 1 {
			t.Fatalf("without verified copy: %v", err)
		}
		e.write(t, `INSERT INTO telegram_post_copies
			(org_id,connection_id,channel_chat_id,channel_message_id,discussion_chat_id,copy_message_id,learned_from,received_at)
			VALUES ($1,$2,-1001,45,-1002,45,'automatic_forward',$3)`, e.svc.OrgID, e.session.ConnectionID, e.business.Now())
		e.business.Advance(time.Second)
		const chat = `getChat "@ops"`
		e.svc.Interactive = editorWait{e.path.TestPath, func() {
			e.fake.answer(chat, `{"ok":true,"result":{"id":-1001,"type":"channel","title":"Ops","linked_chat_id":-1003}}`)
		}}
		if _, err := e.svc.Run(ctx, e.req, v.ID, in, render); !errors.Is(err, ErrChanged) || e.callsTo("sendMessage -1002") != 0 {
			t.Fatalf("followed changed discussion: %v", err)
		}
		e.check(t, 1, 1, 1, v.CreatedAt)
		e.svc.Interactive = e.path.TestPath
		e.fake.answer(chat, `{"ok":true,"result":{"id":-1001,"type":"channel","title":"Ops","linked_chat_id":-1002}}`)
		const child = `{"ok":true,"result":{"message_id":46,"message_thread_id":45,"chat":{"id":-1002}}}`
		e.fake.answer("sendMessage -1002", child)
		e.fake.answer("editMessageText -1002", child)
		e.svc.ReplicaID = func() string { return "two" }
		if got, err := e.svc.Run(ctx, e.req, v.ID, in, render); err != nil || got.State != "succeeded" ||
			got.SlotRevision != 1 || e.callsTo("sendMessage -1002") != 1 {
			t.Fatalf("original discussion: %+v, %v", got, err)
		}
		posted := e.business.Now()
		e.business.Advance(time.Second)
		hold := &discussionHold{}
		e.svc.Holds = hold
		if got, err := e.svc.Run(ctx, e.req, v.ID, replyOperation("hold", in.Slot, "update", 1, 1), render); err != nil ||
			got.Reason != "rate_limited" || hold.chat != "-1002" || got.StartedAt != nil || e.callsTo("editMessageText -1002") != 0 {
			t.Fatalf("discussion hold: %+v, %v, chat=%s", got, err, hold.chat)
		}
		e.check(t, 1, 1, 2, posted)
		e.svc.Holds = nil
		if got, err := e.svc.Run(ctx, e.req, v.ID, replyOperation("edit", in.Slot, "update", 1, 1), render); err != nil ||
			got.State != "succeeded" || got.SlotRevision != 2 || e.callsTo("editMessageText -1002") != 1 || e.callsTo("sendMessage -1001") != 1 {
			t.Fatalf("discussion edit: %+v, %v", got, err)
		}
		p := e.current(t, in.Slot, 1)
		if p.MessageID != "46" || p.ThreadRef != text("45") || !p.InDiscussion || !p.PublishedAt.Equal(posted) {
			t.Fatalf("wrong discussion post: %+v", p)
		}
		e.check(t, 1, 1, 2, e.business.Now())
	})
}

const cleanupDelete = "DELETE /api/v4/posts/" + editorReplyID

func (e *editorDB) cleanupFixture(t *testing.T) {
	t.Helper()
	e.publishRoot(t, editorPost)
	reply := e.slot("reply", "reminder", "create", 1, 0)
	confirmReply(t, e.startReply(t, e.accepted(t, reply)), editorReplyID, editorPost)
	e.fake.answer(replyGet, childReply)
	e.fake.answer(cleanupDelete, `{"status":"OK"}`)
}

func (e *editorDB) cleanupAudit(t *testing.T, attempts, unknown int) {
	t.Helper()
	var accepted, finished, uncertain, invalid int
	err := e.pool.QueryRow(t.Context(), `SELECT
		count(*) FILTER (WHERE action='message_test.accepted'),
		count(*) FILTER (WHERE action='message_test.finished'),
		count(*) FILTER (WHERE action='message_test.finished' AND details->>'removal_state'='unknown'),
		count(*) FILTER (WHERE resource_public_id <> $2 OR NOT (details ?& ARRAY[
			'root_generation','slot_revision','operation_id','slot','state','removal_state'])
			OR details::text LIKE '%Synthetic%' OR details::text LIKE '%'||$3::text||'%'
			OR details::text LIKE '%'||$4::text||'%')
		FROM audit_log WHERE org_id=$1 AND details->>'intent'='remove'`,
		e.svc.OrgID, e.session.DestinationPublicID, editorReplyID, editorPost).Scan(&accepted, &finished, &uncertain, &invalid)
	if err != nil || accepted != attempts || finished != attempts || uncertain != unknown || invalid != 0 {
		t.Fatalf("cleanup audit: %d/%d unknown=%d invalid=%d, %v", accepted, finished, uncertain, invalid, err)
	}
}

func TestIntegrationMessageTestCleanupGenerations(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e, v := runningEditor(t, server)
		ctx := t.Context()
		e.cleanupFixture(t)
		// Replace an address in the same slot before replacing its root.
		gone := e.accepted(t, e.slot("gone", "reminder", "update", 1, 1))
		if _, err := e.q.RefuseMessageTestOperation(ctx, dbgen.RefuseMessageTestOperationParams{
			OrgID: gone.OrgID, SessionID: gone.SessionID, OperationID: gone.ID, Reason: "gone", Now: e.business.Now(),
		}); err != nil {
			t.Fatal(err)
		}
		const (
			replacement = "cdefghijklmnopqrstuvwxyzab"
			parent      = "defghijklmnopqrstuvwxyzabc"
			child       = "efghijklmnopqrstuvwxyzabcd"
			get         = "GET /api/v4/posts/"
			remove      = "DELETE /api/v4/posts/"
		)
		in := e.slot("replace", "reminder", "replace", 1, 1)
		in.acknowledged, in.replaces = true, gone.PublicID
		confirmReply(t, e.startReply(t, e.accepted(t, in)), replacement, editorPost)
		e.fake.answer(get+replacement, `{"id":"`+replacement+`","user_id":"bot-1","channel_id":"alerts","root_id":"`+editorPost+`"}`)
		e.fake.answer(remove+replacement, "") // Only this reply is refused.
		e.replaceRoot(t, 1, parent)
		e.fake.answer(get+parent, `{"id":"`+parent+`","user_id":"bot-1","channel_id":"alerts"}`)
		next := e.slot("new", "reminder", "create", 2, 0)
		published := confirmReply(t, e.startReply(t, e.accepted(t, next)), child, parent)
		e.fake.answer(get+child, `{"id":"`+child+`","user_id":"bot-1","channel_id":"alerts","root_id":"`+parent+`"}`)
		e.fake.answer(remove+child, `{"status":"OK"}`)
		e.business.Advance(time.Second)
		revision := e.readRevision(t, v.ID)
		got, err := e.svc.Cleanup(ctx, e.req, v.ID, "manual", revision)
		if err != nil || got.RemainingCount != 3 || got.UnlocatedCount != 0 || len(got.Items) != 5 ||
			got.Items[0].Current || got.Items[0].State != "removed" || got.Items[0].SlotRevision != 1 ||
			got.Items[1].State != "inaccessible" || got.Items[1].SlotRevision != 2 || got.Items[1].RootGeneration != 1 ||
			!got.Items[2].Current || got.Items[2].State != "removed" || got.Items[2].RootGeneration != 2 ||
			got.Items[3].State != "unsupported" || got.Items[3].Current || got.Items[4].State != "unsupported" || !got.Items[4].Current {
			t.Fatalf("partial cleanup: %+v, %v", got, err)
		}
		e.cleanupAudit(t, 5, 0)
		first := e.business.Now()
		e.business.Advance(time.Second)
		e.fake.answer(remove+replacement, `{"status":"OK"}`)
		if again, err := e.svc.Cleanup(ctx, e.req, v.ID, "manual", revision); err != nil || !reflect.DeepEqual(again, got) {
			t.Fatalf("replayed cleanup: %+v, %v", again, err)
		}
		view, err := e.svc.Session(ctx, e.req, v.ID)
		if err != nil || view.Cleanup == nil || !reflect.DeepEqual(*view.Cleanup, got) ||
			view.LastOperation == nil || view.LastOperation.Intent != "replace" || len(view.ReplyOperations) != 1 ||
			view.ReplyOperations[0].ID != published.ID || !view.LastActivityAt.Equal(first) {
			t.Fatalf("read changed history: %+v, %v", view, err)
		}
		e.check(t, 2, 2, 3, first)
		e.cleanupAudit(t, 5, 0)
		again, err := e.svc.Cleanup(ctx, e.req, v.ID, "retry", view.CleanupRevision)
		if err != nil || again.RemainingCount != 2 || len(again.Items) != 5 || again.Items[1].State != "removed" ||
			e.callsTo(cleanupDelete) != 1 || e.callsTo(remove+replacement) != 2 || e.callsTo(remove+child) != 1 ||
			e.callsTo(remove+parent) != 0 || e.callsTo(remove+editorPost) != 0 {
			t.Fatalf("retry removed the wrong address: %+v, %v", again, err)
		}
		e.cleanupAudit(t, 8, 0)
		e.check(t, 2, 2, 2, e.business.Now())
	})
}

// Pause after the messenger response while the committed claim is still
// visible. No connection or session lock may block the other replica.
type cleanupResponse struct {
	delivery.TestPath
	received func()
}

func (p cleanupResponse) Do(ctx context.Context, s delivery.Subject, op delivery.Op) (delivery.Outcome, error) {
	out, err := p.TestPath.Do(ctx, s, op)
	if s.Destination != nil && out.Kind == delivery.OutcomeOK && !out.NotSent {
		p.received()
	}
	return out, err
}

func TestIntegrationMessageTestCleanupConcurrent(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e, v := runningEditor(t, server)
		e.cleanupFixture(t)
		revision := e.readRevision(t, v.ID)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		second := *e.svc
		second.ReplicaID = func() string { return "two" }
		observed := 0
		e.svc.Interactive = cleanupResponse{e.path.TestPath, func() {
			observed++
			repeat, err := second.Cleanup(ctx, e.req, v.ID, "clean", revision)
			if err != nil || len(repeat.Items) != 2 || repeat.Items[0].State != "started" ||
				repeat.Items[1].State != "pending" || e.callsTo(cleanupDelete) != 1 {
				t.Fatalf("competing call: %+v, %v", repeat, err)
			}
			if _, err := second.Cleanup(ctx, e.req, v.ID, "other", revision); !errors.Is(err, ErrSlotConflict) {
				t.Fatalf("new key during cleanup: %v", err)
			}
			edit := rootOperation("edit", "update", 1, 1)
			if _, err := second.Run(ctx, e.req, v.ID, edit, e.render); !errors.Is(err, ErrSlotConflict) || e.writes() != 0 {
				t.Fatalf("concurrent edit: %v", err)
			}
		}}
		got, err := e.svc.Cleanup(ctx, e.req, v.ID, "clean", revision)
		if err != nil || observed != 1 || got.RemainingCount != 1 || len(got.Items) != 2 ||
			got.Items[0].State != "removed" || got.Items[1].State != "unsupported" || e.callsTo(cleanupDelete) != 1 {
			t.Fatalf("attempts=%d result=%+v, %v", observed, got, err)
		}
		e.cleanupAudit(t, 2, 0)
	})
}

func TestIntegrationMessageTestCleanupLostResult(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		for _, failure := range []string{"commit", "claim", "session"} {
			t.Run(failure, func(t *testing.T) {
				e, v := runningEditor(t, server)
				e.cleanupFixture(t)
				revision := e.readRevision(t, v.ID)
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				e.write(t, `UPDATE api_tokens SET expires_at=$3 WHERE org_id=$1 AND id=$2`,
					e.svc.OrgID, e.req.Actor.TokenID, e.business.Now().Add(8*time.Hour))
				var released <-chan error
				if failure == "commit" {
					e.write(t, `CREATE FUNCTION deny_cleanup_result() RETURNS trigger LANGUAGE plpgsql AS $$
						BEGIN RAISE EXCEPTION 'refuse cleanup result at commit'; END; $$;
						CREATE CONSTRAINT TRIGGER deny_cleanup_result AFTER UPDATE ON message_test_operations
						DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.state='succeeded' AND NEW.intent='remove')
						EXECUTE FUNCTION deny_cleanup_result()`)
				} else {
					e.write(t, `CREATE FUNCTION hold_cleanup_result() RETURNS trigger LANGUAGE plpgsql AS $$
						BEGIN PERFORM pg_advisory_xact_lock(288,2); RETURN NEW; END; $$;
						CREATE TRIGGER hold_cleanup_result BEFORE INSERT ON audit_log_p197001 FOR EACH ROW
						WHEN (NEW.action='message_test.finished' AND NEW.details->>'state'='succeeded' AND NEW.details->>'intent'='remove')
						EXECUTE FUNCTION hold_cleanup_result()`)
					released = e.waitForAudit(ctx, t, func() {
						if failure == "claim" {
							e.real.Advance(time.Minute)
						} else {
							e.business.Set(v.ExpiresAt)
						}
					})
				}
				e.business.Advance(time.Second)
				got, err := e.svc.Cleanup(ctx, e.req, v.ID, "clean", revision)
				cancel()
				if released != nil {
					if waitErr := <-released; waitErr != nil {
						t.Fatalf("did not observe the result INSERT: %v (%v)", waitErr, err)
					}
				}
				ctx = t.Context()
				s, lockErr := e.svc.lockBoundSession(ctx, e.q, e.req, v.ID)
				if lockErr != nil || !s.LastActivityAt.Equal(v.CreatedAt) || e.callsTo(cleanupDelete) != 1 ||
					e.current(t, "reminder", 1).RemovalState != "unknown" {
					t.Fatalf("late result changed activity or address: %v, %v", lockErr, err)
				}
				if failure == "session" {
					if !errors.Is(err, ErrSession) || !reflect.DeepEqual(got, Cleanup{}) {
						t.Fatalf("expired response: %+v, %v", got, err)
					}
					for range 2 {
						if _, err := e.svc.Prune(ctx, e.svc.OrgID, e.business.Now(), 10); err != nil {
							t.Fatal(err)
						}
					}
					e.cleanupAudit(t, 1, 1)
				} else {
					if err != nil || got.RemainingCount != 2 || len(got.Items) != 2 || got.Items[0].State != "unknown" {
						t.Fatalf("lost result: %+v, %v", got, err)
					}
					e.svc.ReplicaID = func() string { return "two" }
					if again, err := e.svc.Cleanup(ctx, e.req, v.ID, "clean", revision); err != nil || !reflect.DeepEqual(again, got) {
						t.Fatalf("duplicate after loss: %+v, %v", again, err)
					}
					view, err := e.svc.Session(ctx, e.req, v.ID)
					if err != nil || view.Cleanup == nil || !reflect.DeepEqual(*view.Cleanup, got) {
						t.Fatalf("other replica: %+v, %v", view, err)
					}
					e.check(t, 1, 1, 2, v.CreatedAt)
					e.cleanupAudit(t, 2, 1)
				}
				if e.callsTo(cleanupDelete) != 1 {
					t.Fatal("lost result dispatched another DELETE")
				}
			})
		}
	})
}

func TestIntegrationMessageTestCleanupAccess(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e, v := runningEditor(t, server)
		ctx := t.Context()
		e.publishRoot(t, editorPost)
		org, tokenID := e.svc.OrgID, e.req.Actor.TokenID
		const permission = "alerts:read"
		e.req.Permissions = append(e.req.Permissions, permission)
		grant := func() {
			e.write(t, `INSERT INTO api_token_permissions(org_id,api_token_id,permission) VALUES ($1,$2,$3)`, org, tokenID, permission)
		}
		revoke := func() {
			e.write(t, `DELETE FROM api_token_permissions WHERE org_id=$1 AND api_token_id=$2 AND permission=$3`, org, tokenID, permission)
		}
		grant()
		var source messageprofiles.DraftAccess
		if err := json.Unmarshal(e.session.SourceAccess, &source); err != nil {
			t.Fatal(err)
		}
		source.Required = append(source.Required, permission)
		original := e.slot("reply", "reminder", "create", 1, 0)
		var err error
		original.sourceAccess, err = json.Marshal(source)
		if err != nil {
			t.Fatal(err)
		}
		confirmReply(t, e.startReply(t, e.accepted(t, original)), editorReplyID, editorPost)
		e.fake.answer(replyGet, childReply)
		e.fake.answer(cleanupDelete, `{"status":"OK"}`)
		// Only the previous generation's reply needs alerts:read.
		e.replaceRoot(t, 1, "cdefghijklmnopqrstuvwxyzab")
		revision := e.readRevision(t, v.ID)
		e.svc.Interactive = editorWait{e.path.TestPath, revoke}
		if _, err := e.svc.Cleanup(ctx, e.req, v.ID, "clean", revision); !errors.Is(err, messageprofiles.Denied(permission)) ||
			e.callsTo(cleanupDelete) != 0 {
			t.Fatalf("permission revoked in limiter: %v", err)
		}
		e.svc.Interactive = e.path.TestPath
		if view, err := e.svc.Session(ctx, e.req, v.ID); !errors.Is(err, messageprofiles.Denied(permission)) ||
			!reflect.DeepEqual(view, Session{}) {
			t.Fatalf("read historical source: %+v, %v", view, err)
		}
		if _, err := e.svc.Cleanup(ctx, e.req, v.ID, "clean", revision); !errors.Is(err, messageprofiles.Denied(permission)) {
			t.Fatalf("resumed without permission: %v", err)
		}
		grant()
		foreign := e.req
		foreign.EditorID = "another"
		if _, err := e.svc.Cleanup(ctx, foreign, v.ID, "clean", revision); !errors.Is(err, ErrSession) {
			t.Fatalf("another editor: %v", err)
		}
		view, err := e.svc.Session(ctx, e.req, v.ID)
		if err != nil || view.Cleanup == nil || len(view.Cleanup.Items) != 3 || view.Cleanup.Items[0].State != "accepted" {
			t.Fatalf("original acceptance: %+v, %v", view, err)
		}
		got, err := e.svc.Cleanup(ctx, e.req, v.ID, "clean", revision)
		if err != nil || got.RemainingCount != 2 || len(got.Items) != 3 || got.Items[0].State != "removed" ||
			got.Items[1].State != "pending" || got.Items[2].State != "pending" || e.callsTo(cleanupDelete) != 1 {
			t.Fatalf("authorized repeat selected new addresses: %+v, %v", got, err)
		}
		e.cleanupAudit(t, 1, 0)
	})
}

func TestIntegrationMessageTestCleanupTelegram(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e := newEditorDB(t, server)
		ctx, v := t.Context(), e.telegramRoot(t)
		revision := e.readRevision(t, v.ID)
		const copyCall, postCall = "deleteMessage -1002", "deleteMessage -1001"
		if got, err := e.svc.Cleanup(ctx, e.req, v.ID, "missing", revision); err != nil || got.RemainingCount != 1 ||
			len(got.Items) != 1 || got.Items[0].State != "pending" || e.callsTo(postCall) != 0 {
			t.Fatalf("missing discussion copy: %+v, %v", got, err)
		}
		e.cleanupAudit(t, 0, 0)
		e.write(t, `INSERT INTO telegram_post_copies
			(org_id,connection_id,channel_chat_id,channel_message_id,discussion_chat_id,copy_message_id,learned_from,received_at)
			VALUES ($1,$2,-1001,45,-1002,45,'automatic_forward',$3)`, e.svc.OrgID, e.session.ConnectionID, e.business.Now())
		e.business.Advance(time.Second)
		if _, err := e.svc.Cleanup(ctx, e.req, v.ID, "missing", revision); !errors.Is(err, ErrSlotConflict) ||
			e.callsTo(postCall) != 0 || e.callsTo(copyCall) != 0 {
			t.Fatalf("empty selection picked up a later copy: %v", err)
		}
		e.cleanupAudit(t, 0, 0)
		withCopy := e.readRevision(t, v.ID)
		if withCopy == revision {
			t.Fatal("discussion copy did not change the cleanup revision")
		}
		revision = withCopy
		if got, err := e.svc.Cleanup(ctx, e.req, v.ID, "denied", revision); err != nil || got.RemainingCount != 2 ||
			len(got.Items) != 2 || !got.Items[0].DiscussionCopy || got.Items[0].State != "inaccessible" ||
			got.Items[1].State != "pending" || e.callsTo(postCall) != 0 || e.callsTo(copyCall) != 0 {
			t.Fatalf("copy without deletion rights: %+v, %v", got, err)
		}
		e.cleanupAudit(t, 1, 0)
		e.check(t, 1, 1, 1, v.CreatedAt)
		const chat = `getChat "@ops"`
		e.fake.answer("getChatMember -1002 42", `{"ok":true,"result":{"status":"administrator","can_delete_messages":true}}`)
		e.svc.Interactive = editorWait{e.path.TestPath, func() {
			e.fake.answer(chat, `{"ok":true,"result":{"id":-1001,"type":"channel","title":"Ops","linked_chat_id":-1003}}`)
		}}
		if _, err := e.svc.Cleanup(ctx, e.req, v.ID, "copy", revision); !errors.Is(err, ErrChanged) ||
			e.callsTo(copyCall) != 0 || e.callsTo(postCall) != 0 {
			t.Fatalf("followed changed discussion: %v", err)
		}
		e.svc.Interactive = e.path.TestPath
		e.fake.answer(chat, `{"ok":true,"result":{"id":-1001,"type":"channel","title":"Ops","linked_chat_id":-1002}}`)
		e.fake.answer(copyCall, `{"ok":true,"result":true}`)
		e.fake.answer(postCall, `{"ok":true,"result":true}`)
		got, err := e.svc.Cleanup(ctx, e.req, v.ID, "copy", revision)
		if err != nil || got.RemainingCount != 1 || len(got.Items) != 2 || got.Items[0].State != "removed" ||
			got.Items[1].State != "pending" || e.callsTo(copyCall) != 1 || e.callsTo(postCall) != 0 {
			t.Fatalf("copy and publication with equal IDs: %+v, %v", got, err)
		}
		e.business.Advance(time.Second)
		got, err = e.svc.Cleanup(ctx, e.req, v.ID, "publication", revision)
		if err != nil || got.RemainingCount != 0 || len(got.Items) != 2 || got.Items[1].State != "removed" ||
			e.callsTo(copyCall) != 1 || e.callsTo(postCall) != 1 {
			t.Fatalf("publication after copy: %+v, %v", got, err)
		}
		e.cleanupAudit(t, 3, 0)
		e.check(t, 1, 1, 0, e.business.Now())
	})
}

func TestIntegrationMessageTestCleanupNoRenewal(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		for _, state := range []string{"absent", "removed_or_absent"} {
			t.Run(state, func(t *testing.T) {
				var e *editorDB
				var endpoint string
				if state == "absent" {
					e, _ = runningEditor(t, server)
					e.publishRoot(t, editorPost)
					endpoint = editorGet
					e.fake.status(endpoint, 404)
				} else {
					e = bridgeReplyDB(t, server)
					e.fake.answer("GET /v1/info", bridgeEditorPrefix+
						`"capabilities":{"delete":{"max_age_seconds":null}},"limits":{"max_body_length":1000,"edit_max_age_seconds":600}}`)
					endpoint = "DELETE /v1/messages/p"
					e.fake.status(endpoint, 204)
				}
				e.business.Advance(time.Second)
				revision := e.readRevision(t, e.session.PublicID)
				for _, key := range []string{"manual", "manual", "again"} {
					got, err := e.svc.Cleanup(t.Context(), e.req, e.session.PublicID, key, revision)
					if err != nil || got.RemainingCount != 0 || len(got.Items) != 1 || got.Items[0].State != state ||
						e.callsTo(endpoint) != 1 || e.callsTo("DELETE /api/v4/posts/"+editorPost) != 0 {
						t.Fatalf("expected %s once: %+v, %v", state, got, err)
					}
					e.check(t, 1, 1, 0, e.session.CreatedAt)
				}
				e.cleanupAudit(t, 1, 0)
			})
		}
	})
}

func TestIntegrationMessageTestCleanupUnlocated(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e := bridgeReplyDB(t, server)
		ctx := t.Context()
		e.fake.answer("GET /v1/info", bridgeEditorPrefix+
			`"capabilities":{"delete":{"max_age_seconds":null}},"limits":{"max_body_length":1000,"edit_max_age_seconds":600}}`)
		revision := e.readRevision(t, e.session.PublicID)
		w := e.startReply(t, e.accepted(t, e.slot("unknown", "reminder", "create", 1, 0)))
		if op, err := w.finish(ctx, delivery.Outcome{Kind: delivery.OutcomeUnknown}); err != nil || op.State != "unknown" {
			t.Fatalf("lost reply: %+v, %v", op, err)
		}
		e.business.Advance(time.Second)
		if e.readRevision(t, e.session.PublicID) != revision {
			t.Fatal("an unlocated reply changed the confirmed address set")
		}
		if got, err := e.svc.Cleanup(ctx, e.req, e.session.PublicID, "manual", revision); err != nil || got.UnlocatedCount != 1 ||
			got.RemainingCount != 1 || len(got.Items) != 1 || got.Items[0].State != "pending" ||
			e.callsTo("DELETE /v1/messages/p") != 0 {
			t.Fatalf("unlocated child selected a parent: %+v, %v", got, err)
		}
		e.cleanupAudit(t, 0, 0)
		e.check(t, 1, 1, 1, e.session.CreatedAt)
	})
}

func TestIntegrationMessageTestCleanupRevision(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e, v := runningEditor(t, server)
		ctx := t.Context()
		empty := v.CleanupRevision
		if e.readRevision(t, v.ID) != empty {
			t.Fatal("initial revision changed on read")
		}
		checkEmpty := func(unknown int64) {
			t.Helper()
			got, err := e.svc.Cleanup(ctx, e.req, v.ID, "empty", empty)
			if err != nil || got.UnlocatedCount != unknown || got.RemainingCount != 0 || len(got.Items) != 0 {
				t.Fatalf("empty cleanup with %d uncertain publications: %+v, %v", unknown, got, err)
			}
		}
		checkEmpty(0)
		lost := e.start(t, e.accepted(t, e.slot("lost", "root", "create", 0, 0)))
		w := work{s: e.svc, r: e.req, id: v.ID, op: lost}
		if op, err := w.finish(ctx, delivery.Outcome{Kind: delivery.OutcomeUnknown}); err != nil || op.State != "unknown" {
			t.Fatalf("lost root: %+v, %v", op, err)
		}
		checkEmpty(1)
		in := e.slot("replace", "root", "replace", 0, 0)
		in.acknowledged, in.replaces = true, lost.PublicID
		if err := e.confirm(t, e.start(t, e.accepted(t, in)), editorPost); err != nil {
			t.Fatal(err)
		}
		stale := func(key, revision string) {
			t.Helper()
			if _, err := e.svc.Cleanup(ctx, e.req, v.ID, key, revision); !errors.Is(err, ErrSlotConflict) ||
				e.callsTo(editorGet) != 0 || e.callsTo(replyGet) != 0 || e.callsTo(cleanupDelete) != 0 {
				t.Fatalf("used stale selection %s: %v", key, err)
			}
			e.cleanupAudit(t, 0, 0)
		}
		stale("empty", empty)
		root := e.readRevision(t, v.ID)
		reply := e.slot("reply", "reminder", "create", 1, 0)
		confirmReply(t, e.startReply(t, e.accepted(t, reply)), editorReplyID, editorPost)
		stale("before-reply", root)
		old := e.readRevision(t, v.ID)
		edited := e.slot("edit", "reminder", "update", 1, 1)
		confirmReply(t, e.startReply(t, e.accepted(t, edited)), editorReplyID, editorPost)
		stale("before-edit", old)
		e.fake.answer(replyGet, childReply)
		e.fake.answer(cleanupDelete, `{"status":"OK"}`)
		got, err := e.svc.Cleanup(ctx, e.req, v.ID, "new", e.readRevision(t, v.ID))
		if err != nil || got.UnlocatedCount != 1 || len(got.Items) != 2 || got.Items[0].SlotRevision != 2 ||
			got.Items[0].State != "removed" || e.callsTo(cleanupDelete) != 1 {
			t.Fatalf("confirmed edited reply: %+v, %v", got, err)
		}
		e.cleanupAudit(t, 2, 0)
	})
}

func TestIntegrationMessageTestCleanupLateCopy(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		for _, when := range []string{"accepted", "started"} {
			t.Run(when, func(t *testing.T) {
				e := newEditorDB(t, server)
				ctx, v := t.Context(), e.telegramRoot(t)
				e.replaceRoot(t, 1, "46")
				addCopy := func(id int64) {
					e.write(t, `INSERT INTO telegram_post_copies
						(org_id,connection_id,channel_chat_id,channel_message_id,discussion_chat_id,copy_message_id,learned_from,received_at)
						VALUES ($1,$2,-1001,$3,-1002,$3,'automatic_forward',$4)`, e.svc.OrgID, e.session.ConnectionID, id, e.business.Now())
				}
				addCopy(46)
				const copyCall, postCall = "deleteMessage -1002", "deleteMessage -1001"
				e.fake.answer("getChatMember -1002 42", `{"ok":true,"result":{"status":"administrator","can_delete_messages":true}}`)
				e.fake.answer(copyCall, `{"ok":true,"result":true}`)
				original := e.readRevision(t, v.ID)
				if when == "accepted" {
					const chat = `getChat "@ops"`
					e.svc.Interactive = editorWait{e.path.TestPath, func() {
						e.fake.answer(chat, `{"ok":true,"result":{"id":-1001,"type":"channel","title":"Ops","linked_chat_id":-1003}}`)
					}}
					if _, err := e.svc.Cleanup(ctx, e.req, v.ID, "manual", original); !errors.Is(err, ErrChanged) {
						t.Fatalf("expected a pending acceptance: %v", err)
					}
					e.svc.Interactive = e.path.TestPath
					e.fake.answer(chat, `{"ok":true,"result":{"id":-1001,"type":"channel","title":"Ops","linked_chat_id":-1002}}`)
					addCopy(45)
					e.svc.ReplicaID = func() string { return "two" }
					current := e.readRevision(t, v.ID)
					if _, err := e.svc.Cleanup(ctx, e.req, v.ID, "manual", current); !errors.Is(err, ErrKeyConflict) ||
						current == original || e.callsTo(copyCall) != 0 {
						t.Fatalf("accepted key with different input: %v", err)
					}
				} else {
					e.svc.Interactive = cleanupResponse{e.path.TestPath, func() { addCopy(45) }}
				}
				got, err := e.svc.Cleanup(ctx, e.req, v.ID, "manual", original)
				if err != nil || len(got.Items) != 4 || got.RemainingCount != 3 ||
					!got.Items[0].DiscussionCopy || got.Items[0].Current || got.Items[0].State != "pending" ||
					!got.Items[1].DiscussionCopy || !got.Items[1].Current || got.Items[1].State != "removed" ||
					got.Items[2].State != "pending" || got.Items[3].State != "pending" {
					t.Fatalf("new address entered the original cleanup: %+v, %v", got, err)
				}
				e.svc.Interactive = e.path.TestPath
				if again, err := e.svc.Cleanup(ctx, e.req, v.ID, "manual", original); err != nil || !reflect.DeepEqual(got, again) ||
					e.callsTo(copyCall) != 1 || e.callsTo(postCall) != 0 {
					t.Fatalf("repeat after late copy: %+v, %v", again, err)
				}
				e.cleanupAudit(t, 1, 0)
			})
		}
	})
}

func TestIntegrationMessageTestCleanupUnknownEdits(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		for _, slot := range []string{"root", "reminder"} {
			for _, outcome := range []string{"uncertain", "superseded"} {
				t.Run(slot+"/"+outcome, func(t *testing.T) {
					e := bridgeReplyDB(t, server)
					e.cleanupUnknownEdits(t, slot, outcome == "superseded")
				})
			}
		}
	})
}

func (e *editorDB) cleanupUnknownEdits(t *testing.T, slot string, supersede bool) {
	t.Helper()
	ctx, id, org := t.Context(), e.session.PublicID, e.svc.OrgID
	const (
		permission  = "alerts:read"
		rootDelete  = "DELETE /v1/messages/p"
		replyDelete = "DELETE /v1/messages/r"
	)
	e.req.Permissions = append(e.req.Permissions, permission)
	grant := func() {
		e.write(t, `INSERT INTO api_token_permissions(org_id,api_token_id,permission) VALUES ($1,$2,$3)`, org, e.req.Actor.TokenID, permission)
	}
	revoke := func() {
		e.write(t, `DELETE FROM api_token_permissions WHERE org_id=$1 AND api_token_id=$2 AND permission=$3`, org, e.req.Actor.TokenID, permission)
	}
	grant()
	e.fake.answer("GET /v1/info", bridgeEditorPrefix+
		`"capabilities":{"edit_thread_replies":true,"delete":{"max_age_seconds":null}},"limits":{"max_body_length":1000,"edit_max_age_seconds":600}}`)
	e.fake.status(rootDelete, 204)
	e.fake.status(replyDelete, 204)
	edit, target, posts := "PATCH /v1/messages/p", rootDelete, 1
	render := e.render
	if slot != "root" {
		confirmReply(t, e.startReply(t, e.accepted(t, e.slot("reply", slot, "create", 1, 0))), "r", "thread")
		edit, target, posts = "PATCH /v1/thread-replies/r", replyDelete, 2
		render = e.replyDraft(slot)
	}
	original := e.current(t, slot, 1)
	revision := e.readRevision(t, id)
	protected := func(ctx context.Context, destination string, info json.RawMessage) (delivery.EditorRoot, messageprofiles.DraftAccess, error) {
		draft, access, err := render(ctx, destination, info)
		access.Required = append(access.Required, permission)
		return draft, access, err
	}
	// Both PATCH requests reach the messenger without a usable receipt.
	// The second uses the example again. It cannot displace the first
	// edit's permission requirement until a later write is confirmed.
	e.fake.answer(edit, `{}`)
	for i, editSource := range []struct {
		key    string
		render Render
	}{{"protected", protected}, {"example", render}} {
		in := replyOperation(editSource.key, slot, "update", 1, 1)
		op, err := e.svc.Run(ctx, e.req, id, in, editSource.render)
		if err != nil || op.State != "unknown" || op.SlotRevision != 1 || e.callsTo(edit) != i+1 ||
			e.current(t, slot, 1) != original || e.readRevision(t, id) != revision {
			t.Fatalf("uncertain edit %d changed its address or revision: %+v, %v", i, op, err)
		}
	}
	revoke()
	deny := func() {
		t.Helper()
		got, err := e.svc.Cleanup(ctx, e.req, id, "manual", revision)
		if !errors.Is(err, messageprofiles.Denied(permission)) || !reflect.DeepEqual(got, Cleanup{}) ||
			e.callsTo(rootDelete) != 0 || e.callsTo(replyDelete) != 0 {
			t.Fatalf("cleanup without access to an uncertain edit: %+v, %v", got, err)
		}
	}
	deny()
	var count int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM message_test_operations
		WHERE org_id=$1 AND session_id=$2 AND intent='remove'`, org, e.session.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("accepted before authorization: %d, %v", count, err)
	}
	e.cleanupAudit(t, 0, 0)
	grant()
	wantRevision, attempts := int64(1), 1
	if supersede {
		e.fake.answer(edit, `{"truncated":false}`)
		op, err := e.svc.Run(ctx, e.req, id, replyOperation("confirmed", slot, "update", 1, 1), render)
		post := e.current(t, slot, 1)
		if err != nil || op.State != "succeeded" || op.SlotRevision != 2 || post.ID != original.ID ||
			post.MessageID != original.MessageID || e.callsTo(edit) != 3 {
			t.Fatalf("confirmed edit: %+v, %v", op, err)
		}
		revoke()
		if _, err := e.svc.Cleanup(ctx, e.req, id, "manual", revision); !errors.Is(err, ErrSlotConflict) {
			t.Fatalf("superseded revision: %v", err)
		}
		revision = e.readRevision(t, id)
		wantRevision, attempts = 2, posts
	} else {
		e.svc.Interactive = editorWait{e.path.TestPath, revoke}
		deny()
		e.svc.Interactive = e.path.TestPath
		accepted, err := e.q.MessageTestOperationByKey(ctx, dbgen.MessageTestOperationByKeyParams{
			OrgID: org, SessionID: e.session.ID, OperationKey: "manual"})
		if err != nil || accepted.State != "accepted" || accepted.StartedAt.Valid || accepted.PostID != num(original.ID) ||
			accepted.Slot != slot || accepted.Intent != "remove" {
			t.Fatalf("unexpected claim after revocation: %s, %v", accepted.State, err)
		}
		deny()
		grant()
	}
	// Resuming a previously accepted key must not select an additional
	// address. A fresh authorized pass also processes the parent.
	got, err := e.svc.Cleanup(ctx, e.req, id, "manual", revision)
	if err != nil || got.UnlocatedCount != 0 || len(got.Items) != posts || got.RemainingCount != int64(posts-attempts) ||
		got.Items[0].Slot != slot || got.Items[0].State != "removed_or_absent" || got.Items[0].SlotRevision != wantRevision {
		t.Fatalf("cleanup after uncertain edits: %+v, %v", got, err)
	}
	if again, err := e.svc.Cleanup(ctx, e.req, id, "manual", revision); err != nil || !reflect.DeepEqual(again, got) ||
		e.callsTo(target) != 1 || e.callsTo(rootDelete)+e.callsTo(replyDelete) != attempts {
		t.Fatalf("cleanup replay: %+v, %v", again, err)
	}
	e.cleanupAudit(t, attempts, 0)
}

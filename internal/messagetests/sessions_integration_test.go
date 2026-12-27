// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package messagetests

import (
	"context"
	"errors"
	"net/netip"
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
		MessageProfilePhase: keyring.MessageProfilePhase,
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

type acceptedRoot struct {
	op    dbgen.MessageTestOperation
	added bool
	err   error
}

func (e *editorDB) accept(ctx context.Context, in rootRequest) acceptedRoot {
	in.original = e.req.auditContext()
	var r acceptedRoot
	r.err = pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		if err := e.svc.lockGate(ctx, tx); err != nil {
			return err
		}
		q := dbgen.New(tx)
		session, err := e.svc.lockSession(ctx, q, e.req, e.session.PublicID)
		if err != nil {
			return err
		}
		r.op, r.added, err = e.svc.acceptRoot(ctx, q, session, in)
		return err
	})
	return r
}

func (e *editorDB) accepted(t *testing.T, in rootRequest) dbgen.MessageTestOperation {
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
			if !errors.Is(err, want) {
				t.Fatalf("dev gate: %v, want %v", err, want)
			}
			if ok, err := e.q.LockMessageTestGate(ctx, org); err != nil || ok {
				t.Fatalf("ordinary gate = %t, %v", ok, err)
			}
		}
		check(nil)
		if err := keydb.New(e.pool).DeleteReplica(ctx, "one"); err != nil {
			t.Fatal(err)
		}
		check(ErrClosed)
		e.register(t, "one")
		e.write(t, `INSERT INTO open_group_updates(org_id,kind,requested_at,leased_by,lease_until)
			VALUES($1,'organization_message_settings',$2,'missing',$3)`, org, e.business.Now(), e.real.Now().Add(time.Minute))
		check(ErrClosed)
		e.write(t, "UPDATE open_group_updates SET leased_by='two' WHERE org_id=$1", org)
		check(nil)
		e.real.Advance(keyring.LiveExpiry)
		check(ErrClosed)
		e.register(t, "one")
		check(nil)
		e.write(t, "UPDATE message_profile_upgrade SET editor_since=NULL WHERE org_id=$1", org)
		check(ErrClosed)
		if r := e.accept(ctx, rootInput("never", "create", 0, 0)); !errors.Is(r.err, ErrClosed) || r.added {
			t.Fatal("accepted on a pre-expansion installation")
		}
		e.write(t, "UPDATE message_profile_upgrade SET editor_since='-infinity',phase='backfill' WHERE org_id=$1", org)
		check(ErrClosed)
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
		first, added, err := e.svc.acceptRoot(ctx, q, session, in)
		if err != nil || !added {
			t.Fatalf("first: new=%t, %v", added, err)
		}
		same, other := make(chan acceptedRoot, 1), make(chan acceptedRoot, 1)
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
			e.assertUnknown(t, op.PublicID)
		}
	})
}

func (e *editorDB) assertUnknown(t *testing.T, id string) {
	t.Helper()
	var total, accepted, finished int
	err := e.pool.QueryRow(t.Context(), `SELECT count(*),
		count(*) FILTER (WHERE action='message_test.accepted' AND details->>'state'='accepted'),
		count(*) FILTER (WHERE action='message_test.finished' AND details->>'state'='unknown'
		    AND details->>'reason'='outcome_unknown' AND actor_user_id=$3 AND api_token_id=$4
		    AND token_name='test' AND transport=$5 AND host(source_address)=$6 AND resource_public_id=$7
		    AND details - ARRAY['state','reason','operation_id','slot','intent'] = '{}'::jsonb
		    AND details->>'slot'='root' AND details->>'intent'='create')
		FROM audit_log WHERE org_id=$1 AND details->>'operation_id'=$2`,
		e.svc.OrgID, id, e.req.Actor.ID, e.req.Actor.TokenID, string(e.req.Transport), e.req.Address.String(),
		e.session.DestinationPublicID).Scan(&total, &accepted, &finished)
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
				e.assertUnknown(t, op.ID)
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

func TestIntegrationMessageTestStartRights(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		e := newEditorDB(t, server)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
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
				if waitErr != nil || !errors.Is(err, ErrSession) || session != (Session{}) || result != (Operation{}) || e.writes() != 0 {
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
					e.assertUnknown(t, op.PublicID)
				}
			})
		}
	})
}

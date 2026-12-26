// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messagetests

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"reflect"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/connections"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messagetests/dbgen"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/publicid"
	"github.com/muster-io/muster/internal/telegram"
)

const idleTimeout = 4 * time.Hour

var (
	ErrClosed       = errors.New("editor test sessions are unavailable")
	ErrSession      = errors.New("no active editor test session")
	ErrKeyConflict  = errors.New("the operation key has different input")
	ErrSlotConflict = errors.New("the editor test slot has changed or is busy")
	ErrConfirmation = errors.New("the editor test requires confirmation")
)

// The acceptance snapshot contains no credential, access grant or draft.
// Even a different active token of the same actor can read an old outcome.
type auditContext struct {
	Actor     audit.Actor     `json:"actor"`
	Transport audit.Transport `json:"transport"`
	Address   netip.Addr      `json:"address"`
}

func (r Request) auditContext() auditContext {
	return auditContext{Actor: r.Actor, Transport: r.Transport, Address: r.Address}
}

// Prune finishes abandoned work before deleting the idle batch. No
// credential, live target or messenger client is needed to report it.
func (s *Service) Prune(ctx context.Context, orgID int64, now time.Time, limit int32) (int64, error) {
	var n int64
	var publish func()
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		cutoff := now.Add(-idleTimeout)
		batch, err := q.LockIdleMessageTestSessions(ctx, dbgen.LockIdleMessageTestSessionsParams{
			OrgID: orgID, IdleBefore: cutoff, BatchSize: limit,
		})
		if err != nil || len(batch) == 0 {
			return err
		}
		ids := make([]int64, 0, len(batch))
		targets := make(map[int64]string, len(batch))
		for _, row := range batch {
			ids = append(ids, row.ID)
			targets[row.ID] = row.DestinationPublicID
		}
		expired, err := q.ExpireMessageTestClaims(ctx, dbgen.ExpireMessageTestClaimsParams{
			OrgID: orgID, SessionIds: ids, Now: now, RealNow: s.Real.Now().UTC(), IdleBefore: cutoff,
		})
		if err != nil {
			return err
		}
		entries := make([]audit.Entry, 0, len(expired))
		for _, op := range expired {
			entry, err := operationEntry(op, targets[op.SessionID], "")
			if err != nil {
				return err
			}
			entries = append(entries, entry)
		}
		if len(entries) > 0 {
			publish, err = s.Audit.RecordBatch(ctx, audit.NewStore(tx), entries)
			if err != nil {
				return err
			}
		}
		n, err = q.PruneMessageTestSessions(ctx, dbgen.PruneMessageTestSessionsParams{
			OrgID: orgID, SessionIds: ids, IdleBefore: cutoff,
		})
		return err
	})
	if err != nil {
		return 0, err
	}
	if publish != nil {
		publish()
	}
	return n, nil
}

// lockGate holds the committed gate against an incompatible registration.
// Recheck the live caller with a fresh cutoff after any wait for the lock.
func (s *Service) lockGate(ctx context.Context, tx pgx.Tx) error {
	q := dbgen.New(tx)
	open, err := q.LockMessageTestGate(ctx, s.OrgID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if !open {
		return ErrClosed
	}
	return s.checkCaller(ctx, q)
}

// lockSession scopes even a duplicate key or result lookup to the original
// actor and editor. The grant, source and target checks remain mandatory.
func (s *Service) lockSession(ctx context.Context, q *dbgen.Queries, r Request, id string) (dbgen.MessageTestSession, error) {
	session, err := s.lockBoundSession(ctx, q, r, id)
	if err == nil && !s.Business.Now().Before(session.LastActivityAt.Add(idleTimeout)) {
		return dbgen.MessageTestSession{}, ErrSession
	}
	return session, err
}

// Only result recording may lock an expired session, to record an
// unknown outcome. User requests always go through lockSession.
func (s *Service) lockBoundSession(ctx context.Context, q *dbgen.Queries, r Request, id string) (dbgen.MessageTestSession, error) {
	ref, err := publicid.Parse(publicid.MessageTestSession, id)
	if err != nil {
		return dbgen.MessageTestSession{}, ErrSession
	}
	session, err := q.LockMessageTestSession(ctx, dbgen.LockMessageTestSessionParams{
		OrgID: s.OrgID, PublicID: ref, EditorID: r.EditorID, ActorKind: string(r.Actor.Kind), ActorID: r.Actor.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return dbgen.MessageTestSession{}, ErrSession
	}
	return session, err
}

type slotRequest struct {
	key, intent, replaces, slot                string
	generation, revision                       int64
	acknowledged                               bool
	requestDigest, contentDigest, sourceAccess []byte
	original                                   auditContext
}

func replaceable(op dbgen.MessageTestOperation) bool {
	if op.State == "unknown" {
		return true
	}
	if op.State != "failed" {
		return false
	}
	// A definitive refusal of a replacement can leave a previous
	// uncertain publication. Another send still requires confirmation.
	return op.Intent == "replace" || op.Intent == "update" &&
		(op.Reason == "unsupported" || op.Reason == "gone" || op.Reason == "edit_window_closed")
}

func (r slotRequest) confirms(op dbgen.MessageTestOperation) bool {
	return r.acknowledged && r.slot == op.Slot && replaceable(op) && publicid.Normalize(r.replaces) == op.PublicID &&
		r.generation == op.RootGeneration && r.revision == op.SlotRevision && bytes.Equal(r.contentDigest, op.ContentDigest)
}

// acceptOperation runs under the parent session lock. Resolve a repeat before
// testing revision changes, including a change made by this very operation.
// The boolean is true only for the transaction that must audit acceptance.
func (s *Service) acceptOperation(ctx context.Context, q *dbgen.Queries, session dbgen.MessageTestSession, in slotRequest) (
	dbgen.MessageTestOperation, bool, error) {
	var zero dbgen.MessageTestOperation
	org, id := session.OrgID, session.ID
	prior, err := q.MessageTestOperationByKey(ctx, dbgen.MessageTestOperationByKeyParams{OrgID: org, SessionID: id, OperationKey: in.key})
	if err == nil {
		if !bytes.Equal(prior.RequestDigest, in.requestDigest) {
			return zero, false, ErrKeyConflict
		}
		return prior, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return zero, false, err
	}
	if in.generation != session.RootGeneration || in.slot == "root" && in.revision != session.RootRevision {
		return zero, false, ErrSlotConflict
	}
	busy, err := q.MessageTestSlotBusy(ctx, dbgen.MessageTestSlotBusyParams{OrgID: org, SessionID: id, Slot: in.slot,
		BridgeCreate: session.Channel == destinations.TypeBridge && in.intent != "update"})
	if err != nil {
		return zero, false, err
	}
	if busy {
		return zero, false, ErrSlotConflict
	}
	if in.intent != "replace" && (in.replaces != "" || in.acknowledged) {
		return zero, false, ErrConfirmation
	}
	if err := bindCopies(ctx, q, session); err != nil {
		return zero, false, err
	}
	var post dbgen.MessageTestPost
	if in.slot != "root" {
		_, post, err = resolveReply(ctx, q, session, in.slot, in.intent, in.revision)
		if err != nil {
			return zero, false, err
		}
	}
	original, err := json.Marshal(in.original)
	if err != nil {
		return zero, false, err
	}
	arg := dbgen.AcceptMessageTestOperationParams{AuditContext: original,
		OrgID: org, SessionID: id, PublicID: publicid.New(publicid.MessageTestOperation), OperationKey: in.key,
		RequestDigest: in.requestDigest, ContentDigest: in.contentDigest, SourceAccess: in.sourceAccess,
		Intent: in.intent, Slot: in.slot, RootGeneration: in.generation, SlotRevision: in.revision,
	}
	switch in.intent {
	case "create":
		uncertain, err := q.UncertainMessageTestPublication(ctx, dbgen.UncertainMessageTestPublicationParams{
			OrgID: org, SessionID: id, Slot: in.slot, RootGeneration: in.generation,
		})
		if err != nil {
			return zero, false, err
		}
		if in.revision != 0 || uncertain {
			return zero, false, ErrSlotConflict
		}
	case "update":
		if in.slot == "root" {
			post, err = q.CurrentMessageTestPost(ctx, dbgen.CurrentMessageTestPostParams{
				OrgID: org, SessionID: id, Slot: in.slot, RootGeneration: in.generation,
			})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return zero, false, err
			}
		}
		if post.ID == 0 || post.Revision != in.revision || post.RemovalState != "pending" {
			return zero, false, ErrSlotConflict
		}
		arg.PostID = pgtype.Int8{Int64: post.ID, Valid: true}
	case "replace":
		last, err := q.LatestMessageTestOperation(ctx, dbgen.LatestMessageTestOperationParams{
			OrgID: org, SessionID: id, Slot: in.slot, RootGeneration: in.generation})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return zero, false, err
		}
		if !in.confirms(last) {
			return zero, false, ErrConfirmation
		}
		arg.ReplacesOperationID = pgtype.Int8{Int64: last.ID, Valid: true}
	default:
		return zero, false, ErrSlotConflict
	}
	arg.Now = s.Business.Now().UTC()
	if !arg.Now.Before(session.LastActivityAt.Add(idleTimeout)) {
		return zero, false, ErrSession
	}
	op, err := q.AcceptMessageTestOperation(ctx, arg)
	return op, err == nil, err
}

// recordRoot runs in the result transaction, together with the conditional
// finish by the original claimant. Any error, including a lost claim or an
// unsuccessful COMMIT, invalidates every change to the session and its posts.
func recordRoot(ctx context.Context, q *dbgen.Queries, op dbgen.MessageTestOperation, address dbgen.MessageTestPost, now time.Time) (int64, error) {
	session, err := q.ConfirmMessageTestRoot(ctx, dbgen.ConfirmMessageTestRootParams{
		OrgID: op.OrgID, SessionID: op.SessionID, ExpectedGeneration: op.RootGeneration, ExpectedRevision: op.SlotRevision,
		NewRoot: op.Intent != "update", SourceAccess: op.SourceAccess, Now: now, IdleBefore: now.Add(-idleTimeout),
	})
	if err != nil {
		return 0, err
	}
	if op.Intent == "update" {
		post, err := recordEdit(ctx, q, op)
		return post.ID, err
	}
	if _, err := q.RetireMessageTestGeneration(ctx, dbgen.RetireMessageTestGenerationParams{
		OrgID: op.OrgID, SessionID: op.SessionID, RootGeneration: op.RootGeneration,
	}); err != nil {
		return 0, err
	}
	post, err := q.RecordMessageTestPost(ctx, dbgen.RecordMessageTestPostParams{
		OrgID: op.OrgID, SessionID: op.SessionID, Slot: "root", RootGeneration: session.RootGeneration, Revision: session.RootRevision,
		MessageID: address.MessageID, ThreadRef: address.ThreadRef, PublishedAt: address.PublishedAt,
	})
	return post.ID, err
}

func recordEdit(ctx context.Context, q *dbgen.Queries, op dbgen.MessageTestOperation) (dbgen.MessageTestPost, error) {
	return q.RecordMessageTestEdit(ctx, dbgen.RecordMessageTestEditParams{
		OrgID: op.OrgID, SessionID: op.SessionID, PostID: op.PostID.Int64, Slot: op.Slot,
		RootGeneration: op.RootGeneration, Revision: op.SlotRevision,
	})
}

// Render uses the same source and profile resolution as preview. For a
// Bridge, use the limits returned by this client's live info check.
type Render func(context.Context, string, json.RawMessage) (delivery.EditorRoot, messageprofiles.DraftAccess, error)

// Input contains the operation and draft fingerprints, never the on-wire
// message or a client-selected messenger address.
type Input struct {
	Key, Intent, Replaces, Slot  string
	Generation, Revision         int64
	Acknowledged                 bool
	RequestDigest, ContentDigest [sha256.Size]byte
}

// Session is the public view. No external post IDs leave the service.
type Session struct {
	ID, CleanupRevision                                               string
	Target                                                            Target
	RootGeneration, RootRevision, KnownMessageCount, RemainingSeconds int64
	CreatedAt, LastActivityAt, ExpiresAt                              time.Time
	LastOperation                                                     *Operation
	ReplyOperations                                                   []Operation
	Cleanup                                                           *Cleanup
}

// Operation reports the committed revision on success and the input
// revision otherwise. Only the last attempt can offer a replacement.
type Operation struct {
	ID, SessionID, Intent, Slot, State, Reason string
	RootGeneration, SlotRevision               int64
	AcceptedAt                                 time.Time
	StartedAt, FinishedAt                      *time.Time
	ReplacementAvailable, DuplicateRisk        bool
}

func result(session string, op dbgen.MessageTestOperation, latest bool) Operation {
	out := Operation{ID: op.PublicID, SessionID: session, Intent: op.Intent, Slot: op.Slot,
		State: op.State, Reason: op.Reason, AcceptedAt: op.AcceptedAt,
		RootGeneration: op.RootGeneration, SlotRevision: op.SlotRevision,
		ReplacementAvailable: latest && replaceable(op)}
	out.DuplicateRisk = out.ReplacementAvailable || op.State == "unknown"
	if op.StartedAt.Valid {
		out.StartedAt = &op.StartedAt.Time
	}
	if op.FinishedAt.Valid {
		out.FinishedAt = &op.FinishedAt.Time
	}
	if op.State == "succeeded" && op.Intent != "remove" {
		out.SlotRevision++
		if op.Slot == "root" && op.Intent != "update" {
			out.RootGeneration++
		}
	}
	return out
}

// work lives for one request. Keep the checked client, the current
// credential and the draft in memory. Only the access references persist.
type work struct {
	s                         *Service
	r                         Request
	editor, claiming, claimed bool
	id, keyID                 string
	session                   dbgen.MessageTestSession
	b                         binding
	client                    connections.TestClient
	probe                     probe
	bindingDigest             []byte
	source                    []byte
	op                        dbgen.MessageTestOperation
	post                      dbgen.MessageTestPost
	reply                     replyAddress
	replySources              [][]byte
	replyOperations           []Operation
	cleanup                   *Cleanup
	cleanupRevision           string
	entries                   []audit.Entry
	beforeCommit              func() error
}

func (w *work) transaction(ctx context.Context, action func(pgx.Tx) error) error {
	w.entries, w.beforeCommit = nil, nil
	var publish func()
	err := pgx.BeginTxFunc(ctx, w.s.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if w.claiming {
			// One millisecond is PostgreSQL's shortest positive lock
			// timeout. Include the phase, session and permission rows.
			if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '1ms'"); err != nil {
				return err
			}
		}
		if err := action(tx); err != nil {
			// Only a contention error before COMMIT can authorize a
			// fresh probe. A failed COMMIT may have succeeded.
			if w.claiming && startLockUnavailable(err) {
				return errStartContended
			}
			return err
		}
		if len(w.entries) == 0 {
			return nil
		}
		var err error
		publish, err = w.s.Audit.RecordBatch(ctx, audit.NewStore(tx), w.entries)
		if err != nil {
			if w.claiming && startLockUnavailable(err) {
				return errStartContended
			}
			return err
		}
		// The Audit log insert can itself wait. A user request checks
		// current access here. Result recording checks its own deadlines.
		if w.beforeCommit != nil {
			return w.beforeCommit()
		}
		return nil
	})
	if err == nil && publish != nil {
		publish()
	}
	return err
}

func operationEntry(op dbgen.MessageTestOperation, destination, channel string) (audit.Entry, error) {
	var original auditContext
	if err := json.Unmarshal(op.AuditContext, &original); err != nil {
		return audit.Entry{}, err
	}
	action := "message_test.finished"
	if op.State == "accepted" {
		action = "message_test.accepted"
	}
	details := map[string]any{"operation_id": op.PublicID, "intent": op.Intent, "slot": op.Slot,
		"state": op.State, "reason": op.Reason}
	if op.Intent == "remove" {
		details["root_generation"], details["slot_revision"] = op.RootGeneration, op.SlotRevision
		details["removal_state"] = removalState(op, channel)
	}
	return audit.Entry{OrgID: op.OrgID, Actor: original.Actor, Transport: original.Transport,
		SourceAddress: original.Address, Action: action,
		Resource: audit.Resource{Type: destinations.ResourceDestination, PublicID: destination},
		Details:  details}, nil
}

func (w *work) audit(op dbgen.MessageTestOperation) error {
	entry, err := operationEntry(op, w.session.DestinationPublicID, w.session.Channel)
	if err != nil {
		return err
	}
	w.entries = append(w.entries, entry)
	return nil
}

func (w *work) lock(ctx context.Context, tx pgx.Tx) error {
	if err := w.s.lockGate(ctx, tx); err != nil {
		return err
	}
	if w.id == "" {
		return nil
	}
	session, err := w.s.lockSession(ctx, dbgen.New(tx), w.r, w.id)
	if err != nil {
		return err
	}
	if !w.s.Keys.Holds(session.BindingKeyID) {
		return ErrChanged
	}
	w.session, w.r.DestinationID, w.keyID = session, session.DestinationPublicID, session.BindingKeyID
	return nil
}

// verifyBinding includes the bot tag that is deliberately excluded from
// JSON. Capabilities are re-evaluated on every operation, so a change to
// an edit limit can refuse an update without losing the known address.
func (w *work) verifyBinding(p probe) error {
	tag, err := w.s.sign(w.keyID, struct {
		Organization                                     int64
		Binding                                          binding
		Bot                                              bot
		Team, Chat, Discussion, ChatName, DiscussionName string
	}{w.s.OrgID, w.b, p.bot, p.target.TeamID, p.target.ChatID, p.target.DiscussionChatID, p.target.ChatName, p.target.DiscussionName}, string(w.b.Connection.Bot))
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(tag))
	w.bindingDigest = sum[:]
	if w.id != "" && !bytes.Equal(w.session.BindingDigest, sum[:]) {
		return ErrChanged
	}
	return nil
}

func (w *work) check(ctx context.Context, tx pgx.Tx) error {
	if w.id != "" {
		d, c, v := w.b.Destination, w.b.Connection, w.session
		if v.DestinationID != d.ID || v.DestinationVersion != d.Version || v.ConnectionID != c.ID ||
			v.ConnectionVersion != c.Version || v.Channel != d.Type {
			return ErrChanged
		}
		// The locked session supplies the lookup for the discussion
		// copy. It must still describe the pair verified by this client.
		t := w.probe.target
		if len(w.bindingDigest) != 0 && (!bytes.Equal(v.BindingDigest, w.bindingDigest) ||
			v.TeamID != t.TeamID || v.ChatID != t.ChatID || v.DiscussionChatID != t.DiscussionChatID) {
			return ErrChanged
		}
	}
	sources := [][]byte{w.session.SourceAccess, w.op.SourceAccess, w.source}
	seen := make(map[string]bool)
	for _, src := range append(sources, w.replySources...) {
		if len(src) == 0 || seen[string(src)] {
			continue
		}
		seen[string(src)] = true
		var a messageprofiles.DraftAccess
		if err := json.Unmarshal(src, &a); err != nil {
			return err
		}
		if a.DestinationID != w.b.Destination.ID || a.ConnectionID != w.b.Connection.ID || a.Channel != w.b.Destination.Type {
			return ErrChanged
		}
		// The permissions of the request are an upper bound. A grant
		// added during a wait must not authorize a previously denied read.
		for _, p := range a.Required {
			if !slices.Contains(w.r.Permissions, p) {
				return messageprofiles.Denied(p)
			}
		}
		a.Actor, a.SessionID = w.r.Actor, w.r.SessionID
		if err := messageprofiles.CheckDraftInTx(ctx, tx, w.s.OrgID, w.s.Business.Now().UTC(), a); err != nil {
			return err
		}
	}
	if err := w.checkIdle(); err != nil {
		return err
	}
	// The phase lock remains held, but the caller can age out while
	// waiting for a session, a source or the Audit log insert.
	return w.s.checkCaller(ctx, dbgen.New(tx))
}

func (w *work) checkIdle() error {
	if w.session.ID != 0 && !w.s.Business.Now().Before(w.session.LastActivityAt.Add(idleTimeout)) {
		return ErrSession
	}
	return nil
}

func (w *work) draft(ctx context.Context, render Render) (delivery.EditorRoot, error) {
	root, a, err := render(ctx, w.r.DestinationID, w.probe.info.Raw)
	if err != nil {
		return delivery.EditorRoot{}, err
	}
	a.Actor, a.SessionID = audit.Actor{}, 0
	w.source, err = json.Marshal(a)
	return root, err
}

func (w *work) view(count int64) Session {
	v := w.session
	expires := v.LastActivityAt.Add(idleTimeout)
	left := expires.Sub(w.s.Business.Now())
	out := Session{ID: v.PublicID, Target: w.probe.target, Cleanup: w.cleanup, CleanupRevision: w.cleanupRevision,
		RootGeneration: v.RootGeneration,
		RootRevision:   v.RootRevision, CreatedAt: v.CreatedAt, LastActivityAt: v.LastActivityAt, ReplyOperations: w.replyOperations,
		ExpiresAt: expires, RemainingSeconds: max(0, int64((left+time.Second-1)/time.Second)), KnownMessageCount: count}
	if w.op.ID != 0 {
		last := result(v.PublicID, w.op, true)
		out.LastOperation = &last
	}
	return out
}

// Open checks the current proof and the sample without reserving a slot.
func (s *Service) Open(ctx context.Context, r Request, ordinary bool, render Render) (Session, error) {
	w := &work{s: s, r: r, editor: true}
	if r.Confirmation == "" {
		return Session{}, ErrConfirmation
	}
	t, err := w.preview(ctx)
	if err != nil {
		return Session{}, err
	}
	if !t.IsTest && !ordinary {
		return Session{}, ErrConfirmation
	}
	if _, err := w.draft(ctx, render); err != nil {
		return Session{}, err
	}
	err = w.load(ctx, false, func(tx pgx.Tx) error {
		d, c := w.b.Destination, w.b.Connection
		w.session, err = dbgen.New(tx).CreateMessageTestSession(ctx, dbgen.CreateMessageTestSessionParams{
			OrgID: s.OrgID, PublicID: publicid.New(publicid.MessageTestSession), ActorKind: string(r.Actor.Kind),
			ActorID: r.Actor.ID, EditorID: r.EditorID, DestinationID: d.ID, DestinationPublicID: d.PublicID,
			DestinationVersion: d.Version, ConnectionID: c.ID, ConnectionVersion: c.Version,
			Channel: d.Type, TeamID: t.TeamID, ChatID: t.ChatID, DiscussionChatID: t.DiscussionChatID,
			BindingKeyID: w.keyID, BindingDigest: w.bindingDigest, SourceAccess: w.source, Now: s.Business.Now().UTC(),
		})
		if err != nil {
			return err
		}
		w.cleanupRevision, err = s.cleanupRevision(w.session, nil)
		return err
	})
	if err != nil {
		return Session{}, err
	}
	return w.view(0), nil
}

func (w *work) expire(ctx context.Context, q *dbgen.Queries) error {
	now := w.s.Business.Now().UTC()
	expired, err := q.ExpireMessageTestClaims(ctx, dbgen.ExpireMessageTestClaimsParams{
		OrgID: w.s.OrgID, SessionIds: []int64{w.session.ID}, Now: now,
		RealNow: w.s.Real.Now().UTC(), IdleBefore: now.Add(-idleTimeout)})
	if err != nil {
		return err
	}
	for _, op := range expired {
		if err := w.recordOutcome(ctx, q, op); err != nil {
			return err
		}
	}
	return nil
}

func (w *work) latest(ctx context.Context, q *dbgen.Queries, slot string) (dbgen.MessageTestOperation, error) {
	return q.LatestMessageTestOperation(ctx, dbgen.LatestMessageTestOperationParams{
		OrgID: w.s.OrgID, SessionID: w.session.ID, Slot: slot, RootGeneration: w.session.RootGeneration})
}

// Session returns a fresh target and a business-clock countdown. Reading
// does not reset the clock, even when recording an expired claim.
func (s *Service) Session(ctx context.Context, r Request, id string) (Session, error) {
	w := &work{s: s, r: r, id: id, editor: true}
	if _, err := w.preview(ctx); err != nil {
		return Session{}, err
	}
	var count int64
	err := w.load(ctx, false, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if err := w.expire(ctx, q); err != nil {
			return err
		}
		if err := w.readReplies(ctx, q); err != nil {
			return err
		}
		plan, err := w.readCleanup(ctx, q, true)
		if err != nil {
			return err
		}
		if plan.view.SessionID != "" {
			w.cleanup = &plan.view
		}
		count, err = q.CountMessageTestPosts(ctx, dbgen.CountMessageTestPostsParams{OrgID: s.OrgID, SessionID: w.session.ID})
		if err != nil {
			return err
		}
		w.op, err = w.latest(ctx, q, "root")
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return Session{}, err
	}
	return w.view(count), nil
}

// Operation rechecks the source of this attempt as well as the current
// session. Neither a different credential nor a repeat bypasses scopes.
func (s *Service) Operation(ctx context.Context, r Request, id, operation string) (Operation, error) {
	w := &work{s: s, r: r, id: id, editor: true}
	ref, err := publicid.Parse(publicid.MessageTestOperation, operation)
	if err != nil {
		return Operation{}, ErrSession
	}
	if _, err := w.preview(ctx); err != nil {
		return Operation{}, err
	}
	var out Operation
	err = w.load(ctx, false, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if err := w.expire(ctx, q); err != nil {
			return err
		}
		w.op, err = q.MessageTestOperationByID(ctx, dbgen.MessageTestOperationByIDParams{
			OrgID: s.OrgID, SessionID: w.session.ID, PublicID: ref})
		if errors.Is(err, pgx.ErrNoRows) || err == nil && w.op.Intent == "remove" {
			return ErrSession
		}
		if err != nil {
			return err
		}
		out, err = w.report(ctx, q)
		return err
	})
	if err != nil {
		return Operation{}, err
	}
	return out, nil
}

func (w *work) report(ctx context.Context, q *dbgen.Queries) (Operation, error) {
	if w.op.Intent == "remove" {
		return result(w.session.PublicID, w.op, false), nil
	}
	if w.op.Slot != "root" {
		if w.op.RootGeneration != w.session.RootGeneration {
			return result(w.session.PublicID, w.op, false), nil
		}
		// A duplicate POST must check the current reply's source just
		// like an operation GET, even if the latest attempt failed.
		if err := w.currentReplySources(ctx, q, w.op.Slot); err != nil {
			return Operation{}, err
		}
	}
	last, err := w.latest(ctx, q, w.op.Slot)
	if err != nil {
		return Operation{}, err
	}
	return result(w.session.PublicID, w.op, last.ID == w.op.ID), nil
}

// Run resolves duplicate requests under the same lock as acceptance. Only
// an accepted operation can be continued, and only with the same input.
func (s *Service) Run(ctx context.Context, r Request, id string, in Input, render Render) (Operation, error) {
	w := &work{s: s, r: r, id: id, editor: true}
	if _, err := w.preview(ctx); err != nil {
		return Operation{}, err
	}
	a := slotRequest{original: r.auditContext(), slot: in.Slot, key: in.Key, intent: in.Intent, replaces: in.Replaces, generation: in.Generation,
		revision: in.Revision, acknowledged: in.Acknowledged, requestDigest: in.RequestDigest[:], contentDigest: in.ContentDigest[:]}
	var out Operation
	err := w.load(ctx, false, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		if err := w.expire(ctx, q); err != nil {
			return err
		}
		prior, err := q.MessageTestOperationByKey(ctx, dbgen.MessageTestOperationByKeyParams{
			OrgID: s.OrgID, SessionID: w.session.ID, OperationKey: in.Key})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if prior.Intent == "remove" || !bytes.Equal(prior.RequestDigest, a.requestDigest) {
			return ErrKeyConflict
		}
		w.op = prior
		out, err = w.report(ctx, q)
		return err
	})
	if err != nil {
		return Operation{}, err
	}
	if out.ID != "" && out.State != "accepted" {
		return out, nil
	}
	draft, err := w.draft(ctx, render)
	if err != nil {
		return Operation{}, err
	}
	if in.Slot != "root" && !matchesReply(draft.Message, in.Slot) {
		return Operation{}, ErrEventMismatch
	}
	a.sourceAccess = w.source
	err = w.load(ctx, false, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		var fresh bool
		w.op, fresh, err = s.acceptOperation(ctx, q, w.session, a)
		if err != nil {
			return err
		}
		if fresh {
			if err := w.audit(w.op); err != nil {
				return err
			}
		}
		if w.op.State != "accepted" {
			out, err = w.report(ctx, q)
			return err
		}
		w.reply, w.post, err = w.selection(ctx, q)
		return err
	})
	if err != nil {
		return Operation{}, err
	}
	if w.op.State != "accepted" {
		return out, nil
	}
	return w.dispatch(ctx, draft)
}

// selection is taken under the session lock on acceptance and checked
// again after the last probe, in the transaction that records started.
func (w *work) selection(ctx context.Context, q *dbgen.Queries) (replyAddress, dbgen.MessageTestPost, error) {
	s, op := w.session, w.op
	var none dbgen.MessageTestPost
	if op.Intent == "remove" {
		plan, err := w.readCleanup(ctx, q, false)
		if err != nil {
			return replyAddress{}, none, err
		}
		return plan.selectOperation(op)
	}
	if s.RootGeneration != op.RootGeneration || op.Slot == "root" && s.RootRevision != op.SlotRevision {
		return replyAddress{}, none, ErrSlotConflict
	}
	if op.Slot != "root" {
		if err := w.currentReplySources(ctx, q, op.Slot); err != nil {
			return replyAddress{}, none, err
		}
		address, post, err := resolveReply(ctx, q, s, op.Slot, op.Intent, op.SlotRevision)
		if err == nil && op.Intent == "update" && (post.ID == 0 || post.ID != op.PostID.Int64) {
			return replyAddress{}, none, ErrSlotConflict
		}
		return address, post, err
	}
	if op.Intent != "update" {
		return replyAddress{}, none, nil
	}
	p, err := q.CurrentMessageTestPost(ctx, dbgen.CurrentMessageTestPostParams{
		OrgID: w.s.OrgID, SessionID: w.session.ID, Slot: "root", RootGeneration: w.op.RootGeneration})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (p.ID != w.op.PostID.Int64 ||
		p.Revision != w.op.SlotRevision || p.RemovalState != "pending") {
		return replyAddress{}, none, ErrSlotConflict
	}
	return replyAddress{}, p, err
}

// Compare the parsed properties that shape the selected message. In
// particular, the order of JSON members, unknown extensions, a reported
// build version and the capabilities of direct messages are immaterial.
func sameRenderCapabilities(a, b bridge.Info, root bool) bool {
	enabled := func(v *bool) bool { return v != nil && *v }
	x, y := a.Capabilities, b.Capabilities
	return a.Limits.MaxBodyLength == b.Limits.MaxBodyLength &&
		enabled(x.StructuredBlocks) == enabled(y.StructuredBlocks) &&
		enabled(x.QuietMessages) == enabled(y.QuietMessages) &&
		reflect.DeepEqual(x.Buttons, y.Buttons) &&
		(!root || enabled(x.StatusColor) == enabled(y.StatusColor) &&
			(x.Buttons != nil || reflect.DeepEqual(x.ThreadMessages, y.ThreadMessages)))
}

// The final guard runs after the write limiter. Read the live identity and
// rights through the very client that will write. Even these reads pass the
// interactive limiter and a fresh local guard, with no open transaction.
func (w *work) preflight(ctx context.Context) (string, error) {
	p := w.probe
	if err := p.check(ctx, w.client); err != nil {
		return "", err
	}
	p.target.ChatName = w.client.Mask(p.target.ChatName)
	p.target.DiscussionName = w.client.Mask(p.target.DiscussionName)
	if err := w.verifyBinding(p); err != nil {
		return "", err
	}
	root, edit := w.op.Slot == "root", w.op.Intent == "update"
	caps := p.target.Capabilities
	publish, update := caps.Publish, caps.EditRoot
	if !root {
		publish, update = caps.Reply, caps.EditReply
	}
	if w.op.Intent != "remove" && (edit && !update || !edit && !publish) {
		return "unsupported", nil
	}
	if w.op.Intent != "remove" && !sameRenderCapabilities(p.info, w.probe.info, root) {
		// A definitive preflight refusal must free the pending slot.
		return "target_changed", nil
	}
	// The live edit window applies to the original business-time
	// publication. Check it again under the session lock.
	w.probe = p
	if w.client.Telegram != nil {
		ed := telegram.Editor{Client: w.client.Telegram, ConnectionID: p.connection, Holds: w.s.Holds}
		chat := p.target.ChatID
		if w.reply.discussion {
			chat = p.target.DiscussionChatID
		}
		if held := ed.CheckHold(ctx, chat); held != nil {
			_, reason := classify(*held)
			return reason, nil
		}
	}
	if w.op.Intent == "remove" {
		return w.removalCheck(ctx)
	}
	if w.client.Mattermost == nil {
		return "", nil
	}
	// Mattermost can check known addresses. A reply is always tied to
	// our own root, and an edit must also verify the selected child.
	if !root {
		if reason, err := w.checkPost(ctx, w.reply.parent, ""); err != nil || reason != "" {
			return reason, err
		}
	}
	if edit {
		return w.checkPost(ctx, w.post.MessageID, w.reply.parent)
	}
	return "", nil
}

func (w *work) checkPost(ctx context.Context, id, parent string) (string, error) {
	p := w.probe
	o, err := p.path.Do(ctx, delivery.Subject{Connection: &p.connection}, delivery.ReadOp(
		func(ctx context.Context, call delivery.Call) delivery.Outcome {
			if parent != "" {
				return w.client.Mattermost.CheckEditorReply(ctx, call.Class, id, p.target.ChatID, p.bot.ID, parent)
			}
			return w.client.Mattermost.CheckEditorRoot(ctx, call.Class, id, p.target.ChatID, p.bot.ID)
		}))
	if err != nil {
		return "", err
	}
	_, reason := classify(o)
	if reason == "outcome_unknown" {
		reason = "unavailable"
	}
	return reason, nil
}

func (w *work) editorClient() delivery.Editor {
	switch w.b.Destination.Type {
	case destinations.TypeTelegram:
		return &telegram.Editor{Client: w.client.Telegram, ConnectionID: w.b.Connection.ID, Holds: w.s.Holds}
	case destinations.TypeBridge:
		return &bridge.Editor{Client: w.client.Bridge, Info: w.probe.info}
	case destinations.TypeSlack:
		return w.client.Slack
	default:
		return w.client.Mattermost
	}
}

var (
	errNotStarted     = errors.New("the editor operation did not start")
	errStartContended = errors.New("the editor operation could not lock its start")
)

func startLockUnavailable(err error) bool {
	pe, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pe.Code == "55P03"
}

// A retry can repeat only the reads and a rolled-back start, never the
// messenger operation. Discard all tentative state on each rollback.
func (w *work) claim(ctx context.Context) (Operation, bool, error) {
	for range 2 {
		reason, err := w.preflight(ctx)
		if err != nil {
			return Operation{}, false, err
		}
		attempt := *w
		attempt.claiming = true
		observed, started, err := attempt.start(ctx, reason)
		if errors.Is(err, errStartContended) {
			continue
		}
		if err == nil {
			w.op = attempt.op
		}
		return observed, started, err
	}
	// Return the committed progress if a competitor won. A still
	// accepted operation remains resumable only under this key.
	out, err := w.progress(ctx)
	return out, false, err
}

func (w *work) progress(ctx context.Context) (Operation, error) {
	var out Operation
	check := *w
	check.claiming = true
	err := check.load(ctx, false, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		op, err := check.readOperation(ctx, q)
		if err != nil {
			return err
		}
		check.op = op
		out, err = check.report(ctx, q)
		return err
	})
	if errors.Is(err, errStartContended) {
		err = ErrSlotConflict
	}
	return out, err
}

func (w *work) sendOperation(editor delivery.Editor, draft delivery.EditorRoot) delivery.Op {
	if w.op.Intent == "remove" {
		return delivery.RemoveEditorMessageOp(editor, w.removalAddress())
	}
	draft.ChatID, draft.BotID, draft.Key = w.probe.target.ChatID, w.probe.bot.ID, w.op.PublicID
	if w.op.Slot == "root" {
		if w.op.Intent == "update" {
			return delivery.UpdateEditorRootOp(editor, w.post.MessageID, draft)
		}
		return delivery.PublishEditorRootOp(editor, draft)
	}
	reply := delivery.EditorReply{EditorRoot: draft, ParentID: w.reply.parent, ThreadRef: w.reply.thread}
	if w.reply.discussion {
		reply.DiscussionChatID = w.probe.target.DiscussionChatID
	}
	if w.op.Intent == "update" {
		return delivery.UpdateEditorReplyOp(editor, w.post.MessageID, reply)
	}
	return delivery.PublishEditorReplyOp(editor, reply)
}

func (w *work) dispatch(ctx context.Context, draft delivery.EditorRoot) (Operation, error) {
	d := w.b.Destination
	ctx, _ = outbound.StartCheck(ctx, outbound.CheckTest, d.ID)
	subject := delivery.Subject{Destination: &delivery.Destination{
		ID: d.ID, PublicID: d.PublicID, Type: d.Type, Connection: &w.b.Connection.ID}}
	editor := w.editorClient()
	op := w.sendOperation(editor, draft)

	var observed Operation
	var started bool
	guard := delivery.ProfileTest{Check: func(ctx context.Context) error {
		var err error
		observed, started, err = w.claim(ctx)
		if err == nil && !started {
			return errNotStarted
		}
		if tg, ok := editor.(*telegram.Editor); ok && started {
			tg.CanDeleteCopy = w.probe.target.Capabilities.DeleteDiscussionCopy
		}
		if br, ok := editor.(*bridge.Editor); ok && started {
			// The limiter and any rolled-back claim may have delayed
			// the call. Use the final live info on this checked client.
			br.Info = w.probe.info
		}
		return err
	}}
	o, err := guard.Guard(w.s.Interactive).Do(ctx, subject, op)
	if errors.Is(err, errNotStarted) {
		return observed, nil
	}
	if !started {
		// No call was made. A transient failure before the boundary can
		// still be resumed under the original key and authorization.
		return Operation{}, err
	}
	if err != nil {
		o = delivery.Outcome{Kind: delivery.OutcomeUnknown}
	}
	// A disconnected browser cannot abandon a result. A failed commit
	// may have succeeded at the database. Never retry the external write.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), outbound.CallTimeout)
	defer cancel()
	out, err := w.finish(finish, o)
	if err != nil {
		return w.finish(finish, delivery.Outcome{Kind: delivery.OutcomeUnknown})
	}
	return out, nil
}

func (w *work) readOperation(ctx context.Context, q *dbgen.Queries) (dbgen.MessageTestOperation, error) {
	return q.MessageTestOperationByID(ctx, dbgen.MessageTestOperationByIDParams{
		OrgID: w.s.OrgID, SessionID: w.session.ID, PublicID: w.op.PublicID})
}

func (w *work) windowClosed() bool {
	if w.op.Intent == "remove" {
		age := w.probe.target.Capabilities.DeleteMaxAgeSeconds
		return age != nil && int64(w.s.Business.Now().Sub(w.post.PublishedAt)/time.Second) >= *age
	}
	age := w.probe.target.Capabilities.EditMaxAgeSeconds
	return w.op.Intent == "update" && age != nil &&
		!w.s.Business.Now().Before(w.post.PublishedAt.Add(time.Duration(*age)*time.Second))
}

// start commits the claim first. Every competing request observes that
// claim or its result. None can take over an expired claim.
func (w *work) start(ctx context.Context, reason string) (Operation, bool, error) {
	var out Operation
	err := w.load(ctx, false, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		current, err := w.readOperation(ctx, q)
		if err != nil {
			return err
		}
		if current.State != "accepted" {
			w.op = current
			out, err = w.report(ctx, q)
			return err
		}
		address, post, err := w.selection(ctx, q)
		if err != nil {
			return err
		}
		if address != w.reply || post != w.post {
			return ErrSlotConflict
		}
		if reason == "" && w.windowClosed() {
			reason = "edit_window_closed"
			if w.op.Intent == "remove" {
				reason = "unsupported"
			}
		}
		if reason != "" {
			w.op, err = q.RefuseMessageTestOperation(ctx, dbgen.RefuseMessageTestOperationParams{
				OrgID: w.s.OrgID, SessionID: w.session.ID, OperationID: w.op.ID,
				Now: w.s.Business.Now().UTC(), Reason: reason})
			if err == nil {
				err = w.recordOutcome(ctx, q, w.op)
				out = result(w.session.PublicID, w.op, true)
			}
			return err
		}
		w.op, err = q.StartMessageTestOperation(ctx, dbgen.StartMessageTestOperationParams{
			OrgID: w.s.OrgID, SessionID: w.session.ID, OperationID: w.op.ID, RequestDigest: w.op.RequestDigest,
			ReplicaID: w.s.ReplicaID(), Now: w.s.Business.Now().UTC(), Deadline: w.s.Real.Now().UTC().Add(time.Minute)})
		if errors.Is(err, pgx.ErrNoRows) {
			return errStartContended
		}
		if err != nil {
			return err
		}
		w.claimed = true
		return nil
	})
	return out, w.claimed && err == nil, err
}

func classify(o delivery.Outcome) (string, string) {
	switch o.Kind {
	case delivery.OutcomeOK:
		return "succeeded", ""
	case delivery.OutcomeUnknown:
		return "unknown", "outcome_unknown"
	case delivery.OutcomeGone, delivery.OutcomeThreadLost:
		return "failed", "gone"
	case delivery.OutcomeEditWindowClosed:
		return "failed", "edit_window_closed"
	case delivery.OutcomeRetryAfter:
		return "failed", "rate_limited"
	case delivery.OutcomeTransient:
		return "failed", "unavailable"
	default:
		if o.Status == http.StatusForbidden || o.Status == http.StatusUnauthorized {
			return "failed", "access_denied"
		}
		return "failed", "refused"
	}
}

func (w *work) finish(ctx context.Context, o delivery.Outcome) (Operation, error) {
	var out Operation
	err := w.transaction(ctx, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		session, err := w.s.lockBoundSession(ctx, q, w.r, w.id)
		if err != nil {
			return err
		}
		w.session = session
		if err := w.expire(ctx, q); err != nil {
			return err
		}
		op, err := w.readOperation(ctx, q)
		if err != nil {
			return err
		}
		if op.State != "started" || op.StartedBy.String != w.s.ReplicaID() {
			w.op = op
			out, err = w.report(ctx, q)
			return err
		}
		state, reason := classify(o)
		now := w.s.Business.Now().UTC()
		arg := dbgen.FinishMessageTestOperationParams{OrgID: w.s.OrgID, SessionID: session.ID,
			OperationID: op.ID, ReplicaID: w.s.ReplicaID(), Now: now, Outcome: state, Reason: reason}
		if state == "succeeded" && op.Intent != "remove" {
			address := dbgen.MessageTestPost{MessageID: o.MessageID, PublishedAt: op.StartedAt.Time,
				ThreadRef: pgtype.Text{String: o.ThreadRef, Valid: o.ThreadRef != ""}}
			var id int64
			if op.Slot == "root" {
				id, err = recordRoot(ctx, q, op, address, now)
			} else {
				id, err = w.reply.record(ctx, q, op, address, now)
			}
			if err != nil {
				return err
			}
			arg.ConfirmedPostID = pgtype.Int8{Int64: id, Valid: true}
		}
		arg.RealNow = w.s.Real.Now().UTC()
		finished, err := q.FinishMessageTestOperation(ctx, arg)
		if err != nil {
			return err
		}
		w.beforeCommit = func() error {
			if !w.s.Real.Now().Before(op.ClaimUntil.Time) || !w.s.Business.Now().Before(session.LastActivityAt.Add(idleTimeout)) {
				return ErrSession
			}
			return nil
		}
		out = result(session.PublicID, finished, true)
		return w.recordOutcome(ctx, q, finished)
	})
	return out, err
}

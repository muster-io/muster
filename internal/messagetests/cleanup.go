// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messagetests

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/messagetests/dbgen"
	"github.com/muster-io/muster/internal/publicid"
)

// Cleanup describes the current state of every confirmed address. No
// external ID, request key or credential is part of the public result.
type Cleanup struct {
	SessionID                      string
	Items                          []Removal
	RemainingCount, UnlocatedCount int64
}

type Removal struct {
	Slot, State                  string
	RootGeneration, SlotRevision int64
	DiscussionCopy, Current      bool
}

func removed(state string) bool {
	return state == "removed" || state == "absent" || state == "removed_or_absent"
}

// A plan exists only under the session lock. Resolve parents by generation,
// never by the current root or by an unscoped messenger ID.
type removalCandidate struct {
	post    dbgen.MessageTestPost
	address replyAddress
	source  []byte
	blocked bool
}

type cleanupPlan struct {
	view       Cleanup
	candidates []removalCandidate
	last       dbgen.MessageTestOperation
}

func planCleanup(s dbgen.MessageTestSession, posts []dbgen.MessageTestPost, sources []dbgen.ListMessageTestCleanupSourcesRow,
	last dbgen.MessageTestOperation) (cleanupPlan, error) {
	plan := cleanupPlan{view: Cleanup{SessionID: s.PublicID, Items: make([]Removal, 0, len(posts))}, last: last}
	roots := make(map[int64]dbgen.MessageTestPost)
	copies := make(map[int64]dbgen.MessageTestPost)
	children := make(map[int64]bool)
	source := make(map[int64]dbgen.ListMessageTestCleanupSourcesRow)
	for _, row := range sources {
		if row.PostID.Valid {
			// Only the last confirmed write identifies this revision. Later
			// uncertain edits add permission checks at the same address.
			if row.State == "succeeded" {
				source[row.PostID.Int64] = row
			}
			continue
		}
		plan.view.UnlocatedCount++
		if row.Slot != "root" {
			children[row.RootGeneration] = true
		}
	}
	for _, p := range posts {
		switch p.Slot {
		case "root":
			roots[p.RootGeneration] = p
		case "discussion_copy":
			copies[p.RootGeneration] = p
		default:
			if !removed(p.RemovalState) {
				children[p.RootGeneration] = true
			}
		}
	}
	for _, p := range posts {
		g := p.RootGeneration
		root, copyPost := roots[g], copies[g]
		if root.ID == 0 || p.MessageID == "" || g > s.RootGeneration || p.OrgID != s.OrgID || p.SessionID != s.ID {
			return cleanupPlan{}, ErrSlotConflict
		}
		c := removalCandidate{post: p}
		original := p
		item := Removal{RootGeneration: g, Slot: p.Slot, SlotRevision: p.Revision, Current: p.IsCurrent, State: p.RemovalState}
		if last.PostID.Valid && last.PostID.Int64 == p.ID && (last.State == "accepted" || last.State == "started") {
			item.State = last.State
		}
		switch p.Slot {
		case "root":
			// A Mattermost root is checked for absence but never deleted.
			c.blocked = children[g] && s.Channel != destinations.TypeMattermost ||
				s.Channel == destinations.TypeTelegram && !removed(copyPost.RemovalState)
		case "discussion_copy":
			if s.Channel != destinations.TypeTelegram || !p.InDiscussion || !p.ThreadRef.Valid || p.ThreadRef.String != root.MessageID {
				return cleanupPlan{}, ErrSlotConflict
			}
			original = root
			item.Slot, item.DiscussionCopy = "root", true
			c.address = replyAddress{parent: root.MessageID, thread: p.ThreadRef.String, discussion: true}
			c.blocked = children[g]
		default:
			discussion, bridge := s.Channel == destinations.TypeTelegram, s.Channel == destinations.TypeBridge
			if discussion != p.InDiscussion || !p.ThreadRef.Valid || p.ThreadRef.String == "" ||
				discussion && p.ThreadRef.String != copyPost.MessageID ||
				!discussion && !bridge && p.ThreadRef.String != root.MessageID {
				return cleanupPlan{}, ErrSlotConflict
			}
			c.address = replyAddress{parent: root.MessageID, thread: p.ThreadRef.String, discussion: discussion, bridge: bridge}
		}
		// The last confirmed write to this address, including an edit,
		// must account for the exact current revision and source.
		row := source[original.ID]
		generation := row.RootGeneration
		if row.Slot == "root" && row.Intent != "update" {
			generation++
		}
		if row.Slot != original.Slot || generation != g || row.SlotRevision+1 != original.Revision || len(row.SourceAccess) == 0 {
			return cleanupPlan{}, ErrSlotConflict
		}
		c.source = row.SourceAccess
		plan.view.Items = append(plan.view.Items, item)
		if !removed(p.RemovalState) {
			plan.view.RemainingCount++
			if !c.blocked {
				plan.candidates = append(plan.candidates, c)
			}
		}
	}
	return plan, nil
}

// Sign the ordered confirmed bindings, including retired posts and copies.
// Delivery outcomes and timestamps never change the selection the user saw.
// A lost creation with no ID cannot add an address to this revision.
func (s *Service) cleanupRevision(session dbgen.MessageTestSession, posts []dbgen.MessageTestPost) (string, error) {
	type address struct {
		ID, Generation, Revision int64
		Slot, Message, Thread    string
		Discussion, Current      bool
	}
	bindings := make([]address, len(posts))
	for i, p := range posts {
		bindings[i] = address{p.ID, p.RootGeneration, p.Revision, p.Slot, p.MessageID, p.ThreadRef.String, p.InDiscussion, p.IsCurrent}
	}
	return s.sign(session.BindingKeyID, struct {
		Cleanup string
		Binding []byte
		Posts   []address
	}{session.PublicID, session.BindingDigest, bindings}, "")
}

func (w *work) readCleanup(ctx context.Context, q *dbgen.Queries, optional bool) (cleanupPlan, error) {
	s := w.session
	posts, err := q.ListMessageTestCleanupPosts(ctx, dbgen.ListMessageTestCleanupPostsParams{OrgID: s.OrgID, SessionID: s.ID})
	if err != nil {
		return cleanupPlan{}, err
	}
	w.cleanupRevision, err = w.s.cleanupRevision(s, posts)
	if err != nil {
		return cleanupPlan{}, err
	}
	last, err := q.LastMessageTestRemoval(ctx, dbgen.LastMessageTestRemovalParams{OrgID: s.OrgID, SessionID: s.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		if optional {
			return cleanupPlan{}, nil
		}
	} else if err != nil {
		return cleanupPlan{}, err
	}
	sources, err := q.ListMessageTestCleanupSources(ctx, dbgen.ListMessageTestCleanupSourcesParams{OrgID: s.OrgID, SessionID: s.ID})
	if err != nil {
		return cleanupPlan{}, err
	}
	// Keep every possible source through acceptance and the checks after
	// the limiter wait. The signed revision alone only identifies addresses.
	for _, row := range sources {
		w.replySources = append(w.replySources, row.SourceAccess)
	}
	return planCleanup(s, posts, sources, last)
}

// Use the same digest for a manual request across its address attempts.
// Only the first key is caller-chosen. Internal keys are independent of
// every public key and are never returned by the API.
type cleanupPass struct {
	key, revision string
	digest        [sha256.Size]byte
	after         int64
	tried         map[int64]bool
	stop          bool
}

func newCleanupPass(key, revision string) *cleanupPass {
	digest := sha256.Sum256([]byte("remove\x00" + key + "\x00" + revision))
	return &cleanupPass{key: key, revision: revision, digest: digest, tried: make(map[int64]bool)}
}

func (c removalCandidate) fingerprint() []byte {
	// The full session binding is verified separately. Use a fixed tuple
	// of strings to distinguish opaque addresses without delimiters.
	data, _ := json.Marshal([3]string{c.post.MessageID, c.address.parent, c.address.thread})
	sum := sha256.Sum256(data)
	return sum[:]
}

func (p cleanupPlan) selectOperation(op dbgen.MessageTestOperation) (replyAddress, dbgen.MessageTestPost, error) {
	for _, c := range p.candidates {
		post := c.post
		if op.ID == p.last.ID && op.PostID.Valid && post.ID == op.PostID.Int64 && post.RootGeneration == op.RootGeneration &&
			post.Revision == op.SlotRevision && post.Slot == op.Slot && bytes.Equal(c.fingerprint(), op.ContentDigest) &&
			bytes.Equal(c.source, op.SourceAccess) {
			return c.address, post, nil
		}
	}
	return replyAddress{}, dbgen.MessageTestPost{}, ErrSlotConflict
}

// next accepts at most one address per transaction. A competing send,
// edit or manual cleanup ends this pass, even if it already finished.
func (pass *cleanupPass) next(ctx context.Context, q *dbgen.Queries, w *work, plan cleanupPlan) (bool, error) {
	s := w.session
	if pass.stop {
		return false, nil
	}
	if pass.after == 0 {
		prior, err := q.MessageTestOperationByKey(ctx, dbgen.MessageTestOperationByKeyParams{
			OrgID: s.OrgID, SessionID: s.ID, OperationKey: pass.key})
		if err == nil {
			if prior.Intent != "remove" || !bytes.Equal(prior.RequestDigest, pass.digest[:]) {
				return false, ErrKeyConflict
			}
			pass.stop = true
			if plan.last.State != "accepted" || !bytes.Equal(plan.last.RequestDigest, pass.digest[:]) {
				return false, nil
			}
			w.op = plan.last
			w.reply, w.post, err = plan.selectOperation(w.op)
			return err == nil, err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return false, err
		}
		// A previous request with no eligible address stored no key.
		// Never allow that request to target later publications or edits.
		if pass.revision != w.cleanupRevision {
			return false, ErrSlotConflict
		}
		busy, err := q.MessageTestSlotBusy(ctx, dbgen.MessageTestSlotBusyParams{OrgID: s.OrgID, SessionID: s.ID, Slot: "root"})
		if err != nil {
			return false, err
		}
		if busy {
			return false, ErrSlotConflict
		}
	} else {
		// A late Telegram copy can change the address set without an
		// intervening operation. Report progress and end this pass.
		if pass.revision != w.cleanupRevision {
			return false, nil
		}
		changed, err := q.MessageTestCleanupSuperseded(ctx, dbgen.MessageTestCleanupSupersededParams{
			OrgID: s.OrgID, SessionID: s.ID, AfterOperationID: pass.after})
		if err != nil || changed || plan.last.State == "started" || plan.last.State == "accepted" {
			return false, err
		}
	}
	for _, c := range plan.candidates {
		if pass.tried[c.post.ID] {
			continue
		}
		key := pass.key
		if pass.after != 0 {
			key = rand.Text()
		}
		original, err := json.Marshal(w.r.auditContext())
		if err != nil {
			return false, err
		}
		w.post, w.reply = c.post, c.address
		w.op, err = q.AcceptMessageTestOperation(ctx, dbgen.AcceptMessageTestOperationParams{
			OrgID: s.OrgID, SessionID: s.ID, PublicID: publicid.New(publicid.MessageTestOperation), OperationKey: key,
			RequestDigest: pass.digest[:], ContentDigest: c.fingerprint(), SourceAccess: c.source, AuditContext: original,
			Intent: "remove", Slot: c.post.Slot, RootGeneration: c.post.RootGeneration, SlotRevision: c.post.Revision,
			PostID: pgtype.Int8{Int64: c.post.ID, Valid: true}, Now: w.s.Business.Now().UTC()})
		if err != nil {
			return false, err
		}
		pass.after, pass.tried[c.post.ID] = w.op.ID, true
		return true, w.audit(w.op)
	}
	return false, nil
}

// Cleanup is driven exclusively by this request. No poller, read or idle
// sweep calls the messenger. Never hold a session lock across HTTP.
func (s *Service) Cleanup(ctx context.Context, r Request, id, key, revision string) (Cleanup, error) {
	w := &work{s: s, r: r, id: id, editor: true}
	if _, err := w.preview(ctx); err != nil {
		return Cleanup{}, err
	}
	pass := newCleanupPass(key, revision)
	for {
		var plan cleanupPlan
		var dispatch bool
		w.replySources = nil
		err := w.load(ctx, false, func(tx pgx.Tx) error {
			q := dbgen.New(tx)
			if err := w.expire(ctx, q); err != nil {
				return err
			}
			if err := bindCopies(ctx, q, w.session); err != nil {
				return err
			}
			var err error
			plan, err = w.readCleanup(ctx, q, false)
			if err != nil {
				return err
			}
			// The session alone does not carry every possible source. Check
			// the locked selection before accepting or resuming any removal.
			if err := w.check(ctx, tx); err != nil {
				return err
			}
			dispatch, err = pass.next(ctx, q, w, plan)
			return err
		})
		if err != nil {
			return Cleanup{}, err
		}
		if !dispatch {
			return plan.view, nil
		}
		out, err := w.dispatch(ctx, delivery.EditorRoot{})
		if err != nil {
			return Cleanup{}, err
		}
		if out.State == "accepted" || out.State == "started" {
			pass.stop = true
		}
	}
}

// Only confirmed removal of a previously unfinished address can renew
// activity. A 204 is the combined v1 result even after a lost response.
func removalState(op dbgen.MessageTestOperation, channel string) string {
	switch op.State {
	case "succeeded":
		if channel == destinations.TypeBridge {
			return "removed_or_absent"
		}
		return "removed"
	case "failed":
		switch op.Reason {
		case "gone":
			return "absent"
		case "unsupported", "edit_window_closed":
			return "unsupported"
		case "rate_limited", "unavailable":
			return "retryable"
		default:
			return "inaccessible"
		}
	default:
		return op.State
	}
}

func (w *work) recordOutcome(ctx context.Context, q *dbgen.Queries, op dbgen.MessageTestOperation) error {
	if op.Intent == "remove" {
		state := removalState(op, w.session.Channel)
		n, err := q.RecordMessageTestRemoval(ctx, dbgen.RecordMessageTestRemovalParams{
			OrgID: op.OrgID, SessionID: op.SessionID, OperationID: op.ID, PostID: op.PostID.Int64, RemovalState: state})
		if err := changedOne(n, err); err != nil {
			return err
		}
		if state == "removed" {
			now := op.FinishedAt.Time
			n, err = q.RenewMessageTestCleanup(ctx, dbgen.RenewMessageTestCleanupParams{
				OrgID: op.OrgID, SessionID: op.SessionID, PostID: op.PostID.Int64, Now: now, IdleBefore: now.Add(-idleTimeout)})
			if err := changedOne(n, err); err != nil {
				return err
			}
		}
	}
	return w.audit(op)
}

func (w *work) removalAddress() delivery.EditorRemoval {
	bot := w.probe.bot.ID
	if w.session.Channel == destinations.TypeBridge {
		// One bot per Connection. The private binding already verified
		// the token of this very client. Bridge v1 has no public bot ID.
		bot = w.b.Connection.PublicID
	}
	address := delivery.EditorRemoval{ChatID: w.session.ChatID, BotID: bot, MessageID: w.post.MessageID,
		ParentID: w.reply.parent, ThreadRef: w.reply.thread, DiscussionCopy: w.post.Slot == "discussion_copy"}
	if w.reply.discussion {
		address.DiscussionChatID = w.session.DiscussionChatID
	}
	return address
}

func (w *work) removalCheck(ctx context.Context) (string, error) {
	if w.client.Mattermost != nil {
		// A GET can prove absence but cannot make a root DELETE atomic
		// with checking for replies. Only individual replies may proceed.
		if reason, err := w.checkPost(ctx, w.post.MessageID, w.reply.parent); err != nil || reason != "" {
			return reason, err
		}
		if w.post.Slot == "root" {
			return "unsupported", nil
		}
	}
	c := w.probe.target.Capabilities
	switch w.post.Slot {
	case "discussion_copy":
		if !c.DeleteDiscussionCopy {
			return "access_denied", nil
		}
	case "root":
		if !c.DeleteRoot {
			return "unsupported", nil
		}
	default:
		if !c.DeleteReply {
			return "unsupported", nil
		}
	}
	return "", nil
}

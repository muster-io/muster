// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messagetests

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/messagetests/dbgen"
)

var (
	ErrEventMismatch     = errors.New("the selected event does not match the rendered reply")
	ErrRootRequired      = errors.New("a test reply requires a confirmed root")
	ErrThreadUnavailable = errors.New("the test Thread has no verified address")
)

// Require the semantic event block of the selected preview before any
// operation is accepted. Never pass the preview's root as a reply.
func matchesReply(m messages.Message, slot string) bool {
	return messages.ThreadSupported(slot) && m.Kind == messages.KindReply && len(m.Blocks) != 0 &&
		m.Blocks[0].Kind == "thread_event" && m.Blocks[0].Source == slot
}

// The update handler can learn a copy on another replica before the
// channel answers. Only a confirmed post in this session can acquire it.
// A late copy of a former generation stays available for cleanup alone.
func bindCopies(ctx context.Context, q *dbgen.Queries, s dbgen.MessageTestSession) error {
	if s.Channel != destinations.TypeTelegram || s.RootGeneration == 0 {
		return nil
	}
	_, err := q.BindMessageTestDiscussionCopies(ctx, dbgen.BindMessageTestDiscussionCopiesParams{
		OrgID: s.OrgID, SessionID: s.ID})
	return err
}

// An unsuccessful attempt may have selected a different source. Verify
// the current posts as well as every operation disclosed by this read.
func (w *work) currentReplySources(ctx context.Context, q *dbgen.Queries, slot string) error {
	var err error
	w.replySources, err = q.ListMessageTestReplySources(ctx, dbgen.ListMessageTestReplySourcesParams{
		OrgID: w.session.OrgID, SessionID: w.session.ID, RootGeneration: w.session.RootGeneration, Slot: slot})
	return err
}

func (w *work) readReplies(ctx context.Context, q *dbgen.Queries) error {
	s := w.session
	if s.RootGeneration == 0 {
		return nil
	}
	if err := bindCopies(ctx, q, s); err != nil {
		return err
	}
	ops, err := q.ListMessageTestReplyOperations(ctx, dbgen.ListMessageTestReplyOperationsParams{
		OrgID: s.OrgID, SessionID: s.ID, RootGeneration: s.RootGeneration})
	if err != nil || len(ops) == 0 {
		return err
	}
	if err := w.currentReplySources(ctx, q, ""); err != nil {
		return err
	}
	for _, op := range ops {
		w.replySources = append(w.replySources, op.SourceAccess)
		w.replyOperations = append(w.replyOperations, result(s.PublicID, op, true))
	}
	return nil
}

// parent is always the confirmed publication. thread identifies the
// discussion copy on Telegram, the root on Mattermost and Slack, and
// the opaque reference on Bridge. Only a first Bridge send can lack it.
type replyAddress struct {
	parent, thread     string
	discussion, bridge bool
}

// Resolve only under the session lock. No client-provided address, lost
// publication or prior generation can supply a parent or an edit target.
func resolveReply(ctx context.Context, q *dbgen.Queries, s dbgen.MessageTestSession, slot, intent string, revision int64) (
	replyAddress, dbgen.MessageTestPost, error) {
	var none dbgen.MessageTestPost
	if !messages.ThreadSupported(slot) {
		return replyAddress{}, none, ErrSlotConflict
	}
	current := func(name string) (dbgen.MessageTestPost, error) {
		p, err := q.CurrentMessageTestPost(ctx, dbgen.CurrentMessageTestPostParams{
			OrgID: s.OrgID, SessionID: s.ID, RootGeneration: s.RootGeneration, Slot: name})
		if errors.Is(err, pgx.ErrNoRows) {
			return none, nil
		}
		return p, err
	}
	root, err := current("root")
	if err != nil {
		return replyAddress{}, none, err
	}
	if root.ID == 0 || root.RemovalState != "pending" {
		return replyAddress{}, none, ErrRootRequired
	}
	if root.Revision != s.RootRevision {
		return replyAddress{}, none, ErrSlotConflict
	}
	a := replyAddress{parent: root.MessageID, thread: root.MessageID}
	switch s.Channel {
	case destinations.TypeTelegram:
		copyPost, err := current("discussion_copy")
		if err != nil {
			return replyAddress{}, none, err
		}
		if copyPost.ID == 0 || !copyPost.InDiscussion || copyPost.RemovalState != "pending" ||
			!copyPost.ThreadRef.Valid || copyPost.ThreadRef.String != a.parent {
			return replyAddress{}, none, ErrThreadUnavailable
		}
		a.thread, a.discussion = copyPost.MessageID, true
	case destinations.TypeBridge:
		a.thread, a.bridge = root.ThreadRef.String, true
	}
	post, err := current(slot)
	if err != nil {
		return replyAddress{}, none, err
	}
	if post.Revision != revision || post.ID != 0 && (post.RemovalState != "pending" ||
		post.InDiscussion != a.discussion || !post.ThreadRef.Valid || post.ThreadRef.String == "" ||
		!a.bridge && post.ThreadRef.String != a.thread) {
		return replyAddress{}, none, ErrSlotConflict
	}
	if a.bridge && intent == "update" {
		// A subsequent reply may have returned a new Thread reference.
		// editThreadReply requires the reference from the selected reply.
		a.thread = post.ThreadRef.String
	}
	return a, post, nil
}

// record runs in the claimant's result transaction. Every conditional
// write must match exactly one row. Any conflict rolls back activity,
// the Thread reference and the address together with the result.
func (a replyAddress) record(ctx context.Context, q *dbgen.Queries, op dbgen.MessageTestOperation,
	address dbgen.MessageTestPost, now time.Time) (int64, error) {
	thread := address.ThreadRef
	if a.parent == "" || address.MessageID == "" || !thread.Valid || thread.String == "" ||
		(!a.bridge || op.Intent == "update") && thread.String != a.thread ||
		!a.discussion && address.MessageID == a.parent || a.discussion && address.MessageID == a.thread {
		return 0, ErrSlotConflict
	}
	n, err := q.ConfirmMessageTestReply(ctx, dbgen.ConfirmMessageTestReplyParams{
		OrgID: op.OrgID, SessionID: op.SessionID, Slot: op.Slot, ExpectedGeneration: op.RootGeneration,
		ExpectedRevision: op.SlotRevision, RootMessageID: a.parent, Now: now, IdleBefore: now.Add(-idleTimeout)})
	if err := changedOne(n, err); err != nil {
		return 0, err
	}
	if op.Intent == "update" {
		post, err := recordEdit(ctx, q, op)
		if err != nil {
			return 0, err
		}
		if post.MessageID != address.MessageID || post.ThreadRef != thread || post.InDiscussion != a.discussion {
			return 0, ErrSlotConflict
		}
		return post.ID, nil
	}
	if a.bridge {
		n, err = q.SetMessageTestThreadRef(ctx, dbgen.SetMessageTestThreadRefParams{
			OrgID: op.OrgID, SessionID: op.SessionID, RootGeneration: op.RootGeneration, RootMessageID: a.parent,
			PreviousRef: pgtype.Text{String: a.thread, Valid: a.thread != ""}, NextRef: thread.String})
		if err := changedOne(n, err); err != nil {
			return 0, err
		}
	}
	if op.SlotRevision != 0 {
		n, err = q.RetireMessageTestReply(ctx, dbgen.RetireMessageTestReplyParams{
			OrgID: op.OrgID, SessionID: op.SessionID, RootGeneration: op.RootGeneration, Slot: op.Slot,
			Revision: op.SlotRevision})
		if err := changedOne(n, err); err != nil {
			return 0, err
		}
	}
	post, err := q.RecordMessageTestPost(ctx, dbgen.RecordMessageTestPostParams{
		OrgID: op.OrgID, SessionID: op.SessionID, Slot: op.Slot, RootGeneration: op.RootGeneration,
		Revision: op.SlotRevision + 1, InDiscussion: a.discussion, MessageID: address.MessageID,
		ThreadRef: thread, PublishedAt: address.PublishedAt})
	return post.ID, err
}

func changedOne(n int64, err error) error {
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrSlotConflict
	}
	return nil
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
)

// Thread replies (C-11.FR-4, FR-5): follow-ups under a Root message, sent by the delivery worker once the Root message
// exists, one delivery's replies in id order. A collecting batch of new Alerts closes when its Thread batching window
// ends; a reply lists at most delivery.thread_alerts_listed new Alerts.
//
// A bridge's reply carries the last `thread_ref` its post or a reply returned, stored as the delivery's Thread anchor,
// and the idempotency key of the reply (C-22.FR-6).
//
// In Telegram (C-14.FR-3, copies.go) a reply goes to the discussion group: as a reply to the post's automatic copy
// while the Thread is attached; while it waits for the copy, at most telegram.copy_wait from the Publication, after
// which it starts a chain of replies not attached to the post, each a reply to the last, and the Thread is unattached
// with the thread_not_attached delivery event. A reply the messenger refuses because the copy is gone (thread_lost,
// F-008) is sent again at once without its reply link and makes the Thread unattached the same way.

// ReminderReached reports whether the Reminder recorded as the lifecycle event seq of the Alert Group groupID reached
// at least one Destination, read through db, the transaction of the timer (C-17.FR-5, D298): a Thread reply carrying it
// was sent, or its reminder event was delivered to an events-mode outgoing webhook. It is the groups.ReminderCheck of
// the runtime.
func (s *Service) ReminderReached(ctx context.Context, db groups.DBTX, groupID, seq int64) (bool, error) {
	reached, err := s.store.queries(db).ReminderReached(ctx, dbgen.ReminderReachedParams{OrgID: s.orgID,
		AlertGroupID: groupID, Seq: seq})
	if err != nil {
		return false, fmt.Errorf("check whether reminder %d of alert group %d reached a destination: %w", seq, groupID,
			err)
	}
	return reached, nil
}

// claimReplies is the claim of the due Thread replies of an Organization, in the order of ClaimDueReplies: the
// earliest first. A non-zero until claims only the replies due by then. A reply's attempt is keyed by the Root message
// of its delivery, so that the replies of one delivery go one after another, each prepared once the one before it
// recorded its outcome and its `thread_ref` (Round).
func (w *Worker) claimReplies(until time.Time) claimFunc {
	return w.claimReplyBatch(until, nil)
}

// Take one turn at a time on each Connection with a direct edit due.
// Claim other Connections before waiting for any of these lines to clear.
// Each fresh comparison uses the same time and count bounds.
type editVisit struct {
	flight  *flight
	hidden  editStops
	left    int64
	pending []int64
	trimmed bool
}

// An edit behind a send still precedes later replies and configuration
// edits on this Connection. Keep its due time for the worker's next wake.
type editStops struct {
	connections []int64
	through     []time.Time
}

func (v *editVisit) again(ctx context.Context, full bool) bool {
	if len(v.pending) == 0 {
		return full
	}
	v.pending = v.flight.busyLines(ctx, v.pending, !full && !v.trimmed)
	v.trimmed = false
	return ctx.Err() == nil
}

func (w *Worker) claimReplyBatch(until time.Time, visit *editVisit) claimFunc {
	return func(ctx context.Context, org int64) ([]claimedRow, error) {
		dests, conns := refusedOf(ctx)
		var activeDeliveries []int64
		var owners map[attemptKey]string
		var inFlight int
		var hidden editStops
		var pending []int64
		if visit != nil {
			// Each live pass compares the free lines afresh. Leave busy
			// ones out of both claims so they cannot fill the batch again.
			if until.IsZero() {
				visit.left = -1
				visit.pending = visit.flight.busyLines(ctx, visit.pending, false)
			}
			activeDeliveries, owners, inFlight = visit.flight.replyBlockers()
			conns = append(conns, visit.pending...)
		}
		var trimmed bool
		var edits []dbgen.LockDueDirectEditsRow
		live := visit != nil && until.IsZero()
		owner := w.Lease.Owner + "/" + rand.Text()
		rows, err := db.Claim(ctx, w.Store.begin, w.Lease, w.batch(), func(ctx context.Context, tx pgx.Tx, p db.ClaimParams) ([]dbgen.ClaimDueRepliesRow, error) {
			q := w.Store.queries(tx)
			due := dueBy(p.Due, until)
			var stopAt []time.Time
			var stopConnections []int64
			busy := map[int64]bool{}
			if w.DirectPages != nil && (visit == nil || visit.left != 0) {
				limit := int64(p.Limit)
				if until.IsZero() {
					// One head per Connection. Each earlier attempt can
					// exclude at most one, and only this goroutine starts calls.
					limit += int64(inFlight)
				} else if visit != nil && visit.left > 0 {
					limit = min(limit, visit.left)
				}
				var err error
				edits, err = q.LockDueDirectEdits(ctx, dbgen.LockDueDirectEditsParams{OrgID: org, Due: due, Now: p.Now,
					SkipConnections: conns, Lim: limit, Live: live})
				if err != nil {
					return nil, err
				}
				eligible := edits[:0]
				for _, edit := range edits {
					// Every head precedes later replies, even one skipped
					// under a lock. In the live pass an earlier reply on
					// any busy line must also leave the batch to free lines.
					stopConnections = append(stopConnections, edit.ConnectionID)
					stopAt = append(stopAt, edit.DueAt)
					if (until.IsZero() || !edit.Hidden) && gateOf(ctx).busy(edit.ConnectionID) {
						busy[edit.ConnectionID] = true
					}
					if edit.Deferred {
						pending = append(pending, edit.ConnectionID)
						continue
					}
					if !edit.Hidden {
						eligible = append(eligible, edit)
						continue
					}
					// A due Page can hide an edit without holding a lease.
					// Wait only for a live lease owned by this round.
					hidden.connections = append(hidden.connections, edit.ConnectionID)
					hidden.through = append(hidden.through, edit.DueAt)
					key := attemptKey{id: edit.ConnectionID, group: edit.UserID}
					if edit.Blocker == "" {
						// A Page is due and has no lease. Leave its token
						// free even if a reply predates this edit.
						conns = append(conns, edit.ConnectionID)
					} else if owners[key] == edit.Blocker {
						hookOf(ctx)(roundWaits, edit.ID)
						pending = append(pending, edit.ConnectionID)
						busy[edit.ConnectionID] = true
					}
				}
				edits = eligible
				// The live pass has only one batch. Remove busy lines
				// before SQL compares the remaining heads with replies.
				// The bounded visit instead repeats a trimmed claim.
				free := edits[:0]
				for _, edit := range edits {
					if until.IsZero() {
						// Remember every live head before either batch limit.
						// Even a reply on a different Connection can take
						// its place, leaving the edit ahead of configuration.
						if !slices.Contains(pending, edit.ConnectionID) {
							pending = append(pending, edit.ConnectionID)
						}
						if busy[edit.ConnectionID] {
							continue
						}
					}
					if len(free) == int(p.Limit) {
						continue
					}
					free = append(free, edit)
				}
				edits = free
			}
			for id := range busy {
				conns = append(conns, id)
			}
			claim := dbgen.ClaimDueRepliesParams{
				OrgID: org, Owner: p.Owner, LeaseUntil: p.LeaseUntil, Due: due, Now: p.Now,
				SkipDestinations: dests, SkipConnections: conns, Lim: p.Limit,
				StopConnections: stopConnections, StopAt: stopAt, ActiveDeliveries: activeDeliveries,
			}
			var replies []dbgen.ClaimDueRepliesRow
			for {
				claim.EditTimes = claim.EditTimes[:0]
				for _, edit := range edits {
					claim.EditTimes = append(claim.EditTimes, edit.DueAt)
				}
				part, err := q.ClaimDueReplies(ctx, claim)
				if err != nil {
					return nil, err
				}
				replies = append(replies, part...)
				// Replies win ties. If one of them took the turn, compare
				// the edit again once the answer has been recorded.
				limit, chosen := int64(claim.Lim), int64(len(part))
				for _, r := range part {
					claim.Lim-- // only leased replies take places in the batch
					chosen = max(chosen, r.ChosenCount)
					if slices.Contains(stopConnections, r.ConnectionID) {
						busy[r.ConnectionID] = true
						claim.SkipConnections = append(claim.SkipConnections, r.ConnectionID)
						if !slices.Contains(pending, r.ConnectionID) {
							pending = append(pending, r.ConnectionID)
						}
					}
				}
				n := min(int64(len(edits)), limit-chosen)
				visible := edits[:0]
				for _, edit := range edits[:n] {
					if busy[edit.ConnectionID] {
						if !slices.Contains(pending, edit.ConnectionID) {
							pending = append(pending, edit.ConnectionID)
						}
						continue
					}
					visible = append(visible, edit)
				}
				trimmed = chosen+n == limit && len(visible) < int(claim.Lim)
				if !live || !trimmed || len(part) == 0 {
					edits = visible
					break
				}
				// Several replies or a reply and an edit on the same line
				// can take just one turn. Fill the live batch in this
				// transaction, excluding those lines. Each comparison
				// reserves at least one more place for a leased reply.
				for _, edit := range edits[n:] {
					if !busy[edit.ConnectionID] {
						visible = append(visible, edit)
					}
				}
				edits = visible
			}
			if len(edits) > 0 {
				ids := make([]int64, len(edits))
				for i, edit := range edits {
					ids[i] = edit.ID
				}
				if _, err := q.LeaseDirectEdits(ctx, dbgen.LeaseDirectEditsParams{OrgID: org, Owner: owner, LeaseUntil: p.LeaseUntil, Ids: ids}); err != nil {
					return nil, err
				}
			}
			return replies, nil
		})
		if err != nil {
			if directConflict(err) {
				return nil, nil
			}
			return nil, fmt.Errorf("claim the due thread replies and direct message edits: %w", err)
		}
		if visit != nil {
			visit.hidden = hidden
			visit.trimmed = trimmed
			visit.pending = append(visit.pending, pending...)
		}
		slices.SortFunc(rows, func(a, b dbgen.ClaimDueRepliesRow) int {
			return cmp.Or(a.NextAttemptAt.Compare(b.NextAttemptAt), cmp.Compare(a.ID, b.ID))
		})
		out := make([]claimedRow, 0, len(rows)+len(edits))
		for len(rows) > 0 || len(edits) > 0 {
			if len(edits) > 0 && (len(rows) == 0 || edits[0].DueAt.Before(rows[0].NextAttemptAt)) {
				e := edits[0]
				row := directClaimed(dbgen.ClaimDueDirectMessagesRow{ID: e.ID, ConnectionID: e.ConnectionID, UserID: e.UserID, AlertGroupID: e.AlertGroupID}, owner, true)
				// The bounded visit compares the next head after this turn.
				// The live pass already remembered the Connection above.
				if visit != nil && !until.IsZero() {
					visit.pending = append(visit.pending, e.ConnectionID)
					if visit.left < 0 {
						visit.left = e.DueCount
					}
					visit.left--
				}
				out = append(out, row)
				edits = edits[1:]
			} else {
				r := rows[0]
				out = append(out, claimedRow{id: r.ID, key: attemptKey{id: r.DeliveryID}})
				rows = rows[1:]
			}
		}
		return out, nil
	}
}

// replyAttempt is a Thread reply that has its tokens and is about to be sent: under root, and as a link of an
// unattached Telegram chain when chain is set; anchor is the copy its Thread was attached to when it was prepared.
type replyAttempt struct {
	row         dbgen.GetLeasedReplyRow
	destination Destination
	call        Call
	message     Message
	root        Root
	chain       bool
	anchor      string
	// resolved are the Mentions of a Loud reply, whose people its delivery records (C-28.FR-3).
	resolved mentions.Result
	// paged are the public ids of the people of a Page's reply by users.id, for the people its Mention line leaves
	// out (reached).
	paged map[int64]string
	// page names the Page of a Page's reply in place of an entry, for the Team mention or everyone in the chat that
	// its Mention line leaves out (recordMentions); zero for another reply.
	page MentionPage
	// after is what its render left to run once the transaction that prepared it committed.
	after []func(context.Context)
	// turn is its place on the line of its Connection in the round (gate).
	turn ticket
}

// startReply prepares one claimed Thread reply and returns the rest of its attempt, nil when there is nothing to send:
// the reply is sent and its outcome recorded; a reply that ended, sent or Not delivered, then settles its Page, and one
// attempted again does not — a Page whose replies end otherwise, dropped or withheld, is settled by the round
// (settlePages). A failure is logged and the reply is attempted again once its lease runs out.
func (w *Worker) startReply(ctx context.Context, org, id int64) func(ctx context.Context) {
	a, ok, err := w.prepareReply(ctx, org, id)
	if err != nil {
		w.replyFailed(ctx, err)
		return nil
	}
	if !ok {
		return nil
	}
	for _, f := range a.after {
		f(ctx)
	}
	a.turn = gateOf(ctx).reserve(a.destination)
	return func(ctx context.Context) {
		ended, err := w.sendReply(ctx, org, a)
		if err == nil && ended {
			w.settleReply(ctx, org, a.row)
		}
		w.replyFailed(ctx, err)
	}
}

// replyFailed logs err, the failure of an attempt of a Thread reply, unless it is nil or ctx ended.
func (w *Worker) replyFailed(ctx context.Context, err error) {
	if err != nil && ctx.Err() == nil {
		w.Log.Log(ctx, logging.DeliveryWorkFailed, logging.F("work", "thread_reply"), logging.F("error", err.Error()))
	}
}

// prepareReply re-reads a claimed Thread reply in a short transaction, while its lease is still held, takes its tokens
// and renews the lease for the call; one without tokens waits until they are due plus TokenMargin. ok says whether to
// send it.
func (w *Worker) prepareReply(ctx context.Context, org, id int64) (replyAttempt, bool, error) {
	var a replyAttempt
	ok := false
	err := w.Store.inTxWith(ctx, func(tx dbgen.DBTX, q queries) error {
		ok = false
		realNow := w.Lease.Clocks.Real.Now().UTC()
		row, err := q.GetLeasedReply(ctx, dbgen.GetLeasedReplyParams{OrgID: org, ID: id, Owner: w.Lease.Owner,
			Now: realNow})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // the lease ran out: any replica claims it again
		}
		if err != nil {
			return fmt.Errorf("read the thread reply: %w", err)
		}
		if row.Attached && !attachReply(groups.Event(row.Event)) {
			// Its Alert Group was attached since the reply was queued — a Reminder, an ack timeout notice, an earlier
			// Page, a batch of new Alerts: its Root messages show only its line, and its Thread takes no reply but those
			// of Attach and Detach (C-37.FR-7, FR-10). A Page's is settled by the round, as any dropped one.
			if err := q.DropLeasedReply(ctx, dbgen.DropLeasedReplyParams{OrgID: org, ID: id,
				Owner: w.Lease.Owner}); err != nil {
				return fmt.Errorf("drop the thread reply of the attached alert group: %w", err)
			}
			return nil
		}
		now := w.Lease.Clocks.Business.Now().UTC()
		d := Destination{ID: row.DestinationID, PublicID: row.DestinationPublicID, Name: row.DestinationName,
			Type: row.DestinationType, Connection: int8Of(row.ConnectionID), TelegramChannel: row.TelegramChannelChatID.Int64, TelegramDiscussion: row.TelegramDiscussionChatID.Int64}
		root, chain := Root{MessageID: row.MessageID.String, ThreadAnchorID: row.ThreadAnchorID.String}, false
		if d.Type == TypeTelegram {
			var until time.Time
			if root, chain, until, err = telegramThread(ctx, q, org, row, now); err != nil {
				return err
			}
			if !until.IsZero() {
				if err := q.RescheduleReply(ctx, dbgen.RescheduleReplyParams{OrgID: org, ID: id, Owner: w.Lease.Owner,
					At: until}); err != nil {
					return fmt.Errorf("let the thread reply wait for the copy: %w", err)
				}
				return nil
			}
		}
		// Take the reply lock only after telegramThread took any copy and delivery locks. Attach can
		// cancel the reply in between, so check the lease before spending the limiter tokens.
		realNow = w.Lease.Clocks.Real.Now().UTC()
		var n int64
		if d.Type == TypeBridge && attachReply(groups.Event(row.Event)) {
			// The local delivery this reply waited for may have left a
			// replacement pending. A NULL argument would skip the check
			// when Gone cleared the message id.
			n, err = q.RenewHeldReplyLease(ctx, dbgen.RenewHeldReplyLeaseParams{OrgID: org, ID: id,
				DeliveryID: row.DeliveryID, BridgeRoot: pgtype.Text{String: root.MessageID, Valid: true}, Owner: w.Lease.Owner,
				Now: realNow, LeaseUntil: realNow.Add(w.Lease.Duration)})
		} else {
			n, err = q.RenewReplyLease(ctx, dbgen.RenewReplyLeaseParams{OrgID: org, ID: id, Owner: w.Lease.Owner,
				Now: realNow, LeaseUntil: realNow.Add(w.Lease.Duration)})
		}
		if err != nil {
			return fmt.Errorf("renew the lease of the thread reply: %w", err)
		}
		if n == 0 {
			return nil
		}
		t, err := takeTokens(ctx, q, org, subjectOf(d), now)
		if err != nil {
			return err
		}
		if !t.ok {
			if err := q.RescheduleReply(ctx, dbgen.RescheduleReplyParams{OrgID: org, ID: id, Owner: w.Lease.Owner,
				At: t.due.Add(TokenMargin)}); err != nil {
				return fmt.Errorf("reschedule the thread reply: %w", err)
			}
			noteRefused(ctx, d, t, false)
			return nil
		}
		g := GroupView{ID: row.AlertGroupID, PublicID: row.AlertGroupPublicID, Number: row.Number, Title: row.Title,
			Status: groups.Status(row.Status), Urgent: row.Urgent}
		ms := make([]groups.Mention, len(row.Mentions))
		for i, m := range row.Mentions {
			ms[i] = groups.Mention(m)
		}
		var seq int64
		if len(row.EventSeqs) > 0 {
			seq = row.EventSeqs[0]
		}
		var msg Message
		var webhook *WebhookCall
		var pending []func(context.Context)
		var fallbacks []string
		var pr pageOfReply
		if row.PageID.Valid {
			if pr, err = w.pageReply(ctx, tx, q, org, row, d); err != nil {
				return err
			}
		}
		page := pr.input
		since := now.Add(-24 * time.Hour * time.Duration(row.RetentionAlertDetailsDays))
		var cached replyProfile
		if r, ok := w.Renderer.(MessageRenderer); ok && r.UsesPinnedPresentations() && !sendsRequests(d.Type) {
			cached = replyProfileFor(org, row, since, page != nil && page.Mentioned)
		}
		if sendsRequests(d.Type) {
			// The request templates render the Alert Group's latest Desired state and the event the reply carries.
			webhook = &WebhookCall{State: row.DesiredPayload, Response: responseValues(row.ResponseValues),
				ThreadOpened: row.ThreadOpened, Event: row.Event}
		} else if len(cached.Message) != 0 {
			if msg, err = messages.ReadStoredMessage(cached.Message); err != nil || !msg.HasProfile() || msg.Kind != messages.KindReply {
				return errors.New("invalid stored Thread profile")
			}
		} else if msg, err = w.Renderer.Reply(ctx, tx, ReplyView{Event: groups.Event(row.Event), Seq: seq,
			EventSeqs: row.EventSeqs, EventData: row.EventData, DetailsSince: since,
			Fingerprints: row.Fingerprints, Language: row.Language, Listed: ThreadAlertsListed, Mentions: ms,
			Markup: markupOf(d.Type), After: func(f func(context.Context)) { pending = append(pending, f) },
			Fallback: func(detail string) { fallbacks = append(fallbacks, detail) }, Page: page}, g); err != nil {
			return fmt.Errorf("render the thread reply: %w", err)
		} else if msg.HasProfile() && cached.Version == 1 {
			cached.Message = msg.StoredMessage()
			payload, _ := json.Marshal(cached)
			n, err := dbgen.New(tx).StoreReplyProfile(ctx, dbgen.StoreReplyProfileParams{OrgID: org, ID: id, Seqs: row.EventSeqs, Payload: payload, Owner: w.Lease.Owner, Now: w.Lease.Clocks.Real.Now().UTC()})
			if err != nil {
				return fmt.Errorf("store the Thread profile: %w", err)
			}
			if n == 0 {
				return nil
			}
		}
		// A Route template that failed for the reply is recorded in the Timeline as for the Root message (C-12.FR-6).
		for _, detail := range fallbacks {
			if err := q.RecordSystemEntry(ctx, groups.SystemEntry{OrgID: org, AlertGroupID: row.AlertGroupID, At: now,
				System: groups.SystemFallbackTemplateUsed, Detail: detail}); err != nil {
				return err
			}
		}
		var resolved mentions.Result
		if page != nil {
			// A Page mentions its people by their Account links, not by the Destination's Mention entries.
			resolved.Targets = pr.targets
		} else if resolved, err = w.targets(ctx, tx, org, d, row.AlertGroupID, 0, seq, groups.Loudness(row.Loudness),
			ms); err != nil {
			return err
		}
		a = replyAttempt{row: row, destination: d,
			call: Call{Class: outbound.ClassDelivery, Destination: d, Loudness: groups.Loudness(row.Loudness),
				Mentions: ms, Targets: resolved.Targets, Webhook: webhook},
			message: msg, root: root, chain: chain, anchor: root.ThreadAnchorID, resolved: resolved, paged: pr.paged,
			page: pr.page, after: pending}
		if idem, ok := w.idempotent(d.Type); ok {
			a.call.Key = idem.ReplyKey(d, row.ID)
		}
		ok = true
		return nil
	})
	return a, ok, err
}

// renewReply checks the prepared reply at its turn and, for a Bridge Attach
// or Detach, again after reading info. Either wait can outlast the lease or
// the Root message. A dropped reply has no lease even after another Detach.
func (w *Worker) renewReply(ctx context.Context, lease dbgen.RenewHeldReplyLeaseParams) *Outcome {
	lease.AtTurn = true
	lease.Now = w.Lease.Clocks.Real.Now().UTC()
	lease.LeaseUntil = lease.Now.Add(w.Lease.Duration)
	n, err := w.Store.q().RenewHeldReplyLease(ctx, lease)
	if err != nil {
		return &Outcome{NotSent: true, holdErr: fmt.Errorf("renew the lease of the thread reply at its turn: %w", err)}
	}
	if n == 0 {
		return &Outcome{NotSent: true, staleReply: true}
	}
	return nil
}

// sendReply sends a prepared Thread reply outside any transaction and records its outcome by its rule (outcomes.go);
// a markup the messenger rejects is sent again without markup, and a reply whose Thread is lost again without its reply
// link, in the same attempt. ended says whether the reply ended, sent or Not delivered, rather than waiting for
// another attempt. In a round the reply waits for its turn on the line of its Connection, and is not sent while a
// RetryAfter holds its limiter, as a delivery's call is (gate).
func (w *Worker) sendReply(ctx context.Context, org int64, a replyAttempt) (ended bool, err error) {
	ctx = outbound.WithLinks(ctx, linksOf(a.destination, &a.row.AlertGroupID))
	g := gateOf(ctx)
	held, leave, err := g.enter(ctx, a.turn, a.destination, w.Lease.Clocks.Business.Now)
	if err != nil {
		return false, err
	}
	start := w.Lease.Clocks.Real.Now()
	c := a.call
	w.guardBridge(org, &c)
	lease := dbgen.RenewHeldReplyLeaseParams{OrgID: org, ID: a.row.ID, DeliveryID: a.row.DeliveryID, Owner: w.Lease.Owner}
	if a.destination.Type == TypeBridge && attachReply(groups.Event(a.row.Event)) {
		lease.BridgeRoot = pgtype.Text{String: a.root.MessageID, Valid: true}
		checkHold := c.CheckConnectionHold
		c.CheckConnectionHold = func(ctx context.Context) *Outcome {
			held := checkHold(ctx)
			if held != nil && held.holdErr != nil {
				return held
			}
			// Even a hold reschedules the reply, so it needs a live lease.
			if stopped := w.renewReply(ctx, lease); stopped != nil {
				return stopped
			}
			return held
		}
	}
	var out Outcome
	var rejected, lost *Outcome
	if held != nil {
		out, err = w.heldCall(ctx, org, a.destination, true, *held)
		if err != nil {
			leave()
			return false, err
		}
		if lease.BridgeRoot.Valid {
			if stopped := w.renewReply(ctx, lease); stopped != nil {
				leave()
				return false, stopped.holdErr
			}
		}
	} else {
	send:
		for {
			if stopped := w.renewReply(ctx, lease); stopped != nil {
				leave()
				if stopped.holdErr != nil {
					return false, stopped.holdErr
				}
				return false, w.recordRefusals(ctx, org, a, rejected, lost)
			}
			out, err = w.nativeHold(ctx, w.Store.q(), org, a.destination)
			if err != nil {
				leave()
				return false, errors.Join(err, w.recordRefusals(ctx, org, a, rejected, lost))
			}
			if out.NotSent {
				break send
			}
			out = w.sendReplyCall(ctx, a, c)
			if out.holdErr != nil || out.staleReply {
				leave()
				return false, errors.Join(out.holdErr, w.recordRefusals(ctx, org, a, rejected, lost))
			}
			if c.Plain {
				out = plain(out)
			}
			first := out
			switch {
			case out.Kind == OutcomeThreadLost && (a.root.ThreadAnchorID != "" || a.root.ChainLastID != ""):
				lost = &first
				a.root, a.chain = Root{MessageID: a.root.MessageID}, true
			case out.Kind == OutcomeMarkupRejected:
				rejected, c.Plain = &first, true
			default:
				break send
			}
			w.attempted(ctx, a.destination, a.row.Number, kindReply, out, a.row.Attempts+1,
				w.Lease.Clocks.Real.Now().Sub(start))
		}
		out.heldUntil = g.answered(a.destination, out, w.Lease.Clocks.Business.Now())
	}
	leave()
	took := w.Lease.Clocks.Real.Now().Sub(start)
	var logs after
	err = w.Store.inTx(ctx, func(q queries) error {
		logs = nil
		var recErr error
		ended, recErr = w.recordReply(ctx, q, org, a, out, rejected, lost, &logs)
		return recErr
	})
	if held == nil {
		w.attempted(ctx, a.destination, a.row.Number, kindReply, out, a.row.Attempts+1, took)
	}
	if err != nil {
		return false, err
	}
	logs.run(ctx, w.Log)
	return ended, nil
}

// sendReplyCall is one adapter call of a prepared Thread reply; a type no adapter serves is an unknown response.
func (w *Worker) sendReplyCall(ctx context.Context, a replyAttempt, c Call) Outcome {
	if a.row.WrongTelegramChannel {
		return unverifiedTelegramPost()
	}
	adapter := w.Adapters[a.destination.Type]
	if adapter == nil {
		return Outcome{Kind: OutcomeUnknown, Error: outbound.Untrusted("no adapter for the destination type " +
			a.destination.Type)}
	}
	return adapter.Reply(ctx, c, a.root, a.message)
}

// telegramThread is where a Telegram Thread reply goes: under the copy of an attached Thread; as the next link of an
// unattached chain; or, while the Thread waits for the copy, under the copy once it is known — looked up again under
// the lock of the post, which attaches the Thread — and otherwise, after telegram.copy_wait from the Publication, as the
// first link of a chain. until is when a reply that still waits for the copy is due again, zero for one to send now.
func telegramThread(ctx context.Context, q queries, org int64, row dbgen.GetLeasedReplyRow, now time.Time) (
	Root, bool, time.Time, error) {
	root := Root{MessageID: row.MessageID.String}
	if row.WrongTelegramChannel {
		return Root{}, false, time.Time{}, nil
	}
	state, anchor, chain := row.ThreadState, row.ThreadAnchorID.String, row.ThreadChainLastID.String
	if row.ChangedDiscussion {
		state, anchor, chain = threadWaiting, "", ""
	}
	if state != threadAttached && state != threadUnattached {
		if p, ok := telegramPost(row.ConnectionID, row.TelegramChannelChatID, row.TelegramDiscussionChatID,
			row.MessageID.String); ok {
			if err := lockPost(ctx, q, p); err != nil {
				return root, false, time.Time{}, err
			}
			th, err := q.LockDeliveryThread(ctx, dbgen.LockDeliveryThreadParams{OrgID: org, ID: row.DeliveryID})
			if err != nil {
				return root, false, time.Time{}, fmt.Errorf("read the thread of the delivery: %w", err)
			}
			if !sameTelegramAddress(th, row) {
				return root, false, now, nil
			}
			state, anchor, chain = th.ThreadState, th.ThreadAnchorID.String, th.ThreadChainLastID.String
			if th.ChangedDiscussion {
				state, anchor, chain = threadWaiting, "", ""
			}
			if state != threadAttached && state != threadUnattached {
				known, err := knownCopy(ctx, q, org, p)
				if err != nil {
					return root, false, time.Time{}, err
				}
				if known != "" {
					if err := setThread(ctx, q, org, row.DeliveryID, p.discussion, threadAttached, known, "", now); err != nil {
						return root, false, time.Time{}, err
					}
					state, anchor = threadAttached, known
				}
			}
		}
	}
	switch state {
	case threadAttached:
		root.ThreadAnchorID = anchor
		return root, false, time.Time{}, nil
	case threadUnattached:
		root.ChainLastID = chain
		return root, true, time.Time{}, nil
	}
	if started := row.PublicationStartedAt; started.Valid && now.Before(started.Time.Add(CopyWait)) {
		return root, false, started.Time.Add(CopyWait).UTC(), nil
	}
	return root, true, time.Time{}, nil
}

// changesThread reports whether the outcome of a Thread reply changes its Telegram Thread: a chain link sent, or a
// lost Thread.
func changesThread(a replyAttempt, out Outcome, lost *Outcome) bool {
	return a.chain && (out.Kind == OutcomeOK || lost != nil)
}

// lockReplyDelivery locks the delivery of the Thread reply id before the reply's row, in the lock order of worker.go:
// the dispatcher locks a delivery before its Thread replies, and the record of a reply's outcome may lock or update
// its delivery after the reply — its Thread, or its Root message found deleted.
func lockReplyDelivery(ctx context.Context, q queries, org, id int64) error {
	if err := q.LockReplyDelivery(ctx, dbgen.LockReplyDeliveryParams{OrgID: org, ID: id}); err != nil {
		return fmt.Errorf("lock the delivery of the thread reply: %w", err)
	}
	return nil
}

// lockThread reads the Thread of a reply's delivery, whose row the transaction locked before the reply's
// (lockReplyDelivery), so that what it records about the Thread starts from the current one.
func lockThread(ctx context.Context, q queries, org int64, a replyAttempt) (dbgen.LockDeliveryThreadRow, error) {
	th, err := q.LockDeliveryThread(ctx, dbgen.LockDeliveryThreadParams{OrgID: org, ID: a.row.DeliveryID})
	if err != nil {
		return th, fmt.Errorf("read the thread of the delivery: %w", err)
	}
	if th.ChangedDiscussion {
		th.ThreadState, th.ThreadAnchorID, th.ThreadChainLastID = threadWaiting, pgtype.Text{}, pgtype.Text{}
	}
	return th, nil
}

// An accepted reply in an old group remains part of the history. Its
// message ID must not become an anchor or chain link in the new group.
func sameTelegramAddress(th dbgen.LockDeliveryThreadRow, row dbgen.GetLeasedReplyRow) bool {
	return !th.WrongTelegramChannel && th.MessageID == row.MessageID && th.ConnectionID == row.ConnectionID &&
		th.TelegramChannelChatID == row.TelegramChannelChatID && th.TelegramDiscussionChatID == row.TelegramDiscussionChatID
}

// recordThread records, after the outcome of a Telegram Thread reply, what it did to the Thread th, locked before:
// a chain link sent becomes the last reply of the unattached chain, and a lost Thread is unattached, its chain
// starting over; a Thread that becomes unattached records the thread_not_attached delivery event and sends the
// alert-group hint. A chain link sent while the copy was learned leaves the attached Thread alone, and a reply under
// a Root message that was published again meanwhile leaves the new Thread alone.
func (w *Worker) recordThread(ctx context.Context, q queries, org int64, a replyAttempt, th dbgen.LockDeliveryThreadRow,
	out Outcome, lost *Outcome, now time.Time) error {
	if !sameTelegramAddress(th, a.row) ||
		(th.ThreadState == threadAttached && (lost == nil || th.ThreadAnchorID.String != a.anchor)) {
		return nil
	}
	chain := ""
	if out.Kind == OutcomeOK {
		chain = out.MessageID
	}
	if err := setThread(ctx, q, org, a.row.DeliveryID, a.row.TelegramDiscussionChatID.Int64, threadUnattached, th.ThreadAnchorID.String, chain,
		now); err != nil {
		return err
	}
	if th.ThreadState == threadUnattached {
		return nil
	}
	e := Event{At: now, DestinationID: a.destination.ID, AlertGroupID: &a.row.AlertGroupID,
		Kind: EventThreadNotAttached}
	if lost != nil {
		e.Error = outbound.Untrusted(failure(*lost, "the thread was lost"))
	}
	if err := RecordEvent(ctx, q, org, e); err != nil {
		return err
	}
	return hintGroup(ctx, q, org, a.row.AlertGroupPublicID)
}

// A collected reply may outlive its details, change Destination, or meet
// an older writer. Reuse only for the exact same batch and address.
// The worker still resolves actual Mention targets at every attempt.
type replyProfile struct {
	Version                                     int
	Org, Group, Destination, DestinationVersion int64
	Channel, Event                              string
	Seqs                                        []int64
	Mentioned                                   bool
	Message                                     json.RawMessage
}

func replyProfileFor(org int64, r dbgen.GetLeasedReplyRow, since time.Time, mentioned bool) replyProfile {
	var docs map[string]json.RawMessage
	if len(r.EventSeqs) == 0 || r.CreatedAt.Before(since) || len(r.EventData) > 0 && json.Unmarshal(r.EventData, &docs) != nil {
		return replyProfile{}
	}
	for _, seq := range r.EventSeqs {
		var e struct {
			At time.Time `json:"at"`
		}
		if doc, ok := docs[strconv.FormatInt(seq, 10)]; ok && (json.Unmarshal(doc, &e) != nil || e.At.Before(since)) {
			return replyProfile{}
		}
	}
	next := replyProfile{Version: 1, Org: org, Group: r.AlertGroupID, Destination: r.DestinationID, DestinationVersion: r.DestinationVersion,
		Event: r.Event, Channel: r.DestinationType, Seqs: r.EventSeqs, Mentioned: mentioned}
	var stored replyProfile
	if json.Unmarshal(docs["_profile"], &stored) == nil && stored.Version == 1 && stored.Org == org && stored.Group == next.Group &&
		stored.Destination == next.Destination && stored.DestinationVersion == next.DestinationVersion && stored.Channel == next.Channel &&
		stored.Event == next.Event && stored.Mentioned == next.Mentioned && slices.Equal(stored.Seqs, next.Seqs) {
		next.Message = stored.Message
	}
	return next
}

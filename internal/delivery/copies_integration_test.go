// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery"
	deliverydb "github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	destinationsdb "github.com/muster-io/muster/internal/destinations/dbgen"
)

// TestIntegrationTelegramCopyBinding runs the update and Publication in
// both orders. Reuse message numbers across different chats deliberately.
func TestIntegrationTelegramCopyBinding(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		ctx := t.Context()
		dest := l.telegramChannel(t)
		conn := l.count(t, "SELECT connection_id FROM destinations WHERE id=$1", dest)
		const channel = -1001000000011
		const first = -1001000000012
		const second = -1001000000022
		const third = -1001000000032
		w := l.worker("binding")
		w.Adapters[delivery.TypeTelegram] = l.rec
		learn := func(post, discussion, copyID int64) {
			t.Helper()
			if err := l.svc.LearnCopy(ctx, delivery.Copy{ConnectionID: conn, ChannelChatID: channel, PostID: post, DiscussionChatID: discussion, CopyID: copyID, LearnedFrom: delivery.LearnedFromComment}); err != nil {
				t.Fatal(err)
			}
		}
		check := func(post int64, state, anchor, chain string) {
			t.Helper()
			id := l.count(t, "SELECT id FROM deliveries WHERE org_id=$1 AND destination_id=$2 AND message_id=$3", l.orgID, dest, fmt.Sprint(post))
			row, err := deliverydb.New(l.d.Pool).LockDeliveryThread(ctx, deliverydb.LockDeliveryThreadParams{OrgID: l.orgID, ID: id})
			if err != nil || row.WrongTelegramChannel {
				t.Fatalf("wrong channel %+v %v", row, err)
			}
			if row.ChangedDiscussion {
				if state != "waiting_for_copy" || row.ThreadChainLastID.String == "991" {
					t.Fatalf("reused stale reply %+v", row)
				}
				return
			}
			if row.ThreadState != state || row.ThreadAnchorID.String != anchor || row.ThreadChainLastID.String != chain {
				t.Fatalf("post %d expected %s anchor %q chain %q\n%s", post, state, anchor, chain, l.log)
			}
		}
		change := func(group int64) error {
			return destinationsdb.New(l.d.Pool).UpdateTelegramDestination(ctx, destinationsdb.UpdateTelegramDestinationParams{
				OrgID: l.orgID, ID: dest, Name: "alerts", ConnectionID: pgtype.Int8{Int64: conn, Valid: true},
				ChannelID: pgtype.Text{String: "@muster_alerts", Valid: true}, ChannelChatID: pgtype.Int8{Int64: channel, Valid: true},
				DiscussionChatID: pgtype.Int8{Int64: group, Valid: true}, LimiterLimit: 1000, LimiterPerSeconds: 1, Now: l.business.Now(),
			})
		}
		send := func(id int64, then func()) deliverytest.Answer {
			return deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: fmt.Sprint(id)}, Then: then}
		}
		for _, post := range []int64{501, 502} {
			l.rec.Script(deliverytest.MethodPublish, send(post, nil))
			if post == 501 {
				learn(post, second, post)
				learn(post, first, post)
			}
			name := fmt.Sprintf("Copy%d", post)
			l.fire(t, name, name+"/a")
			l.round(t, w)
			if post == 502 {
				learn(post, second, post)
				check(post, "waiting_for_copy", "", "")
				learn(post, first, post)
			}
			learn(post, first, post+20)
			check(post, "attached", fmt.Sprint(post), "")
		}
		if err := change(first); err != nil {
			t.Fatal(err)
		}
		check(501, "attached", "501", "")
		if err := change(second); err != nil {
			t.Fatal(err)
		}
		// Even a test with a current version must match both numeric chats.
		q := destinationsdb.New(l.d.Pool)
		binding := destinationsdb.LockTestBindingParams{OrgID: l.orgID, DestinationID: dest, ConnectionID: conn,
			DestinationVersion: l.count(t, "SELECT version FROM destinations WHERE id=$1", dest),
			ConnectionVersion:  l.count(t, "SELECT version FROM connections WHERE id=$1", conn),
			Channel:            delivery.TypeTelegram, Chat: fmt.Sprint(channel), Discussion: fmt.Sprint(first)}
		if _, err := q.LockTestBinding(ctx, binding); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("old binding %v", err)
		}
		binding.Discussion = fmt.Sprint(second)
		if id, err := q.LockTestBinding(ctx, binding); err != nil || id != dest {
			t.Fatalf("current binding %d %v", id, err)
		}
		// Both posts survive. The old copy is still buffered, so the new
		// correct copy has to supersede a different discussion under one key.
		learn(501, first, 501)
		check(501, "waiting_for_copy", "", "")
		check(502, "waiting_for_copy", "", "")
		learn(501, second, 901)
		check(501, "attached", "901", "")

		// A Thread that timed out starts a chain. Change its discussion
		// after dispatch, before recording the outgoing chain link.
		l.business.Advance(delivery.CopyWait)
		changed := make(chan error, 1)
		l.rec.Script(deliverytest.MethodReply, send(991, func() { changed <- change(third) }))
		l.fire(t, "Copy502", "Copy502/a", "Copy502/b")
		l.round(t, w)
		select {
		case err := <-changed:
			if err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("no reply dispatched: %+v\n%s", l.rec.Calls(), l.log)
		}
		check(502, "waiting_for_copy", "", "")
		learn(502, second, 991)
		check(502, "waiting_for_copy", "", "")
		learn(502, third, 941)
		check(502, "attached", "941", "")
		l.business.Advance(2 * delivery.CopyWait)
		l.rec.Reset()
		l.rec.Script(deliverytest.MethodReply, deliverytest.Failure(delivery.OutcomeThreadLost, "copy gone"), send(992, nil))
		l.fire(t, "Copy502", "Copy502/a", "Copy502/b", "Copy502/c")
		l.round(t, w)
		learn(502, third, 941)
		check(502, "unattached", "941", "992")
		if l.count(t, `SELECT count(*) FROM thread_replies r JOIN deliveries d ON d.id=r.delivery_id
			WHERE d.org_id=$1 AND d.destination_id=$2 AND d.message_id='502' AND r.state='sent'`, l.orgID, dest) != 2 {
			t.Fatal("lost an earlier reply")
		}
	})
}

// The first post is written in the shape left by 0.2.5. A verified edit
// can retain the known channel. No amount of later traffic in a different
// channel can give that same number to the first Alert Group again.
func TestIntegrationTelegramChannelMove(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		ctx := t.Context()
		dest := l.telegramChannel(t)
		conn := l.count(t, "SELECT connection_id FROM destinations WHERE id=$1", dest)
		const channel = -1001000000011
		const first = -1001000000012
		const next = -1001000000031
		const discussion = -1001000000032
		w := l.worker("move")
		w.Adapters[delivery.TypeTelegram] = l.rec
		send := deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "501"}}
		l.rec.Script(deliverytest.MethodPublish, send)
		l.fire(t, "move", "Move/a")
		l.round(t, w)
		group := l.group(t, "Move")
		if err := l.svc.LearnCopy(ctx, delivery.Copy{ConnectionID: conn, ChannelChatID: channel,
			DiscussionChatID: first, PostID: 501, CopyID: 91, LearnedFrom: delivery.LearnedFromAutomaticForward}); err != nil {
			t.Fatal(err)
		}
		// Reproduce the three defaults supplied by expansion to an
		// existing row, without a post-expansion write of the anchor.
		l.exec(t, `UPDATE deliveries SET telegram_channel_chat_id=NULL,telegram_discussion_chat_id=NULL,
			telegram_thread_revision=0,message_url='https://t.me/muster_alerts/501'
			WHERE destination_id=$1`, dest)
		l.rec.Reset()
		l.fire(t, "move", "Move/a", "Move/b")
		l.round(t, w)
		replies := only(l.rec.Calls(), deliverytest.MethodReply)
		if l.rec.Count(deliverytest.MethodUpdate) != 1 || len(replies) != 1 || replies[0].Root.ThreadAnchorID != "91" || replies[0].Destination.TelegramDiscussion != first {
			t.Fatalf("the original address was lost: %+v", l.rec.Calls())
		}
		if l.count(t, "SELECT telegram_channel_chat_id FROM deliveries WHERE destination_id=$1", dest) != channel {
			t.Fatal("the verified edit did not record its channel")
		}
		// The new channel already has post 501. A copy arrived before the
		// save, then another update about the same post after the save.
		l.exec(t, `INSERT INTO telegram_post_copies (connection_id,channel_chat_id,channel_message_id,org_id,
			discussion_chat_id,copy_message_id,learned_from,received_at)
			VALUES ($1,$2,501,$3,$4,91,'automatic_forward',$5)`, conn, next, l.orgID, discussion, l.business.Now())
		if err := destinationsdb.New(l.d.Pool).UpdateTelegramDestination(ctx, telegramSave(l, dest, conn, next, discussion)); err != nil {
			t.Fatal(err)
		}
		if err := l.svc.LearnCopy(ctx, delivery.Copy{ConnectionID: conn, ChannelChatID: next, DiscussionChatID: discussion, PostID: 501, CopyID: 91, LearnedFrom: delivery.LearnedFromComment}); err != nil {
			t.Fatal(err)
		}
		q := deliverydb.New(l.d.Pool)
		binding := deliverydb.GetTelegramPressBindingParams{OrgID: l.orgID, ConnectionID: pgtype.Int8{Int64: conn, Valid: true}, ChatID: next, MessageID: "501", GroupPublicID: group}
		if _, err := q.GetTelegramPressBinding(ctx, binding); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("foreign press %v", err)
		}
		l.business.Advance(2 * delivery.CopyWait)
		l.rec.Reset()
		l.fire(t, "move", "Move/a", "Move/b", "Move/c")
		l.round(t, w)
		if len(l.rec.Calls()) != 0 || l.count(t, `SELECT count(*) FROM deliveries WHERE destination_id=$1 AND state='not_delivered' AND message_id='501' AND telegram_channel_chat_id=$2 AND telegram_discussion_chat_id IS NULL`, dest, channel) != 1 ||
			l.count(t, `SELECT count(*) FROM thread_replies WHERE destination_id=$1 AND state='not_delivered'`, dest) != 1 {
			t.Fatalf("foreign edit or reply %+v\n%s", l.rec.Calls(), l.log)
		}
		l.rec.Script(deliverytest.MethodPublish, deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "502"}})
		l.fire(t, "fresh", "Fresh/a")
		l.round(t, w)
		if l.rec.Count(deliverytest.MethodPublish) != 1 || l.count(t, `SELECT count(*) FROM deliveries WHERE destination_id=$1 AND state='delivered' AND message_id='502' AND telegram_channel_chat_id=$2`, dest, next) != 1 {
			t.Fatalf("new channel unavailable %+v", l.rec.Calls())
		}
	})
}

func telegramSave(l *live, dest, conn, channel, discussion int64) destinationsdb.UpdateTelegramDestinationParams {
	return destinationsdb.UpdateTelegramDestinationParams{OrgID: l.orgID, ID: dest, Name: "alerts", ConnectionID: pgtype.Int8{Int64: conn, Valid: true},
		ChannelID: pgtype.Text{String: fmt.Sprint(channel), Valid: true}, ChannelChatID: pgtype.Int8{Int64: channel, Valid: true},
		DiscussionChatID: pgtype.Int8{Int64: discussion, Valid: true}, LimiterLimit: 1000, LimiterPerSeconds: 1, Now: l.business.Now()}
}

// Reproduce the lock order of updateTelegram and the fatal path through
// recordReply. Do not release the delivery until the save has completed.
func TestIntegrationTelegramSaveDuringFatalReply(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		ctx := t.Context()
		dest := l.telegramChannel(t)
		conn := l.count(t, "SELECT connection_id FROM destinations WHERE id=$1", dest)
		w := l.worker("save")
		w.Adapters[delivery.TypeTelegram] = l.rec
		l.rec.Script(deliverytest.MethodPublish, deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "501"}})
		l.fire(t, "lock", "TGSave/a")
		l.round(t, w)
		l.fire(t, "lock", "TGSave/a", "TGSave/b")
		reply := l.count(t, "SELECT id FROM thread_replies WHERE destination_id=$1", dest)
		save, err := l.d.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = save.Rollback(context.WithoutCancel(ctx)) }()
		qs := destinationsdb.New(save)
		if _, err := qs.LockDestination(ctx, destinationsdb.LockDestinationParams{OrgID: l.orgID, PublicID: "DSAAAAAAAAAAC1"}); err != nil {
			t.Fatal(err)
		}
		var held int32
		if err := save.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&held); err != nil {
			t.Fatal(err)
		}
		record, err := l.d.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = record.Rollback(context.WithoutCancel(ctx)) }()
		qr := deliverydb.New(record)
		if err := qr.LockReplyDelivery(ctx, deliverydb.LockReplyDeliveryParams{OrgID: l.orgID, ID: reply}); err != nil {
			t.Fatal(err)
		}
		finished := make(chan struct{})
		var fatalErr error
		now := l.business.Now()
		attempt := deliverydb.BreakDestinationParams{OrgID: l.orgID, ID: dest, Now: now, Cause: "fatal",
			Reason: "telegram failure", NextProbe: now.Add(delivery.CopyWait),
			TelegramConnectionID: pgtype.Int8{Int64: conn, Valid: true}, TelegramChannel: -1001000000011,
			TelegramDiscussion: -1001000000012}
		go func() {
			defer close(finished)
			_, fatalErr = qr.BreakDestination(ctx, attempt)
		}()
		blocked := l.blockedOrDone(t, finished, held)
		err = qs.UpdateTelegramDestination(ctx, telegramSave(l, dest, conn, -1001000000011, -1001000000042))
		if err == nil {
			err = save.Commit(ctx)
		} else {
			_ = save.Rollback(ctx)
		}
		<-finished
		if !blocked || err != nil || !errors.Is(fatalErr, pgx.ErrNoRows) {
			t.Fatalf("barrier %v save %v fatal %v", blocked, err, fatalErr)
		}
		if err := record.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if l.count(t, `SELECT count(*) FROM destinations WHERE org_id=$1 AND id=$2 AND health='healthy'
			AND telegram_discussion_chat_id=-1001000000042 AND broken_reason IS NULL`, l.orgID, dest) != 1 {
			t.Fatal("late fatal result broke the replacement")
		}
		q := deliverydb.New(l.d.Pool)
		current := attempt
		current.TelegramDiscussion, current.Reason = -1001000000042, "current"
		if _, err := q.BreakDestination(ctx, current); err != nil {
			t.Fatal(err)
		}
		if err := q.UpdateBrokenReason(ctx, deliverydb.UpdateBrokenReasonParams{OrgID: l.orgID, ID: dest,
			Reason: "old", TelegramConnectionID: attempt.TelegramConnectionID, TelegramChannel: attempt.TelegramChannel,
			TelegramDiscussion: attempt.TelegramDiscussion}); err != nil {
			t.Fatal(err)
		}
		recovery := deliverydb.MarkDestinationHealthyParams{OrgID: l.orgID, ID: dest, CheckTelegram: true,
			TelegramConnectionID: attempt.TelegramConnectionID, TelegramChannel: attempt.TelegramChannel,
			TelegramDiscussion: attempt.TelegramDiscussion}
		if _, err := q.MarkDestinationHealthy(ctx, recovery); !errors.Is(err, pgx.ErrNoRows) ||
			l.count(t, "SELECT count(*) FROM destinations WHERE org_id=$1 AND id=$2 AND health='broken' AND broken_reason='current'", l.orgID, dest) != 1 {
			t.Fatalf("late result changed the current failure: %v", err)
		}
		recovery.TelegramDiscussion = current.TelegramDiscussion
		if _, err := q.MarkDestinationHealthy(ctx, recovery); err != nil {
			t.Fatal(err)
		}
		l.noDeadlock(t)
	})
}

// The timestamp on a save is not its commit time. The old sender sees
// the original channel during an uncommitted save, even though the save
// is dated before the Publication. The answer arrives after that save.
func TestIntegrationTelegramUncommittedMove(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		ctx := t.Context()
		dest := l.telegramChannel(t)
		conn := l.count(t, "SELECT connection_id FROM destinations WHERE id=$1", dest)
		const original = -1001000000011
		const next = -1001000000031
		const group = -1001000000032
		l.fire(t, "held", "Held/a")
		alert := l.group(t, "Held")
		save, err := l.d.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = save.Rollback(context.WithoutCancel(ctx)) }()
		if err := destinationsdb.New(save).UpdateTelegramDestination(ctx, telegramSave(l, dest, conn, next, group)); err != nil {
			t.Fatal(err)
		}
		l.business.Advance(delivery.CopyWait)
		started := l.business.Now()
		sender, err := l.d.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sender.Rollback(context.WithoutCancel(ctx)) }()
		var seen int64
		if err := sender.QueryRow(ctx, `SELECT telegram_channel_chat_id FROM destinations
			WHERE org_id=$1 AND id=$2`, l.orgID, dest).Scan(&seen); err != nil || seen != original {
			t.Fatalf("sender saw %d: %v", seen, err)
		}
		if _, err := sender.Exec(ctx, `UPDATE deliveries SET publication_started_at=$3
			WHERE org_id=$1 AND destination_id=$2`, l.orgID, dest, started); err != nil {
			t.Fatal(err)
		}
		if err := sender.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := save.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		l.business.Advance(delivery.CopyWait)
		// The old writer records no numeric addresses.
		l.exec(t, `UPDATE deliveries SET message_id='501',message_url='https://t.me/muster_alerts/501',
			state='delivered',published_at=$3,last_delivered_at=$3,publications=1,thread_state='waiting_for_copy',
			actual_version=desired_version,actual_hash=desired_hash WHERE org_id=$1 AND destination_id=$2`, l.orgID, dest, l.business.Now())
		if err := l.svc.LearnCopy(ctx, delivery.Copy{ConnectionID: conn, ChannelChatID: next, PostID: 501,
			DiscussionChatID: group, CopyID: 91, LearnedFrom: delivery.LearnedFromAutomaticForward}); err != nil {
			t.Fatal(err)
		}
		if l.count(t, `SELECT count(*) FROM deliveries d JOIN destinations ds ON ds.org_id=d.org_id AND ds.id=d.destination_id
			WHERE d.org_id=$1 AND ds.id=$2 AND ds.updated_at<d.publication_started_at AND ds.version>1
			AND d.thread_anchor_id IS NULL AND d.telegram_channel_chat_id IS NULL`, l.orgID, dest) != 1 {
			t.Fatal("unproven copy attached")
		}
		if _, err := deliverydb.New(l.d.Pool).GetTelegramPressBinding(ctx, deliverydb.GetTelegramPressBindingParams{
			OrgID: l.orgID, ConnectionID: pgtype.Int8{Int64: conn, Valid: true}, ChatID: next, MessageID: "501", GroupPublicID: alert,
		}); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("bound another channel's press: %v", err)
		}
		l.fire(t, "held", "Held/a", "Held/b")
		w := l.worker("held")
		w.Adapters[delivery.TypeTelegram] = l.rec
		l.round(t, w)
		if len(l.rec.Calls()) != 0 || l.count(t, "SELECT count(*) FROM deliveries WHERE org_id=$1 AND destination_id=$2 AND state='not_delivered'", l.orgID, dest) != 1 ||
			l.count(t, "SELECT count(*) FROM thread_replies WHERE org_id=$1 AND destination_id=$2 AND state='not_delivered'", l.orgID, dest) != 1 ||
			l.count(t, "SELECT count(*) FROM destinations WHERE org_id=$1 AND id=$2 AND health='healthy'", l.orgID, dest) != 1 {
			t.Fatalf("unverified move %+v\n%s", l.rec.Calls(), l.log)
		}
	})
}

// A 0.2.5 replica can write a copy after a new replica has recorded the
// original discussion. Neither that copy nor an old chain can establish
// an address after switching back, including writes of an identical ID.
func TestIntegrationTelegramOldThreadWriter(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		ctx := t.Context()
		dest := l.telegramChannel(t)
		conn := l.count(t, "SELECT connection_id FROM destinations WHERE id=$1", dest)
		const channel = -1001000000011
		const first = -1001000000012
		const second = -1001000000032
		change := func(group int64) {
			t.Helper()
			if err := destinationsdb.New(l.d.Pool).UpdateTelegramDestination(ctx, telegramSave(l, dest, conn, channel, group)); err != nil {
				t.Fatal(err)
			}
		}
		w := l.worker("mixed")
		w.Adapters[delivery.TypeTelegram] = l.rec
		l.rec.Script(deliverytest.MethodPublish, deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "501"}})
		l.fire(t, "mixed", "Mixed/a")
		l.round(t, w)
		id := l.count(t, "SELECT id FROM deliveries WHERE org_id=$1 AND destination_id=$2 AND thread_state='waiting_for_copy' AND telegram_discussion_chat_id=$3", l.orgID, dest, first)
		change(second)
		// The old AttachCopy, without a discussion binding on the delivery.
		l.exec(t, `UPDATE deliveries d SET thread_state='attached',thread_anchor_id='91',thread_chain_last_id=NULL,updated_at=$5
			FROM destinations ds WHERE d.org_id=$1 AND ds.org_id=$1 AND ds.id=d.destination_id AND ds.type='telegram'
			AND ds.connection_id=$2 AND ds.telegram_channel_chat_id=$3 AND ds.telegram_discussion_chat_id=$4
			AND d.message_id='501' AND d.alert_group_id IS NOT NULL AND d.thread_state<>'attached'
			AND d.thread_anchor_id IS DISTINCT FROM '91'`, l.orgID, conn, channel, second, l.business.Now())
		change(first)
		q := deliverydb.New(l.d.Pool)
		check := func(invalid bool, anchor, chain string) {
			t.Helper()
			r, err := q.LockDeliveryThread(ctx, deliverydb.LockDeliveryThreadParams{OrgID: l.orgID, ID: id})
			if err != nil || r.WrongTelegramChannel || r.ChangedDiscussion != invalid || r.ThreadAnchorID.String != anchor || r.ThreadChainLastID.String != chain {
				t.Fatalf("mixed binding %+v %v", r, err)
			}
		}
		check(true, "91", "")
		reply := func(post, anchor string, names ...string) {
			t.Helper()
			l.business.Advance(2 * delivery.CopyWait)
			l.rec.Reset()
			l.rec.Script(deliverytest.MethodReply, deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: post}})
			l.fire(t, "mixed", names...)
			l.round(t, w)
			replies := only(l.rec.Calls(), deliverytest.MethodReply)
			if len(replies) != 1 || replies[0].Destination.TelegramDiscussion != first ||
				replies[0].Root != (delivery.Root{MessageID: "501", ThreadAnchorID: anchor}) {
				t.Fatalf("wrong discussion %+v\n%s", l.rec.Calls(), l.log)
			}
		}
		reply("92", "", "Mixed/a", "Mixed/b")
		check(false, "", "92")
		change(second)
		// The old SetThread assigns the same chain number, now in B.
		l.exec(t, `UPDATE deliveries SET thread_state='unattached',thread_anchor_id=NULL,
			thread_chain_last_id='92',updated_at=$3 WHERE org_id=$1 AND id=$2`, l.orgID, id, l.business.Now())
		change(first)
		check(true, "", "92")
		reply("93", "", "Mixed/a", "Mixed/b", "Mixed/c")
		check(false, "", "93")
		if err := l.svc.LearnCopy(ctx, delivery.Copy{ConnectionID: conn, ChannelChatID: channel, DiscussionChatID: first,
			PostID: 501, CopyID: 91, LearnedFrom: delivery.LearnedFromComment}); err != nil {
			t.Fatal(err)
		}
		check(false, "91", "")
		reply("94", "91", "Mixed/a", "Mixed/b", "Mixed/c", "Mixed/d")
		if l.rec.Count(deliverytest.MethodUpdate) != 1 {
			t.Fatalf("expected a normal Root edit: %+v", l.rec.Calls())
		}
		check(false, "91", "")
		l.exec(t, `UPDATE deliveries SET thread_state='attached',thread_anchor_id='91',
			thread_chain_last_id=NULL,updated_at=$3 WHERE org_id=$1 AND id=$2`, l.orgID, id, l.business.Now())
		check(true, "91", "")
	})
}

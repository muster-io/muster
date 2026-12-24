// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery"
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
			if l.count(t, `SELECT count(*) FROM deliveries WHERE org_id=$1 AND destination_id=$2
    AND message_id=$3 AND thread_state=$4 AND coalesce(thread_anchor_id,'')=$5
    AND coalesce(thread_chain_last_id,'')=$6`, l.orgID, dest, fmt.Sprint(post), state, anchor, chain) != 1 {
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

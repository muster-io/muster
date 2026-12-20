// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/groups"
)

// Two identical actions at the same instant. Only the first has a lease when the Alert Group stops escalating.
// Neither order of the Timeline may confuse the two outcomes (C-43.FR-5, FR-17, FR-24).
func TestIntegrationDirectMessageStop(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		ctx := t.Context()
		l.fire(t, "direct", "DiskFull")
		g := &groups.Group{PublicID: l.group(t, "DiskFull")}
		g.ID = l.count(t, `SELECT id FROM alert_groups WHERE public_id=$1`, g.PublicID)
		m := delivery.DirectMessage{Group: g.ID, GroupPublicID: g.PublicID, Connection: l.conn, Critical: true}
		m.User = l.count(t, `SELECT id FROM users WHERE login='alice'`)
		m.Link = l.count(t, `INSERT INTO account_links (org_id, public_id, user_id, messenger, connection_id, external_id,
			username, created_at) VALUES ($1, 'AKAAAAAAAAAAA1', $2, 'mattermost', $3, 'mm-alice', 'alice.mm', $4)
			RETURNING id`, l.orgID, m.User, m.Connection, t0)
		m.Run = l.count(t, `INSERT INTO escalation_runs (org_id, public_id, alert_group_id, chain_name, sources,
			steps, state, generation, started_at) VALUES ($1, 'ER0000000000GP', $2, 'payments', '[{"kind":"route"}]',
			'[]', 'running', 1, $3) RETURNING id`, l.orgID, g.ID, t0)
		m.RuleRun = l.count(t, `INSERT INTO notification_rule_runs (org_id, alert_group_id, escalation_run_id,
			step_number, user_id, importance, actions, state, started_at)
			VALUES ($1, $2, $3, 1, $4, 'important', '[]', 'running', $5) RETURNING id`, l.orgID, g.ID, m.Run, m.User, t0)
		queue := func(tx groups.DBTX) error {
			if err := tx.QueryRow(ctx, `INSERT INTO pages (org_id, alert_group_id, escalation_run_id,
				notification_rule_run_id, step_number, kind, direct_connection_id, state, created_at)
				VALUES ($1,$2,$3,$4,1,'direct_message',$5,'pending',$6) RETURNING id`,
				l.orgID, g.ID, m.Run, m.RuleRun, m.Connection, t0).Scan(&m.Page); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO page_users (org_id,page_id,user_id,outcome)
				VALUES ($1,$2,$3,'pending')`, l.orgID, m.Page, m.User); err != nil {
				return err
			}
			_, err := l.svc.QueueDirect(ctx, tx, m)
			return err
		}
		abort := errors.New("abort a Page")
		err := pgxTx(t, l, func(tx groups.DBTX) error {
			if err := queue(tx); err != nil {
				return err
			}
			return abort
		})
		if !errors.Is(err, abort) || l.count(t, `SELECT count(*) FROM direct_messages`) != 0 ||
			l.count(t, `SELECT count(*) FROM pages WHERE kind='direct_message'`) != 0 {
			t.Fatalf("rollback of a Page and its queue row: %v", err)
		}
		var pages []int64
		for range 2 {
			if err := pgxTx(t, l, queue); err != nil {
				t.Fatal(err)
			}
			pages = append(pages, m.Page)
			l.exec(t, `INSERT INTO timeline_entries (org_id, public_id, alert_group_id, at, kind, event, event_seq,
				loudness, actor_kind, transport, paged_user_ids, escalation_run_id, step_number, direct_page_id)
				SELECT org_id, 'TE'||lpad(id::text,12,'0'), alert_group_id, created_at, 'escalation', 'paged', id+10,
				'quiet','system','system', ARRAY[$2::bigint], escalation_run_id, step_number, id FROM pages WHERE id=$1`,
				m.Page, m.User)
		}
		if l.count(t, `SELECT count(DISTINCT public_id) FROM direct_messages WHERE public_id LIKE 'DM%'
			AND critical AND state='waiting' AND created_at=next_attempt_at`) != 2 ||
			l.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_name='direct_messages'
				AND column_name IN ('text','body','content','message')`) != 0 {
			t.Fatal("expected two distinct queue rows without rendered content")
		}
		l.exec(t, `UPDATE direct_messages SET lease_owner='sender',lease_until=$2 WHERE page_id=$1`, pages[0], t0)
		stop := func(tx groups.DBTX) error {
			ids, _, err := l.svc.DropForGroup(ctx, tx, g, t0)
			if err != nil {
				return err
			}
			if !slices.Equal(ids, pages[1:]) {
				return errors.New("expected only the unleased Page to be dropped")
			}
			return groups.EndDroppedDirectPages(ctx, tx, l.orgID, g.ID, ids, t0)
		}
		if err := pgxTx(t, l, stop); err != nil {
			t.Fatal(err)
		}
		if l.count(t, `SELECT count(*) FROM direct_messages d JOIN pages p ON p.id=d.page_id JOIN page_users u
			ON u.page_id=p.id WHERE d.state='dropped' AND p.state='not_delivered' AND p.reason IS NULL
			AND u.outcome='pending' AND d.ended_at=p.ended_at`) != 1 {
			t.Fatal("a dropped direct message ends just its Page, without a reason")
		}
		l.exec(t, `DELETE FROM account_links WHERE id=$1`, m.Link)
		if l.count(t, `SELECT count(*) FROM direct_messages WHERE account_link_id IS NULL`) != 2 {
			t.Fatal("account link retained")
		}
		l.exec(t, `UPDATE users SET status='deleted',name='deleted-user-'||public_id,
			login='deleted-user-'||public_id,deleted_at=$2 WHERE id=$1`, m.User, t0)
		for _, asc := range []bool{true, false} {
			view, err := l.groups.Timeline(ctx, g.PublicID, groups.TimelineFilter{
				Kinds: []groups.Kind{groups.KindEscalation}, Limit: 10, Ascending: asc})
			if err != nil || len(view.Entries) != 2 {
				t.Fatalf("Timeline: %+v, %v", view, err)
			}
			want := []string{"pending", "not_delivered"}
			if !asc {
				slices.Reverse(want)
			}
			for i, e := range view.Entries {
				if e.DirectOutcome != want[i] || e.DirectConnection == nil || e.Reason != nil ||
					len(e.PagedUsers) != 1 || e.PagedUsers[0].Login != "deleted-user-SRAAAAAAAAAAA1" {
					t.Fatalf("Timeline entry %d, ascending %t: %+v, users %+v", i, asc, e, e.PagedUsers)
				}
			}
		}
		l.exec(t, `DELETE FROM pages WHERE id=$1`, pages[1])
		if l.count(t, `SELECT count(*) FROM direct_messages WHERE lease_owner='sender' AND state='waiting'`) != 1 ||
			l.count(t, `SELECT count(*) FROM direct_messages`) != 1 {
			t.Fatal("deleting the dropped Page should leave just the leased row")
		}
		l.exec(t, `DELETE FROM alert_groups WHERE id=$1`, g.ID)
		if l.count(t, `SELECT count(*) FROM direct_messages`) != 0 {
			t.Fatal("deleting the Alert Group should remove its direct messages")
		}
	})
}

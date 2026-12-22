// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/accountlinks"
	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/connections"
	connectiondb "github.com/muster-io/muster/internal/connections/dbgen"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/telegram"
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

type directRecorder struct {
	*deliverytest.Recorder
	sendConnection string
	send           func(delivery.DirectContent) delivery.DirectOutcome
	edit           func(delivery.DirectContent) delivery.DirectOutcome
}

func (r directRecorder) SendDirect(_ context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	if c.Class != outbound.ClassDelivery || c.Loudness != groups.Loud || len(m.Message.Buttons) == 0 || m.ConnectionPublicID != r.sendConnection {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	return r.send(m)
}

type directLive struct {
	*live
	tg, user, link int64
	sender         directRecorder
}

func newDirectLive(t *testing.T, s dbtest.Server) *directLive {
	t.Helper()
	l := &directLive{live: setupLive(t, s)}
	l.attach(t)
	l.tg = l.count(t, `INSERT INTO connections (org_id,public_id,type,name,telegram_bot_api_base_url,telegram_update_mode,
 bot_token_ciphertext,bot_token_key_id,bot_token_updated_at,limiter_limit,limiter_per_seconds,created_at,updated_at)
 VALUES ($1,'CN0000000000TG','telegram','pager','http://tg','long_polling','\x01','k1',$2,15,1,$2,$2) RETURNING id`, l.orgID, t0)
	l.user = l.count(t, `SELECT id FROM users WHERE login='alice'`)
	l.link = l.count(t, `INSERT INTO account_links (org_id,public_id,user_id,messenger,connection_id,external_id,created_at)
 VALUES ($1,'AKAAAAAAAAAAA1',$2,'telegram',$3,'85296374',$4) RETURNING id`, l.orgID, l.user, l.tg, t0)
	l.sender = directRecorder{Recorder: l.rec, sendConnection: "CN0000000000TG", send: acceptedDirect}
	for _, w := range []*delivery.Worker{l.a, l.b} {
		w.DirectKeys, w.DirectPages = l.keys, l.groups
		w.MaxWait = time.Hour
		w.Adapters[delivery.TypeTelegram] = &l.sender
	}
	return l
}

func acceptedDirect(m delivery.DirectContent) delivery.DirectOutcome {
	return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "81"}, ChatID: m.Account}
}

func (l *directLive) queue(t *testing.T, name string, critical bool) delivery.DirectMessage {
	t.Helper()
	l.fire(t, name, name)
	m := delivery.DirectMessage{GroupPublicID: l.group(t, name), User: l.user, Connection: l.tg, Link: l.link, Critical: critical}
	m.Group = l.count(t, `UPDATE alert_groups SET chain_generation=1 WHERE public_id=$1 RETURNING id`, m.GroupPublicID)
	m.Run = l.count(t, `INSERT INTO escalation_runs (org_id,public_id,alert_group_id,chain_name,sources,steps,state,generation,started_at,ended_at)
 VALUES ($1,$2,$3,'payments','[{"kind":"route"}]','[]','ran_out',1,$4,$4) RETURNING id`, l.orgID, fmt.Sprintf("ER%012d", m.Group), m.Group, t0)
	m.RuleRun = l.count(t, `INSERT INTO notification_rule_runs (org_id,alert_group_id,escalation_run_id,step_number,user_id,importance,actions,state,started_at,ended_at)
 VALUES ($1,$2,$3,1,$4,'important','[]','done',$5,$5) RETURNING id`, l.orgID, m.Group, m.Run, l.user, t0)
	if err := pgxTx(t, l.live, func(tx groups.DBTX) error {
		if err := tx.QueryRow(t.Context(), `INSERT INTO pages (org_id,alert_group_id,escalation_run_id,notification_rule_run_id,
 step_number,kind,direct_connection_id,state,importance,created_at)
 VALUES ($1,$2,$3,$4,1,'direct_message',$5,'pending','important',$6) RETURNING id`, l.orgID, m.Group, m.Run, m.RuleRun, l.tg, t0).Scan(&m.Page); err != nil {
			return err
		}
		if _, err := tx.Exec(t.Context(), `INSERT INTO page_users (org_id,page_id,user_id,outcome) VALUES ($1,$2,$3,'pending')`, l.orgID, m.Page, l.user); err != nil {
			return err
		}
		_, err := l.svc.QueueDirect(t.Context(), tx, m)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return m
}

func (l *directLive) want(t *testing.T, page int64, state, reason string) {
	t.Helper()
	if l.count(t, `SELECT count(*) FROM direct_messages d JOIN pages p ON p.id=d.page_id
 WHERE d.page_id=$1 AND d.state=$2 AND coalesce(d.reason,'')=$3 AND d.lease_owner IS NULL AND p.reason IS NOT DISTINCT FROM d.reason
 AND p.state=CASE d.state WHEN 'sent' THEN 'delivered' WHEN 'waiting' THEN 'pending' ELSE 'not_delivered' END`, page, state, reason) != 1 {
		var got string
		if err := l.d.Pool.QueryRow(t.Context(), `SELECT state||'/'||coalesce(reason,'') FROM direct_messages WHERE page_id=$1`, page).Scan(&got); err != nil {
			t.Fatal(err)
		}
		t.Fatalf("Page %d = %s, want %s/%s", page, got, state, reason)
	}
}

func TestIntegrationDirectSpacing(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		var pages []delivery.DirectMessage
		for i := range 10 {
			pages = append(pages, l.queue(t, fmt.Sprintf("Burst%d", i), i%2 == 1))
		}
		var mu sync.Mutex
		var got []string
		l.sender.send = func(m delivery.DirectContent) delivery.DirectOutcome {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, m.Message.Lines[2])
			return acceptedDirect(m)
		}
		// At the next token an independent replica has no refusal memo. The
		// critical head and all its warnings must still be waiting together.
		l.emptyLimiter(t)
		l.round(t, l.a)
		l.business.Advance(time.Second)
		l.round(t, l.b)
		if len(got) != 0 || l.count(t, `SELECT count(*) FROM direct_messages WHERE state='waiting'
			AND next_attempt_at=$1 AND attempts=0`, l.business.Now().Add(delivery.TokenMargin)) != 10 {
			t.Fatalf("overtook the critical head before the margin: %v", got)
		}
		l.business.Advance(delivery.TokenMargin)
		for i, j := range []int{1, 3, 5, 7, 9, 0, 2, 4, 6, 8} {
			l.both(t)
			if len(got) != i+1 || got[i] != fmt.Sprintf("Burst%d", j) {
				t.Fatalf("at second %d: %v", i, got)
			}
			l.want(t, pages[j].Page, "sent", "")
			if i < 9 {
				// Even when the next tick comes before a second round, every Page
				// shares the deadline, so a warning cannot overtake a critical Page.
				if n := l.count(t, `SELECT count(*) FROM direct_messages WHERE state='waiting'
					AND next_attempt_at=$1 AND attempts=0`, l.business.Now().Add(time.Second)); n != int64(9-i) {
					t.Fatalf("%d waiting at the spacing deadline after send %d", n, i+1)
				}
				d, err := l.b.Round(t.Context())
				if err != nil || d != time.Second {
					t.Fatalf("wake after %v: %v", d, err)
				}
				l.business.Advance(time.Second)
			}
		}
		if n := l.count(t, `SELECT count(*) FROM rate_limit_buckets WHERE subject_kind='destination'`); n != 0 {
			t.Fatal("used a Destination bucket")
		}
		if n := l.count(t, `SELECT count(*) FROM direct_messages WHERE attempts=1 AND chat_id='85296374' AND message_id='81'`); n != 10 {
			t.Fatalf("only %d sent once", n)
		}
		if strings.Contains(l.log.String(), "85296374") {
			t.Fatal("logged the account")
		}
	})
}

func (l *directLive) emptyLimiter(t *testing.T) {
	t.Helper()
	l.exec(t, `UPDATE connections SET limiter_limit=1, limiter_per_seconds=1 WHERE id=$1`, l.tg)
	l.exec(t, `INSERT INTO rate_limit_buckets (subject_kind,subject_id,org_id,tokens,refilled_at)
		VALUES ('connection',$1,$2,0,$3)`, l.tg, l.orgID, l.business.Now())
}

// This warning missed the bulk update. Only the critical Page's outstanding
// limiter wait protects its token on the other replica.
func TestIntegrationDirectTokenMargin(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		l.emptyLimiter(t)
		critical := l.queue(t, "Critical", true)
		l.round(t, l.a)
		l.business.Advance(time.Second + delivery.TokenMargin/2)
		warning := l.queue(t, "Warning", false)
		l.round(t, l.b)
		l.want(t, warning.Page, "waiting", "")
		l.want(t, critical.Page, "waiting", "")
		if l.count(t, `SELECT count(*) FROM direct_messages WHERE next_attempt_at=$1 AND attempts=0`,
			l.business.Now().Add(delivery.TokenMargin/2)) != 2 {
			t.Fatal("warning did not observe the critical Page's deadline")
		}
		l.business.Advance(delivery.TokenMargin / 2)
		l.both(t)
		l.want(t, critical.Page, "sent", "")
		l.want(t, warning.Page, "waiting", "")
		l.business.Advance(time.Second)
		l.both(t)
		l.want(t, warning.Page, "sent", "")
	})
}

func (l *directLive) criticalBackoff(t *testing.T) (delivery.DirectMessage, time.Time) {
	t.Helper()
	critical := l.queue(t, "Critical", true)
	l.sender.send = func(delivery.DirectContent) delivery.DirectOutcome {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
	}
	l.round(t, l.a)
	l.want(t, critical.Page, "waiting", "")
	var retry time.Time
	if err := l.d.Pool.QueryRow(t.Context(), `SELECT next_attempt_at FROM direct_messages WHERE page_id=$1`,
		critical.Page).Scan(&retry); err != nil {
		t.Fatal(err)
	}
	l.sender.send = acceptedDirect
	return critical, retry
}

func TestIntegrationDirectCriticalBackoff(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		critical, retry := l.criticalBackoff(t)
		// Even just before the critical retry, the warning may use a token.
		l.business.Set(retry.Add(-delivery.TokenMargin / 2))
		warning := l.queue(t, "Warning", false)
		l.round(t, l.b)
		l.want(t, warning.Page, "sent", "")
		l.want(t, critical.Page, "waiting", "")
	})
}

// The worker that sees a new warning has no memory of the limiter's refusal
// on the first replica. Honor the deadline that actually controls the retry.
func TestIntegrationDirectExtendedBackoff(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, wait := range []string{"token", "spacing", "longer backoff"} {
			t.Run(wait, func(t *testing.T) {
				l := newDirectLive(t, s)
				l.exec(t, `UPDATE connections SET limiter_limit=1, limiter_per_seconds=1 WHERE id=$1`, l.tg)
				start := l.business.Now()
				critical, retry := l.criticalBackoff(t)
				warnAt := retry.Add(-200 * time.Millisecond)
				until := warnAt.Add(time.Second)
				switch wait {
				case "token":
					l.business.Set(retry.Add(-300 * time.Millisecond))
					if ok, _, err := delivery.ConnectionToken(t.Context(), l.d.Pool, l.orgID, l.tg, l.business.Now()); err != nil || !ok {
						t.Fatalf("another caller took a token: %t, %v", ok, err)
					}
					until = l.business.Now().Add(time.Second + delivery.TokenMargin)
				case "longer backoff":
					warnAt, until = start.Add(100*time.Millisecond), retry
				}
				l.business.Set(warnAt)
				first := l.queue(t, "FirstWarning", false)
				l.round(t, l.a)
				if wait == "spacing" {
					l.want(t, first.Page, "sent", "")
				} else {
					l.want(t, first.Page, "waiting", "")
				}
				if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND state='waiting'
					AND next_attempt_at=$2 AND attempts=1 AND first_failed_at=$3
					AND (last_error_class IS NOT DISTINCT FROM 'transient')=$4`,
					critical.Page, until, start, wait == "longer backoff") != 1 {
					t.Error("wrong retry deadline, class or Transient budget")
				}
				if wait == "longer backoff" {
					l.business.Set(start.Add(time.Second + delivery.TokenMargin))
					l.round(t, l.b)
					l.want(t, first.Page, "sent", "")
					l.want(t, critical.Page, "waiting", "")
					return
				}
				l.business.Set(until.Add(-delivery.TokenMargin / 2))
				next := l.queue(t, "FreshWarning", false)
				l.round(t, l.b)
				l.want(t, next.Page, "waiting", "")
				if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND next_attempt_at=$2 AND attempts=0`,
					next.Page, until) != 1 {
					t.Fatal("fresh warning missed the shared deadline")
				}
				l.business.Set(until)
				l.both(t)
				l.want(t, critical.Page, "sent", "")
				l.want(t, next.Page, "waiting", "")
				if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND attempts=2 AND first_failed_at=$2`,
					critical.Page, start) != 1 {
					t.Fatal("shared waiting changed the Transient budget")
				}
			})
		}
	})
}

func TestIntegrationDirectAttempt(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, tc := range []struct{ name, sql, state, reason string }{
			{"disabled", "UPDATE organizations SET direct_messages=false", "not_delivered", groups.PageDirectMessagesDisabled},
			{"viewer", "UPDATE users SET role='viewer' WHERE login='alice'", "not_delivered", groups.PageNoAccountLink},
			{"unlinked", "DELETE FROM account_links", "not_delivered", groups.PageAccountLinkDeleted},
			{"connection", "UPDATE connections SET deleted_at=created_at WHERE type='telegram'", "not_delivered", groups.PageConnectionDeleted},
			{"next generation", "UPDATE alert_groups SET chain_generation=2", "dropped", ""},
			{"stopped", "UPDATE notification_rule_runs SET state='stopped'", "dropped", ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				l := newDirectLive(t, s)
				m := l.queue(t, "Before", false)
				l.exec(t, tc.sql)
				if tc.name == "unlinked" {
					l.exec(t, `INSERT INTO account_links (org_id,public_id,user_id,messenger,connection_id,external_id,created_at)
 VALUES ($1,'AKAAAAAAAAAAA2',$2,'telegram',$3,'85296374',$4)`, l.orgID, l.user, l.tg, t0)
				}
				l.round(t, l.a)
				l.want(t, m.Page, tc.state, tc.reason)
				if l.count(t, `SELECT count(*) FROM rate_limit_buckets`) != 0 {
					t.Fatal("took a token")
				}
				if tc.name == "disabled" {
					l.exec(t, "UPDATE organizations SET direct_messages=true")
					l.wantNext(t)
				}
			})
		}
	})
}

func (l *directLive) wantNext(t *testing.T) {
	t.Helper()
	next := l.queue(t, "Next", false)
	l.round(t, l.b)
	l.want(t, next.Page, "sent", "")
}

// Shutdown can start after Telegram has accepted a Page but before the
// worker receives its message id. The next replica must never send it again.
func TestIntegrationDirectShutdown(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		m := l.queue(t, "Shutdown", false)
		const chain = "EC0000000000TG"
		id := l.count(t, `INSERT INTO escalation_chains (org_id,public_id,name,created_at,updated_at)
			VALUES ($1,$2,'payments',$3,$3) RETURNING id`, l.orgID, chain, t0)
		l.exec(t, `UPDATE escalation_runs SET chain_id=$1 WHERE id=$2`, id, m.Run)
		delivered := metrics.Pages.With(chain, groups.PageKindDirectMessage, groups.PageDelivered)
		before := delivered.Get()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var calls atomic.Int32
		l.sender.send = func(m delivery.DirectContent) delivery.DirectOutcome {
			calls.Add(1)
			cancel()
			return acceptedDirect(m)
		}
		if _, err := l.a.Round(ctx); err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		l.want(t, m.Page, "sent", "")
		l.real.Advance(delivery.Lease + time.Second)
		l.round(t, l.b)
		l.want(t, m.Page, "sent", "")
		if calls.Load() != 1 || delivered.Get()-before != 1 || l.count(t, `SELECT count(*) FROM direct_messages d
			JOIN page_users u ON u.page_id=d.page_id AND u.user_id=d.user_id WHERE d.page_id=$1 AND u.outcome='delivered'
			AND d.attempts=1 AND d.message_id='81' AND d.chat_id='85296374' AND d.sent_at IS NOT NULL`, m.Page) != 1 {
			t.Fatalf("after shutdown: %d sends, %d delivered Pages", calls.Load(), delivered.Get()-before)
		}
	})
}

func TestIntegrationDirectLateAnswer(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		m := l.queue(t, "Late", false)
		var calls atomic.Int32
		started, release := make(chan struct{}), make(chan struct{})
		l.sender.send = func(m delivery.DirectContent) delivery.DirectOutcome {
			if calls.Add(1) == 1 {
				close(started)
				<-release
				return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeFatal}, Reason: groups.PageBotBlocked}
			}
			return acceptedDirect(m)
		}
		done := make(chan error, 1)
		go func() { _, err := l.a.Round(t.Context()); done <- err }()
		select {
		case <-started:
		case err := <-done:
			t.Fatalf("send never started: %v", err)
		}
		l.round(t, l.b)
		if calls.Load() != 1 {
			t.Error("attempted during another lease")
		}
		l.real.Advance(delivery.Lease)
		l.b.Lease.Owner = l.a.Lease.Owner
		l.round(t, l.b)
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if calls.Load() != 2 || l.count(t, `SELECT count(*) FROM timeline_entries WHERE event='page_not_delivered'`) != 0 ||
			l.count(t, `SELECT direct_refusal_version FROM account_links WHERE id=$1`, l.link) != 0 ||
			strings.Contains(l.log.String(), "account_link_unreachable") {
			t.Fatal("late attempt changed the result or marked the link")
		}
		l.want(t, m.Page, "sent", "")
	})
}

// Replace the bot after preparation. The private request cannot use the
// replacement client while still settling under the old bot's revision.
func TestIntegrationDirectNativeClientChange(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		m := l.queue(t, "Replacement", false)
		l.replaceNativeClient(t)
		l.want(t, m.Page, "waiting", "")
		if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1
			AND attempts=0 AND first_failed_at IS NULL AND last_error_class IS NULL`, m.Page) != 1 {
			t.Fatal("charged a retry against the replacement")
		}
		l.business.Advance(delivery.FailureBackoff)
		l.b.Adapters[delivery.TypeTelegram] = &l.sender
		l.round(t, l.b)
		l.want(t, m.Page, "sent", "")
		if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND attempts=1 AND direct_bot_version=2`, m.Page) != 1 {
			t.Fatal("fresh delivery used stale bot evidence")
		}
	})
}

func (l *directLive) replaceNativeClient(t *testing.T) {
	t.Helper()
	adapter, fake := telegram429(t, l.tg, nil)
	l.a.Adapters[delivery.TypeTelegram] = adapter
	var replaced bool
	var replaceErr error
	ctx := delivery.WithRoundHook(t.Context(), func(event string, _ int64) {
		if event == delivery.RoundRuns {
			_, replaceErr = l.d.Pool.Exec(t.Context(), `UPDATE connections SET version=version+1,
				bot_token_ciphertext='\x02' WHERE id=$1`, l.tg)
			replaced = true
		}
	})
	if _, err := l.a.Round(ctx); err != nil || replaceErr != nil || !replaced {
		t.Fatalf("replace between preparation and lookup: %v, %v", err, replaceErr)
	}
	if len(fake.Requests()) != 0 {
		t.Fatal("issued a request against the replacement")
	}
}

func TestIntegrationDirectNativeEditBot(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, change := range []string{"replacement", "rename", "rotation", "earlier sender"} {
			t.Run(change, func(t *testing.T) {
				l := newDirectLive(t, s)
				m := l.queue(t, "EditBot", false)
				l.round(t, l.a)
				l.want(t, m.Page, "sent", "")
				l.ack(t, m.GroupPublicID)
				switch change {
				case "replacement":
					l.replaceNativeClient(t)
					if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state='due'
						AND edit_next_attempt_at=$2 AND edit_attempts=0 AND edit_first_failed_at IS NULL`,
						m.Page, l.business.Now().Add(delivery.FailureBackoff)) != 1 {
						t.Fatal("did not defer the edit without charging a retry")
					}
					l.business.Advance(delivery.FailureBackoff)
				case "rename":
					l.exec(t, `UPDATE connections SET version=version+1, name='renamed' WHERE id=$1`, l.tg)
				case "rotation":
					l.exec(t, `UPDATE connections SET bot_token_ciphertext='\x02' WHERE id=$1`, l.tg)
				case "earlier sender":
					l.exec(t, `UPDATE direct_messages SET direct_link_version=NULL, direct_bot_version=NULL WHERE page_id=$1`, m.Page)
				}
				var calls atomic.Int32
				l.sender.edit = func(m delivery.DirectContent) delivery.DirectOutcome {
					calls.Add(1)
					return acceptedDirect(m)
				}
				l.round(t, l.b)
				l.want(t, m.Page, "sent", "")
				state, reason, want := "edited", "", int32(1)
				if change == "replacement" {
					state, reason, want = "failed", groups.PageNoAccountLink, 0
				}
				if calls.Load() != want || l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1
					AND chat_id='85296374' AND message_id='81' AND edit_state=$2 AND coalesce(edit_error,'')=$3
					AND edit_attempts=$4 AND edit_next_attempt_at IS NULL`, m.Page, state, reason, want) != 1 {
					t.Fatalf("%s: %d edits, want %d and state %s", change, calls.Load(), want, state)
				}
			})
		}
	})
}

func TestIntegrationDirectReachability(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		const marked = `SELECT count(*) FROM account_links WHERE id=$1 AND direct_unreachable_at IS NOT NULL`
		const event = `"event":"account_link_unreachable"`
		for i, reason := range []string{groups.PageBotBlocked, groups.PageAccountUnavailable, groups.PageDirectMessagesNotAccepted} {
			m := l.queue(t, fmt.Sprintf("Retry%d", i), true)
			l.sender.send = func(delivery.DirectContent) delivery.DirectOutcome {
				return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
			}
			l.round(t, l.a)
			l.want(t, m.Page, "waiting", "")
			if l.count(t, marked, l.link) != 0 || strings.Count(l.log.String(), event) != i {
				t.Fatal("a retry marked the link")
			}
			var due time.Time
			if err := l.d.Pool.QueryRow(t.Context(), `SELECT next_attempt_at FROM direct_messages
				WHERE page_id=$1 AND attempts=1`, m.Page).Scan(&due); err != nil {
				t.Fatal(err)
			}
			l.business.Set(due)
			l.sender.send = func(delivery.DirectContent) delivery.DirectOutcome {
				return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeFatal}, Reason: reason}
			}
			l.both(t)
			l.want(t, m.Page, "not_delivered", reason)
			if l.count(t, `SELECT count(*) FROM account_links WHERE id=$1 AND direct_unreachable_at=$2
				AND direct_unreachable_reason=$3`, l.link, l.business.Now(), reason) != 1 ||
				strings.Count(l.log.String(), event) != i+1 || strings.Contains(l.log.String(), "85296374") {
				t.Fatalf("wrong mark or event count for %s", reason)
			}
			l.sender.send = acceptedDirect
			l.business.Advance(time.Second)
			next := l.queue(t, fmt.Sprintf("Delivered%d", i), false)
			l.round(t, l.b)
			l.want(t, next.Page, "sent", "")
			if l.count(t, marked, l.link) != 0 {
				t.Fatal("a delivered Page retained the mark")
			}
			l.business.Advance(time.Second)
		}
	})
}

// A writer holds the link or message while the worker returns from HTTP.
// If settlement locked the message first, unlink's SET NULL would deadlock.
func TestIntegrationDirectReachWriter(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, name := range []string{"unlink", "relink", "change bot", "change bot during message wait", "expire", "rollback"} {
			t.Run(name, func(t *testing.T) {
				l := newDirectLive(t, s)
				ctx := t.Context()
				m := l.queue(t, "Blocked", false)
				if name == "rollback" {
					l.exec(t, `CREATE FUNCTION reject_mark() RETURNS trigger LANGUAGE plpgsql AS $$
						BEGIN RAISE EXCEPTION 'rollback'; END; $$`)
					l.exec(t, `CREATE CONSTRAINT TRIGGER reject_mark AFTER UPDATE ON account_links
						DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_mark()`)
				}
				started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
				l.sender.send = func(delivery.DirectContent) delivery.DirectOutcome {
					close(started)
					<-release
					return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeFatal}, Reason: groups.PageBotBlocked}
				}
				var workErr error
				go func() { defer close(done); _, workErr = l.a.Round(ctx) }()
				select {
				case <-started:
				case <-done:
					t.Fatalf("no send: %v", workErr)
				}
				err := pgxTx(t, l.live, func(tx groups.DBTX) error {
					var pid int32
					lock, id := `SELECT pg_backend_pid() FROM account_links WHERE id=$1 FOR UPDATE`, l.link
					if name == "change bot during message wait" {
						lock, id = `SELECT pg_backend_pid() FROM direct_messages WHERE page_id=$1 FOR NO KEY UPDATE`, m.Page
					}
					err := tx.QueryRow(ctx, lock, id).Scan(&pid)
					close(release)
					if err != nil {
						return err
					}
					if !l.blockedOrDone(t, done, pid) {
						return errors.New("settlement passed the locked row")
					}
					switch name {
					case "unlink":
						_, err = tx.Exec(ctx, `DELETE FROM account_links WHERE id=$1`, l.link)
					case "relink":
						_, err = tx.Exec(ctx, `UPDATE account_links SET connection_id=connection_id WHERE id=$1`, l.link)
					case "change bot", "change bot during message wait":
						_, err = tx.Exec(ctx, `UPDATE connections SET version=version+1,bot_token_ciphertext='\x02' WHERE id=$1`, l.tg)
					case "expire":
						l.real.Advance(delivery.Lease)
					}
					return err
				})
				<-done
				if err != nil || workErr != nil {
					t.Fatal(err, workErr)
				}
				if l.count(t, `SELECT count(*) FROM account_links WHERE direct_unreachable_at IS NOT NULL`) != 0 ||
					strings.Contains(l.log.String(), "account_link_unreachable") {
					t.Fatal("stale or rolled-back write changed the mark or logged it")
				}
				if name == "expire" || name == "rollback" {
					if l.count(t, `SELECT count(*) FROM pages WHERE id=$1 AND state='pending'`, m.Page) != 1 {
						t.Fatal("lost the pending Page")
					}
				} else {
					l.want(t, m.Page, "not_delivered", groups.PageBotBlocked)
				}
			})
		}
	})
}

func TestIntegrationDirectHolds(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		m := l.queue(t, "First", false)
		l.sender.send = func(delivery.DirectContent) delivery.DirectOutcome {
			return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: 5 * time.Second}}
		}
		l.round(t, l.a)
		l.want(t, m.Page, "waiting", "")
		if l.count(t, `SELECT attempts FROM direct_messages`) != 0 {
			t.Fatal("RetryAfter counted")
		}
		l.ack(t, m.GroupPublicID)
		l.sender.send = acceptedDirect
		next := l.queue(t, "Second", true)
		l.round(t, l.b)
		l.want(t, next.Page, "waiting", "")
		svc := delivery.New(delivery.Config{OrgID: l.orgID, Store: l.b.Store, Business: l.business, Real: l.real})
		if d, err := svc.TelegramHold(t.Context(), l.tg, "85296374"); d.RetryAfter != 5*time.Second || err != nil {
			t.Fatalf("chat hold %v, %v", d, err)
		}
		first := deliverytest.RetryAfter(time.Second, delivery.ScopeDestination).Outcome
		if out, err := svc.TelegramLimited(t.Context(), l.tg, "85296374", first); out.Scope != delivery.ScopeDestination || err != nil {
			t.Fatalf("one chat: %v, %v", out, err)
		}
		second := deliverytest.RetryAfter(9*time.Second, delivery.ScopeDestination).Outcome
		if out, err := svc.TelegramLimited(t.Context(), l.tg, "-10099", second); out.Scope != delivery.ScopeConnection || err != nil {
			t.Fatalf("two chats: %v, %v", out, err)
		}
		l.business.Advance(5 * time.Second)
		l.round(t, l.b)
		l.want(t, next.Page, "waiting", "")
		l.business.Advance(5 * time.Second)
		l.round(t, l.a)
		l.want(t, next.Page, "sent", "")
		if n, err := svc.PruneTelegramHolds(t.Context(), l.orgID, l.business.Now(), 10); err != nil || n != 0 {
			t.Fatalf("premature prune %d: %v", n, err)
		}
		l.real.Advance(time.Minute + time.Second)
		if n, err := svc.PruneTelegramHolds(t.Context(), l.orgID, l.business.Now(), 10); err != nil || n != 0 {
			t.Fatalf("pruned while a response could be waiting: %d, %v", n, err)
		}
		l.real.Advance(delivery.Lease)
		if n, err := svc.PruneTelegramHolds(t.Context(), l.orgID, l.business.Now(), 10); err != nil || n != 2 {
			t.Fatalf("prune %d: %v", n, err)
		}
	})
}

// A rejected token makes the bot reply without replacing a Page's link.
func (l *directLive) accountLinkReply(t *testing.T, a *telegram.Adapter) func(int64) {
	t.Helper()
	ctx := t.Context()
	conn, err := a.Conns.TelegramConn(ctx, "CN0000000000TG")
	if err != nil {
		t.Fatal(err)
	}
	links := accountlinks.New(accountlinks.Config{OrgID: l.orgID, Store: accountlinks.NewStore(l.d.Pool),
		Audit: audit.NewWriter(l.logger, l.business), Business: l.business, Log: l.logger})
	start := telegram.Start{Links: links, Path: l.interactive(), Holds: a.Holds}
	return func(chat int64) {
		t.Helper()
		if err := start.Handle(ctx, conn, telegram.Update{Message: &telegram.Message{
			Chat: telegram.Chat{ID: chat, Type: "private"}, From: &telegram.User{ID: chat}, Text: "/start invalid",
		}}); err != nil {
			t.Fatal(err)
		}
	}
}

// A one-second hold on the reply has expired by the time a Page gets a
// seven-second hold. Only two different chats should also stop a third.
func TestIntegrationTelegramAccountLinkHolds(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		const alice, bob = 85296374, 85296375
		for _, tc := range []struct {
			name  string
			reply int64
		}{{"same chat", alice}, {"different chats", 85296376}} {
			t.Run(tc.name, func(t *testing.T) {
				l := newDirectLive(t, s)
				ctx := t.Context()
				other := &directLive{live: l.live, tg: l.tg}
				other.user = l.count(t, `INSERT INTO users (org_id,public_id,login,name,role,source,status,created_at,updated_at)
					VALUES ($1,'SRAAAAAAAAAAA2','bob','bob','responder','local','active',$2,$2) RETURNING id`, l.orgID, t0)
				other.link = l.count(t, `INSERT INTO account_links (org_id,public_id,user_id,messenger,connection_id,external_id,created_at)
					VALUES ($1,'AKAAAAAAAAAAA2',$2,'telegram',$3,$4,$5) RETURNING id`, l.orgID, other.user, l.tg, fmt.Sprint(bob), t0)
				holds := delivery.New(delivery.Config{OrgID: l.orgID, Store: l.a.Store, Business: l.business, Real: l.real})
				a, f := telegram429Recorded(t, l.tg, holds, l.a.Lease.Clocks, nil, 1)
				l.a.Adapters[delivery.TypeTelegram], l.b.Adapters[delivery.TypeTelegram] = a, a
				reply := l.accountLinkReply(t, a)
				reply(tc.reply)
				f.ResetFaults()
				if out, err := holds.TelegramHold(ctx, l.tg, fmt.Sprint(tc.reply)); err != nil ||
					out.RetryAfter != time.Second || out.Scope == delivery.ScopeConnection || len(f.Requests()) != 1 {
					t.Fatalf("reply hold: %s, %v, %v", out.Scope, out.RetryAfter, err)
				}
				if _, _, err := f.SendPrivate(ctx, faketelegram.Private{Token: faketelegram.SecondBotToken,
					From: faketelegram.Sender{ID: bob}, Text: "/start"}); err != nil {
					t.Fatal(err)
				}
				first := other.queue(t, "Unrelated", true)
				l.round(t, l.b)
				l.want(t, first.Page, "sent", "")
				l.real.Advance(2 * time.Second)
				l.business.Advance(2 * time.Second)
				if err := f.SetFault(fakeserver.Fault{Path: "/bot*/sendMessage", Status: 429, Times: 1,
					RetryAfterSeconds: 7, BodyContains: fmt.Sprintf(`"chat_id":%d`, alice)}); err != nil {
					t.Fatal(err)
				}
				page := l.queue(t, "Limited", true)
				l.round(t, l.b)
				l.want(t, page.Page, "waiting", "")
				if len(f.Requests()) != 3 {
					t.Fatal("expected a reply and two Page requests")
				}
				l.ack(t, page.GroupPublicID)
				next := other.queue(t, "Third", true)
				l.round(t, l.a)
				if tc.reply == alice {
					l.want(t, next.Page, "sent", "")
					reply(alice)
					if len(f.Requests()) != 4 || l.count(t, `SELECT count(*) FROM audit_log WHERE action=$1`, accountlinks.ActionLinkRejected) != 2 {
						t.Fatal("a held Account link reply reached Telegram or skipped the link decision")
					}
					return
				}
				l.want(t, next.Page, "waiting", "")
				if len(f.Requests()) != 3 || l.count(t, `SELECT count(*) FROM direct_messages
					WHERE page_id=$1 AND next_attempt_at=$2 AND attempts=0`, next.Page,
					l.business.Now().Add(7*time.Second+delivery.TokenMargin)) != 1 {
					t.Fatal("the third chat did not wait for the Connection")
				}
				l.business.Advance(7*time.Second + delivery.TokenMargin)
				l.round(t, l.b)
				l.want(t, next.Page, "sent", "")
			})
		}
	})
}

// Pause A after taking the token. B resolves the same bot independently.
func (l *directLive) pauseTelegramPage(t *testing.T, a *telegram.Adapter) func() error {
	t.Helper()
	l.a.Adapters[delivery.TypeTelegram] = a
	l.b.Adapters[delivery.TypeTelegram] = &telegram.Adapter{Conns: a.Conns, Holds: a.Holds}
	ready, resume := make(chan struct{}), make(chan struct{})
	a.Conns = duringTelegramLookup{a.Conns, sync.OnceFunc(func() {
		close(ready)
		<-resume
	})}
	done := make(chan error, 1)
	go func() {
		_, err := l.a.Round(t.Context())
		done <- err
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("Page did not look up the bot: %v", err)
	}
	finish := sync.OnceValue(func() error {
		close(resume)
		return <-done
	})
	t.Cleanup(func() { _ = finish() })
	if l.count(t, `SELECT count(*) FROM rate_limit_buckets WHERE subject_kind='connection'
		AND subject_id=$1 AND tokens=14`, l.tg) != 1 {
		t.Fatal("Page had not taken a token")
	}
	return finish
}

func TestIntegrationTelegramPageBeforeSend(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, tc := range []struct{ change, reason string }{
			{"reclaimed", ""}, {"expired at bucket", ""}, {"acknowledged", ""},
			{"unlinked", groups.PageAccountLinkDeleted}, {"disabled", groups.PageDirectMessagesDisabled},
			{"viewer", groups.PageNoAccountLink}, {"disabled User", groups.PageNoAccountLink},
			{"deleted Connection", groups.PageConnectionDeleted},
		} {
			t.Run(tc.change, func(t *testing.T) {
				l := newDirectLive(t, s)
				a, f := telegram429Recorded(t, l.tg, l.svc, l.a.Lease.Clocks, nil, 7)
				f.ResetFaults()
				if _, _, err := f.SendPrivate(t.Context(), faketelegram.Private{Token: faketelegram.SecondBotToken,
					From: faketelegram.Sender{ID: 85296374}, Text: "/start"}); err != nil {
					t.Fatal(err)
				}
				m := l.queue(t, "BeforeSend", true)
				finish := l.pauseTelegramPage(t, a)
				state, person := "not_delivered", "not_delivered"
				var attempts int64
				switch tc.change {
				case "reclaimed", "expired at bucket":
					if tc.change == "reclaimed" {
						l.real.Advance(delivery.Lease)
					} else {
						var err error
						l.withBucketLocked(t, func() { err = finish() }, func(groups.DBTX) error {
							l.real.Advance(delivery.Lease)
							return nil
						})
						if err != nil || len(f.Requests()) != 0 || l.count(t, `SELECT count(*) FROM direct_messages
							WHERE page_id=$1 AND state='sending' AND lease_until=$2 AND attempts=0`, m.Page, l.real.Now()) != 1 {
							t.Fatalf("expired worker sent after the lock wait: %v", err)
						}
					}
					l.round(t, l.b)
					l.want(t, m.Page, "sent", "")
					state, person, attempts = "sent", "delivered", 1
				case "acknowledged":
					l.ack(t, m.GroupPublicID)
					state, person = "dropped", "pending"
				case "unlinked":
					l.exec(t, `DELETE FROM account_links WHERE id=$1`, l.link)
				case "disabled":
					l.exec(t, `UPDATE organizations SET direct_messages=false WHERE id=$1`, l.orgID)
				case "viewer":
					l.exec(t, `UPDATE users SET role='viewer' WHERE id=$1`, l.user)
				case "disabled User":
					l.exec(t, `UPDATE users SET status='disabled' WHERE id=$1`, l.user)
				case "deleted Connection":
					l.exec(t, `UPDATE connections SET deleted_at=created_at WHERE id=$1`, l.tg)
				}
				if err := finish(); err != nil {
					t.Fatal(err)
				}
				l.want(t, m.Page, state, tc.reason)
				if int64(len(f.Requests())) != attempts ||
					l.count(t, `SELECT count(*) FROM direct_messages d JOIN page_users u ON u.page_id=d.page_id
						WHERE d.page_id=$1 AND d.attempts=$2 AND d.last_error_class IS NULL
						AND u.outcome=$3 AND u.reason IS NOT DISTINCT FROM d.reason`, m.Page, attempts, person) != 1 ||
					l.count(t, `SELECT count(*) FROM rate_limit_buckets WHERE subject_kind='connection'
						AND subject_id=$1 AND tokens=$2`, l.tg, float64(14-attempts)) != 1 ||
					strings.Contains(l.log.String(), "direct_message_attempt_failed") {
					t.Fatalf("unexpected Page accounting after %s, %d requests", tc.change, len(f.Requests()))
				}
			})
		}
	})
}

func TestIntegrationTelegramPreparedPage(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, tc := range []struct {
			name  string
			chats []int64
		}{{"private chat", []int64{85296374}}, {"Connection", []int64{85296375, 85296376}}} {
			t.Run(tc.name, func(t *testing.T) {
				l := newDirectLive(t, s)
				ctx := t.Context()
				holds := delivery.New(delivery.Config{OrgID: l.orgID, Store: l.b.Store, Business: l.business, Real: l.real})
				a, f := telegram429Recorded(t, l.tg, holds, l.a.Lease.Clocks, nil, 7)
				reply := l.accountLinkReply(t, a)
				if _, _, err := f.SendPrivate(ctx, faketelegram.Private{Token: faketelegram.SecondBotToken,
					From: faketelegram.Sender{ID: 85296374}, Text: "/start"}); err != nil {
					t.Fatal(err)
				}
				page := l.queue(t, "PreparedPage", true)
				finish := l.pauseTelegramPage(t, a)
				for _, chat := range tc.chats {
					reply(chat)
				}
				f.ResetFaults()
				until := l.business.Now().Add(7 * time.Second)
				l.real.Advance(2 * time.Second)
				l.business.Advance(2 * time.Second)
				if err := finish(); err != nil {
					t.Fatal(err)
				}
				l.want(t, page.Page, "waiting", "")
				if len(f.Requests()) != len(tc.chats) || strings.Contains(l.log.String(), "direct_message_attempt_failed") ||
					l.count(t, `SELECT count(*) FROM telegram_chat_holds WHERE connection_id=$1`, l.tg) != int64(len(tc.chats)) ||
					l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND next_attempt_at=$2
						AND attempts=0 AND last_error_class IS NULL`, page.Page, until) != 1 {
					t.Fatal("a prepared Page sent, recorded another receipt or lost the original deadline")
				}
				l.business.Set(until)
				l.round(t, l.a)
				l.want(t, page.Page, "sent", "")
				if len(f.Requests()) != len(tc.chats)+1 {
					t.Fatal("expected one Page after expiry")
				}
			})
		}
	})
}

// Pause the edit after taking its token. Another replica can claim an
// expired lease, or hold the original chat through an Account link reply.
func TestIntegrationTelegramPreparedEdit(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, change := range []string{"slow lookup", "reclaimed", "unlinked", "changed chat", "reply"} {
			t.Run(change, func(t *testing.T) {
				l := newDirectLive(t, s)
				const chat = 85296374
				holds := delivery.New(delivery.Config{OrgID: l.orgID, Store: l.b.Store, Business: l.business, Real: l.real})
				a, f := telegram429Recorded(t, l.tg, holds, l.a.Lease.Clocks, delayedRecord(func() {
					l.real.Advance(2 * time.Second)
				}), 7)
				f.ResetFaults()
				reply := l.accountLinkReply(t, a)
				if _, _, err := f.SendPrivate(t.Context(), faketelegram.Private{Token: faketelegram.SecondBotToken,
					From: faketelegram.Sender{ID: chat}, Text: "/start"}); err != nil {
					t.Fatal(err)
				}
				l.a.Adapters[delivery.TypeTelegram] = a
				m := l.queue(t, "PreparedEdit", true)
				l.round(t, l.a)
				l.want(t, m.Page, "sent", "")
				l.business.Advance(time.Second)
				l.ack(t, m.GroupPublicID)
				finish := l.pauseTelegramPage(t, a)
				state, reason, edits, requests := "edited", "", 1, 2
				switch change {
				case "slow lookup":
					// The request finishes past the original lease.
					l.real.Advance(delivery.Lease - time.Second)
					l.resolve(t, m.GroupPublicID)
				case "reclaimed":
					l.real.Advance(delivery.Lease)
					l.round(t, l.b)
				case "unlinked":
					l.exec(t, `DELETE FROM account_links WHERE id=$1`, l.link)
					state, edits, requests = "none", 0, 1
				case "changed chat":
					l.exec(t, `UPDATE account_links SET external_id='85296375' WHERE id=$1`, l.link)
					state, reason, edits, requests = "failed", groups.PageNoAccountLink, 0, 1
				case "reply":
					if err := f.SetFault(fakeserver.Fault{Path: "/bot*/sendMessage", Status: 429, RetryAfterSeconds: 7, Times: 1}); err != nil {
						t.Fatal(err)
					}
					reply(chat)
					until := l.business.Now().Add(7 * time.Second)
					l.business.Advance(2 * time.Second)
					if err := finish(); err != nil {
						t.Fatal(err)
					}
					l.want(t, m.Page, "sent", "")
					if len(f.Requests()) != 2 || l.count(t, `SELECT count(*) FROM telegram_chat_holds WHERE connection_id=$1`, l.tg) != 1 ||
						l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state='due'
 AND edit_next_attempt_at=$2 AND edit_attempts=0 AND edit_first_failed_at IS NULL`, m.Page, until) != 1 {
						t.Fatal("the edit lost the hold deadline or recorded a second receipt")
					}
					l.business.Set(until)
					l.round(t, l.b)
					requests++
				}
				if err := finish(); err != nil {
					t.Fatal(err)
				}
				l.want(t, m.Page, "sent", "")
				msgs := f.Messages(chat)
				if len(f.Requests()) != requests || len(msgs) != 2 || len(msgs[1].Edits) != edits ||
					l.count(t, `SELECT count(*) FROM direct_messages d JOIN page_users u ON u.page_id=d.page_id AND u.user_id=d.user_id
 WHERE d.page_id=$1 AND d.chat_id='85296374' AND d.message_id=$2 AND d.attempts=1 AND d.snooze_buttons_confirmed
 AND d.snooze_button_seconds IS NOT NULL AND u.outcome='delivered' AND d.edit_state=$3 AND d.edit_attempts=$4
 AND coalesce(d.edit_error,'')=$5 AND d.edit_next_attempt_at IS NULL
 AND ((d.account_link_id IS NULL AND d.edit_status IS NULL) OR (d.account_link_id=$6 AND d.edit_status='acknowledged'))`,
						m.Page, fmt.Sprint(msgs[1].ID), state, edits, reason, l.link) != 1 {
					t.Fatalf("%s: expected %s with %d edits and the original delivered Page", change, state, edits)
				}
			})
		}
	})
}

func TestIntegrationDirectBudget(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		m := l.queue(t, "Retry", true)
		l.sender.send = func(delivery.DirectContent) delivery.DirectOutcome {
			return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
		}
		for i := range delivery.TransientBudgetAttempts {
			d, err := l.a.Round(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if i < delivery.TransientBudgetAttempts-1 {
				l.want(t, m.Page, "waiting", "")
				l.business.Advance(d)
			}
		}
		l.want(t, m.Page, "not_delivered", groups.PageDirectBudgetUsed)
		if n := l.count(t, `SELECT count(*) FROM timeline_entries WHERE event='page_not_delivered'`); n != 1 {
			t.Fatalf("failures recorded %d times", n)
		}
		if l.count(t, `SELECT count(*) FROM destinations WHERE health='broken'`) != 0 {
			t.Fatal("made a Destination Broken")
		}
	})
}

// advanceAtLock advances only the business clock once the warning has a lease,
// before the worker reads the Page. No scheduler timing is involved.
type advanceAtLock struct {
	delivery.DirectPageSettler
	advance func()
}

func (s advanceAtLock) LockDirectGroup(ctx context.Context, tx groups.DBTX, id int64) (*groups.Group, error) {
	s.advance()
	return s.DirectPageSettler.LockDirectGroup(ctx, tx, id)
}

func TestIntegrationDirectCriticalDueAtPreparation(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		warning := l.queue(t, "Warning", false)
		critical := l.queue(t, "Critical", true)
		l.exec(t, `UPDATE direct_messages SET next_attempt_at=$1 WHERE page_id=$2`, l.business.Now().Add(time.Second), critical.Page)
		l.a.DirectPages = advanceAtLock{l.groups, sync.OnceFunc(func() { l.business.Advance(time.Second) })}
		l.round(t, l.a)
		l.round(t, l.b)
		l.want(t, critical.Page, "sent", "")
		l.want(t, warning.Page, "waiting", "")
		if n := l.count(t, `SELECT attempts FROM direct_messages WHERE page_id=$1`, warning.Page); n != 0 {
			t.Fatal("a warning overtook the critical Page")
		}
		l.business.Advance(time.Second)
		l.round(t, l.b)
		l.want(t, warning.Page, "sent", "")
	})
}

func TestIntegrationDirectLongSnoozeList(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		first := l.queue(t, "First", true)
		next := l.queue(t, "Next", true)
		l.exec(t, `UPDATE routes SET snooze_durations_seconds=ARRAY(SELECT i*60 FROM generate_series(1,257) i)
			WHERE org_id=$1`, l.orgID)
		l.sender.send = func(m delivery.DirectContent) delivery.DirectOutcome {
			if len(m.Message.Buttons) != buttons.MaxSnoozeDurations+1 {
				return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
			}
			return acceptedDirect(m)
		}
		l.round(t, l.a)
		l.want(t, first.Page, "sent", "")
		l.want(t, next.Page, "waiting", "")
		l.business.Advance(time.Second)
		l.round(t, l.b)
		l.want(t, next.Page, "sent", "")
		if l.count(t, `SELECT count(*) FROM direct_messages WHERE snooze_buttons_confirmed
            AND cardinality(snooze_button_seconds)=$1`, buttons.MaxSnoozeDurations) != 2 {
			t.Fatal("stored durations not on the keyboard")
		}
	})
}

// A Destination test can exhaust its budget after Telegram's response but before
// the adapter can lock the Connection bucket to persist the shared hold.
func TestIntegrationTelegramLimitedCancellation(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		svc := delivery.New(delivery.Config{OrgID: l.orgID, Store: l.a.Store, Business: l.business, Real: l.real})
		l.seedBucket(t)
		a, f := telegram429(t, l.tg, svc)
		// The interactive path grants the initial tokens. The adapter shares the real database bucket.
		path := deliverytest.Unlimited(l.orgID, l.a.Lease.Clocks)
		sub := delivery.Subject{Destination: &delivery.Destination{ID: 1, Type: delivery.TypeTelegram, Connection: &l.tg}}
		msg := delivery.Message{Lines: []string{"Page test"}}
		for i, step := range []struct {
			op    delivery.Op
			chat  int64
			scope delivery.Scope
		}{
			{delivery.PublishOp(a, msg), faketelegram.ChannelID, delivery.ScopeDestination},
			{delivery.ReplyOp(a, delivery.Root{}, msg), faketelegram.GroupID, delivery.ScopeConnection},
		} {
			ctx, cancel := context.WithCancel(t.Context())
			until := l.business.Now().Add(7 * time.Second)
			var out delivery.Outcome
			var callErr error
			l.withBucketLocked(t, func() { out, callErr = path.Do(ctx, sub, step.op) }, func(groups.DBTX) error {
				l.business.Advance(5 * time.Second)
				cancel()
				return nil
			})
			cancel()
			if callErr != nil || out.Kind != delivery.OutcomeRetryAfter || out.Status != 429 || out.Scope != step.scope ||
				len(f.Requests()) != i+1 {
				t.Fatalf("response %d: %s, %d, %s: %v", i, out.Kind, out.Status, out.Scope, callErr)
			}
			if d, err := svc.TelegramHold(t.Context(), l.tg, fmt.Sprint(step.chat)); err != nil || d.RetryAfter != 2*time.Second {
				t.Fatalf("shared hold after cancellation: %v, %v", d, err)
			}
			if n := l.count(t, `SELECT count(*) FROM rate_limit_buckets WHERE org_id=$1 AND subject_kind='connection'
				AND subject_id=$2 AND refilled_at=$3`, l.orgID, l.tg, until); n != int64(i) {
				t.Fatalf("after %d chats: %d held Connection buckets", i+1, n)
			}
		}
	})
}

func (l *directLive) seedBucket(t *testing.T) {
	t.Helper()
	l.exec(t, `INSERT INTO rate_limit_buckets (subject_kind,subject_id,org_id,tokens,refilled_at)
		VALUES ('connection',$1,$2,15,$3)`, l.tg, l.orgID, l.business.Now())
}

// withBucketLocked applies change after the worker is blocked on the Connection
// bucket. The commit makes the change visible to the worker's next statement.
func (l *directLive) withBucketLocked(t *testing.T, work func(), change func(groups.DBTX) error) {
	t.Helper()
	done := make(chan struct{})
	err := pgxTx(t, l.live, func(tx groups.DBTX) error {
		var pid int32
		if err := tx.QueryRow(t.Context(), `SELECT pg_backend_pid() FROM rate_limit_buckets
			WHERE org_id=$1 AND subject_kind='connection' AND subject_id=$2 FOR UPDATE`, l.orgID, l.tg).Scan(&pid); err != nil {
			return err
		}
		go func() {
			defer close(done)
			work()
		}()
		if !l.blockedOrDone(t, done, pid) {
			t.Error("the worker did not wait for the Connection bucket")
		}
		return change(tx)
	})
	if err != nil {
		t.Fatal(err)
	}
	<-done
}

func TestIntegrationDirectBlockedBucket(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, tc := range []struct{ name, reason string }{
			{"disabled", groups.PageDirectMessagesDisabled}, {"viewer", groups.PageNoAccountLink}, {"held", ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				l := newDirectLive(t, s)
				l.seedBucket(t)
				m := l.queue(t, "Waiting", false)
				var calls atomic.Int32
				l.sender.send = func(m delivery.DirectContent) delivery.DirectOutcome {
					calls.Add(1)
					return acceptedDirect(m)
				}
				ctx := t.Context()
				until := l.business.Now().Add(7 * time.Second)
				var roundErr error
				l.withBucketLocked(t, func() { _, roundErr = l.a.Round(ctx) }, func(tx groups.DBTX) error {
					var err error
					switch tc.name {
					case "disabled":
						_, err = tx.Exec(ctx, `UPDATE organizations SET direct_messages=false WHERE id=$1`, l.orgID)
					case "viewer":
						_, err = tx.Exec(ctx, `UPDATE users SET role='viewer' WHERE org_id=$1 AND id=$2`, l.orgID, l.user)
					case "held":
						_, err = tx.Exec(ctx, `INSERT INTO telegram_chat_holds (org_id,connection_id,chat_id,held_until,limited_at)
							VALUES ($1,$2,'85296374',$3,$4)`, l.orgID, l.tg, until, l.real.Now())
					}
					return err
				})
				if roundErr != nil || calls.Load() != 0 || l.count(t, `SELECT count(*) FROM rate_limit_buckets
					WHERE org_id=$1 AND subject_kind='connection' AND subject_id=$2 AND tokens=15`, l.orgID, l.tg) != 1 {
					t.Fatalf("a refused Page spent a token or made %d calls: %v", calls.Load(), roundErr)
				}
				if tc.reason != "" {
					l.want(t, m.Page, "not_delivered", tc.reason)
					return
				}
				l.want(t, m.Page, "waiting", "")
				if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND next_attempt_at=$2 AND attempts=0`, m.Page, until) != 1 {
					t.Fatal("the Page missed the shared chat deadline")
				}
			})
		}
	})
}

// The second chat is limited 59 real seconds after the first. A five-second
// lock wait puts settlement outside the window but must not move either clock
// reading of the 429 or extend its seven-second hold.
func TestIntegrationDirectDelayed429(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		l.seedBucket(t)
		m := l.queue(t, "LateHold", true)
		ctx := t.Context()
		svc := delivery.New(delivery.Config{OrgID: l.orgID, Store: l.a.Store, Business: l.business, Real: l.real})
		first := deliverytest.RetryAfter(time.Second, delivery.ScopeDestination).Outcome
		if out, err := svc.TelegramLimited(ctx, l.tg, "12345678", first); err != nil || out.Scope != delivery.ScopeDestination {
			t.Fatalf("first chat: %v, %v", out, err)
		}
		l.real.Advance(59 * time.Second)
		at, until := l.real.Now(), l.business.Now().Add(7*time.Second)
		l.delayDirect429(t, m, 7*time.Second, func() error {
			l.business.Advance(5 * time.Second)
			l.real.Advance(5 * time.Second)
			n, err := svc.PruneTelegramHolds(ctx, l.orgID, l.business.Now(), 10)
			if n != 0 {
				t.Errorf("pruned %d receipts before delayed settlement", n)
			}
			return err
		})
		l.want(t, m.Page, "waiting", "")
		if d, err := svc.TelegramHold(ctx, l.tg, "85296374"); err != nil || d.RetryAfter != 2*time.Second {
			t.Fatalf("remaining private hold %v: %v", d.RetryAfter, err)
		}
		if n := l.count(t, `SELECT count(*) FROM telegram_chat_holds h
			JOIN rate_limit_buckets b ON b.org_id=h.org_id AND b.subject_id=h.connection_id AND b.subject_kind='connection'
			JOIN direct_messages m ON m.org_id=h.org_id AND m.connection_id=h.connection_id
			WHERE h.org_id=$1 AND h.chat_id='85296374' AND m.page_id=$2 AND h.limited_at=$3
			  AND b.refilled_at=$4 AND h.held_until=$4 AND m.next_attempt_at=$4 AND m.attempts=0`, l.orgID, m.Page, at, until); n != 1 {
			t.Fatal("the private chat, Connection or retry did not use the receipt time")
		}
		l.sender.send = acceptedDirect
		l.business.Advance(2 * time.Second)
		l.round(t, l.b)
		l.want(t, m.Page, "sent", "")
	})
}

// A later answer can commit while an earlier one is waiting on the bucket.
// Two receipts over a minute apart must not widen the hold in either order.
func TestIntegrationTelegramHoldWindow(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		l.seedBucket(t)
		ctx := t.Context()
		svc := delivery.New(delivery.Config{OrgID: l.orgID, Store: l.a.Store, Business: l.business, Real: l.real})
		var out delivery.Outcome
		var callErr error
		l.withBucketLocked(t, func() {
			out, callErr = svc.TelegramLimited(ctx, l.tg, "12345678", deliverytest.RetryAfter(7*time.Second, delivery.ScopeDestination).Outcome)
		}, func(tx groups.DBTX) error {
			l.real.Advance(61 * time.Second)
			_, err := tx.Exec(ctx, `INSERT INTO telegram_chat_holds (org_id,connection_id,chat_id,held_until,limited_at)
				VALUES ($1,$2,'85296374',$3,$4)`, l.orgID, l.tg, l.business.Now().Add(7*time.Second), l.real.Now())
			return err
		})
		if callErr != nil || out.Scope != delivery.ScopeDestination || l.count(t, `SELECT count(*) FROM rate_limit_buckets
			WHERE org_id=$1 AND subject_kind='connection' AND subject_id=$2 AND tokens=15`, l.orgID, l.tg) != 1 {
			t.Fatalf("first chat settled last: %v, %v", out.Scope, callErr)
		}
	})
}

func (l *directLive) destination(t *testing.T) int64 {
	t.Helper()
	return l.count(t, `INSERT INTO destinations (org_id, public_id, type, name, connection_id,
			telegram_channel_id, telegram_channel_chat_id, telegram_discussion_chat_id, mentions, limiter_limit,
			limiter_per_seconds, health, created_at, updated_at) VALUES ($1, 'DSAAAAAAAAAAT1', 'telegram', 'alerts', $2,
			'@muster_alerts', $3, $4, '{}', 1000, 1, 'healthy', $5, $5) RETURNING id`,
		l.orgID, l.tg, faketelegram.ChannelID, faketelegram.GroupID, t0)
}

// A pending edit owns the delivery before taking the Connection token. A refusal
// of a Page of the same Alert Group re-renders that delivery under the group lock.
func TestIntegrationDirectRefusalLockOrder(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		ctx := t.Context()
		dest := l.destination(t)
		l.attach(t, dest)
		m := l.queue(t, "Refused", false)
		l.exec(t, `UPDATE direct_messages SET next_attempt_at=$1 WHERE page_id=$2`, l.business.Now().Add(time.Minute), m.Page)
		l.rec.Script(deliverytest.MethodPublish, publishedAs("41", ""))
		l.round(t, l.a)
		l.fire(t, "Refused", "Refused", "Refused/b")
		l.business.Advance(time.Minute)
		id := l.count(t, `UPDATE deliveries SET lease_owner='editor', lease_until=$1
			WHERE alert_group_id=$2 AND destination_id=$3 AND published_at IS NOT NULL AND state='pending' RETURNING id`,
			l.real.Now().Add(delivery.Lease), m.Group, dest)
		l.exec(t, `UPDATE users SET role='viewer' WHERE id=$1`, l.user)

		tx, err := l.d.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		q := dbgen.New(tx)
		var pid int32
		if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
			t.Fatal(err)
		}
		if _, err := q.GetLeasedDelivery(ctx, dbgen.GetLeasedDeliveryParams{OrgID: l.orgID, ID: id,
			Owner: "editor", Now: l.real.Now()}); err != nil {
			t.Fatal(err)
		}
		var roundErr error
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, roundErr = l.b.Round(ctx)
		}()
		if !l.blockedOrDone(t, done, pid) {
			t.Error("the refusal did not wait for the pending edit")
		}
		// Fail immediately on inversion instead of waiting for deadlock detection.
		var bucket int64
		err = tx.QueryRow(ctx, `SELECT subject_id FROM rate_limit_buckets WHERE org_id=$1
			AND subject_kind='connection' AND subject_id=$2 FOR UPDATE NOWAIT`, l.orgID, l.tg).Scan(&bucket)
		if err == nil {
			var take dbgen.TakeTokensRow
			take, err = q.TakeTokens(ctx, dbgen.TakeTokensParams{OrgID: l.orgID, Now: l.business.Now(),
				ConnectionID: pgtype.Int8{Int64: l.tg, Valid: true}, DestinationID: pgtype.Int8{Int64: dest, Valid: true}})
			if err == nil && !take.Taken {
				t.Error("the edit was denied a token")
			}
		}
		if err == nil {
			err = tx.Commit(ctx)
		} else {
			_ = tx.Rollback(ctx)
		}
		<-done
		if err != nil || roundErr != nil {
			t.Fatalf("edit: %v, worker: %v", err, roundErr)
		}
		l.noDeadlock(t)
		l.want(t, m.Page, "not_delivered", groups.PageNoAccountLink)
	})
}

// A 429 after the run stopped still holds the chat. Dropping the Page records
// no Timeline entry, so the dispatcher never re-renders while holding the bucket.
func TestIntegrationDirectStopped429(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		m := l.queue(t, "Stopped", false)
		var renders atomic.Int32
		l.groups.SetRerender(func(context.Context, groups.DBTX, groups.Rendering) error {
			renders.Add(1)
			return nil
		})
		l.sender.send = func(delivery.DirectContent) delivery.DirectOutcome {
			if _, err := l.d.Pool.Exec(t.Context(), `UPDATE notification_rule_runs SET state='stopped' WHERE id=$1`, m.RuleRun); err != nil {
				t.Error(err)
			}
			return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: 7 * time.Second}}
		}
		l.round(t, l.a)
		l.want(t, m.Page, "dropped", "")
		if renders.Load() != 0 || l.count(t, `SELECT count(*) FROM telegram_chat_holds WHERE connection_id=$1`, l.tg) != 1 {
			t.Fatal("a stopped Page re-rendered or lost the hold")
		}
	})
}

// Each replica's manual clocks below stand at receipt. The order of calls to
// TelegramLimited is the commit order, independent of the two receipt times.
func TestIntegrationTelegramReceipts(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		ctx := t.Context()
		type receipt struct {
			chat      string
			at, delay int
		}
		for _, tc := range []struct {
			name             string
			answers          []receipt
			a, b, connection int
		}{
			{"later longer", []receipt{{"a", 0, 1}, {"b", 1, 30}}, 1, 31, 31},
			{"later longer commits first", []receipt{{"b", 1, 30}, {"a", 0, 1}}, 1, 31, 31},
			{"later shorter", []receipt{{"a", 0, 30}, {"b", 1, 1}}, 30, 2, 2},
			{"later shorter commits first", []receipt{{"b", 1, 1}, {"a", 0, 30}}, 30, 2, 2},
			{"equal", []receipt{{"a", 0, 1}, {"b", 0, 30}}, 1, 30, 30},
			{"equal reversed", []receipt{{"b", 0, 30}, {"a", 0, 1}}, 1, 30, 30},
			{"overlap", []receipt{{"a", 0, 30}, {"a", 2, 1}, {"b", 1, 5}}, 30, 6, 6},
			{"overlap reversed", []receipt{{"a", 2, 1}, {"b", 1, 5}, {"a", 0, 30}}, 30, 6, 6},
			{"one chat", []receipt{{"a", 0, 30}, {"a", 1, 1}, {"a", 1, 3}}, 30, 0, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				l.exec(t, `DELETE FROM telegram_chat_holds WHERE connection_id=$1`, l.tg)
				l.exec(t, `DELETE FROM rate_limit_buckets WHERE subject_kind='connection' AND subject_id=$1`, l.tg)
				l.seedBucket(t)
				for _, r := range tc.answers {
					offset := time.Duration(r.at) * time.Second
					svc := delivery.New(delivery.Config{OrgID: l.orgID, Store: l.a.Store,
						Business: clock.NewManual(l.business.Now().Add(offset)), Real: clock.NewManual(l.real.Now().Add(offset))})
					out, err := svc.TelegramLimited(ctx, l.tg, r.chat, deliverytest.RetryAfter(time.Duration(r.delay)*time.Second, delivery.ScopeDestination).Outcome)
					if err != nil || tc.connection == 0 && out.Scope != delivery.ScopeDestination {
						t.Fatalf("receipt %v: %v, %v", r, out.Scope, err)
					}
				}
				svc := delivery.New(delivery.Config{OrgID: l.orgID, Store: l.a.Store, Business: l.business, Real: l.real})
				for chat, wait := range map[string]int{"a": tc.a, "b": tc.b} {
					until, err := dbgen.New(l.d.Pool).TelegramChatHold(ctx, dbgen.TelegramChatHoldParams{
						OrgID: l.orgID, ConnectionID: l.tg, ChatID: chat,
					})
					remaining := max(until.Sub(l.business.Now()), 0)
					if err != nil || remaining != time.Duration(wait)*time.Second {
						t.Fatalf("chat %s: %s, want %ds: %v", chat, remaining, wait, err)
					}
					got, err := svc.TelegramHold(ctx, l.tg, chat)
					effective := max(wait, tc.connection)
					if err != nil || got.NotSent != (effective != 0) || got.RetryAfter != time.Duration(effective)*time.Second {
						t.Fatalf("before HTTP in %s: %s, want %ds: %v", chat, got.RetryAfter, effective, err)
					}
				}
				l.checkThirdChat(t, tc.connection)
				if tc.connection == 0 {
					// The held row of the longer answer survives cleanup of the shorter one.
					l.real.Advance(delivery.TelegramWindow + delivery.Lease + 2*time.Second)
					n, err := svc.PruneTelegramHolds(ctx, l.orgID, l.business.Now().Add(5*time.Second), 1)
					if err != nil || n != 1 || l.count(t, `SELECT count(*) FROM telegram_chat_holds WHERE connection_id=$1 AND held_until=$2`,
						l.tg, l.business.Now().Add(30*time.Second)) != 1 {
						t.Fatalf("pruned overlapping receipts: %d, %v", n, err)
					}
				}
			})
		}
	})
}

func (l *directLive) checkThirdChat(t *testing.T, seconds int) {
	t.Helper()
	until := l.business.Now().Add(time.Duration(seconds) * time.Second)
	if l.count(t, `SELECT count(*) FROM rate_limit_buckets WHERE org_id=$1 AND subject_kind='connection'
		AND subject_id=$2 AND refilled_at=$3`, l.orgID, l.tg, until) != 1 {
		t.Fatalf("expected Connection deadline %s", until)
	}
	if seconds > 0 {
		ok, due, err := delivery.ConnectionToken(t.Context(), l.d.Pool, l.orgID, l.tg, until.Add(-time.Second))
		if err != nil || ok || !due.Equal(until) {
			t.Fatalf("third chat before expiry: taken %t, due %v, %v", ok, due, err)
		}
	}
	if ok, _, err := delivery.ConnectionToken(t.Context(), l.d.Pool, l.orgID, l.tg, until); err != nil || !ok {
		t.Fatalf("third chat at expiry: taken %t, %v", ok, err)
	}
}

// delayDirect429 holds the Alert Group until the worker has the reply, then
// lets another sender settle before releasing the worker.
func (l *directLive) delayDirect429(t *testing.T, m delivery.DirectMessage, delay time.Duration, blocked func() error) {
	t.Helper()
	ctx := t.Context()
	start, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	l.sender.send = func(delivery.DirectContent) delivery.DirectOutcome {
		close(start)
		<-release
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: delay}}
	}
	var roundErr error
	go func() {
		defer close(done)
		_, roundErr = l.a.Round(ctx)
	}()
	select {
	case <-start:
	case <-done:
		t.Fatalf("no direct send: %v", roundErr)
	}
	unblock := sync.OnceFunc(func() { close(release) })
	err := pgxTx(t, l.live, func(tx groups.DBTX) error {
		var pid int32
		if err := tx.QueryRow(ctx, `SELECT pg_backend_pid() FROM alert_groups
				WHERE org_id=$1 AND id=$2 FOR NO KEY UPDATE`, l.orgID, m.Group).Scan(&pid); err != nil {
			return err
		}
		unblock()
		if !l.blockedOrDone(t, done, pid) {
			t.Error("the response did not wait for the Alert Group")
		}
		return blocked()
	})
	unblock()
	<-done
	if err != nil || roundErr != nil {
		t.Fatalf("locking and settling the Page: %v, %v", err, roundErr)
	}
}

func TestIntegrationDirectReverseSettlement(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, tc := range []struct{ first, second int }{{1, 30}, {30, 1}} {
			t.Run(fmt.Sprintf("%ds then %ds", tc.first, tc.second), func(t *testing.T) {
				l := newDirectLive(t, s)
				m := l.queue(t, "Reverse", true)
				ctx := t.Context()
				svc := delivery.New(delivery.Config{OrgID: l.orgID, Store: l.a.Store, Business: l.business, Real: l.real})
				start := l.business.Now()
				first := time.Duration(tc.first) * time.Second
				second := time.Duration(tc.second) * time.Second
				l.delayDirect429(t, m, first, func() error {
					l.business.Advance(time.Second)
					l.real.Advance(time.Second)
					out, err := svc.TelegramLimited(ctx, l.tg, "12345678", deliverytest.RetryAfter(second, delivery.ScopeDestination).Outcome)
					if err != nil {
						return fmt.Errorf("record the other chat: %w", err)
					}
					if out.Scope != delivery.ScopeDestination {
						return fmt.Errorf("other chat held %s", out.Scope)
					}
					l.business.Advance(2 * time.Second)
					l.real.Advance(2 * time.Second)
					return nil
				})
				l.want(t, m.Page, "waiting", "")
				if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND next_attempt_at=$2 AND attempts=0`,
					m.Page, start.Add(first)) != 1 {
					t.Fatal("the first chat lost its own retry deadline")
				}
				until := start.Add(time.Second + second)
				ok, due, err := delivery.ConnectionToken(ctx, l.d.Pool, l.orgID, l.tg, l.business.Now())
				if err != nil || ok != (tc.second == 1) || !ok && !due.Equal(until) {
					t.Fatalf("third chat at 3s: taken %t, due %v, want deadline %v, %v", ok, due, until, err)
				}
			})
		}
	})
}

// A second chat is rate limited at +59s. By the time recording returns the
// window has closed and even a short RetryAfter has expired.
func TestIntegrationTelegramRecorder(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, tc := range []struct {
			kind  string
			delay int
		}{{"Page", 1}, {"Root", 7}} {
			t.Run(tc.kind, func(t *testing.T) {
				l := newDirectLive(t, s)
				l.seedBucket(t)
				ctx := t.Context()
				svc := delivery.New(delivery.Config{OrgID: l.orgID, Store: l.a.Store, Business: l.business, Real: l.real})
				first := deliverytest.RetryAfter(time.Second, delivery.ScopeDestination).Outcome
				if out, err := svc.TelegramLimited(ctx, l.tg, "12345678", first); err != nil || out.Scope != delivery.ScopeDestination {
					t.Fatalf("first chat: %v, %v", out, err)
				}
				l.real.Advance(59 * time.Second)
				l.business.Advance(59 * time.Second)
				at, until := l.real.Now(), l.business.Now().Add(time.Duration(tc.delay)*time.Second)
				records := 0
				a, f := telegram429Recorded(t, l.tg, svc, l.a.Lease.Clocks, delayedRecord(func() {
					l.real.Advance(2 * time.Second)
					l.business.Advance(2 * time.Second)
					records++
				}), tc.delay)
				if tc.kind == "Page" {
					m := l.queue(t, "Logged", true)
					l.a.Adapters[delivery.TypeTelegram] = a
					l.round(t, l.a)
					l.want(t, m.Page, "waiting", "")
					if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND next_attempt_at=$2 AND attempts=0`,
						m.Page, until) != 1 {
						t.Fatal("expired retry restarted")
					}
				} else {
					path := deliverytest.Unlimited(l.orgID, l.a.Lease.Clocks)
					sub := delivery.Subject{Destination: &delivery.Destination{ID: 1, Type: delivery.TypeTelegram, Connection: &l.tg}}
					out, err := path.Do(ctx, sub, delivery.PublishOp(a, delivery.Message{Lines: []string{"test"}}))
					if err != nil || out.Kind != delivery.OutcomeRetryAfter || out.Scope != delivery.ScopeConnection {
						t.Fatalf("ordinary chat: %s, %s, %v", out.Kind, out.Scope, err)
					}
				}
				if records != 1 || len(f.Requests()) != 1 {
					t.Fatalf("%d records, %d requests", records, len(f.Requests()))
				}
				if n := l.count(t, `SELECT count(*) FROM telegram_chat_holds h
					JOIN rate_limit_buckets b ON b.org_id=h.org_id AND b.subject_id=h.connection_id AND b.subject_kind='connection'
					WHERE h.org_id=$1 AND h.connection_id=$2 AND h.limited_at=$3 AND h.held_until=$4 AND b.refilled_at=$4`,
					l.orgID, l.tg, at, until); n != 1 {
					t.Fatal("chat or Connection deadline changed during recording")
				}
			})
		}
	})
}

// One head does not mean one due Page. A deleted link is a terminal refusal
// without a token, leaving it for the same person's next Page before rank 2.
func TestIntegrationDirectReplacementLink(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		l.a.Batch = 2
		dest := l.destination(t)
		l.attach(t, dest)
		l.fire(t, "Edit", "Edit")
		l.rec.Script(deliverytest.MethodPublish, publishedAs("41", ""))
		l.round(t, l.a)
		l.fire(t, "Edit", "Edit", "Edit/b")
		l.business.Advance(time.Minute)
		edit := l.count(t, `UPDATE deliveries SET urgent=true, configuration_only=true, next_attempt_at=$1
			WHERE destination_id=$2 AND published_at IS NOT NULL AND state='pending' RETURNING id`, l.business.Now(), dest)
		l.attach(t)
		first := l.queue(t, "Before", true)
		l.exec(t, `DELETE FROM account_links WHERE id=$1`, l.link)
		l.link = l.count(t, `INSERT INTO account_links (org_id,public_id,user_id,messenger,connection_id,external_id,created_at)
			VALUES ($1,'AKAAAAAAAAAAA2',$2,'telegram',$3,'85296375',$4) RETURNING id`, l.orgID, l.user, l.tg, l.business.Now())
		next := l.queue(t, "After", false)
		l.attach(t, dest)
		l.exec(t, `UPDATE connections SET limiter_limit=1, limiter_per_seconds=1 WHERE id=$1`, l.tg)
		l.exec(t, `UPDATE rate_limit_buckets SET tokens=1, refilled_at=$1 WHERE subject_kind='connection' AND subject_id=$2`,
			l.business.Now(), l.tg)
		l.round(t, l.a)
		l.want(t, first.Page, "not_delivered", groups.PageAccountLinkDeleted)
		l.want(t, next.Page, "sent", "")
		if n := l.count(t, `SELECT count(*) FROM deliveries WHERE id=$1 AND state='pending' AND next_attempt_at=$2`,
			edit, l.business.Now().Add(time.Second+delivery.TokenMargin)); n != 1 || l.rec.Count(deliverytest.MethodUpdate) != 0 {
			t.Fatal("configuration edit did not wait for the next token")
		}
		l.business.Advance(time.Second + delivery.TokenMargin)
		l.round(t, l.a)
		if l.rec.Count(deliverytest.MethodUpdate) != 1 {
			t.Fatal("configuration edit did not get the next token")
		}
	})
}

// Pause A after it took its tokens. Two 429s on B hold the Connection.
// The first prepared call discovers the hold in the adapter. A second one
// reaches the local gate with the Connection held, possibly for less time
// than its own channel. Neither may spend another token until both expire.
func TestIntegrationTelegramPreparedHold(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, tc := range []struct {
			name             string
			chat, connection int
		}{
			{"two private chats", 0, 7},
			{"longer channel hold", 30, 7},
			{"longer Connection hold", 7, 30},
		} {
			t.Run(tc.name, func(t *testing.T) {
				l := newDirectLive(t, s)
				l.preparedHold(t, tc.chat, tc.connection)
			})
		}
	})
}

func (l *directLive) preparedHold(t *testing.T, chat, connection int) {
	t.Helper()
	dest := l.destination(t)
	l.attach(t, dest)
	l.fire(t, "Prepared", "Prepared")
	want := int64(1)
	if chat > 0 {
		l.fire(t, "Another", "Another")
		want = 2
	}
	l.a.Concurrency = 2
	channel := delivery.New(delivery.Config{OrgID: l.orgID, Store: l.a.Store, Business: l.business, Real: l.real})
	private := delivery.New(delivery.Config{OrgID: l.orgID, Store: l.b.Store, Business: l.business, Real: l.real})
	a, f := telegram429(t, l.tg, channel)
	f.ResetFaults()
	l.a.Adapters[delivery.TypeTelegram] = a
	attempts := metrics.DeliveryAttempts.With("DSAAAAAAAAAAT1", "publication", "retry_after")
	before := attempts.Get()
	ready, resume := make(chan struct{}), make(chan struct{})
	var prepared atomic.Int64
	ctx := delivery.WithRoundHook(t.Context(), func(event string, _ int64) {
		switch event {
		case delivery.RoundPrepared:
			if prepared.Add(1) == want {
				close(ready)
			}
		case delivery.RoundRuns:
			<-resume
		}
	})
	done := make(chan error, 1)
	go func() {
		_, err := l.a.Round(ctx)
		done <- err
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("no prepared delivery: %v", err)
	}
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	if n := l.count(t, `SELECT count(*) FROM rate_limit_buckets WHERE org_id=$1 AND subject_id=$2
			AND subject_kind='connection' AND tokens=$3`, l.orgID, l.tg, float64(15-want)); n != 1 {
		t.Fatal("the first replica did not take a token")
	}
	for i, scope := range []delivery.Scope{delivery.ScopeDestination, delivery.ScopeConnection} {
		target, delay := fmt.Sprint(85296374+i), connection
		if i == 0 && chat > 0 {
			target, delay = fmt.Sprint(faketelegram.ChannelID), chat
		}
		out, err := private.TelegramLimited(t.Context(), l.tg, target,
			deliverytest.RetryAfter(time.Duration(delay)*time.Second, delivery.ScopeDestination).Outcome)
		if err != nil || out.Scope != scope {
			t.Fatalf("private hold %d: %s, %v", i, out.Scope, err)
		}
		l.real.Advance(time.Second)
	}
	wide := l.business.Now().Add(time.Duration(connection) * time.Second)
	until := l.business.Now().Add(time.Duration(max(chat, connection)) * time.Second)
	l.business.Advance(2 * time.Second)
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := l.count(t, `SELECT count(*) FROM deliveries WHERE destination_id=$1 AND state='pending'
			AND lease_owner IS NULL AND attempts=0 AND next_attempt_at=$2`, dest, until.Add(delivery.TokenMargin)); n != want {
		t.Fatalf("%d of %d prepared deliveries waited for both holds", n, want)
	}
	if l.count(t, `SELECT count(*) FROM rate_limit_buckets WHERE subject_kind='connection' AND subject_id=$1
			AND refilled_at=$2`, l.tg, wide) != 1 || l.count(t, `SELECT count(*) FROM telegram_chat_holds`) != 2 {
		t.Fatal("the prepared delivery changed a hold")
	}
	if wide.Before(until) {
		l.business.Set(wide.Add(delivery.TokenMargin))
		l.round(t, l.a)
		if l.count(t, `SELECT count(*) FROM rate_limit_buckets WHERE subject_kind='connection' AND subject_id=$1
				AND refilled_at=$2 AND tokens=1`, l.tg, wide) != 1 {
			t.Fatal("a held row spent the next Connection token")
		}
		if ok, _, err := delivery.ConnectionToken(t.Context(), l.d.Pool, l.orgID, l.tg, l.business.Now()); err != nil || !ok {
			t.Fatalf("another chat cannot use the Connection: %v", err)
		}
	}
	l.business.Set(until.Add(-time.Millisecond))
	l.round(t, l.a)
	if len(f.Requests()) != 0 || len(attemptLines(t, l.log.String())) != 0 || attempts.Get() != before {
		t.Fatal("a prepared delivery made or counted a call during a shared Connection hold")
	}
	l.business.Set(until.Add(delivery.TokenMargin))
	l.round(t, l.a)
	if int64(len(f.Requests())) != want || l.count(t, `SELECT count(*) FROM deliveries WHERE destination_id=$1 AND published_at IS NOT NULL`, dest) != want {
		t.Fatal("the prepared delivery did not publish once after expiry")
	}
}

func (r directRecorder) EditDirect(_ context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	if c.Class != outbound.ClassDelivery || c.Loudness != groups.Quiet || len(m.Message.Buttons) != 0 || m.ConnectionPublicID != "CN0000000000TG" || m.ChatID != "85296374" || m.MessageID != "81" {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	if r.edit != nil {
		return r.edit(m)
	}
	return acceptedDirect(m)
}

// Block the HTTP response while the other replica changes the Alert Group.
// Only acceptance of the send can turn the first status change into one edit.
func TestIntegrationDirectEditDuringSend(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, name := range []string{"ack and reopen", "indefinite snooze", "not sent", "unlink"} {
			t.Run(name, func(t *testing.T) {
				l := newDirectLive(t, s)
				l.exec(t, `UPDATE users SET time_zone='Europe/Moscow' WHERE id=$1`, l.user)
				m := l.queue(t, "Inflight", false)
				started, release := make(chan struct{}), make(chan struct{})
				unblock := sync.OnceFunc(func() { close(release) })
				defer unblock()
				l.sender.send = func(content delivery.DirectContent) delivery.DirectOutcome {
					close(started)
					<-release
					if name == "not sent" {
						return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
					}
					return acceptedDirect(content)
				}
				var lines []string
				l.sender.edit = func(content delivery.DirectContent) delivery.DirectOutcome {
					lines = append(lines, content.Message.Lines[1])
					return acceptedDirect(content)
				}
				done := make(chan error, 1)
				go func() { _, err := l.a.Round(t.Context()); done <- err }()
				select {
				case <-started:
				case err := <-done:
					t.Fatalf("send never started: %v", err)
				}
				want, status := "Acknowledged by alice at 15:00", "acknowledged"
				if name == "indefinite snooze" {
					who := l.alice
					who.Permissions = append(slices.Clone(who.Permissions), groups.PermissionSnooze)
					if _, err := l.groups.Snooze(t.Context(), who, m.GroupPublicID, groups.SnoozeEnd{NoEnd: true}); err != nil {
						t.Fatal(err)
					}
					want, status = "Snoozed by alice indefinitely", "snoozed"
				} else {
					l.ack(t, m.GroupPublicID)
				}
				if name == "ack and reopen" {
					l.business.Advance(time.Minute)
					l.snapshotOf(t, "Inflight", "resolved", "2026-10-07T11:00:00Z", "Inflight")
					l.business.Advance(time.Minute)
					l.snapshotOf(t, "Inflight", "firing", "2026-10-07T12:02:00Z", "Inflight")
					if l.count(t, `SELECT reopen_count FROM alert_groups WHERE id=$1`, m.Group) != 1 {
						t.Fatal("no Reopen during send")
					}
				}
				if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND state='sending' AND edit_state='none'
                    AND edit_status=$2 AND edit_at=$3 AND edit_actor_user_id=$4 AND edit_until IS NULL AND edit_next_attempt_at IS NULL`, m.Page, status, t0, l.user) != 1 {
					t.Fatal("lost or changed the first status while sending")
				}
				if name == "unlink" {
					l.exec(t, "DELETE FROM account_links WHERE id=$1", l.link)
				}
				l.round(t, l.b)
				unblock()
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				l.round(t, l.b)
				if name == "not sent" || name == "unlink" {
					if len(lines) != 0 || l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state='none' AND edit_status IS NULL AND edit_at IS NULL AND edit_actor_user_id IS NULL AND lease_until IS NULL`, m.Page) != 1 {
						t.Fatal("kept a provisional edit")
					}
					if name == "not sent" {
						l.want(t, m.Page, "dropped", "")
					} else {
						l.want(t, m.Page, "sent", "")
					}
					return
				}
				l.want(t, m.Page, "sent", "")
				l.resolve(t, m.GroupPublicID)
				l.both(t)
				if !slices.Equal(lines, []string{want}) || l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state='edited' AND edit_attempts=1 AND edit_at=$2`, m.Page, t0) != 1 {
					t.Fatalf("one edit, got %v", lines)
				}
			})
		}
	})
}

func TestIntegrationDirectEdit(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, name := range []string{"accepted", "fatal", "unlinked", "budget", "retry", "follow"} {
			t.Run(name, func(t *testing.T) {
				l := newDirectLive(t, s)
				l.exec(t, "UPDATE organizations SET time_zone='Asia/Tokyo'")
				m := l.queue(t, "DirectEdit", false)
				l.round(t, l.a)
				l.want(t, m.Page, "sent", "")
				var edits atomic.Int32
				var line string
				l.sender.edit = func(m delivery.DirectContent) delivery.DirectOutcome {
					line = m.Message.Lines[1]
					n := edits.Add(1)
					switch name {
					case "fatal":
						return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeFatal, Error: "account"}}
					case "budget":
						return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
					case "retry":
						if n == 1 {
							return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: 7 * time.Second}}
						}
						if n == 2 {
							return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
						}
					}
					return acceptedDirect(m)
				}
				if name == "follow" {
					l.fire(t, "Main", "Main")
					mainID := l.group(t, "Main")
					who := l.alice
					who.Permissions = append(slices.Clone(who.Permissions), groups.PermissionAttach)
					if _, err := l.groups.Attach(t.Context(), who, m.GroupPublicID, mainID); err != nil {
						t.Fatal(err)
					}
					l.ack(t, mainID)
				} else {
					l.ack(t, m.GroupPublicID)
				}
				if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state='due' AND edit_status='acknowledged' AND edit_actor_user_id=$2`, m.Page, l.user) != 1 {
					t.Fatal("no due edit in the dispatcher's transaction")
				}
				if name == "unlinked" {
					l.exec(t, "DELETE FROM account_links WHERE id=$1", l.link)
				}
				if name == "budget" {
					l.exec(t, "UPDATE direct_messages SET edit_attempts=$1 WHERE page_id=$2", delivery.TransientBudgetAttempts-1, m.Page)
				}
				l.both(t)
				state, attempts, calls := "edited", 1, int32(1)
				switch name {
				case "fatal":
					state = "failed"
				case "unlinked":
					state, attempts, calls = "none", 0, 0
				case "budget":
					state, attempts = "failed", int(delivery.TransientBudgetAttempts)
				case "retry":
					l.business.Advance(6 * time.Second)
					next := l.queue(t, "AfterRateLimit", false)
					l.round(t, l.b)
					l.want(t, next.Page, "waiting", "")
					if edits.Load() != 1 || l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_attempts=0 AND edit_next_attempt_at=$2`, m.Page, t0.Add(7*time.Second)) != 1 {
						t.Fatal("429 did not hold the edit and next send together")
					}
					l.business.Advance(time.Second)
					l.round(t, l.a)
					l.want(t, next.Page, "sent", "")
					if edits.Load() != 2 || l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_attempts=1 AND edit_first_failed_at=$2`, m.Page, l.business.Now()) != 1 {
						t.Fatal("retry lost the Transient budget or followed send spacing")
					}
					l.business.Advance(time.Minute)
					l.round(t, l.b)
					attempts, calls = 2, 3
				}
				l.round(t, l.b)
				l.want(t, m.Page, "sent", "")
				if edits.Load() != calls || (calls != 0 && line != "Acknowledged by alice at 21:00") || l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state=$2 AND edit_attempts=$3 AND edit_next_attempt_at IS NULL AND coalesce(edit_error,'')<>'account' AND chat_id='85296374' AND message_id='81'`, m.Page, state, attempts) != 1 {
					t.Fatalf("edit %q, calls %d, want %s in %d attempts: %s", line, edits.Load(), state, attempts, l.log.String())
				}
			})
		}
	})
}

func (l *directLive) secondBot(t *testing.T) int64 {
	t.Helper()
	return l.count(t, `INSERT INTO connections (org_id,public_id,type,name,telegram_bot_api_base_url,telegram_update_mode,
 bot_token_ciphertext,bot_token_key_id,bot_token_updated_at,limiter_limit,limiter_per_seconds,created_at,updated_at)
 VALUES ($1,'CN0000000000B8','telegram','second pager','http://tg2','long_polling','\x02','k1',$2,15,1,$2,$2) RETURNING id`, l.orgID, t0)
}

// Re-linking the same Telegram account through another bot retains the
// Account link id. Moving it back must never make Resolve replace Ack.
func TestIntegrationDirectEditRelink(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, name := range []string{"before", "sending", "transient", "429", "blocked 429", "accepted", "unlink", "chat"} {
			t.Run(name, func(t *testing.T) {
				l := newDirectLive(t, s)
				other := l.secondBot(t)
				m := l.queue(t, "Relink", false)
				unblock, started := make(chan struct{}), make(chan struct{})
				release := sync.OnceFunc(func() { close(unblock) })
				defer release()
				if name == "sending" {
					l.sender.send = func(c delivery.DirectContent) delivery.DirectOutcome {
						close(started)
						<-unblock
						return acceptedDirect(c)
					}
				} else {
					l.round(t, l.a)
					l.want(t, m.Page, "sent", "")
					l.ack(t, m.GroupPublicID)
				}
				var calls atomic.Int32
				l.sender.edit = func(c delivery.DirectContent) delivery.DirectOutcome {
					if calls.Add(1) == 1 && name != "sending" {
						close(started)
						<-unblock
						switch name {
						case "transient", "unlink":
							return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
						case "429", "blocked 429":
							return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: 7 * time.Second}}
						}
					}
					return acceptedDirect(c)
				}
				done := make(chan struct{})
				var workErr error
				before := name == "before" || name == "chat"
				if !before {
					go func() { defer close(done); _, workErr = l.a.Round(t.Context()) }()
					select {
					case <-started:
					case <-done:
						t.Fatalf("call never started: %v", workErr)
					}
					if name == "sending" {
						l.ack(t, m.GroupPublicID)
					}
				}
				switch name {
				case "blocked 429":
					// The call has started. Let its answer wait on the bucket,
					// then move the link before the worker can store the hold.
					l.withBucketLocked(t, func() {
						release()
						<-done
					}, func(tx groups.DBTX) error {
						_, err := tx.Exec(t.Context(), `UPDATE account_links SET connection_id=$1 WHERE id=$2`, other, l.link)
						return err
					})
				case "unlink":
					l.exec(t, `DELETE FROM account_links WHERE id=$1`, l.link)
				case "chat":
					l.exec(t, `UPDATE account_links SET external_id='85296375' WHERE id=$1`, l.link)
				default:
					l.exec(t, `UPDATE account_links SET connection_id=$1 WHERE id=$2`, other, l.link)
				}
				release()
				if !before {
					<-done
					if workErr != nil {
						t.Fatal(workErr)
					}
				}
				l.round(t, l.b)
				l.want(t, m.Page, "sent", "")
				state, reason, attempts, edits := "failed", groups.PageNoAccountLink, 1, int32(1)
				switch name {
				case "before", "sending", "chat":
					attempts, edits = 0, 0
				case "accepted":
					state, reason = "edited", ""
				case "unlink":
					state, reason = "none", ""
				case "429", "blocked 429":
					attempts = 0
					if l.count(t, `SELECT count(*) FROM telegram_chat_holds WHERE connection_id=$1 AND chat_id='85296374' AND held_until=$2`, l.tg, t0.Add(7*time.Second)) != 1 {
						t.Error("lost the original chat hold")
					}
				}
				check := func(stage string) {
					t.Helper()
					if calls.Load() != edits || l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND state='sent'
 AND connection_id=$2 AND chat_id='85296374' AND message_id='81' AND edit_state=$3 AND coalesce(edit_error,'')=$4
 AND edit_attempts=$5 AND edit_next_attempt_at IS NULL AND lease_until IS NULL
 AND ((account_link_id=$6 AND edit_status='acknowledged' AND edit_at=$7 AND edit_actor_user_id=$8 AND edit_state<>'none')
 OR (account_link_id IS NULL AND edit_state='none' AND edit_status IS NULL AND edit_at IS NULL AND edit_actor_user_id IS NULL))`,
						m.Page, l.tg, state, reason, attempts, l.link, t0, l.user) != 1 {
						t.Errorf("%s: want %s/%s in %d attempts, calls %d, want %d", stage, state, reason, attempts, calls.Load(), edits)
					}
				}
				check("first change")
				if name == "unlink" {
					l.exec(t, `INSERT INTO account_links (org_id,public_id,user_id,messenger,connection_id,external_id,created_at)
 VALUES ($1,'AKAAAAAAAAAAA2',$2,'telegram',$3,'85296374',$4)`, l.orgID, l.user, l.tg, t0)
				} else {
					l.exec(t, `UPDATE account_links SET connection_id=$1,external_id='85296374' WHERE id=$2`, l.tg, l.link)
				}
				l.business.Advance(time.Minute)
				l.resolve(t, m.GroupPublicID)
				l.both(t)
				check("Resolve after moving back")
				l.want(t, m.Page, "sent", "")
			})
		}
	})
}

func TestIntegrationDirectEditLease(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		t.Run("late answer after recovery", func(t *testing.T) { checkDirectEditLease(t, s, false) })
		t.Run("one token at expiry", func(t *testing.T) { checkDirectEditLease(t, s, true) })
	})
}

func checkDirectEditLease(t *testing.T, s dbtest.Server, oneToken bool) {
	t.Helper()
	l := newDirectLive(t, s)
	m := l.queue(t, "Lease", false)
	l.round(t, l.a)
	l.ack(t, m.GroupPublicID)
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	l.sender.edit = func(m delivery.DirectContent) delivery.DirectOutcome {
		if calls.Add(1) == 1 {
			close(started)
			<-release
			return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: time.Hour}}
		}
		return acceptedDirect(m)
	}
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	done := make(chan error, 1)
	go func() { _, err := l.a.Round(t.Context()); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("edit never started: %v", err)
	}
	l.business.Advance(2 * time.Second)
	next := l.queue(t, "New", true)
	ctx := t.Context()
	wait, err := l.b.Round(ctx)
	l.want(t, next.Page, "waiting", "")
	if err != nil || wait <= 0 || wait > delivery.Lease || calls.Load() != 1 {
		t.Fatalf("shared lease lost or replica would spin: wait %s, calls %d, err %v", wait, calls.Load(), err)
	}
	l.real.Advance(delivery.Lease)
	now := l.business.Now()
	if oneToken {
		l.exec(t, `UPDATE connections SET limiter_limit=1, limiter_per_seconds=1 WHERE id=$1`, l.tg)
		l.exec(t, `UPDATE rate_limit_buckets SET tokens=1, refilled_at=$1 WHERE subject_kind='connection' AND subject_id=$2`, now, l.tg)
		// Another replica at the edit rank must leave the expired lease to
		// the Page. A lock held by a late settlement must skip both rows.
		q := dbgen.New(l.d.Pool)
		edits, err := q.LockDueDirectEdits(ctx, dbgen.LockDueDirectEditsParams{OrgID: l.orgID, Due: now, Now: l.real.Now(), Lim: 1})
		if err != nil || len(edits) != 1 || !edits[0].Hidden || edits[0].Blocker != "" ||
			edits[0].ConnectionID != l.tg || !edits[0].DueAt.Equal(now.Add(-2*time.Second)) {
			t.Fatalf("expected the edit boundary without a live owner at expiry: %v, %v", edits, err)
		}
		if err := pgxTx(t, l.live, func(tx groups.DBTX) error {
			if _, err := tx.Exec(ctx, `SELECT id FROM direct_messages WHERE page_id=$1 FOR NO KEY UPDATE`, m.Page); err != nil {
				return err
			}
			pages, err := q.ClaimDueDirectMessages(ctx, dbgen.ClaimDueDirectMessagesParams{
				OrgID: l.orgID, Due: now, RealNow: l.real.Now(), BatchSize: 1, Owner: "other", Until: l.real.Now().Add(delivery.Lease),
			})
			if len(pages) != 0 {
				return errors.New("claimed a Page while its expired edit lease was locked")
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	l.round(t, l.b)
	l.want(t, next.Page, "sent", "")
	checkDue := func() {
		t.Helper()
		if calls.Load() != 1 || l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND state='sent'
			AND edit_state='due' AND edit_attempts=0 AND edit_status='acknowledged' AND edit_next_attempt_at=$2
			AND lease_owner IS NULL AND lease_until IS NULL`, m.Page, now.Add(time.Second+delivery.TokenMargin)) != 1 ||
			l.count(t, `SELECT count(*) FROM telegram_chat_holds`) != 0 {
			t.Fatal("the Page must take the only token and leave the original edit due")
		}
	}
	if oneToken {
		checkDue()
	}
	unblock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if oneToken {
		checkDue()
		l.business.Advance(time.Second + delivery.TokenMargin)
		l.round(t, l.b)
	}
	if calls.Load() != 2 || l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state='edited' AND edit_attempts=1`, m.Page) != 1 || l.count(t, "SELECT count(*) FROM telegram_chat_holds") != 0 {
		t.Fatal("stale settlement changed the edit or chat hold")
	}
}

func (l *directLive) binding(t *testing.T, page int64) delivery.Binding {
	t.Helper()
	var id string
	if err := l.d.Pool.QueryRow(t.Context(), `SELECT public_id FROM direct_messages WHERE page_id=$1`, page).Scan(&id); err != nil {
		t.Fatal(err)
	}
	b, err := l.svc.DirectBinding(t.Context(), l.tg, id, "85296374", "81")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (l *directLive) presser(b delivery.Binding) groups.Caller {
	who := l.alice
	who.Transport, who.NoTakeover = audit.TransportTelegram, true
	roles := auth.Roles{"responder": {groups.PermissionAcknowledge, groups.PermissionSnooze}}
	who.Permissions = roles.Permissions("responder")
	who.CheckPress = b.CheckDirect("telegram", "85296374", l.user, roles, 0)
	return who
}

// A changed or removed duration cannot give a previously signed index a new
// meaning. Even if an earlier attempt reached the messenger, retries show the
// same durations. Earlier replicas cannot confirm a keyboard on settlement.
func TestIntegrationDirectButtonDurations(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		m := l.queue(t, "Buttons", false)
		l.exec(t, `UPDATE routes SET snooze_durations_seconds='{3600,14400}' WHERE id=$1`, l.routeID)
		var labels []string
		l.sender.send = func(content delivery.DirectContent) delivery.DirectOutcome {
			for _, b := range content.Message.Buttons {
				labels = append(labels, b.Label)
			}
			if len(labels) == 3 {
				return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: time.Second}}
			}
			return acceptedDirect(content)
		}
		l.round(t, l.a)
		l.want(t, m.Page, "waiting", "")
		l.exec(t, `UPDATE routes SET snooze_durations_seconds='{7200}' WHERE id=$1`, l.routeID)
		l.business.Advance(2 * time.Second)
		l.round(t, l.b)
		l.want(t, m.Page, "sent", "")
		if len(labels) != 6 || !slices.Equal(labels[:3], labels[3:]) {
			t.Fatalf("retry buttons %v", labels)
		}
		ctx := t.Context()
		until := l.business.Now().Add(time.Hour)
		for _, step := range []string{"changed", "removed", "older"} {
			switch step {
			case "removed":
				l.exec(t, `UPDATE routes SET snooze_durations_seconds='{}' WHERE id=$1`, l.routeID)
			case "older":
				l.exec(t, `UPDATE routes SET snooze_durations_seconds='{3600}' WHERE id=$1`, l.routeID)
				l.exec(t, `UPDATE direct_messages SET snooze_buttons_confirmed=false WHERE page_id=$1`, m.Page)
			}
			b := l.binding(t, m.Page)
			if step == "older" && len(b.SnoozeSeconds) != 0 || step != "older" && !slices.Equal(b.SnoozeSeconds, []int64{3600, 14400}) {
				t.Fatalf("%s: %v", step, b.SnoozeSeconds)
			}
			who := l.presser(b)
			if _, err := l.groups.Snooze(ctx, who, m.GroupPublicID, groups.SnoozeEnd{Until: &until}); !errors.Is(err, delivery.ErrNotBound) {
				t.Fatalf("%s: %v", step, err)
			}
		}
		if _, err := l.groups.Acknowledge(ctx, l.presser(l.binding(t, m.Page)), m.GroupPublicID); err != nil {
			t.Fatal(err)
		}
	})
}

func TestIntegrationDirectPressVersions(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, tc := range []struct {
			name, change string
			clear        bool
		}{
			{"rename", `UPDATE connections SET name='renamed',version=version+1 WHERE type='telegram'`, true},
			{"rotate", `UPDATE connections SET bot_token_ciphertext='\x02' WHERE type='telegram'`, true},
			{"token", `UPDATE connections SET version=version+1,bot_token_ciphertext='\x02' WHERE type='telegram'`, false},
			{"endpoint", `UPDATE connections SET version=version+1,telegram_bot_api_base_url='http://another' WHERE type='telegram'`, false},
			{"relink", `UPDATE account_links SET connection_id=connection_id WHERE messenger='telegram'`, false},
			{"earlier", `UPDATE direct_messages SET direct_link_version=NULL,direct_bot_version=NULL`, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				l := newDirectLive(t, s)
				m := l.queue(t, "Versions", false)
				l.round(t, l.a)
				who := l.presser(l.binding(t, m.Page))
				l.exec(t, tc.change)
				l.exec(t, `UPDATE account_links SET direct_unreachable_at=created_at,direct_unreachable_reason='bot_blocked' WHERE id=$1`, l.link)
				if _, err := l.groups.Acknowledge(t.Context(), who, m.GroupPublicID); err != nil {
					t.Fatal(err)
				}
				if cleared := l.count(t, `SELECT count(*) FROM account_links WHERE id=$1 AND direct_unreachable_at IS NULL`, l.link) == 1; cleared != tc.clear {
					t.Fatalf("cleared=%t, want %t", cleared, tc.clear)
				}
			})
		}
	})
}

// LockDirectPress may wait on an edit. A native save can replace the bot
// during that wait without taking the message or Account link lock.
func TestIntegrationDirectPressBotDuringMessageWait(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		ctx := t.Context()
		m := l.queue(t, "PressBot", false)
		l.round(t, l.a)
		who := l.presser(l.binding(t, m.Page))
		l.exec(t, `UPDATE account_links SET direct_unreachable_at=created_at,direct_unreachable_reason='bot_blocked' WHERE id=$1`, l.link)
		var pressErr error
		done := make(chan struct{})
		err := pgxTx(t, l.live, func(tx groups.DBTX) error {
			var pid int32
			if err := tx.QueryRow(ctx, `SELECT pg_backend_pid() FROM direct_messages WHERE page_id=$1 FOR NO KEY UPDATE`, m.Page).Scan(&pid); err != nil {
				return err
			}
			go func() { defer close(done); _, pressErr = l.groups.Acknowledge(ctx, who, m.GroupPublicID) }()
			if !l.blockedOrDone(t, done, pid) {
				return errors.New("the press passed the message lock")
			}
			_, err := tx.Exec(ctx, `UPDATE connections SET version=version+1,bot_token_ciphertext='\x02' WHERE id=$1`, l.tg)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		<-done
		if pressErr != nil || l.count(t, `SELECT count(*) FROM account_links WHERE id=$1 AND direct_unreachable_reason='bot_blocked'`, l.link) != 1 {
			t.Fatalf("the press must run without clearing the mark: %v", pressErr)
		}
	})
}

// Two different Alert Groups can share the same Account link.
func TestIntegrationConcurrentDirectPresses(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		first := l.queue(t, "First", false)
		l.round(t, l.a)
		l.business.Advance(time.Second)
		second := l.queue(t, "Second", false)
		l.round(t, l.b)
		a, b := l.presser(l.binding(t, first.Page)), l.presser(l.binding(t, second.Page))
		l.exec(t, `UPDATE account_links SET direct_unreachable_at=created_at,direct_unreachable_reason='bot_blocked' WHERE id=$1`, l.link)
		check := a.CheckPress
		var other error
		done := make(chan struct{})
		a.CheckPress = func(ctx context.Context, tx groups.DBTX, g *groups.Group, p auth.Permission) error {
			if err := check(ctx, tx, g, p); err != nil {
				return err
			}
			var pid int32
			if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
				return err
			}
			go func() { defer close(done); _, other = l.groups.Acknowledge(t.Context(), b, second.GroupPublicID) }()
			if !l.blockedOrDone(t, done, pid) {
				return errors.New("the second press passed the first link lock")
			}
			return nil
		}
		if _, err := l.groups.Acknowledge(t.Context(), a, first.GroupPublicID); err != nil {
			t.Fatal(err)
		}
		<-done
		if other != nil || l.count(t, `SELECT count(*) FROM account_links WHERE id=$1 AND direct_unreachable_at IS NULL`, l.link) != 1 {
			t.Fatalf("concurrent presses failed to clear the mark: %v", other)
		}
	})
}

// The messenger found a live User and binding. An Admin commits a change
// before the dispatcher can acquire the User lock. Both Commands must see it.
func TestIntegrationDirectPressRace(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, name := range []string{"viewer", "disabled", "deleted", "relinked", "connection", "message", "chat", "duration", "owned ack", "owned snooze"} {
			t.Run(name, func(t *testing.T) {
				ctx := t.Context()
				l := newDirectLive(t, s)
				m := l.queue(t, "Press", false)
				l.exec(t, `UPDATE routes SET snooze_durations_seconds='{3600}' WHERE id=$1`, l.routeID)
				l.round(t, l.a)
				who := l.presser(l.binding(t, m.Page))
				l.exec(t, `UPDATE account_links SET direct_unreachable_at=created_at,direct_unreachable_reason='bot_blocked' WHERE id=$1`, l.link)
				var other int64
				if strings.HasPrefix(name, "owned") {
					other = l.count(t, `INSERT INTO users (org_id,public_id,login,name,role,source,status,created_at,updated_at)
                        VALUES ($1,'SR0000000000B1','bob','Bob','responder','local','active',$2,$2) RETURNING id`, l.orgID, t0)
				}
				var pressErr error
				done := make(chan struct{})
				err := pgxTx(t, l.live, func(tx groups.DBTX) error {
					var pid int32
					if err := tx.QueryRow(ctx, `SELECT pg_backend_pid() FROM users WHERE id=$1 FOR UPDATE`, l.user).Scan(&pid); err != nil {
						return err
					}
					go func() {
						defer close(done)
						if name == "duration" || name == "owned snooze" || name == "disabled" {
							until := l.business.Now().Add(time.Hour)
							_, pressErr = l.groups.Snooze(ctx, who, m.GroupPublicID, groups.SnoozeEnd{Until: &until})
						} else {
							_, pressErr = l.groups.Acknowledge(ctx, who, m.GroupPublicID)
						}
					}()
					if !l.blockedOrDone(t, done, pid) {
						return errors.New("press passed the held User lock")
					}
					var err error
					switch name {
					case "viewer":
						_, err = tx.Exec(ctx, `UPDATE users SET role='viewer' WHERE id=$1`, l.user)
					case "disabled":
						_, err = tx.Exec(ctx, `UPDATE users SET status='disabled' WHERE id=$1`, l.user)
					case "deleted", "relinked":
						if _, err = tx.Exec(ctx, `DELETE FROM account_links WHERE id=$1`, l.link); err != nil {
							return err
						}
						if name == "deleted" {
							_, err = tx.Exec(ctx, `UPDATE users SET status='deleted',deleted_at=$2 WHERE id=$1`, l.user, t0)
						} else {
							_, err = tx.Exec(ctx, `INSERT INTO account_links (org_id,public_id,user_id,messenger,connection_id,external_id,created_at)
                                VALUES ($1,'AKAAAAAAAAAAA2',$2,'telegram',$3,'85296374',$4)`, l.orgID, l.user, l.tg, t0)
						}
					case "connection":
						_, err = tx.Exec(ctx, `UPDATE connections SET deleted_at=$2 WHERE id=$1`, l.tg, t0)
					case "message":
						_, err = tx.Exec(ctx, `UPDATE direct_messages SET message_id='82' WHERE page_id=$1`, m.Page)
					case "chat":
						_, err = tx.Exec(ctx, `UPDATE direct_messages SET chat_id='85296375' WHERE page_id=$1`, m.Page)
					case "duration":
						_, err = tx.Exec(ctx, `UPDATE routes SET snooze_durations_seconds='{7200}' WHERE id=$1`, l.routeID)
					case "owned ack", "owned snooze":
						bob := l.alice
						bob.Actor = audit.User(other, "SR0000000000B1")
						_, err = l.groups.Acknowledge(ctx, bob, m.GroupPublicID)
					}
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
				<-done
				var forbidden *groups.ForbiddenError
				if name != "deleted" && name != "relinked" && l.count(t, `SELECT count(*) FROM account_links WHERE id=$1 AND direct_unreachable_reason='bot_blocked'`, l.link) != 1 {
					t.Fatal("a refused press cleared the mark")
				}
				var refused *groups.RefusedError
				switch name {
				case "viewer":
					if !errors.As(pressErr, &forbidden) {
						t.Fatalf("viewer: %v", pressErr)
					}
				case "disabled":
					if !errors.Is(pressErr, delivery.ErrDirectDisabled) {
						t.Fatalf("disabled: %v", pressErr)
					}
				case "owned ack", "owned snooze":
					if !errors.As(pressErr, &refused) || refused.Code != groups.CodeOwnedByOther || refused.OwnerName != "Bob" ||
						l.count(t, `SELECT count(*) FROM alert_groups WHERE id=$1 AND status='acknowledged' AND owner_user_id=$2`, m.Group, other) != 1 {
						t.Fatalf("Owner after delayed press: %v", pressErr)
					}
					return
				default:
					if !errors.Is(pressErr, delivery.ErrNotBound) {
						t.Fatalf("stale binding: %v", pressErr)
					}
				}
				if l.count(t, `SELECT count(*) FROM alert_groups WHERE id=$1 AND status='firing'`, m.Group) != 1 {
					t.Fatal("press changed state")
				}
				if name == "deleted" || name == "relinked" {
					l.resolve(t, m.GroupPublicID)
					l.round(t, l.b)
					if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND state='sent' AND account_link_id IS NULL
                        AND message_id='81' AND chat_id='85296374' AND edit_state='none' AND edit_attempts=0`, m.Page) != 1 {
						t.Fatal("lost or edited a message of a removed link")
					}
				}
			})
		}
	})
}

// With one place in the batch, the earlier job of either kind wins. Replies
// win ties. A claim on the next round must not see a stray lease on the loser.
func TestIntegrationDirectEditRank(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, offset := range []time.Duration{-time.Second, 0, time.Second} {
			t.Run(offset.String(), func(t *testing.T) {
				l := newDirectLive(t, s)
				l.a.Batch = 1
				m := l.queue(t, "Edit", false)
				l.round(t, l.a)
				l.ack(t, m.GroupPublicID)
				l.attach(t, l.dests[0])
				l.fire(t, "Reply", "Reply")
				l.rec.Script(deliverytest.MethodPublish, publishedAs("41", ""))
				// Defer the edit while the unrelated Root message is published.
				l.exec(t, `UPDATE direct_messages SET edit_next_attempt_at=$2 WHERE page_id=$1`, m.Page, t0.Add(time.Minute))
				l.round(t, l.a)
				l.exec(t, `INSERT INTO thread_replies (org_id, delivery_id, alert_group_id, destination_id, event,
                    event_seqs, loudness, state, next_attempt_at, created_at)
                    SELECT org_id,id,alert_group_id,destination_id,'alerts_added','{1}','quiet','pending',$1,$1
                    FROM deliveries WHERE destination_id=$2`, t0.Add(time.Minute+offset), l.dests[0])
				l.business.Advance(2 * time.Minute)
				before := -1
				l.sender.edit = func(content delivery.DirectContent) delivery.DirectOutcome {
					before = l.rec.Count(deliverytest.MethodReply)
					return acceptedDirect(content)
				}
				l.round(t, l.a)
				if l.rec.Count(deliverytest.MethodReply) != 1 || before < 0 || (before == 0) != (offset > 0) {
					t.Fatalf("replies before edit: %d, all calls %s", before, methods(l.rec.Calls()))
				}
			})
		}
	})
}

// A normal Connection save may be waiting on setWebhook. A refusal must
// release the link and a press on another Page must clear it during the save.
func TestIntegrationDirectSave(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		ctx := t.Context()
		first := l.queue(t, "First", false)
		l.round(t, l.a)
		who := l.presser(l.binding(t, first.Page))
		l.business.Advance(time.Second)
		next := l.queue(t, "Next", false)
		l.sender.send = func(delivery.DirectContent) delivery.DirectOutcome {
			return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeFatal}, Reason: groups.PageBotBlocked}
		}
		const marked = `SELECT count(*) FROM account_links WHERE id=$1 AND direct_unreachable_reason='bot_blocked'`
		var workErr error
		var done chan struct{}
		err := pgxTx(t, l.live, func(tx groups.DBTX) error {
			if _, err := connectiondb.New(tx).LockConnection(ctx, connectiondb.LockConnectionParams{
				OrgID: l.orgID, PublicID: "CN0000000000TG"}); err != nil {
				return err
			}
			var pid int32
			if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
				return err
			}
			done = make(chan struct{})
			go func() {
				defer close(done)
				if _, workErr = l.b.Round(ctx); workErr != nil {
					return
				}
				var count int
				if workErr = l.d.Pool.QueryRow(ctx, marked, l.link).Scan(&count); workErr != nil {
					return
				}
				if count != 1 {
					workErr = errors.New("the refusal did not mark the link")
					return
				}
				_, workErr = l.groups.Acknowledge(ctx, who, first.GroupPublicID)
			}()
			if l.blockedOrDone(t, done, pid) {
				return errors.New("the Connection save blocked settlement or the press")
			}
			return nil
		})
		if done != nil {
			<-done
		}
		if err != nil {
			t.Fatal(err)
		}
		l.want(t, next.Page, "not_delivered", groups.PageBotBlocked)
		if workErr != nil || l.count(t, marked, l.link) != 0 {
			t.Fatalf("press during the save: %v", workErr)
		}
	})
}

// Only deletion upgrades a Connection save's lock to conflict with the
// dispatcher's key share. Check both orders against the actual deletion SQL.
func TestIntegrationDirectPressDeletion(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, first := range []string{"delete", "press"} {
			t.Run(first, func(t *testing.T) {
				l := newDirectLive(t, s)
				m := l.queue(t, "Delete", false)
				l.round(t, l.a)
				who := l.presser(l.binding(t, m.Page))
				ctx := t.Context()
				remove := func(tx groups.DBTX) error {
					q := connectiondb.New(tx)
					if _, err := q.LockConnection(ctx, connectiondb.LockConnectionParams{OrgID: l.orgID, PublicID: "CN0000000000TG"}); err != nil {
						return err
					}
					return q.MarkConnectionDeleted(ctx, connectiondb.MarkConnectionDeletedParams{OrgID: l.orgID, ID: l.tg, Now: t0})
				}
				ack := func() error {
					_, err := l.groups.Acknowledge(ctx, who, m.GroupPublicID)
					return err
				}
				var later error
				done := make(chan struct{})
				wait := func(tx groups.DBTX, run func() error) error {
					var pid int32
					if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
						return err
					}
					go func() { defer close(done); later = run() }()
					if !l.blockedOrDone(t, done, pid) {
						return errors.New("the second writer passed the first writer's lock")
					}
					return nil
				}
				want := "firing"
				if first == "delete" {
					if err := pgxTx(t, l.live, func(tx groups.DBTX) error {
						if err := remove(tx); err != nil {
							return err
						}
						return wait(tx, ack)
					}); err != nil {
						t.Fatal(err)
					}
					<-done
					if !errors.Is(later, delivery.ErrNotBound) {
						t.Fatalf("press after deletion: %v", later)
					}
				} else {
					want = "acknowledged"
					check := who.CheckPress
					who.CheckPress = func(ctx context.Context, tx groups.DBTX, g *groups.Group, p auth.Permission) error {
						if err := check(ctx, tx, g, p); err != nil {
							return err
						}
						return wait(tx, func() error { return pgxTx(t, l.live, remove) })
					}
					if err := ack(); err != nil {
						t.Fatal(err)
					}
					<-done
					if later != nil {
						t.Fatal(later)
					}
				}
				if l.count(t, `SELECT count(*) FROM alert_groups WHERE id=$1 AND status=$2`, m.Group, want) != 1 ||
					l.count(t, `SELECT count(*) FROM connections WHERE id=$1 AND deleted_at IS NOT NULL`, l.tg) != 1 {
					t.Fatalf("wrong final state after %s first", first)
				}
			})
		}
	})
}

// A short batch has one head despite two overdue edits. Both must take
// their tokens before a non-urgent configuration edit on the same Connection.
func TestIntegrationDirectEditHeads(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, concurrency := range []int{1, 4} {
			t.Run(fmt.Sprint(concurrency), func(t *testing.T) {
				l := newDirectLive(t, s)
				l.a.Batch, l.a.Concurrency = 8, concurrency
				dest := l.destination(t)
				l.attach(t, dest)
				l.fire(t, "Config", "Config")
				l.rec.Script(deliverytest.MethodPublish, publishedAs("41", ""))
				l.round(t, l.a)
				l.fire(t, "Config", "Config", "Config/b")
				// This additional Alert also queues a Thread reply. It must
				// not consume one of the two tokens reserved for this check.
				l.exec(t, `UPDATE thread_replies SET next_attempt_at=$1 WHERE destination_id=$2`, t0.Add(time.Hour), dest)
				config := l.count(t, `UPDATE deliveries SET urgent=false,configuration_only=true,next_attempt_at=$1
                    WHERE destination_id=$2 AND state='pending' AND published_at IS NOT NULL RETURNING id`, t0.Add(time.Hour), dest)
				l.attach(t)
				first, second := l.queue(t, "First", false), l.queue(t, "Second", false)
				l.round(t, l.a)
				l.business.Advance(time.Second)
				l.round(t, l.a)
				l.want(t, first.Page, "sent", "")
				l.want(t, second.Page, "sent", "")
				l.ack(t, first.GroupPublicID)
				l.ack(t, second.GroupPublicID)
				l.attach(t, dest)
				l.business.Advance(time.Minute)
				now := l.business.Now()
				l.exec(t, `UPDATE deliveries SET next_attempt_at=$1 WHERE id=$2`, now, config)
				l.exec(t, `UPDATE connections SET limiter_limit=2,limiter_per_seconds=2 WHERE id=$1`, l.tg)
				l.exec(t, `UPDATE rate_limit_buckets SET tokens=2,refilled_at=$1 WHERE subject_kind='connection' AND subject_id=$2`, now, l.tg)
				l.round(t, l.a)
				edits := l.count(t, `SELECT count(*) FROM direct_messages WHERE edit_state='edited' AND edit_attempts=1`)
				updates := l.rec.Count(deliverytest.MethodUpdate)
				waiting := l.count(t, `SELECT count(*) FROM deliveries WHERE id=$1 AND state='pending' AND next_attempt_at=$2`, config, now.Add(time.Second+delivery.TokenMargin))
				if edits != 2 || updates != 0 || waiting != 1 {
					delay := l.count(t, `SELECT (1000*extract(epoch FROM next_attempt_at-$1::timestamptz))::bigint FROM deliveries WHERE id=$2`, now, config)
					tokens := l.count(t, `SELECT tokens::bigint FROM rate_limit_buckets WHERE subject_kind='connection' AND subject_id=$1`, l.tg)
					t.Fatalf("edits %d/2, configuration updates %d/0, waiting until refill %d/1, delay %d ms, tokens %d, calls %s", edits, updates, waiting, delay, tokens, methods(l.rec.Calls()))
				}
				l.business.Advance(time.Second + delivery.TokenMargin)
				l.round(t, l.a)
				if l.rec.Count(deliverytest.MethodUpdate) != 1 {
					t.Fatal("the configuration edit did not get the next token")
				}
			})
		}
	})
}

// Rendering can wait for Route locks across a minute boundary. The line uses
// the change recorded in the transaction, while scheduling starts after the wait.
func TestIntegrationDirectEditTransitionTime(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, name := range []string{"ack", "resolve", "follow", "snooze"} {
			t.Run(name, func(t *testing.T) {
				l := newDirectLive(t, s)
				m := l.queue(t, "Transition", false)
				l.round(t, l.a)
				l.want(t, m.Page, "sent", "")
				group := m.GroupPublicID
				if name == "follow" {
					l.fire(t, "Main", "Main")
					group = l.group(t, "Main")
					who := l.alice
					who.Permissions = append(slices.Clone(who.Permissions), groups.PermissionAttach)
					if _, err := l.groups.Attach(t.Context(), who, m.GroupPublicID, group); err != nil {
						t.Fatal(err)
					}
				}
				l.business.Advance(59 * time.Second)
				changed := l.business.Now()
				l.groups.SetRerender(func(ctx context.Context, tx groups.DBTX, r groups.Rendering) error {
					if r.Group.ID == m.Group {
						l.business.Advance(2 * time.Second)
					}
					return l.svc.Enqueue(ctx, tx, r)
				})
				switch name {
				case "resolve":
					l.resolve(t, group)
				case "snooze":
					who := l.alice
					who.Permissions = append(slices.Clone(who.Permissions), groups.PermissionSnooze)
					if _, err := l.groups.Snooze(t.Context(), who, group, groups.SnoozeEnd{NoEnd: true}); err != nil {
						t.Fatal(err)
					}
				default:
					l.ack(t, group)
				}
				if l.count(t, `SELECT count(*) FROM direct_messages d JOIN alert_groups g ON g.id=d.alert_group_id
                    WHERE d.page_id=$1 AND d.edit_at=$2 AND d.edit_at=g.last_changed_at AND d.edit_next_attempt_at=$3`,
					m.Page, changed, changed.Add(2*time.Second)) != 1 {
					t.Fatal("edit time or due time changed with the rendering delay")
				}
			})
		}
	})
}

// Edits are due two seconds apart. Only the first edit of a person can
// hold a lease. Newly exposed edits still precede later work on the same
// Connection, even if the first claim had room for both kinds of work.
func TestIntegrationDirectEditReplyOrder(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, concurrency := range []int{1, 4} {
			for _, tc := range []struct {
				name    string
				batch   int32
				after   int
				limited bool
				before  []int
			}{
				{"before", 8, -1, false, []int{1, 1}},
				{"between", 8, 1, false, []int{0, 1}},
				{"after", 8, 3, false, []int{0, 0}},
				{"two tokens", 8, 3, true, []int{0, 0}},
				{"full", 1, 3, true, []int{0, 0}},
				{"three edits", 8, 3, false, []int{0, 0, 1}},
			} {
				t.Run(fmt.Sprintf("%d/%s", concurrency, tc.name), func(t *testing.T) {
					l := newDirectLive(t, s)
					l.a.Batch, l.a.Concurrency = tc.batch, concurrency
					dest := l.destination(t)
					l.attach(t, dest)
					l.fire(t, "Reply", "Reply")
					l.rec.Script(deliverytest.MethodPublish, publishedAs("41", ""))
					l.round(t, l.a)
					l.attach(t)
					var pages []delivery.DirectMessage
					for i := range tc.before {
						pages = append(pages, l.queue(t, fmt.Sprintf("Edit%d", i), false))
					}
					for _, page := range pages {
						l.round(t, l.a)
						l.want(t, page.Page, "sent", "")
						l.business.Advance(time.Second)
					}
					due := l.business.Now().Add(time.Duration(tc.after) * time.Second)
					for _, page := range pages {
						l.ack(t, page.GroupPublicID)
						l.business.Advance(2 * time.Second)
					}
					l.attach(t, dest)
					l.exec(t, `INSERT INTO thread_replies (org_id, delivery_id, alert_group_id, destination_id, event,
                        event_seqs, loudness, state, next_attempt_at, created_at)
                        SELECT org_id,id,alert_group_id,destination_id,'alerts_added','{1}','quiet','pending',$1,$1
                        FROM deliveries WHERE destination_id=$2`, due, dest)
					l.business.Advance(time.Minute)
					if tc.limited {
						l.exec(t, `UPDATE connections SET limiter_limit=2,limiter_per_seconds=2 WHERE id=$1`, l.tg)
						l.exec(t, `UPDATE rate_limit_buckets SET tokens=2,refilled_at=$1 WHERE subject_kind='connection' AND subject_id=$2`, l.business.Now(), l.tg)
					}
					var before []int
					l.sender.edit = func(m delivery.DirectContent) delivery.DirectOutcome {
						before = append(before, l.rec.Count(deliverytest.MethodReply))
						return acceptedDirect(m)
					}
					l.round(t, l.a)
					if !slices.Equal(before, tc.before) {
						t.Fatalf("reply counts before each private edit %v, want %v, calls %s", before, tc.before, methods(l.rec.Calls()))
					}
					if tc.limited {
						if l.rec.Count(deliverytest.MethodReply) != 0 || l.count(t, `SELECT count(*) FROM thread_replies WHERE destination_id=$1 AND state='pending' AND next_attempt_at=$2`, dest, l.business.Now().Add(time.Second+delivery.TokenMargin)) != 1 {
							t.Fatal("the later reply should wait for the third token")
						}
						l.business.Advance(time.Second + delivery.TokenMargin)
						l.round(t, l.a)
					}
					if l.rec.Count(deliverytest.MethodReply) != 1 || len(before) != len(tc.before) {
						t.Fatalf("expected one reply and %d edits, got %v, calls %s", len(tc.before), before, methods(l.rec.Calls()))
					}
				})
			}
		}
	})
}

func (l *directLive) bob(t *testing.T) *directLive {
	t.Helper()
	bob := &directLive{live: l.live, tg: l.tg}
	bob.user = l.count(t, `INSERT INTO users (org_id,public_id,login,name,role,source,status,created_at,updated_at)
        VALUES ($1,'SR0000000000B1','bob','Bob','responder','local','active',$2,$2) RETURNING id`, l.orgID, t0)
	bob.link = l.count(t, `INSERT INTO account_links (org_id,public_id,user_id,messenger,connection_id,external_id,created_at)
        VALUES ($1,'AKAAAAAAAAAAA2',$2,'telegram',$3,'85296375',$4) RETURNING id`, l.orgID, bob.user, l.tg, t0)
	return bob
}

// With room for one edit the live pass reports both Connections. A
// second replica can lock the second edit while the first stays locked.
func TestIntegrationDirectEditLiveLimit(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		first := l.queue(t, "First", false)
		l.round(t, l.a)
		l.want(t, first.Page, "sent", "")
		bob := l.bob(t)
		bob.tg = l.secondBot(t)
		l.exec(t, `UPDATE account_links SET connection_id=$1 WHERE id=$2`, bob.tg, bob.link)
		l.sender.sendConnection = "CN0000000000B8"
		second := bob.queue(t, "Second", false)
		l.round(t, l.a)
		l.want(t, second.Page, "sent", "")
		l.ack(t, first.GroupPublicID)
		l.business.Advance(time.Second)
		l.ack(t, second.GroupPublicID)

		ctx := t.Context()
		p := dbgen.LockDueDirectEditsParams{OrgID: l.orgID, Due: l.business.Now(), Now: l.real.Now(), Lim: 1}
		other := dbgen.New(l.d.Pool)
		if rows, err := other.LockDueDirectEdits(ctx, p); err != nil || len(rows) != 1 || rows[0].ConnectionID != l.tg || rows[0].Deferred {
			t.Fatalf("bounded edit claim: %v, %v", rows, err)
		}
		if err := pgxTx(t, l.live, func(tx groups.DBTX) error {
			live := p
			live.Live = true
			rows, err := dbgen.New(tx).LockDueDirectEdits(ctx, live)
			if err != nil {
				return err
			}
			if len(rows) != 2 || rows[0].ConnectionID != l.tg || rows[0].Deferred || rows[0].Hidden ||
				rows[1].ConnectionID != bob.tg || !rows[1].Deferred || rows[1].Hidden || rows[1].Blocker != "" {
				return fmt.Errorf("live edit claim: %v", rows)
			}
			free, err := other.LockDueDirectEdits(ctx, p)
			if err != nil {
				return err
			}
			if len(free) != 1 || free[0].ID != rows[1].ID || free[0].Deferred || free[0].Hidden {
				return fmt.Errorf("expected only the deferred edit to be free: %v", free)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}

// Two of Alice's edits precede Bob's edit. The two visible heads fill
// the batch, but Bob must wait. A reply on another Connection can finish
// even while the first edit is still in flight.
func TestIntegrationDirectEditPeople(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		l.a.Batch, l.a.Concurrency = 2, 4
		dest := l.dests[0]
		l.attach(t, dest)
		l.fire(t, "Other", "Other")
		l.rec.Script(deliverytest.MethodPublish, publishedAs("41", ""))
		l.round(t, l.a)
		l.attach(t)
		first, second := l.queue(t, "First", false), l.queue(t, "Second", false)
		third := l.bob(t).queue(t, "Third", false)
		l.round(t, l.a)
		l.business.Advance(time.Second)
		l.round(t, l.a)
		for _, page := range []delivery.DirectMessage{first, second, third} {
			l.want(t, page.Page, "sent", "")
			l.ack(t, page.GroupPublicID)
			l.business.Advance(time.Second)
		}
		l.attach(t, dest)
		l.exec(t, `INSERT INTO thread_replies (org_id,delivery_id,alert_group_id,destination_id,event,
            event_seqs,loudness,state,next_attempt_at,created_at)
            SELECT org_id,id,alert_group_id,destination_id,'alerts_added','{1}','quiet','pending',$1,$1
            FROM deliveries WHERE destination_id=$2`, l.business.Now(), dest)
		l.business.Advance(time.Minute)
		l.exec(t, `UPDATE connections SET limiter_limit=2,limiter_per_seconds=2 WHERE id=$1`, l.tg)
		l.exec(t, `UPDATE rate_limit_buckets SET tokens=2,refilled_at=$1 WHERE subject_kind='connection' AND subject_id=$2`, l.business.Now(), l.tg)
		replied := make(chan struct{})
		reply := deliverytest.OK()
		reply.Then = func() { close(replied) }
		l.rec.Script(deliverytest.MethodReply, reply)
		l.sender.edit = func(m delivery.DirectContent) delivery.DirectOutcome {
			<-replied
			return acceptedDirect(m)
		}
		l.round(t, l.a)
		if l.rec.Count(deliverytest.MethodReply) != 1 || l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id IN ($1,$2) AND edit_state='edited' AND edit_attempts=1`, first.Page, second.Page) != 2 ||
			l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state='due' AND edit_attempts=0 AND edit_next_attempt_at=$2 AND lease_owner IS NULL`, third.Page, l.business.Now().Add(time.Second+delivery.TokenMargin)) != 1 {
			t.Fatal("the third edit must wait for the next token while the independent reply is sent")
		}
	})
	for _, tc := range []struct {
		name                    string
		batch                   int32
		workers, edits, replies int
		send                    bool
	}{
		{"Alice Bob Bob", 3, 4, 3, 0, false},
		{"two heads", 2, 2, 2, 0, false},
		{"short batch", 8, 2, 3, 0, false},
		{"one place", 1, 2, 2, 0, false},
		{"reply first", 3, 2, 2, 1, false},
		{"two replies first", 2, 2, 2, 2, false},
		{"send first", 3, 2, 1, 0, true},
		{"send before full batch", 1, 2, 1, 0, true},
		{"serial", 1, 1, 3, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
				checkDirectEditLines(t, s, tc.batch, tc.workers, tc.edits, tc.replies, tc.send)
			})
		})
	}
}

// A Page of higher rank leases the same person as an older message due
// for its edit. After the send only one token remains. A second Page
// takes precedence over the competing replies and edits.
func TestIntegrationDirectEditBehindSend(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, name := range []string{
			"earlier reply", "later reply", "second replica",
			"transient before reply", "transient before configuration", "transient before earlier reply",
			"transient before earlier edit", "transient before tied edit",
		} {
			t.Run(name, func(t *testing.T) {
				l := newDirectLive(t, s)
				l.a.Batch, l.a.Concurrency = 8, 4
				dest, other := l.destination(t), l.dests[0]
				l.attach(t, dest, other)
				l.fire(t, "Reply", "Reply")
				l.rec.Script(deliverytest.MethodPublish, publishedAs("41", ""), publishedAs("42", ""))
				l.round(t, l.a)
				l.fire(t, "Reply", "Reply", "Reply/b")
				l.exec(t, `UPDATE thread_replies SET next_attempt_at=$1`, t0.Add(time.Hour))
				l.exec(t, `UPDATE deliveries SET urgent=false,configuration_only=true,next_attempt_at=$1
                    WHERE state='pending' AND published_at IS NOT NULL`, t0.Add(time.Hour))
				l.attach(t)
				original := l.queue(t, "Original", false)
				var bob delivery.DirectMessage
				if strings.HasSuffix(name, " edit") {
					bob = l.bob(t).queue(t, "Bob", false)
				}
				l.round(t, l.a)
				l.want(t, original.Page, "sent", "")
				l.business.Advance(2 * time.Second)
				if bob.Page != 0 {
					l.want(t, bob.Page, "sent", "")
					l.ack(t, bob.GroupPublicID)
					if name == "transient before earlier edit" {
						l.business.Advance(time.Second)
					}
				}
				l.ack(t, original.GroupPublicID)
				// Keep both Destinations off the Route while the Page is
				// settled. The existing replies remain due, and settling
				// the Page cannot introduce higher-ranked Publications.
				next := l.queue(t, "Next", true)
				earlier := strings.HasSuffix(name, "earlier reply")
				due := l.business.Now().Add(time.Second)
				if earlier {
					due = l.business.Now().Add(-time.Second)
				}
				if name != "transient before configuration" {
					l.exec(t, `UPDATE thread_replies SET next_attempt_at=$1 WHERE destination_id=$2`, due, dest)
				}
				var second delivery.DirectMessage
				if strings.HasPrefix(name, "transient") {
					second = l.queue(t, "Second", true)
				} else {
					l.exec(t, `UPDATE thread_replies SET next_attempt_at=$1 WHERE destination_id=$2`, l.business.Now().Add(2*time.Second), other)
				}
				l.business.Advance(time.Minute)
				now := l.business.Now()
				config := l.count(t, `UPDATE deliveries SET next_attempt_at=$1 WHERE destination_id=$2 AND state='pending' RETURNING id`, now, dest)
				l.exec(t, `UPDATE connections SET limiter_limit=2,limiter_per_seconds=2 WHERE id=$1`, l.tg)
				l.exec(t, `UPDATE rate_limit_buckets SET tokens=2,refilled_at=$1 WHERE subject_kind='connection' AND subject_id=$2`, now, l.tg)
				l.rec.Reset()
				if second.Page != 0 {
					l.checkPageAfterTransient(t, original.Page, next.Page, second.Page, config, bob.Page)
					return
				}
				release, replied := make(chan struct{}), make(chan struct{})
				unblock := sync.OnceFunc(func() { close(release) })
				defer unblock()
				l.sender.send = func(m delivery.DirectContent) delivery.DirectOutcome {
					<-release
					return acceptedDirect(m)
				}
				answer := deliverytest.OK()
				answer.Then = func() {
					close(replied)
					if name != "second replica" {
						unblock()
					}
				}
				l.rec.Script(deliverytest.MethodReply, answer)
				done := make(chan error, 1)
				go func() { _, err := l.a.Round(t.Context()); done <- err }()
				select {
				case <-replied:
				case err := <-done:
					t.Fatalf("no reply on the other Connection: %v", err)
				}
				if name == "second replica" {
					// The other replica has no local attempt to wait for. Neither
					// the later reply nor the configuration edit should wake it.
					l.b.Lease.Owner = l.a.Lease.Owner
					wait, err := l.b.Round(t.Context())
					if err != nil || wait <= 0 || wait > delivery.Lease ||
						l.count(t, `SELECT count(*) FROM rate_limit_buckets WHERE subject_kind='connection' AND subject_id=$1 AND tokens=1`, l.tg) != 1 {
						t.Errorf("second replica took a token or would spin while the send held the lease: wait %s, err %v", wait, err)
					}
					unblock()
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				l.want(t, next.Page, "sent", "")
				calls := l.rec.Calls()
				if len(calls) == 0 || calls[0].Method != deliverytest.MethodReply || calls[0].Destination.ID != other ||
					l.count(t, `SELECT count(*) FROM deliveries WHERE id=$1 AND state='pending' AND lease_owner IS NULL`, config) != 1 {
					t.Fatalf("other reply or configuration edit out of order: %s", methods(calls))
				}
				refill := now.Add(time.Second + delivery.TokenMargin)
				if earlier {
					if l.rec.Count(deliverytest.MethodReply) != 2 || l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state='due' AND edit_attempts=0 AND edit_next_attempt_at=$2`, original.Page, refill) != 1 {
						t.Fatal("an older Thread reply should take the second token")
					}
				} else if l.rec.Count(deliverytest.MethodReply) != 1 || l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state='edited' AND edit_attempts=1`, original.Page) != 1 ||
					l.count(t, `SELECT count(*) FROM thread_replies WHERE destination_id=$1 AND state='pending' AND next_attempt_at=$2`, dest, refill) != 1 {
					t.Fatal("the older edit should take the second token")
				}
				l.business.Advance(time.Second + delivery.TokenMargin)
				l.round(t, l.a)
				edits := l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state='edited' AND edit_attempts=1`, original.Page)
				pending := l.count(t, `SELECT count(*) FROM deliveries WHERE id=$1 AND state='pending' AND lease_owner IS NULL`, config)
				replies, updates := l.rec.Count(deliverytest.MethodReply), l.rec.Count(deliverytest.MethodUpdate)
				if replies != 2 || edits != 1 || updates != 0 || pending != 1 || l.rec.Count(deliverytest.MethodPublish) != 0 {
					var got []string
					for _, c := range l.rec.Calls() {
						got = append(got, fmt.Sprintf("%s(%d)", c.Method, c.Destination.ID))
					}
					t.Fatalf("third token on Destination %d: %d/2 replies, %d/1 private edits, %d/0 updates, %d/1 pending configuration edits, calls %v", dest, replies, edits, updates, pending, got)
				}
			})
		}
	})
}

// No independent reply here. Claiming one would revisit the Page rank
// and could hide a missing boundary depending on when the send settles.
func (l *directLive) checkPageAfterTransient(t *testing.T, original, first, second, config, bob int64) {
	t.Helper()
	// Another replica may already be comparing edits and replies
	// before the Page gets its lease. Neither can take its token.
	if _, rows, err := l.b.AttemptKeys(t.Context(), l.orgID); err != nil || len(rows) != 0 {
		t.Fatalf("competing claims before the Page lease: %v, %v", rows, err)
	}
	edit := l.count(t, `SELECT id FROM direct_messages WHERE page_id=$1`, original)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	ctx := delivery.WithRoundHook(t.Context(), func(event string, id int64) {
		if event == delivery.RoundWaits && id == edit {
			unblock()
		}
	})
	var sends atomic.Int32
	l.sender.send = func(m delivery.DirectContent) delivery.DirectOutcome {
		if sends.Add(1) == 1 {
			<-release
			return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
		}
		return acceptedDirect(m)
	}
	if _, err := l.a.Round(ctx); err != nil {
		t.Fatal(err)
	}
	l.want(t, first, "waiting", "")
	l.want(t, second, "sent", "")
	if bob != 0 && l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state='due' AND edit_attempts=0 AND lease_owner IS NULL`, bob) != 1 {
		t.Fatal("another person's edit took the token before the second Page")
	}
	if sends.Load() != 2 || len(l.rec.Calls()) != 0 ||
		l.count(t, `SELECT count(*) FROM direct_messages WHERE id=$1 AND edit_state='due' AND edit_attempts=0 AND lease_owner IS NULL`, edit) != 1 ||
		l.count(t, `SELECT count(*) FROM deliveries WHERE id=$1 AND state='pending' AND lease_owner IS NULL`, config) != 1 {
		t.Fatalf("second token must go to the next Page: %d sends, calls %s", sends.Load(), methods(l.rec.Calls()))
	}
}

// The first edit is for Alice and any others are for Bob. Either an
// earlier send to Bob, a Thread reply or Alice's edit holds the line.
// The only release is the reply on another Connection. A serial worker
// has just the Telegram Connection and must finish the same work.
func checkDirectEditLines(t *testing.T, s dbtest.Server, batch int32, workers, edits, replies int, send bool) {
	t.Helper()
	l := newDirectLive(t, s)
	dest, other := l.destination(t), l.dests[0]
	if workers > 1 {
		l.attach(t, other)
		l.fire(t, "Other", "Other")
		l.rec.Script(deliverytest.MethodPublish, publishedAs("40", ""))
		l.round(t, l.a)
	}
	l.attach(t, dest)
	for i := range replies {
		name := fmt.Sprintf("Reply%d", i)
		l.fire(t, name, name)
		l.rec.Script(deliverytest.MethodPublish, publishedAs(fmt.Sprint(41+i), ""))
		l.round(t, l.a)
	}
	l.attach(t)
	pages := []delivery.DirectMessage{l.queue(t, "Alice", false)}
	bob := l.bob(t)
	for i := 1; i < edits; i++ {
		pages = append(pages, bob.queue(t, fmt.Sprintf("Bob%d", i), false))
	}
	for range pages {
		l.round(t, l.a)
		l.business.Advance(time.Second)
	}
	earlier := l.business.Now().Add(-time.Second)
	for _, page := range pages {
		l.want(t, page.Page, "sent", "")
		l.ack(t, page.GroupPublicID)
		l.business.Advance(time.Second)
	}
	if send {
		bob.queue(t, "Page", true)
	}
	l.exec(t, `INSERT INTO thread_replies (org_id,delivery_id,alert_group_id,destination_id,event,
        event_seqs,loudness,state,next_attempt_at,created_at)
        SELECT org_id,id,alert_group_id,destination_id,'alerts_added','{1}','quiet','pending',
               CASE WHEN destination_id=$1 THEN $2::timestamptz ELSE $3::timestamptz END,$2
        FROM deliveries WHERE destination_id IN ($1,$4)`, dest, earlier, l.business.Now(), other)
	l.business.Advance(time.Minute)
	l.a.Batch, l.a.Concurrency = batch, workers
	started, release := make(chan struct{}), make(chan struct{})
	hold := sync.OnceFunc(func() {
		if workers > 1 {
			close(started)
			<-release
		}
	})
	independent := deliverytest.OK()
	independent.Then = func() { <-started; close(release) }
	l.rec.Script(deliverytest.MethodReply, independent)
	var mu sync.Mutex
	var order []string
	record := func(what string) {
		mu.Lock()
		order = append(order, what)
		mu.Unlock()
		hold()
	}
	l.sender.Recorder = &deliverytest.Recorder{Clock: l.business}
	for range replies {
		answer := deliverytest.OK()
		answer.Then = func() { record("reply") }
		l.sender.Script(deliverytest.MethodReply, answer)
	}
	l.sender.send = func(m delivery.DirectContent) delivery.DirectOutcome {
		record("send")
		return acceptedDirect(m)
	}
	l.sender.edit = func(m delivery.DirectContent) delivery.DirectOutcome {
		record(m.ChatID)
		return acceptedDirect(m)
	}
	l.a.Adapters[delivery.TypeTelegram] = twoPeople{&l.sender}
	l.round(t, l.a)
	var want []string
	if send {
		want = append(want, "send")
	}
	for range replies {
		want = append(want, "reply")
	}
	want = append(want, "85296374")
	for i := 1; i < edits; i++ {
		want = append(want, "85296375")
	}
	if !slices.Equal(order, want) || (workers > 1 && l.rec.Count(deliverytest.MethodReply) != 1) ||
		l.count(t, `SELECT count(*) FROM direct_messages WHERE edit_state='edited' AND edit_attempts=1 AND lease_owner IS NULL`) != int64(edits) {
		t.Fatalf("calls %v, want %v and progress on the independent Connection", order, want)
	}
}

type twoPeople struct{ *directRecorder }

func (r twoPeople) EditDirect(_ context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	if c.Class != outbound.ClassDelivery || c.Loudness != groups.Quiet || len(m.Message.Buttons) != 0 || m.ConnectionPublicID != "CN0000000000TG" ||
		m.ChatID != m.Account || m.MessageID != "81" {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	return r.edit(m)
}

// A nativePageRecorder returns the same message id in every private chat.
// Only the correct chat on the correct Connection can bind a press.
type nativePageRecorder struct {
	*deliverytest.Recorder
	messenger    string
	sends, edits atomic.Int32
}

func (r *nativePageRecorder) SendDirect(ctx context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	if m.Messenger == delivery.TypeBridge {
		if _, stop := m.RecheckBridge(ctx); stop != nil {
			return *stop
		}
	}
	if m.Messenger != r.messenger || c.Class != outbound.ClassDelivery || c.Destination.ID != 0 {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	if r.sends.Add(1) == 1 {
		return delivery.DirectOutcome{Outcome: deliverytest.RetryAfter(9*time.Second, delivery.ScopeConnection).Outcome}
	}
	return delivery.DirectOutcome{ChatID: "D" + m.Account, Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "1"}}
}

func (r *nativePageRecorder) EditDirect(ctx context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	if m.Messenger == delivery.TypeBridge {
		if _, stop := m.RecheckBridge(ctx); stop != nil {
			return *stop
		}
	}
	if m.Messenger != r.messenger || c.Class != outbound.ClassDelivery || c.Destination.ID != 0 || m.MessageID != "1" || m.ChatID != "D"+m.Account || len(m.Message.Buttons) > 0 {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	if r.edits.Add(1) == 1 {
		return delivery.DirectOutcome{Outcome: deliverytest.RetryAfter(9*time.Second, delivery.ScopeConnection).Outcome}
	}
	return acceptedDirect(m)
}

func (l *directLive) nativeConnection(t *testing.T, messenger string) {
	t.Helper()
	// Start with no Destination on this Connection.
	switch messenger {
	case delivery.TypeBridge:
		l.tg = l.count(t, `INSERT INTO connections(org_id,public_id,type,name,bridge_base_url,bridge_event_delivery,bot_token_ciphertext,bot_token_key_id,
 bot_token_updated_at,limiter_limit,limiter_per_seconds,created_at,updated_at,bridge_info) VALUES($1,'CNAAAAAAAAAAB1','bridge','br','https://bridge.example.org','poll','\x00','k1',$2,1000,1,$2,$2,
 '{"capabilities":{"direct_messages":{"pages":true,"bot_can_start":true},"buttons":{"max_per_message":102}}}') RETURNING id`, l.orgID, t0)
	case delivery.TypeSlack:
		l.tg = l.count(t, `INSERT INTO connections(org_id,public_id,type,name,slack_event_mode,bot_token_ciphertext,bot_token_key_id,
                        bot_token_updated_at,slack_app_token_ciphertext,slack_app_token_key_id,slack_app_token_updated_at,limiter_limit,
                        limiter_per_seconds,created_at,updated_at) VALUES($1,'CNAAAAAAAAAAS1','slack','sl','socket','\x00','k1',$2,'\x00','k1',$2,1000,1,$2,$2) RETURNING id`, l.orgID, t0)
	default:
		l.tg = l.count(t, `INSERT INTO connections(org_id,public_id,type,name,mattermost_server_url,bot_token_ciphertext,bot_token_key_id,
                        bot_token_updated_at,limiter_limit,limiter_per_seconds,created_at,updated_at) VALUES($1,'CNAAAAAAAAAAM1','mattermost','mm',
                        'https://mm.example.org','\x00','k1',$2,1000,1,$2,$2) RETURNING id`, l.orgID, t0)
	}
}

func (l *directLive) nativeDestination(t *testing.T, messenger string) int64 {
	t.Helper()
	conn := l.tg
	dest := l.dests[0]
	switch messenger {
	case delivery.TypeBridge:
		dest = l.count(t, `INSERT INTO destinations(org_id,public_id,type,name,connection_id,bridge_channel_id,mentions,limiter_limit,
 limiter_per_seconds,health,created_at,updated_at) VALUES($1,'DSAAAAAAAAAAB1','bridge','alerts',$2,'c-1','{}',1000,1,'healthy',$3,$3) RETURNING id`, l.orgID, conn, t0)
	case delivery.TypeSlack:
		dest = l.count(t, `INSERT INTO destinations(org_id,public_id,type,name,connection_id,slack_channel_id,mentions,limiter_limit,
                        limiter_per_seconds,health,created_at,updated_at) VALUES($1,'DSAAAAAAAAAAS1','slack','sl',$2,'C0FAKEALERTS','{}',1000,1,'healthy',$3,$3) RETURNING id`, l.orgID, conn, t0)
	default:
		l.exec(t, `UPDATE destinations SET connection_id=$1 WHERE id=$2`, conn, dest)
	}

	return dest
}

func TestIntegrationDirectNativeConnections(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, messenger := range []string{delivery.TypeMattermost, delivery.TypeSlack, delivery.TypeBridge} {
			t.Run(messenger, func(t *testing.T) {
				l := newDirectLive(t, s)
				ctx := t.Context()
				r := &nativePageRecorder{Recorder: l.rec, messenger: messenger}
				other, otherLink := l.tg, l.link
				for _, w := range []*delivery.Worker{l.a, l.b} {
					w.Adapters[messenger] = r
				}
				l.nativeConnection(t, messenger)
				limit := 101
				if messenger == delivery.TypeSlack {
					limit = 100
				}
				link := func(public, account string) int64 {
					return l.count(t, `INSERT INTO account_links(org_id,public_id,user_id,messenger,connection_id,external_id,created_at)
                       VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id`, l.orgID, public, l.user, messenger, l.tg, account, t0)
				}
				l.link = link("AKAAAAAAAAAAA2", "U1")
				first := l.queue(t, "One", true)
				l.exec(t, `UPDATE routes SET snooze_durations_seconds=ARRAY(SELECT i*60 FROM generate_series(1,101) i) WHERE id=$1`, l.routeID)
				if next, err := l.a.Round(ctx); err != nil || next != 9*time.Second {
					t.Fatalf("wake after send = %v, %v", next, err)
				}
				l.want(t, first.Page, "waiting", "")
				// Another Connection can send, but another person and a Root
				// message on this Connection both observe the first replica's hold.
				conn := l.tg
				l.tg, l.link = other, otherLink
				separate := l.queue(t, "Separate", false)
				l.tg = conn
				l.user = l.count(t, `INSERT INTO users(org_id,public_id,login,name,role,source,status,created_at,updated_at)
                    VALUES($1,'SR0000000000B1','bob','Bob','responder','local','active',$2,$2) RETURNING id`, l.orgID, t0)
				l.link = link("AKAAAAAAAAAAA3", "U2")
				second := l.queue(t, "Two", false)
				dest := l.nativeDestination(t, messenger)
				l.attach(t, dest)
				l.fire(t, "Root", "Root")
				l.attach(t)
				l.rec.Script(deliverytest.MethodPublish, publishedAs("1", ""))
				l.round(t, l.b)
				l.want(t, separate.Page, "sent", "")
				l.want(t, second.Page, "waiting", "")
				if r.sends.Load() != 1 || len(l.rec.Calls()) != 0 || l.count(t, `SELECT count(*) FROM telegram_chat_holds`) != 0 {
					t.Fatal("hold did not stay on the Connection")
				}
				l.business.Advance(10 * time.Second)
				l.round(t, l.a)
				l.business.Advance(time.Second)
				l.round(t, l.b)
				l.want(t, first.Page, "sent", "")
				l.want(t, second.Page, "sent", "")
				if l.count(t, `SELECT count(*) FROM deliveries WHERE destination_id=$1 AND published_at IS NOT NULL`, dest) != 1 ||
					l.count(t, `SELECT count(*) FROM direct_messages WHERE connection_id=$1 AND snooze_buttons_confirmed
                        AND cardinality(snooze_button_seconds)=$2`, conn, limit) != 2 {
					t.Fatal("Root message or menu choices missing")
				}
				var id string
				if err := l.d.Pool.QueryRow(ctx, `SELECT public_id FROM direct_messages WHERE page_id=$1`, first.Page).Scan(&id); err != nil {
					t.Fatal(err)
				}
				if _, err := l.svc.DirectBinding(ctx, conn, id, "DU2", "1"); !errors.Is(err, delivery.ErrNotBound) {
					t.Fatal("bound to another chat")
				}
				if _, err := l.svc.DirectBinding(ctx, conn, id, "DU1", "1"); err != nil {
					t.Fatal(err)
				}
				l.ack(t, first.GroupPublicID)
				if next, err := l.b.Round(ctx); err != nil || next != 9*time.Second {
					t.Fatalf("wake after edit = %v, %v", next, err)
				}
				l.ack(t, second.GroupPublicID)
				l.round(t, l.a)
				if r.edits.Load() != 1 {
					t.Fatal("the second edit bypassed the hold")
				}
				for range 3 {
					l.business.Advance(10 * time.Second)
					l.round(t, l.a)
				}
				if r.edits.Load() != 3 || l.count(t, `SELECT count(*) FROM direct_messages WHERE connection_id=$1 AND edit_state='edited'`, conn) != 2 ||
					l.count(t, `SELECT count(*) FROM destinations WHERE health<>'healthy'`) != 0 {
					t.Fatal("the edits did not settle independently")
				}
			})
		}
	})
}

// Replica A holds a prepared Publication and its token. Replica B receives
// the 429 from a private send after that preparation, before the call.
func TestIntegrationDirectNativePreparedHold(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, messenger := range []string{delivery.TypeMattermost, delivery.TypeSlack, delivery.TypeBridge} {
			t.Run(messenger, func(t *testing.T) {
				l := newDirectLive(t, s)
				l.nativeConnection(t, messenger)
				l.link = l.count(t, `INSERT INTO account_links(org_id,public_id,user_id,messenger,connection_id,external_id,created_at)
                    VALUES($1,'AKAAAAAAAAAAA2',$2,$3,$4,'U1',$5) RETURNING id`, l.orgID, l.user, messenger, l.tg, t0)
				r := &nativePageRecorder{Recorder: l.rec, messenger: messenger}
				l.a.Adapters[messenger], l.b.Adapters[messenger] = r, r
				dest := l.nativeDestination(t, messenger)
				l.attach(t, dest)
				l.fire(t, "Prepared", "Prepared")
				l.attach(t)
				l.rec.Script(deliverytest.MethodPublish, publishedAs("1", ""))
				started, release := make(chan struct{}), make(chan struct{})
				resume := sync.OnceFunc(func() { close(release) })
				signal := sync.OnceFunc(func() { close(started) })
				defer resume()
				ctx := delivery.WithRoundHook(t.Context(), func(event string, _ int64) {
					if event == delivery.RoundRuns {
						signal()
						<-release
					}
				})
				done := make(chan error, 1)
				go func() { _, err := l.a.Round(ctx); done <- err }()
				select {
				case <-started:
				case err := <-done:
					t.Fatalf("missing prepared delivery: %v", err)
				}
				if l.count(t, `SELECT count(*) FROM rate_limit_buckets WHERE org_id=$1 AND subject_kind='connection' AND subject_id=$2 AND tokens=999`, l.orgID, l.tg) != 1 {
					t.Fatal("replica A did not reserve a token")
				}
				page := l.queue(t, "Private", true)
				l.round(t, l.b)
				l.want(t, page.Page, "waiting", "")
				until := l.business.Now().Add(9 * time.Second)
				l.business.Advance(2 * time.Second)
				resume()
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if r.sends.Load() != 1 || len(l.rec.Calls()) != 0 || len(attemptLines(t, l.log.String())) != 0 ||
					l.count(t, `SELECT count(*) FROM deliveries WHERE destination_id=$1 AND state='pending' AND attempts=0 AND lease_owner IS NULL
                        AND publication_started_at IS NULL AND next_attempt_at=$2`, dest, until.Add(delivery.TokenMargin)) != 1 ||
					l.count(t, `SELECT count(*) FROM rate_limit_buckets WHERE subject_kind='connection' AND subject_id=$1 AND refilled_at=$2`, l.tg, until) != 1 {
					t.Fatal("prepared Publication sent, charged or extended the shared hold")
				}
				l.business.Set(until.Add(-time.Millisecond))
				l.round(t, l.b)
				if len(l.rec.Calls()) != 0 {
					t.Fatal("early Publication")
				}
				l.business.Set(until.Add(delivery.TokenMargin))
				l.round(t, l.a)
				l.business.Advance(time.Second)
				l.round(t, l.b)
				l.want(t, page.Page, "sent", "")
				if l.rec.Count(deliverytest.MethodPublish) != 1 || l.count(t, `SELECT count(*) FROM deliveries WHERE destination_id=$1 AND published_at IS NOT NULL`, dest) != 1 {
					t.Fatal("expected exactly one Publication after hold")
				}
			})
		}
	})
}

type plainPageRecorder struct {
	*deliverytest.Recorder
	calls atomic.Int32
}

func (r *plainPageRecorder) SendDirect(_ context.Context, c delivery.Call, _ delivery.DirectContent) delivery.DirectOutcome {
	r.calls.Add(1)
	if !c.Plain {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeMarkupRejected}}
	}
	return delivery.DirectOutcome{ChatID: "DPRIVATE", Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "9.1"}}
}

func (r *plainPageRecorder) EditDirect(ctx context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	if m.ChatID != "DPRIVATE" || m.MessageID != "9.1" {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	return r.SendDirect(ctx, c, m)
}

// The first Slack request offered signed buttons, but only its plain
// retry reached the chat. Neither action from that request can bind.
func TestIntegrationDirectSlackPlainRetry(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newDirectLive(t, s)
		l.nativeConnection(t, delivery.TypeSlack)
		l.link = l.count(t, `INSERT INTO account_links(org_id,public_id,user_id,messenger,connection_id,external_id,created_at)
            VALUES($1,'AKAAAAAAAAAAA2',$2,'slack',$3,'U1',$4) RETURNING id`, l.orgID, l.user, l.tg, t0)
		r := &plainPageRecorder{Recorder: l.rec}
		l.a.Adapters[delivery.TypeSlack], l.b.Adapters[delivery.TypeSlack] = r, r
		l.exec(t, `UPDATE routes SET snooze_durations_seconds='{3600}' WHERE id=$1`, l.routeID)
		page := l.queue(t, "Plain", true)
		l.round(t, l.a)
		l.want(t, page.Page, "sent", "")
		var id string
		if err := l.d.Pool.QueryRow(t.Context(), `SELECT public_id FROM direct_messages WHERE page_id=$1 AND attempts=1 AND
            NOT snooze_buttons_confirmed AND chat_id='DPRIVATE' AND message_id='9.1'`, page.Page).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := l.svc.DirectBinding(t.Context(), l.tg, id, "DPRIVATE", "9.1"); !errors.Is(err, delivery.ErrNotBound) {
			t.Fatal("accepted a button from rejected markup")
		}
		l.ack(t, page.GroupPublicID)
		l.round(t, l.b)
		if r.calls.Load() != 4 || l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND attempts=1 AND edit_attempts=1 AND edit_state='edited'`, page.Page) != 1 ||
			l.count(t, `SELECT count(*) FROM delivery_events`) != 0 {
			t.Fatal("plain edit did not settle once and independently of Destinations")
		}
	})
}

// An earlier request can still be in flight when another replica commits
// a 429, the run stops, the User loses access or the Account link is removed.
func TestIntegrationDirectMattermostInFlight(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, tc := range []struct{ step, change string }{
			{"users/U1", "hold"}, {"users/me", "hold"}, {"channels/direct", "hold"},
			{"users/U1", "demoted"}, {"users/me", "stopped"}, {"channels/direct", "unlinked"},
		} {
			step := tc.step
			t.Run(step+"/"+tc.change, func(t *testing.T) {
				l := newDirectLive(t, s)
				l.nativeConnection(t, delivery.TypeMattermost)
				l.link = l.count(t, `INSERT INTO account_links(org_id,public_id,user_id,messenger,connection_id,external_id,created_at)
                    VALUES($1,'AKAAAAAAAAAAA2',$2,'mattermost',$3,'U1',$4) RETURNING id`, l.orgID, l.user, l.tg, t0)
				page := l.queue(t, "Private", true)
				started, release := make(chan struct{}), make(chan struct{})
				var calls atomic.Int32
				resume := sync.OnceFunc(func() { close(release) })
				defer resume()
				barrier := sync.OnceFunc(func() {
					close(started)
					<-release
				})
				directMattermostServer(t, l.a, l.tg, nil, func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if r.URL.Path == "/api/v4/"+step {
						barrier()
					}
					mattermostStep(w, r)
				})
				done := make(chan error, 1)
				go func() { _, err := l.a.Round(t.Context()); done <- err }()
				select {
				case <-started:
				case err := <-done:
					t.Fatalf("never reached %s: %v", step, err)
				}
				n := calls.Load()
				if tc.change != "hold" {
					state, reason := "not_delivered", groups.PageNoAccountLink
					switch tc.change {
					case "demoted":
						l.exec(t, `UPDATE users SET role='viewer' WHERE id=$1`, l.user)
					case "stopped":
						l.ack(t, page.GroupPublicID)
						state, reason = "dropped", ""
					case "unlinked":
						l.exec(t, `DELETE FROM account_links WHERE id=$1`, l.link)
						reason = groups.PageAccountLinkDeleted
					}
					resume()
					if err := <-done; err != nil {
						t.Fatal(err)
					}
					l.want(t, page.Page, state, reason)
					if calls.Load() != n || l.count(t, `SELECT count(*) FROM direct_messages
						WHERE page_id=$1 AND attempts=0 AND last_error_class IS NULL`, page.Page) != 1 ||
						l.count(t, `SELECT count(*) FROM rate_limit_buckets WHERE subject_kind='connection'
							AND subject_id=$1 AND tokens=999`, l.tg) != 1 {
						t.Fatal("continued a stopped send or charged another token")
					}
					return
				}
				dest := l.nativeDestination(t, delivery.TypeMattermost)
				l.attach(t, dest)
				l.fire(t, "Concurrent", "Concurrent")
				concurrent := l.count(t, `SELECT id FROM alert_groups WHERE public_id=$1`, l.group(t, "Concurrent"))
				// The Page's settlement re-renders its own Alert Group. Only
				// Concurrent should have a Root message on this Destination.
				l.attach(t)
				l.rec.Script(deliverytest.MethodPublish, deliverytest.RetryAfter(9*time.Second, delivery.ScopeConnection), publishedAs("41", ""))
				l.round(t, l.b)
				until := l.business.Now().Add(9 * time.Second)
				l.business.Advance(2 * time.Second)
				resume()
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				l.want(t, page.Page, "waiting", "")
				if calls.Load() != n || l.rec.Count(deliverytest.MethodPublish) != 1 ||
					l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND attempts=0 AND next_attempt_at=$2`, page.Page, until.Add(delivery.TokenMargin)) != 1 ||
					l.count(t, `SELECT count(*) FROM rate_limit_buckets WHERE subject_kind='connection' AND subject_id=$1 AND refilled_at=$2`, l.tg, until) != 1 {
					t.Fatalf("crossed the hold after %s or charged the unsent Page", step)
				}
				// Keep both attempts of the Root message on the same recorder.
				l.a.Adapters[delivery.TypeMattermost] = struct {
					delivery.Adapter
					delivery.DirectMessenger
				}{l.rec, l.a.Adapters[delivery.TypeMattermost].(delivery.DirectMessenger)}
				l.business.Set(until.Add(delivery.TokenMargin))
				l.round(t, l.a)
				l.want(t, page.Page, "sent", "")
				first := l.rec.Count(deliverytest.MethodPublish)
				l.business.Advance(time.Second)
				l.round(t, l.b)
				publications := l.rec.Calls()
				if calls.Load() != n+4 || len(publications) != 2 || first < 1 ||
					l.count(t, `SELECT count(*) FROM deliveries WHERE destination_id=$1 AND alert_group_id=$2 AND published_at IS NOT NULL AND message_id='41'`, dest, concurrent) != 1 {
					t.Fatalf("after %s, %d new requests, %d calls at first refill and %d finally, want 4 new requests and 2 publications", step, calls.Load()-n, first, len(publications))
				}
				for i, call := range publications {
					if call.Method != deliverytest.MethodPublish || call.Links.AlertGroup != concurrent || call.Destination.ID != dest ||
						call.Answered.Kind != []delivery.OutcomeKind{delivery.OutcomeRetryAfter, delivery.OutcomeOK}[i] {
						t.Fatalf("publication %d: %s on group %d, Destination %d, outcome %s", i, call.Method, call.Links.AlertGroup, call.Destination.ID, call.Answered.Kind)
					}
				}
			})
		}
	})
}

// Replica A has taken its one token and is looking up the Connection.
// A second replica can hold the Connection or reclaim an expired lease.
// Unlinking at this point must prevent even the first messenger request.
func TestIntegrationDirectNativeLookup(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, messenger := range []string{delivery.TypeMattermost, delivery.TypeSlack} {
			for _, edit := range []bool{false, true} {
				for _, change := range []string{"hold", "reclaimed", "unlinked"} {
					t.Run(fmt.Sprintf("%s/edit=%t/%s", messenger, edit, change), func(t *testing.T) {
						l := newDirectLive(t, s)
						l.nativeConnection(t, messenger)
						account, requests := "U1", int32(4)
						if messenger == delivery.TypeSlack {
							account, requests = "U123", 1
						}
						l.link = l.count(t, `INSERT INTO account_links(org_id,public_id,user_id,messenger,connection_id,external_id,created_at)
							VALUES($1,'AKAAAAAAAAAAA2',$2,$3,$4,$5,$6) RETURNING id`, l.orgID, l.user, messenger, l.tg, account, t0)
						m := l.queue(t, "Lookup", true)
						other := nativeLookupServer(t, l.b, messenger, l.tg, nil, nil)
						if edit {
							l.round(t, l.b)
							l.want(t, m.Page, "sent", "")
							l.ack(t, m.GroupPublicID)
							requests = 1
						}
						before := other.Load()
						ready, resume := make(chan struct{}), make(chan struct{})
						release := sync.OnceFunc(func() { close(resume) })
						defer release()
						calls := nativeLookupServer(t, l.a, messenger, l.tg, nil, sync.OnceFunc(func() {
							close(ready)
							<-resume
						}))
						done := make(chan error, 1)
						go func() { _, err := l.a.Round(t.Context()); done <- err }()
						select {
						case <-ready:
						case err := <-done:
							t.Fatalf("missing Connection lookup: %v", err)
						}
						until := l.business.Now().Add(9 * time.Second)
						switch change {
						case "hold":
							l.exec(t, `UPDATE rate_limit_buckets SET tokens=1,refilled_at=$1
								WHERE subject_kind='connection' AND subject_id=$2`, until, l.tg)
							l.business.Advance(2 * time.Second)
						case "reclaimed":
							l.real.Advance(delivery.Lease)
							l.round(t, l.b)
						case "unlinked":
							l.exec(t, `DELETE FROM account_links WHERE id=$1`, l.link)
						}
						release()
						if err := <-done; err != nil {
							t.Fatal(err)
						}
						if calls.Load() != 0 || strings.Contains(l.log.String(), "direct_message_attempt_failed") {
							t.Fatal("stale replica called the messenger or recorded a refusal")
						}
						if change == "hold" {
							if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND lease_owner IS NULL
								AND CASE WHEN $2::bool THEN edit_state='due' AND edit_next_attempt_at=$3 AND edit_attempts=0
									ELSE state='waiting' AND next_attempt_at=$3 AND attempts=0 END`, m.Page, edit, until.Add(delivery.TokenMargin)) != 1 ||
								l.count(t, `SELECT count(*) FROM rate_limit_buckets WHERE subject_kind='connection'
									AND subject_id=$1 AND refilled_at=$2 AND tokens=1`, l.tg, until) != 1 {
								t.Fatal("changed the shared hold or charged an attempt")
							}
							l.business.Set(until.Add(delivery.TokenMargin))
							l.round(t, l.b)
						}
						if change == "unlinked" {
							if edit {
								l.want(t, m.Page, "sent", "")
								if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state='none' AND edit_attempts=0`, m.Page) != 1 {
									t.Fatal("did not retire the unlinked edit")
								}
							} else {
								l.want(t, m.Page, "not_delivered", groups.PageAccountLinkDeleted)
							}
							return
						}
						l.want(t, m.Page, "sent", "")
						if other.Load()-before != requests || l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1
							AND attempts=1 AND (NOT $2::bool OR (edit_state='edited' AND edit_attempts=1))`, m.Page, edit) != 1 {
							t.Fatal("expected exactly one successful send or edit on the other replica")
						}
					})
				}
			}
		}
	})
}

// The first response is lost. A changed Route and a bridge dropping its
// buttons must not change the meaning of the signed original keyboard.
type bridgeReplay struct {
	*deliverytest.Recorder
	key                string
	calls              int
	onFirst            func()
	refuseOther, fresh bool
}

func (r *bridgeReplay) SendDirect(ctx context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	r.calls++
	if _, stop := m.RecheckBridge(ctx); stop != nil {
		return *stop
	}
	if m.ConnectionID == 0 || c.Destination.ID != 0 || !strings.HasPrefix(c.Key, "direct/DM") {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	if r.calls == 1 {
		if len(m.Message.Buttons) != 2 || m.Message.Buttons[1].Argument != 1 {
			return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
		}
		r.key = c.Key
		if r.onFirst != nil {
			r.onFirst()
		}
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient, Unanswered: true}}
	}
	if r.refuseOther && c.Key != r.key {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeFatal}, Reason: groups.PageBotBlocked}
	}
	if c.Key != r.key || len(m.Message.Buttons) > 0 || len(m.Message.Lines) != 6 {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, Replayed: !r.fresh, MessageID: "1"}, ChatID: "private"}
}
func (*bridgeReplay) EditDirect(context.Context, delivery.Call, delivery.DirectContent) delivery.DirectOutcome {
	return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
}

func TestIntegrationBridgeDirectRetry(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, change := range []string{"relink", "earlier writer", "lease recovery", "fresh",
			"unchanged mark", "later refusal", "fresh after refusal"} {
			t.Run(change, func(t *testing.T) { bridgeReplayAfterRelink(t, s, change) })
		}
		for _, change := range []string{"support lost", "bot replaced", "buttons lost"} {
			l := newDirectLive(t, s)
			l.nativeConnection(t, delivery.TypeBridge)
			l.link = l.count(t, `INSERT INTO account_links(org_id,public_id,user_id,messenger,connection_id,external_id,created_at,bridge_inbound_bot_version)
 VALUES($1,'AKAAAAAAAAAAA2',$2,'bridge',$3,'U1',$4,1) RETURNING id`, l.orgID, l.user, l.tg, t0)
			r := &bridgeReplay{Recorder: l.rec}
			l.a.Adapters[delivery.TypeBridge], l.b.Adapters[delivery.TypeBridge] = r, r
			l.exec(t, `UPDATE connections SET bridge_info='{"capabilities":{"direct_messages":{"pages":true,"bot_can_start":false},"buttons":{"max_per_message":2}}}' WHERE id=$1`, l.tg)
			first := l.queue(t, "Replay", true)
			l.exec(t, `UPDATE routes SET snooze_durations_seconds='{14400,3600,7200}' WHERE id=$1`, l.routeID)
			l.round(t, l.a)
			l.want(t, first.Page, "waiting", "")
			l.exec(t, `UPDATE routes SET snooze_durations_seconds='{3600,14400,7200}' WHERE id=$1`, l.routeID)
			l.exec(t, `UPDATE connections SET bridge_info='{"capabilities":{"direct_messages":{"pages":true,"bot_can_start":false}}}' WHERE id=$1`, l.tg)
			switch change {
			case "support lost":
				l.exec(t, `UPDATE connections SET bridge_info='{"capabilities":{"direct_messages":{"bot_can_start":true}}}' WHERE id=$1`, l.tg)
			case "bot replaced":
				l.exec(t, `UPDATE connections SET version=version+1,bot_token_ciphertext='\x01',
					bridge_info='{"capabilities":{"direct_messages":{"pages":true,"bot_can_start":true}}}' WHERE id=$1`, l.tg)
			}
			l.business.Advance(time.Minute)
			l.round(t, l.b)
			if change != "buttons lost" {
				l.want(t, first.Page, "not_delivered", groups.PageNoAccountLink)
				if r.calls != 1 {
					t.Fatalf("retried after %s", change)
				}
				continue
			}
			l.want(t, first.Page, "sent", "")
			b, err := l.svc.DirectBinding(t.Context(), l.tg, strings.TrimPrefix(r.key, "direct/"), "private", "1")
			if err != nil || !slices.Equal(b.SnoozeSeconds, []int64{0, 3600, 0}) {
				t.Fatalf("original buttons: %+v, %v", b, err)
			}
		}
	})
}

// The first POST reached the Bridge but its answer was lost. A later refusal
// survives a replay even at the same business time. A press on the replay is
// fresh evidence only for the original link and bot.
func bridgeReplayAfterRelink(t *testing.T, s dbtest.Server, change string) {
	t.Helper()
	l := newDirectLive(t, s)
	l.nativeConnection(t, delivery.TypeBridge)
	l.link = l.count(t, `INSERT INTO account_links(org_id,public_id,user_id,messenger,connection_id,external_id,created_at)
		VALUES($1,'AKAAAAAAAAAAA2',$2,'bridge',$3,'U1',$4) RETURNING id`, l.orgID, l.user, l.tg, t0)
	l.exec(t, `UPDATE connections SET bridge_info='{"capabilities":{"direct_messages":{"pages":true,
		"bot_can_start":true},"buttons":{"max_per_message":2}}}' WHERE id=$1`, l.tg)
	l.exec(t, `UPDATE routes SET snooze_durations_seconds='{14400,3600,7200}' WHERE id=$1`, l.routeID)
	relink := change == "relink" || change == "lease recovery" || change == "fresh"
	r := &bridgeReplay{Recorder: l.rec, refuseOther: true, fresh: change == "fresh" || change == "fresh after refusal"}
	if change == "lease recovery" {
		r.onFirst = func() { l.real.Advance(delivery.Lease) }
	}
	mark := func() {
		t.Helper()
		if err := accountlinks.MarkUnreachable(t.Context(), l.d.Pool, l.orgID, l.link, l.business.Now(), groups.PageBotBlocked); err != nil {
			t.Fatal(err)
		}
	}
	mark()
	l.a.Adapters[delivery.TypeBridge], l.b.Adapters[delivery.TypeBridge] = r, r
	first := l.queue(t, "Original", true)
	l.round(t, l.a)
	if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND direct_link_version=1
		AND bridge_bot_version=1 AND direct_refusal_version=1 AND direct_bot_version IS NULL`, first.Page) != 1 {
		t.Fatal("the first offer did not freeze its link, bot and refusal")
	}
	l.exec(t, `UPDATE connections SET bridge_info='{"capabilities":{"direct_messages":{"pages":true,"bot_can_start":true}}}'
		WHERE id=$1`, l.tg)
	if change == "earlier writer" {
		l.exec(t, `UPDATE direct_messages SET direct_link_version=NULL, direct_refusal_version=NULL WHERE page_id=$1`, first.Page)
	} else if relink {
		l.exec(t, `UPDATE account_links SET connection_id=connection_id WHERE id=$1`, l.link)
	}
	if change == "lease recovery" {
		// The abandoned lease still occupies the queue for this person.
		mark()
	} else {
		l.want(t, first.Page, "waiting", "")
		if change != "unchanged mark" {
			next := l.queue(t, "Later", true)
			l.round(t, l.b)
			l.want(t, next.Page, "not_delivered", groups.PageBotBlocked)
		}
	}
	const marked = `SELECT count(*) FROM account_links WHERE id=$1 AND direct_unreachable_reason='bot_blocked' AND direct_unreachable_at=$2`
	refusal := int64(2)
	if change == "unchanged mark" {
		refusal = 1
	}
	if l.count(t, marked, l.link, t0) != 1 || l.count(t, `SELECT direct_refusal_version FROM account_links WHERE id=$1`, l.link) != refusal {
		t.Fatal("missing refusal at the original business time")
	}
	l.business.Advance(time.Minute)
	l.round(t, l.b)
	l.want(t, first.Page, "sent", "")
	want := int64(1)
	if r.fresh && relink {
		want = 2
	}
	if change == "earlier writer" {
		want = 0
	}
	wantCleared := r.fresh || change == "unchanged mark"
	if l.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND coalesce(direct_link_version,0)=$2
		AND coalesce(direct_bot_version,0)=$3`, first.Page, want, min(want, 1)) != 1 ||
		(l.count(t, marked, l.link, t0) == 0) != wantCleared {
		t.Fatalf("%s: incorrect evidence or mark on settlement", change)
	}
	if wantCleared {
		return
	}
	b, err := l.svc.DirectBinding(t.Context(), l.tg, strings.TrimPrefix(r.key, "direct/"), "private", "1")
	if err != nil {
		t.Fatal(err)
	}
	who := l.presser(b)
	who.Transport = audit.TransportBridge
	who.CheckPress = b.CheckDirect(accountlinks.SpaceBridge(l.tg), "U1", l.user, auth.Roles{"responder": {groups.PermissionAcknowledge}}, 0)
	if _, err := l.groups.Acknowledge(t.Context(), who, first.GroupPublicID); err != nil ||
		(l.count(t, marked, l.link, t0) == 0) != (change == "later refusal") {
		t.Fatalf("wrong mark after a press on the replay: %v", err)
	}
}

// Both replicas go through the real Bridge adapter and client. The barrier
// can pause exactly one refresh or the recorder after a rate limit.
type bridgeWait struct {
	*directLive
	conn                         bridge.Conn
	cache                        *bridge.InfoCache
	withdrawn                    atomic.Bool
	pageGone                     atomic.Bool
	connect, info, write, record atomic.Bool
	limited                      atomic.Int32
	started, release             chan struct{}
	writes                       atomic.Int32
}

func newBridgeWait(t *testing.T, s dbtest.Server) *bridgeWait {
	t.Helper()
	l := newDirectLive(t, s)
	l.nativeConnection(t, delivery.TypeBridge)
	l.link = l.count(t, `INSERT INTO account_links(org_id,public_id,user_id,messenger,connection_id,external_id,created_at,bridge_inbound_bot_version)
		VALUES($1,'AKAAAAAAAAAAA2',$2,'bridge',$3,'U1',$4,1) RETURNING id`, l.orgID, l.user, l.tg, t0)
	b := &bridgeWait{directLive: l, started: make(chan struct{}), release: make(chan struct{})}
	server := httptest.NewServer(b)
	t.Cleanup(server.Close)
	policy, err := outbound.ParsePolicy("standard", []string{"127.0.0.0/8"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner := outbound.Owner{Connection: l.tg, PublicID: "CNAAAAAAAAAAB1"}
	client, err := bridge.NewClient(bridge.Network{Policy: outbound.StaticPolicy(policy), Log: l.logger, Real: l.real, Recorder: b},
		bridge.Settings{BaseURL: server.URL, Token: "test-bridge", Business: l.business, Owner: owner})
	if err != nil {
		t.Fatal(err)
	}
	b.conn = bridge.Conn{ID: l.tg, PublicID: owner.PublicID, Version: l.count(t, `SELECT version FROM connections WHERE id=$1`, l.tg), Client: client}
	adapter := &bridge.Adapter{Targets: b, Log: l.logger}
	l.a.Adapters[delivery.TypeBridge], l.b.Adapters[delivery.TypeBridge] = adapter, adapter
	return b
}

func (b *bridgeWait) BridgeConnection(context.Context, int64) (bridge.Conn, error) {
	if b.connect.Swap(false) {
		close(b.started)
		<-b.release
	}
	return b.conn, nil
}

func (b *bridgeWait) BridgeTarget(context.Context, int64) (bridge.Target, error) {
	return bridge.Target{Conn: b.conn, ChannelID: "c-1"}, nil
}

func (b *bridgeWait) BridgeInfo(ctx context.Context, c bridge.Conn, class outbound.Class) (bridge.Info, bridge.Result) {
	if b.cache != nil {
		return b.cache.Info(ctx, c, class)
	}
	return c.Client.GetInfo(ctx, class)
}

func (b *bridgeWait) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/v1/info" {
		pages := !b.withdrawn.Load()
		if b.info.Swap(false) {
			close(b.started)
			<-b.release
		}
		_, _ = fmt.Fprintf(w, `{"protocol_version":"1","bridge":{"name":"Probe","version":"1"},"messenger":{"name":"chat"},
			"capabilities":{"direct_messages":{"pages":%t,"bot_can_start":true},
			"buttons":{"max_per_message":102,"max_per_row":4,"data_max_bytes":64,"styles":["primary"]}},
			"limits":{"max_body_length":4000,"edit_max_age_seconds":null},"event_delivery":["poll"],"user_lookup":"none"}`, pages)
		return
	}
	b.writes.Add(1)
	if b.write.Swap(false) {
		close(b.started)
		<-b.release
	}
	status := b.limited.Swap(0)
	switch {
	case r.Method == http.MethodPut && r.URL.Path == "/v1/direct-messages/a" && b.pageGone.Load():
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"class":"gone"}`))
	case status != 0:
		w.Header().Set("Retry-After", "9")
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(int(status))
		_, _ = w.Write([]byte(`{"class":"rate_limited","scope":"channel"}`))
	case r.Method == http.MethodPut:
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"message_id":"a","chat_id":"dm","replayed":false}`))
	}
}

func (b *bridgeWait) Record(_ context.Context, r outbound.Record) {
	if (r.Status == http.StatusTooManyRequests || r.Status == http.StatusInternalServerError) && b.record.Swap(false) {
		close(b.started)
		<-b.release
	}
}

func (b *bridgeWait) during(t *testing.T, pause *atomic.Bool, change func()) {
	t.Helper()
	pause.Store(true)
	resume := sync.OnceFunc(func() { close(b.release) })
	defer resume()
	done := make(chan error, 1)
	go func() { _, err := b.a.Round(t.Context()); done <- err }()
	select {
	case <-b.started:
		change()
		resume()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	case err := <-done:
		t.Fatalf("worker finished before the barrier: %v", err)
	}
}

// A replacement can also send Pages and can reuse the same external ids.
// Keep the original bot even when it changes before the POST returns.
func TestIntegrationBridgeDirectOriginalBot(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, change := range []string{"during send", "after send", "between edits", "rename"} {
			t.Run(change, func(t *testing.T) {
				b := newBridgeWait(t, s)
				m := b.queue(t, "Private", true)
				replace := func() {
					b.exec(t, `UPDATE connections SET version=version+1,bridge_base_url='https://other.example.org' WHERE id=$1`, b.tg)
				}
				if change == "during send" {
					b.during(t, &b.write, replace)
				} else {
					b.round(t, b.a)
				}
				b.want(t, m.Page, "sent", "")
				if b.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND bridge_bot_version=1`, m.Page) != 1 {
					t.Fatal("settlement lost the bot of the original POST")
				}
				b.ack(t, m.GroupPublicID)
				switch change {
				case "between edits":
					b.limited.Store(http.StatusTooManyRequests)
					b.round(t, b.a)
					if b.writes.Load() != 2 {
						t.Fatal("first edit missing")
					}
					b.business.Advance(time.Minute)
					replace()
					b.exec(t, `UPDATE connections SET version=version+1,bridge_base_url='https://bridge.example.org' WHERE id=$1`, b.tg)
				case "after send":
					b.exec(t, `UPDATE connections SET version=version+1,bot_token_ciphertext='\x01' WHERE id=$1`, b.tg)
				case "rename":
					b.exec(t, `UPDATE connections SET version=version+1,name='renamed' WHERE id=$1`, b.tg)
				}
				before := b.writes.Load()
				b.conn.Version = b.count(t, `SELECT version FROM connections WHERE id=$1`, b.tg)
				b.round(t, b.b)
				if change == "rename" {
					if b.writes.Load() != before+1 || b.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state='edited'`, m.Page) != 1 {
						t.Fatal("an unrelated Connection change prevented the edit")
					}
					return
				}
				if b.writes.Load() != before || b.count(t, `SELECT count(*) FROM direct_messages
					WHERE page_id=$1 AND edit_state='failed' AND edit_error='no_account_link'`, m.Page) != 1 {
					t.Fatal("the worker must refuse the edit before sending to a different bot")
				}
			})
		}
	})
}

// The stand-in reuses the same chat and message ids. A signed press for
// the second Page must not resolve to the first, even before settlement.
func TestIntegrationBridgeDirectEarlyPress(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		b := newBridgeWait(t, s)
		first := b.queue(t, "Earlier", true)
		b.round(t, b.a)
		b.want(t, first.Page, "sent", "")
		b.business.Advance(2 * time.Second)
		second := b.queue(t, "Later", true)
		var id string
		if err := b.d.Pool.QueryRow(ctx, `SELECT public_id FROM direct_messages WHERE page_id=$1`, second.Page).Scan(&id); err != nil {
			t.Fatal(err)
		}
		check := func(conn int64, chat, signedID string, want error) {
			t.Helper()
			got, err := b.svc.BridgeDirectBinding(ctx, conn, chat, "a", signedID)
			if !errors.Is(err, want) || got.Direct != nil {
				t.Fatalf("unexpected binding, error %v, want %v", err, want)
			}
		}
		check(b.tg, "other", id, delivery.ErrNotBound)
		b.during(t, &b.write, func() {
			check(b.tg, "dm", id, delivery.ErrDirectPending)
			check(b.tg, "other", "", delivery.ErrNotBound)
			check(b.tg+1, "dm", id, delivery.ErrNotBound)
		})
		b.want(t, second.Page, "sent", "")
		check(b.tg, "other", id, delivery.ErrNotBound)
		got, err := b.svc.BridgeDirectBinding(ctx, b.tg, "dm", "a", id)
		if err != nil || got.Direct == nil || got.Direct.PublicID != id || got.AlertGroup != second.Group {
			t.Fatalf("redelivery bound the wrong Page: %v", err)
		}
	})
}

func TestIntegrationBridgeDirectBindingBot(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		b := newBridgeWait(t, s)
		m := b.queue(t, "Press", true)
		b.round(t, b.a)
		b.want(t, m.Page, "sent", "")
		b.exec(t, `UPDATE connections SET version=version+1,name='renamed' WHERE id=$1`, b.tg)
		binding, err := b.svc.BridgeDirectBinding(ctx, b.tg, "dm", "a", "")
		if err != nil {
			t.Fatal(err)
		}
		who := b.presser(binding)
		who.Transport = audit.TransportBridge
		roles := auth.Roles{"responder": {groups.PermissionAcknowledge}}
		who.CheckPress = binding.CheckDirect(accountlinks.SpaceBridge(b.tg), "U1", b.user, roles, 0)
		b.exec(t, `UPDATE connections SET version=version+1,bot_token_ciphertext='\x01' WHERE id=$1`, b.tg)
		b.exec(t, `UPDATE connections SET version=version+1,bot_token_ciphertext='\x00' WHERE id=$1`, b.tg)
		if _, err := b.svc.BridgeDirectBinding(ctx, b.tg, "dm", "a", binding.Direct.PublicID); !errors.Is(err, delivery.ErrNotBound) {
			t.Fatalf("bound to an earlier bot: %v", err)
		}
		if _, err := b.groups.Acknowledge(ctx, who, m.GroupPublicID); !errors.Is(err, delivery.ErrNotBound) {
			t.Fatalf("dispatch accepted the earlier binding: %v", err)
		}
	})
}

func TestIntegrationBridgeDirectOverlappingInfo(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		b := newBridgeWait(t, s)
		ctx := t.Context()
		store := connections.New(connections.Config{OrgID: b.orgID, Store: connections.NewStore(b.d.Pool),
			Clocks: clock.Clocks{Real: b.real, Business: b.business}, Log: b.logger})
		b.cache = bridge.NewInfoCache(store, b.business, 0, b.logger)
		peer := bridge.NewInfoCache(store, b.business, 0, b.logger)
		check := func() {
			t.Helper()
			if _, r, err := peer.Refresh(ctx, b.conn, outbound.ClassInteractive); !r.OK() || err != nil {
				t.Fatalf("peer check: %+v, %v", r, err)
			}
		}
		check()
		b.business.Advance(bridge.DefaultInfoMaxAge)
		m := b.queue(t, "Private", true)
		b.during(t, &b.info, func() {
			b.withdrawn.Store(true)
			check()
		})
		b.want(t, m.Page, "not_delivered", groups.PageNoAccountLink)
		if b.writes.Load() != 0 || b.count(t, `SELECT count(*) FROM connections WHERE id=$1
			AND bridge_info->'capabilities'->'direct_messages'->>'pages'='false'`, b.tg) != 1 {
			t.Fatal("delayed getInfo overrode a peer's withdrawal of Page support")
		}
	})
}

// A rename can first be seen when loading the client, storing a refresh
// or checking the Connection again under the Alert Group lock.
func TestIntegrationBridgeDirectRename(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, edit := range []bool{false, true} {
			for _, when := range []string{"client", "cache", "recheck"} {
				t.Run(fmt.Sprintf("%s/edit=%t", when, edit), func(t *testing.T) {
					b := newBridgeWait(t, s)
					m := b.queue(t, "Private", true)
					const attempts = delivery.TransientBudgetAttempts - 1
					if edit {
						b.round(t, b.a)
						b.ack(t, m.GroupPublicID)
						b.exec(t, `UPDATE direct_messages SET edit_attempts=$2,edit_first_failed_at=$3 WHERE page_id=$1`, m.Page, attempts, t0)
					} else {
						b.exec(t, `UPDATE direct_messages SET attempts=$2,first_failed_at=$3,last_error_class='transient',
							bridge_bot_version=1,snooze_button_seconds='{3600}' WHERE page_id=$1`, m.Page, attempts, t0)
					}
					pause := &b.info
					switch when {
					case "client":
						pause = &b.connect
					case "cache":
						store := connections.New(connections.Config{OrgID: b.orgID, Store: connections.NewStore(b.d.Pool),
							Clocks: clock.Clocks{Real: b.real, Business: b.business}, Log: b.logger})
						b.cache = bridge.NewInfoCache(store, b.business, 0, b.logger)
						if _, r, err := b.cache.Refresh(t.Context(), b.conn, outbound.ClassInteractive); err != nil || !r.OK() {
							t.Fatalf("prepare refresh: %+v, %v", r, err)
						}
						b.business.Advance(bridge.DefaultInfoMaxAge)
					}
					before := b.writes.Load()
					b.during(t, pause, func() {
						b.exec(t, `UPDATE connections SET version=version+1,name='renamed' WHERE id=$1`, b.tg)
						if when == "client" {
							b.conn.Version++
						}
					})
					if b.writes.Load() != before {
						t.Fatal("sent through an obsolete client")
					}
					if edit {
						if b.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state='due'
							AND edit_attempts=$2 AND edit_first_failed_at=$3 AND lease_owner IS NULL`, m.Page, attempts, t0) != 1 {
							t.Fatal("the rename spent the last edit attempt or changed its retry history")
						}
					} else {
						b.want(t, m.Page, "waiting", "")
						if b.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND attempts=$2 AND first_failed_at=$3
							AND last_error_class='transient' AND bridge_bot_version=1 AND snooze_button_seconds='{3600}'`, m.Page, attempts, t0) != 1 {
							t.Fatal("the rename changed the original offer or retry history")
						}
					}
					b.conn.Version = b.count(t, `SELECT version FROM connections WHERE id=$1`, b.tg)
					b.business.Advance(delivery.FailureBackoff)
					b.round(t, b.b)
					b.want(t, m.Page, "sent", "")
					if b.writes.Load() != before+1 || edit && b.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND edit_state='edited'`, m.Page) != 1 {
						t.Fatal("a fresh attempt failed after a rename")
					}
				})
			}
		}
	})
}

func TestIntegrationBridgeDirectAfterInfo(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, edit := range []bool{false, true} {
			for _, tc := range []struct{ name, sql string }{
				{"bot", `UPDATE connections SET version=version+1,bridge_base_url='https://new.example.org' WHERE type='bridge'`},
				{"deleted", `UPDATE connections SET deleted_at=created_at WHERE type='bridge'`},
				{"unlink", `DELETE FROM account_links WHERE messenger='bridge'`},
				{"relink", `UPDATE account_links SET external_id='other',connection_id=connection_id WHERE messenger='bridge'`},
				{"proof", `UPDATE account_links SET bridge_inbound_bot_version=NULL WHERE messenger='bridge'`},
				{"role", `UPDATE users SET role='viewer' WHERE login='alice'`},
				{"disabled", `UPDATE organizations SET direct_messages=false`},
				{"expired", `UPDATE direct_messages SET lease_until=created_at - interval '1 year'`},
				{"stopped", ""},
			} {
				if edit && tc.name == "stopped" {
					continue
				}
				t.Run(fmt.Sprintf("%s/edit=%t", tc.name, edit), func(t *testing.T) {
					b := newBridgeWait(t, s)
					m := b.queue(t, "Private", true)
					if edit {
						b.round(t, b.a)
						b.want(t, m.Page, "sent", "")
						b.ack(t, m.GroupPublicID)
					}
					before := b.writes.Load()
					b.during(t, &b.info, func() {
						if tc.name == "stopped" {
							b.ack(t, m.GroupPublicID)
						} else {
							b.exec(t, tc.sql)
						}
					})
					if edit && (tc.name == "role" || tc.name == "disabled") {
						b.want(t, m.Page, "sent", "")
						if b.writes.Load() != before+1 || b.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1
							AND edit_state='edited' AND edit_attempts=1 AND edit_status='acknowledged'`, m.Page) != 1 {
							t.Fatal("a change to who may receive a new Page prevented the one edit")
						}
						return
					}
					if b.writes.Load() != before {
						t.Fatal("sent through a stale lease, Connection or Account link")
					}
				})
			}
		}
	})
}

func (b *bridgeWait) root(t *testing.T) int64 {
	t.Helper()
	dest := b.nativeDestination(t, delivery.TypeBridge)
	b.attach(t, dest)
	b.fire(t, "Root", "Root")
	b.attach(t)
	return dest
}

func (b *bridgeWait) held(t *testing.T, until time.Time) {
	t.Helper()
	if b.count(t, `SELECT count(*) FROM rate_limit_buckets WHERE subject_kind='connection' AND subject_id=$1 AND refilled_at=$2`, b.tg, until) != 1 || b.writes.Load() != 1 {
		t.Fatalf("missing or shifted hold for %v, writes %d", until, b.writes.Load())
	}
}

// The same bot returns "a" for both the Root message and the direct Page.
func TestIntegrationBridgeDirectDeletion(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		b := newBridgeWait(t, s)
		m := b.queue(t, "Private", true)
		dest := b.root(t)
		b.round(t, b.a)
		b.want(t, m.Page, "sent", "")
		b.pageGone.Store(true)
		b.ack(t, m.GroupPublicID)
		b.round(t, b.b)
		if b.count(t, `SELECT count(*) FROM deliveries WHERE destination_id=$1 AND message_id='a'
			AND state='delivered' AND NOT republished_after_delete`, dest) != 1 {
			t.Fatal("a deleted Page affected the Root message")
		}
		if err := b.svc.RootDeleted(t.Context(), b.tg, "a"); err != nil {
			t.Fatal(err)
		}
		if b.count(t, `SELECT count(*) FROM deliveries WHERE destination_id=$1 AND message_id IS NULL
			AND state='pending' AND republished_after_delete`, dest) != 1 {
			t.Fatal("the channel deletion did not schedule republication")
		}
		if b.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1 AND message_id='a' AND chat_id='dm'
			AND state='sent' AND attempts=1 AND edit_state='failed' AND edit_attempts=1`, m.Page) != 1 {
			t.Fatal("only the Page edit should have failed")
		}
	})
}

func TestIntegrationBridgeDirectHeldOffer(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		b := newBridgeWait(t, s)
		m := b.queue(t, "Held", true)
		b.exec(t, `UPDATE routes SET snooze_durations_seconds='{14400,3600,7200}' WHERE id=$1`, b.routeID)
		b.exec(t, `UPDATE connections SET bridge_info=bridge_info #- '{capabilities,buttons}' WHERE id=$1`, b.tg)
		b.during(t, &b.info, func() {
			b.exec(t, `UPDATE rate_limit_buckets SET tokens=1, refilled_at=$2
				WHERE subject_kind='connection' AND subject_id=$1`, b.tg, b.business.Now().Add(9*time.Second))
		})
		b.want(t, m.Page, "waiting", "")
		if b.writes.Load() != 0 || b.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1
			AND attempts=0 AND bridge_bot_version IS NULL AND snooze_button_seconds IS NULL`, m.Page) != 1 {
			t.Fatal("the hold consumed the first offer")
		}
		b.exec(t, `UPDATE connections SET bridge_info=jsonb_set(bridge_info, '{capabilities,buttons}', '{"max_per_message":2}') WHERE id=$1`, b.tg)
		b.business.Advance(10 * time.Second)
		b.round(t, b.b)
		b.want(t, m.Page, "sent", "")
		if b.writes.Load() != 1 || b.count(t, `SELECT count(*) FROM direct_messages WHERE page_id=$1
			AND attempts=1 AND bridge_bot_version=1 AND snooze_buttons_confirmed AND snooze_button_seconds='{0,3600,0}'`, m.Page) != 1 {
			t.Fatal("first POST after the hold lost the newly available buttons")
		}
	})
}

func TestIntegrationBridgeDirectHoldBeforeLog(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, status := range []int32{http.StatusTooManyRequests, http.StatusInternalServerError} {
			t.Run(fmt.Sprint(status), func(t *testing.T) {
				b := newBridgeWait(t, s)
				m := b.queue(t, "Private", true)
				b.limited.Store(status)
				until := b.business.Now().Add(9 * time.Second)
				b.during(t, &b.record, func() {
					b.held(t, until)
					b.user = b.count(t, `INSERT INTO users(org_id,public_id,login,name,role,source,status,created_at,updated_at)
				VALUES($1,'SR0000000000B1','bob','Bob','responder','local','active',$2,$2) RETURNING id`, b.orgID, t0)
					b.link = b.count(t, `INSERT INTO account_links(org_id,public_id,user_id,messenger,connection_id,external_id,created_at)
				VALUES($1,'AKAAAAAAAAAAA3',$2,'bridge',$3,'U2',$4) RETURNING id`, b.orgID, b.user, b.tg, t0)
					second := b.queue(t, "Second", false)
					b.root(t)
					b.round(t, b.b)
					b.want(t, second.Page, "waiting", "")
					b.business.Advance(2 * time.Second)
				})
				b.held(t, until)
				b.want(t, m.Page, "waiting", "")
			})
		}
	})
}

func TestIntegrationBridgeHoldDuringRootInfo(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		b := newBridgeWait(t, s)
		dest := b.root(t)
		until := b.business.Now().Add(9 * time.Second)
		b.during(t, &b.info, func() {
			m := b.queue(t, "Private", true)
			b.limited.Store(http.StatusTooManyRequests)
			b.round(t, b.b)
			b.want(t, m.Page, "waiting", "")
			b.business.Advance(2 * time.Second)
		})
		b.held(t, until)
		if b.count(t, `SELECT count(*) FROM deliveries WHERE destination_id=$1 AND state='pending' AND attempts=0 AND lease_owner IS NULL
			AND publication_started_at IS NULL AND next_attempt_at=$2`, dest, until.Add(delivery.TokenMargin)) != 1 {
			t.Fatal("Publication crossed the shared hold, was charged or moved the deadline")
		}
	})
}

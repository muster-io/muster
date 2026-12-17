// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package escalation_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/escalation"
	"github.com/muster-io/muster/internal/gateways"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/notificationrules"
)

// writingRules are the Notification rules of the people as a run takes them, read in the transaction of the play,
// whose isolation level and access mode each read keeps; with write set, each read first tries to change the
// Organization through that transaction, and keeps the error.
type writingRules struct {
	inner *notificationrules.Runs
	orgID int64
	write bool
	err   error
	mode  string
}

func (w *writingRules) EffectiveAt(ctx context.Context, db notificationrules.DBTX, userID int64, importance string) (
	[]notificationrules.Action, error) {
	if err := db.QueryRow(ctx, `SELECT current_setting('transaction_isolation') || ' ' ||
		current_setting('transaction_read_only')`).Scan(&w.mode); err != nil {
		return nil, err
	}
	if w.write {
		if _, w.err = db.Exec(ctx, `UPDATE organizations SET name = name || '!' WHERE id = $1`, w.orgID); w.err != nil {
			return nil, w.err
		}
	}
	return w.inner.EffectiveAt(ctx, db, userID, importance)
}

// playLines are the entries of a play as "+{minutes} {chain} {kind} {step}", then whom a Page names, the person, the
// action, the gateway, the reason and the Destinations, each when the entry has them.
func playLines(p escalation.Play) []string {
	var out []string
	for _, m := range p.Moments {
		for _, x := range m.Entries {
			s := fmt.Sprintf("+%d %s %s %d", int(m.Offset.Minutes()), x.Chain.Name, x.Kind, x.Step)
			if x.Importance != "" {
				s += " " + x.Importance
			}
			if t := x.Target; t != nil {
				s += " " + t.Kind
				if t.Schedule != nil {
					s += "(" + t.Schedule.Team.Name + " " + t.Schedule.Name + ")"
				}
				for _, u := range t.People {
					s += "@" + u.Login
				}
			}
			if x.Person != nil {
				s += " @" + x.Person.Login
			}
			if x.Action != "" {
				s += " " + x.Action
			}
			if x.Gateway != nil {
				s += " via " + x.Gateway.Name
			}
			if x.Reason != "" {
				s += " " + x.Reason
			}
			var names []string
			for _, d := range x.Destinations {
				names = append(names, d.Name)
			}
			if len(names) > 0 {
				s += " in " + strings.Join(names, ",")
			}
			out = append(out, s)
		}
	}
	return out
}

// TestIntegrationPlayBridge is C-42.FR-8 and C-32.FR-10 on PostgreSQL. The step names ivan first but petr has the
// lower id. The Bridge reply fits only petr's marker. Each later Mention fits on its own, even at the same time.
func TestIntegrationPlayBridge(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		ctx := t.Context()
		ivan := e.id(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			VALUES ($1, 'SR0000000000JV', 'ivan', 'Ivan', 'responder', 'local', 'active', $2, $2) RETURNING id`, e.orgID, t0)
		petr := e.id(t, `SELECT id FROM users WHERE org_id = $1 AND public_id = $2`, e.orgID, e.people["petr"])
		chain, err := e.svc.Create(ctx, by, escalation.Input{Name: "two", Steps: []escalation.StepInput{
			{Kind: escalation.KindPagePeople, UserIDs: &[]string{"SR0000000000JV", e.people["petr"]},
				Importance: ptr("important")}}})
		if err != nil {
			t.Fatal(err)
		}
		route := e.newRoute(t, "two", false, chain.PublicID)
		conn := e.id(t, `INSERT INTO connections (org_id, public_id, type, name, bridge_base_url, bridge_event_delivery,
			bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds,
			bridge_info, created_at, updated_at)
			VALUES ($1, 'CN0000000000B1', 'bridge', 'chat', 'http://chat', 'poll', '\x00', 'k1', $2, 1, 1,
			'{"capabilities":{"native_mentions":true},"limits":{"max_body_length":500}}', $2, $2) RETURNING id`, e.orgID, t0)
		dest := e.id(t, `INSERT INTO destinations (org_id, public_id, type, name, connection_id, bridge_channel_id,
			mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
			VALUES ($1, 'DS0000000000B1', 'bridge', 'chat', $2, 'alerts', '{}', 1, 1, 'healthy', $3, $3) RETURNING id`,
			e.orgID, conn, t0)
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO route_destinations (org_id, route_id, destination_id, added_at)
			VALUES ($1, $2, $3, $4)`, e.orgID, route.ID, dest, t0); err != nil {
			t.Fatal(err)
		}
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO account_links (org_id, public_id, user_id, messenger, connection_id,
			external_id, display_name, created_at) VALUES
			($1, 'AK0000000000B1', $2, 'bridge', $4, 'ivan', repeat('i', 200), $5),
			($1, 'AK0000000000B2', $3, 'bridge', $4, 'petr', repeat('p', 150), $5)`, e.orgID, ivan, petr, conn, t0); err != nil {
			t.Fatal(err)
		}
		rules := notificationrules.New(notificationrules.Config{OrgID: e.orgID, Store: notificationrules.NewStore(e.d.Pool),
			Business: e.clock}).Runs(notificationrules.RunsConfig{Business: e.clock, TimersChannel: groups.TimersChannel})
		player := e.svc.Player(escalation.PlayerConfig{DB: e.d.Pool, Rules: rules,
			Targets: delivery.New(delivery.Config{OrgID: e.orgID, Store: delivery.NewStore(e.d.Pool, e.d.Pool),
				Business: e.clock, BridgePageOmissions: bridge.PageOmissions})})
		p, err := player.Play(ctx, escalation.PlayInput{Level: "critical", Start: t0,
			Plays: []escalation.PlayChain{{Chain: chain.PublicID, Route: route.PublicID}}})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			"+0 two page 1 important people@ivan@petr in chat",
			"+0 two rule_action 1 important @ivan mention in chat",
			"+0 two not_reached 1 important @ivan not_delivered",
			"+0 two rule_action 1 important @petr mention in chat",
			"+5 two rule_action 1 important @ivan mention in chat",
			"+5 two rule_action 1 important @petr mention in chat",
		}
		if got := playLines(p); !slices.Equal(got, want) {
			t.Errorf("the timeline:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	})
}

// TestIntegrationPlay is C-42.FR-8, FR-9 and C-42.AC-6 on PostgreSQL, with the real reads of every part: the chain
// devops of the Route infra — Page the On-call of payments' Main normally, wait 10 minutes, Page them importantly —
// played from a Monday noon, with the Organization's important rule of a Mention, a wait of 5 minutes and a call
// through the gateway: "+0 min" and "+10 min" Page petr, the On-call, in the Route's Mattermost and Telegram
// Destinations, where he has no Account link, "+15 min" his call, skipped as he has no confirmed contact at the gateway;
// the Alert Group would be Unclaimed at "+10 min". The chain payments of the Team payments, which has no Destination,
// Pages in the Route's, and its step for critical only is skipped for a warning. Playing writes no row of a run, a
// step, a rule run, a Page, a call, a timer, a Timeline entry or the Audit log and leaves the business clock as it
// was; it reads in one REPEATABLE READ snapshot, and a write in its transaction fails with read_only_sql_transaction
// and fails the play.
func TestIntegrationPlay(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		ctx := t.Context()
		d := e.pageDestinations(t)
		for _, id := range []int64{d.mm, d.tg} {
			if _, err := e.d.Pool.Exec(ctx, `INSERT INTO route_destinations (org_id, route_id, destination_id,
				added_at) VALUES ($1, $2, $3, $4)`, e.orgID, e.route.ID, id, t0); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.d.Pool.Exec(ctx, `UPDATE organizations SET notification_rules = '{"normal": [{"kind":
			"mention"}], "important": [{"kind": "mention"}, {"kind": "wait", "wait_seconds": 300}, {"kind": "call",
			"gateway_id": "CN0000000000G1"}]}' WHERE id = $1`, e.orgID); err != nil {
			t.Fatal(err)
		}
		logger := logging.New(e.log, logging.LevelInfo)
		rules := &writingRules{orgID: e.orgID, inner: notificationrules.New(notificationrules.Config{OrgID: e.orgID,
			Store: notificationrules.NewStore(e.d.Pool), Business: e.clock}).Runs(notificationrules.RunsConfig{
			Business: e.clock, TimersChannel: groups.TimersChannel})}
		player := e.svc.Player(escalation.PlayerConfig{DB: e.d.Pool, OnCalls: e.schedules,
			Calls: gateways.NewCalls(e.orgID, e.clock, logger), Rules: rules,
			Targets: delivery.New(delivery.Config{OrgID: e.orgID, Store: delivery.NewStore(e.d.Pool, e.d.Pool),
				Business: e.clock})})
		const rows = `SELECT (SELECT count(*) FROM escalation_runs) + (SELECT count(*) FROM escalation_run_steps) +
			(SELECT count(*) FROM notification_rule_runs) + (SELECT count(*) FROM pages) +
			(SELECT count(*) FROM page_users) + (SELECT count(*) FROM gateway_calls) +
			(SELECT count(*) FROM gateway_call_items) + (SELECT count(*) FROM timers) +
			(SELECT count(*) FROM timeline_entries) + (SELECT count(*) FROM audit_log)`
		before := e.id(t, rows)
		p, err := player.Play(ctx, escalation.PlayInput{Level: "critical", Start: t0,
			Plays: []escalation.PlayChain{{Chain: e.devops.PublicID, Route: e.route.PublicID}}})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			"+0 devops page 1 normal on_call(payments Main)@petr in alerts-mm,alerts-tg",
			"+0 devops rule_action 1 normal @petr mention in alerts-mm,alerts-tg",
			"+0 devops not_reached 1 normal @petr no_account_link",
			"+10 devops page 3 important on_call(payments Main)@petr in alerts-mm,alerts-tg",
			"+10 devops rule_action 3 important @petr mention in alerts-mm,alerts-tg",
			"+10 devops not_reached 3 important @petr no_account_link",
			"+15 devops skipped 3 important @petr call via gateway no_confirmed_contact",
		}
		if got := playLines(p); !slices.Equal(got, want) {
			t.Errorf("the timeline:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		// Every read of the play sees one snapshot, in a read-only transaction.
		if rules.mode != "repeatable read on" {
			t.Errorf("the transaction of the play: %q", rules.mode)
		}
		if p.UnclaimedAt == nil || !p.UnclaimedAt.Equal(t0.Add(10*time.Minute)) {
			t.Errorf("unclaimed at %v", p.UnclaimedAt)
		}
		// The Team's chain, for a warning: in the Route's Destinations, its step for critical only skipped.
		p, err = player.Play(ctx, escalation.PlayInput{Level: "warning", Start: t0, Route: e.route.PublicID,
			Plays: []escalation.PlayChain{{Chain: e.payments.PublicID, Team: e.env.payments.PublicID}}})
		if err != nil {
			t.Fatal(err)
		}
		if got := playLines(p); len(got) != 4 || got[0] !=
			"+0 payments page 1 normal on_call(payments Main)@petr in alerts-mm,alerts-tg" ||
			got[3] != "+10 payments skipped 3 severity" {
			t.Errorf("the Team's chain: %v", got)
		}
		if after := e.id(t, rows); after != before || !e.clock.Now().Equal(t0) {
			t.Errorf("rows %d → %d, the clock %v", before, after, e.clock.Now())
		}
		// A write in the transaction of a play fails it: the transaction is read-only.
		rules.write = true
		_, err = player.Play(ctx, escalation.PlayInput{Level: "critical", Start: t0,
			Plays: []escalation.PlayChain{{Chain: e.devops.PublicID, Route: e.route.PublicID}}})
		var pgErr *pgconn.PgError
		if err == nil || !errors.As(rules.err, &pgErr) || pgErr.Code != "25006" {
			t.Errorf("a write in the play: %v, %v", err, rules.err)
		}
		if after := e.id(t, rows); after != before {
			t.Errorf("rows %d → %d after the refused write", before, after)
		}
		if name := e.id(t, `SELECT count(*) FROM organizations WHERE id = $1 AND name LIKE '%!'`, e.orgID); name != 0 {
			t.Error("the write of the play was kept")
		}
	})
}

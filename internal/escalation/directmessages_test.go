// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package escalation

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/notificationrules"
	"github.com/muster-io/muster/internal/organization"

	"github.com/muster-io/muster/internal/escalation/dbgen"
	"github.com/muster-io/muster/internal/groups"
)

func TestStoppedDirectMessagePerson(t *testing.T) {
	row := dbgen.ListRunPagesRow{Kind: groups.PageKindDirectMessage, State: groups.PageNotDelivered}
	row.UserOutcome.String, row.UserOutcome.Valid = groups.PagePending, true
	if p := personOf(row); p.Outcome != groups.PagePending || p.Reason != "" {
		t.Errorf("stopped direct message: %+v", p)
	}
	row.Kind = groups.PageKindCall
	if p := personOf(row); p.Outcome != groups.PageNotDelivered || p.Reason != "" {
		t.Errorf("stopped call: %+v", p)
	}
}

type directLinks struct {
	status, role string
	lock         bool
	reads        int
	err          error
}

func (l *directLinks) DirectTarget(_ context.Context, _ notificationrules.DBTX, user int64, link string, lock bool) (
	notificationrules.DirectTarget, error) {
	l.reads++
	if user != 21 || l.lock != lock {
		return notificationrules.DirectTarget{}, errors.New("wrong user or lock")
	}
	t := notificationrules.DirectTarget{UserStatus: l.status, UserRole: l.role, ConnectionID: 33, ConnectionPublicID: "CN000000000033", Messenger: "telegram", LinkID: 40}
	switch link {
	case "tg":
	case "mm":
		t.ConnectionID, t.ConnectionPublicID, t.Messenger, t.LinkID = 34, "CN000000000034", "mattermost", 41
	case "bridge":
		t.Messenger, t.Reason = "bridge", notificationrules.ReasonBridgeNoDirectMessages
	default:
		t.Reason = link
	}
	return t, l.err
}

type directQueue struct {
	DirectMessages
	rows []delivery.DirectMessage
}

func (d *directQueue) QueueDirect(_ context.Context, _ groups.DBTX, m delivery.DirectMessage) (func(context.Context), error) {
	d.rows = append(d.rows, m)
	return nil, nil
}

type directRules struct {
	fakeRuleRuns
	links []string
}

func (r *directRules) Start(_ context.Context, _ notificationrules.DBTX, s notificationrules.Start) (notificationrules.Started, error) {
	out := notificationrules.Started{}
	for _, link := range r.links {
		out.Actions = append(out.Actions, notificationrules.RunAction{User: s.Users[0], RuleRun: 70, Action: notificationrules.Action{Kind: notificationrules.KindDirectMessage, AccountLinkID: link}})
	}
	return out, nil
}

func TestDirectMessageActions(t *testing.T) {
	ctx := t.Context()
	links := &directLinks{lock: true}
	rules := &directRules{links: []string{"tg", "account_link_deleted", "mm", "connection_deleted", "bridge", "direct_messages_disabled"}}
	queue := &directQueue{}
	p := NewPages(PagesConfig{Rules: rules, Links: links, Directs: queue, Business: clock.NewManual(saturday0300), Hours: &fakeRunHours{hours: berlinHours}})
	g := &groups.Group{ID: 9, PublicID: "AG000000000009", Severity: organization.SeverityCritical, Status: groups.StatusFiring}
	step := StepRef{Number: 1, Seq: 4, Kind: KindPagePeople, Importance: ImportanceImportant}
	makeStep := func() (StepMade, error) { return p.MakeStep(ctx, nil, g, pageRun, step, []int64{21}) }
	made, err := makeStep()
	if err != nil || len(made.Pages) != 3 || len(made.Skips) != 3 || links.reads != 6 {
		t.Fatalf("direct messages %+v: %v", made, err)
	}
	for i, reason := range []string{"account_link_deleted", "connection_deleted", "direct_messages_disabled"} {
		if skip := made.Skips[i]; skip.Reason != reason || skip.Person == nil || skip.Person.ID != 21 {
			t.Errorf("skip %+v", skip)
		}
	}
	for i, messenger := range []string{"telegram", "mattermost", "bridge"} {
		page := made.Pages[i]
		if page.Direct == nil || page.Direct.Connection.Type != messenger || page.RuleRun != 70 || page.RunStepSeq != 4 ||
			page.Importance != "important" || !slices.Equal(page.People, []int64{21}) {
			t.Fatalf("%s: %+v", messenger, page)
		}
		if messenger == "bridge" {
			if page.Direct.Queue != nil {
				t.Fatal("a Bridge without Page support would queue a message")
			}
			continue
		}
		id := int64(i + 1)
		if _, err := page.Direct.Queue(ctx, nil, id); err != nil {
			t.Fatal(err)
		}
		want := delivery.DirectMessage{Page: id, Group: 9, GroupPublicID: g.PublicID, User: 21, Link: 39 + id, Connection: 32 + id,
			ConnectionPublicID: page.Direct.Connection.PublicID, Run: 501, RuleRun: 70, Critical: true}
		if queue.rows[i] != want {
			t.Errorf("queued %+v, want %+v", queue.rows[i], want)
		}
	}
	team, err := p.MakeStep(ctx, nil, g, pageRun, StepRef{Number: 2, Kind: KindPageTeam}, nil)
	if err != nil || len(team.Pages) != 1 || team.Pages[0].Direct != nil || links.reads != 6 {
		t.Errorf("a Team step: %+v, %v", team, err)
	}
	rules.group = 9
	rules.due = &notificationrules.Due{User: 21, RuleRun: 70, Run: 501, Step: 1, OwningTeam: 7, Importance: "important", Actions: []notificationrules.Action{{Kind: notificationrules.KindDirectMessage, AccountLinkID: "tg"}, {Kind: notificationrules.KindDirectMessage, AccountLinkID: "mm"}}}
	d := &fakeDispatcher{group: g}
	if _, err := p.FireRule(ctx, d, nil, 70, saturday0300); err != nil || len(d.progress) != 1 || len(d.progress[0].Pages) != 2 {
		t.Fatalf("rule timer %+v: %v", d.progress, err)
	}
	for _, page := range d.progress[0].Pages {
		if !page.OutsideWorkingHours || page.Direct == nil || page.RuleRun != 70 || !page.Again {
			t.Errorf("later Page %+v", page)
		}
	}
	links.err = errors.New("link read")
	if _, err := makeStep(); !errors.Is(err, links.err) {
		t.Errorf("read error: %v", err)
	}
	if _, err := p.FireRule(ctx, d, nil, 70, saturday0300); !errors.Is(err, links.err) {
		t.Errorf("timer read error: %v", err)
	}
	links.err = nil
	p.directs = nil
	if _, err := makeStep(); err == nil {
		t.Error("missing queue")
	}
	p.links = nil
	if _, err := makeStep(); err == nil {
		t.Error("missing links")
	}
}

func TestDirectMessageTimerOrder(t *testing.T) {
	links := &directLinks{lock: true}
	queue := &directQueue{}
	calls := &fakeGatewayCalls{contacts: []int64{21}}
	direct := notificationrules.Action{Kind: notificationrules.KindDirectMessage, AccountLinkID: "tg"}
	unlinked := notificationrules.Action{Kind: notificationrules.KindDirectMessage, AccountLinkID: "account_link_deleted"}
	call := notificationrules.Action{Kind: notificationrules.KindCall, GatewayID: testGatewayPublic}
	mention := notificationrules.Action{Kind: notificationrules.KindMention}
	rules := &fakeRuleRuns{group: 9, due: &notificationrules.Due{User: 21, RuleRun: 70, Run: 501, Step: 1,
		Importance: "important", Actions: []notificationrules.Action{direct, unlinked, call, mention, direct}}}
	p := NewPages(PagesConfig{Rules: rules, Calls: calls, Links: links, Directs: queue, Business: clock.NewManual(t0)})
	d := &fakeDispatcher{group: &groups.Group{ID: 9, Status: groups.StatusFiring}}
	fire := func() groups.ChainProgress {
		t.Helper()
		if _, err := p.FireRule(t.Context(), d, nil, 70, t0); err != nil {
			t.Fatal(err)
		}
		return d.progress[len(d.progress)-1]
	}
	prog := fire()
	if len(prog.Skips) != 1 || prog.Skips[0].Reason != "account_link_deleted" || len(prog.Pages) != 4 {
		t.Fatalf("mixed actions %+v", prog)
	}
	if pages := prog.Pages; pages[0].Direct == nil || pages[0].After != 0 || pages[1].Call == nil || pages[1].After != 1 ||
		pages[2].Call != nil || pages[2].Direct != nil || pages[2].After != 1 || pages[3].Direct == nil || pages[3].After != 1 {
		t.Fatalf("Page order %+v", pages)
	}
	for _, tc := range []struct{ status, role, reason string }{{"disabled", "responder", "disabled"}, {"active", "viewer", "viewer"}} {
		links.status, links.role = tc.status, tc.role
		rules.due.Actions = []notificationrules.Action{direct}
		prog = fire()
		if len(prog.Pages) != 0 || len(prog.Skips) != 1 || prog.Skips[0].Reason != tc.reason || prog.Skips[0].Person == nil ||
			prog.Skips[0].Person.ID != 21 || len(queue.rows) != 0 {
			t.Errorf("ineligible after wait: %+v", prog)
		}
	}
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"cmp"
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/metrics"
)

// fakePage is a pages row with its people and, for a call, the call it joined.
type fakePage struct {
	dbgen.InsertPageParams
	id         int64
	generation int64
	users      []*fakePageUser
	call       int64
}

// fakePageUser is a page_users row.
type fakePageUser struct {
	id      int64
	outcome string
	reason  string
}

// fakePages are the Pages of the fake database, with the state and the owning Team of their runs, "running" and none
// by default, the run steps of the rule runs of their later Mentions, and the Assignees (assignees_test.go).
type fakePages struct {
	list        []*fakePage
	runStates   map[int64]string
	owningTeams map[int64]int64
	ruleSeqs    map[int64]int32
	assignees   []*fakeAssignee
	// superseded are when a later start of the chains superseded runs, runEnded and ruleEnded when runs and rule runs
	// ended, and ruleStates the states of rule runs, running when absent.
	superseded map[int64]time.Time
	runEnded   map[int64]time.Time
	ruleEnded  map[int64]time.Time
	ruleStates map[int64]string
	// types are the types of the Destinations of the Thread replies of each Page, which delivery writes, read for a Page
	// written without its own (InsertPageParams.DestinationTypes nil), as before migration 0058.
	types map[int64][]string
	// unrecorded are the Pages without outside_working_hours, as a binary before migration 0061 writes them.
	unrecorded map[int64]bool
}

// ListTimelinePages reads the Pages by Mention of the runs and steps made at or before arg.Until, in the order they were
// made, with when they ended, their people sorted by id and the types of their Destinations: those the Page keeps,
// else those of its Thread replies.
func (f *fakeDB) ListTimelinePages(_ context.Context, arg dbgen.ListTimelinePagesParams) (
	[]dbgen.ListTimelinePagesRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListTimelinePages"); err != nil || arg.OrgID != orgID {
		return nil, err
	}
	var out []dbgen.ListTimelinePagesRow
	for _, p := range f.pages.list {
		if p.Kind != PageKindMention || !slices.Contains(arg.RunIds, p.EscalationRunID.Int64) ||
			!slices.Contains(arg.Steps, p.StepNumber) || p.Now.After(arg.Until) {
			continue
		}
		users := slices.Clone(p.users)
		slices.SortFunc(users, func(a, b *fakePageUser) int { return cmp.Compare(a.id, b.id) })
		row := dbgen.ListTimelinePagesRow{ID: p.id, RunID: p.EscalationRunID.Int64, StepNumber: p.StepNumber,
			CreatedAt: p.Now, EndedAt: p.EndedAt, TeamID: p.TeamID, Everyone: p.Everyone, UserIds: []int64{},
			UserReasons: []string{}, DestinationTypes: p.DestinationTypes}
		if row.DestinationTypes == nil {
			row.DestinationTypes = f.pages.types[p.id]
		}
		for _, u := range users {
			row.UserIds, row.UserReasons = append(row.UserIds, u.id), append(row.UserReasons, u.reason)
		}
		out = append(out, row)
	}
	return out, nil
}

func (p *fakePages) byID(id int64) *fakePage {
	for _, x := range p.list {
		if x.id == id {
			return x
		}
	}
	return nil
}

func (f *fakeDB) InsertPage(_ context.Context, arg dbgen.InsertPageParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("InsertPage"); err != nil {
		return 0, err
	}
	p := &fakePage{InsertPageParams: arg, id: f.id(), generation: f.groups[arg.AlertGroupID].ChainGeneration}
	f.pages.list = append(f.pages.list, p)
	return p.id, nil
}

func (f *fakeDB) InsertPageUser(_ context.Context, arg dbgen.InsertPageUserParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("InsertPageUser"); err != nil {
		return err
	}
	p := f.pages.byID(arg.PageID)
	p.users = append(p.users, &fakePageUser{id: arg.UserID, outcome: arg.Outcome, reason: arg.Reason.String})
	return nil
}

func (f *fakeDB) LockPage(_ context.Context, arg dbgen.LockPageParams) (dbgen.LockPageRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("LockPage"); err != nil {
		return dbgen.LockPageRow{}, err
	}
	p := f.pages.byID(arg.ID)
	if p == nil || p.AlertGroupID != arg.AlertGroupID || arg.OrgID != orgID {
		return dbgen.LockPageRow{}, pgx.ErrNoRows
	}
	state := cmp.Or(f.pages.runStates[p.EscalationRunID.Int64], "running")
	team, ok := f.pages.owningTeams[p.EscalationRunID.Int64]
	// A run is of the current start of the chains unless superseded says when a later one began.
	superseded, ok2 := f.pages.superseded[p.EscalationRunID.Int64]
	if !ok2 {
		superseded = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	}
	ended := func(m map[int64]time.Time, id int64) pgtype.Timestamptz {
		at, ok := m[id]
		return pgtype.Timestamptz{Time: at, Valid: ok}
	}
	return dbgen.LockPageRow{ID: p.id, AlertGroupID: p.AlertGroupID, Kind: p.Kind, State: p.State, StepNumber: p.StepNumber,
		Team: p.TeamID.Valid || p.Everyone.Valid, Importance: p.Importance.String, EscalationRunID: p.EscalationRunID,
		RunGeneration: p.generation, ChainID: pageChain(p.EscalationRunID.Int64),
		ChainPublicID: "EC0000000000PA", ChainName: "payments",
		RunState: state, OwningTeamID: pgtype.Int8{Int64: team, Valid: ok}, RunStepSeq: f.pages.runStep(p),
		RuleRunState: f.pages.ruleStates[p.NotificationRuleRunID.Int64],
		RunEndedAt:   ended(f.pages.runEnded, p.EscalationRunID.Int64), RunSupersededAt: superseded,
		RuleRunEndedAt: ended(f.pages.ruleEnded, p.NotificationRuleRunID.Int64)}, nil
}

// runStep is the run step of the Page p, as LockPage reads it: that of the rule run of a later Mention of a rule, else
// the Page's own.
func (p *fakePages) runStep(page *fakePage) pgtype.Int4 {
	if seq, ok := p.ruleSeqs[page.NotificationRuleRunID.Int64]; ok && page.NotificationRuleRunID.Valid {
		return pgtype.Int4{Int32: seq, Valid: true}
	}
	return page.RunStepSeq
}

// pageUsers marks the people of the Page pending among ids, all when ids is nil, with the outcome, and returns them.
func (f *fakeDB) pageUsers(name string, page int64, ids []int64, outcome, reason string) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call(name); err != nil {
		return nil, err
	}
	var out []int64
	for _, u := range f.pages.byID(page).users {
		if u.outcome == PagePending && (ids == nil || slices.Contains(ids, u.id)) {
			u.outcome, u.reason = outcome, reason
			out = append(out, u.id)
		}
	}
	return out, nil
}

func (f *fakeDB) ReachPageUsers(_ context.Context, arg dbgen.ReachPageUsersParams) ([]int64, error) {
	return f.pageUsers("ReachPageUsers", arg.PageID, arg.UserIds, PageDelivered, "")
}

func (f *fakeDB) MissPageUsers(_ context.Context, arg dbgen.MissPageUsersParams) ([]int64, error) {
	return f.pageUsers("MissPageUsers", arg.PageID, nil, PageNotDelivered, PageRepliesFailed)
}

func (f *fakeDB) MissCallPageUsers(_ context.Context, arg dbgen.MissCallPageUsersParams) ([]int64, error) {
	return f.pageUsers("MissCallPageUsers", arg.PageID, nil, PageNotDelivered, arg.Reason.String)
}

func (f *fakeDB) SetPageCall(_ context.Context, arg dbgen.SetPageCallParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("SetPageCall"); err != nil {
		return err
	}
	if p := f.pages.byID(arg.ID); p != nil && p.Kind == PageKindCall {
		p.call = arg.GatewayCallID.Int64
	}
	return nil
}

func (f *fakeDB) ListCallPages(_ context.Context, arg dbgen.ListCallPagesParams) ([]dbgen.ListCallPagesRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListCallPages"); err != nil {
		return nil, err
	}
	var out []dbgen.ListCallPagesRow
	for _, p := range f.pages.list {
		if p.call == arg.GatewayCallID.Int64 && p.State == PagePending {
			out = append(out, dbgen.ListCallPagesRow{ID: p.id, AlertGroupID: p.AlertGroupID})
		}
	}
	return out, nil
}

func (f *fakeDB) CountPageUsers(_ context.Context, arg dbgen.CountPageUsersParams) (dbgen.CountPageUsersRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("CountPageUsers"); err != nil {
		return dbgen.CountPageUsersRow{}, err
	}
	var out dbgen.CountPageUsersRow
	for _, u := range f.pages.byID(arg.PageID).users {
		out.Total++
		if u.outcome == PageDelivered {
			out.Delivered++
		}
	}
	return out, nil
}

func (f *fakeDB) EndPage(_ context.Context, arg dbgen.EndPageParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("EndPage"); err != nil {
		return err
	}
	if p := f.pages.byID(arg.ID); p != nil && p.State == PagePending {
		p.State, p.Reason, p.EndedAt = arg.State, arg.Reason, pgtype.Timestamptz{Time: arg.Now, Valid: true}
	}
	return nil
}

// fakeTargets are where the Pages go, by the request.
type fakeTargets struct {
	targets []PageTarget
	err     error
	reqs    []PageRequest
}

func (f *fakeTargets) PageTargets(_ context.Context, _ DBTX, _ *Group, r PageRequest) ([]PageTarget, error) {
	f.reqs = append(f.reqs, r)
	return slices.Clone(f.targets), f.err
}

// pageHarness is a harness with the people, the chains, a published firing Alert Group, where Pages go, and the
// renderings the dispatcher hands to delivery.
func pageHarness(t *testing.T) (*harness, *dbgen.LockGroupsRow, *fakeTargets, *[]Rendering) {
	t.Helper()
	h := newHarness(t)
	h.people()
	h.withChains()
	g := h.firing(t, "x")
	h.publish(t, g, t0)
	targets := &fakeTargets{}
	h.svc.SetPageTargets(targets)
	var renders []Rendering
	h.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
		renders = append(renders, r)
		return nil
	})
	return h, g, targets, &renders
}

// step makes one ChainStep of g with the progress p.
func (h *harness) step(t *testing.T, g *dbgen.LockGroupsRow, p ChainProgress) error {
	t.Helper()
	after, err := h.svc.ChainStep(t.Context(), nil, g.ID, func(context.Context, *Group) (ChainProgress, error) {
		return p, nil
	})
	if err == nil && after != nil {
		after(t.Context())
	}
	return err
}

// escalationEntries are the entries of g of the kind escalation as event/reason/people.
func (h *harness) escalationEntries(g *dbgen.LockGroupsRow) []string {
	var out []string
	for _, e := range h.entriesOf(g) {
		if e.Kind != string(KindEscalation) {
			continue
		}
		s := e.Event.String + "/" + e.Reason.String
		for _, id := range e.PagedUserIds {
			s += "/" + map[int64]string{owner: "alice", bobID: "bob", carolID: "carol"}[id]
		}
		out = append(out, s)
	}
	return out
}

var paymentsStep = ChainEntry{Run: runID, Chain: 5, ChainPublicID: "EC0000000000PA", ChainName: "payments", Step: 1}

// TestPagePeople is C-32.FR-9, FR-10, FR-19 and C-32.AC-6, AC-11 for a Page of people: one Loud paged with the
// Mention paged, its people, its importance and its Destinations for delivery, and page_not_delivered no_account_link
// for the person linked in none of them; delivered replies reach the linked person, and once every reply ended the
// Page is delivered and counted.
func TestPagePeople(t *testing.T) {
	h, g, targets, renders := pageHarness(t)
	targets.targets = []PageTarget{{DestinationID: 11, Source: PageSourceRoute, Linked: []int64{owner}},
		{DestinationID: 12, Source: PageSourceTeam}}
	before := metrics.Pages.With("EC0000000000PA", "mention", "delivered").Get()
	err := h.step(t, g, ChainProgress{Changed: true, Pages: []StepPage{{ChainEntry: paymentsStep,
		Sources: []PageSource{{Kind: PageSourceRoute}, {Kind: PageSourceTeam, TeamID: 3}}, People: []int64{owner, bobID},
		Importance: "important", Schedule: 8, AgainSeconds: 300}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := h.escalationEntries(g); !slices.Equal(got, []string{"paged//alice/bob", "page_not_delivered/no_account_link/bob"}) {
		t.Fatalf("entries %v", got)
	}
	var paged *fakeEntry
	for _, e := range h.entriesOf(g) {
		if e.Event.String == string(EventPaged) {
			paged = e
		}
	}
	if paged.Loudness.String != "loud" || !slices.Equal(paged.Mentions, []string{"paged"}) ||
		paged.PageImportance.String != "important" || paged.EscalationRunID.Int64 != runID || paged.StepNumber.Int32 != 1 {
		t.Errorf("paged %+v", paged)
	}
	if len(targets.reqs) != 1 || !slices.Equal(targets.reqs[0].People, []int64{owner, bobID}) ||
		len(targets.reqs[0].Sources) != 2 {
		t.Errorf("requests %+v", targets.reqs)
	}
	last := (*renders)[len(*renders)-1]
	if len(last.Events) != 2 || last.Events[0].Event != EventPaged || last.Events[0].Page == nil ||
		len(last.Events[0].Page.Targets) != 2 || last.Events[0].Page.ID == 0 {
		t.Fatalf("rendering %+v", last.Events)
	}
	p := h.db.pages.list[0]
	if p.State != PagePending || p.Importance.String != "important" || p.ScheduleID.Int64 != 8 ||
		p.AgainSeconds.Int32 != 300 || p.ChainTeamID.Int64 != 3 || len(p.users) != 2 || p.users[0].outcome != PagePending ||
		p.users[1].outcome != PageNotDelivered || p.users[1].reason != PageNoAccountLink {
		t.Fatalf("page %+v %+v %+v", p, p.users[0], p.users[1])
	}
	settle := func(o PageOutcome) {
		t.Helper()
		after, err := h.svc.SettlePage(t.Context(), nil, g.ID, o)
		if err != nil {
			t.Fatal(err)
		}
		after(t.Context())
	}
	settle(PageOutcome{Page: p.id, Reached: []int64{owner}})
	if p.users[0].outcome != PageDelivered || p.State != PagePending {
		t.Errorf("reached %+v %+v", p, p.users[0])
	}
	settle(PageOutcome{Page: p.id, Reached: []int64{owner}, Ended: true, Delivered: true})
	settle(PageOutcome{Page: p.id, Ended: true})
	if p.State != PageDelivered || p.Reason.Valid {
		t.Errorf("ended %+v", p)
	}
	// The delivered reply made alice an Assignee (assignees_test.go).
	if got := h.escalationEntries(g); len(got) != 3 || got[2] != "assignees_changed/" {
		t.Errorf("entries after the outcome %v", got)
	}
	if n := metrics.Pages.With("EC0000000000PA", "mention", "delivered").Get() - before; n != 1 {
		t.Errorf("muster_pages_total delivered +%d", n)
	}
}

// TestMentionPageNotDelivered is C-32.FR-10 and C-32.AC-7: a Page without any Destination records
// page_not_delivered no_root_message for all its people and no paged; one whose replies are all withheld records
// not_delivered; one whose pending replies all end without reaching its people records not_delivered once they ended.
func TestMentionPageNotDelivered(t *testing.T) {
	h, g, targets, _ := pageHarness(t)
	before := metrics.Pages.With("EC0000000000PA", "mention", "not_delivered").Get()
	page := StepPage{ChainEntry: paymentsStep, People: []int64{owner, bobID}, Importance: "normal",
		Sources: []PageSource{{Kind: PageSourceRoute}}}
	if err := h.step(t, g, ChainProgress{Pages: []StepPage{page}}); err != nil {
		t.Fatal(err)
	}
	if got := h.escalationEntries(g); !slices.Equal(got, []string{"page_not_delivered/no_root_message/alice/bob"}) {
		t.Errorf("no destination: %v", got)
	}
	if p := h.db.pages.list[0]; p.State != PageNotDelivered || p.Reason.String != PageNoRootMessage {
		t.Errorf("page %+v", p)
	}
	targets.targets = []PageTarget{{DestinationID: 11, Linked: []int64{owner, bobID}, Withheld: true}}
	if err := h.step(t, g, ChainProgress{Pages: []StepPage{page}}); err != nil {
		t.Fatal(err)
	}
	if got := h.escalationEntries(g); !slices.Equal(got[1:], []string{"paged//alice/bob",
		"page_not_delivered/not_delivered/alice/bob"}) {
		t.Errorf("withheld: %v", got)
	}
	if p := h.db.pages.list[1]; p.State != PageNotDelivered || p.Reason.String != PageRepliesFailed {
		t.Errorf("withheld page %+v", p)
	}
	targets.targets = []PageTarget{{DestinationID: 11, Linked: []int64{owner}}}
	if err := h.step(t, g, ChainProgress{Pages: []StepPage{page}}); err != nil {
		t.Fatal(err)
	}
	p := h.db.pages.list[2]
	after, err := h.svc.SettlePage(t.Context(), nil, g.ID, PageOutcome{Page: p.id, Ended: true})
	if err != nil {
		t.Fatal(err)
	}
	after(t.Context())
	if got := h.escalationEntries(g); !slices.Equal(got[3:], []string{"paged//alice/bob",
		"page_not_delivered/no_account_link/bob", "page_not_delivered/not_delivered/alice"}) {
		t.Errorf("replies not delivered: %v", got)
	}
	if p.State != PageNotDelivered || p.Reason.String != PageRepliesFailed {
		t.Errorf("page %+v", p)
	}
	if n := metrics.Pages.With("EC0000000000PA", "mention", "not_delivered").Get() - before; n != 3 {
		t.Errorf("muster_pages_total not_delivered +%d", n)
	}
	// A Page of a chain deleted while it ran is not counted: the chain has no public_id left to name it by.
	deleted := metrics.Pages.With("", "mention", "not_delivered").Get()
	targets.targets = nil
	gone := page
	gone.Chain, gone.ChainPublicID = 0, ""
	if err := h.step(t, g, ChainProgress{Pages: []StepPage{gone}}); err != nil {
		t.Fatal(err)
	}
	if n := metrics.Pages.With("", "mention", "not_delivered").Get() - deleted; n != 0 {
		t.Errorf("muster_pages_total of a deleted chain +%d", n)
	}
}

// TestPageNamedByThePlainName is C-32.FR-10 and FR-11 for a bridge without native_mentions: a person whom every reply
// names by the plain name, which reaches nobody, records page_not_delivered not_delivered at once, not
// no_account_link, while a person linked in another Destination stays pending; the page_not_delivered of a step,
// at once or once the replies ended, carries the importance of the Page as paged does.
func TestPageNamedByThePlainName(t *testing.T) {
	h, g, targets, renders := pageHarness(t)
	targets.targets = []PageTarget{{DestinationID: 11, Source: PageSourceRoute, Named: []int64{owner, bobID}},
		{DestinationID: 12, Source: PageSourceRoute, Linked: []int64{bobID}}}
	err := h.step(t, g, ChainProgress{Changed: true, Pages: []StepPage{{ChainEntry: paymentsStep,
		Sources: []PageSource{{Kind: PageSourceRoute}}, People: []int64{owner, bobID}, Importance: "important"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := h.escalationEntries(g); !slices.Equal(got, []string{"paged//alice/bob",
		"page_not_delivered/not_delivered/alice"}) {
		t.Fatalf("entries %v", got)
	}
	p := h.db.pages.list[0]
	if p.State != PagePending || p.users[0].outcome != PageNotDelivered || p.users[0].reason != PageRepliesFailed ||
		p.users[1].outcome != PagePending {
		t.Fatalf("page %+v %+v %+v", p, p.users[0], p.users[1])
	}
	importance := func(r Rendering) []string {
		var out []string
		for _, e := range r.Events {
			if e.Page != nil {
				out = append(out, string(e.Event)+"/"+e.Page.Importance)
			}
		}
		return out
	}
	if got := importance((*renders)[len(*renders)-1]); !slices.Equal(got, []string{"paged/important",
		"page_not_delivered/important"}) {
		t.Errorf("importance %v", got)
	}
	after, err := h.svc.SettlePage(t.Context(), nil, g.ID, PageOutcome{Page: p.id, Ended: true, Delivered: true})
	if err != nil {
		t.Fatal(err)
	}
	after(t.Context())
	if got := importance((*renders)[len(*renders)-1]); !slices.Equal(got, []string{"page_not_delivered/important"}) {
		t.Errorf("importance once the replies ended %v", got)
	}
}

// TestPageTeam is C-32.FR-9 and C-32.AC-13 for a page_team step: none of its chain's Destinations can mention the
// Team, and it records escalation_step_skipped no_mention_possible; otherwise paged with the Team, delivered once a
// reply was; a token for everyone in the chat is recorded in page_everyone, and not delivered when no reply was.
func TestPageTeam(t *testing.T) {
	h, g, targets, _ := pageHarness(t)
	if err := h.step(t, g, ChainProgress{Pages: []StepPage{{ChainEntry: paymentsStep, Team: 3}}}); err != nil {
		t.Fatal(err)
	}
	if got := h.escalationEntries(g); !slices.Equal(got, []string{"escalation_step_skipped/no_mention_possible"}) {
		t.Errorf("no destination: %v", got)
	}
	targets.targets = []PageTarget{{DestinationID: 11, Source: PageSourceTeam}}
	if err := h.step(t, g, ChainProgress{Pages: []StepPage{{ChainEntry: paymentsStep, Team: 3},
		{ChainEntry: paymentsStep, Everyone: "here", Seq: 1}}}); err != nil {
		t.Fatal(err)
	}
	var team, here *fakeEntry
	for _, e := range h.entriesOf(g) {
		switch {
		case e.Event.String == string(EventPaged) && e.TeamID.Valid:
			team = e
		case e.Event.String == string(EventPaged):
			here = e
		}
	}
	if team == nil || team.TeamID.Int64 != 3 || here == nil || here.PageEveryone.String != "here" {
		t.Fatalf("team %+v here %+v", team, here)
	}
	for i, delivered := range []bool{true, false} {
		p := h.db.pages.list[i]
		after, err := h.svc.SettlePage(t.Context(), nil, g.ID, PageOutcome{Page: p.id, Ended: true, Delivered: delivered})
		if err != nil {
			t.Fatal(err)
		}
		after(t.Context())
	}
	if h.db.pages.list[0].State != PageDelivered || h.db.pages.list[1].State != PageNotDelivered ||
		h.db.pages.list[1].Reason.Valid {
		t.Errorf("pages %+v %+v", h.db.pages.list[0], h.db.pages.list[1])
	}
}

// TestPagesInStepOrder: the skips, webhooks and Pages of one firing are recorded in the order of their steps.
func TestPagesInStepOrder(t *testing.T) {
	h, g, targets, _ := pageHarness(t)
	targets.targets = []PageTarget{{DestinationID: 11, Linked: []int64{owner}}}
	step := func(n int) ChainEntry { e := paymentsStep; e.Step = n; return e }
	err := h.step(t, g, ChainProgress{
		Skips: []StepSkip{{ChainEntry: step(1), Reason: SkipSeverity}, {ChainEntry: step(4), Reason: SkipSeverity}},
		Webhooks: []StepWebhook{{ChainEntry: step(3), After: 1, Seq: 1,
			Destination: JoinedDestination{ID: 40, PublicID: "DSAAAAAAAAAA40", Name: "hook", Type: "webhook"}}},
		Pages: []StepPage{{ChainEntry: step(2), People: []int64{owner}, After: 1, Seq: 0},
			{ChainEntry: step(5), People: []int64{owner}, After: 2, Seq: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range h.entriesOf(g) {
		if e.Kind == string(KindEscalation) {
			got = append(got, e.Event.String+"@"+strconv.Itoa(int(e.StepNumber.Int32)))
		}
	}
	want := []string{"escalation_step_skipped@1", "paged@2", "escalation_webhook@3", "escalation_step_skipped@4",
		"paged@5"}
	if !slices.Equal(got, want) {
		t.Errorf("order %v", got)
	}
}

// TestPageFailures: a Page that names nobody is refused, a Page with only unknown people records nothing, a failure
// of where Pages go or of writing the Page fails the step, and without PageTargets a Page is left out; a Page that
// is gone or ended settles nothing, and a failure of the settle fails it.
func TestPageFailures(t *testing.T) {
	h, g, targets, _ := pageHarness(t)
	if err := h.step(t, g, ChainProgress{Pages: []StepPage{{ChainEntry: paymentsStep}}}); err == nil ||
		!strings.Contains(err.Error(), "names nobody") {
		t.Errorf("nobody: %v", err)
	}
	if err := h.step(t, g, ChainProgress{Pages: []StepPage{{ChainEntry: paymentsStep, People: []int64{999}}}}); err != nil ||
		len(h.escalationEntries(g)) != 0 || len(h.db.pages.list) != 0 {
		t.Errorf("unknown people: %v %v", err, h.escalationEntries(g))
	}
	errBoom := errors.New("boom")
	targets.err = errBoom
	page := StepPage{ChainEntry: paymentsStep, People: []int64{owner}}
	if err := h.step(t, g, ChainProgress{Pages: []StepPage{page}}); !errors.Is(err, errBoom) {
		t.Errorf("targets: %v", err)
	}
	targets.err = nil
	targets.targets = []PageTarget{{DestinationID: 11, Linked: []int64{owner}}}
	for _, name := range []string{"ListUserRefs", "InsertPage", "InsertPageUser"} {
		h.db.fail[name] = errBoom
		if err := h.step(t, g, ChainProgress{Pages: []StepPage{page}}); !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", name, err)
		}
		delete(h.db.fail, name)
	}
	h.svc.SetPageTargets(nil)
	if err := h.step(t, g, ChainProgress{Pages: []StepPage{page}}); err != nil {
		t.Errorf("without targets: %v", err)
	}
	h.svc.SetPageTargets(targets)
	n := len(h.db.pages.list)
	if err := h.step(t, g, ChainProgress{Pages: []StepPage{page}}); err != nil {
		t.Fatal(err)
	}
	p := h.db.pages.list[n]
	if after, err := h.svc.SettlePage(t.Context(), nil, 9999, PageOutcome{Page: p.id}); err != nil || after != nil {
		t.Errorf("a missing alert group: %v", err)
	}
	if _, err := h.svc.SettlePage(t.Context(), nil, g.ID, PageOutcome{Page: 9999, Ended: true}); err != nil {
		t.Errorf("a missing page: %v", err)
	}
	// The fake does not roll back: each failure starts from the pending Page again.
	reset := func() { p.State, p.users[0].outcome, p.users[0].reason = PagePending, PagePending, "" }
	for _, name := range []string{"LockPage", "ReachPageUsers", "MissPageUsers", "CountPageUsers", "EndPage"} {
		h.db.fail[name] = errBoom
		if _, err := h.svc.SettlePage(t.Context(), nil, g.ID, PageOutcome{Page: p.id, Reached: []int64{bobID},
			Ended: true}); !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", name, err)
		}
		delete(h.db.fail, name)
		reset()
	}
	h.db.fail["LockGroups"] = errBoom
	if _, err := h.svc.SettlePage(t.Context(), nil, g.ID, PageOutcome{Page: p.id}); !errors.Is(err, errBoom) {
		t.Errorf("lock: %v", err)
	}
	delete(h.db.fail, "LockGroups")
	h.db.fail["ListUserRefs"] = errBoom
	if _, err := h.svc.SettlePage(t.Context(), nil, g.ID, PageOutcome{Page: p.id, Ended: true}); !errors.Is(err, errBoom) {
		t.Errorf("names: %v", err)
	}
	delete(h.db.fail, "ListUserRefs")
	reset()
	p.State = PageDelivered
	if _, err := h.svc.SettlePage(t.Context(), nil, g.ID, PageOutcome{Page: p.id, Ended: true}); err != nil ||
		p.users[0].outcome != PagePending {
		t.Errorf("an ended page: %v %+v", err, p.users[0])
	}
}

// TestChainTeamOfPage: "Chain of the Team" names the owning Team the run had, else the first Team that named it.
func TestChainTeamOfPage(t *testing.T) {
	for _, c := range []struct {
		p    StepPage
		want int64
	}{
		{StepPage{OwningTeam: 4, Sources: []PageSource{{Kind: PageSourceTeam, TeamID: 3}}}, 4},
		{StepPage{Sources: []PageSource{{Kind: PageSourceRoute}, {Kind: PageSourceTeam, TeamID: 3}}}, 3},
		{StepPage{Sources: []PageSource{{Kind: PageSourceRoute}}}, 0},
	} {
		if got := c.p.chainTeam(); got != c.want {
			t.Errorf("%+v: %d", c.p, got)
		}
	}
}

// TestMentionOutcome is whom a Page by Mention would reach, as the play of a chain asks it (C-32.FR-10, C-42.FR-8):
// no target is no_root_message, no Account link in any target no_account_link, only withheld replies or the plain
// name not_delivered, and a mention in an open reply pending.
func TestMentionOutcome(t *testing.T) {
	open := PageTarget{DestinationID: 1, Linked: []int64{5}}
	for _, c := range []struct {
		targets         []PageTarget
		outcome, reason string
	}{
		{nil, PageNotDelivered, PageNoRootMessage},
		{[]PageTarget{{DestinationID: 1, Linked: []int64{6}}}, PageNotDelivered, PageNoAccountLink},
		{[]PageTarget{{DestinationID: 1, Linked: []int64{5}, Withheld: true}}, PageNotDelivered, PageRepliesFailed},
		{[]PageTarget{{DestinationID: 1, Named: []int64{5}}}, PageNotDelivered, PageRepliesFailed},
		{[]PageTarget{{DestinationID: 1, Linked: []int64{5}, Omitted: []int64{5}}}, PageNotDelivered, PageRepliesFailed},
		{[]PageTarget{{DestinationID: 2, Linked: []int64{5}, Omitted: []int64{5}}, open}, PagePending, ""},
		{[]PageTarget{{DestinationID: 2, Named: []int64{5}}, open}, PagePending, ""},
	} {
		if outcome, reason := MentionOutcome(5, c.targets); outcome != c.outcome || reason != c.reason {
			t.Errorf("%+v: %s %s, want %s %s", c.targets, outcome, reason, c.outcome, c.reason)
		}
	}
}

// TestPageColumns: a Page by Mention and a Page by a call write the rule run of a Notification rule's action, the
// Schedule of a page_on_call step, the Team "Chain of the Team" names, the wait until the next Mention and the run step
// whose Page it is (C-32.FR-12), each null when the step has none.
func TestPageColumns(t *testing.T) {
	type columns struct {
		kind                         string
		ruleRun, schedule, chainTeam pgtype.Int8
		again, runStep               pgtype.Int4
	}
	set8 := func(v int64) pgtype.Int8 { return pgtype.Int8{Int64: v, Valid: true} }
	set4 := func(v int32) pgtype.Int4 { return pgtype.Int4{Int32: v, Valid: true} }
	for _, c := range []struct {
		name string
		page StepPage
		call bool
		want columns
	}{
		{"the first Mentions of a page_on_call step of a chain of a Team",
			StepPage{OwningTeam: 4, Schedule: 8, AgainSeconds: 300, RunStepSeq: 2}, false,
			columns{kind: PageKindMention, schedule: set8(8), chainTeam: set8(4), again: set4(300), runStep: set4(2)}},
		{"a later Mention of a rule of a page_people step of a chain of the Route",
			StepPage{RuleRun: 71, Again: true}, false,
			columns{kind: PageKindMention, ruleRun: set8(71)}},
		{"a call action of a rule run that a page_on_call step of a chain of a Team started",
			StepPage{OwningTeam: 4, Schedule: 8, RuleRun: 71, RunStepSeq: 2}, true,
			columns{kind: PageKindCall, ruleRun: set8(71), schedule: set8(8), chainTeam: set8(4), runStep: set4(2)}},
		{"a call step of people of a chain of the Route", StepPage{RunStepSeq: 3}, true,
			columns{kind: PageKindCall, runStep: set4(3)}},
		{"a later call action of a rule of a chain of the Route", StepPage{RuleRun: 71}, true,
			columns{kind: PageKindCall, ruleRun: set8(71)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, g, targets, _ := pageHarness(t)
			targets.targets = []PageTarget{{DestinationID: 11, Source: PageSourceRoute, Linked: []int64{owner}}}
			p := c.page
			p.ChainEntry, p.People, p.Sources = paymentsStep, []int64{owner}, []PageSource{{Kind: PageSourceRoute}}
			if c.call {
				q := &fakeQueue{call: 501}
				p.Call = &StepCall{Gateway: PageGateway{ID: gatewayID}, Queue: q.queue}
			}
			if err := h.step(t, g, ChainProgress{Pages: []StepPage{p}}); err != nil {
				t.Fatal(err)
			}
			if len(h.db.pages.list) != 1 {
				t.Fatalf("%d pages written", len(h.db.pages.list))
			}
			r := h.db.pages.list[0]
			got := columns{kind: r.Kind, ruleRun: r.NotificationRuleRunID, schedule: r.ScheduleID,
				chainTeam: r.ChainTeamID, again: r.AgainSeconds, runStep: r.RunStepSeq}
			if got != c.want {
				t.Errorf("columns %+v, want %+v", got, c.want)
			}
		})
	}
}

// TestPageOutsideWorkingHours is C-40.FR-6 for what a Page keeps: a Page of people, of a Team, of people without a
// Destination, which ends at once, and a call write whether escalation made them outside Working hours, true or false,
// and that changes nothing else: the Timeline entries, the paged that delivery fans out into Thread replies and
// muster_pages_total are the same either way.
func TestPageOutsideWorkingHours(t *testing.T) {
	for _, c := range []struct {
		name    string
		page    StepPage
		call    bool
		targets []PageTarget
	}{
		{"a Page of people", StepPage{People: []int64{owner, bobID}, Importance: "important"}, false,
			[]PageTarget{{DestinationID: 11, Type: "mattermost", Linked: []int64{owner}}}},
		{"a Page of a Team", StepPage{Team: 3}, false, []PageTarget{{DestinationID: 15, Type: "mattermost"}}},
		{"a Page of people without a Destination", StepPage{People: []int64{owner}, Importance: "normal"}, false, nil},
		{"a call", StepPage{People: []int64{owner}, Importance: "important"}, true, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			var entries [][]string
			var events [][]Recorded
			var counted []uint64
			for _, outside := range []bool{true, false} {
				h, g, targets, rendered := pageHarness(t)
				targets.targets = c.targets
				p := c.page
				p.ChainEntry, p.Sources, p.OutsideWorkingHours = paymentsStep, []PageSource{{Kind: PageSourceRoute}},
					outside
				if c.call {
					q := &fakeQueue{call: 501}
					p.Call = &StepCall{Gateway: PageGateway{ID: gatewayID}, Queue: q.queue}
				}
				before := metrics.Pages.With("EC0000000000PA", "mention", "not_delivered").Get()
				if err := h.step(t, g, ChainProgress{Changed: true, Pages: []StepPage{p}}); err != nil {
					t.Fatal(err)
				}
				if len(h.db.pages.list) != 1 || h.db.pages.list[0].OutsideWorkingHours != outside {
					t.Fatalf("outside %v: pages %+v", outside, h.db.pages.list)
				}
				entries = append(entries, h.escalationEntries(g))
				var recorded []Recorded
				for _, r := range *rendered {
					recorded = append(recorded, r.Events...)
				}
				events = append(events, recorded)
				counted = append(counted, metrics.Pages.With("EC0000000000PA", "mention", "not_delivered").Get()-before)
			}
			if !slices.Equal(entries[0], entries[1]) || len(entries[0]) == 0 {
				t.Errorf("the entries %v and %v", entries[0], entries[1])
			}
			if !reflect.DeepEqual(events[0], events[1]) || len(events[0]) == 0 {
				t.Errorf("the rendered events %+v and %+v", events[0], events[1])
			}
			if counted[0] != counted[1] {
				t.Errorf("muster_pages_total +%v and +%v", counted[0], counted[1])
			}
		})
	}
}

// TestPageDestinationTypes is C-32.FR-8, FR-18 and FR-19 for what a Page keeps (#763): a Page by Mention writes the
// types of its targets, the Destinations delivery writes its Thread replies in, Broken ones included, each once in
// alphabetical order, for people and for a Team; a Page of people without any target (no_root_message) and a call,
// which write no Thread reply, write an empty list, never null, which would read as a Page written before migration
// 0058.
func TestPageDestinationTypes(t *testing.T) {
	for _, c := range []struct {
		name    string
		page    StepPage
		call    bool
		targets []PageTarget
		want    []string
	}{
		{"a Page of people", StepPage{People: []int64{owner}, Importance: "normal"}, false, []PageTarget{
			{DestinationID: 11, Type: "telegram", Linked: []int64{owner}},
			{DestinationID: 12, Type: "mattermost"},
			{DestinationID: 13, Type: "mattermost", Linked: []int64{owner}, Withheld: true}},
			[]string{"mattermost", "telegram"}},
		{"a Page of a Team", StepPage{Team: 3}, false, []PageTarget{{DestinationID: 15, Type: "webhook"},
			{DestinationID: 16, Type: "bridge"}}, []string{"bridge", "webhook"}},
		{"a Page of people without a Destination", StepPage{People: []int64{owner}, Importance: "normal"}, false, nil,
			[]string{}},
		{"a call", StepPage{People: []int64{owner}}, true, []PageTarget{{DestinationID: 11, Type: "telegram"}},
			[]string{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, g, targets, _ := pageHarness(t)
			targets.targets = c.targets
			p := c.page
			p.ChainEntry, p.Sources = paymentsStep, []PageSource{{Kind: PageSourceRoute}}
			if c.call {
				q := &fakeQueue{call: 501}
				p.Call = &StepCall{Gateway: PageGateway{ID: gatewayID}, Queue: q.queue}
			}
			if err := h.step(t, g, ChainProgress{Pages: []StepPage{p}}); err != nil {
				t.Fatal(err)
			}
			if len(h.db.pages.list) != 1 {
				t.Fatalf("%d pages written", len(h.db.pages.list))
			}
			if got := h.db.pages.list[0].DestinationTypes; got == nil || !slices.Equal(got, c.want) {
				t.Errorf("destination types %#v, want %q", got, c.want)
			}
		})
	}
}

func TestDirectMessagePages(t *testing.T) {
	h, g, targets, renders := pageHarness(t)
	var queued, committed []int64
	conn := PageConnection{ID: 33, PublicID: "CN000000000033", Type: "telegram", Name: "Support"}
	page := StepPage{ChainEntry: paymentsStep, People: []int64{owner}, RuleRun: 81, Importance: "important",
		OutsideWorkingHours: true, Direct: &StepDirect{Connection: conn, Queue: func(_ context.Context, _ DBTX, id int64) (func(context.Context), error) {
			queued = append(queued, id)
			return func(context.Context) { committed = append(committed, id) }, nil
		}}}
	counter := metrics.Pages.With(page.ChainPublicID, PageKindDirectMessage, PageNotDelivered)
	before := counter.Get()
	unsupported := page
	unsupported.Direct = &StepDirect{Connection: PageConnection{ID: 34, PublicID: "CN000000000034", Type: "bridge", Name: "Ops"}}
	if err := h.step(t, g, ChainProgress{Changed: true, Pages: []StepPage{page, page, unsupported}}); err != nil {
		t.Fatal(err)
	}
	if counter.Get() != before+1 {
		t.Fatal("an immediate failure must be counted once")
	}
	if got := h.escalationEntries(g); !slices.Equal(got, []string{"paged//alice", "paged//alice", "page_not_delivered/no_account_link/alice"}) {
		t.Fatalf("Timeline: %v", got)
	}
	pages := h.db.pages.list
	if len(targets.reqs) != 0 || len(pages) != 3 || !slices.Equal(queued, []int64{pages[0].id, pages[1].id}) ||
		!slices.Equal(queued, committed) {
		t.Fatalf("Thread targets %+v, Pages %v, queued %v, committed %v", targets.reqs, pages, queued, committed)
	}
	for i, p := range pages {
		state, reason, id := PagePending, "", conn.ID
		if i == 2 {
			state, reason, id = PageNotDelivered, PageNoAccountLink, unsupported.Direct.Connection.ID
		}
		if p.Kind != PageKindDirectMessage || p.State != state || p.Reason.String != reason || p.EndedAt.Valid != (i == 2) ||
			!p.DirectConnectionID.Valid || p.DirectConnectionID.Int64 != id || p.NotificationRuleRunID.Int64 != 81 ||
			!p.OutsideWorkingHours || len(p.users) != 1 || p.users[0].outcome != state || p.users[0].reason != reason {
			t.Fatalf("direct Page %d: %+v, people %+v", i, p, p.users)
		}
	}
	var ids []int64
	for _, entry := range h.entriesOf(g) {
		if entry.Kind != "escalation" {
			continue
		}
		if entry.Loudness.String != "quiet" || len(entry.Mentions) > 0 || !entry.DirectPageID.Valid {
			t.Errorf("Timeline %+v", entry)
		}
		ids = append(ids, entry.DirectPageID.Int64)
	}
	if !slices.Equal(ids, []int64{pages[0].id, pages[1].id, pages[2].id}) {
		t.Errorf("direct Page ids %v", ids)
	}
	for _, r := range *renders {
		for _, ev := range r.Events {
			if ev.Page == nil || ev.Page.DirectConnection == nil || len(ev.Page.Targets) != 0 {
				t.Errorf("rendering %+v", ev)
			}
		}
	}
}

func TestDirectMessageFailures(t *testing.T) {
	fail := errors.New("queue failed")
	page := StepPage{ChainEntry: paymentsStep, People: []int64{owner}, RuleRun: 7, Direct: &StepDirect{Connection: PageConnection{ID: 12},
		Queue: func(context.Context, DBTX, int64) (func(context.Context), error) { return nil, fail }}}
	for _, name := range []string{"ListUserRefs", "InsertPage", "InsertPageUser", "queue"} {
		h, g, _, _ := pageHarness(t)
		h.db.fail[name] = fail
		if err := h.step(t, g, ChainProgress{Changed: true, Pages: []StepPage{page}}); !errors.Is(err, fail) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDirectMessageSettlement(t *testing.T) {
	for _, reason := range []string{"", PageBotBlocked, "dropped"} {
		t.Run(cmp.Or(reason, "delivered"), func(t *testing.T) {
			h, g, _ := assigneeHarness(t)
			conn := PageConnection{ID: 33, PublicID: "CN000000000033", Name: "Support", Type: "telegram"}
			p := StepPage{ChainEntry: ChainEntry{Run: runID, Chain: 5, ChainPublicID: "EC0000000000PA", ChainName: "payments", Step: 1}, People: []int64{bobID}, RuleRun: 83, RunStepSeq: 1, Direct: &StepDirect{Connection: conn, Queue: func(context.Context, DBTX, int64) (func(context.Context), error) { return nil, nil }}}
			if err := h.step(t, g, ChainProgress{Pages: []StepPage{p}}); err != nil {
				t.Fatal(err)
			}
			page := h.db.pages.list[0]
			o := DirectOutcome{Page: page.id, User: bobID, Connection: conn, Delivered: reason == "", Reason: reason}
			outcome := PageNotDelivered
			if o.Delivered {
				outcome = PageDelivered
			}
			if reason == "dropped" {
				o.Reason = ""
			}
			counter := metrics.Pages.With(p.ChainPublicID, PageKindDirectMessage, outcome)
			before := counter.Get()
			for i := range 2 {
				locked, err := h.svc.LockDirectGroup(t.Context(), nil, g.ID)
				if err != nil {
					t.Fatal(err)
				}
				after, err := h.svc.SettleDirectMessage(t.Context(), nil, locked, o)
				if err != nil {
					t.Fatal(err)
				}
				if i == 0 && counter.Get() != before {
					t.Fatal("counted before commit")
				}
				after(t.Context())
			}
			count := uint64(1)
			person := outcome
			if reason == "dropped" {
				count, person = 0, PagePending
			}
			if counter.Get() != before+count || page.State != outcome || page.users[0].outcome != person || page.users[0].reason != o.Reason {
				t.Fatalf("outcome %s, person %+v, count %d", page.State, page.users[0], counter.Get()-before)
			}
			var want []string
			if o.Delivered {
				want = []string{"pay:bob"}
			}
			if got := h.assignees(g); !slices.Equal(got, want) {
				t.Fatalf("Assignees %v", got)
			}
			missed := 0
			for _, e := range h.entriesOf(g) {
				if e.Event.String == string(EventPageNotDelivered) && e.DirectPageID.Int64 == page.id {
					missed++
				}
			}
			if (o.Reason != "" && missed != 1) || (o.Reason == "" && missed != 0) {
				t.Fatalf("page_not_delivered entries %d", missed)
			}
		})
	}
}

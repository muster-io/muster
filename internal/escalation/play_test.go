// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package escalation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/escalation/dbgen"
	"github.com/muster-io/muster/internal/gateways"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/notificationrules"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/schedules"
)

// The Route of the fixtures that names the chains, and another one; and the Teams alpha and beta, which name a chain
// with no owning Team.
const (
	routeInfra  = "RT0000000000RA"
	routeOther  = "RT0000000000RB"
	teamAlpha   = 9
	teamAlphaID = "TM0000000000AA"
	teamBeta    = 4
	teamBetaID  = "TM0000000000BB"
)

// playQ are the reads of a play over the fakes of the runs: the chains, the Routes and the Teams that name them, the
// Working hours and the Destinations of the store, and the steps and the people of the runs, which the running engine
// reads too.
type playQ struct {
	*fakeStore
	runs   *fakeRuns
	routes map[string]int64
	offers *playOffers
}

// playOffers are the rows of ListPlayOffers of each Destination, by public_id, and what was asked.
type playOffers struct {
	rows  map[string][]dbgen.ListPlayOffersRow
	asked []dbgen.ListPlayOffersParams
}

func (q playQ) ListPlayOffers(_ context.Context, arg dbgen.ListPlayOffersParams) ([]dbgen.ListPlayOffersRow, error) {
	q.offers.asked = append(q.offers.asked, arg)
	if err := q.err("ListPlayOffers"); err != nil || arg.OrgID != orgID {
		return nil, err
	}
	return slices.Clone(q.offers.rows[arg.Destination]), nil
}

func (q playQ) SnapshotSteps(ctx context.Context, arg dbgen.SnapshotStepsParams) ([]dbgen.SnapshotStepsRow, error) {
	return q.runs.SnapshotSteps(ctx, arg)
}

func (q playQ) ListPeopleStates(ctx context.Context, arg dbgen.ListPeopleStatesParams) ([]dbgen.ListPeopleStatesRow,
	error) {
	return q.runs.ListPeopleStates(ctx, arg)
}

func (q playQ) GetStepDestination(ctx context.Context, arg dbgen.GetStepDestinationParams) (
	dbgen.GetStepDestinationRow, error) {
	return q.runs.GetStepDestination(ctx, arg)
}

func (q playQ) GetPlayRouteID(_ context.Context, arg dbgen.GetPlayRouteIDParams) (int64, error) {
	if err := q.err("GetPlayRouteID"); err != nil {
		return 0, err
	}
	id, ok := q.routes[arg.PublicID]
	if !ok || arg.OrgID != orgID {
		return 0, pgx.ErrNoRows
	}
	return id, nil
}

// ListSteps names what the steps of the runs name, as a read of the chains does.
func (q playQ) ListSteps(ctx context.Context, arg dbgen.ListStepsParams) ([]dbgen.ListStepsRow, error) {
	if err := q.err("ListSteps"); err != nil {
		return nil, err
	}
	rows, _ := q.runs.SnapshotSteps(ctx, dbgen.SnapshotStepsParams{ChainIds: arg.ChainIds})
	var out []dbgen.ListStepsRow
	for _, r := range rows {
		x := dbgen.ListStepsRow{ID: r.ChainID*100 + int64(r.Position), ChainID: r.ChainID, Position: r.Position,
			Kind: r.Kind, Importance: r.Importance, Everyone: r.Everyone, CallTarget: r.CallTarget,
			WaitSeconds: r.WaitSeconds, RepeatFrom: r.RepeatFrom, RepeatTimes: r.RepeatTimes,
			WorkingHoursOnly: r.WorkingHoursOnly, SeverityCondition: r.SeverityCondition}
		for _, sc := range q.schedules {
			if sc.publicID == r.SchedulePublicID.String {
				t, _ := q.teamByID(sc.team)
				x.SchedulePublicID, x.ScheduleName = pgtype.Text{String: sc.publicID, Valid: true},
					pgtype.Text{String: sc.name, Valid: true}
				x.ScheduleTeamPublicID, x.ScheduleTeamName, x.ScheduleTeamSlug = pgtype.Text{String: t.publicID,
					Valid: true}, pgtype.Text{String: t.name, Valid: true}, pgtype.Text{String: t.slug, Valid: true}
			}
		}
		if t, ok := q.teamByID(r.TeamID.Int64); ok && r.TeamID.Valid {
			x.TeamPublicID, x.TeamName, x.TeamSlug = pgtype.Text{String: t.publicID, Valid: true},
				pgtype.Text{String: t.name, Valid: true}, pgtype.Text{String: t.slug, Valid: true}
		}
		out = append(out, x)
	}
	return out, nil
}

func (q playQ) ListStepUsers(context.Context, dbgen.ListStepUsersParams) ([]dbgen.ListStepUsersRow, error) {
	return nil, q.err("ListStepUsers")
}

// namingOnCalls is the On-call of the runs' fakes with the person's name, which the play shows.
type namingOnCalls struct {
	inner *fakeOnCalls
	runs  *fakeRuns
	err   error
}

func (o namingOnCalls) OnCallAtIn(ctx context.Context, db mentions.DBTX, scheduleID string, t time.Time) (
	schedules.Segment, error) {
	if o.err != nil {
		return schedules.Segment{}, o.err
	}
	seg, err := o.inner.OnCallAtIn(ctx, db, scheduleID, t)
	if seg.User != nil {
		p := o.runs.people[seg.User.ID]
		seg.User = &schedules.Person{ID: p.ID, PublicID: p.PublicID, Name: p.Name, Login: p.Login, Role: p.Role,
			Status: p.Status}
	}
	return seg, err
}

// fakePlayTargets answers where a Page of a play goes: by default the Mattermost Destination payments-critical,
// where everyone but petr has an Account link, for people, and for a Team only the Team devops (2) or everyone; on
// the Route Other (3) only the Telegram Destination payments-tg, when the Route counts.
type fakePlayTargets struct {
	answer func(r groups.PageRequest) []groups.PageTarget
	routes bool
	asked  []string
	err    error
}

func (f *fakePlayTargets) PlayTargets(_ context.Context, _ groups.DBTX, routeID int64, teams []int64, level string,
	r groups.PageRequest) (groups.PlayTargets, error) {
	var sources []string
	for _, s := range r.Sources {
		sources = append(sources, s.Kind+strconv.FormatInt(s.TeamID, 10))
	}
	f.asked = append(f.asked, fmt.Sprintf("route %d teams %v %s %v", routeID, teams, level, sources))
	if f.err != nil {
		return nil, f.err
	}
	return func(people []int64) []groups.PageTarget {
		r.People = people
		if f.answer != nil {
			return f.answer(r)
		}
		if f.routes && routeID == 3 {
			return []groups.PageTarget{{DestinationID: 44, Type: "telegram", Source: groups.PageSourceRoute}}
		}
		if r.Team != 0 && r.Team != 2 {
			return nil
		}
		t := groups.PageTarget{DestinationID: 43, Type: "mattermost", Source: groups.PageSourceRoute}
		for _, u := range r.People {
			if u != 21 {
				t.Linked = append(t.Linked, u)
			}
		}
		return []groups.PageTarget{t}
	}, nil
}

// fakeRuleSets are the Notification rules of the people, the default ones for any other, and how many times they were
// read.
type fakeRuleSets struct {
	sets  map[int64]notificationrules.Set
	err   error
	reads int
}

func (f *fakeRuleSets) EffectiveAt(_ context.Context, _ notificationrules.DBTX, userID int64, importance string) (
	[]notificationrules.Action, error) {
	f.reads++
	if f.err != nil {
		return nil, f.err
	}
	set, ok := f.sets[userID]
	if !ok {
		set = notificationrules.Defaults()
	}
	if importance == ImportanceImportant {
		return set.Important, nil
	}
	return set.Normal, nil
}

// fakeGateway is a Bridge Connection a call goes through, with the people who have a confirmed contact there.
type fakeGateway struct {
	id       int64
	publicID string
	name     string
	live     bool
	callable []int64
}

// fakeCallTargets are the Notification gateways of the plays: Phone (31), where ivan has a confirmed contact, and the
// deleted Old (32); and how many times they were read.
type fakeCallTargets struct {
	gateways []fakeGateway
	err      error
	reads    int
}

func (f *fakeCallTargets) Target(_ context.Context, _ gateways.DBTX, id int64, publicID string, users []int64) (
	gateways.CallTarget, error) {
	f.reads++
	if f.err != nil {
		return gateways.CallTarget{}, f.err
	}
	for _, g := range f.gateways {
		if (id != 0 && g.id == id) || (id == 0 && g.publicID == publicID) {
			t := gateways.CallTarget{Gateway: groups.PageGateway{ID: g.id, PublicID: g.publicID, Name: g.name},
				Live: g.live}
			for _, u := range users {
				if slices.Contains(g.callable, u) {
					t.Callable = append(t.Callable, u)
				}
			}
			return t, nil
		}
	}
	return gateways.CallTarget{}, nil
}

// playEnv is the env of the runs with a Player over the same fakes, and the Route Infrastructure (2) that names every
// chain it adds.
type playEnv struct {
	*runsEnv
	pq      playQ
	targets *fakePlayTargets
	rules   *fakeRuleSets
	calls   *fakeCallTargets
	named   *namingOnCalls
	player  *Player
	reads   int
}

func newPlayEnv(t *testing.T) *playEnv {
	t.Helper()
	e := &playEnv{runsEnv: newRunsEnv(t), targets: &fakePlayTargets{},
		rules: &fakeRuleSets{sets: map[int64]notificationrules.Set{}},
		calls: &fakeCallTargets{gateways: []fakeGateway{{id: 31, publicID: gatewayOne, name: "Phone", live: true,
			callable: []int64{22}}, {id: 32, publicID: gatewayTwo, name: "Old"}}}}
	e.pq = playQ{fakeStore: e.store, runs: e.q, routes: map[string]int64{routeInfra: 2, routeOther: 3},
		offers: &playOffers{rows: map[string][]dbgen.ListPlayOffersRow{}}}
	e.named = &namingOnCalls{inner: e.onCalls, runs: e.q}
	e.player = e.runs.s.Player(PlayerConfig{OnCalls: e.named, Calls: e.calls, Targets: e.targets, Rules: e.rules})
	e.player.read = func(_ context.Context, f func(DBTX, playQueries) error) error {
		e.reads++
		return f(nil, e.pq)
	}
	return e
}

// playable adds the chain id as runsEnv.chain does, readable by a play, named by the Route Infrastructure.
func (e *playEnv) playable(id int64, name string, owned bool, steps ...dbgen.SnapshotStepsRow) string {
	e.chain(id, name, owned, steps...)
	c := e.q.chains[id]
	row := dbgen.GetChainRow{ID: id, PublicID: c.PublicID, Name: name, OwningTeamID: c.OwningTeamID}
	if t, ok := e.store.teamByID(c.OwningTeamID.Int64); ok && owned {
		row.TeamPublicID, row.TeamName, row.TeamSlug = pgtype.Text{String: t.publicID, Valid: true},
			pgtype.Text{String: t.name, Valid: true}, pgtype.Text{String: t.slug, Valid: true}
	}
	e.store.chains = append(e.store.chains, row)
	e.store.routeRefs = append(e.store.routeRefs, fakeRouteRef{chain: id, route: 2, publicID: routeInfra,
		name: "Infrastructure", condition: ConditionAny})
	return c.PublicID
}

// play plays the plays from start at the level.
func (e *playEnv) play(t *testing.T, level string, start time.Time, plays ...PlayChain) Play {
	t.Helper()
	p, err := e.player.Play(t.Context(), PlayInput{Plays: plays, Level: level, Start: start})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// lines are the entries of the play, one a line: "+{minutes} {chain} {kind} {step}", then its importance, whom it
// names, its person, action, gateway, reason, count and Destinations, each when it has them.
func lines(p Play) []string {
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
				if t.Team != nil {
					s += "(" + t.Team.Name + ")"
				}
				if t.Everyone != "" {
					s += "(" + t.Everyone + ")"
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
			if x.Count != 0 {
				s += " x" + strconv.Itoa(x.Count)
			}
			if len(x.Destinations) > 0 {
				var names []string
				for _, d := range x.Destinations {
					names = append(names, d.Name)
				}
				s += " in " + strings.Join(names, ",")
			}
			out = append(out, s)
		}
	}
	return out
}

func important(s dbgen.SnapshotStepsRow) dbgen.SnapshotStepsRow {
	s.Importance = pgtype.Text{String: ImportanceImportant, Valid: true}
	return s
}

func gateway(id int64, s dbgen.SnapshotStepsRow) dbgen.SnapshotStepsRow {
	s.GatewayConnectionID = pgtype.Int8{Int64: id, Valid: true}
	return s
}

func everyone(word string) dbgen.SnapshotStepsRow {
	return dbgen.SnapshotStepsRow{Kind: KindPageTeam, Everyone: pgtype.Text{String: word, Valid: true}}
}

func diff(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("the timeline:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestPlayThreeSteps is C-42.FR-8 and C-42.AC-6: a chain that Pages the On-call normally, waits 10 minutes and Pages
// them importantly, whose important rule is a Mention, a wait of 5 minutes and a call, plays as "+0 min" (the Page of
// step 1 and the Mention of the normal rule), "+10 min" (the Page of step 3 and the Mention of the important rule) and
// "+15 min" (the call through the gateway), each Page naming the On-call of the Schedule at its moment and the
// Destinations whose Threads it would be made in; the Alert Group would be Unclaimed once the chain ran out, after its
// last step at +10 min. It reads in one transaction, asks the On-call at the moments of the steps, and writes nothing.
func TestPlayThreeSteps(t *testing.T) {
	e := newPlayEnv(t)
	e.onCalls.onCall[schedMain] = 22
	chain := e.playable(1, "devops", false, page(schedMain), wait(600), important(page(schedMain)))
	e.rules.sets[22] = notificationrules.Set{Normal: notificationrules.Defaults().Normal,
		Important: []notificationrules.Action{{Kind: notificationrules.KindMention},
			{Kind: notificationrules.KindWait, WaitSeconds: 300}, {Kind: notificationrules.KindCall, GatewayID: gatewayOne}}}
	start := time.Date(2026, 11, 25, 14, 0, 0, 0, time.UTC)
	p := e.play(t, "critical", start, PlayChain{Chain: chain, Route: routeInfra})
	diff(t, lines(p), []string{
		"+0 devops page 1 normal on_call(payments Main)@ivan in payments-critical",
		"+0 devops rule_action 1 normal @ivan mention in payments-critical",
		"+10 devops page 3 important on_call(payments Main)@ivan in payments-critical",
		"+10 devops rule_action 3 important @ivan mention in payments-critical",
		"+15 devops call 3 important @ivan call via Phone",
	})
	if !p.Start.Equal(start) || p.UnclaimedAt == nil || !p.UnclaimedAt.Equal(start.Add(10*time.Minute)) ||
		p.RepeatsWithoutEnd {
		t.Errorf("start %v, unclaimed %v, without end %v", p.Start, p.UnclaimedAt, p.RepeatsWithoutEnd)
	}
	if len(p.Moments) != 3 || p.Moments[2].Offset != 15*time.Minute || !p.Moments[2].At.Equal(start.Add(15*time.Minute)) {
		t.Errorf("moments %+v", p.Moments)
	}
	if !slices.Equal(e.onCalls.asked, []time.Time{start, start.Add(10 * time.Minute)}) {
		t.Errorf("the On-call asked at %v", e.onCalls.asked)
	}
	if e.reads != 1 || len(e.q.runs) != 0 || len(e.q.recorded) != 0 || len(e.q.timers) != 0 || len(e.store.audit) != 0 ||
		len(e.store.hints) != 0 {
		t.Errorf("reads %d, runs %d, steps %d, timers %d, audit %d", e.reads, len(e.q.runs), len(e.q.recorded),
			len(e.q.timers), len(e.store.audit))
	}
	if want := []string{"route 2 teams [] critical [route0]", "route 2 teams [] critical [route0]"}; !slices.Equal(
		e.targets.asked, want) {
		t.Errorf("targets asked %v", e.targets.asked)
	}
}

// TestPlaySkips is C-42.FR-8 and C-42.AC-7: played from a Saturday 03:00 of its Team's time zone, a step limited to
// Working hours is skipped with outside_working_hours, a Schedule with a gap with schedule_gap, the people who became
// a Viewer or were disabled with their reasons and the others Paged, a call whose gateway is gone with
// gateway_deleted and a person without a confirmed contact with no_confirmed_contact, a step for everyone in the chat
// is a Page naming nobody, one for a Team that no Destination can mention no_mention_possible, a webhook step "would
// send" to its Destination or is skipped with its reason, and a step for critical only with severity; a person a Page
// does not reach is not reached with no_account_link at each of its rule's Mentions.
func TestPlaySkips(t *testing.T) {
	e := newPlayEnv(t)
	e.onCalls.onCall[schedMain], e.onCalls.onCall[schedSecond] = 22, 0
	second := page(schedSecond)
	second.ScheduleID = pgtype.Int8{Int64: 12, Valid: true}
	chain := e.playable(2, "payments", true, workingHours(page(schedMain)), second, people(23, 24, 21),
		gateway(32, call(21)), gateway(31, call(22, 21)), everyone("here"), team(), webhookStep(41), webhookStep(42),
		critical(people(22)), webhookStep(45), webhookStep(99))
	e.store.teamRefs = append(e.store.teamRefs, fakeTeamRef{chain: 2, team: 1, condition: ConditionAny})
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 28, 3, 0, 0, 0, berlin)
	p := e.play(t, "warning", start, PlayChain{Chain: chain, Team: teamPay})
	diff(t, lines(p), []string{
		"+0 payments skipped 1 outside_working_hours",
		"+0 payments skipped 2 schedule_gap",
		"+0 payments skipped 3 @vic viewer",
		"+0 payments skipped 3 @dora disabled",
		"+0 payments page 3 important people@petr in payments-critical",
		"+0 payments rule_action 3 important @petr mention in payments-critical",
		"+0 payments not_reached 3 important @petr no_account_link",
		"+0 payments skipped 4 gateway_deleted",
		"+0 payments call 5 people@ivan@petr @ivan via Phone",
		"+0 payments skipped 5 people@ivan@petr @petr via Phone no_confirmed_contact",
		"+0 payments page 6 everyone(here) in payments-critical",
		"+0 payments skipped 7 no_mention_possible",
		"+0 payments webhook 8 in hook",
		"+0 payments skipped 9 webhook_events_required",
		"+0 payments skipped 10 severity",
		"+0 payments skipped 11 destination_deleted",
		"+0 payments skipped 12 destination_deleted",
		"+5 payments rule_action 3 important @petr mention in payments-critical",
		"+5 payments not_reached 3 important @petr no_account_link",
	})
	// The chain of a Team, whose Route the play does not name, Pages in the Team's Destinations and falls back to none.
	if want := "route 0 teams [1] warning [team1]"; len(e.targets.asked) == 0 || e.targets.asked[0] != want {
		t.Errorf("targets asked %v", e.targets.asked)
	}
	if p.UnclaimedAt == nil || !p.UnclaimedAt.Equal(start) {
		t.Errorf("unclaimed %v", p.UnclaimedAt)
	}
	// With the Route of the source the Team's chain falls back to it; a Route that is not there is none.
	e.targets.asked = nil
	if _, err := e.player.Play(t.Context(), PlayInput{Plays: []PlayChain{{Chain: chain, Team: teamPay}},
		Level: "warning", Start: start, Route: routeOther}); err != nil || e.targets.asked[0] !=
		"route 3 teams [1] warning [team1]" {
		t.Errorf("with the Route of the source: %v %v", e.targets.asked, err)
	}
	e.targets.asked = nil
	if _, err := e.player.Play(t.Context(), PlayInput{Plays: []PlayChain{{Chain: chain, Team: teamPay}},
		Level: "warning", Start: start, Route: "RT0000000000ZZ"}); err != nil || e.targets.asked[0] !=
		"route 0 teams [1] warning [team1]" {
		t.Errorf("with a Route that is not there: %v %v", e.targets.asked, err)
	}
	// Inside the Working hours, on Monday at noon in Berlin, step 1 Pages the On-call.
	monday := time.Date(2026, 11, 30, 12, 0, 0, 0, berlin)
	if got := lines(e.play(t, "warning", monday, PlayChain{Chain: chain, Team: teamPay})); got[0] !=
		"+0 payments page 1 normal on_call(payments Main)@ivan in payments-critical" {
		t.Errorf("in the Working hours: %v", got[:2])
	}
}

// TestPlayTeamAndOwner is C-32.FR-3 as a play shows it: a step "Page the whole Team" Pages the Team it names, the
// owning Team of its chain without one, else the first Team that names the chain, and is skipped with
// no_mention_possible without any; a page of people none of whom may be Paged makes no Page.
func TestPlayTeamAndOwner(t *testing.T) {
	e := newPlayEnv(t)
	named := team()
	named.TeamID = pgtype.Int8{Int64: 2, Valid: true}
	a := e.playable(3, "named", false, named, people(23))
	b := e.playable(4, "of a team", false, team())
	c := e.playable(5, "of none", false, team())
	e.store.teamRefs = append(e.store.teamRefs, fakeTeamRef{chain: 4, team: 2, condition: ConditionAny})
	p := e.play(t, "warning", t0, PlayChain{Chain: a, Route: routeInfra}, PlayChain{Chain: b, Team: teamDev},
		PlayChain{Chain: c, Route: routeInfra})
	diff(t, lines(p), []string{
		"+0 named page 1 team(devops) in payments-critical",
		"+0 named skipped 2 @vic viewer",
		"+0 of a team page 1 team(devops) in payments-critical",
		"+0 of none skipped 1 no_mention_possible",
	})
}

// TestPlayNotReached is C-32.FR-10 and FR-11 as a play shows them: a person whose Page has no Destination is not
// reached with no_root_message, one without an Account link in any of them with no_account_link, one whose replies
// are all withheld or name them by the plain name with not_delivered; a Mention that reaches them is not reported.
func TestPlayNotReached(t *testing.T) {
	e := newPlayEnv(t)
	chain := e.playable(1, "devops", false, people(21, 22, 23, 24))
	e.q.people[23] = dbgen.ListPeopleStatesRow{ID: 23, PublicID: userVic, Name: "Vic", Login: "vic", Role: "responder",
		Status: "active"}
	e.q.people[24] = dbgen.ListPeopleStatesRow{ID: 24, PublicID: userDora, Name: "Dora", Login: "dora",
		Role: "responder", Status: "active"}
	e.rules.sets[21] = notificationrules.Set{Important: []notificationrules.Action{{Kind: notificationrules.KindMention}}}
	for id := range int64(3) {
		e.rules.sets[22+id] = e.rules.sets[21]
	}
	e.targets.answer = func(groups.PageRequest) []groups.PageTarget {
		return []groups.PageTarget{{DestinationID: 43, Linked: []int64{22}, Named: []int64{23}},
			{DestinationID: 44, Linked: []int64{24}, Withheld: true}}
	}
	p := e.play(t, "warning", t0, PlayChain{Chain: chain, Route: routeInfra})
	diff(t, lines(p), []string{
		"+0 devops page 1 important people@petr@ivan@vic@dora in payments-critical,payments-tg",
		"+0 devops rule_action 1 important @petr mention in payments-critical,payments-tg",
		"+0 devops not_reached 1 important @petr no_account_link",
		"+0 devops rule_action 1 important @ivan mention in payments-critical,payments-tg",
		"+0 devops rule_action 1 important @vic mention in payments-critical,payments-tg",
		"+0 devops not_reached 1 important @vic not_delivered",
		"+0 devops rule_action 1 important @dora mention in payments-critical,payments-tg",
		"+0 devops not_reached 1 important @dora not_delivered",
	})
	e.targets.answer = func(groups.PageRequest) []groups.PageTarget { return nil }
	diff(t, lines(e.play(t, "warning", t0, PlayChain{Chain: chain, Route: routeInfra}))[:3], []string{
		"+0 devops page 1 important people@petr@ivan@vic@dora",
		"+0 devops rule_action 1 important @petr mention",
		"+0 devops not_reached 1 important @petr no_root_message",
	})
}

// TestPlayPageOnlyWithMentionsAtOnce is C-31.FR-3 and C-32.FR-3 as a play shows them: the Page of a step is made only
// with the Mentions its people's rules make at once and names only those people, as Pages.makeStep makes it of
// Started.Mentioned; a rule that begins with a wait Mentions later, an action of its own and no Page of the step, a
// rule of only a call makes no Page and reads no Destination, and without the rules nobody is Paged.
func TestPlayPageOnlyWithMentionsAtOnce(t *testing.T) {
	e := newPlayEnv(t)
	chain := e.playable(1, "devops", false, people(21, 22))
	later := notificationrules.Set{Important: []notificationrules.Action{{Kind: notificationrules.KindWait,
		WaitSeconds: 300}, {Kind: notificationrules.KindMention}}}
	e.rules.sets[21] = notificationrules.Set{Important: []notificationrules.Action{{Kind: notificationrules.KindMention}}}
	e.rules.sets[22] = later
	play := func() []string { return lines(e.play(t, "warning", t0, PlayChain{Chain: chain, Route: routeInfra})) }
	diff(t, play(), []string{
		"+0 devops page 1 important people@petr in payments-critical",
		"+0 devops rule_action 1 important @petr mention in payments-critical",
		"+0 devops not_reached 1 important @petr no_account_link",
		"+5 devops rule_action 1 important @ivan mention in payments-critical",
	})
	e.rules.sets[21] = later
	diff(t, play(), []string{
		"+5 devops rule_action 1 important @petr mention in payments-critical",
		"+5 devops not_reached 1 important @petr no_account_link",
		"+5 devops rule_action 1 important @ivan mention in payments-critical",
	})
	calls := notificationrules.Set{Important: []notificationrules.Action{{Kind: notificationrules.KindCall,
		GatewayID: gatewayOne}}}
	e.rules.sets[21], e.rules.sets[22] = calls, calls
	asked := len(e.targets.asked)
	diff(t, play(), []string{
		"+0 devops skipped 1 important @petr call via Phone no_confirmed_contact",
		"+0 devops call 1 important @ivan call via Phone",
	})
	if len(e.targets.asked) != asked {
		t.Errorf("a step of calls read where Pages go: %v", e.targets.asked[asked:])
	}
	e.player.rules = nil
	diff(t, play(), nil)
}

// TestPlayMentionLines is C-42.FR-8. Only the first Mentions due at once share a line. Later Mentions are separate,
// even those due at the same moment. A rule beginning with a wait takes no room in the first reply.
func TestPlayMentionLines(t *testing.T) {
	e := newPlayEnv(t)
	chain := e.playable(1, "devops", false, people(21, 22))
	e.targets.answer = func(r groups.PageRequest) []groups.PageTarget {
		target := groups.PageTarget{DestinationID: 43, Linked: r.People}
		if len(r.People) > 1 {
			target.Omitted = r.People[1:]
		}
		return []groups.PageTarget{target}
	}
	play := func() []string { return lines(e.play(t, "warning", t0, PlayChain{Chain: chain, Route: routeInfra})) }
	diff(t, play(), []string{
		"+0 devops page 1 important people@petr@ivan in payments-critical",
		"+0 devops rule_action 1 important @petr mention in payments-critical",
		"+0 devops rule_action 1 important @ivan mention in payments-critical",
		"+0 devops not_reached 1 important @ivan not_delivered",
		"+5 devops rule_action 1 important @petr mention in payments-critical",
		"+5 devops rule_action 1 important @ivan mention in payments-critical",
	})
	e.rules.sets[21] = notificationrules.Set{Important: []notificationrules.Action{
		{Kind: notificationrules.KindWait, WaitSeconds: 300}, {Kind: notificationrules.KindMention}}}
	diff(t, play(), []string{
		"+0 devops page 1 important people@ivan in payments-critical",
		"+0 devops rule_action 1 important @ivan mention in payments-critical",
		"+5 devops rule_action 1 important @petr mention in payments-critical",
		"+5 devops rule_action 1 important @ivan mention in payments-critical",
	})
}

// TestPlayReadsOnce: a play reads the rule of a person for an importance, and the gateway of a call with its people,
// once, however many steps and chains ask for them again, since its snapshot does not change; another person or
// importance, or another gateway or people, is a read of its own.
func TestPlayReadsOnce(t *testing.T) {
	e := newPlayEnv(t)
	e.rules.sets[22] = notificationrules.Set{Normal: notificationrules.Defaults().Normal,
		Important: []notificationrules.Action{{Kind: notificationrules.KindMention},
			{Kind: notificationrules.KindCall, GatewayID: gatewayOne}}}
	one := e.playable(1, "one", false, people(22), wait(60), people(22), wait(60), page(schedMain))
	two := e.playable(2, "two", false, people(22), wait(60), gateway(31, call(22, 21)), gateway(31, call(22, 21)))
	p := e.play(t, "warning", t0, PlayChain{Chain: one, Route: routeInfra}, PlayChain{Chain: two, Route: routeInfra})
	calls := 0
	for _, m := range p.Moments {
		for _, x := range m.Entries {
			if x.Kind == PlayCall && x.Gateway != nil && x.Gateway.Name == "Phone" {
				calls++
			}
		}
	}
	// ivan's important rule and petr's normal one; the gateway of ivan's rule calls and of the call steps.
	if calls != 5 || e.rules.reads != 2 || e.calls.reads != 2 {
		t.Errorf("%d calls, %d reads of the rules, %d of the gateways:\n%s", calls, e.rules.reads, e.calls.reads,
			strings.Join(lines(p), "\n"))
	}
}

// TestPlayRepeats is C-32.FR-15 and C-42.FR-8: the passes of a repeat after its first are one entry with their count,
// a repeat nested in the first pass of another its own, and the steps of the folded passes count and take their time,
// so that the Alert Group would be Unclaimed after the last pass and the last wait.
func TestPlayRepeats(t *testing.T) {
	e := newPlayEnv(t)
	simple := e.playable(1, "simple", false, people(22), wait(60), repeat(1, 2), wait(300))
	nested := e.playable(2, "nested", false, people(22), repeat(1, 1), wait(60), repeat(1, 1))
	p := e.play(t, "warning", t0, PlayChain{Chain: simple, Route: routeInfra})
	diff(t, lines(p), []string{
		"+0 simple page 1 important people@ivan in payments-critical",
		"+0 simple rule_action 1 important @ivan mention in payments-critical",
		"+1 simple repeats 3 x2",
		"+5 simple rule_action 1 important @ivan mention in payments-critical",
	})
	if p.UnclaimedAt == nil || !p.UnclaimedAt.Equal(t0.Add(8*time.Minute)) || p.RepeatsWithoutEnd {
		t.Errorf("unclaimed %v, without end %v", p.UnclaimedAt, p.RepeatsWithoutEnd)
	}
	p = e.play(t, "warning", t0, PlayChain{Chain: nested, Route: routeInfra})
	diff(t, lines(p), []string{
		"+0 nested page 1 important people@ivan in payments-critical",
		"+0 nested rule_action 1 important @ivan mention in payments-critical",
		"+0 nested repeats 2 x1",
		"+1 nested repeats 4 x1",
		"+5 nested rule_action 1 important @ivan mention in payments-critical",
	})
	if p.UnclaimedAt == nil || !p.UnclaimedAt.Equal(t0.Add(2*time.Minute)) {
		t.Errorf("nested: unclaimed %v", p.UnclaimedAt)
	}
	// Both on one timeline: by time, then by chain name; Unclaimed once the last ran out.
	p = e.play(t, "warning", t0, PlayChain{Chain: simple, Route: routeInfra}, PlayChain{Chain: nested,
		Route: routeInfra})
	if got := lines(p); len(got) != 9 || got[0] != "+0 nested page 1 important people@ivan in payments-critical" ||
		got[3] != "+0 simple page 1 important people@ivan in payments-critical" {
		t.Errorf("both: %v", got)
	}
	if p.UnclaimedAt == nil || !p.UnclaimedAt.Equal(t0.Add(8*time.Minute)) {
		t.Errorf("both: unclaimed %v", p.UnclaimedAt)
	}
}

// TestPlayStepLimit is C-32.FR-15: repeats nested so that the run would make more than MaxStepsPerRun steps play until
// it, say that the chain repeats without end within the limit, and the Alert Group would be Unclaimed when the run
// reaches it, as the running engine runs it out there; a chain without steps runs out at once.
func TestPlayStepLimit(t *testing.T) {
	e := newPlayEnv(t)
	steps := []dbgen.SnapshotStepsRow{people(22), wait(60), repeat(1, 10), repeat(1, 10), repeat(1, 10)}
	chain := e.playable(1, "endless", false, steps...)
	p := e.play(t, "warning", t0, PlayChain{Chain: chain, Route: routeInfra})
	if !p.RepeatsWithoutEnd || p.UnclaimedAt == nil {
		t.Fatalf("without end %v, unclaimed %v", p.RepeatsWithoutEnd, p.UnclaimedAt)
	}
	// The engine: fired on time at each deadline, the run reaches the limit at the same time.
	e.source(1, 0, ConditionAny)
	e.start(t, groups.ChainStart{All: true})
	run := e.q.runs[0]
	for run.state == RunRunning {
		e.clock.Set(e.q.timers[run.id])
		e.fire(t, run.id)
	}
	if len(e.q.recorded) != MaxStepsPerRun || !run.endedAt.Time.Equal(*p.UnclaimedAt) {
		t.Errorf("the engine made %d steps and ran out at %v, the play at %v", len(e.q.recorded), run.endedAt.Time,
			*p.UnclaimedAt)
	}
	empty := e.playable(2, "empty", false)
	if p := e.play(t, "warning", t0, PlayChain{Chain: empty, Route: routeInfra}); len(p.Moments) != 0 ||
		p.UnclaimedAt == nil || !p.UnclaimedAt.Equal(t0) {
		t.Errorf("an empty chain: %+v", p)
	}
}

// ruleDB is the database of the Notification rules and their runs in memory, answering the generated queries of
// notificationrules by their names, so that the real notificationrules.Runs reads the rules of a play and starts and
// advances the rule runs of the engine in TestPlayDecidesAsTheEngine: the custom rules of the people, the
// Organization's default ones for any other, the rule runs with their timers, and the runs of the chains that the
// action of a rule run reads (LockRuleRun). reads counts the reads of a person's rules.
type ruleDB struct {
	sets   map[int64]notificationrules.Set
	runs   *fakeRuns
	rows   []*ruleRow
	timers map[int64]time.Time
	reads  int
}

// ruleRow is a row of notification_rule_runs: its Alert Group, its run, its person, the step and time that started
// it, its rule and where it is in it.
type ruleRow struct {
	id, group, run, user int64
	step                 int32
	importance           string
	actions              []byte
	position             int32
	state                string
	at                   time.Time
}

// queryName is the name of a generated query, from its first line "-- name: {Name} :{kind}".
func queryName(sql string) string {
	first, _, _ := strings.Cut(sql, "\n")
	name, _, _ := strings.Cut(strings.TrimPrefix(first, "-- name: "), " ")
	return name
}

func (d *ruleDB) row(id int64) *ruleRow {
	if id < 1 || int(id) > len(d.rows) {
		return nil
	}
	return d.rows[id-1]
}

func (d *ruleDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	switch name := queryName(sql); name {
	case "UpsertRuleTimer":
		d.timers[args[1].(int64)] = args[2].(time.Time)
	case "DeleteRuleTimers":
		for _, id := range args[1].([]int64) {
			delete(d.timers, id)
		}
	case "NotifyRuleTimers":
	case "SaveRuleRun":
		r := d.row(args[4].(int64))
		r.position, r.state = args[0].(int32), args[1].(string)
	default:
		return pgconn.CommandTag{}, fmt.Errorf("no statement %q in the rules' database", name)
	}
	return pgconn.CommandTag{}, nil
}

func (d *ruleDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	switch name := queryName(sql); name {
	case "GetRules":
		d.reads++
		set, ok := d.sets[args[1].(int64)]
		if !ok {
			return scannedRow{err: pgx.ErrNoRows}
		}
		normal, _ := json.Marshal(set.Normal)
		important, _ := json.Marshal(set.Important)
		return scannedRow{vals: []any{"custom", pgtype.Int8{}, normal, important, int64(1)}}
	case "GetOrganizationRules":
		return scannedRow{vals: []any{notificationrules.Defaults().JSON(), int64(1)}}
	case "InsertRuleRun":
		r := &ruleRow{id: int64(len(d.rows) + 1), group: args[1].(int64), run: args[2].(int64),
			step: args[3].(int32), user: args[4].(int64), importance: args[5].(string), actions: args[6].([]byte),
			position: args[7].(int32), state: args[8].(string), at: args[9].(time.Time)}
		d.rows = append(d.rows, r)
		return scannedRow{vals: []any{r.id}}
	case "GetRuleRunGroup":
		if r := d.row(args[1].(int64)); r != nil {
			return scannedRow{vals: []any{r.group}}
		}
		return scannedRow{err: pgx.ErrNoRows}
	case "LockRuleRun":
		r := d.row(args[1].(int64))
		if r == nil {
			return scannedRow{err: pgx.ErrNoRows}
		}
		run := d.runs.run(r.run)
		deadline, ok := d.timers[r.id]
		if !ok {
			deadline = time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		return scannedRow{vals: []any{r.id, r.group, r.run, r.step, r.user, r.importance, r.actions, r.position, r.state,
			run.state, run.ChainID.Int64, run.ChainName, run.Sources, run.OwningTeamID.Int64,
			d.runs.chains[run.ChainID.Int64].PublicID, int64(0), deadline}}
	default:
		return scannedRow{err: fmt.Errorf("no query %q in the rules' database", name)}
	}
}

func (d *ruleDB) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	if name := queryName(sql); name != "StopRuleRuns" {
		return nil, fmt.Errorf("no query %q in the rules' database", name)
	}
	var ids []int64
	for _, r := range d.rows {
		if r.group == args[2].(int64) && r.state == notificationrules.RunRunning {
			r.state = notificationrules.RunStopped
			ids = append(ids, r.id)
		}
	}
	return &idRows{ids: ids}, nil
}

// due is the rule run whose timer is due first, the lowest id first, and its deadline; 0 for none.
func (d *ruleDB) due() (int64, time.Time) {
	var id int64
	var at time.Time
	for _, k := range slices.Sorted(maps.Keys(d.timers)) {
		if t := d.timers[k]; id == 0 || t.Before(at) {
			id, at = k, t
		}
	}
	return id, at
}

// scannedRow is a row of the rules' database, or its error.
type scannedRow struct {
	vals []any
	err  error
}

func (s scannedRow) Scan(dest ...any) error {
	if s.err != nil {
		return s.err
	}
	for i, d := range dest {
		reflect.ValueOf(d).Elem().Set(reflect.ValueOf(s.vals[i]))
	}
	return nil
}

// idRows are the ids a statement of the rules' database returns.
type idRows struct {
	pgx.Rows
	ids []int64
	at  int
}

func (r *idRows) Next() bool { r.at++; return r.at <= len(r.ids) }

func (r *idRows) Scan(dest ...any) error {
	*dest[0].(*int64) = r.ids[r.at-1]
	return nil
}

func (r *idRows) Close() {}

func (r *idRows) Err() error { return nil }

// answeredTargets are where the engine's Pages go, what answer says for the request, as the play's targets answer.
type answeredTargets func(groups.PageRequest) []groups.PageTarget

func (a answeredTargets) PageTargets(_ context.Context, _ groups.DBTX, _ *groups.Group, r groups.PageRequest) (
	[]groups.PageTarget, error) {
	return a(r), nil
}

// queueingCalls are the Notification gateways of the plays as the engine's Pages call through them.
type queueingCalls struct{ *fakeCallTargets }

func (queueingCalls) Queue(context.Context, gateways.DBTX, gateways.PageCall) (int64, func(context.Context), error) {
	return 0, nil, nil
}

// line is an entry of TestPlayDecidesAsTheEngine at the offset from the start, of the step: its words that are not
// empty.
func line(offset time.Duration, step int, words ...string) string {
	return strings.Join(append([]string{"+" + strconv.Itoa(int(offset.Minutes())), strconv.Itoa(step)},
		slices.DeleteFunc(words, func(w string) bool { return w == "" })...), " ")
}

// playedLines are what a play shows, an entry a line: the skips, with their person; each Page with whom it names; each
// Mention of a rule and the person it would not reach; each call; each webhook; each folded repeat with its passes.
func playedLines(p Play) []string {
	var out []string
	for _, m := range p.Moments {
		for _, x := range m.Entries {
			who := ""
			if x.Person != nil {
				who = "@" + x.Person.Login
			}
			switch x.Kind {
			case PlaySkipped:
				out = append(out, line(m.Offset, x.Step, "skipped", x.Reason, who))
			case PlayPage:
				whom := ""
				switch t := x.Target; {
				case t.Team != nil:
					whom = "team(" + t.Team.PublicID + ")"
				case t.Everyone != "":
					whom = "everyone(" + t.Everyone + ")"
				default:
					for _, u := range t.People {
						whom += "@" + u.Login
					}
				}
				out = append(out, line(m.Offset, x.Step, "page", x.Importance, whom))
			case PlayRuleAction:
				out = append(out, line(m.Offset, x.Step, x.Action, x.Importance, who))
			case PlayNotReached:
				out = append(out, line(m.Offset, x.Step, "not_reached", x.Importance, who, x.Reason))
			case PlayCall:
				out = append(out, line(m.Offset, x.Step, "call", x.Importance, who, "via", x.Gateway.Name))
			case PlayWebhook:
				out = append(out, line(m.Offset, x.Step, "webhook", x.Destinations[0].PublicID))
			case PlayRepeats:
				out = append(out, line(m.Offset, x.Step, "repeats", "x"+strconv.Itoa(x.Count)))
			}
		}
	}
	slices.Sort(out)
	return out
}

// engineLines run the chain 1 of e from its start on the running engine, with its sources as e.q.sources lists them —
// in the order of ListChainSources —, its Pages, the real runs of the Notification rules over db and where Pages go as
// answer says, every timer — of the run and of the rule runs — fired at its deadline until none is left, and are what
// it made as playedLines say what a play shows: the skips; each Page; each Mention, with the person the dispatcher
// would record not reached (groups.MentionOutcome over the targets of the Page); each call; each webhook. The steps of
// the passes of a repeat after its first, which a play folds, are left out with what their rule runs make, and their
// passes counted at the repeat, a repeat still folding when the run reaches MaxStepsPerRun with the passes it made;
// each repeat of the chains compared goes back over a wait, so that a step of a folded pass has a time of its own.
func engineLines(t *testing.T, e *playEnv, answer answeredTargets, db *ruleDB, start time.Time) ([]string, *fakeRun) {
	t.Helper()
	rules := notificationrules.New(notificationrules.Config{OrgID: orgID}).Runs(notificationrules.RunsConfig{
		Business: e.clock, TimersChannel: groups.TimersChannel})
	pages := NewPages(PagesConfig{OnCalls: e.onCalls, Rules: rules, Targets: answer,
		Calls: queueingCalls{e.calls}, Business: e.clock})
	e.runs.pages = pages
	if _, err := e.runs.Start(t.Context(), db, e.g, groups.ChainStart{All: true, At: e.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	run := e.q.runs[0]
	type firing struct {
		at       time.Time
		rule     int64
		progress []groups.ChainProgress
	}
	var firings []firing
	for {
		at, rule := time.Time{}, int64(0)
		if run.state == RunRunning {
			at = e.q.timers[run.id]
		}
		if id, due := db.due(); id != 0 && (at.IsZero() || due.Before(at)) {
			at, rule = due, id
		}
		if at.IsZero() {
			break
		}
		e.clock.Set(at)
		before := len(e.groups.progress)
		var after func(context.Context)
		var err error
		if rule == 0 {
			after, err = e.runs.FireStep(t.Context(), db, run.id, at)
		} else {
			after, err = pages.FireRule(t.Context(), e.groups, db, rule, at)
		}
		if err != nil || (rule != 0 && after == nil) {
			t.Fatalf("the timer of run %d, rule run %d: %v", run.id, rule, err)
		}
		if after != nil {
			after(t.Context())
		}
		firings = append(firings, firing{at: at, rule: rule, progress: e.groups.progress[before:]})
	}
	type stepAt struct {
		step int
		at   int64
	}
	decided := map[stepAt]bool{}
	var out []string
	folding, passes, from := int32(0), 0, time.Time{}
	for i, st := range e.q.recorded {
		if st.Kind != KindRepeat {
			if folding == 0 && st.Kind != KindWait {
				decided[stepAt{int(st.Number), st.At.UnixNano()}] = true
			}
			continue
		}
		back := i+1 < len(e.q.recorded) && e.q.recorded[i+1].Number <= st.Number
		switch {
		case folding == 0 && back:
			folding, passes, from = st.Number, 1, st.At
		case folding == st.Number && back:
			passes++
		case folding == st.Number:
			out = append(out, line(from.Sub(start), int(folding), "repeats", "x"+strconv.Itoa(passes)))
			folding = 0
		}
	}
	if folding != 0 {
		out = append(out, line(from.Sub(start), int(folding), "repeats", "x"+strconv.Itoa(passes)))
	}
	login := func(id int64) string { return "@" + e.q.people[id].Login }
	for _, f := range firings {
		origin := func(step int) bool { return decided[stepAt{step, f.at.UnixNano()}] }
		if f.rule != 0 {
			r := db.row(f.rule)
			origin = func(int) bool { return decided[stepAt{int(r.step), r.at.UnixNano()}] }
		}
		at := f.at.Sub(start)
		for _, p := range f.progress {
			for _, s := range p.Skips {
				if !origin(s.Step) {
					continue
				}
				who := ""
				if s.Person != nil {
					who = login(s.Person.ID)
				}
				out = append(out, line(at, s.Step, "skipped", s.Reason, who))
			}
			for _, pg := range p.Pages {
				if !origin(pg.Step) {
					continue
				}
				switch {
				case pg.Call != nil:
					out = append(out, line(at, pg.Step, "call", pg.Importance, login(pg.People[0]), "via",
						pg.Call.Gateway.Name))
				case pg.Team != 0:
					team, _ := e.store.teamByID(pg.Team)
					out = append(out, line(at, pg.Step, "page", pg.Importance, "team("+team.publicID+")"))
				case pg.Everyone != "":
					out = append(out, line(at, pg.Step, "page", pg.Importance, "everyone("+pg.Everyone+")"))
				default:
					if pg.RuleRun == 0 {
						whom := ""
						for _, u := range pg.People {
							whom += login(u)
						}
						out = append(out, line(at, pg.Step, "page", pg.Importance, whom))
					}
					targets := answer(groups.PageRequest{Sources: pg.Sources, People: pg.People})
					for _, u := range pg.People {
						out = append(out, line(at, pg.Step, ActionMention, pg.Importance, login(u)))
						if outcome, reason := groups.MentionOutcome(u, targets); outcome == groups.PageNotDelivered {
							out = append(out, line(at, pg.Step, "not_reached", pg.Importance, login(u), reason))
						}
					}
				}
			}
			for _, w := range p.Webhooks {
				if origin(w.Step) {
					out = append(out, line(at, w.Step, "webhook", w.Destination.PublicID))
				}
			}
		}
	}
	slices.Sort(out)
	return out, run
}

// TestPlayDecidesAsTheEngine is C-42.FR-8 and FR-9: the running engine and the play take the same decisions of each
// step from the same functions — skipped and why (stepSkip), the people it may Page (pageable), whom a step for the
// Team Pages (teamOf), the calls and their skips (gatewaySkip, contactSkip), the actions of each person's rule at
// their own moments (notificationrules.Plan), whom a Mention would not reach (groups.MentionOutcome) and the passes of
// a repeat (repeatTo): a chain played and run over the same fakes, with the Pages, the rules, the gateways and where
// Pages go wired on both sides — the real runs of the Notification rules (notificationrules.Runs, Start and Advance)
// on the engine's side and the same rules read by EffectiveAt on the play's, over one rules' database — and every
// timer of the run and of the rule runs fired on time, shows the same skips, Pages, Mentions, calls and webhooks at the
// same moments, entry by entry, the passes of a repeat after its first folded with their count, repeats nested and up
// to MaxStepsPerRun included, and runs out when the Alert Group would be Unclaimed. A step whose people's rules Mention
// nobody at once makes no Page then, on both sides. A step "Page the whole Team" of a chain with no owning Team that two
// Teams name Pages the first of them in the order of ListChainSources, whatever order the plays name them in.
func TestPlayDecidesAsTheEngine(t *testing.T) {
	// Where Pages go, on both sides: payments-critical, where everyone but petr has an Account link, for people, the
	// owning Team payments, the Team beta and everyone; nowhere for the Teams devops and alpha.
	answer := answeredTargets(func(r groups.PageRequest) []groups.PageTarget {
		if r.Team == 2 || r.Team == teamAlpha {
			return nil
		}
		x := groups.PageTarget{DestinationID: 43, Type: "mattermost", Source: groups.PageSourceRoute}
		for _, u := range r.People {
			if u != 21 {
				x.Linked = append(x.Linked, u)
			}
		}
		return []groups.PageTarget{x}
	})
	devops := team()
	devops.TeamID = pgtype.Int8{Int64: 2, Valid: true}
	byRoute := []PlayChain{{Route: routeInfra}}
	for _, c := range []struct {
		name  string
		level organization.SeverityLevel
		at    time.Time
		steps []dbgen.SnapshotStepsRow
		rules map[int64]notificationrules.Set
		want  []string
		// owned is whether the chain has the owning Team payments, sources the Teams whose naming runs it in the
		// order of ListChainSources, none for its Route, and plays the plays of the play.
		owned   bool
		sources []int64
		plays   []PlayChain
	}{
		{"skips and waits", organization.SeverityWarning, t0, []dbgen.SnapshotStepsRow{critical(people(22)),
			workingHours(people(21)), wait(600), page(schedMain), people(23, 24, 22), wait(900), webhookStep(41),
			webhookStep(42), page(schedSecond)}, nil, nil, true, nil, byRoute},
		{"in the Working hours, critical", organization.SeverityCritical, t0.Add(-time.Hour),
			[]dbgen.SnapshotStepsRow{critical(people(22)), workingHours(people(21)), wait(60), webhookStep(45)}, nil,
			nil, true, nil, byRoute},
		{"outside them, on Saturday", organization.SeverityCritical, t0.Add(5 * 24 * time.Hour),
			[]dbgen.SnapshotStepsRow{workingHours(people(21)), wait(3600), workingHours(webhookStep(41))}, nil, nil,
			true, nil, byRoute},
		{"rules, calls, the Team and a repeat", organization.SeverityCritical, t0, []dbgen.SnapshotStepsRow{
			page(schedMain), people(21, 22, 23), wait(300), gateway(31, call(22, 21)), gateway(32, call(22)), team(),
			devops, everyone("here"), wait(600), repeat(1, 2), webhookStep(41)},
			map[int64]notificationrules.Set{
				22: {Normal: []notificationrules.Action{{Kind: notificationrules.KindMention},
					{Kind: notificationrules.KindWait, WaitSeconds: 300}, {Kind: notificationrules.KindMention}},
					Important: []notificationrules.Action{{Kind: notificationrules.KindWait, WaitSeconds: 120},
						{Kind: notificationrules.KindMention}, {Kind: notificationrules.KindCall, GatewayID: gatewayOne}}},
				21: {Normal: notificationrules.Defaults().Normal, Important: []notificationrules.Action{
					{Kind: notificationrules.KindMention}, {Kind: notificationrules.KindCall, GatewayID: gatewayTwo}}},
			},
			[]string{
				"+0 1 mention normal @ivan",
				"+0 1 page normal @ivan",
				"+0 2 mention important @petr",
				"+0 2 not_reached important @petr no_account_link",
				"+0 2 page important @petr",
				"+0 2 skipped gateway_deleted @petr",
				"+0 2 skipped viewer @vic",
				"+15 10 repeats x2",
				"+2 2 call important @ivan via Phone",
				"+2 2 mention important @ivan",
				"+45 11 webhook " + destHook,
				"+5 1 mention normal @ivan",
				"+5 4 call @ivan via Phone",
				"+5 4 skipped no_confirmed_contact @petr",
				"+5 5 skipped gateway_deleted",
				"+5 6 page team(" + teamPay + ")",
				"+5 7 skipped no_mention_possible",
				"+5 8 page everyone(here)",
			}, true, nil, byRoute},
		// A repeat nested in the pass of another, each going back over a wait: the passes of each after its first
		// folded, the inner one's passes inside the outer one's folded with them.
		{"nested repeats", organization.SeverityCritical, t0, []dbgen.SnapshotStepsRow{people(22), wait(60),
			repeat(1, 1), wait(120), repeat(1, 2), webhookStep(41)}, nil, []string{
			"+0 1 page important @ivan",
			"+0 1 mention important @ivan",
			"+1 3 repeats x1",
			"+4 5 repeats x2",
			"+5 1 mention important @ivan",
			"+12 6 webhook " + destHook,
		}, true, nil, byRoute},
		// Repeats nested three deep run until MaxStepsPerRun: the outermost one is still folding when the run reaches
		// it, with the passes it made by then.
		{"the step limit", organization.SeverityWarning, t0, []dbgen.SnapshotStepsRow{people(22), wait(60),
			repeat(1, 10), repeat(1, 10), repeat(1, 10)}, nil, []string{
			"+0 1 page important @ivan",
			"+0 1 mention important @ivan",
			"+1 3 repeats x10",
			"+11 4 repeats x10",
			"+121 5 repeats x10",
			"+5 1 mention important @ivan",
		}, true, nil, byRoute},
		// A chain with no owning Team that the Teams alpha and beta both name: ListChainSources gives its run beta (4)
		// before alpha (9), so its step "Page the whole Team" Pages beta, though the plays name alpha first.
		{"two Teams", organization.SeverityWarning, t0, []dbgen.SnapshotStepsRow{team(), wait(60)}, nil, []string{
			"+0 1 page team(" + teamBetaID + ")",
		}, false, []int64{teamBeta, teamAlpha}, []PlayChain{{Team: teamAlphaID}, {Team: teamBetaID}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newPlayEnv(t)
			e.clock.Set(c.at)
			e.g.Severity = c.level
			e.onCalls.onCall[schedMain], e.onCalls.onCall[schedSecond] = 22, 0
			e.targets.answer = answer
			e.store.teams = append(e.store.teams, fakeTeam{id: teamAlpha, publicID: teamAlphaID, name: "alpha",
				slug: "alpha"}, fakeTeam{id: teamBeta, publicID: teamBetaID, name: "beta", slug: "beta"})
			// Both sides read the same rules through the real notificationrules.Runs.
			db := &ruleDB{sets: c.rules, runs: e.q, timers: map[int64]time.Time{}}
			e.player.rules = notificationrules.New(notificationrules.Config{OrgID: orgID}).Runs(
				notificationrules.RunsConfig{Business: e.clock})
			e.player.read = func(_ context.Context, f func(DBTX, playQueries) error) error {
				return f(db, e.pq)
			}
			chain := e.playable(1, "payments", c.owned, c.steps...)
			plays := slices.Clone(c.plays)
			for i := range plays {
				plays[i].Chain = chain
			}
			for _, id := range c.sources {
				e.store.teamRefs = append(e.store.teamRefs, fakeTeamRef{chain: 1, team: id, condition: ConditionAny})
				e.source(1, id, ConditionAny)
			}
			if len(c.sources) == 0 {
				e.source(1, 0, ConditionAny)
			}
			p := e.play(t, string(c.level), c.at, plays...)
			played := playedLines(p)
			engine, run := engineLines(t, e, answer, db, c.at)
			if len(engine) == 0 {
				t.Fatalf("the engine made %v", engine)
			}
			t.Logf("the engine and the play:\n%s", strings.Join(engine, "\n"))
			diff(t, played, engine)
			if c.want != nil {
				diff(t, played, slices.Sorted(slices.Values(c.want)))
			}
			if !run.endedAt.Time.Equal(*p.UnclaimedAt) {
				t.Errorf("ran out at %v, the play at %v", run.endedAt.Time, *p.UnclaimedAt)
			}
		})
	}
}

// TestPlayRefusals is C-42.FR-8: a play of a chain that does not exist, or that its Route or Team does not name, is
// unknown_id at its pointer; one without a Route and a Team, or with both, required or unsupported; one chain named
// twice from one origin, or from two Routes, duplicate; and one chain from a Route and a Team is one run of both
// (P-70), Paging in the Destinations of both.
func TestPlayRefusals(t *testing.T) {
	e := newPlayEnv(t)
	chain := e.playable(1, "devops", false, people(22))
	e.store.teamRefs = append(e.store.teamRefs, fakeTeamRef{chain: 1, team: 2, condition: ConditionAny})
	e.store.routeRefs = append(e.store.routeRefs, fakeRouteRef{chain: 1, route: 3, publicID: routeOther,
		name: "Other", condition: ConditionAny})
	for _, c := range []struct {
		plays   []PlayChain
		pointer string
		code    string
	}{
		{[]PlayChain{{Chain: "nope", Route: routeInfra}}, "/plays/0/chain_id", CodeUnknownID},
		{[]PlayChain{{Chain: "EC000000000099", Route: routeInfra}}, "/plays/0/chain_id", CodeUnknownID},
		{[]PlayChain{{Chain: chain}}, "/plays/0/route_id", CodeRequired},
		{[]PlayChain{{Chain: chain, Route: routeInfra, Team: teamDev}}, "/plays/0/team_id", CodeUnsupported},
		{[]PlayChain{{Chain: chain, Route: "RT0000000000ZZ"}}, "/plays/0/route_id", CodeUnknownID},
		{[]PlayChain{{Chain: chain, Route: "not a route"}}, "/plays/0/route_id", CodeUnknownID},
		{[]PlayChain{{Chain: chain, Team: teamPay}}, "/plays/0/team_id", CodeUnknownID},
		{[]PlayChain{{Chain: chain, Route: routeInfra}, {Chain: chain, Route: routeInfra}}, "/plays/1/chain_id",
			CodeDuplicate},
		{[]PlayChain{{Chain: chain, Route: routeInfra}, {Chain: chain, Route: routeOther}}, "/plays/1/route_id",
			CodeDuplicate},
		{[]PlayChain{{Chain: chain, Team: teamDev}, {Chain: chain, Team: teamDev}}, "/plays/1/chain_id",
			CodeDuplicate},
	} {
		_, err := e.player.Play(t.Context(), PlayInput{Plays: c.plays, Level: "warning", Start: t0})
		if f := fieldError(t, err); f.Pointer != c.pointer || f.Code != c.code {
			t.Errorf("%+v: %s %s", c.plays, f.Pointer, f.Code)
		}
	}
	// Named Team first, the sources are the Route's, then the Team's, as ListChainSources gives them to a run.
	p := e.play(t, "warning", t0, PlayChain{Chain: chain, Team: teamDev}, PlayChain{Chain: chain, Route: routeInfra})
	if got := lines(p); len(got) != 3 || !slices.Equal(e.targets.asked, []string{"route 2 teams [2] warning [route0 team2]"}) {
		t.Errorf("a chain of a Team and the Route: %v %v", got, e.targets.asked)
	}
	if p := e.play(t, "warning", t0); len(p.Moments) != 0 || p.UnclaimedAt != nil {
		t.Errorf("no play: %+v", p)
	}
	// Without a start, the business clock's now; the clock does not move.
	e.clock.Set(t0.Add(time.Hour))
	p, err := e.player.Play(t.Context(), PlayInput{Level: "warning",
		Plays: []PlayChain{{Chain: chain, Route: routeInfra}}})
	if err != nil || !p.Start.Equal(t0.Add(time.Hour)) || !p.Moments[0].At.Equal(p.Start) ||
		!e.clock.Now().Equal(t0.Add(time.Hour)) {
		t.Errorf("the default start: %+v %v", p, err)
	}
}

// TestPlayFailures: a read that fails fails the play.
func TestPlayFailures(t *testing.T) {
	errBoom := errors.New("boom")
	e := newPlayEnv(t)
	e.onCalls.onCall[schedMain] = 22
	chain := e.playable(1, "devops", false, page(schedMain), gateway(31, call(22)), everyone("here"),
		webhookStep(41), workingHours(people(22)))
	e.store.teamRefs = append(e.store.teamRefs, fakeTeamRef{chain: 1, team: 2, condition: ConditionAny})
	e.rules.sets[22] = notificationrules.Set{Normal: []notificationrules.Action{{Kind: notificationrules.KindCall,
		GatewayID: gatewayOne}}}
	run := func(plays ...PlayChain) error {
		_, err := e.player.Play(t.Context(), PlayInput{Plays: plays, Level: "warning", Start: t0, Route: routeOther})
		return err
	}
	infra := PlayChain{Chain: chain, Route: routeInfra}
	for _, name := range []string{"GetChain", "ListRouteReferrers", "ListSteps", "GetWorkingHours"} {
		e.store.fail[name] = errBoom
		if err := run(infra); !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", name, err)
		}
		delete(e.store.fail, name)
	}
	for _, name := range []string{"ListTeamReferrers", "GetPlayRouteID"} {
		e.store.fail[name] = errBoom
		if err := run(PlayChain{Chain: chain, Team: teamDev}); !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", name, err)
		}
		delete(e.store.fail, name)
	}
	for _, name := range []string{"SnapshotSteps", "ListPeopleStates", "GetStepDestination"} {
		e.q.fail[name] = errBoom
		if err := run(infra); !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", name, err)
		}
		delete(e.q.fail, name)
	}
	for name, set := range map[string]func(error){
		"targets": func(err error) { e.targets.err = err },
		"rules":   func(err error) { e.rules.err = err },
		"calls":   func(err error) { e.calls.err = err },
		"on-call": func(err error) { e.named.err = err },
	} {
		set(errBoom)
		if err := run(infra); !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", name, err)
		}
		set(nil)
	}
	e.player.onCalls, e.player.calls, e.player.targets, e.player.rules = nil, nil, nil, nil
	if err := run(infra); err != nil {
		t.Errorf("without the reads beyond the chains: %v", err)
	}
}

// fakeBeginner begins the transactions of plays over a fake connection that records its statements.
type fakeBeginner struct {
	statements []string
	rolledBack int
	failBegin  error
	failExec   error
}

func (b *fakeBeginner) Begin(context.Context) (pgx.Tx, error) {
	if b.failBegin != nil {
		return nil, b.failBegin
	}
	return &fakeTx{b: b}, nil
}

type fakeTx struct {
	pgx.Tx
	b *fakeBeginner
}

func (t *fakeTx) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	t.b.statements = append(t.b.statements, sql)
	return pgconn.CommandTag{}, t.b.failExec
}

func (t *fakeTx) Rollback(context.Context) error {
	t.b.rolledBack++
	return nil
}

// TestPlayReadOnly is C-42.FR-9: a play runs in a transaction made read-only and REPEATABLE READ, one snapshot for all
// its reads, by its first statement and rolled back, whatever it read; a transaction that cannot begin or be made
// read-only fails the play before any read.
func TestPlayReadOnly(t *testing.T) {
	b := &fakeBeginner{}
	read := readOnlyOn(b)
	called := false
	if err := read(t.Context(), func(DBTX, playQueries) error { called = true; return nil }); err != nil || !called ||
		!slices.Equal(b.statements, []string{"SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY"}) ||
		b.rolledBack != 1 {
		t.Errorf("%v %v %v %d", err, called, b.statements, b.rolledBack)
	}
	errBoom := errors.New("boom")
	b.failExec = errBoom
	if err := read(t.Context(), func(DBTX, playQueries) error { t.Error("read"); return nil }); !errors.Is(err,
		errBoom) || b.rolledBack != 2 {
		t.Errorf("read-only refused: %v", err)
	}
	b.failBegin = errBoom
	if err := read(t.Context(), func(DBTX, playQueries) error { t.Error("read"); return nil }); !errors.Is(err,
		errBoom) {
		t.Errorf("no transaction: %v", err)
	}
	s, _ := newService(t)
	if p := s.Player(PlayerConfig{DB: b}); p.read == nil || p.s != s {
		t.Error("the player has no read")
	}
}

// offered adds a row of ListPlayOffers of the Destination payments-critical: the chain, by public_id and name, named
// by its origin, the Route or the Team by public_id and name, with the condition.
func (e *playEnv) offered(kind, origin, originName, chain, chainName, condition string) {
	e.pq.offers.rows[destMM] = append(e.pq.offers.rows[destMM], dbgen.ListPlayOffersRow{Kind: kind,
		OriginPublicID: origin, OriginName: originName, ChainPublicID: chain, ChainName: chainName,
		SeverityCondition: condition})
}

// offers are the offers of payments-critical at the level with the source's Route route, one a line: "{chain}
// {origin kind} {origin name} in {Destinations}".
func (e *playEnv) offers(t *testing.T, level, route string) []string {
	t.Helper()
	offers, err := e.player.Offers(t.Context(), OffersInput{Destination: destMM, Level: level, Route: route})
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, o := range offers.Items {
		var names []string
		for _, d := range o.Destinations {
			names = append(names, d.Name)
		}
		out = append(out, o.Chain.Name+" "+o.Origin.Kind+" "+o.Origin.Name+" in "+strings.Join(names, ","))
	}
	return out
}

// TestPlayOffers is C-42.FR-7: the chains offered for the Destination payments-critical are those of ListPlayOffers —
// asked with the Destination and the source's Route, which decides whether the Teams' chains would run — whose
// condition the level meets and whose Pages by Mention the play would make in the Destination, each with every
// Destination of its Pages: the Route's chain in the Route's, the Team's in the Team's, a chain for the Team devops
// where its Connection can mention it. A chain that only calls through a gateway, sends to a webhook and waits is not
// offered, nor one whose Pages go only to another Destination, one for a Team that no Destination can mention, one for
// critical only at warning, or one named for any level whose only Paging step is for critical, at warning, since the
// play would skip that step. Each kind of Page of a chain is asked once, in one read-only transaction that writes
// nothing; an unknown Destination, or one no chain Pages in, has no offer.
func TestPlayOffers(t *testing.T) {
	e := newPlayEnv(t)
	e.targets.routes = true
	devops := e.playable(1, "devops", false, page(schedMain), wait(600), people(22), important(page(schedMain)))
	payments := e.playable(2, "payments", true, workingHours(page(schedMain)))
	e.store.teamRefs = append(e.store.teamRefs, fakeTeamRef{chain: 2, team: 1, condition: ConditionAny})
	phone := e.playable(3, "phone", false, gateway(31, call(22)), webhookStep(41), wait(60), repeat(1, 1))
	elsewhere := e.playable(4, "elsewhere", false, people(22))
	e.store.routeRefs = append(e.store.routeRefs, fakeRouteRef{chain: 4, route: 3, publicID: routeOther,
		name: "Other", condition: ConditionAny})
	devopsTeam, paymentsTeam := team(), team()
	devopsTeam.TeamID, paymentsTeam.TeamID = pgtype.Int8{Int64: 2, Valid: true}, pgtype.Int8{Int64: 1, Valid: true}
	forDevops := e.playable(5, "for devops", false, devopsTeam, wait(60), devopsTeam)
	forPayments := e.playable(6, "for payments", false, paymentsTeam, team())
	night := e.playable(7, "night", false, people(22))
	criticalSteps := e.playable(8, "critical steps", false, wait(60), critical(people(22)), critical(team()))
	e.offered(OriginRoute, routeInfra, "Infrastructure", devops, "devops", ConditionAny)
	e.offered(OriginRoute, routeOther, "Other", elsewhere, "elsewhere", ConditionAny)
	e.offered(OriginRoute, routeInfra, "Infrastructure", forDevops, "for devops", ConditionAny)
	e.offered(OriginRoute, routeInfra, "Infrastructure", forPayments, "for payments", ConditionAny)
	e.offered(OriginRoute, routeInfra, "Infrastructure", night, "night", ConditionCritical)
	e.offered(OriginRoute, routeInfra, "Infrastructure", criticalSteps, "critical steps", ConditionAny)
	e.offered(OriginTeam, teamPay, "payments", payments, "payments", ConditionAny)
	e.offered(OriginRoute, routeInfra, "Infrastructure", phone, "phone", ConditionAny)

	diff(t, e.offers(t, "warning", routeInfra), []string{
		"devops route Infrastructure in payments-critical",
		"for devops route Infrastructure in payments-critical",
		"payments team payments in payments-critical",
	})
	if want := []string{"route 2 teams [] warning [route0]", "route 3 teams [] warning [route0]",
		"route 2 teams [] warning [route0]", "route 2 teams [] warning [route0]",
		"route 2 teams [1] warning [team1]"}; !slices.Equal(e.targets.asked, want) {
		t.Errorf("targets asked %v", e.targets.asked)
	}
	if want := []dbgen.ListPlayOffersParams{{OrgID: orgID, Destination: destMM, Route: routeInfra}}; !slices.Equal(
		e.pq.offers.asked, want) {
		t.Errorf("offers asked %+v", e.pq.offers.asked)
	}
	if e.reads != 1 || len(e.q.runs) != 0 || len(e.q.timers) != 0 || len(e.store.audit) != 0 || len(e.store.hints) != 0 {
		t.Errorf("reads %d, runs %d, timers %d, audit %d", e.reads, len(e.q.runs), len(e.q.timers), len(e.store.audit))
	}
	// For critical the chain for critical only, and the chain whose Paging steps are for critical only, are offered
	// too; a Route that is not one is asked as none.
	diff(t, e.offers(t, "critical", "not a route"), []string{
		"devops route Infrastructure in payments-critical",
		"for devops route Infrastructure in payments-critical",
		"night route Infrastructure in payments-critical",
		"critical steps route Infrastructure in payments-critical",
		"payments team payments in payments-critical",
	})
	if got := e.pq.offers.asked[1]; got.Route != "" {
		t.Errorf("asked with the Route %q", got.Route)
	}
	// A Destination that is not one, or that no chain Pages in, has none.
	e.pq.offers.asked = nil
	for _, d := range []string{"nope", destTG} {
		got, err := e.player.Offers(t.Context(), OffersInput{Destination: d, Level: "warning"})
		if err != nil || got.Items == nil || len(got.Items) != 0 {
			t.Errorf("%s: %v %v", d, got, err)
		}
	}
	if len(e.pq.offers.asked) != 1 || e.pq.offers.asked[0].Destination != destTG {
		t.Errorf("offers asked %+v", e.pq.offers.asked)
	}
}

// TestPlayOfferMentions checks the reachable steps and the actual rules of named people. A later Mention
// counts even when the first action is a wait. An unreachable step and a rule of only calls do not count.
func TestPlayOfferMentions(t *testing.T) {
	e := newPlayEnv(t)
	one := e.playable(1, "one", false, people(22))
	two := e.playable(2, "two", false, wait(60), wait(60), repeat(1, 10), repeat(1, 10), repeat(1, 10), people(21))
	e.offered(OriginRoute, routeInfra, "Infrastructure", one, "one", ConditionAny)
	e.offered(OriginRoute, routeInfra, "Infrastructure", two, "two", ConditionAny)
	e.rules.sets[22] = notificationrules.Set{Important: []notificationrules.Action{
		{Kind: notificationrules.KindCall, GatewayID: gatewayOne}}}
	diff(t, e.offers(t, "warning", routeInfra), nil)
	e.rules.sets[22] = notificationrules.Set{Important: []notificationrules.Action{
		{Kind: notificationrules.KindWait, WaitSeconds: 300}, {Kind: notificationrules.KindMention}}}
	diff(t, e.offers(t, "warning", routeInfra), []string{"one route Infrastructure in payments-critical"})
	delete(e.q.people, 22)
	diff(t, e.offers(t, "warning", routeInfra), nil)
}

// TestPlayAll is C-42.FR-8 and C-42.AC-6: a play without chains plays every offer of its Destination, read in the
// transaction of the play, on one timeline whose entries are ordered by moment and then by chain name, each named with
// its chain, the Alert Group Unclaimed once the last chain ran out: from a Saturday 03:00 the Route's chain devops
// Pages ivan, the On-call, at once and calls him at +10 min, and the Team's chain payments skips its step limited to
// Working hours and Pages petr, who has no Account link, at +10 min, the chains run out at +25 min. A Destination with
// no offer plays nothing; with chains named, only those are played.
func TestPlayAll(t *testing.T) {
	e := newPlayEnv(t)
	e.onCalls.onCall[schedMain] = 22
	devops := e.playable(1, "devops", false, page(schedMain), wait(600), important(page(schedMain)), wait(900))
	payments := e.playable(2, "payments", true, workingHours(page(schedMain)), wait(600), important(people(21)))
	e.store.teamRefs = append(e.store.teamRefs, fakeTeamRef{chain: 2, team: 1, condition: ConditionAny})
	e.rules.sets[22] = notificationrules.Set{Normal: notificationrules.Defaults().Normal,
		Important: []notificationrules.Action{{Kind: notificationrules.KindCall, GatewayID: gatewayOne}}}
	e.offered(OriginRoute, routeInfra, "Infrastructure", devops, "devops", ConditionAny)
	e.offered(OriginTeam, teamPay, "payments", payments, "payments", ConditionAny)
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	saturday := time.Date(2026, 11, 28, 3, 0, 0, 0, berlin)
	p, err := e.player.Play(t.Context(), PlayInput{Level: "critical", Start: saturday, Route: routeInfra,
		Destination: destMM})
	if err != nil {
		t.Fatal(err)
	}
	diff(t, lines(p), []string{
		"+0 devops page 1 normal on_call(payments Main)@ivan in payments-critical",
		"+0 devops rule_action 1 normal @ivan mention in payments-critical",
		"+0 payments skipped 1 outside_working_hours",
		"+10 devops call 3 important @ivan call via Phone",
		"+10 payments page 3 important people@petr in payments-critical",
		"+10 payments rule_action 3 important @petr mention in payments-critical",
		"+10 payments not_reached 3 important @petr no_account_link",
		"+15 payments rule_action 3 important @petr mention in payments-critical",
		"+15 payments not_reached 3 important @petr no_account_link",
	})
	if p.UnclaimedAt == nil || !p.UnclaimedAt.Equal(saturday.Add(25*time.Minute)) || p.RepeatsWithoutEnd {
		t.Errorf("unclaimed %v", p.UnclaimedAt)
	}
	if e.reads != 1 || len(e.pq.offers.asked) != 1 || len(e.q.runs) != 0 || len(e.q.timers) != 0 ||
		len(e.store.audit) != 0 {
		t.Errorf("reads %d, offers asked %d, runs %d, timers %d, audit %d", e.reads, len(e.pq.offers.asked),
			len(e.q.runs), len(e.q.timers), len(e.store.audit))
	}
	// A Destination no chain Pages in plays nothing.
	p, err = e.player.Play(t.Context(), PlayInput{Level: "critical", Start: saturday, Destination: destTG})
	if err != nil || len(p.Moments) != 0 || p.UnclaimedAt != nil {
		t.Errorf("no offer: %+v %v", p, err)
	}
	// Chains named are played, and not the offers.
	e.pq.offers.asked = nil
	p = e.play(t, "critical", saturday, PlayChain{Chain: payments, Team: teamPay})
	if got := lines(p); len(got) != 6 || got[0] != "+0 payments skipped 1 outside_working_hours" ||
		len(e.pq.offers.asked) != 0 {
		t.Errorf("one chain named: %v, offers asked %d", got, len(e.pq.offers.asked))
	}
}

// TestPlayAllOneRoute: a chain that two Routes naming the Destination name is offered from each, and a play of every
// offer plays it once, as an Alert Group has one Route — from the source's Route where it is one of them, else from
// the first offered.
func TestPlayAllOneRoute(t *testing.T) {
	e := newPlayEnv(t)
	e.rules.sets[22] = notificationrules.Set{Important: []notificationrules.Action{{Kind: notificationrules.KindMention}}}
	shared := e.playable(3, "shared", false, people(22))
	e.store.routeRefs = append(e.store.routeRefs, fakeRouteRef{chain: 3, route: 3, publicID: routeOther,
		name: "Other", condition: ConditionAny})
	e.offered(OriginRoute, routeInfra, "Infrastructure", shared, "shared", ConditionAny)
	e.offered(OriginRoute, routeOther, "Other", shared, "shared", ConditionAny)
	diff(t, e.offers(t, "warning", routeOther), []string{
		"shared route Infrastructure in payments-critical",
		"shared route Other in payments-critical",
	})
	for route, want := range map[string]string{routeOther: "route 3", routeInfra: "route 2", "": "route 2"} {
		e.targets.asked = nil
		p, err := e.player.Play(t.Context(), PlayInput{Level: "warning", Start: t0, Route: route, Destination: destMM})
		if err != nil {
			t.Fatal(err)
		}
		if got := lines(p); len(got) != 2 || !strings.HasPrefix(e.targets.asked[len(e.targets.asked)-1], want+" ") {
			t.Errorf("the source's Route %q: %v, targets asked %v", route, got, e.targets.asked)
		}
	}
}

// TestPlayAllLimit: a play of every offer plays at most MaxPlays chains; more are too_long at /plays, and nothing is
// played.
func TestPlayAllLimit(t *testing.T) {
	e := newPlayEnv(t)
	e.rules.sets[22] = notificationrules.Set{Important: []notificationrules.Action{{Kind: notificationrules.KindMention}}}
	for i := range int64(MaxPlays + 1) {
		name := fmt.Sprintf("chain %02d", i)
		e.offered(OriginRoute, routeInfra, "Infrastructure", e.playable(100+i, name, false, people(22)), name,
			ConditionAny)
	}
	_, err := e.player.Play(t.Context(), PlayInput{Level: "warning", Start: t0, Destination: destMM})
	if f := fieldError(t, err); f.Pointer != "/plays" || f.Code != CodeTooLong {
		t.Errorf("%s %s", f.Pointer, f.Code)
	}
	e.pq.offers.rows[destMM] = e.pq.offers.rows[destMM][:MaxPlays]
	// The first chain also runs from the Team. Both origins count as one chain.
	e.store.teamRefs = append(e.store.teamRefs, fakeTeamRef{chain: 100, team: 1, condition: ConditionAny})
	e.offered(OriginTeam, teamPay, "payments", e.q.chains[100].PublicID, "chain 00", ConditionAny)
	p, err := e.player.Play(t.Context(), PlayInput{Level: "warning", Start: t0, Destination: destMM})
	if err != nil || len(p.Moments) != 1 || len(p.Moments[0].Entries) != 2*MaxPlays {
		t.Errorf("%d chains: %v", MaxPlays, err)
	}
}

// TestPlayOffersFailures: a read that fails fails the offers and a play of every offer; a chain that no longer exists,
// or that its origin no longer names, when it is resolved is not offered.
func TestPlayOffersFailures(t *testing.T) {
	errBoom := errors.New("boom")
	e := newPlayEnv(t)
	chain := e.playable(1, "devops", false, people(22))
	e.offered(OriginRoute, routeInfra, "Infrastructure", chain, "devops", ConditionAny)
	offers := func() error {
		_, err := e.player.Offers(t.Context(), OffersInput{Destination: destMM, Level: "warning", Route: routeInfra})
		return err
	}
	play := func() error {
		_, err := e.player.Play(t.Context(), PlayInput{Destination: destMM, Level: "warning", Start: t0})
		return err
	}
	for _, name := range []string{"ListPlayOffers", "GetChain", "ListRouteReferrers", "ListSteps"} {
		e.store.fail[name] = errBoom
		if err, again := offers(), play(); !errors.Is(err, errBoom) || !errors.Is(again, errBoom) {
			t.Errorf("%s: %v, %v", name, err, again)
		}
		delete(e.store.fail, name)
	}
	for _, name := range []string{"SnapshotSteps", "GetStepDestination", "ListPeopleStates"} {
		e.q.fail[name] = errBoom
		if err, again := offers(), play(); !errors.Is(err, errBoom) || !errors.Is(again, errBoom) {
			t.Errorf("%s: %v, %v", name, err, again)
		}
		delete(e.q.fail, name)
	}
	e.targets.err = errBoom
	if err, again := offers(), play(); !errors.Is(err, errBoom) || !errors.Is(again, errBoom) {
		t.Errorf("targets: %v, %v", err, again)
	}
	e.targets.err = nil
	e.rules.err = errBoom
	if err, again := offers(), play(); !errors.Is(err, errBoom) || !errors.Is(again, errBoom) {
		t.Errorf("rules: %v, %v", err, again)
	}
	e.rules.err = nil
	e.offered(OriginRoute, routeInfra, "Infrastructure", "EC000000000099", "gone", ConditionAny)
	e.offered(OriginTeam, teamDev, "devops", chain, "devops", ConditionAny)
	diff(t, e.offers(t, "warning", routeInfra), []string{"devops route Infrastructure in payments-critical"})
	read := e.player.read
	e.player.read = func(context.Context, func(DBTX, playQueries) error) error { return errBoom }
	if got, err := e.player.Offers(t.Context(), OffersInput{Destination: destMM}); !errors.Is(err, errBoom) ||
		got.Items != nil {
		t.Errorf("no transaction: %v %v", got, err)
	}
	e.player.read = read
	// Without where Pages go, no chain is offered.
	e.player.targets = nil
	diff(t, e.offers(t, "warning", routeInfra), []string{})
}

type markedPlayLinks struct {
	directLinks
	reason string
}

func (l *markedPlayLinks) DirectTarget(ctx context.Context, tx notificationrules.DBTX, user int64, link string, lock bool) (notificationrules.DirectTarget, error) {
	target, err := l.directLinks.DirectTarget(ctx, tx, user, link, lock)
	if link != "mm" {
		target.UnreachableReason = l.reason
	}
	return target, err
}

func TestPlayDirectMessages(t *testing.T) {
	e := newPlayEnv(t)
	chain := e.playable(1, "devops", false, people(21))
	links := &markedPlayLinks{}
	e.player.links = links
	direct := func(id string) notificationrules.Action {
		return notificationrules.Action{Kind: notificationrules.KindDirectMessage, AccountLinkID: id}
	}
	e.rules.sets[21] = notificationrules.Set{Important: []notificationrules.Action{direct("tg"),
		{Kind: notificationrules.KindWait, WaitSeconds: 180}, direct("mm"), direct("account_link_deleted"),
		direct("connection_deleted"), direct("direct_messages_disabled"), direct("bridge")}}
	in := PlayChain{Chain: chain, Route: routeInfra}
	p := e.play(t, "warning", t0, in)
	diff(t, lines(p), []string{
		"+0 devops direct_message 1 important @petr direct_message",
		"+3 devops direct_message 1 important @petr direct_message",
		"+3 devops skipped 1 important @petr direct_message account_link_deleted",
		"+3 devops skipped 1 important @petr direct_message connection_deleted",
		"+3 devops skipped 1 important @petr direct_message direct_messages_disabled",
		"+3 devops skipped 1 important @petr direct_message no_account_link",
	})
	if len(e.targets.asked) != 0 || p.Moments[0].Entries[0].Messenger != "telegram" ||
		p.Moments[1].Entries[0].Messenger != "mattermost" {
		t.Fatalf("unexpected direct-message play: %+v", p)
	}
	for _, reason := range []string{"bot_blocked", "account_unavailable", "direct_messages_not_accepted"} {
		links.reason = reason
		p = e.play(t, "warning", t0, in)
		entry := p.Moments[0].Entries[0]
		if entry.Kind != PlayDirectMessage || entry.Reason != "" || entry.DirectUnreachableReason != reason {
			t.Errorf("marked action %+v", entry)
		}
		for _, other := range p.Moments[1].Entries {
			if other.DirectUnreachableReason != "" {
				t.Errorf("other link or skip %+v", other)
			}
		}
	}
	links.err = errors.New("link read")
	if _, err := e.player.Play(t.Context(), PlayInput{Plays: []PlayChain{in}, Level: "warning", Start: t0}); !errors.Is(err, links.err) {
		t.Errorf("link error: %v", err)
	}
}

func TestPlayMixedDirectMessageOrder(t *testing.T) {
	e := newPlayEnv(t)
	chain := e.playable(1, "devops", false, people(21))
	e.player.links = &directLinks{}
	dm := notificationrules.Action{Kind: notificationrules.KindDirectMessage, AccountLinkID: "tg"}
	call := notificationrules.Action{Kind: notificationrules.KindCall, GatewayID: gatewayOne}
	mention := notificationrules.Action{Kind: notificationrules.KindMention}
	e.rules.sets[21] = notificationrules.Set{Important: []notificationrules.Action{dm, call, mention, dm,
		{Kind: notificationrules.KindWait, WaitSeconds: 60}, call, dm, mention}}
	p := e.play(t, "warning", t0, PlayChain{Chain: chain, Route: routeInfra})
	diff(t, lines(p), []string{
		"+0 devops direct_message 1 important @petr direct_message",
		"+0 devops skipped 1 important @petr call via Phone no_confirmed_contact",
		"+0 devops page 1 important people@petr in payments-critical",
		"+0 devops rule_action 1 important @petr mention in payments-critical",
		"+0 devops not_reached 1 important @petr no_account_link",
		"+0 devops direct_message 1 important @petr direct_message",
		"+1 devops skipped 1 important @petr call via Phone no_confirmed_contact",
		"+1 devops direct_message 1 important @petr direct_message",
		"+1 devops rule_action 1 important @petr mention in payments-critical",
		"+1 devops not_reached 1 important @petr no_account_link",
	})
}

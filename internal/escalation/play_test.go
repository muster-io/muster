// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package escalation

import (
	"context"
	"errors"
	"fmt"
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

// The Route of the fixtures that names the chains, and another one.
const (
	routeInfra = "RT0000000000RA"
	routeOther = "RT0000000000RB"
)

// playQ are the reads of a play over the fakes of the runs: the chains, the Routes and the Teams that name them, the
// Working hours and the Destinations of the store, and the steps and the people of the runs, which the running engine
// reads too.
type playQ struct {
	*fakeStore
	runs   *fakeRuns
	routes map[string]int64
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
// where everyone but petr has an Account link, for people, and for a Team only the Team devops (2) or everyone.
type fakePlayTargets struct {
	answer func(r groups.PageRequest) []groups.PageTarget
	asked  []string
	err    error
}

func (f *fakePlayTargets) PlayTargets(_ context.Context, _ groups.DBTX, routeID int64, teams []int64, level string,
	r groups.PageRequest) ([]groups.PageTarget, error) {
	var sources []string
	for _, s := range r.Sources {
		sources = append(sources, s.Kind+strconv.FormatInt(s.TeamID, 10))
	}
	f.asked = append(f.asked, fmt.Sprintf("route %d teams %v %s %v", routeID, teams, level, sources))
	if f.err != nil {
		return nil, f.err
	}
	if f.answer != nil {
		return f.answer(r), nil
	}
	if r.Team != 0 && r.Team != 2 {
		return nil, nil
	}
	t := groups.PageTarget{DestinationID: 43, Type: "mattermost", Source: groups.PageSourceRoute}
	for _, u := range r.People {
		if u != 21 {
			t.Linked = append(t.Linked, u)
		}
	}
	return []groups.PageTarget{t}, nil
}

// fakeRuleSets are the Notification rules of the people, the default ones for any other.
type fakeRuleSets struct {
	sets map[int64]notificationrules.Set
	err  error
}

func (f *fakeRuleSets) EffectiveAt(_ context.Context, _ notificationrules.DBTX, userID int64, importance string) (
	[]notificationrules.Action, error) {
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
// deleted Old (32).
type fakeCallTargets struct {
	gateways []fakeGateway
	err      error
}

func (f *fakeCallTargets) Target(_ context.Context, _ gateways.DBTX, id int64, publicID string, users []int64) (
	gateways.CallTarget, error) {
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
	e.pq = playQ{fakeStore: e.store, runs: e.q, routes: map[string]int64{routeInfra: 2, routeOther: 3}}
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
	e.store.chains = append(e.store.chains, dbgen.GetChainRow{ID: id, PublicID: c.PublicID, Name: name,
		OwningTeamID: c.OwningTeamID})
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

// TestPlayDecidesAsTheEngine is C-42.FR-8 and FR-9: the running engine and the play take the same decisions of each
// step — skipped and why, the people it names, the time it is made — from the same functions: a chain played and run
// over the same fakes, every firing of the run on time, gives the same steps at the same times with the same skips.
func TestPlayDecidesAsTheEngine(t *testing.T) {
	for _, c := range []struct {
		name  string
		level organization.SeverityLevel
		at    time.Time
		steps []dbgen.SnapshotStepsRow
	}{
		{"skips and waits", organization.SeverityWarning, t0, []dbgen.SnapshotStepsRow{critical(people(22)),
			workingHours(people(21)), wait(600), page(schedMain), people(23, 24, 22), wait(900), webhookStep(41),
			webhookStep(42), page(schedSecond)}},
		{"in the Working hours, critical", organization.SeverityCritical, t0.Add(-time.Hour),
			[]dbgen.SnapshotStepsRow{critical(people(22)), workingHours(people(21)), wait(60), webhookStep(45)}},
		{"outside them, on Saturday", organization.SeverityCritical, t0.Add(5 * 24 * time.Hour),
			[]dbgen.SnapshotStepsRow{workingHours(people(21)), wait(3600), workingHours(webhookStep(41))}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newPlayEnv(t)
			e.clock.Set(c.at)
			e.g.Severity = c.level
			e.onCalls.onCall[schedSecond] = 0
			e.targets.answer = func(groups.PageRequest) []groups.PageTarget { return nil }
			e.player.rules = nil
			chain := e.playable(1, "payments", true, c.steps...)
			p := e.play(t, string(c.level), c.at, PlayChain{Chain: chain, Route: routeInfra})
			e.source(1, 0, ConditionAny)
			e.start(t, groups.ChainStart{All: true})
			run := e.q.runs[0]
			for run.state == RunRunning {
				e.clock.Set(e.q.timers[run.id])
				e.fire(t, run.id)
			}
			var engine []string
			for _, st := range e.q.recorded {
				if st.Kind == KindWait {
					continue
				}
				outcome := "made"
				if st.Outcome == OutcomeSkipped {
					outcome = "skipped " + st.Reason.String
				}
				engine = append(engine, fmt.Sprintf("+%d %d %s", int(st.At.Sub(c.at).Minutes()), st.Number, outcome))
			}
			var played []string
			for _, m := range p.Moments {
				for _, x := range m.Entries {
					switch {
					case x.Kind == PlaySkipped && x.Person == nil:
						played = append(played, fmt.Sprintf("+%d %d skipped %s", int(m.Offset.Minutes()), x.Step,
							x.Reason))
					case x.Kind == PlayPage || x.Kind == PlayWebhook:
						played = append(played, fmt.Sprintf("+%d %d made", int(m.Offset.Minutes()), x.Step))
					}
				}
			}
			if len(engine) < 2 {
				t.Fatalf("the engine made %v", engine)
			}
			t.Logf("the engine and the play: %v", engine)
			diff(t, played, engine)
			var people []string
			for _, m := range p.Moments {
				for _, x := range m.Entries {
					if x.Kind == PlaySkipped && x.Person != nil {
						people = append(people, strconv.Itoa(x.Step)+" "+x.Reason+" "+x.Person.Login)
					}
				}
			}
			diff(t, people, slices.DeleteFunc(e.skips(), func(s string) bool { return strings.Count(s, " ") < 2 }))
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
	p := e.play(t, "warning", t0, PlayChain{Chain: chain, Team: teamDev}, PlayChain{Chain: chain, Route: routeInfra})
	if got := lines(p); len(got) != 3 || !slices.Equal(e.targets.asked, []string{"route 2 teams [2] warning [team2 route0]"}) {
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

// TestPlayReadOnly is C-42.FR-9: a play runs in a transaction made read-only by its first statement and rolled back,
// whatever it read; a transaction that cannot begin or be made read-only fails the play before any read.
func TestPlayReadOnly(t *testing.T) {
	b := &fakeBeginner{}
	read := readOnlyOn(b)
	called := false
	if err := read(t.Context(), func(DBTX, playQueries) error { called = true; return nil }); err != nil || !called ||
		!slices.Equal(b.statements, []string{"SET TRANSACTION READ ONLY"}) || b.rolledBack != 1 {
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

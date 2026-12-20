// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package escalation

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/escalation/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/notificationrules"
	"github.com/muster-io/muster/internal/teams"
)

// The moments of the Pages of C-40.AC-4: Saturday 03:00 and the Monday after at 11:00 in Berlin.
var (
	berlin       = mustLoad("Europe/Berlin")
	saturday0300 = time.Date(2026, 11, 21, 3, 0, 0, 0, berlin).UTC()
	monday1100   = time.Date(2026, 11, 23, 11, 0, 0, 0, berlin).UTC()
)

func mustLoad(name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return l
}

// berlinHours are Working hours of Monday to Friday, 09:00 to 18:00 in Berlin.
var berlinHours = teams.WorkingHours{Days: []string{"monday", "tuesday", "wednesday", "thursday", "friday"},
	Start: "09:00", End: "18:00", TimeZone: "Europe/Berlin"}

// fakeRunHours are the Working hours of every run, and the owning Teams they were read for.
type fakeRunHours struct {
	hours  teams.WorkingHours
	owners []int64
	err    error
}

func (f *fakeRunHours) WorkingHoursOfRun(_ context.Context, _ groups.DBTX, owningTeam int64) (teams.WorkingHours,
	error) {
	f.owners = append(f.owners, owningTeam)
	return f.hours, f.err
}

// countedHours is a run's WorkingHours that answers hours and counts its reads.
func countedHours(hours teams.WorkingHours, reads *int) func(context.Context) (teams.WorkingHours, error) {
	return func(context.Context) (teams.WorkingHours, error) {
		*reads++
		return hours, nil
	}
}

// outsideOf is whether each Page is outside Working hours.
func outsideOf(pages []groups.StepPage) []bool {
	out := make([]bool, len(pages))
	for i, p := range pages {
		out[i] = p.OutsideWorkingHours
	}
	return out
}

// fakeRuleRuns are the runs of the Notification rules: the people whose first action is a Mention, and the later
// Mention Advance makes.
type fakeRuleRuns struct {
	starts    []notificationrules.Start
	mentioned func(ids []int64) []int64
	calls     func(s notificationrules.Start) []notificationrules.RunAction
	again     int
	stopped   []int64
	group     int64
	due       *notificationrules.Due
	firing    []bool
	err       error
}

func (f *fakeRuleRuns) Start(_ context.Context, _ notificationrules.DBTX, s notificationrules.Start) (
	notificationrules.Started, error) {
	f.starts = append(f.starts, s)
	if f.err != nil {
		return notificationrules.Started{}, f.err
	}
	out := notificationrules.Started{Mentioned: s.Users, AgainSeconds: f.again}
	if f.mentioned != nil {
		out.Mentioned = f.mentioned(s.Users)
	}
	if len(out.Mentioned) > 0 {
		out.Actions = append(out.Actions, notificationrules.RunAction{Action: notificationrules.Action{Kind: notificationrules.KindMention}})
	}
	if f.calls != nil {
		out.Actions = append(out.Actions, f.calls(s)...)
	}
	return out, nil
}

func (f *fakeRuleRuns) StopForGroup(_ context.Context, _ notificationrules.DBTX, group int64, _ time.Time) error {
	f.stopped = append(f.stopped, group)
	return f.err
}

func (f *fakeRuleRuns) Group(context.Context, notificationrules.DBTX, int64) (int64, bool, error) {
	return f.group, f.group != 0, f.err
}

func (f *fakeRuleRuns) Advance(_ context.Context, _ notificationrules.DBTX, _ int64, _ time.Time, firing bool) (
	*notificationrules.Due, error) {
	f.firing = append(f.firing, firing)
	return f.due, f.err
}

// fakePageTargets are where Pages go: everywhere, or nowhere.
type fakePageTargets struct {
	none bool
	reqs []groups.PageRequest
	err  error
}

func (f *fakePageTargets) PageTargets(_ context.Context, _ groups.DBTX, _ *groups.Group, r groups.PageRequest) (
	[]groups.PageTarget, error) {
	f.reqs = append(f.reqs, r)
	if f.none {
		return nil, f.err
	}
	return []groups.PageTarget{{DestinationID: 11}}, f.err
}

var pageRun = RunRef{ID: 501, ChainID: 1, ChainPublicID: "EC000000000001", ChainName: "devops", OwningTeamID: 7,
	Sources: []RunSource{{Kind: SourceRoute}, {Kind: SourceTeam, TeamID: 3}}}

// TestMakeStep is C-32.FR-3 and C-31.FR-3: a page_on_call step Pages the On-call of its Schedule now, a page_people
// step its people, each through a run of their rule of the step's importance, and the people whose rule Mentions them
// at once are one Page of the step with the shortest wait until a next Mention; a gap of the Schedule skips the step;
// a page_team step Pages the Team it names, else the owning Team the run had, else the first Team that named the
// chain, or everyone in the chat, and is skipped with no_mention_possible where no Destination can carry it.
func TestMakeStep(t *testing.T) {
	rules := &fakeRuleRuns{again: 300, mentioned: func(ids []int64) []int64 { return ids[:1] }}
	targets := &fakePageTargets{}
	p := NewPages(PagesConfig{OnCalls: &fakeOnCalls{onCall: map[string]int64{schedMain: 21, "SC00000000GAP1": 0}},
		Rules: rules, Targets: targets, Business: clock.NewManual(t0)})
	g := &groups.Group{ID: 9}
	made, err := p.MakeStep(t.Context(), nil, g, pageRun, StepRef{Seq: 4, Number: 1, Kind: KindPageOnCall,
		Importance: ImportanceImportant, ScheduleID: 11, Schedule: schedMain}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The Page and the rule runs carry the run step that made them (C-32.FR-12).
	if len(made.Pages) != 1 || made.Pages[0].RunStepSeq != 4 || rules.starts[0].RunStepSeq != 4 {
		t.Fatalf("run step %+v %+v", made.Pages, rules.starts)
	}
	if len(made.Pages) != 1 || !slices.Equal(made.Pages[0].People, []int64{21}) || made.Pages[0].Schedule != 11 ||
		made.Pages[0].Importance != ImportanceImportant || made.Pages[0].AgainSeconds != 300 ||
		made.Pages[0].Run != 501 || made.Pages[0].ChainPublicID != "EC000000000001" || made.Pages[0].OwningTeam != 7 ||
		len(made.Pages[0].Sources) != 2 || made.Pages[0].Sources[1].TeamID != 3 {
		t.Fatalf("on-call %+v", made)
	}
	if s := rules.starts[0]; s.Group != 9 || s.Run != 501 || s.Step != 1 || !slices.Equal(s.Users, []int64{21}) ||
		s.Importance != ImportanceImportant {
		t.Errorf("start %+v", s)
	}
	made, _ = p.MakeStep(t.Context(), nil, g, pageRun, StepRef{Number: 2, Kind: KindPagePeople,
		Importance: ImportanceNormal}, []int64{21, 22})
	if len(made.Pages) != 1 || !slices.Equal(made.Pages[0].People, []int64{21}) || made.Pages[0].Schedule != 0 {
		t.Errorf("people %+v", made)
	}
	for _, sched := range []string{"SC00000000GAP1", "SC00000000NONE"} {
		if made, err := p.MakeStep(t.Context(), nil, g, pageRun, StepRef{Number: 3, Kind: KindPageOnCall,
			Schedule: sched}, nil); err != nil || made.Skip != groups.SkipScheduleGap {
			t.Errorf("%s: %+v %v", sched, made, err)
		}
	}
	for _, c := range []struct {
		step     StepRef
		run      RunRef
		team     int64
		everyone string
	}{
		{StepRef{Number: 4, Kind: KindPageTeam, TeamID: 5}, pageRun, 5, ""},
		{StepRef{Number: 4, Kind: KindPageTeam}, pageRun, 7, ""},
		{StepRef{Number: 4, Kind: KindPageTeam}, RunRef{Sources: pageRun.Sources}, 3, ""},
		{StepRef{Number: 4, Kind: KindPageTeam, Everyone: "here"}, pageRun, 0, "here"},
	} {
		made, err := p.MakeStep(t.Context(), nil, g, c.run, c.step, nil)
		if err != nil || len(made.Pages) != 1 || made.Pages[0].Team != c.team || made.Pages[0].Everyone != c.everyone {
			t.Errorf("%+v: %+v %v", c.step, made, err)
		}
	}
	if made, _ := p.MakeStep(t.Context(), nil, g, RunRef{}, StepRef{Kind: KindPageTeam}, nil); made.Skip !=
		groups.SkipNoMentionPossible {
		t.Errorf("a Team of nobody %+v", made)
	}
	targets.none = true
	if made, _ := p.MakeStep(t.Context(), nil, g, pageRun, StepRef{Kind: KindPageTeam, TeamID: 5}, nil); made.Skip !=
		groups.SkipNoMentionPossible {
		t.Errorf("nowhere %+v", made)
	}
	targets.none, targets.err = false, errors.New("boom")
	if _, err := p.MakeStep(t.Context(), nil, g, pageRun, StepRef{Kind: KindPageTeam, TeamID: 5}, nil); err == nil {
		t.Error("a failing target: no error")
	}
	if made, err := p.MakeStep(t.Context(), nil, g, pageRun, StepRef{Kind: KindCall}, []int64{21}); err != nil ||
		len(made.Pages) != 0 {
		t.Errorf("a call %+v", made)
	}
	rules.mentioned = func([]int64) []int64 { return nil }
	if made, _ := p.MakeStep(t.Context(), nil, g, pageRun, StepRef{Kind: KindPagePeople}, []int64{21}); len(made.Pages) != 0 {
		t.Errorf("no Mention at once %+v", made)
	}
	rules.err = errors.New("boom")
	if _, err := p.MakeStep(t.Context(), nil, g, pageRun, StepRef{Kind: KindPagePeople}, []int64{21}); err == nil {
		t.Error("a failing rule: no error")
	}
	if _, err := NewPages(PagesConfig{OnCalls: failingOnCalls{}, Business: clock.NewManual(t0)}).MakeStep(
		t.Context(), nil, g, pageRun, StepRef{Kind: KindPageOnCall, Schedule: schedMain}, nil); err == nil {
		t.Error("a failing on-call: no error")
	}
	if made, err := NewPages(PagesConfig{Business: clock.NewManual(t0)}).MakeStep(t.Context(), nil, g, pageRun,
		StepRef{Kind: KindPagePeople}, []int64{21}); err != nil || len(made.Pages) != 0 {
		t.Errorf("without rules %+v %v", made, err)
	}
}

// TestFireRule is C-31.FR-3 for the timer of a rule run: its Alert Group is locked through the dispatcher before the
// rule run advances, whether it is firing goes with it, and a later Mention is a Page of the step "again" of the
// person, in the Threads of its chain's sources; nothing else is a Page.
func TestFireRule(t *testing.T) {
	rules := &fakeRuleRuns{group: 9, due: &notificationrules.Due{RuleRun: 70, User: 21, Run: 501, Chain: 1,
		ChainPublicID: "EC000000000001", ChainName: "devops", OwningTeam: 7, Step: 3, Importance: ImportanceImportant,
		Schedule: 11, Sources: []notificationrules.Source{{Kind: SourceRoute}}, Again: true, Actions: []notificationrules.Action{{Kind: notificationrules.KindMention}}}}
	p := NewPages(PagesConfig{Rules: rules, Business: clock.NewManual(t0)})
	d := &fakeDispatcher{group: &groups.Group{ID: 9, Status: groups.StatusFiring}}
	after, err := p.FireRule(t.Context(), d, nil, 70, t0)
	if err != nil || after == nil {
		t.Fatal(err)
	}
	pg := d.progress[0].Pages
	if len(pg) != 1 || !pg[0].Again || pg[0].RuleRun != 70 || !slices.Equal(pg[0].People, []int64{21}) ||
		pg[0].Step != 3 || pg[0].Schedule != 11 || pg[0].OwningTeam != 7 || len(pg[0].Sources) != 1 ||
		!d.progress[0].Changed || !slices.Equal(rules.firing, []bool{true}) {
		t.Errorf("progress %+v", d.progress)
	}
	// The first Mention of a rule that starts with a call and a wait is no later one.
	first := *rules.due
	first.Again = false
	rules.due = &first
	if _, err := p.FireRule(t.Context(), d, nil, 70, t0); err != nil || len(d.progress[1].Pages) != 1 ||
		d.progress[1].Pages[0].Again {
		t.Errorf("a first Mention after a wait %+v %v", d.progress, err)
	}
	d.progress = d.progress[:1]
	rules.firing = rules.firing[:1]
	rules.due = nil
	d.group.Status = groups.StatusAcknowledged
	if _, err := p.FireRule(t.Context(), d, nil, 70, t0); err != nil || len(d.progress[1].Pages) != 0 ||
		rules.firing[1] {
		t.Errorf("acknowledged %+v %v", d.progress, err)
	}
	// A firing Alert Group that Maintenance windows keep back makes no action either (C-34.FR-14).
	d.group.Status, d.group.KeptBack = groups.StatusFiring, true
	if _, err := p.FireRule(t.Context(), d, nil, 70, t0); err != nil || len(d.progress[2].Pages) != 0 ||
		rules.firing[2] {
		t.Errorf("kept back %+v %v", d.progress, err)
	}
	// Nor does a firing Alert Group attached to a main Alert Group, whose chains run for it (C-37.FR-4).
	d.group.KeptBack, d.group.AttachedToID = false, new(int64(99))
	if _, err := p.FireRule(t.Context(), d, nil, 70, t0); err != nil || len(d.progress[3].Pages) != 0 ||
		rules.firing[3] {
		t.Errorf("attached %+v %v", d.progress, err)
	}
	rules.group = 0
	if after, err := p.FireRule(t.Context(), d, nil, 70, t0); err != nil || after != nil {
		t.Errorf("a rule run that is gone: %v", err)
	}
	if after, err := NewPages(PagesConfig{}).FireRule(t.Context(), d, nil, 70, t0); err != nil || after != nil {
		t.Errorf("without rules: %v", err)
	}
	if err := NewPages(PagesConfig{}).StopRules(t.Context(), nil, 9, t0); err != nil {
		t.Error(err)
	}
	if err := p.StopRules(t.Context(), nil, 9, t0); err != nil || !slices.Equal(rules.stopped, []int64{9}) {
		t.Errorf("stop %v %v", err, rules.stopped)
	}
}

// TestMakeStepOutsideWorkingHours is C-40.FR-6 and C-40.AC-4 for the Pages by Mention of a step: the Page of a
// page_on_call, a page_people and a page_team step made at Saturday 03:00 in the time zone of the run's Working hours
// is outside them and the same Page made at Monday 11:00 inside, on the business clock at the moment of the Page; the
// hours are read once for the Pages of a step and not at all for a step that makes none; a failing read fails the
// step; a run without Working hours makes its Pages inside.
func TestMakeStepOutsideWorkingHours(t *testing.T) {
	business := clock.NewManual(saturday0300)
	p := NewPages(PagesConfig{OnCalls: &fakeOnCalls{onCall: map[string]int64{schedMain: 21, "SC00000000GAP1": 0}},
		Rules: &fakeRuleRuns{again: 300}, Targets: &fakePageTargets{}, Business: business})
	g := &groups.Group{ID: 9}
	reads := 0
	run := pageRun
	run.WorkingHours = countedHours(berlinHours, &reads)
	steps := []StepRef{
		{Number: 1, Kind: KindPageOnCall, Importance: ImportanceNormal, ScheduleID: 11, Schedule: schedMain},
		{Number: 2, Kind: KindPagePeople, Importance: ImportanceImportant},
		{Number: 3, Kind: KindPageTeam},
		{Number: 4, Kind: KindPageTeam, Everyone: "here"},
	}
	for _, c := range []struct {
		at   time.Time
		want bool
	}{{saturday0300, true}, {monday1100, false}, {monday1100.Add(7 * time.Hour), true}} {
		business.Set(c.at)
		for _, st := range steps {
			reads = 0
			made, err := p.MakeStep(t.Context(), nil, g, run, st, []int64{21, 22})
			if err != nil || len(made.Pages) != 1 || made.Pages[0].OutsideWorkingHours != c.want || reads != 1 {
				t.Errorf("%v, step %d: %+v %v, %d reads", c.at, st.Number, made, err, reads)
			}
		}
	}
	reads = 0
	if made, err := p.MakeStep(t.Context(), nil, g, run, StepRef{Number: 5, Kind: KindPageOnCall,
		Schedule: "SC00000000GAP1"}, nil); err != nil || made.Skip != groups.SkipScheduleGap || reads != 0 {
		t.Errorf("a gap: %+v %v, %d reads", made, err, reads)
	}
	failing := run
	failing.WorkingHours = func(context.Context) (teams.WorkingHours, error) {
		return teams.WorkingHours{}, errors.New("boom")
	}
	if _, err := p.MakeStep(t.Context(), nil, g, failing, steps[1], []int64{21}); err == nil {
		t.Error("a failing read of the working hours: no error")
	}
	business.Set(saturday0300)
	if made, err := p.MakeStep(t.Context(), nil, g, pageRun, steps[1], []int64{21}); err != nil ||
		!slices.Equal(outsideOf(made.Pages), []bool{false}) {
		t.Errorf("without working hours %+v %v", made, err)
	}
	// The time of the firing, at which its skips were decided, decides, not a later reading of the clock.
	at := run
	at.Now = monday1100
	if made, err := p.MakeStep(t.Context(), nil, g, at, steps[1], []int64{21}); err != nil ||
		!slices.Equal(outsideOf(made.Pages), []bool{false}) {
		t.Errorf("at the firing's Monday 11:00 with the clock at Saturday %+v %v", made, err)
	}
}

// TestFireRuleOutsideWorkingHours is C-40.FR-6 and C-40.AC-4 for a later Mention of a Notification rule: made at
// Saturday 03:00 it is outside the Working hours of the owning Team the run of its chain had when it started, read
// for that Team in the step's transaction, and at Monday 11:00 inside; a rule run that makes nothing reads nothing; a
// failing read fails the action; without the Working hours of the runs a later Mention is inside.
func TestFireRuleOutsideWorkingHours(t *testing.T) {
	rules := &fakeRuleRuns{group: 9, due: &notificationrules.Due{RuleRun: 70, User: 21, Run: 501, Chain: 1,
		ChainPublicID: "EC000000000001", OwningTeam: 7, Step: 3, Importance: ImportanceImportant, Again: true,
		Actions: []notificationrules.Action{{Kind: notificationrules.KindMention}}}}
	hours := &fakeRunHours{hours: berlinHours}
	business := clock.NewManual(saturday0300)
	p := NewPages(PagesConfig{Rules: rules, Hours: hours, Business: business})
	d := &fakeDispatcher{group: &groups.Group{ID: 9, Status: groups.StatusFiring}}
	for i, c := range []struct {
		at   time.Time
		want bool
	}{{saturday0300, true}, {monday1100, false}} {
		business.Set(c.at)
		if _, err := p.FireRule(t.Context(), d, nil, 70, c.at); err != nil {
			t.Fatal(err)
		}
		if got := outsideOf(d.progress[i].Pages); !slices.Equal(got, []bool{c.want}) || !d.progress[i].Pages[0].Again {
			t.Errorf("%v: %v", c.at, got)
		}
	}
	if !slices.Equal(hours.owners, []int64{7, 7}) {
		t.Errorf("read for the owning teams %v", hours.owners)
	}
	due := rules.due
	rules.due = nil
	if _, err := p.FireRule(t.Context(), d, nil, 70, t0); err != nil || len(hours.owners) != 2 {
		t.Errorf("nothing due: %v, read for %v", err, hours.owners)
	}
	rules.due, hours.err = due, errors.New("boom")
	if _, err := p.FireRule(t.Context(), d, nil, 70, t0); err == nil {
		t.Error("a failing read of the working hours: no error")
	}
	business.Set(saturday0300)
	d.progress = nil
	if _, err := NewPages(PagesConfig{Rules: rules, Business: business}).FireRule(t.Context(), d, nil, 70,
		t0); err != nil || !slices.Equal(outsideOf(d.progress[0].Pages), []bool{false}) {
		t.Errorf("without working hours %+v %v", d.progress, err)
	}
}

// countingRuns are the queries of the runs that count the reads of the Working hours.
type countingRuns struct {
	*fakeRuns
	reads int
}

func (c *countingRuns) GetWorkingHours(ctx context.Context, arg dbgen.GetWorkingHoursParams) (
	dbgen.GetWorkingHoursRow, error) {
	c.reads++
	return c.fakeRuns.GetWorkingHours(ctx, arg)
}

// TestStepPagesOutsideWorkingHours is C-40.FR-6 and C-40.AC-4 for the steps of a run: the Pages of the On-call, of a
// person and of the Team that one firing makes are outside the Working hours of the run's chain — those of its owning
// Team, else the Organization's — at Saturday 03:00 in Berlin and inside at Monday 11:00, those of the Team counting
// for a chain it owns, and the firing reads the hours once, the check of a step limited to Working hours included; a
// firing that makes no Page does not read them. A chain that loses or gains its owning Team after the run started
// changes nothing: the owner the run had when it started decides (P-73).
func TestStepPagesOutsideWorkingHours(t *testing.T) {
	cases := []struct {
		name    string
		at      time.Time
		owned   bool
		steps   []dbgen.SnapshotStepsRow
		want    []bool
		reads   int
		reowned bool
	}{
		// payments works on Mondays, 11:00 to 19:00 in Berlin; the Organization Monday to Friday, 09:00 to 18:00 UTC.
		{"saturday, the team's", saturday0300, true, []dbgen.SnapshotStepsRow{page(schedMain), people(22), team()},
			[]bool{true, true, true}, 1, false},
		{"monday, the team's", monday1100, true, []dbgen.SnapshotStepsRow{page(schedMain), people(22), team()},
			[]bool{false, false, false}, 1, false},
		{"monday before the team's", monday1100.Add(-time.Minute), true,
			[]dbgen.SnapshotStepsRow{page(schedMain)}, []bool{true}, 1, false},
		{"saturday, the organization's", saturday0300, false, []dbgen.SnapshotStepsRow{people(22)}, []bool{true}, 1,
			false},
		{"monday, the organization's", monday1100, false, []dbgen.SnapshotStepsRow{people(22)}, []bool{false}, 1,
			false},
		{"a step limited to working hours first", monday1100, true,
			[]dbgen.SnapshotStepsRow{workingHours(people(22)), page(schedMain)}, []bool{false, false}, 1, false},
		{"no page", saturday0300, true, []dbgen.SnapshotStepsRow{page(schedSecond)}, nil, 0, false},
		// At 10:59 in Berlin the Organization works and payments does not.
		{"the chain lost its owner after the run started", monday1100.Add(-time.Minute), true,
			[]dbgen.SnapshotStepsRow{people(22)}, []bool{true}, 1, true},
		{"the chain gained an owner after the run started", monday1100.Add(-time.Minute), false,
			[]dbgen.SnapshotStepsRow{people(22)}, []bool{false}, 1, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newRunsEnv(t)
			e.onCalls.onCall[schedSecond] = 0
			q := &countingRuns{fakeRuns: e.q}
			e.runs.queries = func(DBTX) runQueries { return q }
			e.runs.pages = NewPages(PagesConfig{OnCalls: e.onCalls, Rules: &fakeRuleRuns{},
				Targets: &fakePageTargets{}, Business: e.clock})
			e.chain(1, "payments", c.owned, slices.Clone(c.steps)...)
			e.source(1, 0, ConditionAny)
			e.clock.Set(c.at)
			e.start(t, groups.ChainStart{All: true})
			if c.reowned {
				chain := e.q.chains[1]
				chain.OwningTeamID.Int64, chain.OwningTeamID.Valid = 1, !chain.OwningTeamID.Valid
				e.q.chains[1] = chain
			}
			e.fire(t, e.q.runs[0].id)
			var pages []groups.StepPage
			for _, p := range e.groups.progress {
				pages = append(pages, p.Pages...)
			}
			if got := outsideOf(pages); !slices.Equal(got, c.want) {
				t.Errorf("outside %v, want %v", got, c.want)
			}
			if q.reads != c.reads {
				t.Errorf("%d reads of the working hours, want %d", q.reads, c.reads)
			}
		})
	}
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package escalation

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/notificationrules"
	"github.com/muster-io/muster/internal/schedules"
	"github.com/muster-io/muster/internal/teams"
)

// The Pages of the steps of runs by Mention (C-32.FR-3, FR-8, FR-9; C-31.FR-3). A page_on_call step Pages the On-call
// of its Schedule at the business clock's now, a page_people step each person it names who may still be Paged, each by
// a run of their Notification rule of the step's importance; the first Mentions of the rules that come due at once are
// one Page of the step naming them all. A page_team step Pages the Team it names — the owning Team its chain had when
// its run started, by default, else the first Team that named the chain — by its Team mention, or everyone in the chat
// by the token, in those of its chain's Destinations whose Connection can mention it, and is skipped with
// no_mention_possible when none can. Each Page is a groups.StepPage, which the dispatcher records as paged and fans out
// into Thread replies. A call step and the call actions of the rules are Pages by a call through a Notification
// gateway (calls.go). Every Page records whether it was made outside the Working hours of its run's chain at the
// business clock's now (C-40.FR-6): a step skipped outside them makes none.

// RuleRuns are the runs of the Notification rules: (*notificationrules.Runs).
type RuleRuns interface {
	Start(ctx context.Context, tx notificationrules.DBTX, s notificationrules.Start) (notificationrules.Started, error)
	StopForGroup(ctx context.Context, tx notificationrules.DBTX, groupID int64, at time.Time) error
	Group(ctx context.Context, tx notificationrules.DBTX, id int64) (int64, bool, error)
	Advance(ctx context.Context, tx notificationrules.DBTX, id int64, deadline time.Time, firing bool) (
		*notificationrules.Due, error)
}

// RunWorkingHours reads the Working hours of a run in the transaction of its step: (*Service).WorkingHoursOfRun.
type RunWorkingHours interface {
	WorkingHoursOfRun(ctx context.Context, tx groups.DBTX, owningTeam int64) (teams.WorkingHours, error)
}

// Pages makes the Pages of the steps (StepPages).
type Pages struct {
	onCalls OnCalls
	rules   RuleRuns
	targets groups.PageTargets
	calls   Calls
	links   DirectTargets
	directs DirectMessages
	hours   RunWorkingHours
	clock   clock.Clock
}

// PagesConfig is what the Pages need: the On-call of Schedules, the runs of the Notification rules, where a Page can
// go — delivery's PageTargets, for a page_team step —, the queue of calls through Notification gateways, without which
// nobody is called, the Working hours of the runs, for the actions of the rules, without which their Pages count as
// made inside Working hours, and the business clock.
type PagesConfig struct {
	OnCalls  OnCalls
	Rules    RuleRuns
	Targets  groups.PageTargets
	Calls    Calls
	Links    DirectTargets
	Directs  DirectMessages
	Hours    RunWorkingHours
	Business clock.Clock
}

// NewPages returns the Pages of cfg.
func NewPages(cfg PagesConfig) *Pages {
	return &Pages{onCalls: cfg.OnCalls, rules: cfg.Rules, targets: cfg.Targets, calls: cfg.Calls, hours: cfg.Hours,
		clock: cfg.Business, links: cfg.Links, directs: cfg.Directs}
}

// markOutside records on the Pages made whether they are made outside the Working hours that hours reads at the
// business time at (C-40.FR-6): those of the run's chain at that moment, so that a later change of them changes no
// Page made before. It reads them only when there is a Page; without hours every Page counts as inside.
func markOutside(ctx context.Context, hours func(context.Context) (teams.WorkingHours, error), at time.Time,
	pages []groups.StepPage) error {
	if len(pages) == 0 || hours == nil {
		return nil
	}
	wh, err := hours(ctx)
	if err != nil {
		return err
	}
	outside := !wh.Contains(at)
	for i := range pages {
		pages[i].OutsideWorkingHours = outside
	}
	return nil
}

// pageSources are the sources of a run as the Pages name them.
func pageSources(run RunRef) []groups.PageSource {
	out := make([]groups.PageSource, len(run.Sources))
	for i, s := range run.Sources {
		out[i] = groups.PageSource{Kind: s.Kind, TeamID: s.TeamID}
	}
	return out
}

// MakeStep makes the step of the run on g, locked in the dispatcher's transaction tx, with the people it may Page
// (StepPages): the Page of a page_on_call, page_people or page_team step, or the reason to skip a page_team step
// that no Destination of its chain can carry. Its Pages, the calls included, are inside or outside the run's Working
// hours at the time of the firing, run.Now (markOutside).
func (p *Pages) MakeStep(ctx context.Context, tx groups.DBTX, g *groups.Group, run RunRef, step StepRef,
	people []int64) (StepMade, error) {
	made, err := p.makeStep(ctx, tx, g, run, step, people)
	if err != nil {
		return StepMade{}, err
	}
	at := run.Now
	if at.IsZero() && len(made.Pages) > 0 && run.WorkingHours != nil {
		at = p.clock.Now().UTC()
	}
	if err := markOutside(ctx, run.WorkingHours, at, made.Pages); err != nil {
		return StepMade{}, err
	}
	return made, nil
}

func (p *Pages) makeStep(ctx context.Context, tx groups.DBTX, g *groups.Group, run RunRef, step StepRef,
	people []int64) (StepMade, error) {
	page := groups.StepPage{ChainEntry: groups.ChainEntry{Run: run.ID, Chain: run.ChainID,
		ChainPublicID: run.ChainPublicID, ChainName: run.ChainName, Step: step.Number}, Sources: pageSources(run),
		OwningTeam: run.OwningTeamID, RunStepSeq: step.Seq}
	switch step.Kind {
	case KindPageTeam:
		var ok bool
		if page.Team, page.Everyone, ok = teamOf(step, page.OwningTeam, page.Sources); !ok {
			return StepMade{Skip: groups.SkipNoMentionPossible}, nil
		}
		if p.targets != nil {
			targets, err := p.targets.PageTargets(ctx, tx, g, groups.PageRequest{Sources: page.Sources,
				Team: page.Team, Everyone: page.Everyone})
			if err != nil {
				return StepMade{}, err
			}
			if len(targets) == 0 {
				return StepMade{Skip: groups.SkipNoMentionPossible}, nil
			}
		}
		return StepMade{Pages: []groups.StepPage{page}}, nil
	case KindPageOnCall:
		seg, err := p.onCalls.OnCallAtIn(ctx, tx, step.Schedule, p.clock.Now().UTC())
		switch {
		case errors.Is(err, schedules.ErrNotFound):
			return StepMade{Skip: groups.SkipScheduleGap}, nil
		case err != nil:
			return StepMade{}, fmt.Errorf("read the on-call of schedule %s: %w", step.Schedule, err)
		case seg.User == nil:
			return StepMade{Skip: groups.SkipScheduleGap}, nil
		}
		people = []int64{seg.User.ID}
		page.Schedule = step.ScheduleID
	case KindPagePeople:
	case KindCall:
		return p.callStep(ctx, tx, g, page, step, people)
	default:
		return StepMade{}, nil
	}
	if len(people) == 0 || p.rules == nil {
		return StepMade{}, nil
	}
	started, err := p.rules.Start(ctx, tx, notificationrules.Start{Group: g.ID, Run: run.ID, Step: step.Number,
		Importance: step.Importance, Users: people, RunStepSeq: step.Seq})
	if err != nil {
		return StepMade{}, err
	}
	page.Importance = step.Importance
	var made StepMade
	for _, action := range started.Actions {
		pg := page
		if action.Kind == notificationrules.KindMention {
			pg.People, pg.AgainSeconds = started.Mentioned, started.AgainSeconds
		}
		if err := p.ruleAction(ctx, tx, g, pg, action, &made); err != nil {
			return StepMade{}, err
		}
	}
	return made, nil
}

// teamOf is whom a page_team step Pages (C-32.FR-3): the Team it names, or everyone in the chat by its word, else the
// owning Team its chain had when its run started, else the first Team among the sources of the run that named the
// chain; false for none, which skips the step with no_mention_possible. The running engine (makeStep) and the play
// (play.go) both take it.
func teamOf(step StepRef, owningTeam int64, sources []groups.PageSource) (int64, string, bool) {
	team, everyone := step.TeamID, step.Everyone
	if team == 0 && everyone == "" {
		team = owningTeam
	}
	if team == 0 && everyone == "" {
		for _, s := range sources {
			if s.Kind == groups.PageSourceTeam {
				team = s.TeamID
				break
			}
		}
	}
	return team, everyone, team != 0 || everyone != ""
}

// StopRules stops the rule runs of the Alert Group groupID that still run (StepPages): its chains stopped or started
// over.
func (p *Pages) StopRules(ctx context.Context, tx groups.DBTX, groupID int64, at time.Time) error {
	if p.rules == nil {
		return nil
	}
	return p.rules.StopForGroup(ctx, tx, groupID, at)
}

// RuleDispatcher is the dispatcher through which the action of a rule run changes its Alert Group:
// (*groups.Service).ChainStep.
type RuleDispatcher interface {
	ChainStep(ctx context.Context, tx groups.DBTX, groupID int64,
		step func(ctx context.Context, g *groups.Group) (groups.ChainProgress, error)) (func(context.Context), error)
}

// FireRule is the handler of the timer of a rule run, notification_rule_action, claimed with its deadline (C-31.FR-3):
// it reads the rule run by the timer's notification_rule_run_id, takes its Alert Group through it and locks it
// through the dispatcher (ChainStep), then lets the rule run make its actions due (notificationrules.Advance), which
// does nothing for a rule run that no longer runs or whose timer moved, and stops one whose Alert Group no longer
// escalates: no longer firing, kept back by Maintenance windows or attached to a main Alert Group
// (groups.Group.Escalates). A Mention it made is a Page of the step recorded as paged, "again"
// when the rule run Mentioned the person before, and each call it made a Page of the step by a call, or a skip of the
// person when its gateway or their contact there is gone (ruleCall); each inside or outside the Working hours of the
// owning Team the run of its chain had when it started, else the Organization's, at that moment (markOutside). It
// returns what to run once tx committed.
func (p *Pages) FireRule(ctx context.Context, d RuleDispatcher, tx groups.DBTX, id int64, deadline time.Time) (
	func(context.Context), error) {
	if p.rules == nil {
		return nil, nil
	}
	groupID, ok, err := p.rules.Group(ctx, tx, id)
	if err != nil || !ok {
		return nil, err
	}
	return d.ChainStep(ctx, tx, groupID, func(ctx context.Context, g *groups.Group) (groups.ChainProgress, error) {
		// A kept-back or attached Alert Group makes no action of a rule (C-34.FR-14, C-37.FR-4): the transition that
		// kept it back or attached it stopped the rule runs with its chains, and one an earlier version left running
		// stops now.
		due, err := p.rules.Advance(ctx, tx, id, deadline, g.Escalates())
		if err != nil || due == nil {
			return groups.ChainProgress{}, err
		}
		page := groups.StepPage{ChainEntry: groups.ChainEntry{Run: due.Run, Chain: due.Chain,
			ChainPublicID: due.ChainPublicID, ChainName: due.ChainName, Step: due.Step}, OwningTeam: due.OwningTeam,
			People: []int64{due.User}, Importance: due.Importance, Schedule: due.Schedule, Again: due.Again,
			RuleRun: due.RuleRun}
		for _, s := range due.Sources {
			page.Sources = append(page.Sources, groups.PageSource{Kind: s.Kind, TeamID: s.TeamID})
		}
		var made StepMade
		for _, a := range due.Actions {
			action := notificationrules.RunAction{Action: a, User: due.User, RuleRun: due.RuleRun}
			pg := page
			if a.Kind == notificationrules.KindDirectMessage {
				pg.Again = true
			}
			if err := p.ruleAction(ctx, tx, g, pg, action, &made); err != nil {
				return groups.ChainProgress{}, err
			}
		}
		if p.hours != nil && len(made.Pages) > 0 {
			hours := func(ctx context.Context) (teams.WorkingHours, error) {
				return p.hours.WorkingHoursOfRun(ctx, tx, due.OwningTeam)
			}
			if err := markOutside(ctx, hours, p.clock.Now().UTC(), made.Pages); err != nil {
				return groups.ChainProgress{}, err
			}
		}
		return groups.ChainProgress{Pages: made.Pages, Skips: made.Skips, Changed: true}, nil
	})
}

// ruleAction preserves the position of each Page among the skips of the same rule, both at
// the start and after a wait. The engine adds the skips of preceding steps before dispatch.
func (p *Pages) ruleAction(ctx context.Context, tx groups.DBTX, g *groups.Group, page groups.StepPage,
	action notificationrules.RunAction, made *StepMade) error {
	page.After = len(made.Skips)
	switch action.Kind {
	case notificationrules.KindMention:
		made.Pages = append(made.Pages, page)
	case notificationrules.KindDirectMessage:
		return p.ruleDirect(ctx, tx, g, page, action, made)
	case notificationrules.KindCall:
		return p.ruleCall(ctx, tx, g, page, action, made)
	}
	return nil
}

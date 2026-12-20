// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package escalation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/escalation/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/schedules"
	"github.com/muster-io/muster/internal/teams"
)

// FireStep is the handler of the timer of a run, claimed with its deadline (C-32.FR-5, FR-14, FR-15): it reads the run
// by the timer's escalation_run_id, locks its Alert Group through the dispatcher (ChainStep) and then the run, and does
// nothing when the run no longer runs or its timer was moved or removed since it was claimed, so that a second replica
// firing the same step changes nothing — the transition that made Maintenance windows keep the Alert Group back, or
// attached it to a main Alert Group, stopped its runs, so no step is made for it, even one due at that moment
// (C-34.FR-14, C-37.FR-4); a run whose Alert Group no longer escalates (groups.Group.Escalates) — no longer firing,
// kept back or attached — as a replica of an earlier version leaves it, which stops no run, is stopped then. Otherwise
// it makes the steps from the current one on: a step
// that Pages or sends is skipped, recording escalation_step_skipped, outside the Working hours of its chain when it is
// limited to them, for a Severity level its condition does not meet, in a gap of the Schedule it Pages, or for a
// person it names who became a Viewer or was disabled since; it is made otherwise, by StepPages (pages.go). A
// step "Send to an outgoing webhook" is also skipped when its Destination was deleted or takes no events any more, and
// is made by recording escalation_webhook (webhook.go).
// Skips and Pages go on at once; a wait sets the timer at the end of the wait, from the deadline the step was due, on
// the business clock, and a wait that is already over by then goes on, except before a step that would Page again only
// whom this late firing already Paged, which waits from now as long as it would have after them (walk.page); a repeat
// goes back to its step until it did so its times. After the last step the run has run out, which ChainsRanOut checks
// for the whole start. It returns what to run once tx committed.
func (r *Runs) FireStep(ctx context.Context, tx DBTX, runID int64, deadline time.Time) (func(context.Context), error) {
	q := r.queries(tx)
	groupID, err := q.GetRunGroup(ctx, dbgen.GetRunGroupParams{OrgID: r.s.orgID, ID: runID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the run %d: %w", runID, err)
	}
	var logs []func(context.Context)
	committed, err := r.groups.ChainStep(ctx, tx, groupID, func(ctx context.Context, g *groups.Group) (
		groups.ChainProgress, error) {
		run, err := q.LockRun(ctx, dbgen.LockRunParams{OrgID: r.s.orgID, ID: runID})
		if errors.Is(err, pgx.ErrNoRows) {
			return groups.ChainProgress{}, nil
		}
		if err != nil {
			return groups.ChainProgress{}, fmt.Errorf("lock the run %d: %w", runID, err)
		}
		if run.State != RunRunning || !run.Deadline.Equal(deadline) {
			return groups.ChainProgress{}, nil
		}
		if !g.Escalates() {
			// A replica of an earlier version stopped being firing, let Maintenance windows keep it back or attached
			// it without stopping the runs: they stop now, the latter two as at a start-over (C-34.FR-14, FR-15,
			// C-37.FR-4).
			return groups.ChainProgress{Changed: true}, r.stop(ctx, tx, q, g, groups.ChainStop{Command: stopOf(g.Status),
				At: r.s.clock.Now().UTC()}, func(f func(context.Context)) { logs = append(logs, f) })
		}
		w := &walk{r: r, tx: tx, q: q, g: g, run: run, now: r.s.clock.Now().UTC(), at: deadline.UTC(),
			made: run.StepsMade}
		p, err := w.walk(ctx)
		if err != nil {
			return groups.ChainProgress{}, err
		}
		if p.RanOut {
			group, chain, public, made, capped := g.PublicID, run.ChainPublicID.String, run.PublicID, w.made, w.capped
			logs = append(logs, func(ctx context.Context) {
				if r.log == nil {
					return
				}
				if capped {
					r.log.Log(ctx, logging.EscalationRunStepLimit, logging.F("group", group),
						logging.F("chain", chain), logging.F("run", public), logging.F("steps", made))
				}
				r.log.Log(ctx, logging.EscalationRunRanOut, logging.F("group", group), logging.F("chain", chain),
					logging.F("run", public))
			})
		}
		return p, nil
	})
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) {
		if committed != nil {
			committed(ctx)
		}
		for _, f := range logs {
			f(ctx)
		}
	}, nil
}

// stopOf is the Command that left an Alert Group in a status other than firing, or started_over for one still firing,
// which Maintenance windows keep back or which is attached to a main Alert Group.
func stopOf(s groups.Status) string {
	switch s {
	case groups.StatusAcknowledged:
		return groups.StopAcknowledge
	case groups.StatusSnoozed:
		return groups.StopSnooze
	case groups.StatusFiring:
		return groups.StopStartedOver
	case groups.StatusResolved:
	}
	return groups.StopResolve
}

// walk is one firing of a run's timer: the run as locked, its Alert Group, the business time now and at, the time the
// current step was due, which anchors the waits.
type walk struct {
	r     *Runs
	tx    DBTX
	q     runQueries
	g     *groups.Group
	run   dbgen.LockRunRow
	now   time.Time
	at    time.Time
	list  []runStep
	hours *teams.WorkingHours
	// made counts the steps the run made and skipped, this firing's included; capped is set once it reached
	// MaxStepsPerRun.
	made   int64
	capped bool
	// seq numbers the webhooks and the Pages of the firing, which keep the order of their steps.
	seq int
	// pagedAt are whom the firing Paged, each at the time its step was due (walk.page).
	pagedAt map[target]time.Time
}

// target is whom a step Pages: a person, or a Team or everyone in the chat by their mention.
type target struct {
	user     int64
	team     int64
	everyone string
}

// MaxStepsPerFiring bounds the steps one firing makes. Repeats nested without a wait between them make many passes
// in one go; past this many steps the firing ends and the run goes on at the next one, due at once, so that one
// transaction never holds the Alert Group for long.
const MaxStepsPerFiring = 1000

// MaxStepsPerRun bounds the steps of a run, which repeats nested inside one another multiply: the steps a chain of
// escalation.limits makes when each repeat goes back its times once, MaxSteps*(1+MaxSteps*MaxRepeatTimes). A run that
// reaches it runs out there, as after its last step, so that its Alert Group becomes Unclaimed, and logs
// escalation_run_step_limit.
const MaxStepsPerRun = MaxSteps * (1 + MaxSteps*MaxRepeatTimes)

func (w *walk) walk(ctx context.Context) (groups.ChainProgress, error) {
	if err := json.Unmarshal(w.run.Steps, &w.list); err != nil {
		return groups.ChainProgress{}, fmt.Errorf("read the steps of run %s: %w", w.run.PublicID, err)
	}
	repeats := map[string]int{}
	if err := json.Unmarshal(w.run.Repeats, &repeats); err != nil {
		return groups.ChainProgress{}, fmt.Errorf("read the repeats of run %s: %w", w.run.PublicID, err)
	}
	p := groups.ChainProgress{Changed: true}
	idx := int(w.run.StepIndex)
	for range MaxStepsPerFiring {
		if idx >= len(w.list) {
			return p, w.ranOut(ctx, idx, repeats, &p)
		}
		if w.made >= MaxStepsPerRun {
			w.capped = true
			return p, w.ranOut(ctx, idx, repeats, &p)
		}
		st := w.list[idx]
		switch st.Kind {
		case KindWait:
			if err := w.record(ctx, st, OutcomeMade, ""); err != nil {
				return p, err
			}
			idx++
			next := w.at.Add(time.Duration(st.WaitSeconds) * time.Second)
			if next.After(w.now) {
				return p, w.wait(ctx, idx, repeats, next)
			}
			w.at = next
		case KindRepeat:
			if err := w.record(ctx, st, OutcomeMade, ""); err != nil {
				return p, err
			}
			idx = repeatTo(w.list, repeats, st, idx)
		case KindWebhook:
			skip, hook, err := w.webhook(ctx, st)
			if err != nil {
				return p, err
			}
			if skip != nil {
				p.Skips = append(p.Skips, *skip)
			}
			if hook != nil {
				hook.After, hook.Seq = len(p.Skips), w.seq
				w.seq++
				p.Webhooks = append(p.Webhooks, *hook)
			}
			idx++
		default:
			hold, err := w.page(ctx, st, &p)
			if err != nil {
				return p, err
			}
			if hold > 0 {
				return p, w.wait(ctx, idx, repeats, w.now.Add(hold))
			}
			idx++
		}
	}
	return p, w.wait(ctx, idx, repeats, w.at)
}

// repeatTo is the index of the step a run goes on with after the repeat st at the index idx (C-32.FR-15): back to its
// step K while it has gone back fewer than its times, counting the pass in repeats and clearing the passes of the
// repeats it goes back over, else the step after it. The running engine (walk) and the play (play.go) both take it.
func repeatTo(list []runStep, repeats map[string]int, st runStep, idx int) int {
	key := strconv.Itoa(st.Number)
	if repeats[key] < st.RepeatTimes {
		repeats[key]++
		resetInner(list, repeats, st)
		return st.RepeatFrom - 1
	}
	return idx + 1
}

// resetInner clears the passes of the repeat steps that the repeat st goes back over, from its step K up to itself:
// each pass makes its steps again (C-32.FR-15), so a repeat nested inside another one repeats again on every pass of
// the outer one.
func resetInner(list []runStep, repeats map[string]int, st runStep) {
	for _, inner := range list {
		if inner.Kind == KindRepeat && inner.Number >= st.RepeatFrom && inner.Number < st.Number {
			delete(repeats, strconv.Itoa(inner.Number))
		}
	}
}

// entry names the run, its chain and a step for escalation_step_skipped.
func (w *walk) entry(st runStep) groups.ChainEntry {
	return groups.ChainEntry{Run: w.run.ID, Chain: w.run.ChainID.Int64, ChainPublicID: w.run.ChainPublicID.String,
		ChainName: w.run.ChainName, Step: st.Number}
}

// page makes or skips a step that Pages or sends (C-32.FR-14), adding its skips and Pages to p: skipped for a
// Severity level its condition does not meet, outside the Working hours of its chain when limited to them, in a gap of
// the Schedule it Pages; for the people it names, each who became a Viewer or was disabled since is skipped, and the
// step with them when none is left. StepPages makes the step, its Pages after the skips of its people, or skips a
// page_team step that none of its chain's Destinations can carry (no_mention_possible, C-32.FR-9), and a call step
// whose gateway was deleted (gateway_deleted) or none of whose people has a confirmed contact there
// (no_confirmed_contact, each person skipped with it; calls.go).
//
// A firing that comes late, after downtime, Pages whom it Pages once, as overdue notices collapse (C-17.FR-7) and the
// overdue Mentions of a rule run do (C-31.FR-3): a step that would Page only people, a Team or everyone that the
// firing already Paged at an earlier due time is not made yet, and hold is how long the run waits at it, from now:
// the spacing those Pages would have had on time, the shortest of them. A call step Pages nobody here and is made
// each time.
func (w *walk) page(ctx context.Context, st runStep, p *groups.ChainProgress) (hold time.Duration, err error) {
	reason, onCall, err := w.skipReason(ctx, st)
	if err != nil {
		return 0, err
	}
	if reason != "" {
		p.Skips = append(p.Skips, groups.StepSkip{ChainEntry: w.entry(st), Reason: reason})
		return 0, w.record(ctx, st, OutcomeSkipped, reason)
	}
	people, skips, err := w.people(ctx, st)
	if err != nil {
		return 0, err
	}
	targets := targetsOf(st, people, onCall)
	if w.r.pages != nil {
		if hold = w.holdFor(targets); hold > 0 {
			return hold, nil
		}
	}
	p.Skips = append(p.Skips, skips...)
	if len(st.UserIDs) > 0 && len(people) == 0 {
		return 0, w.record(ctx, st, OutcomeSkipped, skips[0].Reason)
	}
	if w.r.pages != nil {
		// The step is recorded next, after every step of the run before it: its seq is one more (InsertRunStep).
		made, err := w.r.pages.MakeStep(ctx, w.tx, w.g, w.ref(), StepRef{Seq: int(w.made) + 1, Number: st.Number,
			Kind: st.Kind, Importance: st.Importance, ScheduleID: st.ScheduleID, Schedule: st.Schedule,
			TeamID: st.TeamID, Everyone: st.Everyone, GatewayID: st.GatewayID, CallTarget: st.CallTarget}, people)
		if err != nil {
			return 0, err
		}
		if made.Skip != "" {
			if len(made.Skips) == 0 {
				made.Skips = []groups.StepSkip{{ChainEntry: w.entry(st), Reason: made.Skip}}
			}
			p.Skips = append(p.Skips, made.Skips...)
			return 0, w.record(ctx, st, OutcomeSkipped, made.Skip)
		}
		// Rule actions may put a skip between two Pages of this same step. Their After
		// counts are relative to this step, after the skips already recorded for its people.
		before := len(p.Skips)
		p.Skips = append(p.Skips, made.Skips...)
		for _, pg := range made.Pages {
			pg.After, pg.Seq = before+pg.After, w.seq
			w.seq++
			p.Pages = append(p.Pages, pg)
		}
		if w.pagedAt == nil {
			w.pagedAt = map[target]time.Time{}
		}
		for _, t := range targets {
			w.pagedAt[t] = w.at
		}
	}
	return 0, w.record(ctx, st, OutcomeMade, "")
}

// targetsOf is whom a step Pages: the On-call of its Schedule, the people it may still Page, or its Team or everyone
// by their mention; none for a call.
func targetsOf(st runStep, people []int64, onCall int64) []target {
	switch st.Kind {
	case KindPageOnCall:
		if onCall == 0 {
			return nil
		}
		return []target{{user: onCall}}
	case KindPagePeople:
		out := make([]target, len(people))
		for i, id := range people {
			out[i] = target{user: id}
		}
		return out
	case KindPageTeam:
		return []target{{team: st.TeamID, everyone: st.Everyone}}
	}
	return nil
}

// holdFor is how long a step of the targets waits in this firing: when the firing Paged each of them at a due time
// before the step's, the shortest time between those Pages and the step, as it would have been on time; 0 otherwise.
func (w *walk) holdFor(targets []target) time.Duration {
	var hold time.Duration
	for _, t := range targets {
		at, ok := w.pagedAt[t]
		if !ok || !at.Before(w.at) {
			return 0
		}
		if gap := w.at.Sub(at); hold == 0 || gap < hold {
			hold = gap
		}
	}
	return hold
}

// ref names the run for StepPages: its chain, its owning Team when it started, its sources, its Working hours, read
// at most once per firing, and the time of the firing, at which skipReason tested them.
func (w *walk) ref() RunRef {
	ref := RunRef{ID: w.run.ID, PublicID: w.run.PublicID, ChainID: w.run.ChainID.Int64,
		ChainPublicID: w.run.ChainPublicID.String, ChainName: w.run.ChainName, OwningTeamID: w.run.OwningTeamID.Int64,
		WorkingHours: w.workingHours, Now: w.now}
	var sources []source
	if json.Unmarshal(w.run.Sources, &sources) == nil {
		for _, s := range sources {
			ref.Sources = append(ref.Sources, RunSource(s))
		}
	}
	return ref
}

// skipReason is why a step that Pages or sends is skipped as a whole, empty when it is not, and the On-call of its
// Schedule when it has one (stepSkip).
func (w *walk) skipReason(ctx context.Context, st runStep) (string, int64, error) {
	var onCall onCallAt
	if w.r.onCalls != nil {
		onCall = func(ctx context.Context, schedule string, t time.Time) (schedules.Segment, error) {
			return w.r.onCalls.OnCallAtIn(ctx, w.tx, schedule, t)
		}
	}
	reason, person, err := stepSkip(ctx, st, string(w.g.Severity), w.now, w.workingHours, onCall)
	if person == nil {
		return reason, 0, err
	}
	return reason, person.ID, err
}

// onCallAt finds the person On-call in the Schedule schedule, by public_id, at t: nil in a gap, ErrNotFound for a
// Schedule that no longer exists.
type onCallAt func(ctx context.Context, schedule string, t time.Time) (schedules.Segment, error)

// stepSkip is why a step that Pages or sends is skipped as a whole at the time at, for an Alert Group of the Severity
// level level, empty when it is not, and the On-call of its Schedule when it has one (C-32.FR-14): its Severity
// condition not met (severity), outside the Working hours of its chain, which hours reads, when it is limited to them
// (outside_working_hours), or a gap of its Schedule at at, which onCall finds, a Schedule deleted since included
// (schedule_gap); without onCall no Schedule is read. The running engine (walk) and the play (play.go) both take it.
func stepSkip(ctx context.Context, st runStep, level string, at time.Time,
	hours func(context.Context) (teams.WorkingHours, error), onCall onCallAt) (string, *schedules.Person, error) {
	if !routing.SeverityCondition(st.Condition).Meets(level) {
		return groups.SkipSeverity, nil, nil
	}
	if st.WorkingHoursOnly {
		wh, err := hours(ctx)
		if err != nil {
			return "", nil, err
		}
		if !wh.Contains(at) {
			return groups.SkipOutsideWorkingHours, nil, nil
		}
	}
	if st.Schedule != "" && onCall != nil {
		seg, err := onCall(ctx, st.Schedule, at)
		switch {
		case errors.Is(err, schedules.ErrNotFound):
			return groups.SkipScheduleGap, nil, nil
		case err != nil:
			return "", nil, fmt.Errorf("read the on-call of schedule %s: %w", st.Schedule, err)
		case seg.User == nil:
			return groups.SkipScheduleGap, nil, nil
		}
		return "", seg.User, nil
	}
	return "", nil, nil
}

// workingHours are the Working hours of the run's chain, read once per firing: those of the owning Team the chain had
// when the run started, else the Organization's (C-25.FR-9, P-73).
func (w *walk) workingHours(ctx context.Context) (teams.WorkingHours, error) {
	if w.hours != nil {
		return *w.hours, nil
	}
	wh, err := w.r.s.runWorkingHours(ctx, w.q, w.run.OwningTeamID.Int64)
	if err != nil {
		return teams.WorkingHours{}, err
	}
	w.hours = &wh
	return wh, nil
}

// WorkingHoursOfRun are the Working hours of a run whose chain had the owning Team owningTeam when it started, 0 for
// none, read in the transaction tx of its step, as a rule run's action reads them (Pages.FireRule).
func (s *Service) WorkingHoursOfRun(ctx context.Context, tx groups.DBTX, owningTeam int64) (teams.WorkingHours,
	error) {
	return s.runWorkingHours(ctx, queriesOver(tx), owningTeam)
}

// runWorkingHours are the Working hours of a run whose chain had the owning Team owningTeam when it started: that
// Team's, else the Organization's (C-25.FR-9, P-73), read through q.
func (s *Service) runWorkingHours(ctx context.Context, q workingHoursQueries, owningTeam int64) (teams.WorkingHours,
	error) {
	c := Chain{}
	if owningTeam != 0 {
		c.OwningTeam = &TeamRef{ID: owningTeam}
	}
	return s.workingHoursOn(ctx, q, c)
}

// people are the people a step names who may still be Paged, and a skip for each who became a Viewer or was disabled
// or deleted since the step was saved (C-32.FR-14, C-32.AC-15).
func (w *walk) people(ctx context.Context, st runStep) ([]int64, []groups.StepSkip, error) {
	if len(st.UserIDs) == 0 {
		return nil, nil, nil
	}
	rows, err := w.q.ListPeopleStates(ctx, dbgen.ListPeopleStatesParams{OrgID: w.r.s.orgID, Ids: st.UserIDs})
	if err != nil {
		return nil, nil, fmt.Errorf("read the people of step %d of run %s: %w", st.Number, w.run.PublicID, err)
	}
	ok, skipped := pageable(st.UserIDs, rows)
	var skips []groups.StepSkip
	for _, s := range skipped {
		skip := groups.StepSkip{ChainEntry: w.entry(st), Reason: s.reason}
		if u := s.user; u != nil {
			// A person who is no longer there at all is skipped without being named.
			skip.Person = &groups.PagedUser{ID: u.ID, PublicID: u.PublicID, Name: u.Name, Login: u.Login}
		}
		skips = append(skips, skip)
	}
	return ok, skips, nil
}

// personSkip is a person a step names who may not be Paged, and why; user is nil for one who no longer exists at all.
type personSkip struct {
	reason string
	user   *dbgen.ListPeopleStatesRow
}

// personSkipReason applies to the original step and each later direct-message action (C-32.FR-14).
func personSkipReason(status, role string) string {
	switch {
	case status == statusDisabled || status == statusDeleted:
		return groups.SkipDisabled
	case role == roleViewer:
		return groups.SkipViewer
	default:
		return ""
	}
}

// pageable are the people ids a step names, in their order, who may still be Paged as rows read them, and a skip of
// each who became a Viewer (viewer) or was disabled or deleted (disabled) since the step was saved (C-32.FR-14,
// C-32.AC-15). The running engine (walk) and the play (play.go) both take it.
func pageable(ids []int64, rows []dbgen.ListPeopleStatesRow) ([]int64, []personSkip) {
	byID := make(map[int64]dbgen.ListPeopleStatesRow, len(rows))
	for _, u := range rows {
		byID[u.ID] = u
	}
	var ok []int64
	var skips []personSkip
	for _, id := range ids {
		u, found := byID[id]
		reason := personSkipReason(u.Status, u.Role)
		if !found {
			reason = groups.SkipDisabled
		}
		if reason == "" {
			ok = append(ok, id)
			continue
		}
		skip := personSkip{reason: reason}
		if found {
			skip.user = &u
		}
		skips = append(skips, skip)
	}
	return ok, skips
}

// record writes a step the run made or skipped, for "How it went", at the time it was due: a firing that catches up
// after downtime records each step at its own time.
func (w *walk) record(ctx context.Context, st runStep, outcome, reason string) error {
	if err := w.q.InsertRunStep(ctx, dbgen.InsertRunStepParams{OrgID: w.r.s.orgID, RunID: w.run.ID,
		Number: int32(st.Number), Kind: st.Kind, At: w.at, Outcome: outcome, //nolint:gosec // G115: at most 20
		Reason: pgtype.Text{String: reason, Valid: reason != ""}}); err != nil {
		return fmt.Errorf("record step %d of run %s: %w", st.Number, w.run.PublicID, err)
	}
	w.made++
	return nil
}

// wait saves the run at its next step and sets its timer at next, the end of a wait.
func (w *walk) wait(ctx context.Context, idx int, repeats map[string]int, next time.Time) error {
	if err := w.save(ctx, idx, repeats, RunRunning); err != nil {
		return err
	}
	if err := w.q.UpsertRunTimer(ctx, dbgen.UpsertRunTimerParams{OrgID: w.r.s.orgID, EscalationRunID: w.run.ID,
		Deadline: next, Now: w.now}); err != nil {
		return fmt.Errorf("set the timer of run %s: %w", w.run.PublicID, err)
	}
	if err := w.q.NotifyRunTimers(ctx, groups.TimersChannel); err != nil {
		return fmt.Errorf("wake the timer workers: %w", err)
	}
	return nil
}

// ranOut marks the run run out after its last step and removes its timer.
func (w *walk) ranOut(ctx context.Context, idx int, repeats map[string]int, p *groups.ChainProgress) error {
	if err := w.save(ctx, idx, repeats, RunRanOut); err != nil {
		return err
	}
	if err := w.q.DeleteRunTimers(ctx, dbgen.DeleteRunTimersParams{OrgID: w.r.s.orgID,
		RunIds: []int64{w.run.ID}}); err != nil {
		return fmt.Errorf("delete the timer of run %s: %w", w.run.PublicID, err)
	}
	p.RanOut = true
	return nil
}

func (w *walk) save(ctx context.Context, idx int, repeats map[string]int, state string) error {
	b, err := json.Marshal(repeats)
	if err != nil {
		return fmt.Errorf("encode the repeats of run %s: %w", w.run.PublicID, err)
	}
	p := dbgen.SaveRunParams{OrgID: w.r.s.orgID, ID: w.run.ID, StepIndex: int32(idx), //nolint:gosec // G115: bounded
		Repeats: b, State: state}
	if state != RunRunning {
		p.EndedAt = pgtype.Timestamptz{Time: w.now, Valid: true}
	}
	if err := w.q.SaveRun(ctx, p); err != nil {
		return fmt.Errorf("save run %s: %w", w.run.PublicID, err)
	}
	return nil
}

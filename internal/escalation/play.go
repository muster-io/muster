// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package escalation

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/escalation/dbgen"
	"github.com/muster-io/muster/internal/gateways"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/notificationrules"
	"github.com/muster-io/muster/internal/publicid"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/schedules"
	"github.com/muster-io/muster/internal/teams"
)

// The play of Escalation chains (C-42.FR-8, FR-9; ADR-0018): the runs of chains computed at once from a chosen start
// as if nobody acknowledged, with no run, step, timer, Page, rule run or call written, nothing sent, nothing logged and
// nothing counted. It reads the chains and their steps, Schedules, Notification rules, Account links and gateway
// contacts as they are, in one read-only transaction that sees one snapshot and that a write would fail, and decides
// each step by the functions the running engine takes — stepSkip, pageable, repeatTo, destinationSkip, teamOf,
// gatewaySkip and contactSkip, notificationrules.Plan over the rule a run would take, delivery's targets of a Page and
// groups.MentionOutcome — never by a copy, so that a change of the engine changes the play. A step that Pages people
// shows a Page only where their rules Mention someone at once, naming those, as the engine makes it; each later
// Mention and each call is an action of a rule at its own moment. Its moments are the start plus the waits: no clock
// is read for them and none moves. Every firing of a play is on time, so no step is held as a late firing holds it
// (walk.holdFor). The passes of a repeat after its first are folded into one entry with their count: only the steps
// of the first pass are decided, and those of the folded passes count toward MaxStepsPerRun as a run counts them,
// since a step skipped or made takes as long and counts the same. A chain runs out after its last step or at
// MaxStepsPerRun, as a run does, and the Alert Group would be Unclaimed once the last chain played ran out
// (C-32.FR-7). A chain that several plays name runs once with all their origins as its sources (P-70), in the order
// ListChainSources gives a run its sources.
//
// The offers of a Destination (C-42.FR-7) are the chains that would run on an Alert Group of a Severity level and
// Page in it: those of the Routes that name it and, where the source's Route delivers to the Teams and runs their
// chains, those of the Teams that name it, each whose Severity condition the level meets and whose Pages by Mention
// the play would make in its Threads (pagedIn, by the same targets and teamOf as a play). A play without chains plays
// every offer of its Destination, read in its own transaction, so that "All chains" plays the offers listed.

// The kinds of an entry of a play's timeline (ChainPlayEntry).
const (
	PlayPage          = "page"
	PlayRuleAction    = "rule_action"
	PlayCall          = "call"
	PlayDirectMessage = "direct_message"
	PlaySkipped       = "skipped"
	PlayNotReached    = "not_reached"
	PlayWebhook       = "webhook"
	PlayRepeats       = "repeats"
)

// The kinds of whom a Page of a play names, and the actions of a Notification rule.
const (
	TargetOnCall   = "on_call"
	TargetPeople   = "people"
	TargetTeam     = "team"
	TargetEveryone = "everyone"
	ActionMention  = notificationrules.KindMention
	ActionCall     = notificationrules.KindCall
)

// readOnly is the statement that makes the transaction of a play read-only and REPEATABLE READ, its first, so that
// every read of the play sees one snapshot.
const readOnly = "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY"

// MaxPlays is the most chains a play takes, as the plays of createDestinationChainPlay: a play of every offer of a
// Destination with more is refused, so that the cost of a play stays bounded.
const MaxPlays = 50

// The kinds of the origin of a chain offered: the Route or the Team whose naming of it makes it run.
const (
	OriginRoute = "route"
	OriginTeam  = "team"
)

// PlayChain is a chain to play, by public_id, with its origin: the Route or the Team, by public_id, whose naming of
// the chain makes it run (C-32.FR-4), one of them.
type PlayChain struct {
	Chain string
	Route string
	Team  string
}

// PlaySource resolves the Severity level and Route of the source in the snapshot of the play or its offers.
// When set, it supplies Level and Route instead of the values on the input.
type PlaySource func(ctx context.Context, tx DBTX) (level, route string, err error)

// PlayInput is a play: its chains, the Severity level of the Alert Group, the start — the zero time for the business
// clock's now —, Route, the public_id of the Route of the source's Alert Group, whose Destinations a Team's chain
// Pages in where the Team's reach none (C-32.FR-8), empty for none, and Destination, the public_id of the Destination
// whose every offer a play without chains plays ("All chains", C-42.FR-8).
type PlayInput struct {
	Source      PlaySource
	Plays       []PlayChain
	Level       string
	Start       time.Time
	Route       string
	Destination string
}

// OffersInput asks for the offers of the Destination, by public_id, at the Severity level, with Route, the public_id
// of the source's Route as PlayInput takes it, which decides whether the Teams' chains would run.
type OffersInput struct {
	Source      PlaySource
	Destination string
	Level       string
	Route       string
}

// PlayOffers lists the chains offered at the resolved Severity level.
type PlayOffers struct {
	Level string
	Items []PlayOffer
}

// PlayOffer is a chain offered (ChainPlayOffer): the chain, its origin, and every Destination whose Threads its Pages
// would be made in, by name, the Destination asked for among them.
type PlayOffer struct {
	Chain        PlayChainRef
	Origin       PlayOrigin
	Destinations []PlayDestination
}

// PlayOrigin is the Route or the Team, by its kind, whose naming of a chain offered makes it run.
type PlayOrigin struct {
	Kind     string
	PublicID string
	Name     string
}

// Play is the timeline of a play (ChainPlay): its moments in order from the start, and when the Alert Group would be
// Unclaimed — once the last chain played ran out —, nil for none played. RepeatsWithoutEnd says that a chain repeats
// until the step limit of a run, MaxStepsPerRun, ends it.
type Play struct {
	Start             time.Time
	Moments           []PlayMoment
	UnclaimedAt       *time.Time
	RepeatsWithoutEnd bool
}

// PlayMoment is a moment of the timeline: its time, its offset from the start, and what happens then, by chain name.
type PlayMoment struct {
	At      time.Time
	Offset  time.Duration
	Entries []PlayEntry
}

// PlayEntry is what a step makes or skips at a moment (ChainPlayEntry): its kind, its chain and step; for a Page its
// importance, whom it names and the Destinations whose Threads it would be made in; for an action of a person's
// Notification rule the person, the action and, for a call, the gateway; the reason of a skip or of a person not
// reached; the passes of a repeat after its first.
type PlayEntry struct {
	Kind                    string
	Chain                   PlayChainRef
	Step                    int
	Importance              string
	Target                  *PlayTarget
	Destinations            []PlayDestination
	Person                  *UserRef
	Action                  string
	Messenger               string
	DirectUnreachableReason string
	Gateway                 *GatewayRef
	Reason                  string
	Count                   int
}

// PlayChainRef names the chain of an entry.
type PlayChainRef struct {
	PublicID string
	Name     string
}

// PlayTarget is whom a Page of a play names: the On-call of a Schedule, chosen people, a Team by its Team mention or
// everyone in the chat by its word.
type PlayTarget struct {
	Kind     string
	Schedule *ScheduleRef
	People   []UserRef
	Team     *TeamRef
	Everyone string
}

// PlayDestination is a Destination in whose Thread a Page would be made, or that a webhook step would send to.
type PlayDestination struct {
	PublicID string
	Name     string
	Type     string
}

// PlayTargets finds where the Pages of a play would go, with no Alert Group, read through tx: the Destinations of the
// Route routeID and the Teams teams at the Severity level level that would carry the Page r, each with whom it reaches
// (*delivery.Service).PlayTargets, the targets PageTargets finds for an Alert Group, fitted to each reply.
type PlayTargets interface {
	PlayTargets(ctx context.Context, tx groups.DBTX, routeID int64, teams []int64, level string,
		r groups.PageRequest) (groups.PlayTargets, error)
}

// RuleSets read the Notification rule a person has for an importance, as a run of it would take it, without starting
// one: (*notificationrules.Runs).EffectiveAt.
type RuleSets interface {
	EffectiveAt(ctx context.Context, db notificationrules.DBTX, userID int64, importance string) (
		[]notificationrules.Action, error)
}

// playQueries are the reads of a play.
type playQueries interface {
	Queries
	SnapshotSteps(ctx context.Context, arg dbgen.SnapshotStepsParams) ([]dbgen.SnapshotStepsRow, error)
	ListPeopleStates(ctx context.Context, arg dbgen.ListPeopleStatesParams) ([]dbgen.ListPeopleStatesRow, error)
	GetStepDestination(ctx context.Context, arg dbgen.GetStepDestinationParams) (dbgen.GetStepDestinationRow, error)
	GetPlayRouteID(ctx context.Context, arg dbgen.GetPlayRouteIDParams) (int64, error)
	ListPlayOffers(ctx context.Context, arg dbgen.ListPlayOffersParams) ([]dbgen.ListPlayOffersRow, error)
}

// Player plays the Organization's chains.
type Player struct {
	s       *Service
	read    func(ctx context.Context, f func(tx DBTX, q playQueries) error) error
	onCalls OnCalls
	calls   CallTargets
	targets PlayTargets
	rules   RuleSets
	links   DirectTargets
}

// PlayerConfig is what a play reads: the main pool, in whose read-only transaction it reads everything, the On-call of
// the Schedules, the Notification gateways and the contacts there, where Pages go, and the Notification rules. Without
// OnCalls a Schedule has no gap and Pages no one; without Calls a call reaches no one; without Targets a Page has no
// Destination; without Rules nobody is Paged by Mention, as the engine Pages nobody without its rule runs.
type PlayerConfig struct {
	DB      db.Beginner
	OnCalls OnCalls
	Calls   CallTargets
	Targets PlayTargets
	Rules   RuleSets
	Links   DirectTargets
}

// Player returns the plays of the chains of s.
func (s *Service) Player(cfg PlayerConfig) *Player {
	return &Player{s: s, read: readOnlyOn(cfg.DB), onCalls: cfg.OnCalls, calls: cfg.Calls, targets: cfg.Targets,
		rules: cfg.Rules, links: cfg.Links}
}

// readOnlyOn runs f in a transaction of b made read-only before its first read, so that a write fails it, and
// REPEATABLE READ, so that all its reads — the chains read by withSteps and their steps read by SnapshotSteps, and the
// offers of a play of every offer and the chains resolved after them, included — see the configuration in one
// snapshot, as it is when the play is made (C-42.FR-9); it is rolled back at its end.
func readOnlyOn(b db.Beginner) func(ctx context.Context, f func(tx DBTX, q playQueries) error) error {
	return func(ctx context.Context, f func(tx DBTX, q playQueries) error) error {
		tx, err := b.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin the play: %w", err)
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		if _, err := tx.Exec(ctx, readOnly); err != nil {
			return fmt.Errorf("make the play read-only: %w", err)
		}
		return f(tx, queriesOver(tx))
	}
}

// Play plays the chains of in from in.Start, each as a run of it would go with nobody acknowledging (C-42.FR-8): the
// moments of all of them on one timeline, ordered by time, then by chain name, each chain's entries in the order it
// makes them, and when the Alert Group would be Unclaimed. A chain that does not exist, or that its Route or Team does
// not name, is unknown_id at its play; a play with neither or both of a Route and a Team is required or unsupported;
// one chain named twice from the same origin, or from two Routes, is duplicate. A play without chains and with a
// Destination plays every offer of the Destination (playsOf), read in the same transaction, none when it has none.
// Nothing is written, sent or counted.
func (p *Player) Play(ctx context.Context, in PlayInput) (Play, error) {
	start := in.Start.UTC()
	if in.Start.IsZero() {
		start = p.s.clock.Now().UTC()
	}
	out := Play{Start: start, Moments: []PlayMoment{}}
	var entries []timed
	var last *time.Time
	err := p.read(ctx, func(tx DBTX, q playQueries) error {
		if in.Source != nil {
			var err error
			in.Level, in.Route, err = in.Source(ctx, tx)
			if err != nil {
				return err
			}
		}
		r := &playReads{p: p, tx: tx, q: q, dests: map[int64]PlayDestination{}}
		if len(in.Plays) == 0 && in.Destination != "" {
			offers, err := r.offers(ctx, OffersInput{Destination: in.Destination, Level: in.Level, Route: in.Route})
			if err != nil {
				return err
			}
			if in.Plays, err = playsOf(offers, in.Route); err != nil {
				return err
			}
		}
		chains, err := p.resolve(ctx, q, in)
		if err != nil {
			return err
		}
		for _, c := range chains {
			cp := &chainPlay{r: r, c: c, level: in.Level}
			ranOut, capped, err := cp.run(ctx, start)
			if err != nil {
				return err
			}
			entries = append(entries, cp.out...)
			if last == nil || ranOut.After(*last) {
				last = &ranOut
			}
			out.RepeatsWithoutEnd = out.RepeatsWithoutEnd || capped
		}
		return nil
	})
	if err != nil {
		return Play{}, err
	}
	out.UnclaimedAt = last
	out.Moments = momentsOf(start, entries)
	return out, nil
}

// Offers are the chains that would run on an Alert Group of the Severity level in.Level and Page in the Destination
// in.Destination (C-42.FR-7), read in a read-only transaction that writes nothing (offers); an unknown Destination has
// none.
func (p *Player) Offers(ctx context.Context, in OffersInput) (PlayOffers, error) {
	var out PlayOffers
	err := p.read(ctx, func(tx DBTX, q playQueries) error {
		var err error
		if in.Source != nil {
			in.Level, in.Route, err = in.Source(ctx, tx)
			if err != nil {
				return err
			}
		}
		out.Level = in.Level
		out.Items, err = (&playReads{p: p, tx: tx, q: q, dests: map[int64]PlayDestination{}}).offers(ctx, in)
		return err
	})
	if err != nil {
		return PlayOffers{}, err
	}
	return out, nil
}

// offers are the chains that the Routes naming the Destination name and, where the Route in.Route — any Route without
// one — delivers to the Teams and runs their chains, those that the Teams naming it name (ListPlayOffers), each whose
// Severity condition the level meets and that Pages by Mention in the Destination by a step whose own condition the
// level meets (pagedIn), each from its origin, in the order of ListPlayOffers. A chain that no longer exists or is no
// longer named when it is resolved is not offered.
func (r *playReads) offers(ctx context.Context, in OffersInput) ([]PlayOffer, error) {
	out := []PlayOffer{}
	dest := canonical(publicid.Destination, in.Destination)
	if dest == "" {
		return out, nil
	}
	rows, err := r.q.ListPlayOffers(ctx, dbgen.ListPlayOffersParams{OrgID: r.p.s.orgID, Destination: dest,
		Route: canonical(publicid.Route, in.Route)})
	if err != nil {
		return nil, fmt.Errorf("list the escalation chains of destination %s: %w", dest, err)
	}
	for _, row := range rows {
		if !routing.SeverityCondition(row.SeverityCondition).Meets(in.Level) {
			continue
		}
		play := PlayChain{Chain: row.ChainPublicID, Route: row.OriginPublicID}
		if row.Kind == OriginTeam {
			play = PlayChain{Chain: row.ChainPublicID, Team: row.OriginPublicID}
		}
		chains, err := r.p.resolve(ctx, r.q, PlayInput{Plays: []PlayChain{play}, Route: in.Route})
		if _, gone := errors.AsType[*FieldError](err); gone {
			continue
		}
		if err != nil {
			return nil, err
		}
		dests, err := r.pagedIn(ctx, chains[0], in.Level)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(dests, func(d PlayDestination) bool { return d.PublicID == dest }) {
			continue
		}
		out = append(out, PlayOffer{Chain: PlayChainRef{PublicID: row.ChainPublicID, Name: row.ChainName},
			Origin: PlayOrigin{Kind: row.Kind, PublicID: row.OriginPublicID, Name: row.OriginName}, Destinations: dests})
	}
	return out, nil
}

// pagedIn are the Destinations whose Threads the Pages by Mention of the chain c would be made in at the level, by
// name, as its play makes them: for a step that Pages the On-call or chosen people the targets of a Page, and for a
// step for the Team or everyone in the chat the targets of whom teamOf says it Pages, which only a Destination whose
// Connection can mention it takes; none for a step whose own Severity condition the level does not meet, which the
// play skips as the engine does (stepSkip), and none for a chain whose steps only call through a gateway, send to an
// outgoing webhook, wait or repeat. Each kind of Page is asked once.
func (r *playReads) pagedIn(ctx context.Context, c *playChain, level string) ([]PlayDestination, error) {
	cp := &chainPlay{r: r, c: c, level: level}
	owner := int64(0)
	if t := c.chain.OwningTeam; t != nil {
		owner = t.ID
	}
	var asked []groups.PageRequest
	var targets []groups.PageTarget
	for _, st := range reachableSteps(c.steps) {
		if !routing.SeverityCondition(st.Condition).Meets(level) {
			continue
		}
		var req groups.PageRequest
		switch st.Kind {
		case KindPageOnCall:
			// The On-call depends on the start of the play.
		case KindPagePeople:
			ok, err := cp.mentionsPeople(ctx, st)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		case KindPageTeam:
			team, everyone, ok := teamOf(StepRef{TeamID: st.TeamID, Everyone: st.Everyone}, owner, c.sources)
			if !ok {
				continue
			}
			req.Team, req.Everyone = team, everyone
		default:
			continue
		}
		if slices.ContainsFunc(asked, func(a groups.PageRequest) bool {
			return a.Team == req.Team && a.Everyone == req.Everyone
		}) {
			continue
		}
		asked = append(asked, req)
		replies, err := cp.targets(ctx, req)
		if err != nil {
			return nil, err
		}
		// Offers need the Destinations alone, before a play resolves the people of a Page.
		for _, t := range replies(nil) {
			if !slices.ContainsFunc(targets, func(x groups.PageTarget) bool { return x.DestinationID == t.DestinationID }) {
				targets = append(targets, t)
			}
		}
	}
	return cp.destinations(ctx, targets)
}

// reachableSteps is the prefix a run visits before its step limit. A repeat only goes back, so each newly
// reached step extends that prefix by one. Count folded passes as run does.
func reachableSteps(steps []runStep) []runStep {
	repeats := map[string]int{}
	last := 0
	for idx, made := 0, 0; idx < len(steps) && made < MaxStepsPerRun; made++ {
		last = max(last, idx+1)
		st := steps[idx]
		if st.Kind == KindRepeat {
			idx = repeatTo(steps, repeats, st, idx)
		} else {
			idx++
		}
	}
	return steps[:last]
}

// mentionsPeople reports whether any person a step can Page has a Mention in their rule, even after a wait.
func (c *chainPlay) mentionsPeople(ctx context.Context, st runStep) (bool, error) {
	if c.r.p.rules == nil {
		return false, nil
	}
	rows, err := c.peopleStates(ctx, st)
	if err != nil {
		return false, err
	}
	ids, _ := pageable(st.UserIDs, rows)
	for _, id := range ids {
		actions, err := c.r.rule(ctx, id, st.Importance)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(actions, func(a notificationrules.Action) bool { return a.Kind == ActionMention }) {
			return true, nil
		}
	}
	return false, nil
}

// playsOf are the plays of every offer ("All chains", C-42.FR-8): a chain offered from several Routes is played once,
// from the Route route — the source's — where it is one of them, else from the first, since an Alert Group has one
// Route and a play refuses one chain from two Routes; more than MaxPlays is too_long at /plays.
func playsOf(offers []PlayOffer, route string) ([]PlayChain, error) {
	from := map[string]string{}
	distinct := map[string]bool{}
	for _, o := range offers {
		distinct[o.Chain.PublicID] = true
		if o.Origin.Kind != OriginRoute {
			continue
		}
		if r, ok := from[o.Chain.PublicID]; !ok || (r != route && o.Origin.PublicID == route) {
			from[o.Chain.PublicID] = o.Origin.PublicID
		}
	}
	var out []PlayChain
	for _, o := range offers {
		switch {
		case o.Origin.Kind == OriginTeam:
			out = append(out, PlayChain{Chain: o.Chain.PublicID, Team: o.Origin.PublicID})
		case from[o.Chain.PublicID] == o.Origin.PublicID:
			out = append(out, PlayChain{Chain: o.Chain.PublicID, Route: o.Origin.PublicID})
		}
	}
	if len(distinct) > MaxPlays {
		return nil, &FieldError{Pointer: "/plays", Code: CodeTooLong, Detail: fmt.Sprintf(
			"%d Escalation chains would be played; name at most %d in plays.", len(distinct), MaxPlays)}
	}
	return out, nil
}

// timed is an entry at its moment.
type timed struct {
	at time.Time
	e  PlayEntry
}

// momentsOf groups the entries into moments from start, by time, then by chain name and public_id, each chain's
// entries in the order it made them.
func momentsOf(start time.Time, entries []timed) []PlayMoment {
	slices.SortStableFunc(entries, func(a, b timed) int {
		return cmp.Or(a.at.Compare(b.at), strings.Compare(strings.ToLower(a.e.Chain.Name), strings.ToLower(b.e.Chain.Name)),
			strings.Compare(a.e.Chain.PublicID, b.e.Chain.PublicID))
	})
	out := []PlayMoment{}
	for _, x := range entries {
		if n := len(out); n == 0 || !out[n-1].At.Equal(x.at) {
			out = append(out, PlayMoment{At: x.at, Offset: x.at.Sub(start), Entries: []PlayEntry{}})
		}
		m := &out[len(out)-1]
		m.Entries = append(m.Entries, x.e)
	}
	return out
}

// playChain is a chain to play: the chain with its steps as a read names them, its steps as a run takes them, its
// sources — the Route and the Teams whose naming of it makes it run —, the Route and the Teams whose Destinations its
// Pages go to, and the Teams it may name by id.
type playChain struct {
	chain    Chain
	steps    []runStep
	sources  []groups.PageSource
	routeID  int64
	teams    []int64
	refs     map[int64]TeamRef
	hasRoute bool
	// teamRoute is the source's Route for Team offers combined with a different Route in "All chains".
	teamRoute *int64
}

// field is the field error of the play at index i.
func field(i int, name, code, detail string) error {
	return &FieldError{Pointer: "/plays/" + strconv.Itoa(i) + "/" + name, Code: code, Detail: detail}
}

// resolve reads the chains of the plays of in with their steps, and checks each origin: the Route or the Team, one of
// them, that names the chain. The plays of one chain are one run with all their origins (P-70).
func (p *Player) resolve(ctx context.Context, q playQueries, in PlayInput) ([]*playChain, error) {
	org := p.s.orgID
	byID := map[int64]*playChain{}
	var order []*playChain
	for i, pl := range in.Plays {
		route, team := strings.TrimSpace(pl.Route), strings.TrimSpace(pl.Team)
		switch {
		case route == "" && team == "":
			return nil, field(i, "route_id", CodeRequired, "Name the Route or the Team whose naming of the chain runs it.")
		case route != "" && team != "":
			return nil, field(i, "team_id", CodeUnsupported, "A play has a Route or a Team, not both.")
		}
		id, err := publicid.Parse(publicid.EscalationChain, pl.Chain)
		if err != nil {
			return nil, field(i, "chain_id", CodeUnknownID, "No such Escalation chain.")
		}
		row, err := q.GetChain(ctx, dbgen.GetChainParams{OrgID: org, PublicID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, field(i, "chain_id", CodeUnknownID, "No such Escalation chain.")
		}
		if err != nil {
			return nil, fmt.Errorf("read the escalation chain %s: %w", id, err)
		}
		c := byID[row.ID]
		if c == nil {
			c = &playChain{chain: chainOf(chainRow(row)), refs: map[int64]TeamRef{}}
			if t := c.chain.OwningTeam; t != nil {
				c.refs[t.ID] = *t
			}
			byID[row.ID] = c
			order = append(order, c)
		}
		if route != "" {
			if err := p.routeOrigin(ctx, q, i, c, canonical(publicid.Route, route)); err != nil {
				return nil, err
			}
			continue
		}
		if err := p.teamOrigin(ctx, q, i, c, canonical(publicid.Team, team)); err != nil {
			return nil, err
		}
	}
	if len(order) == 0 {
		return nil, nil
	}
	fallback := int64(0)
	if id := canonical(publicid.Route, in.Route); id != "" {
		r, err := q.GetPlayRouteID(ctx, dbgen.GetPlayRouteIDParams{OrgID: org, PublicID: id})
		switch {
		case err == nil:
			fallback = r
		case !errors.Is(err, pgx.ErrNoRows):
			return nil, fmt.Errorf("read the route of the play: %w", err)
		}
	}
	list := make([]Chain, len(order))
	ids := make([]int64, len(order))
	for i, c := range order {
		if !c.hasRoute {
			c.routeID = fallback
		} else if in.Destination != "" && len(c.teams) > 0 && c.routeID != fallback {
			c.teamRoute = &fallback
		}
		sortSources(c)
		list[i], ids[i] = c.chain, c.chain.ID
	}
	if err := p.s.withSteps(ctx, q, list); err != nil {
		return nil, err
	}
	snapshot, err := q.SnapshotSteps(ctx, dbgen.SnapshotStepsParams{OrgID: org, ChainIds: ids})
	if err != nil {
		return nil, fmt.Errorf("read the steps of the escalation chains: %w", err)
	}
	for i, c := range order {
		c.chain.Steps = list[i].Steps
		for _, row := range snapshot {
			if row.ChainID == c.chain.ID {
				c.steps = append(c.steps, stepOfSnapshot(row))
			}
		}
	}
	return order, nil
}

// sortSources orders the sources of c as ListChainSources orders those of a run — by kind, the Route's before the
// Teams', then by Team id —, whatever order the plays named them in, and its Teams by id, so that whom teamOf takes,
// the first Team among the sources, is the Team the running engine takes.
func sortSources(c *playChain) {
	slices.SortStableFunc(c.sources, func(a, b groups.PageSource) int {
		return cmp.Or(strings.Compare(a.Kind, b.Kind), cmp.Compare(a.TeamID, b.TeamID))
	})
	slices.Sort(c.teams)
}

// routeOrigin adds to c the Route routeID, by public_id, as its source, when it names the chain: the play at index i
// is unknown_id otherwise, and duplicate when c has a Route already.
func (p *Player) routeOrigin(ctx context.Context, q playQueries, i int, c *playChain, routeID string) error {
	rows, err := q.ListRouteReferrers(ctx, dbgen.ListRouteReferrersParams{OrgID: p.s.orgID,
		ChainIds: []int64{c.chain.ID}})
	if err != nil {
		return fmt.Errorf("list the routes of the escalation chain %s: %w", c.chain.PublicID, err)
	}
	at := slices.IndexFunc(rows, func(r dbgen.ListRouteReferrersRow) bool { return r.PublicID == routeID })
	switch {
	case at < 0:
		return field(i, "route_id", CodeUnknownID, "No Route with this id names the Escalation chain.")
	case c.hasRoute && c.routeID == rows[at].ID:
		return field(i, "chain_id", CodeDuplicate, "The chain is played from this Route already.")
	case c.hasRoute:
		return field(i, "route_id", CodeDuplicate,
			"The chain is played from another Route already: an Alert Group has one Route.")
	}
	c.hasRoute, c.routeID = true, rows[at].ID
	c.sources = append(c.sources, groups.PageSource{Kind: groups.PageSourceRoute})
	return nil
}

// teamOrigin adds to c the Team teamID, by public_id, as its source, when it names the chain: the play at index i is
// unknown_id otherwise, and duplicate when c has that Team already.
func (p *Player) teamOrigin(ctx context.Context, q playQueries, i int, c *playChain, teamID string) error {
	rows, err := q.ListTeamReferrers(ctx, dbgen.ListTeamReferrersParams{OrgID: p.s.orgID,
		ChainIds: []int64{c.chain.ID}})
	if err != nil {
		return fmt.Errorf("list the teams of the escalation chain %s: %w", c.chain.PublicID, err)
	}
	at := slices.IndexFunc(rows, func(r dbgen.ListTeamReferrersRow) bool { return r.PublicID == teamID })
	switch {
	case at < 0:
		return field(i, "team_id", CodeUnknownID, "No Team with this id names the Escalation chain.")
	case slices.Contains(c.teams, rows[at].ID):
		return field(i, "chain_id", CodeDuplicate, "The chain is played from this Team already.")
	}
	t := rows[at]
	c.teams = append(c.teams, t.ID)
	c.refs[t.ID] = TeamRef{ID: t.ID, PublicID: t.PublicID, Name: t.Name, Slug: t.Slug}
	c.sources = append(c.sources, groups.PageSource{Kind: groups.PageSourceTeam, TeamID: t.ID})
	return nil
}

// playReads are the reads of one play, shared by its chains: the transaction, its queries, and what was read so far —
// the Destinations named, the rule of each person by importance, and the gateway of each call with the people who have
// a confirmed contact there —, each read once per play, since its snapshot does not change.
type playReads struct {
	p     *Player
	tx    DBTX
	q     playQueries
	dests map[int64]PlayDestination
	rules map[ruleKey][]notificationrules.Action
	calls map[callKey]gateways.CallTarget
}

// ruleKey is the rule of a person for an importance.
type ruleKey struct {
	user       int64
	importance string
}

// callKey is the gateway of a call, by id or public_id, with the people it calls.
type callKey struct {
	id       int64
	publicID string
	people   string
}

// rule is the rule of the person user for the importance as a run of it would take it (EffectiveAt), read once per
// play.
func (r *playReads) rule(ctx context.Context, user int64, importance string) ([]notificationrules.Action, error) {
	k := ruleKey{user: user, importance: importance}
	if a, ok := r.rules[k]; ok {
		return a, nil
	}
	a, err := r.p.rules.EffectiveAt(ctx, r.tx, user, importance)
	if err != nil {
		return nil, err
	}
	if r.rules == nil {
		r.rules = map[ruleKey][]notificationrules.Action{}
	}
	r.rules[k] = a
	return a, nil
}

// chainPlay is the play of one chain: its entries in the order it makes them.
type chainPlay struct {
	r     *playReads
	c     *playChain
	level string
	hours *teams.WorkingHours
	out   []timed
}

// fold is the repeat whose passes after its first the timeline folds into the entry at index entry of the play.
type fold struct {
	entry int
	step  int
}

// run plays the chain from start as walk makes its run, every firing on time: a wait moves the time on by its
// length, a repeat goes back by repeatTo, and a step that Pages or sends is decided at its time — those of the passes
// of a repeat after its first only counted, the passes folded into one repeats entry. It returns when the chain ran
// out, after its last step or at MaxStepsPerRun, and whether it reached MaxStepsPerRun.
func (c *chainPlay) run(ctx context.Context, start time.Time) (time.Time, bool, error) {
	list := c.c.steps
	repeats := map[string]int{}
	idx, at, made := 0, start, int64(0)
	var folded *fold
	for {
		if idx >= len(list) {
			return at, false, nil
		}
		if made >= MaxStepsPerRun {
			return at, true, nil
		}
		st := list[idx]
		made++
		switch st.Kind {
		case KindWait:
			at = at.Add(time.Duration(st.WaitSeconds) * time.Second)
			idx++
		case KindRepeat:
			next := repeatTo(list, repeats, st, idx)
			back := next <= idx
			switch {
			case folded == nil && back:
				c.add(at, c.entry(st, PlayRepeats))
				c.out[len(c.out)-1].e.Count = 1
				folded = &fold{entry: len(c.out) - 1, step: st.Number}
			case folded != nil && folded.step == st.Number && back:
				c.out[folded.entry].e.Count++
			case folded != nil && folded.step == st.Number:
				folded = nil
			}
			idx = next
		default:
			if folded == nil {
				if err := c.step(ctx, st, at); err != nil {
					return at, false, err
				}
			}
			idx++
		}
	}
}

// add adds the entry e at the time at.
func (c *chainPlay) add(at time.Time, e PlayEntry) {
	c.out = append(c.out, timed{at: at, e: e})
}

// entry is an entry of the kind for the step st of the chain.
func (c *chainPlay) entry(st runStep, kind string) PlayEntry {
	return PlayEntry{Kind: kind, Chain: PlayChainRef{PublicID: c.c.chain.PublicID, Name: c.c.chain.Name},
		Step: st.Number}
}

// skipped is the entry of a skip of the step st, or of the person of a step.
func (c *chainPlay) skipped(at time.Time, st runStep, reason string, person *UserRef) {
	e := c.entry(st, PlaySkipped)
	e.Reason, e.Person = reason, person
	c.add(at, e)
}

// named is the step of the chain numbered n as a read names what it names; nil for none.
func (c *chainPlay) named(n int) *Step {
	for i := range c.c.chain.Steps {
		if c.c.chain.Steps[i].Number == n {
			return &c.c.chain.Steps[i]
		}
	}
	return nil
}

// workingHours are the Working hours of the chain, read once: its owning Team's, else the Organization's (C-25.FR-9).
func (c *chainPlay) workingHours(ctx context.Context) (teams.WorkingHours, error) {
	if c.hours != nil {
		return *c.hours, nil
	}
	owner := int64(0)
	if t := c.c.chain.OwningTeam; t != nil {
		owner = t.ID
	}
	wh, err := c.r.p.s.runWorkingHours(ctx, c.r.q, owner)
	if err != nil {
		return teams.WorkingHours{}, err
	}
	c.hours = &wh
	return wh, nil
}

// onCall is the On-call of a Schedule at t through the play's transaction, nil without OnCalls.
func (c *chainPlay) onCall() onCallAt {
	if c.r.p.onCalls == nil {
		return nil
	}
	return func(ctx context.Context, schedule string, t time.Time) (schedules.Segment, error) {
		return c.r.p.onCalls.OnCallAtIn(ctx, c.r.tx, schedule, t)
	}
}

// person is a person a play names, by id, with their name and login.
type person struct {
	id  int64
	ref UserRef
}

// step decides the step st at its time at as the run would (walk.page, Pages.MakeStep): skipped whole by stepSkip,
// each person it names who may not be Paged skipped (pageable), then the Page of the On-call, of the people or of the
// Team or everyone, or the calls, with the actions of each person's rule.
func (c *chainPlay) step(ctx context.Context, st runStep, at time.Time) error {
	if st.Kind == KindWebhook {
		return c.webhook(ctx, st, at)
	}
	reason, onCall, err := stepSkip(ctx, st, c.level, at, c.workingHours, c.onCall())
	if err != nil {
		return err
	}
	if reason != "" {
		c.skipped(at, st, reason, nil)
		return nil
	}
	people, err := c.people(ctx, st, at)
	if err != nil {
		return err
	}
	if len(st.UserIDs) > 0 && len(people) == 0 {
		return nil
	}
	named := c.named(st.Number)
	target := &PlayTarget{Kind: TargetPeople}
	if st.Schedule != "" {
		target.Kind, people = TargetOnCall, nil
		if named != nil {
			target.Schedule = named.Schedule
		}
		if onCall != nil {
			people = []person{{id: onCall.ID, ref: UserRef{PublicID: onCall.PublicID, Name: onCall.Name,
				Login: onCall.Login, Role: onCall.Role, Status: onCall.Status}}}
		}
	}
	for _, x := range people {
		target.People = append(target.People, x.ref)
	}
	switch st.Kind {
	case KindPageTeam:
		return c.pageTeam(ctx, st, named, at)
	case KindCall:
		return c.call(ctx, st, target, people, at)
	case KindPageOnCall, KindPagePeople:
		return c.page(ctx, st, target, people, at)
	}
	return nil
}

// people are the people the step st names who may still be Paged, a skip added for each who may not (pageable).
func (c *chainPlay) people(ctx context.Context, st runStep, at time.Time) ([]person, error) {
	if len(st.UserIDs) == 0 {
		return nil, nil
	}
	rows, err := c.peopleStates(ctx, st)
	if err != nil {
		return nil, err
	}
	ok, skips := pageable(st.UserIDs, rows)
	for _, s := range skips {
		var who *UserRef
		if s.user != nil {
			ref := userRefOf(*s.user)
			who = &ref
		}
		c.skipped(at, st, s.reason, who)
	}
	out := make([]person, 0, len(ok))
	for _, id := range ok {
		i := slices.IndexFunc(rows, func(r dbgen.ListPeopleStatesRow) bool { return r.ID == id })
		out = append(out, person{id: id, ref: userRefOf(rows[i])})
	}
	return out, nil
}

func (c *chainPlay) peopleStates(ctx context.Context, st runStep) ([]dbgen.ListPeopleStatesRow, error) {
	rows, err := c.r.q.ListPeopleStates(ctx, dbgen.ListPeopleStatesParams{OrgID: c.r.p.s.orgID, Ids: st.UserIDs})
	if err != nil {
		return nil, fmt.Errorf("read the people of step %d of the escalation chain %s: %w", st.Number,
			c.c.chain.PublicID, err)
	}
	return rows, nil
}

func userRefOf(r dbgen.ListPeopleStatesRow) UserRef {
	return UserRef{PublicID: r.PublicID, Name: r.Name, Login: r.Login, Role: r.Role, Status: r.Status}
}

// targets are where a Page of the chain would go (PlayTargets): none without them.
func (c *chainPlay) targets(ctx context.Context, r groups.PageRequest) (groups.PlayTargets, error) {
	if c.r.p.targets == nil {
		return func([]int64) []groups.PageTarget { return nil }, nil
	}
	read := func(route int64, teams []int64, sources []groups.PageSource) (groups.PlayTargets, error) {
		r.Sources = sources
		return c.r.p.targets.PlayTargets(ctx, c.r.tx, route, teams, c.level, r)
	}
	if c.c.teamRoute == nil {
		return read(c.c.routeID, c.c.teams, c.c.sources)
	}
	// The two offers were made under different Routes. Keep the Team delivery setting and fallback of the
	// source's Route. sortSources puts the one Route first. A shared Destination gets a single reply (P-70).
	route, err := read(c.c.routeID, nil, c.c.sources[:1])
	if err != nil {
		return nil, err
	}
	teams, err := read(*c.c.teamRoute, c.c.teams, c.c.sources[1:])
	if err != nil {
		return nil, err
	}
	return func(people []int64) []groups.PageTarget {
		out := slices.Clone(route(people))
		for _, t := range teams(people) {
			if !slices.ContainsFunc(out, func(x groups.PageTarget) bool { return x.DestinationID == t.DestinationID }) {
				out = append(out, t)
			}
		}
		return out
	}, nil
}

// destinations name the Destinations of targets, by name.
func (c *chainPlay) destinations(ctx context.Context, targets []groups.PageTarget) ([]PlayDestination, error) {
	out := make([]PlayDestination, 0, len(targets))
	for _, t := range targets {
		d, err := c.r.destination(ctx, t.DestinationID)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	slices.SortStableFunc(out, func(a, b PlayDestination) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

// destination names the Destination id, read once per play.
func (r *playReads) destination(ctx context.Context, id int64) (PlayDestination, error) {
	if d, ok := r.dests[id]; ok {
		return d, nil
	}
	row, err := r.q.GetStepDestination(ctx, dbgen.GetStepDestinationParams{OrgID: r.p.s.orgID, ID: id})
	if err != nil {
		return PlayDestination{}, fmt.Errorf("read the destination %d of a play: %w", id, err)
	}
	d := PlayDestination{PublicID: row.PublicID, Name: row.Name, Type: row.Type}
	r.dests[id] = d
	return d, nil
}

// page is the step st that Pages the On-call or people at at as Pages.makeStep makes it: the run of each person's rule
// of the step's importance (notificationrules.Plan over EffectiveAt), whose Mentions due at once are one Page of the
// step naming those people in the Threads of the chain's Destinations — none when no rule Mentions anyone at once, as
// Started.Mentioned is then empty, such as a rule that begins with a wait or only calls —, then each action of each
// rule at its own time: each Mention, with the person not reached by it and why (groups.MentionOutcome), and each
// call. Without the rules nobody is Paged, as the engine Pages nobody without its rule runs; the Destinations are read
// only when a rule Mentions.
func (c *chainPlay) page(ctx context.Context, st runStep, target *PlayTarget, people []person, at time.Time) error {
	if c.r.p.rules == nil || len(people) == 0 {
		return nil
	}
	plans := make([][]notificationrules.Moment, len(people))
	var ids, immediate []int64
	var mentioned []UserRef
	for i, x := range people {
		actions, err := c.r.rule(ctx, x.id, st.Importance)
		if err != nil {
			return err
		}
		plans[i] = notificationrules.Plan(actions, at)
		for _, m := range plans[i] {
			if m.Mentions > 0 {
				ids = append(ids, x.id)
				if m.At.Equal(at) {
					immediate = append(immediate, x.id)
					mentioned = append(mentioned, x.ref)
				}
				break
			}
		}
	}
	var replies groups.PlayTargets
	var targets []groups.PageTarget
	var dests []PlayDestination
	if len(ids) > 0 {
		var err error
		if replies, err = c.targets(ctx, groups.PageRequest{People: ids}); err != nil {
			return err
		}
		targets = replies(immediate)
		if dests, err = c.destinations(ctx, targets); err != nil {
			return err
		}
	}
	// Emit all actions preceding an immediate Mention before the shared Page, just as
	// notificationrules.Start does across the people of the step.
	if len(mentioned) > 0 {
		for i, x := range people {
			if len(plans[i]) == 0 || !plans[i][0].At.Equal(at) || plans[i][0].Mentions == 0 {
				continue
			}
			m := &plans[i][0]
			for len(m.Actions) > 0 && m.Actions[0].Kind != notificationrules.KindMention {
				if err := c.ruleAction(ctx, st, x, m.Actions[0], at); err != nil {
					return err
				}
				m.Actions = m.Actions[1:]
			}
		}
		target.People = mentioned
		e := c.entry(st, PlayPage)
		e.Importance, e.Target, e.Destinations = st.Importance, target, dests
		c.add(at, e)
	}
	for i, x := range people {
		var solo []groups.PageTarget
		for _, m := range plans[i] {
			for _, a := range m.Actions {
				if a.Kind != notificationrules.KindMention {
					if err := c.ruleAction(ctx, st, x, a, m.At); err != nil {
						return err
					}
					continue
				}
				// FireRule makes each later Mention a Page of its own, even when two rules fire together.
				page := targets
				if !m.At.Equal(at) {
					if solo == nil {
						solo = replies([]int64{x.id})
					}
					page = solo
				}
				c.mention(st, x, dests, page, m.At)
			}
		}
	}
	return nil
}

// ruleAction plays one of the actions that makes a Page of its own.
func (c *chainPlay) ruleAction(ctx context.Context, st runStep, x person, a notificationrules.Action, at time.Time) error {
	if a.Kind == notificationrules.KindCall {
		return c.ruleCall(ctx, st, x, a.GatewayID, at)
	}
	t, err := directTarget(ctx, c.r.tx, c.r.p.links, x.id, a.AccountLinkID, false)
	if err != nil {
		return err
	}
	e := c.entry(st, PlayDirectMessage)
	who := x.ref
	e.Importance, e.Person, e.Action, e.Messenger = st.Importance, &who, notificationrules.KindDirectMessage, t.Messenger
	if t.Reason != "" {
		e.Kind, e.Reason = PlaySkipped, t.Reason
	} else {
		e.DirectUnreachableReason = t.UnreachableReason
	}
	c.add(at, e)
	return nil
}

// mention is a Mention of the person x by their rule at at, and the person not reached by it.
func (c *chainPlay) mention(st runStep, x person, dests []PlayDestination, targets []groups.PageTarget,
	at time.Time) {
	who := x.ref
	e := c.entry(st, PlayRuleAction)
	e.Importance, e.Person, e.Action, e.Destinations = st.Importance, &who, ActionMention, dests
	c.add(at, e)
	if outcome, reason := groups.MentionOutcome(x.id, targets); outcome == groups.PageNotDelivered {
		n := c.entry(st, PlayNotReached)
		n.Importance, n.Person, n.Reason = st.Importance, &who, reason
		c.add(at, n)
	}
}

// ruleCall is a call action of the person x's rule through the gateway gw, by public_id, at at (Pages.ruleCall):
// skipped with the person when the gateway is gone or the person has no confirmed contact there.
func (c *chainPlay) ruleCall(ctx context.Context, st runStep, x person, gw string, at time.Time) error {
	who := x.ref
	t, err := c.callTarget(ctx, 0, gw, []int64{x.id})
	if err != nil {
		return err
	}
	e := c.entry(st, PlayCall)
	e.Importance, e.Person, e.Action, e.Gateway = st.Importance, &who, ActionCall, gatewayOf(t)
	if reason := cmp.Or(gatewaySkip(t), contactSkip(t, x.id)); reason != "" {
		e.Kind, e.Reason = PlaySkipped, reason
	}
	c.add(at, e)
	return nil
}

// call is a step "Call through a Notification gateway" at at (Pages.callStep): skipped when its gateway is gone, each
// person without a confirmed contact there skipped, and a call of each other one.
func (c *chainPlay) call(ctx context.Context, st runStep, target *PlayTarget, people []person, at time.Time) error {
	if len(people) == 0 {
		return nil
	}
	ids := make([]int64, len(people))
	for i, x := range people {
		ids[i] = x.id
	}
	t, err := c.callTarget(ctx, st.GatewayID, "", ids)
	if err != nil {
		return err
	}
	if reason := gatewaySkip(t); reason != "" {
		c.skipped(at, st, reason, nil)
		return nil
	}
	for _, x := range people {
		who := x.ref
		e := c.entry(st, PlayCall)
		e.Target, e.Person, e.Gateway = target, &who, gatewayOf(t)
		if reason := contactSkip(t, x.id); reason != "" {
			e.Kind, e.Reason = PlaySkipped, reason
		}
		c.add(at, e)
	}
	return nil
}

// callTarget reads the gateway of a call and the people with a confirmed contact there, once per play for each
// gateway and people — for each gateway and person, for the calls of a rule; none without Calls.
func (c *chainPlay) callTarget(ctx context.Context, gatewayID int64, gateway string, people []int64) (
	gateways.CallTarget, error) {
	if c.r.p.calls == nil {
		return gateways.CallTarget{}, nil
	}
	ids := make([]string, len(people))
	for i, id := range people {
		ids[i] = strconv.FormatInt(id, 10)
	}
	k := callKey{id: gatewayID, publicID: gateway, people: strings.Join(ids, ",")}
	if t, ok := c.r.calls[k]; ok {
		return t, nil
	}
	t, err := c.r.p.calls.Target(ctx, c.r.tx, gatewayID, gateway, people)
	if err != nil {
		return gateways.CallTarget{}, fmt.Errorf("read the notification gateway of a play: %w", err)
	}
	if c.r.calls == nil {
		c.r.calls = map[callKey]gateways.CallTarget{}
	}
	c.r.calls[k] = t
	return t, nil
}

// gatewayOf names the gateway of a call, nil for one that no longer exists.
func gatewayOf(t gateways.CallTarget) *GatewayRef {
	if t.Gateway.PublicID == "" {
		return nil
	}
	return &GatewayRef{PublicID: t.Gateway.PublicID, Name: t.Gateway.Name, Live: t.Live}
}

// pageTeam is a step "Page the whole Team or everyone in the chat" at at (Pages.makeStep): whom teamOf says, in those
// of the chain's Destinations whose Connection can mention it, skipped with no_mention_possible where none can.
func (c *chainPlay) pageTeam(ctx context.Context, st runStep, named *Step, at time.Time) error {
	owner := int64(0)
	if t := c.c.chain.OwningTeam; t != nil {
		owner = t.ID
	}
	team, everyone, ok := teamOf(StepRef{TeamID: st.TeamID, Everyone: st.Everyone}, owner, c.c.sources)
	if !ok {
		c.skipped(at, st, groups.SkipNoMentionPossible, nil)
		return nil
	}
	replies, err := c.targets(ctx, groups.PageRequest{Team: team, Everyone: everyone})
	if err != nil {
		return err
	}
	targets := replies(nil)
	if len(targets) == 0 {
		c.skipped(at, st, groups.SkipNoMentionPossible, nil)
		return nil
	}
	dests, err := c.destinations(ctx, targets)
	if err != nil {
		return err
	}
	target := &PlayTarget{Kind: TargetEveryone, Everyone: everyone}
	if everyone == "" {
		target.Kind = TargetTeam
		switch ref, ok := c.c.refs[team]; {
		case team == st.TeamID && named != nil && named.Team != nil:
			target.Team = named.Team
		case ok:
			target.Team = &ref
		}
	}
	e := c.entry(st, PlayPage)
	e.Target, e.Destinations = target, dests
	c.add(at, e)
	return nil
}

// webhook is a step "Send to an outgoing webhook" at at (walk.webhook): skipped by stepSkip or destinationSkip, made
// otherwise, naming its Destination.
func (c *chainPlay) webhook(ctx context.Context, st runStep, at time.Time) error {
	reason, _, err := stepSkip(ctx, st, c.level, at, c.workingHours, c.onCall())
	if err != nil {
		return err
	}
	var d dbgen.GetStepDestinationRow
	if reason == "" {
		var read error
		d, read = c.r.q.GetStepDestination(ctx, dbgen.GetStepDestinationParams{OrgID: c.r.p.s.orgID,
			ID: st.DestinationID})
		if reason, err = destinationSkip(d, read); err != nil {
			return fmt.Errorf("read the destination of step %d of the escalation chain %s: %w", st.Number,
				c.c.chain.PublicID, err)
		}
	}
	if reason != "" {
		c.skipped(at, st, reason, nil)
		return nil
	}
	e := c.entry(st, PlayWebhook)
	e.Destinations = []PlayDestination{{PublicID: d.PublicID, Name: d.Name, Type: d.Type}}
	c.add(at, e)
	return nil
}

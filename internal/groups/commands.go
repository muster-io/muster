// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/publicid"
)

// Command is a Command on an Alert Group (C-10.FR-1, CommandName).
type Command string

// The Commands of C-10.FR-1.
const (
	CommandAcknowledge   Command = "acknowledge"
	CommandUnacknowledge Command = "unacknowledge"
	CommandResolve       Command = "resolve"
	CommandUnresolve     Command = "unresolve"
	CommandSnooze        Command = "snooze"
	CommandUnsnooze      Command = "unsnooze"
	CommandStillOnIt     Command = "still_on_it"
	CommandAddNote       Command = "add_note"
	// CommandAttach and CommandDetach put an Alert Group under a main Alert Group and let it live on its own again
	// (C-37.FR-1, attach.go).
	CommandAttach Command = "attach"
	CommandDetach Command = "detach"
)

// The Permissions of the Commands (reference.md, Permissions).
const (
	PermissionAcknowledge auth.Permission = "alert-groups:acknowledge"
	PermissionResolve     auth.Permission = "alert-groups:resolve"
	PermissionSnooze      auth.Permission = "alert-groups:snooze"
	PermissionNote        auth.Permission = "alert-groups:note"
	PermissionAttach      auth.Permission = "alert-groups:attach"
)

// Permission is the Permission the Command needs.
func (c Command) Permission() auth.Permission {
	switch c {
	case CommandAcknowledge, CommandUnacknowledge, CommandStillOnIt:
		return PermissionAcknowledge
	case CommandResolve, CommandUnresolve:
		return PermissionResolve
	case CommandAddNote:
		return PermissionNote
	case CommandAttach, CommandDetach:
		return PermissionAttach
	default:
		return PermissionSnooze
	}
}

// ResourceAlertGroup is the resource type of the Audit log entries of Commands.
const ResourceAlertGroup = "alert_group"

// The Audit log actions of the Commands (C-10.FR-12).
const (
	ActionAcknowledged   = "alert_group.acknowledged"
	ActionTakenOver      = "alert_group.taken_over"
	ActionUnacknowledged = "alert_group.unacknowledged"
	ActionResolved       = "alert_group.resolved"
	ActionUnresolved     = "alert_group.unresolved"
	ActionSnoozed        = "alert_group.snoozed"
	ActionUnsnoozed      = "alert_group.unsnoozed"
	ActionNoteAdded      = "alert_group.note_added"
	// ActionReminderAnswered is "Still on it" (C-17.FR-10).
	ActionReminderAnswered = "alert_group.reminder_answered"
	// ActionAttached and ActionDetached are Attach and Detach, on the Alert Group, naming its main Alert Group in the
	// details (C-37.FR-1).
	ActionAttached = "alert_group.attached"
	ActionDetached = "alert_group.detached"
)

// The refusal codes of command-refused (C-10.FR-2), forbidden for a missing Permission, and the codes of the other
// outcomes of a bulk command.
const (
	CodeAlreadyResolved       = "already_resolved"
	CodeNotAcknowledged       = "not_acknowledged"
	CodeNotSnoozed            = "not_snoozed"
	CodeNotResolved           = "not_resolved"
	CodeAllAlertsResolved     = "all_alerts_resolved"
	CodeResolvedAutomatically = "resolved_automatically"
	CodeNewerGroupExists      = "newer_alert_group_exists"
	CodeOwnerMustBeUser       = "owner_must_be_user"
	CodeRouteDeleted          = "route_deleted"
	CodeForbidden             = "forbidden"
	CodeOwnedByOther          = "owned_by_other"
	CodeNotFound              = "not_found"
	CodeNotOwner              = "not_owner"
	CodeNoReminderPending     = "no_reminder_pending"
	// The refusals of Attach, in the order of C-37.FR-2, and of Detach.
	CodeAttachToItself     = "attach_to_itself"
	CodeAlreadyAttached    = "already_attached"
	CodeHasAttachedGroups  = "has_attached_alert_groups"
	CodeMainResolved       = "main_resolved"
	CodeMainIsAttached     = "main_is_attached"
	CodeAttachLimitReached = "attach_limit_reached"
	CodeNotAttached        = "not_attached"
	// CodeAlertGroupAttached refuses the Commands that an attached Alert Group takes from its main Alert Group
	// (C-37.FR-9, refusedWhileAttached).
	CodeAlertGroupAttached = "alert_group_attached"
)

// refusedWhileAttached reports the Commands an attached Alert Group refuses, since the next change of its main Alert
// Group would overwrite the status they set (C-37.FR-9): Add Note, "Still on it" and Detach stay allowed.
func (c Command) refusedWhileAttached() bool {
	switch c {
	case CommandAcknowledge, CommandUnacknowledge, CommandResolve, CommandSnooze, CommandUnsnooze:
		return true
	default:
		return false
	}
}

// commandAttempts is how often a Command runs before a deadlock PostgreSQL broke is returned: the locks of a main
// Alert Group and its attached ones can cross with a transaction that saw an attachment change (lock), and the
// Command then runs again, as Attach and Detach do (pairAttempts).
const commandAttempts = 3

// The field codes of the requests of Commands.
const (
	CodeRequired      = "required"
	CodeOneOfRequired = "one_of_required"
)

// messages are the messages of the refusals (C-10.FR-2); newer_alert_group_exists names the Alert Group.
var messages = map[string]string{
	CodeAlreadyResolved:       "already resolved",
	CodeNotAcknowledged:       "not acknowledged",
	CodeNotSnoozed:            "not snoozed",
	CodeNotResolved:           "not resolved",
	CodeAllAlertsResolved:     "all alerts have already resolved",
	CodeResolvedAutomatically: "resolved automatically — it reopens by itself when an alert returns",
	CodeOwnerMustBeUser:       "a Service account cannot be an Owner",
	CodeRouteDeleted:          "its Route was deleted",
	CodeNotOwner:              "only the Owner answers a Reminder",
	CodeOwnedByOther:          "owned by another user",
	CodeNoReminderPending:     "no Reminder waits for an answer",
	CodeAttachToItself:        "an Alert Group cannot be attached to itself",
	CodeAlreadyAttached:       "already attached to a main Alert Group; detach it first",
	CodeHasAttachedGroups:     "other Alert Groups are attached to it; it cannot be attached itself",
	CodeMainResolved:          "the main Alert Group is resolved",
	CodeNotAttached:           "not attached",
}

// Caller is who runs a Command and how: a User — through the web session, or a Personal access token, which acts as
// its User — or a Service account through its token; Permissions are those of the request, a Personal access token's
// narrowed ones (C-04.FR-7), Transport is how it reached Muster and Address the client address.
type Caller struct {
	Actor       audit.Actor
	Transport   audit.Transport
	Permissions []auth.Permission
	Address     netip.Addr
	// Gateway is the Connection of the Notification gateway of the call that a Command through the Transport gateway
	// came from, which its Timeline entries name (C-30.FR-6); 0 for any other Transport.
	Gateway int64
	// NoTakeover protects an Alert Group another User owns from either button
	// on a direct message, even if ownership changed after the press arrived.
	NoTakeover bool
	// CheckPress revalidates a direct message and its caller under the User
	// and Alert Group locks, before any precondition or transition.
	CheckPress func(context.Context, DBTX, *Group, auth.Permission) error
}

func (c Caller) can(p auth.Permission) bool { return slices.Contains(c.Permissions, p) }

// user is the User the caller acts as; 0 for a Service account, which cannot become an Owner (C-04.FR-2).
func (c Caller) user() int64 {
	if c.Actor.Kind != audit.ActorUser {
		return 0
	}
	return c.Actor.ID
}

func (c Caller) actor() Actor {
	return Actor{Kind: c.Actor.Kind, Transport: c.Transport, Person: c.Actor, Address: c.Address, Gateway: c.Gateway}
}

// person is the User or the Service account of the caller, as the columns of a resolver or a snoozer take it.
func (c Caller) person() (user, account *int64) {
	if c.Actor.Kind == audit.ActorServiceAccount {
		return nil, ptr(c.Actor.ID)
	}
	return ptr(c.Actor.ID), nil
}

// Outcome is what a Command did: done, or unchanged for an idempotent repeat such as Acknowledge by the current Owner.
type Outcome string

// The outcomes of a Command that ran.
const (
	OutcomeDone      Outcome = "done"
	OutcomeUnchanged Outcome = "unchanged"
)

// Result is the outcome of a Command and the Alert Group after it.
type Result struct {
	Outcome Outcome
	Group   View
	// Attached is how many Alert Groups attached to the Alert Group took the status the Command gave it, in its
	// transaction (C-37.FR-11), and Takeover whether an Acknowledge was a Takeover; a press is answered with both.
	Attached int
	Takeover bool
}

// GroupRef names an Alert Group by public_id and #N, and by its title where a reference shows it, such as the main
// Alert Group of an attached one (C-37.FR-12); empty elsewhere.
type GroupRef struct {
	PublicID string
	Number   int64
	Title    string
}

// RefusedError is a Command whose precondition does not hold or whose caller cannot take part (409
// command-refused); it changed nothing.
type RefusedError struct {
	Code    string
	Message string
	// Related is the newer open Alert Group of newer_alert_group_exists, and the main Alert Group of
	// alert_group_attached, whose refused Alert Group is Number (C-37.FR-9).
	Related *GroupRef
	Number  int64
	// OwnerName is the name of the Owner of owned_by_other, which an Acknowledge through a Notification gateway is
	// refused with; empty for an Owner without a row, whom the Transport names in its own language.
	OwnerName string
	// owner is the row id of that Owner, whom run names once the transaction ended.
	owner int64
}

func (e *RefusedError) Error() string { return "command refused: " + e.Code }

func refusal(code string) *RefusedError {
	return &RefusedError{Code: code, Message: messages[code]}
}

// ForbiddenError is a Command the caller lacks the Permission of (403 forbidden); it changed nothing.
type ForbiddenError struct {
	Permission auth.Permission
}

func (e *ForbiddenError) Error() string {
	return "the command needs the permission " + string(e.Permission)
}

// skippedError is an Alert Group that a bulk Acknowledge leaves to the other user who owns it (C-10.FR-14).
type skippedError struct {
	owner int64
}

func (e *skippedError) Error() string { return "owned by another user" }

// SnoozeEnd is the end of a Snooze, chosen explicitly: a future Until, NoEnd, or a Snooze preset whose end the Command
// computes (C-10.FR-6, FR-17, FR-18). TimeZone is the time zone of the preset when the request names one; without it
// the Command takes the caller's (readPresetBasis).
type SnoozeEnd struct {
	Until    *time.Time
	NoEnd    bool
	Preset   SnoozePreset
	TimeZone *string
	// A group message supplies its effective Organization calendar.
	// API requests and pre-activation messages leave it nil.
	Calendar *SnoozeCalendar
	// zone is the time zone a resolved preset was computed in, which its Audit log entry names.
	zone string
}

// check refuses a Snooze with none or more than one of the choices, an end that is not in the future at now, an
// unknown preset, and a time zone without a preset or one Muster does not know; pointer is where the Snooze is in the
// request.
func (e SnoozeEnd) check(pointer string, now time.Time) error {
	choices := 0
	for _, given := range []bool{e.Until != nil, e.NoEnd, e.Preset != ""} {
		if given {
			choices++
		}
	}
	if choices != 1 {
		return &FieldError{Pointer: pointer, Code: CodeOneOfRequired,
			Detail: "Give exactly one of until, no_end: true and preset."}
	}
	if e.Until != nil && !e.Until.After(now) {
		return &FieldError{Pointer: pointer + "/until", Code: CodeOutOfRange, Detail: "The Snooze end is not in the future."}
	}
	if e.Preset != "" && !slices.Contains(PresetOrder(), e.Preset) {
		return &FieldError{Pointer: pointer + "/preset", Code: CodeInvalid, Detail: "No such Snooze preset."}
	}
	if e.TimeZone != nil && e.Preset == "" {
		return &FieldError{Pointer: pointer + "/time_zone", Code: CodeUnsupported,
			Detail: "A time zone goes only with a Snooze preset."}
	}
	if e.TimeZone != nil && !organization.ValidTimeZone(*e.TimeZone) {
		return &FieldError{Pointer: pointer + "/time_zone", Code: CodeInvalid,
			Detail: "The time zone is not an IANA time zone name."}
	}
	return nil
}

// Acknowledge is the Command Acknowledge of the Alert Group publicID (C-10.FR-1, FR-4): the caller becomes its Owner;
// by another user while acknowledged it is a Takeover, by the current Owner it changes nothing.
func (s *Service) Acknowledge(ctx context.Context, c Caller, publicID string) (Result, error) {
	return s.command(ctx, c, CommandAcknowledge, publicID, args{})
}

// Unacknowledge is the Command Unacknowledge: firing without an Owner.
func (s *Service) Unacknowledge(ctx context.Context, c Caller, publicID string) (Result, error) {
	return s.command(ctx, c, CommandUnacknowledge, publicID, args{})
}

// Resolve is the Command Resolve: resolved by the caller, with the Grace period of the Alerts still firing
// (C-09.FR-5). A Note in the same request, which needs alert-groups:note too, records note_added after resolved in
// the same transaction (C-10.FR-15).
func (s *Service) Resolve(ctx context.Context, c Caller, publicID string, note *string) (Result, error) {
	return s.command(ctx, c, CommandResolve, publicID, args{note: note})
}

// Unresolve is the Command Unresolve of an Alert Group a person resolved (C-10.FR-7): firing again without an Owner.
func (s *Service) Unresolve(ctx context.Context, c Caller, publicID string) (Result, error) {
	return s.command(ctx, c, CommandUnresolve, publicID, args{})
}

// Snooze is the Command Snooze until end, which names exactly one of a future until, no_end and a Snooze preset
// (C-10.FR-6, FR-18); a preset's end is computed before the Alert Group is locked (resolveEnd).
func (s *Service) Snooze(ctx context.Context, c Caller, publicID string, end SnoozeEnd) (Result, error) {
	return s.command(ctx, c, CommandSnooze, publicID, args{end: &end})
}

// Unsnooze is the Command Unsnooze: firing without an Owner.
func (s *Service) Unsnooze(ctx context.Context, c Caller, publicID string) (Result, error) {
	return s.command(ctx, c, CommandUnsnooze, publicID, args{})
}

// AnswerReminder is "Still on it" (C-17.FR-10, C-10.FR-16): the Owner answers the Reminder that waits, which the
// answer rule of auto-unacknowledge counts; the Reminder schedule does not move.
func (s *Service) AnswerReminder(ctx context.Context, c Caller, publicID string) (Result, error) {
	return s.command(ctx, c, CommandStillOnIt, publicID, args{})
}

// args are the arguments of a Command: the end of a Snooze, the text of a Note — Add Note's, or the one of Resolve —
// with where it is in the request (noteAt, /note by default) and, for Add Note, the Note to add, whether it is an item
// of a bulk command — whose Acknowledge skips an Alert Group another user owns — and whether its Permission and
// arguments were checked, and the end of a Snooze preset computed, already, once for the whole bulk command.
type args struct {
	end     *SnoozeEnd
	note    *string
	noteAt  string
	added   *noteEntry
	bulk    bool
	checked bool
	// report, when set, receives what the Result of the Command says beside its outcome: how many attached Alert
	// Groups followed it and whether an Acknowledge was a Takeover.
	report *report
}

// report is what a Command's transaction learned for its Result (Result.Attached, Result.Takeover).
type report struct {
	attached int
	takeover bool
}

// followersKey carries, in the transaction of one Command, the count of the attached Alert Groups that followed it
// (follow).
type followersKey struct{}

// withFollowers marks ctx as the transaction of a Command that counts the attached Alert Groups following it into n.
func withFollowers(ctx context.Context, n *int) context.Context {
	return context.WithValue(ctx, followersKey{}, n)
}

// followedOne counts one attached Alert Group that followed the Command of the transaction of ctx, if it counts.
func followedOne(ctx context.Context) {
	if n, ok := ctx.Value(followersKey{}).(*int); ok {
		*n++
	}
}

// check checks the arguments of a Command after its Permission; prefix is where the Snooze is in the request.
func (a args) check(prefix string, now time.Time) error {
	if a.note != nil {
		if err := checkNote(cmp.Or(a.noteAt, "/note"), *a.note); err != nil {
			return err
		}
	}
	if a.end != nil {
		return a.end.check(prefix, now)
	}
	return nil
}

// command runs one Command and reads the Alert Group after it, with how many attached Alert Groups followed it.
func (s *Service) command(ctx context.Context, c Caller, cmd Command, publicID string, a args) (Result, error) {
	a.report = &report{}
	outcome, _, err := s.run(ctx, c, cmd, publicID, a)
	if err != nil {
		return Result{}, err
	}
	v, err := s.Get(ctx, publicID)
	if err != nil {
		return Result{}, err
	}
	return Result{Outcome: outcome, Group: v, Attached: a.report.attached, Takeover: a.report.takeover}, nil
}

// permit is the first step of the dispatcher for a Command: the caller holds its Permission, or the Command is
// refused before anything is read, with command_refused and the code forbidden; n is the number of Alert Groups it
// was for, counted as refused.
func (s *Service) permit(ctx context.Context, c Caller, cmd Command, group string, n int) error {
	if c.can(cmd.Permission()) {
		return nil
	}
	s.refused(ctx, c, cmd, group, CodeForbidden, n)
	return &ForbiddenError{Permission: cmd.Permission()}
}

// permitNote is permit for the Note of a Resolve, which needs alert-groups:note as Add Note does.
func (s *Service) permitNote(ctx context.Context, c Caller, cmd Command, a args, group string, n int) error {
	if cmd != CommandResolve || a.note == nil || c.can(PermissionNote) {
		return nil
	}
	s.refused(ctx, c, CommandAddNote, group, CodeForbidden, n)
	return &ForbiddenError{Permission: PermissionNote}
}

// refused counts and logs a refusal.
func (s *Service) refused(ctx context.Context, c Caller, cmd Command, group, code string, n int) {
	metrics.Commands.With(string(cmd), string(c.Transport), "refused").Add(n)
	s.log.Log(ctx, logging.CommandRefused, logging.F("command", string(cmd)), logging.F("group", group),
		logging.F("actor", c.Actor.PublicID), logging.F("transport", string(c.Transport)), logging.F("code", code))
}

// run is the dispatcher's entry for one Command on the Alert Group publicID, which every Transport reaches through
// the Commands above: the Permission and the arguments, and the end of a Snooze preset, unless a bulk command did so
// already, then, in a transaction of its own on the locked row, precondition, transition, Audit log, Timeline,
// re-render and hints. A refusal rolls everything back and writes only command_refused. It returns the outcome and the
// #N of the Alert Group, 0 when there is none.
func (s *Service) run(ctx context.Context, c Caller, cmd Command, publicID string, a args) (Outcome, int64, error) {
	if !a.checked {
		if err := s.permit(ctx, c, cmd, publicID, 1); err != nil {
			return "", 0, err
		}
		if err := s.permitNote(ctx, c, cmd, a, publicID, 1); err != nil {
			return "", 0, err
		}
		if err := a.check("", s.clock.Now()); err != nil {
			return "", 0, err
		}
		var err error
		if a.end, err = s.resolveEnd(ctx, c, a.end); err != nil {
			return "", 0, err
		}
	}
	var (
		number  int64
		outcome Outcome
		after   committed
		err     error
	)
	for attempt := 1; ; attempt++ {
		outcome, after, err = s.transact(ctx, c, cmd, publicID, a, &number)
		if !deadlocked(err) || attempt == commandAttempts {
			break
		}
	}
	count := func(o string) { metrics.Commands.With(string(cmd), string(c.Transport), o).Inc() }
	if r, ok := errors.AsType[*RefusedError](err); ok {
		s.refused(ctx, c, cmd, publicID, r.Code, 1)
		if r.owner != 0 {
			rows, err := s.store.ListUserRefs(ctx, dbgen.ListUserRefsParams{OrgID: s.orgID, Ids: []int64{r.owner}})
			if err != nil {
				return "", number, fmt.Errorf("read the owner: %w", err)
			}
			if len(rows) > 0 {
				r.OwnerName = rows[0].Name
			}
		}
		return "", number, err
	}
	if _, ok := errors.AsType[*skippedError](err); ok {
		count("skipped")
		return "", number, err
	}
	if errors.Is(err, ErrNotFound) {
		count("failed")
		return "", 0, err
	}
	if err != nil {
		if deadlocked(err) {
			count("failed")
		}
		return "", number, err
	}
	after.run(ctx)
	count(string(outcome))
	s.log.Log(ctx, logging.CommandExecuted, logging.F("command", string(cmd)), logging.F("group", publicID),
		logging.F("actor", c.Actor.PublicID), logging.F("transport", string(c.Transport)),
		logging.F("outcome", string(outcome)))
	return outcome, number, nil
}

// transact is the transaction of run; it sets number once the Alert Group is locked.
func (s *Service) transact(ctx context.Context, c Caller, cmd Command, publicID string, a args, number *int64) (
	Outcome, committed, error) {
	id, err := publicid.Parse(publicid.AlertGroup, publicID)
	if err != nil {
		return "", nil, ErrNotFound
	}
	var after committed
	outcome := OutcomeDone
	err = s.store.InTx(ctx, func(q Queries) error {
		after, outcome = nil, OutcomeDone
		ctx := withHeld(ctx, nil)
		if a.report != nil {
			*a.report = report{}
			ctx = withFollowers(ctx, &a.report.attached)
		}
		row, err := q.GetGroupID(ctx, dbgen.GetGroupIDParams{OrgID: s.orgID, PublicID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("read alert group %s: %w", id, err)
		}
		if cmd == CommandAcknowledge && c.user() != 0 && c.CheckPress == nil {
			active, err := s.lockActive(ctx, q, c.user())
			if err != nil {
				return err
			}
			if !active {
				return &ForbiddenError{Permission: PermissionAcknowledge}
			}
		}
		if cmd == CommandSnooze || cmd == CommandResolve || c.CheckPress != nil {
			if err := s.sharePerson(ctx, q, c); err != nil {
				return err
			}
		}
		routeDeleted := false
		if cmd == CommandUnresolve {
			if routeDeleted, err = s.lockForUnresolve(ctx, q, row.ID); err != nil {
				return err
			}
		}
		locked, err := lock(ctx, q, s.orgID, []int64{row.ID})
		if err != nil {
			return err
		}
		g := locked[row.ID]
		if g == nil {
			return ErrNotFound
		}
		*number = g.Number
		if c.CheckPress != nil {
			if err := c.CheckPress(ctx, q.DB(), g, cmd.Permission()); err != nil {
				return err
			}
		}
		if g.AttachedToID != nil && cmd.refusedWhileAttached() {
			return s.attachedRefusal(ctx, q, c, g)
		}
		if c.NoTakeover && (cmd == CommandAcknowledge || cmd == CommandSnooze) && g.OwnerUserID != nil && *g.OwnerUserID != c.user() {
			r := refusal(CodeOwnedByOther)
			r.owner = *g.OwnerUserID
			return r
		}
		t, err := s.transition(ctx, q, c, cmd, g, a, routeDeleted)
		if err != nil {
			return err
		}
		if err := s.d.dispatch(ctx, q, g, c.actor(), t, &after); err != nil {
			return err
		}
		if cmd == CommandResolve && a.note != nil {
			if err := s.d.dispatch(ctx, q, g, c.actor(), addNote{note: newNote(*a.note)}, &after); err != nil {
				return err
			}
			transport := string(c.Transport)
			after.add(func(context.Context) {
				metrics.Commands.With(string(CommandAddNote), transport, string(OutcomeDone)).Inc()
			})
		}
		if ack, ok := t.(*acknowledge); ok {
			if ack.unchanged {
				outcome = OutcomeUnchanged
			}
			if a.report != nil {
				a.report.takeover = ack.takeover
			}
		}
		return nil
	})
	return outcome, after, err
}

// transition is the transition of a Command on the locked Alert Group g, with what it needs to know.
func (s *Service) transition(ctx context.Context, q Queries, c Caller, cmd Command, g *Group, a args,
	routeDeleted bool) (transition, error) {
	now := s.clock.Now().UTC()
	switch cmd {
	case CommandAcknowledge:
		return &acknowledge{user: c.user(), bulk: a.bulk, gateway: c.Transport == audit.TransportGateway, now: now,
			orgID: s.orgID}, nil
	case CommandUnacknowledge:
		return unacknowledge{orgID: s.orgID}, nil
	case CommandResolve:
		policy, err := q.GetRoutePolicy(ctx, dbgen.GetRoutePolicyParams{OrgID: s.orgID, ID: g.RouteID})
		if err != nil {
			return nil, fmt.Errorf("read route %d: %w", g.RouteID, err)
		}
		user, account := c.person()
		return resolveCommand{user: user, account: account, now: now, grace: seconds(policy.GracePeriodSeconds),
			orgID: s.orgID}, nil
	case CommandUnresolve:
		newer, err := s.newerOpen(ctx, q, g)
		if err != nil {
			return nil, err
		}
		policy, err := q.GetRoutePolicy(ctx, dbgen.GetRoutePolicyParams{OrgID: s.orgID, ID: g.RouteID})
		if err != nil {
			return nil, fmt.Errorf("read route %d: %w", g.RouteID, err)
		}
		levels, err := firingLevels(ctx, q, s.orgID, []int64{g.ID})
		if err != nil {
			return nil, err
		}
		return unresolve{newer: newer, routeDeleted: routeDeleted, orgID: s.orgID, route: policyOf(policy),
			alerts: levels[g.ID]}, nil
	case CommandSnooze:
		user, account := c.person()
		return snooze{end: *a.end, user: user, account: account, urgent: urgentOf(g.Severity)}, nil
	case CommandUnsnooze:
		return unsnooze{}, nil
	case CommandStillOnIt:
		return stillOnIt{user: c.user(), now: now}, nil
	case CommandAddNote:
		note := a.added
		if note == nil {
			note = newNote(*a.note)
		}
		return addNote{note: note}, nil
	case CommandAttach, CommandDetach:
		// They change two Alert Groups and run through pair (attach.go).
	}
	return nil, fmt.Errorf("unknown command %q", cmd)
}

// attachedRefusal refuses a Command that the Alert Group g, attached to a main Alert Group, takes from it
// (C-37.FR-9): alert_group_attached, naming the main Alert Group as related_alert_group and in its message, before any
// other precondition, from any Transport. The Acknowledge of a call through a Notification gateway is refused as one
// for an Alert Group someone owns, with owned_by_other and the Owner it follows, if any (C-30.FR-6), which the gateway
// answers as it does.
func (s *Service) attachedRefusal(ctx context.Context, q Queries, c Caller, g *Group) error {
	if c.Transport == audit.TransportGateway {
		r := refusal(CodeOwnedByOther)
		if g.OwnerUserID != nil {
			r.owner = *g.OwnerUserID
		}
		return r
	}
	m, err := q.GetGroupRef(ctx, dbgen.GetGroupRefParams{OrgID: s.orgID, ID: *g.AttachedToID})
	if err != nil {
		return fmt.Errorf("read the main alert group of #%d: %w", g.Number, err)
	}
	return &RefusedError{Code: CodeAlertGroupAttached, Related: &GroupRef{PublicID: m.PublicID, Number: m.Number},
		Number:  g.Number,
		Message: fmt.Sprintf("#%d follows #%d; act on #%d, or detach it first", g.Number, m.Number, m.Number)}
}

// lockActive locks a prospective Owner FOR SHARE before the Alert Group, in the order that the release of a
// disabled or deleted Owner takes the locks (C-03.FR-13). An inactive User can neither acknowledge nor become
// the Owner of an Alert Group through Attach.
func (s *Service) lockActive(ctx context.Context, q Queries, userID int64) (bool, error) {
	ids, err := q.LockActiveUser(ctx, dbgen.LockActiveUserParams{OrgID: s.orgID, ID: userID})
	if err != nil {
		return false, fmt.Errorf("lock the user: %w", err)
	}
	return len(ids) > 0, nil
}

// sharePerson locks the row of the User or the Service account who snoozes or resolves, FOR SHARE, before the Alert
// Group, as lockActive does for who acknowledges: the footer of a snoozed Alert Group names who snoozed it, and that of
// one a person resolved, whose final edit the re-render reaches while it waits, who resolved it (C-12.FR-12); a change
// of their name or Account links locks that row before it writes the re-render of the Alert Groups whose footer names
// them, so it either waits for the Command and then finds its Alert Group, or the Command renders the footer after the
// change.
func (s *Service) sharePerson(ctx context.Context, q Queries, c Caller) error {
	var err error
	switch c.Actor.Kind {
	case audit.ActorUser:
		_, err = q.ShareUser(ctx, dbgen.ShareUserParams{OrgID: s.orgID, ID: c.Actor.ID})
	case audit.ActorServiceAccount:
		_, err = q.ShareServiceAccount(ctx, dbgen.ShareServiceAccountParams{OrgID: s.orgID, ID: c.Actor.ID})
	default:
		// The system and the CLI have no row that a footer names.
	}
	if err != nil {
		return fmt.Errorf("lock who the footer names: %w", err)
	}
	return nil
}

// lockForUnresolve takes the locks of grouping before Unresolve opens an Alert Group again, in its order: the Route
// FOR SHARE, so that it is not deleted meanwhile, then the counter row, so that no other Alert Group of the key opens
// until the Command commits. It reports whether the Route was deleted already.
func (s *Service) lockForUnresolve(ctx context.Context, q Queries, id int64) (bool, error) {
	peek, err := q.PeekGroup(ctx, dbgen.PeekGroupParams{OrgID: s.orgID, ID: id})
	if err != nil {
		return false, fmt.Errorf("read alert group %d: %w", id, err)
	}
	routes, err := q.LockRoutes(ctx, dbgen.LockRoutesParams{OrgID: s.orgID, Ids: []int64{peek.RouteID}})
	if err != nil {
		return false, fmt.Errorf("lock the route: %w", err)
	}
	if err := q.EnsureCounter(ctx, s.orgID); err != nil {
		return false, fmt.Errorf("create the alert group counter: %w", err)
	}
	if _, err := q.LockCounter(ctx, s.orgID); err != nil {
		return false, fmt.Errorf("lock the alert group counter: %w", err)
	}
	return len(routes) == 0, nil
}

// newerOpen is the open Alert Group of the Route and Group key values of a person-resolved g that takes part in
// grouping, nil when there is none; an Alert Group moved to the Default route stays out of grouping and has none.
func (s *Service) newerOpen(ctx context.Context, q Queries, g *Group) (*GroupRef, error) {
	if g.Status != StatusResolved || g.ResolvedByKind == nil || *g.ResolvedByKind != ResolvedByUser ||
		g.MovedFromRouteID != nil {
		return nil, nil
	}
	id, err := q.FindOpenGroup(ctx, dbgen.FindOpenGroupParams{OrgID: s.orgID, RouteID: g.RouteID,
		GroupKeySha256: g.KeySHA})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find the open alert group of #%d: %w", g.Number, err)
	}
	r, err := q.GetGroupRef(ctx, dbgen.GetGroupRefParams{OrgID: s.orgID, ID: id})
	if err != nil {
		return nil, fmt.Errorf("read alert group %d: %w", id, err)
	}
	return &GroupRef{PublicID: r.PublicID, Number: r.Number}, nil
}

// clearSnooze ends the Snooze of g.
func clearSnooze(g *Group) {
	g.SnoozeUntil, g.SnoozeNoEnd, g.SnoozedWhileUrgent, g.SnoozedByUserID, g.SnoozedByServiceAccount =
		nil, false, false, nil, nil
}

// acknowledge is Acknowledge by the User user, 0 for a Service account. It sets unchanged when the current Owner
// acknowledges again. Through a Notification gateway (gateway) it has the precondition of C-30.FR-6: an Alert Group
// that someone owns, the same person included, is refused with owned_by_other and its Owner, so that a call never
// makes a Takeover.
type acknowledge struct {
	user      int64
	bulk      bool
	gateway   bool
	now       time.Time
	orgID     int64
	unchanged bool
	takeover  bool
}

func (t *acknowledge) precondition(g *Group) error {
	switch {
	case t.user == 0:
		return refusal(CodeOwnerMustBeUser)
	case g.Status == StatusResolved:
		return refusal(CodeAlreadyResolved)
	case t.gateway && g.Status == StatusAcknowledged:
		r := refusal(CodeOwnedByOther)
		r.owner = *g.OwnerUserID
		return r
	case t.bulk && g.Status == StatusAcknowledged && *g.OwnerUserID != t.user:
		return &skippedError{owner: *g.OwnerUserID}
	}
	return nil
}

func (t *acknowledge) apply(ctx context.Context, q Queries, g *Group, c *change) error {
	if g.Status == StatusAcknowledged {
		if *g.OwnerUserID == t.user {
			t.unchanged = true
			return nil
		}
		previous := g.OwnerUserID
		details, err := ownerDetails(ctx, q, t.orgID, *previous)
		if err != nil {
			return err
		}
		g.OwnerUserID, g.AcknowledgedAt, t.takeover = ptr(t.user), ptr(t.now), true
		c.action, c.details = ActionTakenOver, details
		c.add(entry{Event: EventTakeover, From: StatusAcknowledged, To: StatusAcknowledged, OwnerUserID: g.OwnerUserID,
			PreviousOwner: previous})
		return nil
	}
	from := g.Status
	clearSnooze(g)
	g.Status, g.OwnerUserID, g.AcknowledgedAt = StatusAcknowledged, ptr(t.user), ptr(t.now)
	if g.FirstAcknowledgedAt == nil {
		g.FirstAcknowledgedAt, g.FirstAcknowledgedBy = ptr(t.now), ptr(t.user)
	}
	c.action = ActionAcknowledged
	c.add(entry{Event: EventAcknowledged, From: from, To: StatusAcknowledged, OwnerUserID: g.OwnerUserID})
	return nil
}

// unacknowledge is Unacknowledge, by any user with the Permission; the entry names the Owner who lost the Alert Group.
type unacknowledge struct{ orgID int64 }

func (unacknowledge) precondition(g *Group) error {
	if g.Status != StatusAcknowledged {
		return refusal(CodeNotAcknowledged)
	}
	return nil
}

func (t unacknowledge) apply(ctx context.Context, q Queries, g *Group, c *change) error {
	previous := g.OwnerUserID
	details, err := ownerDetails(ctx, q, t.orgID, *previous)
	if err != nil {
		return err
	}
	g.Status, g.OwnerUserID, g.AcknowledgedAt = StatusFiring, nil, nil
	c.action, c.details = ActionUnacknowledged, details
	c.add(entry{Event: EventUnacknowledged, Variant: VariantCommand, From: StatusAcknowledged, To: StatusFiring,
		PreviousOwner: previous})
	return nil
}

// resolveCommand is Resolve by a User or a Service account: it ends an acknowledgement or a Snooze and, while Alerts
// still fire in the Alert Group, starts its Grace period (C-09.FR-5); no Reopen window applies.
type resolveCommand struct {
	user, account *int64
	now           time.Time
	grace         time.Duration
	orgID         int64
}

func (resolveCommand) precondition(g *Group) error {
	if g.Status == StatusResolved {
		return refusal(CodeAlreadyResolved)
	}
	return nil
}

func (t resolveCommand) apply(ctx context.Context, q Queries, g *Group, c *change) error {
	from := g.Status
	clearSnooze(g)
	g.Status, g.OwnerUserID, g.AcknowledgedAt = StatusResolved, nil, nil
	g.ResolvedAt, g.ResolvedByKind = ptr(t.now), ptr(ResolvedByUser)
	g.ResolvedByUserID, g.ResolvedByServiceAccount = t.user, t.account
	g.ResolveReason, g.ResolveReasonText, g.ReopenDeadline, g.Prior = nil, nil, nil, nil
	if g.FiringCount > 0 {
		deadline := t.now.Add(t.grace)
		g.GraceDeadline = &deadline
		if err := setTimer(ctx, q, t.orgID, g.ID, TimerGracePeriodEnd, deadline, t.now); err != nil {
			return err
		}
	}
	c.action = ActionResolved
	c.add(entry{Event: EventResolved, From: from, To: StatusResolved})
	return nil
}

// unresolve is Unresolve: refused, in this order, when the Alert Group is not resolved, when the system resolved it,
// when its Route was deleted, when newer is open with the same key, and when none of its Alerts still fires;
// otherwise it is firing again without an Owner, its Alerts still firing active in it, and the Grace period ends.
type unresolve struct {
	newer        *GroupRef
	routeDeleted bool
	orgID        int64
	// route and alerts give the level it fires at again: that of the Alerts still firing in it, raised to the Route's
	// Minimum severity as it is now (C-26.FR-8); a rise records the Quiet entry of the Minimum severity.
	route  *routeInfo
	alerts organization.SeverityLevel
}

func (t unresolve) precondition(g *Group) error {
	switch {
	case g.Status != StatusResolved:
		return refusal(CodeNotResolved)
	case g.ResolvedByKind == nil || *g.ResolvedByKind != ResolvedByUser:
		return refusal(CodeResolvedAutomatically)
	case t.routeDeleted:
		return refusal(CodeRouteDeleted)
	case t.newer != nil:
		return &RefusedError{Code: CodeNewerGroupExists, Related: t.newer,
			Message: fmt.Sprintf("a newer open Alert Group #%d exists", t.newer.Number)}
	case g.FiringCount == 0:
		return refusal(CodeAllAlertsResolved)
	}
	return nil
}

func (t unresolve) apply(ctx context.Context, q Queries, g *Group, c *change) error {
	g.Status = StatusFiring
	g.ResolvedAt, g.ResolvedByKind, g.ResolvedByUserID, g.ResolvedByServiceAccount = nil, nil, nil, nil
	// One resolved with its main Alert Group lives on its own once unresolved, and never attaches again (C-37.FR-6).
	g.ResolvedWithID = nil
	if g.GraceDeadline != nil {
		g.GraceDeadline = nil
		if err := stopTimer(ctx, q, t.orgID, g.ID, TimerGracePeriodEnd); err != nil {
			return err
		}
	}
	c.action = ActionUnresolved
	c.add(entry{Event: EventUnresolved, From: StatusResolved, To: StatusFiring})
	before := g.Severity
	g.Severity = t.route.raise(t.alerts)
	g.Urgent = urgentOf(g.Severity)
	minimumRise(c, g, before)
	return nil
}

// snooze is Snooze until end by a User or a Service account: an acknowledged Alert Group loses its Owner, whom the
// entry names; on a snoozed one only the end changes. urgent is its urgency now, which a rise to Urgent compares
// against (C-09.FR-9).
type snooze struct {
	end           SnoozeEnd
	user, account *int64
	urgent        bool
}

func (snooze) precondition(g *Group) error {
	if g.Status == StatusResolved {
		return refusal(CodeAlreadyResolved)
	}
	return nil
}

func (t snooze) apply(_ context.Context, _ Queries, g *Group, c *change) error {
	from := g.Status
	var previous *int64
	if from != StatusSnoozed {
		previous = g.OwnerUserID
		g.Status, g.OwnerUserID, g.AcknowledgedAt = StatusSnoozed, nil, nil
		g.SnoozedByUserID, g.SnoozedByServiceAccount, g.SnoozedWhileUrgent = t.user, t.account, t.urgent
	}
	g.SnoozeUntil, g.SnoozeNoEnd = nil, t.end.NoEnd
	details := map[string]any{"no_end": t.end.NoEnd}
	if t.end.Until != nil {
		g.SnoozeUntil = ptr(t.end.Until.UTC().Truncate(time.Microsecond))
		details["until"] = g.SnoozeUntil.Format(time.RFC3339)
	}
	if t.end.Preset != "" {
		details["preset"], details["time_zone"] = string(t.end.Preset), t.end.zone
	}
	c.action, c.details = ActionSnoozed, details
	c.add(entry{Event: EventSnoozed, From: from, To: StatusSnoozed, PreviousOwner: previous,
		SnoozeUntil: g.SnoozeUntil})
	return nil
}

// unsnooze is Unsnooze: firing without an Owner.
type unsnooze struct{}

func (unsnooze) precondition(g *Group) error {
	if g.Status != StatusSnoozed {
		return refusal(CodeNotSnoozed)
	}
	return nil
}

func (unsnooze) apply(_ context.Context, _ Queries, g *Group, c *change) error {
	clearSnooze(g)
	g.Status = StatusFiring
	c.action = ActionUnsnoozed
	c.add(entry{Event: EventUnsnoozed, From: StatusSnoozed, To: StatusFiring})
	return nil
}

// ownerDetails name the Owner who lost an Alert Group in the details of its Audit log entry.
func ownerDetails(ctx context.Context, q Queries, orgID, owner int64) (map[string]any, error) {
	rows, err := q.ListUserRefs(ctx, dbgen.ListUserRefsParams{OrgID: orgID, Ids: []int64{owner}})
	if err != nil {
		return nil, fmt.Errorf("read the owner: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return map[string]any{"previous_owner": rows[0].PublicID}, nil
}

// sentence is a refusal message as the detail of a problem: a capital first letter and a full stop.
func sentence(message string) string {
	if message == "" {
		return ""
	}
	return strings.ToUpper(message[:1]) + message[1:] + "."
}

// Detail is the refusal as the detail of a problem.
func (e *RefusedError) Detail() string { return sentence(e.Message) }

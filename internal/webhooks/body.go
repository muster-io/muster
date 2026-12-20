// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package webhooks

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/webhooks/dbgen"
)

// BodyVersion is the version of the body of events-mode requests (C-15.FR-2): new event names and new fields are added
// within it; removing a field or changing its meaning needs a new version.
const BodyVersion = 1

// Body is the body of an events-mode request (OutgoingWebhookEvent), rendered when the event is queued, so that a
// retry hours later still carries the state the event described.
type Body struct {
	Version    int             `json:"version"`
	Event      string          `json:"event"`
	Notify     bool            `json:"notify"`
	Mentions   []MentionTarget `json:"mentions"`
	Sequence   int64           `json:"sequence"`
	OccurredAt time.Time       `json:"occurred_at"`
	Actor      Actor           `json:"actor"`
	AlertGroup AlertGroup      `json:"alert_group"`
	Alerts     []Alert         `json:"alerts"`
	// Destination is set only on destination_joined, the Destination the Alert Group joined (C-15.FR-2, C-26.FR-5),
	// and on escalation_webhook, the outgoing webhook Destination its step sent to (C-32.FR-13).
	Destination *DestinationRef `json:"destination,omitempty"`
	// Page is set only on paged and page_not_delivered: the people of the Page, its Notification gateway, the reason
	// of a page_not_delivered, and the chain, the step and the importance (C-15.FR-2, C-30.FR-7, C-32.FR-11).
	Page *Page `json:"page,omitempty"`
	// Escalation is set only on escalation_step_skipped, the chain, the step, the reason, and the person of a skip of
	// a person (C-15.FR-2, C-32.FR-14), and on escalation_webhook, the chain and the step (C-32.FR-13).
	Escalation *EscalationStep `json:"escalation_step,omitempty"`
	// Test is set only on the test event of a Destination test (C-16.FR-1), which belongs to no Alert Group's order.
	Test bool `json:"test,omitempty"`
}

// Page is the Page of a paged or a page_not_delivered (WebhookPage): the people it names, the Notification gateway of
// a call, null for a Page by Mention, the reason, null on paged, and the chain and the step that made it and its
// importance, each null when it has none.
type Page struct {
	Users            []User         `json:"users"`
	Gateway          *RouteRef      `json:"gateway"`
	DirectConnection *ConnectionRef `json:"direct_connection"`
	Reason           *string        `json:"reason"`
	Chain            *RouteRef      `json:"chain"`
	Step             *int           `json:"step"`
	Importance       *string        `json:"importance"`
}

// EscalationStep is the step of an escalation_step_skipped or an escalation_webhook (WebhookEscalationStep): its chain,
// null once deleted, its number, the reason of a skip, null on escalation_webhook, whose step was made, and the person
// of a skip of a person, none otherwise.
type EscalationStep struct {
	Chain  *RouteRef `json:"chain"`
	Step   int       `json:"step"`
	Reason *string   `json:"reason"`
	Users  []User    `json:"users"`
}

// ConnectionRef names the Connection of a Page by direct message.
type ConnectionRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

// DestinationRef names the Destination of a destination_joined or an escalation_webhook (WebhookDestinationRef).
type DestinationRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

// Actor is who made the change of an event (WebhookActor): a User or a Service account with the token and the
// Transport, or Muster itself (`system`) with the reason.
type Actor struct {
	Kind      string  `json:"kind"`
	ID        *string `json:"id,omitempty"`
	Name      *string `json:"name,omitempty"`
	Login     *string `json:"login,omitempty"`
	TokenName *string `json:"token_name,omitempty"`
	Transport string  `json:"transport"`
	Reason    *string `json:"reason,omitempty"`
}

// User is a User as the body names them (WebhookUser).
type User struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Login string `json:"login"`
}

// RouteRef names the Route of an Alert Group, or the Notification gateway of a Page (EntityRef).
type RouteRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// AlertGroup is the state of the Alert Group when the event was recorded (WebhookAlertGroup).
type AlertGroup struct {
	Number        int64      `json:"number"`
	ID            string     `json:"id"`
	Title         string     `json:"title"`
	Summary       *string    `json:"summary"`
	Status        string     `json:"status"`
	Owner         *User      `json:"owner,omitempty"`
	Route         RouteRef   `json:"route"`
	Urgent        bool       `json:"urgent"`
	SeverityLevel string     `json:"severity_level"`
	StartedAt     time.Time  `json:"started_at"`
	ResolvedAt    *time.Time `json:"resolved_at"`
	SnoozeUntil   *time.Time `json:"snooze_until"`
	ReopenCount   int64      `json:"reopen_count"`
	URL           string     `json:"url"`
	// Teams are the Teams of the Alert Group in the order they joined (C-25.FR-6), a deleted one by its name.
	Teams []Team `json:"teams"`
	// Assignees are its Assignees with the owning Teams of their chains (C-32.FR-12), none once acknowledged, snoozed
	// or resolved; the Owner is named without a Team (P-89).
	Assignees []Assignee `json:"assignees"`
	// KeptBack says that Maintenance windows keep the Alert Group back: nothing else is delivered for it, while the
	// events mode receives every event (C-34.FR-12, FR-21).
	KeptBack bool `json:"kept_back"`
	// AttachedTo is the main Alert Group it is attached to after the change, nil while it lives on its own
	// (C-37.FR-15, C-15.FR-2).
	AttachedTo *GroupRef `json:"attached_to"`
}

// GroupRef names an Alert Group by public_id and #N (AlertGroupRef).
type GroupRef struct {
	ID     string `json:"id"`
	Number int64  `json:"number"`
}

// Assignee is an Assignee of the Alert Group (WebhookAssignee): the User, and the owning Team of their chain, null for
// none.
type Assignee struct {
	User User  `json:"user"`
	Team *Team `json:"team"`
}

// Team is a Team of the Alert Group (WebhookTeam).
type Team struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

// Alert is one Alert of the Alert Group, by fingerprint (WebhookAlert).
type Alert struct {
	Fingerprint   string            `json:"fingerprint"`
	Status        string            `json:"status"`
	Labels        map[string]string `json:"labels"`
	Annotations   map[string]string `json:"annotations"`
	StartsAt      time.Time         `json:"starts_at"`
	ResolvedAt    *time.Time        `json:"resolved_at"`
	ResolveReason *string           `json:"resolve_reason"`
	GeneratorURL  *string           `json:"generator_url"`
}

// bodyQueries are the queries the bodies read through the transaction of the change.
type bodyQueries interface {
	GetBodyUser(ctx context.Context, arg dbgen.GetBodyUserParams) (dbgen.GetBodyUserRow, error)
	GetBodyServiceAccount(ctx context.Context, arg dbgen.GetBodyServiceAccountParams) (
		dbgen.GetBodyServiceAccountRow, error)
	GetBodyAlertGroup(ctx context.Context, arg dbgen.GetBodyAlertGroupParams) (dbgen.GetBodyAlertGroupRow, error)
	ListBodyAlerts(ctx context.Context, arg dbgen.ListBodyAlertsParams) ([]dbgen.ListBodyAlertsRow, error)
	ListBodyTeams(ctx context.Context, arg dbgen.ListBodyTeamsParams) ([]dbgen.ListBodyTeamsRow, error)
	ListBodyAssignees(ctx context.Context, arg dbgen.ListBodyAssigneesParams) ([]dbgen.ListBodyAssigneesRow, error)
}

var _ delivery.EventBodies = (*Service)(nil)

// EventBodies reads, through the transaction tx of a change, the Alert Group of in as its events carry it — its state
// after the change, its Owner, its Route, its Teams, its Assignees, the main Alert Group it is attached to and its
// Alerts — and the actor of the change, and returns the function that renders the body of each of its events
// (C-15.FR-2, C-37.FR-15).
func (s *Service) EventBodies(ctx context.Context, tx groups.DBTX, in delivery.EventSource) (delivery.BodyFunc,
	error) {
	return s.eventBodies(ctx, dbgen.New(tx), in)
}

func (s *Service) eventBodies(ctx context.Context, q bodyQueries, in delivery.EventSource) (delivery.BodyFunc,
	error) {
	g := in.Group
	ag := AlertGroup{Number: g.Number, ID: g.PublicID, Title: g.Title, Summary: g.Summary, Status: string(g.Status),
		Route: RouteRef{ID: in.RoutePublicID, Name: in.RouteName}, Urgent: g.Urgent,
		SeverityLevel: string(g.Severity), StartedAt: g.CreatedAt.UTC(), ResolvedAt: utc(g.ResolvedAt),
		SnoozeUntil: utc(g.SnoozeUntil), ReopenCount: g.ReopenCount,
		URL:      strings.TrimSuffix(s.cfg.PublicURL, "/") + "/alert-groups/" + g.PublicID,
		KeptBack: g.KeptBack}
	if g.OwnerUserID != nil {
		u, err := q.GetBodyUser(ctx, dbgen.GetBodyUserParams{OrgID: s.orgID, ID: *g.OwnerUserID})
		if err != nil {
			return nil, fmt.Errorf("read the owner of alert group #%d: %w", g.Number, err)
		}
		ag.Owner = &User{ID: u.PublicID, Name: u.Name, Login: u.Login}
	}
	if g.AttachedToID != nil {
		m, err := q.GetBodyAlertGroup(ctx, dbgen.GetBodyAlertGroupParams{OrgID: s.orgID, ID: *g.AttachedToID})
		if err != nil {
			return nil, fmt.Errorf("read the main alert group of alert group #%d: %w", g.Number, err)
		}
		ag.AttachedTo = &GroupRef{ID: m.PublicID, Number: m.Number}
	}
	teams, err := q.ListBodyTeams(ctx, dbgen.ListBodyTeamsParams{OrgID: s.orgID, AlertGroupID: g.ID})
	if err != nil {
		return nil, fmt.Errorf("read the teams of alert group #%d: %w", g.Number, err)
	}
	ag.Teams = make([]Team, len(teams))
	for i, t := range teams {
		ag.Teams[i] = Team{ID: t.PublicID, Name: t.Name, Slug: t.Slug}
	}
	assignees, err := q.ListBodyAssignees(ctx, dbgen.ListBodyAssigneesParams{OrgID: s.orgID, AlertGroupID: g.ID})
	if err != nil {
		return nil, fmt.Errorf("read the assignees of alert group #%d: %w", g.Number, err)
	}
	ag.Assignees = make([]Assignee, len(assignees))
	for i, a := range assignees {
		ag.Assignees[i] = Assignee{User: User{ID: a.PublicID, Name: a.Name, Login: a.Login}}
		if a.TeamPublicID != "" {
			ag.Assignees[i].Team = &Team{ID: a.TeamPublicID, Name: a.TeamName, Slug: a.TeamSlug}
		}
	}
	rows, err := q.ListBodyAlerts(ctx, dbgen.ListBodyAlertsParams{OrgID: s.orgID, AlertGroupID: g.ID})
	if err != nil {
		return nil, fmt.Errorf("read the alerts of alert group #%d: %w", g.Number, err)
	}
	alerts := make([]Alert, 0, len(rows))
	for _, r := range rows {
		a := Alert{Fingerprint: r.Fingerprint, Status: r.State, Labels: kv(r.Labels), Annotations: kv(r.Annotations),
			StartsAt: r.StartsAt.UTC()}
		if r.EndedAt.Valid {
			a.ResolvedAt = utc(&r.EndedAt.Time)
		}
		if r.ResolveReason.Valid {
			a.ResolveReason = &r.ResolveReason.String
		}
		if r.GeneratorUrl.Valid && r.GeneratorUrl.String != "" {
			a.GeneratorURL = &r.GeneratorUrl.String
		}
		alerts = append(alerts, a)
	}
	actor, err := s.actor(ctx, q, in.Actor)
	if err != nil {
		return nil, err
	}
	return func(e delivery.EventBody) ([]byte, error) {
		a := actor
		if e.Event.BySystem {
			a = Actor{Kind: string(audit.ActorSystem), Transport: string(audit.TransportSystem)}
		}
		if a.Kind == string(audit.ActorSystem) && e.Event.Reason != "" {
			reason := e.Event.Reason
			a.Reason = &reason
		}
		b := Body{Version: BodyVersion, Event: string(e.Event.Event), Notify: e.Notify,
			Mentions: MentionTargets(e.Mentions), Sequence: e.Event.Seq, OccurredAt: e.OccurredAt.UTC(), Actor: a,
			AlertGroup: ag, Alerts: alerts}
		if !e.Notify {
			b.Mentions = []MentionTarget{}
		}
		if d := e.Event.Destination; d != nil && (e.Event.Event == groups.EventDestinationJoined ||
			e.Event.Event == groups.EventEscalationWebhook) {
			b.Destination = &DestinationRef{ID: d.PublicID, Name: d.Name, Type: d.Type}
		}
		if p := e.Event.Page; p != nil && (e.Event.Event == groups.EventPageNotDelivered ||
			e.Event.Event == groups.EventPaged) {
			b.Page = pageOf(p, e.Event.Chain)
		}
		if c := e.Event.Chain; c != nil && (e.Event.Event == groups.EventEscalationStepSkipped ||
			e.Event.Event == groups.EventEscalationWebhook) {
			b.Escalation = escalationOf(c, e.Event.Reason, e.Event.Page)
		}
		return json.Marshal(b)
	}, nil
}

// pageOf is the Page of a paged or a page_not_delivered as the body names it, with the chain and the step c of the
// event, nil for none, and a chain deleted since as null.
func pageOf(p *groups.Page, c *groups.ChainEntry) *Page {
	out := &Page{Users: make([]User, len(p.Users))}
	for i, u := range p.Users {
		out.Users[i] = User{ID: u.PublicID, Name: u.Name, Login: u.Login}
	}
	if conn := p.DirectConnection; conn != nil {
		out.DirectConnection = &ConnectionRef{ID: conn.PublicID, Name: conn.Name, Type: conn.Type}
	}
	if g := p.Gateway; g != nil {
		out.Gateway = &RouteRef{ID: g.PublicID, Name: g.Name}
	}
	if p.Reason != "" {
		reason := p.Reason
		out.Reason = &reason
	}
	if c != nil && c.Step > 0 {
		step := c.Step
		out.Step = &step
		if c.ChainPublicID != "" {
			out.Chain = &RouteRef{ID: c.ChainPublicID, Name: c.ChainName}
		}
	}
	if p.Importance != "" {
		importance := p.Importance
		out.Importance = &importance
	}
	return out
}

// escalationOf is the step of an escalation_step_skipped or an escalation_webhook as the body names it, with the reason
// of a skip and the person of page, if any.
func escalationOf(c *groups.ChainEntry, reason string, page *groups.Page) *EscalationStep {
	out := &EscalationStep{Step: c.Step, Users: []User{}}
	if reason != "" {
		out.Reason = &reason
	}
	if c.ChainPublicID != "" {
		out.Chain = &RouteRef{ID: c.ChainPublicID, Name: c.ChainName}
	}
	if page != nil {
		for _, u := range page.Users {
			out.Users = append(out.Users, User{ID: u.PublicID, Name: u.Name, Login: u.Login})
		}
	}
	return out
}

// actor is the actor of a change as the body names it: a User with their login, a Service account with its token, or
// Muster itself.
func (s *Service) actor(ctx context.Context, q bodyQueries, a groups.Actor) (Actor, error) {
	out := Actor{Kind: string(a.Kind), Transport: string(a.Transport)}
	if out.Transport == "" {
		out.Transport = string(audit.TransportSystem)
	}
	if a.Person.TokenName != "" {
		name := a.Person.TokenName
		out.TokenName = &name
	}
	switch a.Kind {
	case audit.ActorUser:
		u, err := q.GetBodyUser(ctx, dbgen.GetBodyUserParams{OrgID: s.orgID, ID: a.Person.ID})
		if err != nil {
			return Actor{}, fmt.Errorf("read the user of the change: %w", err)
		}
		out.ID, out.Name, out.Login = &u.PublicID, &u.Name, &u.Login
	case audit.ActorServiceAccount:
		sa, err := q.GetBodyServiceAccount(ctx, dbgen.GetBodyServiceAccountParams{OrgID: s.orgID, ID: a.Person.ID})
		if err != nil {
			return Actor{}, fmt.Errorf("read the service account of the change: %w", err)
		}
		out.ID, out.Name = &sa.PublicID, &sa.Name
	default:
		out.Kind, out.TokenName = string(audit.ActorSystem), nil
	}
	return out, nil
}

// kv reads a JSON object of strings; anything else is empty.
func kv(raw []byte) map[string]string {
	out := map[string]string{}
	_ = json.Unmarshal(raw, &out) // the columns hold JSON objects of strings
	return out
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

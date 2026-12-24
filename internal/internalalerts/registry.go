// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Package internalalerts holds the closed registry of Internal alerts (C-06.FR-14, ADR-0014) and raises and resolves
// them. An Internal alert is an Alert of the built-in "Muster" Integration: each raise and each resolve is a synthetic
// Stored Snapshot of that Integration, marked internal, written in the caller's transaction and processed by the
// Snapshot worker in order with the Integration's other Snapshots. A configuration entity appears in the labels by its
// immutable id, with its current name in a separate label, and the fingerprint is computed from alertname and the id
// labels only, so that renaming the entity updates the open Internal alert instead of starting a new one.
package internalalerts

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The severities of Internal alerts.
const (
	SeverityCritical = "critical"
	SeverityWarning  = "warning"
)

// The entity labels of Internal alerts: the immutable id of a configuration entity, with its name in a label of its
// own.
const (
	EntityIntegration = "integration"
	EntityRoute       = "route"
	EntityDestination = "destination"
	EntitySchedule    = "schedule"
	EntityConnection  = "connection"
)

// The labels of the Team an Internal alert with TeamLabel is about: its immutable id and its current name.
const (
	LabelTeamID   = "team_id"
	LabelTeamName = "team_name"
)

// The annotations every Internal alert carries; Annotations of a Definition add others.
var builtinAnnotations = []string{"summary", "description", "runbook_url"}

// Definition is one Internal alert of the registry.
type Definition struct {
	// Name is the alertname, shared with the chart rule for the same condition.
	Name     string
	Severity string
	// Entity is the label of the entity's immutable id, and NameLabel the label of its current name; Extra are the
	// other labels it carries.
	Entity    string
	NameLabel string
	Extra     []string
	// OrEntity is the other entity it may be about instead, OrNameLabel the label of that entity's name, and OrSummary
	// and OrDescription its annotations then: MusterTemplateError is about a Route or about a Destination. An alert
	// about one carries no label of the other.
	OrEntity      string
	OrNameLabel   string
	OrSummary     string
	OrDescription string
	// StaticLabels adds the Static labels of the Integration it is about; the labels above win over a Static label
	// of the same name.
	StaticLabels bool
	// TeamLabel adds, under the Organization's Team label, the slug of the Team its entity belongs to, outside the
	// fingerprint like a name label, so that the alert belongs to the Team (C-25.FR-5); its Extra labels name the
	// Team by LabelTeamID and LabelTeamName, and TeamExtra gives the extra labels of a raise.
	TeamLabel bool
	// Annotations are the annotations it carries besides summary, description and runbook_url, whose values a raise
	// gives; {<annotation>} in its Summary and Description stands for the value.
	Annotations []string
	// Condition says while what it fires; Summary and Description are its annotations, where {name} is the entity's
	// current name and, with TeamLabel, {team} the Team's.
	Condition   string
	Summary     string
	Description string
	// Capability raises it.
	Capability string
}

// Runbook is the page of the documentation site for the Internal alert, under the runbook base URL.
func (d *Definition) Runbook() string {
	return "operations/runbooks/" + d.Name + "/"
}

// Labels are the label names it carries besides alertname and severity, in order.
func (d *Definition) Labels() []string {
	out := []string{}
	if d.Entity != "" {
		out = append(out, d.Entity, d.NameLabel)
	}
	if d.OrEntity != "" {
		out = append(out, d.OrEntity, d.OrNameLabel)
	}
	return append(out, d.Extra...)
}

// reserved reports whether a Static label, or the Team label, named name gives way to a label of d itself.
func (d *Definition) reserved(name string) bool {
	return name == "alertname" || name == "severity" || slices.Contains(d.Labels(), name)
}

// TeamExtra are the extra labels of a raise of an Internal alert with TeamLabel about an entity of the Team teamID,
// named teamName, whose slug is slug, under the Organization's Team label teamLabel.
func TeamExtra(teamID, teamName, teamLabel, slug string) map[string]string {
	return map[string]string{LabelTeamID: teamID, LabelTeamName: teamName, teamLabel: slug}
}

// SnapshotTruncated is raised while any groupKey of an Integration is truncated (C-06.FR-6).
var SnapshotTruncated = register(&Definition{
	Name:      "MusterSnapshotTruncated",
	Severity:  SeverityWarning,
	Entity:    EntityIntegration,
	NameLabel: "integration_name",
	Condition: "An Integration has a truncated groupKey: Alertmanager cut a Snapshot with max_alerts, so Muster keeps " +
		"the unlisted Alerts alive and cannot resolve them by absence. It resolves with the next untruncated " +
		"Snapshot of every truncated groupKey.",
	Summary: "Alertmanager truncates the Snapshots of Integration {name}",
	Description: "Alertmanager sent a Snapshot with truncatedAlerts above 0 for Integration {name}: the receiver " +
		"has max_alerts set. Muster keeps the Alerts it does not list alive and cannot tell when they resolve. Set " +
		"max_alerts: 0 on the Muster receiver.",
	Capability: "C-06",
})

// HeartbeatLost is raised while an Integration is Heartbeat lost (C-07.FR-4).
var HeartbeatLost = register(&Definition{
	Name:         "MusterHeartbeatLost",
	Severity:     SeverityCritical,
	Entity:       EntityIntegration,
	NameLabel:    "integration_name",
	StaticLabels: true,
	Condition: "An Integration is Heartbeat lost: no Heartbeat signal arrived within its Heartbeat timeout, so the " +
		"path from its Alertmanager to Muster may be interrupted and Stale resolution is paused. It resolves with the " +
		"next signal, when the Heartbeat is turned off or when the Integration is deleted.",
	Summary: "No Heartbeat from the Alertmanager of Integration {name}",
	Description: "Muster has received no Heartbeat signal for Integration {name} within its Heartbeat timeout: " +
		"Alertmanager, its Heartbeat route or its network path to Muster may have stopped working, and new alerts may " +
		"not arrive. Nothing is resolved as Stale until the signal returns.",
	Capability: "C-07",
})

// DestinationBroken is raised while a Destination is Broken (C-11.FR-9).
var DestinationBroken = register(&Definition{
	Name:      "MusterDestinationBroken",
	Severity:  SeverityCritical,
	Entity:    EntityDestination,
	NameLabel: "destination_name",
	Condition: "A Destination is Broken: the messenger answered with a Fatal error, or with Transient errors until the " +
		"budget ran out, so its deliveries wait. It resolves when a probe, a Destination check or a Destination test " +
		"succeeds.",
	Summary: "Destination {name} is Broken",
	Description: "Muster cannot deliver to Destination {name}: the messenger refuses or does not answer, and new " +
		"Alert Groups wait. The Destination page shows the reason. Muster probes it every " +
		"delivery.broken_probe_interval and sends the current state once it recovers.",
	Capability: "C-11",
})

var (
	registry []*Definition
	nameRe   = regexp.MustCompile(`^Muster[A-Z][A-Za-z0-9]*$`)
	labelRe  = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
)

// register adds an Internal alert to the registry; only this package declares them.
func register(d *Definition) *Definition {
	registry = append(registry, d)
	return d
}

// Lookup is the Internal alert named name, or nil.
func Lookup(name string) *Definition {
	for _, d := range registry {
		if d.Name == name {
			return d
		}
	}
	return nil
}

// ReservedLabels are the labels that an Internal alert sets itself, sorted: alertname, severity and every label of the
// registry. The Team label may not be one of them (C-25.FR-5, C-20.FR-1), so a new Internal alert extends the list by
// registering.
func ReservedLabels() []string {
	out := []string{"alertname", "severity"}
	for _, d := range registry {
		out = append(out, d.Labels()...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Definitions returns the registry sorted by name, after checking it: names are unique and start with Muster, the
// severity is known, an entity label has a name label, label names are valid and unique, and the texts are set.
func Definitions() ([]*Definition, error) {
	var errs []error
	seen := map[string]bool{}
	for _, d := range registry {
		switch {
		case !nameRe.MatchString(d.Name):
			errs = append(errs, fmt.Errorf("internal alert %q: the name is not Muster<Name>", d.Name))
		case seen[d.Name]:
			errs = append(errs, fmt.Errorf("internal alert %q is registered twice", d.Name))
		}
		seen[d.Name] = true
		if d.Severity != SeverityCritical && d.Severity != SeverityWarning {
			errs = append(errs, fmt.Errorf("internal alert %q: unknown severity %q", d.Name, d.Severity))
		}
		switch d.Entity {
		case "":
			if d.NameLabel != "" {
				errs = append(errs, fmt.Errorf("internal alert %q: a name label without an entity", d.Name))
			}
		case EntityIntegration, EntityRoute, EntityDestination, EntitySchedule, EntityConnection:
			if d.NameLabel != d.Entity+"_name" {
				errs = append(errs, fmt.Errorf("internal alert %q: the name label of %s is %s_name", d.Name, d.Entity,
					d.Entity))
			}
		default:
			errs = append(errs, fmt.Errorf("internal alert %q: unknown entity %q", d.Name, d.Entity))
		}
		labels := d.Labels()
		for _, l := range labels {
			if !labelRe.MatchString(l) || l == "alertname" || l == "severity" {
				errs = append(errs, fmt.Errorf("internal alert %q: invalid label %q", d.Name, l))
			}
		}
		if len(slices.Compact(slices.Sorted(slices.Values(labels)))) != len(labels) {
			errs = append(errs, fmt.Errorf("internal alert %q: a label is listed twice", d.Name))
		}
		switch d.OrEntity {
		case "":
			if d.OrNameLabel != "" || d.OrSummary != "" || d.OrDescription != "" {
				errs = append(errs, fmt.Errorf("internal alert %q: texts of another entity without one", d.Name))
			}
		case EntityIntegration, EntityRoute, EntityDestination:
			if d.OrEntity == d.Entity || d.Entity == "" || d.OrNameLabel != d.OrEntity+"_name" ||
				strings.TrimSpace(d.OrSummary) == "" || strings.TrimSpace(d.OrDescription) == "" {
				errs = append(errs, fmt.Errorf("internal alert %q: the other entity %s needs its name label %s_name "+
					"and its texts", d.Name, d.OrEntity, d.OrEntity))
			}
		default:
			errs = append(errs, fmt.Errorf("internal alert %q: unknown entity %q", d.Name, d.OrEntity))
		}
		if d.StaticLabels && d.Entity != EntityIntegration {
			errs = append(errs, fmt.Errorf("internal alert %q: Static labels need the integration entity", d.Name))
		}
		if d.TeamLabel && (d.Entity == "" || d.StaticLabels || !slices.Contains(d.Extra, LabelTeamID) ||
			!slices.Contains(d.Extra, LabelTeamName)) {
			errs = append(errs, fmt.Errorf("internal alert %q: the Team label needs an entity, the extra labels %s and "+
				"%s, and no Static labels", d.Name, LabelTeamID, LabelTeamName))
		}
		for _, a := range d.Annotations {
			if !labelRe.MatchString(a) || slices.Contains(builtinAnnotations, a) {
				errs = append(errs, fmt.Errorf("internal alert %q: invalid annotation %q", d.Name, a))
			}
		}
		if strings.TrimSpace(d.Condition) == "" || strings.TrimSpace(d.Summary) == "" ||
			strings.TrimSpace(d.Description) == "" || d.Capability == "" {
			errs = append(errs, fmt.Errorf("internal alert %q: condition, summary, description and capability are "+
				"required", d.Name))
		}
	}
	out := slices.Clone(registry)
	slices.SortFunc(out, func(a, b *Definition) int { return strings.Compare(a.Name, b.Name) })
	return out, errors.Join(errs...)
}

// TemplateError is raised while a template of a Route keeps failing (C-12.FR-6, ADR-0012), or a request template of
// an outgoing webhook (C-15.FR-7).
var TemplateError = register(&Definition{
	Name:        "MusterTemplateError",
	Severity:    SeverityWarning,
	Entity:      EntityRoute,
	NameLabel:   "route_name",
	OrEntity:    EntityDestination,
	OrNameLabel: "destination_name",
	Extra:       []string{"template"},
	Condition: "A Route template failed and a substitute was used, or a request template failed and the outgoing webhook " +
		"was not sent. Active Message profiles keep the warning until the last failing part recovers or retires. " +
		"Earlier Routes clear it on a successful render or replacement of the failing template.",
	Summary: "A template of Route {name} keeps failing",
	Description: "A message template of Route {name} failed. Check System status and the Route's Message settings. " +
		"For active Message profiles inspect each channel and slot. The warning clears when the last failing part " +
		"renders successfully or leaves use.",
	OrSummary: "A request template of Destination {name} keeps failing",
	OrDescription: "A request template of the outgoing webhook Destination {name} failed while rendering, so that " +
		"request was not sent and its delivery is Not delivered. The Destination page shows the error with its line " +
		"and column; fix the request templates of the Destination.",
	Capability: "C-12",
})

// OIDCSecretExpiring is raised while the OIDC client secret expires within oidc.secret_expiry_lead (C-19.FR-5).
var OIDCSecretExpiring = register(&Definition{
	Name:     "MusterOIDCSecretExpiring",
	Severity: SeverityWarning,
	Condition: "The OIDC client secret expires within oidc.secret_expiry_lead, by the expiry date an Admin entered in " +
		"the OIDC settings. It resolves when the date moves further out or is removed.",
	Summary: "The OIDC client secret expires soon",
	Description: "The client secret Muster uses to sign people in through the identity provider expires soon, by the " +
		"date entered in the OIDC settings. Create a new secret at the identity provider, enter it and its expiry date " +
		"in the OIDC settings; until then sign-in through OIDC keeps working.",
	Capability: "C-19",
})

// ScheduleGap is raised while a Schedule whose gap alert is active has a gap now or one that starts within
// schedule.gap_alert_horizon (C-27.FR-7); it carries the Team's slug under the Team label, so that it belongs to the
// Schedule's Team (C-25.FR-5).
var ScheduleGap = register(&Definition{
	Name:        "MusterScheduleGap",
	Severity:    SeverityWarning,
	Entity:      EntitySchedule,
	NameLabel:   "schedule_name",
	Extra:       []string{LabelTeamID, LabelTeamName},
	TeamLabel:   true,
	Annotations: []string{"gap_start"},
	Condition: "A Schedule whose gap alert is active — schedule.gap_alert on, or by default while the Schedule is its " +
		"Team's main one — has a gap now or one that starts within schedule.gap_alert_horizon: a time when no " +
		"Override and no Rotation layer has a Shift with a person who may be Paged. The annotation gap_start says when " +
		"the nearest gap starts. It resolves when no gap is current or within the horizon, when the gap alert is no " +
		"longer active or when the Schedule is deleted.",
	Summary: "No one is On-call in Schedule {name} of {team}",
	Description: "Schedule {name} of Team {team} has a gap from {gap_start}: no Override and no Rotation layer has a " +
		"Shift with a person who may be Paged, so nobody is On-call then. Fill it with an Override or a change of the " +
		"Rotation layers on the Schedule page, as the runbook describes.",
	Capability: "C-27",
})

// NotificationGatewayBroken is raised while a Notification gateway is Broken (C-30.FR-8).
var NotificationGatewayBroken = register(&Definition{
	Name:      "MusterNotificationGatewayBroken",
	Severity:  SeverityCritical,
	Entity:    EntityConnection,
	NameLabel: "connection_name",
	Condition: "A Notification gateway is Broken: a call through it was answered with a Fatal error, such as a refused " +
		"token, or failed until delivery.transient_budget was used, so the calls that come due end Not delivered. It " +
		"resolves when a probe through info or a check of the Connection succeeds, or when the Connection is deleted.",
	Summary: "Notification gateway {name} is Broken",
	Description: "Muster cannot call or text through the Notification gateway {name}: the bridge or its provider " +
		"refuses or does not answer, and calls that come due end Not delivered and are not sent later. The Connection " +
		"page and the Request log show the reason. Muster probes it every delivery.broken_probe_interval; fix the " +
		"bridge's credentials or its provider as the runbook describes.",
	Capability: "C-30",
})

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages/dbgen"
	"github.com/muster-io/muster/internal/templates"
)

// Simulation selects a private sample. A real Alert Group is named on
// PreviewRequest, as in C-38. A nil Simulation preserves every legacy path.
type Simulation struct {
	Example, Status, Event string
	Webhook                *templates.Data
	StartedAt, ResolvedAt  *time.Time
	AlertCount             *int
	ResolvedCount          *int64
	ResolvedIndices        []int64
}

// PreviewState reports membership before display filters and limits.
type PreviewState struct {
	Example, AlertGroupID, Status, Language string
	Firing, Resolved                        int64
	StartedAt                               time.Time
	ResolvedAt                              *time.Time
}

// A suffix takes a single boundary even in a large Alert Group. An empty
// non-nil slice selects no resolutions. The zero value uses stored state.
type previewSelection struct {
	from int64
	ids  []int64
	at   pgtype.Timestamptz
}

func invalidSimulation(path, detail string) error {
	return &messageprofiles.FieldError{Pointer: "/simulation/" + path, Code: "invalid_format", Detail: detail}
}

func (r *Renderer) simulationSource(v *Simulation, set settings) (*Source, string, error) {
	if v.Webhook != nil {
		src := r.sampleSource(*v.Webhook, set)
		src.Status = v.Webhook.Status
		if len(src.Alerts) > 0 {
			src.StartedAt = src.Alerts[0].StartsAt
		}
		for _, a := range src.Alerts {
			if a.StartsAt.Before(src.StartedAt) {
				src.StartedAt = a.StartsAt
			}
			if src.Status == ColourResolved && a.EndsAt != nil && (src.ResolvedAt == nil || a.EndsAt.After(*src.ResolvedAt)) {
				src.ResolvedAt = a.EndsAt
			}
		}
		return src, "alertmanager", nil
	}
	switch v.Example {
	case "mixed_statuses":
		src := r.exampleOf(set, "checkout-1", "checkout-2", "checkout-3")
		src.Alerts[2].Firing, src.Alerts[2].EndsAt = false, new(r.business.Now().UTC())
		return src, SampleExample, nil
	case "single_alert", "unavailable_link", "long_content":
		src := r.exampleOf(set, "checkout-1")
		a := &src.Alerts[0]
		switch v.Example {
		case "unavailable_link":
			delete(a.Annotations, "runbook_url")
			a.GeneratorURL = ""
		case "long_content":
			src.Description = strings.Repeat(src.Description+" ", 160)
			a.Annotations["description"] = src.Description
		}
		return src, SampleExample, nil
	default:
		return nil, "", &messageprofiles.FieldError{Pointer: "/source", Code: "invalid_format", Detail: "Choose a preview source."}
	}
}

func (v *Simulation) lifecycle(src *Source, now time.Time) error {
	if v.Event != "" && !ThreadSupported(v.Event) {
		return invalidSimulation("event", "Choose a supported Thread event.")
	}
	if v.StartedAt != nil {
		src.StartedAt = v.StartedAt.UTC()
	}
	if v.Status != "" && v.Status != src.Status {
		src.Status, src.Unclaimed, src.Escalating = v.Status, false, false
		src.Owner, src.SnoozedBy, src.ResolvedBy = "", "", ""
		src.SnoozeUntil, src.AcknowledgedAt, src.ResolvedAt = nil, nil, nil
		src.SnoozeNoEnd, src.ChainsStopped = false, false
		src.ResolvedByKind, src.ResolveReason, src.ResolveReasonText = "", "", ""
		src.ResolvedWith = 0
		switch src.Status {
		case ColourAcknowledged:
			src.Owner, src.AcknowledgedAt = "Alex", &now
		case ColourSnoozed:
			src.SnoozedBy, src.SnoozeNoEnd = "Alex", true
		}
	}
	if src.Status != ColourResolved {
		if v.ResolvedAt != nil {
			return invalidSimulation("resolved_at", "Only a Resolved Alert Group has a resolution time.")
		}
		return nil
	}
	if v.ResolvedAt != nil {
		src.ResolvedAt = new(v.ResolvedAt.UTC())
	} else if src.ResolvedAt == nil {
		src.ResolvedAt = &now
	}
	if src.ResolvedAt.Before(src.StartedAt) {
		return invalidSimulation("resolved_at", "Resolution cannot precede the start of the Alert Group.")
	}
	return nil
}

// simulate runs once in the preview transaction. Only resizing materializes
// real rows as a synthetic sample. Otherwise SQL keeps the full comparison set.
func (r *Renderer) simulate(ctx context.Context, q queries, src *Source, in ProfileRequest, set settings) (*PreviewState, error) {
	v := in.Simulation
	now := r.business.Now().UTC()
	src.Route = set.route
	src.Route.Language = language(cmp.Or(in.Language, set.route.Language))
	if err := v.lifecycle(src, now); err != nil {
		return nil, err
	}
	var resize int32
	if v.AlertCount != nil {
		n := *v.AlertCount
		if n < 1 || n > 1000 {
			return nil, invalidSimulation("alert_count", "Choose between 1 and 1000 Alerts.")
		}
		resize = int32(n)
	}
	if v.ResolvedCount != nil && v.ResolvedIndices != nil {
		return nil, invalidSimulation("resolved_indices", "Choose one membership selector.")
	}
	if src.ID != 0 {
		if err := r.previewMembership(ctx, q, src, in, now, resize); err != nil {
			return nil, err
		}
	}
	if src.ID == 0 {
		if err := v.sampleMembership(src, now); err != nil {
			return nil, err
		}
	}
	return &PreviewState{Example: v.Example, AlertGroupID: src.PublicID, Language: src.Route.Language, Status: src.Status,
		StartedAt: src.StartedAt, ResolvedAt: src.ResolvedAt, Firing: src.FiringCount, Resolved: src.TotalAlerts - src.FiringCount}, nil
}

func (v *Simulation) positions(total int64) (map[int64]bool, error) {
	if n := v.ResolvedCount; n != nil && (*n < 0 || *n > total) {
		return nil, invalidSimulation("resolved_count", "The number resolved must be within the sample.")
	}
	selected := make(map[int64]bool, len(v.ResolvedIndices))
	for i, index := range v.ResolvedIndices {
		if index < 0 || index >= total || selected[index] {
			return nil, invalidSimulation(fmt.Sprintf("resolved_indices/%d", i), "Choose a distinct position in the sample.")
		}
		selected[index] = true
	}
	return selected, nil
}

func (v *Simulation) sampleMembership(src *Source, now time.Time) error {
	n := len(src.Alerts)
	if v.AlertCount != nil {
		n = *v.AlertCount
	}
	selected, err := v.positions(int64(n))
	if err != nil {
		return err
	}
	if n > 0 && len(src.Alerts) == 0 {
		return invalidSimulation("alert_count", "The source has no Alerts to repeat.")
	}
	// Maps and strings are immutable here. Bound their encoded size as
	// well, since later renderers may process or serialize every copy.
	const maxExtra = 1 << 20
	size, original := 0, len(src.Alerts)
	for i := original; i < n; i++ {
		a := src.Alerts[i%original]
		raw, err := json.Marshal(a)
		if err != nil || len(raw) > maxExtra-size {
			return invalidSimulation("alert_count", "Additional Alert copies exceed 1 MiB.")
		}
		size += len(raw)
		src.Alerts = append(src.Alerts, a)
	}
	src.Alerts = src.Alerts[:n]
	src.TotalAlerts, src.FiringCount = int64(n), 0
	for i := range src.Alerts {
		a := &src.Alerts[i]
		a.sampleIndex = i + 1
		wasFiring := a.Firing
		if v.ResolvedCount != nil {
			a.Firing = int64(i) < src.TotalAlerts-*v.ResolvedCount
		} else if v.ResolvedIndices != nil {
			a.Firing = !selected[int64(i)]
		}
		// Alertmanager can set a future expiry even on a firing Alert.
		// Only a transition replaces the source timestamp.
		if a.Firing != wasFiring {
			if a.Firing {
				a.EndsAt = nil
			} else {
				a.EndsAt = &now
			}
		}
		if a.Firing {
			src.FiringCount++
		}
	}
	return nil
}

func (r *Renderer) previewMembership(ctx context.Context, q queries, src *Source, in ProfileRequest, now time.Time, resize int32) error {
	v := in.Simulation
	rows := dbgen.ListPreviewAlertsParams{OrgID: r.orgID, AlertGroupID: src.ID, Lim: ReadAlerts}
	if resize > 0 {
		rows.SourceOrder, rows.Lim = true, resize
	} else {
		p := dbgen.GetPreviewMembershipParams{OrgID: r.orgID, AlertGroupID: src.ID, ResolvedIndices: v.ResolvedIndices}
		if v.ResolvedCount != nil {
			p.ResolvedCount = *v.ResolvedCount
		}
		group, err := q.GetPreviewMembership(ctx, p)
		if err != nil {
			return fmt.Errorf("read preview membership: %w", err)
		}
		src.TotalAlerts, src.FiringCount = group.Firing+group.Resolved, group.Firing
		if _, err := v.positions(src.TotalAlerts); err != nil {
			return err
		}
		if v.ResolvedCount != nil || v.ResolvedIndices != nil {
			src.selection = previewSelection{from: group.ResolvedFrom, ids: append([]int64{}, group.ResolvedIds...),
				at: pgtype.Timestamptz{Time: now, Valid: true}}
			rows.PreviewResolvedFrom, rows.PreviewResolvedIds = src.selection.from, src.selection.ids
			src.FiringCount = src.TotalAlerts - p.ResolvedCount - int64(len(p.ResolvedIndices))
		}
		reply := in
		reply.Event = v.Event
		if linkBlock(in.Blocks) < 0 && v.Event != EventAckTimeout && (!threadRows(v.Event) || linkBlock(reply.withThread().Blocks) < 0) {
			return nil
		}
	}
	alerts, err := q.ListPreviewAlerts(ctx, rows)
	if err != nil {
		return fmt.Errorf("read preview Alerts: %w", err)
	}
	for _, row := range alerts {
		a := SourceAlert{AlertID: row.AlertID, Episode: row.Episode, IntegrationID: row.IntegrationID,
			Fingerprint: row.Fingerprint, Labels: jsonMap(row.Labels), Annotations: jsonMap(row.Annotations),
			StartsAt: row.StartsAt.UTC(), Firing: row.Firing, GeneratorURL: row.GeneratorUrl.String}
		if !a.Firing {
			a.EndsAt = timeOf(row.EndedAt)
			if a.EndsAt == nil && src.selection.at.Valid {
				a.EndsAt = &now
			}
		}
		src.Alerts = append(src.Alerts, a)
	}
	if rows.SourceOrder {
		src.ID = 0
	}
	return nil
}

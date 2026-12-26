// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages/dbgen"
)

// profileData is the comparison set reduced to per-key facts plus a bounded
// list of Alerts. Only the latter depends on how many rows the editor asks for.
type profileData struct {
	firing, resolved    int64 // Eligible Alerts for comparison, rows and overflow.
	total               int64 // All current Alerts for the Information block.
	labels, annotations map[string]profileAggregate
	rows                []SourceAlert
	// Group pairs at the time a single new Alert joined. Separate from
	// the aggregates, which always describe the eligible event rows.
	addedCommon map[string]string
}

type profileAggregate struct {
	Key        string
	Annotation bool
	Present    int64
	Distinct   int64  `json:"distinct_count"`
	First      string `json:"first_value"`
	FirstText  string `json:"first_text"`
	Samples    []string
}

func (d profileData) common(a profileAggregate) bool {
	return a.Distinct == 1 && a.Present == d.firing+d.resolved
}

func profileNumber(v any, fallback int) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		// A valid distinct_limit can exceed the number of values we could
		// ever read. Avoid overflowing a Go integer on conversion.
		if n >= float64(math.MaxInt) {
			return math.MaxInt
		}
		return int(n)
	default:
		return fallback
	}
}

func profileNames(v any) []string {
	switch names := v.(type) {
	case []string:
		return names
	case []any:
		out := make([]string, len(names))
		for i, name := range names {
			out[i], _ = name.(string)
		}
		return out
	}
	return nil
}

// A nil slice selects every key in SQL. An explicit empty list adds none.
func addAnnotationKeys(keys []string, names any) []string {
	if keys == nil || names == nil {
		return nil
	}
	return append(keys, profileNames(names)...)
}

func profileQuery(blocks []messageprofiles.Block, instance, exclusions []string) dbgen.GetProfileAlertsParams {
	p := dbgen.GetProfileAlertsParams{ShowResolved: true, Lim: CompactAlertsListed,
		InstanceLabels: instance, ActiveOrder: "newest", ResolvedOrder: "latest",
		AnnotationKeys: []string{}, UniqueAnnotationKeys: []string{}}
	for _, b := range blocks {
		s := b.Settings
		if b.Kind == "alerts" {
			p.ShowResolved = s["show_resolved"] != false
			p.ActiveOrder = cmp.Or(profileString(s["order"]), "identifier")
			p.ResolvedOrder = cmp.Or(profileString(s["resolved_order"]), "latest")
			p.OrderLabel, p.ResolvedOrderLabel = profileString(s["order_label"]), profileString(s["resolved_order_label"])
			p.AllowedKeys = profileNames(s["allow"])
			p.ExcludedKeys = profileNames(s["exclude"])
			if s["inherit_exclusions"] != false {
				p.ExcludedKeys = slices.Concat(p.ExcludedKeys, exclusions)
			}
			if n := profileNumber(s["limit"], CompactAlertsListed); n >= 1 && n <= 20 {
				p.Lim = int32(n)
			}
		}
		if s["enabled"] == false {
			continue
		}
		switch {
		case b.Kind == "labels" && s["source"] != "group" && s["source"] != "common" && s["distinct_values"] == "unique":
			p.LabelLimit = max(p.LabelLimit, int64(profileNumber(s["distinct_limit"], 5)))
		case b.Kind == "summary" || b.Kind == "description":
			key := cmp.Or(profileString(s["source"]), b.Kind)
			p.TextKeys = append(p.TextKeys, key)
			p.AnnotationKeys = addAnnotationKeys(p.AnnotationKeys, []string{key})
			if s["differences"] == "unique" {
				p.UniqueAnnotationKeys = addAnnotationKeys(p.UniqueAnnotationKeys, []string{key})
			}
		case b.Kind == "annotations":
			p.AnnotationKeys = addAnnotationKeys(p.AnnotationKeys, s["annotations"])
			if s["differences"] == "unique" {
				p.UniqueAnnotationKeys = addAnnotationKeys(p.UniqueAnnotationKeys, s["annotations"])
			}
		}
	}
	return p
}

// loadProfileData reads membership and aggregates together. Never mix the
// results of two statements racing a Resolve, a move or another firing.
func (r *Renderer) loadProfileData(ctx context.Context, q queries, src *Source, blocks []messageprofiles.Block, exclusions []string) (profileData, error) {
	p := profileQuery(blocks, src.InstanceLabels, exclusions)
	if src.ID == 0 {
		return sampleProfileData(src.Alerts, p), nil
	}
	p.OrgID, p.AlertGroupID = r.orgID, src.ID
	p.PreviewResolvedFrom, p.PreviewResolvedIds, p.PreviewAt = src.selection.from, src.selection.ids, src.selection.at
	row, err := q.GetProfileAlerts(ctx, p)
	if err != nil {
		return profileData{}, fmt.Errorf("read Alert Group #%d for its Message profile: %w", src.Number, err)
	}
	d := profileData{firing: row.Firing, resolved: row.Resolved, total: row.Total,
		labels: make(map[string]profileAggregate), annotations: make(map[string]profileAggregate)}
	var pairs []profileAggregate
	if err := json.Unmarshal(row.Pairs, &pairs); err != nil {
		return profileData{}, fmt.Errorf("read Message profile aggregates: %w", err)
	}
	for _, a := range pairs {
		if a.Annotation {
			d.annotations[a.Key] = a
		} else {
			d.labels[a.Key] = a
		}
	}
	if err := json.Unmarshal(row.Alerts, &d.rows); err != nil {
		return profileData{}, fmt.Errorf("read Message profile Alerts: %w", err)
	}
	return d, nil
}

// Examples and Stored Snapshots are already in memory. A webhook's common
// labels can describe a different set of Alerts after the visibility filter.
func sampleProfileData(alerts []SourceAlert, p dbgen.GetProfileAlertsParams) profileData {
	d := profileData{total: int64(len(alerts))}
	var eligible []SourceAlert
	for _, a := range alerts {
		switch {
		case a.Firing:
			d.firing++
		case p.ShowResolved:
			d.resolved++
		default:
			continue
		}
		eligible = append(eligible, a)
	}
	d.labels = sampleAggregates(eligible, false, nil, nil)
	identifier := d.identifier(p.InstanceLabels, func(key string) bool {
		return slices.Contains(p.AllowedKeys, key) || !slices.ContainsFunc(p.ExcludedKeys, func(mask string) bool {
			return profileMask(mask, key)
		})
	})
	slices.SortStableFunc(eligible, func(a, b SourceAlert) int {
		if a.Firing != b.Firing {
			if a.Firing {
				return -1
			}
			return 1
		}
		order, key := p.ActiveOrder, p.OrderLabel
		if !a.Firing {
			order, key = p.ResolvedOrder, p.ResolvedOrderLabel
		}
		n := compareProfileAlerts(a, b, order, key, identifier)
		return cmp.Or(n, cmp.Compare(a.AlertID, b.AlertID))
	})
	d.annotations = sampleAggregates(eligible, true, p.AnnotationKeys, p.UniqueAnnotationKeys)
	d.rows = eligible[:min(len(eligible), int(p.Lim))]
	return d
}

// Match the SQL ordering for samples already in memory. In the absence
// of membership IDs the stable sort keeps equal values in source order.
func compareProfileAlerts(a, b SourceAlert, order, key string, identifier *string) int {
	switch order {
	case "oldest":
		return a.StartsAt.Compare(b.StartsAt)
	case "newest":
		return b.StartsAt.Compare(a.StartsAt)
	case "latest":
		switch {
		case a.EndsAt != nil && b.EndsAt != nil:
			return b.EndsAt.Compare(*a.EndsAt)
		case a.EndsAt != nil:
			return -1
		case b.EndsAt != nil:
			return 1
		}
		return 0
	case "identifier":
		if identifier == nil {
			return 0
		}
		key = *identifier
	}
	x, xOK := a.Labels[key]
	y, yOK := b.Labels[key]
	if xOK == yOK {
		return naturalCompare(x, y)
	}
	if xOK {
		return -1
	}
	return 1
}

func sampleAggregates(alerts []SourceAlert, annotation bool, keys, unique []string) map[string]profileAggregate {
	out := make(map[string]profileAggregate)
	seen := make(map[string]map[string]bool)
	for _, alert := range alerts {
		values := alert.Labels
		if annotation {
			values = alert.Annotations
		}
		for key, value := range values {
			a, ok := out[key]
			if !ok {
				a = profileAggregate{Key: key, Annotation: annotation}
				if annotation && (keys == nil || slices.Contains(keys, key)) {
					a.First = value
				}
				seen[key] = make(map[string]bool)
			}
			if annotation && a.First == "" && a.FirstText == "" && (keys == nil || slices.Contains(keys, key)) {
				a.FirstText = value
			}
			a.Present++
			seen[key][value] = true
			out[key] = a
		}
	}
	for key, a := range out {
		a.Distinct = int64(len(seen[key]))
		if unique == nil || slices.Contains(unique, key) {
			a.Samples = slices.SortedFunc(maps.Keys(seen[key]), func(x, y string) int {
				return cmp.Or(naturalCompare(x, y), cmp.Compare(x, y))
			})
		}
		out[key] = a
	}
	return out
}

func profileRow(a SourceAlert) ProfileRow {
	return ProfileRow{AlertID: a.AlertID, IntegrationID: a.IntegrationID,
		Fingerprint: a.Fingerprint, Episode: a.Episode, Resolved: !a.Firing}
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/muster-io/muster/internal/groups/dbgen"
)

// NoisyAlerts is dashboard.noisy_alerts: the most titles the statistics per title list (C-40.FR-7).
const NoisyAlerts = 10

// TitleStatisticsItem is one title of the noisy alerts: its Alert Groups, the sum of their Reopen counts, the resolved
// ones never acknowledged, time to resolve of the resolved ones and the Routes they came through, by name.
type TitleStatisticsItem struct {
	Title                  string
	AlertGroupCount        int64
	ReopenCount            int64
	NeverAcknowledgedCount int64
	TimeToResolve          DurationStats
	Routes                 []Ref
}

// TitleStatistics are the noisy alerts of a period (AlertTitleStatistics).
type TitleStatistics struct {
	From, To time.Time
	Items    []TitleStatisticsItem
}

// TitleStatistics aggregates the summary rows that started in the period and match f, as Statistics selects them, per
// title (C-40.FR-7, C-09.FR-23): the titles with more than one Alert Group, most Alert Groups first, then the most
// Reopens, then by title, at most NoisyAlerts. A title counts its Alert Groups of every Route together. timeZone, when
// given, must be an IANA name; it changes no number, as titles have no days.
func (s *Service) TitleStatistics(ctx context.Context, f Filter, timeZone string) (TitleStatistics, error) {
	sel, err := s.selection(ctx, f, s.clock.Now())
	if err != nil {
		return TitleStatistics{}, err
	}
	if timeZone != "" {
		if _, err := checkZone(timeZone); err != nil {
			return TitleStatistics{}, err
		}
	}
	p := sel.params(s.orgID, "")
	rows, err := s.store.CustomPlans().TitleStatistics(ctx, dbgen.TitleStatisticsParams{OrgID: p.OrgID,
		RangeFrom: p.RangeFrom, RangeTo: p.RangeTo, RouteIds: p.RouteIds, IntegrationIds: p.IntegrationIds,
		Severities: p.Severities, Urgent: p.Urgent, Reopened: p.Reopened, TeamSet: p.TeamSet, TeamIds: p.TeamIds,
		Contains: p.Contains, FirstAcknowledgedBy: p.FirstAcknowledgedBy, IdsSet: p.IdsSet, Ids: p.Ids,
		Lim: NoisyAlerts})
	if err != nil {
		return TitleStatistics{}, fmt.Errorf("aggregate the alert groups per title: %w", err)
	}
	out := TitleStatistics{From: sel.q.from, To: sel.q.to, Items: []TitleStatisticsItem{}}
	if len(rows) == 0 {
		return out, nil
	}
	var ids []int64
	for _, r := range rows {
		ids = append(ids, r.RouteIds...)
	}
	routes, err := s.store.ListStatisticsRoutes(ctx, dbgen.ListStatisticsRoutesParams{OrgID: s.orgID, OnlyIds: ids,
		WithIds: []int64{}})
	if err != nil {
		return TitleStatistics{}, fmt.Errorf("list the routes of the statistics per title: %w", err)
	}
	for _, r := range rows {
		item := TitleStatisticsItem{Title: r.Title, AlertGroupCount: r.AlertGroupCount, ReopenCount: r.ReopenCount,
			NeverAcknowledgedCount: r.NeverAcknowledgedCount,
			TimeToResolve:          durationStats(r.ResolveCount, r.ResolveMedian, r.ResolveP95), Routes: []Ref{}}
		for _, route := range routes {
			if slices.Contains(r.RouteIds, route.ID) {
				item.Routes = append(item.Routes, Ref{PublicID: route.PublicID, Name: route.Name})
			}
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

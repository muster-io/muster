// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/groups/dbgen"
)

// PageStatisticsItem is one row of "Who was Paged" (C-40.FR-6): a User a Page named, the Pages by Mention, by a
// call and by direct message, those of every kind made outside Working hours and those that did not reach them, and the
// Alert Groups of the selection they acknowledged first.
type PageStatisticsItem struct {
	User                ActorRef
	Paged               int64
	Calls               int64
	DirectMessages      int64
	OutsideWorkingHours int64
	NotReached          int64
	AcknowledgedFirst   int64
}

// PageStatistics are the people Paged in a period (PageStatistics). OutsideWorkingHoursSince is when the
// Organization's Pages began to record whether they were made outside Working hours, nil while none does.
type PageStatistics struct {
	From, To                 time.Time
	OutsideWorkingHoursSince *time.Time
	Items                    []PageStatisticsItem
}

// PageStatistics aggregates the Pages of the Alert Groups that started in the period and match f, as Statistics
// selects them, per User they name (C-40.FR-6), whenever the Pages were made. A Page of a Team or of everyone in the
// chat names nobody; deleted Users are left out. The items go by total Pages, most first, then by name regardless
// of case, then by public_id.
func (s *Service) PageStatistics(ctx context.Context, f Filter) (PageStatistics, error) {
	sel, err := s.selection(ctx, f, s.clock.Now())
	if err != nil {
		return PageStatistics{}, err
	}
	out := PageStatistics{From: sel.q.from, To: sel.q.to, Items: []PageStatisticsItem{}}
	since, err := s.store.FirstRecordedPage(ctx, s.orgID)
	switch {
	case err == nil:
		out.OutsideWorkingHoursSince = &since
	case !errors.Is(err, pgx.ErrNoRows):
		return PageStatistics{}, fmt.Errorf("read the first page recorded outside working hours: %w", err)
	}
	p := sel.params(s.orgID, "")
	rows, err := s.store.CustomPlans().PageStatistics(ctx, dbgen.PageStatisticsParams{OrgID: p.OrgID,
		RangeFrom: p.RangeFrom, RangeTo: p.RangeTo, RouteIds: p.RouteIds, IntegrationIds: p.IntegrationIds,
		Severities: p.Severities, Urgent: p.Urgent, Reopened: p.Reopened, TeamSet: p.TeamSet, TeamIds: p.TeamIds,
		Contains: p.Contains, FirstAcknowledgedBy: p.FirstAcknowledgedBy, IdsSet: p.IdsSet, Ids: p.Ids})
	if err != nil {
		return PageStatistics{}, fmt.Errorf("aggregate the pages by people: %w", err)
	}
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.UserID)
	}
	people, err := s.refs(ctx, ids, nil)
	if err != nil {
		return PageStatistics{}, err
	}
	for _, r := range rows {
		user, ok := people.users[r.UserID]
		if !ok {
			return PageStatistics{}, errUnknownActor
		}
		if user.Deactivated {
			continue
		}
		out.Items = append(out.Items, PageStatisticsItem{User: user, Paged: r.PagedCount, Calls: r.CallsCount,
			DirectMessages:      r.DirectMessagesCount,
			OutsideWorkingHours: r.OutsideWorkingHoursCount, NotReached: r.NotReachedCount,
			AcknowledgedFirst: r.AcknowledgedFirstCount})
	}
	slices.SortFunc(out.Items, func(a, b PageStatisticsItem) int {
		return cmp.Or(cmp.Compare(b.Paged+b.Calls+b.DirectMessages, a.Paged+a.Calls+a.DirectMessages),
			cmp.Compare(strings.ToLower(a.User.Name), strings.ToLower(b.User.Name)),
			cmp.Compare(a.User.PublicID, b.User.PublicID))
	})
	return out, nil
}

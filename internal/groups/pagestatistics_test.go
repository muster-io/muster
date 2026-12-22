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
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/matchers"
)

// PageStatistics aggregates the Pages of the Alert Groups that started in the period, of the ids of the Matchers Go
// applies, per person they name as PageStatistics does without its other filters, which statsArgs records: a Page
// without the record of migration 0061 counts as inside Working hours, and a Page of a Team names nobody.
func (f *fakeDB) PageStatistics(_ context.Context, arg dbgen.PageStatisticsParams) ([]dbgen.PageStatisticsRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statsArgs = dbgen.RouteStatisticsParams{OrgID: arg.OrgID, RangeFrom: arg.RangeFrom, RangeTo: arg.RangeTo,
		RouteIds: arg.RouteIds, IntegrationIds: arg.IntegrationIds, Severities: arg.Severities, Urgent: arg.Urgent,
		Reopened: arg.Reopened, TeamSet: arg.TeamSet, TeamIds: arg.TeamIds, Contains: arg.Contains,
		FirstAcknowledgedBy: arg.FirstAcknowledgedBy, IdsSet: arg.IdsSet, Ids: arg.Ids}
	if err := f.call("PageStatistics"); err != nil {
		return nil, err
	}
	selected := map[int64]bool{}
	for id, g := range f.groups {
		selected[id] = inStatistics(g, arg.RangeFrom, arg.RangeTo, arg.IdsSet, arg.Ids)
	}
	byUser := map[int64]*dbgen.PageStatisticsRow{}
	for _, p := range f.pages.list {
		if p.OrgID != arg.OrgID || !selected[p.AlertGroupID] || droppedPage(p) {
			continue
		}
		for _, u := range p.users {
			r := byUser[u.id]
			if r == nil {
				r = &dbgen.PageStatisticsRow{UserID: u.id}
				byUser[u.id] = r
			}
			switch p.Kind {
			case PageKindCall:
				r.CallsCount++
			case PageKindMention:
				r.PagedCount++
			case PageKindDirectMessage:
				r.DirectMessagesCount++
			}
			if p.OutsideWorkingHours && !f.pages.unrecorded[p.id] {
				r.OutsideWorkingHoursCount++
			}
			if u.outcome == PageNotDelivered {
				r.NotReachedCount++
			}
		}
	}
	for id, g := range f.groups {
		if r := byUser[g.FirstAcknowledgedByUserID.Int64]; selected[id] && r != nil && g.FirstAcknowledgedByUserID.Valid {
			r.AcknowledgedFirstCount++
		}
	}
	out := []dbgen.PageStatisticsRow{}
	for _, r := range byUser {
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b dbgen.PageStatisticsRow) int { return cmp.Compare(a.UserID, b.UserID) })
	return out, nil
}

func droppedPage(p *fakePage) bool {
	return (p.Kind == PageKindCall || p.Kind == PageKindDirectMessage) && p.State == PageNotDelivered && !p.Reason.Valid
}

// FirstRecordedPage is the time of the earliest Page of the Organization with the record of migration 0061.
func (f *fakeDB) FirstRecordedPage(_ context.Context, org int64) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("FirstRecordedPage"); err != nil {
		return time.Time{}, err
	}
	var first *time.Time
	for _, p := range f.pages.list {
		if p.OrgID == org && !droppedPage(p) &&
			!f.pages.unrecorded[p.id] && (first == nil || p.Now.Before(*first)) {
			at := p.Now
			first = &at
		}
	}
	if first == nil {
		return time.Time{}, pgx.ErrNoRows
	}
	return *first, nil
}

// paged is the statistics of the people Paged as name:paged:calls:outside:not reached:acknowledged first.
func paged(t *testing.T, h *harness, f Filter) []string {
	t.Helper()
	st, err := h.svc.PageStatistics(t.Context(), f)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range st.Items {
		if it.User.Kind != "user" || it.User.Deactivated {
			t.Errorf("not a user: %+v", it.User)
		}
		out = append(out, fmt.Sprintf("%s:%d:%d:%d:%d:%d", it.User.Name, it.Paged, it.Calls, it.OutsideWorkingHours,
			it.NotReached, it.AcknowledgedFirst))
	}
	return out
}

// TestPageStatistics is C-40.FR-6 and C-40.AC-4 on the dispatcher. On #1 Alice is Paged by Mention once by an earlier
// binary, without the record, and once outside Working hours together with Bob, whose Account link no Destination
// has; she is called inside Working hours on #1 and outside on #2, one call combining both. On #2 the Team is Paged,
// aaron and a second bob inside Working hours, and Carol, deleted since. Alice acknowledges #1 first, and Dave, never
// Paged, #3. "Who was Paged" reads Alice 2 Pages and 2 calls, 2 outside, none not reached and 1 acknowledged first;
// then aaron, Bob and bob with one Page each, by name regardless of case and then by public_id; neither the Team, Carol
// nor Dave is a row. From when the Pages are recorded is the first Page with the record. With only #1 in the period,
// the combined call counts once, though it was made after the period, and a Matcher that Go applies narrows the Pages
// to its Alert Groups.
func TestPageStatistics(t *testing.T) {
	h, g1, targets, _ := pageHarness(t)
	ctx := t.Context()
	const daveID, aaronID, bob2ID = 13, 14, 15
	h.db.users[daveID] = dbgen.ListUserRefsRow{ID: daveID, PublicID: "SRAAAAAAAAAAB3", Name: "Dave", Login: "dave",
		Status: "active"}
	h.db.users[aaronID] = dbgen.ListUserRefsRow{ID: aaronID, PublicID: "SRAAAAAAAAAAB4", Name: "aaron",
		Login: "aaron", Status: "active"}
	h.db.users[bob2ID] = dbgen.ListUserRefsRow{ID: bob2ID, PublicID: "SRAAAAAAAAAAB5", Name: "bob", Login: "bob2",
		Status: "active"}
	route := []PageSource{{Kind: PageSourceRoute}}
	call := paymentsStep
	call.Step = 2
	combined := &fakeQueue{call: 501}
	page := func(g *dbgen.LockGroupsRow, p StepPage) int64 {
		t.Helper()
		if p.Step == 0 {
			p.ChainEntry = paymentsStep
		}
		p.Sources = route
		if err := h.step(t, g, ChainProgress{Changed: true, Pages: []StepPage{p}}); err != nil {
			t.Fatal(err)
		}
		return h.db.pages.list[len(h.db.pages.list)-1].id
	}
	calls := func(g *dbgen.LockGroupsRow, outside bool) {
		t.Helper()
		page(g, StepPage{ChainEntry: call, People: []int64{owner}, Importance: "important",
			OutsideWorkingHours: outside, Call: &StepCall{Gateway: PageGateway{ID: gatewayID}, Queue: combined.queue}})
	}

	targets.targets = []PageTarget{{DestinationID: 11, Type: "mattermost",
		Linked: []int64{owner, carolID, aaronID, bob2ID}}}
	early := page(g1, StepPage{People: []int64{owner}, Importance: "important", OutsideWorkingHours: true})
	h.db.pages.unrecorded = map[int64]bool{early: true}
	h.clock.Advance(time.Minute)
	recorded := h.clock.Now()
	page(g1, StepPage{People: []int64{owner, bobID}, Importance: "important", OutsideWorkingHours: true})
	h.clock.Advance(time.Minute)
	calls(g1, false)
	h.clock.Advance(time.Hour)
	g2 := h.firing(t, "y")
	h.publish(t, g2, h.clock.Now())
	calls(g2, true)
	targets.targets = append(targets.targets, PageTarget{DestinationID: 15, Type: "mattermost"})
	page(g2, StepPage{Team: 3, OutsideWorkingHours: true})
	page(g2, StepPage{People: []int64{aaronID, bob2ID, carolID}, Importance: "normal"})
	h.db.users[carolID] = dbgen.ListUserRefsRow{ID: carolID, PublicID: "SRAAAAAAAAAAB1",
		Name: "deleted-user-SRAAAAAAAAAAB1", Login: "deleted-user-SRAAAAAAAAAAB1", Status: "deleted"}
	if _, err := h.svc.Acknowledge(ctx, alice, g1.PublicID); err != nil {
		t.Fatal(err)
	}
	g3 := h.firing(t, "z")
	g3.FirstAcknowledgedAt, g3.FirstAcknowledgedByUserID = ts(h.clock.Now()), i8(daveID)
	if combined.call != 501 || len(combined.pages) != 2 {
		t.Fatalf("the combined call: %+v", combined)
	}

	want := []string{"Alice:2:2:2:0:1", "aaron:1:0:0:0:0", "Bob:1:0:1:1:0", "bob:1:0:0:0:0"}
	if got := paged(t, h, Filter{}); !slices.Equal(got, want) {
		t.Errorf("paged\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	st, err := h.svc.PageStatistics(ctx, Filter{})
	if err != nil || st.OutsideWorkingHoursSince == nil || !st.OutsideWorkingHoursSince.Equal(recorded) ||
		!st.From.Equal(st.To.Add(-ListRange)) || st.Items[1].User.PublicID != "SRAAAAAAAAAAB4" ||
		st.Items[0].User.Login != "alice" || st.Items[2].User.PublicID != "SRAAAAAAAAAAB0" {
		t.Errorf("statistics = %+v, %v", st, err)
	}

	from, to := t0.Add(-time.Hour), t0.Add(30*time.Second)
	if got := paged(t, h, Filter{From: &from, To: &to}); !slices.Equal(got,
		[]string{"Alice:2:1:1:0:1", "Bob:1:0:1:1:0"}) {
		t.Errorf("#1 alone: %v", got)
	}
	f := Filter{Matchers: []matchers.Matcher{mustMatcher(t, `cluster=~"y"`)}}
	if got := paged(t, h, f); !slices.Equal(got, []string{"aaron:1:0:0:0:0", "Alice:0:1:1:0:0", "bob:1:0:0:0:0"}) ||
		!h.db.statsArgs.IdsSet || !slices.Equal(h.db.statsArgs.Ids, []int64{g2.ID}) {
		t.Errorf("the matcher: %v, %+v", got, h.db.statsArgs)
	}
}

// TestPageStatisticsEmpty: without Pages there is no item and no moment of the record; a Page with the record outside
// the period still gives that moment.
func TestPageStatisticsEmpty(t *testing.T) {
	h, g, targets, _ := pageHarness(t)
	st, err := h.svc.PageStatistics(t.Context(), Filter{})
	if err != nil || st.Items == nil || len(st.Items) != 0 || st.OutsideWorkingHoursSince != nil {
		t.Errorf("no pages = %+v, %v", st, err)
	}
	targets.targets = []PageTarget{{DestinationID: 11, Type: "mattermost", Linked: []int64{owner}}}
	if err := h.step(t, g, ChainProgress{Changed: true, Pages: []StepPage{{ChainEntry: paymentsStep,
		Sources: []PageSource{{Kind: PageSourceRoute}}, People: []int64{owner}, Importance: "normal"}}}); err != nil {
		t.Fatal(err)
	}
	from := t0.Add(24 * time.Hour)
	to := from.Add(time.Hour)
	st, err = h.svc.PageStatistics(t.Context(), Filter{From: &from, To: &to})
	if err != nil || len(st.Items) != 0 || st.OutsideWorkingHoursSince == nil || !st.OutsideWorkingHoursSince.Equal(t0) {
		t.Errorf("a period without pages = %+v, %v", st, err)
	}
}

// TestPageStatisticsErrors: the refusals of the filters, the failures of the queries and a person that cannot be read.
func TestPageStatisticsErrors(t *testing.T) {
	h, g, targets, _ := pageHarness(t)
	ctx := t.Context()
	targets.targets = []PageTarget{{DestinationID: 11, Type: "mattermost", Linked: []int64{owner}}}
	if err := h.step(t, g, ChainProgress{Changed: true, Pages: []StepPage{{ChainEntry: paymentsStep,
		Sources: []PageSource{{Kind: PageSourceRoute}}, People: []int64{owner}, Importance: "normal"}}}); err != nil {
		t.Fatal(err)
	}
	from, to := t0, t0.Add(-time.Hour)
	for _, c := range []struct {
		f       Filter
		pointer string
	}{
		{Filter{Routes: []string{"RTZZZZZZZZZZZZ"}}, "/query/route"},
		{Filter{From: &from, To: &to}, "/query/from"},
	} {
		_, err := h.svc.PageStatistics(ctx, c.f)
		if fe, ok := errors.AsType[*FieldError](err); !ok || fe.Pointer != c.pointer {
			t.Errorf("%+v = %v", c.f, err)
		}
	}
	for _, query := range []string{"FirstRecordedPage", "PageStatistics", "ListUserRefs", "ListStatisticsGroupLabels"} {
		h.db.fail[query] = errBoom
		f := Filter{Matchers: []matchers.Matcher{mustMatcher(t, `cluster=~".+"`)}}
		if _, err := h.svc.PageStatistics(ctx, f); !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", query, err)
		}
		delete(h.db.fail, query)
	}
	delete(h.db.users, owner)
	if _, err := h.svc.PageStatistics(ctx, Filter{}); !errors.Is(err, errUnknownActor) {
		t.Errorf("a person that cannot be read: %v", err)
	}
}

// One person has no link, the other's Destination withheld the reply. Neither was reached.
func TestPageStatisticsMixedMention(t *testing.T) {
	h, g, targets, _ := pageHarness(t)
	targets.targets = []PageTarget{{DestinationID: 11, Type: "mattermost", Linked: []int64{owner}, Withheld: true}}
	p := StepPage{ChainEntry: paymentsStep, Sources: []PageSource{{Kind: PageSourceRoute}},
		People: []int64{owner, bobID}, Importance: "important", OutsideWorkingHours: true}
	if err := h.step(t, g, ChainProgress{Changed: true, Pages: []StepPage{p}}); err != nil {
		t.Fatal(err)
	}
	if page := h.db.pages.list[0]; page.State != PageNotDelivered || page.Reason.Valid ||
		len(page.users) != 2 || page.users[0].reason == page.users[1].reason {
		t.Fatalf("expected two different reasons and no shared one: %+v", page)
	}
	if got := paged(t, h, Filter{}); !slices.Equal(got, []string{"Alice:1:0:1:1:0", "Bob:1:0:1:1:0"}) {
		t.Errorf("mixed Mention: %v", got)
	}
	st, err := h.svc.PageStatistics(t.Context(), Filter{})
	if err != nil || st.OutsideWorkingHoursSince == nil || !st.OutsideWorkingHoursSince.Equal(t0) {
		t.Fatalf("first recorded Mention: %+v, %v", st, err)
	}
}

// Count a pending direct message and an immediate no_account_link, but omit dropped Pages entirely.
func TestPageStatisticsDirectMessages(t *testing.T) {
	h, g, targets, _ := pageHarness(t)
	page := StepPage{ChainEntry: paymentsStep, People: []int64{owner}, RuleRun: 70, Importance: "important",
		OutsideWorkingHours: true, Direct: &StepDirect{Connection: PageConnection{ID: 33, Type: "telegram"},
			Queue: func(context.Context, DBTX, int64) (func(context.Context), error) { return nil, nil }}}
	makePage := func(p StepPage) {
		t.Helper()
		if err := h.step(t, g, ChainProgress{Changed: true, Pages: []StepPage{p}}); err != nil {
			t.Fatal(err)
		}
	}
	makePage(page)
	direct := h.db.pages.list[0]
	st, err := h.svc.PageStatistics(t.Context(), Filter{})
	if err != nil || len(st.Items) != 1 || st.Items[0].DirectMessages != 1 || st.Items[0].OutsideWorkingHours != 1 ||
		st.Items[0].NotReached != 0 || st.OutsideWorkingHoursSince == nil || !st.OutsideWorkingHoursSince.Equal(t0) {
		t.Errorf("pending: %+v, %v", st, err)
	}
	h.clock.Advance(time.Minute)
	// A stop ends only the Page, leaving its person pending.
	direct.State, direct.EndedAt = PageNotDelivered, ts(h.clock.Now())
	st, err = h.svc.PageStatistics(t.Context(), Filter{})
	if err != nil || len(st.Items) != 0 || st.OutsideWorkingHoursSince != nil {
		t.Errorf("dropped: %+v, %v", st, err)
	}
	page.Direct = &StepDirect{Connection: PageConnection{ID: 34, Type: "bridge"}}
	first := h.clock.Now()
	makePage(page)
	h.clock.Advance(time.Minute)
	targets.targets = []PageTarget{{DestinationID: 11, Type: "mattermost", Linked: []int64{owner}}}
	makePage(StepPage{ChainEntry: paymentsStep, People: []int64{owner}, Importance: "normal"})
	q := &fakeQueue{call: 501}
	makePage(StepPage{ChainEntry: paymentsStep, People: []int64{owner}, Importance: "important", OutsideWorkingHours: true,
		Call: &StepCall{Gateway: PageGateway{ID: gatewayID}, Queue: q.queue}})
	if got := paged(t, h, Filter{}); !slices.Equal(got, []string{"Alice:1:1:2:1:0"}) {
		t.Errorf("mixed Page kinds: %v", got)
	}
	page.People = []int64{bobID}
	for range 4 {
		makePage(page)
	}
	st, err = h.svc.PageStatistics(t.Context(), Filter{})
	if err != nil || len(st.Items) != 2 || st.Items[0].User.Name != "Bob" || st.Items[0].DirectMessages != 4 ||
		st.Items[1].DirectMessages != 1 || st.OutsideWorkingHoursSince == nil || !st.OutsideWorkingHoursSince.Equal(first) {
		t.Errorf("ordered by the sum of all three kinds: %+v, %v", st, err)
	}
}

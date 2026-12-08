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

	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/matchers"
)

// TitleStatistics aggregates the Alert Groups that started in the period, of the ids of the Matchers Go applies, per
// title as TitleStatistics does without its other filters, which statsArgs records: the titles with more than one,
// by count, then Reopens, then title, at most Lim.
func (f *fakeDB) TitleStatistics(_ context.Context, arg dbgen.TitleStatisticsParams) ([]dbgen.TitleStatisticsRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[fmt.Sprintf("TitleStatistics lim=%d", arg.Lim)]++
	f.statsArgs = dbgen.RouteStatisticsParams{OrgID: arg.OrgID, RangeFrom: arg.RangeFrom, RangeTo: arg.RangeTo,
		RouteIds: arg.RouteIds, IntegrationIds: arg.IntegrationIds, Severities: arg.Severities, Urgent: arg.Urgent,
		Reopened: arg.Reopened, TeamSet: arg.TeamSet, TeamIds: arg.TeamIds, Contains: arg.Contains,
		FirstAcknowledgedBy: arg.FirstAcknowledgedBy, IdsSet: arg.IdsSet, Ids: arg.Ids}
	if err := f.call("TitleStatistics"); err != nil {
		return nil, err
	}
	byTitle := map[string]*dbgen.TitleStatisticsRow{}
	resolves := map[string][]float64{}
	for _, g := range f.groups {
		if !inStatistics(g, arg.RangeFrom, arg.RangeTo, arg.IdsSet, arg.Ids) {
			continue
		}
		r := byTitle[g.Title]
		if r == nil {
			r = &dbgen.TitleStatisticsRow{Title: g.Title, RouteIds: []int64{}}
			byTitle[g.Title] = r
		}
		r.AlertGroupCount++
		r.ReopenCount += g.ReopenCount
		if g.ResolvedAt.Valid {
			resolves[g.Title] = append(resolves[g.Title], g.ResolvedAt.Time.Sub(g.CreatedAt).Seconds())
			if !g.FirstAcknowledgedAt.Valid {
				r.NeverAcknowledgedCount++
			}
		}
		if !slices.Contains(r.RouteIds, g.RouteID) {
			r.RouteIds = append(r.RouteIds, g.RouteID)
		}
	}
	var out []dbgen.TitleStatisticsRow
	for title, r := range byTitle {
		if r.AlertGroupCount > 1 {
			r.ResolveCount, r.ResolveMedian, r.ResolveP95 = stats(resolves[title])
			out = append(out, *r)
		}
	}
	slices.SortFunc(out, func(a, b dbgen.TitleStatisticsRow) int {
		return cmp.Or(cmp.Compare(b.AlertGroupCount, a.AlertGroupCount), cmp.Compare(b.ReopenCount, a.ReopenCount),
			cmp.Compare(a.Title, b.Title))
	})
	return out[:min(len(out), int(arg.Lim))], nil
}

// titles is the statistics per title as title:count:reopens:never acknowledged:routes.
func titles(t *testing.T, h *harness, f Filter) []string {
	t.Helper()
	st, err := h.svc.TitleStatistics(t.Context(), f, "")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range st.Items {
		var routes []string
		for _, r := range it.Routes {
			routes = append(routes, r.Name)
		}
		out = append(out, fmt.Sprintf("%s:%d:%d:%d:%s", it.Title, it.AlertGroupCount, it.ReopenCount,
			it.NeverAcknowledgedCount, strings.Join(routes, ",")))
	}
	return out
}

// TestTitleStatistics is C-40.FR-7 and C-40.AC-5 on the dispatcher: three KubePodCrashLooping — one reopened twice,
// two resolved without an acknowledgement —, two NodeDown with one Reopen, on two Routes, two DiskFull and one
// CertExpiring give KubePodCrashLooping 3, 2, 2, then NodeDown on both Routes by name, then DiskFull, and no
// CertExpiring; time to resolve counts the resolved ones.
func TestTitleStatistics(t *testing.T) {
	h := newHarness(t)
	h.people()
	ctx := t.Context()
	fire := func(route int64, title, cluster string) int64 {
		t.Helper()
		a := h.alert(route, "warning", map[string]string{"alertname": title, "cluster": cluster})
		h.changes(t, ingest.ChangeFired, a)
		return a
	}
	k1, k2, k3 := fire(2, "KubePodCrashLooping", "a"), fire(2, "KubePodCrashLooping", "b"),
		fire(2, "KubePodCrashLooping", "c")
	n1 := fire(2, "NodeDown", "a")
	fire(3, "NodeDown", "b")
	fire(2, "DiskFull", "a")
	fire(2, "DiskFull", "b")
	fire(2, "CertExpiring", "a")
	h.clock.Advance(10 * time.Minute)
	h.resolve(t, k2, k3)
	for _, a := range []int64{k1, k1, n1} {
		h.resolve(t, a)
		h.clock.Advance(time.Minute)
		h.refire(t, a)
	}
	if g := h.groupOf(t, k1); g.ReopenCount != 2 || g.Status == string(StatusResolved) {
		t.Fatalf("k1 = %s, reopened %d", g.Status, g.ReopenCount)
	}
	want := []string{"KubePodCrashLooping:3:2:2:db", "NodeDown:2:1:0:db,net", "DiskFull:2:0:0:db"}
	if got := titles(t, h, Filter{}); !slices.Equal(got, want) {
		t.Errorf("titles\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	st, err := h.svc.TitleStatistics(ctx, Filter{}, "Europe/Berlin")
	if err != nil || len(st.Items) != 3 || *st.Items[0].TimeToResolve.Median != 600 ||
		st.Items[0].TimeToResolve.Count != 2 || st.Items[1].TimeToResolve.Median != nil ||
		st.Items[1].Routes[1].PublicID != "RTNETAAAAAAAAA" || !st.From.Equal(st.To.Add(-ListRange)) ||
		h.db.calls["TitleStatistics lim=10"] != 2 {
		t.Errorf("statistics = %+v, %v, calls %v", st, err, h.db.calls)
	}
	// A period without Alert Groups lists nothing and reads no Route.
	from := t0.Add(-30 * 24 * time.Hour)
	to := from.Add(time.Hour)
	routes := h.db.calls["ListStatisticsRoutes"]
	if st, err := h.svc.TitleStatistics(ctx, Filter{From: &from, To: &to}, ""); err != nil || st.Items == nil ||
		len(st.Items) != 0 || h.db.calls["ListStatisticsRoutes"] != routes {
		t.Errorf("an empty period = %+v, %v", st, err)
	}
}

// TestTitleStatisticsOrder is the order of C-40.FR-7 with the limit dashboard.noisy_alerts: of twelve titles with two
// Alert Groups each and one with three, the one with three comes first, the ties go by their Reopens, most first, then
// by title, and the list stops at ten; a Matcher that Go applies narrows the titles to its Alert Groups.
func TestTitleStatisticsOrder(t *testing.T) {
	h := newHarness(t)
	fire := func(title, cluster string) int64 {
		t.Helper()
		a := h.alert(2, "warning", map[string]string{"alertname": title, "cluster": cluster})
		h.changes(t, ingest.ChangeFired, a)
		return a
	}
	for i := range 12 {
		title := fmt.Sprintf("T%02d", 12-i)
		fire(title, "a")
		a := fire(title, "b")
		if i == 7 {
			h.resolve(t, a)
			h.clock.Advance(time.Minute)
			h.refire(t, a)
		}
	}
	for _, c := range []string{"a", "b", "c"} {
		fire("Z", c)
	}
	fire("Alone", "a")
	got := titles(t, h, Filter{})
	want := []string{"Z:3:0:0:db", "T05:2:1:0:db", "T01:2:0:0:db", "T02:2:0:0:db", "T03:2:0:0:db", "T04:2:0:0:db",
		"T06:2:0:0:db", "T07:2:0:0:db", "T08:2:0:0:db", "T09:2:0:0:db"}
	if !slices.Equal(got, want) || len(got) != NoisyAlerts {
		t.Errorf("titles %v", got)
	}
	got = titles(t, h, Filter{Matchers: []matchers.Matcher{mustMatcher(t, `alertname=~"T1.|Alone"`)}})
	if !slices.Equal(got, []string{"T10:2:0:0:db", "T11:2:0:0:db", "T12:2:0:0:db"}) || !h.db.statsArgs.IdsSet {
		t.Errorf("titles of the matcher %v", got)
	}
}

// TestTitleStatisticsErrors: a time zone that is not an IANA name, the refusals of the filters, and the failures of
// the queries.
func TestTitleStatisticsErrors(t *testing.T) {
	h := newHarness(t)
	h.people()
	h.withTeams()
	ctx := t.Context()
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "a"})
	b := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "b"})
	h.changes(t, ingest.ChangeFired, a, b)
	for _, c := range []struct {
		f       Filter
		zone    string
		pointer string
	}{
		{Filter{}, "Mars/Olympus", "/query/time_zone"},
		{Filter{}, "Local", "/query/time_zone"},
		{Filter{Routes: []string{"RTZZZZZZZZZZZZ"}}, "", "/query/route"},
		{Filter{Team: "TMZZZZZZZZZZZZ"}, "UTC", "/query/team"},
	} {
		_, err := h.svc.TitleStatistics(ctx, c.f, c.zone)
		if fe, ok := errors.AsType[*FieldError](err); !ok || fe.Pointer != c.pointer {
			t.Errorf("%+v %q = %v", c.f, c.zone, err)
		}
	}
	for _, query := range []string{"TitleStatistics", "ListStatisticsRoutes", "ListStatisticsGroupLabels"} {
		h.db.fail[query] = errBoom
		f := Filter{Matchers: []matchers.Matcher{mustMatcher(t, `cluster=~".+"`)}}
		if _, err := h.svc.TitleStatistics(ctx, f, ""); !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", query, err)
		}
		delete(h.db.fail, query)
	}
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/fakes/fakealertmanager"
	"github.com/muster-io/muster/pkg/apiclient"
)

// webhookBody holds the fields of a webhook that the scenarios shape.
type webhookBody struct {
	GroupKey    string            `json:"groupKey"`
	Reason      string            `json:"notification_reason"`
	GroupLabels map[string]string `json:"groupLabels"`
	Alerts      []struct {
		Status string            `json:"status"`
		Labels map[string]string `json:"labels"`
	} `json:"alerts"`
}

func decode(t *testing.T, body []byte) webhookBody {
	t.Helper()
	var w webhookBody
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatalf("decode the webhook: %v", err)
	}
	return w
}

func TestParseScenarioDefaults(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		code    int
		want    options
		message string
	}{
		{name: "l1 keeps its defaults", args: nil, code: -1, want: options{scenario: scenarioL1, rate: 50,
			duration: time.Minute, settle: 5 * time.Minute, groups: 1000, alerts: 10_000,
			destination: destinationMattermost}},
		{name: "dataset", args: []string{"-scenario", "dataset", "-state", "s.json"}, code: -1,
			want: options{scenario: scenarioDataset, rate: datasetRate, duration: time.Minute, settle: datasetSettle,
				groups: 50_000, alerts: 150_000, destination: destinationNone}},
		{name: "dataset with its own size", args: []string{"-scenario", "dataset", "-state", "s.json", "-groups",
			"200", "-groups-per-webhook", "20", "-rate", "3", "-settle", "1m"}, code: -1,
			want: options{scenario: scenarioDataset, rate: 3, duration: time.Minute, settle: time.Minute, groups: 200,
				alerts: 600, destination: destinationNone}},
		{name: "dataset without a state", args: []string{"-scenario", "dataset"}, code: 2,
			message: "-scenario dataset needs -state"},
		{name: "dataset not split evenly", args: []string{"-scenario", "dataset", "-state", "s.json", "-groups", "105"},
			code: 2, message: "-groups (105) a multiple of -groups-per-webhook (10)"},
		{name: "dataset with uneven Alerts", args: []string{"-scenario", "dataset", "-state", "s.json", "-groups",
			"100", "-alerts", "250"}, code: 2, message: "-alerts (250) of -groups"},
		{name: "light", args: []string{"-scenario", "light", "-state", "s.json", "-failures", "f.jsonl"}, code: -1,
			want: options{scenario: scenarioLight, rate: 50, duration: lightDuration, settle: 5 * time.Minute,
				groups: 1000, alerts: 10_000, destination: destinationNone}},
		{name: "light for 2 minutes", args: []string{"-scenario", "light", "-state", "s.json", "-failures", "f.jsonl",
			"-duration", "2m"}, code: -1, want: options{scenario: scenarioLight, rate: 50, duration: 2 * time.Minute,
			settle: 5 * time.Minute, groups: 1000, alerts: 10_000, destination: destinationNone}},
		{name: "light without failures", args: []string{"-scenario", "light", "-state", "s.json"}, code: 2,
			message: "-scenario light needs -state"},
		{name: "unknown scenario", args: []string{"-scenario", "l3"}, code: 2,
			message: "-scenario is l1, l2, dataset or light"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			o, code := parse(tt.args, &stderr)
			if code != tt.code {
				t.Fatalf("code %d, want %d; stderr %q", code, tt.code, stderr.String())
			}
			if tt.code >= 0 {
				if !strings.Contains(stderr.String(), tt.message) {
					t.Errorf("stderr %q lacks %q", stderr.String(), tt.message)
				}
				return
			}
			got := options{scenario: o.scenario, rate: o.rate, duration: o.duration, settle: o.settle,
				groups: o.groups, alerts: o.alerts, destination: o.destination}
			if got != tt.want {
				t.Errorf("options %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestDatasetPlanNext(t *testing.T) {
	fake := fakealertmanager.New()
	for _, r := range []fakealertmanager.Receiver{{Name: "r1", URL: "http://ingest", Token: "t1"},
		{Name: "r2", URL: "http://ingest", Token: "t2"}} {
		if err := fake.Register(r); err != nil {
			t.Fatal(err)
		}
	}
	d := datasetPlan{groups: 40, perWebhook: 10, perGroup: 3, run: "run-1", receivers: []string{"r1", "r2"}}
	if d.webhooks() != 4 {
		t.Fatalf("%d webhooks, want 4", d.webhooks())
	}
	clusters := map[string]int{}
	for j := range d.webhooks() {
		body, endpoint, err := d.next(fake, j)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"t1", "t2"}[j%2]; endpoint.Token != want {
			t.Errorf("webhook %d goes with the token %q, want %q", j, endpoint.Token, want)
		}
		w := decode(t, body)
		if !strings.HasPrefix(w.GroupKey, datasetRoute+":{") || w.Reason != "first notification" {
			t.Errorf("webhook %d: groupKey %q, reason %q", j, w.GroupKey, w.Reason)
		}
		if w.GroupLabels["alertname"] != datasetAlertname || w.GroupLabels["shard"] == "" {
			t.Errorf("webhook %d: group labels %v", j, w.GroupLabels)
		}
		if len(w.Alerts) != 30 {
			t.Fatalf("webhook %d lists %d Alerts, want 30", j, len(w.Alerts))
		}
		inWebhook := map[string]bool{}
		for _, a := range w.Alerts {
			if a.Status != "firing" || a.Labels["load_run"] != "run-1" || a.Labels["alertname"] != datasetAlertname {
				t.Errorf("webhook %d: Alert %v %s", j, a.Labels, a.Status)
			}
			clusters[a.Labels["cluster"]]++
			inWebhook[a.Labels["cluster"]] = true
		}
		if len(inWebhook) != 10 {
			t.Errorf("webhook %d brings %d Alert Groups, want 10", j, len(inWebhook))
		}
	}
	if len(clusters) != 40 {
		t.Errorf("%d Alert Groups in all, want 40", len(clusters))
	}
	for cluster, n := range clusters {
		if n != 3 {
			t.Errorf("the Alert Group %s has %d Alerts, want 3", cluster, n)
		}
	}
}

func TestShares(t *testing.T) {
	for _, tt := range []struct{ groups, acknowledged, resolved int }{
		{50_000, 20_000, 15_000},
		{52, 20, 15},
		{1, 0, 0},
	} {
		if a, r := shares(tt.groups); a != tt.acknowledged || r != tt.resolved {
			t.Errorf("shares(%d) = %d, %d; want %d, %d", tt.groups, a, r, tt.acknowledged, tt.resolved)
		}
	}
}

func TestReached(t *testing.T) {
	ack, resolve := apiclient.BulkCommandRequestCommandAcknowledge, apiclient.BulkCommandRequestCommandResolve
	tests := []struct {
		name    string
		command apiclient.BulkCommandRequestCommand
		tally   map[string]int
		want    int
	}{
		{name: "all done", command: ack, tally: map[string]int{"done": 100}, want: 100},
		{name: "acknowledged by an earlier attempt", command: ack,
			tally: map[string]int{"done": 60, "unchanged": 40}, want: 100},
		{name: "refused as acknowledged", command: ack,
			tally: map[string]int{"done": 60, "refused already_acknowledged": 40}, want: 100},
		{name: "resolved by an earlier attempt", command: resolve,
			tally: map[string]int{"done": 30, "refused already_resolved": 70}, want: 100},
		{name: "a resolve refusal does not count for Acknowledge", command: ack,
			tally: map[string]int{"done": 30, "refused already_resolved": 70}, want: 30},
		{name: "other refusals and failures do not count", command: resolve, want: 90,
			tally: map[string]int{"done": 90, "refused owner_must_be_user": 5, "failed not_found": 3, "skipped": 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := reached(tt.command, tt.tally); got != tt.want {
				t.Errorf("reached = %d, want %d", got, tt.want)
			}
		})
	}
}

// TestBulkFiringCountsAnEarlierAttempt runs a bulk Resolve whose first call committed but answered 503, so that the
// retry finds every Alert Group resolved already.
func TestBulkFiringCountsAnEarlierAttempt(t *testing.T) {
	retryDelay = time.Millisecond
	t.Cleanup(func() { retryDelay = time.Second })
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/alert-groups":
			_, _ = io.WriteString(w, `{"items":[{"id":"AG0000000000A1"},{"id":"AG0000000000A2"}],"next_cursor":null}`)
		case "/api/v1/alert-groups/bulk-commands":
			calls++
			if calls == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, `{}`)
				return
			}
			_, _ = io.WriteString(w, `{"results":[
				{"alert_group_id":"AG0000000000A1","outcome":"refused","code":"already_resolved"},
				{"alert_group_id":"AG0000000000A2","outcome":"refused","code":"already_resolved"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := apiclient.NewClientWithResponses(srv.URL+"/api/v1", apiclient.WithHTTPClient(httpClient))
	if err != nil {
		t.Fatal(err)
	}
	s := setup{api: c, auth: bearer("pat"), route: "RT1"}
	tally, err := s.bulkFiring(t.Context(), apiclient.BulkCommandRequestCommandResolve, 2)
	if err != nil || tally != "refused already_resolved 2" || calls != 2 {
		t.Errorf("bulkFiring = %q, %v after %d calls; want the refusals counted after 2 calls", tally, err, calls)
	}
}

func TestClassify(t *testing.T) {
	at := time.Date(2026, 11, 29, 18, 4, 5, 0, time.FixedZone("UTC+3", 3*3600))
	refused := errors.New("dial tcp 127.0.0.1:8080: connect: connection refused")
	tests := []struct {
		name   string
		status int
		err    error
		failed bool
		want   failure
	}{
		{name: "ok", status: http.StatusOK},
		{name: "accepted", status: http.StatusAccepted},
		{name: "no content", status: http.StatusNoContent},
		{name: "refused", err: refused, failed: true,
			want: failure{Time: "2026-11-29T15:04:05.000Z", Request: "list", Error: refused.Error()}},
		{name: "unparsable answer", status: http.StatusOK, err: errors.New("invalid character"), failed: true,
			want: failure{Time: "2026-11-29T15:04:05.000Z", Request: "list", Status: 200, Error: "invalid character"}},
		{name: "server error", status: http.StatusServiceUnavailable, failed: true,
			want: failure{Time: "2026-11-29T15:04:05.000Z", Request: "list", Status: 503,
				Error: "answered 503 Service Unavailable"}},
		{name: "rate limited", status: http.StatusTooManyRequests, failed: true,
			want: failure{Time: "2026-11-29T15:04:05.000Z", Request: "list", Status: 429,
				Error: "answered 429 Too Many Requests"}},
		{name: "redirect", status: http.StatusFound, failed: true,
			want: failure{Time: "2026-11-29T15:04:05.000Z", Request: "list", Status: 302, Error: "answered 302 Found"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, failed := classify(at, "list", tt.status, tt.err)
			if failed != tt.failed || got != tt.want {
				t.Errorf("classify = %+v, %v; want %+v, %v", got, failed, tt.want, tt.failed)
			}
		})
	}
}

// TestTimeFormatCompares checks that the times of failures, and the window bounds written in the same format, order
// as strings, which the window check of scripts/ci/compose-dataset.sh relies on.
func TestTimeFormatCompares(t *testing.T) {
	base := time.Date(2026, 11, 29, 15, 4, 5, 0, time.UTC)
	times := []time.Time{base, base.Add(5 * time.Millisecond), base.Add(50 * time.Millisecond),
		base.Add(time.Second), base.Add(10 * time.Second), base.Add(time.Hour)}
	var formatted []string
	for _, at := range times {
		s := at.Format(timeFormat)
		if len(s) != len("2026-11-29T15:04:05.000Z") {
			t.Errorf("%q is not of the fixed width", s)
		}
		formatted = append(formatted, s)
	}
	if !slices.IsSorted(formatted) {
		t.Errorf("the times do not sort as strings: %v", formatted)
	}
}

func TestLightWebhook(t *testing.T) {
	fake := fakealertmanager.New()
	if err := fake.Register(fakealertmanager.Receiver{Name: receiverName, URL: "http://ingest", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		tick   int
		group  string
		alerts int
		reason string
	}{
		{0, "l00", 2, "first notification"},
		{19, "l19", 2, "first notification"},
		{20, "l00", 3, "new alerts added"},
		{40, "l00", 2, "new alerts added"},
		{61, "l01", 3, "new alerts added"},
	}
	for _, tt := range tests {
		body, endpoint, err := lightWebhook(fake, "run-1", tt.tick)
		if err != nil {
			t.Fatal(err)
		}
		w := decode(t, body)
		if endpoint.Token != "t" || !strings.HasPrefix(w.GroupKey, lightRoute+":{") || w.Reason != tt.reason {
			t.Errorf("tick %d: token %q, groupKey %q, reason %q", tt.tick, endpoint.Token, w.GroupKey, w.Reason)
		}
		if w.GroupLabels["cluster"] != tt.group || w.GroupLabels["alertname"] != lightAlertname {
			t.Errorf("tick %d: group labels %v, want the cluster %s", tt.tick, w.GroupLabels, tt.group)
		}
		if len(w.Alerts) != tt.alerts {
			t.Errorf("tick %d lists %d Alerts, want %d", tt.tick, len(w.Alerts), tt.alerts)
		}
		for _, a := range w.Alerts {
			if a.Status != "firing" || a.Labels["load_run"] != "run-1" {
				t.Errorf("tick %d: Alert %v %s", tt.tick, a.Labels, a.Status)
			}
		}
	}
}

// TestLightTickWritesFailures runs ticks of the light load against a server that answers the list with 503, then
// against one that is gone, and reads the failures back.
func TestLightTickWritesFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/ingest":
			w.WriteHeader(http.StatusAccepted)
		case "/api/v1/alert-groups":
			http.Error(w, "in recovery", http.StatusServiceUnavailable)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"firing":0,"acknowledged":0,"snoozed":0,"resolved":0,"all":0}`)
		}
	}))
	fake := fakealertmanager.New()
	if err := fake.Register(fakealertmanager.Receiver{Name: receiverName, URL: srv.URL + "/api/v1/ingest",
		Token: "t"}); err != nil {
		t.Fatal(err)
	}
	c, err := apiclient.NewClientWithResponses(srv.URL+"/api/v1", apiclient.WithHTTPClient(httpClient))
	if err != nil {
		t.Fatal(err)
	}
	var failures, log bytes.Buffer
	l := &lightLoad{api: c, auth: bearer("pat"), fake: fake, run: "run-1", failures: &failures, log: &log,
		requests: map[string]int{}, failed: map[string]int{}}
	if err := l.tick(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	srv.Close()
	if err := l.tick(t.Context(), 2); err != nil {
		t.Fatal(err)
	}

	var got []failure
	for line := range strings.Lines(failures.String()) {
		var f failure
		if err := json.Unmarshal([]byte(line), &f); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		got = append(got, f)
	}
	if len(got) != 4 {
		t.Fatalf("%d failures, want 4: %s", len(got), failures.String())
	}
	if got[0].Request != requestList || got[0].Status != http.StatusServiceUnavailable {
		t.Errorf("the first failure is %+v, want the list answering 503", got[0])
	}
	for i, want := range []string{requestWebhook, requestList, requestStatistics} {
		if f := got[i+1]; f.Request != want || f.Status != 0 || f.Error == "" {
			t.Errorf("failure %d is %+v, want %s without an answer", i+1, f, want)
		}
	}
	if l.requests[requestWebhook] != 2 || l.requests[requestCounts] != 1 || l.failed[requestList] != 2 {
		t.Errorf("requests %v, failed %v", l.requests, l.failed)
	}
	if !strings.Contains(log.String(), "list failed: answered 503") {
		t.Errorf("the log lacks the failed list: %s", log.String())
	}
}

func TestLightTickSkipsAfterTheEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	fake := fakealertmanager.New()
	if err := fake.Register(fakealertmanager.Receiver{Name: receiverName, URL: "http://127.0.0.1:1/api/v1/ingest",
		Token: "t"}); err != nil {
		t.Fatal(err)
	}
	c, err := apiclient.NewClientWithResponses("http://127.0.0.1:1/api/v1", apiclient.WithHTTPClient(httpClient))
	if err != nil {
		t.Fatal(err)
	}
	var failures bytes.Buffer
	l := &lightLoad{api: c, auth: bearer("pat"), fake: fake, run: "run-1", failures: &failures, log: io.Discard,
		requests: map[string]int{}, failed: map[string]int{}}
	if err := l.tick(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if failures.Len() != 0 || len(l.requests) != 0 {
		t.Errorf("an ended run recorded %v and failures %q", l.requests, failures.String())
	}
}

func TestRetried(t *testing.T) {
	retryDelay = time.Millisecond
	t.Cleanup(func() { retryDelay = time.Second })
	answer := func(status int) response {
		return apiclient.GetAlertGroupCountsResponse{HTTPResponse: &http.Response{StatusCode: status}}
	}
	tests := []struct {
		name    string
		answers []int
		calls   int
		err     bool
	}{
		{name: "ok at once", answers: []int{200}, calls: 1},
		{name: "a client error is final", answers: []int{422}, calls: 1},
		{name: "after 503 and 429", answers: []int{503, 429, 200}, calls: 3},
		{name: "after a failed call", answers: []int{0, 200}, calls: 2},
		{name: "never more than retryAttempts", answers: slices.Repeat([]int{500}, retryAttempts+5),
			calls: retryAttempts},
		{name: "the last error", answers: slices.Repeat([]int{0}, retryAttempts), calls: retryAttempts, err: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			err := retried(t.Context(), func() (response, error) {
				status := tt.answers[calls]
				calls++
				if status == 0 {
					return nil, errors.New("connection refused")
				}
				return answer(status), nil
			})
			if calls != tt.calls || (err != nil) != tt.err {
				t.Errorf("%d calls, error %v; want %d calls, an error %v", calls, err, tt.calls, tt.err)
			}
		})
	}
}

func TestStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	want := runState{Run: "run-1", Token: "pat", Integration: "NT1", IntegrationToken: "tok", Route: "RT1"}
	if err := writeState(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := readState(path)
	if err != nil || got != want {
		t.Fatalf("readState = %+v, %v; want %+v", got, err, want)
	}
	if err := writeState(path, runState{Run: "run-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := readState(path); err == nil {
		t.Error("a state without its tokens was read")
	}
	if _, err := readState(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("a missing state was read")
	}
}

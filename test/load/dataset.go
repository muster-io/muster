// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/muster-io/muster/internal/fakes/fakealertmanager"
	"github.com/muster-io/muster/pkg/apiclient"
)

// The scenarios of the compose example's check through an upgrade (scripts/ci/compose-dataset.sh). Both use only
// operations that the previous release's API has. The dataset scenario provisions as the load test does, without a
// Destination, sends webhooks that bring -groups Alert Groups, waits until they are all open, acknowledges 40 % and
// resolves 30 % of them through the public bulk command, prints the counts by status and writes what the light
// scenario needs to -state. The light scenario sends one webhook and reads the API twice every 3 s for -duration and
// writes each failed request to -failures; it goes on through a restart of Muster and exits 0 unless it cannot run.
const (
	scenarioDataset = "dataset"
	scenarioLight   = "light"

	// The defaults of the dataset scenario: Alert Groups, Alerts in each, Alert Groups in each webhook, Integrations,
	// webhooks per second, and the longest wait for processing after the last webhook.
	datasetGroups           = 50_000
	datasetAlertsPerGroup   = 3
	datasetGroupsPerWebhook = 10
	datasetIntegrations     = 3
	datasetRate             = 10
	datasetSettle           = 30 * time.Minute
	datasetAlertname        = "LoadDataset"
	// acknowledgedPercent and resolvedPercent are the shares of the dataset that the bulk command acknowledges and
	// resolves; the rest keeps firing.
	acknowledgedPercent = 40
	resolvedPercent     = 30
	// bulkMax is alert_group.bulk_max, and bulkWorkers bounds the bulk commands in flight.
	bulkMax     = 100
	bulkWorkers = 4
	// pageMax is the largest page of a list (api.page_size).
	pageMax = 500
	// retryAttempts bounds the calls of the dataset scenario that fail or answer 429 or 5xx (retried).
	retryAttempts = 10
	// countEvery is how often the dataset scenario counts the open Alert Groups while it waits, and reportEvery how
	// often it prints them.
	countEvery  = 5 * time.Second
	reportEvery = 30 * time.Second

	// The light scenario: its default duration, its tick, the Alertmanager groups its webhooks take in turn, the
	// longest a request may take before it counts as failed, and how often it prints its progress, in ticks.
	lightDuration  = 30 * time.Minute
	lightEvery     = 3 * time.Second
	lightGroups    = 20
	lightTimeout   = 15 * time.Second
	lightReport    = 100
	lightAlertname = "LoadLight"
	lightListSize  = 50

	// datasetRoute and lightRoute are the route parts of the groupKeys: Alertmanager routes of their own, so that the
	// repeat interval learned from the light load's groups never makes the dataset's Alerts, each sent once, Stale.
	datasetRoute = `{}/{load="dataset"}`
	lightRoute   = `{}/{load="light"}`

	// timeFormat is RFC 3339 in UTC with milliseconds, of a fixed width, so that the times of failures compare as
	// strings.
	timeFormat = "2006-01-02T15:04:05.000Z07:00"
)

// The requests of the light scenario, as its failures name them.
const (
	requestWebhook    = "webhook"
	requestList       = "list"
	requestGet        = "get"
	requestCounts     = "counts"
	requestStatistics = "statistics"
)

// scenarioDefaults gives the dataset and light scenarios their own defaults for the flags the command line left out;
// neither creates a Destination.
func (o *options) scenarioDefaults(set map[string]bool) {
	switch o.scenario {
	case scenarioDataset:
		if !set["groups"] {
			o.groups = datasetGroups
		}
		if !set["alerts"] {
			o.alerts = datasetAlertsPerGroup * o.groups
		}
		if !set["rate"] {
			o.rate = datasetRate
		}
		if !set["settle"] {
			o.settle = datasetSettle
		}
		o.destination = destinationNone
	case scenarioLight:
		if !set["duration"] {
			o.duration = lightDuration
		}
		o.destination = destinationNone
	}
}

// runState is what the dataset scenario leaves the light scenario: the run's name, its Personal access token, its
// first Integration with the Integration token, and its Route.
type runState struct {
	Run              string `json:"run"`
	Token            string `json:"personal_access_token"`
	Integration      string `json:"integration_id"`
	IntegrationToken string `json:"integration_token"`
	Route            string `json:"route_id"`
}

func writeState(path string, st runState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return fmt.Errorf("write the state: %w", err)
	}
	return nil
}

func readState(path string) (runState, error) {
	var st runState
	b, err := os.ReadFile(path)
	if err != nil {
		return st, fmt.Errorf("read the state: %w", err)
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("read the state %s: %w", path, err)
	}
	if st.Run == "" || st.Token == "" || st.IntegrationToken == "" {
		return st, fmt.Errorf("the state %s lacks the run, its token or its Integration token", path)
	}
	return st, nil
}

// datasetPlan is the dataset's webhooks: webhook j is the first notification of an Alertmanager group with perWebhook
// Alert Groups, one per value of the label cluster, of perGroup Alerts each, sent to receivers[j mod len(receivers)].
type datasetPlan struct {
	groups, perWebhook, perGroup int
	run                          string
	receivers                    []string
}

func (d datasetPlan) webhooks() int { return d.groups / d.perWebhook }

// next prepares webhook j in the fake's group model and returns its body and where it goes.
func (d datasetPlan) next(fake *fakealertmanager.Fake, j int) ([]byte, fakealertmanager.Endpoint, error) {
	name := fmt.Sprintf("s%06d", j)
	if _, err := fake.PutGroup(name, fakealertmanager.GroupSpec{Receiver: d.receivers[j%len(d.receivers)],
		Route: datasetRoute, Labels: map[string]string{"alertname": datasetAlertname, "shard": name}}); err != nil {
		return nil, fakealertmanager.Endpoint{}, err
	}
	for g := range d.perWebhook {
		cluster := fmt.Sprintf("d%07d", j*d.perWebhook+g)
		for a := range d.perGroup {
			if err := fake.PutAlert(name, fmt.Sprintf("%s-a%d", cluster, a), fakealertmanager.AlertSpec{
				Labels: map[string]string{"cluster": cluster, "instance": fmt.Sprintf("i%d", a), "load_run": d.run,
					"severity": "warning"}}); err != nil {
				return nil, fakealertmanager.Endpoint{}, err
			}
		}
	}
	_, rc, snaps, err := fake.Snapshots(name, fakealertmanager.NotifyOptions{Reason: "first notification"})
	if err != nil {
		return nil, fakealertmanager.Endpoint{}, err
	}
	return snaps[0].Body, rc.Endpoint(), nil
}

// shares are how many of groups Alert Groups the dataset acknowledges and resolves.
func shares(groups int) (acknowledged, resolved int) {
	return groups * acknowledgedPercent / 100, groups * resolvedPercent / 100
}

// runDataset is the dataset scenario.
func runDataset(ctx context.Context, o options, endpoint string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "load test: dataset: %v\n", err)
		return 1
	}
	begin := time.Now()
	run := fmt.Sprintf("load-dataset-%d", begin.Unix())
	s, err := provision(ctx, o, run)
	if err != nil {
		return fail(err)
	}
	fake := fakealertmanager.New()
	d := datasetPlan{groups: o.groups, perWebhook: o.groupsPerWebhook, perGroup: o.alerts / o.groups, run: run}
	tokens := []string{s.token}
	for i := 1; i < o.integrations; i++ {
		_, token, err := s.createIntegration(ctx, fmt.Sprintf("%s-%d", run, i+1))
		if err != nil {
			return fail(err)
		}
		tokens = append(tokens, token)
	}
	for i, token := range tokens {
		name := fmt.Sprintf("%s-%d", receiverName, i+1)
		if err := fake.Register(fakealertmanager.Receiver{Name: name, URL: endpoint, Token: token}); err != nil {
			return fail(err)
		}
		d.receivers = append(d.receivers, name)
	}
	if err := writeState(o.state, runState{Run: run, Token: s.pat, Integration: s.integration,
		IntegrationToken: s.token, Route: s.route}); err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "load test: dataset: provisioned in %.1fs: the Route %s and %d Integrations\n",
		time.Since(begin).Seconds(), s.route, len(tokens))
	fmt.Fprintf(stdout, "load test: dataset: %d/s to %s: %d webhooks of %d Alert Groups with %d Alerts each, "+
		"%d Alert Groups\n", o.rate, endpoint, d.webhooks(), d.perWebhook, d.perGroup, d.groups)

	sendBegin := time.Now()
	report, err := sendWebhooks(ctx, fake, o.rate, d.webhooks(), func(j int) ([]byte, fakealertmanager.Endpoint, error) {
		return d.next(fake, j)
	}, func(int, time.Time) {})
	if err != nil {
		return fail(err)
	}
	counts, latencies, _ := strings.Cut(report.String(), "\n")
	fmt.Fprintf(stdout, "load test: dataset: sent in %.0fs: %s\nload test: dataset: webhook %s\n",
		time.Since(sendBegin).Seconds(), counts, latencies)
	var failures []string
	if report.Accepted != d.webhooks() || report.Rejected > 0 || report.Failed > 0 {
		failures = append(failures, fmt.Sprintf("%d of %d webhooks accepted", report.Accepted, d.webhooks()))
	}

	acknowledged, resolved := shares(o.groups)
	changed := false
	if err := s.awaitOpen(ctx, stdout, o.groups, sendBegin, time.Now().Add(o.settle)); err != nil {
		failures = append(failures, err.Error())
	} else {
		took := time.Since(sendBegin).Seconds()
		fmt.Fprintf(stdout, "load test: dataset: all %d Alert Groups open %.0fs after the first webhook: %.1f Alert "+
			"Groups/s\n", o.groups, took, float64(o.groups)/took)
		changed = true
		for _, step := range []struct {
			command apiclient.BulkCommandRequestCommand
			want    int
		}{{apiclient.BulkCommandRequestCommandAcknowledge, acknowledged},
			{apiclient.BulkCommandRequestCommandResolve, resolved}} {
			stepBegin := time.Now()
			tally, err := s.bulkFiring(ctx, step.command, step.want)
			fmt.Fprintf(stdout, "load test: dataset: %s of %d firing Alert Groups in %.0fs: %s\n", step.command,
				step.want, time.Since(stepBegin).Seconds(), tally)
			if err != nil {
				failures = append(failures, err.Error())
				changed = false
				break
			}
		}
	}

	if c, err := s.counts(ctx); err != nil {
		failures = append(failures, err.Error())
	} else {
		fmt.Fprintf(stdout, "load test: dataset: %d Alert Groups: firing %d, acknowledged %d, snoozed %d, resolved %d\n",
			c.All, c.Firing, c.Acknowledged, c.Snoozed, c.Resolved)
		if changed && (c.Acknowledged < acknowledged || c.Resolved < resolved) {
			failures = append(failures, fmt.Sprintf("%d Alert Groups are acknowledged and %d resolved, want %d and %d",
				c.Acknowledged, c.Resolved, acknowledged, resolved))
		}
	}
	fmt.Fprintf(stdout, "load test: dataset: built in %.0fs\n", time.Since(begin).Seconds())
	if len(failures) > 0 {
		fmt.Fprintf(stdout, "load test: dataset: FAIL: %s\n", strings.Join(failures, "; "))
		return 1
	}
	fmt.Fprintln(stdout, "load test: dataset: PASS")
	return 0
}

// retryDelay is the wait before the first retry of retried, which waits one more retryDelay before each next one.
var retryDelay = time.Second

// retried calls call again while it fails or answers 429 or 5xx, retryAttempts times at most, and returns the last
// error.
func retried(ctx context.Context, call func() (response, error)) error {
	for attempt := 1; ; attempt++ {
		resp, err := call()
		if attempt == retryAttempts || (err == nil && resp.StatusCode() != http.StatusTooManyRequests &&
			resp.StatusCode() < http.StatusInternalServerError) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt) * retryDelay):
		}
	}
}

// counts counts the Alert Groups of the run's Route by status.
func (s setup) counts(ctx context.Context) (apiclient.AlertGroupCounts, error) {
	var resp *apiclient.GetAlertGroupCountsResponse
	err := retried(ctx, func() (response, error) {
		var err error
		resp, err = s.api.GetAlertGroupCountsWithResponse(ctx, &apiclient.GetAlertGroupCountsParams{
			Route: &apiclient.AgRoute{s.route}}, s.auth)
		return resp, err
	})
	if err = check("count the Alert Groups", resp, err, resp != nil && resp.JSON200 != nil); err != nil {
		return apiclient.AlertGroupCounts{}, err
	}
	return *resp.JSON200, nil
}

// awaitOpen waits until groups Alert Groups of the run are open, printing how many every reportEvery, and fails when
// fewer are at deadline.
func (s setup) awaitOpen(ctx context.Context, w io.Writer, groups int, since, deadline time.Time) error {
	reported := time.Now()
	for {
		c, err := s.counts(ctx)
		open := c.Firing + c.Acknowledged + c.Snoozed
		if err == nil && open >= groups {
			return nil
		}
		if time.Since(reported) >= reportEvery {
			reported = time.Now()
			fmt.Fprintf(w, "load test: dataset: +%.0fs %d of %d Alert Groups open\n", time.Since(since).Seconds(), open,
				groups)
		}
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case time.Now().After(deadline) && err != nil:
			return err
		case time.Now().After(deadline):
			return fmt.Errorf("%d of %d Alert Groups are open %.0fs after the first webhook: processing fell behind "+
				"or lost Snapshots", open, groups, time.Since(since).Seconds())
		}
		select {
		case <-ctx.Done():
		case <-time.After(countEvery):
		}
	}
}

// firing lists up to want firing Alert Groups of the run's Route.
func (s setup) firing(ctx context.Context, want int) ([]string, error) {
	limit := pageMax
	params := &apiclient.ListAlertGroupsParams{Status: &apiclient.AgStatus{apiclient.AlertGroupStatusFiring},
		Route: &apiclient.AgRoute{s.route}, Limit: &limit}
	var ids []string
	for len(ids) < want {
		var page *apiclient.ListAlertGroupsResponse
		err := retried(ctx, func() (response, error) {
			var err error
			page, err = s.api.ListAlertGroupsWithResponse(ctx, params, s.auth)
			return page, err
		})
		if err = check("list the firing Alert Groups", page, err, page != nil && page.JSON200 != nil); err != nil {
			return nil, err
		}
		for _, g := range page.JSON200.Items {
			ids = append(ids, g.Id)
		}
		next, _ := page.JSON200.NextCursor.Get()
		if next == "" {
			break
		}
		params.Cursor = &next
	}
	return ids[:min(want, len(ids))], nil
}

// bulkFiring runs command on want firing Alert Groups of the run, bulkMax at a time and bulkWorkers bulk commands at
// once, and returns how many of them had each outcome.
func (s setup) bulkFiring(ctx context.Context, command apiclient.BulkCommandRequestCommand, want int) (string, error) {
	ids, err := s.firing(ctx, want)
	if err != nil {
		return "not run", err
	}
	if len(ids) < want {
		return "not run", fmt.Errorf("%s: %d Alert Groups fire, fewer than %d", command, len(ids), want)
	}
	var (
		mu    sync.Mutex
		tally = map[string]int{}
		errs  []error
		wg    sync.WaitGroup
	)
	chunks := make(chan []string)
	for range bulkWorkers {
		wg.Go(func() {
			for chunk := range chunks {
				results, err := s.bulk(ctx, command, chunk)
				mu.Lock()
				if err != nil {
					errs = append(errs, err)
				}
				for _, r := range results {
					tally[bulkOutcome(r)]++
				}
				mu.Unlock()
			}
		})
	}
	for chunk := range slices.Chunk(ids, bulkMax) {
		chunks <- chunk
	}
	close(chunks)
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return formatTally(tally), err
	}
	if n := reached(command, tally); n < want {
		return formatTally(tally), fmt.Errorf("%s: %d of %d Alert Groups done", command, n, want)
	}
	return formatTally(tally), nil
}

// reached counts the Alert Groups of a bulk command's tally that are as the command asks: done, or already so, which
// they are when an earlier attempt of a retried call committed. Then Acknowledge answers unchanged, and Resolve refuses
// them as already resolved.
func reached(command apiclient.BulkCommandRequestCommand, tally map[string]int) int {
	n := tally[string(apiclient.BulkOutcomeDone)] + tally[string(apiclient.BulkOutcomeUnchanged)]
	already := map[apiclient.BulkCommandRequestCommand]string{
		apiclient.BulkCommandRequestCommandAcknowledge: "already_acknowledged",
		apiclient.BulkCommandRequestCommandResolve:     "already_resolved",
	}
	if code, ok := already[command]; ok {
		n += tally[string(apiclient.BulkOutcomeRefused)+" "+code]
	}
	return n
}

// bulk runs one bulk command.
func (s setup) bulk(ctx context.Context, command apiclient.BulkCommandRequestCommand,
	ids []string) ([]apiclient.BulkCommandItem, error) {
	var resp *apiclient.RunBulkCommandResponse
	err := retried(ctx, func() (response, error) {
		var err error
		resp, err = s.api.RunBulkCommandWithResponse(ctx, apiclient.BulkCommandRequest{Command: command,
			AlertGroupIds: ids}, s.auth)
		return resp, err
	})
	if err = check("bulk "+string(command), resp, err, resp != nil && resp.JSON200 != nil); err != nil {
		return nil, err
	}
	return resp.JSON200.Results, nil
}

// bulkOutcome is the outcome of a bulk command's item, with its code when it has one.
func bulkOutcome(r apiclient.BulkCommandItem) string {
	if code, err := r.Code.Get(); err == nil && code != "" {
		return string(r.Outcome) + " " + code
	}
	return string(r.Outcome)
}

// formatTally writes counts by key in the order of the keys, such as "done 100, refused already_resolved 2".
func formatTally(tally map[string]int) string {
	parts := []string{}
	for _, k := range slices.Sorted(maps.Keys(tally)) {
		parts = append(parts, fmt.Sprintf("%s %d", k, tally[k]))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

// failure is a failed request of the light scenario, one line of -failures: when it ended, which request it was, the
// status of its answer, 0 when it got none, and why it failed.
type failure struct {
	Time    string `json:"time"`
	Request string `json:"request"`
	Status  int    `json:"status"`
	Error   string `json:"error"`
}

// classify is the failure of a request that ended at with status or err: an error, such as a refused connection, a
// closed one or a timeout, or an answer other than 2xx.
func classify(at time.Time, request string, status int, err error) (failure, bool) {
	f := failure{Time: at.UTC().Format(timeFormat), Request: request, Status: status}
	switch {
	case err != nil:
		f.Error = err.Error()
	case status < http.StatusOK || status >= http.StatusMultipleChoices:
		f.Error = fmt.Sprintf("answered %d %s", status, http.StatusText(status))
	default:
		return failure{}, false
	}
	return f, true
}

// lightWebhook prepares the light load's webhook of tick n: a notification of the Alertmanager group n mod
// lightGroups, of a cluster of its own, which lists three Alerts in every other round of the groups and two in the
// others, so that a group's Snapshots differ from the one before.
func lightWebhook(fake *fakealertmanager.Fake, run string, n int) ([]byte, fakealertmanager.Endpoint, error) {
	g := n % lightGroups
	name := fmt.Sprintf("light%02d", g)
	if _, err := fake.PutGroup(name, fakealertmanager.GroupSpec{Receiver: receiverName, Route: lightRoute,
		Labels: map[string]string{"alertname": lightAlertname, "cluster": fmt.Sprintf("l%02d", g)}}); err != nil {
		return nil, fakealertmanager.Endpoint{}, err
	}
	listed := 2 + (n/lightGroups)%2
	for a := range 3 {
		alert := fmt.Sprintf("a%d", a)
		if a >= listed {
			if fake.Fingerprint(name, alert) != "" {
				if err := fake.RemoveAlert(name, alert); err != nil {
					return nil, fakealertmanager.Endpoint{}, err
				}
			}
			continue
		}
		if err := fake.PutAlert(name, alert, fakealertmanager.AlertSpec{Labels: map[string]string{
			"instance": fmt.Sprintf("i%d", a), "load_run": run, "severity": "warning"}}); err != nil {
			return nil, fakealertmanager.Endpoint{}, err
		}
	}
	reason := "new alerts added"
	if n < lightGroups {
		reason = "first notification"
	}
	_, rc, snaps, err := fake.Snapshots(name, fakealertmanager.NotifyOptions{Reason: reason})
	if err != nil {
		return nil, fakealertmanager.Endpoint{}, err
	}
	return snaps[0].Body, rc.Endpoint(), nil
}

// lightLoad is the light scenario under way: the API with the run's token, the fake that sends its webhooks, where
// its failures go, the Alert Groups of the last list, which the reads by id take in turn, and what it counted.
type lightLoad struct {
	api              *apiclient.ClientWithResponses
	auth             apiclient.RequestEditorFn
	fake             *fakealertmanager.Fake
	run              string
	failures, log    io.Writer
	ids              []string
	requests, failed map[string]int
	writeErr         error
}

// tick sends the webhook of tick n, lists the newest Alert Groups, then reads one of them, the counts or the
// statistics by Route, in turn.
func (l *lightLoad) tick(ctx context.Context, n int) error {
	body, endpoint, err := lightWebhook(l.fake, l.run, n)
	if err != nil {
		return err
	}
	l.do(ctx, requestWebhook, func(ctx context.Context) (int, error) { return l.fake.Send(ctx, endpoint, body) })
	l.do(ctx, requestList, func(ctx context.Context) (int, error) {
		limit := lightListSize
		resp, err := l.api.ListAlertGroupsWithResponse(ctx, &apiclient.ListAlertGroupsParams{Limit: &limit}, l.auth)
		if err != nil {
			return 0, err
		}
		if resp.JSON200 != nil && len(resp.JSON200.Items) > 0 {
			l.ids = l.ids[:0]
			for _, g := range resp.JSON200.Items {
				l.ids = append(l.ids, g.Id)
			}
		}
		return resp.StatusCode(), nil
	})
	switch {
	case n%3 == 0 && len(l.ids) > 0:
		id := l.ids[(n/3)%len(l.ids)]
		l.do(ctx, requestGet, func(ctx context.Context) (int, error) {
			resp, err := l.api.GetAlertGroupWithResponse(ctx, id, l.auth)
			if err != nil {
				return 0, err
			}
			return resp.StatusCode(), nil
		})
	case n%3 == 2:
		l.do(ctx, requestStatistics, func(ctx context.Context) (int, error) {
			resp, err := l.api.GetAlertGroupStatisticsWithResponse(ctx, &apiclient.GetAlertGroupStatisticsParams{
				GroupBy: apiclient.GetAlertGroupStatisticsParamsGroupByRoute}, l.auth)
			if err != nil {
				return 0, err
			}
			return resp.StatusCode(), nil
		})
	default:
		l.do(ctx, requestCounts, func(ctx context.Context) (int, error) {
			resp, err := l.api.GetAlertGroupCountsWithResponse(ctx, &apiclient.GetAlertGroupCountsParams{}, l.auth)
			if err != nil {
				return 0, err
			}
			return resp.StatusCode(), nil
		})
	}
	return nil
}

// do makes one request within lightTimeout and writes it to the failures when it failed, unless ctx ended.
func (l *lightLoad) do(ctx context.Context, name string, call func(context.Context) (int, error)) {
	callCtx, cancel := context.WithTimeout(ctx, lightTimeout)
	defer cancel()
	status, err := call(callCtx)
	if ctx.Err() != nil {
		return
	}
	l.requests[name]++
	f, failed := classify(time.Now(), name, status, err)
	if !failed {
		return
	}
	l.failed[name]++
	fmt.Fprintf(l.log, "load test: light: %s %s failed: %s\n", f.Time, name, f.Error)
	line, err := json.Marshal(f)
	if err == nil {
		_, err = l.failures.Write(append(line, '\n'))
	}
	if err != nil && l.writeErr == nil {
		l.writeErr = fmt.Errorf("write the failures: %w", err)
	}
}

// runLight is the light scenario.
func runLight(ctx context.Context, o options, endpoint string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "load test: light: %v\n", err)
		return 1
	}
	st, err := readState(o.state)
	if err != nil {
		return fail(err)
	}
	c, err := apiclient.NewClientWithResponses(o.publicURL+"/api/v1", apiclient.WithHTTPClient(httpClient))
	if err != nil {
		return fail(fmt.Errorf("API client: %w", err))
	}
	out, err := os.Create(o.failures)
	if err != nil {
		return fail(err)
	}
	defer out.Close()
	fake := fakealertmanager.New()
	if err := fake.Register(fakealertmanager.Receiver{Name: receiverName, URL: endpoint,
		Token: st.IntegrationToken}); err != nil {
		return fail(err)
	}
	l := &lightLoad{api: c, auth: bearer(st.Token), fake: fake, run: st.Run, failures: out, log: stdout,
		requests: map[string]int{}, failed: map[string]int{}}
	fmt.Fprintf(stdout, "load test: light: one webhook to %s and two reads of %s every %v for %v\n", endpoint,
		o.publicURL, lightEvery, o.duration)
	begin := time.Now()
	ticker := time.NewTicker(lightEvery)
	defer ticker.Stop()
	n := 0
	for {
		if err := l.tick(ctx, n); err != nil {
			return fail(err)
		}
		n++
		if n%lightReport == 0 {
			fmt.Fprintf(stdout, "load test: light: +%.0fs %d ticks; failed: %s\n", time.Since(begin).Seconds(), n,
				formatTally(l.failed))
		}
		if !tick(ctx, ticker) || time.Since(begin) >= o.duration {
			break
		}
	}
	failed := 0
	for _, v := range l.failed {
		failed += v
	}
	fmt.Fprintf(stdout, "load test: light: %d ticks in %.0fs; requests: %s; failed %d: %s\n", n,
		time.Since(begin).Seconds(), formatTally(l.requests), failed, formatTally(l.failed))
	if l.writeErr != nil {
		return fail(l.writeErr)
	}
	return 0
}

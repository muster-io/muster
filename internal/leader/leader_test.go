// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package leader

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/organization"
)

// lockServer is the advisory lock of a database: one session holds it at a time.
type lockServer struct {
	mu     sync.Mutex
	holder *fakeSession
}

type fakeSession struct {
	server *lockServer
	// pingErr fails the pings; pingBlock makes them wait until their context ends.
	pingErr   error
	pingBlock bool
	lockErr   error
	pings     int
	closed    bool
}

func (s *fakeSession) TryLock(context.Context) (bool, error) {
	if s.lockErr != nil {
		return false, s.lockErr
	}
	s.server.mu.Lock()
	defer s.server.mu.Unlock()
	if s.server.holder == nil || s.server.holder == s {
		s.server.holder = s
		return true, nil
	}
	return false, nil
}

func (s *fakeSession) Ping(ctx context.Context) error {
	s.pings++
	if s.pingBlock {
		<-ctx.Done()
		return ctx.Err()
	}
	return s.pingErr
}

func (s *fakeSession) Close(context.Context) error {
	s.closed = true
	s.server.mu.Lock()
	defer s.server.mu.Unlock()
	if s.server.holder == s {
		s.server.holder = nil
	}
	return nil
}

// replica is a Keeper over the lock server with a manual real clock and tasks that count their runs.
type replica struct {
	*Keeper
	sessions []*fakeSession
	clock    *clock.Manual
	log      *bytes.Buffer
	runs     atomic.Int64
	stopped  atomic.Int64
	ticks    chan time.Time
	// connectErr fails the next connects; lockErr fails the lock attempts of the next sessions.
	connectErr, lockErr error
}

func newReplica(server *lockServer, id string) *replica {
	r := &replica{clock: clock.NewManual(time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)), log: &bytes.Buffer{},
		ticks: make(chan time.Time)}
	connect := func(context.Context) (Session, error) {
		if r.connectErr != nil {
			return nil, r.connectErr
		}
		s := &fakeSession{server: server, lockErr: r.lockErr}
		r.sessions = append(r.sessions, s)
		return s, nil
	}
	tasks := func() []Task {
		return []Task{{Name: "count", Every: time.Hour, Run: func(ctx context.Context) error {
			r.runs.Add(1)
			<-ctx.Done()
			r.stopped.Add(1)
			return nil
		}}}
	}
	r.Keeper = NewKeeper(connect, r.clock, logging.New(r.log, logging.LevelInfo), id, tasks)
	r.every = func(time.Duration) (<-chan time.Time, func()) { return r.ticks, func() {} }
	return r
}

func (r *replica) session() *fakeSession { return r.sessions[len(r.sessions)-1] }

// waitRuns waits until the tasks have started n times in all.
func (r *replica) waitRuns(t *testing.T, n int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for r.runs.Load() < n {
		if time.Now().After(deadline) {
			t.Fatalf("the tasks started %d times, want %d", r.runs.Load(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAcquisitionAndFencing(t *testing.T) {
	server := &lockServer{}
	a, b := newReplica(server, "a"), newReplica(server, "b")
	ctx := t.Context()

	a.step(ctx)
	if !a.Leading() {
		t.Fatal("a did not take the free lock")
	}
	a.waitRuns(t, 1)
	if !strings.Contains(a.log.String(), `"event":"leadership_acquired","replica":"a"`) {
		t.Errorf("log of a: %s", a.log.String())
	}
	b.step(ctx)
	if b.Leading() {
		t.Fatal("b took a lock that a holds")
	}

	// The pings succeed: a keeps leading, however long it leads.
	for range 5 {
		a.clock.Advance(PingInterval)
		a.step(ctx)
	}
	if !a.Leading() || a.session().pings != 5 {
		t.Fatalf("a leads %v after %d pings", a.Leading(), a.session().pings)
	}

	// The pings stop answering: at the fencing deadline a stops its tasks and closes the session.
	a.session().pingErr = nil
	a.clock.Advance(FencingTimeout - 10*time.Millisecond)
	a.session().pingBlock = true
	a.step(ctx) // the ping may take the 10 ms left until the deadline, then a fences
	if a.Leading() || a.stopped.Load() != 1 || !a.sessions[0].closed {
		t.Fatalf("a leads %v, tasks stopped %d, session closed %v", a.Leading(), a.stopped.Load(),
			a.sessions[0].closed)
	}
	if !strings.Contains(a.log.String(), `"level":"WARN","event":"leadership_lost","replica":"a","error":"no ping `+
		`succeeded for 15s: context deadline exceeded"`) {
		t.Errorf("log of a: %s", a.log.String())
	}

	// The lock is free again: b takes it, and a competes without taking it.
	b.step(ctx)
	a.step(ctx)
	if !b.Leading() || a.Leading() {
		t.Fatalf("after fencing: a leads %v, b leads %v", a.Leading(), b.Leading())
	}
	b.waitRuns(t, 1)
}

func TestFencingWithoutAPing(t *testing.T) {
	r := newReplica(&lockServer{}, "a")
	r.step(t.Context())
	r.waitRuns(t, 1)
	// The process was frozen past the deadline: it fences before it pings.
	r.clock.Advance(FencingTimeout)
	r.step(t.Context())
	if r.Leading() || r.session().pings != 0 {
		t.Fatalf("leads %v after %d pings", r.Leading(), r.session().pings)
	}
	if !strings.Contains(r.log.String(), `"error":"no ping succeeded for 15s"`) {
		t.Errorf("log: %s", r.log.String())
	}
}

func TestFencingOnAFailedPing(t *testing.T) {
	r := newReplica(&lockServer{}, "a")
	r.step(t.Context())
	r.waitRuns(t, 1)
	r.session().pingErr = errors.New("ping the Leader lock session: conn closed")
	r.clock.Advance(PingInterval)
	r.step(t.Context())
	if r.Leading() || r.stopped.Load() != 1 {
		t.Fatalf("leads %v, tasks stopped %d", r.Leading(), r.stopped.Load())
	}
	if !strings.Contains(r.log.String(), `"error":"ping the Leader lock session: conn closed"`) {
		t.Errorf("log: %s", r.log.String())
	}
	// The next leadership starts the tasks again.
	r.step(t.Context())
	if !r.Leading() || len(r.sessions) != 2 {
		t.Fatalf("leads %v with %d sessions", r.Leading(), len(r.sessions))
	}
	r.waitRuns(t, 2)
}

func TestCompetingFailures(t *testing.T) {
	r := newReplica(&lockServer{}, "a")
	r.connectErr = errors.New("connection refused")
	r.step(t.Context())
	if r.Leading() || len(r.sessions) != 0 {
		t.Fatal("led without a session")
	}
	r.connectErr, r.lockErr = nil, errors.New("conn closed")
	r.step(t.Context())
	if r.Leading() || !r.sessions[0].closed || r.Keeper.session != nil {
		t.Fatal("a session whose lock attempt failed was kept")
	}
	if r.log.Len() != 0 {
		t.Errorf("log: %s", r.log.String())
	}
}

func TestRunReleasesTheLockAtTheEnd(t *testing.T) {
	server := &lockServer{}
	r := newReplica(server, "a")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		r.Run(ctx, r.ticks)
		close(done)
	}()
	r.waitRuns(t, 1)
	r.ticks <- time.Time{} // a ping
	r.ticks <- time.Time{} // the ping has run
	cancel()
	<-done
	if r.Leading() || server.holder != nil || r.stopped.Load() != 1 || !r.sessions[0].closed {
		t.Fatalf("after the end: leads %v, holder %v, stopped %d", r.Leading(), server.holder, r.stopped.Load())
	}
	if strings.Contains(r.log.String(), "leadership_lost") {
		t.Errorf("a shutdown logged leadership_lost: %s", r.log.String())
	}
}

func TestTaskFailuresAreLoggedAndRetried(t *testing.T) {
	var log bytes.Buffer
	ticks := make(chan time.Time)
	var runs atomic.Int64
	k := NewKeeper(nil, clock.Real{}, logging.New(&log, logging.LevelInfo), "a", nil)
	k.every = func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		k.runTask(ctx, Task{Name: "flaky", Run: func(context.Context) error {
			runs.Add(1)
			return errors.New("the database is unavailable")
		}})
		close(done)
	}()
	ticks <- time.Time{}
	ticks <- time.Time{}
	cancel()
	<-done
	if runs.Load() != 3 {
		t.Errorf("runs %d, want 3", runs.Load())
	}
	if !strings.Contains(log.String(), `"level":"WARN","event":"leader_task_failed","task":"flaky",`+
		`"error":"the database is unavailable"`) {
		t.Errorf("log: %s", log.String())
	}
}

func TestLeaderGauge(t *testing.T) {
	r := newReplica(&lockServer{}, "a")
	Register(r.Keeper)
	scrape := func() string {
		rec := httptest.NewRecorder()
		metrics.Handler(nil).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
		return rec.Body.String()
	}
	if !strings.Contains(scrape(), "\nmuster_leader 0\n") {
		t.Error("muster_leader is not 0 before the lock is taken")
	}
	r.step(t.Context())
	if !strings.Contains(scrape(), "\nmuster_leader 1\n") {
		t.Error("muster_leader is not 1 on the Leader")
	}
	r.release(t.Context())
}

func TestTasksAreTheClosedList(t *testing.T) {
	var calls []string
	record := func(name string) func(context.Context) error {
		return func(context.Context) error {
			calls = append(calls, name)
			return nil
		}
	}
	tasks := Tasks(Work{
		Alive:              nil,
		MaintainPartitions: func(context.Context) error { calls = append(calls, "partitions"); return errors.New("x") },
		PruneReplicas:      record("prune"),
		Organizations:      func(context.Context) ([]int64, error) { return []int64{1}, nil },
		Business:           clock.NewManual(time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)),
		Log:                logging.New(&bytes.Buffer{}, logging.LevelInfo),
		PruneAuth: []PruneTable{{Name: "sessions", Delete: func(context.Context, int64, time.Time, int32) (int64,
			error,
		) {
			calls = append(calls, "short-lived")
			return 0, nil
		}}},
	})()
	var names []string
	for _, task := range tasks {
		names = append(names, task.Name)
	}
	want := []string{"partition_maintenance", "alive_mark", "replica_pruning", "short_lived_pruning",
		"ingest_backlog", "alert_retention", "heartbeat_check", "stale_scan", "alert_group_gauges",
		"alert_group_retention", "delivery_queue", "thread_reply_retention", "webhook_event_retention",
		"telegram_polling", "oidc_secret_expiry", "outgoing_heartbeat", "rerender_after_rotation", "bridge_polling",
		"request_log_pruning", "slack_socket_mode", "schedule_gap_scan", "maintenance_window_retention"}
	if !slices.Equal(names, want) {
		t.Fatalf("Leader tasks %v, want %v", names, want)
	}
	if tasks[0].Every != time.Hour || tasks[1].Every != AliveMarkInterval || tasks[2].Every != time.Hour ||
		tasks[3].Every != MaintenanceInterval || tasks[4].Every != BacklogInterval ||
		tasks[5].Every != MaintenanceInterval || tasks[6].Every != 10*time.Second || tasks[7].Every != 30*time.Second {
		t.Errorf("intervals %v %v %v %v", tasks[0].Every, tasks[1].Every, tasks[2].Every, tasks[3].Every)
	}
	if tasks[6].Wake != nil || tasks[7].Wake != nil {
		t.Error("tasks are woken outside development mode")
	}
	// Partition maintenance logs its own failures; the runner gets none to log twice.
	if err := tasks[0].Run(t.Context()); err != nil {
		t.Errorf("partition maintenance returned %v", err)
	}
	if err := tasks[2].Run(t.Context()); err != nil || !slices.Equal(calls, []string{"partitions", "prune"}) {
		t.Errorf("calls %v, err %v", calls, err)
	}
	if err := tasks[3].Run(t.Context()); err != nil ||
		!slices.Equal(calls, []string{"partitions", "prune", "short-lived"}) {
		t.Errorf("calls %v, err %v", calls, err)
	}
	// Without a backlog counter the task does nothing.
	if err := tasks[4].Run(t.Context()); err != nil {
		t.Errorf("backlog without a counter: %v", err)
	}
	// Without a retention the task does nothing.
	if err := tasks[5].Run(t.Context()); err != nil {
		t.Errorf("alert retention without a retention: %v", err)
	}
	// Without a counter of Alert Groups the task does nothing.
	if tasks[8].Every != AlertGroupGaugeInterval || tasks[8].Run(t.Context()) != nil {
		t.Errorf("alert group gauges without a counter")
	}
	// Without a retention of Alert Groups the task does nothing.
	if tasks[9].Every != MaintenanceInterval || tasks[9].Wake != nil || tasks[9].Run(t.Context()) != nil {
		t.Errorf("alert group retention without a retention")
	}
	// Without a re-render or a keyring notification the task does nothing and nothing wakes it.
	if rerender := tasks[16]; rerender.Every != MaintenanceInterval || rerender.Wake != nil ||
		rerender.Run(t.Context()) != nil {
		t.Errorf("re-render after a rotation without a re-render")
	}
	// Without a poller of Bridge events the task does nothing and nothing wakes it.
	if bridge := tasks[17]; bridge.Every != BridgePollingInterval || bridge.Wake != nil || bridge.Run(t.Context()) != nil {
		t.Errorf("bridge polling without a poller")
	}
	// Without a pruning of the Request log the task does nothing, and outside development mode nothing wakes it.
	if pruning := tasks[18]; pruning.Every != RequestLogPruningInterval || pruning.Wake != nil ||
		pruning.Run(t.Context()) != nil {
		t.Errorf("request log pruning without a pruning")
	}
	// Without the Slack sockets the task does nothing and nothing wakes it.
	if slack := tasks[19]; slack.Every != 10*time.Second || slack.Wake != nil || slack.Run(t.Context()) != nil {
		t.Errorf("slack socket mode without the sockets")
	}
	// Without a gap scan the task does nothing, and outside development mode nothing wakes it.
	if gaps := tasks[20]; gaps.Every != ScheduleGapScanInterval || gaps.Wake != nil ||
		gaps.Run(t.Context()) != nil {
		t.Errorf("the gap scan without a scan")
	}
	// Without a retention of Maintenance windows the task does nothing, and outside development mode nothing wakes it.
	if windows := tasks[21]; windows.Every != MaintenanceInterval || windows.Wake != nil ||
		windows.Run(t.Context()) != nil {
		t.Errorf("the maintenance window retention without a retention")
	}
}

// TestMaintenanceWindowRetentionTask is C-34.FR-3: the Leader prunes the ended Maintenance windows of every
// Organization at one business time, goes on past one that fails and returns its error, runs when the development clock
// moves, and a second run deletes nothing more.
func TestMaintenanceWindowRetentionTask(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	failed := errors.New("locked")
	moved := &Wakes{}
	ended := map[int64]int64{1: 3, 2: 1200}
	var orgs []int64
	work := Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1, 2, 3}, nil },
		Business:      clock.NewManual(now),
		MaintenanceWindowRetention: func(_ context.Context, org int64, at time.Time) (int64, error) {
			orgs = append(orgs, org)
			if !at.Equal(now) {
				return 0, fmt.Errorf("pruned at %v", at)
			}
			if org == 3 {
				return 0, failed
			}
			n := ended[org]
			ended[org] = 0
			return n, nil
		},
		ClockMoved: moved,
	}
	task := Tasks(work)()[21]
	if task.Name != "maintenance_window_retention" || task.Wake == nil {
		t.Fatalf("task %s, woken %v", task.Name, task.Wake != nil)
	}
	if err := task.Run(t.Context()); !errors.Is(err, failed) || !slices.Equal(orgs, []int64{1, 2, 3}) ||
		ended[1] != 0 || ended[2] != 0 {
		t.Errorf("organizations %v, left %v: %v", orgs, ended, err)
	}
	orgs = nil
	if err := task.Run(t.Context()); !errors.Is(err, failed) || !slices.Equal(orgs, []int64{1, 2, 3}) {
		t.Errorf("again: %v, %v", orgs, err)
	}
	moved.Wake()
	select {
	case <-task.Wake:
	default:
		t.Error("the maintenance window retention was not woken")
	}
	work.Organizations = func(context.Context) ([]int64, error) { return nil, failed }
	if err := Tasks(work)()[21].Run(t.Context()); !errors.Is(err, failed) {
		t.Errorf("listing the organizations failed with %v", err)
	}
}

// TestRerenderAfterRotationTask: a key activation wakes the re-render after a rotation, which runs in every
// Organization, goes on past one that fails and returns its error.
func TestRerenderAfterRotationTask(t *testing.T) {
	failed := errors.New("locked")
	var orgs []int64
	changed := &Wakes{}
	tasks := Tasks(Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1, 2}, nil },
		RerenderAfterRotation: func(_ context.Context, org int64) error {
			orgs = append(orgs, org)
			if org == 1 {
				return failed
			}
			return nil
		},
		KeyringChanged: changed,
	})()
	task := tasks[16]
	if task.Name != "rerender_after_rotation" || task.Every != MaintenanceInterval || task.Wake == nil {
		t.Fatalf("task %s every %v", task.Name, task.Every)
	}
	changed.Wake()
	select {
	case <-task.Wake:
	default:
		t.Fatal("a key activation did not wake the re-render")
	}
	if err := task.Run(t.Context()); !errors.Is(err, failed) || !slices.Equal(orgs, []int64{1, 2}) {
		t.Errorf("organizations %v, err %v", orgs, err)
	}
	broken := Tasks(Work{Organizations: func(context.Context) ([]int64, error) { return nil, failed },
		RerenderAfterRotation: func(context.Context, int64) error { return nil }})()
	if err := broken[16].Run(t.Context()); !errors.Is(err, failed) {
		t.Errorf("listing the organizations failed with %v", err)
	}
}

// TestAlertGroupRetentionTask: the Leader runs the Alert Group retention in every Organization at one business time,
// goes on past one that fails, logs what it deleted once, and runs when the development clock moves.
func TestAlertGroupRetentionTask(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	var log bytes.Buffer
	var purged []int64
	var at []time.Time
	failed := errors.New("locked")
	moved := &Wakes{}
	work := Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1, 2}, nil },
		Business:      clock.NewManual(now),
		Log:           logging.New(&log, logging.LevelInfo),
		AlertGroupRetention: func(_ context.Context, org int64, n time.Time) (int64, int64, error) {
			purged, at = append(purged, org), append(at, n)
			if org == 1 {
				return 3, 0, failed
			}
			return 4, 1, nil
		},
		ClockMoved: moved,
	}
	task := Tasks(work)()[9]
	if err := task.Run(t.Context()); !errors.Is(err, failed) || !slices.Equal(purged, []int64{1, 2}) ||
		!at[0].Equal(now) || !at[1].Equal(now) {
		t.Errorf("purged %v at %v: %v", purged, at, err)
	}
	if got := log.String(); strings.Count(got, `"event":"alert_groups_purged"`) != 1 ||
		!strings.Contains(got, `"details":7`) || !strings.Contains(got, `"summaries":1`) {
		t.Errorf("log %s", got)
	}
	moved.Wake()
	select {
	case <-task.Wake:
	default:
		t.Error("the alert group retention was not woken")
	}
	// Nothing deleted, nothing logged.
	log.Reset()
	work.AlertGroupRetention = func(context.Context, int64, time.Time) (int64, int64, error) { return 0, 0, nil }
	if err := Tasks(work)()[9].Run(t.Context()); err != nil || log.Len() != 0 {
		t.Errorf("an empty run = %v, log %s", err, log.String())
	}
	orgsErr := errors.New("down")
	work.Organizations = func(context.Context) ([]int64, error) { return nil, orgsErr }
	if err := Tasks(work)()[9].Run(t.Context()); !errors.Is(err, orgsErr) {
		t.Errorf("retention = %v", err)
	}
}

// TestAlertGroupGauges: the Leader counts the open Alert Groups of every Organization and goes on past one that
// fails.
func TestAlertGroupGauges(t *testing.T) {
	var counted []int64
	failed := errors.New("locked")
	work := Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1, 2}, nil },
		AlertGroupGauges: func(_ context.Context, org int64) error {
			counted = append(counted, org)
			if org == 1 {
				return failed
			}
			return nil
		},
	}
	gauges := Tasks(work)()[8]
	if err := gauges.Run(t.Context()); !errors.Is(err, failed) || !slices.Equal(counted, []int64{1, 2}) {
		t.Errorf("counted %v, %v", counted, err)
	}
	orgsErr := errors.New("down")
	work.Organizations = func(context.Context) ([]int64, error) { return nil, orgsErr }
	if err := Tasks(work)()[8].Run(t.Context()); !errors.Is(err, orgsErr) {
		t.Errorf("gauges = %v", err)
	}
}

// TestDeliveryTasks: the Leader counts the delivery queues and runs the Thread reply retention in every Organization,
// at one business time, and goes on past one that fails; without the work wired, both do nothing.
func TestDeliveryTasks(t *testing.T) {
	now := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	var counted, pruned, events []int64
	failed := errors.New("locked")
	work := Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1, 2}, nil },
		Business:      clock.NewManual(now),
		DeliveryQueue: func(_ context.Context, org int64) error {
			counted = append(counted, org)
			if org == 1 {
				return failed
			}
			return nil
		},
		ThreadReplyRetention: func(_ context.Context, org int64, at time.Time) (int64, error) {
			if !at.Equal(now) {
				t.Errorf("retention at %v", at)
			}
			pruned = append(pruned, org)
			if org == 2 {
				return 0, failed
			}
			return 3, nil
		},
		WebhookEventRetention: func(_ context.Context, org int64, at time.Time) (int64, error) {
			if !at.Equal(now) {
				t.Errorf("event retention at %v", at)
			}
			events = append(events, org)
			if org == 1 {
				return 0, failed
			}
			return 2, nil
		},
	}
	tasks := Tasks(work)()
	queue, retention, eventRetention := tasks[10], tasks[11], tasks[12]
	if err := eventRetention.Run(t.Context()); !errors.Is(err, failed) || !slices.Equal(events, []int64{1, 2}) ||
		eventRetention.Every != MaintenanceInterval {
		t.Errorf("event retention %v, %v", events, err)
	}
	if queue.Every != DeliveryQueueInterval || retention.Every != MaintenanceInterval {
		t.Errorf("intervals %v %v", queue.Every, retention.Every)
	}
	if err := queue.Run(t.Context()); !errors.Is(err, failed) || !slices.Equal(counted, []int64{1, 2}) {
		t.Errorf("counted %v, %v", counted, err)
	}
	if err := retention.Run(t.Context()); !errors.Is(err, failed) || !slices.Equal(pruned, []int64{1, 2}) {
		t.Errorf("pruned %v, %v", pruned, err)
	}
	orgsErr := errors.New("down")
	work.Organizations = func(context.Context) ([]int64, error) { return nil, orgsErr }
	tasks = Tasks(work)()
	if err := tasks[10].Run(t.Context()); !errors.Is(err, orgsErr) {
		t.Errorf("queue = %v", err)
	}
	if err := tasks[11].Run(t.Context()); !errors.Is(err, orgsErr) {
		t.Errorf("retention = %v", err)
	}
	if err := tasks[12].Run(t.Context()); !errors.Is(err, orgsErr) {
		t.Errorf("event retention = %v", err)
	}
	tasks = Tasks(Work{})()
	if tasks[10].Run(t.Context()) != nil || tasks[11].Run(t.Context()) != nil || tasks[12].Run(t.Context()) != nil {
		t.Error("unwired delivery tasks did something")
	}
	if tasks[10].Wake != nil {
		t.Error("the count of pending deliveries is woken outside development mode")
	}
	// In development mode a move of the development clock runs it at once, so that the gauges of Broken Notification
	// gateways and Destinations, and the reconciliation of the gateways, follow the clock (C-30.FR-8).
	moved := &Wakes{}
	tasks = Tasks(Work{ClockMoved: moved})()
	moved.Wake()
	select {
	case <-tasks[10].Wake:
	default:
		t.Error("a move of the development clock did not wake the count of pending deliveries")
	}
}

// TestTelegramPollingTask covers C-14.FR-1 and C-02.FR-10: the Leader polls the Telegram Connections of every
// Organization at once until its context ends, with the Organization passed to each, and returns their errors.
func TestTelegramPollingTask(t *testing.T) {
	failed := errors.New("list failed")
	var mu sync.Mutex
	var polled []int64
	work := Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1, 2}, nil },
		TelegramPolling: func(ctx context.Context, org int64) error {
			mu.Lock()
			polled = append(polled, org)
			mu.Unlock()
			if org == 2 {
				return failed
			}
			<-ctx.Done()
			return nil
		},
	}
	task := Tasks(work)()[13]
	if task.Name != "telegram_polling" || task.Every != TelegramPollingInterval {
		t.Fatalf("task %s every %v", task.Name, task.Every)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := task.Run(ctx); !errors.Is(err, failed) {
		t.Fatalf("run = %v", err)
	}
	slices.Sort(polled)
	if !slices.Equal(polled, []int64{1, 2}) {
		t.Fatalf("polled %v", polled)
	}
	orgsErr := errors.New("down")
	work.Organizations = func(context.Context) ([]int64, error) { return nil, orgsErr }
	if err := Tasks(work)()[13].Run(t.Context()); !errors.Is(err, orgsErr) {
		t.Fatalf("organizations = %v", err)
	}
	if err := Tasks(Work{})()[13].Run(t.Context()); err != nil {
		t.Fatalf("unwired = %v", err)
	}
}

// TestBridgePollingTask covers C-22.FR-11 and C-02.FR-10 (ADR-0007): the Leader polls the events of the Bridge
// Connections of every Organization at once until its context ends, with the Organization passed to each, and
// returns their errors; the task runs again after BridgePollingInterval.
func TestBridgePollingTask(t *testing.T) {
	failed := errors.New("list failed")
	var mu sync.Mutex
	var polled []int64
	work := Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1, 2}, nil },
		BridgePolling: func(ctx context.Context, org int64) error {
			mu.Lock()
			polled = append(polled, org)
			mu.Unlock()
			if org == 2 {
				return failed
			}
			<-ctx.Done()
			return nil
		},
	}
	tasks := Tasks(work)()
	task := tasks[17]
	if task.Name != "bridge_polling" || task.Every != BridgePollingInterval || task.Wake != nil {
		t.Fatalf("task %s every %v", task.Name, task.Every)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := task.Run(ctx); !errors.Is(err, failed) {
		t.Fatalf("run = %v", err)
	}
	slices.Sort(polled)
	if !slices.Equal(polled, []int64{1, 2}) {
		t.Fatalf("polled %v", polled)
	}
	orgsErr := errors.New("down")
	work.Organizations = func(context.Context) ([]int64, error) { return nil, orgsErr }
	tasks = Tasks(work)()
	if err := tasks[17].Run(t.Context()); !errors.Is(err, orgsErr) ||
		err.Error() != "list the organizations to poll bridge events for: down" {
		t.Fatalf("organizations = %v", err)
	}
	tasks = Tasks(Work{})()
	if err := tasks[17].Run(t.Context()); err != nil {
		t.Fatalf("unwired = %v", err)
	}
}

// TestSlackSocketModeTask covers C-24.FR-9 and C-02.FR-10 (ADR-0007): the Leader holds the Socket Mode connections of
// the Slack Connections of every Organization at once until its context ends, which is when the lock is lost or the
// process stops, with the Organization passed to each, and returns their errors; the task runs again after
// SlackSocketModeInterval and nothing else wakes it.
func TestSlackSocketModeTask(t *testing.T) {
	failed := errors.New("list failed")
	started := make(chan int64, 2)
	work := Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1, 2}, nil },
		SlackSocketMode: func(ctx context.Context, org int64) error {
			started <- org
			if org == 2 {
				return failed
			}
			<-ctx.Done()
			return nil
		},
	}
	tasks := Tasks(work)()
	task := tasks[19]
	if task.Name != "slack_socket_mode" || task.Every != SlackSocketModeInterval || task.Wake != nil {
		t.Fatalf("task %s every %v", task.Name, task.Every)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- task.Run(ctx) }()
	held := []int64{<-started, <-started}
	select {
	case err := <-done:
		t.Fatalf("the task returned while it held the sockets of organization 1: %v", err)
	default:
	}
	cancel()
	if err := <-done; !errors.Is(err, failed) {
		t.Fatalf("run = %v", err)
	}
	slices.Sort(held)
	if !slices.Equal(held, []int64{1, 2}) {
		t.Fatalf("held %v", held)
	}
	orgsErr := errors.New("down")
	work.Organizations = func(context.Context) ([]int64, error) { return nil, orgsErr }
	tasks = Tasks(work)()
	if err := tasks[19].Run(t.Context()); !errors.Is(err, orgsErr) ||
		err.Error() != "list the organizations to hold the slack sockets of: down" {
		t.Fatalf("organizations = %v", err)
	}
	tasks = Tasks(Work{})()
	if err := tasks[19].Run(t.Context()); err != nil {
		t.Fatalf("unwired = %v", err)
	}
}

// TestRequestLogPruningTask covers C-23.FR-4 and C-02.FR-10 (ADR-0007): the Leader prunes the Request log of every
// Organization at one business now, goes on past one that fails and returns its error, logs request_log_pruned with
// the rows and counts them only when it deleted anything, so that a second run that finds nothing says nothing; it
// runs every minute and, in development mode, when the development clock moves.
func TestRequestLogPruningTask(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	type call struct {
		org int64
		now time.Time
	}
	var calls []call
	var log bytes.Buffer
	failed := errors.New("locked")
	deleted := map[int64]int64{1: 7}
	moved := &Wakes{}
	w := Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1, 2}, nil },
		Business:      clock.NewManual(now),
		Log:           logging.New(&log, logging.LevelInfo),
		RequestLogPruning: func(_ context.Context, org int64, at time.Time) (int64, error) {
			calls = append(calls, call{org, at})
			n := deleted[org]
			deleted[org] = 0
			if org == 2 {
				return 0, failed
			}
			return n, nil
		},
		ClockMoved: moved,
	}
	before := metrics.RequestLogPruned.With().Get()
	tasks := Tasks(w)()
	task := tasks[18]
	if task.Name != "request_log_pruning" || task.Every != time.Minute || task.Wake == nil {
		t.Fatalf("task %s every %v", task.Name, task.Every)
	}
	if err := task.Run(t.Context()); !errors.Is(err, failed) || !slices.Equal(calls, []call{{1, now}, {2, now}}) {
		t.Fatalf("calls %v, err %v", calls, err)
	}
	if got := metrics.RequestLogPruned.With().Get() - before; got != 7 {
		t.Errorf("counted %d", got)
	}
	if !strings.Contains(log.String(), `"event":"request_log_pruned","rows":7`) ||
		strings.Count(log.String(), "request_log_pruned") != 1 {
		t.Errorf("log: %s", log.String())
	}
	// A second run finds nothing more to delete: it logs and counts nothing.
	log.Reset()
	if err := task.Run(t.Context()); !errors.Is(err, failed) || log.Len() != 0 {
		t.Errorf("second run: err %v, log %s", err, log.String())
	}
	if got := metrics.RequestLogPruned.With().Get() - before; got != 7 {
		t.Errorf("counted %d after the second run", got)
	}
	moved.Wake()
	select {
	case <-task.Wake:
	default:
		t.Error("a move of the development clock did not wake the task")
	}
	orgsErr := errors.New("down")
	w.Organizations = func(context.Context) ([]int64, error) { return nil, orgsErr }
	tasks = Tasks(w)()
	if err := tasks[18].Run(t.Context()); !errors.Is(err, orgsErr) ||
		err.Error() != "list the organizations to prune the request log of: down" {
		t.Errorf("organizations = %v", err)
	}
}

// TestSelfObservationTasks covers C-02.FR-10 for C-19: the OIDC client secret expiry check and the outgoing heartbeat
// run per Organization, go on past one that fails, do nothing when unwired, and in development mode a move of the
// development clock wakes both.
func TestSelfObservationTasks(t *testing.T) {
	failed := errors.New("failed")
	var mu sync.Mutex
	var calls []string
	call := func(name string) func(context.Context, int64) error {
		return func(_ context.Context, org int64) error {
			mu.Lock()
			defer mu.Unlock()
			calls = append(calls, fmt.Sprintf("%s:%d", name, org))
			if org == 1 {
				return failed
			}
			return nil
		}
	}
	wakes := &Wakes{}
	work := Work{
		Organizations:     func(context.Context) ([]int64, error) { return []int64{1, 2}, nil },
		OIDCSecretExpiry:  call("oidc"),
		OutgoingHeartbeat: call("heartbeat"),
		ClockMoved:        wakes,
	}
	tasks := Tasks(work)()
	expiry, heartbeat := tasks[14], tasks[15]
	if expiry.Name != "oidc_secret_expiry" || expiry.Every != OIDCSecretExpiryInterval || expiry.Wake == nil ||
		heartbeat.Name != "outgoing_heartbeat" || heartbeat.Every != OutgoingHeartbeatPoll || heartbeat.Wake == nil {
		t.Fatalf("tasks %+v %+v", expiry, heartbeat)
	}
	for _, task := range []Task{expiry, heartbeat} {
		if err := task.Run(t.Context()); !errors.Is(err, failed) {
			t.Errorf("%s = %v", task.Name, err)
		}
	}
	if !slices.Equal(calls, []string{"oidc:1", "oidc:2", "heartbeat:1", "heartbeat:2"}) {
		t.Errorf("calls %v", calls)
	}
	wakes.Wake()
	for _, task := range []Task{expiry, heartbeat} {
		select {
		case <-task.Wake:
		default:
			t.Errorf("%s was not woken", task.Name)
		}
	}
	orgsErr := errors.New("down")
	work.Organizations = func(context.Context) ([]int64, error) { return nil, orgsErr }
	for _, task := range Tasks(work)()[14:16] {
		if err := task.Run(t.Context()); !errors.Is(err, orgsErr) {
			t.Errorf("%s: organizations = %v", task.Name, err)
		}
	}
	for _, task := range Tasks(Work{})()[14:] {
		if err := task.Run(t.Context()); err != nil || task.Wake != nil {
			t.Errorf("%s unwired = %v", task.Name, err)
		}
	}
}

// TestHeartbeatAndStaleTasks covers C-07.FR-8 and C-02.FR-10: the Heartbeat check runs over every Organization only
// once this leadership's takeover ran, so that it measures from the end of a downtime the takeover records; the Stale
// scan runs per Organization and goes on past one that fails; in development mode a move of the development clock
// wakes both.
func TestHeartbeatAndStaleTasks(t *testing.T) {
	w := newWorld(0)
	var checked [][]int64
	var scanned []int64
	failed := errors.New("locked")
	moved := &Wakes{}
	work := Work{
		Alive:         w.alive("a"),
		Organizations: func(context.Context) ([]int64, error) { return []int64{1, 2}, nil },
		HeartbeatCheck: func(_ context.Context, orgs []int64) error {
			checked = append(checked, orgs)
			return nil
		},
		StaleScan: func(_ context.Context, org int64) error {
			scanned = append(scanned, org)
			if org == 1 {
				return failed
			}
			return nil
		},
		ClockMoved: moved,
	}
	tasks := Tasks(work)()
	check, scan := tasks[6], tasks[7]
	if err := check.Run(t.Context()); err != nil || len(checked) != 0 {
		t.Fatalf("checked before the takeover: %v, %v", checked, err)
	}
	if err := tasks[1].Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := check.Run(t.Context()); err != nil || len(checked) != 1 || !slices.Equal(checked[0], []int64{1, 2}) {
		t.Errorf("checked %v, %v", checked, err)
	}
	if err := scan.Run(t.Context()); !errors.Is(err, failed) || !slices.Equal(scanned, []int64{1, 2}) {
		t.Errorf("scanned %v, %v", scanned, err)
	}
	moved.Wake()
	moved.Wake()
	for _, task := range []Task{check, scan} {
		select {
		case <-task.Wake:
		default:
			t.Errorf("%s was not woken", task.Name)
		}
		select {
		case <-task.Wake:
			t.Errorf("%s was woken twice", task.Name)
		default:
		}
	}
	// A new leadership takes over again before it checks.
	if err := Tasks(work)()[6].Run(t.Context()); err != nil || len(checked) != 1 {
		t.Errorf("a new leadership checked before its takeover: %v", checked)
	}
	orgsErr := errors.New("down")
	work.Organizations = func(context.Context) ([]int64, error) { return nil, orgsErr }
	tasks = Tasks(work)()
	if err := tasks[7].Run(t.Context()); !errors.Is(err, orgsErr) {
		t.Errorf("scan = %v", err)
	}
	if err := tasks[1].Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := tasks[6].Run(t.Context()); !errors.Is(err, orgsErr) {
		t.Errorf("check = %v", err)
	}
	// Without a check or a scan the tasks do nothing.
	empty := Tasks(Work{Alive: w.alive("b")})()
	if err := empty[7].Run(t.Context()); err != nil {
		t.Errorf("scan without a scan: %v", err)
	}
	if err := empty[1].Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := empty[6].Run(t.Context()); err != nil {
		t.Errorf("check without a check: %v", err)
	}
	var none *Wakes
	none.Wake()
}

// TestAliveMarkFollowsTheClock: in development mode a move of the development clock wakes the alive mark, so that
// the mark follows the business clock at once and the Leader is not taken for absent after the jump.
func TestAliveMarkFollowsTheClock(t *testing.T) {
	w := newWorld(0)
	moved := &Wakes{}
	alive := Tasks(Work{Alive: w.alive("a"), ClockMoved: moved})()[1]
	if alive.Name != "alive_mark" || alive.Wake == nil {
		t.Fatalf("task %+v", alive)
	}
	if err := alive.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.business.Advance(10 * time.Minute)
	if got := kinds(w.notices(t)); !slices.Equal(got, []organization.NoticeKind{organization.NoticeNoReplicaLeading}) {
		t.Fatalf("notices after the jump %v", got)
	}
	moved.Wake()
	select {
	case <-alive.Wake:
	default:
		t.Fatal("the alive mark was not woken")
	}
	if err := alive.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := w.notices(t); len(got) != 0 {
		t.Errorf("notices after the woken mark %v", got)
	}
	if Tasks(Work{})()[1].Wake != nil {
		t.Error("the alive mark is woken outside development mode")
	}
}

// TestWokenTask: a task runs again at once when it is woken, between its ticks.
func TestWokenTask(t *testing.T) {
	var log bytes.Buffer
	ticks := make(chan time.Time)
	wake := make(chan struct{})
	runs := make(chan struct{}, 4)
	k := NewKeeper(nil, clock.Real{}, logging.New(&log, logging.LevelInfo), "a", nil)
	k.every = func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		k.runTask(ctx, Task{Name: "woken", Wake: wake, Run: func(context.Context) error {
			runs <- struct{}{}
			return nil
		}})
		close(done)
	}()
	<-runs
	wake <- struct{}{}
	<-runs
	cancel()
	<-done
}

// TestAlertRetentionTask: the retention of the Alerts view runs in every Organization at the same now on the business
// clock, goes on past an Organization that fails and reports the failure.
func TestAlertRetentionTask(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	type call struct {
		org int64
		now time.Time
	}
	var calls []call
	failed := errors.New("locked")
	w := Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1, 2}, nil },
		Business:      clock.NewManual(now),
		AlertRetention: func(_ context.Context, org int64, at time.Time) (int64, error) {
			calls = append(calls, call{org, at})
			if org == 1 {
				return 0, failed
			}
			return 3, nil
		},
	}
	task := Tasks(w)()[5]
	if err := task.Run(t.Context()); !errors.Is(err, failed) ||
		!slices.Equal(calls, []call{{1, now}, {2, now}}) {
		t.Errorf("calls %v, err %v", calls, err)
	}
	orgsErr := errors.New("down")
	w.Organizations = func(context.Context) ([]int64, error) { return nil, orgsErr }
	if err := Tasks(w)()[5].Run(t.Context()); !errors.Is(err, orgsErr) {
		t.Errorf("= %v", err)
	}
}

// TestIngestBacklogTask: the backlog task counts the pending Stored Snapshots of every Organization.
func TestIngestBacklogTask(t *testing.T) {
	var counted [][]int64
	orgsErr := errors.New("down")
	w := Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1, 2}, nil },
		IngestBacklog: func(_ context.Context, orgs []int64) error {
			counted = append(counted, orgs)
			return nil
		},
	}
	backlog := Tasks(w)()[4]
	if err := backlog.Run(t.Context()); err != nil || len(counted) != 1 || !slices.Equal(counted[0], []int64{1, 2}) {
		t.Errorf("counted %v, %v", counted, err)
	}
	w.Organizations = func(context.Context) ([]int64, error) { return nil, orgsErr }
	if err := Tasks(w)()[4].Run(t.Context()); !errors.Is(err, orgsErr) {
		t.Errorf("= %v", err)
	}
}

// pruneCall is one call of a fake short-lived delete.
type pruneCall struct {
	table string
	org   int64
	now   time.Time
	limit int32
}

// fakeTable deletes from a backlog of rows per Organization, at most limit at a time, and fails once failAfter
// calls are made when failAfter is set.
func fakeTable(name string, backlog map[int64]int64, calls *[]pruneCall, failAfter int) PruneTable {
	return PruneTable{Name: name, Delete: func(_ context.Context, org int64, now time.Time, limit int32) (int64,
		error,
	) {
		*calls = append(*calls, pruneCall{name, org, now, limit})
		if failAfter > 0 && len(*calls) >= failAfter {
			return 0, errors.New("connection reset")
		}
		n := min(backlog[org], int64(limit))
		backlog[org] -= n
		return n, nil
	}}
}

func TestShortLivedPruning(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	var log bytes.Buffer
	var calls []pruneCall
	backlog := map[int64]int64{1: 2*PruneBatch + 3, 2: 5}
	idle := map[int64]int64{}
	before := metrics.ShortLivedRowsPruned.With("sessions").Get()
	idleBefore := metrics.ShortLivedRowsPruned.With("sign_in_throttles").Get()
	w := Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1, 2}, nil },
		Business:      clock.NewManual(now),
		Log:           logging.New(&log, logging.LevelInfo),
		PruneAuth: []PruneTable{
			fakeTable("sessions", backlog, &calls, 0),
			fakeTable("sign_in_throttles", idle, &calls, 0),
		},
	}
	if err := w.pruneShortLived(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Organization 1 takes three batches, the last one short; Organization 2 one; the empty table one per
	// Organization. Every call has the same now and the batch size.
	want := []pruneCall{
		{"sessions", 1, now, PruneBatch}, {"sessions", 1, now, PruneBatch}, {"sessions", 1, now, PruneBatch},
		{"sessions", 2, now, PruneBatch}, {"sign_in_throttles", 1, now, PruneBatch},
		{"sign_in_throttles", 2, now, PruneBatch},
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls\n %v\nwant %v", calls, want)
	}
	if backlog[1] != 0 || backlog[2] != 0 {
		t.Errorf("backlog left %v", backlog)
	}
	if got := metrics.ShortLivedRowsPruned.With("sessions").Get() - before; got != 2*PruneBatch+8 {
		t.Errorf("sessions counted %d", got)
	}
	if got := metrics.ShortLivedRowsPruned.With("sign_in_throttles").Get() - idleBefore; got != 0 {
		t.Errorf("sign_in_throttles counted %d", got)
	}
	if !strings.Contains(log.String(), `"event":"short_lived_pruned","table":"sessions","rows":2008`) ||
		strings.Count(log.String(), "short_lived_pruned") != 1 {
		t.Errorf("log: %s", log.String())
	}

	// A second run finds nothing: it deletes, logs and counts nothing more.
	log.Reset()
	if err := w.pruneShortLived(t.Context()); err != nil || log.Len() != 0 {
		t.Errorf("second run: err %v, log %s", err, log.String())
	}
	if got := metrics.ShortLivedRowsPruned.With("sessions").Get() - before; got != 2*PruneBatch+8 {
		t.Errorf("sessions counted %d after the second run", got)
	}
}

// TestShortLivedPruningOfCopies: the copy buffer of Telegram comment Threads is a short-lived table of delivery,
// pruned and counted under telegram_post_copies after the tables of the other domains; the task runs when the
// development clock moves, and running it twice deletes nothing more.
func TestShortLivedPruningOfCopies(t *testing.T) {
	now := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	var log bytes.Buffer
	var calls []pruneCall
	backlog := map[int64]int64{1: 3}
	before := metrics.ShortLivedRowsPruned.With("telegram_post_copies").Get()
	moved := &Wakes{}
	w := Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1}, nil },
		Business:      clock.NewManual(now),
		Log:           logging.New(&log, logging.LevelInfo),
		PruneAuth:     []PruneTable{fakeTable("sessions", map[int64]int64{}, &calls, 0)},
		PruneDelivery: []PruneTable{fakeTable("telegram_post_copies", backlog, &calls, 0)},
		ClockMoved:    moved,
	}
	task := Tasks(w)()[3]
	if task.Name != "short_lived_pruning" {
		t.Fatalf("task %s", task.Name)
	}
	for range 2 {
		if err := task.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	want := []pruneCall{{"sessions", 1, now, PruneBatch}, {"telegram_post_copies", 1, now, PruneBatch},
		{"sessions", 1, now, PruneBatch}, {"telegram_post_copies", 1, now, PruneBatch}}
	if !slices.Equal(calls, want) || backlog[1] != 0 {
		t.Fatalf("calls %v, backlog %v", calls, backlog)
	}
	if got := metrics.ShortLivedRowsPruned.With("telegram_post_copies").Get() - before; got != 3 {
		t.Errorf("counted %d", got)
	}
	if strings.Count(log.String(), `"event":"short_lived_pruned","table":"telegram_post_copies","rows":3`) != 1 {
		t.Errorf("log %s", log.String())
	}
	moved.Wake()
	select {
	case <-task.Wake:
	default:
		t.Error("the short-lived pruning was not woken")
	}
}

func TestShortLivedPruningOfTelegramChatHolds(t *testing.T) {
	const table = "telegram_chat_holds"
	var log bytes.Buffer
	var calls []pruneCall
	backlog := map[int64]int64{1: 2}
	w := Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1}, nil },
		Business:      clock.NewManual(time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)),
		Log:           logging.New(&log, logging.LevelInfo),
		PruneDelivery: []PruneTable{fakeTable(table, backlog, &calls, 0)},
	}
	counter := metrics.ShortLivedRowsPruned.With(table)
	before := counter.Get()
	for run := range 2 {
		if err := w.pruneShortLived(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := counter.Get() - before; got != 2 {
			t.Errorf("after run %d counted %d pruned Telegram chat holds, want 2", run+1, got)
		}
	}
	if len(calls) != 2 || backlog[1] != 0 {
		t.Errorf("calls %v, backlog %v", calls, backlog)
	}
}

// TestShortLivedPruningOfBridgeEvents covers C-22.FR-11 and bridge.event_dedup_window: the ids of Bridge events seen
// are a short-lived table of internal/connections, pruned and counted under bridge_events_seen after the tables of the
// other domains, at the business time of the run; running it twice deletes nothing more.
func TestShortLivedPruningOfBridgeEvents(t *testing.T) {
	now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	var log bytes.Buffer
	var calls []pruneCall
	backlog := map[int64]int64{1: PruneBatch + 2}
	before := metrics.ShortLivedRowsPruned.With("bridge_events_seen").Get()
	w := Work{
		Organizations:     func(context.Context) ([]int64, error) { return []int64{1}, nil },
		Business:          clock.NewManual(now),
		Log:               logging.New(&log, logging.LevelInfo),
		PruneAccountLinks: []PruneTable{fakeTable("account_link_requests", map[int64]int64{}, &calls, 0)},
		PruneConnections:  []PruneTable{fakeTable("bridge_events_seen", backlog, &calls, 0)},
	}
	task := Tasks(w)()[3]
	for range 2 {
		if err := task.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	want := []pruneCall{{"account_link_requests", 1, now, PruneBatch}, {"bridge_events_seen", 1, now, PruneBatch},
		{"bridge_events_seen", 1, now, PruneBatch}, {"account_link_requests", 1, now, PruneBatch},
		{"bridge_events_seen", 1, now, PruneBatch}}
	if !slices.Equal(calls, want) || backlog[1] != 0 {
		t.Fatalf("calls %v, backlog %v", calls, backlog)
	}
	if got := metrics.ShortLivedRowsPruned.With("bridge_events_seen").Get() - before; got != PruneBatch+2 {
		t.Errorf("counted %d", got)
	}
	if strings.Count(log.String(), `"event":"short_lived_pruned","table":"bridge_events_seen","rows":1002`) != 1 {
		t.Errorf("log %s", log.String())
	}
	if !slices.Contains(metrics.ShortLivedTables, "bridge_events_seen") {
		t.Error("bridge_events_seen is not a value of the table label")
	}
}

func TestShortLivedPruningFailures(t *testing.T) {
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	var log bytes.Buffer
	var calls []pruneCall
	w := Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1, 2}, nil },
		Business:      clock.NewManual(now),
		Log:           logging.New(&log, logging.LevelInfo),
	}
	// A failed table stops at its failure, keeps what it deleted before it, and the next table still runs.
	w.PruneAuth = []PruneTable{
		fakeTable("sessions", map[int64]int64{1: PruneBatch + 1, 2: 1}, &calls, 2),
		fakeTable("sign_in_throttles", map[int64]int64{1: 4, 2: 0}, &calls, 0),
	}
	err := w.pruneShortLived(t.Context())
	if err == nil || err.Error() != "prune sessions: connection reset" {
		t.Fatalf("err %v", err)
	}
	if len(calls) != 4 || calls[2].table != "sign_in_throttles" {
		t.Errorf("calls %v", calls)
	}
	for _, want := range []string{`"table":"sessions","rows":1000`, `"table":"sign_in_throttles","rows":4`} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log misses %s: %s", want, log.String())
		}
	}

	// Without the Organizations nothing is deleted.
	calls = nil
	w.Organizations = func(context.Context) ([]int64, error) { return nil, errors.New("database unavailable") }
	if err := w.pruneShortLived(t.Context()); err == nil ||
		err.Error() != "list the organizations to prune: database unavailable" || len(calls) != 0 {
		t.Errorf("err %v, calls %v", err, calls)
	}
}

// fakeConn is the connection under a lock session.
type fakeConn struct {
	execs    []string
	execErr  error
	locked   bool
	queryErr error
	closed   bool
}

func (c *fakeConn) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	c.execs = append(c.execs, sql)
	return pgconn.CommandTag{}, c.execErr
}

func (c *fakeConn) QueryRow(context.Context, string, ...any) pgx.Row {
	return boolRow{v: c.locked, err: c.queryErr}
}

func (c *fakeConn) Close(context.Context) error {
	c.closed = true
	return nil
}

type boolRow struct {
	v   bool
	err error
}

func (r boolRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*dest[0].(*bool) = r.v
	return nil
}

func TestLockSession(t *testing.T) {
	c := &fakeConn{locked: true}
	connect := dial(func(context.Context) (sessionConn, error) { return c, nil }, ServerBound)
	s, err := connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := "SET idle_session_timeout = 30000; SET tcp_keepalives_idle = 5; SET tcp_keepalives_interval = 5; " +
		"SET tcp_keepalives_count = 3; SET tcp_user_timeout = 30000"; len(c.execs) != 1 || c.execs[0] != want {
		t.Errorf("session settings %v, want %s", c.execs, want)
	}
	if ok, err := s.TryLock(t.Context()); !ok || err != nil {
		t.Errorf("TryLock = %v, %v", ok, err)
	}
	if err := s.Ping(t.Context()); err != nil || c.execs[1] != "SELECT 1" {
		t.Errorf("Ping = %v, %v", err, c.execs)
	}
	c.queryErr, c.execErr = errors.New("conn closed"), errors.New("conn closed")
	if _, err := s.TryLock(t.Context()); err == nil || !strings.Contains(err.Error(), "try the Leader lock") {
		t.Errorf("TryLock = %v", err)
	}
	if err := s.Ping(t.Context()); err == nil || !strings.Contains(err.Error(), "ping the Leader lock session") {
		t.Errorf("Ping = %v", err)
	}
	if err := s.Close(t.Context()); err != nil || !c.closed {
		t.Errorf("Close = %v", err)
	}

	// A session that cannot be bounded is closed and refused.
	c = &fakeConn{execErr: errors.New("permission denied")}
	if _, err := dial(func(context.Context) (sessionConn, error) { return c, nil }, ServerBound)(t.Context()); err == nil ||
		!c.closed {
		t.Errorf("an unbounded session: %v, closed %v", err, c.closed)
	}
	if _, err := Dial(func(context.Context) (*pgx.Conn, error) { return nil, errors.New("refused") },
		ServerBound)(t.Context()); err == nil {
		t.Error("Dial without a connection succeeded")
	}
}

// TestReregisterAfterIsTheAbsenceNotice: a replica re-registers after losing the database for longer than
// leader.absence_notice, the gap that the downtime rule counts from.
func TestReregisterAfterIsTheAbsenceNotice(t *testing.T) {
	if keyring.ReregisterAfter != AbsenceNotice {
		t.Errorf("keyring.ReregisterAfter = %v, want leader.absence_notice %v", keyring.ReregisterAfter, AbsenceNotice)
	}
}

// TestScheduleGapScanTask covers C-27.FR-7 and ADR-0007: the gap scan of the Schedules is the last Leader task, runs
// every schedule.gap_scan_interval per Organization, goes on past one that fails, does nothing when unwired, and in
// development mode a move of the development clock wakes it.
func TestScheduleGapScanTask(t *testing.T) {
	failed := errors.New("failed")
	var scanned []int64
	moved := &Wakes{}
	w := Work{
		Organizations: func(context.Context) ([]int64, error) { return []int64{1, 2}, nil },
		ScheduleGapScan: func(_ context.Context, org int64) error {
			scanned = append(scanned, org)
			if org == 1 {
				return failed
			}
			return nil
		},
		ClockMoved: moved,
	}
	tasks := Tasks(w)()
	last := 20
	task := tasks[last]
	if task.Name != "schedule_gap_scan" || task.Every != 5*time.Minute || task.Wake == nil {
		t.Fatalf("task %s every %v", task.Name, task.Every)
	}
	if err := task.Run(t.Context()); !errors.Is(err, failed) || !slices.Equal(scanned, []int64{1, 2}) {
		t.Errorf("scanned %v, err %v", scanned, err)
	}
	moved.Wake()
	select {
	case <-task.Wake:
	default:
		t.Error("a move of the development clock did not wake the gap scan")
	}
	orgsErr := errors.New("down")
	w.Organizations = func(context.Context) ([]int64, error) { return nil, orgsErr }
	if err := Tasks(w)()[last].Run(t.Context()); !errors.Is(err, orgsErr) ||
		err.Error() != "list the organizations for the schedule gap scan: down" {
		t.Errorf("organizations = %v", err)
	}
	if task := Tasks(Work{})()[last]; task.Run(t.Context()) != nil || task.Wake != nil {
		t.Error("an unwired gap scan did something")
	}
}

// TestTaskStop: the Stop of a task runs once, after its last run, when the lock is lost or the process stops.
func TestTaskStop(t *testing.T) {
	ticks := make(chan time.Time)
	k := NewKeeper(nil, clock.Real{}, logging.New(&bytes.Buffer{}, logging.LevelInfo), "a", nil)
	k.every = func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }
	ctx, cancel := context.WithCancel(t.Context())
	var events []string
	done := make(chan struct{})
	go func() {
		k.runTask(ctx, Task{Name: "stopped", Run: func(context.Context) error {
			events = append(events, "run")
			return nil
		}, Stop: func() { events = append(events, "stop") }})
		close(done)
	}()
	ticks <- time.Time{}
	cancel()
	<-done
	if !slices.Equal(events, []string{"run", "run", "stop"}) {
		t.Errorf("events %v", events)
	}
	forgot := 0
	tasks := Tasks(Work{ScheduleGapForget: func() { forgot++ }})()
	if last := tasks[20]; last.Name != "schedule_gap_scan" || last.Stop == nil {
		t.Fatalf("the gap scan task %+v", last)
	} else {
		last.Stop()
	}
	if forgot != 1 {
		t.Errorf("forgot %d times", forgot)
	}
}

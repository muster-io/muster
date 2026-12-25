// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

// Package e2e is the end-to-end suite: it runs the muster binary in development mode and drives it over HTTP. make e2e
// starts the development PostgreSQL, builds the binary and runs the suite with MUSTER_E2E_BINARY pointing to it;
// E2E_REPLICAS=2 runs two replicas. Each harness gets a fresh database on the development PostgreSQL, or on the server
// of MUSTER_E2E_DATABASE_URL, copied from a template that `muster dev migrate` migrated once per test process, and
// drops it at the end.
package e2e

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/devmode"
)

type Mode int

const (
	// DevProcess runs `muster dev` as a child process with its fake servers and, with E2E_REPLICAS=2,
	// `muster dev --replica` beside it. The fake servers live in the first process.
	DevProcess Mode = iota + 1
	// FakesInProcess runs the fake servers in the test process and each replica as a `muster dev --replica` child
	// process that a test can stop and start again while the fakes keep their recorded requests and faults.
	FakesInProcess
)

const (
	readyTimeout = 30 * time.Second
	pollInterval = 100 * time.Millisecond
	stopTimeout  = 10 * time.Second

	// templateTimeout bounds the creation and migration of the template database that every harness copies.
	templateTimeout = 2 * time.Minute

	// fakesReadyLine is the last address line of `muster dev`, printed once every fake server listens. A stale
	// process on the fixed ports answers the HTTP checks, but the new one exits instead of printing it.
	fakesReadyLine = "muster dev: fake Telegram "
)

// FakeURLs are the base URLs of the fake servers.
type FakeURLs struct {
	Alertmanager, Mattermost, MattermostSecond, Telegram, Bridge, Slack string
}

type Harness struct {
	t      *testing.T
	binary string
	// DatabaseURL is the fresh database that every replica of the harness uses.
	DatabaseURL string

	Fakes FakeURLs
	// InProcess holds the fake servers in the mode FakesInProcess, for their Go accessors.
	InProcess *devmode.Fakes
	Replicas  []*Replica
}

// Start runs Muster in development mode for the test; everything it starts is stopped when the test ends. The fixed
// ports are shared, so tests that use the harness must not run in parallel. The methods that act on a replica take
// the testing.TB to fail, so subtests can call them.
func Start(t *testing.T, mode Mode) *Harness {
	t.Helper()
	h := &Harness{t: t, binary: binary(t)}
	h.DatabaseURL = freshDatabase(t, h.binary)
	switch mode {
	case DevProcess:
		h.startDevProcess(replicaCount(t))
		h.waitForMessageProfiles()
	case FakesInProcess:
		h.startFakesInProcess()
	default:
		t.Fatalf("unknown harness mode %d", mode)
	}
	return h
}

// The server can answer /health/ready before the background worker commits activation.
// Only Start with a fresh DevProcess needs this wait. Legacy layouts start in backfill.
func (h *Harness) waitForMessageProfiles() {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(h.t.Context(), readyTimeout)
	defer cancel()
	conn, err := pgx.Connect(ctx, h.DatabaseURL)
	if err != nil {
		h.t.Fatalf("connect to check Message profile activation: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	h.Replicas[0].waitFor(h.t, "Message profile activation", func() bool {
		var active bool
		if err := conn.QueryRow(ctx, `SELECT phase = 'active' FROM message_profile_upgrade
			WHERE org_id = (SELECT id FROM organizations ORDER BY id LIMIT 1)`).Scan(&active); err != nil {
			h.t.Fatalf("read Message profile activation phase: %v", err)
		}
		return active
	})
}

// StartUpgrade keeps the fake servers across process replacements. The caller
// owns an empty disposable database. Neither the candidate nor the E2E
// template may migrate it before the previous release starts.
func StartUpgrade(t *testing.T, databaseURL string) *Harness {
	t.Helper()
	if databaseURL == "" {
		t.Fatal("an upgrade requires its own database")
	}
	h := &Harness{t: t, DatabaseURL: databaseURL}
	h.startFakesInProcess()
	return h
}

func (h *Harness) startDevProcess(replicas int) {
	h.t.Helper()
	a := devmode.FakeAddresses()
	h.Fakes = FakeURLs{
		Alertmanager:     "http://" + a.Alertmanager,
		Mattermost:       "http://" + a.Mattermost,
		MattermostSecond: "http://" + a.MattermostSecond,
		Telegram:         "http://" + a.Telegram,
		Bridge:           "http://" + a.Bridge,
		Slack:            "http://" + a.Slack,
	}
	first := h.newReplica([]string{"dev"}, h.databaseEnv(), ":8080", ":8081", ":8082", fakesReadyLine)
	first.Start(h.t)
	first.waitFor(h.t, "the fake servers to answer", func() bool {
		for _, u := range []string{h.Fakes.Alertmanager, h.Fakes.Mattermost, h.Fakes.MattermostSecond, h.Fakes.Telegram,
			h.Fakes.Bridge, h.Fakes.Slack} {
			if !answers(h.t.Context(), u+"/_fake/requests") {
				return false
			}
		}
		return true
	})
	h.Replicas = append(h.Replicas, first)
	if replicas == 2 {
		second := h.newReplica([]string{"dev", "--replica"}, h.databaseEnv(), devmode.ReplicaListenApp,
			devmode.ReplicaListenIngest, devmode.ReplicaListenInternal, devmode.ReplicaLine)
		second.Start(h.t)
		h.Replicas = append(h.Replicas, second)
	}
}

func (h *Harness) startFakesInProcess() {
	h.t.Helper()
	fakes, err := devmode.StartFakes(h.t.Context(), devmode.FakeAddresses())
	if err != nil {
		h.t.Fatalf("start the fake servers in the test process: %v", err)
	}
	h.t.Cleanup(func() {
		if err := fakes.Close(context.WithoutCancel(h.t.Context())); err != nil {
			h.t.Errorf("stop the fake servers: %v", err)
		}
	})
	h.InProcess = fakes
	h.Fakes = FakeURLs{
		Alertmanager:     fakes.Alertmanager.URL(),
		Mattermost:       fakes.Mattermost.URL(),
		MattermostSecond: fakes.MattermostSecond.URL(),
		Telegram:         fakes.Telegram.URL(),
		Bridge:           fakes.Bridge.URL(),
		Slack:            fakes.Slack.URL(),
	}
}

// ReplicaOptions configure a replica in the mode FakesInProcess. The listen addresses default to those of
// `muster dev --replica`; Env is added to the test process's environment.
type ReplicaOptions struct {
	// Binary selects one executable per process in StartUpgrade.
	Binary                                  string
	Env                                     map[string]string
	ListenApp, ListenIngest, ListenInternal string
}

// StartReplica starts a `muster dev --replica` child process in the mode FakesInProcess on the harness's database and
// waits until it is ready; the process lives until the test that started the harness ends. Env may replace the
// database.
func (h *Harness) StartReplica(t testing.TB, opts ReplicaOptions) *Replica {
	t.Helper()
	if h.InProcess == nil {
		t.Fatal("StartReplica needs the mode FakesInProcess; in DevProcess, E2E_REPLICAS sets the replicas")
	}
	app := cmp.Or(opts.ListenApp, devmode.ReplicaListenApp)
	ingest := cmp.Or(opts.ListenIngest, devmode.ReplicaListenIngest)
	internal := cmp.Or(opts.ListenInternal, devmode.ReplicaListenInternal)
	env := h.databaseEnv()
	for name, value := range opts.Env {
		env = append(env, name+"="+value)
	}
	env = append(env, "MUSTER_LISTEN_APP="+app, "MUSTER_LISTEN_INGEST="+ingest, "MUSTER_LISTEN_INTERNAL="+internal)
	r := h.newReplica([]string{"dev", "--replica"}, env, app, ingest, internal, devmode.ReplicaLine)
	if h.binary == "" {
		if opts.Binary == "" {
			t.Fatal("missing upgrade executable")
		}
		r.binary, r.isolated = opts.Binary, true
	}
	r.Start(t)
	h.Replicas = append(h.Replicas, r)
	return r
}

// Replica is one muster child process. App, Ingest and Internal are the base URLs of its listeners.
type Replica struct {
	App, Ingest, Internal string

	// owner is the test that started the harness: its cleanup stops the process. The methods report to the testing.TB
	// they are given.
	owner     *testing.T
	binary    string
	args      []string
	env       []string
	readyLine string
	isolated  bool

	cmd     *exec.Cmd
	out     *syncBuffer
	exited  chan struct{}
	waitErr error
	// earlier holds the output of the runs before the current one.
	earlier strings.Builder
}

func (h *Harness) newReplica(args, env []string, app, ingest, internal, readyLine string) *Replica {
	r := &Replica{
		App:       baseURL(app),
		Ingest:    baseURL(ingest),
		Internal:  baseURL(internal),
		owner:     h.t,
		binary:    h.binary,
		args:      args,
		env:       env,
		readyLine: readyLine,
	}
	h.t.Cleanup(func() {
		r.Stop(h.t)
		h.t.Logf("output of %s:\n%s", r.name(), r.allOutput())
	})
	return r
}

func (r *Replica) name() string { return "muster " + strings.Join(r.args, " ") }

// Start starts the process and waits for its ready line; it fails t at once when the process exits first.
func (r *Replica) Start(t testing.TB) {
	t.Helper()
	if r.Running() {
		t.Fatalf("%s is already running", r.name())
	}
	if r.out != nil {
		r.earlier.WriteString(r.out.String())
	}
	// The test's context ends before its cleanups run, so the process does not follow it: the cleanup of newReplica
	// stops it after the cleanups registered later, which may still talk to it and to its fake servers.
	//nolint:gosec // G204: the binary under test, from MUSTER_E2E_BINARY
	cmd := exec.CommandContext(context.WithoutCancel(r.owner.Context()), r.binary, r.args...)
	// A mixed-version run must never pick up a local session database,
	// a master key, or another product setting from the developer's shell.
	cmd.Env = r.env
	if !r.isolated {
		cmd.Env = append(os.Environ(), r.env...)
	}
	r.out = &syncBuffer{}
	cmd.Stdout, cmd.Stderr = r.out, r.out
	// Wait stops copying the output this long after the process exited.
	cmd.WaitDelay = stopTimeout
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", r.name(), err)
	}
	r.cmd, r.exited = cmd, make(chan struct{})
	go func(exited chan struct{}) {
		r.waitErr = cmd.Wait()
		close(exited)
	}(r.exited)
	r.waitFor(t, "the line "+r.readyLine, func() bool { return strings.Contains(r.out.String(), r.readyLine) })
	r.waitFor(t, "Muster to be ready at "+r.Internal+"/health/ready", func() bool {
		return answers(r.owner.Context(), r.Internal+"/health/ready")
	})
}

// Interrupt starts graceful shutdown without waiting for the HTTP
// drain. An outstanding request can still be stopped on a database lock.
func (r *Replica) Interrupt(t testing.TB) {
	t.Helper()
	if !r.Running() {
		t.Fatal("replica exited before its interrupt")
	}
	if err := r.cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
}

// WaitExit checks that an interrupted process completed its drain.
func (r *Replica) WaitExit(t testing.TB) {
	t.Helper()
	select {
	case <-r.exited:
		if r.waitErr != nil {
			t.Fatalf("replica exit: %v", r.waitErr)
		}
	case <-time.After(stopTimeout):
		t.Fatal("replica failed to drain")
	}
}

// Crash kills the process without draining work and waits for its exit.
func (r *Replica) Crash(t testing.TB) {
	t.Helper()
	if !r.Running() {
		t.Fatal("replica exited before the crash")
	}
	if err := r.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-r.exited
}

// Stop interrupts the process and waits for it to exit; after stopTimeout it kills it.
func (r *Replica) Stop(t testing.TB) {
	t.Helper()
	if !r.Running() {
		return
	}
	_ = r.cmd.Process.Signal(os.Interrupt)
	select {
	case <-r.exited:
	case <-time.After(stopTimeout):
		t.Errorf("%s did not stop within %v after an interrupt; killing it", r.name(), stopTimeout)
		_ = r.cmd.Process.Kill()
		<-r.exited
	}
}

func (r *Replica) Restart(t testing.TB) {
	t.Helper()
	r.Stop(t)
	r.Start(t)
}

func (r *Replica) Running() bool {
	if r.exited == nil {
		return false
	}
	select {
	case <-r.exited:
		return false
	default:
		return true
	}
}

// PID is the process id of the current run.
func (r *Replica) PID() int {
	if r.cmd == nil || r.cmd.Process == nil {
		return 0
	}
	return r.cmd.Process.Pid
}

// Output is what the current run printed.
func (r *Replica) Output() string {
	if r.out == nil {
		return ""
	}
	return r.out.String()
}

func (r *Replica) allOutput() string {
	return r.earlier.String() + r.Output()
}

// waitFor polls cond until it holds and fails t when readyTimeout passes first or the process has exited, even with
// cond holding: a stale process on the same ports must not stand in for it.
func (r *Replica) waitFor(t testing.TB, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(readyTimeout)
	for {
		held := cond()
		select {
		case <-r.exited:
			t.Fatalf("%s exited (%v) while waiting for %s; output:\n%s", r.name(), r.waitErr, what, r.Output())
		default:
		}
		if held {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("waited %v for %s; output of %s:\n%s", readyTimeout, what, r.name(), r.Output())
		}
		select {
		case <-r.exited:
		case <-time.After(pollInterval):
		}
	}
}

// runCLIStdout runs `muster dev <args>` against the harness's database and returns its exit code and standard output.
func (h *Harness) runCLIStdout(t *testing.T, args ...string) (int, string) {
	t.Helper()
	code, stdout, _ := h.runCLIEnv(t, nil, args...)
	return code, stdout
}

// runCLIEnv runs `muster dev <args>` against the harness's database with the variables env added to the test process's
// environment, and returns its exit code, standard output and standard error.
func (h *Harness) runCLIEnv(t *testing.T, env []string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	//nolint:gosec // G204: the binary under test, from MUSTER_E2E_BINARY
	cmd := exec.CommandContext(t.Context(), h.binary, append([]string{"dev"}, args...)...)
	cmd.Env = append(append(os.Environ(), h.databaseEnv()...), env...)
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), out.String(), errOut.String()
	}
	if err != nil {
		t.Fatalf("run muster dev %v: %v; standard error:\n%s", args, err, errOut.String())
	}
	return 0, out.String(), errOut.String()
}

func (h *Harness) databaseEnv() []string {
	return []string{"MUSTER_DATABASE_URL=" + h.DatabaseURL}
}

// freshDatabase creates a database on the development PostgreSQL, or on the server of MUSTER_E2E_DATABASE_URL, as a
// copy of the template database with every migration applied, and drops it when the test ends; it returns the
// database's URL.
func freshDatabase(t *testing.T, binary string) string {
	t.Helper()
	admin := cmp.Or(os.Getenv("MUSTER_E2E_DATABASE_URL"), devmode.DatabaseURL)
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatalf("MUSTER_E2E_DATABASE_URL: %v", err)
	}
	tpl, err := templateDatabase(t.Context(), admin, binary)
	if err != nil {
		t.Fatalf("the template database: %v", err)
	}
	name := "muster_e2e_" + strings.ToLower(rand.Text()[:12])
	if err := adminExec(t.Context(), admin, "CREATE DATABASE "+name+" TEMPLATE "+tpl); err != nil {
		t.Fatalf("create the database %s: %v", name, err)
	}
	// Registered first, so it runs after the cleanups that stop the replicas.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
		defer cancel()
		if err := adminExec(ctx, admin, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("drop the database %s: %v", name, err)
		}
	})
	u.Path = "/" + name
	return u.String()
}

// migratedTemplate is the database of which every harness of the test process gets a copy, so that `muster dev` finds
// every migration applied at its start: the first harness creates it and has `muster dev migrate` migrate it, and
// TestMain drops it.
var migratedTemplate struct {
	once  sync.Once
	admin string
	// name is the database once created, even when its migration failed; err is why it cannot be copied.
	name string
	err  error
}

// templateDatabase is the name of migratedTemplate on the server of admin, created by the first call with binary
// within templateTimeout. The creation ignores the cancellation of ctx: its outcome is every later harness's too.
func templateDatabase(ctx context.Context, admin, binary string) (string, error) {
	migratedTemplate.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), templateTimeout)
		defer cancel()
		migratedTemplate.admin = admin
		migratedTemplate.err = createTemplate(ctx, admin, binary)
	})
	return migratedTemplate.name, migratedTemplate.err
}

// createTemplate creates migratedTemplate, has `muster dev migrate` with binary migrate it and closes it to
// connections: PostgreSQL copies no database that a session is connected to.
func createTemplate(ctx context.Context, admin, binary string) error {
	name := "muster_e2e_template_" + strings.ToLower(rand.Text()[:12])
	if err := adminExec(ctx, admin, "CREATE DATABASE "+name); err != nil {
		return fmt.Errorf("create the database %s: %w", name, err)
	}
	migratedTemplate.name = name
	u, err := url.Parse(admin)
	if err != nil {
		return err
	}
	u.Path = "/" + name
	cmd := exec.CommandContext(ctx, binary, "dev", "migrate")
	cmd.Env = append(os.Environ(), "MUSTER_DATABASE_URL="+u.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("muster dev migrate on %s: %w; output:\n%s", name, err, out)
	}
	if err := adminExec(ctx, admin, "ALTER DATABASE "+name+" WITH ALLOW_CONNECTIONS false"); err != nil {
		return fmt.Errorf("close the database %s to connections: %w", name, err)
	}
	return nil
}

// dropTemplate drops migratedTemplate if a harness created it.
func dropTemplate(ctx context.Context) error {
	if migratedTemplate.name == "" {
		return nil
	}
	return adminExec(ctx, migratedTemplate.admin, "DROP DATABASE "+migratedTemplate.name+" WITH (FORCE)")
}

// adminExec runs one statement on the database of admin.
func adminExec(ctx context.Context, admin, sql string) error {
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		return fmt.Errorf("connect to the PostgreSQL of the end-to-end suite (start it with make dev-db): %w", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	_, err = conn.Exec(ctx, sql)
	return err
}

func binary(t *testing.T) string {
	t.Helper()
	path := os.Getenv("MUSTER_E2E_BINARY")
	if path == "" {
		t.Fatal("MUSTER_E2E_BINARY is not set: run the end-to-end suite with make e2e, which builds the binary and sets it")
	}
	fi, err := os.Stat(path) //nolint:gosec // G703: the binary under test, named by make e2e
	if err != nil || fi.IsDir() {
		t.Fatalf("MUSTER_E2E_BINARY=%s is not a binary (%v): run the end-to-end suite with make e2e", path, err)
	}
	return path
}

func replicaCount(t *testing.T) int {
	t.Helper()
	switch v := os.Getenv("E2E_REPLICAS"); v {
	case "", "1":
		return 1
	case "2":
		return 2
	default:
		t.Fatalf("E2E_REPLICAS=%q: want 1 or 2", v)
		return 0
	}
}

// baseURL turns a listen address such as :9080 into http://127.0.0.1:9080.
func baseURL(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return ""
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

var pollClient = &http.Client{Timeout: 2 * time.Second}

func answers(ctx context.Context, url string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := pollClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode == http.StatusOK
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Metric is the value of the series name, such as muster_leader, on the replica's /metrics; empty when it is absent.
func (r *Replica) Metric(t testing.TB, name string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, r.Internal+"/metrics", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := pollClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		if value, ok := strings.CutPrefix(scanner.Text(), name+" "); ok {
			return value
		}
	}
	return ""
}

// WaitLogLine waits for the first log line of the event in the current run's output and returns it with the time it
// carries. A line that the process wrote before it answered a request may still be on its way through the pipe to the
// test process when the answer arrives, so a check of a line that must be there waits for it; LogLine alone is for a
// line that must not be there.
func (r *Replica) WaitLogLine(t testing.TB, event string) (map[string]any, time.Time) {
	t.Helper()
	var (
		line map[string]any
		at   time.Time
	)
	r.waitFor(t, "the log line "+event, func() bool {
		var ok bool
		line, at, ok = r.LogLine(event)
		return ok
	})
	return line, at
}

// LogLine is the first log line of the event in the current run's output, and the time it carries.
func (r *Replica) LogLine(event string) (map[string]any, time.Time, bool) {
	for line := range strings.Lines(r.Output()) {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) != nil || m["event"] != event {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, fmt.Sprint(m["time"]))
		return m, at, true
	}
	return nil, time.Time{}, false
}

// Blackhole is a TCP proxy to the harness's database that a test can cut: after Cut it forwards nothing more in
// either direction and connects no new connection, while every connection stays open, like a network that drops
// every packet.
type Blackhole struct {
	ln     net.Listener
	target string
	cut    atomic.Bool
	mu     sync.Mutex
	conns  []net.Conn
}

// Blackhole starts a proxy to the database of the harness; Close, or the end of the test, stops it.
func (h *Harness) Blackhole(t testing.TB) *Blackhole {
	t.Helper()
	u, err := url.Parse(h.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &Blackhole{ln: ln, target: u.Host}
	t.Cleanup(b.Close)
	go b.accept(t.Context())
	return b
}

// DatabaseURL is the harness's database reached through the proxy.
func (b *Blackhole) DatabaseURL(h *Harness) string {
	u, _ := url.Parse(h.DatabaseURL) // parsed by Blackhole
	u.Host = b.ln.Addr().String()
	return u.String()
}

// Cut stops forwarding.
func (b *Blackhole) Cut() { b.cut.Store(true) }

// Close stops the proxy and closes every connection, so that what used it fails at once.
func (b *Blackhole) Close() {
	_ = b.ln.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.conns {
		_ = c.Close()
	}
	b.conns = nil
}

func (b *Blackhole) accept(ctx context.Context) {
	for {
		c, err := b.ln.Accept()
		if err != nil {
			return
		}
		b.track(c)
		if b.cut.Load() {
			continue
		}
		var d net.Dialer
		up, err := d.DialContext(ctx, "tcp", b.target)
		if err != nil {
			_ = c.Close()
			continue
		}
		b.track(up)
		go b.pipe(up, c)
		go b.pipe(c, up)
	}
}

func (b *Blackhole) track(c net.Conn) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.conns = append(b.conns, c)
}

// pipe copies src to dst until src fails; after the cut it drops what it reads and closes nothing.
func (b *Blackhole) pipe(dst, src net.Conn) {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if err != nil {
			if !b.cut.Load() {
				_ = dst.Close()
			}
			return
		}
		if !b.cut.Load() {
			if _, err := dst.Write(buf[:n]); err != nil {
				return
			}
		}
	}
}

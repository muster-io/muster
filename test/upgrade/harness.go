// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration && e2e

package upgrade

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/test/e2e"
)

func schemaTip(t *testing.T) uint {
	t.Helper()
	tip, err := db.KnownVersion()
	if err != nil || tip != editorSchema {
		t.Fatalf("expected the expanded schema, got %d: %v", tip, err)
	}
	return tip
}

func checkSchema(t *testing.T, pool *pgxpool.Pool, want uint) {
	t.Helper()
	actual, dirty, err := db.SchemaVersion(t.Context(), pool)
	if err != nil || dirty || actual != want {
		t.Fatalf("schema=%d dirty=%t want=%d: %v", actual, dirty, want, err)
	}
	t.Logf("schema=%d dirty=%t", actual, dirty)
}

type fixture struct {
	t    *testing.T
	h    *e2e.Harness
	pool *pgxpool.Pool
	org  int64
}

func openFixture(t *testing.T, server dbtest.Server) *fixture {
	t.Helper()
	address := server.NewDatabase(t)
	pool, err := pgxpool.New(t.Context(), address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f := &fixture{t: t, pool: pool, h: e2e.StartUpgrade(t, address)}
	version := scalar[string](f, "SHOW server_version")
	if scalar[string](f, "SELECT (current_setting('server_version_num')::int/10000)::text") != server.Version {
		t.Fatalf("PostgreSQL %s, expected %s", version, server.Version)
	}
	t.Logf("postgres=%s database=%s", version, scalar[string](f, "SELECT current_database()"))
	checkSchema(t, pool, 0)
	return f
}

func scalar[T any](f *fixture, sql string, args ...any) T {
	f.t.Helper()
	var v T
	if err := f.pool.QueryRow(f.t.Context(), sql, args...).Scan(&v); err != nil {
		f.t.Fatal(err)
	}
	return v
}

func (f *fixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.t.Context(), sql, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) registrations() []string {
	return scalar[[]string](f, "SELECT ARRAY(SELECT replica_id FROM replicas ORDER BY replica_id)")
}

// start uses process_started as well as the on-disk version. The replica ID
// comes from the new registration, even on restart after an unclean exit.
func (f *fixture) start(binary artifact, prior bool) (*e2e.Replica, string) {
	f.t.Helper()
	if err := binary.verify(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
	label := "upgrade-candidate"
	opts := e2e.ReplicaOptions{Binary: binary.path}
	var known []string
	if prior {
		label = "upgrade-previous"
		opts.ListenApp, opts.ListenIngest, opts.ListenInternal = "127.0.0.1:8080", "127.0.0.1:8081", "127.0.0.1:8082"
	} else {
		opts.ListenApp, opts.ListenIngest, opts.ListenInternal = "127.0.0.1:9080", "127.0.0.1:9081", "127.0.0.1:9082"
		known = f.registrations()
	}
	address, err := url.Parse(f.h.DatabaseURL)
	if err != nil {
		f.t.Fatal("invalid disposable database address")
	}
	params := address.Query()
	params.Set("application_name", label)
	address.RawQuery = params.Encode()
	opts.Env = map[string]string{"MUSTER_DATABASE_URL": address.String()}
	r := f.h.StartReplica(f.t, opts)
	line, _ := r.WaitLogLine(f.t, "process_started")
	if line["version"] != binary.version || line["commit"] != binary.commit {
		f.t.Fatalf("running executable differs from %s", binary)
	}
	ids := slices.DeleteFunc(f.registrations(), func(id string) bool { return slices.Contains(known, id) })
	if len(ids) != 1 || scalar[string](f, "SELECT version FROM replicas WHERE replica_id=$1", ids[0]) != binary.version {
		f.t.Fatalf("expected one new %s registration, got %v", label, ids)
	}
	f.t.Logf("%s pid=%d ready=200 registration=%s %s", label, r.PID(), ids[0], binary)
	return r, ids[0]
}

// Poll observable work, never wait a guessed interval for a writer, a
// registration, or a real-time lease. All simulated time uses the dev clock.
func (f *fixture) until(what string, ready func() bool) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 30*time.Second)
	defer cancel()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			f.t.Fatalf("waiting for %s: %v", what, ctx.Err())
		case <-tick.C:
		}
	}
}

type barrier struct {
	f      *fixture
	tx     pgx.Tx
	holder uint32
	waiter int
}

func (f *fixture) hold(sql string, args ...any) *barrier {
	f.t.Helper()
	tx, err := f.pool.Begin(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = tx.Rollback(context.WithoutCancel(f.t.Context())) })
	tag, err := tx.Exec(f.t.Context(), sql, args...)
	if err != nil || tag.RowsAffected() != 1 {
		f.t.Fatalf("expected exactly one lock, got %s: %v", tag, err)
	}
	return &barrier{f: f, tx: tx, holder: tx.Conn().PgConn().PID()}
}

func (b *barrier) blocked(app, operation string) int {
	return scalar[int](b.f, `SELECT coalesce((SELECT pid FROM pg_stat_activity
        WHERE datname=current_database() AND application_name=$1 AND wait_event_type='Lock'
          AND xact_start IS NOT NULL AND $2=ANY(pg_blocking_pids(pid))
          AND strpos(query,$3)>0),0)`, app, int64(b.holder), operation)
}

func (b *barrier) observe(app, operation string) {
	b.f.t.Helper()
	b.f.until(fmt.Sprintf("%s %s waiting on backend %d", app, operation, b.holder), func() bool {
		b.waiter = b.blocked(app, operation)
		return b.waiter != 0
	})
	b.f.t.Logf("blocked application=%s operation=%q writer_backend=%d blocker=%d", app, operation, b.waiter, b.holder)
}

func (b *barrier) release() {
	b.f.t.Helper()
	if err := b.tx.Rollback(b.f.t.Context()); err != nil {
		b.f.t.Fatal(err)
	}
	b.f.t.Logf("released blocker=%d writer_backend=%d", b.holder, b.waiter)
}

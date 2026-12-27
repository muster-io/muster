// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package db

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"testing/iotest"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muster-io/muster/internal/config"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/metrics"
)

type stubRow struct {
	values []any
	err    error
}

func (r stubRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	for i, d := range dest {
		switch p := d.(type) {
		case *string:
			*p = r.values[i].(string)
		case *bool:
			*p = r.values[i].(bool)
		case *int64:
			*p = r.values[i].(int64)
		case *[]string:
			*p = r.values[i].([]string)
		default:
			return errors.New("stubRow: unsupported destination")
		}
	}
	return nil
}

// stubConn answers by the start of the SQL; a notification is delivered once notified.
type stubConn struct {
	rows     map[string]stubRow
	execErrs map[string]error
	notify   chan *pgconn.Notification
	waitErr  error
	execs    []string
	closed   bool
}

func (c *stubConn) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	c.execs = append(c.execs, sql)
	for prefix, err := range c.execErrs {
		if strings.HasPrefix(sql, prefix) {
			return pgconn.CommandTag{}, err
		}
	}
	if strings.HasPrefix(sql, "SELECT pg_notify") && c.notify != nil {
		c.notify <- &pgconn.Notification{Channel: "other", Payload: "x"}
		c.notify <- &pgconn.Notification{Channel: args[0].(string), Payload: args[1].(string)}
	}
	return pgconn.CommandTag{}, nil
}

func (c *stubConn) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	for prefix, row := range c.rows {
		if strings.HasPrefix(sql, prefix) {
			return row
		}
	}
	return stubRow{err: errors.New("stubConn: unexpected query " + sql)}
}

func (c *stubConn) Close(context.Context) error {
	c.closed = true
	return nil
}

func (c *stubConn) WaitForNotification(ctx context.Context) (*pgconn.Notification, error) {
	if c.waitErr != nil {
		return nil, c.waitErr
	}
	select {
	case n := <-c.notify:
		return n, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func healthySession() *stubConn {
	return &stubConn{
		rows:   map[string]stubRow{"SELECT pg_advisory_unlock": {values: []any{true}}},
		notify: make(chan *pgconn.Notification, 2),
	}
}

func TestCheckVersion(t *testing.T) {
	tests := []struct {
		version string
		err     error
		want    string
	}{
		{version: "140011"},
		{version: "170006"},
		{version: "130020", want: "PostgreSQL 13.x is not supported: Muster needs PostgreSQL 14 or newer"},
		{version: "90624", want: "PostgreSQL 9.x is not supported: Muster needs PostgreSQL 14 or newer"},
		{version: "fourteen", want: `read the PostgreSQL version: server_version_num is "fourteen"`},
		{err: errors.New("boom"), want: "read the PostgreSQL version: boom"},
	}
	for _, tt := range tests {
		q := &stubConn{rows: map[string]stubRow{"SHOW server_version_num": {values: []any{tt.version}, err: tt.err}}}
		err := CheckVersion(t.Context(), q)
		if tt.want == "" && err != nil || tt.want != "" && (err == nil || err.Error() != tt.want) {
			t.Errorf("version %q: got %v, want %q", tt.version, err, tt.want)
		}
	}
}

func TestCheckSession(t *testing.T) {
	session := healthySession()
	if err := CheckSession(t.Context(), session, session); err != nil {
		t.Fatalf("a healthy session: %v", err)
	}
	want := []string{"SELECT pg_advisory_lock($1)", "LISTEN muster_session_check", "SELECT pg_notify($1, $2)",
		"UNLISTEN muster_session_check"}
	if strings.Join(session.execs, "|") != strings.Join(want, "|") {
		t.Errorf("statements %q, want %q", session.execs, want)
	}
}

func TestCheckSessionPooler(t *testing.T) {
	sessionCheckTimeout = 50 * time.Millisecond
	t.Cleanup(func() { sessionCheckTimeout = 5 * time.Second })
	tests := []struct {
		name   string
		mutate func(s, n *stubConn)
		want   string
	}{
		{
			name:   "advisory locks refused",
			mutate: func(s, _ *stubConn) { s.execErrs = map[string]error{"SELECT pg_advisory_lock": errors.New("refused")} },
			want:   "take an advisory lock: refused",
		},
		{
			name:   "unlock fails",
			mutate: func(s, _ *stubConn) { s.rows["SELECT pg_advisory_unlock"] = stubRow{err: errors.New("gone")} },
			want:   "release the advisory lock: gone",
		},
		{
			name:   "lock not held",
			mutate: func(s, _ *stubConn) { s.rows["SELECT pg_advisory_unlock"] = stubRow{values: []any{false}} },
			want:   "was not held by its session",
		},
		{
			name:   "LISTEN refused",
			mutate: func(s, _ *stubConn) { s.execErrs = map[string]error{"LISTEN": errors.New("not supported")} },
			want:   "LISTEN: not supported",
		},
		{
			name:   "NOTIFY fails",
			mutate: func(_, n *stubConn) { n.execErrs = map[string]error{"SELECT pg_notify": errors.New("closed")} },
			want:   "NOTIFY: closed",
		},
		{
			name:   "no notification",
			mutate: func(_, n *stubConn) { n.notify = nil },
			want:   "no notification arrived within 50ms of NOTIFY",
		},
		{
			name:   "wait fails",
			mutate: func(s, _ *stubConn) { s.waitErr = errors.New("conn closed") },
			want:   "wait for the notification: conn closed",
		},
		{
			name:   "UNLISTEN fails",
			mutate: func(s, _ *stubConn) { s.execErrs = map[string]error{"UNLISTEN": errors.New("busy")} },
			want:   "UNLISTEN: busy",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			session := healthySession()
			notifier := &stubConn{notify: session.notify}
			tt.mutate(session, notifier)
			err := CheckSession(t.Context(), session, notifier)
			var pe *PoolerError
			if !errors.As(err, &pe) || !strings.Contains(pe.Err.Error(), tt.want) {
				t.Fatalf("got %v, want a PoolerError with %q", err, tt.want)
			}
			for _, name := range []string{"MUSTER_DATABASE_SESSION_URL", "MUSTER_DATABASE_SESSION_HOST",
				"MUSTER_DATABASE_SESSION_PORT", "transaction pooler", "does not keep session state"} {
				if !strings.Contains(err.Error(), name) {
					t.Errorf("the error %q does not name %s", err, name)
				}
			}
			if !errors.Is(errors.Unwrap(err), pe.Err) {
				t.Error("Unwrap does not return the cause")
			}
		})
	}
}

func TestEncryptedAndReport(t *testing.T) {
	tests := []struct {
		row       stubRow
		want      bool
		wantLevel string
		wantErr   bool
	}{
		{row: stubRow{values: []any{true}}, want: true, wantLevel: "INFO"},
		{row: stubRow{values: []any{false}}, want: false, wantLevel: "WARN"},
		{row: stubRow{err: pgx.ErrNoRows}, want: false, wantLevel: "WARN"},
		{row: stubRow{err: errors.New("denied")}, wantErr: true},
	}
	for _, tt := range tests {
		q := &stubConn{rows: map[string]stubRow{"SELECT ssl FROM pg_stat_ssl": tt.row}}
		got, err := Encrypted(t.Context(), q)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("Encrypted = %v, %v; want %v (error %v)", got, err, tt.want, tt.wantErr)
		}
		if tt.wantErr {
			continue
		}
		var out bytes.Buffer
		ReportSecurity(t.Context(), logging.New(&out, logging.LevelInfo), ConnectionSession, "prefer", got)
		var line map[string]any
		if err := json.Unmarshal(out.Bytes(), &line); err != nil {
			t.Fatal(err)
		}
		if line["event"] != "database_connection_security" || line["level"] != tt.wantLevel ||
			line["connection"] != "session" || line["sslmode"] != "prefer" || line["encrypted"] != got {
			t.Errorf("line %v", line)
		}
	}
}

func TestCheckSchema(t *testing.T) {
	tests := []struct {
		name      string
		version   uint
		dirty     bool
		migrating bool
		want      string
		wantEvent string
	}{
		{name: "current", version: 1},
		{name: "older while migrating", version: 0, migrating: true},
		{
			name: "newer", version: 999, migrating: true, wantEvent: "schema_too_new",
			want: "database schema version 999 is newer than this binary knows (1)",
		},
		{
			name: "older without migrating", version: 0, wantEvent: "schema_too_old",
			want: "database schema version 0 is older than this binary needs (1): run muster migrate or set MUSTER_MIGRATE_ON_START=true",
		},
		{
			name: "dirty", version: 1, dirty: true, migrating: true, wantEvent: "schema_dirty",
			want: "the database schema is dirty at version 1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			err := checkSchema(t.Context(), logging.New(&out, logging.LevelInfo), tt.version, tt.dirty, 1, tt.migrating)
			if tt.want == "" {
				if err != nil || out.Len() > 0 {
					t.Errorf("got %v, logged %q", err, out.String())
				}
				return
			}
			var se *SchemaError
			if !errors.As(err, &se) || !strings.HasPrefix(err.Error(), tt.want) || se.Database != tt.version || se.Known != 1 {
				t.Fatalf("got %v, want a SchemaError %q", err, tt.want)
			}
			var line map[string]any
			if err := json.Unmarshal(out.Bytes(), &line); err != nil {
				t.Fatal(err)
			}
			if line["event"] != tt.wantEvent || line["level"] != "ERROR" || line["database_version"] != float64(tt.version) {
				t.Errorf("logged %v", line)
			}
		})
	}
}

// TestMigrationsContiguous: the embedded migrations are numbered 1 to N without a gap or a duplicate, each with an up
// and a down file, so that a story merged out of order fails here until it renumbers its migration.
func TestMigrationsContiguous(t *testing.T) {
	entries, err := fs.ReadDir(migrationFiles, migrationsDir)
	if err != nil {
		t.Fatal(err)
	}
	names := map[int]string{}
	files := map[int]int{}
	for _, e := range entries {
		number, rest, ok := strings.Cut(e.Name(), "_")
		v, err := strconv.Atoi(number)
		if !ok || err != nil || len(number) != 4 {
			t.Errorf("%s: not NNNN_<name>.{up,down}.sql", e.Name())
			continue
		}
		name := strings.TrimSuffix(strings.TrimSuffix(rest, ".up.sql"), ".down.sql")
		if other, seen := names[v]; seen && other != name {
			t.Errorf("migration %04d is used twice: %s and %s", v, other, name)
		}
		names[v] = name
		files[v]++
	}
	for v := 1; v <= len(names); v++ {
		if files[v] != 2 {
			t.Errorf("migration %04d has %d files, want an up and a down one", v, files[v])
		}
	}
	if known, err := KnownVersion(); err != nil || int(known) != len(names) {
		t.Errorf("the newest migration is %d, but there are %d: the numbers have a gap (%v)", known, len(names), err)
	}
}

func TestKnownVersion(t *testing.T) {
	v, err := KnownVersion()
	if err != nil || v != 97 {
		t.Errorf("KnownVersion = %d, %v; want 97", v, err)
	}
	fsys := fstest.MapFS{
		"m/0001_init.up.sql":   {Data: []byte("SELECT 1;")},
		"m/0001_init.down.sql": {Data: []byte("SELECT 1;")},
		"m/0002_more.up.sql":   {Data: []byte("SELECT 1;")},
		"m/0010_last.up.sql":   {Data: []byte("SELECT 1;")},
	}
	if v, err := newestVersion(fsys, "m"); err != nil || v != 10 {
		t.Errorf("newestVersion = %d, %v; want 10", v, err)
	}
	if _, err := newestVersion(fstest.MapFS{"m/README": {}}, "m"); err == nil {
		t.Error("a directory without migrations has a version")
	}
	if _, err := newestVersion(fsys, "missing"); err == nil {
		t.Error("a missing directory has a version")
	}
}

// unreachable is a database address where nothing listens.
var unreachable = config.Database{URL: "postgres://muster:pw@127.0.0.1:1/muster?sslmode=disable&connect_timeout=1",
	SSLMode: "disable"}

func TestOpenErrors(t *testing.T) {
	if _, err := Open(t.Context(), config.Database{URL: "postgres://h:notaport/db"}, unreachable); err == nil ||
		!strings.Contains(err.Error(), "the main database connection") {
		t.Errorf("a bad main URL: %v", err)
	}
	if _, err := Open(t.Context(), unreachable, config.Database{URL: "postgres://h:notaport/db"}); err == nil ||
		!strings.Contains(err.Error(), "the session database connection") {
		t.Errorf("a bad session URL: %v", err)
	}
}

// TestPoolSize: the main pool opens max(MinPoolConns, CPUs) connections unless its URL sets pool_max_conns.
func TestPoolSize(t *testing.T) {
	if defaultMaxConns(4) != 10 || defaultMaxConns(16) != 16 || defaultMaxConns(0) != 10 {
		t.Errorf("defaults %d %d %d", defaultMaxConns(4), defaultMaxConns(16), defaultMaxConns(0))
	}
	for url, want := range map[string]int32{
		"postgres://muster@127.0.0.1:5432/muster?sslmode=disable":                  defaultMaxConns(runtime.NumCPU()),
		"postgres://muster@127.0.0.1:5432/muster?sslmode=disable&pool_max_conns=3": 3,
	} {
		d, err := Open(t.Context(), config.Database{URL: logging.Secret(url)}, unreachable)
		if err != nil {
			t.Fatal(err)
		}
		if got := d.Pool.Config().MaxConns; got != want {
			t.Errorf("%s: %d connections, want %d", url, got, want)
		}
		d.Close()
	}
}

// TestSessionWithoutPoolSettings: the pool_* parameters of a session URL never reach PostgreSQL, which refuses the
// connection over them, while the main pool still takes its size from its own URL. A percent-encoded key, which the
// configuration leaves in a derived URL, is removed here too.
func TestSessionWithoutPoolSettings(t *testing.T) {
	const (
		pooled = "postgres://muster@127.0.0.1:1/muster?sslmode=disable&application_name=muster" +
			"&pool_max_conns=5&pool_max_conn_lifetime=1h"
		encoded = "postgres://muster@127.0.0.1:1/muster?sslmode=disable&pool%5Fmax_conns=5"
	)
	db := config.Database{URL: pooled}
	d, err := Open(t.Context(), db, db)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for name := range d.sessionConfig.RuntimeParams {
		if strings.HasPrefix(name, "pool_") {
			t.Errorf("the session connection sends %s", name)
		}
	}
	if d.sessionConfig.RuntimeParams["application_name"] != "muster" {
		t.Errorf("run-time parameters %v, want application_name kept", d.sessionConfig.RuntimeParams)
	}
	if got := d.Pool.Config().MaxConns; got != 5 {
		t.Errorf("the main pool has %d connections, want 5", got)
	}
	for _, u := range []string{pooled, encoded} {
		parsed, err := pgx.ParseConfig(u)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := parsed.RuntimeParams["pool_max_conns"]; !ok {
			t.Errorf("pgx no longer keeps pool_max_conns of %s as a run-time parameter; this test proves nothing", u)
		}
	}
	e, err := Open(t.Context(), unreachable, config.Database{URL: encoded})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if _, ok := e.sessionConfig.RuntimeParams["pool_max_conns"]; ok {
		t.Error("the session connection sends the percent-encoded pool_max_conns")
	}
}

// TestIgnoresPGEnvironment sets the PG* variables pgx reads, class by class: none may change the connections, which
// come only from the URL (ADR-0010).
func TestIgnoresPGEnvironment(t *testing.T) {
	const (
		verifyFull = "postgres://muster@127.0.0.1:5432/muster?sslmode=verify-full"
		plain      = "postgres://muster@127.0.0.1:5432/muster?sslmode=disable"
	)
	tests := []struct {
		name string
		env  []string // name, value, name, value, …
		url  string
		ok   func(c *pgx.ConnConfig) bool
	}{
		{"root certificate", []string{"PGSSLROOTCERT", "/nonexistent/ca.pem"}, verifyFull,
			func(c *pgx.ConnConfig) bool { return c.TLSConfig != nil && c.TLSConfig.RootCAs == nil }},
		{"client certificate", []string{"PGSSLCERT", "/nonexistent/client.pem", "PGSSLKEY", "/nonexistent/client.key",
			"PGSSLPASSWORD", "from-the-environment"}, verifyFull,
			func(c *pgx.ConnConfig) bool { return c.TLSConfig != nil && len(c.TLSConfig.Certificates) == 0 }},
		{"TLS mode", []string{"PGSSLMODE", "disable"}, "postgres://muster@127.0.0.1:5432/muster",
			func(c *pgx.ConnConfig) bool { return c.TLSConfig != nil }},
		{"TLS negotiation and SNI", []string{"PGSSLNEGOTIATION", "direct", "PGSSLSNI", "0"},
			"postgres://muster@db.example.org:5432/muster?sslmode=require",
			func(c *pgx.ConnConfig) bool {
				return c.SSLNegotiation == "" && c.TLSConfig != nil && c.TLSConfig.ServerName == "db.example.org"
			}},
		{"runtime parameters", []string{"PGOPTIONS", "-c search_path=evil", "PGTZ", "Antarctica/Troll"}, plain,
			func(c *pgx.ConnConfig) bool {
				_, options := c.RuntimeParams["options"]
				_, timezone := c.RuntimeParams["timezone"]
				return !options && !timezone
			}},
		{"target session attributes", []string{"PGTARGETSESSIONATTRS", "read-only"}, plain,
			func(c *pgx.ConnConfig) bool { return c.ValidateConnect == nil }},
		{"service", []string{"PGSERVICE", "missing", "PGSERVICEFILE", "/nonexistent/pg_service.conf"}, plain,
			func(*pgx.ConnConfig) bool { return true }},
		{"address and names", []string{"PGHOST", "elsewhere", "PGPORT", "6543", "PGUSER", "other", "PGDATABASE",
			"other"}, "postgres://muster@127.0.0.1/muster?sslmode=disable",
			func(c *pgx.ConnConfig) bool {
				return c.Host == "127.0.0.1" && c.Port == 5432 && c.User == "muster" && c.Database == "muster"
			}},
		{"protocol versions", []string{"PGMINPROTOCOLVERSION", "3.2", "PGMAXPROTOCOLVERSION", "3.2"}, plain,
			func(c *pgx.ConnConfig) bool { return c.MinProtocolVersion == "3.0" && c.MaxProtocolVersion == "3.0" }},
		{"authentication", []string{"PGCHANNELBINDING", "require", "PGREQUIREAUTH", "scram-sha-256"}, plain,
			func(c *pgx.ConnConfig) bool { return c.ChannelBinding == "prefer" && c.RequireAuth == "" }},
		{"password", []string{"PGPASSWORD", "from-the-environment", "PGPASSFILE", "/nonexistent"}, plain,
			func(c *pgx.ConnConfig) bool { return c.Password == "" }},
		{"application name and connect timeout", []string{"PGAPPNAME", "other", "PGCONNECT_TIMEOUT", "99"}, plain,
			func(c *pgx.ConnConfig) bool {
				return c.RuntimeParams["application_name"] == "" && c.ConnectTimeout == connectTimeout
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir()) // no ~/.postgresql or ~/.pgpass of whoever runs the tests
			for i := 0; i < len(tt.env); i += 2 {
				t.Setenv(tt.env[i], tt.env[i+1])
			}
			t.Setenv("PGNOTREADBYPGX", "x")
			db := config.Database{URL: logging.Secret(tt.url)}
			d, err := Open(t.Context(), db, db)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if !tt.ok(d.Pool.Config().ConnConfig) || !tt.ok(d.sessionConfig) {
				t.Errorf("%v changed the connections", tt.env)
			}
			for _, kv := range os.Environ() {
				if strings.HasPrefix(kv, "PG") {
					t.Errorf("%s is still in the environment", kv)
				}
			}
		})
	}
}

// TestOnlyFromURL: the settings of the URL apply, the password file ~/.pgpass does not.
func TestOnlyFromURL(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pgpass := []byte("*:*:*:*:from-the-password-file\n")
	if err := os.WriteFile(filepath.Join(home, ".pgpass"), pgpass, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	srv.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}),
		0o600); err != nil {
		t.Fatal(err)
	}
	noPassword := config.Database{URL: "postgres://muster@127.0.0.1:5432/muster?sslmode=disable"}
	d, err := Open(t.Context(), noPassword, config.Database{URL: logging.Secret(
		"postgres://muster:pw@127.0.0.1:5432/muster?sslmode=verify-full&connect_timeout=3&application_name=muster" +
			"&sslrootcert=" + url.QueryEscape(ca) + "&options=-c%20statement_timeout%3D5s" +
			"&target_session_attrs=read-write")})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	main := d.Pool.Config().ConnConfig
	if main.Password != "" || main.ConnectTimeout != connectTimeout || main.RuntimeParams["application_name"] != "" {
		t.Errorf("main connection: password %q, connect timeout %v, application name %q", main.Password,
			main.ConnectTimeout, main.RuntimeParams["application_name"])
	}
	s := d.sessionConfig
	if s.Password != "pw" || s.ConnectTimeout != 3*time.Second || s.RuntimeParams["application_name"] != "muster" {
		t.Errorf("session connection: password %q, connect timeout %v, application name %q", s.Password,
			s.ConnectTimeout, s.RuntimeParams["application_name"])
	}
	if s.TLSConfig == nil || s.TLSConfig.RootCAs == nil || s.RuntimeParams["options"] != "-c statement_timeout=5s" ||
		s.ValidateConnect == nil {
		t.Errorf("session connection: the URL's sslrootcert, options or target_session_attrs do not apply")
	}
	c := d.sessionConfig.Copy()
	onlyFromURL(c, "postgres://%zz")
	if c.Password != "pw" {
		t.Error("an unparsable URL changed the settings")
	}
}

func TestUnreachable(t *testing.T) {
	d, err := Open(t.Context(), unreachable, unreachable)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	log := logging.New(io.Discard, logging.LevelInfo)
	checks := []struct {
		name string
		err  error
		want string
	}{
		{"Ping", d.Ping(t.Context()), "the database does not answer"},
		{"Check", d.Check(t.Context(), log), "connect to the database (main connection)"},
		{"Migrate", d.Migrate(t.Context(), log), "connect to the database (session connection)"},
		{"CheckSchema", d.CheckSchema(t.Context(), log), "read the schema version"},
	}
	for _, c := range checks {
		if c.err == nil || !strings.HasPrefix(c.err.Error(), c.want) {
			t.Errorf("%s = %v, want %q", c.name, c.err, c.want)
		} else if strings.Contains(c.err.Error(), ":pw@") {
			t.Errorf("%s returned the password: %v", c.name, c.err)
		}
	}
}

func TestPoolMetrics(t *testing.T) {
	d, err := Open(t.Context(), unreachable, unreachable)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.RegisterMetrics()
	d.RegisterMetrics()
	rec := httptest.NewRecorder()
	metrics.Handler(nil).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		`muster_db_pool_connections{state="acquired"} 0`,
		`muster_db_pool_connections{state="idle"} 0`,
		`muster_db_pool_connections{state="constructing"} 0`,
		`muster_db_pool_acquires_total 0`,
		`muster_db_pool_acquire_wait_seconds_total 0`,
	} {
		if !strings.Contains(body, want+"\n") {
			t.Errorf("the exposition lacks %s", want)
		}
	}
	if !strings.Contains(body, "muster_db_pool_max_connections ") {
		t.Error("the exposition lacks muster_db_pool_max_connections")
	}
	metricsPool.Store(nil)
	rec = httptest.NewRecorder()
	metrics.Handler(nil).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
	if !strings.Contains(rec.Body.String(), "muster_db_pool_max_connections 0\n") {
		t.Error("without a pool the metrics are not 0")
	}
}

// fakeDB is a DB over stubs: a healthy PostgreSQL 17 without TLS, with the schema at version 1.
func fakeDB() (*DB, *stubConn, *stubConn) {
	pool := healthySession()
	pool.rows["SHOW server_version_num"] = stubRow{values: []any{"170006"}}
	pool.rows["SELECT ssl FROM pg_stat_ssl"] = stubRow{values: []any{true}}
	pool.rows["SELECT to_regclass"] = stubRow{values: []any{true}}
	pool.rows["SELECT version, dirty"] = stubRow{values: []any{int64(1), false}}
	session := healthySession()
	session.notify = pool.notify
	session.rows["SHOW server_version_num"] = stubRow{values: []any{"170006"}}
	session.rows["SELECT ssl FROM pg_stat_ssl"] = stubRow{values: []any{false}}
	session.rows["SELECT pg_advisory_unlock"] = stubRow{values: []any{true}}
	d := &DB{
		main:    config.Database{SSLMode: "require"},
		session: config.Database{SSLMode: "prefer"},
		pool:    pool,
		connect: func(context.Context) (conn, error) { return session, nil },
		real:    &steppingClock{now: time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC), step: 250 * time.Millisecond},
	}
	return d, pool, session
}

// steppingClock moves forward by step at every reading, so that a duration between two readings is step.
type steppingClock struct {
	now  time.Time
	step time.Duration
}

func (c *steppingClock) Now() time.Time {
	t := c.now
	c.now = c.now.Add(c.step)
	return t
}

func decode(t *testing.T, out *bytes.Buffer) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for line := range strings.Lines(out.String()) {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		lines = append(lines, m)
	}
	return lines
}

func TestCheck(t *testing.T) {
	d, _, session := fakeDB()
	var out bytes.Buffer
	if err := d.Check(t.Context(), logging.New(&out, logging.LevelInfo)); err != nil {
		t.Fatal(err)
	}
	if !session.closed {
		t.Error("the session connection was not closed")
	}
	lines := decode(t, &out)
	if len(lines) != 2 {
		t.Fatalf("logged %s", out.String())
	}
	if lines[0]["connection"] != "main" || lines[0]["level"] != "INFO" || lines[0]["sslmode"] != "require" ||
		lines[1]["connection"] != "session" || lines[1]["level"] != "WARN" || lines[1]["sslmode"] != "prefer" {
		t.Errorf("logged %v", lines)
	}
}

func TestCheckFailures(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(d *DB, pool, session *stubConn)
		want   string
	}{
		{
			name: "old main",
			mutate: func(_ *DB, pool, _ *stubConn) {
				pool.rows["SHOW server_version_num"] = stubRow{values: []any{"130004"}}
			},
			want: "PostgreSQL 13.x is not supported",
		},
		{
			name: "no session",
			mutate: func(d *DB, _, _ *stubConn) {
				d.connect = func(context.Context) (conn, error) {
					return nil, errors.New("connect to the database (session connection): refused")
				}
			},
			want: "connect to the database (session connection): refused",
		},
		{
			name: "old session",
			mutate: func(_ *DB, _, session *stubConn) {
				session.rows["SHOW server_version_num"] = stubRow{values: []any{"120004"}}
			},
			want: "PostgreSQL 12.x is not supported",
		},
		{
			name: "pooler",
			mutate: func(_ *DB, _, session *stubConn) {
				session.execErrs = map[string]error{"LISTEN": errors.New("unsupported")}
			},
			want: "the session connection does not keep session state",
		},
		{
			name: "TLS state",
			mutate: func(_ *DB, pool, _ *stubConn) {
				pool.rows["SELECT ssl FROM pg_stat_ssl"] = stubRow{err: errors.New("denied")}
			},
			want: "read the TLS state of the main database connection: denied",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, pool, session := fakeDB()
			tt.mutate(d, pool, session)
			err := d.Check(t.Context(), logging.New(io.Discard, logging.LevelInfo))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want %q", err, tt.want)
			}
		})
	}
}

func TestSchemaVersion(t *testing.T) {
	tests := []struct {
		name      string
		rows      map[string]stubRow
		want      uint
		wantDirty bool
		wantErr   string
	}{
		{name: "current", rows: map[string]stubRow{}, want: 1},
		{name: "no table", rows: map[string]stubRow{"SELECT to_regclass": {values: []any{false}}}},
		{name: "empty table", rows: map[string]stubRow{"SELECT version, dirty": {err: pgx.ErrNoRows}}},
		{
			name: "dirty", rows: map[string]stubRow{"SELECT version, dirty": {values: []any{int64(2), true}}},
			want: 2, wantDirty: true,
		},
		{name: "nil version", rows: map[string]stubRow{"SELECT version, dirty": {values: []any{int64(-1), false}}}},
		{
			name: "table error", rows: map[string]stubRow{"SELECT to_regclass": {err: errors.New("x")}},
			wantErr: "read the schema version: x",
		},
		{
			name: "row error", rows: map[string]stubRow{"SELECT version, dirty": {err: errors.New("y")}},
			wantErr: "read the schema version: y",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, pool, _ := fakeDB()
			for k, v := range tt.rows {
				pool.rows[k] = v
			}
			v, dirty, err := SchemaVersion(t.Context(), d.pool)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Errorf("got %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || v != tt.want || dirty != tt.wantDirty {
				t.Errorf("got %d, %v, %v; want %d, %v", v, dirty, err, tt.want, tt.wantDirty)
			}
		})
	}
	d, pool, _ := fakeDB()
	pool.rows["SELECT version, dirty"] = stubRow{values: []any{int64(98), false}}
	var out bytes.Buffer
	err := d.CheckSchema(t.Context(), logging.New(&out, logging.LevelInfo))
	if err == nil || !strings.Contains(err.Error(), "database schema version 98 is newer than this binary knows (97)") ||
		!strings.Contains(out.String(), `"event":"schema_too_new"`) {
		t.Errorf("CheckSchema on version 98: %v, logged %s", err, out.String())
	}
}

type fakeMigrator struct {
	versions []uint // the version before and after Up; 0 is no version
	dirty    bool
	upErr    error
	verErr   error
	calls    int
	ups      int
	closed   bool
}

func (m *fakeMigrator) Version() (uint, bool, error) {
	defer func() { m.calls++ }()
	if m.verErr != nil {
		return 0, false, m.verErr
	}
	v := m.versions[min(m.calls, len(m.versions)-1)]
	if v == 0 {
		return 0, false, migrate.ErrNilVersion
	}
	return v, m.dirty, nil
}

func (m *fakeMigrator) Up() error {
	m.ups++
	return m.upErr
}

func (m *fakeMigrator) Close() (error, error) {
	m.closed = true
	return nil, nil
}

func TestMigrate(t *testing.T) {
	tests := []struct {
		name     string
		m        *fakeMigrator
		wantErr  string
		wantLine string
		wantUps  int
	}{
		{name: "new database", m: &fakeMigrator{versions: []uint{0, 2}}, wantUps: 1,
			wantLine: `"event":"migrations_applied","from":0,"to":2`},
		{name: "current", m: &fakeMigrator{versions: []uint{2, 2}, upErr: migrate.ErrNoChange}, wantUps: 1,
			wantLine: `"event":"migrations_current","version":2`},
		{name: "newer", m: &fakeMigrator{versions: []uint{999}},
			wantErr: "database schema version 999 is newer than this binary knows (97)", wantLine: `"event":"schema_too_new"`},
		{name: "dirty", m: &fakeMigrator{versions: []uint{1}, dirty: true},
			wantErr: "the database schema is dirty at version 1", wantLine: `"event":"schema_dirty"`},
		{name: "up fails", m: &fakeMigrator{versions: []uint{0}, upErr: errors.New("syntax error")}, wantUps: 1,
			wantErr: "apply the migrations from version 0: syntax error"},
		{name: "version fails", m: &fakeMigrator{verErr: errors.New("gone")}, wantErr: "read the schema version: gone"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, session := fakeDB()
			session.rows["SELECT current_schema()"] = stubRow{values: []any{"public", []string{"alerts"}}}
			d.newMigrator = func(context.Context, *logging.Logger, conn) (migrator, error) { return tt.m, nil }
			var out bytes.Buffer
			err := d.Migrate(t.Context(), logging.New(&out, logging.LevelInfo))
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.HasPrefix(err.Error(), tt.wantErr)) {
				t.Errorf("got %v, want %q", err, tt.wantErr)
			}
			if !strings.Contains(out.String(), tt.wantLine) {
				t.Errorf("logged %s, want %s", out.String(), tt.wantLine)
			}
			if tt.m.ups != tt.wantUps || !tt.m.closed || !session.closed {
				t.Errorf("ups %d, migrator closed %v, session closed %v", tt.m.ups, tt.m.closed, session.closed)
			}
			want := []string{"SELECT pg_advisory_lock($1)", "SELECT pg_advisory_unlock($1)"}
			if strings.Contains(tt.wantLine, "migrations_applied") {
				want = slices.Insert(want, 1, `ANALYZE (SKIP_LOCKED) "public"."alerts"`)
			}
			if strings.Join(session.execs, "|") != strings.Join(want, "|") {
				t.Errorf("statements %q, want %q", session.execs, want)
			}
		})
	}
}

// TestMigrateAnalyze: once migrations were applied, from no version too, ANALYZE names every table listed in the
// current schema, quoted and qualified, under the migration lock, and logs schema_analyzed with the time on the real
// clock; a schema already current analyzes nothing. A failed listing or ANALYZE is a warning and Migrate succeeds.
func TestMigrateAnalyze(t *testing.T) {
	listed := stubRow{values: []any{"muster", []string{"alerts", `odd"name`, "stored_snapshots"}}}
	const analyze = `ANALYZE (SKIP_LOCKED) "muster"."alerts", "muster"."odd""name", "muster"."stored_snapshots"`
	tests := []struct {
		name      string
		versions  []uint
		upErr     error
		list      stubRow
		analyzeEr error
		wantExecs []string
		wantLine  string
		notLogged string
	}{
		{name: "new database", versions: []uint{0, 56}, list: listed, wantExecs: []string{analyze},
			wantLine: `"level":"INFO","event":"schema_analyzed","tables":3,"duration_ms":250`},
		{name: "upgrade", versions: []uint{55, 56}, list: listed, wantExecs: []string{analyze},
			wantLine: `"level":"INFO","event":"schema_analyzed","tables":3,"duration_ms":250`},
		{name: "current", versions: []uint{56, 56}, upErr: migrate.ErrNoChange, list: listed,
			wantLine: `"event":"migrations_current"`, notLogged: `"event":"schema_analy`},
		{name: "no tables", versions: []uint{0, 56}, list: stubRow{values: []any{"muster", []string{}}},
			wantLine: `"event":"migrations_applied"`, notLogged: `"event":"schema_analy`},
		{name: "listing fails", versions: []uint{0, 56}, list: stubRow{err: errors.New("permission denied")},
			wantLine: `"level":"WARN","event":"schema_analyze_failed","tables":0,` +
				`"error":"list the tables of the schema: permission denied"`, notLogged: `"event":"schema_analyzed"`},
		{name: "analyze fails", versions: []uint{0, 56}, list: listed, analyzeEr: errors.New("canceling statement"),
			wantExecs: []string{analyze},
			wantLine:  `"level":"WARN","event":"schema_analyze_failed","tables":3,"error":"canceling statement"`,
			notLogged: `"event":"schema_analyzed"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, session := fakeDB()
			session.rows["SELECT current_schema()"] = tt.list
			if tt.analyzeEr != nil {
				session.execErrs = map[string]error{"ANALYZE": tt.analyzeEr}
			}
			m := &fakeMigrator{versions: tt.versions, upErr: tt.upErr}
			d.newMigrator = func(context.Context, *logging.Logger, conn) (migrator, error) { return m, nil }
			var out bytes.Buffer
			if err := d.Migrate(t.Context(), logging.New(&out, logging.LevelInfo)); err != nil {
				t.Fatalf("Migrate: %v", err)
			}
			if !strings.Contains(out.String(), tt.wantLine) {
				t.Errorf("logged %s, want %s", out.String(), tt.wantLine)
			}
			if tt.notLogged != "" && strings.Contains(out.String(), tt.notLogged) {
				t.Errorf("logged %s, want no %s", out.String(), tt.notLogged)
			}
			want := slices.Concat([]string{"SELECT pg_advisory_lock($1)"}, tt.wantExecs,
				[]string{"SELECT pg_advisory_unlock($1)"})
			if !slices.Equal(session.execs, want) {
				t.Errorf("statements %q, want %q", session.execs, want)
			}
		})
	}
}

func TestMigrationLock(t *testing.T) {
	d, _, session := fakeDB()
	session.execErrs = map[string]error{"SELECT pg_advisory_lock": errors.New("timeout")}
	ran := false
	err := d.WithMigrationLock(t.Context(), func(context.Context) error { ran = true; return nil })
	if err == nil || err.Error() != "take the migration lock: timeout" || ran {
		t.Errorf("a lock that fails: %v, ran %v", err, ran)
	}

	d, _, session = fakeDB()
	session.execErrs = map[string]error{"SELECT pg_advisory_unlock": errors.New("closed")}
	if err := d.WithMigrationLock(t.Context(), func(context.Context) error { return nil }); err == nil ||
		err.Error() != "release the migration lock: closed" {
		t.Errorf("an unlock that fails: %v", err)
	}
	failed := errors.New("failed inside")
	if err := d.WithMigrationLock(t.Context(), func(context.Context) error { return failed }); !errors.Is(err, failed) {
		t.Errorf("the error of f is lost: %v", err)
	}

	d.newMigrator = func(context.Context, *logging.Logger, conn) (migrator, error) {
		return nil, errors.New("prepare the migrations: no")
	}
	if err := d.Migrate(t.Context(), logging.New(io.Discard, logging.LevelInfo)); err == nil ||
		err.Error() != "prepare the migrations: no" {
		t.Errorf("a migrator that fails: %v", err)
	}
}

func TestDriver(t *testing.T) {
	c := &stubConn{rows: map[string]stubRow{"SELECT version, dirty": {err: pgx.ErrNoRows}}}
	m, err := newMigrate(t.Context(), logging.New(io.Discard, logging.LevelInfo), c)
	if err != nil {
		t.Fatal(err)
	}
	if v, dirty, err := version(m); v != 0 || dirty || err != nil {
		t.Errorf("version of an empty database: %d, %v, %v", v, dirty, err)
	}
	if err := m.Up(); err != nil {
		t.Fatalf("Up: %v", err)
	}
	_, _ = m.Close()
	if len(c.execs) != 292 || !strings.HasPrefix(c.execs[0], "CREATE TABLE IF NOT EXISTS schema_migrations") ||
		c.execs[1] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (1, true)" ||
		!strings.Contains(c.execs[2], "CREATE EXTENSION IF NOT EXISTS pg_trgm") ||
		c.execs[3] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (1, false)" ||
		c.execs[4] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (2, true)" ||
		!strings.Contains(c.execs[5], "ADD COLUMN replayed_at") ||
		c.execs[6] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (2, false)" ||
		c.execs[7] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (3, true)" ||
		!strings.Contains(c.execs[8], "ON DELETE SET NULL") ||
		c.execs[9] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (3, false)" ||
		c.execs[10] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (4, true)" ||
		!strings.Contains(c.execs[11], "CREATE INDEX thread_replies_pending_idx") ||
		c.execs[12] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (4, false)" ||
		c.execs[13] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (5, true)" ||
		!strings.Contains(c.execs[14], "ALTER TABLE webhook_events ADD COLUMN received_at") ||
		c.execs[15] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (5, false)" ||
		c.execs[16] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (6, true)" ||
		!strings.Contains(c.execs[17], "UPDATE deliveries SET published_at = NULL") ||
		c.execs[18] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (6, false)" ||
		c.execs[19] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (7, true)" ||
		!strings.Contains(c.execs[20], "UPDATE alert_groups g") ||
		c.execs[21] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (7, false)" ||
		c.execs[22] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (8, true)" ||
		!strings.Contains(c.execs[23], "ADD COLUMN bridge_base_url") ||
		c.execs[24] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (8, false)" ||
		c.execs[25] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (9, true)" ||
		!strings.Contains(c.execs[26], "ADD COLUMN bridge_channel_id") ||
		c.execs[27] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (9, false)" ||
		c.execs[28] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (10, true)" ||
		!strings.Contains(c.execs[29], "ADD COLUMN actual_status") ||
		c.execs[30] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (10, false)" ||
		c.execs[31] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (11, true)" ||
		!strings.Contains(c.execs[32], "CREATE TABLE bridge_events_seen") ||
		c.execs[33] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (11, false)" ||
		c.execs[34] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (12, true)" ||
		!strings.Contains(c.execs[35], "CREATE UNIQUE INDEX account_link_requests_bridge_token_key") ||
		c.execs[36] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (12, false)" ||
		c.execs[37] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (13, true)" ||
		!strings.Contains(c.execs[38], "CREATE TABLE request_log") ||
		c.execs[39] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (13, false)" ||
		c.execs[40] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (14, true)" ||
		!strings.Contains(c.execs[41], "CREATE INDEX alerts_org_last_seen_idx") ||
		c.execs[42] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (14, false)" ||
		c.execs[43] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (15, true)" ||
		!strings.Contains(c.execs[44], "ADD COLUMN workday_start") ||
		c.execs[45] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (15, false)" ||
		c.execs[46] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (16, true)" ||
		!strings.Contains(c.execs[47], "ADD COLUMN slack_event_mode") ||
		c.execs[48] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (16, false)" ||
		c.execs[49] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (17, true)" ||
		!strings.Contains(c.execs[50], "ADD COLUMN slack_channel_id") ||
		c.execs[51] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (17, false)" ||
		c.execs[52] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (18, true)" ||
		!strings.Contains(c.execs[53], "CREATE INDEX account_link_requests_slack_target_idx") ||
		c.execs[54] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (18, false)" ||
		c.execs[55] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (19, true)" ||
		!strings.Contains(c.execs[56], "VALIDATE CONSTRAINT request_log_answer_check") ||
		c.execs[57] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (19, false)" ||
		c.execs[58] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (20, true)" ||
		!strings.Contains(c.execs[59], "ADD COLUMN groups_claim_seen_at") ||
		c.execs[60] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (20, false)" ||
		c.execs[61] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (21, true)" ||
		!strings.Contains(c.execs[62], "CREATE TABLE open_group_updates") ||
		c.execs[63] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (21, false)" ||
		c.execs[64] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (22, true)" ||
		!strings.Contains(c.execs[65], "CREATE TABLE teams") ||
		c.execs[66] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (22, false)" ||
		c.execs[67] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (23, true)" ||
		!strings.Contains(c.execs[68], "ADD COLUMN destination_id") ||
		c.execs[69] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (23, false)" ||
		c.execs[70] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (24, true)" ||
		!strings.Contains(c.execs[71], "CREATE TABLE alert_group_teams") ||
		c.execs[72] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (24, false)" ||
		c.execs[73] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (25, true)" ||
		!strings.Contains(c.execs[74], "CREATE TABLE schedules") ||
		c.execs[75] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (25, false)" ||
		c.execs[76] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (26, true)" ||
		!strings.Contains(c.execs[77], "CREATE TABLE ical_feeds") ||
		c.execs[78] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (26, false)" ||
		c.execs[79] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (27, true)" ||
		!strings.Contains(c.execs[80], "ADD COLUMN team_id") ||
		c.execs[81] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (27, false)" ||
		c.execs[82] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (28, true)" ||
		!strings.Contains(c.execs[83], "ADD COLUMN gap_alert") ||
		c.execs[84] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (28, false)" ||
		c.execs[85] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (29, true)" ||
		!strings.Contains(c.execs[86], "ADD COLUMN message_labels") ||
		c.execs[87] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (29, false)" ||
		c.execs[88] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (30, true)" ||
		!strings.Contains(c.execs[89], "CREATE TABLE team_idp_entries") ||
		c.execs[90] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (30, false)" ||
		c.execs[91] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (31, true)" ||
		!strings.Contains(c.execs[92], "open_group_updates_kind_v5_check") ||
		c.execs[93] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (31, false)" ||
		c.execs[94] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (32, true)" ||
		!strings.Contains(c.execs[95], "CREATE TABLE team_destinations") ||
		c.execs[96] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (32, false)" ||
		c.execs[97] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (33, true)" ||
		!strings.Contains(c.execs[98], "CREATE TABLE gateway_contacts") ||
		c.execs[99] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (33, false)" ||
		c.execs[100] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (34, true)" ||
		!strings.Contains(c.execs[101], "CREATE TABLE gateway_calls") ||
		c.execs[102] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (34, false)" ||
		c.execs[103] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (35, true)" ||
		!strings.Contains(c.execs[104], "ADD COLUMN action_data") ||
		c.execs[105] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (35, false)" ||
		c.execs[106] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (36, true)" ||
		!strings.Contains(c.execs[107], "ADD COLUMN gateway_broken_since") ||
		c.execs[108] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (36, false)" ||
		c.execs[109] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (37, true)" ||
		!strings.Contains(c.execs[110], "CREATE TABLE notification_rules") ||
		c.execs[111] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (37, false)" ||
		c.execs[112] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (38, true)" ||
		!strings.Contains(c.execs[113], "CREATE INDEX deliveries_due_v2_idx") ||
		c.execs[114] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (38, false)" ||
		c.execs[115] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (39, true)" ||
		!strings.Contains(c.execs[116], "open_group_updates_kind_v7_check") ||
		c.execs[117] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (39, false)" ||
		c.execs[118] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (40, true)" ||
		!strings.Contains(c.execs[119], "open_group_updates_kind_v8_check") ||
		c.execs[120] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (40, false)" ||
		c.execs[121] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (41, true)" ||
		!strings.Contains(c.execs[122], "open_group_updates_kind_v9_check") ||
		c.execs[123] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (41, false)" ||
		c.execs[124] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (42, true)" ||
		!strings.Contains(c.execs[125], "CREATE TABLE team_mentions") ||
		c.execs[126] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (42, false)" ||
		c.execs[127] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (43, true)" ||
		!strings.Contains(c.execs[128], "CREATE TABLE mention_entries") ||
		c.execs[129] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (43, false)" ||
		c.execs[130] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (44, true)" ||
		!strings.Contains(c.execs[131], "ADD COLUMN telegram_absent_user_ids") ||
		c.execs[132] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (44, false)" ||
		c.execs[133] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (45, true)" ||
		!strings.Contains(c.execs[134], "ADD COLUMN first_acknowledged_by_user_id") ||
		c.execs[135] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (45, false)" ||
		c.execs[136] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (46, true)" ||
		!strings.Contains(c.execs[137], "CREATE TABLE escalation_chains") ||
		c.execs[138] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (46, false)" ||
		c.execs[139] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (47, true)" ||
		!strings.Contains(c.execs[140], "CREATE TABLE escalation_runs") ||
		c.execs[141] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (47, false)" ||
		c.execs[142] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (48, true)" ||
		!strings.Contains(c.execs[143], "delivery_events_kind_v3_check") ||
		c.execs[144] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (48, false)" ||
		c.execs[145] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (49, true)" ||
		!strings.Contains(c.execs[146], "CREATE TABLE notification_rule_runs") ||
		c.execs[147] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (49, false)" ||
		c.execs[148] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (50, true)" ||
		!strings.Contains(c.execs[149], "CREATE TABLE alert_group_assignees") ||
		c.execs[150] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (50, false)" ||
		c.execs[151] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (51, true)" ||
		!strings.Contains(c.execs[152], "ADD COLUMN escalation_run_id") ||
		c.execs[153] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (51, false)" ||
		c.execs[154] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (52, true)" ||
		!strings.Contains(c.execs[155], "CREATE INDEX thread_replies_page_pending_idx") ||
		c.execs[156] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (52, false)" ||
		c.execs[157] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (53, true)" ||
		!strings.Contains(c.execs[158], "CREATE INDEX alert_groups_evaluated_idx") ||
		c.execs[159] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (53, false)" ||
		c.execs[160] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (54, true)" ||
		!strings.Contains(c.execs[161], "CREATE INDEX deliveries_alert_group_pending_idx") ||
		c.execs[162] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (54, false)" ||
		c.execs[163] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (55, true)" ||
		!strings.Contains(c.execs[164], "CREATE INDEX deliveries_retention_idx") ||
		c.execs[165] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (55, false)" ||
		c.execs[166] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (56, true)" ||
		!strings.Contains(c.execs[167], "ALTER TABLE integrations ADD COLUMN managed_by text") ||
		c.execs[168] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (56, false)" ||
		c.execs[169] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (57, true)" ||
		!strings.Contains(c.execs[170], "ALTER TABLE connections ADD COLUMN managed_by_version bigint") ||
		c.execs[171] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (57, false)" ||
		c.execs[172] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (58, true)" ||
		!strings.Contains(c.execs[173], "ALTER TABLE pages ADD COLUMN IF NOT EXISTS destination_types text[]") ||
		!strings.Contains(c.execs[173], "UPDATE pages p\nSET destination_types = x.types") ||
		c.execs[174] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (58, false)" ||
		c.execs[175] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (59, true)" ||
		!strings.Contains(c.execs[176], "ALTER TABLE routes\n    ADD COLUMN loud_events text[] NOT NULL") ||
		!strings.Contains(c.execs[176], "CONSTRAINT routes_loud_events_check CHECK") ||
		c.execs[177] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (59, false)" ||
		c.execs[178] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (60, true)" ||
		!strings.Contains(c.execs[179], "ALTER TABLE users\n    ADD COLUMN theme text NOT NULL DEFAULT 'system'") ||
		c.execs[180] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (60, false)" ||
		c.execs[181] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (61, true)" ||
		!strings.Contains(c.execs[182], "ALTER TABLE pages ADD COLUMN outside_working_hours boolean") ||
		c.execs[183] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (61, false)" ||
		c.execs[184] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (62, true)" ||
		!strings.Contains(c.execs[185], "ALTER TABLE routes ADD COLUMN message_layout jsonb") ||
		c.execs[186] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (62, false)" ||
		c.execs[187] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (63, true)" ||
		!strings.Contains(c.execs[188], "CREATE TABLE maintenance_windows") ||
		c.execs[189] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (63, false)" ||
		c.execs[190] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (64, true)" ||
		!strings.Contains(c.execs[191], "ADD CONSTRAINT timers_kind_v4_check") ||
		!strings.Contains(c.execs[191], "CREATE UNIQUE INDEX open_group_updates_maintenance_window_key") ||
		c.execs[192] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (64, false)" ||
		c.execs[193] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (65, true)" ||
		!strings.Contains(c.execs[194], "ALTER TABLE alert_groups ADD COLUMN kept_back boolean NOT NULL DEFAULT false") ||
		!strings.Contains(c.execs[194], "CREATE INDEX alert_groups_kept_back_idx") ||
		c.execs[195] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (65, false)" ||
		c.execs[196] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (66, true)" ||
		!strings.Contains(c.execs[197], "ALTER TABLE deliveries ADD COLUMN held_by_maintenance boolean NOT NULL") ||
		!strings.Contains(c.execs[197], "CREATE INDEX deliveries_due_v3_idx") ||
		c.execs[198] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (66, false)" ||
		c.execs[199] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (67, true)" ||
		!strings.Contains(c.execs[200], "ADD COLUMN published_after_maintenance_at timestamptz") ||
		!strings.Contains(c.execs[200], "ADD COLUMN created_kept_back boolean NOT NULL DEFAULT false") ||
		!strings.Contains(c.execs[200], "thread_replies_event_v3_check") ||
		c.execs[201] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (67, false)" ||
		c.execs[202] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (68, true)" ||
		!strings.Contains(c.execs[203], "CREATE TABLE destination_test_runs (") ||
		c.execs[204] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (68, false)" ||
		c.execs[205] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (69, true)" ||
		!strings.Contains(c.execs[206], "CREATE TABLE destination_test_presses (") ||
		c.execs[207] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (69, false)" ||
		c.execs[208] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (70, true)" ||
		!strings.Contains(c.execs[209], "ADD COLUMN attached_to_id bigint") ||
		!strings.Contains(c.execs[209], "thread_replies_event_v4_check") ||
		c.execs[210] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (70, false)" ||
		c.execs[211] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (71, true)" ||
		!strings.Contains(c.execs[212], "ADD COLUMN supports_attachments boolean NOT NULL DEFAULT false") ||
		c.execs[213] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (71, false)" ||
		c.execs[214] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (72, true)" ||
		!strings.Contains(c.execs[215], "CREATE CONSTRAINT TRIGGER alert_groups_attachment_state_check") ||
		c.execs[216] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (72, false)" ||
		c.execs[217] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (73, true)" ||
		!strings.Contains(c.execs[218], "CREATE TABLE webhook_reach") ||
		c.execs[219] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (73, false)" ||
		c.execs[220] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (74, true)" ||
		!strings.Contains(c.execs[221], "CREATE TRIGGER alert_groups_attachment_writer_check") ||
		c.execs[222] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (74, false)" ||
		c.execs[223] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (75, true)" ||
		!strings.Contains(c.execs[224], "CREATE TRIGGER replicas_attachment_drain") ||
		c.execs[225] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (75, false)" ||
		c.execs[226] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (76, true)" ||
		!strings.Contains(c.execs[227], "ALTER TABLE attachment_drain ADD COLUMN registered") ||
		!strings.Contains(c.execs[227], "ALTER TABLE open_group_updates ADD COLUMN webhook_reach_checked") ||
		c.execs[228] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (76, false)" ||
		c.execs[229] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (77, true)" ||
		!strings.Contains(c.execs[230], "CREATE TRIGGER team_webhook_condition") ||
		c.execs[231] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (77, false)" ||
		c.execs[232] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (78, true)" ||
		!strings.Contains(c.execs[233], "CREATE TRIGGER team_webhook_reach") ||
		c.execs[234] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (78, false)" ||
		c.execs[235] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (79, true)" ||
		!strings.Contains(c.execs[236], "CREATE TRIGGER webhook_events_legacy_rise") ||
		c.execs[237] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (79, false)" ||
		c.execs[238] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (80, true)" ||
		!strings.Contains(c.execs[239], "CREATE CONSTRAINT TRIGGER route_webhook_reach") ||
		c.execs[240] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (80, false)" ||
		c.execs[241] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (81, true)" ||
		!strings.Contains(c.execs[242], "CREATE CONSTRAINT TRIGGER route_team_webhook_membership") ||
		c.execs[243] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (81, false)" ||
		c.execs[244] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (82, true)" ||
		!strings.Contains(c.execs[245], "ADD COLUMN direct_messages boolean NOT NULL DEFAULT true") ||
		c.execs[246] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (82, false)" ||
		c.execs[247] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (83, true)" ||
		!strings.Contains(c.execs[248], "CREATE TABLE direct_messages") ||
		c.execs[249] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (83, false)" ||
		c.execs[250] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (84, true)" ||
		!strings.Contains(c.execs[251], "CREATE TABLE telegram_chat_holds") ||
		c.execs[252] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (84, false)" ||
		c.execs[253] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (85, true)" ||
		!strings.Contains(c.execs[254], "ADD COLUMN snooze_button_seconds bigint[]") ||
		c.execs[255] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (85, false)" ||
		c.execs[256] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (86, true)" ||
		!strings.Contains(c.execs[257], "ALTER TABLE direct_messages ADD COLUMN bridge_bot_version bigint") ||
		c.execs[258] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (86, false)" ||
		c.execs[259] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (87, true)" ||
		!strings.Contains(c.execs[260], "ADD COLUMN direct_unreachable_at") ||
		c.execs[261] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (87, false)" ||
		c.execs[262] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (88, true)" ||
		!strings.Contains(c.execs[263], "CREATE TABLE message_profiles") ||
		c.execs[264] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (88, false)" ||
		c.execs[265] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (89, true)" ||
		!strings.Contains(c.execs[266], "ADD COLUMN message_profile_id") ||
		c.execs[267] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (89, false)" ||
		c.execs[268] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (90, true)" ||
		!strings.Contains(c.execs[269], "CREATE TABLE alert_group_presentations") ||
		c.execs[270] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (90, false)" ||
		c.execs[271] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (91, true)" ||
		!strings.Contains(c.execs[272], "CREATE TABLE alert_group_presentation_changes") ||
		c.execs[273] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (91, false)" ||
		c.execs[274] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (92, true)" ||
		!strings.Contains(c.execs[275], "CREATE TABLE profile_template_failures") ||
		!strings.Contains(c.execs[275], "ALTER TABLE routes ADD COLUMN template_error_generation bigint") ||
		!strings.Contains(c.execs[275], "CREATE TABLE profile_template_projections") ||
		!strings.Contains(c.execs[275], "CREATE TABLE profile_template_results") ||
		c.execs[276] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (92, false)" ||
		c.execs[277] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (93, true)" ||
		!strings.Contains(c.execs[278], "ALTER TABLE thread_replies ADD COLUMN event_data jsonb") ||
		!strings.Contains(c.execs[278], "ALTER TABLE timeline_entries ADD COLUMN thread_notice jsonb") ||
		c.execs[279] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (93, false)" ||
		c.execs[280] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (94, true)" ||
		!strings.Contains(c.execs[281], "ALTER TABLE deliveries ADD COLUMN telegram_channel_chat_id bigint") ||
		!strings.Contains(c.execs[281], "ALTER TABLE thread_replies ADD COLUMN telegram_discussion_chat_id bigint") ||
		c.execs[282] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (94, false)" ||
		c.execs[283] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (95, true)" ||
		!strings.Contains(c.execs[284], "ALTER TABLE message_profile_upgrade ADD COLUMN writer_since timestamptz") ||
		!strings.Contains(c.execs[284], "ADD COLUMN claim_revision bigint") ||
		!strings.Contains(c.execs[284], "CREATE TRIGGER message_profile_registration_history") ||
		c.execs[285] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (95, false)" ||
		c.execs[286] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (96, true)" ||
		!strings.Contains(c.execs[287], "ADD COLUMN is_test boolean NOT NULL DEFAULT false") ||
		!strings.Contains(c.execs[287], "ADD COLUMN editor_ready boolean NOT NULL DEFAULT false") ||
		!strings.Contains(c.execs[287], "CREATE TRIGGER replica_editor_history") ||
		!strings.Contains(c.execs[287], "CREATE TRIGGER editor_retained_claim") ||
		c.execs[288] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (96, false)" ||
		c.execs[289] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (97, true)" ||
		!strings.Contains(c.execs[290], "CREATE TABLE message_test_sessions") ||
		!strings.Contains(c.execs[290], "CREATE TABLE message_test_operations") ||
		!strings.Contains(c.execs[290], "CREATE TABLE message_test_posts") ||
		c.execs[291] != "TRUNCATE schema_migrations; INSERT INTO schema_migrations (version, dirty) VALUES (97, false)" {
		t.Errorf("statements %q", c.execs)
	}

	d, err := newDriver(t.Context(), logging.New(io.Discard, logging.LevelInfo), c)
	if err != nil {
		t.Fatal(err)
	}
	c.execs = nil
	if err := d.SetVersion(-1, false); err != nil || c.execs[0] != "TRUNCATE schema_migrations" {
		t.Errorf("SetVersion(nil) = %v, %q", err, c.execs)
	}
	c.rows["SELECT version, dirty"] = stubRow{values: []any{int64(3), true}}
	if v, dirty, err := d.Version(); v != 3 || !dirty || err != nil {
		t.Errorf("Version = %d, %v, %v", v, dirty, err)
	}
	c.rows["SELECT version, dirty"] = stubRow{err: errors.New("gone")}
	if _, _, err := d.Version(); err == nil || err.Error() != "read the schema version: gone" {
		t.Errorf("Version = %v", err)
	}
	if _, err := d.Open("postgres://x"); err == nil {
		t.Error("Open succeeded")
	}
	if d.Drop() == nil || d.Lock() != nil || d.Unlock() != nil || d.Close() != nil {
		t.Error("Drop, Lock, Unlock or Close")
	}
	c.execErrs = map[string]error{"TRUNCATE": errors.New("denied"), "SELECT 1": errors.New("syntax")}
	if err := d.SetVersion(2, false); err == nil || err.Error() != "record the schema version 2: denied" {
		t.Errorf("SetVersion = %v", err)
	}
	if err := d.Run(strings.NewReader("SELECT 1")); err == nil || err.Error() != "run the migration: syntax" {
		t.Errorf("Run = %v", err)
	}
	if err := d.Run(iotest.ErrReader(errors.New("read"))); err == nil {
		t.Error("Run of an unreadable migration succeeded")
	}
	c.execErrs = map[string]error{"CREATE TABLE": errors.New("permission denied")}
	if _, err := newMigrate(t.Context(), logging.New(io.Discard, logging.LevelInfo), c); err == nil ||
		err.Error() != "create the schema_migrations table: permission denied" {
		t.Errorf("newMigrate = %v", err)
	}
}

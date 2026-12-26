// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package db

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/config"
	"github.com/muster-io/muster/internal/db/dbtest"
	deliverydb "github.com/muster-io/muster/internal/delivery/dbgen"
	keyringdb "github.com/muster-io/muster/internal/keyring/dbgen"
	"github.com/muster-io/muster/internal/logging"
	editordb "github.com/muster-io/muster/internal/messagetests/dbgen"
)

func TestMain(m *testing.M) {
	os.Exit(dbtest.Main(context.Background(), m))
}

func openFresh(t *testing.T, s dbtest.Server) *DB {
	t.Helper()
	return openURL(t, s.NewDatabase(t))
}

// openURL opens the database at u for both connections.
func openURL(t *testing.T, u string) *DB {
	t.Helper()
	d, err := Open(t.Context(), config.Database{URL: logging.Secret(u), SSLMode: "disable"},
		config.Database{URL: logging.Secret(u), SSLMode: "disable"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

func TestIntegrationCheck(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		d := openFresh(t, s)
		var out bytes.Buffer
		if err := d.Check(t.Context(), logging.New(&out, logging.LevelInfo)); err != nil {
			t.Fatalf("Check: %v", err)
		}
		for _, want := range []string{
			`"level":"WARN","event":"database_connection_security","connection":"main","sslmode":"disable","encrypted":false`,
			`"level":"WARN","event":"database_connection_security","connection":"session","sslmode":"disable","encrypted":false`,
		} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("the log lacks %s:\n%s", want, out.String())
			}
		}
		if err := d.Ping(t.Context()); err != nil {
			t.Errorf("Ping: %v", err)
		}
	})
}

// embeddedVersions are the versions of the embedded migrations in order, 1 to N without a gap
// (TestMigrationsContiguous).
func embeddedVersions(t *testing.T) []uint {
	t.Helper()
	src, err := iofs.New(migrationFiles, migrationsDir)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	v, err := src.First()
	if err != nil {
		t.Fatal(err)
	}
	out := []uint{v}
	for {
		if v, err = src.Next(v); err != nil {
			return out
		}
		out = append(out, v)
	}
}

// TestIntegrationUpDownUp runs up, down and up again over every migration, one step at a time. The COMMITs the server
// reports for each file are its lines COMMIT;, which a retry after a deadlock or a lock timeout counts on.
func TestIntegrationUpDownUp(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		d := openFresh(t, s)
		c, err := d.ConnectSession(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer closeQuietly(t.Context(), c)
		drv, err := newDriver(t.Context(), logging.New(io.Discard, logging.LevelInfo), c)
		if err != nil {
			t.Fatal(err)
		}
		exec := drv.exec
		drv.exec = func(ctx context.Context, sql string) (int, error) {
			commits, err := exec(ctx, sql)
			lines := 0
			for line := range strings.Lines(sql) {
				if strings.ToUpper(strings.TrimSpace(line)) == "COMMIT;" {
					lines++
				}
			}
			if err == nil && commits != lines {
				t.Errorf("the migration to version %d committed %d times, but has %d lines COMMIT;", drv.version,
					commits, lines)
			}
			return commits, err
		}
		mm, err := migrateWith(migrationFiles, migrationsDir, drv)
		if err != nil {
			t.Fatal(err)
		}
		defer mm.Close()
		for i, step := range embeddedVersions(t) {
			if step != uint(i+1) {
				t.Fatalf("migration %d follows migration %d: the numbers have a gap", step, i)
			}
			for _, n := range []int{1, -1, 1} {
				if err := mm.Steps(n); err != nil {
					t.Fatalf("step %d, migrate %+d: %v", step, n, err)
				}
			}
			if v, dirty, err := mm.Version(); err != nil || dirty || v != step {
				t.Fatalf("after step %d: version %d, dirty %v, %v", step, v, dirty, err)
			}
		}
		if err := mm.Down(); err != nil {
			t.Fatalf("down to nothing: %v", err)
		}
		if err := mm.Up(); err != nil {
			t.Fatalf("up again: %v", err)
		}
		if err := d.CheckSchema(t.Context(), logging.New(io.Discard, logging.LevelInfo)); err != nil {
			t.Errorf("CheckSchema after up → down → up: %v", err)
		}
	})
}

// TestIntegrationDeliveryEventsKindCheck runs 0010 over a database whose partitioned delivery_events has a partition
// with a row: up adds the new kind CHECK to the parent and the partition and validates it on both, dropping the old
// one; down restores the old CHECK, validated, and deletes the events of the new kind; up again works.
func TestIntegrationDeliveryEventsKindCheck(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		d := openFresh(t, s)
		c, err := d.ConnectSession(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer closeQuietly(t.Context(), c)
		m, err := newMigrate(t.Context(), logging.New(io.Discard, logging.LevelInfo), c)
		if err != nil {
			t.Fatal(err)
		}
		mm := m.(*migrate.Migrate)
		defer mm.Close()
		if err := mm.Migrate(9); err != nil {
			t.Fatal(err)
		}
		exec := func(t *testing.T, sql string) {
			t.Helper()
			if _, err := d.Pool.Exec(t.Context(), sql); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
		exec(t, `INSERT INTO organizations (public_id, name, time_zone, severity_label, severity_mapping,
			severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days,
			retention_alert_details_days, retention_alert_group_summaries_days, retention_audit_log_days, totp_required,
			oidc_token_grace_seconds, created_at, updated_at)
			VALUES ('RG0000000000AA', 'Muster', 'UTC', 'severity', '[]', '[]', true, '{}', 14, 90, 730, 365, 'nobody',
			604800, '2026-10-05', '2026-10-05')`)
		exec(t, `CREATE TABLE delivery_events_p202610 PARTITION OF delivery_events
			FOR VALUES FROM ('2026-10-01 00:00:00+00') TO ('2026-11-01 00:00:00+00')`)
		insert := func(t *testing.T, publicID, kind string) error {
			t.Helper()
			_, err := d.Pool.Exec(t.Context(), `INSERT INTO delivery_events (org_id, public_id, occurred_at,
				destination_id, kind, loudness) SELECT id, $1, '2026-10-05 12:00:00+00', 1, $2, 'quiet'
				FROM organizations`, publicID, kind)
			return err
		}
		if err := insert(t, "DE0000000000A1", "final_edit"); err != nil {
			t.Fatal(err)
		}
		checks := func(t *testing.T) string {
			t.Helper()
			rows, err := d.Pool.Query(t.Context(), `SELECT c.relname, k.conname, k.convalidated
				FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid
				WHERE c.relname IN ('delivery_events', 'delivery_events_p202610')
				  AND k.conname LIKE 'delivery_events_kind%' ORDER BY 1, 2`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var out []string
			for rows.Next() {
				var rel, name string
				var valid bool
				if err := rows.Scan(&rel, &name, &valid); err != nil {
					t.Fatal(err)
				}
				out = append(out, fmt.Sprintf("%s.%s:%v", rel, name, valid))
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			return strings.Join(out, " ")
		}
		count := func(t *testing.T, sql string) int {
			t.Helper()
			var n int
			if err := d.Pool.QueryRow(t.Context(), sql).Scan(&n); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
			return n
		}
		const (
			v1 = "delivery_events.delivery_events_kind_check:true " +
				"delivery_events_p202610.delivery_events_kind_check:true"
			v2 = "delivery_events.delivery_events_kind_v2_check:true " +
				"delivery_events_p202610.delivery_events_kind_v2_check:true"
		)
		if got := checks(t); got != v1 {
			t.Fatalf("before 0010: %s", got)
		}
		if err := insert(t, "DE0000000000A2", "republished_past_edit_window"); err == nil {
			t.Error("the kind republished_past_edit_window was accepted before 0010")
		}
		for round := range 2 {
			if err := mm.Steps(1); err != nil {
				t.Fatalf("up %d: %v", round, err)
			}
			if got := checks(t); got != v2 {
				t.Errorf("after up %d: %s", round, got)
			}
			if count(t, `SELECT count(*) FROM pg_constraint WHERE conname = 'deliveries_actual_status_check'
				AND convalidated`) != 1 || count(t, `SELECT count(*) FROM pg_indexes
				WHERE indexname = 'deliveries_superseded_idx'`) != 1 {
				t.Errorf("after up %d: the actual_status check or the superseded index is missing", round)
			}
			if err := insert(t, fmt.Sprintf("DE0000000000B%d", round), "republished_past_edit_window"); err != nil {
				t.Errorf("after up %d: %v", round, err)
			}
			if err := insert(t, fmt.Sprintf("DE0000000000C%d", round), "no_such_kind"); err == nil {
				t.Errorf("after up %d: an unknown kind was accepted", round)
			}
			if round == 1 {
				break
			}
			if err := mm.Steps(-1); err != nil {
				t.Fatalf("down: %v", err)
			}
			if got := checks(t); got != v1 {
				t.Errorf("after down: %s", got)
			}
			if n := count(t, `SELECT count(*) FROM delivery_events WHERE kind = 'republished_past_edit_window'`); n != 0 ||
				count(t, `SELECT count(*) FROM delivery_events`) != 1 || count(t, `SELECT count(*)
				FROM information_schema.columns WHERE table_name = 'deliveries'
				AND column_name IN ('actual_status', 'past_edit_window', 'republication_started_at',
				'superseded_message_ids')`) != 0 {
				t.Errorf("after down: %d events of the new kind, or the new columns are left", n)
			}
		}
		if v, dirty, err := mm.Version(); err != nil || dirty || v != 10 {
			t.Errorf("version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// migrationEnv is a database migrated to a version, with its Organization, and the migrator that moves it.
type migrationEnv struct {
	d  *DB
	mm *migrate.Migrate
}

func newMigrationEnv(t *testing.T, s dbtest.Server, version uint) *migrationEnv {
	t.Helper()
	d := openFresh(t, s)
	c, err := d.ConnectSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeQuietly(t.Context(), c) })
	m, err := newMigrate(t.Context(), logging.New(io.Discard, logging.LevelInfo), c)
	if err != nil {
		t.Fatal(err)
	}
	mm := m.(*migrate.Migrate)
	t.Cleanup(func() { _, _ = mm.Close() })
	if err := mm.Migrate(version); err != nil {
		t.Fatal(err)
	}
	e := &migrationEnv{d: d, mm: mm}
	e.exec(t, `INSERT INTO organizations (public_id, name, time_zone, severity_label, severity_mapping,
		severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days,
		retention_alert_details_days, retention_alert_group_summaries_days, retention_audit_log_days, totp_required,
		oidc_token_grace_seconds, created_at, updated_at)
		VALUES ('RG0000000000AA', 'Muster', 'UTC', 'severity', '[]', '[]', true, '{}', 14, 90, 730, 365, 'nobody',
		604800, '2026-10-05', '2026-10-05')`)
	return e
}

func (e *migrationEnv) exec(t *testing.T, sql string) {
	t.Helper()
	if _, err := e.d.Pool.Exec(t.Context(), sql); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func (e *migrationEnv) count(t *testing.T, sql string) int {
	t.Helper()
	var n int
	if err := e.d.Pool.QueryRow(t.Context(), sql).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func (e *migrationEnv) step(t *testing.T, n int) {
	t.Helper()
	if err := e.mm.Steps(n); err != nil {
		t.Fatalf("migrate %+d: %v", n, err)
	}
}

// constraints lists the constraints of the tables whose names start with prefix, as table.name:validated.
func (e *migrationEnv) constraints(t *testing.T, tables []string, prefix string) string {
	t.Helper()
	rows, err := e.d.Pool.Query(t.Context(), `SELECT c.relname, k.conname, k.convalidated
		FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid
		WHERE c.relname = ANY($1) AND k.conname LIKE $2 || '%' ORDER BY 1, 2`, tables, prefix)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var rel, name string
		var valid bool
		if err := rows.Scan(&rel, &name, &valid); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s.%s:%v", rel, name, valid))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, " ")
}

// TestIntegrationTransportCheck runs 0011 over a database whose partitioned timeline_entries and audit_log have a
// partition with a row: up adds the transport CHECK with bridge to the parents and the partitions and validates it on
// all of them, dropping the old one, so that bridge is accepted and an unknown Transport is not; down restores the old
// CHECK, validated while no row has the Transport bridge and NOT VALID once one has, which the down migration keeps
// (the Audit log is append-only), refusing new bridge rows either way; up again works from both states.
func TestIntegrationTransportCheck(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 10)
		for _, table := range []string{"timeline_entries", "audit_log"} {
			e.exec(t, fmt.Sprintf(`CREATE TABLE %s_p202610 PARTITION OF %s
				FOR VALUES FROM ('2026-10-01 00:00:00+00') TO ('2026-11-01 00:00:00+00')`, table, table))
		}
		n := 0
		insert := func(t *testing.T, transport string) error {
			t.Helper()
			n++
			if _, err := e.d.Pool.Exec(t.Context(), `INSERT INTO timeline_entries (org_id, public_id, alert_group_id,
				at, kind, system_event, actor_kind, actor_user_id, transport)
				SELECT id, $1, 1, '2026-10-05 12:00:00+00', 'system', 'muster_unavailable', 'user', 1, $2
				FROM organizations`, fmt.Sprintf("TE00000000%04d", n), transport); err != nil {
				return err
			}
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO audit_log (org_id, public_id, at, actor_kind,
				actor_user_id, transport, action) SELECT id, $1, '2026-10-05 12:00:00+00', 'user', 1, $2,
				'alert_group.acknowledged' FROM organizations`, fmt.Sprintf("AE00000000%04d", n), transport)
			return err
		}
		checks := func(t *testing.T) string {
			t.Helper()
			return e.constraints(t, []string{"timeline_entries", "timeline_entries_p202610"},
				"timeline_entries_transport") + " " + e.constraints(t, []string{"audit_log", "audit_log_p202610"},
				"audit_log_transport")
		}
		old := func(valid bool) string {
			return fmt.Sprintf("timeline_entries.timeline_entries_transport_check:%[1]v "+
				"timeline_entries_p202610.timeline_entries_transport_check:%[1]v "+
				"audit_log.audit_log_transport_check:%[1]v audit_log_p202610.audit_log_transport_check:%[1]v", valid)
		}
		const v2 = "timeline_entries.timeline_entries_transport_v2_check:true " +
			"timeline_entries_p202610.timeline_entries_transport_v2_check:true " +
			"audit_log.audit_log_transport_v2_check:true audit_log_p202610.audit_log_transport_v2_check:true"
		if err := insert(t, "telegram"); err != nil {
			t.Fatal(err)
		}
		if got := checks(t); got != old(true) {
			t.Fatalf("before 0011: %s", got)
		}
		if err := insert(t, "bridge"); err == nil {
			t.Fatal("the Transport bridge was accepted before 0011")
		}

		e.step(t, 1)
		if got := checks(t); got != v2 {
			t.Errorf("after up: %s", got)
		}
		e.step(t, -1)
		if got := checks(t); got != old(true) {
			t.Errorf("after down without bridge rows: %s", got)
		}

		e.step(t, 1)
		if err := insert(t, "bridge"); err != nil {
			t.Fatalf("after up: %v", err)
		}
		if err := insert(t, "pigeon"); err == nil {
			t.Error("after up: an unknown Transport was accepted")
		}
		e.step(t, -1)
		if got := checks(t); got != old(false) {
			t.Errorf("after down with bridge rows: %s", got)
		}
		if got := e.count(t, `SELECT count(*) FROM timeline_entries WHERE transport = 'bridge'`) +
			e.count(t, `SELECT count(*) FROM audit_log WHERE transport = 'bridge'`); got != 2 {
			t.Errorf("after down: %d rows with the Transport bridge, want the 2 of history", got)
		}
		if err := insert(t, "bridge"); err == nil {
			t.Error("after down: the Transport bridge was accepted")
		}
		if err := insert(t, "cli"); err != nil {
			t.Errorf("after down: %v", err)
		}

		e.step(t, 1)
		if got := checks(t); got != v2 {
			t.Errorf("after up again: %s", got)
		}
		if err := insert(t, "bridge"); err != nil {
			t.Errorf("after up again: %v", err)
		}
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 11 {
			t.Errorf("version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// TestIntegrationAccountLinksIdentitySpace runs 0011 over Mattermost and Telegram Account links: their identity
// spaces keep their values and the two unique constraints their names; a Bridge link's space is bridge:<connection
// id>, with its display name; the unique constraints and the type-checked foreign key hold. Down deletes the Bridge
// links and restores the old expression under the same names; up again works.
func TestIntegrationAccountLinksIdentitySpace(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 10)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, u.public_id, u.login, u.login, 'responder', 'local', 'active', '2026-10-05', '2026-10-05'
			FROM organizations, (VALUES ('SR0000000000A1', 'bob'), ('SR0000000000A2', 'vera')) AS u (public_id, login)`)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url,
			telegram_bot_api_base_url, telegram_update_mode, bot_token_updated_at, limiter_limit, limiter_per_seconds,
			deleted_at, created_at, updated_at)
			SELECT id, c.public_id, c.type, c.name, c.server, c.bot_api, c.mode, '2026-10-05', 1, 1, '2026-10-05',
			'2026-10-05', '2026-10-05'
			FROM organizations, (VALUES ('CN0000000000M1', 'mattermost', 'mm', 'http://mm', NULL, NULL),
				('CN0000000000T1', 'telegram', 'tg', NULL, 'http://tg', 'long_polling'))
				AS c (public_id, type, name, server, bot_api, mode)`)
		link := func(t *testing.T, publicID, login, messenger, conn, external string) error {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO account_links (org_id, public_id, user_id, messenger,
				connection_id, external_id, created_at)
				SELECT u.org_id, $1, u.id, $3, c.id, $5, '2026-10-05' FROM users u, connections c
				WHERE u.login = $2 AND c.public_id = $4`, publicID, login, messenger, conn, external)
			return err
		}
		for _, l := range [][]string{{"AK0000000000M1", "bob", "mattermost", "CN0000000000M1", "u-bob"},
			{"AK0000000000T1", "bob", "telegram", "CN0000000000T1", "1001"}} {
			if err := link(t, l[0], l[1], l[2], l[3], l[4]); err != nil {
				t.Fatal(err)
			}
		}
		spaces := func(t *testing.T) string {
			t.Helper()
			rows, err := e.d.Pool.Query(t.Context(), `SELECT al.public_id, al.identity_space = CASE c.type
				WHEN 'telegram' THEN 'telegram' ELSE c.type || ':' || c.id::text END
				FROM account_links al JOIN connections c ON c.id = al.connection_id ORDER BY 1`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var out []string
			for rows.Next() {
				var id string
				var ok bool
				if err := rows.Scan(&id, &ok); err != nil {
					t.Fatal(err)
				}
				out = append(out, fmt.Sprintf("%s:%v", id, ok))
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			return strings.Join(out, " ")
		}
		uniques := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM pg_constraint
				WHERE conrelid = 'account_links'::regclass AND contype = 'u'
				  AND conname IN ('account_links_account_key', 'account_links_user_space_key')
				  AND pg_get_constraintdef(oid) LIKE '%identity_space%'`)
		}
		refusedBy := func(t *testing.T, err error, constraint string) {
			t.Helper()
			var pe *pgconn.PgError
			if !errors.As(err, &pe) || pe.ConstraintName != constraint {
				t.Errorf("refused by %v, want %s", err, constraint)
			}
		}
		const kept = "AK0000000000M1:true AK0000000000T1:true"
		if got := spaces(t); got != kept || uniques(t) != 2 {
			t.Fatalf("before 0011: %s", got)
		}

		e.step(t, 1)
		if got := spaces(t); got != kept || uniques(t) != 2 {
			t.Errorf("after up: %s, %d unique constraints", got, uniques(t))
		}
		if e.count(t, `SELECT count(*) FROM account_links WHERE identity_space = 'mattermost:' || connection_id::text
			AND messenger = 'mattermost'`) != 1 {
			t.Error("after up: the Mattermost space changed")
		}
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, bridge_base_url, bridge_event_delivery,
			bot_token_updated_at, limiter_limit, limiter_per_seconds, deleted_at, created_at, updated_at)
			SELECT id, 'CN0000000000B1', 'bridge', 'br', 'http://br', 'poll', '2026-10-05', 1, 1, '2026-10-05',
			'2026-10-05', '2026-10-05' FROM organizations`)
		if err := link(t, "AK0000000000B1", "bob", "bridge", "CN0000000000B1", "u-bob"); err != nil {
			t.Fatalf("a Bridge link: %v", err)
		}
		e.exec(t, `UPDATE account_links SET display_name = 'Bob Brown' WHERE public_id = 'AK0000000000B1'`)
		if e.count(t, `SELECT count(*) FROM account_links al JOIN connections c ON c.id = al.connection_id
			WHERE al.public_id = 'AK0000000000B1' AND al.identity_space = 'bridge:' || c.id::text
			  AND al.display_name = 'Bob Brown'`) != 1 {
			t.Error("the Bridge link's space is not bridge:<connection id>")
		}
		refusedBy(t, link(t, "AK0000000000B2", "vera", "bridge", "CN0000000000B1", "u-bob"), "account_links_account_key")
		refusedBy(t, link(t, "AK0000000000B3", "bob", "bridge", "CN0000000000B1", "u-bob2"),
			"account_links_user_space_key")
		if err := link(t, "AK0000000000B4", "vera", "bridge", "CN0000000000M1", "u-vera"); err == nil {
			t.Error("a Bridge link through a Mattermost Connection was accepted")
		}

		e.step(t, -1)
		if got := spaces(t); got != kept || uniques(t) != 2 {
			t.Errorf("after down: %s, %d unique constraints", got, uniques(t))
		}
		if e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'account_links'
			AND column_name = 'display_name'`) != 0 || e.count(t, `SELECT count(*) FROM information_schema.tables
			WHERE table_name = 'bridge_events_seen'`) != 0 {
			t.Error("after down: display_name or bridge_events_seen is left")
		}
		if err := link(t, "AK0000000000B6", "vera", "bridge", "CN0000000000B1", "u-vera"); err == nil {
			t.Error("after down: a Bridge link was accepted")
		}
		refusedBy(t, link(t, "AK0000000000M2", "vera", "mattermost", "CN0000000000M1", "u-bob"),
			"account_links_account_key")

		e.step(t, 1)
		if got := spaces(t); got != kept || uniques(t) != 2 {
			t.Errorf("after up again: %s, %d unique constraints", got, uniques(t))
		}
		if err := link(t, "AK0000000000B7", "vera", "bridge", "CN0000000000B1", "u-vera"); err != nil {
			t.Errorf("after up again: %v", err)
		}
	})
}

// TestIntegrationBridgeLinkRequests runs 0012 over Telegram and Mattermost link requests: before it a Bridge request is
// refused; after up the earlier requests and new ones without a method are accepted, a Bridge request needs a method,
// a Bridge code its target, a Bridge request a Bridge Connection, and a Bridge token's hash is unique among Bridge
// tokens while a code's is not; the CHECKs are validated. Down deletes the Bridge requests and restores the old CHECK,
// validated; up again works.
func TestIntegrationBridgeLinkRequests(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 11)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000A1', 'bob', 'bob', 'responder', 'local', 'active', '2026-10-05', '2026-10-05'
			FROM organizations`)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url,
			telegram_bot_api_base_url, telegram_update_mode, bridge_base_url, bridge_event_delivery,
			bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at,
			updated_at)
			SELECT id, c.public_id, c.type, c.name, c.server, c.bot_api, c.mode, c.base, c.delivery, '\x00', 'k1',
			'2026-10-05', 1, 1, '2026-10-05', '2026-10-05'
			FROM organizations, (VALUES ('CN0000000000M1', 'mattermost', 'mm', 'http://mm', NULL, NULL, NULL, NULL),
				('CN0000000000T1', 'telegram', 'tg', NULL, 'http://tg', 'long_polling', NULL, NULL),
				('CN0000000000B1', 'bridge', 'br', NULL, NULL, NULL, 'http://br', 'poll'))
				AS c (public_id, type, name, server, bot_api, mode, base, delivery)`)
		n := 0
		request := func(t *testing.T, messenger, conn, method, target string, hash byte) error {
			t.Helper()
			n++
			cols, vals := "", ""
			if method != "" {
				cols, vals = ", method", ", '"+method+"'"
			}
			var tgt any
			if target != "" {
				tgt = target
			}
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO account_link_requests (org_id, public_id, user_id,
				messenger, connection_id, secret_hash, target_external_id, created_at, expires_at`+cols+`)
				SELECT u.org_id, $1, u.id, $2, c.id, $3, $4, '2026-10-05', '2026-10-05 00:10'`+vals+`
				FROM users u, connections c WHERE u.login = 'bob' AND c.public_id = $5`,
				fmt.Sprintf("AR%012d", n), messenger, bytes.Repeat([]byte{hash}, 32), tgt, conn)
			return err
		}
		checks := func(t *testing.T) string {
			t.Helper()
			rows, err := e.d.Pool.Query(t.Context(), `SELECT conname, convalidated FROM pg_constraint
				WHERE conrelid = 'account_link_requests'::regclass AND contype = 'c'
				  AND conname NOT IN ('account_link_requests_public_id_check', 'account_link_requests_secret_hash_check',
				                      'account_link_requests_attempts_check')
				ORDER BY 1`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var out []string
			for rows.Next() {
				var name string
				var valid bool
				if err := rows.Scan(&name, &valid); err != nil {
					t.Fatal(err)
				}
				out = append(out, fmt.Sprintf("%s:%v", strings.TrimPrefix(name, "account_link_requests_"), valid))
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			return strings.Join(out, " ")
		}
		indexes := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM pg_indexes WHERE tablename = 'account_link_requests'
				AND indexname IN ('account_link_requests_bridge_token_key', 'account_link_requests_bridge_target_idx')`)
		}
		for _, r := range []struct {
			messenger, conn, target string
			hash                    byte
		}{{"telegram", "CN0000000000T1", "", 1}, {"mattermost", "CN0000000000M1", "u-bob", 2}} {
			if err := request(t, r.messenger, r.conn, "", r.target, r.hash); err != nil {
				t.Fatal(err)
			}
		}
		const old = "messenger_check:true target_check:true"
		if got := checks(t); got != old || indexes(t) != 0 {
			t.Fatalf("before 0012: %s", got)
		}
		if err := request(t, "bridge", "CN0000000000B1", "", "", 3); err == nil {
			t.Error("before 0012: a Bridge request was accepted")
		}

		e.step(t, 1)
		const v2 = "bridge_method_check:true bridge_target_check:true messenger_check:true method_check:true " +
			"target_check:true"
		if got := checks(t); got != v2 || indexes(t) != 2 {
			t.Errorf("after up: %s, %d indexes", got, indexes(t))
		}
		for _, tt := range []struct {
			name                         string
			messenger, conn, method, tgt string
			hash                         byte
			ok                           bool
		}{
			{"a Telegram request without a method", "telegram", "CN0000000000T1", "", "", 4, true},
			{"a Mattermost request without a method", "mattermost", "CN0000000000M1", "", "u-vera", 5, true},
			{"a Bridge token", "bridge", "CN0000000000B1", "token", "", 6, true},
			{"a Bridge code", "bridge", "CN0000000000B1", "code", "u-bob", 7, true},
			{"a second Bridge code with the same hash", "bridge", "CN0000000000B1", "code", "u-bob", 7, true},
			{"a Bridge token whose hash a Telegram token has", "bridge", "CN0000000000B1", "token", "", 1, true},
			{"a Bridge request without a method", "bridge", "CN0000000000B1", "", "", 8, false},
			{"a Bridge code without a target", "bridge", "CN0000000000B1", "code", "", 9, false},
			{"an unknown method", "bridge", "CN0000000000B1", "deep_link", "", 10, false},
			{"a Bridge request through a Mattermost Connection", "bridge", "CN0000000000M1", "token", "", 11, false},
			{"a second Bridge token with the same hash", "bridge", "CN0000000000B1", "token", "", 6, false},
		} {
			if err := request(t, tt.messenger, tt.conn, tt.method, tt.tgt, tt.hash); (err == nil) != tt.ok {
				t.Errorf("after up, %s: %v, want accepted %v", tt.name, err, tt.ok)
			}
		}
		e.exec(t, `UPDATE account_link_requests SET target_display_name = 'Bob Brown' WHERE method = 'code'`)

		e.step(t, -1)
		if got := checks(t); got != old || indexes(t) != 0 {
			t.Errorf("after down: %s, %d indexes", got, indexes(t))
		}
		if got := e.count(t, `SELECT count(*) FROM account_link_requests`); got != 4 {
			t.Errorf("after down: %d requests, want the 4 of Telegram and Mattermost", got)
		}
		if e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'account_link_requests'
			AND column_name IN ('method', 'target_display_name')`) != 0 {
			t.Error("after down: method or target_display_name is left")
		}
		if err := request(t, "bridge", "CN0000000000B1", "", "", 12); err == nil {
			t.Error("after down: a Bridge request was accepted")
		}

		e.step(t, 1)
		if got := checks(t); got != v2 || indexes(t) != 2 {
			t.Errorf("after up again: %s, %d indexes", got, indexes(t))
		}
		if err := request(t, "bridge", "CN0000000000B1", "token", "", 13); err != nil {
			t.Errorf("after up again: %v", err)
		}
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 12 {
			t.Errorf("version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// TestIntegrationRequestLog runs 0013: before it there is no request_log; after up the records of a Connection, of an
// outgoing webhook Destination, of a Connection naming a messenger Destination and an Alert Group, and of no owner
// without an answer are accepted, every CHECK refuses what it bounds, a public_id is unique in its Organization, an
// owner must exist and the hard deletion of a Connection takes its records along; the four indexes exist. Down drops
// the table; up again works.
func TestIntegrationRequestLog(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 12)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url, bot_token_ciphertext,
			bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at, updated_at)
			SELECT id, c.public_id, 'mattermost', c.public_id, 'http://mm', '\x00', 'k1', '2026-10-05', 1, 1,
				'2026-10-05', '2026-10-05'
			FROM organizations, (VALUES ('CN0000000000M1'), ('CN0000000000M2')) AS c (public_id)`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
			signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
			limiter_per_seconds, health, created_at, updated_at)
			SELECT id, 'DS0000000000W1', 'webhook', 'hook', 'events', '{}', '\x00', 'k1', '2026-10-05', '{}', 1, 1,
				'healthy', '2026-10-05', '2026-10-05'
			FROM organizations`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, connection_id, mattermost_team_id,
			mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
			SELECT c.org_id, 'DS0000000000M1', 'mattermost', 'alerts', c.id, 't1', 'ch1', '{}', 1, 1, 'healthy',
				'2026-10-05', '2026-10-05'
			FROM connections c WHERE c.public_id = 'CN0000000000M1'`)
		if got := e.count(t, `SELECT count(*) FROM pg_class WHERE relname = 'request_log'`); got != 0 {
			t.Fatal("before 0013: request_log exists")
		}

		e.step(t, 1)
		n := 0
		record := func(t *testing.T, set map[string]string) error {
			t.Helper()
			n++
			cols := map[string]string{
				"public_id": fmt.Sprintf("'RQ%012d'", n), "at": "'2026-10-05 12:00:00+00'", "direction": "'outbound'",
				"operation": "'createPost'", "method": "'POST'", "url": "'http://mm/api/v4/posts'",
				"request_headers": `'{"User-Agent": ["Muster/1.0.0"]}'`, "request_body": "'{}'",
				"request_body_bytes": "2", "request_body_truncated": "false", "status": "201",
				"response_headers": "'{}'", "response_body": "'{}'", "response_body_bytes": "2",
				"response_body_truncated": "false", "latency_ms": "12", "via": "'direct'", "attempt": "1",
				"connection_id": "(SELECT id FROM connections WHERE public_id = 'CN0000000000M1')",
			}
			maps.Copy(cols, set)
			names, values := make([]string, 0, len(cols)), make([]string, 0, len(cols))
			for k, v := range cols {
				names, values = append(names, k), append(values, v)
			}
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO request_log (org_id, `+strings.Join(names, ", ")+`)
				SELECT id, `+strings.Join(values, ", ")+` FROM organizations`)
			return err
		}
		code := func(err error) string {
			var pe *pgconn.PgError
			switch {
			case err == nil:
				return ""
			case errors.As(err, &pe):
				return pe.Code
			}
			return err.Error()
		}
		const (
			webhook   = "(SELECT id FROM destinations WHERE public_id = 'DS0000000000W1')"
			messenger = "(SELECT id FROM destinations WHERE public_id = 'DS0000000000M1')"
		)
		noAnswer := map[string]string{"status": "NULL", "response_headers": "NULL", "response_body": "NULL",
			"response_body_bytes": "0"}
		with := func(base map[string]string, kv ...string) map[string]string {
			out := maps.Clone(base)
			if out == nil {
				out = map[string]string{}
			}
			for i := 0; i+1 < len(kv); i += 2 {
				out[kv[i]] = kv[i+1]
			}
			return out
		}
		for _, tt := range []struct {
			name string
			set  map[string]string
			want string
		}{
			{"a Connection's record", nil, ""},
			{"an outgoing webhook's record", with(nil, "connection_id", "NULL", "destination_id", webhook,
				"status", "500", "error_class", "'transient'", "error", "'500 Internal Server Error (transient)'"), ""},
			{"a record naming a messenger Destination and an Alert Group", with(nil, "destination_id", messenger,
				"alert_group_id", "42"), ""},
			{"a record of no owner without an answer", with(noAnswer, "connection_id", "NULL",
				"error_class", "'transient'", "error_code", "'connect_failed'", "error", "'connection refused'",
				"check_kind", "'draft_check'", "check_run", "'CR0000000000A1'"), ""},
			{"an inbound record", with(nil, "direction", "'inbound'", "operation", "'press'"), ""},
			{"a wrong public_id prefix", with(nil, "public_id", "'XX0000000000A1'"), "23514"},
			{"an empty operation", with(nil, "operation", "''"), "23514"},
			{"an operation of 65 characters", with(nil, "operation", "'"+strings.Repeat("o", 65)+"'"), "23514"},
			{"an unknown direction", with(nil, "direction", "'sideways'"), "23514"},
			{"a status without answer headers", with(nil, "response_headers", "NULL"), "23514"},
			{"a status without an answer body", with(nil, "response_body", "NULL"), "23514"},
			{"answer headers without a status", with(noAnswer, "response_headers", "'{}'"), "23514"},
			{"a status below 100", with(nil, "status", "99"), "23514"},
			{"an error code with a status", with(nil, "error_code", "'timeout'"), "23514"},
			{"an unknown error code", with(noAnswer, "error_code", "'eof'"), "23514"},
			{"an unknown error class", with(nil, "error_class", "'ok'"), "23514"},
			{"an unknown check kind", with(nil, "check_kind", "'other'"), "23514"},
			{"a check run that is no CR id", with(nil, "check_run", "'RQ0000000000A1'"), "23514"},
			{"an unknown path", with(nil, "via", "'tunnel'"), "23514"},
			{"attempt 0", with(nil, "attempt", "0"), "23514"},
			{"a negative latency", with(nil, "latency_ms", "-1"), "23514"},
			{"headers that are no object", with(nil, "request_headers", "'[]'"), "23514"},
			{"an empty method", with(nil, "method", "''"), "23514"},
			{"a public_id used twice", with(nil, "public_id", "'RQ000000000001'"), "23505"},
			{"an unknown Connection", with(nil, "connection_id", "-1"), "23503"},
			{"an unknown Destination", with(nil, "destination_id", "-1"), "23503"},
		} {
			if got := code(record(t, tt.set)); got != tt.want {
				t.Errorf("%s: %s, want %q", tt.name, got, tt.want)
			}
		}
		for range 3 {
			if err := record(t, map[string]string{
				"connection_id": "(SELECT id FROM connections WHERE public_id = 'CN0000000000M2')"}); err != nil {
				t.Fatal(err)
			}
		}
		e.exec(t, `DELETE FROM connections WHERE public_id = 'CN0000000000M2'`)
		if got := e.count(t, `SELECT count(*) FROM request_log`); got != 5 {
			t.Errorf("after the deletion of a Connection: %d records, want the 5 of the others", got)
		}
		indexes := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM pg_indexes WHERE tablename = 'request_log'
				AND indexname IN ('request_log_connection_idx', 'request_log_destination_idx',
					'request_log_unowned_idx', 'request_log_at_idx')`)
		}
		if got := indexes(t); got != 4 {
			t.Errorf("after up: %d of the 4 indexes", got)
		}

		e.step(t, -1)
		if got := e.count(t, `SELECT count(*) FROM pg_class WHERE relname = 'request_log'`); got != 0 {
			t.Error("after down: request_log is left")
		}

		e.step(t, 1)
		if got := indexes(t); got != 4 {
			t.Errorf("after up again: %d of the 4 indexes", got)
		}
		if err := record(t, nil); err != nil {
			t.Errorf("after up again: %v", err)
		}
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 13 {
			t.Errorf("version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// TestIntegrationAlertsOrgLastSeenIndex runs 0014 over an Organization with 90 days of Alerts: up adds
// alerts_org_last_seen_idx, through which the values seen of the severity label range over the last 14 days of the
// Organization's Alerts; down drops it; up again adds it.
func TestIntegrationAlertsOrgLastSeenIndex(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 13)
		e.exec(t, `INSERT INTO integrations (org_id, public_id, name, connection_mode, static_labels,
			duplicate_window_seconds, heartbeat_enabled, heartbeat_timeout_seconds, heartbeat_state, created_at,
			updated_at)
			SELECT id, i.public_id, i.public_id, 'webhook_only', '{}', 45, false, 300, 'not_configured',
				'2026-10-05', '2026-10-05'
			FROM organizations, (VALUES ('NT0000000000A1'), ('NT0000000000A2')) AS i (public_id)`)
		e.exec(t, `INSERT INTO alerts (org_id, integration_id, fingerprint, labels, annotations, status, starts_at,
			fired_at, first_seen_at, last_seen_at, updated_at)
			SELECT i.org_id, i.id, i.public_id || '-' || n, jsonb_build_object('severity', 'P' || n % 5), '{}',
				'firing', at, at, at, at, at
			FROM integrations i, generate_series(1, 3000) AS n,
				LATERAL (SELECT timestamptz '2026-10-05' - n * interval '43 minutes' AS at) seen`)
		e.exec(t, `ANALYZE alerts`)
		index := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM pg_indexes WHERE tablename = 'alerts'
				AND indexname = 'alerts_org_last_seen_idx' AND indexdef LIKE '%(org_id, last_seen_at)'`)
		}
		plan := func(t *testing.T) string {
			t.Helper()
			tx, err := e.d.Pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
			if _, err := tx.Exec(t.Context(), `SET LOCAL enable_seqscan = off`); err != nil {
				t.Fatal(err)
			}
			rows, err := tx.Query(t.Context(), `EXPLAIN SELECT (labels ->> 'severity')::text AS value,
				count(*)::bigint AS alerts
				FROM alerts
				WHERE org_id = (SELECT id FROM organizations) AND last_seen_at >= timestamptz '2026-09-21'
					AND labels ->> 'severity' <> ''
				GROUP BY 1 ORDER BY alerts DESC, value LIMIT 500`)
			if err != nil {
				t.Fatal(err)
			}
			var lines []string
			for rows.Next() {
				var l string
				if err := rows.Scan(&l); err != nil {
					t.Fatal(err)
				}
				lines = append(lines, l)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			return strings.Join(lines, "\n")
		}
		if got := index(t); got != 0 {
			t.Fatal("before 0014: alerts_org_last_seen_idx exists")
		}
		if p := plan(t); strings.Contains(p, "alerts_org_last_seen_idx") {
			t.Fatalf("before 0014: %s", p)
		}

		e.step(t, 1)
		if got := index(t); got != 1 {
			t.Errorf("after up: %d indexes", got)
		}
		if p := plan(t); !strings.Contains(p, "alerts_org_last_seen_idx") {
			t.Errorf("after up the values seen do not range over alerts_org_last_seen_idx:\n%s", p)
		}

		e.step(t, -1)
		if got := index(t); got != 0 {
			t.Error("after down: alerts_org_last_seen_idx is left")
		}

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 14 || index(t) != 1 {
			t.Errorf("up again: version %d, dirty %v, %v, %d indexes", v, dirty, err, index(t))
		}
	})
}

// TestIntegrationSnoozePresets runs 0015 over an existing Organization: up gives it workday_start 09:00 and week_start
// monday under validated CHECKs, which refuse 24:00, 9:00 and weekend and accept 08:30 with sunday; down drops both
// columns; up again gives the defaults back.
func TestIntegrationSnoozePresets(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 14)
		columns := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM information_schema.columns
				WHERE table_name = 'organizations' AND column_name IN ('workday_start', 'week_start')`)
		}
		settings := func(t *testing.T) string {
			t.Helper()
			var start, week string
			if err := e.d.Pool.QueryRow(t.Context(), `SELECT workday_start, week_start FROM organizations`).Scan(&start,
				&week); err != nil {
				t.Fatal(err)
			}
			return start + "|" + week
		}
		if got := columns(t); got != 0 {
			t.Fatal("before 0015: the columns exist")
		}

		e.step(t, 1)
		if got := settings(t); got != "09:00|monday" {
			t.Errorf("after up: %s", got)
		}
		if got := e.constraints(t, []string{"organizations"}, "organizations_w"); got !=
			"organizations.organizations_week_start_check:true organizations.organizations_workday_start_check:true" {
			t.Errorf("after up: constraints %s", got)
		}
		for _, set := range []string{"workday_start = '24:00'", "workday_start = '9:00'", "workday_start = '09:60'",
			"week_start = 'weekend'", "week_start = 'Monday'"} {
			_, err := e.d.Pool.Exec(t.Context(), `UPDATE organizations SET `+set)
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" {
				t.Errorf("%s: %v", set, err)
			}
		}
		e.exec(t, `UPDATE organizations SET workday_start = '08:30', week_start = 'sunday'`)
		if got := settings(t); got != "08:30|sunday" {
			t.Errorf("an accepted change: %s", got)
		}

		e.step(t, -1)
		if got := columns(t); got != 0 {
			t.Error("after down: the columns are left")
		}

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 15 || settings(t) != "09:00|monday" {
			t.Errorf("up again: version %d, dirty %v, %v, %s", v, dirty, err, settings(t))
		}
	})
}

// TestIntegrationSlackConnections runs 0016 over a database with a Mattermost and a Bridge Connection: up refuses
// nothing they hold and validates the replaced and the new CHECKs, so that a Slack Connection is accepted in socket
// mode with its app-level token and in http mode with its Slack signing secret, deleted without either, and refused
// without the secret of its mode, with an unknown event mode, with another type's address, or with a ciphertext
// without its key id, as another type with an event mode is; encrypted_values lists both new secrets; down deletes the
// Slack Connections and drops their columns, refusing the type again; up again works.
func TestIntegrationSlackConnections(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 15)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url, bridge_base_url,
			bridge_event_delivery, bridge_push_secret_ciphertext, bridge_push_secret_key_id, bot_token_ciphertext,
			bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at, updated_at)
			SELECT id, c.public_id, c.type, c.name, c.server, c.base, c.delivery, c.push, c.push_key, '\x01', 'k1',
			'2026-10-05', 1, 1, '2026-10-05', '2026-10-05'
			FROM organizations, (VALUES ('CN0000000000M1', 'mattermost', 'mm', 'http://mm', NULL, NULL, NULL, NULL),
				('CN0000000000B1', 'bridge', 'br', NULL, 'http://br', 'push', '\x02'::bytea, 'k1'))
				AS c (public_id, type, name, server, base, delivery, push, push_key)`)
		insert := func(t *testing.T, id, columns, values string) error {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO connections (org_id, public_id, type, name,
				bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds,
				created_at, updated_at`+columns+`)
				SELECT id, '`+id+`', 'slack', '`+id+`', '\x01', 'k1', '2026-10-05', 50, 60, '2026-10-05',
				'2026-10-05'`+values+` FROM organizations`)
			return err
		}
		refused := func(t *testing.T, name string, err error, constraint string) {
			t.Helper()
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" || pe.ConstraintName != constraint {
				t.Errorf("%s: %v", name, err)
			}
		}
		refused(t, "before 0016", insert(t, "CN0000000000S0", ``, ``), "connections_type_check")

		e.step(t, 1)
		if got := e.constraints(t, []string{"connections"}, "connections_"); !strings.Contains(got,
			"connections.connections_slack_app_token_check:true") ||
			!strings.Contains(got, "connections.connections_slack_signing_secret_check:true") ||
			!strings.Contains(got, "connections.connections_type_check:true") ||
			!strings.Contains(got, "connections.connections_type_fields_check:true") {
			t.Errorf("after up: constraints %s", got)
		}
		for _, ok := range []struct {
			name             string
			id, cols, values string
		}{
			{"socket", "CN0000000000S1", `, slack_event_mode, slack_app_token_ciphertext, slack_app_token_key_id,
				slack_signing_secret_ciphertext, slack_signing_secret_key_id`, `, 'socket', '\x03', 'k1', '\x04', 'k1'`},
			{"http", "CN0000000000S2", `, slack_event_mode, slack_signing_secret_ciphertext,
				slack_signing_secret_key_id`, `, 'http', '\x04', 'k1'`},
			{"deleted", "CN0000000000S3", `, slack_event_mode, deleted_at`, `, 'socket', '2026-10-06'`},
		} {
			if err := insert(t, ok.id, ok.cols, ok.values); err != nil {
				t.Errorf("%s: %v", ok.name, err)
			}
		}
		for _, bad := range []struct {
			name, cols, values, constraint string
		}{
			{"socket without app-level token", `, slack_event_mode, slack_signing_secret_ciphertext,
				slack_signing_secret_key_id`, `, 'socket', '\x04', 'k1'`, "connections_type_fields_check"},
			{"http without Slack signing secret", `, slack_event_mode, slack_app_token_ciphertext,
				slack_app_token_key_id`, `, 'http', '\x03', 'k1'`, "connections_type_fields_check"},
			{"no event mode", ``, ``, "connections_type_fields_check"},
			{"unknown event mode", `, slack_event_mode, slack_app_token_ciphertext, slack_app_token_key_id`,
				`, 'poll', '\x03', 'k1'`, "connections_type_fields_check"},
			{"a server URL", `, slack_event_mode, slack_app_token_ciphertext, slack_app_token_key_id,
				mattermost_server_url`, `, 'socket', '\x03', 'k1', 'http://mm'`, "connections_type_fields_check"},
			{"a bridge address", `, slack_event_mode, slack_app_token_ciphertext, slack_app_token_key_id,
				bridge_base_url`, `, 'socket', '\x03', 'k1', 'http://br'`, "connections_type_fields_check"},
			{"an app-level token without its key", `, slack_event_mode, slack_app_token_ciphertext`,
				`, 'socket', '\x03'`, "connections_slack_app_token_check"},
			{"a Slack signing secret without its key", `, slack_event_mode, slack_app_token_ciphertext,
				slack_app_token_key_id, slack_signing_secret_ciphertext`, `, 'socket', '\x03', 'k1', '\x04'`,
				"connections_slack_signing_secret_check"},
		} {
			refused(t, bad.name, insert(t, "CN0000000000S9", bad.cols, bad.values), bad.constraint)
		}
		_, err := e.d.Pool.Exec(t.Context(), `UPDATE connections SET slack_event_mode = 'socket'
			WHERE public_id = 'CN0000000000M1'`)
		refused(t, "a Mattermost Connection with an event mode", err, "connections_type_fields_check")
		if n := e.count(t, `SELECT count(*) FROM encrypted_values WHERE row_key = (SELECT id::text FROM connections
			WHERE public_id = 'CN0000000000S1') AND field IN ('connections.slack_app_token',
			'connections.slack_signing_secret')`); n != 2 {
			t.Errorf("encrypted_values lists %d Slack secrets", n)
		}

		e.step(t, -1)
		if n := e.count(t, `SELECT count(*) FROM connections WHERE type = 'slack'`); n != 0 {
			t.Errorf("after down: %d Slack Connections", n)
		}
		if n := e.count(t, `SELECT count(*) FROM information_schema.columns
			WHERE table_name = 'connections' AND column_name LIKE 'slack%'`); n != 0 {
			t.Errorf("after down: %d Slack columns", n)
		}
		if n := e.count(t, `SELECT count(*) FROM connections`); n != 2 {
			t.Errorf("after down: %d Connections", n)
		}
		if got := e.constraints(t, []string{"connections"}, "connections_type"); got !=
			"connections.connections_type_check:true connections.connections_type_fields_check:true" {
			t.Errorf("after down: constraints %s", got)
		}
		refused(t, "after down", insert(t, "CN0000000000S4", ``, ``), "connections_type_check")

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 16 {
			t.Errorf("up again: version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// TestIntegrationSlackDestinations runs 0017 over a database with Mattermost, Bridge and Slack Connections and a
// Mattermost and a Bridge Destination: up refuses nothing they hold and validates both CHECKs; a Slack Destination
// needs a Slack Connection and a channel id and takes none of the other types' columns, and the other types take no
// Slack column; down deletes the Slack Destinations with their places on Routes, their delivery events and their
// limiter buckets, drops the columns and refuses the type again; up again works.
func TestIntegrationSlackDestinations(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 16)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url, bridge_base_url,
			bridge_event_delivery, slack_event_mode, slack_app_token_ciphertext, slack_app_token_key_id,
			bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds,
			created_at, updated_at)
			SELECT id, c.public_id, c.type, c.name, c.server, c.base, c.delivery, c.mode, c.app, c.app_key, '\x01',
			'k1', '2026-10-05', 1, 1, '2026-10-05', '2026-10-05'
			FROM organizations, (VALUES
				('CN0000000000M1', 'mattermost', 'mm', 'http://mm', NULL, NULL, NULL, NULL, NULL),
				('CN0000000000B1', 'bridge', 'br', NULL, 'http://br', 'poll', NULL, NULL, NULL),
				('CN0000000000S1', 'slack', 'sl', NULL, NULL, NULL, 'socket', '\x03'::bytea, 'k1'))
				AS c (public_id, type, name, server, base, delivery, mode, app, app_key)`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, connection_id, mattermost_team_id,
			mattermost_channel_id, bridge_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at,
			updated_at)
			SELECT c.org_id, d.public_id, c.type, d.name, c.id, d.team, d.channel, d.bridge, '{}', 1, 1, 'healthy',
				'2026-10-05', '2026-10-05'
			FROM connections c JOIN (VALUES ('DS0000000000M1', 'mm', 'CN0000000000M1', 't1', 'ch1', NULL),
				('DS0000000000B1', 'br', 'CN0000000000B1', NULL, NULL, 'ch-br')) AS d (public_id, name, conn, team,
				channel, bridge) ON d.conn = c.public_id`)
		insert := func(t *testing.T, id, conn, typ, columns, values string) error {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO destinations (org_id, public_id, type, name,
				connection_id, mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at`+columns+`)
				SELECT c.org_id, '`+id+`', '`+typ+`', '`+id+`', c.id, '{}', 30, 60, 'healthy', '2026-10-05',
				'2026-10-05'`+values+` FROM connections c WHERE c.public_id = '`+conn+`'`)
			return err
		}
		refused := func(t *testing.T, name string, err error, code, constraint string) {
			t.Helper()
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != code || pe.ConstraintName != constraint {
				t.Errorf("%s: %v", name, err)
			}
		}
		refused(t, "before 0017", insert(t, "DS0000000000S0", "CN0000000000S1", "slack", ``, ``), "23514",
			"destinations_type_check")

		e.step(t, 1)
		if got := e.constraints(t, []string{"destinations"}, "destinations_type"); got !=
			"destinations.destinations_type_check:true destinations.destinations_type_fields_check:true" {
			t.Errorf("after up: constraints %s", got)
		}
		for _, ok := range []struct {
			name, id, cols, values string
		}{
			{"a channel and its name", "DS0000000000S1", `, slack_channel_id, slack_channel_name`,
				`, 'C0FAKEALERTS', 'alerts'`},
			{"a channel without a name", "DS0000000000S2", `, slack_channel_id`, `, 'G0FAKEOPS'`},
			{"deleted", "DS0000000000S3", `, slack_channel_id, slack_channel_name, deleted_at`,
				`, 'C0FAKEOLD', 'old', '2026-10-06'`},
		} {
			if err := insert(t, ok.id, "CN0000000000S1", "slack", ok.cols, ok.values); err != nil {
				t.Errorf("%s: %v", ok.name, err)
			}
		}
		for _, bad := range []struct {
			name, conn, typ, cols, values, code, constraint string
		}{
			{"no channel id", "CN0000000000S1", "slack", ``, ``, "23514", "destinations_type_fields_check"},
			{"a Mattermost team", "CN0000000000S1", "slack", `, slack_channel_id, mattermost_team_id`,
				`, 'C0FAKEALERTS', 't1'`, "23514", "destinations_type_fields_check"},
			{"a Telegram channel", "CN0000000000S1", "slack", `, slack_channel_id, telegram_channel_id`,
				`, 'C0FAKEALERTS', '@alerts'`, "23514", "destinations_type_fields_check"},
			{"a Bridge channel", "CN0000000000S1", "slack", `, slack_channel_id, bridge_channel_id`,
				`, 'C0FAKEALERTS', 'ch-br'`, "23514", "destinations_type_fields_check"},
			{"a webhook mode", "CN0000000000S1", "slack", `, slack_channel_id, webhook_mode`,
				`, 'C0FAKEALERTS', 'events'`, "23514", "destinations_type_fields_check"},
			{"through a Mattermost Connection", "CN0000000000M1", "slack", `, slack_channel_id`, `, 'C0FAKEALERTS'`,
				"23503", "destinations_connection_id_type_fkey"},
			{"a Bridge Destination with a Slack channel", "CN0000000000B1", "bridge",
				`, bridge_channel_id, slack_channel_id`, `, 'ch-br', 'C0FAKEALERTS'`, "23514",
				"destinations_type_fields_check"},
			{"a Mattermost Destination with a Slack name", "CN0000000000M1", "mattermost",
				`, mattermost_team_id, mattermost_channel_id, slack_channel_name`, `, 't1', 'ch2', 'alerts'`, "23514",
				"destinations_type_fields_check"},
		} {
			refused(t, bad.name, insert(t, "DS0000000000S9", bad.conn, bad.typ, bad.cols, bad.values), bad.code,
				bad.constraint)
		}
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000R1', 'r1', 1, false, '{}', 0, 0, false, '{}', 0, 10, 'en', false, 60, false, 60,
				60, false, '2026-10-05', '2026-10-05'
			FROM organizations`)
		e.exec(t, `INSERT INTO route_destinations (route_id, destination_id, org_id, added_at)
			SELECT r.id, d.id, d.org_id, '2026-10-05' FROM routes r, destinations d
			WHERE d.public_id IN ('DS0000000000S1', 'DS0000000000M1')`)
		e.exec(t, `CREATE TABLE delivery_events_p202610 PARTITION OF delivery_events
			FOR VALUES FROM ('2026-10-01 00:00:00+00') TO ('2026-11-01 00:00:00+00')`)
		e.exec(t, `INSERT INTO delivery_events (org_id, public_id, occurred_at, destination_id, kind, loudness)
			SELECT d.org_id, 'DE' || substr(d.public_id, 3), '2026-10-05 12:00:00+00', d.id, 'final_edit', 'quiet'
			FROM destinations d WHERE d.public_id IN ('DS0000000000S1', 'DS0000000000M1')`)
		e.exec(t, `INSERT INTO rate_limit_buckets (subject_kind, subject_id, org_id, tokens, refilled_at)
			SELECT 'destination', d.id, d.org_id, 1, '2026-10-05' FROM destinations d
			WHERE d.public_id IN ('DS0000000000S1', 'DS0000000000M1')`)

		e.step(t, -1)
		for what, sql := range map[string]string{
			"Slack Destinations": `SELECT count(*) FROM destinations WHERE public_id LIKE 'DS0000000000S%'`,
			"Slack columns": `SELECT count(*) FROM information_schema.columns
				WHERE table_name = 'destinations' AND column_name LIKE 'slack%'`,
		} {
			if n := e.count(t, sql); n != 0 {
				t.Errorf("after down: %d %s", n, what)
			}
		}
		for what, sql := range map[string]string{
			"Destinations":    `SELECT count(*) FROM destinations`,
			"Route places":    `SELECT count(*) FROM route_destinations`,
			"delivery events": `SELECT count(*) FROM delivery_events`,
			"limiter buckets": `SELECT count(*) FROM rate_limit_buckets`,
		} {
			want := 1
			if what == "Destinations" {
				want = 2
			}
			if n := e.count(t, sql); n != want {
				t.Errorf("after down: %d %s, want %d", n, what, want)
			}
		}
		if got := e.constraints(t, []string{"destinations"}, "destinations_type"); got !=
			"destinations.destinations_type_check:true destinations.destinations_type_fields_check:true" {
			t.Errorf("after down: constraints %s", got)
		}
		refused(t, "after down", insert(t, "DS0000000000S4", "CN0000000000S1", "slack", ``, ``), "23514",
			"destinations_type_check")

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 17 {
			t.Errorf("up again: version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// TestIntegrationSlackPressesAndLinks runs 0018 over a database whose partitioned timeline_entries and audit_log have
// a partition, with a Mattermost and a Slack Connection, a Mattermost link and a Mattermost request: before it the
// Transport slack and the messenger slack are refused; up adds the transport CHECK with slack to the parents and the
// partitions and validates it on all of them, dropping the old one, and replaces the messenger CHECKs under their
// names, validated, so that slack is accepted and an unknown Transport is not, a Slack link's identity space is
// slack:<connection id>, a Slack link needs a Slack Connection, a Slack request its target account, and the index of
// the per-target limit exists. Down deletes the Slack links and requests and restores the old CHECKs, the transport
// ones validated while no row has the Transport slack and NOT VALID once one has, which it keeps, refusing new Slack
// rows either way; up again works from both states.
func TestIntegrationSlackPressesAndLinks(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 17)
		for _, table := range []string{"timeline_entries", "audit_log"} {
			e.exec(t, fmt.Sprintf(`CREATE TABLE %s_p202610 PARTITION OF %s
				FOR VALUES FROM ('2026-10-01 00:00:00+00') TO ('2026-11-01 00:00:00+00')`, table, table))
		}
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, u.public_id, u.login, u.login, 'responder', 'local', 'active', '2026-10-05', '2026-10-05'
			FROM organizations, (VALUES ('SR0000000000A1', 'bob'), ('SR0000000000A2', 'vera')) AS u (public_id, login)`)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url, slack_event_mode,
			slack_signing_secret_ciphertext, slack_signing_secret_key_id, bot_token_ciphertext, bot_token_key_id,
			bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at, updated_at)
			SELECT id, c.public_id, c.type, c.name, c.server, c.mode, c.secret, c.secret_key, '\x01', 'k1',
			'2026-10-05', 1, 1, '2026-10-05', '2026-10-05'
			FROM organizations, (VALUES ('CN0000000000M1', 'mattermost', 'mm', 'http://mm', NULL, NULL, NULL),
				('CN0000000000S1', 'slack', 'sl', NULL, 'http', '\x04'::bytea, 'k1'))
				AS c (public_id, type, name, server, mode, secret, secret_key)`)
		n := 0
		transport := func(t *testing.T, transport string) error {
			t.Helper()
			n++
			if _, err := e.d.Pool.Exec(t.Context(), `INSERT INTO timeline_entries (org_id, public_id, alert_group_id,
				at, kind, system_event, actor_kind, actor_user_id, transport)
				SELECT id, $1, 1, '2026-10-05 12:00:00+00', 'system', 'muster_unavailable', 'user', 1, $2
				FROM organizations`, fmt.Sprintf("TE00000000%04d", n), transport); err != nil {
				return err
			}
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO audit_log (org_id, public_id, at, actor_kind,
				actor_user_id, transport, action) SELECT id, $1, '2026-10-05 12:00:00+00', 'user', 1, $2,
				'alert_group.acknowledged' FROM organizations`, fmt.Sprintf("AE00000000%04d", n), transport)
			return err
		}
		link := func(t *testing.T, publicID, login, messenger, conn, external string) error {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO account_links (org_id, public_id, user_id, messenger,
				connection_id, external_id, created_at)
				SELECT u.org_id, $1, u.id, $3, c.id, $5, '2026-10-05' FROM users u, connections c
				WHERE u.login = $2 AND c.public_id = $4`, publicID, login, messenger, conn, external)
			return err
		}
		request := func(t *testing.T, messenger, conn, target string, hash byte) error {
			t.Helper()
			n++
			var tgt any
			if target != "" {
				tgt = target
			}
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO account_link_requests (org_id, public_id, user_id,
				messenger, connection_id, secret_hash, target_external_id, created_at, expires_at)
				SELECT u.org_id, $1, u.id, $2, c.id, $3, $4, '2026-10-05', '2026-10-05 00:10'
				FROM users u, connections c WHERE u.login = 'bob' AND c.public_id = $5`,
				fmt.Sprintf("AR%012d", n), messenger, bytes.Repeat([]byte{hash}, 32), tgt, conn)
			return err
		}
		refusedBy := func(t *testing.T, name string, err error, constraint string) {
			t.Helper()
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.ConstraintName != constraint {
				t.Errorf("%s: refused by %v, want %s", name, err, constraint)
			}
		}
		transports := func(t *testing.T) string {
			t.Helper()
			return e.constraints(t, []string{"timeline_entries", "timeline_entries_p202610"},
				"timeline_entries_transport") + " " + e.constraints(t, []string{"audit_log", "audit_log_p202610"},
				"audit_log_transport")
		}
		transportChecks := func(version string, valid bool) string {
			return fmt.Sprintf("timeline_entries.timeline_entries_transport_%[1]s_check:%[2]v "+
				"timeline_entries_p202610.timeline_entries_transport_%[1]s_check:%[2]v "+
				"audit_log.audit_log_transport_%[1]s_check:%[2]v "+
				"audit_log_p202610.audit_log_transport_%[1]s_check:%[2]v", version, valid)
		}
		messengers := func(t *testing.T) string {
			t.Helper()
			return strings.TrimSpace(e.constraints(t, []string{"account_links"}, "account_links_messenger") + " " +
				e.constraints(t, []string{"account_link_requests"}, "account_link_requests_messenger") + " " +
				e.constraints(t, []string{"account_link_requests"}, "account_link_requests_slack"))
		}
		const oldMessengers = "account_links.account_links_messenger_check:true " +
			"account_link_requests.account_link_requests_messenger_check:true"
		const newMessengers = oldMessengers + " account_link_requests.account_link_requests_slack_target_check:true"
		index := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM pg_indexes WHERE tablename = 'account_link_requests'
				AND indexname = 'account_link_requests_slack_target_idx'`)
		}
		slackRows := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM account_links WHERE messenger = 'slack'`) +
				e.count(t, `SELECT count(*) FROM account_link_requests WHERE messenger = 'slack'`)
		}

		if err := transport(t, "bridge"); err != nil {
			t.Fatal(err)
		}
		if err := link(t, "AK0000000000M1", "bob", "mattermost", "CN0000000000M1", "u-bob"); err != nil {
			t.Fatal(err)
		}
		if err := request(t, "mattermost", "CN0000000000M1", "u-vera", 1); err != nil {
			t.Fatal(err)
		}
		if got := transports(t); got != transportChecks("v2", true) {
			t.Fatalf("before 0018: %s", got)
		}
		if got := messengers(t); got != oldMessengers || index(t) != 0 {
			t.Fatalf("before 0018: %s, %d indexes", got, index(t))
		}
		if err := transport(t, "slack"); err == nil {
			t.Error("before 0018: the Transport slack was accepted")
		}
		refusedBy(t, "before 0018, a Slack link", link(t, "AK0000000000S0", "bob", "slack", "CN0000000000S1",
			"U0FAKEBOB"), "account_links_messenger_check")
		refusedBy(t, "before 0018, a Slack request", request(t, "slack", "CN0000000000S1", "U0FAKEBOB", 2),
			"account_link_requests_messenger_check")

		e.step(t, 1)
		if got := transports(t); got != transportChecks("v3", true) {
			t.Errorf("after up: %s", got)
		}
		if got := messengers(t); got != newMessengers || index(t) != 1 {
			t.Errorf("after up: %s, %d indexes", got, index(t))
		}
		if err := link(t, "AK0000000000S1", "bob", "slack", "CN0000000000S1", "U0FAKEBOB"); err != nil {
			t.Fatalf("after up, a Slack link: %v", err)
		}
		if e.count(t, `SELECT count(*) FROM account_links al JOIN connections c ON c.id = al.connection_id
			WHERE al.public_id = 'AK0000000000S1' AND al.identity_space = 'slack:' || c.id::text`) != 1 {
			t.Error("after up: the Slack link's space is not slack:<connection id>")
		}
		refusedBy(t, "after up, a second link of the account", link(t, "AK0000000000S2", "vera", "slack",
			"CN0000000000S1", "U0FAKEBOB"), "account_links_account_key")
		if err := link(t, "AK0000000000S3", "vera", "slack", "CN0000000000M1", "U0FAKEVERA"); err == nil {
			t.Error("after up: a Slack link through a Mattermost Connection was accepted")
		}
		if err := request(t, "slack", "CN0000000000S1", "U0FAKEBOB", 3); err != nil {
			t.Errorf("after up, a Slack request: %v", err)
		}
		refusedBy(t, "after up, a Slack request without a target", request(t, "slack", "CN0000000000S1", "", 4),
			"account_link_requests_slack_target_check")
		if err := request(t, "slack", "CN0000000000M1", "U0FAKEBOB", 5); err == nil {
			t.Error("after up: a Slack request through a Mattermost Connection was accepted")
		}
		if err := request(t, "mattermost", "CN0000000000M1", "u-bob", 6); err != nil {
			t.Errorf("after up, a Mattermost request: %v", err)
		}
		if err := transport(t, "pigeon"); err == nil {
			t.Error("after up: an unknown Transport was accepted")
		}

		e.step(t, -1)
		if got := transports(t); got != transportChecks("v2", true) {
			t.Errorf("after down without slack rows: %s", got)
		}
		if got := messengers(t); got != oldMessengers || index(t) != 0 {
			t.Errorf("after down: %s, %d indexes", got, index(t))
		}
		if got := slackRows(t); got != 0 {
			t.Errorf("after down: %d Slack links and requests", got)
		}
		if got := e.count(t, `SELECT count(*) FROM account_links`) +
			e.count(t, `SELECT count(*) FROM account_link_requests`); got != 3 {
			t.Errorf("after down: %d links and requests, want the 3 of Mattermost", got)
		}
		refusedBy(t, "after down, a Slack link", link(t, "AK0000000000S4", "vera", "slack", "CN0000000000S1",
			"U0FAKEVERA"), "account_links_messenger_check")

		e.step(t, 1)
		if err := transport(t, "slack"); err != nil {
			t.Fatalf("after up: %v", err)
		}
		if err := link(t, "AK0000000000S5", "vera", "slack", "CN0000000000S1", "U0FAKEVERA"); err != nil {
			t.Fatalf("after up: %v", err)
		}
		e.step(t, -1)
		if got := transports(t); got != transportChecks("v2", false) {
			t.Errorf("after down with slack rows: %s", got)
		}
		if got := e.count(t, `SELECT count(*) FROM timeline_entries WHERE transport = 'slack'`) +
			e.count(t, `SELECT count(*) FROM audit_log WHERE transport = 'slack'`); got != 2 {
			t.Errorf("after down: %d rows with the Transport slack, want the 2 of history", got)
		}
		if got := slackRows(t); got != 0 {
			t.Errorf("after down: %d Slack links and requests", got)
		}
		if err := transport(t, "slack"); err == nil {
			t.Error("after down: the Transport slack was accepted")
		}
		if err := transport(t, "bridge"); err != nil {
			t.Errorf("after down: %v", err)
		}

		e.step(t, 1)
		if got := transports(t); got != transportChecks("v3", true) {
			t.Errorf("after up again: %s", got)
		}
		if got := messengers(t); got != newMessengers || index(t) != 1 {
			t.Errorf("after up again: %s, %d indexes", got, index(t))
		}
		if err := transport(t, "slack"); err != nil {
			t.Errorf("after up again: %v", err)
		}
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 18 {
			t.Errorf("version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// TestIntegrationRequestLogSocketEnvelopes runs 0019 over a Request log with a Slack Connection's records: before it an
// inbound record whose answer has a body but no status — the confirmation of a Socket Mode envelope — is refused by
// request_log_answer_check; up replaces the CHECK under its name, validated, so that such an inbound record is
// accepted while an outbound one is still refused, and an answer with a status still needs its headers and body, and
// headers still need a status. Down deletes the envelope records, keeping the others, and restores the old CHECK,
// validated, which refuses them again; up again accepts them.
func TestIntegrationRequestLogSocketEnvelopes(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 18)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, slack_event_mode,
			slack_app_token_ciphertext, slack_app_token_key_id, slack_app_token_updated_at, bot_token_ciphertext,
			bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at, updated_at)
			SELECT id, 'CN0000000000S1', 'slack', 'sl', 'socket', '\x01', 'k1', '2026-10-05', '\x02', 'k1',
				'2026-10-05', 1, 1, '2026-10-05', '2026-10-05'
			FROM organizations`)
		n := 0
		record := func(t *testing.T, set map[string]string) error {
			t.Helper()
			n++
			cols := map[string]string{
				"public_id": fmt.Sprintf("'RQ%012d'", n), "at": "'2026-10-05 12:00:00+00'", "direction": "'inbound'",
				"operation": "'interactive'", "method": "'WEBSOCKET'", "url": "'wss://wss-primary.slack.com/link/'",
				"request_headers": "'{}'", "request_body": `'{"envelope_id":"e1","type":"interactive"}'`,
				"request_body_bytes": "42", "request_body_truncated": "false", "status": "NULL",
				"response_headers": "NULL", "response_body": `'{"envelope_id":"e1"}'`, "response_body_bytes": "20",
				"response_body_truncated": "false", "latency_ms": "1", "via": "'direct'", "attempt": "1",
				"connection_id": "(SELECT id FROM connections WHERE public_id = 'CN0000000000S1')",
			}
			maps.Copy(cols, set)
			names, values := make([]string, 0, len(cols)), make([]string, 0, len(cols))
			for k, v := range cols {
				names, values = append(names, k), append(values, v)
			}
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO request_log (org_id, `+strings.Join(names, ", ")+`)
				SELECT id, `+strings.Join(values, ", ")+` FROM organizations`)
			return err
		}
		refused := func(t *testing.T, name string, err error) {
			t.Helper()
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.ConstraintName != "request_log_answer_check" {
				t.Errorf("%s: refused by %v, want request_log_answer_check", name, err)
			}
		}
		answered := map[string]string{"direction": "'outbound'", "operation": "'apps.connections.open'",
			"method": "'POST'", "url": "'https://slack.com/api/apps.connections.open'", "status": "200",
			"response_headers": "'{}'", "response_body": `'{"ok":true}'`}
		noAnswer := map[string]string{"direction": "'outbound'", "operation": "'apps.connections.open'",
			"method": "'POST'", "response_body": "NULL", "response_body_bytes": "0", "error_class": "'transient'",
			"error_code": "'connect_failed'", "error": "'connection refused'"}
		with := func(base map[string]string, kv ...string) map[string]string {
			out := maps.Clone(base)
			for i := 0; i+1 < len(kv); i += 2 {
				out[kv[i]] = kv[i+1]
			}
			return out
		}
		check := func(t *testing.T) string {
			t.Helper()
			return e.constraints(t, []string{"request_log"}, "request_log_answer")
		}
		const valid = "request_log.request_log_answer_check:true"
		envelopes := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM request_log WHERE status IS NULL AND response_body IS NOT NULL`)
		}
		for _, set := range []map[string]string{answered, noAnswer, with(answered, "direction", "'inbound'")} {
			if err := record(t, set); err != nil {
				t.Fatalf("before 0019: %v", err)
			}
		}
		if got := check(t); got != valid {
			t.Fatalf("before 0019: %s", got)
		}
		refused(t, "before 0019, an envelope", record(t, nil))

		e.step(t, 1)
		if got := check(t); got != valid {
			t.Errorf("after up: %s", got)
		}
		if err := record(t, nil); err != nil {
			t.Errorf("after up, an envelope: %v", err)
		}
		if err := record(t, map[string]string{"operation": "'events_api'", "via": "'proxy'"}); err != nil {
			t.Errorf("after up, an envelope through a proxy: %v", err)
		}
		if err := record(t, with(answered, "direction", "'inbound'")); err != nil {
			t.Errorf("after up, an answered inbound record: %v", err)
		}
		if err := record(t, noAnswer); err != nil {
			t.Errorf("after up, an outbound record without an answer: %v", err)
		}
		for _, tt := range []struct {
			name string
			set  map[string]string
		}{
			{"an outbound answer body without a status", with(noAnswer, "response_body", `'{"ok":true}'`,
				"error_code", "NULL")},
			{"a status without an answer body", with(answered, "response_body", "NULL")},
			{"a status without answer headers", with(answered, "response_headers", "NULL")},
			{"answer headers without a status", map[string]string{"response_headers": "'{}'"}},
			{"inbound answer headers without a status", map[string]string{"response_body": "NULL",
				"response_headers": "'{}'"}},
		} {
			refused(t, "after up, "+tt.name, record(t, tt.set))
		}
		if got := envelopes(t); got != 2 {
			t.Fatalf("after up: %d envelope records, want 2", got)
		}

		e.step(t, -1)
		if got := check(t); got != valid {
			t.Errorf("after down: %s", got)
		}
		if got := envelopes(t); got != 0 {
			t.Errorf("after down: %d envelope records", got)
		}
		if got := e.count(t, `SELECT count(*) FROM request_log`); got != 5 {
			t.Errorf("after down: %d records, want the 5 with a status or without an answer", got)
		}
		refused(t, "after down, an envelope", record(t, nil))

		e.step(t, 1)
		if got := check(t); got != valid {
			t.Errorf("after up again: %s", got)
		}
		if err := record(t, nil); err != nil {
			t.Errorf("after up again, an envelope: %v", err)
		}
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 19 {
			t.Errorf("version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// TestIntegrationOIDCGroupsClaimSeenAt runs 0020 over configured OIDC settings that carry the warning: up adds the
// nullable groups_claim_seen_at and keeps the row as it was; down drops the column; up again works.
func TestIntegrationOIDCGroupsClaimSeenAt(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 19)
		e.exec(t, `INSERT INTO oidc_settings (org_id, enabled, issuer_url, client_id, scopes, groups_claim,
			group_mappings, unmatched_role, sync_role, skip_totp_with_idp_mfa, groups_claim_missing_since, updated_at)
			SELECT id, true, 'https://idp.example.org', 'muster', '{}', 'groups', '[]', 'none', true, false,
				'2026-10-05', '2026-10-05'
			FROM organizations`)
		column := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM information_schema.columns
				WHERE table_name = 'oidc_settings' AND column_name = 'groups_claim_seen_at'`)
		}
		if got := column(t); got != 0 {
			t.Fatal("before 0020: the column exists")
		}

		e.step(t, 1)
		if got := e.count(t, `SELECT count(*) FROM oidc_settings
			WHERE groups_claim_seen_at IS NULL AND groups_claim_missing_since IS NOT NULL AND version = 1`); got != 1 {
			t.Errorf("after up: %d rows as they were, want 1", got)
		}
		e.exec(t, `UPDATE oidc_settings SET groups_claim_seen_at = '2026-10-06', groups_claim_missing_since = NULL`)

		e.step(t, -1)
		if got := column(t); got != 0 {
			t.Error("after down: the column is left")
		}

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 20 || column(t) != 1 {
			t.Errorf("up again: version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// TestIntegrationMinimumSeverity runs 0021 over a database at 20 whose Organization turned "critical is Urgent" off,
// with a Route marked urgent and a plain one: an open warning Alert Group of the urgent Route with a pending delivery,
// a critical Alert Group of the plain Route, a warning Alert Group of the plain Route, and a resolved warning Alert
// Group of the urgent Route. Up gives the urgent Route the Minimum severity critical, turns critical_is_urgent on and
// computes the level and urgency of the open Alert Groups and of their pending deliveries by the new rule, writing no
// Timeline entry, no delivery and no open_group_updates row; down drops the column and the table and leaves urgent
// and critical_is_urgent as up left them; up again works.
func TestIntegrationMinimumSeverity(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 20)
		e.exec(t, `UPDATE organizations SET critical_is_urgent = false`)
		e.exec(t, `INSERT INTO integrations (org_id, public_id, name, connection_mode, static_labels,
			duplicate_window_seconds, heartbeat_enabled, heartbeat_timeout_seconds, heartbeat_state, created_at,
			updated_at)
			SELECT id, 'NT0000000000A1', 'am', 'webhook_only', '{}', 45, false, 300, 'not_configured',
				'2026-10-05', '2026-10-05'
			FROM organizations`)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT o.id, r.public_id, r.name, r.position, r.urgent, '{alertname}', 0, 0, true, '{}', 0, 10, 'en',
				false, 60, false, 60, 60, false, '2026-10-05', '2026-10-05'
			FROM organizations o, (VALUES ('RT0000000000A1', 'urgent', 1, true),
				('RT0000000000P1', 'plain', 2, false)) AS r (public_id, name, position, urgent)`)
		e.exec(t, `INSERT INTO alerts (org_id, integration_id, fingerprint, labels, annotations, status, starts_at,
			fired_at, first_seen_at, last_seen_at, updated_at, severity_level)
			SELECT i.org_id, i.id, a.fp, '{}', '{}', 'firing', '2026-10-05', '2026-10-05', '2026-10-05',
				'2026-10-05', '2026-10-05', a.level
			FROM integrations i, (VALUES ('w1', 'warning'), ('i1', 'info'), ('c1', 'critical'), ('w2', 'warning'),
				('w3', 'warning')) AS a (fp, level)`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level,
			urgent, resolved_at, resolved_by_kind, resolve_reason, created_at, last_changed_at)
			SELECT r.org_id, g.public_id, g.number, r.id, '{alertname}', '{}', sha256(g.public_id::bytea), g.public_id,
				'{}', '{}', ARRAY[(SELECT id FROM integrations)], g.status, g.level, g.urgent,
				CASE WHEN g.status = 'resolved' THEN timestamptz '2026-10-05' END,
				CASE WHEN g.status = 'resolved' THEN 'system' END,
				CASE WHEN g.status = 'resolved' THEN 'resolved' END, '2026-10-05', '2026-10-05'
			FROM routes r JOIN (VALUES
				('AG00000000000A', 1, 'RT0000000000A1', 'firing', 'warning', true),
				('AG0000000000PC', 2, 'RT0000000000P1', 'firing', 'critical', false),
				('AG0000000000PW', 3, 'RT0000000000P1', 'firing', 'warning', false),
				('AG0000000000AR', 4, 'RT0000000000A1', 'resolved', 'warning', true))
				AS g (public_id, number, route, status, level, urgent) ON g.route = r.public_id`)
		e.exec(t, `INSERT INTO alert_group_alerts (org_id, alert_group_id, alert_id, episode, state, joined_at,
			starts_at, annotations, ended_at, resolve_reason)
			SELECT g.org_id, g.id, a.id, 1, m.state, '2026-10-05', '2026-10-05', '{}',
				CASE WHEN m.state = 'resolved' THEN timestamptz '2026-10-05' END,
				CASE WHEN m.state = 'resolved' THEN 'resolved' END
			FROM (VALUES ('AG00000000000A', 'w1', 'firing'), ('AG00000000000A', 'i1', 'firing'),
				('AG0000000000PC', 'c1', 'firing'), ('AG0000000000PW', 'w2', 'firing'),
				('AG0000000000AR', 'w3', 'resolved')) AS m (grp, fp, state)
			JOIN alert_groups g ON g.public_id = m.grp JOIN alerts a ON a.fingerprint = m.fp`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
			signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
			limiter_per_seconds, health, created_at, updated_at)
			SELECT id, 'DS0000000000W1', 'webhook', 'hook', 'events', '{}', '\x00', 'k1', '2026-10-05', '{}', 1, 1,
				'healthy', '2026-10-05', '2026-10-05'
			FROM organizations`)
		e.exec(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, urgent, next_attempt_at,
			created_at, updated_at)
			SELECT g.org_id, d.id, g.id, 'pending', false, '2026-10-05', '2026-10-05', '2026-10-05'
			FROM alert_groups g, destinations d WHERE g.public_id IN ('AG00000000000A', 'AG0000000000PC')`)
		groupsAre := func(t *testing.T, when, want string) {
			t.Helper()
			var got string
			if err := e.d.Pool.QueryRow(t.Context(), `SELECT string_agg(g.public_id || ':' || g.severity_level || ':' ||
					g.urgent || ':' || coalesce((SELECT string_agg(d.urgent::text, ',') FROM deliveries d
						WHERE d.alert_group_id = g.id), '-'), ' ' ORDER BY g.number)
				FROM alert_groups g`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("%s: alert groups\n%s\nwant\n%s", when, got, want)
			}
		}
		groupsAre(t, "before 0021", "AG00000000000A:warning:true:false AG0000000000PC:critical:false:false "+
			"AG0000000000PW:warning:false:- AG0000000000AR:warning:true:-")

		e.step(t, 1)
		after := "AG00000000000A:critical:true:true AG0000000000PC:critical:true:true " +
			"AG0000000000PW:warning:false:- AG0000000000AR:warning:true:-"
		groupsAre(t, "after up", after)
		for what, sql := range map[string]string{
			"the urgent Route with the Minimum severity critical": `SELECT count(*) FROM routes
				WHERE public_id = 'RT0000000000A1' AND urgent AND minimum_severity = 'critical'`,
			"the plain Route without a Minimum severity": `SELECT count(*) FROM routes
				WHERE public_id = 'RT0000000000P1' AND NOT urgent AND minimum_severity = 'none'`,
			"critical is Urgent on": `SELECT count(*) FROM organizations WHERE critical_is_urgent`,
			"two deliveries":        `SELECT count(*) FROM deliveries`,
		} {
			if n := e.count(t, sql); n != 1 && (what != "two deliveries" || n != 2) {
				t.Errorf("after up: %d rows of %s", n, what)
			}
		}
		for what, sql := range map[string]string{
			"Timeline entries":   `SELECT count(*) FROM timeline_entries`,
			"open group updates": `SELECT count(*) FROM open_group_updates`,
		} {
			if n := e.count(t, sql); n != 0 {
				t.Errorf("after up: %d %s", n, what)
			}
		}
		insert := func(t *testing.T, kind, route string) error {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind, route_id,
				requested_at) SELECT id, $1, (SELECT id FROM routes WHERE public_id = $2), '2026-10-05'
				FROM organizations`, kind, route)
			return err
		}
		refused := func(t *testing.T, name string, err error, code, constraint string) {
			t.Helper()
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != code || pe.ConstraintName != constraint {
				t.Errorf("%s: %v", name, err)
			}
		}
		if err := insert(t, "route_minimum_severity", "RT0000000000P1"); err != nil {
			t.Errorf("a row of the kind route_minimum_severity: %v", err)
		}
		refused(t, "a row of an unknown kind", insert(t, "button_set", "RT0000000000P1"), "23514",
			"open_group_updates_kind_check")
		refused(t, "a row of route_minimum_severity without a Route", insert(t, "route_minimum_severity", ""),
			"23514", "open_group_updates_scope_check")
		if _, err := e.d.Pool.Exec(t.Context(), `UPDATE routes SET minimum_severity = 'info'`); err == nil {
			t.Error("a Minimum severity info was accepted")
		}
		if n := e.count(t, `SELECT count(*) FROM pg_indexes WHERE tablename = 'open_group_updates'
			AND indexname = 'open_group_updates_due_idx' AND indexdef LIKE '%(org_id, requested_at, id)'`); n != 1 {
			t.Error("after up: no open_group_updates_due_idx")
		}

		e.step(t, -1)
		for what, sql := range map[string]string{
			"open_group_updates": `SELECT count(*) FROM pg_class WHERE relname = 'open_group_updates'`,
			"routes.minimum_severity": `SELECT count(*) FROM information_schema.columns
				WHERE table_name = 'routes' AND column_name = 'minimum_severity'`,
		} {
			if n := e.count(t, sql); n != 0 {
				t.Errorf("after down: %s is left", what)
			}
		}
		if n := e.count(t, `SELECT count(*) FROM routes WHERE urgent`); n != 1 {
			t.Errorf("after down: %d Routes marked urgent, want 1", n)
		}
		if n := e.count(t, `SELECT count(*) FROM organizations WHERE critical_is_urgent`); n != 1 {
			t.Error("after down: critical is Urgent is off")
		}
		groupsAre(t, "after down", after)

		e.step(t, 1)
		groupsAre(t, "up again", after)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 21 {
			t.Errorf("up again: version %d, dirty %v, %v", v, dirty, err)
		}
		if n := e.count(t, `SELECT count(*) FROM routes WHERE minimum_severity = 'critical'`); n != 1 {
			t.Errorf("up again: %d Routes with the Minimum severity critical, want 1", n)
		}
	})
}

// TestIntegrationTeams runs 0022 over an Organization whose working day starts at 20:00: up gives it the working days
// Monday to Friday and the end 23:59, validates the CHECKs that keep the end later than the start, seeds teams:read
// for every Role and teams:write for Admins — 33, 13 and 9 Permissions — and refuses a Team whose slug breaks
// team.slug_format or whose Working hours do not end later than they start; down drops the Teams, the owning Teams,
// the Working hours and the Permissions with the grants of Personal access tokens; up again works.
func TestIntegrationTeams(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 21)
		e.exec(t, `UPDATE organizations SET workday_start = '20:00'`)
		// A second Organization starts its working day at 23:59, the latest HH:MM: no later end exists, so 0022 moves
		// its start to 23:58.
		e.exec(t, `INSERT INTO organizations (public_id, name, time_zone, severity_label, severity_mapping,
			severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days,
			retention_alert_details_days, retention_alert_group_summaries_days, retention_audit_log_days, totp_required,
			oidc_token_grace_seconds, created_at, updated_at, workday_start)
			VALUES ('RG0000000000AB', 'Late', 'UTC', 'severity', '[]', '[]', true, '{}', 14, 90, 730, 365, 'nobody',
			604800, '2026-10-05', '2026-10-05', '23:59')`)

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 22 {
			t.Fatalf("version %d, dirty %v, %v", v, dirty, err)
		}
		if got := e.count(t, `SELECT count(*) FROM organizations WHERE workday_start = '20:00'
			AND workday_end = '23:59' AND version = 2 AND working_days = '{monday,tuesday,wednesday,thursday,friday}'`); got != 1 {
			t.Errorf("after up: %d Organizations with the late working day, want 1", got)
		}
		if got := e.count(t, `SELECT count(*) FROM organizations WHERE public_id = 'RG0000000000AB'
			AND workday_start = '23:58' AND workday_end = '23:59' AND version = 2`); got != 1 {
			t.Errorf("after up: the working day that started at 23:59 is not 23:58 to 23:59")
		}
		e.exec(t, `DELETE FROM organizations WHERE public_id = 'RG0000000000AB'`)
		if got := e.constraints(t, []string{"organizations"}, "organizations_work"); got !=
			"organizations.organizations_workday_end_check:true organizations.organizations_workday_order_check:true "+
				"organizations.organizations_workday_start_check:true "+
				"organizations.organizations_working_days_check:true" {
			t.Errorf("constraints %s", got)
		}
		for role, want := range map[string]int{"admin": 33, "responder": 13, "viewer": 9} {
			if got := e.count(t, `SELECT count(*) FROM role_permissions WHERE role = '`+role+`'`); got != want {
				t.Errorf("%s has %d Permissions, want %d", role, got, want)
			}
		}
		if _, err := e.d.Pool.Exec(t.Context(), `UPDATE organizations SET workday_end = '19:00'`); err == nil {
			t.Error("an end before the start was stored")
		}
		n := 0
		team := func(slug string, end *string) error {
			n++
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO teams (org_id, public_id, name, slug, own_working_hours,
				working_days, working_start, working_end, working_time_zone, created_at, updated_at)
				SELECT id, $1, $2, $2, true, '{monday}', '09:00', $3, 'UTC', now(), now() FROM organizations`,
				fmt.Sprintf("TM%012d", n), slug, end)
			return err
		}
		evening, morning := "18:00", "08:00"
		if err := team("payments", nil); err == nil {
			t.Error("own Working hours without an end were stored")
		}
		for _, slug := range []string{"Payments", "-x", strings.Repeat("a", 64)} {
			if err := team(slug, &evening); err == nil {
				t.Errorf("the slug %q was stored", slug)
			}
		}
		if err := team("search", &morning); err == nil {
			t.Error("Working hours that end before they start were stored")
		}
		if err := team(strings.Repeat("a", 63), &evening); err != nil {
			t.Fatal(err)
		}
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000AA', 'u', 'u', 'viewer', 'local', 'active', now(), now() FROM organizations`)
		e.exec(t, `INSERT INTO api_tokens (org_id, public_id, kind, user_id, name, token_hash, created_at)
			SELECT o.id, 'PT0000000000AA', 'personal', u.id, 't', sha256('t'), now() FROM organizations o, users u`)
		e.exec(t, `INSERT INTO api_token_permissions (api_token_id, org_id, permission)
			SELECT id, org_id, 'teams:read' FROM api_tokens`)

		e.step(t, -1)
		if got := e.count(t, `SELECT count(*) FROM information_schema.columns
			WHERE column_name IN ('owning_team_id', 'working_days', 'workday_end')`) +
			e.count(t, `SELECT count(*) FROM permissions WHERE name LIKE 'teams:%'`) +
			e.count(t, `SELECT count(*) FROM pg_class WHERE relname IN ('teams', 'team_users')`); got != 0 {
			t.Errorf("after down: %d columns, Permissions or tables are left", got)
		}

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 22 {
			t.Errorf("up again: version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// TestIntegrationButtonSets runs 0023 over a database whose Organization, Destination and open_group_updates row of the
// kind route_minimum_severity a replica of 0.1 wrote: up gives the Organization every button and the Destination "As
// in the Organization", keeps the row, validates every new CHECK and the foreign key and drops the old kind CHECK, so
// that the rows of destination_buttons, with a Destination, and organization_buttons are taken and an unknown kind, a
// destination_buttons without a Destination and sets of the wrong JSON type are not; a replica of 0.1 still inserts
// its Organizations and Destinations without the columns. Down deletes the rows of the new kinds, keeps the older row,
// drops the columns and restores the old kind CHECK, validated; up again works. The versions are reached by number,
// so that the test holds whichever migration precedes 0023.
func TestIntegrationButtonSets(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 22)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000B1', 'r', 1, false, '{alertname}', 0, 0, true, '{3600}', 0, 10, 'en', false, 60,
				false, 60, 60, false, '2026-10-26', '2026-10-26'
			FROM organizations`)
		hook := func(publicID, name string) string {
			return `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
				signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
				limiter_per_seconds, health, created_at, updated_at)
				SELECT id, '` + publicID + `', 'webhook', '` + name + `', 'events', '{}', '\x00', 'k1', '2026-10-26',
					'{}', 1, 1, 'healthy', '2026-10-26', '2026-10-26'
				FROM organizations`
		}
		e.exec(t, hook("DS0000000000B1", "hook"))
		e.exec(t, `INSERT INTO open_group_updates (org_id, kind, route_id, requested_at)
			SELECT id, 'route_minimum_severity', (SELECT id FROM routes), '2026-10-26' FROM organizations`)
		insert := func(t *testing.T, kind string, destination bool) error {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind, destination_id,
				requested_at)
				SELECT id, $1, CASE WHEN $2::boolean THEN (SELECT id FROM destinations LIMIT 1) END, '2026-10-26'
				FROM organizations`, kind, destination)
			return err
		}
		organizationButtons := func(t *testing.T) string {
			t.Helper()
			var got string
			if err := e.d.Pool.QueryRow(t.Context(), `SELECT buttons::text FROM organizations`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			return got
		}
		refused := func(t *testing.T, name string, err error, constraint string) {
			t.Helper()
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" || pe.ConstraintName != constraint {
				t.Errorf("%s: %v", name, err)
			}
		}

		if err := e.mm.Migrate(23); err != nil {
			t.Fatalf("up to 23: %v", err)
		}
		if got := organizationButtons(t); got != `{"all": true}` {
			t.Errorf("after up: the organization's buttons %s", got)
		}
		if n := e.count(t, `SELECT count(*) FROM destinations WHERE buttons IS NULL`); n != 1 {
			t.Errorf("after up: %d destinations as in the organization, want 1", n)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates WHERE kind = 'route_minimum_severity'
			AND destination_id IS NULL`); n != 1 {
			t.Errorf("after up: %d rows of route_minimum_severity, want 1", n)
		}
		want := "open_group_updates.open_group_updates_destination_id_fkey:true " +
			"open_group_updates.open_group_updates_destination_scope_check:true " +
			"open_group_updates.open_group_updates_kind_v2_check:true"
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_d") + " " +
			e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind"); got != want {
			t.Errorf("after up: constraints\n%s\nwant\n%s", got, want)
		}
		if got := e.constraints(t, []string{"organizations", "destinations"}, "%buttons"); got !=
			"destinations.destinations_buttons_check:true organizations.organizations_buttons_check:true" {
			t.Errorf("after up: the checks of the sets %s", got)
		}
		for _, kind := range []string{"destination_buttons", "organization_buttons"} {
			if err := insert(t, kind, kind == "destination_buttons"); err != nil {
				t.Errorf("a row of %s: %v", kind, err)
			}
		}
		refused(t, "a row of destination_buttons without a destination", insert(t, "destination_buttons", false),
			"open_group_updates_destination_scope_check")
		refused(t, "a row of an unknown kind", insert(t, "button_set", false), "open_group_updates_kind_v2_check")
		_, err := e.d.Pool.Exec(t.Context(), `UPDATE organizations SET buttons = '[]'`)
		refused(t, "the organization's set as an array", err, "organizations_buttons_check")
		_, err = e.d.Pool.Exec(t.Context(), `UPDATE destinations SET buttons = '{"all": true}'`)
		refused(t, "a destination's set as an object", err, "destinations_buttons_check")
		e.exec(t, `UPDATE organizations SET buttons = '{"all": false, "items": [{"button": "acknowledge"}]}'`)
		e.exec(t, `UPDATE destinations SET buttons = '[{"button": "resolve"}]'`)
		e.exec(t, hook("DS0000000000B2", "hook of 0.1"))
		if n := e.count(t, `SELECT count(*) FROM destinations WHERE public_id = 'DS0000000000B2'
			AND buttons IS NULL`); n != 1 {
			t.Error("after up: a destination written as 0.1 writes it is not as in the organization")
		}

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v >= 23 {
			t.Errorf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		for what, sql := range map[string]string{
			"organizations.buttons": `SELECT count(*) FROM information_schema.columns
				WHERE table_name = 'organizations' AND column_name = 'buttons'`,
			"destinations.buttons": `SELECT count(*) FROM information_schema.columns
				WHERE table_name = 'destinations' AND column_name = 'buttons'`,
			"open_group_updates.destination_id": `SELECT count(*) FROM information_schema.columns
				WHERE table_name = 'open_group_updates' AND column_name = 'destination_id'`,
			"the rows of the new kinds": `SELECT count(*) FROM open_group_updates
				WHERE kind <> 'route_minimum_severity'`,
		} {
			if n := e.count(t, sql); n != 0 {
				t.Errorf("after down: %s is left", what)
			}
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 1 {
			t.Errorf("after down: %d rows, want the row of route_minimum_severity", n)
		}
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind"); got !=
			"open_group_updates.open_group_updates_kind_check:true" {
			t.Errorf("after down: the kind checks %s", got)
		}
		refused(t, "a row of organization_buttons after down", func() error {
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind, requested_at)
				SELECT id, 'organization_buttons', '2026-10-26' FROM organizations`)
			return err
		}(), "open_group_updates_kind_check")

		if err := e.mm.Migrate(23); err != nil {
			t.Fatalf("up again: %v", err)
		}
		if got := organizationButtons(t); got != `{"all": true}` {
			t.Errorf("up again: the organization's buttons %s", got)
		}
	})
}

// TestIntegrationTeamLabelAndMatchers runs 0024 over a database at 23 with an Alert Group, a Timeline entry and an
// outgoing webhook event of 0023: up gives the Organization the Team label team and teams_version 0, the Alert Group no
// unknown values, keeps the rows, validates the _v2 CHECKs on the parent and the partition of timeline_entries and on
// webhook_events and drops the old ones, so that team_joined (kind alerts, with its Team and rule) and
// unknown_team_value (kind system, with the same system_event and the value) are taken in both tables, in the right
// kind only, and an unknown event, rule or Team label is not; the Teams of Alerts and Alert Groups take one row per
// Team with the rule label or a matcher. Down deletes the rows of the two events, keeps the older ones, drops the new
// tables and columns and restores the old CHECKs, validated; up again works.
func TestIntegrationTeamLabelAndMatchers(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 23)
		e.exec(t, `CREATE TABLE timeline_entries_p202610 PARTITION OF timeline_entries
			FOR VALUES FROM ('2026-10-01 00:00:00+00') TO ('2026-11-01 00:00:00+00')`)
		e.exec(t, `INSERT INTO integrations (org_id, public_id, name, connection_mode, static_labels,
			duplicate_window_seconds, heartbeat_enabled, heartbeat_timeout_seconds, heartbeat_state, created_at,
			updated_at)
			SELECT id, 'NT0000000000T1', 'am', 'webhook_only', '{}', 45, false, 300, 'not_configured', '2026-10-30',
				'2026-10-30'
			FROM organizations`)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000T1', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', false, 60,
				false, 60, 60, false, '2026-10-30', '2026-10-30'
			FROM organizations`)
		e.exec(t, `INSERT INTO alerts (org_id, integration_id, fingerprint, labels, annotations, status, starts_at,
			fired_at, first_seen_at, last_seen_at, updated_at)
			SELECT org_id, id, 'a1', '{"team":"payments"}', '{}', 'firing', '2026-10-30', '2026-10-30', '2026-10-30',
				'2026-10-30', '2026-10-30'
			FROM integrations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000T1', 1, id, '{alertname}', '{}', sha256('t1'), 't', '{}', '{}',
				ARRAY[(SELECT id FROM integrations)], 'firing', 'warning', false, '2026-10-30', '2026-10-30'
			FROM routes`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
			signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
			limiter_per_seconds, health, created_at, updated_at)
			SELECT id, 'DS0000000000T1', 'webhook', 'hook', 'events', '{}', '\x00', 'k1', '2026-10-30', '{}', 1, 1,
				'healthy', '2026-10-30', '2026-10-30'
			FROM organizations`)
		n := 0
		// entry records a lifecycle event of the kind, with the system event, Team, rule and value of extra.
		entry := func(t *testing.T, event, kind, extra string) error {
			t.Helper()
			n++
			columns, values := "", ""
			if extra != "" {
				parts := strings.SplitN(extra, "|", 2)
				columns, values = ", "+parts[0], ", "+parts[1]
			}
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO timeline_entries (org_id, public_id, alert_group_id, at,
				kind, event, event_seq, loudness, actor_kind, transport`+columns+`)
				SELECT org_id, $1, id, '2026-10-30 12:00:00+00', $2, $3, $4, 'quiet', 'system', 'system'`+values+`
				FROM alert_groups`, fmt.Sprintf("TE0000000%05d", n), kind, event, n)
			return err
		}
		hook := func(t *testing.T, event string) error {
			t.Helper()
			n++
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO webhook_events (org_id, destination_id, alert_group_id,
				sequence, webhook_id, event, notify, occurred_at, body, state, next_attempt_at, created_at)
				SELECT g.org_id, d.id, g.id, $1, $2, $3, false, '2026-10-30', '{}', 'pending', '2026-10-30',
					'2026-10-30'
				FROM alert_groups g, destinations d`, n, fmt.Sprintf("wh-%d", n), event)
			return err
		}
		refused := func(t *testing.T, name string, err error, constraint string) {
			t.Helper()
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" || pe.ConstraintName != constraint {
				t.Errorf("%s: %v", name, err)
			}
		}
		if err := entry(t, "created", "status", ""); err != nil {
			t.Fatal(err)
		}
		if err := hook(t, "created"); err != nil {
			t.Fatal(err)
		}
		refused(t, "team_joined before 0024", entry(t, "team_joined", "alerts", ""), "timeline_entries_event_check")
		refused(t, "a webhook event team_joined before 0024", hook(t, "team_joined"), "webhook_events_event_check")
		checks := func(t *testing.T) string {
			t.Helper()
			return e.constraints(t, []string{"timeline_entries", "timeline_entries_p202610"}, "timeline_entries_event") +
				" " + e.constraints(t, []string{"timeline_entries", "timeline_entries_p202610"},
				"timeline_entries_system") + " " + e.constraints(t, []string{"webhook_events"}, "webhook_events_event")
		}
		old := "timeline_entries.timeline_entries_event_check:true timeline_entries.timeline_entries_event_kind_check:true " +
			"timeline_entries_p202610.timeline_entries_event_check:true " +
			"timeline_entries_p202610.timeline_entries_event_kind_check:true " +
			"timeline_entries.timeline_entries_system_check:true " +
			"timeline_entries.timeline_entries_system_event_check:true " +
			"timeline_entries_p202610.timeline_entries_system_check:true " +
			"timeline_entries_p202610.timeline_entries_system_event_check:true " +
			"webhook_events.webhook_events_event_check:true"
		if got := checks(t); got != old {
			t.Fatalf("before 0024: constraints\n%s\nwant\n%s", got, old)
		}

		e.step(t, 1)
		v2 := "timeline_entries.timeline_entries_event_kind_v2_check:true " +
			"timeline_entries.timeline_entries_event_v2_check:true " +
			"timeline_entries_p202610.timeline_entries_event_kind_v2_check:true " +
			"timeline_entries_p202610.timeline_entries_event_v2_check:true " +
			"timeline_entries.timeline_entries_system_event_v2_check:true " +
			"timeline_entries.timeline_entries_system_v2_check:true " +
			"timeline_entries_p202610.timeline_entries_system_event_v2_check:true " +
			"timeline_entries_p202610.timeline_entries_system_v2_check:true " +
			"webhook_events.webhook_events_event_v2_check:true"
		if got := checks(t); got != v2 {
			t.Errorf("after up: constraints\n%s\nwant\n%s", got, v2)
		}
		for what, sql := range map[string]string{
			"the Team label team": `SELECT count(*) FROM organizations WHERE team_label = 'team' AND teams_version = 0`,
			"no unknown values":   `SELECT count(*) FROM alert_groups WHERE unknown_team_values = '{}'`,
			"the entry of 0023":   `SELECT count(*) FROM timeline_entries WHERE event = 'created'`,
			"the event of 0023":   `SELECT count(*) FROM webhook_events WHERE event = 'created'`,
			"the validated label check": `SELECT count(*) FROM pg_constraint
				WHERE conname = 'organizations_team_label_check' AND convalidated`,
		} {
			if got := e.count(t, sql); got != 1 {
				t.Errorf("after up: %d rows of %s", got, what)
			}
		}
		e.exec(t, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
			SELECT id, 'TM0000000000T1', 'Payments', 'payments', '2026-10-30', '2026-10-30' FROM organizations`)
		const team = `team_id, team_rule|(SELECT id FROM teams), 'label'`
		for name, err := range map[string]error{
			"team_joined":              entry(t, "team_joined", "alerts", team),
			"team_joined by a matcher": entry(t, "team_joined", "alerts", `team_id, team_rule, team_matcher|(SELECT id FROM teams), 'matcher', 'pod=~"x"'`),
			"unknown_team_value": entry(t, "unknown_team_value", "system",
				`system_event, team_value|'unknown_team_value', 'Payments'`),
			"a webhook event team_joined":        hook(t, "team_joined"),
			"a webhook event unknown_team_value": hook(t, "unknown_team_value"),
		} {
			if err != nil {
				t.Errorf("after up, %s: %v", name, err)
			}
		}
		refused(t, "team_joined of kind system", entry(t, "team_joined", "system", `system_event|'unknown_team_value'`),
			"timeline_entries_event_kind_v2_check")
		refused(t, "unknown_team_value of kind alerts", entry(t, "unknown_team_value", "alerts", ""),
			"timeline_entries_event_kind_v2_check")
		refused(t, "unknown_team_value as moved_to_default_route", entry(t, "unknown_team_value", "system",
			`system_event|'moved_to_default_route'`), "timeline_entries_system_v2_check")
		refused(t, "an unknown rule", entry(t, "team_joined", "alerts", `team_id, team_rule|(SELECT id FROM teams), 'x'`),
			"timeline_entries_team_rule_check")
		refused(t, "an unknown event", entry(t, "team_left", "alerts", ""), "timeline_entries_event_kind_v2_check")
		refused(t, "an unknown webhook event", hook(t, "team_left"), "webhook_events_event_v2_check")
		_, err := e.d.Pool.Exec(t.Context(), `UPDATE organizations SET team_label = 'team-name'`)
		refused(t, "a Team label that is no label name", err, "organizations_team_label_check")
		e.exec(t, `INSERT INTO team_matchers (org_id, team_id, label, op, value, position)
			SELECT org_id, id, 'pod', '=~', 'x', 0 FROM teams`)
		e.exec(t, `INSERT INTO alert_teams (org_id, alert_id, team_id, rule, matcher)
			SELECT a.org_id, a.id, t.id, 'matcher', 'pod=~"x"' FROM alerts a, teams t`)
		e.exec(t, `UPDATE alerts SET unknown_team_value = 'Payments'`)
		e.exec(t, `INSERT INTO alert_group_teams (org_id, alert_group_id, team_id, rule, joined_at)
			SELECT g.org_id, g.id, t.id, 'label', '2026-10-30' FROM alert_groups g, teams t`)
		_, err = e.d.Pool.Exec(t.Context(), `INSERT INTO alert_group_teams (org_id, alert_group_id, team_id, rule,
			joined_at) SELECT g.org_id, g.id, t.id, 'label', '2026-10-30' FROM alert_groups g, teams t`)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23505" {
			t.Errorf("a Team twice in an Alert Group: %v", err)
		}
		_, err = e.d.Pool.Exec(t.Context(), `UPDATE alert_group_teams SET matcher = 'pod=~"x"'`)
		refused(t, "a matcher with the rule label", err, "alert_group_teams_matcher_check")
		_, err = e.d.Pool.Exec(t.Context(), `UPDATE alert_teams SET matcher = NULL`)
		refused(t, "the rule matcher without a matcher", err, "alert_teams_matcher_check")
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname = 'alert_group_teams_team_idx'
			AND indexdef LIKE '%(org_id, team_id, alert_group_id)'`); got != 1 {
			t.Error("after up: no alert_group_teams_team_idx")
		}

		e.step(t, -1)
		if got := checks(t); got != old {
			t.Errorf("after down: constraints\n%s\nwant\n%s", got, old)
		}
		for what, sql := range map[string]string{
			"the entries of the new events": `SELECT count(*) FROM timeline_entries
				WHERE event IN ('team_joined', 'unknown_team_value')`,
			"the webhook events of the new events": `SELECT count(*) FROM webhook_events
				WHERE event IN ('team_joined', 'unknown_team_value')`,
			"the new tables": `SELECT count(*) FROM pg_class
				WHERE relname IN ('team_matchers', 'alert_teams', 'alert_group_teams')`,
			"the new columns": `SELECT count(*) FROM information_schema.columns
				WHERE (table_name = 'organizations' AND column_name IN ('team_label', 'teams_version'))
				   OR (table_name = 'alerts' AND column_name = 'unknown_team_value')
				   OR (table_name = 'alert_groups' AND column_name = 'unknown_team_values')
				   OR (table_name = 'timeline_entries' AND column_name LIKE 'team_%')`,
		} {
			if got := e.count(t, sql); got != 0 {
				t.Errorf("after down: %d %s are left", got, what)
			}
		}
		if got := e.count(t, `SELECT count(*) FROM timeline_entries`) + e.count(t, `SELECT count(*) FROM webhook_events`); got != 2 {
			t.Errorf("after down: %d rows, want the entry and the event of 0023", got)
		}
		refused(t, "team_joined after down", entry(t, "team_joined", "alerts", ""), "timeline_entries_event_check")

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 24 || checks(t) != v2 {
			t.Errorf("up again: version %d, dirty %v, %v, constraints %s", v, dirty, err, checks(t))
		}
	})
}

// TestIntegrationSchedules runs 0025 over a database with a Team, a User and a Service account: up seeds the three
// Permissions — 36, 15 and 10 for Admin, Responder and Viewer — and the tables take a Schedule with a Rotation layer of
// each Shift length, its people and an Override, while the CHECKs refuse a second main Schedule of the Team, a name
// taken ignoring case, shift_seconds without hours or not whole hours, a weekly layer without its day, limits whose
// end equals their start or with a time and no days, an Override that ends when it starts and one made by both a User
// and a Service account; deleting a Schedule deletes its layers and Overrides. Down drops the tables and the
// Permissions, those of tokens included, and keeps the Team; up again works. The versions are reached by number.
func TestIntegrationSchedules(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 24)
		e.exec(t, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
			SELECT id, 'TM0000000000AA', 'Payments', 'payments', '2026-10-31', '2026-10-31' FROM organizations`)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000AA', 'petr', 'Petr', 'responder', 'local', 'active', now(), now()
			FROM organizations`)
		e.exec(t, `INSERT INTO service_accounts (org_id, public_id, name, role, status, created_at, updated_at)
			SELECT id, 'SA0000000000AA', 'ci', 'admin', 'active', now(), now() FROM organizations`)

		if err := e.mm.Migrate(25); err != nil {
			t.Fatalf("up to 25: %v", err)
		}
		for role, want := range map[string]int{"admin": 36, "responder": 15, "viewer": 10} {
			if got := e.count(t, `SELECT count(*) FROM role_permissions WHERE role = '`+role+`'`); got != want {
				t.Errorf("%s has %d Permissions, want %d", role, got, want)
			}
		}
		schedule := func(publicID, name string, main bool) error {
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO schedules (org_id, public_id, team_id, name, time_zone,
				main, created_at, updated_at)
				SELECT o.id, $1, t.id, $2, 'Europe/Berlin', $3, now(), now() FROM organizations o, teams t`,
				publicID, name, main)
			return err
		}
		if err := schedule("SC0000000000AA", "Main", true); err != nil {
			t.Fatal(err)
		}
		if err := schedule("SC0000000000BB", "Second", true); err == nil {
			t.Error("a second main schedule of the team was stored")
		}
		if err := schedule("SC0000000000CC", "MAIN", false); err == nil {
			t.Error("a name taken ignoring case was stored")
		}
		if err := schedule("SC0000000000DD", "Second", false); err != nil {
			t.Fatal(err)
		}
		n := 0
		layer := func(length string, seconds *int, day *string, days *string, start, end *string) error {
			n++
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO rotation_layers (org_id, public_id, schedule_id, position,
				name, shift_length, shift_seconds, handover_time, handover_day, start_date, limit_days, limit_start,
				limit_end)
				SELECT org_id, $1, id, $2, 'layer', $3, $4, '10:00', $5, '2026-11-02', $6::text[], $7, $8
				FROM schedules WHERE public_id = 'SC0000000000AA'`,
				fmt.Sprintf("RY%012d", n), n, length, seconds, day, days, start, end)
			return err
		}
		hours, odd, long, monday, weekdays, friday := 43200, 5400, 2422800, "monday", "{monday,friday}", "{friday}"
		night, morning := "19:00", "09:00"
		for name, err := range map[string]error{
			"a day":                         layer("day", nil, nil, nil, nil, nil),
			"a week":                        layer("week", nil, &monday, &weekdays, nil, nil),
			"12 hours":                      layer("hours", &hours, nil, &friday, &night, &morning),
			"a window across midnight only": layer("day", nil, nil, &friday, &night, &morning),
		} {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		for name, err := range map[string]error{
			"seconds without hours":       layer("day", &hours, nil, nil, nil, nil),
			"hours without seconds":       layer("hours", nil, nil, nil, nil, nil),
			"seconds not whole hours":     layer("hours", &odd, nil, nil, nil, nil),
			"more than 28 days":           layer("hours", &long, nil, nil, nil, nil),
			"a week without its day":      layer("week", nil, nil, nil, nil, nil),
			"a day with a handover day":   layer("day", nil, &monday, nil, nil, nil),
			"an end equal to the start":   layer("day", nil, nil, &friday, &night, &night),
			"a time without days":         layer("day", nil, nil, nil, &night, &morning),
			"a start without an end":      layer("day", nil, nil, &friday, &night, nil),
			"limits of no day":            layer("day", nil, nil, ptrTo("{}"), nil, nil),
			"limits with a day not a day": layer("day", nil, nil, ptrTo("{funday}"), nil, nil),
		} {
			if err == nil {
				t.Errorf("%s was stored", name)
			}
		}
		if _, err := e.d.Pool.Exec(t.Context(), `INSERT INTO rotation_layers (org_id, public_id, schedule_id, position,
			name, shift_length, handover_time, start_date)
			SELECT org_id, 'RY0000000000ZZ', id, 99, 'old', 'day', '10:00', '1999-12-31' FROM schedules
			WHERE public_id = 'SC0000000000AA'`); err == nil {
			t.Error("a start date before 2000 was stored")
		}
		e.exec(t, `INSERT INTO rotation_layer_users (org_id, rotation_layer_id, position, user_id)
			SELECT l.org_id, l.id, 1, u.id FROM rotation_layers l, users u WHERE l.position = 1`)
		override := func(publicID, start, end string, byUser, bySA bool) error {
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO schedule_overrides (org_id, public_id, schedule_id,
				user_id, starts_at, ends_at, created_by_user_id, created_by_service_account_id, created_at, updated_at)
				SELECT s.org_id, $1, s.id, u.id, $2, $3, CASE WHEN $4::boolean THEN u.id END,
					CASE WHEN $5::boolean THEN a.id END, now(), now()
				FROM schedules s, users u, service_accounts a WHERE s.public_id = 'SC0000000000AA'`,
				publicID, start, end, byUser, bySA)
			return err
		}
		if err := override("VR0000000000AA", "2026-11-04T10:00:00Z", "2026-11-04T20:00:00Z", true, false); err != nil {
			t.Fatal(err)
		}
		if err := override("VR0000000000BB", "2026-11-04T10:00:00Z", "2026-11-04T20:00:00Z", false, true); err != nil {
			t.Fatal(err)
		}
		if err := override("VR0000000000CC", "2026-11-04T10:00:00Z", "2026-11-04T10:00:00Z", true, false); err == nil {
			t.Error("an override that ends when it starts was stored")
		}
		if err := override("VR0000000000DD", "2026-11-04T10:00:00Z", "2026-11-04T11:00:00Z", true, true); err == nil {
			t.Error("an override made by a user and a service account was stored")
		}
		e.exec(t, `INSERT INTO api_tokens (org_id, public_id, kind, user_id, name, token_hash, created_at)
			SELECT o.id, 'PT0000000000AA', 'personal', u.id, 't', sha256('t'), now() FROM organizations o, users u`)
		e.exec(t, `INSERT INTO api_token_permissions (api_token_id, org_id, permission)
			SELECT id, org_id, 'schedules:read' FROM api_tokens`)
		e.exec(t, `DELETE FROM schedules WHERE public_id = 'SC0000000000AA'`)
		if got := e.count(t, `SELECT count(*) FROM rotation_layers`) +
			e.count(t, `SELECT count(*) FROM schedule_overrides`); got != 0 {
			t.Errorf("deleting a schedule left %d layers and overrides", got)
		}

		e.step(t, -1)
		if got := e.count(t, `SELECT count(*) FROM permissions WHERE name LIKE 'schedule%'`) +
			e.count(t, `SELECT count(*) FROM pg_class WHERE relname IN ('schedules', 'rotation_layers',
				'rotation_layer_users', 'schedule_overrides')`); got != 0 {
			t.Errorf("after down: %d Permissions or tables are left", got)
		}
		if got := e.count(t, `SELECT count(*) FROM teams`); got != 1 {
			t.Errorf("after down: %d teams", got)
		}

		if err := e.mm.Migrate(25); err != nil {
			t.Errorf("up again: %v", err)
		}
	})
}

func ptrTo(s string) *string { return &s }

// TestIntegrationIcalFeeds runs 0026 over a database with two Users: the table takes one feed per User with the
// 32-byte hash of its token, refusing a second feed of the User, a hash another feed has and one of another length,
// and an upsert on the User replaces the row; down drops the table and keeps the Users; up again works. The versions
// are reached by number.
func TestIntegrationIcalFeeds(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 25)
		for login, id := range map[string]string{"petr": "SR0000000000PA", "olga": "SR0000000000PB"} {
			e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
				SELECT id, '`+id+`', '`+login+`', '`+login+`', 'responder', 'local', 'active', now(), now()
				FROM organizations`)
		}
		if err := e.mm.Migrate(26); err != nil {
			t.Fatalf("up to 26: %v", err)
		}
		feed := func(login, token string) error {
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO ical_feeds (org_id, user_id, token_hash, issued_at)
				SELECT org_id, id, sha256($2::bytea), '2026-11-02T10:00:00Z' FROM users WHERE login = $1`,
				login, []byte(token))
			return err
		}
		if err := feed("petr", "mstr_cal_a"); err != nil {
			t.Fatal(err)
		}
		if err := feed("petr", "mstr_cal_b"); err == nil {
			t.Error("a second feed of the user was stored")
		}
		if err := feed("olga", "mstr_cal_a"); err == nil {
			t.Error("a hash another feed has was stored")
		}
		if _, err := e.d.Pool.Exec(t.Context(), `INSERT INTO ical_feeds (org_id, user_id, token_hash, issued_at)
			SELECT org_id, id, '\x00'::bytea, now() FROM users WHERE login = 'olga'`); err == nil {
			t.Error("a hash of one byte was stored")
		}
		e.exec(t, `INSERT INTO ical_feeds (org_id, user_id, token_hash, issued_at)
			SELECT org_id, id, sha256('mstr_cal_c'::bytea), '2026-11-03T10:00:00Z' FROM users WHERE login = 'petr'
			ON CONFLICT (user_id) DO UPDATE SET token_hash = EXCLUDED.token_hash, issued_at = EXCLUDED.issued_at`)
		if got := e.count(t, `SELECT count(*) FROM ical_feeds WHERE token_hash = sha256('mstr_cal_c'::bytea)
			AND issued_at = '2026-11-03T10:00:00Z'`) + e.count(t, `SELECT count(*) FROM ical_feeds`); got != 2 {
			t.Errorf("after the upsert: %d", got)
		}

		e.step(t, -1)
		if got := e.count(t, `SELECT count(*) FROM pg_class WHERE relname = 'ical_feeds'`); got != 0 {
			t.Error("after down: ical_feeds is left")
		}
		if got := e.count(t, `SELECT count(*) FROM users WHERE login IN ('petr', 'olga')`); got != 2 {
			t.Errorf("after down: %d users", got)
		}
		if err := e.mm.Migrate(26); err != nil {
			t.Errorf("up again: %v", err)
		}
	})
}

// TestIntegrationTeamEvaluation runs 0027 over a database at 26 with a Team and an open_group_updates row of
// organization_buttons: up adds team_id with its foreign key and the kind CHECK _v3, both valid, keeps the row, and
// takes a row of team_evaluation with the Team and one without, while it refuses an unknown kind and a Team that does
// not exist; a row of an earlier kind, as a replica without this migration writes it, is still stored; a Team row removed
// leaves its row without a Team. Down deletes the rows of team_evaluation, drops the column and restores the CHECK
// _v2, which refuses team_evaluation; up again works. The versions are reached by number.
func TestIntegrationTeamEvaluation(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 26)
		e.exec(t, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
			SELECT id, 'TM0000000000AA', 'Payments', 'payments', '2026-11-02', '2026-11-02' FROM organizations`)
		e.exec(t, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
			SELECT id, 'TM0000000000BB', 'Search', 'search', '2026-11-02', '2026-11-02' FROM organizations`)
		e.exec(t, `INSERT INTO open_group_updates (org_id, kind, requested_at)
			SELECT id, 'organization_buttons', '2026-11-02' FROM organizations`)
		insert := func(t *testing.T, kind string, team string) error {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind, team_id, requested_at)
				SELECT id, $1, (SELECT id FROM teams WHERE public_id = $2), '2026-11-02' FROM organizations`, kind, team)
			return err
		}
		refused := func(t *testing.T, name string, err error, code, constraint string) {
			t.Helper()
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != code || pe.ConstraintName != constraint {
				t.Errorf("%s: %v", name, err)
			}
		}

		if err := e.mm.Migrate(27); err != nil {
			t.Fatalf("up to 27: %v", err)
		}
		want := "open_group_updates.open_group_updates_kind_v3_check:true " +
			"open_group_updates.open_group_updates_team_id_fkey:true"
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind") + " " +
			e.constraints(t, []string{"open_group_updates"}, "open_group_updates_team"); got != want {
			t.Errorf("after up: constraints\n%s\nwant\n%s", got, want)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates WHERE kind = 'organization_buttons'
			AND team_id IS NULL`); n != 1 {
			t.Errorf("after up: %d rows of organization_buttons, want 1", n)
		}
		for name, err := range map[string]error{
			"a row of team_evaluation with a team":    insert(t, "team_evaluation", "TM0000000000AA"),
			"a row of team_evaluation without a team": insert(t, "team_evaluation", ""),
			"a row of organization_buttons":           insert(t, "organization_buttons", ""),
		} {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		refused(t, "a row of an unknown kind", insert(t, "team_label", ""), "23514", "open_group_updates_kind_v3_check")
		_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind, team_id, requested_at)
			SELECT id, 'team_evaluation', 999999, '2026-11-02' FROM organizations`)
		refused(t, "a row of a team that does not exist", err, "23503", "open_group_updates_team_id_fkey")
		e.exec(t, `INSERT INTO open_group_updates (org_id, kind, team_id, requested_at)
			SELECT o.id, 'team_evaluation', t.id, '2026-11-02' FROM organizations o, teams t
			WHERE t.public_id = 'TM0000000000BB'`)
		e.exec(t, `DELETE FROM teams WHERE public_id = 'TM0000000000BB'`)
		if n := e.count(t, `SELECT count(*) FROM open_group_updates WHERE kind = 'team_evaluation'
			AND team_id IS NULL`); n != 2 {
			t.Errorf("after the removal of a team: %d rows of team_evaluation without a team, want 2", n)
		}

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 26 {
			t.Errorf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if n := e.count(t, `SELECT count(*) FROM information_schema.columns
			WHERE table_name = 'open_group_updates' AND column_name = 'team_id'`); n != 0 {
			t.Error("after down: open_group_updates.team_id is left")
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 2 {
			t.Errorf("after down: %d rows, want the two of organization_buttons", n)
		}
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind"); got !=
			"open_group_updates.open_group_updates_kind_v2_check:true" {
			t.Errorf("after down: the kind checks %s", got)
		}
		_, err = e.d.Pool.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind, requested_at)
			SELECT id, 'team_evaluation', '2026-11-02' FROM organizations`)
		refused(t, "a row of team_evaluation after down", err, "23514", "open_group_updates_kind_v2_check")

		if err := e.mm.Migrate(27); err != nil {
			t.Fatalf("up again: %v", err)
		}
		if err := insert(t, "team_evaluation", "TM0000000000AA"); err != nil {
			t.Errorf("up again: a row of team_evaluation: %v", err)
		}
	})
}

// TestIntegrationScheduleGapAlert runs 0028 over a database at 27 with a Schedule: up gives it gap_alert by_default,
// and so it gives a Schedule created without the column, as a replica that does not know it creates them; the CHECK
// takes on and off and refuses another value; down drops the column and keeps the Schedules; up again works.
func TestIntegrationScheduleGapAlert(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 27)
		e.exec(t, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
			SELECT id, 'TM0000000000AA', 'Payments', 'payments', '2026-10-31', '2026-10-31' FROM organizations`)
		schedule := func(publicID, name string) {
			t.Helper()
			e.exec(t, `INSERT INTO schedules (org_id, public_id, team_id, name, time_zone, main, created_at, updated_at)
				SELECT o.id, '`+publicID+`', t.id, '`+name+`', 'UTC', false, now(), now() FROM organizations o, teams t`)
		}
		schedule("SC0000000000AA", "Main")
		e.step(t, 1)
		schedule("SC0000000000BB", "Second")
		if got := e.count(t, `SELECT count(*) FROM schedules WHERE gap_alert = 'by_default'`); got != 2 {
			t.Errorf("%d Schedules read by_default, want 2", got)
		}
		for _, c := range []struct {
			value string
			ok    bool
		}{{"on", true}, {"off", true}, {"by_default", true}, {"sometimes", false}, {"", false}} {
			_, err := e.d.Pool.Exec(t.Context(), `UPDATE schedules SET gap_alert = $1 WHERE public_id = 'SC0000000000AA'`,
				c.value)
			if (err == nil) != c.ok {
				t.Errorf("gap_alert %q: %v", c.value, err)
			}
		}
		e.step(t, -1)
		if got := e.count(t, `SELECT count(*) FROM information_schema.columns
			WHERE table_name = 'schedules' AND column_name = 'gap_alert'`) +
			e.count(t, `SELECT count(*) FROM schedules`); got != 2 {
			t.Errorf("after down: the column is left or a Schedule is lost (%d)", got)
		}
		if err := e.mm.Migrate(28); err != nil {
			t.Errorf("up again: %v", err)
		}
	})
}

// TestIntegrationIdentityProviderClaims runs 0030 over a database of 0.1 whose OIDC settings carry a mapping and the
// warning groups_claim_missing, and whose Team has a person added by hand: up fills role_mappings from group_mappings
// and keeps the warning, as claims_missing beside groups_claim_missing_since, keeps the person by hand and validates
// every new CHECK; a row in a Team with no source, role_mappings that are not an array and an entry without a group are
// refused. Down takes out the people only the identity provider put in and drops the columns and the table; up again
// carries a groups claim seen over into claims_seen. The versions are reached by number, so that the test holds
// whichever migration precedes 0030.
func TestIntegrationIdentityProviderClaims(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 29)
		e.exec(t, `INSERT INTO oidc_settings (org_id, enabled, issuer_url, client_id, scopes, groups_claim,
			group_mappings, unmatched_role, sync_role, skip_totp_with_idp_mfa, groups_claim_missing_since, updated_at)
			SELECT id, true, 'https://idp.example.org', 'muster', '{}', 'roles',
				'[{"group": "oncall", "role": "responder"}, {"group": "admins", "role": "admin"}]', 'none', true, false,
				'2026-10-05', '2026-10-05'
			FROM organizations`)
		e.exec(t, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
			SELECT id, 'TM0000000000PA', 'Payments', 'payments', '2026-10-27', '2026-10-27' FROM organizations`)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, u.p, u.l, u.l, 'viewer', 'oidc', 'active', '2026-10-27', '2026-10-27'
			FROM organizations, (VALUES ('SR0000000000BB', 'bob'), ('SR0000000000CC', 'cid')) AS u (p, l)`)
		e.exec(t, `INSERT INTO team_users (org_id, team_id, user_id, by_hand, created_at)
			SELECT t.org_id, t.id, u.id, true, '2026-10-27' FROM teams t JOIN users u ON u.login = 'bob'`)

		if err := e.mm.Migrate(30); err != nil {
			t.Fatalf("up to 30: %v", err)
		}
		if n := e.count(t, `SELECT count(*) FROM oidc_settings WHERE role_mappings = group_mappings
			AND jsonb_array_length(role_mappings) = 2 AND claims_missing = '{roles}' AND claims_seen = '{}'
			AND claims_supported = '{}' AND groups_claim_missing_since IS NOT NULL AND version = 1`); n != 1 {
			t.Errorf("after up: %d settings with the mapping and the warning kept, want 1", n)
		}
		if n := e.count(t, `SELECT count(*) FROM team_users WHERE by_hand AND NOT by_idp AND idp_matches = '[]'`); n != 1 {
			t.Errorf("after up: %d people by hand, want 1", n)
		}
		want := "oidc_settings.oidc_settings_claims_seen_check:true oidc_settings.oidc_settings_role_mappings_check:true " +
			"team_users.team_users_idp_matches_check:true team_users.team_users_source_check:true"
		got := e.constraints(t, []string{"oidc_settings"}, "oidc_settings_claims_seen") + " " +
			e.constraints(t, []string{"oidc_settings"}, "oidc_settings_role_mappings") + " " +
			e.constraints(t, []string{"team_users"}, "team_users_idp_matches") + " " +
			e.constraints(t, []string{"team_users"}, "team_users_source")
		if got != want {
			t.Errorf("after up: constraints\n%s\nwant\n%s", got, want)
		}
		refused := func(t *testing.T, name, sql, constraint string) {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), sql)
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.ConstraintName != constraint {
				t.Errorf("%s: %v", name, err)
			}
		}
		refused(t, "a row with no source", `UPDATE team_users SET by_hand = false`, "team_users_source_check")
		refused(t, "role_mappings as an object", `UPDATE oidc_settings SET role_mappings = '{}'`,
			"oidc_settings_role_mappings_check")
		refused(t, "an entry without a group", `INSERT INTO team_idp_entries (org_id, team_id, group_name, position)
			SELECT org_id, id, '', 0 FROM teams`, "team_idp_entries_group_name_check")
		e.exec(t, `INSERT INTO team_idp_entries (org_id, team_id, claim, group_name, position)
			SELECT org_id, id, NULL, 'teams/payments/*', 1 FROM teams`)
		e.exec(t, `INSERT INTO team_users (org_id, team_id, user_id, by_hand, by_idp, idp_matches, created_at)
			SELECT t.org_id, t.id, u.id, false, true, '[{"group": "teams/payments/*"}]', '2026-10-27'
			FROM teams t JOIN users u ON u.login = 'cid'`)
		e.exec(t, `UPDATE team_users SET by_idp = true WHERE user_id = (SELECT id FROM users WHERE login = 'bob')`)
		e.exec(t, `UPDATE oidc_settings SET groups_claim_seen_at = '2026-10-06', groups_claim_missing_since = NULL`)

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v >= 30 {
			t.Errorf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		for what, sql := range map[string]string{
			"team_idp_entries": `SELECT count(*) FROM information_schema.tables WHERE table_name = 'team_idp_entries'`,
			"the new columns": `SELECT count(*) FROM information_schema.columns WHERE (table_name = 'oidc_settings'
				AND column_name IN ('role_mappings', 'claims_seen', 'claims_missing', 'claims_supported'))
				OR (table_name = 'team_users' AND column_name IN ('by_idp', 'idp_matches'))`,
			"cid, in the Team only through the identity provider": `SELECT count(*) FROM team_users
				WHERE user_id = (SELECT id FROM users WHERE login = 'cid')`,
		} {
			if n := e.count(t, sql); n != 0 {
				t.Errorf("after down: %s is left", what)
			}
		}
		if n := e.count(t, `SELECT count(*) FROM team_users WHERE by_hand`); n != 1 {
			t.Error("after down: bob, added by hand, left the Team")
		}

		if err := e.mm.Migrate(30); err != nil {
			t.Fatalf("up again: %v", err)
		}
		if n := e.count(t, `SELECT count(*) FROM oidc_settings WHERE claims_seen -> 'roles' ->> 'id_token' = 'false'
			AND claims_seen -> 'roles' ? 'at' AND claims_missing = '{}'`); n != 1 {
			t.Error("up again: the groups claim seen is not carried over")
		}
	})
}

// TestIntegrationMessageSettingsUpdates runs 0031 over a database with a Team and rows of the kinds of 0029: up keeps
// the rows, validates open_group_updates_kind_v5_check and drops the kind CHECK of 0029, so that a row of
// organization_message_settings without a scope and one of team_name with its Team are taken while an unknown kind is
// not. Down deletes the rows of the new kinds, keeps the older ones and restores the kind CHECK of 0029, validated;
// up again works. The versions are reached by number.
func TestIntegrationMessageSettingsUpdates(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 30)
		e.exec(t, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
			SELECT id, 'TM0000000000MS', 'Payments', 'payments', '2026-11-02', '2026-11-02' FROM organizations`)
		for _, kind := range []string{"organization_buttons", "team_evaluation"} {
			e.exec(t, `INSERT INTO open_group_updates (org_id, kind, requested_at)
				SELECT id, '`+kind+`', '2026-11-02' FROM organizations`)
		}
		insert := func(t *testing.T, kind string, withTeam bool) error {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind, team_id, requested_at)
				SELECT id, $1, CASE WHEN $2::boolean THEN (SELECT id FROM teams WHERE public_id = 'TM0000000000MS') END,
					'2026-11-02'
				FROM organizations`, kind, withTeam)
			return err
		}
		refused := func(t *testing.T, name string, err error, constraint string) {
			t.Helper()
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" || pe.ConstraintName != constraint {
				t.Errorf("%s: %v", name, err)
			}
		}
		refused(t, "a row of organization_message_settings before up", insert(t, "organization_message_settings", false),
			"open_group_updates_kind_v4_check")

		if err := e.mm.Migrate(31); err != nil {
			t.Fatalf("up to 31: %v", err)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 2 {
			t.Errorf("after up: %d rows, want the 2 of 0029", n)
		}
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind"); got !=
			"open_group_updates.open_group_updates_kind_v5_check:true" {
			t.Errorf("after up: the kind checks %q", got)
		}
		if err := insert(t, "organization_message_settings", false); err != nil {
			t.Errorf("a row of organization_message_settings: %v", err)
		}
		if err := insert(t, "team_name", true); err != nil {
			t.Errorf("a row of team_name: %v", err)
		}
		refused(t, "a row of an unknown kind", insert(t, "team_rename", true), "open_group_updates_kind_v5_check")

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v >= 31 {
			t.Errorf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates
			WHERE kind IN ('organization_message_settings', 'team_name')`); n != 0 {
			t.Errorf("after down: %d rows of the new kinds are left", n)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 2 {
			t.Errorf("after down: %d rows, want the 2 of 0029", n)
		}
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind"); got !=
			"open_group_updates.open_group_updates_kind_v4_check:true" {
			t.Errorf("after down: the kind checks %q", got)
		}
		refused(t, "a row of team_name after down", insert(t, "team_name", true), "open_group_updates_kind_v4_check")

		if err := e.mm.Migrate(31); err != nil {
			t.Fatalf("up again: %v", err)
		}
		if err := insert(t, "team_name", true); err != nil {
			t.Errorf("up again: a row of team_name: %v", err)
		}
	})
}

func TestIntegrationMigrate(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		d := openFresh(t, s)
		var out bytes.Buffer
		log := logging.New(&out, logging.LevelInfo)
		if err := d.CheckSchema(t.Context(), log); err == nil ||
			!strings.Contains(err.Error(), "database schema version 0 is older than this binary needs (97)") {
			t.Errorf("CheckSchema before migrating: %v", err)
		}
		out.Reset()
		if err := d.Migrate(t.Context(), log); err != nil {
			t.Fatalf("Migrate: %v", err)
		}
		if !strings.Contains(out.String(), `"event":"migrations_applied","from":0,"to":97`) {
			t.Errorf("logged %s", out.String())
		}
		out.Reset()
		if err := d.Migrate(t.Context(), log); err != nil || !strings.Contains(out.String(), `"event":"migrations_current","version":97`) {
			t.Errorf("Migrate again: %v, logged %s", err, out.String())
		}
		if err := d.CheckSchema(t.Context(), log); err != nil {
			t.Errorf("CheckSchema: %v", err)
		}

		if _, err := d.Pool.Exec(t.Context(), "UPDATE schema_migrations SET version = 999"); err != nil {
			t.Fatal(err)
		}
		for name, f := range map[string]func(context.Context, *logging.Logger) error{
			"Migrate": d.Migrate, "CheckSchema": d.CheckSchema,
		} {
			out.Reset()
			err := f(t.Context(), log)
			var se *SchemaError
			if !errors.As(err, &se) || err.Error() != "database schema version 999 is newer than this binary knows (97)" {
				t.Errorf("%s on version 999: %v", name, err)
			}
			if !strings.Contains(out.String(), `"event":"schema_too_new","database_version":999,"known_version":97`) {
				t.Errorf("%s logged %s", name, out.String())
			}
		}

		if _, err := d.Pool.Exec(t.Context(), "UPDATE schema_migrations SET version = 1, dirty = true"); err != nil {
			t.Fatal(err)
		}
		if err := d.Migrate(t.Context(), log); err == nil || !strings.Contains(err.Error(), "dirty at version 1") {
			t.Errorf("Migrate on a dirty schema: %v", err)
		}
	})
}

// TestIntegrationConcurrentMigrate starts two migrations at once: the lock lets one apply and the other find the
// schema current.
func TestIntegrationConcurrentMigrate(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		d := openFresh(t, s)
		var (
			wg   sync.WaitGroup
			mu   sync.Mutex
			outs []string
			errs []error
		)
		for range 2 {
			wg.Go(func() {
				var out bytes.Buffer
				err := d.Migrate(t.Context(), logging.New(&out, logging.LevelInfo))
				mu.Lock()
				defer mu.Unlock()
				outs = append(outs, out.String())
				errs = append(errs, err)
			})
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		all := strings.Join(outs, "")
		if strings.Count(all, `"event":"migrations_applied"`) != 1 || strings.Count(all, `"event":"migrations_current"`) != 1 {
			t.Errorf("two concurrent migrations logged:\n%s", all)
		}
	})
}

// TestIntegrationMigrateAnalyze: migrating analyzes every table of the current schema, the first schema of the
// search_path, and no table of another schema of the same database; a Migrate that applies nothing analyzes nothing.
// An upgrade analyzes a partition that holds a row through its partitioned table, which gets statistics of its own,
// and skips a table that another session holds locked instead of waiting for it.
//
// reltuples tells whether a table was analyzed: it is -1 until a table's first ANALYZE or VACUUM, an index build on an
// empty table leaves it at -1, the migrations create every table empty, and autovacuum leaves an empty table alone.
// It is transactional, so it shows the ANALYZE at once on every version. A partitioned table without partitions, as
// every one is on a new database, keeps -1: there is nothing to sample.
func TestIntegrationMigrateAnalyze(t *testing.T) {
	known, err := KnownVersion()
	if err != nil {
		t.Fatal(err)
	}
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		major, err := strconv.Atoi(s.Version)
		if err != nil {
			t.Fatal(err)
		}

		t.Run("new database", func(t *testing.T) {
			d := openFresh(t, s)
			execAll(t, d, "CREATE SCHEMA other", "CREATE TABLE other.bystander (id bigint)")
			var out bytes.Buffer
			log := logging.New(&out, logging.LevelInfo)
			if err := d.Migrate(t.Context(), log); err != nil {
				t.Fatalf("Migrate: %v", err)
			}
			named := tablesNamed(t, d, "current_schema()")
			if want := fmt.Sprintf(`"event":"schema_analyzed","tables":%d,"duration_ms":`, named); named == 0 ||
				!strings.Contains(out.String(), want) {
				t.Errorf("%d tables; logged %s, want %s", named, out.String(), want)
			}
			if left := relations(t, d, `n.nspname = current_schema() AND c.relkind = 'r' AND c.reltuples < 0`); len(left) > 0 {
				t.Errorf("tables of the schema not analyzed: %v", left)
			}
			if left := relations(t, d, `n.nspname = 'other' AND c.reltuples < 0`); !slices.Equal(left, []string{"bystander"}) {
				t.Errorf("the tables of another schema not analyzed are %v, want bystander", left)
			}
			// last_analyze, what an operator reads, is in shared memory as soon as the ANALYZE ends from PostgreSQL 15
			// on; 14's statistics collector receives the report over a socket after the statement returned, so it is
			// read only from 15 on.
			var analyzed map[string]time.Time
			if major >= 15 {
				analyzed = lastAnalyze(t, d)
				if len(analyzed) == 0 || slices.Contains(slices.Collect(maps.Values(analyzed)), time.Time{}) {
					t.Errorf("last_analyze %v", analyzed)
				}
			}

			execAll(t, d, "CREATE TABLE probe (id bigint)")
			out.Reset()
			if err := d.Migrate(t.Context(), log); err != nil {
				t.Fatalf("Migrate again: %v", err)
			}
			if strings.Contains(out.String(), `"event":"schema_analy`) ||
				!strings.Contains(out.String(), `"event":"migrations_current"`) {
				t.Errorf("Migrate again logged %s", out.String())
			}
			// An ANALYZE would have set the reltuples of the new table to 0.
			left := relations(t, d, `n.nspname = current_schema() AND c.relkind = 'r' AND c.reltuples < 0`)
			if !slices.Equal(left, []string{"probe"}) {
				t.Errorf("after Migrate again the tables not analyzed are %v, want probe", left)
			}
			if major >= 15 {
				want := maps.Clone(analyzed)
				want["probe"] = time.Time{}
				if again := lastAnalyze(t, d); !maps.Equal(again, want) {
					t.Errorf("last_analyze changed from %v to %v", want, again)
				}
			}
		})

		// The schema of a search_path that the URL sets, as docs/install/database.md shows it, and not public.
		t.Run("search path", func(t *testing.T) {
			u := s.NewDatabase(t)
			execAll(t, openURL(t, u), "CREATE SCHEMA muster", "CREATE TABLE public.bystander (id bigint)")
			sep := "?"
			if strings.Contains(u, "?") {
				sep = "&"
			}
			d := openURL(t, u+sep+"options=-c%20search_path%3Dmuster")
			var out bytes.Buffer
			if err := d.Migrate(t.Context(), logging.New(&out, logging.LevelInfo)); err != nil {
				t.Fatalf("Migrate: %v", err)
			}
			named := tablesNamed(t, d, "'muster'")
			if want := fmt.Sprintf(`"event":"schema_analyzed","tables":%d,"duration_ms":`, named); named == 0 ||
				!strings.Contains(out.String(), want) {
				t.Errorf("%d tables in muster; logged %s, want %s", named, out.String(), want)
			}
			if left := relations(t, d, `n.nspname = 'muster' AND c.relkind = 'r' AND c.reltuples < 0`); len(left) > 0 {
				t.Errorf("tables of the schema muster not analyzed: %v", left)
			}
			if left := relations(t, d, `n.nspname = 'public' AND c.reltuples < 0`); !slices.Equal(left, []string{"bystander"}) {
				t.Errorf("the tables of public not analyzed are %v, want bystander", left)
			}
		})

		t.Run("upgrade", func(t *testing.T) {
			e := newMigrationEnv(t, s, known-1)
			e.exec(t, `CREATE TABLE stored_snapshots_p20261005 PARTITION OF stored_snapshots
				FOR VALUES FROM ('2026-10-05 00:00:00+00') TO ('2026-10-06 00:00:00+00')`)
			e.exec(t, `INSERT INTO stored_snapshots (org_id, public_id, integration_id, source, received_at, body_day,
				body_sha256, size_bytes, state)
				SELECT id, 'SS0000000000AA', 1, 'webhook', '2026-10-05 12:00:00+00', '2026-10-05', sha256('x'), 1,
				       'pending'
				FROM organizations`)
			var out bytes.Buffer
			if err := e.d.Migrate(t.Context(), logging.New(&out, logging.LevelInfo)); err != nil {
				t.Fatalf("Migrate from version %d: %v", known-1, err)
			}
			for _, line := range []string{
				fmt.Sprintf(`"event":"migrations_applied","from":%d,"to":%d`, known-1, known),
				fmt.Sprintf(`"event":"schema_analyzed","tables":%d,"duration_ms":`, tablesNamed(t, e.d, "current_schema()")),
			} {
				if !strings.Contains(out.String(), line) {
					t.Errorf("Migrate from version %d logged %s, want %s", known-1, out.String(), line)
				}
			}
			if left := relations(t, e.d, `n.nspname = current_schema() AND c.relkind = 'r' AND c.reltuples < 0`); len(left) > 0 {
				t.Errorf("tables of the schema not analyzed on the upgrade: %v", left)
			}
			if n := e.count(t, `SELECT reltuples::integer FROM pg_class
				WHERE oid = 'stored_snapshots_p20261005'::regclass`); n != 1 {
				t.Errorf("the partition has reltuples %d, want 1", n)
			}
			if n := e.count(t, `SELECT count(*) FROM pg_stats WHERE schemaname = current_schema()
				AND tablename = 'stored_snapshots' AND inherited`); n == 0 {
				t.Error("the partitioned table stored_snapshots has no statistics of its own")
			}
		})

		// SKIP_LOCKED: a table that another session holds in a lock that ANALYZE waits for is skipped, and the rest
		// are analyzed while the lock is still held.
		t.Run("table locked", func(t *testing.T) {
			e := newMigrationEnv(t, s, known-1)
			ctx := t.Context()
			tx, err := e.d.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
			if _, err := tx.Exec(ctx, "LOCK TABLE alerts IN SHARE UPDATE EXCLUSIVE MODE"); err != nil {
				t.Fatal(err)
			}
			// The deadline only stops a Migrate that waits for the lock, which never ends while the lock is held; it is
			// no bound of the behaviour under test.
			mctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			var out bytes.Buffer
			if err := e.d.Migrate(mctx, logging.New(&out, logging.LevelInfo)); err != nil || mctx.Err() != nil {
				t.Fatalf("Migrate with alerts locked: %v, deadline %v", err, mctx.Err())
			}
			want := fmt.Sprintf(`"event":"schema_analyzed","tables":%d,"duration_ms":`,
				tablesNamed(t, e.d, "current_schema()"))
			if !strings.Contains(out.String(), want) {
				t.Errorf("Migrate with alerts locked logged %s, want %s", out.String(), want)
			}
			left := relations(t, e.d, `n.nspname = current_schema() AND c.relkind = 'r' AND c.reltuples < 0`)
			if !slices.Equal(left, []string{"alerts"}) {
				t.Errorf("with alerts locked the tables not analyzed are %v, want alerts", left)
			}
			if err := tx.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
		})
	})
}

// execAll runs each statement on the main pool of d.
func execAll(t *testing.T, d *DB, stmts ...string) {
	t.Helper()
	for _, stmt := range stmts {
		if _, err := d.Pool.Exec(t.Context(), stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
}

// tablesNamed is the number of tables of the schema that schema, an SQL expression, names, partitions left out: the
// tables a run of ANALYZE after migrations names.
func tablesNamed(t *testing.T, d *DB, schema string) int {
	t.Helper()
	var n int
	if err := d.Pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = `+schema+` AND c.relkind IN ('r', 'p') AND NOT c.relispartition`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// relations names the tables, partitioned or not, that pass where, an expression over pg_class c and pg_namespace n,
// sorted.
func relations(t *testing.T, d *DB, where string) []string {
	t.Helper()
	var names []string
	if err := d.Pool.QueryRow(t.Context(), `SELECT coalesce(array_agg(c.relname::text ORDER BY c.relname), '{}')
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r', 'p') AND `+where).
		Scan(&names); err != nil {
		t.Fatal(err)
	}
	return names
}

// lastAnalyze is the last_analyze of every table of the current schema that is not partitioned, partitions included,
// read from a fresh snapshot of the statistics; the zero time is a table never analyzed.
func lastAnalyze(t *testing.T, d *DB) map[string]time.Time {
	t.Helper()
	ctx := t.Context()
	conn, err := d.Pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_stat_clear_snapshot()"); err != nil {
		t.Fatal(err)
	}
	rows, err := conn.Query(ctx, `SELECT s.relname, s.last_analyze
		FROM pg_stat_user_tables s JOIN pg_class c ON c.oid = s.relid
		WHERE s.schemaname = current_schema() AND c.relkind = 'r'`)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]time.Time{}
	for rows.Next() {
		var (
			name string
			at   *time.Time
		)
		if err := rows.Scan(&name, &at); err != nil {
			t.Fatal(err)
		}
		out[name] = time.Time{}
		if at != nil {
			out[name] = *at
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestIntegrationVersions(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		d := openFresh(t, s)
		if err := CheckVersion(t.Context(), d.Pool); err != nil {
			t.Errorf("PostgreSQL %s: %v", s.Version, err)
		}
	})
}

// TestIntegrationRouteMessageLabels runs 0029 over a database with a Route, an Alert Group and rows of the kinds of
// 0027: up leaves the Route's list computed (null) and the Alert Group without a description, keeps the rows,
// validates the new CHECKs and drops the kind CHECK of 0027, so that a Route takes its own list, an Alert Group a
// description, and a row of route_message_labels with its Route or of team_evaluation is taken while one of
// route_message_labels without a Route and an unknown kind are not; a Route written as an earlier version writes it
// keeps the computed list. Down deletes the rows of the new kind, keeps the older ones, drops the columns and restores
// the kind CHECK of 0027, validated; up again works. The versions are reached by number.
func TestIntegrationRouteMessageLabels(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 28)
		route := func(publicID, name string) string {
			return `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
				grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
				storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
				reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
				SELECT id, '` + publicID + `', '` + name + `', 1, false, '{alertname,system}', 0, 0, true, '{3600}',
					0, 10, 'en', false, 60, false, 60, 60, false, '2026-11-01', '2026-11-01'
				FROM organizations`
		}
		e.exec(t, route("RT0000000000C1", "r"))
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000C1', 1, id, '{alertname}', '{}', sha256('c1'), 't', '{}', '{}',
				ARRAY[(SELECT id FROM integrations)], 'firing', 'warning', false, '2026-11-01', '2026-11-01'
			FROM routes WHERE public_id = 'RT0000000000C1'`)
		for _, kind := range []string{"route_minimum_severity", "organization_buttons", "team_evaluation"} {
			e.exec(t, `INSERT INTO open_group_updates (org_id, kind, route_id, requested_at)
				SELECT id, '`+kind+`', CASE WHEN '`+kind+`' = 'route_minimum_severity' THEN (SELECT id FROM routes
					WHERE public_id = 'RT0000000000C1') END, '2026-11-01' FROM organizations`)
		}
		insert := func(t *testing.T, kind string, withRoute bool) error {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind, route_id, requested_at)
				SELECT id, $1, CASE WHEN $2::boolean THEN (SELECT id FROM routes WHERE public_id = 'RT0000000000C1') END,
					'2026-11-01'
				FROM organizations`, kind, withRoute)
			return err
		}
		refused := func(t *testing.T, name string, err error, constraint string) {
			t.Helper()
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" || pe.ConstraintName != constraint {
				t.Errorf("%s: %v", name, err)
			}
		}

		if err := e.mm.Migrate(29); err != nil {
			t.Fatalf("up to 29: %v", err)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE description IS NULL`); n != 1 {
			t.Errorf("after up: %d alert groups without a description, want 1", n)
		}
		e.exec(t, `UPDATE alert_groups SET description = 'The disk fills up.'`)
		if n := e.count(t, `SELECT count(*) FROM routes WHERE message_labels IS NULL`); n != 1 {
			t.Errorf("after up: %d routes with the computed list, want 1", n)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 3 {
			t.Errorf("after up: %d rows, want the 3 of 0027", n)
		}
		want := "open_group_updates.open_group_updates_kind_v4_check:true " +
			"open_group_updates.open_group_updates_route_scope_check:true"
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind") + " " +
			e.constraints(t, []string{"open_group_updates"}, "open_group_updates_route_scope"); got != want {
			t.Errorf("after up: constraints\n%s\nwant\n%s", got, want)
		}
		e.exec(t, `UPDATE routes SET message_labels = '{system,cluster}' WHERE public_id = 'RT0000000000C1'`)
		if err := insert(t, "route_message_labels", true); err != nil {
			t.Errorf("a row of route_message_labels: %v", err)
		}
		refused(t, "a row of route_message_labels without a route", insert(t, "route_message_labels", false),
			"open_group_updates_route_scope_check")
		refused(t, "a row of an unknown kind", insert(t, "message_labels", false), "open_group_updates_kind_v4_check")
		e.exec(t, route("RT0000000000C2", "r of 0.2.0"))
		if n := e.count(t, `SELECT count(*) FROM routes WHERE public_id = 'RT0000000000C2'
			AND message_labels IS NULL`); n != 1 {
			t.Error("after up: a route written as 0.2.0 writes it does not compute its list")
		}

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v >= 29 {
			t.Errorf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if n := e.count(t, `SELECT count(*) FROM information_schema.columns
			WHERE table_name = 'routes' AND column_name = 'message_labels'`); n != 0 {
			t.Error("after down: routes.message_labels is left")
		}
		if n := e.count(t, `SELECT count(*) FROM information_schema.columns
			WHERE table_name = 'alert_groups' AND column_name = 'description'`); n != 0 {
			t.Error("after down: alert_groups.description is left")
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates WHERE kind = 'route_message_labels'`); n != 0 {
			t.Errorf("after down: %d rows of route_message_labels are left", n)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 3 {
			t.Errorf("after down: %d rows, want the 3 of 0027", n)
		}
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind") + " " +
			e.constraints(t, []string{"open_group_updates"}, "open_group_updates_route_scope"); got !=
			"open_group_updates.open_group_updates_kind_v3_check:true " {
			t.Errorf("after down: the kind checks %q", got)
		}
		refused(t, "a row of route_message_labels after down", insert(t, "route_message_labels", true),
			"open_group_updates_kind_v3_check")

		if err := e.mm.Migrate(29); err != nil {
			t.Fatalf("up again: %v", err)
		}
		if n := e.count(t, `SELECT count(*) FROM routes WHERE message_labels IS NULL`); n != 2 {
			t.Errorf("up again: %d routes with the computed list, want 2", n)
		}
	})
}

// TestIntegrationDestinationEntriesAndTeams runs 0032 over a database with a Route naming a Destination, an Alert
// Group with a delivery and Timeline entries in a partition, and rows of the kinds of 0031: up gives the existing Route
// Destination the Severity condition any, the Route deliver_to_teams off and run_team_chains on, the delivery no
// entries, keeps the rows, validates the _v3 CHECKs of the Timeline and the webhook events and
// open_group_updates_kind_v6_check and drops the old ones, so that destination_joined (kind system, with its
// system_event and Destination), its webhook event, a Team's Destination and a row of team_destinations are taken
// while an unknown condition, destination_joined of another kind or system event and an unknown kind are not. Down
// deletes the rows of the new values, keeps the older ones and restores the old CHECKs, validated; up again works.
func TestIntegrationDestinationEntriesAndTeams(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 31)
		e.exec(t, `CREATE TABLE timeline_entries_p202611 PARTITION OF timeline_entries
			FOR VALUES FROM ('2026-11-01 00:00:00+00') TO ('2026-12-01 00:00:00+00')`)
		e.exec(t, `INSERT INTO integrations (org_id, public_id, name, connection_mode, static_labels,
			duplicate_window_seconds, heartbeat_enabled, heartbeat_timeout_seconds, heartbeat_state, created_at,
			updated_at)
			SELECT id, 'NT0000000000D1', 'am', 'webhook_only', '{}', 45, false, 300, 'not_configured', '2026-11-05',
				'2026-11-05'
			FROM organizations`)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000D1', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', false, 60,
				false, 60, 60, false, '2026-11-05', '2026-11-05'
			FROM organizations`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
			signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
			limiter_per_seconds, health, created_at, updated_at)
			SELECT id, 'DS0000000000D1', 'webhook', 'hook', 'events', '{}', '\x00', 'k1', '2026-11-05', '{}', 1, 1,
				'healthy', '2026-11-05', '2026-11-05'
			FROM organizations`)
		e.exec(t, `INSERT INTO route_destinations (route_id, destination_id, org_id, added_at)
			SELECT r.id, d.id, r.org_id, '2026-11-05' FROM routes r, destinations d`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000D1', 1, id, '{alertname}', '{}', sha256('d1'), 't', '{}', '{}',
				ARRAY[(SELECT id FROM integrations)], 'firing', 'warning', false, '2026-11-05', '2026-11-05'
			FROM routes`)
		e.exec(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, urgent, next_attempt_at,
			created_at, updated_at)
			SELECT g.org_id, d.id, g.id, 'pending', false, '2026-11-05', '2026-11-05', '2026-11-05'
			FROM alert_groups g, destinations d`)
		e.exec(t, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
			SELECT id, 'TM0000000000D1', 'Payments', 'payments', '2026-11-05', '2026-11-05' FROM organizations`)
		e.exec(t, `INSERT INTO open_group_updates (org_id, kind, requested_at)
			SELECT id, 'organization_message_settings', '2026-11-05' FROM organizations`)
		n := 0
		// entry records a lifecycle event of the kind with the columns and values of extra, split at |.
		entry := func(t *testing.T, event, kind, extra string) error {
			t.Helper()
			n++
			columns, values := "", ""
			if extra != "" {
				parts := strings.SplitN(extra, "|", 2)
				columns, values = ", "+parts[0], ", "+parts[1]
			}
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO timeline_entries (org_id, public_id, alert_group_id, at,
				kind, event, event_seq, loudness, actor_kind, transport`+columns+`)
				SELECT org_id, $1, id, '2026-11-05 12:00:00+00', $2, $3, $4, 'quiet', 'system', 'system'`+values+`
				FROM alert_groups`, fmt.Sprintf("TE0000000%05d", n), kind, event, n)
			return err
		}
		hook := func(t *testing.T, event string) error {
			t.Helper()
			n++
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO webhook_events (org_id, destination_id, alert_group_id,
				sequence, webhook_id, event, notify, occurred_at, body, state, next_attempt_at, created_at)
				SELECT g.org_id, d.id, g.id, $1, $2, $3, false, '2026-11-05', '{}', 'pending', '2026-11-05',
					'2026-11-05'
				FROM alert_groups g, destinations d`, n, fmt.Sprintf("wh-%d", n), event)
			return err
		}
		update := func(t *testing.T, kind string) error {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind, team_id, requested_at)
				SELECT org_id, $1, id, '2026-11-05' FROM teams`, kind)
			return err
		}
		refused := func(t *testing.T, name string, err error, constraint string) {
			t.Helper()
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" || pe.ConstraintName != constraint {
				t.Errorf("%s: %v", name, err)
			}
		}
		if err := entry(t, "team_joined", "alerts", `team_id, team_rule|(SELECT id FROM teams), 'label'`); err != nil {
			t.Fatal(err)
		}
		if err := hook(t, "team_joined"); err != nil {
			t.Fatal(err)
		}
		const joined = `system_event|'destination_joined'`
		refused(t, "destination_joined before up", entry(t, "destination_joined", "system", joined),
			"timeline_entries_event_kind_v2_check")
		refused(t, "a webhook event destination_joined before up", hook(t, "destination_joined"),
			"webhook_events_event_v2_check")
		refused(t, "a row of team_destinations before up", update(t, "team_destinations"),
			"open_group_updates_kind_v5_check")
		checks := func(t *testing.T) string {
			t.Helper()
			parts := []string{"timeline_entries", "timeline_entries_p202611"}
			return e.constraints(t, parts, "timeline_entries_event") + " " +
				e.constraints(t, parts, "timeline_entries_system") + " " +
				e.constraints(t, []string{"webhook_events"}, "webhook_events_event") + " " +
				e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind")
		}
		version := func(v string, kinds string) string {
			return "timeline_entries.timeline_entries_event_kind_" + v + "_check:true " +
				"timeline_entries.timeline_entries_event_" + v + "_check:true " +
				"timeline_entries_p202611.timeline_entries_event_kind_" + v + "_check:true " +
				"timeline_entries_p202611.timeline_entries_event_" + v + "_check:true " +
				"timeline_entries.timeline_entries_system_event_" + v + "_check:true " +
				"timeline_entries.timeline_entries_system_" + v + "_check:true " +
				"timeline_entries_p202611.timeline_entries_system_event_" + v + "_check:true " +
				"timeline_entries_p202611.timeline_entries_system_" + v + "_check:true " +
				"webhook_events.webhook_events_event_" + v + "_check:true " +
				"open_group_updates.open_group_updates_kind_" + kinds + "_check:true"
		}
		if got, want := checks(t), version("v2", "v5"); got != want {
			t.Fatalf("before up: constraints\n%s\nwant\n%s", got, want)
		}

		if err := e.mm.Migrate(32); err != nil {
			t.Fatalf("up to 32: %v", err)
		}
		if got, want := checks(t), version("v3", "v6"); got != want {
			t.Errorf("after up: constraints\n%s\nwant\n%s", got, want)
		}
		for what, sql := range map[string]string{
			"the Route Destination with any": `SELECT count(*) FROM route_destinations WHERE severity_condition = 'any'`,
			"the Route with the defaults":    `SELECT count(*) FROM routes WHERE NOT deliver_to_teams AND run_team_chains`,
			"the delivery without entries":   `SELECT count(*) FROM deliveries WHERE entries = '[]'`,
			"the entry of 0031":              `SELECT count(*) FROM timeline_entries WHERE event = 'team_joined'`,
			"the event of 0031":              `SELECT count(*) FROM webhook_events WHERE event = 'team_joined'`,
			"the row of 0031":                `SELECT count(*) FROM open_group_updates`,
			"the validated conditions": `SELECT count(*) FROM pg_constraint
				WHERE conname = 'route_destinations_severity_condition_check' AND convalidated`,
			"the index of the Teams of a Destination": `SELECT count(*) FROM pg_indexes
				WHERE indexname = 'team_destinations_destination_idx' AND indexdef LIKE '%(org_id, destination_id)'`,
		} {
			if got := e.count(t, sql); got != 1 {
				t.Errorf("after up: %d rows of %s", got, what)
			}
		}
		for name, err := range map[string]error{
			"destination_joined": entry(t, "destination_joined", "system",
				`system_event, destination_id|'destination_joined', (SELECT id FROM destinations)`),
			"a webhook event destination_joined": hook(t, "destination_joined"),
			"a row of team_destinations":         update(t, "team_destinations"),
		} {
			if err != nil {
				t.Errorf("after up, %s: %v", name, err)
			}
		}
		refused(t, "destination_joined of kind alerts", entry(t, "destination_joined", "alerts", ""),
			"timeline_entries_event_kind_v3_check")
		refused(t, "destination_joined as unknown_team_value", entry(t, "destination_joined", "system",
			`system_event|'unknown_team_value'`), "timeline_entries_system_v3_check")
		refused(t, "an unknown event", entry(t, "destination_left", "system", joined),
			"timeline_entries_event_kind_v3_check")
		refused(t, "an unknown webhook event", hook(t, "destination_left"), "webhook_events_event_v3_check")
		refused(t, "a row of an unknown kind", update(t, "team_routes"), "open_group_updates_kind_v6_check")
		e.exec(t, `INSERT INTO team_destinations (org_id, team_id, destination_id, severity_condition, added_at)
			SELECT t.org_id, t.id, d.id, 'below_critical', '2026-11-05' FROM teams t, destinations d`)
		e.exec(t, `UPDATE route_destinations SET severity_condition = 'critical'`)
		e.exec(t, `UPDATE deliveries SET entries = '[{"kind": "route", "severity_condition": "critical"}]'`)
		_, err := e.d.Pool.Exec(t.Context(), `UPDATE team_destinations SET severity_condition = 'warning'`)
		refused(t, "an unknown condition of a Team", err, "team_destinations_severity_condition_check")
		_, err = e.d.Pool.Exec(t.Context(), `UPDATE route_destinations SET severity_condition = 'warning'`)
		refused(t, "an unknown condition of a Route", err, "route_destinations_severity_condition_check")
		_, err = e.d.Pool.Exec(t.Context(), `UPDATE deliveries SET entries = '{}'`)
		refused(t, "entries that are no list", err, "deliveries_entries_check")
		_, err = e.d.Pool.Exec(t.Context(), `INSERT INTO team_destinations (org_id, team_id, destination_id, added_at)
			SELECT t.org_id, t.id, d.id, '2026-11-05' FROM teams t, destinations d`)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23505" {
			t.Errorf("a Destination twice in a Team: %v", err)
		}

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v >= 32 {
			t.Errorf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if got, want := checks(t), version("v2", "v5"); got != want {
			t.Errorf("after down: constraints\n%s\nwant\n%s", got, want)
		}
		for what, sql := range map[string]string{
			"destination_joined":             `SELECT count(*) FROM timeline_entries WHERE event = 'destination_joined'`,
			"its webhook event":              `SELECT count(*) FROM webhook_events WHERE event = 'destination_joined'`,
			"the row of team_destinations":   `SELECT count(*) FROM open_group_updates WHERE kind = 'team_destinations'`,
			"the table of Team Destinations": `SELECT count(*) FROM pg_tables WHERE tablename = 'team_destinations'`,
		} {
			if got := e.count(t, sql); got != 0 {
				t.Errorf("after down: %s is left", what)
			}
		}
		for what, sql := range map[string]string{
			"the entry of 0031": `SELECT count(*) FROM timeline_entries WHERE event = 'team_joined'`,
			"the event of 0031": `SELECT count(*) FROM webhook_events WHERE event = 'team_joined'`,
			"the row of 0031":   `SELECT count(*) FROM open_group_updates`,
		} {
			if got := e.count(t, sql); got != 1 {
				t.Errorf("after down: %d rows of %s", got, what)
			}
		}

		if err := e.mm.Migrate(32); err != nil {
			t.Fatalf("up again: %v", err)
		}
		if n := e.count(t, `SELECT count(*) FROM route_destinations WHERE severity_condition = 'any'`); n != 1 {
			t.Error("up again: the Route Destination is not any")
		}
	})
}

// TestIntegrationGatewayContacts runs 0033 over a database at 32 with a User, a web session and a Bridge Connection:
// the tables take a contact of 1 to 200 characters with its GC public_id, at most one confirmed contact per User and
// gateway, and a code tied to the session with the 32-byte hashes of its code and its contact; a code outlives its
// contact, without it, and goes with its session. Down drops both tables and keeps the rest; up again works. The
// versions are reached by number.
func TestIntegrationGatewayContacts(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 32)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000PA', 'petr', 'petr', 'responder', 'local', 'active', now(), now()
			FROM organizations`)
		e.exec(t, `INSERT INTO sessions (org_id, public_id, user_id, token_hash, state, method, created_at, last_used_at,
			idle_expires_at, expires_at)
			SELECT org_id, 'SN0000000000PA', id, sha256('s'::bytea), 'active', 'local', now(), now(), now(), now()
			FROM users WHERE login = 'petr'`)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, bridge_base_url, bridge_event_delivery,
			bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at,
			updated_at)
			SELECT id, 'CN0000000000G1', 'bridge', 'gw', 'http://gw', 'poll', '\x00', 'k1', now(), 1, 1, now(), now()
			FROM organizations`)
		if err := e.mm.Migrate(33); err != nil {
			t.Fatalf("up to 33: %v", err)
		}
		refusedBy := func(t *testing.T, err error, constraint string) {
			t.Helper()
			var pe *pgconn.PgError
			if !errors.As(err, &pe) || pe.ConstraintName != constraint {
				t.Errorf("refused by %v, want %s", err, constraint)
			}
		}
		contact := func(id, text string, confirmed bool) error {
			at := "NULL"
			if confirmed {
				at = "now()"
			}
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO gateway_contacts (org_id, public_id, user_id,
				connection_id, contact, confirmed_at, created_at)
				SELECT u.org_id, $1, u.id, c.id, $2, `+at+`, now() FROM users u, connections c
				WHERE u.login = 'petr' AND c.public_id = 'CN0000000000G1'`, id, text)
			return err
		}
		if err := contact("GC0000000000A1", "+10000000001", true); err != nil {
			t.Fatal(err)
		}
		if err := contact("GC0000000000A2", "+10000000002", false); err != nil {
			t.Errorf("an unconfirmed contact next to the confirmed one: %v", err)
		}
		refusedBy(t, contact("GC0000000000A3", "+10000000003", true), "gateway_contacts_confirmed_key")
		refusedBy(t, contact("GC0000000000A4", "", false), "gateway_contacts_contact_check")
		refusedBy(t, contact("GC0000000000A5", strings.Repeat("1", 201), false), "gateway_contacts_contact_check")
		refusedBy(t, contact("XX0000000000A6", "+10000000006", false), "gateway_contacts_public_id_check")
		if err := contact("GC0000000000A7", strings.Repeat("я", 200), false); err != nil {
			t.Errorf("a contact of 200 characters: %v", err)
		}
		code := func(contactID string) error {
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO gateway_contact_codes (org_id, user_id, contact_id,
				contact_hash, session_id, code_hash, created_at, expires_at)
				SELECT g.org_id, g.user_id, g.id, sha256(g.contact::bytea), s.id, sha256('123456'::bytea), now(),
				       now() + interval '10 minutes'
				FROM gateway_contacts g, sessions s WHERE g.public_id = $1 AND s.public_id = 'SN0000000000PA'`,
				contactID)
			return err
		}
		if err := code("GC0000000000A2"); err != nil {
			t.Fatal(err)
		}
		e.exec(t, `DELETE FROM gateway_contacts WHERE public_id = 'GC0000000000A2'`)
		if got := e.count(t, `SELECT count(*) FROM gateway_contact_codes WHERE contact_id IS NULL`); got != 1 {
			t.Errorf("the code of a removed contact: %d", got)
		}
		e.exec(t, `DELETE FROM sessions WHERE public_id = 'SN0000000000PA'`)
		if got := e.count(t, `SELECT count(*) FROM gateway_contact_codes`); got != 0 {
			t.Errorf("codes after the session went: %d", got)
		}

		e.step(t, -1)
		if got := e.count(t, `SELECT count(*) FROM pg_class WHERE relname IN ('gateway_contacts',
			'gateway_contact_codes')`); got != 0 {
			t.Errorf("after down: %d tables left", got)
		}
		if got := e.count(t, `SELECT count(*) FROM users WHERE login = 'petr'`); got != 1 {
			t.Errorf("after down: %d users", got)
		}
		if err := e.mm.Migrate(33); err != nil {
			t.Errorf("up again: %v", err)
		}
	})
}

// TestIntegrationGatewayCalls runs 0034 over a database at 33 with a partition of timeline_entries holding an entry of
// every kind of _v3, a webhook event of _v3, a User with a confirmed contact at a Notification gateway and an Alert
// Group: the kind, event, event kind, Mention and transport CHECKs of _v4 replace the old ones on the parent and the
// partition, validated, and take every row of _v3 with page_not_delivered of the kind escalation, the Mention paged
// and the Transport gateway; gateway_calls takes a call with its CA public_id, one waiting call per person and
// gateway, a lease only with its owner, a reason only Not delivered, and keeps the call of a removed contact without
// it; an Alert Group deleted takes its items. Down drops the tables and columns, deletes the escalation entries and
// their webhook events and restores the old CHECKs, validated; up again works.
func TestIntegrationGatewayCalls(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 33)
		e.exec(t, `CREATE TABLE timeline_entries_p202611 PARTITION OF timeline_entries
			FOR VALUES FROM ('2026-11-01 00:00:00+00') TO ('2026-12-01 00:00:00+00')`)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000PA', 'petr', 'petr', 'responder', 'local', 'active', '2026-11-07', '2026-11-07'
			FROM organizations`)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, bridge_base_url, bridge_event_delivery,
			bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at,
			updated_at)
			SELECT id, 'CN0000000000G1', 'bridge', 'gw', 'http://gw', 'poll', '\x00', 'k1', '2026-11-07', 1, 1,
				'2026-11-07', '2026-11-07'
			FROM organizations`)
		e.exec(t, `INSERT INTO gateway_contacts (org_id, public_id, user_id, connection_id, contact, confirmed_at,
			created_at)
			SELECT u.org_id, 'GC0000000000A1', u.id, c.id, '+10000000001', '2026-11-07', '2026-11-07'
			FROM users u, connections c`)
		e.exec(t, `INSERT INTO integrations (org_id, public_id, name, connection_mode, static_labels,
			duplicate_window_seconds, heartbeat_enabled, heartbeat_timeout_seconds, heartbeat_state, created_at,
			updated_at)
			SELECT id, 'NT0000000000E1', 'am', 'webhook_only', '{}', 45, false, 300, 'not_configured', '2026-11-07',
				'2026-11-07'
			FROM organizations`)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000E1', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', false, 60,
				false, 60, 60, false, '2026-11-07', '2026-11-07'
			FROM organizations`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
			signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
			limiter_per_seconds, health, created_at, updated_at)
			SELECT id, 'DS0000000000E1', 'webhook', 'hook', 'events', '{}', '\x00', 'k1', '2026-11-07', '{}', 1, 1,
				'healthy', '2026-11-07', '2026-11-07'
			FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000E1', 1, id, '{alertname}', '{}', sha256('e1'), 't', '{}', '{}',
				ARRAY[(SELECT id FROM integrations)], 'firing', 'warning', false, '2026-11-07', '2026-11-07'
			FROM routes`)
		n := 0
		entry := func(t *testing.T, kind, event, extra string) error {
			t.Helper()
			n++
			columns, values := "", ""
			if extra != "" {
				parts := strings.SplitN(extra, "|", 2)
				columns, values = ", "+parts[0], ", "+parts[1]
			}
			ev, seq, loud := "NULL", "NULL", "NULL"
			if event != "" {
				ev, seq, loud = "'"+event+"'", fmt.Sprint(n), "'quiet'"
			}
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO timeline_entries (org_id, public_id, alert_group_id, at,
				kind, event, event_seq, loudness, actor_kind, transport`+columns+`)
				SELECT org_id, $1, id, '2026-11-07 12:00:00+00', $2, `+ev+`, `+seq+`, `+loud+`, 'system', 'system'`+
				values+` FROM alert_groups`, fmt.Sprintf("TE0000000%05d", n), kind)
			return err
		}
		hook := func(t *testing.T, event string) error {
			t.Helper()
			n++
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO webhook_events (org_id, destination_id, alert_group_id,
				sequence, webhook_id, event, notify, occurred_at, body, state, next_attempt_at, created_at)
				SELECT g.org_id, d.id, g.id, $1, $2, $3, false, '2026-11-07', '{}', 'pending', '2026-11-07',
					'2026-11-07'
				FROM alert_groups g, destinations d`, n, fmt.Sprintf("wh-%d", n), event)
			return err
		}
		// refused checks that err is the refusal by one of the constraints, separated by |.
		refused := func(t *testing.T, name string, err error, constraints string) {
			t.Helper()
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok ||
				!slices.Contains(strings.Split(constraints, "|"), pe.ConstraintName) {
				t.Errorf("%s: %v", name, err)
			}
		}
		for _, c := range []struct{ kind, event, extra string }{
			{"status", "acknowledged", ""}, {"alerts", "team_joined", ""}, {"timers", "reminder", ""},
			{"system", "destination_joined", `system_event|'destination_joined'`},
			{"system", "", `system_event, mentions|'muster_unavailable', '{owner,rise_to_urgent}'`},
		} {
			if err := entry(t, c.kind, c.event, c.extra); err != nil {
				t.Fatalf("%s before up: %v", c.event, err)
			}
		}
		if err := hook(t, "destination_joined"); err != nil {
			t.Fatal(err)
		}
		const escalation = `paged_user_ids|ARRAY[(SELECT id FROM users)]`
		if err := entry(t, "escalation", "page_not_delivered", ""); err == nil {
			t.Error("escalation before up was taken")
		} else if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" ||
			!strings.HasPrefix(pe.ConstraintName, "timeline_entries_") {
			t.Errorf("escalation before up: %v", err)
		}
		refused(t, "a webhook event page_not_delivered before up", hook(t, "page_not_delivered"),
			"webhook_events_event_v3_check")
		checks := func(t *testing.T) string {
			t.Helper()
			parts := []string{"timeline_entries", "timeline_entries_p202611"}
			return e.constraints(t, parts, "timeline_entries_kind") + " " +
				e.constraints(t, parts, "timeline_entries_event") + " " +
				e.constraints(t, parts, "timeline_entries_mentions") + " " +
				e.constraints(t, parts, "timeline_entries_transport") + " " +
				e.constraints(t, []string{"audit_log"}, "audit_log_transport") + " " +
				e.constraints(t, []string{"webhook_events"}, "webhook_events_event")
		}
		before := checks(t)
		if !strings.Contains(before, "timeline_entries.timeline_entries_kind_check:true") ||
			!strings.Contains(before, "timeline_entries_p202611.timeline_entries_event_v3_check:true") {
			t.Fatalf("before up: constraints %s", before)
		}

		if err := e.mm.Migrate(34); err != nil {
			t.Fatalf("up to 34: %v", err)
		}
		after := checks(t)
		for _, want := range []string{"timeline_entries_kind_v4_check:true", "timeline_entries_event_v4_check:true",
			"timeline_entries_event_kind_v4_check:true", "timeline_entries_mentions_v4_check:true",
			"timeline_entries_transport_v4_check:true", "audit_log_transport_v4_check:true",
			"webhook_events_event_v4_check:true"} {
			if strings.Count(after, want) < 1 || (strings.HasPrefix(want, "timeline") &&
				!strings.Contains(after, "timeline_entries_p202611."+want)) {
				t.Errorf("after up: %s missing in %s", want, after)
			}
		}
		for _, gone := range []string{"timeline_entries_kind_check", "timeline_entries_event_v3_check",
			"timeline_entries_mentions_check", "timeline_entries_transport_v3_check", "audit_log_transport_v3_check",
			"webhook_events_event_v3_check"} {
			if strings.Contains(after, "."+gone+":") {
				t.Errorf("after up: %s is left", gone)
			}
		}
		if err := entry(t, "escalation", "page_not_delivered", `paged_user_ids, gateway_connection_id, reason|
			ARRAY[(SELECT id FROM users)], (SELECT id FROM connections), 'call_refused'`); err != nil {
			t.Errorf("page_not_delivered: %v", err)
		}
		if err := entry(t, "escalation", "paged",
			`mentions, paged_user_ids|'{paged}', ARRAY[(SELECT id FROM users)]`); err != nil {
			t.Errorf("paged: %v", err)
		}
		if _, err := e.d.Pool.Exec(t.Context(), `UPDATE timeline_entries SET transport = 'gateway', actor_kind = 'user',
			actor_user_id = (SELECT id FROM users) WHERE event = 'acknowledged'`); err != nil {
			t.Errorf("the Transport gateway: %v", err)
		}
		for _, ev := range []string{"page_not_delivered", "paged", "escalation_step_skipped", "assignees_changed",
			"escalation_webhook"} {
			if err := hook(t, ev); err != nil {
				t.Errorf("a webhook event %s: %v", ev, err)
			}
		}
		refused(t, "page_not_delivered of kind system", entry(t, "system", "page_not_delivered",
			`system_event|'muster_unavailable'`), "timeline_entries_event_kind_v4_check")
		refused(t, "an unknown kind", entry(t, "paging", "page_not_delivered", ""),
			"timeline_entries_kind_v4_check|timeline_entries_event_kind_v4_check")
		refused(t, "an unknown Mention", entry(t, "escalation", "paged", `mentions|'{called}'`),
			"timeline_entries_mentions_v4_check")
		_, err := e.d.Pool.Exec(t.Context(), `UPDATE timeline_entries SET transport = 'phone'
			WHERE event = 'acknowledged'`)
		refused(t, "an unknown Transport", err, "timeline_entries_transport_v4_check")

		call := func(id, state, extra string) error {
			columns, values := "", ""
			if extra != "" {
				parts := strings.SplitN(extra, "|", 2)
				columns, values = ", "+parts[0], ", "+parts[1]
			}
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO gateway_calls (org_id, public_id, connection_id, user_id,
				state, created_at`+columns+`)
				SELECT u.org_id, $1, c.id, u.id, $2, '2026-11-07'`+values+` FROM users u, connections c`, id, state)
			return err
		}
		const columns = `contact_id, language, text, first_attempt_at, next_attempt_at`
		const values = `(SELECT id FROM gateway_contacts), 'en', 'Muster: 1 Alert Group needs you.', '2026-11-07',
			'2026-11-07'`
		const sending = columns + "|" + values
		if err := call("CA0000000000A1", "waiting", `not_before, next_attempt_at|'2026-11-07', '2026-11-07'`); err != nil {
			t.Fatal(err)
		}
		if err := call("CA0000000000A2", "sending", sending); err != nil {
			t.Fatal(err)
		}
		if err := call("CA0000000000A3", "waiting", ""); err != nil {
			pe, ok := errors.AsType[*pgconn.PgError](err)
			if !ok || pe.Code != "23505" || pe.ConstraintName != "gateway_calls_waiting_key" {
				t.Errorf("a second waiting call: %v", err)
			}
		} else {
			t.Error("a second waiting call was taken")
		}
		refused(t, "a call of another prefix", call("XX0000000000A4", "accepted", `ended_at|'2026-11-07'`),
			"gateway_calls_public_id_check")
		refused(t, "a lease without an owner", call("CA0000000000A5", "sending",
			`lease_until, `+columns+`|'2026-11-07', `+values), "gateway_calls_lease_check")
		refused(t, "Not delivered without a reason", call("CA0000000000A6", "not_delivered", `ended_at|'2026-11-07'`),
			"gateway_calls_reason_check")
		refused(t, "an ended call without its end", call("CA0000000000A7", "accepted", ""), "gateway_calls_ended_check")
		refused(t, "an unknown state", call("CA0000000000A8", "ringing", `ended_at|'2026-11-07'`),
			"gateway_calls_state_check")
		refused(t, "a text before the first attempt", call("CA0000000000A9", "dropped",
			`ended_at, text, language|'2026-11-07', 'x', 'en'`), "gateway_calls_text_check")
		refused(t, "a call being sent without its text", call("CA0000000000AA", "sending",
			`contact_id, language, first_attempt_at, next_attempt_at|(SELECT id FROM gateway_contacts), 'en',
			'2026-11-07', '2026-11-07'`), "gateway_calls_text_check")
		if err := call("CA0000000000AB", "accepted", `language, first_attempt_at, ended_at|'en', '2026-11-07',
			'2026-11-07'`); err != nil {
			t.Errorf("an ended call without its text: %v", err)
		}
		e.exec(t, `INSERT INTO gateway_call_items (org_id, call_id, alert_group_id, queued_at)
			SELECT c.org_id, c.id, g.id, '2026-11-07' FROM gateway_calls c, alert_groups g`)
		e.exec(t, `DELETE FROM gateway_contacts`)
		if got := e.count(t, `SELECT count(*) FROM gateway_calls WHERE public_id = 'CA0000000000A2'
			AND contact_id IS NULL`); got != 1 {
			t.Error("the call of a removed contact")
		}
		for what, sql := range map[string]string{
			"the index of the waiting call": `SELECT count(*) FROM pg_indexes WHERE indexname = 'gateway_calls_waiting_key'
				AND indexdef LIKE '%(connection_id, user_id) WHERE (state = ''waiting''::text)'`,
			"the claim index": `SELECT count(*) FROM pg_indexes WHERE indexname = 'gateway_calls_due_idx'
				AND indexdef LIKE '%(org_id, next_attempt_at)%'`,
			"the index of the contact": `SELECT count(*) FROM pg_indexes WHERE indexname = 'gateway_calls_contact_idx'`,
			"the index of the items' Alert Groups": `SELECT count(*) FROM pg_indexes
				WHERE indexname = 'gateway_call_items_alert_group_idx'`,
		} {
			if got := e.count(t, sql); got != 1 {
				t.Errorf("after up: %d rows of %s", got, what)
			}
		}
		e.exec(t, `DELETE FROM timeline_entries`)
		e.exec(t, `DELETE FROM webhook_events`)
		e.exec(t, `DELETE FROM alert_groups`)
		if got := e.count(t, `SELECT count(*) FROM gateway_call_items`); got != 0 {
			t.Errorf("%d items of a deleted Alert Group", got)
		}
		// The rows of the down migration: the entries again, with an escalation one and a webhook event of it.
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000E2', 2, id, '{alertname}', '{}', sha256('e2'), 't', '{}', '{}',
				ARRAY[(SELECT id FROM integrations)], 'firing', 'warning', false, '2026-11-07', '2026-11-07'
			FROM routes`)
		for _, c := range []struct{ kind, event, extra string }{
			{"status", "acknowledged", ""}, {"system", "destination_joined", `system_event|'destination_joined'`},
			{"escalation", "page_not_delivered", escalation},
			{"timers", "reminder", `mentions|'{owner,paged}'`},
		} {
			if err := entry(t, c.kind, c.event, c.extra); err != nil {
				t.Fatalf("%s after up: %v", c.event, err)
			}
		}
		if err := hook(t, "page_not_delivered"); err != nil {
			t.Fatal(err)
		}
		if err := hook(t, "destination_joined"); err != nil {
			t.Fatal(err)
		}

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 33 {
			t.Errorf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if got := checks(t); got != before {
			t.Errorf("after down: constraints\n%s\nwant\n%s", got, before)
		}
		for what, sql := range map[string]string{
			"the escalation entry": `SELECT count(*) FROM timeline_entries WHERE kind = 'escalation'`,
			"its webhook event":    `SELECT count(*) FROM webhook_events WHERE event = 'page_not_delivered'`,
			"the Mention paged":    `SELECT count(*) FROM timeline_entries WHERE 'paged' = ANY(mentions)`,
			"the tables of calls":  `SELECT count(*) FROM pg_tables WHERE tablename LIKE 'gateway_call%'`,
			"the columns of the Timeline": `SELECT count(*) FROM information_schema.columns
				WHERE table_name = 'timeline_entries' AND column_name IN ('paged_user_ids', 'gateway_connection_id')`,
		} {
			if got := e.count(t, sql); got != 0 {
				t.Errorf("after down: %d rows of %s", got, what)
			}
		}
		for what, sql := range map[string]string{
			"the entry of _v3":         `SELECT count(*) FROM timeline_entries WHERE event = 'destination_joined'`,
			"the webhook event of _v3": `SELECT count(*) FROM webhook_events WHERE event = 'destination_joined'`,
			"the reminder":             `SELECT count(*) FROM timeline_entries WHERE mentions = '{owner}'`,
		} {
			if got := e.count(t, sql); got != 1 {
				t.Errorf("after down: %d rows of %s", got, what)
			}
		}
		if err := e.mm.Migrate(34); err != nil {
			t.Fatalf("up again: %v", err)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_tables WHERE tablename LIKE 'gateway_call%'`); got != 2 {
			t.Errorf("up again: %d tables of calls", got)
		}
	})
}

// TestIntegrationGatewayCallSignature runs 0035 over a database at 34 with a call that a replica of an earlier version
// started: it keeps the call, without action data or key id, and a call takes both; down drops the two columns and
// keeps the calls; up again works.
func TestIntegrationGatewayCallSignature(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 34)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000PA', 'petr', 'petr', 'responder', 'local', 'active', now(), now()
			FROM organizations`)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, bridge_base_url, bridge_event_delivery,
			bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at,
			updated_at)
			SELECT id, 'CN0000000000G1', 'bridge', 'gw', 'http://gw', 'poll', '\x00', 'k1', now(), 1, 1, now(), now()
			FROM organizations`)
		e.exec(t, `INSERT INTO gateway_calls (org_id, public_id, connection_id, user_id, state, language, text,
			first_attempt_at, next_attempt_at, created_at)
			SELECT u.org_id, 'CA0000000000A1', c.id, u.id, 'sending', 'en', 'Muster: 1 Alert Group needs you.', now(),
				now(), now()
			FROM users u, connections c`)
		if err := e.mm.Migrate(35); err != nil {
			t.Fatalf("up to 35: %v", err)
		}
		if got := e.count(t, `SELECT count(*) FROM gateway_calls
			WHERE public_id = 'CA0000000000A1' AND action_data IS NULL AND button_key_id IS NULL`); got != 1 {
			t.Errorf("the call of an earlier version: %d rows", got)
		}
		e.exec(t, `UPDATE gateway_calls SET action_data = 'AQ', button_key_id = 'k-00000001'`)
		e.step(t, -1)
		if got := e.count(t, `SELECT count(*) FROM information_schema.columns
			WHERE table_name = 'gateway_calls' AND column_name IN ('action_data', 'button_key_id')`); got != 0 {
			t.Errorf("after down: %d columns left", got)
		}
		if got := e.count(t, `SELECT count(*) FROM gateway_calls`); got != 1 {
			t.Errorf("after down: %d calls", got)
		}
		if err := e.mm.Migrate(35); err != nil {
			t.Errorf("up again: %v", err)
		}
	})
}

// TestIntegrationGatewayBroken runs 0036 over a database at 35 with a Bridge Connection: it keeps the Connection, not
// Broken; the CHECKs refuse a Broken state without its reason or next probe and a lease without its owner, and the
// partial index takes a Broken gateway; down drops the columns, the CHECKs and the index and keeps the Connection; up
// again works.
func TestIntegrationGatewayBroken(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 35)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, bridge_base_url, bridge_event_delivery,
			bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at,
			updated_at)
			SELECT id, 'CN0000000000G1', 'bridge', 'gw', 'http://gw', 'poll', '\x00', 'k1', now(), 1, 1, now(), now()
			FROM organizations`)
		if err := e.mm.Migrate(36); err != nil {
			t.Fatalf("up to 36: %v", err)
		}
		if got := e.count(t, `SELECT count(*) FROM connections WHERE public_id = 'CN0000000000G1'
			AND gateway_broken_since IS NULL AND gateway_broken_reason IS NULL AND gateway_next_probe_at IS NULL
			AND gateway_probe_lease_owner IS NULL AND gateway_probe_lease_until IS NULL
			AND gateway_recovered_at IS NULL`); got != 1 {
			t.Errorf("the Connection of an earlier version: %d rows", got)
		}
		for name, set := range map[string]string{
			"no reason":     `gateway_broken_since = now(), gateway_next_probe_at = now()`,
			"no next probe": `gateway_broken_since = now(), gateway_broken_reason = 'x'`,
			"a reason only": `gateway_broken_reason = 'x'`,
			"no lease end":  `gateway_probe_lease_owner = 'r1'`,
			"no owner":      `gateway_probe_lease_until = now()`,
		} {
			if _, err := e.d.Pool.Exec(t.Context(), `UPDATE connections SET `+set); err == nil {
				t.Errorf("%s: no CHECK refused it", name)
			}
		}
		e.exec(t, `UPDATE connections SET gateway_broken_since = now(), gateway_broken_reason = '401 Unauthorized',
			gateway_next_probe_at = now(), gateway_probe_lease_owner = 'r1', gateway_probe_lease_until = now()`)
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname = 'connections_gateway_probe_idx'
			AND indexdef LIKE '%(org_id, gateway_next_probe_at) WHERE (gateway_broken_since IS NOT NULL)%'`); got != 1 {
			t.Errorf("the partial index of the probes: %d", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname = 'gateway_calls_failed_idx'
			AND indexdef LIKE '%(org_id, connection_id, ended_at) WHERE (state = ''not_delivered''::text)%'`); got != 1 {
			t.Errorf("the partial index of the failed calls: %d", got)
		}
		e.step(t, -1)
		if got := e.count(t, `SELECT count(*) FROM information_schema.columns
			WHERE table_name = 'connections' AND column_name LIKE 'gateway\_%'`); got != 0 {
			t.Errorf("after down: %d columns left", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname IN ('connections_gateway_probe_idx',
			'gateway_calls_failed_idx')`); got != 0 {
			t.Errorf("after down: the index is left")
		}
		if got := e.count(t, `SELECT count(*) FROM connections`); got != 1 {
			t.Errorf("after down: %d connections", got)
		}
		if err := e.mm.Migrate(36); err != nil {
			t.Errorf("up again: %v", err)
		}
	})
}

// TestIntegrationNotificationRules runs 0037 over a database at 36 with an Organization, a User and a Bridge
// Connection: the existing Organization reads the default rules; the CHECKs refuse rules that are not an object with
// the arrays normal and important, a state outside call, no_call and custom, and a gateway without the state call or
// the state call without one; each write of a row takes a new version from the sequence, also after the row was
// deleted; deleting the User deletes the row; down drops the table, the sequence, the column and its CHECK and keeps
// the Organization; up again works.
func TestIntegrationNotificationRules(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 36)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000PA', 'petr', 'petr', 'responder', 'local', 'active', now(), now()
			FROM organizations`)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, bridge_base_url, bridge_event_delivery,
			bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at,
			updated_at)
			SELECT id, 'CN0000000000G1', 'bridge', 'gw', 'http://gw', 'poll', '\x00', 'k1', now(), 1, 1, now(), now()
			FROM organizations`)
		if err := e.mm.Migrate(37); err != nil {
			t.Fatalf("up to 37: %v", err)
		}
		if got := e.count(t, `SELECT count(*) FROM organizations WHERE notification_rules = '{"normal": [{"kind":
			"mention"}], "important": [{"kind": "mention"}, {"kind": "wait", "wait_seconds": 300}, {"kind":
			"mention"}]}'::jsonb`); got != 1 {
			t.Errorf("the existing Organization: %d with the default rules", got)
		}
		refusedBy := func(t *testing.T, sql, constraint string) {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), sql)
			var pe *pgconn.PgError
			if !errors.As(err, &pe) || pe.ConstraintName != constraint {
				t.Errorf("%s: refused by %v, want %s", sql, err, constraint)
			}
		}
		for _, rules := range []string{`'[]'`, `'{"normal": []}'`, `'{"normal": [], "important": {}}'`} {
			refusedBy(t, `UPDATE organizations SET notification_rules = `+rules, "organizations_notification_rules_check")
		}
		insert := func(state, gateway string) string {
			return `INSERT INTO notification_rules (org_id, user_id, state, gateway_connection_id, normal, important,
				updated_at) SELECT org_id, id, '` + state + `', ` + gateway + `, '[]', '[]', now() FROM users`
		}
		const gw = `(SELECT id FROM connections)`
		refusedBy(t, insert("organization", "NULL"), "notification_rules_state_check")
		refusedBy(t, insert("call", "NULL"), "notification_rules_gateway_check")
		refusedBy(t, insert("custom", gw), "notification_rules_gateway_check")
		version := func() int {
			t.Helper()
			return e.count(t, `SELECT version FROM notification_rules`)
		}
		e.exec(t, insert("call", gw))
		first := version()
		e.exec(t, `UPDATE notification_rules SET state = 'no_call', gateway_connection_id = NULL,
			version = nextval('notification_rules_version_seq')`)
		second := version()
		e.exec(t, `DELETE FROM notification_rules`)
		e.exec(t, insert("custom", "NULL"))
		if third := version(); first >= second || second >= third {
			t.Errorf("versions %d, %d, %d", first, second, third)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname = 'notification_rules_gateway_idx'
			AND indexdef LIKE '%(org_id, gateway_connection_id)%'`); got != 1 {
			t.Errorf("the index of the gateway: %d", got)
		}
		e.exec(t, `DELETE FROM users`)
		if got := e.count(t, `SELECT count(*) FROM notification_rules`); got != 0 {
			t.Errorf("after the User's deletion: %d rows", got)
		}
		e.exec(t, insert("custom", "NULL"))
		e.step(t, -1)
		if got := e.count(t, `SELECT count(*) FROM information_schema.tables WHERE table_name = 'notification_rules'`) +
			e.count(t, `SELECT count(*) FROM information_schema.sequences
				WHERE sequence_name = 'notification_rules_version_seq'`) +
			e.count(t, `SELECT count(*) FROM information_schema.columns
				WHERE table_name = 'organizations' AND column_name = 'notification_rules'`); got != 0 {
			t.Errorf("after down: %d of the table, the sequence and the column left", got)
		}
		if got := e.count(t, `SELECT count(*) FROM organizations`); got != 1 {
			t.Errorf("after down: %d organizations", got)
		}
		if err := e.mm.Migrate(37); err != nil {
			t.Errorf("up again: %v", err)
		}
	})
}

// TestIntegrationDeliveriesConfigurationOnly runs 0038 over a database at 37 with a pending delivery: the delivery
// reads configuration_only false; deliveries_due_v2_idx orders the pending deliveries by urgency, then
// configuration_only, then next_attempt_at, and deliveries_due_idx is gone; down restores deliveries_due_idx and drops
// the column and the new index, keeping the delivery; up again works.
func TestIntegrationDeliveriesConfigurationOnly(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 37)
		e.exec(t, `INSERT INTO integrations (org_id, public_id, name, connection_mode, static_labels,
			duplicate_window_seconds, heartbeat_enabled, heartbeat_timeout_seconds, heartbeat_state, created_at,
			updated_at)
			SELECT id, 'NT0000000000C1', 'am', 'webhook_only', '{}', 45, false, 300, 'not_configured', '2026-11-11',
				'2026-11-11'
			FROM organizations`)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000C1', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', false, 60,
				false, 60, 60, false, '2026-11-11', '2026-11-11'
			FROM organizations`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
			signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
			limiter_per_seconds, health, created_at, updated_at)
			SELECT id, 'DS0000000000C1', 'webhook', 'hook', 'events', '{}', '\x00', 'k1', '2026-11-11', '{}', 1, 1,
				'healthy', '2026-11-11', '2026-11-11'
			FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000C1', 1, id, '{alertname}', '{}', sha256('c1'), 't', '{}', '{}',
				ARRAY[(SELECT id FROM integrations)], 'firing', 'warning', false, '2026-11-11', '2026-11-11'
			FROM routes`)
		e.exec(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, urgent, next_attempt_at,
			created_at, updated_at)
			SELECT g.org_id, d.id, g.id, 'pending', false, '2026-11-11', '2026-11-11', '2026-11-11'
			FROM alert_groups g, destinations d`)
		index := func(name, columns string) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname = '`+name+`'
				AND indexdef LIKE '%`+columns+`) WHERE (state = ''pending''::text)'`)
		}
		const oldColumns, newColumns = "(org_id, urgent DESC, next_attempt_at", "(org_id, urgent DESC, configuration_only, next_attempt_at"
		if err := e.mm.Migrate(38); err != nil {
			t.Fatalf("up to 38: %v", err)
		}
		if got := e.count(t, `SELECT count(*) FROM deliveries WHERE NOT configuration_only`); got != 1 {
			t.Errorf("the existing delivery: %d with configuration_only false", got)
		}
		if got := index("deliveries_due_v2_idx", newColumns); got != 1 {
			t.Errorf("deliveries_due_v2_idx: %d", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname = 'deliveries_due_idx'`); got != 0 {
			t.Errorf("deliveries_due_idx after up: %d", got)
		}
		e.exec(t, `UPDATE deliveries SET configuration_only = true`)
		e.step(t, -1)
		if got := index("deliveries_due_idx", oldColumns); got != 1 {
			t.Errorf("deliveries_due_idx after down: %d", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname = 'deliveries_due_v2_idx'`) +
			e.count(t, `SELECT count(*) FROM information_schema.columns
				WHERE table_name = 'deliveries' AND column_name = 'configuration_only'`); got != 0 {
			t.Errorf("after down: %d of the index and the column left", got)
		}
		if got := e.count(t, `SELECT count(*) FROM deliveries`); got != 1 {
			t.Errorf("after down: %d deliveries", got)
		}
		if err := e.mm.Migrate(38); err != nil {
			t.Errorf("up again: %v", err)
		}
	})
}

// TestIntegrationRouteSettingsAndLinksUpdates runs 0039 over a database at 38 with a Route and rows of the kinds of
// 0032: up keeps the rows, validates open_group_updates_kind_v7_check and open_group_updates_route_settings_scope_check
// and drops the kind CHECK of 0032, so that a row of route_message_settings with its Route and one of
// organization_links without a scope are taken, while a row of route_message_settings without a Route and an unknown
// kind are not. Down deletes the rows of the new kinds, keeps the older ones and restores the kind CHECK of 0032,
// validated, without the scope CHECK; up again works.
func TestIntegrationRouteSettingsAndLinksUpdates(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 38)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000S1', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', false, 60,
				false, 60, 60, false, '2026-11-11', '2026-11-11'
			FROM organizations`)
		insert := func(t *testing.T, kind string, withRoute bool) error {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind, route_id, requested_at)
				SELECT id, $1, CASE WHEN $2::boolean THEN (SELECT id FROM routes WHERE public_id = 'RT0000000000S1') END,
					'2026-11-11'
				FROM organizations`, kind, withRoute)
			return err
		}
		for _, kind := range []string{"route_message_labels", "organization_message_settings"} {
			if err := insert(t, kind, kind == "route_message_labels"); err != nil {
				t.Fatalf("a row of %s: %v", kind, err)
			}
		}
		refused := func(t *testing.T, name string, err error, constraint string) {
			t.Helper()
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" || pe.ConstraintName != constraint {
				t.Errorf("%s: %v", name, err)
			}
		}
		refused(t, "a row of organization_links before up", insert(t, "organization_links", false),
			"open_group_updates_kind_v6_check")

		if err := e.mm.Migrate(39); err != nil {
			t.Fatalf("up to 39: %v", err)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 2 {
			t.Errorf("after up: %d rows, want the 2 of 0032", n)
		}
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind"); got !=
			"open_group_updates.open_group_updates_kind_v7_check:true" {
			t.Errorf("after up: the kind checks %q", got)
		}
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_route_settings"); got !=
			"open_group_updates.open_group_updates_route_settings_scope_check:true" {
			t.Errorf("after up: the scope check %q", got)
		}
		if err := insert(t, "route_message_settings", true); err != nil {
			t.Errorf("a row of route_message_settings: %v", err)
		}
		if err := insert(t, "organization_links", false); err != nil {
			t.Errorf("a row of organization_links: %v", err)
		}
		refused(t, "a row of route_message_settings without its route", insert(t, "route_message_settings", false),
			"open_group_updates_route_settings_scope_check")
		refused(t, "a row of an unknown kind", insert(t, "link_rules", false), "open_group_updates_kind_v7_check")

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v >= 39 {
			t.Errorf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates
			WHERE kind IN ('route_message_settings', 'organization_links')`); n != 0 {
			t.Errorf("after down: %d rows of the new kinds are left", n)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 2 {
			t.Errorf("after down: %d rows, want the 2 of 0032", n)
		}
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind"); got !=
			"open_group_updates.open_group_updates_kind_v6_check:true" {
			t.Errorf("after down: the kind checks %q", got)
		}
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_route_settings"); got != "" {
			t.Errorf("after down: the scope check %q", got)
		}
		refused(t, "a row of organization_links after down", insert(t, "organization_links", false),
			"open_group_updates_kind_v6_check")

		if err := e.mm.Migrate(39); err != nil {
			t.Fatalf("up again: %v", err)
		}
		if err := insert(t, "organization_links", false); err != nil {
			t.Errorf("up again: a row of organization_links: %v", err)
		}
	})
}

// TestIntegrationFooterUserUpdates runs 0040 over a database at 39 with a User, a Service account and rows of the
// kinds of 0039: up keeps the rows, adds the partial indexes on who snoozed an Alert Group, validates
// open_group_updates_kind_v8_check, the scope CHECKs and the foreign keys, and drops the kind CHECK of 0039, so that a
// row of user_name or account_links with its User and one of service_account_name with its Service account are taken,
// while one without its scope, one of an unknown User and an unknown kind are not; a removed User takes its row along.
// Down deletes the rows of the new kinds, keeps the older ones, restores the kind CHECK of 0039, validated, and drops
// the columns, the CHECKs and the indexes; up again works.
func TestIntegrationFooterUserUpdates(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 39)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SRAAAAAAAAAAF1', 'footer', 'footer', 'responder', 'local', 'active', '2026-11-11', '2026-11-11'
			FROM organizations`)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SRAAAAAAAAAAF2', 'gone', 'gone', 'responder', 'local', 'active', '2026-11-11', '2026-11-11'
			FROM organizations`)
		e.exec(t, `INSERT INTO service_accounts (org_id, public_id, name, role, status, created_at, updated_at)
			SELECT id, 'SAAAAAAAAAAAF1', 'robot', 'responder', 'active', '2026-11-11', '2026-11-11' FROM organizations`)
		for _, kind := range []string{"organization_links", "organization_message_settings"} {
			e.exec(t, `INSERT INTO open_group_updates (org_id, kind, requested_at)
				SELECT id, '`+kind+`', '2026-11-11' FROM organizations`)
		}
		refused := func(t *testing.T, name string, err error, code, constraint string) {
			t.Helper()
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != code || pe.ConstraintName != constraint {
				t.Errorf("%s: %v", name, err)
			}
		}
		if _, err := e.d.Pool.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind, requested_at)
			SELECT id, 'user_name', '2026-11-11' FROM organizations`); err != nil {
			refused(t, "a row of user_name before up", err, "23514", "open_group_updates_kind_v7_check")
		} else {
			t.Error("a row of user_name before up was taken")
		}

		if err := e.mm.Migrate(40); err != nil {
			t.Fatalf("up to 40: %v", err)
		}
		insert := func(t *testing.T, kind, user, account string) error {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind, user_id,
				service_account_id, requested_at)
				SELECT o.id, $1, (SELECT id FROM users WHERE public_id = $2),
					(SELECT id FROM service_accounts WHERE public_id = $3), '2026-11-11'
				FROM organizations o`, kind, user, account)
			return err
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 2 {
			t.Errorf("after up: %d rows, want the 2 of 0039", n)
		}
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind"); got !=
			"open_group_updates.open_group_updates_kind_v8_check:true" {
			t.Errorf("after up: the kind checks %q", got)
		}
		for _, c := range []string{"open_group_updates_user_scope_check", "open_group_updates_service_account_scope_check",
			"open_group_updates_user_id_fkey", "open_group_updates_service_account_id_fkey"} {
			if got := e.constraints(t, []string{"open_group_updates"}, c); got != "open_group_updates."+c+":true" {
				t.Errorf("after up: %s %q", c, got)
			}
		}
		if n := e.count(t, `SELECT count(*) FROM pg_indexes WHERE tablename = 'alert_groups'
			AND indexname IN ('alert_groups_snoozed_by_user_idx', 'alert_groups_snoozed_by_service_account_idx')
			AND indexdef LIKE '%status <> ''resolved''%'`); n != 2 {
			t.Errorf("after up: %d of the 2 indexes on the open alert groups", n)
		}
		for _, c := range []struct{ kind, user, account string }{{"user_name", "SRAAAAAAAAAAF1", ""},
			{"account_links", "SRAAAAAAAAAAF1", ""}, {"service_account_name", "", "SAAAAAAAAAAAF1"},
			{"user_name", "SRAAAAAAAAAAF2", ""}} {
			if err := insert(t, c.kind, c.user, c.account); err != nil {
				t.Errorf("a row of %s: %v", c.kind, err)
			}
		}
		refused(t, "a row of user_name without its user", insert(t, "user_name", "", ""), "23514",
			"open_group_updates_user_scope_check")
		refused(t, "a row of account_links without its user", insert(t, "account_links", "", ""), "23514",
			"open_group_updates_user_scope_check")
		refused(t, "a row of service_account_name without its service account",
			insert(t, "service_account_name", "", ""), "23514", "open_group_updates_service_account_scope_check")
		refused(t, "a row of an unknown kind", insert(t, "user_links", "SRAAAAAAAAAAF1", ""), "23514",
			"open_group_updates_kind_v8_check")
		if _, err := e.d.Pool.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind, user_id, requested_at)
			SELECT id, 'user_name', -1, '2026-11-11' FROM organizations`); err != nil {
			refused(t, "a row of an unknown user", err, "23503", "open_group_updates_user_id_fkey")
		} else {
			t.Error("a row of an unknown user was taken")
		}
		e.exec(t, `DELETE FROM users WHERE public_id = 'SRAAAAAAAAAAF2'`)
		if n := e.count(t, `SELECT count(*) FROM open_group_updates WHERE kind IN ('user_name', 'account_links',
			'service_account_name')`); n != 3 {
			t.Errorf("after the removal of a user: %d rows of the new kinds, want 3", n)
		}

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v >= 40 {
			t.Errorf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 2 {
			t.Errorf("after down: %d rows, want the 2 of 0039", n)
		}
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind"); got !=
			"open_group_updates.open_group_updates_kind_v7_check:true" {
			t.Errorf("after down: the kind checks %q", got)
		}
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_user"); got != "" {
			t.Errorf("after down: %q", got)
		}
		if n := e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'open_group_updates'
			AND column_name IN ('user_id', 'service_account_id')`); n != 0 {
			t.Errorf("after down: %d of the new columns are left", n)
		}
		if n := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname LIKE 'alert_groups_snoozed_by_%'`); n != 0 {
			t.Errorf("after down: %d of the indexes are left", n)
		}

		if err := e.mm.Migrate(40); err != nil {
			t.Fatalf("up again: %v", err)
		}
		if err := insert(t, "account_links", "SRAAAAAAAAAAF1", ""); err != nil {
			t.Errorf("up again: a row of account_links: %v", err)
		}
	})
}

// TestIntegrationDestinationConnectionUpdates runs 0041 over a database at 40 with a Destination and rows of the kinds
// of 0040 and of destination_buttons: up keeps the rows, validates open_group_updates_kind_v9_check and
// open_group_updates_destination_connection_scope_check and drops the kind CHECK of 0040, so that a row of
// destination_connection with its Destination is taken, while one without it and an unknown kind are not. Down
// deletes the rows of the new kind, keeps the older ones, restores the kind CHECK of 0040, validated, and drops the new
// CHECKs; up again works.
func TestIntegrationDestinationConnectionUpdates(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 40)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
			signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
			limiter_per_seconds, health, created_at, updated_at)
			SELECT id, 'DS0000000000C1', 'webhook', 'hook', 'events', '{}', '\x00', 'k1', '2026-11-15', '{}', 1, 1,
				'healthy', '2026-11-15', '2026-11-15'
			FROM organizations`)
		e.exec(t, `INSERT INTO open_group_updates (org_id, kind, destination_id, requested_at)
			SELECT id, 'destination_buttons', (SELECT id FROM destinations), '2026-11-15' FROM organizations`)
		e.exec(t, `INSERT INTO open_group_updates (org_id, kind, requested_at)
			SELECT id, 'organization_links', '2026-11-15' FROM organizations`)
		insert := func(t *testing.T, kind string, destination bool) error {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind, destination_id,
				requested_at)
				SELECT id, $1, CASE WHEN $2::boolean THEN (SELECT id FROM destinations LIMIT 1) END, '2026-11-15'
				FROM organizations`, kind, destination)
			return err
		}
		refused := func(t *testing.T, name string, err error, constraint string) {
			t.Helper()
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" || pe.ConstraintName != constraint {
				t.Errorf("%s: %v", name, err)
			}
		}
		refused(t, "a row of destination_connection before up", insert(t, "destination_connection", true),
			"open_group_updates_kind_v8_check")

		if err := e.mm.Migrate(41); err != nil {
			t.Fatalf("up to 41: %v", err)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 2 {
			t.Errorf("after up: %d rows, want the 2 of 0040", n)
		}
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind"); got !=
			"open_group_updates.open_group_updates_kind_v9_check:true" {
			t.Errorf("after up: the kind checks %q", got)
		}
		if got := e.constraints(t, []string{"open_group_updates"},
			"open_group_updates_destination_connection_scope_check"); got !=
			"open_group_updates.open_group_updates_destination_connection_scope_check:true" {
			t.Errorf("after up: the scope check %q", got)
		}
		for _, kind := range []string{"destination_connection", "destination_buttons", "service_account_name"} {
			var err error
			if kind == "service_account_name" {
				_, err = e.d.Pool.Exec(t.Context(), `INSERT INTO service_accounts (org_id, public_id, name, role,
					status, created_at, updated_at)
					SELECT id, 'SAAAAAAAAAAAC1', 'robot', 'responder', 'active', '2026-11-15', '2026-11-15'
					FROM organizations`)
				if err == nil {
					_, err = e.d.Pool.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind,
						service_account_id, requested_at)
						SELECT id, 'service_account_name', (SELECT id FROM service_accounts), '2026-11-15'
						FROM organizations`)
				}
			} else {
				err = insert(t, kind, true)
			}
			if err != nil {
				t.Errorf("a row of %s: %v", kind, err)
			}
		}
		refused(t, "a row of destination_connection without its destination",
			insert(t, "destination_connection", false), "open_group_updates_destination_connection_scope_check")
		refused(t, "a row of an unknown kind", insert(t, "destination_channel", true),
			"open_group_updates_kind_v9_check")

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v >= 41 {
			t.Errorf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates WHERE kind = 'destination_connection'`); n != 0 {
			t.Errorf("after down: %d rows of destination_connection", n)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 4 {
			t.Errorf("after down: %d rows, want the 4 of the older kinds", n)
		}
		if got := e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind"); got !=
			"open_group_updates.open_group_updates_kind_v8_check:true" {
			t.Errorf("after down: the kind checks %q", got)
		}
		if got := e.constraints(t, []string{"open_group_updates"},
			"open_group_updates_destination_connection%"); got != "" {
			t.Errorf("after down: the scope check %q", got)
		}
		refused(t, "a row of destination_connection after down", insert(t, "destination_connection", true),
			"open_group_updates_kind_v8_check")

		if err := e.mm.Migrate(41); err != nil {
			t.Fatalf("up again: %v", err)
		}
		if err := insert(t, "destination_connection", true); err != nil {
			t.Errorf("up again: a row of destination_connection: %v", err)
		}
	})
}

// TestIntegrationTeamMentions runs 0042 over a database at 41 with a Team and a Mattermost and a Slack Connection: up
// adds connections.slack_usergroups_read and mattermost_groups_read, null for the existing Connections, and
// team_mentions, which takes one Team mention per Team and Connection, a Slack user group's id of the form S… only and
// a group name of 1 to 64 characters. Down drops the table and the columns; up again works.
func TestIntegrationTeamMentions(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 41)
		e.exec(t, `INSERT INTO teams (org_id, public_id, name, slug, own_working_hours, created_at, updated_at)
			SELECT id, 'TM0000000000M1', 'payments', 'payments', false, '2026-11-15', '2026-11-15' FROM organizations`)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url, bot_token_ciphertext,
			bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at, updated_at)
			SELECT id, 'CN0000000000M1', 'mattermost', 'mm', 'http://mm', '\x02', 'k1', '2026-11-15', 1, 1,
				'2026-11-15', '2026-11-15'
			FROM organizations`)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, slack_event_mode,
			slack_app_token_ciphertext, slack_app_token_key_id, slack_app_token_updated_at, bot_token_ciphertext,
			bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at, updated_at)
			SELECT id, 'CN0000000000S1', 'slack', 'sl', 'socket', '\x01', 'k1', '2026-11-15', '\x02', 'k1',
				'2026-11-15', 1, 1, '2026-11-15', '2026-11-15'
			FROM organizations`)
		insert := func(t *testing.T, conn, group string, usergroup *string) error {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO team_mentions (org_id, team_id, connection_id, group_name,
				slack_usergroup_id, created_at)
				SELECT o.id, (SELECT id FROM teams), (SELECT id FROM connections WHERE public_id = $1), $2, $3,
					'2026-11-15'
				FROM organizations o`, conn, group, usergroup)
			return err
		}
		columns := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM information_schema.columns
				WHERE table_schema = current_schema() AND table_name = 'connections'
					AND column_name IN ('slack_usergroups_read', 'mattermost_groups_read')`)
		}

		if err := e.mm.Migrate(42); err != nil {
			t.Fatalf("up to 42: %v", err)
		}
		if n := columns(t); n != 2 {
			t.Errorf("after up: %d of the two columns", n)
		}
		if n := e.count(t, `SELECT count(*) FROM connections
			WHERE slack_usergroups_read IS NULL AND mattermost_groups_read IS NULL`); n != 2 {
			t.Errorf("after up: %d Connections without a check of their groups, want 2", n)
		}
		usergroup := "S0FAKEPAYTEAM"
		if err := insert(t, "CN0000000000M1", "payments_team", nil); err != nil {
			t.Errorf("a Mattermost Team mention: %v", err)
		}
		if err := insert(t, "CN0000000000S1", "payments-team", &usergroup); err != nil {
			t.Errorf("a Slack Team mention: %v", err)
		}
		if pe, ok := errors.AsType[*pgconn.PgError](insert(t, "CN0000000000M1", "devops_team", nil)); !ok ||
			pe.Code != "23505" {
			t.Errorf("a second Team mention for the Connection: %v", pe)
		}
		e.exec(t, `DELETE FROM team_mentions`)
		bad := "U0FAKEALICE"
		for name, err := range map[string]error{
			"a user id as the user group":   insert(t, "CN0000000000S1", "payments-team", &bad),
			"an empty group name":           insert(t, "CN0000000000M1", "", nil),
			"a group name of 65 characters": insert(t, "CN0000000000M1", strings.Repeat("g", 65), nil),
		} {
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" {
				t.Errorf("%s: %v", name, err)
			}
		}
		if err := insert(t, "CN0000000000M1", strings.Repeat("g", 64), nil); err != nil {
			t.Errorf("a group name of 64 characters: %v", err)
		}
		if n := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname = 'team_mentions_connection_idx'`); n != 1 {
			t.Errorf("after up: %d indexes of the Team mentions of a Connection", n)
		}

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 41 {
			t.Errorf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if n := e.count(t, `SELECT count(*) FROM pg_class WHERE relname = 'team_mentions'`); n != 0 {
			t.Error("after down: team_mentions is still there")
		}
		if n := columns(t); n != 0 {
			t.Errorf("after down: %d of the two columns", n)
		}

		if err := e.mm.Migrate(42); err != nil {
			t.Fatalf("up again: %v", err)
		}
		if err := insert(t, "CN0000000000S1", "payments-team", &usergroup); err != nil {
			t.Errorf("up again: a Slack Team mention: %v", err)
		}
	})
}

// TestIntegrationMentionEntries runs 0043 over a database with a Destination of a Team, the delivery events of a Storm
// summary in a partition, and settings that mention nobody: up converts the L1 settings into entries — the everyone
// choice with storm_started where new_alert_group is among its kinds, then the Users — adds "Team {Team}" to a
// Destination of the Team that names it in no entry, Telegram excepted, leaves destinations.mentions as it found it,
// and swaps the Mention CHECK of delivery_events, validated on the parent and the partition, so that storm_started is
// accepted; the CHECKs of the table refuse a target with the fields of another kind and an entry without events; down
// drops the table, turns storm_started back into new_alert_group and restores the old CHECK; up again works. The
// conversion itself is compared with mentions.FromSettings in internal/mentions.
func TestIntegrationMentionEntries(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 42)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000AA', 'alice', 'Alice', 'responder', 'local', 'active', '2026-11-16', '2026-11-16'
			FROM organizations`)
		e.exec(t, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
			SELECT id, 'TM0000000000PA', 'Payments', 'payments', '2026-11-16', '2026-11-16' FROM organizations`)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, telegram_bot_api_base_url,
			telegram_update_mode, bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit,
			limiter_per_seconds, created_at, updated_at)
			SELECT id, 'CN0000000000TG', 'telegram', 'tg', 'http://tg', 'long_polling', '\x01', 'k1', '2026-11-16', 1, 1,
				'2026-11-16', '2026-11-16'
			FROM organizations`)
		nobody := `{"new_alert_group":{"everyone":"none","user_ids":[],"groups":[]},` +
			`"new_alerts":{"everyone":"none","user_ids":[],"groups":[]},"reopen":{"everyone":"none","user_ids":[],` +
			`"groups":[]},"ack_timeout":{"everyone":"none","user_ids":[],"groups":[]},"snooze_ended":{"everyone":` +
			`"none","user_ids":[],"groups":[]},"rise_to_urgent":{"everyone":"none","user_ids":[],"groups":[]}}`
		ac5 := strings.Replace(strings.Replace(nobody, `"new_alert_group":{"everyone":"none"`,
			`"new_alert_group":{"everyone":"channel"`, 1), `"ack_timeout":{"everyone":"none","user_ids":[]`,
			`"ack_timeout":{"everyone":"none","user_ids":["SR0000000000AA"]`, 1)
		hook := func(publicID, mentions string) {
			e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
				signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
				limiter_per_seconds, health, created_at, updated_at)
				SELECT id, '`+publicID+`', 'webhook', '`+publicID+`', 'events', '{}', '\x00', 'k1', '2026-11-16',
					'`+mentions+`', 1, 1, 'healthy', '2026-11-16', '2026-11-16'
				FROM organizations`)
		}
		hook("DS0000000000A5", ac5)
		hook("DS0000000000NB", nobody)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, connection_id, telegram_channel_id,
			mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
			SELECT o.id, 'DS0000000000TG', 'telegram', 'tg', c.id, '@alerts', '`+nobody+`', 1, 1, 'healthy',
				'2026-11-16', '2026-11-16'
			FROM organizations o JOIN connections c ON c.org_id = o.id`)
		e.exec(t, `INSERT INTO team_destinations (org_id, team_id, destination_id, added_at)
			SELECT d.org_id, t.id, d.id, '2026-11-16' FROM destinations d JOIN teams t ON t.org_id = d.org_id`)
		e.exec(t, `CREATE TABLE delivery_events_p202611 PARTITION OF delivery_events
			FOR VALUES FROM ('2026-11-01 00:00:00+00') TO ('2026-12-01 00:00:00+00')`)
		event := func(publicID, mention string) error {
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO delivery_events (org_id, public_id, occurred_at,
				destination_id, storm_id, kind, loudness, mentions)
				SELECT id, $1, '2026-11-16 09:00:00+00', 1, 1, 'storm_summary', 'loud', ARRAY[$2]
				FROM organizations`, publicID, mention)
			return err
		}
		if err := event("DE0000000000A1", "new_alert_group"); err != nil {
			t.Fatal(err)
		}
		if err := event("DE0000000000A2", "storm_started"); err == nil {
			t.Error("storm_started was accepted before 0043")
		}
		const (
			v1 = "delivery_events.delivery_events_mentions_check:true " +
				"delivery_events_p202611.delivery_events_mentions_check:true"
			v2 = "delivery_events.delivery_events_mentions_v2_check:true " +
				"delivery_events_p202611.delivery_events_mentions_v2_check:true"
		)
		tables := []string{"delivery_events", "delivery_events_p202611"}
		entries := func(t *testing.T) string {
			t.Helper()
			rows, err := e.d.Pool.Query(t.Context(), `SELECT d.public_id, e.position, e.target_kind,
				coalesce(e.everyone, ''), coalesce(u.public_id, ''), coalesce(t.slug, ''), array_to_string(e.events, ',')
				FROM mention_entries e JOIN destinations d ON d.id = e.destination_id
				LEFT JOIN users u ON u.id = e.user_id LEFT JOIN teams t ON t.id = e.team_id
				ORDER BY d.public_id, e.position`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var out []string
			for rows.Next() {
				var dest, kind, word, user, team, events string
				var pos int
				if err := rows.Scan(&dest, &pos, &kind, &word, &user, &team, &events); err != nil {
					t.Fatal(err)
				}
				out = append(out, fmt.Sprintf("%s/%d %s%s%s%s %s", dest, pos, kind, ":"+word, user, team, events))
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			return strings.Join(out, "; ")
		}
		all := "new_alert_group,new_alerts,reopen,ack_timeout,snooze_ended,rise_to_urgent,storm_started"
		for round := range 2 {
			e.step(t, 1)
			if got := e.constraints(t, tables, "delivery_events_mentions"); got != v2 {
				t.Errorf("after up %d: %s", round, got)
			}
			want := "DS0000000000A5/0 everyone:channel new_alert_group,storm_started; " +
				"DS0000000000A5/1 user:SR0000000000AA ack_timeout; DS0000000000A5/2 team:payments " + all + "; " +
				"DS0000000000NB/0 team:payments " + all
			if got := entries(t); got != want {
				t.Errorf("after up %d:\n%s\nwant\n%s", round, got, want)
			}
			if n := e.count(t, `SELECT count(*) FROM destinations WHERE public_id = 'DS0000000000A5'
				AND mentions = '`+ac5+`'::jsonb`); n != 1 {
				t.Errorf("after up %d: the L1 column changed", round)
			}
			if err := event(fmt.Sprintf("DE0000000000B%d", round), "storm_started"); err != nil {
				t.Errorf("after up %d: %v", round, err)
			}
			for name, sql := range map[string]string{
				"a user with a word": `INSERT INTO mention_entries (org_id, destination_id, position, target_kind,
					everyone, user_id, events, created_at)
					SELECT org_id, id, 9, 'user', 'here', (SELECT id FROM users), '{reopen}', '2026-11-16'
					FROM destinations LIMIT 1`,
				"no events": `INSERT INTO mention_entries (org_id, destination_id, position, target_kind, events,
					created_at) SELECT org_id, id, 9, 'teams_from_label', '{}', '2026-11-16' FROM destinations LIMIT 1`,
				"an unknown event": `INSERT INTO mention_entries (org_id, destination_id, position, target_kind,
					events, created_at) SELECT org_id, id, 9, 'teams_from_label', '{reminder}', '2026-11-16'
					FROM destinations LIMIT 1`,
				"a position twice": `INSERT INTO mention_entries (org_id, destination_id, position, target_kind,
					events, created_at) SELECT org_id, id, 0, 'teams_from_label', '{reopen}', '2026-11-16'
					FROM destinations WHERE public_id = 'DS0000000000A5'`,
			} {
				if _, err := e.d.Pool.Exec(t.Context(), sql); err == nil {
					t.Errorf("after up %d: %s was accepted", round, name)
				}
			}
			if round == 1 {
				break
			}
			e.step(t, -1)
			if got := e.constraints(t, tables, "delivery_events_mentions"); got != v1 {
				t.Errorf("after down: %s", got)
			}
			if n := e.count(t, `SELECT count(*) FROM information_schema.tables
				WHERE table_name IN ('mention_entries', 'storm_alert_groups')`); n != 0 {
				t.Errorf("after down: %d of mention_entries and storm_alert_groups are left", n)
			}
			if n := e.count(t, `SELECT count(*) FROM delivery_events WHERE 'new_alert_group' = ANY(mentions)`); n != 2 {
				t.Errorf("after down: %d events with new_alert_group, want 2", n)
			}
		}
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 43 {
			t.Errorf("version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// TestIntegrationTelegramDiscussionMembers runs 0044 over a database at 43 with a Destination: up adds
// destinations.telegram_absent_user_ids and telegram_members_checked_at, null for the existing Destination, which take
// the Users a check saw outside the discussion group and its time. Down drops both; up again works.
func TestIntegrationTelegramDiscussionMembers(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 43)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
			signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
			limiter_per_seconds, health, created_at, updated_at)
			SELECT id, 'DS0000000000M1', 'webhook', 'hook', 'events', '{}', '\x00', 'k1', '2026-11-16', '{}', 1, 1,
				'healthy', '2026-11-16', '2026-11-16'
			FROM organizations`)
		columns := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM information_schema.columns
				WHERE table_schema = current_schema() AND table_name = 'destinations'
					AND column_name IN ('telegram_absent_user_ids', 'telegram_members_checked_at')`)
		}

		if err := e.mm.Migrate(44); err != nil {
			t.Fatalf("up to 44: %v", err)
		}
		if n := columns(t); n != 2 {
			t.Errorf("after up: %d of the two columns", n)
		}
		if n := e.count(t, `SELECT count(*) FROM destinations
			WHERE telegram_absent_user_ids IS NULL AND telegram_members_checked_at IS NULL`); n != 1 {
			t.Errorf("after up: %d Destinations without a check of the members, want 1", n)
		}
		e.exec(t, `UPDATE destinations SET telegram_absent_user_ids = '{3,5}', telegram_members_checked_at = '2026-11-16'`)
		if n := e.count(t, `SELECT count(*) FROM destinations WHERE telegram_absent_user_ids = '{3,5}'::bigint[]`); n != 1 {
			t.Errorf("after up: %d Destinations with the absent Users", n)
		}

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 43 {
			t.Errorf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if n := columns(t); n != 0 {
			t.Errorf("after down: %d of the two columns", n)
		}

		if err := e.mm.Migrate(44); err != nil {
			t.Fatalf("up again: %v", err)
		}
		if n := columns(t); n != 2 {
			t.Errorf("up again: %d of the two columns", n)
		}
	})
}

// TestIntegrationFirstAcknowledgedBy runs 0045 over a database at 44 with two Organizations, whose Timeline has a
// kept month, October, and a month already dropped, July: up adds alert_groups.first_acknowledged_by_user_id with its
// foreign key and alert_groups_first_acknowledged_by_check, both validated, and fills it from the earliest
// acknowledged entry by (at, id) of each Alert Group with first_acknowledged_at whose Timeline is whole, with its
// created entry, within its Organization (C-09.FR-27, C-09.AC-30):
//   - F001, which Alice acknowledged and Bob took over, gets Alice;
//   - F002, whose Timeline partition was dropped, gets nobody;
//   - F003, which Alice acknowledged in the dropped month and Carol again, after an Unacknowledge, in the kept month,
//     gets nobody, not Carol;
//   - F004, never acknowledged, stays empty;
//   - F005, which Alice acknowledged, unacknowledged and Carol acknowledged in the kept month, gets Alice;
//   - F006, with two acknowledged entries at the same time, gets Bob, of the lower id;
//   - F007 of the other Organization gets its own Dave, while F008, whose only acknowledged entry is one of the other
//     Organization with its id, gets nobody, and so does F009, acknowledged by Alice, whose only created entry is one
//     of the other Organization with its id.
//
// The CHECK refuses the User of a first acknowledgement without its time, the foreign key an unknown User; the fill run
// again keeps a value already set. Down drops the column and the CHECK; up again fills it again.
func TestIntegrationFirstAcknowledgedBy(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 44)
		e.exec(t, `INSERT INTO organizations (public_id, name, time_zone, severity_label, severity_mapping,
			severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days,
			retention_alert_details_days, retention_alert_group_summaries_days, retention_audit_log_days, totp_required,
			oidc_token_grace_seconds, created_at, updated_at)
			VALUES ('RG0000000000BB', 'Other', 'UTC', 'severity', '[]', '[]', true, '{}', 14, 90, 730, 365, 'nobody',
			604800, '2026-07-01', '2026-07-01')`)
		for _, m := range []struct{ name, from, to string }{{"p202607", "2026-07-01", "2026-08-01"},
			{"p202610", "2026-10-01", "2026-11-01"}} {
			e.exec(t, `CREATE TABLE timeline_entries_`+m.name+` PARTITION OF timeline_entries
				FOR VALUES FROM ('`+m.from+` 00:00:00+00') TO ('`+m.to+` 00:00:00+00')`)
		}
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT o.id, u.public_id, u.login, u.login, 'responder', 'local', 'active', '2026-07-01', '2026-07-01'
			FROM organizations o JOIN (VALUES ('RG0000000000AA', 'SR0000000000A1', 'alice'),
				('RG0000000000AA', 'SR0000000000B1', 'bob'), ('RG0000000000AA', 'SR0000000000C1', 'carol'),
				('RG0000000000BB', 'SR0000000000D1', 'dave')) AS u (org, public_id, login) ON u.org = o.public_id`)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000F' || right(public_id, 1), 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10,
				'en', false, 60, false, 60, 60, false, '2026-07-01', '2026-07-01'
			FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			first_acknowledged_at, created_at, last_changed_at)
			SELECT r.org_id, g.public_id, g.number, r.id, '{alertname}', '{}', sha256(g.public_id::bytea), 't', '{}',
				'{}', '{}', 'firing', 'warning', false, g.first_ack, g.created, g.created
			FROM routes r JOIN (VALUES
				('RT0000000000FA', 'AG00000000F001', 1, timestamptz '2026-10-02 10:05:00+00', timestamptz '2026-10-02 10:00:00+00'),
				('RT0000000000FA', 'AG00000000F002', 2, timestamptz '2026-07-02 10:05:00+00', timestamptz '2026-07-02 10:00:00+00'),
				('RT0000000000FA', 'AG00000000F003', 3, timestamptz '2026-07-03 10:05:00+00', timestamptz '2026-07-03 10:00:00+00'),
				('RT0000000000FA', 'AG00000000F004', 4, NULL, timestamptz '2026-10-04 10:00:00+00'),
				('RT0000000000FA', 'AG00000000F005', 5, timestamptz '2026-10-05 10:05:00+00', timestamptz '2026-10-05 10:00:00+00'),
				('RT0000000000FA', 'AG00000000F006', 6, timestamptz '2026-10-06 10:05:00+00', timestamptz '2026-10-06 10:00:00+00'),
				('RT0000000000FB', 'AG00000000F007', 1, timestamptz '2026-10-07 10:05:00+00', timestamptz '2026-10-07 10:00:00+00'),
				('RT0000000000FA', 'AG00000000F008', 7, timestamptz '2026-10-08 10:05:00+00', timestamptz '2026-10-08 10:00:00+00'),
				('RT0000000000FA', 'AG00000000F009', 8, timestamptz '2026-10-09 10:05:00+00', timestamptz '2026-10-09 10:00:00+00'))
				AS g (route, public_id, number, first_ack, created) ON g.route = r.public_id`)
		n := 0
		// entry records a status entry of the Alert Group, in the Organization of org when it is given, by the User of
		// the login or by the system.
		entry := func(group, event, actor, at string, org ...string) {
			t.Helper()
			n++
			kind, user, transport := "user", any(nil), "ui"
			if actor == "" {
				kind, transport = "system", "system"
			} else {
				user = actor
			}
			if _, err := e.d.Pool.Exec(t.Context(), `INSERT INTO timeline_entries (org_id, public_id, alert_group_id,
				at, kind, event, event_seq, loudness, actor_kind, actor_user_id, transport)
				SELECT coalesce((SELECT id FROM organizations WHERE public_id = $9), g.org_id), $1, g.id, $2, 'status',
					$3, $4, 'quiet', $5, (SELECT id FROM users WHERE login = $6), $8
				FROM alert_groups g WHERE g.public_id = $7`, fmt.Sprintf("TE00000000F%03d", n), at, event, n, kind,
				user, group, transport, append(org, "")[0]); err != nil {
				t.Fatalf("%s %s: %v", group, event, err)
			}
		}
		entry("AG00000000F001", "created", "", "2026-10-02 10:00:00+00")
		entry("AG00000000F001", "acknowledged", "alice", "2026-10-02 10:05:00.000001+00")
		entry("AG00000000F001", "takeover", "bob", "2026-10-02 10:06:00+00")
		entry("AG00000000F002", "created", "", "2026-07-02 10:00:00+00")
		entry("AG00000000F002", "acknowledged", "bob", "2026-07-02 10:05:00+00")
		entry("AG00000000F003", "created", "", "2026-07-03 10:00:00+00")
		entry("AG00000000F003", "acknowledged", "alice", "2026-07-03 10:05:00+00")
		entry("AG00000000F003", "unacknowledged", "alice", "2026-07-03 10:06:00+00")
		entry("AG00000000F003", "acknowledged", "carol", "2026-10-01 09:00:00+00")
		entry("AG00000000F004", "created", "", "2026-10-04 10:00:00+00")
		entry("AG00000000F005", "created", "", "2026-10-05 10:00:00+00")
		entry("AG00000000F005", "acknowledged", "alice", "2026-10-05 10:05:00+00")
		entry("AG00000000F005", "unacknowledged", "bob", "2026-10-05 10:06:00+00")
		entry("AG00000000F005", "acknowledged", "carol", "2026-10-05 10:07:00+00")
		entry("AG00000000F006", "created", "", "2026-10-06 10:00:00+00")
		entry("AG00000000F006", "acknowledged", "bob", "2026-10-06 10:05:00+00")
		entry("AG00000000F006", "acknowledged", "carol", "2026-10-06 10:05:00+00")
		entry("AG00000000F007", "created", "", "2026-10-07 10:00:00+00")
		entry("AG00000000F007", "acknowledged", "dave", "2026-10-07 10:05:00+00")
		entry("AG00000000F008", "created", "", "2026-10-08 10:00:00+00")
		entry("AG00000000F008", "acknowledged", "dave", "2026-10-08 10:04:00+00", "RG0000000000BB")
		entry("AG00000000F009", "created", "", "2026-10-09 10:00:00+00", "RG0000000000BB")
		entry("AG00000000F009", "acknowledged", "alice", "2026-10-09 10:05:00+00")
		// Retention dropped July.
		e.exec(t, `DROP TABLE timeline_entries_p202607`)
		firsts := func(t *testing.T) string {
			t.Helper()
			rows, err := e.d.Pool.Query(t.Context(), `SELECT g.public_id || '=' || coalesce(u.login, '-')
				FROM alert_groups g LEFT JOIN users u ON u.id = g.first_acknowledged_by_user_id ORDER BY g.public_id`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var out []string
			for rows.Next() {
				var s string
				if err := rows.Scan(&s); err != nil {
					t.Fatal(err)
				}
				out = append(out, s)
			}
			return strings.Join(out, " ")
		}
		columns := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM information_schema.columns
				WHERE table_schema = current_schema() AND table_name = 'alert_groups'
					AND column_name = 'first_acknowledged_by_user_id'`)
		}
		want := "AG00000000F001=alice AG00000000F002=- AG00000000F003=- AG00000000F004=- AG00000000F005=alice " +
			"AG00000000F006=bob AG00000000F007=dave AG00000000F008=- AG00000000F009=-"

		if err := e.mm.Migrate(45); err != nil {
			t.Fatalf("up to 45: %v", err)
		}
		if got := firsts(t); got != want {
			t.Errorf("after up:\n%s\nwant\n%s", got, want)
		}
		if got := e.constraints(t, []string{"alert_groups"}, "alert_groups_first_acknowledged_by"); got !=
			"alert_groups.alert_groups_first_acknowledged_by_check:true "+
				"alert_groups.alert_groups_first_acknowledged_by_user_id_fkey:true" {
			t.Errorf("after up: constraints %s", got)
		}
		_, err := e.d.Pool.Exec(t.Context(), `UPDATE alert_groups SET first_acknowledged_by_user_id = (SELECT id FROM
			users WHERE login = 'bob') WHERE public_id = 'AG00000000F004'`)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" ||
			pe.ConstraintName != "alert_groups_first_acknowledged_by_check" {
			t.Errorf("a first acknowledgement by a User without its time: %v", err)
		}
		_, err = e.d.Pool.Exec(t.Context(), `UPDATE alert_groups SET first_acknowledged_by_user_id = 999999
			WHERE public_id = 'AG00000000F002'`)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23503" {
			t.Errorf("an unknown user: %v", err)
		}
		// The fill of the third transaction, run again over a value already set, keeps it.
		up, err := fs.ReadFile(migrationFiles, migrationsDir+"/0045_first_acknowledged_by.up.sql")
		if err != nil {
			t.Fatal(err)
		}
		fill := string(up[strings.Index(string(up), "UPDATE alert_groups g"):])
		fill = fill[:strings.Index(fill, ";")+1]
		e.exec(t, `UPDATE alert_groups SET first_acknowledged_by_user_id = (SELECT id FROM users WHERE login = 'carol')
			WHERE public_id = 'AG00000000F001'`)
		e.exec(t, fill)
		if got, want := firsts(t), strings.Replace(want, "F001=alice", "F001=carol", 1); got != want {
			t.Errorf("the fill again:\n%s\nwant\n%s", got, want)
		}

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 44 {
			t.Errorf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if n := columns(t); n != 0 {
			t.Errorf("after down: %d columns", n)
		}
		if got := e.constraints(t, []string{"alert_groups"}, "alert_groups_first_acknowledged_by"); got != "" {
			t.Errorf("after down: constraints %s", got)
		}

		if err := e.mm.Migrate(45); err != nil {
			t.Fatalf("up again: %v", err)
		}
		if got := firsts(t); got != want {
			t.Errorf("up again:\n%s\nwant\n%s", got, want)
		}
	})
}

// TestIntegrationEscalationChains runs 0046 over a database at 45 with a Team and a Schedule: up adds the chains, their
// steps and the chains of Routes and Teams; the CHECKs refuse a step with a field of another kind, a wait outside
// escalation.limits, a repeat that does not go back and a name taken ignoring case; deleting a chain takes its steps
// and their people; the Permissions are seeded; down drops it all and the Permissions, with the grants of a token,
// which keeps its other grants; up again works.
func TestIntegrationEscalationChains(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 45)
		e.exec(t, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
			SELECT id, 'TM0000000000PA', 'Payments', 'payments', '2026-11-16', '2026-11-16' FROM organizations`)
		e.exec(t, `INSERT INTO schedules (org_id, public_id, team_id, name, time_zone, main, created_at, updated_at)
			SELECT org_id, 'SC0000000000MA', id, 'Main', 'UTC', true, '2026-11-16', '2026-11-16' FROM teams`)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000PE', 'petr', 'Petr', 'responder', 'local', 'active', '2026-11-16', '2026-11-16'
			FROM organizations`)
		if err := e.mm.Migrate(46); err != nil {
			t.Fatalf("up to 46: %v", err)
		}
		e.exec(t, `INSERT INTO escalation_chains (org_id, public_id, name, owning_team_id, created_at, updated_at)
			SELECT org_id, 'EC0000000000PA', 'payments', id, '2026-11-16', '2026-11-16' FROM teams`)
		const chain = `(SELECT id FROM escalation_chains)`
		refusedBy := func(t *testing.T, sql, constraint string) {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), sql)
			var pe *pgconn.PgError
			if !errors.As(err, &pe) || pe.ConstraintName != constraint {
				t.Errorf("%s: refused by %v, want %s", sql, err, constraint)
			}
		}
		step := func(position int, kind, fields, values string) string {
			return `INSERT INTO escalation_steps (org_id, chain_id, position, kind` + fields + `)
				SELECT org_id, id, ` + strconv.Itoa(position) + `, '` + kind + `'` + values + ` FROM escalation_chains`
		}
		e.exec(t, step(1, "page_on_call", ", importance, schedule_id", ", 'normal', (SELECT id FROM schedules)"))
		e.exec(t, step(2, "wait", ", wait_seconds", ", 600"))
		e.exec(t, step(3, "page_people", ", importance, severity_condition", ", 'important', 'critical'"))
		e.exec(t, `INSERT INTO escalation_step_users (org_id, step_id, position, user_id)
			SELECT s.org_id, s.id, 1, u.id FROM escalation_steps s, users u WHERE s.position = 3`)
		refusedBy(t, `INSERT INTO escalation_step_users (org_id, step_id, position, user_id)
			SELECT s.org_id, s.id, 2, u.id FROM escalation_steps s, users u WHERE s.position = 3`,
			"escalation_step_users_user_key")
		e.exec(t, step(4, "page_team", ", working_hours_only", ", true"))
		e.exec(t, step(5, "repeat", ", repeat_from, repeat_times", ", 3, 2"))
		refusedBy(t, step(6, "wait", ", wait_seconds, importance", ", 60, 'normal'"), "escalation_steps_fields_check")
		refusedBy(t, step(6, "wait", ", wait_seconds, working_hours_only", ", 60, true"), "escalation_steps_fields_check")
		refusedBy(t, step(6, "page_team", ", everyone, team_id", ", 'here', (SELECT id FROM teams)"),
			"escalation_steps_fields_check")
		refusedBy(t, step(6, "call", ", call_target", ", 'people'"), "escalation_steps_fields_check")
		refusedBy(t, step(6, "wait", ", wait_seconds", ", 90"), "escalation_steps_wait_seconds_check")
		refusedBy(t, step(6, "wait", ", wait_seconds", ", 86460"), "escalation_steps_wait_seconds_check")
		refusedBy(t, step(6, "repeat", ", repeat_from, repeat_times", ", 6, 1"), "escalation_steps_repeat_from_check")
		refusedBy(t, step(6, "repeat", ", repeat_from, repeat_times", ", 1, 11"), "escalation_steps_repeat_times_check")
		refusedBy(t, step(21, "wait", ", wait_seconds", ", 60"), "escalation_steps_position_check")
		refusedBy(t, step(2, "wait", ", wait_seconds", ", 60"), "escalation_steps_position_key")
		refusedBy(t, `INSERT INTO escalation_chains (org_id, public_id, name, created_at, updated_at)
			SELECT id, 'EC0000000000PB', 'PAYMENTS', '2026-11-16', '2026-11-16' FROM organizations`,
			"escalation_chains_name_key")
		refusedBy(t, `INSERT INTO escalation_chains (org_id, public_id, name, created_at, updated_at)
			SELECT id, 'XX0000000000PB', 'other', '2026-11-16', '2026-11-16' FROM organizations`,
			"escalation_chains_public_id_check")
		e.exec(t, `INSERT INTO team_escalation_chains (org_id, team_id, chain_id, severity_condition, added_at)
			SELECT org_id, id, `+chain+`, 'critical', '2026-11-16' FROM teams`)
		refusedBy(t, `UPDATE team_escalation_chains SET severity_condition = 'warning'`,
			"team_escalation_chains_severity_condition_check")
		if got := e.count(t, `SELECT count(*) FROM role_permissions WHERE permission LIKE 'escalation-chains:%'`); got != 4 {
			t.Errorf("%d allocations of the chains' Permissions", got)
		}
		e.exec(t, `DELETE FROM team_escalation_chains`)
		e.exec(t, `DELETE FROM escalation_chains`)
		if got := e.count(t, `SELECT count(*) FROM escalation_steps`) +
			e.count(t, `SELECT count(*) FROM escalation_step_users`); got != 0 {
			t.Errorf("after the chain's deletion: %d rows left", got)
		}
		e.exec(t, `INSERT INTO escalation_chains (org_id, public_id, name, created_at, updated_at)
			SELECT id, 'EC0000000000PA', 'payments', '2026-11-16', '2026-11-16' FROM organizations`)
		e.exec(t, `INSERT INTO api_tokens (org_id, public_id, kind, user_id, name, token_hash, created_at)
			SELECT o.id, 'PT0000000000EC', 'personal', u.id, 't', sha256('t'), '2026-11-16' FROM organizations o, users u`)
		e.exec(t, `INSERT INTO api_token_permissions (api_token_id, org_id, permission)
			SELECT id, org_id, p FROM api_tokens, unnest(ARRAY['escalation-chains:read', 'escalation-chains:write',
				'schedules:read']) AS p`)
		e.step(t, -1)
		if got := e.count(t, `SELECT count(*) FROM api_token_permissions WHERE permission LIKE 'escalation-chains:%'`); got != 0 {
			t.Errorf("after down: a token keeps %d grants of the chains' Permissions", got)
		}
		if got := e.count(t, `SELECT count(*) FROM api_token_permissions WHERE permission = 'schedules:read'`); got != 1 {
			t.Errorf("after down: the token lost its other grants: %d", got)
		}
		if got := e.count(t, `SELECT count(*) FROM information_schema.tables WHERE table_name IN ('escalation_chains',
			'escalation_steps', 'escalation_step_users', 'route_escalation_chains', 'team_escalation_chains')`) +
			e.count(t, `SELECT count(*) FROM permissions WHERE name LIKE 'escalation-chains:%'`); got != 0 {
			t.Errorf("after down: %d tables and Permissions left", got)
		}
		if err := e.mm.Migrate(46); err != nil {
			t.Errorf("up again: %v", err)
		}
	})
}

// TestIntegrationEscalationRuns runs 0047 over a database at 46 with a chain, a Route and an Alert Group with an ack
// timeout timer: up adds the runs and their steps, the timer kind escalation_step whose subject is the run, one timer
// per run beside the Alert Group's timers, the columns of the escalation entries and alert_groups.chain_generation;
// the CHECKs refuse a timer of a run that names an Alert Group, a run in an unknown state, a stopped run without its
// Command and a second run of one chain in one start; deleting the Alert Group deletes its runs, their steps and their
// timers; down drops it all, deleting the timers of runs, with the CHECKs of 0001 back; up again works.
func TestIntegrationEscalationRuns(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 46)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000ER', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true, 900,
				false, 60, 60, false, '2026-11-17', '2026-11-17'
			FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000ER', 1, id, '{alertname}', '{}', sha256('g'), 't', '{}', '{}', '{}', 'firing',
				'warning', false, '2026-11-17', '2026-11-17'
			FROM routes`)
		e.exec(t, `INSERT INTO escalation_chains (org_id, public_id, name, created_at, updated_at)
			SELECT id, 'EC0000000000ER', 'devops', '2026-11-17', '2026-11-17' FROM organizations`)
		e.exec(t, `INSERT INTO timers (org_id, alert_group_id, kind, deadline, notice_number, created_at, updated_at)
			SELECT org_id, id, 'ack_timeout', '2026-11-17 00:15', 1, '2026-11-17', '2026-11-17' FROM alert_groups`)
		if err := e.mm.Migrate(47); err != nil {
			t.Fatalf("up to 47: %v", err)
		}
		if got := e.count(t, `SELECT count(*) FROM alert_groups WHERE chain_generation = 0`); got != 1 {
			t.Errorf("chain_generation of the alert group: %d at 0", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname IN ('escalation_runs_group_idx',
			'escalation_runs_chain_idx', 'timers_escalation_run_key', 'escalation_run_steps_at_idx')
			AND (indexdef LIKE '%(alert_group_id, generation)' OR indexdef LIKE '%(chain_id, started_at DESC, id DESC)'
			OR indexdef LIKE '%(escalation_run_id) WHERE (escalation_run_id IS NOT NULL)'
			OR indexdef LIKE '%(org_id, at)')`); got != 4 {
			t.Errorf("%d indexes of the cascades", got)
		}
		run := func(publicID, state, extra, values string) string {
			return `INSERT INTO escalation_runs (org_id, public_id, alert_group_id, chain_id, chain_name, sources, steps,
				state, generation, started_at` + extra + `)
				SELECT g.org_id, '` + publicID + `', g.id, c.id, 'devops', '[{"kind":"route"}]', '[]', '` + state +
				`', 1, '2026-11-17'` + values + ` FROM alert_groups g, escalation_chains c`
		}
		e.exec(t, run("ER0000000000R1", "running", "", ""))
		refusedBy := func(t *testing.T, sql, constraint string) {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), sql)
			var pe *pgconn.PgError
			if !errors.As(err, &pe) || pe.ConstraintName != constraint {
				t.Errorf("%s: refused by %v, want %s", sql, err, constraint)
			}
		}
		refusedBy(t, run("ER0000000000R2", "running", "", ""), "escalation_runs_chain_key")
		refusedBy(t, run("ER0000000000R3", "paused", ", ended_at", ", '2026-11-17'"), "escalation_runs_state_check")
		refusedBy(t, run("ER0000000000R4", "stopped", ", ended_at", ", '2026-11-17'"), "escalation_runs_stop_check")
		refusedBy(t, run("ER0000000000R5", "ran_out", "", ""), "escalation_runs_ended_check")
		refusedBy(t, run("XX0000000000R6", "running", "", ""), "escalation_runs_public_id_check")
		e.exec(t, `INSERT INTO timers (org_id, escalation_run_id, kind, deadline, created_at, updated_at)
			SELECT org_id, id, 'escalation_step', '2026-11-17', '2026-11-17', '2026-11-17' FROM escalation_runs`)
		refusedBy(t, `INSERT INTO timers (org_id, escalation_run_id, kind, deadline, created_at, updated_at)
			SELECT org_id, id, 'escalation_step', '2026-11-18', '2026-11-17', '2026-11-17' FROM escalation_runs`,
			"timers_escalation_run_key")
		refusedBy(t, `INSERT INTO timers (org_id, alert_group_id, escalation_run_id, kind, deadline, created_at,
			updated_at)
			SELECT r.org_id, r.alert_group_id, r.id, 'escalation_step', '2026-11-17', '2026-11-17', '2026-11-17'
			FROM escalation_runs r`, "timers_subject_v2_check")
		refusedBy(t, `INSERT INTO timers (org_id, alert_group_id, escalation_run_id, kind, deadline, created_at,
			updated_at)
			SELECT r.org_id, r.alert_group_id, r.id, 'reminder', '2026-11-17', '2026-11-17', '2026-11-17'
			FROM escalation_runs r`, "timers_subject_v2_check")
		refusedBy(t, `INSERT INTO timers (org_id, alert_group_id, kind, deadline, created_at, updated_at)
			SELECT org_id, id, 'paging', '2026-11-17', '2026-11-17', '2026-11-17' FROM alert_groups`,
			"timers_kind_v2_check")
		if got := e.count(t, `SELECT count(*) FROM pg_constraint WHERE conname IN ('timers_kind_check',
			'timers_subject_check')`); got != 0 {
			t.Errorf("%d CHECKs of 0001 left", got)
		}
		e.exec(t, `INSERT INTO escalation_run_steps (org_id, run_id, seq, number, kind, at, outcome, reason)
			SELECT org_id, id, 1, 3, 'page_people', '2026-11-17', 'skipped', 'severity' FROM escalation_runs`)
		refusedBy(t, `INSERT INTO escalation_run_steps (org_id, run_id, seq, number, kind, at, outcome)
			SELECT org_id, id, 2, 3, 'page_people', '2026-11-17', 'skipped' FROM escalation_runs`,
			"escalation_run_steps_reason_check")
		if got := e.count(t, `SELECT count(*) FROM timers`); got != 2 {
			t.Errorf("%d timers, want the ack timeout and the run's", got)
		}
		// A deleted chain leaves its runs with their names.
		e.exec(t, `UPDATE escalation_runs SET state = 'stopped', ended_at = '2026-11-17', stop_command = 'resolve'`)
		e.exec(t, `DELETE FROM escalation_chains`)
		if got := e.count(t, `SELECT count(*) FROM escalation_runs WHERE chain_id IS NULL AND chain_name = 'devops'`); got != 1 {
			t.Errorf("after the chain's deletion: %d runs keep their name", got)
		}
		e.exec(t, `DELETE FROM alert_groups`)
		if got := e.count(t, `SELECT count(*) FROM escalation_runs`) +
			e.count(t, `SELECT count(*) FROM escalation_run_steps`) + e.count(t, `SELECT count(*) FROM timers`); got != 0 {
			t.Errorf("after the alert group's deletion: %d rows left", got)
		}
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000E2', 2, id, '{alertname}', '{}', sha256('h'), 't', '{}', '{}', '{}', 'firing',
				'warning', false, '2026-11-17', '2026-11-17'
			FROM routes`)
		e.exec(t, `INSERT INTO escalation_runs (org_id, public_id, alert_group_id, chain_name, sources, steps, state,
			generation, started_at)
			SELECT org_id, 'ER0000000000R7', id, 'gone', '[]', '[]', 'running', 1, '2026-11-17' FROM alert_groups`)
		e.exec(t, `INSERT INTO timers (org_id, escalation_run_id, kind, deadline, created_at, updated_at)
			SELECT org_id, id, 'escalation_step', '2026-11-17', '2026-11-17', '2026-11-17' FROM escalation_runs`)
		e.step(t, -1)
		if got := e.count(t, `SELECT count(*) FROM timers`) + e.count(t, `SELECT count(*) FROM information_schema.tables
			WHERE table_name IN ('escalation_runs', 'escalation_run_steps')`) + e.count(t, `SELECT count(*)
			FROM information_schema.columns WHERE column_name IN ('chain_generation', 'escalation_run_id',
			'escalation_chain_id', 'step_number', 'published_by_configuration')`); got != 0 {
			t.Errorf("after down: %d rows, tables and columns left", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_constraint WHERE conname IN ('timers_kind_check',
			'timers_subject_check')`); got != 2 {
			t.Errorf("after down: %d CHECKs of 0001", got)
		}
		if err := e.mm.Migrate(47); err != nil {
			t.Errorf("up again: %v", err)
		}
	})
}

// TestIntegrationMentionDeliveryEvents runs 0048 over a database at 47 whose partitioned delivery_events has two
// partitions with a publication: up swaps the kind CHECK, validated on the parent and the partitions, so that
// mention_not_delivered and mention_delivered are accepted beside every kind of 0010, and builds the partial index on
// each partition, attached to the parent's, which is valid, and given to a partition created afterwards; down deletes
// the rows of the new kinds, drops the index and restores the old CHECK; up again works.
func TestIntegrationMentionDeliveryEvents(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 47)
		e.exec(t, `CREATE TABLE delivery_events_p202610 PARTITION OF delivery_events
			FOR VALUES FROM ('2026-10-01 00:00:00+00') TO ('2026-11-01 00:00:00+00')`)
		e.exec(t, `CREATE TABLE delivery_events_p202611 PARTITION OF delivery_events
			FOR VALUES FROM ('2026-11-01 00:00:00+00') TO ('2026-12-01 00:00:00+00')`)
		event := func(publicID, at, kind string) error {
			_, err := e.d.Pool.Exec(t.Context(), `INSERT INTO delivery_events (org_id, public_id, occurred_at,
				destination_id, alert_group_id, kind, loudness, detail)
				SELECT id, $1, $2::timestamptz, 1, 1, $3, 'quiet', '{"user_id":1}' FROM organizations`,
				publicID, at, kind)
			return err
		}
		if err := event("DE0000000000P1", "2026-11-16 09:00:00+00", "publication"); err != nil {
			t.Fatal(err)
		}
		if err := event("DE0000000000N0", "2026-11-16 09:00:00+00", "mention_not_delivered"); err == nil {
			t.Error("mention_not_delivered was accepted before 0048")
		}
		const (
			v2 = "delivery_events.delivery_events_kind_v2_check:true " +
				"delivery_events_p202610.delivery_events_kind_v2_check:true " +
				"delivery_events_p202611.delivery_events_kind_v2_check:true"
			v3 = "delivery_events.delivery_events_kind_v3_check:true " +
				"delivery_events_p202610.delivery_events_kind_v3_check:true " +
				"delivery_events_p202611.delivery_events_kind_v3_check:true"
		)
		tables := []string{"delivery_events", "delivery_events_p202610", "delivery_events_p202611"}
		indexes := `SELECT count(*) FROM pg_inherits i JOIN pg_index x ON x.indexrelid = i.inhrelid
			WHERE i.inhparent = 'delivery_events_mentions_idx'::regclass AND x.indisvalid
			  AND pg_get_indexdef(x.indexrelid) LIKE
			      '%(org_id, destination_id, kind, occurred_at DESC) WHERE (kind = ANY (ARRAY[''mention_not_delivered''::text, ''mention_delivered''::text]))'`
		for round := range 2 {
			e.step(t, 1)
			if got := e.constraints(t, tables, "delivery_events_kind"); got != v3 {
				t.Errorf("after up %d: %s", round, got)
			}
			if n := e.count(t, `SELECT count(*) FROM pg_index
				WHERE indexrelid = 'delivery_events_mentions_idx'::regclass AND indisvalid`); n != 1 {
				t.Errorf("after up %d: the index of the parent is not valid", round)
			}
			if n := e.count(t, indexes); n != 2 {
				t.Errorf("after up %d: %d partitions have the index, want 2", round, n)
			}
			for i, kind := range []string{"mention_not_delivered", "mention_delivered", "republished_past_edit_window",
				"publication"} {
				if err := event(fmt.Sprintf("DE00000000%02d%02d", round, i), "2026-10-20 09:00:00+00", kind); err != nil {
					t.Errorf("after up %d: %s: %v", round, kind, err)
				}
			}
			if err := event(fmt.Sprintf("DE000000000X%02d", round), "2026-11-20 09:00:00+00", "mention_lost"); err == nil {
				t.Errorf("after up %d: an unknown kind was accepted", round)
			}
			if round == 1 {
				break
			}
			e.exec(t, `CREATE TABLE delivery_events_p202612 PARTITION OF delivery_events
				FOR VALUES FROM ('2026-12-01 00:00:00+00') TO ('2027-01-01 00:00:00+00')`)
			if n := e.count(t, indexes); n != 3 {
				t.Errorf("after a new partition: %d partitions have the index, want 3", n)
			}
			e.step(t, -1)
			if got := e.constraints(t, append(tables, "delivery_events_p202612"), "delivery_events_kind"); got !=
				v2+" delivery_events_p202612.delivery_events_kind_v2_check:true" {
				t.Errorf("after down: %s", got)
			}
			if n := e.count(t, `SELECT count(*) FROM pg_class WHERE relname LIKE 'delivery_events%mentions_idx'`); n != 0 {
				t.Errorf("after down: %d indexes are left", n)
			}
			if n := e.count(t, `SELECT count(*) FROM delivery_events WHERE kind LIKE 'mention%'`); n != 0 {
				t.Errorf("after down: %d mention events are left", n)
			}
			if n := e.count(t, `SELECT count(*) FROM delivery_events`); n != 3 {
				t.Errorf("after down: %d events, want the 3 of the other kinds", n)
			}
			e.exec(t, `DROP TABLE delivery_events_p202612`)
		}
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 48 {
			t.Errorf("version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// TestIntegrationMentionIndexRace is the fourth transaction of 0048 when a partition is created between the first and
// the fourth, as partition maintenance on the Leader may do, which never takes the migration lock: the transactions of
// the file, run one by one by hand, give the new partition the parent's index at its creation, and the fourth skips it
// and builds and attaches the others, so that every partition has exactly one attached index and the parent's is
// valid; down then drops them all.
func TestIntegrationMentionIndexRace(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 47)
		e.exec(t, `CREATE TABLE delivery_events_p202610 PARTITION OF delivery_events
			FOR VALUES FROM ('2026-10-01 00:00:00+00') TO ('2026-11-01 00:00:00+00')`)
		e.exec(t, `CREATE TABLE delivery_events_p202611 PARTITION OF delivery_events
			FOR VALUES FROM ('2026-11-01 00:00:00+00') TO ('2026-12-01 00:00:00+00')`)
		up, err := fs.ReadFile(migrationFiles, migrationsDir+"/0048_mention_delivery_events.up.sql")
		if err != nil {
			t.Fatal(err)
		}
		txs := strings.Split(string(up), "COMMIT;")
		if len(txs) != 5 || strings.TrimSpace(txs[4]) != "" {
			t.Fatalf("0048 has %d transactions, want 4", len(txs)-1)
		}
		for _, tx := range txs[:3] {
			e.exec(t, tx+"COMMIT;")
		}
		e.exec(t, `CREATE TABLE delivery_events_p202612 PARTITION OF delivery_events
			FOR VALUES FROM ('2026-12-01 00:00:00+00') TO ('2027-01-01 00:00:00+00')`)
		attached := `SELECT count(*) FROM pg_inherits i JOIN pg_index x ON x.indexrelid = i.inhrelid
			WHERE i.inhparent = 'delivery_events_mentions_idx'::regclass`
		if n := e.count(t, attached); n != 1 {
			t.Fatalf("before the fourth transaction %d partitions have the index, want the new one", n)
		}
		e.exec(t, txs[3]+"COMMIT;")
		if n := e.count(t, attached); n != 3 {
			t.Errorf("%d partitions have the index, want 3", n)
		}
		// The new partition's copy has a name PostgreSQL chose; the definition says which index it is.
		if n := e.count(t, `SELECT count(*) FROM pg_index x JOIN pg_class c ON c.oid = x.indrelid
			WHERE c.relname LIKE 'delivery_events_p%'
			  AND pg_get_indexdef(x.indexrelid) LIKE '%(org_id, destination_id, kind, occurred_at DESC)%'`); n != 3 {
			t.Errorf("%d indexes on the partitions, want one each", n)
		}
		if n := e.count(t, `SELECT count(*) FROM pg_index
			WHERE indexrelid = 'delivery_events_mentions_idx'::regclass AND indisvalid`); n != 1 {
			t.Error("the index of the parent is not valid")
		}
		if got := e.constraints(t, []string{"delivery_events", "delivery_events_p202612"}, "delivery_events_kind"); got !=
			"delivery_events.delivery_events_kind_v3_check:true delivery_events_p202612.delivery_events_kind_v3_check:true" {
			t.Errorf("checks %s", got)
		}
		if err := e.mm.Force(48); err != nil {
			t.Fatal(err)
		}
		e.step(t, -1)
		if n := e.count(t, `SELECT count(*) FROM pg_class WHERE relname LIKE 'delivery_events%mentions_idx'`); n != 0 {
			t.Errorf("after down: %d indexes are left", n)
		}
	})
}

// TestIntegrationMentionIndexDetachPending runs 0048 over a database at 47 whose oldest delivery_events partition
// retention left detached concurrently but not finalized (DETACH … CONCURRENTLY cancelled after its first phase, as a
// Leader of an earlier version may leave it during a rolling update): up skips that partition, builds and attaches
// the index on the others, and the parent's index is valid; once the detach is finalized it stays valid.
func TestIntegrationMentionIndexDetachPending(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 47)
		ctx := t.Context()
		e.exec(t, `CREATE TABLE delivery_events_p202610 PARTITION OF delivery_events
			FOR VALUES FROM ('2026-10-01 00:00:00+00') TO ('2026-11-01 00:00:00+00')`)
		e.exec(t, `CREATE TABLE delivery_events_p202611 PARTITION OF delivery_events
			FOR VALUES FROM ('2026-11-01 00:00:00+00') TO ('2026-12-01 00:00:00+00')`)
		// A snapshot that reads the parent holds the detach in its second phase, which the statement timeout ends.
		reader, err := e.d.Pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Release()
		if _, err := reader.Exec(ctx, `BEGIN ISOLATION LEVEL REPEATABLE READ`); err != nil {
			t.Fatal(err)
		}
		if _, err := reader.Exec(ctx, `SELECT count(*) FROM delivery_events`); err != nil {
			t.Fatal(err)
		}
		detacher, err := e.d.Pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer detacher.Release()
		if _, err := detacher.Exec(ctx, `SET statement_timeout = '2s'`); err != nil {
			t.Fatal(err)
		}
		_, err = detacher.Exec(ctx, `ALTER TABLE delivery_events DETACH PARTITION delivery_events_p202610 CONCURRENTLY`)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "57014" {
			t.Fatalf("the detach was not cancelled: %v", err)
		}
		if _, err := detacher.Exec(ctx, `RESET statement_timeout`); err != nil {
			t.Fatal(err)
		}
		if _, err := reader.Exec(ctx, `ROLLBACK`); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM pg_inherits
			WHERE inhrelid = 'delivery_events_p202610'::regclass AND inhdetachpending`); n != 1 {
			t.Fatal("the partition is not pending its detach")
		}
		e.step(t, 1)
		valid := `SELECT count(*) FROM pg_index WHERE indexrelid = 'delivery_events_mentions_idx'::regclass
			AND indisvalid`
		if n := e.count(t, valid); n != 1 {
			t.Error("the index of the parent is not valid with a partition pending its detach")
		}
		if n := e.count(t, `SELECT count(*) FROM pg_inherits i JOIN pg_index x ON x.indexrelid = i.inhrelid
			WHERE i.inhparent = 'delivery_events_mentions_idx'::regclass AND x.indrelid =
				'delivery_events_p202611'::regclass`); n != 1 {
			t.Errorf("the attached partition has %d indexes of the parent", n)
		}
		e.exec(t, `ALTER TABLE delivery_events DETACH PARTITION delivery_events_p202610 FINALIZE`)
		if n := e.count(t, valid); n != 1 {
			t.Error("the index of the parent is not valid after the detach was finalized")
		}
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 48 {
			t.Errorf("version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// TestIntegrationPages runs 0049 over a database at 48 with an Alert Group, a run of a chain and an ack timeout timer:
// up adds the runs of Notification rules, whose timer names its rule run — one per rule run, beside the Alert Group's
// own timer and the run's — the Pages with their people, the columns of the Thread replies and of the Timeline, and
// swaps the CHECKs of thread_replies and of the timers for validated _v2 and _v3 ones, with the foreign keys of their
// new columns, added NOT VALID and validated with them; the rows cascade from the Alert
// Group; down removes all of it with the rule runs' timers, and up runs again.
func TestIntegrationPages(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 48)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000PG', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true, 900,
				false, 60, 60, false, '2026-11-17', '2026-11-17'
			FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000PG', 1, id, '{alertname}', '{}', sha256('g'), 't', '{}', '{}', '{}', 'firing',
				'warning', false, '2026-11-17', '2026-11-17'
			FROM routes`)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, u.public_id, u.login, u.login, 'responder', 'local', 'active', '2026-11-17', '2026-11-17'
			FROM organizations, (VALUES ('SR0000000000JV', 'ivan'), ('SR0000000000PE', 'petr')) AS u (public_id, login)`)
		e.exec(t, `INSERT INTO escalation_runs (org_id, public_id, alert_group_id, chain_name, sources, steps, state,
			generation, started_at)
			SELECT org_id, 'ER0000000000PG', id, 'devops', '[{"kind":"route"}]', '[]', 'running', 1, '2026-11-17'
			FROM alert_groups`)
		e.exec(t, `INSERT INTO timers (org_id, alert_group_id, kind, deadline, notice_number, created_at, updated_at)
			SELECT org_id, id, 'ack_timeout', '2026-11-17 00:15', 1, '2026-11-17', '2026-11-17' FROM alert_groups`)
		e.exec(t, `INSERT INTO timers (org_id, escalation_run_id, kind, deadline, created_at, updated_at)
			SELECT org_id, id, 'escalation_step', '2026-11-17', '2026-11-17', '2026-11-17' FROM escalation_runs`)
		e.step(t, 1)
		if got := e.count(t, `SELECT count(*) FROM pg_constraint WHERE conname IN ('thread_replies_event_check',
			'thread_replies_mentions_check', 'timers_kind_v2_check', 'timers_subject_v2_check')`); got != 0 {
			t.Errorf("%d old CHECKs left", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_constraint WHERE convalidated AND conname IN (
			'thread_replies_event_v2_check', 'thread_replies_mentions_v2_check', 'timers_kind_v3_check',
			'timers_subject_v3_check', 'thread_replies_page_id_fkey', 'timers_notification_rule_run_id_fkey')`); got != 6 {
			t.Errorf("%d validated new CHECKs and foreign keys", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname IN ('timers_notification_rule_run_key',
			'notification_rule_runs_run_idx', 'pages_run_idx', 'thread_replies_page_idx', 'pages_pending_idx',
			'pages_schedule_idx')`); got != 6 {
			t.Errorf("%d indexes", got)
		}
		rule := func(user, extra, values string) string {
			return `INSERT INTO notification_rule_runs (org_id, alert_group_id, escalation_run_id, step_number, user_id,
				importance, actions, state, started_at` + extra + `)
				SELECT r.org_id, r.alert_group_id, r.id, 1, u.id, 'important', '[]', 'running', '2026-11-17'` + values +
				` FROM escalation_runs r, users u WHERE u.login = '` + user + `'`
		}
		e.exec(t, rule("ivan", "", ""))
		e.exec(t, rule("petr", "", ""))
		refusedBy := func(t *testing.T, sql, constraint string) {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), sql)
			var pe *pgconn.PgError
			if !errors.As(err, &pe) || pe.ConstraintName != constraint {
				t.Errorf("%s: refused by %v, want %s", sql, err, constraint)
			}
		}
		refusedBy(t, rule("ivan", ", ended_at", ", '2026-11-17'"), "notification_rule_runs_ended_check")
		// Two people Paged by one step keep two timers beside the Alert Group's and the run's.
		e.exec(t, `INSERT INTO timers (org_id, notification_rule_run_id, kind, deadline, created_at, updated_at)
			SELECT org_id, id, 'notification_rule_action', '2026-11-17 00:05', '2026-11-17', '2026-11-17'
			FROM notification_rule_runs`)
		if got := e.count(t, `SELECT count(*) FROM timers`); got != 4 {
			t.Errorf("%d timers, want the ack timeout, the run's and two rule runs'", got)
		}
		refusedBy(t, `INSERT INTO timers (org_id, notification_rule_run_id, kind, deadline, created_at, updated_at)
			SELECT org_id, id, 'notification_rule_action', '2026-11-18', '2026-11-17', '2026-11-17'
			FROM notification_rule_runs LIMIT 1`, "timers_notification_rule_run_key")
		refusedBy(t, `INSERT INTO timers (org_id, alert_group_id, notification_rule_run_id, kind, deadline, created_at,
			updated_at)
			SELECT org_id, alert_group_id, id, 'notification_rule_action', '2026-11-17', '2026-11-17', '2026-11-17'
			FROM notification_rule_runs LIMIT 1`, "timers_subject_v3_check")
		refusedBy(t, `INSERT INTO timers (org_id, escalation_run_id, notification_rule_run_id, kind, deadline,
			created_at, updated_at)
			SELECT org_id, escalation_run_id, id, 'escalation_step', '2026-11-17', '2026-11-17', '2026-11-17'
			FROM notification_rule_runs LIMIT 1`, "timers_subject_v3_check")
		e.exec(t, `INSERT INTO pages (org_id, alert_group_id, escalation_run_id, step_number, kind, importance, state,
			created_at)
			SELECT org_id, alert_group_id, id, 1, 'mention', 'important', 'pending', '2026-11-17' FROM escalation_runs`)
		e.exec(t, `INSERT INTO page_users (org_id, page_id, user_id, outcome, reason)
			SELECT p.org_id, p.id, u.id, 'not_delivered', 'no_account_link' FROM pages p, users u WHERE u.login = 'petr'`)
		refusedBy(t, `INSERT INTO page_users (org_id, page_id, user_id, outcome)
			SELECT p.org_id, p.id, u.id, 'not_delivered' FROM pages p, users u WHERE u.login = 'ivan'`,
			"page_users_outcome_reason_check")
		refusedBy(t, `INSERT INTO pages (org_id, alert_group_id, step_number, kind, state, created_at)
			SELECT org_id, id, 1, 'mention', 'delivered', '2026-11-17' FROM alert_groups`, "pages_ended_check")
		refusedBy(t, `INSERT INTO pages (org_id, alert_group_id, step_number, kind, state, reason, created_at, ended_at)
			SELECT org_id, id, 1, 'mention', 'delivered', 'no_account_link', '2026-11-17', '2026-11-17'
			FROM alert_groups`, "pages_state_reason_check")
		e.exec(t, `DELETE FROM alert_groups`)
		if got := e.count(t, `SELECT count(*) FROM notification_rule_runs`) + e.count(t, `SELECT count(*) FROM pages`) +
			e.count(t, `SELECT count(*) FROM page_users`) + e.count(t, `SELECT count(*) FROM timers`); got != 0 {
			t.Errorf("after the alert group's deletion: %d rows left", got)
		}
		e.step(t, -1)
		if got := e.count(t, `SELECT count(*) FROM information_schema.tables WHERE table_name IN
			('notification_rule_runs', 'pages', 'page_users')`) + e.count(t, `SELECT count(*)
			FROM information_schema.columns WHERE column_name IN ('notification_rule_run_id', 'page_id',
			'paged_user_ids', 'page_source', 'page_everyone', 'page_importance') AND table_name IN ('timers',
			'thread_replies', 'timeline_entries')`); got != 1 {
			// timeline_entries.paged_user_ids of 0034 stays.
			t.Errorf("after down: %d tables and columns left", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_constraint WHERE conname IN ('thread_replies_event_check',
			'thread_replies_mentions_check', 'timers_kind_v2_check', 'timers_subject_v2_check')`); got != 4 {
			t.Errorf("after down: %d CHECKs of 0047 and 0001", got)
		}
		if err := e.mm.Migrate(49); err != nil {
			t.Errorf("up again: %v", err)
		}
	})
}

// TestIntegrationGatewayPages runs 0051 over a database at 50 with an Alert Group, a run of a chain, a rule run, a
// Page by Mention, a Notification gateway and a waiting call about the Alert Group: up adds the stop check and the
// Page of an item and the gateway and the call of a Page, every constraint validated, and the reasons of a call to
// pages and page_users; a Page of the kind call needs its gateway and a Page by Mention has none; the run and the rule
// run of an item turn null with their deletion, an item goes with its Page, and a Page loses the call that is
// pruned; down removes all of it, the Pages of calls included, and up runs again.
func TestIntegrationGatewayPages(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 50)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000GP', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true, 900,
				false, 60, 60, false, '2026-11-18', '2026-11-18'
			FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000GP', 1, id, '{alertname}', '{}', sha256('g'), 't', '{}', '{}', '{}', 'firing',
				'critical', false, '2026-11-18', '2026-11-18'
			FROM routes`)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000PE', 'petr', 'Petr', 'responder', 'local', 'active', '2026-11-18', '2026-11-18'
			FROM organizations`)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, bridge_base_url, bridge_event_delivery,
			bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds,
			bridge_info, created_at, updated_at)
			SELECT id, 'CN0000000000GW', 'bridge', 'gw', 'http://gw', 'poll', '\x00', 'k1', '2026-11-18', 1, 1,
				'{"roles":["gateway"]}', '2026-11-18', '2026-11-18' FROM organizations`)
		e.exec(t, `INSERT INTO escalation_runs (org_id, public_id, alert_group_id, chain_name, sources, steps, state,
			generation, started_at)
			SELECT org_id, 'ER0000000000GP', id, 'payments', '[{"kind":"route"}]', '[]', 'running', 1, '2026-11-18'
			FROM alert_groups`)
		e.exec(t, `INSERT INTO notification_rule_runs (org_id, alert_group_id, escalation_run_id, step_number, user_id,
			importance, actions, state, started_at)
			SELECT r.org_id, r.alert_group_id, r.id, 3, u.id, 'important', '[]', 'running', '2026-11-18'
			FROM escalation_runs r, users u`)
		e.exec(t, `INSERT INTO pages (org_id, alert_group_id, escalation_run_id, step_number, kind, importance, state,
			created_at)
			SELECT org_id, alert_group_id, id, 1, 'mention', 'normal', 'pending', '2026-11-18' FROM escalation_runs`)
		e.exec(t, `INSERT INTO gateway_calls (org_id, public_id, connection_id, user_id, state, not_before,
			next_attempt_at, created_at)
			SELECT c.org_id, 'CA0000000000GP', c.id, u.id, 'waiting', '2026-11-18', '2026-11-18', '2026-11-18'
			FROM connections c, users u`)
		e.exec(t, `INSERT INTO gateway_call_items (org_id, call_id, alert_group_id, queued_at)
			SELECT g.org_id, g.id, a.id, '2026-11-18' FROM gateway_calls g, alert_groups a`)
		e.step(t, 1)
		if got := e.constraints(t, []string{"gateway_call_items", "pages", "page_users"}, ""); strings.Contains(got,
			":false") || !strings.Contains(got, "pages.pages_gateway_check:true") ||
			!strings.Contains(got, "pages.pages_reason_v2_check:true") ||
			!strings.Contains(got, "page_users.page_users_reason_v2_check:true") ||
			strings.Contains(got, "pages.pages_reason_check:") ||
			!strings.Contains(got, "gateway_call_items.gateway_call_items_page_id_fkey:true") {
			t.Errorf("constraints %s", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname IN ('gateway_call_items_run_idx',
			'gateway_call_items_rule_run_idx', 'gateway_call_items_page_idx', 'pages_gateway_call_idx')`); got != 4 {
			t.Errorf("%d indexes", got)
		}
		if got := e.count(t, `SELECT count(*) FROM gateway_call_items WHERE escalation_run_id IS NULL
			AND notification_rule_run_id IS NULL AND page_id IS NULL`); got != 1 {
			t.Errorf("%d items of an earlier version without a stop check", got)
		}
		insertCall := `INSERT INTO pages (org_id, alert_group_id, escalation_run_id, notification_rule_run_id,
			step_number, kind, importance, state, reason, created_at, ended_at, gateway_connection_id, gateway_call_id)
			SELECT r.org_id, r.alert_group_id, r.id, NULL::bigint, 3, 'call', 'important', `
		from := ` FROM escalation_runs r, connections c, gateway_calls g`
		e.exec(t, insertCall+`'pending', NULL, '2026-11-18', NULL, c.id, g.id`+from)
		e.exec(t, insertCall+`'not_delivered', 'call_refused', '2026-11-18', '2026-11-18', c.id, g.id`+from)
		e.exec(t, `INSERT INTO page_users (org_id, page_id, user_id, outcome, reason)
			SELECT p.org_id, p.id, u.id, 'not_delivered', 'call_budget_used' FROM pages p, users u
			WHERE p.reason = 'call_refused'`)
		var pe *pgconn.PgError
		for _, bad := range []string{insertCall + `'pending', NULL, '2026-11-18', NULL, NULL, g.id` + from,
			`INSERT INTO pages (org_id, alert_group_id, step_number, kind, state, created_at, gateway_connection_id)
				SELECT a.org_id, a.id, 1, 'mention', 'pending', '2026-11-18', c.id FROM alert_groups a, connections c`} {
			if _, err := e.d.Pool.Exec(t.Context(), bad); !errors.As(err, &pe) || pe.ConstraintName != "pages_gateway_check" {
				t.Errorf("a page without its gateway, or a mention with one: %v", err)
			}
		}
		e.exec(t, `UPDATE gateway_call_items i SET escalation_run_id = r.id, notification_rule_run_id = rr.id,
			page_id = p.id
			FROM escalation_runs r, notification_rule_runs rr, pages p WHERE p.kind = 'call' AND p.state = 'pending'`)
		e.exec(t, `DELETE FROM notification_rule_runs`)
		if got := e.count(t, `SELECT count(*) FROM gateway_call_items WHERE notification_rule_run_id IS NULL
			AND escalation_run_id IS NOT NULL AND page_id IS NOT NULL`); got != 1 {
			t.Errorf("after the rule run's deletion: %d items with their run and page", got)
		}
		e.exec(t, `DELETE FROM pages WHERE kind = 'call' AND state = 'pending'`)
		if got := e.count(t, `SELECT count(*) FROM gateway_call_items`); got != 0 {
			t.Errorf("after the page's deletion: %d items", got)
		}
		e.exec(t, `UPDATE gateway_calls SET state = 'dropped', ended_at = '2026-11-18', next_attempt_at = NULL`)
		e.exec(t, `DELETE FROM gateway_calls`)
		if got := e.count(t, `SELECT count(*) FROM pages WHERE kind = 'call' AND gateway_call_id IS NULL`); got != 1 {
			t.Errorf("after the call's pruning: %d pages without their call", got)
		}
		e.exec(t, `INSERT INTO gateway_calls (org_id, public_id, connection_id, user_id, state, not_before,
			next_attempt_at, created_at)
			SELECT c.org_id, 'CA0000000000GQ', c.id, u.id, 'waiting', '2026-11-18', '2026-11-18', '2026-11-18'
			FROM connections c, users u`)
		e.exec(t, `INSERT INTO gateway_call_items (org_id, call_id, alert_group_id, queued_at, escalation_run_id)
			SELECT g.org_id, g.id, r.alert_group_id, '2026-11-18', r.id FROM gateway_calls g, escalation_runs r`)
		e.exec(t, `DELETE FROM escalation_runs`)
		if got := e.count(t, `SELECT count(*) FROM gateway_call_items WHERE escalation_run_id IS NULL`); got != 1 {
			t.Errorf("after the run's deletion: %d items", got)
		}
		e.step(t, -1)
		if got := e.count(t, `SELECT count(*) FROM information_schema.columns
			WHERE (table_name = 'gateway_call_items' AND column_name IN ('escalation_run_id', 'notification_rule_run_id',
				'page_id'))
			   OR (table_name = 'pages' AND column_name IN ('gateway_connection_id', 'gateway_call_id'))`) +
			e.count(t, `SELECT count(*) FROM pages WHERE kind = 'call'`); got != 0 {
			t.Errorf("after down: %d columns and call pages left", got)
		}
		if got := e.count(t, `SELECT count(*) FROM gateway_call_items`); got != 1 {
			t.Errorf("after down: %d items", got)
		}
		if got := e.constraints(t, []string{"pages", "page_users"}, ""); !strings.Contains(got,
			"pages.pages_reason_check:true") || !strings.Contains(got, "page_users.page_users_reason_check:true") ||
			strings.Contains(got, "v2") {
			t.Errorf("constraints after down %s", got)
		}
		if err := e.mm.Migrate(51); err != nil {
			t.Errorf("up again: %v", err)
		}
	})
}

// TestIntegrationAssignees runs 0050 over a database at 49 with an Alert Group, a run of a chain owned by a Team and
// two people: up adds alert_group_assignees, one row per run and person with the index of the filter, the Assignees of
// the Timeline and the run step of Pages and rule runs, null on the rows before it; the rows cascade from the run and
// from the Alert Group; down removes all of it, and up runs again.
func TestIntegrationAssignees(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 49)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000AS', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true, 900,
				false, 60, 60, false, '2026-11-18', '2026-11-18'
			FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000AS', 1, id, '{alertname}', '{}', sha256('g'), 't', '{}', '{}', '{}', 'firing',
				'warning', false, '2026-11-18', '2026-11-18'
			FROM routes`)
		e.exec(t, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
			SELECT id, 'TM0000000000DV', 'DevOps', 'devops', '2026-11-18', '2026-11-18' FROM organizations`)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, u.public_id, u.login, u.login, 'responder', 'local', 'active', '2026-11-18', '2026-11-18'
			FROM organizations, (VALUES ('SR0000000000JV', 'ivan'), ('SR0000000000PE', 'petr')) AS u (public_id, login)`)
		e.exec(t, `INSERT INTO escalation_runs (org_id, public_id, alert_group_id, chain_name, owning_team_id, sources,
			steps, state, generation, started_at)
			SELECT g.org_id, 'ER0000000000AS', g.id, 'devops', t.id, '[{"kind":"route"}]', '[]', 'running', 1,
				'2026-11-18'
			FROM alert_groups g, teams t`)
		e.exec(t, `INSERT INTO pages (org_id, alert_group_id, escalation_run_id, step_number, kind, importance, state,
			created_at)
			SELECT org_id, alert_group_id, id, 1, 'mention', 'normal', 'pending', '2026-11-18' FROM escalation_runs`)
		e.step(t, 1)
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname = 'alert_group_assignees_user_idx'`); got != 1 {
			t.Errorf("%d indexes of the filter", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pages WHERE run_step_seq IS NULL`); got != 1 {
			t.Errorf("%d pages of an earlier version without a run step", got)
		}
		e.exec(t, `INSERT INTO notification_rule_runs (org_id, alert_group_id, escalation_run_id, step_number, user_id,
			importance, actions, state, started_at, run_step_seq)
			SELECT r.org_id, r.alert_group_id, r.id, 1, u.id, 'normal', '[]', 'running', '2026-11-18', 2
			FROM escalation_runs r, users u WHERE u.login = 'ivan'`)
		assignee := `INSERT INTO alert_group_assignees (org_id, alert_group_id, escalation_run_id, step_number,
			run_step_seq, user_id, team_id, since)
			SELECT r.org_id, r.alert_group_id, r.id, 1, 1, u.id, r.owning_team_id, '2026-11-18'
			FROM escalation_runs r, users u WHERE u.login = `
		e.exec(t, assignee+`'ivan'`)
		e.exec(t, assignee+`'petr'`)
		_, err := e.d.Pool.Exec(t.Context(), assignee+`'ivan'`)
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || pe.ConstraintName != "alert_group_assignees_pkey" {
			t.Errorf("a person twice in one run: %v", err)
		}
		e.exec(t, `CREATE TABLE timeline_entries_p202611 PARTITION OF timeline_entries
			FOR VALUES FROM ('2026-11-01 00:00:00+00') TO ('2026-12-01 00:00:00+00')`)
		e.exec(t, `INSERT INTO timeline_entries (org_id, public_id, alert_group_id, at, kind, event, event_seq,
			loudness, mentions, actor_kind, transport, assignees)
			SELECT org_id, 'TE0000000000AS', id, '2026-11-18', 'escalation', 'assignees_changed', 1, 'quiet', '{}',
				'system', 'system', '[{"user_id": 1}]'
			FROM alert_groups`)
		e.exec(t, `DELETE FROM escalation_runs`)
		if got := e.count(t, `SELECT count(*) FROM alert_group_assignees`); got != 0 {
			t.Errorf("after the run's deletion: %d assignees left", got)
		}
		e.exec(t, `INSERT INTO escalation_runs (org_id, public_id, alert_group_id, chain_name, sources, steps, state,
			generation, started_at)
			SELECT org_id, 'ER0000000000AT', id, 'devops', '[{"kind":"route"}]', '[]', 'running', 1, '2026-11-18'
			FROM alert_groups`)
		e.exec(t, assignee+`'ivan'`)
		e.exec(t, `DELETE FROM alert_groups`)
		if got := e.count(t, `SELECT count(*) FROM alert_group_assignees`); got != 0 {
			t.Errorf("after the alert group's deletion: %d assignees left", got)
		}
		e.step(t, -1)
		if got := e.count(t, `SELECT count(*) FROM information_schema.tables WHERE table_name =
			'alert_group_assignees'`) + e.count(t, `SELECT count(*) FROM information_schema.columns
			WHERE (table_name = 'timeline_entries' AND column_name = 'assignees')
			   OR (table_name IN ('pages', 'notification_rule_runs') AND column_name = 'run_step_seq')`); got != 0 {
			t.Errorf("after down: %d tables and columns left", got)
		}
		if err := e.mm.Migrate(50); err != nil {
			t.Errorf("up again: %v", err)
		}
	})
}

// TestIntegrationThreadRepliesPagePendingIndex runs 0052 over a database at 51: up adds
// thread_replies_page_pending_idx on (org_id, id) for the Page replies still to be sent, which the delivery worker
// drops in Broken Destinations; down drops it; up again adds it.
func TestIntegrationThreadRepliesPagePendingIndex(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 51)
		index := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM pg_indexes WHERE tablename = 'thread_replies'
				AND indexname = 'thread_replies_page_pending_idx' AND indexdef LIKE '%(org_id, id) WHERE %'
				AND indexdef LIKE '%page_id IS NOT NULL%' AND indexdef LIKE '%collecting%pending%'`)
		}
		if got := index(t); got != 0 {
			t.Fatal("before 0052: thread_replies_page_pending_idx exists")
		}
		e.step(t, 1)
		if got := index(t); got != 1 {
			t.Errorf("after up: %d indexes", got)
		}
		e.step(t, -1)
		if got := index(t); got != 0 {
			t.Error("after down: thread_replies_page_pending_idx is left")
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 52 || index(t) != 1 {
			t.Errorf("up again: version %d, dirty %v, %v, %d indexes", v, dirty, err, index(t))
		}
	})
}

// TestIntegrationAlertGroupsEvaluatedIndex runs 0053 over a database at 52: up adds alert_groups_evaluated_idx on
// (org_id, id) for the open Alert Groups and those in their Grace period, which each batch of the evaluation of the
// Teams lists by id; down drops it; up again adds it.
func TestIntegrationAlertGroupsEvaluatedIndex(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 52)
		index := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM pg_indexes WHERE tablename = 'alert_groups'
				AND indexname = 'alert_groups_evaluated_idx' AND indexdef LIKE '%(org_id, id) WHERE %'
				AND indexdef LIKE '%status <> ''resolved''%OR%grace_deadline IS NOT NULL%'`)
		}
		if got := index(t); got != 0 {
			t.Fatal("before 0053: alert_groups_evaluated_idx exists")
		}
		e.step(t, 1)
		if got := index(t); got != 1 {
			t.Errorf("after up: %d indexes", got)
		}
		e.step(t, -1)
		if got := index(t); got != 0 {
			t.Error("after down: alert_groups_evaluated_idx is left")
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 53 || index(t) != 1 {
			t.Errorf("up again: version %d, dirty %v, %v, %d indexes", v, dirty, err, index(t))
		}
	})
}

// TestIntegrationDeliveriesAlertGroupPendingIndex runs 0054 over a database at 53: up adds
// deliveries_alert_group_pending_idx on (org_id, alert_group_id) for the pending deliveries of Alert Groups, which each
// batch of the walks of a change of configuration reads after its cursor; down drops it; up again adds it.
func TestIntegrationDeliveriesAlertGroupPendingIndex(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 53)
		index := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM pg_indexes WHERE tablename = 'deliveries'
				AND indexname = 'deliveries_alert_group_pending_idx' AND indexdef LIKE '%(org_id, alert_group_id) WHERE %'
				AND indexdef LIKE '%state = ''pending''%AND%alert_group_id IS NOT NULL%'`)
		}
		if got := index(t); got != 0 {
			t.Fatal("before 0054: deliveries_alert_group_pending_idx exists")
		}
		e.step(t, 1)
		if got := index(t); got != 1 {
			t.Errorf("after up: %d indexes", got)
		}
		e.step(t, -1)
		if got := index(t); got != 0 {
			t.Error("after down: deliveries_alert_group_pending_idx is left")
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 54 || index(t) != 1 {
			t.Errorf("up again: version %d, dirty %v, %v, %d indexes", v, dirty, err, index(t))
		}
	})
}

// TestIntegrationDeliveriesRetentionIndex runs 0055 over a database at 54: up adds deliveries_retention_idx on
// (org_id, updated_at) for the deliveries of Alert Groups that are not pending, which the retention of deliveries walks;
// down drops it; up again adds it.
func TestIntegrationDeliveriesRetentionIndex(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 54)
		index := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM pg_indexes WHERE tablename = 'deliveries'
				AND indexname = 'deliveries_retention_idx' AND indexdef LIKE '%(org_id, updated_at) WHERE %'
				AND indexdef LIKE '%state <> ''pending''%AND%alert_group_id IS NOT NULL%'`)
		}
		if got := index(t); got != 0 {
			t.Fatal("before 0055: deliveries_retention_idx exists")
		}
		e.step(t, 1)
		if got := index(t); got != 1 {
			t.Errorf("after up: %d indexes", got)
		}
		e.step(t, -1)
		if got := index(t); got != 0 {
			t.Error("after down: deliveries_retention_idx is left")
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 55 || index(t) != 1 {
			t.Errorf("up again: version %d, dirty %v, %v, %d indexes", v, dirty, err, index(t))
		}
	})
}

// TestIntegrationManagedBy runs 0056 over a database at 55: up adds a nullable managed_by text, without a default, a
// CHECK or an index, to the twelve tables of C-33.FR-11, and a stored row reads null until a write marks it; down drops
// the columns and keeps the rows; up again adds them.
func TestIntegrationManagedBy(t *testing.T) {
	tables := []string{"integrations", "routes", "teams", "schedules", "escalation_chains", "lookup_tables",
		"link_rules", "connections", "destinations", "organizations", "outbound_policies", "oidc_settings"}
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 55)
		columns := func(t *testing.T) int {
			t.Helper()
			var n int
			err := e.d.Pool.QueryRow(t.Context(), `SELECT count(*) FROM information_schema.columns
				WHERE table_schema = current_schema() AND column_name = 'managed_by' AND table_name = ANY($1)
				AND data_type = 'text' AND is_nullable = 'YES' AND column_default IS NULL`, tables).Scan(&n)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		others := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT (SELECT count(*) FROM information_schema.columns
				WHERE table_schema = current_schema() AND column_name = 'managed_by')
				+ (SELECT count(*) FROM pg_constraint WHERE pg_get_constraintdef(oid) LIKE '%managed_by%')
				+ (SELECT count(*) FROM pg_indexes WHERE indexdef LIKE '%managed_by%')`)
		}
		if got := others(t); got != 0 {
			t.Fatalf("before 0056: %d columns, constraints or indexes name managed_by", got)
		}
		e.step(t, 1)
		if got := columns(t); got != len(tables) {
			t.Errorf("after up: %d columns", got)
		}
		if got := others(t); got != len(tables) {
			t.Errorf("after up: %d columns, constraints or indexes name managed_by, want only the %d columns", got,
				len(tables))
		}
		if got := e.count(t, `SELECT count(*) FROM organizations WHERE managed_by IS NULL`); got != 1 {
			t.Errorf("after up: %d Organizations without a mark", got)
		}
		e.exec(t, `UPDATE organizations SET managed_by = 'terraform'`)
		e.step(t, -1)
		if got := others(t); got != 0 {
			t.Errorf("after down: %d columns, constraints or indexes name managed_by", got)
		}
		if got := e.count(t, `SELECT count(*) FROM organizations`); got != 1 {
			t.Errorf("after down: %d Organizations", got)
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 56 || columns(t) != len(tables) {
			t.Errorf("up again: version %d, dirty %v, %v, %d columns", v, dirty, err, columns(t))
		}
		if got := e.count(t, `SELECT count(*) FROM organizations WHERE managed_by IS NULL`); got != 1 {
			t.Errorf("up again: %d Organizations without a mark", got)
		}
	})
}

// TestIntegrationConnectionsManagedByVersion runs 0057 over a database at 56 with a marked Connection: up adds
// connections.managed_by_version, a bigint NOT NULL with the default 0, which the stored Connection reads, without a
// CHECK or an index, and keeps its version and mark; down drops the column and keeps the row; up again adds it.
func TestIntegrationConnectionsManagedByVersion(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 56)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url, bot_token_ciphertext,
			bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, managed_by, version, created_at,
			updated_at)
			SELECT id, 'CN0000000000M1', 'mattermost', 'mm', 'http://mm', '\x00', 'k1', '2026-10-05', 1, 1,
				'terraform', 3, '2026-10-05', '2026-10-05'
			FROM organizations`)
		column := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
				AND table_name = 'connections' AND column_name = 'managed_by_version' AND data_type = 'bigint'
				AND is_nullable = 'NO' AND column_default = '0'`)
		}
		others := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT (SELECT count(*) FROM information_schema.columns
				WHERE table_schema = current_schema() AND column_name = 'managed_by_version')
				+ (SELECT count(*) FROM pg_constraint WHERE pg_get_constraintdef(oid) LIKE '%managed_by_version%')
				+ (SELECT count(*) FROM pg_indexes WHERE indexdef LIKE '%managed_by_version%')`)
		}
		if got := others(t); got != 0 {
			t.Fatalf("before 0057: %d columns, constraints or indexes name managed_by_version", got)
		}
		e.step(t, 1)
		if got, all := column(t), others(t); got != 1 || all != 1 {
			t.Errorf("after up: %d columns managed_by_version, %d columns, constraints or indexes name it", got, all)
		}
		if got := e.count(t, `SELECT count(*) FROM connections WHERE public_id = 'CN0000000000M1'
			AND managed_by_version = 0 AND version = 3 AND managed_by = 'terraform'`); got != 1 {
			t.Errorf("after up: %d stored Connections at 0 with their version and mark", got)
		}
		e.exec(t, `UPDATE connections SET managed_by_version = managed_by_version + 1`)
		e.step(t, -1)
		if got := others(t); got != 0 {
			t.Errorf("after down: %d columns, constraints or indexes name managed_by_version", got)
		}
		if got := e.count(t, `SELECT count(*) FROM connections WHERE version = 3 AND managed_by = 'terraform'`); got != 1 {
			t.Errorf("after down: %d Connections with their version and mark", got)
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 57 || column(t) != 1 {
			t.Errorf("up again: version %d, dirty %v, %v, %d columns", v, dirty, err, column(t))
		}
	})
}

// TestIntegrationPagesDestinationTypes runs 0058 over a database at 57 with an Alert Group, its deliveries in a
// Mattermost and a Telegram Destination and three Pages by Mention: one with Thread replies in both, two of them in
// Telegram, one with a reply in Telegram alone and one whose replies are gone. Up adds pages.destination_types, a
// nullable text[] without a default, a CHECK or an index, and fills it from the replies each Page still has, each type
// once in alphabetical order, leaving null the Page without any; the whole file runs again over the column, as after a
// failed fill; down drops the column and keeps the Pages; up again fills it again.
func TestIntegrationPagesDestinationTypes(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 57)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000DT', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true, 900,
				false, 60, 60, false, '2026-11-30', '2026-11-30'
			FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000DT', 1, id, '{alertname}', '{}', sha256('g'), 't', '{}', '{}', '{}', 'firing',
				'warning', false, '2026-11-30', '2026-11-30'
			FROM routes`)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url, bot_token_ciphertext,
			bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at, updated_at)
			SELECT id, 'CN0000000000M1', 'mattermost', 'mm', 'http://mm', '\x00', 'k1', '2026-11-30', 1, 1,
				'2026-11-30', '2026-11-30'
			FROM organizations`)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, telegram_bot_api_base_url,
			telegram_update_mode, bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit,
			limiter_per_seconds, created_at, updated_at)
			SELECT id, 'CN0000000000T1', 'telegram', 'tg', 'https://api.telegram.org', 'long_polling', '\x00', 'k1',
				'2026-11-30', 1, 1, '2026-11-30', '2026-11-30'
			FROM organizations`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, connection_id, mattermost_team_id,
			mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
			SELECT org_id, 'DS0000000000M1', 'mattermost', 'mm', id, 'team', 'alerts', '{}', 1, 1, 'healthy',
				'2026-11-30', '2026-11-30'
			FROM connections WHERE type = 'mattermost'`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, connection_id, telegram_channel_id, mentions,
			limiter_limit, limiter_per_seconds, health, created_at, updated_at)
			SELECT org_id, 'DS0000000000T1', 'telegram', 'tg', id, '@alerts', '{}', 1, 1, 'healthy', '2026-11-30',
				'2026-11-30'
			FROM connections WHERE type = 'telegram'`)
		e.exec(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, urgent, next_attempt_at,
			created_at, updated_at)
			SELECT g.org_id, d.id, g.id, 'delivered', false, '2026-11-30', '2026-11-30', '2026-11-30'
			FROM alert_groups g, destinations d`)
		e.exec(t, `INSERT INTO escalation_runs (org_id, public_id, alert_group_id, chain_name, sources, steps, state,
			generation, started_at)
			SELECT org_id, 'ER0000000000DT', id, 'payments', '[{"kind":"route"}]', '[]', 'running', 1, '2026-11-30'
			FROM alert_groups`)
		e.exec(t, `INSERT INTO pages (org_id, alert_group_id, escalation_run_id, step_number, kind, importance, state,
			created_at)
			SELECT org_id, alert_group_id, id, n, 'mention', 'normal', 'pending', '2026-11-30'
			FROM escalation_runs, generate_series(1, 3) AS n`)
		reply := func(step int, dest string) {
			t.Helper()
			e.exec(t, `INSERT INTO thread_replies (org_id, delivery_id, alert_group_id, destination_id, event,
				event_seqs, loudness, mentions, state, next_attempt_at, sent_at, created_at, page_id, paged_user_ids,
				page_source)
				SELECT x.org_id, x.id, x.alert_group_id, x.destination_id, 'paged', '{1}', 'loud', '{paged}', 'sent',
					'2026-11-30', '2026-11-30', '2026-11-30', p.id, '{}', 'route'
				FROM deliveries x
				JOIN destinations d ON d.id = x.destination_id
				JOIN pages p ON p.alert_group_id = x.alert_group_id
				WHERE d.public_id = '`+dest+`' AND p.step_number = `+strconv.Itoa(step))
		}
		reply(1, "DS0000000000T1")
		reply(1, "DS0000000000M1")
		reply(1, "DS0000000000T1")
		reply(2, "DS0000000000T1")
		column := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
				AND table_name = 'pages' AND column_name = 'destination_types' AND data_type = 'ARRAY'
				AND udt_name = '_text' AND is_nullable = 'YES' AND column_default IS NULL`)
		}
		others := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT (SELECT count(*) FROM information_schema.columns
				WHERE table_schema = current_schema() AND column_name = 'destination_types')
				+ (SELECT count(*) FROM pg_constraint WHERE pg_get_constraintdef(oid) LIKE '%destination_types%')
				+ (SELECT count(*) FROM pg_indexes WHERE indexdef LIKE '%destination_types%')`)
		}
		filled := func(t *testing.T) string {
			t.Helper()
			var out string
			if err := e.d.Pool.QueryRow(t.Context(), `SELECT string_agg(step_number || ':' ||
				coalesce(array_to_string(destination_types, ','), 'null'), ' ' ORDER BY step_number)
				FROM pages`).Scan(&out); err != nil {
				t.Fatal(err)
			}
			return out
		}
		if got := others(t); got != 0 {
			t.Fatalf("before 0058: %d columns, constraints or indexes name destination_types", got)
		}
		e.step(t, 1)
		if got, all := column(t), others(t); got != 1 || all != 1 {
			t.Errorf("after up: %d columns destination_types, %d columns, constraints or indexes name it", got, all)
		}
		if got := filled(t); got != "1:mattermost,telegram 2:telegram 3:null" {
			t.Errorf("after up: the pages read %s", got)
		}
		// A fill that failed, as on its statement_timeout, leaves the schema dirty at 58 with the column: once the
		// version is set back, the whole file runs again.
		e.exec(t, `UPDATE pages SET destination_types = NULL`)
		if err := e.mm.Force(57); err != nil {
			t.Fatal(err)
		}
		e.step(t, 1)
		if got := filled(t); got != "1:mattermost,telegram 2:telegram 3:null" || column(t) != 1 {
			t.Errorf("run again over the column: the pages read %s, %d columns", got, column(t))
		}
		e.exec(t, `INSERT INTO pages (org_id, alert_group_id, escalation_run_id, step_number, kind, importance, state,
			created_at, destination_types)
			SELECT org_id, alert_group_id, id, 4, 'mention', 'normal', 'pending', '2026-11-30', '{}'
			FROM escalation_runs`)
		e.step(t, -1)
		if got := others(t); got != 0 {
			t.Errorf("after down: %d columns, constraints or indexes name destination_types", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pages`); got != 4 {
			t.Errorf("after down: %d pages", got)
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 58 || column(t) != 1 {
			t.Errorf("up again: version %d, dirty %v, %v, %d columns", v, dirty, err, column(t))
		}
		if got := filled(t); got != "1:mattermost,telegram 2:telegram 3:null 4:null" {
			t.Errorf("up again: the pages read %s", got)
		}
	})
}

// TestIntegrationRouteLoudEvents runs 0059 over a database at 58 with the Default route, a Route made from the Paging
// profile and one from the Informational profile, its ack timeout and Reminders off. Up adds routes.loud_events and
// routes.new_alerts_remove_ack, NOT NULL with their defaults, and gives every Route all seven Loud events in the order
// of the PRD and false, whatever profile it was made with (C-36.FR-10, AC-8); routes_loud_events_check, validated,
// refuses an eighth name and takes none or a name twice, which the domain refuses; down drops both columns and the
// CHECK and keeps the Routes; up again gives them the defaults again.
func TestIntegrationRouteLoudEvents(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 58)
		for _, r := range []struct {
			id, name             string
			isDefault, reminders bool
			position             int
		}{
			{"RT0000000000DF", "Default", true, true, 0},
			{"RT0000000000PG", "paging", false, true, 1},
			{"RT0000000000NF", "informational", false, false, 2},
		} {
			e.exec(t, fmt.Sprintf(`INSERT INTO routes (org_id, public_id, name, position, is_default, urgent, group_key,
				reopen_window_seconds, grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds,
				thread_batching_window_seconds, storm_threshold, language, ack_timeout_enabled,
				ack_timeout_first_interval_seconds, reminders_enabled, reminders_first_interval_seconds,
				reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
				SELECT id, '%s', '%s', %d, %t, false, '{alertname}', 900, 900, true, '{3600}', 60, 20, 'en', %t, 900, %t,
					14400, 86400, false, '2026-11-30', '2026-11-30'
				FROM organizations`, r.id, r.name, r.position, r.isDefault, r.reminders, r.reminders))
		}
		columns := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
				AND table_name = 'routes' AND column_name IN ('loud_events', 'new_alerts_remove_ack')`)
		}
		read := func(t *testing.T) string {
			t.Helper()
			var out string
			if err := e.d.Pool.QueryRow(t.Context(), `SELECT string_agg(name || ':' ||
				array_to_string(loud_events, ',') || ':' || new_alerts_remove_ack::text, ' ' ORDER BY id)
				FROM routes`).Scan(&out); err != nil {
				t.Fatal(err)
			}
			return out
		}
		seven := "new_alert_group,new_alerts,reopen,ack_timeout,snooze_ended,rise_to_urgent,storm_started:false"
		defaults := "Default:" + seven + " paging:" + seven + " informational:" + seven
		if got := columns(t); got != 0 {
			t.Fatalf("before 0059: %d columns", got)
		}
		if err := e.mm.Migrate(59); err != nil {
			t.Fatal(err)
		}
		if got := e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
			AND table_name = 'routes' AND is_nullable = 'NO' AND ((column_name = 'loud_events' AND udt_name = '_text'
			AND column_default LIKE '%new_alert_group%storm_started%')
			OR (column_name = 'new_alerts_remove_ack' AND data_type = 'boolean' AND column_default = 'false'))`); got != 2 {
			t.Errorf("after up: %d columns as expected", got)
		}
		if got := e.constraints(t, []string{"routes"}, "routes_loud_events"); got != "routes.routes_loud_events_check:true" {
			t.Errorf("after up: constraints %s", got)
		}
		if got := read(t); got != defaults {
			t.Errorf("after up: the Routes read %s", got)
		}
		_, err := e.d.Pool.Exec(t.Context(), `UPDATE routes SET loud_events = '{reopen,shout}' WHERE name = 'paging'`)
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || pgErr.ConstraintName != "routes_loud_events_check" {
			t.Errorf("an eighth name = %v", err)
		}
		e.exec(t, `UPDATE routes SET loud_events = '{}' WHERE name = 'paging'`)
		e.exec(t, `UPDATE routes SET loud_events = '{reopen,reopen}', new_alerts_remove_ack = true
			WHERE name = 'informational'`)
		if got := read(t); got != "Default:"+seven+" paging::false informational:reopen,reopen:true" {
			t.Errorf("after the updates: the Routes read %s", got)
		}
		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v >= 59 || columns(t) != 0 ||
			e.constraints(t, []string{"routes"}, "routes_loud_events") != "" {
			t.Errorf("after down: version %d, dirty %v, %v, %d columns", v, dirty, err, columns(t))
		}
		if got := e.count(t, `SELECT count(*) FROM routes`); got != 3 {
			t.Errorf("after down: %d Routes", got)
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 59 || columns(t) != 2 {
			t.Errorf("up again: version %d, dirty %v, %v, %d columns", v, dirty, err, columns(t))
		}
		if got := read(t); got != defaults {
			t.Errorf("up again: the Routes read %s", got)
		}
	})
}

// userThemeVersion is the migration that adds users.theme.
const userThemeVersion = 60

// TestIntegrationUserTheme runs 0060 over a database at 59 with a local and an OIDC User: up adds
// users.theme, a text NOT NULL with the default system and a CHECK of system, light and dark, which every existing
// User reads and which a User inserted without it, as a replica of the earlier version inserts one, reads too; sepia
// is refused; down drops the column and keeps the Users; up again adds it, every User reading system.
func TestIntegrationUserTheme(t *testing.T) {
	versions := embeddedVersions(t)
	i := slices.Index(versions, userThemeVersion)
	if i < 1 {
		t.Fatalf("no migration %d after another in %v", userThemeVersion, versions)
	}
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versions[i-1])
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, oidc_issuer, oidc_subject,
			created_at, updated_at)
			SELECT id, u.public_id, u.login, u.login, 'responder', u.source, 'active', u.issuer, u.subject, '2026-10-05',
				'2026-10-05'
			FROM organizations, (VALUES ('SR0000000000A1', 'bob', 'local', NULL, NULL),
				('SR0000000000A2', 'olga', 'oidc', 'http://idp', 'olga')) AS u (public_id, login, source, issuer, subject)`)
		column := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
				AND table_name = 'users' AND column_name = 'theme' AND data_type = 'text' AND is_nullable = 'NO'
				AND column_default = '''system''::text'`)
		}
		others := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT (SELECT count(*) FROM information_schema.columns
				WHERE table_schema = current_schema() AND column_name = 'theme')
				+ (SELECT count(*) FROM pg_constraint WHERE pg_get_constraintdef(oid) LIKE '%theme%')
				+ (SELECT count(*) FROM pg_indexes WHERE indexdef LIKE '%theme%')`)
		}
		system := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM users WHERE theme = 'system'`)
		}
		if got := others(t); got != 0 {
			t.Fatalf("before %04d: %d columns, constraints or indexes name theme", userThemeVersion, got)
		}
		e.step(t, 1)
		if got, all := column(t), others(t); got != 1 || all != 2 {
			t.Errorf("after up: %d columns theme, %d columns, constraints or indexes name it", got, all)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_constraint WHERE conname = 'users_theme_check'
			AND pg_get_constraintdef(oid) = 'CHECK ((theme = ANY (ARRAY[''system''::text, ''light''::text, ''dark''::text])))'`); got != 1 {
			t.Errorf("after up: %d CHECKs of the three themes", got)
		}
		if got := system(t); got != 2 {
			t.Errorf("after up: %d of the 2 existing Users read system", got)
		}
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000A3', 'vera', 'vera', 'viewer', 'local', 'active', '2026-11-30', '2026-11-30'
			FROM organizations`)
		if got := system(t); got != 3 {
			t.Errorf("a User inserted without a theme: %d Users read system", got)
		}
		e.exec(t, `UPDATE users SET theme = 'dark' WHERE public_id = 'SR0000000000A1'`)
		e.exec(t, `UPDATE users SET theme = 'light' WHERE public_id = 'SR0000000000A2'`)
		_, err := e.d.Pool.Exec(t.Context(), `UPDATE users SET theme = 'sepia' WHERE public_id = 'SR0000000000A3'`)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" || pe.ConstraintName != "users_theme_check" {
			t.Errorf("sepia: %v", err)
		}
		e.step(t, -1)
		if got := others(t); got != 0 {
			t.Errorf("after down: %d columns, constraints or indexes name theme", got)
		}
		if got := e.count(t, `SELECT count(*) FROM users`); got != 3 {
			t.Errorf("after down: %d Users", got)
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != userThemeVersion || column(t) != 1 {
			t.Errorf("up again: version %d, dirty %v, %v, %d columns", v, dirty, err, column(t))
		}
		if got := system(t); got != 3 {
			t.Errorf("up again: %d of the 3 Users read system", got)
		}
	})
}

// TestIntegrationPagesOutsideWorkingHours runs 0061 over a database at 60 with two Pages by Mention written before it.
// Up adds pages.outside_working_hours, a nullable boolean without a default, a CHECK or an index, fills nothing, so
// both read null, which the dashboard counts as inside Working hours, and leaves the constraints of pages as they
// were; a Page written after it keeps true or false; down drops the column and keeps the Pages; up again adds it with
// null on every Page.
func TestIntegrationPagesOutsideWorkingHours(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 60)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000WH', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true, 900,
				false, 60, 60, false, '2026-11-30', '2026-11-30'
			FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000WH', 1, id, '{alertname}', '{}', sha256('g'), 't', '{}', '{}', '{}', 'firing',
				'warning', false, '2026-11-30', '2026-11-30'
			FROM routes`)
		e.exec(t, `INSERT INTO escalation_runs (org_id, public_id, alert_group_id, chain_name, sources, steps, state,
			generation, started_at)
			SELECT org_id, 'ER0000000000WH', id, 'payments', '[{"kind":"route"}]', '[]', 'running', 1, '2026-11-30'
			FROM alert_groups`)
		e.exec(t, `INSERT INTO pages (org_id, alert_group_id, escalation_run_id, step_number, kind, importance, state,
			created_at)
			SELECT org_id, alert_group_id, id, n, 'mention', 'normal', 'pending', '2026-11-30'
			FROM escalation_runs, generate_series(1, 2) AS n`)
		column := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
				AND table_name = 'pages' AND column_name = 'outside_working_hours' AND data_type = 'boolean'
				AND is_nullable = 'YES' AND column_default IS NULL`)
		}
		others := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT (SELECT count(*) FROM information_schema.columns
				WHERE table_schema = current_schema() AND column_name = 'outside_working_hours')
				+ (SELECT count(*) FROM pg_constraint WHERE pg_get_constraintdef(oid) LIKE '%outside_working_hours%')
				+ (SELECT count(*) FROM pg_indexes WHERE indexdef LIKE '%outside_working_hours%')`)
		}
		values := func(t *testing.T) string {
			t.Helper()
			var out string
			if err := e.d.Pool.QueryRow(t.Context(), `SELECT string_agg(step_number || ':' ||
				coalesce(outside_working_hours::text, 'null'), ' ' ORDER BY step_number) FROM pages`).Scan(
				&out); err != nil {
				t.Fatal(err)
			}
			return out
		}
		pages := []string{"pages"}
		before := e.constraints(t, pages, "")
		if got := others(t); got != 0 {
			t.Fatalf("before 0061: %d columns, constraints or indexes name outside_working_hours", got)
		}
		e.step(t, 1)
		if got, all := column(t), others(t); got != 1 || all != 1 {
			t.Errorf("after up: %d columns outside_working_hours, %d columns, constraints or indexes name it", got, all)
		}
		if got := values(t); got != "1:null 2:null" {
			t.Errorf("after up: the pages read %s", got)
		}
		if got := e.constraints(t, pages, ""); got != before {
			t.Errorf("after up: the constraints of pages %s, before %s", got, before)
		}
		e.exec(t, `INSERT INTO pages (org_id, alert_group_id, escalation_run_id, step_number, kind, importance, state,
			created_at, outside_working_hours)
			SELECT org_id, alert_group_id, id, n + 2, 'mention', 'normal', 'pending', '2026-11-30', n = 1
			FROM escalation_runs, generate_series(1, 2) AS n`)
		if got := values(t); got != "1:null 2:null 3:true 4:false" {
			t.Errorf("written after up: the pages read %s", got)
		}
		e.step(t, -1)
		if got := others(t); got != 0 {
			t.Errorf("after down: %d columns, constraints or indexes name outside_working_hours", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pages`); got != 4 {
			t.Errorf("after down: %d pages", got)
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 61 || column(t) != 1 {
			t.Errorf("up again: version %d, dirty %v, %v, %d columns", v, dirty, err, column(t))
		}
		if got := values(t); got != "1:null 2:null 3:null 4:null" {
			t.Errorf("up again: the pages read %s", got)
		}
	})
}

// TestIntegrationRouteMessageLayout runs 0062 over a database at 61 with the Default route and a Route with "Labels in
// the message" of its own. Up adds routes.message_layout, a nullable jsonb without a default, with no CHECK, and every
// existing Route reads null, so that it follows Muster's default (C-38.FR-1), its labels untouched; a layout of its own
// is stored as given; down drops the column and keeps the Routes; up again gives every Route null again.
func TestIntegrationRouteMessageLayout(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 61)
		for _, r := range []struct {
			id, name, labels string
			isDefault        bool
			position         int
		}{
			{"RT0000000000DF", "Default", "NULL", true, 0},
			{"RT0000000000NF", "infra", "'{cluster,namespace}'", false, 1},
		} {
			e.exec(t, fmt.Sprintf(`INSERT INTO routes (org_id, public_id, name, position, is_default, urgent, group_key,
				reopen_window_seconds, grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds,
				thread_batching_window_seconds, storm_threshold, language, ack_timeout_enabled,
				ack_timeout_first_interval_seconds, reminders_enabled, reminders_first_interval_seconds,
				reminders_cap_seconds, auto_unacknowledge, message_labels, created_at, updated_at)
				SELECT id, '%s', '%s', %d, %t, false, '{alertname}', 900, 900, true, '{3600}', 60, 20, 'en', true, 900,
					true, 14400, 86400, false, %s, '2026-12-01', '2026-12-01'
				FROM organizations`, r.id, r.name, r.position, r.isDefault, r.labels))
		}
		column := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
				AND table_name = 'routes' AND column_name = 'message_layout' AND data_type = 'jsonb'
				AND is_nullable = 'YES' AND column_default IS NULL`)
		}
		others := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT (SELECT count(*) FROM information_schema.columns
				WHERE table_schema = current_schema() AND column_name = 'message_layout')
				+ (SELECT count(*) FROM pg_constraint WHERE pg_get_constraintdef(oid) LIKE '%message_layout%')
				+ (SELECT count(*) FROM pg_indexes WHERE indexdef LIKE '%message_layout%')`)
		}
		read := func(t *testing.T) string {
			t.Helper()
			var out string
			if err := e.d.Pool.QueryRow(t.Context(), `SELECT string_agg(name || ':' ||
				coalesce(message_layout->>'alerts_listed', 'null') || ':' ||
				coalesce(array_to_string(message_labels, ','), 'computed'), ' ' ORDER BY id) FROM routes`).Scan(
				&out); err != nil {
				t.Fatal(err)
			}
			return out
		}
		routes := []string{"routes"}
		before := e.constraints(t, routes, "")
		if got := others(t); got != 0 {
			t.Fatalf("before 0062: %d columns, constraints or indexes name message_layout", got)
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 62 {
			t.Fatalf("after up: version %d, dirty %v, %v", v, dirty, err)
		}
		if got, all := column(t), others(t); got != 1 || all != 1 {
			t.Errorf("after up: %d columns message_layout, %d columns, constraints or indexes name it", got, all)
		}
		if got := read(t); got != "Default:null:computed infra:null:cluster,namespace" {
			t.Errorf("after up: the Routes read %s", got)
		}
		if got := e.constraints(t, routes, ""); got != before {
			t.Errorf("after up: the constraints of routes %s, before %s", got, before)
		}
		e.exec(t, `UPDATE routes SET message_layout = '{"order":["fields","text","alerts","labels"],
			"fields":[{"field":"severity"},{"field":"label","label":"cluster"}],"show_summary":true,
			"show_description":false,"show_labels":true,"show_alerts":true,"alerts_listed":3,"show_links":true}'
			WHERE name = 'infra'`)
		if got := read(t); got != "Default:null:computed infra:3:cluster,namespace" {
			t.Errorf("written after up: the Routes read %s", got)
		}
		e.step(t, -1)
		if got := others(t); got != 0 {
			t.Errorf("after down: %d columns, constraints or indexes name message_layout", got)
		}
		if got := e.count(t, `SELECT count(*) FROM routes`); got != 2 {
			t.Errorf("after down: %d Routes", got)
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 62 || column(t) != 1 {
			t.Errorf("up again: version %d, dirty %v, %v, %d columns", v, dirty, err, column(t))
		}
		if got := read(t); got != "Default:null:computed infra:null:cluster,namespace" {
			t.Errorf("up again: the Routes read %s", got)
		}
	})
}

// TestIntegrationMaintenanceWindows runs 0063 over a database at 62 with an Integration, a Route, a Team, a User and a
// Service account: up adds maintenance_windows and the Permissions maintenance:read, for every Role, and
// maintenance:write, for Admins and Responders; a window names exactly the object of its type and exactly one maker,
// ends after it starts and has an MW public_id; an object with a window is not deleted (RESTRICT). Down drops the
// table and the Permissions with a token's grants of them, keeping its other grants; up again works.
func TestIntegrationMaintenanceWindows(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 62)
		e.exec(t, `INSERT INTO integrations (org_id, public_id, name, connection_mode, static_labels,
			duplicate_window_seconds, heartbeat_enabled, heartbeat_timeout_seconds, heartbeat_state, created_at,
			updated_at)
			SELECT id, 'NT0000000000MW', 'am-prod', 'webhook_only', '{}', 45, false, 300, 'not_configured',
				'2026-11-30', '2026-11-30'
			FROM organizations`)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000MW', 'Databases', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true,
				900, false, 60, 60, false, '2026-11-30', '2026-11-30'
			FROM organizations`)
		e.exec(t, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
			SELECT id, 'TM0000000000MW', 'Payments', 'payments', '2026-11-30', '2026-11-30' FROM organizations`)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000MW', 'petr', 'Petr', 'responder', 'local', 'active', '2026-11-30', '2026-11-30'
			FROM organizations`)
		e.exec(t, `INSERT INTO service_accounts (org_id, public_id, name, role, status, created_at, updated_at)
			SELECT id, 'SA0000000000MW', 'ci', 'responder', 'active', '2026-11-30', '2026-11-30' FROM organizations`)
		table := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema()
				AND table_name = 'maintenance_windows'`)
		}
		if got := table(t); got != 0 {
			t.Fatalf("before 0063: %d tables maintenance_windows", got)
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 63 || table(t) != 1 {
			t.Fatalf("after up: version %d, dirty %v, %v, %d tables", v, dirty, err, table(t))
		}
		refusedBy := func(t *testing.T, sql, constraint string) {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), sql)
			var pe *pgconn.PgError
			if !errors.As(err, &pe) || pe.ConstraintName != constraint {
				t.Errorf("%s: refused by %v, want %s", sql, err, constraint)
			}
		}
		window := func(publicID, objectType, objects, start, end, makers string) string {
			return `INSERT INTO maintenance_windows (org_id, public_id, object_type, integration_id, route_id, team_id,
				starts_at, ends_at, created_by_user_id, created_by_service_account_id, created_at, updated_at)
				SELECT o.id, '` + publicID + `', '` + objectType + `', ` + objects + `, '` + start + `', '` + end + `', ` +
				makers + `, '2026-11-30', '2026-11-30'
				FROM organizations o, integrations i, routes r, teams t, users u, service_accounts sa`
		}
		const (
			onIntegration = "i.id, NULL, NULL"
			onRoute       = "NULL, r.id, NULL"
			onTeam        = "NULL, NULL, t.id"
			byUser        = "u.id, NULL"
			bySA          = "NULL, sa.id"
		)
		e.exec(t, window("MW0000000000T1", "team", onTeam, "2026-11-30 14:00Z", "2026-11-30 14:30Z", bySA))
		e.exec(t, window("MW0000000000R1", "route", onRoute, "2026-12-05 02:00Z", "2026-12-05 04:00Z", byUser))
		e.exec(t, window("MW0000000000N1", "integration", onIntegration, "2026-12-01 00:00Z", "2026-12-01 01:00Z",
			byUser))
		refusedBy(t, window("XX0000000000T2", "team", onTeam, "2026-11-30 14:00Z", "2026-11-30 15:00Z", byUser),
			"maintenance_windows_public_id_check")
		refusedBy(t, window("MW0000000000T2", "team", onTeam, "2026-11-30 14:00Z", "2026-11-30 14:00Z", byUser),
			"maintenance_windows_span_check")
		refusedBy(t, window("MW0000000000T2", "team", onRoute, "2026-11-30 14:00Z", "2026-11-30 15:00Z", byUser),
			"maintenance_windows_object_check")
		refusedBy(t, window("MW0000000000T2", "team", "NULL, r.id, t.id", "2026-11-30 14:00Z", "2026-11-30 15:00Z",
			byUser), "maintenance_windows_object_check")
		refusedBy(t, window("MW0000000000T2", "team", onTeam, "2026-11-30 14:00Z", "2026-11-30 15:00Z",
			"u.id, sa.id"), "maintenance_windows_created_by_check")
		refusedBy(t, window("MW0000000000T2", "team", onTeam, "2026-11-30 14:00Z", "2026-11-30 15:00Z",
			"NULL, NULL"), "maintenance_windows_created_by_check")
		refusedBy(t, window("MW0000000000T2", "rack", "NULL, NULL, NULL", "2026-11-30 14:00Z", "2026-11-30 15:00Z",
			byUser), "maintenance_windows_object_type_check")
		refusedBy(t, window("MW0000000000T1", "team", onTeam, "2026-11-30 14:00Z", "2026-11-30 15:00Z", byUser),
			"maintenance_windows_org_id_public_id_key")
		if got := e.count(t, `SELECT count(*) FROM maintenance_windows WHERE reason = '' AND NOT urgent_passes
			AND closed_at IS NULL AND released_at IS NULL AND version = 1`); got != 3 {
			t.Errorf("%d windows with the defaults, want 3", got)
		}
		refusedBy(t, `DELETE FROM teams`, "maintenance_windows_team_id_fkey")
		refusedBy(t, `DELETE FROM routes`, "maintenance_windows_route_id_fkey")
		refusedBy(t, `DELETE FROM integrations`, "maintenance_windows_integration_id_fkey")
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE tablename = 'maintenance_windows'
			AND indexname IN ('maintenance_windows_integration_idx', 'maintenance_windows_route_idx',
				'maintenance_windows_team_idx', 'maintenance_windows_ends_at_idx')`); got != 4 {
			t.Errorf("%d indexes of the objects and the ends, want 4", got)
		}
		var allocation string
		if err := e.d.Pool.QueryRow(t.Context(), `SELECT string_agg(role || ' ' || permission, ', '
			ORDER BY role, permission) FROM role_permissions WHERE permission LIKE 'maintenance:%'`).
			Scan(&allocation); err != nil {
			t.Fatal(err)
		}
		if want := "admin maintenance:read, admin maintenance:write, responder maintenance:read, " +
			"responder maintenance:write, viewer maintenance:read"; allocation != want {
			t.Errorf("the allocation of the Permissions is %q, want %q", allocation, want)
		}
		e.exec(t, `INSERT INTO api_tokens (org_id, public_id, kind, user_id, name, token_hash, created_at)
			SELECT o.id, 'PT0000000000MW', 'personal', u.id, 't', sha256('t'), '2026-11-30' FROM organizations o, users u`)
		e.exec(t, `INSERT INTO api_token_permissions (api_token_id, org_id, permission)
			SELECT id, org_id, p FROM api_tokens, unnest(ARRAY['maintenance:read', 'maintenance:write',
				'teams:read']) AS p`)
		e.step(t, -1)
		if got := e.count(t, `SELECT count(*) FROM api_token_permissions WHERE permission LIKE 'maintenance:%'`); got != 0 {
			t.Errorf("after down: a token keeps %d grants of the windows' Permissions", got)
		}
		if got := e.count(t, `SELECT count(*) FROM api_token_permissions WHERE permission = 'teams:read'`); got != 1 {
			t.Errorf("after down: the token lost its other grants: %d", got)
		}
		if got := table(t) + e.count(t, `SELECT count(*) FROM permissions WHERE name LIKE 'maintenance:%'`) +
			e.count(t, `SELECT count(*) FROM role_permissions WHERE permission LIKE 'maintenance:%'`); got != 0 {
			t.Errorf("after down: %d tables, Permissions and allocations left", got)
		}
		e.exec(t, `DELETE FROM teams`)
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 63 || table(t) != 1 {
			t.Errorf("up again: version %d, dirty %v, %v, %d tables", v, dirty, err, table(t))
		}
	})
}

// TestIntegrationMaintenanceWindowTimers runs 0064 over a database at 63 with an Alert Group and its ack timeout timer,
// windows on a Route — planned, ended and released, closed early — and a row organization_links of open_group_updates:
// up keeps the rows and adds the timer kinds maintenance_window_start and maintenance_window_end, whose subject is the
// window in timers.maintenance_window_id, one per window and kind, setting the two of the planned window as the code
// sets them and none for the others, and the work rows maintenance_window_keep_back and maintenance_window_release with
// their window, the cause of a release row and affected_count, one waiting per window, kind and cause; the CHECKs of
// the timers and the kind CHECK of open_group_updates become validated _v4 and _v10 ones, the scope and cause CHECKs
// and the foreign keys are validated, and the rows of a window cascade from it. Down deletes the timers and the work
// rows of the new kinds, keeps the others, restores the CHECKs of 0049 and 0041, validated, and drops the columns; up
// runs again and sets the timers of the window again.
func TestIntegrationMaintenanceWindowTimers(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 63)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000TM', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true, 900,
				false, 60, 60, false, '2026-11-30', '2026-11-30'
			FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000TM', 1, id, '{alertname}', '{}', sha256('g'), 't', '{}', '{}', '{}', 'firing',
				'warning', false, '2026-11-30', '2026-11-30'
			FROM routes`)
		e.exec(t, `INSERT INTO timers (org_id, alert_group_id, kind, deadline, notice_number, created_at, updated_at)
			SELECT org_id, id, 'ack_timeout', '2026-11-30 00:15', 1, '2026-11-30', '2026-11-30' FROM alert_groups`)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000TM', 'petr', 'Petr', 'responder', 'local', 'active', '2026-11-30', '2026-11-30'
			FROM organizations`)
		window := func(t *testing.T, publicID string) {
			t.Helper()
			e.exec(t, `INSERT INTO maintenance_windows (org_id, public_id, object_type, route_id, starts_at, ends_at,
				created_by_user_id, created_at, updated_at)
				SELECT r.org_id, '`+publicID+`', 'route', r.id, '2026-12-01 02:00Z', '2026-12-01 04:00Z', u.id,
					'2026-11-30', '2026-11-30'
				FROM routes r, users u`)
		}
		window(t, "MW0000000000T1")
		// Windows an earlier edge build ended and released, and closed early.
		e.exec(t, `INSERT INTO maintenance_windows (org_id, public_id, object_type, route_id, starts_at, ends_at,
			created_by_user_id, created_at, updated_at, closed_at, released_at)
			SELECT r.org_id, v.public_id, 'route', r.id, '2026-11-29 02:00Z', '2026-11-29 04:00Z', u.id, '2026-11-28',
				'2026-11-29 04:00Z', v.closed_at::timestamptz, v.released_at::timestamptz
			FROM routes r, users u, (VALUES ('MW0000000000T2', NULL, '2026-11-29 04:00Z'),
				('MW0000000000T3', '2026-11-29 04:00Z', NULL)) AS v (public_id, closed_at, released_at)`)
		e.exec(t, `INSERT INTO open_group_updates (org_id, kind, requested_at)
			SELECT id, 'organization_links', '2026-11-30' FROM organizations`)
		// backfilled lists the timers of the windows as the code sets them: no lease, no attempt.
		backfilled := func(t *testing.T) string {
			t.Helper()
			var got string
			if err := e.d.Pool.QueryRow(t.Context(), `SELECT coalesce(string_agg(w.public_id || ' ' || t.kind || ' ' ||
				to_char(t.deadline AT TIME ZONE 'UTC', 'MM-DD HH24:MI') || ' ' ||
				to_char(t.created_at AT TIME ZONE 'UTC', 'MM-DD'), ', ' ORDER BY w.public_id, t.kind), '')
				FROM timers t JOIN maintenance_windows w ON w.org_id = t.org_id AND w.id = t.maintenance_window_id
				WHERE t.lease_owner IS NULL AND t.lease_until IS NULL AND t.attempts = 0 AND t.alert_group_id IS NULL
					AND t.updated_at = t.created_at`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			return got
		}
		const theTimers = "MW0000000000T1 maintenance_window_end 12-01 04:00 11-30, " +
			"MW0000000000T1 maintenance_window_start 12-01 02:00 11-30"

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 64 {
			t.Fatalf("after up: version %d, dirty %v, %v", v, dirty, err)
		}
		if got := backfilled(t); got != theTimers {
			t.Errorf("after up: the timers of the windows of an earlier edge build %q, want %q", got, theTimers)
		}
		checks := func(t *testing.T) string {
			t.Helper()
			return e.constraints(t, []string{"timers"}, "timers_kind") + " " +
				e.constraints(t, []string{"timers"}, "timers_subject") + " " +
				e.constraints(t, []string{"open_group_updates"}, "open_group_updates_kind")
		}
		if got := checks(t); got != "timers.timers_kind_v4_check:true timers.timers_subject_v4_check:true "+
			"open_group_updates.open_group_updates_kind_v10_check:true" {
			t.Errorf("after up: the CHECKs %q", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_constraint WHERE convalidated AND conname IN (
			'timers_maintenance_window_id_fkey', 'open_group_updates_maintenance_window_id_fkey',
			'open_group_updates_maintenance_window_scope_check', 'open_group_updates_cause_check')`); got != 4 {
			t.Errorf("%d validated foreign keys and scope and cause CHECKs, want 4", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname IN ('timers_maintenance_window_key',
			'open_group_updates_maintenance_window_key')`); got != 2 {
			t.Errorf("%d unique indexes of the windows, want 2", got)
		}
		if got := e.count(t, `SELECT count(*) FROM timers WHERE maintenance_window_id IS NULL`) +
			e.count(t, `SELECT count(*) FROM open_group_updates WHERE maintenance_window_id IS NULL AND cause IS NULL
				AND affected_count = 0`); got != 2 {
			t.Errorf("after up: %d of the 2 earlier rows", got)
		}
		refusedBy := func(t *testing.T, sql, constraint string) {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), sql)
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.ConstraintName != constraint {
				t.Errorf("%s: refused by %v, want %s", sql, err, constraint)
			}
		}
		timer := func(kind, window, group string) string {
			return `INSERT INTO timers (org_id, maintenance_window_id, alert_group_id, kind, deadline, created_at,
				updated_at)
				SELECT org_id, ` + window + `, ` + group + `, '` + kind + `', '2026-12-01 02:00Z', '2026-11-30',
					'2026-11-30'
				FROM maintenance_windows WHERE public_id = 'MW0000000000T1'`
		}
		const (
			theWindow = "(SELECT id FROM maintenance_windows WHERE public_id = 'MW0000000000T1')"
			theGroup  = "(SELECT id FROM alert_groups)"
		)
		// The window's two timers are those up set.
		refusedBy(t, timer("maintenance_window_start", theWindow, "NULL"), "timers_maintenance_window_key")
		refusedBy(t, timer("maintenance_window_end", "NULL", "NULL"), "timers_subject_v4_check")
		refusedBy(t, timer("maintenance_window_end", theWindow, theGroup), "timers_subject_v4_check")
		refusedBy(t, timer("reminder", theWindow, theGroup), "timers_subject_v4_check")
		refusedBy(t, timer("maintenance_window_pause", theWindow, "NULL"), "timers_kind_v4_check")
		update := func(kind, window, cause string) string {
			return `INSERT INTO open_group_updates (org_id, kind, maintenance_window_id, cause, requested_at)
				SELECT id, '` + kind + `', ` + window + `, ` + cause + `, '2026-12-01 02:00Z' FROM organizations`
		}
		e.exec(t, update("maintenance_window_keep_back", theWindow, "NULL"))
		e.exec(t, update("maintenance_window_release", theWindow, "'window_changed'"))
		e.exec(t, update("maintenance_window_release", theWindow, "'window_ended'"))
		refusedBy(t, update("maintenance_window_keep_back", theWindow, "NULL"),
			"open_group_updates_maintenance_window_key")
		refusedBy(t, update("maintenance_window_release", theWindow, "'window_ended'"),
			"open_group_updates_maintenance_window_key")
		refusedBy(t, update("maintenance_window_release", theWindow, "NULL"), "open_group_updates_cause_check")
		refusedBy(t, update("maintenance_window_release", theWindow, "'window_gone'"), "open_group_updates_cause_check")
		refusedBy(t, update("maintenance_window_keep_back", theWindow, "'window_ended'"),
			"open_group_updates_cause_check")
		refusedBy(t, update("organization_links", "NULL", "'window_ended'"), "open_group_updates_cause_check")
		refusedBy(t, update("maintenance_window_keep_back", "NULL", "NULL"),
			"open_group_updates_maintenance_window_scope_check")
		refusedBy(t, update("organization_links", theWindow, "NULL"),
			"open_group_updates_maintenance_window_scope_check")
		refusedBy(t, update("maintenance_window_pause", theWindow, "NULL"), "open_group_updates_kind_v10_check")
		if _, err := e.d.Pool.Exec(t.Context(), update("maintenance_window_release", theWindow, "'window_ended'")+
			` ON CONFLICT (maintenance_window_id, kind, (coalesce(cause, ''))) WHERE maintenance_window_id IS NOT NULL
			DO NOTHING`); err != nil {
			t.Errorf("an insert twice with ON CONFLICT DO NOTHING: %v", err)
		}
		windowRows := `SELECT (SELECT count(*) FROM timers WHERE maintenance_window_id IS NOT NULL) +
			(SELECT count(*) FROM open_group_updates WHERE maintenance_window_id IS NOT NULL)`
		if got := e.count(t, windowRows); got != 5 {
			t.Errorf("%d rows of the window, want 2 timers and 3 work rows", got)
		}
		e.exec(t, `DELETE FROM maintenance_windows`)
		if got := e.count(t, windowRows); got != 0 {
			t.Errorf("%d rows of the deleted window left", got)
		}

		window(t, "MW0000000000T1")
		e.exec(t, timer("maintenance_window_start", theWindow, "NULL"))
		e.exec(t, update("maintenance_window_keep_back", theWindow, "NULL"))
		e.exec(t, update("maintenance_window_release", theWindow, "'window_closed'"))
		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 63 {
			t.Fatalf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if got := checks(t); got != "timers.timers_kind_v3_check:true timers.timers_subject_v3_check:true "+
			"open_group_updates.open_group_updates_kind_v9_check:true" {
			t.Errorf("after down: the CHECKs %q", got)
		}
		if got := e.count(t, `SELECT count(*) FROM timers`) + e.count(t, `SELECT count(*) FROM open_group_updates`); got !=
			2 {
			t.Errorf("after down: %d rows, want the ack timeout and the row organization_links", got)
		}
		if got := e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
			AND (table_name, column_name) IN (('timers', 'maintenance_window_id'),
				('open_group_updates', 'maintenance_window_id'), ('open_group_updates', 'cause'),
				('open_group_updates', 'affected_count'))`) + e.count(t, `SELECT count(*) FROM pg_indexes
			WHERE indexname IN ('timers_maintenance_window_key', 'open_group_updates_maintenance_window_key')`) +
			e.count(t, `SELECT count(*) FROM pg_constraint WHERE conname IN ('open_group_updates_cause_check',
				'open_group_updates_maintenance_window_scope_check')`); got != 0 {
			t.Errorf("after down: %d columns, indexes and CHECKs of the windows left", got)
		}

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 64 {
			t.Errorf("up again: version %d, dirty %v, %v", v, dirty, err)
		}
		if got := backfilled(t); got != theTimers {
			t.Errorf("up again: the timers of the window %q, want %q", got, theTimers)
		}
	})
}

// TestIntegrationAlertGroupsKeptBack runs 0065 over a database at 64 with an Alert Group, its created entry, a window
// on its Route and a webhook Destination: up keeps them and adds alert_groups.kept_back, false for the existing Alert
// Group, alert_group_maintenance_windows, whose rows cascade from the Alert Group and from the window, the partial
// index alert_groups_kept_back_idx, and the Timeline's maintenance_window_id and cause; the CHECKs of the Timeline's
// events become validated _v5 and _v4 ones that take maintenance_started and maintenance_ended of the kind system with
// the system entry of the same name only, and webhook_events_event_v5_check takes the two events. Down deletes the
// entries and outgoing webhook events of the two, keeps the others, restores the CHECKs of 0034 and 0032, validated,
// and drops the rest; up runs again.
func TestIntegrationAlertGroupsKeptBack(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 64)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000KB', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true, 900,
				false, 60, 60, false, '2026-11-30', '2026-11-30'
			FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000KB', 1, id, '{alertname}', '{}', sha256('g'), 't', '{}', '{}', '{}', 'firing',
				'warning', false, '2026-11-30', '2026-11-30'
			FROM routes`)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000KB', 'petr', 'Petr', 'responder', 'local', 'active', '2026-11-30', '2026-11-30'
			FROM organizations`)
		e.exec(t, `INSERT INTO maintenance_windows (org_id, public_id, object_type, route_id, starts_at, ends_at,
			created_by_user_id, created_at, updated_at)
			SELECT r.org_id, 'MW0000000000KB', 'route', r.id, '2026-11-30 02:00Z', '2026-11-30 04:00Z', u.id,
				'2026-11-30', '2026-11-30'
			FROM routes r, users u`)
		e.exec(t, `CREATE TABLE timeline_entries_p202611 PARTITION OF timeline_entries
			FOR VALUES FROM ('2026-11-01 00:00:00+00') TO ('2026-12-01 00:00:00+00')`)
		entry := func(publicID, kind, event, system string) string {
			return `INSERT INTO timeline_entries (org_id, public_id, alert_group_id, at, kind, event, event_seq,
				system_event, loudness, actor_kind, transport)
				SELECT org_id, '` + publicID + `', id, '2026-11-30 12:00:00+00', '` + kind + `', ` + event + `, 1, ` +
				system + `, 'quiet', 'system', 'system' FROM alert_groups`
		}
		e.exec(t, entry("TE0000000000K1", "status", "'created'", "NULL"))
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
			signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
			limiter_per_seconds, health, created_at, updated_at)
			SELECT id, 'DS0000000000KB', 'webhook', 'hook', 'events', '{}', '\x00', 'k1', '2026-11-30', '{}', 1, 1,
				'healthy', '2026-11-30', '2026-11-30'
			FROM organizations`)

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 65 {
			t.Fatalf("after up: version %d, dirty %v, %v", v, dirty, err)
		}
		if got := e.count(t, `SELECT count(*) FROM alert_groups WHERE NOT kept_back`); got != 1 {
			t.Errorf("after up: %d alert groups not kept back, want 1", got)
		}
		checks := func(t *testing.T) string {
			t.Helper()
			return e.constraints(t, []string{"timeline_entries"}, "timeline_entries_event") + " " +
				e.constraints(t, []string{"timeline_entries"}, "timeline_entries_system") + " " +
				e.constraints(t, []string{"webhook_events"}, "webhook_events_event")
		}
		if got := checks(t); got != "timeline_entries.timeline_entries_event_kind_v5_check:true "+
			"timeline_entries.timeline_entries_event_v5_check:true "+
			"timeline_entries.timeline_entries_system_event_v4_check:true "+
			"timeline_entries.timeline_entries_system_v4_check:true webhook_events.webhook_events_event_v5_check:true" {
			t.Errorf("after up: the CHECKs %q", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname = 'alert_groups_kept_back_idx'
			AND indexdef LIKE '%(org_id, route_id, id) WHERE (kept_back AND (status <> ''resolved''::text))'`); got != 1 {
			t.Errorf("%d partial indexes of the kept-back open alert groups by route", got)
		}
		refusedBy := func(t *testing.T, sql, constraint string) {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), sql)
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.ConstraintName != constraint {
				t.Errorf("%s: refused by %v, want %s", sql, err, constraint)
			}
		}
		e.exec(t, entry("TE0000000000K2", "system", "'maintenance_started'", "'maintenance_started'"))
		e.exec(t, entry("TE0000000000K3", "system", "'maintenance_ended'", "'maintenance_ended'"))
		e.exec(t, `UPDATE timeline_entries SET maintenance_window_id = 9, cause = 'window_ended'
			WHERE public_id = 'TE0000000000K3'`)
		refusedBy(t, entry("TE0000000000K4", "status", "'maintenance_started'", "NULL"),
			"timeline_entries_event_kind_v5_check")
		refusedBy(t, entry("TE0000000000K5", "system", "'maintenance_ended'", "'maintenance_started'"),
			"timeline_entries_system_v4_check")
		// An unknown event fails the pairs of event and kind first, which list every event by name.
		refusedBy(t, entry("TE0000000000K6", "system", "'maintenance_paused'", "'maintenance_paused'"),
			"timeline_entries_event_kind_v5_check")
		refusedBy(t, `INSERT INTO timeline_entries (org_id, public_id, alert_group_id, at, kind, system_event,
			actor_kind, transport)
			SELECT org_id, 'TE0000000000K7', id, '2026-11-30 12:00:00+00', 'system', 'maintenance_paused', 'system',
				'system' FROM alert_groups`, "timeline_entries_system_event_v4_check")
		webhook := func(event, id string, sequence int) string {
			return `INSERT INTO webhook_events (org_id, destination_id, alert_group_id, sequence, webhook_id, event,
				notify, occurred_at, body, state, next_attempt_at, created_at)
				SELECT g.org_id, d.id, g.id, ` + strconv.Itoa(sequence) + `, '` + id + `', '` + event + `', false,
					'2026-11-30', '{}', 'pending', '2026-11-30', '2026-11-30'
				FROM alert_groups g, destinations d`
		}
		e.exec(t, webhook("maintenance_started", "wh-1", 1))
		e.exec(t, webhook("created", "wh-2", 2))
		refusedBy(t, webhook("maintenance_paused", "wh-3", 3), "webhook_events_event_v5_check")
		e.exec(t, `INSERT INTO alert_group_maintenance_windows (org_id, alert_group_id, maintenance_window_id)
			SELECT g.org_id, g.id, w.id FROM alert_groups g, maintenance_windows w`)
		e.exec(t, `DELETE FROM maintenance_windows`)
		if got := e.count(t, `SELECT count(*) FROM alert_group_maintenance_windows`); got != 0 {
			t.Errorf("%d rows of a deleted window left", got)
		}

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 64 {
			t.Fatalf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if got := checks(t); got != "timeline_entries.timeline_entries_event_kind_v4_check:true "+
			"timeline_entries.timeline_entries_event_v4_check:true "+
			"timeline_entries.timeline_entries_system_event_v3_check:true "+
			"timeline_entries.timeline_entries_system_v3_check:true webhook_events.webhook_events_event_v4_check:true" {
			t.Errorf("after down: the CHECKs %q", got)
		}
		if got := e.count(t, `SELECT count(*) FROM timeline_entries`) +
			e.count(t, `SELECT count(*) FROM webhook_events`); got != 2 {
			t.Errorf("after down: %d entries and events, want created's", got)
		}
		if got := e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
			AND (table_name, column_name) IN (('alert_groups', 'kept_back'), ('timeline_entries', 'cause'),
				('timeline_entries', 'maintenance_window_id'))`) + e.count(t, `SELECT count(*) FROM pg_tables
			WHERE tablename = 'alert_group_maintenance_windows'`) + e.count(t, `SELECT count(*) FROM pg_indexes
			WHERE indexname = 'alert_groups_kept_back_idx'`); got != 0 {
			t.Errorf("after down: %d columns, tables and indexes of kept back left", got)
		}

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 65 {
			t.Errorf("up again: version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// TestIntegrationDeliveriesHeldByMaintenance runs 0066 over a database at 65 with a pending delivery: up keeps it with
// held_by_maintenance false, and deliveries_due_v3_idx, which orders the pending deliveries that no Maintenance window
// holds as deliveries_due_v2_idx did, replaces it, so that the condition of the claims of due deliveries finds a
// held delivery no more. Down makes the held delivery, due at 'infinity', due again at its last change, restores
// deliveries_due_v2_idx and drops the column and the new index, keeping the delivery; up runs again.
func TestIntegrationDeliveriesHeldByMaintenance(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 65)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000HM', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', false, 60,
				false, 60, 60, false, '2026-12-01', '2026-12-01'
			FROM organizations`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
			signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
			limiter_per_seconds, health, created_at, updated_at)
			SELECT id, 'DS0000000000HM', 'webhook', 'hook', 'events', '{}', '\x00', 'k1', '2026-12-01', '{}', 1, 1,
				'healthy', '2026-12-01', '2026-12-01'
			FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000HM', 1, id, '{alertname}', '{}', sha256('hm'), 't', '{}', '{}', '{}',
				'firing', 'warning', false, '2026-12-01', '2026-12-01'
			FROM routes`)
		e.exec(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, urgent, next_attempt_at,
			created_at, updated_at)
			SELECT g.org_id, d.id, g.id, 'pending', false, '2026-12-01', '2026-12-01', '2026-12-01'
			FROM alert_groups g, destinations d`)
		const columns = "(org_id, urgent DESC, configuration_only, next_attempt_at)"
		index := func(t *testing.T, name, predicate string) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM pg_indexes WHERE tablename = 'deliveries' AND indexname = '`+name+
				`' AND indexdef LIKE '%`+columns+` WHERE `+predicate+`'`)
		}
		const v2, v3 = "(state = ''pending''::text)", "((state = ''pending''::text) AND (NOT held_by_maintenance))"

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 66 {
			t.Fatalf("after up: version %d, dirty %v, %v", v, dirty, err)
		}
		if got := e.count(t, `SELECT count(*) FROM deliveries WHERE NOT held_by_maintenance`); got != 1 {
			t.Errorf("the existing delivery: %d with held_by_maintenance false", got)
		}
		if got := index(t, "deliveries_due_v3_idx", v3); got != 1 {
			t.Errorf("deliveries_due_v3_idx: %d", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname = 'deliveries_due_v2_idx'`); got != 0 {
			t.Errorf("deliveries_due_v2_idx after up: %d", got)
		}
		claim := `SELECT count(*) FROM deliveries x WHERE x.state = 'pending' AND NOT x.held_by_maintenance
			AND x.urgent = false AND x.configuration_only = false AND x.next_attempt_at <= '2026-12-02'`
		if got := e.count(t, claim); got != 1 {
			t.Errorf("the claim finds %d deliveries, want 1", got)
		}
		e.exec(t, `UPDATE deliveries SET held_by_maintenance = true, next_attempt_at = 'infinity'`)
		if got := e.count(t, claim); got != 0 {
			t.Errorf("the claim finds %d held deliveries", got)
		}

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 65 {
			t.Fatalf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		// The held delivery, due at 'infinity' while held, is due again at its last change.
		if got := e.count(t, `SELECT count(*) FROM deliveries WHERE next_attempt_at = '2026-12-01'`); got != 1 {
			t.Errorf("after down: %d deliveries due at their last change, want 1", got)
		}
		if got := index(t, "deliveries_due_v2_idx", v2); got != 1 {
			t.Errorf("deliveries_due_v2_idx after down: %d", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE indexname = 'deliveries_due_v3_idx'`) +
			e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
				AND table_name = 'deliveries' AND column_name = 'held_by_maintenance'`); got != 0 {
			t.Errorf("after down: %d of the index and the column left", got)
		}
		if got := e.count(t, `SELECT count(*) FROM deliveries`); got != 1 {
			t.Errorf("after down: %d deliveries", got)
		}

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 66 || index(t, "deliveries_due_v3_idx", v3) != 1 {
			t.Errorf("up again: version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// TestIntegrationDeliveriesMaintenanceRelease runs 0067 over a database at 66 with an Alert Group, a delivery and a
// Thread reply: up keeps them, with published_after_maintenance_at and withheld_reason null and created_kept_back
// false, replaces thread_replies_event_v2_check by thread_replies_event_v3_check, validated, which takes a reply of
// maintenance_ended, and adds deliveries_withheld_reason_check, validated, which takes resolved_in_maintenance and null
// and refuses any other reason. Down deletes the replies of maintenance_ended, keeps the others, restores
// thread_replies_event_v2_check, validated, and drops the columns and the CHECKs of 0067; up runs again.
func TestIntegrationDeliveriesMaintenanceRelease(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, 66)
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000MR', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', false, 60,
				false, 60, 60, false, '2026-12-01', '2026-12-01'
			FROM organizations`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
			signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
			limiter_per_seconds, health, created_at, updated_at)
			SELECT id, 'DS0000000000MR', 'webhook', 'hook', 'events', '{}', '\x00', 'k1', '2026-12-01', '{}', 1, 1,
				'healthy', '2026-12-01', '2026-12-01'
			FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000MR', 1, id, '{alertname}', '{}', sha256('mr'), 't', '{}', '{}', '{}',
				'firing', 'warning', false, '2026-12-01', '2026-12-01'
			FROM routes`)
		e.exec(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, urgent, next_attempt_at,
			created_at, updated_at)
			SELECT g.org_id, d.id, g.id, 'pending', false, '2026-12-01', '2026-12-01', '2026-12-01'
			FROM alert_groups g, destinations d`)
		reply := func(event string) string {
			return `INSERT INTO thread_replies (org_id, delivery_id, alert_group_id, destination_id, event, event_seqs,
				loudness, mentions, state, next_attempt_at, created_at)
				SELECT org_id, id, alert_group_id, destination_id, '` + event + `', '{2}', 'loud', '{new_alert_group}',
					'pending', '2026-12-01', '2026-12-01'
				FROM deliveries`
		}
		e.exec(t, reply("reopened"))
		refused := func(t *testing.T, sql string) bool {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), sql)
			return err != nil && strings.Contains(err.Error(), "violates check constraint")
		}
		if !refused(t, reply("maintenance_ended")) {
			t.Error("a reply of maintenance_ended is taken before 0067")
		}

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 67 {
			t.Fatalf("after up: version %d, dirty %v, %v", v, dirty, err)
		}
		if got := e.constraints(t, []string{"deliveries", "thread_replies"}, "deliveries_withheld") + " " +
			e.constraints(t, []string{"deliveries", "thread_replies"}, "thread_replies_event"); got !=
			"deliveries.deliveries_withheld_reason_check:true thread_replies.thread_replies_event_v3_check:true" {
			t.Errorf("after up: %s", got)
		}
		if got := e.count(t, `SELECT count(*) FROM deliveries
			WHERE published_after_maintenance_at IS NULL AND withheld_reason IS NULL`); got != 1 {
			t.Errorf("the existing delivery: %d with the new columns null", got)
		}
		if got := e.count(t, `SELECT count(*) FROM alert_groups WHERE NOT created_kept_back`); got != 1 {
			t.Errorf("the existing alert group: %d not created kept back", got)
		}
		e.exec(t, `UPDATE alert_groups SET created_kept_back = true`)
		e.exec(t, reply("maintenance_ended"))
		e.exec(t, `UPDATE deliveries SET state = 'withheld', withheld_reason = 'resolved_in_maintenance',
			published_after_maintenance_at = '-infinity'`)
		if !refused(t, `UPDATE deliveries SET withheld_reason = 'storm'`) {
			t.Error("deliveries_withheld_reason_check takes another reason")
		}
		if !refused(t, reply("maintenance_started")) {
			t.Error("thread_replies_event_v3_check takes maintenance_started")
		}

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 66 {
			t.Fatalf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if got := e.count(t, `SELECT count(*) FROM thread_replies WHERE event = 'maintenance_ended'`); got != 0 {
			t.Errorf("after down: %d replies of maintenance_ended", got)
		}
		if got := e.count(t, `SELECT count(*) FROM thread_replies WHERE event = 'reopened'`); got != 1 {
			t.Errorf("after down: %d other replies, want 1", got)
		}
		if got := e.constraints(t, []string{"deliveries", "thread_replies"}, "thread_replies_event") +
			e.constraints(t, []string{"deliveries", "thread_replies"}, "deliveries_withheld"); got !=
			"thread_replies.thread_replies_event_v2_check:true" {
			t.Errorf("after down: %s", got)
		}
		left := e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
			AND ((table_name = 'deliveries' AND column_name IN ('published_after_maintenance_at', 'withheld_reason'))
				OR (table_name = 'alert_groups' AND column_name = 'created_kept_back'))`)
		if left != 0 {
			t.Errorf("after down: %d of the columns left", left)
		}
		if !refused(t, reply("maintenance_ended")) {
			t.Error("a reply of maintenance_ended is taken after down")
		}

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 67 {
			t.Errorf("up again: version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// destinationTestRunsVersion is the migration that adds destination_test_runs.
const destinationTestRunsVersion = 68

// versionBefore is the embedded migration right before version v, so that a test of v starts from it whatever the
// numbers of the migrations before it.
func versionBefore(t *testing.T, v uint) uint {
	t.Helper()
	var out uint
	for _, n := range embeddedVersions(t) {
		if n < v {
			out = n
		}
	}
	if out == 0 {
		t.Fatalf("no migration before %d", v)
	}
	return out
}

// TestIntegrationDestinationTestRuns runs 0068: up adds the empty destination_test_runs with its CHECKs — the DT
// public_id, the Severity level, the steps made, one creator — and its two indexes; a run cascades with its
// Destination's row; down drops the table; up again works.
func TestIntegrationDestinationTestRuns(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, destinationTestRunsVersion))
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url, bot_token_ciphertext,
			bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at, updated_at)
			SELECT id, 'CN0000000000M1', 'mattermost', 'mm', 'http://mm', '\x00', 'k1', '2026-12-01', 1, 1,
				'2026-12-01', '2026-12-01'
			FROM organizations`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, connection_id, mattermost_team_id,
			mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
			SELECT org_id, 'DS0000000000M1', 'mattermost', 'mm', id, 'team', 'alerts', '{}', 1, 1, 'healthy',
				'2026-12-01', '2026-12-01'
			FROM connections`)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000A1', 'anna', 'Anna', 'admin', 'local', 'active', '2026-12-01', '2026-12-01'
			FROM organizations`)
		e.exec(t, `INSERT INTO service_accounts (org_id, public_id, name, role, status, created_at, updated_at)
			SELECT id, 'SA0000000000A1', 'ci', 'admin', 'active', '2026-12-01', '2026-12-01' FROM organizations`)
		tables := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM pg_tables WHERE schemaname = current_schema()
				AND tablename = 'destination_test_runs'`)
		}
		indexes := func(t *testing.T) string {
			t.Helper()
			var out string
			if err := e.d.Pool.QueryRow(t.Context(), `SELECT coalesce(string_agg(indexname, ' ' ORDER BY indexname), '')
				FROM pg_indexes WHERE tablename = 'destination_test_runs' AND indexname LIKE '%_idx'`).Scan(
				&out); err != nil {
				t.Fatal(err)
			}
			return out
		}
		run := func(publicID, creator, severity string, step int) string {
			return `INSERT INTO destination_test_runs (org_id, public_id, destination_id, ` + creator + `, source,
				severity_level, step_number, created_at, last_step_at)
				SELECT d.org_id, '` + publicID + `', d.id, x.id, '{"kind":"example"}', '` + severity + `', ` +
				strconv.Itoa(step) + `, '2026-12-01', '2026-12-01'
				FROM destinations d, ` + map[string]string{"created_by_user_id": "users",
				"created_by_service_account_id": "service_accounts"}[creator] + ` x`
		}
		if got := tables(t); got != 0 {
			t.Fatalf("before 0068: %d tables destination_test_runs", got)
		}
		e.step(t, 1)
		if got, idx := tables(t), indexes(t); got != 1 ||
			idx != "destination_test_runs_destination_idx destination_test_runs_last_step_idx" {
			t.Errorf("after up: %d tables, indexes %q", got, idx)
		}
		e.exec(t, run("DT0000000000A1", "created_by_user_id", "critical", 0))
		e.exec(t, run("DT0000000000A2", "created_by_service_account_id", "info", 8))
		if got := e.count(t, `SELECT count(*) FROM destination_test_runs WHERE results = '[]'
			AND message_ref IS NULL`); got != 2 {
			t.Errorf("after up: %d runs with no results and no message_ref", got)
		}
		for name, sql := range map[string]string{
			"a public_id of another prefix": run("DS0000000000A3", "created_by_user_id", "critical", 0),
			"an unknown Severity level":     run("DT0000000000A3", "created_by_user_id", "urgent", 0),
			"a ninth step":                  run("DT0000000000A3", "created_by_user_id", "critical", 9),
			"no creator": `INSERT INTO destination_test_runs (org_id, public_id, destination_id, source,
				severity_level, created_at, last_step_at)
				SELECT org_id, 'DT0000000000A3', id, '{}', 'info', '2026-12-01', '2026-12-01' FROM destinations`,
			"two creators": `INSERT INTO destination_test_runs (org_id, public_id, destination_id, created_by_user_id,
				created_by_service_account_id, source, severity_level, created_at, last_step_at)
				SELECT d.org_id, 'DT0000000000A3', d.id, u.id, a.id, '{}', 'info', '2026-12-01', '2026-12-01'
				FROM destinations d, users u, service_accounts a`,
			"a public_id used twice": run("DT0000000000A1", "created_by_user_id", "critical", 0),
		} {
			if _, err := e.d.Pool.Exec(t.Context(), sql); err == nil {
				t.Errorf("after up: %s was written", name)
			}
		}
		e.exec(t, `DELETE FROM destinations`)
		if got := e.count(t, `SELECT count(*) FROM destination_test_runs`); got != 0 {
			t.Errorf("after the destination's row went: %d runs", got)
		}
		e.step(t, -1)
		if got := tables(t); got != 0 {
			t.Errorf("after down: %d tables destination_test_runs", got)
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != destinationTestRunsVersion || tables(t) != 1 {
			t.Errorf("up again: version %d, dirty %v, %v, %d tables", v, dirty, err, tables(t))
		}
	})
}

// destinationTestPressesVersion is the migration that adds destination_test_presses.
const destinationTestPressesVersion = 69

// TestIntegrationDestinationTestPresses runs 0069: up adds the empty destination_test_presses with its CHECKs — a step
// of a run, an action, a person — and its index; a press goes with its run, and with it with its Destination's row;
// down drops the table and leaves the runs; up again works.
func TestIntegrationDestinationTestPresses(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, destinationTestPressesVersion))
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url, bot_token_ciphertext,
			bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at, updated_at)
			SELECT id, 'CN0000000000M1', 'mattermost', 'mm', 'http://mm', '\x00', 'k1', '2026-12-01', 1, 1,
				'2026-12-01', '2026-12-01'
			FROM organizations`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, connection_id, mattermost_team_id,
			mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
			SELECT org_id, 'DS0000000000M1', 'mattermost', 'mm', id, 'team', 'alerts', '{}', 1, 1, 'healthy',
				'2026-12-01', '2026-12-01'
			FROM connections`)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000A1', 'anna', 'Anna', 'admin', 'local', 'active', '2026-12-01', '2026-12-01'
			FROM organizations`)
		for _, id := range []string{"DT0000000000A1", "DT0000000000A2"} {
			e.exec(t, `INSERT INTO destination_test_runs (org_id, public_id, destination_id, created_by_user_id,
				source, severity_level, step_number, message_ref, created_at, last_step_at)
				SELECT d.org_id, '`+id+`', d.id, u.id, '{"kind":"example"}', 'critical', 1, 'post-`+id+`',
					'2026-12-01', '2026-12-01'
				FROM destinations d, users u`)
		}
		tables := func(t *testing.T) int {
			t.Helper()
			return e.count(t, `SELECT count(*) FROM pg_tables WHERE schemaname = current_schema()
				AND tablename = 'destination_test_presses'`)
		}
		press := func(run, step, action, person, user string) string {
			return `INSERT INTO destination_test_presses (org_id, run_id, step, action, person, user_id, pressed_at)
				SELECT r.org_id, r.id, '` + step + `', '` + action + `', '` + person + `', ` + user + `, '2026-12-01'
				FROM destination_test_runs r WHERE r.public_id = '` + run + `'`
		}
		if got := tables(t); got != 0 {
			t.Fatalf("before 0069: %d tables destination_test_presses", got)
		}
		e.step(t, 1)
		if got := tables(t); got != 1 || e.count(t, `SELECT count(*) FROM pg_indexes
			WHERE tablename = 'destination_test_presses' AND indexname = 'destination_test_presses_run_idx'`) != 1 {
			t.Errorf("after up: %d tables, without the index of the runs", got)
		}
		e.exec(t, press("DT0000000000A1", "created", "acknowledge", "muster-bot", "NULL"))
		e.exec(t, press("DT0000000000A1", "reminder", "still_on_it", "anna", "(SELECT id FROM users)"))
		e.exec(t, press("DT0000000000A2", "created", "resolve", "ivan", "NULL"))
		for name, sql := range map[string]string{
			"an unknown step": press("DT0000000000A1", "escalate", "acknowledge", "ivan", "NULL"),
			"an empty action": press("DT0000000000A1", "created", "", "ivan", "NULL"),
			"an empty person": press("DT0000000000A1", "created", "acknowledge", "", "NULL"),
			"an unknown User": press("DT0000000000A1", "created", "acknowledge", "ivan", "-1"),
			"no run": `INSERT INTO destination_test_presses (org_id, run_id, step, action, person, pressed_at)
				SELECT id, -1, 'created', 'acknowledge', 'ivan', '2026-12-01' FROM organizations`,
		} {
			if _, err := e.d.Pool.Exec(t.Context(), sql); err == nil {
				t.Errorf("after up: %s was written", name)
			}
		}
		e.exec(t, `DELETE FROM destination_test_runs WHERE public_id = 'DT0000000000A1'`)
		if got := e.count(t, `SELECT count(*) FROM destination_test_presses`); got != 1 {
			t.Errorf("after a run went: %d presses, want the other run's 1", got)
		}
		e.exec(t, `DELETE FROM destinations`)
		if got := e.count(t, `SELECT count(*) FROM destination_test_presses`); got != 0 {
			t.Errorf("after the destination's row went: %d presses", got)
		}
		e.step(t, -1)
		if got := tables(t); got != 0 || e.count(t, `SELECT count(*) FROM pg_tables
			WHERE schemaname = current_schema() AND tablename = 'destination_test_runs'`) != 1 {
			t.Errorf("after down: %d tables destination_test_presses, or the runs went", got)
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != destinationTestPressesVersion || tables(t) != 1 {
			t.Errorf("up again: version %d, dirty %v, %v, %d tables", v, dirty, err, tables(t))
		}
	})
}

// TestIntegrationAlertGroupAttachments runs 0070 over a database at 69 with three Alert Groups, a delivery, a Timeline
// entry, an outgoing webhook event and a Thread reply: up keeps them with attached_to_id, resolved_with_id,
// other_alert_group_id, caused_by_user_id and caused_by_service_account_id null, adds the validated foreign keys, SET
// NULL when the main Alert Group is deleted, and
// alert_groups_attached_to_check, which refuses an Alert Group attached to itself, the two partial indexes, and the
// Permission alert-groups:attach for Admins and Responders only; the CHECKs of the Timeline become validated _v6 and _v5
// ones that take attached, status_followed and detached of the kind status and alert_group_attached and
// alert_group_detached of the kind system with the system entry of the same name only, webhook_events_event_v6_check
// takes the five events and thread_replies_event_v4_check attached and detached only. Down deletes the entries, events
// and replies of the five and the Permission with its grants to tokens, keeps the others, restores the CHECKs of 0065
// and 0067, validated, and drops the rest; up runs again.
func TestIntegrationAlertGroupAttachments(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, 70))
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000AT', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', false, 60,
				false, 60, 60, false, '2026-12-09', '2026-12-09'
			FROM organizations`)
		for _, n := range []string{"1", "2", "3"} {
			e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels,
				group_key_values, group_key_sha256, title, common_labels, common_annotations, integration_ids, status,
				severity_level, urgent, created_at, last_changed_at)
				SELECT org_id, 'AG0000000000A`+n+`', `+n+`, id, '{alertname}', '{}', sha256('`+n+`'), 't', '{}', '{}',
					'{}', 'firing', 'warning', false, '2026-12-09', '2026-12-09'
				FROM routes`)
		}
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000AT', 'ivan', 'Ivan', 'responder', 'local', 'active', '2026-12-09', '2026-12-09'
			FROM organizations`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
			signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
			limiter_per_seconds, health, created_at, updated_at)
			SELECT id, 'DS0000000000AT', 'webhook', 'hook', 'events', '{}', '\x00', 'k1', '2026-12-09', '{}', 1, 1,
				'healthy', '2026-12-09', '2026-12-09'
			FROM organizations`)
		e.exec(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, urgent, next_attempt_at,
			created_at, updated_at)
			SELECT g.org_id, d.id, g.id, 'pending', false, '2026-12-09', '2026-12-09', '2026-12-09'
			FROM alert_groups g, destinations d WHERE g.number = 1`)
		e.exec(t, `CREATE TABLE timeline_entries_p202612 PARTITION OF timeline_entries
			FOR VALUES FROM ('2026-12-01 00:00:00+00') TO ('2027-01-01 00:00:00+00')`)
		entry := func(publicID, kind, event, system string) string {
			return `INSERT INTO timeline_entries (org_id, public_id, alert_group_id, at, kind, event, event_seq,
				system_event, loudness, actor_kind, transport, other_alert_group_id)
				SELECT org_id, '` + publicID + `', id, '2026-12-09 12:00:00+00', '` + kind + `', ` + event + `, 1, ` +
				system + `, 'quiet', 'system', 'system', id FROM alert_groups WHERE number = 1`
		}
		e.exec(t, `INSERT INTO timeline_entries (org_id, public_id, alert_group_id, at, kind, event, event_seq,
			loudness, actor_kind, transport)
			SELECT org_id, 'TE0000000000A0', id, '2026-12-09 12:00:00+00', 'status', 'created', 1, 'loud', 'system',
				'system' FROM alert_groups WHERE number = 1`)
		webhook := func(event, id string, sequence int) string {
			return `INSERT INTO webhook_events (org_id, destination_id, alert_group_id, sequence, webhook_id, event,
				notify, occurred_at, body, state, next_attempt_at, created_at)
				SELECT g.org_id, d.id, g.id, ` + strconv.Itoa(sequence) + `, '` + id + `', '` + event + `', false,
					'2026-12-09', '{}', 'pending', '2026-12-09', '2026-12-09'
				FROM alert_groups g, destinations d WHERE g.number = 1`
		}
		e.exec(t, webhook("created", "wh-1", 1))
		reply := func(event string) string {
			return `INSERT INTO thread_replies (org_id, delivery_id, alert_group_id, destination_id, event, event_seqs,
				loudness, mentions, state, next_attempt_at, created_at)
				SELECT org_id, id, alert_group_id, destination_id, '` + event + `', '{2}', 'quiet', '{}', 'pending',
					'2026-12-09', '2026-12-09'
				FROM deliveries`
		}
		e.exec(t, reply("reopened"))
		refusedBy := func(t *testing.T, sql, constraint string) {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), sql)
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.ConstraintName != constraint {
				t.Errorf("%s: refused by %v, want %s", sql, err, constraint)
			}
		}
		refusedBy(t, `INSERT INTO timeline_entries (org_id, public_id, alert_group_id, at, kind, event, event_seq,
			loudness, actor_kind, transport)
			SELECT org_id, 'TE0000000000A9', id, '2026-12-09 12:00:00+00', 'status', 'attached', 2, 'quiet', 'system',
				'system' FROM alert_groups WHERE number = 1`, "timeline_entries_event_kind_v5_check")

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 70 {
			t.Fatalf("after up: version %d, dirty %v, %v", v, dirty, err)
		}
		if got := e.count(t, `SELECT count(*) FROM alert_groups
			WHERE attached_to_id IS NULL AND resolved_with_id IS NULL`) + e.count(t, `SELECT count(*)
			FROM timeline_entries WHERE other_alert_group_id IS NULL AND caused_by_user_id IS NULL
				AND caused_by_service_account_id IS NULL`); got != 4 {
			t.Errorf("after up: %d alert groups and entries with the new columns null, want 4", got)
		}
		checks := func(t *testing.T) string {
			t.Helper()
			return e.constraints(t, []string{"alert_groups"}, "alert_groups_attached_to") + " " +
				e.constraints(t, []string{"alert_groups"}, "alert_groups_resolved_with") + " " +
				e.constraints(t, []string{"timeline_entries"}, "timeline_entries_event") + " " +
				e.constraints(t, []string{"timeline_entries"}, "timeline_entries_system") + " " +
				e.constraints(t, []string{"webhook_events"}, "webhook_events_event") + " " +
				e.constraints(t, []string{"thread_replies"}, "thread_replies_event")
		}
		if got := checks(t); got != "alert_groups.alert_groups_attached_to_check:true "+
			"alert_groups.alert_groups_attached_to_id_fkey:true alert_groups.alert_groups_resolved_with_id_fkey:true "+
			"timeline_entries.timeline_entries_event_kind_v6_check:true "+
			"timeline_entries.timeline_entries_event_v6_check:true "+
			"timeline_entries.timeline_entries_system_event_v5_check:true "+
			"timeline_entries.timeline_entries_system_v5_check:true webhook_events.webhook_events_event_v6_check:true "+
			"thread_replies.thread_replies_event_v4_check:true" {
			t.Errorf("after up: the CHECKs %q", got)
		}
		if got := e.count(t, `SELECT count(*) FROM pg_indexes WHERE (indexname = 'alert_groups_attached_to_idx'
				AND indexdef LIKE '%(org_id, attached_to_id) WHERE (attached_to_id IS NOT NULL)')
			OR (indexname = 'alert_groups_resolved_with_idx'
				AND indexdef LIKE '%(resolved_with_id) WHERE (resolved_with_id IS NOT NULL)')`); got != 2 {
			t.Errorf("%d partial indexes of the attached and resolved-with alert groups, want 2", got)
		}
		var allocation string
		if err := e.d.Pool.QueryRow(t.Context(), `SELECT string_agg(role || ' ' || permission, ', '
			ORDER BY role, permission) FROM role_permissions WHERE permission = 'alert-groups:attach'`).
			Scan(&allocation); err != nil {
			t.Fatal(err)
		}
		if want := "admin alert-groups:attach, responder alert-groups:attach"; allocation != want {
			t.Errorf("the allocation of the Permission is %q, want %q", allocation, want)
		}

		refusedBy(t, `UPDATE alert_groups SET attached_to_id = id WHERE number = 2`, "alert_groups_attached_to_check")
		refusedBy(t, `UPDATE alert_groups SET attached_to_id = 999999 WHERE number = 2`,
			"alert_groups_attached_to_id_fkey")
		e.exec(t, `UPDATE alert_groups a SET attached_to_id = m.id, resolved_with_id = m.id
			FROM alert_groups m WHERE a.number = 2 AND m.number = 3`)
		e.exec(t, `DELETE FROM alert_groups WHERE number = 3`)
		if got := e.count(t, `SELECT count(*) FROM alert_groups
			WHERE number = 2 AND attached_to_id IS NULL AND resolved_with_id IS NULL`); got != 1 {
			t.Error("the deletion of the main alert group left its id on the attached one")
		}
		e.exec(t, `UPDATE alert_groups a SET attached_to_id = m.id FROM alert_groups m WHERE a.number = 2 AND m.number = 1`)
		e.exec(t, entry("TE0000000000A1", "status", "'attached'", "NULL"))
		e.exec(t, entry("TE0000000000A2", "status", "'status_followed'", "NULL"))
		e.exec(t, entry("TE0000000000A3", "status", "'detached'", "NULL"))
		e.exec(t, entry("TE0000000000A4", "system", "'alert_group_attached'", "'alert_group_attached'"))
		e.exec(t, entry("TE0000000000A5", "system", "'alert_group_detached'", "'alert_group_detached'"))
		refusedBy(t, entry("TE0000000000A6", "system", "'attached'", "'alert_group_attached'"),
			"timeline_entries_event_kind_v6_check")
		refusedBy(t, entry("TE0000000000A7", "status", "'alert_group_attached'", "NULL"),
			"timeline_entries_event_kind_v6_check")
		refusedBy(t, entry("TE0000000000A8", "system", "'alert_group_detached'", "'alert_group_attached'"),
			"timeline_entries_system_v5_check")
		refusedBy(t, `INSERT INTO timeline_entries (org_id, public_id, alert_group_id, at, kind, system_event,
			actor_kind, transport)
			SELECT org_id, 'TE0000000000AA', id, '2026-12-09 12:00:00+00', 'system', 'alert_group_merged', 'system',
				'system' FROM alert_groups WHERE number = 1`, "timeline_entries_system_event_v5_check")
		for i, event := range []string{"attached", "alert_group_attached", "status_followed", "detached",
			"alert_group_detached"} {
			e.exec(t, webhook(event, "wh-a"+strconv.Itoa(i), i+2))
		}
		refusedBy(t, webhook("alert_group_merged", "wh-x", 9), "webhook_events_event_v6_check")
		e.exec(t, reply("attached"))
		e.exec(t, reply("detached"))
		refusedBy(t, reply("status_followed"), "thread_replies_event_v4_check")
		e.exec(t, `INSERT INTO api_tokens (org_id, public_id, kind, user_id, name, token_hash, created_at)
			SELECT o.id, 'PT0000000000AT', 'personal', u.id, 't', sha256('t'), '2026-12-09' FROM organizations o, users u`)
		e.exec(t, `INSERT INTO api_token_permissions (api_token_id, org_id, permission)
			SELECT id, org_id, p FROM api_tokens, unnest(ARRAY['alert-groups:attach', 'alert-groups:note']) AS p`)

		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != versionBefore(t, 70) {
			t.Fatalf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if got := checks(t); got != "  timeline_entries.timeline_entries_event_kind_v5_check:true "+
			"timeline_entries.timeline_entries_event_v5_check:true "+
			"timeline_entries.timeline_entries_system_event_v4_check:true "+
			"timeline_entries.timeline_entries_system_v4_check:true webhook_events.webhook_events_event_v5_check:true "+
			"thread_replies.thread_replies_event_v3_check:true" {
			t.Errorf("after down: the CHECKs %q", got)
		}
		if got := e.count(t, `SELECT count(*) FROM timeline_entries`) +
			e.count(t, `SELECT count(*) FROM webhook_events`) +
			e.count(t, `SELECT count(*) FROM thread_replies`); got != 3 {
			t.Errorf("after down: %d entries, events and replies, want those of created and reopened", got)
		}
		if got := e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
			AND (table_name, column_name) IN (('alert_groups', 'attached_to_id'), ('alert_groups', 'resolved_with_id'),
				('timeline_entries', 'other_alert_group_id'), ('timeline_entries', 'caused_by_user_id'),
				('timeline_entries', 'caused_by_service_account_id'))`) + e.count(t, `SELECT count(*) FROM pg_indexes
			WHERE indexname IN ('alert_groups_attached_to_idx', 'alert_groups_resolved_with_idx')`); got != 0 {
			t.Errorf("after down: %d columns and indexes of attachments left", got)
		}
		if got := e.count(t, `SELECT count(*) FROM permissions WHERE name = 'alert-groups:attach'`) +
			e.count(t, `SELECT count(*) FROM role_permissions WHERE permission = 'alert-groups:attach'`) +
			e.count(t, `SELECT count(*) FROM api_token_permissions WHERE permission = 'alert-groups:attach'`); got != 0 {
			t.Errorf("after down: %d rows of the Permission left", got)
		}
		if got := e.count(t, `SELECT count(*) FROM api_token_permissions WHERE permission = 'alert-groups:note'`); got != 1 {
			t.Errorf("after down: the token lost its other grants: %d", got)
		}

		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 70 {
			t.Errorf("up again: version %d, dirty %v, %v", v, dirty, err)
		}
	})
}

// TestIntegrationReplicaAttachments checks that earlier replicas can keep recording their keys through 0071
// and that neither the migration nor a refresh by such a replica advertises support for Attach.
func TestIntegrationReplicaAttachments(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, 71))
		const oldRecord = `INSERT INTO replicas (replica_id, version, key_ids, started_at, refreshed_at)
			VALUES ('old', 'dev', '{key}', '2026-12-01', '2026-12-01')
			ON CONFLICT (replica_id) DO UPDATE SET key_ids = EXCLUDED.key_ids,
				started_at = EXCLUDED.started_at, refreshed_at = '2026-12-02'`
		e.exec(t, oldRecord)
		// The Keyring status in muster doctor must still work before the upgrade.
		since := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
		keys, err := keyringdb.New(e.d.Pool).ListLiveReplicaKeys(t.Context(), since)
		if err != nil || len(keys) != 1 || keys[0].ReplicaID != "old" || !slices.Equal(keys[0].KeyIds, []string{"key"}) {
			t.Fatalf("replica keys before 0071: %+v, %v", keys, err)
		}
		e.step(t, 1)
		if got := e.count(t, `SELECT count(*) FROM replicas WHERE NOT supports_attachments`); got != 1 {
			t.Fatalf("after up: %d earlier replicas, want 1", got)
		}
		e.exec(t, oldRecord)
		e.exec(t, `INSERT INTO replicas (replica_id, version, key_ids, started_at, refreshed_at)
			VALUES ('other', 'dev', '{key}', '2026-12-02', '2026-12-02')`)
		if got := e.count(t, `SELECT count(*) FROM replicas
			WHERE NOT supports_attachments AND refreshed_at = '2026-12-02'`); got != 2 {
			t.Fatalf("after an earlier replica refreshed and another registered: %d earlier replicas, want 2", got)
		}
		e.exec(t, `UPDATE replicas SET supports_attachments = true WHERE replica_id = 'other'`)
		e.step(t, -1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 70 {
			t.Fatalf("after down: version %d, dirty %v, %v", v, dirty, err)
		}
		if e.count(t, `SELECT count(*) FROM replicas`) != 2 ||
			e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
				AND table_name = 'replicas' AND column_name = 'supports_attachments'`) != 0 {
			t.Fatal("down lost a replica or kept supports_attachments")
		}
		e.step(t, 1)
		if v, dirty, err := e.mm.Version(); err != nil || dirty || v != 71 ||
			e.count(t, `SELECT count(*) FROM replicas WHERE NOT supports_attachments`) != 2 {
			t.Errorf("up again: version %d, dirty %v, %v, want 71 and both replicas without support", v, dirty, err)
		}
	})
}

// TestIntegrationAttachmentRecovery exercises both interruptions in the single-transaction
// migrations of the rolling update. The dirty flag is written before the DDL transaction
// and cleared separately, so the schema can still be at either version.
func TestIntegrationAttachmentRecovery(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, 71))
		for _, step := range []struct {
			version uint
			probe   string
		}{
			{71, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
				AND table_name = 'replicas' AND column_name = 'supports_attachments'
				AND data_type = 'boolean' AND is_nullable = 'NO' AND column_default = 'false'`},
			{72, `SELECT count(*) FROM pg_trigger WHERE tgrelid = 'alert_groups'::regclass
				AND tgname = 'alert_groups_attachment_state_check' AND tgdeferrable AND tginitdeferred
				AND tgfoid = to_regprocedure('check_attachment_state()')`},
			{73, `SELECT count(*) FROM pg_trigger WHERE tgrelid = 'webhook_events'::regclass
				AND tgname = 'webhook_events_keep_reach' AND tgfoid = to_regprocedure('keep_webhook_reach()')
				AND to_regclass('webhook_reach') IS NOT NULL`},
			{74, `SELECT count(*) FROM pg_trigger WHERE tgrelid = 'alert_groups'::regclass
				AND tgname = 'alert_groups_attachment_writer_check' AND tgfoid = to_regprocedure('check_attachment_writer()')
				AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = current_schema()
					AND table_name = 'webhook_reach' AND column_name = 'active' AND data_type = 'boolean'
					AND is_nullable = 'NO' AND column_default = 'true')`},
			{75, `SELECT count(*) FROM pg_trigger WHERE tgrelid = 'replicas'::regclass
				AND tgname = 'replicas_attachment_drain' AND tgfoid = to_regprocedure('remember_attachment_drain()')
				AND to_regclass('attachment_drain') IS NOT NULL`},
			{76, `SELECT (count(*) = 2)::int FROM information_schema.columns WHERE table_schema = current_schema()
				AND (table_name, column_name) IN (('attachment_drain', 'registered'), ('open_group_updates', 'webhook_reach_checked'))
				AND data_type = 'boolean' AND is_nullable = 'NO' AND column_default = 'false'`},
			{77, `SELECT count(*) FROM pg_trigger WHERE tgrelid = 'team_destinations'::regclass
				AND tgname = 'team_webhook_condition' AND tgfoid = to_regprocedure('reset_team_webhook_condition()')
				AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = current_schema()
					AND table_name = 'team_destinations' AND column_name = 'webhook_reach_checked'
					AND data_type = 'boolean' AND is_nullable = 'YES' AND column_default = 'false')`},
			{78, `SELECT count(*) FROM pg_trigger WHERE tgrelid = 'team_destinations'::regclass
				AND tgname = 'team_webhook_reach' AND tgfoid = to_regprocedure('sync_team_webhook_reach()')`},
			{79, `SELECT count(*) FROM pg_trigger WHERE tgrelid = 'webhook_events'::regclass
				AND tgname = 'webhook_events_legacy_rise' AND tgfoid = to_regprocedure('remember_legacy_webhook_rise()')`},
			{80, `SELECT count(*) FROM pg_trigger WHERE tgrelid = 'route_destinations'::regclass
				AND tgname = 'route_webhook_reach' AND tgfoid = to_regprocedure('sync_route_webhook_reach()')
				AND tgdeferrable AND tginitdeferred`},
			{81, `SELECT (count(*) = 2)::int FROM pg_trigger
				WHERE ((tgrelid = 'routes'::regclass AND tgname = 'route_team_webhook_membership')
				    OR (tgrelid = 'alert_group_teams'::regclass AND tgname = 'joined_team_webhook_membership'))
				  AND tgfoid = to_regprocedure('sync_team_webhook_membership()') AND tgdeferrable AND tginitdeferred`},
			{82, `SELECT (count(*) = 4 AND (SELECT count(*) FROM pg_trigger WHERE
                  (tgrelid = 'connections'::regclass AND tgname = 'connections_change_bridge_bot')
                  OR (tgrelid = 'account_links'::regclass AND tgname = 'account_links_clear_bridge_inbound_bot')) = 2)::int
                FROM information_schema.columns WHERE table_schema = current_schema() AND (table_name, column_name) IN
                (('organizations','direct_messages'), ('connections','bridge_bot_version'),
                 ('account_link_requests','bridge_bot_version'), ('account_links','bridge_inbound_bot_version'))`},
		} {
			for _, committed := range []bool{false, true} {
				e.exec(t, fmt.Sprintf("UPDATE schema_migrations SET version = %d, dirty = true", step.version))
				if present := e.count(t, step.probe); (present == 1) != committed {
					t.Fatalf("dirty %d, committed %t: %d matches", step.version, committed, present)
				}
				version := step.version
				if !committed {
					version--
				}
				e.exec(t, fmt.Sprintf(`UPDATE schema_migrations SET version = %d, dirty = false
					WHERE version = %d AND dirty`, version, step.version))
				if !committed {
					e.step(t, 1)
				}
				if v, dirty, err := e.mm.Version(); err != nil || dirty || v != step.version {
					t.Fatalf("recovery to %d: version %d, dirty %t, %v", step.version, v, dirty, err)
				}
			}
		}
	})
}

// TestIntegrationOrganizationDirectMessages upgrades an existing Organization and Bridge link.
// Writes in the previous release's shape must not preserve proof for a different bot or relink.
func TestIntegrationOrganizationDirectMessages(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, 82))
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000PA', 'petr', 'petr', 'responder', 'local', 'active', created_at, updated_at
			FROM organizations`)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, bridge_base_url, bridge_event_delivery,
			bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at,
			updated_at)
			SELECT id, 'CN0000000000G1', 'bridge', 'br', 'http://br', 'poll', '\x00', 'k1', created_at, 1, 1,
			created_at, updated_at FROM organizations`)
		e.exec(t, `INSERT INTO account_links (org_id, public_id, user_id, messenger, connection_id, external_id, created_at)
			SELECT c.org_id, 'AK0000000000PA', u.id, 'bridge', c.id, 'petr', u.created_at
			FROM users u JOIN connections c ON c.org_id = u.org_id`)
		e.step(t, 1)
		if e.count(t, `SELECT count(*) FROM organizations WHERE direct_messages`) != 1 ||
			e.count(t, `SELECT count(*) FROM account_links WHERE bridge_inbound_bot_version IS NULL`) != 1 {
			t.Fatal("the upgrade must enable direct messages without assuming an earlier link was inbound")
		}
		e.exec(t, `UPDATE account_links SET bridge_inbound_bot_version = 1`)
		e.exec(t, `UPDATE connections SET name = 'new', version = version + 1`)
		e.exec(t, `UPDATE connections SET bot_token_ciphertext = '\x01', bot_token_key_id = 'k2'`)
		if e.count(t, `SELECT bridge_bot_version FROM connections`) != 1 {
			t.Fatal("renaming a Connection or rotating the Master key changed the bot")
		}
		e.exec(t, `UPDATE connections SET bot_token_ciphertext = '\x02', version = version + 1`)
		e.exec(t, `UPDATE connections SET bridge_base_url = 'http://other', version = version + 1`)
		e.exec(t, `UPDATE connections SET bridge_base_url = 'http://br', version = version + 1`)
		if e.count(t, `SELECT bridge_bot_version FROM connections`) != 4 {
			t.Fatal("a change of token or address kept the bot")
		}
		e.exec(t, `UPDATE account_links SET bridge_inbound_bot_version = 4`)
		e.exec(t, `UPDATE account_links SET connection_id = connection_id, username = 'petr'`)
		if e.count(t, `SELECT count(*) FROM account_links WHERE bridge_inbound_bot_version IS NULL`) != 1 {
			t.Fatal("a relink by an earlier replica kept the proof")
		}
		e.step(t, -1)
		e.step(t, 1)
		if e.count(t, `SELECT count(*) FROM account_links`) != 1 {
			t.Fatal("down and up lost the Account link")
		}
	})
}

// TestIntegrationDirectMessagePages expands a populated schema. Earlier replicas can still write Pages.
// Two identical actions can queue, but only one attempt may hold the person's lease.
func TestIntegrationDirectMessagePages(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, 83))
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
			SELECT id, 'RT0000000000GP', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true, 900,
				false, 60, 60, false, '2026-11-18', '2026-11-18'
			FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
			created_at, last_changed_at)
			SELECT org_id, 'AG0000000000GP', 1, id, '{alertname}', '{}', sha256('g'), 't', '{}', '{}', '{}', 'firing',
				'critical', false, '2026-11-18', '2026-11-18'
			FROM routes`)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000PE', 'petr', 'Petr', 'responder', 'local', 'active', '2026-11-18', '2026-11-18'
			FROM organizations`)
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, bridge_base_url, bridge_event_delivery,
			bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds,
			bridge_info, created_at, updated_at)
			SELECT id, 'CN0000000000GW', 'bridge', 'gw', 'http://gw', 'poll', '\x00', 'k1', '2026-11-18', 1, 1,
				'{"roles":["gateway"]}', '2026-11-18', '2026-11-18' FROM organizations`)
		e.exec(t, `INSERT INTO escalation_runs (org_id, public_id, alert_group_id, chain_name, sources, steps, state,
			generation, started_at)
			SELECT org_id, 'ER0000000000GP', id, 'payments', '[{"kind":"route"}]', '[]', 'running', 1, '2026-11-18'
			FROM alert_groups`)
		e.exec(t, `INSERT INTO notification_rule_runs (org_id, alert_group_id, escalation_run_id, step_number, user_id,
			importance, actions, state, started_at)
			SELECT r.org_id, r.alert_group_id, r.id, 3, u.id, 'important', '[]', 'running', '2026-11-18'
			FROM escalation_runs r, users u`)
		e.exec(t, `INSERT INTO pages (org_id, alert_group_id, escalation_run_id, step_number, kind, importance, state,
			created_at)
			SELECT org_id, alert_group_id, id, 1, 'mention', 'normal', 'pending', '2026-11-18' FROM escalation_runs`)
		before := e.constraints(t, []string{"pages", "page_users"}, "")
		e.step(t, 1)
		constraints := e.constraints(t, []string{"pages", "page_users", "direct_messages"}, "")
		if strings.Contains(constraints, ":false") || !strings.Contains(constraints, "pages.pages_kind_v2_check:true") ||
			!strings.Contains(constraints, "page_users.page_users_reason_v3_check:true") ||
			!strings.Contains(constraints, "pages.pages_reason_v3_check:true") {
			t.Fatal(constraints)
		}
		e.exec(t, `INSERT INTO pages (org_id, alert_group_id, step_number, kind, state, created_at)
			SELECT org_id, id, 1, 'mention', 'pending', created_at FROM alert_groups`)
		refusedBy := func(t *testing.T, sql, constraint string) {
			t.Helper()
			_, err := e.d.Pool.Exec(t.Context(), sql)
			var pe *pgconn.PgError
			if !errors.As(err, &pe) || pe.ConstraintName != constraint {
				t.Errorf("%s: refused by %v, want %s", sql, err, constraint)
			}
		}
		refusedBy(t, `UPDATE pages SET kind = 'direct_message'`, "pages_direct_check")
		e.exec(t, `INSERT INTO pages (org_id, alert_group_id, escalation_run_id, notification_rule_run_id,
			step_number, kind, direct_connection_id, state, created_at)
			SELECT r.org_id, r.alert_group_id, r.escalation_run_id, r.id, 3, 'direct_message', c.id, 'pending', r.started_at
			FROM notification_rule_runs r, connections c, generate_series(1, 2)`)
		e.exec(t, `INSERT INTO direct_messages (org_id, public_id, page_id, alert_group_id, user_id, connection_id,
			escalation_run_id, notification_rule_run_id, critical, state, next_attempt_at, created_at)
			SELECT p.org_id, 'DM' || lpad(p.id::text, 12, '0'), p.id, p.alert_group_id, r.user_id, p.direct_connection_id,
				p.escalation_run_id, r.id, true, 'waiting', p.created_at, p.created_at
			FROM pages p JOIN notification_rule_runs r ON r.id = p.notification_rule_run_id`)
		refusedBy(t, `UPDATE direct_messages SET state = 'not_delivered', ended_at = created_at`, "direct_messages_reason_check")
		refusedBy(t, `UPDATE direct_messages SET reason = 'direct_refused'`, "direct_messages_reason_check")
		refusedBy(t, `UPDATE direct_messages SET lease_owner = 'a'`, "direct_messages_lease_check")
		refusedBy(t, `UPDATE direct_messages SET lease_owner = 'a', lease_until = created_at`, "direct_messages_lease_key")
		refusedBy(t, `UPDATE direct_messages SET edit_status = 'resolved', edit_at = created_at`, "direct_messages_edit_check")
		e.exec(t, `UPDATE direct_messages SET state = 'sending', lease_owner = 'a', lease_until = created_at,
			edit_status = 'snoozed', edit_at = created_at WHERE id = (SELECT min(id) FROM direct_messages)`)
		e.exec(t, `UPDATE direct_messages SET state = 'sent', sent_at = created_at, ended_at = created_at,
			chat_id = 'chat', message_id = 'message', lease_until = NULL, lease_owner = NULL, edit_state = 'due',
			edit_next_attempt_at = created_at WHERE state = 'sending'`)
		refusedBy(t, `UPDATE direct_messages SET message_id = NULL WHERE state = 'sent'`, "direct_messages_sent_check")
		if e.count(t, `SELECT count(*) FROM direct_messages WHERE edit_state = 'due' AND edit_until IS NULL`) != 1 {
			t.Fatal("lost the indefinite Snooze captured during the send")
		}
		// Advance the populated schema to 0085. An older replica may finish
		// a retry after the first sender prepared a keyboard and lost its lease.
		e.step(t, 2)
		e.earlierDirectSender(t)
		e.exec(t, `UPDATE direct_messages SET snooze_button_seconds = '{3600,14400}' WHERE state = 'waiting'`)
		e.exec(t, `UPDATE direct_messages SET state = 'sent', sent_at = created_at, ended_at = created_at,
            chat_id = 'chat', message_id = 'other' WHERE state = 'waiting'`)
		if e.count(t, `SELECT count(*) FROM direct_messages WHERE state = 'sent' AND NOT snooze_buttons_confirmed`) != 2 {
			t.Fatal("an earlier send confirmed a keyboard")
		}
		e.step(t, 1)
		if e.count(t, `SELECT count(*) FROM direct_messages WHERE bridge_bot_version IS NULL`) != 2 {
			t.Fatal("assigned an earlier message to the current bot")
		}
		e.exec(t, `UPDATE direct_messages SET bridge_bot_version = 1 WHERE message_id = 'other'`)
		// earlierDirectSender left a link and both sent messages in place.
		for range 2 {
			e.step(t, 1)
			if e.count(t, `SELECT count(*) FROM direct_messages WHERE direct_link_version IS NULL AND
				direct_refusal_version IS NULL AND direct_bot_version IS NULL`) != 2 ||
				e.count(t, `SELECT count(*) FROM account_links WHERE direct_link_version = 1
				AND direct_refusal_version = 0 AND direct_unreachable_at IS NULL AND direct_unreachable_reason IS NULL`) != 1 {
				t.Fatal("lost a link or invented a delivery or mark for an earlier replica")
			}
			for _, fields := range []string{"direct_unreachable_at = created_at", "direct_unreachable_reason = 'bot_blocked'",
				"direct_unreachable_at = created_at, direct_unreachable_reason = 'direct_unknown'"} {
				refusedBy(t, "UPDATE account_links SET "+fields, "account_links_direct_unreachable_check")
			}
			for _, reason := range []string{"bot_blocked", "account_unavailable", "direct_messages_not_accepted"} {
				e.exec(t, `UPDATE account_links SET direct_unreachable_at = created_at, direct_unreachable_reason = '`+reason+`'`)
			}
			e.exec(t, `UPDATE account_links SET last_used_at = created_at`)
			if e.count(t, `SELECT count(*) FROM account_links WHERE direct_unreachable_at IS NOT NULL AND direct_link_version = 1`) != 1 {
				t.Fatal("touching a link cleared its mark")
			}
			// The shape of UpdateAccountLink from migration 0086.
			e.exec(t, `UPDATE account_links SET username = username, display_name = display_name, connection_id = connection_id`)
			if e.count(t, `SELECT count(*) FROM account_links WHERE direct_unreachable_at IS NULL AND
				direct_unreachable_reason IS NULL AND direct_link_version = 2`) != 1 {
				t.Fatal("an earlier replica's relink retained its mark or version")
			}
			e.step(t, -1)
			if e.count(t, `SELECT count(*) FROM pg_proc WHERE proname='relink_direct_messages'`) != 0 {
				t.Fatal("rollback left the relink function")
			}
		}
		e.step(t, -1)
		if e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
			AND table_name = 'direct_messages' AND column_name = 'bridge_bot_version'`) != 0 {
			t.Fatal("rollback left the Bridge bot version")
		}
		e.step(t, -2)
		if e.count(t, `SELECT count(*) FROM direct_messages WHERE state = 'sent'`) != 2 {
			t.Fatal("rollback lost delivered messages")
		}
		if e.count(t, `SELECT count(*) FROM pg_proc WHERE proname='settle_earlier_direct_send'`) != 0 {
			t.Fatal("rollback left the compatibility function")
		}
		e.step(t, -1)
		if got := e.constraints(t, []string{"pages", "page_users"}, ""); got != before ||
			e.count(t, `SELECT count(*) FROM pages WHERE kind = 'mention'`) != 2 {
			t.Fatalf("earlier schema or Pages lost after down: %s", got)
		}
		e.step(t, 1)
	})
}

func TestIntegrationTelegramChatHolds(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, 84))
		e.step(t, 1)
		// A write from an earlier replica uses only columns known before this expansion.
		e.exec(t, `INSERT INTO connections (org_id, public_id, type, name, telegram_bot_api_base_url,
 telegram_update_mode, bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit,
 limiter_per_seconds, created_at, updated_at)
 SELECT id, 'CN0000000000TG', 'telegram', 'tg', 'http://tg', 'long_polling', '\x01', 'k1', created_at, 1, 1,
 created_at, updated_at FROM organizations`)
		e.exec(t, `INSERT INTO telegram_chat_holds (org_id,connection_id,chat_id,limited_at,held_until)
 SELECT org_id,id,'12345',created_at,created_at FROM connections`)
		e.step(t, -1)
		if e.count(t, `SELECT count(*) FROM connections WHERE type='telegram'`) != 1 {
			t.Fatal("lost the earlier replica's Connection")
		}
		e.step(t, 1)
		if e.count(t, `SELECT count(*) FROM telegram_chat_holds`) != 0 {
			t.Fatal("hold survived a rollback and upgrade")
		}
	})
}

// The earlier replica uses the SQL of schema 84. Between its two statements
// the upgraded dispatcher captures an indefinite Snooze, then a Resolve.
func (e *migrationEnv) earlierDirectSender(t *testing.T) {
	const start = `UPDATE direct_messages SET state = 'sending', lease_until = $1::timestamptz
WHERE org_id = $2 AND id = $3 AND lease_owner = $4::text AND lease_until > $5::timestamptz`
	const record = `UPDATE direct_messages SET state = $1, reason = $2, lease_owner = NULL, lease_until = NULL,
    ended_at = CASE WHEN $1 = 'waiting' THEN NULL ELSE $3::timestamptz END,
    next_attempt_at = $4::timestamptz, chat_id = $5, message_id = $6,
    sent_at = CASE WHEN $1 = 'sent' THEN $3::timestamptz END,
    attempts = attempts + CASE WHEN $7::boolean THEN 1 ELSE 0 END,
    last_error_class = $8::text,
    first_failed_at = CASE WHEN $8::text = 'transient'
                           THEN coalesce(first_failed_at, $3::timestamptz) ELSE first_failed_at END
WHERE org_id = $9 AND id = $10 AND lease_owner = $11::text AND lease_until > $12::timestamptz`
	ctx := t.Context()
	e.exec(t, `INSERT INTO account_links (org_id, public_id, user_id, messenger, connection_id, external_id, created_at)
        SELECT c.org_id, 'AK0000000000PA', u.id, 'bridge', c.id, 'petr', u.created_at
        FROM users u JOIN connections c ON c.org_id = u.org_id`)
	for _, name := range []string{"sent", "not_delivered", "waiting", "dropped", "unlink"} {
		t.Run("earlier sender "+name, func(t *testing.T) {
			tx, err := e.d.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
			var org, id, group, user int64
			if err = tx.QueryRow(ctx, `UPDATE direct_messages SET account_link_id=(SELECT id FROM account_links),
                lease_owner='earlier',lease_until=$1 WHERE state='waiting'
                RETURNING org_id,id,alert_group_id,user_id`, now.Add(time.Minute)).Scan(&org, &id, &group, &user); err != nil {
				t.Fatal(err)
			}
			if n, err := tx.Exec(ctx, start, now.Add(time.Minute), org, id, "earlier", now); err != nil || n.RowsAffected() != 1 {
				t.Fatalf("earlier start %v: %v", n, err)
			}
			q := deliverydb.New(tx)
			capture := deliverydb.CaptureDirectEditsParams{OrgID: org, AlertGroupID: group, Status: "snoozed", ActorUserID: pgtype.Int8{Int64: user, Valid: true}, At: now, Due: now}
			if n, err := q.CaptureDirectEdits(ctx, capture); err != nil || n != 1 {
				t.Fatalf("capture %d: %v", n, err)
			}
			capture.Status = "resolved"
			if n, err := q.CaptureDirectEdits(ctx, capture); err != nil || n != 0 {
				t.Fatalf("changed first status %d: %v", n, err)
			}
			state := name
			var reason, chat, message, class any
			switch name {
			case "sent", "unlink":
				state, chat, message = "sent", "chat", "second"
				if name == "unlink" {
					if _, err := tx.Exec(ctx, `DELETE FROM account_links`); err != nil {
						t.Fatal(err)
					}
				}
			case "not_delivered":
				reason, class = "direct_refused", "fatal"
			case "waiting":
				class = "transient"
			}
			at := now.Add(5 * time.Second)
			if n, err := tx.Exec(ctx, record, state, reason, at, at.Add(time.Minute), chat, message, true, class, org, id, "earlier", at); err != nil || n.RowsAffected() != 1 {
				t.Fatalf("earlier settlement %v: %v", n, err)
			}
			var correct bool
			if err := tx.QueryRow(ctx, `SELECT state=$2 AND lease_owner IS NULL AND lease_until IS NULL
                AND NOT snooze_buttons_confirmed AND edit_until IS NULL AND edit_actor_service_account_id IS NULL
                AND CASE WHEN $3::boolean THEN edit_state='due' AND edit_status='snoozed' AND edit_at=$4
                    AND edit_actor_user_id=user_id AND edit_next_attempt_at=sent_at AND sent_at=$5
                ELSE edit_state='none' AND edit_status IS NULL AND edit_at IS NULL AND edit_actor_user_id IS NULL
                    AND edit_next_attempt_at IS NULL END
                FROM direct_messages WHERE id=$1`, id, state, name == "sent", now, at).Scan(&correct); err != nil || !correct {
				t.Fatalf("provisional edit after %s: %v", name, err)
			}
		})
	}
}

// TestIntegrationMessageProfilesMigration exercises the expansion over an existing
// Organization, including the writes of a replica with no knowledge of the new columns.
func TestIntegrationMessageProfilesMigration(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, 88))
		e.step(t, 1)
		if e.count(t, `SELECT count(*) FROM message_profiles`) != 0 ||
			e.count(t, `SELECT count(*) FROM organizations WHERE name = 'Muster' AND version = 1
				AND default_message_profile_id IS NULL AND message_status_styles IS NULL
				AND cardinality(message_label_exclusions) = 0`) != 1 {
			t.Fatal("migration changed the Organization or seeded profiles before startup")
		}
		e.exec(t, `INSERT INTO organizations (public_id, name, time_zone, severity_label, severity_mapping,
			severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days,
			retention_alert_details_days, retention_alert_group_summaries_days, retention_audit_log_days, totp_required,
			oidc_token_grace_seconds, created_at, updated_at)
			SELECT 'RG0000000000BB', 'Other', time_zone, severity_label, severity_mapping, severity_styles,
				critical_is_urgent, instance_labels, 14, 90, 730, 365, totp_required, oidc_token_grace_seconds,
				created_at, updated_at FROM organizations`)
		e.exec(t, `INSERT INTO message_profiles (org_id, public_id, system_key, name, format_version, document,
			created_at, updated_at) SELECT id, 'MP0000000000AA', 'compact', 'Compact', 1, '{"blocks":[]}', created_at,
			updated_at FROM organizations WHERE name = 'Muster'`)
		if _, err := e.d.Pool.Exec(t.Context(), `UPDATE organizations SET default_message_profile_id =
			(SELECT id FROM message_profiles) WHERE name = 'Other'`); err == nil {
			t.Fatal("a foreign Message profile became the Organization default")
		} else {
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.ConstraintName != "organizations_message_profile_fk" {
				t.Fatal(err)
			}
		}
		e.exec(t, `UPDATE organizations SET default_message_profile_id = (SELECT id FROM message_profiles)
			WHERE name = 'Muster'`)
		e.exec(t, `UPDATE organizations SET name = 'Renamed', version = version + 1 WHERE name = 'Muster'`)
		e.exec(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			SELECT id, 'SR0000000000MP', 'petr', 'Petr', 'admin', 'local', 'active', created_at, updated_at
			FROM organizations WHERE name = 'Renamed'`)
		e.exec(t, `INSERT INTO api_tokens (org_id, public_id, kind, user_id, name, token_hash, created_at)
			SELECT org_id, 'PT0000000000MP', 'personal', id, 'test', sha256('test'), created_at FROM users`)
		e.exec(t, `INSERT INTO api_token_permissions (api_token_id, org_id, permission)
			SELECT id, org_id, p FROM api_tokens, unnest(ARRAY['message-profiles:read', 'message-profiles:write',
				'routes:read']) AS p`)
		e.step(t, -1)
		if e.count(t, `SELECT count(*) FROM organizations WHERE name = 'Renamed' AND version = 2`) != 1 ||
			e.count(t, `SELECT count(*) FROM api_token_permissions WHERE permission = 'routes:read'`) != 1 ||
			e.count(t, `SELECT count(*) FROM permissions WHERE name LIKE 'message-profiles:%'`) != 0 {
			t.Fatal("down lost existing configuration or left profile permissions behind")
		}
		e.step(t, 1)
		if e.count(t, `SELECT count(*) FROM organizations WHERE default_message_profile_id IS NULL`) != 2 ||
			e.count(t, `SELECT count(*) FROM role_permissions WHERE permission LIKE 'message-profiles:%'`) != 4 {
			t.Fatal("up again did not restore the pre-bootstrap state")
		}
	})
}

// TestIntegrationRouteMessageProfilesMigration keeps the old writer's two
// independent settings and exercises the scoped reference on populated data.
func TestIntegrationRouteMessageProfilesMigration(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, 89))
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at, message_labels)
			SELECT id, 'RT0000000000GP', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true, 900,
				false, 60, 60, false, created_at, updated_at, '{}' FROM organizations`)
		e.exec(t, `INSERT INTO organizations (public_id, name, time_zone, severity_label, severity_mapping,
			severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days,
			retention_alert_details_days, retention_alert_group_summaries_days, retention_audit_log_days, totp_required,
			oidc_token_grace_seconds, created_at, updated_at)
			SELECT 'RG0000000000BB', 'Other', time_zone, severity_label, severity_mapping, severity_styles,
				critical_is_urgent, instance_labels, 14, 90, 730, 365, totp_required, oidc_token_grace_seconds,
				created_at, updated_at FROM organizations`)
		e.exec(t, `INSERT INTO message_profiles (org_id, public_id, name, format_version, document, created_at, updated_at)
			SELECT id, 'MP0000000000AA', name, 1, '{"blocks":[]}', created_at, updated_at FROM organizations`)
		const validated = `SELECT count(*) FROM pg_constraint WHERE conrelid = 'routes'::regclass AND convalidated
			AND conname IN ('routes_message_profile_fk', 'routes_message_overrides_check')`
		e.step(t, 1)
		if e.count(t, validated) != 2 {
			t.Fatal("the Route constraints were not validated on expansion")
		}
		const empty = `SELECT count(*) FROM routes WHERE message_profile_id IS NULL AND message_overrides IS NULL
			AND cardinality(message_labels) = 0 AND message_layout IS NULL`
		if e.count(t, empty) != 1 {
			t.Fatal("the expansion changed the Route")
		}
		for sql, constraint := range map[string]string{
			`UPDATE routes SET message_profile_id = (SELECT id FROM message_profiles WHERE name = 'Other')`: "routes_message_profile_fk",
			`UPDATE routes SET message_overrides = '[]'`:                                                    "routes_message_overrides_check",
		} {
			_, err := e.d.Pool.Exec(t.Context(), sql)
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.ConstraintName != constraint {
				t.Fatalf("expected %s, got %v", constraint, err)
			}
		}
		e.exec(t, `UPDATE routes SET message_profile_id = (SELECT id FROM message_profiles WHERE name = 'Muster'),
			message_overrides = '{"route_override":{}}'`)
		e.exec(t, `UPDATE routes SET name = 'Previous writer', version = version + 1`)
		if e.count(t, `SELECT count(*) FROM routes WHERE message_profile_id IS NOT NULL AND message_overrides IS NOT NULL`) != 1 {
			t.Fatal("an old update discarded the new settings")
		}
		e.step(t, -1)
		if e.count(t, validated) != 0 {
			t.Fatal("the Route constraints survived the rollback")
		}
		if e.count(t, `SELECT count(*) FROM routes WHERE name = 'Previous writer' AND cardinality(message_labels) = 0`) != 1 ||
			e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'routes'
				AND column_name IN ('message_profile_id', 'message_overrides')`) != 0 {
			t.Fatal("down lost earlier configuration or retained new columns")
		}
		e.step(t, 1)
		if e.count(t, validated) != 2 {
			t.Fatal("the Route constraints were not validated on re-expansion")
		}
		if e.count(t, empty) != 1 {
			t.Fatal("up again did not restore inheritance")
		}
	})
}

// TestIntegrationGroupPresentationsMigration expands a populated installation.
// No default profile, document, queued work or replica support is fabricated.
func TestIntegrationGroupPresentationsMigration(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, 90))
		e.exec(t, `INSERT INTO replicas(replica_id,version,key_ids,started_at,refreshed_at)
            VALUES ('old','dev','{}','2026-10-01','2026-10-02')`)
		const controls = `SELECT count(*) FROM pg_class WHERE relname IN
            ('alert_group_presentations','message_profile_upgrade','message_profile_dirty','message_profile_drain')`
		const guards = `SELECT count(*) FROM pg_trigger WHERE tgname='message_profile_guard' AND tgenabled='O'`
		for pass := range 2 {
			if e.count(t, controls) != 0 || e.count(t, guards) != 0 || e.count(t, `SELECT count(*) FROM information_schema.columns
                WHERE table_name='replicas' AND column_name='message_profile_phase'`) != 0 {
				t.Fatal("left expansion objects")
			}
			e.step(t, 1)
			if e.count(t, controls) != 4 || e.count(t, guards) != 11 ||
				e.count(t, `SELECT count(*) FROM message_profile_upgrade WHERE phase='backfill' AND preexisting`) != 1 ||
				e.count(t, `SELECT count(*) FROM replicas WHERE replica_id='old' AND message_profile_phase=0`) != 1 ||
				e.count(t, `SELECT count(*) FROM alert_group_presentations`) != 0 ||
				e.count(t, `SELECT count(*) FROM message_profiles`) != 0 {
				t.Fatal("expansion changed data or left an unprotected writer")
			}
			e.exec(t, `UPDATE organizations SET time_zone='Europe/Berlin',version=version+1`)
			if e.count(t, `SELECT count(*) FROM message_profile_dirty WHERE source='organization' AND revision=2 AND after_group_id=0`) != 1 {
				t.Fatal("legacy common update was lost")
			}
			if pass == 0 {
				e.step(t, -1)
			}
		}
		e.exec(t, `DELETE FROM replicas WHERE replica_id='old'`)
		if e.count(t, `SELECT count(*) FROM message_profile_drain WHERE refreshed_at='2026-10-02' AND NOT registered`) != 1 {
			t.Fatal("lost last refresh before registration")
		}
		// There are no summaries yet. An old request can still be creating
		// the first group on this already-populated Organization.
		now := time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC)
		if err := keyringdb.New(e.d.Pool).RecordReplica(t.Context(), keyringdb.RecordReplicaParams{
			ReplicaID: "current", Version: "dev", MessageProfilePhase: 1, KeyIds: []string{"key"}, StartedAt: now, RefreshedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
		if e.count(t, `SELECT count(*) FROM message_profile_drain WHERE registered AND refreshed_at='2026-10-03 00:00:00+00'`) != 1 {
			t.Fatal("no initial drain for an Organization without Alert Groups")
		}
	})
}

// TestIntegrationPresentationChangesMigration checks the expansion over old,
// already claimed work. Neither direction changes its cursor or lease.
func TestIntegrationPresentationChangesMigration(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, 91))
		e.exec(t, `INSERT INTO open_group_updates(org_id,kind,requested_at,after_alert_group_id,leased_by,lease_until)
            SELECT id,'organization_message_settings','2026-10-01',51,'older','2026-10-02' FROM organizations`)
		for pass := range 2 {
			if e.count(t, `SELECT count(*) FROM pg_class WHERE relname='alert_group_presentation_changes'`) != 0 ||
				e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_name='open_group_updates'
                AND column_name='presentation_work'`) != 0 {
				t.Fatal("left presentation work objects")
			}
			e.step(t, 1)
			if e.count(t, `SELECT count(*) FROM alert_group_presentation_changes`) != 0 ||
				e.count(t, `SELECT count(*) FROM open_group_updates WHERE NOT presentation_work
                AND after_alert_group_id=51 AND leased_by='older' AND lease_until='2026-10-02'`) != 1 {
				t.Fatal("expansion changed an outstanding claim")
			}
			if pass == 0 {
				e.step(t, -1)
			}
		}
	})
}

func TestIntegrationProfileTemplateFailuresMigration(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, 92))
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at, message_labels)
			SELECT id, 'RT0000000000GP', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true, 900,
				false, 60, 60, false, created_at, updated_at, '{}' FROM organizations`)
		e.exec(t, `UPDATE routes SET template_error='old', template_error_since=created_at, template_error_template='line' WHERE name='r'`)
		for pass := range 2 {
			if e.count(t, `SELECT count(*) FROM pg_class WHERE relname IN ('profile_template_failures','profile_template_attempt','profile_template_results','profile_template_projections')`) != 0 ||
				e.count(t, `SELECT count(*) FROM pg_attribute WHERE attrelid='routes'::regclass AND attname='template_error_generation' AND NOT attisdropped`) != 0 ||
				e.count(t, `SELECT count(*) FROM pg_proc WHERE proname='forget_profile_template_projection'`) != 0 ||
				e.count(t, `SELECT count(*) FROM pg_trigger WHERE tgname='reset_profile_template_projection'`) != 0 {
				t.Fatal("left profile error objects")
			}
			e.step(t, 1)
			if e.count(t, `SELECT count(*) FROM profile_template_failures`) != 0 || e.count(t, `SELECT count(*) FROM profile_template_results`) != 0 ||
				e.count(t, `SELECT count(*) FROM profile_template_projections`) != 0 ||
				e.count(t, `SELECT count(*) FROM pg_trigger WHERE tgrelid='routes'::regclass
                    AND tgname='reset_profile_template_projection' AND tgenabled='O'
                    AND tgfoid='forget_profile_template_projection()'::regprocedure`) != 1 ||
				e.count(t, `SELECT count(*) FROM routes WHERE template_error='old' AND template_error_template='line' AND template_error_generation IS NULL`) != 1 {
				t.Fatal("lost a pre-existing Route warning or invented a cause")
			}
			if pass == 0 {
				e.step(t, -1)
			}
		}
	})
}

// The 0.2.5 queue stores event numbers and fingerprints, without a body.
func TestIntegrationThreadPresentationMigration(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, 93))
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at, message_labels)
			SELECT id, 'RT0000000000GP', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true, 900,
				false, 60, 60, false, created_at, updated_at, '{}' FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels,
       group_key_values, group_key_sha256, title, common_labels, common_annotations, integration_ids, status,
       severity_level, urgent, created_at, last_changed_at)
       SELECT org_id,'AG0000000000AT',1,id,'{alertname}','{}',sha256('1'),'t','{}','{}','{}','firing','warning',false,created_at,updated_at
       FROM routes`)
		e.exec(t, `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
			signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
			limiter_per_seconds, health, created_at, updated_at)
			SELECT id, 'DS0000000000AT', 'webhook', 'hook', 'events', '{}', '\x00', 'k1', '2026-12-09', '{}', 1, 1,
				'healthy', '2026-12-09', '2026-12-09'
			FROM organizations`)
		e.exec(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, urgent, next_attempt_at,
			created_at, updated_at)
			SELECT g.org_id, d.id, g.id, 'pending', false, '2026-12-09', '2026-12-09', '2026-12-09'
			FROM alert_groups g, destinations d WHERE g.number = 1`)
		e.exec(t, `CREATE TABLE timeline_entries_p202612 PARTITION OF timeline_entries
			FOR VALUES FROM ('2026-12-01 00:00:00+00') TO ('2027-01-01 00:00:00+00')`)
		e.exec(t, `INSERT INTO thread_replies (org_id, delivery_id, alert_group_id, destination_id, event, event_seqs,
       loudness, mentions, fingerprints, state, next_attempt_at, created_at)
       SELECT org_id,id,alert_group_id,destination_id,'alerts_added','{2,3}','quiet','{}','{same}','pending',
        '2026-12-09','2026-12-09' FROM deliveries`)
		const pending = `SELECT count(*) FROM thread_replies WHERE event_seqs='{2,3}' AND state='pending' AND fingerprints='{same}'`
		const partitions = `SELECT count(*) FROM pg_attribute WHERE attrelid IN (SELECT inhrelid FROM pg_inherits WHERE inhparent='timeline_entries'::regclass)
   AND attname='thread_notice' AND atttypid='jsonb'::regtype AND NOT attisdropped`
		for pass := range 2 {
			if e.count(t, pending) != 1 || e.count(t, partitions) != 0 || e.count(t, `SELECT count(*) FROM information_schema.columns WHERE table_name='thread_replies' AND column_name IN ('body','event_data')`) != 0 {
				t.Fatal("changed old reply or schema")
			}
			e.step(t, 1)
			if pass == 0 {
				e.exec(t, `CREATE TABLE timeline_entries_p202701 PARTITION OF timeline_entries
       FOR VALUES FROM ('2027-01-01 00:00:00+00') TO ('2027-02-01 00:00:00+00')`)
			}
			if e.count(t, pending+" AND event_data IS NULL") != 1 || e.count(t, partitions) != 2 {
				t.Fatal("lost a partition or invented reply details")
			}
			e.exec(t, `UPDATE thread_replies SET event_data='{"2":{"version":1}}'`)
			e.exec(t, `BEGIN; UPDATE thread_replies SET event_data='{}'; ROLLBACK;`)
			if e.count(t, pending+" AND event_data ? '2'") != 1 {
				t.Fatal("lost queued event on rollback")
			}
			if pass == 0 {
				e.step(t, -1)
			}
		}
	})
}

// TestIntegrationTelegramPublicationMigration starts with the 0.2.5
// schema and exercises both old and new writers after expansion.
func TestIntegrationTelegramPublicationMigration(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, 88))
		e.exec(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
			grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
			storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
			reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at, message_labels)
			SELECT id, 'RT0000000000GP', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true, 900,
				false, 60, 60, false, created_at, updated_at, '{}' FROM organizations`)
		e.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels,
			group_key_values, group_key_sha256, title, common_labels, common_annotations, integration_ids, status,
			severity_level, urgent, created_at, last_changed_at)
			SELECT org_id,'AG0000000000AT',1,id,'{alertname}','{}',sha256('1'),'t','{}','{}','{}','firing','warning',false,created_at,updated_at
			FROM routes`)
		e.exec(t, `INSERT INTO connections (org_id,public_id,type,name,telegram_bot_api_base_url,
			telegram_update_mode,bot_token_ciphertext,bot_token_key_id,bot_token_updated_at,
			limiter_limit,limiter_per_seconds,created_at,updated_at)
			SELECT id,'CNAAAAAAAAAAC1','telegram','tg','https://api.telegram.org','long_polling','\x00','k1',
			created_at,1000,1,created_at,created_at FROM organizations`)
		e.exec(t, `INSERT INTO destinations (org_id,public_id,type,name,connection_id,telegram_channel_id,
			telegram_channel_chat_id,telegram_discussion_chat_id,mentions,limiter_limit,limiter_per_seconds,
			health,created_at,updated_at)
			SELECT org_id,'DSAAAAAAAAAAC1','telegram','alerts',id,'@alerts',-100111,-100222,'{}',1000,1,
			'healthy',created_at,created_at FROM connections`)
		e.exec(t, `INSERT INTO deliveries(org_id,destination_id,alert_group_id,state,urgent,next_attempt_at,
			created_at,updated_at,message_id,message_url,publication_started_at,published_at,thread_state,thread_anchor_id)
			SELECT g.org_id,d.id,g.id,'delivered',false,'2026-12-09','2026-12-09','2026-12-09','501',
			'https://t.me/alerts/501','2026-12-09','2026-12-10','attached','91'
			FROM alert_groups g JOIN destinations d ON d.org_id=g.org_id`)
		e.step(t, 6)
		for pass := range 2 {
			e.step(t, 1)
			if e.count(t, `SELECT count(*) FROM deliveries WHERE message_id='501' AND telegram_channel_chat_id IS NULL
			AND telegram_discussion_chat_id IS NULL AND telegram_thread_revision=0 AND thread_anchor_id='91'`) != 1 {
				t.Fatal("bulk rewrite of legacy Publication")
			}
			if pass == 0 {
				e.step(t, -1)
			}
		}
		var id, org int64
		if err := e.d.Pool.QueryRow(t.Context(), "SELECT id,org_id FROM deliveries").Scan(&id, &org); err != nil {
			t.Fatal(err)
		}
		q := deliverydb.New(e.d.Pool)
		check := func(wrong, changed bool) {
			t.Helper()
			row, err := q.LockDeliveryThread(t.Context(), deliverydb.LockDeliveryThreadParams{OrgID: org, ID: id})
			if err != nil || row.WrongTelegramChannel != wrong || row.ChangedDiscussion != changed {
				t.Fatalf("expected unverified post %t discussion %t, got %+v %v", wrong, changed, row, err)
			}
		}
		check(false, false)
		// Exercise an edit against the upgraded row before testing the same
		// legacy Publication under a changed Destination.
		tx, err := e.d.Pool.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
		if _, err := tx.Exec(t.Context(), `UPDATE deliveries SET state = 'pending', desired_version = 2,
			lease_owner = 'edit', lease_until = '2026-12-11'`); err != nil {
			t.Fatal(err)
		}
		edit := deliverydb.New(tx)
		now := time.Date(2026, time.December, 10, 1, 0, 0, 0, time.UTC)
		before, err := edit.GetLeasedDelivery(t.Context(), deliverydb.GetLeasedDeliveryParams{
			OrgID: org, ID: id, Owner: "edit", Now: now,
		})
		if err != nil || before.WrongTelegramChannel || before.TelegramChannelChatID.Int64 != -100111 ||
			before.MessageID.String != "501" || !before.PublishedAt.Valid {
			t.Fatalf("cannot edit the original post: %+v %v", before, err)
		}
		after, err := edit.RecordDelivered(t.Context(), deliverydb.RecordDeliveredParams{
			OrgID: org, ID: id, Owner: "edit", Now: now, Version: before.DesiredVersion,
			MessageID: before.MessageID, TelegramChannelChatID: before.TelegramChannelChatID,
		})
		if err != nil || after.State != "delivered" || !after.PublishedAt.Time.Equal(before.PublishedAt.Time) {
			t.Fatalf("did not retain the original Publication: %+v %v", after, err)
		}
		if err := tx.Rollback(t.Context()); err != nil {
			t.Fatal(err)
		}
		// An old writer can set an identical number. This is a new
		// unverified assignment even at Destination version one.
		e.exec(t, `UPDATE deliveries SET thread_anchor_id='91'`)
		check(false, true)
		e.exec(t, `UPDATE destinations SET version=2,updated_at='2026-12-08'`)
		check(true, true)
		// The save is strictly between start and completion. A username
		// and even an unchanged post number prove neither address.
		e.exec(t, `UPDATE destinations SET version=3,updated_at='2026-12-09 12:00:00+00',
			telegram_channel_chat_id=-100333,telegram_discussion_chat_id=-100444`)
		check(true, true)
		e.exec(t, `UPDATE deliveries SET message_url='https://t.me/c/333/501'`)
		check(false, true)
		e.exec(t, `UPDATE deliveries SET message_url='https://t.me/c/333/502'`)
		check(true, true)
		e.exec(t, `UPDATE deliveries SET telegram_channel_chat_id=-100333,telegram_discussion_chat_id=-100444`)
		check(false, false)
		// A previous writer clears the message for a new Publication. It
		// cannot carry those bindings over to the late success of its send.
		e.exec(t, `UPDATE deliveries SET message_id=NULL,message_url=NULL,publication_started_at='2026-12-11'`)
		e.exec(t, `UPDATE destinations SET version=4,updated_at='2026-12-12',telegram_channel_chat_id=-100555`)
		e.exec(t, `UPDATE deliveries SET message_id='501',published_at='2026-12-13',message_url='https://t.me/alerts/501'`)
		if e.count(t, `SELECT count(*) FROM deliveries WHERE telegram_channel_chat_id IS NULL AND telegram_discussion_chat_id IS NULL AND telegram_thread_revision=0`) != 1 {
			t.Fatal("an old writer inherited the preceding Publication")
		}
		check(true, true)
	})
}

// A preparation release can create the Organization and lose a support-1
// registration before the new drain trigger exists. No group is needed.
func TestIntegrationProfileActivationMigration(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, 95))
		e.exec(t, `INSERT INTO message_profile_drain(registered, refreshed_at) VALUES (true, '-infinity');
			INSERT INTO replicas(replica_id, version, key_ids, started_at, refreshed_at, message_profile_phase)
			VALUES ('retired','dev','{}','2026-10-01','2026-10-02',1);
			DELETE FROM replicas WHERE replica_id = 'retired'`)
		if e.count(t, `SELECT count(*) FROM message_profile_drain WHERE registered AND refreshed_at = '-infinity'`) != 1 {
			t.Fatal("expected an unobserved removal before expansion")
		}
		const column = `SELECT count(*) FROM information_schema.columns WHERE table_name = 'message_profile_upgrade'
			AND ((column_name = 'writer_since' AND is_nullable = 'YES')
				OR (column_name = 'claim_revision' AND is_nullable = 'NO'))`
		const guards = `SELECT count(*) FROM pg_trigger WHERE tgenabled = 'O'
			AND tgname IN ('profile_result_guard','missing_presentation','message_profile_registration_history')`
		for pass := range 2 {
			if e.count(t, column) != 0 || e.count(t, guards) != 0 {
				t.Fatal("activation objects before expansion")
			}
			e.step(t, 1)
			if e.count(t, column) != 2 || e.count(t, guards) != 5 ||
				e.count(t, `SELECT count(*) FROM message_profile_upgrade WHERE NOT preexisting
					AND phase = 'backfill' AND writer_since IS NULL AND claim_revision = 0`) != 1 {
				t.Fatal("existing installation skipped the new drain")
			}
			if pass == 0 {
				e.step(t, -1)
			}
		}
		e.exec(t, `INSERT INTO replicas(replica_id, version, key_ids, started_at, refreshed_at, message_profile_phase)
			VALUES ('old','dev','{}','2026-10-01','2026-10-02',0), ('preparing','dev','{}','2026-10-01','2026-10-03',1);
			DELETE FROM replicas WHERE replica_id = 'old'`)
		if e.count(t, `SELECT count(*) FROM message_profile_drain WHERE refreshed_at = '2026-10-02'`) != 1 {
			t.Fatal("lost the last support-0 refresh")
		}
		e.exec(t, `DELETE FROM replicas WHERE replica_id = 'preparing'`)
		if e.count(t, `SELECT count(*) FROM message_profile_drain WHERE refreshed_at = '2026-10-03'`) != 1 ||
			e.count(t, `SELECT count(*) FROM message_profile_upgrade WHERE writer_since IS NULL`) != 1 {
			t.Fatal("a support-1 removal skipped or started the new interval")
		}
		start := time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC)
		args := keyringdb.RecordReplicaParams{
			ReplicaID: "current", Version: "dev", KeyIds: []string{"key"}, StartedAt: start, RefreshedAt: start,
		}
		for _, phase := range []int32{1, 2, 2} {
			args.MessageProfilePhase = phase
			if err := keyringdb.New(e.d.Pool).RecordReplica(t.Context(), args); err != nil {
				t.Fatal(err)
			}
			args.RefreshedAt = args.RefreshedAt.Add(time.Minute)
		}
		if e.count(t, `SELECT count(*) FROM message_profile_drain WHERE refreshed_at = '2026-10-05 00:00:00+00'`) != 1 ||
			e.count(t, `SELECT count(*) FROM message_profile_upgrade
				WHERE writer_since = '2026-10-05 00:01:00+00' AND phase = 'backfill'`) != 1 {
			t.Fatal("replacement lost the prior refresh or restarted the support-2 interval")
		}
		e.exec(t, `INSERT INTO organizations (public_id, name, time_zone, severity_label, severity_mapping,
			severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days,
			retention_alert_details_days, retention_alert_group_summaries_days, retention_audit_log_days, totp_required,
			oidc_token_grace_seconds, created_at, updated_at)
			SELECT 'RG0000000000AB', 'New', time_zone, severity_label, severity_mapping,
			severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days,
			retention_alert_details_days, retention_alert_group_summaries_days, retention_audit_log_days, totp_required,
			oidc_token_grace_seconds, created_at, updated_at FROM organizations`)
		if e.count(t, `SELECT count(*) FROM message_profile_upgrade u JOIN organizations o ON o.id = u.org_id
			WHERE o.name = 'New' AND u.writer_since = '-infinity' AND u.phase = 'backfill'`) != 1 ||
			e.count(t, `SELECT count(*) FROM message_profile_drain WHERE refreshed_at = '2026-10-05 00:00:00+00'`) != 1 {
			t.Fatal("a new Organization must still observe the shared drain")
		}
		e.exec(t, `UPDATE message_profile_upgrade SET phase = 'active'`)
		const queue = `INSERT INTO profile_template_results
			(org_id, attempt, alert_group_id, route_id, profile_id, content_revision, legacy, revision,
			 document_hash, rendered_at, outcomes)
			SELECT id, 1, 1, 1, 'profile', 1, true, 0, repeat('a', 32)::bytea, created_at, '[]'
			FROM organizations`
		_, err := e.d.Pool.Exec(t.Context(), queue)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.ConstraintName != "message_profile_writer_check" {
			t.Fatalf("unmarked template result: %v", err)
		}
		e.exec(t, "BEGIN; SET LOCAL muster.message_profile_writer = '2'; "+queue+"; COMMIT")
		if e.count(t, "SELECT count(*) FROM profile_template_results") != 2 {
			t.Fatal("missing marked template result")
		}
	})
}

// The last support-2 replica may already be gone when the editor history
// trigger is installed. C-44 is active and its writer must keep working.
func TestIntegrationTestDestinationsMigration(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		e := newMigrationEnv(t, s, versionBefore(t, 96))
		e.exec(t, `INSERT INTO connections (org_id,public_id,type,name,mattermost_server_url,
			bot_token_ciphertext,bot_token_key_id,bot_token_updated_at,limiter_limit,limiter_per_seconds,created_at,updated_at)
			SELECT id,'CNAAAAAAAAAAA1','mattermost','bot','https://mm.example.org',
				'x','k1',created_at,1000,1,created_at,created_at FROM organizations;
			INSERT INTO destinations (org_id,public_id,type,name,connection_id,mattermost_team_id,
				mattermost_channel_id,mentions,limiter_limit,limiter_per_seconds,health,created_at,updated_at)
			SELECT org_id,'DSAAAAAAAAAAA1','mattermost','ops',id,'team','ch','{}',1000,1,'healthy',created_at,created_at
			FROM connections;
			INSERT INTO destinations (org_id,public_id,type,name,webhook_mode,webhook_events_config,
				signing_secret_ciphertext,signing_secret_key_id,signing_secret_updated_at,mentions,limiter_limit,
				limiter_per_seconds,health,created_at,updated_at)
			SELECT id,'DSAAAAAAAAAAA2','webhook','hook','events','{}','\x00','k1',created_at,'{}',1,1,
				'healthy',created_at,created_at FROM organizations;
			UPDATE message_profile_upgrade SET phase='active'`)
		var orgID int64
		if err := e.d.Pool.QueryRow(ctx, "SELECT id FROM organizations").Scan(&orgID); err != nil {
			t.Fatal(err)
		}
		registrations := keyringdb.New(e.d.Pool)
		start := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
		r := keyringdb.RecordReplicaParams{
			ReplicaID: "previous", Version: "dev", KeyIds: []string{"key"}, StartedAt: start, RefreshedAt: start, MessageProfilePhase: 2,
		}
		const columns = `SELECT count(*) FROM information_schema.columns
			WHERE (table_name = 'destinations' AND column_name = 'is_test')
			   OR (table_name = 'message_profile_upgrade' AND column_name IN ('editor_ready','editor_since'))
			   OR (table_name = 'message_profile_drain' AND column_name IN ('editor_claim_revision','editor_legacy_at'))`
		const guards = `SELECT count(*) FROM pg_trigger WHERE tgenabled = 'O'
			AND tgname IN ('replica_editor_history','editor_retained_claim','replica_profile_drain')`
		for pass := range 2 {
			if e.count(t, columns) != 0 || e.count(t, guards) != 0 ||
				e.count(t, `SELECT count(*) FROM pg_trigger WHERE tgname='message_profile_drain' AND tgenabled='O'`) != 1 {
				t.Fatal("editor state or missing profile drain on schema 95")
			}
			if err := registrations.RecordReplica(ctx, r); err != nil {
				t.Fatal(err)
			}
			if pass == 1 {
				// Repeat with no remaining record to seed the new history.
				if err := registrations.DeleteReplica(ctx, r.ReplicaID); err != nil {
					t.Fatal(err)
				}
			}
			e.step(t, 1)
			if e.count(t, columns) != 5 || e.count(t, guards) != 4 ||
				e.count(t, `SELECT count(*) FROM destinations WHERE NOT is_test`) != 2 ||
				e.count(t, `SELECT count(*) FROM message_profile_upgrade CROSS JOIN message_profile_drain
					WHERE phase='active' AND NOT editor_ready AND editor_since IS NULL AND editor_legacy_at='-infinity'`) != 1 {
				t.Fatal("lost active profiles, marked an existing Destination or skipped the initial drain")
			}
			_, err := e.d.Pool.Exec(ctx, "UPDATE destinations SET is_test=true WHERE type='webhook'")
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.ConstraintName != "destinations_test_messenger_check" {
				t.Fatalf("marked Outgoing webhook: %v", err)
			}
			e.exec(t, `UPDATE destinations SET is_test=true WHERE type='mattermost';
				UPDATE destinations SET name='renamed',version=version+1 WHERE type='mattermost'`)
			if e.count(t, "SELECT count(*) FROM destinations WHERE name='renamed' AND is_test") != 1 {
				t.Fatal("previous writer cleared the marker")
			}
			if pass == 0 {
				// The original upsert predates the new trigger. Only its
				// removal after expansion can preserve this refresh.
				if err := registrations.DeleteReplica(ctx, r.ReplicaID); err != nil {
					t.Fatal(err)
				}
				if e.count(t, `SELECT count(*) FROM message_profile_upgrade CROSS JOIN message_profile_drain
					WHERE editor_legacy_at='2026-10-05 12:00:00+00' AND editor_since IS NULL`) != 1 {
					t.Fatal("lost pre-expansion refresh on removal")
				}
				e.step(t, -1)
			}
		}

		// The first support-3 registration starts one interval. Removing
		// and re-registering that replica must not reset the cutoff.
		r.ReplicaID, r.MessageProfilePhase = "current", 3
		r.StartedAt = start.Add(time.Hour)
		for _, delta := range []time.Duration{0, time.Minute} {
			r.RefreshedAt = r.StartedAt.Add(delta)
			if err := registrations.RecordReplica(ctx, r); err != nil {
				t.Fatal(err)
			}
			if delta == 0 {
				if err := registrations.DeleteReplica(ctx, r.ReplicaID); err != nil {
					t.Fatal(err)
				}
			}
		}
		for _, offset := range []time.Duration{-time.Microsecond, 0} {
			ok, err := editordb.New(e.d.Pool).EditorActivationCandidate(ctx, editordb.EditorActivationCandidateParams{
				OrgID: orgID, ReplicaID: r.ReplicaID, LiveSince: r.StartedAt.Add(offset),
			})
			if err != nil || ok != (offset == 0) {
				t.Fatalf("initial editor drain at offset %s: eligible %t, %v", offset, ok, err)
			}
		}
	})
}

// The application can keep writing the 0096 marker throughout this
// expansion. Reversing 0097 discards bindings, never the marked target.
func TestIntegrationMessageTestSessionsMigration(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := newMigrationEnv(t, s, versionBefore(t, 97))
		e.exec(t, `INSERT INTO connections (org_id,public_id,type,name,mattermost_server_url,
			bot_token_ciphertext,bot_token_key_id,bot_token_updated_at,limiter_limit,limiter_per_seconds,created_at,updated_at)
			SELECT id,'CNAAAAAAAAAAA1','mattermost','bot','https://mm.example.org',
				'x','k1',created_at,1000,1,created_at,created_at FROM organizations;
			INSERT INTO destinations (org_id,public_id,type,name,connection_id,mattermost_team_id,
				mattermost_channel_id,mentions,limiter_limit,limiter_per_seconds,health,is_test,created_at,updated_at)
			SELECT org_id,'DSAAAAAAAAAAA1','mattermost','ops',id,'team','ch','{}',1000,1,'healthy',true,created_at,created_at
			FROM connections;
			UPDATE message_profile_upgrade SET phase='active'`)
		check := func(version, tables int) {
			t.Helper()
			if e.count(t, "SELECT version FROM schema_migrations WHERE NOT dirty") != version ||
				e.count(t, `SELECT count(*) FROM pg_class WHERE relkind='r' AND relname IN
					('message_test_sessions','message_test_posts','message_test_operations')`) != tables ||
				e.count(t, `SELECT count(*) FROM message_profile_upgrade u JOIN destinations d ON d.org_id=u.org_id
					WHERE d.is_test AND u.phase='active' AND NOT u.editor_ready AND u.editor_since='-infinity'`) != 1 {
				t.Fatalf("expected schema %d, %d editor tables, a retained marker and a closed editor gate", version, tables)
			}
		}
		for pass := range 2 {
			check(96, 0)
			e.step(t, 1)
			check(97, 3)
			if e.count(t, `SELECT (SELECT count(*) FROM message_test_sessions)
				+ (SELECT count(*) FROM message_test_posts) + (SELECT count(*) FROM message_test_operations)`) != 0 {
				t.Fatal("expansion created editor work")
			}
			e.exec(t, `UPDATE destinations SET version=version+1 WHERE is_test;
				INSERT INTO message_test_sessions(org_id,public_id,actor_kind,actor_id,editor_id,
					destination_id,destination_public_id,destination_version,connection_id,connection_version,
					channel,team_id,chat_id,discussion_chat_id,binding_key_id,binding_digest,source_access,created_at,last_activity_at)
				SELECT d.org_id,'MSAAAAAAAAAAA1','user',1,'editor',d.id,d.public_id,d.version,c.id,c.version,
					d.type,d.mattermost_team_id,d.mattermost_channel_id,'','key',sha256('binding'),'{}',d.created_at,d.created_at
				FROM destinations d JOIN connections c ON d.connection_id=c.id AND d.org_id=c.org_id;
				INSERT INTO message_test_operations(org_id,session_id,public_id,operation_key,request_digest,content_digest,
					source_access,intent,slot,root_generation,slot_revision,accepted_at,audit_context)
				SELECT org_id,id,'MTAAAAAAAAAAA1','first',sha256('request'),sha256('draft'),'{}','create','root',0,0,created_at,'{}'
				FROM message_test_sessions`)
			if e.count(t, "SELECT count(*) FROM message_test_operations WHERE state='accepted' AND started_at IS NULL") != 1 {
				t.Fatal("the expanded schema lost an accepted operation")
			}
			if pass == 0 {
				e.step(t, -1)
			}
		}
	})
}

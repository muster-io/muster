// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package keyring

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	groupsdb "github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/keyring/dbgen"
	profiledb "github.com/muster-io/muster/internal/messageprofiles/dbgen"
	editordb "github.com/muster-io/muster/internal/messagetests/dbgen"
)

const editorOrganization = `INSERT INTO organizations (public_id, name, time_zone, severity_label, severity_mapping,
	severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days,
	retention_alert_details_days, retention_alert_group_summaries_days, retention_audit_log_days, totp_required,
	oidc_token_grace_seconds, created_at, updated_at)
	VALUES ('RG0000000000AA', 'Muster', 'UTC', 'severity', '[]', '[]', true, '{}', 14, 90, 730, 365, 'nobody',
	604800, '2026-10-05', '2026-10-05')`

// Only these disposable databases have a replica advertising support 3.
// Exercise the same registration statement as a running support-2 writer.
type editorInstallation struct {
	t    *testing.T
	pool *pgxpool.Pool
	org  int64
	now  time.Time
}

func newEditorBackfill(t *testing.T, s dbtest.Server) *editorInstallation {
	t.Helper()
	e := &editorInstallation{t: t, pool: openMigrated(t, s).Pool, now: time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)}
	ctx := t.Context()
	if err := e.pool.QueryRow(ctx, editorOrganization+" RETURNING id").Scan(&e.org); err != nil {
		t.Fatal(err)
	}
	return e
}

func newEditorInstallation(t *testing.T, s dbtest.Server) *editorInstallation {
	t.Helper()
	e, ctx := newEditorBackfill(t, s), t.Context()
	e.record("current")
	e.candidate(false)
	if _, err := editordb.New(e.pool).LockEditorActivation(ctx, e.org); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("editor activation during profile backfill: %v", err)
	}
	e.write("UPDATE message_profile_upgrade SET phase='active' WHERE org_id=$1", e.org)
	e.ready(false)
	e.candidate(true)
	return e
}

func (e *editorInstallation) registration(id string, support int32) dbgen.RecordReplicaParams {
	return dbgen.RecordReplicaParams{
		ReplicaID: id, Version: "dev", KeyIds: []string{"key"}, StartedAt: e.now, RefreshedAt: e.now, MessageProfilePhase: support,
	}
}

func (e *editorInstallation) record(id string) {
	e.t.Helper()
	if err := dbgen.New(e.pool).RecordReplica(e.t.Context(), e.registration(id, MessageTestPhase)); err != nil {
		e.t.Fatal(err)
	}
}

func (e *editorInstallation) write(sql string, args ...any) {
	e.t.Helper()
	ctx := e.t.Context()
	if err := db.Write(ctx, e.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	}); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
}

func (e *editorInstallation) ready(want bool) {
	e.t.Helper()
	ctx := e.t.Context()
	if ok, err := profiledb.New(e.pool).ProfilesReady(ctx, e.org); err != nil || !ok {
		e.t.Fatalf("lost active profiles: %t, %v", ok, err)
	}
	if ok, err := editordb.New(e.pool).MessageTestsReady(ctx, e.org); err != nil || ok != want {
		e.t.Fatalf("editor readiness = %t, %v, want %t", ok, err, want)
	}
}

func (e *editorInstallation) candidate(want bool) {
	e.t.Helper()
	ok, err := editordb.New(e.pool).EditorActivationCandidate(e.t.Context(), editordb.EditorActivationCandidateParams{
		OrgID: e.org, LiveSince: e.now.Add(-LiveExpiry), ReplicaID: "current",
	})
	if err != nil || ok != want {
		e.t.Fatalf("editor candidate = %t, %v, want %t", ok, err, want)
	}
}

func (e *editorInstallation) lock(ctx context.Context, tx pgx.Tx) error {
	_, err := editordb.New(tx).LockEditorActivation(ctx, e.org)
	return err
}

func (e *editorInstallation) fence() int64 {
	e.t.Helper()
	ctx := e.t.Context()
	var revision int64
	if err := db.Write(ctx, e.pool, func(tx pgx.Tx) error {
		var err error
		revision, err = editordb.New(tx).LockEditorActivation(ctx, e.org)
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
	return revision
}

func (e *editorInstallation) scan() editordb.RetainedEditorClaimsRow {
	e.t.Helper()
	held, err := e.retained(e.fence())
	if err != nil {
		e.t.Fatal(err)
	}
	return held
}

func (e *editorInstallation) retained(revision int64) (editordb.RetainedEditorClaimsRow, error) {
	return editordb.New(e.pool).RetainedEditorClaims(e.t.Context(), editordb.RetainedEditorClaimsParams{
		OrgID: e.org, RealNow: e.now, LiveSince: e.now.Add(-LiveExpiry), FenceRevision: revision,
	})
}

// The caller holds the phase lock. Use a fresh statement after the wait.
func (e *editorInstallation) activate(tx pgx.Tx, held editordb.RetainedEditorClaimsRow, want int64) {
	e.t.Helper()
	n, err := editordb.New(tx).ActivateMessageTests(e.t.Context(), editordb.ActivateMessageTestsParams{
		OrgID: e.org, RealNow: e.now, LiveSince: e.now.Add(-LiveExpiry), ReplicaID: "current",
		ClaimRevision: held.ClaimRevision, Retained: held.Retained,
	})
	if err != nil || n != want {
		e.t.Fatalf("activation affected %d rows, %v, want %d", n, err, want)
	}
}

func (e *editorInstallation) attempt(held editordb.RetainedEditorClaimsRow, want int64) {
	e.t.Helper()
	ctx := e.t.Context()
	if err := db.Write(ctx, e.pool, func(tx pgx.Tx) error {
		if err := e.lock(ctx, tx); err != nil {
			return err
		}
		e.activate(tx, held, want)
		return nil
	}); err != nil {
		e.t.Fatal(err)
	}
	e.ready(want == 1)
}

func (e *editorInstallation) begin() pgx.Tx {
	e.t.Helper()
	ctx := e.t.Context()
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = tx.Rollback(context.WithoutCancel(ctx)) })
	if err := db.MarkWriter(ctx, tx); err != nil {
		e.t.Fatal(err)
	}
	return tx
}

// Observe the exact waiter on the owning connection. The timeout only
// bounds a broken test. No lease or lock ordering depends on wall time.
func (e *editorInstallation) race(owner pgx.Tx, commit bool, action func(context.Context, pgx.Tx) error) pgx.Tx {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(e.t.Context(), 10*time.Second)
	defer cancel()
	waiter := e.begin()
	pid := int64(waiter.Conn().PgConn().PID())
	done := make(chan error, 1)
	go func() { done <- action(ctx, waiter) }()
	for {
		var waiting bool
		if err := owner.QueryRow(ctx, "SELECT pg_backend_pid()=ANY(pg_blocking_pids($1::int4))", pid).Scan(&waiting); err != nil {
			cancel()
			e.t.Fatalf("observe phase lock: %v, waiter: %v", err, <-done)
		}
		if waiting {
			break
		}
		select {
		case err := <-done:
			e.t.Fatalf("statement did not wait for the phase: %v", err)
		default:
		}
	}
	// A waiter on the phase must not already own the singleton. In
	// particular the old support-0 removal trigger must run after the
	// key-share lock, or activation and removal can deadlock.
	if _, err := owner.Exec(ctx, "SELECT singleton FROM message_profile_drain FOR UPDATE NOWAIT"); err != nil {
		cancel()
		e.t.Fatalf("waiter locked the drain before the phase: %v, waiter: %v", err, <-done)
	}
	finish := owner.Rollback
	if commit {
		finish = owner.Commit
	}
	if err := finish(ctx); err != nil {
		cancel()
		e.t.Fatalf("release phase lock: %v, waiter: %v", err, <-done)
	}
	if err := <-done; err != nil {
		e.t.Fatal(err)
	}
	return waiter
}

// A presentation sweep can be waiting for a summary owned by a caller
// that also updates replicas. All these writes must commit before the
// batch releases its NO KEY UPDATE lock.
func TestIntegrationEditorBackfill(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e, ctx := newEditorBackfill(t, s), t.Context()
		e.write("UPDATE message_profile_upgrade SET editor_since=NULL WHERE org_id=$1", e.org)
		e.write("INSERT INTO message_profile_dirty(org_id,source,source_id) VALUES($1,'organization',$1)", e.org)
		e.write(`INSERT INTO replicas(replica_id,version,key_ids,started_at,refreshed_at)
			VALUES ('legacy','old','{}',$1,$1), ('leaving','old','{}',$1,$1)`, e.now)
		current := e.registration("current", MessageProfilePhase)
		if err := dbgen.New(e.pool).RecordReplica(ctx, current); err != nil {
			t.Fatal(err)
		}
		batch := e.begin()
		if _, err := groupsdb.New(batch).LockPresentationBatch(ctx, e.org); err != nil {
			t.Fatal(err)
		}
		// Changing only the displayed label touches neither the phase
		// contents nor the shared registration history.
		history := e.begin()
		if _, err := history.Exec(ctx, "SELECT singleton FROM message_profile_drain FOR UPDATE"); err != nil {
			t.Fatal(err)
		}
		tx := e.begin()
		if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout='2s'"); err != nil {
			t.Fatal(err)
		}
		if tag, err := tx.Exec(ctx, "UPDATE replicas SET version='dev'"); err != nil || tag.RowsAffected() != 3 {
			t.Fatalf("display label during backfill: %v, %v", tag, err)
		}
		if err := history.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		e.now = e.now.Add(KeyRecordRefresh)
		current.RefreshedAt = e.now
		q := dbgen.New(tx)
		if err := q.RecordReplica(ctx, current); err != nil {
			t.Fatalf("support-2 refresh during backfill: %v", err)
		}
		e.now = e.now.Add(KeyRecordRefresh)
		if _, err := tx.Exec(ctx, "UPDATE replicas SET refreshed_at=$1 WHERE replica_id='legacy'", e.now); err != nil {
			t.Fatal(err)
		}
		if err := q.DeleteReplica(ctx, "legacy"); err != nil {
			t.Fatal(err)
		}
		if err := q.RecordReplica(ctx, e.registration("current", MessageTestPhase)); err != nil {
			t.Fatalf("support-3 replacement during backfill: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		var preserved bool
		err := batch.QueryRow(ctx, `SELECT u.editor_since IS NULL AND NOT u.editor_ready
			AND h.registered AND h.editor_legacy_at=$2 AND h.refreshed_at=$2
			FROM message_profile_upgrade u CROSS JOIN message_profile_drain h
			WHERE u.org_id=$1 AND h.singleton`, e.org, e.now).Scan(&preserved)
		if err != nil || !preserved {
			t.Fatalf("profile and editor drains during backfill: %v, %v", preserved, err)
		}
		if err := batch.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		owner := e.begin()
		if _, err := owner.Exec(ctx, "SELECT org_id FROM message_profile_upgrade WHERE org_id=$1 FOR UPDATE", e.org); err != nil {
			t.Fatal(err)
		}
		leaving := e.race(owner, true, func(ctx context.Context, tx pgx.Tx) error {
			return dbgen.New(tx).DeleteReplica(ctx, "leaving")
		})
		if err := leaving.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		e.write("DELETE FROM message_profile_dirty WHERE org_id=$1", e.org)
		e.write("UPDATE message_profile_upgrade SET phase='active' WHERE org_id=$1", e.org)
		e.now = e.now.Add(KeyRecordRefresh)
		e.record("current")
		e.now = e.now.Add(LiveExpiry - time.Microsecond)
		e.record("current")
		e.candidate(false)
		e.attempt(e.scan(), 0)
		e.now = e.now.Add(time.Microsecond)
		e.candidate(true)
		e.attempt(e.scan(), 1)
	})
}

func TestIntegrationEditorRegistration(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e, ctx := newEditorInstallation(t, s), t.Context()
		registrations := dbgen.New(e.pool)
		// An old process can still refresh through its original upsert,
		// including on conflict and after the previous registration expired.
		old := e.registration("previous", 2)
		if err := registrations.RecordReplica(ctx, old); err != nil {
			t.Fatal(err)
		}
		e.candidate(false)
		e.now = e.now.Add(KeyRecordRefresh)
		old.RefreshedAt = e.now
		if err := registrations.RecordReplica(ctx, old); err != nil {
			t.Fatal(err)
		}
		e.record("previous")
		if err := registrations.DeleteReplica(ctx, "previous"); err != nil {
			t.Fatal(err)
		}
		e.now = old.RefreshedAt.Add(LiveExpiry - time.Microsecond)
		e.record("current")
		e.candidate(false)
		e.attempt(e.scan(), 0)
		e.now = e.now.Add(time.Microsecond)
		e.candidate(true)
		held := e.scan()
		if err := registrations.DeleteReplica(ctx, "current"); err != nil {
			t.Fatal(err)
		}
		e.record("other")
		e.candidate(false)
		e.attempt(held, 0)
		e.record("current")
		e.attempt(e.scan(), 1)
		e.candidate(false)
		if _, err := editordb.New(e.pool).LockEditorActivation(ctx, e.org); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("repeat activation: %v", err)
		}
		// A restart after commit keeps the gate open. A C-44 process
		// returning with the same display label closes it, without
		// permitting a support-1 writer through the active profile fence.
		if err := registrations.DeleteReplica(ctx, "current"); err != nil {
			t.Fatal(err)
		}
		e.record("current")
		e.ready(true)
		old.RefreshedAt = e.now
		aborted := e.begin()
		if err := dbgen.New(aborted).RecordReplica(ctx, old); err != nil {
			t.Fatal(err)
		}
		if ready, err := editordb.New(aborted).MessageTestsReady(ctx, e.org); err != nil || ready {
			t.Fatalf("returning replica did not close the local gate: %t, %v", ready, err)
		}
		e.ready(true)
		if err := aborted.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		e.ready(true)
		if err := registrations.RecordReplica(ctx, old); err != nil {
			t.Fatal(err)
		}
		e.ready(false)
		e.write("UPDATE organizations SET name='updated' WHERE id=$1", e.org)
		err := registrations.RecordReplica(ctx, e.registration("preparing", 1))
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.ConstraintName != "message_profile_replica_check" {
			t.Fatalf("support 1 after profile activation: %v", err)
		}
		if err := registrations.DeleteReplica(ctx, old.ReplicaID); err != nil {
			t.Fatal(err)
		}
		e.candidate(false)
		e.now = e.now.Add(LiveExpiry)
		e.record("current")
		e.candidate(true)
		e.attempt(held, 0) // the earlier scan cannot cross an open and close
		e.attempt(e.scan(), 1)
	})
}

func TestIntegrationEditorSwitchOrder(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e, ctx := newEditorInstallation(t, s), t.Context()
		previous := e.registration("previous", 2)
		register := func(ctx context.Context, tx pgx.Tx) error {
			return dbgen.New(tx).RecordReplica(ctx, previous)
		}
		// Registration and removal commit first. Even with an empty live
		// set of old replicas the waiter must observe the last refresh.
		for _, commit := range []bool{false, true} {
			held := e.scan()
			owner := e.begin()
			if err := register(ctx, owner); err != nil {
				t.Fatal(err)
			}
			if err := dbgen.New(owner).DeleteReplica(ctx, previous.ReplicaID); err != nil {
				t.Fatal(err)
			}
			waiter := e.race(owner, commit, e.lock)
			if commit {
				e.activate(waiter, held, 0)
			} else {
				e.activate(waiter, held, 1)
				e.ready(false)
			}
			if err := waiter.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			e.ready(false)
		}
		e.now = e.now.Add(LiveExpiry)
		e.record("current")
		previous.RefreshedAt = e.now
		// Switch first. The waiting old upsert sees the committed switch
		// and closes the gate in its own transaction. A session admission
		// already waiting for that transaction must see the closed gate.
		for _, commit := range []bool{false, true} {
			held := e.scan()
			owner := e.begin()
			if err := e.lock(ctx, owner); err != nil {
				t.Fatal(err)
			}
			e.activate(owner, held, 1)
			e.ready(false)
			registration := e.race(owner, commit, register)
			e.ready(commit)
			if !commit {
				// The switch rolled back. KEY SHARE already excludes a
				// new switch and a reader can see the still closed gate.
				readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				ok, err := editordb.New(e.pool).LockMessageTestGate(readCtx, e.org)
				cancel()
				if err != nil || ok {
					t.Fatalf("closed gate after rollback: %t, %v", ok, err)
				}
				if err := registration.Rollback(ctx); err != nil {
					t.Fatal(err)
				}
				continue
			}
			var admitted bool
			admission := e.race(registration, commit, func(ctx context.Context, tx pgx.Tx) error {
				var err error
				admitted, err = editordb.New(tx).LockMessageTestGate(ctx, e.org)
				return err
			})
			if admitted {
				t.Fatal("session crossed a returning support-2 registration")
			}
			if err := admission.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			e.ready(false)
		}
		e.candidate(false)
	})
}

func TestIntegrationEditorPreparation(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e, ctx := newEditorInstallation(t, s), t.Context()
		held := e.scan()
		// Even an eligible caller cannot switch with an unmarked writer.
		if err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
			if err := e.lock(ctx, tx); err != nil {
				return err
			}
			e.activate(tx, held, 0)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		e.write("INSERT INTO message_profile_dirty(org_id,source,source_id) VALUES($1,'organization',$1)", e.org)
		e.candidate(false)
		e.attempt(held, 0)
		e.write("DELETE FROM message_profile_dirty WHERE org_id=$1", e.org)
		e.write(`INSERT INTO open_group_updates(org_id,kind,requested_at)
			VALUES($1,'organization_message_settings',$2)`, e.org, e.now)
		e.attempt(held, 0)
		until := e.now.Add(time.Minute)
		e.write(`UPDATE open_group_updates SET presentation_work=true,leased_by='current/stale-scan',
			lease_until=$2 WHERE org_id=$1`, e.org, until)
		e.attempt(held, 0)
		e.write("UPDATE open_group_updates SET leased_by='current' WHERE org_id=$1", e.org)
		e.write(`INSERT INTO integrations (org_id, public_id, name, connection_mode, static_labels,
			duplicate_window_seconds, heartbeat_enabled, heartbeat_timeout_seconds, heartbeat_state, created_at, updated_at)
			VALUES($1,'NT0000000000MW','am-prod','webhook_only','{}',45,false,300,'not_configured',$2,$2)`, e.org, e.now)
		e.write(`INSERT INTO ingest_claims(org_id,integration_id,lease_owner,lease_until)
			SELECT org_id,id,'missing/stale-scan',$2 FROM integrations WHERE org_id=$1`, e.org, until)
		e.attempt(held, 0)
		e.write("UPDATE ingest_claims SET lease_owner='current/stale-scan' WHERE org_id=$1", e.org)
		e.attempt(held, 1)
	})
}

func (e *editorInstallation) seedDelivery() {
	e.t.Helper()
	e.write(`INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
		grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
		storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
		reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at, message_labels)
		SELECT id, 'RT0000000000GP', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', true, 900,
			false, 60, 60, false, created_at, updated_at, '{}' FROM organizations;
		INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels,
			group_key_values, group_key_sha256, title, common_labels, common_annotations, integration_ids, status,
			severity_level, urgent, created_at, last_changed_at)
		SELECT org_id,'AG0000000000AT',1,id,'{alertname}','{}',sha256('1'),'t','{}','{}','{}','firing','warning',
			false,created_at,updated_at FROM routes;
		INSERT INTO alert_group_presentations(org_id,alert_group_id,legacy,route_id,route_revision,
			organization_revision,profile_id,profile_revision,content_revision,format_version,document)
		SELECT org_id,id,true,route_id,1,1,'legacy',1,1,1,
			'{"channels":{"mattermost":{},"telegram":{},"slack":{},"bridge":{}}}' FROM alert_groups;
		INSERT INTO connections (org_id,public_id,type,name,mattermost_server_url,
			bot_token_ciphertext,bot_token_key_id,bot_token_updated_at,limiter_limit,limiter_per_seconds,created_at,updated_at)
		SELECT id,'CNAAAAAAAAAAA1','mattermost','bot','https://mm.example.org',
			'x','k1',created_at,1000,1,created_at,created_at FROM organizations;
		INSERT INTO destinations (org_id,public_id,type,name,connection_id,mattermost_team_id,
			mattermost_channel_id,mentions,limiter_limit,limiter_per_seconds,health,created_at,updated_at)
		SELECT org_id,'DSAAAAAAAAAAA1','mattermost','ops',id,'team','ch','{}',1000,1,'healthy',created_at,created_at
		FROM connections;
		INSERT INTO deliveries(org_id,destination_id,alert_group_id,state,next_attempt_at,created_at,updated_at)
		SELECT g.org_id,d.id,g.id,'pending',g.created_at,g.created_at,g.created_at
		FROM alert_groups g JOIN destinations d ON d.org_id=g.org_id`)
}

// Candidate A opens after B's first lock. A writer admitted in that
// interval can still be finishing when a previous replica closes the gate.
// B must never adopt A's revision or use a scan from the earlier cycle.
func TestIntegrationEditorActivationCycle(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e, ctx := newEditorInstallation(t, s), t.Context()
		e.seedDelivery()
		e.record("departing")
		held := e.scan()
		second := e.fence()
		e.attempt(held, 1)
		refuseScan := func(revision int64) {
			t.Helper()
			if _, err := e.retained(revision); !errors.Is(err, pgx.ErrNoRows) {
				t.Fatalf("accepted scan at revision %d: %v", revision, err)
			}
		}
		refuseScan(second)
		refuseScan(held.ClaimRevision + 1) // even the current revision is invalid while open

		writer := e.begin()
		until := e.now.Add(2 * LiveExpiry)
		if _, err := writer.Exec(ctx, `UPDATE deliveries SET state='withheld', lease_owner='departing',
			lease_until=$2 WHERE org_id=$1`, e.org, until); err != nil {
			t.Fatal(err)
		}
		q := dbgen.New(e.pool)
		if err := q.DeleteReplica(ctx, "departing"); err != nil {
			t.Fatal(err)
		}
		if err := q.RecordReplica(ctx, e.registration("previous", MessageProfilePhase)); err != nil {
			t.Fatal(err)
		}
		e.ready(false)
		refuseScan(second) // the uncommitted retained claim is still invisible
		if err := writer.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := q.DeleteReplica(ctx, "previous"); err != nil {
			t.Fatal(err)
		}
		e.now = e.now.Add(LiveExpiry)
		e.record("current")
		e.candidate(true)
		e.attempt(held, 0)
		refuseScan(e.fence()) // a fresh scan sees the missing owner
		e.now = until
		e.record("current")
		refuseScan(second)
		e.attempt(e.scan(), 1)
	})
}

func TestIntegrationEditorRetainedClaims(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e, ctx := newEditorInstallation(t, s), t.Context()
		e.seedDelivery()
		until := e.now.Add(time.Minute)
		e.write("UPDATE deliveries SET lease_owner='missing',lease_until=$2 WHERE org_id=$1", e.org, until)
		e.attempt(e.scan(), 0)
		e.write("UPDATE deliveries SET lease_owner='current' WHERE org_id=$1", e.org)
		// A claim moves out of the pending index after the first fence.
		// The scan sees the old pending row. If the change commits, only
		// the revision can tell the final check that its scan is obsolete.
		for _, commit := range []bool{false, true} {
			revision := e.fence()
			owner := e.begin()
			if _, err := owner.Exec(ctx, `UPDATE deliveries SET state='withheld', lease_owner='gone'
				WHERE org_id=$1`, e.org); err != nil {
				t.Fatal(err)
			}
			held, err := e.retained(revision)
			if err != nil {
				t.Fatal(err)
			}
			waiter := e.race(owner, commit, e.lock)
			if commit {
				e.activate(waiter, held, 0)
			} else {
				e.activate(waiter, held, 1)
			}
			if err := waiter.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			e.ready(false)
		}
		if _, err := e.retained(e.fence()); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("retained claim without a live owner: %v", err)
		}
		e.record("departing")
		e.write("UPDATE deliveries SET lease_owner='departing' WHERE org_id=$1", e.org)
		held := e.scan()
		owner := e.begin()
		if err := dbgen.New(owner).DeleteReplica(ctx, "departing"); err != nil {
			t.Fatal(err)
		}
		waiter := e.race(owner, true, e.lock)
		e.activate(waiter, held, 0)
		if err := waiter.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		e.write("UPDATE deliveries SET lease_owner='current' WHERE org_id=$1", e.org)
		held = e.scan()
		e.write(`INSERT INTO thread_replies(org_id,delivery_id,alert_group_id,destination_id,event,event_seqs,
			loudness,state,next_attempt_at,created_at,lease_owner,lease_until)
			SELECT org_id,id,alert_group_id,destination_id,'alerts_added','{1}','quiet','dropped',$2,$2,'gone',$3
			FROM deliveries WHERE org_id=$1`, e.org, e.now, until)
		e.attempt(held, 0)
		if _, err := e.retained(e.fence()); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("retained reply without a live owner: %v", err)
		}
		e.now = until
		held = e.scan()
		until = e.now.Add(time.Minute)
		e.write(`INSERT INTO timers(org_id,alert_group_id,kind,deadline,created_at,updated_at,lease_owner,lease_until)
			SELECT org_id,id,'reminder',$2,$2,$2,'gone',$3 FROM alert_groups WHERE org_id=$1`, e.org, e.now, until)
		e.attempt(held, 0)
		e.write("UPDATE timers SET lease_owner='current' WHERE org_id=$1", e.org)
		e.write("UPDATE deliveries SET lease_until=$2 WHERE org_id=$1", e.org, until)
		e.write("UPDATE thread_replies SET state='pending',lease_until=$2 WHERE org_id=$1", e.org, until)
		e.attempt(e.scan(), 0)
		e.write("UPDATE thread_replies SET lease_owner='current' WHERE org_id=$1", e.org)
		held = e.scan()
		e.attempt(held, 1)
		// Opening increments the revision once. Ordinary work after the
		// switch must leave both this revision and C-44's revision alone.
		e.write("UPDATE deliveries SET state='retired' WHERE org_id=$1", e.org)
		e.write("UPDATE thread_replies SET state='dropped' WHERE org_id=$1", e.org)
		var unchanged bool
		err := e.pool.QueryRow(ctx, `SELECT u.claim_revision=0 AND h.editor_claim_revision=$2
			FROM message_profile_upgrade u CROSS JOIN message_profile_drain h
			WHERE u.org_id=$1 AND h.singleton`, e.org, held.ClaimRevision+1).Scan(&unchanged)
		if err != nil || !unchanged {
			t.Fatalf("active writer changed a claim revision: %v", err)
		}
	})
}

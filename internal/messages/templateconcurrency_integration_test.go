// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package messages

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/db/dbtest"
)

// The owning backend can observe a waiter without a third connection or
// guessing how long the other session takes to get to its locking statement.
func waitProfileLock(ctx context.Context, t *testing.T, owner pgx.Tx, pid int64) {
	t.Helper()
	for {
		var waiting bool
		if err := owner.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_locks
 WHERE NOT granted AND ($1::bigint=0 OR pid=$1)
 AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`, pid).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
	}
}

func (f *profileFixture) transaction(ctx context.Context) pgx.Tx {
	f.t.Helper()
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = tx.Rollback(context.WithoutCancel(f.t.Context())) })
	return tx
}

func TestIntegrationProfileSnapshotLocks(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		f := newProfileFixture(t, s)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		f.exec("INSERT INTO alert_group_counters(org_id) VALUES($1) ON CONFLICT DO NOTHING", f.org)
		first, second := f.transaction(ctx), f.transaction(ctx)
		// Both Snapshots have acquired FOR SHARE on the Route. Only the first
		// holds the number counter, exactly as when grouping two new Alerts.
		for _, tx := range []pgx.Tx{first, second} {
			if _, err := tx.Exec(ctx, "SELECT id FROM routes WHERE org_id=$1 AND id=$2 FOR SHARE", f.org, f.route); err != nil {
				t.Fatal(err)
			}
		}
		const lock = "SELECT last_number FROM alert_group_counters WHERE org_id=$1 FOR UPDATE"
		if _, err := first.Exec(ctx, lock, f.org); err != nil {
			t.Fatal(err)
		}
		pid := int64(second.Conn().PgConn().PID())
		done := make(chan error, 1)
		go func() {
			_, err := second.Exec(ctx, lock, f.org)
			if err == nil {
				err = second.Commit(ctx)
			}
			done <- err
		}()
		waitProfileLock(ctx, t, first, pid)
		a := f.start(templatePart{"mattermost", "", TemplateRootMessage})
		if err := f.r.QueueProfileAttempt(ctx, first, a); err != nil {
			t.Fatal(err)
		}
		if err := first.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		f.drain(1)
	})
}

func TestIntegrationProfileNoticeDuringEdit(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		f := newProfileFixture(t, s)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		key := templatePart{"mattermost", "", TemplateAckTimeoutNotice}
		f.finish(f.start(key), 1)
		late := f.start()
		late.record(key, f.pin.AckTimeout, false)
		f.queue(late)
		editor := f.transaction(ctx)
		if _, err := editor.Exec(ctx, "SELECT id FROM alert_groups WHERE org_id=$1 AND id=$2 FOR NO KEY UPDATE", f.org, f.group); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			n, err := f.r.ApplyProfileResults(ctx, 1, func(context.Context, DBTX, int64, time.Time, string) error { return fmt.Errorf("unexpected Timeline") })
			if err == nil && n != 1 {
				err = fmt.Errorf("consumed %d results", n)
			}
			done <- err
		}()
		waitProfileLock(ctx, t, editor, 0)
		if _, err := editor.Exec(ctx, `INSERT INTO alert_group_presentation_changes(org_id,alert_group_id,work_route_id,desired_revision,fields,document)
 SELECT org_id,alert_group_id,route_id,1,'{"language":"ru"}',document FROM alert_group_presentations WHERE org_id=$1`, f.org); err != nil {
			t.Fatal(err)
		}
		if err := editor.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if f.number("SELECT count(*) FROM profile_template_failures WHERE org_id=$1 AND since IS NOT NULL AND slot='ack_timeout_notice'", f.org) != 1 {
			t.Fatal("late success cleared notice across edit")
		}
	})
}

func TestIntegrationProfileReplicaOrder(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		f := newProfileFixture(t, s)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		key := templatePart{"telegram", "", TemplateRootMessage}
		first := f.start(key)
		success := f.start()
		success.record(key, f.pin.Root, false)
		f.queue(first)
		f.queue(success)
		// Start another poll after the first update but before its commit.
		// It must skip both the claimed result and its later recovery.
		n, err := f.r.ApplyProfileResults(ctx, 1, func(ctx context.Context, _ DBTX, _ int64, _ time.Time, _ string) error {
			count, err := f.r.ApplyProfileResults(ctx, 1, nil)
			if err != nil {
				return err
			}
			if count != 0 {
				return fmt.Errorf("second replica applied %d results", count)
			}
			return nil
		})
		if err != nil || n != 1 || f.number("SELECT count(*) FROM profile_template_failures WHERE org_id=$1 AND since IS NOT NULL", f.org) != 1 {
			t.Fatalf("lost first result: %d %v", n, err)
		}
		f.drain(0)
		f.finish(first, 0)
		if f.number("SELECT count(*) FROM profile_template_failures WHERE org_id=$1 AND since IS NOT NULL", f.org) != 0 {
			t.Fatal("replayed failure resurrected warning")
		}
	})
}

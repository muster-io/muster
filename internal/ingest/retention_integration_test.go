// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package ingest_test

import (
	"context"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/ingest/dbgen"
	"github.com/muster-io/muster/internal/integrations"
)

// TestIntegrationDeleteExpiredAlertsBatchOnce is #741 for DeleteExpiredAlerts: over a backlog of more than two
// batches, on a table analyzed before and after it arrived, the statement deletes exactly its batch of the
// Organization's Alerts resolved before the cutoff, also planned as a nested loop over the table it deletes from,
// choosing its batch once; Alerts resolved later, firing ones and those of another Organization stay.
func TestIntegrationDeleteExpiredAlertsBatchOnce(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		e := setup(t, s)
		var other int64
		if err := e.d.Pool.QueryRow(ctx, `INSERT INTO organizations (public_id, name, time_zone, severity_label,
			severity_mapping, severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days,
			retention_alert_details_days, retention_alert_group_summaries_days, retention_audit_log_days,
			totp_required, oidc_token_grace_seconds, created_at, updated_at)
			VALUES ('RG0000000000BB', 'Other', 'UTC', 'severity', '[]', '[]', true, '{}', 14, 90, 730, 365, 'nobody',
			604800, $1, $1) RETURNING id`, t0).Scan(&other); err != nil {
			t.Fatal(err)
		}
		if err := integrations.EnsureBuiltin(ctx, integrations.NewStore(e.d.Pool), other, t0); err != nil {
			t.Fatal(err)
		}
		cutoff := t0.Add(-90 * 24 * time.Hour)
		// Alerts numbered from first, of the built-in Integration of org: resolved at resolved, or firing.
		alerts := func(org int64, first, n int, resolved *time.Time) {
			t.Helper()
			status, reason := "resolved", any("resolved")
			if resolved == nil {
				status, reason = "firing", nil
			}
			if _, err := e.d.Pool.Exec(ctx, `INSERT INTO alerts (org_id, integration_id, fingerprint, labels,
				annotations, status, starts_at, fired_at, first_seen_at, last_seen_at, resolved_at, resolve_reason,
				updated_at)
				SELECT $1, (SELECT id FROM integrations WHERE org_id = $1 ORDER BY id LIMIT 1), 'fp-' || i,
					jsonb_build_object('alertname', 'A' || i), '{}', $2, $3, $3, $3, $3, $4, $5, $3
				FROM generate_series($6::int, $6::int + $7::int - 1) AS i`,
				org, status, cutoff.Add(-10*24*time.Hour), resolved, reason, first, n); err != nil {
				t.Fatal(err)
			}
		}
		old, recent := cutoff.Add(-24*time.Hour), cutoff.Add(24*time.Hour)
		count := func(q dbtest.Querier, sql string, args ...any) int64 {
			t.Helper()
			var n int64
			if err := q.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
			return n
		}
		expired := `SELECT count(*) FROM alerts WHERE org_id = $1 AND status = 'resolved' AND resolved_at < $2`
		dbtest.DeletesBatchOnce(t, e.d.Pool, []string{"alerts"},
			func() {
				alerts(e.orgID, 1, 7, &old)
				alerts(e.orgID, 8, 2, &recent)
				alerts(e.orgID, 10, 1, nil)
				alerts(other, 11, 3, &old)
			},
			func(q dbtest.Querier) int64 { return count(q, expired, e.orgID, cutoff) },
			func(q dbtest.Querier) int64 {
				return count(q, `SELECT count(*) FROM alerts WHERE org_id = $1 AND (status = 'firing'
					OR resolved_at >= $2)`, e.orgID, cutoff) + count(q, expired, other, cutoff)
			},
			func(ctx context.Context, q dbtest.Querier, batch int32) (int64, error) {
				return dbgen.New(q).DeleteExpiredAlerts(ctx, dbgen.DeleteExpiredAlertsParams{OrgID: e.orgID,
					Cutoff: cutoff, BatchSize: batch})
			})
	})
}

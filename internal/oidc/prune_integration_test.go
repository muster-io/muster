// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package oidc_test

import (
	"context"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/db/dbtest"
	oidcdb "github.com/muster-io/muster/internal/oidc/dbgen"
)

// TestIntegrationPruneAuthRequestsBatchOnce is #741 for PruneAuthRequests: over a backlog of more than two batches, on
// a table analyzed before and after it arrived, the statement deletes exactly its batch of the Organization's requests
// that expired, also planned as a nested loop over the table it deletes from, choosing its batch once; requests still
// running and those of another Organization stay.
func TestIntegrationPruneAuthRequestsBatchOnce(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		w := setup(t, s)
		now := t0.Add(time.Hour)
		count := func(q dbtest.Querier, sql string, args ...any) int64 {
			t.Helper()
			var n int64
			if err := q.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
			return n
		}
		var other int64
		if err := w.d.Pool.QueryRow(ctx, `INSERT INTO organizations (public_id, name, time_zone, severity_label,
			severity_mapping, severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days,
			retention_alert_details_days, retention_alert_group_summaries_days, retention_audit_log_days,
			totp_required, oidc_token_grace_seconds, created_at, updated_at)
			VALUES ('RG0000000000BB', 'Other', 'UTC', 'severity', '[]', '[]', true, '{}', 14, 90, 730, 365, 'nobody',
			604800, $1, $1) RETURNING id`, t0).Scan(&other); err != nil {
			t.Fatal(err)
		}
		// Sign-in requests numbered from first, created 20 minutes before now, that expire at expires.
		requests := func(org int64, first, n int, expires time.Time) {
			t.Helper()
			if _, err := w.d.Pool.Exec(ctx, `INSERT INTO oidc_auth_requests (state_hash, org_id, purpose, nonce,
				code_verifier_ciphertext, code_verifier_key_id, created_at, expires_at)
				SELECT sha256(('state' || i)::bytea), $1, 'sign_in', 'nonce' || i, '\x00', 'k1', $2, $3
				FROM generate_series($4::int, $4::int + $5::int - 1) AS i`,
				org, now.Add(-20*time.Minute), expires, first, n); err != nil {
				t.Fatal(err)
			}
		}
		expired := `SELECT count(*) FROM oidc_auth_requests WHERE org_id = $1 AND expires_at < $2`
		dbtest.DeletesBatchOnce(t, w.d.Pool, []string{"oidc_auth_requests"},
			func() {
				requests(w.orgID, 1, 7, now.Add(-10*time.Minute))
				requests(w.orgID, 8, 2, now.Add(10*time.Minute))
				requests(other, 10, 3, now.Add(-10*time.Minute))
			},
			func(q dbtest.Querier) int64 { return count(q, expired, w.orgID, now) },
			func(q dbtest.Querier) int64 {
				return count(q, `SELECT count(*) FROM oidc_auth_requests WHERE org_id = $1 AND expires_at >= $2`,
					w.orgID, now) + count(q, expired, other, now)
			},
			func(ctx context.Context, q dbtest.Querier, batch int32) (int64, error) {
				return oidcdb.New(q).PruneAuthRequests(ctx, oidcdb.PruneAuthRequestsParams{OrgID: w.orgID,
					Before: now, BatchSize: batch})
			})
	})
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package groups_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/integrations"
	"github.com/muster-io/muster/internal/routing"
)

// pruneEnv is the database of setup with a second Organization, its built-in Integration and its Default route.
type pruneEnv struct {
	*env
	other int64
	// n numbers the rows it inserts.
	n int
}

func setupPrune(t *testing.T, s dbtest.Server) *pruneEnv {
	t.Helper()
	ctx := t.Context()
	p := &pruneEnv{env: setup(t, s)}
	if err := p.d.Pool.QueryRow(ctx, `INSERT INTO organizations (public_id, name, time_zone, severity_label,
		severity_mapping, severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days,
		retention_alert_details_days, retention_alert_group_summaries_days, retention_audit_log_days,
		totp_required, oidc_token_grace_seconds, created_at, updated_at)
		VALUES ('RG0000000000BB', 'Other', 'UTC', 'severity', '[]', '[]', true, '{}', 14, 90, 730, 365, 'nobody',
		604800, $1, $1) RETURNING id`, t0).Scan(&p.other); err != nil {
		t.Fatal(err)
	}
	if err := integrations.EnsureBuiltin(ctx, integrations.NewStore(p.d.Pool), p.other, t0); err != nil {
		t.Fatal(err)
	}
	if err := routing.EnsureDefault(ctx, routing.NewStore(p.d.Pool), p.other, t0); err != nil {
		t.Fatal(err)
	}
	return p
}

// group inserts a summary row of org on its Default route with the title, resolved at resolved or firing, and returns
// its id.
func (p *pruneEnv) group(t *testing.T, org int64, title string, resolved *time.Time) int64 {
	t.Helper()
	p.n++
	status, by, reason, created := "firing", any(nil), any(nil), t0.Add(-200*24*time.Hour)
	if resolved != nil {
		status, by, reason, created = "resolved", "system", "resolved", resolved.Add(-time.Hour)
	}
	var id int64
	if err := p.d.Pool.QueryRow(t.Context(), `INSERT INTO alert_groups (org_id, public_id, number, route_id,
		group_key_labels, group_key_values, group_key_sha256, title, summary, common_labels, common_annotations,
		integration_ids, status, severity_level, urgent, resolved_at, resolved_by_kind, resolve_reason, created_at,
		last_changed_at)
		VALUES ($1, $2, $3, (SELECT id FROM routes WHERE org_id = $1 AND is_default), '{alertname}', '{}',
		        sha256(convert_to($2::text, 'UTF8')), $4, '', '{}', '{}',
		        ARRAY[(SELECT id FROM integrations WHERE org_id = $1 ORDER BY id LIMIT 1)], $5, 'warning', false, $6,
		        $7, $8, $9, $9)
		RETURNING id`, org, fmt.Sprintf("AGPR%010d", p.n), 500000+p.n, title, status, resolved, by, reason,
		created).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// alert inserts a resolved Alert of the built-in Integration of org and returns its id.
func (p *pruneEnv) alert(t *testing.T, org int64) int64 {
	t.Helper()
	p.n++
	at := t0.Add(-200 * 24 * time.Hour)
	var id int64
	if err := p.d.Pool.QueryRow(t.Context(), `INSERT INTO alerts (org_id, integration_id, fingerprint, labels,
		annotations, status, starts_at, fired_at, first_seen_at, last_seen_at, resolved_at, resolve_reason, updated_at)
		VALUES ($1, (SELECT id FROM integrations WHERE org_id = $1 ORDER BY id LIMIT 1), $2, '{"alertname":"A"}', '{}',
		        'resolved', $3, $3, $3, $3, $3, 'resolved', $3)
		RETURNING id`, org, fmt.Sprintf("fp-%d", p.n), at).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// member inserts a new Alert of org inside the Alert Group: firing when ended is nil, resolved at ended otherwise.
func (p *pruneEnv) member(t *testing.T, org, group int64, ended *time.Time) {
	t.Helper()
	state, reason := "firing", any(nil)
	if ended != nil {
		state, reason = "resolved", "resolved"
	}
	at := t0.Add(-200 * 24 * time.Hour)
	if _, err := p.d.Pool.Exec(t.Context(), `INSERT INTO alert_group_alerts (org_id, alert_group_id, alert_id,
		episode, state, joined_at, starts_at, annotations, ended_at, resolve_reason)
		VALUES ($1, $2, $3, 1, $4, $5, $5, '{}', $6, $7)`, org, group, p.alert(t, org), state, at, ended,
		reason); err != nil {
		t.Fatal(err)
	}
}

// run inserts a run of an Escalation chain that ran out on the Alert Group, with steps made at at, and returns its id.
func (p *pruneEnv) run(t *testing.T, org, group int64, steps int, at time.Time) int64 {
	t.Helper()
	p.n++
	var id int64
	if err := p.d.Pool.QueryRow(t.Context(), `INSERT INTO escalation_runs (org_id, public_id, alert_group_id,
		chain_name, sources, steps, state, generation, started_at, ended_at)
		VALUES ($1, $2, $3, 'devops', '[{"kind":"route"}]', '[]', 'ran_out', 1, $4, $4) RETURNING id`,
		org, fmt.Sprintf("ERPR%010d", p.n), group, at).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := p.d.Pool.Exec(t.Context(), `INSERT INTO escalation_run_steps (org_id, run_id, seq, number, kind, at,
		outcome)
		SELECT $1, $2, i, 1, 'wait', $3, 'made' FROM generate_series(1, $4::int) AS i`, org, id, at,
		steps); err != nil {
		t.Fatal(err)
	}
	return id
}

func (p *pruneEnv) countOn(t *testing.T, q dbtest.Querier, sql string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := q.QueryRow(t.Context(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// TestIntegrationRetentionBatchOnce is #741 for the three statements of the retention of Alert Groups: over a backlog
// of more than two batches, on tables analyzed before and after it arrived, each deletes exactly its batch of the
// Organization's rows past the cutoff, also planned as a nested loop over the table it deletes from, choosing its
// batch once; the rows the statement must keep and those of another Organization stay.
func TestIntegrationRetentionBatchOnce(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		cutoff := t0.Add(-90 * 24 * time.Hour)
		old, recent := cutoff.Add(-24*time.Hour), cutoff.Add(24*time.Hour)

		t.Run("DeleteExpiredMemberships", func(t *testing.T) {
			p := setupPrune(t, s)
			ended := `SELECT count(*) FROM alert_group_alerts WHERE org_id = $1 AND state <> 'firing'
				AND ended_at < $2`
			dbtest.DeletesBatchOnce(t, p.d.Pool, []string{"alert_group_alerts"},
				func() {
					g := p.group(t, p.orgID, "resolved", &old)
					for range 7 {
						p.member(t, p.orgID, g, &old)
					}
					// Kept: Alerts that ended after the cutoff and one still firing.
					for range 2 {
						p.member(t, p.orgID, g, &recent)
					}
					p.member(t, p.orgID, p.group(t, p.orgID, "firing", nil), nil)
					og := p.group(t, p.other, "other", &old)
					for range 3 {
						p.member(t, p.other, og, &old)
					}
				},
				func(q dbtest.Querier) int64 { return p.countOn(t, q, ended, p.orgID, cutoff) },
				func(q dbtest.Querier) int64 {
					return p.countOn(t, q, `SELECT count(*) FROM alert_group_alerts WHERE org_id = $1
						AND (state = 'firing' OR ended_at >= $2)`, p.orgID, cutoff) +
						p.countOn(t, q, ended, p.other, cutoff)
				},
				func(ctx context.Context, q dbtest.Querier, batch int32) (int64, error) {
					return dbgen.New(q).DeleteExpiredMemberships(ctx, dbgen.DeleteExpiredMembershipsParams{
						OrgID: p.orgID, Cutoff: cutoff, BatchSize: batch})
				})
		})

		t.Run("DeleteExpiredRunSteps", func(t *testing.T) {
			p := setupPrune(t, s)
			stepAt := old.Add(-time.Hour)
			var kept []int64
			expired := `SELECT count(*) FROM escalation_run_steps x
				JOIN escalation_runs r ON r.org_id = x.org_id AND r.id = x.run_id
				JOIN alert_groups g ON g.org_id = r.org_id AND g.id = r.alert_group_id
				WHERE x.org_id = $1 AND x.at < $2 AND g.status = 'resolved' AND g.resolved_at < $2`
			dbtest.DeletesBatchOnce(t, p.d.Pool, []string{"escalation_run_steps", "escalation_runs", "alert_groups"},
				func() {
					p.run(t, p.orgID, p.group(t, p.orgID, "resolved", &old), 7, stepAt)
					// Kept: the steps of an Alert Group resolved after the cutoff, and of one still firing, made
					// before it.
					kept = []int64{p.run(t, p.orgID, p.group(t, p.orgID, "resolved later", &recent), 2, stepAt),
						p.run(t, p.orgID, p.group(t, p.orgID, "firing", nil), 1, stepAt)}
					p.run(t, p.other, p.group(t, p.other, "other", &old), 3, stepAt)
				},
				func(q dbtest.Querier) int64 { return p.countOn(t, q, expired, p.orgID, cutoff) },
				func(q dbtest.Querier) int64 {
					return p.countOn(t, q, `SELECT count(*) FROM escalation_run_steps WHERE org_id = $1
						AND run_id = ANY($2)`, p.orgID, kept) + p.countOn(t, q, expired, p.other, cutoff)
				},
				func(ctx context.Context, q dbtest.Querier, batch int32) (int64, error) {
					return dbgen.New(q).DeleteExpiredRunSteps(ctx, dbgen.DeleteExpiredRunStepsParams{
						OrgID: p.orgID, Cutoff: cutoff, BatchSize: batch})
				})
		})

		t.Run("DeleteExpiredGroups", func(t *testing.T) {
			p := setupPrune(t, s)
			expired := `SELECT count(*) FROM alert_groups e WHERE e.org_id = $1 AND e.status = 'resolved'
				AND e.resolved_at < $2 AND NOT EXISTS (SELECT 1 FROM alert_group_alerts m
					WHERE m.org_id = $1 AND m.moved_to_alert_group_id = e.id)`
			dbtest.DeletesBatchOnce(t, p.d.Pool, []string{"alert_groups", "alert_group_alerts"},
				func() {
					for range 7 {
						p.group(t, p.orgID, "doomed", &old)
					}
					// Kept: summary rows resolved after the cutoff, a firing one, and one resolved before it that an
					// Alert inside the firing one names as where it moved.
					for range 2 {
						p.group(t, p.orgID, "kept", &recent)
					}
					firing := p.group(t, p.orgID, "kept", nil)
					target := p.group(t, p.orgID, "kept", &old)
					if _, err := p.d.Pool.Exec(t.Context(), `INSERT INTO alert_group_alerts (org_id, alert_group_id,
						alert_id, episode, state, joined_at, starts_at, annotations, ended_at, moved_to_alert_group_id)
						VALUES ($1, $2, $3, 1, 'moved', $4, $4, '{}', $4, $5)`, p.orgID, firing, p.alert(t, p.orgID),
						recent, target); err != nil {
						t.Fatal(err)
					}
					for range 3 {
						p.group(t, p.other, "other", &old)
					}
				},
				func(q dbtest.Querier) int64 { return p.countOn(t, q, expired, p.orgID, cutoff) },
				func(q dbtest.Querier) int64 {
					return p.countOn(t, q, `SELECT count(*) FROM alert_groups WHERE org_id = $1 AND title = 'kept'`,
						p.orgID) + p.countOn(t, q, expired, p.other, cutoff)
				},
				func(ctx context.Context, q dbtest.Querier, batch int32) (int64, error) {
					return dbgen.New(q).DeleteExpiredGroups(ctx, dbgen.DeleteExpiredGroupsParams{OrgID: p.orgID,
						Cutoff: cutoff, BatchSize: batch})
				})
		})
	})
}

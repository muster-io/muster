// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package messagetests

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/db/dbtest/migrated"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/organization"
)

func TestMain(m *testing.M) {
	os.Exit(dbtest.Main(context.Background(), m))
}

// The same three reads as TestTargetConfirmation, but with an actual
// credential and target. Pause before the next read or the final proof.
func TestIntegrationTargetExpiry(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		for _, tc := range []struct {
			name  string
			reads int
		}{{"personal_token", 1}, {"session", 3}} {
			t.Run(tc.name, func(t *testing.T) {
				ctx := t.Context()
				pool, err := pgxpool.New(ctx, migrated.NewDatabase(t, server))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(pool.Close)
				f := mattermostFixture(t)
				f.svc.Pool = pool
				business := f.svc.Business.(*clock.Manual)
				seedCredential(t, pool, f, tc.name == "session")
				owner, err := pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = owner.Rollback(ctx) }()
				waited := make(chan error, 1)
				f.path.after = func() {
					if f.fake.count() != tc.reads {
						return
					}
					f.path.after = nil
					tag, err := owner.Exec(ctx, `SELECT id FROM destinations
						WHERE org_id=$1 AND public_id=$2 FOR UPDATE`, f.svc.OrgID, f.req.DestinationID)
					if err != nil || tag.RowsAffected() != 1 {
						t.Fatalf("lock Destination: %v, %v", tag, err)
					}
					go func() { waited <- expireDuringWait(ctx, pool, owner, business) }()
				}
				target, err := f.svc.Preview(ctx, f.req)
				if f.path.after != nil {
					t.Fatalf("stopped before the Destination wait: %v", err)
				}
				if waitErr := <-waited; waitErr != nil {
					t.Fatal(waitErr)
				}
				if !errors.Is(err, messageprofiles.Denied("destinations:test")) || target != (Target{}) || f.fake.count() != tc.reads {
					t.Fatalf("expiry after %d reads: %v, got %d reads and target=%t", tc.reads, err, f.fake.count(), target != (Target{}))
				}
			})
		}
	})
}

func expireDuringWait(ctx context.Context, pool *pgxpool.Pool, owner pgx.Tx, business *clock.Manual) error {
	limited, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		var waiting bool
		err := pool.QueryRow(limited, `SELECT EXISTS (SELECT FROM pg_stat_activity
			WHERE datname=current_database() AND wait_event_type='Lock' AND $1::int4=ANY(pg_blocking_pids(pid))
			AND strpos(query,'LockMessageTestDestination')>0)`, int64(owner.Conn().PgConn().PID())).Scan(&waiting)
		if err != nil {
			return errors.Join(err, owner.Rollback(ctx))
		}
		if waiting {
			business.Advance(time.Minute)
			return owner.Rollback(ctx)
		}
	}
}

func seedCredential(t *testing.T, pool *pgxpool.Pool, f *fixture, session bool) {
	t.Helper()
	ctx, now := t.Context(), f.svc.Business.Now()
	if err := organization.Ensure(ctx, organization.NewStore(pool), logging.New(f.log, logging.LevelInfo), now); err != nil {
		t.Fatal(err)
	}
	org := f.svc.OrgID
	id := func(sql string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := pool.QueryRow(ctx, sql+" RETURNING id", args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	c := &f.db.c
	c.ID = id(`INSERT INTO connections(org_id,public_id,type,name,mattermost_server_url,bot_token_ciphertext,
		bot_token_key_id,bot_token_updated_at,limiter_limit,limiter_per_seconds,created_at,updated_at)
		VALUES ($1,$2,'mattermost','probe',$3,$4,$5,$6,100,1,$6,$6)`,
		org, c.PublicID, c.MattermostServerUrl.String, c.BotTokenCiphertext, c.BotTokenKeyID.String, now)
	exec(`INSERT INTO destinations(org_id,public_id,type,name,connection_id,mattermost_team_id,mattermost_channel_id,
		mentions,limiter_limit,limiter_per_seconds,health,created_at,updated_at)
		VALUES ($1,$2,'mattermost','ops',$3,'team','alerts','{}',100,1,'healthy',$4,$4)`, org, f.req.DestinationID, c.ID, now)
	user := id(`INSERT INTO users(org_id,public_id,login,name,role,source,status,created_at,updated_at)
		VALUES ($1,$2,'editor','editor','admin','local','active',$3,$3)`, org, f.req.Actor.PublicID, now)
	f.req.Actor = audit.User(user, f.req.Actor.PublicID)
	expires := now.Add(time.Minute)
	if session {
		f.req.SessionID = id(`INSERT INTO sessions(org_id,public_id,user_id,token_hash,state,method,created_at,
			last_used_at,idle_expires_at,expires_at) VALUES ($1,'SN0000000000AA',$2,sha256('s'),'active','local',$3,$3,$4,$5)`,
			org, user, now, expires, now.Add(time.Hour))
		return
	}
	tokenID := id(`INSERT INTO api_tokens(org_id,public_id,kind,user_id,name,token_hash,created_at,expires_at)
		VALUES ($1,'PT0000000000AA','personal',$2,'test',sha256('t'),$3,$4)`, org, user, now, expires)
	exec(`INSERT INTO api_token_permissions(api_token_id,org_id,permission)
		SELECT $1,$2,unnest($3::text[])`, tokenID, org, f.db.grants)
	f.req.Actor = f.req.Actor.Via(tokenID, "test")
	f.req.SessionID = 0
}

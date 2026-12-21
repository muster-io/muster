// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/publicid"
)

type directTx struct {
	groups.DBTX
	insert, drop []any
	wake         []any
	ids          []string
	err          error
}

func (tx *directTx) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	if len(args) == 1 {
		tx.wake = args
	} else {
		tx.insert = args
	}
	return pgconn.CommandTag{}, tx.err
}

func (tx *directTx) Query(_ context.Context, _ string, args ...any) (pgx.Rows, error) {
	tx.drop = args
	return &directRows{ids: tx.ids}, tx.err
}

type directRows struct {
	pgx.Rows
	ids []string
	i   int
}

func (r *directRows) Close()     {}
func (r *directRows) Err() error { return nil }
func (r *directRows) Next() bool { return r.i < len(r.ids) }
func (r *directRows) Scan(dst ...any) error {
	*dst[0].(*int64) = int64(r.i + 10)
	*dst[1].(*string) = r.ids[r.i]
	*dst[2].(*string) = "CN000000000033"
	r.i++
	return nil
}

func TestQueueDirectAndDrop(t *testing.T) {
	var log bytes.Buffer
	at := time.Date(2026, 11, 20, 1, 0, 0, 0, time.UTC)
	s := &Service{orgID: 8, clock: clock.NewManual(at), log: logging.New(&log, logging.LevelInfo)}
	tx := &directTx{}
	ctx := t.Context()
	g := &groups.Group{ID: 9, PublicID: "AG000000000009"}
	m := DirectMessage{Group: g.ID, User: 987654, Link: 654321, Connection: 33, Run: 17, RuleRun: 13, GroupPublicID: g.PublicID,
		ConnectionPublicID: "CN000000000033", Critical: true}
	for _, page := range []int64{10, 11} {
		m.Page = page
		log.Reset()
		after, err := s.QueueDirect(ctx, tx, m)
		if err != nil || after == nil || log.Len() != 0 || len(tx.insert) != 11 || !slices.Equal(tx.wake, []any{Channel}) {
			t.Fatalf("queue: %v, %v, %s", tx.insert, err, log.String())
		}
		id, err := publicid.Parse(publicid.DirectMessage, tx.insert[1].(string))
		if err != nil || slices.Contains(tx.ids, id) || !slices.Equal(tx.insert, []any{s.orgID, id, page, g.ID, m.User, m.Link, m.Connection, m.Run, m.RuleRun, true, at}) {
			t.Fatalf("queue arguments %v: %v", tx.insert, err)
		}
		tx.ids = append(tx.ids, id)
		after(ctx)
		for _, want := range []string{"direct_message_queued", id, m.GroupPublicID, m.ConnectionPublicID} {
			if !strings.Contains(log.String(), want) {
				t.Errorf("missing %q in %s", want, log.String())
			}
		}
		if strings.Contains(log.String(), "987654") || strings.Contains(log.String(), "654321") {
			t.Errorf("person or link logged: %s", log.String())
		}
	}
	log.Reset()
	ids, after, err := s.DropForGroup(ctx, tx, g, at)
	if err != nil || after == nil || !slices.Equal(ids, []int64{10, 11}) || !slices.Equal(tx.drop, []any{at, s.orgID, g.ID}) || log.Len() != 0 {
		t.Fatalf("drop %v %v: %v", tx.drop, ids, err)
	}
	after(ctx)
	if strings.Count(log.String(), "direct_message_dropped") != 2 || !strings.Contains(log.String(), tx.ids[0]) || !strings.Contains(log.String(), tx.ids[1]) {
		t.Errorf("drop logs %s", log.String())
	}
	tx.ids = nil
	if ids, after, err := s.DropForGroup(ctx, tx, g, at); err != nil || len(ids) != 0 || after != nil {
		t.Errorf("empty: %v, %v", ids, err)
	}
	tx.err = errors.New("rollback")
	if after, err := s.QueueDirect(ctx, tx, m); !errors.Is(err, tx.err) || after != nil {
		t.Errorf("queue failure: %v", err)
	}
	if ids, after, err := s.DropForGroup(ctx, tx, g, at); !errors.Is(err, tx.err) || len(ids) != 0 || after != nil {
		t.Errorf("drop failure: %v, %v", ids, err)
	}
}

type editCapture struct {
	queries
	p   dbgen.CaptureDirectEditsParams
	err error
}

func (e *editCapture) CaptureDirectEdits(_ context.Context, p dbgen.CaptureDirectEditsParams) (int64, error) {
	e.p = p
	return 1, e.err
}

func TestDirectMessageCapture(t *testing.T) {
	at := time.Date(2026, 10, 1, 16, 0, 0, 0, time.UTC)
	q := &editCapture{}
	account, user := int64(1), int64(2)
	g := &groups.Group{ID: 3, LastChangedAt: at.Add(-time.Minute), Status: groups.StatusSnoozed, SnoozedByServiceAccount: &account, SnoozeUntil: &at}
	if n, err := captureDirectEdits(t.Context(), q, 4, g, at); n != 1 || err != nil || q.p.ActorServiceAccountID.Int64 != account || q.p.Until.Time != at || q.p.ActorUserID.Valid || !q.p.At.Equal(g.LastChangedAt) || !q.p.Due.Equal(at) || q.p.OrgID != 4 || q.p.AlertGroupID != 3 {
		t.Fatalf("snooze %+v %v", q.p, err)
	}
	g.Status, g.SnoozeUntil, g.OwnerUserID = groups.StatusAcknowledged, nil, &user
	if _, err := captureDirectEdits(t.Context(), q, 4, g, at); err != nil || q.p.ActorUserID.Int64 != user || q.p.Until.Valid || q.p.ActorServiceAccountID.Valid {
		t.Fatalf("ack %+v %v", q.p, err)
	}
	g.Status = groups.StatusResolved
	if _, err := captureDirectEdits(t.Context(), q, 4, g, at); err != nil || q.p.ActorUserID.Valid || q.p.ActorServiceAccountID.Valid {
		t.Fatalf("system resolve %+v %v", q.p, err)
	}
	q.err = errors.New("write failure")
	if _, err := captureDirectEdits(t.Context(), q, 4, g, at); !errors.Is(err, q.err) {
		t.Fatalf("error %v", err)
	}
	g.Status = groups.StatusFiring
	if n, err := captureDirectEdits(t.Context(), q, 4, g, at); n != 0 || err != nil {
		t.Fatalf("firing: %d %v", n, err)
	}
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery

import (
	"context"
	"fmt"
	"time"

	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/publicid"
)

// DirectMessage is the identity of a Page to queue. Its content is rendered only when sent.
type DirectMessage struct {
	Page, Group, User, Link, Connection, Run, RuleRun int64
	GroupPublicID, ConnectionPublicID                 string
	Critical                                          bool
}

// QueueDirect inserts a distinct row for every Page in the dispatcher's transaction.
// The returned log event belongs to the commit, not the attempt.
func (s *Service) QueueDirect(ctx context.Context, tx groups.DBTX, m DirectMessage) (func(context.Context), error) {
	id := publicid.New(publicid.DirectMessage)
	err := dbgen.New(tx).InsertDirectMessage(ctx, dbgen.InsertDirectMessageParams{
		OrgID: s.orgID, PublicID: id, PageID: m.Page, AlertGroupID: m.Group, UserID: m.User, LinkID: m.Link,
		ConnectionID: m.Connection, RunID: m.Run, RuleRunID: m.RuleRun, Critical: m.Critical, At: s.clock.Now().UTC(),
	})
	if err != nil {
		return nil, fmt.Errorf("insert direct message for page %d: %w", m.Page, err)
	}
	return func(ctx context.Context) {
		s.logDirect(ctx, logging.DirectMessageQueued, m.GroupPublicID, m.ConnectionPublicID, id)
	}, nil
}

// DropForGroup is called after the chains and rules of the locked Alert Group have been stopped.
// A leased row belongs to the attempt. A rule which finished before this stop may still have an unsent Page.
func (s *Service) DropForGroup(ctx context.Context, tx groups.DBTX, g *groups.Group, at time.Time) (
	[]int64, func(context.Context), error) {
	rows, err := dbgen.New(tx).DropDirectMessages(ctx, dbgen.DropDirectMessagesParams{
		OrgID: s.orgID, AlertGroupID: g.ID, At: at})
	if err != nil {
		return nil, nil, fmt.Errorf("drop direct messages of alert group #%d: %w", g.Number, err)
	}
	if len(rows) == 0 {
		return nil, nil, nil
	}
	pages := make([]int64, len(rows))
	for i, row := range rows {
		pages[i] = row.PageID
	}
	group := g.PublicID
	return pages, func(ctx context.Context) {
		for _, row := range rows {
			s.logDirect(ctx, logging.DirectMessageDropped, group, row.ConnectionPublicID, row.PublicID)
		}
	}, nil
}

func (s *Service) logDirect(ctx context.Context, event logging.Event, group, connection, id string) {
	if s.log != nil {
		s.log.Log(ctx, event, logging.F("public_id", id), logging.F("connection", connection), logging.F("group", group))
	}
}

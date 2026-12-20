// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package escalation

import (
	"context"
	"errors"
	"time"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/notificationrules"
	"github.com/muster-io/muster/internal/organization"
)

// DirectMessages queues Pages and drops unsent ones when escalation stops, through delivery.
type DirectMessages interface {
	QueueDirect(context.Context, groups.DBTX, delivery.DirectMessage) (func(context.Context), error)
	DropForGroup(context.Context, groups.DBTX, *groups.Group, time.Time) ([]int64, func(context.Context), error)
}

// DirectTargets reads the current link of a person's rule in the transaction of a live run or play.
type DirectTargets interface {
	DirectTarget(context.Context, notificationrules.DBTX, int64, string, bool) (notificationrules.DirectTarget, error)
}

// directTarget decides a live and a played action alike. A deleted link skips the action.
// An existing link that lost Page support makes a Page, but it cannot reach the person.
func directTarget(ctx context.Context, tx groups.DBTX, targets DirectTargets, user int64, link string, lock bool) (
	notificationrules.DirectTarget, error) {
	if targets == nil {
		return notificationrules.DirectTarget{}, errors.New("missing direct message target reader")
	}
	target, err := targets.DirectTarget(ctx, tx, user, link, lock)
	if reason := personSkipReason(target.UserStatus, target.UserRole); reason != "" {
		target.Reason = reason
	} else if target.Reason == notificationrules.ReasonBridgeNoDirectMessages {
		target.Reason = groups.PageNoAccountLink
	}
	return target, err
}

func (p *Pages) ruleDirect(ctx context.Context, tx groups.DBTX, g *groups.Group, page groups.StepPage,
	action notificationrules.RunAction, made *StepMade) error {
	t, err := directTarget(ctx, tx, p.links, action.User, action.AccountLinkID, true)
	if err != nil {
		return err
	}
	if t.Reason != "" && t.Reason != groups.PageNoAccountLink {
		made.Skips = append(made.Skips, groups.StepSkip{ChainEntry: page.ChainEntry, Reason: t.Reason,
			Person: &groups.PagedUser{ID: action.User}})
		return nil
	}
	page.People, page.RuleRun = []int64{action.User}, action.RuleRun
	page.Direct = &groups.StepDirect{Connection: groups.PageConnection{ID: t.ConnectionID,
		PublicID: t.ConnectionPublicID, Name: t.ConnectionName, Type: t.Messenger}}
	if t.Reason == "" {
		if p.directs == nil {
			return errors.New("missing direct message queue")
		}
		m := delivery.DirectMessage{Group: g.ID, GroupPublicID: g.PublicID, User: action.User,
			Link: t.LinkID, Connection: t.ConnectionID, ConnectionPublicID: t.ConnectionPublicID,
			Run: page.Run, RuleRun: page.RuleRun, Critical: g.Severity == organization.SeverityCritical}
		page.Direct.Queue = func(ctx context.Context, tx groups.DBTX, id int64) (func(context.Context), error) {
			m.Page = id
			return p.directs.QueueDirect(ctx, tx, m)
		}
	}
	made.Pages = append(made.Pages, page)
	return nil
}

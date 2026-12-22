// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"context"
	"errors"
	"net/http"

	"github.com/oapi-codegen/nullable"

	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/notificationrules"
)

type directHoldKey struct{}

var _ delivery.DirectMessenger = (*Adapter)(nil)

// SendDirect uses the key of the queued Page even without buttons. The
// bridge returns the original pair of ids when an earlier answer was lost.
func (a *Adapter) SendDirect(ctx context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	return a.direct(ctx, c, m, false)
}

// EditDirect replaces the content in the exact chat and removes the keyboard.
func (a *Adapter) EditDirect(ctx context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	return a.direct(ctx, c, m, true)
}

func (a *Adapter) direct(ctx context.Context, c delivery.Call, m delivery.DirectContent, edit bool) delivery.DirectOutcome {
	conn, err := a.Targets.BridgeConnection(ctx, m.ConnectionID)
	switch {
	case errors.Is(err, ErrNoTarget):
		return refusedDirect(groups.PageConnectionDeleted)
	case err != nil || conn.Version != m.ConnectionVersion:
		// Re-read the link and bot evidence under the next lease.
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient, NotSent: true}}
	}
	ctx = context.WithValue(ctx, directHoldKey{}, m.HoldBridge)
	conn.page = true
	i, r := a.Targets.BridgeInfo(ctx, conn, c.Class)
	if !r.OK() {
		return directOutcome(r, false)
	}
	current, stop := m.RecheckBridge(ctx)
	if stop != nil {
		return *stop
	}
	if current != nil {
		i = Info{Info: *current}
	}
	if !notificationrules.OffersPages(i.Info, m.BridgeInbound) {
		return refusedDirect(groups.PageNoAccountLink)
	}
	body, layout := pageLayout(m.Message, i)
	if body == "" {
		return refusedDirect(groups.PageDirectRefused)
	}
	if edit {
		return directOutcome(conn.Client.editPage(ctx, c.Class, m.MessageID, gen.EditDirectMessageInput{ChatId: m.ChatID, Body: body, Layout: layout}), false)
	}
	in := gen.DirectMessageInput{UserExternalId: m.Account, Body: body, Layout: &layout}
	bs := buttonsOf(m.Message, i)
	if len(bs) != len(m.Message.Buttons) {
		// The signed offer must match what the adapter sends.
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient, NotSent: true}}
	}
	if len(bs) > 0 {
		in.Buttons = &bs
	}
	sent, result := conn.Client.sendPage(ctx, c.Class, c.Key, in)
	out := directOutcome(result, true)
	if result.OK() {
		out.MessageID, out.ChatID, out.Replayed = sent.MessageId, *sent.ChatId, sent.Replayed
	}
	return out
}

// Delivery and muster bridge check send the same fitted Page to native and CommonMark renderers.
func pageLayout(m messages.Message, i Info) (string, gen.Layout) {
	body, l := m.DirectLayout(min(MaxDirectMessageLength, bodyLimit(i)))
	if body == "" {
		return "", gen.Layout{}
	}
	order := []gen.LayoutBlock{gen.LayoutBlockFields, gen.LayoutBlockText, gen.LayoutBlockLabels, gen.LayoutBlockAlerts}
	return body, gen.Layout{
		Number: int(l.Number), Title: l.Title, Status: gen.LayoutStatus{Key: gen.LayoutStatusKey(l.Status), Word: l.StatusWord},
		Order: &order, Fields: []gen.LayoutField{}, Labels: []gen.LayoutLabel{}, Alerts: nullable.NewNullNullable[gen.LayoutAlerts](),
		Notices: l.Notices, Assignees: []gen.LayoutPerson{}, Owner: nullable.NewNullNullable[gen.LayoutPerson](),
		Links: []gen.LayoutLink{{Label: l.Links[0].Text, Url: l.Links[0].URL}},
	}
}

func refusedDirect(reason string) delivery.DirectOutcome {
	return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}, Reason: reason}
}

// No provider text is safe to put in a direct message outcome. A credential
// failure is not evidence about the person. Only explicit invalid or gone
// problems count as refusals, not e.g. an unclassified HTTP 404.
func directOutcome(r Result, send bool) delivery.DirectOutcome {
	o := r.Outcome()
	// A stale or unreadable local copy is distinct from a failed getInfo request.
	o.NotSent = r.infoStoreFailed
	o.Error = ""
	switch {
	case r.Status == http.StatusUnauthorized || r.Blocked:
		o.Kind = delivery.OutcomeFatal
	case o.Kind == delivery.OutcomeRetryAfter:
		o.Scope = delivery.ScopeConnection
	case r.Classification.Class == ClassGone || r.Classification.Class == ClassInvalid && r.Classification.Reason == string(ClassInvalid):
		o.Kind = delivery.OutcomeFatal
	case send && r.Classification.Class == ClassForbidden:
		reason := r.Classification.Reason
		if reason == "" {
			reason = groups.PageDirectMessagesNotAccepted
		}
		return delivery.DirectOutcome{Outcome: o, Reason: reason}
	}
	out := delivery.DirectOutcome{Outcome: o}
	if o.Kind == delivery.OutcomeFatal {
		out.Reason = groups.PageDirectRefused
	}
	return out
}

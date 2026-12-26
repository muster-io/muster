// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"context"
	"net/http"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/requestlog"
)

// Editor retains the client and the live info of the same target check.
type Editor struct {
	Client *Client
	Info   Info
}

// PublishEditorRoot posts the marked envelope without Mentions or notify.
func (e Editor) PublishEditorRoot(ctx context.Context, in delivery.EditorRoot) delivery.Outcome {
	wire, err := (profileTarget{info: e.Info, channel: in.ChatID, test: true}).fit(in.Message)
	if err != nil {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return e.Client.postEditorMessage(ctx, in.Key, wire.post)
}

// UpdateEditorRoot keeps the test marker on a Quiet edit. Bridge v1
// addresses the message by its opaque ID and confirms with MessageEdited.
func (e Editor) UpdateEditorRoot(ctx context.Context, id string, in delivery.EditorRoot) delivery.Outcome {
	wire, err := (profileTarget{info: e.Info, channel: in.ChatID, test: true, edit: true}).fit(in.Message)
	if err != nil || !validID(id) || !e.Client.editorAddress(id) {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	ctx = requestlog.WithEditor(ctx, id)
	res, r := e.Client.do(ctx, outbound.ClassInteractive, "editMessage", http.MethodPatch, "messages/"+Segment(id), nil, wire.edit, nil)
	if !r.OK() {
		o := r.Outcome()
		if r.Classification.Class == ClassGone && r.Classification.Reason == ReasonEditWindowClosed {
			o.Kind = delivery.OutcomeEditWindowClosed
		}
		return o
	}
	var answer struct {
		Truncated *bool `json:"truncated"`
	}
	if res.Status != http.StatusOK || unmarshalExact(res.Body, &answer) != nil || answer.Truncated == nil {
		return delivery.Outcome{Kind: delivery.OutcomeUnknown}
	}
	return delivery.Outcome{Kind: delivery.OutcomeOK, Status: res.Status, MessageID: id}
}

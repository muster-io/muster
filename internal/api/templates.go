// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/oapi-codegen/nullable"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/buildinfo"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/connections"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/slack"
	"github.com/muster-io/muster/internal/telegram"
	"github.com/muster-io/muster/internal/templates"
)

// Templates previews templates (C-12.FR-5); *messages.Renderer implements it.
type Templates interface {
	Preview(ctx context.Context, req messages.PreviewRequest) (messages.PreviewResult, error)
	PreviewProfile(ctx context.Context, req messages.ProfileRequest) (messages.ProfilePreview, error)
}

// PreviewTemplate is previewTemplate: a template rendered in the sandbox against its sample. A template that fails
// answers 200 with valid false and its errors, never a Problem. A Root message renders with the request's unsaved
// message layout, checked as a save checks it, and the button set of its Destination or the Organization's, and
// answers the payload of its messenger built by the adapter's own layout, the number of Slack blocks and what
// shortening cut (C-38.FR-10 to FR-12); nothing is sent and nothing is written.
func (s *Server) PreviewTemplate(ctx context.Context, req gen.PreviewTemplateRequestObject) (
	gen.PreviewTemplateResponseObject, error) {
	if req.Body == nil {
		return nil, fieldProblem(http.StatusBadRequest, "", fieldRequired, "The request body is missing.")
	}
	b := req.Body
	in := messages.PreviewRequest{Kind: string(b.Kind), Template: b.Template, Format: messages.Markup(value(b.Format)),
		RouteID: value(b.RouteId), SnapshotID: value(b.StoredSnapshotId), AlertGroupID: value(b.AlertGroupId),
		Language: string(value(b.Language)), LengthLimit: value(b.LengthLimit)}
	var target previewTarget
	if b.Kind == gen.TemplateKindRootMessage {
		if l, err := b.MessageLayout.Get(); err == nil {
			layout := routeMessageLayoutIn(l)
			if err := layout.Validate(); err != nil {
				return nil, err
			}
			unsaved := messages.LayoutSettings(layout)
			in.Layout = &unsaved
		}
		var err error
		if target, err = s.previewTarget(ctx, value(b.DestinationId), true); err != nil {
			return nil, err
		}
		in.Buttons, in.BridgeLimit = &target.buttons, bridge.PreviewBodyLimit(target.info)
		in.Fit, in.BridgeFit = previewFit(in.Format, target.info), bridge.PreviewFitter(target.info)
	}
	res, err := s.templates.Preview(ctx, in)
	if err != nil {
		return nil, previewError(err)
	}
	out := gen.TemplatePreviewResult{Valid: res.Valid, Errors: make([]gen.ProblemError, 0, len(res.Errors)),
		Source: nullable.NewNullableWithValue(res.Source),
		Format: nullable.NewNullNullable[gen.TemplatePreviewResultFormat]()}
	if b.Kind == gen.TemplateKindLinkRule || b.Kind == gen.TemplateKindWebhookRequest {
		// A Link rule and an outgoing webhook request have no built-in template to start from.
		out.Source = nullable.NewNullNullable[string]()
	}
	if res.Format != "" {
		out.Format = nullable.NewNullableWithValue(gen.TemplatePreviewResultFormat(res.Format))
	}
	for _, e := range res.Errors {
		out.Errors = append(out.Errors, problemErrorOf(e))
	}
	if res.Valid {
		out.Output = nullable.NewNullableWithValue(res.Output)
		truncated := res.Truncated
		out.Truncated = &truncated
	} else {
		out.Output = nullable.NewNullNullable[string]()
	}
	if b.Kind == gen.TemplateKindRootMessage {
		out.Layout = nullable.NewNullNullable[gen.MessageLayout]()
		if res.Layout != nil {
			out.Layout = nullable.NewNullableWithValue(messageLayoutOf(*res.Layout))
		}
		if res.Valid {
			length := res.Length
			out.Length = &length
		}
		out.MessengerLimit = nullable.NewNullNullable[int]()
		if res.MessengerLimit > 0 {
			out.MessengerLimit = nullable.NewNullableWithValue(res.MessengerLimit)
		}
		if err := s.previewPayload(&out, res, target.info); err != nil {
			return nil, err
		}
	}
	if res.Sample != "" {
		out.Sample = nullable.NewNullableWithValue(gen.TemplatePreviewResultSample(res.Sample))
	} else {
		out.Sample = nullable.NewNullNullable[gen.TemplatePreviewResultSample]()
	}
	return gen.PreviewTemplate200JSONResponse(out), nil
}

// previewTarget is what the preview of a Root message takes from the Destination it is for (C-38.FR-10, FR-12): its
// button set, or the Organization's without a Destination, and the info that the Connection of a Bridge Destination
// caches, nil for any other.
type previewTarget struct {
	destination destinations.Destination
	buttons     buttons.Set
	info        json.RawMessage
}

// previewTarget reads the target of a preview for the Destination publicID, empty for none: any Destination of the
// Organization, whether or not it delivers for the Route, as the editor offers the Route's; one the Organization does
// not have is 422 unknown_id at /destination_id. A Connection gone since gives no info.
func (s *Server) previewTarget(ctx context.Context, publicID string, withBridgeInfo bool) (previewTarget, error) {
	if publicID == "" {
		o, err := s.organization.Get(ctx)
		if err != nil {
			return previewTarget{}, err
		}
		return previewTarget{buttons: o.Buttons}, nil
	}
	d, err := s.destinations.Get(ctx, publicID)
	if errors.Is(err, destinations.ErrNotFound) {
		return previewTarget{}, fieldProblem(http.StatusUnprocessableEntity, "/destination_id",
			fieldUnknownID, "No such Destination.")
	}
	if err != nil {
		return previewTarget{}, err
	}
	t := previewTarget{buttons: d.EffectiveButtons(), destination: d}
	if !withBridgeInfo || d.Type != destinations.TypeBridge || d.Connection == nil {
		return t, nil
	}
	c, err := s.connections.Get(ctx, *d.Connection)
	switch {
	case errors.Is(err, connections.ErrNotFound):
	case err != nil:
		return previewTarget{}, err
	default:
		t.info = c.BridgeInfo
	}
	return t, nil
}

// previewFit is how the adapter of format — Markdown by default — fits a previewed Root message to its own limit, the
// function that also lays out its payload, so that what the preview reports cut is what the payload lacks
// (C-38.FR-12): for a bridge, the bridge whose cached info is info, none without one.
func previewFit(format messages.Markup, info json.RawMessage) func(messages.Message) messages.Fit {
	switch format {
	case messages.MarkupHTML:
		return telegram.PreviewFit
	case messages.MarkupMrkdwn:
		return slack.PreviewFit
	case messages.MarkupCommonMark:
		return bridge.PreviewFitter(info)
	default:
		return mattermost.PreviewFit
	}
}

// previewPayload sets the payload of the previewed Root message res on out, built by the adapter of its markup as
// delivery builds it, the number of its Slack blocks in mrkdwn, and what shortening cut (C-38.FR-12); all three are
// null when the template failed. info is the cached info of the Bridge Destination's Connection, nil for none.
func (s *Server) previewPayload(out *gen.TemplatePreviewResult, res messages.PreviewResult,
	info json.RawMessage) error {
	out.Payload = nullable.NewNullNullable[gen.TemplatePreviewPayload]()
	out.SlackBlockCount = nullable.NewNullNullable[int]()
	out.Cut = nullable.NewNullNullable[gen.TemplatePreviewCut]()
	if res.Message == nil {
		return nil
	}
	m := *res.Message
	var p gen.TemplatePreviewPayload
	var err error
	switch res.Format {
	case messages.MarkupMarkdown:
		var raw json.RawMessage
		if raw, err = mattermost.PreviewAttachment(m, buildinfo.Version, s.publicURL); err == nil {
			err = json.Unmarshal(raw, &p.MattermostAttachment)
		}
	case messages.MarkupMrkdwn:
		var raw json.RawMessage
		var n int
		if raw, n, err = slack.PreviewBlocks(m, buildinfo.Version); err == nil {
			out.SlackBlockCount = nullable.NewNullableWithValue(n)
			err = json.Unmarshal(raw, &p.SlackBlocks)
		}
	case messages.MarkupHTML:
		var html string
		var raw json.RawMessage
		if html, raw, err = telegram.PreviewMessage(m); err == nil {
			p.TelegramHtml = &html
			err = json.Unmarshal(raw, &p.TelegramKeyboard)
		}
	case messages.MarkupCommonMark:
		var raw json.RawMessage
		if raw, err = bridge.PreviewButtons(m, info); err == nil {
			err = json.Unmarshal(raw, &p.BridgeButtons)
		}
	default:
		// The spec offers no other markup: plain text is no messenger's, and has no payload.
		return nil
	}
	if err != nil {
		return fmt.Errorf("build the payload of the preview: %w", err)
	}
	out.Payload = nullable.NewNullableWithValue(p)
	cut := gen.TemplatePreviewCut{Blocks: make([]gen.TemplatePreviewCutBlocks, 0, len(res.Cut)),
		Alerts: res.CutAlerts}
	for _, c := range res.Cut {
		cut.Blocks = append(cut.Blocks, gen.TemplatePreviewCutBlocks(c))
		switch c {
		case messages.CutDescription:
			cut.Description = true
		case messages.CutSummary:
			cut.Summary = true
		case messages.CutLabels:
			cut.Labels = true
		}
	}
	out.Cut = nullable.NewNullableWithValue(cut)
	return nil
}

// messageLayoutOf is the MessageLayout of a previewed Root message (C-29.FR-1): the Assignees come with the Escalation
// chains; the Owner, in the layout of a bridge's CommonMark, has no reference, since a preview carries no Mentions, and
// the footer among the notices names them in every other markup. Its order is the order of the four movable blocks as
// a bridge's CommonMark carries them, hidden ones included, which the renderer gives whatever the markup (C-38.FR-6).
func messageLayoutOf(l messages.MessageLayout) gen.MessageLayout {
	out := gen.MessageLayout{Number: int(l.Number), Title: l.Title,
		Status:  gen.MessageLayoutStatus{Key: gen.MessageLayoutStatusKey(l.Status), Word: l.StatusWord},
		Summary: l.Summary, Description: l.Description, Fields: make([]gen.MessageLayoutField, 0, len(l.Fields)),
		Labels: make([]gen.MessageLayoutLabel, 0, len(l.Labels)), Notices: append([]string{}, l.Notices...),
		Assignees: []gen.MessageLayoutPerson{}, Links: make([]gen.MessageLayoutLink, 0, len(l.Links))}
	if len(l.Order) > 0 {
		order := make([]gen.RouteMessageLayoutBlock, 0, len(l.Order))
		for _, b := range l.Order {
			order = append(order, gen.RouteMessageLayoutBlock(b))
		}
		out.Order = &order
	}
	out.Owner = nullable.NewNullNullable[gen.MessageLayoutPerson]()
	if o := l.Owner; o != nil {
		out.Owner = nullable.NewNullableWithValue(gen.MessageLayoutPerson{Name: o.Name,
			Ref: nullable.NewNullNullable[string]()})
	}
	out.Alerts = nullable.NewNullNullable[gen.MessageLayoutAlerts]()
	for _, f := range l.Fields {
		out.Fields = append(out.Fields, gen.MessageLayoutField{Name: f.Name, Value: f.Value})
	}
	for _, k := range l.Labels {
		out.Labels = append(out.Labels, gen.MessageLayoutLabel{Key: k.Name, Value: k.Value})
	}
	if a := l.Alerts; a != nil {
		values := make([]gen.MessageLayoutAlertValue, 0, len(a.Values))
		for _, v := range a.Values {
			values = append(values, gen.MessageLayoutAlertValue{Value: v.Value, Resolved: v.Resolved})
		}
		out.Alerts = nullable.NewNullableWithValue(gen.MessageLayoutAlerts{Label: a.Label, Values: values,
			Total: int(a.Total)})
	}
	for _, k := range l.Links {
		out.Links = append(out.Links, gen.MessageLayoutLink{Label: k.Text, Url: k.URL})
	}
	return out
}

// problemErrorOf is a template error as the API shows it: its code, its position and what failed, at the template.
func problemErrorOf(e *templates.Error) gen.ProblemError {
	detail, pointer := e.Detail, "/template"
	if e.Code == messages.CodeInvalidSample {
		pointer = "/stored_snapshot_id"
	}
	return gen.ProblemError{Pointer: pointer, Code: e.Code, Detail: &detail, Line: positive(e.Line),
		Column: positive(e.Column)}
}

// value is the value of an optional field, its zero value when it is absent or null.
func value[T any](v nullable.Nullable[T]) T {
	if !v.IsSpecified() || v.IsNull() {
		var zero T
		return zero
	}
	return v.MustGet()
}

// previewError maps the shared C-38 sample failures for both preview operations.
func previewError(err error) error {
	switch {
	case errors.Is(err, messages.ErrUnsupportedKind):
		return fieldProblem(http.StatusBadRequest, "/kind", fieldUnsupported,
			"Previews of this kind of template arrive with their capability.")
	case errors.Is(err, messages.ErrRouteNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Route.")
	case errors.Is(err, messages.ErrNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Alert Group.")
	case errors.Is(err, messages.ErrDetailsRemoved):
		return fieldProblem(http.StatusUnprocessableEntity, "/alert_group_id", fieldUnknownID,
			"The details of this Alert Group are past retention; the preview offers it no more.")
	case errors.Is(err, messages.ErrSnapshotNotFound):
		return problem(http.StatusNotFound, typeNotFound, "", "No such Stored Snapshot, or it is past retention.")
	default:
		return err
	}
}

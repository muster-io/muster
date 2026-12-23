// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/connections"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/templates"
)

// fakeTemplates stands for the renderer: it records the requests and answers by the template.
type fakeTemplates struct {
	reqs       []messages.PreviewRequest
	profiles   []messages.ProfileRequest
	profileErr error
}

func (f *fakeTemplates) Preview(_ context.Context, req messages.PreviewRequest) (messages.PreviewResult, error) {
	f.reqs = append(f.reqs, req)
	switch req.Template {
	case `{{ env "HOME" }}`:
		return messages.PreviewResult{Format: messages.MarkupMarkdown, Source: req.Template,
			Errors: []*templates.Error{{Code: "unknown_function", Line: 1, Column: 4, Detail: `"env"`}}}, nil
	case "templated":
		return messages.PreviewResult{Valid: true, Output: "#1287 KubernetesContainerOOMKilled — Firing\nbody",
			Format: req.Format, Length: 50, MessengerLimit: messages.MessengerLimit(req.Format)}, nil
	case "sample":
		return messages.PreviewResult{Errors: []*templates.Error{{Code: messages.CodeInvalidSample, Detail: "x"}}}, nil
	case "route":
		return messages.PreviewResult{}, messages.ErrRouteNotFound
	case "group":
		return messages.PreviewResult{}, messages.ErrNotFound
	case "snapshot":
		return messages.PreviewResult{}, messages.ErrSnapshotNotFound
	case "kind":
		return messages.PreviewResult{}, messages.ErrUnsupportedKind
	case "boom":
		return messages.PreviewResult{}, errors.New("boom")
	case "past-retention":
		return messages.PreviewResult{}, messages.ErrDetailsRemoved
	case "payload":
		m := payloadMessage()
		return messages.PreviewResult{Valid: true, Output: "#1287 KubernetesContainerOOMKilled — Firing",
			Truncated: true, Format: req.Format, Length: 42, MessengerLimit: messages.MessengerLimit(req.Format),
			Cut: []string{messages.CutDescription, messages.CutAlerts}, CutAlerts: 5, Message: &m,
			Layout: &messages.MessageLayout{Number: 1287, Title: "KubernetesContainerOOMKilled", Status: "firing",
				StatusWord: "Firing", Order: []string{"fields", "alerts", "text", "labels"}}}, nil
	case "layout":
		var owner *messages.LayoutPerson
		if req.Format == messages.MarkupCommonMark {
			owner = &messages.LayoutPerson{Name: "bob"}
		}
		return messages.PreviewResult{Valid: true, Output: "#1287 KubernetesContainerOOMKilled — Firing",
			Format: req.Format, Length: 42, MessengerLimit: messages.MessengerLimit(req.Format),
			Layout: &messages.MessageLayout{Number: 1287, Title: "KubernetesContainerOOMKilled", Status: "firing",
				StatusWord: "Firing", Fields: []messages.Label{{Name: "Severity", Value: "warning"},
					{Name: "Route", Value: "Infrastructure"}}, Summary: "Container killed for memory",
				Labels: []messages.Label{{Name: "system", Value: "kubernetes"}, {Name: "namespace", Value: "2 values"}},
				Alerts: &messages.LayoutAlerts{Label: "pod", Values: []messages.AlertValue{{Value: "a"},
					{Value: "b", Resolved: true}}, Total: 12}, Notices: []string{"⚠ Nobody has taken this"},
				Owner: owner, Links: []messages.Link{{Text: "Open in Muster", URL: "https://m/ag/1"}}}}, nil
	}
	return messages.PreviewResult{Valid: true, Output: "🔴 [#1 A](u)", Truncated: true, Format: req.Format,
		Source: "built-in", Sample: messages.SampleAlertGroup}, nil
}

// The token of the preview tests, with templates:preview.
const previewToken = "mstr_pat_templates_preview"

// TestPreviewTemplateAPI is previewTemplate (C-12.FR-5, C-12.AC-2, C-24.FR-7): the request reaches the renderer with
// its fields, the markup mrkdwn included; a template that fails answers 200 with valid false, its errors with line and
// column and no output; an unknown Route, Alert Group or Stored Snapshot is 404, a kind without previews or an unknown
// markup 400; templates:preview is needed.
func TestPreviewTemplateAPI(t *testing.T) {
	x, ft, _, _ := newTokensAPI(t)
	ft.idents[previewToken] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"templates:preview"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 41, Name: "preview"}}
	fake := &fakeTemplates{}
	x.srv.templates = fake
	x.srv.organization = newFakeOrganization()
	a := x.as(t, previewToken, http.MethodPost, "/api/v1/template-previews", `{"kind":"root_message",
		"template":"","format":"html","route_id":"RTAAAAAAAAAAAA","alert_group_id":"AGK7M3QX9P2RTA",
		"stored_snapshot_id":"SS0000000000AA","language":"ru","length_limit":4096}`)
	out := a.json(t)
	req := fake.reqs[0]
	set, fit, bridgeFit := req.Buttons, req.Fit, req.BridgeFit
	req.Buttons, req.Fit, req.BridgeFit = nil, nil, nil
	if a.status != http.StatusOK || out["valid"] != true || out["truncated"] != true || out["output"] != "🔴 [#1 A](u)" ||
		out["format"] != "html" || out["source"] != "built-in" || out["sample"] != "alert_group" ||
		!reflect.DeepEqual(req, messages.PreviewRequest{Kind: "root_message", Format: messages.MarkupHTML,
			RouteID: "RTAAAAAAAAAAAA", AlertGroupID: "AGK7M3QX9P2RTA", SnapshotID: "SS0000000000AA", Language: "ru",
			LengthLimit: 4096}) || set == nil || !set.All || fit == nil || bridgeFit != nil {
		t.Errorf("preview = %d %s, request %+v, buttons %+v", a.status, a.body, req, set)
	}
	a = x.as(t, previewToken, http.MethodPost, "/api/v1/template-previews",
		`{"kind":"root_message","template":"{{ env \"HOME\" }}"}`)
	out = a.json(t)
	errs, _ := out["errors"].([]any)
	first, _ := errs[0].(map[string]any)
	if a.status != http.StatusOK || out["valid"] != false || out["output"] != nil || out["sample"] != nil ||
		first["code"] != "unknown_function" || first["line"] != float64(1) || first["column"] != float64(4) ||
		first["pointer"] != "/template" || fake.reqs[1].Format != "" {
		t.Errorf("invalid = %d %s", a.status, a.body)
	}
	a = x.as(t, previewToken, http.MethodPost, "/api/v1/template-previews", `{"kind":"line","template":"sample"}`)
	errs, _ = a.json(t)["errors"].([]any)
	if first, _ = errs[0].(map[string]any); first["pointer"] != "/stored_snapshot_id" {
		t.Errorf("sample = %s", a.body)
	}
	for template, status := range map[string]int{"route": http.StatusNotFound, "group": http.StatusNotFound,
		"snapshot": http.StatusNotFound, "kind": http.StatusBadRequest, "boom": http.StatusInternalServerError} {
		if a := x.as(t, previewToken, http.MethodPost, "/api/v1/template-previews",
			`{"kind":"line","template":"`+template+`"}`); a.status != status {
			t.Errorf("%s = %d %s", template, a.status, a.body)
		}
	}
	if a := x.as(t, readOnlyToken, http.MethodPost, "/api/v1/template-previews",
		`{"kind":"line","template":""}`); a.status != http.StatusForbidden {
		t.Errorf("without templates:preview = %d", a.status)
	}
	if a := x.as(t, previewToken, http.MethodPost, "/api/v1/template-previews", `{"kind":"nope","template":""}`); a.status !=
		http.StatusBadRequest {
		t.Errorf("an unknown kind = %d", a.status)
	}
	// Slack's mrkdwn (C-24.FR-7) reaches the renderer and is answered; a markup the spec does not name is refused.
	n := len(fake.reqs)
	a = x.as(t, previewToken, http.MethodPost, "/api/v1/template-previews",
		`{"kind":"root_message","template":"","format":"mrkdwn"}`)
	if out := a.json(t); a.status != http.StatusOK || out["format"] != "mrkdwn" || len(fake.reqs) != n+1 ||
		fake.reqs[n].Format != messages.MarkupMrkdwn {
		t.Errorf("mrkdwn = %d %s", a.status, a.body)
	}
	if a := x.as(t, previewToken, http.MethodPost, "/api/v1/template-previews",
		`{"kind":"root_message","template":"","format":"slack"}`); a.status != http.StatusBadRequest ||
		len(fake.reqs) != n+1 {
		t.Errorf("an unknown format = %d %s", a.status, a.body)
	}
}

// TestPreviewTemplateLayoutAPI is C-29.FR-7 and C-16.FR-4 at the API: the preview of a Root message carries its layout
// as structured, plain-text data — the number and the title apart, the status by key and word, the fields, the
// labels, the Alerts with their total, the notices and the links, no Assignees, and the Owner without a reference in a
// bridge's CommonMark only — and its length against the limit of the messenger of its markup, null for a bridge's
// CommonMark; other kinds carry neither.
func TestPreviewTemplateLayoutAPI(t *testing.T) {
	x, ft, _, _ := newTokensAPI(t)
	ft.idents[previewToken] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"templates:preview"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 41, Name: "preview"}}
	x.srv.templates = &fakeTemplates{}
	x.srv.organization = newFakeOrganization()
	a := x.as(t, previewToken, http.MethodPost, "/api/v1/template-previews",
		`{"kind":"root_message","template":"layout","format":"html","length_limit":4096}`)
	want := `{"cut":null,"errors":[],"format":"html","layout":{"alerts":{"label":"pod","total":12,"values":[` +
		`{"resolved":false,"value":"a"},{"resolved":true,"value":"b"}]},"assignees":[],"description":"",` +
		`"fields":[{"name":"Severity","value":"warning"},{"name":"Route","value":"Infrastructure"}],` +
		`"labels":[{"key":"system","value":"kubernetes"},{"key":"namespace","value":"2 values"}],` +
		`"links":[{"label":"Open in Muster","url":"https://m/ag/1"}],"notices":["⚠ Nobody has taken this"],` +
		`"number":1287,"owner":null,"status":{"key":"firing","word":"Firing"},"summary":"Container killed for memory",` +
		`"title":"KubernetesContainerOOMKilled"},"length":42,"messenger_limit":4096,` +
		`"output":"#1287 KubernetesContainerOOMKilled — Firing","payload":null,"sample":null,"slack_block_count":null,` +
		`"source":"","truncated":false,"valid":true}`
	if got := strings.TrimSpace(string(a.body)); a.status != http.StatusOK || got != want {
		t.Errorf("layout = %d\n%s\nwant\n%s", a.status, got, want)
	}
	a = x.as(t, previewToken, http.MethodPost, "/api/v1/template-previews",
		`{"kind":"root_message","template":"layout","format":"commonmark"}`)
	if out := a.json(t); a.status != http.StatusOK || out["messenger_limit"] != nil || out["length"] != float64(42) ||
		!strings.Contains(string(a.body), `"owner":{"name":"bob","ref":null}`) {
		t.Errorf("commonmark = %d %s", a.status, a.body)
	}
	a = x.as(t, previewToken, http.MethodPost, "/api/v1/template-previews",
		`{"kind":"root_message","template":"templated","format":"commonmark"}`)
	if body := string(a.body); a.status != http.StatusOK || !strings.Contains(body, `"layout":null`) ||
		!strings.Contains(body, `"length":50`) {
		t.Errorf("a Route's own template = %d %s", a.status, a.body)
	}
	a = x.as(t, previewToken, http.MethodPost, "/api/v1/template-previews",
		`{"kind":"root_message","template":"{{ env \"HOME\" }}"}`)
	if out := a.json(t); a.status != http.StatusOK || out["layout"] != nil || strings.Contains(string(a.body),
		`"length"`) {
		t.Errorf("failed = %d %s", a.status, a.body)
	}
	a = x.as(t, previewToken, http.MethodPost, "/api/v1/template-previews", `{"kind":"line","template":""}`)
	if body := string(a.body); a.status != http.StatusOK || strings.Contains(body, `"layout"`) ||
		strings.Contains(body, `"messenger_limit"`) || strings.Contains(body, `"length"`) {
		t.Errorf("line = %d %s", a.status, a.body)
	}
}

// payloadMessage is a previewed Root message as the renderer gives it: two fields, a summary, the link to Muster and
// two buttons with the placeholders of their action ids.
func payloadMessage() messages.Message {
	return messages.Message{Kind: messages.KindRoot, Language: "en", Colour: messages.ColourFiring,
		StatusWord: "Firing", Heading: &messages.Heading{Number: 1287, Title: "KubernetesContainerOOMKilled",
			URL: "https://m/ag/1"}, Fields: []messages.Label{{Name: "Severity", Value: "warning"},
			{Name: "Firing / total", Value: "2 / 3"}}, Summary: "Container killed for memory",
		Links: []messages.Link{{Text: "Open in Muster", URL: "https://m/ag/1"}},
		Buttons: []messages.Button{{Command: buttons.CommandAcknowledge, Label: "Ack",
			ActionID: messages.PreviewActionPrefix + buttons.CommandAcknowledge},
			{Command: buttons.CommandResolve, Label: "Resolve", ActionID: messages.PreviewActionPrefix +
				buttons.CommandResolve}}}
}

// TestPreviewMessageLayoutAPI is C-12.FR-5, C-38.FR-10 to FR-13 and C-38.AC-6 to AC-8 at the API: the unsaved
// message layout reaches the renderer checked as a save checks it, 422 at its pointer, and is ignored for another
// kind; the buttons are the chosen Destination's set, or the Organization's without one, and a Destination the
// Organization does not have is 422 unknown_id at /destination_id; a Bridge Destination's Connection gives its cached
// limits.max_body_length as the limit and its buttons capability to the bridge's buttons; the payload of each markup
// is built by its adapter — the Mattermost attachment, the Slack blocks with their number, the Telegram HTML with its
// keyboard, the bridge's buttons — with the placeholders of the action ids and no callback secret; the cut blocks in
// their order with the Alerts cut; the layout's order whatever the markup; an Alert Group past retention is 422
// unknown_id at /alert_group_id; templates:preview is needed.
func TestPreviewMessageLayoutAPI(t *testing.T) {
	x, ft, _, _ := newTokensAPI(t)
	ft.idents[previewToken] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"templates:preview"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 41, Name: "preview"}}
	fake := &fakeTemplates{}
	org := newFakeOrganization()
	resolveOnly := []buttons.Item{{Button: "resolve"}}
	bridgeInfo := `{"capabilities":{"buttons":{"max_per_message":1,"max_per_row":1,"data_max_bytes":64,` +
		`"styles":[]}},"limits":{"max_body_length":1000,"edit_max_age_seconds":null}}`
	x.srv.templates, x.srv.organization = fake, org
	x.srv.destinations = &fakeDestinations{list: []destinations.Destination{
		{PublicID: "DSAAAAAAAAAAA1", Type: destinations.TypeMattermost, Connection: new("CNAAAAAAAAAAA1"),
			Buttons: buttons.Own{Set: true, Items: resolveOnly}, OrganizationButtons: buttons.All()},
		{PublicID: "DSAAAAAAAAAAA2", Type: destinations.TypeBridge, Connection: new("CNAAAAAAAAAAA2"),
			OrganizationButtons: buttons.All()},
		{PublicID: "DSAAAAAAAAAAA3", Type: destinations.TypeBridge, Connection: new("CNAAAAAAAAAAA9"),
			OrganizationButtons: buttons.All()}}}
	x.srv.connections = &fakeConnections{list: []connections.Connection{{PublicID: "CNAAAAAAAAAAA2",
		Type: connections.TypeBridge, BridgeInfo: json.RawMessage(bridgeInfo)}}}
	const layout = `{"order":["fields","alerts","text","labels"],"fields":[{"field":"severity"},` +
		`{"field":"firing_total"},{"field":"label","label":"cluster"}],"show_summary":true,"show_description":false,` +
		`"show_labels":true,"show_alerts":true,"alerts_listed":3,"show_links":false}`
	preview := func(token, format, extra string) (answer, map[string]any) {
		t.Helper()
		a := x.as(t, token, http.MethodPost, "/api/v1/template-previews", `{"kind":"root_message",`+
			`"template":"payload","format":"`+format+`","route_id":"RTAAAAAAAAAAAA","alert_group_id":"AGK7M3QX9P2RTA"`+
			extra+`}`)
		if a.status != http.StatusOK {
			return a, nil
		}
		return a, a.json(t)
	}

	// Mattermost: the Destination's set, the attachment with its fields and actions, the cut and the layout's order.
	a, out := preview(previewToken, "markdown", `,"destination_id":"DSAAAAAAAAAAA1","message_layout":`+layout)
	req := fake.reqs[len(fake.reqs)-1]
	want := messages.LayoutSettings{Order: []string{"fields", "alerts", "text", "labels"}, ShowSummary: true,
		ShowLabels: true, ShowAlerts: true, AlertsListed: 3, Fields: []routing.LayoutField{{Field: "severity"},
			{Field: "firing_total"}, {Field: "label", Label: "cluster"}}}
	if out == nil || req.Layout == nil || !reflect.DeepEqual(*req.Layout, want) || req.Buttons == nil ||
		!reflect.DeepEqual(*req.Buttons, buttons.Set{Items: resolveOnly}) || req.BridgeLimit != 0 {
		t.Fatalf("mattermost = %d %s, request %+v", a.status, a.body, req)
	}
	var got struct {
		Payload struct {
			Attachment struct {
				Title   string `json:"title"`
				Fields  []struct{ Title, Value string }
				Footer  string `json:"footer"`
				Actions []struct {
					Name        string `json:"name"`
					Integration struct {
						URL     string            `json:"url"`
						Context map[string]string `json:"context"`
					} `json:"integration"`
				} `json:"actions"`
			} `json:"mattermost_attachment"`
		} `json:"payload"`
		Cut map[string]any `json:"cut"`
	}
	if err := json.Unmarshal(a.body, &got); err != nil {
		t.Fatal(err)
	}
	att := got.Payload.Attachment
	order, _ := out["layout"].(map[string]any)["order"].([]any)
	if att.Title != "#1287 KubernetesContainerOOMKilled — Firing" || len(att.Fields) != 2 ||
		att.Fields[1].Title != "Firing / total" || att.Fields[1].Value != "2 / 3" || len(att.Actions) != 2 ||
		att.Actions[0].Integration.Context["action"] != "preview:acknowledge" ||
		att.Actions[0].Integration.Context["secret"] != "" || att.Actions[0].Integration.URL != "" ||
		!strings.HasPrefix(att.Footer, "Muster v") || out["slack_block_count"] != nil ||
		fmt.Sprint(order) != "[fields alerts text labels]" ||
		fmt.Sprint(got.Cut) != "map[alerts:5 blocks:[description alerts] description:true labels:false summary:false]" {
		t.Errorf("mattermost payload %s", a.body)
	}
	payload, _ := out["payload"].(map[string]any)
	if len(payload) != 1 {
		t.Errorf("only the requested markup's payload: %v", payload)
	}

	// Slack: the blocks and their number.
	_, out = preview(previewToken, "mrkdwn", `,"destination_id":"DSAAAAAAAAAAA1"`)
	blocks, _ := out["payload"].(map[string]any)["slack_blocks"].([]any)
	if len(blocks) == 0 || out["slack_block_count"] != float64(len(blocks)) || fake.reqs[len(fake.reqs)-1].Layout != nil {
		t.Errorf("slack %v", out)
	}

	// Telegram: the HTML and the keyboard's rows.
	_, out = preview(previewToken, "html", "")
	tg, _ := out["payload"].(map[string]any)
	rows, _ := tg["telegram_keyboard"].([]any)
	if html, _ := tg["telegram_html"].(string); !strings.Contains(html, "KubernetesContainerOOMKilled") ||
		len(rows) != 1 || len(rows[0].([]any)) != 2 {
		t.Errorf("telegram %v", out)
	}

	// A Bridge Destination: the limit and the buttons capability of its Connection's cached info; without a
	// Destination, the Organization's set and every button; a Connection gone since gives no limit.
	_, out = preview(previewToken, "commonmark", `,"destination_id":"DSAAAAAAAAAAA2"`)
	bb, _ := out["payload"].(map[string]any)["bridge_buttons"].([]any)
	if req := fake.reqs[len(fake.reqs)-1]; req.BridgeLimit != 1000 || len(bb) != 1 ||
		bb[0].(map[string]any)["data"] != "preview:acknowledge" {
		t.Errorf("bridge %v, request %+v", out, req)
	}
	org.org.Buttons = buttons.Set{Items: resolveOnly}
	_, out = preview(previewToken, "commonmark", "")
	bb, _ = out["payload"].(map[string]any)["bridge_buttons"].([]any)
	if req := fake.reqs[len(fake.reqs)-1]; req.BridgeLimit != 0 || len(bb) != 2 || req.Buttons == nil ||
		!reflect.DeepEqual(*req.Buttons, buttons.Set{Items: resolveOnly}) {
		t.Errorf("the Organization's set %v, request %+v", out, req)
	}
	if req := fake.reqs[len(fake.reqs)-1]; req.Fit != nil || req.BridgeFit != nil {
		t.Error("a bridge without a cached info has a fit")
	}
	if _, out = preview(previewToken, "commonmark", `,"destination_id":"DSAAAAAAAAAAA3"`); out == nil ||
		fake.reqs[len(fake.reqs)-1].BridgeLimit != 0 {
		t.Errorf("a Connection gone: %v", out)
	}

	// The fit of each format is its adapter's, against the adapter's limit as it measures it — a Telegram text in
	// UTF-16 code units — and the layout's is the bridge's of the Destination's cached info, whatever the format.
	long := payloadMessage()
	long.Summary = strings.Repeat("🔥", 20_000)
	for format, limit := range map[string]int{"markdown": 16_383, "mrkdwn": 3000, "html": 4096, "commonmark": 1000} {
		if _, out = preview(previewToken, format, `,"destination_id":"DSAAAAAAAAAAA2"`); out == nil {
			t.Fatalf("%s failed", format)
		}
		req := fake.reqs[len(fake.reqs)-1]
		if req.Fit == nil || req.BridgeFit == nil {
			t.Fatalf("%s: no fit", format)
		}
		f, bf := req.Fit(long), req.BridgeFit(long)
		if f.Length > limit || !slices.Equal(f.Cut, []string{messages.CutSummary}) || !f.Shortened ||
			bf.Length > 1000 || !slices.Equal(bf.Cut, []string{messages.CutSummary}) {
			t.Errorf("%s: fit %d %v, bridge fit %d %v", format, f.Length, f.Cut, bf.Length, bf.Cut)
		}
		// 2,030 emoji are 2,030 characters and 4,060 UTF-16 code units: within the limits of Mattermost and of a Slack
		// section, over Telegram's with the rest of the text, and over the bridge's 1,000.
		emoji := payloadMessage()
		emoji.Summary = strings.Repeat("🔥", 2030)
		over := format == "html" || format == "commonmark"
		if cut := req.Fit(emoji).Cut; over != slices.Contains(cut, messages.CutSummary) {
			t.Errorf("%s: 2,030 emoji cut %v", format, cut)
		}
	}

	// Refusals: a Destination the Organization does not have, a layout a save refuses, one the spec refuses, an Alert
	// Group past retention; none reaches the renderer but the last.
	n := len(fake.reqs)
	for extra, want := range map[string][3]any{
		`,"destination_id":"DSZZZZZZZZZZZZ"`: {http.StatusUnprocessableEntity, "/destination_id", "unknown_id"},
		`,"message_layout":` + strings.Replace(layout, `"alerts_listed":3`, `"alerts_listed":0`, 1): {
			http.StatusUnprocessableEntity, "/message_layout/alerts_listed", "out_of_range"},
		`,"message_layout":` + strings.Replace(layout, `"fields","alerts"`, `"fields","fields"`, 1): {
			http.StatusUnprocessableEntity, "/message_layout/order/1", "duplicate"},
		`,"message_layout":` + strings.Replace(layout, `"text"`, `"body"`, 1): {http.StatusBadRequest, "", ""},
	} {
		a, _ := preview(previewToken, "markdown", extra)
		if a.status != want[0] || !strings.Contains(string(a.body), fmt.Sprint(want[1])) ||
			!strings.Contains(string(a.body), fmt.Sprint(want[2])) {
			t.Errorf("%s = %d %s", extra, a.status, a.body)
		}
	}
	if len(fake.reqs) != n {
		t.Errorf("a refused preview reached the renderer: %d", len(fake.reqs)-n)
	}
	a = x.as(t, previewToken, http.MethodPost, "/api/v1/template-previews", `{"kind":"root_message",`+
		`"template":"past-retention","alert_group_id":"AGK7M3QX9P2RTA"}`)
	if !strings.Contains(string(a.body), `"pointer":"/alert_group_id"`) || !strings.Contains(string(a.body),
		`"code":"unknown_id"`) || a.status != http.StatusUnprocessableEntity {
		t.Errorf("past retention = %d %s", a.status, a.body)
	}

	// Another kind ignores the layout and the Destination; without templates:preview, 403.
	a = x.as(t, previewToken, http.MethodPost, "/api/v1/template-previews", `{"kind":"line","template":"",`+
		`"destination_id":"DSZZZZZZZZZZZZ","message_layout":`+layout+`}`)
	if req := fake.reqs[len(fake.reqs)-1]; a.status != http.StatusOK || req.Layout != nil || req.Buttons != nil ||
		strings.Contains(string(a.body), `"payload"`) {
		t.Errorf("line = %d %s, request %+v", a.status, a.body, req)
	}
	if a, _ := preview(readOnlyToken, "markdown", ""); a.status != http.StatusForbidden {
		t.Errorf("without templates:preview = %d", a.status)
	}

	// A read that fails is a 500.
	boom := errors.New("boom")
	fd, fc := x.srv.destinations.(*fakeDestinations), x.srv.connections.(*fakeConnections)
	for name, fail := range map[string]func(error){
		"organization": func(err error) { org.err = err },
		"destination":  func(err error) { fd.err = err },
		"connection":   func(err error) { fc.err = err },
	} {
		fail(boom)
		extra := `,"destination_id":"DSAAAAAAAAAAA2"`
		if name == "organization" {
			extra = ""
		}
		if a, _ := preview(previewToken, "commonmark", extra); a.status != http.StatusInternalServerError {
			t.Errorf("%s fails = %d %s", name, a.status, a.body)
		}
		fail(nil)
	}
}

func (f *fakeTemplates) PreviewProfile(_ context.Context, req messages.ProfileRequest) (messages.ProfilePreview, error) {
	f.profiles = append(f.profiles, req)
	out := messages.ProfilePreview{Sample: messages.SampleExample, Output: "Heading"}
	for _, b := range req.Blocks {
		out.Sections = append(out.Sections, messages.ProfileSection{ID: b.ID, Status: "rendered", Output: "Heading"})
	}
	return out, f.profileErr
}

const draftPreviewURL = "/api/v1/message-profile-previews"
const minimalDraft = `{"channel":"telegram","document":{"blocks":[{"id":"MB0000000000AA","kind":"heading","settings":{}}]}}`

func TestPreviewProfilePermissions(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	fake := &fakeTemplates{}
	x.srv.templates, x.srv.organization = fake, newFakeOrganization()
	tokens.idents[fullToken].Permissions = []auth.Permission{"templates:preview"}
	if a := x.as(t, fullToken, http.MethodPost, draftPreviewURL, minimalDraft); a.status != http.StatusNotImplemented {
		t.Errorf("before activation %d %s", a.status, a.body)
	}
	profiles := &fakeProfiles{}
	x.srv.messageProfiles = profiles
	if a := x.call(t, http.MethodPost, draftPreviewURL, minimalDraft); a.status != http.StatusUnauthorized {
		t.Errorf("no credentials: %d", a.status)
	}
	for _, tc := range []struct {
		fields string
		need   auth.Permission
		extra  []auth.Permission
	}{
		{`"thread":{}`, "templates:preview", nil},
		{`"profile_id":"MP0000000000AB"`, "message-profiles:read", nil},
		{`"route_id":"RT0000000000AB"`, "routes:read", nil},
		{`"destination_id":"DS0000000000AB"`, "destinations:read", nil},
		{`"alert_group_id":"AG0000000000AB"`, "alert-groups:read", []auth.Permission{"alerts:read"}},
		{`"alert_group_id":"AG0000000000AB"`, "alerts:read", []auth.Permission{"alert-groups:read"}},
		{`"stored_snapshot_id":"SS0000000000AB"`, "stored-snapshots:read", []auth.Permission{"alert-groups:read", "alerts:read"}},
		{`"stored_snapshot_id":"SS0000000000AB"`, "alerts:read", []auth.Permission{"alert-groups:read", "stored-snapshots:read"}},
		{`"stored_snapshot_id":"SS0000000000AB"`, "alert-groups:read", []auth.Permission{"alerts:read", "stored-snapshots:read"}},
		{`"route_channels":{"bridge":{"blocks":[{"id":"MB0000000000AB","kind":"links","settings":{"rules":["KRAAAAAAAAAAAA"]}}]}}`, "link-rules:read", nil},
	} {
		for _, token := range []string{fullToken, serviceToken} {
			perms := slices.Clone(tc.extra)
			if tc.need != "templates:preview" {
				perms = append(perms, "templates:preview")
			}
			tokens.idents[token].Permissions = perms
			body := strings.TrimSuffix(minimalDraft, "}") + "," + tc.fields + "}"
			a := x.as(t, token, http.MethodPost, draftPreviewURL, body)
			if a.status != http.StatusForbidden || !strings.Contains(string(a.body), string(tc.need)) {
				t.Errorf("without %s: %d %s", tc.need, a.status, a.body)
			}
		}
	}
	if len(fake.profiles) != 0 || profiles.reads != 0 {
		t.Error("unauthorized request reached the catalogue or renderer")
	}
}

func TestPreviewMessageProfileAPI(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	f := &fakeTemplates{}
	profiles := &fakeProfiles{profile: messageprofiles.Profile{
		Summary: messageprofiles.Summary{PublicID: compactID, Version: 6},
		Document: messageprofiles.Document{Blocks: []messageprofiles.Block{
			{ID: "MB0000000000AA", Kind: "heading"}, {ID: "MB0000000000AB", Kind: "alerts", Settings: map[string]any{"limit": 10}},
		}},
	}}
	x.srv.templates, x.srv.messageProfiles, x.srv.organization = f, profiles, newFakeOrganization()
	x.srv.routes, x.srv.links = newFakeRoutes(), &fakeLinks{}
	x.srv.destinations = &fakeDestinations{list: []destinations.Destination{{PublicID: "DS0000000000AA", Type: destinations.TypeTelegram, OrganizationButtons: buttons.All()}}}
	tokens.idents[fullToken].Permissions = []auth.Permission{"templates:preview", "message-profiles:read", "routes:read",
		"destinations:read", "alert-groups:read", "alerts:read", "stored-snapshots:read", "link-rules:read"}
	post := func(body string) answer { return x.as(t, fullToken, http.MethodPost, draftPreviewURL, body) }
	a := post(`{"profile_id":"MP0000000000AA","route_id":"RTAAAAAAAAAAAA","channel":"telegram","language":"ru",
        "alert_group_id":"AG0000000000AA","destination_id":"DS0000000000AA","thread":{"limit":5},
        "profile_channels":{"telegram":{"changes":[{"id":"MB0000000000AB","settings":{"limit":5}}]}},
        "route_override":{"blocks":[{"id":"MB0000000000AC","kind":"links","settings":{"rules":["kraaaaaaaaaaaa"]}}],
            "changes":[{"id":"MB0000000000AB","settings":{"limit":20}}]},
        "route_channels":{"telegram":{"changes":[{"id":"MB0000000000AB","settings":{"limit":7},"reset":["limit"]}]}}}`)
	if a.status != http.StatusOK || len(f.profiles) != 1 {
		t.Fatalf("draft: %d %s", a.status, a.body)
	}
	res := a.json(t)
	if rules := res["blocks"].([]any)[2].(map[string]any)["settings"].(map[string]any)["rules"].([]any); len(rules) != 1 || rules[0] != ruleID {
		t.Fatalf("noncanonical Link rule IDs: %v", rules)
	}
	in := f.profiles[0]
	if in.Format != messages.MarkupHTML || in.RouteID != routeID || in.AlertGroupID != "AG0000000000AA" || in.Buttons == nil ||
		in.Language != "ru" || res["profile_etag"] != `"6"` || res["route_etag"] != `"3"` || len(res["sections"].([]any)) != 3 ||
		in.Blocks[1].Settings["limit"] != float64(20) || res["sources"].([]any)[1].(map[string]any)["settings"].(map[string]any)["limit"] != "route" {
		t.Fatalf("request %+v result %+v", in, res)
	}
	for _, tc := range []struct {
		body    string
		status  int
		pointer string
	}{
		{`"profile_id":"MP0000000000ZZ"`, 404, ""},
		{`"profile_id":"MP0000000000AA","profile_etag":"old"`, 412, ""},
		{`"route_id":"RTAAAAAAAAAAAA","route_etag":"old","profile_id":"MP0000000000AA"`, 412, ""},
		{`"profile_etag":"v"`, 422, "/profile_id"},
		{`"route_etag":"v","profile_id":"MP0000000000AA"`, 422, "/route_id"},
		{`"profile_id":"MP0000000000AA","document":{"blocks":[]}`, 422, "/profile_etag"},
		{`"stored_snapshot_id":"SS0000000000AB","alert_group_id":"AG0000000000AA"`, 422, "/stored_snapshot_id"},
		{`"thread":{}`, 422, "/document"},
		{`"document":{"blocks":[]}`, 422, "/document/blocks"},
		{`"profile_id":"MP0000000000AA","route_override":{"order":["MB0000000000AA"]}`, 422, "/route_override/order/0"},
		{`"profile_id":"MP0000000000AA","destination_id":"DS0000000000ZZ"`, 422, "/destination_id"},
	} {
		a = post(`{"channel":"telegram",` + tc.body + "}")
		if a.status != tc.status || !strings.Contains(string(a.body), tc.pointer) {
			t.Errorf("%s: %d %s", tc.body, a.status, a.body)
		}
	}
	if len(f.profiles) != 1 {
		t.Error("a rejected draft was rendered")
	}
	for err, status := range map[error]int{templates.ErrNotWebhook: 422, messages.ErrNotFound: 404, messages.ErrSnapshotNotFound: 404,
		messages.ErrDetailsRemoved: 422, messages.ErrRouteNotFound: 404} {
		f.profileErr = err
		if a = post(minimalDraft); a.status != status {
			t.Errorf("%v: %d %s", err, a.status, a.body)
		}
	}
}

func TestPreviewSavedProfileFormatErrors(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	tokens.idents[fullToken].Permissions = []auth.Permission{"templates:preview", "message-profiles:read"}
	f := &fakeTemplates{}
	profile := &fakeProfiles{profile: messageprofiles.Profile{Summary: messageprofiles.Summary{PublicID: compactID, Version: 1}}}
	x.srv.messageProfiles, x.srv.templates, x.srv.organization = profile, f, newFakeOrganization()
	post := func(fields, pointer string) {
		t.Helper()
		body := `{"channel":"bridge","profile_id":"` + compactID + `",` + fields + `}`
		a := x.as(t, fullToken, http.MethodPost, draftPreviewURL, body)
		if a.status != http.StatusUnprocessableEntity {
			t.Fatalf("want 422, got %d %s", a.status, a.body)
		}
		item := a.json(t)["errors"].([]any)[0].(map[string]any)
		if item["pointer"] != pointer || !strings.Contains(item["detail"].(string), "Use D") {
			t.Errorf("want %s and format D hint: %s", pointer, a.body)
		}
	}
	profile.profile.Document.Blocks = []messageprofiles.Block{
		{ID: "MB0000000000AA", Kind: "heading"},
		{ID: "MB0000000000AB", Kind: "alerts", Settings: map[string]any{"format": "a", "labels": "distinguishing"}},
	}
	for key, value := range map[string]string{"labels": `["pod","node"]`, "annotations": `["region"]`, "template": `"one\ntwo"`} {
		post(`"route_channels":{"telegram":{"thread":{"`+key+`":`+value+`}}}`, "/route_channels/telegram/thread/"+key)
	}
	profile.profile.Document.Blocks[1].Settings = map[string]any{"format": "d", "labels": "all_differences"}
	profile.profile.Document.Blocks = append(profile.profile.Document.Blocks,
		messageprofiles.Block{ID: "MB0000000000AC", Kind: "description", Settings: map[string]any{"differences": "per_alert"}})
	const change = `{"changes":[{"id":"MB0000000000AB","settings":{"format":"a"}}]}`
	post(`"route_override":`+change, "/route_override/changes/0/settings/format")
	post(`"route_channels":{"telegram":`+change+`}`, "/route_channels/telegram/changes/0/settings/format")
	if len(f.profiles) != 0 {
		t.Error("rejected changes reached the renderer")
	}
}

func TestProfilePreviewPublicRows(t *testing.T) {
	v := messages.ProfileValue{Key: "pod", Alias: "Host", Values: []string{"a", "b"}, Remaining: 1}
	row := messages.ProfileRow{AlertID: 91, IntegrationID: "NT0000000000AB", Episode: 3, Fingerprint: "same", Resolved: true,
		Labels: []messages.ProfileValue{v}, Annotations: []messages.ProfileValue{{Key: "note", Values: []string{""}}}}
	var section gen.ProfilePreviewSection
	setProfileContent(&section, messages.ProfileBlock{Kind: "alerts", Rows: []messages.ProfileRow{row, {Fingerprint: "sample"}}, Firing: 2, Resolved: 1})
	body, err := json.Marshal(section)
	if err != nil || strings.Contains(string(body), "alert_id") || !strings.Contains(string(body), `"integration_id":"NT0000000000AB"`) ||
		!strings.Contains(string(body), `"episode":3`) || !strings.Contains(string(body), `"remaining":1`) ||
		strings.Count(string(body), "integration_id") != 1 || *section.FiringCount != 2 || *section.ResolvedCount != 1 {
		t.Fatalf("public rows: %s, %v", body, err)
	}
	section = gen.ProfilePreviewSection{}
	setProfileContent(&section, messages.ProfileBlock{Kind: "labels", Source: "aggregate", Items: []messages.ProfileValue{{Key: "zone", Count: 6}}})
	if section.Labels == nil || section.Labels.Items[0].Values == nil || *section.Labels.Items[0].Count != 6 {
		t.Errorf("count: %+v", section)
	}
	section = gen.ProfilePreviewSection{}
	setProfileContent(&section, messages.ProfileBlock{Kind: "annotations", Items: []messages.ProfileValue{v}})
	if section.Annotations == nil || *section.Annotations.Items[0].Alias != "Host" || section.Rows != nil {
		t.Errorf("annotations: %+v", section)
	}
}

func TestProfileAlertListRows(t *testing.T) {
	block := messages.ProfileBlock{Kind: "alerts", Format: "d", ResolvedStyle: "strike"}
	list := messages.AlertListBlock{ResolvedEmoji: "🟢", MoreURL: "https://muster.example.org/alert-groups/AG0000000000AA",
		MoreFiring: 1, MoreResolved: 4, Rows: []messages.AlertDisplayRow{{RowIndex: 1, Output: "• pod: pod-2"}}}
	got := profileAlertList(block, &list)
	if got.Format != "d" || got.ResolvedEmoji != "🟢" || got.ResolvedStyle != "strike" || got.MoreUrl == nil || *got.MoreUrl != list.MoreURL ||
		got.MoreFiring != 1 || got.MoreResolved != 4 || len(got.Rows) != 1 || got.Rows[0].RowIndex != 1 || got.Rows[0].Output != list.Rows[0].Output {
		t.Fatalf("display row association: %+v", got)
	}
	empty := profileAlertList(block, &messages.AlertListBlock{})
	if empty.Rows == nil || empty.MoreUrl != nil {
		t.Errorf("empty list: %+v", empty)
	}
}

func TestProfileHeadingAndNoticesAPI(t *testing.T) {
	var section gen.ProfilePreviewSection
	setProfileContent(&section, messages.ProfileBlock{Kind: "heading", Header: &messages.HeaderBlock{
		Text: "Pods", URL: "https://muster.example.org/alert-groups/AG0000000000AA", ShowTitle: true, Status: "firing", StatusWord: "Firing", Emoji: "🟣", Color: "#010203"}})
	if h := section.Heading; h == nil || h.ShowNumber || !h.ShowTitle || h.Status != "firing" || h.StatusWord != "Firing" || h.Text != "Pods" || h.Emoji != "🟣" || h.Color != "#010203" {
		t.Errorf("heading: %+v", h)
	}
	section = gen.ProfilePreviewSection{}
	setProfileContent(&section, messages.ProfileBlock{Kind: "description", BodyText: &messages.TextBlock{Source: "note", Bold: true, Values: []string{}},
		Rows: []messages.ProfileRow{{AlertID: 33, Fingerprint: "x", Annotations: []messages.ProfileValue{{Key: "note", Values: []string{"first"}}}}}})
	if section.Text == nil || section.Text.Source != "note" || !section.Text.Bold || section.Rows == nil || (*section.Rows)[0].Fingerprint != "x" {
		t.Errorf("text: %+v", section)
	}
	section = gen.ProfilePreviewSection{}
	setProfileContent(&section, messages.ProfileBlock{Kind: "information", Information: &messages.InformationBlock{Caption: "Clock",
		Fields: []messages.ProfileInformationField{{Field: "duration", Caption: "Time", Icon: "⏱", Value: "40 min"}}}})
	if section.Information == nil || section.Information.Caption != "Clock" || section.Information.Fields[0].Value != "40 min" {
		t.Errorf("fields: %+v", section)
	}
	section = gen.ProfilePreviewSection{}
	setProfileContent(&section, messages.ProfileBlock{Kind: "service", Service: &messages.ServiceBlock{Items: []messages.ProfileNotice{{Field: "unclaimed", Text: "Unclaimed", Required: true}}}})
	if section.Service == nil || !section.Service.Items[0].Required {
		t.Errorf("service: %+v", section)
	}
	section = gen.ProfilePreviewSection{}
	setProfileContent(&section, messages.ProfileBlock{Kind: "buttons", Buttons: &messages.ButtonBlock{Items: []messages.ProfileButton{{Command: "resolve", Label: "Resolve"}}}})
	if section.Buttons == nil || section.Buttons.Items[0].Command != "resolve" {
		t.Errorf("buttons: %+v", section)
	}
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
)

// previewLayout is the layout of the Verification of S-215: the fields Severity and "Firing / total", the Alert list
// before the key labels and the description hidden.
const previewLayout = `{"order":["fields","text","alerts","labels"],"fields":[{"field":"severity"},` +
	`{"field":"firing_total"}],"show_summary":true,"show_description":false,"show_labels":true,"show_alerts":true,` +
	`"alerts_listed":5,"show_links":true}`

// layoutPreview drives previewTemplate for a Root message on the compact environment of the four messengers.
type layoutPreview struct {
	*compact
	h *Harness
}

// preview sends previewTemplate for a Root message with the fields of body, a JSON object's members without its
// braces, and answers its result, which must be 200.
func (p *layoutPreview) preview(body string) map[string]any {
	p.t.Helper()
	return p.api.json(http.MethodPost, "/api/v1/template-previews", `{"kind":"root_message",`+body+`}`,
		http.StatusOK)
}

// of is the preview of the Alert Group g on the Route route for the Destination dest in format, with the layout.
func (p *layoutPreview) of(route, g, dest, format, layout string) map[string]any {
	p.t.Helper()
	return p.preview(fmt.Sprintf(`"template":"","route_id":%q,"alert_group_id":%q,"destination_id":%q,"format":%q,`+
		`"message_layout":%s`, route, g, dest, format, layout))
}

// sends are the messages the fake servers were asked to send or edit so far: Mattermost's posts and their edits,
// Telegram's sendMessage and edit calls, Slack's chat methods and the bridge's messages.
func (p *layoutPreview) sends() int {
	p.t.Helper()
	n := 0
	for fake, sent := range map[string]func(fakeserver.Request) bool{
		p.h.Fakes.Mattermost: func(r fakeserver.Request) bool {
			return r.Method != http.MethodGet && strings.HasPrefix(r.Path, "/api/v4/posts")
		},
		p.h.Fakes.Telegram: func(r fakeserver.Request) bool {
			return strings.Contains(r.Path, "/sendMessage") || strings.Contains(r.Path, "/editMessage")
		},
		p.h.Fakes.Slack: func(r fakeserver.Request) bool { return strings.HasPrefix(r.Path, "/api/chat.") },
		p.h.Fakes.Bridge: func(r fakeserver.Request) bool {
			return r.Method != http.MethodGet && strings.Contains(r.Path, "/v1/messages")
		},
	} {
		var reqs []fakeserver.Request
		decode(p.t, call(p.t, http.MethodGet, fake+"/_fake/requests", ""), &reqs)
		for _, r := range reqs {
			if sent(r) {
				n++
			}
		}
	}
	return n
}

// payload is the payload of a preview.
func payload(out map[string]any) map[string]any {
	p, _ := out["payload"].(map[string]any)
	return p
}

// strs are the values of key in each object of list, as text.
func strs(list any, key string) []string {
	var out []string
	items, _ := list.([]any)
	for _, it := range items {
		if m, ok := it.(map[string]any); ok {
			out = append(out, fmt.Sprint(m[key]))
		}
	}
	return out
}

// order is the order of the layout of a preview, nil without a layout.
func order(out map[string]any) []string {
	l, _ := out["layout"].(map[string]any)
	var o []string
	items, _ := l["order"].([]any)
	for _, b := range items {
		o = append(o, fmt.Sprint(b))
	}
	return o
}

// TestLayoutPreview is the Verification of S-215 against `muster dev` and the fake Mattermost, Telegram and Slack
// servers and the fake bridge: previewTemplate of a Root message with an unsaved layout and a Destination gives, for
// an Alert Group of three Alerts, the Mattermost attachment with the layout's fields and its buttons and 16,383, the
// Slack blocks with their number and 3,000, the Telegram HTML with its keyboard and 4,096, and the bridge's buttons
// with the limit of the Bridge Connection's cached info, 1,000 once the fake bridge declares it (C-38.FR-10, FR-12,
// AC-8); the layout's order is the four blocks, a hidden one included, in every markup (C-38.FR-6); an Alert Group of
// another Route renders in this Route's language and layout, or in a language given, with every escape (C-38.AC-7);
// over a limit, the description is cut first while it shows, and the Alert list first while it is hidden, with the
// Alerts it named (C-38.AC-8); a Route without Alert Groups renders the example; a Route with a Root message template
// has no layout and its body in the place of the first of the three blocks (C-38.AC-6); a Responder's token gets 403
// and an Admin's 200 (C-38.FR-13); nothing is sent and no Desired state or open_group_updates row changes; a resolved
// Alert Group past retention.alert_details is 422 unknown_id at /alert_group_id (C-38.FR-11).
func TestLayoutPreview(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c, dests := newCompact(t, h, r)
	p := &layoutPreview{compact: c, h: h}
	mmD, tgD, slD, brD := dests[0], dests[1], dests[2], dests[3]
	route := c.routeOf("Infrastructure", "infra", []string{"alertname", "system", "team"}, dests, "")
	payments := c.routeOf("Payments", "payments", []string{"alertname"}, []string{mmD}, "")
	pr := layoutRoute{t: t, h: h, api: c.api, id: payments, path: "/api/v1/routes/" + payments}
	c.api.json(http.MethodPut, pr.path, pr.body(func(rt map[string]any) {
		rt["policy"].(map[string]any)["language"] = "ru"
	}), http.StatusOK, "If-Match", "*")
	empty := c.routeOf("Empty", "empty", []string{"alertname"}, []string{mmD}, "")
	const body = "BODY {{ .AlertGroup.Title }}"
	templated := c.routeOf("Templated", "templated", []string{"alertname"}, []string{mmD}, body)
	infra := func(more map[string]string) map[string]string {
		l := map[string]string{"category": "infra", "system": "kubernetes", "team": "payments", "cluster": "prod",
			"severity": "warning", "namespace": "checkout"}
		for k, v := range more {
			l[k] = v
		}
		return l
	}
	oom := map[string]string{"summary": "Container killed for memory", "description": "The container exceeded its limit."}
	g := c.fire("c1", "KubernetesContainerOOMKilled", oom, infra(map[string]string{"pod": "checkout-api-7d9f4"}),
		infra(map[string]string{"pod": "checkout-api-5b2c1", "cluster": "staging"}),
		infra(map[string]string{"pod": "checkout-worker-8e6a0"}))
	var nodes []map[string]string
	for i := 1; i <= 12; i++ {
		nodes = append(nodes, infra(map[string]string{"node": fmt.Sprintf("node-%02d", i)}))
	}
	twelve := c.fire("c2", "NodeDiskPressure", map[string]string{"summary": "Disk pressure on the nodes",
		"description": strings.Repeat("The kubelet reports disk pressure. ", 12)}, nodes...)
	pay := []map[string]string{{"category": "payments", "severity": "critical", "pod": "<pay-1>"},
		{"category": "payments", "severity": "critical", "pod": "<pay-2>"}}
	other := c.fire("p1", "PaymentsDown", map[string]string{"summary": "Payments *fail*"}, pay...)
	n := c.number(g)
	c.root(n)
	c.settled()
	check := func() {
		t.Helper()
		if check := c.api.json(http.MethodPost, "/api/v1/connections/"+c.br.conn+"/checks", "", http.StatusOK); check["ok"] !=
			true {
			t.Fatalf("check = %v", check)
		}
	}
	check()
	sendsBefore := p.sends()
	const desiredSQL = `SELECT count(*) + coalesce(sum(desired_version), 0) FROM deliveries`
	desired := h.count(t, desiredSQL)

	// One payload per messenger, the Destination's buttons and each messenger's limit (C-38.FR-10, FR-12).
	out := p.of(route, g, mmD, "markdown", previewLayout)
	att, _ := payload(out)["mattermost_attachment"].(map[string]any)
	fields, actions := strs(att["fields"], "title"), strs(att["actions"], "name")
	t.Logf("markdown: sample %v, length %v of %v, fields %v, actions %v", out["sample"], out["length"],
		out["messenger_limit"], fields, actions)
	if out["sample"] != "alert_group" || out["messenger_limit"] != float64(16383) ||
		!slices.Equal(fields, []string{"Severity", "Firing / total"}) || len(actions) == 0 ||
		!strings.Contains(fmt.Sprint(att["actions"]), "preview:acknowledge") ||
		strings.Contains(fmt.Sprint(att["actions"]), "secret:") || out["slack_block_count"] != nil ||
		!strings.HasPrefix(fmt.Sprint(att["title"]), fmt.Sprintf("#%d KubernetesContainerOOMKilled — ", n)) {
		t.Errorf("markdown %v", out)
	}
	out = p.of(route, g, slD, "mrkdwn", previewLayout)
	blocks, _ := payload(out)["slack_blocks"].([]any)
	t.Logf("mrkdwn: %v blocks, limit %v", out["slack_block_count"], out["messenger_limit"])
	if out["messenger_limit"] != float64(3000) || len(blocks) == 0 || out["slack_block_count"] != float64(len(blocks)) ||
		len(blocks) > 50 || !strings.Contains(fmt.Sprint(blocks), "muster_fields") {
		t.Errorf("mrkdwn %v", out)
	}
	out = p.of(route, g, tgD, "html", previewLayout)
	kb, _ := payload(out)["telegram_keyboard"].([]any)
	html, _ := payload(out)["telegram_html"].(string)
	t.Logf("html: limit %v, %d keyboard rows", out["messenger_limit"], len(kb))
	if out["messenger_limit"] != float64(4096) || len(kb) == 0 || !strings.Contains(html, "Firing / total") ||
		!strings.Contains(html, "3 / 3") || !strings.Contains(html, "KubernetesContainerOOMKilled") {
		t.Errorf("html %v", out)
	}
	out = p.of(route, g, brD, "commonmark", previewLayout)
	bb, _ := payload(out)["bridge_buttons"].([]any)
	t.Logf("commonmark: limit %v, order %v, %d buttons", out["messenger_limit"], order(out), len(bb))
	if out["messenger_limit"] != float64(4000) || len(bb) == 0 ||
		!slices.Equal(order(out), []string{"fields", "text", "alerts", "labels"}) {
		t.Errorf("commonmark %v", out)
	}

	// The layout's order is the four blocks, the hidden key labels included, in every markup (C-38.FR-6).
	hiddenLabels := strings.Replace(strings.Replace(previewLayout, `"fields","text","alerts","labels"`,
		`"alerts","fields","text","labels"`, 1), `"show_labels":true`, `"show_labels":false`, 1)
	for _, f := range []string{"markdown", "commonmark"} {
		out = p.of(route, g, brD, f, hiddenLabels)
		labels, _ := out["layout"].(map[string]any)["labels"].([]any)
		if !slices.Equal(order(out), []string{"alerts", "fields", "text", "labels"}) || len(labels) != 0 {
			t.Errorf("%s: order %v, labels %v", f, order(out), labels)
		}
	}

	// The Organization's set without a Destination; an Alert Group of another Route in this Route's language and
	// layout, or in a language given, with its pods escaped (C-38.AC-7).
	out = p.preview(fmt.Sprintf(`"template":"","route_id":%q,"alert_group_id":%q,"format":"markdown",`+
		`"message_layout":%s`, route, other, previewLayout))
	att, _ = payload(out)["mattermost_attachment"].(map[string]any)
	t.Logf("another route: %v", att["title"])
	if !strings.HasSuffix(fmt.Sprint(att["title"]), "PaymentsDown — Firing") ||
		!slices.Equal(strs(att["fields"], "title"), []string{"Severity", "Firing / total"}) ||
		len(strs(att["actions"], "name")) == 0 {
		t.Errorf("another route %v", out)
	}
	out = p.preview(fmt.Sprintf(`"template":"","route_id":%q,"alert_group_id":%q,"format":"html","language":"ru",`+
		`"message_layout":%s`, route, other, previewLayout))
	html, _ = payload(out)["telegram_html"].(string)
	t.Logf("another route in ru:\n%s", html)
	if !strings.Contains(html, "PaymentsDown") || !strings.Contains(html, "Горит") ||
		!strings.Contains(html, "&lt;pay-1&gt;") || strings.Contains(html, "<pay-1>") {
		t.Errorf("another route in ru %v", out)
	}

	// C-38.AC-8: over the limit, the description first while it shows, the Alert list first while it is hidden.
	shown := strings.Replace(previewLayout, `"show_description":false`, `"show_description":true`, 1)
	whole := p.preview(fmt.Sprintf(`"template":"","route_id":%q,"alert_group_id":%q,"format":"markdown",`+
		`"message_layout":%s`, route, twelve, previewLayout))
	limit := int(whole["length"].(float64)) - 5
	for layout, first := range map[string]string{shown: "description", previewLayout: "alerts"} {
		out = p.preview(fmt.Sprintf(`"template":"","route_id":%q,"alert_group_id":%q,"format":"markdown",`+
			`"length_limit":%d,"message_layout":%s`, route, twelve, limit, layout))
		cut, _ := out["cut"].(map[string]any)
		blocks, _ := cut["blocks"].([]any)
		t.Logf("cut at %d: %v", limit, cut)
		if len(blocks) == 0 || blocks[0] != first || cut["description"] != (first == "description") ||
			cut["alerts"] != float64(5) || out["truncated"] != true {
			t.Errorf("cut first %s: %v", first, out)
		}
	}

	// C-38.AC-7: no Alert Group at all, the example; C-38.AC-6: a Route with a Root message template has no layout,
	// and its body stands in the place of the Alert list, the first of the three blocks in the order.
	if out = p.preview(fmt.Sprintf(`"template":"","route_id":%q,"format":"markdown","message_layout":%s`, empty,
		previewLayout)); out["sample"] != "example" {
		t.Errorf("empty route %v", out)
	}
	out = p.preview(fmt.Sprintf(`"template":%q,"route_id":%q,"alert_group_id":%q,"format":"html",`+
		`"message_layout":%s`, body, templated, g, strings.Replace(previewLayout, `"fields","text","alerts"`,
		`"alerts","fields","text"`, 1)))
	output, _ := out["output"].(string)
	if out["layout"] != nil || !strings.Contains(output, "BODY KubernetesContainerOOMKilled") ||
		strings.Index(output, "Firing / total") < strings.Index(output, "BODY") {
		t.Errorf("templated %v", out)
	}

	// The fake bridge declares a max_body_length of 1,000, which the Connection's check caches (C-38.AC-8).
	t.Cleanup(func() {
		restore(t, http.MethodPut, c.br.fb+"/config", `{"limits":{"max_body_length":4000,"edit_max_age_seconds":null}}`)
	})
	c.br.configure(`{"limits":{"max_body_length":1000,"edit_max_age_seconds":null}}`)
	check()
	if out = p.of(route, twelve, brD, "commonmark", shown); out["messenger_limit"] != float64(1000) {
		t.Errorf("a bridge of 1,000: %v", out["messenger_limit"])
	}

	// C-38.FR-13: a Responder's token gets 403, an Admin's 200.
	admin := newAgent(t, r.App)
	if a := admin.signIn(devmode.AdminEmail, devmode.AdminPassword); a.status != http.StatusCreated {
		t.Fatalf("sign in = %d %s", a.status, a.body)
	}
	_, responder := personWithToken(t, admin, r.App, "rita", "responder")
	if a := responder.do(http.MethodPost, "/api/v1/template-previews", `{"kind":"root_message","template":""}`); a.status !=
		http.StatusForbidden {
		t.Errorf("a responder = %d %s", a.status, a.body)
	}

	// Nothing was sent, and no Desired state or open_group_updates row changed.
	if got := p.sends(); got != sendsBefore {
		t.Errorf("the previews sent %d messages", got-sendsBefore)
	}
	if d, u := h.count(t, desiredSQL), h.count(t, `SELECT count(*) FROM open_group_updates`); d != desired || u != 0 {
		t.Errorf("the deliveries and their Desired states %d, before %d; open_group_updates %d", d, desired, u)
	}

	// C-38.FR-11: a resolved Alert Group past retention.alert_details is offered no more: its Alerts resolve, then the
	// clock passes 91 days and the Leader removes its details.
	for i, l := range pay {
		b, _ := json.Marshal(l)
		c.alert("p1", fmt.Sprint("p1-", i), string(b), `,"status":"resolved"`)
	}
	c.notify("p1", "resolved")
	eventually(t, "the alert group to resolve", func() bool { return c.alertGroup(other)["status"] == "resolved" })
	if a := c.api.do(http.MethodPost, "/api/v1/template-previews", fmt.Sprintf(`{"kind":"root_message",`+
		`"template":"","route_id":%q,"alert_group_id":%q}`, route, other)); a.status != http.StatusOK {
		t.Errorf("resolved within retention = %d %s", a.status, a.body)
	}
	advance(t, r, 91*86400)
	eventually(t, "the leader to purge the details", func() bool {
		return h.count(t, `SELECT count(*) FROM alert_group_alerts m JOIN alert_groups g ON g.id = m.alert_group_id
			WHERE g.public_id = '`+other+`'`) == 0
	})
	a := c.api.do(http.MethodPost, "/api/v1/template-previews", fmt.Sprintf(`{"kind":"root_message","template":"",`+
		`"route_id":%q,"alert_group_id":%q}`, route, other))
	var problem struct {
		Errors []struct {
			Pointer string `json:"pointer"`
			Code    string `json:"code"`
		} `json:"errors"`
	}
	if json.Unmarshal(a.body, &problem) != nil || a.status != http.StatusUnprocessableEntity ||
		len(problem.Errors) != 1 || problem.Errors[0].Pointer != "/alert_group_id" ||
		problem.Errors[0].Code != "unknown_id" {
		t.Errorf("past retention = %d %s", a.status, a.body)
	}
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
)

// unsavedTestLayout is the editor's unsaved layout of the Verification of S-216: the Alert list first, then the fields
// "Firing / total" and Severity, the text and the key labels; three values in the Alert list, no other links.
var unsavedTestLayout = messageLayout(`"alerts","fields","text","labels"`,
	`{"field":"firing_total"},{"field":"severity"}`, true, false, 3)

// layoutTest drives testDestination with the layouts of Routes on the compact environment of the four messengers.
type layoutTest struct {
	*compact
	h *Harness
}

// test sends testDestination of dest with the members of body, a JSON object's members without its braces, and
// answers its status and body.
func (l *layoutTest) test(dest, body string) answer {
	l.t.Helper()
	return l.api.do(http.MethodPost, "/api/v1/destinations/"+dest+"/tests", "{"+body+"}")
}

// sent is testDestination of dest from source with the unsaved layout of route, which must answer 200, with its
// steps as name:class.
func (l *layoutTest) sent(dest, source, route, layout string) string {
	l.t.Helper()
	body := `"source":` + source
	if layout != "" {
		body += fmt.Sprintf(`,"route_id":%q,"message_layout":%s`, route, layout)
	}
	a := l.test(dest, body)
	var res destTestResult
	decode(l.t, a, &res)
	if a.status != http.StatusOK {
		l.t.Fatalf("test of %s = %d %s", dest, a.status, a.body)
	}
	return classes(res)
}

// edits are the edits of messages the fake servers received so far: Mattermost's patches, Telegram's editMessage
// calls, Slack's chat.update and the bridge's edits.
func (l *layoutTest) edits() int {
	l.t.Helper()
	n := 0
	for fake, edit := range map[string]func(fakeserver.Request) bool{
		l.h.Fakes.Mattermost: func(r fakeserver.Request) bool {
			return r.Method == http.MethodPut && strings.HasPrefix(r.Path, "/api/v4/posts/")
		},
		l.h.Fakes.Telegram: func(r fakeserver.Request) bool { return strings.Contains(r.Path, "/editMessage") },
		l.h.Fakes.Slack:    func(r fakeserver.Request) bool { return r.Path == "/api/chat.update" },
		l.h.Fakes.Bridge: func(r fakeserver.Request) bool {
			return r.Method != http.MethodGet && r.Method != http.MethodPost && strings.Contains(r.Path, "/v1/messages")
		},
	} {
		var reqs []fakeserver.Request
		decode(l.t, call(l.t, http.MethodGet, fake+"/_fake/requests", ""), &reqs)
		for _, r := range reqs {
			if edit(r) {
				n++
			}
		}
	}
	return n
}

// mmTest is the last test message of the fake Mattermost server and how many there are.
func (l *layoutTest) mmTest() (mmPost, int) {
	l.t.Helper()
	var out []mmPost
	for _, p := range l.posts() {
		if len(p.Attachments) == 1 && strings.HasPrefix(p.Attachments[0].Title, "🧪 Test message") {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return mmPost{}, 0
	}
	return out[len(out)-1], len(out)
}

// tgTest is the last test message of the Telegram channel and how many there are.
func (l *layoutTest) tgTest() (faketelegram.Message, int) {
	l.t.Helper()
	var out []faketelegram.Message
	for _, m := range l.tg.messages(faketelegram.ChannelID) {
		if strings.HasPrefix(m.Text, "🧪 Test message") {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return faketelegram.Message{}, 0
	}
	return out[len(out)-1], len(out)
}

// slTest is the last test message of the Slack channel, its fields and how many there are.
func (l *layoutTest) slTest() (slackMessage, []string, int) {
	l.t.Helper()
	var out []slackMessage
	for _, m := range l.sl.messages() {
		if strings.HasPrefix(m.Text, "🧪 Test message") {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return slackMessage{}, nil, 0
	}
	m := out[len(out)-1]
	var fields []string
	for _, a := range m.Attachments {
		for _, b := range a.Blocks {
			if b.BlockID == "muster_fields" {
				for _, f := range b.Fields {
					fields = append(fields, f.Text)
				}
			}
		}
	}
	return m, fields, len(out)
}

// brTest is the last test message of the fake bridge — the names of its layout's fields, its layout's order and the
// number of its Mentions — and how many there are.
func (l *layoutTest) brTest() ([]string, []string, int, int) {
	l.t.Helper()
	tests := l.br.testMessages()
	if len(tests) == 0 {
		return nil, nil, 0, 0
	}
	m := tests[len(tests)-1]
	if m.Envelope.Layout == nil {
		l.t.Fatalf("the bridge's test message has no layout: %+v", m.Envelope)
	}
	var names, order []string
	for _, f := range m.Envelope.Layout.Fields {
		names = append(names, f.Name)
	}
	if o := m.Envelope.Layout.Order; o != nil {
		for _, b := range *o {
			order = append(order, string(b))
		}
	}
	return names, order, len(m.Envelope.Mentions), len(tests)
}

// problem is the first error of a refusal of testDestination, which must answer status.
func (l *layoutTest) problem(dest, body string, status int) (string, string) {
	l.t.Helper()
	a := l.test(dest, body)
	var p struct {
		Errors []struct {
			Pointer string `json:"pointer"`
			Code    string `json:"code"`
		} `json:"errors"`
	}
	if json.Unmarshal(a.body, &p) != nil || a.status != status || len(p.Errors) == 0 {
		l.t.Errorf("%s = %d %s", body, a.status, a.body)
		return "", ""
	}
	return p.Errors[0].Pointer, p.Errors[0].Code
}

// TestLayoutTestMessage is the Verification of S-216 against `muster dev` and the fake Mattermost, Telegram and Slack
// servers and the fake bridge. A test message of a Destination of the Route "Infrastructure", which saved the layout of
// C-38.AC-2, built from an Alert Group of the Route shows the Route's layout — Severity, Started, "Firing / total" and
// cluster — and one built from the example Muster's default, whatever layout the Default route saved (C-38.AC-9). The
// editor's unsaved layout with the Route and an Alert Group of the Route "Payments" sends one "🧪 Test message" with
// that layout, as the Route renders it, to each messenger — the fields, their order and the Alert list's in
// Mattermost, Telegram and Slack and in the bridge's layout — with no Mention, no change of any Desired state, no
// open_group_updates row, no edit of an open Root message and the saved layout unchanged (C-38.FR-17, C-38.AC-12,
// C-16.FR-1 as revised for L2); an outgoing webhook runs its test event as before. message_layout without route_id
// is 422 required at /route_id, an invalid layout gets the codes of S-210 under /message_layout, a Route that is not
// one of the Destination's is 422 unknown_id at /route_id, and without a layout an Alert Group of another Route is
// still 422 unknown_id. A Responder's token gets 403 and sends nothing, and the Audit log entry destination.tested
// names the source, the Route and message_layout, the layout as given, which the Route does not store.
func TestLayoutTestMessage(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c, dests := newCompact(t, h, r)
	l := &layoutTest{compact: c, h: h}
	mmD, tgD, slD, brD := dests[0], dests[1], dests[2], dests[3]
	hook := c.webhook("layout-hook", "layout", `[]`)["id"].(string)
	route := c.routeOf("Infrastructure", "infra", []string{"alertname", "system", "team"},
		append(slices.Clone(dests), hook), "")
	payments := c.routeOf("Payments", "payments", []string{"alertname"}, []string{mmD}, "")
	saved := messageLayout(`"fields","text","alerts","labels"`, acFields, false, true, 5)
	lr := layoutRoute{t: t, h: h, api: c.api, id: route, path: "/api/v1/routes/" + route}
	c.api.json(http.MethodPut, lr.path, lr.body(withLayout(saved)), http.StatusOK, "If-Match", "*")
	var routes struct {
		Items []map[string]any `json:"items"`
	}
	decode(t, c.api.do(http.MethodGet, "/api/v1/routes", ""), &routes)
	def := routes.Items[slices.IndexFunc(routes.Items, func(rt map[string]any) bool { return rt["is_default"] == true })]
	dr := layoutRoute{t: t, h: h, api: c.api, id: def["id"].(string), path: "/api/v1/routes/" + def["id"].(string)}
	c.api.json(http.MethodPut, dr.path, dr.body(withLayout(saved)), http.StatusOK, "If-Match", "*")
	if lr.stored() != "5" || dr.stored() != "5" {
		t.Fatalf("the saved layouts: %s, %s", lr.stored(), dr.stored())
	}

	infra := func(cluster, pod string) map[string]string {
		return map[string]string{"category": "infra", "system": "kubernetes", "team": "payments", "cluster": cluster,
			"severity": "warning", "namespace": "checkout", "pod": pod}
	}
	g := c.fire("c1", "KubernetesContainerOOMKilled", map[string]string{"summary": "Container killed for memory",
		"description": "The container exceeded its limit."}, infra("prod", "checkout-api-7d9f4"),
		infra("staging", "checkout-api-5b2c1"), infra("prod", "checkout-worker-8e6a0"))
	pay := []map[string]string{{"category": "payments", "severity": "critical", "pod": "pay-1"},
		{"category": "payments", "severity": "critical", "pod": "pay-2"}}
	other := c.fire("p1", "PaymentsDown", map[string]string{"summary": "Payments fail"}, pay...)
	c.root(c.number(g))
	c.root(c.number(other))
	c.settled()
	const desiredSQL = `SELECT count(*) + coalesce(sum(desired_version), 0) FROM deliveries`
	const updatesSQL = `SELECT count(*) FROM open_group_updates`
	desired, updates, edits := h.count(t, desiredSQL), h.count(t, updatesSQL), l.edits()

	// C-38.AC-9: from an Alert Group of the Route, the Route's layout; from the example, Muster's default.
	if got := l.sent(mmD, fmt.Sprintf(`{"kind":"alert_group","alert_group_id":%q}`, g), "", ""); got !=
		"message:none,press:none" {
		t.Errorf("the test from the alert group: %s", got)
	}
	post, _ := l.mmTest()
	att := post.attachment(t)
	t.Logf("C-38.AC-9 from the alert group: %v | %q", mmFields(att), att.Text)
	if fieldTitles(att) != "Severity Started Firing / total cluster" || !strings.Contains(att.Title,
		"KubernetesContainerOOMKilled") || strings.Contains(att.Text, "The container exceeded its limit.") {
		t.Errorf("the route's layout %v\n%s", mmFields(att), att.Text)
	}
	l.sent(mmD, example, "", "")
	post, _ = l.mmTest()
	att = post.attachment(t)
	t.Logf("C-38.AC-9 from the example: %v", mmFields(att))
	if fieldTitles(att) != "Severity Route Started" || !strings.Contains(att.Text, "The checkout service answers") {
		t.Errorf("the example in Muster's default %v\n%s", mmFields(att), att.Text)
	}

	// C-38.FR-17, C-38.AC-12: the unsaved layout from an Alert Group of another Route, in each messenger.
	source := fmt.Sprintf(`{"kind":"alert_group","alert_group_id":%q}`, other)
	_, mmBefore := l.mmTest()
	if got := l.sent(mmD, source, route, unsavedTestLayout); got != "message:none,press:none" {
		t.Errorf("mattermost: %s", got)
	}
	post, mmAfter := l.mmTest()
	att = post.attachment(t)
	t.Logf("mattermost: %q %v | %q, message %q", att.Title, mmFields(att), att.Text, post.Message)
	alerts, summary := strings.Index(att.Text, "pay-1"), strings.Index(att.Text, "Payments fail")
	if mmAfter != mmBefore+1 || !strings.Contains(att.Title, "PaymentsDown") ||
		fieldTitles(att) != "Firing / total Severity" || post.Message != "" || strings.Contains(att.Text, "@") ||
		alerts < 0 || summary < alerts {
		t.Errorf("mattermost %v\n%s", mmFields(att), att.Text)
	}
	_, tgBefore := l.tgTest()
	if got := l.sent(tgD, source, route, unsavedTestLayout); got != "message:none" {
		t.Errorf("telegram: %s", got)
	}
	tm, tgAfter := l.tgTest()
	t.Logf("telegram:\n%s", tm.Text)
	firing, severity := strings.Index(tm.Text, "Firing / total: 2 / 2"), strings.Index(tm.Text, "Severity: critical")
	if tgAfter != tgBefore+1 || !strings.Contains(tm.Text, "PaymentsDown") || firing < 0 || severity < firing ||
		strings.Contains(tm.Text, "tg://user") || strings.Contains(tm.Text, "Started:") {
		t.Errorf("telegram\n%s", tm.Text)
	}
	_, _, slBefore := l.slTest()
	if got := l.sent(slD, source, route, unsavedTestLayout); got != "message:none" {
		t.Errorf("slack: %s", got)
	}
	sm, slFields, slAfter := l.slTest()
	t.Logf("slack: %q %q", sm.Text, slFields)
	if slAfter != slBefore+1 || !strings.Contains(sm.Text, "PaymentsDown") ||
		!slices.Equal(slFields, []string{"*Firing / total*\n2 / 2", "*Severity*\ncritical"}) ||
		strings.Contains(string(sm.Blocks)+string(sm.Message.Attachments), "<@") {
		t.Errorf("slack %q %q", sm.Text, slFields)
	}
	_, _, _, brBefore := l.brTest()
	if got := l.sent(brD, source, route, unsavedTestLayout); got != "message:none" {
		t.Errorf("bridge: %s", got)
	}
	names, order, mentions, brAfter := l.brTest()
	t.Logf("bridge: fields %v, order %v, %d mentions", names, order, mentions)
	if brAfter != brBefore+1 || !slices.Equal(names, []string{"Firing / total", "Severity"}) ||
		!slices.Equal(order, []string{"alerts", "fields", "text", "labels"}) || mentions != 0 {
		t.Errorf("bridge fields %v, order %v, %d mentions", names, order, mentions)
	}
	// An outgoing webhook ignores the layout and runs its test event as before.
	before := len(c.received("layout"))
	plain := l.sent(hook, example, "", "")
	laidOut := l.sent(hook, fmt.Sprintf(`{"kind":"alert_group","alert_group_id":%q}`, g), route,
		unsavedTestLayout)
	got := c.received("layout")
	if plain != "event:none" || laidOut != plain || len(got) != before+2 || got[len(got)-1].Body.Event != "test" {
		t.Errorf("the webhook: %s, with the layout %s, %d received", plain, laidOut, len(got)-before)
	}

	// Nothing else changed: no Desired state, no open_group_updates row, no edit, the saved layout.
	if d, u := h.count(t, desiredSQL), h.count(t, updatesSQL); d != desired || u != updates {
		t.Errorf("the deliveries and their Desired states %d, before %d; open_group_updates %d, before %d", d,
			desired, u, updates)
	}
	if got := l.edits(); got != edits {
		t.Errorf("the tests edited %d messages", got-edits)
	}
	rt, _ := lr.read()
	if order, fields, listed, description := layoutOf(t, rt); lr.stored() != "5" ||
		!slices.Equal(order, []string{"fields", "text", "alerts", "labels"}) || len(fields) != 4 || listed != float64(5) ||
		description != false {
		t.Errorf("the saved layout changed: %v %v %v %v", order, fields, listed, description)
	}

	// The refusals of S-210's checks and of the Route.
	for _, tc := range []struct {
		dest, body, pointer, code string
	}{
		{mmD, `"source":{"kind":"example"},"message_layout":` + unsavedTestLayout, "/route_id", "required"},
		{mmD, fmt.Sprintf(`"source":{"kind":"example"},"route_id":%q,"message_layout":%s`, route,
			messageLayout(`"alerts","fields","text","labels"`, `{"field":"severity"}`, true, false, 0)),
			"/message_layout/alerts_listed", "out_of_range"},
		{mmD, fmt.Sprintf(`"source":{"kind":"example"},"route_id":%q,"message_layout":%s`, route,
			messageLayout(`"alerts","alerts","text","labels"`, `{"field":"severity"}`, true, false, 3)),
			"/message_layout/order/1", "duplicate"},
		{tgD, fmt.Sprintf(`"source":{"kind":"example"},"route_id":%q,"message_layout":%s`, payments,
			unsavedTestLayout), "/route_id", "unknown_id"},
		{tgD, `"source":` + source, "/source/alert_group_id", "unknown_id"},
	} {
		if pointer, code := l.problem(tc.dest, tc.body, http.StatusUnprocessableEntity); pointer != tc.pointer ||
			code != tc.code {
			t.Errorf("%s: %s %s", tc.body, pointer, code)
		}
	}

	// C-38.AC-12: a Responder's token gets 403 and sends nothing.
	admin := newAgent(t, r.App)
	if a := admin.signIn(devmode.AdminEmail, devmode.AdminPassword); a.status != http.StatusCreated {
		t.Fatalf("sign in = %d %s", a.status, a.body)
	}
	_, responder := personWithToken(t, admin, r.App, "rita", "responder")
	_, mmBefore = l.mmTest()
	if a := responder.do(http.MethodPost, "/api/v1/destinations/"+mmD+"/tests", fmt.Sprintf(`{"source":%s,`+
		`"route_id":%q,"message_layout":%s}`, source, route, unsavedTestLayout)); a.status != http.StatusForbidden {
		t.Errorf("a responder = %d %s", a.status, a.body)
	}
	if _, n := l.mmTest(); n != mmBefore {
		t.Errorf("the responder's test sent %d messages", n-mmBefore)
	}

	// The Audit log names the source, the Route and the layout as given, which the Route did not store.
	type entry struct {
		ResourceID string         `json:"resource_id"`
		Details    map[string]any `json:"details"`
	}
	var audit struct {
		Items []entry `json:"items"`
	}
	decode(t, c.api.do(http.MethodGet, "/api/v1/audit-log?action=destination.tested&limit=20", ""), &audit)
	i := slices.IndexFunc(audit.Items, func(e entry) bool { return e.ResourceID == brD })
	if i < 0 {
		t.Fatalf("no destination.tested of the bridge in %+v", audit.Items)
	}
	b, _ := json.Marshal(audit.Items[i].Details)
	t.Logf("destination.tested: %s", b)
	src, _ := audit.Items[i].Details["source"].(map[string]any)
	var given any
	if err := json.Unmarshal([]byte(unsavedTestLayout), &given); err != nil {
		t.Fatal(err)
	}
	if audit.Items[i].Details["route_id"] != route || src["alert_group_id"] != other ||
		!reflect.DeepEqual(audit.Items[i].Details["message_layout"], given) {
		t.Errorf("the audit log entry %s", b)
	}
}

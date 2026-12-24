// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakebridge"
)

// orderLayout is a message layout as the API takes it: the blocks in order, the fields of C-38.AC-2, the description
// and the key labels shown or not, and the summary, the Alert list of five values and the other links shown.
func orderLayout(order string, description, labels bool) string {
	return fmt.Sprintf(`{"order":[%s],"fields":[%s],"show_summary":true,"show_description":%v,"show_labels":%v,`+
		`"show_alerts":true,"alerts_listed":5,"show_links":true}`, order, acFields, description, labels)
}

// rawMessage is a message of the fake bridge as /_fake/messages lists it, its envelope and edits as raw JSON.
type rawMessage struct {
	ID       string            `json:"id"`
	Envelope json.RawMessage   `json:"envelope"`
	Edits    []json.RawMessage `json:"edits"`
}

// latest is the layout of the fake bridge's message id as it is now — that of its last edit, or of the message when it
// was never edited — with its body, and the layout as the fake recorded it, raw JSON, empty without one.
func (e *brd) latest(id string) (*gen.Layout, string, string) {
	e.t.Helper()
	var all []rawMessage
	decode(e.t, call(e.t, http.MethodGet, e.fb+"/messages", ""), &all)
	i := slices.IndexFunc(all, func(m rawMessage) bool { return m.ID == id })
	if i < 0 {
		e.t.Fatalf("no message %s", id)
	}
	last := all[i].Envelope
	if n := len(all[i].Edits); n > 0 {
		last = all[i].Edits[n-1]
	}
	var c struct {
		Layout *gen.Layout `json:"layout"`
		Body   string      `json:"body"`
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(last, &c); err != nil {
		e.t.Fatal(err)
	}
	if err := json.Unmarshal(last, &members); err != nil {
		e.t.Fatal(err)
	}
	return c.Layout, c.Body, string(members["layout"])
}

// waitOrder waits until the fake bridge's message id has a layout with the order want, and returns it as latest does.
func (e *brd) waitOrder(id string, want ...string) (*gen.Layout, string, string) {
	e.t.Helper()
	var (
		l         *gen.Layout
		body, raw string
	)
	eventually(e.t, fmt.Sprintf("the order %v in %s", want, id), func() bool {
		l, body, raw = e.latest(id)
		return slices.Equal(orderNames(l), want)
	})
	return l, body, raw
}

// orderNames is the order of a layout, nil without one.
func orderNames(l *gen.Layout) []string {
	if l == nil || l.Order == nil {
		return nil
	}
	var out []string
	for _, b := range *l.Order {
		out = append(out, string(b))
	}
	return out
}

// fieldsOf are the fields of a layout as name=value.
func fieldsOf(l *gen.Layout) []string {
	var out []string
	for _, f := range l.Fields {
		out = append(out, f.Name+"="+f.Value)
	}
	return out
}

// reRendered waits until the re-renders of open Root messages ran and every delivery was sent.
func (e *brd) reRendered() {
	e.t.Helper()
	eventually(e.t, "the re-render and its edits", func() bool {
		return e.h.count(e.t, `SELECT count(*) FROM open_group_updates`) == 0 &&
			e.h.count(e.t, `SELECT count(*) FROM deliveries WHERE state = 'pending'`) == 0
	})
}

// bridgeCheck runs `muster bridge check` against the fake bridge's second bot on ch-alerts without a person, fails the
// test unless every step passes, and returns the layouts of the messages the run posted, each followed by those of
// its edits.
func (e *brd) bridgeCheck() []*gen.Layout {
	e.t.Helper()
	before := len(e.botMessages(2))
	token := filepath.Join(e.t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(devmode.BridgeSecondBotToken+"\n"), 0o600); err != nil {
		e.t.Fatal(err)
	}
	code, stdout, stderr := e.h.runCLIEnv(e.t, nil, "bridge", "check", e.h.Fakes.Bridge, "--token-file", token,
		"--channel", fakebridge.ChannelAlerts, "--no-interactive")
	if code != 0 || strings.Contains(stdout, "FAIL") || !strings.Contains(stdout, "PASS post") ||
		!strings.Contains(stdout, "PASS edit") {
		e.t.Fatalf("exit %d, stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	var out []*gen.Layout
	for _, m := range e.botMessages(2)[before:] {
		out = append(out, m.Envelope.Layout)
		for _, c := range m.Edits {
			out = append(out, c.Layout)
		}
	}
	if len(out) == 0 {
		e.t.Fatal("the check posted nothing")
	}
	return out
}

// botMessages are the messages of the fake bridge's bot n, in the order they were posted.
func (e *brd) botMessages(n int) []fakebridge.Message {
	e.t.Helper()
	return slices.DeleteFunc(e.all(), func(m fakebridge.Message) bool { return m.Bot != n })
}

// TestBridgeLayoutOrder is the Verification of S-212 against `muster dev` and the fake bridge (C-38.FR-6, C-38.AC-2,
// C-38.AC-11). A Root message of a Route without a layout of its own carries Muster's default order spelled out. The
// layout of C-38.AC-2 edits it to a `layout` with the four fields Severity, Started, "Firing / total" (2 / 3) and the
// label cluster in their order, an empty description, the key labels without cluster and `order` fields, text,
// alerts, labels, beside a body in that order. The Alert list before the fields with the key labels hidden edits it to
// `order` alerts, fields, text, labels with `labels` an empty list. `muster bridge check` passes against the fake,
// which records the order of its messages and edits, and against the fake with ignore_order, a bridge that ignores
// `order`, to which delivery keeps posting too. A Route with its own root_message template sends no layout, so no
// order; a body cut to a limit of 1000 cuts the description from the layout too and keeps its order and its fields.
func TestBridgeLayoutOrder(t *testing.T) {
	h, checkPhase := legacyLayouts(t)
	defer checkPhase()
	e := newBRD(t, h, h.Replicas[0])
	t.Cleanup(func() { restore(t, http.MethodPut, e.fb+"/config", `{"ignore_order":false}`) })
	dest := e.destination("alerts", fakebridge.ChannelAlerts)
	route := e.route("ord", "ord", []string{dest}, calm)
	rt := layoutRoute{t: t, h: h, api: e.api, id: route, path: "/api/v1/routes/" + route}
	put := func(path string, change func(r map[string]any)) {
		t.Helper()
		l := rt
		l.path = path
		e.api.json(http.MethodPut, path, l.body(change), http.StatusOK, "If-Match", "*")
	}
	put(rt.path, func(r map[string]any) {
		r["own_message_labels"], r["message_labels"] = true, []string{"namespace", "cluster"}
	})
	labels := func(cluster, pod string) string {
		return fmt.Sprintf(`{"team":"ord","cluster":%q,"namespace":"shop","pod":%q,"severity":"critical"}`, cluster,
			pod)
	}
	const annotations = `,"annotations":{"summary":"Pods are down","description":"The pods of the shop do not answer."}`
	e.group("o1", "PodDown")
	for _, pod := range []string{"p1", "p2", "p3"} {
		e.alert("o1", pod, labels("ord1", pod), annotations)
	}
	e.notify("o1", "first notification")
	e.alert("o1", "p2", labels("ord1", "p2"), annotations+`,"status":"resolved"`)
	e.notify("o1", "one alert resolved")
	root := e.waitIn(fakebridge.ChannelAlerts, "PodDown")
	_, _, raw := e.waitOrder(root.ID, "fields", "text", "labels", "alerts")
	t.Logf("Muster's default: %s", raw)
	e.reRendered()

	// C-38.AC-2: the fields in the layout's order, the description hidden, the Alert list before the key labels.
	put(rt.path, withLayout(orderLayout(`"fields","text","alerts","labels"`, false, true)))
	l, body, raw := e.waitOrder(root.ID, "fields", "text", "alerts", "labels")
	pos := func(s string) int { return strings.Index(body, s) }
	if f := fieldsOf(l); len(f) != 4 || !strings.HasPrefix(f[0], "Severity=") || !strings.HasPrefix(f[1], "Started=") ||
		f[2] != "Firing / total=2 / 3" || f[3] != "cluster=ord1" || l.Description != "" ||
		l.Summary != "Pods are down" || !slices.Equal(l.Labels, []gen.LayoutLabel{{Key: "namespace", Value: "shop"}}) ||
		l.Alerts.IsNull() || pos("Severity") < 0 || pos("Severity") > pos("Pods are down") ||
		pos("Pods are down") > pos("pod: ") || pos("pod: ") > pos("namespace") ||
		strings.Contains(body, "do not answer") {
		t.Fatalf("C-38.AC-2: layout %s, body %q", raw, body)
	}
	t.Logf("C-38.AC-2: order %v, fields %v, description %q", orderNames(l), fieldsOf(l), l.Description)
	e.reRendered()

	// C-38.AC-11: the Alert list before the fields, the key labels hidden and empty.
	ac11 := orderLayout(`"alerts","fields","text","labels"`, true, false)
	put(rt.path, withLayout(ac11))
	l, body, raw = e.waitOrder(root.ID, "alerts", "fields", "text", "labels")
	if l.Labels == nil || len(l.Labels) != 0 || !strings.Contains(raw, `"labels":[]`) ||
		!strings.Contains(raw, `"order":["alerts","fields","text","labels"]`) || l.Alerts.IsNull() ||
		len(l.Fields) != 4 || strings.Index(body, "pod: ") > strings.Index(body, "Severity") {
		t.Fatalf("C-38.AC-11: layout %s, body %q", raw, body)
	}
	t.Logf("C-38.AC-11: order %v, labels %v", orderNames(l), l.Labels)
	e.reRendered()

	// muster bridge check against the fake, which renders order: every step passes, and the fake keeps the order of
	// the check's messages and edits.
	for _, cl := range e.bridgeCheck() {
		if !slices.Equal(orderNames(cl), []string{"alerts", "fields", "text", "labels"}) {
			t.Fatalf("a layout of the check against the fake %+v", cl)
		}
	}

	// A Route with its own root_message template: no layout, so no order.
	tpl := e.route("tplord", "tplord", []string{dest}, func(p map[string]any) {
		calm(p)
		p["templates"] = map[string]any{"root_message": "Rendered by the template of {{ .AlertGroup.Title }}"}
	})
	put("/api/v1/routes/"+tpl, withLayout(ac11))
	e.group("t1", "TemplatedOrder")
	e.alert("t1", "t1", `{"team":"tplord","cluster":"tplord"}`, "")
	e.notify("t1", "first notification")
	tm := e.waitIn(fakebridge.ChannelAlerts, "TemplatedOrder")
	if _, tb, traw := e.latest(tm.ID); traw != "" ||
		!strings.Contains(tb, "Rendered by the template of TemplatedOrder") {
		t.Fatalf("a Route's own template: layout %s, body %q", traw, tb)
	}
	e.settled()

	// A body cut to a limit of 1000: the description goes from the body and from the layout, the order and the fields
	// stay.
	e.configure(`{"limits":{"max_body_length":1000,"edit_max_age_seconds":null}}`)
	e.checkEverywhere()
	e.group("l1", "LongOrder")
	for _, pod := range []string{"l1", "l2", "l3"} {
		e.alert("l1", pod, labels("long", pod), `,"annotations":{"summary":"Queue is long","description":"`+
			strings.Repeat("d", 1500)+`"}`)
	}
	e.notify("l1", "first notification")
	cut := e.waitIn(fakebridge.ChannelAlerts, "LongOrder")
	cl, cb, craw := e.latest(cut.ID)
	if cl == nil || utf8.RuneCountInString(cb) > 1000 || strings.Contains(cb, "ddd") || cl.Description != "" ||
		!slices.Equal(orderNames(cl), []string{"alerts", "fields", "text", "labels"}) || len(cl.Fields) != 4 ||
		len(cl.Labels) != 0 || (cl.Summary != "") != strings.Contains(cb, "Queue is long") {
		t.Fatalf("a cut Root message: layout %s, body %q", craw, cb)
	}
	t.Logf("cut: body %d code points, description %q, order %v", utf8.RuneCountInString(cb), cl.Description,
		orderNames(cl))
	e.configure(`{"limits":{"max_body_length":4000,"edit_max_age_seconds":null}}`)
	e.checkEverywhere()
	e.settled()

	// A bridge that ignores order: delivery posts to it as before, and muster bridge check passes against it.
	e.configure(`{"ignore_order":true}`)
	e.group("i1", "IgnoredOrder")
	e.alert("i1", "i1", labels("ignored", "i1"), annotations)
	e.notify("i1", "first notification")
	ignored := e.waitIn(fakebridge.ChannelAlerts, "IgnoredOrder")
	if il, _, iraw := e.latest(ignored.ID); il == nil || il.Order != nil || strings.Contains(iraw, `"order"`) ||
		il.Title != "IgnoredOrder" || len(il.Fields) != 4 {
		t.Fatalf("a Root message to a bridge that ignores order: %s", iraw)
	}
	for _, cl := range e.bridgeCheck() {
		if cl == nil || cl.Order != nil {
			t.Fatalf("a layout of the check against a bridge that ignores order %+v", cl)
		}
	}
	e.configure(`{"ignore_order":false}`)
}

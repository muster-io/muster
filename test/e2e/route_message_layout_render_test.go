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

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
	"github.com/muster-io/muster/internal/groups"
)

// acFields are the fields of the layout of C-38.AC-2: Severity, Started, "Firing / total" and the label cluster.
const acFields = `{"field":"severity"},{"field":"started"},{"field":"firing_total"},{"field":"label","label":"cluster"}`

// messageLayout is a message layout as the API takes it, with the blocks in order, the fields, the description and the
// other links shown or not and the values of the Alert list; the summary, the key labels and the Alert list show.
func messageLayout(order, fields string, description, links bool, listed int) string {
	return fmt.Sprintf(`{"order":[%s],"fields":[%s],"show_summary":true,"show_description":%v,"show_labels":true,`+
		`"show_alerts":true,"alerts_listed":%d,"show_links":%v}`, order, fields, description, listed, links)
}

// patches are the edits of the Mattermost post id the fake server received, with their bodies.
func (c *compact) patches(id string) []string {
	c.t.Helper()
	var out []string
	for _, r := range c.calls(http.MethodPut, "/api/v4/posts/"+id+"/patch") {
		out = append(out, r.Body)
	}
	return out
}

// tgLatest is the text of a Telegram post as it is now, after its last edit.
func tgLatest(m faketelegram.Message) string {
	return m.Text
}

// slFields are the fields of the section of fields of the last Slack Root message of #n titled title, and the block ids
// of its attachment in their order.
func (c *compact) slFields(n int, title string) ([]string, []string) {
	c.t.Helper()
	m := c.sl.root(n, title)
	var fields, ids []string
	for _, b := range m.Attachments[0].Blocks {
		ids = append(ids, b.BlockID)
		if b.BlockID == "muster_fields" {
			for _, f := range b.Fields {
				fields = append(fields, f.Text)
			}
		}
	}
	return fields, ids
}

// mmFields are the short fields of a Mattermost attachment as name and value.
func mmFields(a mmAttachment) []string {
	out := make([]string, len(a.Fields))
	for i, f := range a.Fields {
		out[i] = f.Title + "=" + f.Value
		if !f.Short {
			out[i] += "(long)"
		}
	}
	return out
}

// settled waits until the re-renders of open Root messages ran and every delivery was sent.
func (c *compact) settled() {
	c.t.Helper()
	eventually(c.t, "the re-render and its edits", func() bool {
		return c.h.count(c.t, `SELECT count(*) FROM open_group_updates`) == 0 &&
			c.h.count(c.t, `SELECT count(*) FROM deliveries WHERE state = 'pending'`) == 0
	})
}

// TestRouteMessageLayoutRender is the Verification of S-211 against `muster dev` and the fake Mattermost, Telegram and
// Slack servers. The Route "Infrastructure" follows Muster's default first and renders the Root message of C-29.AC-1
// (C-38.AC-1). The layout of C-38.AC-2 — Severity, Started, "Firing / total" and the label cluster, the description
// hidden and the Alert list before the key labels — edits the Root message of an Alert Group of three Alerts, two
// firing, once, Quietly and without a new post: four short fields in Mattermost with "2 / 3" and "2 values", the Alert
// list above the key labels without cluster and no description; four lines in Telegram; one section's four fields in
// Slack. The Fields block moved below the Text block keeps the attachment's fields; every movable block and the other
// links hidden keep the title with the status, the buttons and "Open in Muster" (C-38.AC-3). A Root message template
// stands at the place of the first of the text, key labels and Alert list blocks, with the fields of the layout
// (C-38.AC-6). An Alert list of 3 values names three nodes and "…and 9 more" for twelve Alerts in every messenger
// (C-38.AC-11). Three saves before the re-render runs leave one pending row and one edit per Root message, and a save
// that alters no Root message edits none (C-38.AC-5). A Route that delivers to a Team's Destination renders its layout
// there with the Team Destination's Mentions and button set, and its edit carries no Mention (C-38.FR-1).
func TestRouteMessageLayoutRender(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	route := c.routeOf("Infrastructure", "infra", []string{"alertname", "system", "team"}, dests, "")
	rt := layoutRoute{t: t, h: h, api: c.api, id: route, path: "/api/v1/routes/" + route}
	put := func(change func(r map[string]any)) {
		t.Helper()
		c.api.json(http.MethodPut, rt.path, rt.body(change), http.StatusOK, "If-Match", "*")
	}
	put(func(r map[string]any) {
		r["own_message_labels"], r["message_labels"] = true, []string{"system", "team", "namespace", "cluster"}
	})
	infra := func(more map[string]string) map[string]string {
		l := map[string]string{"category": "infra", "system": "kubernetes", "team": "payments", "cluster": "prod",
			"severity": "warning"}
		for k, v := range more {
			l[k] = v
		}
		return l
	}
	oom := map[string]string{"summary": "Container killed for memory", "description": "The container exceeded its limit."}
	pods := []map[string]string{
		infra(map[string]string{"namespace": "checkout", "pod": "checkout-api-7d9f4"}),
		infra(map[string]string{"namespace": "checkout", "pod": "checkout-api-5b2c1", "cluster": "staging"}),
		infra(map[string]string{"namespace": "checkout", "pod": "checkout-worker-8e6a0"})}
	g := c.fire("c1", "KubernetesContainerOOMKilled", oom, pods...)
	resolved, _ := json.Marshal(pods[2])
	extra, _ := json.Marshal(oom)
	c.alert("c1", "c1-2", string(resolved), `,"annotations":`+string(extra)+`,"status":"resolved"`)
	c.notify("c1", "one alert resolved")
	n := c.number(g)
	link := devmode.PublicURL + "/alert-groups/" + g
	podsLine := "pod: checkout-api-5b2c1, checkout-api-7d9f4, ~~checkout-worker-8e6a0~~"
	root := c.root(n)
	eventually(t, "the resolved pod in the root message", func() bool {
		return strings.Contains(c.post(root.ID).attachment(t).Text, podsLine)
	})
	c.settled()

	// C-38.AC-1: Muster's default, as C-29.AC-1 shows it; a re-render row edits nothing.
	att := c.post(root.ID).attachment(t)
	if fieldTitles(att) != "Severity Route Teams Started" || !slices.Equal(strings.Split(att.Text, "\n"), []string{
		"Container killed for memory", "The container exceeded its limit.",
		"system=kubernetes · team=payments · namespace=checkout · cluster: 2 values", podsLine,
		"[Open in Muster](" + link + ")"}) {
		t.Errorf("the default %v\n%s", mmFields(att), att.Text)
	}
	t.Logf("default mattermost: %v | %q", mmFields(att), att.Text)
	conn, err := pgx.Connect(t.Context(), h.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(t.Context()) }()
	edits := len(c.patches(root.ID))
	if _, err := conn.Exec(t.Context(), `INSERT INTO open_group_updates (org_id, kind, route_id, requested_at)
		SELECT org_id, 'route_message_settings', id, now() FROM routes WHERE public_id = $1`, route); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(t.Context(), `SELECT pg_notify($1, '')`, groups.OpenGroupUpdatesChannel); err != nil {
		t.Fatal(err)
	}
	c.settled()
	if got := len(c.patches(root.ID)); got != edits {
		t.Errorf("a re-render of the default edited the root message %d times", got-edits)
	}

	// C-38.AC-2: the layout edits each Root message once, Quietly.
	posts, notifications, tgEdits := len(c.posts()), len(c.notifications()), len(c.tgPost(n).Edits)
	put(withLayout(messageLayout(`"fields","text","alerts","labels"`, acFields, false, true, 5)))
	acMM := []string{"Severity=warning", "Started=" + att.Fields[3].Value, "Firing / total=2 / 3",
		"cluster=2 values"}
	acText := []string{"Container killed for memory", podsLine, "system=kubernetes · team=payments · namespace=checkout",
		"[Open in Muster](" + link + ")"}
	eventually(t, "the root messages in the layout", func() bool {
		a := c.post(root.ID).attachment(t)
		return slices.Equal(mmFields(a), acMM) && slices.Equal(strings.Split(a.Text, "\n"), acText)
	})
	c.settled()
	if p := c.patches(root.ID); len(p) != edits+1 || strings.Contains(p[len(p)-1], "@") {
		t.Errorf("%d edits of the root message, the last %s", len(p)-edits, p[len(p)-1])
	}
	tg := c.tgPost(n)
	tgLines := strings.Split(tgLatest(tg), "\n")
	if len(tg.Edits) != tgEdits+1 || len(tgLines) != 9 || !slices.Equal(tgLines[1:5], []string{"Severity: warning",
		"Started: " + att.Fields[3].Value, "Firing / total: 2 / 3", "cluster: 2 values"}) ||
		tgLines[5] != "Container killed for memory" || !strings.HasPrefix(tgLines[6], "pod: ") ||
		tgLines[7] != "system=kubernetes · team=payments · namespace=checkout" {
		t.Errorf("telegram, %d edits\n%s", len(tg.Edits)-tgEdits, tgLatest(tg))
	}
	fields, ids := c.slFields(n, "KubernetesContainerOOMKilled")
	if !slices.Equal(fields, []string{"*Severity*\nwarning", "*Started*\n" + att.Fields[3].Value,
		"*Firing / total*\n2 / 3", "*cluster*\n2 values"}) || !slices.Equal(ids[:5], []string{"muster_heading",
		"muster_fields", "muster_body", "muster_alerts", "muster_labels"}) {
		t.Errorf("slack fields %q, blocks %v", fields, ids)
	}
	if len(c.posts()) != posts || len(c.notifications()) != notifications {
		t.Errorf("the layout posted %d and notified %d", len(c.posts())-posts, len(c.notifications())-notifications)
	}
	t.Logf("C-38.AC-2 mattermost: %v | %q", mmFields(c.post(root.ID).attachment(t)), c.post(root.ID).attachment(t).Text)
	t.Logf("C-38.AC-2 telegram: %q", tgLatest(tg))
	t.Logf("C-38.AC-2 slack: %q %v", fields, ids)

	// C-38.AC-3: the Fields block below the Text block keeps the attachment's fields; everything hidden keeps the frame.
	// Mattermost draws the fields under the text wherever their block stands (F-148), so it gets no edit; Telegram and
	// Slack, which lay the fields out in their place, get one each.
	edits, slackEdits := len(c.patches(root.ID)), len(c.sl.requests("chat.update"))
	put(withLayout(messageLayout(`"text","fields","alerts","labels"`, acFields, false, true, 5)))
	eventually(t, "the fields moved below the text in telegram", func() bool {
		return strings.Contains(tgLatest(c.tgPost(n)), "\nContainer killed for memory\nSeverity: warning\n")
	})
	c.settled()
	if a := c.post(root.ID).attachment(t); !slices.Equal(mmFields(a), acMM) ||
		!slices.Equal(strings.Split(a.Text, "\n"), acText) || len(c.patches(root.ID)) != edits {
		t.Errorf("the fields below the text, %d edits %v\n%s", len(c.patches(root.ID))-edits, mmFields(a), a.Text)
	}
	if got := len(c.sl.requests("chat.update")) - slackEdits; got != 1 {
		t.Errorf("slack edits for the fields below the text: %d", got)
	}
	if _, ids := c.slFields(n, "KubernetesContainerOOMKilled"); !slices.Equal(ids[:3], []string{"muster_heading",
		"muster_body", "muster_fields"}) {
		t.Errorf("slack blocks with the fields below the text %v", ids)
	}
	put(withLayout(`{"order":["alerts","labels","text","fields"],"fields":[],"show_summary":false,` +
		`"show_description":false,"show_labels":false,"show_alerts":false,"alerts_listed":5,"show_links":false}`))
	eventually(t, "every block hidden", func() bool {
		a := c.post(root.ID).attachment(t)
		return len(a.Fields) == 0 && a.Text == "[Open in Muster]("+link+")"
	})
	if a := c.post(root.ID).attachment(t); a.Title != fmt.Sprintf("#%d KubernetesContainerOOMKilled — Firing", n) ||
		len(actionNames(a)) == 0 {
		t.Errorf("every block hidden: %q %v", a.Title, actionNames(a))
	}
	eventually(t, "every block hidden in telegram", func() bool {
		return tgLatest(c.tgPost(n)) == fmt.Sprintf(`<b><a href="%s">#%d KubernetesContainerOOMKilled</a></b> — `+
			`🔴 Firing`+"\n"+`<a href="%s">Open in Muster</a>`, link, n, link)
	})
	t.Logf("C-38.AC-3 hidden: mattermost %q, telegram %q", c.post(root.ID).attachment(t).Text, tgLatest(c.tgPost(n)))

	// C-38.AC-6: the template's body at the place of the first of the text, the key labels and the Alert list.
	put(func(r map[string]any) {
		withLayout(messageLayout(`"labels","fields","text","alerts"`, `{"field":"started"},{"field":"severity"}`,
			true, true, 5))(r)
		r["policy"].(map[string]any)["templates"] = map[string]any{"root_message": "Custom body for {{ .AlertGroup.Title }}"}
	})
	eventually(t, "the template's body", func() bool {
		a := c.post(root.ID).attachment(t)
		return strings.HasPrefix(a.Text, "Custom body for KubernetesContainerOOMKilled\n") &&
			fieldTitles(a) == "Started Severity"
	})
	eventually(t, "the template's body first in telegram", func() bool {
		lines := strings.Split(tgLatest(c.tgPost(n)), "\n")
		return len(lines) > 3 && lines[1] == "Custom body for KubernetesContainerOOMKilled" &&
			strings.HasPrefix(lines[2], "Started: ") && lines[3] == "Severity: warning"
	})
	t.Logf("C-38.AC-6 telegram: %q", tgLatest(c.tgPost(n)))

	// C-38.AC-11: three values and "…and 9 more" for twelve Alerts, in every messenger.
	put(func(r map[string]any) {
		withLayout(messageLayout(`"fields","text","labels","alerts"`, acFields, true, true, 3))(r)
		r["policy"].(map[string]any)["templates"] = map[string]any{"root_message": nil}
	})
	var nodes []map[string]string
	for i := 1; i <= 12; i++ {
		nodes = append(nodes, infra(map[string]string{"namespace": "kube-system", "node": fmt.Sprintf("node-%02d", i)}))
	}
	twelve := c.number(c.fire("c2", "NodeDiskPressure", nil, nodes...))
	three := "node: node-01, node-02, node-03 …and 9 more"
	if text := c.root(twelve).attachment(t).Text; !strings.Contains(text, "\n"+three+"\n") {
		t.Errorf("mattermost twelve alerts\n%s", text)
	}
	if text := c.tgText(twelve); !strings.Contains(text, "\n"+three+"\n") {
		t.Errorf("telegram twelve alerts\n%s", text)
	}
	if body := c.sl.root(twelve, "NodeDiskPressure").body(t); !strings.Contains(body, three) {
		t.Errorf("slack twelve alerts\n%s", body)
	}
	c.settled()

	// C-38.AC-5: three saves while the re-render waits leave one pending row and one edit per Root message; a save that
	// alters no Root message edits none.
	twelveRoot := c.root(twelve)
	before := map[string]int{root.ID: len(c.patches(root.ID)), twelveRoot.ID: len(c.patches(twelveRoot.ID))}
	tgBefore := map[int]int{n: len(c.tgPost(n).Edits), twelve: len(c.tgPost(twelve).Edits)}
	tx, err := conn.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM alert_groups WHERE public_id = $1 FOR UPDATE`, g); err != nil {
		t.Fatal(err)
	}
	var holder int64
	if err := tx.QueryRow(t.Context(), `SELECT pg_backend_pid()`).Scan(&holder); err != nil {
		t.Fatal(err)
	}
	final := messageLayout(`"alerts","fields","text","labels"`, acFields, false, true, 3)
	put(withLayout(messageLayout(`"fields","text","alerts","labels"`, acFields, true, false, 3)))
	eventually(t, "the re-render to claim the row and wait for the alert group", func() bool {
		return h.count(t, `SELECT count(*) FROM open_group_updates WHERE leased_by IS NOT NULL`) == 1 &&
			h.count(t, fmt.Sprintf(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
				AND wait_event_type = 'Lock' AND %d = ANY(pg_blocking_pids(pid))`, holder)) > 0
	})
	put(withLayout(messageLayout(`"fields","alerts","text","labels"`, acFields, false, false, 3)))
	put(withLayout(final))
	pending := h.count(t, `SELECT count(*) FROM open_group_updates WHERE kind = 'route_message_settings'
		AND leased_by IS NULL`)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if pending != 1 {
		t.Errorf("three saves left %d pending rows", pending)
	}
	c.settled()
	for id, b := range before {
		if got := len(c.patches(id)); got != b+1 {
			t.Errorf("the root message %s was edited %d times", id, got-b)
		}
	}
	for num, b := range tgBefore {
		if got := len(c.tgPost(num).Edits); got != b+1 {
			t.Errorf("the telegram post of #%d was edited %d times", num, got-b)
		}
	}
	if text := c.post(root.ID).attachment(t).Text; !strings.HasPrefix(text, podsLine+"\nContainer killed for memory\n") {
		t.Errorf("the last layout\n%s", text)
	}
	t.Logf("C-38.AC-5: %d pending row(s) after three saves; mattermost edits %v -> %d, %d", pending, before,
		len(c.patches(root.ID)), len(c.patches(twelveRoot.ID)))
	before = map[string]int{root.ID: len(c.patches(root.ID)), twelveRoot.ID: len(c.patches(twelveRoot.ID))}
	put(withLayout(messageLayout(`"alerts","fields","text","labels"`, acFields, false, true, 4)))
	c.settled()
	if got := len(c.patches(root.ID)); got != before[root.ID] {
		t.Errorf("a save that alters nothing of #%d edited it %d times", n, got-before[root.ID])
	}
	if got := len(c.patches(twelveRoot.ID)); got != before[twelveRoot.ID]+1 || !strings.Contains(
		c.post(twelveRoot.ID).attachment(t).Text, "node: node-01, node-02, node-03, node-04 …and 8 more") {
		t.Errorf("four values: %d edits\n%s", got-before[twelveRoot.ID], c.post(twelveRoot.ID).attachment(t).Text)
	}

	// C-38.FR-1: a Team's Destination renders the Route's layout with its own Mentions and button set.
	connection := c.api.json(http.MethodGet, "/api/v1/destinations/"+dests[0], "", http.StatusOK)["connection_id"].(string)
	teamDest := c.destination("ops-notice", connection, "ch-infra-notice", map[string]string{"new_alert_group": "here"},
		50)
	if a := c.putButtons(teamDest, `{"source":"own","items":[{"button":"acknowledge"}]}`, ""); a.status != http.StatusOK {
		t.Fatalf("the team destination's buttons = %d %s", a.status, a.body)
	}
	c.api.json(http.MethodPost, "/api/v1/teams", fmt.Sprintf(`{"name":"ops","slug":"ops","own_working_hours":false,`+
		`"destination_entries":[{"destination_id":%q,"severity_condition":"any"}]}`, teamDest), http.StatusCreated)
	teamed := c.routeOf("Teamed", "teamed", []string{"alertname"}, dests[:1], "")
	tr := layoutRoute{t: t, h: h, api: c.api, id: teamed, path: "/api/v1/routes/" + teamed}
	c.api.json(http.MethodPut, tr.path, tr.body(func(r map[string]any) {
		r["deliver_to_teams"] = true
		withLayout(messageLayout(`"alerts","fields","text","labels"`, `{"field":"firing_total"},{"field":"teams"}`,
			true, true, 5))(r)
	}), http.StatusOK, "If-Match", "*")
	tg2 := c.fire("c3", "QueueFull", map[string]string{"summary": "The queue is full"},
		map[string]string{"category": "teamed", "team": "ops", "queue": "q1"},
		map[string]string{"category": "teamed", "team": "ops", "queue": "q2"})
	n3 := c.number(tg2)
	inTeam, inRoute := c.rootIn(n3, "ch-infra-notice"), c.rootIn(n3, fakemattermost.ChannelAlerts)
	ta, ra := inTeam.attachment(t), inRoute.attachment(t)
	if !slices.Equal(mmFields(ta), []string{"Firing / total=2 / 2", "Teams=ops"}) ||
		!slices.Equal(mmFields(ra), mmFields(ta)) || !strings.HasPrefix(ta.Text, "@here\nqueue: q1, q2\n") ||
		strings.Contains(ra.Text, "@here") || !slices.Equal(actionNames(ta), []string{"Ack"}) ||
		len(actionNames(ra)) < 3 {
		t.Errorf("team %v %v\n%s\nroute %v %v\n%s", mmFields(ta), actionNames(ta), ta.Text, mmFields(ra),
			actionNames(ra), ra.Text)
	}
	t.Logf("team destination: %v %v %q", mmFields(ta), actionNames(ta), ta.Text)
	c.settled()
	edits = len(c.patches(inTeam.ID))
	c.api.json(http.MethodPut, tr.path, tr.body(withLayout(messageLayout(`"fields","text","labels","alerts"`,
		`{"field":"teams"},{"field":"firing_total"}`, true, true, 5))), http.StatusOK, "If-Match", "*")
	eventually(t, "the team destination's root message in the new layout", func() bool {
		return slices.Equal(mmFields(c.post(inTeam.ID).attachment(t)), []string{"Teams=ops", "Firing / total=2 / 2"})
	})
	c.settled()
	if p := c.patches(inTeam.ID); len(p) != edits+1 || strings.Contains(p[len(p)-1], "@here") ||
		strings.HasPrefix(c.post(inTeam.ID).attachment(t).Text, "@") ||
		!slices.Equal(actionNames(c.post(inTeam.ID).attachment(t)), []string{"Ack"}) {
		t.Errorf("the edit of the team destination: %d, %v", len(p)-edits, p)
	}
}

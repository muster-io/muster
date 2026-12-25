// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
	"github.com/muster-io/muster/internal/messages"
)

// The old Compact field grid has its own exact assertions in TestCompactLayout.
// Fresh groups use the ordered blocks of their selected built-in instead.
func TestCompactLayoutActive(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	caps := fakebridge.DefaultConfig().Capabilities
	caps.StructuredBlocks = new(true)
	c.br.configure(`{"capabilities":` + mustJSON(caps) + "}")
	c.br.checkEverywhere()
	catalogue := readBuiltinProfiles(t, c.api)
	for i, key := range []string{"compact", "detailed"} {
		route := c.routeOf(key, key, []string{"alertname"}, dests, "")
		if key == "detailed" {
			savedProfileRoute(impactRoute(t, h, c.api, route), func(m profileJSON) {
				m["message_profile"] = profileJSON{"profile_id": catalogue[key]["id"]}
			})
		}
		title := "HighLoad" + key
		group := c.fire(key, title, map[string]string{"summary": "LoadWarning"},
			map[string]string{"category": key, "pod": "pod1"}, map[string]string{"category": key, "pod": "pod2"})
		n := c.number(group)
		mm := c.root(n).attachment(t)
		c.settled()
		if count := h.count(t, fmt.Sprintf(`SELECT count(*) FROM deliveries d JOIN alert_groups g ON g.org_id=d.org_id AND g.id=d.alert_group_id
			JOIN alert_group_presentations p ON p.org_id=g.org_id AND p.alert_group_id=g.id WHERE g.public_id='%s'
			AND NOT p.legacy AND p.profile_id='%s' AND d.state='delivered' AND d.desired_payload ? '_profile'`, group, catalogue[key]["id"])); count != 4 {
			t.Fatalf("%s: only %d profile deliveries", key, count)
		}
		if len(mm.Fields) != 0 || !strings.Contains(mm.Title, fmt.Sprintf("#%d %s", n, title)) || !strings.HasSuffix(mm.TitleLink, "/"+group) {
			t.Fatalf("unexpected %s attachment %+v", key, mm)
		}
		br := c.br.all()
		if len(br) != i+1 || br[i].Envelope.Layout == nil || br[i].Envelope.Layout.Blocks == nil {
			t.Fatalf("missing %s Bridge blocks: %+v", key, br)
		}
		for ch, body := range map[string]string{"mattermost": mm.Text, "telegram": c.tgText(n),
			"slack": c.sl.root(n, title).Text, "bridge": br[i].Envelope.Body} {
			for _, value := range []string{"LoadWarning", "Started", "pod1", "pod2"} {
				if !strings.Contains(body, value) {
					t.Errorf("%s %s missing %q: %s", ch, key, value, body)
				}
			}
		}
	}
}

// Exercise the same effective document in publication, draft preview,
// Destination test and subsequent edits, including a per-occurrence opt-in.
func TestActivateMessageProfileDelivery(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	caps := fakebridge.DefaultConfig().Capabilities
	caps.StructuredBlocks = new(true)
	c.br.configure(`{"capabilities":` + mustJSON(caps) + "}")
	c.br.checkEverywhere()
	api := c.api
	if a := putOrganization(api, func(m profileJSON) { m["message_label_exclusions"] = []string{"zone", "tmp_*"} }); a.status != http.StatusOK {
		t.Fatalf("set exclusions: %d %s", a.status, a.body)
	}
	route := c.routeOf("Four channels", "four", []string{"alertname"}, dests, "")
	rt := impactRoute(t, h, api, route)
	block := func(i int, kind string, settings profileJSON) profileJSON {
		return profileJSON{"id": fmt.Sprintf("MB%012d", i), "kind": kind, "settings": settings}
	}
	pair := []string{"cluster", "zone", "tmp_private"}
	blocks := []profileJSON{
		block(1, "heading", profileJSON{}),
		block(2, "custom_text", profileJSON{"text": "baseMarker"}),
		block(3, "labels", profileJSON{"source": "common", "labels": pair, "repeat": true}),
		block(4, "labels", profileJSON{"source": "common", "labels": pair, "allow": []string{"zone"}, "repeat": true}),
		block(5, "custom_text", profileJSON{"text": "baseChannel"}),
		block(6, "alerts", profileJSON{"format": "b", "labels": []string{"pod"}, "show_resolved": true, "resolved_style": "strike"}),
		block(7, "buttons", profileJSON{}),
	}
	doc := profileJSON{"blocks": blocks}
	saved := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Activation", "document": doc}), http.StatusCreated)
	change := func(i int, text string) profileJSON {
		return profileJSON{"changes": []profileJSON{{"id": blocks[i]["id"], "settings": profileJSON{"text": text}}}}
	}
	channels := []string{"mattermost", "telegram", "slack", "bridge"}
	overrides := profileJSON{}
	for _, ch := range channels {
		overrides[ch] = change(4, ch+"Marker")
	}
	common := change(1, "routeMarker")
	savedProfileRoute(rt, func(o profileJSON) {
		o["message_profile"] = profileJSON{"profile_id": saved["id"], "route_override": common, "route_channels": overrides}
	})
	_, tag := rt.read()
	labels := func(pod string) map[string]string {
		return map[string]string{"category": "four", "pod": pod, "cluster": "twinValue", "zone": "singleValue", "tmp_private": "hiddenValue"}
	}
	const title = "QueryHigh"
	id := c.fire("four", title, map[string]string{}, labels("worker"), labels("finished"))
	n := c.number(id)
	mm := c.root(n)
	sl := c.sl.root(n, title)
	c.settled()
	tgPosts := c.tg.messages(faketelegram.ChannelID)
	bridge := c.br.all()
	if len(tgPosts) != 1 || len(bridge) != 1 {
		t.Fatalf("Telegram %d Bridge %d", len(tgPosts), len(bridge))
	}
	tg, br := tgPosts[0], bridge[0]
	eventually(t, "original Telegram discussion", func() bool { return c.tg.threadState(tg.ID) == "attached" })
	copyMsg := c.tg.copyOf(tg.ID)
	if copyMsg == nil {
		t.Fatal("no Telegram discussion copy")
	}
	keys := func() string {
		return h.text(t, `SELECT jsonb_agg(jsonb_build_array(id,destination_id,message_id,publications)
			ORDER BY id)::text FROM deliveries`)
	}
	initial, pin := keys(), pinnedPresentation(t, h, id)
	bridgeID := c.br.deliveryID(id, dests[3])
	anchor := func() string {
		return h.text(t, fmt.Sprintf("SELECT coalesce(thread_anchor_id,'') FROM deliveries WHERE id=%d", bridgeID))
	}
	if anchor() != "" {
		t.Fatal("a Bridge Publication cannot supply the first Thread reference")
	}
	var observed string
	defer func() {
		if t.Failed() {
			t.Logf("expected Mattermost %s, Telegram %d/copy %d, Slack %s, Bridge %s; observed %s; queue %s",
				mm.ID, tg.ID, copyMsg.ID, sl.TS, br.ID, observed, h.text(t, `SELECT jsonb_agg(jsonb_build_object(
					'channel',s.type,'root',d.message_id,'state',d.state,'thread',d.thread_state,'anchor',d.thread_anchor_id,
					'event',r.event,'reply',r.message_id,'result',r.state,'due',r.next_attempt_at,'error',r.last_error_class)
					ORDER BY d.id,r.id)::text FROM deliveries d JOIN destinations s ON s.org_id=d.org_id AND s.id=d.destination_id
					LEFT JOIN thread_replies r ON r.org_id=d.org_id AND r.delivery_id=d.id`))
		}
	}()
	verify := func(ch, text string) {
		t.Helper()
		for _, other := range channels {
			if strings.Contains(text, other+"Marker") != (other == ch) {
				t.Fatalf("wrong channel %s: %s", ch, text)
			}
		}
		if strings.Count(text, "twinValue") != 2 || strings.Count(text, "singleValue") != 1 ||
			strings.Contains(text, "hiddenValue") || strings.Contains(text, "baseMarker") ||
			!strings.Contains(text, "worker") || !strings.Contains(text, "finished") ||
			!strings.Contains(text, "routeMarker") || strings.Index(text, "routeMarker") > strings.Index(text, "twinValue") ||
			strings.LastIndex(text, "twinValue") > strings.Index(text, ch+"Marker") {
			t.Fatalf("%s wrong overrides or exclusions: %s", ch, text)
		}
	}
	l := &layoutTest{compact: c, h: h}
	publications := []string{mm.attachment(t).Text, tg.Text, sl.Text, br.Envelope.Body}
	before := legacyEffects(t, h)
	for i, ch := range channels {
		verify(ch, publications[i])
		draft := profileJSON{"channel": ch, "language": "en", "route_id": route, "route_etag": tag, "alert_group_id": id,
			"document": doc, "destination_id": dests[i], "route_override": common, "route_channels": overrides}
		out := api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
		verify(ch, out["output"].(string))
		if budget := out["budget"].(profileJSON); budget["fits"] != true || budget["basis"] != "payload" {
			t.Fatalf("%s budget %v", ch, budget)
		}
		api.json(http.MethodPost, "/api/v1/destinations/"+dests[i]+"/tests", draftJSON(t, profileJSON{"profile_draft": draft}), http.StatusOK)
		var body string
		var count int
		switch ch {
		case "mattermost":
			test, total := l.mmTest()
			body, count = test.attachment(t).Text, total
		case "telegram":
			test, total := l.tgTest()
			if !test.DisableNotification || test.ReplyParameters != nil {
				t.Fatal("Telegram test was not a Quiet Root")
			}
			body, count = strings.TrimPrefix(test.Text, messages.TestMark("en")+"\n"), total
		case "slack":
			test, _, total := l.slTest()
			body, count = strings.TrimPrefix(test.Text, messages.TestMark("en")+"\n"), total
		case "bridge":
			tests := c.br.testMessages()
			if len(tests) != 1 || tests[0].Envelope.Notify || len(tests[0].Replies) != 0 {
				t.Fatal("missing Quiet Bridge test")
			}
			body, count = strings.TrimPrefix(tests[0].Envelope.Body, messages.TestMark("en")+"\n\n"), len(tests)
		}
		if count != 1 || body != publications[i] {
			t.Fatalf("%s tests %d: %q vs post %q", ch, count, body, publications[i])
		}
	}
	if legacyEffects(t, h) != before {
		t.Fatal("a draft changed saved state")
	}
	// The first Bridge reply opens the Thread. Its response supplies
	// the opaque address that the next reply must send back.
	for i, name := range []string{"arrival", "later"} {
		c.alert("four", fmt.Sprintf("four-%d", i+2), draftJSON(t, labels(name)), "")
		c.notify("four", "new alerts added")
		advance(t, h.Replicas[0], 61)
		eventually(t, "four replies for "+name+" under the original Roots", func() bool {
			mmReplies, replies := c.replies(mm.ID), c.tg.botReplies()
			s := c.sl.message(sl.TS)
			_, b := c.br.lastContent(br.ID)
			observed = fmt.Sprintf("counts MM=%d TG=%d Slack=%d Bridge=%d", len(mmReplies), len(replies), len(s.Replies), len(b))
			if len(mmReplies) != i+1 || len(replies) != i+1 || len(s.Replies) != i+1 || len(b) != i+1 {
				return false
			}
			ref := "<absent>"
			if b[i].SentThreadRef != nil {
				ref = *b[i].SentThreadRef
			}
			observed += fmt.Sprintf(", MM=%s TG=%d/%d Slack=%s Bridge sent=%s returned=%s", mmReplies[i].RootID,
				replyTo(replies[i]), replies[i].MessageThreadID, s.Replies[i].ThreadTS, ref, b[i].ThreadRef)
			return mmReplies[i].RootID == mm.ID && replyTo(replies[i]) == copyMsg.ID && replies[i].MessageThreadID == copyMsg.ID &&
				s.Replies[i].ThreadTS == sl.TS && b[i].ThreadRef == "t-"+br.ID && anchor() == b[i].ThreadRef &&
				(i == 0 && b[i].SentThreadRef == nil || i == 1 && ref == b[0].ThreadRef)
		})
	}
	c.alert("four", "four-1", draftJSON(t, labels("finished")), `,"status":"resolved"`)
	c.notify("four", "partial resolution")
	var edited []string
	eventually(t, "edit the four original Roots", func() bool {
		b, _ := c.br.lastContent(br.ID)
		edited = []string{c.post(mm.ID).attachment(t).Text, c.tg.messages(faketelegram.ChannelID)[0].Text, c.sl.message(sl.TS).Text, b.Body}
		for i, mark := range []string{"~~", "<s>", "~", "~~"} {
			if !strings.Contains(edited[i], "arrival") || !strings.Contains(edited[i], mark) {
				return false
			}
		}
		return true
	})
	c.settled()
	for i, ch := range channels {
		verify(ch, edited[i])
	}
	if keys() != initial || pinnedPresentation(t, h, id) != pin || anchor() != "t-"+br.ID ||
		c.tg.threadState(tg.ID) != "attached" {
		t.Fatal("Root address, publication or pin changed")
	}
}

// A successful Route template still gets the profile heading selected
// in preview. A failure changes the body alone. Recover on the same IDs.
func TestProfileRootTemplateHeading(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	const emoji, color, title = "🔥", "#AbCdEf", "VisibleTitle"
	if a := putOrganization(c.api, func(m profileJSON) {
		m["message_status_styles"].(profileJSON)["firing"] = profileJSON{"emoji": emoji, "color": color}
	}); a.status != http.StatusOK {
		t.Fatalf("styles %d %s", a.status, a.body)
	}
	doc := profileJSON{"blocks": []profileJSON{
		{"id": "MB000000000001", "kind": "heading", "settings": profileJSON{"show_number": false, "template": title}},
		{"id": "MB000000000002", "kind": "custom_text", "settings": profileJSON{"text": "SafeSubstitute"}},
		{"id": "MB000000000003", "kind": "alerts", "settings": profileJSON{"format": "b", "labels": []string{"pod"}}},
	}}
	p := c.api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Template frame", "document": doc}), http.StatusCreated)
	const body = `{{ if and (eq .AlertGroup.Title "TemplateFrame") (eq (len .Alerts) 2) }}{{ (index .Alerts 99).Labels.pod }}{{ else }}OriginalBody{{ end }}`
	route := c.routeOf("Template frame", "frame", []string{"alertname"}, dests, body)
	rt := impactRoute(t, h, c.api, route)
	savedProfileRoute(rt, func(m profileJSON) { m["message_profile"] = profileJSON{"profile_id": p["id"]} })
	group := c.fire("frame", "TemplateFrame", nil, map[string]string{"category": "frame", "pod": "one"})
	number := fmt.Sprintf("#%d", c.number(group))
	var roots string
	for i, pod := range []string{"one", "two", "three"} {
		if i > 0 {
			c.alert("frame", pod, draftJSON(t, profileJSON{"category": "frame", "pod": pod}), "")
			c.notify("frame", "new alerts added")
		}
		// Another Snapshot can satisfy notify before this Alert joins. Read
		// the IDs in the same snapshot as the expected Alert and its edits.
		want := []string{"OriginalBody", "SafeSubstitute", "OriginalBody"}[i]
		query := fmt.Sprintf(`SELECT CASE WHEN count(*)=4 THEN jsonb_agg(
			jsonb_build_array(d.destination_id,d.message_id,d.publications) ORDER BY d.destination_id)::text ELSE '' END
			FROM deliveries d JOIN alert_groups g ON g.org_id=d.org_id AND g.id=d.alert_group_id
			WHERE g.public_id='%s' AND g.firing_alert_count=%d AND EXISTS (
				SELECT FROM alert_group_alerts m JOIN alerts a ON a.org_id=m.org_id AND a.id=m.alert_id
				WHERE m.org_id=g.org_id AND m.alert_group_id=g.id AND m.state='firing' AND a.labels->>'pod'='%s')
			AND d.state='delivered' AND d.actual_version=d.desired_version AND strpos(d.desired_payload#>>'{body,text}','%s')>0
			AND NOT EXISTS (SELECT FROM open_group_updates) AND NOT EXISTS (SELECT FROM deliveries WHERE state='pending')`,
			group, i+1, pod, want)
		var ids string
		eventually(t, "four delivered Roots with "+want+" after pod "+pod, func() bool {
			ids = h.text(t, query)
			return ids != ""
		})
		if i == 0 {
			roots = ids
		}
		if ids != roots || h.count(t, "SELECT count(*) FROM deliveries WHERE state='delivered' AND desired_version=actual_version") != 4 {
			t.Fatalf("%d: changed Root IDs: %s, initial %s", i, ids, roots)
		}
		_, tag := rt.read()
		for j, ch := range []string{"mattermost", "telegram", "slack", "bridge"} {
			draft := profileJSON{"channel": ch, "language": "en", "route_id": route, "route_etag": tag, "alert_group_id": group,
				"document": doc, "destination_id": dests[j]}
			preview := c.api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
			header := preview["sections"].([]any)[0].(profileJSON)["heading"].(profileJSON)
			if header["text"] != title || header["show_number"] != false || header["emoji"] != emoji || header["color"] != color {
				t.Fatalf("%s preview heading %+v", ch, header)
			}
		}
		mm := c.posts()[0].attachment(t)
		tg := c.tg.messages(faketelegram.ChannelID)[0]
		sl := c.sl.messages()[0]
		br := c.br.all()[0]
		brTitle, glyph, bar, brBody := br.Envelope.Title, br.Envelope.Emoji, br.Envelope.Color, br.Envelope.Body
		if len(br.Edits) > 0 {
			edit := br.Edits[len(br.Edits)-1]
			brTitle, glyph, bar, brBody = edit.Title, edit.Emoji, edit.Color, edit.Body
		}
		if mm.Title != emoji+" "+title || mm.Color != color || len(sl.Attachments) != 1 || sl.Attachments[0].Color != color ||
			brTitle != title || glyph != emoji || bar != "#abcdef" {
			t.Fatalf("%d: wrong frame: Mattermost %s %s Slack %+v Bridge %s %s %s", i, mm.Title, mm.Color, sl.Attachments, brTitle, glyph, bar)
		}
		for ch, raw := range map[string]string{
			"mattermost": mm.Title + " " + mm.Fallback + " " + mm.Text, "telegram": tg.Text,
			"slack": sl.Text + " " + string(sl.Message.Attachments), "bridge": glyph + " " + brTitle + " " + brBody,
		} {
			if !strings.Contains(raw, title) || !strings.Contains(raw, emoji) || strings.Contains(raw, number) ||
				strings.Contains(raw, "OriginalBody") != (i != 1) || strings.Contains(raw, "SafeSubstitute") != (i == 1) {
				t.Fatalf("%s at %d: %s", ch, i, raw)
			}
		}
	}
	org := c.api.json(http.MethodGet, "/api/v1/organization", "", http.StatusOK)
	if got := org["message_status_styles"].(profileJSON)["firing"].(profileJSON)["color"]; got != color {
		t.Fatalf("stored firing color %v", got)
	}
}

func TestBridgeStormProfileColor(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	e := newBRD(t, h, r)
	caps := fakebridge.DefaultConfig().Capabilities
	caps.StructuredBlocks = new(true)
	e.configure(`{"capabilities":` + mustJSON(caps) + "}")
	e.checkEverywhere()
	if a := putOrganization(e.api, func(m profileJSON) {
		m["message_status_styles"].(profileJSON)["storm"].(profileJSON)["color"] = "#AbCdEf"
	}); a.status != http.StatusOK {
		t.Fatalf("Storm style %d %s", a.status, a.body)
	}
	dest := e.destination("storm", fakebridge.ChannelAlerts)
	e.route("storm", "storm", []string{dest}, func(p profileJSON) { p["storm_threshold"] = 3 })
	e.group("storm", "Surge")
	for i := range 6 {
		e.alert("storm", fmt.Sprint("s", i), fmt.Sprintf(`{"team":"storm","cluster":"s%d"}`, i), "")
	}
	e.notify("storm", "first notification")
	var root string
	eventually(t, "Bridge Storm summary", func() bool {
		for _, m := range e.all() {
			if m.Envelope.Kind == "storm_summary" {
				if m.Envelope.Color != "#abcdef" || m.Envelope.Status != "storm" || !strings.Contains(m.Envelope.Title, "Storm on storm") {
					t.Fatalf("Storm summary %+v", m.Envelope)
				}
				root = m.ID
				return true
			}
		}
		return false
	})
	advance(t, r, 61)
	advance(t, r, 301)
	eventually(t, "final edit on the same Bridge Storm summary", func() bool {
		for _, m := range e.all() {
			if m.ID == root && len(m.Edits) > 0 {
				edit := m.Edits[len(m.Edits)-1]
				return edit.Status == "storm" && edit.Color == "#abcdef" && strings.Contains(edit.Title, "Storm over:")
			}
		}
		return false
	})
	org := e.api.json(http.MethodGet, "/api/v1/organization", "", http.StatusOK)
	if color := org["message_status_styles"].(profileJSON)["storm"].(profileJSON)["color"]; color != "#AbCdEf" {
		t.Fatalf("stored Storm color %v", color)
	}
}

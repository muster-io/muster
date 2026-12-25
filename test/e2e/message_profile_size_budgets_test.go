// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/messages"
)

// Preview on the running server, then break just this test group's pin.
// A real acknowledgement must still edit the same publication safely.
func TestMessageProfileSizeBudgets(t *testing.T) {
	h := Start(t, DevProcess)
	c := &compact{mm: newMM(t, h, h.Replicas[0])}
	api := c.api
	if a := putOrganization(api, func(o profileJSON) { o["message_label_exclusions"] = []string{"secret"} }); a.status != http.StatusOK {
		t.Fatalf("set exclusions: %d %s", a.status, a.body)
	}
	dest := c.destination("budget", c.connection(50), fakemattermost.ChannelAlerts, nil, 50)
	c.routeOf("Budgets", "budget", []string{"alertname"}, []string{dest}, "")
	c.group("budget", "BudgetAlert")
	c.alert("budget", "alert", `{"category":"budget","cluster":"budget","secret":"hidden-value","pod":"east"}`, `,"annotations":{"summary":"visible before failure"}`)
	c.notify("budget", "first notification")
	group := c.groupOf("budget")
	n := c.number(group)
	first := c.root(n)
	c.settled()
	traffic := &layoutPreview{compact: c, h: h}
	const changes = `SELECT (SELECT count(*) FROM profile_template_results) + (SELECT count(*) FROM profile_template_failures) + (SELECT count(*) FROM deliveries)`
	before, sends := h.count(t, changes), traffic.sends()
	block := func(i int, kind string, settings profileJSON) profileJSON {
		return profileJSON{"id": fmt.Sprintf("MB%012d", i+1), "kind": kind, "settings": settings}
	}
	header := block(0, "heading", profileJSON{})
	preview := func(ch string, blocks []profileJSON) profileJSON {
		t.Helper()
		req := profileJSON{"channel": ch, "language": "en", "document": profileJSON{"blocks": blocks}, "alert_group_id": group}
		return api.json(http.MethodPost, profilePreviews, draftJSON(t, req), http.StatusOK)
	}
	for _, tc := range []struct {
		channel string
		limit   int
	}{{"mattermost", 16383}, {"telegram", 4096}, {"slack", 3000}, {"bridge", 500}} {
		// Measure the real heading with its dynamic URL and separator.
		start := preview(tc.channel, []profileJSON{header, block(1, "custom_text", profileJSON{"text": "x"})})
		base := int(start["budget"].(profileJSON)["used"].(float64)) - 1
		if tc.channel == "slack" {
			base = 0
		}
		for _, delta := range []int{-1, 0, 1} {
			blocks := []profileJSON{header}
			for left := tc.limit + delta - base; left > 0; {
				width := min(left, 3500)
				text := strings.Repeat("x", width)
				if len(blocks) == 1 {
					units := 3
					if tc.channel == "telegram" {
						units = 5
					}
					text = "👩‍💻" + strings.Repeat("x", width-units)
				}
				blocks = append(blocks, block(len(blocks), "custom_text", profileJSON{"priority": "low", "text": text}))
				left -= width + 1
			}
			out := preview(tc.channel, blocks)
			b := out["budget"].(profileJSON)
			d := out["diagnostics"].([]any)
			if b["fits"] != true || b["limit"] != float64(tc.limit) || tc.channel == "bridge" && b["basis"] != "bridge_floor" ||
				delta <= 0 && (len(d) != 0 || b["used"] != float64(tc.limit+delta) || !strings.Contains(out["output"].(string), "👩‍💻")) ||
				delta > 0 && (len(d) != 1 || d[0].(profileJSON)["block_id"] != blocks[1]["id"] || out["sections"].([]any)[1].(profileJSON)["output"] != "") {
				t.Fatalf("%s %+d: %v %v", tc.channel, delta, b, d)
			}
		}
	}
	bad := func(i int) profileJSON {
		return block(i, "custom_text", profileJSON{"template": fmt.Sprintf("part %d {{ index .Alerts %d }}", i, i+1)})
	}
	draft := []profileJSON{header, bad(1), bad(2), block(3, "custom_text", profileJSON{"priority": "low", "text": strings.Repeat("x", 4096)}),
		block(4, "labels", profileJSON{"labels": []string{"secret", "pod"}}), block(5, "buttons", profileJSON{"enabled": false})}
	out := preview("telegram", draft)
	ds := out["diagnostics"].([]any)
	if len(ds) != 3 || strings.Contains(out["output"].(string), "hidden-value") || !strings.Contains(out["output"].(string), "east") {
		t.Fatalf("degradation: %v %v", out["budget"], ds)
	}
	for i, reason := range []string{"template_execution_failed", "template_execution_failed", "block_removed"} {
		d := ds[i].(profileJSON)
		if d["reason"] != reason || d["block_id"] != draft[i+1]["id"] {
			t.Fatalf("order: %v", ds)
		}
	}
	draft[3]["settings"].(profileJSON)["priority"] = "urgent"
	profileFieldError(t, api.do(http.MethodPost, profilePreviews, draftJSON(t, profileJSON{"channel": "telegram", "document": profileJSON{"blocks": draft}})), "/document/blocks/3/settings/priority")
	if h.count(t, changes) != before || traffic.sends() != sends {
		t.Fatal("preview wrote a failure or delivery, sent a message or edited a post")
	}

	// The stored JSON is still a valid object with all four channels.
	// The effective reader must reject the missing content independently.
	for _, table := range []string{"alert_group_presentations", "alert_group_presentation_changes"} {
		h.fixtureWrite(t, `UPDATE `+table+` p SET document=jsonb_set(p.document,'{channels,mattermost,blocks}','[]'::jsonb)
		  FROM alert_groups g WHERE p.org_id=g.org_id AND p.alert_group_id=g.id AND g.public_id='`+group+`'`)
	}
	c.command(group, "acknowledge")
	eventually(t, "protected minimum on the original publication", func() bool {
		p := c.post(first.ID)
		a := p.attachment(t)
		return strings.Contains(a.Text, messages.T("en", "profile.fallback", nil)) && strings.Contains(a.TitleLink, group) &&
			len(a.Actions) == 0 && !strings.Contains(a.Title, "BudgetAlert") && !strings.Contains(a.Text, "visible before failure") &&
			!strings.Contains(a.Text, "hidden-value")
	})
	eventually(t, "one cause for unreadable presentation", func() bool {
		return h.count(t, `SELECT count(*) FROM profile_template_failures f JOIN alert_groups g ON f.org_id=g.org_id AND f.alert_group_id=g.id
			WHERE g.public_id='`+group+`' AND f.slot='profile' AND f.since IS NOT NULL`) == 1
	})
	c.settled()
	if len(c.roots(n)) != 1 {
		t.Fatal("split Root message")
	}
}

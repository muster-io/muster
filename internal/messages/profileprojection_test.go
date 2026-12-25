// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/templates"
)

func restoreProfile(t *testing.T, m Message) Message {
	t.Helper()
	data := m.StoredMessage()
	got, err := ReadStoredMessage(data)
	if err != nil || !got.HasProfile() {
		t.Fatalf("restore: %v %.500s", err, data)
	}
	wire, _ := json.Marshal(got)
	if bytes.Contains(wire, []byte("_profile")) {
		t.Fatal("private state on wire")
	}
	if !bytes.Equal(data, got.StoredMessage()) {
		t.Fatal("unstable stored input")
	}
	return got
}

func TestProfileProjectionAfterRestart(t *testing.T) {
	g := source(ColourFiring, 2)
	g.Alerts[0].Labels["secret"] = "private-credential"
	g.Alerts[0].Labels["pod"] = "one"
	g.Alerts[1].Labels["pod"] = "two"
	r := withFake(t, &fakeQueries{group: g})
	blocks := []messageprofiles.Block{
		{ID: "h", Kind: "heading"},
		optionalText("least", "low", strings.Repeat("水", 510)),
		{ID: "row", Kind: "alerts", Settings: map[string]any{"priority": "high", "format": "d", "template": "row {{ .Labels.pod }}"}},
		{ID: "actions", Kind: "buttons"},
	}
	g.usePresentation(&Presentation{Language: "en", Exclusions: []string{"secret"}, Channels: map[string]messageprofiles.Channel{"bridge": {Blocks: blocks}}})
	attempt := &ProfileAttempt{src: g, results: map[templatePart]templateResult{}}
	rd, err := r.ProfileRoot(t.Context(), nil, attempt, MarkupCommonMark)
	if err != nil || !rd.Message.HasProfile() || len(rd.Message.Buttons) == 0 {
		t.Fatalf("root %v %+v", err, rd)
	}
	in := ProfileRequest{BridgeLimit: 500, NativePayload: func(p ProfilePreview) ProfilePayload {
		return ProfilePayload{Body: p.Message.ProfileBody(MarkupCommonMark), Title: p.Message.Blocks[0].Header.Text}
	}}
	m, b, err := rd.Message.ProjectProfile(in)
	if err != nil || !b.Fits || strings.Contains(m.Body.Text, "水") || !strings.Contains(m.Body.Text, "row one") || !strings.Contains(m.Body.Text, "row two") {
		t.Fatalf("smaller target %v %+v %+v", err, b, m.Body)
	}
	data := string(m.StoredMessage())
	if _, err := ReadStoredMessage([]byte(strings.Replace(data, "水", "山", 1))); err == nil {
		t.Fatal("accepted damaged private value")
	}
	if strings.Contains(data, ".Labels") || strings.Contains(data, "private-credential") || strings.Contains(data, "priority") {
		t.Fatalf("unexpected private input %.500s", data)
	}
	// Both templates and the sample are gone. A different limit still
	// restores the first occurrence, without restoring removed buttons.
	g.Alerts = nil
	m = restoreProfile(t, m)
	in.BridgeLimit = 1000
	large, b, err := ShownButtons(m, &buttons.Set{}, nil).ProjectProfile(in)
	if err != nil || !b.Fits || !strings.Contains(large.Body.Text, "水") || len(large.Buttons) > 0 {
		t.Fatalf("larger target %v %+v %+v", err, b, large)
	}
	later := FinalEdit(ReleasedNote(LateNote(restoreProfile(t, large), t0, t0), nil), "https://muster.test/alerts")
	final, b, err := later.ProjectProfile(in)
	if err != nil || !b.Fits || len(final.Buttons) != 0 || len(final.Notices) != 3 {
		t.Fatalf("final %v %+v %+v", err, b, final)
	}
	for _, note := range final.Notices {
		if strings.Count(final.Body.Text, note) != 1 {
			t.Fatalf("note %s in %s", note, final.Body.Text)
		}
	}
	if _, _, err := final.ProjectProfile(ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupHTML}}); err == nil {
		t.Fatal("changed channel")
	}
	in.NativePayload = func(ProfilePreview) ProfilePayload {
		return ProfilePayload{Request: make([]byte, BridgeRequestBytes+1)}
	}
	if _, b, err := m.ProjectProfile(in); err == nil || !b.Minimum || b.Fits {
		t.Fatalf("oversized request: %+v %v", b, err)
	}
}

func TestProfileProjectionReleasedPairs(t *testing.T) {
	g := source(ColourFiring, 1)
	g.Alerts[0].Annotations["summary"] = "check"
	r := withFake(t, &fakeQueries{group: g})
	in := ProfileRequest{prepare: true, PreviewRequest: PreviewRequest{Format: MarkupHTML, AlertGroupID: g.PublicID}, Blocks: []messageprofiles.Block{
		{ID: "head", Kind: "heading"},
		{ID: "source", Kind: "labels", Settings: map[string]any{"priority": "low", "labels": []string{"cluster"}, "aliases": map[string]any{"cluster": "place"}}},
		{ID: "title", Kind: "summary", Settings: map[string]any{"priority": "low"}},
		{ID: "next", Kind: "labels", Settings: map[string]any{"source": "common", "priority": "high"}},
		{ID: "detail", Kind: "annotations", Settings: map[string]any{"annotations": []string{"summary"}}},
	}}
	initial := mustLinkPreview(t, r, in).Message
	in.NativePayload = func(p ProfilePreview) ProfilePayload {
		if findBlock(p.Message.Blocks, "source") >= 0 || findBlock(p.Message.Blocks, "title") >= 0 {
			return ProfilePayload{Body: strings.Repeat("x", 4097)}
		}
		return ProfilePayload{Body: p.Message.ProfileBody(MarkupHTML)}
	}
	got, b, err := restoreProfile(t, initial).ProjectProfile(in)
	if err != nil || !b.Fits || !strings.Contains(got.Body.Text, "cluster: prod") || !strings.Contains(got.Body.Text, "summary: check") || strings.Contains(got.Body.Text, "place") {
		t.Fatalf("pair ownership: %v %+v %+v", err, b, got.Body)
	}
	restored := restoreProfile(t, got)
	in.NativePayload = func(p ProfilePreview) ProfilePayload { return ProfilePayload{Body: p.Output} }
	original, _, err := restored.ProjectProfile(in)
	if err != nil || !strings.Contains(original.Body.Text, "place") || strings.Count(original.Body.Text, "check") != 1 {
		t.Fatalf("original: %v %+v", err, original.Body)
	}
}

func TestProfileProjectionSixStages(t *testing.T) {
	g := linkSample()
	g.Unclaimed, g.ReopenCount = true, 3
	g.Assignees = []SourceAssignee{{ID: 1, Name: "Ivan", Team: "ops"}, {ID: 2, Name: "Eve", Team: "db"}}
	r, store := linkRenderer(t, &fakeQueries{group: g, maintenanceUntil: t0})
	in := linkRequest(g, "shared")
	in.prepare = true
	in.Blocks = []messageprofiles.Block{in.Blocks[0], optionalText("optional", "normal", "middle"), in.Blocks[2], {ID: "service", Kind: "service"}, {ID: "actions", Kind: "buttons"}}
	base := mustLinkPreview(t, r, in).Message
	reads := store.reads
	in.NativePayload = func(out ProfilePreview) ProfilePayload {
		return ProfilePayload{Body: strings.Repeat("x", 4093) + out.Message.Blocks[0].Header.Text}
	}
	for range 2 {
		m, b, err := restoreProfile(t, base).ProjectProfile(in)
		if err != nil || !b.Fits || !b.Minimum || m.Blocks[0].Header.Text != "#12" || !strings.Contains(m.Body.Text, "Ivan") || strings.Contains(m.Body.Text, "Eve") || strings.Contains(m.Body.Text, "https://logs") || store.reads != reads {
			t.Fatalf("minimum: %v %+v %+v", err, b, m)
		}
		base = m
	}
}

func TestProfileProjectionThread(t *testing.T) {
	g := linkSample()
	in := linkRequest(g, "label")
	r, _ := threadFixture(t, g, messageprofiles.Channel{Blocks: in.Blocks[:2], Thread: map[string]any{"format": "d", "single": "all", "labels": []string{"pod"}}})
	m, err := r.Reply(t.Context(), nil, g.ID, queuedEvents(t, captured(EventAlertsAdded, 8, g.Alerts[0]), captured(EventAlertsAdded, 9, g.Alerts[1])))
	if err != nil {
		t.Fatal(err)
	}
	in.NativePayload = func(p ProfilePreview) ProfilePayload {
		for _, b := range p.Message.Blocks {
			if len(b.Rows) > 1 {
				return ProfilePayload{Body: strings.Repeat("x", 4097)}
			}
		}
		return ProfilePayload{Body: p.Output}
	}
	reduced, b, err := restoreProfile(t, m).ProjectProfile(in)
	if err != nil || !b.Fits || len(reduced.Blocks) != 2 || len(reduced.Blocks[1].Rows) != 1 || !strings.Contains(reduced.Body.Text, "New alerts (2)") {
		t.Fatalf("thread %v %+v %+v", err, b, reduced)
	}
	full, _, err := restoreProfile(t, reduced).ProjectProfile(ProfileRequest{NativePayload: func(p ProfilePreview) ProfilePayload { return ProfilePayload{Body: p.Output} }})
	if err != nil || len(full.Blocks[1].Rows) != 2 {
		t.Fatalf("full %v %+v", err, full)
	}
}

func TestProfileStorageCompatibility(t *testing.T) {
	old := Message{Language: "en", Kind: KindRoot}
	wire, _ := json.Marshal(old)
	m, err := ReadStoredMessage(wire)
	if err != nil || m.HasProfile() || !slices.Equal(wire, m.StoredMessage()) {
		t.Fatalf("legacy: %s %s %v", wire, m.StoredMessage(), err)
	}
	for _, bad := range []string{`{"_profile":null}`, `{"_profile":{}}`, `{"_profile":{"Version":2}}`, `{"_profile":{"Version":1,"Reset":[{"ID":"x","Keep":1}]}}`} {
		if _, err := ReadStoredMessage([]byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func profileMarkdown(t *testing.T, g *Source, blocks []messageprofiles.Block) Message {
	t.Helper()
	r := withFake(t, &fakeQueries{group: g})
	g.usePresentation(&Presentation{Language: "en", Channels: map[string]messageprofiles.Channel{"mattermost": {Blocks: blocks}}})
	a := &ProfileAttempt{src: g, results: map[templatePart]templateResult{}}
	rd, err := r.ProfileRoot(t.Context(), nil, a, MarkupMarkdown)
	if err != nil || !rd.Message.HasProfile() {
		t.Fatalf("render %v %+v", err, rd)
	}
	return rd.Message
}

func TestProfileProjectionNativeTokenSize(t *testing.T) {
	blocks := []messageprofiles.Block{{ID: "h", Kind: "heading"}}
	// Exactly 16,378 code points including separators. The actual Quiet
	// group name needs five more, the internal token would need eleven.
	for i, n := range []int{3300, 3300, 3300, 3300, 3173} {
		blocks = append(blocks, optionalText(string(rune('a'+i)), "low", strings.Repeat("x", n)))
	}
	blocks = append(blocks, messageprofiles.Block{ID: "rows", Kind: "alerts", Settings: map[string]any{"format": "d", "template": `{{ mention "group" "ops" }}`}})
	m := profileMarkdown(t, source(ColourFiring, 1), blocks)
	var body string
	in := ProfileRequest{NativePayload: func(p ProfilePreview) ProfilePayload {
		body = Neutralize(templates.ReplaceTokens(p.Message.ProfileBody(MarkupMarkdown), tokenText))
		return ProfilePayload{Body: body}
	}}
	for range 2 {
		got, b, err := m.ProjectProfile(in)
		if err != nil || !b.Fits || b.Used != 16383 || strings.Count(body, "x") != 16373 || !strings.HasSuffix(body, "@\u200bops") {
			t.Fatalf("Quiet body at the native limit: %v %+v tail %q", err, b, body[max(len(body)-60, 0):])
		}
		m = restoreProfile(t, got)
	}
}

func TestProfileProjectionPeople(t *testing.T) {
	const first, second = "mattermost:1", "mattermost:2"
	links := map[string]mentions.User{first: {Name: "Ada", Username: "account1"}, second: {Name: "Ada", Username: "account2"}}
	for _, status := range []string{ColourAcknowledged, ColourFiring, ColourSnoozed, ColourResolved} {
		g := source(status, 1)
		g.ChainsStopped = status == ColourAcknowledged
		g.Owner, g.SnoozedBy, g.ResolvedBy, g.ResolvedByKind, g.ResolveReasonText = "Ada", "Ada", "Ada", "user", "fixed"
		g.FooterUsers = links
		blocks := []messageprofiles.Block{{ID: "h", Kind: "heading"}, {ID: "service", Kind: "service", Settings: map[string]any{"show_time": false}}}
		if status == ColourFiring {
			g.FooterUsers = nil
			g.Assignees = []SourceAssignee{{Name: "Ada", Team: "Ada", Links: links}, {Name: "Bob", Team: "ops"}}
			// Assignees remain mandatory even without a Service occurrence.
			blocks = blocks[:1]
		}
		m := profileMarkdown(t, g, blocks)
		for _, space := range []string{first, second, "mattermost:3"} {
			var text string
			got, _, err := m.ProjectProfile(ProfileRequest{NativePayload: func(p ProfilePreview) ProfilePayload {
				text = p.Message.WithFooterIn(space, func(u mentions.User) string { return "@" + u.Username }).ProfileBody(MarkupMarkdown)
				return ProfilePayload{Body: text}
			}})
			expected := "Ada"
			if u, ok := links[space]; ok {
				expected = "@" + u.Username
			}
			if err != nil || !strings.Contains(text, expected) || strings.Count(text, "@") != strings.Count(expected, "@") || status == ColourFiring && (!strings.Contains(text, "Bob") || !strings.Contains(text, "Ada")) || status == ColourResolved && !strings.Contains(text, "fixed") {
				t.Fatalf("%s %s: %v %q, want %s", status, space, err, text, expected)
			}
			if strings.Contains(got.Body.Text, "@account") {
				t.Fatal("native handle escaped the adapter")
			}
			m = restoreProfile(t, got)
		}
	}
}

func TestTelegramResolvedNestedLine(t *testing.T) {
	for _, quote := range []bool{false, true} {
		open := `<b><a href="https://example.org/?q=1&amp;b=2">`
		endTags := "</a></b>"
		if quote {
			open, endTags = "<blockquote expandable>"+open, endTags+"</blockquote>"
		}
		text := profileResolved(open+"é &amp; 🧑‍🚒\nsecond"+endTags, "strike", "✅", MarkupHTML)
		expected := "<s>" + open + "é &amp; 🧑‍🚒" + endTags + "</s>\n<s>" + open + "second" + endTags + "</s>"
		if text != expected {
			t.Fatalf("nested resolution got %s, want %s", text, expected)
		}
	}
}

func TestTelegramProfileResolvedRestart(t *testing.T) {
	const open = `<b><a href="https://example.org/?q=1&amp;b=2">`
	const endTags = "</a></b>"
	const cluster = "é🧑‍🚒"
	for _, size := range []int{584, 660} {
		g := source(ColourResolved, 1)
		g.Alerts[0].Firing = false
		r := withFake(t, &fakeQueries{group: g})
		blocks := []messageprofiles.Block{
			{ID: "h", Kind: "heading"},
			{ID: "a", Kind: "alerts", Settings: map[string]any{"format": "d", "show_resolved": true, "template": open + strings.Repeat(cluster, size) + "\nsecond" + endTags}},
		}
		g.usePresentation(&Presentation{Language: "en", Channels: map[string]messageprofiles.Channel{"telegram": {Blocks: blocks}}})
		a := &ProfileAttempt{src: g, results: map[templatePart]templateResult{}}
		rd, err := r.ProfileRoot(t.Context(), nil, a, MarkupHTML)
		if err != nil || !rd.Message.HasProfile() {
			t.Fatalf("prepare %v %+v", err, rd.Failure)
		}
		m := rd.Message
		for j := range 2 {
			if j > 0 {
				m = LateNote(restoreProfile(t, m), t0, t0)
			}
			var budget ProfileRenderBudget
			m, budget, err = m.ProjectProfile(ProfileRequest{NativePayload: func(p ProfilePreview) ProfilePayload {
				return ProfilePayload{Body: p.Message.ProfileText(p.Message.Blocks[0], MarkupHTML) + "\n" + p.Message.ProfileBody(MarkupHTML)}
			}})
			if err != nil || !budget.Fits || budget.Used < 4088 {
				t.Fatalf("%d attempt %d budget %+v err %v body %.240v", size, j, budget, err, m.Body)
			}
			first, rest, ok := strings.Cut(m.Body.Text, "\n")
			cut := strings.TrimSuffix(strings.TrimPrefix(first, "<s>"+open), "…"+endTags+"</s>")
			if !ok || cut == "" || strings.TrimSuffix(cut, "é") != strings.Repeat(cluster, strings.Count(cut, cluster)) || !strings.HasPrefix(rest, "<s>"+open+"second"+endTags+"</s>") {
				t.Fatalf("broken strike, link or grapheme %.200q %.200q", first, rest)
			}
		}
	}
}

func TestTelegramShortenedLabelLink(t *testing.T) {
	g := linkSample()
	g.Alerts[1].Firing = false
	g.Alerts[1].Labels["pod"] = strings.Repeat("x", 4096)
	r, _ := linkRenderer(t, &fakeQueries{group: g})
	in := linkRequest(g, "label")
	in.Blocks[1].Settings["format"] = "b"
	in.Blocks[1].Settings["show_resolved"] = true
	got := mustLinkPreview(t, r, in)
	rows := got.Sections[1].Block.Rows
	if len(rows) != 2 || !got.Budget.Fits || !strings.Contains(got.Sections[1].Output, "<s>") || !strings.Contains(got.Sections[1].Output, "…</a>") {
		t.Fatalf("shortening budget %+v rows %d %.160s", got.Budget, len(rows), got.Sections[1].Output)
	}
	links := got.Sections[2].Links.Items
	if len(links) != 4 {
		t.Fatalf("links %+v", links)
	}
	for _, l := range links {
		if l.RowIndex == nil || l.LabelIndex == nil || l.ValueIndex == nil || *l.RowIndex >= len(rows) {
			t.Fatalf("incomplete target %+v", l)
		}
		row := rows[*l.RowIndex]
		if *l.LabelIndex >= len(row.Labels) || *l.ValueIndex >= len(row.Labels[*l.LabelIndex].Values) {
			t.Fatalf("dangling label link %+v", l)
		}
		value := row.Labels[*l.LabelIndex].Values[*l.ValueIndex]
		if row.Resolved && !strings.HasSuffix(value, "…") || l.Inline && !strings.Contains(got.Output, `<a href="`+l.Href+`">`+value+"</a>") {
			t.Fatalf("mismatched link %+v to %.80q", l, value)
		}
	}
}

// A draft test at the exact HTML limit can require a shorter resolved
// entry on the plain retry. The second fit has no source or templates.
func TestTelegramProfileDraftRetryBudget(t *testing.T) {
	g := source(ColourFiring, 2)
	g.Alerts[0].Labels["pod"] = "worker"
	g.Alerts[1].Labels["pod"] = "finished"
	g.Alerts[1].Firing = false
	r := withFake(t, &fakeQueries{group: g})
	in := ProfileRequest{Test: true, PreviewRequest: PreviewRequest{Format: MarkupHTML, AlertGroupID: g.PublicID},
		Blocks: []messageprofiles.Block{
			{ID: "h", Kind: "heading"},
			optionalText("text", "high", strings.Repeat("y", 2100)),
			{ID: "rows", Kind: "alerts", Settings: map[string]any{"format": "d", "show_resolved": true, "resolved_style": "strike",
				"template": `{{ if eq .Labels.pod "finished" }}` + strings.Repeat("x", 2100) + `{{ else }}worker{{ end }}`}},
		},
	}
	payload := func(p ProfilePreview) ProfilePayload {
		m := p.Message
		return ProfilePayload{Body: TestMark("en") + "\n" + m.ProfileText(m.Blocks[0], MarkupHTML) + "\n" + m.ProfileBody(MarkupHTML)}
	}
	in.NativePayload = payload
	initial, err := r.PreviewProfile(t.Context(), in)
	if err != nil || !initial.Message.HasProfile() || !initial.Budget.Fits || initial.Budget.Used != 4096 || !strings.Contains(payload(initial).Body, "worker\n<s>xxx") {
		t.Fatalf("HTML %v %+v", err, initial.Budget)
	}
	g.Alerts = nil
	var body string
	_, b, err := initial.Message.ProjectProfile(ProfileRequest{Format: MarkupHTML, NativePayload: func(p ProfilePreview) ProfilePayload {
		p.Message.Blocks = slices.Clone(p.Message.Blocks)
		for i := range p.Message.Blocks {
			p.Message.Blocks[i].ResolvedStyle = "emoji"
		}
		plain := payload(p)
		body = plain.Body
		return plain
	}})
	if err != nil || !b.Fits || b.Used != 4096 || !strings.Contains(body, "worker\n"+StatusEmoji(ColourResolved)+" xxx") || !strings.HasSuffix(body, "…") {
		t.Fatalf("plain %v %+v %.150s", err, b, body)
	}
}

func TestSlackProfileTemplateLinks(t *testing.T) {
	const raw = "https://prom.example/graph?owner=@ops&g0.tab=1"
	const link = "<https://prom.example/graph?owner=@ops&amp;g0.tab=1|"
	const sourceLink = link + "Source @\u200bops>"
	const custom = "<{{ (index .Alerts 0).GeneratorURL }}|Details @ops>"
	const details = link + "Details @\u200bops>"
	for _, tc := range []struct {
		name, line, description, want string
	}{
		{"line", "<{{ .GeneratorURL }}|Source @ops>", "", "~" + sourceLink + "~"},
		{"lf", "<{{ .GeneratorURL }}|{{ .Annotations.description }}>", "first\nsecond", "~" + link + "first>~\n~" + link + "second>~"},
		{"crlf", "<{{ .GeneratorURL }}|{{ .Annotations.description }}>", "first\r\nsecond", "~" + link + "first>~\n~" + link + "second>~"},
		{"mention", `{{ mention "group" "ops__prod" }}`, "", "~@\u200bops_\u200b_\u200bprod~"},
		{"mention_caption", `<https://example.org/log|{{ mention "group" "ops" }} db__prod>`, "", "~<https://example.org/log|@\u200bops db__prod>~"},
		{"mention_suffix", `{{ mention "group" "ops" }}_east`, "", "~@\u200bops_east~"},
		{"mention_dot", `{{ mention "group" "ops." }}_east`, "", "~@\u200bops.east~"},
		{"mention_escaped", `{{ mention "group" "ops_" }}_east`, "", "~@\u200bops_\u200b_east~"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := source(ColourResolved, 1)
			g.Alerts[0].Firing = false
			g.Alerts[0].GeneratorURL = raw
			g.Alerts[0].Annotations["description"] = tc.description
			blocks := []messageprofiles.Block{
				{ID: "heading", Kind: "heading"},
				{ID: "rows", Kind: "alerts", Settings: map[string]any{"format": "d", "show_resolved": true, "template": tc.line}},
			}
			if tc.name == "line" {
				blocks = append(blocks, messageprofiles.Block{ID: "info", Kind: "custom_text", Settings: map[string]any{"format": "mrkdwn", "template": custom}})
			}
			g.usePresentation(&Presentation{Language: "en", Channels: map[string]messageprofiles.Channel{"slack": {Blocks: blocks}}})
			r := withFake(t, &fakeQueries{group: g})
			in := ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupMrkdwn, AlertGroupID: g.PublicID}, Blocks: blocks}
			check := func(text string) {
				t.Helper()
				mustKeep(t, text, tc.want)
				if tc.name == "line" {
					mustKeep(t, text, details)
				}
			}
			preview := mustLinkPreview(t, r, in)
			check(preview.Output)
			in.Test, in.DestinationID = true, "DS0000000000T1"
			in.NativePayload = func(p ProfilePreview) ProfilePayload {
				return ProfilePayload{Sections: []string{p.Message.ProfileBody(MarkupMrkdwn)}}
			}
			draft := mustLinkPreview(t, r, in)
			check(draft.Message.ProfileBody(MarkupMrkdwn))
			a := &ProfileAttempt{src: g, results: map[templatePart]templateResult{}}
			root, err := r.ProfileRoot(t.Context(), nil, a, MarkupMrkdwn)
			if err != nil || root.Message.Body == nil {
				t.Fatalf("Root %v %+v", err, root)
			}
			m := restoreProfile(t, root.Message)
			for _, body := range []string{root.Message.Body.Text, m.ProfileBody(MarkupMrkdwn)} {
				if strings.HasPrefix(tc.name, "mention") {
					group := "ops"
					switch tc.name {
					case "mention":
						group = "ops__prod"
					case "mention_dot":
						group = "ops."
					case "mention_escaped":
						group = "ops_"
					}
					if !slices.Equal(templates.Tokens(body), []templates.Token{{Name: templates.MentionGroup, Group: group}}) {
						t.Fatalf("changed group in stored Line %q", body)
					}
				}
				check(profilePreviewTokens(body, MarkupMrkdwn, true))
			}
		})
	}
	t.Run("ack_timeout", func(t *testing.T) {
		g := source(ColourFiring, 1)
		g.Alerts[0].GeneratorURL = raw
		r := withFake(t, &fakeQueries{group: g})
		in := ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupMrkdwn}, AckTimeoutNotice: new(custom)}
		for range 2 {
			s := r.profileNotice(g, in, "thread_event")
			if s.Output != details || s.Block.Text != details {
				t.Fatalf("Ack Timeout %+v", s)
			}
			in.attempt = &ProfileAttempt{src: g, results: map[templatePart]templateResult{}}
		}
	})
}

// The two fields together exceed one section's text limit, yet each field
// and the accessible notification fit. Preserve both across a restart.
func TestSlackProfileFieldProjection(t *testing.T) {
	g := source(ColourFiring, 1)
	g.Teams = []string{strings.Repeat("t", 1580)}
	g.Route.Name = strings.Repeat("r", 1580)
	blocks := []messageprofiles.Block{
		{ID: "h", Kind: "heading"},
		{ID: "fields", Kind: "information", Settings: map[string]any{"fields": []string{"teams", "route"}}},
		{ID: "rows", Kind: "alerts", Settings: map[string]any{"format": "d", "template": "visible {{ .Labels.pod }}"}},
		{ID: "buttons", Kind: "buttons", Settings: map[string]any{"enabled": false}},
	}
	g.usePresentation(&Presentation{Language: "en", Channels: map[string]messageprofiles.Channel{"slack": {Blocks: blocks}}})
	r := withFake(t, &fakeQueries{group: g})
	a := &ProfileAttempt{src: g, results: map[templatePart]templateResult{}}
	rd, err := r.ProfileRoot(t.Context(), nil, a, MarkupMrkdwn)
	if err != nil || !rd.Message.HasProfile() {
		t.Fatalf("render: %v %+v", err, rd)
	}
	in := ProfileRequest{NativePayload: func(p ProfilePreview) ProfilePayload {
		wire := ProfilePayload{StoredTextBytes: len(p.Output)}
		for _, part := range p.Message.Blocks {
			if info := part.Information; info != nil {
				caption, fields := info.Parts(MarkupMrkdwn)
				wire.Sections = append(wire.Sections, caption)
				wire.Fields = append(wire.Fields, fields...)
			} else {
				wire.Sections = append(wire.Sections, p.Message.ProfileText(part, MarkupMrkdwn))
			}
		}
		return wire
	}}
	m := rd.Message
	for range 2 {
		shown, budget, err := m.ProjectProfile(in)
		if err != nil || !budget.Fits || len(shown.Buttons) != 0 || shown.Body == nil ||
			!strings.Contains(shown.Body.Text, g.Route.Name) || !strings.Contains(shown.Body.Text, g.Teams[0]) ||
			!strings.Contains(shown.Body.Text, "visible") {
			t.Fatalf("projection: %v %+v %+v", err, budget, shown.Body)
		}
		m = restoreProfile(t, shown)
	}
}

func TestSlackProfileDraftRetryBudget(t *testing.T) {
	g := source(ColourFiring, 1)
	g.Route.SnoozeDurations = make([]int64, 120)
	visible := &buttons.Set{Items: []buttons.Item{
		{Button: buttons.ItemSnoozePreset, Preset: buttons.PresetTomorrow},
		{Button: buttons.ItemSnoozePreset, Preset: buttons.PresetWeekStart},
	}}
	for i := range g.Route.SnoozeDurations {
		seconds := int64(i+1) * 60
		g.Route.SnoozeDurations[i] = seconds
		if i > 1 {
			visible.Items = append(visible.Items, buttons.Item{Button: buttons.ItemSnooze, SnoozeSeconds: seconds})
		}
	}
	r := withFake(t, &fakeQueries{group: g})
	in := ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupMrkdwn, AlertGroupID: g.PublicID, Buttons: visible},
		DestinationID: "DS0000000000T1", Blocks: []messageprofiles.Block{
			{ID: "h", Kind: "heading"},
			optionalText("pad", "low", strings.Repeat("я", 1500)),
			{ID: "line", Kind: "alerts", Settings: map[string]any{"format": "d", "template": "keep {{ .Labels.pod }}"}},
			{ID: "controls", Kind: "buttons"},
		},
	}
	preview := mustLinkPreview(t, r, in)
	items := preview.Sections[3].Block.Buttons.Items
	if len(items) != 100 || items[0].Argument != 2 || items[97].Argument != 99 ||
		items[98].Argument != buttons.ArgumentTomorrow || items[99].Argument != buttons.ArgumentWeekStart {
		t.Fatalf("visible preview options %+v", items)
	}
	in.Test = true
	in.NativePayload = func(p ProfilePreview) ProfilePayload {
		return ProfilePayload{StoredTextBytes: len(p.Message.ProfileBody(MarkupMrkdwn))}
	}
	test := mustLinkPreview(t, r, in)
	m := test.Message
	if !m.HasProfile() || !test.Budget.Fits || len(m.Buttons) != len(items) || !strings.Contains(m.Body.Text, "яя") {
		t.Fatalf("draft %+v, %d buttons", test.Budget, len(m.Buttons))
	}
	for i, b := range m.Buttons {
		if b.Argument != items[i].Argument || b.ActionID == "" {
			t.Fatalf("draft button %d: %+v", i, b)
		}
	}
	g.Alerts = nil
	in.NativePayload = func(p ProfilePreview) ProfilePayload {
		return ProfilePayload{Slack: &SlackControls{PlainTextBytes: len(p.Message.ProfileBody(MarkupMrkdwn))}}
	}
	retry, budget, err := m.ProjectProfile(in)
	if err != nil || !budget.Fits || strings.Contains(retry.Body.Text, "я") || !strings.Contains(retry.Body.Text, "keep p1") ||
		!slices.Equal(retry.Buttons, m.Buttons) {
		t.Fatalf("retry %v %+v %+v", err, budget, retry.Body)
	}
}

func TestBridgeLegacyRootHeading(t *testing.T) {
	for _, show := range []bool{true, false} {
		src := source("firing", 2)
		src.Alerts[1].Firing = true
		src.usePresentation(&Presentation{Language: "en", Root: "body {{ (index .Alerts 1).Labels.pod }}", Channels: map[string]messageprofiles.Channel{
			"bridge": {Blocks: []messageprofiles.Block{{ID: "h", Kind: "heading", Settings: map[string]any{"show_number": show, "template": "heading {{ (index .Alerts 1).Labels.pod }}"}}, {ID: "a", Kind: "alerts"}}},
		}})
		r := withFake(t, &fakeQueries{group: src})
		attempt := &ProfileAttempt{src: src, results: map[templatePart]templateResult{}}
		got, err := r.ProfileRoot(t.Context(), nil, attempt, MarkupCommonMark)
		if err != nil {
			t.Fatal(err)
		}
		data := got.Message.StoredMessage()
		m, err := ReadStoredMessage(data)
		if err != nil || m.Heading == nil || m.Heading.Number != src.Number || m.Heading.Title != "heading p2" ||
			m.Heading.HideNumber == show || m.Colour != ColourFiring || m.Body == nil || m.Body.Text != "body p2" ||
			bytes.Contains(data, []byte("hide_number")) == show {
			t.Fatalf("show=%t, %s, error %v", show, data, err)
		}
	}
}

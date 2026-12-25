// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"encoding/json"
	"encoding/xml"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/links"
	"github.com/muster-io/muster/internal/messageprofiles"
)

func optionalText(id, priority, text string) messageprofiles.Block {
	return messageprofiles.Block{ID: id, Kind: "custom_text", Settings: map[string]any{"priority": priority, "text": text}}
}

func TestProfileBudgetStableOrder(t *testing.T) {
	r := withFake(t, &fakeQueries{})
	in := ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupCommonMark}, Blocks: []messageprofiles.Block{
		{ID: "header", Kind: "heading"},
		optionalText("high", "high", strings.Repeat("a", 450)),
		optionalText("low1", "low", strings.Repeat("b", 120)),
		optionalText("normal", "normal", strings.Repeat("c", 100)),
		optionalText("low2", "low", strings.Repeat("d", 120)),
	}}
	for i, limit := range []int{796, 795, 673, 551} {
		in.BridgeLimit = limit
		got := mustLinkPreview(t, r, in)
		if !got.Budget.Fits || len(got.Diagnostics) != i || !strings.Contains(got.Output, "aaaa") {
			t.Fatalf("%d: %+v, %+v", limit, got.Budget, got.Diagnostics)
		}
		for j, d := range got.Diagnostics {
			if d.Stage != "optional" || d.BlockID != []string{"low1", "low2", "normal"}[j] {
				t.Fatalf("wrong order at %d: %+v", limit, got.Diagnostics)
			}
		}
		if in.Blocks[2].Settings["enabled"] != nil {
			t.Fatal("draft mutated")
		}
	}
}

func TestProfileBudgetSixStages(t *testing.T) {
	g := linkSample()
	g.Unclaimed, g.ReopenCount = true, 3
	g.Assignees = []SourceAssignee{{ID: 1, Name: "Ivan @all", Team: "ops"}, {ID: 2, Name: "Eve", Team: "db"}}
	r, store := linkRenderer(t, &fakeQueries{group: g, maintenanceUntil: t0})
	for _, lang := range []string{"en", "ru"} {
		in := linkRequest(g, "shared")
		in.Language = lang
		in.Buttons = &buttons.Set{Items: []buttons.Item{{Button: "acknowledge"}}}
		in.Blocks = []messageprofiles.Block{in.Blocks[0], optionalText("a", "normal", "middle"), in.Blocks[2], {ID: "service", Kind: "service"}, {ID: "actions", Kind: "buttons"}}
		// A native envelope with space for the number only. Even the
		// shortest possible title (one ellipsis) needs another unit.
		in.NativePayload = func(out ProfilePreview) ProfilePayload {
			return ProfilePayload{Body: strings.Repeat("x", 4093) + out.Sections[0].Block.Header.Text}
		}
		before := store.reads
		got := mustLinkPreview(t, r, in)
		var stages, ids []string
		for _, d := range got.Diagnostics {
			stages = append(stages, d.Stage)
			ids = append(ids, d.BlockID)
		}
		if !slices.Equal(slices.Compact(stages), []string{"optional", "links", "assignees", "notices", "title", "minimum"}) ||
			!slices.Equal(slices.Compact(ids), []string{"a", "links", "service", "title"}) || !got.Budget.Minimum ||
			!got.Budget.Fits || store.reads-before != 1 || got.Sections[0].Block.Header.Text != "#12" {
			t.Fatalf("%s: %+v, %+v, %d reads", lang, got.Budget, got.Diagnostics, store.reads-before)
		}
		mustKeep(t, got.Output, "🔴", "#12", "Ivan @\u200ball (ops)", T(lang, "alerts.more", Args{"count": "1"}), T(lang, "notice.unclaimed", nil), FullTime(t0, "UTC"))
		if strings.Contains(got.Output, "Eve") || strings.Contains(got.Output, "https://logs") || len(got.Sections[4].Block.Buttons.Items) != 1 ||
			got.Sections[4].Block.Buttons.Items[0].Command != "acknowledge" {
			t.Fatalf("unexpected survivors: %s", got.Output)
		}
	}
}

func TestProfileBudgetReassignsVisiblePairs(t *testing.T) {
	g := source(ColourFiring, 1)
	g.Alerts[0].Annotations["summary"] = "check"
	r := withFake(t, &fakeQueries{group: g})
	in := ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupHTML, AlertGroupID: g.PublicID}, Blocks: []messageprofiles.Block{
		{ID: "head", Kind: "heading"},
		{ID: "source", Kind: "labels", Settings: map[string]any{"priority": "low", "labels": []string{"cluster"}, "aliases": map[string]any{"cluster": "place"}}},
		{ID: "title", Kind: "summary", Settings: map[string]any{"priority": "low"}},
		{ID: "next", Kind: "labels", Settings: map[string]any{"source": "common", "priority": "high"}},
		{ID: "detail", Kind: "annotations", Settings: map[string]any{"annotations": []string{"summary"}}},
	}}
	in.NativePayload = func(out ProfilePreview) ProfilePayload {
		if out.Sections[1].Output != "" || out.Sections[2].Output != "" {
			return ProfilePayload{Body: strings.Repeat("x", 4097)}
		}
		return ProfilePayload{Body: out.Output}
	}
	got := mustLinkPreview(t, r, in)
	if len(got.Diagnostics) != 2 || !strings.Contains(got.Sections[3].Output, "cluster: prod") ||
		got.Sections[4].Output != "summary: check" || strings.Contains(got.Output, "place") || strings.Count(got.Output, "check") != 1 {
		t.Fatalf("pair ownership: %s %+v", got.Output, got.Diagnostics)
	}
}

func TestProfileBudgetSurvivingRowsAndLinks(t *testing.T) {
	g := linkSample()
	g.Alerts[0].Firing = false
	g.Alerts[0].Annotations["note"] = "first\nsecond @channel"
	r, _ := linkRenderer(t, &fakeQueries{group: g})
	for _, lang := range []string{"en", "ru"} {
		for _, show := range []bool{true, false} {
			in := linkRequest(g, "label")
			in.Language = lang
			opts := in.Blocks[1].Settings
			opts["format"], opts["annotations"], opts["show_resolved"] = "d", []string{"note"}, show
			for keep := 1; keep >= 0; keep-- {
				in.NativePayload = func(out ProfilePreview) ProfilePayload {
					if len(out.Sections[1].Alerts.Rows) > keep {
						return ProfilePayload{Body: strings.Repeat("x", 4097)}
					}
					return ProfilePayload{Body: out.Output}
				}
				got := mustLinkPreview(t, r, in)
				list := got.Sections[1].Alerts
				if len(list.Rows) != keep || list.MoreFiring != int64(1-keep) || (list.MoreResolved == 1) != show ||
					len(got.Sections[2].Links.Items) != 2*keep || strings.Count(got.Output, "west") != 2*keep ||
					strings.Contains(got.Output, "east") || strings.Count(got.Output, "</a>") != strings.Count(got.Output, "<a ") ||
					strings.Contains(got.Output, "<s>") || strings.Contains(got.Output, "@channel") {
					t.Fatalf("%s show %v, keep %d: %+v %s", lang, show, keep, list, got.Output)
				}
				if keep == 0 || show {
					mustKeep(t, got.Output, profileRemainder(lang, list.MoreFiring, list.MoreResolved), list.MoreURL)
				}
			}
		}
	}
}

func TestProfileBudgetTitleAndHiddenButtons(t *testing.T) {
	g := source(ColourFiring, 1)
	g.Title = "Ae\u0301👩‍💻" + strings.Repeat("x", 1000)
	r := withFake(t, &fakeQueries{group: g})
	for _, show := range []bool{true, false} {
		in := ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupCommonMark, AlertGroupID: g.PublicID}, Blocks: []messageprofiles.Block{
			{ID: "head", Kind: "heading", Settings: map[string]any{"show_number": show}},
			{ID: "off", Kind: "buttons", Settings: map[string]any{"enabled": false}},
		}}
		in.NativePayload = func(out ProfilePreview) ProfilePayload {
			h := out.Sections[0].Block.Header
			return ProfilePayload{Body: strings.Repeat("x", 495) + strings.TrimPrefix(h.Text, "#12 ")}
		}
		got := mustLinkPreview(t, r, in)
		if !got.Budget.Fits || got.Budget.Minimum || !strings.HasSuffix(got.Sections[0].Block.Header.Text, "Ae\u0301…") ||
			strings.Contains(got.Output, "#12") != show || got.Sections[1].Block.Buttons != nil || got.Diagnostics[0].Stage != "title" {
			t.Fatalf("bad header: %q %+v", got.Output, got.Budget)
		}
	}
}

func TestProfileBudgetTitleLastUnit(t *testing.T) {
	g := source(ColourFiring, 1)
	g.Title = "A😀"
	r := withFake(t, &fakeQueries{group: g})
	in := ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupHTML, AlertGroupID: g.PublicID}, Blocks: []messageprofiles.Block{
		{ID: "title", Kind: "heading", Settings: map[string]any{"show_number": false}},
	}}
	in.NativePayload = func(out ProfilePreview) ProfilePayload {
		return ProfilePayload{Body: strings.Repeat("x", 4094) + out.Sections[0].Block.Header.Text}
	}
	got := mustLinkPreview(t, r, in)
	if !got.Budget.Fits || got.Budget.Used != 4096 || got.Sections[0].Block.Header.Text != "A…" {
		t.Fatalf("unused UTF-16 unit: %+v %s", got.Budget, got.Output)
	}
}

func TestProfileBudgetTwoFailures(t *testing.T) {
	g := source(ColourFiring, 1)
	g.Unclaimed = true
	g.Assignees = []SourceAssignee{{ID: 1, Name: "Ivan", Team: "ops"}, {ID: 2, Name: "Eve", Team: "db"}}
	g.Alerts[0].Labels["secret"] = "private-credential"
	r := withFake(t, &fakeQueries{group: g})
	bad := func(id string) messageprofiles.Block {
		return messageprofiles.Block{ID: id, Kind: "custom_text", Settings: map[string]any{"template": id + " {{ index .Alerts 4 }}"}}
	}
	blocks := []messageprofiles.Block{{ID: "head", Kind: "heading"}, bad("one"), bad("two"),
		optionalText("long", "low", strings.Repeat("a", 4096)),
		{ID: "labels", Kind: "labels", Settings: map[string]any{"labels": []string{"secret"}}},
		{ID: "off", Kind: "buttons", Settings: map[string]any{"enabled": false}}}
	p := &Presentation{Language: "en", Exclusions: []string{"secret"}, Channels: map[string]messageprofiles.Channel{"telegram": {Blocks: blocks}}}
	g.usePresentation(p)
	attempt := &ProfileAttempt{src: g, results: map[templatePart]templateResult{}}
	got, err := r.ProfileRoot(t.Context(), nil, attempt, MarkupHTML)
	if err != nil || len(attempt.results) != 2 || !attempt.results[templatePart{"telegram", "one", "custom_text"}].failed ||
		!attempt.results[templatePart{"telegram", "two", "custom_text"}].failed || got.Message.Body != nil || got.KeyID != "" || len(got.Message.Buttons) != 0 {
		t.Fatalf("fallback: %v %+v %+v", err, attempt.results, got)
	}
	p.Unreadable = true
	minimum, err := r.ProfileRoot(t.Context(), nil, attempt, MarkupHTML)
	wire, _ := json.Marshal(minimum.Message)
	if err != nil || minimum.Message.Heading.Title != "" || minimum.Message.Heading.URL == "" || minimum.KeyID != "" ||
		len(minimum.Message.Buttons) > 0 || strings.Contains(string(wire), "private-credential") || strings.Contains(string(wire), "Eve") {
		t.Fatalf("unsafe minimum: %s, %v", wire, err)
	}
	mustKeep(t, minimum.Message.Text(), "Ivan (ops)", "+1 more", T("en", "notice.unclaimed", nil), T("en", "profile.fallback", nil))
}

func TestProfileBudgetTelegramLineURL(t *testing.T) {
	const raw = "https://prom.example/graph?owner=@ops&g0.tab=1"
	const anchor = `<a href="https://prom.example/graph?owner=@ops&amp;g0.tab=1">`
	const want = anchor + "Source @\u200bops</a>"
	const custom = anchor + "Details @\u200bops</a>"
	const summary = "Check the service"
	g := linkSample()
	g.Alerts = g.Alerts[:1]
	g.FiringCount, g.TotalAlerts = 1, 1
	g.Alerts[0].GeneratorURL = raw
	g.Alerts[0].Annotations["summary"] = summary
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML},
		Blocks: []messageprofiles.Block{
			{ID: "head", Kind: "heading"},
			{ID: "summary", Kind: "summary", Settings: map[string]any{"priority": "low"}},
			{ID: "rows", Kind: "alerts", Settings: map[string]any{"format": "d", "template": `<a href="{{ .GeneratorURL }}">Source @ops</a>`}},
			{ID: "details", Kind: "custom_text", Settings: map[string]any{"format": "html",
				"template": `<a href="{{ (index .Alerts 0).GeneratorURL }}">Details &#64;ops</a>`}},
		}}
	r, f := threadFixture(t, g, messageprofiles.Channel{Blocks: in.Blocks})
	check := func(t *testing.T, got ProfilePreview) {
		t.Helper()
		list := got.Sections[2].Alerts
		if !got.Budget.Fits || got.Budget.Minimum || len(got.Diagnostics) != 0 || list == nil ||
			len(list.Rows) != 1 || list.MoreFiring != 0 || list.MoreResolved != 0 || list.MoreURL != "" ||
			list.Rows[0].Output != want || strings.Count(got.Output, want) != 1 {
			t.Fatalf("lost Source link: %+v %+v %+v %s", got.Budget, got.Diagnostics, list, got.Output)
		}
		var a struct {
			Href string `xml:"href,attr"`
		}
		if err := xml.Unmarshal([]byte(list.Rows[0].Output), &a); err != nil || a.Href != raw {
			t.Fatalf("decoded href %q, %v", a.Href, err)
		}
	}
	t.Run("root", func(t *testing.T) {
		got := mustLinkPreview(t, r, in)
		check(t, got)
		mustKeep(t, got.Output, summary, custom)
		attempt := &ProfileAttempt{src: g, results: map[templatePart]templateResult{}}
		root, err := r.ProfileRoot(t.Context(), nil, attempt, MarkupHTML)
		if err != nil || root.Message.Body == nil {
			t.Fatalf("Root body: %+v %v", root, err)
		}
		for _, body := range []string{root.Message.Body.Text, root.Message.ProfileBody(MarkupHTML)} {
			mustKeep(t, body, summary, want, custom)
		}
	})
	t.Run(EventAlertsAdded, func(t *testing.T) {
		e := captured(EventAlertsAdded, 8, g.Alerts[0])
		if _, err := r.CaptureThread(t.Context(), nil, g, &e, MarkupHTML); err != nil {
			t.Fatal(err)
		}
		q := queuedEvents(t, e)
		f.thread.Seq, f.thread.EventData, f.thread.RetentionAlertDetailsDays = e.Seq, q.EventData, 90
		g.Alerts[0].GeneratorURL = "https://prom.example/later"
		in.Event, in.TimelineEntryID = EventAlertsAdded, threadEntry
		got := mustLinkPreview(t, r, in)
		check(t, got)
		reply, err := r.Reply(t.Context(), nil, g.ID, q)
		if err != nil || reply.Body == nil || reply.Body.Text != got.Output {
			t.Fatalf("Thread body: %+v %v, preview %q", reply, err, got.Output)
		}
		mustKeep(t, reply.ProfileBody(MarkupHTML), want)
	})
}

func TestProfileBudgetThread(t *testing.T) {
	g := linkSample()
	in := linkRequest(g, "label")
	in.Event = EventAlertsAdded
	in.Thread = map[string]any{"labels": []string{"pod"}}
	r, _ := threadFixture(t, g, messageprofiles.Channel{Blocks: in.Blocks, Thread: in.Thread})
	in.NativePayload = func(out ProfilePreview) ProfilePayload {
		if len(out.Sections[1].Alerts.Rows) > 1 {
			return ProfilePayload{Body: strings.Repeat("x", 4097)}
		}
		return ProfilePayload{Body: out.Output}
	}
	got := mustLinkPreview(t, r, in)
	if !got.Budget.Fits || got.Message.Heading != nil || got.Message.Body == nil || got.Message.Body.Text != got.Output ||
		got.Message.Blocks[0].Kind != "thread_event" || len(got.Message.Blocks) != 2 || got.Sections[1].Alerts.MoreFiring != 1 {
		t.Fatalf("Thread rows: %+v", got)
	}
	mustKeep(t, got.Output, "New alerts (2)", "1 more firing")
	in.Event = EventAckTimeout
	in.NativePayload = nil
	in.AckTimeoutNotice = new(strings.Repeat("a", 4300))
	got = mustLinkPreview(t, r, in)
	if !got.Budget.Fits || got.Message.Heading != nil || got.ThreadEvent.Notice != got.Output || len(got.Message.Links) != 1 ||
		len(got.Message.Blocks) != 1 || len(got.Message.Blocks[0].Links) != 1 || !strings.Contains(got.Output, "timed out") {
		t.Fatalf("Thread minimum: %+v %.90s", got.Budget, got.Output)
	}
}

func TestProfileBudgetASCIIAtValueCap(t *testing.T) {
	g := linkSample()
	prefix := strings.Repeat("x", ValueCap)
	if Cap(prefix) != prefix || Cap(prefix+"z") != prefix[:ValueCap-len(ellipsis)]+ellipsis {
		t.Fatal("ASCII cap or ellipsis changed")
	}
	g.Alerts[0].Labels["pod"] = prefix + "20"
	g.Alerts[1].Labels["pod"] = prefix + "2"
	in := linkRequest(g, "label")
	in.Blocks[1] = messageprofiles.Block{ID: "names", Kind: "labels", Settings: map[string]any{
		"labels": []string{"pod", "node"}, "distinct_values": "unique", "aliases": map[string]any{"pod": "node"}}}
	r, _ := linkRenderer(t, &fakeQueries{group: g})
	in.Format = MarkupMarkdown
	mm := mustLinkPreview(t, r, in)
	items := mm.Sections[2].Links.Items
	if len(items) != 4 || items[0].BlockID != "names" || *items[0].ValueIndex != 1 || *items[1].ValueIndex != 0 ||
		!items[0].Inline || items[2].Inline || items[2].Href != "https://graph/east" || !mm.Budget.Fits {
		t.Fatalf("lost original pair: %+v", items)
	}
	values := mm.Sections[1].Block.Items[0]
	if values.Values[0] != values.Values[1] || values.Links[0][0].Href != "https://logs/west" || values.Links[1][0].Href != "https://logs/east" {
		t.Fatal("aliased ASCII values changed owners")
	}
	in.Format = MarkupHTML
	tg := mustLinkPreview(t, r, in)
	if !tg.Budget.Fits || !slices.Equal(tg.Diagnostics, []BlockDiagnostic{{"names", "optional", "block_removed"}, {"links", "optional", "link_owner_removed"}}) ||
		len(tg.Sections[2].Links.Items) != 0 || strings.Contains(tg.Output, "https://logs/") || strings.Contains(tg.Output, "https://graph/") {
		t.Fatalf("orphaned link: %+v %.120s", tg.Diagnostics, tg.Output)
	}
}

func TestProfileBudgetLongMandatoryContent(t *testing.T) {
	g := source(ColourFiring, 1)
	g.Unclaimed = true
	g.AttachedTo = &MainRef{Number: 42, PublicID: "AGMAIN00000001", Title: strings.Repeat("👩‍💻", 400)}
	g.Assignees = []SourceAssignee{{ID: 1, Name: strings.Repeat("e\u0301", 500), Team: "ops"}}
	r := withFake(t, &fakeQueries{group: g, maintenanceUntil: t0})
	in := ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupCommonMark, AlertGroupID: g.PublicID}, Blocks: []messageprofiles.Block{
		{ID: "header", Kind: "heading"}, {ID: "footer", Kind: "service", Settings: map[string]any{"enabled": false}}, {ID: "action", Kind: "buttons"},
	}}
	got := mustLinkPreview(t, r, in)
	if !got.Budget.Fits || !got.Budget.Minimum || got.Message.RequiredService == nil || got.Sections[2].Output != "" ||
		strings.Contains(got.Output, "\u200d…") || strings.Contains(got.Output, "e…") {
		t.Fatalf("long minimum: %+v %q", got.Budget, got.Output)
	}
	mustKeep(t, got.Output, "42", "ops", T("en", "notice.unclaimed", nil), FullTime(t0, "UTC"))
	for _, id := range []string{"footer", "required_service"} {
		if id == "footer" {
			in.Blocks[1].Settings["enabled"] = true
		} else {
			in.Blocks = slices.Delete(in.Blocks, 1, 2)
		}
		got = mustLinkPreview(t, r, in)
		if !got.Budget.Fits || !got.Budget.Minimum || !slices.Contains(got.Diagnostics, BlockDiagnostic{id, "minimum", "assignee_shortened"}) {
			t.Fatalf("missing assignment reduction on %s: %+v %+v", id, got.Budget, got.Diagnostics)
		}
	}
}

type profileLineClock struct{ reads int }

func (c *profileLineClock) Now() time.Time {
	c.reads++
	return t0
}

func TestProfileBudgetPreservesExecutedLines(t *testing.T) {
	g := linkSample()
	g.Alerts[0].Firing = false
	g.Alerts[0].Annotations["note"] = "first\nsecond @channel"
	r, _ := linkRenderer(t, &fakeQueries{group: g})
	lineClock := &profileLineClock{}
	r.real = lineClock
	in := linkRequest(g, "label")
	rows := in.Blocks[1].Settings
	rows["format"], rows["annotations"], rows["priority"] = "d", []string{"note"}, "high"
	rows["template"] = `{{ if eq .Status "resolved" }}{{ index .Labels.pod 99 }}{{ else }}ok {{ .Labels.pod }}{{ end }}`
	in.Blocks = append(in.Blocks, optionalText("one", "low", strings.Repeat("x", 4096)), optionalText("two", "low", strings.Repeat("y", 4096)))
	got := mustLinkPreview(t, r, in)
	if !got.Budget.Fits || lineClock.reads != 2 || !slices.Equal(got.Diagnostics, []BlockDiagnostic{
		{"rows", "render", "template_execution_failed"}, {"one", "optional", "block_removed"}, {"two", "optional", "block_removed"},
	}) {
		t.Fatalf("executions %d, %+v %+v", lineClock.reads, got.Budget, got.Diagnostics)
	}
	mustKeep(t, got.Output, "ok pod-2", `<a href="https://logs/east">pod-10</a>`, `<a href="https://graph/east">Graph</a>`, "<s>note: first</s>\n<s>second @\u200bchannel</s>")
	if strings.Count(got.Output, "<s>") != 3 || strings.Count(got.Output, "</s>") != 3 || strings.Contains(got.Output, "@channel") {
		t.Fatalf("unbalanced or active: %s", got.Output)
	}
}

func TestProfileBudgetDoesNotRestoreLinkedAnnotation(t *testing.T) {
	g := source(ColourFiring, 1)
	address := "https://manual/" + strings.Repeat("a", 550)
	g.Alerts[0].Annotations["runbook_url"], g.CommonAnnotations["runbook_url"] = address, address
	r, _ := linkRenderer(t, &fakeQueries{group: g})
	in := linkRequest(g, "shared")
	in.Format = MarkupCommonMark
	in.Blocks[1] = messageprofiles.Block{ID: "urls", Kind: "annotations", Settings: map[string]any{"annotations": []string{"runbook_url"}}}
	in.Blocks[2].Settings["rules"] = []string{}
	// Prove that the annotation would otherwise have been displayed.
	in.Blocks[2].Settings["enabled"] = false
	in.BridgeLimit = 1000
	if got := mustLinkPreview(t, r, in); !strings.Contains(got.Sections[1].Output, address) {
		t.Fatalf("missing control annotation: %s", got.Output)
	}
	in.Blocks[2].Settings["enabled"], in.BridgeLimit = true, 500
	got := mustLinkPreview(t, r, in)
	if !got.Budget.Fits || got.Budget.Minimum || got.Sections[0].Block.Header.Text != "#12 PodDown" ||
		got.Sections[1].Output != "" || got.Sections[2].Output != "" || strings.Contains(got.Output, address) ||
		!slices.Equal(got.Diagnostics, []BlockDiagnostic{{"links", "links", "link_removed"}}) {
		t.Fatalf("restored annotation: %+v %+v %.160s", got.Budget, got.Diagnostics, got.Output)
	}
}

func sharedLinkSample() (*Source, ProfileRequest) {
	g := source(ColourFiring, 1000)
	for i := range g.Alerts {
		a := &g.Alerts[i]
		a.Firing = true
		a.AlertID, a.Episode = int64(i+1), 1
		a.Annotations["runbook_url"] = "https://runbook/" + strconv.Itoa(i)
		a.Annotations["dashboard_url"] = "https://dashboard/" + strconv.Itoa(i)
		a.GeneratorURL = "https://source/" + strconv.Itoa(i)
	}
	in := linkRequest(g, "shared")
	in.Blocks[2].Settings["rules"] = []string{}
	in.Blocks = []messageprofiles.Block{in.Blocks[0], in.Blocks[2]}
	return g, in
}

func TestProfileBudgetSharedLinks1000x3(t *testing.T) {
	g, in := sharedLinkSample()
	r, store := linkRenderer(t, &fakeQueries{group: g})
	var full []ProfileLink
	measures := 0
	in.NativePayload = func(out ProfilePreview) ProfilePayload {
		part := out.Sections[1]
		measures++
		if measures == 1 {
			full = slices.Clone(part.Block.Links)
		}
		if len(part.Links.Items) != len(part.Block.Links) {
			t.Fatalf("targets %d, visible %d", len(part.Links.Items), len(part.Block.Links))
		}
		return ProfilePayload{Body: out.Output}
	}
	got := mustLinkPreview(t, r, in)
	kept := got.Sections[1].Block.Links
	n := len(kept)
	if len(full) != 3000 || measures > 15 || store.reads != 0 || !got.Budget.Fits || n == 0 || n == len(full) ||
		!slices.Equal(kept, full[:n]) || !slices.Equal(got.Message.Blocks[1].Links, kept) ||
		!slices.Equal(got.Diagnostics, []BlockDiagnostic{{"links", "links", "link_removed"}}) {
		t.Fatalf("links %d/%d, reads %d, measures %d, %+v %+v", n, len(full), store.reads, measures, got.Budget, got.Diagnostics)
	}
	next := got.Sections[0].Output + "\n" + namedProfileLinks(full[:n+1], in.Format)
	if MeasureProfile(in.Format, 0, ProfilePayload{Body: next}).Fits {
		t.Fatalf("dropped a fitting link after %d", n)
	}
	delivery := sharedLinkDelivery(t)()
	if delivery.Output != got.Output || delivery.Budget.Used != got.Budget.Used || !slices.Equal(delivery.Sections[1].Block.Links, kept) {
		t.Fatalf("delivery selected a different prefix: %+v", delivery.Budget)
	}
}

func TestProfileBudgetAckLinkPrefix(t *testing.T) {
	g := linkSample()
	r, _ := linkRenderer(t, &fakeQueries{group: g})
	in := linkRequest(g, "shared")
	in.Event = EventAckTimeout
	for keep := range 4 {
		in.NativePayload = func(out ProfilePreview) ProfilePayload {
			visible := len(out.Sections[2].Links.Items)
			if len(out.Message.Links) != visible+1 || len(out.Message.Blocks[0].Links) != visible+1 {
				t.Fatalf("stale Ack Timeout targets with %d surviving links", visible)
			}
			if visible > keep {
				return ProfilePayload{Body: strings.Repeat("x", 4097)}
			}
			return ProfilePayload{Body: out.Output}
		}
		got := mustLinkPreview(t, r, in)
		if !got.Budget.Fits || len(got.Message.Links) != keep+1 || got.Message.Links[0].URL != r.GroupURL(g.PublicID) ||
			!slices.Equal(got.Message.Blocks[0].Links[1:], got.Sections[2].Block.Links) || len(got.Message.Blocks) != 1 {
			t.Fatalf("wanted %d extra links: %+v %+v", keep, got.Message.Links, got.Diagnostics)
		}
	}
}

func TestProfileBudgetLinkPrefixWithRemainders(t *testing.T) {
	g := linkSample()
	g.Alerts[1].Firing = false
	r, _ := linkRenderer(t, &fakeQueries{group: g})
	in := linkRequest(g, "shared")
	in.NativePayload = func(out ProfilePreview) ProfilePayload {
		list := out.Sections[1].Alerts
		if len(list.Rows) == 0 && (list.MoreFiring != 1 || list.MoreResolved != 1) {
			t.Fatalf("stale remainder in measured candidate: %+v", list)
		}
		if len(list.Rows) > 0 || len(out.Sections[2].Links.Items) > 2 {
			return ProfilePayload{Body: strings.Repeat("x", 4097)}
		}
		return ProfilePayload{Body: out.Output}
	}
	got := mustLinkPreview(t, r, in)
	if !got.Budget.Fits || len(got.Sections[2].Links.Items) != 2 || strings.Contains(got.Output, "https://graph/") {
		t.Fatalf("shared links %+v %s", got.Diagnostics, got.Output)
	}
	mustKeep(t, got.Output, profileRemainder("en", 1, 1), "https://logs/east", "https://logs/west")
}

// Exercise rule evaluation, binding and fitting together. The source is
// already read, as it would be inside delivery's transaction.
func sharedLinkDelivery(t testing.TB) func() ProfilePreview {
	g, in := sharedLinkSample()
	manual := clock.NewManual(t0)
	r := New(Config{OrgID: 1, PublicURL: "https://muster.example.org/", Business: manual, Real: manual})
	r.links = links.New(links.Config{OrgID: 1, Store: &profileRuleStore{}, Business: manual, Real: manual})
	frame, _ := r.frame(g, "en", false, LayoutSettings{})
	return func() ProfilePreview {
		set, err := r.readProfileLinks(t.Context(), nil, profileLabels{src: g}, in.Blocks, false)
		if err != nil || len(set.Links) != 3000 {
			t.Fatalf("expected 3000 candidates: %v", err)
		}
		in.links = set
		return r.renderProfile(ProfilePreview{}, g, in, profileData{}, settings{}, frame)
	}
}

func BenchmarkProfileBudgetSharedLinks1000x3(b *testing.B) {
	render := sharedLinkDelivery(b)
	b.ReportAllocs()
	for b.Loop() {
		got := render()
		if !got.Budget.Fits || len(got.Sections[1].Block.Links) == 0 {
			b.Fatalf("budget %+v", got.Budget)
		}
	}
}

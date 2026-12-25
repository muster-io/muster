// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/templates"
)

func TestProfileTemplatePreview(t *testing.T) {
	const bad = "{{ (index .Alerts 7).Labels.pod }}"
	for _, lang := range []string{"en", "ru"} {
		src := source("firing", 2)
		src.Alerts[0].Annotations["summary"] = "substitute"
		src.Alerts[1].Annotations["summary"] = "substitute"
		src.Alerts[1].Labels["pod"] = "<bad>@all"
		r := withFake(t, &fakeQueries{group: src})
		in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: src.PublicID, Format: MarkupHTML, Language: lang},
			Blocks: []messageprofiles.Block{
				{ID: "h", Kind: "heading", Settings: map[string]any{"template": "Hello {{ .AlertGroup.Title }}", "show_title": false, "show_number": false}},
				{ID: "s", Kind: "summary", Settings: map[string]any{"template": bad}},
				{ID: "d", Kind: "description", Settings: map[string]any{"template": "{{ .AlertGroup.Status }}", "bold": true}},
				{ID: "x", Kind: "custom_text", Settings: map[string]any{"template": bad}},
				{ID: "y", Kind: "custom_text", Settings: map[string]any{"template": "value <b> @channel"}},
				{ID: "l", Kind: "alerts", Settings: map[string]any{"template": "row {{ .Labels.pod }}", "format": "d"}},
				{ID: "b", Kind: "buttons"},
			}}
		preview := func() ProfilePreview {
			t.Helper()
			got, err := r.PreviewProfile(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
		got := preview()
		if got.Sections[0].Block.Header.Text != "Hello PodDown" || strings.Count(got.Sections[0].Output, StatusEmoji("firing")) != 1 ||
			got.Sections[1].Output != "substitute" || got.Sections[2].Output != "<b>firing</b>" || got.Sections[3].Status != "empty" ||
			got.Sections[4].Output != "value &lt;b&gt; @\u200bchannel" || !strings.Contains(got.Sections[5].Output, "<s>row &lt;bad&gt;@\u200ball</s>") {
			t.Fatalf("%s: %+v", lang, got)
		}
		for i, s := range got.Sections {
			if (s.Diagnostic == "template_execution_failed") != (i == 1 || i == 3) {
				t.Fatalf("section %d: %+v", i, s)
			}
		}
		raw, _ := json.Marshal(got.Message)
		if strings.Contains(string(raw), "template_execution_failed") || strings.Contains(string(raw), "index .Alerts") || strings.Contains(string(raw), "action_id") {
			t.Fatalf("persisted editor data: %s", raw)
		}
		in.Blocks[0].Settings = map[string]any{"template": bad}
		in.Blocks[5].Settings["template"] = "{{ if eq .Status \"firing\" }}{{ index .Labels.pod 99 }}{{ else }}ok{{ end }}"
		got = preview()
		if !strings.Contains(got.Sections[0].Output, "PodDown") || got.Sections[0].Diagnostic == "" || got.Sections[5].Diagnostic == "" ||
			!strings.Contains(got.Sections[5].Output, "p1") || !strings.Contains(got.Sections[5].Output, "<s>ok</s>") {
			t.Fatalf("local substitutes: %+v", got)
		}
		in.Event = EventAlertsAdded
		in.Thread = map[string]any{"template": "thread {{ .Labels.pod }}", "limit": 1}
		if got = preview(); got.Sections[5].TemplateSlot != "thread_line" || !strings.Contains(got.Output, "thread p1") || len(got.Message.Blocks) != 2 || got.Message.Blocks[0].Kind != "thread_event" {
			t.Fatalf("thread: %+v", got)
		}
		in.Event = EventAckTimeout
		in.AckTimeoutNotice = new("timeout {{ .AlertGroup.Title }}")
		if got = preview(); got.Output != "timeout PodDown" || got.Sections[0].TemplateSlot != TemplateAckTimeoutNotice {
			t.Fatalf("timeout: %+v", got)
		}
		in.AckTimeoutNotice = new(bad)
		if got = preview(); got.Output == "" || got.Sections[0].Diagnostic == "" || len(got.Message.Blocks) != 1 {
			t.Fatalf("timeout substitute: %+v", got)
		}
	}
}

func TestProfileTemplateSyntax(t *testing.T) {
	r := withFake(t, &fakeQueries{})
	d := messageprofiles.Draft{Document: messageprofiles.Document{Blocks: []messageprofiles.Block{{ID: "MB0000000000AA", Kind: "heading", Settings: map[string]any{"template": "{{ if }}"}}}}}
	_, err := r.PreviewProfile(t.Context(), ProfileRequest{Draft: &d})
	if e, ok := errors.AsType[*messageprofiles.FieldError](err); !ok || e.Pointer != "/document/blocks/0/settings/template" || e.Line != 1 {
		t.Fatalf("syntax error: %v", err)
	}
}

func TestProfileRootFallback(t *testing.T) {
	src := source("firing", 1)
	src.Alerts[0].Labels["secret"] = "hidden-value"
	src.Route.RootMessage = new("broken {{ index .Alerts 5 }}")
	r := withFake(t, &fakeQueries{group: src})
	// Before activation the existing C-12 fallback still includes every label.
	old := r.Root(src, MarkupMarkdown)
	if old.Failure == nil || !strings.Contains(old.Message.Text(), "hidden-value") {
		t.Fatalf("preceding fallback: %+v", old)
	}
	p := &Presentation{Language: "en", Root: *src.Route.RootMessage, Exclusions: []string{"secret"}, Channels: map[string]messageprofiles.Channel{
		"mattermost": {Blocks: []messageprofiles.Block{
			{ID: "h", Kind: "heading"},
			{ID: "one", Kind: "custom_text", Settings: map[string]any{"template": *src.Route.RootMessage}},
			{ID: "two", Kind: "custom_text", Settings: map[string]any{"template": "visible {{ .AlertGroup.Title }}"}},
			{ID: "list", Kind: "alerts", Settings: map[string]any{"single": "all"}},
			{ID: "b", Kind: "buttons", Settings: map[string]any{"enabled": false}},
		}},
	}}
	src.usePresentation(p)
	run := func() (*ProfileAttempt, Rendered) {
		t.Helper()
		a := &ProfileAttempt{src: src, results: map[templatePart]templateResult{}}
		got, err := r.ProfileRoot(t.Context(), nil, a, MarkupMarkdown)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got.Message.Text(), "hidden-value") || len(got.Message.Buttons) > 0 || got.Message.Heading.URL == "" {
			t.Fatalf("unsafe fallback: %+v", got)
		}
		return a, got
	}
	a, got := run()
	if !a.results[templatePart{"mattermost", "", TemplateRootMessage}].failed || !strings.Contains(got.Message.Text(), "visible PodDown") ||
		strings.Count(got.Message.Text(), "visible PodDown") != 1 || len(a.results) != 3 {
		t.Fatalf("profile substitute: %+v %+v", got, a)
	}
	p.Unreadable = true
	a, got = run()
	if got.Message.Heading.Title != "" || got.Message.Body != nil || !a.results[templatePart{"mattermost", "", "profile"}].failed {
		t.Fatalf("minimum: %+v", got)
	}
}

func TestProfileLegacyLine(t *testing.T) {
	src := source("firing", 2)
	src.Alerts[1].Firing = true
	src.Alerts[0].GeneratorURL = "https://prom.example.org/first"
	src.Alerts[1].GeneratorURL = "https://prom.example.org/second"
	const line = `{{ mention "all" }} {{ .GeneratorURL }}
{{ .Labels.pod }} @here`
	src.Route.Line = new(line)
	r := withFake(t, &fakeQueries{group: src})
	old, fail := r.alertsLine(src, MarkupMarkdown, false)
	if fail != nil || old == nil || len(old.Lines) != 2 {
		t.Fatalf("old lines: %+v %+v", old, fail)
	}
	src.usePresentation(&Presentation{Language: "en", Line: line, InstanceLabels: src.InstanceLabels, Channels: map[string]messageprofiles.Channel{
		"mattermost": {Blocks: []messageprofiles.Block{{ID: "h", Kind: "heading"}, {ID: "l", Kind: "alerts", Settings: map[string]any{"format": "a"}}}},
	}})
	a := &ProfileAttempt{src: src, results: map[templatePart]templateResult{}}
	got, err := r.ProfileRoot(t.Context(), nil, a, MarkupMarkdown)
	if err != nil || got.Message.Body == nil {
		t.Fatalf("new lines: %+v %v", got, err)
	}
	text := got.Message.Body.Text
	for _, v := range old.Lines {
		if !strings.Contains(text, v.Text) {
			t.Fatalf("lost line %q in %q", v.Text, text)
		}
	}
	if !strings.Contains(text, old.Lines[0].Text+"\n"+old.Lines[1].Text) || a.results[templatePart{"mattermost", "", TemplateLine}].failed {
		t.Fatalf("legacy lines were joined or substituted: %q", text)
	}
	tokens := templates.Tokens(text)
	if len(tokens) != 2 || tokens[0].Name != "all" || tokens[1].Name != "all" || strings.Contains(text, "@here") {
		t.Fatalf("bad mentions: %q", text)
	}
}

func TestProfileRootAndHeadingRecoverTogether(t *testing.T) {
	layout := routing.DefaultMessageLayout()
	layout.Fields = append(layout.Fields, routing.LayoutField{Field: routing.FieldLabel, Label: "secret"})
	p := &Presentation{Language: "en", Root: "body {{ (index .Alerts 1).Labels.pod }}", Exclusions: []string{"secret"}, Layouts: map[string]routing.MessageLayout{"mattermost": layout}, Channels: map[string]messageprofiles.Channel{
		"mattermost": {Blocks: []messageprofiles.Block{
			{ID: "h", Kind: "heading", Settings: map[string]any{"template": "heading {{ (index .Alerts 1).Labels.pod }}"}},
			{ID: "a", Kind: "alerts"}, {ID: "b", Kind: "buttons", Settings: map[string]any{"enabled": false}}}},
	}}
	for _, n := range []int{1, 2} {
		src := source("firing", n)
		src.CommonLabels["secret"] = "hidden-value"
		src.Alerts[0].Labels["secret"] = "hidden-value"
		if n == 2 {
			src.Alerts[1].Firing = true
		}
		src.usePresentation(p)
		r := withFake(t, &fakeQueries{group: src})
		a := &ProfileAttempt{src: src, results: map[templatePart]templateResult{}}
		got, err := r.ProfileRoot(t.Context(), nil, a, MarkupMarkdown)
		if err != nil || len(got.Message.Buttons) > 0 || got.KeyID != "" || strings.Contains(got.Message.Text(), "hidden-value") {
			t.Fatalf("unsafe frame %+v %v", got, err)
		}
		for _, k := range []templatePart{{"mattermost", "", TemplateRootMessage}, {"mattermost", "h", "heading"}} {
			if v, ok := a.results[k]; !ok || v.failed != (n == 1) {
				t.Fatalf("%d alerts: %+v %+v", n, k, a.results)
			}
		}
		if n == 2 && (got.Message.Heading.Title != "heading p2" || got.Message.Body == nil || got.Message.Body.Text != "body p2") {
			t.Fatalf("recovered frame: %+v", got.Message)
		}
	}

	// A legacy save removes the last templates. The first render still
	// retires both slots. The second has no tracking or extra writes.
	p.Root = ""
	// A legacy presentation keeps the C-38 projection. A new profile
	// uses its own blocks, even after removal of the last template.
	afterRemoval := func(t *testing.T, src *Source, legacy bool) Rendered {
		t.Helper()
		p.Legacy = legacy
		src.usePresentation(p)
		r := withFake(t, &fakeQueries{group: src})
		var got Rendered
		var err error
		if p.Tracked {
			a := &ProfileAttempt{src: src, results: map[templatePart]templateResult{}}
			got, err = r.ProfileRoot(t.Context(), nil, a, MarkupMarkdown)
		} else {
			if a, err := r.BeginProfileAttempt(t.Context(), nil, src); err != nil || a != nil {
				t.Fatalf("last template still tracked: %+v %v", a, err)
			}
			got, err = r.RootWithoutAttempt(t.Context(), nil, src, MarkupMarkdown)
		}
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	delete(p.Channels["mattermost"].Blocks[0].Settings, "template")
	p.Labels = []string{"secret", "private_note"}
	p.Exclusions = []string{"secret", "private_*"}
	for _, tracked := range []bool{true, false} {
		p.Tracked = tracked
		src := source("firing", 2)
		src.Alerts[1].Firing = true
		for i, a := range src.Alerts {
			a.Labels["secret"] = "hidden-value"
			a.Labels["private_note"] = "hidden-" + a.Labels["pod"]
			delete(src.Alerts[i].Labels, "pod")
		}
		for _, legacy := range []bool{true, false} {
			got := afterRemoval(t, src, legacy)
			raw, _ := json.Marshal(got.Message)
			if strings.Contains(string(raw), "hidden-") || strings.Contains(string(raw), "private_note") || strings.Contains(string(raw), "secret") || len(got.Message.Buttons) > 0 || got.KeyID != "" || strings.Contains(got.Message.Text(), "Pods are down") != legacy {
				t.Fatalf("tracked=%v legacy=%v: %s (key %s)", tracked, legacy, raw, got.KeyID)
			}
		}
		if src.Alerts[0].Labels["secret"] != "hidden-value" {
			t.Fatal("mutated Alert input")
		}
	}

	p.Exclusions = nil
	p.Labels = []string{"private_note"}
	for _, allow := range []string{"neither", "labels", "alerts"} {
		t.Run(allow, func(t *testing.T) {
			filter := func(kind string) map[string]any {
				settings := map[string]any{"exclude": []any{"private_*"}}
				if kind == allow {
					settings["allow"] = []any{"private_note"}
				}
				return settings
			}
			p.Channels["mattermost"] = messageprofiles.Channel{Blocks: []messageprofiles.Block{
				{ID: "h", Kind: "heading"}, {ID: "l", Kind: "labels", Settings: filter("labels")},
				{ID: "a", Kind: "alerts", Settings: filter("alerts")}, {ID: "b", Kind: "buttons", Settings: map[string]any{"enabled": false}},
			}}
			for _, tracked := range []bool{true, false} {
				p.Tracked = tracked
				src := source("firing", 2)
				src.Alerts[1].Firing = true
				for _, a := range src.Alerts {
					a.Labels["private_note"] = "note-" + a.Labels["pod"]
					delete(a.Labels, "pod")
				}
				got := afterRemoval(t, src, false)
				text := got.Message.Text()
				if strings.Contains(text, "note-p1") != (allow == "alerts") || strings.Contains(text, "2 values") != (allow == "labels") ||
					strings.Contains(text, Escaper(MarkupMarkdown)("private_note")) != (allow != "neither") || len(got.Message.Buttons) != 0 || got.KeyID != "" {
					t.Fatalf("tracked=%t: %s", tracked, text)
				}
				got = afterRemoval(t, src, true)
				m := got.Message
				if (len(m.KeyLabels) > 0) != (allow == "labels") || (m.AlertsLine != nil) != (allow == "alerts") ||
					(allow == "labels" && (m.KeyLabels[0].Name != "private_note" || m.KeyLabels[0].Count != 2)) ||
					(allow == "alerts" && (m.AlertsLine.Label != "private_note" || len(m.AlertsLine.Values) != 2)) ||
					strings.Contains(m.Text(), "note-p1") != (allow == "alerts") || len(m.Buttons) != 0 || got.KeyID != "" {
					t.Fatalf("tracked=%t: %+v", tracked, got)
				}
			}
		})
	}
}

func TestProfileNoticeUsesDeliveryAlerts(t *testing.T) {
	const template = "notice {{ (index .Alerts 1).Labels.pod }}"
	src := source("firing", 2)
	src.Route.AckTimeoutNotice = new(template)
	f := &fakeQueries{group: src}
	r := withFake(t, f)
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: src.PublicID, Format: MarkupMarkdown}, Event: EventAckTimeout,
		AckTimeoutNotice: new(template), Blocks: []messageprofiles.Block{{ID: "head", Kind: "heading"}, {ID: "list", Kind: "alerts", Settings: map[string]any{"limit": 1, "show_resolved": false}}}}
	preview, err := r.PreviewProfile(t.Context(), in)
	if err != nil || preview.Output != "notice p2" || preview.Sections[0].Diagnostic != "" || len(f.internal) > 0 || f.routeErr != "" || f.profileRead.Lim != 0 {
		t.Fatalf("limited or side-effecting preview: %+v %v", preview, err)
	}
	got, err := r.Reply(t.Context(), nil, src.ID, ReplyInput{Event: EventAckTimeout, Markup: MarkupMarkdown})
	if err != nil || got.Body == nil || got.Body.Text != preview.Output || len(f.internal) > 0 {
		t.Fatalf("delivery: %+v %v", got, err)
	}
}

func TestProfileFallbackNotice(t *testing.T) {
	for _, lang := range []string{"en", "ru"} {
		src := source("firing", 1)
		src.Route.Language = lang
		r := withFake(t, &fakeQueries{group: src})
		p := &Presentation{Language: lang, Root: "{{ index .Alerts 42 }}", Channels: map[string]messageprofiles.Channel{"mattermost": {Blocks: []messageprofiles.Block{{ID: "h", Kind: "heading"}}}}}
		src.Route.RootMessage = new(p.Root)
		if !strings.Contains(r.Root(src, MarkupMarkdown).Message.Text(), T(lang, "fallback.notice", nil)) {
			t.Fatal("old fallback lost its notice")
		}
		src.usePresentation(p)
		for _, unreadable := range []bool{false, true} {
			p.Unreadable = unreadable
			got, err := r.ProfileRoot(t.Context(), nil, &ProfileAttempt{src: src, results: map[templatePart]templateResult{}}, MarkupMarkdown)
			text := got.Message.Text()
			if err != nil || !strings.Contains(text, T(lang, "profile.fallback", nil)) || strings.Contains(text, T(lang, "fallback.notice", nil)) || strings.Contains(text, "every label") || strings.Contains(text, "все метки") {
				t.Fatalf("profile fallback: %s %v", text, err)
			}
		}
	}
}

func TestProfileHistoricalLine(t *testing.T) {
	const line = `{{ if eq .Labels.pod "bad" }}{{ index .Labels.pod 42 }}{{ else }}ok {{ .Labels.pod }}{{ end }}`
	for _, mk := range []Markup{MarkupMarkdown, MarkupMrkdwn, MarkupHTML, MarkupCommonMark} {
		src := source("firing", 3)
		r := withFake(t, &fakeQueries{group: src})
		layout := routing.DefaultMessageLayout()
		layout.Order = []string{"alerts", "fields", "text", "labels"}
		src.Route.Layout, src.Route.Line = new(LayoutSettings(layout)), new(line)
		before := r.Root(src, mk)
		if before.Failure != nil || before.Message.AlertsLine == nil {
			t.Fatalf("previous %s: %+v", mk, before)
		}
		name := channelName(mk)
		src.usePresentation(&Presentation{Legacy: true, Language: "en", TimeZone: src.TimeZone, WorkdayStart: src.WorkdayStart,
			WeekStart: src.WeekStart, Labels: src.Route.MessageLabels, InstanceLabels: src.InstanceLabels, SnoozeDurations: src.Route.SnoozeDurations,
			Line: line, Layouts: map[string]routing.MessageLayout{name: layout}, Channels: map[string]messageprofiles.Channel{
				name: {Blocks: []messageprofiles.Block{{ID: "h", Kind: "heading"}, {ID: "a", Kind: "alerts"}, {ID: "b", Kind: "buttons"}}},
			}})
		run := func(ran, failed bool) Message {
			t.Helper()
			a := &ProfileAttempt{src: src, results: map[templatePart]templateResult{}}
			got, err := r.ProfileRoot(t.Context(), nil, a, mk)
			slot, ok := a.results[templatePart{name, "", TemplateLine}]
			if err != nil || got.Failure != nil || got.Message.HasProfile() || ok != ran || slot.failed != failed {
				t.Fatalf("%s slot %+v ran=%v error=%v", mk, slot, ok, err)
			}
			return got.Message
		}
		unchanged := func() {
			t.Helper()
			got := run(true, false)
			old, _ := json.Marshal(before.Message)
			after, _ := json.Marshal(got)
			if string(old) != string(after) || Layout(got, mk) != Layout(before.Message, mk) {
				t.Fatalf("%s changed presentation or hash input: %s -> %s", mk, old, after)
			}
		}
		unchanged()
		src.Alerts[1].Labels["pod"] = "bad"
		m := run(true, true)
		if rows := m.AlertsLine; rows == nil || len(rows.Lines) != 3 || rows.Lines[0].Text != "ok p1" ||
			rows.Lines[1].Text != "ok p3" || rows.Lines[2].Text != "pod: bad" || !rows.Lines[2].Resolved {
			t.Fatalf("lost siblings on %s: %+v", mk, rows)
		}
		all := src.Alerts
		src.Alerts, src.TotalAlerts = all[:1], 1
		run(false, false)
		src.Alerts, src.TotalAlerts = all, 3
		src.Alerts[1].Labels["pod"] = "p2"
		unchanged()
	}
}

func TestProfileRepeatedLabelsOnDelivery(t *testing.T) {
	for _, allowed := range []string{"first", "second"} {
		src := source("firing", 2)
		for _, a := range src.Alerts {
			a.Labels["private_key"] = "permitted"
		}
		blocks := []messageprofiles.Block{{ID: "title", Kind: "heading"}}
		for _, id := range []string{"first", "second"} {
			settings := map[string]any{"labels": []string{"private_key", "cluster"}, "repeat": true}
			if id == allowed {
				settings["allow"] = []string{"private_key"}
			}
			blocks = append(blocks, messageprofiles.Block{ID: id, Kind: "labels", Settings: settings})
		}
		src.usePresentation(&Presentation{Language: "en", TimeZone: "UTC", Exclusions: []string{"private_*"},
			Channels: map[string]messageprofiles.Channel{"mattermost": {Blocks: blocks}}})
		r := withFake(t, &fakeQueries{group: src})
		got, err := r.RootWithoutAttempt(t.Context(), nil, src, MarkupMarkdown)
		if err != nil || !got.Message.HasProfile() {
			t.Fatalf("missing profile: %v", err)
		}
		m, err := ReadStoredMessage(got.Message.StoredMessage())
		if err != nil {
			t.Fatal(err)
		}
		visible, budget, err := m.ProjectProfile(ProfileRequest{})
		if err != nil || !budget.Fits || len(visible.Blocks) != 3 {
			t.Fatalf("missing repeated block after restart: %+v %v", visible.Blocks, err)
		}
		for _, b := range visible.Blocks[1:] {
			raw, _ := json.Marshal(b.Items)
			if !strings.Contains(string(raw), "prod") || strings.Contains(string(raw), "permitted") != (b.ID == allowed) {
				t.Fatalf("allowed %s, block %s: %s", allowed, b.ID, raw)
			}
		}
	}
}

func TestProfileLegacyRootHeading(t *testing.T) {
	const title = "  Disk\nFull  "
	for _, mk := range []Markup{MarkupMarkdown, MarkupHTML, MarkupMrkdwn, MarkupCommonMark} {
		ch := channelName(mk)
		t.Run(ch, func(t *testing.T) {
			src := source(ColourFiring, 1)
			src.Title = title
			src.usePresentation(&Presentation{Legacy: true, Language: "en", Root: "body", Channels: map[string]messageprofiles.Channel{
				ch: {Blocks: []messageprofiles.Block{{ID: "h", Kind: "heading"}, {ID: "a", Kind: "alerts"}}},
			}})
			r := withFake(t, &fakeQueries{group: src})
			before := r.Root(src, mk).Message
			a := &ProfileAttempt{src: src, results: map[templatePart]templateResult{}}
			got, err := r.ProfileRoot(t.Context(), nil, a, mk)
			if err != nil {
				t.Fatal(err)
			}
			m := got.Message
			want, data := before.StoredMessage(), m.StoredMessage()
			if m.Body == nil || m.Body.Text != "body" || m.Heading == nil || m.Heading.Title != title || !bytes.Equal(data, want) {
				t.Fatalf("changed historical frame: %s, want %s", data, want)
			}
			src.presentation.Legacy = false
			fresh, err := r.ProfileRoot(t.Context(), nil, a, mk)
			if err != nil || fresh.Message.Heading == nil || fresh.Message.Heading.Title != "Disk Full" {
				t.Fatalf("new profile heading %+v: %v", fresh.Message.Heading, err)
			}
		})
	}
}

func TestProfileRootTemplateFrame(t *testing.T) {
	const text = "VisibleTitle"
	for _, mk := range []Markup{MarkupMarkdown, MarkupHTML, MarkupMrkdwn, MarkupCommonMark} {
		ch := channelName(mk)
		for _, legacy := range []bool{true, false} {
			src := source(ColourFiring, 1)
			p := &Presentation{Legacy: legacy, Language: "en", Root: "body", Channels: map[string]messageprofiles.Channel{
				ch: {Blocks: []messageprofiles.Block{
					{ID: "h", Kind: "heading", Settings: map[string]any{"show_number": false, "template": text}},
					{ID: "a", Kind: "alerts"},
				}},
			}}
			p.Styles.Firing = messageprofiles.StatusStyle{Emoji: "🔥", Color: "#abcdef"}
			src.usePresentation(p)
			r := withFake(t, &fakeQueries{group: src})
			a := &ProfileAttempt{src: src, results: map[templatePart]templateResult{}}
			got, err := r.ProfileRoot(t.Context(), nil, a, mk)
			if err != nil {
				t.Fatal(err)
			}
			m, err := ReadStoredMessage(got.Message.StoredMessage())
			if err != nil || m.Heading == nil || m.Heading.Title != text || m.Heading.Number != src.Number ||
				m.Heading.HideNumber == legacy || m.Body == nil || m.Body.Text != "body" {
				t.Fatalf("stored %s legacy=%t: %+v %v", ch, legacy, m, err)
			}
			line := HeadingLine(m, m.Heading.DisplayTitle(text))
			if legacy {
				if !strings.HasPrefix(line, "#") || !strings.Contains(line, "🔴 Firing") || m.StatusStyles != nil {
					t.Errorf("%s historical heading %q", ch, line)
				}
			} else if line != "🔥 "+text || m.StatusStyle() != p.Styles.Firing {
				t.Errorf("%s heading %q, style %+v", ch, line, m.StatusStyle())
			}
		}
	}
}

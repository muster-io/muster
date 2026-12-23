// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/messageprofiles"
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
		if got = preview(); got.Sections[5].TemplateSlot != "thread_line" || !strings.Contains(got.Output, "thread p1") || len(got.Message.Blocks) != 1 {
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

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/templates"
)

type profileBoundary struct {
	Size int
	Fits bool
}

type profileFeatures struct {
	Blocks       bool `json:"structured_blocks"`
	Edit         bool `json:"edit_thread_replies"`
	RootLayout   bool `json:"root_layout"`
	ThreadLayout bool `json:"thread_layout"`
	Patch        bool `json:"patch"`
	PatchLayout  bool `json:"patch_layout"`
}

type profileCorpus struct {
	Features []profileFeatures
	Refresh  []profileFeatures
	Requests map[string]map[string]any
	Success  map[string]int
	Legacy   map[string]any
	Cases    []struct {
		Name, Body, Omit, Expected string
		RootOnly                   bool `json:"root_only"`
		Legacy                     bool
		Blocks                     []any
		Layout, Buttons            any
		Display                    []string
		FallbackIDs                []string `json:"fallback_ids"`
		Status                     int
	}
	Limits struct {
		JSON  []profileBoundary `json:"json_bytes"`
		Title []profileBoundary `json:"title_code_points"`
		Body  []int             `json:"body_code_points"`
	}
}

func readProfileCorpus(t *testing.T) profileCorpus {
	t.Helper()
	data, err := os.ReadFile("../../api/testdata/profile-blocks/corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var v profileCorpus
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Features) != 4 || len(v.Refresh) != 2 || len(v.Cases) < 13 || len(v.Requests) != 4 || len(v.Limits.JSON) != 3 || len(v.Limits.Title) != 3 || len(v.Limits.Body) != 3 {
		t.Fatal("incomplete Bridge corpus")
	}
	return v
}

func TestBridgeProfileCorpus(t *testing.T) {
	corpus := readProfileCorpus(t)
	for _, op := range []struct {
		name, method, path string
		root               bool
	}{
		{"postMessage", "POST", "messages", true}, {"editMessage", "PATCH", "messages/m1", true},
		{"replyInThread", "POST", "messages/m1/thread-replies", false}, {"editThreadReply", "PATCH", "thread-replies/r1", false},
	} {
		t.Run(op.name, func(t *testing.T) {
			f := startFake(t)
			configure(t, f, `{"capabilities":{"structured_blocks":true,"edit_thread_replies":true}}`)
			send := func(key, method, path string, data any, want int) {
				t.Helper()
				raw, err := json.Marshal(data)
				if err != nil {
					t.Fatal(err)
				}
				req, err := http.NewRequestWithContext(t.Context(), method, f.URL()+"/v1/"+path, bytes.NewReader(raw))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+fakebridge.Token)
				req.Header.Set("Content-Type", "application/json")
				if method == http.MethodPost {
					req.Header.Set("Idempotency-Key", key)
				}
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				if res.StatusCode != want {
					t.Fatalf("%s %s: %d, want %d", key, path, res.StatusCode, want)
				}
			}
			if op.name != "postMessage" {
				send("seed", "POST", "messages", corpus.Requests["postMessage"], 201)
			}
			if op.name == "editThreadReply" {
				send("first", "POST", "messages/m1/thread-replies", corpus.Requests["replyInThread"], 201)
			}
			for _, tc := range corpus.Cases {
				if tc.RootOnly && !op.root {
					continue
				}
				input := maps.Clone(corpus.Requests[op.name])
				layout := map[string]any{}
				if tc.Legacy {
					layout = maps.Clone(corpus.Legacy)
					input["title"] = "#1 Disk full"
					if tc.Name == "attached" {
						layout["summary"], layout["notices"] = "", tc.Display
					}
				}
				if tc.Blocks != nil {
					layout["blocks"] = tc.Blocks
					if op.root {
						layout["show_number"], layout["show_status_word"] = tc.Legacy, false
					}
				}
				if len(layout) > 0 {
					input["layout"] = layout
				}
				if tc.Layout != nil {
					input["layout"] = tc.Layout
				}
				if tc.Buttons != nil {
					input["buttons"] = tc.Buttons
				}
				if tc.Body != "" {
					input["body"] = tc.Body
				}
				delete(input, tc.Omit)
				status := corpus.Success[op.name]
				if tc.Status != 0 {
					status = tc.Status
				}
				before := f.Messages()
				send(tc.Name, op.method, op.path, input, status)
				ms := f.Messages()
				if tc.Expected == "reject" {
					if len(ms) != len(before) || len(ms) > 0 && (len(ms[0].Edits) != len(before[0].Edits) || len(ms[0].Replies) != len(before[0].Replies) ||
						len(ms[0].Replies) > 0 && len(ms[0].Replies[0].Edits) != len(before[0].Replies[0].Edits)) {
						t.Fatalf("%s: handler ran", tc.Name)
					}
					continue
				}
				got := lastProfileJSON(t, op.name, ms)
				if got["body"] != input["body"] {
					t.Fatalf("%s: body = %v", tc.Name, got)
				}
				seen, _ := got["layout"].(map[string]any)
				var display, fallback []string
				switch tc.Expected {
				case "body":
					if seen != nil {
						t.Fatalf("%s: retained damaged layout: %v", tc.Name, seen)
					}
					display = []string{got["body"].(string)}
				case "legacy":
					display = []string{seen["summary"].(string)}
				case "blocks":
					if !tc.Legacy && op.root && len(seen) != 3 {
						t.Fatalf("%s: hidden Compact data: %v", tc.Name, seen)
					}
					if !op.root && len(seen) != 1 {
						t.Fatalf("%s: unexpected Thread fields: %v", tc.Name, seen)
					}
					for _, v := range seen["blocks"].([]any) {
						b := v.(map[string]any)
						display = append(display, b["fallback"].(string))
						if b["kind"] == "future_extension" || b["kind"] == "alerts" && b["format"] == "commonmark" {
							fallback = append(fallback, b["id"].(string))
						}
					}
				}
				if tc.Expected == "blocks" && !reflect.DeepEqual(seen["blocks"], tc.Blocks) {
					t.Fatalf("%s: typed fields changed: %+v", tc.Name, seen["blocks"])
				}
				if !slices.Equal(display, tc.Display) || !slices.Equal(fallback, tc.FallbackIDs) {
					t.Fatalf("%s displayed %v, fallback %v", tc.Name, display, fallback)
				}
				if op.root && (tc.Name == "mixed" || tc.Name == "damaged-last" || tc.Name == "attached") {
					// A request prepared before revocation still carries a
					// sound envelope. Keep exactly that body and no layout.
					configure(t, f, `{"capabilities":{"structured_blocks":false}}`)
					send("revoked-"+tc.Name, op.method, op.path, input, status)
					revoked := lastProfileJSON(t, op.name, f.Messages())
					if revoked["layout"] != nil || revoked["body"] != input["body"] {
						t.Fatalf("%s after revocation: %v", tc.Name, revoked)
					}
					configure(t, f, `{"capabilities":{"structured_blocks":true,"edit_thread_replies":true}}`)
				}
			}
		})
	}
}

func lastProfileJSON(t *testing.T, op string, ms []fakebridge.Message) map[string]any {
	t.Helper()
	raw, err := json.Marshal(ms[len(ms)-1])
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err = json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	last := func(values any) map[string]any { a := values.([]any); return a[len(a)-1].(map[string]any) }
	switch op {
	case "postMessage":
		return m["envelope"].(map[string]any)
	case "editMessage":
		return last(m["edits"])
	case "replyInThread":
		return last(m["replies"])["input"].(map[string]any)
	default:
		return last(last(m["replies"])["edits"])
	}
}

func profileFlags(blocks, edit bool) func(map[string]any) {
	return func(m map[string]any) {
		caps := at(m, "capabilities")
		caps["structured_blocks"], caps["edit_thread_replies"] = blocks, edit
	}
}

func bridgeProfileMessage(t *testing.T, reply bool) messages.Message {
	t.Helper()
	m := rootMessage(t, messages.ColourFiring)
	m.StatusStyles = &messageprofiles.Styles{Resolved: messageprofiles.StatusStyle{Emoji: "✅"}}
	header := messages.ProfileBlock{ID: "h", Kind: "heading", Header: &messages.HeaderBlock{
		Text: "Visible", URL: groupPage, Status: messages.ColourFiring, StatusWord: "Firing", Emoji: "🔴", Color: "#d32f2f", ShowTitle: true}}
	if reply {
		m.Kind, m.Heading = messages.KindReply, nil
		header = messages.ProfileBlock{ID: "thread_event", Kind: "thread_event", Text: "New Alerts", Links: []messages.ProfileLink{{Href: groupPage, Name: "Open"}}}
	}
	m.Notices = nil
	m.Blocks = []messages.ProfileBlock{
		header,
		{ID: "one", Kind: "labels", Format: "inline", Source: "group", BoldNames: true, Caption: "Key", Items: []messages.ProfileValue{{Key: "cluster", Values: []string{"west"}}}},
		{ID: "two", Kind: "labels", Format: "inline", Source: "common", Items: []messages.ProfileValue{{Key: "region", Alias: "Zone", Values: []string{"eu"}}}},
		{ID: "stats", Kind: "information", Information: &messages.InformationBlock{Caption: "About", Fields: []messages.ProfileInformationField{{Caption: "Route", Value: "test"}}}},
		{ID: "summary", Kind: "summary", BodyText: &messages.TextBlock{Source: "summary", Bold: true, Values: []string{"Visible summary"}}},
		{ID: "alerts", Kind: "alerts", Format: "b", ResolvedStyle: "emoji", Firing: 1, Resolved: 1, Rows: []messages.ProfileRow{
			{Fingerprint: "private-fingerprint", AlertID: 123, Labels: []messages.ProfileValue{{Key: "pod", Values: []string{"a"}, Links: [][]messages.ProfileLink{{{Name: "Log", Href: runbook}}}}}},
			{Resolved: true, Annotations: []messages.ProfileValue{{Key: "summary", Values: []string{"finished"}}}},
		}},
		{ID: "service", Kind: "service", Service: &messages.ServiceBlock{Items: []messages.ProfileNotice{{Text: "Important"}}}},
		{ID: "buttons", Kind: "buttons"},
	}
	return m
}

func TestBridgeProfileFlags(t *testing.T) {
	pairs := readProfileCorpus(t).Features
	withRemainder := func(m messages.Message) messages.Message {
		limited := messages.ProfileBlock{ID: "limited", Kind: "alerts", Format: "b", Firing: 2, GroupURL: groupPage,
			Rows: []messages.ProfileRow{{Labels: []messages.ProfileValue{{Key: "pod", Values: []string{"only"}}}}}}
		m.Blocks = slices.Insert(m.Blocks, len(m.Blocks)-1, limited)
		return m
	}
	for mask := range 8 {
		expected := pairs[mask&3]
		blocks, edit, delFlag := expected.Blocks, expected.Edit, mask&4 != 0
		if blocks != (mask&1 != 0) || edit != (mask&2 != 0) {
			t.Fatal("missing feature combination")
		}
		t.Run(fmt.Sprintf("blocks=%t/edit=%t/delete=%t", blocks, edit, delFlag), func(t *testing.T) {
			e := newAdapterEnv(t, profileFlags(blocks, edit), func(v map[string]any) {
				if !delFlag {
					delete(at(v, "capabilities"), "delete")
				}
			})
			c := call(groups.Loud, "post")
			c.Targets = []mentions.Target{linked("Alice", "u-alice", "Alice")}
			m := withRemainder(bridgeProfileMessage(t, false))
			m.Blocks[0].Header.Color = "#AbCdEf"
			ctx := t.Context()
			post := e.adapter.Publish(ctx, c, m)
			if post.Kind != delivery.OutcomeOK || post.MessageID != "m1" {
				t.Fatalf("publish %+v", post)
			}
			if out := e.adapter.Update(ctx, c, post.MessageID, m); out.Kind != delivery.OutcomeOK {
				t.Fatalf("edit %+v", out)
			}
			c.Key = "reply"
			thread := withRemainder(bridgeProfileMessage(t, true))
			reply := e.adapter.Reply(ctx, c, delivery.Root{MessageID: post.MessageID, ThreadAnchorID: "thread"}, thread)
			if reply.Kind != delivery.OutcomeOK || reply.MessageID != "r1" {
				t.Fatalf("reply %+v", reply)
			}
			ref := ReplyAddress{ID: reply.MessageID, Connection: 1, Version: 1, Channel: "ch-alerts", Parent: post.MessageID, ThreadRef: reply.ThreadRef}
			out := e.adapter.EditThreadReply(ctx, c, ref, thread)
			if expected.Patch && (out.Kind != delivery.OutcomeOK || out.MessageID != ref.ID) || !expected.Patch && !out.NotSent {
				t.Fatalf("reply edit %+v", out)
			}
			patches := e.bridge.requests("edit")
			wantPatches := 1
			if expected.Patch {
				wantPatches++
			}
			if len(patches) != wantPatches {
				t.Fatalf("edits %+v", patches)
			}
			inputs := []seen{e.bridge.requests("post")[0], patches[0], e.bridge.requests("reply")[0]}
			if expected.Patch {
				inputs = append(inputs, patches[1])
			}
			for index, req := range inputs {
				obj := decode(t, req)
				schema := []string{"MessageInput", "MessageContent", "ThreadReplyInput", "ThreadReplyEditInput"}[index]
				if index < 2 && obj["color"] != "#abcdef" {
					t.Errorf("%s color %v", schema, obj["color"])
				}
				if err := bridgeSchema(t, schema).VisitJSON(obj); err != nil {
					t.Errorf("%s: %v", schema, err)
				}
				body := obj["body"].(string)
				const more = "[1 more firing](" + groupPage + ")"
				if strings.Count(body, more) != 1 {
					t.Fatalf("%s remainder %s", schema, body)
				}
				for _, hidden := range []string{"private-fingerprint", "DiskFull", "private-key", "_profile", "\"order\"", "\"number\"", "\"status_word\""} {
					if strings.Contains(req.Body, hidden) {
						t.Fatalf("%s leaked %q: %s", schema, hidden, req.Body)
					}
				}
				if !strings.Contains(body, "✅") || !strings.Contains(body, "west") || !strings.Contains(body, "finished") || len(buttonsSent(t, obj)) == 0 {
					t.Fatalf("%s content %s", schema, req.Body)
				}
				if index%2 == 0 {
					if obj["notify"] != true || len(obj["mentions"].([]any)) != 1 || !strings.Contains(body, markerScheme) {
						t.Fatalf("Loud %s", req.Body)
					}
				} else if obj["notify"] != nil || obj["mentions"] != nil || strings.Contains(body, markerScheme) {
					t.Fatalf("Quiet %s", req.Body)
				}
				if index == 3 && (req.Path != "/v1/thread-replies/r1" || obj["message_id"] != "m1" || obj["thread_ref"] != "t-m1" || obj["channel_id"] != "ch-alerts") {
					t.Fatalf("address %+v", req)
				}
				l, _ := obj["layout"].(map[string]any)
				visible := []bool{expected.RootLayout, expected.RootLayout, expected.ThreadLayout, expected.PatchLayout}[index]
				if (l != nil) != visible {
					t.Fatalf("layout %s", req.Body)
				}
				if !visible {
					continue
				}
				if index < 2 && (obj["title"] != "Visible" || l["show_number"] != false || l["show_status_word"] != false || len(l) != 3) ||
					index >= 2 && len(l) != 1 {
					t.Fatalf("%s layout %v", schema, l)
				}
				var parts []gen.StructuredBlock
				raw, _ := json.Marshal(l["blocks"])
				if err := json.Unmarshal(raw, &parts); err != nil {
					t.Fatal(err)
				}
				var ids, values []string
				for _, b := range parts {
					ids = append(ids, b.Id)
					values = append(values, b.Fallback)
					if b.Id == "limited" {
						if b.Rows == nil || len(*b.Rows) != 1 || b.FiringCount == nil || *b.FiringCount != 2 ||
							!strings.HasSuffix(b.Fallback, "\n"+more) || b.Links == nil || len(*b.Links) != 1 ||
							(*b.Links)[0].Label != "1 more firing" || (*b.Links)[0].Url != groupPage {
							t.Errorf("%s remainder block %s", schema, raw)
						}
					}
					if b.Id == "alerts" {
						rows := *b.Rows
						if *rows[1].ResolvedEmoji != "✅" || (*(*rows[1].Annotations)[0].Values)[0].Value != "finished" ||
							(*(*(*rows[0].Labels)[0].Values)[0].Links)[0].Url != runbook {
							t.Fatalf("Alert rows %s", raw)
						}
					}
				}
				if !strings.Contains(strings.Join(ids, ","), "one,two,stats,summary,alerts,service,limited") || strings.Join(values, blockBreak) != body {
					t.Fatalf("blocks %s", raw)
				}
			}
		})
	}
}

// A successful Root template and a Storm summary use content directly,
// even when the bridge supports structured blocks.
func TestBridgeProfileEnvelopeColor(t *testing.T) {
	const color = "#AbCdEf"
	style := messageprofiles.StatusStyle{Color: color}
	root := rootMessage(t, messages.ColourFiring)
	root.Heading.HideNumber = true
	root.Body = &messages.Body{Text: "Template body", Markup: messages.MarkupCommonMark}
	for _, m := range []messages.Message{root, stormMessage()} {
		m.StatusStyles = &messageprofiles.Styles{Firing: style, Storm: style}
		for _, blocks := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/blocks=%t", m.Colour, blocks), func(t *testing.T) {
				e := newAdapterEnv(t, profileFlags(blocks, false))
				c := call(groups.Loud, "post")
				post := e.adapter.Publish(t.Context(), c, m)
				if post.Kind != delivery.OutcomeOK {
					t.Fatalf("publish %+v", post)
				}
				if out := e.adapter.Update(t.Context(), c, post.MessageID, m); out.Kind != delivery.OutcomeOK {
					t.Fatalf("edit %+v", out)
				}
				for method, schema := range map[string]string{"post": "MessageInput", "edit": "MessageContent"} {
					req := e.bridge.requests(method)
					if len(req) != 1 {
						t.Fatalf("%s requests %+v", method, req)
					}
					obj := decode(t, req[0])
					if err := bridgeSchema(t, schema).VisitJSON(obj); err != nil || obj["color"] != "#abcdef" ||
						obj["status"] != m.Colour || m.StatusStyle().Color != color {
						t.Errorf("%s: %s, %v", schema, req[0].Body, err)
					}
				}
			})
		}
	}
}

func TestBridgeReplyEditBinding(t *testing.T) {
	e := newAdapterEnv(t, profileFlags(true, true))
	c := call(groups.Loud, "request")
	m := bridgeProfileMessage(t, true)
	ref := ReplyAddress{ID: "r/opaque? #%", Parent: "parent/one", Channel: "ch-alerts", ThreadRef: "original/1", Connection: 1, Version: 1}
	send := func(r ReplyAddress) delivery.Outcome { return e.adapter.EditThreadReply(t.Context(), c, r, m) }
	if out := send(ref); out.Kind != delivery.OutcomeOK {
		t.Fatalf("first edit %+v", out)
	}
	req := e.bridge.requests("edit")[0]
	if req.RawPath != "/v1/thread-replies/"+Segment(ref.ID) || strings.Contains(req.Body, "notify") {
		t.Fatalf("wrong path %+v", req)
	}
	for _, change := range []func(*ReplyAddress){
		func(r *ReplyAddress) { r.Version++ }, func(r *ReplyAddress) { r.Connection++ }, func(r *ReplyAddress) { r.Channel = "other" },
		func(r *ReplyAddress) { r.Age = 48 * time.Hour },
	} {
		next := ref
		change(&next)
		if out := send(next); !out.NotSent {
			t.Fatalf("stale: %+v", out)
		}
	}
	// A different replica changes the row without expiring this cache.
	replace := func(info Info) {
		e.store.mu.Lock()
		defer e.store.mu.Unlock()
		e.store.copies[1] = Stored{Info: info, ReadAt: e.clock.Now()}
	}
	for _, current := range readProfileCorpus(t).Refresh {
		replace(infoOf(t, profileFlags(current.Blocks, current.Edit)))
		before := len(e.bridge.requests("edit"))
		out := send(ref)
		edits := e.bridge.requests("edit")
		if !current.Patch {
			if !out.NotSent || len(edits) != before {
				t.Fatalf("unexpected edit %+v", out)
			}
		} else if out.Kind != delivery.OutcomeOK || len(edits) != before+1 || (decode(t, edits[before])["layout"] != nil) != current.PatchLayout {
			t.Fatalf("wrong projection after refresh %+v", out)
		}
	}
	replace(infoOf(t, profileFlags(true, false)))
	if out := send(ref); !out.NotSent {
		t.Fatalf("lost capability: %+v", out)
	}
	replace(infoOf(t, profileFlags(true, true)))
	c.CheckConnectionHold = func(context.Context) *delivery.Outcome {
		replace(infoOf(t, profileFlags(false, false)))
		return nil
	}
	if out := send(ref); !out.NotSent || len(e.bridge.requests("edit")) != 2 {
		t.Fatalf("lost capability after wait: %+v", out)
	}
	c.CheckConnectionHold = nil
	replace(infoOf(t, profileFlags(false, true)))
	for _, tc := range []struct {
		code          int
		class, reason string
		want          delivery.OutcomeKind
	}{
		{400, "invalid", "", delivery.OutcomeUnknown}, {401, "forbidden", "", delivery.OutcomeFatal},
		{403, "forbidden", "", delivery.OutcomeFatal}, {404, "", "", delivery.OutcomeUnknown},
		{404, "gone", "", delivery.OutcomeGone}, {404, "gone", "edit_window_closed", delivery.OutcomeEditWindowClosed},
		{429, "rate_limited", "", delivery.OutcomeRetryAfter}, {500, "transient", "", delivery.OutcomeTransient},
	} {
		e.bridge.answer("edit", func(w http.ResponseWriter, r *http.Request) {
			if tc.code == 429 {
				w.Header().Set("Retry-After", "10")
			}
			if tc.class == "" {
				http.NotFound(w, r)
				return
			}
			answerJSON(tc.code, problemType, fmt.Sprintf(`{"class":%q,"status":%d,"reason":%q}`, tc.class, tc.code, tc.reason))(w, r)
		})
		if out := send(ref); out.Kind != tc.want {
			t.Fatalf("%+v got %+v", tc, out)
		}
		last := e.bridge.requests("edit")
		if strings.Contains(last[len(last)-1].Body, "\"layout\"") {
			t.Fatal("lost structured_blocks ignored")
		}
	}
	if len(e.bridge.requests("reply"))+len(e.bridge.requests("post")) != 0 {
		t.Fatal("replaced a reply")
	}
}

func TestBridgeProfileDraft(t *testing.T) {
	e := newTesterEnv(t, profileFlags(true, false))
	m := bridgeProfileMessage(t, false)
	m.Blocks[1].Format = "values"
	m.Blocks[1].Items[0].Key = "private-key"
	m.Blocks[2].Items = append(m.Blocks[2].Items, messages.ProfileValue{Key: "size", Count: 3}, messages.ProfileValue{Key: "tail", Values: []string{"yes"}, Remaining: 2})
	m.Blocks[5].Rows[0].Line = "substitute"
	checks := 0
	p := &delivery.ProfileTest{Message: m, Chat: "ch-alerts", ConnectionID: 1, ConnectionVersion: 1, Check: func(context.Context) error {
		checks++
		return nil
	}}
	send := func() ([]delivery.TestStep, error) {
		return e.tester.Test(t.Context(), delivery.TestInput{Destination: testDest, Profile: p})
	}
	steps, err := send()
	if err != nil || len(steps) != 1 || steps[0].Request == nil || checks != 2 {
		t.Fatalf("draft %v %+v", err, steps)
	}
	post := e.bridge.requests("post")[0]
	info := infoOf(t, profileFlags(true, false))
	preview := ProfilePayload(info.Raw, p.Chat, true)(messages.ProfilePreview{Message: m})
	if *steps[0].Request.Body != post.Body || string(preview.Request) != post.Body || strings.Contains(post.Body, "private-key") ||
		strings.Contains(post.Body, "private-fingerprint") || strings.Contains(post.Body, runbook) {
		t.Fatalf("test %s, preview %s", post.Body, preview.Request)
	}
	input := decode(t, post)
	if input["kind"] != "test" || input["notify"] != false || len(input["mentions"].([]any)) != 0 ||
		!strings.HasPrefix(preview.Body, messages.TestMark(m.Language)) {
		t.Fatalf("test envelope %s", post.Body)
	}
	regular := ProfilePayload(info.Raw, p.Chat, false)(messages.ProfilePreview{Message: m})
	if !bytes.Contains(regular.Request, []byte(`"data":"preview"`)) || strings.Contains(regular.Body, messages.TestMark(m.Language)) {
		t.Fatalf("preview %s", regular.Request)
	}
	absent := DeliveryProfileRequest(delivery.Destination{})
	withoutInfo := absent.NativePayload(messages.ProfilePreview{Message: m})
	if absent.BridgeLimit != MinBodyLength || bytes.Contains(withoutInfo.Request, []byte(`"layout"`)) {
		t.Fatal("an absent snapshot must use the Bridge floor without optional features")
	}
	current := DeliveryProfileRequest(delivery.Destination{Connection: new(int64(1)), BridgeInfo: string(info.Raw)})
	if current.BridgeLimit != 4000 || current.NativePayload(messages.ProfilePreview{Message: m}).Body != regular.Body {
		t.Fatal("inconsistent delivery projection")
	}
	p.Chat = "other"
	if _, err := send(); !errors.Is(err, messageprofiles.ErrVersionMismatch) {
		t.Fatalf("changed chat %v", err)
	}
	p.Chat = "ch-alerts"
	checks = 0
	p.Check = func(context.Context) error {
		checks++
		if checks == 2 {
			return messageprofiles.ErrVersionMismatch
		}
		return nil
	}
	if _, err := send(); !errors.Is(err, messageprofiles.ErrVersionMismatch) {
		t.Fatalf("lost authorization %v", err)
	}
	p.Check = func(context.Context) error {
		target := e.targets.byID[1]
		target.Conn.Version++
		e.targets.byID[1] = target
		return nil
	}
	if _, err := send(); !errors.Is(err, messageprofiles.ErrVersionMismatch) || len(e.bridge.requests("post")) != 1 {
		t.Fatalf("crossed generation %v", err)
	}
}

func TestBridgeProfileLimits(t *testing.T) {
	corpus := readProfileCorpus(t)
	info := infoOf(t, profileFlags(true, true))
	target := profileTarget{info: info, channel: "ch-alerts"}
	m := bridgeProfileMessage(t, false)
	for _, item := range corpus.Limits.Title {
		m.Blocks[0].Header.Text = strings.Repeat("界", item.Size)
		_, payload := target.render(m)
		b := messages.MeasureProfile(messages.MarkupCommonMark, 4000, payload)
		if b.Fits != item.Fits || b.TitleLength != item.Size {
			t.Fatalf("title %d: %+v", item.Size, b)
		}
	}
	for _, limit := range corpus.Limits.Body {
		for _, delta := range []int{-1, 0, 1} {
			m := bridgeProfileMessage(t, false)
			m.Blocks = append(m.Blocks[:1], messages.ProfileBlock{Kind: "custom_text", ID: "b", Text: strings.Repeat("界", limit+delta)})
			_, p := target.render(m)
			if b := messages.MeasureProfile(messages.MarkupCommonMark, limit, p); b.Fits != (delta <= 0) || b.Used != limit+delta || b.Limit != limit {
				t.Fatalf("body %d: %+v", limit, b)
			}
		}
	}
	for _, op := range []string{"postMessage", "editMessage", "replyInThread", "editThreadReply"} {
		t.Run(op, func(t *testing.T) {
			c := call(groups.Loud, "pub")
			c.Targets = []mentions.Target{linked("Alice", "u-a", "Alice")}
			const addr = "room/\"❄\\"
			const thread = "t/\"❄\\"
			ref := ReplyAddress{ID: "reply", Channel: addr, Parent: "p/one", ThreadRef: thread}
			target := profileTarget{info: info, call: c, channel: addr, connection: 1, threadRef: thread}
			target.edit = op == "editMessage" || op == "editThreadReply"
			if op == "editThreadReply" {
				target.replyAddress = &ref
			}
			m := bridgeProfileMessage(t, op == "replyInThread" || op == "editThreadReply")
			m.Blocks = append(m.Blocks, messages.ProfileBlock{ID: "unknown", Kind: "future_extension", Text: "escaped & <filtered>"})
			wire, payload := target.render(m)
			var input any
			var blocks []gen.StructuredBlock
			switch op {
			case "postMessage":
				input, blocks = wire.post, *wire.post.Layout.Blocks
			case "editMessage":
				input, blocks = wire.edit, *wire.edit.Layout.Blocks
			case "replyInThread":
				input, blocks = wire.reply, wire.reply.Layout.Blocks
			case "editThreadReply":
				input, blocks = wire.replyEdit, wire.replyEdit.Layout.Blocks
			}
			if len(blocks) == 0 || !bytes.Contains(payload.Request, []byte(`"buttons":[{`)) ||
				(!target.edit && !bytes.Contains(payload.Request, []byte(`"mentions":[{`))) {
				t.Fatalf("incomplete request %s", payload.Request)
			}
			last := &blocks[len(blocks)-1]
			seed := "quoted \" backslash \\ 火"
			last.Text = &seed
			base, err := json.Marshal(messageWire(input))
			if err != nil {
				t.Fatal(err)
			}
			for _, bound := range corpus.Limits.JSON {
				last.Text = new(seed + strings.Repeat("x", bound.Size-len(base)))
				payload.Request, err = json.Marshal(messageWire(input))
				if err != nil {
					t.Fatal(err)
				}
				b := messages.MeasureProfile(messages.MarkupCommonMark, 4000, payload)
				if b.RequestBytes != bound.Size || b.Fits != bound.Fits {
					t.Fatalf("%+v: %+v", bound, b)
				}
				e := newAdapterEnv(t)
				var result Result
				switch op {
				case "postMessage":
					_, result = e.client.PostMessage(t.Context(), outbound.ClassDelivery, "pub", wire.post)
				case "editMessage":
					_, result = e.client.EditMessage(t.Context(), outbound.ClassDelivery, "parent", wire.edit)
				case "replyInThread":
					_, result = e.client.ReplyInThread(t.Context(), outbound.ClassDelivery, "parent", "reply", wire.reply)
				case "editThreadReply":
					_, result = e.client.EditThreadReply(t.Context(), outbound.ClassDelivery, ref.ID, wire.replyEdit)
				}
				seen := e.bridge.seen()
				if result.OK() != bound.Fits || bound.Fits && (len(seen) != 1 || seen[0].Body != string(payload.Request)) ||
					!bound.Fits && (len(seen) != 0 || result.Classification.Class != ClassInvalid) {
					t.Fatalf("%+v: calls %d result %+v", bound, len(seen), result)
				}
			}
		})
	}
}

func TestBridgeLegacyEnvelope(t *testing.T) {
	info := infoOf(t)
	c := content(compactMessage(t, messages.ColourFiring), info, nil)
	if c.Title != "#42 QueueFull" || c.Status != gen.StatusFiring || c.Layout == nil || c.Layout.Number != 42 ||
		c.Layout.Title != "QueueFull" || c.Layout.Status.Word == "" || c.Layout.Blocks != nil {
		t.Fatalf("Compact projection %+v", c)
	}
	old := []byte(`{"number":42,"title":"DiskFull","url":"https://example.org/42"}`)
	var h messages.Heading
	if err := json.Unmarshal(old, &h); err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(h); !bytes.Equal(got, old) {
		t.Fatalf("changed legacy heading %s", got)
	}
	h.HideNumber = true
	m := messages.Message{Kind: messages.KindRoot, Language: "en", Colour: messages.ColourFiring, Heading: &h,
		Body: &messages.Body{Text: "custom body", Markup: messages.MarkupCommonMark}}
	for _, structured := range []bool{true, false} {
		c = content(m, infoOf(t, profileFlags(structured, false)), nil)
		if c.Title != "DiskFull" || c.Status != gen.StatusFiring || (c.Layout != nil) != structured || c.Body != "custom body" ||
			c.Link.Url != h.URL || m.Heading.Number != 42 {
			t.Fatalf("restored hidden number %+v", c)
		}
		raw, err := json.Marshal(messageWire(c))
		if err != nil || bytes.Contains(raw, []byte(`"number"`)) || bytes.Contains(raw, []byte(`"word"`)) || bytes.Contains(raw, []byte("#42")) {
			t.Fatalf("hidden fields on the wire: %s %v", raw, err)
		}
		if structured {
			l := c.Layout
			if l.Blocks == nil || len(*l.Blocks) != 1 || (*l.Blocks)[0].Fallback != c.Body ||
				l.ShowNumber == nil || *l.ShowNumber || l.ShowStatusWord == nil || *l.ShowStatusWord {
				t.Fatalf("wrong projection %s", raw)
			}
			if test := testInput(Target{ChannelID: "ch-alerts"}, m, infoOf(t, profileFlags(true, false))); test.Layout.Notices != nil ||
				strings.Count(test.Body, messages.TestMark("en")) != 1 || (*test.Layout.Blocks)[0].Fallback != test.Body {
				t.Fatalf("duplicate test marker %+v", test)
			}
		}
	}
}

func TestBridgeProfileCommands(t *testing.T) {
	m := bridgeProfileMessage(t, false)
	target := profileTarget{info: infoOf(t, threadOnly("all"), profileFlags(true, false)), edit: true}
	wire, err := target.fit(m)
	if err != nil {
		t.Fatal(err)
	}
	if len(wire.edit.Buttons) != 0 || !strings.HasSuffix(wire.edit.Body, "\n\nReply in the Thread: ack · resolve · snooze 1h") ||
		wire.edit.Layout == nil || wire.edit.Layout.Blocks == nil {
		t.Fatalf("commands %+v", wire.edit)
	}
	blocks := *wire.edit.Layout.Blocks
	last := blocks[len(blocks)-1]
	if last.Kind != "commands" || last.Text == nil || *last.Text != last.Fallback || !strings.HasSuffix(wire.edit.Body, last.Fallback) {
		t.Fatalf("commands block %+v", last)
	}
	m.Buttons = nil
	wire, err = target.fit(m)
	if err != nil || strings.Contains(wire.edit.Body, "Reply in the Thread") {
		t.Fatalf("hidden commands %+v %v", wire.edit, err)
	}
}

func TestBridgeProfileLineMention(t *testing.T) {
	m := bridgeProfileMessage(t, false)
	row := &m.Blocks[5].Rows[0]
	row.Line = templates.MentionToken(templates.Token{Name: templates.MentionGroup, Group: "ops"})
	m.Body = &messages.Body{Text: m.ProfileBody(messages.MarkupCommonMark), Markup: messages.MarkupCommonMark}
	info := infoOf(t, profileFlags(true, false), set("capabilities", "group_mentions", true))
	for _, test := range []bool{true, false} {
		target := profileTarget{info: info, call: call(groups.Loud, "post"), connection: 1, channel: "ch-alerts", test: test}
		wire, err := target.fit(m)
		if err != nil {
			t.Fatal(err)
		}
		in := wire.post
		if !strings.Contains(in.Body, "@\u200bops") || strings.Contains(in.Body, markerScheme) == test ||
			test && len(in.Mentions) != 0 || !test && (len(in.Mentions) != 1 || in.Mentions[0].ExternalId != "ops") {
			t.Fatalf("test=%t: %+v", test, in)
		}
		blocks := *in.Layout.Blocks
		b := blocks[slices.IndexFunc(blocks, func(b gen.StructuredBlock) bool { return b.Kind == "alerts" })]
		line := (*b.Rows)[0]
		if line.Line == nil || *line.Line != "@\u200bops" || line.Labels != nil || line.Annotations != nil || !strings.Contains(b.Fallback, *line.Line) {
			t.Fatalf("wrong visible Line %+v", line)
		}
	}
}

func TestBridgeProfilePlainLine(t *testing.T) {
	m := bridgeProfileMessage(t, false)
	b := &m.Blocks[5]
	const literal = "*literal* _key_ \\"
	b.Rows = []messages.ProfileRow{
		{Line: messages.EscapeCommonMark(literal)},
		{Line: "**" + messages.EscapeCommonMark("x_y") + "**", Resolved: true,
			Links: []messages.ProfileLink{{Name: "log", Href: runbook}}},
	}
	target := profileTarget{info: infoOf(t, profileFlags(true, false)), edit: true}
	alerts := func() gen.StructuredBlock {
		t.Helper()
		wire, err := target.fit(m)
		if err != nil {
			t.Fatal(err)
		}
		var found []gen.StructuredBlock
		for _, block := range *wire.edit.Layout.Blocks {
			if block.Id == b.ID {
				found = append(found, block)
			}
		}
		if len(found) != 1 || strings.Count(wire.edit.Body, found[0].Fallback) != 1 ||
			found[0].Fallback != m.ProfileText(*b, messages.MarkupCommonMark) {
			t.Fatalf("expected one complete Alerts block: %+v", wire.edit)
		}
		return found[0]
	}
	typed := alerts()
	if typed.Rows == nil || len(*typed.Rows) != 2 || !strings.Contains(typed.Fallback, "**x\\_y**") ||
		!strings.Contains(typed.Fallback, "✅") || !strings.Contains(typed.Fallback, runbook) {
		t.Fatalf("missing Line fallback or rows: %+v", typed)
	}
	first, second := (*typed.Rows)[0], (*typed.Rows)[1]
	if first.Line == nil || *first.Line != literal || second.Line == nil || *second.Line != "x_y" ||
		!second.Resolved || second.ResolvedEmoji == nil || *second.ResolvedEmoji != "✅" ||
		second.Links == nil || len(*second.Links) != 1 || (*second.Links)[0].Url != runbook {
		t.Fatalf("typed data = %+v, %+v", first, second)
	}
	for _, raw := range []string{"x_y", "**x_y**"} {
		b.Rows[1].Line = raw
		block := alerts()
		if block.Rows == nil || len(*block.Rows) != 2 || (*block.Rows)[1].Line == nil || *(*block.Rows)[1].Line != "x_y" {
			t.Fatalf("missing literal identifier for %q: %+v", raw, block)
		}
	}
	b.Firing = 2
	if got := alerts(); got.Format != "commonmark" || got.Rows != nil || got.Links != nil || got.FiringCount != nil ||
		!strings.HasSuffix(got.Fallback, "\n1 more firing") {
		t.Fatalf("unlinked remainder must use the complete fallback: %+v", got)
	}
	b.GroupURL = groupPage
	for _, complex := range []string{"[**x\\_y**](https://example.org/log)", "**bold** and *text*", "*literal", "\\q", "one\ntwo"} {
		b.Rows[1].Line = complex
		got := alerts()
		if got.Rows != nil || got.Links != nil || got.Format != "commonmark" || !strings.Contains(got.Fallback, complex) ||
			!strings.HasSuffix(got.Fallback, "\n[1 more firing]("+groupPage+")") ||
			!strings.Contains(got.Fallback, "✅") || !strings.Contains(got.Fallback, runbook) {
			t.Fatalf("incomplete fallback for %q: %+v", complex, got)
		}
	}
}

func TestBridgeProfileInfoFailure(t *testing.T) {
	for _, tc := range []struct {
		status int
		answer http.HandlerFunc
		kind   delivery.OutcomeKind
	}{
		{429, answerJSON(429, problemJSON, `{"class":"rate_limited","scope":"bot"}`, "Retry-After", "7"), delivery.OutcomeRetryAfter},
		{403, answerJSON(403, problemJSON, `{"class":"forbidden","detail":"refused"}`), delivery.OutcomeFatal},
		{404, answerJSON(404, problemJSON, `{"class":"gone"}`), delivery.OutcomeUnknown},
	} {
		for _, after := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/after-hold=%t", tc.status, after), func(t *testing.T) {
				e := newAdapterEnv(t, profileFlags(true, true))
				m := bridgeProfileMessage(t, false)
				c := call(groups.Quiet, "publish")
				if o := e.adapter.Publish(t.Context(), c, m); o.Kind != delivery.OutcomeOK {
					t.Fatalf("initial post %+v", o)
				}
				e.bridge.answer("info", tc.answer)
				if after {
					c.CheckConnectionHold = func(context.Context) *delivery.Outcome {
						e.clock.Advance(DefaultInfoMaxAge)
						return nil
					}
				} else {
					e.clock.Advance(DefaultInfoMaxAge)
				}
				o := e.adapter.Update(t.Context(), c, "m1", m)
				if o.Kind != tc.kind || o.Status != tc.status || !o.NotSent || o.Unanswered ||
					len(e.bridge.requests("info")) != 2 || len(e.bridge.requests("post")) != 1 || len(e.bridge.requests("edit")) != 0 {
					t.Fatalf("refresh %+v, requests %+v", o, e.bridge.seen())
				}
				if tc.status == 429 && (o.RetryAfter != 7*time.Second || o.Scope != delivery.ScopeConnection) {
					t.Fatalf("lost Connection rate limit %+v", o)
				}
			})
		}
	}
}

func TestBridgeInfoGoneAndMessageGone(t *testing.T) {
	gone := answerJSON(404, problemJSON, `{"class":"gone"}`)
	for _, profile := range []bool{false, true} {
		t.Run(fmt.Sprintf("profile=%t", profile), func(t *testing.T) {
			e := newAdapterEnv(t, profileFlags(true, false))
			c := call(groups.Quiet, "reply")
			root := delivery.Root{MessageID: "m1", ThreadAnchorID: "t-1"}
			edit, reply := rootMessage(t, messages.ColourFiring), replyMessage("New alerts")
			if profile {
				edit, reply = bridgeProfileMessage(t, false), bridgeProfileMessage(t, true)
			}

			// No cached info yet. This refusal cannot describe a message.
			e.bridge.answer("info", gone)
			o := e.adapter.Reply(t.Context(), c, root, reply)
			if o.Kind != delivery.OutcomeUnknown || !o.NotSent || o.Unanswered || o.Status != 404 ||
				len(e.bridge.seen()) != 1 || len(e.bridge.requests("info")) != 1 {
				t.Fatalf("missing info %+v, requests %+v", o, e.bridge.seen())
			}

			e.bridge.answer("info", answerJSON(200, "application/json", string(validInfo(t, profileFlags(true, false)))))
			e.bridge.answer("edit", gone)
			e.bridge.answer("reply", gone)
			if o = e.adapter.Update(t.Context(), c, root.MessageID, edit); o.Kind != delivery.OutcomeGone || o.NotSent {
				t.Fatalf("actual edit %+v", o)
			}
			if o = e.adapter.Reply(t.Context(), c, root, reply); o.Kind != delivery.OutcomeGone || o.NotSent {
				t.Fatalf("actual reply %+v", o)
			}
			edits, replies := e.bridge.requests("edit"), e.bridge.requests("reply")
			if len(edits) != 1 || edits[0].Path != "/v1/messages/m1" || len(replies) != 1 ||
				replies[0].Path != "/v1/messages/m1/thread-replies" || decode(t, replies[0])["thread_ref"] != "t-1" ||
				len(e.bridge.requests("post")) != 0 {
				t.Fatalf("unexpected message requests %+v", e.bridge.seen())
			}
		})
	}
}

func TestBridgeProfileButtonLimits(t *testing.T) {
	// Negotiation requires at least two buttons. A historical cached
	// value of one still has to yield the same selection on every path.
	for _, limit := range []int{0, 1, 2} {
		raw := validInfo(t, func(v map[string]any) {
			if limit == 0 {
				delete(at(v, "capabilities"), "buttons")
				return
			}
			at(v, "capabilities.buttons")["max_per_message"] = limit
		})
		if _, err := ParseInfo(raw); (err != nil) != (limit == 1) {
			t.Fatalf("unexpected negotiated limit %d: %v", limit, err)
		}
		i, err := DecodeInfo(raw)
		if err != nil {
			t.Fatal(err)
		}
		m := bridgeProfileMessage(t, false)
		p := messages.ProfilePreview{Message: m, Sections: []messages.ProfileSection{
			{Status: "rendered", Block: messages.ProfileBlock{Kind: "buttons", Buttons: &messages.ButtonBlock{}}},
		}}
		ProfilePreviewButtons(raw, &p)
		section := p.Sections[0]
		items := section.Block.Buttons.Items
		if len(items) != limit || limit == 0 && (section.Status != "empty" || section.Output != "") {
			t.Fatalf("limit %d: %+v", limit, section)
		}
		for _, target := range []profileTarget{{info: i}, {info: i, edit: true}, {info: i, test: true}} {
			wire, err := target.fit(m)
			if err != nil {
				t.Fatal(err)
			}
			sent, body := wire.post.Buttons, wire.post.Body
			if target.edit {
				sent, body = wire.edit.Buttons, wire.edit.Body
			}
			preview := ProfilePayload(raw, "room", target.test)(p)
			if len(sent) != limit || body != preview.Body || strings.Contains(body, "snooze 1h") != (limit == 0) {
				t.Fatalf("limit %d: buttons %+v, body %q, preview %q", limit, sent, body, preview.Body)
			}
			for n, b := range sent {
				if items[n].Label != b.Label || items[n].Command != m.Buttons[n].Command || !strings.Contains(section.Output, messages.EscapeCommonMark(b.Label)) {
					t.Fatalf("wrong controls %+v, %+v", section, sent)
				}
			}
		}

		reminder := replyMessage("Reminder")
		reminder.Buttons = []messages.Button{{Label: "Still on it", Command: "still_on_it", ActionID: "a1"}, {Label: "Unack", Command: "unacknowledge", ActionID: "a2"}}
		messages.StructureThread(&reminder, messages.EventReminder)
		p = messages.ProfilePreview{Message: reminder, ThreadEvent: &messages.ThreadPresentation{Buttons: reminder.Blocks[0].Buttons}}
		ProfilePreviewButtons(raw, &p)
		reply, err := (profileTarget{info: i, reply: true}).fit(reminder)
		if err != nil || len(reply.reply.Buttons) != limit || len(p.ThreadEvent.Buttons.Items) != limit {
			t.Fatalf("Reminder limit %d: %+v, %+v, %v", limit, p.ThreadEvent.Buttons, reply.reply, err)
		}
		for n, b := range reply.reply.Buttons {
			if p.ThreadEvent.Buttons.Items[n].Label != b.Label || b.Data != reminder.Buttons[n].ActionID {
				t.Fatalf("Reminder limit %d: %+v, %+v", limit, p.ThreadEvent.Buttons, reply.reply.Buttons)
			}
		}
	}
}

func TestBridgeProfileFinalReplyBudget(t *testing.T) {
	for _, blocks := range []bool{false, true} {
		target := profileTarget{info: infoOf(t, profileFlags(blocks, false), set("limits", "max_body_length", 500)),
			reply: true, threadRef: "thread/1", call: call(groups.Quiet, "final")}
		m := messages.FinalEdit(bridgeProfileMessage(t, false), groupPage)
		m.Blocks = []messages.ProfileBlock{m.Blocks[0], {ID: "text", Kind: "custom_text", Text: "x"}}
		base, payload := target.render(m)
		if base.reply.ThreadRef.GetOrEmpty() != target.threadRef || !strings.Contains(payload.Body, "[Visible]("+groupPage+")") ||
			strings.Count(payload.Body, "Visible") != 1 || strings.Count(payload.Body, "No longer updated here") != 1 ||
			(base.reply.Layout != nil) != blocks || payload.Title != "" || base.reply.Notify || len(base.reply.Mentions)+len(base.reply.Buttons) != 0 {
			t.Fatalf("final reply %+v", base.reply)
		}
		if raw, err := json.Marshal(base.reply); err != nil || !bytes.Equal(raw, payload.Request) {
			t.Fatalf("measured a different operation: %v %s", err, payload.Request)
		}
		used := messages.MeasureProfile(messages.MarkupCommonMark, 500, payload).Used
		for _, delta := range []int{-1, 0, 1} {
			m.Blocks[1].Text = strings.Repeat("界", 501-used+delta)
			wire, err := target.fit(m)
			if (err == nil) != (delta <= 0) || err == nil && utf8.RuneCountInString(wire.reply.Body) != 500+delta {
				t.Fatalf("blocks=%t delta=%d: %+v %v", blocks, delta, wire.reply, err)
			}
		}
	}
}

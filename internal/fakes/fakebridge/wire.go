// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package fakebridge

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/muster-io/muster/api"
	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/messages"
)

// The embedded spec is the only source. No file or network references
// are allowed. Resolve and check its schema names once on the first call.
var messageSchemas = sync.OnceValues(func() (openapi3.Schemas, error) {
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = false
	doc, err := loader.LoadFromData(api.BridgeSpec())
	if err != nil {
		return nil, fmt.Errorf("load the embedded Bridge protocol: %w", err)
	}
	for _, name := range []string{"MessageInput", "MessageContent", "ThreadReplyInput", "ThreadReplyEditInput", "ChannelLayout", "ThreadLayout"} {
		ref := doc.Components.Schemas[name]
		if ref == nil || ref.Value == nil {
			return nil, fmt.Errorf("missing %s in the embedded Bridge protocol", name)
		}
	}
	return doc.Components.Schemas, nil
})

// Validate the required envelope in isolation. In particular, a missing
// false boolean cannot become valid when decoded into a Go zero value.
func (f *Fake) decodeMessage(w http.ResponseWriter, r *http.Request, name string, dst any) error {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, messages.BridgeRequestBytes))
	if err != nil {
		return err
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		return errors.New("the message body must be a JSON object")
	}
	layout := fields["layout"]
	delete(fields, "layout")
	schemas, err := messageSchemas()
	if err != nil {
		return err
	}
	if err := schemas[name].Value.VisitJSON(fields); err != nil {
		// Schema errors can contain the full request and schema. Identify
		// the invalid field without echoing unvalidated values or keys.
		mentions, _ := fields["mentions"].([]any)
		for _, item := range mentions {
			entry, _ := item.(map[string]any)
			if kind, ok := entry["kind"].(string); ok && !gen.MentionKind(kind).Valid() {
				return errMentionKind
			}
		}
		return fmt.Errorf("invalid %s envelope: a field is missing or invalid", name)
	}
	isThread := name == "ThreadReplyInput" || name == "ThreadReplyEditInput"
	if name == "ThreadReplyEditInput" && strings.Contains(fields["body"].(string), "](muster-mention:") {
		return errors.New("a Thread reply edit cannot mention anyone")
	}
	// Keep the fake's strict check of unknown envelope fields, including
	// notify or Mentions accidentally added to a Quiet edit. Block kinds
	// and their future attributes remain open.
	data, err = json.Marshal(fields)
	if err != nil {
		return err
	}
	if err := jsonv2.Unmarshal(data, dst, json.DefaultOptionsV1(), jsonv2.MatchCaseInsensitiveNames(false), jsonv2.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("invalid %s envelope: unexpected or invalid field", name)
	}
	if layout != nil {
		f.mu.Lock()
		flag := f.config.Capabilities.StructuredBlocks
		f.mu.Unlock()
		if flag != nil && *flag {
			if usableLayout(schemas, layout, isThread) {
				fields["layout"] = layout
			}
		} else if !isThread {
			// The sender may still have the previous capabilities cached.
			// Ignore the complete optional projection, including a damaged
			// one. A plain Compact layout still has its strict order check.
			obj, ok := layout.(map[string]any)
			_, blocks := obj["blocks"]
			_, number := obj["show_number"]
			_, word := obj["show_status_word"]
			if ok && !blocks && !number && !word {
				fields["layout"] = layout
			}
		}
	}
	if fields["layout"] == nil {
		return nil
	}
	data, err = json.Marshal(map[string]any{"layout": layout})
	if err != nil {
		return err
	}
	if err := jsonv2.Unmarshal(data, dst, json.DefaultOptionsV1(), jsonv2.MatchCaseInsensitiveNames(false)); err != nil {
		return errors.New("invalid message layout")
	}
	return nil
}

func usableLayout(schemas openapi3.Schemas, value any, thread bool) bool {
	name := "ChannelLayout"
	if thread {
		name = "ThreadLayout"
	}
	if schemas[name].Value.VisitJSON(value) != nil {
		return false
	}
	fields := value.(map[string]any)
	if status, ok := fields["status"].(map[string]any); ok && status["word"] == "" {
		return false
	}
	if fields["blocks"] == nil {
		return !thread
	}
	var layout gen.ThreadLayout
	raw, err := json.Marshal(value)
	if err != nil || json.Unmarshal(raw, &layout) != nil {
		return false
	}
	seen := map[string]bool{}
	for _, b := range layout.Blocks {
		if seen[b.Id] || strings.TrimSpace(b.Fallback) == "" {
			return false
		}
		seen[b.Id] = true
		if b.Rows != nil {
			for _, row := range *b.Rows {
				if row.Resolved && (row.ResolvedEmoji == nil || strings.TrimSpace(*row.ResolvedEmoji) == "") {
					return false
				}
			}
		}
	}
	return true
}

// The Go model is also used for legacy Compact layouts. Keep the exact
// blocks-only alternative when listing a post or edit to the test harness.
func (m Message) MarshalJSON() ([]byte, error) {
	type listed Message
	envelope := any(m.Envelope)
	if l := m.Envelope.Layout; onlyBlocks(l) {
		envelope = struct {
			gen.MessageInput
			Layout gen.StructuredRootLayout `json:"layout"`
		}{m.Envelope, structuredRoot(l)}
	}
	edits := make([]any, 0, len(m.Edits))
	for _, in := range m.Edits {
		if l := in.Layout; onlyBlocks(l) {
			edits = append(edits, struct {
				gen.MessageContent
				Layout gen.StructuredRootLayout `json:"layout"`
			}{in, structuredRoot(l)})
		} else {
			edits = append(edits, in)
		}
	}
	return json.Marshal(struct {
		listed
		Envelope any   `json:"envelope"`
		Edits    []any `json:"edits"`
	}{listed(m), envelope, edits})
}

func onlyBlocks(l *gen.Layout) bool {
	return l != nil && l.Blocks != nil && l.Status.Key == "" && l.ShowNumber != nil && l.ShowStatusWord != nil
}

func structuredRoot(l *gen.Layout) gen.StructuredRootLayout {
	return gen.StructuredRootLayout{Blocks: *l.Blocks, ShowNumber: *l.ShowNumber, ShowStatusWord: *l.ShowStatusWord}
}

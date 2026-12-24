// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"context"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
)

// Use native Mattermost posts with two different amounts of space left
// after the address-specific envelope. Both consume one Markdown render.
func TestIntegrationProfileProjection(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		l.attach(t, l.dests...)
		narrow, wide := l.dests[0], l.dests[1]
		l.exec(t, `UPDATE destinations SET buttons='[]' WHERE id=$1`, narrow)
		optional := map[string]any{"text": "optional", "priority": "low"}
		blocks := []messageprofiles.Block{{ID: "h", Kind: "heading"}, {ID: "m", Kind: "custom_text", Settings: optional},
			{ID: "v", Kind: "custom_text", Settings: map[string]any{"text": "essential", "priority": "high"}}, {ID: "b", Kind: "buttons"}}
		l.renderer.SetPinnedPresentations(func(context.Context, messages.DBTX, int64) (*messages.Presentation, error) {
			return &messages.Presentation{TimeZone: "UTC", Language: "en", Channels: map[string]messageprofiles.Channel{"mattermost": {Blocks: blocks}}}, nil
		})
		reserve := mattermost.LengthLimit - 10
		target := func(d delivery.Destination) messages.ProfileRequest {
			native := mattermost.ProfilePayload("test", "https://example.org", d.PublicID, false)
			return messages.ProfileRequest{NativePayload: func(p messages.ProfilePreview) messages.ProfilePayload {
				out := native(p)
				if d.ID == narrow {
					out.Body = strings.Repeat("x", reserve) + out.Body
				}
				return out
			}}
		}
		l.svc = delivery.New(delivery.Config{OrgID: l.orgID, Store: delivery.NewStore(l.d.Pool, l.d.Pool), Business: l.business, Log: l.logger, Renderer: delivery.MessageRenderer{Renderer: l.renderer}, ProfileTarget: target})
		l.groups.SetRerender(l.svc.Enqueue)
		l.fire(t, "profile", "Projection/a")
		l.round(t, l.a)
		read := func(dest int64) (int64, messages.Message) {
			t.Helper()
			var version int64
			var payload []byte
			if err := l.d.Pool.QueryRow(t.Context(), `SELECT desired_version,desired_payload FROM deliveries WHERE org_id=$1 AND destination_id=$2`, l.orgID, dest).Scan(&version, &payload); err != nil {
				t.Fatal(err)
			}
			m, err := messages.ReadStoredMessage(payload)
			if err != nil || !m.HasProfile() {
				t.Fatalf("stored profile %v %s", err, payload)
			}
			return version, m
		}
		v, a := read(narrow)
		w, b := read(wide)
		if len(a.Buttons) != 0 || len(b.Buttons) == 0 || a.Body.Text != "essential" || b.Body.Text != "optional\nessential" {
			t.Fatalf("targets %+v %+v", a, b)
		}
		updates := l.updates()
		l.rec.Reset()
		// Only the private reset of the narrow target changes. A retry with
		// more room must use the new version of the optional text.
		optional["text"] = "revised"
		l.rerender(t, updates, narrow, `[]`)
		after, stored := read(narrow)
		if after != v || l.marked(t, narrow) != 0 {
			t.Fatal("private refresh scheduled an edit")
		}
		resumed, _, err := messages.FinalEdit(messages.ReleasedNote(stored, nil), "https://example.org/group").ProjectProfile(target(delivery.Destination{ID: wide}))
		if err != nil || len(resumed.Buttons) != 0 || !strings.Contains(resumed.Body.Text, "revised") || len(resumed.Notices) != 2 {
			t.Fatalf("restart %+v %v", resumed, err)
		}
		l.round(t, l.b)
		if l.rec.Count(deliverytest.MethodUpdate) != 1 {
			t.Fatalf("only the wide target should change: %+v", l.rec.Calls())
		}
		if next, _ := read(wide); next != w+1 {
			t.Fatal("wide target missed its change")
		}
		l.rec.Reset()
		// Same source, same buttons, different actual budget. Only the
		// narrow target now has a different visible message.
		reserve = 0
		l.rerender(t, updates, narrow, `[]`)
		l.round(t, l.a)
		if after, m := read(narrow); after != v+1 || !strings.Contains(m.Body.Text, "revised") || l.rec.Count(deliverytest.MethodUpdate) != 1 {
			t.Fatalf("one changed budget: %+v %d", m, after)
		}
	})
}

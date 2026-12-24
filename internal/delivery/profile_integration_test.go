// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/mentions"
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

// An Account link replacement goes through the normal open_group_updates
// worker. Both stored messages learn the new name for retries, but only
// the post whose native Service item changed is edited.
func TestIntegrationProfileAccountLinks(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		f := setupFooterLive(t, s)
		f.fresh(t, 1000, 1)
		f.attach(t, f.dests...)
		a, b := f.dests[0], f.dests[1]
		other := f.count(t, `INSERT INTO connections (org_id,public_id,type,name,mattermost_server_url,
   bot_token_ciphertext,bot_token_key_id,bot_token_updated_at,limiter_limit,limiter_per_seconds,created_at,updated_at)
   VALUES ($1,'CNAAAAAAAAAAB2','mattermost','second','https://mm-b.example.org','\x00','k1',$2,1000,1,$2,$2)
   RETURNING id`, f.orgID, t0)
		f.exec(t, `UPDATE destinations SET connection_id=$1 WHERE org_id=$2 AND id=$3`, other, f.orgID, b)
		f.exec(t, `INSERT INTO account_links (org_id,public_id,user_id,messenger,connection_id,external_id,username,created_at)
   VALUES ($1,'AKAAAAAAAAAAB2',$2,'mattermost',$3,'mm-b','alice_b',$4)`, f.orgID, f.aliceID, other, t0)
		f.linkMattermost(t, "alice_a")
		updates := f.updates()
		run := func() {
			t.Helper()
			if _, err := updates.Round(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		run()
		blocks := []messageprofiles.Block{{ID: "h", Kind: "heading"}, {ID: "service", Kind: "service"}}
		f.renderer.SetPinnedPresentations(func(context.Context, messages.DBTX, int64) (*messages.Presentation, error) {
			return &messages.Presentation{Language: "en", TimeZone: "UTC", Channels: map[string]messageprofiles.Channel{"mattermost": {Blocks: blocks}}}, nil
		})
		target := func(d delivery.Destination) messages.ProfileRequest {
			return messages.ProfileRequest{NativePayload: mattermost.DeliveryProfilePayload("test", "https://example.org", mentions.IdentitySpace(d.Type, d.Connection))}
		}
		f.svc = delivery.New(delivery.Config{OrgID: f.orgID, Store: delivery.NewStore(f.d.Pool, f.d.Pool), Business: f.business, Log: f.logger, Renderer: delivery.MessageRenderer{Renderer: f.renderer}, ProfileTarget: target})
		f.groups.SetRerender(f.svc.Enqueue)
		f.fire(t, "profile", "ProfileOwner/a")
		if _, err := f.groups.Acknowledge(t.Context(), f.snooze, f.group(t, "ProfileOwner")); err != nil {
			t.Fatal(err)
		}
		f.round(t, f.a)
		check := func(method string, want map[int64]string) {
			t.Helper()
			calls := f.rec.Calls()
			if len(calls) != len(want) {
				t.Fatalf("got %s, want %v", methods(calls), want)
			}
			for _, c := range calls {
				handle := want[c.Destination.ID]
				body := target(c.Destination).NativePayload(messages.ProfilePreview{Message: c.Message}).Body
				if handle == "" || c.Method != method || !c.Message.HasProfile() || !strings.Contains(body, handle) || method == deliverytest.MethodUpdate && c.Loudness != groups.Quiet {
					t.Fatalf("%s %d: %s, want %s %s", c.Method, c.Destination.ID, body, method, handle)
				}
				delete(want, c.Destination.ID)
			}
			f.rec.Reset()
		}
		check(deliverytest.MethodPublish, map[int64]string{a: "@alice_a", b: "@alice_b"})
		stable := func() int64 {
			return f.count(t, `SELECT desired_version FROM deliveries WHERE org_id=$1 AND destination_id=$2`, f.orgID, b)
		}
		before := stable()
		f.linkMattermost(t, "alice_new")
		run()
		f.round(t, f.worker("after-restart"))
		check(deliverytest.MethodUpdate, map[int64]string{a: "@alice_new"})
		var payload []byte
		if err := f.d.Pool.QueryRow(t.Context(), `SELECT desired_payload FROM deliveries WHERE org_id=$1 AND destination_id=$2`, f.orgID, b).Scan(&payload); err != nil {
			t.Fatal(err)
		}
		m, err := messages.ReadStoredMessage(payload)
		if err != nil || stable() != before || m.FooterUsers[mentions.IdentitySpace(delivery.TypeMattermost, &f.conn)].Username != "alice_new" {
			t.Fatalf("unrelated post lost retry data or scheduled an edit: %v %+v", err, m.FooterUsers)
		}
	})
}

// The negotiated Bridge copy is part of the target. A worker can repeat
// the projection from JSONB after a capability change, even with no source.
func TestIntegrationBridgeProfileProjection(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		conn, dest := l.bridgeDestination(t)
		l.attach(t, dest)
		l.a.Adapters[delivery.TypeBridge] = windowed(l.rec)
		l.b.Adapters[delivery.TypeBridge] = windowed(l.rec)
		const small = `{"capabilities":{},"limits":{"max_body_length":500}}`
		const big = `{"capabilities":{"structured_blocks":true},"limits":{"max_body_length":1000}}`
		save := func(info string) {
			l.exec(t, `UPDATE connections SET bridge_info=$1::jsonb,bridge_info_read_at=$2 WHERE org_id=$3 AND id=$4`, info, t0, l.orgID, conn)
		}
		save(small)
		low := map[string]any{"priority": "low", "text": strings.Repeat("界", 510)}
		blocks := []messageprofiles.Block{{ID: "h", Kind: "heading"}, {ID: "details", Kind: "custom_text", Settings: low},
			{ID: "keep", Kind: "custom_text", Settings: map[string]any{"text": "keep", "priority": "high"}}, {ID: "actions", Kind: "buttons"}}
		l.renderer.SetPinnedPresentations(func(context.Context, messages.DBTX, int64) (*messages.Presentation, error) {
			return &messages.Presentation{TimeZone: "UTC", Language: "en", Channels: map[string]messageprofiles.Channel{"bridge": {Blocks: blocks}}}, nil
		})
		l.svc = delivery.New(delivery.Config{OrgID: l.orgID, Store: delivery.NewStore(l.d.Pool, l.d.Pool), Business: l.business, Log: l.logger,
			Renderer: delivery.MessageRenderer{Renderer: l.renderer}, ProfileTarget: bridge.DeliveryProfileRequest})
		l.groups.SetRerender(l.svc.Enqueue)
		l.rec.Script(deliverytest.MethodPublish, publishedAs("m1", "t-1"))
		l.fire(t, "bridge", "Projection/a")
		l.round(t, l.a)
		read := func() (int64, messages.Message) {
			t.Helper()
			var version int64
			var raw []byte
			if err := l.d.Pool.QueryRow(t.Context(), `SELECT desired_version, desired_payload FROM deliveries WHERE org_id=$1 AND destination_id=$2`, l.orgID, dest).Scan(&version, &raw); err != nil {
				t.Fatal(err)
			}
			m, err := messages.ReadStoredMessage(raw)
			if err != nil || !m.HasProfile() {
				t.Fatalf("%s: %v", raw, err)
			}
			return version, m
		}
		first, m := read()
		if m.Body == nil || m.Body.Text != "keep" {
			t.Fatalf("small %+v", m)
		}
		l.rec.Reset()
		updates := l.updates()
		low["text"] = strings.Repeat("林", 510)
		l.rerender(t, updates, dest, `[]`)
		version, saved := read()
		if version != first || l.marked(t, dest) != 0 {
			t.Fatal("private data caused an edit")
		}
		next := bridge.DeliveryProfileRequest(delivery.Destination{Connection: &conn, BridgeInfo: big})
		wide, _, err := saved.ProjectProfile(next)
		if err != nil || !strings.Contains(wide.Body.Text, "林") || strings.Contains(wide.Body.Text, "界") {
			t.Fatalf("restart %v %+v", err, wide)
		}
		save(big)
		l.rerender(t, updates, dest, `[]`)
		l.round(t, l.b)
		version, m = read()
		if version != first+1 || l.rec.Count(deliverytest.MethodUpdate) != 1 || !strings.Contains(m.Body.Text, "林") {
			t.Fatalf("changed budget %d %+v", version, m)
		}

		// Discard the original workers. The final reply must still have
		// its Root plan from JSONB and the original Thread reference.
		l.rec.Reset()
		l.business.Advance(11 * time.Minute)
		var route string
		if err := l.d.Pool.QueryRow(t.Context(), `SELECT public_id FROM routes WHERE org_id=$1 AND id=$2`, l.orgID, l.routeID).Scan(&route); err != nil {
			t.Fatal(err)
		}
		if _, err := l.setDestinations(t, route); err != nil {
			t.Fatal(err)
		}
		restarted := l.worker("after-window")
		restarted.Adapters[delivery.TypeBridge] = windowed(l.rec)
		l.round(t, restarted)
		calls := l.rec.Calls()
		if len(calls) != 1 || calls[0].Method != deliverytest.MethodReply || calls[0].Loudness != groups.Quiet ||
			calls[0].Root.MessageID != "m1" || calls[0].Root.ThreadAnchorID != "t-1" ||
			calls[0].Message.Kind != messages.KindRoot || !calls[0].Message.HasProfile() ||
			!strings.Contains(strings.Join(calls[0].Message.Notices, " "), "No longer updated here") {
			t.Fatalf("final reply after restart %+v", calls)
		}
	})
}

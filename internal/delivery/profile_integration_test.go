// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/ingest"
	keydb "github.com/muster-io/muster/internal/keyring/dbgen"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/templates"
	"github.com/muster-io/muster/internal/webhooks"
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

func profileBridgeDestination(t *testing.T, l *live) int64 {
	t.Helper()
	conn, dest := l.bridgeDestination(t)
	l.attach(t, dest)
	l.exec(t, `UPDATE connections SET bridge_info='{"capabilities":{"structured_blocks":true},"limits":{"max_body_length":4000}}',
		bridge_info_read_at=$1 WHERE org_id=$2 AND id=$3`, l.business.Now(), l.orgID, conn)
	l.renderer.SetPinnedPresentations(func(ctx context.Context, tx messages.DBTX, id int64) (*messages.Presentation, error) {
		pin, _, err := groups.ReadPresentation(ctx, tx, l.orgID, id)
		return pin, err
	})
	l.groups = groups.New(groups.Config{OrgID: l.orgID, Store: groups.NewStore(l.d.Pool), Business: l.business, Real: l.real,
		Log: l.logger, Audit: audit.NewWriter(l.logger, l.business), CapturePresentations: true})
	l.sink = ingest.Chain(routing.NewRouter(l.orgID), l.groups)
	l.svc = delivery.New(delivery.Config{OrgID: l.orgID, Store: delivery.NewStore(l.d.Pool, l.d.Pool), Business: l.business,
		Log: l.logger, Renderer: delivery.MessageRenderer{Renderer: l.renderer}, ProfileTarget: func(d delivery.Destination) messages.ProfileRequest {
			if d.Type == delivery.TypeMattermost {
				return messages.ProfileRequest{NativePayload: mattermost.DeliveryProfilePayload("test", "https://example.org",
					mentions.IdentitySpace(d.Type, d.Connection))}
			}
			return bridge.DeliveryProfileRequest(d)
		}})
	l.groups.SetRerender(l.svc.Enqueue)
	return conn
}

// The worker learns the Bridge's capabilities after claiming the first
// Publication. A concurrent command commits while the Publication is in flight.
func TestIntegrationBridgeProfilePublication(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		t.Run("cold", func(t *testing.T) { profilePublication(t, s, false) })
		t.Run("concurrent acknowledgement", func(t *testing.T) { profilePublication(t, s, true) })
		t.Run("visible buttons", func(t *testing.T) { profilePublicationButtons(t, s, true) })
		t.Run("hidden buttons", func(t *testing.T) { profilePublicationButtons(t, s, false) })
	})
}

// Mattermost already marked the first Publication. No later dispatcher
// render can repair the Bridge's POST after a concurrent payload refresh.
func profilePublicationButtons(t *testing.T, s dbtest.Server, visible bool) {
	t.Helper()
	ctx, l := t.Context(), newProfileQueue(t, s)
	conn := profileBridgeDestination(t, l)
	l.attach(t, l.dests[0])
	l.exec(t, `UPDATE connections SET bridge_info=NULL, bridge_info_read_at=NULL WHERE org_id=$1 AND id=$2`, l.orgID, conn)
	finishProfileBackfill(t, l)
	if active, err := l.groups.ActivatePresentations(ctx, "r1"); err != nil || !active {
		t.Fatalf("activation: %v %v", active, err)
	}
	l.a.Published = l.groups.MarkPublished
	l.fire(t, "buttons", "Buttons/a")
	l.round(t, l.a)
	if l.count(t, `SELECT count(*) FROM deliveries d JOIN alert_groups g ON g.org_id=d.org_id AND g.id=d.alert_group_id
		WHERE d.org_id=$1 AND d.destination_id=$2 AND d.publications=1 AND g.first_published_at IS NOT NULL`,
		l.orgID, l.dests[0]) != 1 {
		t.Fatalf("missing Mattermost Publication: %s", l.log)
	}
	f, targets := profileWindowBridge(t, l.a, conn)
	wantEdits := 1
	if !visible {
		wantEdits = 0
		config := f.Config()
		config.Capabilities.Buttons, config.Capabilities.ThreadMessages = nil, nil
		config.Capabilities.StructuredBlocks = new(true)
		if err := f.SetConfig(config); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.setDestinations(t, routePublicIDOf(t, l), "DSAAAAAAAAAAA1", "DSAAAAAAAAAAB1"); err != nil {
		t.Fatal(err)
	}
	var dest int64
	var original, hash []byte
	if err := l.d.Pool.QueryRow(ctx, `SELECT d.destination_id, d.desired_payload, d.desired_hash FROM deliveries d
		JOIN destinations ds ON ds.org_id=d.org_id AND ds.id=d.destination_id
		WHERE d.org_id=$1 AND ds.connection_id=$2 AND d.desired_version=1`, l.orgID, conn).Scan(&dest, &original, &hash); err != nil {
		t.Fatal(err)
	}
	setButtons := func(ctx context.Context) error {
		if err := db.Write(ctx, l.d.Pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE destinations SET buttons='[{"button":"acknowledge"}]'
				WHERE org_id=$1 AND id=$2`, l.orgID, dest); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO open_group_updates (org_id, kind, destination_id, requested_at)
				VALUES ($1,'destination_buttons',$2,$3)`, l.orgID, dest, l.business.Now())
			return err
		}); err != nil {
			return err
		}
		_, err := l.updates().Round(ctx)
		return err
	}
	targets.save = func(ctx context.Context, next bridge.Stored) error {
		if err := setButtons(ctx); err != nil {
			return err
		}
		var refreshed []byte
		if err := l.d.Pool.QueryRow(ctx, `SELECT desired_payload FROM deliveries WHERE org_id=$1 AND destination_id=$2
			AND lease_owner='r1' AND desired_version=1 AND desired_hash=$3`, l.orgID, dest, hash).Scan(&refreshed); err != nil {
			return err
		}
		m, err := messages.ReadStoredMessage(refreshed)
		if err != nil || bytes.Equal(refreshed, original) || len(m.Buttons) != 1 || m.Buttons[0].Command != buttons.CommandAcknowledge {
			t.Errorf("expected a refreshed plan with Acknowledge only: %+v, %v", m.Buttons, err)
		}
		_, err = l.d.Pool.Exec(ctx, `UPDATE connections SET bridge_info=$1, bridge_info_read_at=$2
			WHERE org_id=$3 AND id=$4`, next.Info.Raw, next.ReadAt, l.orgID, conn)
		return err
	}
	l.round(t, l.a)
	l.round(t, l.a)
	posts := f.Messages()
	if len(posts) != 1 || posts[0].Envelope.Notify || len(posts[0].Edits) != wantEdits || len(f.Requests()) != 2+wantEdits ||
		l.count(t, `SELECT count(*) FROM deliveries WHERE org_id=$1 AND destination_id=$2 AND state='delivered'
			AND publications=1 AND desired_hash=actual_hash AND desired_version=actual_version AND desired_version=$3`,
			l.orgID, dest, 1+wantEdits) != 1 {
		t.Fatalf("unexpected Bridge delivery: %+v, %s", f.Requests(), l.log)
	}
	first := posts[0].Envelope.Buttons
	if visible {
		edit := posts[0].Edits[0]
		if len(first) < 2 || first[0].Label != "Ack" || len(edit.Buttons) != 1 || edit.Buttons[0] != first[0] {
			t.Fatalf("buttons after refresh: %+v -> %+v", first, edit.Buttons)
		}
	} else if len(first) != 0 {
		t.Fatalf("unexpected buttons: %+v", first)
	}
	f.ResetRequests()
	if err := setButtons(ctx); err != nil {
		t.Fatal(err)
	}
	l.round(t, l.a)
	if len(f.Requests()) != 0 || l.count(t, `SELECT count(*) FROM open_group_updates WHERE org_id=$1 AND destination_id=$2`,
		l.orgID, dest) != 0 {
		t.Fatalf("repeat render: %+v, %s", f.Requests(), l.log)
	}
}

func profilePublication(t *testing.T, s dbtest.Server, ack bool) {
	t.Helper()
	ctx, l := t.Context(), newProfileQueue(t, s)
	conn := profileBridgeDestination(t, l)
	l.exec(t, `UPDATE connections SET bridge_info=NULL, bridge_info_read_at=NULL WHERE org_id=$1 AND id=$2`, l.orgID, conn)
	finishProfileBackfill(t, l)
	if active, err := l.groups.ActivatePresentations(ctx, "r1"); err != nil || !active {
		t.Fatalf("activation: %v %v", active, err)
	}
	f, targets := profileWindowBridge(t, l.a, conn)
	l.fire(t, "cold", "Cold/a")
	group := l.group(t, "Cold")
	var original, acknowledged []byte
	if err := l.d.Pool.QueryRow(ctx, `SELECT desired_hash FROM deliveries WHERE org_id=$1
		AND desired_version=1 AND desired_payload ? '_profile'`, l.orgID).Scan(&original); err != nil {
		t.Fatal(err)
	}
	targets.save = func(ctx context.Context, next bridge.Stored) error {
		if _, err := l.d.Pool.Exec(ctx, `UPDATE connections SET bridge_info=$1, bridge_info_read_at=$2
			WHERE org_id=$3 AND id=$4`, next.Info.Raw, next.ReadAt, l.orgID, conn); err != nil {
			return err
		}
		if ack && acknowledged == nil {
			if _, err := l.groups.Acknowledge(ctx, l.alice, group); err != nil {
				return err
			}
			return l.d.Pool.QueryRow(ctx, `SELECT desired_hash FROM deliveries WHERE org_id=$1
				AND desired_version=2 AND lease_owner='r1'`, l.orgID).Scan(&acknowledged)
		}
		return nil
	}
	l.a.Published = func(ctx context.Context, id int64, at time.Time, starts bool) error {
		// Observe the outcome before MarkPublished can render the group again.
		var state string
		var desired, actual []byte
		if err := l.d.Pool.QueryRow(ctx, `SELECT state, desired_hash, actual_hash FROM deliveries
			WHERE org_id=$1 AND alert_group_id=$2 AND actual_version=1 AND publications=1`, l.orgID, id).
			Scan(&state, &desired, &actual); err != nil {
			return err
		}
		if bytes.Equal(actual, original) || ack && (state != "pending" || !bytes.Equal(desired, acknowledged) ||
			bytes.Equal(actual, desired)) || !ack && (state != "delivered" || !bytes.Equal(actual, desired)) {
			t.Errorf("after POST: %s, desired %x, actual %x, original %x, acknowledged %x", state, desired, actual, original, acknowledged)
		}
		return l.groups.MarkPublished(ctx, id, at, starts)
	}
	l.round(t, l.a)
	l.round(t, l.a)
	posts := f.Messages()
	if len(posts) != 1 || posts[0].Envelope.Status != "firing" || len(posts[0].Envelope.Buttons) == 0 ||
		posts[0].Envelope.Layout != nil || l.count(t, `SELECT count(*) FROM alert_groups WHERE org_id=$1
		AND public_id=$2 AND first_published_at IS NOT NULL`, l.orgID, group) != 1 {
		t.Fatalf("first Publication: %+v, %s", f.Requests(), l.log)
	}
	if !ack {
		if len(posts[0].Edits) != 0 || len(f.Requests()) != 2 {
			t.Fatalf("unexpected edit after first Publication: %+v", f.Requests())
		}
		// A later check really does change the layout. Render the same group
		// with no command and no change to the Destination's button set.
		config := f.Config()
		config.Capabilities.StructuredBlocks = new(true)
		if err := f.SetConfig(config); err != nil {
			t.Fatal(err)
		}
		if _, result, err := targets.cache.Refresh(ctx, targets.conn, outbound.ClassDelivery); err != nil || !result.OK() {
			t.Fatalf("refresh: %+v, %v", result, err)
		}
		if err := db.Write(ctx, l.d.Pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO open_group_updates (org_id, kind, destination_id, requested_at)
				SELECT org_id, 'destination_buttons', id, $3 FROM destinations WHERE org_id=$1 AND connection_id=$2`,
				l.orgID, conn, l.business.Now())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := l.updates().Round(ctx); err != nil {
			t.Fatal(err)
		}
		l.round(t, l.a)
	}
	posts = f.Messages()
	if len(posts) != 1 || len(posts[0].Edits) != 1 || l.count(t, `SELECT count(*) FROM deliveries WHERE org_id=$1
		AND state='delivered' AND desired_version=2 AND actual_version=2 AND desired_hash=actual_hash
		AND publications=1`, l.orgID) != 1 {
		t.Fatalf("expected one real edit: %+v, %s", f.Requests(), l.log)
	}
	edit := posts[0].Edits[0]
	if ack && edit.Status != "acknowledged" || !ack && (edit.Status != "firing" || edit.Layout == nil || edit.Layout.Blocks == nil) {
		t.Fatalf("wrong edit: %+v", edit)
	}
}

// A single claim reserves both edits. The second lease is released by
// the standalone reschedule while the first records the Bridge's 429.
func TestIntegrationBridgeProfileWindowBatch(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := newProfileQueue(t, s)
		conn := profileBridgeDestination(t, l)
		finishProfileBackfill(t, l)
		if active, err := l.groups.ActivatePresentations(t.Context(), "r1"); err != nil || !active {
			t.Fatalf("activation: %v %v", active, err)
		}
		l.a.Batch, l.a.Concurrency = 2, 1
		f, _ := profileWindowBridge(t, l.a, conn)
		l.fire(t, "one", "One/a")
		l.fire(t, "two", "Two/a")
		l.round(t, l.a)
		if len(f.Messages()) != 2 || l.count(t, `SELECT count(*) FROM deliveries WHERE org_id=$1
			AND state='delivered' AND desired_payload ? '_profile' AND publications=1`, l.orgID) != 2 {
			t.Fatalf("expected two published profile Roots: %+v", f.Requests())
		}
		l.business.Advance(bridge.DefaultInfoMaxAge)
		l.ack(t, l.group(t, "One"))
		l.ack(t, l.group(t, "Two"))
		f.ResetRequests()
		if err := f.SetFault(fakeserver.Fault{Path: "/v1/info", Times: 1, Status: http.StatusTooManyRequests,
			RetryAfterSeconds: 7, ContentType: "application/problem+json", Body: `{"class":"rate_limited","scope":"channel"}`}); err != nil {
			t.Fatal(err)
		}
		due := l.business.Now().Add(7*time.Second + delivery.TokenMargin)
		for _, at := range []time.Time{l.business.Now(), due.Add(-time.Millisecond)} {
			l.business.Set(at)
			l.round(t, l.a)
			if n := l.count(t, `SELECT count(*) FROM deliveries WHERE org_id=$1 AND state='pending' AND attempts=0
				AND lease_owner IS NULL AND lease_until IS NULL AND next_attempt_at=$2`, l.orgID, due); n != 2 ||
				strings.Contains(l.log.String(), "delivery_work_failed") {
				t.Fatalf("%d edits released until %v: %s", n, due, l.log)
			}
			if req := f.Requests(); len(req) != 1 || req[0].Method != http.MethodGet || req[0].Path != "/v1/info" {
				t.Fatalf("unexpected requests before retry: %+v", req)
			}
		}
		l.business.Set(due)
		l.round(t, l.a)
		req := f.Requests()
		if len(req) != 4 || req[1].Method != http.MethodGet || req[1].Path != "/v1/info" ||
			req[2].Method != http.MethodPatch || req[3].Method != http.MethodPatch || req[2].Path == req[3].Path ||
			l.count(t, `SELECT count(*) FROM deliveries WHERE org_id=$1 AND state='delivered'
				AND desired_version=actual_version AND publications=1`, l.orgID) != 2 {
			t.Fatalf("expected one refresh and two edits at %v: %+v", due, req)
		}
	})
}

// Only the second group is created after activation. Both pending
// republications are handled by a fresh worker with the same capabilities.
func TestIntegrationProfileCompactPointer(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx, l := t.Context(), newProfileQueue(t, s)
		profileBridgeDestination(t, l)
		l.a.Adapters[delivery.TypeBridge] = windowed(l.rec)
		for _, name := range []string{"Legacy", "Compact"} {
			compact := name == "Compact"
			l.rec.Reset()
			l.rec.Script(deliverytest.MethodPublish, publishedAs(name+"1", name+"-thread"))
			l.fire(t, name, name+"/a")
			l.round(t, l.a)
			if calls := l.rec.Calls(); callMethods(calls) != "publish" || calls[0].Message.HasProfile() != compact {
				t.Fatalf("%s initial publication: %+v", name, calls)
			}
			l.rec.Reset()
			l.business.Advance(11 * time.Minute)
			l.ack(t, l.group(t, name))
			if !compact {
				finishProfileBackfill(t, l)
				if active, err := l.groups.ActivatePresentations(ctx, "r1"); err != nil || !active {
					t.Fatalf("activation with queued edit: %v %v", active, err)
				}
			}
			l.rec.Script(deliverytest.MethodPublish, publishedAs(name+"2", name+"-next"))
			restarted := l.worker("r1")
			restarted.Adapters[delivery.TypeBridge] = windowed(l.rec)
			l.round(t, restarted)
			calls := l.rec.Calls()
			if callMethods(calls) != "publish,reply" || calls[0].Message.HasProfile() != compact ||
				calls[0].Loudness != groups.Quiet || calls[0].Message.Colour != messages.ColourAcknowledged {
				t.Fatalf("%s republication: %+v", name, calls)
			}
			reply := calls[1]
			blocks := reply.Message.Blocks
			if reply.Root.MessageID != name+"1" || reply.Root.ThreadAnchorID != name+"-thread" ||
				reply.Loudness != groups.Quiet || len(reply.Mentions) != 0 || len(reply.Message.Buttons) != 0 ||
				!strings.Contains(textOf(reply), "https://chat.example.org/m/"+name+"2") ||
				compact && (len(blocks) != 1 || blocks[0].Source != messages.Republication) || !compact && len(blocks) != 0 {
				t.Fatalf("%s pointer: %+v", name, reply)
			}
		}
	})
}

func newProfileQueue(t *testing.T, s dbtest.Server) *live {
	t.Helper()
	ctx, l := t.Context(), setupLive(t, s)
	l.fresh(t, 1000, 1)
	pool := l.d.Pool
	if err := messageprofiles.Ensure(ctx, messageprofiles.NewStore(pool), l.orgID, l.business.Now()); err != nil {
		t.Fatal(err)
	}
	now := l.real.Now()
	if err := keydb.New(pool).RecordReplica(ctx, keydb.RecordReplicaParams{
		ReplicaID: "r1", Version: "dev", KeyIds: []string{}, StartedAt: now, RefreshedAt: now, MessageProfilePhase: 2,
	}); err != nil {
		t.Fatal(err)
	}
	return l
}

func finishProfileBackfill(t *testing.T, l *live) {
	t.Helper()
	for range 20 {
		work, err := l.groups.BackfillPresentations(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !work {
			return
		}
	}
	t.Fatal("backfill never reached the end of the queue")
}

// While a Publication or edit is in flight, another transaction takes
// the delivery out of the pending index. The owner of that call has no
// registration. Only the late response releases the claim in these runs.
func TestIntegrationProfileLateLease(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx, l := t.Context(), newProfileQueue(t, s)
		l.fire(t, "late", "Disk/a")
		finishProfileBackfill(t, l)
		send := func(method, state string) {
			t.Helper()
			var checked bool
			answer := deliverytest.OK()
			answer.Then = func() {
				tag, err := l.d.Pool.Exec(ctx, `UPDATE deliveries SET state=$2
                     WHERE org_id=$1 AND state='pending' AND lease_owner='r2' AND lease_until>$3`,
					l.orgID, state, l.real.Now())
				if err != nil || tag.RowsAffected() != 1 {
					t.Errorf("%s in flight: %s, %v", method, tag, err)
					return
				}
				if active, err := l.groups.ActivatePresentations(ctx, "r1"); active || err != nil {
					t.Errorf("activation during %s: %v, %v", state, active, err)
					return
				}
				checked = true
			}
			l.rec.Script(method, answer)
			l.round(t, l.b)
			if !checked {
				t.Fatalf("missed outstanding %s", method)
			}
		}
		send(deliverytest.MethodPublish, "withheld")
		l.ack(t, l.group(t, "Disk"))
		send(deliverytest.MethodUpdate, "retired")
		if ok, err := l.groups.ActivatePresentations(ctx, "r1"); !ok || err != nil {
			t.Fatalf("late claims released: %v %v", ok, err)
		}
		l.round(t, l.a)
		calls := l.rec.Calls()
		if methods(calls) != "publish,update" || calls[0].Answered.MessageID == "" ||
			calls[1].MessageID != calls[0].Answered.MessageID ||
			l.count(t, `SELECT count(*) FROM deliveries WHERE org_id=$1 AND state='retired' AND publications=1
                AND message_id=$2 AND lease_owner IS NULL AND lease_until IS NULL`, l.orgID, calls[0].Answered.MessageID) != 1 {
			t.Fatalf("lost or repeated the late result: %+v", calls)
		}
	})
}

// TestIntegrationProfileQueueActivation runs the real claims, leases and
// outcome writes on either side of activation. Both queued operations were
// prepared by the legacy renderer. The boundary must not touch either.
func TestIntegrationProfileQueueActivation(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx, l := t.Context(), newProfileQueue(t, s)
		pool, now := l.d.Pool, l.real.Now()
		l.fire(t, "queue", "Disk/a")
		l.round(t, l.a)
		pubs := only(l.rec.Calls(), deliverytest.MethodPublish)
		if len(pubs) != 1 || pubs[0].Answered.MessageID == "" {
			t.Fatalf("original publication: %+v", pubs)
		}
		root := pubs[0].Answered.MessageID
		l.rec.Reset()
		l.fire(t, "queue", "Disk/a", "Disk/b")
		finishProfileBackfill(t, l)
		check := func(want bool) {
			t.Helper()
			ready, err := l.groups.ActivatePresentations(ctx, "r1")
			if err != nil || ready != want {
				t.Fatalf("activation %v, want %v: %v", ready, want, err)
			}
		}
		// Hold each lease past a different instant. The timer also
		// exercises the restriction on the stale scanner's owner suffix.
		l.exec(t, `UPDATE deliveries SET lease_owner='gone', lease_until=$2 WHERE org_id=$1`, l.orgID, now.Add(time.Second))
		l.exec(t, `UPDATE thread_replies SET lease_owner='gone', lease_until=$2 WHERE org_id=$1`, l.orgID, now.Add(2*time.Second))
		l.exec(t, `INSERT INTO timers(org_id,alert_group_id,kind,deadline,created_at,updated_at,lease_owner,lease_until)
            SELECT org_id,id,'snooze_end',$2,$2,$2,'r1/stale-scan',$3 FROM alert_groups WHERE org_id=$1`,
			l.orgID, l.business.Now(), now.Add(3*time.Second))
		state := func() string {
			t.Helper()
			var value string
			err := pool.QueryRow(ctx, `SELECT jsonb_build_array(to_jsonb(d),to_jsonb(r))::text
                FROM deliveries d JOIN thread_replies r ON r.org_id=d.org_id AND r.delivery_id=d.id
                WHERE d.org_id=$1 AND d.state='pending' AND r.state IN ('pending','collecting')`, l.orgID).Scan(&value)
			if err != nil {
				t.Fatal(err)
			}
			return value
		}
		before := state()
		service := messageprofiles.New(l.orgID, messageprofiles.NewStore(pool))
		l.business.Advance(time.Hour)
		for _, remaining := range []int64{3, 2, 1, 0} {
			status, err := service.UpgradeStatus(ctx, l.real.Now())
			if err != nil || status.LegacyLeases != remaining {
				t.Fatalf("expected %d old leases, got %+v: %v", remaining, status, err)
			}
			check(remaining == 0)
			l.real.Advance(time.Second)
		}
		if before != state() || len(l.rec.Calls()) != 0 {
			t.Fatal("activation changed the queue or sent a message")
		}
		l.round(t, l.b)
		l.round(t, l.a)
		calls := l.rec.Calls()
		updates, replies := only(calls, deliverytest.MethodUpdate), only(calls, deliverytest.MethodReply)
		if len(calls) != 2 || len(updates) != 1 || len(replies) != 1 ||
			updates[0].MessageID != root || updates[0].Loudness != groups.Quiet || replies[0].MessageID != root {
			t.Fatalf("old queue did not resume under %s: %+v", root, calls)
		}
		g := l.group(t, "Disk")
		l.resolve(t, g)
		l.round(t, l.a)
		l.round(t, l.b)
		cutoff := l.business.Now().AddDate(10, 0, 0)
		if n, err := l.svc.PruneReplies(ctx, cutoff); err != nil || n == 0 {
			t.Fatalf("prune replies %d: %v", n, err)
		}
		if n, err := l.svc.PruneDeliveries(ctx, cutoff); err != nil || n != 1 {
			t.Fatalf("prune deliveries %d: %v", n, err)
		}
		if r, err := groups.Purge(ctx, groups.NewStore(pool), l.orgID, cutoff); err != nil || r.Summaries != 1 {
			t.Fatalf("prune group %+v: %v", r, err)
		}
		if l.count(t, "SELECT count(*) FROM alert_group_presentations WHERE org_id=$1", l.orgID) != 0 {
			t.Fatal("retention left the presentation behind")
		}
	})
}

// Use buttons signed and published in backfill. Proof belongs to the
// particular Root, even when the same group and argument occur elsewhere.
func TestIntegrationProfileLegacyButtons(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx, l := t.Context(), newProfileQueue(t, s)
		tg := l.telegramChannel(t)
		tgConn := l.count(t, "SELECT connection_id FROM destinations WHERE org_id=$1 AND id=$2", l.orgID, tg)
		l.exec(t, "UPDATE destinations SET name='telegram-alerts' WHERE org_id=$1 AND id=$2", l.orgID, tg)
		brConn, br := l.bridgeDestination(t)
		slConn := l.count(t, `INSERT INTO connections (org_id,public_id,type,name,slack_event_mode,
			bot_token_ciphertext,bot_token_key_id,bot_token_updated_at,slack_signing_secret_ciphertext,
			slack_signing_secret_key_id,slack_signing_secret_updated_at,limiter_limit,limiter_per_seconds,created_at,updated_at)
			VALUES ($1,'CNAAAAAAAAAAP1','slack','slack','http','\x00','k1',$2,'\x00','k1',$2,1000,1,$2,$2) RETURNING id`, l.orgID, t0)
		sl := l.count(t, `INSERT INTO destinations (org_id,public_id,type,name,connection_id,slack_channel_id,
			mentions,limiter_limit,limiter_per_seconds,health,created_at,updated_at)
			VALUES ($1,'DSAAAAAAAAAAP1','slack','slack',$2,'C0FAKEALERTS','{}',1000,1,'healthy',$3,$3) RETURNING id`, l.orgID, slConn, t0)
		mm, uncertain := l.dests[0], l.dests[1]
		const original = `[{"button":"snooze","snooze_seconds":3600}]`
		l.exec(t, "UPDATE destinations SET buttons=$2::jsonb WHERE id=$1", uncertain, original)
		l.attach(t, mm, uncertain, tg, sl, br)
		for _, channel := range []string{delivery.TypeTelegram, delivery.TypeSlack, delivery.TypeBridge} {
			l.a.Adapters[channel] = l.rec
		}
		for i := range 5 {
			l.rec.Script(deliverytest.MethodPublish, deliverytest.Answer{Outcome: delivery.Outcome{
				Kind: delivery.OutcomeOK, MessageID: strconv.Itoa(501 + i)}})
		}
		l.fire(t, "buttons", "Legacy/a")
		l.round(t, l.a)
		group := l.group(t, "Legacy")
		ids := map[int64]string{}
		var action buttons.Action
		for _, post := range only(l.rec.Calls(), deliverytest.MethodPublish) {
			for _, b := range post.Message.Buttons {
				if b.Command != buttons.CommandSnooze || b.Argument != 0 {
					continue
				}
				a, err := buttons.Verify(l.keys, b.ActionID, b.KeyID)
				if err != nil || a != (buttons.Action{Subject: buttons.SubjectRoot, PublicID: group, Command: buttons.CommandSnooze}) ||
					b.Label != "Snooze 1 h" {
					t.Fatalf("legacy offer %s: %v", b.Label, err)
				}
				ids[post.Destination.ID], action = post.Answered.MessageID, a
			}
		}
		if len(ids) != 5 {
			t.Fatalf("missing offers: %v", ids)
		}
		postID, err := strconv.ParseInt(ids[tg], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		const channel, discussion = -1001000000011, -1001000000012
		if err := l.svc.LearnCopy(ctx, delivery.Copy{ConnectionID: tgConn, ChannelChatID: channel, PostID: postID,
			DiscussionChatID: discussion, CopyID: postID, LearnedFrom: delivery.LearnedFromAutomaticForward}); err != nil {
			t.Fatal(err)
		}
		l.exec(t, "UPDATE deliveries SET superseded_message_ids='{earlier}' WHERE org_id=$1 AND destination_id=$2", l.orgID, br)

		// A -> B -> A after a lost answer. MarkDelivered observes the
		// original hash, but the intervening edit might have landed.
		updates := l.updates()
		l.rerender(t, updates, uncertain, `[]`)
		lost := deliverytest.Failure(delivery.OutcomeTransient, "lost answer")
		lost.Outcome.Unanswered = true
		l.rec.Script(deliverytest.MethodUpdate, lost)
		l.round(t, l.a)
		l.rerender(t, updates, uncertain, original)
		l.business.Advance(time.Hour)
		l.round(t, l.a)
		if l.rec.Count(deliverytest.MethodUpdate) != 1 || l.count(t, `SELECT count(*) FROM deliveries
			WHERE org_id=$1 AND destination_id=$2 AND state='delivered' AND actual_hash=desired_hash
			AND actual_version<desired_version`, l.orgID, uncertain) != 1 {
			t.Fatal("did not exercise the uncertain edit")
		}
		finishProfileBackfill(t, l)
		if active, err := l.groups.ActivatePresentations(ctx, "r1"); err != nil || !active {
			t.Fatalf("activation %t %v", active, err)
		}
		check := func(name string, o *delivery.SnoozeOffer, seconds []int64, err error, want bool) {
			t.Helper()
			if err != nil || o == nil || len(seconds) == 0 || seconds[0] != 3600 || o.Accepts(action, seconds) != want {
				t.Fatalf("%s: expected accepted=%t for the published index, got durations %v: %v", name, want, seconds, err)
			}
		}
		for _, dest := range []int64{mm, uncertain} {
			b, err := l.svc.PressBinding(ctx, l.conn, group, ids[dest])
			check("Mattermost", b.Snooze, b.SnoozeSeconds, err, dest == mm)
		}
		tb, err := l.svc.TelegramPressBinding(ctx, tgConn, group, channel, postID)
		check("Telegram", tb.Snooze, tb.SnoozeSeconds, err, true)
		if _, err := l.svc.TelegramPressBinding(ctx, tgConn, group, discussion, postID); !errors.Is(err, delivery.ErrNotBound) {
			t.Fatalf("discussion copy accepted as the channel post: %v", err)
		}
		sb, err := l.svc.SlackPressBinding(ctx, slConn, "C0FAKEALERTS", ids[sl])
		check("Slack", sb.Snooze, sb.SnoozeSeconds, err, true)
		if _, err := l.svc.SlackPressBinding(ctx, slConn, "C0FAKEOTHER", ids[sl]); !errors.Is(err, delivery.ErrNotBound) {
			t.Fatalf("ts accepted in a different channel: %v", err)
		}
		for _, id := range []string{ids[br], "earlier"} {
			b, err := l.svc.BridgePressBinding(ctx, brConn, id)
			check("Bridge", b.Snooze, b.SnoozeSeconds, err, id == ids[br])
		}
	})
}

// A replica can learn a copy after a reply has been deferred and the
// Organization has switched. The post-lock wake uses the pool, so a test
// inside the original transaction would miss a missing writer mark.
func TestIntegrationProfileCopyWake(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx, l := t.Context(), newProfileQueue(t, s)
		dest := l.telegramChannel(t)
		conn := l.count(t, "SELECT connection_id FROM destinations WHERE org_id=$1 AND id=$2", l.orgID, dest)
		l.a.Adapters[delivery.TypeTelegram] = l.rec
		l.rec.Script(deliverytest.MethodPublish, deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "501"}})
		l.fire(t, "copy", "Copy/a")
		l.round(t, l.a)
		l.fire(t, "copy", "Copy/a", "Copy/b")
		l.round(t, l.a)
		pending := func(at time.Time) bool {
			t.Helper()
			return l.count(t, `SELECT count(*) FROM thread_replies WHERE org_id=$1 AND destination_id=$2
				AND state='pending' AND next_attempt_at=$3 AND lease_owner IS NULL`, l.orgID, dest, at) == 1
		}
		now := l.business.Now()
		if !pending(now.Add(delivery.CopyWait)) || l.rec.Count(deliverytest.MethodReply) != 0 {
			t.Fatalf("the reply did not wait for the copy: %s", l.log)
		}
		finishProfileBackfill(t, l)
		if active, err := l.groups.ActivatePresentations(ctx, "r1"); err != nil || !active || !pending(now.Add(delivery.CopyWait)) {
			t.Fatalf("activation with a deferred reply: %v %v", active, err)
		}
		copyPost := delivery.Copy{ConnectionID: conn, ChannelChatID: -1001000000011, PostID: 501,
			DiscussionChatID: -1001000000012, CopyID: 91, LearnedFrom: delivery.LearnedFromAutomaticForward}
		if err := l.svc.LearnCopy(ctx, copyPost); err != nil || !pending(now) {
			t.Fatalf("the committed copy did not wake the reply: %v", err)
		}
		l.rec.Script(deliverytest.MethodReply, deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "92"}})
		l.round(t, l.a)
		if err := l.svc.LearnCopy(ctx, copyPost); err != nil {
			t.Fatal(err)
		}
		l.round(t, l.a)
		replies := only(l.rec.Calls(), deliverytest.MethodReply)
		if len(replies) != 1 || replies[0].Root != (delivery.Root{MessageID: "501", ThreadAnchorID: "91"}) ||
			replies[0].Destination.TelegramDiscussion != copyPost.DiscussionChatID ||
			l.count(t, `SELECT count(*) FROM thread_replies WHERE org_id=$1 AND destination_id=$2 AND state='sent'
				AND message_id='92'`, l.orgID, dest) != 1 {
			t.Fatalf("wrong copy or duplicate reply: %+v\n%s", replies, l.log)
		}
	})
}

// Compare the actual request hash to the preceding renderer for the same
// reopened group. Changing the clock while resolved cannot rewrite its
// presentation, and the receiver still needs the current Organization zone.
func TestIntegrationProfileWebhookTimeZone(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx, l := t.Context(), setupLive(t, s)
		l.fresh(t, 1000, 1)
		hook := l.eventsHook(t, "DSAAAAAAAAAAWA", "timezone", false)
		l.templateHook(t, hook, "both")
		l.exec(t, `UPDATE destinations SET webhook_template_config=jsonb_set(webhook_template_config,'{update,body}',
			to_jsonb('{{ .AlertGroup.StartedAt }} {{ (index .Alerts 0).StartsAt }}'::text)) WHERE id=$1`, hook)
		l.exec(t, "UPDATE organizations SET time_zone='UTC' WHERE id=$1", l.orgID)
		l.fire(t, "zone", "Zone/a")
		public := l.group(t, "Zone")
		group := delivery.GroupView{ID: l.groupID(t, public)}
		if _, err := l.groups.Resolve(ctx, l.alice, public, nil); err != nil {
			t.Fatal(err)
		}
		l.exec(t, "UPDATE organizations SET time_zone='Asia/Tokyo' WHERE id=$1", l.orgID)
		if _, err := l.groups.Unresolve(ctx, l.alice, public); err != nil {
			t.Fatal(err)
		}
		msg := delivery.MessageRenderer{Renderer: l.renderer}
		request := func() delivery.RequestState {
			t.Helper()
			roots, err := msg.Roots(ctx, l.d.Pool, group, nil)
			if err != nil {
				t.Fatal(err)
			}
			return delivery.RequestState{Language: roots.Language, Group: roots.Data}
		}
		hash := func(st delivery.RequestState) []byte {
			t.Helper()
			a := webhooks.Adapter{Service: webhooks.New(l.orgID, webhooks.Config{PublicURL: "http://localhost:8080"}), Sandbox: templates.New(l.business, l.real)}
			h, err := a.Desired(ctx, l.d.Pool, hook, st)
			if err != nil {
				t.Fatal(err)
			}
			return h
		}
		previous := request()
		l.renderer.SetPinnedPresentations(func(context.Context, messages.DBTX, int64) (*messages.Presentation, error) {
			return &messages.Presentation{TimeZone: "UTC", Language: "ru"}, nil
		})
		current := request()
		oldJSON, _ := json.Marshal(previous)
		newJSON, _ := json.Marshal(current)
		if !bytes.Equal(oldJSON, newJSON) || len(current.Group.Alerts) != 1 ||
			current.Group.AlertGroup.StartedAt.Location().String() != "Asia/Tokyo" ||
			current.Group.Alerts[0].StartsAt.Location().String() != "Asia/Tokyo" ||
			!bytes.Equal(hash(previous), hash(current)) {
			t.Fatalf("webhook changed on activation: %s vs %s", oldJSON, newJSON)
		}
		current.Group.AlertGroup.StartedAt = current.Group.AlertGroup.StartedAt.UTC()
		current.Group.Alerts[0].StartsAt = current.Group.Alerts[0].StartsAt.UTC()
		if bytes.Equal(hash(previous), hash(current)) {
			t.Fatal("update template ignored the timestamp offsets")
		}
	})
}

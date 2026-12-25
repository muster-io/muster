// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration && e2e

package upgrade

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakealertmanager"
	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/fakes/fakeslack"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
)

func checkPresentationChanges(t *testing.T, pool *pgxpool.Pool, version uint) {
	t.Helper()
	var changes, marker, pending bool
	err := pool.QueryRow(t.Context(), `SELECT to_regclass('alert_group_presentation_changes') IS NOT NULL,
        EXISTS(SELECT FROM pg_attribute WHERE attrelid='open_group_updates'::regclass
               AND attname='presentation_work' AND NOT attisdropped),
        to_regclass('presentation_changes_pending') IS NOT NULL`).Scan(&changes, &marker, &pending)
	want := version >= 91
	if err != nil || changes != want || marker != want || pending != want {
		t.Fatalf("schema %d changes=%t marker=%t pending=%t: %v", version, changes, marker, pending, err)
	}
}

// During coexistence both binaries must still understand every committed
// wake-up. A queued old claim and a second edit through the candidate must
// finish as ordinary work. Backfill alone never contacts a messenger.
func TestLegacyPresentationUpgrade(t *testing.T) {
	forEachServer(t, func(t *testing.T, server dbtest.Server) {
		f := openFixture(t, server)
		old, _ := f.start(previous, true)
		f.org = scalar[int64](f, "SELECT id FROM organizations")
		a := login(t, old)
		f.watchClaims()
		id := a.route(t, "legacy")
		if err := devmode.RegisterReceiver(f.h.InProcess.Alertmanager, old.Ingest); err != nil {
			t.Fatal(err)
		}
		f.notify("Legacy", "legacy", 1)
		f.until("previous group", func() bool {
			return scalar[int](f, "SELECT count(*) FROM alert_groups WHERE org_id=$1", f.org) == 1 && f.updates() == 0
		})
		before := f.observe("before 0091", 0)
		migrate(t, candidate, f.h.DatabaseURL)
		checkSchema(t, f.pool, schemaTip(t))
		current, _ := f.start(candidate, false)
		next := a
		next.base = current.App
		f.waitForPresentations(next)

		lock := f.hold("SELECT id FROM alert_groups WHERE org_id=$1 FOR UPDATE", f.org)
		w := f.write(a, id, "")
		if res := <-w.done; res.status != http.StatusOK || res.err != nil {
			t.Fatalf("previous edit: %d %v", res.status, res.err)
		}
		f.until("a leased, old-format wake-up", func() bool {
			return scalar[int](f, `SELECT count(*) FROM open_group_updates WHERE org_id=$1
                AND NOT presentation_work AND leased_by IS NOT NULL AND kind='route_message_settings'`, f.org) == 1
		})
		path := "/api/v1/routes/" + id
		read := next.request(t, http.MethodGet, path, nil, http.StatusOK)
		for _, k := range []string{"id", "etag", "position", "message_profile"} {
			delete(read.body, k)
		}
		read.body["policy"].(object)["language"] = "ru"
		if res := next.call(t.Context(), http.MethodPut, path, read.body, read.etag); res.err != nil || res.status != http.StatusOK {
			t.Fatalf("candidate edit: %d %v", res.status, res.err)
		}
		if scalar[int](f, "SELECT count(*) FROM open_group_updates WHERE org_id=$1 AND presentation_work", f.org) != 0 ||
			scalar[int](f, "SELECT count(*) FROM alert_group_presentation_changes WHERE org_id=$1", f.org) != 0 {
			t.Fatal("candidate work escaped during a rolling upgrade")
		}
		lock.release()
		f.until("both compatible edits drained", func() bool { return f.updates() == 0 })
		f.waitForPresentations(next)
		f.assertLegacy("legacy", 1)
		if scalar[string](f, "SELECT document->>'language' FROM alert_group_presentations WHERE org_id=$1", f.org) != "ru" ||
			f.observe("two mixed-version edits", 0) != before {
			t.Fatal("mixed writers lost an edit or affected delivery")
		}
	})
}

func (f *fixture) previousDestinations(a api) []string {
	t := f.t
	t.Helper()
	ids := []string{f.destination(a)}
	conns := map[string]string{}
	for _, item := range a.request(t, http.MethodGet, "/api/v1/connections", nil, http.StatusOK).body["items"].([]any) {
		c := item.(object)
		conns[c["name"].(string)] = c["id"].(string)
	}
	for _, d := range []struct{ kind, name, channel string }{
		{"telegram", devmode.TelegramConnectionName, "@" + faketelegram.ChannelUsername},
		{"slack", devmode.SlackConnectionName, fakeslack.ChannelAlerts},
		{"bridge", devmode.BridgeConnectionName, fakebridge.ChannelAlerts},
	} {
		id := conns[d.name]
		if id == "" || a.request(t, http.MethodPost, "/api/v1/connections/"+id+"/checks", nil, http.StatusOK).body["ok"] != true {
			t.Fatalf("unavailable demo Connection %s", d.name)
		}
		created := a.request(t, http.MethodPost, "/api/v1/destinations", object{"type": d.kind, "name": d.kind,
			"connection_id": id, "channel_id": d.channel, "mentions": noMentions(),
			"limiter": object{"limit": 30, "per_seconds": 60}}, http.StatusCreated)
		ids = append(ids, created.body["destination"].(object)["id"].(string))
	}
	return ids
}

func (f *fixture) rootHeadings() [4]string {
	t, fake := f.t, f.h.InProcess
	t.Helper()
	mm, tg := fake.Mattermost.Posts(), fake.Telegram.Messages(faketelegram.ChannelID)
	sl, br := fake.Slack.Messages("", fakeslack.ChannelAlerts), fake.Bridge.Messages()
	if len(mm) == 0 || len(tg) != 1 || len(sl) != 1 || len(br) != 1 {
		t.Fatalf("unexpected posts: Mattermost %d, Telegram %d, Slack %d, Bridge %d", len(mm), len(tg), len(sl), len(br))
	}
	var props struct {
		Attachments []struct{ Title string }
	}
	if err := json.Unmarshal(mm[0].Props, &props); err != nil || len(props.Attachments) != 1 {
		t.Fatalf("Mattermost attachments %s: %v", mm[0].Props, err)
	}
	var attachments []struct {
		Blocks []struct {
			Text struct{ Text string }
		}
	}
	if err := json.Unmarshal(sl[0].Attachments, &attachments); err != nil || len(attachments) != 1 || len(attachments[0].Blocks) == 0 {
		t.Fatalf("Slack attachments %s: %v", sl[0].Attachments, err)
	}
	title, _, ok := strings.Cut(tg[0].Text, "</b>")
	if !ok {
		t.Fatalf("Telegram heading %q", tg[0].Text)
	}
	bridge := br[0].Envelope.Title
	if edits := br[0].Edits; len(edits) > 0 {
		bridge = edits[len(edits)-1].Title
	}
	return [4]string{props.Attachments[0].Title, title, attachments[0].Blocks[0].Text.Text, bridge}
}

// The second Alert leaves the custom body unchanged. The third forces a
// real edit, so the native headings are checked again on each messenger.
func TestLegacyRootTemplateHeadingUpgrade(t *testing.T) {
	forEachServer(t, func(t *testing.T, server dbtest.Server) {
		f := openFixture(t, server)
		old, _ := f.start(previous, true)
		f.org = scalar[int64](f, "SELECT id FROM organizations")
		a := login(t, old)
		const title, team = "  Disk\nFull  ", "heading"
		path := "/api/v1/routes/" + a.route(t, team, f.previousDestinations(a)...)
		read := a.request(t, http.MethodGet, path, nil, http.StatusOK)
		for _, k := range []string{"id", "etag", "position"} {
			delete(read.body, k)
		}
		read.body["own_message_layout"] = true
		read.body["message_layout"].(object)["fields"] = []object{{"field": "severity"}}
		read.body["policy"].(object)["templates"].(object)["root_message"] = "{{ if gt (len .Alerts) 2 }}updated{{ else }}original{{ end }}"
		if res := a.call(t.Context(), http.MethodPut, path, read.body, read.etag); res.err != nil || res.status != http.StatusOK {
			t.Fatalf("previous template save: %d %v", res.status, res.err)
		}
		f.until("previous settings saved", func() bool { return f.updates() == 0 })
		am := f.h.InProcess.Alertmanager
		if err := devmode.RegisterReceiver(am, old.Ingest); err != nil {
			t.Fatal(err)
		}
		f.notify(title, team, 1)
		const delivered = `SELECT count(*) FROM deliveries WHERE org_id=$1 AND state='delivered' AND publications=1
			AND actual_version=desired_version AND actual_hash=desired_hash AND desired_payload#>>'{body,text}'=$2`
		f.until("four previous Roots", func() bool { return scalar[int](f, delivered, f.org, "original") == 4 })
		const payloads = `SELECT jsonb_agg(jsonb_build_array(destination_id,message_id,desired_version,desired_payload,
			encode(desired_hash,'hex')) ORDER BY destination_id)::text FROM deliveries WHERE org_id=$1`
		before, headings := scalar[string](f, payloads, f.org), f.rootHeadings()
		if scalar[int](f, "SELECT count(*) FROM deliveries WHERE org_id=$1 AND desired_payload#>>'{heading,title}'=$2", f.org, title) != 4 {
			t.Fatal("previous release did not store the original title")
		}
		for _, h := range headings {
			if !strings.Contains(h, "Disk") || !strings.Contains(h, "Full") {
				t.Fatalf("missing previous title in %q", h)
			}
		}
		current, _ := f.start(candidate, false)
		next := a
		next.base = current.App
		f.waitForPresentations(next)
		old.Interrupt(t)
		old.WaitExit(t)
		f.finishActivationDrain(next)
		if !scalar[bool](f, "SELECT legacy FROM alert_group_presentations WHERE org_id=$1", f.org) {
			t.Fatal("historical group lost its legacy presentation")
		}
		if err := devmode.RegisterReceiver(am, current.Ingest); err != nil {
			t.Fatal(err)
		}
		for i, instance := range []string{"second", "third"} {
			if err := am.PutAlert(title, instance, fakealertmanager.AlertSpec{Labels: map[string]string{
				"batch_key": "0", "team": team, "severity": "warning", "instance": instance}}); err != nil {
				t.Fatal(err)
			}
			report, err := am.Notify(t.Context(), title, fakealertmanager.NotifyOptions{Reason: "new alerts added"})
			if err != nil || len(report.Sent) != 1 || report.Sent[0].Status/100 != 2 {
				t.Fatalf("fake Alertmanager: %v %v", report.Sent, err)
			}
			f.until("committed "+instance+" Alert", func() bool {
				return scalar[int](f, "SELECT count(*) FROM alert_group_alerts WHERE org_id=$1", f.org) == i+2
			})
			if i == 0 {
				if scalar[string](f, payloads, f.org) != before {
					t.Fatal("first render changed the 0.2.5 payload, hash, version or message ID")
				}
			} else {
				f.until("four edits", func() bool { return scalar[int](f, delivered, f.org, "updated") == 4 })
			}
			if got := f.rootHeadings(); got != headings {
				t.Fatalf("native headings after %s Alert: %q, want %q", instance, got, headings)
			}
		}
	})
}

// The retiring executable must still scan, report and clear Route warnings
// after expansion, without treating them as configuration changes.
func TestLegacyTemplateWarningUpgrade(t *testing.T) {
	forEachServer(t, func(t *testing.T, server dbtest.Server) {
		f := openFixture(t, server)
		old, _ := f.start(previous, true)
		f.org = scalar[int64](f, "SELECT id FROM organizations")
		a := login(t, old)
		id := a.route(t, "warning", f.destination(a))
		path := "/api/v1/routes/" + id
		set := func(source any) string {
			t.Helper()
			read := a.request(t, http.MethodGet, path, nil, http.StatusOK)
			for _, k := range []string{"id", "etag", "position"} {
				delete(read.body, k)
			}
			read.body["policy"].(object)["templates"].(object)["root_message"] = source
			saved := a.call(t.Context(), http.MethodPut, path, read.body, read.etag)
			if saved.err != nil || saved.status != http.StatusOK {
				t.Fatalf("previous template save: %d %v", saved.status, saved.err)
			}
			return saved.etag
		}
		tag := set("second {{ (index .Alerts 1).Labels.disk }}")
		f.until("previous settings saved", func() bool { return f.updates() == 0 })
		migrate(t, candidate, f.h.DatabaseURL)
		checkSchema(t, f.pool, schemaTip(t))
		if err := devmode.RegisterReceiver(f.h.InProcess.Alertmanager, old.Ingest); err != nil {
			t.Fatal(err)
		}
		f.notify("PreviousTemplate", "warning", 1)
		const generation = "SELECT coalesce(template_error_generation,0) FROM routes WHERE org_id=$1 AND public_id=$2"
		f.until("previous writer sets warning", func() bool {
			return scalar[int64](f, generation, f.org, id) > 0
		})
		before := scalar[int64](f, generation, f.org, id)
		read := a.request(t, http.MethodGet, path, nil, http.StatusOK)
		if read.etag != tag || read.body["template_error"] == nil {
			t.Fatalf("previous read lost its warning or changed ETag: %s -> %s", tag, read.etag)
		}
		a.request(t, http.MethodGet, "/api/v1/routes", nil, http.StatusOK)
		w := f.write(a, id, "")
		if res := <-w.done; res.status != http.StatusOK || res.err != nil || scalar[int64](f, generation, f.org, id) != before {
			t.Fatalf("unrelated previous edit: %d %v", res.status, res.err)
		}
		f.until("previous layout edit drained", func() bool { return f.updates() == 0 })
		set(nil)
		if read := a.request(t, http.MethodGet, path, nil, http.StatusOK); read.body["template_error"] != nil ||
			!scalar[bool](f, "SELECT template_error_generation IS NULL FROM routes WHERE org_id=$1 AND public_id=$2", f.org, id) {
			t.Fatal("previous writer could not clear its warning")
		}
	})
}

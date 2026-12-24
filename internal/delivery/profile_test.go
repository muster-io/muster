// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
)

func TestReplyProfileBinding(t *testing.T) {
	now := time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)
	r := dbgen.GetLeasedReplyRow{AlertGroupID: 7, DestinationID: 9, DestinationVersion: 12, DestinationType: TypeMattermost, Event: "new_alerts", EventSeqs: []int64{10, 11}, CreatedAt: now}
	since := now.Add(-time.Hour)
	cached := replyProfileFor(1, r, since, false)
	cached.Message = json.RawMessage(`{"kind":"reply"}`)
	// Event 11 was appended by the old writer, which keeps only the
	// fingerprint list. It still participates in the ordered cache key.
	data := map[string]any{"10": map[string]any{"at": now}, "_profile": cached}
	r.EventData, _ = json.Marshal(data)
	if got := replyProfileFor(1, r, since, false); len(got.Message) == 0 {
		t.Fatalf("retry missed: %+v", got)
	}
	if len(replyProfileFor(2, r, since, false).Message) != 0 || len(replyProfileFor(1, r, since, true).Message) != 0 || len(replyProfileFor(1, r, now.Add(time.Hour), false).Message) != 0 {
		t.Fatal("wrong scope, Lead or retention")
	}
	for _, change := range []func(*dbgen.GetLeasedReplyRow){
		func(v *dbgen.GetLeasedReplyRow) { v.AlertGroupID++ },
		func(v *dbgen.GetLeasedReplyRow) { v.DestinationID++ },
		func(v *dbgen.GetLeasedReplyRow) { v.DestinationVersion++ },
		func(v *dbgen.GetLeasedReplyRow) { v.Event = "resolved" },
		func(v *dbgen.GetLeasedReplyRow) { v.DestinationType = TypeTelegram },
		func(v *dbgen.GetLeasedReplyRow) { v.EventSeqs = []int64{10, 11, 12} },
		func(v *dbgen.GetLeasedReplyRow) { v.EventData = []byte("{") },
	} {
		changed := r
		change(&changed)
		if len(replyProfileFor(1, changed, since, false).Message) != 0 {
			t.Fatalf("stale result: %+v", changed)
		}
	}
	data["10"] = map[string]any{"at": since.Add(-time.Minute)}
	r.EventData, _ = json.Marshal(data)
	if got := replyProfileFor(1, r, since, false); got.Version != 0 {
		t.Fatalf("expired event: %+v", got)
	}
}

// A stored version 1 input as a restarted worker reads it, with no
// renderer, database or sandbox in this process.
func TestProfileDesiredHash(t *testing.T) {
	const input = `{"kind":"root","language":"en","time_zone":"","colour":"","heading":{"number":7,"title":"Fire","url":"https://example.org/7"},
 "buttons":[{"command":"acknowledge","label":"Ack","action_id":"test-button","key_id":"test-key"}],
 "blocks":[{"id":"h","kind":"heading","heading":{"text":"#7 Fire","url":"https://example.org/7","show_number":true,"show_title":true,"status":"","status_word":"","emoji":"","color":""}},
 {"id":"text","kind":"custom_text","text":"details"}],"_profile":{"Version":1,"Format":"markdown","Number":7,"Steps":[[{"ID":"text"}]],"Checksum":1012762836}}`
	m, err := decode([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	roots := Roots{Messages: map[messages.Markup]messages.Rendered{messages.MarkupMarkdown: {Message: m}}}
	reserved := 16380
	svc := New(Config{ProfileTarget: func(d Destination) messages.ProfileRequest {
		return messages.ProfileRequest{NativePayload: func(p messages.ProfilePreview) messages.ProfilePayload {
			prefix := ""
			if d.ID == 1 {
				prefix = strings.Repeat("x", reserved)
			}
			return messages.ProfilePayload{Body: prefix + p.Message.Body.Text, Title: p.Message.Blocks[0].Header.Text, Blocks: len(p.Message.Buttons)}
		}}
	}})
	small := Destination{ID: 1, Type: TypeMattermost, Buttons: &buttons.Set{}}
	large := Destination{ID: 2, Type: TypeMattermost}
	render := func(d Destination) encoded {
		t.Helper()
		got, err := svc.desiredOf(t.Context(), nil, d, roots)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	a, b := render(small), render(large)
	if bytes.Equal(a.hash, b.hash) || a.keyID != "" || b.keyID != "test-key" || !a.profile {
		t.Fatal("the address or controls were lost")
	}
	narrow, err := decode(a.payload)
	if err != nil || narrow.Body.Text != "" || len(narrow.Buttons) != 0 || !narrow.HasProfile() {
		t.Fatalf("narrow %v %+v", err, narrow)
	}
	stored := dbgen.GetDesiredMessageRow{DesiredPayload: a.payload, Shown: true, DestinationType: TypeMattermost}
	if due, refresh := svc.compareStored(stored, a, small); due || refresh {
		t.Fatal("identical payload changed")
	}
	m.TimeZone = "UTC"
	roots.Messages[messages.MarkupMarkdown] = messages.Rendered{Message: m}
	fresh := render(small)
	if due, refresh := svc.compareStored(stored, fresh, small); due || !refresh || !bytes.Equal(a.hash, fresh.hash) {
		t.Fatal("invisible state caused an edit")
	}
	reserved = 0
	if bytes.Equal(a.hash, render(small).hash) || !bytes.Equal(b.hash, render(large).hash) {
		t.Fatal("wrong target changed")
	}
	reserved = 16384
	if _, err := svc.desiredOf(t.Context(), nil, small, roots); err == nil {
		t.Fatal("unusable minimum accepted")
	}
}

// A restart may see a queued post projected for A and a Destination now
// bound to B. The worker selects B even before the rerender locks the row.
func TestProfileAccountLinkHash(t *testing.T) {
	const input = `{"kind":"root","language":"en","blocks":[{"id":"h","kind":"heading","heading":{"text":"#7 Fire","url":"https://example.org/7"}},
 {"id":"s","kind":"service","service":{"items":[{"field":"owner","text":"Acknowledged by Ada"}]}}],
 "_profile":{"Version":1,"Format":"markdown","Number":7,"Checksum":2954035366}}`
	m, err := decode([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	a := Destination{ID: 1, Type: TypeMattermost, Connection: new(int64(1))}
	b := Destination{ID: 2, Type: TypeMattermost, Connection: new(int64(2))}
	m.Footers = map[string]string{}
	m.FooterUsers = map[string]messages.FooterUser{}
	for _, name := range []string{"mattermost:1", "mattermost:2"} {
		m.Footers[name] = "Acknowledged by " + messages.FooterToken(0)
		m.FooterUsers[name] = messages.FooterUser{Name: "Ada", Username: "ada" + name[len(name)-1:]}
	}
	svc := New(Config{ProfileTarget: func(d Destination) messages.ProfileRequest {
		space := mentions.IdentitySpace(d.Type, d.Connection)
		return messages.ProfileRequest{NativePayload: func(p messages.ProfilePreview) messages.ProfilePayload {
			linked := p.Message.WithFooterIn(space, func(u mentions.User) string { return "@" + u.Username })
			return messages.ProfilePayload{Body: linked.ProfileBody(messages.MarkupMarkdown)}
		}}
	}})
	render := func(d Destination) encoded {
		t.Helper()
		v, err := svc.desiredOf(t.Context(), nil, d, Roots{Messages: map[messages.Markup]messages.Rendered{messages.MarkupMarkdown: {Message: m}}})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	oldA, oldB := render(a), render(b)
	m.FooterUsers["mattermost:2"] = messages.FooterUser{Name: "Ada", Username: "relinked"}
	newA, newB := render(a), render(b)
	if bytes.Equal(oldA.hash, oldB.hash) || !bytes.Equal(oldA.hash, newA.hash) || bytes.Equal(oldB.hash, newB.hash) {
		t.Fatal("an Account link must affect only its own Connection")
	}
	row := dbgen.GetDesiredMessageRow{DesiredPayload: oldA.payload, Shown: true, DestinationType: a.Type, ConnectionID: pgtype.Int8{Int64: *a.Connection, Valid: true}}
	if due, refresh := svc.compareStored(row, newA, a); due || !refresh {
		t.Fatal("unrelated Account link scheduled an edit")
	}
	row.ConnectionID.Int64 = *b.Connection
	if due, refresh := svc.compareStored(row, newA, a); !due || refresh {
		t.Fatal("stale new-space Mention did not schedule a repair")
	}
}

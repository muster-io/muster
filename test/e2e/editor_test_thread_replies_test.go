// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/fakes/fakeslack"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
	"github.com/muster-io/muster/internal/requestlog"
)

type replyEditor struct {
	*rootEditor
	parent, thread string
	generation     int
	structured     bool
	rootCalls      int
}

func newReplyEditor(c *compact, id, channel string) *replyEditor {
	return &replyEditor{rootEditor: newRootEditor(c, id, channel)}
}

// Start with the same draft for the preview and the tested event.
// ack_timeout renders this unsaved notice, including on subsequent edits.
func (e *replyEditor) attempt(key, event, intent string, revision int) profileJSON {
	in := e.input(key, intent, e.generation, revision)
	draft := e.document("Editor test root")
	draft["document"].(profileJSON)["ack_timeout_notice"] = "Editor " + key + " {{ len .Alerts }}"
	draft["simulation"].(profileJSON)["event"] = event
	in["slot"], in["draft"] = event, draft
	return in
}

func (e *replyEditor) reply(api patClient, in profileJSON, state string) profileJSON {
	t := e.t
	t.Helper()
	op := api.json(http.MethodPost, e.path+"/operations", draftJSON(t, in), 200)
	rev := in["slot_revision"].(int)
	if state == "succeeded" {
		rev++
	}
	if !strings.HasPrefix(op["id"].(string), "MT") || op["state"] != state || op["session_id"] != e.session ||
		op["intent"] != in["intent"] || op["slot"] != in["slot"] || op["root_generation"] != float64(e.generation) ||
		op["slot_revision"] != float64(rev) || op["finished_at"] == nil {
		t.Fatalf("%s %v: got %v, want %s and revision %d", e.channel, in["operation_key"], op, state, rev)
	}
	return op
}

func (e *replyEditor) readReply(op profileJSON) profileJSON {
	e.t.Helper()
	return e.a.json(http.MethodGet, e.path+"/operations/"+op["id"].(string)+editorQuery, "", 200)
}

func (e *replyEditor) auditedReply(op profileJSON) {
	t := e.t
	t.Helper()
	rows := e.h.text(t, `SELECT jsonb_agg(jsonb_build_array(action,details) ORDER BY action)::text
		FROM audit_log WHERE action LIKE 'message_test.%' AND actor_kind='user' AND api_token_id IS NOT NULL
		AND resource_public_id='`+e.id+`' AND details->>'operation_id'='`+op["id"].(string)+`'`)
	var got [][]any
	if err := json.Unmarshal([]byte(rows), &got); err != nil {
		t.Fatal(err)
	}
	entry := func(state any, reason string) profileJSON {
		return profileJSON{"operation_id": op["id"], "slot": op["slot"], "intent": op["intent"], "state": state, "reason": reason}
	}
	reason, _ := op["reason"].(string)
	want := [][]any{{"message_test.accepted", entry("accepted", "")}, {"message_test.finished", entry(op["state"], reason)}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: unexpected audit records %v", e.channel, got)
	}
}

func (e *replyEditor) publishRoot() profileJSON {
	t := e.t
	t.Helper()
	e.open(false)
	before := len(e.creates())
	e.conflict(e.path+"/operations", e.attempt("absent", "reminder", "create", 0), "message_test_root_required")
	if len(e.creates()) != before || e.h.count(t, `SELECT count(*) FROM message_test_operations o
		JOIN message_test_sessions s ON s.id=o.session_id AND s.org_id=o.org_id WHERE s.public_id='`+e.session+`'`) != 0 {
		t.Fatal("missing root started an operation")
	}
	op := e.run(e.a, e.input("root", "create", 0, 0), "succeeded")
	e.generation = 1
	e.parent = e.address(1, 1)
	e.thread = e.parent
	if e.channel == "bridge" {
		e.thread = ""
	}
	e.rootCalls = len(e.creates())
	if e.parent == "" || e.rootCalls != before+1 {
		t.Fatalf("missing %s root or repeated publication", e.channel)
	}
	return op
}

// Learn the separate Telegram target through a normal session read.
// Neither arrival order nor a coincident local ID can supply it otherwise.
func (e *replyEditor) discussion() {
	t := e.t
	t.Helper()
	id, err := strconv.ParseInt(e.parent, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "Telegram copy received by the editor Connection", func() bool {
		return e.h.count(t, fmt.Sprintf(`SELECT count(*) FROM telegram_post_copies c
			JOIN message_test_sessions s ON c.org_id=s.org_id AND c.connection_id=s.connection_id
			WHERE s.public_id='%s' AND c.channel_chat_id=%d AND c.channel_message_id=%d
			AND c.discussion_chat_id=%d`, e.session, faketelegram.ChannelID, id, faketelegram.GroupID)) == 1
	})
	copyPost := e.tg.copyOf(id)
	if copyPost == nil {
		t.Fatal("no automatic copy at the fake")
	}
	e.thread = strconv.FormatInt(copyPost.ID, 10)
	before := e.h.text(t, `SELECT last_activity_at::text FROM message_test_sessions WHERE public_id='`+e.session+`'`)
	e.read()
	if e.h.count(t, fmt.Sprintf(`SELECT count(*) FROM message_test_posts p JOIN message_test_sessions s
		ON p.org_id=s.org_id AND p.session_id=s.id WHERE s.public_id='%s' AND s.last_activity_at='%s'
		AND p.root_generation=s.root_generation AND p.slot='discussion_copy' AND p.is_current
		AND p.in_discussion AND p.message_id='%s' AND p.thread_ref='%s'`, e.session, before, e.thread, e.parent)) != 1 {
		t.Fatal("copy changed activity or did not match the publication and discussion")
	}
}

func (e *replyEditor) bound(event string, revision int) string {
	e.t.Helper()
	return e.h.text(e.t, fmt.Sprintf(`SELECT p.message_id FROM message_test_sessions s
		JOIN message_test_posts p ON p.org_id=s.org_id AND p.session_id=s.id
		JOIN message_test_posts r ON r.org_id=s.org_id AND r.session_id=s.id AND r.slot='root' AND r.is_current
		WHERE s.public_id='%s' AND s.root_generation=%d AND r.root_generation=s.root_generation AND r.message_id='%s'
		AND p.root_generation=s.root_generation AND p.slot='%s' AND p.revision=%d AND p.is_current
		AND p.removal_state='pending' AND p.in_discussion=%t AND p.thread_ref='%s'
		AND (s.channel <> 'bridge' OR r.thread_ref=p.thread_ref)`,
		e.session, e.generation, e.parent, event, revision, e.channel == "telegram", e.thread))
}

func (e *replyEditor) replyPath() string {
	if e.channel == "bridge" {
		return e.publish + "/" + e.parent + "/thread-replies"
	}
	return e.publish
}

// Count every receive, including unsuccessful requests and possible
// fallback to a channel post. Check persisted children independently.
func (e *replyEditor) receives() []fakeserver.Request {
	e.t.Helper()
	if e.channel != "bridge" {
		return e.creates()
	}
	return slices.DeleteFunc(fakeRequests(e.t, e.fake), func(r fakeserver.Request) bool {
		return r.Method != http.MethodPost || !strings.HasSuffix(r.Path, "/thread-replies")
	})
}

func (e *replyEditor) patches(id string) []fakeserver.Request {
	e.t.Helper()
	if e.channel != "bridge" {
		return e.edits(id)
	}
	return slices.DeleteFunc(fakeRequests(e.t, e.fake), func(r fakeserver.Request) bool {
		return r.Method != http.MethodPatch || r.Path != "/v1/thread-replies/"+id
	})
}

func (e *replyEditor) children() []editorPost {
	t := e.t
	t.Helper()
	var got []editorPost
	switch e.channel {
	case "mattermost":
		for _, p := range e.replies(e.parent) {
			if p.ChannelID != fakemattermost.ChannelAlerts || p.UserID != fakemattermost.BotUserID || p.DeleteAt != 0 {
				t.Fatal("unexpected Mattermost reply author, channel or removal")
			}
			got = append(got, editorPost{p.ID, len(p.Edits)})
		}
	case "telegram":
		for _, p := range e.tg.botReplies() {
			if strconv.FormatInt(p.MessageThreadID, 10) != e.thread {
				continue
			}
			if replyTo(p) != p.MessageThreadID || p.Chat != faketelegram.GroupID || !p.DisableNotification {
				t.Fatal("unexpected Telegram reply address or notification")
			}
			got = append(got, editorPost{strconv.FormatInt(p.ID, 10), len(p.Edits)})
		}
	case "slack":
		for _, p := range e.sl.messages() {
			if p.TS != e.parent {
				continue
			}
			for _, r := range p.Replies {
				if r.ThreadTS != p.TS || r.User != p.User || r.ReplyBroadcast {
					t.Fatal("foreign or broadcast Slack reply")
				}
				// Slack exposes only the last edit. Count chat.update
				// separately and check this flag against the fake.
				record := editorPost{id: r.TS}
				if r.Edited != nil {
					record.edits = 1
				}
				got = append(got, record)
			}
		}
	case "bridge":
		for _, p := range e.br.testMessages() {
			if p.ID != e.parent {
				continue
			}
			for _, r := range p.Replies {
				if r.ThreadRef != "t-"+p.ID || r.Truncated || p.ChannelID != fakebridge.ChannelAlerts {
					t.Fatal("wrong Bridge Thread or truncated reply")
				}
				got = append(got, editorPost{r.ID, len(r.Edits)})
			}
		}
	}
	return got
}

func (e *replyEditor) previewReply(in profileJSON) profileJSON {
	e.t.Helper()
	out := e.a.json(http.MethodPost, profilePreviews, draftJSON(e.t, in["draft"]), 200)
	reply := out["reply"].(profileJSON)
	if reply["thread_event"].(profileJSON)["kind"] != in["slot"] || reply["budget"].(profileJSON)["fits"] != true ||
		out["state"].(profileJSON)["firing_count"] != float64(1) || !strings.Contains(out["output"].(string), "Editor test root") {
		e.t.Fatalf("wrong draft, event or budget %v", reply)
	}
	return reply["technical"].(profileJSON)["payload"].(profileJSON)
}

func (e *replyEditor) checkMark(req fakeserver.Request, event string) profileJSON {
	t := e.t
	t.Helper()
	var body profileJSON
	dec := json.NewDecoder(strings.NewReader(req.Body))
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil {
		t.Fatal(err)
	}
	actions := editorActions(t, "", body)
	if !strings.Contains(req.Body, "🧪 Test message") || strings.Contains(req.Body, "Editor test root") ||
		strings.Contains(req.Body, "@channel") || strings.Contains(req.Body, "<!here>") || strings.Contains(req.Body, "@everyone") ||
		body["notify"] == true || event == "reminder" && actions == 0 {
		t.Fatalf("%s %s: missing test mark or controls, wrong message or live mention", e.channel, event)
	}
	return body
}

// Compare the native request including formatting and inert button labels.
// Validate the real address first, then replace only the preview stand-in
// and remove the test mark, which the simulated message does not have.
func (e *replyEditor) compare(req fakeserver.Request, want, op profileJSON) {
	t := e.t
	t.Helper()
	event := op["slot"].(string)
	e.checkMark(req, event)
	got, err := requestlog.Preview([]byte(req.Body))
	if err != nil {
		t.Fatal(err)
	}
	const mark = "🧪 Test message"
	unmark := func(v any) string {
		s := v.(string)
		if !strings.HasPrefix(s, mark) {
			t.Fatalf("unmarked %s reply %q", e.channel, s)
		}
		return strings.TrimPrefix(strings.TrimPrefix(s, mark), "\n")
	}
	switch e.channel {
	case "mattermost":
		if got["channel_id"] != fakemattermost.ChannelAlerts || got["root_id"] != e.parent {
			t.Fatal("wrong Mattermost channel or root")
		}
		got["root_id"], got["message"] = "preview", unmark(got["message"])
	case "telegram":
		address := got["reply_parameters"].(profileJSON)
		if got["chat_id"] != json.Number(strconv.FormatInt(faketelegram.GroupID, 10)) ||
			address["message_id"] != json.Number(e.thread) || len(address) != 1 || got["disable_notification"] != true {
			t.Fatal("Telegram did not address only the confirmed discussion copy")
		}
		address["message_id"] = 0
		got["text"] = unmark(got["text"])
		// The unsigned Telegram preview omits callback data and its
		// keyboard. checkMark inspects the actual callback values.
		delete(got, "reply_markup")
		delete(want, "reply_markup")
	case "slack":
		if got["channel"] != fakeslack.ChannelAlerts || got["thread_ts"] != e.parent {
			t.Fatal("wrong Slack channel or parent")
		}
		got["thread_ts"], got["text"] = "preview", unmark(got["text"])
		blocks := got["blocks"].([]any)
		first := blocks[0].(profileJSON)["text"].(profileJSON)
		if line := unmark(first["text"]); line == "" {
			got["blocks"] = blocks[1:]
		} else {
			first["text"] = line
		}
	case "bridge":
		ref, supplied := got["thread_ref"]
		if req.Path != e.replyPath() || http.Header(req.Headers).Get("Idempotency-Key") != op["id"] ||
			!supplied || e.thread == "" && ref != nil || e.thread != "" && ref != e.thread ||
			got["notify"] != false || len(got["mentions"].([]any)) != 0 || (got["layout"] != nil) != e.structured {
			t.Fatalf("wrong Bridge key, address or capabilities for %v at %s", op["id"], req.Path)
		}
		got["thread_ref"], got["body"] = "preview", strings.TrimPrefix(unmark(got["body"]), "\n")
		if e.structured {
			layout := got["layout"].(profileJSON)
			blocks := layout["blocks"].([]any)
			if blocks[0].(profileJSON)["kind"] != "test_marker" {
				t.Fatal("marker not first in structured reply")
			}
			layout["blocks"] = blocks[1:]
		}
	}
	if actual, expected := draftJSON(t, got), draftJSON(t, want); actual != expected {
		t.Fatalf("%s %s sent %s, preview %s", e.channel, event, actual, expected)
	}
}

func (e *replyEditor) bridgeFlags(edit bool) {
	t := e.t
	t.Helper()
	var current profileJSON
	decode(t, call(t, http.MethodGet, e.br.fb+"/config", ""), &current)
	caps := current["capabilities"].(profileJSON)
	caps["edit_thread_replies"] = edit
	e.br.configure(draftJSON(t, profileJSON{"capabilities": caps}))
}

func (e *replyEditor) create(in profileJSON) (profileJSON, string) {
	t := e.t
	t.Helper()
	want := e.previewReply(in)
	before, prior := len(e.receives()), e.children()
	op := e.reply(e.a, in, "succeeded")
	e.auditedReply(op)
	calls, posts := e.receives(), e.children()
	if len(calls) != before+1 || calls[before].Status/100 != 2 || len(posts) != len(prior)+1 ||
		!slices.Equal(prior, posts[:len(prior)]) {
		t.Fatalf("unexpected %s creation %v: %d calls, %v -> %v", e.channel, op, len(calls)-before, prior, posts)
	}
	e.compare(calls[before], want, op)
	if e.channel == "bridge" {
		e.thread = "t-" + e.parent
	}
	id := e.bound(in["slot"].(string), 1)
	if posts[len(prior)] != (editorPost{id, 0}) {
		t.Fatalf("%s: stored post does not match binding %s", e.channel, id)
	}
	return op, id
}

func (e *replyEditor) edit(in profileJSON, id string) profileJSON {
	t := e.t
	t.Helper()
	event := in["slot"].(string)
	before, sends := len(e.patches(id)), len(e.receives())
	op := e.reply(e.b, in, "succeeded")
	e.auditedReply(op)
	calls := e.patches(id)
	if len(calls) != before+1 || calls[before].Status/100 != 2 || len(e.receives()) != sends ||
		e.bound(event, in["slot_revision"].(int)+1) != id {
		t.Fatalf("edit %s: wrong ID, extra send or wrong edit count", id)
	}
	req := calls[before]
	body := e.checkMark(req, event)
	if event == "ack_timeout" && !strings.Contains(req.Body, "Editor "+in["operation_key"].(string)) {
		t.Fatalf("edit %s ignored the revised notice", id)
	}
	switch e.channel {
	case "telegram":
		if body["message_id"] != json.Number(id) || body["chat_id"] != json.Number(strconv.FormatInt(faketelegram.GroupID, 10)) {
			t.Fatal("Telegram edited another chat or message")
		}
	case "slack":
		if body["channel"] != fakeslack.ChannelAlerts || body["ts"] != id || body["thread_ts"] != nil {
			t.Fatal("Slack edit did not address only the child")
		}
	case "bridge":
		if body["channel_id"] != fakebridge.ChannelAlerts || body["message_id"] != e.parent || body["thread_ref"] != e.thread {
			t.Fatal("wrong Bridge reply edit address")
		}
	}
	return op
}

func (e *replyEditor) noDeletes() {
	e.t.Helper()
	if e.channel == "bridge" && len(e.creates()) != e.rootCalls {
		e.t.Fatal("a Bridge reply fell back to a root")
	}
	for _, r := range fakeRequests(e.t, e.fake) {
		if r.Method == http.MethodDelete || strings.HasSuffix(r.Path, "/deleteMessage") || strings.HasSuffix(r.Path, "/chat.delete") {
			e.t.Fatalf("%s: unexpected removal at %s", e.channel, r.Path)
		}
	}
}

func eventSlots(view profileJSON) map[string]profileJSON {
	slots := make(map[string]profileJSON)
	ops, _ := view["reply_operations"].([]any)
	for _, raw := range ops {
		op := raw.(profileJSON)
		slots[op["slot"].(string)] = op
	}
	return slots
}

func TestEditorTestReplyEvents(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	events := []string{"alerts_added", "alert_replaced", "ack_timeout", "unacknowledged", "notices_missed",
		"maintenance_ended", "reminder", "attached", "detached", "reopened", "takeover", "snooze_ended",
		"urgency_raised", "resolved", "unclaimed", "auto_unacknowledged", "paged", "republication"}
	const work = `SELECT (SELECT count(*) FROM alert_groups) + (SELECT count(*) FROM timeline_entries)
		+ (SELECT count(*) FROM deliveries) + (SELECT count(*) FROM thread_replies)
		+ (SELECT count(*) FROM webhook_events) + (SELECT count(*) FROM delivery_events)
		+ (SELECT count(*) FROM audit_log WHERE action='destination.tested')`
	initial := h.count(t, work)
	metrics := make([]string, len(h.Replicas))
	for i, r := range h.Replicas {
		metrics[i], _ = counters(t, r)
	}
	for i, channel := range []string{"mattermost", "telegram", "slack", "bridge"} {
		e := newReplyEditor(c, ids[i], channel)
		if channel == "bridge" {
			e.structured = true
			e.bridgeFlags(true)
			e.bridgeMode(true, true)
		}
		health := e.health(e.id)
		root := e.publishRoot()
		if channel == "telegram" {
			e.discussion()
		}
		want := make(map[string]profileJSON)
		var expected []editorPost
		for _, event := range events {
			op, id := e.create(e.attempt(event, event, "create", 0))
			expected = append(expected, editorPost{id, 0})
			want[event] = op
		}
		const selected = "ack_timeout"
		index := slices.Index(events, selected)
		id := expected[index].id
		for n := 1; n <= 2; n++ {
			in := e.attempt(fmt.Sprintf("revision%d", n), selected, "update", n)
			op := e.edit(in, id)
			want[selected] = op
			expected[index].edits++
			if channel == "slack" {
				expected[index].edits = 1
			}
			view := e.read()
			if !reflect.DeepEqual(eventSlots(view), want) || !reflect.DeepEqual(root, view["last_operation"]) ||
				view["known_message_count"] != float64(1+len(events)) || view["root_revision"] != float64(1) ||
				!slices.Equal(expected, e.children()) || e.address(1, 1) != e.parent {
				t.Fatalf("%s: revision %d changed another slot or the root: %v", channel, n, view)
			}
			if n == 2 {
				edits := len(e.patches(id))
				e.repeatReply(in, op, view)
				if len(e.patches(id)) != edits {
					t.Fatal("the same operation edited a second time")
				}
			}
		}
		if !reflect.DeepEqual(e.health(e.id), health) || h.count(t, work) != initial {
			t.Fatalf("%s: the editor changed Destination health or production work", channel)
		}
		e.noDeletes()
		t.Logf("%s: %d previewed and confirmed replies, two edits of %s, one root", channel, len(events), id)
	}
	for i, r := range h.Replicas {
		if after, _ := counters(t, r); after != metrics[i] {
			t.Fatalf("changed delivery, paging or command counters on replica %d", r.PID())
		}
	}
}

func (e *replyEditor) repeatReply(in, op, before profileJSON) {
	t := e.t
	t.Helper()
	calls := len(e.receives())
	repeated := e.reply(e.b, in, op["state"].(string))
	one := e.readReply(op)
	view := e.read()
	slot := eventSlots(view)[in["slot"].(string)]
	if !reflect.DeepEqual(op, repeated) || !reflect.DeepEqual(op, one) || !reflect.DeepEqual(op, slot) ||
		view["expires_at"] != before["expires_at"] || view["last_activity_at"] != before["last_activity_at"] ||
		view["known_message_count"] != before["known_message_count"] || len(e.receives()) != calls {
		t.Fatalf("%s: same key changed progress, address count or activity: %v / %v / %v / %v", e.channel, op, repeated, one, slot)
	}
	e.auditedReply(op)
}

// Cancellation has no HTTP write. Read from both processes, including
// after explicit invalid attempts, before authorizing exactly one new key.
func (e *replyEditor) recoverReply(in, op, before profileJSON, initial int) (profileJSON, string) {
	t := e.t
	t.Helper()
	if op["slot"] != in["slot"] || op["state"] != "unknown" || op["reason"] != "outcome_unknown" ||
		op["duplicate_risk"] != true || op["replacement_available"] != true || op["started_at"] == nil {
		t.Fatalf("unsafe recovery after an unanswered create: %v", op)
	}
	e.advance(2)
	e.repeatReply(in, op, before)
	path, slot := e.path+"/operations", in["slot"].(string)
	changed := e.attempt(in["operation_key"].(string), slot, "create", 0)
	changed["draft"].(profileJSON)["language"] = "ru"
	e.conflict(path, changed, "message_test_key_conflict")
	e.conflict(path, e.attempt("silent", slot, "create", 0), "message_test_slot_conflict")
	replace := e.attempt("confirmed", slot, "replace", 0)
	replace["replaces_operation_id"] = op["id"]
	replace["draft"] = in["draft"]
	e.conflict(path, replace, "message_test_confirmation_required")
	replace["acknowledge_duplicate"] = true
	replace["draft"] = changed["draft"]
	e.conflict(path, replace, "message_test_confirmation_required")
	e.advance(1)
	view := e.read()
	stored := e.children()
	if len(e.receives()) != initial+1 || len(stored) != 1 || view["last_activity_at"] != before["last_activity_at"] ||
		view["expires_at"] != before["expires_at"] || view["known_message_count"] != float64(1) ||
		!reflect.DeepEqual(view["last_operation"], before["last_operation"]) ||
		e.h.count(t, `SELECT count(*) FROM message_test_operations WHERE state='unknown' AND post_id IS NULL
			AND public_id='`+op["id"].(string)+`'`) != 1 ||
		e.h.count(t, `SELECT count(*) FROM message_test_posts p JOIN message_test_sessions s
			ON s.id=p.session_id AND s.org_id=p.org_id WHERE s.public_id='`+e.session+`'
			AND (p.slot NOT IN ('root','discussion_copy') OR (s.channel='bridge' AND p.thread_ref IS NOT NULL))`) != 0 {
		t.Fatalf("%s: cancellation guessed a reply address, retried or renewed activity", e.channel)
	}
	replace["draft"] = in["draft"]
	second := e.reply(e.b, replace, "succeeded")
	e.auditedReply(second)
	calls, posts := e.receives(), e.children()
	if len(calls) != initial+2 || calls[initial+1].Status/100 != 2 || len(posts) != 2 ||
		posts[0] != stored[0] || posts[1].id == posts[0].id || second["id"] == op["id"] {
		t.Fatalf("%s: expected one additional confirmed post, got %v", e.channel, posts)
	}
	e.compare(calls[initial+1], e.previewReply(replace), second)
	if e.channel == "bridge" {
		e.thread = "t-" + e.parent
	}
	id := e.bound(slot, 1)
	after := e.read()
	if id != posts[1].id || after["known_message_count"] != float64(2) ||
		after["last_activity_at"] == before["last_activity_at"] || e.readReply(op)["replacement_available"] != false {
		t.Fatalf("incorrect confirmed address or stale replacement offer: %s %+v", id, after)
	}
	e.repeatReply(replace, second, after)
	e.noDeletes()
	return second, id
}

func TestEditorTestReplyRecovery(t *testing.T) {
	h := Start(t, DevProcess)
	if len(h.Replicas) != replicaCount(t) {
		t.Fatal("expected all requested processes")
	}
	c, ids := newCompact(t, h, h.Replicas[0])
	var processA, processB string
	for _, tc := range []struct {
		channel, mode string
		position      int
		structured    bool
	}{
		{"mattermost", "", 0, false},
		{"telegram", "", 1, false},
		{"slack", "", 2, false},
		{"bridge", "retained", 3, false},
		{"bridge", "lost", 3, true},
		{"bridge", "disabled", 3, true},
	} {
		e := newReplyEditor(c, ids[tc.position], tc.channel)
		if e.channel == "bridge" {
			e.structured = tc.structured
			e.bridgeMode(tc.mode != "disabled", tc.structured)
		}
		root := e.publishRoot()
		if e.channel == "telegram" {
			e.discussion()
		}
		before := e.read()
		first := e.owner(root)
		if first == "" || processA != "" && first != processA {
			t.Fatalf("unidentified or wrong first process %s", first)
		}
		in := e.attempt("race", "reminder", "create", 0)
		want := e.previewReply(in)
		initial := len(e.receives())
		fakeFault(t, e.fake, fakeserver.Fault{Path: e.replyPath(), DisconnectAfter: true, Times: 1})
		var op profileJSON
		if tc.mode == "disabled" && len(h.Replicas) == 2 {
			op = e.race(in, processA, processB)
		} else {
			op = e.reply(e.a, in, "unknown")
		}
		if tc.mode == "lost" {
			// Drop replay support after persistence, before any other
			// request can observe or try to recover this operation.
			e.br.configure(`{"replays":false}`)
			var current profileJSON
			decode(t, call(t, http.MethodGet, e.br.fb+"/config", ""), &current)
			if current["replays"] != false {
				t.Fatal("the Bridge did not lose replay support")
			}
		}
		if e.owner(op) != first {
			t.Fatal("reply did not start on the process that accepted the root")
		}
		calls := e.receives()
		if len(calls) != initial+1 || calls[initial].Status != 0 || len(e.children()) != 1 {
			t.Fatalf("%s %s: lost response with %d receives, %d stored replies", e.channel, tc.mode, len(calls)-initial, len(e.children()))
		}
		e.warm(calls[initial])
		e.compare(calls[initial], want, op)
		confirmed, id := e.recoverReply(in, op, before, initial)
		second := e.owner(confirmed)
		if second == "" || processB != "" && second != processB || len(h.Replicas) == 2 && first == second {
			t.Fatalf("expected two owners, got %s and %s", first, second)
		}
		processA, processB = first, second
		t.Logf("%s %s: lost %v on %s, one warm create, confirmed %v on %s, one additional post %s",
			e.channel, tc.mode, op["id"], first, confirmed["id"], second, id)
	}
}

func TestEditorTestReplyCommitFailure(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newReplyEditor(c, ids[3], "bridge")
	e.bridgeMode(false, false)
	root := e.publishRoot()
	before := e.read()
	h.exec(t, `CREATE FUNCTION deny_reply_result() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'lost reply result'; END; $$;
		CREATE CONSTRAINT TRIGGER deny_reply_result AFTER UPDATE ON message_test_operations
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.state='succeeded' AND NEW.slot='reminder')
		EXECUTE FUNCTION deny_reply_result()`)
	in := e.attempt("lost_commit", "reminder", "create", 0)
	op := e.reply(e.a, in, "unknown")
	h.exec(t, "DROP TRIGGER deny_reply_result ON message_test_operations; DROP FUNCTION deny_reply_result()")
	if got := e.receives(); len(got) != 1 || got[0].Status != http.StatusCreated ||
		http.Header(got[0].Headers).Get("Idempotency-Key") != op["id"] || e.owner(op) != e.owner(root) {
		t.Fatal("expected a successful Bridge call followed by a refused commit")
	}
	confirmed, _ := e.recoverReply(in, op, before, 0)
	if len(h.Replicas) == 2 && e.owner(op) == e.owner(confirmed) {
		t.Fatal("recovery did not run on another process")
	}
}

func TestEditorTestReplyCrash(t *testing.T) {
	h := Start(t, DevProcess)
	if len(h.Replicas) != 2 {
		t.Skip("a crash during a reply requires E2E_REPLICAS=2")
	}
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newReplyEditor(c, ids[3], "bridge")
	e.bridgeMode(false, false)
	root := e.publishRoot()
	before := e.read()
	fakeFault(t, e.fake, fakeserver.Fault{Path: e.replyPath(), Times: 1, DelayMs: 12000})
	in := e.attempt("crash", "reminder", "create", 0)
	ch := e.send(e.b, draftJSON(t, in))
	eventually(t, "Bridge persisted the reply", func() bool { return len(e.children()) == 1 })
	started := eventSlots(e.read())["reminder"]
	if started["state"] != "started" || e.owner(started) == e.owner(root) {
		t.Fatal("expected the second replica to own the started reply")
	}
	h.Replicas[1].Crash(t)
	if answer := <-ch; answer.err == nil {
		t.Fatalf("the crashed replica answered %d", answer.status)
	}
	h.exec(t, `UPDATE message_test_operations SET claim_until=clock_timestamp()-interval '1 second'
		WHERE state='started' AND public_id='`+started["id"].(string)+`'`)
	op := e.readReply(started)
	if op["id"] != started["id"] || op["state"] != "unknown" {
		t.Fatalf("orphan became %v", op)
	}
	h.Replicas[1].Start(t)
	e.recoverReply(in, op, before, 0)
}

func (e *replyEditor) refuse(in profileJSON, id, reason string) profileJSON {
	t := e.t
	t.Helper()
	view, calls, patches := e.read(), len(e.receives()), len(e.patches(id))
	op := e.reply(e.a, in, "failed")
	if op["reason"] != reason || op["replacement_available"] != (reason != "access_denied") || op["started_at"] != nil {
		t.Fatalf("unexpected refusal %v, want %s before starting", op, reason)
	}
	e.repeatReply(in, op, view)
	if len(e.receives()) != calls || len(e.patches(id)) != patches ||
		e.bound(in["slot"].(string), in["slot_revision"].(int)) != id {
		t.Fatalf("a %s refusal sent a message or displaced the known address", reason)
	}
	return op
}

func TestEditorTestReplyBridge(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newReplyEditor(c, ids[3], "bridge")
	e.bridgeFlags(false)
	e.bridgeMode(true, false)
	e.publishRoot()

	// The first reply supplies the Thread reference. While its response
	// is withheld, no other slot can create against the previous null.
	waiting := e.attempt("first", "reminder", "create", 0)
	want := e.previewReply(waiting)
	fakeFault(t, e.fake, fakeserver.Fault{Path: e.replyPath(), Times: 1, DelayMs: 4000})
	flight := e.send(e.a, draftJSON(t, waiting))
	eventually(t, "a persisted reply before its response", func() bool { return len(e.children()) == 1 })
	other := e.attempt("other", "resolved", "create", 0)
	e.conflict(e.path+"/operations", other, "message_test_slot_conflict")
	if len(e.receives()) != 1 || eventSlots(e.read())["reminder"]["state"] != "started" {
		t.Fatal("parallel Bridge creation escaped the pending Thread")
	}
	res := <-flight
	if res.err != nil || res.status != http.StatusOK {
		t.Fatalf("first Bridge creation: %v %d %s", res.err, res.status, res.body)
	}
	var op profileJSON
	decode(t, res.answer, &op)
	if op["state"] != "succeeded" || e.owner(op) == "" {
		t.Fatalf("first creation: %v", op)
	}
	e.compare(e.receives()[0], want, op)
	e.auditedReply(op)
	e.thread = "t-" + e.parent
	first := e.bound("reminder", 1)
	_, second := e.create(other)
	if second == first || len(e.receives()) != 2 {
		t.Fatal("another event overwrote the first reply")
	}

	edit := e.attempt("unsupported", "reminder", "update", 1)
	refused := e.refuse(edit, first, "unsupported")
	replace := e.attempt("new", "reminder", "replace", 1)
	replace["draft"], replace["replaces_operation_id"] = edit["draft"], refused["id"]
	e.conflict(e.path+"/operations", replace, "message_test_confirmation_required")
	replace["acknowledge_duplicate"] = true
	replacement := e.reply(e.b, replace, "succeeded")
	e.auditedReply(replacement)
	calls := e.receives()
	if len(calls) != 3 {
		t.Fatalf("an unsupported edit and one explicit replacement caused %d creates", len(calls)-2)
	}
	e.compare(calls[2], e.previewReply(replace), replacement)
	next := e.bound("reminder", 2)
	if first == next || e.bound("resolved", 1) != second || h.count(t, `SELECT count(*) FROM message_test_posts
		WHERE message_id='`+first+`' AND slot='reminder' AND NOT is_current AND removal_state='pending'`) != 1 {
		t.Fatal("replacement lost an old address or displaced the other slot")
	}
	e.bridgeFlags(true)
	e.edit(e.attempt("available", "reminder", "update", 2), next)
	e.br.configure(`{"limits":{"max_body_length":4000,"edit_max_age_seconds":300}}`)
	e.advance(241)
	e.refuse(e.attempt("closed", "reminder", "update", 3), next, "edit_window_closed")
	if !slices.Equal(e.children(), []editorPost{{first, 0}, {second, 0}, {next, 1}}) || len(e.creates()) != 1 {
		t.Fatal("Bridge edit affected a different post")
	}
	e.noDeletes()
}

func TestEditorTestReplyTelegram(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newReplyEditor(c, ids[1], "telegram")
	e.mm.fake(http.MethodPut, e.tg.ftg+"/config", `{"withhold_copies":true}`)
	e.publishRoot()
	in := e.attempt("reply", "reminder", "create", 0)
	path := e.path + "/operations"
	post, err := strconv.ParseInt(e.parent, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "withheld automatic copy", func() bool { return e.tg.copyOf(post) != nil })
	before := e.read()
	e.conflict(path, in, "message_test_thread_unavailable")
	if len(e.receives()) != 1 || len(e.tg.botReplies()) != 0 || len(eventSlots(e.read())) != 0 {
		t.Fatal("a reply without the copy fell back to an unattached send")
	}
	// A real comment supplies the withheld automatic forward. Both
	// chats number messages independently, starting at one.
	e.advance(1)
	e.mm.fake(http.MethodPost, e.tg.ftg+"/comment", fmt.Sprintf(`{"post_id":%d,"from":{"id":7001},"text":"observed"}`, post))
	e.discussion()
	after := e.read()
	if e.parent != e.thread || after["known_message_count"] != float64(1) || after["expires_at"] != before["expires_at"] {
		t.Fatalf("expected equal local IDs, one publication and unchanged expiry: %s/%s", e.parent, e.thread)
	}
	op, child := e.create(in)
	edit := e.attempt("edit", "reminder", "update", 1)
	start := e.read()
	// A live channel lookup now reports a third chat. Neither operation
	// nor read can inherit the original discussion's local IDs.
	fakeFault(t, e.fake, fakeserver.Fault{Path: "/bot*/getChat", BodyContains: faketelegram.ChannelUsername, Status: 200,
		Body: fmt.Sprintf(`{"ok":true,"result":{"id":%d,"type":"channel","title":"Muster alerts","linked_chat_id":-1001999999999}}`,
			faketelegram.ChannelID), Times: 3})
	for _, url := range []string{e.path, path + "/" + op["id"].(string)} {
		if r := e.b.do(http.MethodGet, url+editorQuery, ""); r.status != 409 || codeOf(t, r) != "message_test_target_changed" {
			t.Fatalf("changed discussion could read %s: %d %s", url, r.status, r.body)
		}
	}
	e.conflict(path, edit, "message_test_target_changed")
	if len(e.receives()) != 2 || len(e.patches(child)) != 0 || e.bound("reminder", 1) != child ||
		e.read()["expires_at"] != start["expires_at"] {
		t.Fatal("the editor changed the slot or followed a new discussion")
	}
	edit["draft"].(profileJSON)["language"] = "ru"
	updated := e.reply(e.b, edit, "succeeded")
	e.auditedReply(updated)
	if e.bound("reminder", 2) != child || !slices.Equal(e.children(), []editorPost{{child, 1}}) || len(e.receives()) != 2 ||
		len(e.patches(child)) != 1 || len(e.tg.messages(faketelegram.ChannelID)) != 1 {
		t.Fatal("restoring the discussion did not edit the original child")
	}
	e.noDeletes()
}

func TestEditorTestReplySlack(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newReplyEditor(c, ids[2], "slack")
	e.publishRoot()
	for i, event := range []string{"resolved", "reminder"} {
		before := e.read()
		message := profileJSON{"ts": "123.000001"}
		if i == 1 {
			message["thread_ts"] = "123.000002"
		}
		// A Slack response can name a valid channel post while omitting
		// the Thread or returning the Thread of a different publication.
		fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish, Times: 1, Status: 200, Body: draftJSON(t, profileJSON{
			"ok": true, "ts": message["ts"], "channel": fakeslack.ChannelAlerts, "message": message})})
		in := e.attempt(event, event, "create", 0)
		op := e.reply(e.a, in, "unknown")
		e.repeatReply(in, op, before)
		e.conflict(e.path+"/operations", e.attempt("new"+event, event, "create", 0), "message_test_slot_conflict")
		if len(e.receives()) != 2+i || len(e.children()) != 0 || e.read()["known_message_count"] != float64(1) ||
			h.count(t, `SELECT count(*) FROM message_test_operations WHERE public_id='`+op["id"].(string)+`' AND post_id IS NULL`) != 1 {
			t.Fatalf("wrong Slack Thread was inferred, retried or bound: %v", op)
		}
		e.noDeletes()
	}
}

func TestEditorTestReplyGeneration(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newReplyEditor(c, ids[0], "mattermost")
	e.open(false)
	fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish, Times: 1, DisconnectAfter: true})
	lost := e.run(e.a, e.input("lost", "create", 0, 0), "unknown")
	e.conflict(e.path+"/operations", e.attempt("unknown_parent", "reminder", "create", 0), "message_test_root_required")
	if len(e.creates()) != 1 || len(e.posts()) != 1 || e.read()["known_message_count"] != float64(0) {
		t.Fatal("an unanswered publication acquired an address or a reply")
	}
	e.audited(lost)
	e.publishRoot()
	original := e.parent
	firstInput := e.attempt("first", "reminder", "create", 0)
	child, id := e.create(firstInput)
	_, another := e.create(e.attempt("second", "resolved", "create", 0))
	foreign := runAdmin(c.mm, "Other", "another")
	foreign.json(http.MethodGet, e.path+editorQuery, "", 404)
	foreign.json(http.MethodGet, e.path+"/operations/"+child["id"].(string)+editorQuery, "", 404)
	foreign.json(http.MethodPost, e.path+"/operations", draftJSON(t, firstInput), 404)
	foreign.json(http.MethodPost, e.path+"/operations", draftJSON(t, e.attempt("foreign", "reminder", "update", 1)), 404)
	for _, field := range []string{"channel_id", "user_id", "root_id"} {
		current := profileJSON{"id": id, "channel_id": fakemattermost.ChannelAlerts, "user_id": fakemattermost.BotUserID,
			"root_id": original, "delete_at": 0}
		current[field] = "foreign"
		fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish + "/" + id, Times: 1, Status: 200, Body: draftJSON(t, current)})
		e.refuse(e.attempt(field, "reminder", "update", 1), id, "access_denied")
	}
	fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish + "/" + id, Times: 1, Status: 404, Body: `{"message":"gone"}`})
	gone := e.refuse(e.attempt("gone", "reminder", "update", 1), id, "gone")
	stale := e.attempt("stale", "reminder", "update", 1)
	// Simulate a gone root without deleting anything at the fake. All
	// formerly known addresses must remain available for manual cleanup.
	fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish + "/" + original, Times: 1, Status: 404, Body: `{"message":"gone"}`})
	refusal := e.run(e.b, e.input("root_missing", "update", 1, 1), "failed")
	if refusal["reason"] != "gone" || refusal["replacement_available"] != true {
		t.Fatalf("gone root: %v", refusal)
	}
	before := len(e.creates())
	replace := e.input("replacement", "replace", 1, 1)
	replace["replaces_operation_id"] = refusal["id"]
	e.conflict(e.path+"/operations", replace, "message_test_confirmation_required")
	replace["acknowledge_duplicate"] = true
	root := e.run(e.a, replace, "succeeded")
	e.audited(root)
	e.generation = 2
	e.parent = e.address(2, 2)
	e.thread = e.parent
	view := e.read()
	if e.parent == original || len(eventSlots(view)) != 0 || len(e.children()) != 0 || view["known_message_count"] != float64(4) ||
		!reflect.DeepEqual(view["last_operation"], root) || e.readReply(gone)["replacement_available"] != false ||
		!reflect.DeepEqual(e.readReply(child), child) || len(e.creates()) != before+1 {
		t.Fatalf("wrong state after replacement %v", view)
	}
	if h.count(t, fmt.Sprintf(`SELECT count(*) FROM message_test_sessions s JOIN message_test_posts p
		ON p.session_id=s.id AND p.org_id=s.org_id WHERE s.public_id='%s' AND p.root_generation=1
		AND NOT p.is_current AND p.removal_state='pending' AND (p.slot,p.message_id) IN
		(('root','%s'),('reminder','%s'),('resolved','%s'))`, e.session, original, id, another)) != 3 {
		t.Fatal("replacement discarded confirmed addresses")
	}
	e.conflict(e.path+"/operations", stale, "message_test_slot_conflict")
	e.conflict(e.path+"/operations", e.attempt("inherit", "reminder", "update", 1), "message_test_slot_conflict")
	_, next := e.create(e.attempt("fresh", "reminder", "create", 0))
	if next == id || len(e.creates()) != before+2 || len(e.replies(original)) != 2 || len(e.children()) != 1 ||
		len(e.patches(id)) != 0 || len(e.patches(another)) != 0 || len(e.patches(original)) != 0 {
		t.Fatal("new generation reused or changed an old post")
	}
	e.noDeletes()
}

func TestEditorTestReplyIsolation(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newReplyEditor(c, ids[0], "mattermost")
	route := c.route("isolated", "isolated", []string{e.id}, nil)
	member := c.fmm + "/channels/" + fakemattermost.ChannelAlerts + "/members/" + fakemattermost.BotUserID
	c.fake(http.MethodDelete, member, "")
	c.group("failed", "Failed")
	c.alert("failed", "one", `{"team":"isolated","cluster":"one"}`, "")
	c.notify("failed", "first notification")
	broken := c.waitHealth(e.id, "broken")
	hasAlert := func() bool { return slices.Contains(c.internalAlerts(), "MusterDestinationBroken") }
	eventually(t, "Broken raised an Internal alert", hasAlert)
	c.fake(http.MethodPut, member, "")
	e.publishRoot()
	in := e.attempt("first", "reminder", "create", 0)
	op, child := e.create(in)
	editorRoot, editorReply := e.post(e.parent), e.post(child)
	e.pressInert(child)
	fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish + "/" + child, Times: 1, Status: 403, Body: `{"message":"denied"}`})
	e.refuse(e.attempt("access", "reminder", "update", 1), child, "access_denied")
	if !reflect.DeepEqual(e.health(e.id), broken) || !hasAlert() ||
		h.count(t, `SELECT count(*) FROM audit_log WHERE action='destination.tested'`) != 0 {
		t.Fatal("editor test changed Broken, its Internal alert or the Destination test audit")
	}
	// A layout test and the ordinary test run retain their own posts.
	layout := layoutTest{compact: c, h: h}
	_, before := layout.mmTest()
	if steps := layout.sent(e.id, example, route, unsavedTestLayout); steps != "message:none,press:none" {
		t.Fatalf("layout test %s", steps)
	}
	layoutPost, count := layout.mmTest()
	if count != before+1 || layoutPost.ID == e.parent {
		t.Fatal("layout test did not publish its own root")
	}
	c.waitHealth(e.id, "healthy")
	// Healing the Destination resumes delivery for the firing Alert Group.
	// Its root may be edited by the worker as the business clock advances.
	live := c.root(c.number(c.groupOf("one")))
	base := "/api/v1/destinations/" + e.id + "/test-runs"
	run := e.a.json(http.MethodPost, base, `{"source":{"kind":"example"}}`, 201)
	runPath := base + "/" + run["id"].(string)
	created, total := layout.mmTest()
	if total != count+1 || created.ID == layoutPost.ID || created.ID == e.parent {
		t.Fatal("ordinary run did not publish its own root")
	}
	for _, want := range []string{"new_alert", "acknowledge", "reminder"} {
		step := e.b.json(http.MethodPost, runPath+"/steps", "", 201)
		if step["name"] != want {
			t.Fatalf("ordinary step got %v, want %s", step, want)
		}
	}
	// One layout test and four sending steps have their own audit entries.
	if h.count(t, `SELECT count(*) FROM audit_log WHERE action='destination.tested'`) != 5 ||
		h.count(t, `SELECT count(*) FROM message_test_posts WHERE message_id NOT IN ('`+e.parent+`','`+child+`')`) != 0 ||
		!reflect.DeepEqual(e.readReply(op), op) || e.bound("reminder", 1) != child {
		t.Fatal("ordinary tests entered or changed the editor session")
	}
	runRoot, replies := e.post(created.ID), e.replies(created.ID)
	if len(runRoot.Edits) != 2 || len(replies) != 2 ||
		e.a.json(http.MethodGet, runPath, "", 200)["next_step"] != "takeover" {
		t.Fatal("ordinary run did not edit twice and send both replies")
	}
	posts := []struct {
		source string
		post   mmPost
	}{
		{"editor root", editorRoot}, {"editor reminder", editorReply}, {"layout", layoutPost},
		{"run root", runRoot}, {"run new alert", replies[0]}, {"run reminder", replies[1]},
	}
	unchanged := func(stage string) {
		t.Helper()
		current := e.post(live.ID)
		t.Logf("%s: Alert Group root %s edits %d -> %d", stage, live.ID, len(live.Edits), len(current.Edits))
		if _, n := layout.mmTest(); n != total {
			t.Fatalf("%s: got %d test roots, want %d", stage, n, total)
		}
		for i, p := range posts {
			after := e.post(p.post.ID)
			if after.DeleteAt != 0 || !reflect.DeepEqual(after, p.post) {
				t.Fatalf("%s: post %d (%s) %s changed, edits %d -> %d, deleted at %d", stage, i, p.source,
					p.post.ID, len(p.post.Edits), len(after.Edits), after.DeleteAt)
			}
		}
	}
	unchanged("before expiry")
	view := e.read()
	e.advance(3660)
	e.b.json(http.MethodPost, runPath+"/steps", "", 404)
	e.a.json(http.MethodGet, runPath, "", 404)
	unchanged("ordinary run expired")
	if e.read()["expires_at"] != view["expires_at"] || !reflect.DeepEqual(e.readReply(op), op) {
		t.Fatal("ordinary expiry expired or extended an editor reply")
	}
	e.advance(10800)
	e.a.json(http.MethodGet, e.path+editorQuery, "", 404)
	e.b.json(http.MethodGet, e.path+"/operations/"+op["id"].(string)+editorQuery, "", 404)
	e.b.json(http.MethodPost, e.path+"/operations", draftJSON(t, in), 404)
	e.pressInert(child)
	unchanged("editor session expired")
	e.noDeletes()
}

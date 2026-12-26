// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
	"github.com/muster-io/muster/internal/requestlog"
)

const (
	editorSessions = "/api/v1/message-test-sessions"
	editorQuery    = "?editor_id=active-editor"
)

type rootEditor struct {
	*compact
	a, b                       patClient
	id, channel, fake, publish string
	session, path              string
	draft                      profileJSON
}

func waitForEditor(c *compact) {
	c.t.Helper()
	c.r.waitFor(c.t, "editor activation", func() bool {
		return c.h.count(c.t, `SELECT count(*) FROM message_profile_upgrade WHERE phase='active' AND editor_ready`) == 1
	})
}

func newRootEditor(c *compact, id, channel string) *rootEditor {
	c.t.Helper()
	waitForEditor(c)
	h := c.h
	e := &rootEditor{compact: c, id: id, channel: channel, a: c.api, b: c.api}
	e.b.base = h.Replicas[len(h.Replicas)-1].App
	switch channel {
	case "mattermost":
		e.fake, e.publish = h.Fakes.Mattermost, "/api/v4/posts"
	case "telegram":
		e.fake, e.publish = h.Fakes.Telegram, "/bot*/sendMessage"
	case "slack":
		e.fake, e.publish = h.Fakes.Slack, "/api/chat.postMessage"
	case "bridge":
		e.fake, e.publish = h.Fakes.Bridge, "/v1/messages"
	default:
		c.t.Fatalf("unknown editor channel %q", channel)
	}
	e.draft = e.document("Editor synthetic first")
	return e
}

func (e *rootEditor) document(text string) profileJSON {
	return profileJSON{"channel": e.channel, "destination_id": e.id, "language": "en",
		"source":     profileJSON{"example": "single_alert"},
		"simulation": profileJSON{"event": "reminder", "status": "firing"},
		"document": profileJSON{"blocks": []profileJSON{
			previewBlock("AA", "heading", profileJSON{}),
			previewBlock("AB", "information", profileJSON{"fields": []string{"firing_total"}}),
			previewBlock("AC", "custom_text", profileJSON{"text": text}),
			previewBlock("AD", "buttons", profileJSON{}),
		}}}
}

func (e *rootEditor) open(marked bool) profileJSON {
	t := e.t
	t.Helper()
	before := len(e.creates())
	target := e.a.json(http.MethodPost, targetPreview, targetRequest(t, e.id, nil), 200)
	if target["is_test"] != marked || target["confirmation_required"] != !marked {
		t.Fatalf("wrong warning for %s", e.id)
	}
	in := profileJSON{"editor_id": "active-editor", "destination_id": e.id,
		"draft": e.draft, "confirmation": target["confirmation"]}
	if !marked {
		e.conflict(editorSessions, in, "message_test_confirmation_required")
		in["acknowledge_ordinary"] = true
	}
	view := e.a.json(http.MethodPost, editorSessions, draftJSON(t, in), 201)
	e.session = view["id"].(string)
	e.path = editorSessions + "/" + e.session
	if !strings.HasPrefix(e.session, "MS") || view["root_generation"] != float64(0) ||
		view["root_revision"] != float64(0) || view["known_message_count"] != float64(0) ||
		view["created_at"] != view["last_activity_at"] || view["target"].(profileJSON)["chat_id"] != target["chat_id"] ||
		len(e.creates()) != before {
		t.Fatalf("opening %s sent a message or returned the wrong initial state", e.session)
	}
	return view
}

func (e *rootEditor) read() profileJSON {
	e.t.Helper()
	return e.b.json(http.MethodGet, e.path+editorQuery, "", 200)
}

func (e *rootEditor) input(key, intent string, generation, revision int) profileJSON {
	return profileJSON{"editor_id": "active-editor", "operation_key": key, "slot": "root", "intent": intent,
		"root_generation": generation, "slot_revision": revision, "draft": e.draft}
}

func (e *rootEditor) conflict(path string, in profileJSON, code string) {
	e.t.Helper()
	if a := e.b.do(http.MethodPost, path, draftJSON(e.t, in)); a.status != 409 || codeOf(e.t, a) != code {
		e.t.Fatalf("%s conflict = %d %s, want %s", path, a.status, a.body, code)
	}
}

func (e *rootEditor) run(api patClient, in profileJSON, state string) profileJSON {
	t := e.t
	t.Helper()
	op := api.json(http.MethodPost, e.path+"/operations", draftJSON(t, in), 200)
	if !strings.HasPrefix(op["id"].(string), "MT") || op["state"] != state || op["session_id"] != e.session ||
		op["slot"] != "root" || op["intent"] != in["intent"] || op["finished_at"] == nil {
		t.Fatalf("%s %v: %v, want %s", e.channel, in["operation_key"], op, state)
	}
	return op
}

func (e *rootEditor) sameResult(in, op, view profileJSON) {
	t := e.t
	t.Helper()
	repeat := e.run(e.b, in, op["state"].(string))
	got := e.a.json(http.MethodGet, e.path+"/operations/"+op["id"].(string)+editorQuery, "", 200)
	after := e.read()
	if !reflect.DeepEqual(op, repeat) || !reflect.DeepEqual(op, got) || !reflect.DeepEqual(op, after["last_operation"]) ||
		after["last_activity_at"] != view["last_activity_at"] || after["expires_at"] != view["expires_at"] {
		t.Fatalf("%s: repeated operation %v became %v / %v or renewed activity", e.channel, op, repeat, got)
	}
}

func (e *rootEditor) audited(op profileJSON) {
	t := e.t
	t.Helper()
	rows := e.h.text(t, `SELECT COALESCE(jsonb_agg(jsonb_build_array(action,details) ORDER BY action),'[]')::text
		FROM audit_log WHERE action LIKE 'message_test.%' AND actor_kind='user' AND api_token_id IS NOT NULL
		AND resource_public_id='`+e.id+`' AND details->>'operation_id'='`+op["id"].(string)+`'`)
	var got [][]any
	if err := json.Unmarshal([]byte(rows), &got); err != nil {
		t.Fatal(err)
	}
	reason, _ := op["reason"].(string)
	entry := func(state any, reason string) profileJSON {
		return profileJSON{"operation_id": op["id"], "slot": "root", "intent": op["intent"], "state": state, "reason": reason}
	}
	want := [][]any{{"message_test.accepted", entry("accepted", "")}, {"message_test.finished", entry(op["state"], reason)}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expected just acceptance and outcome without content: %s", rows)
	}
}

func (e *rootEditor) owner(op profileJSON) string {
	e.t.Helper()
	return e.h.text(e.t, `SELECT o.started_by FROM message_test_operations o JOIN replicas r
		ON r.replica_id=o.started_by AND r.message_profile_phase=3 WHERE o.public_id='`+op["id"].(string)+`'`)
}

func (e *rootEditor) address(generation, revision int) string {
	e.t.Helper()
	return e.h.text(e.t, fmt.Sprintf(`SELECT p.message_id FROM message_test_sessions s
		JOIN message_test_posts p ON p.org_id=s.org_id AND p.session_id=s.id
		WHERE s.public_id='%s' AND s.root_generation=%d AND s.root_revision=%d AND p.slot='root' AND p.is_current
		AND NOT p.in_discussion AND p.removal_state='pending' AND p.root_generation=s.root_generation
		AND p.revision=s.root_revision`, e.session, generation, revision))
}

type editorPost struct {
	id    string
	edits int
}

// Count the messages actually stored separately from receives at the HTTP boundary.
func (e *rootEditor) saved() []editorPost {
	e.t.Helper()
	var out []editorPost
	switch e.channel {
	case "mattermost":
		for _, p := range e.posts() {
			out = append(out, editorPost{p.ID, len(p.Edits)})
		}
	case "telegram":
		for _, p := range e.tg.messages(faketelegram.ChannelID) {
			out = append(out, editorPost{strconv.FormatInt(p.ID, 10), len(p.Edits)})
		}
	case "slack":
		for _, p := range e.sl.messages() {
			out = append(out, editorPost{p.TS, len(p.Edits)})
		}
	case "bridge":
		for _, p := range e.br.testMessages() {
			out = append(out, editorPost{p.ID, len(p.Edits)})
		}
	}
	return out
}

func (e *rootEditor) creates() []fakeserver.Request {
	e.t.Helper()
	return slices.DeleteFunc(fakeRequests(e.t, e.fake), func(r fakeserver.Request) bool {
		if e.channel == "telegram" {
			return r.Method != http.MethodPost || !strings.HasSuffix(r.Path, "/sendMessage")
		}
		return r.Method != http.MethodPost || r.Path != e.publish
	})
}

func (e *rootEditor) edits(id string) []fakeserver.Request {
	e.t.Helper()
	return slices.DeleteFunc(fakeRequests(e.t, e.fake), func(r fakeserver.Request) bool {
		switch e.channel {
		case "mattermost":
			return r.Method != http.MethodPut || r.Path != e.publish+"/"+id+"/patch"
		case "telegram":
			return r.Method != http.MethodPost || !strings.HasSuffix(r.Path, "/editMessageText")
		case "slack":
			return r.Method != http.MethodPost || r.Path != "/api/chat.update"
		default:
			return r.Method != http.MethodPatch || r.Path != e.publish+"/"+id
		}
	})
}

type editorResponse struct {
	answer
	err error
}

// A request may still be in flight when another operation starts or the
// server dies. Report errors on the test goroutine.
func (e *rootEditor) send(api patClient, body string) <-chan editorResponse {
	e.t.Helper()
	return e.sendAt(api, e.path+"/operations", body)
}

func (e *rootEditor) sendAt(api patClient, path, body string) <-chan editorResponse {
	t := e.t
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, api.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+api.token)
	req.Header.Set("Content-Type", "application/json")
	ch := make(chan editorResponse, 1)
	go func() {
		res, err := noFollow.Do(req)
		if err != nil {
			ch <- editorResponse{err: err}
			return
		}
		defer res.Body.Close()
		buf, err := io.ReadAll(res.Body)
		ch <- editorResponse{answer: answer{status: res.StatusCode, body: buf}, err: err}
	}()
	return ch
}

// Hold the first result before commit, after one external call. The
// second request must actually be waiting for that transaction when we
// release it. Neither step depends on the scheduler or a sleep.
func (e *rootEditor) race(in profileJSON, firstID, secondID string) profileJSON {
	t, h := e.t, e.h
	t.Helper()
	r1, r2 := h.Replicas[0], h.Replicas[1]
	if r1.PID() <= 0 || r2.PID() <= 0 || r1.PID() == r2.PID() || e.a.base == e.b.base ||
		firstID == "" || secondID == "" || firstID == secondID {
		t.Fatal("need two identified processes for the dispatch race")
	}
	lock, err := pgx.Connect(t.Context(), h.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close(context.WithoutCancel(t.Context()))
	if _, err := lock.Exec(t.Context(), `SELECT pg_advisory_lock(288, 1)`); err != nil {
		t.Fatal(err)
	}
	h.exec(t, `CREATE FUNCTION hold_editor_result() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN PERFORM pg_advisory_xact_lock(288, 1); RETURN NEW; END; $$;
		CREATE TRIGGER hold_editor_result BEFORE UPDATE ON message_test_operations FOR EACH ROW
		WHEN (NEW.state='unknown' AND NEW.operation_key='race') EXECUTE FUNCTION hold_editor_result()`)
	body := draftJSON(t, in)
	wait := func(ch <-chan editorResponse) profileJSON {
		r := <-ch
		if r.err != nil || r.status != 200 {
			t.Fatalf("concurrent send: %v %d %s", r.err, r.status, r.body)
		}
		var got profileJSON
		decode(t, r.answer, &got)
		return got
	}
	_, beforeA := counters(t, r1)
	_, beforeB := counters(t, r2)
	first := e.send(e.a, body)
	holder := fmt.Sprintf(`SELECT pid FROM pg_stat_activity WHERE datname=current_database()
		AND wait_event_type='Lock' AND %d=ANY(pg_blocking_pids(pid)) AND query LIKE '%%FinishMessageTestOperation%%'`,
		lock.PgConn().PID())
	eventually(t, "first process held while recording the result", func() bool {
		return h.count(t, "SELECT count(*) FROM ("+holder+") held") == 1
	})
	second := e.send(e.b, body)
	eventually(t, "second process blocked on the first process", func() bool {
		return h.count(t, `SELECT count(*) FROM pg_stat_activity w JOIN (`+holder+`) held
			ON held.pid=ANY(pg_blocking_pids(w.pid)) WHERE w.datname=current_database() AND w.wait_event_type='Lock'
			AND w.query LIKE '%LockMessageTestSession%'`) == 1
	})
	if _, err := lock.Exec(t.Context(), `SELECT pg_advisory_unlock(288, 1)`); err != nil {
		t.Fatal(err)
	}
	a, b := wait(first), wait(second)
	h.exec(t, "DROP TRIGGER hold_editor_result ON message_test_operations; DROP FUNCTION hold_editor_result()")
	_, afterA := counters(t, r1)
	_, afterB := counters(t, r2)
	if a["id"] != b["id"] || a["state"] != "unknown" || b["state"] != "unknown" ||
		e.owner(a) != firstID || afterA <= beforeA || afterB <= beforeB {
		t.Fatalf("race did not involve both processes %s / %s: %v %v", firstID, secondID, a, b)
	}
	t.Logf("dispatch race %s on replica %s (pid %d) with %s (pid %d): %v / %v",
		a["id"], firstID, r1.PID(), secondID, r2.PID(), a["state"], b["state"])
	return a
}

// The opener and preflight use the same interactive client. Find the
// earlier successful receive on the very same TCP connection as the POST.
func (e *rootEditor) warm(req fakeserver.Request) {
	e.t.Helper()
	for _, r := range fakeRequests(e.t, e.fake) {
		if r.RemoteAddr == "" || r.RemoteAddr != req.RemoteAddr {
			continue
		}
		if r.Path == req.Path && r.Method == req.Method {
			break
		}
		if r.Status/100 == 2 {
			return
		}
	}
	e.t.Fatalf("%s: the connection that lost its answer was not warmed", e.channel)
}

// Inspect callbacks before applying the preview mask. Every button must
// carry inert data, with no signing key, nonce or callback URL.
func editorActions(t *testing.T, parent string, node any) int {
	t.Helper()
	count := 0
	switch v := node.(type) {
	case []any:
		for _, child := range v {
			count += editorActions(t, parent, child)
		}
	case profileJSON:
		for key, item := range v {
			switch {
			case key == "integration":
				if x := item.(profileJSON); x["url"] != "" || x["context"].(profileJSON)["key_id"] != "" ||
					x["context"].(profileJSON)["secret"] != nil || x["context"].(profileJSON)["test"] != nil {
					t.Fatal("Mattermost action can call back")
				}
			case key == "callback_data" || key == "action" && parent == "context" || key == "data" && parent == "buttons" ||
				key == "value" && (parent == "elements" || parent == "options"):
				s, _ := item.(string)
				n, err := strconv.Atoi(strings.TrimPrefix(s, "preview-"))
				if err != nil || n < 0 || s != "preview-"+strconv.Itoa(n) {
					t.Fatalf("unexpected %s callback", key)
				}
				count++
			}
			count += editorActions(t, key, item)
		}
	}
	return count
}

func (e *rootEditor) inert(req fakeserver.Request, phrase string) {
	t := e.t
	t.Helper()
	var raw profileJSON
	if err := json.Unmarshal([]byte(req.Body), &raw); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(req.Body, "🧪 Test message") || !strings.Contains(req.Body, phrase) ||
		editorActions(t, "", raw) == 0 || raw["notify"] == true || strings.Contains(req.Body, "@channel") ||
		strings.Contains(req.Body, "<!here>") || strings.Contains(req.Body, "@everyone") {
		t.Fatalf("%s: missing mark, wrong draft, live mention or missing inert controls", e.channel)
	}
}

func (e *rootEditor) matchesPreview(req fakeserver.Request, preview profileJSON, structured bool) {
	t := e.t
	t.Helper()
	e.inert(req, "Editor synthetic first")
	wire, err := requestlog.Preview([]byte(req.Body))
	if err != nil {
		t.Fatal(err)
	}
	want := preview["technical"].(profileJSON)["payload"].(profileJSON)
	if preview["state"].(profileJSON)["firing_count"] != float64(1) ||
		!strings.Contains(preview["output"].(string), "Editor synthetic first") {
		t.Fatalf("wrong simulated %s sample", e.channel)
	}
	switch e.channel {
	case "telegram":
		// The unsigned technical view leaves the keyboard empty. Every
		// actual callback and the complete message text are checked.
		if wire["disable_notification"] != true {
			t.Fatal("loud Telegram publication")
		}
		delete(wire, "reply_markup")
		delete(want, "reply_markup")
	case "bridge":
		if wire["kind"] != "test" || wire["notify"] != false || len(wire["mentions"].([]any)) != 0 ||
			(wire["layout"] != nil) != structured {
			t.Fatal("unexpected Bridge envelope")
		}
		wire["kind"] = "root"
		if structured {
			layout := wire["layout"].(profileJSON)
			blocks := layout["blocks"].([]any)
			if blocks[0].(profileJSON)["kind"] != "test_marker" {
				t.Fatal("missing first marker in Layout")
			}
			layout["blocks"] = blocks[1:]
		}
	}
	// Keep all native text, colours, links and layout. Only the editor
	// mark differs from the same selected draft's preview.
	got := draftJSON(t, wire)
	for _, prefix := range []string{"🧪 Test message · ", `🧪 Test message\n\n`, `🧪 Test message\n`} {
		got = strings.ReplaceAll(got, prefix, "")
	}
	if expected := draftJSON(t, want); got != expected {
		t.Fatalf("%s sent %s, preview %s", e.channel, got, expected)
	}
}

// Advancing the development clock updates the other process asynchronously.
func (e *rootEditor) advance(seconds int) {
	e.t.Helper()
	now := advance(e.t, e.r, seconds)
	for _, r := range e.h.Replicas[1:] {
		eventually(e.t, "both processes on the same business clock", func() bool {
			return readClock(e.t, r).OffsetSeconds == now.OffsetSeconds
		})
	}
}

func (e *rootEditor) unknown(in, op, view profileJSON, before int) profileJSON {
	t := e.t
	t.Helper()
	if op["duplicate_risk"] != true || op["replacement_available"] != true ||
		op["reason"] != "outcome_unknown" || op["started_at"] == nil {
		t.Fatalf("ambiguous result without explicit recovery: %v", op)
	}
	e.advance(2)
	e.sameResult(in, op, view)
	e.audited(op)
	path := e.path + "/operations"
	changed := e.input(in["operation_key"].(string), "create", 0, 0)
	changed["draft"] = e.document("Editor changed before confirmation")
	e.conflict(path, changed, "message_test_key_conflict")
	e.conflict(path, e.input("new-key", "create", 0, 0), "message_test_slot_conflict")
	replace := e.input("send-new", "replace", 0, 0)
	replace["replaces_operation_id"] = op["id"]
	e.conflict(path, replace, "message_test_confirmation_required")
	replace["acknowledge_duplicate"] = true
	replace["draft"] = changed["draft"]
	e.conflict(path, replace, "message_test_confirmation_required")
	// Cancel is a local choice. Open the editor again after a clock
	// advance. Neither the read nor the failed confirmations sent work.
	e.advance(2)
	restored := e.read()
	if restored["last_activity_at"] != view["last_activity_at"] || restored["known_message_count"] != float64(0) ||
		restored["root_generation"] != float64(0) || restored["root_revision"] != float64(0) ||
		e.h.count(t, `SELECT count(*) FROM message_test_sessions s JOIN message_test_operations o
			ON o.org_id=s.org_id AND o.session_id=s.id WHERE s.public_id='`+e.session+`'`) != 1 ||
		e.h.count(t, `SELECT count(*) FROM message_test_operations WHERE public_id='`+op["id"].(string)+`'
			AND state='unknown' AND post_id IS NULL`) != 1 || len(e.creates()) != before+1 {
		t.Fatalf("%s: recovery recreated the message, inferred an ID or renewed activity", e.channel)
	}
	replace["draft"] = e.draft
	return replace
}

func (e *rootEditor) exercise(firstID, secondID string, structured bool) (string, string) {
	t := e.t
	t.Helper()
	before, existing := len(e.creates()), len(e.saved())
	if e.channel == "telegram" {
		e.draft = e.document("Editor synthetic first tg288draftcreate")
	}
	view := e.open(false)
	preview := e.a.json(http.MethodPost, profilePreviews, draftJSON(t, e.draft), 200)
	fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish, DisconnectAfter: true, Times: 1})
	in := e.input("race", "create", 0, 0)
	var op profileJSON
	if structured && len(e.h.Replicas) == 2 {
		op = e.race(in, firstID, secondID)
	} else {
		op = e.run(e.a, in, "unknown")
	}
	owner := e.owner(op)
	if firstID != "" && owner != firstID {
		t.Fatalf("%s: first request ran on %s, expected %s", e.channel, owner, firstID)
	}
	calls, messages := e.creates(), e.saved()
	if len(calls) != before+1 || len(messages) != existing+1 || calls[before].Status != 0 {
		t.Fatalf("%s: after disconnect, %d creates and %d messages", e.channel, len(calls)-before, len(messages)-existing)
	}
	e.warm(calls[before])
	e.matchesPreview(calls[before], preview, structured)
	replace := e.unknown(in, op, view, before)
	replacement := e.run(e.b, replace, "succeeded")
	other := e.owner(replacement)
	if secondID != "" && other != secondID || len(e.h.Replicas) == 2 && owner == other {
		t.Fatalf("%s: second process %s, expected %s, first %s", e.channel, other, secondID, owner)
	}
	e.audited(replacement)
	after := e.read()
	id := e.address(1, 1)
	calls, messages = e.creates(), e.saved()
	if after["last_activity_at"] == view["last_activity_at"] || after["known_message_count"] != float64(1) ||
		len(calls) != before+2 || len(messages) != existing+2 || messages[existing].id == id ||
		messages[existing+1].id != id || replacement["id"] == op["id"] || calls[before+1].Status/100 != 2 {
		t.Fatalf("%s: wanted exactly one more post, only %s known: %v", e.channel, id, messages)
	}
	if e.channel == "bridge" && (http.Header(calls[before].Headers).Get("Idempotency-Key") != op["id"] ||
		http.Header(calls[before+1].Headers).Get("Idempotency-Key") != replacement["id"]) {
		t.Fatal("Bridge must receive one distinct key per explicit create")
	}
	e.advance(3)
	e.sameResult(replace, replacement, after)
	edits := len(e.edits(id))
	update := e.input("edit", "update", 1, 1)
	update["draft"] = e.document("Editor revised text")
	if e.channel == "telegram" {
		update["draft"] = e.document("Editor revised text tg288draftedit")
	}
	edited := e.run(e.a, update, "succeeded")
	e.audited(edited)
	view = e.read()
	e.advance(2)
	e.sameResult(update, edited, view)
	messages = e.saved()
	requests := e.edits(id)
	if view["last_activity_at"] == after["last_activity_at"] || view["known_message_count"] != float64(1) ||
		edited["root_generation"] != float64(1) || edited["slot_revision"] != float64(2) ||
		e.address(1, 2) != id || e.owner(edited) != owner || len(e.creates()) != before+2 || len(requests) != edits+1 ||
		len(messages) != existing+2 || messages[existing].edits != 0 || messages[existing+1] != (editorPost{id, 1}) {
		t.Fatalf("%s: wrong address or unexpected send after edit: %v, %v", e.channel, messages, edited)
	}
	e.inert(requests[edits], "Editor revised text")
	t.Logf("%s (structured=%t): one warm lost create, one confirmed replacement, one edit. Owners %s and %s",
		e.channel, structured, owner, other)
	return owner, other
}

func TestEditorTestActivation(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newRootEditor(c, ids[0], "mattermost")
	view := e.open(false)
	create := e.input("new-root", "create", 0, 0)
	cleanup := draftJSON(t, profileJSON{"editor_id": "active-editor", "operation_key": "clean",
		"cleanup_revision": view["cleanup_revision"]})
	var open []string
	for i, channel := range []string{"mattermost", "telegram", "slack", "bridge"} {
		editor := newRootEditor(c, ids[i], channel)
		target := e.a.json(http.MethodPost, targetPreview, targetRequest(t, editor.id, nil), 200)
		open = append(open, draftJSON(t, profileJSON{"editor_id": "active-editor", "destination_id": editor.id,
			"draft": editor.draft, "confirmation": target["confirmation"], "acknowledge_ordinary": true}))
	}
	availability := func(ready bool) {
		t.Helper()
		for _, api := range []patClient{e.a, e.b} {
			me := api.json(http.MethodGet, "/api/v1/me", "", 200)
			if me["message_profiles_ready"] != true || me["message_tests_ready"] != ready {
				t.Fatalf("%s: expected profiles ready and editor ready=%t", api.base, ready)
			}
		}
	}
	availability(true)
	// Simulate a returning profile-only replica with the same version
	// label. Its registration closes the editor before it becomes visible.
	h.exec(t, `INSERT INTO replicas(replica_id,version,key_ids,started_at,refreshed_at,supports_attachments,message_profile_phase)
		SELECT 'returning-editor-reader',version,key_ids,clock_timestamp(),clock_timestamp(),true,2 FROM replicas LIMIT 1`)
	availability(false)
	for _, api := range []patClient{e.a, e.b} {
		for _, body := range open {
			api.json(http.MethodPost, editorSessions, body, http.StatusNotImplemented)
		}
		api.json(http.MethodGet, e.path+editorQuery, "", http.StatusNotImplemented)
		api.json(http.MethodPost, e.path+"/operations", draftJSON(t, create), http.StatusNotImplemented)
		api.json(http.MethodPost, e.path+"/cleanup", cleanup, http.StatusNotImplemented)
	}
	h.exec(t, "DELETE FROM replicas WHERE replica_id='returning-editor-reader'")
	if len(h.Replicas) == 2 {
		h.Replicas[1].Restart(t)
	}
	availability(false)
	if h.count(t, "SELECT count(*) FROM message_test_sessions") != 1 ||
		h.count(t, "SELECT count(*) FROM message_test_operations") != 0 || len(e.creates()) != 0 {
		t.Fatal("closed editor admitted work during the drain")
	}
	// The drain uses real time. Age only the departed registration in
	// this database and wait for the existing preparation poll.
	h.fixtureWrite(t, `UPDATE message_profile_drain SET editor_legacy_at=editor_legacy_at-interval '121 seconds' WHERE singleton`)
	waitForEditor(c)
	availability(true)
	op := e.run(e.b, create, "succeeded")
	if e.owner(op) == "" || len(e.creates()) != 1 {
		t.Fatal("expected one authorized publication after reactivation")
	}
	e.audited(op)
}

func TestEditorTestRootSessions(t *testing.T) {
	h := Start(t, DevProcess)
	if len(h.Replicas) != replicaCount(t) {
		t.Fatal("missing requested replica")
	}
	c, ids := newCompact(t, h, h.Replicas[0])
	const activity = `SELECT (SELECT count(*) FROM alert_groups) + (SELECT count(*) FROM timeline_entries)
		+ (SELECT count(*) FROM deliveries) + (SELECT count(*) FROM thread_replies)
		+ (SELECT count(*) FROM webhook_events) + (SELECT count(*) FROM delivery_events)`
	before := h.count(t, activity)
	metrics := make([]string, len(h.Replicas))
	for i, r := range h.Replicas {
		metrics[i], _ = counters(t, r)
	}
	var a, b string
	for i, channel := range []string{"mattermost", "telegram", "slack", "bridge"} {
		e := newRootEditor(c, ids[i], channel)
		if channel == "telegram" {
			// A second bot in the discussion group receives the same
			// automatic copies by webhook, without owning the test.
			e.fakeTelegramWebhook()
		}
		if channel == "bridge" {
			e.bridgeMode(true, false)
		}
		a, b = e.exercise(a, b, false)
		switch channel {
		case "telegram":
			e.checkTelegramCopies()
			// The chat still accepts new posts, but this bot can no longer edit.
			c.tg.member(faketelegram.ChannelID, faketelegram.Member{Status: faketelegram.StatusAdministrator, CanPostMessages: true})
			e.noEdit("unsupported", 2)
		case "bridge":
			// The fake models loss of the key store by disabling replays.
			e.bridgeMode(false, true)
			e.exercise(a, b, true)
			e.br.configure(`{"limits":{"max_body_length":4000,"edit_max_age_seconds":300}}`)
			e.advance(241)
			e.noEdit("edit_window_closed", 2)
		}
	}
	for i, r := range h.Replicas {
		if after, _ := counters(t, r); metrics[i] != after {
			t.Errorf("replica %d changed real delivery, command or page counters", r.PID())
		}
	}
	if h.count(t, activity) != before || h.count(t, `SELECT count(*) FROM message_profile_upgrade WHERE editor_ready`) != 1 ||
		h.count(t, `SELECT count(*) FROM audit_log WHERE action='destination.tested'`) != 0 {
		t.Fatal("editor changed real work, closed the gate or ran a Destination test")
	}
}

func (e *rootEditor) bridgeMode(replays, structured bool) {
	t := e.t
	t.Helper()
	config := func() profileJSON {
		var got profileJSON
		decode(t, call(t, http.MethodGet, e.br.fb+"/config", ""), &got)
		return got
	}
	caps := config()["capabilities"].(profileJSON)
	caps["structured_blocks"] = structured
	e.br.configure(draftJSON(t, profileJSON{"capabilities": caps, "replays": replays}))
	if config()["replays"] != replays ||
		e.a.json(http.MethodPost, "/api/v1/connections/"+e.br.conn+"/checks", "", 200)["ok"] != true {
		t.Fatalf("Bridge setup with replays=%t, structured_blocks=%t", replays, structured)
	}
}

func (e *rootEditor) noEdit(reason string, revision int) {
	t := e.t
	t.Helper()
	view, id := e.read(), e.address(1, revision)
	creates, edits := len(e.creates()), len(e.edits(id))
	input := e.input(reason, "update", 1, revision)
	input["draft"] = e.document("Editor unavailable edit")
	op := e.run(e.a, input, "failed")
	if op["reason"] != reason || op["replacement_available"] != (reason != "access_denied") {
		t.Fatalf("edit refusal %s: %v", reason, op)
	}
	e.audited(op)
	e.sameResult(input, op, view)
	if len(e.creates()) != creates || len(e.edits(id)) != edits || e.address(1, revision) != id {
		t.Fatalf("%s: a refused edit changed the message or published a new one", reason)
	}
}

func TestEditorTestRootRecovery(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newRootEditor(c, ids[3], "bridge")
	e.bridgeMode(false, false)
	view := e.open(false)
	h.exec(t, `CREATE FUNCTION deny_editor_success() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'refuse confirmation at commit'; END; $$;
		CREATE CONSTRAINT TRIGGER deny_editor_success AFTER UPDATE ON message_test_operations
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.state='succeeded')
		EXECUTE FUNCTION deny_editor_success()`)
	in := e.input("commit", "create", 0, 0)
	op := e.run(e.a, in, "unknown")
	h.exec(t, "DROP TRIGGER deny_editor_success ON message_test_operations; DROP FUNCTION deny_editor_success()")
	if got := e.creates(); len(got) != 1 || got[0].Status != 201 || len(e.saved()) != 1 ||
		http.Header(got[0].Headers).Get("Idempotency-Key") != op["id"] {
		t.Fatal("the refused commit must follow a successful Bridge create")
	}
	e.unknown(in, op, view, 0)

	if len(h.Replicas) == 2 {
		// The first process owns the fakes. Crash the second after
		// persistence, while the fake still withholds the response.
		view = e.open(false)
		fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish, Times: 1, DelayMs: 12000})
		in = e.input("crash", "create", 0, 0)
		ch := e.send(e.b, draftJSON(t, in))
		eventually(t, "Bridge saved the second operation", func() bool { return len(e.saved()) == 2 })
		started := e.read()["last_operation"].(profileJSON)
		if started["state"] != "started" || e.owner(started) == e.owner(op) {
			t.Fatal("expected an in-flight create owned by the second process")
		}
		h.Replicas[1].Crash(t)
		if reply := <-ch; reply.err == nil {
			t.Fatalf("crashed process answered %d", reply.status)
		}
		// Claims use the real clock. Put only the orphan's deadline
		// in the past, without waiting a minute or moving business time.
		h.exec(t, `UPDATE message_test_operations SET claim_until=clock_timestamp()-interval '1 second'
			WHERE state='started' AND public_id='`+started["id"].(string)+`'`)
		op = e.a.json(http.MethodGet, e.path+editorQuery, "", 200)["last_operation"].(profileJSON)
		if op["id"] != started["id"] || op["state"] != "unknown" {
			t.Fatalf("orphaned operation became %v", op)
		}
		h.Replicas[1].Start(t)
		e.unknown(in, op, view, 1)
		e.crashWithoutRead()
	}
}

func TestEditorTestRootAccess(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newRootEditor(c, ids[0], "mattermost")
	m := markSaves{t: t, api: e.a}
	dest := "/api/v1/destinations/" + e.id
	d, tag := m.read(dest)
	body := messengerBody(d)
	body["is_test"] = true
	_, tag = m.saved("mark", m.put(dest, body, tag))
	e.draft = profileJSON{"channel": e.channel, "profile_id": readBuiltinProfiles(t, e.a)["compact"]["id"],
		"source": profileJSON{"example": "single_alert"}}
	e.open(true)
	create := e.input("first", "create", 0, 0)
	op := e.run(e.a, create, "succeeded")
	e.audited(op)
	id := e.address(1, 1)
	update := e.input("next", "update", 1, 1)
	update["draft"] = e.document("Editor another draft")
	path := e.path + "/operations"
	read := path + "/" + op["id"].(string) + editorQuery
	foreign := runAdmin(c.mm, "Other", "another")
	foreign.json(http.MethodGet, e.path+editorQuery, "", 404)
	foreign.json(http.MethodGet, read, "", 404)
	foreign.json(http.MethodPost, path, draftJSON(t, update), 404)
	e.a.json(http.MethodGet, e.path+"?editor_id=other", "", 404)
	update["editor_id"] = "other"
	e.a.json(http.MethodPost, path, draftJSON(t, update), 404)
	update["editor_id"] = "active-editor"
	admin := newAgentSignedIn(t, e.r)
	for i, perms := range [][]string{
		{"destinations:read", "destinations:test", "templates:preview"},
		{"destinations:read", "destinations:test", "message-profiles:read"},
		{"destinations:read", "templates:preview", "message-profiles:read"},
	} {
		got := admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens",
			draftJSON(t, profileJSON{"name": fmt.Sprintf("partial-%d", i), "permissions": perms}), 201)
		limited := patClient{t: t, base: e.b.base, token: got["value"].(string)}
		limited.json(http.MethodGet, e.path+editorQuery, "", 403)
		limited.json(http.MethodGet, read, "", 403)
		limited.json(http.MethodPost, path, draftJSON(t, create), 403)
		limited.json(http.MethodPost, path, draftJSON(t, update), 403)
	}
	if len(e.edits(id)) != 0 || len(e.creates()) != 1 {
		t.Fatal("another user, editor or limited credential touched a message")
	}
	fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish + "/" + id, Times: 1, Status: 403, Body: `{"message":"policy"}`})
	e.noEdit("access_denied", 1)
	edited := e.run(e.b, update, "succeeded")
	e.audited(edited)
	if len(e.edits(id)) != 1 || e.address(1, 2) != id {
		t.Fatal("restoring permission did not edit the original message")
	}
	e.mm.fake(http.MethodDelete, e.fmm+"/posts/"+id, "")
	e.noEdit("gone", 2)
	last := e.read()["last_operation"].(profileJSON)
	replace := e.input("recreate", "replace", 1, 2)
	replace["draft"] = e.document("Editor unavailable edit")
	replace["replaces_operation_id"] = last["id"]
	e.conflict(path, replace, "message_test_confirmation_required")
	if len(e.creates()) != 1 {
		t.Fatal("a missing post or unconfirmed replacement sent another message")
	}
	replace["acknowledge_duplicate"] = true
	replaced := e.run(e.b, replace, "succeeded")
	e.audited(replaced)
	nextID := e.address(2, 3)
	if nextID == id || e.read()["known_message_count"] != float64(2) ||
		h.text(t, `SELECT p.message_id FROM message_test_posts p JOIN message_test_sessions s
			ON s.org_id=p.org_id AND s.id=p.session_id WHERE s.public_id='`+e.session+`'
			AND p.slot='root' AND NOT p.is_current AND p.root_generation=1`) != id {
		t.Fatal("the new generation did not preserve the previous known address")
	}
	// The old confirmation does not extend to a different channel, even
	// when both edits are by the same Admin and the public ID is stable.
	body["channel_id"] = fakemattermost.ChannelAlertsProd
	m.saved("change chat", m.put(dest, body, tag))
	e.conflict(path, e.input("moved", "update", 2, 3), "message_test_target_changed")
	e.conflict(path, create, "message_test_target_changed")
	e.b.json(http.MethodGet, read, "", 409)
	if len(e.creates()) != 2 || len(e.edits(id)) != 1 || len(e.edits(nextID)) != 0 {
		t.Fatal("a changed chat reused the old session")
	}
}

func (e *rootEditor) pressInert(id string) {
	t := e.t
	t.Helper()
	for _, att := range e.post(id).Attachments {
		if len(att.Actions) == 0 {
			continue
		}
		body := draftJSON(t, profileJSON{"post_id": id, "action_id": att.Actions[0].ID, "user_id": "u-alice"})
		if a := call(t, http.MethodPost, e.fmm+"/press", body, "Content-Type", "application/json"); a.status != 404 {
			t.Fatalf("an editor button had a callback: %d %s", a.status, a.body)
		}
		return
	}
	t.Fatal("no button to press")
}

func TestEditorTestRootExpiry(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newRootEditor(c, ids[0], "mattermost")
	e.open(false)
	in := e.input("first", "create", 0, 0)
	op := e.run(e.a, in, "succeeded")
	id, view := e.address(1, 1), e.read()
	deadline, err := time.Parse(time.RFC3339Nano, view["expires_at"].(string))
	if err != nil {
		t.Fatal(err)
	}
	activity, err := time.Parse(time.RFC3339Nano, view["last_activity_at"].(string))
	if err != nil || deadline.Sub(activity) != 4*time.Hour {
		t.Fatalf("idle deadline %v, activity %v, %v", deadline, activity, err)
	}
	e.pressInert(id)
	base := "/api/v1/destinations/" + e.id + "/test-runs"
	run := e.a.json(http.MethodPost, base, `{"source":{"kind":"example"}}`, 201)
	posts := e.saved()
	e.advance(3660)
	e.b.json(http.MethodPost, base+"/"+run["id"].(string)+"/steps", "", 404)
	e.sameResult(in, op, view)
	e.advance(10680)
	left := e.read()["remaining_seconds"].(float64)
	if left <= 0 || left > 60 {
		t.Fatalf("remaining seconds before four hours: %v", left)
	}
	e.sameResult(in, op, view)
	e.advance(60)
	e.a.json(http.MethodGet, e.path+editorQuery, "", 404)
	e.b.json(http.MethodGet, e.path+"/operations/"+op["id"].(string)+editorQuery, "", 404)
	e.b.json(http.MethodPost, e.path+"/operations", draftJSON(t, in), 404)
	e.a.json(http.MethodPost, e.path+"/operations", draftJSON(t, e.input("late", "update", 1, 1)), 404)
	e.pressInert(id)
	if !slices.Equal(posts, e.saved()) || len(e.edits(id)) != 0 || len(e.creates()) != 2 {
		t.Fatal("expiry, an inactive button or late request changed a messenger message")
	}
}

// Cause Broken through an actual Route. The ordinary tests still heal it
// only on success. Neither an editor refusal nor its success may do so.
func TestEditorTestRootBroken(t *testing.T) {
	for _, mode := range []string{"layout", "run"} {
		t.Run(mode, func(t *testing.T) {
			h := Start(t, DevProcess)
			c, ids := newCompact(t, h, h.Replicas[0])
			e := newRootEditor(c, ids[0], "mattermost")
			route := c.route("broken", "broken", []string{e.id}, nil)
			member := c.fmm + "/channels/" + fakemattermost.ChannelAlerts + "/members/" + fakemattermost.BotUserID
			c.fake(http.MethodDelete, member, "")
			c.group("failed", "Failed")
			c.alert("failed", "one", `{"team":"broken","cluster":"a"}`, "")
			c.notify("failed", "first notification")
			broken := c.waitHealth(e.id, "broken")
			hasAlert := func() bool { return slices.Contains(c.internalAlerts(), "MusterDestinationBroken") }
			eventually(t, "Broken raised its Internal alert", hasAlert)
			tested := func() int64 {
				return h.count(t, `SELECT count(*) FROM audit_log WHERE action='destination.tested' AND resource_public_id='`+e.id+`'`)
			}
			unchanged := func(n int64) {
				t.Helper()
				if !reflect.DeepEqual(c.health(e.id), broken) || !hasAlert() || tested() != n {
					t.Fatal("unexpected change to Broken, its Internal alert or the Destination test audit")
				}
			}
			ordinary := func(success bool) {
				t.Helper()
				if mode == "layout" {
					l := layoutTest{compact: c, h: h}
					got := l.sent(e.id, example, route, unsavedTestLayout)
					if success && got != "message:none,press:none" || !success && got != "message:fatal" {
						t.Fatalf("layout test: %s", got)
					}
					return
				}
				a := e.a.do(http.MethodPost, "/api/v1/destinations/"+e.id+"/test-runs", `{"source":{"kind":"example"}}`)
				var run testRun
				decode(t, a, &run)
				if a.status != 201 || len(run.Steps) != 1 || len(run.Steps[0].Requests) == 0 ||
					(run.Steps[0].Requests[0].ErrorClass == "none") != success {
					t.Fatalf("first test step: %d %s", a.status, a.body)
				}
			}
			n := tested()
			ordinary(false)
			unchanged(n + 1)
			c.fake(http.MethodPut, member, "")
			view := e.open(false)
			before := len(e.creates())
			fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish, Times: 1, Status: 403, Body: `{"message":"policy"}`})
			in := e.input("refused", "create", 0, 0)
			refused := e.run(e.a, in, "failed")
			e.audited(refused)
			e.sameResult(in, refused, view)
			unchanged(n + 1)
			op := e.run(e.b, e.input("retry", "create", 0, 0), "succeeded")
			e.audited(op)
			unchanged(n + 1)
			if len(e.creates()) != before+2 || e.address(1, 1) == "" {
				t.Fatal("expected one refusal and one editor publication")
			}
			ordinary(true)
			c.waitHealth(e.id, "healthy")
			eventually(t, "ordinary test resolved the Internal alert", func() bool { return !hasAlert() })
			if tested() != n+2 {
				t.Fatal("ordinary tests lost their Audit log entries")
			}
		})
	}
}

// Do not use the session or operation API after the send. The previous
// recovery case covers a read by a live replica. Here only pruning can
// record the outcome before the foreign keys cascade.
func (e *rootEditor) crashWithoutRead() {
	t, h := e.t, e.h
	t.Helper()
	e.open(false)
	before := len(e.creates())
	fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish, Times: 1, DelayMs: 12000})
	ch := e.send(e.b, draftJSON(t, e.input("abandoned", "create", 0, 0)))
	eventually(t, "Bridge persisted the abandoned post", func() bool { return len(e.saved()) == before+1 })
	id := h.text(t, `SELECT o.public_id FROM message_test_operations o JOIN message_test_sessions s
		ON s.org_id=o.org_id AND s.id=o.session_id WHERE s.public_id='`+e.session+`' AND o.state='started'`)
	after := e.saved()
	h.Replicas[1].Crash(t)
	if reply := <-ch; reply.err == nil {
		t.Fatalf("crashed owner answered %d", reply.status)
	}
	if h.count(t, `SELECT count(*) FROM audit_log WHERE details->>'operation_id'='`+id+`' AND action='message_test.finished'`) != 0 {
		t.Fatal("the owner already recorded a result")
	}
	advance(t, e.r, 14401)
	eventually(t, "short-lived pruning removed the idle session", func() bool {
		return h.count(t, `SELECT count(*) FROM message_test_sessions WHERE public_id='`+e.session+`'`) == 0
	})
	advance(t, e.r, 60)
	e.audited(profileJSON{"id": id, "intent": "create", "state": "unknown", "reason": "outcome_unknown"})
	if h.count(t, `SELECT count(*) FROM message_test_operations WHERE public_id='`+id+`'`) != 0 ||
		len(e.creates()) != before+1 || !slices.Equal(after, e.saved()) {
		t.Fatal("pruning retained the orphan or changed the Bridge posts")
	}
	h.Replicas[1].Start(t)
}

func (e *rootEditor) fakeTelegramWebhook() {
	e.t.Helper()
	e.mm.fake(http.MethodPut, fmt.Sprintf("%s/chats/%d/members/%d", e.tg.ftg, faketelegram.GroupID,
		faketelegram.SecondBotID), `{"status":"administrator"}`)
	e.a.json(http.MethodPost, "/api/v1/connections", fmt.Sprintf(`{"type":"telegram","name":"editor-webhook",
		"bot_token":%q,"bot_api_base_url":%q,"update_mode":"webhook","proxy":{"enabled":false},
		"limiter":{"limit":15,"per_seconds":1}}`, faketelegram.SecondBotToken, e.fake), http.StatusCreated)
	waitInFlight(e.t, e.fake, "/getUpdates")
}

func (e *rootEditor) checkTelegramCopies() {
	t, h := e.t, e.h
	t.Helper()
	posts := e.saved()
	if len(posts) != 2 {
		t.Fatalf("wanted the lost post and its replacement, got %v", posts)
	}
	// Both the posting bot and the second bot receive the two creates
	// and one edit. Each retains the copy address and channel origin.
	query := fmt.Sprintf(`WITH logs AS MATERIALIZED (
		SELECT operation, CASE operation WHEN 'update' THEN jsonb_build_array(request_body::jsonb)
		    ELSE response_body::jsonb->'result' END AS updates FROM request_log
		WHERE (operation='update' AND request_body LIKE '%%is_automatic_forward%%')
		    OR (operation='getUpdates' AND response_body LIKE '%%is_automatic_forward%%')
	), copies AS (
		SELECT operation, u ? 'edited_message' AS edited, coalesce(u->'message',u->'edited_message') AS m
		FROM logs CROSS JOIN LATERAL jsonb_array_elements(updates) u
	)
	SELECT count(DISTINCT (operation,edited,m->'forward_origin'->>'message_id')) FROM copies
	WHERE m->>'is_automatic_forward'='true' AND m->>'text'='[redacted]' AND (m->>'message_id')::bigint>0
	    AND m->'chat'->>'id'='%d' AND m->'forward_origin'->'chat'->>'id'='%d'
	    AND (m->'forward_origin'->>'message_id'='%s' OR (NOT edited AND m->'forward_origin'->>'message_id'='%s'))`,
		faketelegram.GroupID, faketelegram.ChannelID, posts[1].id, posts[0].id)
	eventually(t, "masked Telegram create, replacement and edit on both transports", func() bool {
		return h.count(t, query) == 6
	})
	if h.count(t, `SELECT count(*) FROM request_log r WHERE to_jsonb(r)::text LIKE '%tg288draft%'`) != 0 {
		t.Fatal("Telegram recorded a draft in the Request log")
	}
}

func TestEditorTestRootSource(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newRootEditor(c, ids[0], "mattermost")
	source := readBuiltinProfiles(t, e.a)["compact"]
	profile := e.a.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{
		"source_id": source["id"], "source_etag": source["etag"], "name": "Editor source",
	}), http.StatusCreated)
	e.draft = profileJSON{"channel": e.channel, "profile_id": profile["id"], "source": profileJSON{"example": "single_alert"}}
	e.open(false)
	target := e.a.json(http.MethodPost, targetPreview, targetRequest(t, e.id, nil), 200)
	for _, tc := range []struct {
		field   string
		value   any
		pointer string
		status  int
	}{
		{"destination_id", ids[1], "/draft/destination_id", 422},
		{"simulation", profileJSON{"resolved_indices": []int{}, "resolved_count": 0}, "/draft/simulation/resolved_indices", 422},
		{"simulation", profileJSON{"started_at": "2026-02-30T03:00:00Z"}, "/draft/simulation/started_at", 400},
	} {
		draft := e.document("must not be sent")
		draft[tc.field] = tc.value
		open := profileJSON{"editor_id": "active-editor", "destination_id": e.id, "draft": draft,
			"confirmation": target["confirmation"], "acknowledge_ordinary": true}
		run := e.input("invalid", "create", 0, 0)
		run["draft"] = draft
		for url, in := range map[string]profileJSON{editorSessions: open, e.path + "/operations": run} {
			a := e.a.do(http.MethodPost, url, draftJSON(t, in))
			if path, _ := firstError(t, a); a.status != tc.status || path != tc.pointer {
				t.Fatalf("expected %d at %s, got %d %s", tc.status, tc.pointer, a.status, a.body)
			}
		}
	}
	if h.count(t, "SELECT count(*) FROM message_test_sessions") != 1 || h.count(t, "SELECT count(*) FROM message_test_operations") != 0 ||
		h.count(t, "SELECT count(*) FROM audit_log WHERE action='message_test.accepted'") != 0 || len(e.creates()) != 0 {
		t.Fatal("invalid drafts opened a session or accepted a send")
	}
	op := e.run(e.a, e.input("initial", "create", 0, 0), "succeeded")
	reads := []string{e.path + editorQuery, e.path + "/operations/" + op["id"].(string) + editorQuery}
	for _, path := range reads {
		e.b.json(http.MethodGet, path, "", 200)
	}
	e.a.json(http.MethodPut, profileURL(profile), `{"name":"Editor source renamed"}`, 200, "If-Match", profile["etag"].(string))
	for _, path := range reads {
		e.b.json(http.MethodGet, path, "", 412)
	}
	if len(e.creates()) != 1 {
		t.Fatal("a stale source caused another send")
	}
}

func TestEditorTestRootTelegramPresses(t *testing.T) {
	for _, mode := range []string{"long_polling", "webhook"} {
		t.Run(mode, func(t *testing.T) {
			h := Start(t, DevProcess)
			c, ids := newCompact(t, h, h.Replicas[0])
			e := newRootEditor(c, ids[1], "telegram")
			operation := "getUpdates"
			if mode == "webhook" {
				e.tg.setMode(mode)
				operation = "update"
			} else {
				waitInFlight(t, e.fake, "/getUpdates")
			}
			timeline := h.count(t, "SELECT count(*) FROM timeline_entries")
			before := make([]string, len(h.Replicas))
			for i, r := range h.Replicas {
				before[i], _ = counters(t, r)
			}
			e.draft = e.document("tg288draftcreate")
			e.open(false)
			e.run(e.a, e.input("publish", "create", 0, 0), "succeeded")
			id := e.address(1, 1)
			press := func(marker string) {
				t.Helper()
				posts := e.tg.messages(faketelegram.ChannelID)
				if len(posts) != 1 || strconv.FormatInt(posts[0].ID, 10) != id || !strings.Contains(posts[0].Text, marker) {
					t.Fatal("missing the original marked channel post")
				}
				labels := buttons(t, posts[0].ReplyMarkup)
				if len(labels) == 0 {
					t.Fatal("missing editor button")
				}
				answer := e.tg.press(posts[0].ID, 5001, labels[0], "")
				if !answer.OK || answer.Text != "This button could not be verified; nothing was changed." {
					t.Fatalf("editor button: %+v", answer)
				}
				// Check this press, including the original channel address,
				// even when the poll also carried another update.
				query := fmt.Sprintf(`WITH logs AS MATERIALIZED (
					SELECT CASE operation WHEN 'update' THEN jsonb_build_array(request_body::jsonb)
						ELSE response_body::jsonb->'result' END AS updates
					FROM request_log WHERE operation='%s' AND
						(request_body LIKE '%%callback_query%%' OR response_body LIKE '%%callback_query%%')
				)
				SELECT count(*) FROM logs CROSS JOIN LATERAL jsonb_array_elements(updates) u
				WHERE u#>>'{callback_query,id}'='%s' AND u#>>'{callback_query,data}'='preview-0'
					AND u#>>'{callback_query,message,message_id}'='%s'
					AND u#>>'{callback_query,message,chat,id}'='%d'
					AND u#>>'{callback_query,message,text}'='[redacted]'`,
					operation, answer.CallbackQueryID, id, faketelegram.ChannelID)
				eventually(t, "masked "+mode+" editor callback", func() bool { return h.count(t, query) == 1 })
				if h.count(t, `SELECT count(*) FROM request_log r WHERE to_jsonb(r)::text LIKE '%tg288draft%'`) != 0 {
					t.Fatal("a Telegram callback retained draft content")
				}
			}
			press("tg288draftcreate")
			e.draft = e.document("tg288draftedit")
			e.run(e.b, e.input("edit", "update", 1, 1), "succeeded")
			press("tg288draftedit")
			e.advance(14401)
			eventually(t, "expired session removed", func() bool {
				return h.count(t, `SELECT count(*) FROM message_test_sessions WHERE public_id='`+e.session+`'`) == 0
			})
			// An ordinary comment closes the long-poll gap after the
			// four-hour jump and contains a nested copy of the post.
			e.mm.fake(http.MethodPost, e.tg.ftg+"/comment", fmt.Sprintf(
				`{"post_id":%s,"from":{"id":7001},"text":"ordinary288comment"}`, id))
			if mode == "long_polling" {
				e.tg.updatesReceived()
			}
			eventually(t, "ordinary comment retained with its reply reference", func() bool {
				return h.count(t, `SELECT count(*) FROM request_log WHERE operation='`+operation+`'
					AND (request_body LIKE '%ordinary288comment%' AND request_body LIKE '%reply_to_message%'
					OR response_body LIKE '%ordinary288comment%' AND response_body LIKE '%reply_to_message%')`) > 0
			})
			press("tg288draftedit")
			for i, r := range h.Replicas {
				if after, _ := counters(t, r); before[i] != after {
					t.Fatalf("press changed delivery, command or page counters on %d", r.PID())
				}
			}
			if len(e.creates()) != 1 || len(e.edits(id)) != 1 || h.count(t, "SELECT count(*) FROM timeline_entries") != timeline {
				t.Fatal("inert presses caused a command or additional writes")
			}
		})
	}
}

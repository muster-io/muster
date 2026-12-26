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

	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/fakes/fakeslack"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
)

func cleanupInput(view profileJSON, key string) profileJSON {
	return profileJSON{"editor_id": "active-editor", "operation_key": key, "cleanup_revision": view["cleanup_revision"]}
}

func (e *replyEditor) cleanup(api patClient, in profileJSON) profileJSON {
	e.t.Helper()
	return api.json(http.MethodPost, e.path+"/cleanup", draftJSON(e.t, in), 200)
}

func editorCleanupItem(slot string, generation, revision int, current bool, state string) profileJSON {
	return profileJSON{"root_generation": float64(generation), "slot": slot, "slot_revision": float64(revision),
		"current": current, "discussion_copy": false, "state": state}
}

func (e *replyEditor) checkCleanup(got profileJSON, remaining, unlocated int, items ...profileJSON) {
	t := e.t
	t.Helper()
	actual, ok := got["items"].([]any)
	if !ok || len(got) != 4 || got["session_id"] != e.session || len(actual) != len(items) ||
		got["remaining_count"] != float64(remaining) || got["unlocated_count"] != float64(unlocated) {
		t.Fatalf("%s cleanup returned %d items, %v remaining, %v unlocated, want %d/%d/%d",
			e.channel, len(actual), got["remaining_count"], got["unlocated_count"], len(items), remaining, unlocated)
	}
	for i, item := range items {
		if !reflect.DeepEqual(actual[i], item) {
			row, _ := actual[i].(profileJSON)
			t.Fatalf("%s cleanup item %d: got %v/%v/%v/%v, want %v", e.channel, i,
				row["root_generation"], row["slot"], row["slot_revision"], row["state"], item)
		}
	}
}

// Count requests received by the fake, including refused calls and calls
// whose response was lost. Do not infer order or success from the database.
func (e *replyEditor) checkDeletes(want ...string) []fakeserver.Request {
	t := e.t
	t.Helper()
	var ids []string
	var calls []fakeserver.Request
	for _, r := range fakeRequests(t, e.fake) {
		switch {
		case r.Method == http.MethodDelete && strings.HasPrefix(r.Path, e.publish+"/"):
			if r.Body != "" || r.Query != "" || http.Header(r.Headers).Get("Idempotency-Key") != "" {
				t.Fatal("unexpected payload or key on DELETE")
			}
			ids = append(ids, strings.TrimPrefix(r.Path, e.publish+"/"))
		case r.Method == http.MethodPost && r.Path == "/api/chat.delete":
			var address map[string]string
			if json.Unmarshal([]byte(r.Body), &address) != nil || address["channel"] != fakeslack.ChannelAlerts {
				t.Fatal("invalid Slack delete address")
			}
			ids = append(ids, address["ts"])
		case r.Method == http.MethodPost && strings.HasSuffix(r.Path, "/deleteMessage"):
			var address map[string]int64
			if json.Unmarshal([]byte(r.Body), &address) != nil {
				t.Fatal("invalid Telegram delete address")
			}
			ids = append(ids, fmt.Sprintf("%d/%d", address["chat_id"], address["message_id"]))
		default:
			continue
		}
		calls = append(calls, r)
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("%s removal order %v, want %v", e.channel, ids, want)
	}
	return calls
}

// Each address attempted has one acceptance and one result, including
// a refusal before dispatch and an uncertain result after a crash.
func (e *replyEditor) auditedCleanup(want int64) {
	t, h := e.t, e.h
	t.Helper()
	ops := ` FROM message_test_operations o JOIN message_test_sessions s ON s.org_id=o.org_id AND s.id=o.session_id
		WHERE s.public_id='` + e.session + `' AND o.intent='remove'`
	if n := h.count(t, `SELECT count(*)`+ops); n != want {
		t.Fatalf("%s: got %d removal attempts, want %d", e.channel, n, want)
	}
	if bad := h.count(t, `SELECT count(*)`+ops+` AND NOT (
		SELECT count(*)=2 AND count(*) FILTER (WHERE action='message_test.accepted' AND details->>'state'='accepted'
			AND details->>'removal_state'='accepted')=1
			AND count(*) FILTER (WHERE action='message_test.finished' AND details->>'state'=o.state
				AND details->>'removal_state' IS NOT NULL)=1
			AND bool_and(actor_kind='user' AND api_token_id IS NOT NULL AND resource_public_id='`+e.id+`'
				AND details->>'intent'='remove' AND details->>'slot'=o.slot
				AND (details->>'root_generation')::bigint=o.root_generation AND (details->>'slot_revision')::bigint=o.slot_revision
				AND details - ARRAY['slot','root_generation','slot_revision','operation_id','intent','state','reason','removal_state']='{}'::jsonb)
		FROM audit_log a WHERE a.org_id=o.org_id AND details->>'operation_id'=o.public_id)`); bad != 0 {
		t.Fatalf("%s: %d incomplete or unexpected removal audit pairs", e.channel, bad)
	}
}

func TestEditorCleanupMattermost(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newReplyEditor(c, ids[0], "mattermost")
	e.publishRoot()
	old := e.parent
	_, first := e.create(e.attempt("first", "reminder", "create", 0))
	_, absent := e.create(e.attempt("second", "resolved", "create", 0))
	// The original still exists despite the failed read. Replacing it
	// must retain both generations, including the same event on both.
	stale := cleanupInput(e.read(), "stale")
	fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish + "/" + old, Times: 1, Status: 404, Body: `{"message":"gone"}`})
	refusal := e.run(e.b, e.input("root_missing", "update", 1, 1), "failed")
	if refusal["reason"] != "gone" || refusal["replacement_available"] != true {
		t.Fatal("failed to establish the replacement precondition")
	}
	replace := e.input("replacement", "replace", 1, 1)
	replace["replaces_operation_id"], replace["acknowledge_duplicate"] = refusal["id"], true
	e.run(e.a, replace, "succeeded")
	e.generation, e.parent = 2, e.address(2, 2)
	e.thread = e.parent
	_, next := e.create(e.attempt("next", "reminder", "create", 0))
	e.mm.fake(http.MethodDelete, e.fmm+"/posts/"+absent, "")
	// An unrelated bot also posted in the Thread. A root DELETE would
	// cascade to this reply even if all the editor's bindings were gone.
	var foreign struct{ ID string }
	decode(t, call(t, http.MethodPost, e.fake+e.publish, draftJSON(t, profileJSON{
		"channel_id": fakemattermost.ChannelAlerts, "root_id": e.parent, "message": "other bot"}),
		"Authorization", "Bearer "+fakemattermost.SecondBotToken, "Content-Type", "application/json"), &foreign)
	control := e.post(foreign.ID)
	if control.UserID != fakemattermost.SecondBotUserID || control.RootID != e.parent {
		t.Fatal("missing foreign reply")
	}
	path := e.path + "/cleanup"
	e.conflict(path, stale, "message_test_slot_conflict")
	view := e.read()
	in := cleanupInput(view, "manual")
	other := runAdmin(c.mm, "Other", "another")
	other.json(http.MethodPost, path, draftJSON(t, in), 404)
	admin := newAgentSignedIn(t, e.r)
	token := admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens", draftJSON(t, profileJSON{
		"name": "partial", "permissions": []string{"destinations:read", "message-profiles:read", "templates:preview"}}), 201)
	limited := patClient{t: t, base: e.b.base, token: token["value"].(string)}
	limited.json(http.MethodPost, path, draftJSON(t, in), 403)
	in["message_id"] = foreign.ID
	e.a.json(http.MethodPost, path, draftJSON(t, in), 400)
	delete(in, "message_id")
	e.checkDeletes()
	e.auditedCleanup(0)

	e.advance(1)
	fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish + "/" + first, Times: 1, Status: 503, Body: `{"message":"busy"}`})
	result := e.cleanup(e.b, in)
	items := []profileJSON{
		editorCleanupItem("reminder", 1, 1, false, "retryable"), editorCleanupItem("resolved", 1, 1, false, "absent"),
		editorCleanupItem("reminder", 2, 1, true, "removed"), editorCleanupItem("root", 1, 1, false, "unsupported"),
		editorCleanupItem("root", 2, 2, true, "unsupported"),
	}
	e.checkCleanup(result, 3, 0, items...)
	e.checkDeletes(next)
	e.auditedCleanup(5)
	partial := e.read()
	if partial["expires_at"] == view["expires_at"] || !reflect.DeepEqual(partial["cleanup"], result) ||
		e.post(first).DeleteAt != 0 || e.post(next).DeleteAt == 0 || e.post(absent).DeleteAt == 0 {
		t.Fatal("wrong partial outcome or renewal")
	}
	e.advance(1)
	if !reflect.DeepEqual(e.cleanup(e.a, in), result) || e.read()["expires_at"] != partial["expires_at"] {
		t.Fatal("replaying a completed request retried or renewed it")
	}
	e.checkDeletes(next)
	e.auditedCleanup(5)
	items[0]["state"] = "removed"
	e.checkCleanup(e.cleanup(e.a, cleanupInput(partial, "retry")), 2, 0, items...)
	e.checkDeletes(next, first)
	e.auditedCleanup(8)
	if e.post(first).DeleteAt == 0 || e.post(old).DeleteAt != 0 || e.post(e.parent).DeleteAt != 0 ||
		!reflect.DeepEqual(e.post(foreign.ID), control) {
		t.Fatal("cleanup missed an old reply or cascaded to another post")
	}
	// An independently removed root can be reported absent by a GET.
	before := e.read()
	e.advance(1)
	e.mm.fake(http.MethodDelete, e.fmm+"/posts/"+old, "")
	items[3]["state"] = "absent"
	e.checkCleanup(e.cleanup(e.b, cleanupInput(before, "absent")), 1, 0, items...)
	if e.read()["expires_at"] != before["expires_at"] || !reflect.DeepEqual(e.post(foreign.ID), control) {
		t.Fatal("absence renewed the session or affected another post")
	}
	e.checkDeletes(next, first)
	e.auditedCleanup(10)
}

func TestEditorCleanupSlack(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newReplyEditor(c, ids[2], "slack")
	empty := cleanupInput(e.open(false), "empty")
	e.checkCleanup(e.cleanup(e.a, empty), 0, 0)
	e.run(e.a, e.input("root", "create", 0, 0), "succeeded")
	e.generation, e.parent = 1, e.address(1, 1)
	e.thread = e.parent
	path := e.path + "/cleanup"
	e.conflict(path, empty, "message_test_slot_conflict")
	_, first := e.create(e.attempt("first", "ack_timeout", "create", 0))
	_, second := e.create(e.attempt("second", "resolved", "create", 0))
	stale := cleanupInput(e.read(), "manual")
	e.edit(e.attempt("revised", "ack_timeout", "update", 1), first)
	e.conflict(path, stale, "message_test_slot_conflict")
	e.auditedCleanup(0)
	e.checkDeletes()
	fakeFault(t, e.fake, fakeserver.Fault{Path: "/api/chat.delete", Times: 1, Status: 200,
		Body: `{"ok":false,"error":"cant_delete_message"}`})
	in := cleanupInput(e.read(), "manual")
	partial := e.cleanup(e.b, in)
	items := []profileJSON{
		editorCleanupItem("ack_timeout", 1, 2, true, "inaccessible"), editorCleanupItem("resolved", 1, 1, true, "removed"),
		editorCleanupItem("root", 1, 1, true, "pending"),
	}
	e.checkCleanup(partial, 2, 0, items...)
	e.conflict(path, stale, "message_test_key_conflict")
	if !reflect.DeepEqual(e.cleanup(e.a, in), partial) || !slices.Equal(e.children(), []editorPost{{first, 1}}) {
		t.Fatal("a refused Slack child was lost or a repeat issued another attempt")
	}
	e.checkDeletes(first, second)
	e.auditedCleanup(2)
	items[0]["state"], items[2]["state"] = "removed", "removed"
	done := e.cleanup(e.a, cleanupInput(e.read(), "retry"))
	e.checkCleanup(done, 0, 0, items...)
	view := e.read()
	if len(e.sl.messages()) != 0 || view["known_message_count"] != float64(0) || !reflect.DeepEqual(view["cleanup"], done) {
		t.Fatal("Slack removal incomplete")
	}
	e.checkDeletes(first, second, first, e.parent)
	e.auditedCleanup(4)
}

func TestEditorCleanupUnlocated(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newReplyEditor(c, ids[2], "slack")
	e.publishRoot()
	view := e.read()
	fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish, Times: 1, DisconnectAfter: true})
	e.reply(e.b, e.attempt("lost", "reminder", "create", 0), "unknown")
	saved := e.children()
	if len(saved) != 1 || e.read()["cleanup_revision"] != view["cleanup_revision"] {
		t.Fatal("unconfirmed reply did not persist or acquired an address")
	}
	e.checkCleanup(e.cleanup(e.a, cleanupInput(view, "manual")), 1, 1, editorCleanupItem("root", 1, 1, true, "pending"))
	e.advance(4 * 3600)
	e.b.json(http.MethodPost, e.path+"/cleanup", draftJSON(t, cleanupInput(view, "later")), 404)
	if !slices.Equal(e.children(), saved) {
		t.Fatal("cleanup or expiry removed the unknown reply or its parent")
	}
	e.checkDeletes()
	e.auditedCleanup(0)
}

func TestEditorCleanupTelegram(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newReplyEditor(c, ids[1], "telegram")
	e.mm.fake(http.MethodPut, e.tg.ftg+"/config", `{"withhold_copies":true}`)
	e.publishRoot()
	post, err := strconv.ParseInt(e.parent, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "withheld automatic copy", func() bool { return e.tg.copyOf(post) != nil })
	before := e.read()
	unlinked := cleanupInput(before, "unlinked")
	root := editorCleanupItem("root", 1, 1, true, "pending")
	e.checkCleanup(e.cleanup(e.a, unlinked), 1, 0, root)
	e.advance(1)
	e.mm.fake(http.MethodPost, e.tg.ftg+"/comment", fmt.Sprintf(`{"post_id":%d,"from":{"id":7001},"text":"observed"}`, post))
	e.discussion()
	linked := e.read()
	if e.parent != e.thread || before["expires_at"] != linked["expires_at"] || before["cleanup_revision"] == linked["cleanup_revision"] {
		t.Fatal("expected equal local IDs, a new binding and no renewal")
	}
	path := e.path + "/cleanup"
	e.conflict(path, unlinked, "message_test_slot_conflict")
	_, child := e.create(e.attempt("child", "reminder", "create", 0))
	member := faketelegram.Member{Status: faketelegram.StatusAdministrator, CanPostMessages: true}
	e.tg.member(faketelegram.GroupID, member)
	in := cleanupInput(e.read(), "manual")
	// Redirecting the channel to a different discussion must not move
	// either address, even if the publication still has the same ID.
	fakeFault(t, e.fake, fakeserver.Fault{Path: "/bot*/getChat", BodyContains: faketelegram.ChannelUsername,
		Times: 1, Status: 200, Body: fmt.Sprintf(`{"ok":true,"result":{"id":%d,"type":"channel","title":"Muster alerts","linked_chat_id":-1001999999999}}`,
			faketelegram.ChannelID)})
	e.conflict(path, in, "message_test_target_changed")
	e.checkDeletes()
	e.auditedCleanup(0)
	partial := e.cleanup(e.b, in)
	reply := editorCleanupItem("reminder", 1, 1, true, "removed")
	copyPost := editorCleanupItem("root", 1, 1, true, "inaccessible")
	copyPost["discussion_copy"] = true
	e.checkCleanup(partial, 2, 0, reply, copyPost, root)
	if len(e.tg.botReplies()) != 0 || e.tg.copyOf(post) == nil || len(e.tg.messages(faketelegram.ChannelID)) != 1 {
		t.Fatal("refused copy removal affected the wrong chat")
	}
	member.CanDeleteMessages = true
	e.tg.member(faketelegram.GroupID, member)
	if !reflect.DeepEqual(e.cleanup(e.a, in), partial) {
		t.Fatal("regaining access retried a previous command")
	}
	group := fmt.Sprintf("%d/", faketelegram.GroupID)
	e.checkDeletes(group + child)
	e.auditedCleanup(2)
	copyPost["state"], root["state"] = "removed", "removed"
	done := e.cleanup(e.a, cleanupInput(e.read(), "now_allowed"))
	e.checkCleanup(done, 0, 0, reply, copyPost, root)
	remaining := e.tg.messages(faketelegram.GroupID)
	if len(remaining) != 1 || remaining[0].From == nil || remaining[0].From.ID != 7001 ||
		len(e.tg.messages(faketelegram.ChannelID)) != 0 || !reflect.DeepEqual(e.read()["cleanup"], done) {
		t.Fatal("expected only the person's comment after both removals")
	}
	e.checkDeletes(group+child, group+e.thread, fmt.Sprintf("%d/%s", faketelegram.ChannelID, e.parent))
	e.auditedCleanup(4)
}

func TestEditorCleanupBridge(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newReplyEditor(c, ids[3], "bridge")
	e.bridgeMode(false, false)
	e.publishRoot()
	_, child := e.create(e.attempt("child", "reminder", "create", 0))
	view := e.read()
	e.advance(2)
	var cfg profileJSON
	decode(t, call(t, http.MethodGet, e.br.fb+"/config", ""), &cfg)
	caps := cfg["capabilities"].(profileJSON)
	original := caps["delete"]
	delete(caps, "delete")
	configure := func() { e.br.configure(draftJSON(t, profileJSON{"capabilities": caps})) }
	configure()
	reply := editorCleanupItem("reminder", 1, 1, true, "unsupported")
	root := editorCleanupItem("root", 1, 1, true, "pending")
	e.checkCleanup(e.cleanup(e.b, cleanupInput(view, "disabled")), 2, 0, reply, root)
	caps["delete"] = profileJSON{"max_age_seconds": 1}
	configure()
	e.checkCleanup(e.cleanup(e.a, cleanupInput(view, "expired")), 2, 0, reply, root)
	e.checkDeletes()
	e.auditedCleanup(2)
	if len(e.children()) != 1 || e.br.testMessages()[0].Deleted {
		t.Fatal("a disabled or expired removal changed Bridge state")
	}
	caps["delete"] = original
	configure()
	// The bridge really removes the child before disconnecting. Even a
	// bodyless DELETE on a warm connection must reach it exactly once.
	fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish + "/" + child, Times: 1, DisconnectAfter: true})
	in := cleanupInput(view, "allowed")
	lost := e.cleanup(e.b, in)
	reply["state"] = "unknown"
	e.checkCleanup(lost, 2, 0, reply, root)
	if len(e.children()) != 0 || e.br.testMessages()[0].Deleted || !reflect.DeepEqual(e.read()["cleanup"], lost) ||
		!reflect.DeepEqual(e.cleanup(e.a, in), lost) {
		t.Fatal("lost removal was retried, was reported as a success or affected the parent")
	}
	calls := e.checkDeletes(child)
	if calls[0].Status != 0 {
		t.Fatal("missing disconnect before the response headers")
	}
	e.warm(calls[0])
	e.auditedCleanup(3)
	reply["state"], root["state"] = "removed_or_absent", "removed_or_absent"
	done := e.cleanup(e.a, cleanupInput(e.read(), "verify"))
	e.checkCleanup(done, 0, 0, reply, root)
	// Both a missing child and a newly removed root returned 204.
	e.advance(1)
	if !e.br.testMessages()[0].Deleted || !reflect.DeepEqual(e.cleanup(e.b, cleanupInput(e.read(), "again")), done) ||
		e.read()["expires_at"] != view["expires_at"] {
		t.Fatal("Bridge 204 implied a new removal or renewed activity")
	}
	calls = e.checkDeletes(child, child, e.parent)
	if calls[1].Status != 204 || calls[2].Status != 204 {
		t.Fatal("expected 204 for both Bridge outcomes")
	}
	e.auditedCleanup(5)
}

func TestEditorCleanupRecovery(t *testing.T) {
	h := Start(t, DevProcess)
	c, ids := newCompact(t, h, h.Replicas[0])
	e := newReplyEditor(c, ids[3], "bridge")
	e.bridgeMode(false, false)
	e.publishRoot()
	view := e.read()
	in := cleanupInput(view, "commit")
	e.advance(1)
	h.exec(t, `CREATE FUNCTION deny_cleanup_success() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'refuse confirmation at commit'; END; $$;
		CREATE CONSTRAINT TRIGGER deny_cleanup_success AFTER UPDATE ON message_test_operations
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.intent='remove' AND NEW.state='succeeded')
		EXECUTE FUNCTION deny_cleanup_success()`)
	lost := e.cleanup(e.a, in)
	h.exec(t, "DROP TRIGGER deny_cleanup_success ON message_test_operations; DROP FUNCTION deny_cleanup_success()")
	e.checkCleanup(lost, 1, 0, editorCleanupItem("root", 1, 1, true, "unknown"))
	if !e.br.testMessages()[0].Deleted || !reflect.DeepEqual(e.cleanup(e.b, in), lost) || view["expires_at"] != e.read()["expires_at"] {
		t.Fatal("lost commit changed activity, retried or did not follow a successful removal")
	}
	first := e.parent
	if calls := e.checkDeletes(first); calls[0].Status != 204 {
		t.Fatal("expected the fake to have acknowledged the first deletion")
	}
	e.auditedCleanup(1)
	if len(h.Replicas) != 2 {
		return
	}

	// The crash starts a distinct session. Its missing-root check must
	// use generation zero, independent of the first session's root.
	prior := e
	e = newReplyEditor(c, ids[3], "bridge")
	root := e.publishRoot()
	if e.session == prior.session || e.parent == first {
		t.Fatal("crash scenario reused the first session or its publication")
	}
	// While the second replica owns the address, the first can see the
	// progress but can neither replace it nor edit the same publication.
	view = e.read()
	in = cleanupInput(view, "crash")
	fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish + "/" + e.parent, Times: 1, DelayMs: 12000})
	ch := e.sendAt(e.b, e.path+"/cleanup", draftJSON(t, in))
	eventually(t, "second deletion persisted at the bridge", func() bool {
		posts := e.br.testMessages()
		return len(posts) == 2 && posts[1].ID == e.parent && posts[1].Deleted
	})
	id := h.text(t, `SELECT o.public_id FROM message_test_operations o JOIN message_test_sessions s
		ON s.org_id=o.org_id AND s.id=o.session_id WHERE s.public_id='`+e.session+`' AND o.intent='remove' AND o.state='started'`)
	if e.owner(profileJSON{"id": id}) == e.owner(root) {
		t.Fatal("expected the second replica to own the deletion")
	}
	e.checkCleanup(e.cleanup(e.a, in), 1, 0, editorCleanupItem("root", 1, 1, true, "started"))
	for path, input := range map[string]profileJSON{
		"/cleanup":    cleanupInput(view, "concurrent"),
		"/operations": e.input("edit", "update", 1, 1),
	} {
		if a := e.a.do(http.MethodPost, e.path+path, draftJSON(t, input)); a.status != 409 || codeOf(t, a) != "message_test_slot_conflict" {
			t.Fatalf("concurrent %s was not refused: %d", path, a.status)
		}
	}
	e.checkDeletes(first, e.parent)
	h.Replicas[1].Crash(t)
	if answer := <-ch; answer.err == nil {
		t.Fatalf("crashed replica returned status %d", answer.status)
	}
	h.exec(t, `UPDATE message_test_operations SET claim_until=clock_timestamp()-interval '1 second'
		WHERE state='started' AND public_id='`+id+`'`)
	live := e.a.json(http.MethodGet, e.path+editorQuery, "", 200)
	unknown := live["cleanup"].(profileJSON)
	e.checkCleanup(unknown, 1, 0, editorCleanupItem("root", 1, 1, true, "unknown"))
	h.Replicas[1].Start(t)
	if !reflect.DeepEqual(e.cleanup(e.b, in), unknown) || view["expires_at"] != e.read()["expires_at"] || len(e.edits(e.parent)) != 0 {
		t.Fatal("a restart or repeat altered an uncertain result")
	}
	e.auditedCleanup(1)
	e.checkDeletes(first, e.parent)
	e.checkCleanup(e.cleanup(e.a, cleanupInput(live, "manual")), 0, 0, editorCleanupItem("root", 1, 1, true, "removed_or_absent"))
	e.checkDeletes(first, e.parent, e.parent)
	e.auditedCleanup(2)
	prior.auditedCleanup(1)
	if !reflect.DeepEqual(prior.read()["cleanup"], lost) {
		t.Fatal("the crash changed the first session's uncertain result")
	}
}

func TestEditorCleanupIsolation(t *testing.T) {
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
	_, child := e.create(e.attempt("child", "reminder", "create", 0))
	refused := cleanupInput(e.read(), "refused")
	fakeFault(t, e.fake, fakeserver.Fault{Path: e.publish + "/" + child, Times: 1, Status: 403, Body: `{"message":"denied"}`})
	e.checkCleanup(e.cleanup(e.b, refused), 2, 0,
		editorCleanupItem("reminder", 1, 1, true, "inaccessible"), editorCleanupItem("root", 1, 1, true, "unsupported"))
	if !reflect.DeepEqual(e.health(e.id), broken) || !hasAlert() ||
		h.count(t, `SELECT count(*) FROM audit_log WHERE action='destination.tested'`) != 0 {
		t.Fatal("cleanup affected Broken or ordinary Destination checks")
	}
	e.checkDeletes()
	// A distinct session of the same user and editor, a layout test,
	// a live Alert Group and a test run all use this same Destination.
	other := newReplyEditor(c, e.id, "mattermost")
	other.publishRoot()
	_, otherChild := other.create(other.attempt("child", "reminder", "create", 0))
	waiting := cleanupInput(other.read(), "unsubmitted")
	layout := layoutTest{compact: c, h: h}
	if steps := layout.sent(e.id, example, route, unsavedTestLayout); steps != "message:none,press:none" {
		t.Fatalf("layout test %s", steps)
	}
	layoutPost, n := layout.mmTest()
	c.waitHealth(e.id, "healthy")
	live := c.root(c.number(c.groupOf("one")))
	base := "/api/v1/destinations/" + e.id + "/test-runs"
	run := e.a.json(http.MethodPost, base, `{"source":{"kind":"example"}}`, 201)
	runPath := base + "/" + run["id"].(string)
	created, total := layout.mmTest()
	if total != n+1 || layoutPost.ID == other.parent || created.ID == layoutPost.ID {
		t.Fatal("missing independent test publications")
	}
	step := e.b.json(http.MethodPost, runPath+"/steps", "", 201)
	replies := e.replies(created.ID)
	if step["name"] != "new_alert" || len(replies) != 1 {
		t.Fatal("missing test run reply")
	}
	// The only permissible change on the editor root is its reply count.
	parent := e.post(e.parent)
	if parent.ReplyCount != 1 {
		t.Fatal("missing editor reply before cleanup")
	}
	parent.ReplyCount = 0
	protected := []mmPost{parent, e.post(other.parent), e.post(otherChild), layoutPost, e.post(created.ID), replies[0]}
	check := func(stage string) {
		t.Helper()
		for i, p := range protected {
			if got := e.post(p.ID); got.DeleteAt != 0 || !reflect.DeepEqual(got, p) {
				t.Fatalf("%s changed protected post %d (%s)", stage, i, p.ID)
			}
		}
		if e.post(live.ID).DeleteAt != 0 || e.post(child).DeleteAt == 0 {
			t.Fatalf("%s removed the live root or missed the editor reply", stage)
		}
		e.checkDeletes(child)
	}
	e.checkCleanup(e.cleanup(e.a, cleanupInput(e.read(), "allowed")), 1, 0,
		editorCleanupItem("reminder", 1, 1, true, "removed"), editorCleanupItem("root", 1, 1, true, "unsupported"))
	e.auditedCleanup(4)
	other.auditedCleanup(0)
	check("manual cleanup")
	e.advance(3660)
	e.a.json(http.MethodGet, runPath, "", 404)
	other.read()
	check("one hour")
	e.advance(10800)
	e.a.json(http.MethodGet, e.path+editorQuery, "", 404)
	other.b.json(http.MethodPost, other.path+"/cleanup", draftJSON(t, waiting), 404)
	e.pressInert(e.parent)
	other.pressInert(otherChild)
	check("four hours and stale buttons")
}

func TestEditorCleanupUnknownEdits(t *testing.T) {
	for _, slot := range []string{"root", "ack_timeout"} {
		t.Run(slot, func(t *testing.T) {
			h := Start(t, DevProcess)
			c, ids := newCompact(t, h, h.Replicas[0])
			// The real Alert Group only goes to Mattermost. Start from
			// an unrelated example on Slack, with no Alert Group source.
			c.route("sample", "sample", []string{ids[0]}, nil)
			c.group("sample", "Sample")
			c.alert("sample", "one", `{"team":"sample","cluster":"one"}`, "")
			c.notify("sample", "first notification")
			group := c.groupOf("one")
			live := c.root(c.number(group))
			e := newReplyEditor(c, ids[2], "slack")
			e.publishRoot()
			address := e.parent
			edit := e.input("changed", "update", 1, 1)
			edit["draft"] = e.document("Editor cleanup revised")
			items := []profileJSON{editorCleanupItem("root", 1, 1, true, "removed")}
			deletes := []string{e.parent}
			if slot != "root" {
				_, address = e.create(e.attempt("child", slot, "create", 0))
				edit = e.attempt("changed", slot, "update", 1)
				items = append([]profileJSON{editorCleanupItem(slot, 1, 1, true, "removed")}, items...)
				deletes = []string{address, e.parent}
			}
			in := cleanupInput(e.read(), "manual")
			edit["draft"].(profileJSON)["source"] = profileJSON{"alert_group_id": group}
			fakeFault(t, e.fake, fakeserver.Fault{Path: "/api/chat.update", DisconnectAfter: true, Times: 1})
			if slot == "root" {
				e.run(e.b, edit, "unknown")
			} else {
				e.reply(e.b, edit, "unknown")
			}
			posts := e.sl.messages()
			calls := e.edits(address)
			if len(posts) != 1 || posts[0].TS != e.parent || len(calls) != 1 || calls[0].Status != 0 ||
				slot == "root" && len(posts[0].Edits) != 1 ||
				slot != "root" && !slices.Equal(e.children(), []editorPost{{address, 1}}) ||
				e.read()["cleanup_revision"] != in["cleanup_revision"] {
				t.Fatal("missing applied Slack edit or unexpected change to the confirmed address")
			}

			// Change only the scope of this fixture's own Personal access
			// token. The actor, editor, target, key and revision stay put.
			const personal = ` FROM api_tokens WHERE kind='personal' AND name='mattermost'`
			if h.count(t, "SELECT count(*)"+personal) != 1 {
				t.Fatal("expected a single scoped test credential")
			}
			h.exec(t, `DELETE FROM api_token_permissions WHERE permission='alerts:read'
				AND (org_id,api_token_id) IN (SELECT org_id,id`+personal+")")
			e.a.json(http.MethodGet, e.path+editorQuery, "", 403)
			e.b.json(http.MethodPost, e.path+"/cleanup", draftJSON(t, in), 403)
			if h.count(t, `SELECT count(*) FROM audit_log WHERE details->>'intent'='remove'`) != 0 {
				t.Fatal("refused cleanup left a removal audit")
			}
			e.auditedCleanup(0)
			e.checkDeletes()
			if !reflect.DeepEqual(e.sl.messages(), posts) {
				t.Fatal("a refused request affected the edited post")
			}
			h.exec(t, `INSERT INTO api_token_permissions(org_id,api_token_id,permission)
				SELECT org_id,id,'alerts:read'`+personal)
			done := e.cleanup(e.a, in)
			e.checkCleanup(done, 0, 0, items...)
			if !reflect.DeepEqual(e.cleanup(e.b, in), done) || len(e.sl.messages()) != 0 || e.post(live.ID).DeleteAt != 0 {
				t.Fatal("authorized cleanup touched the source or failed to settle the Slack addresses")
			}
			e.checkDeletes(deletes...)
			e.auditedCleanup(int64(len(items)))
		})
	}
}

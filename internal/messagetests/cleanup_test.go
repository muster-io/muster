// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messagetests

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/messagetests/dbgen"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/telegram"
)

func removalCall(t *testing.T, op delivery.Op, want delivery.OutcomeKind) delivery.Outcome {
	t.Helper()
	out, err := new(delivery.Interactive).Do(t.Context(), delivery.Subject{NoLimiter: true}, op)
	if err != nil || out.Kind != want || out.Error != "" || out.MessageURL != "" || want != delivery.OutcomeOK &&
		(out.MessageID != "" || out.ThreadRef != "") {
		t.Fatalf("outcome %+v, err %v, want %s", out, err, want)
	}
	return out
}

func TestEditorRemovalAdapters(t *testing.T) {
	for _, tc := range []struct {
		channel, method, path string
		address               delivery.EditorRemoval
		body                  map[string]any
		success, mismatch     string
		missing, denied       fakeserver.Fault
		badID                 string
	}{
		{"mattermost", http.MethodDelete, "/api/v4/posts/" + editorReplyID,
			delivery.EditorRemoval{ChatID: "ops", BotID: "bot", MessageID: editorReplyID, ParentID: editorParentID, ThreadRef: editorParentID},
			nil, `{"status":"OK"}`, `{"status":"failed"}`,
			fakeserver.Fault{Status: 404, Body: `{"message":"gone"}`}, fakeserver.Fault{Status: 403, Body: `{"message":"denied"}`}, "bad"},
		{"slack", http.MethodPost, "/chat.delete",
			delivery.EditorRemoval{ChatID: "C0FAKEALERTS", BotID: "bot", MessageID: "1.000002", ParentID: "1.000001", ThreadRef: "1.000001"},
			map[string]any{"channel": "C0FAKEALERTS", "ts": "1.000002"},
			`{"ok":true,"channel":"C0FAKEALERTS","ts":"1.000002"}`, `{"ok":true,"channel":"C0OTHER","ts":"1.000002"}`,
			fakeserver.Fault{Status: 200, Body: `{"ok":false,"error":"message_not_found"}`},
			fakeserver.Fault{Status: 200, Body: `{"ok":false,"error":"cant_delete_message"}`}, "1.2"},
		{"telegram", http.MethodPost, "/bot" + token + "/deleteMessage",
			delivery.EditorRemoval{ChatID: "-1001", BotID: "42", MessageID: "5", ParentID: "5", ThreadRef: "3", DiscussionChatID: "-1002"},
			map[string]any{"chat_id": float64(-1002), "message_id": float64(5)},
			`{"ok":true,"result":true}`, `{"ok":true,"result":false}`,
			fakeserver.Fault{Status: 400, Body: `{"ok":false,"error_code":400,"description":"Bad Request: message to delete not found"}`},
			fakeserver.Fault{Status: 400, Body: `{"ok":false,"error_code":400,"description":"Bad Request: message can't be deleted"}`}, "05"},
		{"bridge", http.MethodDelete, "/v1/messages/r1",
			delivery.EditorRemoval{ChatID: "ops", BotID: "bot", MessageID: "r1", ParentID: "m1", ThreadRef: "thread"},
			nil, "", `{}`, fakeserver.Fault{Status: 404, Body: `{"title":"gone","status":404,"class":"gone"}`, ContentType: "application/problem+json"},
			fakeserver.Fault{Status: 403, Body: `{"title":"denied","status":403,"class":"forbidden"}`, ContentType: "application/problem+json"},
			strings.Repeat("r", 513)},
	} {
		t.Run(tc.channel, func(t *testing.T) {
			status := http.StatusOK
			if tc.channel == "bridge" {
				status = http.StatusNoContent
			}
			fake := fakeserver.New("Editor removal", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				if tc.success != "" {
					_, _ = io.WriteString(w, tc.success)
				}
			}))
			srv := httptest.NewServer(fake)
			defer srv.Close()
			editor := editorClient(t, tc.channel, srv.URL)
			refuse := func(a delivery.EditorRemoval) {
				t.Helper()
				n := len(fake.Requests())
				got := removalCall(t, delivery.RemoveEditorMessageOp(editor, a), delivery.OutcomeFatal)
				if !got.NotSent || len(fake.Requests()) != n {
					t.Fatalf("invalid removal reached %s", tc.channel)
				}
			}
			if be, ok := editor.(bridge.Editor); ok {
				refuse(tc.address)
				be.Info.Capabilities.Delete = fakebridge.DefaultConfig().Capabilities.Delete
				editor = be
			}
			bad := tc.address
			bad.MessageID = tc.badID
			refuse(bad)
			bad = tc.address
			bad.DiscussionChatID = "other"
			refuse(bad)
			root := delivery.EditorRemoval{ChatID: tc.address.ChatID, BotID: tc.address.BotID, MessageID: tc.address.ParentID}
			if tc.channel == "mattermost" {
				refuse(root)
			}
			if tc.channel == "telegram" {
				bad = tc.address
				bad.ThreadRef, bad.DiscussionCopy = bad.ParentID, true
				refuse(bad)
			}
			op := delivery.RemoveEditorMessageOp(editor, tc.address)
			got := removalCall(t, op, delivery.OutcomeOK)
			if got.MessageID != tc.address.MessageID || got.ThreadRef != "" || got.Status != status {
				t.Fatalf("wrong confirmation %+v", got)
			}
			script := func(f fakeserver.Fault, kind delivery.OutcomeKind) {
				t.Helper()
				f.Times, f.Path = 1, tc.path
				if err := fake.SetFault(f); err != nil {
					t.Fatal(err)
				}
				removalCall(t, op, kind)
			}
			script(fakeserver.Fault{Status: 200, Body: tc.mismatch}, delivery.OutcomeUnknown)
			script(tc.denied, delivery.OutcomeFatal)
			missing := delivery.OutcomeUnknown
			if tc.channel == "telegram" || tc.channel == "slack" {
				missing = delivery.OutcomeGone
			}
			script(tc.missing, missing)
			script(fakeserver.Fault{Status: http.StatusTooManyRequests, RetryAfterSeconds: 3,
				Body: `{"ok":false,"error":"ratelimited","error_code":429,"parameters":{"retry_after":3}}`}, delivery.OutcomeRetryAfter)
			script(fakeserver.Fault{DisconnectAfter: true}, delivery.OutcomeUnknown)
			requests := fake.Requests()
			if len(requests) != 6 || requests[5].RemoteAddr == "" || requests[5].RemoteAddr != requests[4].RemoteAddr || requests[5].Status != 0 {
				t.Fatalf("unexpected request count, retry or new connection: %+v", requests)
			}
			for _, r := range requests {
				h := http.Header(r.Headers)
				var body map[string]any
				if r.Method != tc.method || r.Path != tc.path || r.Query != "" || h.Values("Idempotency-Key") != nil ||
					h.Values("X-Idempotency-Key") != nil || tc.body == nil && r.Body != "" ||
					tc.body != nil && (json.Unmarshal([]byte(r.Body), &body) != nil || !reflect.DeepEqual(body, tc.body)) {
					t.Fatalf("wrong removal request %+v", r)
				}
			}
		})
	}
}

func removalReply(root delivery.EditorRoot, id, thread string) delivery.EditorReply {
	r := delivery.EditorReply{EditorRoot: root, ParentID: id, ThreadRef: thread}
	r.Key = "MT1234567890AC"
	r.Message.Kind, r.Message.Blocks, r.Message.Buttons = messages.KindReply, nil, nil
	r.Message.Lines = []string{"Synthetic reminder"}
	messages.StructureThread(&r.Message, "reminder")
	return r
}

func TestEditorRemovalBridgeWarmConnection(t *testing.T) {
	f := fakebridge.New()
	if err := f.Start(t.Context(), "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close(t.Context()) }()
	policy, err := outbound.ParsePolicy("standard", []string{"127.0.0.0/8"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	n := bridge.Network{Policy: outbound.StaticPolicy(policy), Log: logging.New(io.Discard, logging.LevelInfo), Real: clock.Real{}}
	client, err := bridge.NewClient(n, bridge.Settings{BaseURL: f.URL(), Token: fakebridge.Token})
	if err != nil {
		t.Fatal(err)
	}
	info, result := client.GetInfo(t.Context(), outbound.ClassInteractive)
	if !result.OK() || info.Capabilities.Delete == nil {
		t.Fatalf("missing delete capability: %+v", result)
	}
	editor := bridge.Editor{Client: client, Info: info}
	in := editorInput(fakebridge.ChannelAlerts)
	root := removalCall(t, delivery.PublishEditorRootOp(editor, in), delivery.OutcomeOK)
	reply := removalCall(t, delivery.PublishEditorReplyOp(editor, removalReply(in, root.MessageID, root.ThreadRef)), delivery.OutcomeOK)
	a := delivery.EditorRemoval{ChatID: in.ChatID, BotID: in.BotID, MessageID: reply.MessageID, ParentID: root.MessageID, ThreadRef: reply.ThreadRef}
	remove := delivery.RemoveEditorMessageOp(editor, a)
	if posts := f.Messages(); len(posts) != 1 || len(posts[0].Replies) != 1 || posts[0].Replies[0].ID != reply.MessageID {
		t.Fatal("fake did not store the reply")
	}
	before := f.Requests()
	path := "/v1/messages/" + a.MessageID
	if err := f.SetFault(fakeserver.Fault{Path: path, Times: 1, DisconnectAfter: true}); err != nil {
		t.Fatal(err)
	}
	removalCall(t, remove, delivery.OutcomeUnknown)
	got := f.Requests()
	if len(got) != len(before)+1 || len(before) == 0 {
		t.Fatalf("unexpected HTTP counts: %d -> %d", len(before), len(got))
	}
	r := got[len(before)]
	if r.Path != path || r.Method != http.MethodDelete || r.Status != 0 || r.Body != "" ||
		r.RemoteAddr == "" || r.RemoteAddr != before[len(before)-1].RemoteAddr || http.Header(r.Headers).Values("Idempotency-Key") != nil {
		t.Fatalf("wrong DELETE or new connection: %+v", r)
	}
	if posts := f.Messages(); len(posts) != 1 || posts[0].Deleted || len(posts[0].Replies) != 0 {
		t.Fatal("response loss did not follow the removal of the individual reply")
	}
	// An explicit second attempt on the absent reply and the first on the
	// live root return the same status. Neither can prove a fresh deletion.
	if out := removalCall(t, remove, delivery.OutcomeOK); out.Status != http.StatusNoContent {
		t.Fatalf("absent reply: %+v", out)
	}
	a.MessageID, a.ParentID, a.ThreadRef = root.MessageID, "", ""
	if out := removalCall(t, delivery.RemoveEditorMessageOp(editor, a), delivery.OutcomeOK); out.Status != http.StatusNoContent ||
		!f.Messages()[0].Deleted || len(f.Requests()) != len(before)+3 {
		t.Fatalf("root: %+v", out)
	}
}

func TestEditorRemovalMattermostPosts(t *testing.T) {
	f := fakemattermost.New()
	srv := httptest.NewServer(f)
	defer srv.Close()
	editor := editorClient(t, "mattermost", srv.URL)
	in := editorInput(fakemattermost.ChannelAlerts)
	in.BotID = fakemattermost.BotUserID
	root := removalCall(t, delivery.PublishEditorRootOp(editor, in), delivery.OutcomeOK)
	r := removalReply(in, root.MessageID, root.MessageID)
	reply := removalCall(t, delivery.PublishEditorReplyOp(editor, r), delivery.OutcomeOK)
	other := removalCall(t, delivery.PublishEditorReplyOp(editor, r), delivery.OutcomeOK)
	a := delivery.EditorRemoval{ChatID: in.ChatID, BotID: in.BotID, MessageID: root.MessageID}
	n := len(f.Requests())
	if out := removalCall(t, delivery.RemoveEditorMessageOp(editor, a), delivery.OutcomeFatal); !out.NotSent || len(f.Requests()) != n {
		t.Fatal("the root reached the cascading DELETE endpoint")
	}
	a.MessageID, a.ParentID, a.ThreadRef = reply.MessageID, root.MessageID, root.MessageID
	removalCall(t, delivery.RemoveEditorMessageOp(editor, a), delivery.OutcomeOK)
	if posts := f.Posts(); len(posts) != 3 || posts[0].ID != root.MessageID || posts[0].DeleteAt != 0 || posts[0].ReplyCount != 1 ||
		posts[1].ID != reply.MessageID || posts[1].DeleteAt == 0 || posts[2].ID != other.MessageID || posts[2].DeleteAt != 0 {
		t.Fatal("wrong Mattermost post removed")
	}
}

func TestEditorRemovalTelegramCopies(t *testing.T) {
	f := faketelegram.New()
	srv := httptest.NewServer(f)
	defer srv.Close()
	editor := editorClient(t, "telegram", srv.URL).(telegram.Editor)
	in := editorInput(strconv.FormatInt(faketelegram.ChannelID, 10))
	in.BotID = strconv.Itoa(faketelegram.BotID)
	root := removalCall(t, delivery.PublishEditorRootOp(editor, in), delivery.OutcomeOK)
	copies := f.Messages(faketelegram.GroupID)
	if len(copies) != 1 || !copies[0].IsAutomaticForward || strconv.FormatInt(copies[0].ID, 10) != root.MessageID {
		t.Fatal("expected coincident local IDs in the channel and discussion")
	}
	a := delivery.EditorRemoval{ChatID: in.ChatID, BotID: in.BotID, MessageID: root.MessageID,
		DiscussionChatID: strconv.FormatInt(faketelegram.GroupID, 10), ParentID: root.MessageID, ThreadRef: root.MessageID, DiscussionCopy: true}
	r := removalReply(in, root.MessageID, a.MessageID)
	r.DiscussionChatID = a.DiscussionChatID
	reply := removalCall(t, delivery.PublishEditorReplyOp(editor, r), delivery.OutcomeOK)
	comment := a
	comment.MessageID, comment.DiscussionCopy = reply.MessageID, false
	removalCall(t, delivery.RemoveEditorMessageOp(editor, comment), delivery.OutcomeOK)
	n := len(f.Requests())
	if out := removalCall(t, delivery.RemoveEditorMessageOp(editor, a), delivery.OutcomeFatal); !out.NotSent || len(f.Requests()) != n {
		t.Fatal("missing copy right did not stop the local call")
	}
	editor.CanDeleteCopy = true
	if out := removalCall(t, delivery.RemoveEditorMessageOp(editor, a), delivery.OutcomeFatal); out.NotSent || len(f.Messages(0)) != 2 {
		t.Fatal("the group did not independently refuse deletion")
	}
	if err := f.SetMember(faketelegram.GroupID, faketelegram.BotID, faketelegram.Member{
		Status: faketelegram.StatusAdministrator, CanDeleteMessages: true,
	}); err != nil {
		t.Fatal(err)
	}
	removalCall(t, delivery.RemoveEditorMessageOp(editor, a), delivery.OutcomeOK)
	if len(f.Messages(faketelegram.GroupID)) != 0 || len(f.Messages(faketelegram.ChannelID)) != 1 {
		t.Fatal("removing a copy changed the original post")
	}
	removalCall(t, delivery.RemoveEditorMessageOp(editor, a), delivery.OutcomeGone)
	publication := delivery.EditorRemoval{ChatID: in.ChatID, BotID: in.BotID, MessageID: root.MessageID}
	removalCall(t, delivery.RemoveEditorMessageOp(editor, publication), delivery.OutcomeOK)
	if len(f.Messages(0)) != 0 {
		t.Fatal("the publication survived its own confirmed removal")
	}
}

func TestEditorCleanupPlan(t *testing.T) {
	session := dbgen.MessageTestSession{OrgID: 1, ID: 2, RootGeneration: 2, PublicID: "MS0000000000AA", Channel: "telegram"}
	root := dbgen.MessageTestPost{OrgID: 1, SessionID: 2, ID: 3, RootGeneration: 1, Revision: 1,
		Slot: "root", MessageID: "45", RemovalState: "pending"}
	copyPost := root
	copyPost.ID, copyPost.Slot, copyPost.InDiscussion, copyPost.ThreadRef = 4, "discussion_copy", true, text("45")
	reply := copyPost
	reply.ID, reply.Slot, reply.MessageID = 5, "reminder", "46"
	sources := []dbgen.ListMessageTestCleanupSourcesRow{
		{PostID: num(3), State: "succeeded", Intent: "create", Slot: "root", SourceAccess: []byte("{}")},
		{PostID: num(5), State: "succeeded", Intent: "create", Slot: "reminder", RootGeneration: 1, SourceAccess: []byte("{}")},
		{PostID: num(5), State: "unknown", Intent: "update", Slot: "reminder", RootGeneration: 1, SlotRevision: 1, SourceAccess: []byte(`{"source":"second"}`)},
		{PostID: num(3), State: "unknown", Intent: "update", Slot: "root", RootGeneration: 1, SlotRevision: 1, SourceAccess: []byte(`{"source":"third"}`)},
	}
	var last dbgen.MessageTestOperation
	check := func(want int64) cleanupPlan {
		t.Helper()
		plan, err := planCleanup(session, []dbgen.MessageTestPost{reply, copyPost, root}, sources, last)
		if err != nil || len(plan.view.Items) != 3 || !plan.view.Items[1].DiscussionCopy || plan.view.Items[1].Slot != "root" ||
			plan.view.UnlocatedCount != 0 || len(plan.candidates) != 1 || plan.candidates[0].post.ID != want ||
			string(plan.candidates[0].source) != "{}" {
			t.Fatalf("selection for %d: %+v, %v", want, plan, err)
		}
		return plan
	}
	p := check(5)
	last = dbgen.MessageTestOperation{ID: 6, PostID: num(5), Slot: reply.Slot, RootGeneration: 1, SlotRevision: 1,
		State: "started", ContentDigest: p.candidates[0].fingerprint(), SourceAccess: []byte("{}")}
	p = check(5)
	if a, _, err := p.selectOperation(last); err != nil || a.parent != root.MessageID || a.thread != copyPost.MessageID ||
		!a.discussion || p.view.Items[0].State != "started" {
		t.Fatalf("selection %+v, %v", a, err)
	}
	last.ContentDigest[0]++
	if _, _, err := p.selectOperation(last); !errors.Is(err, ErrSlotConflict) {
		t.Fatal("different post accepted")
	}
	last = dbgen.MessageTestOperation{}
	reply.RemovalState = "unknown"
	check(5)
	reply.RemovalState = "absent"
	check(4)
	copyPost.RemovalState = "removed"
	if p = check(3); p.view.RemainingCount != 1 {
		t.Fatalf("remaining work %+v", p.view)
	}
	unknown := dbgen.ListMessageTestCleanupSourcesRow{State: "unknown", Slot: "resolved", Intent: "replace", RootGeneration: 1, SourceAccess: []byte("{}")}
	p, err := planCleanup(session, []dbgen.MessageTestPost{reply, copyPost, root}, append(sources, unknown), last)
	if err != nil || len(p.candidates) != 0 || p.view.UnlocatedCount != 1 || p.view.RemainingCount != 1 {
		t.Fatalf("unknown child released a parent: %+v, %v", p, err)
	}
	if p, err := planCleanup(session, []dbgen.MessageTestPost{root}, sources[:1], last); err != nil || len(p.candidates) != 0 {
		t.Fatal("publication without a known copy selected")
	}
	for _, corrupt := range []func(*dbgen.MessageTestPost, *dbgen.MessageTestPost, *dbgen.MessageTestPost){
		func(_, c, _ *dbgen.MessageTestPost) { c.ThreadRef = text("47") },
		func(_, _, r *dbgen.MessageTestPost) { r.ThreadRef = text("47") },
		func(p, _, _ *dbgen.MessageTestPost) { p.SessionID++ },
		func(p, _, _ *dbgen.MessageTestPost) { p.Revision++ },
	} {
		a, b, c := root, copyPost, reply
		corrupt(&a, &b, &c)
		if _, err := planCleanup(session, []dbgen.MessageTestPost{c, b, a}, sources, last); !errors.Is(err, ErrSlotConflict) {
			t.Fatal("inconsistent binding accepted")
		}
	}
}

func TestEditorCleanupStates(t *testing.T) {
	for _, tc := range []struct{ state, reason, channel, want string }{
		{"succeeded", "", "bridge", "removed_or_absent"},
		{"succeeded", "", "slack", "removed"},
		{"unknown", "outcome_unknown", "telegram", "unknown"},
		{"failed", "gone", "telegram", "absent"},
		{"failed", "rate_limited", "telegram", "retryable"},
		{"failed", "access_denied", "mattermost", "inaccessible"},
		{"failed", "unsupported", "bridge", "unsupported"},
	} {
		op := dbgen.MessageTestOperation{State: tc.state, Reason: tc.reason}
		if got := removalState(op, tc.channel); got != tc.want {
			t.Errorf("%+v: %s", tc, got)
		}
	}
}

func (f *fixture) readRevision(t *testing.T, id string) string {
	t.Helper()
	view, err := f.svc.Session(t.Context(), f.req, id)
	if err != nil || view.CleanupRevision == "" {
		t.Fatalf("missing cleanup revision: %v", err)
	}
	return view.CleanupRevision
}

func TestEditorCleanupMattermost(t *testing.T) {
	f, pool, session := newEditor(t)
	ctx := t.Context()
	if session.CleanupRevision != f.readRevision(t, session.ID) {
		t.Fatal("opening and reading an empty session returned different revisions")
	}
	if empty, err := f.svc.Cleanup(ctx, f.req, session.ID, "clean", session.CleanupRevision); err != nil || len(empty.Items) != 0 || pool.audits != 0 {
		t.Fatalf("empty cleanup %+v, %v", empty, err)
	}
	root, err := f.svc.Run(ctx, f.req, session.ID, rootOperation("first", "create", 0, 0), f.render)
	if err != nil || root.State != "succeeded" {
		t.Fatalf("root: %+v, %v", root, err)
	}
	revision := f.readRevision(t, session.ID)
	if _, err := f.svc.Cleanup(ctx, f.req, session.ID, "clean", session.CleanupRevision); !errors.Is(err, ErrSlotConflict) ||
		pool.audits != 2 || f.callsTo(editorGet) != 0 || revision == session.CleanupRevision {
		t.Fatalf("empty request selected a later post: %v", err)
	}
	if _, err := f.svc.Cleanup(ctx, f.req, session.ID, "first", revision); !errors.Is(err, ErrKeyConflict) {
		t.Fatalf("send key: %v", err)
	}
	f.svc.Business.(*clock.Manual).Advance(time.Minute)
	first, err := f.svc.Cleanup(ctx, f.req, session.ID, "manual", revision)
	if err != nil || len(first.Items) != 1 || first.Items[0].State != "unsupported" || first.RemainingCount != 1 ||
		pool.audits != 4 || pool.op.StartedAt.Valid || f.callsTo(editorGet) != 1 || f.writes() != 1 {
		t.Fatalf("live root: %+v, %v", first, err)
	}
	if _, err := f.svc.Cleanup(ctx, f.req, session.ID, "manual", session.CleanupRevision); !errors.Is(err, ErrKeyConflict) {
		t.Fatalf("changed revision under accepted key: %v", err)
	}
	if repeat, err := f.svc.Cleanup(ctx, f.req, session.ID, "manual", revision); err != nil || !reflect.DeepEqual(first, repeat) ||
		pool.audits != 4 || f.callsTo(editorGet) != 1 {
		t.Fatalf("repeat: %+v, %v", repeat, err)
	}
	view, err := f.svc.Session(ctx, f.req, session.ID)
	if err != nil || view.Cleanup == nil || !reflect.DeepEqual(*view.Cleanup, first) || view.LastOperation == nil ||
		view.LastOperation.ID != root.ID || view.CleanupRevision != revision || !view.LastActivityAt.Equal(session.CreatedAt) {
		t.Fatalf("cleanup changed send history: %+v, %v", view, err)
	}
	if _, err := f.svc.Operation(ctx, f.req, session.ID, pool.op.PublicID); !errors.Is(err, ErrSession) {
		t.Fatalf("removal exposed as a publication: %v", err)
	}
	f.fake.answer(editorGet, strings.Replace(editorReply, "bot-1", "other", 1))
	if got, err := f.svc.Cleanup(ctx, f.req, session.ID, "again", revision); err != nil || got.Items[0].State != "inaccessible" || f.writes() != 1 {
		t.Fatalf("foreign root: %+v, %v", got, err)
	}
}

func TestEditorCleanupBridgeChecks(t *testing.T) {
	const info = bridgeEditorPrefix + `"capabilities":{"delete":{"max_age_seconds":300}},"limits":{"max_body_length":1000,"edit_max_age_seconds":600}}`
	const endpoint = "DELETE /v1/messages/m1"
	for _, test := range []string{"disabled", "age", "revoked", "resume"} {
		t.Run(test, func(t *testing.T) {
			f := newFixture(t, "bridge")
			f.db.c.BridgeInfo = []byte(info)
			f.fake.answer("GET /v1/info", info)
			f.fake.answer("POST /v1/channels/ops/check", `{"name":"Support"}`)
			f.fake.answer(endpoint, `{}`) // A bare 200 cannot confirm a v1 delete.
			pool := &editorPool{testDB: f.db}
			f.svc.Pool, f.svc.Real, f.svc.ReplicaID = pool, clock.Real{}, func() string { return "one" }
			f.setupEditor()
			v := f.open(t)
			ctx := t.Context()
			pool.session.RootGeneration, pool.session.RootRevision = 1, 1
			pool.post = dbgen.MessageTestPost{ID: 1, OrgID: pool.session.OrgID, SessionID: pool.session.ID, RootGeneration: 1,
				Slot: "root", MessageID: "m1", Revision: 1, PublishedAt: v.CreatedAt, IsCurrent: true, RemovalState: "pending"}
			pool.publication = dbgen.MessageTestOperation{ID: 1, Intent: "create", Slot: "root", State: "succeeded",
				PostID: num(1), SourceAccess: pool.session.SourceAccess}
			pool.op = pool.publication
			revision := f.readRevision(t, v.ID)
			switch test {
			case "disabled":
				f.svc.Interactive = editorWait{f.svc.Interactive, func() { f.fake.answer("GET /v1/info", bridgeEditorInfo) }}
			case "age":
				pool.onStart = func() { f.svc.Business.(*clock.Manual).Advance(300 * time.Second) }
			case "revoked", "resume":
				f.svc.Interactive = editorWait{f.svc.Interactive, func() { f.db.grants = nil }}
				if _, err := f.svc.Cleanup(ctx, f.req, v.ID, "clean", revision); err == nil || pool.op.State != "accepted" || f.callsTo(endpoint) != 0 {
					t.Fatalf("permissions lost: %+v %v", pool.op, err)
				}
				if test == "revoked" {
					return
				}
				f.db.grants = f.req.Permissions
				f.svc.Interactive = f.path.TestPath
			}
			got, err := f.svc.Cleanup(ctx, f.req, v.ID, "clean", revision)
			state, calls := "unsupported", 0
			if test == "resume" {
				state, calls = "unknown", 1
			}
			if err != nil || len(got.Items) != 1 || got.Items[0].State != state || f.callsTo(endpoint) != calls ||
				pool.audits != 2 || !pool.session.LastActivityAt.Equal(v.CreatedAt) {
				t.Fatalf("cleanup: %+v (%d calls), %v", got, f.callsTo(endpoint), err)
			}
		})
	}
}

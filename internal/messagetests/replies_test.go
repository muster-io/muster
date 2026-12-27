// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messagetests

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/messagetests/dbgen"
	"github.com/muster-io/muster/internal/outbound"
)

type replyTx struct {
	operationTx
	posts map[string]dbgen.MessageTestPost
}

func (tx *replyTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, "CurrentMessageTestPost") {
		slot := args[2].(string)
		if tx.fail == slot {
			return brokenRow{}
		}
		if post, ok := tx.posts[slot]; ok {
			return row{post}
		}
		return row{}
	}
	return tx.operationTx.QueryRow(ctx, sql, args...)
}

func TestMessageTestReplyAddress(t *testing.T) {
	ctx := t.Context()
	root := dbgen.MessageTestPost{ID: 1, Revision: 2, MessageID: "7", RemovalState: "pending"}
	discussion := dbgen.MessageTestPost{ID: 2, MessageID: "7", InDiscussion: true, ThreadRef: text("7"), RemovalState: "pending"}
	reply := dbgen.MessageTestPost{ID: 3, Revision: 1, MessageID: "8", ThreadRef: text("7"), RemovalState: "pending"}
	tx := &replyTx{posts: map[string]dbgen.MessageTestPost{}}
	q := dbgen.New(tx)
	s := dbgen.MessageTestSession{Channel: "telegram", RootGeneration: 1, RootRevision: 2}
	check := func(slot, intent string, revision int64, want error) replyAddress {
		t.Helper()
		a, p, err := resolveReply(ctx, q, s, slot, intent, revision)
		if !errors.Is(err, want) || err == nil && (p.Revision != revision || a.parent != root.MessageID) {
			t.Fatalf("%s/%s: address=%+v post=%+v, err=%v, want %v", s.Channel, slot, a, p, err, want)
		}
		return a
	}
	check("discussion_copy", "create", 0, ErrSlotConflict)
	check("reminder", "create", 0, ErrRootRequired)
	tx.posts["root"] = root
	check("reminder", "create", 0, ErrThreadUnavailable)
	for _, name := range []string{"root", "discussion_copy", "reminder"} {
		tx.posts["discussion_copy"], tx.fail = discussion, name
		check("reminder", "create", 0, errQuery)
	}
	tx.fail = ""
	s.RootRevision++
	check("reminder", "create", 0, ErrSlotConflict)
	s.RootRevision--
	foreign := discussion
	foreign.ThreadRef = text("other")
	tx.posts["discussion_copy"] = foreign
	check("reminder", "create", 0, ErrThreadUnavailable)
	tx.posts["discussion_copy"] = discussion
	if a := check("reminder", "create", 0, nil); !a.discussion || a.thread != discussion.MessageID {
		t.Fatalf("discussion copy %+v", a)
	}
	tx.posts["reminder"] = reply
	check("reminder", "update", 1, ErrSlotConflict)
	reply.InDiscussion = true
	tx.posts["reminder"] = reply
	check("reminder", "update", 1, nil)
	check("reminder", "create", 0, ErrSlotConflict)
	reply.InDiscussion = false
	tx.posts["reminder"] = reply
	for _, ch := range []string{"mattermost", "slack"} {
		s.Channel = ch
		if a := check("reminder", "update", 1, nil); a.thread != root.MessageID || a.discussion || a.bridge {
			t.Fatalf("wrong native address %+v", a)
		}
	}
	reply.ThreadRef = text("other")
	tx.posts["reminder"] = reply
	check("reminder", "update", 1, ErrSlotConflict)
	s.Channel = "bridge"
	root.ThreadRef = text("latest")
	tx.posts["root"] = root
	if a := check("reminder", "update", 1, nil); !a.bridge || a.thread != "other" {
		t.Fatalf("lost original reply reference %+v", a)
	}
	if a := check("reminder", "replace", 1, nil); !a.bridge || a.thread != "latest" {
		t.Fatalf("wrong creation reference %+v", a)
	}
}

func TestMessageTestReplyResult(t *testing.T) {
	ctx, now := t.Context(), time.Unix(100, 0)
	op := dbgen.MessageTestOperation{Slot: "resolved", State: "succeeded", Intent: "replace", RootGeneration: 2, SlotRevision: 3}
	if got := result("session", op, true); got.SlotRevision != 4 || got.RootGeneration != 2 {
		t.Fatalf("replacement moved the root: %+v", got)
	}
	post := dbgen.MessageTestPost{ID: 5, MessageID: "new", ThreadRef: text("next")}
	tx := &operationTx{rows: map[string]any{"RecordMessageTestPost": post, "RecordMessageTestEdit": post}}
	q := dbgen.New(tx)
	a := replyAddress{parent: "parent", thread: "previous", bridge: true}
	check := func(address dbgen.MessageTestPost, want error) {
		t.Helper()
		id, err := a.record(ctx, q, op, address, now)
		if !errors.Is(err, want) || err == nil && id != post.ID {
			t.Fatalf("%s, %s: id=%d err=%v, want %v", op.Intent, tx.fail, id, err, want)
		}
	}
	check(post, nil)
	for _, name := range []string{"ConfirmMessageTestReply", "SetMessageTestThreadRef", "RetireMessageTestReply", "RecordMessageTestPost"} {
		tx.fail = name
		check(post, errQuery)
	}
	tx.fail = ""
	alias := post
	alias.MessageID = a.parent
	check(alias, ErrSlotConflict)
	check(dbgen.MessageTestPost{}, ErrSlotConflict)
	op.Intent = "update"
	check(post, ErrSlotConflict)
	a.thread = "next"
	check(post, nil)
	alias.MessageID = "different"
	check(alias, ErrSlotConflict)
	tx.fail = "RecordMessageTestEdit"
	check(post, errQuery)
	if !errors.Is(changedOne(0, nil), ErrSlotConflict) {
		t.Fatal("lost revision accepted")
	}
}

type editorReplyCase struct {
	channel, chat, parent, discussion string
	prior, id, thread                 string
	createPath, editPath, editMethod  string
	created, edited                   string
	createFields, editFields          []string
	mismatch                          []string
	gone                              fakeserver.Fault
}

const (
	editorParentID = "abcdefghijklmnopqrstuvwxyz"
	editorReplyID  = "bcdefghijklmnopqrstuvwxyza"
	editorMMReply  = `{"id":"` + editorReplyID + `","user_id":"bot","channel_id":"ops","root_id":"` + editorParentID + `"}`
)

func TestEditorReplyAdapters(t *testing.T) {
	const (
		tg = `{"ok":true,"result":{"message_id":45,"message_thread_id":46,"chat":{"id":-1002}}}`
		sl = `{"ok":true,"channel":"C0FAKEALERTS","ts":"1.000002","message":{"thread_ts":"1.000001"}}`
		br = `{"message_id":"reply","thread_ref":"next","replayed":false,"truncated":false}`
	)
	for _, tc := range []editorReplyCase{
		{
			channel: "mattermost", chat: "ops", parent: editorParentID, prior: editorParentID, id: editorReplyID, thread: editorParentID,
			createPath: "/api/v4/posts", editPath: "/api/v4/posts/" + editorReplyID + "/patch", editMethod: http.MethodPut,
			created: editorMMReply, edited: editorMMReply,
			createFields: []string{`"channel_id":"ops"`, `"root_id":"` + editorParentID + `"`},
			mismatch: []string{strings.Replace(editorMMReply, "bot", "other", 1), strings.Replace(editorMMReply, "ops", "other", 1),
				strings.Replace(editorMMReply, editorParentID, "elsewhere", 1)},
			gone: fakeserver.Fault{Status: 404, Body: `{"message":"gone"}`},
		},
		{
			// The reply ID and the original channel post ID are equal and belong to different chats.
			channel: "telegram", chat: "-1001", parent: "45", discussion: "-1002", prior: "46", id: "45", thread: "46",
			createPath: "/bot" + token + "/sendMessage", editPath: "/bot" + token + "/editMessageText", editMethod: http.MethodPost,
			created: tg, edited: tg,
			createFields: []string{`"chat_id":-1002`, `"reply_parameters":{"message_id":46}`, `"disable_notification":true`},
			editFields:   []string{`"chat_id":-1002`, `"message_id":45`},
			mismatch: []string{strings.Replace(tg, "-1002", "-1001", 1), strings.Replace(tg, "46", "47", 1),
				strings.Replace(tg, `"message_thread_id":46,`, "", 1)},
			gone: fakeserver.Fault{Status: 400, Body: `{"ok":false,"error_code":400,"description":"message to edit not found"}`},
		},
		{
			channel: "slack", chat: "C0FAKEALERTS", parent: "1.000001", prior: "1.000001", id: "1.000002", thread: "1.000001",
			createPath: "/chat.postMessage", editPath: "/chat.update", editMethod: http.MethodPost, created: sl, edited: sl,
			createFields: []string{`"channel":"C0FAKEALERTS"`, `"thread_ts":"1.000001"`},
			editFields:   []string{`"channel":"C0FAKEALERTS"`, `"ts":"1.000002"`},
			mismatch: []string{strings.Replace(sl, "1.000001", "1.000003", 1), strings.Replace(sl, `"thread_ts":"1.000001"`, "", 1),
				strings.Replace(sl, "C0FAKEALERTS", "C0FAKEOTHER", 1)},
			gone: fakeserver.Fault{Status: 200, Body: `{"ok":false,"error":"message_not_found"}`},
		},
		{
			channel: "bridge", chat: "ops", parent: "parent", prior: "prior", id: "reply", thread: "next",
			createPath: "/v1/messages/parent/thread-replies", editPath: "/v1/thread-replies/reply", editMethod: http.MethodPatch,
			created: br, edited: `{"truncated":false}`,
			createFields: []string{`"thread_ref":"prior"`, `"mentions":[]`, `"notify":false`},
			editFields:   []string{`"channel_id":"ops"`, `"message_id":"parent"`, `"thread_ref":"next"`},
			mismatch: []string{strings.Replace(br, "next", "", 1), strings.Replace(br, "reply", "parent", 1),
				strings.Replace(br, "false", "true", 1)},
			gone: fakeserver.Fault{Status: 404, ContentType: "application/problem+json", Body: `{"title":"gone","status":404,"class":"gone"}`},
		},
	} {
		t.Run(tc.channel, tc.exercise)
	}
}

func (tc editorReplyCase) exercise(t *testing.T) {
	var saved atomic.Int32
	status := http.StatusOK
	if tc.channel == "bridge" || tc.channel == "mattermost" {
		status = http.StatusCreated
	}
	fake := fakeserver.New("Editor reply", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case tc.createPath:
			saved.Add(1)
			w.WriteHeader(status)
			_, _ = io.WriteString(w, tc.created)
		case tc.editPath:
			_, _ = io.WriteString(w, tc.edited)
		default:
			t.Errorf("unexpected fallback or deletion: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	s := httptest.NewServer(fake)
	defer s.Close()
	editor := editorClient(t, tc.channel, s.URL)
	in := delivery.EditorReply{EditorRoot: editorInput(tc.chat), ParentID: tc.parent, ThreadRef: tc.prior, DiscussionChatID: tc.discussion}
	in.Message.Kind, in.Message.Blocks = messages.KindReply, nil
	in.Message.Lines = []string{"Synthetic reminder"}
	messages.StructureThread(&in.Message, "reminder")
	run := func(op delivery.Op, want delivery.OutcomeKind) delivery.Outcome {
		t.Helper()
		n := len(fake.Requests())
		got, err := new(delivery.Interactive).Do(t.Context(), delivery.Subject{NoLimiter: true}, op)
		if err != nil || got.Kind != want || got.Error != "" || got.MessageURL != "" ||
			want != delivery.OutcomeOK && (got.MessageID != "" || got.ThreadRef != "") {
			t.Fatalf("outcome %+v, err %v, want %s", got, err, want)
		}
		if !got.NotSent {
			n++
		}
		if len(fake.Requests()) != n {
			t.Fatalf("unexpected retry, fallback or cleanup: %+v", fake.Requests())
		}
		return got
	}
	fault := func(path string, f fakeserver.Fault) {
		t.Helper()
		f.Path, f.Times = path, 1
		if err := fake.SetFault(f); err != nil {
			t.Fatal(err)
		}
	}
	bad := in
	bad.ParentID = "!"
	if br, ok := editor.(bridge.Editor); ok {
		run(delivery.UpdateEditorReplyOp(br, tc.id, in), delivery.OutcomeFatal)
		br.Info.Capabilities.EditThreadReplies = new(true)
		editor = br
		bad = in
		bad.Key = ""
	}
	run(delivery.PublishEditorReplyOp(editor, bad), delivery.OutcomeFatal)
	bad = in
	bad.DiscussionChatID = "other"
	if tc.discussion != "" {
		bad.DiscussionChatID = ""
	}
	run(delivery.PublishEditorReplyOp(editor, bad), delivery.OutcomeFatal)
	run(delivery.UpdateEditorReplyOp(editor, token, in), delivery.OutcomeFatal)
	bad = in
	bad.ThreadRef = token
	run(delivery.PublishEditorReplyOp(editor, bad), delivery.OutcomeFatal)
	target := tc.parent
	if tc.discussion != "" {
		target = tc.prior
	}
	run(delivery.UpdateEditorReplyOp(editor, target, in), delivery.OutcomeFatal)
	if len(fake.Requests()) != 0 {
		t.Fatal("invalid input sent")
	}
	create := run(delivery.PublishEditorReplyOp(editor, in), delivery.OutcomeOK)
	in.ThreadRef, in.Message.Blocks[0].Text = create.ThreadRef, "Edited reminder"
	edit := run(delivery.UpdateEditorReplyOp(editor, tc.id, in), delivery.OutcomeOK)
	for _, got := range []delivery.Outcome{create, edit} {
		if got.MessageID != tc.id || got.ThreadRef != tc.thread {
			t.Fatalf("wrong address %+v", got)
		}
	}
	reqs := fake.Requests()
	if reqs[0].Method != http.MethodPost || reqs[0].Path != tc.createPath || reqs[1].Method != tc.editMethod || reqs[1].Path != tc.editPath ||
		in.Message.Buttons[0].ActionID != "working-action" {
		t.Fatalf("wrong writes or mutated draft: %+v", reqs)
	}
	for i, req := range reqs {
		fields, body := tc.createFields, "Synthetic reminder"
		if i == 1 {
			fields, body = tc.editFields, "Edited reminder"
		}
		for _, field := range append([]string{body, "Test message", "preview-0"}, fields...) {
			if !strings.Contains(req.Body, field) {
				t.Fatalf("missing %s in %s", field, req.Body)
			}
		}
		for _, forbidden := range []string{"working-action", "production-key", `"notify":true`, "allow_sending_without_reply", "muster-mention:", "tg://user"} {
			if strings.Contains(req.Body, forbidden) {
				t.Fatalf("unexpected %s in %s", forbidden, req.Body)
			}
		}
	}
	if tc.channel == "bridge" && http.Header(reqs[0].Headers).Get("Idempotency-Key") != in.Key {
		t.Fatal("missing Bridge key")
	}
	// The fake accepts a creation on the reused connection and closes it
	// before headers. Count actual writes including any transport replay.
	in.Key = "MT1234567890AC"
	fault(tc.createPath, fakeserver.Fault{DisconnectAfter: true})
	run(delivery.PublishEditorReplyOp(editor, in), delivery.OutcomeUnknown)
	reqs = fake.Requests()
	if saved.Load() != 2 || len(reqs) != 3 || reqs[2].Status != 0 || reqs[2].RemoteAddr == "" ||
		reqs[2].RemoteAddr != reqs[1].RemoteAddr || reqs[2].Method != http.MethodPost || reqs[2].Path != tc.createPath ||
		tc.channel == "bridge" && http.Header(reqs[2].Headers).Get("Idempotency-Key") != in.Key {
		t.Fatalf("lost reply sent more than once or on a cold connection: %+v", reqs)
	}

	for i, body := range tc.mismatch {
		in.Key = fmt.Sprintf("MT%012d", i+1)
		fault(tc.createPath, fakeserver.Fault{Status: status, Body: body})
		run(delivery.PublishEditorReplyOp(editor, in), delivery.OutcomeUnknown)
	}
	fault(tc.editPath, tc.gone)
	run(delivery.UpdateEditorReplyOp(editor, tc.id, in), delivery.OutcomeGone)
	invalidEdit := tc.mismatch[0]
	switch tc.channel {
	case "bridge":
		invalidEdit = `{}`
		fault(tc.editPath, fakeserver.Fault{Status: http.StatusGone, ContentType: "application/problem+json",
			Body: `{"title":"expired","status":410,"class":"gone","reason":"edit_window_closed"}`})
		run(delivery.UpdateEditorReplyOp(editor, tc.id, in), delivery.OutcomeEditWindowClosed)
		br := editor.(bridge.Editor)
		br.Info.Capabilities.StructuredBlocks = new(true)
		first := in
		first.Key, first.ThreadRef = "MT1234567890AD", ""
		run(delivery.PublishEditorReplyOp(br, first), delivery.OutcomeOK)
		requests := fake.Requests()
		last := requests[len(requests)-1]
		if !strings.Contains(last.Body, `"thread_ref":null`) || !strings.Contains(last.Body, `"kind":"thread_event"`) ||
			!strings.Contains(last.Body, `"kind":"test_marker"`) || !strings.Contains(last.Body, `"buttons":[{`) {
			t.Fatalf("invalid structured first reply: %s", last.Body)
		}
	case "mattermost":
		plain := in
		plain.Message.Buttons = nil
		run(delivery.UpdateEditorReplyOp(editor, tc.id, plain), delivery.OutcomeOK)
		requests := fake.Requests()
		if body := requests[len(requests)-1].Body; !strings.Contains(body, `"attachments":[]`) || !strings.Contains(body, "Edited reminder") {
			t.Fatalf("plain edit kept old actions: %s", body)
		}
	case "telegram":
		fault(tc.editPath, fakeserver.Fault{Status: http.StatusBadRequest,
			Body: `{"ok":false,"error_code":400,"description":"Bad Request: message is not modified"}`})
		run(delivery.UpdateEditorReplyOp(editor, tc.id, in), delivery.OutcomeOK)
		fault(tc.createPath, fakeserver.Fault{Status: http.StatusBadRequest,
			Body: `{"ok":false,"error_code":400,"description":"Bad Request: message to be replied not found"}`})
		run(delivery.PublishEditorReplyOp(editor, in), delivery.OutcomeThreadLost)
	}
	fault(tc.editPath, fakeserver.Fault{Status: http.StatusOK, Body: invalidEdit})
	run(delivery.UpdateEditorReplyOp(editor, tc.id, in), delivery.OutcomeUnknown)
}

func TestEditorMattermostReplyAccess(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   delivery.OutcomeKind
	}{
		{http.StatusOK, editorMMReply, delivery.OutcomeOK},
		{http.StatusNotFound, `{"message":"gone"}`, delivery.OutcomeGone},
		{http.StatusForbidden, `{"message":"private"}`, delivery.OutcomeFatal},
		{http.StatusOK, strings.Replace(editorMMReply, "bot", "foreign", 1), delivery.OutcomeFatal},
		{http.StatusOK, strings.Replace(editorMMReply, "ops", "elsewhere", 1), delivery.OutcomeFatal},
		{http.StatusOK, strings.Replace(editorMMReply, editorReplyID, editorParentID, 1), delivery.OutcomeFatal},
		{http.StatusOK, strings.Replace(editorMMReply, editorParentID, "other", 1), delivery.OutcomeFatal},
		{http.StatusOK, strings.Replace(editorMMReply, editorParentID, "", 1), delivery.OutcomeFatal},
	} {
		var gets atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/v4/posts/"+editorReplyID {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			gets.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		}))
		mm := editorClient(t, "mattermost", server.URL).(*mattermost.Client)
		check := func(parent string) delivery.Outcome {
			return mm.CheckEditorReply(t.Context(), outbound.ClassInteractive, editorReplyID, "ops", "bot", parent)
		}
		bad, out := check(editorReplyID), check(editorParentID)
		server.Close()
		if gets.Load() != 1 || bad.Kind != delivery.OutcomeFatal || out.Kind != tc.want || out.Error != "" {
			t.Errorf("post %s: got %+v, want %s, invalid parent %+v, reads %d", tc.body, out, tc.want, bad, gets.Load())
		}
	}
}

func replyOperation(key, slot, intent string, generation, revision int64) Input {
	in := rootOperation(key, intent, generation, revision)
	in.Slot = slot
	in.RequestDigest = sha256.Sum256([]byte(key + slot + intent))
	return in
}

func (f *fixture) replyDraft(event string) Render {
	return func(ctx context.Context, destination string, info json.RawMessage) (delivery.EditorRoot, messageprofiles.DraftAccess, error) {
		draft, source, err := f.render(ctx, destination, info)
		draft.Message.Kind, draft.Message.Blocks = messages.KindReply, nil
		draft.Message.Lines = []string{"Synthetic " + event}
		messages.StructureThread(&draft.Message, event)
		return draft, source, err
	}
}

func (f *fixture) callsTo(key string) int {
	f.fake.mu.Lock()
	defer f.fake.mu.Unlock()
	n := 0
	for _, call := range f.fake.calls {
		if call == key {
			n++
		}
	}
	return n
}

const (
	replyGet   = "GET /api/v4/posts/" + editorReplyID
	replyPut   = "PUT /api/v4/posts/" + editorReplyID + "/patch"
	childReply = `{"id":"` + editorReplyID + `","channel_id":"alerts","user_id":"bot-1","root_id":"` + editorPost + `"}`
)

func (f *fixture) replyAnswers() {
	f.fake.answer(editorCreate, childReply)
	f.fake.answer(replyGet, childReply)
	f.fake.answer(replyPut, childReply)
}

func TestEditorReplyDispatch(t *testing.T) {
	f, p, v := newEditor(t)
	ctx, s := t.Context(), f.svc
	create := replyOperation("first", "reminder", "create", 1, 0)
	render := f.replyDraft(create.Slot)
	for _, wrong := range []Render{f.render, f.replyDraft("resolved")} {
		if _, err := s.Run(ctx, f.req, v.ID, create, wrong); !errors.Is(err, ErrEventMismatch) || p.audits != 0 || f.writes() != 0 {
			t.Fatalf("wrong selection accepted: %v", err)
		}
	}
	create.Generation = 0
	if _, err := s.Run(ctx, f.req, v.ID, create, render); !errors.Is(err, ErrRootRequired) || p.audits != 0 || f.writes() != 0 {
		t.Fatalf("absent parent: %v", err)
	}
	if _, err := s.Run(ctx, f.req, v.ID, rootOperation("parent", "create", 0, 0), f.render); err != nil {
		t.Fatal(err)
	}
	f.replyAnswers()
	create.Generation = 1
	op, err := s.Run(ctx, f.req, v.ID, create, render)
	if err != nil || op.State != "succeeded" || op.Slot != "reminder" || op.RootGeneration != 1 || op.SlotRevision != 1 ||
		f.callsTo(editorGet) != 1 || f.callsTo(editorCreate) != 2 || p.reply.ThreadRef != text(editorPost) || p.reply.MessageID != editorReplyID {
		t.Fatalf("create: %+v, %v, post=%+v", op, err, p.reply)
	}
	business := s.Business.(*clock.Manual)
	business.Advance(time.Second)
	if dup, err := s.Run(ctx, f.req, v.ID, create, nil); err != nil || dup.ID != op.ID || !p.session.LastActivityAt.Equal(v.CreatedAt) || p.audits != 4 {
		t.Fatalf("duplicate confirmed reply: %+v, %v", dup, err)
	}
	edit := replyOperation("second", "reminder", "update", 1, 1)
	f.fake.answer(replyGet, strings.Replace(childReply, editorPost, "different", 1))
	if got, err := s.Run(ctx, f.req, v.ID, edit, render); err != nil || got.State != "failed" || got.Reason != "access_denied" ||
		got.StartedAt != nil || got.ReplacementAvailable || !p.session.LastActivityAt.Equal(v.CreatedAt) || f.callsTo(replyPut) != 0 {
		t.Fatalf("foreign child: %+v, %v", got, err)
	}
	f.replyAnswers()
	f.fake.answer(editorGet, strings.Replace(editorReply, "bot-1", "other", 1))
	if got, err := s.Run(ctx, f.req, v.ID, replyOperation("foreign", "reminder", "update", 1, 1), render); err != nil ||
		got.Reason != "access_denied" || got.StartedAt != nil || f.callsTo(replyGet) != 1 || f.callsTo(replyPut) != 0 {
		t.Fatalf("foreign parent: %+v, %v", got, err)
	}
	f.fake.answer(editorGet, editorReply)
	got, err := s.Run(ctx, f.req, v.ID, replyOperation("third", "reminder", "update", 1, 1), render)
	if err != nil || got.State != "succeeded" || got.SlotRevision != 2 || p.session.RootRevision != 1 ||
		p.reply.MessageID != editorReplyID || p.reply.Revision != 2 || p.post.MessageID != editorPost || f.callsTo(replyPut) != 1 ||
		f.callsTo(editorCreate) != 2 || f.callsTo(editorPut) != 0 || p.audits != 10 || !p.session.LastActivityAt.Equal(business.Now()) {
		t.Fatalf("edit: %+v, %v, post=%+v", got, err, p.reply)
	}
}

func TestEditorReplyAfterWait(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*fixture, *editorPool)
		want   error
	}{
		{"new generation", func(_ *fixture, p *editorPool) { p.session.RootGeneration++ }, ErrSlotConflict},
		{"parent", func(_ *fixture, p *editorPool) { p.post.MessageID = "changed" }, ErrSlotConflict},
		{"chat", func(_ *fixture, p *editorPool) { p.session.ChatID = "other" }, ErrChanged},
		{"source", func(_ *fixture, p *editorPool) { p.stale = true }, messageprofiles.ErrVersionMismatch},
		{"rights", func(f *fixture, p *editorPool) { p.onStart = func() { f.db.grants = nil } }, messageprofiles.Denied("destinations:test")},
		{"expiry", func(f *fixture, p *editorPool) {
			p.onStart = func() { f.svc.Business.(*clock.Manual).Advance(idleTimeout) }
		}, ErrSession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, p, v := newEditor(t)
			// An event under a replacement root starts again at revision zero.
			p.session.RootGeneration, p.session.RootRevision = 2, 2
			p.post = dbgen.MessageTestPost{ID: 2, RootGeneration: 2, Slot: "root", Revision: 2, MessageID: editorPost, RemovalState: "pending"}
			f.svc.Interactive = editorWait{f.svc.Interactive, func() { tc.change(f, p) }}
			in := replyOperation("first", "reminder", "create", 2, 0)
			_, err := f.svc.Run(t.Context(), f.req, v.ID, in, f.replyDraft(in.Slot))
			if !errors.Is(err, tc.want) || f.writes() != 0 || p.op.State != "accepted" || p.audits != 1 || p.reply.ID != 0 {
				t.Fatalf("after waiting: state=%s, writes=%d, err=%v", p.op.State, f.writes(), err)
			}
		})
	}
}

func TestEditorBridgeReplyCapabilities(t *testing.T) {
	const (
		enabled = bridgeEditorPrefix + `"capabilities":{"edit_thread_replies":true},"limits":{"max_body_length":1000,"edit_max_age_seconds":600}}`
		edit    = "PATCH /v1/thread-replies/child"
	)
	for _, tc := range []struct {
		name, first, latest, refusal string
	}{
		{"withdrawn", enabled, bridgeEditorInfo, "unsupported"},
		{"added", bridgeEditorInfo, enabled, ""},
		{"expired", enabled, strings.Replace(enabled, "600", "300", 1), "edit_window_closed"},
		{"limit", enabled, strings.Replace(enabled, "1000", "800", 1), "target_changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "bridge")
			f.db.c.BridgeInfo = []byte(tc.first)
			f.fake.answer("GET /v1/info", tc.first)
			f.fake.answer("POST /v1/channels/ops/check", `{"name":"Support"}`)
			f.fake.answer(edit, `{"truncated":false}`)
			p := &editorPool{testDB: f.db}
			f.svc.Pool, f.svc.Real, f.svc.ReplicaID = p, clock.Real{}, func() string { return "one" }
			f.setupEditor()
			v := f.open(t)
			p.session.RootGeneration, p.session.RootRevision = 1, 3
			p.post = dbgen.MessageTestPost{ID: 1, Revision: 3, MessageID: "bridge-parent", ThreadRef: text("latest"), RemovalState: "pending"}
			p.reply = dbgen.MessageTestPost{ID: 2, Slot: "resolved", Revision: 1, MessageID: "child", ThreadRef: text("original"),
				PublishedAt: v.CreatedAt.Add(-241 * time.Second), RemovalState: "pending"}
			f.svc.Interactive = editorWait{f.svc.Interactive, func() { f.fake.answer("GET /v1/info", tc.latest) }}
			in := replyOperation("edit", "resolved", "update", 1, 1)
			op, err := f.svc.Run(t.Context(), f.req, v.ID, in, f.replyDraft(in.Slot))
			if err != nil || op.Reason != tc.refusal || p.audits != 2 || p.session.RootRevision != 3 ||
				p.post.ThreadRef != text("latest") || p.reply.ThreadRef != text("original") {
				t.Fatalf("wrong outcome or reference: %+v, %v", op, err)
			}
			if tc.refusal != "" {
				if op.State != "failed" || op.StartedAt != nil || f.callsTo(edit) != 0 || p.reply.Revision != 1 ||
					op.ReplacementAvailable != (tc.refusal != "target_changed") {
					t.Fatalf("dispatch despite refusal: %+v", op)
				}
			} else if op.State != "succeeded" || f.callsTo(edit) != 1 || p.reply.Revision != 2 {
				t.Fatalf("newly available edit: %+v", op)
			}
		})
	}
}

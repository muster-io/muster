// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messagetests

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/messagetests/dbgen"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/slack"
	"github.com/muster-io/muster/internal/telegram"
)

func digest(input string) []byte {
	sum := sha256.Sum256([]byte(input))
	return sum[:]
}

func rootInput(key, intent string, generation, revision int64) slotRequest {
	return slotRequest{slot: "root", key: key, intent: intent, generation: generation, revision: revision,
		requestDigest: digest(key + intent), contentDigest: digest("text"), sourceAccess: []byte("{}")}
}

func TestMessageTestReplacement(t *testing.T) {
	in := rootInput("new", "replace", 2, 5)
	in.acknowledged, in.replaces = true, "mt0000000000aa"
	op := dbgen.MessageTestOperation{PublicID: "MT0000000000AA", Slot: "root", Intent: "update", State: "failed",
		RootGeneration: 2, SlotRevision: 5, ContentDigest: in.contentDigest}
	for reason, want := range map[string]bool{
		"gone": true, "unsupported": true, "edit_window_closed": true, "access_denied": false,
		"target_changed": false, "rate_limited": false, "refused": false, "unavailable": false,
	} {
		op.Reason = reason
		if in.confirms(op) != want {
			t.Errorf("replacement after %s: want %t", reason, want)
		}
	}
	op.State, op.Intent, op.Reason = "unknown", "create", "outcome_unknown"
	if !in.confirms(op) {
		t.Fatal("missing explicit replacement after unknown")
	}
	for _, change := range []func(*slotRequest){
		func(r *slotRequest) { r.acknowledged = false },
		func(r *slotRequest) { r.replaces = "MT0000000000AB" },
		func(r *slotRequest) { r.slot = "resolved" },
		func(r *slotRequest) { r.generation++ },
		func(r *slotRequest) { r.revision++ },
		func(r *slotRequest) { r.contentDigest = digest("different") },
	} {
		modified := in
		change(&modified)
		if modified.confirms(op) {
			t.Fatal("accepted a confirmation for another attempt")
		}
	}
	for _, state := range []string{"accepted", "started", "succeeded"} {
		op.State = state
		if in.confirms(op) {
			t.Fatalf("replacement after %s", state)
		}
	}
}

type operationTx struct {
	pgx.Tx
	rows map[string]any
	fail string
}

var errQuery = errors.New("editor query failed")

type brokenRow struct{}

func (brokenRow) Scan(...any) error { return errQuery }

func (tx *operationTx) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	name := strings.Fields(sql)[2]
	if tx.fail == name {
		return brokenRow{}
	}
	return row{tx.rows[name]}
}

func (tx *operationTx) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	if tx.fail == strings.Fields(sql)[2] {
		return pgconn.CommandTag{}, errQuery
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

type flag struct{ Value bool }

func TestMessageTestGate(t *testing.T) {
	f, ctx := mattermostFixture(t), t.Context()
	s := f.svc
	tx := &operationTx{rows: map[string]any{"LockMessageTestGate": flag{true}, "MessageTestCallerReady": flag{true}}}
	check := func(want error) {
		t.Helper()
		if err := s.lockGate(ctx, tx); !errors.Is(err, want) {
			t.Fatalf("gate: %v, want %v", err, want)
		}
	}
	check(ErrClosed)
	s.Real, s.ReplicaID = clock.Real{}, func() string { return "" }
	check(ErrClosed)
	s.ReplicaID = func() string { return "one" }
	check(nil)
	for _, failure := range []string{"LockMessageTestGate", "MessageTestCallerReady"} {
		tx.fail = failure
		check(errQuery)
		tx.fail = ""
		tx.rows[failure] = flag{false}
		check(ErrClosed)
		tx.rows[failure] = flag{true}
	}
	delete(tx.rows, "LockMessageTestGate")
	check(ErrClosed)
}

type activationPool struct {
	*operationTx
	inTx    bool
	commits int
}

func (p *activationPool) BeginTx(_ context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	if p.inTx || opts.IsoLevel != pgx.ReadCommitted {
		return nil, errQuery
	}
	p.inTx = true
	return p, nil
}

func (p *activationPool) Commit(context.Context) error {
	p.commits++
	p.inTx = false
	return nil
}

func (p *activationPool) Rollback(context.Context) error {
	p.inTx = false
	return nil
}

func (p *activationPool) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if p.inTx != strings.Contains(sql, "name: LockEditorActivation ") {
		return brokenRow{}
	}
	return p.operationTx.QueryRow(ctx, sql, args...)
}

func TestMessageTestActivation(t *testing.T) {
	ctx := t.Context()
	p := &activationPool{operationTx: &operationTx{rows: map[string]any{
		"MessageTestsReady": flag{true}, "MessageTestCallerReady": flag{true},
		"EditorActivationCandidate": flag{true}, "LockEditorActivation": struct{ Revision int64 }{7},
		"RetainedEditorClaims": dbgen.RetainedEditorClaimsRow{ClaimRevision: 7, Retained: []byte("{}")},
	}}}
	s := &Service{OrgID: 1, Pool: p, Real: clock.Real{}}
	if s.Ready(ctx) || s.Activate(ctx) != nil || p.commits != 0 {
		t.Fatal("missing caller admitted")
	}
	s.ReplicaID = func() string { return "one" }
	if !s.Ready(ctx) {
		t.Fatal("registered caller on an active installation")
	}
	for _, query := range []string{"MessageTestsReady", "MessageTestCallerReady"} {
		p.fail = query
		if s.Ready(ctx) {
			t.Fatalf("reported readiness after failure of %s", query)
		}
	}
	for _, query := range []string{"EditorActivationCandidate", "LockEditorActivation", "RetainedEditorClaims", "ActivateMessageTests"} {
		p.fail = query
		if err := s.Activate(ctx); !errors.Is(err, errQuery) || p.inTx {
			t.Fatalf("%s: activation error %v, locked=%t", query, err, p.inTx)
		}
	}
	// A changed revision discards the scan without attempting the write.
	p.rows["LockEditorActivation"] = struct{ Revision int64 }{8}
	if err := s.Activate(ctx); err != nil {
		t.Fatal(err)
	}
	delete(p.rows, "RetainedEditorClaims")
	if err := s.Activate(ctx); err != nil {
		t.Fatal(err)
	}
	p.rows["RetainedEditorClaims"] = dbgen.RetainedEditorClaimsRow{ClaimRevision: 8, Retained: []byte("{}")}
	p.commits, p.fail = 0, ""
	if err := s.Activate(ctx); err != nil || p.commits != 2 || p.inTx {
		t.Fatalf("activation commits=%d locked=%t: %v", p.commits, p.inTx, err)
	}
}

func TestMessageTestRootStorage(t *testing.T) {
	f, ctx := mattermostFixture(t), t.Context()
	s := f.svc
	org, now := s.OrgID, s.Business.Now()
	session := dbgen.MessageTestSession{OrgID: org, ID: 2, PublicID: "MS0000000000AA", LastActivityAt: now}
	op := dbgen.MessageTestOperation{ID: 3, OrgID: org, SessionID: session.ID, Slot: "root", State: "accepted"}
	post := dbgen.MessageTestPost{ID: 4, Revision: 1, RemovalState: "pending"}
	tx := &operationTx{rows: map[string]any{
		"LockMessageTestSession": session, "MessageTestSlotBusy": flag{}, "UncertainMessageTestPublication": flag{},
		"AcceptMessageTestOperation": op, "CurrentMessageTestPost": post, "ConfirmMessageTestRoot": session,
		"RecordMessageTestPost": post, "RecordMessageTestEdit": post,
	}}
	q := dbgen.New(tx)
	if _, err := s.lockSession(ctx, q, f.req, session.PublicID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.lockSession(ctx, q, f.req, "foreign"); !errors.Is(err, ErrSession) {
		t.Fatalf("invalid reference: %v", err)
	}
	check := func(in slotRequest, added bool, want error) {
		t.Helper()
		got, created, err := s.acceptOperation(ctx, q, session, in)
		if !errors.Is(err, want) || created != added || err == nil && got.ID != op.ID {
			t.Fatalf("%s: id=%d new=%t, %v, want new=%t, %v", in.intent, got.ID, created, err, added, want)
		}
	}
	in := rootInput("one", "create", 0, 0)
	check(in, true, nil)
	for _, failure := range []string{"MessageTestOperationByKey", "MessageTestSlotBusy", "UncertainMessageTestPublication", "AcceptMessageTestOperation"} {
		tx.fail = failure
		check(in, false, errQuery)
	}
	tx.fail = ""
	tx.rows["MessageTestSlotBusy"] = flag{true}
	check(in, false, ErrSlotConflict)
	tx.rows["MessageTestSlotBusy"], tx.rows["UncertainMessageTestPublication"] = flag{}, flag{true}
	check(in, false, ErrSlotConflict)
	in.acknowledged = true
	check(in, false, ErrConfirmation)
	in.acknowledged = false
	op.RequestDigest = in.requestDigest
	tx.rows["MessageTestOperationByKey"] = op
	session.RootGeneration, session.RootRevision = 1, 1
	check(in, false, nil)
	in.requestDigest = digest("changed")
	check(in, false, ErrKeyConflict)
	delete(tx.rows, "MessageTestOperationByKey")
	check(in, false, ErrSlotConflict)
	check(rootInput("two", "invalid", 1, 1), false, ErrSlotConflict)
	edit := rootInput("two", "update", 1, 1)
	check(edit, true, nil)
	tx.fail = "CurrentMessageTestPost"
	check(edit, false, errQuery)
	tx.fail = ""
	delete(tx.rows, "CurrentMessageTestPost")
	check(edit, false, ErrSlotConflict)
	replace := rootInput("new", "replace", 1, 1)
	check(replace, false, ErrConfirmation)
	tx.fail = "LatestMessageTestOperation"
	check(replace, false, errQuery)
	tx.fail = ""
	last := dbgen.MessageTestOperation{ID: 9, Slot: "root", State: "unknown", PublicID: "MT0000000000AA",
		ContentDigest: replace.contentDigest, RootGeneration: 1, SlotRevision: 1}
	replace.replaces, replace.acknowledged = last.PublicID, true
	tx.rows["LatestMessageTestOperation"] = last
	check(replace, true, nil)
	s.Business.(*clock.Manual).Advance(idleTimeout)
	check(replace, false, ErrSession)
	if _, err := s.lockSession(ctx, q, f.req, session.PublicID); !errors.Is(err, ErrSession) {
		t.Fatalf("expired reference: %v", err)
	}
	for _, intent := range []string{"create", "update", "replace"} {
		op.Intent = intent
		if id, err := recordRoot(ctx, q, op, post, now); err != nil || id != post.ID {
			t.Fatalf("%s: id=%d, %v", op.Intent, id, err)
		}
	}
	for _, failure := range []string{"ConfirmMessageTestRoot", "RetireMessageTestGeneration", "RecordMessageTestPost"} {
		tx.fail = failure
		if _, err := recordRoot(ctx, q, op, post, now); !errors.Is(err, errQuery) {
			t.Fatalf("%s: %v", tx.fail, err)
		}
	}
	if _, err := operationEntry(op, "destination", "mattermost"); err == nil {
		t.Fatal("missing original audit context")
	}
}

func editorClient(t *testing.T, channel, base string) delivery.Editor {
	t.Helper()
	policy, err := outbound.ParsePolicy("standard", []string{"127.0.0.0/8"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	n := mattermost.Network{Policy: outbound.StaticPolicy(policy), Log: logging.New(io.Discard, logging.LevelInfo), Real: clock.Real{}}
	var editor delivery.Editor
	switch channel {
	case "mattermost":
		editor, err = mattermost.NewClient(n, mattermost.Settings{ServerURL: base, Token: token})
	case "slack":
		editor, err = slack.NewClient(slack.Network(n), slack.Settings{BotToken: token, Route: func(logging.Secret) string { return base }})
	case "telegram":
		var client *telegram.Client
		client, err = telegram.NewClient(telegram.Network(n), telegram.Settings{BaseURL: base, Token: token})
		editor = telegram.Editor{Client: client}
	case "bridge":
		info, parseErr := bridge.ParseInfo([]byte(`{"protocol_version":"1","bridge":{"name":"b","version":"1"},
			"messenger":{"name":"chat"},"user_lookup":"none","event_delivery":["poll"],
			"capabilities":{"buttons":{"max_per_message":8,"max_per_row":4,"data_max_bytes":256,"styles":["primary","neutral"]}},
			"limits":{"max_body_length":1000,"edit_max_age_seconds":null}}`))
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		var client *bridge.Client
		client, err = bridge.NewClient(bridge.Network(n), bridge.Settings{BaseURL: base, Token: token})
		editor = bridge.Editor{Client: client, Info: info}
	default:
		t.Fatalf("unknown channel %s", channel)
	}
	if err != nil {
		t.Fatal(err)
	}
	return editor
}

func editorInput(chat string) delivery.EditorRoot {
	return delivery.EditorRoot{ChatID: chat, BotID: "bot", Key: "MT1234567890AB", Version: "v1", PublicURL: "https://muster.example",
		Message: messages.Message{Kind: messages.KindRoot, Language: "en", Colour: messages.ColourFiring,
			Blocks: []messages.ProfileBlock{
				{Kind: "heading", Header: &messages.HeaderBlock{Text: "Synthetic title", URL: "https://muster.example/",
					Emoji: "🔴", Status: "firing", Color: "#ff0000", ShowTitle: true}},
				{Kind: "summary", Text: "Synthetic body"},
			},
			Buttons: []messages.Button{{Command: buttons.CommandAcknowledge, Label: "Ack", ActionID: "working-action", KeyID: "production-key"}},
		}}
}

func TestEditorRootAdapters(t *testing.T) {
	const (
		mmID = "abcdefghijklmnopqrstuvwxyz"
		mmOK = `{"id":"abcdefghijklmnopqrstuvwxyz","user_id":"bot","channel_id":"ops"}`
		tgOK = `{"ok":true,"result":{"message_id":45,"chat":{"id":-1001}}}`
		slOK = `{"ok":true,"channel":"C0FAKEALERTS","ts":"1.000002"}`
		brOK = `{"message_id":"m1","thread_ref":"topic","truncated":false,"replayed":false}`
	)
	for _, tc := range []struct {
		channel, chat, id, thread, createPath, updatePath, created, updated, mismatch, gone string
		goneStatus                                                                          int
	}{
		{"mattermost", "ops", mmID, "", "/api/v4/posts", "/api/v4/posts/" + mmID + "/patch", mmOK, mmOK,
			strings.Replace(mmOK, `"bot"`, `"other"`, 1), `{"message":"gone"}`, 404},
		{"telegram", "-1001", "45", "", "/bot" + token + "/sendMessage", "/bot" + token + "/editMessageText", tgOK, tgOK,
			strings.Replace(tgOK, "-1001", "-1002", 1), `{"ok":false,"error_code":400,"description":"message to edit not found"}`, 400},
		{"slack", "C0FAKEALERTS", "1.000002", "", "/chat.postMessage", "/chat.update", slOK, slOK,
			`{"ok":true,"channel":"C0FAKEALERTS","ts":"1.000002","message":{"thread_ts":"1.000001"}}`,
			`{"ok":false,"error":"message_not_found"}`, 200},
		{"bridge", "ops", "m1", "topic", "/v1/messages", "/v1/messages/m1", brOK, `{"truncated":false}`,
			`{"message_id":"missing-flags"}`, `{"title":"gone","status":404,"class":"gone"}`, 404},
	} {
		t.Run(tc.channel, func(t *testing.T) {
			fake := fakeserver.New("Editor", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case tc.createPath:
					if tc.channel == "bridge" || tc.channel == "mattermost" {
						w.WriteHeader(http.StatusCreated)
					}
					_, _ = io.WriteString(w, tc.created)
				case tc.updatePath:
					_, _ = io.WriteString(w, tc.updated)
				default:
					t.Errorf("unexpected call %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			s := httptest.NewServer(fake)
			defer s.Close()
			editor := editorClient(t, tc.channel, s.URL)
			in := editorInput(tc.chat)
			run := func(op delivery.Op, kind delivery.OutcomeKind) delivery.Outcome {
				t.Helper()
				out, err := new(delivery.Interactive).Do(t.Context(), delivery.Subject{NoLimiter: true}, op)
				if err != nil || out.Kind != kind || out.Error != "" || out.MessageURL != "" ||
					kind != delivery.OutcomeOK && (out.MessageID != "" || out.ThreadRef != "") {
					t.Fatalf("outcome %+v, err %v, want %s", out, err, kind)
				}
				return out
			}
			fault := func(f fakeserver.Fault) {
				t.Helper()
				f.Times = 1
				if err := fake.SetFault(f); err != nil {
					t.Fatal(err)
				}
			}
			run(delivery.UpdateEditorRootOp(editor, "", in), delivery.OutcomeFatal)
			run(delivery.PublishEditorRootOp(editor, delivery.EditorRoot{}), delivery.OutcomeFatal)
			if len(fake.Requests()) != 0 {
				t.Fatal("invalid input sent")
			}
			created := run(delivery.PublishEditorRootOp(editor, in), delivery.OutcomeOK)
			if created.MessageID != tc.id || created.ThreadRef != tc.thread {
				t.Fatalf("address %+v", created)
			}
			in.Message.Blocks[0].Header.Text = "Edited title"
			updated := run(delivery.UpdateEditorRootOp(editor, tc.id, in), delivery.OutcomeOK)
			if updated.MessageID != tc.id || in.Message.Buttons[0].ActionID != "working-action" {
				t.Fatalf("edit %+v or mutated draft", updated)
			}
			requests := fake.Requests()
			if len(requests) != 2 || requests[0].Path != tc.createPath || requests[1].Path != tc.updatePath ||
				!strings.Contains(requests[1].Body, "Edited title") {
				t.Fatalf("writes %+v", requests)
			}
			for _, req := range requests {
				if !strings.Contains(req.Body, "Test message") || !strings.Contains(req.Body, "preview") ||
					!strings.Contains(req.Body, "Synthetic body") || strings.Contains(req.Body, "working-action") ||
					strings.Contains(req.Body, "production-key") || strings.Contains(req.Body, `"notify":true`) {
					t.Fatalf("expected marked, inert draft, got %s", req.Body)
				}
			}
			if tc.channel == "bridge" && (http.Header(requests[0].Headers).Get("Idempotency-Key") != in.Key ||
				!strings.Contains(requests[0].Body, `"mentions":[]`) || !strings.Contains(requests[0].Body, `"kind":"test"`)) {
				t.Fatalf("bridge create %+v", requests[0])
			}

			// Lose the answer before headers, on the actual warmed connection.
			in.Key = "MT1234567890AC"
			fault(fakeserver.Fault{Path: tc.createPath, DisconnectAfter: true})
			run(delivery.PublishEditorRootOp(editor, in), delivery.OutcomeUnknown)
			requests = fake.Requests()
			if len(requests) != 3 || requests[2].Status != 0 || requests[2].RemoteAddr == "" ||
				requests[2].RemoteAddr != requests[1].RemoteAddr {
				t.Fatalf("wanted one request on a reused connection, got %+v", requests)
			}
			in.Key = "MT1234567890AD"
			fault(fakeserver.Fault{Path: tc.createPath, Status: http.StatusOK, Body: tc.mismatch})
			run(delivery.PublishEditorRootOp(editor, in), delivery.OutcomeUnknown)
			mime := "application/json"
			if tc.channel == "bridge" {
				mime = "application/problem+json"
			}
			fault(fakeserver.Fault{Path: tc.updatePath, Status: tc.goneStatus, Body: tc.gone, ContentType: mime})
			run(delivery.UpdateEditorRootOp(editor, tc.id, in), delivery.OutcomeGone)
			badEdit := map[string]string{
				"mattermost": strings.Replace(mmOK, mmID, "bbbbbbbbbbbbbbbbbbbbbbbbbb", 1),
				"telegram":   strings.Replace(tgOK, "45", "46", 1),
				"slack":      strings.Replace(slOK, "1.000002", "1.000003", 1),
				"bridge":     `{}`,
			}
			fault(fakeserver.Fault{Path: tc.updatePath, Status: http.StatusOK, Body: badEdit[tc.channel]})
			run(delivery.UpdateEditorRootOp(editor, tc.id, in), delivery.OutcomeUnknown)
			if len(fake.Requests()) != 6 {
				t.Fatal("unexpected retry, follow-up read or replacement")
			}
			switch tc.channel {
			case "bridge":
				fault(fakeserver.Fault{Path: tc.updatePath, Status: http.StatusGone, ContentType: mime,
					Body: `{"title":"expired","status":410,"class":"gone","reason":"edit_window_closed"}`})
				run(delivery.UpdateEditorRootOp(editor, tc.id, in), delivery.OutcomeEditWindowClosed)
			case "telegram":
				fault(fakeserver.Fault{Path: tc.updatePath, Status: http.StatusBadRequest,
					Body: `{"ok":false,"error_code":400,"description":"Bad Request: message is not modified"}`})
				run(delivery.UpdateEditorRootOp(editor, tc.id, in), delivery.OutcomeOK)
			}
		})
	}
}

// Mirror a root and one reply for the service tests. PostgreSQL integration tests
// cover uniqueness, row locks, lease races and deferred commit failures.
type editorRows struct {
	session     dbgen.MessageTestSession
	post        dbgen.MessageTestPost
	reply       dbgen.MessageTestPost
	op          dbgen.MessageTestOperation
	publication dbgen.MessageTestOperation
	audits      int
}

type editorPool struct {
	*testDB
	editorRows
	failResult, stale bool
	onStart           func()
	conflict          func() error
}

type editorTx struct {
	pgx.Tx
	editorRows
	pool *editorPool
}

func (p *editorPool) BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	tx, err := p.testDB.BeginTx(ctx, opts)
	return &editorTx{Tx: tx, pool: p, editorRows: p.editorRows}, err
}

func (tx *editorTx) Commit(ctx context.Context) error {
	if tx.pool.failResult && tx.op.State == "succeeded" {
		tx.pool.failResult = false
		return errQuery
	}
	tx.pool.editorRows = tx.editorRows
	return tx.Tx.Commit(ctx)
}

func (tx *editorTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	switch strings.Fields(sql)[2] {
	case "InsertAuditEntry":
		data, _ := json.Marshal(args)
		for _, unsafe := range []string{"Synthetic", token, tx.session.EditorID, tx.post.MessageID} {
			if unsafe != "" && strings.Contains(string(data), unsafe) {
				return pgconn.CommandTag{}, errQuery
			}
		}
		tx.audits++
	case "RecordMessageTestRemoval":
		tx.post.RemovalState = args[0].(string)
		tx.post.RemovalCheckedAt = tx.op.FinishedAt
	case "ConfirmMessageTestReply", "RenewMessageTestCleanup":
		tx.session.LastActivityAt = args[0].(time.Time)
	case "SetMessageTestThreadRef":
		tx.post.ThreadRef = text(args[0].(string))
	case "RetireMessageTestGeneration", "RetireMessageTestReply", "BindMessageTestDiscussionCopies", "lock_timeout":
	case "PruneMessageTestSessions":
		tx.session, tx.op = dbgen.MessageTestSession{}, dbgen.MessageTestOperation{}
	default:
		return pgconn.CommandTag{}, errQuery
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

type editorList struct {
	pgx.Rows
	value any
}

func (r *editorList) Close()     {}
func (r *editorList) Err() error { return nil }
func (r *editorList) Next() bool { return r.value != nil }
func (r *editorList) Scan(out ...any) error {
	v := r.value
	r.value = nil
	return (row{v}).Scan(out...)
}

func (tx *editorTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	switch strings.Fields(sql)[2] {
	case "ListMessageTestCleanupPosts":
		if tx.post.ID != 0 {
			return &editorList{value: tx.post}, nil
		}
		return &editorList{}, nil
	case "ListMessageTestCleanupSources":
		if op := tx.publication; op.ID != 0 {
			return &editorList{value: dbgen.ListMessageTestCleanupSourcesRow{PostID: op.PostID, Intent: op.Intent, State: op.State,
				Slot: op.Slot, RootGeneration: op.RootGeneration, SlotRevision: op.SlotRevision, SourceAccess: op.SourceAccess}}, nil
		}
		return &editorList{}, nil
	case "ListMessageTestReplyOperations", "ListMessageTestReplySources":
		return &editorList{}, nil
	case "LockIdleMessageTestSessions":
		if tx.session.ID == 0 || tx.session.LastActivityAt.After(args[1].(time.Time)) {
			return &editorList{}, nil
		}
		return &editorList{value: dbgen.LockIdleMessageTestSessionsRow{ID: tx.session.ID, DestinationPublicID: tx.session.DestinationPublicID}}, nil
	case "ExpireMessageTestClaims":
		if tx.op.State == "started" && !tx.session.LastActivityAt.After(args[4].(time.Time)) {
			tx.op.State, tx.op.Reason = "unknown", "outcome_unknown"
			return &editorList{value: tx.op}, nil
		}
		return &editorList{}, nil
	default:
		return tx.Tx.Query(ctx, sql, args...)
	}
}

func (tx *editorTx) QueryRow(ctx context.Context, sql string, a ...any) pgx.Row {
	switch strings.Fields(sql)[2] {
	case "LockMessageTestGate", "MessageTestCallerReady":
		return row{flag{true}}
	case "CheckDraftReferences":
		return row{flag{!tx.pool.stale}}
	case "CreateMessageTestSession":
		tx.session = dbgen.MessageTestSession{ID: 1, OrgID: a[0].(int64), PublicID: a[1].(string),
			ActorKind: a[2].(string), ActorID: a[3].(int64), EditorID: a[4].(string),
			DestinationID: a[5].(int64), DestinationPublicID: a[6].(string), DestinationVersion: a[7].(int64),
			ConnectionID: a[8].(int64), ConnectionVersion: a[9].(int64), Channel: a[10].(string),
			TeamID: a[11].(string), ChatID: a[12].(string), DiscussionChatID: a[13].(string),
			BindingKeyID: a[14].(string), BindingDigest: a[15].([]byte), SourceAccess: a[16].([]byte),
			CreatedAt: a[17].(time.Time), LastActivityAt: a[17].(time.Time)}
		return row{tx.session}
	case "LockMessageTestSession":
		if a[1] != tx.session.PublicID || a[2] != tx.session.EditorID || a[4] != tx.session.ActorID {
			return row{}
		}
		return row{tx.session}
	case "CountMessageTestPosts":
		return row{struct{ Count int64 }{tx.session.RootGeneration}}
	case "MessageTestSlotBusy", "UncertainMessageTestPublication", "MessageTestCleanupSuperseded":
		return row{flag{}}
	case "MessageTestOperationByKey":
		if a[2] != tx.op.OperationKey {
			return row{}
		}
	case "MessageTestOperationByID":
		if a[2] != tx.op.PublicID {
			return row{}
		}
	case "LastMessageTestRemoval":
		if tx.op.Intent != "remove" {
			return row{}
		}
	case "LatestMessageTestOperation":
		if tx.op.Intent == "remove" {
			return row{tx.publication}
		}
		if tx.op.ID == 0 {
			return row{}
		}
	case "AcceptMessageTestOperation":
		tx.op = dbgen.MessageTestOperation{ID: tx.op.ID + 1, OrgID: a[0].(int64), SessionID: a[1].(int64),
			PublicID: a[2].(string), OperationKey: a[3].(string), RequestDigest: a[4].([]byte),
			ContentDigest: a[5].([]byte), SourceAccess: a[6].([]byte), Intent: a[7].(string), Slot: a[8].(string),
			RootGeneration: a[9].(int64), SlotRevision: a[10].(int64), PostID: a[12].(pgtype.Int8),
			AcceptedAt: a[13].(time.Time), AuditContext: a[14].([]byte), State: "accepted"}
	case "StartMessageTestOperation":
		if tx.pool.conflict != nil {
			return conflictRow{tx.pool.conflict()}
		}
		tx.op.State, tx.op.StartedBy = "started", text(a[0].(string))
		tx.op.StartedAt = pgtype.Timestamptz{Time: a[1].(time.Time), Valid: true}
		tx.op.ClaimUntil = pgtype.Timestamptz{Time: a[2].(time.Time), Valid: true}
		if tx.pool.onStart != nil {
			tx.pool.onStart()
		}
	case "RefuseMessageTestOperation":
		tx.op.State, tx.op.Reason = "failed", a[0].(string)
		tx.op.FinishedAt = pgtype.Timestamptz{Time: a[1].(time.Time), Valid: true}
	case "ConfirmMessageTestRoot":
		if a[0].(bool) {
			tx.session.RootGeneration++
		}
		tx.session.RootRevision++
		tx.session.SourceAccess, tx.session.LastActivityAt = a[1].([]byte), a[2].(time.Time)
		return row{tx.session}
	case "RecordMessageTestPost":
		post := dbgen.MessageTestPost{ID: tx.post.ID + 1, OrgID: a[0].(int64), SessionID: a[1].(int64), RootGeneration: a[2].(int64),
			IsCurrent: true, Slot: a[3].(string), Revision: a[4].(int64),
			InDiscussion: a[5].(bool), MessageID: a[6].(string), ThreadRef: a[7].(pgtype.Text),
			PublishedAt: a[8].(time.Time), RemovalState: "pending"}
		if post.Slot == "root" {
			tx.post = post
		} else {
			tx.reply = post
		}
		return row{post}
	case "RecordMessageTestEdit":
		if a[3] != "root" {
			tx.reply.Revision++
			return row{tx.reply}
		}
		tx.post.Revision++
		return row{tx.post}
	case "CurrentMessageTestPost":
		if a[2] != "root" {
			if tx.reply.ID == 0 || tx.reply.Slot != a[2] {
				return row{}
			}
			return row{tx.reply}
		}
		return row{tx.post}
	case "FinishMessageTestOperation":
		tx.op.State, tx.op.Reason = a[0].(string), a[1].(string)
		tx.op.FinishedAt = pgtype.Timestamptz{Time: a[2].(time.Time), Valid: true}
		if postID := a[3].(pgtype.Int8); postID.Valid {
			tx.op.PostID = postID
		}
		if tx.op.Intent != "remove" && tx.op.State == "succeeded" {
			tx.publication = tx.op
		}
	default:
		return tx.Tx.QueryRow(ctx, sql, a...)
	}
	return row{tx.op}
}

const (
	editorPost   = "abcdefghijklmnopqrstuvwxyz"
	editorReply  = `{"id":"abcdefghijklmnopqrstuvwxyz","user_id":"bot-1","channel_id":"alerts"}`
	editorGet    = "GET /api/v4/posts/" + editorPost
	editorPut    = "PUT /api/v4/posts/" + editorPost + "/patch"
	editorCreate = "POST /api/v4/posts"
)

func (f *fixture) render(_ context.Context, _ string, _ json.RawMessage) (delivery.EditorRoot, messageprofiles.DraftAccess, error) {
	chat, discussion := f.db.d.MattermostChannelID.String, ""
	switch f.db.d.Type {
	case "telegram":
		chat, discussion = "-1001", "-1002"
	case "bridge":
		chat = f.db.d.BridgeChannelID.String
	}
	return editorInput("ignored"), messageprofiles.DraftAccess{Required: f.db.grants, Channel: f.db.d.Type, Chat: chat, Discussion: discussion,
		DestinationID: f.db.d.ID, DestinationVersion: f.db.d.Version, ConnectionID: f.db.c.ID, ConnectionVersion: f.db.c.Version,
		OrganizationVersion: 1}, nil
}

func (f *fixture) setupEditor() {
	f.fake.answer(editorCreate, editorReply)
	f.fake.answer(editorPut, editorReply)
	f.fake.answer(editorGet, editorReply)
	f.svc.Interactive = f.path.TestPath
	f.svc.Audit = audit.NewWriter(logging.New(f.log, logging.LevelInfo), f.svc.Business)
	f.req.Transport, f.req.Permissions = audit.TransportAPI, f.db.grants
}

func (f *fixture) writes() int {
	f.fake.mu.Lock()
	defer f.fake.mu.Unlock()
	n := 0
	for _, call := range f.fake.calls {
		if call == editorCreate || call == editorPut {
			n++
		}
	}
	return n
}

func (f *fixture) open(t *testing.T) Session {
	t.Helper()
	r := f.req
	r.Confirmation = f.preview(t).Confirmation
	if _, err := f.svc.Open(t.Context(), r, false, f.render); !errors.Is(err, ErrConfirmation) {
		t.Fatalf("ordinary target: %v", err)
	}
	v, err := f.svc.Open(t.Context(), r, true, f.render)
	if err != nil || v.RemainingSeconds != 14400 || v.RootRevision != 0 || f.writes() != 0 {
		t.Fatalf("opening: %+v, %v", v, err)
	}
	f.req.DestinationID = ""
	return v
}

func newEditor(t *testing.T) (*fixture, *editorPool, Session) {
	t.Helper()
	f := mattermostFixture(t)
	p := &editorPool{testDB: f.db}
	f.svc.Pool, f.svc.Real, f.svc.ReplicaID = p, clock.Real{}, func() string { return "one" }
	f.setupEditor()
	return f, p, f.open(t)
}

func rootOperation(key, intent string, generation, revision int64) Input {
	return Input{Key: key, Intent: intent, Slot: "root", Generation: generation, Revision: revision,
		RequestDigest: sha256.Sum256([]byte(key + intent)), ContentDigest: sha256.Sum256([]byte("Synthetic"))}
}

func TestEditorSessionRoot(t *testing.T) {
	f, p, v := newEditor(t)
	s, ctx := f.svc, t.Context()
	timeSource := s.Business.(*clock.Manual)
	timeSource.Advance(time.Minute)
	in := rootOperation("first", "create", 0, 0)
	created, err := s.Run(ctx, f.req, v.ID, in, f.render)
	if err != nil || created.State != "succeeded" || created.SlotRevision != 1 || created.RootGeneration != 1 ||
		created.StartedAt == nil || created.FinishedAt == nil || p.post.MessageID != editorPost || p.audits != 2 {
		t.Fatalf("first: %+v, %v", created, err)
	}
	activity := timeSource.Now()
	timeSource.Advance(time.Minute)
	repeat, err := s.Run(ctx, f.req, v.ID, in, nil)
	if err != nil || repeat.ID != created.ID || repeat.State != created.State || f.writes() != 1 || p.audits != 2 {
		t.Fatalf("repeat: %+v, %v", repeat, err)
	}
	in.RequestDigest[0]++
	if _, err := s.Run(ctx, f.req, v.ID, in, nil); !errors.Is(err, ErrKeyConflict) {
		t.Fatalf("changed key: %v", err)
	}
	snapshot, err := s.Session(ctx, f.req, v.ID)
	if err != nil || snapshot.LastOperation == nil || snapshot.LastOperation.ID != created.ID ||
		!snapshot.LastActivityAt.Equal(activity) || snapshot.KnownMessageCount != 1 {
		t.Fatalf("read: %+v, %v", snapshot, err)
	}
	got, err := s.Operation(ctx, f.req, v.ID, created.ID)
	if err != nil || got.ID != created.ID || !p.session.LastActivityAt.Equal(activity) {
		t.Fatalf("get: %+v, %v", got, err)
	}
	update := rootOperation("second", "update", 1, 1)
	edited, err := s.Run(ctx, f.req, v.ID, update, f.render)
	if err != nil || edited.State != "succeeded" || edited.RootGeneration != 1 || edited.SlotRevision != 2 ||
		p.post.MessageID != editorPost || f.writes() != 2 || p.audits != 4 {
		t.Fatalf("edit: %+v, %v", edited, err)
	}
	f.fake.answer(editorGet, strings.Replace(editorReply, "bot-1", "another", 1))
	timeSource.Advance(time.Minute)
	denied, err := s.Run(ctx, f.req, v.ID, rootOperation("third", "update", 1, 2), f.render)
	if err != nil || denied.Reason != "access_denied" || denied.ReplacementAvailable || denied.StartedAt != nil ||
		f.writes() != 2 || p.audits != 6 || !p.session.LastActivityAt.Equal(activity.Add(time.Minute)) {
		t.Fatalf("foreign post: %+v, %v", denied, err)
	}
}

func TestEditorLostResult(t *testing.T) {
	f, p, v := newEditor(t)
	s, ctx := f.svc, t.Context()
	p.failResult = true
	in := rootOperation("first", "create", 0, 0)
	s.Business.(*clock.Manual).Advance(time.Second)
	unknown, err := s.Run(ctx, f.req, v.ID, in, f.render)
	if err != nil || unknown.State != "unknown" || !unknown.DuplicateRisk || !unknown.ReplacementAvailable ||
		p.audits != 2 || p.post.ID != 0 || !p.session.LastActivityAt.Equal(v.CreatedAt) {
		t.Fatalf("unknown: %+v, %v", unknown, err)
	}
	if op, err := s.Run(ctx, f.req, v.ID, in, nil); err != nil || op.ID != unknown.ID || f.writes() != 1 {
		t.Fatalf("uncertain repeat: %+v, %v", op, err)
	}
	replace := rootOperation("new", "replace", 0, 0)
	replace.Replaces = unknown.ID
	if _, err := s.Run(ctx, f.req, v.ID, replace, f.render); !errors.Is(err, ErrConfirmation) || f.writes() != 1 {
		t.Fatalf("unconfirmed replacement: %v", err)
	}
	replace.Acknowledged = true
	if op, err := s.Run(ctx, f.req, v.ID, replace, f.render); err != nil || op.State != "succeeded" ||
		op.RootGeneration != 1 || f.writes() != 2 || p.audits != 4 {
		t.Fatalf("confirmed replacement: %+v, %v", op, err)
	}
}

type editorWait struct {
	delivery.TestPath
	wait func()
}

func (p editorWait) Do(ctx context.Context, subject delivery.Subject, op delivery.Op) (delivery.Outcome, error) {
	if subject.Destination != nil {
		p.wait()
	}
	return p.TestPath.Do(ctx, subject, op)
}

func TestEditorAfterWait(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*fixture, *editorPool)
		want   error
	}{
		{"permission", func(f *fixture, _ *editorPool) { f.db.grants = nil }, messageprofiles.Denied("destinations:test")},
		{"source", func(_ *fixture, p *editorPool) { p.stale = true }, messageprofiles.ErrVersionMismatch},
		{"destination", func(f *fixture, _ *editorPool) { f.db.d.Version++ }, ErrChanged},
		{"connection", func(f *fixture, _ *editorPool) { f.db.c.Version++ }, ErrChanged},
		{"bot", func(f *fixture, _ *editorPool) {
			f.fake.answer("GET /api/v4/users/me", `{"id":"another","is_bot":true}`)
		}, ErrChanged},
		{"expiry", func(f *fixture, _ *editorPool) { f.svc.Business.(*clock.Manual).Advance(idleTimeout) }, ErrSession},
		{"started statement", func(f *fixture, p *editorPool) {
			p.onStart = func() { f.svc.Business.(*clock.Manual).Advance(idleTimeout) }
		}, ErrSession},
		{"credential after start lock", func(f *fixture, p *editorPool) {
			p.onStart = func() { f.db.grants = nil }
		}, messageprofiles.Denied("destinations:test")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, p, v := newEditor(t)
			f.svc.Interactive = editorWait{f.svc.Interactive, func() { tc.change(f, p) }}
			_, err := f.svc.Run(t.Context(), f.req, v.ID, rootOperation("first", "create", 0, 0), f.render)
			if !errors.Is(err, tc.want) || f.writes() != 0 || p.op.State != "accepted" || p.audits != 1 {
				t.Fatalf("after waiting: state=%s, writes=%d, err=%v", p.op.State, f.writes(), err)
			}
			if tc.name == "bot" {
				f.svc.Interactive = f.path.TestPath
				f.fake.answer("GET /api/v4/users/me", `{"id":"bot-1","is_bot":true}`)
				acceptedID := p.op.PublicID
				in := rootOperation("first", "create", 0, 0)
				got, err := f.svc.Run(t.Context(), f.req, v.ID, in, f.render)
				if err != nil || got.ID != acceptedID || got.State != "succeeded" || p.audits != 2 || f.writes() != 1 {
					t.Fatalf("resuming the original binding: %+v, %v", got, err)
				}
			}
		})
	}
}

func TestEditorAccessAndExpiry(t *testing.T) {
	f, p, v := newEditor(t)
	s, ctx := f.svc, t.Context()
	before := f.fake.count()
	for _, actor := range []bool{false, true} {
		wrong := f.req
		if actor {
			wrong.Actor.ID++
		} else {
			wrong.EditorID = "foreign"
		}
		if _, err := s.Session(ctx, wrong, v.ID); !errors.Is(err, ErrSession) || f.fake.count() != before {
			t.Fatalf("foreign request reached target: %v", err)
		}
	}
	narrow := f.req
	narrow.Permissions = narrow.Permissions[:2]
	if _, err := s.Session(ctx, narrow, v.ID); !errors.Is(err, messageprofiles.Denied("templates:preview")) || f.fake.count() != before {
		t.Fatalf("narrow request reached the target: %v", err)
	}
	p.stale = true
	if _, err := s.Session(ctx, f.req, v.ID); !errors.Is(err, messageprofiles.ErrVersionMismatch) || f.fake.count() != before {
		t.Fatalf("source no longer readable: %v", err)
	}
	p.stale = false
	f.seal(t, "12345:different-token")
	if _, err := s.Session(ctx, f.req, v.ID); !errors.Is(err, ErrChanged) {
		t.Fatalf("silent bot change: %v", err)
	}
	f.seal(t, token)
	now := s.Business.(*clock.Manual)
	now.Advance(idleTimeout - time.Nanosecond)
	if got, err := s.Session(ctx, f.req, v.ID); err != nil || got.RemainingSeconds != 1 || got.LastOperation != nil {
		t.Fatalf("just before expiry: %+v, %v", got, err)
	}
	now.Advance(time.Nanosecond)
	before = f.fake.count()
	if _, err := s.Session(ctx, f.req, v.ID); !errors.Is(err, ErrSession) || f.fake.count() != before {
		t.Fatalf("at expiry: %v", err)
	}
}

func TestEditorOutcomeReasons(t *testing.T) {
	for _, tc := range []struct {
		kind   delivery.OutcomeKind
		status int
		reason string
	}{
		{delivery.OutcomeGone, 404, "gone"},
		{delivery.OutcomeThreadLost, 400, "gone"},
		{delivery.OutcomeEditWindowClosed, 400, "edit_window_closed"},
		{delivery.OutcomeRetryAfter, 429, "rate_limited"},
		{delivery.OutcomeTransient, 503, "unavailable"},
		{delivery.OutcomeFatal, 401, "access_denied"},
		{delivery.OutcomeFatal, 400, "refused"},
	} {
		state, reason := classify(delivery.Outcome{Kind: tc.kind, Status: tc.status})
		if state != "failed" || reason != tc.reason {
			t.Errorf("%s: %s/%s", tc.kind, state, reason)
		}
	}
	f, _, _ := newEditor(t)
	w := &work{s: f.svc, op: dbgen.MessageTestOperation{Intent: "update"},
		post: dbgen.MessageTestPost{PublishedAt: f.svc.Business.Now()}}
	w.probe.target.Capabilities.EditMaxAgeSeconds = new(int64(1))
	if w.windowClosed() {
		t.Fatal("new post passed the edit window")
	}
	f.svc.Business.(*clock.Manual).Advance(time.Second)
	if !w.windowClosed() {
		t.Fatal("edit at the limit was allowed")
	}
	for _, channel := range []string{"slack", "telegram", "bridge"} {
		w.b.Destination.Type = channel
		if w.editorClient() == nil {
			t.Errorf("no editor for %s", channel)
		}
	}
}

func TestEditorMattermostPostAccess(t *testing.T) {
	for _, tc := range []struct {
		status       int
		body, reason string
	}{
		{http.StatusNotFound, `{"message":"gone"}`, "gone"},
		{http.StatusForbidden, `{"message":"private"}`, "access_denied"},
		{http.StatusOK, strings.Replace(editorReply, "alerts", "another", 1), "access_denied"},
		{http.StatusOK, strings.Replace(editorReply, "bot-1", "bot-2", 1), "access_denied"},
		{http.StatusOK, strings.Replace(editorReply, "{", `{"root_id":"reply",`, 1), "access_denied"},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method+" "+r.URL.Path != editorGet {
				t.Errorf("unexpected post request: %s %s", r.Method, r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		}))
		c := editorClient(t, "mattermost", server.URL).(*mattermost.Client)
		out := c.CheckEditorRoot(t.Context(), outbound.ClassInteractive, editorPost, "alerts", "bot-1")
		server.Close()
		if state, reason := classify(out); state != "failed" || reason != tc.reason || out.Error != "" {
			t.Errorf("known post %s: %s/%s", tc.body, state, reason)
		}
	}
}

type conflictRow struct{ err error }

func (r conflictRow) Scan(...any) error { return r.err }

func TestEditorPrune(t *testing.T) {
	f, p, v := newEditor(t)
	ctx := t.Context()
	p.conflict = func() error { return &pgconn.PgError{Code: "55P03"} }
	op, err := f.svc.Run(ctx, f.req, v.ID, rootOperation("prune", "create", 0, 0), f.render)
	if err != nil || op.State != "accepted" || p.audits != 1 {
		t.Fatalf("bounded start conflict: %+v, %v", op, err)
	}
	p.op.State = "started"
	for _, want := range []int64{1, 0} {
		n, err := f.svc.Prune(ctx, f.svc.OrgID, v.ExpiresAt, 10)
		if err != nil || n != want || p.audits != 2 || f.writes() != 0 {
			t.Fatalf("pruned %d, audits %d: %v", n, p.audits, err)
		}
	}
}

func telegramEditorFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, "telegram")
	f.fake.answer("getMe", `{"ok":true,"result":{"id":42,"is_bot":true}}`)
	f.fake.answer(`getChat "@ops"`, `{"ok":true,"result":{"id":-1001,"type":"channel","title":"Ops","linked_chat_id":-1002}}`)
	f.fake.answer("getChat -1002", `{"ok":true,"result":{"id":-1002,"type":"supergroup","title":"Talk","linked_chat_id":-1001}}`)
	f.fake.answer("getChatMember -1002 42", `{"ok":true,"result":{"status":"administrator"}}`)
	f.fake.answer("getChatMember -1001 42", telegramEditorRights)
	f.fake.answer("editMessageText -1001", `{"ok":true,"result":{"message_id":987654321,"chat":{"id":-1001}}}`)
	return f
}

const (
	telegramEditorRights = `{"ok":true,"result":{"status":"administrator","can_post_messages":true,"can_edit_messages":true}}`
	telegramPublishOnly  = `{"ok":true,"result":{"status":"administrator","can_post_messages":true}}`
	bridgeEditorPrefix   = `{"protocol_version":"1","bridge":{"name":"b","version":"1"},"messenger":{"name":"chat"},
			"user_lookup":"none","event_delivery":["poll"],`
	bridgeEditorInfo = bridgeEditorPrefix + `"capabilities":{},"limits":{"max_body_length":1000,"edit_max_age_seconds":600}}`
)

func TestEditorPreflight(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
	}{
		{"equivalent", ""},
		{"limit", "target_changed"},
		{"permission", "unsupported"},
		{"window", "edit_window_closed"},
		{"clock", "edit_window_closed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var f *fixture
			message, write := "m1", "PATCH /v1/messages/m1"
			if tc.name == "permission" {
				f = telegramEditorFixture(t)
				message, write = "987654321", "editMessageText -1001"
			} else {
				f = newFixture(t, "bridge")
				f.db.c.BridgeInfo = []byte(bridgeEditorInfo)
				f.fake.answer("GET /v1/info", bridgeEditorInfo)
				f.fake.answer("POST /v1/channels/ops/check", `{"name":"Support"}`)
				f.fake.answer(write, `{"truncated":false}`)
			}
			p := &editorPool{testDB: f.db}
			f.svc.Pool, f.svc.Real, f.svc.ReplicaID = p, clock.Real{}, func() string { return "one" }
			f.setupEditor()
			v := f.open(t)
			p.session.RootGeneration, p.session.RootRevision = 1, 1
			p.post = dbgen.MessageTestPost{ID: 1, Revision: 1, MessageID: message,
				PublishedAt: v.CreatedAt.Add(-241 * time.Second), RemovalState: "pending"}
			switch tc.name {
			case "equivalent", "limit":
				info := bridgeEditorPrefix + `"extension":42, "limits":{"edit_max_age_seconds":600,"max_body_length":1000},
					"capabilities":{"quiet_messages":false}}`
				if tc.name == "limit" {
					info = strings.Replace(info, "1000", "900", 1)
				}
				f.svc.Interactive = editorWait{f.svc.Interactive, func() { f.fake.answer("GET /v1/info", info) }}
			case "permission", "window":
				p.conflict = func() error {
					p.conflict = nil
					if tc.name == "permission" {
						f.fake.answer("getChatMember -1001 42", telegramPublishOnly)
						return pgx.ErrNoRows
					}
					f.fake.answer("GET /v1/info", strings.Replace(bridgeEditorInfo, "600", "300", 1))
					return &pgconn.PgError{Code: "55P03"}
				}
			case "clock":
				p.onStart = func() { f.svc.Business.(*clock.Manual).Advance(299 * time.Second) }
			}
			writes := func() int {
				f.fake.mu.Lock()
				defer f.fake.mu.Unlock()
				n := 0
				for _, c := range f.fake.calls {
					if c == write {
						n++
					}
				}
				return n
			}
			run := func(key string) Operation {
				t.Helper()
				op, err := f.svc.Run(t.Context(), f.req, v.ID, rootOperation(key, "update", 1, 1), f.render)
				if err != nil {
					t.Fatal(err)
				}
				return op
			}
			op := run("check")
			if tc.reason != "" {
				if op.State != "failed" || op.Reason != tc.reason || op.StartedAt != nil || writes() != 0 ||
					p.post.MessageID != message || p.session.RootRevision != 1 || p.audits != 2 {
					t.Fatalf("refusal: %+v, writes=%d", op, writes())
				}
				if tc.name == "clock" {
					return
				}
				f.svc.Interactive = f.path.TestPath
				f.fake.answer("getChatMember -1001 42", telegramEditorRights)
				f.fake.answer("GET /v1/info", bridgeEditorInfo)
				op = run("authorized")
			}
			if op.State != "succeeded" || writes() != 1 || p.post.MessageID != message || p.session.RootRevision != 2 {
				t.Fatalf("single edit: %+v, writes=%d", op, writes())
			}
		})
	}
}

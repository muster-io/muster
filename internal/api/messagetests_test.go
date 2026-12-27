// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/connections"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/messagetests"
)

const (
	targetPath = "/api/v1/message-test-targets/preview"
	targetBody = `{"destination_id":"` + mattermostID + `","editor_id":"draft-1","confirmation":"old"}`
)

type testTargets struct {
	operation                   messagetests.Input
	cleanup                     *messagetests.Cleanup
	cleanupKey, cleanupRevision string
	rendered                    delivery.EditorRoot
	ordinary                    bool
	requests                    []messagetests.Request
	marked, ready               bool
	err                         error
}

func (f *testTargets) Ready(context.Context) bool { return f.ready }

func (f *testTargets) Preview(_ context.Context, r messagetests.Request) (messagetests.Target, error) {
	f.requests = append(f.requests, r)
	return messagetests.Target{DestinationID: r.DestinationID, DestinationName: "Ops", DestinationVersion: 7,
		ConnectionID: "CNAAAAAAAAAAA1", Channel: "mattermost", ChatID: "chan", ChatName: "alerts", TeamID: "team",
		IsTest: f.marked, Confirmation: "new", Capabilities: messagetests.Capabilities{
			Publish: true, Reply: true, EditRoot: true, EditReply: true, DeleteRoot: true, DeleteReply: true}}, f.err
}

func TestMessageTestTargetPermissions(t *testing.T) {
	permissions := []auth.Permission{"destinations:test", "destinations:read", "templates:preview"}
	for _, actor := range []string{"user", "personal token", "service account"} {
		t.Run(actor, func(t *testing.T) {
			x, fd, _ := newDestinationsAPI(t)
			targets := &testTargets{marked: true}
			x.srv.messageTests = targets
			sessions := &destinationMarkSessions{fakeSessions: x.sessions}
			x.srv.sessions = sessions
			headers := []string{"Cookie", "admin-cookie", auth.CSRFHeader, "csrf-admin-cookie"}
			grants := &sessions.permissions
			want := audit.User(1, "SRAAAAAAAAAAAA")
			if actor != "user" {
				token := fullToken
				if actor == "service account" {
					token = serviceToken
				}
				id := x.srv.tokens.(*fakeTokens).idents[token]
				headers, grants, want = bearer(token), &id.Permissions, id.Actor()
			}
			post := func() answer { return x.call(t, http.MethodPost, targetPath, targetBody, headers...) }
			for _, missing := range permissions {
				*grants = slices.DeleteFunc(slices.Clone(permissions), func(p auth.Permission) bool { return p == missing })
				if a := post(); a.status != http.StatusForbidden || len(targets.requests) != 0 || bytes.Contains(a.body, []byte("alerts")) {
					t.Fatalf("without %s: %d %s", missing, a.status, a.body)
				}
			}
			*grants = permissions
			a := post()
			if a.status != http.StatusOK || a.json(t)["confirmation_required"] != false ||
				len(targets.requests) != 1 || len(fd.sources) != 0 {
				t.Fatalf("marked: %d %s", a.status, a.body)
			}
			r := targets.requests[0]
			if r.Actor != want || r.EditorID != "draft-1" || r.DestinationID != mattermostID || r.Confirmation != "old" {
				t.Fatalf("request = %+v", r)
			}
		})
	}
}

func TestMessageTestTargetAPI(t *testing.T) {
	x, _, _ := newDestinationsAPI(t)
	x.srv.tokens.(*fakeTokens).idents[fullToken].Permissions = []auth.Permission{
		"destinations:test", "destinations:read", "templates:preview"}
	post := func(body string) answer { return x.as(t, fullToken, http.MethodPost, targetPath, body) }
	if a := post(targetBody); a.status != http.StatusNotImplemented {
		t.Fatalf("closed: %d %s", a.status, a.body)
	}
	targets := &testTargets{}
	x.srv.messageTests = targets
	x.srv.messageProfiles = &fakeProfiles{}
	if a := x.call(t, http.MethodGet, "/api/v1/me", "", "Cookie", "admin-cookie"); a.status != http.StatusOK ||
		a.json(t)["message_profiles_ready"] != true || a.json(t)["message_tests_ready"] != false {
		t.Fatalf("editor readiness: %d %s", a.status, a.body)
	}
	targets.ready = true
	if a := x.call(t, http.MethodGet, "/api/v1/me", "", "Cookie", "admin-cookie"); a.status != http.StatusOK ||
		a.json(t)["message_profiles_ready"] != true || a.json(t)["message_tests_ready"] != true {
		t.Fatalf("active editor readiness: %d %s", a.status, a.body)
	}
	x.srv.messageProfiles = &fakeProfiles{backfill: true}
	if a := x.call(t, http.MethodGet, "/api/v1/me", "", "Cookie", "admin-cookie"); a.status != http.StatusOK ||
		a.json(t)["message_profiles_ready"] != false || a.json(t)["message_tests_ready"] != false {
		t.Fatalf("profile backfill: %d %s", a.status, a.body)
	}
	x.srv.messageProfiles = &fakeProfiles{}
	if a := post(`{"destination_id":"` + mattermostID + `","editor_id":"x","chat_id":"forged"}`); a.status != http.StatusBadRequest ||
		len(targets.requests) != 0 {
		t.Fatalf("client-selected address: %d %s", a.status, a.body)
	}
	a := post(targetBody)
	body := a.json(t)
	if a.status != http.StatusOK || body["confirmation_required"] != true || body["confirmation"] != "new" ||
		body["destination_etag"] != `"7"` || body["chat_name"] != "alerts" || body["team_id"] != "team" ||
		body["destination_name"] != "Ops" || body["discussion_chat_id"] != nil {
		t.Fatalf("ordinary: %d %s", a.status, a.body)
	}
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{messagetests.ErrChanged, http.StatusConflict, codeTestTargetChanged},
		{messagetests.ErrUnavailable, http.StatusConflict, codeTestTargetUnavailable},
		{destinations.ErrNotFound, http.StatusNotFound, ""},
		{&destinations.FieldError{Pointer: "/destination_id", Code: destinations.CodeUnsupported, Detail: "Webhook."}, http.StatusUnprocessableEntity, ""},
		{messageprofiles.Denied("templates:preview"), http.StatusForbidden, ""},
		{&delivery.LimitedError{RetryAfter: time.Second}, http.StatusServiceUnavailable, ""},
	} {
		targets.err = tc.err
		a := post(targetBody)
		if a.status != tc.status || tc.code != "" && a.code(t) != tc.code || bytes.Contains(a.body, []byte("alerts")) {
			t.Errorf("%v: %d %s", tc.err, a.status, a.body)
		}
	}
}

const (
	editorSessionID   = "MS0000000000AA"
	editorOperationID = "MT0000000000AA"
	editorSessionsURL = "/api/v1/message-test-sessions"
	editorDraft       = `{"channel":"mattermost","document":{"blocks":[{"id":"MB0000000000AA","kind":"heading","settings":{}},{"id":"MB0000000000AB","kind":"buttons","settings":{}}]}}`
)

func (f *testTargets) Open(ctx context.Context, r messagetests.Request, ordinary bool, render messagetests.Render) (messagetests.Session, error) {
	f.ordinary = ordinary
	t, err := f.Preview(ctx, r)
	if err != nil {
		return messagetests.Session{}, err
	}
	_, _, err = render(ctx, r.DestinationID, nil)
	return messagetests.Session{ID: editorSessionID, Target: t, RemainingSeconds: 14400, CleanupRevision: "empty"}, err
}

func (f *testTargets) Session(ctx context.Context, r messagetests.Request, id string) (messagetests.Session, error) {
	t, err := f.Preview(ctx, r)
	t.DestinationID = mattermostID
	last := messagetests.Operation{ID: editorOperationID, SessionID: id, Slot: "root", Intent: "create", State: "started"}
	state := messagetests.Session{ID: id, Target: t, LastOperation: &last, Cleanup: f.cleanup, CleanupRevision: "current"}
	if slot := f.operation.Slot; slot != "" && slot != "root" {
		state.ReplyOperations = []messagetests.Operation{{ID: "MT0000000000AB", SessionID: id, Slot: slot,
			Intent: "update", State: "succeeded", RootGeneration: 3, SlotRevision: 2}}
	}
	return state, err
}

func (f *testTargets) Run(ctx context.Context, r messagetests.Request, session string, in messagetests.Input, render messagetests.Render) (messagetests.Operation, error) {
	draft, _, err := render(ctx, mattermostID, nil)
	if err != nil {
		return messagetests.Operation{}, err
	}
	f.operation, f.rendered = in, draft
	return f.Operation(ctx, r, session, editorOperationID)
}

func (f *testTargets) Operation(_ context.Context, r messagetests.Request, session, operation string) (messagetests.Operation, error) {
	f.requests = append(f.requests, r)
	slot := f.operation.Slot
	if slot == "" {
		slot = "root"
	}
	return messagetests.Operation{ID: operation, SessionID: session, State: "unknown", Reason: "outcome_unknown",
		Slot: slot, Intent: "create", ReplacementAvailable: true, DuplicateRisk: true}, f.err
}

func TestMessageTestSessionsAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	id := x.srv.tokens.(*fakeTokens).idents[fullToken]
	id.Permissions = []auth.Permission{"destinations:test", "destinations:read", "templates:preview"}
	open := `{"destination_id":"` + mattermostID + `","editor_id":"one","confirmation":"proof","acknowledge_ordinary":true,"draft":` + editorDraft + `}`
	const operation = `{"editor_id":"one","operation_key":"first","slot":"root","intent":"create","root_generation":0,"slot_revision":0,"draft":` + editorDraft + `}`
	const session = editorSessionsURL + "/" + editorSessionID
	const operations = session + "/operations"
	post := func(url, body string) answer { return x.as(t, fullToken, http.MethodPost, url, body) }
	get := func(url string) answer { return x.as(t, fullToken, http.MethodGet, url+"?editor_id=one", "") }
	if a := post(editorSessionsURL, open); a.status != http.StatusNotImplemented {
		t.Fatalf("inactive: %d %s", a.status, a.body)
	}
	f, render := &testTargets{}, &budgetProfileRenderer{}
	x.srv.templates, x.srv.messageProfiles, x.srv.organization = render, &fakeProfiles{}, newFakeOrganization()
	x.srv.connections = &fakeConnections{list: []connections.Connection{{ID: 7, Version: 8, PublicID: "CNAAAAAAAAAAA1", Type: connections.TypeMattermost}}}
	x.srv.messageTests = f
	for _, sample := range []string{`"profile_id":"MP0000000000AA"`, `"source":{"alert_group_id":"AGAAAAAAAAAAA1"}`, `"route_id":"RTAAAAAAAAAAA1"`} {
		protected := strings.Replace(open, `"channel"`, sample+`,"channel"`, 1)
		if a := post(editorSessionsURL, protected); a.status != http.StatusForbidden || len(f.requests) != 0 {
			t.Fatalf("source rights: %d %s", a.status, a.body)
		}
	}
	if a := post(editorSessionsURL, open); a.status != http.StatusCreated || a.json(t)["id"] != editorSessionID || a.json(t)["cleanup_revision"] != "empty" ||
		!f.ordinary || f.requests[0].Confirmation != "proof" || f.requests[0].Actor != id.Actor() {
		t.Fatalf("open: %d %s", a.status, a.body)
	}
	a := get(session)
	view := a.json(t)
	last, _ := view["last_operation"].(map[string]any)
	target, _ := view["target"].(map[string]any)
	if a.status != http.StatusOK || target["destination_id"] != mattermostID || last["id"] != editorOperationID ||
		last["session_id"] != editorSessionID || last["slot"] != "root" || last["intent"] != "create" || last["state"] != "started" {
		t.Fatalf("session: %d %s", a.status, a.body)
	}
	for _, invalid := range []string{
		strings.Replace(operation, `"slot_revision":0,`, "", 1),
		strings.Replace(operation, `"root_generation":0,`, "", 1),
		strings.Replace(operation, `"slot":`, `"message_id":"forged","slot":`, 1),
	} {
		if a := post(operations, invalid); a.status != http.StatusBadRequest {
			t.Fatalf("invalid request: %d %s", a.status, a.body)
		}
	}
	for _, tc := range []struct {
		fields, pointer string
		status          int
	}{
		{`"destination_id":"DS0000000000ZZ"`, "/draft/destination_id", 422},
		{`"source":{"example":"single_alert"},"simulation":{"resolved_indices":[],"resolved_count":0}`, "/draft/simulation/resolved_indices", 422},
		{`"source":{"example":"single_alert"},"simulation":{"started_at":"2026-02-30T03:00:00Z"}`, "/draft/simulation/started_at", 400},
		{strings.Replace(simulationJSON, "2026-10-12T03:00:00Z", "2026-02-30T03:00:00Z", 1), "/draft/source/alertmanager/alerts/0/startsAt", 400},
	} {
		for url, body := range map[string]string{editorSessionsURL: open, operations: operation} {
			invalid := strings.Replace(body, `"channel"`, tc.fields+`,"channel"`, 1)
			if a := post(url, invalid); a.status != tc.status || !strings.Contains(string(a.body), `"pointer":"`+tc.pointer+`"`) ||
				f.operation.Key != "" || len(fd.sources) != 0 {
				t.Fatalf("%s: want %d at %s, got %d %s", url, tc.status, tc.pointer, a.status, a.body)
			}
		}
	}
	if a := post(operations, operation); a.status != http.StatusOK || a.json(t)["reason"] != "outcome_unknown" ||
		a.json(t)["duplicate_risk"] != true || a.json(t)["replacement_available"] != true || f.operation.Key != "first" {
		t.Fatalf("operation: %d %s", a.status, a.body)
	}
	first := f.operation
	replace := strings.Replace(operation, `"intent":"create"`, `"intent":"replace","replaces_operation_id":"`+editorOperationID+`","acknowledge_duplicate":true`, 1)
	if a := post(operations, strings.Replace(replace, "first", "second", 1)); a.status != http.StatusOK ||
		first.RequestDigest == f.operation.RequestDigest || first.ContentDigest != f.operation.ContentDigest ||
		f.operation.Replaces != editorOperationID || !f.operation.Acknowledged {
		t.Fatalf("replacement: %d %s", a.status, a.body)
	}
	if a := get(operations + "/" + editorOperationID); a.status != http.StatusOK || a.json(t)["session_id"] != editorSessionID ||
		len(render.profiles) != 3 || len(fd.sources) != 0 {
		t.Fatalf("recorded operation: %d %s", a.status, a.body)
	}
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{messagetests.ErrClosed, 501, ""},
		{messagetests.ErrSession, 404, ""},
		{messagetests.ErrConfirmation, 409, "message_test_confirmation_required"},
		{messagetests.ErrKeyConflict, 409, "message_test_key_conflict"},
		{messagetests.ErrSlotConflict, 409, "message_test_slot_conflict"},
	} {
		f.err = tc.err
		if a := get(session); a.status != tc.status || tc.code != "" && a.code(t) != tc.code {
			t.Errorf("session error %v: %d %s", tc.err, a.status, a.body)
		}
		if errors.Is(tc.err, messagetests.ErrSession) {
			if a := get(operations + "/" + editorOperationID); a.status != http.StatusNotFound {
				t.Errorf("expired session returned an operation: %d %s", a.status, a.body)
			}
		}
	}
	id.Permissions = []auth.Permission{"destinations:test", "templates:preview"}
	if a := get(session); a.status != http.StatusForbidden {
		t.Fatalf("continuation without read: %d", a.status)
	}
}

func TestMessageTestReplyAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	id := x.srv.tokens.(*fakeTokens).idents[fullToken]
	id.Permissions = []auth.Permission{"destinations:test", "destinations:read", "templates:preview"}
	targets, render := &testTargets{}, &simulationRenderer{}
	x.srv.templates, x.srv.messageProfiles, x.srv.organization = render, &fakeProfiles{}, newFakeOrganization()
	x.srv.connections = &fakeConnections{list: []connections.Connection{{ID: 7, Version: 8, PublicID: "CNAAAAAAAAAAA1", Type: connections.TypeMattermost}}}
	x.srv.messageTests = targets
	const (
		session    = editorSessionsURL + "/" + editorSessionID
		operations = session + "/operations"
		params     = `{"editor_id":"one","operation_key":"thread","slot":"reminder","intent":"update","root_generation":3,"slot_revision":1,"draft":`
		event      = `"simulation":{"event":"reminder"}`
	)
	send := func(fields string) answer {
		return x.as(t, fullToken, http.MethodPost, operations,
			params+strings.Replace(editorDraft, `"channel"`, fields+`,"channel"`, 1)+"}")
	}
	for _, tc := range []struct {
		fields, pointer string
		status          int
	}{
		{event, "/draft/source", 422},
		{simulationJSON, "/draft/simulation/event", 422},
		{simulationJSON + `,"simulation":{}`, "/draft/simulation/event", 422},
		{simulationJSON + `,"simulation":{"event":"resolved"}`, "/draft/simulation/event", 422},
		{simulationJSON + `,"event":"reminder",` + event, "/draft/event", 422},
		{simulationJSON + `,"simulation":{"event":"reminder","resolved_count":0,"resolved_indices":[]}`, "/draft/simulation/resolved_indices", 422},
		{strings.Replace(simulationJSON, "2026-10-12", "2026-02-30", 1) + "," + event, "/draft/source/alertmanager/alerts/0/startsAt", 400},
		{strings.Replace(simulationJSON, `"pod"`, `" "`, 1) + "," + event, "/draft/source/alertmanager/alerts/0/labels/ ", 422},
	} {
		if a := send(tc.fields); a.status != tc.status || !strings.Contains(string(a.body), `"pointer":"`+tc.pointer+`"`) {
			t.Fatalf("want %d at %s, got %d %s", tc.status, tc.pointer, a.status, a.body)
		}
	}
	if a := send(`"source":{"alert_group_id":"AGAAAAAAAAAAA1"},` + event); a.status != http.StatusForbidden ||
		len(render.profiles) != 0 || targets.operation.Key != "" || len(targets.requests) != 0 || len(fd.sources) != 0 {
		t.Fatalf("invalid selection reached the editor: %d %s", a.status, a.body)
	}

	fields := simulationJSON + "," + event
	x.srv.templates = &budgetProfileRenderer{} // A root without a matching rendered reply.
	if a := send(fields); a.status != http.StatusUnprocessableEntity || !strings.Contains(string(a.body), `"pointer":"/draft/simulation/event"`) ||
		targets.operation.Key != "" {
		t.Fatalf("missing reply accepted: %d %s", a.status, a.body)
	}
	x.srv.templates = &editorReplyRenderer{}
	if a := send(fields); a.status != http.StatusUnprocessableEntity || !strings.Contains(string(a.body), `"pointer":"/draft"`) ||
		targets.operation.Key != "" {
		t.Fatalf("oversize reply accepted: %d %s", a.status, a.body)
	}
	x.srv.templates = render
	a := send(fields)
	if a.status != http.StatusOK || a.json(t)["slot"] != "reminder" || targets.operation.Slot != "reminder" ||
		targets.operation.Generation != 3 || targets.operation.Revision != 1 || targets.rendered.Message.Kind != messages.KindReply ||
		len(targets.rendered.Message.Blocks) == 0 || targets.rendered.Message.Blocks[0].Source != "reminder" ||
		len(render.profiles) != 1 || render.profiles[0].Test || render.profiles[0].Simulation.Event != "reminder" ||
		strings.Contains(string(a.body), "never-show") || len(fd.sources) != 0 {
		t.Fatalf("selected reply: %d %s, operation %+v", a.status, a.body, targets.operation)
	}
	get := func(url string) answer { return x.as(t, fullToken, http.MethodGet, url+"?editor_id=one", "") }
	a = get(session)
	view := a.json(t)
	last, _ := view["last_operation"].(map[string]any)
	replies, _ := view["reply_operations"].([]any)
	if a.status != http.StatusOK || last["slot"] != "root" || len(replies) != 1 {
		t.Fatalf("read session: %d %s", a.status, a.body)
	}
	reply, _ := replies[0].(map[string]any)
	if reply["slot"] != "reminder" || reply["slot_revision"] != float64(2) || reply["root_generation"] != float64(3) {
		t.Fatalf("reply slot: %v", reply)
	}
	if a := get(operations + "/" + editorOperationID); a.status != http.StatusOK || a.json(t)["slot"] != "reminder" {
		t.Fatalf("read reply: %d %s", a.status, a.body)
	}
	for cause, code := range map[error]string{
		messagetests.ErrRootRequired:      "message_test_root_required",
		messagetests.ErrThreadUnavailable: "message_test_thread_unavailable",
		messagetests.ErrSlotConflict:      "message_test_slot_conflict",
	} {
		targets.err = cause
		if a := send(fields); a.status != http.StatusConflict || a.code(t) != code || strings.Contains(string(a.body), "never-show") {
			t.Fatalf("want %s: %d %s", code, a.status, a.body)
		}
	}
}

func (f *testTargets) Cleanup(_ context.Context, r messagetests.Request, session, key, revision string) (messagetests.Cleanup, error) {
	f.requests = append(f.requests, r)
	f.cleanupKey, f.cleanupRevision = key, revision
	f.cleanup = &messagetests.Cleanup{SessionID: session, RemainingCount: 1, UnlocatedCount: 2, Items: []messagetests.Removal{
		{Slot: "reminder", State: "removed", RootGeneration: 1, SlotRevision: 2},
		{Slot: "root", State: "unknown", RootGeneration: 2, SlotRevision: 1, DiscussionCopy: true, Current: true},
	}}
	return *f.cleanup, f.err
}

func TestMessageTestCleanupAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	id := x.srv.tokens.(*fakeTokens).idents[fullToken]
	grants := []auth.Permission{"destinations:test", "destinations:read", "templates:preview"}
	id.Permissions = grants
	const session = editorSessionsURL + "/" + editorSessionID
	const body = `{"editor_id":"one","operation_key":"cleanup_1","cleanup_revision":"current"}`
	post := func(in string) answer { return x.as(t, fullToken, http.MethodPost, session+"/cleanup", in) }
	if a := post(body); a.status != http.StatusNotImplemented {
		t.Fatalf("missing service: %d %s", a.status, a.body)
	}
	f := &testTargets{}
	x.srv.messageTests = f
	for _, invalid := range []string{
		`{"editor_id":"one","operation_key":"cleanup_1"}`,
		`{"editor_id":"one","cleanup_revision":"current"}`,
		`{"operation_key":"cleanup_1","cleanup_revision":"current"}`,
		strings.Replace(body, "current", "", 1),
		strings.Replace(body, "current", "bad/revision", 1),
		strings.Replace(body, "cleanup_1", "bad/key", 1),
		strings.Replace(body, "}", `,"message_id":"foreign"}`, 1),
		strings.Replace(body, "}", `,"slot":"root"}`, 1),
	} {
		if a := post(invalid); a.status != http.StatusBadRequest || len(f.requests) != 0 {
			t.Fatalf("invalid cleanup: %d %s", a.status, a.body)
		}
	}
	for _, permission := range grants {
		id.Permissions = slices.DeleteFunc(slices.Clone(grants), func(p auth.Permission) bool { return p == permission })
		if a := post(body); a.status != http.StatusForbidden || len(f.requests) != 0 {
			t.Fatalf("cleanup without %s: %d %s", permission, a.status, a.body)
		}
	}
	id.Permissions = grants
	a := post(body)
	data := a.json(t)
	if a.status != http.StatusOK || len(f.requests) != 1 || f.requests[0].Actor != id.Actor() ||
		f.requests[0].EditorID != "one" || f.cleanupKey != "cleanup_1" || f.cleanupRevision != "current" || data["session_id"] != editorSessionID ||
		data["remaining_count"] != float64(1) || data["unlocated_count"] != float64(2) || len(fd.sources) != 0 ||
		bytes.Contains(a.body, []byte("operation_key")) || bytes.Contains(a.body, []byte("message_id")) {
		t.Fatalf("cleanup: %d %s", a.status, a.body)
	}
	items := data["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["slot_revision"] != float64(2) ||
		items[1].(map[string]any)["discussion_copy"] != true || items[1].(map[string]any)["state"] != "unknown" {
		t.Fatalf("addresses %v", items)
	}
	read := x.as(t, fullToken, http.MethodGet, session+"?editor_id=one", "")
	if read.status != http.StatusOK || read.json(t)["cleanup_revision"] != "current" || !reflect.DeepEqual(data, read.json(t)["cleanup"]) {
		t.Fatalf("different cleanup on GET: %d %s", read.status, read.body)
	}
	for _, tc := range []struct {
		err    error
		status int
	}{
		{messagetests.ErrClosed, 501}, {messagetests.ErrSession, 404}, {messagetests.ErrChanged, 409},
		{messagetests.ErrSlotConflict, 409}, {messagetests.ErrKeyConflict, 409},
		{messageprofiles.ErrVersionMismatch, 412}, {messageprofiles.Denied("alerts:read"), 403},
	} {
		f.err = tc.err
		if a := post(body); a.status != tc.status || bytes.Contains(a.body, []byte("remaining_count")) {
			t.Fatalf("%v: %d %s", tc.err, a.status, a.body)
		}
	}
	if v := targetView(messagetests.Target{Channel: "telegram"}); v.Capabilities.DeleteDiscussionCopy == nil || *v.Capabilities.DeleteDiscussionCopy {
		t.Fatal("missing explicit Telegram copy right")
	}
	if v := targetView(messagetests.Target{Channel: "slack"}); v.Capabilities.DeleteDiscussionCopy != nil {
		t.Fatal("copy rights on Slack")
	}
}

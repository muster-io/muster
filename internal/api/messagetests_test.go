// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"bytes"
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messagetests"
)

const (
	targetPath = "/api/v1/message-test-targets/preview"
	targetBody = `{"destination_id":"` + mattermostID + `","editor_id":"draft-1","confirmation":"old"}`
)

type testTargets struct {
	requests []messagetests.Request
	marked   bool
	err      error
}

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

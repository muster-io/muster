// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
)

// fakeAuditLog stands for the reader of internal/audit.
type fakeAuditLog struct {
	filter audit.Filter
	page   audit.Page
	err    error
}

func (f *fakeAuditLog) List(_ context.Context, fl audit.Filter) (audit.Page, error) {
	f.filter = fl
	return f.page, f.err
}

const auditorCookie = "auditor-cookie"

// newAuditAPI adds a session whose Role holds audit-log:read, as an Admin's does.
func newAuditAPI(t *testing.T) (*testAPI, *fakeAuditLog) {
	t.Helper()
	x := newTestAPI(t)
	roles["auditor"] = []auth.Permission{"audit-log:read"}
	t.Cleanup(func() { delete(roles, "auditor") })
	auditor := user(9, "SRDDDDDDDDDDDD", "auditor", "auditor")
	x.users.users[9] = auditor
	x.sessions.sessions[auditorCookie] = session(9, auditor, auth.StateActive)
	x.sessions.cookies[9] = auditorCookie
	fl := &fakeAuditLog{}
	x.srv.auditLog = fl
	return x, fl
}

// TestListAuditLog is C-03.FR-14 and FR-15 at the API: the filters reach the reader, entries carry the actor with its
// current name, the token, the resource, the diff with Secrets only marked and the details; next_cursor reads back as
// the position after the last entry.
func TestListAuditLog(t *testing.T) {
	x, fl := newAuditAPI(t)
	at := t0.Add(90 * time.Second)
	fl.page = audit.Page{Entries: []audit.Listed{
		{
			PublicID: "AE0000000000AA", At: at, Transport: audit.TransportUI, Action: "user.deleted",
			Actor:        audit.ListedActor{Kind: audit.ActorUser, PublicID: "SRAAAAAAAAAAAA", Name: "deleted-user-SRAAAAAAAAAAAA"},
			ResourceType: "user", ResourceID: "SRBBBBBBBBBBBB", ResourceName: "bob", TokenPublicID: "PT0000000000AA",
			TokenName: "laptop",
			Diff: []audit.Change{{Pointer: "/status", Before: "active", After: "deleted"},
				{Pointer: "/password", SecretChanged: true, Before: "never shown"}},
			Details: map[string]any{"sessions_ended": 2.0},
		},
		{
			PublicID: "AE0000000000AB", At: t0, Transport: audit.TransportSystem, Action: "user.created",
			Actor: audit.ListedActor{Kind: audit.ActorBootstrap, Name: audit.BootstrapName}, Diff: []audit.Change{},
			Details: map[string]any{},
		},
	}, Next: &audit.Cursor{At: t0, ID: 42}}
	q := url.Values{"from": {"2026-10-05T00:00:00Z"}, "to": {"2026-10-06T00:00:00Z"}, "actor": {"SRAAAAAAAAAAAA"},
		"action": {"user.deleted"}, "resource_type": {"user"}, "resource_id": {"SRBBBBBBBBBBBB"}, "limit": {"2"}}
	a := x.call(t, http.MethodGet, "/api/v1/audit-log?"+q.Encode(), "", "Cookie", auditorCookie)
	if a.status != http.StatusOK {
		t.Fatalf("= %d %s", a.status, a.body)
	}
	f := fl.filter
	if !f.From.Equal(time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC)) || !f.To.Equal(time.Date(2026, 10, 6, 0, 0, 0, 0,
		time.UTC)) || f.Actor != "SRAAAAAAAAAAAA" || f.Action != "user.deleted" || f.ResourceType != "user" ||
		f.ResourceID != "SRBBBBBBBBBBBB" || f.Limit != 2 || f.After != nil {
		t.Errorf("filter = %+v", f)
	}
	var body struct {
		Items []struct {
			ID     string `json:"id"`
			At     string `json:"at"`
			Action string `json:"action"`
			Actor  struct {
				Kind string  `json:"kind"`
				ID   *string `json:"id"`
				Name string  `json:"name"`
			} `json:"actor"`
			TokenID      *string           `json:"token_id"`
			TokenName    *string           `json:"token_name"`
			ResourceID   *string           `json:"resource_id"`
			ResourceType *string           `json:"resource_type"`
			Diff         []json.RawMessage `json:"diff"`
			Details      map[string]any    `json:"details"`
		} `json:"items"`
		NextCursor *string `json:"next_cursor"`
	}
	if err := json.Unmarshal(a.body, &body); err != nil {
		t.Fatal(err)
	}
	first, second := body.Items[0], body.Items[1]
	if first.At != "2026-10-05T12:01:30Z" || first.Actor.Name != "deleted-user-SRAAAAAAAAAAAA" ||
		*first.Actor.ID != "SRAAAAAAAAAAAA" || *first.TokenID != "PT0000000000AA" || *first.TokenName != "laptop" ||
		*first.ResourceID != "SRBBBBBBBBBBBB" || first.Details["sessions_ended"] != 2.0 ||
		string(first.Diff[1]) != `{"pointer":"/password","secret_changed":true}` {
		t.Errorf("first = %+v, diff %s", first, first.Diff)
	}
	if second.Actor.Kind != "bootstrap" || second.Actor.Name != "bootstrap" || second.Actor.ID != nil ||
		second.TokenID != nil || second.ResourceType != nil || len(second.Diff) != 0 {
		t.Errorf("second = %+v", second)
	}
	if body.NextCursor == nil {
		t.Fatal("no next_cursor")
	}
	fl.page = audit.Page{Entries: []audit.Listed{}}
	a = x.call(t, http.MethodGet, "/api/v1/audit-log?cursor="+*body.NextCursor, "", "Cookie", auditorCookie)
	if a.status != http.StatusOK || fl.filter.After == nil || *fl.filter.After != (audit.Cursor{At: t0, ID: 42}) ||
		fl.filter.Limit != 50 || fl.filter.From != nil || a.json(t)["next_cursor"] != nil {
		t.Errorf("second page = %d %s, filter %+v", a.status, a.body, fl.filter)
	}
	if a = x.call(t, http.MethodGet, "/api/v1/audit-log?cursor="+encodeCursor(usersCursor, userKey{}), "", "Cookie",
		auditorCookie); a.status != http.StatusBadRequest {
		t.Errorf("a cursor of the users list = %d", a.status)
	}
	if a = x.call(t, http.MethodGet, "/api/v1/audit-log?from=yesterday", "", "Cookie", auditorCookie); a.status != http.StatusBadRequest {
		t.Errorf("a malformed from = %d", a.status)
	}
	if a = x.call(t, http.MethodGet, "/api/v1/audit-log", "", "Cookie", adminCookie); a.status != http.StatusForbidden {
		t.Errorf("without audit-log:read = %d", a.status)
	}
	fl.err = errors.New("boom")
	if a = x.call(t, http.MethodGet, "/api/v1/audit-log", "", "Cookie", auditorCookie); a.status != http.StatusInternalServerError {
		t.Errorf("a failed list = %d", a.status)
	}
}

// TestMessageProfileAuditAccess reads the same immutable page with narrowed
// personal and Service account tokens, then with both rights. A legacy
// Organization change in the same transaction stays visible throughout.
func TestMessageProfileAuditAccess(t *testing.T) {
	const path = "/api/v1/audit-log"
	for _, token := range []string{fullToken, serviceToken} {
		x, tokens, _, _ := newTokensAPI(t)
		reader := &fakeAuditLog{page: audit.Page{Next: &audit.Cursor{At: t0, ID: 45}, Entries: []audit.Listed{
			{PublicID: "AE0000000000AA", At: t0, Actor: audit.ListedActor{Kind: audit.ActorUser, PublicID: "SRAAAAAAAAAAAA", Name: "Author"}, Transport: audit.TransportAPI, Action: "message_profile.updated",
				ResourceType: "message_profile", ResourceID: compactID, ResourceName: "Hidden profile",
				Diff:    []audit.Change{{Pointer: "/document", Before: "old template", After: "new template"}, {Pointer: "/managed_by", After: "terraform"}},
				Details: map[string]any{"source": "hidden source"}},
			{PublicID: "AE0000000000AB", At: t0, Actor: audit.ListedActor{Kind: audit.ActorUser, PublicID: "SRAAAAAAAAAAAA", Name: "Author"}, Transport: audit.TransportAPI, Action: "organization.updated",
				ResourceType: "organization", ResourceID: "RG0000000000AA", ResourceName: "Visible",
				Diff: []audit.Change{{Pointer: "/name", Before: "Old org", After: "New org"},
					{Pointer: "/default_message_profile_id", After: compactID}, {Pointer: "/message_status_styles/firing/emoji", After: "👋"},
					{Pointer: "/message_label_exclusions", After: []string{"private*"}}, {Pointer: "/managed_by", After: "visible-manager"}},
				Details: map[string]any{"message_status_styles": "hidden palette", "count": 1}},
			{PublicID: "AE0000000000AC", At: t0, Actor: audit.ListedActor{Kind: audit.ActorUser, PublicID: "SRAAAAAAAAAAAA", Name: "Author"}, Transport: audit.TransportAPI, Action: "route.updated",
				ResourceType: "route", ResourceID: routeID, ResourceName: "Payments",
				Diff:    []audit.Change{{Pointer: "/message_profile", After: compactID}, {Pointer: "/message_profile/route_override", After: "hidden Route template"}, {Pointer: "/message_labels", After: []string{"cluster"}}},
				Details: map[string]any{"message_profile": "hidden reference", "count": 1}},
		}}}
		x.srv.auditLog = reader
		id := tokens.idents[token]
		id.Permissions = []auth.Permission{"audit-log:read"}
		get := func(q string) answer { return x.as(t, token, http.MethodGet, path+q, "") }
		a := get("")
		if a.status != http.StatusOK || a.json(t)["next_cursor"] == nil {
			t.Fatalf("narrow token: %d %s", a.status, a.body)
		}
		items := a.json(t)["items"].([]any)
		route := items[2].(map[string]any)
		if len(route["diff"].([]any)) != 1 || !strings.Contains(string(a.body), "/message_labels") || len(route["details"].(map[string]any)) != 1 {
			t.Fatalf("Route audit: %s", a.body)
		}
		profile, org := items[0].(map[string]any), items[1].(map[string]any)
		if profile["resource_id"] != nil || profile["resource_name"] != nil || len(profile["diff"].([]any)) != 0 ||
			len(profile["details"].(map[string]any)) != 0 || profile["action"] != "message_profile.updated" ||
			len(org["diff"].([]any)) != 2 || org["resource_name"] != "Visible" || org["details"].(map[string]any)["count"] != float64(1) {
			t.Fatalf("wrong audit projection: %s", a.body)
		}
		for _, s := range []string{compactID, "hidden Route template", "hidden reference", "Hidden profile", "old template", "new template", "terraform", "hidden source", "👋", "private*", "hidden palette"} {
			if strings.Contains(string(a.body), s) {
				t.Fatalf("audit exposed %q", s)
			}
		}
		for _, value := range []string{compactID, strings.ToLower(compactID), "MP0000000000ZZ"} {
			a = get("?resource_id=" + value)
			if a.status != http.StatusOK || len(a.json(t)["items"].([]any)) != 0 || a.json(t)["next_cursor"] != nil {
				t.Fatalf("ID filter: %d %s", a.status, a.body)
			}
		}
		id.Permissions = append(id.Permissions, "message-profiles:read")
		a = get("?resource_id=" + compactID)
		if a.status != http.StatusOK || reader.filter.ResourceID != compactID {
			t.Fatalf("combined token: %d %s", a.status, a.body)
		}
		for _, s := range []string{compactID, "hidden Route template", "hidden reference", "Hidden profile", "old template", "new template", "terraform", "hidden source", "👋", "private*", "hidden palette", "visible-manager", "Old org", "New org"} {
			if !strings.Contains(string(a.body), s) {
				t.Fatalf("full audit lost %q: %s", s, a.body)
			}
		}
		id.Permissions = []auth.Permission{"message-profiles:read"}
		if a = get(""); a.status != http.StatusForbidden {
			t.Fatalf("profile read only: %d", a.status)
		}
	}
}

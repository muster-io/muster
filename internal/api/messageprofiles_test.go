// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/messageprofiles"
)

const (
	profilesURL = "/api/v1/message-profiles"
	compactID   = "MP0000000000AA"
)

type fakeProfiles struct {
	page         messageprofiles.Page
	profile      messageprofiles.Profile
	after        int64
	limit, reads int
}

func (f *fakeProfiles) List(_ context.Context, after int64, limit int) (messageprofiles.Page, error) {
	f.reads++
	f.after, f.limit = after, limit
	return f.page, nil
}

func (f *fakeProfiles) Get(_ context.Context, id string) (messageprofiles.Profile, error) {
	f.reads++
	if id != f.profile.PublicID {
		return messageprofiles.Profile{}, messageprofiles.ErrNotFound
	}
	return f.profile, nil
}

func TestMessageProfileReads(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	for _, token := range []string{fullToken, serviceToken} {
		tokens.idents[token].Permissions = []auth.Permission{"message-profiles:read"}
	}
	summary := messageprofiles.Summary{PublicID: compactID, Name: "Compact", SystemKey: messageprofiles.Compact,
		CreatedAt: t0, Version: 3}
	style := messageprofiles.StatusStyle{Emoji: "🟢", Color: "#388e3c"}
	f := &fakeProfiles{page: messageprofiles.Page{
		Items: []messageprofiles.Summary{summary}, DefaultID: compactID, LabelExclusions: []string{}, Next: 8,
		Styles: messageprofiles.Styles{Firing: style, Acknowledged: style, Snoozed: style, Resolved: style, Storm: style},
	}, profile: messageprofiles.Profile{Summary: summary, FormatVersion: 1, ContentRevision: 2,
		Document: messageprofiles.Document{Blocks: []messageprofiles.Block{{
			ID: "MB0000000000AB", Kind: "heading", Settings: map[string]any{"show_number": true},
		}}},
	}}
	x.srv.messageProfiles = f
	a := x.as(t, fullToken, http.MethodGet, profilesURL+"?limit=1", "")
	page := a.json(t)
	if a.status != http.StatusOK || f.limit != 1 || f.after != 0 || page["default_message_profile_id"] != compactID ||
		page["next_cursor"] == nil || strings.Contains(string(a.body), "document") {
		t.Fatalf("list: %d %s", a.status, a.body)
	}
	f.page.Next = 0
	f.page.Items = nil
	a = x.as(t, serviceToken, http.MethodGet, profilesURL+"?cursor="+page["next_cursor"].(string), "")
	if a.status != http.StatusOK || f.after != 8 || f.limit != 50 || a.json(t)["next_cursor"] != nil ||
		!strings.Contains(string(a.body), `"items":[]`) {
		t.Fatalf("last page: %d %s", a.status, a.body)
	}
	a = x.as(t, serviceToken, http.MethodGet, profilesURL+"/"+compactID, "")
	profile := a.json(t)
	if a.status != http.StatusOK || a.header.Get("ETag") != `"3"` || profile["etag"] != a.header.Get("ETag") ||
		profile["content_revision"] != float64(2) || profile["system_key"] != "compact" ||
		!strings.Contains(string(a.body), `"show_number":true`) {
		t.Fatalf("get: %d %s", a.status, a.body)
	}
	a = x.as(t, fullToken, http.MethodGet, profilesURL+"/MP0000000000BB", "")
	if a.status != http.StatusNotFound || strings.Contains(string(a.body), "owning_team_id") ||
		strings.Contains(string(a.body), "document") || a.header.Get("ETag") != "" {
		t.Fatalf("foreign profile: %d %s", a.status, a.body)
	}
	for _, cursor := range []string{"!", encodeCursor("link-rules", idKey{ID: 3}), encodeCursor(messageProfilesCursor, idKey{})} {
		a = x.as(t, fullToken, http.MethodGet, profilesURL+"?cursor="+cursor, "")
		if a.status != http.StatusBadRequest || !strings.Contains(string(a.body), "invalid_cursor") {
			t.Errorf("bad cursor: %d %s", a.status, a.body)
		}
	}
	if f.reads != 4 {
		t.Errorf("%d reads, want four", f.reads)
	}
}

func TestMessageProfilePermissionAndActivation(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	f := &fakeProfiles{}
	tokens.idents[fullToken].Permissions = []auth.Permission{"message-profiles:read"}
	for _, path := range []string{profilesURL, profilesURL + "/" + compactID} {
		x.srv.messageProfiles = nil
		if a := x.as(t, fullToken, http.MethodGet, path, ""); a.status != http.StatusNotImplemented {
			t.Errorf("before activation: %d %s", a.status, a.body)
		}
		x.srv.messageProfiles = f
		if a := x.call(t, http.MethodGet, path, ""); a.status != http.StatusUnauthorized {
			t.Errorf("missing credentials: %d %s", a.status, a.body)
		}
		for _, token := range []string{readOnlyToken, serviceToken} {
			tokens.idents[token].Permissions = []auth.Permission{"organization:read", "message-profiles:write"}
			a := x.as(t, token, http.MethodGet, path, "")
			if a.status != http.StatusForbidden || !strings.Contains(string(a.body), "message-profiles:read") {
				t.Errorf("without profile read access: %d %s", a.status, a.body)
			}
		}
	}
	if f.reads != 0 {
		t.Errorf("unauthorized requests reached the catalogue %d times", f.reads)
	}
	for _, path := range []string{"/api/v1/organization/keyring", "/api/v1/organization/outbound-policy"} {
		if a := x.as(t, fullToken, http.MethodGet, path, ""); a.status != http.StatusForbidden {
			t.Errorf("profile reader got %d on %s", a.status, path)
		}
	}
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"
	"strings"
	"time"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/publicid"
	"github.com/muster-io/muster/internal/routing"
)

// auditCursor names the cursors of listAuditLog.
const auditCursor = "audit-log"

// auditKey is the sort key of a listAuditLog cursor.
type auditKey struct {
	At time.Time `json:"t"`
	ID int64     `json:"i"`
}

// ListAuditLog is listAuditLog: entries newest first, by cursor, filtered by time range, actor, action and resource
// (C-03.FR-15). Without from and to there is no time limit.
func (s *Server) ListAuditLog(ctx context.Context, req gen.ListAuditLogRequestObject) (gen.ListAuditLogResponseObject,
	error) {
	p := req.Params
	f := audit.Filter{From: p.From, To: p.To, Limit: pageSize(p.Limit)}
	for _, v := range []struct {
		dst *string
		src *string
	}{{&f.Actor, p.Actor}, {&f.Action, p.Action}, {&f.ResourceType, p.ResourceType}, {&f.ResourceID, p.ResourceId}} {
		if v.src != nil {
			*v.dst = *v.src
		}
	}
	var key auditKey
	if ok, err := decodeCursor(p.Cursor, auditCursor, &key); err != nil {
		return nil, err
	} else if ok {
		f.After = &audit.Cursor{At: key.At, ID: key.ID}
	}
	id, err := identity(ctx)
	if err != nil {
		return nil, err
	}
	canReadProfiles := id.Can(auth.Permission(gen.MessageProfilesRead))
	if !canReadProfiles {
		// A filter on a hidden identifier must not confirm its existence.
		if _, err := publicid.Parse(publicid.MessageProfile, f.ResourceID); err == nil {
			empty := gen.AuditEntryList{Items: []gen.AuditEntry{}}
			empty.NextCursor.SetNull()
			return gen.ListAuditLog200JSONResponse(empty), nil
		}
	}
	page, err := s.auditLog.List(ctx, f)
	if err != nil {
		return nil, err
	}
	out := gen.AuditEntryList{Items: make([]gen.AuditEntry, 0, len(page.Entries))}
	for _, e := range page.Entries {
		out.Items = append(out.Items, auditEntryOf(e, canReadProfiles))
	}
	if page.Next != nil {
		out.NextCursor.Set(encodeCursor(auditCursor, auditKey{At: page.Next.At, ID: page.Next.ID}))
	} else {
		out.NextCursor.SetNull()
	}
	return gen.ListAuditLog200JSONResponse(out), nil
}

// Filter the representation only. Keep the append-only entry, pagination and
// other configuration changes in the same transaction available to auditors.
func auditEntryOf(e audit.Listed, canReadProfiles bool) gen.AuditEntry {
	if !canReadProfiles && e.ResourceType == messageprofiles.ResourceType {
		e.ResourceID, e.ResourceName = "", ""
		e.Diff, e.Details = nil, map[string]any{}
	}
	hideSettings := !canReadProfiles && (e.ResourceType == organization.ResourceType || e.ResourceType == routing.ResourceRoute)
	out := gen.AuditEntry{
		Id: e.PublicID, At: e.At.UTC(), Action: e.Action, Transport: gen.Transport(e.Transport),
		Actor: gen.AuditActor{Kind: gen.AuditActorKind(e.Actor.Kind), Name: e.Actor.Name},
	}
	setNullable(&out.Actor.Id, e.Actor.PublicID)
	setNullable(&out.TokenId, e.TokenPublicID)
	setNullable(&out.TokenName, e.TokenName)
	setNullable(&out.ResourceType, e.ResourceType)
	setNullable(&out.ResourceId, e.ResourceID)
	setNullable(&out.ResourceName, e.ResourceName)
	diff := make([]gen.AuditDiffEntry, 0, len(e.Diff))
	for _, c := range e.Diff {
		if hideSettings && presentationSetting(c.Pointer) {
			continue
		}
		d := gen.AuditDiffEntry{Pointer: c.Pointer, Before: c.Before, After: c.After}
		if c.SecretChanged {
			changed := true
			d.SecretChanged, d.Before, d.After = &changed, nil, nil
		}
		diff = append(diff, d)
	}
	out.Diff = &diff
	details := e.Details
	if hideSettings && len(details) > 0 {
		details = make(map[string]any)
		for key, value := range e.Details {
			if !presentationSetting(key) {
				details[key] = value
			}
		}
	}
	out.Details = &details
	return out
}

func presentationSetting(pointer string) bool {
	field, _, _ := strings.Cut(strings.TrimPrefix(pointer, "/"), "/")
	switch field {
	case "message_profile", "default_message_profile_id", "message_status_styles", "message_label_exclusions":
		return true
	default:
		return false
	}
}

// setNullable sets n to v, or to null when v is empty.
func setNullable[T ~string](n interface {
	Set(T)
	SetNull()
}, v string) {
	if v == "" {
		n.SetNull()
		return
	}
	n.Set(T(v))
}

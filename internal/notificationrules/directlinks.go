// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package notificationrules

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"slices"
	"time"

	"fmt"

	bridgegen "github.com/muster-io/muster/internal/bridge/gen"

	"github.com/muster-io/muster/internal/notificationrules/dbgen"
	"github.com/muster-io/muster/internal/publicid"
)

// Reasons a stored direct message cannot run (C-43.FR-4).
const (
	ReasonAccountLinkDeleted     = "account_link_deleted"
	ReasonConnectionDeleted      = "connection_deleted"
	ReasonDirectMessagesDisabled = "direct_messages_disabled"
	ReasonBridgeNoDirectMessages = "bridge_no_direct_messages"

	CodeAccountLinkRequired     = "account_link_required"
	CodeDirectMessageNotAllowed = "direct_message_not_allowed"
)

// DirectLink is the part of an Account link a direct message needs. Messenger is also
// the Connection's type, enforced by the foreign key on (connection_id, messenger).
type DirectLink struct {
	PublicID           string
	Messenger          string
	ConnectionPublicID string
	ConnectionName     string
	ConnectionDeleted  bool
	BridgePages        bool
	// A mark informs the editor. Qualify still allows another attempt.
	UnreachableAt     time.Time
	UnreachableReason string
}

// BridgePages checks the same stored info and evidence in the Account link,
// the rule, a play and each delivery attempt. A code, an older link or a
// token sent to an earlier bot cannot prove the person wrote to this bot.
func BridgePages(raw []byte, inbound bool) bool {
	return BridgePageInfo(raw, inbound) != nil
}

// BridgePageInfo returns the same stored capabilities that qualified
// the link so the worker can apply their limits to the entire Page.
func BridgePageInfo(raw []byte, inbound bool) *bridgegen.Info {
	var info bridgegen.Info
	// Match names exactly as bridge.DecodeInfo does when refreshing the Connection.
	if len(raw) == 0 || jsonv2.Unmarshal(raw, &info, json.DefaultOptionsV1(), jsonv2.MatchCaseInsensitiveNames(false)) != nil ||
		!OffersPages(info, inbound) {
		return nil
	}
	return &info
}

// OffersPages also checks freshly read info before a Bridge delivery.
func OffersPages(info bridgegen.Info, inbound bool) bool {
	dm := info.Capabilities.DirectMessages
	return (info.Roles == nil || slices.Contains(*info.Roles, bridgegen.Messenger)) &&
		dm != nil && dm.Pages != nil && *dm.Pages && (dm.BotCanStart || inbound)
}

// Qualify returns the reason a link cannot receive a Page by direct message, empty if it can.
// A nil link has been removed. Bridge support for link codes alone never qualifies for Pages.
func Qualify(link *DirectLink, enabled bool) string {
	switch {
	case !enabled:
		return ReasonDirectMessagesDisabled
	case link == nil:
		return ReasonAccountLinkDeleted
	case link.ConnectionDeleted:
		return ReasonConnectionDeleted
	case link.Messenger == "bridge" && link.BridgePages:
		return ""
	case link.Messenger == "telegram" || link.Messenger == "mattermost" || link.Messenger == "slack":
		return ""
	default:
		return ReasonBridgeNoDirectMessages
	}
}

// DirectLinks are only the Account links of the User whose rules are being read or changed.
type DirectLinks []DirectLink

func (links DirectLinks) byPublicID(id string) *DirectLink {
	for i := range links {
		if links[i].PublicID == id {
			return &links[i]
		}
	}
	return nil
}

// directLink selects the single qualifying link if the request omitted its id. Only
// explicitly named links can be kept after they stop qualifying.
func directLink(id *string, at string, c Check, kept map[string]int) (string, *FieldError) {
	if !c.Contacts {
		return "", &FieldError{Pointer: at, Code: CodeDirectMessageNotAllowed,
			Detail: "Only a person's own Notification rules can include a direct message."}
	}
	if id != nil {
		norm, err := publicid.Parse(publicid.AccountLink, *id)
		if err == nil {
			if kept[norm] > 0 {
				kept[norm]--
				return norm, nil
			}
			if Qualify(c.DirectLinks.byPublicID(norm), c.DirectMessages) == "" {
				return norm, nil
			}
		}
	} else {
		var only string
		for i := range c.DirectLinks {
			link := &c.DirectLinks[i]
			if Qualify(link, c.DirectMessages) != "" {
				continue
			}
			if only != "" {
				return "", &FieldError{Pointer: at + "/account_link_id", Code: CodeRequired,
					Detail: "Choose an Account link for this direct message."}
			}
			only = link.PublicID
		}
		if only != "" {
			return only, nil
		}
	}
	if !c.DirectMessages {
		return "", &FieldError{Pointer: at, Code: ReasonDirectMessagesDisabled,
			Detail: "The Organization has turned off direct messages."}
	}
	return "", &FieldError{Pointer: at, Code: CodeAccountLinkRequired,
		Detail: "A direct message needs one of this person's Account links that can receive Pages."}
}

// check reads the gateways and links of u, even when an Admin is editing their rules.
func (s *Service) check(ctx context.Context, q Queries, u user) (Check, error) {
	gws, err := s.gateways(ctx, q, u.ID)
	if err != nil {
		return Check{}, err
	}
	rows, err := q.ListDirectLinks(ctx, dbgen.ListDirectLinksParams{OrgID: s.cfg.OrgID, UserID: u.ID})
	if err != nil {
		return Check{}, fmt.Errorf("list the account links for notification rules: %w", err)
	}
	check := Check{Gateways: gws, Contacts: true}
	for _, row := range rows {
		check.DirectMessages = row.DirectMessages
		if row.PublicID != "" {
			check.DirectLinks = append(check.DirectLinks, DirectLink{PublicID: row.PublicID, Messenger: row.Messenger,
				UnreachableAt: row.DirectUnreachableAt.Time, UnreachableReason: row.DirectUnreachableReason.String,
				ConnectionPublicID: row.ConnectionPublicID, ConnectionName: row.ConnectionName, ConnectionDeleted: row.ConnectionDeleted, BridgePages: BridgePages(row.BridgeInfo, row.BridgeInbound)})
		}
	}
	return check, nil
}

// DirectTarget describes a person's stored direct message action at its execution or play.
type DirectTarget struct {
	UserRole, UserStatus                          string
	LinkID, ConnectionID                          int64
	ConnectionPublicID, ConnectionName, Messenger string
	UnreachableReason                             string
	Reason                                        string
}

// DirectTarget checks the link's ownership and current eligibility. A play uses its read-only
// snapshot. A live run holds the link through insertion of the Page and its queue row.
func (r *Runs) DirectTarget(ctx context.Context, tx DBTX, user int64, link string, lock bool) (DirectTarget, error) {
	q := dbgen.New(tx)
	p := dbgen.GetDirectTargetParams{OrgID: r.orgID, UserID: user, Link: link}
	if lock {
		if err := q.LockDirectLink(ctx, dbgen.LockDirectLinkParams(p)); err != nil {
			return DirectTarget{}, fmt.Errorf("lock the account link of a direct message: %w", err)
		}
	}
	row, err := q.GetDirectTarget(ctx, p)
	if err != nil {
		return DirectTarget{}, fmt.Errorf("read the account link of a direct message: %w", err)
	}
	var current *DirectLink
	if row.LinkID.Valid {
		current = &DirectLink{PublicID: link, Messenger: row.Messenger.String, ConnectionDeleted: row.Deleted, BridgePages: BridgePages(row.BridgeInfo, row.BridgeInbound),
			ConnectionPublicID: row.ConnectionPublicID.String, ConnectionName: row.ConnectionName.String}
	}
	return DirectTarget{UserRole: row.UserRole, UserStatus: row.UserStatus, LinkID: row.LinkID.Int64, ConnectionID: row.ConnectionID.Int64,
		ConnectionPublicID: row.ConnectionPublicID.String, ConnectionName: row.ConnectionName.String,
		UnreachableReason: row.DirectUnreachableReason.String,
		Messenger:         row.Messenger.String, Reason: Qualify(current, row.DirectMessages)}, nil
}

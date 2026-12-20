// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package notificationrules

import (
	"context"
	"fmt"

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
				ConnectionPublicID: row.ConnectionPublicID, ConnectionName: row.ConnectionName, ConnectionDeleted: row.ConnectionDeleted})
		}
	}
	return check, nil
}

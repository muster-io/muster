// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import type { MessageProfile, MessageStatusStyles } from "../../api/gen/model";

export const styles: MessageStatusStyles = {
  firing: { emoji: "🔴", color: "#d32f2f" },
  acknowledged: { emoji: "🟠", color: "#f57c00" },
  snoozed: { emoji: "⚪", color: "#9e9e9e" },
  resolved: { emoji: "🟢", color: "#388e3c" },
  storm: { emoji: "⛈", color: "#6a1b9a" },
};

export const detailed: MessageProfile = {
  id: "MP000000000001",
  name: "Detailed",
  owning_team_id: null,
  system_key: "detailed",
  created_at: "2026-12-17T10:00:00Z",
  managed_by: null,
  etag: '"3"',
  format_version: 1,
  content_revision: 1,
  document: {
    blocks: [
      { id: "MB000000000001", kind: "heading", settings: {} },
      { id: "MB000000000002", kind: "labels", settings: { source: "group" } },
      { id: "MB000000000003", kind: "labels", settings: { source: "common" } },
    ],
  },
};

export const managed: MessageProfile = {
  ...detailed,
  id: "MP000000000002",
  name: "Payments",
  system_key: null,
  owning_team_id: "TM000000000001",
  managed_by: "terraform",
  document: { blocks: [{ id: "MB000000000004", kind: "heading", settings: {} }] },
};

export const defaults = {
  default_message_profile_id: detailed.id,
  message_label_exclusions: ["cluster"],
  message_status_styles: styles,
};

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import type {
  MessageProfile,
  MessageProfilePreview,
  MessageStatusStyles,
  Route,
} from "../../api/gen/model";
import { layoutRoute } from "./message-layout";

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

export const groupLabels = "MB000000000012";
export const alerts = "MB000000000013";
export const commonLabels = "MB000000000014";

export const operations: MessageProfile = {
  ...detailed,
  id: "MP000000000003",
  name: "Operations",
  system_key: null,
  document: {
    blocks: [
      { id: "MB000000000011", kind: "heading", settings: {} },
      { id: groupLabels, kind: "labels", settings: { source: "group" } },
      {
        id: alerts,
        kind: "alerts",
        settings: { format: "b", template: "Pod {{ .Alert.Labels.pod }}" },
      },
      { id: commonLabels, kind: "labels", settings: { source: "common", repeat: true } },
      { id: "MB000000000015", kind: "service", settings: {} },
      { id: "MB000000000016", kind: "buttons", settings: {} },
    ],
    thread: { show_resolved: false },
    profile_channels: { telegram: { changes: [{ id: alerts, settings: { format: "b" } }] } },
  },
};

export const opsTarget = {
  id: "DS0000000000MM",
  etag: '"7"',
  type: "mattermost",
  name: "Ops",
  health: { state: "healthy" },
} as const;

export const opsRoute: Route = layoutRoute({
  destinations: [opsTarget],
  destination_ids: [opsTarget.id],
  message_profile: {
    profile_id: operations.id,
    route_override: {
      changes: [{ id: commonLabels, settings: { repeat: true, bold_names: false, allow: [] } }],
      thread: { show_resolved: false },
    },
    route_channels: {
      telegram: { changes: [{ id: commonLabels, settings: { caption: "Telegram" } }] },
    },
  },
});

export function profilePreview(
  title = "HighErrorRate",
  blocks = operations.document.blocks,
): MessageProfilePreview {
  return {
    blocks,
    sample: "example",
    format: "markdown",
    output: title,
    budget: {
      unit: "code_points",
      basis: "sections",
      used: 12,
      limit: 100,
      fits: true,
      minimum: false,
    },
    diagnostics: [],
    thread: {},
    thread_sources: {},
    sources: blocks.map(({ id }) => ({
      id,
      presence: "profile",
      position: "profile",
      settings: {},
    })),
    sections: blocks.map(({ id, kind }) => ({
      id,
      status: "rendered",
      output: kind === "heading" ? title : id,
    })),
  };
}

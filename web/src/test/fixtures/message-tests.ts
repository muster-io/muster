// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import type {
  Me,
  MessageProfileDraft,
  MessageTestOperation,
  MessageTestRemoval,
  MessageTestSession,
  MessageTestTarget,
} from "../../api/gen/model";
import { opsTarget, operations } from "./message-profiles";
import { PETR } from "./schedules";

const created = "2026-12-20T12:00:00Z";

export const tester: Me = {
  user: {
    ...PETR,
    login: "petr",
    source: "local",
    role: "admin",
    sign_in_method: "local",
    status: "active",
    created_at: created,
    totp_enabled: false,
    etag: '"1"',
  },
  permissions: [
    "destinations:test",
    "destinations:read",
    "templates:preview",
    "message-profiles:read",
  ],
  message_tests_ready: true,
  message_profiles_ready: true,
  theme: "system",
};

export const testDraft: MessageProfileDraft = {
  channel: opsTarget.type,
  destination_id: opsTarget.id,
  destination_etag: opsTarget.etag,
  profile_id: operations.id,
  profile_etag: operations.etag,
  document: operations.document,
  source: { example: "mixed_statuses" },
  simulation: { event: "reminder" },
};

export const checked: MessageTestTarget = {
  destination_id: opsTarget.id,
  destination_etag: opsTarget.etag,
  destination_name: opsTarget.name,
  connection_id: "CN000000000001",
  channel: opsTarget.type,
  team_id: "team-dev",
  chat_id: "ch-alerts",
  is_test: true,
  confirmation_required: false,
  confirmation: "proof",
  capabilities: {
    publish: true,
    reply: true,
    edit_root: true,
    edit_reply: true,
    delete_root: false,
    delete_reply: true,
  },
};

export const opened: MessageTestSession = {
  id: "MS000000000001",
  target: checked,
  created_at: created,
  last_activity_at: created,
  expires_at: "2026-12-20T16:00:00Z",
  remaining_seconds: 14400,
  known_message_count: 0,
  root_generation: 0,
  root_revision: 0,
  cleanup_revision: "empty",
};

export const rootSent: MessageTestOperation = {
  id: "MT000000000001",
  session_id: opened.id,
  slot: "root",
  intent: "create",
  root_generation: 1,
  slot_revision: 1,
  state: "succeeded",
  accepted_at: created,
  replacement_available: false,
  duplicate_risk: false,
};

export const published: MessageTestSession = {
  ...opened,
  root_generation: 1,
  root_revision: 1,
  known_message_count: 1,
  cleanup_revision: "first",
  last_operation: rootSent,
};

export const replySent: MessageTestOperation = {
  ...rootSent,
  id: "MT000000000002",
  slot: "reminder",
};

export const replied: MessageTestSession = {
  ...published,
  reply_operations: [replySent],
  known_message_count: 2,
  cleanup_revision: "second",
};

export const unknownRoot: MessageTestOperation = {
  ...rootSent,
  state: "unknown",
  root_generation: 0,
  slot_revision: 0,
  reason: "outcome_unknown",
  replacement_available: true,
  duplicate_risk: true,
};

export const rootAddress: MessageTestRemoval = {
  slot: "root",
  root_generation: 1,
  slot_revision: 1,
  current: true,
  discussion_copy: false,
  state: "pending",
};

export function cleanupState(...items: MessageTestRemoval[]) {
  return {
    items,
    session_id: opened.id,
    remaining_count: items.filter(
      (item) => !["removed", "absent", "removed_or_absent"].includes(item.state),
    ).length,
    unlocated_count: 0,
  };
}

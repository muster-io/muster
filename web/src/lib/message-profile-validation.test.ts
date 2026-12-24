// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, test } from "vitest";

import type { MessageProfileDraft } from "../api/gen/model";
import { alerts, commonLabels, operations, opsRoute } from "../test/fixtures/message-profiles";
import { ApiError } from "./api";
import { editorDraft, moveBlock, type Settings } from "./message-profile-state";
import { draftIssue, serverIssue, validateBlocks } from "./message-profile-validation";

const id = alerts;
const compact = { id, field: "format", code: "compact" };

function list(settings: Settings) {
  return { id, kind: "alerts", settings };
}

test.each([
  { labels: "all" },
  { labels: "all_differences" },
  { labels: [] },
  { labels: ["pod", "instance"] },
  { labels: "selected", label_priority: ["pod", "instance"] },
  { annotations: ["description"] },
  { single: "all" },
])("A rejects incompatible settings %o, D retains them", (settings) => {
  expect(validateBlocks([list({ ...settings, format: "a" })])).toEqual(compact);
  expect(validateBlocks([list({ ...settings, format: "d" })])).toBeUndefined();
});

test("an enabled per-Alert Description is incompatible with A regardless of block order", () => {
  const description = {
    id: "MB000000000050",
    kind: "description",
    settings: { differences: "per_alert" },
  };
  const row = list({ format: "a", labels: "selected", label_priority: ["pod"] });
  expect(validateBlocks([description, row])).toEqual(compact);
  expect(validateBlocks([row, description])).toEqual(compact);
  expect(
    validateBlocks([
      { ...description, settings: { ...description.settings, enabled: false } },
      row,
    ]),
  ).toBeUndefined();
});

test("a sparse override can invalidate just one channel", () => {
  const document = { blocks: [list({ labels: ["pod", "instance"] })] };
  const changes = [{ id, settings: { format: "a" } }];
  expect(draftIssue({ document })).toBeUndefined();
  expect(
    draftIssue({ document: { ...document, profile_channels: { bridge: { changes } } } }),
  ).toEqual(compact);
  expect(
    draftIssue(
      { document },
      { ...opsRoute, message_profile: { route_channels: { slack: { changes } } } },
    ),
  ).toEqual(compact);
});

test.each([
  { settings: { order: "label" }, field: "order_label" },
  { settings: { resolved_order: "label" }, field: "resolved_order_label" },
  { settings: { format: "b", template: "one\ntwo" }, field: "template" },
  { settings: { limit: 1.5 }, field: "limit" },
  { settings: { limit: 0, enabled: false }, field: "limit" },
  { settings: { label_priority: ["pod", "pod"] }, field: "label_priority" },
  { settings: { allow: ["a\0"] }, field: "allow" },
])("reports the specific invalid $field", ({ settings, field }) => {
  expect(validateBlocks([list(settings)])).toMatchObject({ id, field });
});

test.each([
  { pointer: "/document/blocks/2/settings/allow/0", field: "allow", owner: commonLabels },
  {
    pointer: "/message_profile/route_override/changes/0/settings/bold_names",
    field: "bold_names",
    owner: commonLabels,
  },
  {
    pointer: "/profile_channels/telegram/changes/0/settings/format",
    field: "format",
    owner: alerts,
  },
  {
    pointer: "/route_channels/telegram/changes/0/settings/caption",
    field: "caption",
    owner: commonLabels,
  },
])("maps $pointer using the submitted order and layer", ({ pointer, field, owner }) => {
  const moved = moveBlock(editorDraft(operations, opsRoute), false, commonLabels, -1);
  const request: MessageProfileDraft = {
    channel: "telegram",
    document: moved.document,
    route_override: moved.local,
    route_channels: opsRoute.message_profile?.route_channels,
  };
  const error = new ApiError(422, { errors: [{ pointer, code: "invalid_format" }] }, undefined);
  expect(serverIssue(error, request)).toEqual({ id: owner, field, code: "invalid_format" });
});

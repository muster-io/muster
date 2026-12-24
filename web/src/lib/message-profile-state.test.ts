// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { describe, expect, test } from "vitest";

import {
  alerts,
  commonLabels,
  groupLabels,
  operations,
  opsRoute,
  opsTarget,
} from "../test/fixtures/message-profiles";
import {
  addBlock,
  assignedProfile,
  availableKinds,
  changeSettings,
  editSettings,
  editorDraft,
  hasOrder,
  movable,
  moveBlock,
  referencedBlock,
  removeBlock,
  resetOrder,
  rootDraft,
  routeOrderInput,
  structure,
} from "./message-profile-state";
import { newMessageBlock } from "./message-profiles";

const original = editorDraft(operations, opsRoute);

test("adding and removing common occurrences respects fixed ends and dependent blocks", () => {
  const extra = newMessageBlock("labels");
  const draft = addBlock(original, extra);
  expect(draft.document.blocks.slice(-3).map((block) => block.kind)).toEqual([
    "labels",
    "service",
    "buttons",
  ]);
  expect(availableKinds(draft.document)).toContain("labels");
  expect(addBlock(draft, newMessageBlock("alerts"))).toBe(draft);
  expect(addBlock(draft, newMessageBlock("buttons"))).toBe(draft);
  expect(removeBlock(draft, "MB000000000011")).toBe(draft);
  expect(referencedBlock(draft.document, alerts)).toBe(true);
  expect(removeBlock(draft, alerts)).toBe(draft);
  expect(removeBlock(draft, extra.id)).toEqual(original);
  expect(extra.id).toMatch(/^MB[0-9A-HJKMNP-TV-Z]{12}$/);
});

test("property changes preserve equal values, false, empty arrays and sparse anchors until explicitly reset", () => {
  const local = {
    thread: { show_resolved: false },
    order: [alerts, commonLabels],
    changes: [{ id: commonLabels, after: alerts, reset: ["allow", "priority"] }],
  };
  const patch = { repeat: true, bold_names: false, allow: [] };
  const edited = editSettings({ ...original, local }, true, commonLabels, patch);
  expect(edited.document).toBe(original.document);
  expect(edited.local).toEqual({
    ...local,
    changes: [{ id: commonLabels, after: alerts, reset: ["priority"], settings: patch }],
  });
  const reset = editSettings(edited, true, commonLabels, { repeat: undefined, allow: undefined });
  expect(reset.local).toEqual({
    ...local,
    changes: [
      { id: commonLabels, after: alerts, reset: ["priority"], settings: { bold_names: false } },
    ],
  });
  const empty = editSettings(editorDraft(operations), true, alerts, { enabled: false });
  expect(editSettings(empty, true, alerts, { enabled: undefined }).local).toBeUndefined();
});

test("a local occurrence keeps its anchor and distinct settings from an inherited occurrence", () => {
  const block = newMessageBlock("labels");
  const local = {
    blocks: [block],
    changes: [{ id: block.id, before: alerts, settings: { labels: ["instance"], repeat: true } }],
  };
  expect(changeSettings(local, block.id, { labels: [] })).toEqual({
    blocks: [{ ...block, settings: { labels: [] } }],
    changes: [{ id: block.id, before: alerts, settings: { repeat: true } }],
  });
});

describe("Message profile common order", () => {
  test("an omitted presentation never inherits a default", () => {
    expect(
      assignedProfile({ ...opsRoute, message_profile: undefined }, operations.id),
    ).toBeUndefined();
    expect(
      assignedProfile({ ...opsRoute, message_profile: { profile_id: null } }, operations.id),
    ).toBe(operations.id);
    expect(assignedProfile(opsRoute, "another")).toBe(operations.id);
  });

  test("uses IDs for repeated blocks and keeps the first and last positions fixed", () => {
    const next = moveBlock(original, false, commonLabels, -1);
    expect(next.document.blocks.filter(movable).map((block) => block.id)).toEqual([
      groupLabels,
      commonLabels,
      alerts,
    ]);
    expect(moveBlock(next, false, commonLabels, 1)).toEqual(original);
    for (const local of [true, false]) {
      expect(moveBlock(original, local, groupLabels, -1)).toBe(original);
      expect(moveBlock(original, local, commonLabels, 1)).toBe(original);
      expect(moveBlock(original, local, "MB000000000015", -1)).toBe(original);
      expect(moveBlock(original, local, "missing", 1)).toBe(original);
    }
  });

  test("resolves and attributes sparse layers without saving effective blocks", () => {
    const result = structure(original, opsRoute, "telegram");
    expect(result.blocks.find((b) => b.id === commonLabels)?.settings).toEqual({
      source: "common",
      repeat: true,
      bold_names: false,
      allow: [],
      caption: "Telegram",
    });
    expect(result.sources.find((s) => s.id === commonLabels)).toEqual({
      id: commonLabels,
      position: "profile",
      presence: "profile",
      settings: {
        source: "profile",
        repeat: "route",
        bold_names: "route",
        allow: "route",
        caption: "route_channel",
      },
    });
    expect(result.sources.find((s) => s.id === alerts)?.settings).toEqual({
      format: "profile_channel",
      template: "profile",
    });
    expect(
      structure(original).blocks.find((b) => b.id === commonLabels)?.settings.caption,
    ).toBeUndefined();
  });

  test("parents grow around pinned order and anchors. Replacing or resetting order keeps all settings", () => {
    const localId = "MB000000000017";
    const addition = { id: localId, kind: "summary", settings: {} };
    const anchored = {
      ...original,
      local: {
        blocks: [addition],
        order: [commonLabels, groupLabels],
        changes: [
          { id: localId, before: commonLabels },
          {
            id: alerts,
            after: localId,
            settings: { labels: [], enabled: false },
            reset: ["format"],
          },
        ],
        thread: { show_resolved: false },
      },
    };
    const middle = (draft: typeof original) =>
      structure(draft)
        .blocks.filter(movable)
        .map((b) => b.id);
    expect(middle({ ...anchored, local: { ...anchored.local, changes: [] } })).toEqual([
      commonLabels,
      groupLabels,
      alerts,
      localId,
    ]);
    expect(middle(anchored)).toEqual([localId, alerts, commonLabels, groupLabels]);
    const next = moveBlock(anchored, true, alerts, 1);
    expect(hasOrder(next.local)).toBe(true);
    expect(next.local).toEqual({
      blocks: [addition],
      order: [localId, commonLabels, alerts, groupLabels],
      changes: [{ id: alerts, settings: { labels: [], enabled: false }, reset: ["format"] }],
      thread: { show_resolved: false },
    });
    const reset = resetOrder(next);
    expect(hasOrder(reset.local)).toBe(false);
    expect(middle(reset)).toEqual([groupLabels, alerts, commonLabels, localId]);
    expect(reset.local).toEqual({ ...next.local, order: undefined });
    expect(next.document).toBe(operations.document);
    const { name, matchers, group_key, policy } = opsRoute;
    expect(routeOrderInput(opsRoute, next.local)).toEqual({
      name,
      matchers,
      group_key,
      policy,
      message_profile: { route_override: next.local },
    });
  });

  test("the Root draft supplies all three ETags, layers and sample without an event", () => {
    const sample = {
      channel: "mattermost",
      language: "en",
      groupId: "AG000000000001",
      destinationId: opsTarget.id,
      destinationEtag: opsTarget.etag,
    } as const;
    const next = moveBlock(original, false, commonLabels, -1);
    const document = { ...operations.document, blocks: next.document.blocks };
    expect(rootDraft(operations, next, sample, opsRoute)).toStrictEqual({
      channel: "mattermost",
      language: "en",
      destination_id: opsTarget.id,
      destination_etag: opsTarget.etag,
      alert_group_id: sample.groupId,
      profile_id: operations.id,
      profile_etag: operations.etag,
      route_id: opsRoute.id,
      route_etag: opsRoute.etag,
      route_override: opsRoute.message_profile?.route_override,
      route_channels: opsRoute.message_profile?.route_channels,
      document,
    });
    expect(
      rootDraft(operations, next, { ...sample, groupId: "", destinationId: "" }),
    ).toStrictEqual({
      channel: "mattermost",
      language: "en",
      profile_id: operations.id,
      profile_etag: operations.etag,
      document,
    });
  });
});

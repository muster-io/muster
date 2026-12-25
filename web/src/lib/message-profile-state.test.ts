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
import { editLayer } from "./message-profile-layers";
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
  previewDraft,
  referencedBlock,
  removeBlock,
  resetOrder,
  rootDraft,
  routeOrderInput,
  structure,
} from "./message-profile-state";
import { newMessageBlock } from "./message-profiles";

const original = editorDraft(operations, opsRoute);
const telegramOrder = (draft: typeof original) =>
  structure(draft, undefined, "telegram")
    .blocks.filter(movable)
    .map((item) => item.id);

test("each sparse reset uncovers exactly one parent and preserves the other channels", () => {
  const shared = editSettings(original, false, alerts, { limit: 10 });
  const telegram = editLayer(shared, "profile_channel", "telegram").change(alerts, { limit: 5 });
  const route = editLayer(telegram, "route", "telegram").change(alerts, { limit: 20 });
  const local = editLayer(route, "route_channel", "telegram").change(alerts, { limit: 7 });
  const reset = editLayer(local, "route_channel", "telegram").change(alerts, { limit: undefined });
  const inherit = editLayer(reset, "route", "telegram").change(alerts, { limit: undefined });
  expect(reset).toEqual(route);
  expect(inherit).toEqual(telegram);
  expect(
    [local, reset, inherit].map(
      (value) => editLayer(value, "route_channel", "telegram").alerts?.settings.limit,
    ),
  ).toEqual([7, 20, 5]);
  expect(editLayer(inherit, "route_channel", "mattermost").alerts?.settings.limit).toBe(10);
  expect(routeOrderInput(opsRoute, local.local, local.channels).message_profile).toEqual({
    route_override: local.local,
    route_channels: local.channels,
  });
  expect(routeOrderInput(opsRoute, original.local, {}).message_profile).toEqual({
    route_channels: {},
  });
});

test.each(["profile_channel", "route", "route_channel"] as const)(
  "a %s addition, move and hide are owned by ID",
  (layer) => {
    const editor = editLayer(original, layer, "telegram");
    const extra = newMessageBlock("labels");
    const added = editor.add(extra);
    const moved = editLayer(added, layer, "telegram").move(extra.id, -1);
    const changed = editLayer(moved, layer, "telegram").change(extra.id, {
      enabled: false,
      labels: [],
    });
    const withChange = editLayer(changed, layer, "telegram");
    expect(withChange.blocks.filter(movable).map((b) => b.id)).toEqual([
      groupLabels,
      alerts,
      extra.id,
      commonLabels,
    ]);
    expect(withChange.current?.blocks).toContainEqual({
      ...extra,
      settings: { enabled: false, labels: [] },
    });
    expect(withChange.sources.find((source) => source.id === extra.id)?.presence).toBe(layer);
    expect(editLayer(changed, layer, "mattermost").blocks.some((b) => b.id === extra.id)).toBe(
      layer === "route",
    );
    const reset = withChange.resetOrder();
    expect(editLayer(reset, layer, "telegram").remove(extra.id)).toEqual(original);
  },
);

test("a parent insertion follows the predecessor in reversed order and a missing anchor falls back to before", () => {
  const child = newMessageBlock("custom_text");
  const inserted = newMessageBlock("annotations");
  const parent = moveBlock(
    moveBlock(addBlock(editorDraft(operations), inserted), false, inserted.id, -1),
    false,
    inserted.id,
    -1,
  );
  const ordered = {
    ...parent,
    channels: {
      telegram: {
        blocks: [child],
        order: [alerts, groupLabels, child.id, commonLabels],
        changes: [{ id: groupLabels, settings: { caption: "Renamed" } }],
      },
    },
  };
  expect(telegramOrder(ordered)).toEqual([
    alerts,
    groupLabels,
    inserted.id,
    child.id,
    commonLabels,
  ]);
  expect(
    telegramOrder({
      ...parent,
      local: { changes: [{ id: commonLabels, after: "MB000000000099", before: inserted.id }] },
    }),
  ).toEqual([groupLabels, commonLabels, inserted.id, alerts]);
});

test("an event and a republication pointer are mutually exclusive, Root contains neither", () => {
  const sample = {
    channel: "telegram",
    language: "ru",
    groupId: "AG000000000011",
    destinationId: "",
    entry: "TE000000000012",
  } as const;
  const root = rootDraft(operations, original, sample, opsRoute);
  expect(previewDraft(root, sample)).toBe(root);
  expect(previewDraft(root, { ...sample, event: "republication" })).toStrictEqual({
    ...root,
    republication: true,
  });
  expect(previewDraft(root, { ...sample, event: "alerts_added" })).toStrictEqual({
    ...root,
    event: "alerts_added",
    timeline_entry_id: sample.entry,
  });
  expect(previewDraft(root, { ...sample, groupId: "", event: "ack_timeout" })).toStrictEqual({
    ...root,
    event: "ack_timeout",
  });
});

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

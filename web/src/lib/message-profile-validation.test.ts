// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, test } from "vitest";

import type { MessageProfileDraft } from "../api/gen/model";
import { alerts, commonLabels, operations, opsRoute } from "../test/fixtures/message-profiles";
import { ApiError } from "./api";
import { editorDraft, editSettings, moveBlock, type Settings } from "./message-profile-state";
import { draftIssue, serverIssue, validateBlocks } from "./message-profile-validation";

const id = alerts;
const compact = { id, field: "format", code: "compact" };

test("edited Route channel settings override the saved map even when clearing the last invalid Thread pin", () => {
  const document = { blocks: [list({ format: "d", labels: ["one", "two"] })] };
  const channels = { telegram: { thread: { format: "a" } } };
  expect(draftIssue({ document, channels }, opsRoute, "route_channel")).toMatchObject({
    id,
    field: "labels",
    channel: "telegram",
    source: "route_channel",
    thread: true,
  });
  expect(
    draftIssue(
      { document, channels: {} },
      { ...opsRoute, message_profile: { route_channels: channels } },
      "route_channel",
    ),
  ).toBeUndefined();
  expect(
    draftIssue(
      { document, channels: { slack: { thread: { limit: 21 } } } },
      opsRoute,
      "route_channel",
    ),
  ).toMatchObject({
    id,
    field: "limit",
    channel: "slack",
    source: "route_channel",
    thread: true,
  });
});

function list(settings: Settings) {
  return { id, kind: "alerts", settings };
}

test.each(["order", "resolved_order"])(
  "a missing %s label follows its selector across common and inherited Thread settings",
  (key) => {
    const sort = { [key]: "label" };
    const document = { blocks: [list({})] };
    const expected = { id, field: key + "_label", controlledBy: key };
    expect(draftIssue({ document: { blocks: [list(sort)] } })).toMatchObject({
      ...expected,
      source: "profile",
    });
    const changes = [{ id, settings: sort }];
    expect(draftIssue({ document, local: { changes } }, opsRoute, "route")).toMatchObject({
      ...expected,
      source: "route",
    });
    expect(draftIssue({ document: { ...document, thread: sort } })).toMatchObject({
      ...expected,
      source: "profile",
      thread: true,
      inheritedOrder: false,
    });
    const local = { thread: sort };
    expect(draftIssue({ document, local }, opsRoute, "route")).toMatchObject({
      ...expected,
      source: "route",
      thread: true,
      inheritedOrder: false,
    });
    const hidden = { blocks: [list({ enabled: false, ...sort })] };
    const format = { thread: { format: "d" } };
    expect(draftIssue({ document: hidden, local: format }, opsRoute, "route")).toMatchObject({
      ...expected,
      source: "profile",
      thread: true,
      inheritedOrder: true,
    });
    const telegram = { changes: [{ id, settings: { enabled: false, ...sort } }] };
    const profile = { ...document, profile_channels: { telegram } };
    const preview = { thread: { [key]: "identifier" } };
    expect(draftIssue({ document: profile, local: preview }, opsRoute)).toMatchObject({
      ...expected,
      source: "profile_channel",
      channel: "telegram",
      thread: true,
      inheritedOrder: true,
    });
  },
);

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

test("a shared Description is a correction target only if the channel inherits its setting", () => {
  const description = {
    id: "MB000000000050",
    kind: "description",
    settings: { differences: "per_alert" },
  };
  const blocks = [list({ enabled: true, format: "d" }), description];
  const format = { id, settings: { format: "a" } };
  const pin = { id: description.id, settings: description.settings };
  const inherited = { telegram: { changes: [format] } };
  const pinned = { telegram: { changes: [format, pin] } };
  expect(draftIssue({ document: { blocks, profile_channels: inherited } })).toMatchObject({
    id: description.id,
    field: "differences",
  });
  expect(draftIssue({ document: { blocks, profile_channels: pinned } })).toMatchObject({
    id,
    field: "enabled",
  });
});

const descriptionId = "MB000000000050";
const alertPins = [{}, { format: "a" }, { enabled: true }, { format: "a", enabled: true }];
const textPins = [
  {},
  { differences: "per_alert" },
  { enabled: true },
  { differences: "per_alert", enabled: true },
];

test.each(alertPins.flatMap((row) => textPins.map((text) => ({ row, text }))))(
  "the suggested edit resolves the conflict with Telegram pins %o",
  ({ row, text }) => {
    // Each pinned value differs from the common one. All combinations give
    // Telegram the same effective A and visible per-Alert Description.
    const blocks = [
      list({ format: row.format ? "d" : "a", enabled: !row.enabled }),
      {
        id: descriptionId,
        kind: "description",
        settings: {
          enabled: !text.enabled,
          differences: text.differences ? "first" : "per_alert",
          template: "Queue details",
        },
      },
    ];
    const changes = [
      { id, settings: row },
      { id: descriptionId, settings: text },
    ];
    const draft = { document: { blocks, profile_channels: { telegram: { changes } } } };
    const issue = draftIssue(draft);
    if (!issue) throw new Error("Missing compact format error");
    if (row.format && row.enabled && text.differences && text.enabled) {
      expect(issue).toMatchObject({ id: "", field: "", channel: "telegram", code: "compact" });
      return;
    }
    if (row.format && row.enabled && text.differences)
      expect(issue).toMatchObject({ id: descriptionId, field: "enabled" });
    const fixes: Settings = { format: "d", differences: "first", enabled: false };
    const fixed = editSettings(draft, false, issue.id, { [issue.field]: fixes[issue.field] });
    expect(draftIssue(fixed)).toBeUndefined();
  },
);

test("a Route can override the inherited format when its channel pins Description", () => {
  const blocks = [
    list({ format: "a" }),
    { id: descriptionId, kind: "description", settings: { differences: "first" } },
  ];
  const changes = [{ id: descriptionId, settings: { differences: "per_alert", enabled: true } }];
  const route = { ...opsRoute, message_profile: { route_channels: { telegram: { changes } } } };
  const draft = { document: { blocks } };
  expect(draftIssue(draft, route, "route")).toMatchObject({ id, field: "format" });
  const fixed = editSettings(draft, true, id, { format: "d" });
  expect(draftIssue(fixed, route, "route")).toBeUndefined();
});

test("a Thread Line pin redirects correction to format until the Route resets the pin", () => {
  const document = { blocks: [list({ format: "b" })] };
  const local = { thread: { template: "one\ntwo" } };
  expect(draftIssue({ document, local }, opsRoute, "route")).toMatchObject({
    id,
    field: "format",
    thread: true,
    source: "route",
  });
  const reset = { ...local, reset_thread: ["template"] };
  expect(draftIssue({ document, local: reset }, opsRoute, "route")).toBeUndefined();
});

test("a channel priority pin leaves the shared label selection editable", () => {
  const blocks = [list({ format: "d", labels: "selected", label_priority: ["pod"] })];
  const settings = { format: "a", label_priority: ["pod", "instance"] };
  const telegram = { changes: [{ id, settings }] };
  const document = { blocks, profile_channels: { telegram } };
  expect(draftIssue({ document })).toMatchObject({ id, field: "labels", channel: "telegram" });
  const route = { ...opsRoute, message_profile: { route_channels: { telegram } } };
  expect(draftIssue({ document: { blocks } }, route, "route")).toMatchObject({
    id,
    field: "labels",
    channel: "telegram",
  });
});

test("a sparse override can invalidate just one channel", () => {
  const document = { blocks: [list({ labels: ["pod", "instance"] })] };
  const changes = [{ id, settings: { format: "a" } }];
  expect(draftIssue({ document })).toBeUndefined();
  expect(
    draftIssue({ document: { ...document, profile_channels: { bridge: { changes } } } }),
  ).toEqual({
    id,
    field: "labels",
    code: "compact_inherited",
    channel: "bridge",
    source: "profile_channel",
  });
  expect(
    draftIssue(
      { document },
      { ...opsRoute, message_profile: { route_channels: { slack: { changes } } } },
    ),
  ).toEqual({
    id,
    field: "labels",
    code: "compact_inherited",
    channel: "slack",
    source: "route_channel",
  });
});

test("a Thread pin survives Root changes, while a reset restores inheritance from the previous layer", () => {
  const document = {
    blocks: [list({ format: "d", labels: ["pod", "instance"] })],
    thread: { format: "a", labels: ["pod"] },
  };
  expect(draftIssue({ document })).toBeUndefined();
  const local = { thread: { labels: ["pod", "instance"] }, reset_thread: ["labels"] };
  expect(draftIssue({ document, local })).toBeUndefined();
  const profile = { blocks: document.blocks, thread: { format: "a" } };
  const override = { thread: { format: "a" }, reset_thread: ["format"] };
  expect(draftIssue({ document: { blocks: document.blocks }, local: override })).toBeUndefined();
  expect(draftIssue({ document: profile })).toMatchObject({
    id,
    field: "labels",
    source: "profile",
    thread: true,
  });
  expect(
    draftIssue({
      document: { blocks: document.blocks },
      local: { thread: { format: "a", enabled: false } },
    }),
  ).toBeUndefined();
  expect(
    draftIssue({
      document: {
        blocks: document.blocks,
        profile_channels: {
          telegram: { thread: { format: "a", labels: ["pod"] }, reset_thread: ["labels"] },
        },
      },
    }),
  ).toMatchObject({
    id,
    field: "labels",
    source: "profile_channel",
    thread: true,
    channel: "telegram",
  });
});

test("a disabled Root does not disable the Thread or hide its independent pin", () => {
  const blocks = [list({ enabled: false, format: "a", labels: ["pod", "instance"] })];
  expect(draftIssue({ document: { blocks } })).toMatchObject({ id, field: "format", thread: true });
  expect(draftIssue({ document: { blocks, thread: { format: "d" } } })).toBeUndefined();
  expect(draftIssue({ document: { blocks, thread: { labels: ["pod"] } } })).toBeUndefined();
  expect(draftIssue({ document: { blocks, thread: { enabled: false } } })).toBeUndefined();
});

test("a server Thread format error identifies the inheriting Alert setting", () => {
  const request: MessageProfileDraft = {
    channel: "mattermost",
    document: {
      blocks: [list({ format: "d", labels: ["pod", "instance"] })],
      thread: { format: "a" },
    },
  };
  const error = new ApiError(
    422,
    { errors: [{ pointer: "/document/thread/format", code: "invalid_format" }] },
    undefined,
  );
  expect(serverIssue(error, request)).toMatchObject({
    id,
    source: "profile",
    thread: true,
    field: "labels",
    code: "compact_inherited",
  });
});

test("a refused Thread value uses the saved Route override only when omitted", () => {
  const pointer = "/message_profile/route_channels/telegram/thread/template";
  const error = new ApiError(422, { errors: [{ pointer, code: "invalid_format" }] }, undefined);
  const saved = { blocks: [list({ format: "d" })] };
  const telegram = { thread: { template: "{{ missingFunction }}" } };
  const request = { document: { blocks: [] }, route_channels: { telegram } };
  const issue = {
    id,
    source: "route_channel",
    thread: true,
    field: "template",
    channel: "telegram",
  };
  expect(serverIssue(error, request, saved)).toMatchObject(issue);
  expect(serverIssue(error, { ...request, route_override: {} }, saved)).toMatchObject({
    ...issue,
    id: "thread",
  });
  const replacement = { ...list({}), id: "MB000000000018" };
  expect(
    serverIssue(error, { ...request, route_override: { blocks: [replacement] } }, saved),
  ).toMatchObject({ ...issue, id: replacement.id });
  expect(serverIssue(error, { route_channels: { slack: telegram } }, saved)).toBeUndefined();
  expect(
    serverIssue(error, { route_channels: { telegram: { thread: { limit: 4 } } } }, saved),
  ).toBeUndefined();
});

test.each([
  { source: "profile", path: "/document", channel: undefined },
  { source: "profile_channel", path: "/document/profile_channels/telegram", channel: "telegram" },
  { source: "route", path: "/message_profile/route_override", channel: undefined },
  {
    source: "route_channel",
    path: "/message_profile/route_channels/telegram",
    channel: "telegram",
  },
])(
  "a $source Thread pointer selects the submitted field even with both pins",
  ({ source, path, channel }) => {
    const thread = { format: "b", template: '{{ println "first" }}second' };
    const telegram = { thread };
    const request = {
      document: { blocks: [list({ format: "d" })], thread, profile_channels: { telegram } },
      route_override: { thread },
      route_channels: { telegram },
    };
    for (const field of ["format", "template"]) {
      const pointer = path + "/thread/" + field;
      const error = new ApiError(422, { errors: [{ pointer, code: "invalid_format" }] }, undefined);
      expect(serverIssue(error, request)).toMatchObject({
        id,
        source,
        channel,
        thread: true,
        field,
        code: "invalid_format",
      });
    }
  },
);

test("a rejected Route Thread format uses the matching profile channel and inherited pins", () => {
  const pointer = "/message_profile/route_channels/telegram/thread/format";
  const error = new ApiError(422, { errors: [{ pointer, code: "invalid_format" }] }, undefined);
  const document = {
    blocks: [],
    profile_channels: { telegram: { blocks: [list({ format: "d" })] } },
  };
  const request = { document, route_channels: { telegram: { thread: { format: "a" } } } };
  expect(serverIssue(error, request, { thread: { labels: ["pod", "instance"] } })).toMatchObject({
    id,
    source: "route_channel",
    thread: true,
    field: "labels",
    channel: "telegram",
    code: "compact_inherited",
  });
});

test.each([{}, { format: "b" }])(
  "Line validation uses output for B, including implicit B %o",
  (settings) => {
    expect(
      validateBlocks([list({ ...settings, template: "{{/* first\nsecond */}}ok" })]),
    ).toBeUndefined();
    expect(validateBlocks([list({ ...settings, template: "first\nsecond" })])).toEqual({
      id,
      field: "template",
      code: "line",
    });
    expect(validateBlocks([list({ ...settings, template: "first\u2028second" })])).toEqual({
      id,
      field: "template",
      code: "line",
    });
  },
);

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
    context: { source: "profile_channel", channel: "telegram" },
  },
  {
    pointer: "/route_channels/telegram/changes/0/settings/caption",
    field: "caption",
    owner: commonLabels,
    context: { source: "route_channel", channel: "telegram" },
  },
])("maps $pointer using the submitted order and layer", ({ pointer, field, owner, context }) => {
  const moved = moveBlock(editorDraft(operations, opsRoute), false, commonLabels, -1);
  const request: MessageProfileDraft = {
    channel: "telegram",
    document: moved.document,
    route_override: moved.local,
    route_channels: opsRoute.message_profile?.route_channels,
  };
  const error = new ApiError(422, { errors: [{ pointer, code: "invalid_format" }] }, undefined);
  expect(serverIssue(error, request)).toEqual({
    id: owner,
    field,
    code: "invalid_format",
    ...context,
  });
});

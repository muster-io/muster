// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import type { TFunction } from "i18next";

import type {
  BlockSource,
  MessageBlock,
  MessageProfileDraft,
  ProfileLayer,
  ProfileOverride,
  ProfileSources,
  Route,
} from "../api/gen/model";
import { PreviewMessageProfileBody } from "../api/gen/zod/message-profiles/message-profiles.zod";
import { fieldErrorText, isApiError } from "./api";
import { channels } from "./message-profile-layers";
import {
  type Channel,
  type EditorDraft,
  type Settings,
  structure,
  threadStyle,
} from "./message-profile-state";

export interface BlockIssue {
  id: string;
  field: string;
  // A missing sort key belongs to the layer that selected label ordering.
  controlledBy?: "order" | "resolved_order";
  inheritedOrder?: boolean;
  code: string;
  channel?: Channel;
  source?: ProfileLayer;
  thread?: boolean;
}

export function sourceName(t: TFunction, layer?: ProfileLayer) {
  switch (layer) {
    case "profile":
      return t("profileEditor.profile");
    case "route":
      return t("profileEditor.route");
    case "route_channel":
      return t("profileEditor.routeChannel");
    case "profile_channel":
      return t("profileEditor.profileChannel");
    default:
      return t("blockOptions.default");
  }
}

function channelName(t: TFunction, channel: Channel) {
  switch (channel) {
    case "mattermost":
      return t("templates.preview.mattermost");
    case "telegram":
      return t("templates.preview.telegram");
    case "slack":
      return t("templates.preview.slack");
    default:
      return t("templates.preview.bridge");
  }
}

export function issueText(t: TFunction, issue: BlockIssue) {
  return [
    issue.channel && channelName(t, issue.channel),
    issue.source && sourceName(t, issue.source),
    issue.thread && t("blockOptions.thread"),
    issueDetail(t, issue.code),
  ]
    .filter(Boolean)
    .join(" · ");
}

function issueDetail(t: TFunction, code: string) {
  switch (code) {
    case "duplicate_alias":
      return t("blockOptions.duplicate");
    case "compact_inherited":
      return t("blockOptions.compactInherited");
    case "compact":
      return t("blockOptions.compactError");
    case "title":
      return t("blockOptions.titleError");
    case "line":
      return t("blockOptions.lineError");
    case "alert_limit":
      return t("blockOptions.limitError");
    case "positive":
      return t("blockOptions.positive");
    case "pair":
      return t("blockOptions.pairError");
    case "name":
      return t("blockOptions.nameError");
    default:
      return fieldErrorText(t, code);
  }
}

// The generated schema deliberately leaves settings open. Refine the editable
// fields and effective combinations here. The server checks template execution,
// the other consumers of a shared profile and the impact of a deletion.
const input = PreviewMessageProfileBody.shape.document.unwrap().shape.blocks.element;
export function stringItems(value: unknown): string[] {
  return Array.isArray(value)
    ? value.filter((item): item is string => typeof item === "string")
    : [];
}

export function stringMap(value: unknown): Record<string, string> {
  if (!value || typeof value !== "object" || Array.isArray(value)) return {};
  const entries: [string, unknown][] = Object.entries(value);
  return Object.fromEntries(
    entries.filter((pair): pair is [string, string] => typeof pair[1] === "string"),
  );
}

function blockIssue(block: MessageBlock): BlockIssue | undefined {
  const { id, kind, settings } = block;
  const issue = (field: string, code: string) => ({ id, field, code });
  if (!input.safeParse(block).success) return issue("id", "invalid_format");
  for (const [key, value] of Object.entries(settings)) {
    if (typeof value === "string" && value.includes("\0")) return issue(key, "invalid_format");
    if (key === "limit" || key === "distinct_limit") {
      if (
        typeof value !== "number" ||
        !Number.isInteger(value) ||
        value < 1 ||
        (kind === "alerts" && value > 20)
      ) {
        return issue(key, kind === "alerts" ? "alert_limit" : "positive");
      }
    }
    if (
      ["source", "order_label", "resolved_order_label"].includes(key) &&
      typeof value === "string" &&
      !value.trim()
    )
      return issue(key, "name");
    if (Array.isArray(value)) {
      if (key === "aliases") return issue(key, "duplicate_alias");
      const items = stringItems(value);
      if (
        items.some(
          (item) =>
            !item ||
            item.includes("\0") ||
            (key === "fields" && item.startsWith("label:") && !item.slice(6).trim()) ||
            (key === "label_priority" && !item.trim()),
        )
      )
        return issue(key, "name");
      if (key === "label_priority" && new Set(items).size !== items.length)
        return issue(key, "duplicate");
    }
    if (["aliases", "icons", "captions"].includes(key)) {
      for (const [name, text] of Object.entries(stringMap(value))) {
        if (!name.trim() || !text.trim() || name.includes("\0") || text.includes("\0"))
          return issue(key, "pair");
      }
    }
  }
  if (settings.enabled === false) return undefined;
  if (typeof settings.template === "string" && !settings.template.trim())
    return issue("template", "required");
  if (
    kind === "heading" &&
    settings.show_title === false &&
    settings.show_number === false &&
    settings.template === undefined
  )
    return issue("show_title", "title");
  return kind === "alerts" ? styleIssue(id, settings) : undefined;
}

function styleIssue(id: string, settings: Settings): BlockIssue | undefined {
  if (settings.enabled === false) return undefined;
  for (const key of ["order", "resolved_order"] as const) {
    if (settings[key] === "label" && settings[key + "_label"] === undefined)
      return { id, field: key + "_label", controlledBy: key, code: "name" };
  }
  // A forbids source line breaks. For B (also the default), check literal
  // text only. The sandbox checks the rendered result of a Go template.
  const format = settings.format ?? "b";
  if (
    typeof settings.template === "string" &&
    ((format === "a" && /[\r\n]/.test(settings.template)) ||
      ((format === "a" || format === "b") &&
        !settings.template.includes("{{") &&
        /[\r\n\u0085\u2028\u2029]/.test(settings.template)))
  )
    return { id, field: "template", code: "line" };
  return undefined;
}

function compactConflict(settings: Settings, description?: MessageBlock) {
  const { labels, annotations, single, label_priority } = settings;
  if (single === "all") return "single";
  if (description) return "differences";
  if (labels === "selected" && stringItems(label_priority).length !== 1) return "label_priority";
  if (
    labels !== undefined &&
    labels !== "distinguishing" &&
    labels !== "selected" &&
    stringItems(labels).length !== 1
  )
    return "labels";
  if (stringItems(annotations).length) return "annotations";
  return undefined;
}

function perAlertDescription(blocks: MessageBlock[]) {
  return blocks.find(
    (b) =>
      b.kind === "description" &&
      b.settings.enabled !== false &&
      b.settings.differences === "per_alert",
  );
}

export function validateBlocks(blocks: MessageBlock[]): BlockIssue | undefined {
  for (const block of blocks) {
    const error = blockIssue(block);
    if (error) return error;
  }
  const alerts = blocks.find((b) => b.kind === "alerts" && b.settings.enabled !== false);
  if (!alerts || alerts.settings.format !== "a") return undefined;
  if (compactConflict(alerts.settings, perAlertDescription(blocks)))
    return { id: alerts.id, field: "format", code: "compact" };
  return undefined;
}

// A Route can override a profile channel's setting on a shared block.
// Neither common editor can edit a block added only in a channel.
function canChange(source: BlockSource | undefined, field: string, owner: ProfileLayer) {
  if (owner === "route_channel") return !!source;
  if (owner === "profile_channel")
    return source?.presence === "profile_channel" || source?.presence === "profile";
  if (!source || (source.presence !== "profile" && source.presence !== owner)) return false;
  const origin = source.settings[field];
  return owner === "route" ? origin !== "route_channel" : !origin || origin === owner;
}

// A pinned value ignores edits to the corresponding common input. In that
// case point to the other side of the conflict, following Thread pins too.
function alertCorrection(
  field: string,
  source: BlockSource | undefined,
  owner: ProfileLayer,
  pins?: ProfileSources,
) {
  const editable = (key: string) => !pins?.[key] && canChange(source, key, owner);
  if (editable(field)) return field;
  if (field === "label_priority" && editable("labels")) return "labels";
  if (editable("format")) return "format";
  // A Thread has its own visibility, independent of the Root list.
  if (!pins && editable("enabled")) return "enabled";
  return field;
}

function scopeIssue(
  draft: EditorDraft,
  owner: ProfileLayer,
  channel?: Channel,
  route?: Route,
): BlockIssue | undefined {
  const { blocks, sources } = structure(draft, route, channel);
  const root = validateBlocks(blocks);
  const alerts = blocks.find((block) => block.kind === "alerts");
  const source = sources.find((entry) => entry.id === alerts?.id);
  if (root) {
    if (root.code === "compact" && alerts && source?.settings.format !== owner) {
      const description = perAlertDescription(blocks);
      const field = compactConflict(alerts.settings, description);
      if (field) {
        const context = { code: "compact_inherited", channel, source: source?.settings.format };
        if (field === "differences" && description) {
          const target = sources.find((entry) => entry.id === description.id);
          // Prefer a setting over hiding either block. If the channel owns
          // all four values, report the conflict without a misleading focus.
          if (canChange(target, field, owner)) return { ...context, id: description.id, field };
          if (canChange(source, "format", owner)) return { ...context, ...root };
          if (canChange(source, "enabled", owner))
            return { ...context, id: alerts.id, field: "enabled" };
          if (canChange(target, "enabled", owner))
            return { ...context, id: description.id, field: "enabled" };
          return { ...context, code: "compact", id: "", field: "" };
        }
        return {
          ...context,
          id: alerts.id,
          field: alertCorrection(field, source, owner),
        };
      }
    }
    const correction =
      root.code === "line" ? alertCorrection(root.field, source, owner) : root.field;
    return channel || root.controlledBy || correction !== root.field
      ? {
          ...root,
          field: correction,
          channel,
          source: sources.find((entry) => entry.id === root.id)?.settings[
            root.controlledBy ?? root.field
          ],
        }
      : root;
  }
  const thread = threadStyle(draft, alerts, route, channel);
  const { settings } = thread;
  const id = alerts?.id ?? "";
  const issue = blockIssue({
    id: alerts?.id ?? draft.document.blocks[0]?.id ?? "",
    kind: "alerts",
    settings,
  });
  if (issue) {
    // A Route selected for preview may override the order after this
    // profile layer. Keep the source from the scope that failed validation.
    const threadOrder = issue.controlledBy && thread.sources[issue.controlledBy];
    return {
      ...issue,
      id,
      field:
        issue.code === "line"
          ? alertCorrection(issue.field, source, owner, thread.sources)
          : issue.field,
      thread: true,
      ...(issue.controlledBy && { inheritedOrder: !threadOrder }),
      channel,
      source: issue.controlledBy
        ? (threadOrder ?? source?.settings[issue.controlledBy])
        : (thread.sources[issue.field] ?? thread.sources.format ?? source?.settings[issue.field]),
    };
  }
  if (settings.enabled === false || settings.format !== "a") return undefined;
  const field = compactConflict(settings);
  if (!field) return undefined;
  // A pin on the Thread or another channel cannot be edited in the common
  // format selector. Mark the incompatible setting inherited from Alerts.
  const origin = thread.sources.format ?? source?.settings.format;
  const inherited = thread.sources.format !== undefined || origin !== owner;
  return {
    id,
    thread: true,
    channel,
    source: origin,
    field: inherited ? alertCorrection(field, source, owner, thread.sources) : "format",
    code: inherited ? "compact_inherited" : "compact",
  };
}

export function draftIssue(draft: EditorDraft, route?: Route, owner: ProfileLayer = "profile") {
  const root = { document: draft.document };
  const shared = scopeIssue(root, owner);
  if (shared) return shared;
  if (draft.local) {
    const common = scopeIssue(draft, owner);
    if (common) return common;
  }
  for (const channel of channels) {
    if (draft.document.profile_channels?.[channel]) {
      const inherited = scopeIssue(root, owner, channel);
      if (inherited) return inherited;
    }
    if (draft.local && draft.document.profile_channels?.[channel]) {
      const local = scopeIssue({ ...draft, channels: undefined }, owner, channel);
      if (local) return local;
    }
    if ((draft.channels ?? route?.message_profile?.route_channels)?.[channel]) {
      const effective = scopeIssue(draft, owner, channel, route);
      if (effective) return effective;
    }
  }
  return undefined;
}

type SubmittedLayers = Pick<
  MessageProfileDraft,
  "document" | "thread" | "profile_channels" | "route_override" | "route_channels"
>;

// A channel-only PUT inherits the saved Route override. An explicit empty
// replacement clears it. Only the submitted layer can own the rejected field.
function threadContext(
  request: SubmittedLayers,
  source: ProfileLayer,
  channel?: Channel,
  savedOverride?: ProfileOverride,
) {
  const route = source === "route" || source === "route_channel";
  const draft: EditorDraft = {
    document: {
      blocks: request.document?.blocks ?? [],
      thread: request.thread ?? request.document?.thread,
      profile_channels: request.profile_channels ?? request.document?.profile_channels,
    },
    local: route ? (request.route_override ?? savedOverride) : undefined,
    channels: source === "route_channel" ? request.route_channels : undefined,
  };
  const alerts = structure(draft, undefined, channel).blocks.find(
    (block) => block.kind === "alerts",
  );
  return { draft, alerts };
}

// Resolve the server's JSON pointer in the submitted layer, never against the
// reordered preview. Errors elsewhere remain visible in the editor's report.
export function serverIssue(
  error: unknown,
  request: SubmittedLayers,
  savedOverride?: ProfileOverride,
): BlockIssue | undefined {
  if (!isApiError(error) || error.status !== 422) return undefined;
  for (const item of error.errors ?? []) {
    const path = item.pointer
      .replace(/^\/message_profile\//, "/")
      .split("/")
      .slice(1);
    if (path[0] === "document") path.shift();
    let layer: ProfileOverride | undefined = request.document;
    let source: ProfileLayer = "profile";
    let channel: Channel | undefined;
    if (path[0] === "route_override") {
      layer = request.route_override;
      source = "route";
      path.shift();
    } else if (path[0] === "profile_channels" || path[0] === "route_channels") {
      source = path[0] === "route_channels" ? "route_channel" : "profile_channel";
      channel = channels.find((name) => name === path[1]);
      const layers =
        path[0] === "route_channels"
          ? request.route_channels
          : (request.profile_channels ?? request.document?.profile_channels);
      layer = layers?.[path[1] ?? ""];
      path.splice(0, 2);
    }
    if (path[0] === "thread" && path[1]) {
      const thread = source === "profile" ? (request.thread ?? layer?.thread) : layer?.thread;
      if (!thread || !Object.hasOwn(thread, path[1])) continue;
      const { draft, alerts } = threadContext(request, source, channel, savedOverride);
      // Only a proven format A conflict identifies a dependent setting.
      // An inherited template alone tells us nothing about which field failed.
      const conflict =
        path[1] === "format" && thread.format === "a"
          ? compactConflict(threadStyle(draft, alerts, undefined, channel).settings)
          : undefined;
      return {
        id: alerts?.id ?? "thread",
        field: conflict ?? path[1],
        source,
        channel,
        thread: true,
        code: conflict ? "compact_inherited" : item.code,
      };
    }
    const list =
      path[0] === "changes" ? layer?.changes : path[0] === "blocks" ? layer?.blocks : undefined;
    const id = list?.[Number(path[1])]?.id;
    if (id && path[2] === "settings" && path[3])
      return {
        id,
        field: path[3],
        code: item.code,
        ...(channel && { channel, source }),
      };
  }
  return undefined;
}

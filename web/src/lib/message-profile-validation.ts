// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import type { TFunction } from "i18next";

import type { MessageBlock, MessageProfileDraft, ProfileOverride, Route } from "../api/gen/model";
import { PreviewMessageProfileBody } from "../api/gen/zod/message-profiles/message-profiles.zod";
import { fieldErrorText, isApiError } from "./api";
import { type Channel, type EditorDraft, structure } from "./message-profile-state";

export interface BlockIssue {
  id: string;
  field: string;
  code: string;
}

export function issueText(t: TFunction, code: string) {
  switch (code) {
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
  if (kind !== "alerts") return undefined;
  for (const key of ["order", "resolved_order"]) {
    if (settings[key] === "label" && settings[key + "_label"] === undefined)
      return issue(key + "_label", "name");
  }
  if (
    (settings.format === "a" || settings.format === "b") &&
    typeof settings.template === "string" &&
    /[\r\n]/.test(settings.template)
  )
    return issue("template", "line");
  return undefined;
}

export function validateBlocks(blocks: MessageBlock[]): BlockIssue | undefined {
  for (const block of blocks) {
    const error = blockIssue(block);
    if (error) return error;
  }
  const alerts = blocks.find((b) => b.kind === "alerts" && b.settings.enabled !== false);
  if (!alerts || alerts.settings.format !== "a") return undefined;
  const { labels, annotations, single, label_priority } = alerts.settings;
  const description = blocks.some(
    (b) =>
      b.kind === "description" &&
      b.settings.enabled !== false &&
      b.settings.differences === "per_alert",
  );
  const one =
    labels === undefined ||
    labels === "distinguishing" ||
    stringItems(labels === "selected" ? label_priority : labels).length === 1;
  if (description || single === "all" || !one || stringItems(annotations).length)
    return { id: alerts.id, field: "format", code: "compact" };
  return undefined;
}

const channels: Channel[] = ["mattermost", "slack", "telegram", "bridge"];
export function draftIssue(draft: EditorDraft, route?: Route) {
  const shared = validateBlocks(draft.document.blocks);
  if (shared) return shared;
  if (draft.local) {
    const common = validateBlocks(structure(draft).blocks);
    if (common) return common;
  }
  const root = { document: draft.document };
  for (const channel of channels) {
    if (draft.document.profile_channels?.[channel]) {
      const inherited = validateBlocks(structure(root, undefined, channel).blocks);
      if (inherited) return inherited;
    }
    if (draft.local && draft.document.profile_channels?.[channel]) {
      const local = validateBlocks(structure(draft, undefined, channel).blocks);
      if (local) return local;
    }
    if (route?.message_profile?.route_channels?.[channel]) {
      const effective = validateBlocks(structure(draft, route, channel).blocks);
      if (effective) return effective;
    }
  }
  return undefined;
}

// Resolve the server's JSON pointer in the submitted layer, never against the
// reordered preview. Errors elsewhere remain visible in the editor's report.
export function serverIssue(error: unknown, request: MessageProfileDraft): BlockIssue | undefined {
  if (!isApiError(error) || error.status !== 422) return undefined;
  for (const item of error.errors ?? []) {
    const path = item.pointer
      .replace(/^\/message_profile\//, "/")
      .split("/")
      .slice(1);
    if (path[0] === "document") path.shift();
    let layer: ProfileOverride | undefined = request.document;
    if (path[0] === "route_override") {
      layer = request.route_override;
      path.shift();
    } else if (path[0] === "profile_channels" || path[0] === "route_channels") {
      const layers =
        path[0] === "route_channels" ? request.route_channels : request.document?.profile_channels;
      layer = layers?.[path[1] ?? ""];
      path.splice(0, 2);
    }
    const list =
      path[0] === "changes" ? layer?.changes : path[0] === "blocks" ? layer?.blocks : undefined;
    const id = list?.[Number(path[1])]?.id;
    if (id && path[2] === "settings" && path[3]) return { id, field: path[3], code: item.code };
  }
  return undefined;
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import type {
  AlertGroupStatus,
  MessagePreviewExample,
  MessagePreviewSource,
  MessageProfileDraft,
  PreviewSimulation,
  PreviewThreadEvent,
} from "../api/gen/model";
import { PreviewMessageProfileBody } from "../api/gen/zod/message-profiles/message-profiles.zod";

// Local input deliberately keeps partial numbers and invalid JSON. Neither
// belongs in the saved document or a Destination test.
export interface PreviewFields {
  source: "original" | MessagePreviewExample | "alert_group" | "alertmanager";
  number: string;
  group: string;
  json: string;
  status: AlertGroupStatus | "";
  start: string;
  end: string;
  total: string;
  membership: "original" | "count" | "positions";
  count: string;
  positions: string;
  event: PreviewThreadEvent | "";
}

export const initialFields: PreviewFields = {
  source: "original",
  number: "",
  group: "",
  json: "",
  status: "",
  start: "",
  end: "",
  total: "",
  membership: "original",
  count: "",
  positions: "",
  event: "",
};

export interface PreviewIssue {
  pointer: string;
  reason: "json" | "size" | "field" | "range" | "positions" | "time";
}

type Selection =
  | { request: MessageProfileDraft; issue?: never }
  | { request?: never; issue: PreviewIssue };
const schema = PreviewMessageProfileBody.shape;
const maxBytes = 1 << 20;
const size = (value: string) => new TextEncoder().encode(value).byteLength;
const integer = (text: string) => (/^\d+$/.test(text) ? Number(text) : Number.NaN);
const utc = (text: string) => text + (text.length === 16 ? ":00Z" : "Z");

function path(root: string, segments: PropertyKey[]) {
  return (
    root + segments.map((p) => "/" + String(p).replaceAll("~", "~0").replaceAll("/", "~1")).join("")
  );
}

function invalid(pointer: string, reason: PreviewIssue["reason"] = "field"): Selection {
  return { issue: { pointer, reason } };
}

export function simulatedDraft(root: MessageProfileDraft, input: PreviewFields): Selection {
  const webhook = "/source/alertmanager";
  let source: MessagePreviewSource;
  switch (input.source) {
    case "original":
      return invalid("/source");
    case "alertmanager": {
      if (size(input.json) > maxBytes) return invalid(webhook, "size");
      let body: unknown;
      try {
        body = JSON.parse(input.json);
      } catch {
        return invalid(webhook, "json");
      }
      const parsed = schema.source.unwrap().shape.alertmanager.unwrap().safeParse(body);
      if (!parsed.success) return invalid(path(webhook, parsed.error.issues[0]?.path ?? []));
      if (!parsed.data.alerts.length) return invalid(webhook + "/alerts");
      source = { alertmanager: parsed.data };
      break;
    }
    case "alert_group":
      if (!input.group) return invalid("/source/alert_group_id");
      source = { alert_group_id: input.group };
      break;
    default:
      source = { example: input.source };
  }

  const simulation: PreviewSimulation = {};
  if (input.status) simulation.status = input.status;
  if (input.start) simulation.started_at = utc(input.start);
  if (input.status === "resolved" && input.end) simulation.resolved_at = utc(input.end);
  if (input.total) simulation.alert_count = integer(input.total);
  if (input.event) simulation.event = input.event;
  if (input.membership === "count") simulation.resolved_count = integer(input.count);
  if (input.membership === "positions") {
    // Positions are one-based in the UI, in source order before sorting.
    const indices = input.positions.trim()
      ? input.positions.split(",").map((part) => integer(part.trim()) - 1)
      : [];
    if (
      indices.some((i) => !Number.isSafeInteger(i) || i < 0) ||
      new Set(indices).size !== indices.length
    )
      return invalid("/simulation/resolved_indices", "positions");
    simulation.resolved_indices = indices;
  }
  const checked = schema.simulation.safeParse(simulation);
  if (!checked.success) return invalid(path("/simulation", checked.error.issues[0]?.path ?? []));
  if (
    simulation.started_at &&
    simulation.resolved_at &&
    Date.parse(simulation.resolved_at) < Date.parse(simulation.started_at)
  )
    return invalid("/simulation/resolved_at", "time");
  const exampleTotal = source.example ? (source.example === "mixed_statuses" ? 3 : 1) : undefined;
  const limit = simulation.alert_count ?? source.alertmanager?.alerts.length ?? exampleTotal;
  if (limit !== undefined) {
    if ((simulation.resolved_count ?? 0) > limit)
      return invalid("/simulation/resolved_count", "range");
    if (simulation.resolved_indices?.some((i) => i >= limit))
      return invalid("/simulation/resolved_indices", "range");
  }

  // Only the presentation and target survive a switch from a Timeline
  // sample. Keep the caller's original request intact for a switch back.
  const request: MessageProfileDraft = { ...root, source, simulation };
  delete request.event;
  delete request.timeline_entry_id;
  delete request.republication;
  delete request.alert_group_id;
  delete request.stored_snapshot_id;
  if (size(JSON.stringify(request)) > maxBytes) return invalid("/source", "size");
  return { request };
}

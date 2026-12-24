// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import type {
  MessageBlock,
  MessageProfile,
  MessageProfileDocument,
  ProfileOverride,
  Route,
  RouteInput,
  RouteTemplates,
  TemplatePreviewRequest,
} from "../api/gen/model";
import { channels, editLayer } from "./message-profile-layers";
import {
  type EditorDraft,
  type Sample,
  editorDraft,
  rootDraft,
  structure,
} from "./message-profile-state";
import { newMessageBlock } from "./message-profiles";

export type Slot = keyof RouteTemplates;
export const slots: Slot[] = ["root_message", "line", "ack_timeout_notice"];
export const markup = {
  mattermost: "markdown",
  slack: "mrkdwn",
  telegram: "html",
  bridge: "commonmark",
} as const;

// The create operation accepts either a source or a document. A changed copy
// needs one new set of occurrence IDs, including both sides of every anchor.
function independent(document: MessageProfileDocument): MessageProfileDocument {
  const ids = new Map<string, string>();
  const fresh = (id: string) => {
    let next = ids.get(id);
    if (!next) {
      next = newMessageBlock("custom_text").id;
      ids.set(id, next);
    }
    return next;
  };
  const block = (item: MessageBlock) => ({ ...item, id: fresh(item.id) });
  const copy = (layer: ProfileOverride) => ({
    ...layer,
    blocks: layer.blocks?.map(block),
    order: layer.order?.map(fresh),
    changes: layer.changes?.map((edit) => ({
      ...edit,
      id: fresh(edit.id),
      after: edit.after && fresh(edit.after),
      before: edit.before && fresh(edit.before),
    })),
  });
  return {
    ...document,
    blocks: document.blocks.map(block),
    profile_channels:
      document.profile_channels &&
      Object.fromEntries(
        Object.entries(document.profile_channels).map(([channel, layer]) => [channel, copy(layer)]),
      ),
  };
}

export function hasDifferences(route: Route) {
  const assignment = route.message_profile;
  return (
    route.own_message_labels ||
    route.own_message_layout ||
    !!Object.keys(assignment?.route_override ?? {}).length ||
    !!Object.keys(assignment?.route_channels ?? {}).length
  );
}

export function supportsLocal(profile: MessageProfile, route: Route, slot: Slot) {
  return hasDifferences(route) && profile.system_key !== "compact" && slot !== "ack_timeout_notice";
}

// A legacy Root owns the body. Keep the system frame, independently authored
// Line templates and every hidden block so it can be shown again later.
function replacesBody(item: MessageBlock) {
  return (
    !["heading", "links", "service", "buttons"].includes(item.kind) &&
    !(item.kind === "alerts" && item.settings.template)
  );
}

export function transferDraft(
  profile: MessageProfile,
  route: Route,
  slot: Slot,
  text: string,
  preferLocal: boolean,
): EditorDraft {
  const local = preferLocal && supportsLocal(profile, route, slot);
  let draft: EditorDraft = local
    ? editorDraft(profile, route)
    : { document: independent(profile.document) };
  if (slot === "ack_timeout_notice")
    return { document: { ...draft.document, ack_timeout_notice: text } };
  const before = draft;
  const layer = local ? "route" : "profile";
  const override = local ? "route_channel" : "profile_channel";
  const initial = editLayer(draft, layer, "mattermost");
  const body = newMessageBlock("custom_text");
  const row = { enabled: true, format: "d", template: text };
  if (slot === "line") {
    const alerts = initial.blocks.find((item) => item.kind === "alerts");
    if (alerts) draft = initial.change(alerts.id, row);
    else if (initial.kinds.includes("alerts"))
      draft = initial.add({ ...newMessageBlock("alerts"), settings: row });
  } else {
    for (const item of structure(before).blocks.filter(replacesBody)) {
      if (item.settings.enabled !== false)
        draft = editLayer(draft, layer, "mattermost").change(item.id, { enabled: false });
    }
    draft = editLayer(draft, layer, "mattermost").add({ ...body, settings: { template: text } });
  }
  for (const channel of channels) {
    const target = editLayer(draft, override, channel);
    if (slot === "line") {
      const list = target.alerts;
      if (!list) draft = target.add({ ...newMessageBlock("alerts"), settings: row });
      else if (
        list.settings.template !== text ||
        list.settings.format !== "d" ||
        list.settings.enabled === false
      )
        draft = target.change(list.id, row);
      continue;
    }
    // A channel can supply just a Line template and inherit the old common
    // visibility. Hiding an ordinary common list must not hide that Line.
    const previous = structure(before, undefined, channel).blocks.find(
      (item) => item.kind === "alerts",
    );
    if (
      previous?.settings.template &&
      previous.settings.enabled !== false &&
      target.alerts?.settings.enabled === false
    )
      draft = target.change(previous.id, { enabled: true });
    for (const item of target.blocks) {
      if (item.id !== body.id && item.settings.enabled !== false && replacesBody(item))
        draft = editLayer(draft, override, channel).change(item.id, { enabled: false });
    }
    draft = editLayer(draft, override, channel).change(body.id, { format: markup[channel] });
  }
  return draft;
}

// A match allows offering a fresh comparison. It never authorizes a write.
export function carriesTemplate(draft: EditorDraft, slot: Slot, text: string) {
  if (slot === "ack_timeout_notice") return draft.document.ack_timeout_notice === text;
  return channels.every((channel) =>
    structure(draft, undefined, channel).blocks.some(
      ({ kind, settings }) =>
        settings.enabled !== false &&
        settings.template === text &&
        (slot === "line"
          ? kind === "alerts" && settings.format === "d"
          : kind === "custom_text" && settings.format === markup[channel]),
    ),
  );
}

export function comparisonRequests(
  profile: MessageProfile,
  route: Route,
  draft: EditorDraft,
  slot: Slot,
  sample: Sample,
) {
  // previewTemplate chooses snapshots when given just a Route. Both sides use
  // the same example without it, or the same explicit group on this Route.
  const context = sample.groupId ? route : undefined;
  const old: TemplatePreviewRequest = {
    kind: slot,
    template: route.policy.templates[slot] ?? "",
    format: markup[sample.channel],
    language: sample.language,
    ...(context && { route_id: context.id, alert_group_id: sample.groupId }),
    ...(sample.destinationId && { destination_id: sample.destinationId }),
  };
  const next = rootDraft(profile, draft, sample, context);
  // A route_id carries context alone. Preview the proposed assignment, never
  // retained edits from an unrelated parent with different block IDs.
  next.route_override = draft.local;
  next.route_channels = draft.channels;
  if (slot === "ack_timeout_notice") next.event = "ack_timeout";
  return { old, next };
}

export function routeTransferInput(
  route: Route,
  action: { disable: Slot } | { assign: string },
): RouteInput {
  const { name, matchers, group_key, policy } = route;
  return "disable" in action
    ? { name, matchers, group_key, policy: { ...policy, templates: { [action.disable]: null } } }
    : { name, matchers, group_key, policy, message_profile: { profile_id: action.assign } };
}

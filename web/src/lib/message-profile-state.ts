// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Authoring uses the stored layers. Only the preview response is authoritative
// for effective values and diagnostics. Its flattened blocks are never saved.
import { hashKey } from "@tanstack/react-query";

import type {
  BlockSource,
  Language,
  LifecycleEvent,
  MessageBlock,
  MessageProfile,
  MessageProfileDocument,
  MessageProfileDraft,
  MessageProfileDraftChannel,
  ProfileChannels,
  ProfileLayer,
  ProfileOverride,
  ProfileSources,
  Route,
  RouteInput,
} from "../api/gen/model";

export type Channel = MessageProfileDraftChannel;

export interface EditorDraft {
  document: MessageProfileDocument;
  local?: ProfileOverride;
  channels?: ProfileChannels;
}

export interface Sample {
  channel: Channel;
  language: Language;
  // An empty string previews without a Destination. Null requires a new choice.
  destinationId: string | null;
  destinationEtag?: string;
  groupId: string;
  event?: LifecycleEvent | "republication";
  entry?: string;
}

export function assignedProfile(route: Route, defaultId: string): string | undefined {
  // Servers omit the entire presentation if it is not available to this reader.
  if (!route.message_profile) return undefined;
  return route.message_profile.profile_id ?? defaultId;
}

export function editorDraft(profile: MessageProfile, route?: Route): EditorDraft {
  const assignment = route?.message_profile;
  return {
    document: profile.document,
    local: assignment?.route_override,
    channels: assignment?.route_channels,
  };
}

export function rootDraft(
  profile: MessageProfile,
  draft: EditorDraft,
  sample: Sample,
  route?: Route,
): MessageProfileDraft {
  // Keep thread and profile_channels inside document. A top-level copy would
  // replace either section in its entirety. The Route ID supplies no settings.
  return {
    profile_id: profile.id,
    profile_etag: profile.etag,
    document: draft.document,
    ...(route && {
      route_id: route.id,
      route_etag: route.etag,
      route_override: draft.local,
      route_channels: draft.channels ?? route.message_profile?.route_channels,
    }),
    channel: sample.channel,
    language: sample.language,
    ...(sample.destinationId && {
      destination_id: sample.destinationId,
      destination_etag: sample.destinationEtag,
    }),
    ...(sample.groupId && { alert_group_id: sample.groupId }),
  };
}

export function previewDraft(root: MessageProfileDraft, sample: Sample): MessageProfileDraft {
  if (!sample.event) return root;
  if (sample.event === "republication") return { ...root, republication: true };
  return {
    ...root,
    event: sample.event,
    ...(sample.groupId && sample.entry && { timeline_entry_id: sample.entry }),
  };
}

export function routeOrderInput(
  route: Route,
  local?: ProfileOverride,
  channels?: ProfileChannels,
): RouteInput {
  const { name, matchers, group_key, policy } = route;
  // Each supplied section is replaced as a whole. Never submit an unrelated
  // layer or erase the assignment when only a channel has changed.
  const before = route.message_profile;
  const byChannel = channels && hashKey([channels]) !== hashKey([before?.route_channels ?? {}]);
  const common = !byChannel || hashKey([local]) !== hashKey([before?.route_override]);
  return {
    name,
    matchers,
    group_key,
    policy,
    message_profile: {
      ...(common && { route_override: local ?? {} }),
      ...(byChannel && { route_channels: channels }),
    },
  };
}

export function movable(block: MessageBlock) {
  return !["heading", "service", "buttons"].includes(block.kind);
}

const repeatable = ["information", "labels", "annotations", "custom_text"];

export function availableKinds(document: MessageProfileDocument) {
  const blocks = [
    ...document.blocks,
    ...Object.values(document.profile_channels ?? {}).flatMap((layer) => layer.blocks ?? []),
  ];
  return [
    "summary",
    "description",
    "information",
    "labels",
    "annotations",
    "alerts",
    "links",
    "custom_text",
    "service",
    "buttons",
  ].filter((kind) => repeatable.includes(kind) || !blocks.some((block) => block.kind === kind));
}

export function addBlock(draft: EditorDraft, block: MessageBlock): EditorDraft {
  if (!availableKinds(draft.document).includes(block.kind)) return draft;
  const blocks = [...draft.document.blocks];
  const at = blocks.findIndex(
    (b) => block.kind !== "buttons" && (b.kind === "buttons" || b.kind === "service"),
  );
  blocks.splice(at < 0 ? blocks.length : at, 0, block);
  return { ...draft, document: { ...draft.document, blocks } };
}

export function referencedBlock(document: MessageProfileDocument, id: string) {
  return Object.values(document.profile_channels ?? {}).some(
    (layer) =>
      layer.order?.includes(id) ||
      layer.changes?.some((change) => [change.id, change.after, change.before].includes(id)),
  );
}

export function removeBlock(draft: EditorDraft, id: string): EditorDraft {
  if (referencedBlock(draft.document, id)) return draft;
  const blocks = draft.document.blocks.filter(
    (block) => block.id !== id || block.kind === "heading",
  );
  return blocks.length === draft.document.blocks.length
    ? draft
    : { ...draft, document: { ...draft.document, blocks } };
}

export type Settings = MessageBlock["settings"];

// Undefined is a reset. The API replaces the supplied layer, so deleting one
// key restores its parent without materialising any other inherited value.
export function applySettings(settings: Settings, patch: Settings) {
  const next = { ...settings, ...patch };
  for (const key of Object.keys(patch)) {
    if (patch[key] === undefined) delete next[key];
  }
  return next;
}

export function changeSettings(
  layer: ProfileOverride,
  id: string,
  patch: Settings,
): ProfileOverride {
  const next = { ...layer };
  const local = layer.blocks?.some((block) => block.id === id);
  if (local) {
    next.blocks = layer.blocks?.map((block) =>
      block.id === id ? { ...block, settings: applySettings(block.settings, patch) } : block,
    );
  }
  const changes = [...(layer.changes ?? [])];
  const index = changes.findIndex((change) => change.id === id);
  if (local && index < 0) return next;
  const change = { ...changes[index], id };
  const settings = applySettings(
    change.settings ?? {},
    local ? Object.fromEntries(Object.keys(patch).map((key) => [key, undefined])) : patch,
  );
  if (Object.keys(settings).length) change.settings = settings;
  else delete change.settings;
  const reset = change.reset?.filter((key) => !Object.hasOwn(patch, key));
  if (reset?.length) change.reset = reset;
  else delete change.reset;
  if (change.settings || change.reset || change.after || change.before) {
    changes[index < 0 ? changes.length : index] = change;
  } else if (index >= 0) changes.splice(index, 1);
  if (changes.length) next.changes = changes;
  else delete next.changes;
  return next;
}

export function editSettings(
  draft: EditorDraft,
  route: boolean,
  id: string,
  patch: Settings,
): EditorDraft {
  if (route) {
    const local = changeSettings(draft.local ?? {}, id, patch);
    return { ...draft, local: Object.keys(local).length ? local : undefined };
  }
  const blocks = draft.document.blocks.map((block) =>
    block.id === id ? { ...block, settings: applySettings(block.settings, patch) } : block,
  );
  return { ...draft, document: { ...draft.document, blocks } };
}

export interface Structure {
  blocks: MessageBlock[];
  sources: BlockSource[];
}

// Mirror the server's merge for immediate feedback and for a reader without
// preview permission. Each newly inherited run follows its closest predecessor.
function mergeOrder(parent: string[], local: string[], order: string[]) {
  const pinned = new Set(order);
  const result = [...order];
  const anchor = parent.find((id) => pinned.has(id));
  let at = anchor ? result.indexOf(anchor) : result.length;
  for (const id of parent) {
    if (pinned.has(id)) {
      at = result.indexOf(id) + 1;
    } else {
      result.splice(at++, 0, id);
    }
  }
  return [...result, ...local.filter((id) => !pinned.has(id))];
}

function overlay(base: Structure, layer: ProfileLayer, edits?: ProfileOverride): Structure {
  if (!edits) return base;
  const additions = edits.blocks ?? [];
  const blocks = [...base.blocks, ...additions];
  const sources = new Map(base.sources.map((source) => [source.id, source]));
  const byId = new Map(blocks.map((block) => [block.id, block]));
  for (const block of additions) {
    sources.set(block.id, {
      id: block.id,
      presence: layer,
      position: layer,
      settings: Object.fromEntries(Object.keys(block.settings).map((key) => [key, layer])),
    });
  }
  const middle = mergeOrder(
    base.blocks.filter(movable).map((b) => b.id),
    additions.filter(movable).map((b) => b.id),
    edits.order ?? [],
  );
  for (const id of edits.order ?? []) {
    const source = sources.get(id);
    if (source) source.position = layer;
  }
  const moves = new Map<string, { after?: string; before?: string }>();
  for (const edit of edits.changes ?? []) {
    const block = byId.get(edit.id);
    const source = sources.get(edit.id);
    if (!block || !source) continue;
    const settings = { ...block.settings };
    for (const [key, value] of Object.entries(edit.settings ?? {})) {
      if (edit.reset?.includes(key)) continue;
      settings[key] = value;
      source.settings[key] = layer;
    }
    byId.set(edit.id, { ...block, settings });
    if (edit.after || edit.before) {
      moves.set(edit.id, edit);
      source.position = layer;
    }
  }
  function place(id: string) {
    const move = moves.get(id);
    if (!move) return;
    moves.delete(id);
    const after = move.after && middle.includes(move.after) ? move.after : undefined;
    const anchor = after ?? move.before;
    if (anchor) place(anchor);
    const index = middle.indexOf(id);
    if (index < 0) return;
    middle.splice(index, 1);
    const target = anchor ? middle.indexOf(anchor) : -1;
    middle.splice(target < 0 ? middle.length : target + (after ? 1 : 0), 0, id);
  }
  for (const id of moves.keys()) place(id);
  const fixed = (kind: string) => blocks.filter((b) => b.kind === kind).map((b) => b.id);
  const ids = [...fixed("heading"), ...middle, ...fixed("service"), ...fixed("buttons")];
  return {
    blocks: ids.flatMap((id) => byId.get(id) ?? []),
    sources: ids.flatMap((id) => sources.get(id) ?? []),
  };
}

export function structure(draft: EditorDraft, route?: Route, channel?: Channel): Structure {
  const document = draft.document;
  const profile = overlay({ blocks: [], sources: [] }, "profile", { blocks: document.blocks });
  const shared = channel
    ? overlay(profile, "profile_channel", document.profile_channels?.[channel])
    : profile;
  const local = overlay(shared, "route", draft.local);
  return channel
    ? overlay(
        local,
        "route_channel",
        (draft.channels ?? route?.message_profile?.route_channels)?.[channel],
      )
    : local;
}

// The Thread has its own sequence of sparse edits, including its own
// visibility. Unpinned settings follow the final Alerts block. Keep only
// explicit Thread sources here so inherited Root settings stay identifiable.
export function threadStyle(
  draft: EditorDraft,
  alerts?: MessageBlock,
  route?: Route,
  channel?: Channel,
) {
  const settings = { ...alerts?.settings };
  delete settings.enabled;
  const sources: ProfileSources = {};
  const apply = (layer: ProfileLayer, override?: ProfileOverride) => {
    for (const [key, value] of Object.entries(override?.thread ?? {})) {
      if (override?.reset_thread?.includes(key)) continue;
      settings[key] = value;
      sources[key] = layer;
    }
  };
  apply("profile", draft.document);
  if (channel) apply("profile_channel", draft.document.profile_channels?.[channel]);
  apply("route", draft.local);
  if (channel)
    apply("route_channel", (draft.channels ?? route?.message_profile?.route_channels)?.[channel]);
  return { settings, sources };
}

// Explicitly replacing the common order supersedes position anchors in this
// layer alone. Retain every setting, reset, added block and Thread difference.
export function withOrder(layer: ProfileOverride | undefined, order?: string[]): ProfileOverride {
  const { order: _previous, changes, ...rest } = layer ?? {};
  const retained = changes
    ?.map(({ before: _before, after: _after, ...change }) => change)
    .filter((change) => change.settings !== undefined || change.reset !== undefined);
  return {
    ...rest,
    ...(order && { order }),
    ...(retained?.length && { changes: retained }),
  };
}

export function resetOrder(draft: EditorDraft): EditorDraft {
  const local = withOrder(draft.local);
  return { ...draft, local: Object.keys(local).length ? local : undefined };
}

export function hasOrder(layer?: ProfileOverride) {
  return !!layer?.order?.length || !!layer?.changes?.some((edit) => edit.before || edit.after);
}

// A shared move edits the document before any channel or Route layer.
// A Route move starts from its inherited order for the selected channel,
// excluding additions that cannot be referenced in a common order.
export function editableBlocks(draft: EditorDraft, routeOrder: boolean, channel?: Channel) {
  if (!routeOrder) return [...draft.document.blocks];
  const ids = new Set([...draft.document.blocks, ...(draft.local?.blocks ?? [])].map((b) => b.id));
  return structure({ ...draft, channels: undefined }, undefined, channel).blocks.filter((b) =>
    ids.has(b.id),
  );
}

export function moveBlock(
  draft: EditorDraft,
  routeOrder: boolean,
  id: string,
  offset: -1 | 1,
  channel?: Channel,
): EditorDraft {
  const blocks = editableBlocks(draft, routeOrder, channel);
  const from = blocks.findIndex((b) => b.id === id);
  const to = from + offset;
  const block = blocks[from];
  const neighbor = blocks[to];
  if (!block || !neighbor || !movable(block) || !movable(neighbor)) return draft;
  blocks[from] = neighbor;
  blocks[to] = block;
  if (routeOrder) {
    return {
      ...draft,
      local: withOrder(
        draft.local,
        blocks.filter(movable).map((b) => b.id),
      ),
    };
  }
  return { ...draft, document: { ...draft.document, blocks } };
}

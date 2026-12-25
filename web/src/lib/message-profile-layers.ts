// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import type { MessageBlock, ProfileLayer, ProfileOverride } from "../api/gen/model";
import {
  type Channel,
  type EditorDraft,
  type Settings,
  addBlock,
  applySettings,
  availableKinds,
  changeSettings,
  editableBlocks,
  editSettings,
  movable,
  moveBlock,
  referencedBlock,
  removeBlock,
  structure,
  threadStyle,
  withOrder,
} from "./message-profile-state";

export const channels: Channel[] = ["mattermost", "telegram", "slack", "bridge"];

function nonempty(layer: ProfileOverride) {
  return Object.keys(layer).length ? layer : undefined;
}

function updateThread(layer: ProfileOverride, patch?: Settings) {
  const next = { ...layer };
  const thread = patch && applySettings(layer.thread ?? {}, patch);
  if (thread && Object.keys(thread).length) next.thread = thread;
  else delete next.thread;
  const reset = patch && next.reset_thread?.filter((key) => !Object.hasOwn(patch, key));
  if (reset?.length) next.reset_thread = reset;
  else delete next.reset_thread;
  return next;
}

function withoutBlock(layer: ProfileOverride, id: string) {
  const next = { ...layer };
  const blocks = next.blocks?.filter((block) => block.id !== id);
  if (blocks?.length) next.blocks = blocks;
  else delete next.blocks;
  const order = next.order?.filter((key) => key !== id);
  if (order?.length) next.order = order;
  else delete next.order;
  const changes = next.changes?.filter((edit) => edit.id !== id);
  if (changes?.length) next.changes = changes;
  else delete next.changes;
  return next;
}

// Resolve only through the layer being edited. The preview resolves all four.
// A Route common edit may reference shared IDs but never channel-only additions.
export function editLayer(draft: EditorDraft, layer: ProfileLayer, channel: Channel) {
  const { document, local } = draft;
  const profile = layer === "profile";
  const common = profile || layer === "route";
  const route = layer === "route" || layer === "route_channel";
  const overrides = route ? draft.channels : document.profile_channels;
  const current: ProfileOverride | undefined = common
    ? route
      ? local
      : document
    : overrides?.[channel];
  const target = {
    document,
    local: route ? local : undefined,
    channels: layer === "route_channel" ? draft.channels : undefined,
  };
  const context = profile ? undefined : channel;
  const resolved = structure(target, undefined, context);
  const blocks = layer === "route" ? editableBlocks(target, true, channel) : resolved.blocks;
  const alerts = resolved.blocks.find((item) => item.kind === "alerts");
  const links = resolved.blocks.find((item) => item.kind === "links");
  const thread = threadStyle(target, alerts, undefined, context);
  const candidates = common
    ? [
        ...document.blocks,
        ...(route ? (local?.blocks ?? []) : []),
        ...channels.flatMap((name) => [
          ...(document.profile_channels?.[name]?.blocks ?? []),
          ...(route ? (draft.channels?.[name]?.blocks ?? []) : []),
        ]),
      ]
    : blocks;
  const kinds = availableKinds({ blocks: candidates });
  function replace(next: ProfileOverride): EditorDraft {
    if (profile) return { ...draft, document: { ...document, thread: next.thread } };
    if (common) return { ...draft, local: nonempty(next) };
    const changed = { ...overrides };
    if (nonempty(next)) changed[channel] = next;
    else delete changed[channel];
    // An empty replacement explicitly clears a previously stored Route map.
    if (route) return { ...draft, channels: changed };
    return {
      ...draft,
      document: {
        ...document,
        profile_channels: Object.keys(changed).length ? changed : undefined,
      },
    };
  }
  return {
    blocks,
    sources: resolved.sources,
    layer,
    current,
    alerts,
    links,
    thread,
    kinds,
    changeThread: (patch?: Settings) => replace(updateThread(current ?? {}, patch)),
    change: (id: string, patch: Settings) =>
      common
        ? editSettings(draft, route, id, patch)
        : replace(changeSettings(current ?? {}, id, patch)),
    add(block: MessageBlock) {
      if (!kinds.includes(block.kind)) return draft;
      if (profile) return addBlock(draft, block);
      return replace({ ...current, blocks: [...(current?.blocks ?? []), block] });
    },
    owns: (id: string) => current?.blocks?.some((block) => block.id === id) === true,
    referenced: (id: string) =>
      common && referencedBlock({ blocks: [], profile_channels: overrides }, id),
    remove: (id: string) =>
      profile ? removeBlock(draft, id) : replace(withoutBlock(current ?? {}, id)),
    resetOrder: () => replace(withOrder(current)),
    move(id: string, offset: -1 | 1) {
      if (common) return moveBlock(draft, route, id, offset, channel);
      const order = blocks.filter(movable).map((item) => item.id);
      const from = order.indexOf(id);
      const other = order[from + offset];
      if (from < 0 || !other) return draft;
      order[from] = other;
      order[from + offset] = id;
      return replace(withOrder(current, order));
    },
  };
}

export type LayerEditor = ReturnType<typeof editLayer>;

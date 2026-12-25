// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Authoring uses the stored layers. Only the preview response is authoritative
// for effective values and diagnostics. Its flattened blocks are never saved.
import type {
  BlockSource,
  Language,
  MessageBlock,
  MessageProfile,
  MessageProfileDocument,
  MessageProfileDraft,
  MessageProfileDraftChannel,
  ProfileLayer,
  ProfileOverride,
  Route,
  RouteInput,
} from "../api/gen/model";

export type Channel = MessageProfileDraftChannel;

export interface EditorDraft {
  document: MessageProfileDocument;
  local?: ProfileOverride;
}

export interface Sample {
  channel: Channel;
  language: Language;
  // An empty string previews without a Destination. Null requires a new choice.
  destinationId: string | null;
  destinationEtag?: string;
  groupId: string;
}

export function assignedProfile(route: Route, defaultId: string): string | undefined {
  // Servers omit the entire presentation if it is not available to this reader.
  if (!route.message_profile) return undefined;
  return route.message_profile.profile_id ?? defaultId;
}

export function editorDraft(profile: MessageProfile, route?: Route): EditorDraft {
  return { document: profile.document, local: route?.message_profile?.route_override };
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
      route_channels: route.message_profile?.route_channels,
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

export function routeOrderInput(route: Route, local?: ProfileOverride): RouteInput {
  const { name, matchers, group_key, policy } = route;
  // Only the edited common layer is replaced. Leave the profile choice, channel
  // differences, legacy layout and labels untouched, including on Default.
  return { name, matchers, group_key, policy, message_profile: { route_override: local ?? {} } };
}

export function movable(block: MessageBlock) {
  return !["heading", "service", "buttons"].includes(block.kind);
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
    ? overlay(local, "route_channel", route?.message_profile?.route_channels?.[channel])
    : local;
}

// Explicitly replacing the common order supersedes position anchors in this
// layer alone. Retain every setting, reset, added block and Thread difference.
function withOrder(layer: ProfileOverride | undefined, order?: string[]): ProfileOverride {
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
  return structure(draft, undefined, channel).blocks.filter((b) => ids.has(b.id));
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

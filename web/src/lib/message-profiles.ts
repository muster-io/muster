// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The shell reads Me for every active session. Subscribe to that same read, including
// changes after activation. A session alone says nothing about server readiness.

import { useQuery } from "@tanstack/react-query";
import type { TFunction } from "i18next";

import {
  getListMessageProfilesQueryKey,
  listMessageProfiles,
} from "../api/gen/endpoints/message-profiles/message-profiles";
import { useGetMe } from "../api/gen/endpoints/profile/profile";
import { getListTeamsQueryKey, listTeams } from "../api/gen/endpoints/teams/teams";
import type {
  Me,
  MessageBlock,
  MessageProfileDocument,
  MessageProfileDraft,
  Permission,
  ProfileOverride,
  Route,
  Session,
} from "../api/gen/model";
import { isApiError, problemText, useSession } from "./api";
import { registerHint } from "./live";

export function useMessageProfilesReady(): boolean | undefined {
  const me = useGetMe({ query: { enabled: false } });
  if (me.isPending) return undefined;
  return profileReadData(me)?.message_profiles_ready === true;
}

// Both reads must still describe this User. The server rechecks permissions on
// sources of earlier operations which the client cannot reconstruct from a slot.
export function messageTestAccess(
  session: Pick<Session, "state" | "user" | "permissions"> | null,
  me: Pick<Me, "user" | "permissions" | "message_tests_ready"> | undefined,
  draft: MessageProfileDraft,
) {
  if (
    session?.state !== "active" ||
    me?.message_tests_ready !== true ||
    me.user?.id !== session.user.id
  )
    return false;
  const required: Permission[] = ["destinations:test", "destinations:read", "templates:preview"];
  if (draft.profile_id) required.push("message-profiles:read");
  if (draft.route_id) required.push("routes:read");
  if (draft.alert_group_id || draft.source?.alert_group_id || draft.stored_snapshot_id)
    required.push("alert-groups:read", "alerts:read");
  if (draft.stored_snapshot_id) required.push("stored-snapshots:read");
  if (
    (draft.document && needsLinkRules(draft.document)) ||
    (draft.route_override && referencesRules(draft.route_override)) ||
    Object.values(draft.profile_channels ?? {}).some(referencesRules) ||
    Object.values(draft.route_channels ?? {}).some(referencesRules)
  )
    required.push("link-rules:read");
  return required.every((p) => session.permissions.includes(p) && me.permissions.includes(p));
}

export function useMessageTestAccess(draft: MessageProfileDraft) {
  const session = useSession();
  const me = useGetMe({ query: { enabled: false } });
  // A failed refetch can leave a previously successful response in the cache.
  return me.isSuccess && !me.failureCount && messageTestAccess(session, me.data, draft);
}

// An older server will not start supporting the operation on a focus or live hint.
// An explicit refetch still works on a disabled query.
export function profileUnsupported(error: unknown) {
  return isApiError(error) && error.status === 501;
}

// Keep an editor mounted through a transient failure. Never keep showing data on
// a refusal, a removed profile or an unsupported operation.
export function profileReadData<T>(read: { data: T | undefined; error: unknown }): T | undefined {
  if (isApiError(read.error) && (read.error.status < 500 || read.error.status === 501))
    return undefined;
  return read.data;
}

export function profileProblem(t: TFunction, error: unknown): string {
  if (isApiError(error)) {
    if (error.status === 501) return t("messageProfiles.unavailable");
    if (error.code === "profile_impact_required") return t("messageProfiles.impact");
  }
  return problemText(t, error);
}

// Both selectors must include choices past the first cursor. Retain the catalogue's
// default alongside its summaries so readers need no Organization settings request.
export async function allPages<P extends { items: unknown[]; next_cursor: string | null }>(
  read: (cursor?: string) => Promise<P>,
): Promise<P> {
  const first = await read();
  const items = [...first.items];
  let cursor = first.next_cursor;
  while (cursor !== null) {
    const page = await read(cursor);
    items.push(...page.items);
    cursor = page.next_cursor;
  }
  return { ...first, items, next_cursor: null };
}

registerHint("organization", () => [getListMessageProfilesQueryKey()]);

export function useProfileCatalogue(enabled: boolean) {
  return useQuery({
    queryKey: [...getListMessageProfilesQueryKey(), "all"],
    queryFn: ({ signal }) =>
      allPages((cursor) => listMessageProfiles({ limit: 500, cursor }, { signal })),
    enabled: (query) => enabled && !profileUnsupported(query.state.error),
    retry: false,
  });
}

export function useProfileTeams(enabled: boolean) {
  return useQuery({
    queryKey: [...getListTeamsQueryKey(), "all"],
    queryFn: ({ signal }) => allPages((cursor) => listTeams({ limit: 500, cursor }, { signal })),
    enabled,
    retry: false,
  });
}

export function referencesRules(layer: ProfileOverride): boolean {
  return (
    layer.blocks?.some(
      ({ settings }) => Array.isArray(settings.rules) && settings.rules.length > 0,
    ) === true ||
    layer.changes?.some(
      ({ settings, reset }) =>
        !reset?.includes("rules") && Array.isArray(settings?.rules) && settings.rules.length > 0,
    ) === true
  );
}

/** A copy and a rename both validate the whole document, including channel overrides. */
export function needsLinkRules(document: MessageProfileDocument): boolean {
  return (
    referencesRules(document) ||
    Object.values(document.profile_channels ?? {}).some(referencesRules)
  );
}

type Usage = { explicit: string[]; inherited: string[] };

/** An omitted Route presentation is unavailable. It cannot be counted as inheritance. */
export function profileUsage(routes: Pick<Route, "name" | "message_profile">[], defaultId: string) {
  const usage = new Map<string, Usage>();
  for (const route of routes) {
    if (route.message_profile === undefined) return undefined;
    const id = route.message_profile.profile_id ?? defaultId;
    const entry: Usage = usage.get(id) ?? { explicit: [], inherited: [] };
    if (route.message_profile.profile_id == null) entry.inherited.push(route.name);
    else entry.explicit.push(route.name);
    usage.set(id, entry);
  }
  return usage;
}

/** Each random byte supplies five bits of a fresh occurrence ID. */
export function newMessageBlock(kind: string): MessageBlock {
  const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";
  const id =
    "MB" +
    Array.from(crypto.getRandomValues(new Uint8Array(12)), (n) => alphabet.charAt(n & 31)).join("");
  return { id, kind, settings: {} };
}

export function blankProfile(): MessageProfileDocument {
  return { blocks: [newMessageBlock("heading")] };
}

export function blockName(t: TFunction, block: MessageBlock): string {
  switch (block.kind) {
    case "heading":
      return t("messageProfiles.blocks.heading");
    case "summary":
      return t("messageProfiles.blocks.summary");
    case "description":
      return t("messageProfiles.blocks.description");
    case "information":
      return t("messageProfiles.blocks.information");
    case "labels":
      if (block.settings.source === "group") return t("messageProfiles.blocks.groupLabels");
      if (block.settings.source === "common") return t("messageProfiles.blocks.commonLabels");
      if (block.settings.source === "route") return t("blockOptions.routeLabels");
      return t("messageProfiles.blocks.labels");
    case "annotations":
      return t("messageProfiles.blocks.annotations");
    case "alerts":
      return t("messageProfiles.blocks.alerts");
    case "links":
      return t("messageProfiles.blocks.links");
    case "custom_text":
      return t("messageProfiles.blocks.text");
    case "service":
      return t("messageProfiles.blocks.service");
    case "buttons":
      return t("messageProfiles.blocks.buttons");
    default:
      return block.kind;
  }
}

// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { onlineManager, type QueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useRef } from "react";

import {
  getGetMessageProfileQueryKey,
  getListMessageProfilesQueryKey,
  getMessageProfile,
  listMessageProfiles,
  updateMessageProfile,
} from "../api/gen/endpoints/message-profiles/message-profiles";
import {
  getGetRouteQueryKey,
  getListRoutesQueryKey,
  getRoute,
  updateRoute,
} from "../api/gen/endpoints/routes/routes";
import type { MessageProfile, Route } from "../api/gen/model";
import { ApiError } from "./api";
import { type EditorDraft, assignedProfile, routeOrderInput } from "./message-profile-state";

export interface Parents {
  profile: MessageProfile;
  route?: Route;
}

export class ProfileOffline extends Error {}

// Capture the lifetime at the click, before TanStack enters mutationFn.
// A test belongs to one sample and a save to one mounted, writable editor.
export function useProfileCheck(active = true) {
  const checking = useRef<AbortController | null>(null);
  useLayoutEffect(() => {
    if (!active) return undefined;
    const unsubscribe = onlineManager.subscribe((online) => {
      if (!online) checking.current?.abort(new ProfileOffline());
    });
    return () => {
      unsubscribe();
      checking.current?.abort();
    };
  }, [active]);
  return () => {
    checking.current?.abort();
    const check = new AbortController();
    checking.current = check;
    if (!onlineManager.isOnline()) check.abort(new ProfileOffline());
    return check.signal;
  };
}

export function refreshParents(client: QueryClient, { profile, route }: Parents) {
  void client.invalidateQueries({ queryKey: getListMessageProfilesQueryKey() });
  void client.invalidateQueries({ queryKey: getGetMessageProfileQueryKey(profile.id) });
  void client.invalidateQueries({ queryKey: getListRoutesQueryKey() });
  if (route) void client.invalidateQueries({ queryKey: getGetRouteQueryKey(route.id) });
}

/** Neither Route nor profile ETag changes when a clean inheritor switches
 * because the Organization chose a different default. Re-read that choice too.
 * Send the original ETags to the server even after these checks. */
export async function checkParents(parents: Parents, signal: AbortSignal) {
  signal.throwIfAborted();
  const { profile, route } = parents;
  const [current, latest, catalogue] = await Promise.all([
    getMessageProfile(profile.id, { signal }),
    route ? getRoute(route.id, { signal }) : undefined,
    route && route.message_profile?.profile_id == null
      ? listMessageProfiles({ limit: 1 }, { signal })
      : undefined,
  ]);
  signal.throwIfAborted();
  if (
    current.etag !== profile.etag ||
    (route &&
      (!latest ||
        latest.etag !== route.etag ||
        assignedProfile(latest, catalogue?.default_message_profile_id ?? "") !== profile.id))
  ) {
    throw new ApiError(412, {}, undefined);
  }
}

export async function saveOrder(
  client: QueryClient,
  parents: Parents,
  draft: EditorDraft,
  routeMode: boolean,
  signal: AbortSignal,
): Promise<Parents> {
  await checkParents(parents, signal);
  signal.throwIfAborted();
  const { profile, route } = parents;
  if (routeMode && route) {
    const updated = await updateRoute(route.id, routeOrderInput(route, draft.local), {
      headers: { "If-Match": route.etag },
    });
    const queryKey = getGetRouteQueryKey(route.id);
    await client.cancelQueries({ queryKey });
    client.setQueryData(queryKey, updated);
    void client.invalidateQueries({ queryKey: getListRoutesQueryKey() });
    return { profile, route: updated };
  }
  const updated = await updateMessageProfile(
    profile.id,
    { document: draft.document },
    {
      headers: { "If-Match": profile.etag },
    },
  );
  const queryKey = getGetMessageProfileQueryKey(profile.id);
  await client.cancelQueries({ queryKey });
  client.setQueryData(queryKey, updated);
  void client.invalidateQueries({ queryKey: getListMessageProfilesQueryKey() });
  void client.invalidateQueries({ queryKey: getListRoutesQueryKey() });
  return { profile: updated, route };
}

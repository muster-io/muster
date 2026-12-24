// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { hashKey, onlineManager, type QueryClient, type QueryKey } from "@tanstack/react-query";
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
  profileKey?: QueryKey;
  routeKey?: QueryKey;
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

// A direct link may use a different spelling of a public_id. Keep the key
// returned by the active read in sync with links built from the API response.
function readKeys(canonical: QueryKey, active?: QueryKey) {
  return active && hashKey(active) !== hashKey(canonical) ? [canonical, active] : [canonical];
}

export function refreshParents(client: QueryClient, parents: Parents) {
  const { profile, route, profileKey, routeKey } = parents;
  void client.invalidateQueries({ queryKey: getListMessageProfilesQueryKey() });
  void client.invalidateQueries({ queryKey: getListRoutesQueryKey() });
  for (const queryKey of readKeys(getGetMessageProfileQueryKey(profile.id), profileKey)) {
    void client.invalidateQueries({ queryKey });
  }
  if (route) {
    for (const queryKey of readKeys(getGetRouteQueryKey(route.id), routeKey)) {
      void client.invalidateQueries({ queryKey });
    }
  }
}

async function cacheSaved(client: QueryClient, keys: QueryKey[], updated: MessageProfile | Route) {
  await Promise.all(keys.map((queryKey) => client.cancelQueries({ queryKey })));
  for (const queryKey of keys) client.setQueryData(queryKey, updated);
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
    await cacheSaved(client, readKeys(getGetRouteQueryKey(route.id), parents.routeKey), updated);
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
  await cacheSaved(
    client,
    readKeys(getGetMessageProfileQueryKey(profile.id), parents.profileKey),
    updated,
  );
  void client.invalidateQueries({ queryKey: getListMessageProfilesQueryKey() });
  void client.invalidateQueries({ queryKey: getListRoutesQueryKey() });
  return { profile: updated, route };
}

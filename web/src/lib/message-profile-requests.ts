// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { hashKey, onlineManager, type QueryClient, type QueryKey } from "@tanstack/react-query";
import { useLayoutEffect, useRef } from "react";

import { getDestination } from "../api/gen/endpoints/destinations/destinations";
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
import type { MessageProfile, MessageProfileDraft, Route, RouteInput } from "../api/gen/model";
import { ApiError, isApiError, isStale } from "./api";
import { assignedProfile } from "./message-profile-state";

export interface Parents {
  profile: MessageProfile;
  route?: Route;
  profileKey?: QueryKey;
  routeKey?: QueryKey;
}

export class ProfileOffline extends Error {}
export class DestinationChanged extends Error {}

// A Route keeps its ETag when a Destination changes address. Check the choice
// at the click and still send its original ETag to cover changes during POST.
export async function checkDestination(draft: MessageProfileDraft, signal: AbortSignal) {
  signal.throwIfAborted();
  if (!draft.destination_id || !draft.destination_etag) throw new DestinationChanged();
  try {
    const current = await getDestination(draft.destination_id, { signal });
    signal.throwIfAborted();
    if (
      current.id !== draft.destination_id ||
      current.etag !== draft.destination_etag ||
      current.type !== draft.channel
    ) {
      throw new DestinationChanged();
    }
  } catch (error) {
    if (isApiError(error) && [403, 404].includes(error.status)) throw new DestinationChanged();
    throw error;
  }
}

// A 412 can refer to any parent. Recheck just the Destination to distinguish
// a stale choice from a profile or Route conflict without replaying the POST.
export async function draftResponse<T>(
  draft: MessageProfileDraft,
  signal: AbortSignal,
  response: Promise<T>,
) {
  try {
    return await response;
  } catch (error) {
    if (draft.destination_id && isStale(error)) await checkDestination(draft, signal);
    if (
      isApiError(error) &&
      error.errors?.some((e) => e.code === "unknown_id" && e.pointer.endsWith("/destination_id"))
    ) {
      throw new DestinationChanged();
    }
    throw error;
  }
}

// Capture the lifetime at the click, before TanStack enters mutationFn.
// A test belongs to one sample and a save to one mounted, writable editor.
// A comparison can switch versions while still valid. Use its identity as
// the lifetime so that the earlier click cannot authorize the new version.
export function useProfileCheck(active: boolean | string = true) {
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

// Keep the exact sections sent at the click for the lifetime of this mutation.
// A rejected Route field can refer to a layer absent from the current preview.
export interface SubmittedOrder {
  signal: AbortSignal;
  document: MessageProfile["document"];
  routeInput?: RouteInput;
}

export async function saveOrder(
  client: QueryClient,
  parents: Parents,
  { signal, document, routeInput }: SubmittedOrder,
): Promise<Parents> {
  await checkParents(parents, signal);
  signal.throwIfAborted();
  const { profile, route } = parents;
  if (routeInput && route) {
    const updated = await updateRoute(route.id, routeInput, {
      headers: { "If-Match": route.etag },
    });
    await cacheSaved(client, readKeys(getGetRouteQueryKey(route.id), parents.routeKey), updated);
    void client.invalidateQueries({ queryKey: getListRoutesQueryKey() });
    return { profile, route: updated };
  }
  const updated = await updateMessageProfile(
    profile.id,
    { document },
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

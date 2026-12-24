// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import type { QueryClient, QueryKey } from "@tanstack/react-query";

import {
  getGetMessageProfileQueryKey,
  getListMessageProfilesQueryKey,
  getMessageProfile,
} from "../api/gen/endpoints/message-profiles/message-profiles";
import {
  getGetOrganizationQueryKey,
  getOrganization,
} from "../api/gen/endpoints/organization/organization";
import {
  getGetRouteQueryKey,
  getListRoutesQueryKey,
  getListRouteSuggestionsQueryKey,
  getRoute,
} from "../api/gen/endpoints/routes/routes";
import type { MessageProfile, Organization, ProfileImpact, Route } from "../api/gen/model";

export interface AppliedChange {
  route?: Route;
  organization?: Organization;
  profile?: MessageProfile;
}

// The impact describes revisions BEFORE application. Never install them as
// current versions. Include cached direct links with noncanonical public IDs.
export async function readApplied(
  client: QueryClient,
  result: ProfileImpact,
  readOrg: boolean,
  activeKey?: QueryKey,
): Promise<AppliedChange> {
  const ids = new Set([
    result.organization_id,
    ...result.routes.map((r) => r.id),
    ...result.profiles.map((p) => p.id),
  ]);
  const keys = [
    getListMessageProfilesQueryKey(),
    getListRoutesQueryKey(),
    getListRouteSuggestionsQueryKey(),
    getGetOrganizationQueryKey(),
    ...client
      .getQueryCache()
      .findAll({
        predicate: ({ state: { data } }) =>
          typeof data === "object" &&
          data !== null &&
          "id" in data &&
          typeof data.id === "string" &&
          ids.has(data.id),
      })
      .map((query) => query.queryKey),
  ];
  const id = result.target_id;
  const { action } = result;
  const target: QueryKey =
    action === "change_default"
      ? getGetOrganizationQueryKey()
      : action === "assign_route" || action === "change_route_owner"
        ? getGetRouteQueryKey(id)
        : getGetMessageProfileQueryKey(id);
  await Promise.all([...keys, target].map((queryKey) => client.cancelQueries({ queryKey })));
  // Invalidate inactive readers too. Do not request a deleted document again.
  if (action === "delete_profile") client.removeQueries({ queryKey: target });
  for (const queryKey of keys) void client.invalidateQueries({ queryKey, refetchType: "none" });
  const refresh = async () => {
    const fresh: AppliedChange = {};
    if (
      readOrg &&
      action !== "change_default" &&
      result.new_default_profile_id !== result.default_profile_id
    ) {
      const updated = await getOrganization();
      await client.cancelQueries({ queryKey: getGetOrganizationQueryKey() });
      client.setQueryData(getGetOrganizationQueryKey(), updated);
    }
    if (action === "change_default") fresh.organization = await getOrganization();
    else if (action === "assign_route" || action === "change_route_owner")
      fresh.route = await getRoute(id);
    else if (action !== "delete_profile") fresh.profile = await getMessageProfile(id);
    const current = fresh.organization ?? fresh.route ?? fresh.profile;
    if (current) {
      for (const queryKey of activeKey ? [target, activeKey] : [target]) {
        await client.cancelQueries({ queryKey });
        client.setQueryData(queryKey, current);
      }
    }
    return fresh;
  };
  try {
    return await refresh();
  } finally {
    for (const queryKey of keys)
      void client.refetchQueries({ queryKey, type: "active", stale: true });
  }
}
